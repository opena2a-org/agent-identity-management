"""
Every name the example programs import from aim_sdk is one this tree's SDK has.

An example whose import names something the SDK does not have stops with
ImportError on that line, before anything else runs. test_markdown_python_imports.py
holds the imports the Markdown shows; this file holds the imports of the example
programs themselves.

Read: every .py file git tracks under examples/ and docs/examples/, with Python's
own parser, and in each every `import aim_sdk...` and `from aim_sdk... import ...`,
wherever it stands, with or without `as`. The Markdown test's reader finds them
in the tree, so the two tests read an import the same way.

Decided: from the SDK's source files, without importing them, so that an example
whose module needs a package that is not installed (langchain, crewai) is judged
all the same.
- The module has to be a file x.py or a folder x with an __init__.py, under sdk/python.
- The name has to be bound where the module loads: a def, a class, an assignment,
  an import, a name `from <a module of the SDK> import *` brings, a name in
  __all__, or a module beside the package's __init__.py. What stands under
  `if TYPE_CHECKING:` or inside a def or a class is not bound.
- A name the source does not bind, in a module that answers names through a
  module-level __getattr__, is one this test cannot decide.

What does not resolve is on one of three lists, each held both ways: something
found and not listed fails, and so does an entry that is no longer found.
- KNOWN_GAPS: the SDK in this tree does not have the module or the name.
- UNDECIDED: the module answers the name through __getattr__, if it has it.
- UNREAD: an example Python's parser cannot read.

The Markdown test decides by importing the SDK in a new process. The last test
here holds the two ways to the same answer, on the examples' imports, on the
Markdown's and on planted ones, wherever both decide.
"""

import ast
import subprocess
from functools import lru_cache
from pathlib import Path
from typing import NamedTuple

import pytest

from . import test_markdown_python_imports as markdown_test

Import = markdown_test.Import  # (file, line, module, name); name is None for `import <module>`

SDK_ROOT = Path(__file__).resolve().parents[1]
REPO_ROOT = SDK_ROOT.parents[1]

EXAMPLE_FOLDERS = ("examples", "docs/examples")

# An import the SDK in this tree cannot satisfy -> one sentence saying what is wrong.
KNOWN_GAPS = {
    # None today. An entry is Import(file, line, module, name): "sentence",
}

# An import whose name only the module's __getattr__ could answer -> one sentence saying why.
UNDECIDED = {
    # None today. An entry is Import(file, line, module, name): "sentence",
}

# An example Python's parser cannot read -> one sentence saying why.
UNREAD = {
    # None today. An entry is "file": "sentence",
}


# ---------------------------------------------------------------------------
# The SDK, from its source

HAS, MISSING, UNDECIDED_NAME = "has", "missing", "undecided"

BLOCKS = ("body", "orelse", "finalbody")
SCOPES = (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)


class Source(NamedTuple):
    package: bool  # an __init__.py
    bound: frozenset  # the names bound where the module loads
    listed: frozenset  # the names in __all__
    lists: bool  # has an __all__
    answers: bool  # has a module-level __getattr__, or binds names the source does not show


def has_entry(folder, name):
    """Whether the folder has an entry of exactly this name, capitals included."""
    return folder.is_dir() and any(entry.name == name for entry in folder.iterdir())


def module_file(module, root=SDK_ROOT):
    """The file of the module under `root`, or None."""
    *packages, last = module.split(".")
    folder = root
    for package in [*packages, last]:
        if not package.isidentifier():
            return None
        if package is last and not has_entry(folder / last, "__init__.py") and has_entry(folder, last + ".py"):
            return folder / (last + ".py")
        folder = folder / package
        if not has_entry(folder.parent, package) or not has_entry(folder, "__init__.py"):
            return None
    return folder / "__init__.py"


def names_in(target):
    if isinstance(target, ast.Name):
        yield target.id
    elif isinstance(target, (ast.Tuple, ast.List)):
        for element in target.elts:
            yield from names_in(element)
    elif isinstance(target, ast.Starred):
        yield from names_in(target.value)


