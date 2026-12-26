package application

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Step 1 on the authorize route is the agent's status and then its grants. The
// capabilities an agent names at first registration are granted at once in
// both enforcement modes; what keeps a pending agent from an ALLOW in strict
// mode is its status, on this route as on the verification routes.

// registeredAgentEngine registers an agent through CreateAgent with one
// capability on an organization in the given mode and returns an engine with
// no stored policies over the same service, so a decision is step 1 alone.
// The agent is not verified. Alert, violation and trust score writes are
// recorded by the mocks.
func registeredAgentEngine(t *testing.T, mode domain.EnforcementMode, capability string) (
	*FGAEngine, *AgentService, *domain.Agent, *MockAgentRepository, *MockCapabilityRepository, *MockAlertRepository,
) {
	t.Helper()
	service, mockAgentRepo, mockCapabilityRepo, orgID := buildFirstRegisterTestRig(t, mode)
	mockAlertRepo := new(MockAlertRepository)
	service.alertRepo = mockAlertRepo

	var grants []*domain.AgentCapability
	mockCapabilityRepo.On("CreateCapability", mock.AnythingOfType("*domain.AgentCapability")).
		Run(func(args mock.Arguments) { grants = append(grants, args.Get(0).(*domain.AgentCapability)) }).
		Return(nil)

	agent, err := service.CreateAgent(context.Background(), &CreateAgentRequest{
		Name:         "status-check-agent",
		DisplayName:  "Status Check Agent",
		Description:  "registered with one capability",
		AgentType:    domain.AgentTypeAI,
		Version:      "1.0.0",
		PublicKey:    "ET+TaPuDNVsfrj49F9/pFuiKKmG5NfMml4c3zbT+0MY=",
		Capabilities: []string{capability},
	}, orgID, uuid.New(), nil, nil, "")
	require.NoError(t, err)
	require.Equal(t, domain.AgentStatusPending, agent.Status, "a registered agent starts pending")
	require.Len(t, grants, 1, "the capability named at registration is granted at once")

	mockAgentRepo.On("GetByID", agent.ID).Return(agent, nil)
	mockAgentRepo.On("UpdateTrustScore", mock.Anything, mock.Anything).Return(nil)
	mockCapabilityRepo.On("GetActiveCapabilitiesByAgentID", agent.ID).Return(grants, nil)
	mockCapabilityRepo.On("CreateViolation", mock.AnythingOfType("*domain.CapabilityViolation")).Return(nil)
	mockAlertRepo.On("Create", mock.AnythingOfType("*domain.Alert")).Return(nil)

	engine := NewFGAEngine(nil, service, slog.Default())
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return engine, service, agent, mockAgentRepo, mockCapabilityRepo, mockAlertRepo
}

func TestAuthorize_StrictMode_ARegisteredAgentIsAnsweredOnlyOnceVerified(t *testing.T) {
	engine, service, agent, mockAgentRepo, mockCapabilityRepo, mockAlertRepo :=
		registeredAgentEngine(t, domain.EnforcementModeStrict, "flight:search")
	req := &FGARequest{AgentID: agent.ID, Capability: "flight:search"}

	agentWrites := len(mockAgentRepo.Calls)
	result, err := engine.Authorize(context.Background(), req)
	require.NoError(t, err)
	assert.False(t, result.Allowed)
	assert.Equal(t, "DENY", result.Outcome)
	assert.Equal(t, "capability_check", result.DeniedBy)
	assert.Equal(t, unverifiedAgentStrictDenial, result.DeniedReason)
	assert.Equal(t, []string{"capability_check"}, result.StepsTriggered)

	// The denial is an answer and nothing else.
	mockCapabilityRepo.AssertNotCalled(t, "CreateViolation", mock.Anything)
	mockAlertRepo.AssertNotCalled(t, "Create", mock.Anything)
	mockAgentRepo.AssertNotCalled(t, "UpdateTrustScore", mock.Anything, mock.Anything)
	for _, call := range mockAgentRepo.Calls[agentWrites:] {
		assert.Equal(t, "GetByID", call.Method, "the decision reads the agent and writes nothing to it")
	}

	require.NoError(t, service.VerifyAgent(context.Background(), agent.ID))
	require.Equal(t, domain.AgentStatusVerified, agent.Status)

	result, err = engine.Authorize(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, result.Allowed)
	assert.Equal(t, "ALLOW", result.Outcome)
	assert.Empty(t, result.DeniedBy)
}

