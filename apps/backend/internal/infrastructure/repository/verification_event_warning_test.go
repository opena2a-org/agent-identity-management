package repository

import (
	"database/sql/driver"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A verification event carries a warning flag and the enforcement mode. The
// insert sends both and hands back what the database stored; every read of an
// event returns both. The database decides what the flag is stored as
// (migration 157); the tests against a real database are in
// verification_event_warning_integration_test.go.

var verificationEventReadColumns = []string{
	"id", "organization_id", "agent_id", "agent_name", "protocol", "verification_type",
	"status", "result", "signature", "message_hash", "nonce", "public_key",
	"confidence", "trust_score", "duration_ms", "error_code", "error_reason",
	"initiator_type", "initiator_id", "initiator_name", "initiator_ip",
	"action", "resource_type", "resource_id", "location",
	"started_at", "completed_at", "created_at", "details", "metadata",
	"allowed_with_warning", "enforcement_mode",
}

// verificationEventReadSelect is the column list every read of an event asks for.
const verificationEventReadSelect = `SELECT id, organization_id, agent_id, agent_name, protocol, verification_type,\s+status, result, signature, message_hash, nonce, public_key,\s+confidence, trust_score, duration_ms, error_code, error_reason,\s+initiator_type, initiator_id, initiator_name, initiator_ip,\s+action, resource_type, resource_id, location,\s+started_at, completed_at, created_at, details, metadata,\s+allowed_with_warning, enforcement_mode\s+FROM verification_events`

// storedEventRows is two rows of verification_events: one allowed with a
// warning in monitoring mode, and one recorded before the columns existed.
func storedEventRows(orgID, warnedID, oldID uuid.UUID) *sqlmock.Rows {
	now := time.Now()
	row := func(id uuid.UUID, warned bool, mode interface{}) []driver.Value {
		values := []driver.Value{
			id.String(), orgID.String(), uuid.New().String(), "agent", "A2A", "capability",
			"success", "verified", nil, nil, nil, nil,
			0.5, 0.5, 10, nil, nil,
			"agent", nil, nil, nil,
			"flights:book", nil, nil, nil,
			now, now, now, nil, []byte(`{}`),
			warned, mode,
		}
		return values
	}
	return sqlmock.NewRows(verificationEventReadColumns).
		AddRow(row(warnedID, true, "monitoring")...).
		AddRow(row(oldID, false, nil)...)
}

func assertWarningAndMode(t *testing.T, events []*domain.VerificationEvent) {
	t.Helper()
	require.Len(t, events, 2)
	assert.True(t, events[0].AllowedWithWarning)
	require.NotNil(t, events[0].EnforcementMode)
	assert.Equal(t, domain.EnforcementModeMonitoring, *events[0].EnforcementMode)
	assert.False(t, events[1].AllowedWithWarning)
	assert.Nil(t, events[1].EnforcementMode, "an event recorded before the column existed has no mode")
}

func TestVerificationEventReads_ReturnTheWarningFlagAndTheMode(t *testing.T) {
	orgID, warnedID, oldID := uuid.New(), uuid.New(), uuid.New()
	count := func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM verification_events`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	}

	t.Run("GetByID", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		mock.ExpectQuery(verificationEventReadSelect).WillReturnRows(storedEventRows(orgID, warnedID, oldID))
		event, err := repo.GetByID(warnedID)
		require.NoError(t, err)
		assert.True(t, event.AllowedWithWarning)
		require.NotNil(t, event.EnforcementMode)
		assert.Equal(t, domain.EnforcementModeMonitoring, *event.EnforcementMode)
		require.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("GetByOrganization", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		count(mock)
		mock.ExpectQuery(verificationEventReadSelect).WillReturnRows(storedEventRows(orgID, warnedID, oldID))
		events, _, err := repo.GetByOrganization(orgID, 10, 0)
		require.NoError(t, err)
		assertWarningAndMode(t, events)
	})
	t.Run("GetByAgent", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		count(mock)
		mock.ExpectQuery(verificationEventReadSelect).WillReturnRows(storedEventRows(orgID, warnedID, oldID))
		events, _, err := repo.GetByAgent(uuid.New(), 10, 0)
		require.NoError(t, err)
		assertWarningAndMode(t, events)
	})
	t.Run("GetByMCPServer", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		count(mock)
		// This read also selects mcp_server_id, after agent_name.
		now := time.Now()
		columns := append(append([]string{}, verificationEventReadColumns[:4]...), "mcp_server_id")
		columns = append(columns, verificationEventReadColumns[4:]...)
		row := func(id uuid.UUID, warned bool, mode interface{}) []driver.Value {
			return []driver.Value{
				id.String(), orgID.String(), nil, nil, uuid.New().String(), "MCP", "capability",
				"success", "verified", nil, nil, nil, nil, 0.5, 0.5, 10, nil, nil,
				"agent", nil, nil, nil, nil, nil, nil, nil, now, now, now, nil, []byte(`{}`),
				warned, mode,
			}
		}
		mock.ExpectQuery(`SELECT id, organization_id, agent_id, agent_name, mcp_server_id, .*metadata,\s+allowed_with_warning, enforcement_mode\s+FROM verification_events`).
			WillReturnRows(sqlmock.NewRows(columns).AddRow(row(warnedID, true, "monitoring")...).AddRow(row(oldID, false, nil)...))
		events, _, err := repo.GetByMCPServer(uuid.New(), 10, 0)
		require.NoError(t, err)
		assertWarningAndMode(t, events)
	})
	t.Run("GetRecentEvents", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		mock.ExpectQuery(verificationEventReadSelect).WillReturnRows(storedEventRows(orgID, warnedID, oldID))
		events, err := repo.GetRecentEvents(orgID, 15)
		require.NoError(t, err)
		assertWarningAndMode(t, events)
	})
	t.Run("GetPendingVerifications", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		mock.ExpectQuery(verificationEventReadSelect).WillReturnRows(storedEventRows(orgID, warnedID, oldID))
		events, err := repo.GetPendingVerifications(orgID)
		require.NoError(t, err)
		assertWarningAndMode(t, events)
	})
	t.Run("SearchAdminVerifications", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		count(mock)
		mock.ExpectQuery(`COUNT\(\*\) FILTER`).
			WillReturnRows(sqlmock.NewRows([]string{"pending", "approved", "denied", "expired"}).AddRow(0, 2, 0, 0))
		mock.ExpectQuery(verificationEventReadSelect).WillReturnRows(storedEventRows(orgID, warnedID, oldID))
		events, _, _, err := repo.SearchAdminVerifications(orgID, domain.VerificationQueryParams{})
		require.NoError(t, err)
		assertWarningAndMode(t, events)
	})
}

// verificationEventInsert is the statement of Create: it sends the flag and the
// mode, takes the organization's mode when the event names none, and returns
// both as stored.
const verificationEventInsert = `INSERT INTO verification_events \([^)]*source,\s+allowed_with_warning, enforcement_mode\s+\) VALUES \([^)]*\$29,\s+\$30, COALESCE\(\$31::varchar, \(SELECT enforcement_mode FROM organizations WHERE id = \$1\)\)\s+\) RETURNING id, created_at, allowed_with_warning, enforcement_mode$`

func TestVerificationEventCreate_SendsTheFlagAndTheModeAndHoldsWhatWasStored(t *testing.T) {
	orgID, agentID := uuid.New(), uuid.New()
	monitoring := domain.EnforcementModeMonitoring
	denied := domain.VerificationResultDenied
	verified := domain.VerificationResultVerified
	anyArgs := func(flag, mode interface{}) []driver.Value {
		args := make([]driver.Value, 31)
		for i := range args {
			args[i] = sqlmock.AnyArg()
		}
		args[0], args[29], args[30] = orgID, flag, mode
		return args
	}
	returned := func(flag bool, mode interface{}) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "created_at", "allowed_with_warning", "enforcement_mode"}).
			AddRow(uuid.New().String(), time.Now(), flag, mode)
	}
	newEvent := func(status domain.VerificationEventStatus, result *domain.VerificationResult) *domain.VerificationEvent {
		return &domain.VerificationEvent{
			OrganizationID: orgID, AgentID: &agentID, Protocol: domain.VerificationProtocolA2A,
			VerificationType: domain.VerificationTypeCapability, Status: status, Result: result,
			InitiatorType: domain.InitiatorTypeAgent, StartedAt: time.Now(),
			Source: domain.VerificationEventSourceService,
		}
	}

	t.Run("an allowed event with a warning and the mode its writer applied", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		event := newEvent(domain.VerificationEventStatusSuccess, &verified)
		event.AllowedWithWarning, event.EnforcementMode = true, &monitoring
		mock.ExpectQuery(verificationEventInsert).WithArgs(anyArgs(true, "monitoring")...).WillReturnRows(returned(true, "monitoring"))
		require.NoError(t, repo.Create(event))
		assert.True(t, event.AllowedWithWarning)
		assert.Equal(t, domain.EnforcementModeMonitoring, *event.EnforcementMode)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an event that names no mode takes the organization's", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		event := newEvent(domain.VerificationEventStatusSuccess, nil)
		mock.ExpectQuery(verificationEventInsert).WithArgs(anyArgs(false, nil)...).WillReturnRows(returned(false, "strict"))
		require.NoError(t, repo.Create(event))
		require.NotNil(t, event.EnforcementMode)
		assert.Equal(t, domain.EnforcementModeStrict, *event.EnforcementMode)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a denial asked with the flag holds what the database stored", func(t *testing.T) {
		repo, mock := newVerificationEventRepoMock(t)
		event := newEvent(domain.VerificationEventStatusFailed, &denied)
		event.AllowedWithWarning = true
		mock.ExpectQuery(verificationEventInsert).WithArgs(anyArgs(true, nil)...).WillReturnRows(returned(false, "strict"))
		require.NoError(t, repo.Create(event))
		assert.False(t, event.AllowedWithWarning, "the event holds the flag as stored, not as asked")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// The stored flag is decided by one trigger function that runs on every insert
// of a row and on every update that names the status, the result or the flag,
// so no statement can leave it on a row that is not allowed.
func TestMigration157_OneFunctionDecidesTheStoredFlagOnEveryWrite(t *testing.T) {
	raw, err := os.ReadFile("../../../migrations/157_verification_event_warning_and_mode.sql")
	require.NoError(t, err)
	sql := string(raw)

	assert.Regexp(t, regexp.MustCompile(`(?s)CREATE OR REPLACE FUNCTION verification_event_warning_follows_outcome\(\)\s+RETURNS TRIGGER AS \$\$\s+BEGIN\s+NEW\.allowed_with_warning := COALESCE\(NEW\.allowed_with_warning, FALSE\)\s+AND NEW\.status = 'success'\s+AND \(NEW\.result IS NULL OR NEW\.result = 'verified'\);\s+RETURN NEW;\s+END;`), sql)
	assert.Regexp(t, regexp.MustCompile(`CREATE TRIGGER trg_verification_event_warning_follows_outcome\s+BEFORE INSERT OR UPDATE OF status, result, allowed_with_warning ON verification_events\s+FOR EACH ROW\s+EXECUTE FUNCTION verification_event_warning_follows_outcome\(\);`), sql)
	assert.Contains(t, sql, "ADD COLUMN IF NOT EXISTS allowed_with_warning BOOLEAN NOT NULL DEFAULT FALSE")
	assert.Contains(t, sql, "CHECK (enforcement_mode IS NULL OR enforcement_mode IN ('strict', 'monitoring'))")
}
