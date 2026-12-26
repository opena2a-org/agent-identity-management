package application

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/testutil/a2ataskstore"
)

// A task counts toward the A2A trust figures once, at the report that takes it
// from a state that is not final to a final one, and for the client agent
// only. These tests run A2AService.UpdateA2ATaskState over the real task, trust
// score and peer trust repositories, on a model of their three tables.

type taskCountFixture struct {
	svc    *A2AService
	store  *a2ataskstore.Store
	client uuid.UUID
	remote uuid.UUID
}

func newTaskCountFixture(t *testing.T) *taskCountFixture {
	t.Helper()
	store := a2ataskstore.New()
	db := store.DB()
	t.Cleanup(func() {
		_ = db.Close()
		assert.Empty(t, store.Refused(), "every statement of a state report is one the model knows")
	})
	return &taskCountFixture{
		svc: &A2AService{
			taskRepo:       repository.NewA2ATaskRepository(db),
			peerTrustRepo:  repository.NewA2APeerTrustRepository(db),
			trustScoreRepo: repository.NewA2ATrustScoreRepository(db),
		},
		store:  store,
		client: uuid.New(),
		remote: uuid.New(),
	}
}

func (f *taskCountFixture) task() uuid.UUID {
	return f.store.AddTask(f.client, f.remote, domain.A2ATaskStateSubmitted)
}

func (f *taskCountFixture) report(id uuid.UUID, state domain.A2ATaskState) error {
	return f.svc.UpdateA2ATaskState(context.Background(), id, state, "", "")
}

// clientCounts is the client agent's completed and failed counts.
func (f *taskCountFixture) clientCounts() (completed, failed int) {
	score, _ := f.store.Score(f.client)
	return score.TasksCompleted, score.TasksFailed
}

func TestA2ATaskReportedCompletedTwiceCountsOnce(t *testing.T) {
	f := newTaskCountFixture(t)
	id := f.task()

	require.NoError(t, f.report(id, domain.A2ATaskStateCompleted))
	writes := f.store.Writes()
	firstCompletedAt := f.store.Task(id).CompletedAt

	require.NoError(t, f.report(id, domain.A2ATaskStateCompleted), "the stored final state again is a success")
	assert.Equal(t, writes, f.store.Writes(), "the second report writes nothing")
	assert.Equal(t, firstCompletedAt, f.store.Task(id).CompletedAt, "the completion time is the first report's")

	completed, failed := f.clientCounts()
	assert.Equal(t, 1, completed)
	assert.Equal(t, 0, failed)
	score, _ := f.store.Score(f.client)
	assert.Equal(t, 1, score.TotalTasksAsClient)
	assert.Equal(t, 1, score.DataPoints)
}

func TestA2ATaskWorkingThenCompletedCountsOneCompletedAndNoFailure(t *testing.T) {
	f := newTaskCountFixture(t)
	id := f.task()

	require.NoError(t, f.report(id, domain.A2ATaskStateWorking))
	require.NoError(t, f.report(id, domain.A2ATaskStateCompleted))

	completed, failed := f.clientCounts()
	assert.Equal(t, 1, completed)
	assert.Equal(t, 0, failed, "a progress report is not a failure")

	task := f.store.Task(id)
	assert.Equal(t, domain.A2ATaskStateCompleted, task.State)
	assert.NotNil(t, task.StartedAt, "WORKING set the start time and COMPLETED kept it")
	assert.NotNil(t, task.CompletedAt)
}

func TestA2ATaskReportThatIsNotFinalCountsNothing(t *testing.T) {
	for _, state := range []domain.A2ATaskState{
		domain.A2ATaskStateSubmitted, domain.A2ATaskStateWorking, domain.A2ATaskStateInputNeeded,
	} {
		t.Run(string(state), func(t *testing.T) {
			f := newTaskCountFixture(t)
			id := f.task()

			require.NoError(t, f.report(id, state))
			require.NoError(t, f.report(id, state), "the stored state again is a success")

			assert.Zero(t, f.store.ScoreRows(), "no a2a_trust_scores row is written")
			assert.Zero(t, f.store.PeerRows(), "no a2a_peer_trust row is written")

			task := f.store.Task(id)
			assert.Equal(t, state, task.State, "the task row holds the reported state")
			assert.Equal(t, state == domain.A2ATaskStateWorking, task.StartedAt != nil, "WORKING, and only it, sets the start time")
			assert.Nil(t, task.CompletedAt)
		})
	}
}

