package handlers

// The package a tool server is published as, through the routes that register,
// read and edit a server: POST /api/v1/mcp-servers, GET and PUT
// /api/v1/mcp-servers/:id. The server's own handler, MCP service and
// repository run on a database that answers each statement the routes send and
// refuses any other, and that hands back on a read what the insert or the
// update before it carried. The columns and their checks are tested on a real
// database in mcp_handler_package_identity_integration_test.go.

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// keptArg accepts any argument of a statement and keeps it.
type keptArg struct{ value driver.Value }

func (k *keptArg) Match(v driver.Value) bool {
	k.value = v
	return true
}

func (k *keptArg) text(t *testing.T) string {
	t.Helper()
	s, ok := k.value.(string)
	require.True(t, ok, "the statement carried %T, not text", k.value)
	return s
}

type mcpPackageFixture struct {
	app   *fiber.App
	mock  sqlmock.Sqlmock
	orgID uuid.UUID
}

func newMCPPackageFixture(t *testing.T) *mcpPackageFixture {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	f := &mcpPackageFixture{mock: mock, orgID: uuid.New()}
	handler := &MCPHandler{
		mcpService:   application.NewMCPService(repository.NewMCPServerRepository(db), nil, nil, nil, nil, nil, nil, nil, nil, nil),
		auditService: application.NewAuditService(&cardReplaceAuditSink{}),
		tagServicer:  &MockTagServiceImpl{},
	}
	f.app = fiber.New()
	f.app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", f.orgID)
		c.Locals("user_id", uuid.New())
		return c.Next()
	})
	f.app.Post("/api/v1/mcp-servers", handler.CreateMCPServer)
	f.app.Get("/api/v1/mcp-servers/:id", handler.GetMCPServer)
	f.app.Put("/api/v1/mcp-servers/:id", handler.UpdateMCPServer)
	return f
}

func (f *mcpPackageFixture) send(t *testing.T, method, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = strings.NewReader(string(raw))
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var answer map[string]any
	require.NoError(t, json.Unmarshal(out, &answer), "the answer is JSON: %s", out)
	return resp.StatusCode, answer
}

// expectRegistration expects one registration to look the URL up, find nothing
// and insert a row, and returns the ecosystem and package name the insert
// carries: its last two arguments.
func (f *mcpPackageFixture) expectRegistration() (ecosystem, name *keptArg) {
	ecosystem, name = &keptArg{}, &keptArg{}
	f.mock.ExpectQuery(`FROM mcp_servers\s+WHERE url = \$1 AND organization_id = \$2`).WillReturnError(sql.ErrNoRows)
	any := sqlmock.AnyArg()
	f.mock.ExpectQuery(`INSERT INTO mcp_servers \((?s:.*)created_at, updated_at, package_ecosystem, package_name\s+\) VALUES \((?s:.*)\$21, \$22\)`).
		WithArgs(
			any, any, any, any, any, any, any, any, any, any, // id .. verification_url
			any, any, any, any, any, any, any, any, any, any, // capabilities .. updated_at
			ecosystem, name,
		).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).
			AddRow(uuid.NewString(), time.Now(), time.Now()))
	return ecosystem, name
}

// expectServerRead answers one read of the server row
// (MCPServerRepository.GetByID) with the given ecosystem and package name in
// the row's last two columns.
func (f *mcpPackageFixture) expectServerRead(serverID uuid.UUID, ecosystem, name string) {
	now := time.Now().UTC()
	f.mock.ExpectQuery(`package_ecosystem, package_name\s+FROM mcp_servers\s+WHERE id = \$1\s*$`).
		WithArgs(serverID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "organization_id", "name", "description", "url", "version",
			"public_key", "status", "is_verified", "last_verified_at", "verification_url",
			"capabilities", "trust_score", "registered_by_agent", "created_by", "created_at", "updated_at",
			"verification_method", "attestation_count", "confidence_score", "last_attested_at",
			"created_by_name", "created_by_email", "created_by_sdk_token_id", "created_by_api_key_id",
			"updated_by", "updated_by_name", "updated_by_email",
			"package_ecosystem", "package_name",
		}).AddRow(
			serverID, f.orgID, "files", "file access", "https://files.example.com", "1.0.0",
			"", string(domain.MCPServerStatusPending), false, nil, "",
			[]byte(`["tools"]`), 0.5, nil, uuid.New(), now, now,
			"manual", 0, 0.0, nil,
			"", "", nil, nil,
			nil, "", "",
			ecosystem, name,
		))
}

