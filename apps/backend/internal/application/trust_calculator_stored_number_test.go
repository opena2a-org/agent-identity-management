package application

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The unscored state is about what is published. The number the score holds,
// which the callers store on the agent record and enforcement reads, is the
// one the calculator gave the same agent before the state existed: a new
// verified agent with no verification events, no attestation, no snapshot and
// no feedback holds 0.8245, not the mean of the 33% of the weight that has
// data (0.6818).
func TestTrustCalculator_Calculate_UnscoredAgentHoldsTheNumberItHeldBefore(t *testing.T) {
	for name, tc := range map[string]struct {
		stats  *domain.AgentVerificationStatistics
		status domain.AgentStatus
		want   float64
	}{
		// 0.25×1.0 + 0.15×0.98 + 0.15×0.95 + 0.15 + 0.05×0.3 + 0.03 + 0.10×0.3
		// = 0.7645 over 0.88 of the weight is 0.8688; the cap, with compliance
		// and feedback at 0.5, is 0.8245.
		"verified, no events":           {&domain.AgentVerificationStatistics{}, domain.AgentStatusVerified, 0.8245},
		"verified, no event repository": {nil, domain.AgentStatusVerified, 0.8245},
		// 0.075 + 0.1125 + 0.12 + 0.15 + 0.015 + 0.03 + 0.03 = 0.5325; capped at 0.5925.
		"pending, no events": {&domain.AgentVerificationStatistics{}, domain.AgentStatusPending, 0.5925},
		// 0.025 + 0.075 + 0.105 + 0.15 + 0.015 + 0.03 + 0.03 = 0.43 over 0.88.
		"suspended, no events": {&domain.AgentVerificationStatistics{}, domain.AgentStatusSuspended, 0.43 / 0.88},
		// 0 + 0.075 + 0.105 + 0.15 + 0.015 + 0.03 + 0.03 = 0.405 over 0.88.
		"revoked, no events": {&domain.AgentVerificationStatistics{}, domain.AgentStatusRevoked, 0.405 / 0.88},
	} {
		t.Run(name, func(t *testing.T) {
			calculator, agent := neverAllowedCalculator(t, tc.stats)
			agent.Status = tc.status

			score, err := calculator.Calculate(agent)
			require.NoError(t, err)

			require.True(t, score.IsUnscored())
			assert.Nil(t, score.PublishedScore(), "the number is not published")
			assert.InDelta(t, tc.want, score.Score, 5e-4)
			assert.InDelta(t, compositeFromRow(score), score.Score, 1e-9,
				"the number can be recomputed from the factors and the excluded factors")
		})
	}
}

// A strict organization allows a newly verified agent a granted critical-risk
// capability (minimum trust score 0.7) before the agent has recorded a
// verification event, as it did before the unscored state existed: the number
// a recalculation stores on the agent record does not fall below the minimum
// because the agent is unscored.
func TestAgentService_VerifyCapability_NewVerifiedUnscoredAgentKeepsACriticalCapability(t *testing.T) {
	calculator, newAgent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{})
	score, err := calculator.Calculate(newAgent)
	require.NoError(t, err)
	require.True(t, score.IsUnscored())

	// What VerifyAgent, the capability services and the hourly job store.
	stored := &domain.Agent{ID: newAgent.ID}
	writeRecalculatedTrustScore(nil, nil, true, stored, score)
	minimum := domain.DefaultMinTrustScoreForRiskLevel(domain.RiskLevelCritical)
	require.Equal(t, 0.7, minimum)
	assert.GreaterOrEqual(t, stored.TrustScore, minimum)

	service, agent, _ := newCapabilityThresholdService(t, domain.EnforcementModeStrict, stored.TrustScore,
		[]string{"system:admin"},
		map[string]*domain.CapabilityDefinition{"system:admin": definitionWithMinimum("system:admin", domain.RiskLevelCritical)})

	allowed, reason, _, err := service.VerifyCapability(context.Background(), agent.ID, "system:admin", "", nil, "")
	require.NoError(t, err)
	assert.True(t, allowed, reason)
}
