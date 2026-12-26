//go:build integration

package middleware

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// An API key is refused while the user who created it is not active or is
// below member, held against PostgreSQL with every migration applied: the two
// API-key middlewares join `users` on api_keys.created_by, and the user record
// is written by the services and the repository the product uses. The key's
// row is never written, so the key acts again once its creator may.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestAPIKeyCreator ./internal/interfaces/http/middleware/...

// creatorKey is a key a member created for a verified agent of an
// organization that also has an admin.
type creatorKey struct {
	db      *sql.DB
	orgID   uuid.UUID
	adminID uuid.UUID
	userID  uuid.UUID
	agentID uuid.UUID
	key     string
}

func seedCreatorKey(t *testing.T, db *sql.DB, ctx context.Context) *creatorKey {
	t.Helper()
	agentID := seedAgentWithStatus(t, db, ctx, "verified", "")
	orgID, adminID := agentOwners(t, db, ctx, agentID)
	k := &creatorKey{db: db, orgID: orgID, adminID: adminID, userID: uuid.New(), agentID: agentID}
	suffix := k.userID.String()[:8]
	// The member is deleted before seedAgentWithStatus's cleanup deletes the
	// organization; the member's API key goes with the member.
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, k.userID) })
	_, err := db.ExecContext(ctx,
		`INSERT INTO users (id, organization_id, email, name, password_hash, role, status,
		                    provider, provider_id, created_at, updated_at)
		 VALUES ($1, $2, $3, 'key creator', 'x', 'member', 'active', 'local', $4, NOW(), NOW())`,
		k.userID, orgID, "key-creator-"+suffix+"@example.com", "local-"+suffix)
	require.NoError(t, err)
	k.key = seedAPIKey(t, db, ctx, agentID, orgID, k.userID)
	return k
}

// keyRow reads what the key's row holds: is_active, and whether last_used_at
// was ever written.
func (k *creatorKey) keyRow(t *testing.T, ctx context.Context) (active bool, used bool) {
	t.Helper()
	require.NoError(t, k.db.QueryRowContext(ctx,
		`SELECT is_active, last_used_at IS NOT NULL FROM api_keys WHERE key_hash = $1`, apiKeyHashForTest(k.key)).
		Scan(&active, &used))
	return active, used
}

// agentsRoute sends GET /api/v1/agents with the key through the credential
// middlewares of the /api/v1/agents group, in the order cmd/server mounts
// them, over the real agent repository.
func (k *creatorKey) agentsRoute(t *testing.T) (int, string) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-only-jwt-secret-not-a-real-value-0123456789")
	jwtService := auth.NewJWTService()
	agentRepo := repository.NewAgentRepository(k.db)
	agentService := application.NewAgentService(agentRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	app := fiber.New()
	agents := app.Group("/api/v1/agents")
	agents.Use(ATCAuthMiddleware(nil))
	agents.Use(OptionalAPIKeyMiddleware(k.db))
	agents.Use(PQCAgentMiddleware(agentService))
	agents.Use(ServicePrincipalMiddleware(jwtService, agentRepo))
	agents.Use(AuthMiddleware(jwtService))
	agents.Get("/", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"reached": true}) })
	return keyRequest(t, app, "/api/v1/agents", k.key)
}

func (k *creatorKey) assertAccepted(t *testing.T, when string) {
	t.Helper()
	status, body := requiredKey(t, k.db, k.key)
	assert.Equal(t, fiber.StatusOK, status, "%s: APIKeyMiddleware: %s", when, body)
	saw := optionalKey(t, k.db, k.key)
	assert.Equal(t, "api_key", saw["auth_method"], "%s: OptionalAPIKeyMiddleware", when)
	assert.Equal(t, k.userID, saw["user_id"], "%s: the key acts as its creator", when)
	assert.Equal(t, k.agentID, saw["agent_id"], when)
	status, body = k.agentsRoute(t)
	assert.Equal(t, fiber.StatusOK, status, "%s: GET /api/v1/agents: %s", when, body)
}

