package handlers

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// StatedCauseBody is the optional `cause` member of a capability verification
// request: where the attempt came from, as the caller states it. kind is one
// of agent_plan, read_content, tool_result, tool_server, other_agent and
// human_session; ref is a reference to that source. The address of a machine
// or a network is not accepted as ref.
type StatedCauseBody struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// statedCauseRefusedLine is the 400 answer to a cause the service does not
// accept.
const statedCauseRefusedLine = "cause.kind must be one of agent_plan, read_content, tool_result, tool_server, other_agent, human_session, and cause.ref must not be the address of a machine or a network"

// credentialVerifiedIdentities are the identities this request's credential
// verified, read from what the authentication middleware set and from nothing
// the body says. An agent credential (a signature, a token, an API key bound
// to the agent) verifies the agent. A person's session verifies the person
// only when no agent credential and no SDK token carried the request: an API
// key and an SDK token name their owner without that person's session.
func credentialVerifiedIdentities(c fiber.Ctx) []domain.VerifiedIdentity {
	verified := make([]domain.VerifiedIdentity, 0, 2)
	agentVerified := false
	switch agentID := c.Locals("agent_id").(type) {
	case uuid.UUID:
		if agentID != uuid.Nil {
			agentVerified = true
			verified = append(verified, domain.VerifiedIdentity{Kind: domain.ViolationCauseOtherAgent, ID: agentID.String()})
		}
	case string:
		if parsed, err := uuid.Parse(agentID); err == nil {
			agentVerified = true
			verified = append(verified, domain.VerifiedIdentity{Kind: domain.ViolationCauseOtherAgent, ID: parsed.String()})
		}
	}
	if userID, ok := GetUserID(c); ok && userID != uuid.Nil && !agentVerified &&
		c.Locals("sdk_token_id") == nil && c.Locals("api_key_id") == nil {
		verified = append(verified, domain.VerifiedIdentity{Kind: domain.ViolationCauseHumanSession, ID: userID.String()})
	}
	return verified
}

// contextWithStatedCause returns ctx carrying the cause the request stated,
// for the violation the decision may record. A request without a cause
// returns ctx as it is. A cause the service does not accept returns an error
// wrapping domain.ErrViolationCauseRefused, which the caller answers 400.
func contextWithStatedCause(c fiber.Ctx, ctx context.Context, cause *StatedCauseBody) (context.Context, error) {
	if cause == nil {
		return ctx, nil
	}
	return application.WithStatedViolationCause(ctx, cause.Kind, cause.Ref, credentialVerifiedIdentities(c)...)
}
