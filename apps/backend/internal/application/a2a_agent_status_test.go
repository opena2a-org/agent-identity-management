package application

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every A2A function that makes the server sign, attest or vouch for an agent
// reads the agent's one status, agents.status, through
// domain.AgentStatusPermitsAuth. The tests below hold each of them to it: an
// agent that is suspended, revoked or in a status outside the known ones is
// refused, and a verified or pending agent is served as before.

// statusAfterRevoke is the status the product's revoke operation,
// AgentService.RevokeAgent, stores on the agent row.
func statusAfterRevoke(t *testing.T) domain.AgentStatus {
	t.Helper()
	s, repo, agent := revocableAgentService(t)
	require.NoError(t, s.RevokeAgent(context.Background(), agent.ID))
	repo.AssertCalled(t, "Update", agent)
	return agent.Status
}

// statusesThatDoNotPermit are the statuses each function refuses: suspended,
// the one RevokeAgent stores, and one outside the known ones.
func statusesThatDoNotPermit(t *testing.T) []domain.AgentStatus {
	t.Helper()
	return []domain.AgentStatus{domain.AgentStatusSuspended, statusAfterRevoke(t), domain.AgentStatus("disabled")}
}

// a2aStatusFixture is an A2AService whose every repository reads one mock
// database, matched in any order, with a key vault and a card attestation key.
type a2aStatusFixture struct {
	svc   *A2AService
	mock  sqlmock.Sqlmock
	vault *crypto.KeyVault
	orgID uuid.UUID
}

func newA2AStatusFixture(t *testing.T) *a2aStatusFixture {
	t.Helper()
	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)

	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	vault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)
	ring, err := crypto.LoadSigningKeyRing(vault, func(string) string { return "" })
	require.NoError(t, err)

	return &a2aStatusFixture{
		svc: &A2AService{
			cardRepo:           repository.NewA2AAgentCardRepository(db),
			skillRepo:          repository.NewA2ASkillRepository(db),
			trustScoreRepo:     repository.NewA2ATrustScoreRepository(db),
			nonceRepo:          repository.NewA2ARequestNonceRepository(db),
			attestationRepo:    repository.NewA2AAgentAttestationRepository(db),
			securityRepo:       repository.NewA2ASecuritySettingsRepository(db),
			violationRepo:      repository.NewA2ASecurityViolationRepository(db),
			agentRepo:          repository.NewAgentRepository(db),
			capabilityRepo:     &fakeCapabilityReader{},
			keyVault:           vault,
			cardAttestationKey: ring.Key(crypto.PurposeCardAttestation),
		},
		mock:  mock,
		vault: vault,
		orgID: uuid.New(),
	}
}

// agent answers every read of a new agent's row, in status, and returns its
// ID. The row carries a private key the server holds, so nothing but the
// status stands between the agent and a signature.
func (f *a2aStatusFixture) agent(t *testing.T, status domain.AgentStatus) uuid.UUID {
	t.Helper()
	id := uuid.New()
	pair, err := crypto.GenerateEd25519KeyPair()
	require.NoError(t, err)
	encoded := crypto.EncodeKeyPair(pair)
	encrypted, err := f.vault.EncryptPrivateKey(id, encoded.PrivateKeyBase64)
	require.NoError(t, err)

	now := time.Now().UTC()
	for i := 0; i < 4; i++ {
		f.mock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(id).WillReturnRows(
			sqlmock.NewRows(agentByIDColumns).AddRow(
				id.String(), f.orgID.String(), "billing-agent", "Billing Agent", nil, "ai_agent", string(status), nil,
				encoded.PublicKeyBase64, encrypted, "Ed25519", nil, nil, nil,
				0.8, nil, nil, []byte(registrationCapabilities), nil, now, now, uuid.New().String(), nil,
				nil, nil, nil, nil, nil,
				nil, nil, false, nil, nil, nil,
				"", "", nil, nil,
				nil, "", "",
				int64(0), false, nil,
				nil, nil, nil,
			))
	}
	return id
}

// noAgent answers every read of a new ID with no row, and returns the ID.
func (f *a2aStatusFixture) noAgent() uuid.UUID {
	id := uuid.New()
	for i := 0; i < 4; i++ {
		f.mock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(id).WillReturnRows(sqlmock.NewRows(agentByIDColumns))
	}
	return id
}

