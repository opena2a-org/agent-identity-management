package handlers

import (
	"context"
	"encoding/json"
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
)

const (
	cleanReason   = "Action matches registered capabilities and passes all security policies"
	warningReason = "Action allowed by security policy 'watch' (alert-only mode) - capability violation logged"
)

type recordedDecision struct {
	response VerificationResponse
	event    *application.CreateVerificationEventRequest
	audit    *domain.AuditLog
	alerts   []*domain.Alert
}

type decisionCase struct {
	mode     domain.EnforcementMode
	allowed  bool
	reason   string
	hasGrant bool
	context  map[string]interface{}
}

// decide runs decideAndRecord for an authenticated request of an agent for
// flights:book and returns everything it answered and recorded.
func decide(t *testing.T, tc decisionCase) recordedDecision {
	t.Helper()
	agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Name: "travel-agent", DisplayName: "Travel Agent",
		Status: domain.AgentStatusVerified, TrustScore: 0.8}
	var got recordedDecision

	agents := &MockAgentServiceForVerificationImpl{
		CreateSecurityAlertFunc: func(_ context.Context, alert *domain.Alert) error {
			got.alerts = append(got.alerts, alert)
			return nil
		},
	}
	agents.VerifyCapabilityFunc = func(context.Context, uuid.UUID, string, string, map[string]interface{}, string) (bool, string, uuid.UUID, error) {
		return tc.allowed, tc.reason, uuid.New(), nil
	}
	agents.HasCapabilityNoAlertFunc = func(context.Context, uuid.UUID, string, string) (bool, error) {
		return tc.hasGrant, nil
	}
	handler := NewVerificationHandlerWithInterfaces(
		agents,
		&MockAuditServiceForVerificationImpl{LogFunc: func(_ context.Context, entry *domain.AuditLog) error {
			got.audit = entry
			return nil
		}},
		&MockAlertServiceForVerificationImpl{},
		&MockVerificationEventServiceForVerificationImpl{
			CreateVerificationEventFunc: func(_ context.Context, _ domain.VerificationEventSource, req *application.CreateVerificationEventRequest) (*domain.VerificationEvent, error) {
				got.event = req
				return &domain.VerificationEvent{ID: uuid.New()}, nil
			},
		},
		&MockOrganizationRepositoryerImpl{GetByIDFunc: func(id uuid.UUID) (*domain.Organization, error) {
			return &domain.Organization{ID: id, EnforcementMode: tc.mode}, nil
		}},
	)
	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		return handler.decideAndRecord(c, agent, agent.ID, verificationInput{capability: "flights:book", resource: "trip", context: tc.context})
	})
	resp, err := app.Test(httptest.NewRequest("POST", "/", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&got.response))
	require.NotNil(t, got.event)
	require.NotNil(t, got.audit)
	return got
}

// The answer, the event and the audit entry say whether an action was let
// through with a violation, and the event carries the mode in force.
func TestDecideAndRecord_AllowedWithWarning(t *testing.T) {
	monitoring, strict := domain.EnforcementModeMonitoring, domain.EnforcementModeStrict
	cases := []struct {
		name    string
		in      decisionCase
		status  string
		warning string
	}{
		{"monitoring, missing permission", decisionCase{mode: monitoring, allowed: true, reason: warningReason}, "auto-approved", warningReason},
		{"strict, alert-only policy", decisionCase{mode: strict, allowed: true, reason: warningReason}, "approved", warningReason},
		{"strict, a policy let a granted action through", decisionCase{mode: strict, allowed: true, reason: warningReason, hasGrant: true}, "approved", warningReason},
		{"allowed without the grant", decisionCase{mode: strict, allowed: true, reason: cleanReason}, "approved", "The agent does not hold the permission 'flights:book'"},
		{"monitoring, a refused request that asks for approval", decisionCase{mode: monitoring, reason: "Agent is marked as compromised - all actions denied",
			context: map[string]interface{}{"jit_access": true}}, "auto-approved", "Agent is marked as compromised - all actions denied"},
		{"monitoring, clean", decisionCase{mode: monitoring, allowed: true, reason: cleanReason, hasGrant: true}, "auto-approved", ""},
		{"strict, clean", decisionCase{mode: strict, allowed: true, reason: cleanReason, hasGrant: true}, "approved", ""},
		{"strict, denied", decisionCase{mode: strict, reason: "no permission"}, "denied", ""},
		{"strict, pending", decisionCase{mode: strict, reason: "no permission", context: map[string]interface{}{"jit_access": true}}, "pending", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decide(t, tc.in)
			warned := tc.warning != ""

			assert.Equal(t, tc.status, got.response.Status)
			assert.Equal(t, warned, got.response.AllowedWithWarning)
			assert.Equal(t, tc.warning, got.response.WarningReason)
			assert.Equal(t, string(tc.in.mode), got.response.EnforcementMode)

			assert.Equal(t, warned, got.event.AllowedWithWarning)
			assert.Equal(t, tc.in.mode, got.event.EnforcementMode)
			if warned {
				assert.Equal(t, tc.warning, got.event.Metadata["warningReason"])
				assert.Equal(t, true, got.audit.Metadata["allowedWithWarning"])
			} else {
				assert.NotContains(t, got.event.Metadata, "warningReason")
				assert.NotContains(t, got.audit.Metadata, "allowedWithWarning")
			}
		})
	}
}

