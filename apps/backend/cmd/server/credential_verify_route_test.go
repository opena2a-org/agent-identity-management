package main

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

const credentialVerifyPath = "/api/v1/credentials/verify"

// The server mounts POST /api/v1/credentials/verify, once, through
// mountCredentialVerifyRoute: a request without credentials is answered 401,
// where a path the server does not mount is answered 404.
func TestCredentialVerifyIsMounted(t *testing.T) {
	server, _ := strictCensusApp(t)

	req := httptest.NewRequest(http.MethodPost, credentialVerifyPath, strings.NewReader(`{}`))
	req.Header.Set("X-Real-IP", "198.51.100.21")
	resp, err := server.Test(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	alone := fiber.New()
	mountCredentialVerifyRoute(alone.Group("/api/v1"), nil, nil, func(c fiber.Ctx) error { return nil })
	assert.Equal(t, []string{"POST " + credentialVerifyPath}, routesServing(alone, credentialVerifyPath))
	assert.Equal(t, routesServing(alone, credentialVerifyPath), routesServing(server, credentialVerifyPath),
		"a route other than mountCredentialVerifyRoute's is mounted on %s", credentialVerifyPath)
}

// credentialVerifyRouteApp mounts the route alone over db, the API key
// store, and counts the requests that reach its handler.
func credentialVerifyRouteApp(t *testing.T, db *sql.DB) (app *fiber.App, jwtService *auth.JWTService, reached *int) {
	t.Helper()
	t.Setenv("JWT_SECRET", "credential-verify-route-secret-of-32-chars")
	jwtService = auth.NewJWTService()
	app = fiber.New(fiber.Config{ErrorHandler: customErrorHandler})
	reached = new(int)
	mountCredentialVerifyRoute(app.Group("/api/v1"), db, jwtService, func(c fiber.Ctx) error {
		*reached++
		return c.SendStatus(fiber.StatusOK)
	})
	return app, jwtService, reached
}

func postCredentialVerify(t *testing.T, app *fiber.App, bearer string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, credentialVerifyPath, strings.NewReader(`{}`))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := app.Test(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// The route admits a member, a manager and an admin of an organization, and
// refuses a viewer, a request without credentials, an agent's service token
// and a bearer token that is neither a session nor an API key, which is what
// a credential presented as one is: the check is no sign-in.
func TestCredentialVerifyAdmitsAMemberAndRefusesTheRest(t *testing.T) {
	// The API key store holds no key: every lookup finds none.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.MatchExpectationsInOrder(false)
	for i := 0; i < 8; i++ {
		mock.ExpectQuery(`FROM api_keys`).WillReturnError(sql.ErrNoRows)
	}
	app, jwtService, reached := credentialVerifyRouteApp(t, db)
	session := func(role domain.UserRole) string {
		token, err := jwtService.GenerateAccessToken(uuid.NewString(), uuid.NewString(), string(role)+"@example.com", string(role))
		require.NoError(t, err)
		return token
	}

	assert.Equal(t, fiber.StatusUnauthorized, postCredentialVerify(t, app, ""), "no credentials")
	assert.Equal(t, 0, *reached)

	for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleManager, domain.RoleAdmin} {
		before := *reached
		assert.Equal(t, fiber.StatusOK, postCredentialVerify(t, app, session(role)), string(role))
		assert.Equal(t, before+1, *reached, string(role))
	}

	before := *reached
	assert.Equal(t, fiber.StatusForbidden, postCredentialVerify(t, app, session(domain.RoleViewer)), "viewer")
	service, err := jwtService.GenerateServiceToken(uuid.NewString(), uuid.NewString())
	require.NoError(t, err)
	assert.NotEqual(t, fiber.StatusOK, postCredentialVerify(t, app, service), "an agent's service token")
	assert.Equal(t, fiber.StatusUnauthorized, postCredentialVerify(t, app, "eyJhZ2VudElkIjoiYWdlbnRfMSJ9"), "a bearer token that is no session and no API key")
	assert.Equal(t, before, *reached, "a caller that is no member reached the handler")
}

// The route admits an API key the store holds, active, of an agent that may
// act and created by an active member.
func TestCredentialVerifyAdmitsAnAPIKey(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery(`FROM api_keys`).WillReturnRows(
		sqlmock.NewRows([]string{"id", "organization_id", "agent_id", "user_id", "name", "is_active", "expires_at", "status",
			"user_status", "user_role", "user_deleted_at"}).
			AddRow(uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), "a key", true, nil, string(domain.AgentStatusVerified),
				string(domain.UserStatusActive), string(domain.RoleMember), nil))
	mock.ExpectExec(`UPDATE api_keys SET last_used_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	app, _, reached := credentialVerifyRouteApp(t, db)

	assert.Equal(t, fiber.StatusOK, postCredentialVerify(t, app, "aim_live_a-key-the-store-holds"))
	assert.Equal(t, 1, *reached)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// One client is answered 429 once it has sent the general limit in a minute,
// with or without credentials: the limiter is the first handler of the route.
func TestCredentialVerifyIsRateLimited(t *testing.T) {
	server, _ := strictCensusApp(t)
	general, _ := middleware.RateLimitsInForce()

	admitted := 0
	for ; admitted <= general; admitted++ {
		req := httptest.NewRequest(http.MethodPost, credentialVerifyPath, strings.NewReader(`{}`))
		req.Header.Set("X-Real-IP", "198.51.100.22")
		resp, err := server.Test(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		if resp.StatusCode == fiber.StatusTooManyRequests {
			break
		}
	}
	assert.Equal(t, general, admitted, "POST %s did not refuse one client past the general limit", credentialVerifyPath)
}

// The startup line counts the issuers CREDENTIAL_TRUST_ANCHORS names and
// their keys, and names neither; with no value it says no issuer is trusted.
func TestCredentialTrustAnchorsStartupLine(t *testing.T) {
	anchors, line, err := credentialTrustAnchors(config.RegistryConfig{})
	require.NoError(t, err)
	assert.Empty(t, anchors.Issuers)
	assert.Equal(t, "Credential check: no issuer is trusted (CREDENTIAL_TRUST_ANCHORS names none)", line)

	const key = "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	anchors, line, err = credentialTrustAnchors(config.RegistryConfig{CredentialTrustAnchors: `[{"issuerDid":"did:example:issuer","publicKeys":[` +
		`{"algorithm":"Ed25519","publicKeyHex":"` + key + `"},{"algorithm":"Ed25519","publicKeyHex":"` + key + `"}]}]`})
	require.NoError(t, err)
	require.Len(t, anchors.Issuers, 1)
	assert.Len(t, anchors.Issuers[0].Keys, 2)
	assert.Equal(t, "Credential check: issuers trusted: 1, with keys: 2 (CREDENTIAL_TRUST_ANCHORS)", line)
	assert.NotContains(t, line, key)
	assert.NotContains(t, line, "did:example:issuer")

	_, _, err = credentialTrustAnchors(config.RegistryConfig{CredentialTrustAnchors: "did:example:issuer"})
	require.Error(t, err)
}

// Without REGISTRY_URL the server holds no list of another authority, and
// the route is given none: its revocation view then cannot answer.
func TestHeldRevocationListIsNilWithoutARefresher(t *testing.T) {
	assert.Nil(t, heldRevocationList(nil))
}
