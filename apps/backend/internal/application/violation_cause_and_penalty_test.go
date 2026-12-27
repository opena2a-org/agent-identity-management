package application

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// last returns the violation the store's last event recorded.
func (s *violationStore) last(t *testing.T) *domain.CapabilityViolation {
	t.Helper()
	require.NotEmpty(t, s.recorded, "the event recorded a violation")
	return s.recorded[len(s.recorded)-1]
}

// A violation recorded for a request that stated a cause carries it, as
// reported and unproven.
func TestViolation_StoredWithACause_ReturnsIt(t *testing.T) {
	store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)
	ctx, err := WithStatedViolationCause(context.Background(), domain.ViolationCauseToolResult, "tool call 3: search_documents")
	require.NoError(t, err)

	allowed := store.verify(t, ctx, domain.EnforcementModeStrict, "db:write")

	assert.False(t, allowed)
	assert.Equal(t, domain.ViolationCause{
		Kind:     domain.ViolationCauseToolResult,
		Ref:      "tool call 3: search_documents",
		Standing: domain.ViolationCauseUnproven,
	}, store.last(t).Cause)
}

// Every path that records a violation carries the stated cause: the refused
// request, the alerted one, the agent with no grants, the pending agent.
func TestViolation_EveryRecordingPathCarriesTheCause(t *testing.T) {
	strict, monitoring := domain.EnforcementModeStrict, domain.EnforcementModeMonitoring
	cases := []struct {
		name    string
		status  domain.AgentStatus
		granted []string
		mode    domain.EnforcementMode
	}{
		{"refused outside the grants", domain.AgentStatusVerified, []string{"db:read"}, strict},
		{"alerted outside the grants", domain.AgentStatusVerified, []string{"db:read"}, monitoring},
		{"refused with no grants", domain.AgentStatusVerified, nil, strict},
		{"alerted with no grants", domain.AgentStatusVerified, nil, monitoring},
		{"pending agent let through", domain.AgentStatusPending, []string{"db:read"}, monitoring},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newViolationStore(t, tc.status, 0.82, tc.granted, false)
			ctx, err := WithStatedViolationCause(context.Background(), domain.ViolationCauseReadContent, "message 42 in thread 7")
			require.NoError(t, err)

			store.verify(t, ctx, tc.mode, "db:write")

			cause := store.last(t).Cause
			assert.Equal(t, domain.ViolationCauseReadContent, cause.Kind)
			assert.Equal(t, "message 42 in thread 7", cause.Ref)
			assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing)
		})
	}
}

