package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// The [2.0.0] section of CHANGELOG.md opens with "Moving from 1.0.0", the part
// an operator of 1.0.0 reads to learn what the move needs. The tests in this
// file hold statements of that part to the tree: each one first shows that the
// code is as the statement says, and then that the part says it and names the
// file it was read from. A statement that is cut from the part, or code that
// no longer matches it, is a finding here.

// movingFrom100Heading opens the part inside the release section.
const movingFrom100Heading = "### Moving from 1.0.0"

// movingFrom100Part returns the lines of a release section between the
// "Moving from 1.0.0" heading and the next third-level heading, with each run
// of white space made one space so a phrase is found across a line break. It
// reports whether the section has the heading.
func movingFrom100Part(section string) (string, bool) {
	var part []string
	found, in := false, false
	for _, line := range strings.Split(section, "\n") {
		if strings.HasPrefix(line, "### ") {
			in = strings.TrimSpace(line) == movingFrom100Heading
			found = found || in
			continue
		}
		if in {
			part = append(part, line)
		}
	}
	return strings.Join(strings.Fields(strings.Join(part, " ")), " "), found
}

// movingFrom100Findings returns one line for each phrase the part does not
// hold. An empty result means the part states every one.
func movingFrom100Findings(part string, phrases []string) []string {
	var findings []string
	for _, phrase := range phrases {
		if !strings.Contains(part, phrase) {
			findings = append(findings, "CHANGELOG.md, \"Moving from 1.0.0\": the part does not say "+phrase)
		}
	}
	return findings
}

// requireMovingFrom100States fails when the part of the tree's CHANGELOG.md
// lacks one of the phrases, or when a file the statement names is not in the
// tree or is not named in the part.
func requireMovingFrom100States(t *testing.T, phrases, files []string) {
	t.Helper()
	section, released := changelogReleaseSection(aim03ReadRepoFile(t, "CHANGELOG.md"), "2.0.0")
	require.True(t, released, "CHANGELOG.md has no [2.0.0] section")
	part, found := movingFrom100Part(section)
	require.True(t, found, "the [2.0.0] section of CHANGELOG.md has no %q part", movingFrom100Heading)
	for _, file := range files {
		aim03ReadRepoFile(t, file)
		phrases = append(phrases, "`"+file+"`")
	}
	assert.Empty(t, movingFrom100Findings(part, phrases))
}

// backendSourcesNaming returns the non-test Go files under apps/backend/cmd
// and apps/backend/internal that hold the text.
func backendSourcesNaming(t *testing.T, text string) []string {
	t.Helper()
	backend, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	var holders []string
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(backend, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			content, err := os.ReadFile(p) //nolint:gosec // G304: a path under the backend's own tree
			if err != nil {
				return err
			}
			if strings.Contains(string(content), text) {
				holders = append(holders, p)
			}
			return nil
		})
		require.NoError(t, err)
	}
	return holders
}

func TestMovingFrom100PartAndFindings(t *testing.T) {
	section := strings.Join([]string{
		"### Moving from 1.0.0",
		"",
		"- Set `A_SETTING` before",
		"  the move.",
		"",
		"### Added: something else",
		"",
		"- `B_SETTING` is new.",
	}, "\n")
	part, found := movingFrom100Part(section)
	require.True(t, found)
	assert.Equal(t, "- Set `A_SETTING` before the move.", part)
	assert.Empty(t, movingFrom100Findings(part, []string{"`A_SETTING` before the move"}), "a phrase is found across a line break")
	assert.Equal(t,
		[]string{"CHANGELOG.md, \"Moving from 1.0.0\": the part does not say `B_SETTING`"},
		movingFrom100Findings(part, []string{"`A_SETTING`", "`B_SETTING`"}),
		"a phrase under another heading is not a statement of the part")

	_, found = movingFrom100Part("### Added: something else\n\n- `B_SETTING` is new.")
	assert.False(t, found, "a section without the heading has no such part")
}

// 1.0.0 sent telemetry in plaintext whatever the endpoint was: its main set
// Insecure in the configuration it passed to telemetry.Init. This release's
// main sets neither an endpoint nor that field, so the OTEL_EXPORTER_OTLP_*
// variables decide, and a `host:port` endpoint on a host that is not loopback
// gets TLS (TestResolveTransport_EndpointAndTLS in internal/telemetry holds
// that rule). The part tells the operator of a plaintext collector what to set.
func TestMovingFrom100StatesThePlaintextCollectorStep(t *testing.T) {
	cfg := telemetryConfig()
	require.Empty(t, cfg.Endpoint, "main names an OTLP endpoint, so the variables no longer decide it")
	require.False(t, cfg.Insecure, "main forces a plaintext OTLP connection, as 1.0.0 did")

	requireMovingFrom100States(t,
		[]string{
			"`OTEL_EXPORTER_OTLP_ENDPOINT`",
			"`host:port`",
			"`http://host:port`",
			"`OTEL_EXPORTER_OTLP_INSECURE=true`",
		},
		[]string{"apps/backend/internal/telemetry/transport.go"})
}

