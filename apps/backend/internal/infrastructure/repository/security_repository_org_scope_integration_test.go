//go:build integration

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// GetSecurityMetrics answers one organization's dashboard, so each figure in
// it comes from that organization's rows. The time of the last blocked action
// is read by an inner SELECT of its own, and these tests hold that SELECT to
// the organization against a real database, with a second organization beside
// the caller's: with one organization alone a scoped read and an unscoped one
// return the same row.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestCrossTenantSecurityMetrics ./internal/infrastructure/repository/...

// seedViolation inserts one capability violation of an agent at the given
// time. The row goes with its agent, which seedTenant removes on cleanup.
func seedViolation(t *testing.T, db *sql.DB, ctx context.Context, agentID uuid.UUID, blocked bool, at time.Time) {
	t.Helper()
	_, err := db.ExecContext(ctx,
		`INSERT INTO capability_violations
		   (agent_id, attempted_capability, severity, trust_score_impact, is_blocked, created_at)
		 VALUES ($1, 'file:write', 'high', -5, $2, $3)`,
		agentID, blocked, at)
	require.NoError(t, err)
}

// lastIncidentText renders a time the way GetSecurityMetrics reports
// LastIncidentAt, in the database's own session as the repository's query is.
func lastIncidentText(t *testing.T, db *sql.DB, ctx context.Context, at time.Time) string {
	t.Helper()
	var text string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT TO_CHAR($1::timestamptz, 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`, at).Scan(&text))
	return text
}

func TestCrossTenantSecurityMetricsLastIncidentIsTheCallersOwn(t *testing.T) {
	ctx := context.Background()
	db := agentListTestDB(t)
	repo := NewSecurityRepository(db)

	mine := seedTenant(t, db, ctx, "mine")
	theirs := seedTenant(t, db, ctx, "theirs")

	// The caller's blocked violation is the OLDER one: a read of the whole
	// table returns the other organization's time.
	now := time.Now().UTC().Truncate(time.Second)
	older := now.Add(-48 * time.Hour)
	newer := now.Add(-time.Hour)
	seedViolation(t, db, ctx, mine.agentID, true, older)
	seedViolation(t, db, ctx, theirs.agentID, true, newer)

	metrics, err := repo.GetSecurityMetrics(mine.orgID)
	require.NoError(t, err)

	assert.Equal(t, 1, metrics.ActionsBlocked, "control: my own blocked violation must be counted")
	assert.Equal(t, lastIncidentText(t, db, ctx, older), metrics.LastIncidentAt,
		"the last incident of an organization is the time of its own last blocked violation")
	assert.NotEqual(t, lastIncidentText(t, db, ctx, newer), metrics.LastIncidentAt,
		"another organization's blocked violation gave the time of the caller's last incident")

	// The other organization reads its own time in turn.
	theirMetrics, err := repo.GetSecurityMetrics(theirs.orgID)
	require.NoError(t, err)
	assert.Equal(t, lastIncidentText(t, db, ctx, newer), theirMetrics.LastIncidentAt)
}

func TestCrossTenantSecurityMetricsLastIncidentIsEmptyWithNoBlockedViolation(t *testing.T) {
	ctx := context.Background()
	db := agentListTestDB(t)
	repo := NewSecurityRepository(db)

	mine := seedTenant(t, db, ctx, "mine")
	theirs := seedTenant(t, db, ctx, "theirs")

	// The caller has a violation that was not blocked, so its own rows are
	// read; the other organization has blocked ones.
	now := time.Now().UTC().Truncate(time.Second)
	seedViolation(t, db, ctx, mine.agentID, false, now.Add(-2*time.Hour))
	seedViolation(t, db, ctx, theirs.agentID, true, now.Add(-3*time.Hour))
	seedViolation(t, db, ctx, theirs.agentID, true, now.Add(-time.Hour))

	metrics, err := repo.GetSecurityMetrics(mine.orgID)
	require.NoError(t, err)

	assert.Equal(t, 1, metrics.TotalThreats, "control: my own violation must be counted")
	assert.Zero(t, metrics.ActionsBlocked)
	assert.Empty(t, metrics.LastIncidentAt,
		"an organization with no blocked violation has no last incident, whatever others hold")
}
