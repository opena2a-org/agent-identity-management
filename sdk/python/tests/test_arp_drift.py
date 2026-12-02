"""
ARP port, stage 3 (#441): the behavioral suite that guards the Python engine
and interceptors against drift from the TypeScript reference.

Issue #441 ships the stage 3 engine port "WITH the behavioral suite guarding
against drift from the TS reference". This is that suite for the parts of
stage 3 that are ported: the event engine and its cross-monitor correlation
(``aim_sdk.telemetry.event_engine``, TS ``src/arp/engine``), the process,
network and filesystem interceptors (``aim_sdk.telemetry.interceptors``, TS
``src/arp/interceptors``) and the process, network and filesystem monitors
(``aim_sdk.telemetry.monitors``, TS ``src/arp/monitors``).

Reference cases live in ``tests/fixtures/ts_arp/``: ``<group>.json`` holds the
inputs, written by hand, and ``<group>.expected.json`` what the TS reference
did with them, written by running the TS code (``generate.ts`` there; see that
directory's README). Each case here replays the same inputs through the Python
port and compares every event, every enforcement result and their order. The
suite needs pytest alone: no Node, no network and no daemon.

Two guards keep the cases honest about the reference:

* the expectations record a sha256 of each TS source they were produced from,
  and a change to one of those files fails here until they are regenerated;
* the TS constant lists and type unions the port copies are read straight off
  the TS source and compared with the Python ones.

Both are skipped, as in ``test_arp_telemetry_seam_parity.py``, only when the TS
source is not there (a packaged sdist); the cases themselves always run.
"""
import builtins
import copy
import hashlib
import io
import json
import os
import re
import socket
import subprocess
from datetime import datetime, timedelta, timezone
from pathlib import Path

import pytest

from aim_sdk.telemetry import (
    ARPEvent,
    CorrelationEngine,
    EnforcementResult,
    EventEngine,
    FilesystemInterceptor,
    NetworkInterceptor,
    ProcessInterceptor,
    default_rules,
)
from aim_sdk.telemetry import event_engine as py_engine
from aim_sdk.telemetry import interceptors as py_interceptors
from aim_sdk.telemetry import monitors as py_monitors

FIXTURE_DIR = Path(__file__).parent / "fixtures" / "ts_arp"
GROUPS = ("engine", "correlation", "interceptors", "monitors")

#   .../sdk/python/tests/<this file>  ->  parents[3] == the repository root
REPO_ROOT = Path(__file__).resolve().parents[3]
TS_ARP = REPO_ROOT / "sdk" / "typescript" / "src" / "arp"
REGENERATE = "cd sdk/typescript && npx vite-node ../python/tests/fixtures/ts_arp/generate.ts"

#: Cases where the Python port is known to differ from the TS reference, by
#: "<group>/<case name>": a one-line reason each. They run as strict expected
#: failures, so a fix that makes one pass fails the suite until it is removed.
EXPECTED_FAILURES = {
    "interceptors/process-every-suspicious-binary": (
        "TS matches suspicious binaries case-insensitively and with a version suffix "
        "(suspicious-binaries.ts, #1045); the Python port still compares the exact name, so 'Curl' is normal there"
    ),
}

UUID4_RE = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")
_EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)


# --------------------------------------------------------------------------- #
# Loading the cases
# --------------------------------------------------------------------------- #
def _read(name):
    with open(FIXTURE_DIR / name, "r", encoding="utf-8") as fh:
        return json.load(fh)


def _inputs(group):
    return _read(f"{group}.json")


def _expected(group):
    return _read(f"{group}.expected.json")


def _params(group):
    inputs = _inputs(group)
    expected = _expected(group)["cases"]
    params = []
    for case in inputs["cases"]:
        key = f"{group}/{case['name']}"
        marks = ()
        if key in EXPECTED_FAILURES:
            marks = pytest.mark.xfail(strict=True, reason=EXPECTED_FAILURES[key])
        params.append(
            pytest.param(
                inputs["clockStartMs"], case, expected.get(case["name"]), id=case["name"], marks=marks
            )
        )
    return params


