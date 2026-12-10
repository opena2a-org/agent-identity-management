"""
The calls the documents' Python code makes on aim_sdk are calls the SDK takes.

The README's first step is Python code a reader pastes. test_documented_names_exist.py
checks that the imported names exist; this test checks the calls and the
attribute reads made on them. It reads every fenced block labelled python or
py in README.md and in the Markdown files under docs/, examples/ and
sdk/python/, and for each block:

1. parses it with ast, after removing common indentation; a block written as
   an interactive session is read by its prompt lines;
2. finds the names the block imports from aim_sdk;
3. for every call made directly on such a name, or on one attribute of it
   (``secure("a", capabilities=[...])``, ``AIMClient.from_credentials("a")``),
   checks with inspect.signature that the callable takes each keyword passed
   and at least that many positional arguments; ``*args`` and ``**kwargs``
   pass for those;
4. for every attribute read directly on such a name, checks that it exists.

What fails today is listed in KNOWN_GAPS, one entry per document, block and
name. The test fails on a gap the list does not hold, and on a listed entry
that no longer fails, so the list can only shrink.

The check only imports aim_sdk and inspects it. The langchain and crewai
integration packages import their framework when imported, and the test job
installs neither, so names under them are read from their source instead.
"""

import ast
import importlib
import inspect
import re
import textwrap
from pathlib import Path

SDK_DIR = Path(__file__).resolve().parent.parent
REPO_ROOT = SDK_DIR.parent.parent
PKG = SDK_DIR / "aim_sdk"

# Read from source, never imported: they import a framework at import time.
FROM_SOURCE = ("aim_sdk.integrations.langchain", "aim_sdk.integrations.crewai")

DOES_NOT_PARSE = "does not parse"
UNKNOWN_KEYWORD = "unknown keyword"
TOO_MANY_POSITIONAL = "too many positional arguments"
MISSING_ATTRIBUTE = "missing attribute"
NOT_IMPORTABLE = "name not importable"

FENCE = re.compile(r"^\s*(`{3,}|~{3,})\s*([\w+-]*)")
PROMPT = re.compile(r"^(>>>|\.\.\.)( |$)")

MISSING = object()

