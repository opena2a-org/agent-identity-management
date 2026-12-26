package middleware

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// AdminMiddleware checks if user has admin role, and refuses an access token
// minted from an SDK credential whatever role its user holds.
// Must be used AFTER AuthMiddleware
func AdminMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		role, ok := c.Locals("role").(string)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Authentication required",
			})
		}

		if fromSDKCredential(c) {
			return refuseSDKToken(c)
		}

		if role != string(domain.RoleAdmin) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Admin access required",
			})
		}

		return c.Next()
	}
}

// ManagerMiddleware checks if user has manager or admin role
// Must be used AFTER AuthMiddleware
func ManagerMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		role, ok := c.Locals("role").(string)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Authentication required",
			})
		}

		if role != string(domain.RoleAdmin) && role != string(domain.RoleManager) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Manager or admin access required",
			})
		}

		return c.Next()
	}
}

// MemberMiddleware checks if user has at least member role (excludes viewers)
// Must be used AFTER AuthMiddleware
func MemberMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		role, ok := c.Locals("role").(string)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Authentication required",
			})
		}

		// SECURITY: allow-list, not deny-list. This gate previously rejected only
		// RoleViewer and admitted every other non-empty role string. The OAuth
		// token endpoint mints role="service" — absent from the UserRole enum — so
		// an agent-authenticated token traversed this gate and reached all 35
		// member routes, including GET /agents/:id/credentials, which returns a
		// decrypted Ed25519 private key. One compromised agent could therefore
		// read every sibling agent's key in the same organization. Enumerating
		// what is allowed means an unrecognised role fails closed.
		// Regression: service_token_escalation_test.go.
		if role != string(domain.RoleAdmin) &&
			role != string(domain.RoleManager) &&
			role != string(domain.RoleMember) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Member access required (viewers cannot perform this action)",
			})
		}

		return c.Next()
	}
}

// MemberOrAPIKeyMiddleware allows a request authenticated EITHER by a valid API
// key (a machine principal, org derived from the key) OR by a human with at
// least member role (the JWT path). Must be used AFTER the auth middlewares that
// set "auth_method" / "role" (OptionalAPIKeyMiddleware + AuthMiddleware).
//
// It exists so machine API keys can register agents (POST /agents/) WITHOUT the
// blanket member surface that setting a role on the API-key path would grant.
// Deliberately narrow: it is applied ONLY to agent registration. Every other
// role-gated route keeps MemberMiddleware / ManagerMiddleware / AdminMiddleware,
// which require a JWT role — so key-material routes (credential rotation, agent
// key replacement, PQC key registration) stay unreachable by a bearer API key.
// Agent-signature auth (ed25519/mldsa/hybrid/atc) sets no role and is not
// "api_key", so an already-registered agent still cannot register other agents.
func MemberOrAPIKeyMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		if method, _ := c.Locals("auth_method").(string); method == "api_key" {
			return c.Next()
		}

		role, ok := c.Locals("role").(string)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Authentication required",
			})
		}

		// SECURITY: allow-list, for the same reason as MemberMiddleware above —
		// an unrecognised role must fail closed, not fall through.
		if role != string(domain.RoleAdmin) &&
			role != string(domain.RoleManager) &&
			role != string(domain.RoleMember) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Member access required (viewers cannot perform this action)",
			})
		}

		return c.Next()
	}
}

