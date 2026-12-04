package domain

import (
	"time"

	"github.com/google/uuid"
)

// RevokedAgent is a revoked agent as the issuer's revocation list reads it:
// its id and the time of the revocation by the database's clock
// (agents.revoked_at).
type RevokedAgent struct {
	ID        uuid.UUID
	RevokedAt time.Time
}
