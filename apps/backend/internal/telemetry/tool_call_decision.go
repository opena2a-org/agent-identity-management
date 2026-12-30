package telemetry

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/trace"
)

// The tool call decision event: one log record with an event name for each
// decision the server makes on an agent's tool call, beside the fga.authorize
// span and changing nothing in it. Its names are in
// tool_call_decision_names.go. It is off until SetToolCallDecisionEvents turns
// it on, and off it reads and exports nothing.
//
// The route that answers the call owns the event. It calls BeginToolCall,
// passes the context on to whatever decides, and calls EmitDecision with the
// answer it gives. The code that decides names the rule on the way with
// NoteToolCallDenied and NoteToolCallMonitored. FGAEngine.Authorize begins a
// call of its own only when its caller has not, so a route that may still
// change the engine's answer reports the answer it gave, once.

// Rules a decision can rest on, the values of the event's rule attribute. They
// are fixed identifiers: the name an admin gave a policy is free text and is
// never exported.
const (
	RuleAgentStatus              = "agent_status"               // the agent's status does not permit a call
	RuleAgentCompromised         = "agent_compromised"          // the agent is marked as compromised
	RuleCapabilityGrant          = "capability_grant"           // whether the capability is granted to the agent
	RuleCapabilityTrustThreshold = "capability_trust_threshold" // the capability's own minimum trust score
	RuleTrustScorePolicy         = "trust_score_policy"
	RuleDataExfiltrationPolicy   = "data_exfiltration_policy"
	RuleUnusualActivityPolicy    = "unusual_activity_policy"
	RuleConfigDriftPolicy        = "config_drift_policy"
	RuleUnauthorizedAccessPolicy = "unauthorized_access_policy"
	RuleCapabilityCheck          = "capability_check" // step 1 refused and named no rule
	RuleDecisionFailed           = "decision_failed"  // a read the decision needs failed, so the call was refused
	// A denial by a later step of the engine carries the step's own name:
	// attribute_check, context_check or chain_check.
)

var toolCallDecisionEvents atomic.Bool

// SetToolCallDecisionEvents turns the event on or off for the process.
func SetToolCallDecisionEvents(on bool) { toolCallDecisionEvents.Store(on) }

// ToolCallDecisionEvents reports whether the event is on.
func ToolCallDecisionEvents() bool { return toolCallDecisionEvents.Load() }

// ToolCall collects, for one call, the rule that decides it. It belongs to the
// goroutine that decides. A nil ToolCall, which BeginToolCall returns while
// the event is off, does nothing.
type ToolCall struct {
	deniedBy    string
	monitoredBy string
	span        trace.SpanContext
	emitted     bool
}

type toolCallKey struct{}

// BeginToolCall starts collecting the decision on one tool call and returns the
// context to decide it under. The ToolCall is nil when the event is off, and
// when the context already carries a call: that caller emits it.
func BeginToolCall(ctx context.Context) (context.Context, *ToolCall) {
	if !toolCallDecisionEvents.Load() || toolCallFrom(ctx) != nil {
		return ctx, nil
	}
	call := &ToolCall{}
	return context.WithValue(ctx, toolCallKey{}, call), call
}

func toolCallFrom(ctx context.Context) *ToolCall {
	call, _ := ctx.Value(toolCallKey{}).(*ToolCall)
	return call
}

// NoteToolCallSpan names the span that records the decision; the event carries
// its trace and span id.
func NoteToolCallSpan(ctx context.Context, span trace.Span) {
	if call := toolCallFrom(ctx); call != nil {
		call.span = span.SpanContext()
	}
}

// NoteToolCallDenied names the rule that refuses the call.
func NoteToolCallDenied(ctx context.Context, rule string) {
	if call := toolCallFrom(ctx); call != nil {
		call.deniedBy = rule
	}
}

// NoteToolCallMonitored names a rule that objects to the call and does not stop
// it, because the organization is in monitoring mode or the policy only alerts.
// The first one named is the one the event carries, and the one a
// MonitoredCall on the context holds.
func NoteToolCallMonitored(ctx context.Context, rule string) {
	if call := toolCallFrom(ctx); call != nil && call.monitoredBy == "" {
		call.monitoredBy = rule
	}
	if watch := monitoredCallFrom(ctx); watch != nil && watch.rule == "" {
		watch.rule = rule
	}
}

