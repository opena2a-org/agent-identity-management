package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// users.password_changed_at records the instant the password last changed.
// The auth middleware reads it, with force_password_change and whether the
// account is deactivated, through GetSessionState on every request, and
// Update only ever moves it forward.

func TestUserRepository_GetSessionState(t *testing.T) {
	query := regexp.QuoteMeta(`SELECT password_changed_at, COALESCE(force_password_change, FALSE), (status = 'deactivated' OR deleted_at IS NOT NULL) IS TRUE, role, COALESCE(status, 'active'), operator_created FROM users WHERE id = $1`)
	columns := []string{"password_changed_at", "force_password_change", "deactivated", "role", "status", "operator_created"}
	id := uuid.New()

	t.Run("reads the change and the flag", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		changedAt := time.Date(2026, 10, 18, 12, 0, 0, 400_000_000, time.UTC)
		mock.ExpectQuery(query).WithArgs(id).
			WillReturnRows(sqlmock.NewRows(columns).AddRow(changedAt, true, false, "manager", "active", false))

		state, err := NewUserRepository(db).GetSessionState(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, state.PasswordChangedAt)
		assert.True(t, changedAt.Equal(*state.PasswordChangedAt))
		assert.True(t, state.ForcePasswordChange)
		assert.False(t, state.Deactivated)
		assert.Equal(t, domain.RoleManager, state.Role, "the role the record holds now is read with the rest")
		assert.Equal(t, domain.UserStatusActive, state.Status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a password that has not changed reads as nil", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(query).WithArgs(id).
			WillReturnRows(sqlmock.NewRows(columns).AddRow(nil, false, false, "member", "active", false))

		state, err := NewUserRepository(db).GetSessionState(context.Background(), id)
		require.NoError(t, err)
		assert.Nil(t, state.PasswordChangedAt)
		assert.False(t, state.ForcePasswordChange)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("reads a deactivated account", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(query).WithArgs(id).
			WillReturnRows(sqlmock.NewRows(columns).AddRow(nil, false, true, "member", "deactivated", false))

		state, err := NewUserRepository(db).GetSessionState(context.Background(), id)
		require.NoError(t, err)
		assert.True(t, state.Deactivated)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no such user", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(query).WithArgs(id).
			WillReturnRows(sqlmock.NewRows(columns))

		_, err = NewUserRepository(db).GetSessionState(context.Background(), id)
		assert.True(t, errors.Is(err, domain.ErrUserNotFound), "got %v", err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed read is not a missing user", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(query).WithArgs(id).WillReturnError(errors.New("connection refused"))

		_, err = NewUserRepository(db).GetSessionState(context.Background(), id)
		require.Error(t, err)
		assert.False(t, errors.Is(err, domain.ErrUserNotFound))
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

// Update writes the name and the avatar and nothing else: no role, no
// status, no password and no reset link from the caller's copy of the row.
func TestUserRepository_Update_WritesNameAndAvatarOnly(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	user := &domain.User{ID: uuid.New(), Name: "n", Role: domain.RoleAdmin, Status: domain.UserStatusActive}
	mock.ExpectExec(`^`+regexp.QuoteMeta(`UPDATE users SET name = $1, avatar_url = $2, updated_at = $3 WHERE id = $4`)+`$`).
		WithArgs("n", nil, sqlmock.AnyArg(), user.ID).WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, NewUserRepository(db).Update(user))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// UpdatePassword writes the hash, ends a required change, clears the reset
// link in the same statement, and moves password_changed_at only forward.
// This test holds the statement's text and the arguments it binds;
// user_repository_password_changed_at_integration_test.go holds the rule
// against PostgreSQL.
func TestUserRepository_UpdatePassword_ClearsTheResetLinkAndOnlyMovesTheChangeForward(t *testing.T) {
	update := regexp.QuoteMeta(`SET password_hash = $1,`) + `\s+` +
		regexp.QuoteMeta(`force_password_change = FALSE,`) + `\s+` +
		regexp.QuoteMeta(`password_reset_token = NULL,`) + `\s+` +
		regexp.QuoteMeta(`password_reset_expires_at = NULL,`) + `\s+` +
		regexp.QuoteMeta(`updated_at = $4,`) + `\s+` +
		regexp.QuoteMeta(`password_changed_at = CASE`) + `\s+` +
		regexp.QuoteMeta(`WHEN password_changed_at IS NULL OR password_changed_at < $2::timestamptz THEN $2::timestamptz`) + `\s+` +
		regexp.QuoteMeta(`ELSE password_changed_at`) + `\s+END\s+WHERE id = \$3`
	changedAt := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	id := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectExec(update).WithArgs("hash", changedAt, id, changedAt).WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, NewUserRepository(db).UpdatePassword(id, "hash", changedAt))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// SetPasswordResetToken writes the two columns of the link and updated_at.
func TestUserRepository_SetPasswordResetToken_WritesTheLinkOnly(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	id := uuid.New()
	expires := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	mock.ExpectExec(`^`+regexp.QuoteMeta(`UPDATE users SET password_reset_token = $1, password_reset_expires_at = $2, updated_at = $3 WHERE id = $4`)+`$`).
		WithArgs("digest", expires, sqlmock.AnyArg(), id).WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, NewUserRepository(db).SetPasswordResetToken(id, "digest", expires))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// expectAdminCount states the reads a role or status write makes before it
// writes: the organization, its lock, the user's row under lock, and, for an
// active admin, whether the organization has another one.
func expectAdminCount(mock sqlmock.Sqlmock, id, orgID uuid.UUID, role, status string, anotherAdmin *bool) {
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT organization_id FROM users WHERE id = $1`)).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"organization_id"}).AddRow(orgID.String()))
	mock.ExpectExec(regexp.QuoteMeta(`SELECT 1 FROM organizations WHERE id = $1 FOR NO KEY UPDATE`)).WithArgs(orgID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status, deleted_at FROM users WHERE id = $1 FOR UPDATE`)).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"role", "status", "deleted_at"}).AddRow(role, status, nil))
	if anotherAdmin != nil {
		mock.ExpectQuery(`AND role = 'admin' AND status = 'active' AND deleted_at IS NULL`).WithArgs(orgID, id).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(*anotherAdmin))
	}
}

