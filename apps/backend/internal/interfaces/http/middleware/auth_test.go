package middleware

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// inMemRevocationStore is a test double for auth.RevocationStore.
type inMemRevocationStore struct{ m map[string]bool }

func (s *inMemRevocationStore) Exists(ctx context.Context, key string) (bool, error) {
	return s.m[key], nil
}
func (s *inMemRevocationStore) Set(ctx context.Context, key string, v interface{}, ttl time.Duration) error {
	if s.m == nil {
		s.m = map[string]bool{}
	}
	s.m[key] = true
	return nil
}

func TestAuthMiddleware_NoToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "No authentication token provided", result["error"])
}

func TestAuthMiddleware_InvalidHeaderFormat(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	req.Header.Set("Authorization", "InvalidFormat token123")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "Invalid authorization header format", result["error"])
}

func TestAuthMiddleware_InvalidToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	req.Header.Set("Authorization", "Bearer invalid-token")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "Invalid or expired token", result["error"])
}

func TestAuthMiddleware_ValidToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	userID := uuid.New()
	orgID := uuid.New()

	// Generate valid token
	accessToken, _, err := jwtService.GenerateTokenPair(
		userID.String(),
		orgID.String(),
		"test@example.com",
		"admin",
	)
	require.NoError(t, err)

	var capturedUserID uuid.UUID
	var capturedOrgID uuid.UUID
	var capturedRole string

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		capturedUserID = c.Locals("user_id").(uuid.UUID)
		capturedOrgID = c.Locals("organization_id").(uuid.UUID)
		capturedRole = c.Locals("role").(string)
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.Equal(t, userID, capturedUserID)
	assert.Equal(t, orgID, capturedOrgID)
	assert.Equal(t, "admin", capturedRole)
}

func TestAuthMiddleware_CookieIsNotACredential(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	userID := uuid.New()
	orgID := uuid.New()

	accessToken, _, err := jwtService.GenerateTokenPair(
		userID.String(),
		orgID.String(),
		"test@example.com",
		"member",
	)
	require.NoError(t, err)

	var capturedUserID uuid.UUID
	handlerCalls := 0

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		handlerCalls++
		capturedUserID = c.Locals("user_id").(uuid.UUID)
		return c.JSON(fiber.Map{"message": "success"})
	})

	// A valid token presented only as the access_token cookie is not a credential:
	// the request is refused exactly as if no token had been sent.
	cookieReq := httptest.NewRequest("GET", "/protected", nil)
	cookieReq.AddCookie(&http.Cookie{Name: "access_token", Value: accessToken})

	cookieResp, err := app.Test(cookieReq)
	require.NoError(t, err)
	defer func() { _ = cookieResp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, cookieResp.StatusCode)
	assert.Equal(t, 0, handlerCalls, "the handler must not run for a cookie-only request")

	body, _ := io.ReadAll(cookieResp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "No authentication token provided", result["error"])

	// The same token in the Authorization header signs the request in as its user.
	headerReq := httptest.NewRequest("GET", "/protected", nil)
	headerReq.Header.Set("Authorization", "Bearer "+accessToken)

	headerResp, err := app.Test(headerReq)
	require.NoError(t, err)
	defer func() { _ = headerResp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, headerResp.StatusCode)
	assert.Equal(t, 1, handlerCalls)
	assert.Equal(t, userID, capturedUserID)
}

