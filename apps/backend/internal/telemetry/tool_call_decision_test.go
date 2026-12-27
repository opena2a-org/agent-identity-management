package telemetry

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"
)

type keptRecords struct{ records []sdklog.Record }

func (k *keptRecords) Export(_ context.Context, records []sdklog.Record) error {
	for _, r := range records {
		k.records = append(k.records, r.Clone())
	}
	return nil
}
func (k *keptRecords) Shutdown(context.Context) error   { return nil }
func (k *keptRecords) ForceFlush(context.Context) error { return nil }

// keepRecords records what the global log provider exports, with the event on
// or off, for the length of the test.
func keepRecords(t *testing.T, on bool) *keptRecords {
	t.Helper()
	kept := &keptRecords{}
	previous := global.GetLoggerProvider()
	global.SetLoggerProvider(sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(kept))))
	SetToolCallDecisionEvents(on)
	t.Cleanup(func() {
		SetToolCallDecisionEvents(false)
		global.SetLoggerProvider(previous)
	})
	return kept
}

func recordAttributes(r sdklog.Record) map[string]string {
	attrs := map[string]string{}
	r.WalkAttributes(func(kv otellog.KeyValue) bool {
		attrs[kv.Key] = kv.Value.AsString()
		return true
	})
	return attrs
}

// Every row says where and when its name was taken, and no two attributes
// share a name.
func TestToolCallDecisionNames_EveryRowNamesItsSourceAndDay(t *testing.T) {
	table := reflect.ValueOf(ToolCallDecisionNames)
	seen := map[string]string{}
	for i := 0; i < table.NumField(); i++ {
		field := table.Type().Field(i).Name
		row := table.Field(i).Interface().(ToolCallDecisionName)
		assert.NotEmpty(t, row.Name, field)
		assert.NotEmpty(t, row.Source, field)
		_, err := time.Parse(time.DateOnly, row.Read)
		assert.NoError(t, err, field)
		assert.Empty(t, seen[row.Name], "%s and %s have one name", field, seen[row.Name])
		seen[row.Name] = field
		t.Logf("%-10s %-28s confirmed=%-5t read %s: %s", field, row.Name, row.Confirmed, row.Read, row.Source)
	}
}

// The rows marked as confirmed are the names the semantic convention module
// the server is built with defines.
func TestToolCallDecisionNames_ConfirmedRowsAreTheModules(t *testing.T) {
	names := ToolCallDecisionNames
	assert.Equal(t, string(semconv.GenAIToolNameKey), names.ToolName.Name)
	assert.Equal(t, string(semconv.GenAIAgentIDKey), names.AgentID.Name)
	assert.False(t, names.Event.Confirmed, "nobody has read the event's name at its source since the day in its row")
}

func TestEmitDecision_CarriesTheAnswerAndTheRule(t *testing.T) {
	names := ToolCallDecisionNames
	denied := func(ctx context.Context) { NoteToolCallDenied(ctx, RuleTrustScorePolicy) }
	monitored := func(ctx context.Context) {
		NoteToolCallMonitored(ctx, RuleAgentStatus)
		NoteToolCallMonitored(ctx, RuleCapabilityGrant)
	}
	nothing := func(context.Context) {}
	for _, tc := range []struct {
		name     string
		notes    func(context.Context)
		answer   ToolCallAnswer
		decision string
		rule     string
	}{
		{"allowed", nothing, ToolCallAllowed, names.Allow.Name, RuleCapabilityGrant},
		{"refused", denied, ToolCallRefused, names.Deny.Name, RuleTrustScorePolicy},
		{"refused with no rule named", nothing, ToolCallRefused, names.Deny.Name, RuleCapabilityCheck},
		{"let through, first objection named", monitored, ToolCallAllowed, names.Monitored.Name, RuleAgentStatus},
		{"objected to and then refused", func(ctx context.Context) { monitored(ctx); denied(ctx) }, ToolCallRefused, names.Deny.Name, RuleTrustScorePolicy},
		{"an admin is asked", denied, ToolCallPending, names.Pending.Name, RuleTrustScorePolicy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kept := keepRecords(t, true)
			ctx, call := BeginToolCall(context.Background())
			tc.notes(ctx)
			facts := ToolCallFacts{AgentID: "did:aip:aim_x", Capability: "db:read", ToolName: func() string { return "db:read" }}
			call.EmitDecision(ctx, facts, tc.answer)
			call.EmitDecision(ctx, facts, tc.answer)

			require.Len(t, kept.records, 1, "one event per call")
			assert.Equal(t, names.Event.Name, kept.records[0].EventName())
			assert.Equal(t, map[string]string{
				names.Decision.Name: tc.decision, names.Rule.Name: tc.rule, names.ToolName.Name: "db:read",
				names.Capability.Name: "db:read", names.AgentID.Name: "did:aip:aim_x",
			}, recordAttributes(kept.records[0]))
		})
	}
}

func TestBeginToolCall_OffCollectsReadsAndExportsNothing(t *testing.T) {
	kept := keepRecords(t, false)
	parent := context.Background()
	ctx, call := BeginToolCall(parent)
	assert.Equal(t, parent, ctx)
	assert.Nil(t, call)
	NoteToolCallDenied(ctx, RuleAgentStatus)
	call.EmitDecision(ctx, ToolCallFacts{ToolName: func() string {
		t.Error("the registered name is read with the event off")
		return ""
	}}, ToolCallRefused)
	assert.Empty(t, kept.records)
}

func TestBeginToolCall_TheOuterCallerOwnsTheEvent(t *testing.T) {
	kept := keepRecords(t, true)
	ctx, outer := BeginToolCall(context.Background())
	innerCtx, inner := BeginToolCall(ctx)
	require.NotNil(t, outer)
	assert.Nil(t, inner)
	NoteToolCallDenied(innerCtx, RuleAgentStatus)
	inner.EmitDecision(innerCtx, ToolCallFacts{}, ToolCallAllowed)
	assert.Empty(t, kept.records)
	outer.EmitDecision(ctx, ToolCallFacts{}, ToolCallRefused)
	require.Len(t, kept.records, 1)
	assert.Equal(t, RuleAgentStatus, recordAttributes(kept.records[0])[ToolCallDecisionNames.Rule.Name])
}

func TestEmitDecision_CarriesTheIdsOfTheDecisionsSpan(t *testing.T) {
	kept := keepRecords(t, true)
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled})
	ctx, call := BeginToolCall(context.Background())
	NoteToolCallSpan(ctx, trace.SpanFromContext(trace.ContextWithSpanContext(ctx, sc)))
	call.EmitDecision(ctx, ToolCallFacts{}, ToolCallAllowed)
	require.Len(t, kept.records, 1)
	assert.Equal(t, sc.TraceID(), kept.records[0].TraceID())
	assert.Equal(t, sc.SpanID(), kept.records[0].SpanID())
}

// The capability of a refused call is what the caller sent. Text that does not
// have the form of a name reaches the event under no attribute.
func TestExportableName(t *testing.T) {
	for _, name := range []string{"db:read", "mcp_tool:web_search", "mcp:tool_use:read-file", "file:*", "http.get", "search"} {
		assert.Equal(t, name, exportableName(name))
	}
	for _, text := range []string{
		"", "mail:ada@example.com", "db:SELECT * FROM users", "file:/etc/passwd", "https://example.com/?token=x",
		"api:call?key=x", "db:read\nx", "name:Ada Lovelace", ":read", "db:", strings.Repeat("a", maxNameLength+1),
	} {
		assert.Empty(t, exportableName(text), "%q", text)
	}
}
