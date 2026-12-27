package crypto

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record"
)

// randomMasterKey returns a base64 master key generated for this run.
func randomMasterKey(t *testing.T) string {
	t.Helper()
	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(master)
}

func recordProviderFor(t *testing.T, kv *KeyVault) (*SigningKeyRing, *RecordKeyProvider) {
	t.Helper()
	ring, err := LoadSigningKeyRing(kv, envFrom(nil))
	require.NoError(t, err)
	provider, err := NewRecordKeyProvider(ring)
	require.NoError(t, err)
	return ring, provider
}

// signedGenesis signs the first record of a new chain with provider.
func signedGenesis(t *testing.T, provider *RecordKeyProvider) record.Record {
	t.Helper()
	ctx := context.Background()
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
	return rec
}

// recordJWKs returns the record keys of a key set by status.
func recordJWKs(set JWKSet) (active []JWK, retired []JWK) {
	for _, k := range set.Keys {
		if k.Purpose != string(PurposeRecord) {
			continue
		}
		if k.Status == "active" {
			active = append(active, k)
		} else {
			retired = append(retired, k)
		}
	}
	return active, retired
}

func TestRecordKeyProviderSignsRecordsAndCheckpointsUnderThePublishedKey(t *testing.T) {
	kv, err := NewKeyVault(randomMasterKey(t))
	require.NoError(t, err)
	ring, provider := recordProviderFor(t, kv)
	ctx := context.Background()

	active, retired := recordJWKs(ring.JWKS())
	require.Len(t, active, 1, "the key set publishes one active record key")
	require.Empty(t, retired, "a vault with one master key has no earlier record key")
	assert.Equal(t, "derived", active[0].Source)
	assert.Equal(t, "EdDSA", active[0].Alg)

	key, err := provider.PublicKey(ctx)
	require.NoError(t, err)
	assert.Equal(t, record.AlgEd25519, key.Alg)
	assert.Equal(t, active[0].Kid, key.KeyID(), "the record package and the key set name the key alike")
	published, err := base64.RawURLEncoding.DecodeString(active[0].X)
	require.NoError(t, err)
	assert.Equal(t, published, key.Key)

	rec := signedGenesis(t, provider)
	require.Len(t, rec.Envelope.Signatures, 1)
	assert.Equal(t, active[0].Kid, rec.Envelope.Signatures[0].KeyID)
	_, err = record.Open(rec.Envelope, record.ClassRecordV1, record.PublicKey{Alg: record.AlgEd25519, Key: published})
	require.NoError(t, err)
	result, err := record.Verify([]record.Record{rec}, record.PublicKey{Alg: record.AlgEd25519, Key: published})
	require.NoError(t, err)
	require.True(t, result.OK(), "a chain the provider signed verifies under the published key: %v", result.Failure)
	require.NotNil(t, result.Head)

	checkpoint, err := record.NewCheckpoint(*result.Head, time.Unix(1700000100, 0).UTC())
	require.NoError(t, err)
	env, err := record.SignCheckpoint(ctx, checkpoint, provider)
	require.NoError(t, err)
	_, err = record.OpenCheckpoint(env, record.PublicKey{Alg: record.AlgEd25519, Key: published})
	require.NoError(t, err)
	_, err = record.Open(env, record.ClassRecordV1, record.PublicKey{Alg: record.AlgEd25519, Key: published})
	require.Error(t, err, "a checkpoint does not open as a record")
}

func TestRecordKeyProviderRefusesWhatTheRecordPackageRefuses(t *testing.T) {
	kv, err := NewKeyVault(randomMasterKey(t))
	require.NoError(t, err)
	_, provider := recordProviderFor(t, kv)

	_, _, err = provider.SignPayload(context.Background(), record.ClassRecordV1, record.Payload{})
	reason, ok := record.ReasonOf(err)
	require.True(t, ok, "an empty payload is refused: %v", err)
	assert.Equal(t, record.ReasonEmptyPayload, reason)

	_, _, err = provider.SignPayload(context.Background(), record.PayloadClass(99), record.Payload{})
	reason, ok = record.ReasonOf(err)
	require.True(t, ok, "a class outside the closed set is refused: %v", err)
	assert.Equal(t, record.ReasonUnknownClass, reason)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = provider.SignPayload(ctx, record.ClassRecordV1, record.Payload{})
	require.ErrorIs(t, err, context.Canceled)

	_, err = NewRecordKeyProvider(nil)
	require.Error(t, err)
	_, err = NewRecordKeyProvider(&SigningKeyRing{})
	require.Error(t, err)
}

// The record key has no variable and no accessor: the ring reads no name of
// its own for it, and Key, Keys and DeriveSigningKey do not return it.
func TestRecordKeyIsDerivedOnlyAndReachedThroughTheProviderAlone(t *testing.T) {
	master := randomMasterKey(t)
	kv, err := NewKeyVault(master)
	require.NoError(t, err)

	var asked []string
	ring, err := LoadSigningKeyRing(kv, func(name string) string {
		asked = append(asked, name)
		return ""
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"AIM_SIGNING_KEY_CARD_ATTESTATION", "AIM_SIGNING_KEY_CARD_ATTESTATION_RETIRED",
		"AIM_SIGNING_KEY_ATC_ISSUER", "AIM_SIGNING_KEY_ATC_ISSUER_RETIRED",
	}, asked, "loading the ring reads no variable for the record key")

	assert.Nil(t, ring.Key(PurposeRecord))
	for _, key := range ring.Keys() {
		assert.NotEqual(t, PurposeRecord, key.Purpose)
	}
	_, err = DeriveSigningKey(kv.masterKey, PurposeRecord)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no signing key is derived for purpose")

	provider, err := NewRecordKeyProvider(ring)
	require.NoError(t, err)
	key, err := provider.PublicKey(context.Background())
	require.NoError(t, err)
	for _, other := range ring.Keys() {
		assert.NotEqual(t, other.KeyID, key.KeyID(), "the record key is not the %s key", other.Purpose)
	}

	// The same master key gives the same record key at the next start.
	again, err := NewKeyVault(master)
	require.NoError(t, err)
	_, providerAgain := recordProviderFor(t, again)
	keyAgain, err := providerAgain.PublicKey(context.Background())
	require.NoError(t, err)
	assert.Equal(t, key.KeyID(), keyAgain.KeyID())
}