// In monitoring mode a check of the agent's FGA policy denies and the action
// still runs; that is a warning too.
func TestDecideAndRecord_FGADenialInMonitoringIsAWarning(t *testing.T) {
	for _, mode := range []domain.EnforcementMode{domain.EnforcementModeMonitoring, domain.EnforcementModeStrict} {
		pub, priv := mustKeypair(t)
		agent := refusalAgent(domain.AgentStatusVerified, pub)
		fa := newFGAVerificationApp(t, agent, fgaVerificationCase{
			mode: mode, policy: storedPolicy(agent, "db:read", "{read}", "{}"), allowed: true, reason: fgaAllowReason,
		})
		fa.post(t, agent, pub, priv, "db:read", map[string]interface{}{"action": "delete"})

		require.Len(t, fa.events, 1)
		assert.Equal(t, mode, fa.events[0].EnforcementMode)
		assert.Equal(t, mode == domain.EnforcementModeMonitoring, fa.events[0].AllowedWithWarning)
	}
}

// Every alert for a missing permission names it, states what happened to the
// action and the mode in force, and names no incident.
func TestDecideAndRecord_MissingPermissionAlertText(t *testing.T) {
	cases := []struct {
		name string
		in   decisionCase
		want string
	}{
		{"monitoring", decisionCase{mode: domain.EnforcementModeMonitoring, allowed: true, reason: warningReason},
			"This action was ALLOWED with a warning. Enforcement mode: monitoring"},
		{"strict, alert-only policy", decisionCase{mode: domain.EnforcementModeStrict, allowed: true, reason: warningReason},
			"This action was ALLOWED with a warning. Enforcement mode: strict"},
		{"strict, denied", decisionCase{mode: domain.EnforcementModeStrict, reason: "no permission"},
			"This action was DENIED. Enforcement mode: strict"},
		{"strict, pending", decisionCase{mode: domain.EnforcementModeStrict, reason: "no permission", context: map[string]interface{}{"jit_access": true}},
			"This action is PENDING admin approval. Enforcement mode: strict"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decide(t, tc.in)
			require.Len(t, got.alerts, 1)
			assert.Contains(t, got.alerts[0].Description, "Missing permission: 'flights:book'")
			assert.Contains(t, got.alerts[0].Description, tc.want)
			assert.NotContains(t, got.alerts[0].Description, "CVE-")
		})
	}
}

