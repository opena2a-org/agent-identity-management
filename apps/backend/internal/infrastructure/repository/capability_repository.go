package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// CapabilityRepositoryPostgres implements CapabilityRepository using PostgreSQL
type CapabilityRepositoryPostgres struct {
	db *sqlx.DB
}

// NewCapabilityRepository creates a new capability repository
func NewCapabilityRepository(db *sqlx.DB) *CapabilityRepositoryPostgres {
	return &CapabilityRepositoryPostgres{db: db}
}

// CreateCapability creates a new agent capability
func (r *CapabilityRepositoryPostgres) CreateCapability(capability *domain.AgentCapability) error {
	return insertCapability(context.Background(), r.db, capability)
}

// CreateCapabilityTx runs the statement of CreateCapability in tx.
func CreateCapabilityTx(ctx context.Context, tx *sql.Tx, capability *domain.AgentCapability) error {
	return insertCapability(ctx, tx, capability)
}

// execer runs one statement. *sql.Tx and *sqlx.DB satisfy it.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertCapability(ctx context.Context, db execer, capability *domain.AgentCapability) error {
	scopeJSON, _ := json.Marshal(capability.CapabilityScope)

	query := `
		INSERT INTO agent_capabilities (
			id, agent_id, capability_type, capability_scope, execution_mode, granted_by, granted_at, created_at, updated_at, honeytoken
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`

	capability.ID = uuid.New()
	capability.CreatedAt = time.Now()
	capability.UpdatedAt = time.Now()
	if capability.ExecutionMode == "" {
		capability.ExecutionMode = domain.ExecutionModeAuto
	}

	_, err := db.ExecContext(ctx, query,
		capability.ID,
		capability.AgentID,
		capability.CapabilityType,
		scopeJSON,
		capability.ExecutionMode,
		userRefPtr(capability.GrantedBy),
		capability.GrantedAt,
		capability.CreatedAt,
		capability.UpdatedAt,
		capability.Honeytoken,
	)

	return err
}

// GetCapabilityByID retrieves a capability by ID
func (r *CapabilityRepositoryPostgres) GetCapabilityByID(id uuid.UUID) (*domain.AgentCapability, error) {
	query := `
		SELECT id, agent_id, capability_type, capability_scope, execution_mode, granted_by, granted_at, revoked_at, created_at, updated_at, honeytoken
		FROM agent_capabilities
		WHERE id = $1
	`

	var capability domain.AgentCapability
	scopeJSON := make([]byte, 0)
	var grantedBy uuid.NullUUID
	var revokedAt sql.NullTime

	err := r.db.QueryRow(query, id).Scan(
		&capability.ID,
		&capability.AgentID,
		&capability.CapabilityType,
		&scopeJSON,
		&capability.ExecutionMode,
		&grantedBy,
		&capability.GrantedAt,
		&revokedAt,
		&capability.CreatedAt,
		&capability.UpdatedAt,
		&capability.Honeytoken,
	)

	if err != nil {
		return nil, err
	}

	if grantedBy.Valid {
		capability.GrantedBy = &grantedBy.UUID
	}
	if revokedAt.Valid {
		capability.RevokedAt = &revokedAt.Time
	}
	if len(scopeJSON) > 0 {
		json.Unmarshal(scopeJSON, &capability.CapabilityScope)
	}

	return &capability, nil
}

