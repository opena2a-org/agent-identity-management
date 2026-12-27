package application

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// --- Mock repositories for registry bridge tests ---

type mockOrgRepoForBridge struct {
	mock.Mock
}

func (m *mockOrgRepoForBridge) Create(org *domain.Organization) error {
	return m.Called(org).Error(0)
}
func (m *mockOrgRepoForBridge) GetByID(id uuid.UUID) (*domain.Organization, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Organization), args.Error(1)
}
func (m *mockOrgRepoForBridge) GetByDomain(d string) (*domain.Organization, error) {
	args := m.Called(d)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Organization), args.Error(1)
}
func (m *mockOrgRepoForBridge) ListAll() ([]*domain.Organization, error) {
	args := m.Called()
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Organization), args.Error(1)
}
func (m *mockOrgRepoForBridge) Update(org *domain.Organization) error {
	return m.Called(org).Error(0)
}
func (m *mockOrgRepoForBridge) Delete(id uuid.UUID) error {
	return m.Called(id).Error(0)
}

type mockAgentRepoForBridge struct {
	mock.Mock
}

func (m *mockAgentRepoForBridge) Create(a *domain.Agent) error { return nil }
func (m *mockAgentRepoForBridge) GetByID(id uuid.UUID) (*domain.Agent, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Agent), args.Error(1)
}
func (m *mockAgentRepoForBridge) GetByName(orgID uuid.UUID, name string) (*domain.Agent, error) {
	return nil, nil
}
func (m *mockAgentRepoForBridge) GetByOrganization(orgID uuid.UUID) ([]*domain.Agent, error) {
	args := m.Called(orgID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Agent), args.Error(1)
}
func (m *mockAgentRepoForBridge) Update(a *domain.Agent) error                    { return nil }
func (m *mockAgentRepoForBridge) Delete(id uuid.UUID) (domain.AgentStatus, error)                       { return "", nil }
func (m *mockAgentRepoForBridge) List(limit, offset int) ([]*domain.Agent, error) { return nil, nil }

func (m *mockAgentRepoForBridge) ListRevokedIDs(limit, offset int) ([]uuid.UUID, error) {
	return nil, nil
}

func (m *mockAgentRepoForBridge) SuspendAgentsWithExpiredKeys(now time.Time) ([]uuid.UUID, error) {
	return nil, nil
}
func (m *mockAgentRepoForBridge) UpdateTrustScore(id uuid.UUID, s float64) error { return nil }
func (m *mockAgentRepoForBridge) IncrementViolationCount(id uuid.UUID) error     { return nil }
func (m *mockAgentRepoForBridge) MarkAsCompromised(id uuid.UUID) error           { return nil }
func (m *mockAgentRepoForBridge) UpdateLastActive(ctx context.Context, id uuid.UUID) error {
	return nil
}
func (m *mockAgentRepoForBridge) UpdateHeartbeat(ctx context.Context, agentID uuid.UUID) (time.Time, error) {
	return time.Time{}, nil
}
func (m *mockAgentRepoForBridge) UpdateLastCapabilityCheck(ctx context.Context, agentID uuid.UUID) (time.Time, error) {
	return time.Time{}, nil
}
func (m *mockAgentRepoForBridge) GetStaleAgents(ctx context.Context, since time.Time) ([]*domain.Agent, error) {
	return nil, nil
}
func (m *mockAgentRepoForBridge) GetByIDs(ctx context.Context, callerOrgID uuid.UUID, ids []uuid.UUID) ([]*domain.Agent, error) {
	return nil, nil
}

type mockAttestationRepoForBridge struct {
	mock.Mock
}

func (m *mockAttestationRepoForBridge) CreateAttestation(a *domain.MCPAttestation) error { return nil }
func (m *mockAttestationRepoForBridge) GetAttestationByID(id uuid.UUID) (*domain.MCPAttestation, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) GetAttestationsByMCP(id uuid.UUID) ([]*domain.MCPAttestation, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) GetValidAttestationsByMCP(id uuid.UUID) ([]*domain.MCPAttestation, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) GetAttestationsByAgent(agentID uuid.UUID) ([]*domain.MCPAttestation, error) {
	args := m.Called(agentID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.MCPAttestation), args.Error(1)
}
func (m *mockAttestationRepoForBridge) GetAllAttestationsByOrganization(orgID uuid.UUID, limit int) ([]*domain.MCPAttestation, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) InvalidateAttestation(id uuid.UUID) error { return nil }
func (m *mockAttestationRepoForBridge) InvalidateExpiredAttestations() error     { return nil }
func (m *mockAttestationRepoForBridge) CreateConnection(c *domain.AgentMCPConnection) error {
	return nil
}
func (m *mockAttestationRepoForBridge) GetConnectionByID(id uuid.UUID) (*domain.AgentMCPConnection, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) GetConnectionByAgentAndMCP(agentID, mcpID uuid.UUID) (*domain.AgentMCPConnection, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) GetConnectionsByAgent(agentID uuid.UUID) ([]*domain.AgentMCPConnection, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) GetConnectionsByMCP(mcpID uuid.UUID) ([]*domain.AgentMCPConnection, error) {
	return nil, nil
}
func (m *mockAttestationRepoForBridge) UpdateConnection(c *domain.AgentMCPConnection) error {
	return nil
}
func (m *mockAttestationRepoForBridge) DeleteConnection(id uuid.UUID) error { return nil }
func (m *mockAttestationRepoForBridge) UpdateMCPConfidenceScore(mcpID uuid.UUID, score float64, count int, lastAttested time.Time) error {
	return nil
}