def type_checking_names(tree):
    """The names `typing.TYPE_CHECKING` goes by in the module."""
    return {
        alias.asname or alias.name
        for node in tree.body if isinstance(node, ast.ImportFrom) and node.module == "typing"
        for alias in node.names if alias.name == "TYPE_CHECKING"
    }


def loaded(statements, never):
    """The statements that run as the module loads: not those of a def, a class or `if TYPE_CHECKING:`."""
    for node in statements:
        yield node
        if isinstance(node, SCOPES):
            continue
        blocks = [getattr(node, block, []) for block in BLOCKS]
        if isinstance(node, ast.If) and (
            isinstance(node.test, ast.Name) and node.test.id in never
            or isinstance(node.test, ast.Attribute) and node.test.attr == "TYPE_CHECKING"
        ):
            blocks = [node.orelse]
        blocks += [handler.body for handler in getattr(node, "handlers", [])]
        blocks += [case.body for case in getattr(node, "cases", [])]
        for block in blocks:
            yield from loaded(block, never)


def strings_of(value):
    """(the strings of a list written out, whether that is all of it)"""
    if isinstance(value, (ast.List, ast.Tuple, ast.Set)):
        strings = {e.value for e in value.elts if isinstance(e, ast.Constant) and isinstance(e.value, str)}
        return strings, len(strings) == len(value.elts)
    if isinstance(value, ast.BinOp) and isinstance(value.op, ast.Add):
        (left, whole_left), (right, whole_right) = strings_of(value.left), strings_of(value.right)
        return left | right, whole_left and whole_right
    if isinstance(value, ast.Constant) and isinstance(value.value, str):
        return {value.value}, True
    return set(), False


def starred_module(module, package, node):
    """The module a `from ... import *` in `module` names, in full."""
    if not node.level:
        return node.module
    base = module.split(".") if package else module.split(".")[:-1]
    base = base[:len(base) - node.level + 1]
    return ".".join(base + ([node.module] if node.module else []))


def read_module(module, root=SDK_ROOT, reading=()):
    """The Source of a module under `root`, or None where it has no file."""
    file = module_file(module, root)
    if file is None:
        return None
    tree = ast.parse(file.read_bytes())
    package = file.name == "__init__.py"
    bound, listed, lists, answers = set(), set(), False, False

    def all_takes(value, whole_if=True):
        nonlocal lists, answers
        strings, whole = strings_of(value)
        listed.update(strings)
        lists = True
        answers = answers or not (whole and whole_if)

    for node in loaded(tree.body, type_checking_names(tree)):
        if isinstance(node, SCOPES):
            bound.add(node.name)
        elif isinstance(node, (ast.Assign, ast.AnnAssign, ast.AugAssign)):
            targets = node.targets if isinstance(node, ast.Assign) else [node.target]
            if node.value is None:  # an annotation alone binds nothing
                continue
            for target in targets:
                bound.update(names_in(target))
                if isinstance(target, ast.Name) and target.id == "__all__":
                    all_takes(node.value)
        elif isinstance(node, (ast.For, ast.AsyncFor)):
            bound.update(names_in(node.target))
        elif isinstance(node, (ast.With, ast.AsyncWith)):
            for item in node.items:
                bound.update(names_in(item.optional_vars))
        elif isinstance(node, ast.Import):
            bound.update(alias.asname or alias.name.split(".")[0] for alias in node.names)
        elif isinstance(node, ast.ImportFrom):
            for alias in node.names:
                if alias.name != "*":
                    bound.add(alias.asname or alias.name)
                    continue
                starred = starred_module(module, package, node)
                other = None if starred in (*reading, module) else read_module(starred, root, (*reading, module))
                if other is None:  # another package's names, or a circle of stars
                    answers = True
                else:
                    bound.update(other.listed if other.lists else {n for n in other.bound if not n.startswith("_")})
                    answers = answers or (other.answers and not other.lists)
        elif isinstance(node, ast.Expr) and isinstance(node.value, ast.Call):
            call = node.value  # __all__.extend([...]) and __all__.append("...")
            if isinstance(call.func, ast.Attribute) and isinstance(call.func.value, ast.Name):
                if call.func.value.id == "__all__" and call.func.attr in ("extend", "append") and len(call.args) == 1:
                    all_takes(call.args[0])
    return Source(package, frozenset(bound), frozenset(listed), lists, answers or "__getattr__" in bound)


