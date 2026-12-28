package main

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
)

// What docs/server-features.md says /api/v1/pam does, asked of the routes. The
// routes are the ones mountAPIRoutes mounts, with their session check and role
// gates, over the real PAM service; the database is a mock that answers the
// statements a case expects, in order, and fails any other. docs/claims.json
// names these tests as the proof of those statements.

// pamDocs is a server with PAM on and one organization that signs in.
type pamDocs struct {
	app   *fiber.App
	mock  sqlmock.Sqlmock
	jwt   *auth.JWTService
	org   uuid.UUID
	probe int
}

func newPAMDocs(t *testing.T) *pamDocs {
	t.Helper()
	withEnvironment(t, "", false)
	t.Setenv("JWT_SECRET", "pam-documented-behaviour-secret-of-32-chars")
	// app.Test connects from 0.0.0.0: trusted as a proxy, it lets each request
	// name its own client address, so none meets the rate limiter.
	t.Setenv("TRUSTED_PROXIES", "0.0.0.0")
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, mock.ExpectationsWereMet())
		_ = db.Close()
	})
	d := &pamDocs{app: fiber.New(), mock: mock, jwt: auth.NewJWTService(), org: uuid.New()}
	d.mount(newPAMHandler(application.NewPAMService(db, nil), nil))
	return d
}

func (d *pamDocs) mount(pam *handlers.PAMHandler) {
	mountAPIRoutes(d.app, &Handlers{PAM: pam}, &Services{Secrets: &application.SecretsService{}}, d.jwt, nil, nil)
}

// as sends one request signed in as user with role, and returns the answer.
func (d *pamDocs) as(t *testing.T, user uuid.UUID, role domain.UserRole, method, path, body string) (int, map[string]any) {
	t.Helper()
	token, err := d.jwt.GenerateAccessToken(user.String(), d.org.String(), string(role)+"@example.com", string(role))
	require.NoError(t, err)
	d.probe++
	req := httptest.NewRequest(method, "/api/v1/pam"+path, strings.NewReader(body))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	req.Header.Set(fiber.HeaderAuthorization, "Bearer "+token)
	req.Header.Set("X-Real-IP", fmt.Sprintf("10.8.0.%d", d.probe))
	resp, err := d.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out), "%s", raw)
	return resp.StatusCode, out
}

func (d *pamDocs) expectTier(capability, tier string) {
	rows := sqlmock.NewRows([]string{"capability", "tier", "tier_reason", "max_ttl_seconds", "requires_mfa", "requires_ticket", "renewal_allowed"})
	if tier != "" {
		rows.AddRow(capability, tier, "registry", 900, true, false, false)
	}
	d.mock.ExpectQuery(`FROM privileged_capability_registry WHERE capability = \$1`).WithArgs(capability).WillReturnRows(rows)
}

// expectApproval answers one read of the organization's approval id.
func (d *pamDocs) expectApproval(id, requester uuid.UUID, requestedAt, expiresAt time.Time, decision string) {
	d.mock.ExpectQuery(`FROM pending_approvals p JOIN agents a ON a.id = p.agent_id\s+WHERE p.id = \$1 AND a.organization_id = \$2`).
		WithArgs(id, d.org).
		WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id", "agent_id", "capability", "resource_path", "justification",
			"intent_class", "intent_confidence", "requested_by", "approver_id", "approver_decision", "approver_note",
			"ticket_id", "ticket_system", "requested_at", "expires_at", "decided_at"}).
			AddRow(id.String(), d.org.String(), uuid.NewString(), "infra.modify", "", "hotfix",
				"", 0.0, requester.String(), nil, decision, "", "", "", requestedAt, expiresAt, nil))
}

// expectEmergency answers one read of the organization's declaration id.
func (d *pamDocs) expectEmergency(id, declarer uuid.UUID, declaredAt, expiresAt time.Time, extendedUntil any) {
	d.mock.ExpectQuery(`FROM emergency_declarations WHERE id = \$1 AND organization_id = \$2`).
		WithArgs(id, d.org).
		WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id", "incident_id", "declared_by", "declared_at", "expires_at",
			"extended_until", "extended_by", "affected_agents", "granted_caps", "justification", "status", "review_completed"}).
			AddRow(id.String(), d.org.String(), "INC-1", declarer.String(), declaredAt, expiresAt,
				extendedUntil, "", "{"+uuid.NewString()+"}", "{infra.modify}", "outage", "ACTIVE", false))
}