// The platform admin routes admit an admin whose address is on
// AIM_PLATFORM_ADMINS only when the start seed or aim-bootstrap made the
// account. The first start marks the listed admins of the seed organization
// and no other, so a listed admin of another organization is refused until
// aim-bootstrap is run for it. The part says so, and names the organization
// and the route by the constants the server uses.
func TestMovingFrom100StatesTheListedPlatformAdminStep(t *testing.T) {
	require.Contains(t, middleware.PlatformAdminRequiredMessage, "aim-bootstrap",
		"the refusal of the platform admin routes no longer names aim-bootstrap")
	marking := aim03ReadRepoFile(t, "apps/backend/cmd/server/auto_init.go")
	require.Contains(t, marking, "organization_id IN (SELECT id FROM organizations WHERE domain = $2)",
		"the first start no longer marks the listed admins of one organization only")
	require.Contains(t, marking, "`, address, adminSeedOrgDomain)",
		"the organization whose listed admins the first start marks is no longer adminSeedOrgDomain")

	requireMovingFrom100States(t,
		[]string{
			"`AIM_PLATFORM_ADMINS`",
			"`" + adminSeedOrgDomain + "`",
			"`GET /api/v1" + onboardingMetricsPath + "`",
			"`403`",
			"`aim-bootstrap`",
		},
		[]string{
			"apps/backend/internal/interfaces/http/middleware/platform_admin_allowlist.go",
			"apps/backend/cmd/server/auto_init.go",
			"apps/backend/internal/application/registration_service.go",
			"docs/DEPLOYMENT.md",
		})
}

// 1.0.0 registered four community-intelligence routes and an admin push
// trigger. No source of this release's backend names the path, and the part
// lists each route. It writes the path and then the method: the tests that
// hold the Markdown to the backend's routes read a method followed by a path
// as a request a reader can make, and these answer nothing now.
func TestMovingFrom100ListsTheRemovedCommunityIntelligenceRoutes(t *testing.T) {
	require.Empty(t, backendSourcesNaming(t, "community-intelligence"),
		"a backend source names a community-intelligence path, so the routes are not all removed")
	require.NotEmpty(t, backendSourcesNaming(t, `v1.Group("/admin")`),
		"positive control: the scan of the backend's sources finds nothing at all")

	requireMovingFrom100States(t,
		[]string{
			"`/api/v1/community-intelligence/enable` (POST)",
			"`/api/v1/community-intelligence/disable` (POST)",
			"`/api/v1/community-intelligence/status` (GET)",
			"`/api/v1/community-intelligence/benchmarks` (GET)",
			"`/api/v1/admin/community-intelligence/push` (POST)",
		},
		[]string{"apps/backend/cmd/server/main.go"})
}

// 1.0.0 served the families aim_trust_score and aim_mcp_attestations_total,
// and the gauge aim_mcp_servers_total. This release registers none of the
// three, and the part names each one.
func TestMovingFrom100ListsTheRemovedMetricFamilies(t *testing.T) {
	const registry = "apps/backend/internal/infrastructure/metrics/prometheus.go"
	registered := map[string]bool{}
	for _, m := range regexp.MustCompile(`Name:\s+"([a-z_]+)"`).FindAllStringSubmatch(aim03ReadRepoFile(t, registry), -1) {
		registered[m[1]] = true
	}
	require.True(t, registered["aim_trust_score_distribution"], "positive control: %s registers no aim_trust_score_distribution", registry)
	require.True(t, registered["aim_mcp_servers"], "positive control: %s registers no aim_mcp_servers", registry)
	for _, removed := range []string{"aim_trust_score", "aim_mcp_attestations_total", "aim_mcp_servers_total"} {
		require.False(t, registered[removed], "%s registers %s, which the part says is removed", registry, removed)
	}

	requireMovingFrom100States(t,
		[]string{
			"`aim_trust_score`",
			"`aim_mcp_attestations_total`",
			"`aim_mcp_servers_total`",
			"`aim_trust_score_distribution`",
		},
		[]string{registry})
}

// The API reads no cookie and the dashboard's gate opens a page from the
// sign-in it stores, so an earlier dashboard, which opens pages only with the
// access_token cookie, sends every visitor to sign-in against this API. The
// part states the order: the dashboard with or before the API.
func TestMovingFrom100StatesTheDashboardWithOrBeforeTheAPIStep(t *testing.T) {
	const (
		apiSessionReader = "apps/backend/internal/interfaces/http/middleware/auth.go"
		dashboardGate    = "apps/web/components/route-gate.tsx"
	)
	require.NotContains(t, aim03ReadRepoFile(t, apiSessionReader), "Cookie")
	gate := aim03ReadRepoFile(t, dashboardGate)
	require.Contains(t, gate, "export function gateVerdict(pathname: string, token: string | null | undefined)")
	require.Contains(t, gate, "api.getToken()")
	for _, cookieRead := range []string{"document.cookie", "cookies()", "cookies.get("} {
		require.NotContains(t, gate, cookieRead)
	}

	requireMovingFrom100States(t,
		[]string{
			"upgrade the dashboard with or before the API",
			"every earlier dashboard opens pages only when the `access_token` cookie is present",
			"sends visitors back to sign-in without it",
			"`gateVerdict`",
		},
		[]string{apiSessionReader, dashboardGate})
}

// The answer of GET /api/v1/status has no oauth member in features, whatever
// GOOGLE_CLIENT_ID holds, and the part lists the member as removed.
func TestMovingFrom100ListsTheRemovedOAuthFeatureMember(t *testing.T) {
	const source = "apps/backend/cmd/server/status_route.go"
	t.Setenv("GOOGLE_CLIENT_ID", "a-client-id-made-for-this-test")
	features, ok := reportedVersionGet(t, reportedVersionApp(), "/api/v1/status")["features"].(map[string]any)
	require.True(t, ok, "GET /api/v1/status answers no features object")
	require.NotEmpty(t, features)
	require.NotContains(t, features, "oauth")
	require.NotContains(t, aim03ReadRepoFile(t, source), `"oauth"`)

	requireMovingFrom100States(t,
		[]string{"`features`", "`GET /api/v1/status`", "no longer has an `oauth` member"},
		[]string{source})
}