type mockMCPServerRepoForBridge struct {
	mock.Mock
}

func (m *mockMCPServerRepoForBridge) Create(s *domain.MCPServer) error { return nil }
func (m *mockMCPServerRepoForBridge) GetByID(id uuid.UUID) (*domain.MCPServer, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.MCPServer), args.Error(1)
}
func (m *mockMCPServerRepoForBridge) GetByOrganization(orgID uuid.UUID) ([]*domain.MCPServer, error) {
	return nil, nil
}
func (m *mockMCPServerRepoForBridge) GetByURL(url string, orgID uuid.UUID) (*domain.MCPServer, error) {
	return nil, nil
}
func (m *mockMCPServerRepoForBridge) Update(s *domain.MCPServer) error { return nil }
func (m *mockMCPServerRepoForBridge) UpdateWithdrawingVerification(ctx context.Context, s *domain.MCPServer) (*domain.MCPServerUpdateOutcome, error) {
	return &domain.MCPServerUpdateOutcome{Server: s}, nil
}
func (m *mockMCPServerRepoForBridge) Delete(id uuid.UUID) error        { return nil }
func (m *mockMCPServerRepoForBridge) List(limit, offset int) ([]*domain.MCPServer, error) {
	return nil, nil
}
func (m *mockMCPServerRepoForBridge) GetVerificationStatus(id uuid.UUID) (*domain.MCPServerVerificationStatus, error) {
	return nil, nil
}

type mockAuditLogRepoForBridge struct {
	mock.Mock
}