// Rotating the master key rotates the record key. The earlier public key
// stays in the ring while the earlier master key does, and leaves with it.
func TestRecordKeyRotatesWithTheMasterKeyRing(t *testing.T) {
	one, two := randomMasterKey(t), randomMasterKey(t)

	before, err := NewKeyVault(one)
	require.NoError(t, err)
	_, providerBefore := recordProviderFor(t, before)
	signedBefore := signedGenesis(t, providerBefore)
	oldKeyID := signedBefore.Envelope.Signatures[0].KeyID

	rotated, err := NewKeyVaultRing(2, map[byte]string{1: one, 2: two})
	require.NoError(t, err)
	ring, provider := recordProviderFor(t, rotated)
	newKey, err := provider.PublicKey(context.Background())
	require.NoError(t, err)
	require.NotEqual(t, oldKeyID, newKey.KeyID(), "the record key moves with the current master key")

	active, retired := recordJWKs(ring.JWKS())
	require.Len(t, active, 1)
	assert.Equal(t, newKey.KeyID(), active[0].Kid)
	require.Len(t, retired, 1)
	assert.Equal(t, oldKeyID, retired[0].Kid)
	assert.Equal(t, "retired", retired[0].Status)
	assert.Empty(t, retired[0].Source)
	require.Len(t, ring.RetiredPublicKeys(PurposeRecord), 1)
	old := record.PublicKey{Alg: record.AlgEd25519, Key: ring.RetiredPublicKeys(PurposeRecord)[0]}
	_, err = record.Open(signedBefore.Envelope, record.ClassRecordV1, old)
	require.NoError(t, err, "a record signed before the rotation opens under the retired key")

	// A master key added ahead of the rotation is in the ring without being
	// current: the server does not sign with its record key and lists it.
	ahead, err := NewKeyVaultRing(1, map[byte]string{1: one, 2: two})
	require.NoError(t, err)
	ringAhead, providerAhead := recordProviderFor(t, ahead)
	keyAhead, err := providerAhead.PublicKey(context.Background())
	require.NoError(t, err)
	assert.Equal(t, oldKeyID, keyAhead.KeyID())
	_, listed := recordJWKs(ringAhead.JWKS())
	require.Len(t, listed, 1)
	assert.Equal(t, newKey.KeyID(), listed[0].Kid)

	after, err := NewKeyVault(two)
	require.NoError(t, err)
	ringAfter, _ := recordProviderFor(t, after)
	active, retired = recordJWKs(ringAfter.JWKS())
	require.Len(t, active, 1)
	assert.Equal(t, newKey.KeyID(), active[0].Kid)
	assert.Empty(t, retired, "the earlier record key leaves the key set with the earlier master key")
}

// No key serves two purposes: a provisioned seed or a retired entry that is a
// record key stops the ring from loading, and the error names the variable.
func TestSigningKeyRingRefusesARecordKeyUnderAnotherPurpose(t *testing.T) {
	one, two := randomMasterKey(t), randomMasterKey(t)
	kv, err := NewKeyVaultRing(2, map[byte]string{1: one, 2: two})
	require.NoError(t, err)
	current, err := deriveSigningKey(kv.masterKey, PurposeRecord)
	require.NoError(t, err)
	earlier, err := deriveSigningKey(kv.ring[1], PurposeRecord)
	require.NoError(t, err)

	_, err = LoadSigningKeyRing(kv, envFrom(map[string]string{
		"AIM_SIGNING_KEY_ATC_ISSUER": base64.StdEncoding.EncodeToString(current.Seed()),
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AIM_SIGNING_KEY_ATC_ISSUER holds a record key")
	assert.NotContains(t, err.Error(), base64.StdEncoding.EncodeToString(current.Seed()))

	_, err = LoadSigningKeyRing(kv, envFrom(map[string]string{
		"AIM_SIGNING_KEY_CARD_ATTESTATION_RETIRED": base64.StdEncoding.EncodeToString(earlier.Public().(ed25519.PublicKey)),
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AIM_SIGNING_KEY_CARD_ATTESTATION_RETIRED holds a record key")
}

// Printing the provider or the ring under any verb shows no byte of the
// record key's private half.
func TestRecordKeyProviderPrintsNoPrivateKey(t *testing.T) {
	kv, err := NewKeyVault(randomMasterKey(t))
	require.NoError(t, err)
	ring, provider := recordProviderFor(t, kv)
	private := ring.record.PrivateKey()

	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
		for _, value := range []any{provider, *provider, ring, *ring, ring.record, *ring.record} {
			printed := fmt.Sprintf(verb, value)
			for _, form := range []string{
				fmt.Sprintf("%x", private.Seed()),
				fmt.Sprintf("%X", private.Seed()),
				base64.StdEncoding.EncodeToString(private.Seed()),
				base64.RawURLEncoding.EncodeToString(private.Seed()),
				fmt.Sprintf("%v", []byte(private.Seed())),
			} {
				assert.NotContains(t, printed, form, "%s of %T shows the record key", verb, value)
			}
		}
	}
}
