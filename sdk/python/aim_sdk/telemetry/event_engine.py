"""
ARP event engine (L0) -- stage 3 of the runtime-protection port (#441), first slice.

A port of the TypeScript reference's ``EventEngine``
(``sdk/typescript/src/arp/engine/event-engine.ts``) and its cross-monitor
``CorrelationEngine`` (``sdk/typescript/src/arp/engine/correlation.ts``). The
engine is the central event bus: a caller emits an event, the engine stamps it
(id, timestamp, ``classifiedBy: "L0-rules"``), buffers it, hands it to every
event handler, evaluates the alert rules against it, carries out each matched
rule's action through an optional executor, hands each result to every
enforcement handler, and finally checks it for cross-monitor correlation, which
may emit one synthetic correlation event through the same pipeline.

What this slice is not
----------------------
Nothing in the SDK constructs an engine: it is not wired into ``secure()``,
``perform_action``, ``verify_action`` or any allow/deny path, and it starts no
monitor and patches no Python primitive. The process, network and filesystem
interceptors that feed it events are the second slice (``interceptors.py``).
The runtime twin (L1), coordinator (L2), monitors, the AI-layer interceptors and
an executor that signals processes (the TS ``EnforcementEngine``) are later
slices of stage 3. ``tests/test_arp_drift.py`` holds this engine to the TS
reference.

Differences from the TypeScript reference
-----------------------------------------
* Synchronous. ``emit`` runs handlers and the executor in the calling thread
  and returns the stamped event. A handler's return value is ignored; an
  executor must return an :class:`EnforcementResult`, and anything else
  (including an un-awaited coroutine) is reported as a ``failed`` result.
* ``emit`` takes the TS event shape as a mapping (``source``, ``category``,
  ``severity``, ``description``, ``data``) and rejects a non-mapping event, a
  non-mapping ``data`` and a missing or non-string ``source``, ``category``,
  ``severity`` or ``description`` with ``TypeError``. The engine keeps a copy of
  ``data``, so the flags a rule writes onto the event do not appear in the
  caller's dict.
* Rules may be :class:`AlertRule` objects or mappings in the TS ``AlertRule``
  shape (``minSeverity``, ``fieldMatch``, ``windowMs``,
  ``requireLlmConfirmation``); a malformed mapping raises ``ValueError``.

Field-match paths and event dicts use the TS key names (``classifiedBy``), so a
rule written for the TypeScript SDK reads the same event fields here.

Module-level imports are stdlib only. This is a telemetry producer: nothing on
the verify/deny path imports it.
"""
from __future__ import annotations

import math
import random
import re
import string
import time
import uuid
from dataclasses import dataclass, replace
from datetime import datetime, timedelta, timezone
from typing import Any, Callable, Dict, List, Mapping, Optional, Protocol, Sequence, Union

#: Severities, lowest first. Comparisons use positions in this tuple.
SEVERITY_ORDER = ("info", "low", "medium", "high", "critical")

#: The monitors an event may come from, as the TS ``MonitorType`` names them.
MONITOR_TYPES = (
    "process",
    "network",
    "filesystem",
    "skill",
    "heartbeat",
    "prompt",
    "mcp-protocol",
    "a2a-protocol",
)

#: Event categories, as the TS ``EventCategory`` names them.
EVENT_CATEGORIES = ("normal", "anomaly", "violation", "threat")

#: The actions a rule may name, as the TS ``EnforcementAction`` names them.
ENFORCEMENT_ACTIONS = ("log", "alert", "pause", "kill")

#: How an enforcement action ended, as the TS ``EnforcementOutcome`` names them.
ENFORCEMENT_OUTCOMES = ("executed", "failed", "no-target", "not-executed")

#: The event buffer is cut to its newer half when it grows past this.
MAX_BUFFER_SIZE = 10000

#: Default cross-monitor correlation window.
DEFAULT_CORRELATION_WINDOW_MS = 60000

#: The correlation engine forgets which source sets it reported past this many.
MAX_EMITTED_CORRELATIONS = 1000

_REQUIRED_EVENT_FIELDS = ("source", "category", "severity", "description")
_MISSING = object()
_EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)


def _severity_index(severity: Any) -> int:
    """Position in SEVERITY_ORDER, or -1 for an unknown severity (JS indexOf)."""
    try:
        return SEVERITY_ORDER.index(severity)
    except ValueError:
        return -1


def _severity_gte(a: Any, b: Any) -> bool:
    return _severity_index(a) >= _severity_index(b)


def _now_ms() -> float:
    return time.time() * 1000.0


