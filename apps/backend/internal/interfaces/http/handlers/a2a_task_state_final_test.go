package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/testutil/a2ataskstore"
)

// PUT /api/v1/a2a/tasks/:id/state through the handler and the real service,
// over a model of the task, trust score and peer trust tables: a task counts
// once, at its first final state and for its client agent only, and a final
// state is kept.

// taskStateFixture: the caller's organization owns clientAgent and
// siblingAgent; foreignAgent belongs to another organization.
type taskStateFixture struct {
	store        *a2ataskstore.Store
	handler      *A2AHandler
	callerOrg    uuid.UUID
	clientAgent  uuid.UUID
	siblingAgent uuid.UUID
	foreignAgent uuid.UUID
}

func newTaskStateFixture(t *testing.T) *taskStateFixture {
	t.Helper()
	f := &taskStateFixture{
		store:     a2ataskstore.New(),
		callerOrg: uuid.New(), clientAgent: uuid.New(), siblingAgent: uuid.New(), foreignAgent: uuid.New(),
	}
	db := f.store.DB()
	t.Cleanup(func() {
		_ = db.Close()
		assert.Empty(t, f.store.Refused(), "every statement of a state report is one the model knows")
	})
	svc := application.NewA2AService(
		nil, nil,
		repository.NewA2ATaskRepository(db),
		repository.NewA2APeerTrustRepository(db),
		nil,
		repository.NewA2ATrustScoreRepository(db),
		nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	otherOrg := uuid.New()
	f.store.SetOrganization(f.clientAgent, f.callerOrg)
	f.store.SetOrganization(f.siblingAgent, f.callerOrg)
	f.store.SetOrganization(f.foreignAgent, otherOrg)
	f.handler = &A2AHandler{
		a2aService: svc,
		a2aReader:  svc,
		a2aWriter:  svc,
		agentService: &MockAgentServiceImpl{
			GetAgentFunc: func(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
				org := otherOrg
				if id == f.clientAgent || id == f.siblingAgent {
					org = f.callerOrg
				}
				return &domain.Agent{ID: id, OrganizationID: org, Name: "agent"}, nil
			},
		},
	}
	return f
}

// report sends one state report as the task's client agent.
func (f *taskStateFixture) report(t *testing.T, task uuid.UUID, body string) (int, string) {
	t.Helper()
	asClient := func(c fiber.Ctx) {
		c.Locals("organization_id", f.callerOrg)
		c.Locals("agent_id", f.clientAgent)
		c.Locals("user_id", uuid.New())
		c.Locals("auth_method", "api_key")
	}
	return callA2A(t, f.handler.UpdateTaskState, asClient, "PUT", "/a2a/tasks/:id/state", "/a2a/tasks/"+task.String()+"/state", body)
}

const taskStateFinalBody = `{"error":"The task has already reached a final state (COMPLETED, FAILED or CANCELLED) and its state cannot be changed"}`

func TestUpdateTaskState_AFinalStateIsKeptAndAnswered409(t *testing.T) {
	for _, later := range []string{"FAILED", "WORKING", "CANCELLED", "SUBMITTED", "INPUT_NEEDED"} {
		t.Run("COMPLETED then "+later, func(t *testing.T) {
			f := newTaskStateFixture(t)
			task := f.store.AddTask(f.clientAgent, f.foreignAgent, domain.A2ATaskStateSubmitted)

			status, body := f.report(t, task, `{"state":"COMPLETED"}`)
			require.Equal(t, fiber.StatusOK, status, "body: %s", body)
			writes := f.store.Writes()

			status, body = f.report(t, task, `{"state":"`+later+`","errorCode":"LATE","errorMessage":"a later report"}`)
			assert.Equal(t, fiber.StatusConflict, status, "body: %s", body)
			assert.JSONEq(t, taskStateFinalBody, body)

			stored := f.store.Task(task)
			assert.Equal(t, domain.A2ATaskStateCompleted, stored.State, "the stored state stays COMPLETED")
			assert.Empty(t, stored.ErrorCode)
			assert.Equal(t, writes, f.store.Writes(), "a refused report writes nothing")
			score, _ := f.store.Score(f.clientAgent)
			assert.Equal(t, 1, score.TasksCompleted)
			assert.Equal(t, 0, score.TasksFailed)
			assert.Equal(t, 1, score.TotalTasksAsClient)
		})
	}
}

func TestUpdateTaskState_TheSameFinalStateAgainIsASuccessThatCountsNothing(t *testing.T) {
	for _, state := range []string{"COMPLETED", "FAILED", "CANCELLED"} {
		t.Run(state, func(t *testing.T) {
			f := newTaskStateFixture(t)
			task := f.store.AddTask(f.clientAgent, f.foreignAgent, domain.A2ATaskStateSubmitted)

			status, body := f.report(t, task, `{"state":"WORKING"}`)
			require.Equal(t, fiber.StatusOK, status, "body: %s", body)
			status, body = f.report(t, task, `{"state":"`+state+`"}`)
			require.Equal(t, fiber.StatusOK, status, "body: %s", body)
			writes := f.store.Writes()

			status, body = f.report(t, task, `{"state":"`+state+`"}`)
			assert.Equal(t, fiber.StatusOK, status, "body: %s", body)
			assert.JSONEq(t, `{"taskId":"`+task.String()+`","state":"`+state+`","message":"Task state updated"}`, body)
			assert.Equal(t, writes, f.store.Writes(), "the second report writes nothing")

			score, _ := f.store.Score(f.clientAgent)
			completed, failed := 0, 1
			if state == "COMPLETED" {
				completed, failed = 1, 0
			}
			assert.Equal(t, completed, score.TasksCompleted)
			assert.Equal(t, failed, score.TasksFailed)
			assert.Equal(t, 1, score.TotalTasksAsClient)
		})
	}
}

func TestUpdateTaskState_AReturnToSubmittedIsRefused409(t *testing.T) {
	for _, state := range []string{"WORKING", "INPUT_NEEDED"} {
		t.Run(state, func(t *testing.T) {
			f := newTaskStateFixture(t)
			task := f.store.AddTask(f.clientAgent, f.foreignAgent, domain.A2ATaskStateSubmitted)
			status, body := f.report(t, task, `{"state":"`+state+`"}`)
			require.Equal(t, fiber.StatusOK, status, "body: %s", body)
			writes := f.store.Writes()

			status, body = f.report(t, task, `{"state":"SUBMITTED"}`)
			assert.Equal(t, fiber.StatusConflict, status, "body: %s", body)
			assert.JSONEq(t, `{"error":"`+A2ATaskStateMoveNotAllowedMessage+`"}`, body)
			assert.EqualValues(t, state, f.store.Task(task).State)
			assert.Equal(t, writes, f.store.Writes(), "a refused report writes nothing")
		})
	}
}

func TestUpdateTaskState_AReportThatIsNotFinalCountsNothing(t *testing.T) {
	f := newTaskStateFixture(t)
	task := f.store.AddTask(f.clientAgent, f.foreignAgent, domain.A2ATaskStateSubmitted)

	for _, state := range []string{"SUBMITTED", "WORKING", "INPUT_NEEDED", "WORKING"} {
		status, body := f.report(t, task, `{"state":"`+state+`"}`)
		require.Equal(t, fiber.StatusOK, status, "body: %s", body)
		assert.EqualValues(t, state, f.store.Task(task).State)
	}
	assert.Zero(t, f.store.ScoreRows(), "no a2a_trust_scores row is written")
	assert.Zero(t, f.store.PeerRows(), "no a2a_peer_trust row is written")
}

// The remote agent may be any agent on the server. Whichever organization it
// is in, the client's reports write no row of it.
func TestUpdateTaskState_TheClientsReportsWriteNoRowOfTheRemoteAgent(t *testing.T) {
	remotes := map[string]func(*taskStateFixture) uuid.UUID{
		"remote agent of another organization":  func(f *taskStateFixture) uuid.UUID { return f.foreignAgent },
		"remote agent of the same organization": func(f *taskStateFixture) uuid.UUID { return f.siblingAgent },
	}
	for name, pick := range remotes {
		t.Run(name, func(t *testing.T) {
			f := newTaskStateFixture(t)
			remote := pick(f)
			for _, state := range []string{"COMPLETED", "FAILED", "CANCELLED"} {
				task := f.store.AddTask(f.clientAgent, remote, domain.A2ATaskStateSubmitted)
				for _, report := range []string{"WORKING", state, state} {
					status, body := f.report(t, task, `{"state":"`+report+`"}`)
					require.Equal(t, fiber.StatusOK, status, "body: %s", body)
				}
			}

			_, ok := f.store.Score(remote)
			assert.False(t, ok, "the remote agent has no a2a_trust_scores row")
			_, ok = f.store.Peer(remote, f.clientAgent)
			assert.False(t, ok, "the remote agent's peer row for the client is not written")

			score, ok := f.store.Score(f.clientAgent)
			require.True(t, ok)
			assert.Equal(t, 3, score.TotalTasksAsClient)
			assert.Equal(t, 1, score.TasksCompleted)
			assert.Equal(t, 2, score.TasksFailed)
			peer, ok := f.store.Peer(f.clientAgent, remote)
			require.True(t, ok)
			assert.EqualValues(t, 3, peer.TasksInitiated, "the client's peer row changes once per task")
			assert.EqualValues(t, 1, peer.TasksInitiatedCompleted)
			assert.EqualValues(t, 2, peer.TasksInitiatedFailed)

			// Only the reports from another organization are counted apart.
			counted, ok := f.store.Report(remote)
			if remote == f.foreignAgent {
				assert.Equal(t, a2ataskstore.Report{TasksCompleted: 1, TasksFailed: 2}, counted)
			} else {
				assert.False(t, ok)
			}
		})
	}
}

// A count that cannot be written is answered with the fixed 500 line: the
// cause goes to the server log and no part of it to the caller.
func TestUpdateTaskState_ACountThatCannotBeWrittenIsAnswered500(t *testing.T) {
	f := newTaskStateFixture(t)
	task := f.store.AddTask(f.clientAgent, f.foreignAgent, domain.A2ATaskStateSubmitted)
	f.store.Fail(a2ataskstore.CounterWrite, errors.New("pq: connection reset by peer"))

	status, body := f.report(t, task, `{"state":"COMPLETED"}`)
	assert.Equal(t, fiber.StatusInternalServerError, status, "body: %s", body)
	assert.JSONEq(t, `{"error":"`+ServerErrorMessage+`"}`, body)
	assert.NotContains(t, body, "connection reset")
	assert.Equal(t, domain.A2ATaskStateSubmitted, f.store.Task(task).State, "the state is not stored without its count")
}

func TestUpdateTaskState_AnUnknownStateIsStillRefused400(t *testing.T) {
	f := newTaskStateFixture(t)
	task := f.store.AddTask(f.clientAgent, f.foreignAgent, domain.A2ATaskStateSubmitted)

	for _, state := range []string{"done", "completed", ""} {
		status, body := f.report(t, task, `{"state":"`+state+`"}`)
		assert.Equal(t, fiber.StatusBadRequest, status, "body: %s", body)
		assert.JSONEq(t, `{"error":"Invalid task state"}`, body)
	}
	assert.Zero(t, f.store.Writes())
	assert.EqualValues(t, domain.A2ATaskStateSubmitted, f.store.Task(task).State)
}