func bodyTime(t *testing.T, body map[string]any, member string) time.Time {
	t.Helper()
	text, ok := body[member].(string)
	require.True(t, ok, "%s in %v", member, body)
	at, err := time.Parse(time.RFC3339Nano, text)
	require.NoError(t, err)
	return at
}

func TestPAMDocs_TiersListsTheRegistry(t *testing.T) {
	d := newPAMDocs(t)
	d.mock.ExpectQuery(`FROM privileged_capability_registry ORDER BY capability`).
		WillReturnRows(sqlmock.NewRows([]string{"capability", "tier", "tier_reason", "max_ttl_seconds", "requires_mfa", "requires_ticket", "renewal_allowed"}).
			AddRow("db.write:bulk", "PRIVILEGED", "bulk writes", 3600, false, false, true).
			AddRow("infra.modify", "SUPER_PRIVILEGED", "changes infrastructure", 900, true, true, false))

	status, body := d.as(t, uuid.New(), domain.RoleViewer, http.MethodGet, "/tiers", "")
	require.Equal(t, http.StatusOK, status, body)
	got := map[string]any{}
	for _, tier := range body["tiers"].([]any) {
		row := tier.(map[string]any)
		got[row["capability"].(string)] = row["tier"]
	}
	assert.Equal(t, map[string]any{"db.write:bulk": "PRIVILEGED", "infra.modify": "SUPER_PRIVILEGED"}, got)
}

func TestPAMDocs_ACapabilityTheRegistryDoesNotHoldIsStandard(t *testing.T) {
	d := newPAMDocs(t)
	d.expectTier("reports.render", "")

	status, body := d.as(t, uuid.New(), domain.RoleMember, http.MethodPost, "/approvals",
		`{"agentId":"`+uuid.NewString()+`","capability":"reports.render","justification":"hotfix"}`)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "capability reports.render is in tier STANDARD; approvals are requested for SUPER_PRIVILEGED capabilities", body["error"])
}

func TestPAMDocs_AMemberManagerOrAdminRequestsAnApproval(t *testing.T) {
	d := newPAMDocs(t)
	agent := uuid.New()
	request := `{"agentId":"` + agent.String() + `","capability":"infra.modify","justification":"hotfix"}`
	for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleManager, domain.RoleAdmin} {
		d.expectTier("infra.modify", "SUPER_PRIVILEGED")
		// The row is written for an agent of the caller's organization only.
		args := make([]driver.Value, 13)
		for i := range args {
			args[i] = sqlmock.AnyArg()
		}
		args[1], args[12] = agent, d.org
		d.mock.ExpectExec(`INSERT INTO pending_approvals`).WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 1))
		status, body := d.as(t, uuid.New(), role, http.MethodPost, "/approvals", request)
		assert.Equal(t, http.StatusCreated, status, "%s: %v", role, body)
		assert.Equal(t, "PENDING", body["status"], role)
	}

	status, _ := d.as(t, uuid.New(), domain.RoleViewer, http.MethodPost, "/approvals", request)
	assert.Equal(t, http.StatusForbidden, status, "a viewer")

	d.expectTier("db.write:bulk", "PRIVILEGED")
	status, _ = d.as(t, uuid.New(), domain.RoleAdmin, http.MethodPost, "/approvals", strings.Replace(request, "infra.modify", "db.write:bulk", 1))
	assert.Equal(t, http.StatusBadRequest, status, "a capability that is not SUPER_PRIVILEGED")
}