# --------------------------------------------------------------------------- #
# Comparing
# --------------------------------------------------------------------------- #
def _js_value(value):
    """A JSON value as JavaScript holds it: a whole float is a number like any int."""
    if isinstance(value, bool) or value is None or isinstance(value, (str, int)):
        return value
    if isinstance(value, float):
        return int(value) if value.is_integer() and abs(value) < 2**53 else value
    if isinstance(value, dict):
        return {k: _js_value(v) for k, v in value.items()}
    if isinstance(value, (list, tuple)):
        return [_js_value(v) for v in value]
    raise TypeError(f"not a JSON value: {value!r}")


def _assert_same(actual, expected):
    actual, expected = _js_value(actual), _js_value(expected)
    assert actual == expected
    # ``True == 1`` in Python; the canonical text tells a boolean from a number.
    assert json.dumps(actual, sort_keys=True) == json.dumps(expected, sort_keys=True)


class FakeClock:
    def __init__(self, ms):
        self.ms = ms

    def __call__(self):
        return self.ms


def _iso(ms):
    dt = _EPOCH + timedelta(milliseconds=ms)
    return dt.strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


# --------------------------------------------------------------------------- #
# Recording an engine, in the shape generate.ts records the TS one
# --------------------------------------------------------------------------- #
class Recorder:
    def __init__(self):
        self._index = {}
        self._events = []  # keeps every event alive, so id() stays unique
        self._pending = []
        self.executor_calls = []

    def attach(self, engine):
        engine.on_event(self._on_event)
        engine.on_enforcement(lambda result: self._pending.append(("enforcement", result)))

    def _on_event(self, event):
        assert UUID4_RE.match(event.id), event.id
        self._index[id(event)] = len(self._events)
        self._events.append(event)
        self._pending.append(("event", event))

    def index_of(self, event):
        return self._index.get(id(event))

    def take(self):
        out = []
        for kind, value in self._pending:
            if kind == "event":
                out.append({"kind": "event", **self._event(value)})
            else:
                out.append({"kind": "enforcement", **self._result(value)})
        self._pending = []
        return out

    def _event(self, e):
        return {
            "index": self.index_of(e),
            "timestamp": e.timestamp,
            "source": e.source,
            "category": e.category,
            "severity": e.severity,
            "description": e.description,
            "data": copy.deepcopy(e.data),
            "classifiedBy": e.classified_by,
        }

    def _result(self, r):
        out = {
            "action": r.action,
            "success": r.success,
            "outcome": r.outcome,
            "reason": r.reason,
            "eventIndex": self.index_of(r.event),
        }
        if r.target_pid is not None:
            out["targetPid"] = r.target_pid
        return out


class SpecExecutor:
    """The executor a case describes: it returns a given result or raises."""

    def __init__(self, spec, recorder):
        self.spec = spec
        self.recorder = recorder

    def execute(self, action, event, target_pid=None):
        self.recorder.executor_calls.append(
            {"action": action, "eventIndex": self.recorder.index_of(event)}
        )
        if "throws" in self.spec:
            raise RuntimeError(self.spec["throws"])
        r = self.spec["returns"]
        return EnforcementResult(
            action=action,
            success=r["success"],
            reason=r["reason"].replace("{action}", action, 1),
            event=event,
            outcome=r.get("outcome"),
            target_pid=r.get("targetPid"),
        )


def _engine_step(engine, recorder, clock, step):
    if "advanceMs" in step:
        clock.ms += step["advanceMs"]
        return {}
    if "recent" in step:
        query = step["recent"]
        recent = engine.get_recent_events(query["windowMs"], query.get("source"))
        return {"recent": [recorder.index_of(e) for e in recent]}
    raw = step["emit"] if "emit" in step else step["emitRaw"]
    try:
        returned = engine.emit(copy.deepcopy(raw))
    except Exception as err:  # the TS engine rejects with the same class
        return {"error": type(err).__name__, "timeline": recorder.take()}
    return {"returned": recorder.index_of(returned), "timeline": recorder.take()}


