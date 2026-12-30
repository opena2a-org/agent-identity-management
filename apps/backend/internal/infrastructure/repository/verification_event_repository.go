package repository

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// VerificationEventRepositorySimple implements the VerificationEventRepository interface using standard sql.DB
type VerificationEventRepositorySimple struct {
	db *sql.DB
}

// NewVerificationEventRepository creates a new verification event repository
func NewVerificationEventRepository(db *sql.DB) *VerificationEventRepositorySimple {
	return &VerificationEventRepositorySimple{db: db}
}

// observedVerificationEventSources is the allowlist of sources whose events
// count toward trust scoring: outcomes the server observed itself. A source
// not on this list counts as zero observations, including any value added
// later, so the list only grows by a deliberate change here. Never express
// this filter as an exclusion of asserted sources.
var observedVerificationEventSources = []string{
	string(domain.VerificationEventSourceService),
	string(domain.VerificationEventSourceSystem),
}

// observedVerificationEventPredicate returns the WHERE term that keeps the
// events trust scoring may count; sourcesParam is the placeholder number bound
// to pq.Array(observedVerificationEventSources). A NULL source counts only on a
// row created before the source column existed (the instant migration 124
// recorded); a NULL row created after it is a write defect and counts nothing.
// If the cutover row is missing the comparison is NULL and the row is excluded.
// Every verification_events reader that feeds trust scoring applies it.
func observedVerificationEventPredicate(sourcesParam int) string {
	return fmt.Sprintf(`(
			source = ANY($%d::text[])
			OR (source IS NULL AND created_at < (SELECT source_added_at FROM verification_event_source_cutover))
		)`, sourcesParam)
}

// Create inserts a new verification event. The event must carry a known
// source; created_at is always the database clock.
//
// The event's enforcement mode is the one it carries, or else the mode of its
// organization as the insert reads it. The warning flag the event carries is
// stored only as migration 157's trigger allows: an event that is not allowed
// is stored without it. After the insert the event holds both as stored.
func (r *VerificationEventRepositorySimple) Create(event *domain.VerificationEvent) error {
	if !event.Source.IsKnown() {
		return fmt.Errorf("%w: got %q", domain.ErrVerificationEventSourceRequired, event.Source)
	}

	query := `
		INSERT INTO verification_events (
			organization_id, agent_id, agent_name, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, details, metadata, source,
			allowed_with_warning, enforcement_mode
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29,
			$30, COALESCE($31::varchar, (SELECT enforcement_mode FROM organizations WHERE id = $1))
		) RETURNING id, created_at, allowed_with_warning, enforcement_mode`

	var enforcementMode *string
	if event.EnforcementMode != nil {
		mode := string(*event.EnforcementMode)
		enforcementMode = &mode
	}

	metadataJSON, err := json.Marshal(event.Metadata)
	if err != nil {
		return fmt.Errorf("failed to marshal metadata: %w", err)
	}

	return r.db.QueryRow(
		query,
		event.OrganizationID, event.AgentID, event.AgentName, event.Protocol, event.VerificationType,
		event.Status, event.Result, event.Signature, event.MessageHash, event.Nonce, event.PublicKey,
		event.Confidence, event.TrustScore, event.DurationMs, event.ErrorCode, event.ErrorReason,
		event.InitiatorType, event.InitiatorID, event.InitiatorName, event.InitiatorIP,
		event.Action, event.ResourceType, event.ResourceID, event.Location,
		event.StartedAt, event.CompletedAt, event.Details, metadataJSON, string(event.Source),
		event.AllowedWithWarning, enforcementMode,
	).Scan(&event.ID, &event.CreatedAt, &event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode})
}

// nullEnforcementMode scans the enforcement_mode column of a verification
// event into dest. NULL, the value of an event recorded before the column
// existed, leaves dest nil.
type nullEnforcementMode struct {
	dest **domain.EnforcementMode
}

// Scan implements sql.Scanner.
func (n nullEnforcementMode) Scan(src interface{}) error {
	var text sql.NullString
	if err := text.Scan(src); err != nil {
		return err
	}
	*n.dest = nil
	if text.Valid {
		mode := domain.EnforcementMode(text.String)
		*n.dest = &mode
	}
	return nil
}

