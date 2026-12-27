package handlers

// POST /api/v1/mcp-servers/:id/keys through the server's own handler and MCP
// service, on a database that records every statement it receives. A key of a
// refused class, or a key type other than Ed25519, is answered 400 with the
// handler's error, and no insert or update reaches the database. A genuine key
// is answered 201 and inserted once.

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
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
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key/ed25519keytest"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// keyRouteStatement is one statement a keyRouteStore received.
type keyRouteStatement struct {
	query string
	args  []driver.Value
}

// keyRouteStore is a database that records every statement it receives, of
// any kind, and refuses none. It answers a lookup of mcp_servers with one
// server (the id asked for, in orgID) and every other statement with one row
// affected and no rows.
type keyRouteStore struct {
	mu         sync.Mutex
	statements []keyRouteStatement
	orgID      uuid.UUID
}

func (s *keyRouteStore) record(query string, args []driver.NamedValue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	values := make([]driver.Value, len(args))
	for i, a := range args {
		values[i] = a.Value
	}
	s.statements = append(s.statements, keyRouteStatement{query: query, args: values})
}

// writes returns the INSERT and UPDATE statements received.
func (s *keyRouteStore) writes() []keyRouteStatement {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []keyRouteStatement
	for _, st := range s.statements {
		verb := strings.ToUpper(strings.Fields(st.query + " ")[0])
		if verb == "INSERT" || verb == "UPDATE" {
			out = append(out, st)
		}
	}
	return out
}

func (s *keyRouteStore) db() *sql.DB { return sql.OpenDB(keyRouteConnector{s}) }

type keyRouteConnector struct{ store *keyRouteStore }

func (c keyRouteConnector) Connect(context.Context) (driver.Conn, error) { return keyRouteConn(c), nil }
func (c keyRouteConnector) Driver() driver.Driver                        { return keyRouteDriver(c) }

type keyRouteDriver struct{ store *keyRouteStore }

func (d keyRouteDriver) Open(string) (driver.Conn, error) { return keyRouteConn(d), nil }

type keyRouteConn struct{ store *keyRouteStore }

func (c keyRouteConn) Prepare(query string) (driver.Stmt, error) {
	c.store.record(query, nil)
	return nil, errors.New("keyRouteStore: prepared statements are not answered")
}
func (c keyRouteConn) Close() error { return nil }
func (c keyRouteConn) Begin() (driver.Tx, error) {
	c.store.record("BEGIN", nil)
	return nil, errors.New("keyRouteStore: transactions are not answered")
}

func (c keyRouteConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.store.record(query, args)
	return driver.RowsAffected(1), nil
}

func (c keyRouteConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.store.record(query, args)
	if strings.Contains(query, "FROM mcp_servers") && len(args) == 1 {
		return &keyRouteServerRow{id: args[0].Value, orgID: c.store.orgID.String()}, nil
	}
	return &keyRouteServerRow{done: true}, nil
}

// keyRouteServerRow is the one server row the lookup in
// MCPServerRepository.GetByID reads, in its column order.
type keyRouteServerRow struct {
	id    driver.Value
	orgID string
	done  bool
}

func (r *keyRouteServerRow) Columns() []string {
	return []string{
		"id", "organization_id", "name", "description", "url", "version",
		"public_key", "status", "is_verified", "last_verified_at", "verification_url",
		"capabilities", "trust_score", "registered_by_agent", "created_by", "created_at", "updated_at",
		"verification_method", "attestation_count", "confidence_score", "last_attested_at",
		"created_by_name", "created_by_email", "created_by_sdk_token_id", "created_by_api_key_id",
		"updated_by", "updated_by_name", "updated_by_email",
		"package_ecosystem", "package_name",
	}
}

func (r *keyRouteServerRow) Close() error { return nil }

func (r *keyRouteServerRow) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	now := time.Now().UTC()
	copy(dest, []driver.Value{
		r.id, r.orgID, "files", nil, "https://files.example.com", nil,
		nil, "pending", false, nil, nil,
		[]byte("[]"), 0.5, nil, uuid.NewString(), now, now,
		"", int64(0), 0.0, nil,
		"", "", nil, nil,
		nil, "", "",
		"", "",
	})
	return nil
}

func TestMCPHandler_AddPublicKey_ARefusedKeyIs400WithTheHandlersErrorAndStoresNothing(t *testing.T) {
	store := &keyRouteStore{orgID: uuid.New()}
	db := store.db()
	t.Cleanup(func() { _ = db.Close() })
	mcpService := application.NewMCPService(repository.NewMCPServerRepository(db), nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler := NewMCPHandler(mcpService, nil, application.NewAuditService(&cardReplaceAuditSink{}), nil, nil, nil, nil)
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", store.orgID)
		c.Locals("user_id", uuid.New())
		return c.Next()
	})
	app.Post("/api/v1/mcp-servers/:id/keys", handler.AddPublicKey)
	serverID := uuid.New()

	post := func(t *testing.T, publicKey, keyType string) (int, map[string]any) {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"publicKey": publicKey, "keyType": keyType})
		require.NoError(t, err)
		req := httptest.NewRequest("POST", "/api/v1/mcp-servers/"+serverID.String()+"/keys", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var answer map[string]any
		require.NoError(t, json.Unmarshal(out, &answer), "the answer is JSON: %s", out)
		return resp.StatusCode, answer
	}

	genuinePub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	genuine := base64.StdEncoding.EncodeToString(genuinePub)

	refusedKeys := map[string]string{"off the curve": base64.StdEncoding.EncodeToString(ed25519keytest.OffCurve())}
	for i, small := range ed25519key.SmallOrderEncodings() {
		refusedKeys["small order "+string(rune('a'+i))] = base64.StdEncoding.EncodeToString(small)
	}
	for name, key := range refusedKeys {
		t.Run(name, func(t *testing.T) {
			status, answer := post(t, key, "ed25519")

			assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", answer)
			assert.Equal(t, map[string]any{"error": "publicKey must be a base64-encoded 32-byte Ed25519 public key"}, answer)
		})
	}
	t.Run("a genuine key under the rsa type", func(t *testing.T) {
		status, answer := post(t, genuine, "rsa")

		assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", answer)
		assert.Equal(t, map[string]any{"error": `keyType must be "ed25519"`}, answer)
	})
	assert.Empty(t, store.writes(), "no insert and no update after a refused key")

	// The control: a genuine key is answered 201 and inserted once.
	status, answer := post(t, genuine, "ed25519")

	assert.Equal(t, fiber.StatusCreated, status, "answer: %v", answer)
	writes := store.writes()
	require.Len(t, writes, 1)
	assert.Contains(t, writes[0].query, "INSERT INTO mcp_server_keys")
	require.Len(t, writes[0].args, 5)
	assert.Equal(t, genuine, writes[0].args[2])
}
