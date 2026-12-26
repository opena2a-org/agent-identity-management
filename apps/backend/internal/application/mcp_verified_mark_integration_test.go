//go:build integration

package application

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A tool server's verified mark is about the endpoint and key the record holds
// and about attesting agents in good standing. These tests run the product's
// own service functions on a real database:
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestVerifiedMark ./internal/application/...
//
// MCPService.UpdateMCPServer is the function behind PUT /api/v1/mcp-servers/:id.
// The manager's check is stored by MCPServerRepository.VerifyServer, the
// statement MCPService.VerifyMCPServer runs once the server's signed challenge
// has verified; the check itself calls an external URL and is not run here.
// Consensus is reached through MCPAttestationService.updateMCPConfidenceScore,
// the function every recorded attestation ends in.

// verifiedMarkFixture is one organization with two users, the services the
// product uses, and helpers that seed agents, servers and attestations.
type verifiedMarkFixture struct {
	t      *testing.T
	db     *sql.DB
	ctx    context.Context
	orgID  uuid.UUID
	ownerA uuid.UUID
	ownerB uuid.UUID

	mcpRepo      *repository.MCPServerRepository
	attRepo      *repository.MCPAttestationRepository
	mcp          *MCPService
	attestations *MCPAttestationService
	agents       *AgentService
}

// unscoredAgents answers that an agent's trust score was not calculated, so a
// status change stores no score: these tests are not about the agent's score.
type unscoredAgents struct{ domain.TrustScoreCalculator }

func (unscoredAgents) Calculate(*domain.Agent) (*domain.TrustScore, error) {
	return nil, errors.New("not scored in this test")
}

func newVerifiedMarkFixture(t *testing.T) *verifiedMarkFixture {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping the verified mark integration tests")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())

	ctx := context.Background()
	orgID, ownerA := seedOrgAndUser(t, db, ctx, "verified-mark")
	ownerB := uuid.New()
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, ownerB) })
	_, err = db.ExecContext(ctx,
		`INSERT INTO users
		   (id, organization_id, email, name, password_hash, role, provider,
		    provider_id, created_at, updated_at)
		 VALUES ($1, $2, $3, 'second owner', 'x', 'member', 'local', $4, NOW(), NOW())`,
		ownerB, orgID, "verified-mark-b-"+ownerB.String()[:8]+"@example.com", "local-b-"+ownerB.String()[:8])
	require.NoError(t, err)

	mcpRepo := repository.NewMCPServerRepository(db)
	attRepo := repository.NewMCPAttestationRepository(db)
	calculator := NewMCPTrustCalculatorWithRepo(mcpRepo, attRepo, nil, nil, repository.NewMCPTrustScoreRepository(db))
	return &verifiedMarkFixture{
		t: t, db: db, ctx: ctx, orgID: orgID, ownerA: ownerA, ownerB: ownerB,
		mcpRepo: mcpRepo,
		attRepo: attRepo,
		mcp:     NewMCPService(mcpRepo, nil, nil, nil, nil, nil, nil, nil, nil, calculator),
		attestations: &MCPAttestationService{
			attestationRepo: attRepo,
			mcpRepo:         mcpRepo,
		},
		agents: &AgentService{agentRepo: repository.NewAgentRepository(db), trustCalc: unscoredAgents{}},
	}
}

func verifiedMarkKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(pub)
}

// server seeds a pending server with a URL, a public key and a verification URL.
func (f *verifiedMarkFixture) server() *domain.MCPServer {
	f.t.Helper()
	id := uuid.New()
	f.t.Cleanup(func() {
		_, _ = f.db.ExecContext(f.ctx, `DELETE FROM mcp_trust_score_history WHERE mcp_server_id = $1`, id)
		_, _ = f.db.ExecContext(f.ctx, `DELETE FROM mcp_trust_scores WHERE mcp_server_id = $1`, id)
		_, _ = f.db.ExecContext(f.ctx, `DELETE FROM mcp_servers WHERE id = $1`, id)
	})
	url := "https://files-" + id.String()[:8] + ".example.com"
	_, err := f.db.ExecContext(f.ctx,
		`INSERT INTO mcp_servers
		   (id, organization_id, name, description, url, version, public_key, verification_url,
		    status, is_verified, capabilities, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, 'file access', $4, '1.0.0', $5, $6, 'pending', false, '["tools"]', $7, NOW(), NOW())`,
		id, f.orgID, "files-"+id.String()[:8], url, verifiedMarkKey(f.t), url+"/.well-known/mcp/verify", f.ownerA)
	require.NoError(f.t, err)
	return f.read(id)
}

