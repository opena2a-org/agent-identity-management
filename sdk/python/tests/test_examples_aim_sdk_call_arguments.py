"""
The example programs call aim_sdk functions and methods with arguments their signatures take.

A developer who runs an example that passes a keyword the SDK has renamed or dropped,
or that leaves out a required argument, meets TypeError on the first run.
test_examples_aim_sdk_methods.py holds the methods the example programs call to the
classes that have them; this file holds the arguments of those calls, and of the calls
of functions and classes, to the signatures in this tree. It reads the same programs
with that file's reader. The programs are parsed, never run, and nothing is sent.

Checked, against what inspect.signature gives for the callable:
- a call of a function or a class imported from aim_sdk; calling a class is calling
  its constructor;
- a call of a method on an object whose aim_sdk class the reader knows, or on the
  class itself, as in `AIMClient.from_credentials()`;
- a decorator written as a call, such as `@agent.perform_action(capability=...)`.

The class of an object is known as test_examples_aim_sdk_methods.py knows it, and in
two more cases, both inside one program: a function of the program without a return
annotation gives what its `return` statements give, and a parameter without an
annotation holds what the program's own calls of the function pass for it. So
`client = connect()` and then `report(client)` carry the class into `report`. This
holds for a function whose name the program defines once, outside any class.

A call is a gap when it passes a keyword the signature does not take (unless it takes
**kwargs), more positional arguments than it takes (unless it takes *args), an argument
by position and by keyword both, or leaves a required parameter unfilled. Where the call
spreads *args or **kwargs, a parameter the spread may fill is not held to be missing.

Not resolved, so not checked and not counted: a call on an object whose class the
program neither states nor passes, a call of a property or of an attribute that is not a method,
a method the class does not have (test_examples_aim_sdk_methods.py finds it), a class
whose module needs a package that is not installed, a method bound to a name before it
is called, and a callable whose signature Python cannot give.
"""

import ast
import inspect
import itertools
import textwrap
import typing
from functools import lru_cache
from pathlib import Path

import pytest

import aim_sdk

from .test_docs_python_method_calls import NOTHING, Instance, listed, sdk_object
from .test_examples_aim_sdk_methods import (
    EXAMPLE_FOLDERS,
    UNRESOLVED,
    Defined,
    ExampleReader,
    is_walked,
    tracked_programs,
)
from .test_markdown_python_imports import REPO_ROOT, SDK_ROOT, is_sdk

# (example file, line of the call, callable, what is wrong), one entry for each mismatch
# in the tree today. Mend the example or the SDK, then drop the entry.
KNOWN_GAPS = {
    # The method's parameter is verification_id; the program passes the id as audit_id, so the
    # call raises TypeError before anything is sent. One call, two mismatches.
    (
        "examples/flight-search-agent/verify_qa_complete.py", 138,
        "AIMClient.log_capability_result", "unknown keyword 'audit_id'",
    ),
    (
        "examples/flight-search-agent/verify_qa_complete.py", 138,
        "AIMClient.log_capability_result", "required 'verification_id' is not given",
    ),
}

Parameter = inspect.Parameter
BY_POSITION = (Parameter.POSITIONAL_ONLY, Parameter.POSITIONAL_OR_KEYWORD)
BY_KEYWORD = (Parameter.POSITIONAL_OR_KEYWORD, Parameter.KEYWORD_ONLY)
SPREAD = (Parameter.VAR_POSITIONAL, Parameter.VAR_KEYWORD)


# ---------------------------------------------------------------------------
# A call against a signature


def mismatches(call, signature):
    """What is wrong with the arguments of a call, an ast.Call, for a signature: a phrase each."""
    parameters = list(signature.parameters.values())
    positional = [parameter for parameter in parameters if parameter.kind in BY_POSITION]
    named = {parameter.name for parameter in parameters if parameter.kind in BY_KEYWORD}
    takes_args = any(parameter.kind is Parameter.VAR_POSITIONAL for parameter in parameters)
    takes_kwargs = any(parameter.kind is Parameter.VAR_KEYWORD for parameter in parameters)

    spread_at = [index for index, argument in enumerate(call.args) if isinstance(argument, ast.Starred)]
    given = len(call.args) - len(spread_at)  # at least this many are passed by position
    in_place = spread_at[0] if spread_at else given  # those whose position is known
    keywords = [keyword.arg for keyword in call.keywords if keyword.arg is not None]
    spreads_kwargs = len(keywords) < len(call.keywords)

    found = [f"unknown keyword {name!r}" for name in keywords if name not in named and not takes_kwargs]
    if given > len(positional) and not takes_args:
        found.append(f"{given} positional arguments where at most {len(positional)} are taken")
    filled = {parameter.name for parameter in positional[:in_place]} & named
    found += [f"{name!r} is given by position and by keyword" for name in keywords if name in filled]
    for parameter in parameters:
        if parameter.default is not Parameter.empty or parameter.kind in SPREAD:
            continue
        by_position = parameter in positional and (positional.index(parameter) < given or bool(spread_at))
        by_keyword = parameter.name in named and (parameter.name in keywords or spreads_kwargs)
        if not by_position and not by_keyword:
            found.append(f"required {parameter.name!r} is not given")
    return found


