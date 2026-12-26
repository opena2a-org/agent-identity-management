package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// maxRegistrationMetadataBytes bounds the metadata column: every current
// producer (signup profile, access-request reason) stays well under this, and
// registration requests originate from unauthenticated endpoints, so an
// unbounded write here would be a storage-abuse vector.
const maxRegistrationMetadataBytes = 16 * 1024

// marshalRegistrationMetadata converts the metadata map to a JSONB parameter
// (NULL when empty).
func marshalRegistrationMetadata(m map[string]interface{}) (interface{}, error) {
	if len(m) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal registration metadata: %w", err)
	}
	if len(raw) > maxRegistrationMetadataBytes {
		return nil, fmt.Errorf("registration metadata exceeds %d bytes", maxRegistrationMetadataBytes)
	}
	return raw, nil
}

// unmarshalRegistrationMetadata converts a scanned JSONB value back to a map
// (nil when the column is NULL).
func unmarshalRegistrationMetadata(raw []byte) (map[string]interface{}, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("failed to unmarshal registration metadata: %w", err)
	}
	return m, nil
}

type OAuthRepositoryPostgres struct {
	db *sqlx.DB
}

func NewOAuthRepositoryPostgres(db *sqlx.DB) *OAuthRepositoryPostgres {
	return &OAuthRepositoryPostgres{db: db}
}

// Registration requests

func (r *OAuthRepositoryPostgres) CreateRegistrationRequest(ctx context.Context, req *domain.UserRegistrationRequest) error {
	// Note: OAuth columns have been removed from the schema
	// This repository now only handles email/password registrations
	query := `
		INSERT INTO user_registration_requests (
			id, email, first_name, last_name,
			organization_id, status, requested_at,
			password_hash, metadata, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
		)
	`

	metadata, err := marshalRegistrationMetadata(req.Metadata)
	if err != nil {
		return err
	}

	_, err = r.db.ExecContext(ctx, query,
		req.ID,
		req.Email,
		req.FirstName,
		req.LastName,
		req.OrganizationID,
		req.Status,
		req.RequestedAt,
		req.PasswordHash,
		metadata,
		req.CreatedAt,
		req.UpdatedAt,
	)

	if err != nil {
		return fmt.Errorf("failed to create registration request: %w", err)
	}

	return nil
}

func (r *OAuthRepositoryPostgres) GetRegistrationRequest(ctx context.Context, id uuid.UUID) (*domain.UserRegistrationRequest, error) {
	query := `
		SELECT id, email, first_name, last_name,
			   organization_id, status, requested_at, reviewed_at, reviewed_by,
			   rejection_reason, password_hash, metadata, created_at, updated_at
		FROM user_registration_requests
		WHERE id = $1
	`

	var req domain.UserRegistrationRequest
	var metadataRaw []byte

	err := r.db.QueryRowContext(ctx, query, id).Scan(
		&req.ID,
		&req.Email,
		&req.FirstName,
		&req.LastName,
		&req.OrganizationID,
		&req.Status,
		&req.RequestedAt,
		&req.ReviewedAt,
		&req.ReviewedBy,
		&req.RejectionReason,
		&req.PasswordHash,
		&metadataRaw,
		&req.CreatedAt,
		&req.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("registration request not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get registration request: %w", err)
	}

	if req.Metadata, err = unmarshalRegistrationMetadata(metadataRaw); err != nil {
		return nil, err
	}

	return &req, nil
}

// registrationReviewScopeCondition is the organization condition of every
// query a reviewer's request runs on user_registration_requests. $%d is the
// reviewer's organization and $%d says whether the rows with no organization
// are in scope too.
const registrationReviewScopeCondition = `(organization_id = $%d OR ($%d AND organization_id IS NULL))`

// GetRegistrationRequestInScope reads one registration request by id, and only
// when it is inside the reviewer's scope. A row outside the scope and a row
// that does not exist both answer nil with no error, so the two cannot be told
// apart.
func (r *OAuthRepositoryPostgres) GetRegistrationRequestInScope(
	ctx context.Context,
	id uuid.UUID,
	scope domain.RegistrationReviewScope,
) (*domain.UserRegistrationRequest, error) {
	query := `
		SELECT id, email, first_name, last_name,
			   organization_id, status, requested_at, reviewed_at, reviewed_by,
			   rejection_reason, password_hash, metadata, created_at, updated_at
		FROM user_registration_requests
		WHERE id = $1 AND ` + fmt.Sprintf(registrationReviewScopeCondition, 2, 3)

	var req domain.UserRegistrationRequest
	var metadataRaw []byte

	err := r.db.QueryRowContext(ctx, query, id, scope.OrganizationID, scope.IncludeUnassigned).Scan(
		&req.ID,
		&req.Email,
		&req.FirstName,
		&req.LastName,
		&req.OrganizationID,
		&req.Status,
		&req.RequestedAt,
		&req.ReviewedAt,
		&req.ReviewedBy,
		&req.RejectionReason,
		&req.PasswordHash,
		&metadataRaw,
		&req.CreatedAt,
		&req.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get registration request: %w", err)
	}

	if req.Metadata, err = unmarshalRegistrationMetadata(metadataRaw); err != nil {
		return nil, err
	}

	return &req, nil
}

