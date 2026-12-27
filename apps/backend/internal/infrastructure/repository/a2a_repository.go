package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// ============================================================================
// A2A Agent Card Repository
// ============================================================================

// A2AAgentCardRepository implements domain.A2AAgentCardRepository
type A2AAgentCardRepository struct {
	db *sql.DB
}

// The interface carries the org-scoping contract in its doc comment, so bind it
// to the implementation. See the note on A2AConsentRepository for why an
// unasserted interface drifts silently.
var _ domain.A2AAgentCardRepository = (*A2AAgentCardRepository)(nil)

// NewA2AAgentCardRepository creates a new A2AAgentCardRepository
func NewA2AAgentCardRepository(db *sql.DB) *A2AAgentCardRepository {
	return &A2AAgentCardRepository{db: db}
}

func (r *A2AAgentCardRepository) Create(ctx context.Context, card *domain.A2AAgentCard) error {
	query := `
		INSERT INTO a2a_agent_cards (
			id, agent_id, card_url, card_data, card_hash, protocol_version,
			attestation_signature, attestation_issued_at, attestation_expires_at,
			is_valid, validation_error, last_fetched_at, fetch_count, created_at, updated_at,
			attestation_key_id, attestation_alg, attestation_format
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		ON CONFLICT (agent_id) DO UPDATE SET
			card_url = EXCLUDED.card_url,
			card_data = EXCLUDED.card_data,
			card_hash = EXCLUDED.card_hash,
			protocol_version = EXCLUDED.protocol_version,
			attestation_signature = EXCLUDED.attestation_signature,
			attestation_issued_at = EXCLUDED.attestation_issued_at,
			attestation_expires_at = EXCLUDED.attestation_expires_at,
			attestation_key_id = EXCLUDED.attestation_key_id,
			attestation_alg = EXCLUDED.attestation_alg,
			attestation_format = EXCLUDED.attestation_format,
			is_valid = EXCLUDED.is_valid,
			validation_error = EXCLUDED.validation_error,
			last_fetched_at = EXCLUDED.last_fetched_at,
			fetch_count = a2a_agent_cards.fetch_count + 1,
			updated_at = EXCLUDED.updated_at
		RETURNING id, created_at, updated_at, fetch_count
	`

	if card.ID == uuid.Nil {
		card.ID = uuid.New()
	}
	now := time.Now().UTC()

	err := r.db.QueryRowContext(ctx, query,
		card.ID,
		card.AgentID,
		card.CardURL,
		card.CardData,
		card.CardHash,
		card.ProtocolVersion,
		nullString(card.AttestationSignature),
		nullTime(card.AttestationIssuedAt),
		nullTime(card.AttestationExpiresAt),
		card.IsValid,
		nullString(card.ValidationError),
		nullTime(card.LastFetchedAt),
		card.FetchCount,
		now,
		now,
		card.AttestationKeyID,
		card.AttestationAlg,
		card.AttestationFormat,
	).Scan(&card.ID, &card.CreatedAt, &card.UpdatedAt, &card.FetchCount)

	if err != nil {
		return fmt.Errorf("failed to create A2A agent card: %w", err)
	}

	return nil
}

func (r *A2AAgentCardRepository) GetByAgentID(ctx context.Context, agentID uuid.UUID) (*domain.A2AAgentCard, error) {
	query := `
		SELECT
			id, agent_id, card_url, card_data, card_hash, protocol_version,
			attestation_signature, attestation_issued_at, attestation_expires_at,
			is_valid, validation_error, last_fetched_at, fetch_count, created_at, updated_at,
			attestation_key_id, attestation_alg, attestation_format
		FROM a2a_agent_cards
		WHERE agent_id = $1
	`

	card := &domain.A2AAgentCard{}
	var attestSig, validationErr, attestKeyID, attestAlg, attestFormat sql.NullString
	var attestIssued, attestExpires, lastFetched sql.NullTime

	err := r.db.QueryRowContext(ctx, query, agentID).Scan(
		&card.ID,
		&card.AgentID,
		&card.CardURL,
		&card.CardData,
		&card.CardHash,
		&card.ProtocolVersion,
		&attestSig,
		&attestIssued,
		&attestExpires,
		&card.IsValid,
		&validationErr,
		&lastFetched,
		&card.FetchCount,
		&card.CreatedAt,
		&card.UpdatedAt,
		&attestKeyID,
		&attestAlg,
		&attestFormat,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get A2A agent card: %w", err)
	}

	card.AttestationSignature = attestSig.String
	card.AttestationKeyID = nullStringPtr(attestKeyID)
	card.AttestationAlg = nullStringPtr(attestAlg)
	card.AttestationFormat = nullStringPtr(attestFormat)
	card.ValidationError = validationErr.String
	if attestIssued.Valid {
		card.AttestationIssuedAt = &attestIssued.Time
	}
	if attestExpires.Valid {
		card.AttestationExpiresAt = &attestExpires.Time
	}
	if lastFetched.Valid {
		card.LastFetchedAt = &lastFetched.Time
	}

	return card, nil
}

func (r *A2AAgentCardRepository) Update(ctx context.Context, card *domain.A2AAgentCard) error {
	query := `
		UPDATE a2a_agent_cards SET
			card_url = $1,
			card_data = $2,
			card_hash = $3,
			protocol_version = $4,
			attestation_signature = $5,
			attestation_issued_at = $6,
			attestation_expires_at = $7,
			attestation_key_id = $8,
			attestation_alg = $9,
			attestation_format = $10,
			is_valid = $11,
			validation_error = $12,
			last_fetched_at = $13,
			fetch_count = $14,
			updated_at = $15
		WHERE id = $16
		RETURNING updated_at
	`

	err := r.db.QueryRowContext(ctx, query,
		card.CardURL,
		card.CardData,
		card.CardHash,
		card.ProtocolVersion,
		nullString(card.AttestationSignature),
		nullTime(card.AttestationIssuedAt),
		nullTime(card.AttestationExpiresAt),
		card.AttestationKeyID,
		card.AttestationAlg,
		card.AttestationFormat,
		card.IsValid,
		nullString(card.ValidationError),
		nullTime(card.LastFetchedAt),
		card.FetchCount,
		time.Now().UTC(),
		card.ID,
	).Scan(&card.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to update A2A agent card: %w", err)
	}

	return nil
}

func (r *A2AAgentCardRepository) Delete(ctx context.Context, id uuid.UUID) error {
	query := `DELETE FROM a2a_agent_cards WHERE id = $1`
	result, err := r.db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to delete A2A agent card: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("A2A agent card not found")
	}
	return nil
}

// GetValidCards returns valid agent cards belonging to orgID.
//
// SECURITY: orgID is required. Before this fix the only predicate was
// is_valid = TRUE, so GET /api/v1/a2a/cards returned every tenant's card_url,
// full card_data agent-card JSON, agent_id and attestation_signature to any
// authenticated caller. This is the third instance of the same class, after the
// consent and trust-score lists (#364) and the consent oracle (#363).
//
// a2a_agent_cards carries no organization_id of its own -- it is keyed on
// agent_id -- so the tenant boundary is reached by joining agents, the same way
// the trust-score list does. The join cannot inflate or drop rows: agent_id is
// NOT NULL REFERENCES agents(id) ON DELETE CASCADE with a UNIQUE constraint, and
// agents.organization_id is NOT NULL.
//
// There is no COUNT here to scope, unlike the two list endpoints in #364. This
// route reports no total, so there is no cardinality to disclose; adding one
// would change the response shape for no security benefit.
//
// Cross-organization discovery is NOT what this route is for and is not broken
// by scoping it. The public per-agent card is /.well-known/agent.json
// (GetPublicAgentCard, deliberately unauthenticated), and cross-org search
// lives on the /discovery/* routes. This is an SDK-compatibility list whose
// siblings -- POST /cards, GET/PUT /cards/:id -- are all single-resource
// operations on the caller's own cards.
func (r *A2AAgentCardRepository) GetValidCards(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2AAgentCard, error) {
	query := `
		SELECT
			c.id, c.agent_id, c.card_url, c.card_data, c.card_hash, c.protocol_version,
			c.attestation_signature, c.attestation_issued_at, c.attestation_expires_at,
			c.is_valid, c.validation_error, c.last_fetched_at, c.fetch_count,
			c.created_at, c.updated_at, c.attestation_key_id, c.attestation_alg,
			c.attestation_format
		FROM a2a_agent_cards c
		JOIN agents a ON a.id = c.agent_id
		WHERE c.is_valid = TRUE
			AND a.organization_id = $1
		ORDER BY c.updated_at DESC
		LIMIT $2 OFFSET $3
	`
	return r.queryCards(ctx, query, orgID, limit, offset)
}

func (r *A2AAgentCardRepository) GetExpiredCards(ctx context.Context) ([]*domain.A2AAgentCard, error) {
	query := `
		SELECT
			id, agent_id, card_url, card_data, card_hash, protocol_version,
			attestation_signature, attestation_issued_at, attestation_expires_at,
			is_valid, validation_error, last_fetched_at, fetch_count, created_at, updated_at,
			attestation_key_id, attestation_alg, attestation_format
		FROM a2a_agent_cards
		WHERE attestation_expires_at < NOW() AND is_valid = TRUE
		ORDER BY attestation_expires_at
	`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to get expired cards: %w", err)
	}
	defer rows.Close()
	return r.scanCards(rows)
}

func (r *A2AAgentCardRepository) queryCards(ctx context.Context, query string, args ...interface{}) ([]*domain.A2AAgentCard, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query cards: %w", err)
	}
	defer rows.Close()
	return r.scanCards(rows)
}

func (r *A2AAgentCardRepository) scanCards(rows *sql.Rows) ([]*domain.A2AAgentCard, error) {
	cards := make([]*domain.A2AAgentCard, 0)
	for rows.Next() {
		card := &domain.A2AAgentCard{}
		var attestSig, validationErr, attestKeyID, attestAlg, attestFormat sql.NullString
		var attestIssued, attestExpires, lastFetched sql.NullTime

		err := rows.Scan(
			&card.ID,
			&card.AgentID,
			&card.CardURL,
			&card.CardData,
			&card.CardHash,
			&card.ProtocolVersion,
			&attestSig,
			&attestIssued,
			&attestExpires,
			&card.IsValid,
			&validationErr,
			&lastFetched,
			&card.FetchCount,
			&card.CreatedAt,
			&card.UpdatedAt,
			&attestKeyID,
			&attestAlg,
			&attestFormat,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan card: %w", err)
		}

		card.AttestationSignature = attestSig.String
		card.AttestationKeyID = nullStringPtr(attestKeyID)
		card.AttestationAlg = nullStringPtr(attestAlg)
		card.AttestationFormat = nullStringPtr(attestFormat)
		card.ValidationError = validationErr.String
		if attestIssued.Valid {
			card.AttestationIssuedAt = &attestIssued.Time
		}
		if attestExpires.Valid {
			card.AttestationExpiresAt = &attestExpires.Time
		}
		if lastFetched.Valid {
			card.LastFetchedAt = &lastFetched.Time
		}

		cards = append(cards, card)
	}
	return cards, nil
}

// ============================================================================
// A2A Skill Repository
// ============================================================================

// A2ASkillRepository implements domain.A2ASkillRepository
type A2ASkillRepository struct {
	db *sql.DB
}

// NewA2ASkillRepository creates a new A2ASkillRepository
func NewA2ASkillRepository(db *sql.DB) *A2ASkillRepository {
	return &A2ASkillRepository{db: db}
}

func (r *A2ASkillRepository) Create(ctx context.Context, skill *domain.A2ASkill) error {
	query := `
		INSERT INTO a2a_skills (
			id, agent_id, skill_id, name, description, tags, input_modes, output_modes,
			examples, invocation_count, success_count, failure_count, avg_duration_ms,
			created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (agent_id, skill_id) DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			tags = EXCLUDED.tags,
			input_modes = EXCLUDED.input_modes,
			output_modes = EXCLUDED.output_modes,
			examples = EXCLUDED.examples,
			updated_at = EXCLUDED.updated_at
		RETURNING id, created_at, updated_at
	`

	if skill.ID == uuid.Nil {
		skill.ID = uuid.New()
	}
	now := time.Now().UTC()

	tagsJSON, _ := json.Marshal(skill.Tags)
	inputModesJSON, _ := json.Marshal(skill.InputModes)
	outputModesJSON, _ := json.Marshal(skill.OutputModes)
	examplesJSON, _ := json.Marshal(skill.Examples)

	err := r.db.QueryRowContext(ctx, query,
		skill.ID,
		skill.AgentID,
		skill.SkillID,
		skill.Name,
		skill.Description,
		tagsJSON,
		inputModesJSON,
		outputModesJSON,
		examplesJSON,
		skill.InvocationCount,
		skill.SuccessCount,
		skill.FailureCount,
		nullInt(skill.AvgDurationMs),
		now,
		now,
	).Scan(&skill.ID, &skill.CreatedAt, &skill.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create A2A skill: %w", err)
	}

	return nil
}

