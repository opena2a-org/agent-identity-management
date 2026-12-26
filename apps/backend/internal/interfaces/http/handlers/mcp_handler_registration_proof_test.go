package handlers

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// CreateMCPServer and CreateMCPServerForAgent hand the service two separate
// facts: the agent the registration is linked to, and whether that agent
// proved its own identity on the request. These tests set the caller the way
// each authenticator does and read what the handler handed over. The route
// tests in cmd/server send the same registrations through the route table and
// the real service, and hold each route to its handler.

// registrationHandOver is what the handler passed to the service.
type registrationHandOver struct {
	called      bool
	userID      uuid.UUID
	linkedAgent *uuid.UUID
	agentProved bool
}

type registrationCaller struct {
	userID  *uuid.UUID
	agentID *uuid.UUID
	method  string
}

// registerMCPServerAs mounts the handler of path with no middleware but the
// caller's locals, sends one registration to target and returns the status
// and what the service was handed. A path that declares :id, the registering
// agent, gets CreateMCPServerForAgent, as the SDK API's route table mounts it;
// a path that declares none gets CreateMCPServer, as POST /api/v1/mcp-servers
// does.
func registerMCPServerAs(t *testing.T, orgID uuid.UUID, agents map[uuid.UUID]*domain.Agent, caller registrationCaller, path, target, namedAgent string) (int, registrationHandOver) {
	t.Helper()
	var got registrationHandOver
	mcpSvc := &MockMCPServiceExtendedImpl{
		CreateMCPServerFunc: func(_ context.Context, req *application.CreateMCPServerRequest, gotOrg, userID uuid.UUID, agentID *uuid.UUID, agentProvedIdentity bool, _ *uuid.UUID, _ *uuid.UUID) (*domain.MCPServer, error) {
			assert.Equal(t, orgID, gotOrg)
			got = registrationHandOver{called: true, userID: userID, linkedAgent: agentID, agentProved: agentProvedIdentity}
			return &domain.MCPServer{ID: uuid.New(), OrganizationID: gotOrg, Name: req.Name}, nil
		},
	}
	agentRepo := &MockAgentRepositoryerImpl{
		GetByIDFunc: func(id uuid.UUID) (*domain.Agent, error) {
			if a, ok := agents[id]; ok {
				return a, nil
			}
			return nil, errors.New("agent not found")
		},
	}
	h := createMCPHandlerWithMocks(mcpSvc, nil, &MockAuditServiceImpl{}, agentRepo, nil, nil, nil)

	register := h.CreateMCPServer
	if strings.Contains(path, ":id") {
		register = h.CreateMCPServerForAgent
	}

	app := fiber.New()
	app.Post(path, func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		if caller.userID != nil {
			c.Locals("user_id", *caller.userID)
		}
		if caller.agentID != nil {
			c.Locals("agent_id", *caller.agentID)
		}
		if caller.method != "" {
			c.Locals("auth_method", caller.method)
		}
		return register(c)
	})

	body := `{"name":"files","url":"https://mcp.example.com/files"`
	if namedAgent != "" {
		body += `,"registeredByAgent":"` + namedAgent + `"`
	}
	body += `}`
	req := httptest.NewRequest("POST", target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.True(t, got.called || resp.StatusCode != fiber.StatusCreated, "body: %s", raw)
	return resp.StatusCode, got
}

