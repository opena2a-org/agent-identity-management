"""
Stage 3 of the ARP port (#441), first slice: the event engine (L0).

Unit tests of ``aim_sdk.telemetry.event_engine`` against the behaviour of the
TypeScript reference (``sdk/typescript/src/arp/engine/event-engine.ts`` and
``correlation.ts``): stamping and handler fan-out, rule matching (category,
severity, source, field globs, thresholds), enforcement outcomes with and
without an executor, the L2-review flag, cross-monitor correlation, and the
rejection of malformed events and rules. No network, server or guard socket is
used: the clock is a fake, and every socket constructor is made to fail.
"""
import ast
import re
import socket
import uuid
import warnings
from pathlib import Path

import pytest

import aim_sdk.telemetry as seam
from aim_sdk.telemetry.event_engine import (
    MAX_BUFFER_SIZE,
    AlertCondition,
    AlertRule,
    ARPEvent,
    CorrelationEngine,
    EnforcementResult,
    EventEngine,
    Threshold,
    _iso_from_ms,
    default_rules,
)

#: 2026-11-30T12:00:00.000Z
T0 = 1796040000000

ISO_RE = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$")


class FakeClock:
    def __init__(self, ms=T0):
        self.ms = ms

    def __call__(self):
        return self.ms


@pytest.fixture(autouse=True)
def no_sockets(monkeypatch):
    """The engine must never open a socket."""

    def refuse(*_args, **_kwargs):
        raise AssertionError("the event engine opened a socket")

    monkeypatch.setattr(socket, "socket", refuse)
    monkeypatch.setattr(socket, "create_connection", refuse)


def ev(source="process", category="normal", severity="info", description="test", data=None):
    return {
        "source": source,
        "category": category,
        "severity": severity,
        "description": description,
        "data": {} if data is None else data,
    }


def engine_with(rules, executor=None, clock=None):
    engine = EventEngine(rules, executor, now=clock or FakeClock())
    results = []
    engine.on_enforcement(results.append)
    return engine, results


def alert_rule(name="r", action="alert", **condition):
    return AlertRule(name=name, condition=AlertCondition(**condition), action=action)


class RecordingExecutor:
    def __init__(self, respond):
        self.respond = respond
        self.calls = []

    def execute(self, action, event, target_pid=None):
        self.calls.append((action, event.id))
        return self.respond(action, event)


# --------------------------------------------------------------------------- #
# Stamping and handlers
# --------------------------------------------------------------------------- #
def test_emit_stamps_the_event_and_calls_every_handler():
    engine = EventEngine([], now=FakeClock())
    seen_a, seen_b = [], []
    engine.on_event(seen_a.append)
    engine.on_event(seen_b.append)

    event = engine.emit(ev(source="network", description="Test event", data={"k": 1}))

    assert isinstance(event, ARPEvent)
    assert seen_a == [event] and seen_b == [event]
    assert uuid.UUID(event.id).version == 4
    assert event.timestamp == "2026-11-30T12:00:00.000Z"
    assert event.classified_by == "L0-rules"
    assert (event.source, event.category, event.severity) == ("network", "normal", "info")
    assert event.to_dict() == {
        "id": event.id,
        "timestamp": event.timestamp,
        "source": "network",
        "category": "normal",
        "severity": "info",
        "description": "Test event",
        "data": {"k": 1},
        "classifiedBy": "L0-rules",
    }


def test_timestamp_matches_javascript_to_iso_string():
    assert _iso_from_ms(0) == "1970-01-01T00:00:00.000Z"
    assert _iso_from_ms(T0 + 7) == "2026-11-30T12:00:00.007Z"
    assert _iso_from_ms(T0 + 999.9) == "2026-11-30T12:00:00.999Z"
    assert ISO_RE.match(EventEngine([]).emit(ev()).timestamp)


def test_a_failing_handler_does_not_block_the_pipeline():
    engine, results = engine_with([alert_rule(category="threat")])
    after = []

    def boom(_event):
        raise RuntimeError("handler failed")

    engine.on_event(boom)
    engine.on_event(after.append)
    engine.on_enforcement(lambda _r: (_ for _ in ()).throw(RuntimeError("enforcement handler failed")))

    event = engine.emit(ev(category="threat", severity="high"))

    assert after == [event]
    assert len(results) == 1


