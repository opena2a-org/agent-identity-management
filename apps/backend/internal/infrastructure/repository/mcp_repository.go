package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

type MCPServerRepository struct {
	db *sql.DB
}

func NewMCPServerRepository(db *sql.DB) *MCPServerRepository {
	return &MCPServerRepository{db: db}
}

func (r *MCPServerRepository) Create(server *domain.MCPServer) error {
	query := `
		INSERT INTO mcp_servers (
			id, organization_id, name, description, url, version,
			public_key, status, is_verified, verification_url,
			capabilities, trust_score, registered_by_agent, created_by,
			created_by_name, created_by_email, created_by_sdk_token_id, created_by_api_key_id,
			created_at, updated_at, package_ecosystem, package_name
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
		RETURNING id, created_at, updated_at
	`

	// Marshal capabilities to JSON (database uses JSONB, not text array)
	capabilitiesJSON, err := json.Marshal(server.Capabilities)
	if err != nil {
		return fmt.Errorf("failed to marshal capabilities: %w", err)
	}

	err = r.db.QueryRow(
		query,
		server.ID,
		server.OrganizationID,
		server.Name,
		server.Description,
		server.URL,
		server.Version,
		server.PublicKey,
		server.Status,
		server.IsVerified,
		server.VerificationURL,
		capabilitiesJSON, // Use JSON bytes instead of pq.Array
		server.TrustScore,
		server.RegisteredByAgent,   // Can be nil for user-registered servers
		userRef(server.CreatedBy),  // User who created this server; NULL for none
		server.CreatedByName,       // ✅ Audit trail: creator name
		server.CreatedByEmail,      // ✅ Audit trail: creator email
		server.CreatedBySDKTokenID, // ✅ SDK token tracking
		server.CreatedByAPIKeyID,   // ✅ API key tracking
		time.Now().UTC(),
		time.Now().UTC(),
		server.PackageEcosystem, // Empty for a server that names no package
		server.PackageName,
	).Scan(&server.ID, &server.CreatedAt, &server.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create mcp server: %w", err)
	}

	return nil
}

func (r *MCPServerRepository) GetByID(id uuid.UUID) (*domain.MCPServer, error) {
	return getMCPServerByID(r.db, id)
}

// mcpServerRowReader is the part of *sql.DB and *sql.Tx getMCPServerByID reads through.
type mcpServerRowReader interface {
	QueryRow(query string, args ...interface{}) *sql.Row
}

// getMCPServerByID reads one server row, on the pool or inside a transaction.
func getMCPServerByID(q mcpServerRowReader, id uuid.UUID) (*domain.MCPServer, error) {
	query := `
		SELECT
			id, organization_id, name, description, url, version,
			public_key, status, is_verified, last_verified_at, verification_url,
			capabilities, trust_score, registered_by_agent, created_by, created_at, updated_at,
			verification_method, attestation_count, confidence_score, last_attested_at,
			COALESCE(created_by_name, ''), COALESCE(created_by_email, ''), created_by_sdk_token_id, created_by_api_key_id,
			updated_by, COALESCE(updated_by_name, ''), COALESCE(updated_by_email, ''),
			package_ecosystem, package_name
		FROM mcp_servers
		WHERE id = $1
	`

	server := &domain.MCPServer{}
	capabilitiesJSON := make([]byte, 0)
	var description sql.NullString
	var version sql.NullString
	var publicKey sql.NullString
	var verificationURL sql.NullString
	var createdBySDKTokenID sql.NullString
	var createdByAPIKeyID sql.NullString
	var updatedBy sql.NullString

	err := q.QueryRow(query, id).Scan(
		&server.ID,
		&server.OrganizationID,
		&server.Name,
		&description,
		&server.URL,
		&version,
		&publicKey,
		&server.Status,
		&server.IsVerified,
		&server.LastVerifiedAt,
		&verificationURL,
		&capabilitiesJSON, // Read as JSON bytes
		&server.TrustScore,
		&server.RegisteredByAgent,
		&server.CreatedBy,
		&server.CreatedAt,
		&server.UpdatedAt,
		&server.VerificationMethod,
		&server.AttestationCount,
		&server.ConfidenceScore,
		&server.LastAttestedAt,
		&server.CreatedByName,
		&server.CreatedByEmail,
		&createdBySDKTokenID,
		&createdByAPIKeyID,
		&updatedBy,
		&server.UpdatedByName,
		&server.UpdatedByEmail,
		&server.PackageEcosystem,
		&server.PackageName,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("mcp server not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get mcp server: %w", err)
	}

	// Convert nullable fields
	if description.Valid {
		server.Description = description.String
	}
	if version.Valid {
		server.Version = version.String
	}
	if publicKey.Valid {
		server.PublicKey = publicKey.String
	}
	if verificationURL.Valid {
		server.VerificationURL = verificationURL.String
	}
	if createdBySDKTokenID.Valid {
		sdkTokenID, _ := uuid.Parse(createdBySDKTokenID.String)
		server.CreatedBySDKTokenID = &sdkTokenID
	}
	if createdByAPIKeyID.Valid {
		apiKeyID, _ := uuid.Parse(createdByAPIKeyID.String)
		server.CreatedByAPIKeyID = &apiKeyID
	}
	if updatedBy.Valid {
		uid, _ := uuid.Parse(updatedBy.String)
		server.UpdatedBy = &uid
	}

	// Unmarshal capabilities from JSONB
	if len(capabilitiesJSON) > 0 {
		if err := json.Unmarshal(capabilitiesJSON, &server.Capabilities); err != nil {
			return nil, fmt.Errorf("failed to unmarshal capabilities: %w", err)
		}
	}

	return server, nil
}

