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

import importlib
import importlib.machinery
import logging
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
