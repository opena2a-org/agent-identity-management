//go:build integration

package handlers

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The activity timeline labels an event stored with the warning flag and shows
// its reason and the mode in force.
func TestAgentActivityWarning_RoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	orgID, userID, agentID := uuid.New(), uuid.New(), uuid.New()
	tag := orgID.String()[:8]
	exec := func(query string, args ...interface{}) {
		t.Helper()
		_, err := db.Exec(query, args...)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"verification_events", "agents", "users"} {
			_, _ = db.Exec(`DELETE FROM `+table+` WHERE organization_id = $1`, orgID)
		}
		_, _ = db.Exec(`DELETE FROM organizations WHERE id = $1`, orgID)
	})
	exec(`INSERT INTO organizations (id, name, domain, enforcement_mode) VALUES ($1, $2, $3, 'monitoring')`,
		orgID, "warning-"+tag, "warning-"+tag+".invalid")
	exec(`INSERT INTO users (id, organization_id, email, name, role, provider, provider_id, status)
	      VALUES ($1, $2, $3, 'Warning Fixture', 'member', 'local', $4, 'active')`,
		userID, orgID, "warning-"+tag+"@fixture.invalid", userID.String())
	exec(`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, created_by, created_at)
	      VALUES ($1, $2, $3, 'Warning Fixture', 'service', 'pending', $4, NOW() - INTERVAL '30 days')`,
		agentID, orgID, "warning-agent-"+tag, userID)
	exec(`INSERT INTO verification_events (organization_id, agent_id, protocol, verification_type, status, confidence,
	          trust_score, duration_ms, initiator_type, started_at, source, metadata)
	      VALUES ($1, $2, 'A2A', 'capability', 'success', 1, 0.8, 1, 'agent', NOW(), 'service',
	          '{"allowedWithWarning": true, "enforcementMode": "monitoring", "warningReason": "no permission"}'),
	             ($1, $2, 'A2A', 'capability', 'success', 1, 0.8, 1, 'agent', NOW() - INTERVAL '1 minute', 'service',
	          '{"enforcementMode": "strict"}')`, orgID, agentID)

	handler := &AnalyticsHandler{db: db}
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetAgentActivity(c)
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	var body struct {
		Activities []map[string]interface{} `json:"activities"`
		Summary    map[string]float64       `json:"summary"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Len(t, body.Activities, 2)
	assert.Equal(t, "Allowed with a warning", body.Activities[0]["action"])
	assert.Equal(t, "warning", body.Activities[0]["status"])
	assert.Equal(t, "capability verification: no permission", body.Activities[0]["details"])
	assert.Equal(t, "monitoring", body.Activities[0]["enforcementMode"])
	assert.Equal(t, "Verification passed", body.Activities[1]["action"])
	assert.Equal(t, "strict", body.Activities[1]["enforcementMode"])
	assert.Equal(t, 1.0, body.Summary["warningCount"])
}