func (r *A2ASkillRepository) GetByAgentID(ctx context.Context, agentID uuid.UUID) ([]*domain.A2ASkill, error) {
	query := `
		SELECT
			id, agent_id, skill_id, name, description, tags, input_modes, output_modes,
			examples, invocation_count, success_count, failure_count, avg_duration_ms,
			created_at, updated_at
		FROM a2a_skills
		WHERE agent_id = $1
		ORDER BY name
	`
	return r.querySkills(ctx, query, agentID)
}

func (r *A2ASkillRepository) GetBySkillID(ctx context.Context, agentID uuid.UUID, skillID string) (*domain.A2ASkill, error) {
	query := `
		SELECT
			id, agent_id, skill_id, name, description, tags, input_modes, output_modes,
			examples, invocation_count, success_count, failure_count, avg_duration_ms,
			created_at, updated_at
		FROM a2a_skills
		WHERE agent_id = $1 AND skill_id = $2
	`

	skill := &domain.A2ASkill{}
	var tagsJSON, inputModesJSON, outputModesJSON, examplesJSON []byte
	var avgDuration sql.NullInt32

	err := r.db.QueryRowContext(ctx, query, agentID, skillID).Scan(
		&skill.ID,
		&skill.AgentID,
		&skill.SkillID,
		&skill.Name,
		&skill.Description,
		&tagsJSON,
		&inputModesJSON,
		&outputModesJSON,
		&examplesJSON,
		&skill.InvocationCount,
		&skill.SuccessCount,
		&skill.FailureCount,
		&avgDuration,
		&skill.CreatedAt,
		&skill.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get A2A skill: %w", err)
	}

	_ = json.Unmarshal(tagsJSON, &skill.Tags)
	_ = json.Unmarshal(inputModesJSON, &skill.InputModes)
	_ = json.Unmarshal(outputModesJSON, &skill.OutputModes)
	_ = json.Unmarshal(examplesJSON, &skill.Examples)
	if avgDuration.Valid {
		skill.AvgDurationMs = int(avgDuration.Int32)
	}

	return skill, nil
}

func (r *A2ASkillRepository) Update(ctx context.Context, skill *domain.A2ASkill) error {
	query := `
		UPDATE a2a_skills SET
			name = $1,
			description = $2,
			tags = $3,
			input_modes = $4,
			output_modes = $5,
			examples = $6,
			invocation_count = $7,
			success_count = $8,
			failure_count = $9,
			avg_duration_ms = $10,
			updated_at = $11
		WHERE id = $12
		RETURNING updated_at
	`

	tagsJSON, _ := json.Marshal(skill.Tags)
	inputModesJSON, _ := json.Marshal(skill.InputModes)
	outputModesJSON, _ := json.Marshal(skill.OutputModes)
	examplesJSON, _ := json.Marshal(skill.Examples)

	err := r.db.QueryRowContext(ctx, query,
		skill.Name,
		skill.Description,
		tagsJSON,
		inputModesJSON,
		outputModesJSON,
		examplesJSON,
		skill.InvocationCount,
		skill.SuccessCount,
		skill.FailureCount,
		nullInt(skill.AvgDurationMs),
		time.Now().UTC(),
		skill.ID,
	).Scan(&skill.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to update A2A skill: %w", err)
	}

	return nil
}

func (r *A2ASkillRepository) Delete(ctx context.Context, id uuid.UUID) error {
	query := `DELETE FROM a2a_skills WHERE id = $1`
	result, err := r.db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to delete A2A skill: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("A2A skill not found")
	}
	return nil
}

// deleteOwnedSkillSQL deletes one skill row only while its agent belongs to
// the organization in $2 and, when $3 is not NULL, is the agent in $3. The
// ownership is part of the statement, so a row of another organization or of
// another agent is not deleted and is counted as no row, the count a missing
// row gets.
const deleteOwnedSkillSQL = `
		DELETE FROM a2a_skills s
		USING agents a
		WHERE s.id = $1
		  AND a.id = s.agent_id
		  AND a.organization_id = $2
		  AND ($3::uuid IS NULL OR s.agent_id = $3::uuid)
	`

// DeleteOwned deletes the skill row id for a caller of orgID and reports
// whether a row was deleted. agentID holds the delete to the skills of that
// one agent; uuid.Nil holds it to the organization only. A row that does not
// exist, a row of an agent of another organization and a row of another agent
// are all reported as false, with nothing deleted.
func (r *A2ASkillRepository) DeleteOwned(ctx context.Context, id, orgID, agentID uuid.UUID) (bool, error) {
	if orgID == uuid.Nil {
		return false, nil
	}
	var onlyAgent interface{}
	if agentID != uuid.Nil {
		onlyAgent = agentID
	}
	result, err := r.db.ExecContext(ctx, deleteOwnedSkillSQL, id, orgID, onlyAgent)
	if err != nil {
		return false, fmt.Errorf("failed to delete A2A skill: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to delete A2A skill: %w", err)
	}
	return rows > 0, nil
}

func (r *A2ASkillRepository) DeleteByAgentID(ctx context.Context, agentID uuid.UUID) error {
	query := `DELETE FROM a2a_skills WHERE agent_id = $1`
	_, err := r.db.ExecContext(ctx, query, agentID)
	if err != nil {
		return fmt.Errorf("failed to delete A2A skills: %w", err)
	}
	return nil
}

func (r *A2ASkillRepository) Search(ctx context.Context, query string, limit int) ([]*domain.A2ASkill, error) {
	sql := `
		SELECT
			id, agent_id, skill_id, name, description, tags, input_modes, output_modes,
			examples, invocation_count, success_count, failure_count, avg_duration_ms,
			created_at, updated_at
		FROM a2a_skills
		WHERE name ILIKE $1 OR description ILIKE $1 OR skill_id ILIKE $1
		ORDER BY invocation_count DESC
		LIMIT $2
	`
	return r.querySkills(ctx, sql, "%"+query+"%", limit)
}

// SearchByIntent performs intent-based agent discovery using PostgreSQL full-text search.
// Returns agents with matching skills, ranked by relevance and trust score.
// An agent whose A2A composite is unscored (no row, or a NULL score) never
// passes a positive trust threshold and ranks below every measured agent; it
// is listed only when no threshold is asked for, with a null score. The query
// used to COALESCE a missing score to 0.5, which let an agent nobody had
// measured outrank measured ones and pass thresholds up to 0.5.
const searchByIntentSQL = `
		SELECT
			s.id as skill_uuid,
			s.agent_id,
			s.skill_id,
			s.name as skill_name,
			s.description as skill_description,
			a.name as agent_name,
			a.status as agent_status,
			t.a2a_trust_score as trust_score,
			ts_rank(s.search_vector, plainto_tsquery('english', $1)) as relevance
		FROM a2a_skills s
		JOIN agents a ON a.id = s.agent_id
		LEFT JOIN a2a_trust_scores t ON t.agent_id = s.agent_id
		WHERE s.search_vector @@ plainto_tsquery('english', $1)
		  AND ($2 <= 0 OR t.a2a_trust_score >= $2)
		  AND a.status = 'verified'
		ORDER BY ts_rank(s.search_vector, plainto_tsquery('english', $1))
		       * COALESCE(t.a2a_trust_score, 0) DESC
		LIMIT $3
	`

const countByIntentSQL = `
		SELECT COUNT(DISTINCT s.agent_id)
		FROM a2a_skills s
		JOIN agents a ON a.id = s.agent_id
		LEFT JOIN a2a_trust_scores t ON t.agent_id = s.agent_id
		WHERE s.search_vector @@ plainto_tsquery('english', $1)
		  AND ($2 <= 0 OR t.a2a_trust_score >= $2)
		  AND a.status = 'verified'
	`

func (r *A2ASkillRepository) SearchByIntent(ctx context.Context, intent string, minTrustScore float64, limit int) ([]*domain.RoutedAgent, error) {
	query := searchByIntentSQL

	rows, err := r.db.QueryContext(ctx, query, intent, minTrustScore, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to search by intent: %w", err)
	}
	defer rows.Close()

	results := make([]*domain.RoutedAgent, 0)
	for rows.Next() {
		ra := &domain.RoutedAgent{}
		var trust sql.NullFloat64
		err := rows.Scan(
			&ra.SkillUUID,
			&ra.AgentID,
			&ra.SkillID,
			&ra.SkillName,
			&ra.SkillDescription,
			&ra.AgentName,
			&ra.AgentStatus,
			&trust,
			&ra.Relevance,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan routed agent: %w", err)
		}
		if trust.Valid {
			ra.TrustScore = &trust.Float64
		}
		results = append(results, ra)
	}

	return results, nil
}

// CountByIntent returns the number of agents matching an intent
func (r *A2ASkillRepository) CountByIntent(ctx context.Context, intent string, minTrustScore float64) (int, error) {
	query := countByIntentSQL

	var count int
	err := r.db.QueryRowContext(ctx, query, intent, minTrustScore).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count by intent: %w", err)
	}
	return count, nil
}

func (r *A2ASkillRepository) IncrementUsage(ctx context.Context, id uuid.UUID, success bool, durationMs int) error {
	var query string
	if success {
		query = `
			UPDATE a2a_skills SET
				invocation_count = invocation_count + 1,
				success_count = success_count + 1,
				avg_duration_ms = COALESCE((avg_duration_ms * invocation_count + $2) / (invocation_count + 1), $2),
				updated_at = $3
			WHERE id = $1
		`
	} else {
		query = `
			UPDATE a2a_skills SET
				invocation_count = invocation_count + 1,
				failure_count = failure_count + 1,
				avg_duration_ms = COALESCE((avg_duration_ms * invocation_count + $2) / (invocation_count + 1), $2),
				updated_at = $3
			WHERE id = $1
		`
	}

	_, err := r.db.ExecContext(ctx, query, id, durationMs, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("failed to increment skill usage: %w", err)
	}
	return nil
}

// MarkVerified marks a skill as verified after consensus is reached
func (r *A2ASkillRepository) MarkVerified(ctx context.Context, agentID uuid.UUID, skillID string) error {
	query := `
		UPDATE a2a_skills
		SET is_verified = TRUE, verified_at = NOW(), attestation_count = COALESCE(attestation_count, 0) + 1, updated_at = NOW()
		WHERE agent_id = $1 AND skill_id = $2
	`
	_, err := r.db.ExecContext(ctx, query, agentID, skillID)
	return err
}

func (r *A2ASkillRepository) querySkills(ctx context.Context, query string, args ...interface{}) ([]*domain.A2ASkill, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query skills: %w", err)
	}
	defer rows.Close()

	skills := make([]*domain.A2ASkill, 0)
	for rows.Next() {
		skill := &domain.A2ASkill{}
		var tagsJSON, inputModesJSON, outputModesJSON, examplesJSON []byte
		var avgDuration sql.NullInt32

		err := rows.Scan(
			&skill.ID,
			&skill.AgentID,
			&skill.SkillID,
			&skill.Name,
			&skill.Description,
			&tagsJSON,
			&inputModesJSON,
			&outputModesJSON,
			&examplesJSON,
			&skill.InvocationCount,
			&skill.SuccessCount,
			&skill.FailureCount,
			&avgDuration,
			&skill.CreatedAt,
			&skill.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan skill: %w", err)
		}

		_ = json.Unmarshal(tagsJSON, &skill.Tags)
		_ = json.Unmarshal(inputModesJSON, &skill.InputModes)
		_ = json.Unmarshal(outputModesJSON, &skill.OutputModes)
		_ = json.Unmarshal(examplesJSON, &skill.Examples)
		if avgDuration.Valid {
			skill.AvgDurationMs = int(avgDuration.Int32)
		}

		skills = append(skills, skill)
	}
	return skills, nil
}

// ============================================================================
// A2A Task Repository
// ============================================================================

// A2ATaskRepository implements domain.A2ATaskRepository
type A2ATaskRepository struct {
	db *sql.DB
}

var _ domain.A2ATaskRepository = (*A2ATaskRepository)(nil)

// NewA2ATaskRepository creates a new A2ATaskRepository
func NewA2ATaskRepository(db *sql.DB) *A2ATaskRepository {
	return &A2ATaskRepository{db: db}
}

func (r *A2ATaskRepository) Create(ctx context.Context, task *domain.A2ATask) error {
	query := `
		INSERT INTO a2a_tasks (
			id, external_task_id, context_id, client_agent_id, remote_agent_id,
			skill_id, state, created_at, started_at, completed_at, duration_ms,
			policy_decision, policy_evaluated_at,
			client_trust_score_snapshot, remote_trust_score_snapshot,
			message_count, error_code, error_message
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		RETURNING id, created_at
	`

	if task.ID == uuid.Nil {
		task.ID = uuid.New()
	}
	if task.CreatedAt.IsZero() {
		task.CreatedAt = time.Now().UTC()
	}

	err := r.db.QueryRowContext(ctx, query,
		task.ID,
		task.ExternalTaskID,
		nullString(task.ContextID),
		task.ClientAgentID,
		task.RemoteAgentID,
		nullString(task.SkillID),
		task.State,
		task.CreatedAt,
		nullTime(task.StartedAt),
		nullTime(task.CompletedAt),
		nullInt(task.DurationMs),
		nullJSON(task.PolicyDecision),
		nullTime(task.PolicyEvaluatedAt),
		nullFloat(task.ClientTrustScoreSnapshot),
		nullFloat(task.RemoteTrustScoreSnapshot),
		task.MessageCount,
		nullString(task.ErrorCode),
		nullString(task.ErrorMessage),
	).Scan(&task.ID, &task.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create A2A task: %w", err)
	}

	return nil
}