// MonitoredCall holds, for one call, the first rule that objected to it and did
// not stop it. Unlike ToolCall it is collected whether the decision event is on
// or off: the route that answers the call sets the warning flag of the
// verification event from it. It belongs to the goroutine that decides.
type MonitoredCall struct {
	rule string
}

type monitoredCallKey struct{}

// WatchMonitoredCall returns the context to decide one call under and the
// MonitoredCall that every NoteToolCallMonitored under that context fills. A
// context that already carries one returns it.
func WatchMonitoredCall(ctx context.Context) (context.Context, *MonitoredCall) {
	if watch := monitoredCallFrom(ctx); watch != nil {
		return ctx, watch
	}
	watch := &MonitoredCall{}
	return context.WithValue(ctx, monitoredCallKey{}, watch), watch
}

func monitoredCallFrom(ctx context.Context) *MonitoredCall {
	watch, _ := ctx.Value(monitoredCallKey{}).(*MonitoredCall)
	return watch
}

// Rule is the first rule that objected to the call and did not stop it, or ""
// when none did. A nil MonitoredCall answers "".
func (m *MonitoredCall) Rule() string {
	if m == nil {
		return ""
	}
	return m.rule
}

// ToolCallAnswer is what the route answers the agent.
type ToolCallAnswer int

const (
	ToolCallRefused ToolCallAnswer = iota
	ToolCallAllowed
	ToolCallPending // refused for now; an admin is asked
)

// ToolCallFacts is what the event says about the call beside the decision. It
// has no field for the call's arguments, its resource, its context, a reason
// text or a person, and none may be added.
type ToolCallFacts struct {
	// AgentID is the AIP identifier of the agent the server resolved.
	AgentID string
	// Capability is the capability the call asked for.
	Capability string
	// ToolName returns the tool's name as registered, or "" when nothing is
	// registered under the name the call gave. It is called only when the
	// event is emitted. Nil is "".
	ToolName func() string
}

// EmitDecision emits the event for the answer given, once per call.
func (c *ToolCall) EmitDecision(ctx context.Context, facts ToolCallFacts, answer ToolCallAnswer) {
	if c == nil || c.emitted {
		return
	}
	c.emitted = true

	names := &ToolCallDecisionNames
	decision, rule := names.Deny.Name, c.deniedBy
	switch {
	case answer == ToolCallAllowed && c.monitoredBy != "":
		decision, rule = names.Monitored.Name, c.monitoredBy
	case answer == ToolCallAllowed:
		decision, rule = names.Allow.Name, RuleCapabilityGrant
	case answer == ToolCallPending:
		decision = names.Pending.Name
	}
	if rule == "" {
		rule = RuleCapabilityCheck
	}
	toolName := ""
	if facts.ToolName != nil {
		toolName = facts.ToolName()
	}

	var record otellog.Record
	record.SetEventName(names.Event.Name)
	record.SetTimestamp(time.Now())
	record.SetSeverity(otellog.SeverityInfo)
	for _, attr := range []struct{ name, value string }{
		{names.Decision.Name, decision},
		{names.Rule.Name, rule},
		{names.ToolName.Name, exportableName(toolName)},
		{names.Capability.Name, exportableName(facts.Capability)},
		{names.AgentID.Name, facts.AgentID},
	} {
		if attr.value != "" {
			// Cloned: a request's strings may point into a buffer the HTTP
			// server reuses, and the exporter reads the record later.
			record.AddAttributes(otellog.String(attr.name, strings.Clone(attr.value)))
		}
	}
	if c.span.IsValid() {
		ctx = trace.ContextWithSpanContext(ctx, c.span)
	}
	global.GetLoggerProvider().Logger("aim/fga").Emit(ctx, record)
}

// namePattern is the form of a capability or tool name: letters, digits and
// _ . * - in parts joined by colons.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9_*][A-Za-z0-9_.*-]*(:[A-Za-z0-9_.*-]+)*$`)

const maxNameLength = 128

// exportableName returns name when it has the form of a name, else "". The
// capability of a refused call is whatever the caller sent, so a caller can put
// an argument, a URL or an email address where the name belongs; none of those
// has this form, and the event then carries no name.
func exportableName(name string) string {
	if len(name) > maxNameLength || !namePattern.MatchString(name) {
		return ""
	}
	return name
}
