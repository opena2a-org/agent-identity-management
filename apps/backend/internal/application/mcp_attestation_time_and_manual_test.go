package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run MCPAttestationService.VerifyAndRecordAttestation and RecordManualAttestation on
// the repositories the service uses, over the mock database the rest of the suite uses. The mock
// answers the expected statements in order and fails any other, so a test that expects no write
// after a refusal proves that nothing was stored and that the challenge was not marked used.

// attestationFixture is one organization's server and one verified agent with a registered key.
type attestationFixture struct {
	svc      *MCPAttestationService
	mock     sqlmock.Sqlmock
	orgID    uuid.UUID
	serverID uuid.UUID
	agentID  uuid.UUID
	key      ed25519.PrivateKey
}

func newAttestationFixture(t *testing.T) *attestationFixture {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return &attestationFixture{
		svc: NewMCPAttestationService(
			repository.NewMCPAttestationRepository(db),
			repository.NewAgentRepository(db),
			repository.NewMCPServerRepository(db),
			repository.NewUserRepository(db),
			nil,
			nil,
		),
		mock:     mock,
		orgID:    uuid.New(),
		serverID: uuid.New(),
		agentID:  uuid.New(),
		key:      key,
	}
}

func (f *attestationFixture) publicKey() string {
	return base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))
}

// expectServer answers one MCPServerRepository.GetByID with the fixture's server.
func (f *attestationFixture) expectServer(status domain.MCPServerStatus, confidence float64) {
	now := time.Now().UTC()
	f.mock.ExpectQuery(`FROM mcp_servers\s+WHERE id = \$1`).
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
			f.serverID, f.orgID, "files", nil, "https://files.example.com", nil,
			nil, string(status), status == domain.MCPServerStatusVerified, nil, nil,
			[]byte("[]"), 0.5, nil, uuid.New(), now, now,
			"agent_attestation", 0, confidence, nil,
			"", "", nil, nil,
			nil, "", "",
			"", "",
		))
}

// expectAttester answers the reads VerifyAndRecordAttestation makes before it looks at the
// challenge and the timestamp: the server and the attesting agent.
func (f *attestationFixture) expectAttester() {
	f.expectServer(domain.MCPServerStatusPending, 0)
	expectAgentRow(f.mock, f.agentID, f.orgID, f.publicKey())
}

// expectChallenge answers MCPAttestationRepository.GetChallengeByValue with a challenge issued to
// the fixture's agent for the fixture's server. usedAt is nil for a challenge not yet used.
func (f *attestationFixture) expectChallenge(value string, usedAt *time.Time) {
	now := time.Now().UTC()
	f.mock.ExpectQuery(`FROM attestation_challenges\s+WHERE challenge = \$1`).
		WithArgs(value).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "challenge", "agent_id", "mcp_server_id", "expires_at", "used_at", "created_at",
		}).AddRow(uuid.New(), value, f.agentID, f.serverID, now.Add(4*time.Minute), usedAt, now.Add(-time.Minute)))
}

// signed builds the request an agent sends: its statement about the server, stating the given time
// and carrying the given challenge, signed with the agent's registered key.
func (f *attestationFixture) signed(t *testing.T, challenge string, at time.Time) *AttestMCPRequest {
	t.Helper()
	return f.signedAs(t, challenge, at.UTC().Format(time.RFC3339))
}

// signedAs is signed with the timestamp given as the text the request carries.
func (f *attestationFixture) signedAs(t *testing.T, challenge, timestamp string) *AttestMCPRequest {
	t.Helper()
	payload := domain.AttestationPayload{
		AgentID:              f.agentID.String(),
		MCPURL:               "https://files.example.com",
		MCPName:              "files",
		CapabilitiesFound:    []string{"read_file", "write_file"},
		ConnectionSuccessful: true,
		HealthCheckPassed:    true,
		ConnectionLatencyMs:  12,
		Timestamp:            timestamp,
		SDKVersion:           "1.0.0",
		Challenge:            challenge,
	}
	canonical, err := payload.ToCanonicalJSON()
	require.NoError(t, err)
	return &AttestMCPRequest{
		Attestation: payload,
		Signature:   base64.StdEncoding.EncodeToString(ed25519.Sign(f.key, canonical)),
	}
}