// GetCapabilitiesByAgentID retrieves all capabilities for an agent
func (r *CapabilityRepositoryPostgres) GetCapabilitiesByAgentID(agentID uuid.UUID) ([]*domain.AgentCapability, error) {
	query := `
		SELECT id, agent_id, capability_type, capability_scope, execution_mode, granted_by, granted_at, revoked_at, created_at, updated_at, honeytoken
		FROM agent_capabilities
		WHERE agent_id = $1
		ORDER BY created_at DESC
	`

	rows, err := r.db.Query(query, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	capabilities := make([]*domain.AgentCapability, 0)
	for rows.Next() {
		var capability domain.AgentCapability
		scopeJSON := make([]byte, 0)
		var grantedBy uuid.NullUUID
		var revokedAt sql.NullTime

		err := rows.Scan(
			&capability.ID,
			&capability.AgentID,
			&capability.CapabilityType,
			&scopeJSON,
			&capability.ExecutionMode,
			&grantedBy,
			&capability.GrantedAt,
			&revokedAt,
			&capability.CreatedAt,
			&capability.UpdatedAt,
			&capability.Honeytoken,
		)

		if err != nil {
			return nil, err
		}

		if grantedBy.Valid {
			capability.GrantedBy = &grantedBy.UUID
		}
		if revokedAt.Valid {
			capability.RevokedAt = &revokedAt.Time
		}
		if len(scopeJSON) > 0 {
			json.Unmarshal(scopeJSON, &capability.CapabilityScope)
		}

		capabilities = append(capabilities, &capability)
	}

	return capabilities, nil
}

// GetActiveCapabilitiesByAgentID retrieves only non-revoked capabilities
func (r *CapabilityRepositoryPostgres) GetActiveCapabilitiesByAgentID(agentID uuid.UUID) ([]*domain.AgentCapability, error) {
	query := `
		SELECT id, agent_id, capability_type, capability_scope, execution_mode, granted_by, granted_at, revoked_at, created_at, updated_at, honeytoken
		FROM agent_capabilities
		WHERE agent_id = $1 AND revoked_at IS NULL
		ORDER BY created_at DESC
	`

	rows, err := r.db.Query(query, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	capabilities := make([]*domain.AgentCapability, 0)
	for rows.Next() {
		var capability domain.AgentCapability
		scopeJSON := make([]byte, 0)
		var grantedBy uuid.NullUUID
		var revokedAt sql.NullTime

		err := rows.Scan(
			&capability.ID,
			&capability.AgentID,
			&capability.CapabilityType,
			&scopeJSON,
			&capability.ExecutionMode,
			&grantedBy,
			&capability.GrantedAt,
			&revokedAt,
			&capability.CreatedAt,
			&capability.UpdatedAt,
			&capability.Honeytoken,
		)

		if err != nil {
			return nil, err
		}

		if grantedBy.Valid {
			capability.GrantedBy = &grantedBy.UUID
		}
		if revokedAt.Valid {
			capability.RevokedAt = &revokedAt.Time
		}
		if len(scopeJSON) > 0 {
			json.Unmarshal(scopeJSON, &capability.CapabilityScope)
		}

		capabilities = append(capabilities, &capability)
	}

	return capabilities, nil
}

// GetCapabilitiesByAgentIDs retrieves capabilities for many agents in a
// single query, keyed by agent ID. When activeOnly is true, revoked
// capabilities are excluded. Agents with no capabilities have no entry
// in the returned map.
func (r *CapabilityRepositoryPostgres) GetCapabilitiesByAgentIDs(agentIDs []uuid.UUID, activeOnly bool) (map[uuid.UUID][]*domain.AgentCapability, error) {
	result := make(map[uuid.UUID][]*domain.AgentCapability, len(agentIDs))
	if len(agentIDs) == 0 {
		return result, nil
	}

	placeholders := make([]string, len(agentIDs))
	args := make([]interface{}, len(agentIDs))
	for i, id := range agentIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}

	query := fmt.Sprintf(`
		SELECT id, agent_id, capability_type, capability_scope, execution_mode, granted_by, granted_at, revoked_at, created_at, updated_at, honeytoken
		FROM agent_capabilities
		WHERE agent_id IN (%s)`, strings.Join(placeholders, ","))
	if activeOnly {
		query += " AND revoked_at IS NULL"
	}
	query += " ORDER BY created_at DESC"

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var capability domain.AgentCapability
		scopeJSON := make([]byte, 0)
		var grantedBy uuid.NullUUID
		var revokedAt sql.NullTime

		err := rows.Scan(
			&capability.ID,
			&capability.AgentID,
			&capability.CapabilityType,
			&scopeJSON,
			&capability.ExecutionMode,
			&grantedBy,
			&capability.GrantedAt,
			&revokedAt,
			&capability.CreatedAt,
			&capability.UpdatedAt,
			&capability.Honeytoken,
		)

		if err != nil {
			return nil, err
		}

		if grantedBy.Valid {
			capability.GrantedBy = &grantedBy.UUID
		}
		if revokedAt.Valid {
			capability.RevokedAt = &revokedAt.Time
		}
		if len(scopeJSON) > 0 {
			json.Unmarshal(scopeJSON, &capability.CapabilityScope)
		}

		result[capability.AgentID] = append(result[capability.AgentID], &capability)
	}

	return result, rows.Err()
}

// RevokeCapability marks a capability as revoked
func (r *CapabilityRepositoryPostgres) RevokeCapability(id uuid.UUID, revokedAt time.Time) error {
	return revokeCapability(context.Background(), r.db, id, revokedAt)
}

