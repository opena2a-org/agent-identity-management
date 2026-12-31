"""
Every member the Markdown's Python code uses on an aim_sdk object is one its class has.

A reader who copies `agent = secure(...)` and then a method the SDK does not have
meets AttributeError on the first try. test_markdown_python_imports.py holds the
names the Markdown imports; this file holds what the code then reads and calls on
them. It reads the same pages and finds the Python blocks the same way, with that
file's own functions.

Followed, in each block:
- a name assigned from a call of secure(), whether or not the block shows its
  import. Its class is the one secure()'s return annotation names;
- a name assigned from a call of a class imported from aim_sdk or a submodule,
  and the name in `with ... as name`;
- a name an import binds to aim_sdk or one of its submodules.
A page is read from top to bottom like one session: a name bound in one block
keeps its meaning in the next, as in the README, whose first block binds `agent`
and whose second uses it. A name bound to something else, a parameter of the same
name included, is no longer followed. Where branches bind a name differently, the
member has to exist on each SDK class it may hold.

Checked: every attribute read on such a name, so every method call and decorator
too. A member exists when the class or a base class has it, when it is a field of
a dataclass, or when a method assigns it as `self.<name>`.

Not followed: what any other call returns (`AIMClient.from_credentials(...)`
included), an attribute (`self.agent.x`), a caught exception, a name the page
never binds, and an attribute of a class itself (`AgentType.CLAUDE`), which
test_documented_calls_are_accepted.py checks.

Each failure message gives the counts, the blocks that do not parse and the
members that cannot be decided: those of a class with a __getattr__. A class whose
module needs a package that is not installed is read from its source, and there a
member the class does not have itself cannot be decided when it has a base class.

Nothing here calls secure() or builds a client: aim_sdk is imported and inspected.
"""

import ast
import dataclasses
import importlib
import importlib.util
import inspect
import textwrap
import typing
from functools import lru_cache
from pathlib import Path

import pytest

import aim_sdk

from .test_markdown_python_imports import (
    PROMPT,
    REPO_ROOT,
    SESSION,
    is_sdk,
    markdown_files,
    parsed,
    python_blocks,
)

# Not read: dependency and build folders, and the pages that describe past releases.
LEFT_OUT = (
    "node_modules/", ".venv/", ".git/", "dist/", "build/", "target/",
    "CHANGELOG.md", "docs/releases/",
)

# (Markdown file, expression) of a member the class lacks -> what the SDK has in its place.
KNOWN_GAPS = {
    # None today. An entry is (file, "agent.member"): "what the SDK has in its place, if anything",
}


# ---------------------------------------------------------------------------
# The SDK


class Instance(typing.NamedTuple):
    """An object of an SDK class."""

    cls: type


class NotLoaded(typing.NamedTuple):
    """A class whose module needs a package that is not installed, and an object of it."""

    module: str
    name: str


def secure_returns():
    """The class secure()'s return annotation names."""
    return typing.get_type_hints(aim_sdk.secure).get("return")


@lru_cache(maxsize=None)
def class_in_source(module, name):
    """The class as the source of a module, or of its package, declares it, or None."""
    folder = Path(importlib.util.find_spec(module).origin).parent
    trees = [ast.parse(path.read_text(encoding="utf-8")) for path in sorted(folder.glob("*.py"))]
    declared = (node for tree in trees for node in tree.body if isinstance(node, ast.ClassDef) and node.name == name)
    return next(declared, None)


def sdk_object(module, name=None):
    """What an import binds, as a set of one, or of none when the SDK does not have it.

    A name the SDK does not have is a finding of test_markdown_python_imports.py.
    """
    try:
        found = importlib.import_module(module)
        if name is None:
            return frozenset([found])
        if hasattr(found, name):
            return frozenset([getattr(found, name)])
        return frozenset([importlib.import_module(f"{module}.{name}")])
    except ImportError as error:
        if isinstance(error, ModuleNotFoundError) and is_sdk(error.name):
            return frozenset()
        if not needs_a_package(error):
            raise
        return frozenset([NotLoaded(module, name)] if name and class_in_source(module, name) else [])


def needs_a_package(error):
    """Whether an import failed because a package other than the SDK is not installed."""
    while error and not isinstance(error, ModuleNotFoundError):
        error = error.__cause__ or error.__context__
    return error is not None and not is_sdk(error.name)


def methods_of(declared):
    return [node for node in declared.body if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef))]


