//go:build integration

package repository

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Migration 149 against PostgreSQL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestAgentExternalIdentityMigration ./internal/infrastructure/repository/...

func agentExternalIdentityMigration(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "migrations", "149_agents_external_identity.sql"))
	require.NoError(t, err)
	return string(raw)
}

// The migration adds the three columns to a database that has no migration
// 149 and fills them from the metadata of the agents an enrolment made. A row
// whose metadata does not hold the three values in their form keeps three
// NULLs, no row's metadata or updated_at changes, and a second run changes
// nothing. The test drops the columns inside a transaction it rolls back.
func TestAgentExternalIdentityMigrationFillsOldRowsFromMetadata(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	orgID, userID := workloadSeedOrg(t, db)

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		DROP INDEX IF EXISTS idx_agents_external_identity;
		DROP INDEX IF EXISTS idx_agents_enrollment_rule_id;
		ALTER TABLE agents DROP COLUMN IF EXISTS external_issuer,
		                   DROP COLUMN IF EXISTS external_subject,
		                   DROP COLUMN IF EXISTS enrollment_rule_id`)
	require.NoError(t, err)

	// Agents as the server wrote them before the columns existed.
	ruleID := uuid.New()
	updatedAt := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Microsecond)
	insert := func(name, metadata string) uuid.UUID {
		id := uuid.New()
		_, err := tx.ExecContext(ctx, `
			INSERT INTO agents (id, organization_id, name, display_name, description, agent_type, status,
			                    trust_score, created_by, metadata, created_at, updated_at)
			VALUES ($1, $2, $3, $3, '', 'custom', 'verified', 0.5, $4, $5::jsonb, $6, $6)`,
			id, orgID, name, userID, metadata, updatedAt)
		require.NoError(t, err, "insert %s", name)
		return id
	}
	enrolled := insert("enrolled", `{"team": "data", "workloadEnrollment": {"ruleId": "`+ruleID.String()+
		`", "issuer": "https://tokens.example.test", "subject": "job:pipeline-41:run-7"}}`)
	plain := insert("plain", `{"team": "data"}`)
	notAnID := insert("not-an-id", `{"workloadEnrollment": {"ruleId": "rule-1", "issuer": "https://tokens.example.test", "subject": "job:1"}}`)
	noSubject := insert("no-subject", `{"workloadEnrollment": {"ruleId": "`+ruleID.String()+`", "issuer": "https://tokens.example.test"}}`)
	notAnObject := insert("not-an-object", `{"workloadEnrollment": "job:1"}`)

	type row struct {
		issuer, subject, rule sql.NullString
		metadata              string
		updatedAt             time.Time
	}
	read := func(id uuid.UUID) row {
		var r row
		require.NoError(t, tx.QueryRowContext(ctx, `
			SELECT external_issuer, external_subject, enrollment_rule_id::text, metadata::text, updated_at
			  FROM agents WHERE id = $1`, id).Scan(&r.issuer, &r.subject, &r.rule, &r.metadata, &r.updatedAt))
		return r
	}
	metadataBefore := map[uuid.UUID]string{}
	for _, id := range []uuid.UUID{enrolled, plain, notAnID, noSubject, notAnObject} {
		var metadata string
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT metadata::text FROM agents WHERE id = $1`, id).Scan(&metadata))
		metadataBefore[id] = metadata
	}

	for run := 1; run <= 2; run++ {
		_, err = tx.ExecContext(ctx, agentExternalIdentityMigration(t))
		require.NoError(t, err, "run %d of the migration", run)

		got := read(enrolled)
		assert.Equal(t, sql.NullString{String: "https://tokens.example.test", Valid: true}, got.issuer, "run %d", run)
		assert.Equal(t, sql.NullString{String: "job:pipeline-41:run-7", Valid: true}, got.subject, "run %d", run)
		assert.Equal(t, sql.NullString{String: ruleID.String(), Valid: true}, got.rule, "run %d", run)

		for name, id := range map[string]uuid.UUID{"plain": plain, "not-an-id": notAnID, "no-subject": noSubject, "not-an-object": notAnObject} {
			got := read(id)
			assert.False(t, got.issuer.Valid || got.subject.Valid || got.rule.Valid, "run %d: %s has an outside identity", run, name)
		}
		for id, metadata := range metadataBefore {
			got := read(id)
			assert.Equal(t, metadata, got.metadata, "run %d: the metadata changed", run)
			assert.True(t, updatedAt.Equal(got.updatedAt), "run %d: updated_at changed", run)
		}
	}

	// Both indexes exist.
	var indexes int
	require.NoError(t, tx.QueryRowContext(ctx, `
		SELECT count(*) FROM pg_indexes
		 WHERE tablename = 'agents' AND indexname IN ('idx_agents_external_identity', 'idx_agents_enrollment_rule_id')`).Scan(&indexes))
	assert.Equal(t, 2, indexes)
}
