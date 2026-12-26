package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// a2aScoreStore is a database that serves every statement of an A2A trust
// score read and computation for a2aAgent, and records those that write.
type a2aScoreStore struct {
	mu     sync.Mutex
	writes []string // distinct statements: one statement is matched more than once
	peers  int      // reads of a2a_peer_trust, which only a computation makes
}

var a2aWriteStatement = regexp.MustCompile(`(?i)^\s*(INSERT|UPDATE|DELETE)\b`)

func (s *a2aScoreStore) sees(statement string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a2aWriteStatement.MatchString(statement) && !slices.Contains(s.writes, statement) {
		s.writes = append(s.writes, statement)
	}
	if strings.Contains(statement, "FROM a2a_peer_trust") {
		s.peers++
	}
}

// newA2AScoreStoreHandler returns a handler over the real service and
// repositories. stored is the a2a_trust_score of the agent's row, nil for a row
// with no score; with no element the agent has no row.
func newA2AScoreStoreHandler(t *testing.T, stored ...any) (*A2AHandler, *a2aScoreStore) {
	t.Helper()
	store := &a2aScoreStore{}
	matcher := sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		err := sqlmock.QueryMatcherRegexp.Match(expected, actual)
		if err == nil {
			store.sees(actual)
		}
		return err
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)

	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		score := sqlmock.NewRows(a2aTrustScoreColumns)
		if len(stored) > 0 {
			score.AddRow(a2aAgent.String(), 4, 3, 5, 2, 0, nil, nil, nil, stored[0], 0.4, 2, 0, 0, at, 7, at, at)
		}
		mock.ExpectQuery(`FROM a2a_trust_scores\s+WHERE agent_id = \$1`).WillReturnRows(score)
	}
	mock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WillReturnRows(a2aAgentRow(a2aCallerOrg, domain.AgentStatusVerified))
	mock.ExpectQuery(`AVG\(peer_trust_score\)`).WillReturnRows(sqlmock.NewRows([]string{"avg"}).AddRow(0.9))
	for i := 0; i < 2; i++ {
		mock.ExpectQuery(`FROM a2a_peer_trust`).WillReturnRows(sqlmock.NewRows([]string{
			"id", "agent_id", "peer_agent_id",
			"tasks_initiated", "tasks_initiated_completed", "tasks_initiated_failed",
			"tasks_received", "tasks_received_completed", "tasks_received_failed",
			"success_rate", "avg_response_time_ms", "p95_response_time_ms",
			"peer_trust_score", "trust_computed_at", "trust_data_points",
			"first_interaction_at", "last_interaction_at", "created_at", "updated_at",
		}).AddRow(uuid.NewString(), a2aPeer.String(), a2aAgent.String(),
			1, 1, 0, 0, 0, 0, 1.0, nil, nil, 0.9, at, 1, at, at, at, at))
	}
	mock.ExpectQuery(`INSERT INTO a2a_trust_scores`).WillReturnRows(sqlmock.NewRows([]string{"created_at", "updated_at"}).AddRow(at, at))
	mock.ExpectExec(`INSERT INTO audit_logs`).WillReturnResult(sqlmock.NewResult(0, 1))

	svc := application.NewA2AService(
		nil, nil, nil,
		repository.NewA2APeerTrustRepository(db),
		nil,
		repository.NewA2ATrustScoreRepository(db),
		nil, nil, nil, nil, nil,
		repository.NewAgentRepository(db),
		nil, nil, nil,
	)
	return &A2AHandler{
		a2aService: svc,
		agentService: &MockAgentServiceImpl{
			GetAgentFunc: func(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
				return &domain.Agent{ID: id, OrganizationID: a2aCallerOrg, Name: "billing-agent"}, nil
			},
		},
		auditService: application.NewAuditService(repository.NewAuditLogRepository(db)),
	}, store
}

