package domain

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// AgentIdentityChallengeLifetime is how long an agent can answer an identity
// challenge after it is issued (AIP section 5.1.1).
const AgentIdentityChallengeLifetime = 5 * time.Minute

// ErrAgentIdentityChallengeNotFound is returned by Get when the agent holds no
// challenge with the nonce.
var ErrAgentIdentityChallengeNotFound = errors.New("agent identity challenge not found")

// AgentIdentityChallenge is a challenge body this server issued for one agent
// (AIP section 5.1.1). The strings are held as the body writes them, because
// the agent signs their bytes; the two times are whole seconds in UTC.
type AgentIdentityChallenge struct {
	// Nonce is 16 random bytes in unpadded base64 and names the challenge.
	Nonce          string
	OrganizationID uuid.UUID
	AgentID        uuid.UUID
	// Challenge is 32 random bytes in unpadded base64.
	Challenge string
	AgentDID  string
	IssuerDID string
	IssuedAt  time.Time
	ExpiresAt time.Time
	// UsedAt is when a response to the challenge was accepted; nil until then.
	UsedAt *time.Time
}

// AgentIdentityChallengeRepository stores the identity challenges.
type AgentIdentityChallengeRepository interface {
	// Create stores a new challenge.
	Create(ctx context.Context, challenge *AgentIdentityChallenge) error
	// Get returns the challenge with the nonce that was issued for the agent in
	// the organization, or ErrAgentIdentityChallengeNotFound.
	Get(ctx context.Context, orgID, agentID uuid.UUID, nonce string) (*AgentIdentityChallenge, error)
	// Consume marks that challenge used at now, once, and reports whether this
	// call was the one that did. Two concurrent calls return true for exactly
	// one of them.
	Consume(ctx context.Context, orgID, agentID uuid.UUID, nonce string, now time.Time) (bool, error)
	// DeleteExpired deletes the challenges that expired at or before now and
	// returns how many.
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}
