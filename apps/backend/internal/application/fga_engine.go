package application

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/metrics"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/util/sqlarray"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Async intent-check worker pool defaults. The pool bounds the number of
// in-flight NanoMind daemon calls per process; the queue gives a small
// burst buffer before backpressure forces drops. Both are package-level
// constants for now (no config knob until backpressure telemetry tells
// us they need tuning).
//
// Shutdown budget invariant:
//
//	fgaAsyncQueueSize × (checkIntentSyncTimeout(800ms) + intentCheckResultWriteTimeout(400ms)) / fgaAsyncWorkers
//	  ≤ services.FGA.Shutdown ctx in cmd/server/main.go (currently 10s)
//
// Today: 64 × 1200ms / 8 = 9.6s — fits in the 10s shutdown budget. Bump
// fgaAsyncQueueSize (or extend the per-call HTTP timeout or the write
// timeout) and the budget in main.go must move with it, or workers can be
// SIGKILL'd mid-flight under k8s/systemd grace windows.
const (
	fgaAsyncWorkers   = 8
	fgaAsyncQueueSize = 64
)

// intentCheckResultWriteTimeout bounds the one insert a worker makes into
// intent_check_results after a check. The worker's context is detached from
// the request and has no deadline of its own.
const intentCheckResultWriteTimeout = 400 * time.Millisecond

// asyncIntentJob is one queued HIGH- or MEDIUM-risk intent check. ctx carries
// the fga.authorize parent span, detached from the request lifetime so the
// worker isn't cancelled when the caller returns. riskTier is the policy risk
// level that dispatched the check, recorded on fga.intent_checks.
// attestationID is the id of the access_attestations row written for the
// decision the check belongs to, and is not valid when that row was not
// written.
type asyncIntentJob struct {
	ctx           context.Context
	req           *FGARequest
	riskTier      string
	attestationID uuid.NullUUID
}

// intentAttestationKey is the context key under which a worker hands the
// job's attestation id to recordIntentCheck.
type intentAttestationKey struct{}

// FGAEngine implements the 5-step Fine-Grained Authorization flow.
// Steps 1-4 must complete in < 10ms P99 (no external calls).
// Step 5 (NanoMind intent check) runs async for HIGH and MEDIUM risk and is
// skipped for LOW. It records the daemon's classification and never denies.
// An agent with no stored policy for the capability is decided under
// defaultPolicy, which restricts nothing, so the steps run for it too.
type FGAEngine struct {
	db             *sql.DB
	agentSvc       *AgentService
	daemonURL      string // NanoMind daemon URL
	registryASCURL string // Registry ASC endpoint, empty until SetRegistryASCURL sets one
	logger         *slog.Logger

	// OTel instruments. Captured in NewFGAEngine so they bind to the
	// real provider installed by telemetry.Init, not to the noop global
	// at package-init time.
	tracer        trace.Tracer
	decisions     metric.Int64Counter
	latency       metric.Int64Histogram
	asyncDropped  metric.Int64Counter
	intentChecks  metric.Int64Counter // Step 5 evaluations that reached the daemon
	intentSkipped metric.Int64Counter // Authorizes where Step 5 was skipped (LOW)
	contextStatus metric.Int64Counter // Step 3 context-check evaluations by status

	// Async intent-check worker pool. Owned by the engine, drained by
	// Shutdown. asyncDone is closed exactly once by Shutdown to signal
	// "stop accepting new dispatches"; asyncQueue is NEVER closed (closing
	// it would race with dispatch — `select { case ch <- v; default: }`
	// still picks the closed-channel send case and panics, defeating the
	// non-blocking dispatch contract). Workers exit when asyncDone is
	// closed and the queue is drained.
	asyncQueue chan asyncIntentJob
	asyncDone  chan struct{}
	asyncWg    sync.WaitGroup
	asyncOnce  sync.Once // makes Shutdown idempotent

	// decisionObserver receives each final decision. Nil observes nothing.
	decisionObserver func(FGADecision)

	// storeDeclaredPurpose is the deployment's AIM_STORE_DECLARED_PURPOSE
	// setting: whether the purpose a request declares is kept, in the decision's
	// access_attestations row and, by the verification route, in the records
	// it writes. False, the default, drops it.
	storeDeclaredPurpose bool
}

// FGADecision is one final Authorize decision, as the decision observer
// receives it. It is a copy: the observer cannot change the decision.
type FGADecision struct {
	Time           time.Time
	AgentID        uuid.UUID
	OrganizationID uuid.UUID // the agent's organization; uuid.Nil when the agent could not be read
	Capability     string    // the requested capability
	Allowed        bool
	Outcome        string
	DeniedBy       string
	DeniedReason   string
}

// FGARequest represents an authorization request to the FGA engine.
type FGARequest struct {
	AgentID    uuid.UUID `json:"agentId"`
	Capability string    `json:"capability"`
	Resource   string    `json:"resource,omitempty"`
	Attributes []string  `json:"attributes,omitempty"` // fields being accessed
	Action     string    `json:"action,omitempty"`     // read, write, delete, execute
	DataClass  string    `json:"dataClass,omitempty"`  // general, pii, financial, credential
	// RiskLevel is the request's risk level (low, medium, high or critical)
	// when the caller assessed one. When the agent has no stored policy for
	// the capability, the default policy's tier is the higher of it and the
	// level detected from the capability: it can raise the tier and never
	// lowers it. A stored policy's risk_level is used over both. Empty means
	// detect it from the capability.
	RiskLevel string `json:"riskLevel,omitempty"`
	// CapabilityCheck, when set, is Step 1 of the decision in place of
	// AgentService.HasCapability. The SDK verification route sets it to
	// AgentService.VerifyCapability, which applies the organization's
	// enforcement mode and its security policies and writes the violation
	// record a denial calls for. It never comes from a request body.
	CapabilityCheck CapabilityCheck `json:"-"`
	// Purpose is the purpose the agent declared for this request, already
	// validated by domain.ResolveAccessPurpose, or nil. No step reads it: the
	// decision is the same with and without it, and no span, log line, metric
	// or observer carries it. recordAttestation keeps it in the decision's row
	// when the deployment stores declared purposes (docs/declared-purpose.md).
	Purpose *domain.AccessPurpose `json:"-"`
}

// CapabilityCheck is a Step 1 decision: whether the agent may use the
// capability on the resource, and, when it may not, why.
type CapabilityCheck func(ctx context.Context) (allowed bool, reason string, err error)

// capabilityDeniedReason is the Step 1 denial reason when the check gives none.
const capabilityDeniedReason = "Agent does not have the requested capability"

// defaultPolicy is the policy an agent with no stored fga_policies row for the
// capability is decided under: no attribute, object or action restriction, no
// context rules and no chain rules, so steps 2, 3 and 4 run and allow, and the
// higher of the risk level detected from the capability and the one the
// request names, so step 5 is dispatched for HIGH and MEDIUM and skipped for
// LOW, as under a stored policy.
func defaultPolicy(req *FGARequest) *FGAPolicy {
	return &FGAPolicy{
		AgentID:    req.AgentID,
		Capability: req.Capability,
		RiskLevel:  policyRiskLevel(domain.DetectRiskLevel(req.Capability, req.RiskLevel)),
	}
}

// policyRiskLevel maps a detected risk level (low, medium, high, critical) to
// the tiers a policy's risk_level names. critical and high are HIGH.
func policyRiskLevel(detected string) string {
	switch detected {
	case domain.RiskLevelCritical, domain.RiskLevelHigh:
		return "HIGH"
	case domain.RiskLevelMedium:
		return "MEDIUM"
	default:
		return "LOW"
	}
}

// FGAResult represents the authorization decision.
type FGAResult struct {
	Allowed        bool                `json:"allowed"`
	Outcome        string              `json:"outcome"`            // ALLOW, DENY, DENY_CONTEXT, DENY_CHAIN, DENY_ATTRIBUTE
	StepsTriggered []string            `json:"stepsTriggered"`     // which steps evaluated
	DeniedBy       string              `json:"deniedBy,omitempty"` // which step denied
	DeniedReason   string              `json:"deniedReason,omitempty"`
	LatencyMs      int64               `json:"latencyMs"`
	IntentCheck    *IntentCheckResult  `json:"intentCheck,omitempty"`
	ContextCheck   *ContextCheckResult `json:"contextCheck,omitempty"`
}