// UpdateRole writes the role and updated_at only, and refuses to take the
// admin role from the organization's only active admin.
func TestUserRepository_UpdateRole_WritesTheRoleOnlyAndKeepsOneActiveAdmin(t *testing.T) {
	id, orgID := uuid.New(), uuid.New()
	yes, no := true, false
	write := `^` + regexp.QuoteMeta(`UPDATE users SET role = $1, updated_at = $2 WHERE id = $3`) + `$`

	t.Run("a member's role is written alone", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		expectAdminCount(mock, id, orgID, "member", "active", nil)
		mock.ExpectExec(write).WithArgs("viewer", sqlmock.AnyArg(), id).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		require.NoError(t, NewUserRepository(db).UpdateRole(id, domain.RoleViewer))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an admin is demoted while another active admin stands", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		expectAdminCount(mock, id, orgID, "admin", "active", &yes)
		mock.ExpectExec(write).WithArgs("viewer", sqlmock.AnyArg(), id).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		require.NoError(t, NewUserRepository(db).UpdateRole(id, domain.RoleViewer))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the only active admin keeps the role", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		expectAdminCount(mock, id, orgID, "admin", "active", &no)
		mock.ExpectRollback()
		assert.ErrorIs(t, NewUserRepository(db).UpdateRole(id, domain.RoleViewer), domain.ErrOnlyActiveAdmin)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

// UpdateStatus writes the status, the approver when the record has none, and
// clears the reset link on a deactivation, in one statement; it refuses to
// take the organization's only active admin out of the active status.
func TestUserRepository_UpdateStatus_ClearsTheResetLinkOnDeactivationAndKeepsOneActiveAdmin(t *testing.T) {
	id, orgID := uuid.New(), uuid.New()
	no := false
	write := regexp.QuoteMeta(`SET status = $1,`) + `\s+` +
		regexp.QuoteMeta(`updated_at = $2,`) + `\s+` +
		regexp.QuoteMeta(`approved_at = CASE WHEN approved_by IS NULL AND $3::uuid IS NOT NULL THEN $5::timestamptz ELSE approved_at END,`) + `\s+` +
		regexp.QuoteMeta(`approved_by = COALESCE(approved_by, $3::uuid),`) + `\s+` +
		regexp.QuoteMeta(`password_reset_token = CASE WHEN $1::varchar = 'deactivated' THEN NULL ELSE password_reset_token END,`) + `\s+` +
		regexp.QuoteMeta(`password_reset_expires_at = CASE WHEN $1::varchar = 'deactivated' THEN NULL ELSE password_reset_expires_at END`) + `\s+` +
		regexp.QuoteMeta(`WHERE id = $4`)

	t.Run("a deactivation", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		expectAdminCount(mock, id, orgID, "member", "active", nil)
		mock.ExpectExec(write).WithArgs("deactivated", sqlmock.AnyArg(), nil, id, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		require.NoError(t, NewUserRepository(db).UpdateStatus(id, domain.UserStatusDeactivated, nil))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the only active admin stays active", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		expectAdminCount(mock, id, orgID, "admin", "active", &no)
		mock.ExpectRollback()
		assert.ErrorIs(t, NewUserRepository(db).UpdateStatus(id, domain.UserStatusDeactivated, nil), domain.ErrOnlyActiveAdmin)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}