func (r *A2ATaskRepository) GetByID(ctx context.Context, id uuid.UUID) (*domain.A2ATask, error) {
	query := `
		SELECT
			id, external_task_id, context_id, client_agent_id, remote_agent_id,
			skill_id, state, created_at, started_at, completed_at, duration_ms,
			policy_decision, policy_evaluated_at,
			client_trust_score_snapshot, remote_trust_score_snapshot,
			message_count, error_code, error_message
		FROM a2a_tasks
		WHERE id = $1
	`
	return r.scanTask(r.db.QueryRowContext(ctx, query, id))
}

func (r *A2ATaskRepository) GetByExternalID(ctx context.Context, externalID string) (*domain.A2ATask, error) {
	query := `
		SELECT
			id, external_task_id, context_id, client_agent_id, remote_agent_id,
			skill_id, state, created_at, started_at, completed_at, duration_ms,
			policy_decision, policy_evaluated_at,
			client_trust_score_snapshot, remote_trust_score_snapshot,
			message_count, error_code, error_message
		FROM a2a_tasks
		WHERE external_task_id = $1
	`
	return r.scanTask(r.db.QueryRowContext(ctx, query, externalID))
}

// moveTaskStateSQL is the one statement that moves a task's state. It names
// the state the move starts from, so of two moves from one state sent at the
// same moment one changes the row and the other changes none.
const moveTaskStateSQL = `
		UPDATE a2a_tasks SET
			state = $1,
			started_at = $2,
			completed_at = $3,
			duration_ms = $4,
			error_code = $5,
			error_message = $6
		WHERE id = $7
		  AND state = $8
	`

// MoveState writes the task's state, times, duration and error fields while
// the stored state is from, and reports whether it changed a row. False with
// no error means the stored state is another one by now, or the task is not
// stored.
//
// A move into a final state is counted in the same transaction: the state and
// the counts are stored together or not at all. Whether the move is allowed is
// the caller's to ask, with domain.A2ATaskState.CanMoveTo.
func (r *A2ATaskRepository) MoveState(ctx context.Context, task *domain.A2ATask, from domain.A2ATaskState) (bool, error) {
	// READ COMMITTED: countFinishedTask reads the peer row after it has waited
	// for the client's counter row, and must see what was committed meanwhile.
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("failed to begin the A2A task state update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, moveTaskStateSQL,
		task.State,
		nullTime(task.StartedAt),
		nullTime(task.CompletedAt),
		nullInt(task.DurationMs),
		nullString(task.ErrorCode),
		nullString(task.ErrorMessage),
		task.ID,
		from,
	)
	if err != nil {
		return false, fmt.Errorf("failed to update A2A task state: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to read the A2A task state update: %w", err)
	}
	if changed == 0 {
		return false, nil
	}

	if task.State.IsFinal() {
		if err := countFinishedTask(ctx, tx, task); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("failed to commit the A2A task state update: %w", err)
	}
	return true, nil
}

// countFinishedTask counts a task its client reported as final: on the client
// agent's task counters, on the client agent's peer row for the remote agent,
// and, when the remote agent belongs to another organization, on the remote
// agent's row in a2a_cross_org_task_reports. It writes no row of the remote
// agent in a2a_trust_scores or a2a_peer_trust. The peer row is one of them
// because the trigger on a2a_peer_trust writes the a2a_trust_scores row of the
// peer row's agent.
//
// The counters come first. Their row is the client agent's, so two tasks of
// one client that end at the same moment wait for each other there, and the
// second reads the peer row the first one wrote.
func countFinishedTask(ctx context.Context, tx *sql.Tx, task *domain.A2ATask) error {
	completed := task.State == domain.A2ATaskStateCompleted
	now := time.Now().UTC()

	if err := countClientTask(ctx, tx, task.ClientAgentID, completed, now); err != nil {
		return err
	}

	peer, err := getPeerTrust(ctx, tx, task.ClientAgentID, task.RemoteAgentID)
	if err != nil {
		return err
	}
	if peer == nil {
		peer = &domain.A2APeerTrust{AgentID: task.ClientAgentID, PeerAgentID: task.RemoteAgentID}
	}
	peer.CountInitiatedTask(completed, now)
	if err := upsertPeerTrust(ctx, tx, peer); err != nil {
		return err
	}

	return countCrossOrgTaskReport(ctx, tx, task, completed, now)
}

// taskCountColumns is what one finished task adds to a completed and to a
// failed count.
func taskCountColumns(completed bool) (completedCount, failedCount int) {
	if completed {
		return 1, 0
	}
	return 0, 1
}

// countClientTask adds one finished task to the client agent's counters.
func countClientTask(ctx context.Context, db execer, agentID uuid.UUID, completed bool, now time.Time) error {
	completedCount, failedCount := taskCountColumns(completed)
	_, err := db.ExecContext(ctx, `
		INSERT INTO a2a_trust_scores (agent_id, total_tasks_as_client, tasks_completed, tasks_failed, data_points, created_at, updated_at)
		VALUES ($1, 1, $2, $3, 1, $4, $4)
		ON CONFLICT (agent_id) DO UPDATE SET
			total_tasks_as_client = a2a_trust_scores.total_tasks_as_client + 1,
			tasks_completed = a2a_trust_scores.tasks_completed + EXCLUDED.tasks_completed,
			tasks_failed = a2a_trust_scores.tasks_failed + EXCLUDED.tasks_failed,
			data_points = a2a_trust_scores.data_points + 1,
			updated_at = EXCLUDED.updated_at
	`, agentID, completedCount, failedCount, now)
	if err != nil {
		return fmt.Errorf("failed to count the task for its client agent: %w", err)
	}
	return nil
}

// countCrossOrgTaskReport adds one finished task to the remote agent's row in
// a2a_cross_org_task_reports when the two agents belong to different
// organizations, and writes nothing when they belong to one. The statement
// reads both organizations itself. No score and no agent card reads the table.
func countCrossOrgTaskReport(ctx context.Context, db execer, task *domain.A2ATask, completed bool, now time.Time) error {
	completedCount, failedCount := taskCountColumns(completed)
	_, err := db.ExecContext(ctx, `
		INSERT INTO a2a_cross_org_task_reports (agent_id, tasks_completed, tasks_failed, created_at, updated_at)
		SELECT remote.id, $3::int, $4::int, $5::timestamptz, $5::timestamptz
		FROM agents remote
		JOIN agents client ON client.id = $2
		WHERE remote.id = $1
		  AND remote.organization_id <> client.organization_id
		ON CONFLICT (agent_id) DO UPDATE SET
			tasks_completed = a2a_cross_org_task_reports.tasks_completed + EXCLUDED.tasks_completed,
			tasks_failed = a2a_cross_org_task_reports.tasks_failed + EXCLUDED.tasks_failed,
			updated_at = EXCLUDED.updated_at
	`, task.RemoteAgentID, task.ClientAgentID, completedCount, failedCount, now)
	if err != nil {
		return fmt.Errorf("failed to count the task reported from another organization: %w", err)
	}
	return nil
}

// ListTasks returns one page of A2A tasks visible to callerOrgID.
//
// SECURITY: callerOrgID is REQUIRED and is not optional-with-a-nil-escape. This query was
// `FROM a2a_tasks WHERE 1=1` with no organization predicate anywhere in the handler,
// service or repository, and GET /api/v1/a2a/tasks is mounted behind authentication but no
// org scoping — so any authenticated user of any organization could page through every A2A
// task in the system, without even naming a target id.
//
// a2a_tasks carries no organization_id; it references two agents. A task is visible when
// EITHER end belongs to the caller's organization, which is the honest reading of a
// bilateral record: your agent took part in it, so you may see it. That deliberately does
// include tasks whose other end is a different organization's agent — that is what an A2A
// task IS — but it never discloses a task both of whose ends are foreign.
func (r *A2ATaskRepository) ListTasks(ctx context.Context, callerOrgID uuid.UUID, agentID *uuid.UUID, state string, limit, offset int) ([]*domain.A2ATask, int, error) {
	// Fail closed: a uuid.Nil caller org means the auth chain did not populate it and the
	// handler proceeded anyway. Matching Nil against real rows would disclose them.
	if callerOrgID == uuid.Nil {
		return nil, 0, fmt.Errorf("a2a task listing requires a caller organization")
	}

	baseQuery := `FROM a2a_tasks WHERE 1=1`
	args := []interface{}{}
	argIdx := 1

	baseQuery += fmt.Sprintf(`
		AND (
		  EXISTS (SELECT 1 FROM agents a WHERE a.id = a2a_tasks.client_agent_id AND a.organization_id = $%d)
		  OR EXISTS (SELECT 1 FROM agents a WHERE a.id = a2a_tasks.remote_agent_id AND a.organization_id = $%d)
		)`, argIdx, argIdx)
	args = append(args, callerOrgID)
	argIdx++

	if agentID != nil {
		baseQuery += fmt.Sprintf(" AND (client_agent_id = $%d OR remote_agent_id = $%d)", argIdx, argIdx)
		args = append(args, *agentID)
		argIdx++
	}
	if state != "" {
		baseQuery += fmt.Sprintf(" AND state = $%d", argIdx)
		args = append(args, state)
		argIdx++
	}

	// Count total
	var total int
	countQuery := "SELECT COUNT(*) " + baseQuery
	if err := r.db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count tasks: %w", err)
	}

	// Fetch page
	selectQuery := `
		SELECT
			id, external_task_id, context_id, client_agent_id, remote_agent_id,
			skill_id, state, created_at, started_at, completed_at, duration_ms,
			policy_decision, policy_evaluated_at,
			client_trust_score_snapshot, remote_trust_score_snapshot,
			message_count, error_code, error_message
		` + baseQuery + fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d OFFSET $%d", argIdx, argIdx+1)
	args = append(args, limit, offset)

	tasks, err := r.queryTasks(ctx, selectQuery, args...)
	if err != nil {
		return nil, 0, err
	}
	return tasks, total, nil
}

func (r *A2ATaskRepository) ListByClientAgent(ctx context.Context, agentID uuid.UUID, limit, offset int) ([]*domain.A2ATask, error) {
	query := `
		SELECT
			id, external_task_id, context_id, client_agent_id, remote_agent_id,
			skill_id, state, created_at, started_at, completed_at, duration_ms,
			policy_decision, policy_evaluated_at,
			client_trust_score_snapshot, remote_trust_score_snapshot,
			message_count, error_code, error_message
		FROM a2a_tasks
		WHERE client_agent_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`
	return r.queryTasks(ctx, query, agentID, limit, offset)
}

func (r *A2ATaskRepository) ListByRemoteAgent(ctx context.Context, agentID uuid.UUID, limit, offset int) ([]*domain.A2ATask, error) {
	query := `
		SELECT
			id, external_task_id, context_id, client_agent_id, remote_agent_id,
			skill_id, state, created_at, started_at, completed_at, duration_ms,
			policy_decision, policy_evaluated_at,
			client_trust_score_snapshot, remote_trust_score_snapshot,
			message_count, error_code, error_message
		FROM a2a_tasks
		WHERE remote_agent_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`
	return r.queryTasks(ctx, query, agentID, limit, offset)
}

func (r *A2ATaskRepository) CountByState(ctx context.Context, agentID uuid.UUID, state domain.A2ATaskState) (int, error) {
	query := `
		SELECT COUNT(*)
		FROM a2a_tasks
		WHERE (client_agent_id = $1 OR remote_agent_id = $1) AND state = $2
	`
	var count int
	err := r.db.QueryRowContext(ctx, query, agentID, state).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count tasks: %w", err)
	}
	return count, nil
}

func (r *A2ATaskRepository) scanTask(row *sql.Row) (*domain.A2ATask, error) {
	task := &domain.A2ATask{}
	var contextID, skillID, errorCode, errorMessage sql.NullString
	var startedAt, completedAt, policyEvaluatedAt sql.NullTime
	var durationMs sql.NullInt32
	var clientTrust, remoteTrust sql.NullFloat64
	policyDecision := make([]byte, 0)

	err := row.Scan(
		&task.ID,
		&task.ExternalTaskID,
		&contextID,
		&task.ClientAgentID,
		&task.RemoteAgentID,
		&skillID,
		&task.State,
		&task.CreatedAt,
		&startedAt,
		&completedAt,
		&durationMs,
		&policyDecision,
		&policyEvaluatedAt,
		&clientTrust,
		&remoteTrust,
		&task.MessageCount,
		&errorCode,
		&errorMessage,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan task: %w", err)
	}

	task.ContextID = contextID.String
	task.SkillID = skillID.String
	task.ErrorCode = errorCode.String
	task.ErrorMessage = errorMessage.String
	task.PolicyDecision = policyDecision

	if startedAt.Valid {
		task.StartedAt = &startedAt.Time
	}
	if completedAt.Valid {
		task.CompletedAt = &completedAt.Time
	}
	if policyEvaluatedAt.Valid {
		task.PolicyEvaluatedAt = &policyEvaluatedAt.Time
	}
	if durationMs.Valid {
		task.DurationMs = int(durationMs.Int32)
	}
	if clientTrust.Valid {
		task.ClientTrustScoreSnapshot = &clientTrust.Float64
	}
	if remoteTrust.Valid {
		task.RemoteTrustScoreSnapshot = &remoteTrust.Float64
	}

	return task, nil
}