def _iso_from_ms(ms: float) -> str:
    """``Date.prototype.toISOString``: UTC, millisecond precision, ``Z``."""
    dt = _EPOCH + timedelta(milliseconds=int(math.floor(ms)))
    return dt.strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


def _ms_from_iso(timestamp: str) -> float:
    """Inverse of :func:`_iso_from_ms`; NaN for a timestamp it cannot read."""
    try:
        text = timestamp[:-1] + "+00:00" if timestamp.endswith("Z") else timestamp
        dt = datetime.fromisoformat(text)
    except (TypeError, ValueError, AttributeError):
        return math.nan
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return float((dt - _EPOCH) // timedelta(milliseconds=1))


def _js_number(value: float) -> str:
    """``String(number)`` for the values the engine formats."""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, int):
        return str(value)
    if math.isnan(value):
        return "NaN"
    if math.isinf(value):
        return "Infinity" if value > 0 else "-Infinity"
    if value.is_integer() and abs(value) < 1e21:
        return str(int(value))
    return repr(value)


def _js_string(value: Any) -> str:
    """``String(value)`` as JavaScript would render a JSON-like value."""
    if value is None:
        return "null"
    if isinstance(value, str):
        return value
    if isinstance(value, (bool, int, float)):
        return _js_number(value)
    if isinstance(value, (list, tuple)):
        return ",".join("" if item is None else _js_string(item) for item in value)
    if isinstance(value, Mapping):
        return "[object Object]"
    return str(value)


# --------------------------------------------------------------------------- #
# Events, rules and results
# --------------------------------------------------------------------------- #
@dataclass
class ARPEvent:
    """An event after the engine stamped it. Mutable: L1/L2 reclassify it."""

    id: str
    timestamp: str
    source: str
    category: str
    severity: str
    description: str
    data: Dict[str, Any]
    classified_by: str = "L0-rules"

    def to_dict(self) -> Dict[str, Any]:
        """The event in the TS ``ARPEvent`` shape (``classifiedBy``)."""
        return {
            "id": self.id,
            "timestamp": self.timestamp,
            "source": self.source,
            "category": self.category,
            "severity": self.severity,
            "description": self.description,
            "data": self.data,
            "classifiedBy": self.classified_by,
        }


@dataclass(frozen=True)
class Threshold:
    """Match only once ``count`` events (from the rule's source) fall in the window."""

    count: int
    window_ms: float


@dataclass(frozen=True)
class AlertCondition:
    """Every field that is set must hold for a rule to match."""

    source: Optional[str] = None
    category: Optional[str] = None
    min_severity: Optional[str] = None
    #: Event field path (``"data.host"``) -> glob where ``*`` matches anything.
    field_match: Optional[Mapping[str, str]] = None
    threshold: Optional[Threshold] = None


@dataclass(frozen=True)
class AlertRule:
    name: str
    condition: AlertCondition
    action: str
    #: Only writes ``_llmReviewRequested``, ``_initialAction`` and
    #: ``_matchedRule`` onto the event's data. The action is never held back.
    require_llm_confirmation: bool = False

    @classmethod
    def from_dict(cls, raw: Mapping[str, Any]) -> "AlertRule":
        """Build from the TS ``AlertRule`` shape. Raises ValueError when malformed."""
        if not isinstance(raw, Mapping):
            raise ValueError(f"alert rule must be a mapping (received {type(raw).__name__})")
        name = raw.get("name")
        if not isinstance(name, str) or not name:
            raise ValueError("alert rule name must be a non-empty string")
        action = raw.get("action")
        if action not in ENFORCEMENT_ACTIONS:
            raise ValueError(
                f"alert rule {name!r}: action must be one of {', '.join(ENFORCEMENT_ACTIONS)} "
                f"(received {action!r})"
            )
        cond = raw.get("condition")
        if not isinstance(cond, Mapping):
            raise ValueError(f"alert rule {name!r}: condition must be a mapping")

        def _opt_str(key: str) -> Optional[str]:
            value = cond.get(key)
            if value is not None and not isinstance(value, str):
                raise ValueError(f"alert rule {name!r}: condition.{key} must be a string")
            return value

        min_severity = _opt_str("minSeverity")
        if min_severity is not None and min_severity not in SEVERITY_ORDER:
            raise ValueError(
                f"alert rule {name!r}: condition.minSeverity must be one of "
                f"{', '.join(SEVERITY_ORDER)} (received {min_severity!r})"
            )
        field_match = cond.get("fieldMatch")
        if field_match is not None:
            if not isinstance(field_match, Mapping) or not all(
                isinstance(k, str) and isinstance(v, str) for k, v in field_match.items()
            ):
                raise ValueError(
                    f"alert rule {name!r}: condition.fieldMatch must map strings to strings"
                )
            field_match = dict(field_match)
        threshold = cond.get("threshold")
        if threshold is not None:
            count = threshold.get("count") if isinstance(threshold, Mapping) else None
            window = threshold.get("windowMs") if isinstance(threshold, Mapping) else None
            if (
                isinstance(count, bool)
                or not isinstance(count, int)
                or isinstance(window, bool)
                or not isinstance(window, (int, float))
            ):
                raise ValueError(
                    f"alert rule {name!r}: condition.threshold must be "
                    "{count: integer, windowMs: number}"
                )
            threshold = Threshold(count=count, window_ms=window)
        llm = raw.get("requireLlmConfirmation", False)
        if not isinstance(llm, bool):
            raise ValueError(f"alert rule {name!r}: requireLlmConfirmation must be a boolean")
        return cls(
            name=name,
            condition=AlertCondition(
                source=_opt_str("source"),
                category=_opt_str("category"),
                min_severity=min_severity,
                field_match=field_match,
                threshold=threshold,
            ),
            action=action,
            require_llm_confirmation=llm,
        )


