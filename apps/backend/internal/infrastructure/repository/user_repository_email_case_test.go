package repository

import (
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// GetByEmail compares the address without regard to letter case and returns
// the stored address as it is, so a registration or an approval that asks
// whether an account with the address exists finds one stored in another
// case. cmd/server's platform_admin_accounts_integration_test.go runs the
// statement against PostgreSQL.
func TestUserRepository_GetByEmail_ComparesWithoutLetterCase(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	id, orgID := uuid.New(), uuid.New()
	now := time.Now()
	mock.ExpectQuery(`FROM users\s+WHERE LOWER\(email\) = LOWER\(\$1\)\s+ORDER BY \(email = \$1\) DESC, created_at ASC, id ASC\s+LIMIT 1`).
		WithArgs("jo.smith@example.test").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "organization_id", "email", "name", "avatar_url", "role", "password_hash", "force_password_change",
			"last_login_at", "status", "created_at", "updated_at", "approved_by", "approved_at", "password_changed_at", "operator_created",
		}).AddRow(id, orgID, "Jo.Smith@Example.test", "Jo", nil, "admin", nil, false, nil, "active", now, now, nil, nil, nil, true))

	user, err := NewUserRepository(db).GetByEmail("jo.smith@example.test")
	require.NoError(t, err)
	assert.Equal(t, "Jo.Smith@Example.test", user.Email, "the stored address is returned as it is")
	assert.True(t, user.OperatorCreated)
	require.NoError(t, mock.ExpectationsWereMet())

	assert.NotRegexp(t, regexp.MustCompile(`WHERE email = \$1`), getUserByEmailQuery, "no exact comparison decides the row")
}

// Create never writes operator_created: only the start seed and aim-bootstrap do.
func TestUserRepository_Create_DoesNotWriteTheOperatorsMark(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectExec(`INSERT INTO users \(id, organization_id, email, name, avatar_url, role, provider, provider_id, password_hash, status, force_password_change, approved_by, approved_at, created_at, updated_at\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	user := &domain.User{OrganizationID: uuid.New(), Email: "ops@example.test", Role: domain.RoleAdmin, OperatorCreated: true}
	require.NoError(t, NewUserRepository(db).Create(user))
	require.NoError(t, mock.ExpectationsWereMet())
}
