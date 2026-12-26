//go:build integration

package application

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// Reports sent at the same moment for one task count it once, against
// PostgreSQL: the task's transition to a final state is one conditional
// UPDATE, and only the report whose statement changes the row counts. The
// client's reports write no row of the remote agent, in a2a_trust_scores
// (where the trigger on a2a_peer_trust would write one) or in a2a_peer_trust,
// whether the remote agent is in another organization or in the client's.
//
// Build-tag gated: requires Postgres reachable via TEST_DATABASE_URL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestA2ATaskReportsAtTheSameMoment ./internal/application/...
func TestA2ATaskReportsAtTheSameMomentCountOnce_Postgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping the concurrent task report test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Ping())
	ctx := context.Background()

	clientOrg, clientUser := seedOrgAndUser(t, db, ctx, "a2a-once-client")
	otherOrg, otherUser := seedOrgAndUser(t, db, ctx, "a2a-once-other")

	svc := &A2AService{
		taskRepo:       repository.NewA2ATaskRepository(db),
		peerTrustRepo:  repository.NewA2APeerTrustRepository(db),
		trustScoreRepo: repository.NewA2ATrustScoreRepository(db),
	}

	cases := []struct {
		name                  string
		remoteOrg, remoteUser uuid.UUID
		final                 domain.A2ATaskState
		completed, failed     int
	}{
		{"remote agent of another organization", otherOrg, otherUser, domain.A2ATaskStateCompleted, 1, 0},
		{"remote agent of the same organization", clientOrg, clientUser, domain.A2ATaskStateFailed, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, remote, taskID := uuid.New(), uuid.New(), uuid.New()
			t.Cleanup(func() {
				_, _ = db.ExecContext(ctx, `DELETE FROM a2a_tasks WHERE id = $1`, taskID)
				_, _ = db.ExecContext(ctx, `DELETE FROM a2a_peer_trust WHERE agent_id IN ($1, $2)`, client, remote)
				_, _ = db.ExecContext(ctx, `DELETE FROM a2a_trust_scores WHERE agent_id IN ($1, $2)`, client, remote)
				_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE id IN ($1, $2)`, client, remote)
			})
			for _, agent := range []struct{ id, org, user uuid.UUID }{
				{client, clientOrg, clientUser},
				{remote, tc.remoteOrg, tc.remoteUser},
			} {
				_, err := db.ExecContext(ctx,
					`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, trust_score, created_by, created_at, updated_at)
					 VALUES ($1, $2, $3, $4, 'ai_agent', 'verified', 0.5, $5, NOW(), NOW())`,
					agent.id, agent.org, "a2a-once-agent-"+agent.id.String()[:8], "A2A Once Agent", agent.user)
				require.NoError(t, err)
			}
			_, err := db.ExecContext(ctx,
				`INSERT INTO a2a_tasks (id, external_task_id, client_agent_id, remote_agent_id, state)
				 VALUES ($1, $2, $3, $4, 'SUBMITTED')`,
				taskID, "once-"+taskID.String()[:8], client, remote)
			require.NoError(t, err)

			require.NoError(t, svc.UpdateA2ATaskState(ctx, taskID, domain.A2ATaskStateWorking, "", ""))

			const reports = 12
			var wg sync.WaitGroup
			errs := make([]error, reports)
			start := make(chan struct{})
			for i := 0; i < reports; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					errs[i] = svc.UpdateA2ATaskState(ctx, taskID, tc.final, "", "")
				}(i)
			}
			close(start)
			wg.Wait()
			for _, err := range errs {
				assert.NoError(t, err, "each report names the state the task ends in")
			}

			// A different state after the final one is refused and counts nothing.
			require.ErrorIs(t, svc.UpdateA2ATaskState(ctx, taskID, domain.A2ATaskStateWorking, "", ""), ErrA2ATaskStateFinal)

			var state string
			require.NoError(t, db.QueryRowContext(ctx, `SELECT state FROM a2a_tasks WHERE id = $1`, taskID).Scan(&state))
			assert.Equal(t, string(tc.final), state)

			var asClient, asRemote, completed, failed int
			require.NoError(t, db.QueryRowContext(ctx,
				`SELECT total_tasks_as_client, total_tasks_as_remote, tasks_completed, tasks_failed
				 FROM a2a_trust_scores WHERE agent_id = $1`, client).Scan(&asClient, &asRemote, &completed, &failed))
			assert.Equal(t, 1, asClient, "the task counts once for its client")
			assert.Equal(t, 0, asRemote)
			assert.Equal(t, tc.completed, completed)
			assert.Equal(t, tc.failed, failed)

			var initiated int
			require.NoError(t, db.QueryRowContext(ctx,
				`SELECT tasks_initiated FROM a2a_peer_trust WHERE agent_id = $1 AND peer_agent_id = $2`,
				client, remote).Scan(&initiated))
			assert.Equal(t, 1, initiated, "the client's peer row changes once")

			var remoteScoreRows, remotePeerRows int
			require.NoError(t, db.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM a2a_trust_scores WHERE agent_id = $1`, remote).Scan(&remoteScoreRows))
			require.NoError(t, db.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM a2a_peer_trust WHERE agent_id = $1`, remote).Scan(&remotePeerRows))
			assert.Zero(t, remoteScoreRows, "the client's reports make no a2a_trust_scores row for the remote agent")
			assert.Zero(t, remotePeerRows, "the client's reports make no a2a_peer_trust row for the remote agent")

			apart, apartCompleted, apartFailed := crossOrgTaskReports(t, db, remote)
			if tc.remoteOrg == clientOrg {
				assert.False(t, apart, "a report within one organization is not counted apart")
			} else {
				assert.True(t, apart)
				assert.Equal(t, tc.completed, apartCompleted, "the task counts once apart")
				assert.Equal(t, tc.failed, apartFailed)
			}
		})
	}
}

// crossOrgTaskReports reads the agent's a2a_cross_org_task_reports row.
func crossOrgTaskReports(t *testing.T, db *sql.DB, agent uuid.UUID) (ok bool, completed, failed int) {
	t.Helper()
	err := db.QueryRow(
		`SELECT tasks_completed, tasks_failed FROM a2a_cross_org_task_reports WHERE agent_id = $1`, agent).
		Scan(&completed, &failed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, 0
	}
	require.NoError(t, err)
	return true, completed, failed
}

// Against PostgreSQL: tasks of one pair of agents that end at the same moment
// are all counted, in both directions; the trust figures of an agent of
// another organization stay as they were; a count that fails takes the state
// back with it; and deleting the agent deletes its row.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestA2ATasksBetweenOrganizations ./internal/application/...
func TestA2ATasksBetweenOrganizations_Postgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping the cross-organization task test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	ctx := context.Background()

	svc := &A2AService{
		taskRepo:       repository.NewA2ATaskRepository(db),
		peerTrustRepo:  repository.NewA2APeerTrustRepository(db),
		trustScoreRepo: repository.NewA2ATrustScoreRepository(db),
	}
	agents := make([]uuid.UUID, 2)
	for i, suffix := range []string{"a2a-apart-one", "a2a-apart-two"} {
		org, user := seedOrgAndUser(t, db, ctx, suffix)
		agents[i] = uuid.New()
		_, err := db.ExecContext(ctx,
			`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, trust_score, created_by, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, 'ai_agent', 'verified', 0.5, $5, NOW(), NOW())`,
			agents[i], org, "a2a-apart-agent-"+agents[i].String()[:8], "A2A Apart Agent", user)
		require.NoError(t, err)
	}
	one, two := agents[0], agents[1]
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM a2a_tasks WHERE client_agent_id IN ($1, $2)`, one, two)
		_, _ = db.ExecContext(ctx, `DELETE FROM a2a_peer_trust WHERE agent_id IN ($1, $2)`, one, two)
		_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE id IN ($1, $2)`, one, two)
	})
	addTask := func(client, remote uuid.UUID) uuid.UUID {
		id := uuid.New()
		_, err := db.ExecContext(ctx,
			`INSERT INTO a2a_tasks (id, external_task_id, client_agent_id, remote_agent_id, state)
			 VALUES ($1, $2, $3, $4, 'SUBMITTED')`, id, "apart-"+id.String()[:8], client, remote)
		require.NoError(t, err)
		return id
	}

	const each = 10
	var wg sync.WaitGroup
	for i := 0; i < each; i++ {
		for _, id := range []uuid.UUID{addTask(one, two), addTask(two, one)} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				assert.NoError(t, svc.UpdateA2ATaskState(ctx, id, domain.A2ATaskStateCompleted, "", ""))
			}()
		}
	}
	wg.Wait()
	for _, pair := range [][2]uuid.UUID{{one, two}, {two, one}} {
		peer, err := svc.GetPeerTrustScore(ctx, pair[0], pair[1])
		require.NoError(t, err)
		assert.EqualValues(t, each, peer.TasksInitiated, "no count of the peer row is lost")
		_, completed, failed := crossOrgTaskReports(t, db, pair[1])
		assert.Equal(t, each, completed)
		assert.Zero(t, failed)
	}

	// One more report from agent one leaves the figures of agent two alone.
	before, err := svc.GetA2ATrustScore(ctx, two)
	require.NoError(t, err)
	require.NoError(t, svc.UpdateA2ATaskState(ctx, addTask(one, two), domain.A2ATaskStateFailed, "", ""))
	after, err := svc.GetA2ATrustScore(ctx, two)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	_, _, failed := crossOrgTaskReports(t, db, two)
	assert.Equal(t, 1, failed)

	// The last statement fails: the counter is at its largest value.
	_, err = db.ExecContext(ctx, `UPDATE a2a_cross_org_task_reports SET tasks_failed = 2147483647 WHERE agent_id = $1`, two)
	require.NoError(t, err)
	clientBefore, err := svc.GetA2ATrustScore(ctx, one)
	require.NoError(t, err)
	id := addTask(one, two)
	require.ErrorContains(t, svc.UpdateA2ATaskState(ctx, id, domain.A2ATaskStateFailed, "", ""), id.String())
	task, err := svc.GetA2ATask(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, domain.A2ATaskStateSubmitted, task.State, "the state is not stored without its counts")
	clientAfter, err := svc.GetA2ATrustScore(ctx, one)
	require.NoError(t, err)
	assert.Equal(t, clientBefore, clientAfter)

	// The peer rows go first: the trigger on a2a_peer_trust writes a trust
	// score row for the agent of a deleted peer row, which must still exist.
	_, err = db.ExecContext(ctx, `DELETE FROM a2a_peer_trust WHERE agent_id = $1 OR peer_agent_id = $1`, two)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, two)
	require.NoError(t, err)
	apart, _, _ := crossOrgTaskReports(t, db, two)
	assert.False(t, apart, "deleting the agent deletes its row")
}