def test_reclassify_updates_the_event_in_place():
    engine = EventEngine([], now=FakeClock())
    event = engine.emit(ev())
    same = engine.reclassify(event, "anomaly", "medium", "L1-statistical")
    assert same is event
    assert (event.category, event.severity, event.classified_by) == (
        "anomaly",
        "medium",
        "L1-statistical",
    )


# --------------------------------------------------------------------------- #
# Rule matching
# --------------------------------------------------------------------------- #
def test_category_and_min_severity():
    engine, results = engine_with([alert_rule(name="t", category="threat", min_severity="high")])

    engine.emit(ev(category="normal", severity="critical"))
    engine.emit(ev(category="threat", severity="medium"))
    assert results == []

    engine.emit(ev(category="threat", severity="high"))
    engine.emit(ev(category="threat", severity="critical"))
    assert [r.action for r in results] == ["alert", "alert"]
    assert [r.event.severity for r in results] == ["high", "critical"]


def test_source_condition():
    engine, results = engine_with([alert_rule(source="prompt", category="threat")])
    engine.emit(ev(source="network", category="threat"))
    assert results == []
    engine.emit(ev(source="prompt", category="threat"))
    # The prompt event matches, and so does the network+prompt correlation
    # event, which takes the source of the latest event (as in TS).
    assert [r.event.source for r in results] == ["prompt", "prompt"]
    assert "correlationKey" not in results[0].event.data
    assert results[1].event.data["correlationKey"] == "network+prompt"


def test_every_matching_rule_fires_in_rule_order():
    engine, results = engine_with(
        [
            alert_rule(name="first", action="log", category="threat"),
            alert_rule(name="second", action="kill", min_severity="critical"),
            alert_rule(name="never", action="pause", category="normal"),
        ]
    )
    engine.emit(ev(category="threat", severity="critical"))
    assert [r.action for r in results] == ["log", "kill"]
    assert 'Rule "first" matched' in results[0].reason
    assert 'Rule "second" matched' in results[1].reason


def test_field_match_globs():
    engine, results = engine_with([alert_rule(field_match={"data.host": "*.evil.com"})])

    engine.emit(ev(data={"host": "c2.evil.com"}))
    engine.emit(ev(data={"host": "evil.com"}))          # '*.' needs a subdomain
    engine.emit(ev(data={"host": "c2.evil.com.au"}))    # anchored at both ends
    engine.emit(ev(data={}))                            # missing field: no match
    engine.emit(ev(data={"host": None}))                # String(null) == "null"
    assert [r.event.data.get("host") for r in results] == ["c2.evil.com"]


def test_field_match_treats_regex_characters_literally_and_stringifies_like_js():
    engine, results = engine_with(
        [
            alert_rule(name="dot", field_match={"data.v": "a.c"}),
            alert_rule(name="num", field_match={"data.n": "3"}),
            alert_rule(name="bool", field_match={"data.b": "true"}),
            alert_rule(name="nested", field_match={"data.list.1.id": "x*"}),
            alert_rule(name="top", field_match={"classifiedBy": "L0-*"}),
        ]
    )
    engine.emit(ev(data={"v": "abc"}))
    assert [r.reason.split('"')[1] for r in results] == ["top"]
    results.clear()

    engine.emit(ev(data={"v": "a.c", "n": 3.0, "b": True, "list": [{}, {"id": "xyz"}]}))
    assert [r.reason.split('"')[1] for r in results] == ["dot", "num", "bool", "nested", "top"]


def test_threshold_counts_recent_events_from_the_rule_source():
    clock = FakeClock()
    engine, results = engine_with(
        [alert_rule(source="network", threshold=Threshold(count=3, window_ms=60000))],
        clock=clock,
    )
    engine.emit(ev(source="network", category="anomaly"))
    engine.emit(ev(source="network", category="anomaly"))
    engine.emit(ev(source="process"))                   # another source does not count
    assert results == []

    engine.emit(ev(source="network", category="anomaly"))
    assert len(results) == 1

    # Past the window the earlier events no longer count.
    clock.ms += 60001
    engine.emit(ev(source="network", category="anomaly"))
    assert len(results) == 1


