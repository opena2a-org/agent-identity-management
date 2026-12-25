package repository

import (
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

type TrustScoreRepository struct {
	db *sql.DB
}

func NewTrustScoreRepository(db *sql.DB) *TrustScoreRepository {
	return &TrustScoreRepository{db: db}
}

func (r *TrustScoreRepository) Create(score *domain.TrustScore) error {
	// 9-factor trust scoring system (execution_isolation column: migration 090;
	// excluded_factors column: migration 103)
	query := `
		INSERT INTO trust_scores (
			id, agent_id, score,
			verification_status, uptime, success_rate, security_alerts,
			compliance, age, drift_detection, user_feedback,
			execution_isolation, excluded_factors,
			confidence, last_calculated, created_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
	`

	if score.ID == uuid.Nil {
		score.ID = uuid.New()
	}
	if score.CreatedAt.IsZero() {
		score.CreatedAt = time.Now()
	}
	if score.LastCalculated.IsZero() {
		score.LastCalculated = time.Now()
	}

	_, err := r.db.Exec(query,
		score.ID,
		score.AgentID,
		score.Score,
		score.Factors.VerificationStatus,
		score.Factors.Uptime,
		score.Factors.SuccessRate,
		score.Factors.SecurityAlerts,
		score.Factors.Compliance,
		score.Factors.Age,
		score.Factors.DriftDetection,
		score.Factors.UserFeedback,
		score.Factors.ExecutionIsolation,
		pq.Array(excludedOrEmpty(score.ExcludedFactors)),
		score.Confidence,
		score.LastCalculated,
		score.CreatedAt,
	)
	return err
}

// excludedOrEmpty keeps the NOT NULL excluded_factors column honest: a nil
// slice means "all nine factors measured" and is stored as the empty array.
func excludedOrEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (r *TrustScoreRepository) GetByAgent(agentID uuid.UUID) (*domain.TrustScore, error) {
	return r.GetLatest(agentID)
}

func (r *TrustScoreRepository) GetLatest(agentID uuid.UUID) (*domain.TrustScore, error) {
	// 9-factor trust scoring system
	query := `
		SELECT
			id, agent_id, score,
			verification_status, uptime, success_rate, security_alerts,
			compliance, age, drift_detection, user_feedback,
			execution_isolation, excluded_factors,
			confidence, last_calculated, created_at
		FROM trust_scores
		WHERE agent_id = $1
		ORDER BY created_at DESC
		LIMIT 1
	`

	score := &domain.TrustScore{}
	err := r.db.QueryRow(query, agentID).Scan(
		&score.ID,
		&score.AgentID,
		&score.Score,
		&score.Factors.VerificationStatus,
		&score.Factors.Uptime,
		&score.Factors.SuccessRate,
		&score.Factors.SecurityAlerts,
		&score.Factors.Compliance,
		&score.Factors.Age,
		&score.Factors.DriftDetection,
		&score.Factors.UserFeedback,
		&score.Factors.ExecutionIsolation,
		pq.Array(&score.ExcludedFactors),
		&score.Confidence,
		&score.LastCalculated,
		&score.CreatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The row stores no version-2 field: its excluded factors say whether
	// the score is unscored.
	score.RestoreState()
	return score, nil
}

func (r *TrustScoreRepository) GetHistory(agentID uuid.UUID, limit int) ([]*domain.TrustScore, error) {
	// 9-factor trust scoring system
	query := `
		SELECT
			id, agent_id, score,
			verification_status, uptime, success_rate, security_alerts,
			compliance, age, drift_detection, user_feedback,
			execution_isolation, excluded_factors,
			confidence, last_calculated, created_at
		FROM trust_scores
		WHERE agent_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`

	rows, err := r.db.Query(query, agentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	scores := make([]*domain.TrustScore, 0)
	for rows.Next() {
		score := &domain.TrustScore{}
		err := rows.Scan(
			&score.ID,
			&score.AgentID,
			&score.Score,
			&score.Factors.VerificationStatus,
			&score.Factors.Uptime,
			&score.Factors.SuccessRate,
			&score.Factors.SecurityAlerts,
			&score.Factors.Compliance,
			&score.Factors.Age,
			&score.Factors.DriftDetection,
			&score.Factors.UserFeedback,
			&score.Factors.ExecutionIsolation,
			pq.Array(&score.ExcludedFactors),
			&score.Confidence,
			&score.LastCalculated,
			&score.CreatedAt,
		)
		if err != nil {
			return nil, err
		}
		score.RestoreState()
		scores = append(scores, score)
	}
	return scores, nil
}

// UpdateScore updates just the score field in the latest trust_scores record for an agent
// This is used when applying direct penalties without recalculating all factors
func (r *TrustScoreRepository) UpdateScore(agentID uuid.UUID, newScore float64) error {
	query := `
		UPDATE trust_scores
		SET score = $1, last_calculated = $2
		WHERE agent_id = $3
		AND created_at = (
			SELECT MAX(created_at)
			FROM trust_scores
			WHERE agent_id = $3
		)
	`
	_, err := r.db.Exec(query, newScore, time.Now(), agentID)
	return err
}

// GetHistoryAuditTrail returns trust score audit trail from trust_score_history table
// This provides the full audit trail with who changed it and why (for frontend UI)
func (r *TrustScoreRepository) GetHistoryAuditTrail(agentID uuid.UUID, limit int) ([]*domain.TrustScoreHistoryEntry, error) {
	query := `
		SELECT
			id, agent_id, organization_id, trust_score, previous_score,
			change_reason, changed_by, recorded_at, created_at
		FROM trust_score_history
		WHERE agent_id = $1
		ORDER BY recorded_at DESC
		LIMIT $2
	`

	rows, err := r.db.Query(query, agentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]*domain.TrustScoreHistoryEntry, 0)
	for rows.Next() {
		entry := &domain.TrustScoreHistoryEntry{}
		err := rows.Scan(
			&entry.ID,
			&entry.AgentID,
			&entry.OrganizationID,
			&entry.TrustScore,
			&entry.PreviousScore,
			&entry.ChangeReason,
			&entry.ChangedBy,
			&entry.RecordedAt,
			&entry.CreatedAt,
		)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
