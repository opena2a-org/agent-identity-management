package handlers

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The decision routes answer only for an agent whose status permits it: the
// authorize route over the real engine and service, and the verify-capability
// route over the real service.

const agentNotVerifiedDenial = "Agent not verified - all actions denied"

// statusRouteStore is the agent, its organization and its grants, and a count
// of every violation and alert the service writes.
type statusRouteStore struct {
	agent      *domain.Agent
	org        *domain.Organization
	orgErr     error
	granted    string
	violations int
	alerts     int
}

type statusRouteAgentRepo struct {
	domain.AgentRepository
	store *statusRouteStore
}

func (r statusRouteAgentRepo) GetByID(uuid.UUID) (*domain.Agent, error) { return r.store.agent, nil }

// UpdateLastActive is the verify-capability handler's own bookkeeping after
// every decision, allowed or denied.
func (r statusRouteAgentRepo) UpdateLastActive(context.Context, uuid.UUID) error { return nil }

type statusRouteOrgRepo struct {
	domain.OrganizationRepository
	store *statusRouteStore
}

func (r statusRouteOrgRepo) GetByID(uuid.UUID) (*domain.Organization, error) {
	return r.store.org, r.store.orgErr
}

type statusRouteCapabilityRepo struct {
	domain.CapabilityRepository
	store *statusRouteStore
}

func (r statusRouteCapabilityRepo) GetActiveCapabilitiesByAgentID(agentID uuid.UUID) ([]*domain.AgentCapability, error) {
	if r.store.granted == "" {
		return nil, nil
	}
	return []*domain.AgentCapability{{ID: uuid.New(), AgentID: agentID, CapabilityType: r.store.granted}}, nil
}

func (r statusRouteCapabilityRepo) CreateViolation(*domain.CapabilityViolation) error {
	r.store.violations++
	return nil
}

type statusRouteAlertRepo struct {
	domain.AlertRepository
	store *statusRouteStore
}

func (r statusRouteAlertRepo) Create(*domain.Alert) error {
	r.store.alerts++
	return nil
}

// newStatusRouteStore is an agent in the given status that holds granted, on
// an organization in the given mode, and the service over them.
func newStatusRouteStore(status domain.AgentStatus, mode domain.EnforcementMode, granted string) (*statusRouteStore, *application.AgentService) {
	orgID := uuid.New()
	store := &statusRouteStore{
		agent:   &domain.Agent{ID: uuid.New(), OrganizationID: orgID, Name: "status-agent", DisplayName: "Status Agent", Status: status},
		org:     &domain.Organization{ID: orgID, EnforcementMode: mode},
		granted: granted,
	}
	service := application.NewAgentService(statusRouteAgentRepo{store: store}, nil, nil, nil, statusRouteAlertRepo{store: store}, nil,
		statusRouteCapabilityRepo{store: store}, nil, nil, nil, statusRouteOrgRepo{store: store}, nil)
	return store, service
}