func TestA2ATaskFinalStateIsKept(t *testing.T) {
	finals := []domain.A2ATaskState{domain.A2ATaskStateCompleted, domain.A2ATaskStateFailed, domain.A2ATaskStateCancelled}
	all := append([]domain.A2ATaskState{
		domain.A2ATaskStateSubmitted, domain.A2ATaskStateWorking, domain.A2ATaskStateInputNeeded,
	}, finals...)
	for _, first := range finals {
		for _, second := range all {
			if second == first {
				continue
			}
			t.Run(string(first)+" then "+string(second), func(t *testing.T) {
				f := newTaskCountFixture(t)
				id := f.task()
				require.NoError(t, f.report(id, first))
				writes := f.store.Writes()
				completed, failed := f.clientCounts()
				stored := f.store.Task(id)

				err := f.svc.UpdateA2ATaskState(context.Background(), id, second, "LATE", "a later report")
				require.ErrorIs(t, err, ErrA2ATaskStateFinal)

				assert.Equal(t, writes, f.store.Writes(), "a refused report writes nothing")
				assert.Equal(t, stored, f.store.Task(id), "the task row is as the first final report left it")
				nowCompleted, nowFailed := f.clientCounts()
				assert.Equal(t, completed, nowCompleted)
				assert.Equal(t, failed, nowFailed)
				peer, _ := f.store.Peer(f.client, f.remote)
				assert.EqualValues(t, 1, peer.TasksInitiated)
			})
		}
	}
}

func TestA2ATaskFailedAndCancelledEachCountOneFailure(t *testing.T) {
	for _, state := range []domain.A2ATaskState{domain.A2ATaskStateFailed, domain.A2ATaskStateCancelled} {
		t.Run(string(state), func(t *testing.T) {
			f := newTaskCountFixture(t)
			id := f.task()

			require.NoError(t, f.report(id, domain.A2ATaskStateInputNeeded))
			require.NoError(t, f.report(id, state))
			require.NoError(t, f.report(id, state))

			completed, failed := f.clientCounts()
			assert.Equal(t, 0, completed)
			assert.Equal(t, 1, failed)
			peer, ok := f.store.Peer(f.client, f.remote)
			require.True(t, ok)
			assert.EqualValues(t, 1, peer.TasksInitiatedFailed)
			assert.EqualValues(t, 0, peer.TasksInitiatedCompleted)
		})
	}
}

// The client's report writes the client's side only. The model applies the
// database's trigger on a2a_peer_trust, so a peer row written for the remote
// agent would show here as a trust score row of the remote agent.
func TestA2ATaskReportWritesNoRowOfTheRemoteAgent(t *testing.T) {
	f := newTaskCountFixture(t)
	for _, state := range []domain.A2ATaskState{
		domain.A2ATaskStateCompleted, domain.A2ATaskStateFailed, domain.A2ATaskStateCancelled,
	} {
		id := f.task()
		require.NoError(t, f.report(id, domain.A2ATaskStateWorking))
		require.NoError(t, f.report(id, state))
		require.NoError(t, f.report(id, state))
	}

	_, ok := f.store.Score(f.remote)
	assert.False(t, ok, "the remote agent has no a2a_trust_scores row")
	_, ok = f.store.Peer(f.remote, f.client)
	assert.False(t, ok, "the remote agent's peer row for the client is not written")
	assert.Equal(t, 1, f.store.ScoreRows(), "the client's row is the only a2a_trust_scores row")
	assert.Equal(t, 1, f.store.PeerRows(), "the client's row for the remote agent is the only a2a_peer_trust row")

	score, _ := f.store.Score(f.client)
	assert.Equal(t, 3, score.TotalTasksAsClient)
	assert.Equal(t, 0, score.TotalTasksAsRemote)
	assert.Equal(t, 1, score.TasksCompleted)
	assert.Equal(t, 2, score.TasksFailed)
}

