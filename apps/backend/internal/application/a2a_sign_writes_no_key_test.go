package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SignA2ARequest signs with the private key the server holds for the agent
// and never writes the agent. It used to generate a pair for an agent that
// held no server key and store it over the agent's registered public key, so
// asking for a signature replaced the key an agent had registered for itself.

// expectAgentKeyWrites registers every statement that could write the agents
// table, so that a write would match one. They must all stay unmatched.
func expectAgentKeyWrites(mock sqlmock.Sqlmock) {
	mock.MatchExpectationsInOrder(false)
	mock.ExpectExec(`(?is)UPDATE\s+agents`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectBegin()
}

func TestSignA2ARequestRefusesAnAgentWithNoServerHeldKeyAndLeavesItsPublicKey(t *testing.T) {
	id, orgID := uuid.New(), uuid.New()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	registered := base64.StdEncoding.EncodeToString(pub)

	master := make([]byte, 32)
	_, err = rand.Read(master)
	require.NoError(t, err)
	vault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)

	agentDB, agentMock := newSQLMock(t)
	nonceDB, nonceMock := newSQLMock(t)
	svc := a2aServiceForGrants(t, agentDB, nonceDB, &fakeCapabilityReader{})
	svc.keyVault = vault

	// The agent registered its own public key: the row holds it and no
	// encrypted private key.
	expectAgentKeyWrites(agentMock)
	expectAgentRow(agentMock, id, orgID, registered)
	nonceMock.ExpectExec(`INSERT INTO a2a_request_nonces`).WillReturnResult(sqlmock.NewResult(0, 1))

	signature, err := svc.SignA2ARequest(context.Background(), id, "POST", "/api/v1/a2a/tasks", []byte(`{}`))
	require.ErrorIs(t, err, ErrAgentNoServerSigningKey)
	assert.Nil(t, signature, "no signature is made for an agent with no server-held key")
	assert.Contains(t, err.Error(), "no server-held signing key")

	// The read ran and nothing else did: the UPDATE and the transaction a
	// stored key would have needed are both still waiting.
	unmet := agentMock.ExpectationsWereMet()
	require.Error(t, unmet, "a statement that writes the agents table ran")
	assert.NotContains(t, unmet.Error(), "FROM agents", "the agent was read")
	assert.Error(t, nonceMock.ExpectationsWereMet(), "a nonce was recorded for a refused request")

	// The row still carries the key the agent registered.
	expectAgentRow(agentMock, id, orgID, registered)
	after, err := svc.agentRepo.GetByID(id)
	require.NoError(t, err)
	require.NotNil(t, after.PublicKey)
	assert.Equal(t, registered, *after.PublicKey)
	assert.Nil(t, after.EncryptedPrivateKey)
}

// An agent whose private key the server holds is signed for with that key,
// and the signing still writes nothing to the agents table.
func TestSignA2ARequestSignsWithTheServerHeldKeyAndWritesNoKey(t *testing.T) {
	id, orgID := uuid.New(), uuid.New()
	pair, err := crypto.GenerateEd25519KeyPair()
	require.NoError(t, err)
	encoded := crypto.EncodeKeyPair(pair)

	master := make([]byte, 32)
	_, err = rand.Read(master)
	require.NoError(t, err)
	vault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)
	encrypted, err := vault.EncryptPrivateKey(id, encoded.PrivateKeyBase64)
	require.NoError(t, err)

	agentDB, agentMock := newSQLMock(t)
	nonceDB, nonceMock := newSQLMock(t)
	svc := a2aServiceForGrants(t, agentDB, nonceDB, &fakeCapabilityReader{})
	svc.keyVault = vault

	now := time.Now().UTC()
	row := sqlmock.NewRows(agentByIDColumns).AddRow(
		id.String(), orgID.String(), "billing-agent", "Billing Agent", nil, "ai_agent", string(domain.AgentStatusVerified), nil,
		encoded.PublicKeyBase64, encrypted, "Ed25519", nil, nil, nil,
		0.8, nil, nil, []byte(registrationCapabilities), nil, now, now, uuid.New().String(), nil,
		nil, nil, nil, nil, nil,
		nil, nil, false, nil, nil, nil,
		"", "", nil, nil,
		nil, "", "",
		int64(0), false, nil,
		nil, nil, nil,
	)
	expectAgentKeyWrites(agentMock)
	agentMock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(id).WillReturnRows(row)
	nonceMock.ExpectExec(`INSERT INTO a2a_request_nonces`).WillReturnResult(sqlmock.NewResult(0, 1))

	body := []byte(`{"task":"summarize"}`)
	signature, err := svc.SignA2ARequest(context.Background(), id, "POST", "/api/v1/a2a/tasks", body)
	require.NoError(t, err)
	require.NotNil(t, signature)
	assert.Equal(t, id, signature.AgentID)

	// The signature verifies under the public key the agent already had.
	bodyHash := sha256.Sum256(body)
	canonical := fmt.Sprintf("%s\n%s\n%d\n%s\n%s", "POST", "/api/v1/a2a/tasks", signature.Timestamp, signature.Nonce, hex.EncodeToString(bodyHash[:]))
	canonicalHash := sha256.Sum256([]byte(canonical))
	raw, err := base64.StdEncoding.DecodeString(signature.Signature)
	require.NoError(t, err)
	publicKey, err := base64.StdEncoding.DecodeString(encoded.PublicKeyBase64)
	require.NoError(t, err)
	assert.True(t, ed25519.Verify(ed25519.PublicKey(publicKey), canonicalHash[:], raw), "the signature is by the agent's stored key")

	require.Error(t, agentMock.ExpectationsWereMet(), "a statement that writes the agents table ran")
	assert.Error(t, nonceMock.ExpectationsWereMet(), "signing recorded the nonce of the signature it made: verification records it")
}

// The refusal is a value a caller can test for, with no agent ID or key in it.
func TestErrAgentNoServerSigningKeyIsATypedSentinel(t *testing.T) {
	wrapped := fmt.Errorf("sign: %w", ErrAgentNoServerSigningKey)
	assert.True(t, errors.Is(wrapped, ErrAgentNoServerSigningKey))
	assert.Equal(t, "the agent has no server-held signing key", ErrAgentNoServerSigningKey.Error())
}