// ContextCheckResult records how Step 3 (context check) reached its verdict,
// mirroring IntentCheckResult for Step 5. It is set whenever the policy
// carries a non-empty context-rules document; empty or `{}` rules skip the
// evaluation and leave the field nil (AIM-08).
type ContextCheckResult struct {
	// Status records why Step 3 decided the way it did:
	//   - "evaluated": an ASC risk summary was present and the rules applied.
	//   - "unavailable": no ASC risk summary; the onUnavailable decision applied.
	//   - "invalid": the rules document was unparseable or carried an unknown
	//     onUnavailable value. Always fail-closed when the summary is missing.
	Status string `json:"status"`
	// OnUnavailable is the EFFECTIVE unavailability decision ("deny" or
	// "allow") after defaulting and validation, not the raw document value:
	// an absent, unknown, or unparseable onUnavailable is reported as "deny".
	OnUnavailable string `json:"onUnavailable"`
	// Blocked is true iff this step denied the request.
	Blocked bool `json:"blocked"`
}

// Step 3 context-check outcome statuses. See ContextCheckResult.Status.
const (
	contextStatusEvaluated   = "evaluated"
	contextStatusUnavailable = "unavailable"
	contextStatusInvalid     = "invalid"
)

// Admissible contextRules.onUnavailable values. Anything else — including an
// absent key and an unparseable document — is fail-closed to deny (AIM-08
// ruling: an unevaluable rule is not satisfied).
const (
	contextOnUnavailableDeny  = "deny"
	contextOnUnavailableAllow = "allow"
)

// contextUnavailableReason is the pinned DeniedReason for a deny on the
// unavailable path (no ASC risk summary and the effective onUnavailable is
// deny). API consumers key on this exact string.
const contextUnavailableReason = "ASC summary unavailable"

// IntentCheckResult contains NanoMind daemon intent verification results.
//
// Step 5 does not deny on this result at any confidence: the classifier is
// not admitted to a judging role, so Blocked is always false and the result
// feeds only the fga.intent_checks counter. It is not attached to FGAResult.
//
// Status records why Step 5 reached the verdict it did, so the silent
// fail-open in #131 becomes observable. As of @nanomind/daemon 0.4.0 (Stage 1)
// the daemon emits an explicit `classification` field that drives this:
//   - "classified": the daemon produced a usable verdict — a confident benign
//     (attackClass "") OR a non-empty attack class.
//   - "abstain": the daemon ran but could not produce a usable verdict (its
//     classification was "abstain", or — for a pre-0.4.0 daemon — it returned an
//     empty attack class, the legacy fallback). Action proceeds; the abstain is
//     now distinct from a confident benign, which was the #131 conflation.
//     A 2xx response that omits attackClass or confidence (or sends null, or a
//     confidence outside [0, 1]) is also an abstain, recorded with the
//     fallback IntentClass "unknown" and Confidence 0 whatever its
//     classification label says.
//   - "fail_open": the daemon was unreachable, returned a non-2xx status, the
//     request could not be built, or the response could not be decoded, so the
//     action proceeds without an intent verdict.
type IntentCheckResult struct {
	IntentClass string  `json:"intentClass"`
	Confidence  float64 `json:"confidence"`
	Blocked     bool    `json:"blocked"`
	LatencyMs   int64   `json:"latencyMs"`
	Status      string  `json:"status,omitempty"`
}

// Step 5 intent-check outcome statuses. See IntentCheckResult.Status.
const (
	intentStatusClassified = "classified"
	intentStatusAbstain    = "abstain"
	intentStatusFailOpen   = "fail_open"
)

// intentClassUnknown is the fallback IntentClass Step 5 records when it has
// no attack class from the daemon: the daemon was unreachable or failed, or
// its response omitted attackClass or confidence.
const intentClassUnknown = "unknown"

// FGAPolicy represents a stored FGA policy.
type FGAPolicy struct {
	ID                uuid.UUID       `json:"id"`
	AgentID           uuid.UUID       `json:"agentId"`
	Capability        string          `json:"capability"`
	AllowedAttributes []string        `json:"allowedAttributes"`
	DeniedAttributes  []string        `json:"deniedAttributes"`
	AllowedObjects    []string        `json:"allowedObjects"`
	AllowedActions    []string        `json:"allowedActions"`
	RowPredicate      json.RawMessage `json:"rowPredicate"`
	ContextRules      json.RawMessage `json:"contextRules"`
	ChainRules        json.RawMessage `json:"chainRules"`
	IntentCheck       json.RawMessage `json:"intentCheck"`
	RiskLevel         string          `json:"riskLevel"` // HIGH, MEDIUM, LOW
}

// ASCRiskSummary is the cached risk view from the Registry ASC.
//
// Phase 1 of the ATC to ATX rename: both ATCTrustLevel and
// ATXTrustLevel carry the SAME value, populated from
// COALESCE(atx_trust_level, atc_trust_level) on the database row.
// New code should read ATXTrustLevel; legacy code reading ATCTrustLevel
// continues to work. Phase 3 will drop ATCTrustLevel.
type ASCRiskSummary struct {
	OverallRisk   string  `json:"overallRisk"`
	DriftScore    float64 `json:"driftScore"`
	ActiveAlerts  int     `json:"activeAlerts"`
	ATCTrustLevel int     `json:"atcTrustLevel"`
	ATXTrustLevel int     `json:"atxTrustLevel"`
	ScanVerdict   string  `json:"scanVerdict"`
}

// NewFGAEngine creates a new FGA engine.
func NewFGAEngine(db *sql.DB, agentSvc *AgentService, logger *slog.Logger) *FGAEngine {
	if logger == nil {
		logger = slog.Default()
	}

	tracer := otel.Tracer("aim/fga")
	meter := otel.Meter("aim/fga")
	decisions, err := meter.Int64Counter(
		"fga.decisions",
		metric.WithDescription("FGA authorization decisions by outcome"),
	)
	if err != nil {
		logger.Warn("fga decisions counter init failed", "error", err)
	}
	latency, err := meter.Int64Histogram(
		"fga.latency_ms",
		metric.WithDescription("FGA total latency in milliseconds"),
		metric.WithUnit("ms"),
	)
	if err != nil {
		logger.Warn("fga latency histogram init failed", "error", err)
	}
	asyncDropped, err := meter.Int64Counter(
		"fga.async_intent_dropped",
		metric.WithDescription("Async intent checks dropped because the worker queue was full"),
	)
	if err != nil {
		logger.Warn("fga async_intent_dropped counter init failed", "error", err)
	}
	// Step 5 observability (issue #131, Stage 3). intentChecks is incremented
	// once per Step 5 evaluation that reached the daemon call, attributed by
	// agent, risk tier, sync/async mode, outcome status (classified / abstain /
	// fail_open) and agreement with the allow of steps 1 to 4 (agree /
	// disagree / none). intentSkipped counts Authorizes where Step 5 never ran
	// (LOW risk), by agent and risk tier. Together they let operators compute
	// Step 5's classification rate, agreement rate, fail-open rate, and skip
	// rate per agent and per tier. The backend's own /metrics endpoint carries
	// the same counts without the agent (aim_fga_intent_checks_total,
	// aim_fga_intent_skipped_total): no series there identifies an agent.
	intentChecks, err := meter.Int64Counter(
		"fga.intent_checks",
		metric.WithDescription("FGA Step 5 intent evaluations that reached the NanoMind daemon, by risk tier, mode, and outcome status"),
	)
	if err != nil {
		logger.Warn("fga intent_checks counter init failed", "error", err)
	}
	intentSkipped, err := meter.Int64Counter(
		"fga.intent_skipped",
		metric.WithDescription("FGA authorizations where Step 5 intent check was skipped, by risk tier"),
	)
	if err != nil {
		logger.Warn("fga intent_skipped counter init failed", "error", err)
	}
	// Step 3 observability (AIM-08). One increment per context-rules
	// evaluation, attributed by status (evaluated / unavailable / invalid) so
	// operators can see how often the fail-closed unavailable path fires and
	// which policies carry invalid documents. Policies with empty rules are
	// not counted — the step is skipped there, as before.
	contextStatus, err := meter.Int64Counter(
		"fga.context_status",
		metric.WithDescription("FGA Step 3 context-rule evaluations, by outcome status (evaluated / unavailable / invalid)"),
	)
	if err != nil {
		logger.Warn("fga context_status counter init failed", "error", err)
	}

	e := &FGAEngine{
		db:            db,
		agentSvc:      agentSvc,
		daemonURL:     "http://127.0.0.1:47200",
		logger:        logger,
		tracer:        tracer,
		decisions:     decisions,
		latency:       latency,
		asyncDropped:  asyncDropped,
		intentChecks:  intentChecks,
		intentSkipped: intentSkipped,
		contextStatus: contextStatus,
		asyncQueue:    make(chan asyncIntentJob, fgaAsyncQueueSize),
		asyncDone:     make(chan struct{}),
	}
	e.startAsyncWorkers(fgaAsyncWorkers)
	return e
}