func TestA2ATaskPeerRowChangesOncePerTaskAtTheFinalState(t *testing.T) {
	f := newTaskCountFixture(t)

	first := f.task()
	require.NoError(t, f.report(first, domain.A2ATaskStateWorking))
	require.NoError(t, f.report(first, domain.A2ATaskStateInputNeeded))
	_, ok := f.store.Peer(f.client, f.remote)
	require.False(t, ok, "no peer row before the task is final")

	require.NoError(t, f.report(first, domain.A2ATaskStateCompleted))
	require.NoError(t, f.report(first, domain.A2ATaskStateCompleted))
	peer, ok := f.store.Peer(f.client, f.remote)
	require.True(t, ok)
	assert.EqualValues(t, 1, peer.TasksInitiated)
	assert.EqualValues(t, 1, peer.TasksInitiatedCompleted)
	assert.EqualValues(t, 0, peer.TasksInitiatedFailed)
	assert.EqualValues(t, 1, peer.TrustDataPoints)
	require.NotNil(t, peer.PeerTrustScore)
	assert.InDelta(t, 1.0, *peer.PeerTrustScore, 1e-9)

	second := f.task()
	require.NoError(t, f.report(second, domain.A2ATaskStateFailed))
	require.ErrorIs(t, f.report(second, domain.A2ATaskStateCompleted), ErrA2ATaskStateFinal)
	peer, _ = f.store.Peer(f.client, f.remote)
	assert.EqualValues(t, 2, peer.TasksInitiated)
	assert.EqualValues(t, 1, peer.TasksInitiatedCompleted)
	assert.EqualValues(t, 1, peer.TasksInitiatedFailed)
	assert.EqualValues(t, 2, peer.TrustDataPoints)
	require.NotNil(t, peer.PeerTrustScore)
	assert.InDelta(t, 0.5, *peer.PeerTrustScore, 1e-9)
	assert.Zero(t, peer.TasksReceived)
}

// The transition is one conditional statement. When another report makes the
// task final after this one read it, the statement changes no row and this
// report counts nothing.
func TestA2ATaskReportWhoseStatementChangesNoRowCountsNothing(t *testing.T) {
	cases := []struct {
		name     string
		other    domain.A2ATaskState // what the other report stored first
		reported domain.A2ATaskState
		refused  bool
	}{
		{"the same final state", domain.A2ATaskStateCompleted, domain.A2ATaskStateCompleted, false},
		{"another final state", domain.A2ATaskStateCompleted, domain.A2ATaskStateFailed, true},
		{"a state that is not final", domain.A2ATaskStateCancelled, domain.A2ATaskStateWorking, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTaskCountFixture(t)
			id := f.task()
			f.store.BeforeTaskWrite = func() { f.store.SetTaskState(id, tc.other) }

			err := f.report(id, tc.reported)
			if tc.refused {
				require.ErrorIs(t, err, ErrA2ATaskStateFinal)
			} else {
				require.NoError(t, err)
			}

			assert.Zero(t, f.store.Writes(), "the statement changed no row")
			assert.Equal(t, tc.other, f.store.Task(id).State, "the state the other report stored is kept")
			assert.Zero(t, f.store.ScoreRows(), "nothing is counted")
			assert.Zero(t, f.store.PeerRows(), "no peer row is written")
		})
	}
}

func TestA2ATaskReportsAtTheSameMomentCountOnce(t *testing.T) {
	f := newTaskCountFixture(t)
	id := f.task()

	const reports = 16
	var wg sync.WaitGroup
	errs := make([]error, reports)
	start := make(chan struct{})
	for i := 0; i < reports; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = f.report(id, domain.A2ATaskStateCompleted)
		}(i)
	}
	close(start)
	wg.Wait()

	for _, err := range errs {
		assert.NoError(t, err, "each report names the state the task ends in")
	}
	completed, failed := f.clientCounts()
	assert.Equal(t, 1, completed)
	assert.Equal(t, 0, failed)
	peer, _ := f.store.Peer(f.client, f.remote)
	assert.EqualValues(t, 1, peer.TasksInitiated)
}

