package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// violationStore is the store a replay or a penalty test runs VerifyCapability
// against: one agent row with a stored score, the violation records written
// for it, and the organization whose enforcement mode the test sets per event.
type violationStore struct {
	service  *AgentService
	agent    *domain.Agent
	org      *domain.Organization
	capRepo  *MockCapabilityRepository
	agents   *MockAgentRepository
	stored   float64   // the score in the agent row
	writes   []float64 // every score written to the agent row, in order
	recorded []*domain.CapabilityViolation
}

// newViolationStore builds the store for an agent with the given status and
// stored score that holds the granted capability types. failScoreWrite makes
// every write of the score to the agent row fail.
func newViolationStore(t *testing.T, status domain.AgentStatus, score float64, granted []string, failScoreWrite bool) *violationStore {
	t.Helper()

	mockAgentRepo := new(MockAgentRepository)
	mockTrustCalc := new(AgentServiceMockTrustScoreCalculator)
	mockTrustScoreRepo := new(AgentServiceMockTrustScoreRepository)
	mockAlertRepo := new(MockAlertRepository)
	mockCapabilityRepo := new(MockCapabilityRepository)
	mockPolicyRepo := new(AgentServiceMockSecurityPolicyRepository)
	mockOrgRepo := new(MockOrganizationRepository)

	agent := &domain.Agent{
		ID:             uuid.New(),
		OrganizationID: uuid.New(),
		Name:           "replay-agent",
		DisplayName:    "replay-agent",
		Status:         status,
		TrustScore:     score,
		CreatedAt:      time.Now().Add(-time.Hour),
		UpdatedAt:      time.Now(),
	}
	org := &domain.Organization{ID: agent.OrganizationID, EnforcementMode: domain.EnforcementModeStrict}

	policyService := NewSecurityPolicyService(mockPolicyRepo, mockAlertRepo, nil)
	policyService.SetAgentRepository(mockAgentRepo)

	store := &violationStore{
		service: &AgentService{
			agentRepo:      nil, // set below: the store that reports what a write changed
			trustCalc:      mockTrustCalc,
			trustScoreRepo: mockTrustScoreRepo,
			alertRepo:      mockAlertRepo,
			policyService:  policyService,
			capabilityRepo: mockCapabilityRepo,
			orgRepo:        mockOrgRepo,
		},
		agent:   agent,
		org:     org,
		capRepo: mockCapabilityRepo,
		agents:  mockAgentRepo,
		stored:  score,
	}

	store.service.agentRepo = changeReportingAgentRepo{AgentRepository: mockAgentRepo, stored: &store.stored}

	capabilities := make([]*domain.AgentCapability, 0, len(granted))
	for _, capabilityType := range granted {
		capabilities = append(capabilities, &domain.AgentCapability{ID: uuid.New(), AgentID: agent.ID, CapabilityType: capabilityType})
	}

	mockAgentRepo.On("GetByID", agent.ID).Return(agent, nil)
	mockCapabilityRepo.On("GetActiveCapabilitiesByAgentID", agent.ID).Return(capabilities, nil)
	mockCapabilityRepo.On("GetCapabilityDefinition", mock.Anything, mock.Anything, &agent.OrganizationID).
		Return(definitionWithMinimum("db:read", "low"), nil)
	mockOrgRepo.On("GetByID", agent.OrganizationID).Return(org, nil)
	mockPolicyRepo.On("GetByType", agent.OrganizationID, mock.Anything).Return([]*domain.SecurityPolicy{}, nil)
	mockAlertRepo.On("Create", mock.AnythingOfType("*domain.Alert")).Return(nil)
	mockAlertRepo.On("CreateCoalesced", mock.AnythingOfType("*domain.Alert"),
		mock.AnythingOfType("time.Time"), mock.AnythingOfType("time.Time")).Return(true, nil)
	mockAlertRepo.On("GetByOrganization", agent.OrganizationID, 50, 0).Return([]*domain.Alert{}, nil)
	mockCapabilityRepo.On("CreateViolation", mock.AnythingOfType("*domain.CapabilityViolation")).
		Run(func(args mock.Arguments) {
			violation := args.Get(0).(*domain.CapabilityViolation)
			violation.ID = uuid.New()
			store.recorded = append(store.recorded, violation)
		}).
		Return(nil)

	if failScoreWrite {
		mockAgentRepo.On("UpdateTrustScore", agent.ID, mock.AnythingOfType("float64")).Return(assert.AnError)
	} else {
		mockAgentRepo.On("UpdateTrustScore", agent.ID, mock.AnythingOfType("float64")).
			Run(func(args mock.Arguments) {
				store.stored = args.Get(1).(float64)
				store.writes = append(store.writes, store.stored)
			}).
			Return(nil)
	}
	mockTrustScoreRepo.On("UpdateScore", agent.ID, mock.AnythingOfType("float64")).Return(nil)
	// The suspension a low score brings writes the agent row's status.
	mockAgentRepo.On("Update", mock.AnythingOfType("*domain.Agent")).Return(nil)

	return store
}