func TestOptionalAuthMiddleware_CookieIsNotACredential(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	userID := uuid.New()
	orgID := uuid.New()

	accessToken, _, err := jwtService.GenerateTokenPair(
		userID.String(),
		orgID.String(),
		"test@example.com",
		"member",
	)
	require.NoError(t, err)

	var capturedUserID uuid.UUID
	var hasUserID bool

	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		hasUserID = false
		if uid := c.Locals("user_id"); uid != nil {
			capturedUserID = uid.(uuid.UUID)
			hasUserID = true
		}
		return c.JSON(fiber.Map{"message": "success"})
	})

	// A valid token presented only as the access_token cookie leaves the request anonymous.
	cookieReq := httptest.NewRequest("GET", "/public", nil)
	cookieReq.AddCookie(&http.Cookie{Name: "access_token", Value: accessToken})

	cookieResp, err := app.Test(cookieReq)
	require.NoError(t, err)
	defer func() { _ = cookieResp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, cookieResp.StatusCode)
	assert.False(t, hasUserID, "a cookie-only request must not carry a user_id")

	// The same token in the Authorization header identifies the user.
	headerReq := httptest.NewRequest("GET", "/public", nil)
	headerReq.Header.Set("Authorization", "Bearer "+accessToken)

	headerResp, err := app.Test(headerReq)
	require.NoError(t, err)
	defer func() { _ = headerResp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, headerResp.StatusCode)
	assert.True(t, hasUserID, "the header must sign the request in")
	assert.Equal(t, userID, capturedUserID)
}

func TestAuthMiddleware_SkipsIfEd25519Authenticated(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	app := fiber.New()
	// Simulate Ed25519 authentication before AuthMiddleware
	app.Use(func(c fiber.Ctx) error {
		c.Locals("authenticated_via", "ed25519")
		c.Locals("user_id", uuid.New())
		c.Locals("organization_id", uuid.New())
		return c.Next()
	})
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	// No token provided, but should pass because already authenticated
	req := httptest.NewRequest("GET", "/protected", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
}

// PQCAgentMiddleware and AgentRequestV2Middleware set authenticated_via to "mldsa" or
// "hybrid" for a request signed with ML-DSA or with both keys. AuthMiddleware passes on
// those as it does on "ed25519", and still asks for a token for any other value.
func TestAuthMiddleware_SkipsIfAgentSignedWithAnyAlgorithm(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	cases := []struct {
		authenticatedVia string
		status           int
	}{
		{"ed25519", fiber.StatusOK},
		{"mldsa", fiber.StatusOK},
		{"hybrid", fiber.StatusOK},
		{"ML-DSA-65", fiber.StatusUnauthorized},
		{"", fiber.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run("authenticated_via="+tc.authenticatedVia, func(t *testing.T) {
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				c.Locals("authenticated_via", tc.authenticatedVia)
				return c.Next()
			})
			app.Use(AuthMiddleware(jwtService))
			app.Get("/protected", func(c fiber.Ctx) error {
				return c.JSON(fiber.Map{"message": "success"})
			})

			resp, err := app.Test(httptest.NewRequest("GET", "/protected", nil))
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, tc.status, resp.StatusCode)
		})
	}
}

func TestAuthMiddleware_SkipsIfAPIKeyAuthenticated(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	app := fiber.New()
	// Simulate API key authentication before AuthMiddleware
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth_method", "api_key")
		c.Locals("user_id", uuid.New())
		c.Locals("organization_id", uuid.New())
		return c.Next()
	})
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
}

func TestAuthMiddleware_RejectsSDKToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	// A 90-day SDK refresh token must NOT be usable as a bearer access token.
	sdkToken, err := jwtService.GenerateSDKRefreshToken(
		uuid.New().String(),
		uuid.New().String(),
		"sdk@example.com",
		"admin",
	)
	require.NoError(t, err)

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+sdkToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "SDK tokens cannot be used for API access; exchange it at /auth/refresh", result["error"])
}

func TestOptionalAuthMiddleware_RejectsSDKToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	sdkToken, err := jwtService.GenerateSDKRefreshToken(
		uuid.New().String(),
		uuid.New().String(),
		"sdk@example.com",
		"admin",
	)
	require.NoError(t, err)

	var hasUserID bool

	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		hasUserID = c.Locals("user_id") != nil
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/public", nil)
	req.Header.Set("Authorization", "Bearer "+sdkToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	// Request still succeeds (optional), but the SDK token must not authenticate.
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.False(t, hasUserID, "SDK token must not set user context")
}

