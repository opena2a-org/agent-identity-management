package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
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

// A viewer reads an organization and changes nothing in it. These tests send
// a user's token through the server's route table (mountAPIRoutes), its
// authentication and its role middleware. The handlers behind the table hold
// no service, so a request that reaches one is answered by the handler's own
// check of the request (a 400) or, past that, by the recovery middleware (a
// 500); a request the role middleware refuses is answered 403 with the
// middleware's text.

const (
	memberRefusal  = "Member access required"
	managerRefusal = "Manager or admin access required"
)

// roleGateClients numbers the client address of every request these tests
// send, so no two share a rate limiter bucket.
var roleGateClients atomic.Int64

type roleGateFixture struct {
	app  *fiber.App
	jwt  *auth.JWTService
	mock sqlmock.Sqlmock
	org  uuid.UUID
}

// newRoleGateFixture mounts the server's route table over h. A nil h mounts
// handlers that hold no service at all.
func newRoleGateFixture(t *testing.T, h *Handlers) *roleGateFixture {
	t.Helper()
	withEnvironment(t, "", false)
	t.Setenv("JWT_SECRET", "role-gate-test-secret-of-at-least-32-characters")
	t.Setenv("TRUSTED_PROXIES", "0.0.0.0")

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	if h == nil {
		h = &Handlers{}
	}
	if h.PAM == nil {
		// The PAM routes are mounted only when the server has a PAM handler.
		h.PAM = &handlers.PAMHandler{}
	}
	f := &roleGateFixture{jwt: auth.NewJWTService(), mock: mock, org: uuid.New()}
	f.app = fiber.New(fiber.Config{ErrorHandler: customErrorHandler})
	f.app.Use(middleware.RecoveryMiddleware())
	mountAPIRoutes(f.app, h, &Services{Secrets: &application.SecretsService{}}, f.jwt, nil, db)
	return f
}