// A violation recorded for a request that stated no cause reads "not stated".
func TestViolation_StoredWithoutACause_ReadsNotStated(t *testing.T) {
	store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)

	store.verify(t, context.Background(), domain.EnforcementModeStrict, "db:write")

	violation := store.last(t)
	assert.False(t, violation.Cause.Stated())
	raw, err := violation.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"cause":{"kind":"not_stated"}`)

	// A blank cause states nothing.
	ctx, err := WithStatedViolationCause(context.Background(), "", "  ")
	require.NoError(t, err)
	store.verify(t, ctx, domain.EnforcementModeStrict, "db:write")
	assert.False(t, store.last(t).Cause.Stated())
}

// The address of a machine or a network is not a cause: the request is
// refused before any decision, and nothing is recorded with it.
func TestViolation_ACauseThatIsAnAddress_IsRefused(t *testing.T) {
	for _, ref := range []string{"10.0.0.7", "192.168.1.20:8443", "2001:db8::1", "10.0.0.0/8", "00:1A:2B:3C:4D:5E", "db.internal:5432", "localhost"} {
		for _, kind := range []string{domain.ViolationCauseToolServer, domain.ViolationCauseOtherAgent, domain.ViolationCauseReadContent} {
			ctx, err := WithStatedViolationCause(context.Background(), kind, ref)
			assert.ErrorIsf(t, err, domain.ErrViolationCauseRefused, "%s %q", kind, ref)
			assert.Equal(t, domain.ViolationCause{}, ViolationCauseFor(ctx, uuid.New()), "a refused cause is not carried")
		}
	}

	_, err := WithStatedViolationCause(context.Background(), "source_ip", "anything")
	assert.ErrorIs(t, err, domain.ErrViolationCauseRefused, "a kind outside the six is refused")
}

// A cause that names an identity is unproven unless the request's own
// credential verified that identity.
func TestViolation_ACauseNamingAnIdentity_IsUnprovenUnlessVerifiedInTheRequest(t *testing.T) {
	person := uuid.New()
	otherAgent := uuid.New()

	record := func(t *testing.T, kind, ref string, verified ...domain.VerifiedIdentity) (domain.ViolationCause, *violationStore) {
		t.Helper()
		store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)
		ctx, err := WithStatedViolationCause(context.Background(), kind, ref, verified...)
		require.NoError(t, err)
		store.verify(t, ctx, domain.EnforcementModeStrict, "db:write")
		return store.last(t).Cause, store
	}

	t.Run("a person only named is unproven", func(t *testing.T) {
		cause, _ := record(t, domain.ViolationCauseHumanSession, person.String())
		assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing)
		assert.Equal(t, person.String(), cause.Ref)
	})

	t.Run("the person whose session made the request is verified", func(t *testing.T) {
		cause, _ := record(t, domain.ViolationCauseHumanSession, person.String(),
			domain.VerifiedIdentity{Kind: domain.ViolationCauseHumanSession, ID: person.String()})
		assert.Equal(t, domain.ViolationCauseVerified, cause.Standing)
	})

	t.Run("another person than the one verified is unproven", func(t *testing.T) {
		cause, _ := record(t, domain.ViolationCauseHumanSession, uuid.NewString(),
			domain.VerifiedIdentity{Kind: domain.ViolationCauseHumanSession, ID: person.String()})
		assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing)
	})

	t.Run("another agent only named is unproven", func(t *testing.T) {
		cause, _ := record(t, domain.ViolationCauseOtherAgent, otherAgent.String())
		assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing)
	})

	t.Run("another agent whose credential made the request is verified", func(t *testing.T) {
		cause, _ := record(t, domain.ViolationCauseOtherAgent, otherAgent.String(),
			domain.VerifiedIdentity{Kind: domain.ViolationCauseOtherAgent, ID: otherAgent.String()})
		assert.Equal(t, domain.ViolationCauseVerified, cause.Standing)
	})

	t.Run("the agent the violation is recorded against is not another agent", func(t *testing.T) {
		store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)
		self := store.agent.ID.String()
		ctx, err := WithStatedViolationCause(context.Background(), domain.ViolationCauseOtherAgent, self,
			domain.VerifiedIdentity{Kind: domain.ViolationCauseOtherAgent, ID: self})
		require.NoError(t, err)
		store.verify(t, ctx, domain.EnforcementModeStrict, "db:write")
		assert.Equal(t, domain.ViolationCauseUnproven, store.last(t).Cause.Standing)
	})

	t.Run("a verified identity does not prove a cause of another kind", func(t *testing.T) {
		cause, _ := record(t, domain.ViolationCauseToolServer, person.String(),
			domain.VerifiedIdentity{Kind: domain.ViolationCauseHumanSession, ID: person.String()})
		assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing)
	})
}

// The applied penalty on the record is the change in the stored score, on
// every path: the full deduction, the smaller one of a request let through,
// what was left when the score stopped at zero, and nothing where no change
// landed.
func TestViolation_AppliedPenaltyEqualsTheChangeInTheStoredScore(t *testing.T) {
	strict, monitoring := domain.EnforcementModeStrict, domain.EnforcementModeMonitoring
	cases := []struct {
		name      string
		status    domain.AgentStatus
		score     float64
		granted   []string
		mode      domain.EnforcementMode
		failWrite bool
		wantNamed int     // the deduction the rule names, in points
		want      float64 // the change in the stored score
	}{
		{"refused: the full deduction lands", domain.AgentStatusVerified, 0.82, []string{"db:read"}, strict, false, -10, -0.10},
		{"let through: the smaller deduction lands", domain.AgentStatusVerified, 0.82, []string{"db:read"}, monitoring, false, -5, -0.05},
		{"the score stops at zero: what was left lands", domain.AgentStatusVerified, 0.04, []string{"db:read"}, monitoring, false, -5, -0.04},
		{"already at zero: nothing lands", domain.AgentStatusVerified, 0, []string{"db:read"}, monitoring, false, -5, 0},
		{"the score write fails: nothing lands", domain.AgentStatusVerified, 0.82, []string{"db:read"}, strict, true, -10, 0},
		{"no grants, refused: nothing lands", domain.AgentStatusVerified, 0.82, nil, strict, false, -10, 0},
		{"no grants, let through: nothing lands", domain.AgentStatusVerified, 0.82, nil, monitoring, false, -2, 0},
		{"pending agent let through: nothing lands", domain.AgentStatusPending, 0.50, []string{"db:read"}, monitoring, false, -2, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newViolationStore(t, tc.status, tc.score, tc.granted, tc.failWrite)
			before := store.stored

			store.verify(t, context.Background(), tc.mode, "db:write")

			change := store.stored - before
			violation := store.last(t)
			require.NotNil(t, violation.AppliedPenalty, "a new record always says what landed")
			assert.InDelta(t, change, *violation.AppliedPenalty, 1e-9, "the applied penalty is the change in the stored score")
			assert.InDelta(t, tc.want, *violation.AppliedPenalty, 1e-9)
			assert.Equal(t, tc.wantNamed, violation.TrustScoreImpact, "the deduction the rule names is what it was")

			// What the repository holds for the record is the same change:
			// written on it only when one landed.
			storedOnRecord, written := store.capRepo.appliedPenalties.stored(violation.ID)
			if tc.want == 0 && len(store.writes) == 0 {
				assert.False(t, written, "no penalty is written on a record whose score did not move")
			} else {
				require.True(t, written)
				assert.InDelta(t, change, storedOnRecord, 1e-9)
			}

			// And the record's JSON shows that change, never the named one.
			assert.Equal(t, int(roundPoints(change)), violation.AppliedPenaltyPoints())
		})
	}
}

func roundPoints(change float64) float64 {
	return domain.AppliedPenaltyBetween(0, change) * 100
}

// A penalty that landed and could not be written on the record leaves the
// record showing none: it never shows more than landed.
func TestViolation_AppliedPenaltyNotRecorded_ShowsNone(t *testing.T) {
	store := newViolationStore(t, domain.AgentStatusVerified, 0.82, []string{"db:read"}, false)
	store.capRepo.appliedPenalties.failAs = assert.AnError

	store.verify(t, context.Background(), domain.EnforcementModeStrict, "db:write")

	violation := store.last(t)
	require.NotNil(t, violation.AppliedPenalty)
	assert.Equal(t, 0.0, *violation.AppliedPenalty)
	assert.InDelta(t, 0.72, store.stored, 1e-9, "the score moved as before")
}

// CapabilityService.VerifyAction records the same two things: the cause, and
// the change its deduction made to the stored score.
func TestCapabilityService_VerifyAction_RecordsTheCauseAndTheAppliedPenalty(t *testing.T) {
	for _, tc := range []struct {
		name  string
		score float64
		want  float64
	}{
		{"the full deduction lands", 0.85, -0.10},
		{"the score stops at zero", 0.06, -0.06},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockCapRepo := new(MockCapabilityRepoForService)
			mockAgentRepo := new(MockAgentRepoForCapability)
			mockAuditRepo := new(MockAuditRepoForCapability)
			stored := tc.score
			service := NewCapabilityService(mockCapRepo, changeReportingAgentRepo{AgentRepository: mockAgentRepo, stored: &stored}, mockAuditRepo, nil, nil, nil)

			agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), DisplayName: "Test Agent", TrustScore: tc.score}
			var recorded *domain.CapabilityViolation

			mockAgentRepo.On("GetByID", agent.ID).Return(agent, nil)
			mockCapRepo.On("GetActiveCapabilitiesByAgentID", agent.ID).Return([]*domain.AgentCapability{}, nil)
			mockCapRepo.On("CreateViolation", mock.AnythingOfType("*domain.CapabilityViolation")).
				Run(func(args mock.Arguments) {
					recorded = args.Get(0).(*domain.CapabilityViolation)
					recorded.ID = uuid.New()
				}).Return(nil)
			mockAgentRepo.On("UpdateTrustScore", agent.ID, mock.AnythingOfType("float64")).
				Run(func(args mock.Arguments) { stored = args.Get(1).(float64) }).Return(nil)
			mockAgentRepo.On("Update", mock.AnythingOfType("*domain.Agent")).Return(nil)
			// A score under 0.30 marks the agent compromised, as before.
			mockAgentRepo.On("MarkAsCompromised", agent.ID).Return(nil)
			mockAuditRepo.On("Create", mock.AnythingOfType("*domain.AuditLog")).Return(nil)

			ctx, err := WithStatedViolationCause(context.Background(), domain.ViolationCauseAgentPlan, "step 4 of the plan")
			require.NoError(t, err)
			result, err := service.VerifyAction(ctx, agent.ID, "file:delete", nil, nil, nil, nil)
			require.NoError(t, err)
			assert.False(t, result.IsAuthorized)

			require.NotNil(t, recorded)
			assert.Equal(t, domain.ViolationCause{
				Kind: domain.ViolationCauseAgentPlan, Ref: "step 4 of the plan", Standing: domain.ViolationCauseUnproven,
			}, recorded.Cause)
			require.NotNil(t, recorded.AppliedPenalty)
			assert.InDelta(t, stored-tc.score, *recorded.AppliedPenalty, 1e-9)
			assert.InDelta(t, tc.want, *recorded.AppliedPenalty, 1e-9)
			onRecord, written := mockCapRepo.appliedPenalties.stored(recorded.ID)
			require.True(t, written)
			assert.InDelta(t, stored-tc.score, onRecord, 1e-9)
		})
	}
}