# --------------------------------------------------------------------------- #
# The engine
# --------------------------------------------------------------------------- #
@pytest.mark.parametrize("clock_start,case,expected", _params("engine"))
def test_engine_matches_the_ts_reference(clock_start, case, expected):
    assert expected is not None, f"no TS expectation for {case['name']}; run: {REGENERATE}"
    clock = FakeClock(clock_start)
    recorder = Recorder()
    executor = SpecExecutor(case["executor"], recorder) if case["executor"] else None
    engine = EventEngine(case["rules"], executor, now=clock)
    recorder.attach(engine)

    for i, step in enumerate(case["steps"]):
        actual = _engine_step(engine, recorder, clock, step)
        assert "error" not in actual or "error" in expected["steps"][i], actual
        _assert_same(actual, expected["steps"][i])
    _assert_same(recorder.executor_calls, expected["executorCalls"])


def test_default_rules_match_the_ts_engine():
    def ts_shape(rule):
        c = rule.condition
        condition = {}
        for key, value in (
            ("source", c.source),
            ("category", c.category),
            ("minSeverity", c.min_severity),
            ("fieldMatch", dict(c.field_match) if c.field_match else None),
        ):
            if value is not None:
                condition[key] = value
        if c.threshold is not None:
            condition["threshold"] = {"count": c.threshold.count, "windowMs": c.threshold.window_ms}
        out = {"name": rule.name, "condition": condition, "action": rule.action}
        if rule.require_llm_confirmation:
            out["requireLlmConfirmation"] = True
        return out

    _assert_same([ts_shape(r) for r in default_rules()], _expected("engine")["defaultRules"])


# --------------------------------------------------------------------------- #
# Cross-monitor correlation on its own
# --------------------------------------------------------------------------- #
@pytest.mark.parametrize("clock_start,case,expected", _params("correlation"))
def test_correlation_matches_the_ts_reference(clock_start, case, expected):
    assert expected is not None, f"no TS expectation for {case['name']}; run: {REGENERATE}"
    clock = FakeClock(clock_start)
    if case["windowMs"] is None:
        corr = CorrelationEngine(now=clock)
    else:
        corr = CorrelationEngine(case["windowMs"], now=clock)

    for n, step in enumerate(case["steps"]):
        want = expected["steps"][n]
        if "advanceMs" in step:
            clock.ms += step["advanceMs"]
            _assert_same({}, want)
            continue
        if "reset" in step:
            corr.reset()
            _assert_same({"windowSize": corr.get_window_size()}, want)
            continue

        source, severity = step["correlate"]["source"], step["correlate"]["severity"]
        out = corr.correlate(
            ARPEvent(
                id=f"test-{n}",
                timestamp=_iso(clock.ms),
                source=source,
                category="anomaly",
                severity=severity,
                description=f"Test {source} event",
                data={},
            )
        )
        result = None
        if out is not None:
            prefix = f"corr-{clock.ms}-"
            assert out.id.startswith(prefix) and re.fullmatch(r"[a-z0-9]{1,6}", out.id[len(prefix):]), out.id
            result = {
                "idPrefix": prefix,
                "timestamp": out.timestamp,
                "source": out.source,
                "category": out.category,
                "severity": out.severity,
                "description": out.description,
                "data": copy.deepcopy(out.data),
                "classifiedBy": out.classified_by,
            }
        _assert_same({"result": result, "windowSize": corr.get_window_size()}, want)


# --------------------------------------------------------------------------- #
# The interceptors
# --------------------------------------------------------------------------- #
#: The Python primitive a case names -> (owner, attribute, whether it is a method).
PRIMITIVES = {
    "subprocess.Popen": (subprocess.Popen, "__init__", True),
    "os.system": (os, "system", False),
    "socket.connect": (socket.socket, "connect", True),
    "socket.connect_ex": (socket.socket, "connect_ex", True),
    "open": (builtins, "open", False),
    "io.open": (io, "open", False),
    "os.mkdir": (os, "mkdir", False),
    "os.unlink": (os, "unlink", False),
    "os.remove": (os, "remove", False),
}


class _Receiver:
    """Stands in for the ``self`` of a wrapped method."""