// An entry of GET /api/v1/revocations carries agentId and reason and neither
// name nor revokedAt, and the part lists both fields as removed.
func TestMovingFrom100ListsTheFieldsRemovedFromTheRevocationList(t *testing.T) {
	const source = "apps/backend/internal/interfaces/http/handlers/lifecycle_handler.go"
	_, handler, found := strings.Cut(aim03ReadRepoFile(t, source), "func (h *LifecycleHandler) GetRevocationList(")
	require.True(t, found, "%s has no GetRevocationList", source)
	handler, _, _ = strings.Cut(handler, "\nfunc ")
	fields := regexp.MustCompile("json:\"([^\",]+)").FindAllStringSubmatch(handler, -1)
	var names []string
	for _, field := range fields {
		names = append(names, field[1])
	}
	require.Equal(t, []string{"agentId", "reason"}, names, "the fields of a revocation list entry")

	requireMovingFrom100States(t,
		[]string{"`GET /api/v1/revocations`", "no longer carry `name` or `revokedAt`", "`GetRevocationList`"},
		[]string{source})
}

// The walk of the [2.0.0] section: an entry that removes or renames a route,
// a field, a metric, a setting, a flag or a default has a line in the part.
// Each row names the file the line was read from, a text that file holds while
// the line is true, a text it must not hold, and the words of the line.
func TestMovingFrom100HasALineForEachRemovalTheSectionNames(t *testing.T) {
	const handlers = "apps/backend/internal/interfaces/http/handlers/"
	for _, line := range []struct {
		file, holds, lacks string
		phrases            []string
	}{
		{"apps/web/lib/redirects.ts", `{ source: "/dashboard/api-keys", destination: "/dashboard/credentials" }`, "",
			[]string{"`/dashboard/api-keys` and `/dashboard/sdk-tokens` answer with a 308 redirect to `/dashboard/credentials`", "`/dashboard/agents/:id/success`"}},
		{"apps/web/next.config.ts", "unoptimized: true", `source: "/metrics"`,
			[]string{"The dashboard no longer proxies `/metrics` to the backend", "`/_next/image` returns 404"}},
		{"apps/web/lib/api.ts", "", "testMCPConnection",
			[]string{"`testMCPConnection`, `healthCheckMCP` and `deleteA2AAgentCard` are removed", "`Test Connection` and `Run Health Check`"}},
		{"apps/web/lib/api.ts", "", "deleteA2AAgentCard", nil},
		{"apps/backend/internal/infrastructure/metrics/prometheus.go", `const unmatchedPathLabel = "unmatched"`, "",
			[]string{"The `path` label of `aim_http_requests_total` and `aim_http_request_duration_seconds`", "`unmatched`"}},
		{"apps/backend/internal/application/webhook_service.go", `req.Header.Set("X-Webhook-Timestamp", timestamp)`, "",
			[]string{"`X-Webhook-Signature: v1=<hex>`", "The bare-hex form, the HMAC of the body alone, is no longer sent, and no compatibility mode keeps it"}},
		{handlers + "webhook_handler.go", `"unknown field: "`, "",
			[]string{"A subscription to an unknown event or with an unknown field is refused"}},
		{"apps/backend/internal/infrastructure/utils/egress_client.go", "http.ErrUseLastResponse", "",
			[]string{"follow no redirect", "needs to be registered with its final URL"}},
		{handlers + "a2a_handler.go", "cardUrl or cardData is required: this route replaces the agent card", "",
			[]string{"`PUT /api/v1/a2a/cards/:id` replaces the agent card document"}},
		{handlers + "a2a_failures.go", "fiber.StatusMethodNotAllowed", "",
			[]string{"`PUT /api/v1/a2a/trust/:id` answers 405"}},
		{handlers + "trust_score_handler.go", "score.IsUnscored()", "",
			[]string{"`\"score\": null` for an unscored agent"}},
		{handlers + "agent_handler.go", `"agentStatusTransitionRefused"`, "lastCapabilityCheckAt",
			[]string{"`agentStatusTransitionRefused`", "`lastCapabilityCheckAt`, `lastHeartbeat` and `keyRotationGraceUntil` are no longer in these three responses"}},
		{handlers + "oauth_token_handler.go", "Assertion is missing a valid exp claim", "",
			[]string{"`POST /api/v1/oauth/token` requires `aud` and `exp`", "has to sign `AIM_BASE_URL`"}},
		{"apps/backend/cmd/server/main.go", `agentsHeld.Get("/:id/credentials", middleware.MemberMiddleware(), h.Agent.GetCredentials)`, "",
			[]string{"`GET /api/v1/agents/:id/credentials` and `GET /api/v1/agents/:id/sdk` require a signed-in member"}},
		{"apps/backend/cmd/server/main.go", `agentsHeld.Get("/:id/sdk", middleware.MemberMiddleware(), h.Agent.DownloadSDK)`, "", nil},
		{"apps/backend/cmd/server/main.go", `public.Post("/agents/register", middleware.MemberUnlessAnonymousMiddleware(), h.PublicAgent.Register)`, "",
			[]string{"`POST /api/v1/public/agents/register` answers 401 without a user access token"}},
		{handlers + "verification_handler.go", `ExecutionOutcomeNotAcceptedCode = "executionOutcomeNotAccepted"`, "",
			[]string{"`/result` no longer writes the decision", "`jit_access: true`"}},
		{handlers + "detection_handler.go", "c.SendStatus(fiber.StatusNoContent)", "",
			[]string{"`GET /api/v1/detection/agents/:id/capabilities/latest` answers 204"}},
		{handlers + "sdk_token_handler.go", "camelCase", "",
			[]string{"`parent_token` and `rotated_from` are `parentToken` and `rotatedFrom`"}},
		{handlers + "aip_handler.go", "providerDid", "did:aip:provider_opena2a",
			[]string{"`providerDid` is `did:web:` followed by the host of `FRONTEND_URL`"}},
		{"apps/backend/internal/application/device_auth_service.go", "const defaultPollInterval = 10", "",
			[]string{"a poll interval of 10 seconds"}},
		{handlers + "pagination.go", "func ParsePaginationWithDefaults(", "",
			[]string{"A `limit` above 100 is read as 100", "an `offset` above 10000 as 10000 on all four"}},
		{"apps/backend/internal/infrastructure/auth/jwt.go", `getEnv("SDK_TOKEN_FAMILY_MAX_AGE", "8760h")`, "",
			[]string{"`JWT_SESSION_MAX_AGE` (8 hours by default)", "`SDK_TOKEN_FAMILY_MAX_AGE` (`8760h` by default)"}},
		{"apps/backend/internal/interfaces/http/middleware/rate_limit.go", `os.Getenv("ENVIRONMENT") == "test"`, `== "development"`,
			[]string{"only `ENVIRONMENT=test` still raises both limits tenfold", "the rightmost `X-Forwarded-For` hop that is not in `TRUSTED_PROXIES`"}},
		{"apps/backend/internal/application/fga_engine.go", "onUnavailable", "",
			[]string{"`contextRules.onUnavailable`"}},
		{"apps/backend/internal/config/config.go", `getEnv("ATC_CRL_ENDPOINT", "")`, "",
			[]string{"`ATC_CRL_ENDPOINT` has no default"}},
		{"apps/backend/internal/application/registry_bridge_service.go", "!org.CommunityIntelligenceEnabled", "",
			[]string{"The variable alone sends nothing"}},
		{"apps/backend/cmd/server/auto_init.go", "ADMIN_PASSWORD not applied", "",
			[]string{"`ADMIN_PASSWORD` seeds the first administrator and no longer resets a changed password"}},
		{"infrastructure/docker/Dockerfile.frontend", "", "ARG NEXT_PUBLIC_API_URL",
			[]string{"The `aim-dashboard` image takes no `NEXT_PUBLIC_API_URL` build argument", "`FRONTEND_API_URL`"}},
		{"apps/web/lib/runtime-config.ts", `export const API_URL_VARIABLE = "NEXT_PUBLIC_API_URL";`, "", nil},
		{"apps/backend/internal/application/registration_service.go", "sha256.Sum256([]byte(resetToken))", "",
			[]string{"a reset link sent before the upgrade stops working"}},
		{"apps/backend/internal/application/atc_issuance_service.go", "", "",
			[]string{"until the issuer signs with both suites and reads the 0-100 scale"}},
		{"apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql", "", "", []string{"migration 104 rescales existing rows"}},
		{"apps/backend/migrations/106_convert_naked_timestamps_to_timestamptz.sql", "TIMESTAMPTZ", "", []string{"`TIMESTAMPTZ`"}},
		{"apps/backend/migrations/112_trust_score_low_threshold_key_and_scale.sql", "trust_threshold", "",
			[]string{"'Critical Trust Score Block' blocks an evaluable agent below 0.50 (it blocked below 0.30)"}},
		{"apps/backend/migrations/114_rescale_mcp_policy_min_trust_score.sql", "minTrustScore", "", []string{"`rules.minTrustScore`"}},
		{"apps/backend/internal/application/mcp_trust_rescore.go", "mcp_trust_rescored_after_scale_migration", "",
			[]string{"MCP servers registered before the upgrade get a calculated trust score"}},
		{"apps/web/lib/content-security-policy.ts", "frame-ancestors", "", []string{"pass the public host name on in `Host`"}},
		{"apps/backend/internal/crypto/signing_keys.go", `PurposeATCIssuer SigningPurpose = "atc-issuer"`, "",
			[]string{"must pin the `atc-issuer` key from `/.well-known/jwks.json` instead"}},
		{"docs/security/token-rotation.md", "", "", []string{"valid for 90 days instead of 365"}},
	} {
		source := aim03ReadRepoFile(t, line.file)
		if line.holds != "" {
			assert.Contains(t, source, line.holds, "%s no longer holds the text its line of the part was read from", line.file)
		}
		if line.lacks != "" {
			assert.NotContains(t, source, line.lacks, "%s holds a text its line of the part says is gone", line.file)
		}
		requireMovingFrom100States(t, line.phrases, []string{line.file})
	}
	for _, compose := range []struct{ file, holds, lacks string }{
		{"docker-compose.quickstart.yml", `"127.0.0.1:${AIM_BACKEND_PORT:-8080}:8080"`, ""},
		{"docker-compose.yml", "NEXT_PUBLIC_API_URL=${FRONTEND_API_URL:-", ""},
	} {
		assert.Contains(t, aim03ReadRepoFile(t, compose.file), compose.holds)
		requireMovingFrom100States(t, nil, []string{compose.file})
	}
	_, err := os.Stat(filepath.Join("..", "..", "scripts", "approval"))
	assert.True(t, os.IsNotExist(err), "apps/backend/scripts/approval is back")
	requireMovingFrom100States(t,
		[]string{"The backend scripts that approved registrations and signed admin tokens outside the service are removed", "`apps/backend/scripts`"}, nil)
}