@lru_cache(maxsize=None)
def sdk_module(module):
    return read_module(module)


def decide(module, name, root=SDK_ROOT):
    """(HAS, MISSING or UNDECIDED_NAME, the sentence that says why) of an import, from the source under `root`."""
    source = sdk_module(module) if root == SDK_ROOT else read_module(module, root)
    if source is None:
        return MISSING, f"The SDK has no module {module}: no file or package of that name is under sdk/python."
    if name in (None, "*") or name in source.bound or name in source.listed:
        return HAS, ""
    if source.package and module_file(f"{module}.{name}", root):
        return HAS, ""
    if source.answers:
        return UNDECIDED_NAME, (
            f"{module} does not bind {name} where it loads and answers names through a "
            "module-level __getattr__, so the source does not say whether it has it."
        )
    return MISSING, f"{module} binds no {name} where it loads and does not list it in __all__."


# ---------------------------------------------------------------------------
# The examples


class Survey(NamedTuple):
    files: list  # every example read or not readable
    imports: list  # every aim_sdk import in them
    unread: list  # the files the parser cannot read
    gaps: dict  # import -> what is wrong
    undecided: dict  # import -> why it cannot be decided


def is_example(name):
    return name.endswith(".py") and any(name.startswith(folder + "/") for folder in EXAMPLE_FOLDERS)


def example_files():
    listed = subprocess.run(
        ["git", "ls-files", "-z", "--", *EXAMPLE_FOLDERS], cwd=REPO_ROOT, capture_output=True, check=True
    )
    names = listed.stdout.decode("utf-8").split("\0")
    return sorted(name for name in names if is_example(name) and (REPO_ROOT / name).is_file())


def read_source(file, source):
    """The aim_sdk imports of a Python source, in order, or None where the parser cannot read it."""
    tree = markdown_test.parsed(source)
    if tree is None:
        return None
    found = {Import(file, line, module, name) for line, module, name in markdown_test.imports_in(tree)}
    return sorted(found, key=lambda i: (i.line, i.module, i.name or ""))


def check(sources, root=SDK_ROOT):
    """The Survey of {file: source}, against the SDK under `root`."""
    imports, unread, gaps, undecided = [], [], {}, {}
    for file, source in sources.items():
        found = read_source(file, source)
        if found is None:
            unread.append(file)
            continue
        imports += found
        for each in found:
            verdict, why = decide(each.module, each.name, root)
            if verdict == MISSING:
                gaps[each] = why
            elif verdict == UNDECIDED_NAME:
                undecided[each] = why
    return Survey(list(sources), imports, unread, gaps, undecided)


@lru_cache(maxsize=None)
def survey():
    return check({file: (REPO_ROOT / file).read_bytes() for file in example_files()})


def shown(entry):
    return entry if isinstance(entry, str) else markdown_test.shown(entry)


def not_in(entries, others):
    return "\n".join(shown(entry) for entry in entries if entry not in others)


def one_sentence_each(reasons):
    return all(reason.strip().endswith(".") for reason in reasons.values())


def test_examples_are_read_and_they_import_the_sdk():
    found = survey()
    assert len(found.files) >= 1, "no example program was read"
    assert len(found.imports) >= 1, "the example programs import nothing from aim_sdk"
    assert "examples/flight-search-agent/flight_agent.py" in found.files
    assert any(
        i.file == "examples/flight-search-agent/flight_agent.py" and i[2:] == ("aim_sdk", "secure")
        for i in found.imports
    )
    print(f"read {len(found.files)} example programs and {len(found.imports)} imported names of aim_sdk")


