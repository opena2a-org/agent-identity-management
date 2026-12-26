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

// UserRepository implements domain.UserRepository
type UserRepository struct {
	db *sql.DB
}

// NewUserRepository creates a new user repository
func NewUserRepository(db *sql.DB) *UserRepository {
	return &UserRepository{db: db}
}

// Create creates a new user
func (r *UserRepository) Create(user *domain.User) error {
	query := `
		INSERT INTO users (id, organization_id, email, name, avatar_url, role, provider, provider_id, password_hash, status, force_password_change, approved_by, approved_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	`

	now := time.Now()

	// Only set ID if not already set
	if user.ID == uuid.Nil {
		user.ID = uuid.New()
	}

	// Only set timestamps if not already set
	if user.CreatedAt.IsZero() {
		user.CreatedAt = now
	}
	if user.UpdatedAt.IsZero() {
		user.UpdatedAt = now
	}

	// Default status to active if not set
	if user.Status == "" {
		user.Status = domain.UserStatusActive
	}

	_, err := r.db.Exec(query,
		user.ID,
		user.OrganizationID,
		user.Email,
		user.Name,
		user.AvatarURL,
		user.Role,
		user.Provider,   // Added provider
		user.ProviderID, // Added provider_id
		user.PasswordHash,
		user.Status,
		user.ForcePasswordChange,
		user.ApprovedBy,
		user.ApprovedAt,
		user.CreatedAt,
		user.UpdatedAt,
	)

	return err
}

// GetByID retrieves a user by ID
func (r *UserRepository) GetByID(id uuid.UUID) (*domain.User, error) {
	// deleted_at is load-bearing: User.CanHoldSession refuses soft-deleted
	// accounts at token refresh and recovery, and a predicate whose data path
	// never feeds the field it checks is a decoy control.
	// password_changed_at is load-bearing too: the refresh route and the
	// device grant refuse a session from before the last password change.
	query := `
		SELECT id, organization_id, email, name, avatar_url, role,
		       password_hash, force_password_change, last_login_at,
		       status, created_at, updated_at, approved_by, approved_at,
		       deleted_at, password_changed_at
		FROM users
		WHERE id = $1
	`

	user := &domain.User{}
	var status sql.NullString

	err := r.db.QueryRow(query, id).Scan(
		&user.ID,
		&user.OrganizationID,
		&user.Email,
		&user.Name,
		&user.AvatarURL,
		&user.Role,
		&user.PasswordHash,
		&user.ForcePasswordChange,
		&user.LastLoginAt,
		&status,
		&user.CreatedAt,
		&user.UpdatedAt,
		&user.ApprovedBy,
		&user.ApprovedAt,
		&user.DeletedAt,
		&user.PasswordChangedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("user not found")
	}
	if err != nil {
		return nil, err
	}

	// Set status from database or default to active
	if status.Valid {
		user.Status = domain.UserStatus(status.String)
	} else {
		user.Status = domain.UserStatusActive
	}

	return user, nil
}

// GetByEmail retrieves a user by email (includes password_hash for authentication)
func (r *UserRepository) GetByEmail(email string) (*domain.User, error) {
	query := `
		SELECT id, organization_id, email, name, avatar_url, role,
		       password_hash, force_password_change, last_login_at,
		       status, created_at, updated_at, approved_by, approved_at,
		       password_changed_at
		FROM users
		WHERE email = $1
	`

	user := &domain.User{}
	var status sql.NullString

	err := r.db.QueryRow(query, email).Scan(
		&user.ID,
		&user.OrganizationID,
		&user.Email,
		&user.Name,
		&user.AvatarURL,
		&user.Role,
		&user.PasswordHash,
		&user.ForcePasswordChange,
		&user.LastLoginAt,
		&status,
		&user.CreatedAt,
		&user.UpdatedAt,
		&user.ApprovedBy,
		&user.ApprovedAt,
		&user.PasswordChangedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("user not found")
	}
	if err != nil {
		return nil, err
	}

	// Set status from database or default to active
	if status.Valid {
		user.Status = domain.UserStatus(status.String)
	} else {
		user.Status = domain.UserStatusActive
	}

	return user, nil
}