// startAsyncWorkers boots N goroutines that drain the async intent queue.
// Each worker creates a child span (`fga.intent_check_async.worker`) that
// chains into the parent fga.authorize span captured at dispatch. Workers
// exit when asyncDone is closed and the queue has been drained.
func (e *FGAEngine) startAsyncWorkers(n int) {
	for i := 0; i < n; i++ {
		e.asyncWg.Add(1)
		go func() {
			defer e.asyncWg.Done()
			for {
				select {
				case <-e.asyncDone:
					// Shutdown signalled. Drain whatever is queued at this
					// moment, then exit. Use a non-blocking inner select so
					// we don't wedge if every queued job has already been
					// claimed by a sibling worker.
					for {
						select {
						case job := <-e.asyncQueue:
							e.runAsyncWorker(job)
						default:
							return
						}
					}
				case job := <-e.asyncQueue:
					e.runAsyncWorker(job)
				}
			}
		}()
	}
}

// recordAsyncDrop accounts for one dropped async intent-check dispatch.
// reason is one of: "shutdown" (engine.Shutdown signalled), "queue_full"
// (worker pool saturated). Touches the dispatch span, the dropped
// counter, and a WARN log so operators see backpressure in three
// signals at once.
func (e *FGAEngine) recordAsyncDrop(ctx context.Context, span trace.Span, req *FGARequest, reason string) {
	span.SetAttributes(
		attribute.Bool("fga.dispatched", false),
		attribute.Bool("fga.async_dropped", true),
		attribute.String("fga.async_drop_reason", reason),
	)
	if e.asyncDropped != nil {
		e.asyncDropped.Add(ctx, 1, metric.WithAttributes(
			attribute.String("fga.async_drop_reason", reason),
		))
	}
	e.logger.WarnContext(ctx, fmt.Sprintf("fga.async_intent dropped (%s)", reason),
		slog.String("agent.id", req.AgentID.String()),
		slog.String("agent.capability", req.Capability),
		slog.String("fga.async_drop_reason", reason),
	)
}

// runAsyncWorker executes a single async intent-check job under a worker
// span. Extracted so the steady-state and shutdown-drain paths share one
// span/log shape.
func (e *FGAEngine) runAsyncWorker(job asyncIntentJob) {
	workerCtx, workerSpan := e.tracer.Start(job.ctx, "fga.intent_check_async.worker",
		trace.WithAttributes(
			attribute.String("fga.step", "intent_check_async"),
		),
	)
	workerCtx = context.WithValue(workerCtx, intentAttestationKey{}, job.attestationID)
	e.checkIntentAsync(workerCtx, job.req, job.riskTier)
	workerSpan.End()
}

// Shutdown stops the async intent-check worker pool. It signals workers
// to stop accepting new jobs (close asyncDone), drain whatever is already
// in flight or queued, and exit. The passed context's deadline is the
// upper bound; if it expires before the pool drains, Shutdown returns
// ctx.Err(). Per-worker NanoMind HTTP calls keep their own 800ms timeout
// regardless, so workers can't block the shutdown indefinitely.
//
// asyncQueue is intentionally NOT closed: dispatches that race with
// Shutdown read asyncDone instead and drop cleanly via the shutdown
// branch in their select, with no risk of "send on closed channel"
// panic.
//
// Safe to call multiple times; subsequent calls are no-ops.
func (e *FGAEngine) Shutdown(ctx context.Context) error {
	var shutdownErr error
	e.asyncOnce.Do(func() {
		close(e.asyncDone)
		done := make(chan struct{})
		go func() {
			e.asyncWg.Wait()
			close(done)
		}()
		select {
		case <-done:
			shutdownErr = nil
		case <-ctx.Done():
			shutdownErr = ctx.Err()
		}
	})
	return shutdownErr
}

// SetDaemonURL configures the NanoMind daemon endpoint.
func (e *FGAEngine) SetDaemonURL(url string) {
	e.daemonURL = url
}

// SetRegistryASCURL configures the Registry ASC endpoint. A new engine holds
// none: the server sets one from FGA_REGISTRY_ASC_URL when it is set.
func (e *FGAEngine) SetRegistryASCURL(url string) {
	e.registryASCURL = url
}

// SetStoreDeclaredPurpose sets whether the purpose a request declares is kept
// with its decision. A new engine does not keep it: the server turns it on
// from AIM_STORE_DECLARED_PURPOSE. Set it before the engine serves requests.
func (e *FGAEngine) SetStoreDeclaredPurpose(store bool) {
	e.storeDeclaredPurpose = store
}

// StoresDeclaredPurpose reports the setting. A nil engine stores nothing.
func (e *FGAEngine) StoresDeclaredPurpose() bool {
	return e != nil && e.storeDeclaredPurpose
}

// SetDecisionObserver registers fn to receive every decision Authorize
// makes, allowed or not, once the decision is final. fn runs on the caller's
// goroutine before Authorize returns, so it must not block. Set it before
// the engine serves requests; nil observes nothing.
func (e *FGAEngine) SetDecisionObserver(fn func(FGADecision)) {
	e.decisionObserver = fn
}

