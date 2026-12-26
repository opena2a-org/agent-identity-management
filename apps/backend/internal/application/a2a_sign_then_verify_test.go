package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A nonce is marked used by the party that accepts a request, never by the
// party that makes it. SignA2ARequest used to record the nonce of the request
// it signed in the table VerifyA2ARequest reads, so a request the server
// signed for an agent was refused as used the first time anybody verified it.
// These tests sign through SignA2ARequest and hand the result to
// VerifyA2ARequest, over the nonce table held in memory with the repository's
// rules; a2a_sign_then_verify_integration_test.go does the same against
// PostgreSQL.

// The request the tests sign and verify.
const (
	signThenVerifyMethod = "POST"
	signThenVerifyPath   = "/api/v1/a2a/tasks"
)

var signThenVerifyBody = []byte(`{"task":"summarize"}`)

// a2aNonceUsedMessage is the error of a verification whose nonce is recorded.
const a2aNonceUsedMessage = "nonce already used (replay attack)"

// verifyRequestOfSignature is what the holder of a signature the sign route
// made sends to the verify route: the signature's own agent, timestamp and
// nonce, and the hash the signature covers, which the holder computes from
// the request it asked the signature for.
func verifyRequestOfSignature(signature *domain.A2ARequestSignature, method, path string, body []byte) VerifyA2ARequestRequest {
	bodyHash := sha256.Sum256(body)
	canonical := fmt.Sprintf("%s\n%s\n%d\n%s\n%s", method, path, signature.Timestamp, signature.Nonce, hex.EncodeToString(bodyHash[:]))
	canonicalHash := sha256.Sum256([]byte(canonical))
	return VerifyA2ARequestRequest{
		AgentID:     signature.AgentID,
		Timestamp:   signature.Timestamp,
		Nonce:       signature.Nonce,
		Signature:   signature.Signature,
		RequestHash: hex.EncodeToString(canonicalHash[:]),
	}
}

// fixedCapabilityReader answers every read with the same grants and keeps no
// count, so verifications may read it at the same time.
type fixedCapabilityReader []*domain.AgentCapability

func (f fixedCapabilityReader) GetActiveCapabilitiesByAgentID(uuid.UUID) ([]*domain.AgentCapability, error) {
	return f, nil
}

// signThenVerifyFixture is an A2AService whose agent rows are a mock database
// read in any order, whose nonce table is held in memory, and whose key vault
// holds the private key of the agents serverKeyAgent makes.
type signThenVerifyFixture struct {
	svc       *A2AService
	agentMock sqlmock.Sqlmock
	rows      *verifiedRequestRows
	vault     *crypto.KeyVault
	orgID     uuid.UUID
}

func newSignThenVerifyFixture(t *testing.T) *signThenVerifyFixture {
	t.Helper()
	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	vault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)

	agentDB, agentMock := newSQLMock(t)
	agentMock.MatchExpectationsInOrder(false)
	nonceDB, _ := newSQLMock(t)
	svc := a2aServiceForGrants(t, agentDB, nonceDB, fixedCapabilityReader{grant("api:call")})
	svc.keyVault = vault
	rows := newVerifiedRequestRows()
	svc.nonceRepo = rows
	return &signThenVerifyFixture{svc: svc, agentMock: agentMock, rows: rows, vault: vault, orgID: uuid.New()}
}