// GetByID returns the verification event with the id. An event whose
// organization was deleted has no organization_id (migration 154) and is not
// returned: no organization is left to read it.
func (r *VerificationEventRepositorySimple) GetByID(id uuid.UUID) (*domain.VerificationEvent, error) {
	query := `
		SELECT id, organization_id, agent_id, agent_name, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, created_at, details, metadata,
			allowed_with_warning, enforcement_mode
		FROM verification_events WHERE id = $1 AND organization_id IS NOT NULL`

	event := &domain.VerificationEvent{}
	var agentID uuid.NullUUID
	var agentName sql.NullString
	var resultStr, signature, messageHash, nonce, publicKey, errorCode, errorReason sql.NullString
	var initiatorType sql.NullString
	var initiatorID uuid.NullUUID
	var initiatorName, initiatorIP, action, resourceType, resourceID, location, details sql.NullString
	var completedAt sql.NullTime
	metadataJSON := make([]byte, 0)

	err := r.db.QueryRow(query, id).Scan(
		&event.ID, &event.OrganizationID, &agentID, &agentName,
		&event.Protocol, &event.VerificationType, &event.Status, &resultStr,
		&signature, &messageHash, &nonce, &publicKey,
		&event.Confidence, &event.TrustScore, &event.DurationMs, &errorCode,
		&errorReason, &initiatorType, &initiatorID, &initiatorName,
		&initiatorIP, &action, &resourceType, &resourceID,
		&location, &event.StartedAt, &completedAt, &event.CreatedAt,
		&details, &metadataJSON,
		&event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode},
	)
	if err != nil {
		return nil, err
	}

	// Convert nullable fields
	if agentID.Valid {
		event.AgentID = &agentID.UUID
	}
	if agentName.Valid {
		event.AgentName = &agentName.String
	}
	// Set InitiatorType with default if NULL
	if initiatorType.Valid {
		event.InitiatorType = domain.InitiatorType(initiatorType.String)
	} else {
		event.InitiatorType = domain.InitiatorTypeSystem // Default for NULL values
	}
	if resultStr.Valid {
		result := domain.VerificationResult(resultStr.String)
		event.Result = &result
	}
	if signature.Valid {
		event.Signature = &signature.String
	}
	if messageHash.Valid {
		event.MessageHash = &messageHash.String
	}
	if nonce.Valid {
		event.Nonce = &nonce.String
	}
	if publicKey.Valid {
		event.PublicKey = &publicKey.String
	}
	if errorCode.Valid {
		event.ErrorCode = &errorCode.String
	}
	if errorReason.Valid {
		event.ErrorReason = &errorReason.String
	}
	if initiatorID.Valid {
		event.InitiatorID = &initiatorID.UUID
	}
	if initiatorName.Valid {
		event.InitiatorName = &initiatorName.String
	}
	if initiatorIP.Valid {
		event.InitiatorIP = &initiatorIP.String
	}
	if action.Valid {
		event.Action = &action.String
	}
	if resourceType.Valid {
		event.ResourceType = &resourceType.String
	}
	if resourceID.Valid {
		event.ResourceID = &resourceID.String
	}
	if location.Valid {
		event.Location = &location.String
	}
	if completedAt.Valid {
		event.CompletedAt = &completedAt.Time
	}
	if details.Valid {
		event.Details = &details.String
	}

	// Unmarshal metadata
	if len(metadataJSON) > 0 {
		if err := json.Unmarshal(metadataJSON, &event.Metadata); err != nil {
			return nil, fmt.Errorf("failed to unmarshal metadata: %w", err)
		}
	}

	return event, nil
}

// GetByOrganization retrieves verification events for an organization with pagination
func (r *VerificationEventRepositorySimple) GetByOrganization(orgID uuid.UUID, limit, offset int) ([]*domain.VerificationEvent, int, error) {
	// Get total count
	var total int
	countQuery := `SELECT COUNT(*) FROM verification_events WHERE organization_id = $1`
	if err := r.db.QueryRow(countQuery, orgID).Scan(&total); err != nil {
		return nil, 0, err
	}

	// Get events
	query := `
		SELECT id, organization_id, agent_id, agent_name, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, created_at, details, metadata,
			allowed_with_warning, enforcement_mode
		FROM verification_events
		WHERE organization_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3`

	rows, err := r.db.Query(query, orgID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	events := make([]*domain.VerificationEvent, 0)
	for rows.Next() {
		event := &domain.VerificationEvent{}
		var agentID uuid.NullUUID
		var agentName sql.NullString
		var resultStr, signature, messageHash, nonce, publicKey, errorCode, errorReason sql.NullString
		var initiatorType sql.NullString
		var initiatorID uuid.NullUUID
		var initiatorName, initiatorIP, action, resourceType, resourceID, location, details sql.NullString
		var completedAt sql.NullTime
		metadataJSON := make([]byte, 0)

		err := rows.Scan(
			&event.ID, &event.OrganizationID, &agentID, &agentName,
			&event.Protocol, &event.VerificationType, &event.Status, &resultStr,
			&signature, &messageHash, &nonce, &publicKey,
			&event.Confidence, &event.TrustScore, &event.DurationMs, &errorCode,
			&errorReason, &initiatorType, &initiatorID, &initiatorName,
			&initiatorIP, &action, &resourceType, &resourceID,
			&location, &event.StartedAt, &completedAt, &event.CreatedAt,
			&details, &metadataJSON,
			&event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode},
		)
		if err != nil {
			return nil, 0, err
		}

		// Convert nullable fields (same as GetByID)
		if agentID.Valid {
			event.AgentID = &agentID.UUID
		}
		if agentName.Valid {
			event.AgentName = &agentName.String
		}
		if initiatorType.Valid {
			event.InitiatorType = domain.InitiatorType(initiatorType.String)
		} else {
			event.InitiatorType = domain.InitiatorTypeSystem
		}
		if resultStr.Valid {
			result := domain.VerificationResult(resultStr.String)
			event.Result = &result
		}
		if signature.Valid {
			event.Signature = &signature.String
		}
		if messageHash.Valid {
			event.MessageHash = &messageHash.String
		}
		if nonce.Valid {
			event.Nonce = &nonce.String
		}
		if publicKey.Valid {
			event.PublicKey = &publicKey.String
		}
		if errorCode.Valid {
			event.ErrorCode = &errorCode.String
		}
		if errorReason.Valid {
			event.ErrorReason = &errorReason.String
		}
		if initiatorID.Valid {
			event.InitiatorID = &initiatorID.UUID
		}
		if initiatorName.Valid {
			event.InitiatorName = &initiatorName.String
		}
		if initiatorIP.Valid {
			event.InitiatorIP = &initiatorIP.String
		}
		if action.Valid {
			event.Action = &action.String
		}
		if resourceType.Valid {
			event.ResourceType = &resourceType.String
		}
		if resourceID.Valid {
			event.ResourceID = &resourceID.String
		}
		if location.Valid {
			event.Location = &location.String
		}
		if completedAt.Valid {
			event.CompletedAt = &completedAt.Time
		}
		if details.Valid {
			event.Details = &details.String
		}
		if len(metadataJSON) > 0 {
			json.Unmarshal(metadataJSON, &event.Metadata)
		}

		events = append(events, event)
	}

	return events, total, rows.Err()
}