def _wrapped(interceptors, primitive):
    """The wrapper ``start()`` would install on ``primitive``, around a recording stub.

    Built from the interceptor's own install list, so a case runs the exact
    wrapper and observer the SDK installs, without patching anything global:
    the real primitive is never called.
    """
    owner, name, is_method = PRIMITIVES[primitive]
    for interceptor in interceptors:
        for target_owner, target_name, make in interceptor._targets():
            if target_owner is owner and target_name == name:
                calls = []
                if is_method:
                    def stub(_self, *args, **kwargs):
                        calls.append((args, kwargs))
                    wrapper = make(stub)
                    return (lambda *a, **k: wrapper(_Receiver(), *a, **k)), calls

                def stub(*args, **kwargs):
                    calls.append((args, kwargs))
                wrapper = make(stub)
                return wrapper, calls
    raise AssertionError(f"no interceptor in this case wraps {primitive}")


def _py_args(call):
    args = list(call["args"])
    if call["primitive"].startswith("socket.") and args:
        args[0] = tuple(args[0])  # an AF_INET address is a tuple
    return tuple(args), dict(call.get("kwargs", {}))


def _rename_operation(timeline, ts_op, py_op):
    """Name the Python primitive where TS names its own in a write event.

    TS reports the fs function it hooked (``writeFileSync``); Python reports
    ``open`` for a write through ``open``. Only that name differs.
    """
    timeline = copy.deepcopy(timeline)
    swaps = ((f"({ts_op})", f"({py_op})"), (f"file operation: {ts_op} ", f"file operation: {py_op} "))
    for entry in timeline:
        if entry["kind"] == "event" and entry["data"].get("operation") == ts_op:
            entry["data"]["operation"] = py_op
        for field in ("description", "reason"):
            if field in entry:
                for old, new in swaps:
                    entry[field] = entry[field].replace(old, new)
    return timeline


@pytest.mark.parametrize("clock_start,case,expected", _params("interceptors"))
def test_interceptors_match_the_ts_reference(clock_start, case, expected):
    assert expected is not None, f"no TS expectation for {case['name']}; run: {REGENERATE}"
    clock = FakeClock(clock_start)
    recorder = Recorder()
    engine = EventEngine(case["rules"], now=clock)
    recorder.attach(engine)

    cfg = case["interceptors"]
    interceptors = []
    if "process" in cfg:
        interceptors.append(ProcessInterceptor(engine))
    if "network" in cfg:
        interceptors.append(NetworkInterceptor(engine, cfg["network"].get("allowedHosts")))
    if "filesystem" in cfg:
        fs = cfg["filesystem"]
        interceptors.append(
            FilesystemInterceptor(engine, fs.get("allowedPaths"), fs.get("excludePaths"))
        )

    for i, step in enumerate(case["steps"]):
        want = expected["steps"][i]
        if "advanceMs" in step:
            clock.ms += step["advanceMs"]
            _assert_same({}, want)
            continue

        ts_call, py_call = step["call"]["ts"], step["call"]["py"]
        wrapper, calls = _wrapped(interceptors, py_call["primitive"])
        args, kwargs = _py_args(py_call)
        wrapper(*args, **kwargs)

        # The original runs once, with the caller's arguments unchanged.
        assert calls == [(args, kwargs)]
        timeline = want["timeline"]
        if "operation" in py_call:
            timeline = _rename_operation(timeline, ts_call["fn"], py_call["operation"])
        _assert_same({"passedThrough": len(calls), "timeline": recorder.take()},
                     {"passedThrough": want["passedThrough"], "timeline": timeline})


# --------------------------------------------------------------------------- #
# Monitors: what ps, lsof/ss and fs.watch would report is handed to the monitor
# --------------------------------------------------------------------------- #
def _process_rows(rows):
    if rows is None:
        return None
    return [
        py_monitors.ProcessInfo(
            pid=r["pid"], ppid=r["ppid"], user=r["user"],
            cpu=float(r["cpu"]), mem=float(r["mem"]), command=r["command"],
        )
        for r in rows
    ]


def _connections(rows):
    return [
        py_monitors.Connection(
            protocol=c["protocol"], local_addr=c["localAddr"], local_port=c["localPort"],
            remote_addr=c["remoteAddr"], remote_port=c["remotePort"], state=c["state"],
            pid=c.get("pid"),
        )
        for c in rows or []
    ]