// POST /agents/:id/verify-capability records the same two facts.
func TestAgentHandler_VerifyCapability_RecordsWarningAndMode(t *testing.T) {
	for _, tc := range []struct {
		reason string
		warned bool
	}{{warningReason, true}, {cleanReason, false}} {
		orgID, agentID := uuid.New(), uuid.New()
		var metadata map[string]interface{}
		orgs := &MockOrganizationRepository{}
		orgs.GetByIDFunc = func(id uuid.UUID) (*domain.Organization, error) {
			return &domain.Organization{ID: id, EnforcementMode: domain.EnforcementModeStrict}, nil
		}
		handler := NewAgentHandlerWithInterfaces(
			&MockAgentServiceImpl{
				GetAgentFunc: func(context.Context, uuid.UUID) (*domain.Agent, error) {
					return &domain.Agent{ID: agentID, OrganizationID: orgID, Status: domain.AgentStatusVerified}, nil
				},
				VerifyCapabilityFunc: func(context.Context, uuid.UUID, string, string, map[string]interface{}, string) (bool, string, uuid.UUID, error) {
					return true, tc.reason, uuid.New(), nil
				},
			},
			&MockMCPServiceImpl{}, &MockAuditServiceImpl{}, &MockAPIKeyServiceImpl{}, nil, &MockAlertServiceImpl{},
			&MockVerificationEventServiceImpl{
				LogVerificationEventFunc: func(_ context.Context, _ domain.VerificationEventSource, _ uuid.UUID, _ uuid.UUID, _ domain.VerificationProtocol, _ domain.VerificationType, _ domain.VerificationEventStatus, _ int, _ domain.InitiatorType, _ *uuid.UUID, m map[string]interface{}) (*domain.VerificationEvent, error) {
					metadata = m
					return &domain.VerificationEvent{}, nil
				},
			},
			&MockCapabilityServiceImpl{}, &MockTagServiceImpl{}, orgs, &MockMCPAttestationServiceImpl{},
		)
		app := createTestAppWithAuth(handler, orgID, uuid.New())
		app.Post("/agents/:id/verify-capability", handler.VerifyCapability)
		req := httptest.NewRequest("POST", "/agents/"+agentID.String()+"/verify-capability", strings.NewReader(`{"capability":"flights:book"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var body map[string]interface{}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))

		assert.Equal(t, tc.warned, body["allowedWithWarning"])
		assert.Equal(t, tc.warned, metadata["allowedWithWarning"])
		assert.Equal(t, "strict", metadata["enforcementMode"])
	}
}

// The admin list of verifications carries the label's flag and the mode.
func TestListPendingVerifications_CarriesWarningAndMode(t *testing.T) {
	event := &domain.VerificationEvent{ID: uuid.New(), Status: domain.VerificationEventStatusSuccess, CreatedAt: time.Now(),
		AllowedWithWarning: true, EnforcementMode: domain.EnforcementModeMonitoring,
		Metadata: map[string]interface{}{"displayStatus": "auto-approved"}}
	handler := NewVerificationHandlerWithInterfaces(&MockAgentServiceForVerificationImpl{}, &MockAuditServiceForVerificationImpl{},
		&MockAlertServiceForVerificationImpl{}, &MockVerificationEventServiceForVerificationImpl{
			SearchVerificationsFunc: func(context.Context, uuid.UUID, domain.VerificationQueryParams) ([]*domain.VerificationEvent, int, *domain.VerificationStatusCounts, error) {
				return []*domain.VerificationEvent{event}, 1, nil, nil
			},
		}, &MockOrganizationRepositoryerImpl{})
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		c.Locals("organization_id", uuid.New())
		return handler.ListPendingVerifications(c)
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/?status=approved", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	var body struct {
		Verifications []map[string]interface{} `json:"verifications"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Len(t, body.Verifications, 1)
	assert.Equal(t, true, body.Verifications[0]["allowedWithWarning"])
	assert.Equal(t, "monitoring", body.Verifications[0]["enforcementMode"])
	assert.Equal(t, "auto-approved", body.Verifications[0]["status"])
}

// One action let through with a violation has two rows in the timeline, its
// verification event and the violation; the warning count counts it once.
func TestAnalyticsHandler_GetAgentActivity_CountsAWarningOnce(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	agentID, now := uuid.New().String(), time.Now()
	mock.ExpectQuery(`WITH unified_activities AS`).WillReturnRows(
		sqlmock.NewRows([]string{"id", "agent_id", "agent_name", "action", "status", "timestamp", "details", "trust_score", "enforcement_mode"}).
			AddRow("1", agentID, "travel-agent", "Allowed with a warning", "warning", now, "", 0.8, "monitoring").
			AddRow("2", agentID, "travel-agent", "Capability violation detected", "failure", now, "", 0.8, "").
			AddRow("3", agentID, "travel-agent", "Verification passed", "success", now, "", 0.8, "monitoring"))
	mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

	handler := &AnalyticsHandler{db: db}
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		c.Locals("organization_id", uuid.New())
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
	require.Len(t, body.Activities, 3)
	assert.Equal(t, "monitoring", body.Activities[0]["enforcementMode"])
	assert.Equal(t, 1.0, body.Summary["warningCount"])
	assert.Equal(t, 1.0, body.Summary["successCount"])
	assert.Equal(t, 1.0, body.Summary["failureCount"])
	assert.InDelta(t, 66.7, body.Summary["successRate"], 0.1)
}