def test_get_recent_events_filters_by_window_and_source():
    clock = FakeClock()
    engine = EventEngine([], now=clock, correlation_window_ms=1)
    engine.emit(ev(source="process"))
    clock.ms += 5000
    engine.emit(ev(source="network"))
    engine.emit(ev(source="process"))

    # The third emit also raised a network+process correlation event, whose
    # source is that of the latest event: process.
    def described(events):
        return [(e.source, "correlationKey" in e.data) for e in events]

    assert described(engine.get_recent_events(60000)) == [
        ("process", False),
        ("network", False),
        ("process", False),
        ("process", True),
    ]
    assert described(engine.get_recent_events(60000, "process")) == [
        ("process", False),
        ("process", False),
        ("process", True),
    ]
    assert described(engine.get_recent_events(1000, "process")) == [
        ("process", False),
        ("process", True),
    ]
    assert described(engine.get_recent_events(1000, "network")) == [("network", False)]


def test_event_buffer_keeps_the_newer_half_when_it_overflows():
    engine = EventEngine([], now=FakeClock())
    for i in range(MAX_BUFFER_SIZE + 1):
        engine.emit(ev(description=str(i)))
    recent = engine.get_recent_events(60000)
    assert len(recent) == MAX_BUFFER_SIZE // 2
    assert recent[-1].description == str(MAX_BUFFER_SIZE)


# --------------------------------------------------------------------------- #
# Enforcement outcomes
# --------------------------------------------------------------------------- #
def test_without_an_executor_a_matched_action_is_not_executed():
    engine, results = engine_with([alert_rule(name="kill-it", action="kill", category="threat")])
    event = engine.emit(ev(category="threat", description="Bad thing"))

    (result,) = results
    assert isinstance(result, EnforcementResult)
    assert result.action == "kill"
    assert result.success is False
    assert result.outcome == "not-executed"
    assert result.event is event
    assert result.target_pid is None
    assert result.reason == (
        'Rule "kill-it" matched: Bad thing '
        "(not carried out: no enforcement executor is attached)"
    )


def test_an_executor_carries_out_the_action():
    executor = RecordingExecutor(
        lambda action, event: EnforcementResult(
            action=action, success=True, outcome="executed", reason="done", event=event, target_pid=42
        )
    )
    engine, results = engine_with([alert_rule(action="pause", category="threat")], executor)
    event = engine.emit(ev(category="threat"))

    assert executor.calls == [("pause", event.id)]
    (result,) = results
    assert (result.success, result.outcome, result.target_pid) == (True, "executed", 42)


def test_an_executor_that_raises_is_reported_as_failed():
    def respond(_action, _event):
        raise OSError("no such process")

    engine, results = engine_with(
        [alert_rule(name="k", action="kill", category="threat")], RecordingExecutor(respond)
    )
    engine.emit(ev(category="threat"))
    (result,) = results
    assert (result.success, result.outcome) == (False, "failed")
    assert result.reason == 'Rule "k" matched; the kill action threw: no such process'


@pytest.mark.parametrize(
    "success, outcome, want_success, want_outcome",
    [
        (True, None, True, "executed"),        # outcome unset: derived from success
        (False, None, False, "failed"),
        (True, "no-target", False, "no-target"),  # disagreement: success follows outcome
        (False, "executed", True, "executed"),
        (False, "not-executed", False, "not-executed"),
    ],
)
def test_success_and_outcome_are_made_to_agree(success, outcome, want_success, want_outcome):
    executor = RecordingExecutor(
        lambda action, event: EnforcementResult(
            action=action, success=success, outcome=outcome, reason="r", event=event
        )
    )
    engine, results = engine_with([alert_rule(category="threat")], executor)
    engine.emit(ev(category="threat"))
    (result,) = results
    assert (result.success, result.outcome) == (want_success, want_outcome)


def test_an_executor_returning_something_else_is_reported_as_failed():
    async def async_execute(action, event, target_pid=None):  # never awaited
        return None

    class AsyncExecutor:
        execute = staticmethod(async_execute)

    engine, results = engine_with([alert_rule(category="threat")], AsyncExecutor())
    with warnings.catch_warnings():
        warnings.simplefilter("error")  # the coroutine is closed, not leaked
        engine.emit(ev(category="threat"))
    (result,) = results
    assert (result.success, result.outcome) == (False, "failed")
    assert "not an EnforcementResult" in result.reason