func (r *A2ATaskRepository) queryTasks(ctx context.Context, query string, args ...interface{}) ([]*domain.A2ATask, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query tasks: %w", err)
	}
	defer rows.Close()

	tasks := make([]*domain.A2ATask, 0)
	for rows.Next() {
		task := &domain.A2ATask{}
		var contextID, skillID, errorCode, errorMessage sql.NullString
		var startedAt, completedAt, policyEvaluatedAt sql.NullTime
		var durationMs sql.NullInt32
		var clientTrust, remoteTrust sql.NullFloat64
		policyDecision := make([]byte, 0)

		err := rows.Scan(
			&task.ID,
			&task.ExternalTaskID,
			&contextID,
			&task.ClientAgentID,
			&task.RemoteAgentID,
			&skillID,
			&task.State,
			&task.CreatedAt,
			&startedAt,
			&completedAt,
			&durationMs,
			&policyDecision,
			&policyEvaluatedAt,
			&clientTrust,
			&remoteTrust,
			&task.MessageCount,
			&errorCode,
			&errorMessage,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan task: %w", err)
		}

		task.ContextID = contextID.String
		task.SkillID = skillID.String
		task.ErrorCode = errorCode.String
		task.ErrorMessage = errorMessage.String
		task.PolicyDecision = policyDecision

		if startedAt.Valid {
			task.StartedAt = &startedAt.Time
		}
		if completedAt.Valid {
			task.CompletedAt = &completedAt.Time
		}
		if policyEvaluatedAt.Valid {
			task.PolicyEvaluatedAt = &policyEvaluatedAt.Time
		}
		if durationMs.Valid {
			task.DurationMs = int(durationMs.Int32)
		}
		if clientTrust.Valid {
			task.ClientTrustScoreSnapshot = &clientTrust.Float64
		}
		if remoteTrust.Valid {
			task.RemoteTrustScoreSnapshot = &remoteTrust.Float64
		}

		tasks = append(tasks, task)
	}
	return tasks, nil
}

// ============================================================================
// A2A Peer Trust Repository
// ============================================================================

// A2APeerTrustRepository implements domain.A2APeerTrustRepository
type A2APeerTrustRepository struct {
	db *sql.DB
}

// NewA2APeerTrustRepository creates a new A2APeerTrustRepository
func NewA2APeerTrustRepository(db *sql.DB) *A2APeerTrustRepository {
	return &A2APeerTrustRepository{db: db}
}

// rowQuerier reads one row. *sql.DB and *sql.Tx satisfy it.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (r *A2APeerTrustRepository) Upsert(ctx context.Context, trust *domain.A2APeerTrust) error {
	return upsertPeerTrust(ctx, r.db, trust)
}

func upsertPeerTrust(ctx context.Context, db rowQuerier, trust *domain.A2APeerTrust) error {
	query := `
		INSERT INTO a2a_peer_trust (
			id, agent_id, peer_agent_id,
			tasks_initiated, tasks_initiated_completed, tasks_initiated_failed,
			tasks_received, tasks_received_completed, tasks_received_failed,
			success_rate, avg_response_time_ms, p95_response_time_ms,
			peer_trust_score, trust_computed_at, trust_data_points,
			first_interaction_at, last_interaction_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		ON CONFLICT (agent_id, peer_agent_id) DO UPDATE SET
			tasks_initiated = EXCLUDED.tasks_initiated,
			tasks_initiated_completed = EXCLUDED.tasks_initiated_completed,
			tasks_initiated_failed = EXCLUDED.tasks_initiated_failed,
			tasks_received = EXCLUDED.tasks_received,
			tasks_received_completed = EXCLUDED.tasks_received_completed,
			tasks_received_failed = EXCLUDED.tasks_received_failed,
			success_rate = EXCLUDED.success_rate,
			avg_response_time_ms = EXCLUDED.avg_response_time_ms,
			p95_response_time_ms = EXCLUDED.p95_response_time_ms,
			peer_trust_score = EXCLUDED.peer_trust_score,
			trust_computed_at = EXCLUDED.trust_computed_at,
			trust_data_points = EXCLUDED.trust_data_points,
			last_interaction_at = EXCLUDED.last_interaction_at,
			updated_at = EXCLUDED.updated_at
		RETURNING id, created_at, updated_at
	`

	if trust.ID == uuid.Nil {
		trust.ID = uuid.New()
	}
	now := time.Now().UTC()

	err := db.QueryRowContext(ctx, query,
		trust.ID,
		trust.AgentID,
		trust.PeerAgentID,
		trust.TasksInitiated,
		trust.TasksInitiatedCompleted,
		trust.TasksInitiatedFailed,
		trust.TasksReceived,
		trust.TasksReceivedCompleted,
		trust.TasksReceivedFailed,
		nullFloat(trust.SuccessRate),
		nullIntPtr(trust.AvgResponseTimeMs),
		nullIntPtr(trust.P95ResponseTimeMs),
		nullFloat(trust.PeerTrustScore),
		nullTime(trust.TrustComputedAt),
		trust.TrustDataPoints,
		nullTime(trust.FirstInteractionAt),
		nullTime(trust.LastInteractionAt),
		now,
		now,
	).Scan(&trust.ID, &trust.CreatedAt, &trust.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to upsert peer trust: %w", err)
	}

	return nil
}

func (r *A2APeerTrustRepository) GetByPeer(ctx context.Context, agentID, peerAgentID uuid.UUID) (*domain.A2APeerTrust, error) {
	return getPeerTrust(ctx, r.db, agentID, peerAgentID)
}

func getPeerTrust(ctx context.Context, db rowQuerier, agentID, peerAgentID uuid.UUID) (*domain.A2APeerTrust, error) {
	query := `
		SELECT
			id, agent_id, peer_agent_id,
			tasks_initiated, tasks_initiated_completed, tasks_initiated_failed,
			tasks_received, tasks_received_completed, tasks_received_failed,
			success_rate, avg_response_time_ms, p95_response_time_ms,
			peer_trust_score, trust_computed_at, trust_data_points,
			first_interaction_at, last_interaction_at, created_at, updated_at
		FROM a2a_peer_trust
		WHERE agent_id = $1 AND peer_agent_id = $2
	`
	return scanPeerTrust(db.QueryRowContext(ctx, query, agentID, peerAgentID))
}

func (r *A2APeerTrustRepository) GetByAgentID(ctx context.Context, agentID uuid.UUID) ([]*domain.A2APeerTrust, error) {
	query := `
		SELECT
			id, agent_id, peer_agent_id,
			tasks_initiated, tasks_initiated_completed, tasks_initiated_failed,
			tasks_received, tasks_received_completed, tasks_received_failed,
			success_rate, avg_response_time_ms, p95_response_time_ms,
			peer_trust_score, trust_computed_at, trust_data_points,
			first_interaction_at, last_interaction_at, created_at, updated_at
		FROM a2a_peer_trust
		WHERE agent_id = $1
		ORDER BY peer_trust_score DESC NULLS LAST
	`
	return r.queryPeerTrusts(ctx, query, agentID)
}

func (r *A2APeerTrustRepository) GetTopPeers(ctx context.Context, agentID uuid.UUID, limit int) ([]*domain.A2APeerTrust, error) {
	query := `
		SELECT
			id, agent_id, peer_agent_id,
			tasks_initiated, tasks_initiated_completed, tasks_initiated_failed,
			tasks_received, tasks_received_completed, tasks_received_failed,
			success_rate, avg_response_time_ms, p95_response_time_ms,
			peer_trust_score, trust_computed_at, trust_data_points,
			first_interaction_at, last_interaction_at, created_at, updated_at
		FROM a2a_peer_trust
		WHERE agent_id = $1 AND peer_trust_score IS NOT NULL
		ORDER BY peer_trust_score DESC
		LIMIT $2
	`
	return r.queryPeerTrusts(ctx, query, agentID, limit)
}

func (r *A2APeerTrustRepository) ComputeAveragePeerTrust(ctx context.Context, agentID uuid.UUID) (float64, error) {
	query := `
		SELECT COALESCE(AVG(peer_trust_score), 0)
		FROM a2a_peer_trust
		WHERE agent_id = $1 AND peer_trust_score IS NOT NULL
	`
	var avg float64
	err := r.db.QueryRowContext(ctx, query, agentID).Scan(&avg)
	if err != nil {
		return 0, fmt.Errorf("failed to compute average peer trust: %w", err)
	}
	return avg, nil
}

func scanPeerTrust(row *sql.Row) (*domain.A2APeerTrust, error) {
	trust := &domain.A2APeerTrust{}
	var successRate, peerTrust sql.NullFloat64
	var avgResp, p95Resp sql.NullInt32
	var trustComputed, firstInteraction, lastInteraction sql.NullTime

	err := row.Scan(
		&trust.ID,
		&trust.AgentID,
		&trust.PeerAgentID,
		&trust.TasksInitiated,
		&trust.TasksInitiatedCompleted,
		&trust.TasksInitiatedFailed,
		&trust.TasksReceived,
		&trust.TasksReceivedCompleted,
		&trust.TasksReceivedFailed,
		&successRate,
		&avgResp,
		&p95Resp,
		&peerTrust,
		&trustComputed,
		&trust.TrustDataPoints,
		&firstInteraction,
		&lastInteraction,
		&trust.CreatedAt,
		&trust.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan peer trust: %w", err)
	}

	if successRate.Valid {
		trust.SuccessRate = &successRate.Float64
	}
	if peerTrust.Valid {
		trust.PeerTrustScore = &peerTrust.Float64
	}
	if avgResp.Valid {
		v := int(avgResp.Int32)
		trust.AvgResponseTimeMs = &v
	}
	if p95Resp.Valid {
		v := int(p95Resp.Int32)
		trust.P95ResponseTimeMs = &v
	}
	if trustComputed.Valid {
		trust.TrustComputedAt = &trustComputed.Time
	}
	if firstInteraction.Valid {
		trust.FirstInteractionAt = &firstInteraction.Time
	}
	if lastInteraction.Valid {
		trust.LastInteractionAt = &lastInteraction.Time
	}

	return trust, nil
}

func (r *A2APeerTrustRepository) queryPeerTrusts(ctx context.Context, query string, args ...interface{}) ([]*domain.A2APeerTrust, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query peer trusts: %w", err)
	}
	defer rows.Close()

	trusts := make([]*domain.A2APeerTrust, 0)
	for rows.Next() {
		trust := &domain.A2APeerTrust{}
		var successRate, peerTrust sql.NullFloat64
		var avgResp, p95Resp sql.NullInt32
		var trustComputed, firstInteraction, lastInteraction sql.NullTime

		err := rows.Scan(
			&trust.ID,
			&trust.AgentID,
			&trust.PeerAgentID,
			&trust.TasksInitiated,
			&trust.TasksInitiatedCompleted,
			&trust.TasksInitiatedFailed,
			&trust.TasksReceived,
			&trust.TasksReceivedCompleted,
			&trust.TasksReceivedFailed,
			&successRate,
			&avgResp,
			&p95Resp,
			&peerTrust,
			&trustComputed,
			&trust.TrustDataPoints,
			&firstInteraction,
			&lastInteraction,
			&trust.CreatedAt,
			&trust.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan peer trust: %w", err)
		}

		if successRate.Valid {
			trust.SuccessRate = &successRate.Float64
		}
		if peerTrust.Valid {
			trust.PeerTrustScore = &peerTrust.Float64
		}
		if avgResp.Valid {
			v := int(avgResp.Int32)
			trust.AvgResponseTimeMs = &v
		}
		if p95Resp.Valid {
			v := int(p95Resp.Int32)
			trust.P95ResponseTimeMs = &v
		}
		if trustComputed.Valid {
			trust.TrustComputedAt = &trustComputed.Time
		}
		if firstInteraction.Valid {
			trust.FirstInteractionAt = &firstInteraction.Time
		}
		if lastInteraction.Valid {
			trust.LastInteractionAt = &lastInteraction.Time
		}

		trusts = append(trusts, trust)
	}
	return trusts, nil
}

// ============================================================================
// A2A Consent Repository
// ============================================================================

// A2AConsentRepository implements domain.A2AConsentRepository
type A2AConsentRepository struct {
	db *sql.DB
}

// The interface carries the org-scoping contract in its doc comments, so bind
// it to the implementation. Without this assertion nothing referenced the
// interface as a type and it had already drifted -- it declared ListByUser
// without the orgID the implementation has taken since PR #149, so a comment
// promising a required organization parameter was enforcing nothing.
var _ domain.A2AConsentRepository = (*A2AConsentRepository)(nil)

// NewA2AConsentRepository creates a new A2AConsentRepository
func NewA2AConsentRepository(db *sql.DB) *A2AConsentRepository {
	return &A2AConsentRepository{db: db}
}