// RevokeCapabilityTx runs the statement of RevokeCapability in tx.
func RevokeCapabilityTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, revokedAt time.Time) error {
	return revokeCapability(ctx, tx, id, revokedAt)
}

func revokeCapability(ctx context.Context, db execer, id uuid.UUID, revokedAt time.Time) error {
	query := `
		UPDATE agent_capabilities
		SET revoked_at = $1, updated_at = $2
		WHERE id = $3
	`

	_, err := db.ExecContext(ctx, query, revokedAt, time.Now(), id)
	return err
}

// SetHoneytoken marks or unmarks a granted capability as a honeytoken (issue #293).
func (r *CapabilityRepositoryPostgres) SetHoneytoken(id uuid.UUID, honeytoken bool) error {
	query := `
		UPDATE agent_capabilities
		SET honeytoken = $1, updated_at = $2
		WHERE id = $3
	`

	_, err := r.db.Exec(query, honeytoken, time.Now(), id)
	return err
}

// DeleteCapability removes a capability
func (r *CapabilityRepositoryPostgres) DeleteCapability(id uuid.UUID) error {
	query := `DELETE FROM agent_capabilities WHERE id = $1`
	_, err := r.db.Exec(query, id)
	return err
}

// CreateViolation creates a new capability violation record
//
// What the request supplied is written as the columns can hold it, so a
// request cannot have its action decided and leave no record by naming
// something the insert refuses: see storableViolationText.
func (r *CapabilityRepositoryPostgres) CreateViolation(violation *domain.CapabilityViolation) error {
	registeredJSON, _ := json.Marshal(storableViolationValue(violation.RegisteredCapabilities))
	metadataJSON, _ := json.Marshal(storableViolationValue(violation.RequestMetadata))
	attemptedCapability := storableViolationText(violation.AttemptedCapability)
	if runes := []rune(attemptedCapability); len(runes) > attemptedCapabilityColumnWidth {
		attemptedCapability = string(runes[:attemptedCapabilityColumnWidth])
	}
	var sourceIP *string
	if violation.SourceIP != nil {
		held := storableViolationText(*violation.SourceIP)
		sourceIP = &held
	}

	query := `
		INSERT INTO capability_violations (
			id, agent_id, attempted_capability, registered_capabilities,
			severity, trust_score_impact, is_blocked, source_ip, request_metadata, created_at,
			cause_kind, cause_ref, cause_standing, applied_penalty
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`

	violation.ID = uuid.New()
	violation.CreatedAt = time.Now()

	// A cause that was not stated is three NULLs. The applied penalty of a new
	// record is zero unless the caller set one: nothing has landed yet, and
	// RecordViolationAppliedPenalty writes the change once it has.
	var causeKind, causeRef, causeStanding sql.NullString
	if violation.Cause.Stated() {
		causeKind = sql.NullString{String: violation.Cause.Kind, Valid: true}
		causeRef = sql.NullString{String: storableViolationText(violation.Cause.Ref), Valid: true}
		causeStanding = sql.NullString{String: violation.Cause.Standing, Valid: true}
	}
	if violation.AppliedPenalty == nil {
		none := 0.0
		violation.AppliedPenalty = &none
	}

	_, err := r.db.Exec(query,
		violation.ID,
		violation.AgentID,
		attemptedCapability,
		registeredJSON,
		violation.Severity,
		violation.TrustScoreImpact,
		violation.IsBlocked,
		sourceIP,
		metadataJSON,
		violation.CreatedAt,
		causeKind,
		causeRef,
		causeStanding,
		*violation.AppliedPenalty,
	)

	return err
}

// attemptedCapabilityColumnWidth is the width of
// capability_violations.attempted_capability (migration 017).
const attemptedCapabilityColumnWidth = 100

