//go:build integration

package handlers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// purposeStack is the two routes that decide an access request and the audit
// export, on the services cmd/server builds, for one organization with one
// agent that holds db:read.
type purposeStack struct {
	db      *sql.DB
	app     *fiber.App
	engine  *application.FGAEngine
	agentID uuid.UUID
	priv    ed25519.PrivateKey
}

func newPurposeStack(t *testing.T, db *sql.DB, store bool) *purposeStack {
	t.Helper()
	ctx := context.Background()
	orgID, userID := seedQuickstartOrganization(t, db, ctx)

	sqlxDB := sqlx.NewDb(db, "postgres")
	agentRepo := repository.NewAgentRepository(db)
	orgRepo := repository.NewOrganizationRepository(db)
	userRepo := repository.NewUserRepository(db)
	auditRepo := repository.NewAuditLogRepository(db)
	capRepo := repository.NewCapabilityRepository(sqlxDB)
	alertRepo := repository.NewAlertRepository(db)
	trustScoreRepo := repository.NewTrustScoreRepository(db)
	eventRepo := repository.NewVerificationEventRepository(db)
	trustCalc := application.NewTrustCalculatorWithVerification(trustScoreRepo, repository.NewAPIKeyRepository(db), auditRepo, capRepo, agentRepo, alertRepo, eventRepo)
	policySvc := application.NewSecurityPolicyService(repository.NewSecurityPolicyRepository(db), alertRepo, auditRepo)
	eventSvc := application.NewVerificationEventService(eventRepo, agentRepo, application.NewDriftDetectionService(agentRepo, alertRepo))
	capReqSvc := application.NewCapabilityRequestService(repository.NewCapabilityRequestRepository(sqlxDB), capRepo, agentRepo, orgRepo)
	agentSvc := application.NewAgentService(agentRepo, trustCalc, trustScoreRepo, nil, alertRepo, policySvc, capRepo,
		eventSvc, repository.NewTagRepository(db), userRepo, orgRepo, capReqSvc)
	auditSvc := application.NewAuditService(auditRepo)

	agentID, priv := seedQuickstartSigningAgent(t, db, ctx, capRepo, orgID, userID)
	t.Cleanup(func() {
		// access_attestations holds no reference to agents, so its rows are
		// deleted by hand; the intent check's answers go with them.
		_, _ = db.ExecContext(ctx, `DELETE FROM access_attestations WHERE agent_id = $1`, agentID)
	})

	engine := application.NewFGAEngine(db, agentSvc, nil)
	// Nothing listens here, so a dispatched intent check fails open at once.
	engine.SetDaemonURL("http://127.0.0.1:1")
	engine.SetStoreDeclaredPurpose(store)
	t.Cleanup(func() {
		drain, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_ = engine.Shutdown(drain)
	})

	app := fiber.New()
	app.Post("/api/v1/sdk-api/verifications", NewVerificationHandler(agentSvc, auditSvc,
		application.NewAlertService(alertRepo, agentRepo, db), trustCalc, eventSvc, orgRepo, engine).CreateVerification)
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		c.Locals("user_id", userID)
		c.Locals("role", string(domain.RoleAdmin))
		return c.Next()
	})
	app.Post("/api/v1/agents/:id/authorize", NewAuthorizeHandler(engine, agentRepo).Authorize)
	app.Get("/api/v1/admin/audit-logs/export",
		NewAdminHandler(nil, nil, nil, nil, auditSvc, nil, nil, nil, userRepo).ExportAuditLogs)

	return &purposeStack{db: db, app: app, engine: engine, agentID: agentID, priv: priv}
}

func (s *purposeStack) send(t *testing.T, method, path string, body []byte) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.app.Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

// verify asks the verification route for db:read on customers.
func (s *purposeStack) verify(t *testing.T, extra map[string]interface{}) (int, string) {
	t.Helper()
	pub := s.priv.Public().(ed25519.PublicKey)
	return s.send(t, "POST", "/api/v1/sdk-api/verifications", signedVerificationBody(t, s.agentID, pub, s.priv, extra))
}

