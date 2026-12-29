package telemetry

// The names of the tool call decision event.
//
// This file is the one place they are written: the emitter reads them from
// ToolCallDecisionNames, the tests and the collector demo do too, and the
// documentation points here instead of repeating them. The one exception is
// docs/DEPLOYMENT.md, which lists them for operators: a test of the TypeScript
// SDK, tests/docs-decision-event-attributes.test.ts, reads this file and fails
// when the two differ. A rename upstream is an edit of this table and of that
// section, and of nothing else.
//
// The event follows a proposal that may change. Each row says where its name
// was taken from and on which day. Confirmed is false for a name nobody has
// read at its source since that day, or that the server chose itself because
// no upstream name for it was read: check those rows at the source before
// relying on them.

// ToolCallDecisionName is one row of the table.
type ToolCallDecisionName struct {
	// Name is the event name, attribute name or value as it is emitted.
	Name string
	// Source is where Name was taken from.
	Source string
	// Read is the day Name was read there, or chosen, as YYYY-MM-DD.
	Read string
	// Confirmed reports whether Source was read directly on that day.
	Confirmed bool
}

const (
	sourceEventProposal = "a pull request of the OpenTelemetry GenAI semantic conventions, number 535 on the day it was read; whether it merged, was renamed or was withdrawn since is not known"
	sourceSemconvModule = "go.opentelemetry.io/otel v1.44.0, semconv/v1.41.0"
	sourceServerExport  = "the attribute this server already sets on its fga.authorize span (GenAIAgentCapability); upstream it is a proposal, open-telemetry/semantic-conventions-genai#291"
	sourceServerOwn     = "this server's own; no upstream name for it was read"
)

// ToolCallDecisionNames is the table.
var ToolCallDecisionNames = struct {
	// Event is the event's name.
	Event ToolCallDecisionName

	// Attributes.
	Decision   ToolCallDecisionName // one of the values below
	Rule       ToolCallDecisionName // the rule that decided, one of the Rule constants
	ToolName   ToolCallDecisionName // the tool's name as registered
	Capability ToolCallDecisionName // the capability the call asked for
	AgentID    ToolCallDecisionName // the agent's AIP identifier

	// Values of Decision.
	Allow     ToolCallDecisionName // every rule let the call through
	Deny      ToolCallDecisionName // a rule refused the call
	Monitored ToolCallDecisionName // a rule objected and the call was let through
	Pending   ToolCallDecisionName // a rule refused the call and an admin is asked
}{
	Event: ToolCallDecisionName{"gen_ai.tool.call.decision", sourceEventProposal, "2026-11-25", false},

	Decision:   ToolCallDecisionName{"aim.tool_call.decision", sourceServerOwn, "2026-12-27", false},
	Rule:       ToolCallDecisionName{"aim.tool_call.rule", sourceServerOwn, "2026-12-27", false},
	ToolName:   ToolCallDecisionName{"gen_ai.tool.name", sourceSemconvModule, "2026-12-27", true},
	Capability: ToolCallDecisionName{"gen_ai.agent.capability", sourceServerExport, "2026-12-27", false},
	AgentID:    ToolCallDecisionName{"gen_ai.agent.id", sourceSemconvModule, "2026-12-27", true},

	Allow:     ToolCallDecisionName{"allow", sourceServerOwn, "2026-12-27", false},
	Deny:      ToolCallDecisionName{"deny", sourceServerOwn, "2026-12-27", false},
	Monitored: ToolCallDecisionName{"monitored", sourceServerOwn, "2026-12-27", false},
	Pending:   ToolCallDecisionName{"pending", sourceServerOwn, "2026-12-27", false},
}