func (r *MCPServerRepository) GetByOrganization(orgID uuid.UUID) ([]*domain.MCPServer, error) {
	query := `
		SELECT
			m.id, m.organization_id, m.name, m.description, m.url, m.version,
			m.public_key, m.status, m.is_verified, m.last_verified_at, m.verification_url,
			m.capabilities, m.trust_score, m.registered_by_agent, m.created_by, m.created_at, m.updated_at,
			m.verification_method, m.attestation_count, m.confidence_score, m.last_attested_at,
			COALESCE(COUNT(v.id), 0) AS verification_count,
			m.package_ecosystem, m.package_name
		FROM mcp_servers m
		LEFT JOIN verification_events v ON v.mcp_server_id = m.id
		WHERE m.organization_id = $1
		GROUP BY m.id, m.organization_id, m.name, m.description, m.url, m.version,
			m.public_key, m.status, m.is_verified, m.last_verified_at, m.verification_url,
			m.capabilities, m.trust_score, m.registered_by_agent, m.created_by, m.created_at, m.updated_at,
			m.verification_method, m.attestation_count, m.confidence_score, m.last_attested_at,
			m.package_ecosystem, m.package_name
		ORDER BY m.created_at DESC
	`

	rows, err := r.db.Query(query, orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to list mcp servers: %w", err)
	}
	defer rows.Close()

	servers := make([]*domain.MCPServer, 0)
	for rows.Next() {
		server := &domain.MCPServer{}
		capabilitiesJSON := make([]byte, 0)
		var description sql.NullString
		var version sql.NullString
		var publicKey sql.NullString
		var verificationURL sql.NullString

		err := rows.Scan(
			&server.ID,
			&server.OrganizationID,
			&server.Name,
			&description,
			&server.URL,
			&version,
			&publicKey,
			&server.Status,
			&server.IsVerified,
			&server.LastVerifiedAt,
			&verificationURL,
			&capabilitiesJSON, // Read as JSON bytes
			&server.TrustScore,
			&server.RegisteredByAgent,
			&server.CreatedBy,
			&server.CreatedAt,
			&server.UpdatedAt,
			&server.VerificationMethod,
			&server.AttestationCount,
			&server.ConfidenceScore,
			&server.LastAttestedAt,
			&server.VerificationCount,
			&server.PackageEcosystem,
			&server.PackageName,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan mcp server: %w", err)
		}

		// Convert nullable fields
		if description.Valid {
			server.Description = description.String
		}
		if version.Valid {
			server.Version = version.String
		}
		if publicKey.Valid {
			server.PublicKey = publicKey.String
		}
		if verificationURL.Valid {
			server.VerificationURL = verificationURL.String
		}

		// Unmarshal capabilities from JSONB
		if len(capabilitiesJSON) > 0 {
			if err := json.Unmarshal(capabilitiesJSON, &server.Capabilities); err != nil {
				return nil, fmt.Errorf("failed to unmarshal capabilities: %w", err)
			}
		}

		servers = append(servers, server)
	}

	return servers, nil
}

