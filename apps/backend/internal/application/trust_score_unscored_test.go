package application

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The three trust score fixtures of opena2a-standards/aip-conformance
// (fixtures/trust-score-*.json), copied byte for byte into
// testdata/aip-conformance-trust-score. Each gives nine factors with a weight,
// a score and a confidence, and the composition AIP-SPEC §6.1 requires of
// them: the state, the included weight and the published score.

// aipTrustFactorKeys maps a factor identifier of the specification to the key
// the calculator names it with.
var aipTrustFactorKeys = map[string]string{
	"verification":       "verification",
	"uptime":             "uptime",
	"successRate":        "success_rate",
	"securityAlerts":     "security_alerts",
	"compliance":         "compliance",
	"executionIsolation": "execution_isolation",
	"age":                "age",
	"driftDetection":     "drift_detection",
	"userFeedback":       "user_feedback",
}

type aipTrustScoreFixture struct {
	Name     string `json:"name"`
	Expected struct {
		VerifyResult string `json:"verifyResult"`
		Composition  struct {
			ScoreStatus    string   `json:"scoreStatus"`
			Score          *float64 `json:"score"`
			IncludedWeight float64  `json:"includedWeight"`
			UnscoredReason string   `json:"unscoredReason"`
		} `json:"composition"`
	} `json:"expected"`
	TrustScoreComposition struct {
		Factors []struct {
			Factor     string   `json:"factor"`
			Weight     int      `json:"weight"`
			Score      *float64 `json:"score"`
			Confidence float64  `json:"confidence"`
		} `json:"factors"`
	} `json:"trustScoreComposition"`
}

func TestTrustScoreComposition_AIPConformanceFixtures(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "aip-conformance-trust-score", "trust-score-*.json"))
	require.NoError(t, err)
	require.Len(t, files, 3, "the suite has three trust score fixtures")

	states := map[string]bool{}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			require.NoError(t, err)
			var fixture aipTrustScoreFixture
			require.NoError(t, json.Unmarshal(raw, &fixture))
			require.Len(t, fixture.TrustScoreComposition.Factors, 9)

			values := map[string]float64{}
			noData := map[string]bool{}
			var excluded []string
			for _, f := range fixture.TrustScoreComposition.Factors {
				key, ok := aipTrustFactorKeys[f.Factor]
				require.True(t, ok, "factor %q", f.Factor)
				percent, ok := domain.TrustFactorWeightPercent(key)
				require.True(t, ok)
				require.Equal(t, f.Weight, percent, "the weight of %s", f.Factor)
				require.InDelta(t, float64(f.Weight)/100, trustFactorWeights[key], 1e-12, "the weight of %s", f.Factor)
				if f.Confidence == 0 {
					// No data: the factor counts only in the cap, at the neutral 0.5.
					require.Nil(t, f.Score)
					values[key] = 0.5
					noData[key] = true
					excluded = append(excluded, key)
					continue
				}
				require.NotNil(t, f.Score)
				values[key] = *f.Score
			}

			composition, err := composeTrustScore(values, noData)
			require.NoError(t, err)
			want := fixture.Expected.Composition
			assert.Equal(t, want.ScoreStatus, composition.Status)
			assert.Equal(t, want.IncludedWeight, composition.IncludedWeight)

			// What a consumer reads: the score as the calculator's type sends it.
			published := &domain.TrustScore{Score: composition.Composite, ExcludedFactors: excluded}
			published.RestoreState()
			var wire struct {
				AlgorithmVersion int      `json:"algorithmVersion"`
				ScoreStatus      string   `json:"scoreStatus"`
				Score            *float64 `json:"score"`
				UnscoredReason   *string  `json:"unscoredReason"`
				IncludedWeight   float64  `json:"includedWeight"`
			}
			body, err := json.Marshal(published)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(body, &wire))

			assert.Equal(t, 2, wire.AlgorithmVersion)
			assert.Equal(t, want.ScoreStatus, wire.ScoreStatus)
			assert.Equal(t, want.IncludedWeight, wire.IncludedWeight)
			if want.Score == nil {
				assert.Equal(t, "UNSCORED", fixture.Expected.VerifyResult)
				assert.Nil(t, wire.Score, "an unscored agent has a null score, got %s", body)
				assert.Contains(t, string(body), `"score":null`)
				require.NotNil(t, wire.UnscoredReason)
				assert.Equal(t, want.UnscoredReason, *wire.UnscoredReason)
			} else {
				assert.Equal(t, "MEASURED", fixture.Expected.VerifyResult)
				require.NotNil(t, wire.Score)
				assert.InDelta(t, *want.Score, *wire.Score, 1e-9)
				assert.Nil(t, wire.UnscoredReason, "unscoredReason is sent only while unscored")
			}
			states[want.ScoreStatus] = true
		})
	}
	assert.Equal(t, map[string]bool{"measured": true, "unscored": true}, states, "the fixtures cover both states")
}