# (document, block, name, kind). The block is its number among the document's
# python and py blocks, counted from 1. Each entry is a call or a name the SDK
# refuses today; mend the document or the SDK, then drop the entry. A block
# that does not parse is a signature sketch, a flow drawn with arrows, a
# formula, a call with a positional argument after a keyword, or text that is
# not Python; none of its calls can be checked until it parses.
KNOWN_GAPS = {
    ("docs/integrations/crewai.md", 5, "-", DOES_NOT_PARSE),
    ("docs/integrations/langchain.md", 7, "-", DOES_NOT_PARSE),
    ("docs/integrations/mcp.md", 10, "-", DOES_NOT_PARSE),
    ("docs/sdk/authentication.md", 7, "-", DOES_NOT_PARSE),
    ("docs/sdk/python.md", 2, "-", DOES_NOT_PARSE),
    ("docs/sdk/trust-scoring.md", 1, "-", DOES_NOT_PARSE),
    ("sdk/python/CHANGELOG.md", 1, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/CREWAI_INTEGRATION.md", 9, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/LANGCHAIN_INTEGRATION.md", 9, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/MCP_INTEGRATION.md", 15, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/MCP_INTEGRATION.md", 16, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/MCP_INTEGRATION.md", 17, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/MCP_INTEGRATION.md", 19, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/MCP_INTEGRATION.md", 21, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/MCP_INTEGRATION.md", 23, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/MCP_INTEGRATION.md", 27, "-", DOES_NOT_PARSE),
    ("sdk/python/docs/VERSIONING.md", 5, "-", DOES_NOT_PARSE),
}


def _doc_paths():
    paths = {REPO_ROOT / "README.md"}
    for top in (REPO_ROOT / "docs", REPO_ROOT / "examples", SDK_DIR):
        for path in top.rglob("*.md"):
            parts = path.relative_to(top).parts
            if any(p.startswith(".") or p == "node_modules" for p in parts):
                continue
            paths.add(path)
    return sorted(paths)


def _python_blocks(text):
    """Yield (first line number, source) for each python or py block."""
    fence, lang, buf, start = None, None, [], 0
    for number, line in enumerate(text.splitlines(), 1):
        if fence is None:
            match = FENCE.match(line)
            if match:
                fence, lang, buf, start = match.group(1), match.group(2).lower(), [], number + 1
        elif line.strip().startswith(fence) and line.strip().strip(fence[0]) == "":
            if lang in ("python", "py"):
                yield start, "\n".join(buf)
            fence = None
        else:
            buf.append(line)


def _source_of(block):
    """The block's code: dedented, and only the prompt lines of a session."""
    code = textwrap.dedent(block)
    lines = code.splitlines()
    if any(line.startswith(">>>") for line in lines):
        lines = [PROMPT.sub("", line, count=1) for line in lines if PROMPT.match(line)]
        code = "\n".join(lines)
    return code


# --- reading names from source ----------------------------------------------


class _Static:
    """A name read from source. sig is None when any call is taken;
    members is None when any attribute may exist."""

    def __init__(self, sig, members):
        self.sig = sig
        self.members = members


def _stub_signature(args, drop_first):
    """The signature an ast.arguments describes; defaults stand in as None."""
    P = inspect.Parameter
    positional = args.posonlyargs + args.args
    first_default = len(positional) - len(args.defaults)
    params = []
    for index, arg in enumerate(positional):
        kind = P.POSITIONAL_ONLY if index < len(args.posonlyargs) else P.POSITIONAL_OR_KEYWORD
        params.append(P(arg.arg, kind, default=None if index >= first_default else P.empty))
    if args.vararg:
        params.append(P(args.vararg.arg, P.VAR_POSITIONAL))
    for arg, default in zip(args.kwonlyargs, args.kw_defaults):
        params.append(P(arg.arg, P.KEYWORD_ONLY, default=P.empty if default is None else None))
    if args.kwarg:
        params.append(P(args.kwarg.arg, P.VAR_KEYWORD))
    return inspect.Signature(params[1:] if drop_first else params)


def _static_of(node):
    if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
        return _Static(_stub_signature(node.args, drop_first=False), None)
    inherits = any(not (isinstance(b, ast.Name) and b.id == "object") for b in node.bases)
    members = set()
    for item in node.body:
        if isinstance(item, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
            members.add(item.name)
        elif isinstance(item, ast.Assign):
            members.update(t.id for t in item.targets if isinstance(t, ast.Name))
        elif isinstance(item, ast.AnnAssign) and isinstance(item.target, ast.Name):
            members.add(item.target.id)
    init = next((n for n in node.body if isinstance(n, ast.FunctionDef) and n.name == "__init__"), None)
    if init is not None:
        sig = _stub_signature(init.args, drop_first=True)
    else:
        sig = None if inherits else inspect.Signature()
    return _Static(sig, None if inherits else members)


def _module_file(module):
    rel = Path(*module.split(".")[1:])
    package = PKG / rel
    if (package / "__init__.py").is_file():
        return package / "__init__.py", package
    if (PKG / rel).with_suffix(".py").is_file():
        return (PKG / rel).with_suffix(".py"), None
    return None, None


def _static_resolve(module, name):
    source, package = _module_file(module)
    if source is None:
        return MISSING
    if name is None:
        return _Static(None, None)
    if package is not None and _module_file(f"{module}.{name}")[0] is not None:
        return _Static(None, None)
    tree = ast.parse(source.read_text(encoding="utf-8"))
    for node in tree.body:
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)) and node.name == name:
            return _static_of(node)
    for node in tree.body:
        if isinstance(node, ast.ImportFrom) and node.module and node.module.startswith("aim_sdk"):
            for alias in node.names:
                if (alias.asname or alias.name) == name:
                    return _static_resolve(node.module, alias.name)
    return MISSING


# --- resolving names ---------------------------------------------------------


def _from_source(module):
    return any(module == p or module.startswith(p + ".") for p in FROM_SOURCE)


def _import(module):
    try:
        return importlib.import_module(module)
    except ModuleNotFoundError as exc:
        if exc.name and (exc.name == module or module.startswith(exc.name + ".")):
            return MISSING
        raise


def _resolve(module, name=None):
    """The object `from module import name` binds, or MISSING."""
    if module != "aim_sdk" and not module.startswith("aim_sdk."):
        return MISSING
    if _from_source(module):
        return _static_resolve(module, name)
    mod = _import(module)
    if mod is MISSING or name is None:
        return mod
    if _has(mod, name):
        return getattr(mod, name)
    return MISSING


