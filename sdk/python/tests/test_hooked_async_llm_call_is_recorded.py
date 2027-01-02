"""
A model call awaited on the asynchronous client is recorded as the same call
on the synchronous client is.

The OpenAI and Anthropic hooks replaced the synchronous class's method only, so
a program that awaits its model calls was told it is instrumented and recorded
none of them. The libraries here are stand-ins with the classes the hooks
replace; the real ones are never imported.
"""

import asyncio
import inspect
import sys
import types

import pytest

from aim_sdk import security_logging
from aim_sdk.auto_hooks import activate_hooks

MODEL = "made-up-model"
METHODS = {"openai": "chat.completions.create", "anthropic": "messages.create"}


class _Client:
    agent_id = "agent-123"


class _ModelError(Exception):
    pass


def _install_stand_in(monkeypatch, library, with_async=True):
    """Put a stand-in for the library in place; return its two classes."""

    class Sync:
        def create(self, *args, **kwargs):
            if kwargs.get("fail"):
                raise kwargs["fail"]
            return ("sync-result", args, kwargs)

    class Async:
        async def create(self, *args, **kwargs):
            await asyncio.sleep(0)
            if kwargs.get("fail"):
                raise kwargs["fail"]
            return ("async-result", args, kwargs)

    name = {"openai": "Completions", "anthropic": "Messages"}[library]
    classes = types.SimpleNamespace(**{name: Sync})
    if with_async:
        setattr(classes, f"Async{name}", Async)

    module = types.ModuleType(library)
    if library == "openai":
        module.resources = types.SimpleNamespace(chat=types.SimpleNamespace(completions=classes))
    else:
        module.resources = types.SimpleNamespace(messages=classes)
    monkeypatch.setitem(sys.modules, library, module)
    return Sync, Async


@pytest.fixture
def events(monkeypatch):
    written = []
    monkeypatch.setattr(
        security_logging.security_logger,
        "log_agent_event",
        lambda event_type, **kwargs: written.append((event_type, kwargs)),
    )
    return written


def _expected_event(library):
    return (
        security_logging.AgentEventType.AGENT_ACTION,
        {
            "agent_id": "agent-123",
            "details": {
                "action": "llm_call",
                "resource": f"{library}:{MODEL}",
                "method": METHODS[library],
            },
        },
    )


both_libraries = pytest.mark.parametrize("library", ["openai", "anthropic"])


@both_libraries
def test_an_awaited_call_writes_the_event_of_the_synchronous_call(monkeypatch, events, library):
    sync_cls, async_cls = _install_stand_in(monkeypatch, library)
    assert library in activate_hooks(_Client())

    sync_cls().create(model=MODEL)
    synchronous = list(events)
    events.clear()
    result = asyncio.run(async_cls().create("positional", model=MODEL))

    assert result == ("async-result", ("positional",), {"model": MODEL})
    assert events == synchronous == [_expected_event(library)]


@both_libraries
def test_the_replaced_method_is_a_coroutine_function(monkeypatch, events, library):
    _, async_cls = _install_stand_in(monkeypatch, library)
    original = async_cls.create
    assert library in activate_hooks(_Client())

    assert async_cls.create is not original
    assert inspect.iscoroutinefunction(async_cls.create)
    assert inspect.iscoroutinefunction(async_cls().create)


@both_libraries
def test_the_event_is_written_when_the_call_is_awaited(monkeypatch, events, library):
    _, async_cls = _install_stand_in(monkeypatch, library)
    assert library in activate_hooks(_Client())

    call = async_cls().create(model=MODEL)
    assert events == []

    async def await_it():
        return await call

    asyncio.run(await_it())
    assert events == [_expected_event(library)]


@both_libraries
def test_the_originals_exception_reaches_the_caller_after_one_event(monkeypatch, events, library):
    _, async_cls = _install_stand_in(monkeypatch, library)
    assert library in activate_hooks(_Client())
    error = _ModelError("the model is overloaded")

    with pytest.raises(_ModelError) as raised:
        asyncio.run(async_cls().create(model=MODEL, fail=error))

    assert raised.value is error
    assert events == [_expected_event(library)]


@both_libraries
def test_a_failure_to_write_the_event_does_not_reach_the_program(monkeypatch, library):
    sync_cls, async_cls = _install_stand_in(monkeypatch, library)
    attempts = []

    def failing_writer(event_type, **kwargs):
        attempts.append(event_type)
        raise OSError("no space left on device")

    monkeypatch.setattr(security_logging.security_logger, "log_agent_event", failing_writer)
    assert library in activate_hooks(_Client())

    assert asyncio.run(async_cls().create(model=MODEL)) == ("async-result", (), {"model": MODEL})
    assert sync_cls().create(model=MODEL) == ("sync-result", (), {"model": MODEL})
    assert len(attempts) == 2


@both_libraries
def test_activating_the_hooks_twice_records_an_awaited_call_once(monkeypatch, events, library):
    _, async_cls = _install_stand_in(monkeypatch, library)
    assert library in activate_hooks(_Client())
    assert library in activate_hooks(_Client())

    asyncio.run(async_cls().create(model=MODEL))

    assert events == [_expected_event(library)]


def test_a_synchronous_anthropic_call_is_recorded(monkeypatch, events):
    sync_cls, _ = _install_stand_in(monkeypatch, "anthropic")
    assert "anthropic" in activate_hooks(_Client())

    assert sync_cls().create(model=MODEL) == ("sync-result", (), {"model": MODEL})
    assert events == [_expected_event("anthropic")]


@both_libraries
def test_a_library_with_the_synchronous_class_only_is_hooked(monkeypatch, events, library):
    sync_cls, _ = _install_stand_in(monkeypatch, library, with_async=False)
    assert library in activate_hooks(_Client())

    assert sync_cls().create(model=MODEL) == ("sync-result", (), {"model": MODEL})
    assert events == [_expected_event(library)]
