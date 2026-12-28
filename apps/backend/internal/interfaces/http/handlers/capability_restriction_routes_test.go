package handlers

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// What an agent may do is restricted with the routes a person has: a manager
// grants a capability with POST /api/v1/agents/:id/capabilities, an admin turns
// strict mode on with PUT /api/v1/admin/enforcement-settings, and the agent's
// SDK asks POST /api/v1/sdk-api/verifications before each call. These tests
// send those three requests to the handlers the server mounts there, over the
// real capability, admin and agent services and the real FGA engine. Nothing
// decides in their place: the store below only keeps what the routes write,
// and the one answer that matters, allowed or denied, is the one
// AgentService.VerifyCapability gives from the grants it reads back.
// docs/claims.json names these tests as proofs.

// restrictionStore is what the three routes read and write: one agent, its
// organization, the capability definitions, the capabilities granted to the
// agent and the violations and alerts the capability check records.
type restrictionStore struct {
	agent       *domain.Agent
	org         *domain.Organization
	definitions []*domain.CapabilityDefinition
	grants      []*domain.AgentCapability
	violations  []*domain.CapabilityViolation
	alerts      []*domain.Alert
}

// coreDefinition is a core capability definition as migration 043 seeds it:
// no organization, and the minimum trust score of its risk level.
func coreDefinition(namespace, action, riskLevel string) *domain.CapabilityDefinition {
	return &domain.CapabilityDefinition{
		Namespace: namespace, Action: action, CapabilityType: "core",
		RiskLevel: riskLevel, MinTrustScore: domain.DefaultMinTrustScoreForRiskLevel(riskLevel),
	}
}

type restrictionAgentRepo struct {
	domain.AgentRepository
	store *restrictionStore
}

func (r restrictionAgentRepo) GetByID(id uuid.UUID) (*domain.Agent, error) {
	if id != r.store.agent.ID {
		return nil, errors.New("agent not found")
	}
	return r.store.agent, nil
}

func (r restrictionAgentRepo) UpdateTrustScore(_ uuid.UUID, score float64) error {
	r.store.agent.TrustScore = score
	return nil
}

func (r restrictionAgentRepo) UpdateLastActive(context.Context, uuid.UUID) error { return nil }

type restrictionOrgRepo struct {
	domain.OrganizationRepository
	store *restrictionStore
}

func (r restrictionOrgRepo) GetByID(id uuid.UUID) (*domain.Organization, error) {
	if id != r.store.org.ID {
		return nil, errors.New("organization not found")
	}
	return r.store.org, nil
}

func (r restrictionOrgRepo) Update(org *domain.Organization) error {
	r.store.org = org
	return nil
}

type restrictionCapabilityRepo struct {
	domain.CapabilityRepository
	store *restrictionStore
}

func (r restrictionCapabilityRepo) CreateCapability(capability *domain.AgentCapability) error {
	capability.ID = uuid.New()
	r.store.grants = append(r.store.grants, capability)
	return nil
}

func (r restrictionCapabilityRepo) GetActiveCapabilitiesByAgentID(agentID uuid.UUID) ([]*domain.AgentCapability, error) {
	var active []*domain.AgentCapability
	for _, grant := range r.store.grants {
		if grant.AgentID == agentID {
			active = append(active, grant)
		}
	}
	return active, nil
}

// GetCapabilityDefinition answers with the organization's own definition,
// else the core one, as the repository's query does.
func (r restrictionCapabilityRepo) GetCapabilityDefinition(namespace, action string, orgID *uuid.UUID) (*domain.CapabilityDefinition, error) {
	var core *domain.CapabilityDefinition
	for _, def := range r.store.definitions {
		if def.Namespace != namespace || def.Action != action {
			continue
		}
		if def.OrganizationID == nil {
			core = def
		} else if orgID != nil && *def.OrganizationID == *orgID {
			return def, nil
		}
	}
	if core == nil {
		return nil, sql.ErrNoRows
	}
	return core, nil
}

// CreateCapabilityDefinition keeps the definition the grant route registers
// for a capability outside the core set.
func (r restrictionCapabilityRepo) CreateCapabilityDefinition(def *domain.CapabilityDefinition) error {
	r.store.definitions = append(r.store.definitions, def)
	return nil
}

func (r restrictionCapabilityRepo) CreateViolation(violation *domain.CapabilityViolation) error {
	r.store.violations = append(r.store.violations, violation)
	return nil
}

type restrictionAlertRepo struct {
	domain.AlertRepository
	store *restrictionStore
}

func (r restrictionAlertRepo) Create(alert *domain.Alert) error {
	r.store.alerts = append(r.store.alerts, alert)
	return nil
}

func (r restrictionAlertRepo) CreateCoalesced(alert *domain.Alert, _, _ time.Time) (bool, error) {
	r.store.alerts = append(r.store.alerts, alert)
	return true, nil
}