def binds(call, signature):
    """Whether Python takes the call, for one that spreads nothing; None for one that does."""
    if any(isinstance(argument, ast.Starred) for argument in call.args) or any(k.arg is None for k in call.keywords):
        return None
    try:
        signature.bind(*[None] * len(call.args), **{keyword.arg: None for keyword in call.keywords})
    except TypeError:
        return False
    return True


# ---------------------------------------------------------------------------
# What a call calls


class Callable(typing.NamedTuple):
    """A callable of the SDK as the gaps name it, and the signature a call of it has to fit."""

    name: str
    kind: str  # "function", "constructor" or "method"
    signature: inspect.Signature


def signature_of(called):
    try:
        return inspect.signature(called)
    except (TypeError, ValueError):  # written in C, or not a callable after all
        return None


def imported(called):
    """A class, a function of a module or a bound method of the SDK, as a Callable, or None."""
    if not inspect.isclass(called) and not inspect.ismethod(called):
        # A function taken off a class is a method not yet bound: its first parameter is not the caller's.
        if not inspect.isfunction(called) or "." in called.__qualname__:
            return None
    if not is_sdk(getattr(called, "__module__", None)):
        return None
    signature = signature_of(called)
    kind = "constructor" if inspect.isclass(called) else "function"
    return Callable(called.__qualname__, kind, signature) if signature else None


def method(owner, name):
    """The method of an SDK class, called on an object of it (an Instance) or on the class, or None."""
    cls, on_object = (owner.cls, True) if isinstance(owner, Instance) else (owner, False)
    if not is_sdk(cls.__module__):
        return None
    try:
        declared = inspect.getattr_static(cls, name)
    except AttributeError:
        return None
    if isinstance(declared, (classmethod, staticmethod)):
        signature = signature_of(getattr(cls, name))
    elif inspect.isfunction(declared):
        signature = signature_of(declared)
        if signature and on_object:
            signature = without_first(signature)
    else:  # a property, a class, a value
        signature = None
    return Callable(f"{cls.__name__}.{name}", "method", signature) if signature else None


def without_first(signature):
    """The signature a method has on an object: what stands for the object is filled."""
    parameters = list(signature.parameters.values())
    if parameters and parameters[0].kind in BY_POSITION:
        return signature.replace(parameters=parameters[1:])
    return signature if parameters and parameters[0].kind is Parameter.VAR_POSITIONAL else None


FUNCTION = (ast.FunctionDef, ast.AsyncFunctionDef)


def own_functions(tree):
    """{name: function} of the functions a program defines outside any class, under a name it defines once."""
    functions = [node for node in ast.walk(tree) if isinstance(node, FUNCTION)]
    methods = {node for cls in ast.walk(tree) if isinstance(cls, ast.ClassDef) for node in cls.body}
    names = [function.name for function in functions]
    return {f.name: f for f in functions if names.count(f.name) == 1 and f not in methods}


