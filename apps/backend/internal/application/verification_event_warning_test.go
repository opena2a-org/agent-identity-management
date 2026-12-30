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