func TestPAMDocs_ARequestWaitsFiveMinutesForAnotherAdmin(t *testing.T) {
	d := newPAMDocs(t)
	requester, id := uuid.New(), uuid.New()

	d.expectTier("infra.modify", "SUPER_PRIVILEGED")
	d.mock.ExpectExec(`INSERT INTO pending_approvals`).WillReturnResult(sqlmock.NewResult(0, 1))
	status, body := d.as(t, requester, domain.RoleAdmin, http.MethodPost, "/approvals",
		`{"agentId":"`+uuid.NewString()+`","capability":"infra.modify","justification":"hotfix"}`)
	require.Equal(t, http.StatusCreated, status, body)
	assert.Equal(t, 5*time.Minute, bodyTime(t, body, "expiresAt").Sub(bodyTime(t, body, "requestedAt")))

	now := time.Now().UTC()
	decide := func(user uuid.UUID, role domain.UserRole, decision string) (int, map[string]any) {
		return d.as(t, user, role, http.MethodPost, "/approvals/"+id.String()+"/decision", `{"decision":"`+decision+`"}`)
	}
	for _, decision := range []string{"APPROVED", "DENIED"} {
		// The handler reads the approval to scope it, and the service to decide it.
		d.expectApproval(id, requester, now, now.Add(5*time.Minute), "")
		d.expectApproval(id, requester, now, now.Add(5*time.Minute), "")
		d.mock.ExpectExec(`UPDATE pending_approvals p`).WillReturnResult(sqlmock.NewResult(0, 1))
		status, body = decide(uuid.New(), domain.RoleAdmin, decision)
		require.Equal(t, http.StatusOK, status, body)
		assert.Equal(t, decision, body["status"])
	}

	d.expectApproval(id, requester, now, now.Add(5*time.Minute), "")
	d.expectApproval(id, requester, now, now.Add(5*time.Minute), "")
	status, _ = decide(requester, domain.RoleAdmin, "APPROVED")
	assert.Equal(t, http.StatusForbidden, status, "the admin who requested it")

	status, _ = decide(uuid.New(), domain.RoleManager, "APPROVED")
	assert.Equal(t, http.StatusForbidden, status, "a manager")

	past := now.Add(-5*time.Minute - time.Second)
	d.expectApproval(id, requester, past, past.Add(5*time.Minute), "")
	d.expectApproval(id, requester, past, past.Add(5*time.Minute), "")
	status, _ = decide(uuid.New(), domain.RoleAdmin, "APPROVED")
	assert.Equal(t, http.StatusConflict, status, "after five minutes")
}

func TestPAMDocs_AnApprovalReadGivesItsStatus(t *testing.T) {
	d := newPAMDocs(t)
	now := time.Now().UTC()
	for _, tc := range []struct {
		decision string
		expires  time.Time
		want     string
	}{
		{"", now.Add(time.Minute), "PENDING"},
		{"", now.Add(-time.Second), "EXPIRED"},
		{"APPROVED", now.Add(time.Minute), "APPROVED"},
		{"DENIED", now.Add(time.Minute), "DENIED"},
	} {
		id := uuid.New()
		d.expectApproval(id, uuid.New(), tc.expires.Add(-5*time.Minute), tc.expires, tc.decision)
		status, body := d.as(t, uuid.New(), domain.RoleMember, http.MethodGet, "/approvals/"+id.String(), "")
		require.Equal(t, http.StatusOK, status, body)
		assert.Equal(t, tc.want, body["status"])
	}
}