// storedAttestation is one row of the valid-attestations read.
type storedAttestation struct {
	agentID   *uuid.UUID // nil for a manual attestation
	dataAgent string     // the agent ID in the attestation data: the user's ID for a manual one
	signature string
	verified  bool
	at        time.Time
	tools     []string
}

func agentAttestationRow(agentID uuid.UUID, at time.Time) storedAttestation {
	return storedAttestation{
		agentID: &agentID, dataAgent: agentID.String(), signature: "sig", verified: true, at: at,
		tools: []string{"read_file", "write_file"},
	}
}

func manualAttestationRow(user string, at time.Time) storedAttestation {
	return storedAttestation{dataAgent: user, signature: "manual-attestation", at: at, tools: []string{"read_file"}}
}

// expectStoredAttestations answers MCPAttestationRepository.GetValidAttestationsByMCP.
func (f *attestationFixture) expectStoredAttestations(t *testing.T, stored []storedAttestation) {
	t.Helper()
	rows := sqlmock.NewRows([]string{
		"id", "mcp_server_id", "agent_id", "attestation_data", "signature",
		"signature_verified", "verified_at", "expires_at", "is_valid", "created_at",
		"agent_name", "agent_trust_score", "agent_status",
	})
	for _, a := range stored {
		payload, err := json.Marshal(domain.AttestationPayload{
			AgentID:              a.dataAgent,
			CapabilitiesFound:    a.tools,
			ConnectionSuccessful: true,
			HealthCheckPassed:    true,
			MCPName:              "files",
			MCPURL:               "https://files.example.com",
			Timestamp:            a.at.Format(time.RFC3339),
		})
		require.NoError(t, err)
		if a.agentID == nil {
			rows.AddRow(uuid.New(), f.serverID, nil, payload, a.signature,
				a.verified, a.at, a.at.Add(90*24*time.Hour), true, a.at, nil, nil, nil)
			continue
		}
		rows.AddRow(uuid.New(), f.serverID, *a.agentID, payload, a.signature,
			a.verified, a.at, a.at.Add(30*24*time.Hour), true, a.at,
			"agent", 0.9, string(domain.AgentStatusVerified))
	}
	f.mock.ExpectQuery(`FROM mcp_attestations a\s+LEFT JOIN agents ag(?s:.*)AND a\.is_valid = true`).
		WithArgs(f.serverID).
		WillReturnRows(rows)
}

// sameInstant matches a time argument by the instant it names.
type sameInstant struct{ want time.Time }

func (m sameInstant) Match(v driver.Value) bool {
	got, ok := v.(time.Time)
	return ok && got.Equal(m.want)
}

// expectScoreStored expects the confidence score, the attestation count and the date of the newest
// attestation to be written to the server.
func (f *attestationFixture) expectScoreStored(score float64, count int, newest time.Time) {
	f.mock.ExpectExec(`UPDATE mcp_servers\s+SET\s+confidence_score = \$1,\s+attestation_count = \$2,\s+last_attested_at = \$3`).
		WithArgs(score, count, sameInstant{newest}, sqlmock.AnyArg(), f.serverID).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

// expectAgentCount answers the count of attesting agents the consensus check reads first.
func (f *attestationFixture) expectAgentCount(agents int) {
	f.mock.ExpectQuery(`SELECT COUNT\(DISTINCT ma\.agent_id\)\s+FROM mcp_attestations ma`).
		WithArgs(f.serverID, pq.Array(domain.AgentStatusNamesPermittingAuth())).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(agents))
}

// expectAttestationInsert expects one attestation row to be stored. Each of the three is a value
// the statement must be given, or a matcher such as sqlmock.AnyArg().
func (f *attestationFixture) expectAttestationInsert(data, signature, signatureVerified driver.Value) {
	f.mock.ExpectQuery(`INSERT INTO mcp_attestations`).
		WithArgs(sqlmock.AnyArg(), f.serverID, sqlmock.AnyArg(), data, signature,
			signatureVerified, sqlmock.AnyArg(), sqlmock.AnyArg(), true, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(uuid.New(), time.Now().UTC()))
}

