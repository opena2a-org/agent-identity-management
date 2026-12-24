package application

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// An agent that holds only flights:search asks for flights:book. In monitoring
// mode the action is let through and the reason says it was a warning; in
// strict mode it is denied. The alert names the missing permission and the
// mode, and no incident.
func TestAgentService_VerifyCapability_MissingPermission_WarningAndAlertText(t *testing.T) {
	cases := []struct {
		name    string
		mode    domain.EnforcementMode
		allowed bool
		outcome string
		inForce string
	}{
		{"monitoring", domain.EnforcementModeMonitoring, true, "enforcement: ALLOWED with a warning", "Enforcement mode: MONITORING"},
		{"strict", domain.EnforcementModeStrict, false, "enforcement: BLOCKED", "Enforcement mode: STRICT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCapabilityCheckFixture(t, tc.mode, "flights:search")

			allowed, reason, _, err := f.service.VerifyCapability(context.Background(), f.agent.ID, "flights:book", "trip", nil, "")
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, allowed)
			assert.Equal(t, tc.allowed, IsAllowedWithWarning(reason), reason)

			alerts := f.withKey(CapabilityViolationDedupeKey(f.agent.ID, "flights:book", "trip"))
			require.Len(t, alerts, 1)
			assertMissingPermissionAlert(t, alerts[0], "flights:book")
			assert.Contains(t, alerts[0].Description, tc.outcome)
			assert.Contains(t, alerts[0].Description, tc.inForce)
		})
	}
}

func TestAgentService_VerifyCapability_NoGrantsMonitoring_IsAllowedWithWarning(t *testing.T) {
	f := newCapabilityCheckFixture(t, domain.EnforcementModeMonitoring)

	allowed, reason, _, err := f.service.VerifyCapability(context.Background(), f.agent.ID, "flights:book", "trip", nil, "")
	require.NoError(t, err)
	assert.True(t, allowed)
	assert.True(t, IsAllowedWithWarning(reason), reason)

	alerts := f.withKey(UnregisteredCapabilityDedupeKey(f.agent.ID, "flights:book", "trip"))
	require.Len(t, alerts, 1)
	assertMissingPermissionAlert(t, alerts[0], "flights:book")
}

func TestAgentService_VerifyCapability_UnverifiedAgentMonitoring_IsAllowedWithWarning(t *testing.T) {
	allowed, reason, _ := pendingAgentVerification(t, domain.EnforcementModeMonitoring)
	assert.True(t, allowed)
	assert.True(t, IsAllowedWithWarning(reason), reason)

	allowed, reason, _ = pendingAgentVerification(t, domain.EnforcementModeStrict)
	assert.False(t, allowed)
	assert.False(t, IsAllowedWithWarning(reason), reason)
}

func assertMissingPermissionAlert(t *testing.T, alert *domain.Alert, permission string) {
	t.Helper()
	assert.Contains(t, alert.Description, "Missing permission: '"+permission+"'")
	for _, incident := range []string{"CVE-", "EchoLeak"} {
		assert.NotContains(t, alert.Title+" "+alert.Description, incident)
	}
}

// Each policy evaluated after the capability check can let an action through
// with a violation: in monitoring mode whatever its action, and in strict mode
// when its action is to alert or to log. Its alert states what happened.
func TestAgentService_VerifyCapability_PolicyLetsActionThrough_IsAllowedWithWarning(t *testing.T) {
	policyRules := map[domain.PolicyType]map[string]interface{}{
		domain.PolicyTypeTrustScoreLow:      {TrustThresholdRuleKey: 0.95},
		domain.PolicyTypeDataExfiltration:   {"patterns": []interface{}{"flights"}},
		domain.PolicyTypeUnusualActivity:    {"api_rate_threshold": float64(5)},
		domain.PolicyTypeConfigDrift:        {"check_capability_changes": true, "baseline_capabilities": []interface{}{"flights:cancel"}},
		domain.PolicyTypeUnauthorizedAccess: {"check_time_restrictions": true, "allowed_days": []interface{}{"no day"}},
	}
	outcomes := []struct {
		mode    domain.EnforcementMode
		action  domain.EnforcementAction
		allowed bool
		alerts  bool
	}{
		{domain.EnforcementModeMonitoring, domain.EnforcementBlockAndAlert, true, true},
		{domain.EnforcementModeMonitoring, domain.EnforcementAlertOnly, true, true},
		{domain.EnforcementModeStrict, domain.EnforcementAlertOnly, true, true},
		{domain.EnforcementModeStrict, domain.EnforcementAllow, true, false},
		{domain.EnforcementModeStrict, domain.EnforcementBlockAndAlert, false, true},
	}
	for policyType, rules := range policyRules {
		for _, o := range outcomes {
			t.Run(string(policyType)+"/"+string(o.mode)+"/"+string(o.action), func(t *testing.T) {
				f := newPolicyFixture(t, o.mode, &domain.SecurityPolicy{
					Name: "the policy", PolicyType: policyType, IsEnabled: true, AppliesTo: "all",
					EnforcementAction: o.action, Rules: rules,
				})

				allowed, reason, _, err := f.service.VerifyCapability(context.Background(), f.agent.ID, "flights:search", "trip", nil, "")
				require.NoError(t, err)
				assert.Equal(t, o.allowed, allowed, reason)
				assert.Equal(t, o.allowed, IsAllowedWithWarning(reason), reason)
				assert.Contains(t, reason, "the policy")

				if !o.alerts {
					assert.Empty(t, f.alerts.alerts)
					return
				}
				require.Len(t, f.alerts.alerts, 1)
				want := "Enforcement: BLOCKED"
				if o.allowed {
					want = "Enforcement: ALLOWED with a warning"
				}
				assert.Contains(t, f.alerts.alerts[0].Description, want)
				assert.Equal(t, !o.allowed, f.alerts.alerts[0].Metadata["isBlocked"])
			})
		}
	}
}