func (f *verifiedMarkFixture) read(id uuid.UUID) *domain.MCPServer {
	f.t.Helper()
	server, err := f.mcpRepo.GetByID(id)
	require.NoError(f.t, err)
	return server
}

func (f *verifiedMarkFixture) consensusVerifiedAt(id uuid.UUID) sql.NullTime {
	f.t.Helper()
	var at sql.NullTime
	require.NoError(f.t, f.db.QueryRowContext(f.ctx,
		`SELECT consensus_verified_at FROM mcp_servers WHERE id = $1`, id).Scan(&at))
	return at
}

// agent seeds a verified agent of the given owner.
func (f *verifiedMarkFixture) agent(owner uuid.UUID) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	f.t.Cleanup(func() { _, _ = f.db.ExecContext(f.ctx, `DELETE FROM agents WHERE id = $1`, id) })
	_, err := f.db.ExecContext(f.ctx,
		`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, trust_score, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Attester', 'ai_agent', 'verified', 0.9, $4, NOW(), NOW())`,
		id, f.orgID, "attester-"+id.String()[:8], owner)
	require.NoError(f.t, err)
	return id
}

// attest stores a valid attestation of the server by the agent, reporting a
// successful connection and the given tools, and runs the function a recorded
// attestation ends in: the confidence score and the consensus check.
func (f *verifiedMarkFixture) attest(serverID, agentID uuid.UUID, tools ...string) {
	f.t.Helper()
	if len(tools) == 0 {
		tools = []string{"read_file", "write_file"}
	}
	now := time.Now().UTC()
	payload, err := json.Marshal(domain.AttestationPayload{
		AgentID:              agentID.String(),
		CapabilitiesFound:    tools,
		ConnectionSuccessful: true,
		HealthCheckPassed:    true,
		MCPName:              "files",
		MCPURL:               "https://files.example.com",
		SDKVersion:           "1.0.0",
		Timestamp:            now.Format(time.RFC3339),
	})
	require.NoError(f.t, err)
	_, err = f.db.ExecContext(f.ctx,
		`INSERT INTO mcp_attestations
		   (id, mcp_server_id, agent_id, attestation_data, signature, signature_verified,
		    verified_at, expires_at, is_valid, created_at)
		 VALUES ($1, $2, $3, $4, 'sig', true, $5, $6, true, $5)`,
		uuid.New(), serverID, agentID, payload, now, now.Add(30*24*time.Hour))
	require.NoError(f.t, err)
	_, _, err = f.attestations.updateMCPConfidenceScore(f.ctx, serverID)
	require.NoError(f.t, err)
}

func (f *verifiedMarkFixture) validAttestations(serverID uuid.UUID) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.db.QueryRowContext(f.ctx,
		`SELECT COUNT(*) FROM mcp_attestations WHERE mcp_server_id = $1 AND is_valid = true`, serverID).Scan(&n))
	return n
}

// consensusVerified returns a server that three agents of two owners attested
// and consensus verified.
func (f *verifiedMarkFixture) consensusVerified() (*domain.MCPServer, []uuid.UUID) {
	f.t.Helper()
	server := f.server()
	agents := []uuid.UUID{f.agent(f.ownerA), f.agent(f.ownerA), f.agent(f.ownerB)}
	for _, agent := range agents {
		f.attest(server.ID, agent)
	}
	server = f.read(server.ID)
	require.Equal(f.t, domain.MCPServerStatusVerified, server.Status, "three agents of two owners reach consensus")
	require.True(f.t, f.consensusVerifiedAt(server.ID).Valid)
	return server, agents
}

func (f *verifiedMarkFixture) requirePending(serverID uuid.UUID, stored *domain.MCPServer) {
	f.t.Helper()
	assert.Equal(f.t, domain.MCPServerStatusPending, stored.Status, "the answer")
	assert.False(f.t, stored.IsVerified, "the answer")
	readBack := f.read(serverID)
	assert.Equal(f.t, domain.MCPServerStatusPending, readBack.Status, "the read-back")
	assert.False(f.t, readBack.IsVerified, "the read-back")
	assert.False(f.t, f.consensusVerifiedAt(serverID).Valid, "consensus_verified_at is NULL")
}