// do sends req from its own client address and returns the status and body.
func (f *roleGateFixture) do(t *testing.T, method, target, body string, headers map[string]string) (int, string) {
	t.Helper()
	n := roleGateClients.Add(1)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("X-Real-IP", fmt.Sprintf("198.18.%d.%d", n/250, n%250+1))
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

// sendAs sends one request as a user of the fixture's organization with role.
func (f *roleGateFixture) sendAs(t *testing.T, method, target, body string, role domain.UserRole) (int, string) {
	t.Helper()
	token, err := f.jwt.GenerateAccessToken(uuid.NewString(), f.org.String(), string(role)+"@example.com", string(role))
	require.NoError(t, err)
	// The /agents and /a2a groups look a bearer token up as an API key before
	// AuthMiddleware reads it as a JWT; this answers that lookup with no row.
	f.mock.ExpectQuery(`FROM api_keys`).WillReturnError(sql.ErrNoRows)
	return f.do(t, method, target, body, map[string]string{"Authorization": "Bearer " + token})
}

// roleGatedRoute is one route a viewer must not reach.
type roleGatedRoute struct {
	method, route string
	// target is the path sent and body the request body: a request the
	// handler answers from the request alone when it is reached.
	target, body string
	// refusal is the role middleware's text for a caller below the gate.
	refusal string
	// admitted is the status the handler answers the lowest admitted role.
	admitted int
}

var allUserRoles = []domain.UserRole{domain.RoleViewer, domain.RoleMember, domain.RoleManager, domain.RoleAdmin}

// memberGatedRoutes are the routes this change put behind member or above for
// a user. On each the handler refuses the request sent here with its own 400.
func memberGatedRoutes() []roleGatedRoute {
	id := uuid.NewString()
	bad := fiber.StatusBadRequest
	return []roleGatedRoute{
		// The agent runtime routes: bound to the agent, member or above for a user.
		{fiber.MethodPost, "/api/v1/agents/:id/verify-capability", "/api/v1/agents/not-a-uuid/verify-capability", `{}`, memberRefusal, bad},
		{fiber.MethodPost, "/api/v1/agents/:id/log-capability/:audit_id", "/api/v1/agents/not-a-uuid/log-capability/" + id, `{}`, memberRefusal, bad},
		{fiber.MethodPost, "/api/v1/agents/:id/authorize", "/api/v1/agents/not-a-uuid/authorize", `{}`, memberRefusal, bad},
		// Registration: the response carries the new agent's private key.
		{fiber.MethodPost, "/api/v1/public/agents/register", "/api/v1/public/agents/register", `{"name": `, memberRefusal, bad},
		// The SDK-API and detection routes that are not an agent's own report.
		{fiber.MethodPost, "/api/v1/sdk-api/agents/:id/capabilities/register", "/api/v1/sdk-api/agents/not-a-uuid/capabilities/register", `{}`, memberRefusal, bad},
		{fiber.MethodPost, "/api/v1/sdk-api/agents/:id/capability-requests", "/api/v1/sdk-api/agents/not-a-uuid/capability-requests", `{"capabilityType": `, memberRefusal, bad},
		{fiber.MethodPost, "/api/v1/sdk-api/agents/:id/mcp-servers", "/api/v1/sdk-api/agents/" + id + "/mcp-servers", `{"name": `, memberRefusal, bad},
		{fiber.MethodPost, "/api/v1/sdk-api/verifications/:id/execution-status", "/api/v1/sdk-api/verifications/not-a-uuid/execution-status", `{}`, memberRefusal, fiber.StatusNotFound},
		{fiber.MethodPost, "/api/v1/detection/agents/:id/capabilities/report", "/api/v1/detection/agents/not-a-uuid/capabilities/report", `{}`, memberRefusal, bad},
		// The three routes whose neighbours were gated and they were not.
		{fiber.MethodPost, "/api/v1/mcp-servers/:id/verify-capability", "/api/v1/mcp-servers/not-a-uuid/verify-capability", `{}`, memberRefusal, bad},
		{fiber.MethodPost, "/api/v1/trust-score/agents/:id/feedback", "/api/v1/trust-score/agents/not-a-uuid/feedback", `{}`, memberRefusal, bad},
		{fiber.MethodPost, "/api/v1/webhooks/:id/test", "/api/v1/webhooks/not-a-uuid/test", `{}`, memberRefusal, bad},
	}
}

// Each route refuses a viewer at the role middleware and passes a member, a
// manager and an admin to its handler.
func TestRoutesThatChangeAnAgentRefuseAViewerAndAdmitAMember(t *testing.T) {
	f := newRoleGateFixture(t, nil)
	for _, route := range memberGatedRoutes() {
		t.Run(route.method+" "+route.route, func(t *testing.T) {
			status, body := f.sendAs(t, route.method, route.target, route.body, domain.RoleViewer)
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Contains(t, body, route.refusal, "the role middleware refused it, not the handler")

			for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleManager, domain.RoleAdmin} {
				status, body := f.sendAs(t, route.method, route.target, route.body, role)
				assert.Equal(t, route.admitted, status, "as %s the handler answers its own refusal of the request; body: %s", role, body)
				assert.NotContains(t, body, memberRefusal, "as %s", role)
			}
		})
	}
}

// POST /sdk-api/verifications/:id/result is withdrawn: its handler answers 403
// to every caller. A viewer is now refused by the role middleware before it,
// and a member still gets the handler's answer.
func TestTheWithdrawnVerificationResultRouteRefusesAViewerAtTheGate(t *testing.T) {
	f := newRoleGateFixture(t, &Handlers{Verification: &handlers.VerificationHandler{}})
	target := "/api/v1/sdk-api/verifications/" + uuid.NewString() + "/result"

	status, body := f.sendAs(t, fiber.MethodPost, target, `{}`, domain.RoleViewer)
	assert.Equal(t, fiber.StatusForbidden, status)
	assert.Contains(t, body, memberRefusal)

	status, body = f.sendAs(t, fiber.MethodPost, target, `{}`, domain.RoleMember)
	assert.Equal(t, fiber.StatusForbidden, status, "the handler refuses every caller")
	assert.NotContains(t, body, memberRefusal, "the handler answered, not the role middleware; body: %s", body)
}