// GetByAgent retrieves verification events for a specific agent
func (r *VerificationEventRepositorySimple) GetByAgent(agentID uuid.UUID, limit, offset int) ([]*domain.VerificationEvent, int, error) {
	// Get total count
	var total int
	countQuery := `SELECT COUNT(*) FROM verification_events WHERE agent_id = $1`
	if err := r.db.QueryRow(countQuery, agentID).Scan(&total); err != nil {
		return nil, 0, err
	}

	// Get events
	query := `
		SELECT id, organization_id, agent_id, agent_name, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, created_at, details, metadata,
			allowed_with_warning, enforcement_mode
		FROM verification_events
		WHERE agent_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3`

	rows, err := r.db.Query(query, agentID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	events := make([]*domain.VerificationEvent, 0)
	for rows.Next() {
		event := &domain.VerificationEvent{}
		var agentID uuid.NullUUID
		var agentName sql.NullString
		var resultStr, signature, messageHash, nonce, publicKey, errorCode, errorReason sql.NullString
		var initiatorType sql.NullString
		var initiatorID uuid.NullUUID
		var initiatorName, initiatorIP, action, resourceType, resourceID, location, details sql.NullString
		var completedAt sql.NullTime
		metadataJSON := make([]byte, 0)

		err := rows.Scan(
			&event.ID, &event.OrganizationID, &agentID, &agentName,
			&event.Protocol, &event.VerificationType, &event.Status, &resultStr,
			&signature, &messageHash, &nonce, &publicKey,
			&event.Confidence, &event.TrustScore, &event.DurationMs, &errorCode,
			&errorReason, &initiatorType, &initiatorID, &initiatorName,
			&initiatorIP, &action, &resourceType, &resourceID,
			&location, &event.StartedAt, &completedAt, &event.CreatedAt,
			&details, &metadataJSON,
			&event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode},
		)
		if err != nil {
			return nil, 0, err
		}

		// Convert nullable fields (same pattern)
		if agentID.Valid {
			event.AgentID = &agentID.UUID
		}
		if agentName.Valid {
			event.AgentName = &agentName.String
		}
		if initiatorType.Valid {
			event.InitiatorType = domain.InitiatorType(initiatorType.String)
		} else {
			event.InitiatorType = domain.InitiatorTypeSystem
		}
		if resultStr.Valid {
			result := domain.VerificationResult(resultStr.String)
			event.Result = &result
		}
		if signature.Valid {
			event.Signature = &signature.String
		}
		if messageHash.Valid {
			event.MessageHash = &messageHash.String
		}
		if nonce.Valid {
			event.Nonce = &nonce.String
		}
		if publicKey.Valid {
			event.PublicKey = &publicKey.String
		}
		if errorCode.Valid {
			event.ErrorCode = &errorCode.String
		}
		if errorReason.Valid {
			event.ErrorReason = &errorReason.String
		}
		if initiatorID.Valid {
			event.InitiatorID = &initiatorID.UUID
		}
		if initiatorName.Valid {
			event.InitiatorName = &initiatorName.String
		}
		if initiatorIP.Valid {
			event.InitiatorIP = &initiatorIP.String
		}
		if action.Valid {
			event.Action = &action.String
		}
		if resourceType.Valid {
			event.ResourceType = &resourceType.String
		}
		if resourceID.Valid {
			event.ResourceID = &resourceID.String
		}
		if location.Valid {
			event.Location = &location.String
		}
		if completedAt.Valid {
			event.CompletedAt = &completedAt.Time
		}
		if details.Valid {
			event.Details = &details.String
		}
		if len(metadataJSON) > 0 {
			json.Unmarshal(metadataJSON, &event.Metadata)
		}

		events = append(events, event)
	}

	return events, total, rows.Err()
}

// GetByMCPServer retrieves all verification events for an MCP server with pagination
func (r *VerificationEventRepositorySimple) GetByMCPServer(mcpServerID uuid.UUID, limit, offset int) ([]*domain.VerificationEvent, int, error) {
	// Get total count
	var total int
	countQuery := `SELECT COUNT(*) FROM verification_events WHERE mcp_server_id = $1`
	if err := r.db.QueryRow(countQuery, mcpServerID).Scan(&total); err != nil {
		return nil, 0, err
	}

	// Get events
	query := `
		SELECT id, organization_id, agent_id, agent_name, mcp_server_id, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, created_at, details, metadata,
			allowed_with_warning, enforcement_mode
		FROM verification_events
		WHERE mcp_server_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3`

	rows, err := r.db.Query(query, mcpServerID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	events := make([]*domain.VerificationEvent, 0)
	for rows.Next() {
		event := &domain.VerificationEvent{}
		var agentID, mcpServerID uuid.NullUUID
		var agentName sql.NullString
		var resultStr, signature, messageHash, nonce, publicKey, errorCode, errorReason sql.NullString
		var initiatorType sql.NullString
		var initiatorID uuid.NullUUID
		var initiatorName, initiatorIP, action, resourceType, resourceID, location, details sql.NullString
		var completedAt sql.NullTime
		metadataJSON := make([]byte, 0)

		err := rows.Scan(
			&event.ID, &event.OrganizationID, &agentID, &agentName, &mcpServerID,
			&event.Protocol, &event.VerificationType, &event.Status, &resultStr,
			&signature, &messageHash, &nonce, &publicKey,
			&event.Confidence, &event.TrustScore, &event.DurationMs, &errorCode,
			&errorReason, &initiatorType, &initiatorID, &initiatorName,
			&initiatorIP, &action, &resourceType, &resourceID,
			&location, &event.StartedAt, &completedAt, &event.CreatedAt,
			&details, &metadataJSON,
			&event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode},
		)
		if err != nil {
			return nil, 0, err
		}

		// Convert nullable fields
		if agentID.Valid {
			event.AgentID = &agentID.UUID
		}
		if agentName.Valid {
			event.AgentName = &agentName.String
		}
		if mcpServerID.Valid {
			event.MCPServerID = &mcpServerID.UUID
		}
		if initiatorType.Valid {
			event.InitiatorType = domain.InitiatorType(initiatorType.String)
		} else {
			event.InitiatorType = domain.InitiatorTypeSystem
		}
		if resultStr.Valid {
			result := domain.VerificationResult(resultStr.String)
			event.Result = &result
		}
		if signature.Valid {
			event.Signature = &signature.String
		}
		if messageHash.Valid {
			event.MessageHash = &messageHash.String
		}
		if nonce.Valid {
			event.Nonce = &nonce.String
		}
		if publicKey.Valid {
			event.PublicKey = &publicKey.String
		}
		if errorCode.Valid {
			event.ErrorCode = &errorCode.String
		}
		if errorReason.Valid {
			event.ErrorReason = &errorReason.String
		}
		if initiatorID.Valid {
			event.InitiatorID = &initiatorID.UUID
		}
		if initiatorName.Valid {
			event.InitiatorName = &initiatorName.String
		}
		if initiatorIP.Valid {
			event.InitiatorIP = &initiatorIP.String
		}
		if action.Valid {
			event.Action = &action.String
		}
		if resourceType.Valid {
			event.ResourceType = &resourceType.String
		}
		if resourceID.Valid {
			event.ResourceID = &resourceID.String
		}
		if location.Valid {
			event.Location = &location.String
		}
		if completedAt.Valid {
			event.CompletedAt = &completedAt.Time
		}
		if details.Valid {
			event.Details = &details.String
		}
		if len(metadataJSON) > 0 {
			json.Unmarshal(metadataJSON, &event.Metadata)
		}

		events = append(events, event)
	}

	return events, total, rows.Err()
}

