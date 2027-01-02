package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The just-in-time flag and the grant that allows the call.
//
// A grant names who gave it (AgentCapability.GrantedBy) or names no one.
// RegisterCapability grants with no name in monitoring mode, and that grant
// stays when the organization moves to strict mode. In strict mode a flagged
// request such a grant allows is pending, with a reason that says the grant
// was automatic, until an admin decides it. A grant that names who gave it is
// approved at once. Without the flag, and in monitoring mode, every answer is
// as it was.
//
// The decision in these tests is AgentService.VerifyCapability's, over the
// test's own store.

// grantStore is one agent, its organization and its grants, with a count of
// every violation, alert and trust score the services write.
type grantStore struct {
	mu          sync.Mutex
	agent       *domain.Agent
	org         *domain.Organization
	grants      []*domain.AgentCapability
	violations  int
	alerts      int
	stored      []*domain.Alert // the alerts counted in alerts
	trustWrites int
}

type grantStoreAgents struct {
	domain.AgentRepository
	store *grantStore
}

func (r grantStoreAgents) GetByID(id uuid.UUID) (*domain.Agent, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if r.store.agent == nil || r.store.agent.ID != id {
		return nil, errors.New("agent not found")
	}
	copied := *r.store.agent
	return &copied, nil
}

func (r grantStoreAgents) UpdateTrustScore(uuid.UUID, float64) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.trustWrites++
	return nil
}

type grantStoreOrgs struct {
	domain.OrganizationRepository
	store *grantStore
}

func (r grantStoreOrgs) GetByID(uuid.UUID) (*domain.Organization, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if r.store.org == nil {
		return nil, errors.New("organization not found")
	}
	copied := *r.store.org
	return &copied, nil
}

func (r grantStoreOrgs) Update(org *domain.Organization) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	copied := *org
	r.store.org = &copied
	return nil
}

type grantStoreCapabilities struct {
	domain.CapabilityRepository
	store *grantStore
}

func (r grantStoreCapabilities) GetActiveCapabilitiesByAgentID(uuid.UUID) ([]*domain.AgentCapability, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	return append([]*domain.AgentCapability(nil), r.store.grants...), nil
}

func (r grantStoreCapabilities) CreateCapability(capability *domain.AgentCapability) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	capability.ID = uuid.New()
	r.store.grants = append(r.store.grants, capability)
	return nil
}

// GetCapabilityDefinition knows every core capability and no custom one, and
// names no trust threshold.
func (r grantStoreCapabilities) GetCapabilityDefinition(namespace, action string, orgID *uuid.UUID) (*domain.CapabilityDefinition, error) {
	if orgID != nil {
		return nil, sql.ErrNoRows
	}
	return &domain.CapabilityDefinition{Namespace: namespace, Action: action, RiskLevel: domain.RiskLevelLow}, nil
}

func (r grantStoreCapabilities) CreateCapabilityDefinition(*domain.CapabilityDefinition) error {
	return nil
}

func (r grantStoreCapabilities) CreateViolation(*domain.CapabilityViolation) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.violations++
	return nil
}

type grantStoreAlerts struct {
	domain.AlertRepository
	store *grantStore
}

func (r grantStoreAlerts) Create(alert *domain.Alert) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.alerts++
	r.store.stored = append(r.store.stored, alert)
	return nil
}

func (r grantStoreAlerts) CreateCoalesced(alert *domain.Alert, _, _ time.Time) (bool, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.alerts++
	r.store.stored = append(r.store.stored, alert)
	return true, nil
}

type grantStoreTrustScores struct {
	domain.TrustScoreRepository
	store *grantStore
}

func (r grantStoreTrustScores) UpdateScore(uuid.UUID, float64) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.trustWrites++
	return nil
}

// grantStoreNoPolicies is an organization with no security policy of any type.
type grantStoreNoPolicies struct {
	domain.SecurityPolicyRepository
}