// POST /sdk-api/agents/:id/capabilities grants a capability. It is the handler
// of POST /agents/:id/capabilities, which needs manager, mounted a second time;
// it had no role middleware, so a viewer's token granted a capability.
func TestSDKAPIGrantCapabilityNeedsAManager(t *testing.T) {
	f := newRoleGateFixture(t, nil)
	target := "/api/v1/sdk-api/agents/not-a-uuid/capabilities"
	for _, role := range []domain.UserRole{domain.RoleViewer, domain.RoleMember} {
		t.Run("refuses a "+string(role), func(t *testing.T) {
			status, body := f.sendAs(t, fiber.MethodPost, target, `{}`, role)
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Contains(t, body, managerRefusal)
		})
	}
	for _, role := range []domain.UserRole{domain.RoleManager, domain.RoleAdmin} {
		t.Run("admits a "+string(role), func(t *testing.T) {
			status, body := f.sendAs(t, fiber.MethodPost, target, `{}`, role)
			assert.Equal(t, fiber.StatusBadRequest, status, "the handler answers its own 400; body: %s", body)
			assert.Contains(t, body, "Invalid agent ID")
		})
	}

	// The dashboard's mount of the same handler has the same gate.
	mainSrc := aim03ReadRepoFile(t, "apps/backend/cmd/server/main.go")
	assert.Contains(t, mainSrc, `agentsHeld.Post("/:id/capabilities", middleware.ManagerMiddleware(), h.Capability.GrantCapability)`)
}

// selfReportRoutes are the routes on which an agent reports on itself. The
// SDK-API and detection groups admitted a user token of any role to them, so
// a viewer recorded liveness, isolation posture, detections and MCP use for
// any agent of the organization.
func selfReportRoutes() []string {
	return []string{
		"/api/v1/sdk-api/agents/:id/heartbeat",
		"/api/v1/sdk-api/agents/:id/isolation-attestation",
		"/api/v1/sdk-api/agents/:id/isolation",
		"/api/v1/sdk-api/agents/:id/detection/report",
		"/api/v1/sdk-api/agents/:id/mcp-usage-report",
		"/api/v1/sdk-api/agents/:id/mcp-connections",
		"/api/v1/detection/agents/:id/report",
	}
}

func TestAgentSelfReportRoutesRefuseAUserTokenOfAnyRole(t *testing.T) {
	f := newRoleGateFixture(t, nil)
	for _, route := range selfReportRoutes() {
		for _, role := range allUserRoles {
			t.Run("POST "+route+" as "+string(role), func(t *testing.T) {
				target := strings.ReplaceAll(route, ":id", uuid.NewString())
				status, body := f.sendAs(t, fiber.MethodPost, target, `{}`, role)
				assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
				assert.Contains(t, body, middleware.AgentSelfReportRefusalMessage)
			})
		}
	}
}

