package application

import (
	"context"
	"database/sql"
	"errors"
	"log"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// RegisteredToolName returns the name under which the tool a call names is
// registered: the entry equal to the requested capability among the agent's
// active grants, the capabilities the agent was registered with, or the
// capability definitions of its organization, in that order. It returns "" when
// there is none: a wildcard grant that covers the call registers no tool of
// that name, and a name only the caller gave is not a registered one. A read
// that fails is logged and is "" too. It decides nothing and writes nothing.
//
// It has a file of its own for the reason HasCapabilityNoAlert does.
func (s *AgentService) RegisteredToolName(ctx context.Context, agentID uuid.UUID, capability string) string {
	if s == nil || s.capabilityRepo == nil || s.agentRepo == nil || capability == "" {
		return ""
	}
	grants, err := s.capabilityRepo.GetActiveCapabilitiesByAgentID(agentID)
	if err != nil {
		log.Printf("tool call decision event: the grants of agent %s could not be read for the tool's name: %v", agentID, err)
		return ""
	}
	for _, grant := range grants {
		if grant.CapabilityType == capability {
			return grant.CapabilityType
		}
	}
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		log.Printf("tool call decision event: agent %s could not be read for the tool's name: %v", agentID, err)
		return ""
	}
	if agent == nil {
		return ""
	}
	for _, registered := range agent.Capabilities {
		if registered == capability {
			return registered
		}
	}
	namespace, action, err := domain.ParseCapability(capability)
	if err != nil {
		return ""
	}
	definition, err := s.capabilityRepo.GetCapabilityDefinition(namespace, action, &agent.OrganizationID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("tool call decision event: the capability definitions of organization %s could not be read for the tool's name: %v", agent.OrganizationID, err)
		}
		return ""
	}
	if definition == nil {
		return ""
	}
	return definition.Namespace + ":" + definition.Action
}