func (m *mockAuditLogRepoForBridge) Create(l *domain.AuditLog) error { return nil }
func (m *mockAuditLogRepoForBridge) GetByID(id uuid.UUID) (*domain.AuditLog, error) {
	return nil, nil
}
func (m *mockAuditLogRepoForBridge) GetByOrganization(orgID uuid.UUID, limit, offset int) ([]*domain.AuditLog, error) {
	return nil, nil
}
func (m *mockAuditLogRepoForBridge) GetByUser(orgID, userID uuid.UUID, limit, offset int) ([]*domain.AuditLog, error) {
	return nil, nil
}
func (m *mockAuditLogRepoForBridge) GetByResource(orgID uuid.UUID, resourceType string, resourceID uuid.UUID) ([]*domain.AuditLog, error) {
	return nil, nil
}
func (m *mockAuditLogRepoForBridge) Search(query string, limit, offset int) ([]*domain.AuditLog, error) {
	return nil, nil
}
func (m *mockAuditLogRepoForBridge) GetByAgent(orgID, agentID uuid.UUID, limit, offset int) ([]*domain.AuditLog, error) {
	args := m.Called(orgID, agentID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}
func (m *mockAuditLogRepoForBridge) CountActionsByAgentInTimeWindow(agentID uuid.UUID, action domain.AuditAction, windowMinutes int) (int, error) {
	return 0, nil
}
func (m *mockAuditLogRepoForBridge) GetRecentActionsByAgent(agentID uuid.UUID, limit int) ([]*domain.AuditLog, error) {
	return nil, nil
}
func (m *mockAuditLogRepoForBridge) GetAgentActionsByIPAddress(agentID uuid.UUID, ipAddress string, limit int) ([]*domain.AuditLog, error) {
	return nil, nil
}

// --- Tests ---

func TestGenerateContributorToken(t *testing.T) {
	orgID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	secret := "test-secret-value"

	token1 := generateContributorToken(orgID, secret)
	token2 := generateContributorToken(orgID, secret)

	// Deterministic: same input produces same token
	assert.Equal(t, token1, token2)
	assert.Len(t, token1, 64) // SHA-256 hex is 64 chars

	// Different org ID produces different token
	otherOrgID := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	token3 := generateContributorToken(otherOrgID, secret)
	assert.NotEqual(t, token1, token3)

	// Different secret produces different token
	token4 := generateContributorToken(orgID, "other-secret")
	assert.NotEqual(t, token1, token4)
}

func TestAggregateAndPush_NoSecret(t *testing.T) {
	svc := NewRegistryBridgeService(
		&mockOrgRepoForBridge{},
		&mockAgentRepoForBridge{},
		&mockAttestationRepoForBridge{},
		&mockMCPServerRepoForBridge{},
		&mockAuditLogRepoForBridge{},
		"http://localhost:9999",
	)

	// Ensure env var is not set
	os.Unsetenv("REGISTRY_BRIDGE_SECRET")

	orgRepo := &mockOrgRepoForBridge{}
	orgRepo.On("ListAll").Return([]*domain.Organization{
		{ID: uuid.New(), IsActive: true},
	}, nil)
	svc.orgRepo = orgRepo

	err := svc.AggregateAndPush(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "REGISTRY_BRIDGE_SECRET")
}

func TestAggregateAndPush_NoOrgs(t *testing.T) {
	orgRepo := &mockOrgRepoForBridge{}
	orgRepo.On("ListAll").Return([]*domain.Organization{}, nil)

	svc := NewRegistryBridgeService(
		orgRepo,
		&mockAgentRepoForBridge{},
		&mockAttestationRepoForBridge{},
		&mockMCPServerRepoForBridge{},
		&mockAuditLogRepoForBridge{},
		"http://localhost:9999",
	)

	os.Setenv("REGISTRY_BRIDGE_SECRET", "test-secret")
	defer os.Unsetenv("REGISTRY_BRIDGE_SECRET")

	err := svc.AggregateAndPush(context.Background())
	assert.NoError(t, err)
}

func TestAggregateAndPush_FullFlow(t *testing.T) {
	orgID := uuid.New()
	agentID := uuid.New()
	mcpServerID := uuid.New()

	// Set up a test HTTP server to receive the contribution
	var receivedBatch domain.ContributionBatch
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/contribute", r.URL.Path)
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		decoder := json.NewDecoder(r.Body)
		err := decoder.Decode(&receivedBatch)
		assert.NoError(t, err)

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	// Set up mocks
	orgRepo := &mockOrgRepoForBridge{}
	org := &domain.Organization{ID: orgID, IsActive: true, Name: "Test Org", CommunityIntelligenceEnabled: true}
	orgRepo.On("ListAll").Return([]*domain.Organization{org}, nil)
	orgRepo.On("GetByID", orgID).Return(org, nil)

	agentRepo := &mockAgentRepoForBridge{}
	agentRepo.On("GetByOrganization", orgID).Return([]*domain.Agent{
		{
			ID:                       agentID,
			OrganizationID:           orgID,
			Name:                     "test-agent",
			TrustScore:               0.85,
			CapabilityViolationCount: 2,
		},
	}, nil)

	attestationRepo := &mockAttestationRepoForBridge{}
	attestationRepo.On("GetAttestationsByAgent", agentID).Return([]*domain.MCPAttestation{
		{
			ID:                uuid.New(),
			MCPServerID:       mcpServerID,
			AgentID:           &agentID,
			SignatureVerified: true,
			IsValid:           true,
			AttestationData:   domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: true},
		},
		{
			ID:                uuid.New(),
			MCPServerID:       mcpServerID,
			AgentID:           &agentID,
			SignatureVerified: true,
			IsValid:           true,
			AttestationData:   domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: false},
		},
		{
			// Not counted: the signature was not verified, so what it
			// reports is not the agent's proven word.
			ID:                uuid.New(),
			MCPServerID:       mcpServerID,
			AgentID:           &agentID,
			SignatureVerified: false,
			IsValid:           false,
			AttestationData:   domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: true},
		},
	}, nil)

	mcpServerRepo := &mockMCPServerRepoForBridge{}
	mcpServerRepo.On("GetByID", mcpServerID).Return(&domain.MCPServer{
		ID:      mcpServerID,
		Name:    "Ops team GitHub server",
		Version: "1.2.0",
		URL:     "https://github.com/modelcontextprotocol/servers/tree/main/src/github",
	}, nil)

	auditLogRepo := &mockAuditLogRepoForBridge{}
	// orgID is the new first arg per the audit-log query IDOR fix
	// (todo/2026-05-21-a3d-viii-followup-audit-log-query-idor.md).
	auditLogRepo.On("GetByAgent", orgID, agentID, 1000, 0).Return([]*domain.AuditLog{
		{ID: uuid.New()},
		{ID: uuid.New()},
		{ID: uuid.New()},
	}, nil)

	os.Setenv("REGISTRY_BRIDGE_SECRET", "test-secret-for-bridge")
	defer os.Unsetenv("REGISTRY_BRIDGE_SECRET")

	svc := NewRegistryBridgeService(
		orgRepo,
		agentRepo,
		attestationRepo,
		mcpServerRepo,
		auditLogRepo,
		server.URL,
	)
	svc.packageIdentity = fixedPackageIdentity("npm", "@modelcontextprotocol/server-github")

	err := svc.AggregateAndPush(context.Background())
	assert.NoError(t, err)

	// Verify the batch was received
	assert.NotEmpty(t, receivedBatch.ContributorToken)
	assert.Len(t, receivedBatch.ContributorToken, 64)
	assert.NotEmpty(t, receivedBatch.SubmittedAt)
	assert.Len(t, receivedBatch.Events, 1)

	event := receivedBatch.Events[0]
	assert.Equal(t, "interaction", event.Type)
	assert.Equal(t, "aim-server", event.Tool)
	assert.Equal(t, "1.5.0", event.ToolVersion)

	// The package name and ecosystem are the package identity, not the name
	// an operator typed for the server.
	assert.Equal(t, "@modelcontextprotocol/server-github", event.Package.Name)
	assert.Equal(t, "npm", event.Package.Ecosystem)
	assert.Equal(t, "1.2.0", event.Package.Version)

	// Verify behavior summary. The success rate is counted from the two
	// verified attestations, one of which reported a failed health check; it
	// is not the agent's trust score of 0.85.
	assert.NotNil(t, event.BehaviorSummary)
	assert.Equal(t, 3, event.BehaviorSummary.Interactions)
	if assert.NotNil(t, event.BehaviorSummary.SuccessRate) {
		assert.InDelta(t, 0.5, *event.BehaviorSummary.SuccessRate, 0.001)
	}
	assert.Equal(t, 2, event.BehaviorSummary.Anomalies)

	// Verify scan summary (3 attestations >= 2 threshold)
	assert.NotNil(t, event.ScanSummary)
	assert.Equal(t, 3, event.ScanSummary.TotalChecks)
	assert.Equal(t, 2, event.ScanSummary.Passed)
	assert.Equal(t, 66, event.ScanSummary.Score) // 2/3 * 100 = 66
	assert.Equal(t, "warn", event.ScanSummary.Verdict)

	// Verify privacy: no org name, no agent name in the batch
	batchJSON, _ := json.Marshal(receivedBatch)
	batchStr := string(batchJSON)
	assert.NotContains(t, batchStr, "Test Org")
	assert.NotContains(t, batchStr, "test-agent")
	assert.NotContains(t, batchStr, "Ops team GitHub server", "the operator's name for the server is not sent")
}