func TestMCPHandler_CreateMCPServer_LinkedAgentAndItsProofAreSeparate(t *testing.T) {
	orgID := uuid.New()
	self, sibling, foreign := uuid.New(), uuid.New(), uuid.New()
	creator, sessionUser := uuid.New(), uuid.New()
	agents := map[uuid.UUID]*domain.Agent{
		self:    {ID: self, OrganizationID: orgID, CreatedBy: creator},
		sibling: {ID: sibling, OrganizationID: orgID, CreatedBy: uuid.New()},
		foreign: {ID: foreign, OrganizationID: uuid.New(), CreatedBy: uuid.New()},
	}

	const agentRoute, plainRoute = "/sdk-api/agents/:id/mcp-servers", "/mcp-servers"
	// A route that declares the agent and lets it be left out: fiber answers
	// "" for it. The SDK API's route does not match such a request.
	const optionalAgentRoute = "/sdk-api/mcp-servers-of/:id?"
	onAgentRoute := func(id uuid.UUID) string { return "/sdk-api/agents/" + id.String() + "/mcp-servers" }
	user := registrationCaller{userID: &sessionUser, method: "jwt"}
	signer := registrationCaller{agentID: &self, method: "ed25519"}
	apiKey := registrationCaller{userID: &sessionUser, agentID: &self, method: "api_key"}

	cases := []struct {
		name         string
		caller       registrationCaller
		path, target string
		namedAgent   string
		wantLinked   *uuid.UUID
		wantProved   bool
		wantUser     uuid.UUID
	}{
		{"a user naming no agent", user, plainRoute, plainRoute, "", nil, false, sessionUser},
		{"a user naming an agent of the organization", user, plainRoute, plainRoute, self.String(), &self, false, sessionUser},
		{"a user naming the agent of the route", user, agentRoute, onAgentRoute(self), self.String(), &self, false, sessionUser},
		{"a user on an agent's route naming no agent", user, agentRoute, onAgentRoute(self), "", nil, false, sessionUser},
		{"a user naming an agent of another organization", user, plainRoute, plainRoute, foreign.String(), nil, false, sessionUser},
		{"a user naming an agent that does not exist", user, plainRoute, plainRoute, uuid.NewString(), nil, false, sessionUser},
		{"a user naming a value that is not an ID", user, plainRoute, plainRoute, "not-a-uuid", nil, false, sessionUser},

		{"an agent on its own route", signer, agentRoute, onAgentRoute(self), "", &self, true, creator},
		{"an agent on its own route naming itself", signer, agentRoute, onAgentRoute(self), self.String(), &self, true, creator},
		{"an agent on its own route naming a sibling", signer, agentRoute, onAgentRoute(self), sibling.String(), &self, true, creator},
		{"an agent on its own route naming an agent of another organization", signer, agentRoute, onAgentRoute(self), foreign.String(), &self, true, creator},
		{"an agent on a route with no agent parameter", signer, plainRoute, plainRoute, sibling.String(), &self, true, creator},
		// The route's AgentPathBinding refuses these before the handler.
		// Mounted without it, the handler still takes the proof of one agent
		// as no proof for another, and a route value that is empty or not an
		// ID as no proof at all.
		{"an agent on a sibling's route", signer, agentRoute, onAgentRoute(sibling), sibling.String(), &self, false, creator},
		{"an agent on a route whose parameter is not an ID", signer, agentRoute, "/sdk-api/agents/not-a-uuid/mcp-servers", "", &self, false, creator},
		{"an agent on a route whose parameter is empty", signer, optionalAgentRoute, "/sdk-api/mcp-servers-of/", "", &self, false, creator},
		{"a user on a route whose parameter is empty", user, optionalAgentRoute, "/sdk-api/mcp-servers-of/", self.String(), &self, false, sessionUser},

		// A credential that carries its agent and its user: the agent is the
		// credential's, whatever the body names.
		{"an agent credential that also names its user, naming a sibling", apiKey, plainRoute, plainRoute, sibling.String(), &self, true, sessionUser},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, got := registerMCPServerAs(t, orgID, agents, tc.caller, tc.path, tc.target, tc.namedAgent)
			require.Equal(t, fiber.StatusCreated, status)

			if tc.wantLinked == nil {
				assert.Nil(t, got.linkedAgent, "no agent is linked")
			} else if assert.NotNil(t, got.linkedAgent, "an agent is linked") {
				assert.Equal(t, *tc.wantLinked, *got.linkedAgent, "the linked agent")
			}
			assert.Equal(t, tc.wantProved, got.agentProved, "whether the linked agent proved its identity")
			assert.Equal(t, tc.wantUser, got.userID, "the user the registration is recorded for")
		})
	}
}

// An agent principal whose agent cannot be read is refused, as before.
func TestMCPHandler_CreateMCPServer_AnUnreadableAgentPrincipalIsRefused(t *testing.T) {
	unknown := uuid.New()
	status, got := registerMCPServerAs(t, uuid.New(), nil,
		registrationCaller{agentID: &unknown, method: "ed25519"}, "/mcp-servers", "/mcp-servers", "")

	assert.Equal(t, fiber.StatusUnauthorized, status)
	assert.False(t, got.called, "nothing is registered")
}

// The proof of the authenticated agent counts on a route that names no agent,
// and on a route that names an agent only when the route's text is that
// agent's ID. Whether the route names an agent is told, and is not read from
// the text: an empty text on a route that names an agent is not a proof.
func TestRegisteringAgentIsRouteAgent(t *testing.T) {
	self, other := uuid.New(), uuid.New()

	cases := []struct {
		name            string
		routeNamesAgent bool
		routeAgent      string
		want            bool
	}{
		{"the route names no agent", false, "", true},
		{"the route names no agent, and the text is not read", false, other.String(), true},
		{"the route names the authenticated agent", true, self.String(), true},
		{"the route names the authenticated agent in upper case", true, strings.ToUpper(self.String()), true},
		{"the route names another agent", true, other.String(), false},
		{"the route names an agent and the text is empty", true, "", false},
		{"the route names an agent and the text is blank", true, " ", false},
		{"the route names an agent and the text is not an ID", true, "not-a-uuid", false},
		{"the route names an agent and the text is an ID cut short", true, self.String()[:35], false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, registeringAgentIsRouteAgent(tc.routeNamesAgent, tc.routeAgent, self))
		})
	}
}