func (r *A2AConsentRepository) Create(ctx context.Context, consent *domain.A2AConsentRecord) error {
	query := `
		INSERT INTO a2a_consent_records (
			id, user_id, organization_id, grantor_agent_id, recipient_agent_id,
			scope, purpose, data_types, granted_at, expires_at,
			revoked, consent_method, evidence, ip_address, user_agent,
			created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING id, created_at, updated_at
	`

	if consent.ID == uuid.Nil {
		consent.ID = uuid.New()
	}
	now := time.Now().UTC()
	if consent.GrantedAt.IsZero() {
		consent.GrantedAt = now
	}

	scopeJSON, _ := json.Marshal(consent.Scope)
	dataTypesJSON, _ := json.Marshal(consent.DataTypes)

	var ipAddr sql.NullString
	if consent.IPAddress != nil {
		ipAddr = sql.NullString{String: consent.IPAddress.String(), Valid: true}
	}

	err := r.db.QueryRowContext(ctx, query,
		consent.ID,
		consent.UserID,
		nullUUID(consent.OrganizationID),
		consent.GrantorAgentID,
		consent.RecipientAgentID,
		scopeJSON,
		consent.Purpose,
		dataTypesJSON,
		consent.GrantedAt,
		nullTime(consent.ExpiresAt),
		consent.Revoked,
		consent.ConsentMethod,
		nullString(consent.Evidence),
		ipAddr,
		nullString(consent.UserAgent),
		now,
		now,
	).Scan(&consent.ID, &consent.CreatedAt, &consent.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create consent record: %w", err)
	}

	return nil
}

func (r *A2AConsentRepository) GetByID(ctx context.Context, id uuid.UUID) (*domain.A2AConsentRecord, error) {
	query := `
		SELECT
			id, user_id, organization_id, grantor_agent_id, recipient_agent_id,
			scope, purpose, data_types, granted_at, expires_at,
			revoked, revoked_at, revoked_reason, consent_method, evidence,
			ip_address, user_agent, created_at, updated_at
		FROM a2a_consent_records
		WHERE id = $1
	`
	return r.scanConsent(r.db.QueryRowContext(ctx, query, id))
}

// CheckConsent reports whether callerOrgID holds a live consent record matching
// the given user, grantor, recipient and scope.
//
// SECURITY: callerOrgID is required. Without the organization_id predicate this
// query matched on user_id, grantor_agent_id, recipient_agent_id and scope and
// nothing else, so it answered about ANY row in the table, whatever organization
// owned it. user_id is the sharp edge there: an unvalidated VARCHAR(200) with no
// ownership relation to anything, filtered on directly, which makes the boolean
// a cross-tenant oracle. ListByUser in this same repository has carried the
// predicate since #149; this query was the outlier.
//
// Note this scopes to whatever organization_id SAYS, which is only trustworthy
// because A2AService.RecordConsent now refuses to write a record whose grantor
// the caller does not own. The two changes are one fix; neither is sufficient
// alone, and a predicate over an attacker-chosen column scopes faithfully to a
// lie.
//
// The recipient is deliberately NOT scoped to callerOrgID. A consent grant
// naming another organization's agent as recipient is the entire purpose of
// cross-agent consent, and constraining it would break the feature.
func (r *A2AConsentRepository) CheckConsent(ctx context.Context, callerOrgID uuid.UUID, userID string, grantorID, recipientID uuid.UUID, scope string) (bool, error) {
	query := `
		SELECT EXISTS(
			SELECT 1 FROM a2a_consent_records
			WHERE organization_id = $1
				AND user_id = $2
				AND grantor_agent_id = $3
				AND recipient_agent_id = $4
				AND scope @> $5::jsonb
				AND revoked = FALSE
				AND (expires_at IS NULL OR expires_at > NOW())
		)
	`

	scopeJSON, _ := json.Marshal([]string{scope})
	var exists bool
	err := r.db.QueryRowContext(ctx, query, callerOrgID, userID, grantorID, recipientID, scopeJSON).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("failed to check consent: %w", err)
	}
	return exists, nil
}

func (r *A2AConsentRepository) ListByUser(ctx context.Context, userID string, orgID uuid.UUID, includeRevoked bool) ([]*domain.A2AConsentRecord, error) {
	// SECURITY (A3c #42): scope by organization_id to prevent cross-tenant
	// userId enumeration. A caller in org A must not be able to read a
	// userId's consents from org B. NULL organization_id rows are
	// deliberately excluded — including them would reintroduce a
	// cross-tenant leak (a NULL-org row would be visible to every
	// caller). The companion fix in A2AHandler.RecordConsent now stamps
	// caller orgID on every new write, so future rows are always
	// org-scoped. Existing NULL-org rows from the pre-fix write path
	// remain dark to this query; a backfill migration (infer org from
	// grantor_agent_id → agents.organization_id) is filed as audit-doc
	// follow-up. See tenant_scope.go:41-46.
	var query string
	if includeRevoked {
		query = `
			SELECT
				id, user_id, organization_id, grantor_agent_id, recipient_agent_id,
				scope, purpose, data_types, granted_at, expires_at,
				revoked, revoked_at, revoked_reason, consent_method, evidence,
				ip_address, user_agent, created_at, updated_at
			FROM a2a_consent_records
			WHERE user_id = $1 AND organization_id = $2
			ORDER BY granted_at DESC
		`
	} else {
		query = `
			SELECT
				id, user_id, organization_id, grantor_agent_id, recipient_agent_id,
				scope, purpose, data_types, granted_at, expires_at,
				revoked, revoked_at, revoked_reason, consent_method, evidence,
				ip_address, user_agent, created_at, updated_at
			FROM a2a_consent_records
			WHERE user_id = $1 AND organization_id = $2 AND revoked = FALSE
			ORDER BY granted_at DESC
		`
	}
	return r.queryConsents(ctx, query, userID, orgID)
}

// ListAll lists consent records belonging to one organization.
//
// SECURITY: the org predicate is required, and the name is a misnomer kept
// only for continuity — this never listed "all" safely. Before this fix the
// query had no organization_id predicate at all, so GET /api/v1/a2a/consents
// returned every tenant's consent rows (user_id, purpose, data_types, both
// agent IDs, user_agent) to any authenticated caller.
//
// The COUNT is scoped too, deliberately. An unscoped count returns the global
// row total, which is a cross-tenant cardinality disclosure on its own — the
// caller learns how much consent data every other tenant holds without reading
// a single row.
//
// organization_id is the ownership column for a consent record (migration 097)
// and is NOT NULL, so the predicate excludes no legitimately-owned row.
func (r *A2AConsentRepository) ListAll(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2AConsentRecord, int, error) {
	countQuery := `SELECT COUNT(*) FROM a2a_consent_records WHERE organization_id = $1`
	var total int
	if err := r.db.QueryRowContext(ctx, countQuery, orgID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count consents: %w", err)
	}

	query := `
		SELECT
			id, user_id, organization_id, grantor_agent_id, recipient_agent_id,
			scope, purpose, data_types, granted_at, expires_at,
			revoked, revoked_at, revoked_reason, consent_method, evidence,
			ip_address, user_agent, created_at, updated_at
		FROM a2a_consent_records
		WHERE organization_id = $1
		ORDER BY granted_at DESC
		LIMIT $2 OFFSET $3
	`
	consents, err := r.queryConsents(ctx, query, orgID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	return consents, total, nil
}

func (r *A2AConsentRepository) Revoke(ctx context.Context, id uuid.UUID, reason string) error {
	query := `
		UPDATE a2a_consent_records SET
			revoked = TRUE,
			revoked_at = $1,
			revoked_reason = $2,
			updated_at = $3
		WHERE id = $4 AND revoked = FALSE
	`

	now := time.Now().UTC()
	result, err := r.db.ExecContext(ctx, query, now, reason, now, id)
	if err != nil {
		return fmt.Errorf("failed to revoke consent: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("consent not found or already revoked")
	}

	return nil
}

func (r *A2AConsentRepository) scanConsent(row *sql.Row) (*domain.A2AConsentRecord, error) {
	consent := &domain.A2AConsentRecord{}
	var orgID sql.NullString
	var scopeJSON, dataTypesJSON []byte
	var expiresAt, revokedAt sql.NullTime
	var revokedReason, evidence, ipAddress, userAgent sql.NullString

	err := row.Scan(
		&consent.ID,
		&consent.UserID,
		&orgID,
		&consent.GrantorAgentID,
		&consent.RecipientAgentID,
		&scopeJSON,
		&consent.Purpose,
		&dataTypesJSON,
		&consent.GrantedAt,
		&expiresAt,
		&consent.Revoked,
		&revokedAt,
		&revokedReason,
		&consent.ConsentMethod,
		&evidence,
		&ipAddress,
		&userAgent,
		&consent.CreatedAt,
		&consent.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan consent: %w", err)
	}

	if orgID.Valid {
		id, _ := uuid.Parse(orgID.String)
		consent.OrganizationID = &id
	}
	_ = json.Unmarshal(scopeJSON, &consent.Scope)
	_ = json.Unmarshal(dataTypesJSON, &consent.DataTypes)

	if expiresAt.Valid {
		consent.ExpiresAt = &expiresAt.Time
	}
	if revokedAt.Valid {
		consent.RevokedAt = &revokedAt.Time
	}
	consent.RevokedReason = revokedReason.String
	consent.Evidence = evidence.String
	consent.UserAgent = userAgent.String
	if ipAddress.Valid {
		consent.IPAddress = parseIP(ipAddress.String)
	}

	return consent, nil
}

func (r *A2AConsentRepository) queryConsents(ctx context.Context, query string, args ...interface{}) ([]*domain.A2AConsentRecord, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query consents: %w", err)
	}
	defer rows.Close()

	consents := make([]*domain.A2AConsentRecord, 0)
	for rows.Next() {
		consent := &domain.A2AConsentRecord{}
		var orgID sql.NullString
		var scopeJSON, dataTypesJSON []byte
		var expiresAt, revokedAt sql.NullTime
		var revokedReason, evidence, ipAddress, userAgent sql.NullString

		err := rows.Scan(
			&consent.ID,
			&consent.UserID,
			&orgID,
			&consent.GrantorAgentID,
			&consent.RecipientAgentID,
			&scopeJSON,
			&consent.Purpose,
			&dataTypesJSON,
			&consent.GrantedAt,
			&expiresAt,
			&consent.Revoked,
			&revokedAt,
			&revokedReason,
			&consent.ConsentMethod,
			&evidence,
			&ipAddress,
			&userAgent,
			&consent.CreatedAt,
			&consent.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan consent: %w", err)
		}

		if orgID.Valid {
			id, _ := uuid.Parse(orgID.String)
			consent.OrganizationID = &id
		}
		_ = json.Unmarshal(scopeJSON, &consent.Scope)
		_ = json.Unmarshal(dataTypesJSON, &consent.DataTypes)

		if expiresAt.Valid {
			consent.ExpiresAt = &expiresAt.Time
		}
		if revokedAt.Valid {
			consent.RevokedAt = &revokedAt.Time
		}
		consent.RevokedReason = revokedReason.String
		consent.Evidence = evidence.String
		consent.UserAgent = userAgent.String
		if ipAddress.Valid {
			consent.IPAddress = parseIP(ipAddress.String)
		}

		consents = append(consents, consent)
	}
	return consents, nil
}

// ============================================================================
// A2A Request Nonce Repository
// ============================================================================

// A2ARequestNonceRepository implements domain.A2ARequestNonceRepository
type A2ARequestNonceRepository struct {
	db *sql.DB
}

// NewA2ARequestNonceRepository creates a new A2ARequestNonceRepository
func NewA2ARequestNonceRepository(db *sql.DB) *A2ARequestNonceRepository {
	return &A2ARequestNonceRepository{db: db}
}

// ErrA2ANonceExists is returned by Create for a nonce that is already recorded.
var ErrA2ANonceExists = errors.New("nonce already recorded")

// Create records nonce. The nonce is the table's primary key and its only
// unique constraint, so a unique violation means the nonce is already recorded
// and is returned as ErrA2ANonceExists.
func (r *A2ARequestNonceRepository) Create(ctx context.Context, nonce *domain.A2ARequestNonce) error {
	query := `
		INSERT INTO a2a_request_nonces (nonce, agent_id, used_at, expires_at, request_hash)
		VALUES ($1, $2, $3, $4, $5)
	`

	_, err := r.db.ExecContext(ctx, query,
		nonce.Nonce,
		nonce.AgentID,
		nonce.UsedAt,
		nonce.ExpiresAt,
		nullString(nonce.RequestHash),
	)

	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			return ErrA2ANonceExists
		}
		return fmt.Errorf("failed to create nonce: %w", err)
	}

	return nil
}

// ErrA2ARequestHashVerified is returned by CreateVerified for a request hash
// that already verified for the agent.
var ErrA2ARequestHashVerified = errors.New("request hash already verified for the agent")

