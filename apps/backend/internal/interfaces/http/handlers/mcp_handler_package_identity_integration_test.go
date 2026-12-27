//go:build integration

package handlers

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// The package a tool server is published as, through the real handler, service
// and repository on a migrated database: what POST stores, GET and the list
// answer, PUT replaces, and what the columns' own checks refuse.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestMCPPackageIdentityRoutes ./internal/interfaces/http/handlers/...

func TestMCPPackageIdentityRoutes(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping MCP package identity integration test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())

	orgID, userID := uuid.New(), uuid.New()
	suffix := orgID.String()[:8]
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM mcp_servers WHERE organization_id = $1`, orgID)
		_, _ = db.Exec(`DELETE FROM users WHERE id = $1`, userID)
		_, _ = db.Exec(`DELETE FROM organizations WHERE id = $1`, orgID)
	})
	_, err = db.Exec(
		`INSERT INTO organizations (id, name, domain, created_at, updated_at)
		 VALUES ($1, $2, $3, NOW(), NOW())`,
		orgID, "mcp-package-org-"+suffix, "mcp-package-"+suffix+".example.com")
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO users (id, organization_id, email, name, password_hash, role,
		                    provider, provider_id, created_at, updated_at)
		 VALUES ($1, $2, $3, 'mcp-package-user', 'x', 'admin', 'local', $4, NOW(), NOW())`,
		userID, orgID, "mcp-package-"+suffix+"@example.com", "local-"+suffix)
	require.NoError(t, err)

	handler := &MCPHandler{
		mcpService:   application.NewMCPService(repository.NewMCPServerRepository(db), nil, nil, nil, nil, nil, nil, nil, nil, nil),
		auditService: application.NewAuditService(&cardReplaceAuditSink{}),
		tagServicer:  &MockTagServiceImpl{},
	}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		c.Locals("user_id", userID)
		return c.Next()
	})
	app.Post("/api/v1/mcp-servers", handler.CreateMCPServer)
	app.Get("/api/v1/mcp-servers", handler.ListMCPServers)
	app.Get("/api/v1/mcp-servers/:id", handler.GetMCPServer)
	app.Put("/api/v1/mcp-servers/:id", handler.UpdateMCPServer)

	send := func(method, path string, body map[string]any) (int, map[string]any) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			reader = strings.NewReader(string(raw))
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var answer map[string]any
		require.NoError(t, json.Unmarshal(out, &answer), "the answer is JSON: %s", out)
		return resp.StatusCode, answer
	}
	count := func() int {
		t.Helper()
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM mcp_servers WHERE organization_id = $1`, orgID).Scan(&n))
		return n
	}

	// A registration that names its package is read back with both values.
	status, created := send("POST", "/api/v1/mcp-servers", map[string]any{
		"name": "files", "url": "https://files-" + suffix + ".example.com",
		"packageEcosystem": "npm", "packageName": "@example/files-server",
	})
	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)
	named := created["id"].(string)
	status, read := send("GET", "/api/v1/mcp-servers/"+named, nil)
	require.Equal(t, fiber.StatusOK, status, "answer: %v", read)
	assert.Equal(t, "npm", read["packageEcosystem"])
	assert.Equal(t, "@example/files-server", read["packageName"])

	// An ecosystem outside the list is refused and stores nothing.
	status, refused := send("POST", "/api/v1/mcp-servers", map[string]any{
		"name": "other", "url": "https://other-" + suffix + ".example.com",
		"packageEcosystem": "foo", "packageName": "other",
	})
	assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", refused)
	assert.Equal(t, domain.ErrMCPPackageEcosystemNotAccepted.Error(), refused["error"])
	assert.Equal(t, 1, count())

	// A registration without the two members stores both empty.
	status, plain := send("POST", "/api/v1/mcp-servers", map[string]any{
		"name": "plain", "url": "https://plain-" + suffix + ".example.com",
	})
	require.Equal(t, fiber.StatusCreated, status, "answer: %v", plain)
	unnamed := plain["id"].(string)
	status, read = send("GET", "/api/v1/mcp-servers/"+unnamed, nil)
	require.Equal(t, fiber.StatusOK, status, "answer: %v", read)
	assert.Equal(t, "", read["packageEcosystem"])
	assert.Equal(t, "", read["packageName"])
	assert.Equal(t, "pending", read["status"])

	// The list answers each server's values.
	status, list := send("GET", "/api/v1/mcp-servers", nil)
	require.Equal(t, fiber.StatusOK, status, "answer: %v", list)
	listed := map[string][2]any{}
	for _, entry := range list["mcpServers"].([]any) {
		server := entry.(map[string]any)
		listed[server["id"].(string)] = [2]any{server["packageEcosystem"], server["packageName"]}
	}
	assert.Equal(t, [2]any{"npm", "@example/files-server"}, listed[named])
	assert.Equal(t, [2]any{"", ""}, listed[unnamed])

	// An edit that names neither keeps both; one that names them replaces
	// them; an empty value clears; an ecosystem outside the list is refused.
	status, edited := send("PUT", "/api/v1/mcp-servers/"+named, map[string]any{"description": "file access"})
	require.Equal(t, fiber.StatusOK, status, "answer: %v", edited)
	assert.Equal(t, "npm", edited["packageEcosystem"])
	assert.Equal(t, "@example/files-server", edited["packageName"])

	status, edited = send("PUT", "/api/v1/mcp-servers/"+named, map[string]any{"packageEcosystem": "pypi", "packageName": "example-files"})
	require.Equal(t, fiber.StatusOK, status, "answer: %v", edited)
	assert.Equal(t, "pypi", edited["packageEcosystem"])
	assert.Equal(t, "example-files", edited["packageName"])

	status, refused = send("PUT", "/api/v1/mcp-servers/"+named, map[string]any{"packageEcosystem": "foo"})
	assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", refused)

	status, edited = send("PUT", "/api/v1/mcp-servers/"+named, map[string]any{"packageEcosystem": "", "packageName": ""})
	require.Equal(t, fiber.StatusOK, status, "answer: %v", edited)
	status, read = send("GET", "/api/v1/mcp-servers/"+named, nil)
	require.Equal(t, fiber.StatusOK, status, "answer: %v", read)
	assert.Equal(t, "", read["packageEcosystem"])
	assert.Equal(t, "", read["packageName"])

	// The columns hold the same rules for a write that does not come through
	// the service.
	_, err = db.Exec(`UPDATE mcp_servers SET package_ecosystem = 'foo' WHERE id = $1`, named)
	assert.ErrorContains(t, err, "mcp_servers_package_ecosystem_check")
	_, err = db.Exec(`UPDATE mcp_servers SET package_name = $2 WHERE id = $1`, named, strings.Repeat("a", domain.MCPPackageNameMaxLength+1))
	assert.ErrorContains(t, err, "mcp_servers_package_name_check")
}