func TestBuildOrgContribution_NoAgents(t *testing.T) {
	orgID := uuid.New()

	agentRepo := &mockAgentRepoForBridge{}
	agentRepo.On("GetByOrganization", orgID).Return([]*domain.Agent{}, nil)

	svc := NewRegistryBridgeService(
		optedInOrgRepo(orgID),
		agentRepo,
		&mockAttestationRepoForBridge{},
		&mockMCPServerRepoForBridge{},
		&mockAuditLogRepoForBridge{},
		"http://localhost:9999",
	)

	events, err := svc.buildOrgContribution(context.Background(), orgID)
	assert.NoError(t, err)
	assert.Nil(t, events)
}

func TestBuildOrgContribution_NoAttestations(t *testing.T) {
	orgID := uuid.New()
	agentID := uuid.New()

	agentRepo := &mockAgentRepoForBridge{}
	agentRepo.On("GetByOrganization", orgID).Return([]*domain.Agent{
		{ID: agentID, OrganizationID: orgID},
	}, nil)

	attestationRepo := &mockAttestationRepoForBridge{}
	attestationRepo.On("GetAttestationsByAgent", agentID).Return([]*domain.MCPAttestation{}, nil)

	svc := NewRegistryBridgeService(
		optedInOrgRepo(orgID),
		agentRepo,
		attestationRepo,
		&mockMCPServerRepoForBridge{},
		&mockAuditLogRepoForBridge{},
		"http://localhost:9999",
	)

	events, err := svc.buildOrgContribution(context.Background(), orgID)
	assert.NoError(t, err)
	assert.NotNil(t, events, "must be non-nil empty slice (jsonarray-lint invariant)")
	assert.Equal(t, 0, len(events))
}

// optedInOrgRepo returns an organization repository holding one active
// organization whose opt-in is on.
func optedInOrgRepo(orgID uuid.UUID) *mockOrgRepoForBridge {
	orgRepo := &mockOrgRepoForBridge{}
	orgRepo.On("GetByID", orgID).Return(&domain.Organization{
		ID: orgID, IsActive: true, CommunityIntelligenceEnabled: true,
	}, nil)
	return orgRepo
}

// fixedPackageIdentity gives every tool server the same package identity. It
// stands in for the typed package fields of a tool server, which the servers
// of these tests leave empty.
func fixedPackageIdentity(ecosystem, name string) func(*domain.MCPServer) (string, string, bool) {
	return func(*domain.MCPServer) (string, string, bool) { return ecosystem, name, true }
}

// bridgeWorld is a set of organizations, each with one agent that attested one
// tool server, behind a registry that records every batch it is sent.
type bridgeWorld struct {
	svc     *RegistryBridgeService
	orgs    map[string]*domain.Organization
	batches *[]domain.ContributionBatch
}

// tokenOf is the contributor token the bridge sends for the named organization.
func (w *bridgeWorld) tokenOf(name string) string {
	return generateContributorToken(w.orgs[name].ID, "test-secret-for-bridge")
}

