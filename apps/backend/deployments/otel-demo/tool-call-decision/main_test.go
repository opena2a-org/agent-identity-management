package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// The demo's three decisions arrive over OTLP as three events, each with the
// names of the table.
func TestTheDemoShowsTheEventArriving(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	require.NoError(t, run(ctx, "", &out))

	names := telemetry.ToolCallDecisionNames
	got := out.String()
	assert.Equal(t, 3, strings.Count(got, names.Event.Name+"  trace_id="), got)
	for _, decision := range []string{names.Allow.Name, names.Deny.Name, names.Monitored.Name} {
		assert.Equal(t, 1, strings.Count(got, names.Decision.Name+" = "+decision+"\n"), got)
	}
	for _, attribute := range []string{names.Rule.Name, names.ToolName.Name, names.Capability.Name, names.AgentID.Name} {
		assert.Equal(t, 3, strings.Count(got, "    "+attribute+" = "), got)
	}
	assert.NotContains(t, got, "customers", "the resource of a call is not exported")
	assert.False(t, telemetry.ToolCallDecisionEvents(), "the demo leaves the event off")
}