func TestAuthorize_MonitoringMode_ARegisteredPendingAgentIsAnsweredFromItsGrants(t *testing.T) {
	engine, _, agent, _, mockCapabilityRepo, mockAlertRepo :=
		registeredAgentEngine(t, domain.EnforcementModeMonitoring, "flight:search")

	held, err := engine.Authorize(context.Background(), &FGARequest{AgentID: agent.ID, Capability: "flight:search"})
	require.NoError(t, err)
	assert.Equal(t, "ALLOW", held.Outcome)

	notHeld, err := engine.Authorize(context.Background(), &FGARequest{AgentID: agent.ID, Capability: "flight:book"})
	require.NoError(t, err)
	assert.Equal(t, "DENY", notHeld.Outcome)
	assert.Equal(t, "capability_check", notHeld.DeniedBy)
	assert.Equal(t, capabilityDeniedReason, notHeld.DeniedReason)

	// Once suspended, the same agent is refused for the capability it holds.
	agent.Status = domain.AgentStatusSuspended
	suspended, err := engine.Authorize(context.Background(), &FGARequest{AgentID: agent.ID, Capability: "flight:search"})
	require.NoError(t, err)
	assert.Equal(t, "DENY", suspended.Outcome)
	assert.Equal(t, "capability_check", suspended.DeniedBy)
	assert.Equal(t, domain.AgentStatusDeniedMessage(domain.AgentStatusSuspended), suspended.DeniedReason)

	mockCapabilityRepo.AssertNotCalled(t, "CreateViolation", mock.Anything)
	mockAlertRepo.AssertNotCalled(t, "Create", mock.Anything)
}

// decisionStatusRepos are an agent and an organization repository over one
// agent and one mode, with errors to answer in their place.
type decisionStatusAgentRepo struct {
	domain.AgentRepository
	agent *domain.Agent
	err   error
}

func (r *decisionStatusAgentRepo) GetByID(uuid.UUID) (*domain.Agent, error) { return r.agent, r.err }

type decisionStatusOrgRepo struct {
	domain.OrganizationRepository
	org   *domain.Organization
	err   error
	reads int
}

func (r *decisionStatusOrgRepo) GetByID(uuid.UUID) (*domain.Organization, error) {
	r.reads++
	return r.org, r.err
}

func TestDecisionPermitted_FollowsTheAgentsStatusAndTheMode(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     domain.AgentStatus
		mode       domain.EnforcementMode
		permitted  bool
		reason     string
		modeIsRead bool
	}{
		{name: "verified, strict", status: domain.AgentStatusVerified, mode: domain.EnforcementModeStrict, permitted: true},
		{name: "verified, monitoring", status: domain.AgentStatusVerified, mode: domain.EnforcementModeMonitoring, permitted: true},
		{name: "pending, monitoring", status: domain.AgentStatusPending, mode: domain.EnforcementModeMonitoring, permitted: true, modeIsRead: true},
		{name: "pending, strict", status: domain.AgentStatusPending, mode: domain.EnforcementModeStrict, reason: unverifiedAgentStrictDenial, modeIsRead: true},
		{name: "pending, an empty mode", status: domain.AgentStatusPending, mode: "", reason: unverifiedAgentStrictDenial, modeIsRead: true},
		{name: "pending, an unknown mode", status: domain.AgentStatusPending, mode: "audit", reason: unverifiedAgentStrictDenial, modeIsRead: true},
		{name: "suspended, monitoring", status: domain.AgentStatusSuspended, mode: domain.EnforcementModeMonitoring,
			reason: domain.AgentStatusDeniedMessage(domain.AgentStatusSuspended)},
		{name: "suspended, strict", status: domain.AgentStatusSuspended, mode: domain.EnforcementModeStrict,
			reason: domain.AgentStatusDeniedMessage(domain.AgentStatusSuspended)},
		{name: "revoked, monitoring", status: domain.AgentStatusRevoked, mode: domain.EnforcementModeMonitoring,
			reason: domain.AgentStatusDeniedMessage(domain.AgentStatusRevoked)},
		{name: "revoked, strict", status: domain.AgentStatusRevoked, mode: domain.EnforcementModeStrict,
			reason: domain.AgentStatusDeniedMessage(domain.AgentStatusRevoked)},
		{name: "an empty status", status: "", mode: domain.EnforcementModeMonitoring, reason: domain.AgentStatusDeniedMessage("")},
		{name: "an unknown status", status: "archived", mode: domain.EnforcementModeMonitoring,
			reason: domain.AgentStatusDeniedMessage("archived")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Status: tc.status}
			orgRepo := &decisionStatusOrgRepo{org: &domain.Organization{ID: agent.OrganizationID, EnforcementMode: tc.mode}}
			// Only the two reads are wired: a write would be a nil dereference.
			service := &AgentService{agentRepo: &decisionStatusAgentRepo{agent: agent}, orgRepo: orgRepo}

			permitted, reason, err := service.DecisionPermitted(context.Background(), agent.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.permitted, permitted)
			assert.Equal(t, tc.reason, reason)
			if tc.modeIsRead {
				assert.Equal(t, 1, orgRepo.reads)
			} else {
				assert.Zero(t, orgRepo.reads, "the mode is read only for a pending agent")
			}
		})
	}
}

