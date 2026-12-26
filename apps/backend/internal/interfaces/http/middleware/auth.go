package middleware

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
)

// AuthMiddleware validates JWT tokens and sets user context
// SECURITY: Debug logging removed to prevent information leakage
func AuthMiddleware(jwtService *auth.JWTService) fiber.Handler {
	return func(c fiber.Ctx) error {
		// Check if already authenticated by an agent signature: PQCAgentMiddleware and
		// AgentRequestV2Middleware set "ed25519", "mldsa" or "hybrid" after the signature
		// verifies, by the algorithm the agent signed with.
		switch c.Locals("authenticated_via") {
		case "ed25519", "mldsa", "hybrid":
			// Already authenticated - skip JWT validation
			return c.Next()
		}

		// Check if already authenticated by API key middleware
		authMethod := c.Locals("auth_method")
		if authMethod == "api_key" {
			// Already authenticated via API key - skip JWT validation
			return c.Next()
		}

		// Check if already authenticated by the service-principal middleware
		if authMethod == "service" {
			// Already authenticated as a machine principal - skip JWT validation.
			// No "role" was set, so human role gates still fail closed.
			return c.Next()
		}

		// Check if already authenticated by ATC middleware
		if authMethod == "atc" {
			// Already authenticated via ATC - skip JWT validation
			return c.Next()
		}

		// The session is read only from the Authorization header. The access_token
		// cookie that sign-in sets is not a credential for the API.
		authHeader := c.Get("Authorization")
		var token string

		if authHeader != "" {
			// Expected format: "Bearer <token>"
			parts := strings.Split(authHeader, " ")
			if len(parts) == 2 && parts[0] == "Bearer" {
				token = parts[1]
			} else {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"error": "Invalid authorization header format",
				})
			}
		}

		if token == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "No authentication token provided",
			})
		}

		// Validate token
		claims, err := jwtService.ValidateToken(token)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Invalid or expired token",
			})
		}

		// SECURITY: SDK refresh tokens (90-day) must never be accepted as bearer
		// access tokens. They are only valid at the /auth/refresh endpoint, where
		// they are exchanged for a short-lived access token. Rejecting them here
		// stops a long-lived SDK token from being used as a session token.
		if claims.Issuer == auth.IssuerSDK {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "SDK tokens cannot be used for API access; exchange it at /auth/refresh",
			})
		}

		// SECURITY: service tokens (OAuth RFC 7523 jwt-bearer, minted to an agent)
		// are machine principals, not users. They must never traverse a human
		// auth path — this middleware populates "role", which the role gates read.
		// Service principals are authenticated by ServicePrincipalMiddleware
		// instead, which pins them to their own agent ID.
		if claims.Issuer == auth.IssuerService {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Service tokens cannot be used on user-authenticated routes",
			})
		}

		// SECURITY: only access tokens are valid bearers. A refresh token (or any
		// non-access type) must not be replayed as a session token. The empty-type
		// rollout grace has been retired on the access path: every live access token
		// carries typ="access" (issued post-rollout), so an empty type here can only
		// be a legacy refresh token replayed as access — reject it. (The refresh
		// endpoint keeps the empty-type grace until long-lived SDK tokens age out.)
		if claims.TokenType != auth.TokenTypeAccess {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "This token cannot be used for API access",
			})
		}

		// SECURITY: a sign-in lasts at most JWT_SESSION_MAX_AGE however often
		// it is refreshed. A login access token carries the sign-in's time
		// (auth_time); past the limit it is answered like an expired token, by
		// comparing that claim with the clock, before the revocation store is
		// read. Without this the last access token a refresh issued before the
		// limit stayed valid until its own expiry (JWT_ACCESS_TTL).
		if jwtService.AccessSessionExpired(claims, time.Now()) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Invalid or expired token",
			})
		}

		// SECURITY: reject tokens revoked server-side (e.g. on logout). No-op when
		// revocation is not configured; fails closed on a store outage by default.
		// A token is revoked by its own id or through its session (token family:
		// a reused refresh token, logout, a dashboard SDK token revoke), read
		// through the revoker's cache: at once on the instance that wrote the
		// revocation, and on another once its cached answer lapses. Both answer
		// the same body. A token minted before sessions carried a family has
		// none to read. At a credential route a refusal whose session the
		// store confirms revoked is recorded as credential_mint_refused, as
		// the route records the refusals it makes itself.
		if jwtService.IsSessionRevoked(c.Context(), claims.ID, claims.AccessFamilyID()) {
			recordRevokedSessionAtCredentialRoute(c, jwtService, claims)
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Token has been revoked",
			})
		}

		// Parse UUIDs from claims
		userID, err := uuid.Parse(claims.UserID)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Invalid user ID in token",
			})
		}

		organizationID, err := uuid.Parse(claims.OrganizationID)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Invalid organization ID in token",
			})
		}

		// SECURITY: an access token minted from an SDK credential reaches the
		// routes the SDKs call and no other (sdkTokenRoutes), whatever role
		// its user holds. The refusal is made before the user record is read.
		if refused, err := refuseSDKTokenOffItsRoutes(c, jwtService, claims, userID, organizationID); refused {
			return err
		}

		// SECURITY: the user record decides whether the session may still act
		// (see sessionStateRefusal): a deactivated account's sessions are
		// refused, a password change ends every session signed in before it,
		// and while an account must change its password its session is
		// admitted only to GET /api/v1/auth/me and
		// POST /api/v1/auth/change-password.
		state, refused, err := sessionStateRefusal(c, jwtService, claims, userID)
		if refused {
			return err
		}

		// Set user context for downstream handlers. The role is the one the
		// user record holds now (see requestRole), not the token's claim: a
		// token issued before a role change acts under the new role.
		c.Locals("user_id", userID)
		c.Locals("organization_id", organizationID)
		c.Locals("email", claims.Email)
		c.Locals("role", requestRole(claims, state))
		// The record's mark of an account the start seed or aim-bootstrap
		// made, which the platform admin test requires. It is never read
		// from the token.
		c.Locals(OperatorCreatedLocal, operatorCreatedState(state))
		// AdminMiddleware and PlatformAdminAllowlistMiddleware refuse a token
		// minted from an SDK credential by this mark.
		c.Locals(sdkTokenLocal, claims.FromSDKCredential())
		// The acting token's session (family), id and sign-in time: a
		// credential-minting route refuses a revoked session before it mints,
		// and a session that records no sign-in (an access token minted from
		// an SDK-download token carries the download's family and no
		// auth_time). The family is empty for a token minted before sessions
		// carried one; the sign-in time is the zero time when the token
		// carries no auth_time.
		c.Locals("sid", claims.AccessFamilyID())
		c.Locals("jti", claims.ID)
		var signedIn time.Time
		if claims.AuthTime != nil {
			signedIn = claims.AuthTime.Time
		}
		c.Locals("auth_time", signedIn)

		return c.Next()
	}
}