// GetRecentEvents retrieves events from the last N minutes
func (r *VerificationEventRepositorySimple) GetRecentEvents(orgID uuid.UUID, minutes int) ([]*domain.VerificationEvent, error) {
	query := `
		SELECT id, organization_id, agent_id, agent_name, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, created_at, details, metadata,
			allowed_with_warning, enforcement_mode
		FROM verification_events
		WHERE organization_id = $1
		AND created_at >= NOW() - INTERVAL '1 minute' * $2
		ORDER BY created_at DESC`

	rows, err := r.db.Query(query, orgID, minutes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]*domain.VerificationEvent, 0)
	for rows.Next() {
		event := &domain.VerificationEvent{}
		var agentID uuid.NullUUID
		var agentName sql.NullString
		var resultStr, signature, messageHash, nonce, publicKey, errorCode, errorReason sql.NullString
		var initiatorType sql.NullString
		var initiatorID uuid.NullUUID
		var initiatorName, initiatorIP, action, resourceType, resourceID, location, details sql.NullString
		var completedAt sql.NullTime
		metadataJSON := make([]byte, 0)

		err := rows.Scan(
			&event.ID, &event.OrganizationID, &agentID, &agentName,
			&event.Protocol, &event.VerificationType, &event.Status, &resultStr,
			&signature, &messageHash, &nonce, &publicKey,
			&event.Confidence, &event.TrustScore, &event.DurationMs, &errorCode,
			&errorReason, &initiatorType, &initiatorID, &initiatorName,
			&initiatorIP, &action, &resourceType, &resourceID,
			&location, &event.StartedAt, &completedAt, &event.CreatedAt,
			&details, &metadataJSON,
			&event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode},
		)
		if err != nil {
			return nil, err
		}

		// Convert nullable fields
		if agentID.Valid {
			event.AgentID = &agentID.UUID
		}
		if agentName.Valid {
			event.AgentName = &agentName.String
		}
		if initiatorType.Valid {
			event.InitiatorType = domain.InitiatorType(initiatorType.String)
		} else {
			event.InitiatorType = domain.InitiatorTypeSystem
		}
		if resultStr.Valid {
			result := domain.VerificationResult(resultStr.String)
			event.Result = &result
		}
		if signature.Valid {
			event.Signature = &signature.String
		}
		if messageHash.Valid {
			event.MessageHash = &messageHash.String
		}
		if nonce.Valid {
			event.Nonce = &nonce.String
		}
		if publicKey.Valid {
			event.PublicKey = &publicKey.String
		}
		if errorCode.Valid {
			event.ErrorCode = &errorCode.String
		}
		if errorReason.Valid {
			event.ErrorReason = &errorReason.String
		}
		if initiatorID.Valid {
			event.InitiatorID = &initiatorID.UUID
		}
		if initiatorName.Valid {
			event.InitiatorName = &initiatorName.String
		}
		if initiatorIP.Valid {
			event.InitiatorIP = &initiatorIP.String
		}
		if action.Valid {
			event.Action = &action.String
		}
		if resourceType.Valid {
			event.ResourceType = &resourceType.String
		}
		if resourceID.Valid {
			event.ResourceID = &resourceID.String
		}
		if location.Valid {
			event.Location = &location.String
		}
		if completedAt.Valid {
			event.CompletedAt = &completedAt.Time
		}
		if details.Valid {
			event.Details = &details.String
		}
		if len(metadataJSON) > 0 {
			json.Unmarshal(metadataJSON, &event.Metadata)
		}

		events = append(events, event)
	}

	return events, rows.Err()
}

