package telemetry

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A MonitoredCall is filled by NoteToolCallMonitored whether the tool call
// decision event is on or off, and holds the first rule named.
func TestMonitoredCall_HoldsTheFirstRuleNamedWithTheEventOff(t *testing.T) {
	was := ToolCallDecisionEvents()
	t.Cleanup(func() { SetToolCallDecisionEvents(was) })

	for _, on := range []bool{false, true} {
		SetToolCallDecisionEvents(on)

		ctx, watch := WatchMonitoredCall(context.Background())
		assert.Equal(t, "", watch.Rule(), "no rule objected yet")

		NoteToolCallDenied(ctx, RuleAgentStatus)
		assert.Equal(t, "", watch.Rule(), "a refusal is not a rule that let the call through")

		NoteToolCallMonitored(ctx, RuleCapabilityGrant)
		NoteToolCallMonitored(ctx, RuleTrustScorePolicy)
		assert.Equal(t, RuleCapabilityGrant, watch.Rule())

		again, same := WatchMonitoredCall(ctx)
		assert.Same(t, watch, same, "a context that carries one returns it")
		assert.Equal(t, ctx, again)
	}

	NoteToolCallMonitored(context.Background(), RuleCapabilityGrant)
	var none *MonitoredCall
	assert.Equal(t, "", none.Rule())
}
