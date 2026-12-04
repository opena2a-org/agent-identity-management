//go:build integration

package repository

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// agents.revoked_at, the store of the issuer's revocation list, and migration
// 145, against a real database:
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run 'TestRevokedAt|TestIssuerRevocationListRepository|TestMigration145' \
//	  ./internal/infrastructure/repository/...
//
// Each test reads and changes only the agents it seeded, but for the
// migration's own UPDATE, which writes revoked_at on revoked rows that hold
// none.

const revokedAtEntryLife = time.Hour + 30*time.Second

// revokedAtDBNow reads the database's clock.
func revokedAtDBNow(t *testing.T, db *sql.DB) time.Time {
	t.Helper()
	var now time.Time
	require.NoError(t, db.QueryRow(`SELECT clock_timestamp()`).Scan(&now))
	return now
}

// revokedAtOf reads an agent's revoked_at; nil is NULL.
func revokedAtOf(t *testing.T, db *sql.DB, id uuid.UUID) *time.Time {
	t.Helper()
	var at sql.NullTime
	require.NoError(t, db.QueryRow(`SELECT revoked_at FROM agents WHERE id = $1`, id).Scan(&at))
	if !at.Valid {
		return nil
	}
	return &at.Time
}

// agentRowWithoutRevokedAt returns every column of an agent's row but
// revoked_at, as JSON text.
func agentRowWithoutRevokedAt(t *testing.T, db *sql.DB, id uuid.UUID) string {
	t.Helper()
	var row string
	require.NoError(t, db.QueryRow(`SELECT (to_jsonb(a) - 'revoked_at')::text FROM agents a WHERE id = $1`, id).Scan(&row))
	return row
}

func liveRevokedByID(agents []domain.RevokedAgent) map[uuid.UUID]time.Time {
	byID := make(map[uuid.UUID]time.Time, len(agents))
	for _, agent := range agents {
		byID[agent.ID] = agent.RevokedAt
	}
	return byID
}

// A revocation through SetAgentStatusTx and one through Update both write
// revoked_at with the database's clock. A second save keeps it, and a status
// that is not revoked clears it.
func TestRevokedAtIsWrittenByTheDatabaseWithTheStatus(t *testing.T) {
	db := keyExpiryTestDB(t)
	ctx := context.Background()
	repo := NewAgentRepository(db)
	ids := seedKeyExpiryAgents(t, db, []keyExpiryFixture{{status: "verified"}, {status: "verified"}})
	byStatement, byUpdate := ids[0], ids[1]
	require.Nil(t, revokedAtOf(t, db, byStatement))

	// SetAgentStatusTx.
	before := revokedAtDBNow(t, db)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, SetAgentStatusTx(ctx, tx, byStatement, domain.AgentStatusVerified, domain.AgentStatusRevoked, nil))
	require.NoError(t, tx.Commit())
	after := revokedAtDBNow(t, db)
	at := revokedAtOf(t, db, byStatement)
	require.NotNil(t, at, "a revocation writes revoked_at")
	assert.False(t, at.Before(before), "revoked_at is not before the database's time before the statement")
	assert.False(t, at.After(after), "revoked_at is not after the database's time after the statement")
	assert.Equal(t, "revoked", agentStatus(t, db, byStatement))

	// A status that is not revoked clears it.
	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, SetAgentStatusTx(ctx, tx, byStatement, domain.AgentStatusRevoked, domain.AgentStatusSuspended, nil))
	require.NoError(t, tx.Commit())
	assert.Nil(t, revokedAtOf(t, db, byStatement), "a status that is not revoked clears revoked_at")

	// Update, saved twice.
	agent, err := repo.GetByID(byUpdate)
	require.NoError(t, err)
	agent.Status = domain.AgentStatusRevoked
	before = revokedAtDBNow(t, db)
	require.NoError(t, repo.Update(agent))
	after = revokedAtDBNow(t, db)
	first := revokedAtOf(t, db, byUpdate)
	require.NotNil(t, first, "an Update that writes revoked writes revoked_at")
	assert.False(t, first.Before(before))
	assert.False(t, first.After(after))

	agent.Description = "saved a second time"
	require.NoError(t, repo.Update(agent))
	second := revokedAtOf(t, db, byUpdate)
	require.NotNil(t, second)
	assert.True(t, first.Equal(*second), "the second save keeps revoked_at")

	agent.Status = domain.AgentStatusSuspended
	require.NoError(t, repo.Update(agent))
	assert.Nil(t, revokedAtOf(t, db, byUpdate), "an Update to a status that is not revoked clears revoked_at")
}

