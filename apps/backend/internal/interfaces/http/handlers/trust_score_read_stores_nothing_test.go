package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/events"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// unscoredScores is a trust_scores table with no row that counts the rows
// created in it.
type unscoredScores struct {
	domain.TrustScoreRepository
	created int
}

func (r *unscoredScores) GetLatest(uuid.UUID) (*domain.TrustScore, error) { return nil, nil }
func (r *unscoredScores) Create(*domain.TrustScore) error                 { r.created++; return nil }

// unscoredAgents holds one agent and counts the updates of its trust score.
type unscoredAgents struct {
	domain.AgentRepository
	agent   *domain.Agent
	updated int
}

func (r *unscoredAgents) GetByID(uuid.UUID) (*domain.Agent, error) {
	agent := *r.agent
	return &agent, nil
}
func (r *unscoredAgents) UpdateTrustScore(uuid.UUID, float64) error { r.updated++; return nil }

type noViolations struct{ domain.CapabilityRepository }

func (noViolations) GetViolationsByAgentID(uuid.UUID, int, int) ([]*domain.CapabilityViolation, int, error) {
	return nil, 0, nil
}

type noAlerts struct{ domain.AlertRepository }

func (noAlerts) GetUnacknowledgedByResourceID(uuid.UUID) ([]*domain.Alert, error) { return nil, nil }
func (noAlerts) GetByResourceID(uuid.UUID, int, int) ([]*domain.Alert, error)     { return nil, nil }

// unscoredFixture is the trust score handler over the real calculator, for an
// agent whose score was never stored.
type unscoredFixture struct {
	handler *TrustScoreHandler
	app     *fiber.App
	scores  *unscoredScores
	agents  *unscoredAgents
	events  chan events.Event
	agentID uuid.UUID
}

func newUnscoredFixture(t *testing.T) *unscoredFixture {
	t.Helper()
	org, user := uuid.New(), uuid.New()
	f := &unscoredFixture{
		scores:  &unscoredScores{},
		agentID: uuid.New(),
		events:  make(chan events.Event, 8),
	}
	f.agents = &unscoredAgents{agent: &domain.Agent{
		ID: f.agentID, OrganizationID: org, Name: "billing-agent",
		Status: domain.AgentStatusVerified, CreatedAt: time.Now().AddDate(0, -2, 0),
	}}

	// The listener is told every webhook event; the organization's webhooks
	// are then read from a database that holds none.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectQuery(`FROM webhooks`).WillReturnRows(sqlmock.NewRows(nil))
	webhooks := application.NewWebhookService(repository.NewWebhookRepository(db))
	webhooks.SetEventListener(func(e events.Event) { f.events <- e })

	// The agent has verification events, so its score is measured: an agent
	// with none is unscored and is answered null (AIP-SPEC §6.1).
	calculator := application.NewTrustCalculatorWithVerification(
		f.scores, nil, nil, noViolations{}, f.agents, noAlerts{}, &agentEventCount{total: 3})
	calculator.SetWebhookService(webhooks)
	f.handler = NewTrustScoreHandlerWithInterfaces(calculator, &MockAgentServiceImpl{
		GetAgentFunc: func(_ context.Context, id uuid.UUID) (*domain.Agent, error) { return f.agents.GetByID(id) },
	}, &MockAuditServiceImpl{})

	agentHandler := NewAgentHandlerWithInterfaces(nil, nil, nil, nil, f.handler, nil, nil, nil, nil, nil, nil)
	f.app = createTrustScoreTestApp(nil, org, user)
	f.app.Get("/trust-score/agents/:id", f.handler.GetTrustScore)
	f.app.Get("/trust-score/agents/:id/breakdown", f.handler.GetTrustScoreBreakdown)
	f.app.Get("/agents/:id/trust-score", agentHandler.GetAgentTrustScore)
	f.app.Post("/trust-score/calculate/:id", f.handler.CalculateTrustScore)
	return f
}

func (f *unscoredFixture) request(t *testing.T, method, path string) map[string]any {
	t.Helper()
	resp, err := f.app.Test(httptest.NewRequest(method, path, nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	answer := map[string]any{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
	return answer
}

// A read of a score that was never stored answers one calculated for that
// answer: no score row, no update of the agent and no webhook event.
func TestTrustScoreReadsStoreNothing(t *testing.T) {
	for _, route := range []struct{ path, member string }{
		{"/trust-score/agents/%s", "score"},
		{"/trust-score/agents/%s/breakdown", "overall"},
		{"/agents/%s/trust-score", "score"},
	} {
		t.Run(route.path, func(t *testing.T) {
			f := newUnscoredFixture(t)
			answer := f.request(t, "GET", fmt.Sprintf(route.path, f.agentID))

			score, ok := answer[route.member].(float64)
			require.True(t, ok, "a score is answered: %v", answer)
			assert.Greater(t, score, 0.0)
			assert.NotEmpty(t, answer["factors"])
			assert.Zero(t, f.scores.created, "no trust_scores row is created")
			assert.Zero(t, f.agents.updated, "agents.trust_score is not updated")

			// An event is sent on its own goroutine, so its absence is
			// judged after the event of the manager's calculation arrived.
			calculated := f.request(t, "POST", "/trust-score/calculate/"+f.agentID.String())
			assert.InDelta(t, score, calculated["score"], 1e-9, "the read answers what a calculation would store")
			assert.Equal(t, 1, f.scores.created, "the manager's route stores the score")
			assert.Equal(t, 1, f.agents.updated, "and updates the agent")
			select {
			case e := <-f.events:
				assert.EqualValues(t, domain.WebhookEventTrustScoreChanged, e.Kind)
			case <-time.After(5 * time.Second):
				t.Fatal("the manager's calculation sent no event")
			}
			select {
			case e := <-f.events:
				t.Errorf("the read sent %s", e.Kind)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

// A calculation that fails is answered 500 by both reads, and nothing falls
// back to the calculation that stores.
func TestTrustScoreReadsAnswerAFailedCalculation500(t *testing.T) {
	org, agentID := uuid.New(), uuid.New()
	stored := 0
	h := NewTrustScoreHandlerWithInterfaces(&MockTrustCalculatorServicerImpl{
		GetLatestTrustScoreFunc: func(context.Context, uuid.UUID) (*domain.TrustScore, error) { return nil, nil },
		CalculateFunc:           func(*domain.Agent) (*domain.TrustScore, error) { return nil, errors.New("calculation failed") },
		CalculateTrustScoreFunc: func(context.Context, uuid.UUID) (*domain.TrustScore, error) {
			stored++
			return &domain.TrustScore{Score: 0.5}, nil
		},
	}, &MockAgentServiceImpl{
		GetAgentFunc: func(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
			return &domain.Agent{ID: id, OrganizationID: org}, nil
		},
	}, &MockAuditServiceImpl{})
	app := createTrustScoreTestApp(nil, org, uuid.New())
	app.Get("/agents/:id", h.GetTrustScore)
	app.Get("/agents/:id/breakdown", h.GetTrustScoreBreakdown)
	for _, path := range []string{"/agents/" + agentID.String(), "/agents/" + agentID.String() + "/breakdown"} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, fiber.StatusInternalServerError, resp.StatusCode, path)
	}
	assert.Zero(t, stored)
}
