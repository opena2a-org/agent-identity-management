package application

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Step 5 outcome is kept as one row of intent_check_results (migration
// 153) with the id of the decision row it was made for. These tests drive a
// whole Authorize over a mock database and hold the statements the engine
// sends; fga_engine_intent_check_results_integration_test.go runs the same
// requests against the migrated Postgres.

const intentResultInsert = "INSERT INTO intent_check_results"
const intentResultInsertFailed = "failed to record intent check result"

// attackClassDaemon answers every check with a classified attack class.
func attackClassDaemon(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"attackClass":"tool_misuse","confidence":0.99,"classification":"classified"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// unreachableDaemon is an address nothing listens on.
const unreachableDaemon = "http://127.0.0.1:1"

// intentResultEngine wires an engine over a mock database whose policy for
// the request carries riskLevel. The caller adds the expectations that follow
// the policy read.
func intentResultEngine(t *testing.T, daemonURL, riskLevel string) (*FGAEngine, *FGARequest, sqlmock.Sqlmock, *captureHandler) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	req := &FGARequest{
		AgentID:    uuid.New(),
		Capability: "files:delete",
		Resource:   "/home/ci/project/.cache/build/",
		Action:     "delete",
	}
	mock.ExpectQuery("FROM fga_policies").WillReturnRows(
		sqlmock.NewRows(aim08PolicyColumns).AddRow(
			uuid.New().String(), req.AgentID.String(), req.Capability,
			"{}", "{}", "{}", "{}",
			[]byte(`{}`), []byte(`{}`), []byte(`{}`), []byte(`{}`), riskLevel,
		),
	)
	capabilityRepo := &aim08CapabilityRepo{capability: req.Capability}
	agentSvc := &AgentService{
		capabilityRepo:   capabilityRepo,
		agentRepo:        &aim08AgentRepo{},
		verifyReadSource: verifiedAgentReads{capability: capabilityRepo},
	}
	logs := &captureHandler{}
	engine := NewFGAEngine(db, agentSvc, slog.New(logs))
	engine.SetDaemonURL(daemonURL)
	return engine, req, mock, logs
}

// authorizeAndDrain makes the decision and returns once the detached check,
// when there is one, has run.
func authorizeAndDrain(t *testing.T, engine *FGAEngine, req *FGARequest) *FGAResult {
	t.Helper()
	result, err := engine.Authorize(context.Background(), req)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, engine.Shutdown(ctx))
	return result
}

func expectAttestation(mock sqlmock.Sqlmock, id uuid.UUID) {
	mock.ExpectQuery("INSERT INTO access_attestations .* RETURNING id").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id.String()))
}