// assertRefused asserts the three refusals, and that none of them wrote the
// key's row: it stays active, and its last_used_at stays as resetLastUsed
// left it.
func (k *creatorKey) assertRefused(t *testing.T, ctx context.Context, when string) {
	t.Helper()
	_, err := k.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = NULL WHERE key_hash = $1`, apiKeyHashForTest(k.key))
	require.NoError(t, err)

	status, body := requiredKey(t, k.db, k.key)
	assert.Equal(t, fiber.StatusUnauthorized, status, "%s: APIKeyMiddleware: %s", when, body)
	assert.JSONEq(t, `{"error":"`+apiKeyCreatorDeniedMessage+`"}`, body, when)
	assert.Empty(t, optionalKey(t, k.db, k.key), "%s: OptionalAPIKeyMiddleware set an auth local", when)
	status, body = k.agentsRoute(t)
	assert.Equal(t, fiber.StatusUnauthorized, status, "%s: GET /api/v1/agents: %s", when, body)

	active, used := k.keyRow(t, ctx)
	assert.True(t, active, "%s: the key's row is not disabled", when)
	assert.False(t, used, "%s: a refused key's last_used_at is not written", when)
}

func TestAPIKeyCreator_ADeactivatedMembersKeyIsRefusedUntilTheAccountIsActivated(t *testing.T) {
	db := revocationTestDB(t)
	ctx := context.Background()
	k := seedCreatorKey(t, db, ctx)
	users := repository.NewUserRepository(db)
	authService := application.NewAuthService(users, nil, nil, nil, nil, nil)
	authService.SetSDKTokenRepository(repository.NewSDKTokenRepository(db))

	k.assertAccepted(t, "the member is active")
	_, used := k.keyRow(t, ctx)
	assert.True(t, used, "control: an accepted key's last_used_at is written")

	require.NoError(t, authService.DeactivateUser(ctx, k.userID, k.orgID, k.adminID), "the administrator's deactivation")
	k.assertRefused(t, ctx, "the member is deactivated")

	require.NoError(t, application.NewAdminService(users, nil).ActivateUser(ctx, k.userID, k.adminID, k.orgID),
		"the administrator's activation")
	k.assertAccepted(t, "the member is activated again")
}

func TestAPIKeyCreator_ADemotedMembersKeyIsRefusedUntilTheyAreAMemberAgain(t *testing.T) {
	db := revocationTestDB(t)
	ctx := context.Background()
	k := seedCreatorKey(t, db, ctx)
	authService := application.NewAuthService(repository.NewUserRepository(db), nil, nil, nil, nil, nil)
	setRole := func(role domain.UserRole) {
		t.Helper()
		_, err := authService.UpdateUserRole(ctx, k.userID, k.orgID, role, k.adminID)
		require.NoError(t, err)
	}

	k.assertAccepted(t, "the creator is a member")
	setRole(domain.RoleViewer)
	k.assertRefused(t, ctx, "the creator was made a viewer")
	setRole(domain.RoleMember)
	k.assertAccepted(t, "the creator is a member again")
}

// users.status and users.role carry no CHECK constraint, so a value the
// system does not name can be in either column, and each is refused.
func TestAPIKeyCreator_StatesTheUserRecordCanHold(t *testing.T) {
	db := revocationTestDB(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name     string
		write    string
		accepted bool
	}{
		{"active manager", `role = 'manager'`, true},
		{"active admin", `role = 'admin'`, true},
		{"pending member, whom a session admits", `status = 'pending'`, true},
		{"suspended member", `status = 'suspended'`, false},
		{"empty status", `status = ''`, false},
		{"unrecognised status", `status = 'archived'`, false},
		{"empty role", `role = ''`, false},
		{"unrecognised role", `role = 'owner'`, false},
		{"deleted_at set", `deleted_at = NOW()`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := seedCreatorKey(t, db, ctx)
			_, err := db.ExecContext(ctx, `UPDATE users SET `+tc.write+` WHERE id = $1`, k.userID)
			require.NoError(t, err, "the users table admits the value")
			if tc.accepted {
				k.assertAccepted(t, tc.name)
				return
			}
			k.assertRefused(t, ctx, tc.name)
		})
	}
}

// The user's own deletion request deactivates the account and keeps the key's
// row as it was until the purge; the key is refused on use, and acts again if
// an administrator's activation withdraws the request.
func TestAPIKeyCreator_AKeyIsRefusedAfterItsCreatorsOwnDeletionRequest(t *testing.T) {
	db := revocationTestDB(t)
	ctx := context.Background()
	k := seedCreatorKey(t, db, ctx)
	users := repository.NewUserRepository(db)

	k.assertAccepted(t, "before the request")
	_, err := users.RequestDeletion(ctx, k.userID, time.Now().UTC())
	require.NoError(t, err)

	active, _ := k.keyRow(t, ctx)
	require.True(t, active, "the request does not disable the key's row")
	k.assertRefused(t, ctx, "the creator asked for the deletion of their account")

	require.NoError(t, application.NewAdminService(users, nil).ActivateUser(ctx, k.userID, k.adminID, k.orgID))
	k.assertAccepted(t, "an administrator's activation withdrew the request")
}
