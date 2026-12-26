package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// The admin row aim-bootstrap writes carries users.operator_created, the mark
// the platform administrator test requires: on the row a run creates, in
// both modes, and on the row an explicit run writes again.
func TestRunBootstrap_TheAdminRowCarriesTheOperatorsMark(t *testing.T) {
	const columns = `INSERT INTO users \(\s*id, organization_id, email, name, role, provider, provider_id,\s*password_hash, status, email_verified, force_password_change, operator_created, created_at, updated_at\s*\) VALUES \(\s*\$1, \$2, \$3, \$4, \$5, \$6, \$7, \$8, 'active', \$9, \$10, TRUE, NOW\(\), NOW\(\)\s*\)\s*`
	cases := []struct {
		name       string
		defaultRun bool
		statement  string
	}{
		{"--default leaves an existing row as it is", true, columns + `ON CONFLICT \(organization_id, email\) DO NOTHING`},
		{"an explicit run marks the row it writes again", false, columns + `ON CONFLICT \(organization_id, email\) DO UPDATE\s+SET role = \$5, password_hash = \$8, status = 'active', email_verified = \$9, force_password_change = \$10, operator_created = TRUE, updated_at = NOW\(\)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()

			const orgID = "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT id FROM organizations WHERE domain = \$1`).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(orgID))
			// No row written: the default-policy statements of a --default run do not follow.
			mock.ExpectExec(tc.statement).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`INSERT INTO system_config`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			config := canonicalDefaultConfig()
			config.Default = tc.defaultRun
			var out bytes.Buffer
			require.NoError(t, runBootstrap(context.Background(), &out, db, config), "the run printed:\n%s", out.String())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