@pytest.mark.parametrize("clock_start,case,expected", _params("monitors"))
def test_monitors_match_the_ts_reference(clock_start, case, expected):
    assert expected is not None, f"no TS expectation for {case['name']}; run: {REGENERATE}"
    clock = FakeClock(clock_start)
    recorder = Recorder()
    engine = EventEngine(case["rules"], now=clock)
    recorder.attach(engine)
    opts = case.get("options") or {}
    current = {"value": case.get("initial")}

    if case["monitor"] == "process":
        monitor = py_monitors.ProcessMonitor(
            engine,
            read_table=lambda: _process_rows(current["value"]),
            agent_pid=opts["agentPid"],
            current_user=lambda: "agent",
        )
    elif case["monitor"] == "network":
        kwargs = {}
        if "burstThreshold" in opts:
            kwargs["burst_threshold"] = opts["burstThreshold"]
        monitor = py_monitors.NetworkMonitor(
            engine, allowed_hosts=opts.get("allowedHosts"),
            read_connections=lambda: _connections(current["value"]), now=clock, **kwargs,
        )
    else:
        monitor = py_monitors.FilesystemMonitor(
            engine, opts.get("watchPaths"), opts.get("allowedPaths"), now=clock, scan=lambda root: {},
        )
    # The snapshot start() takes, without the polling thread.
    monitor._snapshot()

    for i, step in enumerate(case["steps"]):
        want = expected["steps"][i]
        if "advanceMs" in step:
            clock.ms += step["advanceMs"]
            _assert_same({}, want)
            continue
        if "poll" in step:
            current["value"] = step["poll"]
            monitor.poll()
        else:
            ev = step["fsEvent"]
            monitor.handle_event(ev["eventType"], ev["filename"], ev["basePath"])
        _assert_same({"timeline": recorder.take()}, want)


# --------------------------------------------------------------------------- #
# The cases cover what they claim, and match the TS source they came from
# --------------------------------------------------------------------------- #
@pytest.mark.parametrize("group", GROUPS)
def test_every_case_has_one_ts_expectation(group):
    names = [c["name"] for c in _inputs(group)["cases"]]
    assert len(names) == len(set(names)), "case names must be unique"
    assert set(names) == set(_expected(group)["cases"]), f"expectations are stale; run: {REGENERATE}"


def test_every_expected_failure_names_a_case():
    known = {f"{g}/{c['name']}" for g in GROUPS for c in _inputs(g)["cases"]}
    assert set(EXPECTED_FAILURES) <= known


@pytest.mark.parametrize("group", GROUPS)
def test_expectations_were_made_from_the_current_ts_source(group):
    """A change to the TS reference fails here until the expectations are regenerated."""
    if not TS_ARP.exists():  # packaged sdist: reference not shipped
        pytest.skip(f"TS reference not present at {TS_ARP}")
    recorded = _expected(group)["tsSources"]
    assert recorded, "the expectations name no TS source"
    for rel, digest in recorded.items():
        text = (REPO_ROOT / rel).read_text(encoding="utf-8").replace("\r\n", "\n")
        assert hashlib.sha256(text.encode("utf-8")).hexdigest() == digest, (
            f"{rel} changed since {group}.expected.json was made; run: {REGENERATE}"
        )


def _ts_source(rel):
    path = TS_ARP / rel
    if not path.exists():  # packaged sdist: reference not shipped
        pytest.skip(f"TS reference not present at {path}")
    return path.read_text(encoding="utf-8")


def _ts_string_array(source, name):
    match = re.search(r"const " + re.escape(name) + r"(?:\s*:[^=]+)?\s*=\s*\[(.*?)\];", source, re.DOTALL)
    assert match, f"could not find {name} in the TS source"
    return re.findall(r"'([^']*)'", match.group(1))


def _ts_union(source, name):
    match = re.search(r"export type " + re.escape(name) + r"\s*=\s*([^;]+);", source)
    assert match, f"could not find type {name} in the TS source"
    return re.findall(r"'([^']*)'", match.group(1))


