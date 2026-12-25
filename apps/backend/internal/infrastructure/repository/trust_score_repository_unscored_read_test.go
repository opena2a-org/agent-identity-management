package repository

import (
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

var trustScoreRowColumns = []string{
	"id", "agent_id", "score",
	"verification_status", "uptime", "success_rate", "security_alerts",
	"compliance", "age", "drift_detection", "user_feedback",
	"execution_isolation", "excluded_factors",
	"confidence", "last_calculated", "created_at",
}

func trustScoreRow(agentID uuid.UUID, score float64, excluded string) []driver.Value {
	now := time.Now()
	return []driver.Value{
		uuid.New().String(), agentID.String(), score,
		0.3, 0.75, 0.8, 1.0, 0.5, 0.3, 1.0, 0.5, 0.3, excluded,
		0.4, now, now,
	}
}

// trust_scores stores no version-2 field. A row whose excluded factors leave
// less than half of the weight is read back unscored, by GetLatest (which
// GetByAgent calls) and by GetHistory; a row at or above half keeps its number
// and gains no version.
func TestTrustScoreRepository_ReadsRestoreTheUnscoredState(t *testing.T) {
	const unscored = "{compliance,success_rate,uptime,user_feedback,verification}"
	const measured = "{compliance,user_feedback}"
	agentID := uuid.New()

	requireUnscored := func(t *testing.T, score *domain.TrustScore) {
		t.Helper()
		require.NotNil(t, score)
		require.Equal(t, domain.TrustAlgorithmVersion, score.AlgorithmVersion)
		require.Equal(t, domain.TrustScoreStatusUnscored, score.ScoreStatus)
		require.Equal(t, domain.TrustUnscoredReasonInsufficientData, score.UnscoredReason)
		require.Equal(t, 0.33, score.IncludedWeight)
		require.Nil(t, score.PublishedScore())
	}
	requireMeasured := func(t *testing.T, score *domain.TrustScore) {
		t.Helper()
		require.NotNil(t, score)
		require.Zero(t, score.AlgorithmVersion)
		require.Empty(t, score.ScoreStatus)
		require.NotNil(t, score.PublishedScore())
		require.Equal(t, 0.81, *score.PublishedScore())
	}

	for name, read := range map[string]func(*TrustScoreRepository) (*domain.TrustScore, error){
		"GetLatest":  func(r *TrustScoreRepository) (*domain.TrustScore, error) { return r.GetLatest(agentID) },
		"GetByAgent": func(r *TrustScoreRepository) (*domain.TrustScore, error) { return r.GetByAgent(agentID) },
	} {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			repo := NewTrustScoreRepository(db)

			mock.ExpectQuery("FROM trust_scores").WillReturnRows(
				sqlmock.NewRows(trustScoreRowColumns).AddRow(trustScoreRow(agentID, 0.5925, unscored)...))
			score, err := read(repo)
			require.NoError(t, err)
			requireUnscored(t, score)

			mock.ExpectQuery("FROM trust_scores").WillReturnRows(
				sqlmock.NewRows(trustScoreRowColumns).AddRow(trustScoreRow(agentID, 0.81, measured)...))
			score, err = read(repo)
			require.NoError(t, err)
			requireMeasured(t, score)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("GetHistory", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectQuery("FROM trust_scores").WillReturnRows(
			sqlmock.NewRows(trustScoreRowColumns).
				AddRow(trustScoreRow(agentID, 0.5925, unscored)...).
				AddRow(trustScoreRow(agentID, 0.81, measured)...))
		history, err := NewTrustScoreRepository(db).GetHistory(agentID, 10)
		require.NoError(t, err)
		require.Len(t, history, 2)
		requireUnscored(t, history[0])
		requireMeasured(t, history[1])
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