// CreateVerified records that the request hash of nonce verified for its
// agent, and the nonce with it, in one statement. The agent's signature
// fixes the agent and the request hash and nothing else of the request, so
// the nonce and the timestamp a caller sends with a signature can be
// anything, and the mark of a verified request is keyed on the agent and the
// hash. The mark is a second row of a2a_request_nonces whose nonce column
// holds domain.A2AVerifiedRequestMark, a value no caller's nonce can be; the
// table's primary key then lets one mark in for an agent and a hash, with no
// change to the table. The first call inserts the mark and the nonce. A later
// call with the same hash inserts neither and is answered with
// ErrA2ARequestHashVerified, whatever nonce it carries. A nonce that is
// already recorded fails the statement, which then leaves no mark either,
// and is answered with ErrA2ANonceExists.
//
// The timestamp of a request is not under the signature, so no age makes a
// mark safe to delete: its expires_at is a2aVerifiedMarkExpiry, which
// DeleteExpired never reaches, and the row goes only with its agent.
//
// nonce.RequestHash must be in one spelling; the service passes the lowercase
// hex of the decoded bytes.
func (r *A2ARequestNonceRepository) CreateVerified(ctx context.Context, nonce *domain.A2ARequestNonce) error {
	query := `
		WITH mark AS (
			INSERT INTO a2a_request_nonces (nonce, agent_id, used_at, expires_at, request_hash)
			VALUES ($6::varchar, $2::uuid, $3::timestamptz, '` + a2aVerifiedMarkExpiry + `'::timestamptz, $5::varchar)
			ON CONFLICT (nonce) DO NOTHING
			RETURNING 1
		)
		INSERT INTO a2a_request_nonces (nonce, agent_id, used_at, expires_at, request_hash)
		SELECT $1::varchar, $2::uuid, $3::timestamptz, $4::timestamptz, $5::varchar
		WHERE EXISTS (SELECT 1 FROM mark)
	`
	result, err := r.db.ExecContext(ctx, query,
		nonce.Nonce,
		nonce.AgentID,
		nonce.UsedAt,
		nonce.ExpiresAt,
		nonce.RequestHash,
		domain.A2AVerifiedRequestMark(nonce.AgentID, nonce.RequestHash),
	)
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			return ErrA2ANonceExists
		}
		return fmt.Errorf("failed to record the verified request: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to record the verified request: %w", err)
	}
	if inserted == 0 {
		return ErrA2ARequestHashVerified
	}
	return nil
}

// a2aVerifiedMarkExpiry is the expires_at of the mark of a verified request:
// a time the cleanup never reaches.
const a2aVerifiedMarkExpiry = "9999-12-31 00:00:00+00"

func (r *A2ARequestNonceRepository) Exists(ctx context.Context, nonce string) (bool, error) {
	query := `SELECT EXISTS(SELECT 1 FROM a2a_request_nonces WHERE nonce = $1)`
	var exists bool
	err := r.db.QueryRowContext(ctx, query, nonce).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("failed to check nonce: %w", err)
	}
	return exists, nil
}

// DeleteExpired deletes nonces that can no longer be replayed. A request is
// accepted while its timestamp is within skew of the server clock, so a nonce
// first used at used_at stays replayable until used_at + 2*skew. A row is
// kept until that point and expires_at + skew have both passed, which holds
// even when the nonce expiry is configured shorter than skew.
func (r *A2ARequestNonceRepository) DeleteExpired(ctx context.Context, skew time.Duration) (int, error) {
	query := `
		DELETE FROM a2a_request_nonces
		WHERE expires_at < NOW() - make_interval(secs => $1)
		  AND used_at < NOW() - make_interval(secs => $2)
	`
	result, err := r.db.ExecContext(ctx, query, skew.Seconds(), (2 * skew).Seconds())
	if err != nil {
		return 0, fmt.Errorf("failed to delete expired nonces: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("failed to count deleted nonces: %w", err)
	}
	return int(rows), nil
}

// ============================================================================
// Helper functions
// ============================================================================

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

// nullStringPtr reads a nullable column as a pointer: nil when the column is NULL.
func nullStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.String
	return &s
}

func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

func nullInt(i int) sql.NullInt32 {
	if i == 0 {
		return sql.NullInt32{}
	}
	return sql.NullInt32{Int32: int32(i), Valid: true}
}

func nullIntPtr(i *int) sql.NullInt32 {
	if i == nil {
		return sql.NullInt32{}
	}
	return sql.NullInt32{Int32: int32(*i), Valid: true}
}

func nullFloat(f *float64) sql.NullFloat64 {
	if f == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *f, Valid: true}
}

func nullJSON(j json.RawMessage) interface{} {
	if j == nil || len(j) == 0 {
		return nil
	}
	return j
}

func nullUUID(u *uuid.UUID) sql.NullString {
	if u == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: u.String(), Valid: true}
}

func parseIP(s string) net.IP {
	return net.ParseIP(s)
}

// ============================================================================
// A2A Trust Score Repository
// ============================================================================

// A2ATrustScoreRepository implements domain.A2ATrustScoreRepository
type A2ATrustScoreRepository struct {
	db *sql.DB
}

// See the note on A2AConsentRepository: the assertion is what makes the
// interface's org-scoping comment binding.
var _ domain.A2ATrustScoreRepository = (*A2ATrustScoreRepository)(nil)

// NewA2ATrustScoreRepository creates a new A2ATrustScoreRepository
func NewA2ATrustScoreRepository(db *sql.DB) *A2ATrustScoreRepository {
	return &A2ATrustScoreRepository{db: db}
}

func (r *A2ATrustScoreRepository) Upsert(ctx context.Context, score *domain.A2ATrustScore) error {
	query := `
		INSERT INTO a2a_trust_scores (
			agent_id, total_tasks_as_client, total_tasks_as_remote,
			tasks_completed, tasks_failed, tasks_cancelled,
			avg_response_time_ms, p95_response_time_ms, avg_task_duration_ms,
			a2a_trust_score, peer_trust_average, unique_peers_count,
			positive_feedback_count, negative_feedback_count,
			computed_at, data_points, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		ON CONFLICT (agent_id) DO UPDATE SET
			total_tasks_as_client = EXCLUDED.total_tasks_as_client,
			total_tasks_as_remote = EXCLUDED.total_tasks_as_remote,
			tasks_completed = EXCLUDED.tasks_completed,
			tasks_failed = EXCLUDED.tasks_failed,
			tasks_cancelled = EXCLUDED.tasks_cancelled,
			avg_response_time_ms = EXCLUDED.avg_response_time_ms,
			p95_response_time_ms = EXCLUDED.p95_response_time_ms,
			avg_task_duration_ms = EXCLUDED.avg_task_duration_ms,
			a2a_trust_score = EXCLUDED.a2a_trust_score,
			peer_trust_average = EXCLUDED.peer_trust_average,
			unique_peers_count = EXCLUDED.unique_peers_count,
			positive_feedback_count = EXCLUDED.positive_feedback_count,
			negative_feedback_count = EXCLUDED.negative_feedback_count,
			computed_at = EXCLUDED.computed_at,
			data_points = EXCLUDED.data_points,
			updated_at = EXCLUDED.updated_at
		RETURNING created_at, updated_at
	`

	now := time.Now().UTC()

	err := r.db.QueryRowContext(ctx, query,
		score.AgentID,
		score.TotalTasksAsClient,
		score.TotalTasksAsRemote,
		score.TasksCompleted,
		score.TasksFailed,
		score.TasksCancelled,
		nullIntPtr(score.AvgResponseTimeMs),
		nullIntPtr(score.P95ResponseTimeMs),
		nullIntPtr(score.AvgTaskDurationMs),
		nullFloat(score.A2ATrustScore),
		nullFloat(score.PeerTrustAverage),
		score.UniquePeersCount,
		score.PositiveFeedbackCount,
		score.NegativeFeedbackCount,
		nullTime(score.ComputedAt),
		score.DataPoints,
		now,
		now,
	).Scan(&score.CreatedAt, &score.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to upsert A2A trust score: %w", err)
	}

	return nil
}

func (r *A2ATrustScoreRepository) GetByAgentID(ctx context.Context, agentID uuid.UUID) (*domain.A2ATrustScore, error) {
	query := `
		SELECT
			agent_id, total_tasks_as_client, total_tasks_as_remote,
			tasks_completed, tasks_failed, tasks_cancelled,
			avg_response_time_ms, p95_response_time_ms, avg_task_duration_ms,
			a2a_trust_score, peer_trust_average, unique_peers_count,
			positive_feedback_count, negative_feedback_count,
			computed_at, data_points, created_at, updated_at
		FROM a2a_trust_scores
		WHERE agent_id = $1
	`

	score := &domain.A2ATrustScore{}
	var avgResp, p95Resp, avgDuration sql.NullInt32
	var a2aTrust, peerAvg sql.NullFloat64
	var computedAt sql.NullTime

	err := r.db.QueryRowContext(ctx, query, agentID).Scan(
		&score.AgentID,
		&score.TotalTasksAsClient,
		&score.TotalTasksAsRemote,
		&score.TasksCompleted,
		&score.TasksFailed,
		&score.TasksCancelled,
		&avgResp,
		&p95Resp,
		&avgDuration,
		&a2aTrust,
		&peerAvg,
		&score.UniquePeersCount,
		&score.PositiveFeedbackCount,
		&score.NegativeFeedbackCount,
		&computedAt,
		&score.DataPoints,
		&score.CreatedAt,
		&score.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get A2A trust score: %w", err)
	}

	if avgResp.Valid {
		v := int(avgResp.Int32)
		score.AvgResponseTimeMs = &v
	}
	if p95Resp.Valid {
		v := int(p95Resp.Int32)
		score.P95ResponseTimeMs = &v
	}
	if avgDuration.Valid {
		v := int(avgDuration.Int32)
		score.AvgTaskDurationMs = &v
	}
	if a2aTrust.Valid {
		score.A2ATrustScore = &a2aTrust.Float64
	}
	if peerAvg.Valid {
		score.PeerTrustAverage = &peerAvg.Float64
	}
	if computedAt.Valid {
		score.ComputedAt = &computedAt.Time
	}

	return score, nil
}

// ListAll lists A2A trust scores for agents belonging to one organization.
//
// SECURITY: a2a_trust_scores carries no organization_id of its own — it is
// keyed on agent_id — so the tenant boundary is reached by joining agents and
// filtering on agents.organization_id. Before this fix the query had no
// predicate, so GET /api/v1/a2a/trust-scores returned every tenant's agent IDs
// and behavioural metrics to any authenticated caller.
//
// The COUNT is scoped for the same reason as in A2AConsentRepository.ListAll:
// an unscoped total is a cross-tenant cardinality disclosure by itself.
func (r *A2ATrustScoreRepository) ListAll(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2ATrustScore, int, error) {
	countQuery := `
		SELECT COUNT(*)
		FROM a2a_trust_scores ts
		JOIN agents a ON a.id = ts.agent_id
		WHERE a.organization_id = $1
	`
	var total int
	if err := r.db.QueryRowContext(ctx, countQuery, orgID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count trust scores: %w", err)
	}

	query := `
		SELECT
			ts.agent_id, ts.total_tasks_as_client, ts.total_tasks_as_remote,
			ts.tasks_completed, ts.tasks_failed, ts.tasks_cancelled,
			ts.avg_response_time_ms, ts.p95_response_time_ms, ts.avg_task_duration_ms,
			ts.a2a_trust_score, ts.peer_trust_average, ts.unique_peers_count,
			ts.positive_feedback_count, ts.negative_feedback_count,
			ts.computed_at, ts.data_points, ts.created_at, ts.updated_at
		FROM a2a_trust_scores ts
		JOIN agents a ON a.id = ts.agent_id
		WHERE a.organization_id = $1
		ORDER BY ts.a2a_trust_score DESC NULLS LAST
		LIMIT $2 OFFSET $3
	`

	rows, err := r.db.QueryContext(ctx, query, orgID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list trust scores: %w", err)
	}
	defer rows.Close()

	scores := make([]*domain.A2ATrustScore, 0)
	for rows.Next() {
		score := &domain.A2ATrustScore{}
		var avgResp, p95Resp, avgDuration sql.NullInt32
		var a2aTrust, peerAvg sql.NullFloat64
		var computedAt sql.NullTime

		err := rows.Scan(
			&score.AgentID,
			&score.TotalTasksAsClient,
			&score.TotalTasksAsRemote,
			&score.TasksCompleted,
			&score.TasksFailed,
			&score.TasksCancelled,
			&avgResp,
			&p95Resp,
			&avgDuration,
			&a2aTrust,
			&peerAvg,
			&score.UniquePeersCount,
			&score.PositiveFeedbackCount,
			&score.NegativeFeedbackCount,
			&computedAt,
			&score.DataPoints,
			&score.CreatedAt,
			&score.UpdatedAt,
		)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan trust score: %w", err)
		}

		if avgResp.Valid {
			v := int(avgResp.Int32)
			score.AvgResponseTimeMs = &v
		}
		if p95Resp.Valid {
			v := int(p95Resp.Int32)
			score.P95ResponseTimeMs = &v
		}
		if avgDuration.Valid {
			v := int(avgDuration.Int32)
			score.AvgTaskDurationMs = &v
		}
		if a2aTrust.Valid {
			score.A2ATrustScore = &a2aTrust.Float64
		}
		if peerAvg.Valid {
			score.PeerTrustAverage = &peerAvg.Float64
		}
		if computedAt.Valid {
			score.ComputedAt = &computedAt.Time
		}

		scores = append(scores, score)
	}

	return scores, total, nil
}