def assigned_on_self(declared):
    """The names the methods of a class, given as its syntax tree, assign as self.<name>."""
    nodes = [node for method in methods_of(declared) for node in ast.walk(method)]
    declared_only = {id(node.target) for node in nodes if isinstance(node, ast.AnnAssign) and node.value is None}
    return {
        node.attr
        for node in nodes
        if isinstance(node, ast.Attribute)
        and isinstance(node.ctx, ast.Store)
        and isinstance(node.value, ast.Name)
        and node.value.id == "self"
        and id(node) not in declared_only
    }


@lru_cache(maxsize=None)
def own_members(cls):
    """What a loaded class has itself, its base classes left aside."""
    try:
        declared = ast.parse(textwrap.dedent(inspect.getsource(cls))).body[0]
    except (TypeError, OSError):  # a class written in C
        return set(vars(cls))
    return set(vars(cls)) | assigned_on_self(declared)


def has_member_in_source(declared, name):
    methods = {method.name for method in methods_of(declared)}
    if "__getattr__" in methods:
        return None
    if name in methods | assigned_on_self(declared):
        return True
    return None if declared.bases else False


def has_member(owner, name):
    """True or False, or None when it cannot be decided."""
    if inspect.ismodule(owner):
        return bool(sdk_object(owner.__name__, name))
    if isinstance(owner, NotLoaded):
        return has_member_in_source(class_in_source(*owner), name)
    classes = owner.cls.__mro__
    if any("__getattr__" in vars(cls) for cls in classes):
        return None
    if dataclasses.is_dataclass(owner.cls) and name in {field.name for field in dataclasses.fields(owner.cls)}:
        return True
    return any(name in own_members(cls) for cls in classes)


def shown_owner(owner):
    if inspect.ismodule(owner):
        return f"module {owner.__name__}"
    if isinstance(owner, NotLoaded):
        return f"{owner.module}.{owner.name}"
    return f"{owner.cls.__module__}.{owner.cls.__name__}"


# ---------------------------------------------------------------------------
# The Markdown


class Use(typing.NamedTuple):
    """One attribute read on a name bound to an SDK object."""

    file: str
    line: int
    expression: str
    owner: object
    exists: typing.Optional[bool]  # None: cannot be decided

    def __str__(self):
        return f"{self.file}:{self.line}: {self.expression} on {shown_owner(self.owner)}"


NOTHING = frozenset()  # bound, but not to anything of the SDK


def dotted(node):
    """`a.b.c` as written, of a name and the attributes read on it."""
    return node.id if isinstance(node, ast.Name) else f"{dotted(node.value)}.{node.attr}"


def either(*envs):
    """What each name may hold after any one of several branches."""
    names = {name for env in envs for name in env}
    return {name: NOTHING.union(*(env.get(name, NOTHING) for env in envs)) for name in names}


