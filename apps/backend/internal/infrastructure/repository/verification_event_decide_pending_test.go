package repository

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// DecidePending writes an administrator's approval or denial. Its statement
// names the organization, the pending state and the pending window itself, and
// merges the metadata it is given into the event's own. UpdateResult, the write
// of the automatic expiry, keeps its statement: by id alone, metadata replaced.

const decidePendingUpdate = `UPDATE verification_events\s+SET\s+result = \$1,\s+status = \$2,\s+error_reason = COALESCE\(\$3, error_reason\),\s+metadata = \(CASE WHEN jsonb_typeof\(metadata\) = 'object' THEN metadata ELSE '\{\}'::jsonb END\) \|\| \$4::jsonb,\s+completed_at = CASE\s+WHEN completed_at IS NULL THEN NOW\(\)\s+ELSE completed_at\s+END\s+WHERE id = \$5 AND organization_id = \$6 AND status = 'pending' AND result IS NULL\s+AND created_at > NOW\(\) - make_interval\(secs => \$7::double precision\)$`

// pendingWindowSeconds is the window the statement is given: one hour.
const pendingWindowSeconds = float64(3600)

const verificationEventStillPending = `^SELECT status = 'pending' AND result IS NULL FROM verification_events WHERE id = \$1 AND organization_id = \$2$`

const expiryUpdateResult = `UPDATE verification_events\s+SET\s+result = \$1,\s+status = \$2,\s+error_reason = COALESCE\(\$3, error_reason\),\s+metadata = COALESCE\(\$4::jsonb, metadata\),\s+completed_at = CASE\s+WHEN completed_at IS NULL THEN NOW\(\)\s+ELSE completed_at\s+END\s+WHERE id = \$5$`

// jsonObject matches a statement argument that is the JSON text of want.
type jsonObject map[string]interface{}

func (want jsonObject) Match(v driver.Value) bool {
	var text []byte
	switch x := v.(type) {
	case string:
		text = []byte(x)
	case []byte:
		text = x
	default:
		return false
	}
	var got map[string]interface{}
	if err := json.Unmarshal(text, &got); err != nil {
		return false
	}
	return assert.ObjectsAreEqual(map[string]interface{}(want), got)
}

func newVerificationEventRepoMock(t *testing.T) (*VerificationEventRepositorySimple, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return NewVerificationEventRepository(db), mock
}

