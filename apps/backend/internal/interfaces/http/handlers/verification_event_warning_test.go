package handlers

import (
	"context"
	"database/sql"
	"encoding/base64"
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

// grantRouteStore is a verified agent that holds granted (nothing when it is
// empty), on an organization in the given mode with no security policy of its
// own, and the real AgentService and SecurityPolicyService over them: the
// service's whole path for a capability the agent holds no grant for runs,
// with its violation record, its alert and its trust score write.
func newGrantRouteStore(mode domain.EnforcementMode, granted string) (*statusRouteStore, *application.AgentService) {
	orgID := uuid.New()
	store := &statusRouteStore{
		agent: &domain.Agent{ID: uuid.New(), OrganizationID: orgID, Name: "flights-agent", DisplayName: "Flights Agent",
			Status: domain.AgentStatusVerified, TrustScore: 0.9},
		org:     &domain.Organization{ID: orgID, EnforcementMode: mode},
		granted: granted,
	}
	alerts := grantRouteAlertRepo{statusRouteAlertRepo{store: store}}
	service := application.NewAgentService(grantRouteAgentRepo{statusRouteAgentRepo{store: store}}, nil, grantRouteTrustScoreRepo{}, nil, alerts,
		application.NewSecurityPolicyService(grantRoutePolicyRepo{}, alerts, nil),
		grantRouteCapabilityRepo{statusRouteCapabilityRepo{store: store}}, nil, nil, nil, statusRouteOrgRepo{store: store}, nil)
	return store, service
}

type grantRouteAgentRepo struct{ statusRouteAgentRepo }

func (grantRouteAgentRepo) UpdateTrustScore(uuid.UUID, float64) error { return nil }

type grantRouteTrustScoreRepo struct{ domain.TrustScoreRepository }

func (grantRouteTrustScoreRepo) UpdateScore(uuid.UUID, float64) error { return nil }

type grantRoutePolicyRepo struct {
	domain.SecurityPolicyRepository
}

func (grantRoutePolicyRepo) GetByType(uuid.UUID, domain.PolicyType) ([]*domain.SecurityPolicy, error) {
	return nil, nil
}

type grantRouteCapabilityRepo struct{ statusRouteCapabilityRepo }

func (grantRouteCapabilityRepo) GetCapabilityDefinition(string, string, *uuid.UUID) (*domain.CapabilityDefinition, error) {
	return nil, sql.ErrNoRows
}

type grantRouteAlertRepo struct{ statusRouteAlertRepo }

func (r grantRouteAlertRepo) CreateCoalesced(*domain.Alert, time.Time, time.Time) (bool, error) {
	r.store.alerts++
	return true, nil
}

func (grantRouteAlertRepo) GetByOrganization(uuid.UUID, int, int) ([]*domain.Alert, error) {
	return nil, nil
}

// The fault as it was reported: an agent that holds only flights:search asks
// for flights:book. In monitoring mode the action is let through and a
// capability violation is recorded that is not blocked; the route's
// verification event says it was allowed with a warning. In strict mode the
// same request is denied and its event carries no warning. An agent with no
// granted capability at all is recorded the same way, and an agent that holds
// what it asks for is recorded without the warning.
func TestVerifyCapabilityRoute_AnAgentWithoutTheGrantLetThroughIsRecordedWithAWarning(t *testing.T) {
	const held, asked = "flights:search", "flights:book"
	for _, tc := range []struct {
		name       string
		mode       domain.EnforcementMode
		granted    string
		asks       string
		answer     int
		warned     bool
		violations int
	}{
		{"monitoring mode lets through a capability the agent does not hold", domain.EnforcementModeMonitoring, held, asked, fiber.StatusOK, true, 1},
		{"strict mode denies it", domain.EnforcementModeStrict, held, asked, fiber.StatusForbidden, false, 1},
		{"monitoring mode lets through an agent with no granted capability", domain.EnforcementModeMonitoring, "", asked, fiber.StatusOK, true, 1},
		{"strict mode denies the agent with no granted capability", domain.EnforcementModeStrict, "", asked, fiber.StatusForbidden, false, 1},
		{"a capability the agent holds, in monitoring mode", domain.EnforcementModeMonitoring, held, held, fiber.StatusOK, false, 0},
		{"a capability the agent holds, in strict mode", domain.EnforcementModeStrict, held, held, fiber.StatusOK, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, service := newGrantRouteStore(tc.mode, tc.granted)
			answer, warned := verifyCapabilityEvent(t, store, service, tc.asks)
			require.Equal(t, tc.answer, answer)
			assert.Equal(t, tc.warned, warned, "the event's warning flag")
			assert.Equal(t, tc.violations, store.violations, "capability violations recorded")
		})
	}
}