// serverKeyAgent answers reads readings of the row of a new verified agent
// whose private key the server holds, and returns its ID.
func (f *signThenVerifyFixture) serverKeyAgent(t *testing.T, reads int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	pair, err := crypto.GenerateEd25519KeyPair()
	require.NoError(t, err)
	encoded := crypto.EncodeKeyPair(pair)
	encrypted, err := f.vault.EncryptPrivateKey(id, encoded.PrivateKeyBase64)
	require.NoError(t, err)

	now := time.Now().UTC()
	for i := 0; i < reads; i++ {
		f.agentMock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(id).WillReturnRows(
			sqlmock.NewRows(agentByIDColumns).AddRow(
				id.String(), f.orgID.String(), "billing-agent", "Billing Agent", nil, "ai_agent", string(domain.AgentStatusVerified), nil,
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

// sign asks SignA2ARequest for the agent's signature over the tests' request
// and returns the request a holder of that signature sends to be verified.
func (f *signThenVerifyFixture) sign(t *testing.T, agentID uuid.UUID) VerifyA2ARequestRequest {
	t.Helper()
	signature, err := f.svc.SignA2ARequest(context.Background(), agentID, signThenVerifyMethod, signThenVerifyPath, signThenVerifyBody)
	require.NoError(t, err)
	require.NotNil(t, signature)
	return verifyRequestOfSignature(signature, signThenVerifyMethod, signThenVerifyPath, signThenVerifyBody)
}

func (f *signThenVerifyFixture) verify(t *testing.T, req VerifyA2ARequestRequest) *domain.A2ASignatureVerificationResult {
	t.Helper()
	result, err := f.svc.VerifyA2ARequest(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, result)
	return result
}

// Test 1. A request the server signed for an agent verifies: the first
// verification of it succeeds.
func TestAServerSignedA2ARequestVerifiesTheFirstTime(t *testing.T) {
	f := newSignThenVerifyFixture(t)
	id := f.serverKeyAgent(t, 2)

	req := f.sign(t, id)
	assert.Empty(t, f.rows.nonces, "signing recorded the nonce as used before anybody verified the request")
	assert.Empty(t, f.rows.marks, "signing marked the request as verified")

	result := f.verify(t, req)
	require.True(t, result.Valid, "the first verification of a server-signed request was refused: %q", result.Error)
	assert.Empty(t, result.Error)
	assert.Equal(t, id, result.AgentID)
	assert.True(t, f.rows.nonces[req.Nonce], "the verification that accepted the request did not record its nonce")
}

// Test 2. The same server-signed request verified a second time is refused
// as used.
func TestAServerSignedA2ARequestIsRefusedAsUsedTheSecondTime(t *testing.T) {
	f := newSignThenVerifyFixture(t)
	id := f.serverKeyAgent(t, 3)

	req := f.sign(t, id)
	first := f.verify(t, req)
	require.True(t, first.Valid, "the first verification of a server-signed request was refused: %q", first.Error)

	second := f.verify(t, req)
	require.False(t, second.Valid, "a server-signed request verified a second time")
	assert.Equal(t, a2aNonceUsedMessage, second.Error)
}

// verifyAtTheSameTime verifies req in verifications goroutines released
// together and returns how many found it valid and the errors of the rest.
func verifyAtTheSameTime(t *testing.T, svc *A2AService, req VerifyA2ARequestRequest, verifications int) (int, []string) {
	t.Helper()
	results := make([]*domain.A2ASignatureVerificationResult, verifications)
	errs := make([]error, verifications)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < verifications; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = svc.VerifyA2ARequest(context.Background(), req)
		}(i)
	}
	close(start)
	wg.Wait()

	valid := 0
	var refusals []string
	for i := range results {
		require.NoError(t, errs[i], "a verification that lost the race is a verdict on the request, not a fault")
		require.NotNil(t, results[i])
		if results[i].Valid {
			valid++
			continue
		}
		refusals = append(refusals, results[i].Error)
	}
	return valid, refusals
}

// Test 3. Two verifications of the same server-signed request at the same
// time: exactly one succeeds, and every other is refused as used.
func TestAServerSignedA2ARequestVerifiedAtTheSameTimeVerifiesOnce(t *testing.T) {
	for _, verifications := range []int{2, 12} {
		t.Run(fmt.Sprintf("%d verifications", verifications), func(t *testing.T) {
			f := newSignThenVerifyFixture(t)
			id := f.serverKeyAgent(t, 1+verifications)
			req := f.sign(t, id)

			valid, refusals := verifyAtTheSameTime(t, f.svc, req, verifications)
			assert.Equal(t, 1, valid, "exactly one of the verifications of one signed request succeeds")
			require.Len(t, refusals, verifications-1)
			for _, refusal := range refusals {
				assert.Contains(t, []string{a2aNonceUsedMessage, A2ARequestAlreadyVerifiedMessage}, refusal)
			}
		})
	}
}

// Test 4. A request an agent signed with the key it kept behaves as before:
// it verifies the first time and is refused as used the second.
func TestAnAgentSignedA2ARequestVerifiesOnceAsBefore(t *testing.T) {
	f := newSignThenVerifyFixture(t)
	id := uuid.New()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		expectAgentRow(f.agentMock, id, f.orgID, base64.StdEncoding.EncodeToString(pub))
	}

	req := signedA2ARequest(t, id, priv)
	first := f.verify(t, req)
	require.True(t, first.Valid, "the first verification of an agent-signed request was refused: %q", first.Error)
	assert.True(t, f.rows.nonces[req.Nonce], "the verification that accepted the request did not record its nonce")

	second := f.verify(t, req)
	require.False(t, second.Valid, "an agent-signed request verified a second time")
	assert.Equal(t, a2aNonceUsedMessage, second.Error)
}
