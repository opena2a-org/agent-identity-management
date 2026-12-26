package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every query a reviewer's request runs on user_registration_requests carries
// the reviewer's scope: the organization, and whether the rows with no
// organization are in scope, both as parameters of the query itself. These
// tests hold the text of each query and the parameters it is given.

func newReviewScopeRepo(t *testing.T) (*OAuthRepositoryPostgres, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return NewOAuthRepositoryPostgres(sqlx.NewDb(db, "postgres")), mock
}

var reviewScopeRequestColumns = []string{
	"id", "email", "first_name", "last_name", "organization_id", "status",
	"requested_at", "reviewed_at", "reviewed_by", "rejection_reason",
	"password_hash", "metadata", "created_at", "updated_at",
}

func scopeCondition(org, unassigned string) string {
	return regexp.QuoteMeta(`(organization_id = $` + org + ` OR ($` + unassigned + ` AND organization_id IS NULL))`)
}

func TestListPendingRegistrationRequests_CarriesTheReviewersScope(t *testing.T) {
	for _, includeUnassigned := range []bool{false, true} {
		repo, mock := newReviewScopeRepo(t)
		scope := domain.RegistrationReviewScope{OrganizationID: uuid.New(), IncludeUnassigned: includeUnassigned}

		mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM user_registration_requests\s+WHERE status = \$1 AND `+scopeCondition("2", "3")).
			WithArgs(domain.RegistrationStatusPending, scope.OrganizationID, includeUnassigned).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`FROM user_registration_requests\s+WHERE status = \$1 AND `+scopeCondition("2", "3")+`\s+ORDER BY requested_at DESC\s+LIMIT \$4 OFFSET \$5`).
			WithArgs(domain.RegistrationStatusPending, scope.OrganizationID, includeUnassigned, 50, 0).
			WillReturnRows(sqlmock.NewRows(reviewScopeRequestColumns))

		requests, total, err := repo.ListPendingRegistrationRequests(context.Background(), scope, 50, 0)
		require.NoError(t, err)
		assert.Empty(t, requests)
		assert.Zero(t, total)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestGetRegistrationRequestInScope_CarriesTheReviewersScope(t *testing.T) {
	repo, mock := newReviewScopeRepo(t)
	scope := domain.RegistrationReviewScope{OrganizationID: uuid.New()}
	id := uuid.New()

	// A row outside the scope matches nothing, and is answered as a row that
	// does not exist: nil and no error.
	mock.ExpectQuery(`FROM user_registration_requests\s+WHERE id = \$1 AND `+scopeCondition("2", "3")).
		WithArgs(id, scope.OrganizationID, false).
		WillReturnRows(sqlmock.NewRows(reviewScopeRequestColumns))

	req, err := repo.GetRegistrationRequestInScope(context.Background(), id, scope)
	require.NoError(t, err)
	assert.Nil(t, req)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDecideRegistrationRequestInScope_WritesOnlyAPendingRowOfTheScope(t *testing.T) {
	for _, written := range []int64{0, 1} {
		repo, mock := newReviewScopeRepo(t)
		scope := domain.RegistrationReviewScope{OrganizationID: uuid.New(), IncludeUnassigned: true}
		req := &domain.UserRegistrationRequest{ID: uuid.New(), Status: domain.RegistrationStatusPending, UpdatedAt: time.Now()}
		req.Approve(uuid.New())

		mock.ExpectExec(`UPDATE user_registration_requests\s+SET [^;]+WHERE id = \$6 AND status = \$7 AND `+scopeCondition("8", "9")).
			WithArgs(req.Status, req.ReviewedAt, req.ReviewedBy, req.RejectionReason, req.UpdatedAt, req.ID,
				domain.RegistrationStatusPending, scope.OrganizationID, true).
			WillReturnResult(sqlmock.NewResult(0, written))

		got, err := repo.DecideRegistrationRequestInScope(context.Background(), req, scope)
		require.NoError(t, err)
		assert.Equal(t, written == 1, got)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
