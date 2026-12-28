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
		       deleted_at, password_changed_at, operator_created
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
		&user.OperatorCreated,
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

// getUserByEmailQuery reads the user with an address. The address is compared
// without regard to letter case, so a registration or an approval that asks
// whether an account with the address exists finds one stored in another
// case; the stored value is returned as it is. When more than one row has the
// address, the row stored exactly as given comes first, then the oldest.
const getUserByEmailQuery = `
		SELECT id, organization_id, email, name, avatar_url, role,
		       password_hash, force_password_change, last_login_at,
		       status, created_at, updated_at, approved_by, approved_at,
		       password_changed_at, operator_created
		FROM users
		WHERE LOWER(email) = LOWER($1)
		ORDER BY (email = $1) DESC, created_at ASC, id ASC
		LIMIT 1
	`

// GetByEmail retrieves a user by email (includes password_hash for
// authentication). See getUserByEmailQuery for how the address is compared.
func (r *UserRepository) GetByEmail(email string) (*domain.User, error) {
	query := getUserByEmailQuery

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
		&user.OperatorCreated,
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

// Update writes a user's name and avatar, and nothing else. The role, the
// status, the password and the reset link each have a write of their own
// below, so a copy of the row read earlier never puts back a value another
// write replaced in between.
func (r *UserRepository) Update(user *domain.User) error {
	query := `UPDATE users SET name = $1, avatar_url = $2, updated_at = $3 WHERE id = $4`
	user.UpdatedAt = time.Now()
	_, err := r.db.Exec(query, user.Name, user.AvatarURL, user.UpdatedAt, user.ID)
	return err
}

// GetSessionState reads the part of a user record an authenticated request
// checks on every request: when the password last changed, whether a change
// is required, whether the account is deactivated (status deactivated, or
// deleted_at set, the two states sign-in refuses), and the role and status
// the record holds now. It answers domain.ErrUserNotFound when no user has
// the ID. force_password_change is nullable in the schema; NULL reads as
// false, as the column's default. A NULL status reads as active, as GetByID
// reads it. operator_created is the mark the platform administrator test
// requires.
func (r *UserRepository) GetSessionState(ctx context.Context, id uuid.UUID) (*domain.UserSessionState, error) {
	query := `SELECT password_changed_at, COALESCE(force_password_change, FALSE), (status = 'deactivated' OR deleted_at IS NOT NULL) IS TRUE, role, COALESCE(status, 'active'), operator_created FROM users WHERE id = $1`
	state := &domain.UserSessionState{}
	err := r.db.QueryRowContext(ctx, query, id).Scan(&state.PasswordChangedAt, &state.ForcePasswordChange, &state.Deactivated, &state.Role, &state.Status, &state.OperatorCreated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return state, nil
}

// lockUserForAdminCount opens the part of a role or status write that keeps
// an organization's last active admin in place. It locks the organization's
// row, as the deletion request does, so two writes that would each remove an
// admin run one after the other, then locks the user's row and reads whether
// the user is an active admin and whether the organization has another one.
func lockUserForAdminCount(tx *sql.Tx, id uuid.UUID) (activeAdmin, anotherAdmin bool, err error) {
	var orgID uuid.UUID
	err = tx.QueryRow(`SELECT organization_id FROM users WHERE id = $1`, id).Scan(&orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, domain.ErrUserNotFound
	}
	if err != nil {
		return false, false, err
	}
	if _, err = tx.Exec(`SELECT 1 FROM organizations WHERE id = $1 FOR NO KEY UPDATE`, orgID); err != nil {
		return false, false, err
	}
	var role string
	var status sql.NullString
	var deletedAt sql.NullTime
	err = tx.QueryRow(`SELECT role, status, deleted_at FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&role, &status, &deletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, domain.ErrUserNotFound
	}
	if err != nil {
		return false, false, err
	}
	activeAdmin = role == string(domain.RoleAdmin) && !deletedAt.Valid &&
		(!status.Valid || status.String == string(domain.UserStatusActive))
	if !activeAdmin {
		return false, false, nil
	}
	err = tx.QueryRow(`
		SELECT EXISTS (SELECT 1 FROM users
		               WHERE organization_id = $1 AND id <> $2
		                 AND role = 'admin' AND status = 'active' AND deleted_at IS NULL)`,
		orgID, id).Scan(&anotherAdmin)
	if err != nil {
		return false, false, err
	}
	return activeAdmin, anotherAdmin, nil
}

// UpdateRole writes a user's role and updated_at, and nothing else. A write
// that would take the admin role from the organization's only active admin
// is refused with domain.ErrOnlyActiveAdmin; the test and the write share
// one transaction.
func (r *UserRepository) UpdateRole(id uuid.UUID, role domain.UserRole) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	activeAdmin, anotherAdmin, err := lockUserForAdminCount(tx, id)
	if err != nil {
		return err
	}
	if activeAdmin && role != domain.RoleAdmin && !anotherAdmin {
		return domain.ErrOnlyActiveAdmin
	}
	if _, err := tx.Exec(`UPDATE users SET role = $1, updated_at = $2 WHERE id = $3`, string(role), time.Now(), id); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateStatus writes a user's status and updated_at. It records approvedBy
// as the approver, with the instant, only when one is given and the record
// has none. A deactivation clears an outstanding password reset link in the
// same statement, so the link cannot set a password on the account later; no
// other status touches the link. A write that would take the organization's
// only active admin out of the active status is refused with
// domain.ErrOnlyActiveAdmin; the test and the write share one transaction.
// The role, the password and deleted_at are not written.
func (r *UserRepository) UpdateStatus(id uuid.UUID, status domain.UserStatus, approvedBy *uuid.UUID) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	activeAdmin, anotherAdmin, err := lockUserForAdminCount(tx, id)
	if err != nil {
		return err
	}
	if activeAdmin && status != domain.UserStatusActive && !anotherAdmin {
		return domain.ErrOnlyActiveAdmin
	}
	// updated_at is a timestamp without a zone and approved_at one with a
	// zone, so the instant is bound twice: one parameter typed by both
	// columns would be read in the session's time zone.
	now := time.Now()
	if _, err := tx.Exec(`
		UPDATE users
		SET status = $1,
		    updated_at = $2,
		    approved_at = CASE WHEN approved_by IS NULL AND $3::uuid IS NOT NULL THEN $5::timestamptz ELSE approved_at END,
		    approved_by = COALESCE(approved_by, $3::uuid),
		    password_reset_token = CASE WHEN $1::varchar = 'deactivated' THEN NULL ELSE password_reset_token END,
		    password_reset_expires_at = CASE WHEN $1::varchar = 'deactivated' THEN NULL ELSE password_reset_expires_at END
		WHERE id = $4`, string(status), now, approvedBy, id, now); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdatePassword writes a new password hash and nothing of the role or the
// status. It ends a required password change, and it clears an outstanding
// password reset link in the same statement, so a link asked for before the
// change cannot set another password after it. password_changed_at only
// moves forward: an older instant leaves the recorded one in place, and the
// first change is recorded over NULL. The instant is bound twice, as
// UpdateStatus binds it: updated_at has no zone and password_changed_at has
// one. user_repository_password_changed_at_integration_test.go holds the
// rule against PostgreSQL.
func (r *UserRepository) UpdatePassword(id uuid.UUID, passwordHash string, changedAt time.Time) error {
	query := `
		UPDATE users
		SET password_hash = $1,
		    force_password_change = FALSE,
		    password_reset_token = NULL,
		    password_reset_expires_at = NULL,
		    updated_at = $4,
		    password_changed_at = CASE
		        WHEN password_changed_at IS NULL OR password_changed_at < $2::timestamptz THEN $2::timestamptz
		        ELSE password_changed_at
		    END
		WHERE id = $3
	`
	_, err := r.db.Exec(query, passwordHash, changedAt, id, changedAt)
	return err
}

// SetPasswordResetToken writes the digest of a password reset token and its
// expiry, and updated_at, and nothing else.
func (r *UserRepository) SetPasswordResetToken(id uuid.UUID, tokenDigest string, expiresAt time.Time) error {
	query := `UPDATE users SET password_reset_token = $1, password_reset_expires_at = $2, updated_at = $3 WHERE id = $4`
	_, err := r.db.Exec(query, tokenDigest, expiresAt, time.Now(), id)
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
// or other text are cleared. The verification events the user approved or
// denied, and the audit rows of the user's organization whose text holds the
// user's id, are kept and lose their text columns too. Any other row of the
// organization whose text holds the user's whole email address loses the
// columns that hold it (migration 154).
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
