package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
)

// The statement the cleanup job runs against deleted_agent_revocations. The
// database's clock decides which entries are old enough, and the age is two
// entry lives of the revocation list, in seconds: the list reads an entry for
// one.
func expectDeletedAgentEntrySweep(mock sqlmock.Sqlmock) *sqlmock.ExpectedExec {
	return mock.ExpectExec(`^\s*DELETE FROM deleted_agent_revocations\s+WHERE revoked_at < statement_timestamp\(\) - \$1::double precision \* INTERVAL '1 second'$`).
		WithArgs((2 * application.IssuerRevocationEntryLife).Seconds())
}

// Every tick of the cleanup job removes the entries of deleted agents that
// are older than two entry lives, and logs how many it removed.
func TestExpirationCleanup_SweepsTheEntriesOfDeletedAgents(t *testing.T) {
	db, mock := newSeedMock(t)
	logs := captureLog(t)
	expectVerificationSweep(mock).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	expectResetTokenSweep(mock).WillReturnResult(sqlmock.NewResult(0, 0))
	expectDeletedAgentEntrySweep(mock).WillReturnResult(sqlmock.NewResult(0, 4))

	runExpirationCleanup(db)

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("the cleanup did not sweep the entries of deleted agents: %v", err)
	}
	if !strings.Contains(logs.String(), "Deleted 4 revocation entry(ies) of deleted agents") {
		t.Errorf("log does not report the removed count:\n%s", logs.String())
	}
}

// The sweep runs when the sweeps before it fail, and its own failure is
// logged, not fatal.
func TestExpirationCleanup_DeletedAgentEntrySweepRunsWhenOthersFailAndItsFailureIsLogged(t *testing.T) {
	db, mock := newSeedMock(t)
	logs := captureLog(t)
	expectVerificationSweep(mock).WillReturnError(errors.New("verification sweep down"))
	expectResetTokenSweep(mock).WillReturnError(errors.New("reset sweep down"))
	expectDeletedAgentEntrySweep(mock).WillReturnError(errors.New("entry sweep down"))

	runExpirationCleanup(db)

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("the sweep of deleted agents' entries did not run after the other sweeps failed: %v", err)
	}
	for _, want := range []string{"verification sweep down", "reset sweep down", "Deleted agent revocation entry cleanup error", "entry sweep down"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log does not carry %q:\n%s", want, logs.String())
		}
	}
}