// GetStatistics calculates aggregated statistics for a time range
func (r *VerificationEventRepositorySimple) GetStatistics(orgID uuid.UUID, startTime, endTime time.Time) (*domain.VerificationStatistics, error) {
	query := `
		SELECT
			COUNT(*) as total,
			COALESCE(SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END), 0) as success_count,
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0) as failed_count,
			COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0) as pending_count,
			COALESCE(SUM(CASE WHEN status = 'timeout' THEN 1 ELSE 0 END), 0) as timeout_count,
			AVG(duration_ms) as avg_duration,
			AVG(confidence) as avg_confidence,
			AVG(trust_score) as avg_trust_score,
			COUNT(DISTINCT agent_id) as unique_agents
		FROM verification_events
		WHERE organization_id = $1
		AND created_at BETWEEN $2 AND $3`

	var total, successCount, failedCount, pendingCount, timeoutCount, uniqueAgents int
	var avgDuration, avgConfidence, avgTrustScore sql.NullFloat64

	err := r.db.QueryRow(query, orgID, startTime, endTime).Scan(
		&total, &successCount, &failedCount, &pendingCount, &timeoutCount,
		&avgDuration, &avgConfidence, &avgTrustScore, &uniqueAgents,
	)
	if err != nil {
		return nil, err
	}

	// Convert nullable averages to float64 (default to 0 if NULL)
	avgDurationVal := 0.0
	if avgDuration.Valid {
		avgDurationVal = avgDuration.Float64
	}
	avgConfidenceVal := 0.0
	if avgConfidence.Valid {
		avgConfidenceVal = avgConfidence.Float64
	}
	avgTrustScoreVal := 0.0
	if avgTrustScore.Valid {
		avgTrustScoreVal = avgTrustScore.Float64
	}

	successRate := 0.0
	if total > 0 {
		successRate = float64(successCount) / float64(total) * 100
	}

	duration := endTime.Sub(startTime).Minutes()
	verificationsPerMinute := 0.0
	if duration > 0 {
		verificationsPerMinute = float64(total) / duration
	}

	// Get protocol distribution
	protocolDist := make(map[string]int)
	protocolQuery := `
		SELECT protocol, COUNT(*) as count
		FROM verification_events
		WHERE organization_id = $1 AND created_at BETWEEN $2 AND $3
		GROUP BY protocol`

	protocolRows, err := r.db.Query(protocolQuery, orgID, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer protocolRows.Close()

	for protocolRows.Next() {
		var protocol string
		var count int
		if err := protocolRows.Scan(&protocol, &count); err != nil {
			return nil, err
		}
		protocolDist[protocol] = count
	}

	// Get type distribution
	typeDist := make(map[string]int)
	typeQuery := `
		SELECT verification_type, COUNT(*) as count
		FROM verification_events
		WHERE organization_id = $1 AND created_at BETWEEN $2 AND $3
		GROUP BY verification_type`

	typeRows, err := r.db.Query(typeQuery, orgID, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer typeRows.Close()

	for typeRows.Next() {
		var vtype string
		var count int
		if err := typeRows.Scan(&vtype, &count); err != nil {
			return nil, err
		}
		typeDist[vtype] = count
	}

	// Get initiator distribution
	initiatorDist := make(map[string]int)
	initiatorQuery := `
		SELECT initiator_type, COUNT(*) as count
		FROM verification_events
		WHERE organization_id = $1 AND created_at BETWEEN $2 AND $3
		AND initiator_type IS NOT NULL
		GROUP BY initiator_type`

	initiatorRows, err := r.db.Query(initiatorQuery, orgID, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer initiatorRows.Close()

	for initiatorRows.Next() {
		var initiator string
		var count int
		if err := initiatorRows.Scan(&initiator, &count); err != nil {
			return nil, err
		}
		initiatorDist[initiator] = count
	}

	return &domain.VerificationStatistics{
		TotalVerifications:     total,
		SuccessCount:           successCount,
		FailedCount:            failedCount,
		PendingCount:           pendingCount,
		TimeoutCount:           timeoutCount,
		SuccessRate:            successRate,
		AvgDurationMs:          avgDurationVal,
		AvgConfidence:          avgConfidenceVal,
		AvgTrustScore:          avgTrustScoreVal,
		VerificationsPerMinute: verificationsPerMinute,
		UniqueAgentsVerified:   uniqueAgents,
		ProtocolDistribution:   protocolDist,
		TypeDistribution:       typeDist,
		InitiatorDistribution:  initiatorDist,
	}, nil
}

// UpdateResult writes a result on the event with this id, whatever its
// organization and status. It is the write of the automatic expiry: the caller
// has loaded the event and checked its owner. An administrator's approval or
// denial goes through DecidePending, which checks both in its own statement.
//
// Neither statement names allowed_with_warning: the trigger of migration 157
// runs on the row either one writes and stores the flag false unless the row is
// left with the status success and the result verified.
func (r *VerificationEventRepositorySimple) UpdateResult(id uuid.UUID, result domain.VerificationResult, reason *string, metadata map[string]interface{}) error {
	// The metadata given replaces the event's metadata; nothing is merged.
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("failed to marshal metadata: %w", err)
	}

	resultStr := string(result)
	status := "failed"
	if resultStr == string(domain.VerificationResultVerified) {
		status = "success"
	} else if resultStr == string(domain.VerificationResultDenied) {
		status = "failed"
	}

	query := `
    UPDATE verification_events
    SET
        result = $1,
        status = $2,
        error_reason = COALESCE($3, error_reason),
        metadata = COALESCE($4::jsonb, metadata),
        completed_at = CASE
            WHEN completed_at IS NULL THEN NOW()
            ELSE completed_at
        END
    WHERE id = $5`

	execResult, err := r.db.Exec(query, resultStr, status, reason, metadataJSON, id)
	if err != nil {
		return err
	}

	rowsAffected, err := execResult.RowsAffected()
	if err != nil {
		return err
	}

	if rowsAffected == 0 {
		return fmt.Errorf("verification event not found")
	}

	return nil
}

// DecidePending writes an administrator's approval or denial on a pending event
// of one organization, inside the event's pending window.
//
// The statement names the organization, the pending state and the window
// itself, so it changes nothing on an event of another organization, nothing on
// an event that was approved, denied, expired or completed before, and nothing
// on a pending event created domain.PendingVerificationWindow or longer ago by
// the database's own clock. Of two decisions sent at once only the first finds
// the row pending. The metadata given is merged into the event's own metadata:
// a key the event already had stays unless the decision sets it again.
//
// When no row was written, a second read tells the three reasons apart: no
// event of this organization with this id is
// domain.ErrVerificationEventNotFound, an event that is no longer pending is
// domain.ErrVerificationEventNotPending, and an event that is still pending,
// which only the window can have held back, is
// domain.ErrVerificationEventExpired.
func (r *VerificationEventRepositorySimple) DecidePending(id, orgID uuid.UUID, result domain.VerificationResult, reason *string, metadata map[string]interface{}) error {
	var status domain.VerificationEventStatus
	switch result {
	case domain.VerificationResultVerified:
		status = domain.VerificationEventStatusSuccess
	case domain.VerificationResultDenied:
		status = domain.VerificationEventStatusFailed
	default:
		return fmt.Errorf("decide verification event %s: %q is not an approval or a denial", id, result)
	}
	if orgID == uuid.Nil {
		return fmt.Errorf("decide verification event %s: %w", id, domain.ErrVerificationEventNotFound)
	}
	if metadata == nil {
		metadata = map[string]interface{}{}
	}
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("failed to marshal metadata: %w", err)
	}

	query := `
    UPDATE verification_events
    SET
        result = $1,
        status = $2,
        error_reason = COALESCE($3, error_reason),
        metadata = (CASE WHEN jsonb_typeof(metadata) = 'object' THEN metadata ELSE '{}'::jsonb END) || $4::jsonb,
        completed_at = CASE
            WHEN completed_at IS NULL THEN NOW()
            ELSE completed_at
        END
    WHERE id = $5 AND organization_id = $6 AND status = 'pending' AND result IS NULL
      AND created_at > NOW() - make_interval(secs => $7::double precision)`

	execResult, err := r.db.Exec(query, string(result), string(status), reason, string(metadataJSON), id, orgID,
		domain.PendingVerificationWindow.Seconds())
	if err != nil {
		return err
	}
	rowsAffected, err := execResult.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected > 0 {
		return nil
	}

	var stillPending bool
	err = r.db.QueryRow(
		`SELECT status = 'pending' AND result IS NULL FROM verification_events WHERE id = $1 AND organization_id = $2`,
		id, orgID,
	).Scan(&stillPending)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("decide verification event %s: %w", id, domain.ErrVerificationEventNotFound)
	}
	if err != nil {
		return err
	}
	if stillPending {
		return fmt.Errorf("decide verification event %s: %w", id, domain.ErrVerificationEventExpired)
	}
	return fmt.Errorf("decide verification event %s: %w", id, domain.ErrVerificationEventNotPending)
}