def _has(obj, attr):
    """Whether reading obj.attr works. A submodule of a module counts."""
    if isinstance(obj, _Static):
        return obj.members is None or attr in obj.members
    if hasattr(obj, attr):
        return True
    if inspect.ismodule(obj):
        return _resolve(f"{obj.__name__}.{attr}") is not MISSING
    return False


def _attr(obj, attr):
    if isinstance(obj, _Static):
        return _Static(None, None)
    if inspect.ismodule(obj) and not hasattr(obj, attr):
        return _resolve(f"{obj.__name__}.{attr}")
    return getattr(obj, attr)


def _signature(obj):
    if isinstance(obj, _Static):
        return obj.sig
    if inspect.ismodule(obj) or not callable(obj):
        return None
    try:
        return inspect.signature(obj)
    except (TypeError, ValueError):
        return None


# --- checking a block --------------------------------------------------------


def _imported_names(tree):
    """{bound name: (object, label)} for each aim_sdk import, and the gaps they make."""
    names, gaps = {}, set()
    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom) and node.level == 0 and node.module:
            if node.module.split(".")[0] != "aim_sdk":
                continue
            for alias in node.names:
                if alias.name == "*":
                    continue
                obj = _resolve(node.module, alias.name)
                label = f"{node.module}.{alias.name}"
                if obj is MISSING:
                    gaps.add((label, NOT_IMPORTABLE))
                else:
                    names[alias.asname or alias.name] = (obj, alias.name)
        elif isinstance(node, ast.Import):
            for alias in node.names:
                if alias.name.split(".")[0] != "aim_sdk":
                    continue
                obj = _resolve(alias.name)
                if obj is MISSING:
                    gaps.add((alias.name, NOT_IMPORTABLE))
                elif alias.asname:
                    names[alias.asname] = (obj, alias.name)
                else:
                    names["aim_sdk"] = (_resolve("aim_sdk"), "aim_sdk")
    return names, gaps


def _rebound(tree, imported):
    """Imported names the block also binds some other way; they are not checked."""
    bound = set()
    for node in ast.walk(tree):
        if isinstance(node, ast.Name) and isinstance(node.ctx, (ast.Store, ast.Del)):
            bound.add(node.id)
        elif isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
            bound.add(node.name)
            if not isinstance(node, ast.ClassDef):
                args = node.args
                bound.update(a.arg for a in args.posonlyargs + args.args + args.kwonlyargs)
                bound.update(a.arg for a in (args.vararg, args.kwarg) if a)
        elif isinstance(node, ast.Lambda):
            args = node.args
            bound.update(a.arg for a in args.posonlyargs + args.args + args.kwonlyargs)
        elif isinstance(node, ast.arg):
            bound.add(node.arg)
    return bound & set(imported)


def _call_gaps(node, label, sig):
    gaps = set()
    params = list(sig.parameters.values())
    if not any(p.kind is p.VAR_KEYWORD for p in params):
        accepted = {p.name for p in params if p.kind in (p.POSITIONAL_OR_KEYWORD, p.KEYWORD_ONLY)}
        for keyword in node.keywords:
            if keyword.arg is not None and keyword.arg not in accepted:
                gaps.add((f"{label}({keyword.arg}=)", UNKNOWN_KEYWORD))
    if not any(p.kind is p.VAR_POSITIONAL for p in params):
        if not any(isinstance(a, ast.Starred) for a in node.args):
            room = sum(p.kind in (p.POSITIONAL_ONLY, p.POSITIONAL_OR_KEYWORD) for p in params)
            if len(node.args) > room:
                gaps.add((f"{label}()", TOO_MANY_POSITIONAL))
    return gaps


def check_block(block):
    """The gaps in one block, as a set of (name, kind)."""
    try:
        tree = ast.parse(_source_of(block))
    except SyntaxError:
        return {("-", DOES_NOT_PARSE)}
    names, gaps = _imported_names(tree)
    for name in _rebound(tree, names):
        del names[name]
    missing_attrs = set()
    for node in ast.walk(tree):
        if (
            isinstance(node, ast.Attribute)
            and isinstance(node.ctx, ast.Load)
            and isinstance(node.value, ast.Name)
            and node.value.id in names
        ):
            obj, _ = names[node.value.id]
            if not _has(obj, node.attr):
                missing_attrs.add(id(node))
                gaps.add((f"{node.value.id}.{node.attr}", MISSING_ATTRIBUTE))
    for node in ast.walk(tree):
        if not isinstance(node, ast.Call):
            continue
        func, target, label = node.func, None, None
        if isinstance(func, ast.Name) and func.id in names:
            target, label = names[func.id][0], func.id
        elif (
            isinstance(func, ast.Attribute)
            and isinstance(func.value, ast.Name)
            and func.value.id in names
            and id(func) not in missing_attrs
        ):
            target, label = _attr(names[func.value.id][0], func.attr), f"{func.value.id}.{func.attr}"
        if target is None or target is MISSING:
            continue
        sig = _signature(target)
        if sig is not None:
            gaps |= _call_gaps(node, label, sig)
    return gaps


