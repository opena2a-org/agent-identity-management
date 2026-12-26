package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// A change of state is recorded whatever the number did.

// An agent on record as unscored that now has verification events gets a row
// with its score, even when the score equals the number the unscored row
// holds, so the next read answers a number.
func TestTrustReevaluation_UnscoredAgentThatGainsEventsIsRecordedWithItsScore(t *testing.T) {
	f := newReevaluationFixture()
	id := f.agent(0.82, 0.82)
	f.latest[id].ExcludedFactors = unscoredRowFactors()
	f.latest[id].RestoreState()
	require.True(t, f.latest[id].IsUnscored())

	pass, err := f.job().run(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, pass.Changed, "the change of state is a change")
	require.Len(t, f.created, 1, "a row with the score is recorded")
	assert.Equal(t, id, f.created[0].AgentID)
	assert.Equal(t, domain.TrustScoreMeasured, f.created[0].ScoreStatus)
	require.NotNil(t, f.created[0].PublishedScore())
	assert.Equal(t, 0.82, *f.created[0].PublishedScore())
	assert.Empty(t, f.keptAgentScore)
	assert.Equal(t, 0.82, f.updated[id], "the agent row carries the score")
}

// An agent on record as measured whose calculation is now unscored gets an
// unscored row, even when the number did not move. That is every agent with no
// verification events on the first pass after the upgrade: its last row was
// written before the unscored state existed. The agent's trust_score, here one
// an administrator set by hand, is not written, and no trust_score.changed is
// sent.
func TestTrustReevaluation_MeasuredAgentThatBecomesUnscoredIsRecordedAndKeepsItsAgentScore(t *testing.T) {
	f := newReevaluationFixture()
	id := f.agent(0.82, 0.82)
	f.agents[id].TrustScore = 0.40 // set by hand
	f.unscored[id] = true

	pass, err := f.job().run(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, pass.Evaluated)
	assert.Equal(t, 1, pass.Changed, "the change of state is a change")
	require.Len(t, f.keptAgentScore, 1, "an unscored row is recorded")
	assert.Equal(t, id, f.keptAgentScore[0].AgentID)
	assert.True(t, f.keptAgentScore[0].IsUnscored())
	assert.Nil(t, f.keptAgentScore[0].PublishedScore())
	assert.Empty(t, f.created, "the unscored row is not recorded with the insert that sets the agent's trust_score")
	assert.NotContains(t, f.updated, id, "the agent's trust_score is not written")
	assert.Empty(t, f.notified, "no trust_score.changed for an agent whose trust_score did not change")
	assert.Equal(t, 0.40, f.agents[id].TrustScore)
}

// An agent that is unscored on record and unscored now is left alone, also
// when the number its rows hold moved: it is not a score.
func TestTrustReevaluation_UnscoredAgentThatStaysUnscoredRecordsNothing(t *testing.T) {
	f := newReevaluationFixture()
	id := f.agent(0.82, 0.60)
	f.latest[id].ExcludedFactors = unscoredRowFactors()
	f.latest[id].RestoreState()
	f.unscored[id] = true

	pass, err := f.job().run(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, pass.Evaluated)
	assert.Zero(t, pass.Changed)
	assert.Empty(t, f.created)
	assert.Empty(t, f.keptAgentScore)
	assert.NotContains(t, f.updated, id)
	assert.Empty(t, f.notified)
}

// An agent with no row at all whose calculation is unscored gets its first row
// the same way, without its trust_score being written.
func TestTrustReevaluation_FirstUnscoredRowKeepsTheAgentScore(t *testing.T) {
	f := newReevaluationFixture()
	id := f.agent(-1, 0.60)
	f.agents[id].TrustScore = 0.55
	f.unscored[id] = true

	pass, err := f.job().run(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, pass.Changed)
	require.Len(t, f.keptAgentScore, 1)
	assert.Empty(t, f.created)
	assert.NotContains(t, f.updated, id)
	assert.Empty(t, f.notified)
}
