"""
Every method the example programs call on an aim_sdk object is one its class has.

A developer who runs an example that calls a method the SDK does not have meets
AttributeError. test_docs_python_method_calls.py holds the Python in the Markdown
to the SDK; this file holds the example programs to it, with that file's reader.
The programs are parsed, never run.

Checked: every method call, and every decorator, on
- an object made by calling a class or a function imported from aim_sdk, or a method
  of such an object. What a function returns is what its return annotation names;
- a parameter, or the result of a function the program defines, annotated with an
  aim_sdk class;
- `self.<name>`, when a method of the same class assigns it one of the above;
- a class imported from aim_sdk itself, as in `AIMClient.from_credentials()`.

Skipped, and counted in the output: a call on something that may be an aim_sdk object
but whose class the program does not state. That is a parameter or a function of the
program without an annotation, what an aim_sdk function without one returns, an
attribute of an aim_sdk object, a `self.<name>` its class does not assign, and a class
that answers any name through __getattr__.

Not followed, and not counted: an item of a list or a dict, and what comes from
another module than aim_sdk, one of the example's own modules included.
"""

import ast
import inspect
import subprocess
import textwrap
import typing
from functools import lru_cache
from pathlib import Path

import pytest

import aim_sdk

from .test_docs_python_method_calls import NOTHING, BlockReader, Instance, NotLoaded, has_member, listed
from .test_markdown_python_imports import REPO_ROOT, SDK_ROOT, is_sdk

# The folders of example programs, from the repository's root. Each is read with its subfolders.
EXAMPLE_FOLDERS = ("examples", "sdk/python/examples")

# (example file, class of the receiver, method) of a call the class has no method for
# -> what the example calls, and what the class offers instead if that is plain.
KNOWN_GAPS = {
    # None today. An entry is ("examples/x/y.py", "AIMClient", "method"): "calls ...; the class has ...",
}


# ---------------------------------------------------------------------------
# What an expression may hold


class Unresolved(typing.NamedTuple):
    """Something that may be an SDK object, of a class the program does not state."""


class Defined(typing.NamedTuple):
    """A function the program defines, and what its return annotation says it gives."""

    gives: frozenset


UNRESOLVED = frozenset([Unresolved()])


def named_by(hint):
    """What an object of a resolved type annotation is."""
    if typing.get_origin(hint) is typing.Union or type(hint).__name__ == "UnionType":
        return NOTHING.union(*(named_by(each) for each in typing.get_args(hint)))
    if inspect.isclass(hint) and hint is not object:
        return frozenset([Instance(hint)]) if is_sdk(hint.__module__) else NOTHING
    return NOTHING if typing.get_origin(hint) else UNRESOLVED


def annotated_return(function):
    try:
        hints = typing.get_type_hints(function)
    except (NameError, TypeError):
        return UNRESOLVED
    return named_by(hints["return"]) if "return" in hints else UNRESOLVED


class ExampleReader(BlockReader):
    """Reads a program in the order it runs, and keeps the methods it calls."""

    def __init__(self, tree, attributes):
        super().__init__({})
        self.attributes = attributes  # {(class, name): what its methods assign to self.<name>}
        self.calls = []  # (line, receiver as written, what it may hold, method)
        self.class_of = {  # an inner class comes after the outer one, and takes its own
            node: declared
            for declared in ast.walk(tree) if isinstance(declared, ast.ClassDef)
            for node in ast.walk(declared)
            if isinstance(node, ast.Attribute) and isinstance(node.value, ast.Name) and node.value.id == "self"
        }

    def held_by(self, node):
        if not isinstance(node, ast.Attribute):
            return super().held_by(node)
        if node in self.class_of:
            return self.attributes.get((self.class_of[node], node.attr), UNRESOLVED)
        owners = [owner for owner in self.held_by(node.value) if not inspect.ismodule(owner)]
        return super().held_by(node).union(*(self.member_of(owner, node.attr) for owner in owners))

    @staticmethod
    def member_of(owner, name):
        cls = owner.cls if isinstance(owner, Instance) else owner
        member = getattr(cls, name, None) if inspect.isclass(cls) else None
        return frozenset([member]) if inspect.isroutine(member) else UNRESOLVED

    @staticmethod
    def returned_by(called):
        if isinstance(called, Unresolved):
            return UNRESOLVED
        if isinstance(called, Defined):
            return called.gives
        return annotated_return(called) if inspect.isroutine(called) else BlockReader.returned_by(called)

    def annotated(self, annotation):
        """What an annotation written in the program says; one that only mentions an SDK class does not resolve."""
        if annotation is None:
            return UNRESOLVED
        classes = [held for held in self.held_by(annotation) if inspect.isclass(held) or isinstance(held, NotLoaded)]
        if classes:
            return NOTHING.union(*(self.returned_by(cls) for cls in classes))
        nodes = ast.walk(annotation)
        named = any(self.held_by(node) for node in nodes if isinstance(node, (ast.Name, ast.Attribute)))
        return UNRESOLVED if named else NOTHING

    def bind(self, target, value):
        super().bind(target, value)
        if target in self.class_of:
            key = self.class_of[target], target.attr
            self.attributes[key] = self.attributes.get(key, NOTHING) | self.held_by(value)

    def shadow(self, arguments):
        super().shadow(arguments)
        for argument in [*arguments.posonlyargs, *arguments.args, *arguments.kwonlyargs]:
            if argument.arg not in ("self", "cls"):
                self.env[argument.arg] = self.annotated(argument.annotation)

    def keep(self, method):
        self.calls.append((method.lineno, ast.unparse(method.value), self.held_by(method.value), method.attr))

    def visit_Call(self, node):
        if isinstance(node.func, ast.Attribute):
            self.keep(node.func)
        self.generic_visit(node)

    def visit_Attribute(self, node):  # a read that is not a call is not checked
        self.generic_visit(node)

    def visit_ImportFrom(self, node):
        super().visit_ImportFrom(node)
        if node.level == 0 and is_sdk(node.module):
            for name in (alias.asname or alias.name for alias in node.names):
                self.env[name] = self.env[name] or UNRESOLVED

    def visit_FunctionDef(self, node):
        self.keep_decorators(node)
        super().visit_FunctionDef(node)
        self.env[node.name] = frozenset([Defined(self.annotated(node.returns))])

    visit_AsyncFunctionDef = visit_FunctionDef

    def visit_ClassDef(self, node):
        self.keep_decorators(node)
        super().visit_ClassDef(node)

    def keep_decorators(self, node):
        for decorator in node.decorator_list:
            if isinstance(decorator, ast.Attribute):  # one that is called is kept as a call
                self.keep(decorator)