def test_every_import_resolves_or_is_listed_as_a_gap():
    unlisted = [f"{shown(i)}  ({why})" for i, why in survey().gaps.items() if i not in KNOWN_GAPS]
    assert not unlisted, (
        "an example program imports what this tree's SDK does not have "
        "(mend the example or the SDK, or list the import in KNOWN_GAPS with its sentence):\n" + "\n".join(unlisted)
    )


def test_every_listed_gap_is_still_a_gap():
    gone = not_in(KNOWN_GAPS, survey().gaps)
    assert not gone, "KNOWN_GAPS lists imports that resolve now, or that are not on that line (mend the list):\n" + gone
    assert one_sentence_each(KNOWN_GAPS), "each gap needs one sentence saying what is wrong"


def test_every_import_the_source_cannot_decide_is_listed_as_undecided():
    unlisted = [f"{shown(i)}  ({why})" for i, why in survey().undecided.items() if i not in UNDECIDED]
    assert not unlisted, (
        "the SDK's source does not say whether it has these names "
        "(mend the example, or list the import in UNDECIDED with its sentence):\n" + "\n".join(unlisted)
    )
    gone = not_in(UNDECIDED, survey().undecided)
    assert not gone, "UNDECIDED lists imports the source decides now, or that are not on that line:\n" + gone
    assert one_sentence_each(UNDECIDED), "each undecided import needs one sentence saying why"


def test_every_example_is_read_or_listed_as_unread():
    unlisted = not_in(survey().unread, UNREAD)
    assert not unlisted, (
        "Python's parser cannot read these example programs "
        "(mend the example, or list it in UNREAD with its sentence):\n" + unlisted
    )
    gone = not_in(UNREAD, survey().unread)
    assert not gone, "UNREAD lists examples the parser reads, or that are not there (mend the list):\n" + gone
    assert one_sentence_each(UNREAD), "each unread example needs one sentence saying why"


# ---------------------------------------------------------------------------
# The method, on planted sources


def checked(*lines, root=SDK_ROOT):
    return check({"example.py": "\n".join(lines)}, root)


def test_an_import_of_a_name_the_sdk_does_not_have_is_reported():
    found = checked(
        "import os",
        "from aim_sdk.exceptions import AIMError, NoSuchError",
    )
    assert found.imports == [
        Import("example.py", 2, "aim_sdk.exceptions", "AIMError"),
        Import("example.py", 2, "aim_sdk.exceptions", "NoSuchError"),
    ]
    assert found.gaps == {
        Import("example.py", 2, "aim_sdk.exceptions", "NoSuchError"):
            "aim_sdk.exceptions binds no NoSuchError where it loads and does not list it in __all__.",
    }
    assert not found.undecided and not found.unread


def test_an_import_of_a_module_the_sdk_does_not_have_is_reported_wherever_it_stands():
    found = checked(
        "import aim_sdk.no_such_module as gone, json",
        "",
        "def later():",
        "    try:",
        "        from aim_sdk.no_such_module.deeper import thing as other",
        "    except ImportError:",
        "        import aim_sdk.client.AIMClient",
    )
    assert sorted(found.gaps) == [
        Import("example.py", 1, "aim_sdk.no_such_module", None),
        Import("example.py", 5, "aim_sdk.no_such_module.deeper", "thing"),
        Import("example.py", 7, "aim_sdk.client.AIMClient", None),
    ]
    assert found.gaps[Import("example.py", 1, "aim_sdk.no_such_module", None)] == (
        "The SDK has no module aim_sdk.no_such_module: no file or package of that name is under sdk/python."
    )