// GetByURL returns the MCP server matching the URL within the given
// organization. The org filter is the security guarantee — the
// mcp_servers table has UNIQUE(organization_id, url), so the same URL
// can legally exist in multiple organizations; a nil-org lookup would
// leak cross-tenant existence (defect #40).
func (r *MCPServerRepository) GetByURL(url string, orgID uuid.UUID) (*domain.MCPServer, error) {
	query := `
		SELECT
			id, organization_id, name, description, url, version,
			public_key, status, is_verified, last_verified_at, verification_url,
			capabilities, trust_score, registered_by_agent, created_by, created_at, updated_at,
			verification_method, attestation_count, confidence_score, last_attested_at,
			package_ecosystem, package_name
		FROM mcp_servers
		WHERE url = $1 AND organization_id = $2
	`

	server := &domain.MCPServer{}
	capabilitiesJSON := make([]byte, 0)
	var description sql.NullString
	var version sql.NullString
	var publicKey sql.NullString
	var verificationURL sql.NullString

	err := r.db.QueryRow(query, url, orgID).Scan(
		&server.ID,
		&server.OrganizationID,
		&server.Name,
		&description,
		&server.URL,
		&version,
		&publicKey,
		&server.Status,
		&server.IsVerified,
		&server.LastVerifiedAt,
		&verificationURL,
		&capabilitiesJSON, // Read as JSON bytes
		&server.TrustScore,
		&server.RegisteredByAgent,
		&server.CreatedBy,
		&server.CreatedAt,
		&server.UpdatedAt,
		&server.VerificationMethod,
		&server.AttestationCount,
		&server.ConfidenceScore,
		&server.LastAttestedAt,
		&server.PackageEcosystem,
		&server.PackageName,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("mcp server not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get mcp server: %w", err)
	}

	// Convert nullable fields
	if description.Valid {
		server.Description = description.String
	}
	if version.Valid {
		server.Version = version.String
	}
	if publicKey.Valid {
		server.PublicKey = publicKey.String
	}
	if verificationURL.Valid {
		server.VerificationURL = verificationURL.String
	}

	// Unmarshal capabilities from JSONB
	if len(capabilitiesJSON) > 0 {
		if err := json.Unmarshal(capabilitiesJSON, &server.Capabilities); err != nil {
			return nil, fmt.Errorf("failed to unmarshal capabilities: %w", err)
		}
	}

	return server, nil
}

// GetByName retrieves an MCP server by name within an organization
// This allows SDK clients to check if capabilities are cached before running discovery
func (r *MCPServerRepository) GetByName(orgID uuid.UUID, name string) (*domain.MCPServer, error) {
	query := `
		SELECT
			id, organization_id, name, description, url, version,
			public_key, status, is_verified, last_verified_at, verification_url,
			capabilities, trust_score, registered_by_agent, created_by, created_at, updated_at,
			verification_method, attestation_count, confidence_score, last_attested_at,
			package_ecosystem, package_name
		FROM mcp_servers
		WHERE organization_id = $1 AND name = $2
	`

	server := &domain.MCPServer{}
	capabilitiesJSON := make([]byte, 0)
	var description sql.NullString
	var version sql.NullString
	var publicKey sql.NullString
	var verificationURL sql.NullString

	err := r.db.QueryRow(query, orgID, name).Scan(
		&server.ID,
		&server.OrganizationID,
		&server.Name,
		&description,
		&server.URL,
		&version,
		&publicKey,
		&server.Status,
		&server.IsVerified,
		&server.LastVerifiedAt,
		&verificationURL,
		&capabilitiesJSON,
		&server.TrustScore,
		&server.RegisteredByAgent,
		&server.CreatedBy,
		&server.CreatedAt,
		&server.UpdatedAt,
		&server.VerificationMethod,
		&server.AttestationCount,
		&server.ConfidenceScore,
		&server.LastAttestedAt,
		&server.PackageEcosystem,
		&server.PackageName,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("mcp server not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get mcp server: %w", err)
	}

	// Convert nullable fields
	if description.Valid {
		server.Description = description.String
	}
	if version.Valid {
		server.Version = version.String
	}
	if publicKey.Valid {
		server.PublicKey = publicKey.String
	}
	if verificationURL.Valid {
		server.VerificationURL = verificationURL.String
	}

	// Unmarshal capabilities from JSONB
	if len(capabilitiesJSON) > 0 {
		if err := json.Unmarshal(capabilitiesJSON, &server.Capabilities); err != nil {
			return nil, fmt.Errorf("failed to unmarshal capabilities: %w", err)
		}
	}

	return server, nil
}