// CountOrganizationsWithUsers counts the organizations that hold at least one
// user row, of any status, soft-deleted rows included. An organization with no
// user has no administrator, so it is not counted: migration 013 creates one
// that stays empty when aim-bootstrap is given an organization of its own.
func (r *OAuthRepositoryPostgres) CountOrganizationsWithUsers(ctx context.Context) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT organization_id) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count organizations with users: %w", err)
	}
	return count, nil
}

// GetRegistrationRequestByOAuth is deprecated and no longer used (OAuth removed)
func (r *OAuthRepositoryPostgres) GetRegistrationRequestByOAuth(
	ctx context.Context,
	provider domain.OAuthProvider,
	providerUserID string,
) (*domain.UserRegistrationRequest, error) {
	// OAuth has been removed - this method is kept for interface compatibility
	// but will always return nil
	return nil, fmt.Errorf("OAuth registration is no longer supported")
}

func (r *OAuthRepositoryPostgres) GetRegistrationRequestByEmail(
	ctx context.Context,
	email string,
) (*domain.UserRegistrationRequest, error) {
	query := `
		SELECT id, email, first_name, last_name,
			   organization_id, status, requested_at, reviewed_at, reviewed_by,
			   rejection_reason, password_hash, metadata, created_at, updated_at
		FROM user_registration_requests
		WHERE email = $1 AND status = $2
		ORDER BY created_at DESC
		LIMIT 1
	`

	var req domain.UserRegistrationRequest
	var metadataRaw []byte

	err := r.db.QueryRowContext(ctx, query, email, domain.RegistrationStatusPending).Scan(
		&req.ID,
		&req.Email,
		&req.FirstName,
		&req.LastName,
		&req.OrganizationID,
		&req.Status,
		&req.RequestedAt,
		&req.ReviewedAt,
		&req.ReviewedBy,
		&req.RejectionReason,
		&req.PasswordHash,
		&metadataRaw,
		&req.CreatedAt,
		&req.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil // Not found is not an error
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get registration request: %w", err)
	}

	if req.Metadata, err = unmarshalRegistrationMetadata(metadataRaw); err != nil {
		return nil, err
	}

	return &req, nil
}

// GetRegistrationRequestByEmailAnyStatus retrieves a registration request by email (any status)
func (r *OAuthRepositoryPostgres) GetRegistrationRequestByEmailAnyStatus(
	ctx context.Context,
	email string,
) (*domain.UserRegistrationRequest, error) {
	query := `
		SELECT id, email, first_name, last_name,
			   organization_id, status, requested_at, reviewed_at, reviewed_by,
			   rejection_reason, password_hash, metadata, created_at, updated_at
		FROM user_registration_requests
		WHERE email = $1
		ORDER BY created_at DESC
		LIMIT 1
	`

	var req domain.UserRegistrationRequest
	var metadataRaw []byte

	err := r.db.QueryRowContext(ctx, query, email).Scan(
		&req.ID,
		&req.Email,
		&req.FirstName,
		&req.LastName,
		&req.OrganizationID,
		&req.Status,
		&req.RequestedAt,
		&req.ReviewedAt,
		&req.ReviewedBy,
		&req.RejectionReason,
		&req.PasswordHash,
		&metadataRaw,
		&req.CreatedAt,
		&req.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("registration request not found")
	}
	if err != nil {
		return nil, err
	}

	if req.Metadata, err = unmarshalRegistrationMetadata(metadataRaw); err != nil {
		return nil, err
	}

	return &req, nil
}