func TestVerificationEventDecidePending_WritesOnlyAPendingRowOfTheOrganization(t *testing.T) {
	reason := "not this one"
	cases := map[string]struct {
		result domain.VerificationResult
		status string
		reason *string
	}{
		"approval": {domain.VerificationResultVerified, "success", nil},
		"denial":   {domain.VerificationResultDenied, "failed", &reason},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			repo, mock := newVerificationEventRepoMock(t)
			id, orgID := uuid.New(), uuid.New()
			mock.ExpectExec(decidePendingUpdate).
				WithArgs(string(tc.result), tc.status, tc.reason, jsonObject{"decidedBy": "admin"}, id, orgID, pendingWindowSeconds).
				WillReturnResult(sqlmock.NewResult(0, 1))

			err := repo.DecidePending(id, orgID, tc.result, tc.reason, map[string]interface{}{"decidedBy": "admin"})

			require.NoError(t, err)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// The statement merges with ||, which needs an object on its right: no metadata
// is the empty object, never JSON null.
func TestVerificationEventDecidePending_NoMetadataMergesTheEmptyObject(t *testing.T) {
	repo, mock := newVerificationEventRepoMock(t)
	id, orgID := uuid.New(), uuid.New()
	mock.ExpectExec(decidePendingUpdate).
		WithArgs("verified", "success", nil, "{}", id, orgID, pendingWindowSeconds).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.DecidePending(id, orgID, domain.VerificationResultVerified, nil, nil))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVerificationEventDecidePending_ARowOfAnotherOrganizationIsNotFound(t *testing.T) {
	repo, mock := newVerificationEventRepoMock(t)
	id, orgID := uuid.New(), uuid.New()
	mock.ExpectExec(decidePendingUpdate).
		WithArgs("verified", "success", nil, sqlmock.AnyArg(), id, orgID, pendingWindowSeconds).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(verificationEventStillPending).WithArgs(id, orgID).
		WillReturnRows(sqlmock.NewRows([]string{"still_pending"}))

	err := repo.DecidePending(id, orgID, domain.VerificationResultVerified, nil, nil)

	require.ErrorIs(t, err, domain.ErrVerificationEventNotFound)
	assert.NotErrorIs(t, err, domain.ErrVerificationEventNotPending)
	assert.NotErrorIs(t, err, domain.ErrVerificationEventExpired)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVerificationEventDecidePending_ARowAlreadyDecidedIsNotPending(t *testing.T) {
	repo, mock := newVerificationEventRepoMock(t)
	id, orgID := uuid.New(), uuid.New()
	reason := "too late"
	mock.ExpectExec(decidePendingUpdate).
		WithArgs("denied", "failed", &reason, sqlmock.AnyArg(), id, orgID, pendingWindowSeconds).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(verificationEventStillPending).WithArgs(id, orgID).
		WillReturnRows(sqlmock.NewRows([]string{"still_pending"}).AddRow(false))

	err := repo.DecidePending(id, orgID, domain.VerificationResultDenied, &reason, nil)

	require.ErrorIs(t, err, domain.ErrVerificationEventNotPending)
	assert.NotErrorIs(t, err, domain.ErrVerificationEventExpired)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// The window is a predicate of the statement and its length is the one figure
// in the domain package. A row the statement left alone that is still stored as
// pending can only have been held back by the window: it is past it.
func TestVerificationEventDecidePending_APendingRowPastItsWindowIsExpired(t *testing.T) {
	require.Equal(t, pendingWindowSeconds, domain.PendingVerificationWindow.Seconds())

	reason := "too late"
	cases := map[string]struct {
		result domain.VerificationResult
		status string
		reason *string
	}{
		"approval": {domain.VerificationResultVerified, "success", nil},
		"denial":   {domain.VerificationResultDenied, "failed", &reason},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			repo, mock := newVerificationEventRepoMock(t)
			id, orgID := uuid.New(), uuid.New()
			mock.ExpectExec(decidePendingUpdate).
				WithArgs(string(tc.result), tc.status, tc.reason, sqlmock.AnyArg(), id, orgID, pendingWindowSeconds).
				WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(verificationEventStillPending).WithArgs(id, orgID).
				WillReturnRows(sqlmock.NewRows([]string{"still_pending"}).AddRow(true))

			err := repo.DecidePending(id, orgID, tc.result, tc.reason, nil)

			require.ErrorIs(t, err, domain.ErrVerificationEventExpired)
			assert.NotErrorIs(t, err, domain.ErrVerificationEventNotPending)
			assert.NotErrorIs(t, err, domain.ErrVerificationEventNotFound)
			// Nothing else was sent: the two expectations are the whole exchange.
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// No organization and a result that is no decision send no statement at all.
func TestVerificationEventDecidePending_RefusesBeforeAnyStatement(t *testing.T) {
	t.Run("no organization", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		err := repo.DecidePending(uuid.New(), uuid.Nil, domain.VerificationResultVerified, nil, nil)
		require.ErrorIs(t, err, domain.ErrVerificationEventNotFound)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("expired is not a decision", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		err := repo.DecidePending(uuid.New(), uuid.New(), domain.VerificationResultExpired, nil, nil)
		require.Error(t, err)
		assert.False(t, errors.Is(err, domain.ErrVerificationEventNotFound) ||
			errors.Is(err, domain.ErrVerificationEventNotPending) ||
			errors.Is(err, domain.ErrVerificationEventExpired))
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

// The automatic expiry still writes by id, on an event that is not pending.
func TestVerificationEventUpdateResult_TheAutomaticExpiryStillWritesById(t *testing.T) {
	repo, mock := newVerificationEventRepoMock(t)
	id := uuid.New()
	reason := "Access expired automatically after time limit"
	metadata := map[string]interface{}{"originalResult": "verified", "expirationReason": "automatic_time_limit"}
	mock.ExpectExec(expiryUpdateResult).
		WithArgs("expired", "failed", &reason, jsonObject(metadata), id).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.UpdateResult(id, domain.VerificationResultExpired, &reason, metadata))
	assert.NoError(t, mock.ExpectationsWereMet())
}
