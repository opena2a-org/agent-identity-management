package middleware

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// OwnAgentScope tells a handler which agent its write is held to: the agent
// principal, or no agent for a user. It refuses nothing but a principal it
// cannot read.
func TestOwnAgentScope(t *testing.T) {
	const route = "DELETE /api/v1/a2a/skills/:id"
	agent := uuid.New()

	run := func(t *testing.T, local any) (status int, body string, scope uuid.UUID, ok bool, outcome any) {
		t.Helper()
		app := fiber.New()
		app.Get("/", func(c fiber.Ctx) error {
			if local != nil {
				c.Locals("agent_id", local)
			}
			scope, ok = OwnAgentScope(c, route)
			outcome = c.Locals(agentPathOutcomeLocal)
			assert.Equal(t, route, c.Locals(agentPathRouteLocal))
			if !ok {
				return nil
			}
			return c.SendStatus(fiber.StatusNoContent)
		})
		resp, err := app.Test(httptest.NewRequest(fiber.MethodGet, "/", nil))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(raw), scope, ok, outcome
	}

	t.Run("an agent principal is the scope", func(t *testing.T) {
		status, _, scope, ok, outcome := run(t, agent)
		assert.True(t, ok)
		assert.Equal(t, agent, scope)
		assert.Equal(t, AgentPathOutcomeSelf, outcome)
		assert.Equal(t, fiber.StatusNoContent, status)
	})

	t.Run("a caller with no agent principal has no agent scope", func(t *testing.T) {
		status, _, scope, ok, outcome := run(t, nil)
		assert.True(t, ok)
		assert.Equal(t, uuid.Nil, scope)
		assert.Equal(t, AgentPathOutcomeNoPrincipal, outcome)
		assert.Equal(t, fiber.StatusNoContent, status)
	})

	for name, local := range map[string]any{
		"a principal of another type": agent.String(),
		"the nil UUID":                uuid.Nil,
	} {
		t.Run(name+" is a fault, answered 500", func(t *testing.T) {
			status, body, scope, ok, outcome := run(t, local)
			assert.False(t, ok)
			assert.Equal(t, uuid.Nil, scope)
			assert.Equal(t, AgentPathOutcomeFault, outcome)
			assert.Equal(t, fiber.StatusInternalServerError, status)
			assert.Contains(t, body, "the authenticated agent could not be read")
		})
	}
}
