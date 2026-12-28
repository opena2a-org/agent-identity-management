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

// The Step 5 outcome is kept in intent_check_results (migration 153) beside
// the access_attestations row of the decision it was made for. This test runs
// FGAEngine.Authorize against the migrated Postgres for two agents of two
// organizations, with a stand-in for the intent daemon.
//
// The name carries CrossTenant and RoundTrip so the CI step that fails on a
// skipped integration test selects it.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestFGAIntentCheckResults_CrossTenantRoundTrip ./internal/application/...
func TestFGAIntentCheckResults_CrossTenantRoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping intent check results test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())

	ctx := context.Background()
	const highRisk, lowRisk = "files:delete", "file:read"

	// seedAgent gives an organization one agent holding both capabilities,
	// with a HIGH risk policy for one and a LOW risk policy for the other.
	seedAgent := func(prefix string) (orgID, agentID uuid.UUID) {
		orgID, userID := seedOrgAndUser(t, db, ctx, prefix)
		agentID = uuid.New()
		t.Cleanup(func() {
			// access_attestations holds no reference to agents, so its rows are
			// deleted by hand; the kept answers go with them, and any without a
			// decision row with the organization.
			_, _ = db.ExecContext(ctx, `DELETE FROM access_attestations WHERE agent_id = $1`, agentID)
			_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, agentID)
		})
		_, err := db.ExecContext(ctx,
			`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, trust_score, created_by, created_at, updated_at)
			 VALUES ($1, $2, $3, 'Intent Result Agent', 'ai_agent', 'verified', 0.5, $4, NOW(), NOW())`,
			agentID, orgID, prefix+"-agent-"+agentID.String()[:8], userID)
		require.NoError(t, err)
		for capability, risk := range map[string]string{highRisk: "HIGH", lowRisk: "LOW"} {
			_, err = db.ExecContext(ctx,
				`INSERT INTO agent_capabilities (agent_id, capability_type, granted_by) VALUES ($1, $2, $3)`,
				agentID, capability, userID)
			require.NoError(t, err)
			_, err = db.ExecContext(ctx,
				`INSERT INTO fga_policies (agent_id, capability, risk_level) VALUES ($1, $2, $3)`,
				agentID, capability, risk)
			require.NoError(t, err)
		}
		return orgID, agentID
	}
	orgA, agentA := seedAgent("intent-result-a")
	orgB, agentB := seedAgent("intent-result-b")

	agentService := NewAgentService(
		repository.NewAgentRepository(db), nil, nil, nil, nil, nil,
		repository.NewCapabilityRepository(sqlx.NewDb(db, "postgres")),
		nil, nil, nil, nil, nil)

	// decide makes one decision on its own engine and returns once the
	// detached check, when there is one, has run.
	decide := func(t *testing.T, daemonURL string, agentID uuid.UUID, capability string) {
		t.Helper()
		engine := NewFGAEngine(db, agentService, nil)
		engine.SetDaemonURL(daemonURL)
		result, err := engine.Authorize(ctx, &FGARequest{
			AgentID:    agentID,
			Capability: capability,
			Resource:   "/home/ci/project/.cache/build/",
			Action:     "delete",
		})
		require.NoError(t, err)
		assert.True(t, result.Allowed, "the check blocks nothing: %s", result.DeniedReason)
		drainCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		require.NoError(t, engine.Shutdown(drainCtx))
	}
	reader := NewFGAEngine(db, agentService, nil)
	t.Cleanup(func() { _ = reader.Shutdown(ctx) })
	list := func(t *testing.T, orgID uuid.UUID) []IntentCheckRecord {
		t.Helper()
		records, err := reader.ListIntentCheckResults(ctx, orgID, 0)
		require.NoError(t, err)
		return records
	}
	attestations := func(t *testing.T, agentID uuid.UUID) []uuid.UUID {
		t.Helper()
		rows, err := db.QueryContext(ctx,
			`SELECT id FROM access_attestations WHERE agent_id = $1 ORDER BY accessed_at`, agentID)
		require.NoError(t, err)
		defer rows.Close()
		ids := make([]uuid.UUID, 0)
		for rows.Next() {
			var id uuid.UUID
			require.NoError(t, rows.Scan(&id))
			ids = append(ids, id)
		}
		require.NoError(t, rows.Err())
		return ids
	}

	t.Run("an attack class answer is kept with the decision row", func(t *testing.T) {
		decide(t, attackClassDaemon(t), agentA, highRisk)

		decisionRows := attestations(t, agentA)
		require.Len(t, decisionRows, 1)
		records := list(t, orgA)
		require.Len(t, records, 1)
		r := records[0]
		assert.Equal(t, uuid.NullUUID{UUID: decisionRows[0], Valid: true}, r.AttestationID)
		assert.Equal(t, agentA, r.AgentID)
		assert.Equal(t, orgA, r.OrganizationID)
		assert.Equal(t, "HIGH", r.RiskTier)
		assert.Equal(t, "async", r.Mode)
		assert.Equal(t, intentStatusClassified, r.Status)
		assert.Equal(t, "tool_misuse", r.IntentClass)
		assert.InDelta(t, 0.99, r.Confidence, 1e-9)
		assert.Equal(t, "disagree", r.Agreement)
		assert.Empty(t, r.ModelVersion, "the daemon's answer names no model version")
		assert.WithinDuration(t, time.Now(), r.CheckedAt, time.Minute)

		// The decision row is as it was written: its own intent columns keep
		// their defaults.
		var class string
		var confidence float64
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT intent_class, intent_confidence FROM access_attestations WHERE id = $1`,
			decisionRows[0]).Scan(&class, &confidence))
		assert.Empty(t, class)
		assert.Zero(t, confidence)
	})

	t.Run("a daemon that cannot be reached is kept as fail_open", func(t *testing.T) {
		decide(t, unreachableDaemon, agentB, highRisk)

		decisionRows := attestations(t, agentB)
		require.Len(t, decisionRows, 1)
		records := list(t, orgB)
		require.Len(t, records, 1)
		r := records[0]
		assert.Equal(t, uuid.NullUUID{UUID: decisionRows[0], Valid: true}, r.AttestationID)
		assert.Equal(t, intentStatusFailOpen, r.Status)
		assert.Equal(t, intentClassUnknown, r.IntentClass)
		assert.Zero(t, r.Confidence)
		assert.Equal(t, "none", r.Agreement)
	})

	t.Run("a risk tier that skips the check gives no row", func(t *testing.T) {
		decide(t, attackClassDaemon(t), agentA, lowRisk)

		assert.Len(t, attestations(t, agentA), 2, "the LOW risk decision has its own decision row")
		assert.Len(t, list(t, orgA), 1, "and no answer is kept for it")
	})

	t.Run("a read scoped to one organization returns no row of another", func(t *testing.T) {
		recordsA, recordsB := list(t, orgA), list(t, orgB)
		require.Len(t, recordsA, 1)
		require.Len(t, recordsB, 1)
		assert.Equal(t, agentA, recordsA[0].AgentID)
		assert.Equal(t, agentB, recordsB[0].AgentID)
		assert.NotEqual(t, recordsA[0].ID, recordsB[0].ID)
		assert.Empty(t, list(t, uuid.New()), "an organization with no row reads none")
	})

	t.Run("a kept answer goes with its decision row", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `DELETE FROM access_attestations WHERE agent_id = $1`, agentA)
		require.NoError(t, err)
		assert.Empty(t, list(t, orgA))
		assert.Len(t, list(t, orgB), 1, "the other organization's row is untouched")
	})
}