// One list holds the two pages that tell an operator of 1.0.0 what the move
// needs: "Moving from 1.0.0" in CHANGELOG.md and, in the release notes,
// "Changes that need action" with "Also removed, renamed or changed since
// 1.0.0". Each item of either page carries a key of movingFrom100Keys, in the
// same visible form on both pages. The tests below fail, naming the key, when
// a key is on one page and not on the other, and fail, naming the line, when
// an item carries no key: a new item gets a key in the list, and the key then
// has to be on both pages.
//
// The limit of this check: an item that carries only the key of another item
// passes. A new item needs a key of its own in the list.

const (
	releaseNotesNeedActionHeading  = "### Changes that need action"
	releaseNotesAlsoChangedHeading = "### Also removed, renamed or changed since 1.0.0"
	// movingFrom100MigrationsGroup opens the one list of the part that states
	// how the migrations run. Its items are neither a step by hand nor a thing
	// removed, renamed or newly required, so they need no key; a key the notes
	// carry may still be found in them.
	movingFrom100MigrationsGroup = "Migrations:"
	// releaseNotesCitation opens the end of an item of the notes, which names
	// the CHANGELOG.md heading behind it. A key is read before it, so a name
	// that only the cited heading holds is not the item's key.
	releaseNotesCitation = " CHANGELOG: "
)