// OptionalAuthMiddleware is like AuthMiddleware but doesn't fail if no token
// Useful for endpoints that work both authenticated and unauthenticated
func OptionalAuthMiddleware(jwtService *auth.JWTService) fiber.Handler {
	return func(c fiber.Ctx) error {
		// The session is read only from the Authorization header; a cookie leaves
		// the request anonymous.
		authHeader := c.Get("Authorization")
		var token string

		if authHeader != "" {
			parts := strings.Split(authHeader, " ")
			if len(parts) == 2 && parts[0] == "Bearer" {
				token = parts[1]
			}
		}

		// If no token, continue without setting context
		if token == "" {
			return c.Next()
		}

		// Validate token if present
		claims, err := jwtService.ValidateToken(token)
		if err != nil {
			// Invalid token, but don't fail - just continue without auth
			return c.Next()
		}

		// SECURITY: never treat an SDK refresh token as an authenticated bearer
		// (see AuthMiddleware). Continue unauthenticated instead.
		if claims.Issuer == auth.IssuerSDK {
			return c.Next()
		}

		// SECURITY: a service token is minted to an agent, not a user, and its
		// user ID claim holds the agent's ID (see AuthMiddleware). Setting it as
		// user_id would hand a public route an agent ID as the signed-in user.
		// Continue unauthenticated instead.
		if claims.Issuer == auth.IssuerService {
			return c.Next()
		}

		// SECURITY: only access tokens authenticate. A non-access type (e.g. a
		// refresh token) must not set user context. The empty-type access grace is
		// retired (see AuthMiddleware): an empty type here is a legacy refresh token,
		// so continue unauthenticated rather than trusting it.
		if claims.TokenType != auth.TokenTypeAccess {
			return c.Next()
		}

		// SECURITY: a sign-in past JWT_SESSION_MAX_AGE must not authenticate,
		// even optionally (see AuthMiddleware). Continue unauthenticated.
		if jwtService.AccessSessionExpired(claims, time.Now()) {
			return c.Next()
		}

		// SECURITY: a revoked token must not authenticate, even optionally.
		// Revoked by its own id or through its session (see AuthMiddleware).
		if jwtService.IsSessionRevoked(c.Context(), claims.ID, claims.AccessFamilyID()) {
			return c.Next()
		}

		// SECURITY: an access token minted from an SDK credential
		// authenticates only on the routes the SDKs call (see
		// AuthMiddleware). Continue unauthenticated.
		if claims.FromSDKCredential() && !sdkTokenRouteAllowed(c) {
			return c.Next()
		}

		// Parse UUIDs. A token without a user ID authenticates nobody: no
		// record stands behind it to read a role from.
		userID, err := uuid.Parse(claims.UserID)
		if err != nil {
			return c.Next()
		}

		// SECURITY: a session the user record refuses (of a deactivated
		// account, signed in before the account's last password change,
		// or of an account that must change its password) must not
		// authenticate, even optionally (see AuthMiddleware). Continue
		// unauthenticated, also when the record cannot be read.
		state, attached, readErr := jwtService.SessionState(c.Context(), userID)
		if attached &&
			(readErr != nil || state == nil || state.Deactivated || auth.SignedInBeforePasswordChange(claims, state.PasswordChangedAt) || state.ForcePasswordChange) {
			return c.Next()
		}
		if !attached {
			state = nil
		}
		c.Locals("user_id", userID)

		organizationID, err := uuid.Parse(claims.OrganizationID)
		if err == nil {
			c.Locals("organization_id", organizationID)
		}

		c.Locals("email", claims.Email)
		// The role is the one the user record holds now (see requestRole),
		// as in AuthMiddleware.
		c.Locals("role", requestRole(claims, state))
		c.Locals(OperatorCreatedLocal, operatorCreatedState(state))
		c.Locals(sdkTokenLocal, claims.FromSDKCredential())

		return c.Next()
	}
}
