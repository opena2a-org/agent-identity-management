package routeauth

// listedRoute is one route no authentication middleware stands before, and
// why.
type listedRoute struct {
	// Route is the method and the path as registered: "GET /api/v1/status".
	Route string
	// Reason is one line. It says why the route is reached with no
	// identified caller, as the source shows it is meant to be; or it starts
	// with the word gap and says what the route gives away or changes.
	Reason string
}

// gapWord starts the reason of a route that should be authenticated and is
// not.
const gapWord = "gap"

// unauthenticatedRoutes is every route the server registers with no
// authentication middleware before its handler. A route added outside an
// authenticated group fails TestEveryRouteIsAuthenticatedOrListed until it is
// put behind one or written down here; an entry whose route is gone or has
// become authenticated fails it until the entry is deleted.
var unauthenticatedRoutes = []listedRoute{
	// Probes and the server's own status.
	{"GET /health", "public: liveness probe"},
	{"GET /health/ready", "public: readiness probe"},
	{"GET /api/v1/status", "public: status of the server's database, cache and mail, with its version; names no organization"},
	{"GET /metrics", "public: Prometheus scrape; held by the METRICS_AUTH_TOKEN bearer check, which names no caller, and served without it only by a loopback metrics listener"},

	// Published documents and keys.
	{"GET /.well-known/agent.json", "public: A2A discovery card, which the protocol serves at the root with no auth; answers an agent's name, skills, public key, trust score and capability grants by its ID"},
	{"GET /.well-known/jwks.json", "public: published signing keys"},
	{"GET /.well-known/atp", "public: issuer discovery document"},
	{"GET /.well-known/atp/revocations", "public: the issuer's signed revocation list"},
	{"GET /.well-known/aip", "public: AIP discovery document"},
	{"GET /api/v1/did/*", "public: DID resolver; answers verified agents only"},
	{"GET /api/v1/revocations", "public: revocation list, which a verifier reads with no account"},
	{"GET /api/v1/crypto/algorithms", "public: names of the supported signature algorithms"},

	// Registration and password sign-in.
	{"POST /api/v1/public/register", "public: user self-registration"},
	{"GET /api/v1/public/register/:requestId/status", "public: status and email of a registration request by its random ID, read by the applicant before the account exists"},
	{"POST /api/v1/public/request-access", "public: request for platform access"},
	{"POST /api/v1/public/login", "public: sign-in"},
	{"POST /api/v1/public/change-password", "public: forced password change at sign-in; the body carries the current password"},
	{"POST /api/v1/public/forgot-password", "public: password reset request"},
	{"POST /api/v1/public/reset-password", "public: password reset; the body carries the reset token"},
	{"POST /api/v1/public/agents/register", "public: one-line agent registration under /public, behind OptionalAuthMiddleware; the handler answers a caller with no user token 401"},
	{"POST /api/v1/auth/login/local", "public: sign-in"},
	{"POST /api/v1/auth/logout", "public: sign-out; the handler reads the presented token itself"},
	{"POST /api/v1/auth/refresh", "public: the refresh token in the body is the credential"},
	{"POST /api/v1/auth/oidc/:organizationId/login", "public: start of sign-in through the organization's provider"},
	{"POST /api/v1/auth/oidc/callback", "public: end of sign-in through the organization's provider"},

	// Token endpoints and device-code sign-in.
	{"POST /api/v1/oauth/token", "public: OAuth 2.0 token endpoint; the signed assertion in the body is the credential"},
	{"POST /api/v1/oauth/device/code", "public: device-code sign-in, the CLI asks for a code"},
	{"POST /api/v1/oauth/device/token", "public: device-code sign-in, the CLI polls with its device code"},
	{"GET /api/v1/oauth/device/verify", "public: device-code sign-in, the page reads the code before the user approves it signed in"},
	{"POST /api/v1/onboarding/bootstrap-tokens/exchange", "public: an SDK holding only a bootstrap token exchanges it; the handler authenticates the token"},
	{"POST /api/v1/workload/enroll", "public: workload enrollment; the platform's token and the proof of the key are the evidence, checked by the handler"},

	// Verification for a party with no account.
	{"POST /api/v1/a2a/verify", "public: the receiver of an A2A request verifies its signature with no credentials of its own"},
	{"ALL /api/v1/a2a/verify", "public: answers 405 to every other method on the path"},

	// Routes whose handler identifies the caller itself. No middleware keeps
	// an unidentified caller out of the handler, so the rule cannot hold
	// them; the source shows the handler's own refusal.
	{"POST /api/v1/sdk-api/verifications", "public: registered above the SDK group by design (sdkAPIRoute.Bare); the handler verifies the agent's Ed25519 signature over the request"},
	{"GET /api/v1/sdk-api/verifications/:id", "public: registered above the SDK group by design (sdkAPIRoute.Bare); the handler verifies the agent's signed headers and that the event is the agent's"},
	{"POST /api/v1/secrets/resolve", "public: only the ATC and agent signature middlewares stand before it, and both pass an unsigned request on; the handler answers 401 unless one of them set an agent"},
	{"GET /api/v1/mcp-servers/:id/attestations", "public: the agent-side registration, behind PQCAgentMiddleware alone; the handler refuses a caller with no organization and a server of another"},

	// The remediation group. The source registers it "public, rate-limited,
	// no auth" to receive reports from agentpwn and HMA. That reason covers
	// the route that takes a report and none of the other three, which read
	// and change what was stored; the handler, the service and the
	// repository check no caller on any of them.
	{"POST /api/v1/remediation/track", "public: the source registers the group with no auth to take findings from agentpwn and HMA; stores the finding anyone sends"},
	{"POST /api/v1/remediation/remediated", "gap: anyone marks any reporter's finding remediated, with a rescan score and scan ID of their choosing, by the finding ID and agent identifier that /remediation/recent hands out"},
	{"GET /api/v1/remediation/stats", "gap: answers anyone the counts of every stored finding by status, source and severity, with the remediation rate"},
	{"GET /api/v1/remediation/recent", "gap: answers anyone up to 100 full records of every reporter's findings: finding ID, agent identifier, severity, score and metadata"},
}
