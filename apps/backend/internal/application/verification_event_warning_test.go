package application

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// Both ways the service writes an event hand the warning flag, and the mode
// when the caller names one, to the repository.
func TestVerificationEventService_HandsTheWarningFlagAndTheModeToTheRepository(t *testing.T) {
	orgID, agentID := uuid.New(), uuid.New()
	agent := &domain.Agent{ID: agentID, OrganizationID: orgID, DisplayName: "Test Agent", Status: domain.AgentStatusVerified}
	monitoring := domain.EnforcementModeMonitoring

	newService := func(stored **domain.VerificationEvent) *VerificationEventService {
		events, agents := new(MockEventRepoForService), new(MockAgentRepoForVerification)
		agents.On("GetByID", agentID).Return(agent, nil)
		events.On("Create", mock.AnythingOfType("*domain.VerificationEvent")).
			Run(func(args mock.Arguments) { *stored = args.Get(0).(*domain.VerificationEvent) }).Return(nil)
		return NewVerificationEventService(events, agents, nil)
	}

	t.Run("CreateVerificationEvent", func(t *testing.T) {
		var stored *domain.VerificationEvent
		_, err := newService(&stored).CreateVerificationEvent(context.Background(), domain.VerificationEventSourceService,
			&CreateVerificationEventRequest{
				OrganizationID: orgID, AgentID: agentID, Status: domain.VerificationEventStatusSuccess,
				AllowedWithWarning: true, EnforcementMode: &monitoring,
			})
		require.NoError(t, err)
		assert.True(t, stored.AllowedWithWarning)
		require.NotNil(t, stored.EnforcementMode)
		assert.Equal(t, domain.EnforcementModeMonitoring, *stored.EnforcementMode)
	})

	t.Run("LogVerificationEvent", func(t *testing.T) {
		for _, warned := range []bool{true, false} {
			var stored *domain.VerificationEvent
			_, err := newService(&stored).LogVerificationEvent(context.Background(), domain.VerificationEventSourceService,
				orgID, agentID, domain.VerificationProtocolMCP, domain.VerificationTypeCapability,
				domain.VerificationEventStatusSuccess, 5, domain.InitiatorTypeAgent, nil, nil,
				LetThroughWithWarning(warned))
			require.NoError(t, err)
			assert.Equal(t, warned, stored.AllowedWithWarning)
			assert.Nil(t, stored.EnforcementMode, "the insert takes the organization's mode")
		}

		var stored *domain.VerificationEvent
		_, err := newService(&stored).LogVerificationEvent(context.Background(), domain.VerificationEventSourceService,
			orgID, agentID, domain.VerificationProtocolMCP, domain.VerificationTypeCapability,
			domain.VerificationEventStatusSuccess, 5, domain.InitiatorTypeAgent, nil, nil)
		require.NoError(t, err)
		assert.False(t, stored.AllowedWithWarning, "an event logged with no mark carries no warning")
	})
}

// VerifyCapability fills the MonitoredCall of its context when it lets a call
// through although a rule objected, with the decision event off, and leaves it
// empty on a clean allow and on a refusal. The path of an agent that is not
// yet verified is driven through the route, in the handlers' tests.
func TestVerifyCapability_FillsTheMonitoredCallWithTheEventOff(t *testing.T) {
	strict, monitoring := domain.EnforcementModeStrict, domain.EnforcementModeMonitoring
	minimum := map[string]*domain.CapabilityDefinition{"file:delete": definitionWithMinimum("file:delete", domain.RiskLevelHigh)}
	for _, tc := range []struct {
		name       string
		mode       domain.EnforcementMode
		score      float64
		grants     []string
		definition map[string]*domain.CapabilityDefinition
		change     func(*domain.Agent)
		allowed    bool
		rule       string
	}{
		{name: "granted", mode: monitoring, score: 0.9, grants: []string{"file:delete"}, allowed: true},
		{name: "below the capability's minimum in monitoring mode", mode: monitoring, score: 0.4, grants: []string{"file:*"}, definition: minimum,
			allowed: true, rule: telemetry.RuleCapabilityTrustThreshold},
		{name: "below it in strict mode", mode: strict, score: 0.4, grants: []string{"file:*"}, definition: minimum},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.False(t, telemetry.ToolCallDecisionEvents(), "the decision event is off in this test")
			service, agent, _ := newCapabilityThresholdService(t, tc.mode, tc.score, tc.grants, tc.definition)
			if tc.change != nil {
				tc.change(agent)
			}
			ctx, monitored := telemetry.WatchMonitoredCall(context.Background())
			allowed, _, _, err := service.VerifyCapability(ctx, agent.ID, "file:delete", "/tmp/report.csv", nil, "")
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, allowed)
			assert.Equal(t, tc.rule, monitored.Rule())
		})
	}
}

// withPolicies makes the service's policy repository answer rows for
// policyType and no policy of any other type.
func withPolicies(t *testing.T, service *AgentService, orgID uuid.UUID, policyType domain.PolicyType, rows ...*domain.SecurityPolicy) {
	t.Helper()
	repo, ok := service.policyService.policyRepo.(*AgentServiceMockSecurityPolicyRepository)
	require.True(t, ok)
	repo.ExpectedCalls = nil
	repo.On("GetByType", orgID, policyType).Return(rows, nil)
	repo.On("GetByType", orgID, mock.Anything).Return([]*domain.SecurityPolicy{}, nil)
}

