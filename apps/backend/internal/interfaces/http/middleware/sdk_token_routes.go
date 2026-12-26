package middleware

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
)

// SDKTokenRoute is a route an access token minted from an SDK credential
// reaches: the method and the full path pattern the server mounts. Except
// lists the mounted paths the pattern also matches and the token does not
// reach.
type SDKTokenRoute struct {
	Method string
	Path   string
	Except []string
}

// sdkTokenRoutes is every route the SDKs in this repository call (sdk/python,
// sdk/typescript and sdk/java). An access token minted from an SDK credential
// (auth.JWTClaims.FromSDKCredential) reaches these routes and no other route
// that reads a user's token. A route here still applies its own role check,
// and a route that takes no user token is here because an SDK calls it.
//
// cmd/server's TestSDKTokenRoutesAreTheRoutesTheSDKsCall reads the SDK sources
// and fails when a route they call is missing here or a route here is one they
// do not call. An administrator route never belongs here.
var sdkTokenRoutes = []SDKTokenRoute{
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/agents/:id/attestations"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/agents/:id/card"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/agents/:id/card"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/agents/:id/card/refresh"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/agents/:id/peers/:peer_id/trust"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/agents/:id/sign"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/agents/:id/skills"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/agents/:id/skills/:skillId/consensus"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/agents/:id/trust-score"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/agents/:id/trust-score/compute"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/attestations"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/capable-of"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/cards"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/cards"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/cards/:id"},
	{Method: fiber.MethodPut, Path: "/api/v1/a2a/cards/:id"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/cards/:id/attestation"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/consent"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/consent/:id/revoke"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/consent/check"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/consent/user/:userId"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/discovery/capable"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/discovery/route"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/peers"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/policies/evaluate"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/route"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/security/check"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/security/settings"},
	{Method: fiber.MethodPut, Path: "/api/v1/a2a/security/settings"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/security/violations"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/sign"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/skills"},
	{Method: fiber.MethodDelete, Path: "/api/v1/a2a/skills/:id"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/skills/search"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/tasks"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/tasks"},
	{Method: fiber.MethodPut, Path: "/api/v1/a2a/tasks/:id/state"},
	{Method: fiber.MethodGet, Path: "/api/v1/a2a/trust/:id"},
	{Method: fiber.MethodPut, Path: "/api/v1/a2a/trust/:id"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/trust/:id/interaction"},
	{Method: fiber.MethodPost, Path: "/api/v1/a2a/verify"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents"},
	{Method: fiber.MethodPost, Path: "/api/v1/agents"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id"},
	{Method: fiber.MethodPut, Path: "/api/v1/agents/:id"},
	{Method: fiber.MethodDelete, Path: "/api/v1/agents/:id"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id/audit-logs"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id/capabilities"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id/feedback"},
	{Method: fiber.MethodPost, Path: "/api/v1/agents/:id/hybrid-mode"},
	{Method: fiber.MethodPut, Path: "/api/v1/agents/:id/keys"},
	{Method: fiber.MethodPut, Path: "/api/v1/agents/:id/mcp-servers"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id/pqc-key"},
	{Method: fiber.MethodPost, Path: "/api/v1/agents/:id/pqc-key"},
	{Method: fiber.MethodPut, Path: "/api/v1/agents/:id/pqc-key"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id/tags"},
	{Method: fiber.MethodPost, Path: "/api/v1/agents/:id/tags"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id/trust-score"},
	{Method: fiber.MethodGet, Path: "/api/v1/agents/:id/trust-score/history"},
	{Method: fiber.MethodPost, Path: "/api/v1/agents/registration-challenges"},
	{Method: fiber.MethodPost, Path: "/api/v1/auth/logout"},
	{Method: fiber.MethodPost, Path: "/api/v1/auth/refresh"},
	{Method: fiber.MethodGet, Path: "/api/v1/crypto/algorithms"},
	{Method: fiber.MethodPost, Path: "/api/v1/detection/agents/:id/report"},
	{Method: fiber.MethodGet, Path: "/api/v1/mcp-servers/:id", Except: []string{"/api/v1/mcp-servers/graph", "/api/v1/mcp-servers/discovered", "/api/v1/mcp-servers/by-name"}},
	{Method: fiber.MethodDelete, Path: "/api/v1/mcp-servers/:id"},
	{Method: fiber.MethodPost, Path: "/api/v1/mcp-servers/:id/attest"},
	{Method: fiber.MethodGet, Path: "/api/v1/mcp-servers/:id/challenge"},
	{Method: fiber.MethodPost, Path: "/api/v1/mcp-servers/:id/verify-capability"},
	{Method: fiber.MethodPost, Path: "/api/v1/oauth/device/code"},
	{Method: fiber.MethodPost, Path: "/api/v1/oauth/device/token"},
	{Method: fiber.MethodPost, Path: "/api/v1/oauth/token"},
	{Method: fiber.MethodPost, Path: "/api/v1/onboarding/bootstrap-tokens/exchange"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/agents/:id/capabilities/register"},
	{Method: fiber.MethodGet, Path: "/api/v1/sdk-api/agents/:id/capability-requests"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/agents/:id/capability-requests"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/agents/:id/detection/report"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/agents/:id/isolation-attestation"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/agents/:id/mcp-connections"},
	{Method: fiber.MethodGet, Path: "/api/v1/sdk-api/agents/:id/mcp-servers"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/agents/:id/mcp-servers"},
	{Method: fiber.MethodGet, Path: "/api/v1/sdk-api/agents/:id/mcp-servers/by-name"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/agents/:id/mcp-usage-report"},
	{Method: fiber.MethodGet, Path: "/api/v1/sdk-api/agents/:identifier"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/verifications"},
	{Method: fiber.MethodGet, Path: "/api/v1/sdk-api/verifications/:id"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/verifications/:id/execution-status"},
	{Method: fiber.MethodPost, Path: "/api/v1/sdk-api/verifications/:id/result"},
	{Method: fiber.MethodGet, Path: "/api/v1/secrets/audit"},
	{Method: fiber.MethodGet, Path: "/api/v1/secrets/namespaces"},
	{Method: fiber.MethodPost, Path: "/api/v1/secrets/namespaces"},
	{Method: fiber.MethodGet, Path: "/api/v1/secrets/namespaces/:id"},
	{Method: fiber.MethodDelete, Path: "/api/v1/secrets/namespaces/:id"},
	{Method: fiber.MethodPost, Path: "/api/v1/secrets/namespaces/:id/credentials"},
	{Method: fiber.MethodPost, Path: "/api/v1/secrets/namespaces/:id/rotate"},
	{Method: fiber.MethodPost, Path: "/api/v1/secrets/resolve"},
	{Method: fiber.MethodPost, Path: "/api/v1/workload/enroll"},
}

// SDKTokenRoutes returns a copy of the SDK token route table.
func SDKTokenRoutes() []SDKTokenRoute {
	return append([]SDKTokenRoute(nil), sdkTokenRoutes...)
}

// SDKTokenRefusalMessage is the `error` of the 403 an access token minted from
// an SDK credential is answered on a route it does not reach.
const SDKTokenRefusalMessage = "This route does not accept an access token from an SDK credential; sign in to use it"

// sdkTokenLocal is the request local AuthMiddleware sets to true for an access
// token minted from an SDK credential.
const sdkTokenLocal = "sdk_credential_token"

// fromSDKCredential reports whether AuthMiddleware authenticated the request
// with an access token minted from an SDK credential.
func fromSDKCredential(c fiber.Ctx) bool {
	sdk, _ := c.Locals(sdkTokenLocal).(bool)
	return sdk
}

// refuseSDKToken answers a request whose access token was minted from an SDK
// credential on a route that does not accept one.
func refuseSDKToken(c fiber.Ctx) error {
	return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": SDKTokenRefusalMessage})
}

// sdkTokenRouteAllowed reports whether the request is at a route of the SDK
// token route table.
func sdkTokenRouteAllowed(c fiber.Ctx) bool {
	method, path, cfg := routedRequest(c)
	for _, route := range sdkTokenRoutes {
		if route.Method != method || !fiber.RoutePatternMatch(path, route.Path, cfg) {
			continue
		}
		excepted := false
		for _, except := range route.Except {
			excepted = excepted || fiber.RoutePatternMatch(path, except, cfg)
		}
		if !excepted {
			return true
		}
	}
	return false
}

// refuseSDKTokenOffItsRoutes answers a request made with an access token minted
// from an SDK credential at a route outside the SDK token route table, and
// reports whether it did. At a credential route the refusal is the route's own:
// its 401, recorded as credential_mint_refused with the cause noSignIn. At any
// other route it is a 403.
func refuseSDKTokenOffItsRoutes(c fiber.Ctx, jwtService *auth.JWTService, claims *auth.JWTClaims, userID, orgID uuid.UUID) (bool, error) {
	if !claims.FromSDKCredential() || sdkTokenRouteAllowed(c) {
		return false, nil
	}
	label := credentialRouteLabel(c)
	if label == "" {
		return true, refuseSDKToken(c)
	}
	RecordCredentialRefusal(c, jwtService.AuditLogger(), CredentialRefusal{
		Route:  label,
		Cause:  CredentialRefusedNoSignIn,
		UserID: userID,
		OrgID:  orgID,
		Family: claims.AccessFamilyID(),
		JTI:    claims.ID,
	})
	return true, c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": CredentialRefusalMessage})
}
