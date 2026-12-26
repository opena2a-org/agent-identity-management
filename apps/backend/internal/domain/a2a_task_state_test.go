package domain

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every pair of the six states, and what the state machine says of it.
func TestA2ATaskStateMoves(t *testing.T) {
	states := []A2ATaskState{
		A2ATaskStateSubmitted, A2ATaskStateWorking, A2ATaskStateInputNeeded,
		A2ATaskStateCompleted, A2ATaskStateFailed, A2ATaskStateCancelled,
	}
	allowed := map[A2ATaskState][]A2ATaskState{
		A2ATaskStateSubmitted:   {A2ATaskStateWorking, A2ATaskStateInputNeeded, A2ATaskStateCompleted, A2ATaskStateFailed, A2ATaskStateCancelled},
		A2ATaskStateWorking:     {A2ATaskStateInputNeeded, A2ATaskStateCompleted, A2ATaskStateFailed, A2ATaskStateCancelled},
		A2ATaskStateInputNeeded: {A2ATaskStateWorking, A2ATaskStateCompleted, A2ATaskStateFailed, A2ATaskStateCancelled},
	}
	for _, from := range states {
		for _, to := range states {
			assert.Equalf(t, slices.Contains(allowed[from], to), from.CanMoveTo(to), "%s to %s", from, to)
		}
		assert.Truef(t, from.IsKnown(), "%s", from)
	}

	for _, unknown := range []A2ATaskState{"", "done", "completed"} {
		assert.Falsef(t, unknown.IsKnown(), "%q", unknown)
		assert.Falsef(t, unknown.IsFinal(), "%q", unknown)
		for _, state := range states {
			assert.Falsef(t, unknown.CanMoveTo(state), "%q to %s", unknown, state)
			assert.Falsef(t, state.CanMoveTo(unknown), "%s to %q", state, unknown)
		}
	}
}
