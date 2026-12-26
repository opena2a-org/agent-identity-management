package middleware

import (
	"github.com/gofiber/fiber/v3"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// OperatorCreatedLocal is the request local that carries the mark of the
// user record behind the session: true when the start seed (ADMIN_EMAIL and
// ADMIN_PASSWORD) or aim-bootstrap made the account (users.operator_created).
// AuthMiddleware sets it from the record it reads on every request; a request
// without it is not a platform admin's.
const OperatorCreatedLocal = "operator_created"

// PlatformAdminRequiredMessage is the 403 of the platform admin gate. It is
// one message for every reason, so it does not say which of the three
// conditions a caller fails.
const PlatformAdminRequiredMessage = "Platform admin access required: an admin whose address is on AIM_PLATFORM_ADMINS and whose account was made by the start seed (ADMIN_EMAIL and ADMIN_PASSWORD) or by aim-bootstrap. For a listed account made another way, the operator runs aim-bootstrap for it once."

// PlatformAdminAllowlistMiddleware admits a request whose session belongs to
// a platform admin. Routes behind it read data across every organization, so
// three conditions must all hold: the user holds the admin role now,
// isPlatformAdmin accepts the session's email (the AIM_PLATFORM_ADMINS
// allowlist in production), and the user record carries the mark of an
// account the start seed or aim-bootstrap made (OperatorCreatedLocal). An org
// admin who is not on the list is refused, and so are a listed address
// holding any other role, a listed admin whose account was made any other
// way, and an access token minted from an SDK credential. Must be used AFTER
// AuthMiddleware.
func PlatformAdminAllowlistMiddleware(isPlatformAdmin func(email string) bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		role, roleOK := c.Locals("role").(string)
		email, emailOK := c.Locals("email").(string)
		if !roleOK || !emailOK {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Authentication required",
			})
		}
		if fromSDKCredential(c) {
			return refuseSDKToken(c)
		}
		if !platformAdminIdentity(role, email, operatorCreated(c), isPlatformAdmin) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": PlatformAdminRequiredMessage,
			})
		}
		return c.Next()
	}
}

// operatorCreated reads OperatorCreatedLocal; a request that carries none, or
// a value that is not a bool, reads false.
func operatorCreated(c fiber.Ctx) bool {
	marked, _ := c.Locals(OperatorCreatedLocal).(bool)
	return marked
}

// operatorCreatedState is the mark AuthMiddleware puts on a request: the one
// the user record holds now, and false when no record was read (a JWTService
// with no reader attached).
func operatorCreatedState(state *domain.UserSessionState) bool {
	return state != nil && state.OperatorCreated
}

// platformAdminIdentity is the platform-admin test on a role, an address and
// the account's mark: the role is admin, isPlatformAdmin accepts the address,
// and the start seed or aim-bootstrap made the account.
func platformAdminIdentity(role, email string, operatorCreated bool, isPlatformAdmin func(email string) bool) bool {
	return role == string(domain.RoleAdmin) && email != "" && operatorCreated && isPlatformAdmin(email)
}

// IsPlatformAdminRequest reports whether the request passes the test
// PlatformAdminAllowlistMiddleware applies, for a handler on a route an
// organization admin also reaches that must tell the two apart. A request with
// no role or no address, one whose account neither the start seed nor
// aim-bootstrap made, and an access token minted from an SDK credential, are
// not a platform admin's. Must be used AFTER AuthMiddleware.
func IsPlatformAdminRequest(c fiber.Ctx, isPlatformAdmin func(email string) bool) bool {
	role, roleOK := c.Locals("role").(string)
	email, emailOK := c.Locals("email").(string)
	if !roleOK || !emailOK || fromSDKCredential(c) {
		return false
	}
	return platformAdminIdentity(role, email, operatorCreated(c), isPlatformAdmin)
}
