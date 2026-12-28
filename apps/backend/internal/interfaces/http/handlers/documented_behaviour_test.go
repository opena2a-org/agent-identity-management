package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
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
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// Proofs docs/claims.json names for statements of README.md and
// docs/server-features.md that no other test held through a route.

// servedKeySet returns the keys GET /.well-known/jwks.json serves for ring.
func servedKeySet(t *testing.T, ring *crypto.SigningKeyRing) []crypto.JWK {
	t.Helper()
	app := fiber.New()
	app.Get("/.well-known/jwks.json", NewJWKSHandler(ring).GetJWKS)
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var set struct {
		Keys []crypto.JWK `json:"keys"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&set))
	return set.Keys
}

// The one key of the discovery document is the active issuer key: its keyId is
// the SHA-256 of its bytes and its kid in the key set, and the list the server
// serves carries that key's signature.
func TestIssuerDiscoveryDocumentKeySignsTheListAndIsNamedByItsHash(t *testing.T) {
	s := newIssuerTestServer(t)
	var doc struct {
		PublicKeys []map[string]string `json:"publicKeys"`
	}
	require.NoError(t, json.Unmarshal(getIssuerBody(t, s, IssuerDiscoveryPath), &doc))
	require.Len(t, doc.PublicKeys, 1)
	key := doc.PublicKeys[0]
	public, err := hex.DecodeString(key["publicKeyHex"])
	require.NoError(t, err)
	sum := sha256.Sum256(public)
	assert.Equal(t, hex.EncodeToString(sum[:]), key["keyId"])
	assert.Equal(t, "Ed25519", key["algorithm"])
	assert.Equal(t, "active", key["status"])

	kids := map[string]string{}
	for _, jwk := range servedKeySet(t, s.ring) {
		kids[jwk.Kid] = string(jwk.Purpose)
	}
	assert.Equal(t, string(crypto.PurposeATCIssuer), kids[key["keyId"]], "the key set has the key under the same id")

	var list map[string]any
	require.NoError(t, json.Unmarshal(getIssuerBody(t, s, IssuerRevocationListPath), &list))
	signatures := list["signatures"].([]any)
	require.Len(t, signatures, 1)
	signature := signatures[0].(map[string]any)
	assert.Equal(t, key["keyId"], signature["keyId"])
	value, err := base64.StdEncoding.DecodeString(signature["value"].(string))
	require.NoError(t, err)
	// The list holds strings and whole numbers, for which json.Marshal of a map
	// writes the canonical form: members in order, no spaces.
	delete(list, "signatures")
	signed, err := json.Marshal(list)
	require.NoError(t, err)
	assert.True(t, ed25519.Verify(public, signed, value), "the document's key signed the list")
}

// The two endpoints are written without a host, and a client that is given only
// the server's address reads the list where the document places it.
func TestIssuerDiscoveryDocumentEndpointsResolveAgainstItsAddress(t *testing.T) {
	s := newIssuerTestServer(t)
	agent := uuid.New()
	s.agents.revoke(agent)
	_, err := s.list.Sync(context.Background())
	require.NoError(t, err)

	var doc struct {
		Endpoints map[string]string `json:"endpoints"`
	}
	require.NoError(t, json.Unmarshal(getIssuerBody(t, s, IssuerDiscoveryPath), &doc))
	assert.Equal(t, map[string]string{"revocations": "/.well-known/atp/revocations", "jwks": "/.well-known/jwks.json"}, doc.Endpoints)

	client := s.listClient(t)
	require.NoError(t, client.Refresh(context.Background()))
	revoked, err := client.IsRevoked(domain.BuildAgentDID(agent))
	require.NoError(t, err)
	assert.True(t, revoked)
}

func TestJWKSRouteServesTheRetiredIssuerKeyTheDiscoveryDocumentLeavesOut(t *testing.T) {
	ring, retired := issuerRingWithRetiredKey(t)
	s := newIssuerTestServerWithRing(t, ring)
	assert.NotContains(t, string(getIssuerBody(t, s, IssuerDiscoveryPath)), retired.KeyID)

	statuses := map[string]string{}
	for _, jwk := range servedKeySet(t, ring) {
		statuses[jwk.Kid] = jwk.Status
	}
	assert.Equal(t, "retired", statuses[retired.KeyID])
}

// POST /api/v1/mcp-servers/:id/attest stores the statement a verified agent
// signed about a server, and answers with the server's new score.
func TestMCPAttestationHandler_AttestMCP_RecordsAVerifiedAgentsSignedAttestation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	orgID, serverID := uuid.New(), uuid.New()
	now := time.Now().UTC()

	expectServer := func(confidence float64) {
		mock.ExpectQuery(`FROM mcp_servers\s+WHERE id = \$1`).WithArgs(serverID).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "organization_id", "name", "description", "url", "version",
				"public_key", "status", "is_verified", "last_verified_at", "verification_url",
				"capabilities", "trust_score", "registered_by_agent", "created_by", "created_at", "updated_at",
				"verification_method", "attestation_count", "confidence_score", "last_attested_at",
				"created_by_name", "created_by_email", "created_by_sdk_token_id", "created_by_api_key_id",
				"updated_by", "updated_by_name", "updated_by_email",
				"package_ecosystem", "package_name",
			}).AddRow(
				serverID, orgID, "files", nil, "https://files.example.com", nil,
				nil, string(domain.MCPServerStatusPending), false, nil, nil,
				[]byte("[]"), 0.5, nil, uuid.New(), now, now,
				"agent_attestation", 0, confidence, nil,
				"", "", nil, nil,
				nil, "", "",
				"", "",
			))
	}

	payload := domain.AttestationPayload{
		AgentID:              a2aAgent.String(),
		MCPURL:               "https://files.example.com",
		MCPName:              "files",
		CapabilitiesFound:    []string{"read_file"},
		ConnectionSuccessful: true,
		HealthCheckPassed:    true,
		Timestamp:            now.Format(time.RFC3339),
		SDKVersion:           "1.0.0",
		Challenge:            "challenge-a",
	}
	canonical, err := payload.ToCanonicalJSON()
	require.NoError(t, err)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(a2aAgentKey, canonical))
	stored, err := json.Marshal(payload)
	require.NoError(t, err)

	expectServer(0)
	mock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(a2aAgent).WillReturnRows(a2aAgentRow(orgID, domain.AgentStatusVerified))
	mock.ExpectQuery(`FROM attestation_challenges\s+WHERE challenge = \$1`).WithArgs("challenge-a").
		WillReturnRows(sqlmock.NewRows([]string{"id", "challenge", "agent_id", "mcp_server_id", "expires_at", "used_at", "created_at"}).
			AddRow(uuid.New(), "challenge-a", a2aAgent, serverID, now.Add(4*time.Minute), nil, now.Add(-time.Minute)))
	mock.ExpectExec(`UPDATE attestation_challenges\s+SET used_at = \$1`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO mcp_attestations`).
		WithArgs(sqlmock.AnyArg(), serverID, sqlmock.AnyArg(), sqlmock.AnyArg(), signature,
			true, sqlmock.AnyArg(), sqlmock.AnyArg(), true, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(uuid.New(), now))
	mock.ExpectQuery(`FROM mcp_attestations a\s+LEFT JOIN agents ag`).WithArgs(serverID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "mcp_server_id", "agent_id", "attestation_data", "signature",
			"signature_verified", "verified_at", "expires_at", "is_valid", "created_at",
			"agent_name", "agent_trust_score", "agent_status",
		}).AddRow(uuid.New(), serverID, a2aAgent, stored, signature,
			true, now, now.Add(30*24*time.Hour), true, now, "billing-agent", 0.8, string(domain.AgentStatusVerified)))
	mock.ExpectExec(`UPDATE mcp_servers\s+SET\s+confidence_score = \$1`).WillReturnResult(sqlmock.NewResult(0, 1))
	expectServer(50)
	mock.ExpectQuery(`SELECT COUNT\(DISTINCT ma\.agent_id\)`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`FROM agent_mcp_connections\s+WHERE agent_id = \$1 AND mcp_server_id = \$2`).
		WithArgs(a2aAgent, serverID).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`INSERT INTO agent_mcp_connections`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(uuid.New(), now, now))
	mock.ExpectExec(`INSERT INTO audit_logs`).WillReturnResult(sqlmock.NewResult(0, 1))

	body, err := json.Marshal(application.AttestMCPRequest{Attestation: payload, Signature: signature})
	require.NoError(t, err)
	handler := &MCPAttestationHandler{
		verifier: application.NewMCPAttestationService(
			repository.NewMCPAttestationRepository(db), repository.NewAgentRepository(db),
			repository.NewMCPServerRepository(db), repository.NewUserRepository(db), nil, nil,
		),
		mcpServerRepo: mcpRepoReturning(orgID),
		auditService:  application.NewAuditService(repository.NewAuditLogRepository(db)),
	}
	app := fiber.New()
	app.Post("/api/v1/mcp-servers/:id/attest", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.AttestMCP(c)
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp-servers/"+serverID.String()+"/attest", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var answer application.AttestMCPResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
	assert.Equal(t, 1, answer.AttestationCount)
	assert.Positive(t, answer.MCPConfidenceScore)
	require.NoError(t, mock.ExpectationsWereMet())
}