func TestPAMDocs_AnAdminDeclaresAnEmergencyForAtMostSixtyMinutes(t *testing.T) {
	d := newPAMDocs(t)
	declare := func(role domain.UserRole, expires time.Duration) (int, map[string]any) {
		return d.as(t, uuid.New(), role, http.MethodPost, "/emergencies",
			`{"incidentId":"INC-1","justification":"outage","affectedAgents":["`+uuid.NewString()+`"],"grantedCaps":["infra.modify"],"expiresAt":"`+
				time.Now().UTC().Add(expires).Format(time.RFC3339Nano)+`"}`)
	}
	for _, tc := range []struct{ asked, longest, shortest time.Duration }{
		{30 * time.Minute, 30 * time.Minute, 29 * time.Minute},
		{3 * time.Hour, time.Hour, time.Hour},
	} {
		d.mock.ExpectQuery(`SELECT COUNT\(\*\) FROM agents WHERE organization_id = \$1`).WithArgs(d.org, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		d.mock.ExpectExec(`INSERT INTO emergency_declarations`).WillReturnResult(sqlmock.NewResult(0, 1))
		status, body := declare(domain.RoleAdmin, tc.asked)
		require.Equal(t, http.StatusCreated, status, body)
		assert.Equal(t, "ACTIVE", body["status"])
		lasts := bodyTime(t, body, "expiresAt").Sub(bodyTime(t, body, "declaredAt"))
		assert.LessOrEqual(t, lasts, tc.longest, "asked for %s", tc.asked)
		assert.GreaterOrEqual(t, lasts, tc.shortest, "asked for %s", tc.asked)
	}

	// An agent of another organization is not one an emergency can name.
	d.mock.ExpectQuery(`SELECT COUNT\(\*\) FROM agents WHERE organization_id = \$1`).WithArgs(d.org, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	status, _ := declare(domain.RoleAdmin, time.Minute)
	assert.Equal(t, http.StatusNotFound, status)

	status, _ = declare(domain.RoleManager, time.Minute)
	assert.Equal(t, http.StatusForbidden, status, "a manager")
}

func TestPAMDocs_AnotherAdminExtendsAnEmergencyOnceByFifteenMinutes(t *testing.T) {
	d := newPAMDocs(t)
	declarer, id := uuid.New(), uuid.New()
	declared := time.Now().UTC().Truncate(time.Second)
	expires := declared.Add(time.Hour)
	extend := func(user uuid.UUID, role domain.UserRole) (int, map[string]any) {
		return d.as(t, user, role, http.MethodPost, "/emergencies/"+id.String()+"/extend", "")
	}

	d.expectEmergency(id, declarer, declared, expires, nil)
	d.expectEmergency(id, declarer, declared, expires, nil)
	d.mock.ExpectExec(`UPDATE emergency_declarations\s+SET extended_until = \$1`).WillReturnResult(sqlmock.NewResult(0, 1))
	status, body := extend(uuid.New(), domain.RoleAdmin)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, 15*time.Minute, bodyTime(t, body, "extendedUntil").Sub(expires))

	d.expectEmergency(id, declarer, declared, expires, expires.Add(15*time.Minute))
	d.expectEmergency(id, declarer, declared, expires, expires.Add(15*time.Minute))
	status, _ = extend(uuid.New(), domain.RoleAdmin)
	assert.Equal(t, http.StatusConflict, status, "a second extension")

	d.expectEmergency(id, declarer, declared, expires, nil)
	d.expectEmergency(id, declarer, declared, expires, nil)
	status, _ = extend(declarer, domain.RoleAdmin)
	assert.Equal(t, http.StatusForbidden, status, "the admin who declared it")

	status, _ = extend(uuid.New(), domain.RoleManager)
	assert.Equal(t, http.StatusForbidden, status, "a manager")
}

func TestPAMDocs_AnAdminEndsAnEmergency(t *testing.T) {
	d := newPAMDocs(t)
	id, now := uuid.New(), time.Now().UTC()
	d.expectEmergency(id, uuid.New(), now, now.Add(time.Hour), nil)
	d.expectEmergency(id, uuid.New(), now, now.Add(time.Hour), nil)
	d.mock.ExpectExec(`UPDATE emergency_declarations SET status = 'REVOKED'`).WillReturnResult(sqlmock.NewResult(0, 1))
	status, body := d.as(t, uuid.New(), domain.RoleAdmin, http.MethodPost, "/emergencies/"+id.String()+"/revoke", "")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "REVOKED", body["status"])

	status, _ = d.as(t, uuid.New(), domain.RoleManager, http.MethodPost, "/emergencies/"+id.String()+"/revoke", "")
	assert.Equal(t, http.StatusForbidden, status, "a manager")
}

func TestPAMDocs_AnAdminCreatesACertificationCampaign(t *testing.T) {
	d := newPAMDocs(t)
	const campaign = `{"name":"Quarterly review","scopeType":"ALL"}`
	d.mock.ExpectExec(`INSERT INTO certification_campaigns`).WillReturnResult(sqlmock.NewResult(0, 1))
	status, body := d.as(t, uuid.New(), domain.RoleAdmin, http.MethodPost, "/campaigns", campaign)
	require.Equal(t, http.StatusCreated, status, body)
	assert.Equal(t, "ACTIVE", body["status"])
	assert.Equal(t, d.org.String(), body["organizationId"])

	status, _ = d.as(t, uuid.New(), domain.RoleManager, http.MethodPost, "/campaigns", campaign)
	assert.Equal(t, http.StatusForbidden, status, "a manager")
}

