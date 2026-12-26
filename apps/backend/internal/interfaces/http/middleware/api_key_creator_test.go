package middleware

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
)

// An API key acts as the user who created it: the middlewares set the
// request's user_id to the key's created_by, and AuthMiddleware reads no user
// record for a request a key authenticated. So the two API-key middlewares
// read the creator's status, role and deleted_at with the key, and refuse the
// key while the creator is not active or is below member. The key's row is not
// written: the key acts again once the creator is active and member or above.
//
// These tests run the real middlewares over keyStore, a model of the three
// tables their statement joins, and change the user record through the
// services the administrator's routes call. The same contract is held against
// PostgreSQL in api_key_creator_integration_test.go.

// keyStoreUser is a users row as the statement reads it. A nil status or role
// is a NULL column.
type keyStoreUser struct {
	orgID     uuid.UUID
	status    *string
	role      *string
	deletedAt *time.Time
}

// keyStoreKey is an api_keys row.
type keyStoreKey struct {
	id        uuid.UUID
	orgID     uuid.UUID
	agentID   uuid.UUID
	createdBy uuid.UUID
	isActive  bool
}

// keyStore models api_keys, agents and users behind database/sql. It answers
// the middlewares' lookup as an inner join of the three tables, and records
// each write of api_keys.last_used_at.
type keyStore struct {
	mu       sync.Mutex
	users    map[uuid.UUID]*keyStoreUser
	agents   map[uuid.UUID]string // id -> status
	keys     map[string]*keyStoreKey
	lastUsed []uuid.UUID
	// refused holds each statement the model does not know, so a statement
	// that stops joining users fails the test instead of matching no row.
	refused []string
}

func newKeyStore() *keyStore {
	return &keyStore{
		users:  map[uuid.UUID]*keyStoreUser{},
		agents: map[uuid.UUID]string{},
		keys:   map[string]*keyStoreKey{},
	}
}

func (s *keyStore) Connect(context.Context) (driver.Conn, error) { return keyStoreConn{s}, nil }
func (s *keyStore) Driver() driver.Driver                        { return keyStoreDriver{} }

type keyStoreDriver struct{}

func (keyStoreDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("keyStore is opened with sql.OpenDB")
}

type keyStoreConn struct{ store *keyStore }

func (keyStoreConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("keyStore prepares no statement")
}
func (keyStoreConn) Close() error { return nil }
func (keyStoreConn) Begin() (driver.Tx, error) {
	return nil, errors.New("keyStore has no transactions")
}

// The parts of the lookup the model stands for: the key by its hash, joined
// to its agent and to the user who created it.
var keyLookupParts = []string{
	"FROM api_keys ak",
	"JOIN agents a ON a.id = ak.agent_id",
	"JOIN users u ON u.id = ak.created_by",
	"WHERE ak.key_hash = $1",
	"u.status, u.role, u.deleted_at",
}

func (c keyStoreConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	s := c.store
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, part := range keyLookupParts {
		if !strings.Contains(query, part) {
			s.refused = append(s.refused, query)
			return nil, errors.New("keyStore: not the API key lookup")
		}
	}
	rows := &keyStoreRows{}
	hash, _ := args[0].Value.(string)
	key, ok := s.keys[hash]
	if !ok {
		return rows, nil
	}
	agentStatus, hasAgent := s.agents[key.agentID]
	user, hasUser := s.users[key.createdBy]
	if !hasAgent || !hasUser {
		return rows, nil // an inner join: no agent row or no user row, no row
	}
	row := []driver.Value{
		key.id.String(), key.orgID.String(), key.agentID.String(), key.createdBy.String(),
		"model key", key.isActive, nil, agentStatus, nil, nil, nil,
	}
	if user.status != nil {
		row[8] = *user.status
	}
	if user.role != nil {
		row[9] = *user.role
	}
	if user.deletedAt != nil {
		row[10] = *user.deletedAt
	}
	rows.rows = append(rows.rows, row)
	return rows, nil
}

func (c keyStoreConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	s := c.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.Contains(query, "UPDATE api_keys SET last_used_at") {
		s.refused = append(s.refused, query)
		return nil, errors.New("keyStore: not the last_used_at write")
	}
	raw, _ := args[0].Value.(string)
	id, err := uuid.Parse(raw)
	if err != nil {
		return nil, err
	}
	s.lastUsed = append(s.lastUsed, id)
	return driver.RowsAffected(1), nil
}

type keyStoreRows struct {
	rows [][]driver.Value
	next int
}

