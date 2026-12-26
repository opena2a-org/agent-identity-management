package main

import (
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/agentauth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
)

// TestA2AGuideAgentStatusOnTheA2ARoutes pins what docs/guides/A2A.md says
// about an agent whose status is suspended or revoked to the code that
// refuses it: the answer the routes give, the violation the security check
// lists, and the status check in each A2A service function the guide names.
func TestA2AGuideAgentStatusOnTheA2ARoutes(t *testing.T) {
	guide := aim03ReadRepoFile(t, "docs/guides/A2A.md")
	section := guideSubsection(t, guide, "### Agent Status on the A2A Routes")

	srcContains(t, section, `"error": "`+domain.AgentStatusDeniedMessage(domain.AgentStatusSuspended)+`"`,
		"the guide shows the answer in the words the server uses")
	srcContains(t, section, `"reasonCode": "`+agentauth.StatusDeniedReason+`"`, "the guide shows the answer's reasonCode")
	srcContains(t, section, "`"+handlers.A2AOtherAgentStatusDeniedMessage+"`",
		"the guide states the answer for an agent of another organization")
	srcContains(t, section, "`"+string(domain.A2AViolationRevokedAgent)+"`", "the guide names the security check's violation")
	for _, route := range []string{
		"POST /api/v1/a2a/agents/{id}/sign", "POST /api/v1/a2a/sign", "POST /api/v1/a2a/attestations",
		"POST /api/v1/a2a/agents/{id}/card/refresh", "POST /api/v1/a2a/cards/{id}/attestation",
		"POST /api/v1/a2a/agents/{id}/card", "POST /api/v1/a2a/cards", "PUT /api/v1/a2a/cards/{id}",
		"POST /api/v1/a2a/security/check",
	} {
		srcContains(t, section, "`"+route+"`", "the guide names the route")
	}

	service := aim03ReadRepoFile(t, "apps/backend/internal/application/a2a_service.go")
	for _, check := range []string{
		"agentStatusRefusal(agent)",
		"agentStatusRefusal(attestingAgent)",
		"agentStatusRefusal(attestedAgent)",
		"!domain.AgentStatusPermitsAuth(requestingAgent.Status)",
		"!domain.AgentStatusPermitsAuth(targetAgent.Status)",
	} {
		srcContains(t, service, check, "the A2A service reads the agent's status")
	}
	srcContains(t, service, "if domain.AgentStatusPermitsAuth(agent.Status) {",
		"the refusal is decided by the one status rule")
}