// The state and the counts are stored together or not at all: when one of the
// statements fails the report fails with the task ID in the error, nothing of
// it is stored, and the same report sent again counts the task once.
func TestA2ATaskStateAndCountsAreStoredTogetherOrNotAtAll(t *testing.T) {
	injected := errors.New("connection reset by peer")
	for _, statement := range []string{
		a2ataskstore.TaskWrite, a2ataskstore.CounterWrite, a2ataskstore.PeerRead,
		a2ataskstore.PeerWrite, a2ataskstore.ReportWrite, a2ataskstore.Commit,
	} {
		t.Run(statement, func(t *testing.T) {
			f := newTaskCountFixture(t)
			f.store.SetOrganization(f.client, uuid.New())
			f.store.SetOrganization(f.remote, uuid.New())
			f.store.PutPeer(a2ataskstore.Peer{AgentID: f.client, PeerAgentID: f.remote, TasksInitiated: 5, TasksInitiatedCompleted: 5})
			id := f.task()
			before := f.store.Task(id)

			f.store.Fail(statement, injected)
			err := f.report(id, domain.A2ATaskStateCompleted)
			require.ErrorIs(t, err, injected)
			assert.Contains(t, err.Error(), id.String(), "the error names the task")

			assert.Equal(t, before, f.store.Task(id), "the task stays where it was")
			assert.Zero(t, f.store.Writes(), "no write is kept")
			assert.Zero(t, f.store.ScoreRows())
			peer, _ := f.store.Peer(f.client, f.remote)
			assert.EqualValues(t, 5, peer.TasksInitiated)
			_, ok := f.store.Report(f.remote)
			assert.False(t, ok)

			f.store.Fail(statement, nil)
			require.NoError(t, f.report(id, domain.A2ATaskStateCompleted))
			completed, failed := f.clientCounts()
			assert.Equal(t, 1, completed)
			assert.Equal(t, 0, failed)
			peer, _ = f.store.Peer(f.client, f.remote)
			assert.EqualValues(t, 6, peer.TasksInitiated)
			report, _ := f.store.Report(f.remote)
			assert.Equal(t, a2ataskstore.Report{TasksCompleted: 1}, report)
		})
	}
}

// A report of the stored state changes nothing, also when the state is not
// final: the start time and the error fields stay the first report's.
func TestA2ATaskReportOfTheStoredStateChangesNothing(t *testing.T) {
	for _, state := range []domain.A2ATaskState{
		domain.A2ATaskStateSubmitted, domain.A2ATaskStateWorking, domain.A2ATaskStateInputNeeded,
	} {
		t.Run(string(state), func(t *testing.T) {
			f := newTaskCountFixture(t)
			f.store.SetOrganization(f.client, uuid.New())
			f.store.SetOrganization(f.remote, uuid.New())
			f.store.PutScore(f.remote, a2ataskstore.Score{TotalTasksAsRemote: 4, TasksCompleted: 3, TasksFailed: 1})
			id := f.task()
			require.NoError(t, f.report(id, state))
			stored, writes := f.store.Task(id), f.store.Writes()

			require.NoError(t, f.svc.UpdateA2ATaskState(context.Background(), id, state, "AGAIN", "the same state"))
			assert.Equal(t, stored, f.store.Task(id))
			assert.Equal(t, writes, f.store.Writes())

			remote, _ := f.store.Score(f.remote)
			assert.Equal(t, a2ataskstore.Score{TotalTasksAsRemote: 4, TasksCompleted: 3, TasksFailed: 1}, remote)
			_, ok := f.store.Report(f.remote)
			assert.False(t, ok, "a state that is not final is not counted apart either")
		})
	}
}

