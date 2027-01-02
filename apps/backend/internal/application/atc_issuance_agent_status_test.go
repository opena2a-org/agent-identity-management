package application

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statusChangingAgentReader serves one agent as the agent repository does, a
// fresh copy on each read, with the status last stored by setStatus.
type statusChangingAgentReader struct {
	mu    sync.Mutex
	agent domain.Agent
	reads int
}

func (r *statusChangingAgentReader) GetByID(id uuid.UUID) (*domain.Agent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	if id != r.agent.ID {
		return nil, errors.New("agent not found")
	}
	agent := r.agent
	return &agent, nil
}

// setStatus stores the agent's status, as a suspension or any other write of
// the status column does.
func (r *statusChangingAgentReader) setStatus(status domain.AgentStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.agent.Status = status
}

// statusesNotPermittingACredential are statuses domain.AgentStatusPermitsAuth
// refuses and that are not revoked: suspended, a value outside the known ones
// (the status column takes any text), and no status at all.
var statusesNotPermittingACredential = map[string]domain.AgentStatus{
	"suspended":              domain.AgentStatusSuspended,
	"an unrecognised status": domain.AgentStatus("quarantined"),
	"an empty status":        domain.AgentStatus(""),
}

// An agent whose status does not permit authentication gets no credential: the
// Registry is not asked to issue one, the agent's grants are not read, and its
// trust score is neither computed nor stored. It is not a revoked agent, so the
// error is not ErrATCAgentRevoked and no revocation request is stored or sent.
func TestIssueForAgentRefusesAnAgentWhoseStatusDoesNotPermitAuthentication(t *testing.T) {
	t.Parallel()
	for name, status := range statusesNotPermittingACredential {
		t.Run(name, func(t *testing.T) {
			agent := verifiedAgentForIssuance()
			agent.Status = status
			reader := &statusChangingAgentReader{agent: agent}
			grants := &fakeCapabilityReader{grants: []*domain.AgentCapability{grant("file:read")}}
			scorer := &countingScorer{score: &domain.TrustScore{Score: 0.8}}
			issued := 0
			client := &fakeRegistryClient{respond: func(req registry.ATCIssuanceRequest) *registry.AgentTrustCredential {
				issued++
				return conformingATC(req)
			}}
			svc := NewATCIssuanceService(reader, grants, nil, scorer, client, testATCPublicOrigin)
			revoker := newFakeRegistryATCRevoker()
			svc.SetRegistryATCRevoker(revoker)
			store := newMemoryRegistryATCRevocationStore()
			svc.SetRegistryATCRevocations(NewRegistryATCRevocations(store, revoker))

			res, err := svc.IssueForAgent(context.Background(), agent.ID)

			require.ErrorIs(t, err, ErrATCAgentStatusNotPermitted)
			assert.NotErrorIs(t, err, ErrATCAgentRevoked)
			var denied *ATCAgentStatusError
			require.ErrorAs(t, err, &denied)
			assert.Equal(t, status, denied.Status)
			assert.Nil(t, res)
			assert.Zero(t, issued, "the Registry was asked to issue a credential")
			assert.Empty(t, client.gotReq.AgentID, "the Registry received an issuance request")
			assert.Zero(t, scorer.calls, "the trust score was computed for a credential that is not issued")
			assert.Zero(t, grants.calls, "the grants were read for a credential that is not issued")
			assert.Equal(t, 1, reader.reads, "the agent is read once and refused")
			assert.False(t, store.stored(agent.ID), "a revocation request was stored for an agent that is not revoked")
			assertNoRegistryRevocation(t, revoker)
		})
	}
}

// A verified agent and a pending agent are issued a credential: pending is the
// status of an agent as registered, and the allow-list passes it.
func TestIssueForAgentIssuesForAVerifiedAndAPendingAgent(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]domain.AgentStatus{
		"verified": domain.AgentStatusVerified,
		"pending":  domain.AgentStatusPending,
	} {
		t.Run(name, func(t *testing.T) {
			agent := verifiedAgentForIssuance()
			agent.Status = status
			scorer := &countingScorer{score: &domain.TrustScore{Score: 0.8}}
			client := &fakeRegistryClient{respond: conformingATC}
			svc := NewATCIssuanceService(&statusChangingAgentReader{agent: agent}, &fakeCapabilityReader{}, nil, scorer, client, testATCPublicOrigin)
			revoker := newFakeRegistryATCRevoker()
			svc.SetRegistryATCRevoker(revoker)

			res, err := svc.IssueForAgent(context.Background(), agent.ID)

			require.NoError(t, err)
			require.NotNil(t, res)
			assert.Equal(t, domain.BuildAgentDID(agent.ID), res.Credential.AgentDID)
			assert.Equal(t, agent.ID.String(), client.gotReq.AgentID)
			assert.Equal(t, 1, scorer.calls)
			assertNoRegistryRevocation(t, revoker)
		})
	}
}

