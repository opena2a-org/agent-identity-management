package main

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// remediationCalls is a remediation store that holds nothing and counts the
// calls made on it: a request that reaches one of the four handlers makes at
// least one.
type remediationCalls struct{ n int }

func (r *remediationCalls) Create(*domain.RemediationRecord) error {
	r.n++
	return nil
}

func (r *remediationCalls) GetByID(id uuid.UUID) (*domain.RemediationRecord, error) {
	r.n++
	return &domain.RemediationRecord{ID: id, Status: domain.RemediationStatusRemediated}, nil
}

func (r *remediationCalls) GetByFindingAndAgent(string, string) (*domain.RemediationRecord, error) {
	r.n++
	return nil, sql.ErrNoRows
}

func (r *remediationCalls) UpdateRemediation(uuid.UUID, string, int) error {
	r.n++
	return errors.New("the store holds no record")
}

func (r *remediationCalls) GetStats() (*domain.RemediationStats, error) {
	r.n++
	return &domain.RemediationStats{}, nil
}

func (r *remediationCalls) ListRecent(int) ([]*domain.RemediationRecord, error) {
	r.n++
	return nil, nil
}

// remediationRoutes are the four routes, each with a request its handler
// accepts and the status it answers over remediationCalls.
var remediationRoutes = []struct {
	method, path, body string
	answered           int
}{
	{fiber.MethodPost, "/api/v1/remediation/track", `{"findingId":"PI-001","source":"hma_scan","agentIdentifier":"a"}`, fiber.StatusCreated},
	{fiber.MethodPost, "/api/v1/remediation/remediated", `{"findingId":"PI-001","agentIdentifier":"a","scanId":"s","rescanScore":90}`, fiber.StatusNotFound},
	{fiber.MethodGet, "/api/v1/remediation/stats", "", fiber.StatusOK},
	{fiber.MethodGet, "/api/v1/remediation/recent", "", fiber.StatusOK},
}

// remediationFixture is the server's route table with the remediation handler
// over a store that counts its calls.
func remediationFixture(t *testing.T) (*roleGateFixture, *remediationCalls) {
	t.Helper()
	store := &remediationCalls{}
	f := newRoleGateFixture(t, &Handlers{
		Remediation: handlers.NewRemediationHandler(application.NewRemediationService(store)),
	})
	return f, store
}

// A request with no credential is refused on each of the four routes as on
// another signed-in group, before the handler runs.
func TestRemediationRoutesRefuseARequestWithNoCredential(t *testing.T) {
	f, store := remediationFixture(t)
	wantStatus, wantBody := f.do(t, fiber.MethodGet, "/api/v1/api-keys/", "", nil)
	require.Equal(t, fiber.StatusUnauthorized, wantStatus, "the neighbouring group's refusal; body: %s", wantBody)

	for _, route := range remediationRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			before := store.n
			status, body := f.do(t, route.method, route.path, route.body, nil)
			assert.Equal(t, wantStatus, status, "body: %s", body)
			assert.Equal(t, wantBody, body)
			assert.Equal(t, before, store.n, "the handler ran")
		})
	}
}

// A bearer token that is neither a session nor an API key is refused too.
func TestRemediationRoutesRefuseAnUnknownCredential(t *testing.T) {
	f, store := remediationFixture(t)
	for _, route := range remediationRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			f.mock.ExpectQuery(`FROM api_keys`).WillReturnError(sql.ErrNoRows)
			status, body := f.do(t, route.method, route.path, route.body, map[string]string{"Authorization": "Bearer no-such-key"})
			assert.Equal(t, fiber.StatusUnauthorized, status, "body: %s", body)
			assert.Zero(t, store.n, "the handler ran")
		})
	}
}

// A signed-in user of any role reaches each handler, and so does an
// organization's valid API key.
func TestRemediationRoutesAdmitAUserAndAnAPIKey(t *testing.T) {
	f, store := remediationFixture(t)
	for _, route := range remediationRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			for _, role := range allUserRoles {
				before := store.n
				status, body := f.sendAs(t, route.method, route.path, route.body, role)
				assert.Equal(t, route.answered, status, "as %s; body: %s", role, body)
				assert.Greater(t, store.n, before, "as %s the handler did not run", role)
			}

			f.mock.ExpectQuery(`FROM api_keys`).WillReturnRows(
				sqlmock.NewRows([]string{"id", "organization_id", "agent_id", "user_id", "name", "is_active", "expires_at", "status",
					"user_status", "user_role", "user_deleted_at"}).
					AddRow(uuid.NewString(), f.org.String(), uuid.NewString(), uuid.NewString(), "a key", true, nil, string(domain.AgentStatusVerified),
						string(domain.UserStatusActive), string(domain.RoleMember), nil))
			f.mock.ExpectExec(`UPDATE api_keys SET last_used_at`).WillReturnResult(sqlmock.NewResult(0, 1))
			before := store.n
			status, body := f.do(t, route.method, route.path, route.body, map[string]string{"X-API-Key": "aim_live_a-key-the-store-holds"})
			assert.Equal(t, route.answered, status, "with an API key; body: %s", body)
			assert.Greater(t, store.n, before, "with an API key the handler did not run")
		})
	}
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

// One client is answered 429 past the general limit in a minute, counted over
// the four routes and with no credential needed to be counted.
func TestRemediationRoutesAreRateLimited(t *testing.T) {
	f, _ := remediationFixture(t)
	general, _ := middleware.RateLimitsInForce()
	client := map[string]string{"X-Real-IP": "198.51.100.37"}
	for i := 0; i < general; i++ {
		route := remediationRoutes[i%len(remediationRoutes)]
		status, body := f.do(t, route.method, route.path, route.body, client)
		require.Equal(t, fiber.StatusUnauthorized, status, "request %d; body: %s", i+1, body)
	}
	for _, route := range remediationRoutes {
		status, _ := f.do(t, route.method, route.path, route.body, client)
		assert.Equal(t, fiber.StatusTooManyRequests, status, "%s %s", route.method, route.path)
	}
}
