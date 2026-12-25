package application

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// trustScoreFixtureDir holds the copies of the AIP conformance suite's trust
// score fixtures (see its README.md).
var trustScoreFixtureDir = filepath.Join("testdata", "aip-conformance")

// trustScoreFixtureFiles are the three trust score fixtures of the suite. The
// replay names them, so a fixture that goes missing fails rather than being
// skipped.
var trustScoreFixtureFiles = []string{
	"trust-score-measured-at-included-weight-0.50.json",
	"trust-score-measured-six-factors-capped.json",
	"trust-score-unscored-zero-event-agent.json",
}

// trustFixtureFactorKeys maps the factor identifiers of AIP-SPEC §6.1, which
// the fixtures use, to the calculator's keys.
var trustFixtureFactorKeys = map[string]string{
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

type trustScoreFixture struct {
	Name        string `json:"name"`
	FixtureType string `json:"fixtureType"`
	Expected    struct {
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

// The calculator's composition reaches the state, the score and the included
// weight each of the three AIP conformance trust score fixtures expects, with
// the calculator's own weights.
func TestComposeTrustScore_AIPConformanceFixtures(t *testing.T) {
	for _, file := range trustScoreFixtureFiles {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(trustScoreFixtureDir, file))
			require.NoError(t, err)
			var fx trustScoreFixture
			require.NoError(t, json.Unmarshal(raw, &fx))
			require.Equal(t, "trustScoreComposition", fx.FixtureType)
			require.Len(t, fx.TrustScoreComposition.Factors, len(trustFactorWeights),
				"the fixture states every factor of the calculator")

			inputs := make([]trustFactorInput, 0, len(fx.TrustScoreComposition.Factors))
			for _, f := range fx.TrustScoreComposition.Factors {
				key, ok := trustFixtureFactorKeys[f.Factor]
				require.True(t, ok, "factor %q is not one of the nine", f.Factor)
				// The composition is run with the calculator's weight, and
				// the fixture's must be the same one.
				weightPercent := int(math.Round(trustFactorWeights[key] * 100))
				require.Equal(t, f.Weight, weightPercent, "weight of %s", f.Factor)

				in := trustFactorInput{key: key, weightPercent: weightPercent, hasData: f.Confidence > 0}
				if in.hasData {
					require.NotNil(t, f.Score, "%s has data and no score", f.Factor)
					in.value = *f.Score
				} else {
					// A factor with no data counts at the neutral default in
					// the anti-gaming ceiling.
					require.Nil(t, f.Score, "%s has no data and a score", f.Factor)
					in.value = 0.5
				}
				inputs = append(inputs, in)
			}

			got := composeTrustScore(inputs)
			want := fx.Expected.Composition

			assert.Equal(t, want.ScoreStatus, got.status)
			assert.Equal(t, want.IncludedWeight, got.includedWeight)
			assert.Equal(t, want.UnscoredReason, got.unscoredReason)
			if want.Score == nil {
				assert.Equal(t, "UNSCORED", fx.Expected.VerifyResult)
				assert.Nil(t, got.score, "an unscored composition has no score")
			} else {
				assert.Equal(t, "MEASURED", fx.Expected.VerifyResult)
				require.NotNil(t, got.score)
				assert.InDelta(t, *want.Score, *got.score, 1e-9)
			}
		})
	}
}

// One percent under the threshold is unscored and the threshold itself is
// measured: the bound is strict.
func TestComposeTrustScore_ThresholdIsStrict(t *testing.T) {
	under := composeTrustScore([]trustFactorInput{
		{key: "a", weightPercent: 49, value: 0.9, hasData: true},
		{key: "b", weightPercent: 51, value: 0.5, hasData: false},
	})
	assert.Equal(t, domain.TrustScoreStatusUnscored, under.status)
	assert.Nil(t, under.score)
	assert.Equal(t, 0.49, under.includedWeight)
	assert.Equal(t, domain.TrustUnscoredReasonInsufficientData, under.unscoredReason)
	assert.Equal(t, []string{"b"}, under.excluded)

	at := composeTrustScore([]trustFactorInput{
		{key: "a", weightPercent: 50, value: 0.9, hasData: true},
		{key: "b", weightPercent: 50, value: 0.5, hasData: false},
	})
	assert.Equal(t, domain.TrustScoreStatusMeasured, at.status)
	require.NotNil(t, at.score)
	assert.InDelta(t, 0.7, *at.score, 1e-9, "min(0.9 renormalized, 0.45+0.25 imputed)")
	assert.Equal(t, "", at.unscoredReason)

	none := composeTrustScore([]trustFactorInput{{key: "a", weightPercent: 100, value: 0.5, hasData: false}})
	assert.Equal(t, domain.TrustScoreStatusUnscored, none.status)
	assert.Nil(t, none.score)
	assert.Equal(t, 0.0, none.includedWeight)
}
