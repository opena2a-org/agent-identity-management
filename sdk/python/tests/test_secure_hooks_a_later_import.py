"""
secure() hooks a library the program imports after the call.

secure() installed the hook of each of the four libraries (LangChain, CrewAI,
OpenAI, Anthropic) that was loaded when it was called, and no other: written
above the program's imports it installed none, and nothing said so. Now it also
puts one finder first in the import system, the one `aim-sdk run` puts there,
and a library imported later gets its hook at the end of that import.

The first test is RED before the change: the call of the library imported
after secure() is not recorded.

The libraries here are stand-ins written to a temporary folder, never the real
ones. secure() registers by the platform's token with a listener on 127.0.0.1,
so no request leaves the machine.
"""

import ast
import importlib
import importlib.machinery
import logging
import pathlib
import re
import sys
import textwrap
import types

import pytest

from aim_sdk import auto_hooks, secure, security_logging

from .test_secure_enrols_by_platform_token import (  # noqa: F401 - the two fixtures are used by name
    AGENT_ID,
    NAME,
    enrol_with,
    no_enrolment_variables,
    platform_token,
    stand_in,
)

LIBRARIES = ("openai", "anthropic", "crewai", "langchain_core", "langchain")

STAND_INS = {
    "openai/__init__.py": """
        import types

        class Completions:
            def create(self, *args, **kwargs):
                return "the answer of openai"

        resources = types.SimpleNamespace(
            chat=types.SimpleNamespace(completions=types.SimpleNamespace(Completions=Completions)))
        """,
    "anthropic/__init__.py": """
        import types

        class Messages:
            def create(self, *args, **kwargs):
                return "the answer of anthropic"

        resources = types.SimpleNamespace(messages=types.SimpleNamespace(Messages=Messages))
        """,
}


@pytest.fixture(autouse=True)
def a_program_that_has_imported_none_of_the_libraries(monkeypatch, tmp_path):
    """The stand-ins are the first on the path, none is loaded, and the import system is put back."""
    for name, source in STAND_INS.items():
        (tmp_path / name).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / name).write_text(textwrap.dedent(source), encoding="utf-8")
    monkeypatch.syspath_prepend(str(tmp_path))
    monkeypatch.setattr(sys, "meta_path", list(sys.meta_path))
    loaded = {name: sys.modules.pop(name) for name in LIBRARIES if name in sys.modules}
    yield
    for name in LIBRARIES:
        sys.modules.pop(name, None)
    sys.modules.update(loaded)


@pytest.fixture
def model_calls(monkeypatch):
    """Each model call the hooks record, as the keywords the security log is given."""
    recorded = []

    def log_agent_event(event_type, **kwargs):
        if (kwargs.get("details") or {}).get("action") == "llm_call":
            recorded.append((event_type, kwargs))

    monkeypatch.setattr(security_logging.security_logger, "log_agent_event", log_agent_event)
    return recorded


@pytest.fixture
def server(monkeypatch, stand_in):
    started = stand_in()
    enrol_with(monkeypatch, started.url, platform_token())
    return started


def finders():
    return [finder for finder in sys.meta_path if isinstance(finder, auto_hooks._HookOnImport)]


def test_a_library_imported_after_secure_is_hooked_and_its_call_is_recorded_as_one_imported_before_is(
        server, model_calls, capsys):
    before = importlib.import_module("anthropic")

    agent = secure(NAME)

    said = re.search(r"Auto-instrumented: ([a-z, ]+)", capsys.readouterr().out)
    assert said and said.group(1).strip() == "anthropic", "the line names what was hooked at the call"

    after = importlib.import_module("openai")
    assert capsys.readouterr() == ("", ""), "nothing is printed at the later import"

    assert before.resources.messages.Messages().create(model="a-model") == "the answer of anthropic"
    assert after.resources.chat.completions.Completions().create(model="a-model") == "the answer of openai"

    assert len(model_calls) == 2, "the call of the library imported after secure() is recorded too"
    (kind_before, call_before), (kind_after, call_after) = model_calls
    assert kind_after is kind_before is security_logging.AgentEventType.AGENT_ACTION
    assert call_after["agent_id"] == call_before["agent_id"] == agent.agent_id == AGENT_ID
    assert call_before["details"] == {
        "action": "llm_call", "resource": "anthropic:a-model", "method": "messages.create"}
    assert call_after["details"] == {
        "action": "llm_call", "resource": "openai:a-model", "method": "chat.completions.create"}
    assert sorted(call_after) == sorted(call_before)