func TestPAMDocs_AManagerOrAdminDecidesWhileTheCampaignIsOpen(t *testing.T) {
	d := newPAMDocs(t)
	id, now := uuid.New(), time.Now().UTC()
	expectCampaign := func(starts, closes time.Time) {
		d.mock.ExpectQuery(`FROM certification_campaigns WHERE id = \$1 AND organization_id = \$2`).WithArgs(id, d.org).
			WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id", "name", "scope_type", "scope_value", "starts_at", "closes_at", "created_by"}).
				AddRow(id.String(), d.org.String(), "Quarterly review", "ALL", "", starts, closes, uuid.NewString()))
	}
	decide := func(role domain.UserRole) (int, map[string]any) {
		return d.as(t, uuid.New(), role, http.MethodPost, "/campaigns/"+id.String()+"/decisions",
			`{"agentId":"`+uuid.NewString()+`","capability":"infra.modify","decision":"CERTIFIED"}`)
	}
	for _, role := range []domain.UserRole{domain.RoleManager, domain.RoleAdmin} {
		expectCampaign(now.Add(-time.Hour), now.Add(time.Hour))
		expectCampaign(now.Add(-time.Hour), now.Add(time.Hour))
		d.mock.ExpectQuery(`INSERT INTO certification_decisions`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.NewString()))
		status, body := decide(role)
		require.Equal(t, http.StatusOK, status, "%s: %v", role, body)
		assert.Equal(t, "CERTIFIED", body["decision"])
	}

	status, _ := decide(domain.RoleMember)
	assert.Equal(t, http.StatusForbidden, status, "a member")

	for _, closed := range [][2]time.Duration{{-2 * time.Hour, -time.Hour}, {time.Hour, 2 * time.Hour}} {
		expectCampaign(now.Add(closed[0]), now.Add(closed[1]))
		expectCampaign(now.Add(closed[0]), now.Add(closed[1]))
		status, _ = decide(domain.RoleAdmin)
		assert.Equal(t, http.StatusConflict, status, "closed, and not started")
	}
}

// An action taken through a route is written to the audit log and reaches the
// Splunk HTTP Event Collector the server is set to forward to.
func TestAnAuditedRouteCallReachesSplunk(t *testing.T) {
	received := make(chan string, 1)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- r.Header.Get("Authorization") + "\n" + string(body)
		_, _ = w.Write([]byte(`{"text":"Success","code":0}`))
	}))
	t.Cleanup(collector.Close)

	d := newPAMDocs(t)
	auditDB, audit, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = auditDB.Close() })
	auditLogs := repository.NewAuditLogRepository(auditDB)
	forwarder, err := startSIEMForwarding(auditLogs, siemEnv(map[string]string{
		"SIEM_SPLUNK_HEC_URL":   collector.URL + "/services/collector/event",
		"SIEM_SPLUNK_HEC_TOKEN": "fake-hec-token",
	}))
	require.NoError(t, err)
	pamDB, pam, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pamDB.Close() })
	d.app = fiber.New()
	d.mount(newPAMHandler(application.NewPAMService(pamDB, nil), application.NewAuditService(auditLogs)))

	pam.ExpectExec(`INSERT INTO certification_campaigns`).WillReturnResult(sqlmock.NewResult(0, 1))
	audit.ExpectExec(`INSERT INTO audit_logs`).WillReturnResult(sqlmock.NewResult(0, 1))
	status, body := d.as(t, uuid.New(), domain.RoleAdmin, http.MethodPost, "/campaigns", `{"name":"Quarterly review","scopeType":"ALL"}`)
	require.Equal(t, http.StatusCreated, status, body)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, forwarder.Close(ctx))
	require.NoError(t, audit.ExpectationsWereMet())
	require.Len(t, received, 1)
	sent := <-received
	assert.True(t, strings.HasPrefix(sent, "Splunk fake-hec-token\n"))
	assert.Contains(t, sent, `"aim.audit.create"`)
	assert.Contains(t, sent, d.org.String())
}
