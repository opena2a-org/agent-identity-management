package repository

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

type MCPAttestationRepository struct {
	db *sql.DB
}

func NewMCPAttestationRepository(db *sql.DB) *MCPAttestationRepository {
	return &MCPAttestationRepository{db: db}
}

// ==================== Attestation Operations ====================

func (r *MCPAttestationRepository) CreateAttestation(attestation *domain.MCPAttestation) error {
	query := `
		INSERT INTO mcp_attestations (
			id, mcp_server_id, agent_id, attestation_data, signature,
			signature_verified, verified_at, expires_at, is_valid, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, created_at
	`

	// Marshal attestation data to JSON
	attestationJSON, err := json.Marshal(attestation.AttestationData)
	if err != nil {
		return fmt.Errorf("failed to marshal attestation data: %w", err)
	}

	err = r.db.QueryRow(
		query,
		attestation.ID,
		attestation.MCPServerID,
		attestation.AgentID,
		attestationJSON,
		attestation.Signature,
		attestation.SignatureVerified,
		attestation.VerifiedAt,
		attestation.ExpiresAt,
		attestation.IsValid,
		time.Now().UTC(),
	).Scan(&attestation.ID, &attestation.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create attestation: %w", err)
	}

	return nil
}

func (r *MCPAttestationRepository) GetAttestationByID(id uuid.UUID) (*domain.MCPAttestation, error) {
	query := `
		SELECT
			id, mcp_server_id, agent_id, attestation_data, signature,
			signature_verified, verified_at, expires_at, is_valid, created_at
		FROM mcp_attestations
		WHERE id = $1
	`

	attestation := &domain.MCPAttestation{}
	attestationJSON := make([]byte, 0)

	err := r.db.QueryRow(query, id).Scan(
		&attestation.ID,
		&attestation.MCPServerID,
		&attestation.AgentID,
		&attestationJSON,
		&attestation.Signature,
		&attestation.SignatureVerified,
		&attestation.VerifiedAt,
		&attestation.ExpiresAt,
		&attestation.IsValid,
		&attestation.CreatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("attestation not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get attestation: %w", err)
	}

	// Unmarshal attestation data
	if err := json.Unmarshal(attestationJSON, &attestation.AttestationData); err != nil {
		return nil, fmt.Errorf("failed to unmarshal attestation data: %w", err)
	}

	return attestation, nil
}

func (r *MCPAttestationRepository) GetAttestationsByMCP(mcpServerID uuid.UUID) ([]*domain.MCPAttestation, error) {
	query := `
		SELECT
			a.id, a.mcp_server_id, a.agent_id, a.attestation_data, a.signature,
			a.signature_verified, a.verified_at, a.expires_at, a.is_valid, a.created_at,
			ag.name AS agent_name,
			ag.trust_score AS agent_trust_score
		FROM mcp_attestations a
		LEFT JOIN agents ag ON ag.id = a.agent_id
		WHERE a.mcp_server_id = $1
		ORDER BY a.verified_at DESC
	`

	rows, err := r.db.Query(query, mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get attestations: %w", err)
	}
	defer rows.Close()

	attestations := make([]*domain.MCPAttestation, 0)
	for rows.Next() {
		attestation := &domain.MCPAttestation{}
		attestationJSON := make([]byte, 0)
		var agentName sql.NullString
		var agentTrustScore sql.NullFloat64

		err := rows.Scan(
			&attestation.ID,
			&attestation.MCPServerID,
			&attestation.AgentID,
			&attestationJSON,
			&attestation.Signature,
			&attestation.SignatureVerified,
			&attestation.VerifiedAt,
			&attestation.ExpiresAt,
			&attestation.IsValid,
			&attestation.CreatedAt,
			&agentName,
			&agentTrustScore,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan attestation: %w", err)
		}

		// Convert nullable fields to regular types
		if agentName.Valid {
			attestation.AgentName = agentName.String
		}
		if agentTrustScore.Valid {
			attestation.AgentTrustScore = agentTrustScore.Float64
		}

		// Unmarshal attestation data
		if err := json.Unmarshal(attestationJSON, &attestation.AttestationData); err != nil {
			return nil, fmt.Errorf("failed to unmarshal attestation data: %w", err)
		}

		attestations = append(attestations, attestation)
	}

	return attestations, nil
}