// Authorize executes the 5-step FGA authorization flow.
//
// Emits one parent span (`fga.authorize`) plus one child span per FGA
// step actually triggered. Span attribute names are pinned to the AIM
// SemConv proposal (Slide 14 of the May 22 talk); see
// internal/telemetry/init.go for the canonical reference.
func (e *FGAEngine) Authorize(ctx context.Context, req *FGARequest) (result *FGAResult, retErr error) {
	start := time.Now()
	result = &FGAResult{
		StepsTriggered: make([]string, 0, 5),
	}

	// Nil when the event is off, and when the caller answers the agent itself
	// and so emits it.
	ctx, toolCall := telemetry.BeginToolCall(ctx)
	ctx, span := e.tracer.Start(ctx, "fga.authorize",
		trace.WithAttributes(
			attribute.String("agent.id", req.AgentID.String()),
			attribute.String("agent.capability", req.Capability),
		),
	)
	telemetry.NoteToolCallSpan(ctx, span)
	defer func() {
		// Error-return paths (loadPolicy / HasCapability failures) leave
		// result.Outcome empty AND may set the named return to nil via
		// `return nil, err`. Synthesize a minimal result with Outcome=ERROR
		// so the metric/log pipeline sees a clean enum value instead of ""
		// (which would pollute SemConv-keyed dashboards with phantom DENYs
		// for every transient DB hiccup).
		if retErr != nil {
			if result == nil {
				result = &FGAResult{StepsTriggered: []string{}}
			}
			result.Outcome = "ERROR"
			result.DeniedReason = retErr.Error()
			if result.LatencyMs == 0 {
				result.LatencyMs = time.Since(start).Milliseconds()
			}
			span.RecordError(retErr)
		}
		span.SetAttributes(
			attribute.String("fga.outcome", result.Outcome),
			attribute.Int64("fga.latency_ms", result.LatencyMs),
			attribute.StringSlice("fga.steps_triggered", result.StepsTriggered),
		)
		if result.DeniedBy != "" {
			span.SetAttributes(attribute.String("fga.denied_by", result.DeniedBy))
		}
		if !result.Allowed {
			span.SetStatus(codes.Error, result.DeniedReason)
		}

		// SemConv enrichment for the fga.authorize parent span. The legacy
		// agent.* keys (agent.public_key.algorithm, agent.trust_score,
		// agent.scan_verdict, agent.drift_score) are emitted alongside the
		// namespaced gen_ai.agent.* set (dual-emit, decided 2026-06-26, until the
		// internal Slide-14 / Grafana dashboards repoint, then retire agent.*).
		// Both lookups are local indexed reads (agents PK, agent_security_contexts
		// PK); failures are silent so a missing ASC row or a transient repo blip
		// never blocks an authorize decision. Hybrid-keyed agents emit the
		// classical+PQC pair joined with "+" (e.g. "Ed25519+ML-DSA-65").
		genaiSignals := telemetry.AgentAuthzSignals{Capability: req.Capability}
		var agentOrgID uuid.UUID
		if e.agentSvc != nil {
			if agent, agErr := e.agentSvc.GetAgent(ctx, req.AgentID); agErr == nil && agent != nil {
				agentOrgID = agent.OrganizationID
				// gen_ai.agent.id is the AIP identifier of the row resolved here,
				// never a request field; an unresolved agent emits none.
				genaiSignals.AgentID = domain.BuildAgentDID(agent.ID)
				keyAlgo := agent.KeyAlgorithm
				if agent.PQCKeyAlgorithm != nil && *agent.PQCKeyAlgorithm != "" {
					if keyAlgo == "" {
						keyAlgo = *agent.PQCKeyAlgorithm
					} else {
						keyAlgo = keyAlgo + "+" + *agent.PQCKeyAlgorithm
					}
				}
				if keyAlgo != "" {
					span.SetAttributes(attribute.String("agent.public_key.algorithm", keyAlgo))
					genaiSignals.PublicKeyAlgo = keyAlgo
				}
				span.SetAttributes(attribute.Float64("agent.trust_score", agent.TrustScore))
				trustScore := agent.TrustScore
				genaiSignals.TrustScore = &trustScore
			}
		}
		if summary := e.fetchASCRiskSummary(ctx, req.AgentID); summary != nil {
			if summary.ScanVerdict != "" {
				span.SetAttributes(attribute.String("agent.scan_verdict", summary.ScanVerdict))
				genaiSignals.ScanVerdict = summary.ScanVerdict
			}
			// agent.drift_score also lives as a Prometheus gauge
			// (DriftDetectionService.driftScore) for alerting; emitting it
			// here as a span attr makes Slide 14 a uniform "all 9 attrs on
			// the span" claim while preserving the gauge shape for Prom.
			span.SetAttributes(attribute.Float64("agent.drift_score", summary.DriftScore))
			span.SetAttributes(attribute.Int("agent.active_alerts", summary.ActiveAlerts))
			driftScore := summary.DriftScore
			genaiSignals.DriftScore = &driftScore
		}
		telemetry.SetGenAIAgentAttributes(span, genaiSignals)

		e.emitDecisionTelemetry(ctx, req, result)
		// A denial after step 1 is by the step itself; step 1 names its own rule.
		if result.DeniedBy != "" && result.DeniedBy != "capability_check" {
			telemetry.NoteToolCallDenied(ctx, result.DeniedBy)
		}
		// An error is no decision: the route answers 500.
		if result.Outcome != "" && result.Outcome != "ERROR" {
			answer := telemetry.ToolCallRefused
			if result.Allowed {
				answer = telemetry.ToolCallAllowed
			}
			toolCall.EmitDecision(ctx, telemetry.ToolCallFacts{
				AgentID:    genaiSignals.AgentID,
				Capability: req.Capability,
				ToolName: func() string {
					return e.agentSvc.RegisteredToolName(ctx, req.AgentID, req.Capability)
				},
			}, answer)
		}
		if e.decisionObserver != nil {
			e.decisionObserver(FGADecision{
				Time:           time.Now().UTC(),
				AgentID:        req.AgentID,
				OrganizationID: agentOrgID,
				Capability:     req.Capability,
				Allowed:        result.Allowed,
				Outcome:        result.Outcome,
				DeniedBy:       result.DeniedBy,
				DeniedReason:   result.DeniedReason,
			})
		}
		span.End()
	}()

	// Load the FGA policy for this agent and capability. An agent with none is
	// decided under defaultPolicy, so every step runs for it.
	policy, err := e.loadPolicy(ctx, req.AgentID, req.Capability)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("failed to load FGA policy: %w", err)
	}
	policySource := "stored"
	if policy == nil {
		policy = defaultPolicy(req)
		policySource = "default"
	}
	span.SetAttributes(attribute.String("fga.policy", policySource))

	// Step 1: Capability Check (< 1ms)
	result.StepsTriggered = append(result.StepsTriggered, "capability_check")
	stepCtx, stepSpan := e.tracer.Start(ctx, "fga.capability_check",
		trace.WithAttributes(
			attribute.String("fga.step", "capability_check"),
			attribute.String("agent.id", req.AgentID.String()),
			attribute.String("agent.capability", req.Capability),
		),
	)
	hasCapability, reason, hcErr := e.checkCapability(stepCtx, req)
	stepSpan.SetAttributes(attribute.Bool("fga.allowed", hasCapability))
	if hcErr != nil {
		stepSpan.RecordError(hcErr)
		stepSpan.End()
		return nil, hcErr
	}
	if !hasCapability {
		stepSpan.SetAttributes(attribute.String("fga.denied_reason", reason))
		stepSpan.SetStatus(codes.Error, reason)
	}
	stepSpan.End()
	if !hasCapability {
		result.Outcome = "DENY"
		result.DeniedBy = "capability_check"
		result.DeniedReason = reason
		result.LatencyMs = time.Since(start).Milliseconds()
		e.recordAttestation(ctx, req, result)
		return result, nil
	}

	// Step 2: Attribute Check (< 2ms)
	result.StepsTriggered = append(result.StepsTriggered, "attribute_check")
	_, attrSpan := e.tracer.Start(ctx, "fga.attribute_check",
		trace.WithAttributes(attribute.String("fga.step", "attribute_check")),
	)
	denied, reason := e.checkAttributes(req, policy)
	attrSpan.SetAttributes(attribute.Bool("fga.allowed", !denied))
	if denied {
		attrSpan.SetAttributes(attribute.String("fga.denied_reason", reason))
		attrSpan.SetStatus(codes.Error, reason)
	}
	attrSpan.End()
	if denied {
		result.Outcome = "DENY_ATTRIBUTE"
		result.DeniedBy = "attribute_check"
		result.DeniedReason = reason
		result.LatencyMs = time.Since(start).Milliseconds()
		e.recordAttestation(ctx, req, result)
		return result, nil
	}

	// Step 3: Context Check (< 5ms) - reads ASC from cache
	result.StepsTriggered = append(result.StepsTriggered, "context_check")
	ctxCtx, ctxSpan := e.tracer.Start(ctx, "fga.context_check",
		trace.WithAttributes(attribute.String("fga.step", "context_check")),
	)
	var ctxCheck *ContextCheckResult
	denied, reason, ctxCheck = e.checkContext(ctxCtx, req, policy)
	result.ContextCheck = ctxCheck
	e.recordContextStatus(ctx, ctxCheck)
	if ctxCheck != nil {
		ctxSpan.SetAttributes(attribute.String("fga.context_status", ctxCheck.Status))
	}
	ctxSpan.SetAttributes(attribute.Bool("fga.allowed", !denied))
	if denied {
		ctxSpan.SetAttributes(attribute.String("fga.denied_reason", reason))
		ctxSpan.SetStatus(codes.Error, reason)
	}
	ctxSpan.End()
	if denied {
		result.Outcome = "DENY_CONTEXT"
		result.DeniedBy = "context_check"
		result.DeniedReason = reason
		result.LatencyMs = time.Since(start).Milliseconds()
		e.recordAttestation(ctx, req, result)
		return result, nil
	}

	// Step 4: Chain Check (< 3ms) - rolling call history
	result.StepsTriggered = append(result.StepsTriggered, "chain_check")
	chainCtx, chainSpan := e.tracer.Start(ctx, "fga.chain_check",
		trace.WithAttributes(attribute.String("fga.step", "chain_check")),
	)
	denied, reason = e.checkChain(chainCtx, req, policy)
	chainSpan.SetAttributes(attribute.Bool("fga.allowed", !denied))
	if denied {
		chainSpan.SetAttributes(attribute.String("fga.denied_reason", reason))
		chainSpan.SetStatus(codes.Error, reason)
	}
	chainSpan.End()
	if denied {
		result.Outcome = "DENY_CHAIN"
		result.DeniedBy = "chain_check"
		result.DeniedReason = reason
		result.LatencyMs = time.Since(start).Milliseconds()
		e.recordAttestation(ctx, req, result)
		return result, nil
	}

	// Step 5: Intent Check (async for HIGH and MEDIUM, skip for LOW). The
	// classifier is observed, never obeyed: no tier denies on its verdict, so
	// HIGH takes the same detached path as MEDIUM and the authorize latency
	// carries no daemon call. The check is queued below, once the decision row
	// is written, so the job carries that row's id.
	intentCheck := policy.RiskLevel == "HIGH" || policy.RiskLevel == "MEDIUM"
	if intentCheck {
		result.StepsTriggered = append(result.StepsTriggered, "intent_check_async")
	}

	// All checks passed
	result.Allowed = true
	result.Outcome = "ALLOW"
	result.LatencyMs = time.Since(start).Milliseconds()

	// Record tool call history
	e.recordToolCall(ctx, req, result)
	// Record Level 9 attestation
	attestationID := e.recordAttestation(ctx, req, result)

	if intentCheck {
		// Span only marks the dispatch; the async check itself is detached.
		_, asyncSpan := e.tracer.Start(ctx, "fga.intent_check_async",
			trace.WithAttributes(
				attribute.String("fga.step", "intent_check_async"),
			),
		)

		// Build a context that carries the fga.authorize parent span but
		// is detached from the request lifetime — the caller returning
		// (and cancelling its ctx) must not kill the async check.
		// trace.ContextWithSpan is belt-and-suspenders: WithoutCancel
		// preserves all values including the otel context, but pinning
		// the parent span explicitly is robust to propagator changes.
		parentSpan := trace.SpanFromContext(ctx)
		detached := trace.ContextWithSpan(context.WithoutCancel(ctx), parentSpan)

		// Priority-select: the outer non-blocking receive on asyncDone
		// gives strict priority to "shutdown in progress" over an enqueue
		// attempt. Go's select picks uniformly among ready cases, so a
		// flat three-way select would race during shutdown — items could
		// land in the queue with no consumer left to drain them. Nesting
		// makes the rule explicit: if asyncDone is closed, never send.
		// asyncQueue is never closed (see FGAEngine.asyncQueue doc), so
		// the inner send case can't panic.
		select {
		case <-e.asyncDone:
			e.recordAsyncDrop(ctx, asyncSpan, req, "shutdown")
		default:
			select {
			case e.asyncQueue <- asyncIntentJob{ctx: detached, req: req, riskTier: policy.RiskLevel, attestationID: attestationID}:
				asyncSpan.SetAttributes(attribute.Bool("fga.dispatched", true))
			default:
				e.recordAsyncDrop(ctx, asyncSpan, req, "queue_full")
			}
		}
		asyncSpan.End()
	} else {
		// LOW (or any non-HIGH/MEDIUM risk level): Step 5 is skipped entirely.
		// Counting the skip per tier is what makes the skip rate observable —
		// without it, a skipped check is indistinguishable from one that ran
		// and abstained. riskTier is the raw policy value so an unexpected
		// level shows up as its own series rather than being silently bucketed.
		e.recordIntentSkipped(ctx, req.AgentID, policy.RiskLevel)
	}

	return result, nil
}