// LiveRevoked returns the revoked agents inside the life by the database's
// clock, a revoked row with no revoked_at among them, dated at the read, and
// no agent that is not revoked. NextList returns rising numbers, also to
// callers that ask at the same time.
func TestIssuerRevocationListRepositoryReadsTheLiveRevokedAgents(t *testing.T) {
	db := keyExpiryTestDB(t)
	ctx := context.Background()
	store := NewIssuerRevocationListRepository(db)
	ids := seedKeyExpiryAgents(t, db, []keyExpiryFixture{
		{status: "revoked"}, {status: "revoked"}, {status: "revoked"}, {status: "revoked"}, {status: "verified"},
	})
	inside, justInside, outside, undated, notRevoked := ids[0], ids[1], ids[2], ids[3], ids[4]
	_, err := db.Exec(`UPDATE agents SET revoked_at = NOW() - INTERVAL '10 minutes' WHERE id = $1`, inside)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE agents SET revoked_at = NOW() - $2::double precision * INTERVAL '1 second' + INTERVAL '1 minute' WHERE id = $1`,
		justInside, revokedAtEntryLife.Seconds())
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE agents SET revoked_at = NOW() - $2::double precision * INTERVAL '1 second' WHERE id = $1`,
		outside, revokedAtEntryLife.Seconds())
	require.NoError(t, err)
	require.Nil(t, revokedAtOf(t, db, undated))

	before := revokedAtDBNow(t, db)
	live, err := store.LiveRevoked(ctx, revokedAtEntryLife)
	require.NoError(t, err)
	after := revokedAtDBNow(t, db)
	byID := liveRevokedByID(live)
	require.Contains(t, byID, inside)
	assert.True(t, byID[inside].Equal(*revokedAtOf(t, db, inside)), "the time returned is the stored revoked_at")
	assert.Contains(t, byID, justInside)
	assert.NotContains(t, byID, outside, "an agent revoked one entry life ago is not alive")
	assert.NotContains(t, byID, notRevoked)
	require.Contains(t, byID, undated, "a revoked row with no revoked_at counts as alive")
	assert.False(t, byID[undated].Before(before), "it is dated at the read")
	assert.False(t, byID[undated].After(after))
	for i := 1; i < len(live); i++ {
		assert.False(t, live[i].RevokedAt.Before(live[i-1].RevokedAt), "ordered by revoked_at")
	}

	number, numbered, err := store.NextList(ctx, revokedAtEntryLife)
	require.NoError(t, err)
	numberedByID := liveRevokedByID(numbered)
	assert.Contains(t, numberedByID, inside)
	assert.Contains(t, numberedByID, undated)
	assert.NotContains(t, numberedByID, outside)
	again, _, err := store.NextList(ctx, revokedAtEntryLife)
	require.NoError(t, err)
	assert.Greater(t, again, number)

	// Eight callers at once, as servers on one database are: no number
	// repeats, and each is above the ones before.
	var wg sync.WaitGroup
	numbers := make([]int64, 8)
	errs := make([]error, 8)
	for i := range numbers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			numbers[i], _, errs[i] = NewIssuerRevocationListRepository(db).NextList(ctx, revokedAtEntryLife)
		}(i)
	}
	wg.Wait()
	seen := map[int64]bool{}
	for i, n := range numbers {
		require.NoError(t, errs[i])
		assert.Greater(t, n, again)
		assert.False(t, seen[n], "a number repeats")
		seen[n] = true
	}

	// A read whose deadline has passed returns an error and takes no number.
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	_, err = store.LiveRevoked(expired, revokedAtEntryLife)
	require.Error(t, err)
	_, _, err = store.NextList(expired, revokedAtEntryLife)
	require.Error(t, err)
}