// UpdateExecutionStatus records the SDK's execution report. Append-once.
//
// SECURITY: `AND executed IS NULL` makes the report immutable after the first
// write. These four columns have exactly one writer in the backend — the
// reporting agent's own SDK — and they are the inputs the dashboard's
// enforcement text is derived from, so an agent must not be able to revise its
// own record of what happened after the fact. (They are write-only today: no
// SELECT in this file lists them, so nothing reads them back yet. The
// immutability is for when something does.) Migration 053 declares all four nullable
// with no default, so IS NULL is a well-defined "not yet reported" and this
// needs no schema change. A second report affects zero rows and surfaces as the
// same 404 as an unknown ID; the Python decorator's eight call sites sit in
// mutually exclusive branches, so at most one report fires per invocation.
func (r *VerificationEventRepositorySimple) UpdateExecutionStatus(id uuid.UUID, executed bool, strictMode bool, executedAt time.Time, executionError *string) error {
	query := `
    UPDATE verification_events
    SET
        executed = $1,
        strict_mode = $2,
        executed_at = $3,
        execution_error = $4
    WHERE id = $5 AND executed IS NULL`

	execResult, err := r.db.Exec(query, executed, strictMode, executedAt, executionError, id)
	if err != nil {
		return err
	}

	rowsAffected, err := execResult.RowsAffected()
	if err != nil {
		return err
	}

	if rowsAffected == 0 {
		return fmt.Errorf("verification event not found")
	}

	return nil
}

// Delete removes a verification event
func (r *VerificationEventRepositorySimple) Delete(id uuid.UUID) error {
	query := `DELETE FROM verification_events WHERE id = $1`
	_, err := r.db.Exec(query, id)
	return err
}