class BlockReader(ast.NodeVisitor):
    """Reads a block in the order it runs; env maps each name to what it may hold."""

    def __init__(self, env):
        self.env = env
        self.functions = []  # (function, env where it is defined), read when the block has run
        self.uses = []  # (line, expression, owner, member)

    def read(self, tree):
        self.run(tree.body)
        after_block = self.env
        while self.functions:
            function, env = self.functions.pop(0)
            # A name bound only after the function is what the function finds when it is called.
            self.env = {**after_block, **{name: held for name, held in env.items() if held or name not in after_block}}
            self.shadow(function.args)
            self.run(function.body)
        self.env = after_block

    def run(self, nodes, env=None):
        """Visit the nodes, from env when one is given, and return the env they leave."""
        if env is not None:
            self.env = dict(env)
        for node in nodes:
            self.visit(node)
        return self.env

    def held_by(self, node):
        """The SDK objects an expression may give."""
        if isinstance(node, ast.Name):
            return self.env.get(node.id, NOTHING)
        if isinstance(node, ast.Await):
            return self.held_by(node.value)
        if isinstance(node, ast.Attribute):
            modules = [owner for owner in self.held_by(node.value) if inspect.ismodule(owner)]
            return NOTHING.union(*(sdk_object(module.__name__, node.attr) for module in modules))
        if isinstance(node, ast.Call):
            return NOTHING.union(*(self.returned_by(called) for called in self.held_by(node.func)))
        return NOTHING

    @staticmethod
    def returned_by(called):
        if called is aim_sdk.secure:
            return {Instance(secure_returns())}
        if inspect.isclass(called):
            return {Instance(called)}
        return {called} if isinstance(called, NotLoaded) else NOTHING

    def bind(self, target, value):
        if isinstance(target, ast.Name):
            self.env[target.id] = self.held_by(value)
        elif isinstance(target, (ast.Tuple, ast.List)):
            values = getattr(value, "elts", [])
            paired = len(values) == len(target.elts) and not any(isinstance(e, ast.Starred) for e in target.elts)
            for index, element in enumerate(target.elts):
                self.bind(element, values[index] if paired else None)
        elif isinstance(target, ast.Starred):
            self.bind(target.value, None)
        else:  # an attribute or an item of something: what stands before it is read
            self.visit(target)

    def shadow(self, arguments):
        self.env.update((node.arg, NOTHING) for node in ast.walk(arguments) if isinstance(node, ast.arg))

    def visit_Attribute(self, node):
        if isinstance(node.ctx, ast.Load) and isinstance(node.value, (ast.Name, ast.Attribute)):
            for owner in self.held_by(node.value):
                if inspect.ismodule(owner) or isinstance(owner, (Instance, NotLoaded)):
                    self.uses.append((node.lineno, dotted(node), owner, node.attr))
        self.generic_visit(node)

    def visit_Import(self, node):
        for alias in node.names:
            bound = alias.name if alias.asname else alias.name.split(".")[0]
            self.env[alias.asname or bound] = sdk_object(bound) if is_sdk(bound) else NOTHING

    def visit_ImportFrom(self, node):
        from_sdk = node.level == 0 and is_sdk(node.module)
        for alias in node.names:
            self.env[alias.asname or alias.name] = sdk_object(node.module, alias.name) if from_sdk else NOTHING

    def visit_Assign(self, node):
        self.visit(node.value)
        for target in node.targets:
            self.bind(target, node.value)

    def visit_AnnAssign(self, node):
        self.visit(node.annotation)
        if node.value:
            self.visit(node.value)
            self.bind(node.target, node.value)

    def visit_AugAssign(self, node):
        self.visit(node.value)
        self.bind(node.target, None)

    def visit_NamedExpr(self, node):
        self.visit(node.value)
        self.bind(node.target, node.value)

    def visit_With(self, node):
        for item in node.items:
            self.visit(item.context_expr)
            if item.optional_vars:
                self.bind(item.optional_vars, item.context_expr)
        self.run(node.body)

    visit_AsyncWith = visit_With

    def visit_If(self, node):
        self.visit(node.test)
        before = self.env
        self.env = either(self.run(node.body, before), self.run(node.orelse, before))

    def visit_While(self, node):
        self.visit(node.test)
        self.run_loop(node)

    def visit_For(self, node):
        self.visit(node.iter)
        self.run_loop(node, node.target)

    visit_AsyncFor = visit_For

    def run_loop(self, node, target=None):
        before = dict(self.env)
        if target:
            self.bind(target, None)
        self.env = either(before, self.run(node.body))
        self.run(node.orelse)

    def visit_Try(self, node):
        before = dict(self.env)
        whole = self.run(node.body)
        failed = either(before, whole)
        ends = [self.run(node.orelse, whole)]
        for handler in node.handlers:
            caught = {**failed, handler.name: NOTHING} if handler.name else failed
            ends.append(self.run([handler.type] * bool(handler.type) + handler.body, caught))
        self.env = either(*ends)
        self.run(node.finalbody)

    visit_TryStar = visit_Try

    def visit_FunctionDef(self, node):
        self.run([*node.decorator_list, node.args, *([node.returns] if node.returns else [])])
        self.env[node.name] = NOTHING
        self.functions.append((node, dict(self.env)))

    visit_AsyncFunctionDef = visit_FunctionDef

    def visit_ClassDef(self, node):
        self.run([*node.decorator_list, *node.bases, *node.keywords])
        outside = self.env
        self.run(node.body, outside)
        self.env = {**outside, node.name: NOTHING}

    def visit_Lambda(self, node):
        self.visit(node.args)
        outside = self.env
        self.env = dict(outside)
        self.shadow(node.args)
        self.visit(node.body)
        self.env = outside

    def visit_ListComp(self, node):
        outside = self.env
        self.env = dict(outside)
        for generator in node.generators:
            self.visit(generator.iter)
            self.bind(generator.target, None)
            self.run(generator.ifs)
        self.run([node.key, node.value] if isinstance(node, ast.DictComp) else [node.elt])
        self.env = outside

    visit_SetComp = visit_DictComp = visit_GeneratorExp = visit_ListComp


class Survey(typing.NamedTuple):
    blocks: int
    unparsed: list  # "file:line" of the first line of each block that does not parse
    uses: list

    @property
    def gaps(self):
        return [use for use in self.uses if use.exists is False]

    @property
    def undecided(self):
        return [use for use in self.uses if use.exists is None]

    @property
    def checked(self):
        return [use for use in self.uses if use.exists is not None]

    def __str__(self):
        parts = [
            f"{self.blocks} blocks read, {len(self.unparsed)} blocks that did not parse, "
            f"{len(self.checked)} members checked, {len(self.undecided)} members not decidable, "
            f"{len(self.gaps)} gaps"
        ]
        if self.unparsed:
            parts.append("Blocks that did not parse:\n" + listed(self.unparsed))
        if self.undecided:
            parts.append("Members not decidable:\n" + listed(self.undecided))
        return "\n".join(parts)