func (r restrictionAlertRepo) GetByOrganization(uuid.UUID, int, int) ([]*domain.Alert, error) {
	return r.store.alerts, nil
}

// restrictionNoPolicies is an organization that wrote no security policy, as
// a new one has not: the capability check then uses its own defaults.
type restrictionNoPolicies struct {
	domain.SecurityPolicyRepository
}

func (restrictionNoPolicies) GetByType(uuid.UUID, domain.PolicyType) ([]*domain.SecurityPolicy, error) {
	return nil, nil
}

type restrictionAuditRepo struct{ domain.AuditLogRepository }

func (restrictionAuditRepo) Create(*domain.AuditLog) error { return nil }

type restrictionTrustScoreRepo struct{ domain.TrustScoreRepository }

func (restrictionTrustScoreRepo) UpdateScore(uuid.UUID, float64) error { return nil }

// restrictionNoRecalculation leaves the agent's trust score as it is after a
// grant: the score is not what these tests ask about.
type restrictionNoRecalculation struct{}

func (restrictionNoRecalculation) Calculate(*domain.Agent) (*domain.TrustScore, error) {
	return nil, errors.New("no recalculation in this test")
}

func (restrictionNoRecalculation) CalculateFactors(*domain.Agent) (*domain.TrustScoreFactors, error) {
	return nil, errors.New("no recalculation in this test")
}

// restrictionRoutes is the three routes over one store, and the agent's key.
type restrictionRoutes struct {
	store  *restrictionStore
	app    *fiber.App
	engine *application.FGAEngine
	audits []*domain.AuditLog
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
}

// newRestrictionRoutes is a verified agent with no grant, in an organization
// in monitoring mode, as a new organization is. The grant and settings routes
// are asked as a signed-in user of that organization; the verification route
// is mounted bare, as the SDK API mounts it, and takes the agent's signature.
// configure, when given, sets the engine up before it serves.
func newRestrictionRoutes(t *testing.T, configure func(*application.FGAEngine)) *restrictionRoutes {
	t.Helper()
	pub, priv := mustKeypair(t)
	agent := refusalAgent(domain.AgentStatusVerified, pub)
	agent.Name, agent.DisplayName = "restricted-agent", "Restricted Agent"
	agent.TrustScore = 0.95
	agent.CreatedAt = time.Now().Add(-time.Hour)
	store := &restrictionStore{
		agent: agent,
		org:   &domain.Organization{ID: agent.OrganizationID, EnforcementMode: domain.EnforcementModeMonitoring},
		definitions: []*domain.CapabilityDefinition{
			coreDefinition("db", "read", domain.RiskLevelLow),
			coreDefinition("db", "write", domain.RiskLevelMedium),
		},
	}
	r := &restrictionRoutes{store: store, pub: pub, priv: priv}

	agents := restrictionAgentRepo{store: store}
	orgs := restrictionOrgRepo{store: store}
	capabilities := restrictionCapabilityRepo{store: store}
	alerts := restrictionAlertRepo{store: store}

	policies := application.NewSecurityPolicyService(restrictionNoPolicies{}, alerts, restrictionAuditRepo{})
	agentService := application.NewAgentService(agents, nil, restrictionTrustScoreRepo{}, nil, alerts, policies,
		capabilities, nil, nil, nil, orgs, nil)
	capabilityService := application.NewCapabilityService(capabilities, agents, restrictionAuditRepo{}, alerts,
		restrictionNoRecalculation{}, restrictionTrustScoreRepo{})

	// No database: the agent has no FGA policy, so steps 2 to 5 run on the
	// default policy. Step 1 is the route's AgentService.VerifyCapability.
	r.engine = application.NewFGAEngine(nil, nil, slog.Default())
	// Nothing listens here unless configure names a daemon.
	r.engine.SetDaemonURL("http://127.0.0.1:1")
	if configure != nil {
		configure(r.engine)
	}
	t.Cleanup(func() { r.drain(t) })

	grant := NewCapabilityHandler(capabilityService, nil, agents, orgs)
	settings := &AdminHandler{adminService: application.NewAdminService(nil, orgs), auditServicer: &MockAuditServiceImpl{}}
	verification := &VerificationHandler{
		agentServicer: agentService,
		auditServicer: &MockAuditServiceForVerificationImpl{LogFunc: func(_ context.Context, entry *domain.AuditLog) error {
			r.audits = append(r.audits, entry)
			return nil
		}},
		alertServicer: &MockAlertServiceForVerificationImpl{},
		verificationEventServicer: &MockVerificationEventServiceForVerificationImpl{
			CreateVerificationEventFunc: func(_ context.Context, _ domain.VerificationEventSource, req *application.CreateVerificationEventRequest) (*domain.VerificationEvent, error) {
				return &domain.VerificationEvent{ID: uuid.New(), OrganizationID: req.OrganizationID, AgentID: &req.AgentID}, nil
			},
		},
		orgRepoInterface: orgs,
		fgaEngine:        r.engine,
	}

	user := uuid.New()
	signedIn := func(c fiber.Ctx) error {
		c.Locals("organization_id", store.org.ID)
		c.Locals("user_id", user)
		return c.Next()
	}
	r.app = fiber.New()
	r.app.Post("/api/v1/agents/:id/capabilities", signedIn, grant.GrantCapability)
	r.app.Put("/api/v1/admin/enforcement-settings", signedIn, settings.UpdateEnforcementSettings)
	r.app.Post("/api/v1/sdk-api/verifications", verification.CreateVerification)
	return r
}