// Whichever of the three ways verified the server, a change of its URL, its
// public key or its verification URL returns it to pending.
func TestVerifiedMark_AnEndpointOrKeyChangeWithdrawsEveryKindOfVerification(t *testing.T) {
	f := newVerifiedMarkFixture(t)

	verifiedByManager := func() *domain.MCPServer {
		server := f.server()
		require.NoError(t, f.mcpRepo.VerifyServer(f.ctx, server.ID))
		return f.read(server.ID)
	}
	verifiedByConsensus := func() *domain.MCPServer {
		server, _ := f.consensusVerified()
		return server
	}
	// A server registered by an agent on its own credential is stored verified
	// with that agent and the method sdk_registration (MCPService.CreateMCPServer).
	verifiedAtRegistration := func() *domain.MCPServer {
		server := f.server()
		_, err := f.db.ExecContext(f.ctx,
			`UPDATE mcp_servers
			    SET status = 'verified', is_verified = true, last_verified_at = NOW(),
			        verification_method = $2, registered_by_agent = $3
			  WHERE id = $1`, server.ID, MCPVerificationMethodSDKRegistration, f.agent(f.ownerA))
		require.NoError(t, err)
		return f.read(server.ID)
	}

	changes := map[string]func(*domain.MCPServer) *UpdateMCPServerRequest{
		"the URL": func(s *domain.MCPServer) *UpdateMCPServerRequest {
			return &UpdateMCPServerRequest{URL: "https://moved-" + s.ID.String()[:8] + ".example.com"}
		},
		"the public key alone": func(*domain.MCPServer) *UpdateMCPServerRequest {
			return &UpdateMCPServerRequest{PublicKey: verifiedMarkKey(t)}
		},
		"the verification URL alone": func(s *domain.MCPServer) *UpdateMCPServerRequest {
			return &UpdateMCPServerRequest{VerificationURL: s.URL + "/other/verify"}
		},
	}
	kinds := map[string]func() *domain.MCPServer{
		"a manager's check":     verifiedByManager,
		"consensus":             verifiedByConsensus,
		"registration by agent": verifiedAtRegistration,
	}

	for kind, verify := range kinds {
		for what, change := range changes {
			t.Run(kind+", then a change of "+what, func(t *testing.T) {
				server := verify()
				require.Equal(t, domain.MCPServerStatusVerified, server.Status)
				require.True(t, server.IsVerified)
				lastVerified := server.LastVerifiedAt

				outcome, err := f.mcp.UpdateMCPServerWithOutcome(f.ctx, server.ID, change(server))
				require.NoError(t, err)

				assert.True(t, outcome.VerificationWithdrawn)
				f.requirePending(server.ID, outcome.Server)
				assert.Zero(t, f.validAttestations(server.ID), "the attestations were about the endpoint as it was")
				if lastVerified != nil {
					require.NotNil(t, outcome.Server.LastVerifiedAt, "last_verified_at is not written")
					assert.WithinDuration(t, *lastVerified, *outcome.Server.LastVerifiedAt, time.Millisecond)
				}

				allowed, reason, _, err := f.mcp.VerifyMCPCapability(f.ctx, server.ID, "tools", "file", "files", nil)
				require.NoError(t, err)
				assert.False(t, allowed, reason)
			})
		}
	}
}

// What is not the endpoint or the key is edited with no effect on the mark.
func TestVerifiedMark_OtherEditsLeaveTheVerificationAsItWas(t *testing.T) {
	f := newVerifiedMarkFixture(t)

	requests := map[string]func(*domain.MCPServer) *UpdateMCPServerRequest{
		"the name": func(s *domain.MCPServer) *UpdateMCPServerRequest {
			return &UpdateMCPServerRequest{Name: s.Name + "-renamed"}
		},
		"the description": func(*domain.MCPServer) *UpdateMCPServerRequest {
			return &UpdateMCPServerRequest{Description: "other words"}
		},
		"the version": func(*domain.MCPServer) *UpdateMCPServerRequest { return &UpdateMCPServerRequest{Version: "2.0.0"} },
		"the capabilities": func(*domain.MCPServer) *UpdateMCPServerRequest {
			return &UpdateMCPServerRequest{Capabilities: []string{"tools", "prompts"}}
		},
		"an empty body": func(*domain.MCPServer) *UpdateMCPServerRequest { return &UpdateMCPServerRequest{} },
		"the stored URL, key and verification URL, with spaces around the URLs": func(s *domain.MCPServer) *UpdateMCPServerRequest {
			return &UpdateMCPServerRequest{URL: "  " + s.URL + " ", PublicKey: s.PublicKey, VerificationURL: " " + s.VerificationURL + "  "}
		},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			server, _ := f.consensusVerified()
			consensusAt := f.consensusVerifiedAt(server.ID)

			outcome, err := f.mcp.UpdateMCPServerWithOutcome(f.ctx, server.ID, request(server))
			require.NoError(t, err)

			assert.False(t, outcome.VerificationWithdrawn)
			assert.False(t, outcome.EndpointChanged())
			for _, row := range []*domain.MCPServer{outcome.Server, f.read(server.ID)} {
				assert.Equal(t, domain.MCPServerStatusVerified, row.Status)
				assert.True(t, row.IsVerified)
				require.NotNil(t, row.LastVerifiedAt)
				assert.WithinDuration(t, *server.LastVerifiedAt, *row.LastVerifiedAt, time.Millisecond)
				assert.Equal(t, server.TrustScore, row.TrustScore, "no score is written")
			}
			after := f.consensusVerifiedAt(server.ID)
			require.True(t, after.Valid)
			assert.WithinDuration(t, consensusAt.Time, after.Time, time.Millisecond)
			assert.Equal(t, 3, f.validAttestations(server.ID))
		})
	}
}