// GetValidAttestationsByMCP returns the attestations of a server that are valid and not expired,
// each with its agent's name, trust score and status. It returns the attestations of every agent,
// whatever its status, because the connection graph shows them; the consensus checks leave out
// those of an agent that is not in good standing (domain.MCPAttestation.CountsTowardConsensus).
func (r *MCPAttestationRepository) GetValidAttestationsByMCP(mcpServerID uuid.UUID) ([]*domain.MCPAttestation, error) {
	query := `
		SELECT
			a.id, a.mcp_server_id, a.agent_id, a.attestation_data, a.signature,
			a.signature_verified, a.verified_at, a.expires_at, a.is_valid, a.created_at,
			ag.name AS agent_name,
			ag.trust_score AS agent_trust_score,
			ag.status AS agent_status
		FROM mcp_attestations a
		LEFT JOIN agents ag ON ag.id = a.agent_id
		WHERE a.mcp_server_id = $1
			AND a.is_valid = true
			AND a.expires_at > NOW()
		ORDER BY a.verified_at DESC
	`

	rows, err := r.db.Query(query, mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get valid attestations: %w", err)
	}
	defer rows.Close()

	attestations := make([]*domain.MCPAttestation, 0)
	for rows.Next() {
		attestation := &domain.MCPAttestation{}
		attestationJSON := make([]byte, 0)
		var agentName sql.NullString
		var agentTrustScore sql.NullFloat64
		var agentStatus sql.NullString

		err := rows.Scan(
			&attestation.ID,
			&attestation.MCPServerID,
			&attestation.AgentID,
			&attestationJSON,
			&attestation.Signature,
			&attestation.SignatureVerified,
			&attestation.VerifiedAt,
			&attestation.ExpiresAt,
			&attestation.IsValid,
			&attestation.CreatedAt,
			&agentName,
			&agentTrustScore,
			&agentStatus,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan attestation: %w", err)
		}

		// Convert nullable fields to regular types
		if agentName.Valid {
			attestation.AgentName = agentName.String
		}
		if agentTrustScore.Valid {
			attestation.AgentTrustScore = agentTrustScore.Float64
		}
		if agentStatus.Valid {
			attestation.AgentStatus = domain.AgentStatus(agentStatus.String)
		}

		// Unmarshal attestation data
		if err := json.Unmarshal(attestationJSON, &attestation.AttestationData); err != nil {
			return nil, fmt.Errorf("failed to unmarshal attestation data: %w", err)
		}

		attestations = append(attestations, attestation)
	}

	return attestations, nil
}

func (r *MCPAttestationRepository) GetAttestationsByAgent(agentID uuid.UUID) ([]*domain.MCPAttestation, error) {
	query := `
		SELECT
			a.id, a.mcp_server_id, a.agent_id, a.attestation_data, a.signature,
			a.signature_verified, a.verified_at, a.expires_at, a.is_valid, a.created_at
		FROM mcp_attestations a
		WHERE a.agent_id = $1
		ORDER BY a.verified_at DESC
	`

	rows, err := r.db.Query(query, agentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get attestations: %w", err)
	}
	defer rows.Close()

	attestations := make([]*domain.MCPAttestation, 0)
	for rows.Next() {
		attestation := &domain.MCPAttestation{}
		attestationJSON := make([]byte, 0)

		err := rows.Scan(
			&attestation.ID,
			&attestation.MCPServerID,
			&attestation.AgentID,
			&attestationJSON,
			&attestation.Signature,
			&attestation.SignatureVerified,
			&attestation.VerifiedAt,
			&attestation.ExpiresAt,
			&attestation.IsValid,
			&attestation.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan attestation: %w", err)
		}

		// Unmarshal attestation data
		if err := json.Unmarshal(attestationJSON, &attestation.AttestationData); err != nil {
			return nil, fmt.Errorf("failed to unmarshal attestation data: %w", err)
		}

		attestations = append(attestations, attestation)
	}

	return attestations, nil
}

