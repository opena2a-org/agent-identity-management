package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// AgentIdentityChallengeRepository implements
// domain.AgentIdentityChallengeRepository with the agent_identity_challenges
// table (migration 147). The decision that a nonce is used for the first time is
// the WHERE clause of one UPDATE, so two responses to one challenge cannot both
// be accepted.
type AgentIdentityChallengeRepository struct {
	db *sql.DB
}

// NewAgentIdentityChallengeRepository creates the repository.
func NewAgentIdentityChallengeRepository(db *sql.DB) *AgentIdentityChallengeRepository {
	return &AgentIdentityChallengeRepository{db: db}
}

var _ domain.AgentIdentityChallengeRepository = (*AgentIdentityChallengeRepository)(nil)

// Create stores a new challenge.
func (r *AgentIdentityChallengeRepository) Create(ctx context.Context, c *domain.AgentIdentityChallenge) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO agent_identity_challenges
			(nonce, organization_id, agent_id, challenge, agent_did, issuer_did, issued_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, c.Nonce, c.OrganizationID, c.AgentID, c.Challenge, c.AgentDID, c.IssuerDID, c.IssuedAt, c.ExpiresAt)
	if err != nil {
		return fmt.Errorf("insert agent identity challenge: %w", err)
	}
	return nil
}

// Get returns the challenge with the nonce issued for the agent.
func (r *AgentIdentityChallengeRepository) Get(ctx context.Context, orgID, agentID uuid.UUID, nonce string) (*domain.AgentIdentityChallenge, error) {
	c := &domain.AgentIdentityChallenge{}
	var usedAt sql.NullTime
	err := r.db.QueryRowContext(ctx, `
		SELECT nonce, organization_id, agent_id, challenge, agent_did, issuer_did, issued_at, expires_at, used_at
		FROM agent_identity_challenges
		WHERE nonce = $1 AND organization_id = $2 AND agent_id = $3
	`, nonce, orgID, agentID).Scan(&c.Nonce, &c.OrganizationID, &c.AgentID, &c.Challenge, &c.AgentDID, &c.IssuerDID,
		&c.IssuedAt, &c.ExpiresAt, &usedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrAgentIdentityChallengeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read agent identity challenge: %w", err)
	}
	if usedAt.Valid {
		c.UsedAt = &usedAt.Time
	}
	return c, nil
}

// Consume marks the challenge used at now, once.
func (r *AgentIdentityChallengeRepository) Consume(ctx context.Context, orgID, agentID uuid.UUID, nonce string, now time.Time) (bool, error) {
	result, err := r.db.ExecContext(ctx, `
		UPDATE agent_identity_challenges
		SET used_at = $4
		WHERE nonce = $1 AND organization_id = $2 AND agent_id = $3 AND used_at IS NULL
	`, nonce, orgID, agentID, now)
	if err != nil {
		return false, fmt.Errorf("use agent identity challenge: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("use agent identity challenge: %w", err)
	}
	return updated == 1, nil
}

// DeleteExpired deletes the challenges that expired at or before now.
func (r *AgentIdentityChallengeRepository) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	result, err := r.db.ExecContext(ctx, `
		DELETE FROM agent_identity_challenges WHERE expires_at <= $1
	`, now)
	if err != nil {
		return 0, fmt.Errorf("delete expired agent identity challenges: %w", err)
	}
	return result.RowsAffected()
}