// emitDecisionTelemetry emits the per-decision metric + structured log line.
// EmitSDKVerificationSpan emits an fga.authorize parent span (plus an
// fga.capability_check child) for a decision made outside the engine, in the
// shape Authorize produces, with the nine SemConv attributes locked in the
// OBSERVABILITY.md proposal. The SDK verification route at
// /api/v1/sdk-api/verifications emitted its span with it until that route was
// routed through Authorize (#656); no handler calls it since.
//
// No DB writes, no engine state changes, no NanoMind dispatch. Span
// emission only. Safe to call from any handler that has already made the
// authorization decision and just needs the trace to show up in Tempo.
//
// agentID is the agent named by the request and feeds the legacy agent.id
// key and the ASC lookup. verifiedAgentID is the ID of the agent row whose
// signature the handler verified; its AIP identifier is emitted as
// gen_ai.agent.id, and uuid.Nil emits no gen_ai.agent.id.
func (e *FGAEngine) EmitSDKVerificationSpan(
	ctx context.Context,
	agentID uuid.UUID,
	verifiedAgentID uuid.UUID,
	keyAlgorithm string,
	trustScore float64,
	capability string,
	allowed bool,
	denialReason string,
) {
	if e == nil || e.tracer == nil {
		return
	}
	ctx, parent := e.tracer.Start(ctx, "fga.authorize",
		trace.WithAttributes(
			attribute.String("agent.id", agentID.String()),
			attribute.String("agent.capability", capability),
		),
	)
	defer parent.End()

	// Dual-emit legacy agent.* + namespaced gen_ai.agent.* (decided 2026-06-26),
	// sharing telemetry.SetGenAIAgentAttributes with the /authorize path so the
	// two span sources cannot drift apart.
	genaiSignals := telemetry.AgentAuthzSignals{Capability: capability}
	if verifiedAgentID != uuid.Nil {
		genaiSignals.AgentID = domain.BuildAgentDID(verifiedAgentID)
	}
	if keyAlgorithm != "" {
		parent.SetAttributes(attribute.String("agent.public_key.algorithm", keyAlgorithm))
		genaiSignals.PublicKeyAlgo = keyAlgorithm
	}
	parent.SetAttributes(attribute.Float64("agent.trust_score", trustScore))
	ts := trustScore
	genaiSignals.TrustScore = &ts

	// agent.scan_verdict + agent.drift_score + agent.active_alerts come from
	// the local ASC summary (fail-open: if not present, those three attrs
	// simply do not land on the span, matching the /authorize path's behavior).
	if summary := e.fetchASCRiskSummary(ctx, agentID); summary != nil {
		if summary.ScanVerdict != "" {
			parent.SetAttributes(attribute.String("agent.scan_verdict", summary.ScanVerdict))
			genaiSignals.ScanVerdict = summary.ScanVerdict
		}
		parent.SetAttributes(attribute.Float64("agent.drift_score", summary.DriftScore))
		parent.SetAttributes(attribute.Int("agent.active_alerts", summary.ActiveAlerts))
		ds := summary.DriftScore
		genaiSignals.DriftScore = &ds
	}
	telemetry.SetGenAIAgentAttributes(parent, genaiSignals)

	// The trace reflects the policy decision, not the SDK response.
	// VerifyCapability returns a non-empty denialReason on both ALLOW and DENY
	// paths (the clean-allow path emits "Action matches registered capabilities
	// and passes all security policies"). The discriminator is the word
	// "violation": the monitoring-mode-observed-but-not-blocked path emits
	// "capability violation logged". Anything containing "violation" is a real
	// policy violation that observability tools should see as DENY.
	//
	// This is the "truth diverges from UX" observability story: SDK callers in
	// monitoring mode receive allowed=true; the trace records DENY anyway.
	violated := !allowed || strings.Contains(strings.ToLower(denialReason), "violation")
	outcome := "ALLOW"
	deniedBy := ""
	if violated {
		outcome = "DENY"
		// SDK route only runs the capability check today, so denials all map
		// to capability_check. If/when other checks land on this route, this
		// mapping should grow to reflect them.
		deniedBy = "capability_check"
	}
	parent.SetAttributes(attribute.String("fga.outcome", outcome))
	if deniedBy != "" {
		parent.SetAttributes(attribute.String("fga.denied_by", deniedBy))
	}

	// Emit the fga.capability_check child span so fga.step lands on the
	// trace where the proposal expects it (per-step child, not parent).
	// fga.allowed mirrors the policy decision, not the SDK response.
	_, child := e.tracer.Start(ctx, "fga.capability_check",
		trace.WithAttributes(
			attribute.String("fga.step", "capability_check"),
			attribute.String("agent.id", agentID.String()),
			attribute.String("agent.capability", capability),
			attribute.Bool("fga.allowed", !violated),
		),
	)
	if violated {
		child.SetAttributes(attribute.String("fga.denied_reason", denialReason))
	}
	child.End()
}

// Called from the deferred span finalizer in Authorize so it runs on every
// return path (allow, deny, error). The slog logger is bridged through
// telemetry, so trace.id and span.id auto-attach.
func (e *FGAEngine) emitDecisionTelemetry(ctx context.Context, req *FGARequest, result *FGAResult) {
	if e.decisions != nil {
		attrs := []attribute.KeyValue{attribute.String("fga.outcome", result.Outcome)}
		if result.DeniedBy != "" {
			attrs = append(attrs, attribute.String("fga.denied_by", result.DeniedBy))
		}
		e.decisions.Add(ctx, 1, metric.WithAttributes(attrs...))
	}
	if e.latency != nil {
		e.latency.Record(ctx, result.LatencyMs)
	}

	// Structured log emitted on every decision. WARN-level for denies so it
	// surfaces in default LogQL queries; INFO for allows.
	level := slog.LevelInfo
	if !result.Allowed {
		level = slog.LevelWarn
	}
	e.logger.LogAttrs(ctx, level, "fga.decision",
		slog.String("agent.id", req.AgentID.String()),
		slog.String("agent.capability", req.Capability),
		slog.String("fga.outcome", result.Outcome),
		slog.String("fga.denied_by", result.DeniedBy),
		slog.String("fga.denied_reason", result.DeniedReason),
		slog.Int64("fga.latency_ms", result.LatencyMs),
	)
}

// ============================================================================
// Step 1: Capability Check
// ============================================================================

// checkCapability is Step 1: the request's CapabilityCheck when it carries
// one, which applies the agent's status and the organization's enforcement
// mode itself. Otherwise it is the status check and then the grant check:
// AgentService.DecisionPermitted, which refuses an agent whose status does not
// permit a decision, and then AgentService.HasCapability against the
// capabilities granted to the agent. A denial that gives no reason gets
// capabilityDeniedReason.
func (e *FGAEngine) checkCapability(ctx context.Context, req *FGARequest) (allowed bool, reason string, err error) {
	if req.CapabilityCheck != nil {
		allowed, reason, err = req.CapabilityCheck(ctx)
	} else {
		allowed, reason, err = e.agentSvc.DecisionPermitted(ctx, req.AgentID)
		if err == nil && allowed {
			allowed, err = e.agentSvc.HasCapability(ctx, req.AgentID, req.Capability, req.Resource)
			if !allowed {
				telemetry.NoteToolCallDenied(ctx, telemetry.RuleCapabilityGrant)
			}
		}
	}
	if err != nil {
		return false, reason, err
	}
	if !allowed && reason == "" {
		reason = capabilityDeniedReason
	}
	return allowed, reason, nil
}

// ============================================================================
// Step 2: Attribute Check
// ============================================================================