class ArgumentReader(ExampleReader):
    """Reads a program as ExampleReader does, and keeps what each call calls.

    learned is what the program's own functions return and are passed, kept from one
    reading of the program to the next: {function: what it returns} and
    {(its arguments, name): what the program's calls pass for that parameter}.
    """

    def __init__(self, tree, attributes, learned):
        super().__init__(tree, attributes)
        self.learned = learned
        self.called = {}  # ast.Call -> the Callables it may call
        self.own = own_functions(tree)
        self.function_of = {  # an inner function comes after the outer one, and takes its own
            node: function
            for function in ast.walk(tree) if isinstance(function, FUNCTION)
            for node in ast.walk(function) if isinstance(node, (ast.Return, ast.Yield, ast.YieldFrom))
        }
        generators = {f for node, f in self.function_of.items() if not isinstance(node, ast.Return)}
        self.gives_what_it_returns = set(self.own.values()) - generators  # a generator gives a generator

    def learn(self, key, value):
        self.learned[key] = self.learned.get(key, NOTHING) | (self.held_by(value) if value is not None else NOTHING)

    def visit_Call(self, node):
        self.called[node] = self.callables(node.func)
        self.pass_on(node)
        super().visit_Call(node)

    def pass_on(self, call):
        """A function of the program is passed what this call of it passes."""
        function = self.own.get(call.func.id) if isinstance(call.func, ast.Name) else None
        if function is None or not any(isinstance(held, Defined) for held in self.held_by(call.func)):
            return
        arguments = function.args
        in_place = list(itertools.takewhile(lambda argument: not isinstance(argument, ast.Starred), call.args))
        passed = list(zip([each.arg for each in arguments.posonlyargs + arguments.args], in_place))
        named = {each.arg for each in arguments.args + arguments.kwonlyargs}
        passed += [(keyword.arg, keyword.value) for keyword in call.keywords if keyword.arg in named]
        for name, value in passed:
            self.learn((arguments, name), value)

    def visit_Return(self, node):
        function = self.function_of.get(node)
        if function in self.gives_what_it_returns:
            self.learn(function, node.value)
        self.generic_visit(node)

    def shadow(self, arguments):
        super().shadow(arguments)
        for argument in [*arguments.posonlyargs, *arguments.args, *arguments.kwonlyargs]:
            if argument.annotation is None and (arguments, argument.arg) in self.learned:
                self.env[argument.arg] = UNRESOLVED | self.learned[arguments, argument.arg]

    def visit_FunctionDef(self, node):
        super().visit_FunctionDef(node)
        if node.returns is None and self.own.get(node.name) is node:
            self.env[node.name] = frozenset([Defined(UNRESOLVED | self.learned.get(node, NOTHING))])

    visit_AsyncFunctionDef = visit_FunctionDef

    def callables(self, function):
        if isinstance(function, ast.Attribute) and function not in self.class_of:
            owners = self.held_by(function.value)
            modules = [owner for owner in owners if inspect.ismodule(owner) and is_sdk(owner.__name__)]
            found = [imported(each) for module in modules for each in sdk_object(module.__name__, function.attr)]
            found += [
                method(owner, function.attr)
                for owner in owners
                if isinstance(owner, Instance) or inspect.isclass(owner)
            ]
        else:
            found = [imported(each) for each in self.held_by(function)]
        return sorted({each for each in found if each}, key=lambda each: each.name)


# ---------------------------------------------------------------------------
# The calls in the programs


class Checked(typing.NamedTuple):
    file: str
    line: int
    callable: str
    kind: str
    decorator: bool
    wrong: tuple  # a phrase for each mismatch
    binds: typing.Optional[bool]  # what Python itself says of the call; None when it spreads

    @property
    def gaps(self):
        return [(self.file, self.line, self.callable, phrase) for phrase in self.wrong]

    def __str__(self):
        return f"{self.file}:{self.line}: {self.callable}: {'; '.join(self.wrong) or 'fits'}"


def calls_in(file, source):
    """The calls of SDK callables a program makes, each against its signature, by line."""
    tree = ast.parse(source, filename=file)
    attributes, learned, before = {}, {}, None
    while (attributes, learned) != before:  # until every self.<name>, return and parameter is known
        before = dict(attributes), dict(learned)
        reader = ArgumentReader(tree, attributes, learned)
        reader.read(tree)
    decorators = {each for node in ast.walk(tree) for each in getattr(node, "decorator_list", [])}
    checked = [
        Checked(
            file, call.lineno, called.name, called.kind, call in decorators,
            tuple(mismatches(call, called.signature)), binds(call, called.signature),
        )
        for call, callables in reader.called.items()
        for called in callables
    ]
    return sorted(checked, key=lambda each: (each.line, each.callable))


class Survey(typing.NamedTuple):
    programs: int
    calls: list

    @property
    def gaps(self):
        return [gap for call in self.calls for gap in call.gaps]

    def __str__(self):
        wrong = [call for call in self.calls if call.wrong]
        return (
            f"example programs read: {self.programs}, calls resolved and checked: {len(self.calls)}, "
            f"calls with a mismatch: {len(wrong)}, mismatches: {len(self.gaps)}\n{listed(wrong)}"
        )