@dataclass(frozen=True)
class EnforcementResult:
    """The outcome of a matched rule's action, after it ran (or did not).

    ``success`` is true only when ``outcome == "executed"``; the engine makes the
    two agree before an enforcement handler sees the result.
    """

    action: str
    success: bool
    reason: str
    event: ARPEvent
    outcome: Optional[str] = None
    target_pid: Optional[int] = None


class EnforcementExecutor(Protocol):
    """Carries out an action. Anything with this method may be an engine's executor."""

    def execute(
        self, action: str, event: ARPEvent, target_pid: Optional[int] = None
    ) -> EnforcementResult:
        ...


EventHandler = Callable[[ARPEvent], Any]
EnforcementHandler = Callable[[EnforcementResult], Any]
RuleLike = Union[AlertRule, Mapping[str, Any]]


def default_rules() -> List[AlertRule]:
    """The TS engine's default rules, used when no rules are given."""
    return [
        AlertRule(
            name="critical-threat",
            condition=AlertCondition(category="threat", min_severity="critical"),
            action="kill",
            require_llm_confirmation=True,
        ),
        AlertRule(
            name="high-violation",
            condition=AlertCondition(category="violation", min_severity="high"),
            action="alert",
        ),
        AlertRule(
            name="anomaly-burst",
            condition=AlertCondition(
                category="anomaly", threshold=Threshold(count=10, window_ms=60000)
            ),
            action="alert",
            require_llm_confirmation=True,
        ),
        # AI-layer default rules
        AlertRule(
            name="prompt-injection-detected",
            condition=AlertCondition(source="prompt", category="threat", min_severity="high"),
            action="alert",
        ),
        AlertRule(
            name="credential-leak-detected",
            condition=AlertCondition(
                source="prompt", category="threat", field_match={"data.patternId": "OL-001"}
            ),
            action="alert",
        ),
        AlertRule(
            name="mcp-exploitation-detected",
            condition=AlertCondition(source="mcp-protocol", category="threat", min_severity="high"),
            action="alert",
        ),
        AlertRule(
            name="a2a-spoofing-detected",
            condition=AlertCondition(source="a2a-protocol", category="threat", min_severity="high"),
            action="alert",
        ),
    ]


