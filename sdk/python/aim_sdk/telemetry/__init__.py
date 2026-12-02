"""
Causal-denial telemetry.

Captures why a blocked agent action happened by joining the injection cause
(detection inference), the classified intent, and the authorization outcome
(enforcement fact) into one correlated record. The full record is authoritative
and stays local; only an anonymized indicator may be shared.

Everything here is off the enforcement critical path and best-effort.

Port stage boundary
-------------------
This package is the ARP telemetry seam: **stage 1 of 3** in the recorded build
order of the runtime-protection port (tracked in issue #441). It is the correlation
envelope, the local correlated record, the joiner, and the ``telemetry.detection``
input, ported schema-identical to the TypeScript reference
(``sdk/typescript/src/telemetry``) so both SDKs feed one local log format
(``~/.opena2a/correlated-events.jsonl``).

Each stage gates the next:

* **Stage 2 -- the guard-socket client** (``guard.py``, shipped). JSON-lines over
  AF_UNIX to the NanoMind-Guard daemon: None on socket-absent (graceful
  unavailability, never a benign verdict), signed-fields-or-None, never a
  direct-HF fallback.
* **Stage 3 -- the engine port**, under way. Its first slice is the event
  engine (L0) with cross-monitor correlation (``event_engine.py``, shipped): a
  standalone class nothing in the SDK constructs, wired into no verify, deny or
  ``secure()`` path. Its second slice is the process, network and filesystem
  interceptors (``interceptors.py``, shipped), which wrap ``subprocess`` and
  ``os.system``, ``socket.socket.connect``, and ``builtins.open`` and ``os``
  file calls only while a caller has started one: importing them patches
  nothing, and nothing in the SDK starts one. Its fourth slice is the process,
  network and filesystem monitors (``monitors.py``, shipped), which poll ``ps``,
  the host's connection table and the watched directories on a daemon thread
  only while a caller has started one. All three are held to the TS reference
  by the behavioral drift suite (``tests/test_arp_drift.py``), which replays
  reference cases produced by the TS code through them. The rest of stage 3 is
  NOT begun and absent from this SDK: the AI-layer interceptors (prompt, MCP,
  A2A), the runtime twin (L1), coordinator (L2), the skill-capability and
  heartbeat monitors, and an executor that signals processes (the TS
  ``EnforcementEngine``).

ARP's contract holds at every stage, and this seam is a telemetry PRODUCER only:
detection output never enters ``verify_action`` or any PDP deny path
(2026-06-07 CA decision). ``aim_sdk.enforcement`` and ``aim_sdk.decision`` -- the
modules that decide allow/deny -- do not import this package, and the only
consumer of a detection part is the client's telemetry recorder.
"""
from .correlation import (
    CORRELATION_ID_PREFIX,
    CORRELATION_HEADER,
    CORRELATION_BAGGAGE_KEY,
    mint_correlation_id,
    is_correlation_id,
    correlation_headers,
    extract_correlation_id,
)
from .correlated_record import (
    TELEMETRY_SCHEMA_VERSION,
    EnforcementInput,
    IntentInput,
    DetectionInput,
    EnforcementFact,
    IntentInference,
    DetectionInference,
    AssemblyMeta,
    CorrelatedRecord,
    SharedIndicator,
    SharedIndicatorContext,
    build_correlated_record,
    assert_observed_invariant,
    to_shared_indicator,
    record_from_dict,
)
from .local_writer import (
    CORRELATED_FILE,
    default_data_dir,
    write_correlated_record,
    read_correlated_records,
)
from .joiner import CorrelationJoiner, is_high_confidence
from .technique_mapping import (
    MATRIX_SNAPSHOT_VERSION,
    TECHNIQUE_ID_RE,
    KNOWN_TECHNIQUE_IDS,
    INTERIM_ATTACK_CLASS_MAP,
    InterimMappingEntry,
    is_valid_technique_id,
    is_technique_id_format,
    map_attack_class,
    interim_technique_fields,
)
from .guard import (
    FALLBACK_SOCK_PATH,
    GUARD_SIGNATURE_ALGORITHM,
    SIGNED_FIELDS,
    GuardPublicKey,
    GuardVerdict,
    NanoMindGuardClient,
    canonicalize_guard_result_payload,
    resolve_socket_path,
    verify_guard_signature,
)
from .event_engine import (
    ARPEvent,
    AlertCondition,
    AlertRule,
    CorrelationEngine,
    EnforcementExecutor,
    EnforcementResult,
    EventEngine,
    Threshold,
    default_rules,
)
from .interceptors import (
    FilesystemInterceptor,
    NetworkInterceptor,
    ProcessInterceptor,
)
from .monitors import (
    FilesystemMonitor,
    NetworkMonitor,
    ProcessMonitor,
)