// GetPendingVerifications retrieves all pending verification events for an organization
func (r *VerificationEventRepositorySimple) GetPendingVerifications(orgID uuid.UUID) ([]*domain.VerificationEvent, error) {
	query := `
		SELECT id, organization_id, agent_id, agent_name, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, created_at, details, metadata,
			allowed_with_warning, enforcement_mode
		FROM verification_events
		WHERE organization_id = $1
		AND status = 'pending'
		ORDER BY created_at DESC`

	rows, err := r.db.Query(query, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]*domain.VerificationEvent, 0)
	for rows.Next() {
		event := &domain.VerificationEvent{}
		var agentID uuid.NullUUID
		var agentName sql.NullString
		var resultStr, signature, messageHash, nonce, publicKey, errorCode, errorReason sql.NullString
		var initiatorType sql.NullString
		var initiatorID uuid.NullUUID
		var initiatorName, initiatorIP, action, resourceType, resourceID, location, details sql.NullString
		var completedAt sql.NullTime
		metadataJSON := make([]byte, 0)

		err := rows.Scan(
			&event.ID, &event.OrganizationID, &agentID, &agentName,
			&event.Protocol, &event.VerificationType, &event.Status, &resultStr,
			&signature, &messageHash, &nonce, &publicKey,
			&event.Confidence, &event.TrustScore, &event.DurationMs, &errorCode,
			&errorReason, &initiatorType, &initiatorID, &initiatorName,
			&initiatorIP, &action, &resourceType, &resourceID,
			&location, &event.StartedAt, &completedAt, &event.CreatedAt,
			&details, &metadataJSON,
			&event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode},
		)
		if err != nil {
			return nil, err
		}

		// Convert nullable fields
		if agentID.Valid {
			event.AgentID = &agentID.UUID
		}
		if agentName.Valid {
			event.AgentName = &agentName.String
		}
		if initiatorType.Valid {
			event.InitiatorType = domain.InitiatorType(initiatorType.String)
		} else {
			event.InitiatorType = domain.InitiatorTypeSystem
		}
		if resultStr.Valid {
			result := domain.VerificationResult(resultStr.String)
			event.Result = &result
		}
		if signature.Valid {
			event.Signature = &signature.String
		}
		if messageHash.Valid {
			event.MessageHash = &messageHash.String
		}
		if nonce.Valid {
			event.Nonce = &nonce.String
		}
		if publicKey.Valid {
			event.PublicKey = &publicKey.String
		}
		if errorCode.Valid {
			event.ErrorCode = &errorCode.String
		}
		if errorReason.Valid {
			event.ErrorReason = &errorReason.String
		}
		if initiatorID.Valid {
			event.InitiatorID = &initiatorID.UUID
		}
		if initiatorName.Valid {
			event.InitiatorName = &initiatorName.String
		}
		if initiatorIP.Valid {
			event.InitiatorIP = &initiatorIP.String
		}
		if action.Valid {
			event.Action = &action.String
		}
		if resourceType.Valid {
			event.ResourceType = &resourceType.String
		}
		if resourceID.Valid {
			event.ResourceID = &resourceID.String
		}
		if location.Valid {
			event.Location = &location.String
		}
		if completedAt.Valid {
			event.CompletedAt = &completedAt.Time
		}
		if details.Valid {
			event.Details = &details.String
		}
		if len(metadataJSON) > 0 {
			json.Unmarshal(metadataJSON, &event.Metadata)
		}

		events = append(events, event)
	}

	return events, rows.Err()
}

// SearchAdminVerifications returns paginated verification events with filtering for admin UI
func (r *VerificationEventRepositorySimple) SearchAdminVerifications(
	orgID uuid.UUID,
	params domain.VerificationQueryParams,
) ([]*domain.VerificationEvent, int, *domain.VerificationStatusCounts, error) {
	if params.Limit <= 0 {
		params.Limit = 10
	}
	if params.Offset < 0 {
		params.Offset = 0
	}

	filters := []string{"organization_id = $1"}
	args := []interface{}{orgID}

	// Status filter mapping UI buckets to DB values
	switch strings.ToLower(params.Status) {
	case "pending":
		filters = append(filters, "status = 'pending'")
	case "approved":
		filters = append(filters, "status = 'success'")
	case "denied":
		filters = append(filters, "status = 'failed'")
	case "expired":
		filters = append(filters, "result = 'expired'")
	}

	if params.RiskLevel != "" && strings.ToLower(params.RiskLevel) != "all" {
		risk := strings.ToLower(params.RiskLevel)
		placeholderIdx := len(args) + 1
		filters = append(filters, fmt.Sprintf("((LOWER(metadata ->> 'risk_level') = $%d) OR (LOWER(metadata -> 'context' ->> 'risk_level') = $%d))", placeholderIdx, placeholderIdx))
		args = append(args, risk)
	}

	if params.Search != "" {
		searchTerm := "%" + strings.ToLower(params.Search) + "%"
		switch strings.ToLower(params.SearchField) {
		case "agent":
			placeholderIdx := len(args) + 1
			filters = append(filters, fmt.Sprintf("LOWER(COALESCE(agent_name, '')) LIKE $%d", placeholderIdx))
			args = append(args, searchTerm)
		case "action":
			placeholderIdx := len(args) + 1
			filters = append(filters, fmt.Sprintf("LOWER(COALESCE(action, '')) LIKE $%d", placeholderIdx))
			args = append(args, searchTerm)
		case "resource":
			placeholderIdx := len(args) + 1
			filters = append(filters, fmt.Sprintf("LOWER(COALESCE(resource_type, '')) LIKE $%d", placeholderIdx))
			args = append(args, searchTerm)
		default:
			placeholderIdx := len(args) + 1
			filters = append(filters, fmt.Sprintf(
				"(LOWER(COALESCE(agent_name, '')) LIKE $%d OR LOWER(COALESCE(action, '')) LIKE $%d OR LOWER(COALESCE(resource_type, '')) LIKE $%d)",
				placeholderIdx, placeholderIdx+1, placeholderIdx+2,
			))
			args = append(args, searchTerm, searchTerm, searchTerm)
		}
	}

	whereClause := strings.Join(filters, " AND ")

	// Total count for current filters
	countQuery := fmt.Sprintf(`SELECT COUNT(*) FROM verification_events WHERE %s`, whereClause)
	var total int
	if err := r.db.QueryRow(countQuery, args...).Scan(&total); err != nil {
		return nil, 0, nil, err
	}

	// Global status counts for header stats (not filtered by search/status)
	statusCounts := &domain.VerificationStatusCounts{}
	statusCountQuery := `
		SELECT
			COUNT(*) FILTER (WHERE status = 'pending' AND (result IS NULL OR result != 'expired')) AS pending,
			COUNT(*) FILTER (WHERE status = 'success' AND (result IS NULL OR result != 'expired')) AS approved,
			COUNT(*) FILTER (WHERE status = 'failed' AND (result IS NULL OR result != 'expired')) AS denied,
			COUNT(*) FILTER (WHERE result = 'expired') AS expired
		FROM verification_events
		WHERE organization_id = $1
	`
	if err := r.db.QueryRow(statusCountQuery, orgID).Scan(
		&statusCounts.Pending,
		&statusCounts.Approved,
		&statusCounts.Denied,
		&statusCounts.Expired,
	); err != nil {
		return nil, 0, nil, err
	}

	// Add LIMIT and OFFSET parameters
	limitPlaceholder := len(args) + 1
	offsetPlaceholder := len(args) + 2
	args = append(args, params.Limit, params.Offset)

	query := fmt.Sprintf(`
		SELECT id, organization_id, agent_id, agent_name, protocol, verification_type,
			status, result, signature, message_hash, nonce, public_key,
			confidence, trust_score, duration_ms, error_code, error_reason,
			initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location,
			started_at, completed_at, created_at, details, metadata,
			allowed_with_warning, enforcement_mode
		FROM verification_events
		WHERE %s
		ORDER BY created_at DESC
		LIMIT $%d OFFSET $%d
	`, whereClause, limitPlaceholder, offsetPlaceholder)

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows.Close()

	events := make([]*domain.VerificationEvent, 0)
	for rows.Next() {
		event := &domain.VerificationEvent{}
		var agentID uuid.NullUUID
		var agentName sql.NullString
		var resultStr, signature, messageHash, nonce, publicKey, errorCode, errorReason sql.NullString
		var initiatorType sql.NullString
		var initiatorID uuid.NullUUID
		var initiatorName, initiatorIP, action, resourceType, resourceID, location, details sql.NullString
		var completedAt sql.NullTime
		metadataJSON := make([]byte, 0)

		err := rows.Scan(
			&event.ID, &event.OrganizationID, &agentID, &agentName,
			&event.Protocol, &event.VerificationType, &event.Status, &resultStr,
			&signature, &messageHash, &nonce, &publicKey,
			&event.Confidence, &event.TrustScore, &event.DurationMs, &errorCode,
			&errorReason, &initiatorType, &initiatorID, &initiatorName,
			&initiatorIP, &action, &resourceType, &resourceID,
			&location, &event.StartedAt, &completedAt, &event.CreatedAt,
			&details, &metadataJSON,
			&event.AllowedWithWarning, nullEnforcementMode{&event.EnforcementMode},
		)
		if err != nil {
			return nil, 0, nil, err
		}

		if agentID.Valid {
			event.AgentID = &agentID.UUID
		}
		if agentName.Valid {
			event.AgentName = &agentName.String
		}
		if initiatorType.Valid {
			event.InitiatorType = domain.InitiatorType(initiatorType.String)
		} else {
			event.InitiatorType = domain.InitiatorTypeSystem
		}
		if resultStr.Valid {
			result := domain.VerificationResult(resultStr.String)
			event.Result = &result
		}
		if signature.Valid {
			event.Signature = &signature.String
		}
		if messageHash.Valid {
			event.MessageHash = &messageHash.String
		}
		if nonce.Valid {
			event.Nonce = &nonce.String
		}
		if publicKey.Valid {
			event.PublicKey = &publicKey.String
		}
		if errorCode.Valid {
			event.ErrorCode = &errorCode.String
		}
		if errorReason.Valid {
			event.ErrorReason = &errorReason.String
		}
		if initiatorID.Valid {
			event.InitiatorID = &initiatorID.UUID
		}
		if initiatorName.Valid {
			event.InitiatorName = &initiatorName.String
		}
		if initiatorIP.Valid {
			event.InitiatorIP = &initiatorIP.String
		}
		if action.Valid {
			event.Action = &action.String
		}
		if resourceType.Valid {
			event.ResourceType = &resourceType.String
		}
		if resourceID.Valid {
			event.ResourceID = &resourceID.String
		}
		if location.Valid {
			event.Location = &location.String
		}
		if completedAt.Valid {
			event.CompletedAt = &completedAt.Time
		}
		if details.Valid {
			event.Details = &details.String
		}
		if len(metadataJSON) > 0 {
			json.Unmarshal(metadataJSON, &event.Metadata)
		}

		events = append(events, event)
	}

	return events, total, statusCounts, rows.Err()
}