func (grantStoreNoPolicies) GetByType(uuid.UUID, domain.PolicyType) ([]*domain.SecurityPolicy, error) {
	return nil, nil
}

type grantStoreAudit struct{ domain.AuditLogRepository }

func (grantStoreAudit) Create(*domain.AuditLog) error { return nil }

// grantStoreNoTrust is a calculator with nothing to say, so a grant stores no
// recalculated score.
type grantStoreNoTrust struct{ domain.TrustScoreCalculator }

func (grantStoreNoTrust) Calculate(*domain.Agent) (*domain.TrustScore, error) {
	return nil, errors.New("no trust score in this store")
}

// counts are the store's write counters and the agent's own figures.
type grantStoreCounts struct {
	violations, alerts, trustWrites, violationCount int
	trustScore                                      float64
}

func (s *grantStore) counts() grantStoreCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return grantStoreCounts{
		violations:     s.violations,
		alerts:         s.alerts,
		trustWrites:    s.trustWrites,
		violationCount: s.agent.CapabilityViolationCount,
		trustScore:     s.agent.TrustScore,
	}
}

// grant adds a grant of capability to the store, given by grantedBy or by no
// one.
func (s *grantStore) grant(capability string, grantedBy *uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grants = append(s.grants, &domain.AgentCapability{
		ID:             uuid.New(),
		AgentID:        s.agent.ID,
		CapabilityType: capability,
		GrantedBy:      grantedBy,
		GrantedAt:      time.Now(),
	})
}

// grantDeciders are the two ways the route decides: step 1 alone, and the FGA
// engine with step 1 inside it, as the server runs it.
var grantDeciders = []struct {
	name   string
	attach func(t *testing.T, f *jitFixture, service *application.AgentService)
}{
	{"step 1 alone", func(*testing.T, *jitFixture, *application.AgentService) {}},
	{"FGA engine", func(t *testing.T, f *jitFixture, service *application.AgentService) {
		engine := application.NewFGAEngine(nil, service, slog.Default())
		t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
		f.handler.fgaEngine = engine
	}},
}

// newGrantFixture is the verification handler over the real agent service and
// a store whose organization is in the given mode.
func newGrantFixture(t *testing.T, mode domain.EnforcementMode) (*jitFixture, *grantStore) {
	t.Helper()
	f, store, _ := newGrantFixtureWithService(t, mode)
	return f, store
}

func newGrantFixtureWithService(t *testing.T, mode domain.EnforcementMode) (*jitFixture, *grantStore, *application.AgentService) {
	t.Helper()
	store := &grantStore{}
	var service *application.AgentService
	orgs := &MockOrganizationRepositoryerImpl{GetByIDFunc: grantStoreOrgs{store: store}.GetByID}
	f := newJITFixture(t, orgs, func(agent *domain.Agent) AgentServicerForVerification {
		store.agent = agent
		store.org = &domain.Organization{ID: agent.OrganizationID, EnforcementMode: mode}
		alerts := grantStoreAlerts{store: store}
		policies := application.NewSecurityPolicyService(grantStoreNoPolicies{}, alerts, grantStoreAudit{})
		service = application.NewAgentService(grantStoreAgents{store: store}, nil, grantStoreTrustScores{store: store}, nil,
			alerts, policies, grantStoreCapabilities{store: store}, nil, nil, nil,
			grantStoreOrgs{store: store}, nil)
		return service
	})
	return f, store, service
}