// ListPendingRegistrationRequests lists the pending registration requests
// inside the reviewer's scope: the rows of its organization, and the rows with
// no organization only when the scope includes them.
func (r *OAuthRepositoryPostgres) ListPendingRegistrationRequests(
	ctx context.Context,
	scope domain.RegistrationReviewScope,
	limit, offset int,
) ([]*domain.UserRegistrationRequest, int, error) {
	// Count total
	var total int
	countQuery := `
		SELECT COUNT(*)
		FROM user_registration_requests
		WHERE status = $1 AND ` + fmt.Sprintf(registrationReviewScopeCondition, 2, 3)
	if err := r.db.QueryRowContext(ctx, countQuery, domain.RegistrationStatusPending, scope.OrganizationID, scope.IncludeUnassigned).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count registration requests: %w", err)
	}

	// Get paginated results
	query := `
		SELECT id, email, first_name, last_name,
			   organization_id, status, requested_at, reviewed_at, reviewed_by,
			   rejection_reason, password_hash, metadata, created_at, updated_at
		FROM user_registration_requests
		WHERE status = $1 AND ` + fmt.Sprintf(registrationReviewScopeCondition, 2, 3) + `
		ORDER BY requested_at DESC
		LIMIT $4 OFFSET $5
	`

	rows, err := r.db.QueryContext(ctx, query, domain.RegistrationStatusPending, scope.OrganizationID, scope.IncludeUnassigned, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list registration requests: %w", err)
	}
	defer rows.Close()

	requests := make([]*domain.UserRegistrationRequest, 0)
	for rows.Next() {
		var req domain.UserRegistrationRequest
		var metadataRaw []byte

		err := rows.Scan(
			&req.ID,
			&req.Email,
			&req.FirstName,
			&req.LastName,
			&req.OrganizationID,
			&req.Status,
			&req.RequestedAt,
			&req.ReviewedAt,
			&req.ReviewedBy,
			&req.RejectionReason,
			&req.PasswordHash,
			&metadataRaw,
			&req.CreatedAt,
			&req.UpdatedAt,
		)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan registration request: %w", err)
		}

		if req.Metadata, err = unmarshalRegistrationMetadata(metadataRaw); err != nil {
			return nil, 0, err
		}

		requests = append(requests, &req)
	}

	return requests, total, nil
}

// DecideRegistrationRequestInScope writes a reviewer's decision on a pending
// registration request, and only when the row is inside the reviewer's scope.
// It reports whether a row was written: false means the request is outside the
// scope, does not exist, or is no longer pending.
func (r *OAuthRepositoryPostgres) DecideRegistrationRequestInScope(
	ctx context.Context,
	req *domain.UserRegistrationRequest,
	scope domain.RegistrationReviewScope,
) (bool, error) {
	query := `
		UPDATE user_registration_requests
		SET status = $1, reviewed_at = $2, reviewed_by = $3,
			rejection_reason = $4, updated_at = $5
		WHERE id = $6 AND status = $7 AND ` + fmt.Sprintf(registrationReviewScopeCondition, 8, 9)

	result, err := r.db.ExecContext(ctx, query,
		req.Status,
		req.ReviewedAt,
		req.ReviewedBy,
		req.RejectionReason,
		req.UpdatedAt,
		req.ID,
		domain.RegistrationStatusPending,
		scope.OrganizationID,
		scope.IncludeUnassigned,
	)
	if err != nil {
		return false, fmt.Errorf("failed to update registration request: %w", err)
	}
	written, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to update registration request: %w", err)
	}

	return written > 0, nil
}

// OAuth connection methods - deprecated (OAuth removed, oauth_connections table dropped)
// These methods are kept for interface compatibility but return errors

func (r *OAuthRepositoryPostgres) CreateOAuthConnection(ctx context.Context, conn *domain.OAuthConnection) error {
	return fmt.Errorf("OAuth connections are no longer supported")
}

func (r *OAuthRepositoryPostgres) GetOAuthConnection(
	ctx context.Context,
	provider domain.OAuthProvider,
	providerUserID string,
) (*domain.OAuthConnection, error) {
	return nil, fmt.Errorf("OAuth connections are no longer supported")
}

func (r *OAuthRepositoryPostgres) GetOAuthConnectionsByUser(ctx context.Context, userID uuid.UUID) ([]*domain.OAuthConnection, error) {
	return nil, fmt.Errorf("OAuth connections are no longer supported")
}

func (r *OAuthRepositoryPostgres) UpdateOAuthConnection(ctx context.Context, conn *domain.OAuthConnection) error {
	return fmt.Errorf("OAuth connections are no longer supported")
}

func (r *OAuthRepositoryPostgres) DeleteOAuthConnection(ctx context.Context, id uuid.UUID) error {
	return fmt.Errorf("OAuth connections are no longer supported")
}