// expectRecorded expects everything VerifyAndRecordAttestation writes for an accepted attestation
// of the fixture's agent: the challenge marked used first, then the row, the score and the
// connection. stored is what the valid-attestations read returns after the row is stored. When
// verifies is set the counts clear the consensus thresholds and the server is marked verified.
func (f *attestationFixture) expectRecorded(t *testing.T, stored []storedAttestation, score float64, verifies bool) {
	t.Helper()
	f.mock.ExpectExec(`UPDATE attestation_challenges\s+SET used_at = \$1\s+WHERE id = \$2 AND used_at IS NULL`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.expectAttestationInsert(sqlmock.AnyArg(), sqlmock.AnyArg(), true)
	f.expectStoredAttestations(t, stored)
	newest := stored[0].at
	for _, a := range stored {
		if a.at.After(newest) {
			newest = a.at
		}
	}
	f.expectScoreStored(score, len(stored), newest)
	f.expectServer(domain.MCPServerStatusPending, score)
	if verifies {
		f.expectAgentCount(DefaultMinAgentsForConsensus)
		f.mock.ExpectQuery(`SELECT COUNT\(DISTINCT a\.created_by\)\s+FROM mcp_attestations ma`).
			WithArgs(f.serverID, pq.Array(domain.AgentStatusNamesPermittingAuth())).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(DefaultMinOwnersForConsensus))
		f.expectStoredAttestations(t, stored)
		expectVerified(f.mock, f.serverID)
	} else {
		f.expectAgentCount(1)
	}
	f.mock.ExpectQuery(`FROM agent_mcp_connections\s+WHERE agent_id = \$1 AND mcp_server_id = \$2`).
		WithArgs(f.agentID, f.serverID).
		WillReturnError(sql.ErrNoRows)
	f.mock.ExpectQuery(`INSERT INTO agent_mcp_connections`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).
			AddRow(uuid.New(), time.Now().UTC(), time.Now().UTC()))
}

