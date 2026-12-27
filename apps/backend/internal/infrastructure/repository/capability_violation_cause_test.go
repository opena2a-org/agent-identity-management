package repository

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

var violationColumns = []string{
	"id", "agent_id", "agent_name", "attempted_capability", "registered_capabilities", "severity",
	"trust_score_impact", "is_blocked", "source_ip", "request_metadata", "created_at",
	"cause_kind", "cause_ref", "cause_standing", "applied_penalty",
}

// A violation is written with its cause in three columns and an applied
// penalty of zero: nothing has landed when the record is written.
func TestCapabilityRepository_CreateViolation_WritesTheCauseAndNoPenalty(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewCapabilityRepository(sqlx.NewDb(db, "postgres"))
	agentID := uuid.New()

	mock.ExpectExec(`INSERT INTO capability_violations`).
		WithArgs(sqlmock.AnyArg(), agentID, "db:write", sqlmock.AnyArg(), "high", -10, true, nil, sqlmock.AnyArg(), sqlmock.AnyArg(),
			"tool_result", "tool call 3", "unproven", 0.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	stated := &domain.CapabilityViolation{
		AgentID: agentID, AttemptedCapability: "db:write", Severity: "high", TrustScoreImpact: -10, IsBlocked: true,
		Cause: domain.ViolationCause{Kind: domain.ViolationCauseToolResult, Ref: "tool call 3", Standing: domain.ViolationCauseUnproven},
	}
	require.NoError(t, repo.CreateViolation(stated))
	require.NotNil(t, stated.AppliedPenalty)
	assert.Equal(t, 0.0, *stated.AppliedPenalty)

	// No cause stated: three NULLs.
	mock.ExpectExec(`INSERT INTO capability_violations`).
		WithArgs(sqlmock.AnyArg(), agentID, "db:write", sqlmock.AnyArg(), "medium", -2, false, nil, sqlmock.AnyArg(), sqlmock.AnyArg(),
			nil, nil, nil, 0.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.CreateViolation(&domain.CapabilityViolation{
		AgentID: agentID, AttemptedCapability: "db:write", Severity: "medium", TrustScoreImpact: -2,
	}))

	require.NoError(t, mock.ExpectationsWereMet())
}

// The applied penalty is written on the record by its id, and a record that
// does not exist is an error.
func TestCapabilityRepository_RecordViolationAppliedPenalty(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewCapabilityRepository(sqlx.NewDb(db, "postgres"))
	id := uuid.New()

	mock.ExpectExec(`UPDATE capability_violations SET applied_penalty = \$1 WHERE id = \$2`).
		WithArgs(-0.1, id).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.RecordViolationAppliedPenalty(id, -0.1))

	mock.ExpectExec(`UPDATE capability_violations SET applied_penalty = \$1 WHERE id = \$2`).
		WithArgs(-0.1, id).WillReturnResult(sqlmock.NewResult(0, 0))
	assert.Error(t, repo.RecordViolationAppliedPenalty(id, -0.1))

	require.NoError(t, mock.ExpectationsWereMet())
}

// The list of an agent's violations returns the cause and the applied
// penalty of each: a stated cause as stored, NULLs as not stated, and a NULL
// penalty as not recorded.
func TestCapabilityRepository_GetViolationsByAgentID_ReturnsTheCauseAndTheAppliedPenalty(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewCapabilityRepository(sqlx.NewDb(db, "postgres"))
	agentID := uuid.New()
	stated, monitored, old := uuid.New(), uuid.New(), uuid.New()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM capability_violations WHERE agent_id = \$1`).
		WithArgs(agentID).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectQuery(`cv.cause_kind, cv.cause_ref, cv.cause_standing, cv.applied_penalty\s+FROM capability_violations cv`).
		WithArgs(agentID, 10, 0).
		WillReturnRows(sqlmock.NewRows(violationColumns).
			AddRow(stated.String(), agentID.String(), "billing-agent", "db:write", []byte("{}"), "high",
				int64(-10), true, nil, []byte("{}"), at, "human_session", "user 7", "verified", "-0.1000").
			AddRow(monitored.String(), agentID.String(), "billing-agent", "db:write", []byte("{}"), "medium",
				int64(-2), false, nil, []byte("{}"), at, nil, nil, nil, "0.0000").
			AddRow(old.String(), agentID.String(), "billing-agent", "db:write", []byte("{}"), "high",
				int64(-10), true, nil, []byte("{}"), at, nil, nil, nil, nil))

	violations, total, err := repo.GetViolationsByAgentID(agentID, 10, 0)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, violations, 3)

	assert.Equal(t, stated, violations[0].ID)
	assert.Equal(t, domain.ViolationCause{Kind: "human_session", Ref: "user 7", Standing: "verified"}, violations[0].Cause)
	require.NotNil(t, violations[0].AppliedPenalty)
	assert.Equal(t, -0.1, *violations[0].AppliedPenalty)

	assert.Equal(t, monitored, violations[1].ID)
	assert.False(t, violations[1].Cause.Stated())
	require.NotNil(t, violations[1].AppliedPenalty)
	assert.Equal(t, 0.0, *violations[1].AppliedPenalty)
	assert.Equal(t, -2, violations[1].TrustScoreImpact)
	assert.Equal(t, 0, violations[1].AppliedPenaltyPoints(), "the named deduction did not land and is not shown")

	assert.Equal(t, old, violations[2].ID)
	assert.False(t, violations[2].Cause.Stated())
	assert.Nil(t, violations[2].AppliedPenalty)

	require.NoError(t, mock.ExpectationsWereMet())
}
