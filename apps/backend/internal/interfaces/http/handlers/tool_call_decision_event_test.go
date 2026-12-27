package handlers

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	sdklog "go.opentelemetry.io/otel/sdk/log"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// Each route that decides an agent's tool call emits one tool call decision
// event carrying the answer the route gave, and none with the setting off.

// toolCallMarker is planted wherever a request can carry an argument.
const toolCallMarker = "planted-marker-7f3a"

type toolCallEvents struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (e *toolCallEvents) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range records {
		if r.EventName() != "" {
			e.records = append(e.records, r.Clone())
		}
	}
	return nil
}
func (e *toolCallEvents) Shutdown(context.Context) error   { return nil }
func (e *toolCallEvents) ForceFlush(context.Context) error { return nil }

func recordToolCallEvents(t *testing.T, on bool) *toolCallEvents {
	t.Helper()
	events := &toolCallEvents{}
	previous := global.GetLoggerProvider()
	global.SetLoggerProvider(sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(events))))
	telemetry.SetToolCallDecisionEvents(on)
	t.Cleanup(func() {
		telemetry.SetToolCallDecisionEvents(false)
		global.SetLoggerProvider(previous)
	})
	return events
}

// only returns the attributes of the one event emitted, after checking that
// it has the table's name and that the marker is nowhere in it.
func (e *toolCallEvents) only(t *testing.T) map[string]string {
	t.Helper()
	require.Len(t, e.records, 1, "one event per decision")
	record := e.records[0]
	assert.Equal(t, telemetry.ToolCallDecisionNames.Event.Name, record.EventName())
	assert.NotContains(t, record.Body().String(), toolCallMarker)
	attrs := map[string]string{}
	record.WalkAttributes(func(kv otellog.KeyValue) bool {
		attrs[kv.Key] = kv.Value.String()
		assert.NotContains(t, kv.Key+kv.Value.String(), toolCallMarker)
		return true
	})
	return attrs
}

func toolCallAttributes(decision telemetry.ToolCallDecisionName, rule, tool, capability string, agentID uuid.UUID) map[string]string {
	names := telemetry.ToolCallDecisionNames
	attrs := map[string]string{
		names.Decision.Name: decision.Name, names.Rule.Name: rule, names.ToolName.Name: tool,
		names.Capability.Name: capability, names.AgentID.Name: domain.BuildAgentDID(agentID),
	}
	if tool == "" {
		delete(attrs, names.ToolName.Name)
	}
	return attrs
}

func TestToolCallDecision_TheAuthorizeRoute(t *testing.T) {
	names := telemetry.ToolCallDecisionNames
	for _, tc := range []struct {
		name       string
		status     domain.AgentStatus
		mode       domain.EnforcementMode
		capability string
		decision   telemetry.ToolCallDecisionName
		rule, tool string
	}{
		{"allowed", domain.AgentStatusVerified, domain.EnforcementModeStrict, "db:read", names.Allow, telemetry.RuleCapabilityGrant, "db:read"},
		{"denied, a registered tool", domain.AgentStatusVerified, domain.EnforcementModeStrict, "db:write", names.Deny, telemetry.RuleCapabilityGrant, "db:write"},
		{"denied by status", domain.AgentStatusPending, domain.EnforcementModeStrict, "db:read", names.Deny, telemetry.RuleAgentStatus, "db:read"},
		{"monitored", domain.AgentStatusPending, domain.EnforcementModeMonitoring, "db:read", names.Monitored, telemetry.RuleAgentStatus, "db:read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, service := newStatusRouteStore(tc.status, tc.mode, "db:read")
			store.agent.Capabilities = []string{"db:read", "db:write"}
			events := recordToolCallEvents(t, true)
			status, _, _ := postAuthorize(t, store, service, tc.capability)
			require.Equal(t, fiber.StatusOK, status)
			assert.Equal(t, toolCallAttributes(tc.decision, tc.rule, tc.tool, tc.capability, store.agent.ID), events.only(t))
		})
	}

	t.Run("a decision that failed is none", func(t *testing.T) {
		store, service := newStatusRouteStore(domain.AgentStatusPending, domain.EnforcementModeMonitoring, "db:read")
		store.org, store.orgErr = nil, errors.New("unreadable")
		events := recordToolCallEvents(t, true)
		status, _, _ := postAuthorize(t, store, service, "db:read")
		assert.Equal(t, fiber.StatusInternalServerError, status)
		assert.Empty(t, events.records)
	})

	t.Run("off", func(t *testing.T) {
		store, service := newStatusRouteStore(domain.AgentStatusVerified, domain.EnforcementModeStrict, "db:read")
		events := recordToolCallEvents(t, false)
		_, _, _ = postAuthorize(t, store, service, "db:read")
		assert.Empty(t, events.records)
	})
}

