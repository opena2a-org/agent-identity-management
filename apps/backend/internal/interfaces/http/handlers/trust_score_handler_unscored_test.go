package handlers

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

func calculatedTrustScoreBody(t *testing.T, score *domain.TrustScore) map[string]any {
	t.Helper()
	raw, err := json.Marshal(calculatedTrustScoreResponse(uuid.New(), score))
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	return body
}

// The calculate endpoint answers an unscored agent with "score": null and the
// reason, never with the number the score type holds for storage.
func TestCalculatedTrustScoreResponse_Unscored(t *testing.T) {
	body := calculatedTrustScoreBody(t, &domain.TrustScore{
		AlgorithmVersion: domain.TrustAlgorithmVersion,
		ScoreStatus:      domain.TrustScoreStatusUnscored,
		UnscoredReason:   domain.TrustUnscoredReasonInsufficientData,
		IncludedWeight:   0.33,
		Score:            0.5925,
		ExcludedFactors:  []string{"compliance", "success_rate", "uptime", "user_feedback", "verification"},
	})

	score, present := body["score"]
	assert.True(t, present, "score is written")
	assert.Nil(t, score, "score is null for an unscored agent")
	assert.Equal(t, float64(2), body["algorithmVersion"])
	assert.Equal(t, "unscored", body["scoreStatus"])
	assert.Equal(t, "insufficient_data", body["unscoredReason"])
	assert.Equal(t, 0.33, body["includedWeight"])
	assert.Len(t, body["excludedFactors"], 5)
}

// A measured score is answered with its composite and the version-2 fields,
// without a reason.
func TestCalculatedTrustScoreResponse_Measured(t *testing.T) {
	body := calculatedTrustScoreBody(t, &domain.TrustScore{
		AlgorithmVersion: domain.TrustAlgorithmVersion,
		ScoreStatus:      domain.TrustScoreStatusMeasured,
		IncludedWeight:   0.88,
		Score:            0.81,
	})

	assert.Equal(t, 0.81, body["score"])
	assert.Equal(t, float64(2), body["algorithmVersion"])
	assert.Equal(t, "measured", body["scoreStatus"])
	assert.Equal(t, 0.88, body["includedWeight"])
	_, hasReason := body["unscoredReason"]
	assert.False(t, hasReason)
	_, hasExcluded := body["excludedFactors"]
	assert.False(t, hasExcluded, "excludedFactors is left out when every factor was measured")
}

// A score with no algorithm version keeps the body it had: its number, and
// none of the version-2 fields.
func TestCalculatedTrustScoreResponse_NoAlgorithmVersion(t *testing.T) {
	body := calculatedTrustScoreBody(t, &domain.TrustScore{Score: 0.42})

	assert.Equal(t, 0.42, body["score"])
	for _, field := range []string{"algorithmVersion", "scoreStatus", "includedWeight", "unscoredReason"} {
		_, present := body[field]
		assert.False(t, present, "%s written for a score with no algorithm version", field)
	}
}