// unmet reports whether the expectation whose text holds statement is still
// waiting: the statement did not run. The mock names its first unmet
// expectation only, so a test registers the statement it asks about before
// any other.
func (f *a2aStatusFixture) unmet(statement string) bool {
	err := f.mock.ExpectationsWereMet()
	return err != nil && strings.Contains(err.Error(), statement)
}

func requireStatusRefusal(t *testing.T, err error, agentID uuid.UUID, status domain.AgentStatus) {
	t.Helper()
	require.ErrorIs(t, err, ErrAgentStatusNotPermitted)
	var refused *AgentStatusNotPermittedError
	require.True(t, errors.As(err, &refused), "the refusal carries the agent and its status")
	assert.Equal(t, agentID, refused.AgentID)
	assert.Equal(t, status, refused.Status)
}

func TestSignA2ARequestRefusesAnAgentWhoseStatusDoesNotPermit(t *testing.T) {
	for _, status := range statusesThatDoNotPermit(t) {
		t.Run(string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t)
			// Registered first, so it is the expectation reported when unmet.
			f.mock.ExpectExec(`INSERT INTO a2a_request_nonces`).WillReturnResult(sqlmock.NewResult(0, 1))
			id := f.agent(t, status)
			// Without a vault a key that was opened would fail the call
			// with another error than the status refusal.
			f.svc.keyVault = nil

			signature, err := f.svc.SignA2ARequest(context.Background(), id, "POST", "/api/v1/a2a/tasks", []byte(`{}`))
			requireStatusRefusal(t, err, id, status)
			assert.Nil(t, signature, "no signature is made")
			assert.True(t, f.unmet("a2a_request_nonces"), "a nonce was recorded for a refused request")
		})
	}
}

func TestSignA2ARequestSignsForAVerifiedAndAPendingAgent(t *testing.T) {
	for _, status := range []domain.AgentStatus{domain.AgentStatusVerified, domain.AgentStatusPending} {
		t.Run(string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t)
			f.mock.ExpectExec(`INSERT INTO a2a_request_nonces`).WillReturnResult(sqlmock.NewResult(0, 1))
			id := f.agent(t, status)

			signature, err := f.svc.SignA2ARequest(context.Background(), id, "POST", "/api/v1/a2a/tasks", []byte(`{}`))
			require.NoError(t, err)
			require.NotNil(t, signature)
			assert.NotEmpty(t, signature.Signature)
			assert.True(t, f.unmet("a2a_request_nonces"), "signing recorded the nonce of the signature it made: verification records it")
		})
	}
}

// a2aCardColumns are the columns the card reads select, in order.
var a2aCardColumns = []string{
	"id", "agent_id", "card_url", "card_data", "card_hash", "protocol_version",
	"attestation_signature", "attestation_issued_at", "attestation_expires_at",
	"is_valid", "validation_error", "last_fetched_at", "fetch_count", "created_at", "updated_at",
	"attestation_key_id", "attestation_alg", "attestation_format",
}

func addCardRow(rows *sqlmock.Rows, cardID, agentID uuid.UUID) *sqlmock.Rows {
	expired := time.Now().UTC().Add(-time.Hour)
	return rows.AddRow(
		cardID.String(), agentID.String(), "inline://"+agentID.String(), []byte(`{"name":"billing-agent"}`), strings.Repeat("ab", 32), "1.0.0",
		"b2xkLXNpZ25hdHVyZQ==", expired.Add(-24*time.Hour), expired,
		true, nil, nil, 1, expired, expired,
		"old-key", "Ed25519", CardAttestationFormatV2,
	)
}

// expectCardUpdate registers the statement that stores a refreshed
// attestation on the card cardID.
func (f *a2aStatusFixture) expectCardUpdate(cardID uuid.UUID) {
	args := make([]driver.Value, 16)
	for i := range args {
		args[i] = sqlmock.AnyArg()
	}
	args[15] = cardID
	f.mock.ExpectQuery(`UPDATE a2a_agent_cards SET`).WithArgs(args...).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now().UTC()))
}

