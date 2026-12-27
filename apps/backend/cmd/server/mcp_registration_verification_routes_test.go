package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/pqc"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// A tool server is stored verified at registration only when the registering
// agent proved its own identity on the request. These tests send a
// registration through the server's route table (mountAPIRoutes) with its own
// authentication: a user's access token, or an agent's Ed25519 signature. The
// handler and the service are the real ones; the tool server table is a
// sqlmock, which also shows what was stored.
//
// A user session that named an agent of its organization in registeredByAgent
// used to get the server stored verified, with method sdk_registration. The
// named agent had proved nothing on that request.

// registrationAgents is the agent table behind the signature middleware and
// the handler.
type registrationAgents struct {
	domain.AgentRepository
	agents map[uuid.UUID]*domain.Agent
}

func (r *registrationAgents) GetByID(id uuid.UUID) (*domain.Agent, error) {
	if a, ok := r.agents[id]; ok {
		return a, nil
	}
	return nil, errors.New("agent not found")
}

// registrationHandlerAgents is the same table as the handler reads it.
type registrationHandlerAgents struct {
	handlers.AgentRepositoryer
	agents *registrationAgents
}

func (r registrationHandlerAgents) GetByID(id uuid.UUID) (*domain.Agent, error) {
	return r.agents.GetByID(id)
}

// UpdateLastActive is called after an agent's request is answered.
func (r *registrationAgents) UpdateLastActive(context.Context, uuid.UUID) error { return nil }

// storedArg records the value of one column of the INSERT.
type storedArg struct{ value driver.Value }

func (s *storedArg) Match(v driver.Value) bool {
	s.value = v
	return true
}

// storedServer is what one registration wrote to mcp_servers.
type storedServer struct {
	status, isVerified, registeredByAgent storedArg
}

type mcpRegistrationFixture struct {
	app  *fiber.App
	jwt  *auth.JWTService
	mock sqlmock.Sqlmock
	keys attestationRouteKeys

	org uuid.UUID
	// agent and sibling are agents of org; foreign is an agent of another
	// organization. All three hold the same keypair, so a signature proves
	// whichever of them the request names.
	agent, sibling, foreign *domain.Agent
}

func newMCPRegistrationFixture(t *testing.T) *mcpRegistrationFixture {
	t.Helper()
	withEnvironment(t, "", false)
	t.Setenv("JWT_SECRET", "mcp-registration-test-secret-of-at-least-32-characters")
	t.Setenv("TRUSTED_PROXIES", "0.0.0.0")

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	f := &mcpRegistrationFixture{jwt: auth.NewJWTService(), mock: mock, keys: newAttestationRouteKeys(t), org: uuid.New()}
	f.agent, f.sibling, f.foreign = f.keys.agent(false), f.keys.agent(false), f.keys.agent(false)
	f.agent.OrganizationID, f.sibling.OrganizationID = f.org, f.org
	f.agent.CreatedBy, f.sibling.CreatedBy = uuid.New(), uuid.New()
	agents := &registrationAgents{agents: map[uuid.UUID]*domain.Agent{
		f.agent.ID: f.agent, f.sibling.ID: f.sibling, f.foreign.ID: f.foreign,
	}}

	mcpService := application.NewMCPService(repository.NewMCPServerRepository(db), nil, nil, nil, nil, nil, nil, nil, nil, nil)
	agentService := application.NewAgentService(agents, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &Handlers{
		MCP: handlers.NewMCPHandlerWithInterfaces(mcpService, nil, &aim03AuditStub{}, registrationHandlerAgents{agents: agents}, nil, nil, nil),
		PAM: &handlers.PAMHandler{},
	}

	// The server's header buffer: the signed requests carry a public key.
	f.app = fiber.New(fiber.Config{ErrorHandler: customErrorHandler, ReadBufferSize: 16384})
	f.app.Use(middleware.RecoveryMiddleware())
	mountAPIRoutes(f.app, h, &Services{Secrets: &application.SecretsService{}, Agent: agentService}, f.jwt, nil, db)
	return f
}

// expectStore expects one registration to look the URL up, find nothing and
// insert a row, and returns what the insert carried.
func (f *mcpRegistrationFixture) expectStore() *storedServer {
	stored := &storedServer{}
	f.mock.ExpectQuery(`FROM mcp_servers\s+WHERE url = \$1 AND organization_id = \$2`).WillReturnError(sql.ErrNoRows)
	any := sqlmock.AnyArg()
	f.mock.ExpectQuery(`INSERT INTO mcp_servers`).
		WithArgs(
			any, any, any, any, any, any, any, // id .. public_key
			&stored.status, &stored.isVerified,
			any, any, any, // verification_url, capabilities, trust_score
			&stored.registeredByAgent,
			any, any, any, any, any, any, any, // created_by .. updated_at
			any, any, // package_ecosystem, package_name
		).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).
			AddRow(uuid.NewString(), time.Now(), time.Now()))
	return stored
}