func (r *MCPAttestationRepository) GetAllAttestationsByOrganization(orgID uuid.UUID, limit int) ([]*domain.MCPAttestation, error) {
	query := `
		SELECT
			a.id, a.mcp_server_id, a.agent_id, a.attestation_data, a.signature,
			a.signature_verified, a.verified_at, a.expires_at, a.is_valid, a.created_at
		FROM mcp_attestations a
		JOIN mcp_servers m ON a.mcp_server_id = m.id
		WHERE m.organization_id = $1
		ORDER BY a.verified_at DESC
		LIMIT $2
	`

	rows, err := r.db.Query(query, orgID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to get attestations: %w", err)
	}
	defer rows.Close()

	attestations := make([]*domain.MCPAttestation, 0)
	for rows.Next() {
		attestation := &domain.MCPAttestation{}
		attestationJSON := make([]byte, 0)

		err := rows.Scan(
			&attestation.ID,
			&attestation.MCPServerID,
			&attestation.AgentID,
			&attestationJSON,
			&attestation.Signature,
			&attestation.SignatureVerified,
			&attestation.VerifiedAt,
			&attestation.ExpiresAt,
			&attestation.IsValid,
			&attestation.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan attestation: %w", err)
		}

		// Unmarshal attestation data
		if err := json.Unmarshal(attestationJSON, &attestation.AttestationData); err != nil {
			return nil, fmt.Errorf("failed to unmarshal attestation data: %w", err)
		}

		attestations = append(attestations, attestation)
	}

	return attestations, nil
}