func (r *A2ATrustScoreRepository) UpdatePerformanceMetrics(ctx context.Context, agentID uuid.UUID, responseTimeMs, durationMs int) error {
	query := `
		UPDATE a2a_trust_scores SET
			avg_response_time_ms = COALESCE(
				(COALESCE(avg_response_time_ms, 0) * data_points + $2) / (data_points + 1),
				$2
			),
			avg_task_duration_ms = COALESCE(
				(COALESCE(avg_task_duration_ms, 0) * data_points + $3) / (data_points + 1),
				$3
			),
			updated_at = $4
		WHERE agent_id = $1
	`

	_, err := r.db.ExecContext(ctx, query, agentID, responseTimeMs, durationMs, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("failed to update performance metrics: %w", err)
	}
	return nil
}

// ============================================================================
// A2A Policy Repository
// ============================================================================

// A2APolicyRepository implements domain.A2APolicyRepository
type A2APolicyRepository struct {
	db *sql.DB
}

// NewA2APolicyRepository creates a new A2APolicyRepository
func NewA2APolicyRepository(db *sql.DB) *A2APolicyRepository {
	return &A2APolicyRepository{db: db}
}

func (r *A2APolicyRepository) Create(ctx context.Context, policy *domain.A2APolicy) error {
	query := `
		INSERT INTO a2a_policies (
			id, organization_id, name, description, policy_yaml,
			applies_to_agents, applies_to_skills, is_active, priority,
			created_by, updated_by, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id, created_at, updated_at
	`

	if policy.ID == uuid.Nil {
		policy.ID = uuid.New()
	}
	now := time.Now().UTC()

	agentsJSON, _ := json.Marshal(policy.AppliesToAgents)
	skillsJSON, _ := json.Marshal(policy.AppliesToSkills)

	err := r.db.QueryRowContext(ctx, query,
		policy.ID,
		nullUUID(policy.OrganizationID),
		policy.Name,
		policy.Description,
		policy.PolicyYAML,
		agentsJSON,
		skillsJSON,
		policy.IsActive,
		policy.Priority,
		nullUUID(policy.CreatedBy),
		nullUUID(policy.UpdatedBy),
		now,
		now,
	).Scan(&policy.ID, &policy.CreatedAt, &policy.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create A2A policy: %w", err)
	}

	return nil
}

func (r *A2APolicyRepository) GetByID(ctx context.Context, id uuid.UUID) (*domain.A2APolicy, error) {
	query := `
		SELECT
			id, organization_id, name, description, policy_yaml,
			applies_to_agents, applies_to_skills, is_active, priority,
			created_by, updated_by, created_at, updated_at
		FROM a2a_policies
		WHERE id = $1
	`

	policy := &domain.A2APolicy{}
	var orgID, createdBy, updatedBy sql.NullString
	var agentsJSON, skillsJSON []byte

	err := r.db.QueryRowContext(ctx, query, id).Scan(
		&policy.ID,
		&orgID,
		&policy.Name,
		&policy.Description,
		&policy.PolicyYAML,
		&agentsJSON,
		&skillsJSON,
		&policy.IsActive,
		&policy.Priority,
		&createdBy,
		&updatedBy,
		&policy.CreatedAt,
		&policy.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get A2A policy: %w", err)
	}

	if orgID.Valid {
		id, _ := uuid.Parse(orgID.String)
		policy.OrganizationID = &id
	}
	if createdBy.Valid {
		id, _ := uuid.Parse(createdBy.String)
		policy.CreatedBy = &id
	}
	if updatedBy.Valid {
		id, _ := uuid.Parse(updatedBy.String)
		policy.UpdatedBy = &id
	}
	_ = json.Unmarshal(agentsJSON, &policy.AppliesToAgents)
	_ = json.Unmarshal(skillsJSON, &policy.AppliesToSkills)

	return policy, nil
}

func (r *A2APolicyRepository) GetByOrganization(ctx context.Context, orgID uuid.UUID) ([]*domain.A2APolicy, error) {
	query := `
		SELECT
			id, organization_id, name, description, policy_yaml,
			applies_to_agents, applies_to_skills, is_active, priority,
			created_by, updated_by, created_at, updated_at
		FROM a2a_policies
		WHERE organization_id = $1
		ORDER BY priority, name
	`
	return r.queryPolicies(ctx, query, orgID)
}

func (r *A2APolicyRepository) GetActivePolicies(ctx context.Context, orgID uuid.UUID) ([]*domain.A2APolicy, error) {
	query := `
		SELECT
			id, organization_id, name, description, policy_yaml,
			applies_to_agents, applies_to_skills, is_active, priority,
			created_by, updated_by, created_at, updated_at
		FROM a2a_policies
		WHERE organization_id = $1 AND is_active = TRUE
		ORDER BY priority, name
	`
	return r.queryPolicies(ctx, query, orgID)
}

func (r *A2APolicyRepository) Update(ctx context.Context, policy *domain.A2APolicy) error {
	query := `
		UPDATE a2a_policies SET
			name = $1,
			description = $2,
			policy_yaml = $3,
			applies_to_agents = $4,
			applies_to_skills = $5,
			is_active = $6,
			priority = $7,
			updated_by = $8,
			updated_at = $9
		WHERE id = $10
		RETURNING updated_at
	`

	agentsJSON, _ := json.Marshal(policy.AppliesToAgents)
	skillsJSON, _ := json.Marshal(policy.AppliesToSkills)

	err := r.db.QueryRowContext(ctx, query,
		policy.Name,
		policy.Description,
		policy.PolicyYAML,
		agentsJSON,
		skillsJSON,
		policy.IsActive,
		policy.Priority,
		nullUUID(policy.UpdatedBy),
		time.Now().UTC(),
		policy.ID,
	).Scan(&policy.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to update A2A policy: %w", err)
	}

	return nil
}

func (r *A2APolicyRepository) Delete(ctx context.Context, id uuid.UUID) error {
	query := `DELETE FROM a2a_policies WHERE id = $1`
	result, err := r.db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to delete A2A policy: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("A2A policy not found")
	}
	return nil
}

func (r *A2APolicyRepository) queryPolicies(ctx context.Context, query string, args ...interface{}) ([]*domain.A2APolicy, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query policies: %w", err)
	}
	defer rows.Close()

	policies := make([]*domain.A2APolicy, 0)
	for rows.Next() {
		policy := &domain.A2APolicy{}
		var orgID, createdBy, updatedBy sql.NullString
		var agentsJSON, skillsJSON []byte

		err := rows.Scan(
			&policy.ID,
			&orgID,
			&policy.Name,
			&policy.Description,
			&policy.PolicyYAML,
			&agentsJSON,
			&skillsJSON,
			&policy.IsActive,
			&policy.Priority,
			&createdBy,
			&updatedBy,
			&policy.CreatedAt,
			&policy.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan policy: %w", err)
		}

		if orgID.Valid {
			id, _ := uuid.Parse(orgID.String)
			policy.OrganizationID = &id
		}
		if createdBy.Valid {
			id, _ := uuid.Parse(createdBy.String)
			policy.CreatedBy = &id
		}
		if updatedBy.Valid {
			id, _ := uuid.Parse(updatedBy.String)
			policy.UpdatedBy = &id
		}
		_ = json.Unmarshal(agentsJSON, &policy.AppliesToAgents)
		_ = json.Unmarshal(skillsJSON, &policy.AppliesToSkills)

		policies = append(policies, policy)
	}
	return policies, nil
}

// ============================================================================
// A2A Agent Attestation Repository
// ============================================================================

// A2AAgentAttestationRepository handles agent attestation storage
type A2AAgentAttestationRepository struct {
	db *sql.DB
}

// NewA2AAgentAttestationRepository creates a new attestation repository
func NewA2AAgentAttestationRepository(db *sql.DB) *A2AAgentAttestationRepository {
	return &A2AAgentAttestationRepository{db: db}
}

func (r *A2AAgentAttestationRepository) Create(ctx context.Context, att *domain.A2AAgentAttestation) error {
	query := `
		INSERT INTO a2a_agent_attestations (
			id, attesting_agent_id, attested_agent_id, skill_id, task_id,
			task_completed, response_time_ms, quality_score,
			attestation_signature, challenge, attester_trust_score,
			verified_at, expires_at, is_valid, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	`

	if att.ID == uuid.Nil {
		att.ID = uuid.New()
	}
	now := time.Now().UTC()
	att.CreatedAt = now
	att.VerifiedAt = now
	att.IsValid = true

	var qualityScorePtr, attesterTrustPtr *float64
	if att.QualityScore != 0 {
		qualityScorePtr = &att.QualityScore
	}
	if att.AttesterTrustScore != 0 {
		attesterTrustPtr = &att.AttesterTrustScore
	}

	_, err := r.db.ExecContext(ctx, query,
		att.ID,
		att.AttestingAgentID,
		att.AttestedAgentID,
		nullString(att.SkillID),
		nullUUID(att.TaskID),
		att.TaskCompleted,
		nullInt(att.ResponseTimeMs),
		nullFloat(qualityScorePtr),
		att.AttestationSignature,
		nullString(att.Challenge),
		nullFloat(attesterTrustPtr),
		att.VerifiedAt,
		att.ExpiresAt,
		att.IsValid,
		att.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to create attestation: %w", err)
	}
	return nil
}

func (r *A2AAgentAttestationRepository) GetByID(ctx context.Context, id uuid.UUID) (*domain.A2AAgentAttestation, error) {
	query := `
		SELECT id, attesting_agent_id, attested_agent_id, skill_id, task_id,
			task_completed, response_time_ms, quality_score,
			attestation_signature, challenge, attester_trust_score,
			verified_at, expires_at, is_valid, revoked_at, revoked_reason, created_at
		FROM a2a_agent_attestations
		WHERE id = $1
	`

	att := &domain.A2AAgentAttestation{}
	var skillID, challenge, revokedReason sql.NullString
	var taskID sql.NullString
	var responseTimeMs sql.NullInt64
	var qualityScore, attesterTrustScore sql.NullFloat64
	var revokedAt sql.NullTime

	err := r.db.QueryRowContext(ctx, query, id).Scan(
		&att.ID,
		&att.AttestingAgentID,
		&att.AttestedAgentID,
		&skillID,
		&taskID,
		&att.TaskCompleted,
		&responseTimeMs,
		&qualityScore,
		&att.AttestationSignature,
		&challenge,
		&attesterTrustScore,
		&att.VerifiedAt,
		&att.ExpiresAt,
		&att.IsValid,
		&revokedAt,
		&revokedReason,
		&att.CreatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get attestation: %w", err)
	}

	if skillID.Valid {
		att.SkillID = skillID.String
	}
	if taskID.Valid {
		id, _ := uuid.Parse(taskID.String)
		att.TaskID = &id
	}
	if responseTimeMs.Valid {
		att.ResponseTimeMs = int(responseTimeMs.Int64)
	}
	if qualityScore.Valid {
		att.QualityScore = qualityScore.Float64
	}
	if challenge.Valid {
		att.Challenge = challenge.String
	}
	if attesterTrustScore.Valid {
		att.AttesterTrustScore = attesterTrustScore.Float64
	}
	if revokedAt.Valid {
		att.RevokedAt = &revokedAt.Time
	}
	if revokedReason.Valid {
		att.RevokedReason = revokedReason.String
	}

	return att, nil
}

func (r *A2AAgentAttestationRepository) GetByAttestedAgent(ctx context.Context, agentID uuid.UUID, skillID string) ([]*domain.A2AAgentAttestation, error) {
	query := `
		SELECT id, attesting_agent_id, attested_agent_id, skill_id, task_id,
			task_completed, response_time_ms, quality_score,
			attestation_signature, challenge, attester_trust_score,
			verified_at, expires_at, is_valid, revoked_at, revoked_reason, created_at
		FROM a2a_agent_attestations
		WHERE attested_agent_id = $1 AND is_valid = TRUE AND expires_at > NOW()
	`
	args := []interface{}{agentID}
	if skillID != "" {
		query += " AND skill_id = $2"
		args = append(args, skillID)
	}
	query += " ORDER BY created_at DESC"

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to get attestations: %w", err)
	}
	defer rows.Close()

	attestations := make([]*domain.A2AAgentAttestation, 0)
	for rows.Next() {
		att := &domain.A2AAgentAttestation{}
		var sID, ch, rr sql.NullString
		var tID sql.NullString
		var rtMs sql.NullInt64
		var qs, ats sql.NullFloat64
		var ra sql.NullTime

		err := rows.Scan(
			&att.ID, &att.AttestingAgentID, &att.AttestedAgentID, &sID, &tID,
			&att.TaskCompleted, &rtMs, &qs, &att.AttestationSignature, &ch, &ats,
			&att.VerifiedAt, &att.ExpiresAt, &att.IsValid, &ra, &rr, &att.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan attestation: %w", err)
		}
		if sID.Valid {
			att.SkillID = sID.String
		}
		if tID.Valid {
			id, _ := uuid.Parse(tID.String)
			att.TaskID = &id
		}
		if rtMs.Valid {
			att.ResponseTimeMs = int(rtMs.Int64)
		}
		if qs.Valid {
			att.QualityScore = qs.Float64
		}
		if ch.Valid {
			att.Challenge = ch.String
		}
		if ats.Valid {
			att.AttesterTrustScore = ats.Float64
		}
		if ra.Valid {
			att.RevokedAt = &ra.Time
		}
		if rr.Valid {
			att.RevokedReason = rr.String
		}
		attestations = append(attestations, att)
	}
	return attestations, nil
}