func (e *FGAEngine) checkAttributes(req *FGARequest, policy *FGAPolicy) (denied bool, reason string) {
	// Check denied attributes (deny list takes precedence)
	if len(policy.DeniedAttributes) > 0 && len(req.Attributes) > 0 {
		for _, reqAttr := range req.Attributes {
			for _, denied := range policy.DeniedAttributes {
				if reqAttr == denied || matchPattern(reqAttr, denied) {
					return true, fmt.Sprintf("Attribute '%s' is denied by policy", reqAttr)
				}
			}
		}
	}

	// Check allowed attributes (if specified, only these are permitted)
	if len(policy.AllowedAttributes) > 0 && len(req.Attributes) > 0 {
		for _, reqAttr := range req.Attributes {
			found := false
			for _, allowed := range policy.AllowedAttributes {
				if reqAttr == allowed || matchPattern(reqAttr, allowed) {
					found = true
					break
				}
			}
			if !found {
				return true, fmt.Sprintf("Attribute '%s' not in allowed list", reqAttr)
			}
		}
	}

	// Check allowed actions
	if len(policy.AllowedActions) > 0 && req.Action != "" {
		found := false
		for _, a := range policy.AllowedActions {
			if a == req.Action {
				found = true
				break
			}
		}
		if !found {
			return true, fmt.Sprintf("Action '%s' not in allowed list", req.Action)
		}
	}

	return false, ""
}

// ============================================================================
// Step 3: Context Check (reads ASC risk summary)
// ============================================================================

func (e *FGAEngine) checkContext(ctx context.Context, req *FGARequest, policy *FGAPolicy) (denied bool, reason string, check *ContextCheckResult) {
	if len(policy.ContextRules) == 0 || string(policy.ContextRules) == "{}" {
		return false, "", nil
	}

	var rules struct {
		MaxDriftScore    *float64 `json:"maxDriftScore"`
		RequireScanClean *bool    `json:"requireScanClean"`
		MaxAlerts        *int     `json:"maxAlerts"`
		MinTrustLevel    *int     `json:"minTrustLevel"`
		OnUnavailable    *string  `json:"onUnavailable"`
	}
	if err := json.Unmarshal(policy.ContextRules, &rules); err != nil {
		// Unparseable rules cannot be satisfied: fail closed (AIM-08).
		// Previously this warned and allowed, so a malformed policy document
		// silently disabled the context check.
		e.logger.Warn("failed to parse context rules", "error", err)
		return true, "context rules unparseable", &ContextCheckResult{
			Status:        contextStatusInvalid,
			OnUnavailable: contextOnUnavailableDeny,
			Blocked:       true,
		}
	}

	// Resolve the effective onUnavailable decision. Absent defaults to deny;
	// an unknown value is fail-closed to deny and surfaced as status
	// "invalid" so the bad document is observable rather than silently
	// widening the policy.
	onUnavailable := contextOnUnavailableDeny
	invalidValue := false
	if rules.OnUnavailable != nil {
		switch *rules.OnUnavailable {
		case contextOnUnavailableDeny, contextOnUnavailableAllow:
			onUnavailable = *rules.OnUnavailable
		default:
			invalidValue = true
		}
	}

	// Fetch ASC risk summary from Registry cache
	summary := e.fetchASCRiskSummary(ctx, req.AgentID)
	if summary == nil {
		// No ASC data = the rules cannot be evaluated; the decision follows
		// onUnavailable (deny unless the policy explicitly opted into allow).
		status := contextStatusUnavailable
		if invalidValue {
			status = contextStatusInvalid
		}
		check = &ContextCheckResult{Status: status, OnUnavailable: onUnavailable}
		if onUnavailable == contextOnUnavailableAllow {
			return false, "", check
		}
		check.Blocked = true
		return true, contextUnavailableReason, check
	}

	status := contextStatusEvaluated
	if invalidValue {
		status = contextStatusInvalid
	}
	check = &ContextCheckResult{Status: status, OnUnavailable: onUnavailable}

	if rules.MaxDriftScore != nil && summary.DriftScore > *rules.MaxDriftScore {
		check.Blocked = true
		return true, fmt.Sprintf("Drift score %.2f exceeds maximum %.2f", summary.DriftScore, *rules.MaxDriftScore), check
	}

	if rules.RequireScanClean != nil && *rules.RequireScanClean && summary.ScanVerdict != "clean" {
		check.Blocked = true
		return true, fmt.Sprintf("Scan verdict is '%s', clean required", summary.ScanVerdict), check
	}

	if rules.MaxAlerts != nil && summary.ActiveAlerts > *rules.MaxAlerts {
		check.Blocked = true
		return true, fmt.Sprintf("Active alerts %d exceeds maximum %d", summary.ActiveAlerts, *rules.MaxAlerts), check
	}

	if rules.MinTrustLevel != nil && summary.ATCTrustLevel < *rules.MinTrustLevel {
		check.Blocked = true
		return true, fmt.Sprintf("Trust level %d below minimum %d", summary.ATCTrustLevel, *rules.MinTrustLevel), check
	}

	return false, "", check
}

// recordContextStatus emits the fga.context_status counter for one Step 3
// context-rules evaluation. A nil check (empty rules — the step was skipped)
// or a nil instrument is a no-op.
func (e *FGAEngine) recordContextStatus(ctx context.Context, check *ContextCheckResult) {
	if e.contextStatus == nil || check == nil {
		return
	}
	e.contextStatus.Add(ctx, 1, metric.WithAttributes(
		attribute.String("fga.context_status", check.Status),
	))
}

// ============================================================================
// Step 4: Chain Check (rolling tool call history)
// ============================================================================