func TestA2ATaskDoesNotReturnToSubmitted(t *testing.T) {
	for _, state := range []domain.A2ATaskState{domain.A2ATaskStateWorking, domain.A2ATaskStateInputNeeded} {
		t.Run(string(state), func(t *testing.T) {
			f := newTaskCountFixture(t)
			id := f.task()
			require.NoError(t, f.report(id, state))
			stored, writes := f.store.Task(id), f.store.Writes()

			require.ErrorIs(t, f.report(id, domain.A2ATaskStateSubmitted), ErrA2ATaskStateMoveNotAllowed)
			assert.Equal(t, stored, f.store.Task(id))
			assert.Equal(t, writes, f.store.Writes())
		})
	}
}

// Another report moved the task to a state that is not final after this one
// read it. This one is judged again from the stored state and still counts.
func TestA2ATaskReportIsJudgedAgainWhenTheTaskMoved(t *testing.T) {
	f := newTaskCountFixture(t)
	id := f.task()
	once := false
	f.store.BeforeTaskWrite = func() {
		if !once {
			once = true
			f.store.SetTaskState(id, domain.A2ATaskStateWorking)
		}
	}
	require.NoError(t, f.report(id, domain.A2ATaskStateCompleted))
	assert.Equal(t, domain.A2ATaskStateCompleted, f.store.Task(id).State)
	completed, _ := f.clientCounts()
	assert.Equal(t, 1, completed)
}

func TestA2ATaskReportGivesUpWhenTheTaskKeepsMoving(t *testing.T) {
	f := newTaskCountFixture(t)
	id := f.task()
	f.store.BeforeTaskWrite = func() {
		next := domain.A2ATaskStateWorking
		if f.store.Task(id).State == next {
			next = domain.A2ATaskStateInputNeeded
		}
		f.store.SetTaskState(id, next)
	}
	require.ErrorContains(t, f.report(id, domain.A2ATaskStateCompleted), id.String())
	assert.Zero(t, f.store.Writes())
}

// Two tasks of one pair of agents that end at the same moment both count on
// the peer row.
func TestA2ATasksOfOnePairThatEndTogetherAreBothCounted(t *testing.T) {
	f := newTaskCountFixture(t)
	const tasks = 16
	var wg sync.WaitGroup
	for i := 0; i < tasks; i++ {
		id := f.task()
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, f.report(id, domain.A2ATaskStateCompleted))
		}()
	}
	wg.Wait()
	peer, _ := f.store.Peer(f.client, f.remote)
	assert.EqualValues(t, tasks, peer.TasksInitiated)
	completed, _ := f.clientCounts()
	assert.Equal(t, tasks, completed)
}

// A task against an agent of another organization counts once on the remote
// agent's row kept apart. Within one organization there is no such row.
func TestA2ATaskReportedFromAnotherOrganizationIsCountedApart(t *testing.T) {
	report := func(f *taskCountFixture) {
		for _, state := range []domain.A2ATaskState{
			domain.A2ATaskStateCompleted, domain.A2ATaskStateFailed, domain.A2ATaskStateCancelled,
		} {
			id := f.task()
			require.NoError(t, f.report(id, domain.A2ATaskStateWorking))
			require.NoError(t, f.report(id, state))
			require.NoError(t, f.report(id, state))
			require.ErrorIs(t, f.report(id, domain.A2ATaskStateWorking), ErrA2ATaskStateFinal)
		}
	}

	t.Run("another organization", func(t *testing.T) {
		f := newTaskCountFixture(t)
		f.store.SetOrganization(f.client, uuid.New())
		f.store.SetOrganization(f.remote, uuid.New())
		report(f)
		counted, ok := f.store.Report(f.remote)
		require.True(t, ok)
		assert.Equal(t, a2ataskstore.Report{TasksCompleted: 1, TasksFailed: 2}, counted)
		_, ok = f.store.Report(f.client)
		assert.False(t, ok, "the client has no row of its own report")
		_, ok = f.store.Score(f.remote)
		assert.False(t, ok, "the remote agent's own counters are not written")
	})

	t.Run("the same organization", func(t *testing.T) {
		f := newTaskCountFixture(t)
		org := uuid.New()
		f.store.SetOrganization(f.client, org)
		f.store.SetOrganization(f.remote, org)
		report(f)
		_, ok := f.store.Report(f.remote)
		assert.False(t, ok)
	})
}