// movingFrom100Keys is the list. A key is a setting, a route, a field, a code,
// a metric or a file name in code marks, or a fixed phrase where the item has
// no such name.
var movingFrom100Keys = []string{
	// Settings that are required, and what the start checks.
	"`KEYVAULT_MASTER_KEY`",
	"`METRICS_AUTH_TOKEN`",
	"`JWT_SECRET`",
	"`POSTGRES_PASSWORD`",
	// Metrics and telemetry.
	"`METRICS_LISTEN_ADDR`",
	"`aim_mcp_servers_total`",
	"`aim_trust_score`",
	"`aim_mcp_attestations_total`",
	"`aim_http_requests_total`",
	"The dashboard no longer proxies `/metrics`",
	"`OTEL_EXPORTER_OTLP_INSECURE=true`",
	// Sign-in, sessions and credentials.
	"`Authorization`",
	"`typ`",
	"`passwordChangeRequired`",
	"`JWT_SESSION_MAX_AGE`",
	"`SDK_TOKEN_FAMILY_MAX_AGE`",
	"valid for 90 days instead of 365",
	"reset link sent before the upgrade stops working",
	"`ADMIN_PASSWORD`",
	"`DEFAULT_ADMIN_PASSWORD`",
	"`docker compose run --rm bootstrap`",
	"`AIM_PLATFORM_ADMINS`",
	"`aim-bootstrap`",
	"The backend scripts that approved registrations and signed admin tokens",
	"`POST /api/v1/admin/registration-requests/:id/approve`",
	// Agents and their credentials.
	"accepts the CBOR ATC only",
	"`hybridSignatureRequired`",
	"`POST /api/v1/agents/:id/hybrid-mode`",
	"`agent_path_mismatch`",
	"`agentStatusTransitionRefused`",
	"`keyRotationGraceUntil`",
	"`POST /api/v1/agents/:id/atc`",
	"`atc-issuer`",
	"`POST /api/v1/public/agents/register`",
	"`GET /api/v1/agents/:id/credentials`",
	"`GET /api/v1/agents/:id/activity`",
	"`GET /api/v1/agents/:id/audit-logs`",
	"`Agent private key migration to v2`",
	"Stop every 1.0.0 instance before the first 2.0.0 instance starts",
	"back up the database",
	// Routes, fields and answers.
	"`verificationEventWriteNotAccepted`",
	"`/api/v1/community-intelligence/enable`",
	"`/api/v1/community-intelligence/disable`",
	"`/api/v1/community-intelligence/status`",
	"`/api/v1/community-intelligence/benchmarks`",
	"`/api/v1/admin/community-intelligence/push`",
	"`oauth`",
	"`revokedAt`",
	"`PUT /api/v1/a2a/cards/:id`",
	"`PUT /api/v1/a2a/trust/:id`",
	"`\"score\": null`",
	"`rules.minTrustScore`",
	"`trust_score_low`",
	"MCP servers registered before the upgrade get a calculated trust score",
	"`aud`",
	"`AIM_BASE_URL`",
	"Service tokens carry their own issuer and no role",
	"`/result`",
	"`jit_access: true`",
	"`GET /api/v1/detection/agents/:id/capabilities/latest`",
	"`parentToken`",
	"`providerDid`",
	"`/.well-known/aip`",
	"`POST /api/v1/oauth/device/code`",
	"`offset`",
	"`TRUSTED_PROXIES`",
	"`ENVIRONMENT=development`",
	"`contextRules.onUnavailable`",
	"`ATC_CRL_ENDPOINT`",
	"`REGISTRY_BRIDGE_ENABLED=true`",
	"`PUT /api/v1/admin/registry-contribution`",
	"`users.password_reset_expires`",
	"`TIMESTAMPTZ`",
	// Webhooks and outbound requests.
	"`X-Webhook-Signature: v1=<hex>`",
	"subscription to an unknown event or with an unknown field is refused",
	"`POST /api/v1/webhooks/:id/rotate-secret`",
	"requests follow no redirect",
	// The dashboard, the images and the compose files.
	"the dashboard with or before the API",
	"`/dashboard/admin/compliance`",
	"`/dashboard/api-keys`",
	"`/dashboard/agents/:id/success`",
	"`/_next/image`",
	"`testMCPConnection`",
	"`NEXT_PUBLIC_API_URL`",
	"`FRONTEND_API_URL`",
	"`-frontend`",
	"`docker-compose.quickstart.yml`",
	"`HOST`",
	"`edge`",
}

