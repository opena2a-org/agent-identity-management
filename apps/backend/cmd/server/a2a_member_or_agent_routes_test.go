package main

import (
	"database/sql"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// The A2A writes a user makes for an agent of the organization need member or
// above. These tests send a user's token through the server's route table
// (mountAPIRoutes), its authentication and its role middleware to the real
// A2A handler. Each request is one the handler answers 400 from the request
// alone, before it reaches a service, so the handler's 400 shows the request
// was admitted and the middleware's 403 shows it was refused.

type a2aGatedRoute struct {
	method, route string
	// target is the path sent; body is a request the handler refuses with 400
	// without reading a store.
	target, body string
}

func a2aMemberOrAgentRoutes() []a2aGatedRoute {
	agent, task := uuid.NewString(), uuid.NewString()
	return []a2aGatedRoute{
		{fiber.MethodPost, "/api/v1/a2a/sign", "/api/v1/a2a/sign", `{}`},
		{fiber.MethodPost, "/api/v1/a2a/agents/:id/sign", "/api/v1/a2a/agents/" + agent + "/sign", `{"method": `},
		{fiber.MethodPost, "/api/v1/a2a/skills", "/api/v1/a2a/skills", `{}`},
		{fiber.MethodPost, "/api/v1/a2a/attestations", "/api/v1/a2a/attestations", `{}`},
		{fiber.MethodPost, "/api/v1/a2a/security/check", "/api/v1/a2a/security/check", `{}`},
		{fiber.MethodPost, "/api/v1/a2a/tasks", "/api/v1/a2a/tasks", `{}`},
		{fiber.MethodPut, "/api/v1/a2a/tasks/:id/state", "/api/v1/a2a/tasks/" + task + "/state", `{"state":"no-such-state"}`},
		{fiber.MethodPost, "/api/v1/a2a/consent", "/api/v1/a2a/consent", `{"userId": `},
		{fiber.MethodPost, "/api/v1/a2a/consent/:id/revoke", "/api/v1/a2a/consent/not-a-uuid/revoke", `{}`},
		{fiber.MethodPost, "/api/v1/a2a/cards", "/api/v1/a2a/cards", `{"agentId":"not-a-uuid"}`},
		{fiber.MethodPut, "/api/v1/a2a/cards/:id", "/api/v1/a2a/cards/not-a-uuid", `{}`},
		{fiber.MethodPost, "/api/v1/a2a/cards/:id/attestation", "/api/v1/a2a/cards/not-a-uuid/attestation", `{}`},
		{fiber.MethodDelete, "/api/v1/a2a/skills/:id", "/api/v1/a2a/skills/\xff", ``},
	}
}

type a2aGateFixture struct {
	app    *fiber.App
	jwt    *auth.JWTService
	mock   sqlmock.Sqlmock
	org    uuid.UUID
	client int
}

func newA2AGateFixture(t *testing.T) *a2aGateFixture {
	t.Helper()
	withEnvironment(t, "", false)
	t.Setenv("JWT_SECRET", "a2a-role-gate-test-secret-of-at-least-32-chars")
	t.Setenv("TRUSTED_PROXIES", "0.0.0.0")

	// The /a2a group looks a bearer token up as an API key before
	// AuthMiddleware reads it as a JWT; send answers that lookup with no row.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	f := &a2aGateFixture{jwt: auth.NewJWTService(), mock: mock, org: uuid.New()}
	// The handler holds no service: a request that got past its own 400 would
	// panic, and the recovery middleware would answer 500.
	h := &Handlers{A2A: handlers.NewA2AHandler(nil, nil, nil)}
	f.app = fiber.New(fiber.Config{ErrorHandler: customErrorHandler})
	f.app.Use(middleware.RecoveryMiddleware())
	mountAPIRoutes(f.app, h, &Services{Secrets: &application.SecretsService{}}, f.jwt, nil, db)
	return f
}

// send sends one request as a user of the fixture's organization with role,
// from its own client address.
func (f *a2aGateFixture) send(t *testing.T, route a2aGatedRoute, role domain.UserRole) (int, string) {
	t.Helper()
	token, err := f.jwt.GenerateAccessToken(uuid.NewString(), f.org.String(), string(role)+"@example.com", string(role))
	require.NoError(t, err)

	f.client++
	req := httptest.NewRequest(route.method, route.target, strings.NewReader(route.body))
	req.Header.Set("X-Real-IP", fmt.Sprintf("192.0.2.%d", f.client))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	f.mock.ExpectQuery(`FROM api_keys`).WillReturnError(sql.ErrNoRows)

	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

func TestA2AWritesForAnAgentRefuseAViewer(t *testing.T) {
	f := newA2AGateFixture(t)
	for _, route := range a2aMemberOrAgentRoutes() {
		t.Run(route.method+" "+route.route, func(t *testing.T) {
			status, body := f.send(t, route, domain.RoleViewer)
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Contains(t, body, "Member access required", "the role middleware refused it, not the handler")
		})
	}
}

func TestA2AWritesForAnAgentAdmitAMemberOrAbove(t *testing.T) {
	f := newA2AGateFixture(t)
	for _, route := range a2aMemberOrAgentRoutes() {
		for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleManager, domain.RoleAdmin} {
			t.Run(route.method+" "+route.route+" as "+string(role), func(t *testing.T) {
				status, body := f.send(t, route, role)
				assert.Equal(t, fiber.StatusBadRequest, status, "the handler answers its own 400; body: %s", body)
				assert.NotContains(t, body, "Member access required")
			})
		}
	}
}

// The route table mounts the gate on exactly these routes: main.go is read
// for each registration, so a route that loses the gate, or gains a wider one,
// is named here.
func TestA2AWritesForAnAgentCarryMemberOrAgentMiddlewareInTheRouteTable(t *testing.T) {
	mainSrc := aim03ReadRepoFile(t, "apps/backend/cmd/server/main.go")
	for _, registration := range []string{
		`a2aBound.Post("/agents/:id/sign", middleware.MemberOrAgentMiddleware(), h.A2A.SignRequest)`,
		`a2a.Post("/sign", middleware.MemberOrAgentMiddleware(), h.A2A.SignRequestAlt)`,
		`a2a.Post("/skills", middleware.MemberOrAgentMiddleware(), h.A2A.RegisterSkill)`,
		`a2a.Post("/attestations", middleware.MemberOrAgentMiddleware(), h.A2A.AttestSkill)`,
		`a2a.Post("/security/check", middleware.MemberOrAgentMiddleware(), h.A2A.CheckSecurity)`,
		`a2a.Post("/tasks", middleware.MemberOrAgentMiddleware(), h.A2A.LogTask)`,
		`a2a.Put("/tasks/:id/state", middleware.MemberOrAgentMiddleware(), h.A2A.UpdateTaskState)`,
		`a2a.Post("/consent", middleware.MemberOrAgentMiddleware(), h.A2A.RecordConsent)`,
		`a2a.Post("/consent/:id/revoke", middleware.MemberOrAgentMiddleware(), h.A2A.RevokeConsent)`,
		`a2a.Post("/cards", middleware.MemberOrAgentMiddleware(), h.A2A.RegisterAgentCardAlt)`,
		`a2aBound.Put("/cards/:id", middleware.MemberOrAgentMiddleware(), h.A2A.UpdateAgentCard)`,
		`a2aBound.Post("/cards/:id/attestation", middleware.MemberOrAgentMiddleware(), h.A2A.RefreshCardAttestation)`,
		`a2a.Delete("/skills/:id", middleware.MemberOrAgentMiddleware(), h.A2A.DeleteSkill)`,
	} {
		assert.Contains(t, mainSrc, registration)
	}
	// The gates that were stricter stay as they were.
	for _, registration := range []string{
		`a2aBound.Post("/agents/:id/card", middleware.MemberMiddleware(), h.A2A.RegisterAgentCard)`,
		`a2aBound.Post("/agents/:id/card/refresh", middleware.MemberMiddleware(), h.A2A.RefreshCardAttestation)`,
		`a2aBound.Post("/agents/:id/trust-score/compute", middleware.ManagerMiddleware(), h.A2A.ComputeA2ATrustScore)`,
		`a2a.Put("/security/settings", middleware.ManagerMiddleware(), h.A2A.UpdateSecuritySettings)`,
		`a2a.Post("/delegations", middleware.ManagerMiddleware(), h.A2ADelegation.CreateDelegation)`,
		`a2a.Post("/delegations/:id/revoke", middleware.ManagerMiddleware(), h.A2ADelegation.RevokeDelegation)`,
	} {
		assert.Contains(t, mainSrc, registration)
	}
}