// A service token is an agent's OAuth access token. Its user ID claim is the
// agent's ID, so it must leave the request anonymous rather than set that ID
// as the signed-in user.
func TestOptionalAuthMiddleware_ServiceTokenIsAnonymous(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	serviceToken, err := jwtService.GenerateServiceToken(uuid.New().String(), uuid.New().String())
	require.NoError(t, err)

	var hasUserID, hasOrgID bool

	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		hasUserID = c.Locals("user_id") != nil
		hasOrgID = c.Locals("organization_id") != nil
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/public", nil)
	req.Header.Set("Authorization", "Bearer "+serviceToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.False(t, hasUserID, "a service token must not set user context")
	assert.False(t, hasOrgID, "a service token must not set organization context")
}

func TestOptionalAuthMiddleware_LegacyTokenWithoutTypeIsAnonymous(t *testing.T) {
	const secret = "test-secret-key-for-testing-purposes-32chars"
	t.Setenv("JWT_SECRET", secret)
	jwtService := auth.NewJWTService()

	now := time.Now()
	// Legacy token (no `typ` claim). The access-path grace is retired, so on an
	// optional endpoint a typ-less token must NOT set user context — the request
	// continues anonymously rather than trusting a possible legacy refresh token.
	legacyClaims := auth.JWTClaims{
		UserID:         uuid.New().String(),
		OrganizationID: uuid.New().String(),
		Email:          "legacy@example.com",
		Role:           "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    auth.IssuerUser,
		},
	}
	legacyToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, legacyClaims).SignedString([]byte(secret))
	require.NoError(t, err)

	var hasUserID bool
	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		hasUserID = c.Locals("user_id") != nil
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/public", nil)
	req.Header.Set("Authorization", "Bearer "+legacyToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.False(t, hasUserID, "legacy typ-less token must not set user context")
}

func TestAuthMiddleware_RejectsRefreshToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	// A refresh token (typ=refresh) must not be usable as a bearer access token.
	refreshToken, err := jwtService.GenerateRefreshToken(uuid.New().String(), uuid.New().String())
	require.NoError(t, err)

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+refreshToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "This token cannot be used for API access", result["error"])
}

func TestAuthMiddleware_RejectsLegacyTokenWithoutTypeOnAccessPath(t *testing.T) {
	const secret = "test-secret-key-for-testing-purposes-32chars"
	t.Setenv("JWT_SECRET", secret)
	jwtService := auth.NewJWTService()

	userID := uuid.New()
	orgID := uuid.New()
	now := time.Now()

	// Craft a legacy token (no `typ` claim) the way tokens were minted before
	// token-type separation. The access-path grace has been retired: every live
	// access token now carries typ="access", so an empty type on the access path
	// can only be a legacy refresh token replayed as access and must be rejected.
	// (The refresh endpoint keeps its empty-type grace until SDK tokens age out.)
	legacyClaims := auth.JWTClaims{
		UserID:         userID.String(),
		OrganizationID: orgID.String(),
		Email:          "legacy@example.com",
		Role:           "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    auth.IssuerUser,
			Subject:   userID.String(),
		},
	}
	legacyToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, legacyClaims).SignedString([]byte(secret))
	require.NoError(t, err)

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+legacyToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
}

func TestAuthMiddleware_RejectsRevokedToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()
	jwtService.SetRevoker(auth.NewTokenRevoker(&inMemRevocationStore{m: map[string]bool{}}, false))

	access, _, err := jwtService.GenerateTokenPair(uuid.New().String(), uuid.New().String(), "u@example.com", "admin")
	require.NoError(t, err)

	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"message": "success"})
	})

	// Before revocation: token works.
	req := httptest.NewRequest("GET", "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := app.Test(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	// Revoke it, then the same token must be rejected.
	require.NoError(t, jwtService.RevokeToken(context.Background(), access))

	req2 := httptest.NewRequest("GET", "/protected", nil)
	req2.Header.Set("Authorization", "Bearer "+access)
	resp2, err := app.Test(req2)
	require.NoError(t, err)
	defer func() { _ = resp2.Body.Close() }()
	assert.Equal(t, fiber.StatusUnauthorized, resp2.StatusCode)

	body, _ := io.ReadAll(resp2.Body)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &result))
	assert.Equal(t, "Token has been revoked", result["error"])
}