def listed(entries):
    return "\n".join(f"    {entry}" for entry in entries)


def is_left_out(file):
    return any(f"/{entry}" in f"/{file}" for entry in LEFT_OUT)


def survey_of(pages):
    """The Survey of (file, its Markdown) pairs."""
    blocks, unparsed, uses = 0, [], []
    for file, markdown in pages:
        env = {"secure": frozenset([aim_sdk.secure])}
        for first, block in python_blocks(markdown):
            blocks += 1
            code = textwrap.dedent(block)
            tree = parsed(code) or (SESSION.search(code) and parsed(PROMPT.sub("", code)))
            if not tree:
                unparsed.append(f"{file}:{first}")
                continue
            reader = BlockReader(env)
            reader.read(tree)
            env = reader.env
            uses += sorted(
                (Use(file, first + line - 1, expression, owner, has_member(owner, member))
                 for line, expression, owner, member in reader.uses),
                key=str,
            )
    return Survey(blocks, unparsed, uses)


@lru_cache(maxsize=None)
def survey():
    files = [file for file in markdown_files() if not is_left_out(file)]
    return survey_of((file, (REPO_ROOT / file).read_text(encoding="utf-8")) for file in files)


# ---------------------------------------------------------------------------
# The Markdown against the SDK


def test_every_member_exists_or_is_listed_as_a_gap():
    found = survey()
    unlisted = [use for use in found.gaps if (use.file, use.expression) not in KNOWN_GAPS]
    assert not unlisted, (
        "the Markdown uses members the SDK's classes do not have "
        f"(mend the page or the SDK, or list the use in KNOWN_GAPS):\n{listed(unlisted)}\n{found}"
    )


def test_every_listed_gap_is_still_a_gap():
    found = survey()
    gaps = {(use.file, use.expression) for use in found.gaps}
    gone = [f"{file}: {expression}" for file, expression in KNOWN_GAPS if (file, expression) not in gaps]
    assert not gone, f"KNOWN_GAPS lists what is no longer a gap (drop the entry):\n{listed(gone)}\n{found}"
    assert all(reason.strip() for reason in KNOWN_GAPS.values()), "each gap needs its line on what the SDK has"


def test_the_readme_quick_start_is_among_the_members_checked():
    found = survey()
    agent = Instance(secure_returns())
    assert any(
        (use.file, use.expression, use.owner) == ("README.md", "agent.perform_action", agent) for use in found.checked
    ), f"README.md's agent.perform_action, on the name bound from secure(), was not checked\n{found}"


def test_secure_names_the_class_it_returns():
    assert inspect.isclass(secure_returns()), "secure() has no return annotation naming a class; this file reads it"


# ---------------------------------------------------------------------------
# The checker, on planted Markdown


def planted(*blocks):
    page = "\n".join(f"```python\n{textwrap.dedent(block).strip()}\n```" for block in blocks)
    return survey_of([("page.md", page)])


def gaps_in(*blocks):
    return [(use.line, use.expression) for use in planted(*blocks).gaps]


def test_a_method_that_does_not_exist_is_one_gap():
    found = planted("""
        from aim_sdk import secure
        agent = secure("a")
        agent.no_such_method()
    """)
    assert [str(use) for use in found.gaps] == ["page.md:4: agent.no_such_method on aim_sdk.client.AIMClient"]
    assert len(found.checked) == 1


def test_a_method_that_exists_is_no_gap():
    found = planted("""
        from aim_sdk import secure
        agent = secure("a")
        @agent.perform_action(capability="db:read")
        def read():
            pass
    """)
    assert not found.gaps
    assert [use.expression for use in found.checked] == ["agent.perform_action"]