def test_with_auto_hooks_false_the_import_system_is_as_it_was_and_a_later_import_is_not_hooked(
        server, model_calls):
    finders_before = list(sys.meta_path)

    secure(NAME, auto_hooks=False)

    assert sys.meta_path == finders_before
    library = importlib.import_module("openai")
    assert not hasattr(library, "_aim_hooked")
    assert library.resources.chat.completions.Completions().create(model="a-model") == "the answer of openai"
    assert model_calls == []


def test_two_calls_of_secure_then_an_import_one_finder_one_hook_and_the_import_returns(server, model_calls):
    secure(NAME)
    secure(NAME)

    assert len(finders()) == 1
    library = importlib.import_module("openai")
    assert len(finders()) == 1
    assert library.resources.chat.completions.Completions().create(model="a-model") == "the answer of openai"
    assert len(model_calls) == 1, "one hook: the one call is recorded once"


def test_secure_in_a_program_the_run_command_has_prepared_adds_no_second_finder(server, model_calls):
    # What `aim-sdk run` does in the started process before the program's first line (run_command.attach).
    auto_hooks.activate_hooks_on_import(types.SimpleNamespace(agent_id="the-agent-the-command-registered"))
    prepared = finders()
    assert len(prepared) == 1

    secure(NAME)

    assert finders() == prepared
    library = importlib.import_module("openai")
    assert library.resources.chat.completions.Completions().create(model="a-model") == "the answer of openai"
    assert [call["agent_id"] for _, call in model_calls] == ["the-agent-the-command-registered"]


class _LoaderThatTakesNoAttribute:
    __slots__ = ()

    def create_module(self, spec):
        return None

    def exec_module(self, module):
        def create(self, *args, **kwargs):
            return "the answer of openai"

        completions = types.SimpleNamespace(Completions=type("Completions", (), {"create": create}))
        module.resources = types.SimpleNamespace(chat=types.SimpleNamespace(completions=completions))


class _FinderOfThatLoader:
    def find_spec(self, fullname, path=None, target=None):
        if fullname == "openai":
            return importlib.machinery.ModuleSpec(fullname, _LoaderThatTakesNoAttribute())
        return None


def test_a_library_whose_loader_takes_no_attribute_imports_with_no_hook_and_no_error(
        server, model_calls, caplog):
    sys.meta_path.insert(0, _FinderOfThatLoader())
    secure(NAME)
    assert len(finders()) == 1 and sys.meta_path.index(finders()[0]) == 0

    with caplog.at_level(logging.WARNING, logger="aim_sdk.auto_hooks"):
        library = importlib.import_module("openai")

    assert isinstance(library.__spec__.loader, _LoaderThatTakesNoAttribute)
    assert not hasattr(library, "_aim_hooked")
    assert library.resources.chat.completions.Completions().create(model="a-model") == "the answer of openai"
    assert model_calls == []
    assert [record for record in caplog.records if record.name == "aim_sdk.auto_hooks"] == []


def test_a_later_import_whose_hook_cannot_be_installed_imports_as_it_is_with_the_one_warning(
        server, model_calls, tmp_path, caplog):
    # A library with none of the names the hook patches.
    (tmp_path / "openai" / "__init__.py").write_text("answer = 42\n", encoding="utf-8")
    importlib.invalidate_caches()
    secure(NAME)

    with caplog.at_level(logging.WARNING, logger="aim_sdk.auto_hooks"):
        library = importlib.import_module("openai")

    assert library.answer == 42
    assert not hasattr(library, "_aim_hooked")
    warnings = [record for record in caplog.records
                if record.name == "aim_sdk.auto_hooks" and record.levelno == logging.WARNING]
    assert len(warnings) == 1 and "openai" in warnings[0].getMessage()


# The rule: each hooked library gets its hook once, at the end of its first import after secure(),
# whoever starts that import: the program, a module of the SDK, or a module of the SDK that another
# one imports. A hook imports modules of the SDK, so it waits while one of them is loading.
#
# The rows are made by running the listing, not from memory: the packages of _HOOKED_PACKAGES, and
# under aim_sdk each line the search "^\s*(from|import) (<the packages>)" finds, read again as
# Python. A statement run as its module loads is driven by loading each module of the SDK that
# loads it; a statement inside a function, by calling the function; a line inside a string is an
# example and imports nothing. A line that is none of these, a function with no driver, or a
# dynamic import whose name cannot be read, fails the collection.

SDK = pathlib.Path(auto_hooks.__file__).parent
LISTING = re.compile(r"^\s*(from|import) (%s)\b" % "|".join(auto_hooks._HOOKED_PACKAGES))
INTEGRATIONS = "aim_sdk.integrations."

