package handlers

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record"
)

func newJWKSTestRing(t *testing.T) *crypto.SigningKeyRing {
	t.Helper()
	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	kv, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)
	ring, err := crypto.LoadSigningKeyRing(kv, func(string) string { return "" })
	require.NoError(t, err)
	return ring
}

// The handler is built from the key ring alone — no repository, no database — so
// serving the key set can neither read nor write storage.
func TestJWKSServesPublishedKeysWithoutAuthentication(t *testing.T) {
	ring := newJWKSTestRing(t)
	app := fiber.New()
	app.Get("/.well-known/jwks.json", NewJWKSHandler(ring).GetJWKS)

	resp, err := app.Test(httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.Equal(t, "public, max-age=300", resp.Header.Get("Cache-Control"))
	assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var set struct {
		Keys []map[string]any `json:"keys"`
	}
	require.NoError(t, json.Unmarshal(body, &set))
	require.Len(t, set.Keys, 3, "one active key each for card-attestation, atc-issuer and record")

	recordKeys, err := crypto.NewRecordKeyProvider(ring)
	require.NoError(t, err)
	recordKey, err := recordKeys.PublicKey(context.Background())
	require.NoError(t, err)
	want := map[string]string{
		ring.Key(crypto.PurposeCardAttestation).KeyID: "card-attestation",
		ring.Key(crypto.PurposeATCIssuer).KeyID:       "atc-issuer",
		recordKey.KeyID():                             "record",
	}
	require.Len(t, want, 3, "each purpose has a key id of its own")
	for _, k := range set.Keys {
		_, hasD := k["d"]
		assert.False(t, hasD, "a published key carries its private member")
		kid, _ := k["kid"].(string)
		assert.Equal(t, want[kid], k["purpose"], "kid %s is not a published key or has the wrong purpose", kid)
		assert.Equal(t, "OKP", k["kty"])
		assert.Equal(t, "Ed25519", k["crv"])
		assert.Equal(t, "active", k["status"])
	}
}

// TestJWKSRouteIsMountedOnTheRootApp is a source-wiring guard: the route must be
// registered on the root app beside /.well-known/agent.json, outside every
// authenticated group, or verifiers cannot fetch the keys.
func TestJWKSRouteIsMountedOnTheRootApp(t *testing.T) {
	mainGo := readBackendFile(t, "cmd/server/main.go")

	var found int
	for _, l := range strings.Split(mainGo, "\n") {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "//") || !strings.Contains(trimmed, `"/.well-known/jwks.json"`) {
			continue
		}
		found++
		assert.Equal(t, `app.Get("/.well-known/jwks.json", h.JWKS.GetJWKS)`, trimmed)
	}
	assert.Equal(t, 1, found, "expected exactly one registration of /.well-known/jwks.json in main.go")
	assert.Contains(t, mainGo, "JWKS: handlers.NewJWKSHandler(services.SigningKeys)")
}

// randomJWKSMasterKey returns a base64 master key generated for this run.
func randomJWKSMasterKey(t *testing.T) string {
	t.Helper()
	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(master)
}

// servedRecordKeys is what a verifier holds after one read of the key set: the
// record keys of the body GET /.well-known/jwks.json served, by key id. It
// verifies a record signature under the key its key id names.
type servedRecordKeys struct {
	keys   map[string]record.PublicKey
	status map[string]string
}

func (s servedRecordKeys) VerifySignature(keyID string, message, signature []byte) error {
	key, ok := s.keys[keyID]
	if !ok {
		return record.ErrUnknownKey
	}
	return key.VerifySignature(keyID, message, signature)
}