func TestRefreshAttestationRefusesAnAgentWhoseStatusDoesNotPermitAndLeavesTheCard(t *testing.T) {
	for _, status := range statusesThatDoNotPermit(t) {
		t.Run(string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t)
			cardID := uuid.New()
			// Registered first, so it is the expectation reported when unmet.
			f.expectCardUpdate(cardID)
			id := f.agent(t, status)
			f.mock.ExpectQuery(`FROM a2a_agent_cards\s+WHERE agent_id = \$1`).WithArgs(id).
				WillReturnRows(addCardRow(sqlmock.NewRows(a2aCardColumns), cardID, id))

			card, err := f.svc.RefreshAttestation(context.Background(), id)
			requireStatusRefusal(t, err, id, status)
			assert.Nil(t, card)
			assert.True(t, f.unmet("UPDATE a2a_agent_cards"), "the card of a refused agent was written")
		})
	}
}

// The sweep skips the card of an agent whose status does not permit, does not
// count it, and goes on to refresh the next card.
func TestRefreshExpiredCardsSkipsARevokedAgentsCardAndRefreshesTheOther(t *testing.T) {
	f := newA2AStatusFixture(t)
	revokedCard, verifiedCard := uuid.New(), uuid.New()
	// The revoked agent's card update is registered first: it must stay unmet.
	f.expectCardUpdate(revokedCard)
	f.expectCardUpdate(verifiedCard)
	revoked := f.agent(t, statusAfterRevoke(t))
	verified := f.agent(t, domain.AgentStatusVerified)

	// The revoked agent's card comes first, so the sweep has to pass it to
	// reach the verified agent's.
	expired := addCardRow(addCardRow(sqlmock.NewRows(a2aCardColumns), revokedCard, revoked), verifiedCard, verified)
	f.mock.ExpectQuery(`FROM a2a_agent_cards\s+WHERE attestation_expires_at < NOW\(\)`).WillReturnRows(expired)
	f.mock.ExpectQuery(`FROM a2a_agent_cards\s+WHERE agent_id = \$1`).WithArgs(revoked).
		WillReturnRows(addCardRow(sqlmock.NewRows(a2aCardColumns), revokedCard, revoked))
	f.mock.ExpectQuery(`FROM a2a_agent_cards\s+WHERE agent_id = \$1`).WithArgs(verified).
		WillReturnRows(addCardRow(sqlmock.NewRows(a2aCardColumns), verifiedCard, verified))

	refreshed, err := f.svc.RefreshExpiredCards(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed, "one card is refreshed and reported")

	unmet := f.mock.ExpectationsWereMet()
	require.Error(t, unmet, "the revoked agent's card was written")
	assert.Contains(t, unmet.Error(), "UPDATE a2a_agent_cards")
	assert.Contains(t, unmet.Error(), revokedCard.String(), "the card left unwritten is the revoked agent's")
}

func TestRegisterAgentCardRefusesAnAgentWhoseStatusDoesNotPermit(t *testing.T) {
	for _, status := range statusesThatDoNotPermit(t) {
		t.Run(string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t)
			f.mock.ExpectQuery(`INSERT INTO a2a_agent_cards`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			id := f.agent(t, status)

			resp, err := f.svc.RegisterAgentCard(context.Background(), RegisterAgentCardRequest{
				AgentID: id, CardData: []byte(`{"name":"billing-agent"}`),
			})
			requireStatusRefusal(t, err, id, status)
			assert.Nil(t, resp)
			assert.True(t, f.unmet("a2a_agent_cards"), "a card was stored for a refused agent")
		})
	}
}

