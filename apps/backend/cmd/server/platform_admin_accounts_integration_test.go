//go:build integration

package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// The platform administrator test against PostgreSQL, with the real
// migrations, seed, user repository, auth middleware and gate: the account
// the start seed makes passes it, an account another way makes for a listed
// address does not, and the first start after migration 150 marks the listed
// admins of the seed organization once.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestPlatformAdminAccounts ./cmd/server/...
func TestPlatformAdminAccounts_SeedRowPassesTheGateAndAnotherRowDoesNot(t *testing.T) {
	db := emptySeedTestDatabase(t)
	t.Chdir(filepath.Join("..", ".."))
	require.NoError(t, runMigrations(db))
	t.Setenv("AIM_PLATFORM_ADMINS", "ops@example.test, Second@Example.test")
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")

	users := repository.NewUserRepository(db)
	jwtService := auth.NewJWTService()
	jwtService.SetSessionStateReader(users)
	app := fiber.New()
	app.Get("/platform", middleware.AuthMiddleware(jwtService), middleware.PlatformAdminAllowlistMiddleware(application.IsPlatformAdmin),
		func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
	gate := func(user *domain.User) int {
		t.Helper()
		access, _, err := jwtService.GenerateTokenPair(user.ID.String(), user.OrganizationID.String(), user.Email, string(user.Role))
		require.NoError(t, err)
		req := httptest.NewRequest("GET", "/platform", nil)
		req.Header.Set("Authorization", "Bearer "+access)
		resp, err := app.Test(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// The start seed makes the first administrator, with the address in the
	// case the operator typed.
	require.NoError(t, seedAdmin(db, config.AdminSeedConfig{Email: "Ops@Example.test", Password: "Seeded-Admin-Pass-42!", Name: "Operator"}))
	seeded, err := users.GetByEmail("ops@example.test")
	require.NoError(t, err, "the account is found whatever the letter case")
	assert.Equal(t, "Ops@Example.test", seeded.Email, "the stored address is as the operator typed it")
	assert.True(t, seeded.OperatorCreated)
	// The seeded account must change its password before anything else; end that here.
	_, err = db.Exec(`UPDATE users SET force_password_change = FALSE WHERE id = $1`, seeded.ID)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, gate(seeded), "the seed's row passes the gate")

	// An account made through the repository, as an approval makes one, for
	// the other listed address, raised to admin in the database.
	var otherOrg uuid.UUID
	require.NoError(t, db.QueryRow(`INSERT INTO organizations (name, domain) VALUES ('Other', 'other.example.test') RETURNING id`).Scan(&otherOrg))
	approved := &domain.User{OrganizationID: otherOrg, Email: "second@example.test", Name: "Second", Role: domain.RoleAdmin,
		Provider: "local", ProviderID: "second@example.test", Status: domain.UserStatusActive, OperatorCreated: true}
	require.NoError(t, users.Create(approved))
	stored, err := users.GetByID(approved.ID)
	require.NoError(t, err)
	assert.False(t, stored.OperatorCreated, "the repository's Create never writes the mark")
	assert.Equal(t, fiber.StatusForbidden, gate(stored), "a listed admin made another way does not pass the gate")
	state, err := users.GetSessionState(context.Background(), approved.ID)
	require.NoError(t, err)
	assert.False(t, state.OperatorCreated)

	// The first start after the migration: an unmarked listed admin of the
	// seed organization is marked, one of another organization is not.
	var seedOrg uuid.UUID
	require.NoError(t, db.QueryRow(`SELECT id FROM organizations WHERE domain = $1`, adminSeedOrgDomain).Scan(&seedOrg))
	earlier := &domain.User{OrganizationID: seedOrg, Email: "SECOND@example.test", Name: "Earlier", Role: domain.RoleAdmin,
		Provider: "local", ProviderID: "earlier", Status: domain.UserStatusActive}
	require.NoError(t, users.Create(earlier))
	require.NoError(t, markListedSeedOrganizationAdmins(db, application.PlatformAdminAddresses()))
	marked, err := users.GetByID(earlier.ID)
	require.NoError(t, err)
	assert.True(t, marked.OperatorCreated, "the listed admin of the seed organization is marked")
	assert.Equal(t, fiber.StatusOK, gate(marked))
	stored, err = users.GetByID(approved.ID)
	require.NoError(t, err)
	assert.False(t, stored.OperatorCreated, "the listed admin of another organization is not")

	// It runs once: a listed admin that appears in the seed organization later is not marked.
	later := &domain.User{OrganizationID: seedOrg, Email: "second@EXAMPLE.test", Name: "Later", Role: domain.RoleAdmin,
		Provider: "local", ProviderID: "later", Status: domain.UserStatusActive}
	require.NoError(t, users.Create(later))
	require.NoError(t, markListedSeedOrganizationAdmins(db, application.PlatformAdminAddresses()))
	unmarked, err := users.GetByID(later.ID)
	require.NoError(t, err)
	assert.False(t, unmarked.OperatorCreated)
	assert.Equal(t, fiber.StatusForbidden, gate(unmarked))
}