# --------------------------------------------------------------------------- #
# Cross-monitor correlation
# --------------------------------------------------------------------------- #
class CorrelationEngine:
    """Reports events from two or more monitor sources inside one window.

    ``correlate`` returns a synthetic ``threat`` event, one severity level above
    the highest in the window (capped at ``critical``), the first time each set
    of sources is seen together; otherwise None.
    """

    def __init__(
        self,
        window_ms: float = DEFAULT_CORRELATION_WINDOW_MS,
        *,
        now: Optional[Callable[[], float]] = None,
    ) -> None:
        self.window_ms = window_ms
        self._now = now or _now_ms
        self._recent: List[ARPEvent] = []
        self._emitted: set = set()

    def correlate(self, event: ARPEvent) -> Optional[ARPEvent]:
        now = self._now()
        cutoff = now - self.window_ms

        while self._recent and _ms_from_iso(self._recent[0].timestamp) < cutoff:
            self._recent.pop(0)

        if len(self._emitted) > MAX_EMITTED_CORRELATIONS:
            self._emitted.clear()

        self._recent.append(event)

        sources = sorted({e.source for e in self._recent})
        if len(sources) < 2:
            return None

        key = "+".join(sources)
        if key in self._emitted:
            return None
        self._emitted.add(key)

        highest = "info"
        for e in self._recent:
            if _severity_index(e.severity) > _severity_index(highest):
                highest = e.severity
        escalated = SEVERITY_ORDER[min(_severity_index(highest) + 1, len(SEVERITY_ORDER) - 1)]

        suffix = "".join(random.choices(string.ascii_lowercase + string.digits, k=6))
        return ARPEvent(
            id=f"corr-{int(now)}-{suffix}",
            timestamp=_iso_from_ms(now),
            source=self._recent[-1].source,
            category="threat",
            severity=escalated,
            description=(
                f"Cross-monitor correlation: events detected from {', '.join(sources)} "
                f"within {_js_number(self.window_ms / 1000)}s window"
            ),
            data={
                "correlatedSources": sources,
                "eventCount": len(self._recent),
                "windowMs": self.window_ms,
                "correlationKey": key,
            },
            classified_by="L1-statistical",
        )

    def reset(self) -> None:
        self._recent.clear()
        self._emitted.clear()

    def get_window_size(self) -> int:
        return len(self._recent)