def test_imports_of_what_the_sdk_has_resolve():
    found = checked(
        "import aim_sdk",
        "import aim_sdk.client as c, json",
        "import aim_sdk.integrations.mcp.discovery",
        "from aim_sdk import secure, register_agent as register  # names in __all__",
        "from aim_sdk import exceptions, integrations  # a module and a package beside __init__.py",
        "from aim_sdk import *",
        "from aim_sdk.client import (",
        "    AIMClient,  # a class",
        "    register_agent,  # a def",
        ")",
        "from aim_sdk.a2a import A2AClient, A2ATrustScore",
        "from aim_sdk.cli import main, sys  # a def, and a name the module imports",
        "from aim_sdk.telemetry import mint_correlation_id, CorrelatedRelay  # imported there, and in __all__",
    )
    assert len(found.imports) == 16
    assert (found.gaps, found.undecided, found.unread) == ({}, {}, [])


def test_a_module_that_needs_a_package_that_may_not_be_installed_is_decided_from_its_source():
    found = checked(
        "from aim_sdk.integrations.langchain import AIMCallbackHandler, NoSuchHandler",
        "from aim_sdk.integrations.crewai import AIMCrewWrapper, NoSuchWrapper",
    )
    assert sorted(found.gaps) == [
        Import("example.py", 1, "aim_sdk.integrations.langchain", "NoSuchHandler"),
        Import("example.py", 2, "aim_sdk.integrations.crewai", "NoSuchWrapper"),
    ]
    assert not found.undecided


def test_a_name_only_a_module_getattr_could_answer_is_undecided():
    found = checked(
        "from aim_sdk import no_such_name",
        "from aim_sdk.cli import requests",
        "from aim_sdk.telemetry import no_such_name",
    )
    assert not found.gaps
    assert sorted(found.undecided) == [
        Import("example.py", 1, "aim_sdk", "no_such_name"),
        Import("example.py", 2, "aim_sdk.cli", "requests"),
        Import("example.py", 3, "aim_sdk.telemetry", "no_such_name"),
    ]
    assert found.undecided[Import("example.py", 2, "aim_sdk.cli", "requests")] == (
        "aim_sdk.cli does not bind requests where it loads and answers names through a "
        "module-level __getattr__, so the source does not say whether it has it."
    )


def test_what_is_not_an_import_of_the_sdk_is_not_read():
    found = checked(
        '"""',
        "from aim_sdk import in_a_string",
        '"""',
        "# from aim_sdk import in_a_comment",
        "import aim_sdk_tools",
        "from aim_sdk_tools import thing",
        "from . import aim_sdk",
        "from .aim_sdk import thing",
    )
    assert found == Survey(["example.py"], [], [], {}, {})


def test_an_example_the_parser_cannot_read_is_named():
    found = check({"examples/a.py": "from aim_sdk import secure", "examples/b.py": "from aim_sdk import <a name>"})
    assert found.unread == ["examples/b.py"]
    assert found.imports == [Import("examples/a.py", 1, "aim_sdk", "secure")]


@pytest.mark.parametrize("name, wanted", [
    ("examples/flight-search-agent/flight_agent.py", True),
    ("docs/examples/weather_agent.py", True),
    ("docs/examples/weather-agent.md", False),
    ("examples/mcp-server-demo/README.md", False),
    ("sdk/python/examples/example.py", False),
    ("sdk/python/demo_agent.py", False),
    ("examples.py", False),
])
def test_which_files_are_read(name, wanted):
    assert is_example(name) is wanted


def planted_sdk(root, files):
    for name, source in files.items():
        (root / name).parent.mkdir(parents=True, exist_ok=True)
        (root / name).write_text(source, encoding="utf-8")
    return root