// An agent with no verification events has no data for verification, uptime
// and success rate, so it is unscored: no composite is published, and the
// version-2 fields say why.
func TestTrustCalculator_Calculate_AgentWithNoEventsIsUnscored(t *testing.T) {
	calculator, agent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{})

	score, err := calculator.Calculate(agent)
	require.NoError(t, err)

	assert.Equal(t, domain.TrustScoreUnscored, score.ScoreStatus)
	assert.Equal(t, domain.TrustUnscoredInsufficientData, score.UnscoredReason)
	assert.Equal(t, 2, score.AlgorithmVersion)
	assert.Equal(t, []string{"compliance", "success_rate", "uptime", "user_feedback", "verification"}, score.ExcludedFactors)
	// Security alerts 15, age 5, drift 3 and isolation 10 are left.
	assert.Equal(t, 0.33, score.IncludedWeight)
	assert.Nil(t, score.PublishedScore())

	body, err := json.Marshal(score)
	require.NoError(t, err)
	var wire map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &wire))
	require.Contains(t, wire, "score")
	assert.Nil(t, wire["score"], "the score of an unscored agent is null")
	assert.Equal(t, "unscored", wire["scoreStatus"])
	assert.Equal(t, "insufficient_data", wire["unscoredReason"])
	assert.Equal(t, float64(2), wire["algorithmVersion"])
	assert.Equal(t, 0.33, wire["includedWeight"])
}

// The same holds with no verification event repository at all.
func TestTrustCalculator_Calculate_NoEventRepositoryIsUnscored(t *testing.T) {
	calculator, agent := neverAllowedCalculator(t, nil)

	score, err := calculator.Calculate(agent)
	require.NoError(t, err)
	assert.True(t, score.IsUnscored())
	assert.Nil(t, score.PublishedScore())
}

// An agent with verification events is measured, and its score carries the
// version-2 fields beside the number.
func TestTrustCalculator_Calculate_AgentWithEventsIsMeasured(t *testing.T) {
	calculator, agent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{
		TotalVerifications: 4, SuccessCount: 4, SuccessRate: 1.0,
	})

	score, err := calculator.Calculate(agent)
	require.NoError(t, err)

	assert.Equal(t, domain.TrustScoreMeasured, score.ScoreStatus)
	assert.Empty(t, score.UnscoredReason)
	assert.Equal(t, 2, score.AlgorithmVersion)
	assert.Equal(t, []string{"compliance", "user_feedback"}, score.ExcludedFactors)
	assert.Equal(t, 0.88, score.IncludedWeight)
	require.NotNil(t, score.PublishedScore())
	assert.Equal(t, score.Score, *score.PublishedScore())

	body, err := json.Marshal(score)
	require.NoError(t, err)
	var wire map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &wire))
	assert.Equal(t, score.Score, wire["score"])
	assert.Equal(t, "measured", wire["scoreStatus"])
	assert.NotContains(t, wire, "unscoredReason")
}

// A row written before the unscored state existed records a number for an
// agent with no events and does not list the three event factors. Read back,
// the agent is unscored all the same: the decision is taken from its events.
func TestTrustCalculator_GetLatestTrustScore_DecidesFromTheAgentsEvents(t *testing.T) {
	preChangeRow := func(agent *domain.Agent) *domain.TrustScore {
		return &domain.TrustScore{
			AgentID:         agent.ID,
			Score:           0.82,
			ExcludedFactors: []string{"compliance", "user_feedback"},
			Confidence:      0.4,
		}
	}

	t.Run("no events: unscored", func(t *testing.T) {
		calculator, agent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{})
		rows := calculator.trustScoreRepo.(*AgentServiceMockTrustScoreRepository)
		rows.On("GetLatest", agent.ID).Return(preChangeRow(agent), nil)

		score, err := calculator.GetLatestTrustScore(context.Background(), agent.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.TrustScoreUnscored, score.ScoreStatus)
		assert.Nil(t, score.PublishedScore())
		assert.Equal(t, domain.TrustUnscoredInsufficientData, score.UnscoredReason)
		assert.Equal(t, []string{"compliance", "success_rate", "uptime", "user_feedback", "verification"}, score.ExcludedFactors)
		assert.Equal(t, 0.33, score.IncludedWeight)
		assert.Equal(t, 2, score.AlgorithmVersion)
	})

	t.Run("events: the stored number", func(t *testing.T) {
		calculator, agent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{
			TotalVerifications: 4, SuccessCount: 4, SuccessRate: 1.0,
		})
		rows := calculator.trustScoreRepo.(*AgentServiceMockTrustScoreRepository)
		rows.On("GetLatest", agent.ID).Return(preChangeRow(agent), nil)

		score, err := calculator.GetLatestTrustScore(context.Background(), agent.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.TrustScoreMeasured, score.ScoreStatus)
		require.NotNil(t, score.PublishedScore())
		assert.Equal(t, 0.82, *score.PublishedScore())
		assert.Equal(t, 0.88, score.IncludedWeight)
		assert.Empty(t, score.UnscoredReason)
	})

	t.Run("an unscored row stays unscored until the next calculation", func(t *testing.T) {
		calculator, agent := neverAllowedCalculator(t, &domain.AgentVerificationStatistics{
			TotalVerifications: 4, SuccessCount: 4, SuccessRate: 1.0,
		})
		row := preChangeRow(agent)
		row.ExcludedFactors = []string{"compliance", "success_rate", "uptime", "user_feedback", "verification"}
		rows := calculator.trustScoreRepo.(*AgentServiceMockTrustScoreRepository)
		rows.On("GetLatest", agent.ID).Return(row, nil)

		score, err := calculator.GetLatestTrustScore(context.Background(), agent.ID)
		require.NoError(t, err)
		assert.True(t, score.IsUnscored())
		assert.Nil(t, score.PublishedScore())
	})
}