// Update writes the caller-editable fields of an MCP server.
//
// `trust_score` is deliberately NOT in the SET list, and must not be added back.
// It is a denormalized cache of `mcp_trust_scores.score`. `Create` seeds it once
// at row creation; from then on the only thing that CHANGES it is the migration
// 094 trigger `mirror_mcp_trust_score_to_server`, which fires when the 8-factor
// calculator inserts a new score row. Callers of Update patch an
// unrelated field (a description, a version, a capability list) from an in-memory
// snapshot they fetched earlier; including `trust_score` here made every one of
// them write back whatever value that snapshot happened to hold. When the snapshot
// was stale, that reverted the calculated cache AND fired
// `mcp_trust_score_change_trigger` (migration 051), inserting a
// `mcp_trust_score_history` row labelled `automated_recalculation` — an audit
// record of a security event that never happened. Migration 104's own header names
// that fabrication as worse than the defect it was fixing.
//
// A server's score is changed by calculating one, never by saving a row.
// Regression test: `mcp_update_trust_score_integration_test.go`.
//
// `status`, `is_verified` and `last_verified_at` are not in the SET list either,
// for the same reason. After Create, a server's verification is written by
// VerifyServer, UpdateMCPVerificationStatus and WithdrawConsensusVerification,
// each in one statement. Written here from a snapshot read before a consensus withdrawal,
// they put the server back to verified with `consensus_verified_at` NULL, which
// neither a later disagreeing attestation nor the startup recheck withdraws.
// Regression test: `mcp_update_verification_test.go`.
//
// `package_ecosystem` and `package_name` are not in the SET list: no caller of
// Update edits them. They are written by Create and by
// UpdateWithdrawingVerification.
func (r *MCPServerRepository) Update(server *domain.MCPServer) error {
	query := `
		UPDATE mcp_servers
		SET
			name = $1,
			description = $2,
			url = $3,
			version = $4,
			public_key = $5,
			verification_url = $6,
			capabilities = $7,
			updated_at = $8
		WHERE id = $9
		RETURNING updated_at
	`

	// Marshal capabilities to JSON
	capabilitiesJSON, err := json.Marshal(server.Capabilities)
	if err != nil {
		return fmt.Errorf("failed to marshal capabilities: %w", err)
	}

	err = r.db.QueryRow(
		query,
		server.Name,
		server.Description,
		server.URL,
		server.Version,
		server.PublicKey,
		server.VerificationURL,
		capabilitiesJSON, // Use JSON bytes
		time.Now().UTC(),
		server.ID,
	).Scan(&server.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to update mcp server: %w", err)
	}

	return nil
}

