package application

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Two refusals that both read the score before either wrote it each write the
// same value: the stored score falls once. The two records together show
// that one fall, not two.
func TestViolation_TwoRefusalsThatReadTheSameScore_ShowOnlyWhatLanded(t *testing.T) {
	store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)
	before := store.stored

	store.verify(t, context.Background(), domain.EnforcementModeStrict, "db:write")
	first := store.last(t)
	// The second request read the agent row before the first one wrote it.
	store.agent.TrustScore = 0.82
	store.verify(t, context.Background(), domain.EnforcementModeStrict, "db:write")
	second := store.last(t)

	require.NotSame(t, first, second)
	require.NotNil(t, first.AppliedPenalty)
	require.NotNil(t, second.AppliedPenalty)
	assert.InDelta(t, 0.72, store.stored, 1e-9, "both wrote 0.72, as before")
	assert.InDelta(t, -0.10, *first.AppliedPenalty, 1e-9, "the first write moved the stored score")
	assert.InDelta(t, 0.0, *second.AppliedPenalty, 1e-9, "the second write changed nothing")
	assert.InDelta(t, store.stored-before, *first.AppliedPenalty+*second.AppliedPenalty, 1e-9,
		"the records together show the change in the stored score")
	assert.Equal(t, 0, second.AppliedPenaltyPoints())
}

// The applied penalty is the change the write made to the score in the
// store, not the distance from the score the request read: a score another
// writer lowered in between is not counted again.
func TestViolation_AppliedPenaltyIsMeasuredAgainstTheStoredScore(t *testing.T) {
	for _, tc := range []struct {
		name   string
		read   float64 // the score the request read
		stored float64 // the score in the store when the request writes
		want   float64
	}{
		{"another writer already took the same deduction", 0.82, 0.72, 0},
		{"another writer took a smaller one", 0.82, 0.77, -0.05},
		{"another writer took more: the write raises the score, and the record shows no penalty it did not apply", 0.82, 0.60, 0.12},
		{"nobody wrote in between", 0.82, 0.82, -0.10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newViolationStore(t, domain.AgentStatusVerified, tc.read, []string{"db:read"}, false)
			store.stored = tc.stored

			store.verify(t, context.Background(), domain.EnforcementModeStrict, "db:write")

			violation := store.last(t)
			require.NotNil(t, violation.AppliedPenalty)
			assert.InDelta(t, 0.72, store.stored, 1e-9, "the value written is what it was before this change")
			assert.InDelta(t, store.stored-tc.stored, *violation.AppliedPenalty, 1e-9)
			assert.InDelta(t, tc.want, *violation.AppliedPenalty, 1e-9)
		})
	}
}

// A store that cannot say what its write changed leaves the record showing
// no penalty: the service does not work one out from the score it read.
func TestViolation_AStoreThatDoesNotReportTheChange_ShowsNoPenalty(t *testing.T) {
	store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)
	store.service.agentRepo = store.agents // the bare mock: UpdateTrustScore only

	store.verify(t, context.Background(), domain.EnforcementModeStrict, "db:write")

	violation := store.last(t)
	require.NotNil(t, violation.AppliedPenalty)
	assert.Equal(t, 0.0, *violation.AppliedPenalty)
	assert.InDelta(t, 0.72, store.stored, 1e-9, "the score moved as before")
	_, written := store.capRepo.appliedPenalties.stored(violation.ID)
	assert.False(t, written)
}
