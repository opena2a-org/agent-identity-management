package application

import (
	"context"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// verifiedAgentReads is where an engine fixture's step 1 reads the agent's
// status from: every agent id is a verified agent. The fixture's own agent
// repository, which the span finalizer reads, stays as the fixture sets it.
type verifiedAgentReads struct {
	capability domain.CapabilityRepository
}

func (r verifiedAgentReads) VerifyReads(context.Context) VerifyReads {
	return VerifyReads{
		Agent:        verifiedAgentRepo{},
		Capability:   r.capability,
		Organization: unreadOrganizationRepo{},
	}
}

type verifiedAgentRepo struct {
	domain.AgentRepository
}

func (verifiedAgentRepo) GetByID(id uuid.UUID) (*domain.Agent, error) {
	return &domain.Agent{ID: id, Status: domain.AgentStatusVerified}, nil
}

// unreadOrganizationRepo is never read: a verified agent's decision needs no
// enforcement mode. A read of it panics.
type unreadOrganizationRepo struct {
	domain.OrganizationRepository
}