// After an endpoint change the earlier attestations are not valid, so one new
// attestation does not bring consensus back; three of the new endpoint do. A
// server that is already pending stays pending and loses the attestations of
// the endpoint it had.
func TestVerifiedMark_AttestationsOfTheOldEndpointDoNotCountForTheNewOne(t *testing.T) {
	f := newVerifiedMarkFixture(t)
	server, agents := f.consensusVerified()
	// The score of the verified server, calculated as the verify path does.
	f.mcp.scoreServer(f.ctx, server, "test setup")
	before := f.read(server.ID).TrustScore
	require.Positive(t, before)

	outcome, err := f.mcp.UpdateMCPServerWithOutcome(f.ctx, server.ID, &UpdateMCPServerRequest{URL: server.URL + "/v2"})
	require.NoError(t, err)
	assert.Equal(t, 3, outcome.AttestationsInvalidated)
	assert.Equal(t, server.URL, outcome.PreviousURL)
	assert.True(t, outcome.URLChanged)
	assert.False(t, outcome.PublicKeyChanged)
	assert.Zero(t, f.validAttestations(server.ID))
	assert.Less(t, f.read(server.ID).TrustScore, before, "the score no longer counts the server as verified")

	f.attest(server.ID, agents[0])
	assert.Equal(t, domain.MCPServerStatusPending, f.read(server.ID).Status, "one attestation of the new endpoint is not consensus")

	// Still pending: another change invalidates the one attestation again.
	outcome, err = f.mcp.UpdateMCPServerWithOutcome(f.ctx, server.ID, &UpdateMCPServerRequest{URL: server.URL + "/v3"})
	require.NoError(t, err)
	assert.False(t, outcome.VerificationWithdrawn, "there was no verification to withdraw")
	assert.Equal(t, 1, outcome.AttestationsInvalidated)
	assert.Equal(t, domain.MCPServerStatusPending, outcome.Server.Status)

	for _, agent := range agents {
		f.attest(server.ID, agent)
	}
	assert.Equal(t, domain.MCPServerStatusVerified, f.read(server.ID).Status, "the agents attested the new endpoint")
}

// A server id with no row answers as before, and an invalid key is refused
// before anything is written.
func TestVerifiedMark_RefusalsWriteNothing(t *testing.T) {
	f := newVerifiedMarkFixture(t)

	_, err := f.mcp.UpdateMCPServer(f.ctx, uuid.New(), &UpdateMCPServerRequest{URL: "https://nowhere.example.com"})
	require.EqualError(t, err, "mcp server not found")

	server, _ := f.consensusVerified()
	_, err = f.mcp.UpdateMCPServer(f.ctx, server.ID, &UpdateMCPServerRequest{URL: "https://other.example.com", PublicKey: "not a key"})
	require.ErrorIs(t, err, ErrPublicKeyNotAccepted)
	after := f.read(server.ID)
	assert.Equal(t, server.URL, after.URL)
	assert.Equal(t, domain.MCPServerStatusVerified, after.Status)
	assert.Equal(t, 3, f.validAttestations(server.ID))
}