// GetByPasswordResetToken retrieves a user by the digest of a password reset token
// (the value stored in password_reset_token), never by the token itself
func (r *UserRepository) GetByPasswordResetToken(tokenDigest string) (*domain.User, error) {
	query := `
		SELECT id, organization_id, email, name, avatar_url, role,
		       password_hash, force_password_change, last_login_at,
		       password_reset_token, password_reset_expires_at,
		       status, created_at, updated_at, approved_by, approved_at, deleted_at
		FROM users
		WHERE password_reset_token = $1
		  AND password_reset_expires_at > NOW()
		  AND deleted_at IS NULL
	`

	user := &domain.User{}
	var status sql.NullString

	err := r.db.QueryRow(query, tokenDigest).Scan(
		&user.ID,
		&user.OrganizationID,
		&user.Email,
		&user.Name,
		&user.AvatarURL,
		&user.Role,
		&user.PasswordHash,
		&user.ForcePasswordChange,
		&user.LastLoginAt,
		&user.PasswordResetToken,
		&user.PasswordResetExpiresAt,
		&status,
		&user.CreatedAt,
		&user.UpdatedAt,
		&user.ApprovedBy,
		&user.ApprovedAt,
		&user.DeletedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("invalid or expired reset token")
	}
	if err != nil {
		return nil, err
	}

	// Set status from database or default to active
	if status.Valid {
		user.Status = domain.UserStatus(status.String)
	} else {
		user.Status = domain.UserStatusActive
	}

	return user, nil
}

