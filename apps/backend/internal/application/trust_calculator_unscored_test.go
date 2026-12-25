package application

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// An agent with no verification events has no data for verification, uptime
// and success rate. With compliance and feedback empty too, the factors with
// data are security alerts, age, drift detection and execution isolation, 33%
// of the weight: the agent is unscored and no composite is published.
func TestTrustCalculator_Calculate_NoVerificationEvents_Unscored(t *testing.T) {
	calculator, agent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{TotalVerifications: 0})

	score, err := calculator.Calculate(agent)
	require.NoError(t, err)

	assert.Equal(t, domain.TrustAlgorithmVersion, score.AlgorithmVersion)
	assert.Equal(t, 2, score.AlgorithmVersion)
	assert.Equal(t, domain.TrustScoreStatusUnscored, score.ScoreStatus)
	assert.Equal(t, domain.TrustUnscoredReasonInsufficientData, score.UnscoredReason)
	assert.Equal(t, 0.33, score.IncludedWeight)
	assert.True(t, score.IsUnscored())
	assert.Nil(t, score.PublishedScore(), "an unscored agent has no published score")
	assert.Equal(t,
		[]string{"compliance", "success_rate", "uptime", "user_feedback", "verification"},
		score.ExcludedFactors)

	wire, err := json.Marshal(score)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(wire, &got))
	value, present := got["score"]
	assert.True(t, present, "score is written")
	assert.Nil(t, value, "score is null, not 0 and not a default")
	assert.Equal(t, float64(2), got["algorithmVersion"])
	assert.Equal(t, "unscored", got["scoreStatus"])
	assert.Equal(t, "insufficient_data", got["unscoredReason"])
	assert.Equal(t, 0.33, got["includedWeight"])
}

// A calculator with no verification event repository cannot read the events,
// so the three factors have no data there either.
func TestTrustCalculator_Calculate_NoVerificationEventRepository_Unscored(t *testing.T) {
	calculator, agent := neverAllowedCalculator(t, nil)

	score, err := calculator.Calculate(agent)
	require.NoError(t, err)

	assert.Equal(t, domain.TrustScoreStatusUnscored, score.ScoreStatus)
	assert.Nil(t, score.PublishedScore())
	assert.Equal(t, 0.33, score.IncludedWeight)
}

// An agent with verification events is measured: verification, uptime and
// success rate have data, the included weight is 0.88 and the score is the
// composite, with the version-2 fields beside it.
func TestTrustCalculator_Calculate_WithVerificationEvents_Measured(t *testing.T) {
	calculator, agent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{
		TotalVerifications: 4, SuccessCount: 4, SuccessRate: 1.0, LastVerification: time.Now().Add(-time.Hour),
	})

	score, err := calculator.Calculate(agent)
	require.NoError(t, err)

	assert.Equal(t, 2, score.AlgorithmVersion)
	assert.Equal(t, domain.TrustScoreStatusMeasured, score.ScoreStatus)
	assert.Equal(t, "", score.UnscoredReason)
	assert.Equal(t, 0.88, score.IncludedWeight)
	assert.Equal(t, []string{"compliance", "user_feedback"}, score.ExcludedFactors)
	require.NotNil(t, score.PublishedScore())
	assert.Equal(t, score.Score, *score.PublishedScore())

	wire, err := json.Marshal(score)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(wire, &got))
	assert.Equal(t, score.Score, got["score"])
	assert.Equal(t, "measured", got["scoreStatus"])
	assert.Equal(t, 0.88, got["includedWeight"])
	_, hasReason := got["unscoredReason"]
	assert.False(t, hasReason, "unscoredReason is reported only in the unscored state")
}
