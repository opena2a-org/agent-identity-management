package handlers

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

var unscoredExcludedFactors = []string{"compliance", "success_rate", "uptime", "user_feedback", "verification"}

// freshlyUnscoredTrustScore is what the calculator returns for an agent with
// no verification events.
func freshlyUnscoredTrustScore(agentID uuid.UUID) *domain.TrustScore {
	return &domain.TrustScore{
		AgentID:          agentID,
		AlgorithmVersion: domain.TrustAlgorithmVersion,
		ScoreStatus:      domain.TrustScoreStatusUnscored,
		UnscoredReason:   domain.TrustUnscoredReasonInsufficientData,
		IncludedWeight:   0.33,
		Score:            0.5925,
		Factors:          domain.TrustScoreFactors{VerificationStatus: 0.3, Uptime: 0.75, SuccessRate: 0.5, SecurityAlerts: 1, Compliance: 0.5, Age: 0.3, DriftDetection: 1, UserFeedback: 0.5, ExecutionIsolation: 0.3},
		ExcludedFactors:  unscoredExcludedFactors,
		Confidence:       0.4,
		LastCalculated:   time.Now(),
	}
}

// storedUnscoredTrustScore is the same score as a trust_scores row holds it:
// the number, the factors and the excluded factors, and none of the version-2
// fields, which the table does not store.
func storedUnscoredTrustScore(agentID uuid.UUID) *domain.TrustScore {
	stored := freshlyUnscoredTrustScore(agentID)
	stored.AlgorithmVersion = 0
	stored.ScoreStatus = ""
	stored.UnscoredReason = ""
	stored.IncludedWeight = 0
	return stored
}