func registrationBody(t *testing.T, namedAgent string) string {
	t.Helper()
	body := map[string]any{"name": "files", "url": "https://mcp.example.com/" + uuid.NewString()}
	if namedAgent != "" {
		body["registeredByAgent"] = namedAgent
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	return string(raw)
}

// asUser sends one registration with the access token of a user of the
// fixture's organization, from its own client address.
func (f *mcpRegistrationFixture) asUser(t *testing.T, role domain.UserRole, target, body string) (int, map[string]any) {
	t.Helper()
	token, err := f.jwt.GenerateAccessToken(uuid.NewString(), f.org.String(), string(role)+"@example.com", string(role))
	require.NoError(t, err)
	n := roleGateClients.Add(1)
	req := httptest.NewRequest(fiber.MethodPost, target, strings.NewReader(body))
	req.Header.Set("X-Real-IP", fmt.Sprintf("198.18.%d.%d", n/250, n%250+1))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var answer map[string]any
	require.NoError(t, json.Unmarshal(raw, &answer), "body: %s", raw)
	return resp.StatusCode, answer
}

// asAgent sends one registration signed with the agent's Ed25519 key.
func (f *mcpRegistrationFixture) asAgent(t *testing.T, signer uuid.UUID, target, body string) (int, map[string]any) {
	t.Helper()
	return f.keys.send(t, f.app, signer, pqc.AlgorithmEd25519, fiber.MethodPost, target, body)
}

func (f *mcpRegistrationFixture) sdkRoute(agentID uuid.UUID) string {
	return "/api/v1/sdk-api/agents/" + agentID.String() + "/mcp-servers"
}

const ordinaryMCPRoute = "/api/v1/mcp-servers/"

// assertPending holds a reply and its stored row to the state of a
// registration that waits for an administrator.
func assertPending(t *testing.T, reply map[string]any, stored *storedServer) {
	t.Helper()
	assert.Equal(t, string(domain.MCPServerStatusPending), reply["status"])
	assert.Equal(t, false, reply["isVerified"])
	assert.Equal(t, application.MCPVerificationMethodManual, reply["verificationMethod"])
	assert.Nil(t, reply["lastVerifiedAt"])
	assert.Equal(t, string(domain.MCPServerStatusPending), stored.status.value, "the stored status")
	assert.Equal(t, false, stored.isVerified.value, "the stored is_verified")
}

// A user session that names an agent of its organization gets the server
// linked to that agent and stored pending, with the same status, isVerified
// and verificationMethod as a registration that names no agent on the ordinary
// route. It holds on both mounts of the handler, for every role that reaches
// them.
func TestMCPRegistrationByAUserSessionNamingAnAgentIsPending(t *testing.T) {
	f := newMCPRegistrationFixture(t)

	plainStored := f.expectStore()
	status, plain := f.asUser(t, domain.RoleMember, ordinaryMCPRoute, registrationBody(t, ""))
	require.Equal(t, fiber.StatusCreated, status, "body: %v", plain)
	assertPending(t, plain, plainStored)
	assert.Nil(t, plain["registeredByAgent"])

	routes := []struct{ name, target string }{
		{"POST /sdk-api/agents/:id/mcp-servers", f.sdkRoute(f.agent.ID)},
		{"POST /mcp-servers", ordinaryMCPRoute},
	}
	for _, route := range routes {
		for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleManager, domain.RoleAdmin} {
			t.Run(route.name+" as "+string(role), func(t *testing.T) {
				stored := f.expectStore()
				status, reply := f.asUser(t, role, route.target, registrationBody(t, f.agent.ID.String()))
				require.Equal(t, fiber.StatusCreated, status, "body: %v", reply)

				assertPending(t, reply, stored)
				for _, field := range []string{"status", "isVerified", "verificationMethod"} {
					assert.Equal(t, plain[field], reply[field], "%s is as on a registration that names no agent", field)
				}
				assert.Equal(t, f.agent.ID.String(), reply["registeredByAgent"], "the named agent is still linked")
				assert.Equal(t, f.agent.ID.String(), stored.registeredByAgent.value, "the stored registered_by_agent")
			})
		}
	}
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

// An agent that signs the request with its own key, on the route that names
// it, still gets the server stored verified.
func TestMCPRegistrationSignedByTheAgentItselfIsVerified(t *testing.T) {
	f := newMCPRegistrationFixture(t)

	for _, named := range []struct{ name, agent string }{
		{"naming itself", f.agent.ID.String()},
		{"naming no agent", ""},
	} {
		t.Run(named.name, func(t *testing.T) {
			stored := f.expectStore()
			status, reply := f.asAgent(t, f.agent.ID, f.sdkRoute(f.agent.ID), registrationBody(t, named.agent))
			require.Equal(t, fiber.StatusCreated, status, "body: %v", reply)

			assert.Equal(t, string(domain.MCPServerStatusVerified), reply["status"])
			assert.Equal(t, true, reply["isVerified"])
			assert.Equal(t, application.MCPVerificationMethodSDKRegistration, reply["verificationMethod"])
			assert.NotNil(t, reply["lastVerifiedAt"])
			assert.Equal(t, f.agent.ID.String(), reply["registeredByAgent"])
			assert.Equal(t, string(domain.MCPServerStatusVerified), stored.status.value, "the stored status")
			assert.Equal(t, true, stored.isVerified.value, "the stored is_verified")
			assert.Equal(t, f.agent.ID.String(), stored.registeredByAgent.value, "the stored registered_by_agent")
		})
	}
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

// An authenticated agent that names another agent in the body is linked as
// itself: the body value does not replace it.
func TestMCPRegistrationSignedByAnAgentNamingAnotherLinksTheSigner(t *testing.T) {
	f := newMCPRegistrationFixture(t)

	for _, named := range []struct {
		name  string
		agent *domain.Agent
	}{
		{"a sibling of its organization", f.sibling},
		{"an agent of another organization", f.foreign},
	} {
		t.Run(named.name, func(t *testing.T) {
			stored := f.expectStore()
			status, reply := f.asAgent(t, f.agent.ID, f.sdkRoute(f.agent.ID), registrationBody(t, named.agent.ID.String()))
			require.Equal(t, fiber.StatusCreated, status, "body: %v", reply)

			assert.Equal(t, f.agent.ID.String(), reply["registeredByAgent"], "the signer is linked")
			assert.Equal(t, f.agent.ID.String(), stored.registeredByAgent.value, "the stored registered_by_agent")
			assert.Equal(t, string(domain.MCPServerStatusVerified), reply["status"], "the signer proved itself, and it is the linked agent")
		})
	}
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

// An agent's signature is a proof for the agent the route names and for no
// other: the route's binding refuses the request and nothing is stored.
func TestMCPRegistrationSignedByAnAgentOnASiblingsRouteStoresNothing(t *testing.T) {
	f := newMCPRegistrationFixture(t)

	// No store is expected: a lookup or an insert would fail the request.
	status, reply := f.asAgent(t, f.agent.ID, f.sdkRoute(f.sibling.ID), registrationBody(t, f.sibling.ID.String()))

	assert.Equal(t, fiber.StatusForbidden, status, "body: %v", reply)
	assert.Equal(t, middleware.AgentPathMismatchReasonCode, reply["reasonCode"])
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

// A body-named agent of another organization, or one that does not exist or
// does not parse, is dropped as before: the server is registered, linked to no
// agent, and pending.
func TestMCPRegistrationByAUserSessionNamingAnAgentItCannotLinkDropsTheLink(t *testing.T) {
	f := newMCPRegistrationFixture(t)

	for _, named := range []struct{ name, agent string }{
		{"an agent of another organization", f.foreign.ID.String()},
		{"an agent that does not exist", uuid.NewString()},
		{"a value that is not an agent ID", "not-a-uuid"},
	} {
		t.Run(named.name, func(t *testing.T) {
			stored := f.expectStore()
			status, reply := f.asUser(t, domain.RoleMember, f.sdkRoute(f.agent.ID), registrationBody(t, named.agent))
			require.Equal(t, fiber.StatusCreated, status, "body: %v", reply)

			assertPending(t, reply, stored)
			assert.Nil(t, reply["registeredByAgent"])
			assert.Nil(t, stored.registeredByAgent.value, "the stored registered_by_agent")
		})
	}
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

// POST /sdk-api/agents/:id/capabilities grants a capability with no approval
// step. It is the manager grant: TestSDKAPIGrantCapabilityNeedsAManager holds
// a user session to manager or admin, and an agent credential, which passes
// the route's role gate, is refused by the handler. So an agent cannot grant
// itself what POST /sdk-api/agents/:id/capabilities/register would queue for
// approval in a strict-mode organization. The handler here holds no service:
// a request that got past the refusal would be answered 500.
func TestSDKAPIGrantCapabilityRefusesAnAgentCredential(t *testing.T) {
	f := newMCPRegistrationFixture(t)

	status, reply := f.asAgent(t, f.agent.ID, "/api/v1/sdk-api/agents/"+f.agent.ID.String()+"/capabilities",
		`{"capabilityType":"db:write"}`)

	assert.Equal(t, fiber.StatusUnauthorized, status, "body: %v", reply)
	assert.Equal(t, "Unauthorized", reply["error"])
}

// Each of the two registration routes is served by the handler that reads
// what its route declares. POST /sdk-api/agents/:id/mcp-servers names the
// registering agent, and its handler, CreateMCPServerForAgent, reads :id and
// counts an agent's proof only for the agent the route names. POST
// /mcp-servers names no agent, and its handler, CreateMCPServer, reads no path
// parameter. CreateMCPServer mounted on the agent's route would not read the
// agent the route names; this test fails on that mount. It reads the routes
// mountAPIRoutes registers, so it holds main.go's fill of the SDK API's
// handlers and its own mount of the ordinary route.
func TestMCPRegistrationRoutesAreServedByTheHandlerOfTheirRoute(t *testing.T) {
	f := newMCPRegistrationFixture(t)

	want := map[string]string{
		"/api/v1/sdk-api/agents/:id/mcp-servers": "MCPHandler.CreateMCPServerForAgent",
		"/api/v1/mcp-servers":                    "MCPHandler.CreateMCPServer",
	}
	servedBy := map[string][]string{}
	for _, route := range f.app.GetRoutes(true) {
		path := strings.TrimSuffix(route.Path, "/")
		if route.Method != fiber.MethodPost || want[path] == "" {
			continue
		}
		name, _ := routeHandler(route.Handlers)
		servedBy[path] = append(servedBy[path], shortHandlerName(name))
	}
	for path, handler := range want {
		assert.Equal(t, []string{handler}, servedBy[path], "the handler of POST %s", path)
	}
}

// The SDK API's route table gives POST /agents/:id/mcp-servers the handler of
// its CreateMCPServerForAgent field, bound to the :id the handler reads, and
// gives that handler to no other route.
func TestSDKAPIRouteTableGivesTheAgentsMCPRegistrationRouteItsOwnHandler(t *testing.T) {
	var reached string
	stand := func(name string) fiber.Handler {
		return func(c fiber.Ctx) error {
			reached = name
			return c.SendStatus(fiber.StatusNoContent)
		}
	}
	tableHandlers := sdkAPITestHandlers(stand("another field"))
	tableHandlers.CreateMCPServerForAgent = stand("CreateMCPServerForAgent")

	var rows []string
	for _, route := range sdkAPIRouteTable(tableHandlers) {
		reached = ""
		app := fiber.New()
		app.Post("/", route.Handler)
		resp, err := app.Test(httptest.NewRequest(fiber.MethodPost, "/", nil))
		require.NoError(t, err)
		_ = resp.Body.Close()

		row := route.Method + " " + route.Path
		if row == "POST /agents/:id/mcp-servers" {
			assert.Equal(t, "CreateMCPServerForAgent", reached, "the handler of %s", row)
			assert.Equal(t, "id", route.AgentParam, "the agent parameter %s binds", row)
		}
		if reached == "CreateMCPServerForAgent" {
			rows = append(rows, row)
		}
	}
	assert.Equal(t, []string{"POST /agents/:id/mcp-servers"}, rows, "the routes CreateMCPServerForAgent serves")
}