// The SDK-API table declares, for every grouped route that writes, what it
// asks of a user token, and declares the self-report routes refused. An agent
// principal passes every gate: TestSDKAPIAgentRoutesBindTheAuthenticatedAgent
// sends an agent's own ID to each of these routes through the same table.
func TestSDKAPITableDeclaresAUserGateOnEveryWrite(t *testing.T) {
	table := sdkAPIRouteTable(sdkAPITestHandlers(func(c fiber.Ctx) error { return nil }))
	refused := map[string]bool{}
	for _, route := range selfReportRoutes() {
		refused[route] = true
	}
	var writes, selfReports int
	for _, route := range table {
		if route.Bare || route.Method == fiber.MethodGet {
			assert.Equal(t, sdkAPIUserAnyRole, route.User, "%s %s", route.Method, route.FullPath())
			continue
		}
		writes++
		assert.NotEqual(t, sdkAPIUserAnyRole, route.User, "%s %s writes and declares no user gate", route.Method, route.FullPath())
		if refused[route.FullPath()] {
			selfReports++
			assert.Equal(t, sdkAPIUserRefused, route.User, "%s is an agent's own report", route.FullPath())
		} else {
			assert.NotEqual(t, sdkAPIUserRefused, route.User, "%s is not listed as a self-report route", route.FullPath())
		}
	}
	assert.Positive(t, writes)
	assert.Equal(t, len(selfReportRoutes())-1, selfReports, "every self-report route but the detection group's is in the table")

	// A grouped write with no gate stops the boot, as an unbound agent
	// parameter does.
	assert.PanicsWithValue(t,
		"registerSDKAPIRoutes: POST /api/v1/sdk-api/agents/:id/notes writes but declares no User gate; a viewer's token would reach it",
		func() {
			mountSDKAPIRoutes(fiber.New(), sdkAPIDeps{}, []sdkAPIRoute{{
				Method: fiber.MethodPost, Path: "/agents/:id/notes", AgentParam: "id",
				Handler: func(c fiber.Ctx) error { return nil },
			}})
		})
	assert.Panics(t, func() {
		mountSDKAPIRoutes(fiber.New(), sdkAPIDeps{}, []sdkAPIRoute{{
			Method: fiber.MethodPost, Path: "/verifications", Bare: true, User: sdkAPIUserMember,
			Handler: func(c fiber.Ctx) error { return nil },
		}})
	}, "a bare route has no role to gate on")
}

// POST /public/agents/register answers the new agent's private key. It took a
// user token and read no role, so a viewer minted an agent credential. The
// gate refuses the viewer and leaves a caller with no token to the handler,
// whose 401 says which credential the route takes.
func TestPublicAgentRegistrationRefusesAViewerAndStillAnswersACallerWithNoToken(t *testing.T) {
	f := newRoleGateFixture(t, nil)
	const target = "/api/v1/public/agents/register"
	registration := `{"name":"minted","displayName":"Minted","description":"by a viewer","agentType":"custom"}`

	status, body := f.sendAs(t, fiber.MethodPost, target, registration, domain.RoleViewer)
	assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
	assert.Contains(t, body, memberRefusal)
	assert.NotContains(t, body, "privateKey")

	status, body = f.do(t, fiber.MethodPost, target, registration, nil)
	assert.Equal(t, fiber.StatusUnauthorized, status, "body: %s", body)
	assert.Contains(t, body, "Send a signed-in user's access token", "the handler's 401 names the credential the route takes")
}

// runtimeAgents stands in for the agent service behind the three runtime
// routes. Its VerifyCapability does what the service does for a capability
// the agent does not hold: it records a violation against the agent it is
// given and lowers that agent's trust score. It then fails, so the handler
// answers at once.
type runtimeAgents struct {
	handlers.AgentServicer
	org        uuid.UUID
	trust      map[uuid.UUID]float64
	violations map[uuid.UUID]int
	logged     map[uuid.UUID]int
}

func (s *runtimeAgents) GetAgent(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
	if _, ok := s.trust[id]; !ok {
		return nil, errors.New("agent not found")
	}
	return &domain.Agent{ID: id, OrganizationID: s.org}, nil
}

func (s *runtimeAgents) VerifyCapability(_ context.Context, id uuid.UUID, _, _ string, _ map[string]interface{}, _ string) (bool, string, uuid.UUID, error) {
	s.violations[id]++
	s.trust[id] -= 2
	return false, "", uuid.Nil, errors.New("stop here")
}

func (s *runtimeAgents) LogCapabilityResult(_ context.Context, id, _ uuid.UUID, _ bool, _ string, _ map[string]interface{}) error {
	s.logged[id]++
	return errors.New("stop here")
}

// runtimeAgentRepo is the agent lookup of the authorize handler.
type runtimeAgentRepo struct {
	domain.AgentRepository
	agents *runtimeAgents
}