func TestAttestSkillRefusesEitherAgentWhoseStatusDoesNotPermit(t *testing.T) {
	for _, status := range statusesThatDoNotPermit(t) {
		for _, refusedSide := range []string{"attested", "attesting"} {
			t.Run(string(status)+" "+refusedSide+" agent", func(t *testing.T) {
				f := newA2AStatusFixture(t)
				// Registered first, so it is the expectation reported when unmet.
				f.mock.ExpectExec(`INSERT INTO a2a_agent_attestations`).WillReturnResult(sqlmock.NewResult(0, 1))
				attesting, attested := domain.AgentStatusVerified, domain.AgentStatusVerified
				if refusedSide == "attested" {
					attested = status
				} else {
					attesting = status
				}
				attestingID, attestedID := f.agent(t, attesting), f.agent(t, attested)
				refusedID := attestingID
				if refusedSide == "attested" {
					refusedID = attestedID
				}

				attestation, err := f.svc.AttestSkill(context.Background(), AttestSkillRequest{
					AttestingAgentID: attestingID, AttestedAgentID: attestedID, SkillID: "summarize",
				})
				requireStatusRefusal(t, err, refusedID, status)
				assert.Nil(t, attestation)
				assert.True(t, f.unmet("a2a_agent_attestations"), "an attestation row was written")
			})
		}
	}
}

func TestAttestSkillAttestsBetweenAVerifiedAndAPendingAgent(t *testing.T) {
	f := newA2AStatusFixture(t)
	f.mock.ExpectExec(`INSERT INTO a2a_agent_attestations`).WillReturnResult(sqlmock.NewResult(0, 1))
	attestingID, attestedID := f.agent(t, domain.AgentStatusVerified), f.agent(t, domain.AgentStatusPending)

	attestation, err := f.svc.AttestSkill(context.Background(), AttestSkillRequest{
		AttestingAgentID: attestingID, AttestedAgentID: attestedID,
	})
	require.NoError(t, err)
	require.NotNil(t, attestation)
	assert.NotEmpty(t, attestation.AttestationSignature)
	assert.False(t, f.unmet("a2a_agent_attestations"), "the attestation row is written")
}

func TestAutoAttestAfterTaskWritesNoAttestationWhenEitherStatusDoesNotPermit(t *testing.T) {
	for _, status := range statusesThatDoNotPermit(t) {
		for _, refusedSide := range []string{"client", "remote"} {
			t.Run(string(status)+" "+refusedSide+" agent", func(t *testing.T) {
				f := newA2AStatusFixture(t)
				f.mock.ExpectExec(`INSERT INTO a2a_agent_attestations`).WillReturnResult(sqlmock.NewResult(0, 1))
				client, remote := domain.AgentStatusVerified, domain.AgentStatusVerified
				if refusedSide == "client" {
					client = status
				} else {
					remote = status
				}
				task := &domain.A2ATask{
					ID: uuid.New(), State: domain.A2ATaskStateCompleted,
					ClientAgentID: f.agent(t, client), RemoteAgentID: f.agent(t, remote),
				}

				require.NoError(t, f.svc.AutoAttestAfterTask(context.Background(), task))
				assert.True(t, f.unmet("a2a_agent_attestations"), "an attestation row was written")
			})
		}
	}

	t.Run("remote agent with no row", func(t *testing.T) {
		f := newA2AStatusFixture(t)
		f.mock.ExpectExec(`INSERT INTO a2a_agent_attestations`).WillReturnResult(sqlmock.NewResult(0, 1))
		task := &domain.A2ATask{
			ID: uuid.New(), State: domain.A2ATaskStateCompleted,
			ClientAgentID: f.agent(t, domain.AgentStatusVerified), RemoteAgentID: f.noAgent(),
		}
		require.NoError(t, f.svc.AutoAttestAfterTask(context.Background(), task))
		assert.True(t, f.unmet("a2a_agent_attestations"), "an attestation row was written")
	})

	t.Run("two verified agents", func(t *testing.T) {
		f := newA2AStatusFixture(t)
		f.mock.ExpectExec(`INSERT INTO a2a_agent_attestations`).WillReturnResult(sqlmock.NewResult(0, 1))
		task := &domain.A2ATask{
			ID: uuid.New(), State: domain.A2ATaskStateCompleted,
			ClientAgentID: f.agent(t, domain.AgentStatusVerified), RemoteAgentID: f.agent(t, domain.AgentStatusVerified),
		}
		require.NoError(t, f.svc.AutoAttestAfterTask(context.Background(), task))
		assert.False(t, f.unmet("a2a_agent_attestations"), "the attestation row is written")
	})
}

