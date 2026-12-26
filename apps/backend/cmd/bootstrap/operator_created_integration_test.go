//go:build integration

package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// Against PostgreSQL with every migration applied: the admin aim-bootstrap
// creates passes the platform administrator gate when its address is listed,
// and an explicit run for an account made another way gives it the mark the
// gate requires.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestBootstrapRowPassesThePlatformAdminGate ./cmd/bootstrap/...
func TestBootstrapRowPassesThePlatformAdminGate(t *testing.T) {
	db := bootstrapIntegrationDB(t)
	keepBootstrapMarker(t, db)
	ctx := context.Background()
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")

	suffix := uuid.NewString()[:8]
	orgDomain := "bootstrap-mark-" + suffix + ".example.com"
	created := "bootstrap-mark-" + suffix + "@example.com"
	another := "made-another-way-" + suffix + "@example.com"
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM organizations WHERE domain = $1`, orgDomain) })
	listed := func(email string) bool {
		return strings.EqualFold(email, created) || strings.EqualFold(email, another)
	}
	config := func(email string) *BootstrapConfig {
		return &BootstrapConfig{AdminEmail: email, AdminPassword: "FAKE-pass-1234", AdminName: "System Administrator",
			OrgName: "Bootstrap Mark " + suffix, OrgDomain: orgDomain, MaxUsers: 100, MaxAgents: 1000}
	}

	users := repository.NewUserRepository(db)
	jwtService := auth.NewJWTService()
	jwtService.SetSessionStateReader(users)
	app := fiber.New()
	app.Get("/platform", middleware.AuthMiddleware(jwtService), middleware.PlatformAdminAllowlistMiddleware(listed),
		func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
	gate := func(email string) int {
		t.Helper()
		user, err := users.GetByEmail(email)
		require.NoError(t, err)
		// The bootstrapped account must change its password before anything else; end that here.
		_, err = db.Exec(`UPDATE users SET force_password_change = FALSE WHERE id = $1`, user.ID)
		require.NoError(t, err)
		access, _, err := jwtService.GenerateTokenPair(user.ID.String(), user.OrganizationID.String(), user.Email, string(user.Role))
		require.NoError(t, err)
		req := httptest.NewRequest("GET", "/platform", nil)
		req.Header.Set("Authorization", "Bearer "+access)
		resp, err := app.Test(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	var out bytes.Buffer
	require.NoError(t, runBootstrap(ctx, &out, db, config(created)), "the run printed:\n%s", out.String())
	assert.Equal(t, fiber.StatusOK, gate(created), "the row aim-bootstrap creates passes the gate")

	// An admin of the same organization made through the repository, as an
	// approval and a role change would leave it.
	var orgID uuid.UUID
	require.NoError(t, db.QueryRow(`SELECT id FROM organizations WHERE domain = $1`, orgDomain).Scan(&orgID))
	require.NoError(t, users.Create(&domain.User{OrganizationID: orgID, Email: another, Name: "Another", Role: domain.RoleAdmin,
		Provider: "local", ProviderID: another, Status: domain.UserStatusActive}))
	assert.Equal(t, fiber.StatusForbidden, gate(another), "a listed admin made another way does not pass the gate")

	// The operator runs aim-bootstrap for it once.
	out.Reset()
	require.NoError(t, runBootstrap(ctx, &out, db, config(another)), "the run printed:\n%s", out.String())
	assert.Equal(t, fiber.StatusOK, gate(another), "after aim-bootstrap is run for it, it does")
}