func TestToolCallDecision_TheVerifyCapabilityRoute(t *testing.T) {
	names := telemetry.ToolCallDecisionNames
	for _, tc := range []struct {
		name     string
		status   domain.AgentStatus
		mode     domain.EnforcementMode
		decision telemetry.ToolCallDecisionName
		answer   int
	}{
		{"denied", domain.AgentStatusPending, domain.EnforcementModeStrict, names.Deny, fiber.StatusForbidden},
		{"monitored", domain.AgentStatusPending, domain.EnforcementModeMonitoring, names.Monitored, fiber.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, service := newStatusRouteStore(tc.status, tc.mode, "db:read")
			events := recordToolCallEvents(t, true)
			status, _ := postVerifyCapability(t, store, service, "db:read")
			require.Equal(t, tc.answer, status)
			assert.Equal(t, toolCallAttributes(tc.decision, telemetry.RuleAgentStatus, "db:read", "db:read", store.agent.ID), events.only(t))
		})
	}

	// The metadata and the resource are the call's arguments.
	t.Run("allowed, and no argument is in the event", func(t *testing.T) {
		agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Status: domain.AgentStatusVerified}
		svc := &MockAgentServiceImpl{}
		svc.GetAgentFunc = func(context.Context, uuid.UUID) (*domain.Agent, error) { return agent, nil }
		svc.VerifyCapabilityFunc = func(context.Context, uuid.UUID, string, string, map[string]interface{}, string) (bool, string, uuid.UUID, error) {
			return true, "allowed for " + toolCallMarker, uuid.New(), nil
		}
		handler := NewAgentHandlerWithInterfaces(svc, &MockMCPServiceImpl{}, &MockAuditServiceImpl{}, &MockAPIKeyServiceImpl{}, nil,
			&MockAlertServiceImpl{}, &MockVerificationEventServiceImpl{}, &MockCapabilityServiceImpl{}, &MockTagServiceImpl{}, nil, &MockMCPAttestationServiceImpl{})
		app := createTestAppWithAuth(handler, agent.OrganizationID, uuid.New())
		app.Post("/agents/:id/verify-capability", handler.VerifyCapability)
		events := recordToolCallEvents(t, true)
		_, code, _ := postJSON(t, app, "/agents/"+agent.ID.String()+"/verify-capability",
			map[string]interface{}{"capability": "db:read", "resource": toolCallMarker, "metadata": map[string]string{"argument": toolCallMarker}})
		require.Equal(t, fiber.StatusOK, code)
		assert.Equal(t, toolCallAttributes(names.Allow, telemetry.RuleCapabilityGrant, "", "db:read", agent.ID), events.only(t),
			"a service that looks up no registered name leaves the tool's name out")
	})
}