# The relay names are loaded on first use (PEP 562). ``relay`` imports
# ``requests`` for the upload; the rest of this package is stdlib-only, so
# importing it (and the guard-socket client) must not need ``requests``.
_RELAY_EXPORTS = (
    "CorrelatedRelay",
    "FlushResult",
    "DEFAULT_REGISTRY_URL",
    "RUNTIME_TELEMETRY_PATH",
    "RELAY_EVENT_TYPE",
    "SENTINEL_PACKAGE_NAME",
    "open_a2a_home",
    "derive_sensor_token",
    "detect_runtime_env",
    "days_since_install",
)


def __getattr__(name):
    if name in _RELAY_EXPORTS:
        from . import relay

        value = getattr(relay, name)
        globals()[name] = value
        return value
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


__all__ = [
    # correlation
    "CORRELATION_ID_PREFIX",
    "CORRELATION_HEADER",
    "CORRELATION_BAGGAGE_KEY",
    "mint_correlation_id",
    "is_correlation_id",
    "correlation_headers",
    "extract_correlation_id",
    # correlated record
    "TELEMETRY_SCHEMA_VERSION",
    "EnforcementInput",
    "IntentInput",
    "DetectionInput",
    "EnforcementFact",
    "IntentInference",
    "DetectionInference",
    "AssemblyMeta",
    "CorrelatedRecord",
    "SharedIndicator",
    "SharedIndicatorContext",
    "build_correlated_record",
    "assert_observed_invariant",
    "to_shared_indicator",
    "record_from_dict",
    # local writer
    "CORRELATED_FILE",
    "default_data_dir",
    "write_correlated_record",
    "read_correlated_records",
    # joiner
    "CorrelationJoiner",
    "is_high_confidence",
    # technique mapping
    "MATRIX_SNAPSHOT_VERSION",
    "TECHNIQUE_ID_RE",
    "KNOWN_TECHNIQUE_IDS",
    "INTERIM_ATTACK_CLASS_MAP",
    "InterimMappingEntry",
    "is_valid_technique_id",
    "is_technique_id_format",
    "map_attack_class",
    "interim_technique_fields",
    # guard-socket client
    "FALLBACK_SOCK_PATH",
    "GUARD_SIGNATURE_ALGORITHM",
    "SIGNED_FIELDS",
    "GuardPublicKey",
    "GuardVerdict",
    "NanoMindGuardClient",
    "canonicalize_guard_result_payload",
    "resolve_socket_path",
    "verify_guard_signature",
    # event engine (stage 3, L0)
    "ARPEvent",
    "AlertCondition",
    "AlertRule",
    "CorrelationEngine",
    "EnforcementExecutor",
    "EnforcementResult",
    "EventEngine",
    "Threshold",
    "default_rules",
    # interceptors (stage 3)
    "FilesystemInterceptor",
    "NetworkInterceptor",
    "ProcessInterceptor",
    # monitors (stage 3)
    "FilesystemMonitor",
    "NetworkMonitor",
    "ProcessMonitor",
    # relay
    "CorrelatedRelay",
    "FlushResult",
    "DEFAULT_REGISTRY_URL",
    "RUNTIME_TELEMETRY_PATH",
    "RELAY_EVENT_TYPE",
    "SENTINEL_PACKAGE_NAME",
    "open_a2a_home",
    "derive_sensor_token",
    "detect_runtime_env",
    "days_since_install",
]