# --------------------------------------------------------------------------- #
# The engine
# --------------------------------------------------------------------------- #
class EventEngine:
    """Receives monitor events, evaluates rules, and reports enforcement results.

    :param rules: ``AlertRule`` objects or TS-shaped rule mappings. None means
        :func:`default_rules`; an empty sequence means no rules.
    :param executor: Carries out each matched rule's action before the
        enforcement handlers are called. Without one a matched action is not
        carried out and handlers receive ``success=False``,
        ``outcome="not-executed"``.
    :param now: Clock in epoch milliseconds, for tests.
    """

    def __init__(
        self,
        rules: Optional[Sequence[RuleLike]] = None,
        executor: Optional[EnforcementExecutor] = None,
        *,
        now: Optional[Callable[[], float]] = None,
        correlation_window_ms: float = DEFAULT_CORRELATION_WINDOW_MS,
    ) -> None:
        if rules is None:
            self.rules: List[AlertRule] = default_rules()
        else:
            self.rules = [r if isinstance(r, AlertRule) else AlertRule.from_dict(r) for r in rules]
        self._executor = executor
        self._now = now or _now_ms
        self._correlation = CorrelationEngine(correlation_window_ms, now=self._now)
        self._handlers: List[EventHandler] = []
        self._enforcement_handlers: List[EnforcementHandler] = []
        self._buffer: List[ARPEvent] = []

    def on_event(self, handler: EventHandler) -> None:
        """Register a handler for every event (logging, reporting)."""
        self._handlers.append(handler)

    def on_enforcement(self, handler: EnforcementHandler) -> None:
        """Register a handler for the result of each matched rule's action."""
        self._enforcement_handlers.append(handler)

    def emit(self, event: Mapping[str, Any]) -> ARPEvent:
        """Stamp an event, evaluate the rules against it, and return it."""
        if not isinstance(event, Mapping):
            raise TypeError(
                "EventEngine.emit(event): event must be a mapping with "
                "{ source, category, severity, description, data }"
            )
        data = event.get("data", _MISSING)
        if not isinstance(data, Mapping):
            received = "missing" if data is _MISSING else type(data).__name__
            raise TypeError(
                f"EventEngine.emit(event): event['data'] must be a mapping (received {received})"
            )
        for key in _REQUIRED_EVENT_FIELDS:
            if not isinstance(event.get(key), str):
                raise TypeError(f"EventEngine.emit(event): event[{key!r}] must be a string")

        full = ARPEvent(
            id=str(uuid.uuid4()),
            timestamp=_iso_from_ms(self._now()),
            source=event["source"],
            category=event["category"],
            severity=event["severity"],
            description=event["description"],
            data=dict(data),
            classified_by="L0-rules",
        )

        self._buffer.append(full)
        if len(self._buffer) > MAX_BUFFER_SIZE:
            self._buffer = self._buffer[-(MAX_BUFFER_SIZE // 2):]

        for handler in list(self._handlers):
            try:
                handler(full)
            except Exception:
                pass  # a handler error does not block the pipeline

        for rule in self._evaluate_rules(full):
            # A matched action is enforced now; the LLM flag only tags the event.
            if rule.require_llm_confirmation:
                full.data["_llmReviewRequested"] = True
                full.data["_initialAction"] = rule.action
                full.data["_matchedRule"] = rule.name

            result = self._enforce(rule, full)
            for handler in list(self._enforcement_handlers):
                try:
                    handler(result)
                except Exception:
                    pass

        # Synthetic correlation events carry a correlationKey and are not
        # correlated again, so the recursion stops after one level.
        if not full.data.get("correlationKey"):
            correlated = self._correlation.correlate(full)
            if correlated is not None:
                self.emit(
                    {
                        "source": correlated.source,
                        "category": correlated.category,
                        "severity": correlated.severity,
                        "description": correlated.description,
                        "data": correlated.data,
                    }
                )

        return full

    def reclassify(
        self, event: ARPEvent, new_category: str, new_severity: str, classified_by: str
    ) -> ARPEvent:
        """Update an event's classification in place (L1/L2 after re-analysis)."""
        event.category = new_category
        event.severity = new_severity
        event.classified_by = classified_by
        return event

    def get_recent_events(self, window_ms: float, source: Optional[str] = None) -> List[ARPEvent]:
        """Buffered events no older than ``window_ms``, optionally from one source."""
        cutoff = self._now() - window_ms
        return [
            e
            for e in self._buffer
            if not _ms_from_iso(e.timestamp) < cutoff and not (source and e.source != source)
        ]

    # -- rules ------------------------------------------------------------- #
    def _evaluate_rules(self, event: ARPEvent) -> List[AlertRule]:
        return [rule for rule in self.rules if self._rule_matches(rule, event)]

    def _rule_matches(self, rule: AlertRule, event: ARPEvent) -> bool:
        c = rule.condition
        if c.source and c.source != event.source:
            return False
        if c.category and c.category != event.category:
            return False
        if c.min_severity and not _severity_gte(event.severity, c.min_severity):
            return False
        if c.field_match:
            view = event.to_dict()
            for path, pattern in c.field_match.items():
                value = _nested_value(view, path)
                if value is _MISSING:
                    return False
                if not _match_pattern(_js_string(value), pattern):
                    return False
        if c.threshold:
            recent = self.get_recent_events(c.threshold.window_ms, c.source)
            if len(recent) < c.threshold.count:
                return False
        return True

    # -- enforcement ------------------------------------------------------- #
    def _enforce(self, rule: AlertRule, event: ARPEvent) -> EnforcementResult:
        action = rule.action
        if self._executor is None:
            return EnforcementResult(
                action=action,
                success=False,
                outcome="not-executed",
                reason=(
                    f'Rule "{rule.name}" matched: {event.description} '
                    "(not carried out: no enforcement executor is attached)"
                ),
                event=event,
            )
        try:
            result = self._executor.execute(action, event)
        except Exception as err:
            return EnforcementResult(
                action=action,
                success=False,
                outcome="failed",
                reason=f'Rule "{rule.name}" matched; the {action} action threw: {err}',
                event=event,
            )
        if not isinstance(result, EnforcementResult):
            close = getattr(result, "close", None)
            if callable(close) and hasattr(result, "send"):
                close()  # an un-awaited coroutine: close it rather than leak a warning
            return EnforcementResult(
                action=action,
                success=False,
                outcome="failed",
                reason=(
                    f'Rule "{rule.name}" matched; the executor returned '
                    f"{type(result).__name__}, not an EnforcementResult"
                ),
                event=event,
            )
        # An executor may leave outcome unset, or return a success that
        # disagrees with it: derive one from the other so handlers see them agree.
        if result.outcome is None:
            return replace(result, outcome="executed" if result.success else "failed")
        success = result.outcome == "executed"
        return result if result.success == success else replace(result, success=success)


def _nested_value(obj: Any, path: str) -> Any:
    """Follow a dotted path through mappings and lists; ``_MISSING`` if absent.

    A list answers to what a JS array does: ``length``, and an index written
    as JS writes it (``"1"``, not ``"01"``).
    """
    current = obj
    for part in path.split("."):
        if isinstance(current, Mapping):
            current = current.get(part, _MISSING)
        elif isinstance(current, (list, tuple)) and part == "length":
            current = len(current)
        elif (
            isinstance(current, (list, tuple))
            and re.fullmatch(r"0|[1-9][0-9]*", part)
            and int(part) < len(current)
        ):
            current = current[int(part)]
        else:
            return _MISSING
        if current is _MISSING:
            return _MISSING
    return current


def _match_pattern(value: str, pattern: str) -> bool:
    """Glob match where ``*`` matches any sequence and nothing else is special."""
    regex = ".*".join(re.escape(part) for part in pattern.split("*"))
    return re.fullmatch(regex, value) is not None
