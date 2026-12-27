package handlers

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// verifyCapabilityWithCause posts body to the verify-capability route as the
// member userID, with agentCredential (when not nil) as the agent the
// request's credential verified, and returns the status and the cause the
// decision was made with. decided is false when the service was not reached.
func verifyCapabilityWithCause(t *testing.T, userID uuid.UUID, agentCredential *uuid.UUID, agentID uuid.UUID, body string) (status int, cause domain.ViolationCause, decided bool) {
	t.Helper()
	orgID := uuid.New()

	handler := NewAgentHandlerWithInterfaces(
		&MockAgentServiceImpl{
			GetAgentFunc: func(ctx context.Context, id uuid.UUID) (*domain.Agent, error) {
				return &domain.Agent{ID: agentID, OrganizationID: orgID, Name: "test-agent", DisplayName: "Test Agent", Status: domain.AgentStatusVerified}, nil
			},
			VerifyCapabilityFunc: func(ctx context.Context, id uuid.UUID, capability string, resource string, metadata map[string]interface{}, sourceIP string) (bool, string, uuid.UUID, error) {
				decided = true
				cause = application.ViolationCauseFor(ctx, id)
				return true, "allowed", uuid.New(), nil
			},
		},
		&MockMCPServiceImpl{},
		&MockAuditServiceImpl{},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		&MockOrganizationRepository{},
		&MockMCPAttestationServiceImpl{},
	)

	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		c.Locals("user_id", userID)
		if agentCredential != nil {
			c.Locals("agent_id", *agentCredential)
			c.Locals("auth_method", "api_key")
		}
		return c.Next()
	})
	app.Post("/agents/:id/verify-capability", handler.VerifyCapability)

	req := httptest.NewRequest("POST", "/agents/"+agentID.String()+"/verify-capability", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, cause, decided
}

// The cause a verify-capability request states reaches the decision, so the
// violation the decision records carries it; a request without one states
// none.
func TestAgentHandler_VerifyCapability_PassesTheStatedCause(t *testing.T) {
	userID, agentID := uuid.New(), uuid.New()

	status, cause, decided := verifyCapabilityWithCause(t, userID, nil, agentID,
		`{"capability":"file:write","resource":"/data/report.csv","cause":{"kind":"tool_result","ref":"tool call 3: search_documents"}}`)
	require.Equal(t, fiber.StatusOK, status)
	require.True(t, decided)
	assert.Equal(t, domain.ViolationCause{
		Kind: domain.ViolationCauseToolResult, Ref: "tool call 3: search_documents", Standing: domain.ViolationCauseUnproven,
	}, cause)

	status, cause, decided = verifyCapabilityWithCause(t, userID, nil, agentID, `{"capability":"file:write","resource":"/data/report.csv"}`)
	require.Equal(t, fiber.StatusOK, status)
	require.True(t, decided)
	assert.False(t, cause.Stated())
}

// A cause naming a person is verified only when that person's session made
// the request; one naming an agent only when that agent's credential did,
// and never for the agent the decision is about.
func TestAgentHandler_VerifyCapability_VerifiesOnlyTheRequestsOwnIdentity(t *testing.T) {
	userID, agentID, otherAgent := uuid.New(), uuid.New(), uuid.New()
	person := func(id uuid.UUID) string {
		return `{"capability":"file:write","cause":{"kind":"human_session","ref":"` + id.String() + `"}}`
	}
	agent := func(id uuid.UUID) string {
		return `{"capability":"file:write","cause":{"kind":"other_agent","ref":"` + id.String() + `"}}`
	}

	_, cause, _ := verifyCapabilityWithCause(t, userID, nil, agentID, person(userID))
	assert.Equal(t, domain.ViolationCauseVerified, cause.Standing, "the session's own person")

	_, cause, _ = verifyCapabilityWithCause(t, userID, nil, agentID, person(uuid.New()))
	assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing, "a person the request only names")

	// An API key names its owner without that person's session.
	_, cause, _ = verifyCapabilityWithCause(t, userID, &agentID, agentID, person(userID))
	assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing, "the owner of an agent credential")

	_, cause, _ = verifyCapabilityWithCause(t, userID, nil, agentID, agent(otherAgent))
	assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing, "an agent the request only names")

	_, cause, _ = verifyCapabilityWithCause(t, userID, &otherAgent, agentID, agent(otherAgent))
	assert.Equal(t, domain.ViolationCauseVerified, cause.Standing, "the agent whose credential made the request")

	_, cause, _ = verifyCapabilityWithCause(t, userID, &agentID, agentID, agent(agentID))
	assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing, "the agent the decision is about is not another agent")
}

// A cause that is the address of a machine or a network, or of an unknown
// kind, is answered 400 and no decision is made.
func TestAgentHandler_VerifyCapability_RefusesACauseThatIsAnAddress(t *testing.T) {
	userID, agentID := uuid.New(), uuid.New()
	for _, body := range []string{
		`{"capability":"file:write","cause":{"kind":"tool_server","ref":"10.0.0.7"}}`,
		`{"capability":"file:write","cause":{"kind":"tool_server","ref":"db.internal:5432"}}`,
		`{"capability":"file:write","cause":{"kind":"other_agent","ref":"2001:db8::1"}}`,
		`{"capability":"file:write","cause":{"kind":"network","ref":"somewhere"}}`,
		`{"capability":"file:write","cause":{"kind":"","ref":"somewhere"}}`,
	} {
		status, _, decided := verifyCapabilityWithCause(t, userID, nil, agentID, body)
		assert.Equalf(t, fiber.StatusBadRequest, status, "%s", body)
		assert.Falsef(t, decided, "%s", body)
	}
}