// releaseItem is one list item of a page: the file and the line it begins at,
// its text with each run of white space made one space, and whether it has to
// carry a key.
type releaseItem struct {
	file     string
	line     int
	text     string
	needsKey bool
}

var releaseItemStart = regexp.MustCompile(`^(- |\d+\. )`)

// releaseItems returns the list items under the third-level headings named, in
// the lines of a page from the line first to the line before end (1-based; end
// 0 means the last line). An item is a line that begins "- " or a number and a
// full stop, with the indented lines that follow it. cut, when not empty, ends
// an item's text where it first appears. An item under a line that is exactly
// keyless needs no key.
func releaseItems(file, content string, first, end int, headings []string, cut, keyless string) []releaseItem {
	var items []releaseItem
	var current *releaseItem
	in, needsKey := false, true
	flush := func() {
		if current == nil {
			return
		}
		current.text = strings.Join(strings.Fields(current.text), " ")
		if cut != "" {
			current.text, _, _ = strings.Cut(current.text, cut)
		}
		items = append(items, *current)
		current = nil
	}
	for i, line := range strings.Split(content, "\n") {
		n := i + 1
		if n < first || (end > 0 && n >= end) {
			continue
		}
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "#"):
			flush()
			in, needsKey = false, true
			for _, heading := range headings {
				in = in || strings.TrimSpace(line) == heading
			}
		case !in:
		case releaseItemStart.MatchString(line):
			flush()
			current = &releaseItem{file: file, line: n, text: line, needsKey: needsKey}
		case current != nil && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && strings.TrimSpace(line) != "":
			current.text += " " + line
		default:
			flush()
			if strings.TrimSpace(line) != "" {
				needsKey = strings.TrimSpace(line) != keyless
			}
		}
	}
	flush()
	return items
}

// movingFrom100Items returns the items of the "Moving from 1.0.0" part of the
// [2.0.0] section of a changelog, with their lines in the whole file.
func movingFrom100Items(changelog string) []releaseItem {
	first, end := 0, 0
	for i, line := range strings.Split(changelog, "\n") {
		m := changelogReleaseHeading.FindStringSubmatch(strings.TrimRight(line, "\r"))
		switch {
		case m == nil:
		case m[1] == "2.0.0":
			first = i + 1
		case first > 0 && end == 0:
			end = i + 1
		}
	}
	if first == 0 {
		return nil
	}
	return releaseItems("CHANGELOG.md", changelog, first, end, []string{movingFrom100Heading}, "", movingFrom100MigrationsGroup)
}

// releaseNotesMoveItems returns the items of the two parts of the release
// notes that the list holds to "Moving from 1.0.0".
func releaseNotesMoveItems(notes string) []releaseItem {
	return releaseItems(platform200ReleaseNotes, notes, 0, 0,
		[]string{releaseNotesNeedActionHeading, releaseNotesAlsoChangedHeading}, releaseNotesCitation, "")
}

// releaseItemLine returns the line of the first item that carries the key, and
// 0 when none does.
func releaseItemLine(items []releaseItem, key string) int {
	for _, item := range items {
		if strings.Contains(item.text, key) {
			return item.line
		}
	}
	return 0
}

// movingFrom100KeyFindings returns one line for each key that one page carries
// and the other does not, each key no page carries, and each item that has to
// carry a key and carries none of the list.
func movingFrom100KeyFindings(moving, notes []releaseItem, keys []string) []string {
	var findings []string
	for _, key := range keys {
		inMoving, inNotes := releaseItemLine(moving, key), releaseItemLine(notes, key)
		switch {
		case inMoving == 0 && inNotes == 0:
			findings = append(findings, fmt.Sprintf("key %s: no item of either page carries it; take it out of movingFrom100Keys or write its item on both pages", key))
		case inMoving == 0:
			findings = append(findings, fmt.Sprintf("key %s: %s:%d carries it, and no item of \"Moving from 1.0.0\" in CHANGELOG.md does", key, platform200ReleaseNotes, inNotes))
		case inNotes == 0:
			findings = append(findings, fmt.Sprintf("key %s: CHANGELOG.md:%d carries it, and no item of %s under \"Changes that need action\" or \"Also removed, renamed or changed since 1.0.0\" does", key, inMoving, platform200ReleaseNotes))
		}
	}
	for _, item := range append(append([]releaseItem{}, moving...), notes...) {
		if !item.needsKey {
			continue
		}
		carries := false
		for _, key := range keys {
			carries = carries || strings.Contains(item.text, key)
		}
		if !carries {
			begins := item.text
			if len(begins) > 80 {
				begins = begins[:80]
			}
			findings = append(findings, fmt.Sprintf("%s:%d: the item that begins %q carries no key of movingFrom100Keys; give it a key, add the key to the list and write the item on the other page", item.file, item.line, begins))
		}
	}
	return findings
}