func (r runtimeAgentRepo) GetByID(id uuid.UUID) (*domain.Agent, error) {
	return r.agents.GetAgent(context.Background(), id)
}

type countingFGA struct{ decided map[uuid.UUID]int }

func (f *countingFGA) Authorize(_ context.Context, req *application.FGARequest) (*application.FGAResult, error) {
	f.decided[req.AgentID]++
	return nil, errors.New("stop here")
}

// An agent credential reaches POST /agents/:id/verify-capability,
// /agents/:id/log-capability/:audit_id and /agents/:id/authorize for its own
// ID only. The routes were held: an agent named a sibling, and a denied
// verify-capability wrote a violation against the sibling and lowered its
// trust score. The caller here authenticates with an API key through the
// group's own middleware, as an agent of the organization does.
func TestAgentRuntimeRoutesRefuseASiblingAgentAndLeaveItsTrustScore(t *testing.T) {
	org, self, sibling := uuid.New(), uuid.New(), uuid.New()
	agents := &runtimeAgents{
		org:        org,
		trust:      map[uuid.UUID]float64{self: 80, sibling: 80},
		violations: map[uuid.UUID]int{},
		logged:     map[uuid.UUID]int{},
	}
	fga := &countingFGA{decided: map[uuid.UUID]int{}}
	f := newRoleGateFixture(t, &Handlers{
		Agent:     handlers.NewAgentHandlerWithInterfaces(agents, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil),
		Authorize: handlers.NewAuthorizeHandlerWithInterface(fga, runtimeAgentRepo{agents: agents}),
	})

	// asSelf sends one request with self's API key.
	asSelf := func(t *testing.T, target, body string) (int, string) {
		t.Helper()
		f.mock.ExpectQuery(`FROM api_keys`).WillReturnRows(sqlmock.NewRows(
			[]string{"id", "organization_id", "agent_id", "user_id", "name", "is_active", "expires_at", "status",
				"user_status", "user_role", "user_deleted_at"},
		).AddRow(uuid.NewString(), org.String(), self.String(), uuid.NewString(), "runtime", true, nil, string(domain.AgentStatusVerified),
			string(domain.UserStatusActive), string(domain.RoleMember), nil))
		f.mock.ExpectExec(`UPDATE api_keys SET last_used_at`).WillReturnResult(sqlmock.NewResult(0, 1))
		return f.do(t, fiber.MethodPost, target, body, map[string]string{"X-API-Key": "aim_test_runtime_key"})
	}

	audit := uuid.NewString()
	routes := []struct {
		name, path, body string
		// reached reports how many times the handler acted on agent id.
		reached func(id uuid.UUID) int
	}{
		{"verify-capability", "/api/v1/agents/%s/verify-capability", `{"capability":"db:write","resource":"users"}`,
			func(id uuid.UUID) int { return agents.violations[id] }},
		{"log-capability", "/api/v1/agents/%s/log-capability/" + audit, `{"success":true}`,
			func(id uuid.UUID) int { return agents.logged[id] }},
		{"authorize", "/api/v1/agents/%s/authorize", `{"capability":"db:write"}`,
			func(id uuid.UUID) int { return fga.decided[id] }},
	}
	for _, route := range routes {
		t.Run(route.name+" naming a sibling", func(t *testing.T) {
			status, body := asSelf(t, fmt.Sprintf(route.path, sibling), route.body)
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Contains(t, body, `"reasonCode":"`+middleware.AgentPathMismatchReasonCode+`"`)
			assert.Zero(t, route.reached(sibling), "the handler must not act on the sibling")

			unknown, unknownBody := asSelf(t, fmt.Sprintf(route.path, uuid.New()), route.body)
			assert.Equal(t, status, unknown)
			assert.Equal(t, body, unknownBody, "a sibling's ID and an ID that names nothing get the same answer")
		})
	}
	assert.Equal(t, 80.0, agents.trust[sibling], "the sibling's trust score is unchanged")
	assert.Zero(t, agents.violations[sibling], "no violation is recorded against the sibling")

	// The same requests naming the caller reach the handlers, so the refusals
	// above are the binding's and not the fixture's.
	for _, route := range routes {
		t.Run(route.name+" naming itself", func(t *testing.T) {
			status, body := asSelf(t, fmt.Sprintf(route.path, self), route.body)
			assert.NotEqual(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Equal(t, 1, route.reached(self), "the handler acts on the agent's own ID")
		})
	}
	assert.Equal(t, 78.0, agents.trust[self], "the agent's own denied verification lowers its own score")
	assert.Equal(t, 80.0, agents.trust[sibling])
	assert.NoError(t, f.mock.ExpectationsWereMet(), "every request authenticated with the API key")
}

// viewerReachable lists every POST, PUT, PATCH and DELETE route under /api/v1
// whose handler a viewer's token still reaches, with the reason it does.
// TestNoWriteRouteIsReachedByAViewerUnlessListed fails for a route a viewer
// reaches that is not here, and for a route here that a viewer no longer
// reaches, so the list is exactly what is open today.
//
// A reason that starts "ungated:" is a route with no role check anywhere, left
// as it was found; the others say what stands in for one.
var viewerReachable = map[string]string{
	// No sign-in: the request carries its own evidence and a token of any
	// role, or none, changes nothing.
	"POST /api/v1/public/register":                      "no sign-in: self-registration of a new user",
	"POST /api/v1/public/login":                         "no sign-in: the email and password in the body are the credential",
	"POST /api/v1/public/change-password":               "no sign-in: the email and old password in the body are the credential",
	"POST /api/v1/public/forgot-password":               "no sign-in: asks for a reset mail for the address in the body",
	"POST /api/v1/public/reset-password":                "no sign-in: the reset token in the body is the credential",
	"POST /api/v1/public/request-access":                "no sign-in: files an access request an admin decides",
	"POST /api/v1/auth/login/local":                     "no sign-in: the email and password in the body are the credential",
	"POST /api/v1/auth/logout":                          "no sign-in mounted: ends the session of the tokens the request carries",
	"POST /api/v1/auth/refresh":                         "no sign-in: the refresh token in the body is the credential, and the new pair has its role",
	"POST /api/v1/auth/oidc/:organizationId/login":      "no sign-in: starts a sign-in at the organization's OIDC provider",
	"POST /api/v1/auth/oidc/callback":                   "no sign-in: the provider's code and the sealed flow are the credential",
	"POST /api/v1/oauth/token":                          "no sign-in: the grant in the body (an agent's signed assertion) is the credential",
	"POST /api/v1/oauth/device/code":                    "no sign-in: starts a device login that a signed-in user must approve",
	"POST /api/v1/oauth/device/token":                   "no sign-in: the device code in the body is the credential",
	"POST /api/v1/onboarding/bootstrap-tokens/exchange": "no sign-in: the bootstrap token in the body, minted by a member, is the credential",
	"POST /api/v1/workload/enroll":                      "no sign-in: the platform's signed token, checked against a stored enrolment rule, is the credential",
	"POST /api/v1/machines/enroll":                      "no sign-in: the organization's enrolment token in the body, minted by an administrator, is the credential",
	"POST /api/v1/machines/scan-policy":                 "no sign-in: the enrolled machine's signature in the body is the credential, and it reads only its own organization's policy",
	"POST /api/v1/remediation/track":                    "no sign-in: public report intake from the scanners, rate limited",
	"POST /api/v1/remediation/remediated":               "no sign-in: public report intake from the scanners, rate limited",
	"POST /api/v1/a2a/verify":                           "no sign-in: the receiver of an A2A request verifies its signature with no credentials of its own",
	"PUT /api/v1/a2a/verify":                            "answers 405 to every caller: the path takes POST only",
	"PATCH /api/v1/a2a/verify":                          "answers 405 to every caller: the path takes POST only",
	"DELETE /api/v1/a2a/verify":                         "answers 405 to every caller: the path takes POST only",
	"POST /api/v1/sdk-api/verifications":                "bare mount, no user authentication: the handler verifies the agent's Ed25519 signature over the request (routes_gate_test.go)",

	// The caller acts on its own account or session; a viewer has one too.
	"POST /api/v1/auth/change-password":           "own account: a user changes their own password",
	"POST /api/v1/auth/reauth":                    "own session: the user's password again, rotating their own token pair",
	"POST /api/v1/auth/delete-account":            "own account: a user asks for the deletion of their own account",
	"POST /api/v1/auth/sdk/recover":               "own credential: the handler mints only for the owner of the revoked SDK token",
	"POST /api/v1/users/me/sdk-tokens/:id/revoke": "own credential: a user revokes their own SDK token",
	"POST /api/v1/users/me/sdk-tokens/revoke-all": "own credential: a user revokes their own SDK tokens",
	"POST /api/v1/oauth/device/approve":           "own session: a user approves a CLI login as themselves; the token it yields has their role",
	"POST /api/v1/onboarding/events":              "own telemetry: the dashboard reports the caller's onboarding step",

	// A POST that reads.
	"POST /api/v1/agents/bulk-status":        "reads: status lookup for a list of agent IDs, POST for the body",
	"POST /api/v1/a2a/delegations/verify":    "reads: verifies a delegation chain and writes nothing",
	"POST /api/v1/a2a/discovery/route":       "reads: GET /a2a/route with the query in a body",
	"POST /api/v1/a2a/discovery/capable":     "reads: GET /a2a/capable-of with the query in a body",
	"POST /api/v1/a2a/trust/:id/interaction": "reads: answers an agent principal the stored A2A trust score of an agent of its organization, as GET /a2a/trust/:id does, and stores nothing; a user's token is answered 401",
	"POST /api/v1/a2a/policies/evaluate":     "reads: evaluates the organization's A2A policies for a described request and stores no decision",

	// The handler refuses, behind the stand-in.
	"PUT /api/v1/a2a/trust/:id":    "the handler answers 405 to every caller: the A2A trust score has no write",
	"POST /api/v1/secrets/resolve": "the group mounts agent authentication only, and the handler answers 401 without an agent principal",
	"POST /api/v1/verifications/":  "the handler verifies an agent's Ed25519 signature over the request against its registered key; the user's token only passes the group",
	"POST /api/v1/mcp-servers/:id/attest": "the handler records an attestation only under the attesting agent's signature over the challenge; " +
		"a user token passes AuthMiddlewareUnlessAgentSigned and no role is read",

	// The key-possession exchange a relying party runs (public behaviour, left as it was found).
	"POST /api/v1/agents/:id/challenge":        "ungated: any signed-in user of the organization asks for a five-minute challenge for one of its agents; it stores that one challenge and changes nothing on the agent",
	"POST /api/v1/agents/:id/challenge/verify": "ungated by role: the handler accepts only a transcript signed by the agent's registered key over a stored challenge, uses that challenge once and changes nothing on the agent",
}

// viewerReachedStatus is what the stand-in for every route's handler answers
// in TestNoWriteRouteIsReachedByAViewerUnlessListed.
const viewerReachedStatus = fiber.StatusTeapot

// TestNoWriteRouteIsReachedByAViewerUnlessListed walks the routes the server
// registers and sends each POST, PUT, PATCH and DELETE under /api/v1 a
// viewer's token. The last handler of each such route, the one the route is
// for, is replaced by a stand-in, and everything in front of it is the
// server's own: the group's authentication and rate limiter and the route's
// role middleware and agent binding. A viewer's request that arrives at the
// stand-in reached the route. Either the middleware answers the viewer 401 or
// 403, or the route is in viewerReachable with a reason. A new route that
// writes is therefore gated when it is added, or its author writes down why a
// viewer may call it.
//
// A check a handler makes itself is behind the stand-in and is not seen: such
// a route is in viewerReachable, and its reason says what the handler checks.
func TestNoWriteRouteIsReachedByAViewerUnlessListed(t *testing.T) {
	f := newRoleGateFixture(t, nil)
	reached := func(c fiber.Ctx) error { return c.SendStatus(viewerReachedStatus) }

	writes := map[string]bool{fiber.MethodPost: true, fiber.MethodPut: true, fiber.MethodPatch: true, fiber.MethodDelete: true}
	type write struct{ method, path string }
	var walk []write
	seen := map[string]bool{}
	for _, route := range f.app.GetRoutes(true) {
		if !writes[route.Method] || !strings.HasPrefix(route.Path, "/api/v1/") {
			continue
		}
		require.NotEmpty(t, route.Handlers, "%s %s", route.Method, route.Path)
		// GetRoutes copies each route, and the copy's Handlers is the slice
		// the router runs. The control request below fails if that changes.
		own := len(route.Handlers) - 1
		if route.Method == fiber.MethodPost && route.Path == "/api/v1/a2a/verify" {
			// mountA2AVerifyRoute registers the POST and then every method
			// on the one path, and Fiber joins the two chains: the limiter,
			// the handler, the 405.
			require.Len(t, route.Handlers, 3, "POST /api/v1/a2a/verify")
			own = 1
		}
		route.Handlers[own] = reached
		if name := route.Method + " " + route.Path; !seen[name] {
			seen[name] = true
			walk = append(walk, write{route.Method, route.Path})
		}
	}

	// Control: behind its gate the stand-in is what answers, so a 403 below
	// is the middleware's and a reached route is seen as reached.
	const control = "/api/v1/agents/6f1a8f4e-6b6f-4a3a-9a9a-2f2b1c0d4e5f"
	status, body := f.sendAs(t, fiber.MethodDelete, control, `{}`, domain.RoleManager)
	require.Equal(t, viewerReachedStatus, status, "a manager must reach the stand-in for DELETE /agents/:id; body: %s", body)
	status, _ = f.sendAs(t, fiber.MethodDelete, control, `{}`, domain.RoleViewer)
	require.Equal(t, fiber.StatusForbidden, status, "a viewer must be refused DELETE /agents/:id")

	var refused int
	var open []string
	for _, route := range walk {
		name := route.method + " " + route.path
		status, body := f.sendAs(t, route.method, concreteSDKAPIPath(route.path), `{}`, domain.RoleViewer)
		reason, listed := viewerReachable[name]
		switch {
		case status == fiber.StatusUnauthorized || status == fiber.StatusForbidden:
			refused++
			if listed {
				t.Errorf("%s is in viewerReachable (%s) but now refuses a viewer with %d; delete it from the list", name, reason, status)
			}
		case status != viewerReachedStatus:
			t.Errorf("%s answered a viewer %d (%s): neither a refusal nor the handler, so the walk cannot tell", name, status, strings.TrimSpace(body))
		case !listed:
			open = append(open, name)
		case strings.TrimSpace(reason) == "":
			t.Errorf("%s is in viewerReachable with no reason", name)
		}
	}
	sort.Strings(open)
	for _, name := range open {
		t.Errorf("a viewer's token reaches %s\nPut a role middleware on the route (middleware.MemberMiddleware, or "+
			"middleware.MemberOrAgentMiddleware on a group that authenticates agents), or add it to viewerReachable with the reason.", name)
	}
	for name := range viewerReachable {
		if !seen[name] {
			t.Errorf("%s is in viewerReachable but the server no longer registers it; delete it from the list", name)
		}
	}

	// Zero is inconclusive: a walk that found nothing proves nothing.
	assert.Greater(t, len(walk), 100, "the walk must cover the route table")
	assert.Greater(t, refused, 60, "most routes that write refuse a viewer")
	t.Logf("%d routes that write under /api/v1: %d refuse a viewer, %d are listed in viewerReachable", len(walk), refused, len(viewerReachable))
}
