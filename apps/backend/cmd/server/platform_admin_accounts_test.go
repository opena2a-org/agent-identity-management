package main

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// markListedSeedOrganizationAdmins marks, once per database, the active
// admins of the admin.opena2a.org organization whose address is on the list
// at that start. The first run records itself in the transaction that marks
// the rows; a run that finds the record marks nothing.

const markAccountsStatement = `UPDATE users SET operator_created = TRUE WHERE operator_created = FALSE AND role = 'admin' AND status = 'active' AND deleted_at IS NULL AND LOWER(BTRIM(email)) = $1 AND organization_id IN (SELECT id FROM organizations WHERE domain = $2)`

func TestMarkListedSeedOrganizationAdmins_FirstStartMarksTheListedAdminsOfTheSeedOrganization(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		return sqlmock.QueryMatcherRegexp.Match(regexp.QuoteMeta(expected), regexp.MustCompile(`\s+`).ReplaceAllString(actual, " "))
	})))
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO system_config (key, value, description, updated_at)`).
		WithArgs(operatorCreatedMarkedKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(markAccountsStatement).WithArgs("ops@example.com", adminSeedOrgDomain).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(markAccountsStatement).WithArgs("second@example.com", adminSeedOrgDomain).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	var runErr error
	out := captureProcessOutput(t, func() {
		runErr = markListedSeedOrganizationAdmins(db, []string{"ops@example.com", "second@example.com"})
	})
	require.NoError(t, runErr)
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Contains(t, out, "Marked 1 account(s) of the admin.opena2a.org organization")
	assert.Contains(t, out, "aim-bootstrap")
	assert.NotContains(t, out, "ops@example.com", "no address is logged")
}

func TestMarkListedSeedOrganizationAdmins_ALaterStartMarksNothing(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO system_config`)).
		WithArgs(operatorCreatedMarkedKey).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	require.NoError(t, markListedSeedOrganizationAdmins(db, []string{"ops@example.com"}))
	require.NoError(t, mock.ExpectationsWereMet(), "no account is marked once the first start has run")
}

// The first start records itself whatever the list holds, so an address put
// on the list later is not marked by a later start.
func TestMarkListedSeedOrganizationAdmins_AnEmptyListStillRecordsTheFirstStart(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO system_config`)).
		WithArgs(operatorCreatedMarkedKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	captureProcessOutput(t, func() {
		require.NoError(t, markListedSeedOrganizationAdmins(db, nil))
	})
	require.NoError(t, mock.ExpectationsWereMet())
}
