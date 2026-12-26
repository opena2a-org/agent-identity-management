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
// the workload_enrollment_tokens table (migration 144). The table has one
// column of 32 bytes, token_hash, its primary key. A row written now holds
// there the token's key: a SHA-256 made, with a fixed prefix, from the text
// the token's signature covers. A row the released version wrote holds the
// SHA-256 of the token's whole text. Neither is the token, and no value of
// one kind is a value of the other, so the column is kept as it is and no
// migration is needed: an enrolment checks both. No released version wrote a
// row keyed any other way, so there is no third check. The decision that a
// token enrols for the first time is the primary key of one INSERT, so two
// enrolments that present the same token cannot both win it, whatever text
// each one sends.
type WorkloadEnrollmentTokenRepository struct {
	db *sql.DB
}

// NewWorkloadEnrollmentTokenRepository creates the repository.
func NewWorkloadEnrollmentTokenRepository(db *sql.DB) *WorkloadEnrollmentTokenRepository {
	return &WorkloadEnrollmentTokenRepository{db: db}
}

// MarkUsed stores the key of a token that enrols through the rule (made from
// the text its signature covers) with the token's expiry, and reports whether
// this call was the first to store it. It is not the first when a row holds
// the same key, and not when a row of the released version holds textHash,
// the SHA-256 of the token's whole text. Rows of that kind are not written
// here and are deleted after their token's expiry, so the second check can be
// removed once a release has run for longer than the longest token lives. A
// server of the released version that runs beside this one during an upgrade
// still writes them; a token it enrols at the same moment as this statement
// runs is the one case the check can miss.
func (r *WorkloadEnrollmentTokenRepository) MarkUsed(ctx context.Context, tokenKey, textHash [sha256.Size]byte, ruleID uuid.UUID, expiresAt, usedAt time.Time) (bool, error) {
	result, err := r.db.ExecContext(ctx, `
		INSERT INTO workload_enrollment_tokens (token_hash, rule_id, expires_at, used_at)
		SELECT $1::bytea, $3::uuid, $4::timestamptz, $5::timestamptz
		WHERE NOT EXISTS (SELECT 1 FROM workload_enrollment_tokens WHERE token_hash = $2::bytea)
		ON CONFLICT (token_hash) DO NOTHING
	`, tokenKey[:], textHash[:], ruleID, expiresAt, usedAt)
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