func (*keyStoreRows) Columns() []string {
	return []string{"id", "organization_id", "agent_id", "user_id", "name", "is_active", "expires_at",
		"agent_status", "user_status", "user_role", "user_deleted_at"}
}
func (*keyStoreRows) Close() error { return nil }
func (r *keyStoreRows) Next(dest []driver.Value) error {
	if r.next >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.next])
	r.next++
	return nil
}

// keyStoreUsers is the store's users table as the services write it:
// UpdateStatus and UpdateRole each write their own column, as the
// repository's statements do.
type keyStoreUsers struct {
	domain.UserRepository
	store *keyStore
}

func (r keyStoreUsers) GetByID(id uuid.UUID) (*domain.User, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	row, ok := r.store.users[id]
	if !ok {
		return nil, errors.New("user not found")
	}
	user := &domain.User{ID: id, OrganizationID: row.orgID, DeletedAt: row.deletedAt}
	if row.status != nil {
		user.Status = domain.UserStatus(*row.status)
	}
	if row.role != nil {
		user.Role = domain.UserRole(*row.role)
	}
	return user, nil
}

func (r keyStoreUsers) UpdateStatus(id uuid.UUID, status domain.UserStatus, _ *uuid.UUID) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	value := string(status)
	r.store.users[id].status = &value
	return nil
}

func (r keyStoreUsers) UpdateRole(id uuid.UUID, role domain.UserRole) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	value := string(role)
	r.store.users[id].role = &value
	return nil
}

// keyCreatorFixture is one organization with a member who created an API key
// for a verified agent.
type keyCreatorFixture struct {
	store   *keyStore
	db      *sql.DB
	orgID   uuid.UUID
	userID  uuid.UUID
	agentID uuid.UUID
	keyID   uuid.UUID
	key     string
}

func newKeyCreatorFixture(t *testing.T) *keyCreatorFixture {
	t.Helper()
	f := &keyCreatorFixture{
		store: newKeyStore(), orgID: uuid.New(), userID: uuid.New(), agentID: uuid.New(), keyID: uuid.New(),
		key: "aim_live_creator_" + uuid.New().String(),
	}
	f.db = sql.OpenDB(f.store)
	t.Cleanup(func() { _ = f.db.Close() })
	status, role := "active", "member"
	f.store.users[f.userID] = &keyStoreUser{orgID: f.orgID, status: &status, role: &role}
	f.store.agents[f.agentID] = "verified"
	f.store.keys[apiKeyHashForTest(f.key)] = &keyStoreKey{
		id: f.keyID, orgID: f.orgID, agentID: f.agentID, createdBy: f.userID, isActive: true,
	}
	return f
}

// deactivate, activate and setRole change the member's record through the
// services the administrator's routes call.
func (f *keyCreatorFixture) deactivate(t *testing.T) {
	t.Helper()
	svc := application.NewAuthService(keyStoreUsers{store: f.store}, nil, nil, nil, nil, nil)
	require.NoError(t, svc.DeactivateUser(context.Background(), f.userID, f.orgID, uuid.New()))
}

func (f *keyCreatorFixture) activate(t *testing.T) {
	t.Helper()
	svc := application.NewAdminService(keyStoreUsers{store: f.store}, nil)
	require.NoError(t, svc.ActivateUser(context.Background(), f.userID, uuid.New(), f.orgID))
}

func (f *keyCreatorFixture) setRole(t *testing.T, role domain.UserRole) {
	t.Helper()
	svc := application.NewAuthService(keyStoreUsers{store: f.store}, nil, nil, nil, nil, nil)
	_, err := svc.UpdateUserRole(context.Background(), f.userID, f.orgID, role, uuid.New())
	require.NoError(t, err)
}

func (f *keyCreatorFixture) lastUsedWrites() int {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	return len(f.store.lastUsed)
}

// keyRequest sends one GET with the key through app and returns the status
// and the body.
func keyRequest(t *testing.T, app *fiber.App, path, key string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-API-Key", key)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// requiredKey sends the key through APIKeyMiddleware.
func requiredKey(t *testing.T, db *sql.DB, key string) (int, string) {
	t.Helper()
	app := fiber.New()
	app.Use(APIKeyMiddleware(db))
	app.Get("/protected", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"reached": true}) })
	return keyRequest(t, app, "/protected", key)
}

// The locals an API key sets on a request it authenticates.
var apiKeyLocals = []string{"api_key_id", "organization_id", "agent_id", "user_id", "auth_method"}