// Strict mode, a grant that names no one, the flag set: the request is
// pending, and the audit entry and the pending verification event hold the
// reason. The decision writes no violation, no alert and no trust change.
func TestJITFlag_StrictModeAutomaticGrantIsPendingWithItsReason(t *testing.T) {
	for _, decider := range grantDeciders {
		for _, form := range jitForms {
			t.Run(decider.name+"/"+form.name, func(t *testing.T) {
				f, store, service := newGrantFixtureWithService(t, domain.EnforcementModeStrict)
				decider.attach(t, f, service)
				store.grant("db:read", nil)
				before := store.counts()

				a := f.ask(t, form.body(t, f, jitFlagSet))
				requirePending(t, a, automaticGrantReason)
				assert.Contains(t, automaticGrantReason, "automatic")
				assert.Equal(t, "strict", a.body.EnforcementMode)
				assert.NotContains(t, a.raw, "denialReason", "a pending request is not a denial")

				assert.Equal(t, before, store.counts(), "no violation, no alert and no trust change")
				assert.Zero(t, before.violations)
				assert.Zero(t, before.alerts)
				assert.Zero(t, before.trustWrites)
				assert.Zero(t, before.violationCount)
				assert.Equal(t, 0.8, store.counts().trustScore)
				assert.Equal(t, 0.8, a.body.TrustScore)
			})
		}
	}
}

// The grant RegisterCapability makes in monitoring mode stays when
// AdminService.UpdateEnforcementMode moves the organization to strict mode,
// and a flagged request it allows is then pending.
func TestJITFlag_GrantRegisteredInMonitoringModeIsPendingAfterTheMoveToStrict(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			f, store := newGrantFixture(t, domain.EnforcementModeMonitoring)

			capabilities := application.NewCapabilityService(grantStoreCapabilities{store: store}, grantStoreAgents{store: store},
				grantStoreAudit{}, grantStoreAlerts{store: store}, grantStoreNoTrust{}, grantStoreTrustScores{store: store})
			register := NewCapabilityHandler(capabilities, nil, grantStoreAgents{store: store}, grantStoreOrgs{store: store})
			app := fiber.New()
			app.Post("/agents/:id/capabilities/register", func(c fiber.Ctx) error {
				c.Locals("organization_id", f.agent.OrganizationID)
				return register.RegisterCapability(c)
			})
			req := httptest.NewRequest("POST", "/agents/"+f.agent.ID.String()+"/capabilities/register",
				strings.NewReader(`{"capabilityType":"db:read"}`))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, fiber.StatusCreated, resp.StatusCode)

			grants, err := grantStoreCapabilities{store: store}.GetActiveCapabilitiesByAgentID(f.agent.ID)
			require.NoError(t, err)
			require.Len(t, grants, 1, "monitoring mode grants what the agent registers")
			assert.Equal(t, "db:read", grants[0].CapabilityType)
			assert.Nil(t, grants[0].GrantedBy, "the grant names no one")

			// While the organization is in monitoring mode the flag changes nothing.
			monitored := f.ask(t, form.body(t, f, jitFlagSet))
			assert.Equal(t, "auto-approved", monitored.body.Status)

			admin := application.NewAdminService(nil, grantStoreOrgs{store: store})
			require.NoError(t, admin.UpdateEnforcementMode(context.Background(), f.agent.OrganizationID, domain.EnforcementModeStrict))
			after, err := grantStoreCapabilities{store: store}.GetActiveCapabilitiesByAgentID(f.agent.ID)
			require.NoError(t, err)
			require.Len(t, after, 1, "the move to strict mode changes no grant")
			assert.Same(t, grants[0], after[0])
			assert.Nil(t, after[0].GrantedBy)

			requirePending(t, f.ask(t, form.body(t, f, jitFlagSet)), automaticGrantReason)

			// Without the flag the same call is approved, as before.
			assert.Equal(t, "approved", f.ask(t, form.body(t, f, jitNoFlag)).body.Status)
		})
	}
}

// requireApprovedAs checks an answer that lets the call run: its status, its
// approver, and that nothing of a pending request or a denial is written.
func requireApprovedAs(t *testing.T, a jitAnswer, status, approvedBy string) {
	t.Helper()
	require.Equal(t, fiber.StatusCreated, a.status, a.raw)
	assert.Equal(t, status, a.body.Status)
	assert.Equal(t, approvedBy, a.body.ApprovedBy)
	assert.False(t, a.body.ExpiresAt.IsZero())
	assert.Equal(t, true, a.audit.Metadata["autoApproved"])
	assert.NotContains(t, a.audit.Metadata, pendingServerReasonKey)
	assert.Equal(t, domain.VerificationEventStatusSuccess, a.event.Status)
	assert.Equal(t, status, a.event.Metadata["displayStatus"])
	assert.NotContains(t, a.event.Metadata, pendingServerReasonKey)
}