// a2aScoreRequest sends one request with the given locals and returns the
// status and the decoded answer.
func a2aScoreRequest(t *testing.T, handle fiber.Handler, method, body string, locals map[string]any) (int, map[string]any) {
	t.Helper()
	app := fiber.New()
	app.Add([]string{method}, "/score/:id", func(c fiber.Ctx) error {
		for key, value := range locals {
			c.Locals(key, value)
		}
		return handle(c)
	})
	req := httptest.NewRequest(method, "/score/"+a2aAgent.String(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	answer := map[string]any{}
	require.NoError(t, json.Unmarshal(raw, &answer), "body: %s", raw)
	return resp.StatusCode, answer
}

// Every route that answers an agent's A2A trust score to a caller who is not a
// manager answers what is stored, and computes and stores nothing.
func TestA2ATrustScoreReadsStoreNothing(t *testing.T) {
	viewer := map[string]any{"organization_id": a2aCallerOrg, "user_id": a2aUser, "role": "viewer"}
	agent := map[string]any{"organization_id": a2aCallerOrg, "agent_id": a2aPeer}
	routes := []struct {
		name, method, body string
		locals             map[string]any
		handle             func(*A2AHandler) fiber.Handler
	}{
		{"GET /a2a/agents/:id/trust-score", "GET", "", viewer,
			func(h *A2AHandler) fiber.Handler { return h.GetA2ATrustScore }},
		{"GET /a2a/trust/:id", "GET", "", viewer,
			func(h *A2AHandler) fiber.Handler { return h.GetTrustScoreAlt }},
		{"POST /a2a/trust/:id/interaction, success", "POST", `{"taskType":"summarize","success":true,"durationMs":120}`, agent,
			func(h *A2AHandler) fiber.Handler { return h.RecordInteraction }},
		{"POST /a2a/trust/:id/interaction, failure", "POST", `{"taskType":"summarize","success":false,"errorReason":"timeout"}`, agent,
			func(h *A2AHandler) fiber.Handler { return h.RecordInteraction }},
	}
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			t.Run("no stored score", func(t *testing.T) {
				h, store := newA2AScoreStoreHandler(t)
				status, answer := a2aScoreRequest(t, route.handle(h), route.method, route.body, route.locals)

				assert.Equal(t, fiber.StatusOK, status)
				assert.Equal(t, a2aAgent.String(), answer["agentId"])
				score, present := answer["a2aTrustScore"]
				assert.True(t, present, "the score is in the answer")
				assert.Nil(t, score, "and it is null")
				assert.Equal(t, domain.A2AScoreUnscored, answer["scoreStatus"])
				for _, member := range []string{"totalTasksAsClient", "totalTasksAsRemote", "tasksCompleted", "tasksFailed",
					"tasksCancelled", "uniquePeersCount", "positiveFeedbackCount", "negativeFeedbackCount", "dataPoints"} {
					assert.EqualValues(t, 0, answer[member], member)
				}
				for _, member := range []string{"createdAt", "updatedAt"} {
					value, present := answer[member]
					assert.True(t, present, member)
					assert.Nil(t, value, "%s: there is no row to give a time", member)
				}
				assert.Empty(t, store.writes)
				assert.Zero(t, store.peers, "nothing is computed")
			})
			for name, stored := range map[string]any{"stored score of zero": 0.0, "stored score": 0.62, "stored row with no score": nil} {
				t.Run(name, func(t *testing.T) {
					h, store := newA2AScoreStoreHandler(t, stored)
					status, answer := a2aScoreRequest(t, route.handle(h), route.method, route.body, route.locals)

					scoreStatus := domain.A2AScoreMeasured
					if stored == nil {
						scoreStatus = domain.A2AScoreUnscored
					}
					assert.Equal(t, fiber.StatusOK, status)
					assert.Equal(t, map[string]any{
						"agentId": a2aAgent.String(), "a2aTrustScore": stored, "scoreStatus": scoreStatus,
						"totalTasksAsClient": 4.0, "totalTasksAsRemote": 3.0,
						"tasksCompleted": 5.0, "tasksFailed": 2.0, "tasksCancelled": 0.0,
						"peerTrustAverage": 0.4, "uniquePeersCount": 2.0,
						"positiveFeedbackCount": 0.0, "negativeFeedbackCount": 0.0, "dataPoints": 7.0,
						"computedAt": "2026-10-01T12:00:00Z", "createdAt": "2026-10-01T12:00:00Z", "updatedAt": "2026-10-01T12:00:00Z",
					}, answer, "the stored row is answered as it is")
					assert.Empty(t, store.writes)
					assert.Zero(t, store.peers, "nothing is computed")
				})
			}
		})
	}
}

// The manager's route computes and stores the score. It also shows that the
// store above records a write.
func TestComputeA2ATrustScoreStillStores(t *testing.T) {
	h, store := newA2AScoreStoreHandler(t)
	status, answer := a2aScoreRequest(t, h.ComputeA2ATrustScore, "POST", "",
		map[string]any{"organization_id": a2aCallerOrg, "user_id": a2aUser, "role": "manager"})

	assert.Equal(t, fiber.StatusOK, status)
	assert.Equal(t, a2aAgent.String(), answer["agentId"])
	require.Len(t, store.writes, 2)
	assert.Contains(t, store.writes[0], "INSERT INTO a2a_trust_scores")
	assert.Contains(t, store.writes[1], "INSERT INTO audit_logs")
}