// optionalKey sends the key through OptionalAPIKeyMiddleware and returns the
// auth locals the handler saw, by name; a local that was not set is absent.
func optionalKey(t *testing.T, db *sql.DB, key string) map[string]any {
	t.Helper()
	saw := map[string]any{}
	app := fiber.New()
	app.Use(OptionalAPIKeyMiddleware(db))
	app.Get("/protected", func(c fiber.Ctx) error {
		for _, name := range apiKeyLocals {
			if value := c.Locals(name); value != nil {
				saw[name] = value
			}
		}
		return c.JSON(fiber.Map{"reached": true})
	})
	status, body := keyRequest(t, app, "/protected", key)
	require.Equal(t, fiber.StatusOK, status, "optional auth always reaches the handler: %s", body)
	return saw
}

// agentsRouteWithKey sends GET /api/v1/agents with the key through the
// credential middlewares of the /api/v1/agents group, in the order cmd/server
// mounts them. A request that carries an API key and nothing else passes the
// ATC, agent-signature and service-token middlewares untouched, so they take
// no dependency here.
func agentsRouteWithKey(t *testing.T, db *sql.DB, key string) (int, string) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-only-jwt-secret-not-a-real-value-0123456789")
	jwtService := auth.NewJWTService()
	app := fiber.New()
	agents := app.Group("/api/v1/agents")
	agents.Use(ATCAuthMiddleware(nil))
	agents.Use(OptionalAPIKeyMiddleware(db))
	agents.Use(PQCAgentMiddleware(nil))
	agents.Use(ServicePrincipalMiddleware(jwtService, nil))
	agents.Use(AuthMiddleware(jwtService))
	agents.Get("/", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"reached": true}) })
	return keyRequest(t, app, "/api/v1/agents", key)
}

// assertKeyAccepted asserts that both middlewares and the agents route admit
// the key as its creator.
func assertKeyAccepted(t *testing.T, f *keyCreatorFixture, when string) {
	t.Helper()
	status, body := requiredKey(t, f.db, f.key)
	assert.Equal(t, fiber.StatusOK, status, "%s: APIKeyMiddleware: %s", when, body)
	saw := optionalKey(t, f.db, f.key)
	assert.Equal(t, "api_key", saw["auth_method"], "%s: OptionalAPIKeyMiddleware", when)
	assert.Equal(t, f.userID, saw["user_id"], "%s: the key acts as its creator", when)
	assert.Equal(t, f.agentID, saw["agent_id"], when)
	assert.Equal(t, f.orgID, saw["organization_id"], when)
	assert.Equal(t, f.keyID, saw["api_key_id"], when)
	status, body = agentsRouteWithKey(t, f.db, f.key)
	assert.Equal(t, fiber.StatusOK, status, "%s: GET /api/v1/agents: %s", when, body)
}

// assertKeyRefused asserts that APIKeyMiddleware answers 401 with the one
// message of this refusal, that OptionalAPIKeyMiddleware sets no auth local,
// that GET /api/v1/agents answers 401, and that none of the three wrote the
// key's last_used_at.
func assertKeyRefused(t *testing.T, f *keyCreatorFixture, when string) {
	t.Helper()
	writes := f.lastUsedWrites()
	status, body := requiredKey(t, f.db, f.key)
	assert.Equal(t, fiber.StatusUnauthorized, status, "%s: APIKeyMiddleware: %s", when, body)
	assert.NotContains(t, body, "reached", when)
	assert.JSONEq(t, `{"error":"`+apiKeyCreatorDeniedMessage+`"}`, body, when)
	assert.Empty(t, optionalKey(t, f.db, f.key), "%s: OptionalAPIKeyMiddleware set an auth local", when)
	status, body = agentsRouteWithKey(t, f.db, f.key)
	assert.Equal(t, fiber.StatusUnauthorized, status, "%s: GET /api/v1/agents: %s", when, body)
	assert.Equal(t, writes, f.lastUsedWrites(), "%s: a refused key's last_used_at is not written", when)
	assert.True(t, f.store.keys[apiKeyHashForTest(f.key)].isActive, "%s: the key's row is not disabled", when)
	assert.Empty(t, f.store.refused, "every statement is one the model knows")
}

func TestAPIKey_IsRefusedWhileItsCreatorIsDeactivated(t *testing.T) {
	f := newKeyCreatorFixture(t)
	assertKeyAccepted(t, f, "the member is active")
	assert.Equal(t, 3, f.lastUsedWrites(), "control: an accepted key's last_used_at is written")

	f.deactivate(t)
	assertKeyRefused(t, f, "the member is deactivated")

	f.activate(t)
	assertKeyAccepted(t, f, "the member is activated again")
}