# ---------------------------------------------------------------------------
# The calls in the programs


class Call(typing.NamedTuple):
    file: str
    line: int
    receiver: str
    cls: str  # "?" when it is not resolved
    method: str
    exists: typing.Optional[bool]  # None: skipped

    @property
    def gap(self):
        return self.file, self.cls, self.method

    def __str__(self):
        return f"{self.file}:{self.line}: {self.receiver}.{self.method}() on {self.cls}"


def calls_in(file, source):
    """The calls a program makes on SDK objects, and those that may be on one, by line."""
    tree = ast.parse(source, filename=file)
    attributes, before = {}, None
    while attributes != before:  # until every self.<name> is known, wherever it is assigned
        before = dict(attributes)
        reader = ExampleReader(tree, attributes)
        reader.read(tree)
    calls = set()
    for line, receiver, held, method in reader.calls:
        owners = {Instance(owner) if inspect.isclass(owner) else owner for owner in held}
        known = [owner for owner in owners if isinstance(owner, (Instance, NotLoaded))]
        for owner in known:
            name = owner.name if isinstance(owner, NotLoaded) else owner.cls.__name__
            calls.add(Call(file, line, receiver, name, method, has_member(owner, method)))
        if not known and UNRESOLVED & owners:
            calls.add(Call(file, line, receiver, "?", method, None))
    return sorted(calls, key=lambda call: call[:5])


class Survey(typing.NamedTuple):
    programs: int
    calls: list

    @property
    def checked(self):
        return [call for call in self.calls if call.exists is not None]

    @property
    def skipped(self):
        return [call for call in self.calls if call.exists is None]

    @property
    def gaps(self):
        return [call for call in self.calls if call.exists is False]

    def __str__(self):
        return (
            f"example programs read: {self.programs}, calls checked: {len(self.checked)}, "
            f"gaps: {len(self.gaps)}, calls skipped (class not resolved): {len(self.skipped)}\n{listed(self.skipped)}"
        )


def tracked_programs():
    tracked = subprocess.run(["git", "ls-files", "-z", "*.py"], cwd=REPO_ROOT, capture_output=True, check=True)
    return [name for name in tracked.stdout.decode("utf-8").split("\0") if name and (REPO_ROOT / name).is_file()]


def is_walked(file):
    return file.startswith(tuple(f"{folder}/" for folder in EXAMPLE_FOLDERS))


@lru_cache(maxsize=None)
def survey():
    files = [file for file in tracked_programs() if is_walked(file)]
    calls = [call for file in files for call in calls_in(file, (REPO_ROOT / file).read_text(encoding="utf-8"))]
    return Survey(len(files), calls)


# ---------------------------------------------------------------------------
# The programs against the SDK


def test_every_method_called_exists_or_is_listed_as_a_gap():
    assert Path(aim_sdk.__file__).resolve().parent == SDK_ROOT / "aim_sdk", "another SDK than this tree's is installed"
    found = survey()
    unlisted = [call for call in found.gaps if call.gap not in KNOWN_GAPS]
    assert not unlisted, (
        "the example programs call methods the SDK's classes do not have "
        f"(mend the example or the SDK, or list the call in KNOWN_GAPS):\n{listed(unlisted)}\n{found}"
    )


def test_every_listed_gap_is_still_a_gap():
    gaps = {call.gap for call in survey().gaps}
    gone = [" ".join(entry) for entry in KNOWN_GAPS if entry not in gaps]
    assert not gone, f"KNOWN_GAPS lists what is no longer a gap (drop the entry):\n{listed(gone)}"
    assert all(reason.strip() for reason in KNOWN_GAPS.values()), "each gap needs its line on what the example calls"