@pytest.mark.parametrize("block", [
    "import aim_sdk\nx = aim_sdk.secure('a')\nx.nope()",
    "from aim_sdk import AIMClient as Client\nx = Client()\nx.nope()",
    "from aim_sdk.oauth import OAuthTokenManager\nx = OAuthTokenManager()\nx.nope",
    "import aim_sdk.client as c\nx = c.AIMClient()\nx.nope()",
    "from aim_sdk import AIMClient\nwith AIMClient() as x:\n    x.nope()",
    "x = secure('a')\n@x.nope('db:read')\ndef f(): pass",
    "def f():\n    return x.nope\nx = secure('a')",
    "if ready:\n    x = secure('a')\nelse:\n    x = None\nx.nope()",
    "try:\n    x = secure('a')\nexcept Exception as e:\n    raise\nx.nope()",
    "x, y = secure('a'), 1\nprint(f'{x.nope}', y.nope)",
    "x = secure('a')\nx.nope.more = [x for x in x.agent_id if x.other]",
])
def test_a_name_bound_to_an_sdk_object_is_followed(block):
    assert [expression for _, expression in gaps_in(block)] == ["x.nope"]


@pytest.mark.parametrize("block", [
    "x = secure('a')\nx = other()\nx.nope()",
    "x = secure('a')\ndef f(x):\n    x.nope()",
    "x = secure('a')\nf = lambda x: x.nope",
    "x = secure('a')\nfor x in items:\n    x.nope()",
    "from elsewhere import secure\nx = secure('a')\nx.nope()",
    "def secure(name): pass\nx = secure('a')\nx.nope()",
    "x = secure('a')\n'x.nope()'  # x.nope()",
])
def test_a_name_bound_to_something_else_is_not_followed(block):
    assert gaps_in(block) == []


def test_a_name_keeps_its_meaning_in_the_next_block_of_the_page():
    assert gaps_in("agent = secure('a')", "agent.nope()") == [(5, "agent.nope")]


def test_a_name_the_module_does_not_have_is_a_gap():
    assert gaps_in("""
        import aim_sdk
        aim_sdk.oauth.OAuthTokenManager
        aim_sdk.nope
        aim_sdk.oauth.nope
    """) == [(4, "aim_sdk.nope"), (5, "aim_sdk.oauth.nope")]


def test_a_block_that_does_not_parse_is_kept_with_its_line():
    found = planted("agent = secure('a')", "agent.nope(<your name>)")
    assert (found.blocks, found.unparsed, found.uses) == (2, ["page.md:5"], [])
    assert "2 blocks read, 1 blocks that did not parse, 0 members checked" in str(found)
    assert "page.md:5" in str(found)


class Base:
    def __init__(self):
        self.assigned, self.other = 1, 2
        self.declared: int


class Child(Base):
    @property
    def prop(self):
        return 1


class Dynamic(Child):
    def __getattr__(self, name):
        return name


@dataclasses.dataclass
class Data:
    field: int


@pytest.mark.parametrize("cls, name, exists", [
    (Child, "prop", True),
    (Child, "assigned", True),
    (Child, "declared", False),
    (Child, "nope", False),
    (Data, "field", True),
    (Dynamic, "nope", None),
])
def test_what_counts_as_a_member(cls, name, exists):
    assert has_member(Instance(cls), name) is exists


@pytest.mark.parametrize("source, exists", [
    ("class C:\n    def x(self): pass", True),
    ("class C:\n    def f(self): self.x = 1", True),
    ("class C:\n    def f(self): return self.x", False),
    ("class C(Base):\n    pass", None),
    ("class C:\n    def x(self): pass\n    def __getattr__(self, name): pass", None),
])
def test_what_counts_as_a_member_of_a_class_read_from_source(source, exists):
    assert has_member_in_source(ast.parse(source).body[0], "x") is exists


@pytest.mark.parametrize("file, left_out", [
    ("README.md", False),
    ("docs/guides/build.md", False),
    ("CHANGELOG.md", True),
    ("sdk/python/CHANGELOG.md", True),
    ("docs/releases/platform-v2.0.0.md", True),
    ("sdk/typescript/node_modules/x/README.md", True),
])
def test_which_files_are_left_out(file, left_out):
    assert is_left_out(file) is left_out


def test_the_list_is_held_both_ways(monkeypatch):
    found = planted("agent = secure('a')\nagent.nope()")
    monkeypatch.setitem(globals(), "survey", lambda: found)
    monkeypatch.setitem(globals(), "KNOWN_GAPS", {("page.md", "agent.gone"): "a reason"})
    counts = "1 blocks read, 0 blocks that did not parse, 1 members checked, 0 members not decidable, 1 gaps"
    with pytest.raises(AssertionError) as unlisted:
        test_every_member_exists_or_is_listed_as_a_gap()
    assert "page.md:3: agent.nope on aim_sdk.client.AIMClient" in str(unlisted.value)
    assert counts in str(unlisted.value)
    with pytest.raises(AssertionError) as gone:
        test_every_listed_gap_is_still_a_gap()
    assert "page.md: agent.gone" in str(gone.value)
    assert counts in str(gone.value)