// The security settings are not stored in these tests, so the check runs with
// the defaults: monitor mode, which lists a violation and still answers
// allowed. The request carries a signature so that the status violation is
// the only one a case can carry.
func TestCheckA2ASecurityCarriesTheRevokedAgentViolationByStatus(t *testing.T) {
	check := func(t *testing.T, f *a2aStatusFixture, requesting, target uuid.UUID) *domain.A2ASecurityCheckResult {
		t.Helper()
		result, err := f.svc.CheckA2ASecurity(context.Background(), &domain.A2ASecurityCheckRequest{
			RequestingAgentID: requesting, TargetAgentID: target, RequestSignature: "c2lnbmF0dXJl",
		})
		require.NoError(t, err)
		require.NotNil(t, result)
		return result
	}

	for _, status := range statusesThatDoNotPermit(t) {
		t.Run(string(status)+" requesting agent", func(t *testing.T) {
			f := newA2AStatusFixture(t)
			result := check(t, f, f.agent(t, status), f.agent(t, domain.AgentStatusVerified))
			assert.Equal(t, []domain.A2AViolationType{domain.A2AViolationRevokedAgent}, result.Violations)
			assert.Equal(t, a2aRequestingAgentStatusReason, result.Reason)
			assert.NotContains(t, result.Reason, string(status), "the reason names no status")
		})
		t.Run(string(status)+" target agent", func(t *testing.T) {
			f := newA2AStatusFixture(t)
			result := check(t, f, f.agent(t, domain.AgentStatusVerified), f.agent(t, status))
			assert.Equal(t, []domain.A2AViolationType{domain.A2AViolationRevokedAgent}, result.Violations)
			assert.Equal(t, a2aTargetAgentStatusReason, result.Reason)
			assert.NotContains(t, result.Reason, string(status), "the reason names no status")
		})
	}

	t.Run("requesting agent with no row", func(t *testing.T) {
		f := newA2AStatusFixture(t)
		result := check(t, f, f.noAgent(), f.agent(t, domain.AgentStatusVerified))
		assert.Equal(t, []domain.A2AViolationType{domain.A2AViolationRevokedAgent}, result.Violations)
		assert.Equal(t, a2aRequestingAgentStatusReason, result.Reason)
	})

	t.Run("requesting agent whose row cannot be read", func(t *testing.T) {
		f := newA2AStatusFixture(t)
		unreadable := uuid.New()
		f.mock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(unreadable).WillReturnError(sql.ErrConnDone)
		result := check(t, f, unreadable, f.agent(t, domain.AgentStatusVerified))
		assert.Equal(t, []domain.A2AViolationType{domain.A2AViolationRevokedAgent}, result.Violations)
	})

	t.Run("both agents", func(t *testing.T) {
		f := newA2AStatusFixture(t)
		result := check(t, f, f.agent(t, domain.AgentStatusSuspended), f.agent(t, domain.AgentStatusRevoked))
		assert.Equal(t, []domain.A2AViolationType{domain.A2AViolationRevokedAgent}, result.Violations, "one violation for the request")
		assert.Contains(t, result.Reason, a2aRequestingAgentStatusReason)
		assert.Contains(t, result.Reason, a2aTargetAgentStatusReason)
	})

	for _, status := range []domain.AgentStatus{domain.AgentStatusVerified, domain.AgentStatusPending} {
		t.Run("two "+string(status)+" agents", func(t *testing.T) {
			f := newA2AStatusFixture(t)
			result := check(t, f, f.agent(t, status), f.agent(t, status))
			assert.Empty(t, result.Violations)
			assert.True(t, result.Allowed)
			assert.Empty(t, result.Reason)
		})
	}
}

// The second revocation store is gone from the code: no Go file outside the
// tests names its table or the field that read it. The table itself stays in
// the schema, empty and unread.
func TestNoGoFileOutsideTestsNamesTheSecondRevocationStore(t *testing.T) {
	root := filepath.Join("..", "..")
	read := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "vendor" || name == "node_modules" || name == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		read++
		for _, name := range []string{"a2a_revoked_agents", "revokedRepo", "A2ARevokedAgent"} {
			assert.NotContainsf(t, string(src), name, "%s names %s", path, name)
		}
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, read, 100, "the census is not reading the backend's Go files")
}