// CountUniqueAttesters counts the agents whose valid attestations of the agent (or of one
// of its skills) count toward skill consensus. Only an attesting agent in good standing is
// counted: one whose status permits authentication (domain.AgentStatusPermitsAuth). The
// statuses are passed as a parameter from domain.AgentStatusNamesPermittingAuth.
func (r *A2AAgentAttestationRepository) CountUniqueAttesters(ctx context.Context, agentID uuid.UUID, skillID string) (int, error) {
	query := `
		SELECT COUNT(DISTINCT att.attesting_agent_id)
		FROM a2a_agent_attestations att
		JOIN agents a ON a.id = att.attesting_agent_id
		WHERE att.attested_agent_id = $1 AND att.is_valid = TRUE AND att.expires_at > NOW()
			AND a.status = ANY($2)
	`
	args := []interface{}{agentID, pq.Array(domain.AgentStatusNamesPermittingAuth())}
	if skillID != "" {
		query += " AND att.skill_id = $3"
		args = append(args, skillID)
	}

	var count int
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count attesters: %w", err)
	}
	return count, nil
}

// CountUniqueOwners counts the organizations of the agents CountUniqueAttesters counts.
func (r *A2AAgentAttestationRepository) CountUniqueOwners(ctx context.Context, agentID uuid.UUID, skillID string) (int, error) {
	query := `
		SELECT COUNT(DISTINCT a.organization_id)
		FROM a2a_agent_attestations att
		JOIN agents a ON a.id = att.attesting_agent_id
		WHERE att.attested_agent_id = $1 AND att.is_valid = TRUE AND att.expires_at > NOW()
			AND a.status = ANY($2)
	`
	args := []interface{}{agentID, pq.Array(domain.AgentStatusNamesPermittingAuth())}
	if skillID != "" {
		query += " AND att.skill_id = $3"
		args = append(args, skillID)
	}

	var count int
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count owners: %w", err)
	}
	return count, nil
}

func (r *A2AAgentAttestationRepository) Revoke(ctx context.Context, id uuid.UUID, reason string) error {
	query := `UPDATE a2a_agent_attestations SET is_valid = FALSE, revoked_at = NOW(), revoked_reason = $2 WHERE id = $1`
	_, err := r.db.ExecContext(ctx, query, id, reason)
	return err
}

func (r *A2AAgentAttestationRepository) DeleteExpired(ctx context.Context) (int, error) {
	result, err := r.db.ExecContext(ctx, `DELETE FROM a2a_agent_attestations WHERE expires_at < NOW()`)
	if err != nil {
		return 0, err
	}
	count, _ := result.RowsAffected()
	return int(count), nil
}

// ============================================================================
// A2A Security Settings Repository
// ============================================================================

type A2ASecuritySettingsRepository struct {
	db *sql.DB
}

func NewA2ASecuritySettingsRepository(db *sql.DB) *A2ASecuritySettingsRepository {
	return &A2ASecuritySettingsRepository{db: db}
}

func (r *A2ASecuritySettingsRepository) Create(ctx context.Context, s *domain.A2ASecuritySettings) error {
	allowedJSON, _ := json.Marshal(s.AllowedAgentIDs)
	blockedJSON, _ := json.Marshal(s.BlockedAgentIDs)

	query := `INSERT INTO a2a_security_settings (
		id, organization_id, enforcement_mode, require_verified_skills,
		min_trust_score, min_attestation_count, require_request_signing,
		require_nonce_validation, nonce_validity_seconds, allowed_agent_ids,
		blocked_agent_ids, max_requests_per_minute, max_requests_per_hour,
		created_by, updated_by, created_at, updated_at
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`

	_, err := r.db.ExecContext(ctx, query,
		s.ID, s.OrganizationID, s.EnforcementMode, s.RequireVerifiedSkills,
		s.MinTrustScore, s.MinAttestationCount, s.RequireRequestSigning,
		s.RequireNonceValidation, s.NonceValiditySeconds, allowedJSON,
		blockedJSON, s.MaxRequestsPerMinute, s.MaxRequestsPerHour,
		s.CreatedBy, s.UpdatedBy, s.CreatedAt, s.UpdatedAt)
	return err
}

func (r *A2ASecuritySettingsRepository) GetByOrganization(ctx context.Context, orgID uuid.UUID) (*domain.A2ASecuritySettings, error) {
	query := `SELECT id, organization_id, enforcement_mode, require_verified_skills,
		min_trust_score, min_attestation_count, require_request_signing,
		require_nonce_validation, nonce_validity_seconds, allowed_agent_ids,
		blocked_agent_ids, max_requests_per_minute, max_requests_per_hour,
		created_by, updated_by, created_at, updated_at
		FROM a2a_security_settings WHERE organization_id = $1`

	s := &domain.A2ASecuritySettings{}
	var allowedJSON, blockedJSON []byte
	var createdBy, updatedBy sql.NullString

	err := r.db.QueryRowContext(ctx, query, orgID).Scan(
		&s.ID, &s.OrganizationID, &s.EnforcementMode, &s.RequireVerifiedSkills,
		&s.MinTrustScore, &s.MinAttestationCount, &s.RequireRequestSigning,
		&s.RequireNonceValidation, &s.NonceValiditySeconds, &allowedJSON,
		&blockedJSON, &s.MaxRequestsPerMinute, &s.MaxRequestsPerHour,
		&createdBy, &updatedBy, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}

	json.Unmarshal(allowedJSON, &s.AllowedAgentIDs)
	json.Unmarshal(blockedJSON, &s.BlockedAgentIDs)
	if createdBy.Valid {
		id, _ := uuid.Parse(createdBy.String)
		s.CreatedBy = &id
	}
	if updatedBy.Valid {
		id, _ := uuid.Parse(updatedBy.String)
		s.UpdatedBy = &id
	}
	return s, nil
}

func (r *A2ASecuritySettingsRepository) Update(ctx context.Context, s *domain.A2ASecuritySettings) error {
	allowedJSON, _ := json.Marshal(s.AllowedAgentIDs)
	blockedJSON, _ := json.Marshal(s.BlockedAgentIDs)

	query := `UPDATE a2a_security_settings SET
		enforcement_mode = $1, require_verified_skills = $2, min_trust_score = $3,
		min_attestation_count = $4, require_request_signing = $5,
		require_nonce_validation = $6, nonce_validity_seconds = $7,
		allowed_agent_ids = $8, blocked_agent_ids = $9,
		max_requests_per_minute = $10, max_requests_per_hour = $11,
		updated_by = $12, updated_at = NOW()
		WHERE organization_id = $13`

	_, err := r.db.ExecContext(ctx, query,
		s.EnforcementMode, s.RequireVerifiedSkills, s.MinTrustScore,
		s.MinAttestationCount, s.RequireRequestSigning,
		s.RequireNonceValidation, s.NonceValiditySeconds,
		allowedJSON, blockedJSON,
		s.MaxRequestsPerMinute, s.MaxRequestsPerHour,
		s.UpdatedBy, s.OrganizationID)
	return err
}

func (r *A2ASecuritySettingsRepository) Delete(ctx context.Context, orgID uuid.UUID) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM a2a_security_settings WHERE organization_id = $1`, orgID)
	return err
}

// ============================================================================
// A2A Security Violations Repository
// ============================================================================

type A2ASecurityViolationRepository struct {
	db *sql.DB
}

func NewA2ASecurityViolationRepository(db *sql.DB) *A2ASecurityViolationRepository {
	return &A2ASecurityViolationRepository{db: db}
}

func (r *A2ASecurityViolationRepository) Create(ctx context.Context, v *domain.A2ASecurityViolation) error {
	detailsJSON, _ := json.Marshal(v.ViolationDetails)

	query := `INSERT INTO a2a_security_violations (
		id, organization_id, requesting_agent_id, target_agent_id, skill_id,
		task_id, violation_type, violation_details, policy_id, action_taken,
		request_signature, request_nonce, request_timestamp, created_at
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`

	_, err := r.db.ExecContext(ctx, query,
		v.ID, v.OrganizationID, v.RequestingAgentID, v.TargetAgentID, v.SkillID,
		v.TaskID, v.ViolationType, detailsJSON, v.PolicyID, v.ActionTaken,
		v.RequestSignature, v.RequestNonce, v.RequestTimestamp, v.CreatedAt)
	return err
}

func (r *A2ASecurityViolationRepository) GetByOrganization(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2ASecurityViolation, error) {
	query := `SELECT id, organization_id, requesting_agent_id, target_agent_id, skill_id,
		task_id, violation_type, violation_details, policy_id, action_taken,
		request_signature, request_nonce, request_timestamp, created_at
		FROM a2a_security_violations WHERE organization_id = $1
		ORDER BY created_at DESC LIMIT $2 OFFSET $3`

	return r.queryViolations(ctx, query, orgID, limit, offset)
}

func (r *A2ASecurityViolationRepository) GetByAgent(ctx context.Context, agentID uuid.UUID, limit, offset int) ([]*domain.A2ASecurityViolation, error) {
	query := `SELECT id, organization_id, requesting_agent_id, target_agent_id, skill_id,
		task_id, violation_type, violation_details, policy_id, action_taken,
		request_signature, request_nonce, request_timestamp, created_at
		FROM a2a_security_violations WHERE requesting_agent_id = $1
		ORDER BY created_at DESC LIMIT $2 OFFSET $3`

	return r.queryViolations(ctx, query, agentID, limit, offset)
}

func (r *A2ASecurityViolationRepository) GetByType(ctx context.Context, orgID uuid.UUID, violationType domain.A2AViolationType, limit, offset int) ([]*domain.A2ASecurityViolation, error) {
	query := `SELECT id, organization_id, requesting_agent_id, target_agent_id, skill_id,
		task_id, violation_type, violation_details, policy_id, action_taken,
		request_signature, request_nonce, request_timestamp, created_at
		FROM a2a_security_violations WHERE organization_id = $1 AND violation_type = $2
		ORDER BY created_at DESC LIMIT $3 OFFSET $4`

	rows, err := r.db.QueryContext(ctx, query, orgID, violationType, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanViolations(rows)
}

func (r *A2ASecurityViolationRepository) queryViolations(ctx context.Context, query string, args ...interface{}) ([]*domain.A2ASecurityViolation, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanViolations(rows)
}

func (r *A2ASecurityViolationRepository) scanViolations(rows *sql.Rows) ([]*domain.A2ASecurityViolation, error) {
	list := make([]*domain.A2ASecurityViolation, 0)
	for rows.Next() {
		v := &domain.A2ASecurityViolation{}
		detailsJSON := make([]byte, 0)
		var reqAgentID, targetAgentID, taskID, policyID sql.NullString
		var reqSig, reqNonce sql.NullString
		var reqTimestamp sql.NullTime

		err := rows.Scan(&v.ID, &v.OrganizationID, &reqAgentID, &targetAgentID, &v.SkillID,
			&taskID, &v.ViolationType, &detailsJSON, &policyID, &v.ActionTaken,
			&reqSig, &reqNonce, &reqTimestamp, &v.CreatedAt)
		if err != nil {
			return nil, err
		}

		json.Unmarshal(detailsJSON, &v.ViolationDetails)
		if reqAgentID.Valid {
			id, _ := uuid.Parse(reqAgentID.String)
			v.RequestingAgentID = &id
		}
		if targetAgentID.Valid {
			id, _ := uuid.Parse(targetAgentID.String)
			v.TargetAgentID = &id
		}
		if taskID.Valid {
			id, _ := uuid.Parse(taskID.String)
			v.TaskID = &id
		}
		if policyID.Valid {
			id, _ := uuid.Parse(policyID.String)
			v.PolicyID = &id
		}
		if reqSig.Valid {
			v.RequestSignature = reqSig.String
		}
		if reqNonce.Valid {
			v.RequestNonce = reqNonce.String
		}
		if reqTimestamp.Valid {
			v.RequestTimestamp = &reqTimestamp.Time
		}
		list = append(list, v)
	}
	return list, nil
}

func (r *A2ASecurityViolationRepository) CountByOrganization(ctx context.Context, orgID uuid.UUID, since time.Time) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM a2a_security_violations WHERE organization_id = $1 AND created_at >= $2`,
		orgID, since).Scan(&count)
	return count, err
}

func (r *A2ASecurityViolationRepository) CountByType(ctx context.Context, orgID uuid.UUID, violationType domain.A2AViolationType, since time.Time) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM a2a_security_violations WHERE organization_id = $1 AND violation_type = $2 AND created_at >= $3`,
		orgID, violationType, since).Scan(&count)
	return count, err
}
