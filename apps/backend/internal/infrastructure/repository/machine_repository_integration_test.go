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

// Migration 153 and MachineRepository against PostgreSQL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestMachine ./internal/infrastructure/repository/...

func machineMigration153(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "migrations", "153_machines_and_scan_policy.sql"))
	require.NoError(t, err)
	return string(raw)
}

// The migration adds its three tables to a database that has migration 152
// and no 153, a second run keeps them, and it changes no row of agents, users
// or organizations. The test drops the tables inside a transaction it rolls
// back.
func TestMachineMigrationOnlyAddsTables(t *testing.T) {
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
	_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS machines, machine_enrollment_tokens, organization_scan_policies`)
	require.NoError(t, err)

	agents, users, orgs := count("agents"), count("users"), count("organizations")
	for run := 1; run <= 2; run++ {
		_, err = tx.ExecContext(ctx, machineMigration153(t))
		require.NoError(t, err, "run %d of the migration", run)
	}
	assert.Equal(t, agents, count("agents"))
	assert.Equal(t, users, count("users"))
	assert.Equal(t, orgs, count("organizations"))
	for _, table := range []string{"machines", "machine_enrollment_tokens", "organization_scan_policies"} {
		assert.Equal(t, 0, count(table), table)
	}

	// The machine record holds these columns and no other.
	rows, err := tx.QueryContext(ctx, `
		SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'machines' ORDER BY ordinal_position`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	columns := make([]string, 0)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		columns = append(columns, name)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"id", "organization_id", "public_key", "name", "tools", "first_seen_at", "last_seen_at", "state"}, columns)
}

func machineTestKey(t *testing.T) []byte {
	t.Helper()
	sum := sha256.Sum256([]byte("made-up machine key " + uuid.NewString()))
	return sum[:]
}

// A token admits machines into its own organization until its uses or its
// time run out, and each refusal names its reason; a refused machine uses up
// nothing; one key is one machine.
func TestMachineRepositoryEnrolsByToken(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	repo := NewMachineRepository(db)
	orgID, _ := workloadSeedOrg(t, db)
	now := time.Now().UTC().Truncate(time.Microsecond)

	mint := func(maxUses int, expiresAt time.Time) [sha256.Size]byte {
		hash := sha256.Sum256([]byte("made-up machine token " + uuid.NewString()))
		require.NoError(t, repo.CreateEnrollmentToken(ctx, &domain.MachineEnrollmentToken{
			ID: uuid.New(), OrganizationID: orgID, TokenHash: hash, MaxUses: maxUses, ExpiresAt: expiresAt, CreatedAt: now,
		}))
		return hash
	}
	uses := func(hash [sha256.Size]byte) int {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT uses FROM machine_enrollment_tokens WHERE token_hash = $1`, hash[:]).Scan(&n))
		return n
	}
	machine := func(key []byte) *domain.Machine {
		return &domain.Machine{
			ID: uuid.New(), PublicKey: key, Name: "build-box", FirstSeenAt: now, LastSeenAt: now, State: domain.MachineStateActive,
			Tools: []domain.MachineTool{{Name: "scanner", Version: "0.9.1"}},
		}
	}

	token := mint(2, now.Add(time.Hour))
	first := machine(machineTestKey(t))
	require.NoError(t, repo.EnrollMachine(ctx, token, now, first))
	assert.Equal(t, orgID, first.OrganizationID, "the machine is of the token's organization")

	stored, err := repo.GetMachine(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, first.PublicKey, stored.PublicKey)
	assert.Equal(t, first.Tools, stored.Tools)
	assert.Equal(t, domain.MachineStateActive, stored.State)
	assert.True(t, stored.FirstSeenAt.Equal(now))

	// The same key again is refused and uses up nothing.
	assert.ErrorIs(t, repo.EnrollMachine(ctx, token, now, machine(first.PublicKey)), domain.ErrMachineKeyEnrolled)
	assert.Equal(t, 1, uses(token))

	require.NoError(t, repo.EnrollMachine(ctx, token, now, machine(machineTestKey(t))))
	assert.ErrorIs(t, repo.EnrollMachine(ctx, token, now, machine(machineTestKey(t))), domain.ErrMachineTokenUsedUp)
	assert.Equal(t, 2, uses(token))

	expired := mint(5, now.Add(time.Minute))
	assert.ErrorIs(t, repo.EnrollMachine(ctx, expired, now.Add(time.Minute), machine(machineTestKey(t))), domain.ErrMachineTokenExpired)
	assert.Equal(t, 0, uses(expired))

	unknown := sha256.Sum256([]byte("nobody minted " + uuid.NewString()))
	assert.ErrorIs(t, repo.EnrollMachine(ctx, unknown, now, machine(machineTestKey(t))), domain.ErrMachineTokenUnknown)

	machines, err := repo.ListMachines(ctx, orgID)
	require.NoError(t, err)
	assert.Len(t, machines, 2)

	_, err = repo.GetMachine(ctx, uuid.New())
	assert.ErrorIs(t, err, domain.ErrMachineNotFound)
}