func TestToolCallDecision_TheVerificationRoute(t *testing.T) {
	names := telemetry.ToolCallDecisionNames
	const capability = "db:read"
	readOnly := func(a *domain.Agent) *sqlmock.Rows { return storedPolicy(a, capability, "{read}", "{}") }
	deleting := map[string]interface{}{"action": "delete", "argument": toolCallMarker, "attributes": []string{toolCallMarker}}
	plain := map[string]interface{}{"argument": toolCallMarker, "nested": map[string]interface{}{"password": toolCallMarker}}
	jit := map[string]interface{}{"jit_access": true, "argument": toolCallMarker}
	refusal := "refused, " + toolCallMarker
	for _, tc := range []struct {
		name     string
		app      fgaVerificationCase
		policy   func(*domain.Agent) *sqlmock.Rows
		context  map[string]interface{}
		answer   string
		decision telemetry.ToolCallDecisionName
		rule     string
	}{
		{name: "allowed", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, allowed: true, reason: fgaAllowReason},
			context: plain, answer: "approved", decision: names.Allow, rule: telemetry.RuleCapabilityGrant},
		{name: "denied at step 1", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, reason: refusal},
			context: plain, answer: "denied", decision: names.Deny, rule: telemetry.RuleCapabilityCheck},
		{name: "denied by the stored policy", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, allowed: true, reason: fgaAllowReason}, policy: readOnly,
			context: deleting, answer: "denied", decision: names.Deny, rule: "attribute_check"},
		{name: "the stored policy's denial let through in monitoring mode", app: fgaVerificationCase{mode: domain.EnforcementModeMonitoring, allowed: true, reason: fgaAllowReason}, policy: readOnly,
			context: deleting, answer: "auto-approved", decision: names.Monitored, rule: "attribute_check"},
		{name: "an admin is asked", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, reason: refusal},
			context: jit, answer: "pending", decision: names.Pending, rule: telemetry.RuleCapabilityCheck},
		{name: "denied because the policy could not be read", app: fgaVerificationCase{mode: domain.EnforcementModeStrict, policyErr: errors.New(toolCallMarker)},
			context: plain, answer: "denied", decision: names.Deny, rule: telemetry.RuleDecisionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv := mustKeypair(t)
			agent := refusalAgent(domain.AgentStatusVerified, pub)
			if tc.policy != nil {
				tc.app.policy = tc.policy(agent)
			}
			fa := newFGAVerificationApp(t, agent, tc.app)
			events := recordToolCallEvents(t, true)
			_, body := fa.post(t, agent, pub, priv, capability, tc.context)
			got, _ := body["status"].(string)
			require.Equal(t, tc.answer, got, body)
			assert.Equal(t, toolCallAttributes(tc.decision, tc.rule, "", capability, agent.ID), events.only(t))

			parent, _, _ := fa.spanTree(t)
			assert.Equal(t, parent.SpanContext().TraceID(), events.records[0].TraceID(), "the event is in the decision's trace")
			assert.Equal(t, parent.SpanContext().SpanID(), events.records[0].SpanID(), "and beside its fga.authorize span")
		})
	}
}

// A suspended agent is refused before the engine is asked, on both bodies.
func TestToolCallDecision_AStatusRefusalOnTheVerificationRoute(t *testing.T) {
	names := telemetry.ToolCallDecisionNames

	t.Run("the plain body", func(t *testing.T) {
		pub, priv := mustKeypair(t)
		agent := refusalAgent(domain.AgentStatusSuspended, pub)
		fa := newFGAVerificationApp(t, agent, fgaVerificationCase{mode: domain.EnforcementModeMonitoring, allowed: true})
		events := recordToolCallEvents(t, true)
		code, _ := fa.post(t, agent, pub, priv, "db:read", map[string]interface{}{"argument": toolCallMarker})
		require.Equal(t, fiber.StatusForbidden, code)
		assert.Equal(t, toolCallAttributes(names.Deny, telemetry.RuleAgentStatus, "", "db:read", agent.ID), events.only(t))
	})

	t.Run("a signed statement", func(t *testing.T) {
		sa := newStatementRefusalApp(t, domain.AgentStatusSuspended, domain.EnforcementModeStrict, nil, nil)
		events := recordToolCallEvents(t, true)
		code, _ := sa.post(t, sdkVerificationsPath, sa.signer.statement(sa.signer.payload(t, `,"context":{"argument":"`+toolCallMarker+`"}`)))
		require.Equal(t, fiber.StatusUnauthorized, code)
		attrs := events.only(t)
		assert.Equal(t, names.Deny.Name, attrs[names.Decision.Name])
		assert.Equal(t, telemetry.RuleAgentStatus, attrs[names.Rule.Name])
		assert.Equal(t, domain.BuildAgentDID(sa.agent.ID), attrs[names.AgentID.Name])
	})
}

// An argument put where the capability belongs is not exported either.
func TestToolCallDecision_AnArgumentInTheCapabilityIsNotExported(t *testing.T) {
	store, service := newStatusRouteStore(domain.AgentStatusVerified, domain.EnforcementModeStrict, "db:read")
	events := recordToolCallEvents(t, true)
	status, _, _ := postAuthorize(t, store, service, "mail:ada@example.com?token="+toolCallMarker)
	require.Equal(t, fiber.StatusOK, status)
	attrs := events.only(t)
	assert.Equal(t, telemetry.ToolCallDecisionNames.Deny.Name, attrs[telemetry.ToolCallDecisionNames.Decision.Name])
	assert.NotContains(t, attrs, telemetry.ToolCallDecisionNames.Capability.Name)
}
