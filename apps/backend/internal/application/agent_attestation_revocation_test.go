package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// fakeAttestationRevoker records the agents whose attestations RevokeAgent
// asked to invalidate, and answers err.
type fakeAttestationRevoker struct {
	err     error
	agents  []uuid.UUID
	reasons []string
}

func (f *fakeAttestationRevoker) RevokeAllAttestationsByAgent(_ context.Context, agentID, _ uuid.UUID, reason string) (int, error) {
	f.agents = append(f.agents, agentID)
	f.reasons = append(f.reasons, reason)
	return 0, f.err
}

// MCPAttestationService is what the server attaches (cmd/server/main.go).
var _ AgentAttestationRevoker = (*MCPAttestationService)(nil)

func TestRevokeAgentInvalidatesTheAgentsAttestationsOnceTheRevocationIsStored(t *testing.T) {
	s, repo, agent := revocableAgentService(t)
	revoker := &fakeAttestationRevoker{}
	s.SetAttestationRevoker(revoker)

	require.NoError(t, s.RevokeAgent(context.Background(), agent.ID))

	assert.Equal(t, domain.AgentStatusRevoked, agent.Status)
	repo.AssertCalled(t, "Update", agent)
	assert.Equal(t, []uuid.UUID{agent.ID}, revoker.agents)
	assert.Equal(t, []string{"agent revoked"}, revoker.reasons)
}

// With nothing attached the agent is revoked as before.
func TestRevokeAgentWithNoAttestationRevokerRevokesAsBefore(t *testing.T) {
	s, repo, agent := revocableAgentService(t)

	require.NoError(t, s.RevokeAgent(context.Background(), agent.ID))

	assert.Equal(t, domain.AgentStatusRevoked, agent.Status)
	repo.AssertCalled(t, "Update", agent)
}

// The revocation stands when the attestations could not be invalidated: the
// agent is revoked and RevokeAgent returns nil.
func TestRevokeAgentStandsWhenTheAttestationsAreNotInvalidated(t *testing.T) {
	s, repo, agent := revocableAgentService(t)
	revoker := &fakeAttestationRevoker{err: errors.New("database unavailable")}
	s.SetAttestationRevoker(revoker)

	require.NoError(t, s.RevokeAgent(context.Background(), agent.ID))

	assert.Equal(t, domain.AgentStatusRevoked, agent.Status)
	repo.AssertCalled(t, "Update", agent)
	assert.Equal(t, []uuid.UUID{agent.ID}, revoker.agents)
}

// Nothing is invalidated for a revocation that was refused or not stored.
func TestRevokeAgentInvalidatesNothingWhenTheRevocationIsNotStored(t *testing.T) {
	t.Run("already revoked", func(t *testing.T) {
		s, repo, agent := revocableAgentService(t)
		agent.Status = domain.AgentStatusRevoked
		revoker := &fakeAttestationRevoker{}
		s.SetAttestationRevoker(revoker)

		require.Error(t, s.RevokeAgent(context.Background(), agent.ID))
		repo.AssertNotCalled(t, "Update", mock.Anything)
		assert.Empty(t, revoker.agents)
	})

	t.Run("not stored", func(t *testing.T) {
		repo := new(MockAgentRepository)
		agent := createTestAgentForService()
		repo.On("GetByID", agent.ID).Return(agent, nil)
		repo.On("Update", mock.AnythingOfType("*domain.Agent")).Return(errors.New("database unavailable"))
		s := &AgentService{agentRepo: repo}
		revoker := &fakeAttestationRevoker{}
		s.SetAttestationRevoker(revoker)

		require.Error(t, s.RevokeAgent(context.Background(), agent.ID))
		assert.Empty(t, revoker.agents)
	})
}