func TestMovingFrom100KeyFindings(t *testing.T) {
	changelog := strings.Join([]string{
		"## [Unreleased]",
		"",
		"### Moving from 1.0.0",
		"",
		"- `NOT_OF_THIS_RELEASE` is under another release.",
		"",
		"## [2.0.0] - 2026-12-29",
		"",
		"### Moving from 1.0.0",
		"",
		"Migrations:",
		"",
		"- They run by themselves, and one makes a column `A_TYPE`.",
		"",
		"Removed or renamed:",
		"",
		"- `A_SETTING` is",
		"  removed.",
		"- A route answers 410.",
		"",
		"By hand, and when:",
		"",
		"1. Before the move, set `B_SETTING`.",
		"",
		"### Added: something else",
		"",
		"- `C_SETTING` is new.",
		"",
		"## [1.0.0] - 2026-06-01",
	}, "\n")
	notes := strings.Join([]string{
		"### Changes that need action",
		"",
		"An opening line that is no item.",
		"",
		"- **A setting.** `A_SETTING` is removed. CHANGELOG: *Removed: `B_SETTING`*.",
		"- **A step.** `D_SETTING` is to be set. CHANGELOG: *Added: a setting*.",
		"",
		"### Also removed, renamed or changed since 1.0.0",
		"",
		"- A column is of `A_TYPE`.",
		"",
		"### Added for operators",
		"",
		"- `B_SETTING` is named under a heading the list does not read.",
	}, "\n")

	moving := movingFrom100Items(changelog)
	require.Len(t, moving, 4)
	assert.Equal(t, releaseItem{file: "CHANGELOG.md", line: 13, text: "- They run by themselves, and one makes a column `A_TYPE`."}, moving[0],
		"an item of the migrations list needs no key")
	assert.Equal(t, releaseItem{file: "CHANGELOG.md", line: 17, text: "- `A_SETTING` is removed.", needsKey: true}, moving[1])
	assert.Equal(t, 23, moving[3].line)

	noteItems := releaseNotesMoveItems(notes)
	require.Len(t, noteItems, 3)
	assert.Equal(t, "- **A setting.** `A_SETTING` is removed.", noteItems[0].text, "the cited heading is not part of the item")

	assert.Equal(t, []string{
		"key `B_SETTING`: CHANGELOG.md:23 carries it, and no item of docs/releases/platform-v2.0.0.md under \"Changes that need action\" or \"Also removed, renamed or changed since 1.0.0\" does",
		"key `D_SETTING`: docs/releases/platform-v2.0.0.md:6 carries it, and no item of \"Moving from 1.0.0\" in CHANGELOG.md does",
		"key `E_SETTING`: no item of either page carries it; take it out of movingFrom100Keys or write its item on both pages",
		"CHANGELOG.md:19: the item that begins \"- A route answers 410.\" carries no key of movingFrom100Keys; give it a key, add the key to the list and write the item on the other page",
	}, movingFrom100KeyFindings(moving, noteItems, []string{"`A_SETTING`", "`A_TYPE`", "`B_SETTING`", "`D_SETTING`", "`E_SETTING`"}))
}

// TestMovingFrom100AndTheReleaseNotesCarryTheSameKeys holds the two pages of
// the tree to the list, and logs the line of each key on each page.
func TestMovingFrom100AndTheReleaseNotesCarryTheSameKeys(t *testing.T) {
	moving := movingFrom100Items(aim03ReadRepoFile(t, "CHANGELOG.md"))
	notes := releaseNotesMoveItems(aim03ReadRepoFile(t, platform200ReleaseNotes))
	require.NotEmpty(t, moving, "CHANGELOG.md has no item under %q in its [2.0.0] section", movingFrom100Heading)
	require.NotEmpty(t, notes, "%s has no item under its two headings", platform200ReleaseNotes)

	findings := movingFrom100KeyFindings(moving, notes, movingFrom100Keys)
	assert.Empty(t, findings, "the two pages do not carry the same keys:\n%s", strings.Join(findings, "\n"))
	for _, key := range movingFrom100Keys {
		t.Logf("| %s | %d | %d |", key, releaseItemLine(moving, key), releaseItemLine(notes, key))
	}
}

// TestMovingFrom100KeysNameAnItemCutFromOnePage shows the list failing on the
// pages of the tree: with the items on hybrid mode cut from a copy of "Moving
// from 1.0.0", the findings name the two keys the release notes still carry,
// and with the item cut from a copy of the release notes they name the same
// two keys from the other side.
func TestMovingFrom100KeysNameAnItemCutFromOnePage(t *testing.T) {
	moving := movingFrom100Items(aim03ReadRepoFile(t, "CHANGELOG.md"))
	notes := releaseNotesMoveItems(aim03ReadRepoFile(t, platform200ReleaseNotes))
	without := func(items []releaseItem) []releaseItem {
		var kept []releaseItem
		for _, item := range items {
			if !strings.Contains(item.text, "hybrid mode") {
				kept = append(kept, item)
			}
		}
		return kept
	}
	require.Less(t, len(without(moving)), len(moving), "no item of \"Moving from 1.0.0\" speaks of hybrid mode")
	require.Less(t, len(without(notes)), len(notes), "no item of the release notes speaks of hybrid mode")

	hybridKeys := []string{"`hybridSignatureRequired`", "`POST /api/v1/agents/:id/hybrid-mode`"}
	cutFromMoving := movingFrom100KeyFindings(without(moving), notes, movingFrom100Keys)
	cutFromNotes := movingFrom100KeyFindings(moving, without(notes), movingFrom100Keys)
	require.Len(t, cutFromMoving, len(hybridKeys))
	require.Len(t, cutFromNotes, len(hybridKeys))
	for i, key := range hybridKeys {
		assert.True(t, strings.HasPrefix(cutFromMoving[i], "key "+key+": "+platform200ReleaseNotes+":"), cutFromMoving[i])
		assert.Contains(t, cutFromMoving[i], "no item of \"Moving from 1.0.0\" in CHANGELOG.md does")
		assert.True(t, strings.HasPrefix(cutFromNotes[i], "key "+key+": CHANGELOG.md:"), cutFromNotes[i])
	}
}

