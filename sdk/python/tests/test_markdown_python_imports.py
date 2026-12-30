"""
Every name the Markdown's Python code imports from aim_sdk is one this tree's SDK has.

An example whose import names something the SDK does not have stops with
ImportError before anything else runs. This file reads the imports the Markdown
shows and resolves each one against the SDK in this tree.

Read: every Markdown file git tracks, except those named CHANGELOG.md and those
under docs/releases/, which may name what earlier versions had. In them, every
fenced block marked python, py or pycon, and in each block every
`import aim_sdk...` and `from aim_sdk... import ...`, wherever it stands.
- Python's own parser reads the block. One that does not parse as it stands is
  parsed with its interactive prompts removed, and failing that, statement by
  statement from each line that mentions an import. In a block that parses, text
  inside a string or a comment is not an import.
- The line of an import is the line of the Markdown file its statement starts on.
- Attribute access outside an import statement is not read, nor is
  `python -c "..."` in a shell block.

Resolved: in a new Python process that may open no connection, so that neither
a module another test planted nor a server has a say. The module has to import,
and each name has to be an attribute or a submodule of it.

What does not resolve is on one of three lists, each held both ways: something
found and not listed fails, and so does an entry that is no longer found.
- KNOWN_GAPS: the SDK in this tree does not have the module or the name.
- UNREAD: an aim_sdk import Python's parser cannot read.
- NEEDS_PACKAGE: not decided, because the module imports a package of one of
  setup.py's extras, and that package is not installed.

test_documented_names_exist.py holds more than the imports (calls, keywords,
client methods), on the pages it names.
"""

import ast
import json
import os
import re
import subprocess
import sys
import textwrap
import warnings
from functools import lru_cache
from pathlib import Path
from typing import NamedTuple, Optional

import pytest

SDK_ROOT = Path(__file__).resolve().parents[1]
REPO_ROOT = SDK_ROOT.parents[1]


class Import(NamedTuple):
    file: str  # the Markdown file, from the repository's root
    line: int  # the line its statement starts on
    module: str
    name: Optional[str]  # None for `import <module>`


# An import the SDK in this tree cannot satisfy -> why, and what would mend it.
KNOWN_GAPS = {
    # None today. An entry is Import(file, line, module, name): "reason",
}

# (Markdown file, line) of an aim_sdk import the parser cannot read -> why.
UNREAD = {
    # None today. An entry is (file, line): "reason",
}

LANGCHAIN = "aim_sdk.integrations.langchain"
CREWAI = "aim_sdk.integrations.crewai"