// MemberOrAgentMiddleware admits a request authenticated EITHER as an agent (a
// signature, an API key, an ATC or a service principal: c.Locals("agent_id")
// is set and no role is) OR by a user with at least member role. Must be used
// AFTER the authentication middlewares.
//
// It is for a route an agent calls for itself and a user calls for an agent of
// the organization. It admits an agent credential and nothing more: the
// handler, or the route's path binding, must hold the agent to its own ID
// (AgentPathBinding, BindAgentID), which is what keeps one agent from acting
// as another. A user is held to the roles MemberMiddleware admits, so a viewer
// is refused. A request that carries a role is judged by the role alone,
// whatever else it carries, and a request with neither a role nor an agent
// principal is refused.
func MemberOrAgentMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		role, hasRole := c.Locals("role").(string)
		if !hasRole {
			if agentID, ok := c.Locals("agent_id").(uuid.UUID); ok && agentID != uuid.Nil {
				return c.Next()
			}
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Authentication required",
			})
		}

		// SECURITY: allow-list, for the same reason as MemberMiddleware above —
		// an unrecognised role must fail closed, not fall through.
		if role != string(domain.RoleAdmin) &&
			role != string(domain.RoleManager) &&
			role != string(domain.RoleMember) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Member access required (viewers cannot perform this action)",
			})
		}

		return c.Next()
	}
}

// ManagerOrAgentMiddleware is MemberOrAgentMiddleware with the user held to
// manager or admin. It is for a route a manager calls for an agent of the
// organization on a group that also authenticates agents: an agent credential,
// which carries no role, passes to the handler, and whatever the handler
// answers an agent is unchanged. A request that carries a role is judged by
// the role alone, and a request with neither a role nor an agent principal is
// refused.
func ManagerOrAgentMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		role, hasRole := c.Locals("role").(string)
		if !hasRole {
			if agentID, ok := c.Locals("agent_id").(uuid.UUID); ok && agentID != uuid.Nil {
				return c.Next()
			}
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Authentication required",
			})
		}

		// SECURITY: allow-list, for the same reason as MemberMiddleware above.
		if role != string(domain.RoleAdmin) && role != string(domain.RoleManager) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Manager or admin access required",
			})
		}

		return c.Next()
	}
}

// AgentSelfReportRefusalMessage is the whole body text of the 403
// AgentOnlyMiddleware answers a user token.
const AgentSelfReportRefusalMessage = "This route takes an agent's own report, signed by the agent; a user token is refused"

// AgentOnlyMiddleware admits a request authenticated as an agent and refuses
// every user token, whatever its role. Must be used AFTER the authentication
// middlewares.
//
// It is for a route on which an agent reports on itself: a heartbeat, an
// isolation attestation, a detection report, an MCP usage or connection
// report. What such a route records is a statement by the agent the path
// names, so nobody else can make it: a user of the organization, of any role,
// would be recording liveness, posture or detections for an agent that never
// reported them. The route's path binding (AgentPathBinding) holds the agent
// to its own ID. A request that carries a role is refused whatever else it
// carries, and a request with neither a role nor an agent principal is
// refused.
func AgentOnlyMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		if _, hasRole := c.Locals("role").(string); hasRole {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": AgentSelfReportRefusalMessage,
			})
		}
		if agentID, ok := c.Locals("agent_id").(uuid.UUID); ok && agentID != uuid.Nil {
			return c.Next()
		}
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Authentication required",
		})
	}
}

// MemberUnlessAnonymousMiddleware holds a signed-in user to member or above on
// a route of a group that mounts OptionalAuthMiddleware, where a request may
// carry no user at all. A request that carries a role is judged as
// MemberMiddleware judges it, so a viewer is refused. A request with no role
// has no user either (OptionalAuthMiddleware sets both or neither) and passes
// on: the handler MUST refuse a caller with no user itself, and its 401 is the
// one that tells the caller which credential the route takes.
//
// Apply ONLY to a route whose handler refuses a request with no user before it
// does anything else. On every other route use MemberMiddleware, which refuses
// a request with no role.
func MemberUnlessAnonymousMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		role, hasRole := c.Locals("role").(string)
		if !hasRole {
			return c.Next()
		}

		// SECURITY: allow-list, for the same reason as MemberMiddleware above.
		if role != string(domain.RoleAdmin) &&
			role != string(domain.RoleManager) &&
			role != string(domain.RoleMember) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Member access required (viewers cannot perform this action)",
			})
		}

		return c.Next()
	}
}