func TestOptionalAuthMiddleware_RejectsRevokedToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()
	jwtService.SetRevoker(auth.NewTokenRevoker(&inMemRevocationStore{m: map[string]bool{}}, false))

	access, _, err := jwtService.GenerateTokenPair(uuid.New().String(), uuid.New().String(), "u@example.com", "admin")
	require.NoError(t, err)
	require.NoError(t, jwtService.RevokeToken(context.Background(), access))

	var hasUserID bool
	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		hasUserID = c.Locals("user_id") != nil
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/public", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	// Request still succeeds (optional), but the revoked token must not authenticate.
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.False(t, hasUserID, "revoked token must not set user context")
}

func TestOptionalAuthMiddleware_NoToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	var hasUserID bool

	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		hasUserID = c.Locals("user_id") != nil
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/public", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.False(t, hasUserID, "user_id should not be set without token")
}

func TestOptionalAuthMiddleware_InvalidToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	var hasUserID bool

	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		hasUserID = c.Locals("user_id") != nil
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/public", nil)
	req.Header.Set("Authorization", "Bearer invalid-token")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	// Should succeed but without user context
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.False(t, hasUserID, "user_id should not be set with invalid token")
}

func TestOptionalAuthMiddleware_ValidToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()

	userID := uuid.New()
	orgID := uuid.New()

	accessToken, _, err := jwtService.GenerateTokenPair(
		userID.String(),
		orgID.String(),
		"test@example.com",
		"admin",
	)
	require.NoError(t, err)

	var capturedUserID uuid.UUID
	var hasUserID bool

	app := fiber.New()
	app.Use(OptionalAuthMiddleware(jwtService))
	app.Get("/public", func(c fiber.Ctx) error {
		if uid := c.Locals("user_id"); uid != nil {
			capturedUserID = uid.(uuid.UUID)
			hasUserID = true
		}
		return c.JSON(fiber.Map{"message": "success"})
	})

	req := httptest.NewRequest("GET", "/public", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.True(t, hasUserID, "user_id should be set with valid token")
	assert.Equal(t, userID, capturedUserID)
}

// M1: the middleware hands the acting token's family and id to the handlers
// (a credential-minting route reads them to refuse a revoked session); an
// access token with no family yields an empty family. The revocation check
// itself is unchanged.
func TestAuthMiddleware_ExposesTheActingTokensFamilyAndID(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	jwtService := auth.NewJWTService()
	userID, orgID := uuid.New(), uuid.New()
	accessToken, refreshToken, err := jwtService.GenerateTokenPair(userID.String(), orgID.String(), "m1@example.com", "admin")
	require.NoError(t, err)
	family, err := jwtService.GetTokenID(refreshToken)
	require.NoError(t, err)
	standalone, err := jwtService.GenerateAccessToken(userID.String(), orgID.String(), "m1@example.com", "admin")
	require.NoError(t, err)

	var seenSid, seenJTI string
	app := fiber.New()
	app.Use(AuthMiddleware(jwtService))
	app.Get("/protected", func(c fiber.Ctx) error {
		seenSid, _ = c.Locals("sid").(string)
		seenJTI, _ = c.Locals("jti").(string)
		return c.JSON(fiber.Map{"ok": true})
	})
	call := func(token string) int {
		req := httptest.NewRequest("GET", "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	assert.Equal(t, fiber.StatusOK, call(accessToken))
	assert.Equal(t, family, seenSid, "the pair's access token exposes its family")
	jti, err := jwtService.GetTokenID(accessToken)
	require.NoError(t, err)
	assert.Equal(t, jti, seenJTI, "and its own id")

	assert.Equal(t, fiber.StatusOK, call(standalone))
	assert.Equal(t, "", seenSid, "a token with no family exposes an empty family")
}
