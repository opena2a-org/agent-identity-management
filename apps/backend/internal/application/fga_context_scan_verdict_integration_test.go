//go:build integration

package application

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// Step 3 of the authorization engine reads the agent's row in
// agent_security_contexts (migration 148). This test runs FGAEngine.Authorize
// against the migrated Postgres for an agent whose policy says
// requireScanClean: true, and writes the row itself: no route writes it.
//
// The name carries RoundTrip so the CI step that fails on a skipped
// integration test selects it.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestFGAContextCheck_ScanVerdictRoundTrip ./internal/application/...
func TestFGAContextCheck_ScanVerdictRoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping context check scan verdict test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())

	ctx := context.Background()
	orgID, userID := seedOrgAndUser(t, db, ctx, "fga-scan-verdict")

	const capability = "file:read"
	agentID := uuid.New()
	t.Cleanup(func() {
		// access_attestations holds no reference to agents, so its rows are
		// deleted by hand; the other rows go with the agent.
		_, _ = db.ExecContext(ctx, `DELETE FROM access_attestations WHERE agent_id = $1`, agentID)
		_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, agentID)
	})
	_, err = db.ExecContext(ctx,
		`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, trust_score, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Scan Verdict Agent', 'ai_agent', 'verified', 0.5, $4, NOW(), NOW())`,
		agentID, orgID, "fga-scan-verdict-agent-"+agentID.String()[:8], userID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO agent_capabilities (agent_id, capability_type, granted_by) VALUES ($1, $2, $3)`,
		agentID, capability, userID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO fga_policies (agent_id, capability, context_rules, risk_level)
		 VALUES ($1, $2, '{"requireScanClean": true}'::jsonb, 'LOW')`,
		agentID, capability)
	require.NoError(t, err)

	agentService := NewAgentService(
		repository.NewAgentRepository(db), nil, nil, nil, nil, nil,
		repository.NewCapabilityRepository(sqlx.NewDb(db, "postgres")),
		nil, nil, nil, nil, nil)
	engine := NewFGAEngine(db, agentService, nil)
	t.Cleanup(func() { _ = engine.Shutdown(ctx) })

	authorize := func(t *testing.T) *FGAResult {
		t.Helper()
		result, err := engine.Authorize(ctx, &FGARequest{
			AgentID:    agentID,
			Capability: capability,
			Resource:   "/tmp/scan-verdict",
			Action:     "read",
		})
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.ContextCheck, "a policy with context rules reports its context check")
		return result
	}
	setVerdict := func(t *testing.T, verdict string) {
		t.Helper()
		_, err := db.ExecContext(ctx,
			`INSERT INTO agent_security_contexts (agent_id, scan_verdict, source)
			 VALUES ($1, $2, 'integration-test')
			 ON CONFLICT (agent_id) DO UPDATE SET scan_verdict = EXCLUDED.scan_verdict, updated_at = NOW()`,
			agentID, verdict)
		require.NoError(t, err)
	}

	t.Run("no row: denied as unavailable", func(t *testing.T) {
		result := authorize(t)
		assert.False(t, result.Allowed)
		assert.Equal(t, "DENY_CONTEXT", result.Outcome)
		assert.Equal(t, "context_check", result.DeniedBy)
		assert.Equal(t, contextUnavailableReason, result.DeniedReason)
		assert.Equal(t, contextStatusUnavailable, result.ContextCheck.Status)
		assert.Equal(t, contextOnUnavailableDeny, result.ContextCheck.OnUnavailable)
		assert.True(t, result.ContextCheck.Blocked)
	})

	t.Run("verdict clean: allowed as evaluated", func(t *testing.T) {
		// The row names only the verdict and its source. atx_trust_level stays
		// NULL and the other columns take their defaults, so this also holds
		// the read against the columns as the migration leaves them.
		setVerdict(t, "clean")
		result := authorize(t)
		assert.True(t, result.Allowed, result.DeniedReason)
		assert.Equal(t, "ALLOW", result.Outcome)
		assert.Equal(t, contextStatusEvaluated, result.ContextCheck.Status)
		assert.False(t, result.ContextCheck.Blocked)
	})

	t.Run("verdict critical: denied as evaluated", func(t *testing.T) {
		setVerdict(t, "critical")
		result := authorize(t)
		assert.False(t, result.Allowed)
		assert.Equal(t, "DENY_CONTEXT", result.Outcome)
		assert.Equal(t, "context_check", result.DeniedBy)
		assert.Equal(t, "Scan verdict is 'critical', clean required", result.DeniedReason)
		assert.Equal(t, contextStatusEvaluated, result.ContextCheck.Status)
		assert.True(t, result.ContextCheck.Blocked)
	})

	t.Run("the row is removed with its agent", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, agentID)
		require.NoError(t, err)
		var rows int
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM agent_security_contexts WHERE agent_id = $1`, agentID).Scan(&rows))
		assert.Zero(t, rows)
	})
}