// The time an attestation states must be the server's current time: no older than
// MaxAttestationAge, and no further ahead of the server's clock than AttestationClockAllowance.
// A timestamp older than the limit and one that does not parse are refused as they were before.
// A refused attestation stores nothing, leaves the server's confidence score as it was and leaves
// its challenge unused: the mock fails the mark-used statement, the insert and the score update,
// none of which a refusal case expects.
func TestAttestation_StatesTheCurrentTime(t *testing.T) {
	require.Equal(t, 5*time.Minute, MaxAttestationAge)
	require.Equal(t, time.Minute, AttestationClockAllowance)

	cases := []struct {
		name       string
		challenge  string
		offset     time.Duration // the stated time, from the server's clock
		stated     string        // a timestamp sent as written, in place of the offset
		wantStored bool
	}{
		{"one day ahead, with a good challenge", "challenge-a", 24 * time.Hour, "", false},
		{"one day ahead, with no challenge", "", 24 * time.Hour, "", false},
		{"two minutes ahead, with a good challenge", "challenge-b", 2 * time.Minute, "", false},
		{"two minutes ahead, with no challenge", "", 2 * time.Minute, "", false},
		{"thirty seconds ahead, inside the allowance", "challenge-c", 30 * time.Second, "", true},
		{"now", "challenge-d", 0, "", true},
		{"four minutes old", "challenge-e", -4 * time.Minute, "", true},
		{"six minutes old, with a good challenge", "challenge-f", -6 * time.Minute, "", false},
		{"six minutes old, with no challenge", "", -6 * time.Minute, "", false},
		{"a timestamp that does not parse", "challenge-g", 0, "tomorrow", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttestationFixture(t)
			now := time.Now().UTC()

			f.expectAttester()
			if tc.challenge != "" {
				f.expectChallenge(tc.challenge, nil)
			}
			if tc.wantStored {
				// One agent's attestation: 20 points for the agent, 45 for its trust of 0.9 and
				// 25 for recency, halved.
				f.expectRecorded(t, []storedAttestation{agentAttestationRow(f.agentID, now)}, 45, false)
			}

			req := f.signed(t, tc.challenge, now.Add(tc.offset))
			if tc.stated != "" {
				req = f.signedAs(t, tc.challenge, tc.stated)
			}
			resp, err := f.svc.VerifyAndRecordAttestation(context.Background(), f.serverID, req)

			if tc.wantStored {
				require.NoError(t, err)
				assert.True(t, resp.Success)
				assert.Equal(t, 45.0, resp.MCPConfidenceScore)
			} else {
				require.Error(t, err)
				assert.True(t, errors.Is(err, ErrAttestationInvalid),
					"a refused timestamp is ErrAttestationInvalid, which the handler answers with its fixed refusal; got: %v", err)
				assert.Nil(t, resp)
			}
			require.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

// A challenge is good for one attestation. The first use marks it used before the row is stored;
// the same signed body sent again finds the challenge used and is refused with nothing stored.
// A body whose stated time is ahead of the clock does not get that far, so it cannot be the one
// that uses the challenge up.
func TestAttestation_AChallengeIsUsedOnceAndOnlyByAnAcceptedAttestation(t *testing.T) {
	f := newAttestationFixture(t)
	now := time.Now().UTC()

	// Refused for its time: the challenge is read and left unused.
	f.expectAttester()
	f.expectChallenge("challenge-a", nil)
	_, err := f.svc.VerifyAndRecordAttestation(context.Background(), f.serverID,
		f.signed(t, "challenge-a", now.Add(24*time.Hour)))
	require.ErrorIs(t, err, ErrAttestationInvalid)

	// The same challenge with the current time: accepted, and marked used.
	req := f.signed(t, "challenge-a", now)
	f.expectAttester()
	f.expectChallenge("challenge-a", nil)
	f.expectRecorded(t, []storedAttestation{agentAttestationRow(f.agentID, now)}, 45, false)
	resp, err := f.svc.VerifyAndRecordAttestation(context.Background(), f.serverID, req)
	require.NoError(t, err)
	require.True(t, resp.Success)

	// The same body a second time: the challenge is now used.
	usedAt := time.Now().UTC()
	f.expectAttester()
	f.expectChallenge("challenge-a", &usedAt)
	_, err = f.svc.VerifyAndRecordAttestation(context.Background(), f.serverID, req)
	require.ErrorIs(t, err, ErrAttestationInvalid)

	require.NoError(t, f.mock.ExpectationsWereMet())
}

// Consensus is unchanged: the third attestation, sent with a challenge, of three agents of two
// owners that report the same tools verifies the server at the existing thresholds. A user's five
// manual attestations beside them add one step of manual points, not five.
func TestAttestation_ConsensusStillVerifiesAtTheExistingThresholds(t *testing.T) {
	f := newAttestationFixture(t)
	now := time.Now().UTC()
	user := uuid.New().String()

	stored := []storedAttestation{
		agentAttestationRow(f.agentID, now),
		agentAttestationRow(uuid.New(), now.Add(-time.Hour)),
		agentAttestationRow(uuid.New(), now.Add(-2*time.Hour)),
	}
	for i := 0; i < 5; i++ {
		stored = append(stored, manualAttestationRow(user, now.Add(-time.Duration(i+3)*time.Hour)))
	}

	f.expectAttester()
	f.expectChallenge("challenge-a", nil)
	// Three agents give 60 points, their trust of 0.9 gives 45, recency 25 and the one user's
	// manual attestations 5: 135, halved. Four attestations take part: three agents' and one user's.
	const score = 67.5
	require.GreaterOrEqual(t, score, MinConfidenceScoreForVerification)
	f.mock.ExpectExec(`UPDATE attestation_challenges\s+SET used_at = \$1\s+WHERE id = \$2 AND used_at IS NULL`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.expectAttestationInsert(sqlmock.AnyArg(), sqlmock.AnyArg(), true)
	f.expectStoredAttestations(t, stored)
	f.expectScoreStored(score, 4, now)
	f.expectServer(domain.MCPServerStatusPending, score)
	f.expectAgentCount(DefaultMinAgentsForConsensus)
	f.mock.ExpectQuery(`SELECT COUNT\(DISTINCT a\.created_by\)\s+FROM mcp_attestations ma`).
		WithArgs(f.serverID, pq.Array(domain.AgentStatusNamesPermittingAuth())).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(DefaultMinOwnersForConsensus))
	f.expectStoredAttestations(t, stored)
	expectVerified(f.mock, f.serverID)
	f.mock.ExpectQuery(`FROM agent_mcp_connections\s+WHERE agent_id = \$1 AND mcp_server_id = \$2`).
		WithArgs(f.agentID, f.serverID).
		WillReturnError(sql.ErrNoRows)
	f.mock.ExpectQuery(`INSERT INTO agent_mcp_connections`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(uuid.New(), now, now))

	resp, err := f.svc.VerifyAndRecordAttestation(context.Background(), f.serverID, f.signed(t, "challenge-a", now))
	require.NoError(t, err)
	assert.Equal(t, score, resp.MCPConfidenceScore)
	assert.Equal(t, 4, resp.AttestationCount)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// captured keeps the value a statement was given, so a later read can return what was stored.
type captured struct{ value driver.Value }

func (c *captured) Match(v driver.Value) bool {
	c.value = v
	return true
}

// A manual attestation is a user's statement made through the dashboard. Nothing is signed, so the
// row is stored with its signature-verified flag false, and the listing returns it so.
func TestManualAttestation_IsStoredAndListedWithNoVerifiedSignature(t *testing.T) {
	f := newAttestationFixture(t)
	userID := uuid.New()
	now := time.Now().UTC()

	data, signature, signatureVerified := &captured{}, &captured{}, &captured{}
	f.expectServer(domain.MCPServerStatusPending, 0)
	f.expectAttestationInsert(data, signature, signatureVerified)
	f.expectStoredAttestations(t, []storedAttestation{manualAttestationRow(userID.String(), now)})
	// One user's manual attestation: 5 manual points and 25 for recency, halved.
	f.expectScoreStored(15, 1, now)
	f.expectServer(domain.MCPServerStatusPending, 15)
	f.expectAgentCount(0)

	resp, err := f.svc.RecordManualAttestation(context.Background(), f.serverID, userID, f.orgID,
		[]string{"read_file"}, true, true, "checked by hand")
	require.NoError(t, err)
	require.True(t, resp.Success)

	assert.Equal(t, false, signatureVerified.value, "nothing was signed, so the stored flag is false")
	assert.Equal(t, "manual-attestation", signature.value)

	// The listing reads the stored row back and returns the flag as stored.
	f.expectServer(domain.MCPServerStatusPending, 15)
	f.mock.ExpectQuery(`FROM mcp_attestations a\s+LEFT JOIN agents ag ON ag\.id = a\.agent_id\s+WHERE a\.mcp_server_id = \$1\s+ORDER BY`).
		WithArgs(f.serverID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "mcp_server_id", "agent_id", "attestation_data", "signature",
			"signature_verified", "verified_at", "expires_at", "is_valid", "created_at",
			"agent_name", "agent_trust_score",
		}).AddRow(uuid.New(), f.serverID, nil, data.value, signature.value,
			signatureVerified.value, now, now.Add(90*24*time.Hour), true, now, nil, nil))
	f.mock.ExpectQuery(`FROM users\s+WHERE id = \$1`).WithArgs(userID).WillReturnError(sql.ErrNoRows)

	listed, _, _, err := f.svc.GetMCPAttestations(context.Background(), f.serverID)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "manual", listed[0].AttestationType)
	assert.False(t, listed[0].SignatureVerified)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// A user's manual attestations count once in the confidence score. Each case is the valid rows the
// server holds once the attestation being recorded is stored, and what the score then is: the
// manual points are 5 for each user up to 25, the recency share and the attestation count are
// those of the newest row of each user, and the date is that of the newest row.
func TestConfidenceScore_AUsersManualAttestationsCountOnce(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	alice, bob := uuid.New().String(), uuid.New().String()
	old := now.Add(-30 * 24 * time.Hour) // older than the seven days the recency share looks at

	manyUsers := func(n int) []storedAttestation {
		rows := make([]storedAttestation, 0, n)
		for i := 0; i < n; i++ {
			rows = append(rows, manualAttestationRow(uuid.New().String(), now))
		}
		return rows
	}
	repeated := func(user string, n int) []storedAttestation {
		rows := make([]storedAttestation, 0, n)
		for i := 0; i < n; i++ {
			rows = append(rows, manualAttestationRow(user, now.Add(-time.Duration(i)*time.Minute)))
		}
		return rows
	}

	cases := []struct {
		name      string
		stored    []storedAttestation
		wantScore float64
		wantCount int
	}{
		{"one user's first", repeated(alice, 1), 15, 1},
		{"one user's second leaves the score where the first put it", repeated(alice, 2), 15, 1},
		{"one user's tenth changes nothing the ninth did not", repeated(alice, 10), 15, 1},
		{"a second user raises the manual points by one step",
			append(repeated(alice, 2), manualAttestationRow(bob, now)), 17.5, 2},
		{"five users reach the cap", manyUsers(5), 25, 5},
		{"six users give no more than the cap", manyUsers(6), 25, 6},
		{"only the newest of a user's rows takes part in the recency share",
			[]storedAttestation{manualAttestationRow(alice, now), manualAttestationRow(alice, old)}, 15, 1},
		{"rows whose user cannot be read count together as one",
			[]storedAttestation{manualAttestationRow("", now), manualAttestationRow("not-a-user-id", now)}, 15, 1},
		{"an agent's attestations are not folded into a user's",
			[]storedAttestation{agentAttestationRow(uuid.New(), now), manualAttestationRow(alice, now), manualAttestationRow(alice, old)},
			// 20 for the agent, 45 for its trust of 0.9, 5 manual, 25 for recency, halved.
			47.5, 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttestationFixture(t)
			f.expectServer(domain.MCPServerStatusPending, 0)
			f.expectAttestationInsert(sqlmock.AnyArg(), "manual-attestation", false)
			f.expectStoredAttestations(t, tc.stored)
			f.expectScoreStored(tc.wantScore, tc.wantCount, now)
			f.expectServer(domain.MCPServerStatusPending, tc.wantScore)
			f.expectAgentCount(0)

			resp, err := f.svc.RecordManualAttestation(context.Background(), f.serverID, uuid.New(), f.orgID,
				[]string{"read_file"}, true, true, "")
			require.NoError(t, err)
			assert.Equal(t, tc.wantScore, resp.MCPConfidenceScore)
			assert.Equal(t, tc.wantCount, resp.AttestationCount)
			require.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

// The rule is applied to the rows as read, whenever the score is computed: rows stored earlier are
// not rewritten. An earlier manual row carries a true signature-verified flag; it is counted like
// any other manual row of its user.
func TestNewestManualAttestationPerUser(t *testing.T) {
	now := time.Now().UTC()
	user := uuid.New()
	agent := uuid.New()
	manual := func(userID string, at time.Time, flag bool) *domain.MCPAttestation {
		return &domain.MCPAttestation{
			ID: uuid.New(), Signature: "manual-attestation", SignatureVerified: flag, IsValid: true,
			AttestationData: domain.AttestationPayload{AgentID: userID}, VerifiedAt: &at, CreatedAt: at,
		}
	}
	earlier := manual(user.String(), now.Add(-48*time.Hour), true)
	newest := manual(user.String(), now, false)
	other := manual(uuid.New().String(), now.Add(-time.Hour), true)
	unreadableA := manual("", now.Add(-time.Hour), true)
	unreadableB := manual("someone", now, true)
	signedRow := &domain.MCPAttestation{
		ID: uuid.New(), AgentID: &agent, Signature: "sig", SignatureVerified: true, IsValid: true,
		AttestationData: domain.AttestationPayload{AgentID: agent.String()}, VerifiedAt: &now, CreatedAt: now,
	}
	signedAgain := &domain.MCPAttestation{
		ID: uuid.New(), AgentID: &agent, Signature: "sig-2", SignatureVerified: true, IsValid: true,
		AttestationData: domain.AttestationPayload{AgentID: agent.String()}, VerifiedAt: &now, CreatedAt: now,
	}

	got := newestManualAttestationPerUser([]*domain.MCPAttestation{
		earlier, signedRow, newest, other, unreadableA, signedAgain, unreadableB,
	})
	assert.Equal(t, []*domain.MCPAttestation{signedRow, newest, other, signedAgain, unreadableB}, got,
		"every agent attestation stays; of each user's manual ones, and of those with no readable user, only the newest")
	assert.Empty(t, newestManualAttestationPerUser(nil))
}