@lru_cache(maxsize=None)
def survey():
    files = [file for file in tracked_programs() if is_walked(file)]
    calls = [call for file in files for call in calls_in(file, (REPO_ROOT / file).read_text(encoding="utf-8"))]
    return Survey(len(files), calls)


def shown(gap):
    file, line, called, phrase = gap
    return f"{file}:{line}: {called}: {phrase}"


# ---------------------------------------------------------------------------
# The programs against the SDK


def test_every_call_fits_its_signature_or_is_listed_as_a_gap():
    assert Path(aim_sdk.__file__).resolve().parent == SDK_ROOT / "aim_sdk", "another SDK than this tree's is installed"
    found = survey()
    unlisted = [shown(gap) for gap in found.gaps if gap not in KNOWN_GAPS]
    assert not unlisted, (
        "the example programs call the SDK with arguments its signatures do not take "
        f"(mend the example or the SDK, or list the call in KNOWN_GAPS):\n{listed(unlisted)}\n{found}"
    )


def test_every_listed_gap_is_still_a_gap():
    assert all(len(gap) == 4 and str(gap[3]).strip() for gap in KNOWN_GAPS), (
        "each gap is (file, line, callable, what is wrong)"
    )
    found = survey()
    gone = [shown(gap) for gap in sorted(KNOWN_GAPS) if gap not in found.gaps]
    assert not gone, f"KNOWN_GAPS lists what is no longer a gap (drop the entry):\n{listed(gone)}\n{found}"


def test_the_walk_resolves_calls_in_every_folder(capsys):
    with capsys.disabled():  # the counts are shown when the test passes too
        print(f"\n{survey()}")
    calls = survey().calls
    assert len(calls) > 0, "no call of an aim_sdk callable was resolved in the example programs"
    empty = [folder for folder in EXAMPLE_FOLDERS if not any(call.file.startswith(f"{folder}/") for call in calls)]
    assert not empty, f"no call of an aim_sdk callable was resolved in these folders:\n{listed(empty)}"


def test_each_kind_of_call_is_among_those_resolved():
    calls = survey().calls
    kinds = {call.kind for call in calls} | {"decorator written as a call" for call in calls if call.decorator}
    missing = {"function", "constructor", "method", "decorator written as a call"} - kinds
    assert not missing, f"the walk resolves no call of a\n{listed(sorted(missing))}\n{survey()}"


def test_python_agrees_on_every_call_that_spreads_nothing():
    """Signature.bind is Python's own answer; the checker has to give the same one."""
    apart = [call for call in survey().calls if call.binds is not None and call.binds is bool(call.wrong)]
    assert not apart, f"the checker and inspect.Signature.bind disagree on:\n{listed(apart)}"


# ---------------------------------------------------------------------------
# The checker, on planted programs

IMPORTS = "from aim_sdk import AIMClient, register_agent, secure\nfrom aim_sdk.a2a import A2AClient\n"
SECURE = aim_sdk.secure.__qualname__  # secure() is another name of a function; a gap names the function


def planted(program):
    calls = calls_in("planted.py", IMPORTS + textwrap.dedent(program).lstrip("\n"))
    apart = [call for call in calls if call.binds is not None and call.binds is bool(call.wrong)]
    assert not apart, f"the checker and inspect.Signature.bind disagree on:\n{listed(apart)}"
    return calls


def reported(program):
    """[(line, callable, what is wrong)] of a planted program; its imports are lines 1 and 2."""
    return [gap[1:] for call in planted(program) for gap in call.gaps]


def test_an_unknown_keyword_is_reported():
    assert reported("""
        agent = secure("planted")
        agent.verify_action("db:read", no_such_keyword=1)
    """) == [(4, "AIMClient.verify_action", "unknown keyword 'no_such_keyword'")]


def test_a_surplus_positional_argument_is_reported():
    taken = len(inspect.signature(aim_sdk.AIMClient.get_trust_score).parameters) - 1  # less self
    surplus = ", ".join(["1"] * (taken + 1))
    assert reported(f"""
        agent = secure("planted")
        agent.get_trust_score({surplus})
    """) == [(4, "AIMClient.get_trust_score", f"{taken + 1} positional arguments where at most {taken} are taken")]


def test_a_missing_required_argument_is_reported():
    first = list(inspect.signature(aim_sdk.AIMClient.verify_action).parameters.values())[1]  # after self
    assert first.default is Parameter.empty, "verify_action no longer has a required first parameter; plant another"
    assert reported("""
        agent = secure("planted")
        agent.verify_action()
    """) == [(4, "AIMClient.verify_action", f"required {first.name!r} is not given")]