func TestAgentService_VerifyCapability_CleanActionIsNotAWarning(t *testing.T) {
	for _, mode := range []domain.EnforcementMode{domain.EnforcementModeMonitoring, domain.EnforcementModeStrict} {
		f := newPolicyFixture(t, mode, nil)
		allowed, reason, _, err := f.service.VerifyCapability(context.Background(), f.agent.ID, "flights:search", "trip", nil, "")
		require.NoError(t, err)
		assert.True(t, allowed)
		assert.False(t, IsAllowedWithWarning(reason), reason)
		assert.Empty(t, f.alerts.alerts)
	}
}

// busyAgentAudits is the audit log of an agent past its first ten actions that
// ran the requested one six times in the window.
type busyAgentAudits struct{ domain.AuditLogRepository }

func (busyAgentAudits) GetRecentActionsByAgent(uuid.UUID, int) ([]*domain.AuditLog, error) {
	actions := make([]*domain.AuditLog, 11)
	for i := range actions {
		actions[i] = &domain.AuditLog{ID: uuid.New()}
	}
	return actions, nil
}

func (busyAgentAudits) CountActionsByAgentInTimeWindow(uuid.UUID, domain.AuditAction, int) (int, error) {
	return 6, nil
}

// newPolicyFixture is newCapabilityCheckFixture for an agent that holds
// flights:search, in an organization whose only policy is the given one, with
// enough recorded activity for the unusual activity check to run.
func newPolicyFixture(t *testing.T, mode domain.EnforcementMode, policy *domain.SecurityPolicy) *capabilityCheckFixture {
	t.Helper()
	f := newCapabilityCheckFixture(t, mode, "flights:search")
	f.agent.CreatedAt = time.Now().Add(-48 * time.Hour)
	f.agent.CapabilityViolationCount = 1 // makes the trust score evaluable
	f.capabilities.On("GetCapabilityDefinition", mock.Anything, mock.Anything, mock.Anything).Return(nil, sql.ErrNoRows)

	policies := new(AgentServiceMockSecurityPolicyRepository)
	if policy != nil {
		policies.On("GetByType", f.agent.OrganizationID, policy.PolicyType).Return([]*domain.SecurityPolicy{policy}, nil)
	}
	policies.On("GetByType", f.agent.OrganizationID, mock.Anything).Return([]*domain.SecurityPolicy{}, nil)
	f.service.policyService.policyRepo = policies
	f.service.policyService.SetCapabilityRepository(f.capabilities)

	f.service.policyService.auditLogRepo = busyAgentAudits{}
	return f
}

// The server's own decision sets the flag and the mode. An event that records
// what the agent reported takes neither from the agent's metadata.
func TestLogVerificationEvent_WarningIsReadOnlyFromTheServersDecision(t *testing.T) {
	metadata := map[string]interface{}{"allowedWithWarning": true, "enforcementMode": "monitoring"}
	for _, source := range []domain.VerificationEventSource{domain.VerificationEventSourceService, domain.VerificationEventSourceAgentReported} {
		agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New()}
		agents := new(MockAgentRepository)
		agents.On("GetByID", agent.ID).Return(agent, nil)
		events := new(SharedMockVerificationEventRepository)
		events.On("Create", mock.Anything).Return(nil)

		event, err := NewVerificationEventService(events, agents, nil).LogVerificationEvent(context.Background(), source,
			agent.OrganizationID, agent.ID, domain.VerificationProtocolA2A, domain.VerificationTypeCapability,
			domain.VerificationEventStatusSuccess, 0, domain.InitiatorTypeAgent, nil, metadata)
		require.NoError(t, err)
		served := source == domain.VerificationEventSourceService
		assert.Equal(t, served, event.AllowedWithWarning)
		assert.Equal(t, served, event.EnforcementMode == domain.EnforcementModeMonitoring)
	}
}
