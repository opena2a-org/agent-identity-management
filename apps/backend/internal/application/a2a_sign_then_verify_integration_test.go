//go:build integration

package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"os"
	"testing"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// A request SignA2ARequest signed for an agent whose key the server holds
// verifies once through VerifyA2ARequest, against PostgreSQL: the first
// verification succeeds, a second is refused as used, and of verifications
// sent at the same moment exactly one succeeds. Signing writes no row of
// a2a_request_nonces; the verification that accepts the request writes its
// nonce and its mark in one statement. A request an agent signed with the key
// it kept behaves the same.
//
// Build-tag gated: requires Postgres reachable via TEST_DATABASE_URL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestA2ASignThenVerify ./internal/application/...
func TestA2ASignThenVerify_Postgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping the sign then verify test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Ping())
	ctx := context.Background()

	orgID, userID := seedOrgAndUser(t, db, ctx, "a2a-sign-verify")

	master := make([]byte, 32)
	_, err = rand.Read(master)
	require.NoError(t, err)
	vault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)

	svc := &A2AService{
		cardRepo:       repository.NewA2AAgentCardRepository(db),
		nonceRepo:      repository.NewA2ARequestNonceRepository(db),
		agentRepo:      repository.NewAgentRepository(db),
		capabilityRepo: fixedCapabilityReader{grant("api:call")},
		keyVault:       vault,
	}

	// insertAgent stores a verified agent with publicKey and, for an agent
	// whose key the server holds, the encrypted private key.
	insertAgent := func(t *testing.T, id uuid.UUID, publicKey string, encryptedPrivateKey *string) {
		t.Helper()
		t.Cleanup(func() {
			_, _ = db.ExecContext(ctx, `DELETE FROM a2a_request_nonces WHERE agent_id = $1`, id)
			_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, id)
		})
		_, err := db.ExecContext(ctx,
			`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, trust_score, created_by, created_at, updated_at, public_key, encrypted_private_key, key_algorithm)
			 VALUES ($1, $2, $3, $4, 'ai_agent', 'verified', 0.5, $5, NOW(), NOW(), $6, $7, 'Ed25519')`,
			id, orgID, "a2a-sign-verify-agent-"+id.String()[:8], "A2A Sign Verify Agent", userID, publicKey, encryptedPrivateKey)
		require.NoError(t, err)
	}
	// serverKeyAgent stores an agent whose private key the server holds.
	serverKeyAgent := func(t *testing.T) uuid.UUID {
		t.Helper()
		id := uuid.New()
		pair, err := crypto.GenerateEd25519KeyPair()
		require.NoError(t, err)
		encoded := crypto.EncodeKeyPair(pair)
		encrypted, err := vault.EncryptPrivateKey(id, encoded.PrivateKeyBase64)
		require.NoError(t, err)
		insertAgent(t, id, encoded.PublicKeyBase64, &encrypted)
		return id
	}
	sign := func(t *testing.T, id uuid.UUID) VerifyA2ARequestRequest {
		t.Helper()
		signature, err := svc.SignA2ARequest(ctx, id, signThenVerifyMethod, signThenVerifyPath, signThenVerifyBody)
		require.NoError(t, err)
		require.NotNil(t, signature)
		return verifyRequestOfSignature(signature, signThenVerifyMethod, signThenVerifyPath, signThenVerifyBody)
	}
	// rowsOf counts the agent's rows of a2a_request_nonces: the nonces and
	// the marks together.
	rowsOf := func(t *testing.T, id uuid.UUID) int {
		t.Helper()
		var rows int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM a2a_request_nonces WHERE agent_id = $1`, id).Scan(&rows))
		return rows
	}
	nonceRecorded := func(t *testing.T, nonce string) bool {
		t.Helper()
		var recorded bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM a2a_request_nonces WHERE nonce = $1)`, nonce).Scan(&recorded))
		return recorded
	}

	t.Run("a server-signed request verifies the first time and is refused as used the second", func(t *testing.T) {
		id := serverKeyAgent(t)
		req := sign(t, id)
		assert.Zero(t, rowsOf(t, id), "signing wrote a row of a2a_request_nonces")
		assert.False(t, nonceRecorded(t, req.Nonce), "signing recorded the nonce as used before anybody verified the request")

		first, err := svc.VerifyA2ARequest(ctx, req)
		require.NoError(t, err)
		require.True(t, first.Valid, "the first verification of a server-signed request was refused: %q", first.Error)
		assert.Equal(t, id, first.AgentID)
		assert.True(t, nonceRecorded(t, req.Nonce), "the verification that accepted the request did not record its nonce")
		assert.Equal(t, 2, rowsOf(t, id), "an accepted request leaves its nonce and its mark")

		second, err := svc.VerifyA2ARequest(ctx, req)
		require.NoError(t, err)
		require.False(t, second.Valid, "a server-signed request verified a second time")
		assert.Equal(t, a2aNonceUsedMessage, second.Error)
		assert.Equal(t, 2, rowsOf(t, id), "a refused verification wrote a row")
	})

	t.Run("a server-signed request verified at the same time verifies once", func(t *testing.T) {
		const verifications = 12
		id := serverKeyAgent(t)
		req := sign(t, id)

		valid, refusals := verifyAtTheSameTime(t, svc, req, verifications)
		assert.Equal(t, 1, valid, "exactly one of the verifications of one signed request succeeds")
		require.Len(t, refusals, verifications-1)
		for _, refusal := range refusals {
			assert.Contains(t, []string{a2aNonceUsedMessage, A2ARequestAlreadyVerifiedMessage}, refusal)
		}
		assert.Equal(t, 2, rowsOf(t, id), "one accepted request leaves one nonce and one mark")
	})

	t.Run("an agent-signed request verifies the first time and is refused as used the second", func(t *testing.T) {
		id := uuid.New()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		insertAgent(t, id, base64.StdEncoding.EncodeToString(pub), nil)

		_, err = svc.SignA2ARequest(ctx, id, signThenVerifyMethod, signThenVerifyPath, signThenVerifyBody)
		require.ErrorIs(t, err, ErrAgentNoServerSigningKey, "the server signs for no agent whose key it does not hold")

		req := signedA2ARequest(t, id, priv)
		first, err := svc.VerifyA2ARequest(ctx, req)
		require.NoError(t, err)
		require.True(t, first.Valid, "the first verification of an agent-signed request was refused: %q", first.Error)
		assert.True(t, nonceRecorded(t, req.Nonce), "the verification that accepted the request did not record its nonce")

		second, err := svc.VerifyA2ARequest(ctx, req)
		require.NoError(t, err)
		require.False(t, second.Valid, "an agent-signed request verified a second time")
		assert.Equal(t, a2aNonceUsedMessage, second.Error)
		assert.Equal(t, 2, rowsOf(t, id), "one accepted request leaves one nonce and one mark")
	})
}