def test_llm_confirmation_tags_the_event_and_still_enforces_at_once():
    engine, results = engine_with(
        [
            AlertRule(
                name="needs-review",
                condition=AlertCondition(category="threat"),
                action="kill",
                require_llm_confirmation=True,
            )
        ]
    )
    caller_data = {"pid": 7}
    event = engine.emit(ev(category="threat", data=caller_data))

    assert len(results) == 1 and results[0].action == "kill"
    assert event.data == {
        "pid": 7,
        "_llmReviewRequested": True,
        "_initialAction": "kill",
        "_matchedRule": "needs-review",
    }
    assert caller_data == {"pid": 7}


# --------------------------------------------------------------------------- #
# Default rules
# --------------------------------------------------------------------------- #
def test_default_rules_mirror_the_typescript_engine():
    assert [(r.name, r.action) for r in default_rules()] == [
        ("critical-threat", "kill"),
        ("high-violation", "alert"),
        ("anomaly-burst", "alert"),
        ("prompt-injection-detected", "alert"),
        ("credential-leak-detected", "alert"),
        ("mcp-exploitation-detected", "alert"),
        ("a2a-spoofing-detected", "alert"),
    ]
    assert EventEngine().rules == default_rules()
    assert EventEngine([]).rules == []


def test_default_rules_in_action():
    engine, results = engine_with(None)

    engine.emit(ev(source="process", category="threat", severity="critical"))
    assert [r.action for r in results] == ["kill"]
    assert results[0].event.data["_matchedRule"] == "critical-threat"
    results.clear()

    engine.emit(ev(source="process", category="threat", severity="low", data={"patternId": "OL-001"}))
    engine.emit(ev(source="prompt", category="threat", severity="low", data={"patternId": "OL-001"}))
    reasons = [r.reason for r in results]
    assert len(reasons) >= 1 and 'Rule "credential-leak-detected"' in reasons[0]


def test_anomaly_burst_default_rule_fires_at_ten():
    engine, results = engine_with(None)
    for _ in range(9):
        engine.emit(ev(source="process", category="anomaly", severity="low"))
    assert results == []
    engine.emit(ev(source="process", category="anomaly", severity="low"))
    assert [r.action for r in results] == ["alert"]


# --------------------------------------------------------------------------- #
# Cross-monitor correlation
# --------------------------------------------------------------------------- #
def test_two_sources_raise_one_synthetic_correlation_event():
    engine = EventEngine([], now=FakeClock())
    events = []
    engine.on_event(events.append)

    engine.emit(ev(source="process", severity="medium"))
    engine.emit(ev(source="network", severity="high"))

    assert len(events) == 3
    corr = events[2]
    assert corr.category == "threat"
    assert corr.severity == "critical"       # highest (high) escalated by one
    assert corr.source == "network"
    assert corr.classified_by == "L0-rules"  # re-emitted through the pipeline
    assert corr.description == (
        "Cross-monitor correlation: events detected from network, process within 60s window"
    )
    assert corr.data == {
        "correlatedSources": ["network", "process"],
        "eventCount": 2,
        "windowMs": 60000,
        "correlationKey": "network+process",
    }

    # The same pair inside the window is not reported again.
    engine.emit(ev(source="process"))
    engine.emit(ev(source="network"))
    assert len(events) == 5


def test_the_correlation_event_goes_through_the_rules():
    engine, results = engine_with([alert_rule(name="threat", category="threat")])
    engine.emit(ev(source="process", severity="low"))
    engine.emit(ev(source="filesystem", severity="low"))
    assert len(results) == 1
    assert results[0].event.data["correlationKey"] == "filesystem+process"
    assert results[0].event.severity == "medium"


def test_correlation_engine_directly():
    clock = FakeClock()
    corr = CorrelationEngine(1500, now=clock)

    def stamped(source, severity="info"):
        return ARPEvent(
            id="e", timestamp=_iso_from_ms(clock.ms), source=source, category="anomaly",
            severity=severity, description="", data={},
        )

    assert corr.correlate(stamped("process")) is None
    assert corr.correlate(stamped("process")) is None
    out = corr.correlate(stamped("skill", "critical"))
    assert out is not None
    assert out.severity == "critical"        # capped
    assert out.classified_by == "L1-statistical"
    assert out.id.startswith(f"corr-{T0}-")
    assert "within 1.5s window" in out.description
    assert corr.get_window_size() == 3

    # Events older than the window are pruned before the next one is added.
    clock.ms += 1501
    assert corr.correlate(stamped("network")) is None
    assert corr.get_window_size() == 1

    corr.reset()
    assert corr.get_window_size() == 0


