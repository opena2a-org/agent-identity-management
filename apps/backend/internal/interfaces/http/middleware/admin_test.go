package middleware

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminMiddleware_NoRole(t *testing.T) {
	app := fiber.New()
	app.Use(AdminMiddleware())
	app.Get("/admin", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "admin only"})
	})

	req := httptest.NewRequest("GET", "/admin", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "Authentication required", result["error"])
}

func TestAdminMiddleware_NotAdmin(t *testing.T) {
	roles := []string{
		string(domain.RoleMember),
		string(domain.RoleManager),
		string(domain.RoleViewer),
	}

	for _, role := range roles {
		t.Run("role_"+role, func(t *testing.T) {
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				c.Locals("role", role)
				return c.Next()
			})
			app.Use(AdminMiddleware())
			app.Get("/admin", func(c fiber.Ctx) error {
				return c.JSON(fiber.Map{"message": "admin only"})
			})

			req := httptest.NewRequest("GET", "/admin", nil)
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)

			body, _ := io.ReadAll(resp.Body)
			var result map[string]interface{}
			require.NoError(t, json.Unmarshal(body, &result))
			assert.Equal(t, "Admin access required", result["error"])
		})
	}
}

func TestAdminMiddleware_IsAdmin(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("role", string(domain.RoleAdmin))
		return c.Next()
	})
	app.Use(AdminMiddleware())
	app.Get("/admin", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "admin only"})
	})

	req := httptest.NewRequest("GET", "/admin", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
}

func TestManagerMiddleware_NoRole(t *testing.T) {
	app := fiber.New()
	app.Use(ManagerMiddleware())
	app.Get("/manage", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "managers only"})
	})

	req := httptest.NewRequest("GET", "/manage", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "Authentication required", result["error"])
}

func TestManagerMiddleware_NotManager(t *testing.T) {
	roles := []string{
		string(domain.RoleMember),
		string(domain.RoleViewer),
	}

	for _, role := range roles {
		t.Run("role_"+role, func(t *testing.T) {
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				c.Locals("role", role)
				return c.Next()
			})
			app.Use(ManagerMiddleware())
			app.Get("/manage", func(c fiber.Ctx) error {
				return c.JSON(fiber.Map{"message": "managers only"})
			})

			req := httptest.NewRequest("GET", "/manage", nil)
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)

			body, _ := io.ReadAll(resp.Body)
			var result map[string]interface{}
			require.NoError(t, json.Unmarshal(body, &result))
			assert.Equal(t, "Manager or admin access required", result["error"])
		})
	}
}

func TestManagerMiddleware_IsManager(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("role", string(domain.RoleManager))
		return c.Next()
	})
	app.Use(ManagerMiddleware())
	app.Get("/manage", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "managers only"})
	})

	req := httptest.NewRequest("GET", "/manage", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
}

func TestManagerMiddleware_IsAdmin(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("role", string(domain.RoleAdmin))
		return c.Next()
	})
	app.Use(ManagerMiddleware())
	app.Get("/manage", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "managers only"})
	})

	req := httptest.NewRequest("GET", "/manage", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
}

func TestMemberMiddleware_NoRole(t *testing.T) {
	app := fiber.New()
	app.Use(MemberMiddleware())
	app.Get("/member", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "members only"})
	})

	req := httptest.NewRequest("GET", "/member", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
}

func TestMemberMiddleware_IsViewer(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("role", string(domain.RoleViewer))
		return c.Next()
	})
	app.Use(MemberMiddleware())
	app.Get("/member", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "members only"})
	})

	req := httptest.NewRequest("GET", "/member", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Contains(t, result["error"], "viewers cannot perform this action")
}

func TestMemberMiddleware_IsMember(t *testing.T) {
	roles := []string{
		string(domain.RoleMember),
		string(domain.RoleManager),
		string(domain.RoleAdmin),
	}

	for _, role := range roles {
		t.Run("role_"+role, func(t *testing.T) {
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				c.Locals("role", role)
				return c.Next()
			})
			app.Use(MemberMiddleware())
			app.Get("/member", func(c fiber.Ctx) error {
				return c.JSON(fiber.Map{"message": "members only"})
			})

			req := httptest.NewRequest("GET", "/member", nil)
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, fiber.StatusOK, resp.StatusCode)
		})
	}
}

// ===========================================================================
// MemberOrAPIKeyMiddleware — the narrow agent-registration gate.
// A machine API key (auth_method=api_key) may register agents; a member+ JWT
// may too; viewers and unauthenticated are rejected; agent-signature auth
// (ed25519/atc, no role) cannot register agents. The final test locks the
// invariant that a machine key must STILL be blocked by plain MemberMiddleware,
// so no other role-gated route (credential rotation, key replacement, pqc-key)
// opens to bearer API keys.
// ===========================================================================