// Migration 145 on revoked rows that hold no revoked_at: a row written within
// the last day gets the migration's time, an older row its updated_at, and
// nothing else of any row changes, updated_at least of all. A second run
// changes nothing.
func TestMigration145DatesRevokedRowsAndKeepsUpdatedAt(t *testing.T) {
	db := keyExpiryTestDB(t)
	ctx := context.Background()
	migration, err := os.ReadFile("../../../migrations/145_agent_revoked_at.sql")
	require.NoError(t, err)

	ids := seedKeyExpiryAgents(t, db, []keyExpiryFixture{{status: "revoked"}, {status: "revoked"}, {status: "verified"}, {status: "suspended"}})
	recent, old, verified, suspended := ids[0], ids[1], ids[2], ids[3]
	// The rows as they were before the migration: no revoked_at, and an
	// updated_at one minute and one month old. The trigger on agents sets
	// updated_at on every UPDATE, so it is off while the rows are planted.
	plant, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = plant.Exec(`ALTER TABLE agents DISABLE TRIGGER update_agents_updated_at`)
	require.NoError(t, err)
	for id, age := range map[uuid.UUID]string{recent: "1 minute", old: "1 month", verified: "2 minutes", suspended: "2 months"} {
		_, err = plant.Exec(`UPDATE agents SET revoked_at = NULL, updated_at = NOW() - $2::interval WHERE id = $1`, id, age)
		require.NoError(t, err)
	}
	_, err = plant.Exec(`ALTER TABLE agents ENABLE TRIGGER update_agents_updated_at`)
	require.NoError(t, err)
	require.NoError(t, plant.Commit())

	updatedAt := func(id uuid.UUID) time.Time {
		var at time.Time
		require.NoError(t, db.QueryRow(`SELECT updated_at FROM agents WHERE id = $1`, id).Scan(&at))
		return at
	}
	headNumber := func() int64 {
		var number int64
		require.NoError(t, db.QueryRow(`SELECT number FROM issuer_revocation_list_head`).Scan(&number))
		return number
	}
	plantedUpdatedAt := map[uuid.UUID]time.Time{}
	plantedRow := map[uuid.UUID]string{}
	for _, id := range ids {
		plantedUpdatedAt[id] = updatedAt(id)
		plantedRow[id] = agentRowWithoutRevokedAt(t, db, id)
	}
	require.WithinDuration(t, revokedAtDBNow(t, db).AddDate(0, -1, 0), plantedUpdatedAt[old], 24*time.Hour*2)
	numberBefore := headNumber()

	// run applies the migration as the runner does: in one transaction, in
	// the service scope.
	run := func() {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.Exec(`SELECT set_config('app.rls_service_scope', 'on', true)`)
		require.NoError(t, err)
		_, err = tx.Exec(string(migration))
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
	}

	before := revokedAtDBNow(t, db)
	run()
	after := revokedAtDBNow(t, db)

	recentAt := revokedAtOf(t, db, recent)
	require.NotNil(t, recentAt)
	assert.False(t, recentAt.Before(before), "a row written within the last day gets the migration's time")
	assert.False(t, recentAt.After(after))
	oldAt := revokedAtOf(t, db, old)
	require.NotNil(t, oldAt)
	assert.True(t, oldAt.Equal(plantedUpdatedAt[old]), "an older row gets its updated_at")
	assert.Nil(t, revokedAtOf(t, db, verified), "a row that is not revoked gets no revoked_at")
	assert.Nil(t, revokedAtOf(t, db, suspended))
	for _, id := range ids {
		assert.True(t, updatedAt(id).Equal(plantedUpdatedAt[id]), "updated_at of %s is the one planted", agentStatus(t, db, id))
		assert.Equal(t, plantedRow[id], agentRowWithoutRevokedAt(t, db, id), "no column but revoked_at changed")
	}
	assert.Equal(t, numberBefore, headNumber(), "the number of the last list is kept")

	var enabled string
	require.NoError(t, db.QueryRow(`SELECT tgenabled FROM pg_trigger WHERE tgrelid = 'agents'::regclass AND tgname = 'update_agents_updated_at'`).Scan(&enabled))
	assert.Equal(t, "O", enabled, "the trigger that sets updated_at is on again after the migration")
	_, err = db.Exec(`UPDATE agents SET description = 'written after the migration' WHERE id = $1`, verified)
	require.NoError(t, err)
	assert.True(t, updatedAt(verified).After(plantedUpdatedAt[verified]), "a later write sets updated_at as before")

	// A second run changes nothing.
	afterFirst := map[uuid.UUID]string{}
	revokedAtAfterFirst := map[uuid.UUID]*time.Time{}
	for _, id := range ids {
		afterFirst[id] = agentRowWithoutRevokedAt(t, db, id)
		revokedAtAfterFirst[id] = revokedAtOf(t, db, id)
	}
	run()
	for _, id := range ids {
		assert.Equal(t, afterFirst[id], agentRowWithoutRevokedAt(t, db, id), "a second run changes no column")
		now := revokedAtOf(t, db, id)
		if revokedAtAfterFirst[id] == nil {
			assert.Nil(t, now)
			continue
		}
		require.NotNil(t, now)
		assert.True(t, now.Equal(*revokedAtAfterFirst[id]), "a second run keeps revoked_at")
	}
	assert.Equal(t, numberBefore, headNumber())
}
