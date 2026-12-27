package application

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	otellog "go.opentelemetry.io/otel/log"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

func toolCallEventsOn(t *testing.T) {
	t.Helper()
	telemetry.SetToolCallDecisionEvents(true)
	t.Cleanup(func() { telemetry.SetToolCallDecisionEvents(false) })
}

// With the event on, the engine's spans and log lines are still the recorded
// ones: the event is beside them and changes none of them.
func TestFGADecisionRecording_IsUnchangedWithTheEventOn(t *testing.T) {
	toolCallEventsOn(t)
	require.Equal(t, readFGADecisionRecording(t), recordDecisions(t, true))
}

func TestToolCallDecision_TheEngineEmitsOneEventPerDecision(t *testing.T) {
	toolCallEventsOn(t)
	names := telemetry.ToolCallDecisionNames
	want := map[string]string{
		"allow":                                  names.Allow.Name,
		"allow with the intent check dispatched": names.Allow.Name,
		"deny at step 1":                         names.Deny.Name,
		"deny by the stored policy":              names.Deny.Name,
		// Step 1 here is a stub that names no rule; the routes' tests cover it.
		"let through in monitoring mode": names.Allow.Name,
	}
	for _, d := range recordedDecisions() {
		t.Run(d.name, func(t *testing.T) {
			_, logs := recordSignals(t)
			decideRecorded(t, d)
			events := logs.events()
			if want[d.name] == "" {
				assert.Empty(t, events, "a decision that failed is none")
				return
			}
			require.Len(t, events, 1)
			attrs := map[string]string{}
			events[0].WalkAttributes(func(kv otellog.KeyValue) bool {
				attrs[kv.Key] = kv.Value.String()
				return true
			})
			assert.Equal(t, names.Event.Name, events[0].EventName())
			assert.Equal(t, want[d.name], attrs[names.Decision.Name])
			assert.Equal(t, domain.BuildAgentDID(recordedAgentID), attrs[names.AgentID.Name])
		})
	}
}

// VerifyCapability names the rule its answer rests on.
func TestToolCallDecision_VerifyCapabilityNamesTheRule(t *testing.T) {
	names := telemetry.ToolCallDecisionNames
	strict, monitoring := domain.EnforcementModeStrict, domain.EnforcementModeMonitoring
	minimum := map[string]*domain.CapabilityDefinition{"file:delete": definitionWithMinimum("file:delete", domain.RiskLevelHigh)}
	for _, tc := range []struct {
		name       string
		mode       domain.EnforcementMode
		score      float64
		grants     []string
		definition map[string]*domain.CapabilityDefinition
		change     func(*domain.Agent)
		decision   string
		rule       string
		tool       string
	}{
		{name: "granted", mode: strict, score: 0.9, grants: []string{"file:delete"}, decision: names.Allow.Name, rule: telemetry.RuleCapabilityGrant, tool: "file:delete"},
		{name: "granted by a wildcard, which registers no tool", mode: strict, score: 0.9, grants: []string{"file:*"}, decision: names.Allow.Name, rule: telemetry.RuleCapabilityGrant},
		{name: "granted in monitoring mode", mode: monitoring, score: 0.9, grants: []string{"file:delete"}, decision: names.Allow.Name, rule: telemetry.RuleCapabilityGrant, tool: "file:delete"},
		{name: "below the capability's minimum", mode: strict, score: 0.4, grants: []string{"file:*"}, definition: minimum, decision: names.Deny.Name, rule: telemetry.RuleCapabilityTrustThreshold, tool: "file:delete"},
		{name: "below it in monitoring mode", mode: monitoring, score: 0.4, grants: []string{"file:*"}, definition: minimum, decision: names.Monitored.Name, rule: telemetry.RuleCapabilityTrustThreshold, tool: "file:delete"},
		{name: "compromised", mode: monitoring, score: 0.9, grants: []string{"file:delete"}, change: func(a *domain.Agent) { a.IsCompromised = true }, decision: names.Deny.Name, rule: telemetry.RuleAgentCompromised, tool: "file:delete"},
		{name: "suspended", mode: monitoring, score: 0.9, grants: []string{"file:delete"}, change: func(a *domain.Agent) { a.Status = domain.AgentStatusSuspended }, decision: names.Deny.Name, rule: telemetry.RuleAgentStatus, tool: "file:delete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toolCallEventsOn(t)
			_, logs := recordSignals(t)
			service, agent, _ := newCapabilityThresholdService(t, tc.mode, tc.score, tc.grants, tc.definition)
			if tc.change != nil {
				tc.change(agent)
			}
			ctx, call := telemetry.BeginToolCall(context.Background())
			allowed, _, _, err := service.VerifyCapability(ctx, agent.ID, "file:delete", "/tmp/report.csv", nil, "")
			require.NoError(t, err)
			answer := telemetry.ToolCallRefused
			if allowed {
				answer = telemetry.ToolCallAllowed
			}
			call.EmitDecision(ctx, telemetry.ToolCallFacts{ToolName: func() string {
				return service.RegisteredToolName(ctx, agent.ID, "file:delete")
			}}, answer)

			events := logs.events()
			require.Len(t, events, 1)
			attrs := map[string]string{}
			events[0].WalkAttributes(func(kv otellog.KeyValue) bool {
				attrs[kv.Key] = kv.Value.String()
				return true
			})
			assert.Equal(t, tc.decision, attrs[names.Decision.Name])
			assert.Equal(t, tc.rule, attrs[names.Rule.Name])
			assert.Equal(t, tc.tool, attrs[names.ToolName.Name])
		})
	}
}

// A policy that only alerts let the call through; one that still blocks after
// the monitoring mode override refused it; one that was silent decided nothing.
func TestNoteSecurityPolicy(t *testing.T) {
	names := telemetry.ToolCallDecisionNames
	for _, tc := range []struct {
		name             string
		blocked, alerted bool
		answer           telemetry.ToolCallAnswer
		decision, rule   string
	}{
		{"blocks", true, true, telemetry.ToolCallRefused, names.Deny.Name, telemetry.RuleTrustScorePolicy},
		{"alerts", false, true, telemetry.ToolCallAllowed, names.Monitored.Name, telemetry.RuleTrustScorePolicy},
		{"is silent", false, false, telemetry.ToolCallAllowed, names.Allow.Name, telemetry.RuleCapabilityGrant},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toolCallEventsOn(t)
			_, logs := recordSignals(t)
			ctx, call := telemetry.BeginToolCall(context.Background())
			noteSecurityPolicy(ctx, telemetry.RuleTrustScorePolicy, tc.blocked, tc.alerted)
			call.EmitDecision(ctx, telemetry.ToolCallFacts{}, tc.answer)
			require.Len(t, logs.events(), 1)
			var got []string
			logs.events()[0].WalkAttributes(func(kv otellog.KeyValue) bool {
				got = append(got, kv.Value.String())
				return true
			})
			assert.Equal(t, []string{tc.decision, tc.rule}, got)
		})
	}
}
