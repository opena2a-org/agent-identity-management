package application

import (
	"context"
	"log"

	"github.com/google/uuid"
)

// agentRevokedAttestationReason is the reason given when RevokeAgent
// invalidates the attestations the revoked agent made.
const agentRevokedAttestationReason = "agent revoked"

// AgentAttestationRevoker invalidates every still-valid tool server attestation
// an agent made and recalculates the confidence of the servers they were about.
// MCPAttestationService implements it with RevokeAllAttestationsByAgent, the
// function behind the manager's route POST /api/v1/agents/:id/attestations/revoke-all.
type AgentAttestationRevoker interface {
	RevokeAllAttestationsByAgent(ctx context.Context, agentID uuid.UUID, revokerID uuid.UUID, reason string) (int, error)
}

// SetAttestationRevoker wires what RevokeAgent uses to invalidate the
// attestations of the agent it revoked. When unset, RevokeAgent revokes the
// agent and leaves its attestations as they are; they still stop counting
// toward consensus, because the counts leave out a revoked agent.
func (s *AgentService) SetAttestationRevoker(revoker AgentAttestationRevoker) {
	s.attestationRevoker = revoker
}

// invalidateAttestationsOfRevokedAgent marks the attestations a revoked agent
// made as not valid. An attestation is the agent's word about a tool server,
// and a revoked agent's word is no longer taken; a revocation is not undone, so
// the rows are invalidated rather than left out while the status lasts, as a
// suspended agent's are. It runs once the revocation is stored. A failure is
// logged with the agent's ID and its cause, and nothing of an attestation, and
// changes nothing about the revocation, which stands, as it does when the
// Registry request fails. An agent with no
// attestation is a no-op.
func (s *AgentService) invalidateAttestationsOfRevokedAgent(ctx context.Context, agentID uuid.UUID) {
	if s.attestationRevoker == nil {
		return
	}
	// The revocation has no user of its own here: the caller's route records
	// who revoked the agent.
	if _, err := s.attestationRevoker.RevokeAllAttestationsByAgent(ctx, agentID, uuid.Nil, agentRevokedAttestationReason); err != nil {
		log.Printf("agent %s: the attestations of the revoked agent were not invalidated: %v", agentID, err)
	}
}
