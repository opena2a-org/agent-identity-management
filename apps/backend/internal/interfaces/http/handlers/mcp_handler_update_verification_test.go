package handlers

// PUT /api/v1/mcp-servers/:id through the server's own handler, MCP service
// and repository, on a database that answers each statement the update sends
// and refuses any other. The handler answers the row as stored, so a change of
// URL or key shows the server pending, and the audit row says whether the
// verification was withdrawn and what the record held before. What the
// database itself decides is tested on a real one in
// internal/application/mcp_verified_mark_integration_test.go.

import (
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

// Two acceptable Ed25519 public keys: the RFC 8032 test vectors 1 and 2.
const (
	updateStoredKey = "11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo="
	updateNewKey    = "PUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="
)

type mcpUpdateFixture struct {
	app      *fiber.App
	mock     sqlmock.Sqlmock
	audit    *cardReplaceAuditSink
	orgID    uuid.UUID
	serverID uuid.UUID
}

func newMCPUpdateFixture(t *testing.T) *mcpUpdateFixture {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	f := &mcpUpdateFixture{mock: mock, audit: &cardReplaceAuditSink{}, orgID: uuid.New(), serverID: uuid.New()}
	mcpService := application.NewMCPService(repository.NewMCPServerRepository(db), nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler := NewMCPHandler(mcpService, nil, application.NewAuditService(f.audit), nil, nil, nil, nil)
	f.app = fiber.New()
	f.app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", f.orgID)
		c.Locals("user_id", uuid.New())
		return c.Next()
	})
	f.app.Put("/api/v1/mcp-servers/:id", handler.UpdateMCPServer)
	return f
}

// expectServerRead answers one read of the server row (MCPServerRepository.GetByID).
func (f *mcpUpdateFixture) expectServerRead(name, url, publicKey, verificationURL string, status domain.MCPServerStatus) {
	now := time.Now().UTC()
	verified := status == domain.MCPServerStatusVerified
	f.mock.ExpectQuery(`FROM mcp_servers\s+WHERE id = \$1\s*$`).
		WithArgs(f.serverID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "organization_id", "name", "description", "url", "version",
			"public_key", "status", "is_verified", "last_verified_at", "verification_url",
			"capabilities", "trust_score", "registered_by_agent", "created_by", "created_at", "updated_at",
			"verification_method", "attestation_count", "confidence_score", "last_attested_at",
			"created_by_name", "created_by_email", "created_by_sdk_token_id", "created_by_api_key_id",
			"updated_by", "updated_by_name", "updated_by_email",
			"package_ecosystem", "package_name",
		}).AddRow(
			f.serverID, f.orgID, name, "file access", url, "1.0.0",
			publicKey, string(status), verified, now, verificationURL,
			[]byte(`["tools"]`), 0.5, nil, uuid.New(), now, now,
			"manual", 0, 0.0, nil,
			"", "", nil, nil,
			nil, "", "",
			"", "",
		))
}

// expectLockedRead answers the read of the locked row: what it held, and which
// of the three the write changes, as the database compared them.
func (f *mcpUpdateFixture) expectLockedRead(newURL, newKey, newVerificationURL, oldURL, oldKey, oldVerificationURL string, wasVerified bool) {
	f.mock.ExpectQuery(`FROM mcp_servers\s+WHERE id = \$1\s+FOR UPDATE`).
		WithArgs(f.serverID, newURL, newKey, newVerificationURL, string(domain.MCPServerStatusVerified)).
		WillReturnRows(sqlmock.NewRows([]string{"url", "public_key", "verification_url", "url_changed", "key_changed", "verification_url_changed", "was_verified"}).
			AddRow(oldURL, oldKey, oldVerificationURL, newURL != oldURL, newKey != oldKey, newVerificationURL != oldVerificationURL, wasVerified))
}