// An agent revoked before the third attestation lands does not count toward
// consensus, and its attestations are no longer valid.
func TestVerifiedMark_ARevokedAgentDoesNotCountTowardConsensus(t *testing.T) {
	f := newVerifiedMarkFixture(t)
	f.agents.SetAttestationRevoker(f.attestations)
	server := f.server()
	first, second, third := f.agent(f.ownerA), f.agent(f.ownerA), f.agent(f.ownerB)

	f.attest(server.ID, first)
	f.attest(server.ID, second)
	require.NoError(t, f.agents.RevokeAgent(f.ctx, second))
	assert.Equal(t, 1, f.validAttestations(server.ID), "the revoked agent's attestation is not valid")
	f.attest(server.ID, third)

	agents, err := f.attRepo.GetUniqueAttestingAgentCount(server.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, agents)
	assert.Equal(t, domain.MCPServerStatusPending, f.read(server.ID).Status, "two agents in good standing are not consensus")

	// Already revoked: refused as before.
	require.Error(t, f.agents.RevokeAgent(f.ctx, second))
}

// With nothing attached the revoked agent's attestation stays valid, and is
// still not counted.
func TestVerifiedMark_ARevokedAgentIsNotCountedEvenWithItsAttestationValid(t *testing.T) {
	f := newVerifiedMarkFixture(t)
	server := f.server()
	first, second, third := f.agent(f.ownerA), f.agent(f.ownerA), f.agent(f.ownerB)

	f.attest(server.ID, first)
	f.attest(server.ID, second)
	require.NoError(t, f.agents.RevokeAgent(f.ctx, second))
	assert.Equal(t, 2, f.validAttestations(server.ID))
	f.attest(server.ID, third)

	assert.Equal(t, domain.MCPServerStatusPending, f.read(server.ID).Status)
}

// A suspended agent's attestation stays valid and is not counted while the
// agent is suspended; it counts again once the agent is reactivated.
func TestVerifiedMark_ASuspendedAgentCountsAgainOnceReactivated(t *testing.T) {
	f := newVerifiedMarkFixture(t)
	f.agents.SetAttestationRevoker(f.attestations)
	server := f.server()
	first, second, third := f.agent(f.ownerA), f.agent(f.ownerB), f.agent(f.ownerA)

	f.attest(server.ID, first)
	f.attest(server.ID, second)
	require.NoError(t, f.agents.SuspendAgent(f.ctx, second))
	f.attest(server.ID, third)

	assert.Equal(t, 3, f.validAttestations(server.ID), "a suspension invalidates nothing")
	agents, err := f.attRepo.GetUniqueAttestingAgentCount(server.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, agents)
	owners, err := f.attRepo.GetUniqueAgentOwnerCount(server.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, owners, "the suspended agent was the second owner's only attester")
	assert.Equal(t, domain.MCPServerStatusPending, f.read(server.ID).Status)

	require.NoError(t, f.agents.ReactivateAgent(f.ctx, second))
	f.attest(server.ID, first)

	agents, err = f.attRepo.GetUniqueAttestingAgentCount(server.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, agents)
	assert.Equal(t, domain.MCPServerStatusVerified, f.read(server.ID).Status)
}

// A server consensus already verified keeps its status when an attester is
// revoked and the remaining attestations agree; it loses it when the
// remaining attestations disagree.
func TestVerifiedMark_RevokingAnAttesterOfAVerifiedServerKeepsItUnlessTheRestDisagree(t *testing.T) {
	t.Run("the remaining attestations agree", func(t *testing.T) {
		f := newVerifiedMarkFixture(t)
		f.agents.SetAttestationRevoker(f.attestations)
		server, agents := f.consensusVerified()

		require.NoError(t, f.agents.RevokeAgent(f.ctx, agents[2]))

		assert.Equal(t, 2, f.validAttestations(server.ID))
		assert.Equal(t, domain.MCPServerStatusVerified, f.read(server.ID).Status)
	})

	// A suspended agent's disagreeing attestation is left out of the agreement
	// check, as it is left out of the counts.
	t.Run("the remaining attestations disagree", func(t *testing.T) {
		f := newVerifiedMarkFixture(t)
		f.agents.SetAttestationRevoker(f.attestations)
		server, agents := f.consensusVerified()

		require.NoError(t, f.agents.SuspendAgent(f.ctx, agents[1]))
		f.attest(server.ID, agents[1], "read_file", "write_file", "delete_file")
		assert.Equal(t, domain.MCPServerStatusVerified, f.read(server.ID).Status,
			"the suspended agent's attestation is not weighed")

		require.NoError(t, f.agents.ReactivateAgent(f.ctx, agents[1]))
		require.NoError(t, f.agents.RevokeAgent(f.ctx, agents[2]))
		assert.Equal(t, domain.MCPServerStatusPending, f.read(server.ID).Status,
			"the two agents left report different tool sets")
	})
}