# --------------------------------------------------------------------------- #
# Malformed input
# --------------------------------------------------------------------------- #
@pytest.mark.parametrize(
    "event, message",
    [
        (None, r"event must be a mapping"),
        ("process", r"event must be a mapping"),
        ({"source": "process", "category": "normal", "severity": "info", "description": "x"},
         r"event\['data'\] must be a mapping \(received missing\)"),
        (dict(ev(), data=None), r"event\['data'\] must be a mapping \(received NoneType\)"),
        (dict(ev(), data=["a"]), r"event\['data'\] must be a mapping \(received list\)"),
        ({k: v for k, v in ev().items() if k != "source"}, r"event\['source'\] must be a string"),
        (dict(ev(), severity=5), r"event\['severity'\] must be a string"),
    ],
)
def test_malformed_events_are_rejected_before_anything_runs(event, message):
    engine, results = engine_with([alert_rule()])
    seen = []
    engine.on_event(seen.append)
    with pytest.raises(TypeError, match=message):
        engine.emit(event)
    assert seen == [] and results == []
    assert engine.get_recent_events(60000) == []


def test_rules_in_the_typescript_shape_are_accepted():
    engine, results = engine_with(
        [
            {
                "name": "evil-host",
                "condition": {"source": "network", "fieldMatch": {"data.host": "*.evil.com"}},
                "action": "alert",
                "requireLlmConfirmation": True,
            },
            {
                "name": "burst",
                "condition": {"threshold": {"count": 2, "windowMs": 1000}, "minSeverity": "low"},
                "action": "log",
            },
        ]
    )
    assert engine.rules[0].condition.field_match == {"data.host": "*.evil.com"}
    assert engine.rules[1].condition.threshold == Threshold(count=2, window_ms=1000)
    engine.emit(ev(source="network", severity="low", data={"host": "x.evil.com"}))
    engine.emit(ev(source="network", severity="low", data={"host": "fine.example"}))
    assert [r.action for r in results] == ["alert", "log"]


@pytest.mark.parametrize(
    "rule, message",
    [
        ("not a rule", r"must be a mapping"),
        ({"condition": {}, "action": "alert"}, r"name must be a non-empty string"),
        ({"name": "r", "condition": {}, "action": "block"}, r"action must be one of"),
        ({"name": "r", "condition": None, "action": "alert"}, r"condition must be a mapping"),
        ({"name": "r", "condition": {"minSeverity": "severe"}, "action": "alert"},
         r"minSeverity must be one of"),
        ({"name": "r", "condition": {"source": 3}, "action": "alert"},
         r"condition.source must be a string"),
        ({"name": "r", "condition": {"fieldMatch": {"data.x": 1}}, "action": "alert"},
         r"fieldMatch must map strings to strings"),
        ({"name": "r", "condition": {"threshold": {"count": "3", "windowMs": 10}}, "action": "alert"},
         r"threshold must be"),
        ({"name": "r", "condition": {"threshold": {"count": 3}}, "action": "alert"},
         r"threshold must be"),
        ({"name": "r", "condition": {}, "action": "alert", "requireLlmConfirmation": "yes"},
         r"requireLlmConfirmation must be a boolean"),
    ],
)
def test_malformed_rules_are_rejected(rule, message):
    with pytest.raises(ValueError, match=message):
        EventEngine([rule])


# --------------------------------------------------------------------------- #
# Not wired in
# --------------------------------------------------------------------------- #
def test_the_engine_is_exported_but_nothing_in_the_sdk_uses_it():
    assert seam.EventEngine is EventEngine
    aim_sdk_dir = Path(seam.__file__).resolve().parent.parent
    allowed = {aim_sdk_dir / "telemetry" / "__init__.py", aim_sdk_dir / "telemetry" / "event_engine.py"}
    names = {"event_engine", "EventEngine", "CorrelationEngine"}
    for path in aim_sdk_dir.rglob("*.py"):
        if path in allowed:
            continue
        tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
        for node in ast.walk(tree):
            if isinstance(node, ast.ImportFrom):
                imported = {a.name for a in node.names} | set((node.module or "").split("."))
                assert not imported & names, f"{path.name} imports the event engine"
            elif isinstance(node, ast.Name):
                assert node.id not in names, f"{path.name} uses {node.id}"