// newBridgeWorld builds one organization per name. An organization's agent has
// the trust score 0.85 and two verified attestations of its tool server, one
// reporting a working connection and a passed health check and one reporting a
// failed connection, so a success rate counted from them is 0.5. The tool
// server's name and version carry the organization's name, so that a batch can
// be traced to the organization it was built from.
func newBridgeWorld(t *testing.T, optedIn map[string]bool) *bridgeWorld {
	t.Helper()

	batches := make([]domain.ContributionBatch, 0)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch domain.ContributionBatch
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&batch))
		batches = append(batches, batch)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(registry.Close)

	orgRepo := &mockOrgRepoForBridge{}
	agentRepo := &mockAgentRepoForBridge{}
	attestationRepo := &mockAttestationRepoForBridge{}
	mcpServerRepo := &mockMCPServerRepoForBridge{}
	auditLogRepo := &mockAuditLogRepoForBridge{}

	world := &bridgeWorld{orgs: make(map[string]*domain.Organization), batches: &batches}
	all := make([]*domain.Organization, 0, len(optedIn))
	for name, enabled := range optedIn {
		org := &domain.Organization{ID: uuid.New(), Name: name, IsActive: true, CommunityIntelligenceEnabled: enabled}
		world.orgs[name] = org
		all = append(all, org)
		orgRepo.On("GetByID", org.ID).Return(org, nil)

		agentID := uuid.New()
		serverID := uuid.New()
		agentRepo.On("GetByOrganization", org.ID).Return([]*domain.Agent{
			{ID: agentID, OrganizationID: org.ID, Name: "agent of " + name, TrustScore: 0.85},
		}, nil)
		attestationRepo.On("GetAttestationsByAgent", agentID).Return([]*domain.MCPAttestation{
			{
				ID: uuid.New(), MCPServerID: serverID, AgentID: &agentID, SignatureVerified: true, IsValid: true,
				AttestationData: domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: true},
			},
			{
				ID: uuid.New(), MCPServerID: serverID, AgentID: &agentID, SignatureVerified: true, IsValid: true,
				AttestationData: domain.AttestationPayload{ConnectionSuccessful: false, HealthCheckPassed: false},
			},
		}, nil)
		mcpServerRepo.On("GetByID", serverID).Return(&domain.MCPServer{
			ID: serverID, OrganizationID: org.ID,
			Name:    "server of " + name,
			Version: "version-of-" + name,
			URL:     "https://example.com/mcp",
		}, nil)
		auditLogRepo.On("GetByAgent", org.ID, agentID, 1000, 0).Return([]*domain.AuditLog{{ID: uuid.New()}}, nil)
	}
	orgRepo.On("ListAll").Return(all, nil)

	t.Setenv("REGISTRY_BRIDGE_SECRET", "test-secret-for-bridge")

	world.svc = NewRegistryBridgeService(orgRepo, agentRepo, attestationRepo, mcpServerRepo, auditLogRepo, registry.URL)
	return world
}

// Two organizations, one opted in: the registry receives one batch, and every
// event in it comes from the organization that said yes.
func TestAggregateAndPush_SendsOnlyForTheOrganizationThatOptedIn(t *testing.T) {
	world := newBridgeWorld(t, map[string]bool{"yes-org": true, "no-org": false})
	world.svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")

	assert.NoError(t, world.svc.AggregateAndPush(context.Background()))

	batches := *world.batches
	if !assert.Len(t, batches, 1, "one batch, for the one organization that opted in") {
		return
	}
	assert.Equal(t, world.tokenOf("yes-org"), batches[0].ContributorToken)
	assert.NotEqual(t, world.tokenOf("no-org"), batches[0].ContributorToken)

	if assert.Len(t, batches[0].Events, 1) {
		assert.Equal(t, "version-of-yes-org", batches[0].Events[0].Package.Version)
	}

	sent, err := json.Marshal(batches)
	assert.NoError(t, err)
	assert.NotContains(t, string(sent), "no-org", "nothing built from the organization that did not opt in is sent")
}

// With no organization opted in, the registry is not called at all.
func TestAggregateAndPush_NoOrganizationOptedInSendsNothing(t *testing.T) {
	world := newBridgeWorld(t, map[string]bool{"first-org": false, "second-org": false})
	world.svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")

	assert.NoError(t, world.svc.AggregateAndPush(context.Background()))
	assert.Empty(t, *world.batches)
}

// An inactive organization gets no batch even with its opt-in on.
func TestAggregateAndPush_InactiveOrganizationSendsNothing(t *testing.T) {
	world := newBridgeWorld(t, map[string]bool{"closed-org": true})
	world.svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")
	world.orgs["closed-org"].IsActive = false

	assert.NoError(t, world.svc.AggregateAndPush(context.Background()))
	assert.Empty(t, *world.batches)

	events, err := world.svc.buildOrgContribution(context.Background(), world.orgs["closed-org"].ID)
	assert.NoError(t, err)
	assert.Empty(t, events)
}

// Turning the setting off stops sending from the next batch.
func TestAggregateAndPush_TurningTheOptInOffStopsTheNextBatch(t *testing.T) {
	world := newBridgeWorld(t, map[string]bool{"yes-org": true})
	world.svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")

	assert.NoError(t, world.svc.AggregateAndPush(context.Background()))
	assert.Len(t, *world.batches, 1)

	world.orgs["yes-org"].CommunityIntelligenceEnabled = false

	assert.NoError(t, world.svc.AggregateAndPush(context.Background()))
	assert.Len(t, *world.batches, 1, "no second batch after the setting was turned off")
}

// buildOrgContribution reads the setting itself: handed an organization that
// has not opted in, it builds no event.
func TestBuildOrgContribution_SkipsAnOrganizationThatHasNotOptedIn(t *testing.T) {
	world := newBridgeWorld(t, map[string]bool{"yes-org": true, "no-org": false})
	world.svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")

	events, err := world.svc.buildOrgContribution(context.Background(), world.orgs["no-org"].ID)
	assert.NoError(t, err)
	assert.Empty(t, events)

	events, err = world.svc.buildOrgContribution(context.Background(), world.orgs["yes-org"].ID)
	assert.NoError(t, err)
	assert.Len(t, events, 1)
}