// withLocals sets arbitrary Fiber locals before the middleware under test.
func withLocals(kv map[string]string) fiber.Handler {
	return func(c fiber.Ctx) error {
		for k, v := range kv {
			c.Locals(k, v)
		}
		return c.Next()
	}
}

func TestMemberOrAPIKey_APIKeyPasses(t *testing.T) {
	app := fiber.New()
	app.Use(withLocals(map[string]string{"auth_method": "api_key"})) // no role, like OptionalAPIKeyMiddleware
	app.Use(MemberOrAPIKeyMiddleware())
	app.Post("/agents", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusCreated) })

	req := httptest.NewRequest("POST", "/agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusCreated, resp.StatusCode, "a valid API key must be allowed to register agents")
}

func TestMemberOrAPIKey_MemberJWTPasses(t *testing.T) {
	app := fiber.New()
	app.Use(withLocals(map[string]string{"role": string(domain.RoleMember)}))
	app.Use(MemberOrAPIKeyMiddleware())
	app.Post("/agents", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusCreated) })

	req := httptest.NewRequest("POST", "/agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusCreated, resp.StatusCode)
}

func TestMemberOrAPIKey_ViewerBlocked(t *testing.T) {
	app := fiber.New()
	app.Use(withLocals(map[string]string{"role": string(domain.RoleViewer)}))
	app.Use(MemberOrAPIKeyMiddleware())
	app.Post("/agents", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusCreated) })

	req := httptest.NewRequest("POST", "/agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)
}

func TestMemberOrAPIKey_UnauthenticatedBlocked(t *testing.T) {
	app := fiber.New()
	app.Use(MemberOrAPIKeyMiddleware()) // nothing set
	app.Post("/agents", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusCreated) })

	req := httptest.NewRequest("POST", "/agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
}

// Agent-signature auth (ed25519/mldsa/hybrid/atc) sets auth_method but no role
// and is not "api_key" — an already-registered agent must not be able to register
// agents. All such auth methods must be rejected by the gate.
func TestMemberOrAPIKey_AgentSignatureBlocked(t *testing.T) {
	for _, method := range []string{"ed25519", "mldsa", "hybrid", "atc"} {
		t.Run(method, func(t *testing.T) {
			app := fiber.New()
			app.Use(withLocals(map[string]string{"auth_method": method}))
			app.Use(MemberOrAPIKeyMiddleware())
			app.Post("/agents", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusCreated) })

			req := httptest.NewRequest("POST", "/agents", nil)
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode, "agent-signature auth must not register agents")
		})
	}
}