func TestIntentCheckResult_AttackClassIsKeptWithTheDecisionRow(t *testing.T) {
	engine, req, mock, logs := intentResultEngine(t, attackClassDaemon(t), "HIGH")
	attestationID := uuid.New()
	expectAttestation(mock, attestationID)
	mock.ExpectExec(intentResultInsert).
		WithArgs(attestationID.String(), req.AgentID.String(), "HIGH", "async",
			intentStatusClassified, "tool_misuse", 0.99, "disagree", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	result := authorizeAndDrain(t, engine, req)

	assert.True(t, result.Allowed, "the check blocks nothing")
	assert.Equal(t, "ALLOW", result.Outcome)
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Zero(t, logs.count(intentResultInsertFailed))
}

func TestIntentCheckResult_UnreachableDaemonIsKeptAsFailOpen(t *testing.T) {
	engine, req, mock, _ := intentResultEngine(t, unreachableDaemon, "HIGH")
	attestationID := uuid.New()
	expectAttestation(mock, attestationID)
	mock.ExpectExec(intentResultInsert).
		WithArgs(attestationID.String(), req.AgentID.String(), "HIGH", "async",
			intentStatusFailOpen, intentClassUnknown, 0.0, "none", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	result := authorizeAndDrain(t, engine, req)

	assert.True(t, result.Allowed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A LOW risk request skips Step 5, so no statement names the table. The mock
// refuses every statement it does not expect, and the engine logs a refused
// insert: no such log line means none was sent.
func TestIntentCheckResult_SkippedTierWritesNoRow(t *testing.T) {
	engine, req, mock, logs := intentResultEngine(t, attackClassDaemon(t), "LOW")
	expectAttestation(mock, uuid.New())

	result := authorizeAndDrain(t, engine, req)

	assert.True(t, result.Allowed)
	assert.NotContains(t, result.StepsTriggered, "intent_check_async")
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Zero(t, logs.count(intentResultInsertFailed))
}

// When the decision row could not be written the answer is still kept, with
// no attestation id.
func TestIntentCheckResult_NoDecisionRowLeavesTheAttestationIDNull(t *testing.T) {
	engine, req, mock, logs := intentResultEngine(t, attackClassDaemon(t), "MEDIUM")
	mock.ExpectQuery("INSERT INTO access_attestations").WillReturnError(errors.New("write refused"))
	mock.ExpectExec(intentResultInsert).
		WithArgs(nil, req.AgentID.String(), "MEDIUM", "async",
			intentStatusClassified, "tool_misuse", 0.99, "disagree", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	result := authorizeAndDrain(t, engine, req)

	assert.True(t, result.Allowed, "a decision row that is not written changes no decision")
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Equal(t, 1, logs.count("failed to record access attestation"))
}

// A refused insert is logged; the decision stands.
func TestIntentCheckResult_FailedInsertIsLoggedAndChangesNothing(t *testing.T) {
	engine, req, mock, logs := intentResultEngine(t, attackClassDaemon(t), "HIGH")
	expectAttestation(mock, uuid.New())
	mock.ExpectExec(intentResultInsert).WillReturnError(errors.New("write refused"))

	result := authorizeAndDrain(t, engine, req)

	assert.True(t, result.Allowed)
	assert.Equal(t, "ALLOW", result.Outcome)
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Equal(t, 1, logs.count(intentResultInsertFailed))
}

// The one read of the table names the organization in its WHERE clause and
// returns what the database answers for it.
func TestListIntentCheckResults_ReadsOneOrganization(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	engine := NewFGAEngine(db, nil, nil)
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	orgA, orgB := uuid.New(), uuid.New()
	rowID, attestationID, agentID := uuid.New(), uuid.New(), uuid.New()
	checkedAt := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	columns := []string{"id", "attestation_id", "agent_id", "organization_id", "risk_tier", "mode", "status",
		"intent_class", "confidence", "agreement", "latency_ms", "model_version", "checked_at"}
	const read = `FROM intent_check_results\s+WHERE organization_id = \$1`
	mock.ExpectQuery(read).WithArgs(orgA.String(), 10).WillReturnRows(
		sqlmock.NewRows(columns).AddRow(rowID.String(), attestationID.String(), agentID.String(), orgA.String(),
			"HIGH", "async", intentStatusClassified, "tool_misuse", 0.99, "disagree", int64(12), "", checkedAt))
	mock.ExpectQuery(read).WithArgs(orgB.String(), intentCheckResultsMaxPage).WillReturnRows(sqlmock.NewRows(columns))

	got, err := engine.ListIntentCheckResults(context.Background(), orgA, 10)
	require.NoError(t, err)
	assert.Equal(t, []IntentCheckRecord{{
		ID:             rowID,
		AttestationID:  uuid.NullUUID{UUID: attestationID, Valid: true},
		AgentID:        agentID,
		OrganizationID: orgA,
		RiskTier:       "HIGH",
		Mode:           "async",
		Status:         intentStatusClassified,
		IntentClass:    "tool_misuse",
		Confidence:     0.99,
		Agreement:      "disagree",
		LatencyMs:      12,
		CheckedAt:      checkedAt,
	}}, got)

	// No limit given: the page ceiling applies.
	got, err = engine.ListIntentCheckResults(context.Background(), orgB, 0)
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}
