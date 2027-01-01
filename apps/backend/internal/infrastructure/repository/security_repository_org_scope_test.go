package repository

import (
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every figure the security repository returns for an organization is read
// from that organization's rows. These tests hold the text of the queries and
// the parameter they are given, so they run with no database; the same rules
// are held against a real database, with two organizations side by side, in
// security_repository_org_scope_integration_test.go.

// orgViolationsWithLastBlocked is the first query of GetSecurityMetrics from
// its inner SELECT to its end: the inner SELECT gives the time of the last
// blocked action, and it reads the violations of the organization's agents
// only, as the outer query does.
var orgViolationsWithLastBlocked = regexp.QuoteMeta(`(SELECT TO_CHAR(created_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
			 FROM capability_violations
			 WHERE is_blocked = true
				AND agent_id IN (SELECT id FROM agents WHERE organization_id = $1)
			 ORDER BY created_at DESC
			 LIMIT 1)
		FROM capability_violations
		WHERE agent_id IN (SELECT id FROM agents WHERE organization_id = $1)`) + `\s*$`

var orgViolationsColumns = []string{"total", "blocked", "blocked_today", "last_blocked_at"}

// newSecurityScopeRepo gives a repository on a mock that answers only the
// queries a test expects. GetSecurityMetrics passes over a query that fails,
// so a test names the one query it holds and leaves the others unanswered.
func newSecurityScopeRepo(t *testing.T) (*SecurityRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return NewSecurityRepository(db), mock
}

func TestSecurityMetrics_LastIncidentIsTheOrganizationsOwn(t *testing.T) {
	repo, mock := newSecurityScopeRepo(t)
	orgID := uuid.New()

	// The organization's one blocked violation is older than another
	// organization's: the scoped query returns the older time, and that is
	// the time reported.
	const ownOlder = "2026-11-03T09:15:00Z"
	mock.ExpectQuery(orgViolationsWithLastBlocked).
		WithArgs(orgID).
		WillReturnRows(sqlmock.NewRows(orgViolationsColumns).AddRow(1, 1, 0, ownOlder))

	metrics, err := repo.GetSecurityMetrics(orgID)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	assert.Equal(t, ownOlder, metrics.LastIncidentAt)
	assert.Equal(t, 1, metrics.ActionsBlocked)
}

func TestSecurityMetrics_LastIncidentIsEmptyWithNoBlockedViolation(t *testing.T) {
	repo, mock := newSecurityScopeRepo(t)
	orgID := uuid.New()

	// One violation that was not blocked: the scoped inner SELECT finds no
	// row, whatever other organizations hold.
	mock.ExpectQuery(orgViolationsWithLastBlocked).
		WithArgs(orgID).
		WillReturnRows(sqlmock.NewRows(orgViolationsColumns).AddRow(1, 0, 0, nil))

	metrics, err := repo.GetSecurityMetrics(orgID)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	assert.Empty(t, metrics.LastIncidentAt)
	assert.Zero(t, metrics.ActionsBlocked)
}

// orgThreatsWithTargetNames is the query of GetThreats from its FROM on: the
// target's name is read from an agent or an MCP server of the organization
// only, so a threat whose target id is another organization's row has no name.
var orgThreatsWithTargetNames = regexp.QuoteMeta(`FROM security_threats st
		LEFT JOIN agents a ON st.target_type = 'agent' AND st.target_id = a.id
			AND a.organization_id = $1
		LEFT JOIN mcp_servers mcp ON st.target_type = 'mcp_server' AND st.target_id = mcp.id
			AND mcp.organization_id = $1
		WHERE st.organization_id = $1
		ORDER BY st.created_at DESC
		LIMIT $2 OFFSET $3`) + `\s*$`

func TestSecurityThreats_TargetNameIsTheOrganizationsOwn(t *testing.T) {
	repo, mock := newSecurityScopeRepo(t)
	orgID := uuid.New()
	ownAgent, foreignAgent := uuid.New(), uuid.New()
	at := time.Date(2026, 11, 3, 9, 15, 0, 0, time.UTC)

	// Two threats of the organization: one aimed at its own agent, one whose
	// target id is an agent of another organization. The scoped joins name
	// the first and leave the second without a name.
	rows := sqlmock.NewRows([]string{
		"id", "organization_id", "threat_type", "severity", "title", "description",
		"source", "target_type", "target_id", "is_blocked", "created_at", "resolved_at",
		"target_name",
	}).
		AddRow(uuid.NewString(), orgID.String(), "malicious_agent", "high", "own", "",
			"", "agent", ownAgent.String(), true, at, nil, "Own Agent").
		AddRow(uuid.NewString(), orgID.String(), "malicious_agent", "high", "foreign", "",
			"", "agent", foreignAgent.String(), true, at.Add(-time.Hour), nil, nil)
	mock.ExpectQuery(orgThreatsWithTargetNames).WithArgs(orgID, 50, 0).WillReturnRows(rows)

	threats, err := repo.GetThreats(orgID, 50, 0)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, threats, 2)

	require.NotNil(t, threats[0].TargetName)
	assert.Equal(t, "Own Agent", *threats[0].TargetName)
	assert.Equal(t, foreignAgent, threats[1].TargetID)
	assert.Nil(t, threats[1].TargetName)
}