// Strict mode, a grant that names who gave it, the flag set: approved at once.
func TestJITFlag_StrictModeGrantGivenByAPersonIsApproved(t *testing.T) {
	for _, decider := range grantDeciders {
		for _, form := range jitForms {
			t.Run(decider.name+"/"+form.name, func(t *testing.T) {
				f, store, service := newGrantFixtureWithService(t, domain.EnforcementModeStrict)
				decider.attach(t, f, service)
				admin := uuid.New()
				store.grant("db:read", &admin)

				requireApprovedAs(t, f.ask(t, form.body(t, f, jitFlagSet)), "approved", "system")
				requireApprovedAs(t, f.ask(t, form.body(t, f, jitNoFlag)), "approved", "system")
			})
		}
	}
}

// A call that two grants allow, one given by a person, is approved: the grant
// that names who gave it is the one that counts.
func TestJITFlag_StrictModeOneGrantGivenByAPersonAmongAutomaticOnesIsApproved(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			f, store := newGrantFixture(t, domain.EnforcementModeStrict)
			admin := uuid.New()
			store.grant("db:read", nil)
			store.grant("db:*", &admin)

			requireApprovedAs(t, f.ask(t, form.body(t, f, jitFlagSet)), "approved", "system")
		})
	}
}

// Strict mode, a grant that names no one, no flag: approved, as before.
func TestJITFlag_StrictModeAutomaticGrantWithoutTheFlagIsApproved(t *testing.T) {
	notSet := []string{jitNoFlag, `{"jit_access":"true"}`, `{"jit_access":1}`, `{"jit_access":false}`, `{"jit_access":null}`}
	for _, form := range jitForms {
		for _, contextJSON := range notSet {
			t.Run(form.name+"/context "+contextJSON, func(t *testing.T) {
				f, store := newGrantFixture(t, domain.EnforcementModeStrict)
				store.grant("db:read", nil)

				requireApprovedAs(t, f.ask(t, form.body(t, f, contextJSON)), "approved", "system")
			})
		}
	}
}

// Monitoring mode, the flag set: auto-approved, as before, whichever kind of
// grant allows the call.
func TestJITFlag_MonitoringModeGrantIsAutoApprovedWithTheFlag(t *testing.T) {
	admin := uuid.New()
	for _, tc := range []struct {
		name      string
		grantedBy *uuid.UUID
	}{
		{"a grant that names no one", nil},
		{"a grant given by a person", &admin},
	} {
		for _, form := range jitForms {
			t.Run(tc.name+"/"+form.name, func(t *testing.T) {
				f, store := newGrantFixture(t, domain.EnforcementModeMonitoring)
				store.grant("db:read", tc.grantedBy)

				withFlag := f.ask(t, form.body(t, f, jitFlagSet))
				requireApprovedAs(t, withFlag, "auto-approved", "monitoring-mode")
				withoutFlag := f.ask(t, form.body(t, f, jitNoFlag))
				assert.Equal(t, decisionOf(withoutFlag), decisionOf(withFlag), "the flag changes nothing in monitoring mode")
			})
		}
	}
}

// Strict mode, the flag set, no grant for the call: pending with the server's
// own reason for not allowing it, as before, not with the automatic-grant one.
func TestJITFlag_StrictModeCallWithNoGrantKeepsTheDecisionsReason(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			f, store := newGrantFixture(t, domain.EnforcementModeStrict)

			a := f.ask(t, form.body(t, f, jitFlagSet))
			requirePending(t, a, application.NoGrantedCapabilitiesDenialReason(domain.EnforcementModeStrict))
			assert.Equal(t, 1, store.counts().violations, "a call with no grant is a violation, as before")
		})
	}
}
