//go:build integration

package repository

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Migration 144 and WorkloadEnrollmentTokenRepository against PostgreSQL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestWorkloadEnrollmentToken ./internal/infrastructure/repository/...

func workloadMigration144(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "migrations", "144_workload_enrollment_tokens.sql"))
	require.NoError(t, err)
	return string(raw)
}

// The migration adds the table to a database that has migration 143 and no
// 144, a second run keeps it, and it changes no row of agents, users,
// organizations or the rules. The test drops the table inside a transaction
// it rolls back.
func TestWorkloadEnrollmentTokenMigrationOnlyAddsATable(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	count := func(table string) int {
		var n int
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n))
		return n
	}
	_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS workload_enrollment_tokens`)
	require.NoError(t, err)

	agents, users, orgs, rules := count("agents"), count("users"), count("organizations"), count("workload_enrollment_rules")
	for run := 1; run <= 2; run++ {
		_, err = tx.ExecContext(ctx, workloadMigration144(t))
		require.NoError(t, err, "run %d of the migration", run)
	}
	assert.Equal(t, agents, count("agents"))
	assert.Equal(t, users, count("users"))
	assert.Equal(t, orgs, count("organizations"))
	assert.Equal(t, rules, count("workload_enrollment_rules"))
	assert.Equal(t, 0, count("workload_enrollment_tokens"))
}

// A token key is stored once: the second MarkUsed of the same key is not the
// first, whatever text hash comes with it, and neither is a MarkUsed whose
// text hash a row from before holds. The cleanup deletes a row only when its expiry is before the cutoff,
// a hash that is not 32 bytes is refused by the table, and deleting the rule
// deletes its rows.
func TestWorkloadEnrollmentTokenRepositoryStoresAHashOnce(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	rules := NewWorkloadEnrollmentRuleRepository(db)
	tokens := NewWorkloadEnrollmentTokenRepository(db)
	orgID, userID := workloadSeedOrg(t, db)

	now := time.Now().UTC().Truncate(time.Microsecond)
	rule := &domain.WorkloadEnrollmentRule{
		ID: uuid.New(), OrganizationID: orgID, Name: "environment",
		Issuer:      "https://tokens-" + uuid.NewString()[:8] + ".example.test",
		TenantClaim: "org_id", TenantValue: "acme", ClaimMatches: map[string]string{},
		KeySet:       json.RawMessage(`{"keys":[{"kty":"OKP","crv":"Ed25519","x":"bWFkZS11cA"}]}`),
		Capabilities: []string{}, OwnerUserID: &userID,
		Source: domain.WorkloadEnrollmentSourceEnvironment, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, rules.Create(ctx, rule))

	rows := func() int {
		var n int
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT count(*) FROM workload_enrollment_tokens WHERE rule_id = $1`, rule.ID).Scan(&n))
		return n
	}
	early := sha256.Sum256([]byte("made-up token key " + uuid.NewString()))
	late := sha256.Sum256([]byte("made-up token key " + uuid.NewString()))
	earlyText := sha256.Sum256([]byte("made-up token text " + uuid.NewString()))
	otherText := sha256.Sum256([]byte("made-up token text " + uuid.NewString()))
	lateText := sha256.Sum256([]byte("made-up token text " + uuid.NewString()))
	earlyExpiry, lateExpiry := now.Add(time.Minute), now.Add(time.Hour)

	first, err := tokens.MarkUsed(ctx, early, earlyText, rule.ID, earlyExpiry, now)
	require.NoError(t, err)
	assert.True(t, first)
	first, err = tokens.MarkUsed(ctx, early, earlyText, rule.ID, lateExpiry, now.Add(time.Second))
	require.NoError(t, err)
	assert.False(t, first, "the same key was stored twice")
	// The same token in another text: the key is the same, the text hash is
	// not.
	first, err = tokens.MarkUsed(ctx, early, otherText, rule.ID, lateExpiry, now.Add(time.Second))
	require.NoError(t, err)
	assert.False(t, first, "a second text of the same token was stored")
	first, err = tokens.MarkUsed(ctx, late, lateText, rule.ID, lateExpiry, now)
	require.NoError(t, err)
	assert.True(t, first)
	assert.Equal(t, 2, rows())

	// A row the released version wrote holds the hash of its token's whole
	// text. It still marks that token as used.
	before := sha256.Sum256([]byte("made-up token text from before " + uuid.NewString()))
	_, err = db.ExecContext(ctx,
		`INSERT INTO workload_enrollment_tokens (token_hash, rule_id, expires_at, used_at) VALUES ($1, $2, $3, $3)`,
		before[:], rule.ID, now.Add(-time.Hour))
	require.NoError(t, err)
	first, err = tokens.MarkUsed(ctx, sha256.Sum256(before[:]), before, rule.ID, lateExpiry, now)
	require.NoError(t, err)
	assert.False(t, first, "a token with a row from before the key was stored again")
	_, err = db.ExecContext(ctx, `DELETE FROM workload_enrollment_tokens WHERE token_hash = $1`, before[:])
	require.NoError(t, err)

	var storedExpiry, storedUse time.Time
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT expires_at, used_at FROM workload_enrollment_tokens WHERE token_hash = $1`, early[:]).Scan(&storedExpiry, &storedUse))
	assert.True(t, storedExpiry.Equal(earlyExpiry), "the second use changed the stored expiry")
	assert.True(t, storedUse.Equal(now), "the second use changed the stored time of use")

	_, err = db.ExecContext(ctx,
		`INSERT INTO workload_enrollment_tokens (token_hash, rule_id, expires_at, used_at) VALUES ($1, $2, $3, $3)`,
		[]byte("too short"), rule.ID, now)
	require.Error(t, err, "a hash that is not 32 bytes was stored")

	// The cutoff is exclusive: a row that expires at the cutoff stays. Other
	// tests' rows are not this rule's, so the count is of this rule's rows.
	_, err = tokens.DeleteExpiredBefore(ctx, earlyExpiry)
	require.NoError(t, err)
	assert.Equal(t, 2, rows())
	_, err = tokens.DeleteExpiredBefore(ctx, earlyExpiry.Add(time.Microsecond))
	require.NoError(t, err)
	assert.Equal(t, 1, rows())

	_, err = db.ExecContext(ctx, `DELETE FROM workload_enrollment_rules WHERE id = $1`, rule.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, rows())
}