// The same fault on the route the SDK asks, over the real engine and the real
// AgentService: POST /api/v1/sdk-api/verifications answers auto-approved with
// allowedWithWarning, and its event holds the flag and the mode monitoring.
// After the switch to strict the same request is denied, and its event holds
// no flag and the mode strict.
func TestCreateVerification_AnAgentWithoutTheGrantLetThroughIsRecordedWithAWarning(t *testing.T) {
	const held, asked = "flights:search", "flights:book"
	for _, tc := range []struct {
		name    string
		mode    domain.EnforcementMode
		granted string
		asks    string
		code    int
		answer  string
		warned  bool
	}{
		{"monitoring mode lets through a capability the agent does not hold", domain.EnforcementModeMonitoring, held, asked, fiber.StatusCreated, "auto-approved", true},
		{"strict mode denies it", domain.EnforcementModeStrict, held, asked, fiber.StatusForbidden, "denied", false},
		{"monitoring mode lets through an agent with no granted capability", domain.EnforcementModeMonitoring, "", asked, fiber.StatusCreated, "auto-approved", true},
		{"strict mode denies the agent with no granted capability", domain.EnforcementModeStrict, "", asked, fiber.StatusForbidden, "denied", false},
		{"a capability the agent holds, in monitoring mode", domain.EnforcementModeMonitoring, held, held, fiber.StatusCreated, "auto-approved", false},
		{"a capability the agent holds, in strict mode", domain.EnforcementModeStrict, held, held, fiber.StatusCreated, "approved", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv := mustKeypair(t)
			store, service := newGrantRouteStore(tc.mode, tc.granted)
			key := base64.StdEncoding.EncodeToString(pub)
			store.agent.PublicKey = &key
			fa := newFGAVerificationApp(t, store.agent, fgaVerificationCase{mode: tc.mode, service: service})

			code, body := fa.post(t, store.agent, pub, priv, tc.asks, map[string]interface{}{"note": "plain"})
			require.Equal(t, tc.code, code, body)
			assert.Equal(t, tc.answer, body["status"])
			assert.Equal(t, tc.warned, body["allowedWithWarning"], "the route's answer")

			require.Len(t, fa.events, 1)
			event := fa.events[0]
			assert.Equal(t, tc.warned, event.AllowedWithWarning, "the event's warning flag")
			require.NotNil(t, event.EnforcementMode)
			assert.Equal(t, tc.mode, *event.EnforcementMode)
			if tc.answer == "denied" {
				require.NotNil(t, event.Result)
				assert.Equal(t, domain.VerificationResultDenied, *event.Result)
			}
		})
	}
}

// The route reads the agent's grants a second time after the decision. An
// approval whose second read finds no grant for the capability is recorded
// with the warning even when the decision named no rule; a denied or pending
// request whose second read finds none is recorded without it.
func TestCreateVerification_AnApprovalWithoutTheGrantAtTheSecondReadIsRecordedWithAWarning(t *testing.T) {
	plain := map[string]interface{}{"note": "plain"}
	jit := map[string]interface{}{"jit_access": true}
	for _, tc := range []struct {
		name    string
		app     fgaVerificationCase
		context map[string]interface{}
		answer  string
		warned  bool
	}{
		{"approved in strict mode, and the grant is gone", fgaVerificationCase{mode: domain.EnforcementModeStrict, allowed: true, reason: fgaAllowReason, lacksGrant: true},
			plain, "approved", true},
		{"auto-approved in monitoring mode, and the grant is gone", fgaVerificationCase{mode: domain.EnforcementModeMonitoring, allowed: true, reason: fgaAllowReason, lacksGrant: true},
			plain, "auto-approved", true},
		{"approved, and the grant is held", fgaVerificationCase{mode: domain.EnforcementModeStrict, allowed: true, reason: fgaAllowReason},
			plain, "approved", false},
		{"denied without the grant", fgaVerificationCase{mode: domain.EnforcementModeStrict, reason: "refused", lacksGrant: true},
			plain, "denied", false},
		{"pending without the grant", fgaVerificationCase{mode: domain.EnforcementModeStrict, reason: "refused", lacksGrant: true},
			jit, "pending", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv := mustKeypair(t)
			agent := refusalAgent(domain.AgentStatusVerified, pub)
			fa := newFGAVerificationApp(t, agent, tc.app)
			_, body := fa.post(t, agent, pub, priv, "db:read", tc.context)
			require.Equal(t, tc.answer, body["status"], body)
			assert.Equal(t, tc.warned, body["allowedWithWarning"], "the route's answer")
			require.Len(t, fa.events, 1)
			assert.Equal(t, tc.warned, fa.events[0].AllowedWithWarning, "the event's warning flag")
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