def test_the_walk_resolves_calls_in_every_folder(capsys):
    with capsys.disabled():  # how many calls were skipped is shown when the test passes too
        print(f"\n{survey()}")
    checked = survey().checked
    assert checked, "no call on an aim_sdk object was resolved in the example programs"
    empty = [folder for folder in EXAMPLE_FOLDERS if not any(call.file.startswith(f"{folder}/") for call in checked)]
    assert not empty, f"no call on an aim_sdk object was resolved in these folders:\n{listed(empty)}"


def test_every_folder_named_examples_is_walked():
    left = [file for file in tracked_programs() if "examples" in Path(file).parts[:-1] and not is_walked(file)]
    assert not left, f"these programs are in a folder EXAMPLE_FOLDERS does not name:\n{listed(left)}"


# ---------------------------------------------------------------------------
# The detector, on planted programs


def test_detector_catches_a_planted_missing_method():
    source = textwrap.dedent("""\
        from aim_sdk import secure
        agent = secure("planted")
        agent.get_trust_score()
        agent.no_such_method()
    """)
    calls = calls_in("planted.py", source)
    assert [(call.line, call.method, call.exists) for call in calls] == [
        (3, "get_trust_score", True),
        (4, "no_such_method", False),
    ]
    assert calls[1].gap == ("planted.py", "AIMClient", "no_such_method")


IMPORTS = "from aim_sdk import AIMClient, register_agent, secure\nfrom aim_sdk.a2a import A2AClient\n"


def verdicts(program):
    """[(receiver, class, whether the method exists)] of the calls in a planted program."""
    return [(call.receiver, call.cls, call.exists) for call in calls_in("planted.py", IMPORTS + program)]


@pytest.mark.parametrize("program, receiver, cls", [
    ("x = register_agent('a')\nx.nope()", "x", "AIMClient"),
    ("x = A2AClient(client)\nx.nope()", "x", "A2AClient"),
    ("x = secure('a')\n@x.nope('db:read')\ndef f(): pass", "x", "AIMClient"),
    ("x = secure('a')\n@x.nope\ndef f(): pass", "x", "AIMClient"),
    ("AIMClient.nope()", "AIMClient", "AIMClient"),
    ("def f(x: AIMClient):\n    x.nope()", "x", "AIMClient"),
    ("def f() -> AIMClient: pass\nx = f()\nx.nope()", "x", "AIMClient"),
    ("class A:\n    def f(self):\n        self.x.nope()\n    def __init__(self):\n        self.x = secure('a')",
     "self.x", "AIMClient"),
    ("class A:\n    def __init__(self, x):\n        self.x = None\n        self.x: AIMClient = secure('a')\n"
     "    def f(self):\n        self.x.nope()", "self.x", "AIMClient"),
])
def test_a_missing_method_is_found_on(program, receiver, cls):
    assert verdicts(program) == [(receiver, cls, False)]


@pytest.mark.parametrize("program, receiver", [
    ("def f(x):\n    x.nope()", "x"),
    ("def f(): pass\nx = f()\nx.nope()", "x"),
    ("from typing import Optional\ndef f(x: Optional[AIMClient]):\n    x.nope()", "x"),
    ("class A(B):\n    def f(self):\n        self.x.nope()", "self.x"),
    ("x = secure('a')\nx.agent_id.nope()", "x.agent_id"),
    ("from aim_sdk import not_there\nx = not_there()\nx.nope()", "x"),
])
def test_a_receiver_that_does_not_resolve_is_skipped_and_counted(program, receiver):
    assert verdicts(program) == [(receiver, "?", None)]


@pytest.mark.parametrize("program", [
    "import requests\nx = requests.Session()\nx.nope()",
    "x = secure('a')\nx = other()\nx.nope()",
    "x = secure('a')\ndef f(x: str):\n    x.nope()",
    "class A:\n    def f(self):\n        self.nope()",
    "class A:\n    def f(self):\n        self.x = secure('a')\nclass B:\n    def f(self):\n"
    "        self.x = []\n        self.x.nope()",
])
def test_what_is_not_an_sdk_object_is_left_alone(program):
    assert verdicts(program) == []


def test_the_list_is_held_both_ways(monkeypatch):
    planted = Survey(1, calls_in("planted.py", IMPORTS + "secure('a').nope()\ndef f(x):\n    x.go()"))
    monkeypatch.setitem(globals(), "survey", lambda: planted)
    monkeypatch.setitem(globals(), "KNOWN_GAPS", {("planted.py", "AIMClient", "gone"): "a reason"})
    assert "calls checked: 1, gaps: 1, calls skipped (class not resolved): 1" in str(planted)
    with pytest.raises(AssertionError, match=r"planted\.py:3: secure\('a'\)\.nope\(\) on AIMClient"):
        test_every_method_called_exists_or_is_listed_as_a_gap()
    with pytest.raises(AssertionError, match="planted.py AIMClient gone"):
        test_every_listed_gap_is_still_a_gap()