// drain stops the engine's workers once every dispatched intent check has run.
func (r *restrictionRoutes) drain(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, r.engine.Shutdown(ctx))
}

// send sends one JSON request as a signed-in user and returns the status.
func (r *restrictionRoutes) send(t *testing.T, method, path, body string) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	resp, err := r.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	if resp.StatusCode >= http.StatusBadRequest {
		t.Logf("%s %s: %d %s", method, path, resp.StatusCode, raw)
	}
	return resp.StatusCode
}

// grant grants capability to the agent with the grant route.
func (r *restrictionRoutes) grant(t *testing.T, capability string) {
	t.Helper()
	body, err := json.Marshal(GrantCapabilityRequest{CapabilityType: capability})
	require.NoError(t, err)
	require.Equal(t, fiber.StatusCreated, r.send(t, fiber.MethodPost, "/api/v1/agents/"+r.store.agent.ID.String()+"/capabilities", string(body)))
}

// strictMode turns strict mode on with the settings route.
func (r *restrictionRoutes) strictMode(t *testing.T) {
	t.Helper()
	require.Equal(t, fiber.StatusOK, r.send(t, fiber.MethodPut, "/api/v1/admin/enforcement-settings", `{"enforcementMode": "strict"}`))
}

// verify asks the verification route for capability, signed with the agent's
// key as the SDK signs it, and returns the status and the decoded answer.
func (r *restrictionRoutes) verify(t *testing.T, capability string) (int, map[string]interface{}) {
	t.Helper()
	return (&fgaVerificationApp{app: r.app}).post(t, r.store.agent, r.pub, r.priv, capability, map[string]interface{}{})
}

func TestVerificationRoute_ACallOutsideTheGrantsIsDeniedOnceStrictModeIsOn(t *testing.T) {
	const granted, notGranted = "db:read", "db:write"

	t.Run("strict mode: the granted call runs and the other is denied", func(t *testing.T) {
		r := newRestrictionRoutes(t, nil)
		r.grant(t, granted)
		r.strictMode(t)

		code, body := r.verify(t, granted)
		require.Equal(t, fiber.StatusCreated, code, body)
		assert.Equal(t, "approved", body["status"])
		assert.Empty(t, r.store.violations, "a granted call records no violation")

		code, body = r.verify(t, notGranted)
		require.Equal(t, fiber.StatusForbidden, code, body)
		assert.Equal(t, "denied", body["status"])
		reason, _ := body["denialReason"].(string)
		assert.Contains(t, reason, "Agent does not have permission for capability '"+notGranted+"'")
		assert.Contains(t, reason, "(allowed: ["+granted+"])", "the reason names what the agent was granted")

		require.Len(t, r.store.violations, 1)
		assert.Equal(t, notGranted, r.store.violations[0].AttemptedCapability)
		assert.True(t, r.store.violations[0].IsBlocked)

		require.Len(t, r.audits, 2, "each decision writes one audit entry")
		assert.Equal(t, "ALLOW", r.audits[0].Metadata["fgaOutcome"])
		assert.Equal(t, "capability_check", r.audits[1].Metadata["fgaDeniedBy"], "the grants deny it, at step 1")
		assert.Equal(t, reason, r.audits[1].Metadata["denialReason"])
	})

	t.Run("strict mode: a grant made after the denial lets the call run", func(t *testing.T) {
		r := newRestrictionRoutes(t, nil)
		r.grant(t, granted)
		r.strictMode(t)

		code, body := r.verify(t, notGranted)
		require.Equal(t, fiber.StatusForbidden, code, body)

		r.grant(t, notGranted)
		code, body = r.verify(t, notGranted)
		require.Equal(t, fiber.StatusCreated, code, body)
		assert.Equal(t, "approved", body["status"])
	})

	t.Run("monitoring mode: the call outside the grants runs and is recorded", func(t *testing.T) {
		r := newRestrictionRoutes(t, nil)
		r.grant(t, granted)

		code, body := r.verify(t, notGranted)
		require.Equal(t, fiber.StatusCreated, code, body)
		assert.NotContains(t, body, "denialReason")

		require.Len(t, r.store.violations, 1)
		assert.Equal(t, notGranted, r.store.violations[0].AttemptedCapability)
		assert.False(t, r.store.violations[0].IsBlocked)
	})
}