@pytest.mark.parametrize(
    "rel,name,python",
    [
        ("suspicious-binaries.ts", "SUSPICIOUS_BINARIES", py_interceptors.SUSPICIOUS_BINARIES),
        ("interceptors/network.ts", "SUSPICIOUS_HOSTS", py_interceptors.SUSPICIOUS_HOSTS),
        ("interceptors/filesystem.ts", "SENSITIVE_PATHS", py_interceptors.SENSITIVE_PATHS),
        ("suspicious-binaries.ts", "SUSPICIOUS_BINARIES", py_monitors.SUSPICIOUS_BINARIES),
        ("monitors/network.ts", "SUSPICIOUS_HOSTS", py_monitors.SUSPICIOUS_HOSTS),
        ("monitors/filesystem.ts", "SENSITIVE_PATHS", py_monitors.SENSITIVE_PATHS),
        ("monitors/process.ts", "LISTING_ARGS", py_monitors.LISTING_ARGS),
        ("engine/event-engine.ts", "SEVERITY_ORDER", py_engine.SEVERITY_ORDER),
        ("engine/correlation.ts", "SEVERITY_ORDER", py_engine.SEVERITY_ORDER),
    ],
    ids=lambda v: v if isinstance(v, str) else "",
)
def test_constant_lists_match_the_ts_source(rel, name, python):
    assert list(python) == _ts_string_array(_ts_source(rel), name)


@pytest.mark.parametrize(
    "name,python",
    [
        ("MonitorType", py_engine.MONITOR_TYPES),
        ("EventCategory", py_engine.EVENT_CATEGORIES),
        ("EventSeverity", py_engine.SEVERITY_ORDER),
        ("EnforcementAction", py_engine.ENFORCEMENT_ACTIONS),
        ("EnforcementOutcome", py_engine.ENFORCEMENT_OUTCOMES),
    ],
    ids=lambda v: v if isinstance(v, str) else "",
)
def test_type_unions_match_the_ts_source(name, python):
    assert list(python) == _ts_union(_ts_source("types.ts"), name)


def test_numeric_limits_match_the_ts_source():
    process = _ts_source("interceptors/process.ts")
    assert re.search(r"const MAX_SUBCOMMANDS = (\d+);", process).group(1) == str(py_interceptors.MAX_SUBCOMMANDS)
    engine = _ts_source("engine/event-engine.ts")
    assert re.search(r"maxBufferSize = (\d+);", engine).group(1) == str(py_engine.MAX_BUFFER_SIZE)
    correlation = _ts_source("engine/correlation.ts")
    assert re.search(r"constructor\(windowMs: number = (\d+)\)", correlation).group(1) == str(
        py_engine.DEFAULT_CORRELATION_WINDOW_MS
    )
    assert re.search(r"emittedCorrelations\.size > (\d+)\)", correlation).group(1) == str(
        py_engine.MAX_EMITTED_CORRELATIONS
    )


def test_monitor_limits_match_the_ts_source():
    process = _ts_source("monitors/process.ts")
    assert re.search(r"if \(info\.cpu <= (\d+)\)", process).group(1) == "90"
    assert re.search(r"intervalMs: number = (\d+)\)", process).group(1) == "5000"
    network = _ts_source("monitors/network.ts")
    assert re.search(r"burstWindowMs = (\d+);", network).group(1) == str(py_monitors.NetworkMonitor.BURST_WINDOW_MS)
    assert re.search(r"const alpha = ([\d.]+);", network).group(1) == "0.2"
    assert re.search(r"burstThreshold: number = (\d+)\)", network).group(1) == "3"
    assert re.search(r"windowCount < (\d+)\) return", network).group(1) == "3"
    filesystem = _ts_source("monitors/filesystem.ts")
    assert re.search(r"debounceMs = (\d+);", filesystem).group(1) == str(py_monitors.FilesystemMonitor.DEBOUNCE_MS)
    version = _ts_source("suspicious-binaries.ts")
    assert re.search(r"const VERSION = /(.*)/;", version).group(1) == py_monitors._VERSION.pattern