// Each statement that takes an organization keeps to it: another
// organization lists none of the machines, changes no state, moves no
// last-seen time, and reads and writes only its own policy. Deleting an
// organization deletes its machines, tokens and policy.
func TestMachineRepositoryKeepsToTheOrganization(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	repo := NewMachineRepository(db)
	orgA, _ := workloadSeedOrg(t, db)
	orgB, _ := workloadSeedOrg(t, db)
	now := time.Now().UTC().Truncate(time.Microsecond)

	token := sha256.Sum256([]byte("made-up machine token " + uuid.NewString()))
	require.NoError(t, repo.CreateEnrollmentToken(ctx, &domain.MachineEnrollmentToken{
		ID: uuid.New(), OrganizationID: orgA, TokenHash: token, MaxUses: 1, ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}))
	machine := &domain.Machine{
		ID: uuid.New(), PublicKey: machineTestKey(t), Name: "build-box", Tools: []domain.MachineTool{},
		FirstSeenAt: now, LastSeenAt: now, State: domain.MachineStateActive,
	}
	require.NoError(t, repo.EnrollMachine(ctx, token, now, machine))

	others, err := repo.ListMachines(ctx, orgB)
	require.NoError(t, err)
	assert.Empty(t, others)
	_, err = repo.SetMachineState(ctx, orgB, machine.ID, domain.MachineStateSuspended)
	assert.ErrorIs(t, err, domain.ErrMachineNotFound)
	require.NoError(t, repo.TouchMachine(ctx, orgB, machine.ID, now.Add(time.Hour)))
	stored, err := repo.GetMachine(ctx, machine.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.MachineStateActive, stored.State)
	assert.True(t, stored.LastSeenAt.Equal(now), "another organization moved the last-seen time")

	require.NoError(t, repo.TouchMachine(ctx, orgA, machine.ID, now.Add(time.Minute)))
	suspended, err := repo.SetMachineState(ctx, orgA, machine.ID, domain.MachineStateSuspended)
	require.NoError(t, err)
	assert.Equal(t, domain.MachineStateSuspended, suspended.State)
	assert.True(t, suspended.LastSeenAt.Equal(now.Add(time.Minute)))
	_, err = repo.SetMachineState(ctx, orgA, machine.ID, domain.MachineStateRemoved)
	require.NoError(t, err)
	_, err = repo.SetMachineState(ctx, orgA, machine.ID, domain.MachineStateActive)
	assert.ErrorIs(t, err, domain.ErrMachineNotFound, "a removed machine stays removed")

	// One policy per organization, the version one more with each write.
	none, err := repo.GetScanPolicy(ctx, orgA)
	require.NoError(t, err)
	assert.Nil(t, none)
	documentA := json.RawMessage(`{"ignores":[],"thresholds":{"owner":"a"},"waivers":[]}`)
	documentB := json.RawMessage(`{"ignores":[],"thresholds":{"owner":"b"},"waivers":[]}`)
	policy, err := repo.PutScanPolicy(ctx, orgA, documentA, now)
	require.NoError(t, err)
	assert.EqualValues(t, 1, policy.Version)
	policy, err = repo.PutScanPolicy(ctx, orgA, documentA, now.Add(time.Second))
	require.NoError(t, err)
	assert.EqualValues(t, 2, policy.Version)
	policy, err = repo.PutScanPolicy(ctx, orgB, documentB, now)
	require.NoError(t, err)
	assert.EqualValues(t, 1, policy.Version)

	readA, err := repo.GetScanPolicy(ctx, orgA)
	require.NoError(t, err)
	assert.Equal(t, orgA, readA.OrganizationID)
	assert.Equal(t, string(documentA), string(readA.Document), "the document is read back byte for byte")
	assert.EqualValues(t, 2, readA.Version)
	readB, err := repo.GetScanPolicy(ctx, orgB)
	require.NoError(t, err)
	assert.Equal(t, string(documentB), string(readB.Document))

	_, err = db.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, orgA)
	require.NoError(t, err)
	for _, table := range []string{"machines", "machine_enrollment_tokens", "organization_scan_policies"} {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE organization_id = $1`, orgA).Scan(&n))
		assert.Equal(t, 0, n, table)
	}
}