# A function of the SDK that imports a hooked package when it is called, and the call that drives it.
IN_A_CALL = {
    ("aim_sdk.auto_hooks", "_hook_langchain"): lambda agent: auto_hooks._hook_langchain(agent),
    ("aim_sdk.auto_hooks", "_hook_crewai"): lambda agent: auto_hooks._hook_crewai(agent),
    ("aim_sdk.auto_hooks", "_hook_openai"): lambda agent: auto_hooks._hook_openai(agent),
    ("aim_sdk.auto_hooks", "_hook_anthropic"): lambda agent: auto_hooks._hook_anthropic(agent),
    ("aim_sdk.auto_hooks", "_hook_langchain_tools"): lambda agent: auto_hooks._hook_langchain_tools(object()),
}

LANGCHAIN_CORE = {
    "langchain_core/__init__.py": "",
    "langchain_core/callbacks.py": """
        class BaseCallbackHandler:
            pass

        class CallbackManager:
            def __init__(self, handlers=None):
                self.handlers = list(handlers or [])

            def add_handler(self, handler):
                self.handlers.append(handler)
        """,
    "langchain_core/tools.py": """
        class BaseTool:
            pass

        class StructuredTool(BaseTool):
            pass
        """,
}

CREWAI = {
    "crewai.py": """
        class Crew:
            def __init__(self, tasks=()):
                self.tasks = list(tasks)
        """,
}


def _sdk_modules():
    """Each module of the SDK: its name, its file as the listing names it, and its source as Python."""
    modules = {}
    for path in sorted(SDK.rglob("*.py")):
        parts = path.relative_to(SDK).with_suffix("").parts
        name = ".".join(("aim_sdk",) + tuple(part for part in parts if part != "__init__"))
        source = path.read_text(encoding="utf-8")
        modules[name] = (f"aim_sdk/{path.relative_to(SDK).as_posix()}", path.name == "__init__.py", source,
                         ast.parse(source))
    return modules


def _names_imported(node, module, is_package, where):
    """The modules a statement or a call imports, by their full names."""
    if isinstance(node, ast.Import):
        return [alias.name for alias in node.names]
    if isinstance(node, ast.ImportFrom):
        base = node.module or ""
        if node.level:
            package = module.split(".") if is_package else module.split(".")[:-1]
            package = package[:len(package) - (node.level - 1)]
            base = ".".join(package + ([node.module] if node.module else []))
        return [base] + [f"{base}.{alias.name}" for alias in node.names]
    called = node.func if isinstance(node, ast.Call) else None
    if (getattr(called, "attr", None) or getattr(called, "id", None)) not in ("import_module", "__import__"):
        return []
    argument = node.args[0] if node.args else None
    if isinstance(argument, ast.Constant) and isinstance(argument.value, str):
        return [argument.value]
    # f"{__name__}.<a name>": a module of the SDK itself, and no hooked package.
    if isinstance(argument, ast.JoinedStr) and len(argument.values) > 1:
        first, then = argument.values[0], argument.values[1]
        if (isinstance(first, ast.FormattedValue) and getattr(first.value, "id", None) == "__name__"
                and isinstance(then, ast.Constant) and str(then.value).startswith(".")):
            return []
    raise AssertionError(f"{where}:{node.lineno}: a dynamic import whose name cannot be read; "
                         "say here whether it can import a hooked package")


def _imports_of(module, where, is_package, tree):
    """(line, the full names imported, the functions the statement stands in) for each import of a module."""
    found = []

    def read(node, functions):
        for child in ast.iter_child_nodes(node):
            names = _names_imported(child, module, is_package, where)
            if names:
                found.append((child.lineno, names, functions))
            inside = isinstance(child, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda))
            read(child, functions + (getattr(child, "name", "lambda"),) if inside else functions)

    read(tree, ())
    return found


def _lines_inside_a_string(tree):
    return {line for node in ast.walk(tree) if isinstance(node, ast.Constant) and isinstance(node.value, str)
            for line in range(node.lineno, node.end_lineno + 1)}