// GetAgentStatistics calculates per-agent verification statistics for trust
// scoring. It counts only events whose outcome the server observed; an event a
// caller or the agent reported is absent from every figure it returns.
func (r *VerificationEventRepositorySimple) GetAgentStatistics(agentID uuid.UUID, startTime, endTime time.Time) (*domain.AgentVerificationStatistics, error) {
	query := `
		SELECT
			COUNT(*) as total,
			COALESCE(SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END), 0) as success_count,
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0) as failed_count,
			COALESCE(AVG(duration_ms), 0) as avg_duration,
			COALESCE(AVG(confidence), 0) as avg_confidence,
			COALESCE(MAX(created_at), NOW()) as last_verification
		FROM verification_events
		WHERE agent_id = $1
		AND created_at BETWEEN $2 AND $3
		AND ` + observedVerificationEventPredicate(4)

	var total, successCount, failedCount int
	var avgDuration, avgConfidence sql.NullFloat64
	var lastVerification time.Time

	err := r.db.QueryRow(query, agentID, startTime, endTime, pq.Array(observedVerificationEventSources)).Scan(
		&total, &successCount, &failedCount,
		&avgDuration, &avgConfidence, &lastVerification,
	)
	if err != nil {
		return nil, err
	}

	// Calculate success rate
	successRate := 0.0
	if total > 0 {
		successRate = float64(successCount) / float64(total)
	}

	// Convert nullable values
	avgDurationVal := 0.0
	if avgDuration.Valid {
		avgDurationVal = avgDuration.Float64
	}
	avgConfidenceVal := 0.0
	if avgConfidence.Valid {
		avgConfidenceVal = avgConfidence.Float64
	}

	return &domain.AgentVerificationStatistics{
		AgentID:            agentID,
		TotalVerifications: total,
		SuccessCount:       successCount,
		FailedCount:        failedCount,
		SuccessRate:        successRate,
		AvgDurationMs:      avgDurationVal,
		AvgConfidence:      avgConfidenceVal,
		LastVerification:   lastVerification,
	}, nil
}