func TestDecisionPermitted_AFailedReadIsAnErrorAndNeverPermitted(t *testing.T) {
	pending := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Status: domain.AgentStatusPending}
	readErr := errors.New("connection refused")

	for name, service := range map[string]*AgentService{
		"the agent cannot be read": {
			agentRepo: &decisionStatusAgentRepo{err: readErr},
			orgRepo:   &decisionStatusOrgRepo{org: &domain.Organization{EnforcementMode: domain.EnforcementModeMonitoring}},
		},
		"the agent is not stored": {
			agentRepo: &decisionStatusAgentRepo{},
			orgRepo:   &decisionStatusOrgRepo{org: &domain.Organization{EnforcementMode: domain.EnforcementModeMonitoring}},
		},
		"the mode cannot be read": {
			agentRepo: &decisionStatusAgentRepo{agent: pending},
			orgRepo:   &decisionStatusOrgRepo{err: readErr},
		},
		"the organization is not stored": {
			agentRepo: &decisionStatusAgentRepo{agent: pending},
			orgRepo:   &decisionStatusOrgRepo{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			permitted, _, err := service.DecisionPermitted(context.Background(), pending.ID)
			require.Error(t, err)
			assert.False(t, permitted)
		})
	}
}

// The status read comes from where VerifyCapability reads, so a status the
// primary holds is the one applied when the service is given its own reads.
func TestDecisionPermitted_ReadsWhereVerifyCapabilityReads(t *testing.T) {
	id, orgID := uuid.New(), uuid.New()
	service := &AgentService{
		agentRepo: &decisionStatusAgentRepo{agent: &domain.Agent{ID: id, OrganizationID: orgID, Status: domain.AgentStatusVerified}},
		orgRepo:   &decisionStatusOrgRepo{org: &domain.Organization{EnforcementMode: domain.EnforcementModeMonitoring}},
	}
	service.SetVerifyReads(&ReplicaVerifyReads{
		Primary: VerifyReads{
			Agent:        &decisionStatusAgentRepo{agent: &domain.Agent{ID: id, OrganizationID: orgID, Status: domain.AgentStatusRevoked}},
			Capability:   &aim08CapabilityRepo{capability: "files:read"},
			Organization: &decisionStatusOrgRepo{org: &domain.Organization{EnforcementMode: domain.EnforcementModeMonitoring}},
		},
		Fence: func(context.Context) bool { return false },
	})

	permitted, reason, err := service.DecisionPermitted(context.Background(), id)
	require.NoError(t, err)
	assert.False(t, permitted)
	assert.Equal(t, domain.AgentStatusDeniedMessage(domain.AgentStatusRevoked), reason)
}