def test_a_correct_call_reports_nothing():
    calls = planted("""
        agent = secure("planted")
        agent.verify_action("db:read")
        agent.get_trust_score()

        @agent.perform_action(capability="db:read")
        def read():
            pass
    """)
    assert [(call.line, call.callable, call.kind, call.decorator, call.wrong) for call in calls] == [
        (3, SECURE, "function", False, ()),
        (4, "AIMClient.verify_action", "method", False, ()),
        (5, "AIMClient.get_trust_score", "method", False, ()),
        (7, "AIMClient.perform_action", "method", True, ()),
    ]




@pytest.mark.parametrize("program, called", [
    ("secure('a', nope=1)", SECURE),
    ("register_agent('a', nope=1)", aim_sdk.register_agent.__qualname__),
    ("A2AClient(client, nope=1)", "A2AClient"),
    ("import aim_sdk\naim_sdk.secure('a', nope=1)", SECURE),
    ("import aim_sdk.a2a as a\na.A2AClient(client, nope=1)", "A2AClient"),
    ("x = secure('a')\nx.verify_action('db:read', nope=1)", "AIMClient.verify_action"),
    ("secure('a').verify_action('db:read', nope=1)", "AIMClient.verify_action"),
    ("x = secure('a')\n@x.perform_action(capability='db:read', nope=1)\ndef f(): pass", "AIMClient.perform_action"),
    ("def f(x: AIMClient):\n    x.verify_action('db:read', nope=1)", "AIMClient.verify_action"),
    ("class A:\n    def __init__(self):\n        self.x = secure('a')\n    def f(self):\n"
     "        self.x.verify_action('db:read', nope=1)", "AIMClient.verify_action"),
    ("def made():\n    return secure('a')\nmade().verify_action('db:read', nope=1)", "AIMClient.verify_action"),
    ("def use(x):\n    x.verify_action('db:read', nope=1)\nuse(secure('a'))", "AIMClient.verify_action"),
    ("def use(a, *, x=None):\n    x.verify_action('db:read', nope=1)\nuse(1, x=secure('a'))",
     "AIMClient.verify_action"),
    ("def main():\n    x = made()\n    if x:\n        use(1, x)\n"
     "def use(a, x):\n    x.verify_action('db:read', nope=1)\n"
     "def made():\n    try:\n        return secure('a')\n    except Exception:\n        return None",
     "AIMClient.verify_action"),
    ("x = secure('a')\nAIMClient.verify_action(x, 'db:read', nope=1)", "AIMClient.verify_action"),
    ("AIMClient.from_credentials('a', nope=1)", "AIMClient.from_credentials"),
    ("AIMClient('a', nope=1)", "AIMClient"),
])
def test_an_unknown_keyword_is_found_in(program, called):
    assert [(name, phrase) for _, name, phrase in reported(program)] == [(called, "unknown keyword 'nope'")]


@pytest.mark.parametrize("program", [
    "def f(x):\n    x.verify_action(nope=1)",
    "def f(x):\n    x.verify_action(nope=1)\nf(other())",
    "def f(x: str):\n    x.verify_action(nope=1)\nf(secure('a'))",
    "def f(x):\n    x.verify_action(nope=1)\ndef f(y): pass\nf(secure('a'))",
    "class A:\n    def f(self, x):\n        x.verify_action(nope=1)\n    def g(self):\n        f(secure('a'))",
    "def made():\n    def inner():\n        return secure('a')\nmade().verify_action(nope=1)",
    "def made() -> str:\n    return secure('a')\nmade().verify_action(nope=1)",
    "def made():\n    yield 1\n    return secure('a')\nmade().verify_action(nope=1)",
    "x = secure('a')\nx = other()\nx.verify_action(nope=1)",
    "x = secure('a')\nx.no_such_method(nope=1)",
    "x = secure('a')\nx.agent_id(nope=1)",
    "x = secure('a')\ncheck = x.verify_action\ncheck(nope=1)",
    "from elsewhere import secure\nsecure('a', nope=1)",
    "def secure(name): pass\nsecure('a', nope=1)",
    "from aim_sdk import not_there\nnot_there(nope=1)",
    "import requests\nrequests.get('http://localhost', nope=1)",
])
def test_a_call_that_does_not_resolve_is_not_checked_and_not_counted(program):
    assert [call for call in planted(program) if call.callable != SECURE] == []


