package main

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// idleAgentCapabilities, idleAgentAlerts, idleAgentEvents and
// idleAgentIsolation answer the trust calculator's reads for an agent that has
// done nothing: no violations, no alerts, no verification events and no
// isolation attestation. Every other method is the embedded nil interface's.
type idleAgentCapabilities struct{ domain.CapabilityRepository }

func (idleAgentCapabilities) GetViolationsByAgentID(uuid.UUID, int, int) ([]*domain.CapabilityViolation, int, error) {
	return nil, 0, nil
}

type idleAgentAlerts struct{ domain.AlertRepository }

func (idleAgentAlerts) GetUnacknowledgedByResourceID(uuid.UUID) ([]*domain.Alert, error) {
	return nil, nil
}

func (idleAgentAlerts) GetByResourceID(uuid.UUID, int, int) ([]*domain.Alert, error) {
	return nil, nil
}

type idleAgentEvents struct {
	domain.VerificationEventRepository
}

func (idleAgentEvents) GetAgentStatistics(uuid.UUID, time.Time, time.Time) (*domain.AgentVerificationStatistics, error) {
	return &domain.AgentVerificationStatistics{}, nil
}

type idleAgentIsolation struct {
	domain.IsolationAttestationRepository
}

func (idleAgentIsolation) GetLatest(uuid.UUID) (*domain.IsolationAttestation, error) {
	return nil, nil
}

// A pass over an idle verified agent, under seven days old, with no
// verification events, attestation, snapshot or feedback leaves the 0.8245 its
// record holds: the calculator's number for it did not move when it began to
// report the agent as unscored, so the job writes nothing and the agent stays
// above the 0.7 a critical-risk capability asks for.
func TestTrustReevaluation_LeavesAnIdleVerifiedAgentsScoreWhereItWas(t *testing.T) {
	f := newReevaluationFixture()
	id := f.agent(0.8245, 0)
	f.agents[id].CreatedAt = time.Now().Add(-24 * time.Hour)

	calculator := application.NewTrustCalculatorWithVerification(
		nil, nil, nil, idleAgentCapabilities{}, nil, idleAgentAlerts{}, idleAgentEvents{})
	calculator.SetIsolationRepo(idleAgentIsolation{})
	job := f.job()
	job.calculator = calculator

	score, err := calculator.Calculate(f.agents[id])
	require.NoError(t, err)
	require.True(t, score.IsUnscored())

	evaluated, changed, err := job.reevaluate(id)
	require.NoError(t, err)
	assert.True(t, evaluated)
	assert.False(t, changed, "the pass moved the score of an agent nothing happened to")
	assert.NotContains(t, f.updated, id)
	assert.Empty(t, f.created)
	assert.Empty(t, f.notified)
	assert.GreaterOrEqual(t, score.Score, domain.DefaultMinTrustScoreForRiskLevel(domain.RiskLevelCritical))
}