// UpdateWithdrawingVerification writes the same eight columns as Update, and
// the package ecosystem and package name, and, in the same transaction, withdraws the server's verification when the write
// changes what the verification was about: the URL, the public key or the
// verification URL. MCPService.UpdateMCPServer is its only caller.
//
// A verification says that one endpoint answered with one key (a manager's
// challenge check, a registration by an agent), or that agents attested the
// endpoint as it was (consensus). When one of the three columns changes, the
// statement sets `status` to pending, `is_verified` to false and
// `consensus_verified_at` to NULL, whichever of the three ways verified the
// server, and every still-valid attestation of the server is marked not valid:
// each is a statement about the endpoint that was replaced. With no valid
// attestation left, `attestation_count` and `confidence_score`, which describe
// the valid attestations, are set to zero in the same statement.
//
// The comparison is made inside the UPDATE against the stored columns, not
// against the copy the caller read, and the row is locked first, so the values
// compared are the values replaced. A NULL public key or verification URL and
// the empty text are the same value here, as they are when the row is read. A
// write that changes none of the three leaves the verification columns as they
// are, so the rule in the comment on Update holds: nothing is written from the
// caller's copy of `status`, `is_verified` or `last_verified_at`. A status other
// than verified is never changed, so a pending server stays pending.
//
// The package ecosystem and package name are written as the caller's copy holds
// them. They say which package the server is published as, not where it
// answers, so a change of either withdraws nothing.
//
// `trust_score` and `last_verified_at` are never written here. The caller
// recalculates the score through the calculator after a withdrawal.
//
// It returns the row as stored and what the write replaced. If any statement
// fails nothing is changed. A server id with no row answers "mcp server not
// found", as GetByID does.
func (r *MCPServerRepository) UpdateWithdrawingVerification(ctx context.Context, server *domain.MCPServer) (*domain.MCPServerUpdateOutcome, error) {
	capabilitiesJSON, err := json.Marshal(server.Capabilities)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal capabilities: %w", err)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to update mcp server: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Lock the row and read what it holds now. The comparisons are made by the
	// database on the locked row, here and again in the UPDATE below.
	outcome := &domain.MCPServerUpdateOutcome{}
	var wasVerified bool
	err = tx.QueryRowContext(ctx, `
		SELECT
			url,
			COALESCE(public_key, ''),
			COALESCE(verification_url, ''),
			url IS DISTINCT FROM $2::text,
			COALESCE(public_key, '') IS DISTINCT FROM $3::text,
			COALESCE(verification_url, '') IS DISTINCT FROM $4::text,
			status = $5::text
		FROM mcp_servers
		WHERE id = $1
		FOR UPDATE
	`, server.ID, server.URL, server.PublicKey, server.VerificationURL, string(domain.MCPServerStatusVerified)).Scan(
		&outcome.PreviousURL,
		&outcome.PreviousPublicKey,
		&outcome.PreviousVerificationURL,
		&outcome.URLChanged,
		&outcome.PublicKeyChanged,
		&outcome.VerificationURLChanged,
		&wasVerified,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("mcp server not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to update mcp server: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE mcp_servers
		SET
			name = $1,
			description = $2,
			url = $3::text,
			version = $4,
			public_key = $5::text,
			verification_url = $6::text,
			capabilities = $7,
			updated_at = $8,
			package_ecosystem = $12,
			package_name = $13,
			status = CASE
				WHEN status = $10::text AND (url IS DISTINCT FROM $3::text
					OR COALESCE(public_key, '') IS DISTINCT FROM $5::text
					OR COALESCE(verification_url, '') IS DISTINCT FROM $6::text)
				THEN $11::text ELSE status END,
			is_verified = CASE
				WHEN url IS DISTINCT FROM $3::text
					OR COALESCE(public_key, '') IS DISTINCT FROM $5::text
					OR COALESCE(verification_url, '') IS DISTINCT FROM $6::text
				THEN false ELSE is_verified END,
			consensus_verified_at = CASE
				WHEN url IS DISTINCT FROM $3::text
					OR COALESCE(public_key, '') IS DISTINCT FROM $5::text
					OR COALESCE(verification_url, '') IS DISTINCT FROM $6::text
				THEN NULL ELSE consensus_verified_at END,
			attestation_count = CASE
				WHEN url IS DISTINCT FROM $3::text
					OR COALESCE(public_key, '') IS DISTINCT FROM $5::text
					OR COALESCE(verification_url, '') IS DISTINCT FROM $6::text
				THEN 0 ELSE attestation_count END,
			confidence_score = CASE
				WHEN url IS DISTINCT FROM $3::text
					OR COALESCE(public_key, '') IS DISTINCT FROM $5::text
					OR COALESCE(verification_url, '') IS DISTINCT FROM $6::text
				THEN 0 ELSE confidence_score END
		WHERE id = $9
	`,
		server.Name,
		server.Description,
		server.URL,
		server.Version,
		server.PublicKey,
		server.VerificationURL,
		capabilitiesJSON,
		time.Now().UTC(),
		server.ID,
		string(domain.MCPServerStatusVerified),
		string(domain.MCPServerStatusPending),
		server.PackageEcosystem,
		server.PackageName,
	); err != nil {
		return nil, fmt.Errorf("failed to update mcp server: %w", err)
	}

	if outcome.EndpointChanged() {
		result, err := tx.ExecContext(ctx, `
			UPDATE mcp_attestations
			SET is_valid = false
			WHERE mcp_server_id = $1
			  AND is_valid = true
		`, server.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to invalidate attestations of mcp server: %w", err)
		}
		invalidated, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("failed to invalidate attestations of mcp server: %w", err)
		}
		outcome.AttestationsInvalidated = int(invalidated)
		outcome.VerificationWithdrawn = wasVerified
	}

	stored, err := getMCPServerByID(tx, server.ID)
	if err != nil {
		return nil, err
	}
	outcome.Server = stored

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to update mcp server: %w", err)
	}
	return outcome, nil
}

func (r *MCPServerRepository) Delete(id uuid.UUID) error {
	query := `DELETE FROM mcp_servers WHERE id = $1`

	result, err := r.db.Exec(query, id)
	if err != nil {
		return fmt.Errorf("failed to delete mcp server: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("mcp server not found")
	}

	return nil
}

// ListAllIDs returns the ID of every MCP server in every organization, in one
// query. It is for system tasks such as the one-time rescoring pass, never for
// a tenant request. One query rather than LIMIT/OFFSET pages, because a page
// boundary between servers with the same created_at can skip a server.
func (r *MCPServerRepository) ListAllIDs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM mcp_servers ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("failed to list mcp server ids: %w", err)
	}
	defer rows.Close()

	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("failed to scan mcp server id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list mcp server ids: %w", err)
	}

	return ids, nil
}

func (r *MCPServerRepository) List(limit, offset int) ([]*domain.MCPServer, error) {
	query := `
		SELECT
			id, organization_id, name, description, url, version,
			public_key, status, is_verified, last_verified_at, verification_url,
			capabilities, trust_score, registered_by_agent, created_by, created_at, updated_at,
			package_ecosystem, package_name
		FROM mcp_servers
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`

	rows, err := r.db.Query(query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to list mcp servers: %w", err)
	}
	defer rows.Close()

	servers := make([]*domain.MCPServer, 0)
	for rows.Next() {
		server := &domain.MCPServer{}
		capabilitiesJSON := make([]byte, 0)
		var description sql.NullString
		var version sql.NullString
		var publicKey sql.NullString
		var verificationURL sql.NullString

		err := rows.Scan(
			&server.ID,
			&server.OrganizationID,
			&server.Name,
			&description,
			&server.URL,
			&version,
			&publicKey,
			&server.Status,
			&server.IsVerified,
			&server.LastVerifiedAt,
			&verificationURL,
			&capabilitiesJSON, // Read as JSON bytes
			&server.TrustScore,
			&server.RegisteredByAgent,
			&server.CreatedBy,
			&server.CreatedAt,
			&server.UpdatedAt,
			&server.PackageEcosystem,
			&server.PackageName,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan mcp server: %w", err)
		}

		// Convert nullable fields
		if description.Valid {
			server.Description = description.String
		}
		if version.Valid {
			server.Version = version.String
		}
		if publicKey.Valid {
			server.PublicKey = publicKey.String
		}
		if verificationURL.Valid {
			server.VerificationURL = verificationURL.String
		}

		// Unmarshal capabilities from JSONB
		if len(capabilitiesJSON) > 0 {
			if err := json.Unmarshal(capabilitiesJSON, &server.Capabilities); err != nil {
				return nil, fmt.Errorf("failed to unmarshal capabilities: %w", err)
			}
		}

		servers = append(servers, server)
	}

	return servers, nil
}

func (r *MCPServerRepository) GetVerificationStatus(id uuid.UUID) (*domain.MCPServerVerificationStatus, error) {
	query := `
		SELECT
			id,
			is_verified,
			last_verified_at,
			trust_score,
			status,
			(SELECT COUNT(*) FROM mcp_server_keys WHERE server_id = $1) as public_key_count
		FROM mcp_servers
		WHERE id = $1
	`

	status := &domain.MCPServerVerificationStatus{}

	err := r.db.QueryRow(query, id).Scan(
		&status.ServerID,
		&status.IsVerified,
		&status.LastVerifiedAt,
		&status.TrustScore,
		&status.Status,
		&status.PublicKeyCount,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("mcp server not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get verification status: %w", err)
	}

	return status, nil
}

// AddPublicKey adds a public key to an MCP server
func (r *MCPServerRepository) AddPublicKey(ctx context.Context, serverID uuid.UUID, publicKey string, keyType string) error {
	query := `
		INSERT INTO mcp_server_keys (id, server_id, public_key, key_type, created_at)
		VALUES ($1, $2, $3, $4, $5)
	`

	_, err := r.db.ExecContext(
		ctx,
		query,
		uuid.New(),
		serverID,
		publicKey,
		keyType,
		time.Now().UTC(),
	)

	if err != nil {
		return fmt.Errorf("failed to add public key: %w", err)
	}

	return nil
}

// VerifyServer performs cryptographic verification of an MCP server
func (r *MCPServerRepository) VerifyServer(ctx context.Context, serverID uuid.UUID) error {
	// Update server verification status. The verification now rests on the server's signed
	// challenge, so the consensus marker is cleared: attestations that later disagree do not
	// withdraw it.
	query := `
		UPDATE mcp_servers
		SET
			is_verified = true,
			last_verified_at = $1,
			status = $2,
			consensus_verified_at = NULL,
			updated_at = $1
		WHERE id = $3
	`

	_, err := r.db.ExecContext(
		ctx,
		query,
		time.Now().UTC(),
		domain.MCPServerStatusVerified,
		serverID,
	)

	if err != nil {
		return fmt.Errorf("failed to verify server: %w", err)
	}

	return nil
}
