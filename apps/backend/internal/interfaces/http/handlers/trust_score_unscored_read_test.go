package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/testutil/mocks"
)

// An agent that existed before the unscored state did has a trust_scores row
// in the earlier form: a number, and no verification-event factor among the
// excluded ones. If that agent has no verification events, each of the three
// routes that answer its score answers unscored, from the first request and
// with nothing recalculated: GET /api/v1/agents/:id/trust-score, GET
// /api/v1/trust-score/agents/:id and the breakdown.

// storedTrustScoreRow is a trust_scores table holding one latest row. Any
// other call fails the test by reaching the nil interface.
type storedTrustScoreRow struct {
	domain.TrustScoreRepository
	row *domain.TrustScore
}

func (r *storedTrustScoreRow) GetLatest(uuid.UUID) (*domain.TrustScore, error) {
	row := *r.row
	row.ExcludedFactors = append([]string(nil), r.row.ExcludedFactors...)
	return &row, nil
}

// agentEventCount is a verification_events table in which every agent has
// total events in the window, all of them successful.
type agentEventCount struct {
	domain.VerificationEventRepository
	total int
}

func (r *agentEventCount) GetAgentStatistics(uuid.UUID, time.Time, time.Time) (*domain.AgentVerificationStatistics, error) {
	return &domain.AgentVerificationStatistics{TotalVerifications: r.total, SuccessCount: r.total, SuccessRate: 1.0}, nil
}

// preChangeTrustScoreApp serves the three routes over the real calculator, for
// one agent whose latest row is in the pre-change form and who has events
// verification events.
func preChangeTrustScoreApp(t *testing.T, events int) (*fiber.App, *domain.Agent) {
	t.Helper()
	agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Name: "billing-agent", Status: domain.AgentStatusVerified, TrustScore: 0.82}

	row := &domain.TrustScore{
		ID:      uuid.New(),
		AgentID: agent.ID,
		Score:   0.82,
		Factors: domain.TrustScoreFactors{
			VerificationStatus: 1.0, Uptime: 0.98, SuccessRate: 0.95, SecurityAlerts: 1.0,
			Compliance: 0.5, Age: 0.3, DriftDetection: 1.0, UserFeedback: 0.5, ExecutionIsolation: 0.3,
		},
		ExcludedFactors: []string{"compliance", "user_feedback"},
		Confidence:      0.4,
		LastCalculated:  time.Now().Add(-48 * time.Hour),
	}

	agentRepo := &mocks.MockAgentRepository{}
	agentRepo.On("GetByID", agent.ID).Return(agent, nil)
	agentRepo.On("GetByID", mock.Anything).Return(nil, assert.AnError)

	calculator := application.NewTrustCalculatorWithVerification(
		&storedTrustScoreRow{row: row}, nil, nil, nil, agentRepo, nil, &agentEventCount{total: events})
	agents := application.NewAgentService(agentRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewTrustScoreHandler(calculator, agents, nil)
	agentHandler := &AgentHandler{trustScoreHandler: h}

	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", agent.OrganizationID)
		c.Locals("user_id", uuid.New())
		return c.Next()
	})
	app.Get("/api/v1/agents/:id/trust-score", agentHandler.GetAgentTrustScore)
	app.Get("/api/v1/trust-score/agents/:id", h.GetTrustScore)
	app.Get("/api/v1/trust-score/agents/:id/breakdown", h.GetTrustScoreBreakdown)
	return app, agent
}

func getTrustScoreJSON(t *testing.T, app *fiber.App, path string) map[string]interface{} {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode, "unscored is a state, not an error: %s", body)
	var out map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &out))
	return out
}

func TestTrustScoreReads_PreChangeRowOfAnAgentWithNoEventsIsUnscored(t *testing.T) {
	for _, route := range []struct{ name, path, scoreKey string }{
		{"GET /api/v1/agents/:id/trust-score", "/api/v1/agents/%s/trust-score", "score"},
		{"GET /api/v1/trust-score/agents/:id", "/api/v1/trust-score/agents/%s", "score"},
		{"GET /api/v1/trust-score/agents/:id/breakdown", "/api/v1/trust-score/agents/%s/breakdown", "overall"},
	} {
		t.Run(route.name, func(t *testing.T) {
			app, agent := preChangeTrustScoreApp(t, 0)
			out := getTrustScoreJSON(t, app, pathFor(route.path, agent.ID))

			require.Contains(t, out, route.scoreKey)
			assert.Nil(t, out[route.scoreKey], "an agent with no events has no score, whatever its stored row says")
			assert.Equal(t, "unscored", out["scoreStatus"])
			assert.Equal(t, "insufficient_data", out["unscoredReason"])
			assert.Equal(t, float64(2), out["algorithmVersion"])
			assert.Equal(t, 0.33, out["includedWeight"])
			assert.Equal(t,
				[]interface{}{"compliance", "success_rate", "uptime", "user_feedback", "verification"},
				out["excludedFactors"])
		})
	}
}

// The same row for an agent that has verification events is answered with its
// number, and carries the state beside it.
func TestTrustScoreReads_PreChangeRowOfAnAgentWithEventsKeepsItsScore(t *testing.T) {
	for _, route := range []struct{ name, path, scoreKey string }{
		{"GET /api/v1/agents/:id/trust-score", "/api/v1/agents/%s/trust-score", "score"},
		{"GET /api/v1/trust-score/agents/:id", "/api/v1/trust-score/agents/%s", "score"},
		{"GET /api/v1/trust-score/agents/:id/breakdown", "/api/v1/trust-score/agents/%s/breakdown", "overall"},
	} {
		t.Run(route.name, func(t *testing.T) {
			app, agent := preChangeTrustScoreApp(t, 12)
			out := getTrustScoreJSON(t, app, pathFor(route.path, agent.ID))

			assert.Equal(t, 0.82, out[route.scoreKey])
			assert.Equal(t, "measured", out["scoreStatus"])
			assert.NotContains(t, out, "unscoredReason")
			assert.Equal(t, float64(2), out["algorithmVersion"])
			assert.Equal(t, 0.88, out["includedWeight"])
		})
	}
}

func pathFor(pattern string, id uuid.UUID) string {
	return fmt.Sprintf(pattern, id)
}