// postAuthorize asks the authorize route, over the real engine with no stored
// policies, for capability, as a user of the agent's organization.
func postAuthorize(t *testing.T, store *statusRouteStore, service *application.AgentService, capability string) (int, application.FGAResult, string) {
	t.Helper()
	engine := application.NewFGAEngine(nil, service, slog.Default())
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	app := newAuthorizeTestApp(NewAuthorizeHandler(engine, statusRouteAgentRepo{store: store}), store.agent.OrganizationID)

	req := httptest.NewRequest("POST", "/api/v1/agents/"+store.agent.ID.String()+"/authorize",
		strings.NewReader(`{"capability":"`+capability+`"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var got application.FGAResult
	require.NoError(t, json.Unmarshal(raw, &got), string(raw))
	return resp.StatusCode, got, string(raw)
}

func TestAuthorize_AnswersOnlyForAnAgentWhoseStatusPermitsIt(t *testing.T) {
	const held, notHeld = "db:read", "db:write"
	const noCapability = "Agent does not have the requested capability"
	for _, tc := range []struct {
		name       string
		status     domain.AgentStatus
		mode       domain.EnforcementMode
		capability string
		outcome    string
		reason     string
	}{
		{name: "strict: a pending agent holding the grant", status: domain.AgentStatusPending, mode: domain.EnforcementModeStrict,
			capability: held, outcome: "DENY", reason: agentNotVerifiedDenial},
		{name: "strict: a verified agent holding the grant", status: domain.AgentStatusVerified, mode: domain.EnforcementModeStrict,
			capability: held, outcome: "ALLOW"},
		{name: "strict: a verified agent not holding it", status: domain.AgentStatusVerified, mode: domain.EnforcementModeStrict,
			capability: notHeld, outcome: "DENY", reason: noCapability},
		{name: "monitoring: a verified agent holding the grant", status: domain.AgentStatusVerified, mode: domain.EnforcementModeMonitoring,
			capability: held, outcome: "ALLOW"},
		{name: "monitoring: a pending agent holding the grant", status: domain.AgentStatusPending, mode: domain.EnforcementModeMonitoring,
			capability: held, outcome: "ALLOW"},
		{name: "monitoring: a pending agent not holding it", status: domain.AgentStatusPending, mode: domain.EnforcementModeMonitoring,
			capability: notHeld, outcome: "DENY", reason: noCapability},
		{name: "a mode that is neither: a pending agent holding the grant", status: domain.AgentStatusPending, mode: "audit",
			capability: held, outcome: "DENY", reason: agentNotVerifiedDenial},
		{name: "strict: a suspended agent holding the grant", status: domain.AgentStatusSuspended, mode: domain.EnforcementModeStrict,
			capability: held, outcome: "DENY", reason: domain.AgentStatusDeniedMessage(domain.AgentStatusSuspended)},
		{name: "monitoring: a suspended agent holding the grant", status: domain.AgentStatusSuspended, mode: domain.EnforcementModeMonitoring,
			capability: held, outcome: "DENY", reason: domain.AgentStatusDeniedMessage(domain.AgentStatusSuspended)},
		{name: "strict: a revoked agent holding the grant", status: domain.AgentStatusRevoked, mode: domain.EnforcementModeStrict,
			capability: held, outcome: "DENY", reason: domain.AgentStatusDeniedMessage(domain.AgentStatusRevoked)},
		{name: "monitoring: a revoked agent holding the grant", status: domain.AgentStatusRevoked, mode: domain.EnforcementModeMonitoring,
			capability: held, outcome: "DENY", reason: domain.AgentStatusDeniedMessage(domain.AgentStatusRevoked)},
		{name: "monitoring: a status that is not a known value", status: "archived", mode: domain.EnforcementModeMonitoring,
			capability: held, outcome: "DENY", reason: domain.AgentStatusDeniedMessage("archived")},
		{name: "monitoring: an empty status", status: "", mode: domain.EnforcementModeMonitoring,
			capability: held, outcome: "DENY", reason: domain.AgentStatusDeniedMessage("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, service := newStatusRouteStore(tc.status, tc.mode, held)
			status, got, raw := postAuthorize(t, store, service, tc.capability)

			assert.Equal(t, fiber.StatusOK, status, raw)
			assert.Equal(t, tc.outcome, got.Outcome)
			assert.Equal(t, tc.outcome == "ALLOW", got.Allowed)
			assert.Equal(t, tc.reason, got.DeniedReason)
			if tc.outcome == "DENY" {
				assert.Equal(t, "capability_check", got.DeniedBy)
				assert.Equal(t, []string{"capability_check"}, got.StepsTriggered)
			}
			assert.Zero(t, store.violations, "the route writes no violation record")
			assert.Zero(t, store.alerts, "the route raises no alert")
		})
	}
}

// A pending agent's answer needs its organization's mode. When the mode
// cannot be read the route answers 500 with its fixed reason: not ALLOW, and
// not the driver's words.
func TestAuthorize_AnUnreadableEnforcementModeAnswersAFixedReason(t *testing.T) {
	store, service := newStatusRouteStore(domain.AgentStatusPending, domain.EnforcementModeMonitoring, "db:read")
	readErr := driverError("organizations")
	store.org, store.orgErr = nil, readErr

	status, got, raw := postAuthorize(t, store, service, "db:read")

	assert.Equal(t, fiber.StatusInternalServerError, status)
	assert.Equal(t, "ERROR", got.Outcome)
	assert.False(t, got.Allowed)
	assert.Equal(t, authorizeEngineErrorReason, got.DeniedReason)
	assert.Contains(t, got.DeniedReason, "enforcement mode")
	assertCarriesNoDriverText(t, raw, readErr, "organizations")
	assert.Zero(t, store.violations)
	assert.Zero(t, store.alerts)
}

// postVerifyCapability asks the verify-capability route, over the real
// service, for capability, as a user of the agent's organization.
func postVerifyCapability(t *testing.T, store *statusRouteStore, service *application.AgentService, capability string) (int, map[string]interface{}) {
	t.Helper()
	handler := NewAgentHandlerWithInterfaces(
		service,
		&MockMCPServiceImpl{},
		&MockAuditServiceImpl{},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		statusRouteOrgRepo{store: store},
		&MockMCPAttestationServiceImpl{},
	)
	app := createTestAppWithAuth(handler, store.agent.OrganizationID, uuid.New())
	app.Post("/agents/:id/verify-capability", handler.VerifyCapability)

	req := httptest.NewRequest("POST", "/agents/"+store.agent.ID.String()+"/verify-capability",
		strings.NewReader(`{"capability":"`+capability+`"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var got map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &got), string(raw))
	return resp.StatusCode, got
}

// The verify-capability route follows the same rule: an agent whose status
// does not permit authentication is denied in monitoring mode as in strict
// mode, and the denial writes no violation record and raises no alert. A
// pending agent keeps monitoring mode's answer, and its record and alert.
func TestAgentHandler_VerifyCapability_AStatusThatDoesNotPermitAuthIsDeniedInBothModes(t *testing.T) {
	for _, mode := range []domain.EnforcementMode{domain.EnforcementModeMonitoring, domain.EnforcementModeStrict} {
		for _, agentStatus := range []domain.AgentStatus{domain.AgentStatusSuspended, domain.AgentStatusRevoked, "archived"} {
			t.Run(string(mode)+": "+string(agentStatus), func(t *testing.T) {
				store, service := newStatusRouteStore(agentStatus, mode, "db:read")
				status, got := postVerifyCapability(t, store, service, "db:read")

				assert.Equal(t, fiber.StatusForbidden, status)
				assert.Equal(t, false, got["allowed"])
				assert.Equal(t, domain.AgentStatusDeniedMessage(agentStatus), got["reason"])
				assert.Zero(t, store.violations)
				assert.Zero(t, store.alerts)
			})
		}
	}

	t.Run("monitoring: a pending agent is still allowed and recorded", func(t *testing.T) {
		store, service := newStatusRouteStore(domain.AgentStatusPending, domain.EnforcementModeMonitoring, "db:read")
		status, got := postVerifyCapability(t, store, service, "db:read")

		assert.Equal(t, fiber.StatusOK, status)
		assert.Equal(t, true, got["allowed"])
		assert.Equal(t, 1, store.violations)
		assert.Equal(t, 1, store.alerts)
	})

	t.Run("strict: a pending agent is still denied as not verified", func(t *testing.T) {
		store, service := newStatusRouteStore(domain.AgentStatusPending, domain.EnforcementModeStrict, "db:read")
		status, got := postVerifyCapability(t, store, service, "db:read")

		assert.Equal(t, fiber.StatusForbidden, status)
		assert.Equal(t, agentNotVerifiedDenial, got["reason"])
		assert.Zero(t, store.violations)
		assert.Zero(t, store.alerts)
	})
}