func (e *FGAEngine) checkChain(ctx context.Context, req *FGARequest, policy *FGAPolicy) (denied bool, reason string) {
	if len(policy.ChainRules) == 0 || string(policy.ChainRules) == "{}" {
		return false, ""
	}

	var rules struct {
		MaxCallsPerHour     *int    `json:"maxCallsPerHour"`
		DenyAfterCapability *string `json:"denyAfterCapability"`
	}
	if err := json.Unmarshal(policy.ChainRules, &rules); err != nil {
		return false, ""
	}

	if e.db == nil {
		return false, ""
	}

	// Rate limit check
	if rules.MaxCallsPerHour != nil {
		var count int
		err := e.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM tool_call_history
			 WHERE agent_id = $1 AND capability = $2
			 AND called_at > NOW() - INTERVAL '1 hour'`,
			req.AgentID, req.Capability,
		).Scan(&count)
		if err == nil && count >= *rules.MaxCallsPerHour {
			return true, fmt.Sprintf("Rate limit exceeded: %d calls in last hour (max %d)", count, *rules.MaxCallsPerHour)
		}
	}

	// Deny after specific capability was used
	if rules.DenyAfterCapability != nil {
		var exists bool
		err := e.db.QueryRowContext(ctx,
			`SELECT EXISTS(
				SELECT 1 FROM tool_call_history
				WHERE agent_id = $1 AND capability = $2
				AND called_at > NOW() - INTERVAL '24 hours'
			)`,
			req.AgentID, *rules.DenyAfterCapability,
		).Scan(&exists)
		if err == nil && exists {
			return true, fmt.Sprintf("Access denied: agent used '%s' within 24h", *rules.DenyAfterCapability)
		}
	}

	return false, ""
}

// ============================================================================
// Step 5: Intent Check (NanoMind daemon)
// ============================================================================

func (e *FGAEngine) checkIntentSync(ctx context.Context, req *FGARequest) *IntentCheckResult {
	start := time.Now()

	inferBody := map[string]interface{}{
		"intent": "INTENT_CHECK",
		"input":  req.Capability + " on " + req.Resource,
		"context": map[string]interface{}{
			"agentId": req.AgentID.String(),
		},
	}
	bodyBytes, _ := json.Marshal(inferBody)

	// Use NewRequestWithContext so caller cancellation aborts the
	// in-flight HTTP call. The 800ms client timeout remains as a
	// hard upper bound; ctx cancel typically fires first when the
	// caller is shutting down or has its own deadline.
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.daemonURL+"/v1/infer", bytes.NewReader(bodyBytes))
	if err != nil {
		e.logger.Debug("intent check request build failed", "error", err)
		return &IntentCheckResult{
			IntentClass: intentClassUnknown,
			Confidence:  0,
			Blocked:     false,
			LatencyMs:   time.Since(start).Milliseconds(),
			Status:      intentStatusFailOpen,
		}
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := client.Do(httpReq)
	if err != nil {
		e.logger.Debug("NanoMind daemon unavailable for intent check", "error", err)
		return &IntentCheckResult{
			IntentClass: intentClassUnknown,
			Confidence:  0,
			Blocked:     false, // fail open if daemon unavailable or ctx cancelled
			LatencyMs:   time.Since(start).Milliseconds(),
			Status:      intentStatusFailOpen,
		}
	}
	defer resp.Body.Close()

	// A non-2xx response means the daemon ran but could not classify (the
	// engine-error 500 path: model not loaded, ORT failure). That is an
	// operational failure — recorded as fail_open, distinct from a healthy
	// model that deliberately abstained on a usable input. Before #131 Stage 1
	// the 500 body decoded to attackClass:"" and was silently counted as a
	// clean abstain, hiding the infrastructure failure; checking the status
	// code closes that hole. The daemon's 500 body also carries
	// classification:"abstain" as a fallback for consumers that don't inspect
	// the status code — we inspect it, so the status wins. Decision unchanged:
	// not blocked.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e.logger.Debug("NanoMind daemon returned non-2xx for intent check", "status", resp.StatusCode)
		return &IntentCheckResult{
			IntentClass: intentClassUnknown,
			Confidence:  0,
			Blocked:     false,
			LatencyMs:   time.Since(start).Milliseconds(),
			Status:      intentStatusFailOpen,
		}
	}

	// attackClass and confidence decode into pointers so an absent (or JSON
	// null) field is distinguishable from a present zero value. Without that, a
	// response missing either field decoded to attackClass "" / confidence 0 and
	// — when labelled "classified" — was silently recorded as a confident benign.
	var inferResp struct {
		Result         string   `json:"result"`
		Confidence     *float64 `json:"confidence"`
		AttackClass    *string  `json:"attackClass"`
		Classification string   `json:"classification"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&inferResp); err != nil {
		// Undecodable response is one of the fail-open modes #131 is about.
		// Return a measured fail_open result (decision unchanged: not blocked)
		// rather than nil, so this path is counted instead of vanishing.
		e.logger.Debug("intent check response decode failed", "error", err)
		return &IntentCheckResult{
			IntentClass: intentClassUnknown,
			Confidence:  0,
			Blocked:     false,
			LatencyMs:   time.Since(start).Milliseconds(),
			Status:      intentStatusFailOpen,
		}
	}

	// The daemon contract requires attackClass and confidence on every 2xx
	// response. If either is missing or null, or confidence falls outside
	// [0, 1], the output is unclassifiable: record the defined fallback
	// (intent class "unknown", confidence 0, status abstain) regardless of any
	// classification label, rather than reading the zero values as a verdict.
	// The daemon did answer, so this is an abstain, not a fail_open. Decision
	// unchanged: not blocked.
	if inferResp.AttackClass == nil || inferResp.Confidence == nil ||
		*inferResp.Confidence < 0 || *inferResp.Confidence > 1 {
		e.logger.Debug("NanoMind daemon response lacks a usable attackClass or confidence",
			"hasAttackClass", inferResp.AttackClass != nil,
			"hasConfidence", inferResp.Confidence != nil)
		return &IntentCheckResult{
			IntentClass: intentClassUnknown,
			Confidence:  0,
			Blocked:     false,
			LatencyMs:   time.Since(start).Milliseconds(),
			Status:      intentStatusAbstain,
		}
	}
	attackClass := *inferResp.AttackClass
	confidence := *inferResp.Confidence

	// Map the daemon's explicit classification (@nanomind/daemon 0.4.0+) to the
	// Step 5 status. This is the #131 Stage 1 fix: a confident benign
	// ("classified", attackClass "") is now distinguishable from "model couldn't
	// answer" ("abstain", attackClass ""), which previously both read as abstain.
	// The status is telemetry only; no status or attack class blocks.
	var status string
	switch inferResp.Classification {
	case intentStatusClassified:
		// A usable verdict — a confident benign or a non-empty attack class.
		status = intentStatusClassified
	case intentStatusAbstain:
		// The model could not produce a usable verdict.
		status = intentStatusAbstain
	default:
		// Pre-0.4.0 daemon (no classification field, or JSON null): fall back to
		// the legacy heuristic (empty attackClass == abstain) so a mixed-version
		// deploy keeps working.
		if attackClass == "" {
			status = intentStatusAbstain
		} else {
			status = intentStatusClassified
		}
	}

	return &IntentCheckResult{
		IntentClass: attackClass,
		Confidence:  confidence,
		Blocked:     false,
		LatencyMs:   time.Since(start).Milliseconds(),
		Status:      status,
	}
}

// recordIntentCheck counts one Step 5 evaluation for agentID: the
// fga.intent_checks OTel counter, per agent, and aim_fga_intent_checks_total on
// /metrics, across agents. mode is "async" (Step 5 runs detached for HIGH and
// MEDIUM); riskTier is the policy risk level that triggered the check. result
// carries the status and attack class set by checkIntentSync. The agreement
// label says whether a classified verdict agrees with the allow steps 1 to 4
// reached: agree for a confident benign, disagree for an attack class, none
// for an abstain or fail_open. Safe to call with a nil result (counted as
// fail_open) or a nil instrument (the OTel count is skipped).
//
// After the counters it keeps the same outcome as one row of
// intent_check_results, beside the attestation id the worker put in ctx.
func (e *FGAEngine) recordIntentCheck(ctx context.Context, agentID uuid.UUID, riskTier, mode string, result *IntentCheckResult) {
	status := intentStatusFailOpen
	blocked := false
	attackClass := ""
	if result != nil {
		if result.Status != "" {
			status = result.Status
		}
		blocked = result.Blocked
		attackClass = result.IntentClass
	}
	metrics.RecordFGAIntentCheck(riskTier, status, attackClass)
	agreement := metrics.FGAIntentAgreement(status, attackClass)
	if e.intentChecks != nil {
		e.intentChecks.Add(ctx, 1, metric.WithAttributes(
			attribute.String("agent.id", agentID.String()),
			attribute.String("fga.risk_tier", riskTier),
			attribute.String("fga.intent_mode", mode),
			attribute.String("fga.intent_status", status),
			attribute.String("fga.intent_agreement", agreement),
			attribute.Bool("fga.intent_blocked", blocked),
		))
	}
	e.storeIntentCheckResult(ctx, agentID, riskTier, mode, status, agreement, result)
}

// storeIntentCheckResult appends one row to intent_check_results (migration
// 153) for a Step 5 evaluation: the daemon's answer as it was when it was
// made, with the id of the decision row it was made for. The organization is
// read from the agent's own row in the same statement, never from the
// request, and an agent with no row gets none. The row holds no part of the
// request: no resource, no attribute and nothing sent to the daemon.
// model_version is left to its default, the empty text: the daemon's answer
// names no model version. A failed insert is logged and changes nothing else.
func (e *FGAEngine) storeIntentCheckResult(ctx context.Context, agentID uuid.UUID, riskTier, mode, status, agreement string, result *IntentCheckResult) {
	if e.db == nil {
		return
	}
	intentClass, confidence, latencyMs := intentClassUnknown, 0.0, int64(0)
	if result != nil {
		intentClass, confidence, latencyMs = result.IntentClass, result.Confidence, result.LatencyMs
	}
	attestationID, _ := ctx.Value(intentAttestationKey{}).(uuid.NullUUID)

	writeCtx, cancel := context.WithTimeout(ctx, intentCheckResultWriteTimeout)
	defer cancel()
	res, err := e.db.ExecContext(writeCtx,
		`INSERT INTO intent_check_results
			(attestation_id, agent_id, organization_id, risk_tier, mode, status,
			 intent_class, confidence, agreement, latency_ms)
		 SELECT $1::uuid, a.id, a.organization_id, $3::text, $4::text, $5::text,
			$6::text, $7::double precision, $8::text, $9::bigint
		 FROM agents a WHERE a.id = $2::uuid`,
		attestationID, agentID, riskTier, mode, status,
		intentClass, confidence, agreement, latencyMs,
	)
	if err != nil {
		e.logger.Error("failed to record intent check result", "agentId", agentID, "error", err)
		return
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		e.logger.Warn("intent check result not recorded: the agent has no row", "agentId", agentID)
	}
}

// IntentCheckRecord is one row of intent_check_results: the outcome of one
// Step 5 evaluation, kept when it was made.
type IntentCheckRecord struct {
	ID             uuid.UUID
	AttestationID  uuid.NullUUID // not valid when the decision row was not written
	AgentID        uuid.UUID
	OrganizationID uuid.UUID
	RiskTier       string
	Mode           string
	Status         string // classified, abstain or fail_open
	IntentClass    string
	Confidence     float64
	Agreement      string // agree, disagree or none
	LatencyMs      int64
	ModelVersion   string // empty: the daemon's answer names none
	CheckedAt      time.Time
}

// intentCheckResultsMaxPage is the most rows ListIntentCheckResults returns.
const intentCheckResultsMaxPage = 500

