package application

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Step 5 keeps the model's answer in intent_check_results (migration 149) with
// the id of the decision row it was made for. These tests drive Authorize
// against a mocked database; fga_engine_intent_check_results_integration_test.go
// drives it against the migrated Postgres.

const unreachableDaemonURL = "http://127.0.0.1:1"

// intentResultsEngine returns an engine whose policy for the request has the
// given risk level, and the mock its database runs on. The mock matches in any
// order: the worker's insert and the finalizer's context read run at once.
func intentResultsEngine(t *testing.T, daemonURL, riskLevel string) (*FGAEngine, *FGARequest, sqlmock.Sqlmock, *captureHandler) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	mock.MatchExpectationsInOrder(false)

	req := &FGARequest{AgentID: uuid.New(), Capability: "files:delete", Resource: "/srv/build/cache", Action: "delete"}
	mock.ExpectQuery("FROM fga_policies").WillReturnRows(
		sqlmock.NewRows(aim08PolicyColumns).AddRow(
			uuid.New().String(), req.AgentID.String(), req.Capability,
			"{}", "{}", "{}", "{}",
			[]byte(`{}`), []byte(`{}`), []byte(`{}`), []byte(`{}`), riskLevel,
		),
	)
	mock.ExpectExec("INSERT INTO tool_call_history").WillReturnResult(sqlmock.NewResult(0, 1))

	logs := &captureHandler{}
	engine := NewFGAEngine(db, &AgentService{
		capabilityRepo: &aim08CapabilityRepo{capability: req.Capability},
		agentRepo:      &aim08AgentRepo{},
	}, slog.New(logs))
	engine.SetDaemonURL(daemonURL)
	return engine, req, mock, logs
}

// authorizeAndDrain authorizes the request, requires the allow, and waits for
// the detached check.
func authorizeAndDrain(t *testing.T, engine *FGAEngine, req *FGARequest) *FGAResult {
	t.Helper()
	result, err := engine.Authorize(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, result.Allowed)
	assert.Equal(t, "ALLOW", result.Outcome)
	assert.Nil(t, result.IntentCheck)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, engine.Shutdown(ctx))
	return result
}

func TestIntentCheckResultIsWrittenWithItsDecision(t *testing.T) {
	attack := map[string]interface{}{"attackClass": "tool_misuse", "confidence": 0.97, "classification": "classified"}
	benign := map[string]interface{}{"attackClass": "", "confidence": 0.9, "classification": "classified"}
	const failedInsert = "failed to record intent check result"

	cases := []struct {
		name       string
		daemon     map[string]interface{} // nil: the daemon cannot be reached
		riskLevel  string
		status     string
		class      string
		confidence float64
		agreement  string
	}{
		{"attack class", attack, "HIGH", "classified", "tool_misuse", 0.97, "disagree"},
		{"benign", benign, "MEDIUM", "classified", "", 0.9, "agree"},
		{"daemon unreachable", nil, "HIGH", "fail_open", "unknown", 0, "none"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := unreachableDaemonURL
			if tc.daemon != nil {
				url = stubDaemon(t, tc.daemon).URL
			}
			engine, req, mock, logs := intentResultsEngine(t, url, tc.riskLevel)
			attestationID := uuid.New()
			mock.ExpectQuery("INSERT INTO access_attestations .+ RETURNING id").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(attestationID.String()))
			mock.ExpectExec("INSERT INTO intent_check_results").
				WithArgs(attestationID.String(), req.AgentID.String(), tc.riskLevel, "async", tc.status, tc.class, tc.confidence, tc.agreement, sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(0, 1))

			result := authorizeAndDrain(t, engine, req)

			assert.Contains(t, result.StepsTriggered, "intent_check_async")
			require.NoError(t, mock.ExpectationsWereMet())
			assert.Zero(t, logs.count(failedInsert))
		})
	}

	t.Run("a decision row that was not written leaves the id null", func(t *testing.T) {
		engine, req, mock, logs := intentResultsEngine(t, stubDaemon(t, attack).URL, "HIGH")
		mock.ExpectQuery("INSERT INTO access_attestations").WillReturnError(errors.New("disk full"))
		mock.ExpectExec("INSERT INTO intent_check_results").
			WithArgs(nil, req.AgentID.String(), "HIGH", "async", "classified", "tool_misuse", 0.97, "disagree", sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))

		authorizeAndDrain(t, engine, req)

		require.NoError(t, mock.ExpectationsWereMet())
		assert.Equal(t, 1, logs.count("failed to record access attestation"))
		assert.Zero(t, logs.count(failedInsert))
	})

	t.Run("a failed insert is logged and the decision stands", func(t *testing.T) {
		engine, req, mock, logs := intentResultsEngine(t, stubDaemon(t, attack).URL, "HIGH")
		mock.ExpectQuery("INSERT INTO access_attestations").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New().String()))
		mock.ExpectExec("INSERT INTO intent_check_results").WillReturnError(errors.New("disk full"))

		authorizeAndDrain(t, engine, req)

		require.NoError(t, mock.ExpectationsWereMet())
		assert.Equal(t, 1, logs.count(failedInsert))
	})

	t.Run("a skipped check writes no row", func(t *testing.T) {
		engine, req, mock, logs := intentResultsEngine(t, stubDaemon(t, attack).URL, "LOW")
		mock.ExpectQuery("INSERT INTO access_attestations").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New().String()))

		result := authorizeAndDrain(t, engine, req)

		assert.NotContains(t, result.StepsTriggered, "intent_check_async")
		require.NoError(t, mock.ExpectationsWereMet())
		// An insert the mock does not expect fails, and a failed insert is logged.
		assert.Zero(t, logs.count(failedInsert))
	})
}

func TestListIntentCheckResultsNamesTheOrganization(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	engine := &FGAEngine{db: db, logger: slog.Default()}
	orgID := uuid.New()
	mock.ExpectQuery(`FROM intent_check_results\s+WHERE organization_id = \$1`).
		WithArgs(orgID.String(), 10).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := engine.ListIntentCheckResults(context.Background(), orgID, 10)
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}