def first_importers():
    """One row for each (hooked package, what can start its first import): the package and that call."""
    modules = _sdk_modules()
    imports = {name: _imports_of(name, where, is_package, tree)
               for name, (where, is_package, _, tree) in modules.items()}

    # What the load of each module of the SDK loads of the SDK: its packages, and what it imports as it runs.
    loads = {name: {name.rsplit(".", count)[0] for count in range(1, name.count(".") + 1)} for name in modules}
    for name in modules:
        for _, names, functions in imports[name]:
            if not functions:
                loads[name].update(each for each in names if each in modules)
    grew = True
    while grew:
        grew = False
        for name in modules:
            more = set().union(*(loads[each] for each in loads[name])) - loads[name]
            grew = grew or bool(more)
            loads[name] |= more

    rows = [pytest.param(package, lambda agent, package=package: importlib.import_module(package),
                         id=f"{package} from the program")
            for package in auto_hooks._HOOKED_PACKAGES]
    for name, (where, _, source, tree) in modules.items():
        statements = {}
        for line, names, functions in imports[name]:
            packages = {each.split(".")[0] for each in names} & set(auto_hooks._HOOKED_PACKAGES)
            if packages:
                statements[line] = (sorted(packages), functions)
        in_a_string = _lines_inside_a_string(tree)
        for number, text in enumerate(source.splitlines(), start=1):
            assert not LISTING.match(text) or number in statements or number in in_a_string, (
                f"{where}:{number}: the listing finds {text.strip()!r}, which is read neither as an import "
                "statement nor as a line of a string: say here what imports the package there")
        for line, (packages, functions) in sorted(statements.items()):
            for package in packages:
                if functions:
                    assert len(functions) == 1 and (name, functions[0]) in IN_A_CALL, (
                        f"{where}:{line} imports {package} in {'.'.join(functions)}, which IN_A_CALL does not drive")
                    rows.append(pytest.param(package, IN_A_CALL[(name, functions[0])],
                                             id=f"{package} from {where}:{line} in {functions[0]}"))
                    continue
                # Run as the module loads: by its own import, and by that of each module that loads it.
                for loader in sorted(each for each in modules if each == name or name in loads[each]):
                    assert loader.startswith(INTEGRATIONS), (
                        f"{where}:{line} imports {package} as {loader} loads, and only an integration is "
                        "loaded again here: say here how that load is driven")
                    rows.append(pytest.param(
                        package, lambda agent, loader=loader: importlib.import_module(loader),
                        id=f"{package} from {where}:{line} as {loader} loads"))
    return rows


def _put(name, module):
    """A module of the SDK in or out of the loaded modules, and of its package."""
    parent, _, child = name.rpartition(".")
    if module is None:
        sys.modules.pop(name, None)
        if parent in sys.modules:
            vars(sys.modules[parent]).pop(child, None)
    else:
        sys.modules[name] = module
        if parent in sys.modules:
            setattr(sys.modules[parent], child, module)


@pytest.fixture
def every_library(tmp_path):
    """Stand-ins of the two agent frameworks beside the two model libraries, and no integration loaded."""
    for name, source in {**LANGCHAIN_CORE, **CREWAI}.items():
        (tmp_path / name).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / name).write_text(textwrap.dedent(source), encoding="utf-8")
    importlib.invalidate_caches()

    def loaded(prefixes):
        return [name for name in list(sys.modules) if name.startswith(prefixes)]

    parts_of_libraries = tuple(f"{name}." for name in LIBRARIES)
    kept = {name: sys.modules[name] for name in loaded(parts_of_libraries)}
    kept_of_the_sdk = {name: sys.modules[name] for name in loaded(INTEGRATIONS)}
    for name in kept:
        del sys.modules[name]
    for name in kept_of_the_sdk:
        _put(name, None)
    yield tmp_path
    for name in loaded(parts_of_libraries):
        del sys.modules[name]
    sys.modules.update(kept)
    for name in sorted(loaded(INTEGRATIONS), reverse=True):
        _put(name, None)
    for name in sorted(kept_of_the_sdk):
        _put(name, kept_of_the_sdk[name])


def _hooked_once(package, agent, model_calls):
    """The package's hook at work, once, for the agent secure() returned."""
    if package == "langchain_core":
        handlers = sys.modules["langchain_core.callbacks"].CallbackManager().handlers
        handler = sys.modules["aim_sdk.integrations.langchain.callback"].AIMCallbackHandler
        return [(type(each), each.agent) for each in handlers] == [(handler, agent)]
    if package == "crewai":
        task = types.SimpleNamespace(callback=None)
        sys.modules["crewai"].Crew(tasks=[task])
        at_work = getattr(task.callback, "__self__", None)
        callback = sys.modules["aim_sdk.integrations.crewai.callbacks"].AIMTaskCallback
        return type(at_work) is callback and at_work.agent is agent and task.callback == at_work.on_task_complete
    library = sys.modules[package]
    create = {"openai": lambda: library.resources.chat.completions.Completions().create,
              "anthropic": lambda: library.resources.messages.Messages().create}[package]()
    assert create(model="a-model") == f"the answer of {package}"
    return [call["agent_id"] for _, call in model_calls] == [agent.agent_id] and library._aim_hooked is True