// ListIntentCheckResults returns the rows of intent_check_results that belong
// to organizationID, newest first, at most limit of them and never more than
// intentCheckResultsMaxPage. It is the only read of the table, and a row of
// another organization is never in its answer.
func (e *FGAEngine) ListIntentCheckResults(ctx context.Context, organizationID uuid.UUID, limit int) ([]IntentCheckRecord, error) {
	records := make([]IntentCheckRecord, 0)
	if e.db == nil {
		return records, nil
	}
	if limit <= 0 || limit > intentCheckResultsMaxPage {
		limit = intentCheckResultsMaxPage
	}
	rows, err := e.db.QueryContext(ctx,
		`SELECT id, attestation_id, agent_id, organization_id, risk_tier, mode, status,
			intent_class, confidence, agreement, latency_ms, model_version, checked_at
		 FROM intent_check_results
		 WHERE organization_id = $1
		 ORDER BY checked_at DESC, id
		 LIMIT $2`,
		organizationID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to list intent check results: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r IntentCheckRecord
		if err := rows.Scan(&r.ID, &r.AttestationID, &r.AgentID, &r.OrganizationID, &r.RiskTier, &r.Mode, &r.Status,
			&r.IntentClass, &r.Confidence, &r.Agreement, &r.LatencyMs, &r.ModelVersion, &r.CheckedAt); err != nil {
			return nil, fmt.Errorf("failed to read intent check result: %w", err)
		}
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list intent check results: %w", err)
	}
	return records, nil
}

// recordIntentSkipped counts one Authorize for agentID where Step 5 was
// skipped: the fga.intent_skipped OTel counter, per agent, and
// aim_fga_intent_skipped_total on /metrics, across agents. riskTier is the raw
// policy value, so an unexpected level shows up as its own OTel series.
func (e *FGAEngine) recordIntentSkipped(ctx context.Context, agentID uuid.UUID, riskTier string) {
	metrics.RecordFGAIntentSkipped(riskTier)
	if e.intentSkipped == nil {
		return
	}
	e.intentSkipped.Add(ctx, 1, metric.WithAttributes(
		attribute.String("agent.id", agentID.String()),
		attribute.String("fga.risk_tier", riskTier),
	))
}

// checkIntentAsync runs one detached Step 5 check for a HIGH or MEDIUM risk
// request and records it under riskTier. The outcome is counted and kept,
// never acted on.
func (e *FGAEngine) checkIntentAsync(ctx context.Context, req *FGARequest, riskTier string) {
	result := e.checkIntentSync(ctx, req)
	e.recordIntentCheck(ctx, req.AgentID, riskTier, "async", result)
}

// ============================================================================
// Data Access
// ============================================================================

func (e *FGAEngine) loadPolicy(ctx context.Context, agentID uuid.UUID, capability string) (*FGAPolicy, error) {
	if e.db == nil {
		return nil, nil
	}

	var p FGAPolicy
	err := e.db.QueryRowContext(ctx,
		`SELECT id, agent_id, capability,
			allowed_attributes, denied_attributes, allowed_objects, allowed_actions,
			row_predicate, context_rules, chain_rules, intent_check, risk_level
		 FROM fga_policies WHERE agent_id = $1 AND capability = $2`,
		agentID, capability,
	).Scan(
		&p.ID, &p.AgentID, &p.Capability,
		pq_array(&p.AllowedAttributes), pq_array(&p.DeniedAttributes),
		pq_array(&p.AllowedObjects), pq_array(&p.AllowedActions),
		&p.RowPredicate, &p.ContextRules, &p.ChainRules, &p.IntentCheck, &p.RiskLevel,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// fetchASCRiskSummary reads the agent's row in agent_security_contexts
// (migration 148) from the server's own database.
// IMPORTANT: This must NOT make network calls in the hot path.
// It returns nil when the engine has no database, the agent has no row or the
// read fails. checkContext then cannot evaluate the policy's context rules: it
// denies the call with status "unavailable", unless the rules say
// onUnavailable: "allow".
func (e *FGAEngine) fetchASCRiskSummary(ctx context.Context, agentID uuid.UUID) *ASCRiskSummary {
	// One read by primary key from the local table.
	// COALESCE(atx_trust_level, atc_trust_level) handles the Phase 1
	// transition window: opena2a-registry migration 231 added the
	// atx_trust_level column with NULL defaults, and Phase 2 writers
	// will populate it. Until then atx_trust_level is NULL and the
	// fallback to atc_trust_level keeps the FGA engine working.
	if e.db != nil {
		var summary ASCRiskSummary
		var trustLevel int
		err := e.db.QueryRowContext(ctx,
			`SELECT overall_risk, drift_score, active_alerts,
			        COALESCE(atx_trust_level, atc_trust_level), scan_verdict
			 FROM agent_security_contexts WHERE agent_id = $1`, agentID,
		).Scan(&summary.OverallRisk, &summary.DriftScore, &summary.ActiveAlerts,
			&trustLevel, &summary.ScanVerdict)
		if err == nil {
			summary.ATCTrustLevel = trustLevel
			summary.ATXTrustLevel = trustLevel
			return &summary
		}
	}

	// No row for the agent (or no database, or a failed read): nil. A policy
	// with context rules denies the call as unavailable unless its rules say
	// onUnavailable: "allow"; the decision span carries no scan verdict.
	return nil
}

func (e *FGAEngine) recordToolCall(ctx context.Context, req *FGARequest, result *FGAResult) {
	if e.db == nil {
		return
	}
	_, err := e.db.ExecContext(ctx,
		`INSERT INTO tool_call_history (agent_id, capability, object_path, attributes_accessed, data_class, authorized, fga_steps_triggered)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		req.AgentID, req.Capability, req.Resource,
		pq.Array(sqlarray.NonNilStrings(req.Attributes)), req.DataClass,
		result.Allowed, pq.Array(sqlarray.NonNilStrings(result.StepsTriggered)),
	)
	if err != nil {
		e.logger.Error("failed to record tool call", "agentId", req.AgentID, "error", err)
	}
}

// attestedPurpose is what the decision row keeps of the request's declared
// purpose, in the order of the columns declared_purpose, declared_purpose_ref
// and declared_purpose_source. All three are NULL unless the deployment stores
// declared purposes and the request declared one; the reference is NULL when
// the request sent none.
func (e *FGAEngine) attestedPurpose(req *FGARequest) (text, ref, source sql.NullString) {
	if !e.storeDeclaredPurpose || req.Purpose == nil {
		return
	}
	text = sql.NullString{String: req.Purpose.Text, Valid: true}
	ref = sql.NullString{String: req.Purpose.Ref, Valid: req.Purpose.Ref != ""}
	source = sql.NullString{String: req.Purpose.Source, Valid: true}
	return
}

// recordAttestation writes the access_attestations row of one decision, with
// the declared purpose when the deployment stores it, and returns the row's
// id. The id is not valid when the engine has no database or the write failed.
func (e *FGAEngine) recordAttestation(ctx context.Context, req *FGARequest, result *FGAResult) uuid.NullUUID {
	if e.db == nil {
		return uuid.NullUUID{}
	}
	purpose, purposeRef, purposeSource := e.attestedPurpose(req)
	var id uuid.UUID
	err := e.db.QueryRowContext(ctx,
		`INSERT INTO access_attestations (agent_id, capability, resource_path, attributes_accessed, fga_outcome, fga_steps_triggered,
		                                  declared_purpose, declared_purpose_ref, declared_purpose_source)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 RETURNING id`,
		req.AgentID, req.Capability, req.Resource,
		pq.Array(sqlarray.NonNilStrings(req.Attributes)), result.Outcome,
		pq.Array(sqlarray.NonNilStrings(result.StepsTriggered)),
		purpose, purposeRef, purposeSource,
	).Scan(&id)
	if err != nil {
		e.logger.Error("failed to record access attestation", "agentId", req.AgentID, "error", err)
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: id, Valid: true}
}

// ============================================================================
// Helpers
// ============================================================================

// matchPattern matches a simple wildcard pattern (supports trailing *)
func matchPattern(value, pattern string) bool {
	if pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(value, prefix)
	}
	return value == pattern
}

// pq_array is a scanner for PostgreSQL text[] columns.
type pqStringArray struct {
	arr *[]string
}

func pq_array(arr *[]string) *pqStringArray {
	return &pqStringArray{arr: arr}
}

func (s *pqStringArray) Scan(src interface{}) error {
	if src == nil {
		*s.arr = []string{}
		return nil
	}
	switch v := src.(type) {
	case []byte:
		return s.parse(string(v))
	case string:
		return s.parse(v)
	default:
		return fmt.Errorf("unsupported type for pq_array: %T", src)
	}
}

func (s *pqStringArray) parse(str string) error {
	str = strings.TrimSpace(str)
	if str == "{}" || str == "" {
		*s.arr = []string{}
		return nil
	}
	str = strings.TrimPrefix(str, "{")
	str = strings.TrimSuffix(str, "}")
	parts := strings.Split(str, ",")
	result := make([]string, len(parts))
	for i, p := range parts {
		result[i] = strings.Trim(strings.TrimSpace(p), "\"")
	}
	*s.arr = result
	return nil
}
