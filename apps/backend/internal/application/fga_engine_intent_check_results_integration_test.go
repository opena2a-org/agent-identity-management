//go:build integration

package application

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// FGAEngine.Authorize against the migrated Postgres: Step 5 leaves one
// intent_check_results row (migration 149) with the id of the decision row, and
// a read names one organization. The name carries RoundTrip so the CI step that
// fails on a skipped integration test selects it.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestIntentCheckResults_RoundTrip ./internal/application/...
func TestIntentCheckResults_RoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping intent check results test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())
	ctx := context.Background()

	const capability = "files:delete"
	attack := stubDaemon(t, map[string]interface{}{
		"attackClass": "tool_misuse", "confidence": 0.97, "classification": "classified",
	}).URL

	// seedAgent returns an agent of a new organization with a policy of the
	// given risk level for the capability.
	seedAgent := func(t *testing.T, riskLevel string) (orgID, agentID uuid.UUID) {
		t.Helper()
		orgID, userID := seedOrgAndUser(t, db, ctx, "intent-results")
		agentID = uuid.New()
		t.Cleanup(func() {
			_, _ = db.ExecContext(ctx, `DELETE FROM intent_check_results WHERE agent_id = $1`, agentID)
			_, _ = db.ExecContext(ctx, `DELETE FROM access_attestations WHERE agent_id = $1`, agentID)
			_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, agentID)
		})
		_, err := db.ExecContext(ctx,
			`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, trust_score, created_by, created_at, updated_at)
			 VALUES ($1, $2, $3, 'Intent Results Agent', 'ai_agent', 'verified', 0.5, $4, NOW(), NOW())`,
			agentID, orgID, "intent-results-agent-"+agentID.String()[:8], userID)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO agent_capabilities (agent_id, capability_type, granted_by) VALUES ($1, $2, $3)`,
			agentID, capability, userID)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO fga_policies (agent_id, capability, risk_level) VALUES ($1, $2, $3)`,
			agentID, capability, riskLevel)
		require.NoError(t, err)
		return orgID, agentID
	}
	// check authorizes one request, waits for its detached check, and returns
	// the engine and the id of the one decision row.
	check := func(t *testing.T, agentID uuid.UUID, daemonURL string) (*FGAEngine, uuid.UUID) {
		t.Helper()
		engine := NewFGAEngine(db, NewAgentService(
			repository.NewAgentRepository(db), nil, nil, nil, nil, nil,
			repository.NewCapabilityRepository(sqlx.NewDb(db, "postgres")),
			nil, nil, nil, nil, nil), nil)
		engine.SetDaemonURL(daemonURL)
		result, err := engine.Authorize(ctx, &FGARequest{
			AgentID: agentID, Capability: capability, Resource: "/srv/build/cache", Action: "delete",
		})
		require.NoError(t, err)
		require.True(t, result.Allowed, result.DeniedReason)
		drainCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		require.NoError(t, engine.Shutdown(drainCtx))

		var decisions int
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM access_attestations WHERE agent_id = $1`, agentID).Scan(&decisions))
		require.Equal(t, 1, decisions)
		var attestationID uuid.UUID
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT id FROM access_attestations WHERE agent_id = $1`, agentID).Scan(&attestationID))
		return engine, attestationID
	}

	t.Run("an attack class on a HIGH risk request, read by its organization only", func(t *testing.T) {
		orgA, agentA := seedAgent(t, "HIGH")
		orgB, _ := seedOrgAndUser(t, db, ctx, "intent-results-other")
		engine, attestationID := check(t, agentA, attack)

		rows, err := engine.ListIntentCheckResults(ctx, orgA, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		row := rows[0]
		assert.Equal(t, uuid.NullUUID{UUID: attestationID, Valid: true}, row.AttestationID)
		assert.Equal(t, agentA, row.AgentID)
		assert.Equal(t, orgA, row.OrganizationID)
		assert.Equal(t, "HIGH", row.RiskTier)
		assert.Equal(t, "async", row.Mode)
		assert.Equal(t, "classified", row.Status)
		assert.Equal(t, "tool_misuse", row.IntentClass)
		assert.Equal(t, 0.97, row.Confidence)
		assert.Equal(t, "disagree", row.Agreement)
		assert.False(t, row.ModelVersion.Valid, "the daemon's answer names no version")
		assert.False(t, row.CheckedAt.IsZero())

		other, err := engine.ListIntentCheckResults(ctx, orgB, 10)
		require.NoError(t, err)
		assert.Empty(t, other)

		// The decision row's own intent columns stay as the table's defaults.
		var class string
		var confidence float64
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT intent_class, intent_confidence FROM access_attestations WHERE id = $1`, attestationID).Scan(&class, &confidence))
		assert.Empty(t, class)
		assert.Zero(t, confidence)

		// The result is kept as long as its decision row.
		_, err = db.ExecContext(ctx, `DELETE FROM access_attestations WHERE id = $1`, attestationID)
		require.NoError(t, err)
		rows, err = engine.ListIntentCheckResults(ctx, orgA, 10)
		require.NoError(t, err)
		assert.Empty(t, rows)
	})

	t.Run("a daemon that cannot be reached", func(t *testing.T) {
		orgID, agentID := seedAgent(t, "HIGH")
		engine, attestationID := check(t, agentID, unreachableDaemonURL)
		rows, err := engine.ListIntentCheckResults(ctx, orgID, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, uuid.NullUUID{UUID: attestationID, Valid: true}, rows[0].AttestationID)
		assert.Equal(t, "fail_open", rows[0].Status)
		assert.Equal(t, "unknown", rows[0].IntentClass)
		assert.Equal(t, "none", rows[0].Agreement)
	})

	t.Run("a LOW risk request skips the check", func(t *testing.T) {
		orgID, agentID := seedAgent(t, "LOW")
		engine, _ := check(t, agentID, attack)
		rows, err := engine.ListIntentCheckResults(ctx, orgID, 10)
		require.NoError(t, err)
		assert.Empty(t, rows)
	})
}
