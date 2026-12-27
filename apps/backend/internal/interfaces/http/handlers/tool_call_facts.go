package handlers

import (
	"context"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// registeredToolNamer is AgentService's lookup of the name a tool is
// registered under. The handler interfaces do not require it, so agents may be
// an implementation without it: the event then carries no tool name.
type registeredToolNamer interface {
	RegisteredToolName(ctx context.Context, agentID uuid.UUID, capability string) string
}

// toolCallFacts is what the tool call decision event says of a call for
// capability by the agent the route resolved. It takes no resource, context or
// reason, so none of them can reach the event.
func toolCallFacts(ctx context.Context, agents interface{}, agentID uuid.UUID, capability string) telemetry.ToolCallFacts {
	facts := telemetry.ToolCallFacts{AgentID: domain.BuildAgentDID(agentID), Capability: capability}
	if namer, ok := agents.(registeredToolNamer); ok {
		facts.ToolName = func() string { return namer.RegisteredToolName(ctx, agentID, capability) }
	}
	return facts
}