// readServedRecordKeys builds the handler over the ring of vault, serves the
// key set over HTTP and reads the record keys out of the response body.
func readServedRecordKeys(t *testing.T, vault *crypto.KeyVault) (*crypto.SigningKeyRing, servedRecordKeys) {
	t.Helper()
	ring, err := crypto.LoadSigningKeyRing(vault, func(string) string { return "" })
	require.NoError(t, err)
	app := fiber.New()
	app.Get("/.well-known/jwks.json", NewJWKSHandler(ring).GetJWKS)
	resp, err := app.Test(httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var set struct {
		Keys []map[string]any `json:"keys"`
	}
	require.NoError(t, json.Unmarshal(body, &set))
	served := servedRecordKeys{keys: map[string]record.PublicKey{}, status: map[string]string{}}
	for _, k := range set.Keys {
		_, hasD := k["d"]
		require.False(t, hasD, "a published key carries its private member")
		if k["purpose"] != "record" {
			continue
		}
		require.Equal(t, "OKP", k["kty"])
		require.Equal(t, "Ed25519", k["crv"])
		require.Equal(t, "EdDSA", k["alg"])
		x, _ := k["x"].(string)
		public, err := base64.RawURLEncoding.DecodeString(x)
		require.NoError(t, err)
		key := record.PublicKey{Alg: record.AlgEd25519, Key: public}
		kid, _ := k["kid"].(string)
		require.Equal(t, key.KeyID(), kid, "the kid is the record key id of the published key")
		_, twice := served.keys[kid]
		require.False(t, twice, "the key set lists record key %s twice", kid)
		served.keys[kid] = key
		served.status[kid], _ = k["status"].(string)
	}
	return ring, served
}

// signRecordWith signs the first record of a new chain through the record key
// provider of ring and returns its envelope.
func signRecordWith(t *testing.T, ring *crypto.SigningKeyRing) record.Envelope {
	t.Helper()
	ctx := context.Background()
	provider, err := crypto.NewRecordKeyProvider(ring)
	require.NoError(t, err)
	key, err := provider.PublicKey(ctx)
	require.NoError(t, err)
	body, err := record.NewGenesis(record.Genesis{
		ChainID:  "3f2504e0-4f89-41d3-9a0c-0305e82c3301",
		FirstKey: key,
		Draft:    record.Draft{EventID: "3f2504e0-4f89-41d3-9a0c-0305e82c3302", Timestamp: time.Unix(1700000000, 0).UTC()},
	})
	require.NoError(t, err)
	rec, err := record.Sign(ctx, body, provider)
	require.NoError(t, err)
	require.Len(t, rec.Envelope.Signatures, 1)
	return rec.Envelope
}

// A payload the record key provider signs verifies under the public key a
// reader takes from the served key set, found by the signature's key id. After
// the master key is rotated, a payload signed before still verifies under its
// old key id, which the key set lists as retired while the earlier master key
// is in the ring.
func TestRecordSignatureVerifiesWithTheServedKeySetAcrossARotation(t *testing.T) {
	one, two := randomJWKSMasterKey(t), randomJWKSMasterKey(t)

	vault, err := crypto.NewKeyVault(one)
	require.NoError(t, err)
	ring, served := readServedRecordKeys(t, vault)
	require.Len(t, served.keys, 1, "one record key before any rotation")

	before := signRecordWith(t, ring)
	oldKeyID := before.Signatures[0].KeyID
	assert.Equal(t, "active", served.status[oldKeyID])
	_, err = record.Open(before, record.ClassRecordV1, served)
	require.NoError(t, err, "the signature verifies under the served record key")

	tampered := before
	tampered.Payload = base64.StdEncoding.EncodeToString([]byte(`{"changed":true}`))
	_, err = record.Open(tampered, record.ClassRecordV1, served)
	require.Error(t, err, "a changed payload does not verify")
	_, err = record.Open(before, record.ClassCheckpointV1, served)
	require.Error(t, err, "a record does not verify as a checkpoint")

	// Rotation: the new master key is current under id 2 and the earlier one
	// stays in the ring under id 1.
	rotatedVault, err := crypto.NewKeyVaultRing(2, map[byte]string{1: one, 2: two})
	require.NoError(t, err)
	rotatedRing, rotated := readServedRecordKeys(t, rotatedVault)
	require.Len(t, rotated.keys, 2, "the new record key and the earlier one")
	assert.Equal(t, "retired", rotated.status[oldKeyID])

	_, err = record.Open(before, record.ClassRecordV1, rotated)
	require.NoError(t, err, "a payload signed before the rotation verifies under its old key id")

	after := signRecordWith(t, rotatedRing)
	newKeyID := after.Signatures[0].KeyID
	require.NotEqual(t, oldKeyID, newKeyID, "the rotation gives the record key a new key id")
	assert.Equal(t, "active", rotated.status[newKeyID])
	_, err = record.Open(after, record.ClassRecordV1, rotated)
	require.NoError(t, err)
	_, err = record.Open(after, record.ClassRecordV1, served)
	reason, _ := record.ReasonOf(err)
	assert.Equal(t, record.ReasonUnknownKey, reason, "the key set read before the rotation holds no key by the new id")

	// Once the earlier master key leaves the ring, so does its record key.
	currentOnly, err := crypto.NewKeyVault(two)
	require.NoError(t, err)
	_, remaining := readServedRecordKeys(t, currentOnly)
	require.Len(t, remaining.keys, 1)
	_, err = record.Open(before, record.ClassRecordV1, remaining)
	reason, _ = record.ReasonOf(err)
	assert.Equal(t, record.ReasonUnknownKey, reason)
	_, err = record.Open(after, record.ClassRecordV1, remaining)
	require.NoError(t, err)
}