def _found_gaps():
    """(gaps, blocks read, {document: number of blocks}) over every document."""
    found, blocks, counts = set(), 0, {}
    for path in _doc_paths():
        document = path.relative_to(REPO_ROOT).as_posix()
        for number, (_, block) in enumerate(_python_blocks(path.read_text(encoding="utf-8")), 1):
            blocks += 1
            counts[document] = number
            for name, kind in check_block(block):
                found.add((document, number, name, kind))
    return found, blocks, counts


def test_every_documented_call_is_one_the_sdk_takes():
    found, blocks, counts = _found_gaps()
    assert blocks > 0, "no python block was found in the documents"
    new = sorted(found - KNOWN_GAPS)
    gone = sorted(
        entry for entry in KNOWN_GAPS - found if counts.get(entry[0], 0) >= entry[1]
    )
    no_block = sorted(
        entry for entry in KNOWN_GAPS - found if counts.get(entry[0], 0) < entry[1]
    )
    lines = []
    if new:
        lines.append("Calls or names the SDK refuses, not in KNOWN_GAPS (mend the document or the SDK):")
        lines += [f"    {entry!r}," for entry in new]
    if gone:
        lines.append("Entries of KNOWN_GAPS that no longer fail (drop them):")
        lines += [f"    {entry!r}," for entry in gone]
    if no_block:
        lines.append("Entries of KNOWN_GAPS whose document or block is gone (drop them):")
        lines += [f"    {entry!r}," for entry in no_block]
    assert not lines, "\n".join(lines)


def test_the_check_reports_a_wrong_keyword_and_a_block_that_does_not_parse():
    page = "\n".join([
        "Some text.",
        "```python",
        "from aim_sdk import secure",
        'agent = secure("my-first-agent", capabilities=["db:read"], private_key="k")',
        "```",
        "```py",
        "from aim_sdk import secure",
        'agent = secure("my-first-agent"',
        "```",
    ])
    gaps = [check_block(block) for _, block in _python_blocks(page)]
    assert gaps == [
        {("secure(private_key=)", UNKNOWN_KEYWORD)},
        {("-", DOES_NOT_PARSE)},
    ]


def test_the_check_reports_each_kind_of_gap():
    block = "\n".join([
        "from aim_sdk import secure, AIMClient, no_such_name",
        "import aim_sdk.no_such_module",
        "from aim_sdk.integrations.langchain import AIMCallbackHandler",
        "secure(" + ", ".join(["None"] * 30) + ")",
        "AIMClient.no_such_method",
        "AIMCallbackHandler(aim_agent=None)",
    ])
    assert check_block(block) == {
        ("aim_sdk.no_such_name", NOT_IMPORTABLE),
        ("aim_sdk.no_such_module", NOT_IMPORTABLE),
        ("secure()", TOO_MANY_POSITIONAL),
        ("AIMClient.no_such_method", MISSING_ATTRIBUTE),
        ("AIMCallbackHandler(aim_agent=)", UNKNOWN_KEYWORD),
    }


def test_the_check_accepts_calls_the_sdk_takes():
    block = textwrap.indent("\n".join([
        "from aim_sdk import secure, AIMClient",
        "import aim_sdk",
        "from aim_sdk.integrations.langchain import AIMCallbackHandler",
        'agent = secure("my-first-agent", capabilities=["db:read"])',
        'client = AIMClient.from_credentials("my-first-agent")',
        'aim_sdk.secure("b")',
        "handler = AIMCallbackHandler(agent=agent)",
    ]), "    ")
    assert check_block(block) == set()


def test_an_interactive_session_is_read_by_its_prompt_lines():
    block = "\n".join([
        ">>> from aim_sdk import secure",
        ">>> agent = secure(",
        '...     "a", private_key="k")',
        "Traceback (most recent call last):",
        "TypeError: unexpected keyword",
    ])
    assert check_block(block) == {("secure(private_key=)", UNKNOWN_KEYWORD)}
