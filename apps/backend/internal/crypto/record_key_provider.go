package crypto

import (
	"context"
	"fmt"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record"
)

// RecordKeyProvider signs audit records and chain checkpoints with the record
// key of a SigningKeyRing. It is the one holder of that key outside the ring.
// Its one signing operation takes a payload of a class from the record
// package's closed set and signs the bytes record.SigningInput gives for it,
// so the record key never signs a type or bytes a caller chose.
//
// The key ID it returns is the kid under which the ring's JWK Set publishes
// the key's public half, with purpose "record".
type RecordKeyProvider struct {
	key *SigningKey
}

var _ record.SigningKeyProvider = (*RecordKeyProvider)(nil)

// NewRecordKeyProvider returns the provider of ring's active record key.
func NewRecordKeyProvider(ring *SigningKeyRing) (*RecordKeyProvider, error) {
	if ring == nil || ring.record == nil {
		return nil, fmt.Errorf("a signing key ring with a record key is required")
	}
	return &RecordKeyProvider{key: ring.record}, nil
}

// SignPayload signs payload as class with the record key. It returns the key
// ID and the raw Ed25519 signature over record.SigningInput(class, payload),
// and refuses a class outside the closed set and an empty payload.
func (p *RecordKeyProvider) SignPayload(ctx context.Context, class record.PayloadClass, payload record.Payload) (string, []byte, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	message, err := record.SigningInput(class, payload)
	if err != nil {
		return "", nil, err
	}
	return p.key.KeyID, p.key.Sign(message), nil
}

// PublicKey returns the public half of the key SignPayload uses.
func (p *RecordKeyProvider) PublicKey(context.Context) (record.PublicKey, error) {
	return record.PublicKey{Alg: record.AlgEd25519, Key: append([]byte(nil), p.key.PublicKey()...)}, nil
}