func (f *mcpUpdateFixture) expectServerWrite(name, url, publicKey, verificationURL string) {
	f.mock.ExpectExec(`UPDATE mcp_servers\s+SET\s+name = \$1,(?s:.*)status = CASE(?s:.*)is_verified = CASE(?s:.*)consensus_verified_at = CASE(?s:.*)WHERE id = \$9`).
		WithArgs(name, "file access", url, "1.0.0", publicKey, verificationURL, []byte(`["tools"]`),
			sqlmock.AnyArg(), f.serverID, string(domain.MCPServerStatusVerified), string(domain.MCPServerStatusPending),
			"", "").
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func (f *mcpUpdateFixture) put(t *testing.T, body map[string]any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest("PUT", "/api/v1/mcp-servers/"+f.serverID.String(), strings.NewReader(string(raw)))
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

func TestMCPHandler_UpdateMCPServer_AChangedEndpointAnswersPendingAndTheAuditRowSaysWhatItReplaced(t *testing.T) {
	f := newMCPUpdateFixture(t)
	const (
		oldURL          = "https://files.example.com"
		oldVerification = "https://files.example.com/.well-known/mcp/verify"
		newURL          = "https://moved.example.com"
		newVerification = "https://moved.example.com/verify"
	)

	// The handler's ownership check, then the service's read.
	f.expectServerRead("files", oldURL, updateStoredKey, oldVerification, domain.MCPServerStatusVerified)
	f.expectServerRead("files", oldURL, updateStoredKey, oldVerification, domain.MCPServerStatusVerified)
	f.mock.ExpectBegin()
	f.expectLockedRead(newURL, updateNewKey, newVerification, oldURL, updateStoredKey, oldVerification, true)
	f.expectServerWrite("files", newURL, updateNewKey, newVerification)
	f.mock.ExpectExec(`UPDATE mcp_attestations\s+SET is_valid = false\s+WHERE mcp_server_id = \$1\s+AND is_valid = true`).
		WithArgs(f.serverID).
		WillReturnResult(sqlmock.NewResult(0, 3))
	f.expectServerRead("files", newURL, updateNewKey, newVerification, domain.MCPServerStatusPending)
	f.mock.ExpectCommit()

	// The URLs arrive with spaces around them, as a form sends them.
	status, answer := f.put(t, map[string]any{"url": "  " + newURL + " ", "publicKey": updateNewKey, "verificationUrl": " " + newVerification})

	require.Equal(t, fiber.StatusOK, status, "answer: %v", answer)
	require.NoError(t, f.mock.ExpectationsWereMet())
	assert.Equal(t, "pending", answer["status"])
	assert.Equal(t, false, answer["isVerified"])
	assert.Equal(t, newURL, answer["url"])

	require.Len(t, f.audit.rows, 1)
	row := f.audit.rows[0]
	assert.Equal(t, domain.AuditActionUpdate, row.Action)
	assert.Equal(t, "mcp_server", row.ResourceType)
	assert.Equal(t, f.serverID, row.ResourceID)
	assert.Equal(t, map[string]interface{}{
		"serverName":                   "files",
		"verificationWithdrawn":        true,
		"attestationsInvalidated":      3,
		"previousUrl":                  oldURL,
		"newUrl":                       newURL,
		"previousVerificationUrl":      oldVerification,
		"newVerificationUrl":           newVerification,
		"previousPublicKeyFingerprint": mcpPublicKeyFingerprint(updateStoredKey),
		"newPublicKeyFingerprint":      mcpPublicKeyFingerprint(updateNewKey),
	}, row.Metadata)

	// A fingerprint is short, differs between the two keys, and is not the key.
	oldPrint, newPrint := mcpPublicKeyFingerprint(updateStoredKey), mcpPublicKeyFingerprint(updateNewKey)
	assert.Len(t, oldPrint, 16)
	assert.NotEqual(t, oldPrint, newPrint)
	written, err := json.Marshal(row.Metadata)
	require.NoError(t, err)
	assert.NotContains(t, string(written), updateStoredKey)
	assert.NotContains(t, string(written), updateNewKey)
	assert.Empty(t, mcpPublicKeyFingerprint(""), "no key has no fingerprint")
}

func TestMCPHandler_UpdateMCPServer_ARenameLeavesTheVerificationAndInvalidatesNothing(t *testing.T) {
	f := newMCPUpdateFixture(t)
	const (
		url          = "https://files.example.com"
		verification = "https://files.example.com/.well-known/mcp/verify"
	)

	f.expectServerRead("files", url, updateStoredKey, verification, domain.MCPServerStatusVerified)
	f.expectServerRead("files", url, updateStoredKey, verification, domain.MCPServerStatusVerified)
	f.mock.ExpectBegin()
	f.expectLockedRead(url, updateStoredKey, verification, url, updateStoredKey, verification, true)
	f.expectServerWrite("archive", url, updateStoredKey, verification)
	// No statement on mcp_attestations: the mock refuses one it was not told of.
	f.expectServerRead("archive", url, updateStoredKey, verification, domain.MCPServerStatusVerified)
	f.mock.ExpectCommit()

	status, answer := f.put(t, map[string]any{"name": "archive", "url": url})

	require.Equal(t, fiber.StatusOK, status, "answer: %v", answer)
	require.NoError(t, f.mock.ExpectationsWereMet())
	assert.Equal(t, "verified", answer["status"])
	assert.Equal(t, true, answer["isVerified"])
	assert.Equal(t, "archive", answer["name"])

	require.Len(t, f.audit.rows, 1)
	assert.Equal(t, map[string]interface{}{
		"serverName":            "archive",
		"verificationWithdrawn": false,
	}, f.audit.rows[0].Metadata)
}

// A failed write answers an error, commits nothing and records no audit row.
func TestMCPHandler_UpdateMCPServer_AFailedWriteIsRolledBack(t *testing.T) {
	f := newMCPUpdateFixture(t)
	const (
		url          = "https://files.example.com"
		verification = "https://files.example.com/.well-known/mcp/verify"
		newURL       = "https://moved.example.com"
	)

	f.expectServerRead("files", url, updateStoredKey, verification, domain.MCPServerStatusVerified)
	f.expectServerRead("files", url, updateStoredKey, verification, domain.MCPServerStatusVerified)
	f.mock.ExpectBegin()
	f.expectLockedRead(newURL, updateStoredKey, verification, url, updateStoredKey, verification, true)
	f.expectServerWrite("files", newURL, updateStoredKey, verification)
	f.mock.ExpectExec(`UPDATE mcp_attestations`).WithArgs(f.serverID).WillReturnError(assert.AnError)
	f.mock.ExpectRollback()

	status, _ := f.put(t, map[string]any{"url": newURL})

	assert.Equal(t, fiber.StatusInternalServerError, status)
	require.NoError(t, f.mock.ExpectationsWereMet())
	assert.Empty(t, f.audit.rows)
}

// An invalid public key is refused before anything is written.
func TestMCPHandler_UpdateMCPServer_AnInvalidKeyIsRefusedBeforeAnyWrite(t *testing.T) {
	f := newMCPUpdateFixture(t)
	// The ownership check is the only statement.
	f.expectServerRead("files", "https://files.example.com", updateStoredKey, "", domain.MCPServerStatusVerified)

	status, answer := f.put(t, map[string]any{"url": "https://moved.example.com", "publicKey": "not a key"})

	assert.Equal(t, fiber.StatusBadRequest, status)
	assert.Equal(t, map[string]any{"error": "publicKey must be a base64-encoded 32-byte Ed25519 public key"}, answer)
	require.NoError(t, f.mock.ExpectationsWereMet())
	assert.Empty(t, f.audit.rows)
}