// The success rate is counted from the agent's verified attestations of the
// tool server. The agent's trust score, 0.85 here, is not sent in it.
func TestBuildOrgContribution_SuccessRateIsCountedAndIsNotTheTrustScore(t *testing.T) {
	world := newBridgeWorld(t, map[string]bool{"yes-org": true})
	world.svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")

	events, err := world.svc.buildOrgContribution(context.Background(), world.orgs["yes-org"].ID)
	assert.NoError(t, err)
	if !assert.Len(t, events, 1) {
		return
	}

	rate := events[0].BehaviorSummary.SuccessRate
	if assert.NotNil(t, rate) {
		assert.InDelta(t, 0.5, *rate, 0.0001, "one of the two counted attestations succeeded")
		assert.NotEqual(t, 0.85, *rate, "the trust score is not sent as the success rate")
	}

	sent, err := json.Marshal(events)
	assert.NoError(t, err)
	assert.NotContains(t, string(sent), "0.85")
}

// A tool server whose typed package fields are empty: the bridge as the server
// builds it finds no package identity, builds no event and sends no batch.
func TestAggregateAndPush_ServerWithoutPackageIdentityYieldsNoEvent(t *testing.T) {
	world := newBridgeWorld(t, map[string]bool{"yes-org": true})

	events, err := world.svc.buildOrgContribution(context.Background(), world.orgs["yes-org"].ID)
	assert.NoError(t, err)
	assert.Empty(t, events)

	assert.NoError(t, world.svc.AggregateAndPush(context.Background()))
	assert.Empty(t, *world.batches)
}

// An identity with an empty ecosystem or an empty name is no identity.
func TestBuildOrgContribution_HalfAPackageIdentityYieldsNoEvent(t *testing.T) {
	for _, identity := range [][2]string{{"npm", ""}, {"", "example-tool-server"}} {
		world := newBridgeWorld(t, map[string]bool{"yes-org": true})
		world.svc.packageIdentity = fixedPackageIdentity(identity[0], identity[1])

		events, err := world.svc.buildOrgContribution(context.Background(), world.orgs["yes-org"].ID)
		assert.NoError(t, err)
		assert.Empty(t, events)
	}
}

// A server whose typed package fields are empty has no package identity,
// whatever its name and URL say.
func TestToolServerPackageIdentity_NameAndURLGiveNone(t *testing.T) {
	for _, server := range []*domain.MCPServer{
		{},
		{Name: "mcp-server-github"},
		{Name: "@scope/package", URL: "https://www.npmjs.com/package/@scope/package", Version: "1.0.0"},
	} {
		ecosystem, name, ok := toolServerPackageIdentity(server)
		assert.False(t, ok)
		assert.Empty(t, ecosystem)
		assert.Empty(t, name)
	}
}

func TestCountedSuccessRate(t *testing.T) {
	verified := func(connected, healthy bool) *domain.MCPAttestation {
		return &domain.MCPAttestation{
			SignatureVerified: true,
			IsValid:           true,
			AttestationData:   domain.AttestationPayload{ConnectionSuccessful: connected, HealthCheckPassed: healthy},
		}
	}
	unverified := &domain.MCPAttestation{
		AttestationData: domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: true},
	}

	assert.Nil(t, countedSuccessRate(nil), "nothing counted, no rate")
	assert.Nil(t, countedSuccessRate([]*domain.MCPAttestation{unverified}), "an unverified attestation is not counted")

	rate := countedSuccessRate([]*domain.MCPAttestation{verified(true, true), verified(true, true), unverified})
	if assert.NotNil(t, rate) {
		assert.Equal(t, 1.0, *rate)
	}

	rate = countedSuccessRate([]*domain.MCPAttestation{
		verified(true, true), verified(true, false), verified(false, true), verified(false, false),
	})
	if assert.NotNil(t, rate) {
		assert.Equal(t, 0.25, *rate, "a success needs a working connection and a passed health check")
	}
}

// With nothing counted the event has no successRate key at all, so a reader of
// the batch cannot take a missing rate for a rate of zero.
func TestBehaviorSummary_SuccessRateIsLeftOutWhenNothingWasCounted(t *testing.T) {
	without, err := json.Marshal(domain.BehaviorSummary{Interactions: 4})
	assert.NoError(t, err)
	assert.NotContains(t, string(without), "successRate")

	zero := 0.0
	with, err := json.Marshal(domain.BehaviorSummary{Interactions: 4, SuccessRate: &zero})
	assert.NoError(t, err)
	assert.Contains(t, string(with), `"successRate":0`)
}

// GetByOrganizationFiltered filters and pages GetByOrganization for tests.
func (m *mockAgentRepoForBridge) GetByOrganizationFiltered(orgID uuid.UUID, filter domain.AgentListFilter, limit, offset int) ([]*domain.Agent, int, error) {
	agents, err := m.GetByOrganization(orgID)
	if err != nil {
		return nil, 0, err
	}
	page, total := filter.Page(agents, limit, offset)
	return page, total, nil
}

// GetByOrganizationPaged pages over GetByOrganization for tests.
func (m *mockAgentRepoForBridge) GetByOrganizationPaged(orgID uuid.UUID, limit, offset int) ([]*domain.Agent, int, error) {
	agents, err := m.GetByOrganization(orgID)
	if err != nil {
		return nil, 0, err
	}
	total := len(agents)
	if limit > 0 {
		if offset >= len(agents) {
			agents = nil
		} else {
			agents = agents[offset:]
		}
		if len(agents) > limit {
			agents = agents[:limit]
		}
	}
	return agents, total, nil
}

