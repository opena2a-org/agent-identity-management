package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// POST /agents answers the new agent's default API key only to an access token
// that records a live sign-in, and that key expires in 90 days. The cells run
// the SDK token tracking middleware, the auth middleware and the API key
// service the server runs, at the path it mounts.

// trackedSDKRepo is an SDK token repository in which every token ID a request's
// X-SDK-Token header names is unknown.
type trackedSDKRepo struct{ domain.SDKTokenRepository }

func (trackedSDKRepo) GetByTokenID(string) (*domain.SDKToken, error) { return nil, nil }
func (trackedSDKRepo) RecordUsage(string, string) error              { return nil }

// createAgentAs sends one registration and returns the decoded answer. before
// runs ahead of the auth middleware.
func createAgentAs(t *testing.T, f *signInMintFixture, token string, headers map[string]string, before ...any) (map[string]any, []string) {
	t.Helper()
	var calls []string
	keys := application.NewAPIKeyService(&mintAPIKeyRepo{calls: &calls}, mintAgentRepo(&mintFixture{orgID: f.orgID}, &calls))
	agents := &MockAgentServiceImpl{
		CreateAgentFunc: func(_ context.Context, req *application.CreateAgentRequest, orgID, _ uuid.UUID, _, _ *uuid.UUID, _ string) (*domain.Agent, error) {
			return &domain.Agent{ID: uuid.New(), OrganizationID: orgID, Name: req.Name, Status: domain.AgentStatusPending}, nil
		},
	}
	h := NewAgentHandlerWithInterfaces(agents, &MockMCPServiceImpl{}, &MockAuditServiceImpl{}, keys, nil, &MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{}, &MockCapabilityServiceImpl{}, &MockTagServiceImpl{}, &MockOrganizationRepository{}, &MockMCPAttestationServiceImpl{})
	h.jwtService = f.svc

	app := fiber.New()
	app.Use(middleware.NewSDKTokenTrackingMiddleware(trackedSDKRepo{}).Handler())
	for _, mw := range before {
		app.Use(mw)
	}
	app.Use(middleware.AuthMiddleware(f.svc))
	app.Post("/api/v1/agents", middleware.MemberOrAPIKeyMiddleware(), h.CreateAgent)

	req := httptest.NewRequest("POST", "/api/v1/agents", strings.NewReader(`{"name":"key-agent","displayName":"Key Agent","agentType":"claude"}`))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusCreated, resp.StatusCode, "the agent is created whoever the caller is")
	var answer map[string]any
	require.NoError(t, json.Unmarshal(raw, &answer))
	return answer, calls
}

func assertNoDefaultKey(t *testing.T, answer map[string]any, calls []string) {
	t.Helper()
	for _, member := range []string{"apiKey", "apiKeyWarning", "apiKeyError"} {
		assert.NotContains(t, answer, member)
	}
	assert.Zero(t, countOf(calls, "APIKeyRepository.Create"), "no key is created")
}

func TestCreateAgent_DefaultKeyNeedsALiveSignIn(t *testing.T) {
	f := newSignInMintFixture(t)

	t.Run("an access token with a family and no sign-in time gets no key", func(t *testing.T) {
		claims, err := f.svc.ValidateToken(f.sdkAccess)
		require.NoError(t, err)
		require.NotEmpty(t, claims.AccessFamilyID())
		require.Nil(t, claims.AuthTime)
		answer, calls := createAgentAs(t, f, f.sdkAccess, nil)
		assertNoDefaultKey(t, answer, calls)
	})

	t.Run("a standalone access token gets no key", func(t *testing.T) {
		standalone, err := f.svc.GenerateAccessToken(f.userID.String(), f.orgID.String(), "signin@example.com", "admin")
		require.NoError(t, err)
		answer, calls := createAgentAs(t, f, standalone, nil)
		assertNoDefaultKey(t, answer, calls)
	})

	t.Run("an API key gets no key", func(t *testing.T) {
		answer, calls := createAgentAs(t, f, "", nil, func(c fiber.Ctx) error {
			c.Locals("auth_method", "api_key")
			c.Locals("user_id", f.userID)
			c.Locals("organization_id", f.orgID)
			return c.Next()
		})
		assertNoDefaultKey(t, answer, calls)
	})

	for name, headers := range map[string]map[string]string{
		"a live sign-in": nil,
		"a live sign-in whatever its headers name": {"X-SDK-Token": uuid.NewString(), "User-Agent": "AIM-Python-SDK/1.0"},
	} {
		t.Run(name+" gets a key that expires in 90 days", func(t *testing.T) {
			before := time.Now()
			answer, calls := createAgentAs(t, f, f.signInAccess, headers)
			require.Contains(t, answer, "apiKey")
			key, ok := answer["apiKey"].(map[string]any)
			require.True(t, ok)
			assert.NotEmpty(t, key["key"])
			assert.Contains(t, answer, "apiKeyWarning")
			assert.Equal(t, 1, countOf(calls, "APIKeyRepository.Create"))
			expiresAt, err := time.Parse(time.RFC3339Nano, key["expiresAt"].(string))
			require.NoError(t, err)
			assert.WithinDuration(t, before.AddDate(0, 0, 90), expiresAt, 2*time.Hour, "90 days, give or take a clock change")
		})
	}
}

// The auth middleware answers a revocation another instance wrote from its
// cache for a while; the default key's check reads the store.
func TestCreateAgent_ARevokedSessionGetsNoDefaultKey(t *testing.T) {
	f := newMintFixture(t, &rotationStore{}, false)
	check := func() bool {
		var live bool
		app := fiber.New()
		app.Get("/live", f.acting(f.family, func(c fiber.Ctx) error {
			live = recordsLiveSignIn(c, f.svc)
			return c.SendStatus(fiber.StatusNoContent)
		}))
		_, _ = doRequest(t, app, "GET", "/live", "")
		return live
	}
	assert.True(t, check())
	f.revokeFamily()
	assert.False(t, check())
	assert.Empty(t, f.audit.rows, "the check records nothing")
}