// The remote agent's served card keeps its success rate and its completed
// count when a client of another organization reports tasks against it.
func TestA2ACardOfTheRemoteAgentDoesNotMoveOnAReportFromAnotherOrganization(t *testing.T) {
	f := newTaskCountFixture(t)
	remoteOrg := uuid.New()
	f.store.SetOrganization(f.client, uuid.New())
	f.store.SetOrganization(f.remote, remoteOrg)
	f.store.PutScore(f.remote, a2ataskstore.Score{TotalTasksAsRemote: 4, TasksCompleted: 3, TasksFailed: 1, DataPoints: 4})

	agentDB, agentMock := newSQLMock(t)
	nonceDB, _ := newSQLMock(t)
	cards := a2aServiceForGrants(t, agentDB, nonceDB, &fakeCapabilityReader{})
	cards.trustScoreRepo = f.svc.trustScoreRepo
	behavior := func() domain.A2ABehavior {
		expectAgentRow(agentMock, f.remote, remoteOrg, "")
		card, err := cards.GetEnhancedAgentCard(context.Background(), f.remote)
		require.NoError(t, err)
		require.NotNil(t, card.AIM)
		require.NotNil(t, card.AIM.Behavior)
		return *card.AIM.Behavior
	}

	before := behavior()
	require.InDelta(t, 0.75, before.SuccessRate, 1e-9)
	require.EqualValues(t, 3, before.TotalTasksCompleted)

	for _, state := range []domain.A2ATaskState{domain.A2ATaskStateFailed, domain.A2ATaskStateCompleted} {
		require.NoError(t, f.report(f.task(), state))
	}
	assert.Equal(t, before, behavior())
	counted, _ := f.store.Report(f.remote)
	assert.Equal(t, a2ataskstore.Report{TasksCompleted: 1, TasksFailed: 1}, counted)
}

func TestA2ATaskStateReportEdgesAreAsBefore(t *testing.T) {
	t.Run("an unknown task", func(t *testing.T) {
		f := newTaskCountFixture(t)
		err := f.report(uuid.New(), domain.A2ATaskStateCompleted)
		require.EqualError(t, err, "task not found")
		assert.Zero(t, f.store.Writes())
	})

	t.Run("the error code and message are stored", func(t *testing.T) {
		f := newTaskCountFixture(t)
		id := f.task()
		require.NoError(t, f.svc.UpdateA2ATaskState(context.Background(), id, domain.A2ATaskStateFailed, "TIMEOUT", "no answer in time"))
		task := f.store.Task(id)
		assert.Equal(t, "TIMEOUT", task.ErrorCode)
		assert.Equal(t, "no answer in time", task.ErrorMessage)
	})

	t.Run("an empty error code and message are stored empty", func(t *testing.T) {
		f := newTaskCountFixture(t)
		id := f.task()
		require.NoError(t, f.svc.UpdateA2ATaskState(context.Background(), id, domain.A2ATaskStateWorking, "RETRY", "trying again"))
		require.NoError(t, f.report(id, domain.A2ATaskStateCompleted))
		task := f.store.Task(id)
		assert.Empty(t, task.ErrorCode)
		assert.Empty(t, task.ErrorMessage)
	})
}

func TestA2ATaskStateIsFinal(t *testing.T) {
	for state, final := range map[domain.A2ATaskState]bool{
		domain.A2ATaskStateSubmitted:   false,
		domain.A2ATaskStateWorking:     false,
		domain.A2ATaskStateInputNeeded: false,
		domain.A2ATaskStateCompleted:   true,
		domain.A2ATaskStateFailed:      true,
		domain.A2ATaskStateCancelled:   true,
		"":                             false,
		"done":                         false,
	} {
		assert.Equalf(t, final, state.IsFinal(), "state %q", state)
	}
}
