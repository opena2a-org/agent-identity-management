//go:build integration

package main

import (
	"database/sql"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/metrics"
)

// At boot the server reads the record path's start state once, writes its
// start line and serves its gauges on /metrics. On the shipped schema no
// foreign key removes audit rows by cascade (migration 149), so the line
// names none and no missing migration, and no cascading gauge is served.
func TestServerReportsTheRecordPathStartState(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping record path start test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var logs logCapture
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	reportRecordPathStart(db)

	line := strings.TrimSpace(logs.String())
	assert.Contains(t, line, "record_path_start state=chained")
	assert.Contains(t, line, "cascading_foreign_keys=none")
	assert.NotContains(t, line, "missing_migration")

	app := fiber.New()
	app.Get("/metrics", metrics.PrometheusHandler())
	resp, err := app.Test(httptest.NewRequest("GET", "/metrics", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "\naim_record_path_pre_chain ")
	assert.NotContains(t, string(body), "aim_record_cascading_foreign_keys{")
}