def test_what_binds_a_name_where_a_module_loads(tmp_path):
    root = planted_sdk(tmp_path, {
        "aim_sdk/__init__.py": "\n".join([
            "from typing import TYPE_CHECKING as _CHECKING",
            "import typing, os.path as path, importlib.util",
            "from .shapes import *",
            "from .tools import *",
            "if _CHECKING:",
            "    from .shapes import only_for_type_checkers",
            "else:",
            "    beside_type_checking = 1",
            "if typing.TYPE_CHECKING:",
            "    also_only_for_type_checkers = 1",
            "try:",
            "    import fast_json as json",
            "except ImportError:",
            "    json = None",
            "finally:",
            "    in_finally = 1",
            "first, (second, *rest) = 1, (2, 3)",
            "annotated: int = 1",
            "declared: int",
            "for looped in ():",
            "    pass",
            "with open(__file__) as opened:",
            "    in_a_with = 1",
            "def function():",
            "    inside_a_def = 1",
            "class Class:",
            "    inside_a_class = 1",
            "async def coroutine(): pass",
            "__all__ = ['listed_only'] + ['added']",
            "__all__ += ('augmented',)",
            "__all__.extend(['extended'])",
            "__all__.append('appended')",
        ]),
        "aim_sdk/shapes.py": "\n".join([
            "__all__ = ['Square', '_listed_private']",
            "class Square: pass",
            "class Circle: pass",
            "_listed_private = 1",
        ]),
        "aim_sdk/tools.py": "def hammer(): pass\ndef _private(): pass\nfrom .shapes import Circle as Round\n",
        "aim_sdk/Capital.py": "",
        "aim_sdk/folder/readme.txt": "",
        "aim_sdk/pkg/__init__.py": "from ..tools import *\nfrom . import inner\nfrom .inner import *\n",
        "aim_sdk/pkg/inner.py": "from aim_sdk.pkg import *\ndeep = 1\n",
    })
    has = [
        "typing", "path", "importlib", "Square", "_listed_private", "hammer", "Round", "beside_type_checking",
        "json", "in_finally", "first", "second", "rest", "annotated", "looped", "opened", "in_a_with", "function",
        "Class", "coroutine", "listed_only", "added", "augmented", "extended", "appended", "shapes", "tools", "pkg",
        "Capital", "_CHECKING", "__all__",
    ]
    lacks = [
        "only_for_type_checkers", "also_only_for_type_checkers", "declared", "inside_a_def", "inside_a_class",
        "Circle", "_private", "os", "util", "fast_json", "folder", "capital", "TYPE_CHECKING", "inner", "deep",
    ]
    assert [name for name in has if decide("aim_sdk", name, root)[0] != HAS] == []
    assert [name for name in lacks if decide("aim_sdk", name, root)[0] != MISSING] == []
    # A module is a file or a folder with an __init__.py, spelled as it is on disk.
    assert decide("aim_sdk.Capital", None, root)[0] == HAS
    assert decide("aim_sdk.capital", None, root)[0] == MISSING
    assert decide("aim_sdk.folder", None, root)[0] == MISSING
    assert decide("aim_sdk.shapes.Square", None, root)[0] == MISSING
    assert decide("aim_sdk.pkg.inner", "deep", root)[0] == HAS
    # A module beside a module that is not a package is not its name.
    assert decide("aim_sdk.shapes", "tools", root)[0] == MISSING
    # Two modules that star-import each other: the source does not say what the circle ends with.
    assert decide("aim_sdk.pkg", "hammer", root)[0] == HAS
    assert decide("aim_sdk.pkg", "inner", root)[0] == HAS
    assert decide("aim_sdk.pkg", "no_such_name", root)[0] == UNDECIDED_NAME


@pytest.mark.parametrize("source", [
    "def __getattr__(name):\n    raise AttributeError(name)\n",
    "from ._lazy import __getattr__\n",
    "from another_package import *\n",
    "__all__ = [name for name in ('a', 'b')]\n",
    "__all__ = ['bound'] + names\n",
], ids=["a def", "an import", "a star from another package", "a computed __all__", "a part-computed __all__"])
def test_a_module_whose_source_does_not_show_all_its_names_is_undecided(tmp_path, source):
    root = planted_sdk(tmp_path, {"aim_sdk/__init__.py": "", "aim_sdk/lazy.py": "bound = 1\n" + source})
    found = checked("from aim_sdk.lazy import bound, unbound", "from aim_sdk import lazy, unbound", root=root)
    assert list(found.undecided) == [Import("example.py", 1, "aim_sdk.lazy", "unbound")]
    assert list(found.gaps) == [Import("example.py", 2, "aim_sdk", "unbound")]