// Validate returns five errors and no sixth: three on JWT_SECRET, one on a
// KEYVAULT_MASTER_KEY that is a known development value, and one on
// POSTGRES_PASSWORD for a production server with a remote database host. The
// part names each, so a check added to Validate is a finding here until the
// part says it.
func TestMovingFrom100NamesEachCheckValidateMakes(t *testing.T) {
	const source = "apps/backend/internal/config/config.go"
	_, validate, found := strings.Cut(aim03ReadRepoFile(t, source), "func (c *Config) Validate() error {")
	require.True(t, found, "%s has no Validate", source)
	validate, _, _ = strings.Cut(validate, "\n}\n")
	var refusals []string
	for _, m := range regexp.MustCompile(`return (?:fmt\.Errorf|insecureSecretError)\("([^"]+)"`).FindAllStringSubmatch(validate, -1) {
		refusals = append(refusals, m[1])
	}
	require.Equal(t, []string{
		"JWT_SECRET is required",
		"JWT_SECRET must be at least 32 characters",
		"JWT_SECRET",
		"KEYVAULT_MASTER_KEY",
		"POSTGRES_PASSWORD is weak or empty for a remote host; generate one with `openssl rand -base64 24`",
	}, refusals, "the errors Validate returns")
	require.Equal(t, strings.Count(validate, "return ")-1, len(refusals), "Validate has a return this test does not read")
	require.Contains(t, validate, `c.Server.Environment == "production"`)
	require.Contains(t, validate, `c.Database.Password == "postgres" || c.Database.Password == ""`)
	require.Contains(t, validate, `!strings.Contains(c.Database.Host, "localhost") && !strings.Contains(c.Database.Host, "127.0.0.1")`)

	requireMovingFrom100States(t,
		[]string{
			"`JWT_SECRET` was required by 1.0.0 too",
			"a `KEYVAULT_MASTER_KEY` of 32 zero bytes",
			"`Validate` also stops a server whose `JWT_SECRET` is shorter than 32 characters",
			"When `ENVIRONMENT` is `production` it stops a server whose `POSTGRES_PASSWORD` is empty or `postgres` while `POSTGRES_HOST` holds neither `localhost` nor `127.0.0.1`",
			"`POSTGRES_PASSWORD is weak or empty for a remote host`",
		},
		[]string{source})
}

// An agent in hybrid mode is refused when it signs with Ed25519 alone, and
// the part says so with the code of the refusal, the routes and the step by
// hand.
func TestMovingFrom100StatesTheHybridModeRefusal(t *testing.T) {
	const (
		reason  = "apps/backend/internal/agentauth/agentauth.go"
		both    = "apps/backend/internal/interfaces/http/middleware/pqc_agent_auth.go"
		alone   = "apps/backend/internal/interfaces/http/middleware/ed25519_agent_auth.go"
		routing = "apps/backend/cmd/server/main.go"
	)
	require.Contains(t, aim03ReadRepoFile(t, reason), `HybridRequiredReason = "hybridSignatureRequired"`)
	require.Contains(t, aim03ReadRepoFile(t, both), "if agentauth.RequiresHybrid(verified) && !pqc.IsHybridAlgorithm(alg) {")
	require.Contains(t, aim03ReadRepoFile(t, alone), "if agentauth.RequiresHybrid(verified) {")
	require.Contains(t, aim03ReadRepoFile(t, routing), `agentsHeld.Post("/:id/hybrid-mode", middleware.MemberMiddleware(), h.Agent.SetHybridMode)`)

	requireMovingFrom100States(t,
		[]string{
			"An agent whose hybrid mode is on is refused when it signs with Ed25519 alone; 1.0.0 admitted it",
			"`Ed25519+ML-DSA-44`, `Ed25519+ML-DSA-65` or `Ed25519+ML-DSA-87`",
			"`POST /api/v1/oauth/token`, `POST /api/v1/sdk-api/verifications`, `GET /api/v1/sdk-api/verifications/:id` and `POST /api/v1/a2a/verify`",
			"a 401 with the `reasonCode` `hybridSignatureRequired`",
			"turn its hybrid mode off with `POST /api/v1/agents/:id/hybrid-mode`",
		},
		[]string{reason, both, alone})
}

// A webhook's secret is returned when the webhook is made and when its secret
// is rotated, and the step by hand says to rotate the secret of a webhook made
// on 1.0.0 before its receiver checks signatures.
func TestMovingFrom100StatesTheWebhookSecretRotationStep(t *testing.T) {
	const handler = "apps/backend/internal/interfaces/http/handlers/webhook_handler.go"
	require.Contains(t, aim03ReadRepoFile(t, "apps/backend/cmd/server/main.go"),
		`webhooks.Post("/:id/rotate-secret", middleware.ManagerMiddleware(), h.Webhook.RotateWebhookSecret)`)
	source := aim03ReadRepoFile(t, handler)
	require.Contains(t, source, "return c.JSON(WebhookSecretResponse{ID: webhookID, Secret: secret})")
	require.Contains(t, source, "JSON(WebhookCreatedResponse{Webhook: webhook, Secret: webhook.Secret})")

	requireMovingFrom100States(t,
		[]string{
			"`POST /api/v1/webhooks/:id/rotate-secret` stores a new one and returns it once",
			"For a webhook made on 1.0.0, first rotate its secret with `POST /api/v1/webhooks/:id/rotate-secret` and give the receiver the `secret` of the answer",
			"Then the webhook's receiver checks the `v1=` signature",
			"`RotateWebhookSecret`",
		},
		[]string{handler})
}
