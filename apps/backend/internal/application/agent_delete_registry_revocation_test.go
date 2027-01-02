package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// deletableAgentService is an AgentService with no transition recorder over a
// mock repository whose Delete answers that it removed a row of status was,
// or failed with err.
func deletableAgentService(id uuid.UUID, was domain.AgentStatus, err error) (*AgentService, *MockAgentRepository) {
	repo := new(MockAgentRepository)
	repo.On("Delete", id).Return(was, err)
	return &AgentService{agentRepo: repo}, repo
}

// A delete that removed a verified, a pending or a suspended agent stores one
// request asking the Registry to revoke the credentials it issued for it, as
// RevokeAgent does, and sends none from memory.
func TestDeleteAgentStoresTheRegistryRevocationRequest(t *testing.T) {
	t.Parallel()
	for _, was := range []domain.AgentStatus{domain.AgentStatusVerified, domain.AgentStatusPending, domain.AgentStatusSuspended} {
		t.Run(string(was), func(t *testing.T) {
			id := uuid.New()
			s, repo := deletableAgentService(id, was, nil)
			memory := newFakeRegistryATCRevoker()
			s.SetRegistryATCRevoker(memory)
			store := newMemoryRegistryATCRevocationStore()
			s.SetRegistryATCRevocations(NewRegistryATCRevocations(store, newFakeRegistryATCRevoker()))

			require.NoError(t, s.DeleteAgent(context.Background(), id))

			repo.AssertNumberOfCalls(t, "Delete", 1)
			assert.True(t, store.stored(id), "DeleteAgent stored no request for the Registry")
			assertNoRegistryRevocation(t, memory)
		})
	}
}

// With no store of requests wired, the request is handed to the Registry
// client, once, with the agent's id and the reason of every list entry.
func TestDeleteAgentAsksTheRegistryToRevokeTheAgentsCredentials(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	s, _ := deletableAgentService(id, domain.AgentStatusVerified, nil)
	revoker := newFakeRegistryATCRevoker()
	s.SetRegistryATCRevoker(revoker)

	require.NoError(t, s.DeleteAgent(context.Background(), id))

	select {
	case call := <-revoker.calls:
		assert.Equal(t, id.String(), call.agentID)
		assert.Equal(t, "revoked", call.reason, "the reason code AIM's own revocation list gives")
	case <-time.After(registryRevocationWait):
		t.Fatalf("the Registry was not asked to revoke the deleted agent's credentials within %s", registryRevocationWait)
	}
	assertNoRegistryRevocation(t, revoker)
}

// DeleteAgent returns while the Registry has not answered, and the delete
// stands whatever it answers.
func TestDeleteAgentDoesNotWaitForTheRegistrysAnswer(t *testing.T) {
	id := uuid.New()
	s, _ := deletableAgentService(id, domain.AgentStatusVerified, nil)
	revoker := newFakeRegistryATCRevoker(errors.New("registry: revocation request failed: connection refused"))
	revoker.release = make(chan struct{})
	defer close(revoker.release)
	s.SetRegistryATCRevoker(revoker)

	done := make(chan error, 1)
	go func() { done <- s.DeleteAgent(context.Background(), id) }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(registryRevocationWait):
		t.Fatalf("DeleteAgent had not returned after %s while the Registry had not answered", registryRevocationWait)
	}
}

// No request is made for an agent that was already revoked, whose request was
// made at its revocation, for a delete that removed no row, or for a delete
// that failed.
func TestDeleteAgentMakesNoRegistryRevocationRequest(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		was     domain.AgentStatus
		err     error
		wantErr bool
	}{
		{name: "the agent was already revoked", was: domain.AgentStatusRevoked},
		{name: "no agent has the id", was: ""},
		{name: "the delete failed", was: "", err: errors.New("connection reset"), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := uuid.New()
			s, _ := deletableAgentService(id, tc.was, tc.err)
			memory := newFakeRegistryATCRevoker()
			s.SetRegistryATCRevoker(memory)
			store := newMemoryRegistryATCRevocationStore()
			s.SetRegistryATCRevocations(NewRegistryATCRevocations(store, newFakeRegistryATCRevoker()))

			err := s.DeleteAgent(context.Background(), id)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			assert.False(t, store.stored(id), "DeleteAgent stored a request for the Registry")
			assertNoRegistryRevocation(t, memory)
		})
	}
}

// The same with no store wired: nothing is handed to the Registry client.
func TestDeleteAgentOfARevokedAgentHandsTheRegistryClientNothing(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	s, _ := deletableAgentService(id, domain.AgentStatusRevoked, nil)
	revoker := newFakeRegistryATCRevoker()
	s.SetRegistryATCRevoker(revoker)

	require.NoError(t, s.DeleteAgent(context.Background(), id))
	assertNoRegistryRevocation(t, revoker)
}

// deletedEntrySweeps records the age the sweep was asked to remove entries
// older than.
type deletedEntrySweeps struct {
	olderThan []time.Duration
	removed   int64
	err       error
}

func (s *deletedEntrySweeps) SweepDeletedAgentEntries(_ context.Context, olderThan time.Duration) (int64, error) {
	s.olderThan = append(s.olderThan, olderThan)
	return s.removed, s.err
}

// The sweep removes entries older than two entry lives: the list reads an
// entry for one, so a margin of one more is kept. It returns the store's
// count and its error.
func TestSweepDeletedAgentEntriesKeepsAMarginOfOneEntryLife(t *testing.T) {
	assert.GreaterOrEqual(t, DeletedAgentEntrySweepAge, 2*IssuerRevocationEntryLife)

	store := &deletedEntrySweeps{removed: 3}
	removed, err := SweepDeletedAgentEntries(context.Background(), store)
	require.NoError(t, err)
	assert.Equal(t, int64(3), removed)
	assert.Equal(t, []time.Duration{DeletedAgentEntrySweepAge}, store.olderThan)

	failing := &deletedEntrySweeps{err: errors.New("connection reset")}
	_, err = SweepDeletedAgentEntries(context.Background(), failing)
	require.Error(t, err)
}
