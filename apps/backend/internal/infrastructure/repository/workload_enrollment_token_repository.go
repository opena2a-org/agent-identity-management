package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// WorkloadEnrollmentTokenRepository keeps the workload tokens that enrolled in
// the workload_enrollment_tokens table (migration 144): the SHA-256 of each
// token's text, never the token. The decision that a token enrols for the
// first time is the primary key of one INSERT, so two enrolments that present
// the same token cannot both win it.
type WorkloadEnrollmentTokenRepository struct {
	db *sql.DB
}

// NewWorkloadEnrollmentTokenRepository creates the repository.
func NewWorkloadEnrollmentTokenRepository(db *sql.DB) *WorkloadEnrollmentTokenRepository {
	return &WorkloadEnrollmentTokenRepository{db: db}
}

// MarkUsed stores the hash of a token that enrols through the rule, with the
// token's expiry, and reports whether this call was the first to store it.
func (r *WorkloadEnrollmentTokenRepository) MarkUsed(ctx context.Context, tokenHash [sha256.Size]byte, ruleID uuid.UUID, expiresAt, usedAt time.Time) (bool, error) {
	result, err := r.db.ExecContext(ctx, `
		INSERT INTO workload_enrollment_tokens (token_hash, rule_id, expires_at, used_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (token_hash) DO NOTHING
	`, tokenHash[:], ruleID, expiresAt, usedAt)
	if err != nil {
		return false, fmt.Errorf("insert workload enrolment token: %w", sanitizeWorkloadEnrollmentError(err))
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert workload enrolment token: %w", err)
	}
	return inserted == 1, nil
}

// DeleteExpiredBefore deletes the rows of tokens that expired before cutoff
// and returns how many it deleted.
func (r *WorkloadEnrollmentTokenRepository) DeleteExpiredBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := r.db.ExecContext(ctx, `DELETE FROM workload_enrollment_tokens WHERE expires_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("delete expired workload enrolment tokens: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return result.RowsAffected()
}
