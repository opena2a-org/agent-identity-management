package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
//
// It is read the same way wherever a request states a cause: the body of
// verify-capability, the older body of the verification routes and the
// payload of a signed statement. The value must be an object whose only
// members are kind and ref, both text.
type StatedCauseBody struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// UnmarshalJSON reads a cause and refuses a value that is not an object, a
// member other than kind and ref, a repeated member, and a kind or a ref that
// is not text. A member a cause does not have is refused, not dropped: a
// caller that sends "standing" is told the service decides it.
func (b *StatedCauseBody) UnmarshalJSON(raw []byte) error {
	members, err := readJSONObjectMembers(raw)
	if err != nil {
		return errors.New("cause must be an object with the members kind and ref")
	}
	if members.dup != "" {
		return errors.New("cause repeats a member name")
	}
	read := StatedCauseBody{}
	for _, name := range members.names {
		text, ok := jsonStringValue(members.values[name])
		switch {
		case name == "kind" && ok:
			read.Kind = text
		case name == "ref" && ok:
			read.Ref = text
		case name == "kind" || name == "ref":
			return fmt.Errorf("cause.%s must be text", name)
		default:
			return errors.New("cause has only the members kind and ref")
		}
	}
	*b = read
	return nil
}

// statedCauseRefusedLine is the 400 answer to a cause the service does not
// accept.
const statedCauseRefusedLine = "cause.kind must be one of agent_plan, read_content, tool_result, tool_server, other_agent, human_session, and cause.ref must be text of at most 512 bytes with no control character that is not, and does not hold, the address of a machine or a network"

// checkStatedCause reports whether the service accepts the cause a request
// stated, with an error wrapping domain.ErrViolationCauseRefused when it does
// not. It reads nothing but the cause, so a route calls it with the rest of
// the request's shape, before any agent is read. No cause, and a cause whose
// kind and ref are both blank, states nothing and is accepted.
func checkStatedCause(cause *StatedCauseBody) error {
	if cause == nil || (strings.TrimSpace(cause.Kind) == "" && strings.TrimSpace(cause.Ref) == "") {
		return nil
	}
	_, err := domain.NewViolationCause(cause.Kind, cause.Ref, nil)
	return err
}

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