func (r *MCPAttestationRepository) InvalidateAttestation(id uuid.UUID) error {
	query := `
		UPDATE mcp_attestations
		SET is_valid = false
		WHERE id = $1
	`

	result, err := r.db.Exec(query, id)
	if err != nil {
		return fmt.Errorf("failed to invalidate attestation: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("attestation not found")
	}

	return nil
}

func (r *MCPAttestationRepository) InvalidateExpiredAttestations() error {
	query := `
		UPDATE mcp_attestations
		SET is_valid = false
		WHERE expires_at < NOW() AND is_valid = true
	`

	_, err := r.db.Exec(query)
	if err != nil {
		return fmt.Errorf("failed to invalidate expired attestations: %w", err)
	}

	return nil
}

// ==================== Connection Operations ====================

func (r *MCPAttestationRepository) CreateConnection(connection *domain.AgentMCPConnection) error {
	query := `
		INSERT INTO agent_mcp_connections (
			id, agent_id, mcp_server_id, detection_id, connection_type,
			first_connected_at, last_attested_at, attestation_count,
			is_active, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (agent_id, mcp_server_id) DO UPDATE SET
			last_attested_at = EXCLUDED.last_attested_at,
			attestation_count = EXCLUDED.attestation_count,
			is_active = EXCLUDED.is_active,
			updated_at = EXCLUDED.updated_at
		RETURNING id, created_at, updated_at
	`

	err := r.db.QueryRow(
		query,
		connection.ID,
		connection.AgentID,
		connection.MCPServerID,
		connection.DetectionID,
		connection.ConnectionType,
		connection.FirstConnectedAt,
		connection.LastAttestedAt,
		connection.AttestationCount,
		connection.IsActive,
		time.Now().UTC(),
		time.Now().UTC(),
	).Scan(&connection.ID, &connection.CreatedAt, &connection.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create connection: %w", err)
	}

	return nil
}

func (r *MCPAttestationRepository) GetConnectionByID(id uuid.UUID) (*domain.AgentMCPConnection, error) {
	query := `
		SELECT
			id, agent_id, mcp_server_id, detection_id, connection_type,
			first_connected_at, last_attested_at, attestation_count,
			is_active, created_at, updated_at
		FROM agent_mcp_connections
		WHERE id = $1
	`

	connection := &domain.AgentMCPConnection{}

	err := r.db.QueryRow(query, id).Scan(
		&connection.ID,
		&connection.AgentID,
		&connection.MCPServerID,
		&connection.DetectionID,
		&connection.ConnectionType,
		&connection.FirstConnectedAt,
		&connection.LastAttestedAt,
		&connection.AttestationCount,
		&connection.IsActive,
		&connection.CreatedAt,
		&connection.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("connection not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	return connection, nil
}

func (r *MCPAttestationRepository) GetConnectionByAgentAndMCP(agentID, mcpServerID uuid.UUID) (*domain.AgentMCPConnection, error) {
	query := `
		SELECT
			id, agent_id, mcp_server_id, detection_id, connection_type,
			first_connected_at, last_attested_at, attestation_count,
			is_active, created_at, updated_at
		FROM agent_mcp_connections
		WHERE agent_id = $1 AND mcp_server_id = $2
	`

	connection := &domain.AgentMCPConnection{}

	err := r.db.QueryRow(query, agentID, mcpServerID).Scan(
		&connection.ID,
		&connection.AgentID,
		&connection.MCPServerID,
		&connection.DetectionID,
		&connection.ConnectionType,
		&connection.FirstConnectedAt,
		&connection.LastAttestedAt,
		&connection.AttestationCount,
		&connection.IsActive,
		&connection.CreatedAt,
		&connection.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil // Return nil without error if not found
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	return connection, nil
}

func (r *MCPAttestationRepository) GetConnectionsByAgent(agentID uuid.UUID) ([]*domain.AgentMCPConnection, error) {
	query := `
		SELECT
			id, agent_id, mcp_server_id, detection_id, connection_type,
			first_connected_at, last_attested_at, attestation_count,
			is_active, created_at, updated_at
		FROM agent_mcp_connections
		WHERE agent_id = $1
		ORDER BY last_attested_at DESC NULLS LAST
	`

	rows, err := r.db.Query(query, agentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connections: %w", err)
	}
	defer rows.Close()

	connections := make([]*domain.AgentMCPConnection, 0)
	for rows.Next() {
		connection := &domain.AgentMCPConnection{}

		err := rows.Scan(
			&connection.ID,
			&connection.AgentID,
			&connection.MCPServerID,
			&connection.DetectionID,
			&connection.ConnectionType,
			&connection.FirstConnectedAt,
			&connection.LastAttestedAt,
			&connection.AttestationCount,
			&connection.IsActive,
			&connection.CreatedAt,
			&connection.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan connection: %w", err)
		}

		connections = append(connections, connection)
	}

	return connections, nil
}

func (r *MCPAttestationRepository) GetConnectionsByMCP(mcpServerID uuid.UUID) ([]*domain.AgentMCPConnection, error) {
	query := `
		SELECT
			id, agent_id, mcp_server_id, detection_id, connection_type,
			first_connected_at, last_attested_at, attestation_count,
			is_active, created_at, updated_at
		FROM agent_mcp_connections
		WHERE mcp_server_id = $1
		ORDER BY last_attested_at DESC NULLS LAST
	`

	rows, err := r.db.Query(query, mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connections: %w", err)
	}
	defer rows.Close()

	connections := make([]*domain.AgentMCPConnection, 0)
	for rows.Next() {
		connection := &domain.AgentMCPConnection{}

		err := rows.Scan(
			&connection.ID,
			&connection.AgentID,
			&connection.MCPServerID,
			&connection.DetectionID,
			&connection.ConnectionType,
			&connection.FirstConnectedAt,
			&connection.LastAttestedAt,
			&connection.AttestationCount,
			&connection.IsActive,
			&connection.CreatedAt,
			&connection.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan connection: %w", err)
		}

		connections = append(connections, connection)
	}

	return connections, nil
}

func (r *MCPAttestationRepository) UpdateConnection(connection *domain.AgentMCPConnection) error {
	query := `
		UPDATE agent_mcp_connections
		SET
			last_attested_at = $1,
			attestation_count = $2,
			is_active = $3,
			updated_at = $4
		WHERE id = $5
		RETURNING updated_at
	`

	err := r.db.QueryRow(
		query,
		connection.LastAttestedAt,
		connection.AttestationCount,
		connection.IsActive,
		time.Now().UTC(),
		connection.ID,
	).Scan(&connection.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to update connection: %w", err)
	}

	return nil
}

func (r *MCPAttestationRepository) DeleteConnection(id uuid.UUID) error {
	query := `DELETE FROM agent_mcp_connections WHERE id = $1`

	result, err := r.db.Exec(query, id)
	if err != nil {
		return fmt.Errorf("failed to delete connection: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("connection not found")
	}

	return nil
}

// ==================== Confidence Score Operations ====================

func (r *MCPAttestationRepository) UpdateMCPConfidenceScore(
	mcpServerID uuid.UUID,
	score float64,
	attestationCount int,
	lastAttestedAt time.Time,
) error {
	query := `
		UPDATE mcp_servers
		SET
			confidence_score = $1,
			attestation_count = $2,
			last_attested_at = $3,
			updated_at = $4
		WHERE id = $5
	`

	result, err := r.db.Exec(
		query,
		score,
		attestationCount,
		lastAttestedAt,
		time.Now().UTC(),
		mcpServerID,
	)

	if err != nil {
		return fmt.Errorf("failed to update confidence score: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("mcp server not found")
	}

	return nil
}

// UpdateMCPVerificationStatus updates the MCP server status when multi-agent consensus is reached
// This is called when enough unique agents have attested to the server's authenticity.
// consensus_verified_at records that the verification came from consensus, which is what lets
// WithdrawConsensusVerification take it back when the attestations stop agreeing.
func (r *MCPAttestationRepository) UpdateMCPVerificationStatus(
	mcpServerID uuid.UUID,
	status string,
	isVerified bool,
) error {
	query := `
		UPDATE mcp_servers
		SET
			status = $1,
			is_verified = $2,
			last_verified_at = CASE WHEN $2 = true THEN $4 ELSE last_verified_at END,
			consensus_verified_at = CASE WHEN $2 = true THEN $4 ELSE NULL END,
			updated_at = $4
		WHERE id = $3
	`

	result, err := r.db.Exec(
		query,
		status,
		isVerified,
		mcpServerID,
		time.Now().UTC(),
	)

	if err != nil {
		return fmt.Errorf("failed to update verification status: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("mcp server not found")
	}

	return nil
}

// WithdrawConsensusVerification returns a server that multi-agent consensus verified to pending.
// It reports false and changes nothing when the server is not verified, or when its verification
// came from SDK registration or challenge-response verification: only consensus sets
// consensus_verified_at, and those verifications do not rest on what the attestations report.
func (r *MCPAttestationRepository) WithdrawConsensusVerification(mcpServerID uuid.UUID) (bool, error) {
	query := `
		UPDATE mcp_servers
		SET
			status = $1,
			is_verified = false,
			consensus_verified_at = NULL,
			updated_at = $2
		WHERE id = $3
		  AND status = $4
		  AND consensus_verified_at IS NOT NULL
	`

	result, err := r.db.Exec(
		query,
		string(domain.MCPServerStatusPending),
		time.Now().UTC(),
		mcpServerID,
		string(domain.MCPServerStatusVerified),
	)
	if err != nil {
		return false, fmt.Errorf("failed to withdraw consensus verification: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to read withdrawn consensus verification: %w", err)
	}
	return rows > 0, nil
}

// ListConsensusVerifiedMCPServerIDs returns every MCP server, across all organizations, that is
// verified through multi-agent consensus. Rechecking those servers is a system task, not a tenant
// request.
func (r *MCPAttestationRepository) ListConsensusVerifiedMCPServerIDs() ([]uuid.UUID, error) {
	query := `
		SELECT id
		FROM mcp_servers
		WHERE status = $1
		  AND consensus_verified_at IS NOT NULL
		ORDER BY id
	`

	rows, err := r.db.Query(query, string(domain.MCPServerStatusVerified))
	if err != nil {
		return nil, fmt.Errorf("failed to list consensus-verified MCP servers: %w", err)
	}
	defer rows.Close()

	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("failed to scan consensus-verified MCP server: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list consensus-verified MCP servers: %w", err)
	}
	return ids, nil
}

// GetUniqueAttestingAgentCount returns the number of unique agents that have attested an MCP server
// Only counts valid SDK attestations (not manual attestations or expired ones), and only those of
// agents in good standing: an agent whose status does not permit authentication
// (domain.AgentStatusPermitsAuth) is not counted while it is in that status. The statuses are
// passed as a parameter from domain.AgentStatusNamesPermittingAuth, so the rule has one home.
// A suspended agent's attestations stay valid and count again when it is reactivated.
func (r *MCPAttestationRepository) GetUniqueAttestingAgentCount(mcpServerID uuid.UUID) (int, error) {
	query := `
		SELECT COUNT(DISTINCT ma.agent_id)
		FROM mcp_attestations ma
		JOIN agents a ON ma.agent_id = a.id
		WHERE ma.mcp_server_id = $1
		  AND ma.agent_id IS NOT NULL
		  AND ma.is_valid = true
		  AND ma.expires_at > NOW()
		  AND ma.signature != 'manual-attestation'
		  AND a.status = ANY($2)
	`

	var count int
	err := r.db.QueryRow(query, mcpServerID, pq.Array(domain.AgentStatusNamesPermittingAuth())).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count unique attesting agents: %w", err)
	}

	return count, nil
}

// GetUniqueAgentOwnerCount returns the number of unique agent owners who have attested an MCP server
// This ensures attestations come from truly independent sources (different users). It counts the
// owners of the same agents GetUniqueAttestingAgentCount counts: those in good standing.
func (r *MCPAttestationRepository) GetUniqueAgentOwnerCount(mcpServerID uuid.UUID) (int, error) {
	query := `
		SELECT COUNT(DISTINCT a.created_by)
		FROM mcp_attestations ma
		JOIN agents a ON ma.agent_id = a.id
		WHERE ma.mcp_server_id = $1
		  AND ma.agent_id IS NOT NULL
		  AND ma.is_valid = true
		  AND ma.expires_at > NOW()
		  AND ma.signature != 'manual-attestation'
		  AND a.status = ANY($2)
	`

	var count int
	err := r.db.QueryRow(query, mcpServerID, pq.Array(domain.AgentStatusNamesPermittingAuth())).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count unique agent owners: %w", err)
	}

	return count, nil
}

// ==================== Attestation Challenge Operations (Proof of Key Possession) ====================

// CreateChallenge creates a new attestation challenge for an agent
func (r *MCPAttestationRepository) CreateChallenge(challenge *domain.AttestationChallenge) error {
	query := `
		INSERT INTO attestation_challenges (
			id, challenge, agent_id, mcp_server_id, expires_at, created_at
		) VALUES ($1, $2, $3, $4, $5, $6)
	`

	_, err := r.db.Exec(
		query,
		challenge.ID,
		challenge.Challenge,
		challenge.AgentID,
		challenge.MCPServerID,
		challenge.ExpiresAt,
		challenge.CreatedAt,
	)

	if err != nil {
		return fmt.Errorf("failed to create attestation challenge: %w", err)
	}

	return nil
}

// GetChallengeByValue retrieves a challenge by its nonce value
func (r *MCPAttestationRepository) GetChallengeByValue(challenge string) (*domain.AttestationChallenge, error) {
	query := `
		SELECT id, challenge, agent_id, mcp_server_id, expires_at, used_at, created_at
		FROM attestation_challenges
		WHERE challenge = $1
	`

	row := r.db.QueryRow(query, challenge)

	var c domain.AttestationChallenge
	err := row.Scan(
		&c.ID,
		&c.Challenge,
		&c.AgentID,
		&c.MCPServerID,
		&c.ExpiresAt,
		&c.UsedAt,
		&c.CreatedAt,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("challenge not found")
		}
		return nil, fmt.Errorf("failed to get challenge: %w", err)
	}

	return &c, nil
}

// MarkChallengeUsed marks a challenge as used (prevents replay attacks)
func (r *MCPAttestationRepository) MarkChallengeUsed(challengeID uuid.UUID) error {
	query := `
		UPDATE attestation_challenges
		SET used_at = $1
		WHERE id = $2 AND used_at IS NULL
	`

	result, err := r.db.Exec(query, time.Now().UTC(), challengeID)
	if err != nil {
		return fmt.Errorf("failed to mark challenge as used: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("challenge already used or not found")
	}

	return nil
}

// CleanupExpiredChallenges removes challenges that are expired or have been used
func (r *MCPAttestationRepository) CleanupExpiredChallenges() (int64, error) {
	query := `
		DELETE FROM attestation_challenges
		WHERE expires_at < $1 OR used_at IS NOT NULL
	`

	// Delete challenges expired more than 1 hour ago (buffer for grace period)
	cutoff := time.Now().UTC().Add(-1 * time.Hour)
	result, err := r.db.Exec(query, cutoff)
	if err != nil {
		return 0, fmt.Errorf("failed to cleanup challenges: %w", err)
	}

	return result.RowsAffected()
}
