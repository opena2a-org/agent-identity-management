# AIM OTel demo: `gen_ai.agent.*` authorization attributes

A runnable example of the authorization-decision telemetry the AIM backend emits
on every `fga.authorize` span. The stack (OpenTelemetry Collector → Tempo /
Prometheus / Loki → Grafana) receives one synthetic trace, metric, and log so you
can see the attributes land end to end.

## The eight attributes

AIM's fine-grained authorization engine computes an allow/deny decision from
trust, drift, and scan signals. At that decision point it sets eight namespaced
attributes on the `fga.authorize` span:

| Attribute | Type | Example | Meaning |
|---|---|---|---|
| `gen_ai.agent.capability` | string | `payments:transfer` | capability the agent requested |
| `gen_ai.agent.public_key.algorithm` | string | `Ed25519+ML-DSA-65` | agent signing-key algorithm (classical, or classical+PQC) |
| `gen_ai.agent.trust.score` | double | `0.92` | trust score used in the decision |
| `gen_ai.agent.trust.method` | string | `aim/trust-calculator` | how the trust score was derived |
| `gen_ai.agent.drift.score` | double | `0.0` | configuration/behavior drift score |
| `gen_ai.agent.drift.method` | string | `aim/drift-capability-diff` | how drift was measured |
| `gen_ai.agent.scan.verdict` | string | `clean` | security scan verdict |
| `gen_ai.agent.scan.method` | string | `aim/registry-asc` | source of the scan verdict |

The names track the OpenTelemetry GenAI SemConv proposal
[open-telemetry/semantic-conventions-genai#291](https://github.com/open-telemetry/semantic-conventions-genai/pull/291).
AIM emits them because it genuinely produces these signals at its authorization
decision point.

### `*.method` semantics

Each `*.method` is a stable producer label naming *how* the paired signal is
derived, not per-record provenance. `gen_ai.agent.scan.method = aim/registry-asc`
means AIM read the verdict replicated from the Registry Agent Security Context;
AIM does not observe which underlying scanner produced it, so it does not claim
one.

A `*.method` is only emitted alongside its paired score/verdict. There are no
orphan method labels.

## The agent identifier: `gen_ai.agent.id`

The `fga.authorize` span also carries `gen_ai.agent.id`. Unlike the eight
attributes above, this key is defined upstream in the OpenTelemetry GenAI
semantic conventions (stability: development) as the unique and stable
identifier of the agent resource, assigned by its provider.

| Attribute | Type | Example | Meaning |
|---|---|---|---|
| `gen_ai.agent.id` | string | `did:aip:aim_00000000-0000-0000-0000-deadbeefcafe` | AIM's AIP identifier for the agent AIM resolved |

- The value is AIM's identifier for the agent AIM resolved: `did:aip:aim_`
  followed by the agent's UUID in AIM. On the authorization path it comes from
  the agent row AIM loaded; on the SDK verification path it comes from the
  agent whose signature AIM verified. It is never a value taken from the
  request. When AIM resolves no agent, the span carries no `gen_ai.agent.id`.
- AIM applies no trace-context propagator to an incoming request, so its spans
  start their own traces and do not share a trace ID with the calling agent's
  spans. An agent's own instrumentation joins its spans to AIM's by setting
  `gen_ai.agent.id` on them to the same value.
- The value changes form when AIM adopts the AIP 1.1 `did:web` agent form. The
  `did:aip:aim_<uuid>` form stays resolvable as an alias.

## Run it

```bash
./smoke-test.sh
```

This boots its own copy of the stack under a per-run compose project, sends
one trace/metric/log, verifies each landed in its backend, prints `PASS` /
`FAIL`, and removes that project with its volumes on exit. A stack you started
with `docker compose up -d` is never stopped or removed; if it holds the ports,
the smoke test says so and exits 1. To change ports, copy `env.example` to
`.env` first. `gen-signal.sh` is the standalone signal generator the smoke test
uses; run it directly against a collector with
`./gen-signal.sh <otlp-grpc-port>`.

To look at the signals afterwards, run `KEEP_STACKS=1 ./smoke-test.sh` (it
prints the command that removes the stack), or `docker compose up -d` and send
one with `./gen-signal.sh`. Open Grafana (default `http://localhost:3001`) and
inspect the `fga.authorize` trace in Tempo to see the eight attributes and
`gen_ai.agent.id` on the span.

## The tool call decision event

The backend can also emit an event for each decision on an agent's tool call. It
is off by default (`AIM_TOOL_CALL_DECISION_EVENTS=true` turns it on) and follows
a proposal that may change; its names are in one table, dated 2026-12-27:
[`tool_call_decision_names.go`](../../internal/telemetry/tool_call_decision_names.go).

In this directory:

```bash
go run ./tool-call-decision
```

This makes three decisions with the backend's own engine over an agent held in
memory: an allowed call, a denied one, and one let through in monitoring mode. It
exports them over OTLP to a receiver it starts itself on a loopback port, and
prints each event as it arrived. It needs no Docker.

To send them to this stack's collector instead:

```bash
docker compose up -d
go run ./tool-call-decision -endpoint http://localhost:4317
```

The events have `service.name` `aim-tool-call-decision-demo`; the collector's
`debug` exporter writes what it receives to its log
(`docker compose logs otel-collector`).

## Notes

- This example emits **only** the `gen_ai.agent.*` namespace for the eight
  authorization attributes. The production backend additionally emits the legacy
  `agent.*` keys in parallel during an internal dashboard-migration window; that
  parallel set is deliberately omitted here.
- `agent.drift_score` is also emitted as a Prometheus **gauge** (separate from the
  span attribute) for alerting. The metric name is intentionally unchanged.
