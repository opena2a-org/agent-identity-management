//go:build integration

package repository

import (
	"context"
	"database/sql"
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

// Migration 143 and WorkloadEnrollmentRuleRepository against PostgreSQL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestWorkloadEnrollmentRule ./internal/infrastructure/repository/...

func workloadMigration143(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "migrations", "143_workload_enrollment_rules.sql"))
	require.NoError(t, err)
	return string(raw)
}

// The migration adds the table to a database that has migration 142 and no
// 143, a second run keeps it, and it changes no row of agents, users or
// organizations. The test drops the table inside a transaction it rolls back.
func TestWorkloadEnrollmentRuleMigrationOnlyAddsATable(t *testing.T) {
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
	// workload_enrollment_tokens (migration 144) refers to the rules; it goes
	// first, and the rollback brings both back.
	_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS workload_enrollment_tokens`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS workload_enrollment_rules`)
	require.NoError(t, err)

	agents, users, orgs := count("agents"), count("users"), count("organizations")
	for run := 1; run <= 2; run++ {
		_, err = tx.ExecContext(ctx, workloadMigration143(t))
		require.NoError(t, err, "run %d of the migration", run)
	}
	assert.Equal(t, agents, count("agents"))
	assert.Equal(t, users, count("users"))
	assert.Equal(t, orgs, count("organizations"))
	assert.Equal(t, 0, count("workload_enrollment_rules"))
}

func workloadSeedOrg(t *testing.T, db *sql.DB) (orgID, userID uuid.UUID) {
	t.Helper()
	orgID, userID = uuid.New(), uuid.New()
	suffix := orgID.String()[:8]
	_, err := db.Exec(`INSERT INTO organizations (id, name, domain) VALUES ($1, $2, $3)`,
		orgID, "workload-org-"+suffix, "workload-"+suffix+".example.invalid")
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO users (id, organization_id, email, name, role, provider, provider_id)
		VALUES ($1, $2, $3, 'workload admin', 'admin', 'local', $4)`,
		userID, orgID, "workload-"+suffix+"@example.invalid", "local-"+suffix)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM organizations WHERE id = $1`, orgID) })
	return orgID, userID
}

func TestWorkloadEnrollmentRuleRepositoryRoundTrip(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	repo := NewWorkloadEnrollmentRuleRepository(db)
	orgA, userA := workloadSeedOrg(t, db)
	orgB, _ := workloadSeedOrg(t, db)

	issuer := "https://tokens-" + uuid.NewString()[:8] + ".example.test"
	now := time.Now().UTC().Truncate(time.Microsecond)
	rule := &domain.WorkloadEnrollmentRule{
		ID: uuid.New(), OrganizationID: orgA, Name: "environment", Issuer: issuer,
		TenantClaim: "org_id", TenantValue: "acme", ClaimMatches: map[string]string{"env": "prod"},
		KeySet:       json.RawMessage(`{"keys":[{"kty":"OKP","crv":"Ed25519","x":"bWFkZS11cA"}]}`),
		Capabilities: []string{"agents:register"}, OwnerUserID: &userA,
		Source: domain.WorkloadEnrollmentSourceEnvironment, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, repo.Create(ctx, rule))
	require.Error(t, repo.Create(ctx, &domain.WorkloadEnrollmentRule{
		ID: uuid.New(), OrganizationID: orgA, Name: "environment", Issuer: issuer, TenantClaim: "org_id", TenantValue: "x",
		KeySet: rule.KeySet, Source: domain.WorkloadEnrollmentSourceAdmin, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}), "the name is unique in an organization")

	got, err := repo.GetByID(ctx, rule.ID)
	require.NoError(t, err)
	assert.Equal(t, "acme", got.TenantValue)
	assert.Equal(t, map[string]string{"env": "prod"}, got.ClaimMatches)
	assert.Equal(t, []string{"agents:register"}, got.Capabilities)
	assert.JSONEq(t, string(rule.KeySet), string(got.KeySet))
	require.NotNil(t, got.OwnerUserID)

	byName, err := repo.GetByOrganizationAndName(ctx, orgA, "environment")
	require.NoError(t, err)
	assert.Equal(t, rule.ID, byName.ID)
	_, err = repo.GetByOrganizationAndName(ctx, orgB, "environment")
	assert.ErrorIs(t, err, domain.ErrWorkloadEnrollmentRuleNotFound)

	held, err := repo.HeldByOtherOrganization(ctx, orgB, issuer, "org_id", "acme")
	require.NoError(t, err)
	assert.True(t, held)
	held, err = repo.HeldByOtherOrganization(ctx, orgA, issuer, "org_id", "acme")
	require.NoError(t, err)
	assert.False(t, held)

	gotOrg, gotUser, err := repo.FirstAdministrator(ctx, "workload-"+orgA.String()[:8]+".example.invalid")
	require.NoError(t, err)
	assert.Equal(t, [2]uuid.UUID{orgA, userA}, [2]uuid.UUID{gotOrg, gotUser})

	rule.TenantValue, rule.UpdatedAt = "globex", now.Add(time.Second)
	require.NoError(t, repo.Update(ctx, rule))
	listed, err := repo.ListEnabledByIssuer(ctx, issuer)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "globex", listed[0].TenantValue)

	// Deleting the owner's account leaves the rule with no owner.
	_, err = db.Exec(`DELETE FROM users WHERE id = $1`, userA)
	require.NoError(t, err)
	got, err = repo.GetByID(ctx, rule.ID)
	require.NoError(t, err)
	assert.Nil(t, got.OwnerUserID)

	rule.Enabled, rule.OwnerUserID = false, nil
	require.NoError(t, repo.Update(ctx, rule))
	listed, err = repo.ListEnabledByIssuer(ctx, issuer)
	require.NoError(t, err)
	assert.Empty(t, listed)

	_, _, err = repo.FirstAdministrator(ctx, "workload-"+orgA.String()[:8]+".example.invalid")
	assert.ErrorIs(t, err, domain.ErrWorkloadEnrollmentNoAdministrator)
}