def sample(a, b=None, /, c=None, *, d, e=None):
    pass


def sample_open(a, *args, **kwargs):
    pass


@pytest.mark.parametrize("function, call, wrong", [
    (sample, "f(1, d=1)", []),
    (sample, "f(1, 2, 3, d=1, e=1)", []),
    (sample, "f(1)", ["required 'd' is not given"]),
    (sample, "f(d=1)", ["required 'a' is not given"]),
    (sample, "f(a=1, d=1)", ["unknown keyword 'a'", "required 'a' is not given"]),
    (sample, "f(1, 2, 3, 4, d=1)", ["4 positional arguments where at most 3 are taken"]),
    (sample, "f(1, 2, 3, c=3, d=1)", ["'c' is given by position and by keyword"]),
    (sample, "f(1, x=1, d=1)", ["unknown keyword 'x'"]),
    (sample, "f(*some)", ["required 'd' is not given"]),
    (sample, "f(**some)", ["required 'a' is not given"]),
    (sample, "f(*some, **more)", []),
    (sample, "f(1, 2, 3, 4, *some, **more)", ["4 positional arguments where at most 3 are taken"]),
    (sample, "f(*some, x=1, d=1)", ["unknown keyword 'x'"]),
    (sample, "f(1, 2, *some, c=3, d=1)", []),
    (sample, "f(1, 2, 3, *some, c=3, d=1)", ["'c' is given by position and by keyword"]),
    (sample_open, "f(1, 2, 3, x=1, a=2)", ["'a' is given by position and by keyword"]),
    (sample_open, "f(1, 2, 3, x=1)", []),
    (sample_open, "f(x=1)", ["required 'a' is not given"]),
])
def test_what_is_wrong_with_a_call(function, call, wrong):
    node, signature = ast.parse(call).body[0].value, inspect.signature(function)
    assert mismatches(node, signature) == wrong
    assert binds(node, signature) in (None, not wrong)


class Sample:
    def plain(self, a):
        pass

    @classmethod
    def made(cls, a):
        pass

    @staticmethod
    def free(a):
        pass

    @property
    def read(self):
        return print

    def no_object():
        pass

    value = print


Sample.__module__ = "aim_sdk.planted"  # what method() takes for a class of the SDK


@pytest.mark.parametrize("owner, name, parameters", [
    (Instance(Sample), "plain", ["a"]),
    (Sample, "plain", ["self", "a"]),
    (Instance(Sample), "made", ["a"]),
    (Sample, "made", ["a"]),
    (Instance(Sample), "free", ["a"]),
    (Sample, "free", ["a"]),
    (Sample, "no_object", []),
])
def test_a_method_has_the_signature_its_caller_meets(owner, name, parameters):
    found = method(owner, name)
    assert (found.name, found.kind, list(found.signature.parameters)) == (f"Sample.{name}", "method", parameters)


@pytest.mark.parametrize("owner, name", [
    (Instance(Sample), "read"),
    (Instance(Sample), "value"),
    (Instance(Sample), "no_object"),
    (Instance(Sample), "nope"),
    (Instance(dict), "get"),
])
def test_what_is_not_a_method_of_an_sdk_class_does_not_resolve(owner, name):
    assert method(owner, name) is None


def test_the_list_is_held_both_ways(monkeypatch):
    found = Survey(1, planted("x = secure('a')\nx.verify_action('db:read', nope=1)\nx.get_trust_score()"))
    monkeypatch.setitem(globals(), "survey", lambda: found)
    gone = ("planted.py", 4, "AIMClient.verify_action", "unknown keyword 'gone'")
    monkeypatch.setitem(globals(), "KNOWN_GAPS", {gone})
    assert "calls resolved and checked: 3, calls with a mismatch: 1, mismatches: 1" in str(found)
    with pytest.raises(AssertionError, match=r"planted\.py:4: AIMClient\.verify_action: unknown keyword 'nope'"):
        test_every_call_fits_its_signature_or_is_listed_as_a_gap()
    with pytest.raises(AssertionError, match=r"planted\.py:4: AIMClient\.verify_action: unknown keyword 'gone'"):
        test_every_listed_gap_is_still_a_gap()
    monkeypatch.setitem(globals(), "KNOWN_GAPS", {gone[:3] + ("unknown keyword 'nope'",)})
    test_every_call_fits_its_signature_or_is_listed_as_a_gap()
    test_every_listed_gap_is_still_a_gap()
