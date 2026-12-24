package handlers

import (
	"context"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// identityChallengeAgents is the agent-service surface the handler needs.
type identityChallengeAgents interface {
	GetAgent(ctx context.Context, id uuid.UUID) (*domain.Agent, error)
}

// AgentIdentityChallengeHandler serves the challenge-response exchange of AIP
// section 5.1: POST /api/v1/agents/:id/challenge and
// POST /api/v1/agents/:id/challenge/verify.
type AgentIdentityChallengeHandler struct {
	agents     identityChallengeAgents
	challenges *application.AgentIdentityChallengeService
}

// NewAgentIdentityChallengeHandler creates the handler. The issuer its
// challenges name is the providerDid of the discovery document.
func NewAgentIdentityChallengeHandler(agents identityChallengeAgents, store domain.AgentIdentityChallengeRepository) *AgentIdentityChallengeHandler {
	return &AgentIdentityChallengeHandler{
		agents:     agents,
		challenges: application.NewAgentIdentityChallengeService(store, providerDIDFromEnv()),
	}
}

// Issue answers the challenge body of AIP section 5.1.1, valid for five
// minutes, for a relying party to hand to the agent.
func (h *AgentIdentityChallengeHandler) Issue(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid agent ID"})
	}
	loader := func(id uuid.UUID) (*domain.Agent, error) {
		return h.agents.GetAgent(c.Context(), id)
	}
	agent := LoadOwned(c, loader, agentID, orgID, agentOrgID)
	if agent == nil {
		return nil
	}
	body, err := h.challenges.Issue(c.Context(), agent)
	switch {
	case errors.Is(err, application.ErrAIPAgentHoldsNoTrustedKey):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error": "The agent has no Ed25519 public key, or is suspended or revoked, so no response from it could be accepted",
		})
	case errors.Is(err, application.ErrAIPIssuerNotConfigured):
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"error": "This server has no provider DID to issue challenges under: FRONTEND_URL names no host",
		})
	case err != nil:
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(fiber.StatusCreated).JSON(body)
}

// Verify checks a transcript by AIP section 5.1.4. A transcript that is refused
// is never answered with a 2xx status, so a caller that reads only the status
// does not take a refusal for an acceptance: 400 for PARSE_ERROR and 422 for
// every other category.
func (h *AgentIdentityChallengeHandler) Verify(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid agent ID"})
	}
	loader := func(id uuid.UUID) (*domain.Agent, error) {
		return h.agents.GetAgent(c.Context(), id)
	}
	agent := LoadOwned(c, loader, agentID, orgID, agentOrgID)
	if agent == nil {
		return nil
	}
	verdict, err := h.challenges.Verify(c.Context(), agent, c.Body())
	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	if !verdict.Accepted() {
		status := fiber.StatusUnprocessableEntity
		if verdict.RejectCategory == application.AIPRejectParseError {
			status = fiber.StatusBadRequest
		}
		return c.Status(status).JSON(fiber.Map{
			"verifyResult":   "REJECT",
			"rejectCategory": verdict.RejectCategory,
			"reason":         verdict.Reason,
		})
	}
	return c.JSON(fiber.Map{
		"verifyResult": "ACCEPT",
		"agentId":      agent.ID,
		"agentDid":     domain.BuildAgentDID(agent.ID),
		"agentStatus":  agent.Status,
	})
}