// authorize asks the authorize route for capability on customers.
func (s *purposeStack) authorize(t *testing.T, agentID uuid.UUID, capability string, extra map[string]interface{}) (int, string) {
	t.Helper()
	body := map[string]interface{}{"capability": capability, "resource": "customers"}
	for k, v := range extra {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	return s.send(t, "POST", "/api/v1/agents/"+agentID.String()+"/authorize", raw)
}

// purposeRow is a decision row read back: the three purpose columns, and every
// other column but the row's own id, agent and time.
type purposeRow struct {
	id                uuid.UUID
	text, ref, source sql.NullString
	others            string
}

// takeRow returns the one decision row the stack's agent has, and deletes it.
func (s *purposeStack) takeRow(t *testing.T) purposeRow {
	t.Helper()
	ctx := context.Background()
	var count int
	require.NoError(t, s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM access_attestations WHERE agent_id = $1`, s.agentID).Scan(&count))
	require.Equal(t, 1, count, "one decision writes one row")
	var r purposeRow
	require.NoError(t, s.db.QueryRowContext(ctx,
		`SELECT id, declared_purpose, declared_purpose_ref, declared_purpose_source,
		        to_jsonb(a) - ARRAY['id', 'agent_id', 'accessed_at', 'declared_purpose', 'declared_purpose_ref', 'declared_purpose_source']
		   FROM access_attestations a WHERE agent_id = $1`, s.agentID).
		Scan(&r.id, &r.text, &r.ref, &r.source, &r.others))
	_, err := s.db.ExecContext(ctx, `DELETE FROM access_attestations WHERE id = $1`, r.id)
	require.NoError(t, err)
	return r
}

func (r purposeRow) requireNoPurpose(t *testing.T) {
	t.Helper()
	assert.Equal(t, [3]sql.NullString{}, [3]sql.NullString{r.text, r.ref, r.source}, "the three columns are NULL")
}

// A request's declared purpose is kept in the access_attestations row of its
// decision (migration 156) when the deployment stores declared purposes, on
// both routes, and in no other case. This test runs the two handlers and the
// real engine against the migrated Postgres, for agents of two organizations,
// and reads the rows back.
//
// The name carries CrossTenant and RoundTrip so the CI step that fails on a
// skipped integration test selects it.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestDeclaredPurpose_CrossTenantRoundTrip ./internal/interfaces/http/handlers/...
func TestDeclaredPurpose_CrossTenantRoundTrip(t *testing.T) {
	db := quickstartEnforcementTestDB(t)
	on, off := newPurposeStack(t, db, true), newPurposeStack(t, db, false)

	// The other columns of an allowed db:read, as main writes them today.
	const allowedRow = `{"atc_version": "", "capability": "db:read", "resource_path": "customers", "attributes_accessed": [],
		"drift_score_at": 0, "intent_class": "", "intent_confidence": 0, "bac_hash": "", "fga_outcome": "ALLOW",
		"fga_steps_triggered": ["capability_check", "attribute_check", "context_check", "chain_check"], "transparency_log_idx": null}`
	declared := map[string]interface{}{"declaredPurpose": plantedPurpose, "purposeRef": "task-42"}
	routes := []struct {
		name string
		want int
		ask  func(t *testing.T, s *purposeStack, extra map[string]interface{}) (int, string)
	}{
		{"verifications", fiber.StatusCreated, func(t *testing.T, s *purposeStack, extra map[string]interface{}) (int, string) {
			return s.verify(t, extra)
		}},
		{"authorize", fiber.StatusOK, func(t *testing.T, s *purposeStack, extra map[string]interface{}) (int, string) {
			return s.authorize(t, s.agentID, "db:read", extra)
		}},
	}

	for _, route := range routes {
		t.Run(route.name+": on, a purpose is kept unchanged", func(t *testing.T) {
			code, answer := route.ask(t, on, declared)
			require.Equal(t, route.want, code, answer)
			assert.NotContains(t, answer, "alert(")
			assert.NotContains(t, answer, "urpose")
			row := on.takeRow(t)
			assert.Equal(t, sql.NullString{String: plantedPurpose, Valid: true}, row.text, "byte for byte")
			assert.Equal(t, sql.NullString{String: "task-42", Valid: true}, row.ref)
			assert.Equal(t, sql.NullString{String: "request", Valid: true}, row.source)
			assert.JSONEq(t, allowedRow, row.others)
		})
		t.Run(route.name+": on, a purpose at the bound is kept", func(t *testing.T) {
			long := strings.Repeat("é", domain.MaxAccessPurposeLength)
			ref := strings.Repeat("ü", domain.MaxAccessPurposeRefLength)
			code, answer := route.ask(t, on, map[string]interface{}{"declaredPurpose": long, "purposeRef": ref})
			require.Equal(t, route.want, code, answer)
			row := on.takeRow(t)
			assert.Equal(t, long, row.text.String)
			assert.Equal(t, ref, row.ref.String)
		})
		t.Run(route.name+": on, a purpose read from a credential", func(t *testing.T) {
			code, answer := route.ask(t, on, map[string]interface{}{"atx": atxWithStatement("summarise the ticket")})
			require.Equal(t, route.want, code, answer)
			row := on.takeRow(t)
			assert.Equal(t, "summarise the ticket", row.text.String)
			assert.False(t, row.ref.Valid, "no reference was sent")
			assert.Equal(t, "credential", row.source.String)
			assert.JSONEq(t, allowedRow, row.others)
		})
		t.Run(route.name+": on, no purpose", func(t *testing.T) {
			code, answer := route.ask(t, on, nil)
			require.Equal(t, route.want, code, answer)
			row := on.takeRow(t)
			row.requireNoPurpose(t)
			assert.JSONEq(t, allowedRow, row.others)
		})
		t.Run(route.name+": off, with and without a purpose", func(t *testing.T) {
			for _, extra := range []map[string]interface{}{declared, nil} {
				code, answer := route.ask(t, off, extra)
				require.Equal(t, route.want, code, answer)
				row := off.takeRow(t)
				row.requireNoPurpose(t)
				assert.JSONEq(t, allowedRow, row.others)
			}
		})
	}

	t.Run("a denial keeps the purpose too", func(t *testing.T) {
		code, answer := on.authorize(t, on.agentID, "db:write", declared)
		require.Equal(t, fiber.StatusOK, code, answer)
		row := on.takeRow(t)
		assert.Contains(t, row.others, `"fga_outcome": "DENY"`)
		assert.Equal(t, plantedPurpose, row.text.String)
	})

	t.Run("a refused purpose writes no row", func(t *testing.T) {
		tooLong := map[string]interface{}{"declaredPurpose": strings.Repeat("a", domain.MaxAccessPurposeLength+1)}
		for _, route := range routes {
			code, answer := route.ask(t, on, tooLong)
			assert.Equal(t, fiber.StatusBadRequest, code, answer)
		}
		var count int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM access_attestations WHERE agent_id = $1`, on.agentID).Scan(&count))
		assert.Zero(t, count)
	})

	t.Run("an agent of another organization writes no row and exports none", func(t *testing.T) {
		code, answer := off.authorize(t, on.agentID, "db:read", declared)
		assert.Equal(t, fiber.StatusNotFound, code, answer)
		var count int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM access_attestations WHERE agent_id = $1`, on.agentID).Scan(&count))
		assert.Zero(t, count)

		// The verifications above are in their own organization's export, with
		// the purpose; the authorize route's are in none.
		purposes := func(s *purposeStack) (entries int, kept []interface{}) {
			code, body := s.send(t, "GET", "/api/v1/admin/audit-logs/export?format=json", nil)
			require.Equal(t, fiber.StatusOK, code, body)
			var exported []struct {
				Action   string                 `json:"action"`
				Metadata map[string]interface{} `json:"metadata"`
			}
			require.NoError(t, json.Unmarshal([]byte(body), &exported), body)
			for _, e := range exported {
				if e.Action != "db:read" {
					continue
				}
				entries++
				if p, ok := e.Metadata[domain.AccessPurposeMetadataKey]; ok {
					kept = append(kept, p)
				}
			}
			return entries, kept
		}
		entries, kept := purposes(on)
		assert.Equal(t, 4, entries, "one entry for each verification, none for the authorize route")
		assert.ElementsMatch(t, []interface{}{plantedPurpose, strings.Repeat("é", domain.MaxAccessPurposeLength), "summarise the ticket"}, kept)
		entries, kept = purposes(off)
		assert.Equal(t, 2, entries)
		assert.Empty(t, kept)
	})

	t.Run("the database holds the bounds", func(t *testing.T) {
		for column, value := range map[string]string{
			"declared_purpose":        strings.Repeat("a", domain.MaxAccessPurposeLength+1),
			"declared_purpose_ref":    strings.Repeat("r", domain.MaxAccessPurposeRefLength+1),
			"declared_purpose_source": "elsewhere",
		} {
			_, err := db.Exec(`INSERT INTO access_attestations (agent_id, capability, fga_outcome, `+column+`) VALUES ($1, 'db:read', 'ALLOW', $2)`,
				on.agentID, value)
			assert.ErrorContains(t, err, "access_attestations_"+column+"_check")
		}
		_, err := db.Exec(`INSERT INTO access_attestations (agent_id, capability, fga_outcome, declared_purpose) VALUES ($1, 'db:read', 'ALLOW', '')`, on.agentID)
		assert.ErrorContains(t, err, "access_attestations_declared_purpose_check")
	})

	// Last: it drains the engine, whose worker writes the intent check's row.
	t.Run("the intent check's answer joins the row by attestation_id and holds no purpose", func(t *testing.T) {
		_, err := db.Exec(`INSERT INTO fga_policies (agent_id, capability, risk_level) VALUES ($1, 'db:read', 'HIGH')`, on.agentID)
		require.NoError(t, err)
		code, answer := on.authorize(t, on.agentID, "db:read", declared)
		require.Equal(t, fiber.StatusOK, code, answer)
		drain, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, on.engine.Shutdown(drain))

		var purpose, status, intentRow string
		require.NoError(t, db.QueryRow(
			`SELECT a.declared_purpose, r.status, to_jsonb(r)::text
			   FROM intent_check_results r JOIN access_attestations a ON a.id = r.attestation_id
			  WHERE r.agent_id = $1`, on.agentID).Scan(&purpose, &status, &intentRow))
		assert.Equal(t, plantedPurpose, purpose)
		assert.Equal(t, "fail_open", status)
		assert.NotContains(t, intentRow, "alert(")
		assert.NotContains(t, intentRow, "task-42")
	})
}