# Package that is not installed -> the imports that cannot be decided without it.
# The repository's setup installs the extras dev and mcp. These two adapters import
# their framework as they load, and it comes with the extra langchain or crewai.
NEEDS_PACKAGE = {
    "crewai": [
        Import("docs/integrations/crewai.md", 62, CREWAI, "AIMCrewWrapper"),
        Import("docs/integrations/crewai.md", 119, CREWAI, "AIMCrewWrapper"),
        Import("docs/integrations/crewai.md", 471, CREWAI, "AIMCrewWrapper"),
        Import("docs/integrations/crewai.md", 519, CREWAI, "AIMCrewWrapper"),
        Import("docs/sdk/python.md", 546, CREWAI, "AIMCrewWrapper"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 33, CREWAI, "AIMCrewWrapper"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 94, CREWAI, "aim_verified_task"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 145, CREWAI, "AIMTaskCallback"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 205, CREWAI, "AIMCrewWrapper"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 234, CREWAI, "aim_verified_task"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 266, CREWAI, "AIMTaskCallback"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 461, CREWAI, "AIMCrewWrapper"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 514, CREWAI, "AIMCrewWrapper"),
        Import("sdk/python/docs/CREWAI_INTEGRATION.md", 514, CREWAI, "aim_verified_task"),
    ],
    "langchain-core": [
        Import("docs/integrations/langchain.md", 63, LANGCHAIN, "AIMCallbackHandler"),
        Import("docs/integrations/langchain.md", 100, LANGCHAIN, "AIMCallbackHandler"),
        Import("docs/integrations/langchain.md", 303, LANGCHAIN, "AIMCallbackHandler"),
        Import("docs/integrations/langchain.md", 348, LANGCHAIN, "AIMCallbackHandler"),
        Import("docs/integrations/langchain.md", 379, LANGCHAIN, "AIMCallbackHandler"),
        Import("docs/integrations/langchain.md", 468, LANGCHAIN, "AIMCallbackHandler"),
        Import("docs/integrations/langchain.md", 489, LANGCHAIN, "aim_verify"),
        Import("docs/integrations/langchain.md", 489, LANGCHAIN, "wrap_tools_with_aim"),
        Import("docs/integrations/langchain.md", 626, LANGCHAIN, "AIMCallbackHandler"),
        Import("docs/sdk/python.md", 525, LANGCHAIN, "AIMCallbackHandler"),
        Import("sdk/python/docs/ENV_CONFIG.md", 360, LANGCHAIN, "AIMCallbackHandler"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 35, LANGCHAIN, "AIMCallbackHandler"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 80, LANGCHAIN, "aim_verify"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 128, LANGCHAIN, "wrap_tools_with_aim"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 189, LANGCHAIN, "AIMCallbackHandler"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 212, LANGCHAIN, "aim_verify"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 247, LANGCHAIN, "AIMToolWrapper"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 247, LANGCHAIN, "wrap_tools_with_aim"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 431, LANGCHAIN, "AIMCallbackHandler"),
        Import("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 462, LANGCHAIN, "aim_verify"),
    ],
}


# ---------------------------------------------------------------------------
# The Markdown

# What may stand before a fence: block quote marks, list markers, indentation.
FENCE = re.compile(r"(?P<lead>[\s>]*(?:(?:[-*+]|\d+[.)])\s+)*)(?P<fence>`{3,}(?=[^`]*$)|~{3,})(?P<info>.*)")
PYTHON_INFO = {"python", "py", "pycon"}


def is_read(name):
    path = Path(name)
    return (
        path.suffix.lower() in (".md", ".markdown", ".mdx")
        and path.name != "CHANGELOG.md"
        and not name.startswith("docs/releases/")
    )


def markdown_files():
    listed = subprocess.run(["git", "ls-files", "-z"], cwd=REPO_ROOT, capture_output=True, check=True)
    names = listed.stdout.decode("utf-8").split("\0")
    return [name for name in names if is_read(name) and (REPO_ROOT / name).is_file()]


def python_blocks(markdown):
    """(line of the first line of code, code) of each fenced block marked as Python."""
    lines = markdown.split("\n")
    at = 0
    while at < len(lines):
        opened = FENCE.fullmatch(lines[at])
        at += 1
        if not opened:
            continue
        quotes = opened["lead"].count(">")
        indent = len(opened["lead"].rpartition(">")[2])
        container = re.compile(r"(?:\s*>){%d}\s{0,%d}" % (quotes, indent))
        closing = re.compile(r"\s{0,3}%s{%d,}\s*" % (opened["fence"][0], len(opened["fence"])))
        first, code = at + 1, []
        while at < len(lines):
            inside = container.match(lines[at])
            if not inside:  # the block quote ended, and the block with it
                break
            line = lines[at][inside.end():]
            at += 1
            if closing.fullmatch(line):
                break
            code.append(line)
        info = opened["info"].split()
        if info and info[0].lower() in PYTHON_INFO:
            yield first, "\n".join(code)


# ---------------------------------------------------------------------------
# The imports in a block

PROMPT = re.compile(r"^[ \t]*(?:>>>|\.\.\.)(?: |$)", re.M)
SESSION = re.compile(r"^[ \t]*>>>(?: |$)", re.M)
MAY_IMPORT = re.compile(r"\bimport\b|\baim_sdk\b")
LOOKS_LIKE_AN_IMPORT = re.compile(r"\bfrom\s+aim_sdk\b|\bimport\b.*\baim_sdk\b")


def parsed(code):
    try:
        with warnings.catch_warnings():
            warnings.simplefilter("ignore", SyntaxWarning)
            return ast.parse(code)
    except (SyntaxError, ValueError):
        return None


def is_sdk(module):
    return module is not None and module.split(".")[0] == "aim_sdk"


def imports_in(tree):
    """(line, module, name) of each aim_sdk import in the tree."""
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            yield from ((node.lineno, alias.name, None) for alias in node.names if is_sdk(alias.name))
        elif isinstance(node, ast.ImportFrom) and node.level == 0 and is_sdk(node.module):
            yield from ((node.lineno, node.module, alias.name) for alias in node.names)


def statement_at(lines, start):
    """The tree of the shortest run of lines from `start` that parses, or None."""
    code = lines[start].lstrip()
    for line in [*lines[start + 1:], None]:
        tree = parsed(code)
        if tree or line is None:
            return tree
        code += "\n" + line


def read_block(code):
    """(set of (line, module, name), lines of the imports that cannot be read), lines from 1."""
    code = textwrap.dedent(code)
    without_prompts = PROMPT.sub("", code) if SESSION.search(code) else code
    whole = parsed(code) or parsed(without_prompts)
    if whole:
        return set(imports_in(whole)), []
    found, unread = set(), []
    lines = without_prompts.split("\n")
    for start, line in enumerate(lines):
        if not MAY_IMPORT.search(line):
            continue
        tree = statement_at(lines, start)
        if tree:
            found.update((start + number, module, name) for number, module, name in imports_in(tree))
        elif LOOKS_LIKE_AN_IMPORT.search(line):
            unread.append(start + 1)
    return found, unread


def read_markdown(file, markdown):
    """(imports, (file, line) of each import that cannot be read)"""
    imports, unread = set(), []
    for first, code in python_blocks(markdown):
        found, not_read = read_block(code)
        imports.update(Import(file, first + line - 1, module, name) for line, module, name in found)
        unread += [(file, first + line - 1) for line in not_read]
    return sorted(imports, key=lambda i: (i.line, i.module, i.name or "")), unread


# ---------------------------------------------------------------------------
# The SDK

# Reads [[module, name], ...] and writes where aim_sdk is and, for each pair,
# null or [what went wrong, the module that is not installed or null].
RESOLVE = r'''
import importlib, json, sys

def no_network(event, args):
    if event in ("socket.connect", "socket.getaddrinfo", "socket.sendto"):
        raise RuntimeError("importing the SDK opened a connection")

sys.addaudithook(no_network)

def resolve(module, name):
    found = importlib.import_module(module)
    if name in (None, "*"):
        return
    try:
        getattr(found, name)
    except AttributeError:
        try:
            importlib.import_module(module + "." + name)
        except ModuleNotFoundError as error:
            if error.name != module + "." + name:
                raise
            raise ImportError(module + " has no name " + name) from None

def not_installed(error):
    while error is not None:
        if isinstance(error, ModuleNotFoundError) and error.name and error.name.split(".")[0] != "aim_sdk":
            return error.name.split(".")[0]
        error = error.__cause__ or error.__context__

def verdict(module, name):
    try:
        resolve(module, name)
    except Exception as error:
        return [str(error) or repr(error), not_installed(error)]

verdicts = [verdict(*pair) for pair in json.load(sys.stdin)]
json.dump([importlib.import_module("aim_sdk").__file__, verdicts], sys.stdout)
'''


@lru_cache(maxsize=None)
def optional_packages():
    """{module: distribution} of what setup.py's extras name, the module spelled as the distribution is."""
    tree = ast.parse((SDK_ROOT / "setup.py").read_text(encoding="utf-8"))
    extras = next(n.value for n in ast.walk(tree) if isinstance(n, ast.keyword) and n.arg == "extras_require")
    required = [requirement for group in ast.literal_eval(extras).values() for requirement in group]
    names = [re.match(r"[\w.-]+", requirement)[0] for requirement in required]
    return {name.lower().replace("-", "_"): name for name in names}


def resolve(imports):
    """({import: what went wrong}, {import: the optional package it needs}); the rest resolve."""
    pairs = sorted({(i.module, i.name) for i in imports}, key=str)
    # Runs in the test's temporary home; PYTHONPATH has it import this tree's SDK.
    python_path = os.pathsep.join(filter(None, [str(SDK_ROOT), os.environ.get("PYTHONPATH")]))
    ran = subprocess.run(
        [sys.executable, "-c", RESOLVE], input=json.dumps(pairs), env={**os.environ, "PYTHONPATH": python_path},
        capture_output=True, text=True, timeout=120,
    )
    assert ran.returncode == 0, ran.stderr
    sdk, verdicts = json.loads(ran.stdout)
    assert Path(sdk).resolve() == SDK_ROOT / "aim_sdk" / "__init__.py", f"resolved against another SDK: {sdk}"
    verdict = dict(zip(pairs, verdicts))
    unresolved, needs_package = {}, {}
    for each in imports:
        problem, missing = verdict[each.module, each.name] or (None, None)
        if missing in optional_packages():
            needs_package[each] = optional_packages()[missing]
        elif problem:
            unresolved[each] = problem
    return unresolved, needs_package


# ---------------------------------------------------------------------------
# The Markdown against the SDK


@lru_cache(maxsize=None)
def survey():
    """(imports, unread, unresolved, needs_package) of the repository's Markdown."""
    imports, unread = [], []
    for file in markdown_files():
        found, not_read = read_markdown(file, (REPO_ROOT / file).read_text(encoding="utf-8"))
        imports += found
        unread += not_read
    return (imports, unread, *resolve(imports))


def shown(entry):
    if not isinstance(entry, Import):
        return "%s:%d" % entry
    statement = f"import {entry.module}" if entry.name is None else f"from {entry.module} import {entry.name}"
    return f"{entry.file}:{entry.line}: {statement}"


def not_in(entries, others):
    return "\n".join(shown(entry) for entry in entries if entry not in others)


def test_every_import_resolves_or_is_listed_as_a_gap():
    unresolved = survey()[2]
    unlisted = [f"{shown(i)}  ({problem})" for i, problem in unresolved.items() if i not in KNOWN_GAPS]
    assert not unlisted, (
        "the Markdown imports what this tree's SDK does not have "
        "(mend the page or the SDK, or list the import in KNOWN_GAPS with its reason):\n" + "\n".join(unlisted)
    )


def test_every_listed_gap_is_still_a_gap():
    gone = not_in(KNOWN_GAPS, survey()[2])
    assert not gone, "KNOWN_GAPS lists imports that resolve now, or that are not on that line (mend the list):\n" + gone
    assert all(reason.strip() for reason in KNOWN_GAPS.values()), "each gap needs its reason"


def test_every_import_is_read_or_listed_as_unread():
    unlisted = not_in(survey()[1], UNREAD)
    assert not unlisted, (
        "Python's parser cannot read these aim_sdk imports "
        "(mend the page, or list the line in UNREAD with its reason):\n" + unlisted
    )
    gone = not_in(UNREAD, survey()[1])
    assert not gone, "UNREAD lists lines with no unreadable import (mend the list):\n" + gone
    assert all(reason.strip() for reason in UNREAD.values()), "each unread import needs its reason"


def test_every_import_that_needs_a_package_is_listed_under_it():
    found = {(package, i) for i, package in survey()[3].items()}
    listed = {(package, i) for package, imports in NEEDS_PACKAGE.items() for i in imports}

    def lines(entries):
        return "\n".join(sorted(f"{package}: {shown(i)}" for package, i in entries))

    assert not found - listed, (
        "these imports need a package that is not installed (list them in NEEDS_PACKAGE):\n" + lines(found - listed)
    )
    assert not listed - found, (
        "NEEDS_PACKAGE lists imports that are not on that line, or whose package is installed here "
        "(mend the list, or run with the packages the repository's setup installs):\n" + lines(listed - found)
    )


def test_the_readme_import_is_among_those_read():
    assert any(i.file == "README.md" and i[2:] == ("aim_sdk", "secure") for i in survey()[0])


# ---------------------------------------------------------------------------
# The method, on planted Markdown


def read(*lines):
    """([(line, module, name)], lines that cannot be read) of a planted page."""
    imports, unread = read_markdown("page.md", "\n".join(lines))
    return [tuple(i[1:]) for i in imports], [line for _, line in unread]


def resolve_planted(*lines):
    return resolve(read_markdown("page.md", "\n".join(lines))[0])


def test_an_import_of_a_name_the_sdk_has_resolves():
    planted = [
        "```python",
        "import aim_sdk",
        "import aim_sdk.client as c, json",
        "from aim_sdk import secure, exceptions  # a name loaded on first use, and a submodule",
        "from aim_sdk.exceptions import (",
        "    AIMError,  # with a comment",
        "    ActionDeniedError as Denied,",
        ")",
        "```",
    ]
    assert read(*planted) == ([
        (2, "aim_sdk", None),
        (3, "aim_sdk.client", None),
        (4, "aim_sdk", "exceptions"),
        (4, "aim_sdk", "secure"),
        (5, "aim_sdk.exceptions", "AIMError"),
        (5, "aim_sdk.exceptions", "ActionDeniedError"),
    ], [])
    assert resolve_planted(*planted) == ({}, {})


def test_a_missing_name_and_a_missing_module_are_reported_with_their_lines():
    unresolved, needs_package = resolve_planted(
        "# Title",
        "",
        "```python",
        "from aim_sdk import secure, no_such_name",
        "",
        "def later():",
        "    from aim_sdk.no_such_module import thing",
        "    import aim_sdk.no_such_module",
        "```",
    )
    assert unresolved == {
        Import("page.md", 4, "aim_sdk", "no_such_name"): "aim_sdk has no name no_such_name",
        Import("page.md", 7, "aim_sdk.no_such_module", "thing"): "No module named 'aim_sdk.no_such_module'",
        Import("page.md", 8, "aim_sdk.no_such_module", None): "No module named 'aim_sdk.no_such_module'",
    }
    assert not needs_package


@pytest.mark.parametrize("info", ["", "bash", "text", "pythonic", "typescript"])
def test_a_fence_that_is_not_python_is_ignored(info):
    assert read(f"```{info}", "from aim_sdk import no_such_name", "```") == ([], [])


@pytest.mark.parametrize("info", ["python", "py", "pycon", "Python", "python title=agent.py"])
def test_a_python_fence_is_read(info):
    assert read(f"```{info}", "import aim_sdk", "```") == ([(2, "aim_sdk", None)], [])


def test_a_fence_is_read_in_a_list_and_in_a_block_quote_and_ends_where_it_closes():
    assert read(
        "1. ```python",
        "   from aim_sdk import a",
        "   ```",
        "from aim_sdk import prose",
        "> ~~~py",
        "> from aim_sdk import b",
        "from aim_sdk import after_the_quote",
        "````markdown",
        "```python",
        "from aim_sdk import shown_as_text",
        "```",
        "````",
    ) == ([(2, "aim_sdk", "a"), (6, "aim_sdk", "b")], [])


def test_a_block_with_prompts_has_its_imports_read():
    assert read(
        "```pycon",
        ">>> from aim_sdk import (",
        "...     secure,",
        "... )",
        '>>> secure("my-agent")',
        "[OK] Agent registered: my-agent",
        ">>> import aim_sdk.oauth",
        "```",
    ) == ([(2, "aim_sdk", "secure"), (7, "aim_sdk.oauth", None)], [])


def test_a_block_that_does_not_parse_whole_has_its_imports_read():
    assert read(
        "```python",
        "    from aim_sdk import secure",
        "agent = secure(<your agent's name>)",
        "try:",
        "    from aim_sdk.exceptions import (",
        "        AIMError,",
        "    )",
        "```",
    ) == ([(2, "aim_sdk", "secure"), (5, "aim_sdk.exceptions", "AIMError")], [])


def test_an_import_the_parser_cannot_read_is_named_with_its_line():
    assert read(
        "```python",
        "from aim_sdk import secure",
        "from aim_sdk import <a name>",
        "import json, aim_sdk.",
        "```",
    ) == ([(2, "aim_sdk", "secure")], [3, 4])


def test_text_in_a_string_or_a_comment_is_not_an_import():
    assert read(
        "```python",
        '"""',
        "from aim_sdk import in_a_string",
        '"""',
        "# from aim_sdk import in_a_comment",
        "import aim_sdk_tools",
        "```",
    ) == ([], [])


@pytest.mark.parametrize("name, wanted", [
    ("README.md", True),
    ("sdk/python/docs/ENV_CONFIG.md", True),
    ("CHANGELOG.md", False),
    ("sdk/python/CHANGELOG.md", False),
    ("docs/releases/platform-v2.0.0.md", False),
    ("sdk/python/demo_agent.py", False),
])
def test_which_files_are_read(name, wanted):
    assert is_read(name) is wanted


GAP = Import("page.md", 4, "aim_sdk", "no_such_name")


@pytest.mark.parametrize("check, name, entries, found", [
    (test_every_import_resolves_or_is_listed_as_a_gap, "KNOWN_GAPS", {}, ([], [], {GAP: "no name"}, {})),
    (test_every_listed_gap_is_still_a_gap, "KNOWN_GAPS", {GAP: "a reason"}, ([], [], {}, {})),
    (test_every_import_is_read_or_listed_as_unread, "UNREAD", {}, ([], [GAP[:2]], {}, {})),
    (test_every_import_is_read_or_listed_as_unread, "UNREAD", {GAP[:2]: "a reason"}, ([], [], {}, {})),
    (test_every_import_that_needs_a_package_is_listed_under_it, "NEEDS_PACKAGE", {}, ([], [], {}, {GAP: "crewai"})),
    (test_every_import_that_needs_a_package_is_listed_under_it, "NEEDS_PACKAGE", {"crewai": [GAP]}, ([], [], {}, {})),
], ids=["gap unlisted", "gap mended", "unread unlisted", "unread mended", "package unlisted", "package not needed"])
def test_each_list_is_held_both_ways(monkeypatch, check, name, entries, found):
    monkeypatch.setitem(globals(), name, entries)
    monkeypatch.setitem(globals(), "survey", lambda: found)
    with pytest.raises(AssertionError, match=r"page\.md:4"):
        check()
