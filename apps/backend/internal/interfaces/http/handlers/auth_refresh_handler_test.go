package handlers

import (
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ===========================
// NewAuthRefreshHandler Tests
// ===========================

func TestNewAuthRefreshHandler_NilUserRepoPanics(t *testing.T) {
	// A nil user repository must be a boot-time refusal: the alternative is a
	// silent fallback to the refresh token's own (empty) role claims.
	assert.Panics(t, func() {
		NewAuthRefreshHandler(nil, nil, nil, nil)
	})
	assert.Panics(t, func() {
		NewAuthRefreshHandler(nil, nil, &refreshTestUserRepo{}, nil)
	}, "the audit service is mandatory too")
	assert.NotNil(t, NewAuthRefreshHandler(nil, nil, &refreshTestUserRepo{}, application.NewAuditService(&familyAuditRepo{})))
}

// ===========================
// AuthRefreshHandler.RefreshToken Tests
// ===========================

func TestAuthRefreshHandler_RefreshToken_InvalidJSON(t *testing.T) {
	handler := &AuthRefreshHandler{users: &refreshTestUserRepo{}}
	app := fiber.New()
	app.Post("/auth/refresh", handler.RefreshToken)

	req := httptest.NewRequest("POST", "/auth/refresh", strings.NewReader("not json"))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

func TestAuthRefreshHandler_RefreshToken_MissingToken(t *testing.T) {
	handler := &AuthRefreshHandler{users: &refreshTestUserRepo{}}
	app := fiber.New()
	app.Post("/auth/refresh", handler.RefreshToken)

	body := `{}`
	req := httptest.NewRequest("POST", "/auth/refresh", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

func TestAuthRefreshHandler_RefreshToken_EmptyToken(t *testing.T) {
	handler := &AuthRefreshHandler{users: &refreshTestUserRepo{}}
	app := fiber.New()
	app.Post("/auth/refresh", handler.RefreshToken)

	body := `{"refreshToken":""}`
	req := httptest.NewRequest("POST", "/auth/refresh", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

// ===========================
// Struct Tests
// ===========================

func TestRefreshTokenRequest_Struct(t *testing.T) {
	req := RefreshTokenRequest{
		RefreshToken: "test-refresh-token-123",
	}

	assert.Equal(t, "test-refresh-token-123", req.RefreshToken)
}

func TestRefreshTokenRequest_EmptyStruct(t *testing.T) {
	req := RefreshTokenRequest{}
	assert.Empty(t, req.RefreshToken)
}

func TestRefreshTokenResponse_Struct(t *testing.T) {
	resp := RefreshTokenResponse{
		AccessToken:  "access-token-abc",
		RefreshToken: "refresh-token-xyz",
		TokenType:    "Bearer",
		ExpiresIn:    900,
	}

	assert.Equal(t, "access-token-abc", resp.AccessToken)
	assert.Equal(t, "refresh-token-xyz", resp.RefreshToken)
	assert.Equal(t, "Bearer", resp.TokenType)
	assert.Equal(t, 900, resp.ExpiresIn)
}

func TestRefreshTokenResponse_DefaultValues(t *testing.T) {
	resp := RefreshTokenResponse{}
	assert.Empty(t, resp.AccessToken)
	assert.Empty(t, resp.RefreshToken)
	assert.Empty(t, resp.TokenType)
	assert.Equal(t, 0, resp.ExpiresIn)
	assert.False(t, resp.Rotated)
}