func TestAPIKey_IsRefusedWhileItsCreatorIsBelowMember(t *testing.T) {
	f := newKeyCreatorFixture(t)
	assertKeyAccepted(t, f, "the creator is a member")

	f.setRole(t, domain.RoleViewer)
	assertKeyRefused(t, f, "the creator was made a viewer")

	f.setRole(t, domain.RoleMember)
	assertKeyAccepted(t, f, "the creator is a member again")

	f.setRole(t, domain.RoleManager)
	assertKeyAccepted(t, f, "the creator is a manager")
	f.setRole(t, domain.RoleAdmin)
	assertKeyAccepted(t, f, "the creator is an admin")
}

// The creator's state decides by an allow-list: an empty value, a NULL and a
// value the system does not name are refused, and so is a record that carries
// deleted_at.
func TestAPIKey_CreatorStates(t *testing.T) {
	text := func(s string) *string { return &s }
	deleted := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name      string
		status    *string
		role      *string
		deletedAt *time.Time
		accepted  bool
	}{
		{"active member", text("active"), text("member"), nil, true},
		{"active manager", text("active"), text("manager"), nil, true},
		{"active admin", text("active"), text("admin"), nil, true},
		{"pending member, whom a session admits", text("pending"), text("member"), nil, true},
		{"active viewer", text("active"), text("viewer"), nil, false},
		{"deactivated member", text("deactivated"), text("member"), nil, false},
		{"suspended admin", text("suspended"), text("admin"), nil, false},
		{"empty status", text(""), text("member"), nil, false},
		{"no status", nil, text("member"), nil, false},
		{"unrecognised status", text("archived"), text("member"), nil, false},
		{"empty role", text("active"), text(""), nil, false},
		{"no role", text("active"), nil, nil, false},
		{"unrecognised role", text("active"), text("owner"), nil, false},
		{"deleted_at set", text("active"), text("admin"), &deleted, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newKeyCreatorFixture(t)
			f.store.users[f.userID] = &keyStoreUser{orgID: f.orgID, status: tc.status, role: tc.role, deletedAt: tc.deletedAt}
			if tc.accepted {
				assertKeyAccepted(t, f, tc.name)
				return
			}
			assertKeyRefused(t, f, tc.name)
		})
	}
}

// The refusal says one thing whatever decided it, and the checks before it
// keep their own answers: a key that is inactive, or whose agent is revoked,
// is answered for that, also when its creator is deactivated.
func TestAPIKey_CreatorRefusalDoesNotSayWhatDecidedIt(t *testing.T) {
	deactivated := newKeyCreatorFixture(t)
	deactivated.deactivate(t)
	_, byStatus := requiredKey(t, deactivated.db, deactivated.key)

	demoted := newKeyCreatorFixture(t)
	demoted.setRole(t, domain.RoleViewer)
	_, byRole := requiredKey(t, demoted.db, demoted.key)

	assert.Equal(t, byStatus, byRole)
	for _, word := range []string{"deactivated", "viewer", "suspended", "role", "status"} {
		assert.NotContains(t, byStatus, word)
	}

	t.Run("an inactive key is answered as inactive", func(t *testing.T) {
		f := newKeyCreatorFixture(t)
		f.deactivate(t)
		f.store.keys[apiKeyHashForTest(f.key)].isActive = false
		status, body := requiredKey(t, f.db, f.key)
		assert.Equal(t, fiber.StatusUnauthorized, status)
		assert.Contains(t, body, "API key is inactive")
	})

	t.Run("a revoked agent's key is answered for the agent", func(t *testing.T) {
		f := newKeyCreatorFixture(t)
		f.deactivate(t)
		f.store.agents[f.agentID] = "revoked"
		status, body := requiredKey(t, f.db, f.key)
		assert.Equal(t, fiber.StatusUnauthorized, status)
		assert.Contains(t, body, "revoked")
		assert.NotContains(t, body, apiKeyCreatorDeniedMessage)
	})

	t.Run("a key with no user row is answered as an invalid key", func(t *testing.T) {
		f := newKeyCreatorFixture(t)
		delete(f.store.users, f.userID)
		status, body := requiredKey(t, f.db, f.key)
		assert.Equal(t, fiber.StatusUnauthorized, status)
		assert.Contains(t, body, "Invalid API key")
		assert.Empty(t, optionalKey(t, f.db, f.key))
	})
}
