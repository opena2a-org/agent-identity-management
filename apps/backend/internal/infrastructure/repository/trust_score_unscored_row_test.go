package repository

import (
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The insert trigger of migration 093 copies a new row's score onto
// agents.trust_score. An unscored row is recorded with the number the agent
// record holds, read under a row lock in the same transaction, so the trigger
// finds nothing to change: recording the state does not replace a trust_score
// an administrator set by hand.
func TestTrustScoreRepository_CreateKeepingAgentScore_WritesTheAgentsOwnNumber(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	agentID := uuid.New()
	score := &domain.TrustScore{
		AgentID:         agentID,
		Score:           0.82, // what the calculation holds; not what is written
		ExcludedFactors: []string{"success_rate", "uptime", "verification"},
	}
	score.RestoreState()
	require.True(t, score.IsUnscored())

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT trust_score FROM agents WHERE id = $1 FOR UPDATE`)).
		WithArgs(agentID).
		WillReturnRows(sqlmock.NewRows([]string{"trust_score"}).AddRow(0.40))
	mock.ExpectExec(`INSERT INTO trust_scores`).
		WithArgs(sqlmock.AnyArg(), agentID, 0.40,
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), pq.Array([]string{"success_rate", "uptime", "verification"}),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, NewTrustScoreRepository(db).CreateKeepingAgentScore(score))
	assert.Equal(t, 0.40, score.Score)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A row is read back in the state its excluded factors put it in. One that
// lists the three verification-event factors is unscored; one written before
// the unscored state existed lists none of them and reads as measured.
func TestTrustScoreRepository_GetLatest_RestoresTheStateFromTheExcludedFactors(t *testing.T) {
	columns := []string{
		"id", "agent_id", "score",
		"verification_status", "uptime", "success_rate", "security_alerts",
		"compliance", "age", "drift_detection", "user_feedback",
		"execution_isolation", "excluded_factors",
		"confidence", "last_calculated", "created_at",
	}
	for name, tc := range map[string]struct {
		excluded string
		status   string
		weight   float64
	}{
		"unscored row":   {"{compliance,success_rate,uptime,user_feedback,verification}", domain.TrustScoreUnscored, 0.33},
		"pre-change row": {"{compliance,user_feedback}", domain.TrustScoreMeasured, 0.88},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			agentID := uuid.New()
			now := time.Now()
			mock.ExpectQuery(`FROM trust_scores`).WithArgs(agentID).WillReturnRows(
				sqlmock.NewRows(columns).AddRow(uuid.New().String(), agentID.String(), 0.82,
					1.0, 0.98, 0.95, 1.0, 0.5, 0.3, 1.0, 0.5, 0.3, tc.excluded, 0.4, now, now))

			score, err := NewTrustScoreRepository(db).GetLatest(agentID)
			require.NoError(t, err)
			require.NotNil(t, score)
			assert.Equal(t, tc.status, score.ScoreStatus)
			assert.Equal(t, tc.weight, score.IncludedWeight)
			assert.Equal(t, 2, score.AlgorithmVersion)
			assert.Equal(t, tc.status == domain.TrustScoreUnscored, score.PublishedScore() == nil)
		})
	}
}