// INVARIANT LOCK: a machine API key (auth_method=api_key, no role) must STILL be
// rejected by plain MemberMiddleware. This proves the fix opens ONLY the
// agent-registration route and no other role-gated route (rotate-credentials,
// key replacement, pqc-key) becomes reachable by a bearer API key.
func TestMemberMiddleware_StillBlocksAPIKey(t *testing.T) {
	app := fiber.New()
	app.Use(withLocals(map[string]string{"auth_method": "api_key"})) // key authed, but no role
	app.Use(MemberMiddleware())
	app.Post("/agents/x/rotate-credentials", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	req := httptest.NewRequest("POST", "/agents/x/rotate-credentials", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode,
		"API keys must NOT pass plain MemberMiddleware — key-material routes stay JWT-only")
}

// The registration guard counts users with domain.RoleAdmin as the approvers; the approval
// routes sit behind this middleware. The two must admit the same role set, or a deployment
// with a working approver is refused (or one without is not). Every other role is rejected.
func TestAdminMiddleware_AdmitsExactlyTheRoleTheRegistrationGuardCounts(t *testing.T) {
	admitted := map[domain.UserRole]bool{}
	for _, role := range []domain.UserRole{domain.RoleAdmin, domain.RoleManager, domain.RoleMember, domain.RoleViewer} {
		app := fiber.New()
		app.Use(func(c fiber.Ctx) error {
			c.Locals("role", string(role))
			return c.Next()
		})
		app.Use(AdminMiddleware())
		app.Get("/", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
		resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
		assert.NoError(t, err)
		admitted[role] = resp.StatusCode == fiber.StatusOK
	}
	assert.Equal(t, map[domain.UserRole]bool{domain.RoleAdmin: true, domain.RoleManager: false, domain.RoleMember: false, domain.RoleViewer: false}, admitted)
}

// ===========================================================================
// MemberOrAgentMiddleware — the gate of a route an agent calls for itself and
// a user calls for an agent of the organization. A user needs member or
// above; an agent credential carries no role and is admitted, to be held to
// its own ID by the route's binding. Plain MemberMiddleware still refuses the
// agent credential, so no member-only route opens to agents.
// ===========================================================================

func memberOrAgentStatus(t *testing.T, locals func(fiber.Ctx)) int {
	t.Helper()
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		locals(c)
		return c.Next()
	})
	app.Post("/a2a/sign", MemberOrAgentMiddleware(), func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	resp, err := app.Test(httptest.NewRequest("POST", "/a2a/sign", nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

func TestMemberOrAgent_UserNeedsMemberOrAbove(t *testing.T) {
	for role, want := range map[string]int{
		string(domain.RoleAdmin):   fiber.StatusOK,
		string(domain.RoleManager): fiber.StatusOK,
		string(domain.RoleMember):  fiber.StatusOK,
		string(domain.RoleViewer):  fiber.StatusForbidden,
		"service":                  fiber.StatusForbidden, // not a user role: fails closed
		"":                         fiber.StatusForbidden,
	} {
		t.Run("role "+role, func(t *testing.T) {
			assert.Equal(t, want, memberOrAgentStatus(t, func(c fiber.Ctx) { c.Locals("role", role) }))
		})
	}
}

func TestMemberOrAgent_AgentCredentialIsAdmittedWithoutARole(t *testing.T) {
	for _, method := range []string{"ed25519", "mldsa", "hybrid", "api_key", "atc", "service"} {
		t.Run(method, func(t *testing.T) {
			assert.Equal(t, fiber.StatusOK, memberOrAgentStatus(t, func(c fiber.Ctx) {
				c.Locals("auth_method", method)
				c.Locals("agent_id", uuid.New())
			}))
		})
	}
}

// A role decides alone: an agent ID beside a viewer's role admits nothing.
func TestMemberOrAgent_ARoleIsJudgedEvenBesideAnAgentID(t *testing.T) {
	assert.Equal(t, fiber.StatusForbidden, memberOrAgentStatus(t, func(c fiber.Ctx) {
		c.Locals("role", string(domain.RoleViewer))
		c.Locals("agent_id", uuid.New())
	}))
}

func TestMemberOrAgent_NeitherARoleNorAnAgentIsRefused(t *testing.T) {
	for name, locals := range map[string]func(fiber.Ctx){
		"nothing set":            func(fiber.Ctx) {},
		"auth method alone":      func(c fiber.Ctx) { c.Locals("auth_method", "ed25519") },
		"nil agent ID":           func(c fiber.Ctx) { c.Locals("agent_id", uuid.Nil) },
		"agent ID of wrong type": func(c fiber.Ctx) { c.Locals("agent_id", uuid.New().String()) },
		"role of wrong type":     func(c fiber.Ctx) { c.Locals("role", domain.RoleMember) },
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, fiber.StatusUnauthorized, memberOrAgentStatus(t, locals))
		})
	}
}

// The agent credential MemberOrAgentMiddleware admits is still refused by
// MemberMiddleware: the routes that stay member-only do not open to agents.
func TestMemberOrAgent_DoesNotWidenMemberMiddleware(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth_method", "ed25519")
		c.Locals("agent_id", uuid.New())
		return c.Next()
	})
	app.Post("/agents/:id/rotate-credentials", MemberMiddleware(), func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	resp, err := app.Test(httptest.NewRequest("POST", "/agents/"+uuid.NewString()+"/rotate-credentials", nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
}

// ===========================================================================
// ManagerOrAgentMiddleware, AgentOnlyMiddleware and
// MemberUnlessAnonymousMiddleware: the gates of the routes on groups that
// authenticate an agent or a user, and of the one route that may carry no
// user at all.
// ===========================================================================

// gateStatus sends one request through gate with locals set as the
// authentication middlewares would set them.
func gateStatus(t *testing.T, gate fiber.Handler, locals func(fiber.Ctx)) (int, string) {
	t.Helper()
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		locals(c)
		return c.Next()
	})
	app.Post("/gated", gate, func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	resp, err := app.Test(httptest.NewRequest("POST", "/gated", nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

var agentCredentialMethods = []string{"ed25519", "mldsa", "hybrid", "api_key", "atc", "service"}

func TestManagerOrAgent_UserNeedsManagerOrAdmin(t *testing.T) {
	for role, want := range map[string]int{
		string(domain.RoleAdmin):   fiber.StatusOK,
		string(domain.RoleManager): fiber.StatusOK,
		string(domain.RoleMember):  fiber.StatusForbidden,
		string(domain.RoleViewer):  fiber.StatusForbidden,
		"service":                  fiber.StatusForbidden, // not a user role: fails closed
		"":                         fiber.StatusForbidden,
	} {
		t.Run("role "+role, func(t *testing.T) {
			status, _ := gateStatus(t, ManagerOrAgentMiddleware(), func(c fiber.Ctx) { c.Locals("role", role) })
			assert.Equal(t, want, status)
		})
	}
}

func TestManagerOrAgent_AgentCredentialPassesAndARoleDecidesAlone(t *testing.T) {
	for _, method := range agentCredentialMethods {
		t.Run(method, func(t *testing.T) {
			status, _ := gateStatus(t, ManagerOrAgentMiddleware(), func(c fiber.Ctx) {
				c.Locals("auth_method", method)
				c.Locals("agent_id", uuid.New())
			})
			assert.Equal(t, fiber.StatusOK, status)
		})
	}
	status, _ := gateStatus(t, ManagerOrAgentMiddleware(), func(c fiber.Ctx) {
		c.Locals("role", string(domain.RoleMember))
		c.Locals("agent_id", uuid.New())
	})
	assert.Equal(t, fiber.StatusForbidden, status, "an agent ID beside a member's role admits nothing")

	status, _ = gateStatus(t, ManagerOrAgentMiddleware(), func(fiber.Ctx) {})
	assert.Equal(t, fiber.StatusUnauthorized, status, "neither a role nor an agent")
}

func TestAgentOnly_RefusesAUserTokenOfEveryRole(t *testing.T) {
	for _, role := range []string{
		string(domain.RoleAdmin), string(domain.RoleManager), string(domain.RoleMember), string(domain.RoleViewer), "service", "",
	} {
		t.Run("role "+role, func(t *testing.T) {
			status, body := gateStatus(t, AgentOnlyMiddleware(), func(c fiber.Ctx) { c.Locals("role", role) })
			assert.Equal(t, fiber.StatusForbidden, status)
			assert.Contains(t, body, AgentSelfReportRefusalMessage)
		})
	}
	// A role refuses whatever else the request carries.
	status, _ := gateStatus(t, AgentOnlyMiddleware(), func(c fiber.Ctx) {
		c.Locals("role", string(domain.RoleAdmin))
		c.Locals("agent_id", uuid.New())
	})
	assert.Equal(t, fiber.StatusForbidden, status)
}

func TestAgentOnly_AdmitsAnAgentCredential(t *testing.T) {
	for _, method := range agentCredentialMethods {
		t.Run(method, func(t *testing.T) {
			status, _ := gateStatus(t, AgentOnlyMiddleware(), func(c fiber.Ctx) {
				c.Locals("auth_method", method)
				c.Locals("agent_id", uuid.New())
			})
			assert.Equal(t, fiber.StatusOK, status)
		})
	}
}

func TestAgentOnly_NeitherARoleNorAnAgentIsRefused(t *testing.T) {
	for name, locals := range map[string]func(fiber.Ctx){
		"nothing set":            func(fiber.Ctx) {},
		"auth method alone":      func(c fiber.Ctx) { c.Locals("auth_method", "ed25519") },
		"nil agent ID":           func(c fiber.Ctx) { c.Locals("agent_id", uuid.Nil) },
		"agent ID of wrong type": func(c fiber.Ctx) { c.Locals("agent_id", uuid.New().String()) },
	} {
		t.Run(name, func(t *testing.T) {
			status, _ := gateStatus(t, AgentOnlyMiddleware(), locals)
			assert.Equal(t, fiber.StatusUnauthorized, status)
		})
	}
}

func TestMemberUnlessAnonymous_ARoleIsHeldToMemberOrAbove(t *testing.T) {
	for role, want := range map[string]int{
		string(domain.RoleAdmin):   fiber.StatusOK,
		string(domain.RoleManager): fiber.StatusOK,
		string(domain.RoleMember):  fiber.StatusOK,
		string(domain.RoleViewer):  fiber.StatusForbidden,
		"service":                  fiber.StatusForbidden,
		"":                         fiber.StatusForbidden,
	} {
		t.Run("role "+role, func(t *testing.T) {
			status, _ := gateStatus(t, MemberUnlessAnonymousMiddleware(), func(c fiber.Ctx) {
				c.Locals("user_id", uuid.New())
				c.Locals("role", role)
			})
			assert.Equal(t, want, status)
		})
	}
}

// A request with no role is left to the handler, which answers a caller with
// no user. OptionalAuthMiddleware, the only authentication of the group the
// gate is for, sets the user and the role together.
func TestMemberUnlessAnonymous_ARequestWithNoRoleGoesOnToTheHandler(t *testing.T) {
	status, _ := gateStatus(t, MemberUnlessAnonymousMiddleware(), func(fiber.Ctx) {})
	assert.Equal(t, fiber.StatusOK, status)
}