@pytest.mark.parametrize("package, first_import", first_importers())
def test_each_library_is_hooked_once_at_its_first_import_whoever_starts_it(
        package, first_import, every_library, server, model_calls, caplog, capsys):
    agent = secure(NAME)
    assert not [name for name in LIBRARIES if name in sys.modules]
    capsys.readouterr()

    with caplog.at_level(logging.WARNING, logger="aim_sdk.auto_hooks"):
        first_import(agent)

    assert package in sys.modules
    assert _hooked_once(package, agent, model_calls)
    assert [record.getMessage() for record in caplog.records if record.name == "aim_sdk.auto_hooks"] == []
    assert capsys.readouterr() == ("", ""), "nothing is printed at the later import"
    assert len(finders()) == 1


def test_the_listing_reads_the_sdk_and_holds_the_import_that_was_not_hooked():
    rows = [row.id for row in first_importers()]
    assert len(rows) == len(set(rows))
    for package in auto_hooks._HOOKED_PACKAGES:
        assert f"{package} from the program" in rows
    # from aim_sdk.integrations.langchain import AIMCallbackHandler, as the first import of LangChain.
    assert [row for row in rows if row.startswith("langchain_core from aim_sdk/integrations/langchain/callback.py:")
            and row.endswith(" as aim_sdk.integrations.langchain loads")]
    assert [row for row in rows if row.startswith("crewai from aim_sdk/integrations/crewai/wrapper.py:")
            and row.endswith(" as aim_sdk.integrations.crewai loads")]


def test_a_hook_waits_until_the_outermost_module_of_the_sdk_has_loaded(every_library, server, monkeypatch):
    secure(NAME)
    installed = []
    install = auto_hooks._install_hook

    def install_and_note(framework, client):
        package = sys.modules.get("aim_sdk.integrations.langchain")
        # The last name the package binds as it loads.
        installed.append((framework, hasattr(package, "wrap_tools_with_aim")))
        return install(framework, client)

    monkeypatch.setattr(auto_hooks, "_install_hook", install_and_note)

    from aim_sdk.integrations.langchain import AIMCallbackHandler

    assert installed == [("langchain", True)], "one hook, and not before the package has loaded"
    handlers = sys.modules["langchain_core.callbacks"].CallbackManager().handlers
    assert [type(handler) for handler in handlers] == [AIMCallbackHandler]


def test_a_module_of_the_sdk_that_fails_to_import_leaves_no_hook_waiting(
        every_library, server, model_calls, caplog):
    # A CrewAI without the name the integration imports: the integration's own import fails.
    (every_library / "crewai.py").write_text("answer = 42\n", encoding="utf-8")
    importlib.invalidate_caches()
    secure(NAME)

    with caplog.at_level(logging.WARNING, logger="aim_sdk.auto_hooks"):
        with pytest.raises(ImportError, match="CrewAI is required for this integration"):
            importlib.import_module("aim_sdk.integrations.crewai")

    # The library is imported, and its hook that cannot be installed is said in the SDK's words, once.
    assert sys.modules["crewai"].answer == 42
    assert [record.getMessage() for record in caplog.records if record.name == "aim_sdk.auto_hooks"] == [
        "AIM auto-instrumentation: the crewai hook could not be installed; its calls proceed uninstrumented."]

    # Nothing is left counted: the next library is hooked at the end of its import, as usual.
    library = importlib.import_module("openai")
    assert library.resources.chat.completions.Completions().create(model="a-model") == "the answer of openai"
    assert len(model_calls) == 1


def test_a_library_that_fails_to_import_fails_as_it_would_and_is_hooked_when_it_imports(
        server, model_calls, tmp_path):
    working = (tmp_path / "openai" / "__init__.py").read_text(encoding="utf-8")
    (tmp_path / "openai" / "__init__.py").write_text("raise RuntimeError('the library cannot start')\n",
                                                     encoding="utf-8")
    importlib.invalidate_caches()
    secure(NAME)

    with pytest.raises(RuntimeError, match="the library cannot start"):
        importlib.import_module("openai")
    assert "openai" not in sys.modules

    (tmp_path / "openai" / "__init__.py").write_text(working + "\n# and now it starts\n", encoding="utf-8")
    importlib.invalidate_caches()
    library = importlib.import_module("openai")
    assert library.resources.chat.completions.Completions().create(model="a-model") == "the answer of openai"
    assert len(model_calls) == 1