// An attestation that was revoked or invalidated is not counted in the success
// rate: it is left out of both the outcomes counted and the successes, as it
// is left out of scanSummary.passed.
func TestCountedSuccessRate_LeavesOutAnAttestationThatIsNoLongerValid(t *testing.T) {
	attestation := func(valid, succeeded bool) *domain.MCPAttestation {
		return &domain.MCPAttestation{
			SignatureVerified: true,
			IsValid:           valid,
			AttestationData:   domain.AttestationPayload{ConnectionSuccessful: succeeded, HealthCheckPassed: succeeded},
		}
	}

	rate := countedSuccessRate([]*domain.MCPAttestation{attestation(true, true), attestation(false, false)})
	if assert.NotNil(t, rate) {
		assert.Equal(t, 1.0, *rate, "the invalidated failure is not counted")
	}

	rate = countedSuccessRate([]*domain.MCPAttestation{
		attestation(true, false), attestation(false, true), attestation(false, true),
	})
	if assert.NotNil(t, rate) {
		assert.Equal(t, 0.0, *rate, "the invalidated successes are not counted")
	}

	assert.Nil(t, countedSuccessRate([]*domain.MCPAttestation{attestation(false, true), attestation(false, false)}),
		"with every attestation invalidated nothing is counted and there is no rate")
}

// An agent whose attestations of a tool server were all revoked: the event has
// no success rate, and none of them is among those passed.
func TestBuildOrgContribution_RevokedAttestationsAreNotInTheSuccessRate(t *testing.T) {
	orgID, agentID, serverID := uuid.New(), uuid.New(), uuid.New()

	agentRepo := &mockAgentRepoForBridge{}
	agentRepo.On("GetByOrganization", orgID).Return([]*domain.Agent{{ID: agentID, OrganizationID: orgID}}, nil)

	revoked := func() *domain.MCPAttestation {
		return &domain.MCPAttestation{
			ID: uuid.New(), MCPServerID: serverID, AgentID: &agentID, SignatureVerified: true, IsValid: false,
			AttestationData: domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: true},
		}
	}
	attestationRepo := &mockAttestationRepoForBridge{}
	attestationRepo.On("GetAttestationsByAgent", agentID).Return([]*domain.MCPAttestation{revoked(), revoked()}, nil)

	mcpServerRepo := &mockMCPServerRepoForBridge{}
	mcpServerRepo.On("GetByID", serverID).Return(&domain.MCPServer{ID: serverID, OrganizationID: orgID}, nil)

	auditLogRepo := &mockAuditLogRepoForBridge{}
	auditLogRepo.On("GetByAgent", orgID, agentID, 1000, 0).Return([]*domain.AuditLog{}, nil)

	svc := NewRegistryBridgeService(optedInOrgRepo(orgID), agentRepo, attestationRepo, mcpServerRepo, auditLogRepo, "http://registry.invalid")
	svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")
	events, err := svc.buildOrgContribution(context.Background(), orgID)
	assert.NoError(t, err)
	if !assert.Len(t, events, 1) {
		return
	}

	assert.Nil(t, events[0].BehaviorSummary.SuccessRate, "no attestation is counted, so there is no rate")
	if assert.NotNil(t, events[0].ScanSummary) {
		assert.Equal(t, 2, events[0].ScanSummary.TotalChecks)
		assert.Equal(t, 0, events[0].ScanSummary.Passed)
	}

	sent, err := json.Marshal(events)
	assert.NoError(t, err)
	assert.NotContains(t, string(sent), "successRate")
}

// A tool server's package identity is its two typed fields, and both are
// needed. The name and the URL of the server are not read.
func TestToolServerPackageIdentity_ReadsTheTypedFields(t *testing.T) {
	ecosystem, name, ok := toolServerPackageIdentity(&domain.MCPServer{
		Name:             "Ops team GitHub server",
		URL:              "https://www.npmjs.com/package/another-package",
		PackageEcosystem: domain.MCPPackageEcosystemPyPI,
		PackageName:      "example-tool-server",
	})
	assert.True(t, ok)
	assert.Equal(t, "pypi", ecosystem)
	assert.Equal(t, "example-tool-server", name)

	for _, server := range []*domain.MCPServer{
		nil,
		{Name: "example-tool-server", PackageEcosystem: domain.MCPPackageEcosystemNPM},
		{Name: "example-tool-server", PackageName: "example-tool-server"},
	} {
		ecosystem, name, ok := toolServerPackageIdentity(server)
		assert.False(t, ok)
		assert.Empty(t, ecosystem)
		assert.Empty(t, name)
	}
}