// expectUpdate expects the statements of one edit that changes no endpoint,
// and returns the ecosystem and package name the UPDATE carries.
func (f *mcpPackageFixture) expectUpdate(serverID uuid.UUID) (ecosystem, name *keptArg) {
	ecosystem, name = &keptArg{}, &keptArg{}
	any := sqlmock.AnyArg()
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(`FROM mcp_servers\s+WHERE id = \$1\s+FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"url", "public_key", "verification_url", "url_changed", "key_changed", "verification_url_changed", "was_verified"}).
			AddRow("https://files.example.com", "", "", false, false, false, false))
	f.mock.ExpectExec(`UPDATE mcp_servers\s+SET\s+name = \$1,(?s:.*)package_ecosystem = \$12,\s+package_name = \$13,(?s:.*)WHERE id = \$9`).
		WithArgs(any, any, any, any, any, any, any, any, serverID, any, any, ecosystem, name).
		WillReturnResult(sqlmock.NewResult(0, 1))
	return ecosystem, name
}

func TestMCPHandler_ARegisteredPackageIdentityIsStoredAndReadBack(t *testing.T) {
	f := newMCPPackageFixture(t)
	const packageName = "@example/files-server"

	storedEcosystem, storedName := f.expectRegistration()
	status, created := f.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name": "files", "url": "https://files.example.com",
		// The spaces a form leaves around a value are not part of it.
		"packageEcosystem": "npm", "packageName": "  " + packageName + " ",
	})

	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)
	assert.Equal(t, "npm", storedEcosystem.text(t), "the insert carries the ecosystem")
	assert.Equal(t, packageName, storedName.text(t), "the insert carries the package name")
	assert.Equal(t, "npm", created["packageEcosystem"])
	assert.Equal(t, packageName, created["packageName"])

	// The read answers what the insert stored.
	serverID, err := uuid.Parse(created["id"].(string))
	require.NoError(t, err)
	f.expectServerRead(serverID, storedEcosystem.text(t), storedName.text(t))
	status, read := f.send(t, "GET", "/api/v1/mcp-servers/"+serverID.String(), nil)

	require.Equal(t, fiber.StatusOK, status, "answer: %v", read)
	require.NoError(t, f.mock.ExpectationsWereMet())
	assert.Equal(t, "npm", read["packageEcosystem"])
	assert.Equal(t, packageName, read["packageName"])
}

func TestMCPHandler_ARegistrationWithAnEcosystemOutsideTheListIsRefused(t *testing.T) {
	cases := []struct {
		name, ecosystem, packageName, refusal string
	}{
		{"an ecosystem outside the list", "foo", "files-server", domain.ErrMCPPackageEcosystemNotAccepted.Error()},
		{"a listed ecosystem in another case", "NPM", "files-server", domain.ErrMCPPackageEcosystemNotAccepted.Error()},
		{"a name over the limit", "npm", strings.Repeat("a", domain.MCPPackageNameMaxLength+1), domain.ErrMCPPackageNameNotAccepted.Error()},
		{"a name with a control character", "pypi", "files\x00server", domain.ErrMCPPackageNameNotAccepted.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// No statement is expected: the mock refuses any the route sends.
			f := newMCPPackageFixture(t)
			status, answer := f.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
				"name": "files", "url": "https://files.example.com",
				"packageEcosystem": tc.ecosystem, "packageName": tc.packageName,
			})

			assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", answer)
			assert.Equal(t, tc.refusal, answer["error"])
			require.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

func TestMCPHandler_ARegistrationWithoutAPackageIdentityStoresBothEmpty(t *testing.T) {
	f := newMCPPackageFixture(t)

	storedEcosystem, storedName := f.expectRegistration()
	status, created := f.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name": "files", "url": "https://files.example.com",
	})

	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)
	require.NoError(t, f.mock.ExpectationsWereMet())
	assert.Equal(t, "", storedEcosystem.text(t))
	assert.Equal(t, "", storedName.text(t))
	assert.Equal(t, "", created["packageEcosystem"])
	assert.Equal(t, "", created["packageName"])
	// The rest of the answer is the registration's as before.
	assert.Equal(t, "files", created["name"])
	assert.Equal(t, "https://files.example.com", created["url"])
	assert.Equal(t, "pending", created["status"])
	assert.Equal(t, false, created["isVerified"])
}

func TestMCPHandler_AnUpdateWritesThePackageIdentityItNamesAndKeepsTheRest(t *testing.T) {
	cases := []struct {
		name                    string
		body                    map[string]any
		wantEcosystem, wantName string
	}{
		{"both named", map[string]any{"packageEcosystem": "pypi", "packageName": "example-files"}, "pypi", "example-files"},
		{"neither named", map[string]any{"description": "file access"}, "npm", "@example/files-server"},
		{"only the name named", map[string]any{"packageName": "@example/files"}, "npm", "@example/files"},
		{"both emptied", map[string]any{"packageEcosystem": "", "packageName": ""}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMCPPackageFixture(t)
			serverID := uuid.New()

			// The handler's ownership check, then the service's read.
			f.expectServerRead(serverID, "npm", "@example/files-server")
			f.expectServerRead(serverID, "npm", "@example/files-server")
			writtenEcosystem, writtenName := f.expectUpdate(serverID)
			f.expectServerRead(serverID, tc.wantEcosystem, tc.wantName)
			f.mock.ExpectCommit()

			status, answer := f.send(t, "PUT", "/api/v1/mcp-servers/"+serverID.String(), tc.body)

			require.Equal(t, fiber.StatusOK, status, "answer: %v", answer)
			require.NoError(t, f.mock.ExpectationsWereMet())
			assert.Equal(t, tc.wantEcosystem, writtenEcosystem.text(t), "the update carries the ecosystem")
			assert.Equal(t, tc.wantName, writtenName.text(t), "the update carries the package name")
			assert.Equal(t, tc.wantEcosystem, answer["packageEcosystem"])
			assert.Equal(t, tc.wantName, answer["packageName"])
			// A package identity says nothing about where the server answers.
			assert.Equal(t, "pending", answer["status"])
		})
	}
}

func TestMCPHandler_AnUpdateWithAnEcosystemOutsideTheListIsRefusedBeforeAnyWrite(t *testing.T) {
	f := newMCPPackageFixture(t)
	serverID := uuid.New()

	// The handler's ownership check is the only statement.
	f.expectServerRead(serverID, "npm", "@example/files-server")
	status, answer := f.send(t, "PUT", "/api/v1/mcp-servers/"+serverID.String(), map[string]any{"packageEcosystem": "foo"})

	assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", answer)
	assert.Equal(t, domain.ErrMCPPackageEcosystemNotAccepted.Error(), answer["error"])
	require.NoError(t, f.mock.ExpectationsWereMet())
}