// changeReportingAgentRepo is an agent store that reports what a write of
// the score changed, as the PostgreSQL repository does: the stored score
// before the write and after it. The write itself is the wrapped store's
// UpdateTrustScore, which keeps *stored.
type changeReportingAgentRepo struct {
	domain.AgentRepository
	stored *float64
}

func (r changeReportingAgentRepo) UpdateTrustScoreReturningChange(id uuid.UUID, newScore float64) (float64, float64, error) {
	before := *r.stored
	if err := r.AgentRepository.UpdateTrustScore(id, newScore); err != nil {
		return 0, 0, err
	}
	return before, *r.stored, nil
}

// verify runs one VerifyCapability call for the store's agent with the
// organization in the given mode.
func (s *violationStore) verify(t *testing.T, ctx context.Context, mode domain.EnforcementMode, capability string) bool {
	t.Helper()
	s.org.EnforcementMode = mode
	allowed, _, _, err := s.service.VerifyCapability(ctx, s.agent.ID, capability, "", nil, "")
	require.NoError(t, err)
	return allowed
}

type replayEvent struct {
	mode       domain.EnforcementMode
	capability string
	wantStored float64 // the stored score after the event
}

// The stored score after each of a fixed list of verification events. The
// expected values were taken from the service before a violation record
// carried a cause and an applied penalty; recording those two must move no
// score, so every value here stays what it was.
func TestViolationReplay_StoredScoresAreUnchanged(t *testing.T) {
	strict, monitoring := domain.EnforcementModeStrict, domain.EnforcementModeMonitoring

	t.Run("verified agent holding db:read", func(t *testing.T) {
		events := []replayEvent{
			{strict, "db:read", 0.82},
			{strict, "db:write", 0.72},
			{monitoring, "db:write", 0.67},
			{strict, "file:delete", 0.57},
			{monitoring, "db:read", 0.57},
			{monitoring, "api:call", 0.52},
			{strict, "system:admin", 0.42},
			{strict, "db:read", 0.42},
		}
		store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)
		for i, event := range events {
			store.verify(t, context.Background(), event.mode, event.capability)
			t.Logf("event %d (%s, %s): stored %.4f", i, event.mode, event.capability, store.stored)
			assert.InDeltaf(t, event.wantStored, store.stored, 1e-9, "event %d (%s, %s)", i, event.mode, event.capability)
		}
	})

	t.Run("verified agent holding nothing", func(t *testing.T) {
		events := []replayEvent{
			{strict, "db:write", 0.82},
			{monitoring, "db:write", 0.82},
			{strict, "file:delete", 0.82},
		}
		store := newViolationStore(t, domain.AgentStatusVerified, 0.82, nil, false)
		for i, event := range events {
			store.verify(t, context.Background(), event.mode, event.capability)
			t.Logf("event %d (%s, %s): stored %.4f", i, event.mode, event.capability, store.stored)
			assert.InDeltaf(t, event.wantStored, store.stored, 1e-9, "event %d (%s, %s)", i, event.mode, event.capability)
		}
		assert.Empty(t, store.writes, "no event of an agent with no grants writes a score")
	})

	t.Run("pending agent in monitoring mode", func(t *testing.T) {
		store := newViolationStore(t, domain.AgentStatusPending, 0.50, []string{"db:read"}, false)
		store.verify(t, context.Background(), monitoring, "db:write")
		store.verify(t, context.Background(), monitoring, "db:read")
		assert.InDelta(t, 0.50, store.stored, 1e-9)
		assert.Empty(t, store.writes, "no event of a pending agent writes a score")
	})

	t.Run("a deduction stops at zero", func(t *testing.T) {
		store := newViolationStore(t, domain.AgentStatusVerified, 0.04, []string{"db:read"}, false)
		store.verify(t, context.Background(), monitoring, "db:write")
		t.Logf("stored %.4f", store.stored)
		assert.InDelta(t, 0.0, store.stored, 1e-9)
	})
}
