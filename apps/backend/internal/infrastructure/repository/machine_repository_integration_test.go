//go:build integration

package repository

import (
	"context"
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

// Migration 153 and MachineRepository against PostgreSQL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestMachine ./internal/infrastructure/repository/...

func machineMigration153(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "migrations", "153_machines.sql"))
	require.NoError(t, err)
	return string(raw)
}

// The migration adds its three tables to a database that holds an agent and
// has no migration 153, a second run keeps them, and it changes no row and no
// column of agents, users or organizations. The test drops the tables inside
// a transaction it rolls back.
func TestMachineMigrationOnlyAddsTablesToADatabaseThatHoldsAgents(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	orgID, userID := workloadSeedOrg(t, db)
	agentID := uuid.New()
	_, err := db.Exec(`INSERT INTO agents (id, name, display_name, agent_type, created_by, organization_id)
		VALUES ($1, $2, $2, 'service', $3, $4)`, agentID, "machine-migration-"+agentID.String()[:8], userID, orgID)
	require.NoError(t, err)

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	count := func(query string) int {
		var n int
		require.NoError(t, tx.QueryRowContext(ctx, query).Scan(&n))
		return n
	}
	columns := `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name IN ('agents', 'users', 'organizations')`
	for _, table := range []string{"organization_scan_policies", "machine_enrollment_tokens", "machines"} {
		_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+table)
		require.NoError(t, err)
	}

	agents, users, orgs := count(`SELECT count(*) FROM agents`), count(`SELECT count(*) FROM users`), count(`SELECT count(*) FROM organizations`)
	require.Positive(t, agents, "the database holds an agent")
	before := count(columns)
	for run := 1; run <= 2; run++ {
		_, err = tx.ExecContext(ctx, machineMigration153(t))
		require.NoError(t, err, "run %d of the migration", run)
	}
	assert.Equal(t, agents, count(`SELECT count(*) FROM agents`))
	assert.Equal(t, users, count(`SELECT count(*) FROM users`))
	assert.Equal(t, orgs, count(`SELECT count(*) FROM organizations`))
	assert.Equal(t, before, count(columns), "no existing record gains a field")
	assert.Equal(t, 0, count(`SELECT count(*) FROM machines`))
	assert.Equal(t, 0, count(`SELECT count(*) FROM machine_enrollment_tokens`))
	assert.Equal(t, 0, count(`SELECT count(*) FROM organization_scan_policies`))
}

// The machines table holds the fields of the record and no other.
func TestMachineTableHoldsOnlyTheListedColumns(t *testing.T) {
	db := userDeleteTestDB(t)
	rows, err := db.Query(`SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'machines' ORDER BY ordinal_position`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var columns []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		columns = append(columns, name)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"id", "organization_id", "public_key", "name", "tools", "first_seen_at", "last_seen_at", "state"}, columns)
}

func machineSeedToken(t *testing.T, repo *MachineRepository, org uuid.UUID, maxUses int, expiresAt time.Time) []byte {
	t.Helper()
	hash := domain.HashMachineEnrollmentToken(domain.MachineEnrollmentTokenPrefix + uuid.NewString())
	require.NoError(t, repo.CreateEnrollmentToken(context.Background(), &domain.MachineEnrollmentToken{
		ID: uuid.New(), OrganizationID: org, TokenHash: hash, MaxUses: maxUses, ExpiresAt: expiresAt, CreatedAt: time.Now().UTC(),
	}))
	return hash
}

func machineOfKey(key string, now time.Time) *domain.Machine {
	return &domain.Machine{
		ID: uuid.New(), PublicKey: key, Name: "build runner",
		Tools:       []domain.MachineTool{{Name: "scanner", Version: "1.4.0"}},
		FirstSeenAt: now, LastSeenAt: now, State: domain.MachineStateActive,
	}
}

