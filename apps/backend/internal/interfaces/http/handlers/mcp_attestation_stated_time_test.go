package handlers

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// POST /api/v1/mcp-servers/:id/attest answers its fixed refusal, 403 with the same two members,
// for an attestation whose stated time is not the server's current time. The handler runs the real
// MCPAttestationService over the mock database: the mock answers the reads a refusal makes (the
// server, the agent, the challenge) and fails every other statement, so a refusal that marked the
// challenge used or stored a row would not be this 403.
func TestMCPAttestationHandler_AttestMCP_StatedTimeOutsideTheBoundsIsTheFixedRefusal(t *testing.T) {
	cases := []struct {
		name      string
		challenge string
		offset    time.Duration // the stated time, from the server's clock
	}{
		{"one day ahead, with a good challenge", "challenge-a", 24 * time.Hour},
		{"one day ahead, with no challenge", "", 24 * time.Hour},
		{"further ahead than the allowance", "challenge-b", application.AttestationClockAllowance + time.Minute},
		{"older than the age limit", "challenge-c", -(application.MaxAttestationAge + time.Minute)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			orgID, serverID := uuid.New(), uuid.New()
			now := time.Now().UTC()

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
					"agent_attestation", 0, 0.0, nil,
					"", "", nil, nil,
					nil, "", "",
					"", "",
				))
			mock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(a2aAgent).
				WillReturnRows(a2aAgentRow(orgID, domain.AgentStatusVerified))
			if tc.challenge != "" {
				mock.ExpectQuery(`FROM attestation_challenges\s+WHERE challenge = \$1`).WithArgs(tc.challenge).
					WillReturnRows(sqlmock.NewRows([]string{
						"id", "challenge", "agent_id", "mcp_server_id", "expires_at", "used_at", "created_at",
					}).AddRow(uuid.New(), tc.challenge, a2aAgent, serverID, now.Add(4*time.Minute), nil, now.Add(-time.Minute)))
			}

			payload := domain.AttestationPayload{
				AgentID:              a2aAgent.String(),
				MCPURL:               "https://files.example.com",
				MCPName:              "files",
				CapabilitiesFound:    []string{"read_file"},
				ConnectionSuccessful: true,
				HealthCheckPassed:    true,
				Timestamp:            now.Add(tc.offset).Format(time.RFC3339),
				SDKVersion:           "1.0.0",
				Challenge:            tc.challenge,
			}
			canonical, err := payload.ToCanonicalJSON()
			require.NoError(t, err)
			body, err := json.Marshal(application.AttestMCPRequest{
				Attestation: payload,
				Signature:   base64.StdEncoding.EncodeToString(ed25519.Sign(a2aAgentKey, canonical)),
			})
			require.NoError(t, err)

			service := application.NewMCPAttestationService(
				repository.NewMCPAttestationRepository(db),
				repository.NewAgentRepository(db),
				repository.NewMCPServerRepository(db),
				repository.NewUserRepository(db),
				nil,
				nil,
			)
			handler := &MCPAttestationHandler{verifier: service, mcpServerRepo: mcpRepoReturning(orgID)}

			app := fiber.New()
			app.Post("/mcp-servers/:id/attest", func(c fiber.Ctx) error {
				c.Locals("organization_id", orgID)
				return handler.AttestMCP(c)
			})
			req := httptest.NewRequest("POST", "/mcp-servers/"+serverID.String()+"/attest", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"error":"Attestation failed","message":"Attestation could not be verified."}`, string(raw))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