// The bridge as the server builds it sends the typed package fields of a tool
// server, and never the name an operator typed for it.
func TestAggregateAndPush_SendsTheTypedPackageFieldsOfAToolServer(t *testing.T) {
	orgID, agentID, serverID := uuid.New(), uuid.New(), uuid.New()

	batches := make([]domain.ContributionBatch, 0)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch domain.ContributionBatch
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&batch))
		batches = append(batches, batch)
		w.WriteHeader(http.StatusOK)
	}))
	defer registry.Close()

	org := &domain.Organization{ID: orgID, IsActive: true, CommunityIntelligenceEnabled: true}
	orgRepo := &mockOrgRepoForBridge{}
	orgRepo.On("ListAll").Return([]*domain.Organization{org}, nil)
	orgRepo.On("GetByID", orgID).Return(org, nil)

	agentRepo := &mockAgentRepoForBridge{}
	agentRepo.On("GetByOrganization", orgID).Return([]*domain.Agent{{ID: agentID, OrganizationID: orgID}}, nil)

	attestationRepo := &mockAttestationRepoForBridge{}
	attestationRepo.On("GetAttestationsByAgent", agentID).Return([]*domain.MCPAttestation{{
		ID: uuid.New(), MCPServerID: serverID, AgentID: &agentID, SignatureVerified: true, IsValid: true,
		AttestationData: domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: true},
	}}, nil)

	mcpServerRepo := &mockMCPServerRepoForBridge{}
	mcpServerRepo.On("GetByID", serverID).Return(&domain.MCPServer{
		ID: serverID, OrganizationID: orgID,
		Name:             "Ops team GitHub server",
		URL:              "https://example.com/mcp",
		Version:          "1.2.0",
		PackageEcosystem: domain.MCPPackageEcosystemNPM,
		PackageName:      "@modelcontextprotocol/server-github",
	}, nil)

	auditLogRepo := &mockAuditLogRepoForBridge{}
	auditLogRepo.On("GetByAgent", orgID, agentID, 1000, 0).Return([]*domain.AuditLog{}, nil)

	t.Setenv("REGISTRY_BRIDGE_SECRET", "test-secret-for-bridge")

	svc := NewRegistryBridgeService(orgRepo, agentRepo, attestationRepo, mcpServerRepo, auditLogRepo, registry.URL)
	assert.NoError(t, svc.AggregateAndPush(context.Background()))

	if !assert.Len(t, batches, 1) || !assert.Len(t, batches[0].Events, 1) {
		return
	}
	pkg := batches[0].Events[0].Package
	if assert.NotNil(t, pkg) {
		assert.Equal(t, "npm", pkg.Ecosystem)
		assert.Equal(t, "@modelcontextprotocol/server-github", pkg.Name)
		assert.Equal(t, "1.2.0", pkg.Version)
	}

	sent, err := json.Marshal(batches)
	assert.NoError(t, err)
	assert.NotContains(t, string(sent), "Ops team GitHub server")
	assert.NotContains(t, string(sent), "example.com")
}

// Reaching its expiry time does not mark an attestation invalid, and the
// bridge does not compare the expiry time: an expired attestation that was not
// revoked or invalidated is counted in the success rate and among those passed.
func TestBuildOrgContribution_AnExpiredAttestationThatWasNotInvalidatedIsCounted(t *testing.T) {
	orgID, agentID, serverID := uuid.New(), uuid.New(), uuid.New()

	agentRepo := &mockAgentRepoForBridge{}
	agentRepo.On("GetByOrganization", orgID).Return([]*domain.Agent{{ID: agentID, OrganizationID: orgID}}, nil)

	attestation := func(expiresAt time.Time) *domain.MCPAttestation {
		return &domain.MCPAttestation{
			ID: uuid.New(), MCPServerID: serverID, AgentID: &agentID, SignatureVerified: true, IsValid: true,
			ExpiresAt:       expiresAt,
			AttestationData: domain.AttestationPayload{ConnectionSuccessful: true, HealthCheckPassed: true},
		}
	}
	attestationRepo := &mockAttestationRepoForBridge{}
	attestationRepo.On("GetAttestationsByAgent", agentID).Return([]*domain.MCPAttestation{
		attestation(time.Now().Add(-24 * time.Hour)),
		attestation(time.Now().Add(24 * time.Hour)),
	}, nil)

	mcpServerRepo := &mockMCPServerRepoForBridge{}
	mcpServerRepo.On("GetByID", serverID).Return(&domain.MCPServer{ID: serverID, OrganizationID: orgID}, nil)

	auditLogRepo := &mockAuditLogRepoForBridge{}
	auditLogRepo.On("GetByAgent", orgID, agentID, 1000, 0).Return([]*domain.AuditLog{}, nil)

	svc := NewRegistryBridgeService(optedInOrgRepo(orgID), agentRepo, attestationRepo, mcpServerRepo, auditLogRepo, "http://registry.invalid")
	svc.packageIdentity = fixedPackageIdentity("npm", "example-tool-server")
	events, err := svc.buildOrgContribution(context.Background(), orgID)
	assert.NoError(t, err)
	if !assert.Len(t, events, 1) {
		return
	}

	if assert.NotNil(t, events[0].BehaviorSummary.SuccessRate) {
		assert.Equal(t, 1.0, *events[0].BehaviorSummary.SuccessRate)
	}
	if assert.NotNil(t, events[0].ScanSummary) {
		assert.Equal(t, 2, events[0].ScanSummary.TotalChecks)
		assert.Equal(t, 2, events[0].ScanSummary.Passed, "the expired attestation is among those passed")
	}
}