GAP = Import("examples/agent.py", 4, "aim_sdk", "no_such_name")
FOUND = Survey([], [], [], {}, {})


@pytest.mark.parametrize("held, name, entries, found", [
    (test_every_import_resolves_or_is_listed_as_a_gap, "KNOWN_GAPS", {}, FOUND._replace(gaps={GAP: "No name."})),
    (test_every_listed_gap_is_still_a_gap, "KNOWN_GAPS", {GAP: "A sentence."}, FOUND),
    (test_every_listed_gap_is_still_a_gap, "KNOWN_GAPS", {GAP: " "}, FOUND._replace(gaps={GAP: "No name."})),
    (test_every_import_the_source_cannot_decide_is_listed_as_undecided, "UNDECIDED", {},
     FOUND._replace(undecided={GAP: "Not bound."})),
    (test_every_import_the_source_cannot_decide_is_listed_as_undecided, "UNDECIDED", {GAP: "A sentence."}, FOUND),
    (test_every_example_is_read_or_listed_as_unread, "UNREAD", {}, FOUND._replace(unread=[GAP.file])),
    (test_every_example_is_read_or_listed_as_unread, "UNREAD", {GAP.file: "A sentence."}, FOUND),
    (test_examples_are_read_and_they_import_the_sdk, "UNREAD", {}, FOUND),
    (test_examples_are_read_and_they_import_the_sdk, "UNREAD", {}, FOUND._replace(files=[GAP.file])),
], ids=[
    "gap unlisted", "gap mended", "gap without its sentence", "undecided unlisted", "undecided decided",
    "unread unlisted", "unread mended", "no example read", "no import found",
])
def test_each_list_is_held_both_ways_and_nothing_passes_empty(monkeypatch, held, name, entries, found):
    monkeypatch.setitem(globals(), name, entries)
    monkeypatch.setitem(globals(), "survey", lambda: found)
    with pytest.raises(AssertionError, match=r"examples/agent\.py|sentence|no example|import nothing"):
        held()


# ---------------------------------------------------------------------------
# The source reading against the Markdown test's resolver, which imports the SDK

PLANTED = [
    Import("planted.py", 1, "aim_sdk", None),
    Import("planted.py", 2, "aim_sdk", "secure"),
    Import("planted.py", 3, "aim_sdk", "exceptions"),
    Import("planted.py", 4, "aim_sdk.client", "AIMClient"),
    Import("planted.py", 5, "aim_sdk.exceptions", "NoSuchError"),
    Import("planted.py", 6, "aim_sdk.no_such_module", None),
    Import("planted.py", 7, "aim_sdk.no_such_module", "thing"),
    Import("planted.py", 8, "aim_sdk.client.AIMClient", None),
    Import("planted.py", 9, "aim_sdk.a2a", "no_such_name"),
    Import("planted.py", 10, "aim_sdk.cli", "main"),
]


def test_the_source_and_the_markdown_tests_resolver_give_the_same_answer_where_both_decide():
    """The resolver imports the SDK in a new process; it leaves undecided what needs a package not installed."""
    documented, _, unresolved, needs_package = markdown_test.survey()
    ours = survey().imports + PLANTED
    more_unresolved, more_need_package = markdown_test.resolve(ours)
    unresolved, needs_package = {**unresolved, **more_unresolved}, {**needs_package, **more_need_package}

    compared, differ = 0, []
    for each in dict.fromkeys(ours + documented):
        verdict, why = decide(each.module, each.name)
        if verdict == UNDECIDED_NAME or each in needs_package:
            continue
        compared += 1
        if (verdict == MISSING) != (each in unresolved):
            theirs = unresolved.get(each)
            differ.append(f"{shown(each)}: the source says {verdict} ({why}); the resolver says: {theirs}")
    assert not differ, "the two ways of deciding whether the SDK has a name differ:\n" + "\n".join(differ)
    assert compared >= len(PLANTED) + 1
    assert {each for each in PLANTED if each in unresolved} == set(PLANTED[4:9])