// The fault as it was reported, in VerifyCapability: an agent that holds only
// flights:search asks for flights:book. Monitoring mode lets the call through
// against the grant rule, and so does a capability violation policy that only
// alerts, in strict mode; the MonitoredCall holds the rule, which the routes
// set the event's warning flag from. An agent with no granted capability is
// let through the same way. Strict mode refuses both and the MonitoredCall
// stays empty. Each records one capability violation, blocked only when the
// call is refused.
func TestVerifyCapability_AnAgentWithoutTheGrantLetThroughFillsTheMonitoredCall(t *testing.T) {
	strict, monitoring := domain.EnforcementModeStrict, domain.EnforcementModeMonitoring
	const held, asked = "flights:search", "flights:book"
	alertOnly := &domain.SecurityPolicy{Name: "Alert on a capability violation", PolicyType: domain.PolicyTypeCapabilityViolation,
		EnforcementAction: domain.EnforcementAlertOnly, AppliesTo: "all", IsEnabled: true}
	for _, tc := range []struct {
		name    string
		mode    domain.EnforcementMode
		grants  []string
		policy  *domain.SecurityPolicy
		allowed bool
		rule    string
	}{
		{name: "monitoring mode lets through a capability the agent does not hold", mode: monitoring, grants: []string{held},
			allowed: true, rule: telemetry.RuleCapabilityGrant},
		{name: "strict mode refuses it", mode: strict, grants: []string{held}},
		{name: "a policy that only alerts lets it through in strict mode", mode: strict, grants: []string{held}, policy: alertOnly,
			allowed: true, rule: telemetry.RuleCapabilityGrant},
		{name: "monitoring mode lets through an agent with no granted capability", mode: monitoring,
			allowed: true, rule: telemetry.RuleCapabilityGrant},
		{name: "strict mode refuses the agent with no granted capability", mode: strict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.False(t, telemetry.ToolCallDecisionEvents(), "the decision event is off in this test")
			f := newCapabilityCheckFixture(t, tc.mode, tc.grants...)
			if tc.policy != nil {
				withPolicies(t, f.service, f.agent.OrganizationID, domain.PolicyTypeCapabilityViolation, tc.policy)
			}
			ctx, monitored := telemetry.WatchMonitoredCall(context.Background())
			allowed, _, _, err := f.service.VerifyCapability(ctx, f.agent.ID, asked, "bookings", nil, "")
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, allowed)
			assert.Equal(t, tc.rule, monitored.Rule())

			var violations []*domain.CapabilityViolation
			for _, call := range f.capabilities.Calls {
				if call.Method == "CreateViolation" {
					violations = append(violations, call.Arguments.Get(0).(*domain.CapabilityViolation))
				}
			}
			require.Len(t, violations, 1)
			assert.Equal(t, asked, violations[0].AttemptedCapability)
			assert.Equal(t, !tc.allowed, violations[0].IsBlocked)
		})
	}
}

// A security policy that alerts and does not block an agent that holds the
// capability lets the call through against its rule: the MonitoredCall holds
// the policy's rule. A policy that blocks refuses the call in strict mode, and
// in monitoring mode its block is not applied and its alert lets the call
// through the same way.
func TestVerifyCapability_APolicyThatAlertsWithoutBlockingFillsTheMonitoredCall(t *testing.T) {
	strict, monitoring := domain.EnforcementModeStrict, domain.EnforcementModeMonitoring
	for _, tc := range []struct {
		name    string
		mode    domain.EnforcementMode
		action  domain.EnforcementAction
		allowed bool
		rule    string
	}{
		{"a policy that only alerts, in strict mode", strict, domain.EnforcementAlertOnly, true, telemetry.RuleTrustScorePolicy},
		{"a policy that blocks, in monitoring mode", monitoring, domain.EnforcementBlockAndAlert, true, telemetry.RuleTrustScorePolicy},
		{"a policy that blocks, in strict mode", strict, domain.EnforcementBlockAndAlert, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.False(t, telemetry.ToolCallDecisionEvents(), "the decision event is off in this test")
			service, agent, _ := newCapabilityThresholdService(t, tc.mode, 0.4, []string{"file:delete"}, nil)
			// One recorded violation makes the agent's score one the policy evaluates.
			agent.CapabilityViolationCount = 1
			withPolicies(t, service, agent.OrganizationID, domain.PolicyTypeTrustScoreLow, &domain.SecurityPolicy{
				Name: "Low trust score", PolicyType: domain.PolicyTypeTrustScoreLow, EnforcementAction: tc.action,
				AppliesTo: "all", IsEnabled: true, Rules: map[string]interface{}{TrustThresholdRuleKey: 0.5},
			})
			service.alertRepo.(*MockAlertRepository).On("Create", mock.AnythingOfType("*domain.Alert")).Return(nil)

			ctx, monitored := telemetry.WatchMonitoredCall(context.Background())
			allowed, _, _, err := service.VerifyCapability(ctx, agent.ID, "file:delete", "/tmp/report.csv", nil, "")
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, allowed)
			assert.Equal(t, tc.rule, monitored.Rule())
		})
	}
}
