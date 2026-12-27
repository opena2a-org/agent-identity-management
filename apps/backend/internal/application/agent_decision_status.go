package application

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// agentNotVerifiedReason is the denial a decision route gives for an agent that
// is not verified yet, on an organization that is not in monitoring mode.
const agentNotVerifiedReason = "Agent not verified - all actions denied"

// DecisionPermitted reports whether a decision route may answer for the agent,
// with the reason when it may not. It is the status half of step 1 on the
// authorize route, which FGAEngine runs before the grant check, and it applies
// the rule VerifyCapability applies on the verification routes:
//
//   - a verified agent may be answered for;
//   - a pending agent may be answered for only when its organization's
//     enforcement mode is exactly monitoring;
//   - an agent in any other status (suspended, revoked, an empty or
//     unrecognised value) may not, in either mode.
//
// The agent, and the mode when the status needs it, are read where
// VerifyCapability reads them, so a status change just committed is not
// missed. A read that fails is an error and never "permitted". It writes
// nothing: no violation record, no alert, no trust score change.
func (s *AgentService) DecisionPermitted(ctx context.Context, agentID uuid.UUID) (permitted bool, reason string, err error) {
	reads := s.verifyReads(ctx)
	agent, err := reads.Agent.GetByID(agentID)
	if err != nil {
		return false, "", fmt.Errorf("read the status of agent %s: %w", agentID, err)
	}
	if agent == nil {
		return false, "", fmt.Errorf("read the status of agent %s: no agent", agentID)
	}
	permitted, reason, err = s.decisionPermittedFor(reads.Organization, agent)
	noteStatusRule(ctx, agent, permitted)
	return permitted, reason, err
}

// noteStatusRule names the status rule on the tool call decision event: it
// refused the call, or it let a pending agent through in monitoring mode.
func noteStatusRule(ctx context.Context, agent *domain.Agent, permitted bool) {
	if !permitted {
		telemetry.NoteToolCallDenied(ctx, telemetry.RuleAgentStatus)
	} else if agent.Status != domain.AgentStatusVerified {
		telemetry.NoteToolCallMonitored(ctx, telemetry.RuleAgentStatus)
	}
}

// decisionPermittedFor is DecisionPermitted for an agent already read. orgRepo
// is where the enforcement mode of the agent's organization is read from, and
// it is read only for a pending agent.
func (s *AgentService) decisionPermittedFor(orgRepo domain.OrganizationRepository, agent *domain.Agent) (permitted bool, reason string, err error) {
	if agent.Status == domain.AgentStatusVerified {
		return true, "", nil
	}
	// Allow-list: a status outside the known values is refused with the
	// suspended and revoked ones.
	if !domain.AgentStatusPermitsAuth(agent.Status) {
		return false, domain.AgentStatusDeniedMessage(agent.Status), nil
	}
	// Pending. Only monitoring mode answers for it; strict mode, and a mode
	// value that is neither, do not.
	mode, err := s.verificationEnforcementMode(orgRepo, agent.OrganizationID)
	if err != nil {
		return false, "", err
	}
	if mode != domain.EnforcementModeMonitoring {
		return false, agentNotVerifiedReason, nil
	}
	return true, "", nil
}