// GetByOrganization retrieves all users in an organization
func (r *UserRepository) GetByOrganization(orgID uuid.UUID) ([]*domain.User, error) {
	query := `
		SELECT id, organization_id, email, name, avatar_url, role,
		       last_login_at, status, created_at, updated_at
		FROM users
		WHERE organization_id = $1
		ORDER BY created_at DESC
	`

	rows, err := r.db.Query(query, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := make([]*domain.User, 0)
	for rows.Next() {
		user := &domain.User{}
		var status sql.NullString

		err := rows.Scan(
			&user.ID,
			&user.OrganizationID,
			&user.Email,
			&user.Name,
			&user.AvatarURL,
			&user.Role,
			&user.LastLoginAt,
			&status,
			&user.CreatedAt,
			&user.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}

		// Set status from database or default to active
		if status.Valid {
			user.Status = domain.UserStatus(status.String)
		} else {
			user.Status = domain.UserStatusActive
		}
		users = append(users, user)
	}

	return users, nil
}

// GetByOrganizationAndStatus retrieves users in an organization with a specific status
func (r *UserRepository) GetByOrganizationAndStatus(orgID uuid.UUID, status domain.UserStatus) ([]*domain.User, error) {
	// Get all users in organization and filter by status
	allUsers, err := r.GetByOrganization(orgID)
	if err != nil {
		return nil, err
	}

	filteredUsers := make([]*domain.User, 0)
	for _, user := range allUsers {
		if user.Status == status {
			filteredUsers = append(filteredUsers, user)
		}
	}

	return filteredUsers, nil
}

// Update updates a user. password_changed_at only moves forward, and the
// query states the rule case by case rather than leaning on a function's
// NULL behaviour: a copy of the row that carries no change (nil, as a copy
// read without the column) leaves the recorded change in place, an older
// instant leaves it in place, and only a later instant replaces it; the
// first change is recorded over NULL. So a password change cannot be undone
// by a later write of a stale copy. The cast on the first use of $14 fixes
// the parameter's type: IS NULL alone leaves it undetermined, and PostgreSQL
// refuses the statement. user_repository_password_changed_at_integration_test.go
// holds the rule against PostgreSQL.
func (r *UserRepository) Update(user *domain.User) error {
	query := `
		UPDATE users
		SET name = $1, avatar_url = $2, role = $3, password_hash = $4,
		    force_password_change = $5, last_login_at = $6,
		    status = $7, approved_by = $8, approved_at = $9,
		    password_reset_token = $10, password_reset_expires_at = $11,
		    updated_at = $12,
		    password_changed_at = CASE
		        WHEN $14::timestamptz IS NULL THEN password_changed_at
		        WHEN password_changed_at IS NULL OR password_changed_at < $14 THEN $14
		        ELSE password_changed_at
		    END
		WHERE id = $13
	`

	user.UpdatedAt = time.Now()

	_, err := r.db.Exec(query,
		user.Name,
		user.AvatarURL,
		user.Role,
		user.PasswordHash,
		user.ForcePasswordChange,
		user.LastLoginAt,
		user.Status,
		user.ApprovedBy,
		user.ApprovedAt,
		user.PasswordResetToken,
		user.PasswordResetExpiresAt,
		user.UpdatedAt,
		user.ID,
		user.PasswordChangedAt,
	)

	return err
}

// GetSessionState reads the part of a user record an authenticated request
// checks on every request: when the password last changed, whether a change
// is required, and whether the account is deactivated (status deactivated, or
// deleted_at set, the two states sign-in refuses). It answers
// domain.ErrUserNotFound when no user has the ID. force_password_change is
// nullable in the schema; NULL reads as false, as the column's default.
func (r *UserRepository) GetSessionState(ctx context.Context, id uuid.UUID) (*domain.UserSessionState, error) {
	query := `SELECT password_changed_at, COALESCE(force_password_change, FALSE), (status = 'deactivated' OR deleted_at IS NOT NULL) FROM users WHERE id = $1`
	state := &domain.UserSessionState{}
	err := r.db.QueryRowContext(ctx, query, id).Scan(&state.PasswordChangedAt, &state.ForcePasswordChange, &state.Deactivated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return state, nil
}

// UpdateRole updates a user's role
func (r *UserRepository) UpdateRole(id uuid.UUID, role domain.UserRole) error {
	query := `UPDATE users SET role = $1, updated_at = $2 WHERE id = $3`
	_, err := r.db.Exec(query, role, time.Now(), id)
	return err
}

// UpdateLastLogin records a sign-in. It writes last_login_at and updated_at and
// nothing else: the caller's copy of the row was read before the password check,
// and a password change, deactivation, role change or reset-token write that
// commits in that window must not be overwritten with the values it read.
func (r *UserRepository) UpdateLastLogin(id uuid.UUID, at time.Time) error {
	query := `UPDATE users SET last_login_at = $1, updated_at = $1 WHERE id = $2`
	_, err := r.db.Exec(query, at, id)
	return err
}

// Delete deletes a user. The user's audit log rows and the verification events
// the user started are kept: in the same statement their reference to the user
// becomes NULL and the columns that held the user's address, user agent, name
// or other text are cleared (migration 149).
func (r *UserRepository) Delete(id uuid.UUID) error {
	query := `DELETE FROM users WHERE id = $1`
	_, err := r.db.Exec(query, id)
	return err
}

// CountActiveUsers returns the count of users who logged in within the specified minutes
func (r *UserRepository) CountActiveUsers(orgID uuid.UUID, withinMinutes int) (int, error) {
	query := `
		SELECT COUNT(*)
		FROM users
		WHERE organization_id = $1
		  AND last_login_at >= NOW() - INTERVAL '1 minute' * $2
		  AND status = 'active'
	`

	var count int
	err := r.db.QueryRow(query, orgID, withinMinutes).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count active users: %w", err)
	}

	return count, nil
}

// CountByRoleAndStatus counts users across every organization with the given role and status,
// excluding soft-deleted rows.
func (r *UserRepository) CountByRoleAndStatus(role domain.UserRole, status domain.UserStatus) (int, error) {
	query := `
		SELECT COUNT(*)
		FROM users
		WHERE role = $1
		  AND status = $2
		  AND deleted_at IS NULL
	`

	var count int
	if err := r.db.QueryRow(query, string(role), string(status)).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count users by role and status: %w", err)
	}

	return count, nil
}

// EmailInUseOutsideOrganization reports whether a user of an organization other than
// organizationID has the email, compared without regard to case. A soft-deleted user
// counts: its row still holds the email.
func (r *UserRepository) EmailInUseOutsideOrganization(email string, organizationID uuid.UUID) (bool, error) {
	query := `
		SELECT EXISTS (
			SELECT 1 FROM users
			WHERE LOWER(email) = LOWER($1)
			  AND organization_id <> $2
		)
	`

	var inUse bool
	if err := r.db.QueryRow(query, email, organizationID).Scan(&inUse); err != nil {
		return false, fmt.Errorf("failed to look up the email in other organizations: %w", err)
	}

	return inUse, nil
}