// storableViolationText returns s as a PostgreSQL text or JSONB string can
// hold it: a NUL byte, which neither holds, and bytes that are not UTF-8 are
// written as U+FFFD, the replacement character. Any other text is returned
// as it is.
func storableViolationText(s string) string {
	if !strings.ContainsRune(s, 0) && utf8.ValidString(s) {
		return s
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}

// storableViolationValue returns a JSON value with every string in it, member
// names included, as storableViolationText returns it. JSONB refuses a
// document that holds the escape of a NUL byte.
func storableViolationValue(v interface{}) interface{} {
	switch value := v.(type) {
	case string:
		return storableViolationText(value)
	case map[string]interface{}:
		if value == nil {
			return value
		}
		out := make(map[string]interface{}, len(value))
		for name, member := range value {
			out[storableViolationText(name)] = storableViolationValue(member)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(value))
		for i, member := range value {
			out[i] = storableViolationValue(member)
		}
		return out
	case []string:
		out := make([]string, len(value))
		for i, member := range value {
			out[i] = storableViolationText(member)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(value))
		for name, member := range value {
			out[storableViolationText(name)] = storableViolationText(member)
		}
		return out
	}
	return v
}

// RecordViolationAppliedPenalty stores the change the handling of a violation
// made to the agent's stored trust score, on the record already written for
// it. The caller calls it only after that change was stored.
func (r *CapabilityRepositoryPostgres) RecordViolationAppliedPenalty(id uuid.UUID, appliedPenalty float64) error {
	result, err := r.db.Exec(`UPDATE capability_violations SET applied_penalty = $1 WHERE id = $2`, appliedPenalty, id)
	if err != nil {
		return err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr == nil && rows == 0 {
		return fmt.Errorf("capability violation %s: no record to store the applied penalty on", id)
	}
	return nil
}

// violationCauseAndPenalty holds the four nullable columns migration 152
// added, as a row scans them.
type violationCauseAndPenalty struct {
	kind, ref, standing sql.NullString
	appliedPenalty      sql.NullFloat64
}

// applyTo sets the cause and the applied penalty of a scanned record. A NULL
// cause kind leaves the cause not stated; a NULL applied penalty leaves it
// nil, which is a record written before the penalty was recorded.
func (c violationCauseAndPenalty) applyTo(violation *domain.CapabilityViolation) {
	if c.kind.Valid && c.kind.String != "" {
		violation.Cause = domain.ViolationCause{
			Kind:     c.kind.String,
			Ref:      c.ref.String,
			Standing: c.standing.String,
		}
	}
	if c.appliedPenalty.Valid {
		applied := c.appliedPenalty.Float64
		violation.AppliedPenalty = &applied
	}
}

// GetViolationByID retrieves a violation by ID
func (r *CapabilityRepositoryPostgres) GetViolationByID(id uuid.UUID) (*domain.CapabilityViolation, error) {
	query := `
		SELECT cv.id, cv.agent_id, a.display_name as agent_name, cv.attempted_capability,
			cv.registered_capabilities, cv.severity, cv.trust_score_impact,
			cv.is_blocked, cv.source_ip, cv.request_metadata, cv.created_at,
			cv.cause_kind, cv.cause_ref, cv.cause_standing, cv.applied_penalty
		FROM capability_violations cv
		LEFT JOIN agents a ON cv.agent_id = a.id
		WHERE cv.id = $1
	`

	var violation domain.CapabilityViolation
	var registeredJSON, metadataJSON []byte
	var agentName sql.NullString
	var sourceIP sql.NullString

	var cause violationCauseAndPenalty

	err := r.db.QueryRow(query, id).Scan(
		&violation.ID,
		&violation.AgentID,
		&agentName,
		&violation.AttemptedCapability,
		&registeredJSON,
		&violation.Severity,
		&violation.TrustScoreImpact,
		&violation.IsBlocked,
		&sourceIP,
		&metadataJSON,
		&violation.CreatedAt,
		&cause.kind,
		&cause.ref,
		&cause.standing,
		&cause.appliedPenalty,
	)

	if err != nil {
		return nil, err
	}
	cause.applyTo(&violation)

	if agentName.Valid {
		violation.AgentName = &agentName.String
	}
	if sourceIP.Valid {
		violation.SourceIP = &sourceIP.String
	}
	if len(registeredJSON) > 0 {
		json.Unmarshal(registeredJSON, &violation.RegisteredCapabilities)
	}
	if len(metadataJSON) > 0 {
		json.Unmarshal(metadataJSON, &violation.RequestMetadata)
	}

	return &violation, nil
}

// GetViolationsByAgentID retrieves violations for a specific agent
func (r *CapabilityRepositoryPostgres) GetViolationsByAgentID(agentID uuid.UUID, limit, offset int) ([]*domain.CapabilityViolation, int, error) {
	// Get total count
	var total int
	countQuery := `SELECT COUNT(*) FROM capability_violations WHERE agent_id = $1`
	r.db.QueryRow(countQuery, agentID).Scan(&total)

	// Get violations
	query := `
		SELECT cv.id, cv.agent_id, a.display_name as agent_name, cv.attempted_capability,
			cv.registered_capabilities, cv.severity, cv.trust_score_impact,
			cv.is_blocked, cv.source_ip, cv.request_metadata, cv.created_at,
			cv.cause_kind, cv.cause_ref, cv.cause_standing, cv.applied_penalty
		FROM capability_violations cv
		LEFT JOIN agents a ON cv.agent_id = a.id
		WHERE cv.agent_id = $1
		ORDER BY cv.created_at DESC
		LIMIT $2 OFFSET $3
	`

	rows, err := r.db.Query(query, agentID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	violations := r.scanViolations(rows)
	return violations, total, nil
}

// GetRecentViolations retrieves violations from the last N minutes
func (r *CapabilityRepositoryPostgres) GetRecentViolations(orgID uuid.UUID, minutes int) ([]*domain.CapabilityViolation, error) {
	query := `
		SELECT cv.id, cv.agent_id, a.display_name as agent_name, cv.attempted_capability,
			cv.registered_capabilities, cv.severity, cv.trust_score_impact,
			cv.is_blocked, cv.source_ip, cv.request_metadata, cv.created_at,
			cv.cause_kind, cv.cause_ref, cv.cause_standing, cv.applied_penalty
		FROM capability_violations cv
		LEFT JOIN agents a ON cv.agent_id = a.id
		WHERE a.organization_id = $1
		AND cv.created_at >= NOW() - INTERVAL '1 minute' * $2
		ORDER BY cv.created_at DESC
	`

	rows, err := r.db.Query(query, orgID, minutes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return r.scanViolations(rows), nil
}

// GetViolationsByOrganization retrieves all violations for an organization
func (r *CapabilityRepositoryPostgres) GetViolationsByOrganization(orgID uuid.UUID, limit, offset int) ([]*domain.CapabilityViolation, int, error) {
	// Get total count
	var total int
	countQuery := `
		SELECT COUNT(*)
		FROM capability_violations cv
		JOIN agents a ON cv.agent_id = a.id
		WHERE a.organization_id = $1
	`
	r.db.QueryRow(countQuery, orgID).Scan(&total)

	// Get violations
	query := `
		SELECT cv.id, cv.agent_id, a.display_name as agent_name, cv.attempted_capability,
			cv.registered_capabilities, cv.severity, cv.trust_score_impact,
			cv.is_blocked, cv.source_ip, cv.request_metadata, cv.created_at,
			cv.cause_kind, cv.cause_ref, cv.cause_standing, cv.applied_penalty
		FROM capability_violations cv
		LEFT JOIN agents a ON cv.agent_id = a.id
		WHERE a.organization_id = $1
		ORDER BY cv.created_at DESC
		LIMIT $2 OFFSET $3
	`

	rows, err := r.db.Query(query, orgID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	violations := r.scanViolations(rows)
	return violations, total, nil
}

// Helper function to scan violation rows
func (r *CapabilityRepositoryPostgres) scanViolations(rows *sql.Rows) []*domain.CapabilityViolation {
	violations := make([]*domain.CapabilityViolation, 0)

	for rows.Next() {
		var violation domain.CapabilityViolation
		var registeredJSON, metadataJSON []byte
		var agentName sql.NullString
		var sourceIP sql.NullString
		var cause violationCauseAndPenalty

		rows.Scan(
			&violation.ID,
			&violation.AgentID,
			&agentName,
			&violation.AttemptedCapability,
			&registeredJSON,
			&violation.Severity,
			&violation.TrustScoreImpact,
			&violation.IsBlocked,
			&sourceIP,
			&metadataJSON,
			&violation.CreatedAt,
			&cause.kind,
			&cause.ref,
			&cause.standing,
			&cause.appliedPenalty,
		)
		cause.applyTo(&violation)

		if agentName.Valid {
			violation.AgentName = &agentName.String
		}
		if sourceIP.Valid {
			violation.SourceIP = &sourceIP.String
		}
		if len(registeredJSON) > 0 {
			json.Unmarshal(registeredJSON, &violation.RegisteredCapabilities)
		}
		if len(metadataJSON) > 0 {
			json.Unmarshal(metadataJSON, &violation.RequestMetadata)
		}

		violations = append(violations, &violation)
	}

	return violations
}

// ListCapabilityDefinitions returns all capability definitions (core + org-specific)
func (r *CapabilityRepositoryPostgres) ListCapabilityDefinitions(orgID *uuid.UUID) ([]*domain.CapabilityDefinition, error) {
	query := `
		SELECT id, namespace, action, capability_type, risk_level, min_trust_score, display_name,
			   description, category, organization_id, created_at, updated_at
		FROM capability_definitions
		WHERE organization_id IS NULL
		   OR organization_id = $1
		ORDER BY capability_type DESC, namespace, action
	`

	rows, err := r.db.Query(query, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	definitions := make([]*domain.CapabilityDefinition, 0)
	for rows.Next() {
		def, err := r.scanCapabilityDefinition(rows)
		if err != nil {
			return nil, err
		}
		definitions = append(definitions, def)
	}

	return definitions, nil
}

// GetCapabilityDefinition retrieves a specific capability definition
func (r *CapabilityRepositoryPostgres) GetCapabilityDefinition(namespace, action string, orgID *uuid.UUID) (*domain.CapabilityDefinition, error) {
	query := `
		SELECT id, namespace, action, capability_type, risk_level, min_trust_score, display_name,
			   description, category, organization_id, created_at, updated_at
		FROM capability_definitions
		WHERE namespace = $1 AND action = $2
		  AND (organization_id IS NULL OR organization_id = $3)
		ORDER BY organization_id NULLS LAST
		LIMIT 1
	`

	row := r.db.QueryRow(query, namespace, action, orgID)

	var def domain.CapabilityDefinition
	var description, category sql.NullString
	var organizationID uuid.NullUUID

	err := row.Scan(
		&def.ID,
		&def.Namespace,
		&def.Action,
		&def.CapabilityType,
		&def.RiskLevel,
		&def.MinTrustScore,
		&def.DisplayName,
		&description,
		&category,
		&organizationID,
		&def.CreatedAt,
		&def.UpdatedAt,
	)

	if err != nil {
		return nil, err
	}

	if description.Valid {
		def.Description = description.String
	}
	if category.Valid {
		def.Category = category.String
	}
	if organizationID.Valid {
		def.OrganizationID = &organizationID.UUID
	}

	return &def, nil
}

// CreateCapabilityDefinition creates a new capability definition
func (r *CapabilityRepositoryPostgres) CreateCapabilityDefinition(def *domain.CapabilityDefinition) error {
	query := `
		INSERT INTO capability_definitions (
			id, namespace, action, capability_type, risk_level, min_trust_score, display_name,
			description, category, organization_id, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (namespace, action, organization_id) DO NOTHING
	`

	def.ID = uuid.New()
	def.CreatedAt = time.Now()
	def.UpdatedAt = time.Now()

	_, err := r.db.Exec(query,
		def.ID,
		def.Namespace,
		def.Action,
		def.CapabilityType,
		def.RiskLevel,
		def.MinTrustScore,
		def.DisplayName,
		def.Description,
		def.Category,
		def.OrganizationID,
		def.CreatedAt,
		def.UpdatedAt,
	)

	return err
}

// UpdateCapabilityDefinition updates an existing capability definition
func (r *CapabilityRepositoryPostgres) UpdateCapabilityDefinition(def *domain.CapabilityDefinition) error {
	query := `
		UPDATE capability_definitions
		SET risk_level = $1, min_trust_score = $2, display_name = $3, description = $4,
			category = $5, updated_at = $6
		WHERE id = $7
	`

	def.UpdatedAt = time.Now()

	_, err := r.db.Exec(query,
		def.RiskLevel,
		def.MinTrustScore,
		def.DisplayName,
		def.Description,
		def.Category,
		def.UpdatedAt,
		def.ID,
	)

	return err
}

// Helper function to scan a capability definition row
func (r *CapabilityRepositoryPostgres) scanCapabilityDefinition(rows *sql.Rows) (*domain.CapabilityDefinition, error) {
	var def domain.CapabilityDefinition
	var description, category sql.NullString
	var organizationID uuid.NullUUID

	err := rows.Scan(
		&def.ID,
		&def.Namespace,
		&def.Action,
		&def.CapabilityType,
		&def.RiskLevel,
		&def.MinTrustScore,
		&def.DisplayName,
		&description,
		&category,
		&organizationID,
		&def.CreatedAt,
		&def.UpdatedAt,
	)

	if err != nil {
		return nil, err
	}

	if description.Valid {
		def.Description = description.String
	}
	if category.Valid {
		def.Category = category.String
	}
	if organizationID.Valid {
		def.OrganizationID = &organizationID.UUID
	}

	return &def, nil
}