func getTrustScoreBody(t *testing.T, trustMock *MockTrustCalculatorServicerImpl, breakdown bool) map[string]any {
	t.Helper()
	orgID, userID, agentID := uuid.New(), uuid.New(), uuid.New()
	agentMock := &MockAgentServiceImpl{
		GetAgentFunc: func(ctx context.Context, id uuid.UUID) (*domain.Agent, error) {
			return &domain.Agent{ID: agentID, OrganizationID: orgID, Name: "new-agent"}, nil
		},
	}
	handler := NewTrustScoreHandlerWithInterfaces(trustMock, agentMock, &MockAuditServiceImpl{})
	route, path := handler.GetTrustScore, "/agents/"+agentID.String()+"/trust-score"
	if breakdown {
		route, path = handler.GetTrustScoreBreakdown, path+"/breakdown"
	}
	app := createTrustScoreTestApp(route, orgID, userID)
	app.Get("/agents/:id/trust-score", handler.GetTrustScore)
	app.Get("/agents/:id/trust-score/breakdown", handler.GetTrustScoreBreakdown)

	resp, err := app.Test(httptest.NewRequest("GET", path, nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)

	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return body
}

// noStoredScore is a calculator with no stored score for the agent, so the
// GET handlers calculate one, and the calculation is unscored.
func noStoredScore() *MockTrustCalculatorServicerImpl {
	return &MockTrustCalculatorServicerImpl{
		GetLatestTrustScoreFunc: func(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
			return nil, nil
		},
		CalculateTrustScoreFunc: func(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
			return freshlyUnscoredTrustScore(id), nil
		},
	}
}

// storedScoreOnly is a calculator whose stored score for the agent is the
// row of an unscored calculation; calculating again fails the test.
func storedScoreOnly(t *testing.T) *MockTrustCalculatorServicerImpl {
	return &MockTrustCalculatorServicerImpl{
		GetLatestTrustScoreFunc: func(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
			return storedUnscoredTrustScore(id), nil
		},
		CalculateTrustScoreFunc: func(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
			t.Error("a stored score is read, not calculated again")
			return nil, nil
		},
	}
}

func assertUnscoredBody(t *testing.T, body map[string]any, scoreField string) {
	t.Helper()
	value, present := body[scoreField]
	assert.True(t, present, "%s is written", scoreField)
	assert.Nil(t, value, "%s is null for an unscored agent", scoreField)
	assert.Equal(t, float64(2), body["algorithmVersion"])
	assert.Equal(t, "unscored", body["scoreStatus"])
	assert.Equal(t, "insufficient_data", body["unscoredReason"])
	assert.Equal(t, 0.33, body["includedWeight"])
	assert.Len(t, body["excludedFactors"], 5)
}

// GET trust-score answers an unscored agent with "score": null, on the score
// it calculates when none is stored and on the row that calculation stored.
func TestTrustScoreHandler_GetTrustScore_Unscored(t *testing.T) {
	t.Run("calculated on read", func(t *testing.T) {
		assertUnscoredBody(t, getTrustScoreBody(t, noStoredScore(), false), "score")
	})
	t.Run("read from the stored row", func(t *testing.T) {
		assertUnscoredBody(t, getTrustScoreBody(t, storedScoreOnly(t), false), "score")
	})
}

// The breakdown answers an unscored agent with "overall": null on both paths.
func TestTrustScoreHandler_GetTrustScoreBreakdown_Unscored(t *testing.T) {
	t.Run("calculated on read", func(t *testing.T) {
		body := getTrustScoreBody(t, noStoredScore(), true)
		assertUnscoredBody(t, body, "overall")
		assert.NotNil(t, body["factors"])
		assert.NotNil(t, body["contributions"])
	})
	t.Run("read from the stored row", func(t *testing.T) {
		assertUnscoredBody(t, getTrustScoreBody(t, storedScoreOnly(t), true), "overall")
	})
}

// A measured agent keeps its number in both responses, and a calculated score
// carries the version-2 fields beside it.
func TestTrustScoreHandler_GetTrustScore_Measured(t *testing.T) {
	measured := &MockTrustCalculatorServicerImpl{
		GetLatestTrustScoreFunc: func(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
			return nil, nil
		},
		CalculateTrustScoreFunc: func(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
			return &domain.TrustScore{
				AgentID: id, AlgorithmVersion: domain.TrustAlgorithmVersion, ScoreStatus: domain.TrustScoreStatusMeasured,
				IncludedWeight: 0.88, Score: 0.81, ExcludedFactors: []string{"compliance", "user_feedback"},
			}, nil
		},
	}
	for field, breakdown := range map[string]bool{"score": false, "overall": true} {
		body := getTrustScoreBody(t, measured, breakdown)
		assert.Equal(t, 0.81, body[field])
		assert.Equal(t, float64(2), body["algorithmVersion"])
		assert.Equal(t, "measured", body["scoreStatus"])
		assert.Equal(t, 0.88, body["includedWeight"])
		_, hasReason := body["unscoredReason"]
		assert.False(t, hasReason)
	}

	// A stored row that leaves half of the weight or more is answered as
	// before: its number, and no version-2 field the row does not hold.
	stored := &MockTrustCalculatorServicerImpl{
		GetLatestTrustScoreFunc: func(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
			return &domain.TrustScore{AgentID: id, Score: 0.81, ExcludedFactors: []string{"compliance", "user_feedback"}}, nil
		},
	}
	for field, breakdown := range map[string]bool{"score": false, "overall": true} {
		body := getTrustScoreBody(t, stored, breakdown)
		assert.Equal(t, 0.81, body[field])
		for _, absent := range []string{"algorithmVersion", "scoreStatus", "includedWeight", "unscoredReason"} {
			_, present := body[absent]
			assert.False(t, present, "%s written for a stored measured score", absent)
		}
	}
}

// No reply of the trust score handlers is written from the Score field, which
// holds a number for an unscored agent too: a reply takes PublishedScore.
func TestTrustScoreHandler_NoReplyReadsTheScoreField(t *testing.T) {
	src, err := os.ReadFile("trust_score_handler.go")
	require.NoError(t, err)
	code := regexp.MustCompile(`(?m)//.*$`).ReplaceAll(src, nil)
	assert.Empty(t, regexp.MustCompile(`\bscore\.Score\b`).FindAllString(string(code), -1),
		"trust_score_handler.go reads a score's Score field; write PublishedScore()")
	assert.Len(t, regexp.MustCompile(`\.PublishedScore\(\)`).FindAllString(string(code), -1), 4,
		"the calculate, trust-score and breakdown replies and the audit entry each take PublishedScore()")
}
