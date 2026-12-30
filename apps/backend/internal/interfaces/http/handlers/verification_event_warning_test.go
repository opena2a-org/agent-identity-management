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

// An action that is let through although a rule objected to it is recorded on
// its verification event as allowed with a warning, by both routes that decide
// a capability. A denied or pending request, and an action no rule objected
// to, are recorded without it.

// verifyCapabilityEvent asks POST /agents/:id/verify-capability for capability
// over the real AgentService and returns the answer's status and the warning
// flag of the event the route recorded.
func verifyCapabilityEvent(t *testing.T, store *statusRouteStore, service *application.AgentService, capability string) (int, bool) {
	t.Helper()
	events := &MockVerificationEventServiceImpl{}
	handler := NewAgentHandlerWithInterfaces(service, &MockMCPServiceImpl{}, &MockAuditServiceImpl{}, &MockAPIKeyServiceImpl{}, nil,
		&MockAlertServiceImpl{}, events, &MockCapabilityServiceImpl{}, &MockTagServiceImpl{}, statusRouteOrgRepo{store: store}, &MockMCPAttestationServiceImpl{})
	app := createTestAppWithAuth(handler, store.agent.OrganizationID, uuid.New())
	app.Post("/agents/:id/verify-capability", handler.VerifyCapability)

	req := httptest.NewRequest("POST", "/agents/"+store.agent.ID.String()+"/verify-capability",
		strings.NewReader(`{"capability":"`+capability+`"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	recorded := &domain.VerificationEvent{}
	require.NotEmpty(t, events.LoggedMarks, "the route records an event and marks it")
	for _, mark := range events.LoggedMarks {
		mark(recorded)
	}
	return resp.StatusCode, recorded.AllowedWithWarning
}

func TestVerifyCapabilityRoute_AnActionLetThroughIsRecordedWithAWarning(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  domain.AgentStatus
		mode    domain.EnforcementMode
		granted string
		asks    string
		answer  int
		warned  bool
	}{
		{"monitoring mode lets an agent that is not yet verified through", domain.AgentStatusPending, domain.EnforcementModeMonitoring,
			"flights:book", "flights:book", fiber.StatusOK, true},
		{"strict mode denies the agent that is not yet verified", domain.AgentStatusPending, domain.EnforcementModeStrict,
			"flights:book", "flights:book", fiber.StatusForbidden, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, service := newStatusRouteStore(tc.status, tc.mode, tc.granted)
			answer, warned := verifyCapabilityEvent(t, store, service, tc.asks)
			require.Equal(t, tc.answer, answer)
			assert.Equal(t, tc.warned, warned)
		})
	}
}

func TestCreateVerification_TheEventCarriesTheWarningFlagAndTheModeApplied(t *testing.T) {
	const capability = "db:read"
	readOnly := func(a *domain.Agent) *sqlmock.Rows { return storedPolicy(a, capability, "{read}", "{}") }
	deleting := map[string]interface{}{"action": "delete"}
	plain := map[string]interface{}{"note": "plain"}
	jit := map[string]interface{}{"jit_access": true}
	for _, tc := range []struct {
		name    string
		app     fgaVerificationCase
		policy  func(*domain.Agent) *sqlmock.Rows
		context map[string]interface{}
		answer  string
		warned  bool
	}{
		{name: "a policy denial let through in monitoring mode", app: fgaVerificationCase{mode: domain.EnforcementModeMonitoring, allowed: true, reason: fgaAllowReason},
			policy: readOnly, context: deleting, answer: "auto-approved", warned: true},
		{name: "allowed in monitoring mode with no objection", app: fgaVerificationCase{mode: domain.EnforcementModeMonitoring, allowed: true, reason: fgaAllowReason},
			context: plain, answer: "auto-approved"},
		{name: "allowed in strict mode with no objection", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, allowed: true, reason: fgaAllowReason},
			context: plain, answer: "approved"},
		{name: "the same policy denial in strict mode", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, allowed: true, reason: fgaAllowReason},
			policy: readOnly, context: deleting, answer: "denied"},
		{name: "a refusal an admin is asked about", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, reason: "refused"},
			context: jit, answer: "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv := mustKeypair(t)
			agent := refusalAgent(domain.AgentStatusVerified, pub)
			if tc.policy != nil {
				tc.app.policy = tc.policy(agent)
			}
			fa := newFGAVerificationApp(t, agent, tc.app)
			_, body := fa.post(t, agent, pub, priv, capability, tc.context)
			got, _ := body["status"].(string)
			require.Equal(t, tc.answer, got, body)

			assert.Equal(t, tc.warned, body["allowedWithWarning"], "the route's answer")

			require.Len(t, fa.events, 1)
			event := fa.events[0]
			assert.Equal(t, tc.warned, event.AllowedWithWarning)
			require.NotNil(t, event.EnforcementMode)
			assert.Equal(t, tc.app.mode, *event.EnforcementMode)
		})
	}
}

func TestAllowedWithWarning_OnlyAnApprovalARuleObjectedTo(t *testing.T) {
	for status, want := range map[string]bool{"approved": true, "auto-approved": true, "denied": false, "pending": false, "": false} {
		assert.Equal(t, want, allowedWithWarning(status, true), status)
		assert.False(t, allowedWithWarning(status, false), status)
	}
}

// The reads that shape an event into an answer of their own give the flag too:
// the admin list gives the event's flag and mode, and the read of one
// verification gives the flag only on an answer that is approved.
func TestVerificationAnswers_GiveTheWarningFlagOfTheEvent(t *testing.T) {
	orgID, agentID := uuid.New(), uuid.New()
	verified, denied := domain.VerificationResultVerified, domain.VerificationResultDenied
	monitoring := domain.EnforcementModeMonitoring
	stored := func(status domain.VerificationEventStatus, result *domain.VerificationResult, warned bool, age time.Duration) *domain.VerificationEvent {
		return &domain.VerificationEvent{
			ID: uuid.New(), OrganizationID: orgID, AgentID: &agentID, Status: status, Result: result,
			CreatedAt: time.Now().Add(-age), AllowedWithWarning: warned, EnforcementMode: &monitoring,
		}
	}
	warnedEvent := stored(domain.VerificationEventStatusSuccess, &verified, true, time.Minute)
	deniedEvent := stored(domain.VerificationEventStatusFailed, &denied, false, time.Minute)
	// Approved with a warning, read after its 24 hours and before the expiry
	// is stored: the answer is expired, without the warning.
	lapsedEvent := stored(domain.VerificationEventStatusSuccess, &verified, true, 25*time.Hour)
	byID := map[uuid.UUID]*domain.VerificationEvent{warnedEvent.ID: warnedEvent, deniedEvent.ID: deniedEvent, lapsedEvent.ID: lapsedEvent}

	events := &MockVerificationEventServiceForVerificationImpl{
		GetVerificationEventFunc: func(_ context.Context, id uuid.UUID) (*domain.VerificationEvent, error) {
			return byID[id], nil
		},
		SearchVerificationsFunc: func(context.Context, uuid.UUID, domain.VerificationQueryParams) ([]*domain.VerificationEvent, int, *domain.VerificationStatusCounts, error) {
			return []*domain.VerificationEvent{warnedEvent, deniedEvent}, 2, &domain.VerificationStatusCounts{}, nil
		},
	}
	h := &VerificationHandler{
		agentServicer:             &MockAgentServiceForVerificationImpl{},
		auditServicer:             &MockAuditServiceForVerificationImpl{},
		alertServicer:             &MockAlertServiceForVerificationImpl{},
		verificationEventServicer: events,
		orgRepoInterface: &MockOrganizationRepositoryerImpl{GetByIDFunc: func(id uuid.UUID) (*domain.Organization, error) {
			return &domain.Organization{ID: id, EnforcementMode: domain.EnforcementModeMonitoring}, nil
		}},
	}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		c.Locals("user_id", uuid.New())
		return c.Next()
	})
	app.Get("/verifications/:id", h.GetVerification)
	app.Get("/admin/verifications/pending", h.ListPendingVerifications)

	get := func(path string) map[string]interface{} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, fiber.StatusOK, resp.StatusCode, path)
		var body map[string]interface{}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		return body
	}

	for _, tc := range []struct {
		event  *domain.VerificationEvent
		status string
		warned bool
	}{
		{warnedEvent, "approved", true},
		{deniedEvent, "denied", false},
		{lapsedEvent, "expired", false},
	} {
		body := get("/verifications/" + tc.event.ID.String())
		assert.Equal(t, tc.status, body["status"])
		assert.Equal(t, tc.warned, body["allowedWithWarning"], tc.status)
	}

	list := get("/admin/verifications/pending")
	rows, _ := list["verifications"].([]interface{})
	require.Len(t, rows, 2)
	for i, want := range []bool{true, false} {
		row := rows[i].(map[string]interface{})
		assert.Equal(t, want, row["allowedWithWarning"])
		assert.Equal(t, "monitoring", row["enforcementMode"])
	}
}