func TestMachineRepositoryEnrollSpendsTheToken(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	repo := NewMachineRepository(db)
	org, _ := workloadSeedOrg(t, db)
	now := time.Now().UTC().Truncate(time.Microsecond)

	uses := func(hash []byte) int {
		var n int
		require.NoError(t, db.QueryRow(`SELECT uses FROM machine_enrollment_tokens WHERE token_hash = $1`, hash).Scan(&n))
		return n
	}

	token := machineSeedToken(t, repo, org, 2, now.Add(time.Hour))
	keyOne, keyTwo, keyThree := "key-"+uuid.NewString(), "key-"+uuid.NewString(), "key-"+uuid.NewString()

	first, err := repo.EnrollMachine(ctx, token, machineOfKey(keyOne, now), now)
	require.NoError(t, err)
	assert.Equal(t, org, first.OrganizationID, "the organization is the token's")
	assert.Equal(t, domain.MachineStateActive, first.State)
	assert.Equal(t, []domain.MachineTool{{Name: "scanner", Version: "1.4.0"}}, first.Tools)
	assert.True(t, first.FirstSeenAt.Equal(now))

	// The same key again is the same machine, with what it sent last.
	later := now.Add(time.Minute)
	again := machineOfKey(keyOne, later)
	again.Name, again.Tools = "build runner, renamed", nil
	second, err := repo.EnrollMachine(ctx, token, again, later)
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, "build runner, renamed", second.Name)
	assert.Empty(t, second.Tools)
	assert.True(t, second.FirstSeenAt.Equal(now))
	assert.True(t, second.LastSeenAt.Equal(later))
	assert.Equal(t, 2, uses(token))

	_, err = repo.EnrollMachine(ctx, token, machineOfKey(keyTwo, now), now)
	assert.ErrorIs(t, err, domain.ErrMachineEnrollmentTokenUsedUp)
	assert.Equal(t, 2, uses(token))

	expired := machineSeedToken(t, repo, org, 5, now)
	_, err = repo.EnrollMachine(ctx, expired, machineOfKey(keyTwo, now), now)
	assert.ErrorIs(t, err, domain.ErrMachineEnrollmentTokenExpired)

	_, err = repo.EnrollMachine(ctx, domain.HashMachineEnrollmentToken("never minted "+uuid.NewString()), machineOfKey(keyTwo, now), now)
	assert.ErrorIs(t, err, domain.ErrMachineEnrollmentTokenUnknown)

	// A suspended or removed machine is refused, and the refusal spends no use.
	fresh := machineSeedToken(t, repo, org, 5, now.Add(time.Hour))
	third, err := repo.EnrollMachine(ctx, fresh, machineOfKey(keyThree, now), now)
	require.NoError(t, err)
	_, err = repo.SetMachineState(ctx, org, third.ID, domain.MachineStateSuspended)
	require.NoError(t, err)
	_, err = repo.EnrollMachine(ctx, fresh, machineOfKey(keyThree, now), now)
	assert.ErrorIs(t, err, domain.ErrMachineSuspended)
	_, err = repo.SetMachineState(ctx, org, third.ID, domain.MachineStateRemoved)
	require.NoError(t, err)
	_, err = repo.EnrollMachine(ctx, fresh, machineOfKey(keyThree, now), now)
	assert.ErrorIs(t, err, domain.ErrMachineRemoved)
	assert.Equal(t, 1, uses(fresh))

	machines, err := repo.ListMachines(ctx, org)
	require.NoError(t, err)
	require.Len(t, machines, 2)
}

// Every statement that names an organization keeps to it: one organization's
// administrator neither lists nor changes another's machine, and each reads
// its own policy.
func TestMachineRepositoryKeepsTheOrganizationBoundary(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	repo := NewMachineRepository(db)
	orgA, _ := workloadSeedOrg(t, db)
	orgB, _ := workloadSeedOrg(t, db)
	now := time.Now().UTC().Truncate(time.Microsecond)

	// One key enrolled with two organizations is two machines.
	key := "key-" + uuid.NewString()
	machineA, err := repo.EnrollMachine(ctx, machineSeedToken(t, repo, orgA, 1, now.Add(time.Hour)), machineOfKey(key, now), now)
	require.NoError(t, err)
	machineB, err := repo.EnrollMachine(ctx, machineSeedToken(t, repo, orgB, 1, now.Add(time.Hour)), machineOfKey(key, now), now)
	require.NoError(t, err)
	assert.NotEqual(t, machineA.ID, machineB.ID)
	assert.Equal(t, orgB, machineB.OrganizationID)

	listed, err := repo.ListMachines(ctx, orgA)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, machineA.ID, listed[0].ID)

	_, err = repo.SetMachineState(ctx, orgA, machineB.ID, domain.MachineStateSuspended)
	assert.ErrorIs(t, err, domain.ErrMachineNotFound)
	seen := now.Add(time.Hour)
	require.NoError(t, repo.TouchMachine(ctx, orgA, machineB.ID, seen))
	got, err := repo.GetMachine(ctx, machineB.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.MachineStateActive, got.State)
	assert.True(t, got.LastSeenAt.Equal(now), "another organization's touch changed nothing")
	require.NoError(t, repo.TouchMachine(ctx, orgB, machineB.ID, seen))
	got, err = repo.GetMachine(ctx, machineB.ID)
	require.NoError(t, err)
	assert.True(t, got.LastSeenAt.Equal(seen))
	_, err = repo.GetMachine(ctx, uuid.New())
	assert.ErrorIs(t, err, domain.ErrMachineNotFound)

	_, err = repo.GetScanPolicy(ctx, orgA)
	assert.ErrorIs(t, err, domain.ErrScanPolicyNotFound)
	policyA, err := repo.PutScanPolicy(ctx, orgA, json.RawMessage(`[{"path":"vendor/**"}]`), json.RawMessage(`[]`), json.RawMessage(`{"failOn":"high"}`), now)
	require.NoError(t, err)
	assert.Equal(t, 1, policyA.Version)
	policyA, err = repo.PutScanPolicy(ctx, orgA, json.RawMessage(`[]`), json.RawMessage(`[{"rule":"SEC-12"}]`), json.RawMessage(`{"failOn":"critical"}`), now.Add(time.Second))
	require.NoError(t, err)
	assert.Equal(t, 2, policyA.Version)

	_, err = repo.GetScanPolicy(ctx, orgB)
	assert.ErrorIs(t, err, domain.ErrScanPolicyNotFound, "organization A's policy is not organization B's")
	policyB, err := repo.PutScanPolicy(ctx, orgB, json.RawMessage(`[]`), json.RawMessage(`[]`), json.RawMessage(`{"failOn":"low"}`), now)
	require.NoError(t, err)
	assert.Equal(t, 1, policyB.Version)

	readA, err := repo.GetScanPolicy(ctx, orgA)
	require.NoError(t, err)
	assert.Equal(t, orgA, readA.OrganizationID)
	assert.Equal(t, 2, readA.Version)
	assert.JSONEq(t, `{"failOn":"critical"}`, string(readA.Thresholds))
	assert.JSONEq(t, `[{"rule":"SEC-12"}]`, string(readA.Waivers))
	assert.True(t, readA.UpdatedAt.Equal(now.Add(time.Second)))
}