// An agent whose status stops permitting authentication while the Registry is
// issuing its credential, without being revoked: the credential is not handed
// on, whether the Registry issued it or its answer did not arrive. A suspension
// is not a revocation, so no revocation request is stored and none is sent.
func TestIssueForAgentHandsOnNoCredentialForAnAgentSuspendedDuringIssuance(t *testing.T) {
	t.Parallel()
	answers := map[string]error{
		"the Registry issued the credential":   nil,
		"the Registry's answer did not arrive": errors.New("registry: issuance request failed: context deadline exceeded"),
	}
	for statusName, status := range statusesNotPermittingACredential {
		for answerName, issueErr := range answers {
			t.Run(statusName+", "+answerName, func(t *testing.T) {
				agent := verifiedAgentForIssuance()
				reader := &statusChangingAgentReader{agent: agent}
				client := &fakeRegistryClient{err: issueErr, respond: func(req registry.ATCIssuanceRequest) *registry.AgentTrustCredential {
					reader.setStatus(status)
					if issueErr != nil {
						return nil
					}
					return conformingATC(req)
				}}
				svc := NewATCIssuanceService(reader, &fakeCapabilityReader{}, nil, &countingScorer{score: &domain.TrustScore{Score: 0.8}}, client, testATCPublicOrigin)
				revoker := newFakeRegistryATCRevoker()
				svc.SetRegistryATCRevoker(revoker)
				store := newMemoryRegistryATCRevocationStore()
				svc.SetRegistryATCRevocations(NewRegistryATCRevocations(store, revoker))

				res, err := svc.IssueForAgent(context.Background(), agent.ID)

				require.ErrorIs(t, err, ErrATCAgentStatusNotPermitted)
				assert.NotErrorIs(t, err, ErrATCAgentRevoked)
				var denied *ATCAgentStatusError
				require.ErrorAs(t, err, &denied)
				assert.Equal(t, status, denied.Status)
				assert.Nil(t, res)
				assert.Equal(t, agent.ID.String(), client.gotReq.AgentID, "the agent was verified when the Registry was asked")
				assert.Equal(t, 2, reader.reads, "the agent is read again once the Registry has answered")
				assert.False(t, store.stored(agent.ID), "a revocation request was stored for a suspended agent")
				assertNoRegistryRevocation(t, revoker)
			})
		}
	}
}

// The same window with no store wired: the request sent from memory for a
// revoked agent is not sent for a suspended one.
func TestIssueForAgentSendsNoRevocationFromMemoryForAnAgentSuspendedDuringIssuance(t *testing.T) {
	t.Parallel()
	agent := verifiedAgentForIssuance()
	reader := &statusChangingAgentReader{agent: agent}
	client := &fakeRegistryClient{respond: func(req registry.ATCIssuanceRequest) *registry.AgentTrustCredential {
		reader.setStatus(domain.AgentStatusSuspended)
		return conformingATC(req)
	}}
	svc := NewATCIssuanceService(reader, &fakeCapabilityReader{}, nil, &countingScorer{score: &domain.TrustScore{Score: 0.8}}, client, testATCPublicOrigin)
	revoker := newFakeRegistryATCRevoker()
	svc.SetRegistryATCRevoker(revoker)

	res, err := svc.IssueForAgent(context.Background(), agent.ID)

	require.ErrorIs(t, err, ErrATCAgentStatusNotPermitted)
	assert.Nil(t, res)
	assertNoRegistryRevocation(t, revoker)
}

// An agent revoked in that window keeps its answer, ErrATCAgentRevoked, and its
// second revocation request, stored where the server wires a store. This runs
// beside the suspended case above on the same reader, so the two differ only in
// the status stored while the Registry issues.
func TestIssueForAgentStillRevokesAgainForAnAgentRevokedDuringIssuance(t *testing.T) {
	agent := verifiedAgentForIssuance()
	reader := &statusChangingAgentReader{agent: agent}
	client := &fakeRegistryClient{respond: func(req registry.ATCIssuanceRequest) *registry.AgentTrustCredential {
		reader.setStatus(domain.AgentStatusRevoked)
		return conformingATC(req)
	}}
	svc := NewATCIssuanceService(reader, &fakeCapabilityReader{}, nil, &countingScorer{score: &domain.TrustScore{Score: 0.8}}, client, testATCPublicOrigin)
	memory := newFakeRegistryATCRevoker()
	svc.SetRegistryATCRevoker(memory)
	store := newMemoryRegistryATCRevocationStore()
	svc.SetRegistryATCRevocations(NewRegistryATCRevocations(store, newFakeRegistryATCRevoker()))

	res, err := svc.IssueForAgent(context.Background(), agent.ID)

	require.ErrorIs(t, err, ErrATCAgentRevoked)
	assert.NotErrorIs(t, err, ErrATCAgentStatusNotPermitted)
	assert.Nil(t, res)
	assert.True(t, store.stored(agent.ID), "issuance stored no revocation request for an agent revoked while the Registry issued")
}

// When the agent cannot be read once the Registry has answered, its status is
// not known: no credential is handed on, and the error is neither refusal.
func TestIssueForAgentReportsAFailedSecondReadAsNeitherRefusal(t *testing.T) {
	agent := verifiedAgentForIssuance()
	client := &fakeRegistryClient{respond: conformingATC}
	svc := NewATCIssuanceService(&revocableAgentReader{agent: agent, failFromRead: 2}, &fakeCapabilityReader{}, nil, &countingScorer{score: &domain.TrustScore{Score: 0.8}}, client, testATCPublicOrigin)

	res, err := svc.IssueForAgent(context.Background(), agent.ID)

	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrATCAgentRevoked)
	assert.NotErrorIs(t, err, ErrATCAgentStatusNotPermitted)
	assert.Nil(t, res)
}
