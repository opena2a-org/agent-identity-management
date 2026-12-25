package application

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// MockCapabilityRepository for testing
type MockCapabilityRepository struct {
	mock.Mock
}

func (m *MockCapabilityRepository) CreateCapability(capability *domain.AgentCapability) error {
	args := m.Called(capability)
	return args.Error(0)
}

func (m *MockCapabilityRepository) GetCapabilityByID(id uuid.UUID) (*domain.AgentCapability, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.AgentCapability), args.Error(1)
}

func (m *MockCapabilityRepository) GetCapabilitiesByAgentID(agentID uuid.UUID) ([]*domain.AgentCapability, error) {
	args := m.Called(agentID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AgentCapability), args.Error(1)
}

func (m *MockCapabilityRepository) GetActiveCapabilitiesByAgentID(agentID uuid.UUID) ([]*domain.AgentCapability, error) {
	args := m.Called(agentID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AgentCapability), args.Error(1)
}

func (m *MockCapabilityRepository) RevokeCapability(id uuid.UUID, revokedAt time.Time) error {
	args := m.Called(id, revokedAt)
	return args.Error(0)
}

func (m *MockCapabilityRepository) SetHoneytoken(id uuid.UUID, honeytoken bool) error {
	args := m.Called(id, honeytoken)
	return args.Error(0)
}

func (m *MockCapabilityRepository) DeleteCapability(id uuid.UUID) error {
	args := m.Called(id)
	return args.Error(0)
}

func (m *MockCapabilityRepository) CreateViolation(violation *domain.CapabilityViolation) error {
	args := m.Called(violation)
	return args.Error(0)
}

func (m *MockCapabilityRepository) GetViolationByID(id uuid.UUID) (*domain.CapabilityViolation, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.CapabilityViolation), args.Error(1)
}

func (m *MockCapabilityRepository) GetViolationsByAgentID(agentID uuid.UUID, limit, offset int) ([]*domain.CapabilityViolation, int, error) {
	args := m.Called(agentID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Int(1), args.Error(2)
	}
	return args.Get(0).([]*domain.CapabilityViolation), args.Int(1), args.Error(2)
}

func (m *MockCapabilityRepository) GetRecentViolations(orgID uuid.UUID, minutes int) ([]*domain.CapabilityViolation, error) {
	args := m.Called(orgID, minutes)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.CapabilityViolation), args.Error(1)
}

func (m *MockCapabilityRepository) GetViolationsByOrganization(orgID uuid.UUID, limit, offset int) ([]*domain.CapabilityViolation, int, error) {
	args := m.Called(orgID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Int(1), args.Error(2)
	}
	return args.Get(0).([]*domain.CapabilityViolation), args.Int(1), args.Error(2)
}

func (m *MockCapabilityRepository) CreateCapabilityDefinition(def *domain.CapabilityDefinition) error {
	args := m.Called(def)
	return args.Error(0)
}

func (m *MockCapabilityRepository) GetCapabilityDefinitions(orgID uuid.UUID) ([]*domain.CapabilityDefinition, error) {
	args := m.Called(orgID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.CapabilityDefinition), args.Error(1)
}

func (m *MockCapabilityRepository) GetCapabilityDefinitionByID(id uuid.UUID) (*domain.CapabilityDefinition, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.CapabilityDefinition), args.Error(1)
}

func (m *MockCapabilityRepository) UpdateCapabilityDefinition(def *domain.CapabilityDefinition) error {
	args := m.Called(def)
	return args.Error(0)
}

func (m *MockCapabilityRepository) DeleteCapabilityDefinition(id uuid.UUID) error {
	args := m.Called(id)
	return args.Error(0)
}

func (m *MockCapabilityRepository) GetCapabilityDefinition(namespace, action string, orgID *uuid.UUID) (*domain.CapabilityDefinition, error) {
	args := m.Called(namespace, action, orgID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.CapabilityDefinition), args.Error(1)
}

func (m *MockCapabilityRepository) ListCapabilityDefinitions(orgID *uuid.UUID) ([]*domain.CapabilityDefinition, error) {
	args := m.Called(orgID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.CapabilityDefinition), args.Error(1)
}

// Note: AgentServiceMockTrustScoreRepository and MockAPIKeyRepository
// are defined in other test files (agent_service_test.go, auth_service_test.go)

// AgentServiceMockAuditLogRepository mocks the audit log repository
type AgentServiceMockAuditLogRepository struct {
	mock.Mock
}

func (m *AgentServiceMockAuditLogRepository) Create(log *domain.AuditLog) error {
	args := m.Called(log)
	return args.Error(0)
}

func (m *AgentServiceMockAuditLogRepository) GetByID(id uuid.UUID) (*domain.AuditLog, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) GetByAgent(orgID, agentID uuid.UUID, limit, offset int) ([]*domain.AuditLog, error) {
	args := m.Called(orgID, agentID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) GetByOrganization(orgID uuid.UUID, limit, offset int) ([]*domain.AuditLog, error) {
	args := m.Called(orgID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) GetByUser(orgID, userID uuid.UUID, limit, offset int) ([]*domain.AuditLog, error) {
	args := m.Called(orgID, userID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) List(limit, offset int) ([]*domain.AuditLog, error) {
	args := m.Called(limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) GetByResource(orgID uuid.UUID, resourceType string, resourceID uuid.UUID) ([]*domain.AuditLog, error) {
	args := m.Called(orgID, resourceType, resourceID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) Search(query string, limit, offset int) ([]*domain.AuditLog, error) {
	args := m.Called(query, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) CountActionsByAgentInTimeWindow(agentID uuid.UUID, action domain.AuditAction, windowMinutes int) (int, error) {
	args := m.Called(agentID, action, windowMinutes)
	return args.Int(0), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) GetRecentActionsByAgent(agentID uuid.UUID, limit int) ([]*domain.AuditLog, error) {
	args := m.Called(agentID, limit)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

func (m *AgentServiceMockAuditLogRepository) GetAgentActionsByIPAddress(agentID uuid.UUID, ipAddress string, limit int) ([]*domain.AuditLog, error) {
	args := m.Called(agentID, ipAddress, limit)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.AuditLog), args.Error(1)
}

// TrustCalcMockAgentRepository mocks the AgentRepository for trust calculator tests
type TrustCalcMockAgentRepository struct {
	mock.Mock
}

func (m *TrustCalcMockAgentRepository) Create(agent *domain.Agent) error {
	args := m.Called(agent)
	return args.Error(0)
}

func (m *TrustCalcMockAgentRepository) GetByID(id uuid.UUID) (*domain.Agent, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Agent), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) GetByName(orgID uuid.UUID, name string) (*domain.Agent, error) {
	args := m.Called(orgID, name)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Agent), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) GetByOrganization(orgID uuid.UUID) ([]*domain.Agent, error) {
	args := m.Called(orgID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Agent), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) List(limit, offset int) ([]*domain.Agent, error) {
	args := m.Called(limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Agent), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) ListRevokedIDs(limit, offset int) ([]uuid.UUID, error) {
	args := m.Called(limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]uuid.UUID), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) SuspendAgentsWithExpiredKeys(now time.Time) ([]uuid.UUID, error) {
	args := m.Called(now)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]uuid.UUID), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) Update(agent *domain.Agent) error {
	args := m.Called(agent)
	return args.Error(0)
}

func (m *TrustCalcMockAgentRepository) Delete(id uuid.UUID) error {
	args := m.Called(id)
	return args.Error(0)
}

func (m *TrustCalcMockAgentRepository) UpdateTrustScore(agentID uuid.UUID, score float64) error {
	args := m.Called(agentID, score)
	return args.Error(0)
}

func (m *TrustCalcMockAgentRepository) MarkAsCompromised(agentID uuid.UUID) error {
	args := m.Called(agentID)
	return args.Error(0)
}

func (m *TrustCalcMockAgentRepository) UpdateLastActive(ctx context.Context, agentID uuid.UUID) error {
	args := m.Called(ctx, agentID)
	return args.Error(0)
}

func (m *TrustCalcMockAgentRepository) UpdateHeartbeat(ctx context.Context, agentID uuid.UUID) (time.Time, error) {
	args := m.Called(ctx, agentID)
	return args.Get(0).(time.Time), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) UpdateLastCapabilityCheck(ctx context.Context, agentID uuid.UUID) (time.Time, error) {
	args := m.Called(ctx, agentID)
	return args.Get(0).(time.Time), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) IncrementViolationCount(agentID uuid.UUID) error {
	args := m.Called(agentID)
	return args.Error(0)
}

func (m *TrustCalcMockAgentRepository) GetStaleAgents(ctx context.Context, staleSince time.Time) ([]*domain.Agent, error) {
	args := m.Called(ctx, staleSince)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Agent), args.Error(1)
}

func (m *TrustCalcMockAgentRepository) GetByIDs(ctx context.Context, callerOrgID uuid.UUID, ids []uuid.UUID) ([]*domain.Agent, error) {
	args := m.Called(ctx, ids)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Agent), args.Error(1)
}

// TrustCalcMockAlertRepository mocks the AlertRepository for trust calculator tests
type TrustCalcMockAlertRepository struct {
	mock.Mock
}

func (m *TrustCalcMockAlertRepository) Create(alert *domain.Alert) error {
	args := m.Called(alert)
	return args.Error(0)
}

func (m *TrustCalcMockAlertRepository) GetByID(id uuid.UUID) (*domain.Alert, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Alert), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) GetByOrganization(orgID uuid.UUID, limit, offset int) ([]*domain.Alert, error) {
	args := m.Called(orgID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Alert), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) CountByOrganization(orgID uuid.UUID) (int, error) {
	args := m.Called(orgID)
	return args.Int(0), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) GetUnacknowledged(orgID uuid.UUID) ([]*domain.Alert, error) {
	args := m.Called(orgID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Alert), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) GetByResourceID(resourceID uuid.UUID, limit, offset int) ([]*domain.Alert, error) {
	args := m.Called(resourceID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Alert), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) GetUnacknowledgedByResourceID(resourceID uuid.UUID) ([]*domain.Alert, error) {
	args := m.Called(resourceID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Alert), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) CreateCoalesced(alert *domain.Alert, since, seenAt time.Time) (bool, error) {
	args := m.Called(alert, since, seenAt)
	return args.Bool(0), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) Acknowledge(id, userID uuid.UUID) error {
	args := m.Called(id, userID)
	return args.Error(0)
}

func (m *TrustCalcMockAlertRepository) Delete(id uuid.UUID) error {
	args := m.Called(id)
	return args.Error(0)
}

func (m *TrustCalcMockAlertRepository) GetByOrganizationFiltered(orgID uuid.UUID, status string, limit, offset int) ([]*domain.Alert, error) {
	args := m.Called(orgID, status, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Alert), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) CountByOrganizationFiltered(orgID uuid.UUID, status string) (int, error) {
	args := m.Called(orgID, status)
	return args.Int(0), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) BulkAcknowledge(orgID uuid.UUID, userID uuid.UUID) (int, error) {
	args := m.Called(orgID, userID)
	return args.Int(0), args.Error(1)
}

func (m *TrustCalcMockAlertRepository) CountBySeverity(orgID uuid.UUID, status string) (critical, high, warning, info int, err error) {
	args := m.Called(orgID, status)
	return args.Int(0), args.Int(1), args.Int(2), args.Int(3), args.Error(4)
}

// Helper function to generate a valid X.509 certificate
func generateValidCertificate() string {
	// Generate RSA private key
	privateKey, _ := rsa.GenerateKey(rand.Reader, 2048)

	// Create certificate template
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			Organization: []string{"Test Agent"},
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	// Create certificate
	certBytes, _ := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)

	// Encode to PEM
	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certBytes,
	})

	return string(certPEM)
}

// Helper function to generate an expired certificate
func generateExpiredCertificate() string {
	privateKey, _ := rsa.GenerateKey(rand.Reader, 2048)

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			Organization: []string{"Test Agent"},
		},
		NotBefore:             time.Now().Add(-365 * 24 * time.Hour),
		NotAfter:              time.Now().Add(-1 * time.Hour), // Expired
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	certBytes, _ := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certBytes,
	})

	return string(certPEM)
}

// ============================================================================
// TEST: Weight Validation
// ============================================================================

func TestTrustCalculator_WeightsSum(t *testing.T) {
	// The weights Calculate uses: nine factors, each positive, totaling 1.0
	// (100%) as the formula in Calculate documents.
	require.Len(t, trustFactorWeights, 9, "the trust score has nine factors")

	sum := 0.0
	for factor, w := range trustFactorWeights {
		assert.Greater(t, w, 0.0, "weight of factor %q must be positive", factor)
		sum += w
	}

	assert.InDelta(t, 1.0, sum, 1e-9, "weights must sum to 1.0")
}

// ============================================================================
// TEST: Calculate() - Full Algorithm
// ============================================================================

func TestTrustCalculator_Calculate_AllFactorsPerfectScore(t *testing.T) {
	// Setup mocks
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)
	mockAPIKeyRepo := new(MockAPIKeyRepository)
	mockAuditRepo := new(AgentServiceMockAuditLogRepository)
	mockCapabilityRepo := new(MockCapabilityRepository)
	mockAgentRepo := new(TrustCalcMockAgentRepository)
	mockAlertRepo := new(TrustCalcMockAlertRepository)

	calculator := NewTrustCalculator(mockTrustRepo, mockAPIKeyRepo, mockAuditRepo, mockCapabilityRepo, mockAgentRepo, mockAlertRepo)

	// Create agent with perfect conditions
	validCert := generateValidCertificate()
	agent := &domain.Agent{
		ID:               uuid.New(),
		Status:           domain.AgentStatusVerified,
		PublicKey:        &validCert,
		CertificateURL:   "https://example.com/cert.pem",
		RepositoryURL:    "https://github.com/test/repo",
		DocumentationURL: "https://docs.example.com",
		Description:      "This is a comprehensive description that is definitely longer than 50 characters to ensure proper scoring.",
		UpdatedAt:        time.Now().Add(-15 * 24 * time.Hour),  // Updated recently
		CreatedAt:        time.Now().Add(-200 * 24 * time.Hour), // Old enough for max age score
		Version:          "1.0.0",
	}

	// Mock no capabilities (neutral risk) - may be called multiple times by different factors
	mockCapabilityRepo.On("GetActiveCapabilitiesByAgentID", agent.ID).Return([]*domain.AgentCapability{}, nil).Maybe()
	mockCapabilityRepo.On("GetViolationsByAgentID", agent.ID, 500, 0).Return([]*domain.CapabilityViolation{}, 0, nil).Maybe()
	// Mock no alerts for this agent
	mockAlertRepo.On("GetUnacknowledgedByResourceID", agent.ID).Return([]*domain.Alert{}, nil).Maybe()
	mockAlertRepo.On("GetByResourceID", agent.ID, 100, 0).Return([]*domain.Alert{}, nil).Maybe()

	// Calculate trust score
	score, err := calculator.Calculate(agent)

	assert.NoError(t, err)
	assert.NotNil(t, score)
	assert.GreaterOrEqual(t, score.Score, 0.0)
	assert.LessOrEqual(t, score.Score, 1.0)
	assert.Equal(t, agent.ID, score.AgentID)
	assert.NotZero(t, score.LastCalculated)

	// Verify individual factors are within range
	assert.GreaterOrEqual(t, score.Factors.VerificationStatus, 0.0)
	assert.LessOrEqual(t, score.Factors.VerificationStatus, 1.0)
	assert.GreaterOrEqual(t, score.Factors.Uptime, 0.0)
	assert.LessOrEqual(t, score.Factors.Uptime, 1.0)
	assert.GreaterOrEqual(t, score.Factors.SuccessRate, 0.0)
	assert.LessOrEqual(t, score.Factors.SuccessRate, 1.0)
}

func TestTrustCalculator_Calculate_MinimalAgent(t *testing.T) {
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)
	mockAPIKeyRepo := new(MockAPIKeyRepository)
	mockAuditRepo := new(AgentServiceMockAuditLogRepository)
	mockCapabilityRepo := new(MockCapabilityRepository)
	mockAgentRepo := new(TrustCalcMockAgentRepository)
	mockAlertRepo := new(TrustCalcMockAlertRepository)

	calculator := NewTrustCalculator(mockTrustRepo, mockAPIKeyRepo, mockAuditRepo, mockCapabilityRepo, mockAgentRepo, mockAlertRepo)

	// Create minimal agent (pending status, no cert, no docs)
	agent := &domain.Agent{
		ID:        uuid.New(),
		Status:    domain.AgentStatusPending,
		UpdatedAt: time.Now(),
		CreatedAt: time.Now(),
	}

	mockCapabilityRepo.On("GetActiveCapabilitiesByAgentID", agent.ID).Return([]*domain.AgentCapability{}, nil).Maybe()
	mockCapabilityRepo.On("GetViolationsByAgentID", agent.ID, 500, 0).Return([]*domain.CapabilityViolation{}, 0, nil).Maybe()
	mockAlertRepo.On("GetUnacknowledgedByResourceID", agent.ID).Return([]*domain.Alert{}, nil).Maybe()
	mockAlertRepo.On("GetByResourceID", agent.ID, 100, 0).Return([]*domain.Alert{}, nil).Maybe()

	score, err := calculator.Calculate(agent)

	assert.NoError(t, err)
	assert.NotNil(t, score)
	assert.GreaterOrEqual(t, score.Score, 0.0)
	assert.LessOrEqual(t, score.Score, 1.0)

	// Verify agent with pending status has lower verification status factor
	assert.Equal(t, 0.3, score.Factors.VerificationStatus, "Pending agents should have verification status of 0.3")
}

// ============================================================================
// TEST: calculateVerificationStatus()
// ============================================================================

func TestTrustCalculator_VerificationStatus_Verified(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{Status: domain.AgentStatusVerified}
	score := calculator.calculateVerificationStatus(agent)

	assert.Equal(t, 1.0, score, "Verified agents should get score of 1.0")
}

func TestTrustCalculator_VerificationStatus_Pending(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{Status: domain.AgentStatusPending}
	score := calculator.calculateVerificationStatus(agent)

	assert.Equal(t, 0.3, score, "Pending agents should get score of 0.3")
}

func TestTrustCalculator_VerificationStatus_Suspended(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{Status: domain.AgentStatusSuspended}
	score := calculator.calculateVerificationStatus(agent)

	assert.Equal(t, 0.1, score, "Suspended agents should get score of 0.1")
}

func TestTrustCalculator_VerificationStatus_Revoked(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{Status: domain.AgentStatusRevoked}
	score := calculator.calculateVerificationStatus(agent)

	assert.Equal(t, 0.0, score, "Revoked agents should get score of 0.0")
}

func TestTrustCalculator_VerificationStatus_Unknown(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{Status: "unknown"}
	score := calculator.calculateVerificationStatus(agent)

	assert.Equal(t, 0.3, score, "Unknown status should default to 0.3")
}

// ===========================
// Constructor Tests
// ===========================

func TestNewTrustCalculator(t *testing.T) {
	calculator := NewTrustCalculator(nil, nil, nil, nil, nil, nil)

	assert.NotNil(t, calculator)
	assert.Nil(t, calculator.trustScoreRepo)
	assert.Nil(t, calculator.apiKeyRepo)
	assert.Nil(t, calculator.auditRepo)
	assert.Nil(t, calculator.capabilityRepo)
	assert.Nil(t, calculator.agentRepo)
	assert.Nil(t, calculator.alertRepo)
}

func TestNewTrustCalculatorWithVerification(t *testing.T) {
	calculator := NewTrustCalculatorWithVerification(nil, nil, nil, nil, nil, nil, nil)

	assert.NotNil(t, calculator)
	assert.Nil(t, calculator.verificationEventRepo)
	assert.Nil(t, calculator.trustScoreRepo)
	assert.Nil(t, calculator.apiKeyRepo)
	assert.Nil(t, calculator.auditRepo)
	assert.Nil(t, calculator.capabilityRepo)
	assert.Nil(t, calculator.agentRepo)
	assert.Nil(t, calculator.alertRepo)
}

// ===========================
// Calculate Age Tests
// ===========================

func TestTrustCalculator_CalculateAge_NewAgent(t *testing.T) {
	calculator := &TrustCalculator{}
	now := time.Now()

	agent := &domain.Agent{
		ID:        uuid.New(),
		CreatedAt: now.Add(-time.Hour), // 1 hour old
	}

	age := calculator.calculateAge(agent)

	// New agents should have lower age score
	assert.True(t, age >= 0.0 && age <= 1.0, "Age should be between 0 and 1")
	assert.True(t, age < 0.5, "Very new agent should have low age score")
}

func TestTrustCalculator_CalculateAge_OldAgent(t *testing.T) {
	calculator := &TrustCalculator{}
	now := time.Now()

	agent := &domain.Agent{
		ID:        uuid.New(),
		CreatedAt: now.AddDate(-1, 0, 0), // 1 year old
	}

	age := calculator.calculateAge(agent)

	// Old agents should have higher age score (closer to 1.0)
	assert.True(t, age >= 0.5, "Old agents should have higher age score")
	assert.True(t, age <= 1.0, "Age should not exceed 1.0")
}

// ===========================
// Calculate Compliance Tests
// ===========================

func TestTrustCalculator_CalculateCompliance_NoViolations(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{
		ID: uuid.New(),
	}

	compliance, reason := calculator.calculateCompliance(agent)

	// Agent with no violations should have high compliance
	assert.True(t, compliance >= 0.0 && compliance <= 1.0, "Compliance should be valid range")
	// Un-wired snapshot repo excludes the factor from the composite (AIP §6.1)
	assert.Equal(t, exclReasonNotWired, reason)
}

// ===========================
// Calculate Drift Detection Tests
// ===========================

func TestTrustCalculator_CalculateDriftDetection_Default(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{
		ID: uuid.New(),
	}

	drift, reason := calculator.calculateDriftDetection(agent)

	// Without drift repo, should return baseline
	assert.True(t, drift >= 0.0 && drift <= 1.0, "Drift detection should be valid")
	// Un-wired alert repo excludes the factor from the composite (AIP §6.1)
	assert.Equal(t, exclReasonNotWired, reason)
}

// ===========================
// Calculate User Feedback Tests
// ===========================

func TestTrustCalculator_CalculateUserFeedback_Baseline(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{
		ID: uuid.New(),
	}

	feedback, reason := calculator.calculateUserFeedback(agent)

	// Placeholder value stays neutral; the factor itself is excluded from the
	// composite when no feedback repository is wired (AIP §6.1)
	assert.Equal(t, 0.5, feedback, "User feedback placeholder should be neutral 0.5 when no feedback repo is configured")
	assert.Equal(t, exclReasonNotWired, reason)
}

// MockUserFeedbackRepository mocks domain.UserFeedbackRepository for trust calculator tests
type MockUserFeedbackRepository struct {
	mock.Mock
}

func (m *MockUserFeedbackRepository) Create(feedback *domain.UserFeedback) error {
	args := m.Called(feedback)
	return args.Error(0)
}

func (m *MockUserFeedbackRepository) GetByAgentID(agentID uuid.UUID, limit, offset int) ([]*domain.UserFeedback, error) {
	args := m.Called(agentID, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.UserFeedback), args.Error(1)
}

func (m *MockUserFeedbackRepository) GetStats(agentID uuid.UUID) (*domain.UserFeedbackStats, error) {
	args := m.Called(agentID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.UserFeedbackStats), args.Error(1)
}

func TestTrustCalculator_CalculateUserFeedback_Formula(t *testing.T) {
	agentID := uuid.New()
	agent := &domain.Agent{ID: agentID}

	cases := []struct {
		name  string
		stats *domain.UserFeedbackStats
		want  float64
	}{
		// The Total==0 case is covered by _NoData_Excluded below (excluded, not scored).
		{"sustained negatives (>5) -> 0.0", &domain.UserFeedbackStats{Total: 6, NegativeCount: 6}, 0.0},
		{"some negatives (>2) -> 0.5", &domain.UserFeedbackStats{Total: 4, NegativeCount: 3}, 0.5},
		{"strong positives (>10) -> 1.0", &domain.UserFeedbackStats{Total: 11, PositiveCount: 11}, 1.0},
		{"mild positive / mixed -> 0.75", &domain.UserFeedbackStats{Total: 3, PositiveCount: 2, NeutralCount: 1}, 0.75},
		// Negatives dominate: many positives AND many negatives must NOT reward.
		{"many positives but >5 negatives -> 0.0", &domain.UserFeedbackStats{Total: 20, PositiveCount: 14, NegativeCount: 6}, 0.0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := new(MockUserFeedbackRepository)
			repo.On("GetStats", agentID).Return(tc.stats, nil)

			calc := &TrustCalculator{}
			calc.SetUserFeedbackRepo(repo)

			got, reason := calc.calculateUserFeedback(agent)
			assert.Equal(t, tc.want, got, tc.name)
			assert.Empty(t, reason, "scored feedback must be included in the composite")
		})
	}
}

func TestTrustCalculator_CalculateUserFeedback_NoData_Excluded(t *testing.T) {
	agentID := uuid.New()
	agent := &domain.Agent{ID: agentID}

	repo := new(MockUserFeedbackRepository)
	repo.On("GetStats", agentID).Return(&domain.UserFeedbackStats{Total: 0}, nil)

	calc := &TrustCalculator{}
	calc.SetUserFeedbackRepo(repo)

	// Zero feedback rows = no data: excluded from the composite (AIP §6.1).
	got, reason := calc.calculateUserFeedback(agent)
	assert.Equal(t, 0.5, got)
	assert.Equal(t, exclReasonNoData, reason)
}

func TestTrustCalculator_CalculateUserFeedback_RepoError_Excluded(t *testing.T) {
	agentID := uuid.New()
	agent := &domain.Agent{ID: agentID}

	repo := new(MockUserFeedbackRepository)
	repo.On("GetStats", agentID).Return(nil, assert.AnError)

	calc := &TrustCalculator{}
	calc.SetUserFeedbackRepo(repo)

	// A failed stats query must not penalize or reward the agent: the factor
	// is excluded from the composite rather than scored a fabricated neutral.
	got, reason := calc.calculateUserFeedback(agent)
	assert.Equal(t, 0.5, got)
	assert.NotEmpty(t, reason)
	assert.NotEqual(t, exclReasonNoData, reason, "query failure is a loud exclusion, not a quiet no-data state")
}

func TestTrustCalculator_RecordUserFeedback(t *testing.T) {
	ctx := context.Background()
	agentID := uuid.New()
	orgID := uuid.New()
	userID := uuid.New()

	t.Run("persists a valid rating scoped to agent+org", func(t *testing.T) {
		repo := new(MockUserFeedbackRepository)
		var saved *domain.UserFeedback
		repo.On("Create", mock.Anything).Run(func(args mock.Arguments) {
			saved = args.Get(0).(*domain.UserFeedback)
		}).Return(nil)

		calc := &TrustCalculator{}
		calc.SetUserFeedbackRepo(repo)

		fb, err := calc.RecordUserFeedback(ctx, agentID, orgID, &userID, 4, "solid")
		require.NoError(t, err)
		require.NotNil(t, fb)
		assert.Equal(t, agentID, saved.AgentID)
		assert.Equal(t, orgID, saved.OrganizationID)
		assert.Equal(t, 4, saved.Rating)
		assert.Equal(t, "solid", saved.Comment)
		assert.NotEqual(t, uuid.Nil, saved.ID)
		repo.AssertExpectations(t)
	})

	t.Run("rejects out-of-range ratings without touching the repo", func(t *testing.T) {
		repo := new(MockUserFeedbackRepository)
		calc := &TrustCalculator{}
		calc.SetUserFeedbackRepo(repo)

		for _, r := range []int{0, 6, -1} {
			_, err := calc.RecordUserFeedback(ctx, agentID, orgID, &userID, r, "")
			assert.Error(t, err, "rating %d must be rejected", r)
		}
		repo.AssertNotCalled(t, "Create", mock.Anything)
	})

	t.Run("errors when no repo is configured", func(t *testing.T) {
		calc := &TrustCalculator{}
		_, err := calc.RecordUserFeedback(ctx, agentID, orgID, &userID, 5, "")
		assert.Error(t, err)
	})
}

// ===========================
// Calculate Confidence Tests
// ===========================

func TestTrustCalculator_CalculateConfidence_FullData(t *testing.T) {
	calculator := &TrustCalculator{}
	now := time.Now()

	// Agent with lots of data points
	agent := &domain.Agent{
		ID:           uuid.New(),
		Status:       domain.AgentStatusVerified,
		Capabilities: []string{"read", "write"},
		TalksTo:      []string{"agent-1", "agent-2"},
		CreatedAt:    now.AddDate(0, -3, 0), // 3 months old
		VerifiedAt:   &now,
	}

	factors := &domain.TrustScoreFactors{
		VerificationStatus: 1.0,
		Uptime:             0.95,
	}

	confidence := calculator.calculateConfidence(agent, factors, nil)

	// Confidence should be in valid range
	assert.True(t, confidence >= 0.0, "Confidence should be non-negative")
	assert.True(t, confidence <= 1.0, "Confidence should not exceed 1.0")
}

func TestTrustCalculator_CalculateConfidence_MinimalData(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{
		ID:        uuid.New(),
		CreatedAt: time.Now(), // Just created
	}

	factors := &domain.TrustScoreFactors{}

	confidence := calculator.calculateConfidence(agent, factors, nil)

	// Agent with minimal data should have lower confidence
	assert.True(t, confidence >= 0.0, "Confidence should be non-negative")
	assert.True(t, confidence <= 1.0, "Confidence should not exceed 1.0")
}

// Note: CalculateFactors requires repositories to be set up
// Full integration tests with mocks are in other test files

// Note: End-to-end Calculate tests are in other test functions that use mocked repositories
// (TestTrustCalculator_Calculate_AllFactorsPerfectScore, TestTrustCalculator_Calculate_MinimalAgent)

// ===========================
// CalculateTrustScore Tests
// ===========================

func TestTrustCalculator_CalculateTrustScore_Success(t *testing.T) {
	mockAgentRepo := new(TrustCalcMockAgentRepository)
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)
	mockAPIKeyRepo := new(MockAPIKeyRepository)
	mockAuditRepo := new(AgentServiceMockAuditLogRepository)
	mockCapRepo := new(MockCapabilityRepository)
	mockAlertRepo := new(TrustCalcMockAlertRepository)

	agentID := uuid.New()
	orgID := uuid.New()

	agent := &domain.Agent{
		ID:             agentID,
		OrganizationID: orgID,
		Name:           "test-agent",
		Status:         domain.AgentStatusVerified,
		TrustScore:     0.8,
		CreatedAt:      time.Now().Add(-30 * 24 * time.Hour), // 30 days old
		UpdatedAt:      time.Now(),
	}

	// Set up mock expectations
	mockAgentRepo.On("GetByID", agentID).Return(agent, nil)
	mockCapRepo.On("GetActiveCapabilitiesByAgentID", agentID).Return([]*domain.AgentCapability{}, nil).Maybe()
	mockCapRepo.On("GetViolationsByAgentID", agentID, 500, 0).Return([]*domain.CapabilityViolation{}, 0, nil).Maybe()
	mockAlertRepo.On("GetUnacknowledgedByResourceID", agentID).Return([]*domain.Alert{}, nil).Maybe()
	mockAlertRepo.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{}, nil).Maybe()
	mockTrustRepo.On("Create", mock.Anything).Return(nil)
	mockAgentRepo.On("UpdateTrustScore", agentID, mock.Anything).Return(nil)

	calculator := NewTrustCalculator(
		mockTrustRepo,
		mockAPIKeyRepo,
		mockAuditRepo,
		mockCapRepo,
		mockAgentRepo,
		mockAlertRepo,
	)

	ctx := context.Background()
	score, err := calculator.CalculateTrustScore(ctx, agentID)

	assert.NoError(t, err)
	assert.NotNil(t, score)
	mockTrustRepo.AssertCalled(t, "Create", mock.Anything)
	mockAgentRepo.AssertCalled(t, "UpdateTrustScore", agentID, mock.Anything)
}

func TestTrustCalculator_CalculateTrustScore_AgentNotFound(t *testing.T) {
	mockAgentRepo := new(TrustCalcMockAgentRepository)
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)

	agentID := uuid.New()
	mockAgentRepo.On("GetByID", agentID).Return(nil, assert.AnError)

	calculator := &TrustCalculator{
		agentRepo:      mockAgentRepo,
		trustScoreRepo: mockTrustRepo,
	}

	ctx := context.Background()
	score, err := calculator.CalculateTrustScore(ctx, agentID)

	assert.Error(t, err)
	assert.Nil(t, score)
}

// ===========================
// GetLatestTrustScore Tests
// ===========================

func TestTrustCalculator_GetLatestTrustScore_Success(t *testing.T) {
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)

	agentID := uuid.New()
	expectedScore := &domain.TrustScore{
		ID:      uuid.New(),
		AgentID: agentID,
		Score:   0.85,
	}

	mockTrustRepo.On("GetLatest", agentID).Return(expectedScore, nil)

	calculator := &TrustCalculator{trustScoreRepo: mockTrustRepo}

	ctx := context.Background()
	score, err := calculator.GetLatestTrustScore(ctx, agentID)

	assert.NoError(t, err)
	assert.Equal(t, expectedScore, score)
}

func TestTrustCalculator_GetLatestTrustScore_NotFound(t *testing.T) {
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)

	agentID := uuid.New()
	mockTrustRepo.On("GetLatest", agentID).Return(nil, assert.AnError)

	calculator := &TrustCalculator{trustScoreRepo: mockTrustRepo}

	ctx := context.Background()
	score, err := calculator.GetLatestTrustScore(ctx, agentID)

	assert.Error(t, err)
	assert.Nil(t, score)
}

// ===========================
// GetTrustScoreHistory Tests
// ===========================

func TestTrustCalculator_GetTrustScoreHistory_Success(t *testing.T) {
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)

	agentID := uuid.New()
	expectedHistory := []*domain.TrustScore{
		{ID: uuid.New(), AgentID: agentID, Score: 0.90},
		{ID: uuid.New(), AgentID: agentID, Score: 0.85},
		{ID: uuid.New(), AgentID: agentID, Score: 0.80},
	}

	mockTrustRepo.On("GetHistory", agentID, 10).Return(expectedHistory, nil)

	calculator := &TrustCalculator{trustScoreRepo: mockTrustRepo}

	ctx := context.Background()
	history, err := calculator.GetTrustScoreHistory(ctx, agentID, 10)

	assert.NoError(t, err)
	assert.Len(t, history, 3)
}

func TestTrustCalculator_GetTrustScoreHistory_Empty(t *testing.T) {
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)

	agentID := uuid.New()
	mockTrustRepo.On("GetHistory", agentID, 10).Return([]*domain.TrustScore{}, nil)

	calculator := &TrustCalculator{trustScoreRepo: mockTrustRepo}

	ctx := context.Background()
	history, err := calculator.GetTrustScoreHistory(ctx, agentID, 10)

	assert.NoError(t, err)
	assert.Empty(t, history)
}

// ===========================
// GetTrustScoreHistoryAuditTrail Tests
// ===========================

func TestTrustCalculator_GetTrustScoreHistoryAuditTrail_Success(t *testing.T) {
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)

	agentID := uuid.New()
	orgID := uuid.New()
	prevScore := 0.80
	expectedAuditTrail := []*domain.TrustScoreHistoryEntry{
		{
			ID:             uuid.New(),
			AgentID:        agentID,
			OrganizationID: orgID,
			PreviousScore:  &prevScore,
			TrustScore:     0.85,
			RecordedAt:     time.Now(),
			ChangeReason:   "Verification completed",
		},
	}

	mockTrustRepo.On("GetHistoryAuditTrail", agentID, 10).Return(expectedAuditTrail, nil)

	calculator := &TrustCalculator{trustScoreRepo: mockTrustRepo}

	ctx := context.Background()
	auditTrail, err := calculator.GetTrustScoreHistoryAuditTrail(ctx, agentID, 10)

	assert.NoError(t, err)
	assert.Len(t, auditTrail, 1)
	assert.Equal(t, "Verification completed", auditTrail[0].ChangeReason)
}

func TestTrustCalculator_GetTrustScoreHistoryAuditTrail_Error(t *testing.T) {
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)

	agentID := uuid.New()
	mockTrustRepo.On("GetHistoryAuditTrail", agentID, 10).Return(nil, assert.AnError)

	calculator := &TrustCalculator{trustScoreRepo: mockTrustRepo}

	ctx := context.Background()
	auditTrail, err := calculator.GetTrustScoreHistoryAuditTrail(ctx, agentID, 10)

	assert.Error(t, err)
	assert.Nil(t, auditTrail)
}

// ============================================================================
// TEST: 9-Factor Weights and Execution Isolation
// ============================================================================

func TestTrustCalculator_NineFactorWeightsSum(t *testing.T) {
	// The 9 weights from Calculate() must sum to exactly 1.0
	weights := map[string]float64{
		"verification":        0.25,
		"uptime":              0.15,
		"success_rate":        0.15,
		"security_alerts":     0.15,
		"compliance":          0.10,
		"age":                 0.05,
		"drift_detection":     0.03,
		"user_feedback":       0.02,
		"execution_isolation": 0.10,
	}

	sum := 0.0
	for _, w := range weights {
		sum += w
	}

	assert.InDelta(t, 1.0, sum, 0.0001, "9-factor weights must sum to exactly 1.0")
	assert.Len(t, weights, 9, "There must be exactly 9 factors")
}

// MockIsolationAttestationRepository mocks the IsolationAttestationRepository for trust calculator tests
type MockIsolationAttestationRepository struct {
	mock.Mock
}

func (m *MockIsolationAttestationRepository) Create(attestation *domain.IsolationAttestation) error {
	args := m.Called(attestation)
	return args.Error(0)
}

func (m *MockIsolationAttestationRepository) GetLatest(agentID uuid.UUID) (*domain.IsolationAttestation, error) {
	args := m.Called(agentID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.IsolationAttestation), args.Error(1)
}

func (m *MockIsolationAttestationRepository) GetHistory(agentID uuid.UUID, limit int) ([]*domain.IsolationAttestation, error) {
	args := m.Called(agentID, limit)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.IsolationAttestation), args.Error(1)
}

func TestTrustCalculator_VerifiedAgentWithIsolation_HigherScore(t *testing.T) {
	// Build two calculators: one with isolation, one without
	mockTrustRepo := new(AgentServiceMockTrustScoreRepository)
	mockAPIKeyRepo := new(MockAPIKeyRepository)
	mockAuditRepo := new(AgentServiceMockAuditLogRepository)
	mockCapabilityRepo := new(MockCapabilityRepository)
	mockAgentRepo := new(TrustCalcMockAgentRepository)
	mockAlertRepo := new(TrustCalcMockAlertRepository)
	mockIsolationRepo := new(MockIsolationAttestationRepository)

	calcWithoutIsolation := NewTrustCalculator(
		mockTrustRepo, mockAPIKeyRepo, mockAuditRepo,
		mockCapabilityRepo, mockAgentRepo, mockAlertRepo,
	)

	calcWithIsolation := NewTrustCalculator(
		mockTrustRepo, mockAPIKeyRepo, mockAuditRepo,
		mockCapabilityRepo, mockAgentRepo, mockAlertRepo,
	)
	calcWithIsolation.SetIsolationRepo(mockIsolationRepo)

	agentID := uuid.New()
	agent := &domain.Agent{
		ID:        agentID,
		Status:    domain.AgentStatusVerified,
		CreatedAt: time.Now().Add(-90 * 24 * time.Hour),
		UpdatedAt: time.Now(),
	}

	// Mock dependencies for both calculators
	mockCapabilityRepo.On("GetActiveCapabilitiesByAgentID", agentID).Return([]*domain.AgentCapability{}, nil).Maybe()
	mockCapabilityRepo.On("GetViolationsByAgentID", agentID, 500, 0).Return([]*domain.CapabilityViolation{}, 0, nil).Maybe()
	mockAlertRepo.On("GetUnacknowledgedByResourceID", agentID).Return([]*domain.Alert{}, nil).Maybe()
	mockAlertRepo.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{}, nil).Maybe()

	// Mock isolation repo to return a high-isolation attestation. It is a fresh
	// SELF-REPORT, so the read side clips it to the unverified ceiling: the
	// stored 1.0 is what the agent claimed, 0.65 is what the claim is worth.
	mockIsolationRepo.On("GetLatest", agentID).Return(&domain.IsolationAttestation{
		ID:         uuid.New(),
		AgentID:    agentID,
		Sandbox:    domain.SandboxFirecracker,
		Network:    domain.NetworkAirgap,
		Filesystem: domain.FilesystemReadOnly,
		Process:    domain.ProcessFull,
		Score:      1.0, // Max isolation
		ReportedAt: time.Now(),
	}, nil)

	// Calculate without isolation repo (defaults to 0.3 baseline)
	scoreWithout, err := calcWithoutIsolation.Calculate(agent)
	assert.NoError(t, err)
	assert.NotNil(t, scoreWithout)

	// Calculate with isolation repo returning perfect isolation (1.0)
	scoreWith, err := calcWithIsolation.Calculate(agent)
	assert.NoError(t, err)
	assert.NotNil(t, scoreWith)

	// Agent with reported isolation should score higher
	assert.Greater(t, scoreWith.Score, scoreWithout.Score,
		"Agent with a reported isolation posture should score higher than baseline (0.3)")

	// Verify ExecutionIsolation factor is populated, at the unverified ceiling
	assert.Equal(t, domain.UnverifiedIsolationCeiling(), scoreWith.Factors.ExecutionIsolation,
		"an unverified max-posture attestation is clipped to the ceiling, not scored 1.0")
	assert.Equal(t, 0.3, scoreWithout.Factors.ExecutionIsolation,
		"ExecutionIsolation factor should be 0.3 baseline without isolation repo")
}

func TestTrustCalculator_ExecutionIsolation_NoRepo(t *testing.T) {
	calculator := &TrustCalculator{}

	agent := &domain.Agent{ID: uuid.New()}
	isolation, reason := calculator.calculateExecutionIsolation(agent)

	assert.Equal(t, 0.3, isolation, "Without isolation repo, should return 0.3 placeholder")
	// Un-wired isolation repo excludes the factor from the composite (AIP §6.1)
	assert.Equal(t, exclReasonNotWired, reason)
}

func TestTrustCalculator_ExecutionIsolation_NoAttestation(t *testing.T) {
	mockIsolationRepo := new(MockIsolationAttestationRepository)
	calculator := &TrustCalculator{}
	calculator.SetIsolationRepo(mockIsolationRepo)

	agentID := uuid.New()
	agent := &domain.Agent{ID: agentID}

	mockIsolationRepo.On("GetLatest", agentID).Return(nil, nil)

	isolation, reason := calculator.calculateExecutionIsolation(agent)

	assert.Equal(t, 0.3, isolation, "Without attestation, should return 0.3 baseline")
	// The 0.3 no-attestation baseline is a deliberate incentive score, so the
	// factor stays IN the composite (unlike un-wired repos).
	assert.Empty(t, reason)
}

func TestTrustCalculator_RecordIsolationAttestation_Success(t *testing.T) {
	mockIsolationRepo := new(MockIsolationAttestationRepository)
	calculator := &TrustCalculator{}
	calculator.SetIsolationRepo(mockIsolationRepo)

	agentID := uuid.New()

	// The server must compute the score from the posture; the agent never sends one.
	// Docker(0.20)+Firewall(0.10)+Tmpfs(0.12)+Seccomp(0.10) = 0.52
	var persisted *domain.IsolationAttestation
	mockIsolationRepo.On("Create", mock.AnythingOfType("*domain.IsolationAttestation")).
		Run(func(args mock.Arguments) {
			persisted = args.Get(0).(*domain.IsolationAttestation)
		}).Return(nil)

	att, err := calculator.RecordIsolationAttestation(context.Background(), agentID,
		domain.SandboxDocker, domain.NetworkFirewall, domain.FilesystemTmpfs, domain.ProcessSeccomp)

	assert.NoError(t, err)
	require.NotNil(t, att)
	assert.Equal(t, agentID, att.AgentID)
	assert.InDelta(t, 0.52, att.Score, 0.001, "score must be computed server-side from posture")
	assert.NotEqual(t, uuid.Nil, att.ID)
	require.NotNil(t, persisted)
	assert.Equal(t, att.Score, persisted.Score, "the persisted score must match the returned one")
	mockIsolationRepo.AssertExpectations(t)
}

func TestTrustCalculator_RecordIsolationAttestation_InvalidPosture(t *testing.T) {
	mockIsolationRepo := new(MockIsolationAttestationRepository)
	calculator := &TrustCalculator{}
	calculator.SetIsolationRepo(mockIsolationRepo)

	// An unrecognized sandbox value must be rejected before anything is persisted,
	// not silently scored as zero.
	att, err := calculator.RecordIsolationAttestation(context.Background(), uuid.New(),
		domain.SandboxType("totally-bogus"), domain.NetworkNone, domain.FilesystemNone, domain.ProcessNone)

	assert.Error(t, err)
	assert.Nil(t, att)
	mockIsolationRepo.AssertNotCalled(t, "Create", mock.Anything)
}

func TestTrustCalculator_RecordIsolationAttestation_NoRepo(t *testing.T) {
	calculator := &TrustCalculator{}

	att, err := calculator.RecordIsolationAttestation(context.Background(), uuid.New(),
		domain.SandboxDocker, domain.NetworkFirewall, domain.FilesystemTmpfs, domain.ProcessSeccomp)

	assert.Error(t, err)
	assert.Nil(t, att)
}

func TestTrustCalculator_ExecutionIsolation_WithAttestation(t *testing.T) {
	mockIsolationRepo := new(MockIsolationAttestationRepository)
	calculator := &TrustCalculator{}
	calculator.SetIsolationRepo(mockIsolationRepo)

	agentID := uuid.New()
	agent := &domain.Agent{ID: agentID}

	// Verified and fresh: the pre-computed score passes through untouched. (The
	// unverified and stale paths are covered by TestAIM02_* below.)
	verifier := "orchestrator-metadata"
	verifiedAt := time.Now()
	mockIsolationRepo.On("GetLatest", agentID).Return(&domain.IsolationAttestation{
		ID:         uuid.New(),
		AgentID:    agentID,
		Score:      0.72,
		ReportedAt: time.Now(),
		Verified:   true,
		VerifiedBy: &verifier,
		VerifiedAt: &verifiedAt,
	}, nil)

	isolation, reason := calculator.calculateExecutionIsolation(agent)

	assert.Equal(t, 0.72, isolation, "Should return the pre-computed attestation score")
	assert.Empty(t, reason)
}

// Helper function for time pointer
func timePtr(t time.Time) *time.Time {
	return &t
}

// GetByOrganizationFiltered filters and pages GetByOrganization for tests.
func (m *TrustCalcMockAgentRepository) GetByOrganizationFiltered(orgID uuid.UUID, filter domain.AgentListFilter, limit, offset int) ([]*domain.Agent, int, error) {
	agents, err := m.GetByOrganization(orgID)
	if err != nil {
		return nil, 0, err
	}
	page, total := filter.Page(agents, limit, offset)
	return page, total, nil
}

// GetByOrganizationPaged pages over GetByOrganization for tests.
func (m *TrustCalcMockAgentRepository) GetByOrganizationPaged(orgID uuid.UUID, limit, offset int) ([]*domain.Agent, int, error) {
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

// GetCapabilitiesByAgentIDs aggregates the per-agent mocks for tests.
func (m *MockCapabilityRepository) GetCapabilitiesByAgentIDs(agentIDs []uuid.UUID, activeOnly bool) (map[uuid.UUID][]*domain.AgentCapability, error) {
	result := make(map[uuid.UUID][]*domain.AgentCapability, len(agentIDs))
	for _, agentID := range agentIDs {
		var caps []*domain.AgentCapability
		var err error
		if activeOnly {
			caps, err = m.GetActiveCapabilitiesByAgentID(agentID)
		} else {
			caps, err = m.GetCapabilitiesByAgentID(agentID)
		}
		if err != nil {
			return nil, err
		}
		if len(caps) > 0 {
			result[agentID] = caps
		}
	}
	return result, nil
}

// --- #314: MCP drift alerts (server-keyed) must affect the connected agent's drift factor ---

type mockMCPConnLister struct {
	conns []*domain.AgentMCPConnection
	err   error
}

func (m *mockMCPConnLister) ListByAgent(_ context.Context, _ uuid.UUID) ([]*domain.AgentMCPConnection, error) {
	return m.conns, m.err
}

// The bug (#314): an agent connected to an MCP server whose manifest drifted must see
// its drift factor reduced, even though the alert is keyed by the server ID.
func TestCalculateDriftDetection_ConnectedServerManifestDrift_ReducesScore(t *testing.T) {
	agentID := uuid.New()
	serverID := uuid.New()

	mockAlert := new(TrustCalcMockAlertRepository)
	mockAlert.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{}, nil)
	mockAlert.On("GetByResourceID", serverID, 100, 0).Return([]*domain.Alert{
		{ID: uuid.New(), AlertType: domain.AlertMCPManifestDrift, Severity: domain.AlertSeverityHigh, CreatedAt: time.Now()},
	}, nil)

	c := &TrustCalculator{
		alertRepo:   mockAlert,
		mcpConnRepo: &mockMCPConnLister{conns: []*domain.AgentMCPConnection{{MCPServerID: serverID}}},
	}

	score, driftReason := c.calculateDriftDetection(&domain.Agent{ID: agentID})
	assert.Empty(t, driftReason, "a measured drift factor must be included in the composite")
	assert.InDelta(t, 0.85, score, 0.001, "a high-severity manifest drift on a connected server should subtract 0.15")
}

// Capability drift on a connected server also counts, and multiple drifts stack.
func TestCalculateDriftDetection_ConnectedServerCapabilityDrift_Stacks(t *testing.T) {
	agentID := uuid.New()
	serverID := uuid.New()

	mockAlert := new(TrustCalcMockAlertRepository)
	mockAlert.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{}, nil)
	mockAlert.On("GetByResourceID", serverID, 100, 0).Return([]*domain.Alert{
		{ID: uuid.New(), AlertType: domain.AlertMCPCapabilityDrift, Severity: domain.AlertSeverityCritical, CreatedAt: time.Now()},
		{ID: uuid.New(), AlertType: domain.AlertMCPManifestDrift, Severity: domain.AlertSeverityWarning, CreatedAt: time.Now()},
	}, nil)

	c := &TrustCalculator{
		alertRepo:   mockAlert,
		mcpConnRepo: &mockMCPConnLister{conns: []*domain.AgentMCPConnection{{MCPServerID: serverID}}},
	}

	score, driftReason := c.calculateDriftDetection(&domain.Agent{ID: agentID})
	assert.Empty(t, driftReason, "a measured drift factor must be included in the composite")
	assert.InDelta(t, 0.65, score, 0.001, "critical (-0.30) + warning (-0.05) on a connected server should subtract 0.35")
}

// No false positives: drift on a server the agent is NOT connected to must not affect it.
func TestCalculateDriftDetection_UnconnectedServerDrift_NoEffect(t *testing.T) {
	agentID := uuid.New()

	mockAlert := new(TrustCalcMockAlertRepository)
	mockAlert.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{}, nil)

	c := &TrustCalculator{
		alertRepo:   mockAlert,
		mcpConnRepo: &mockMCPConnLister{conns: nil}, // agent connected to nothing
	}

	score, driftReason := c.calculateDriftDetection(&domain.Agent{ID: agentID})
	assert.Empty(t, driftReason, "a measured drift factor must be included in the composite")
	assert.Equal(t, 1.0, score, "drift on a server the agent is not connected to must not affect its score")
}

// Without the connection repo wired, the factor degrades to agent-keyed alerts only
// (the pre-#314 fallback) and never throws.
func TestCalculateDriftDetection_NoConnectionRepo_FallsBackToAgentKeyed(t *testing.T) {
	agentID := uuid.New()

	mockAlert := new(TrustCalcMockAlertRepository)
	mockAlert.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{
		{ID: uuid.New(), AlertType: domain.AlertTypeConfigurationDrift, Severity: domain.AlertSeverityWarning, CreatedAt: time.Now()},
	}, nil)

	c := &TrustCalculator{alertRepo: mockAlert} // mcpConnRepo nil

	score, driftReason := c.calculateDriftDetection(&domain.Agent{ID: agentID})
	assert.Empty(t, driftReason, "a measured drift factor must be included in the composite")
	assert.InDelta(t, 0.95, score, 0.001, "agent-keyed configuration drift still counts (warning -0.05)")
}

// A connection-graph lookup failure must degrade gracefully to agent-keyed alerts,
// not poison the whole factor (it must NOT return the 0.5 error sentinel).
func TestCalculateDriftDetection_ConnectionLookupError_FallsBackGracefully(t *testing.T) {
	agentID := uuid.New()

	mockAlert := new(TrustCalcMockAlertRepository)
	mockAlert.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{
		{ID: uuid.New(), AlertType: domain.AlertTypeConfigurationDrift, Severity: domain.AlertSeverityWarning, CreatedAt: time.Now()},
	}, nil)

	c := &TrustCalculator{
		alertRepo:   mockAlert,
		mcpConnRepo: &mockMCPConnLister{err: assert.AnError},
	}

	score, driftReason := c.calculateDriftDetection(&domain.Agent{ID: agentID})
	assert.Empty(t, driftReason, "a measured drift factor must be included in the composite")
	assert.InDelta(t, 0.95, score, 0.001, "a connection lookup error degrades to agent-keyed alerts, not the 0.5 error sentinel")
}

// Server-keyed drift older than the 30-day window must not affect the score.
func TestCalculateDriftDetection_StaleServerDrift_Ignored(t *testing.T) {
	agentID := uuid.New()
	serverID := uuid.New()

	mockAlert := new(TrustCalcMockAlertRepository)
	mockAlert.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{}, nil)
	mockAlert.On("GetByResourceID", serverID, 100, 0).Return([]*domain.Alert{
		{ID: uuid.New(), AlertType: domain.AlertMCPManifestDrift, Severity: domain.AlertSeverityCritical, CreatedAt: time.Now().AddDate(0, 0, -31)},
	}, nil)

	c := &TrustCalculator{
		alertRepo:   mockAlert,
		mcpConnRepo: &mockMCPConnLister{conns: []*domain.AgentMCPConnection{{MCPServerID: serverID}}},
	}

	score, driftReason := c.calculateDriftDetection(&domain.Agent{ID: agentID})
	assert.Empty(t, driftReason, "a measured drift factor must be included in the composite")
	assert.Equal(t, 1.0, score, "drift older than 30 days is outside the window and must not reduce the score")
}

// Two active connections to the same server must not double-subtract (the seen guard).
func TestCalculateDriftDetection_DuplicateServerConnections_CountedOnce(t *testing.T) {
	agentID := uuid.New()
	serverID := uuid.New()

	mockAlert := new(TrustCalcMockAlertRepository)
	mockAlert.On("GetByResourceID", agentID, 100, 0).Return([]*domain.Alert{}, nil)
	mockAlert.On("GetByResourceID", serverID, 100, 0).Return([]*domain.Alert{
		{ID: uuid.New(), AlertType: domain.AlertMCPManifestDrift, Severity: domain.AlertSeverityHigh, CreatedAt: time.Now()},
	}, nil)

	c := &TrustCalculator{
		alertRepo: mockAlert,
		mcpConnRepo: &mockMCPConnLister{conns: []*domain.AgentMCPConnection{
			{MCPServerID: serverID},
			{MCPServerID: serverID}, // same server again
		}},
	}

	score, driftReason := c.calculateDriftDetection(&domain.Agent{ID: agentID})
	assert.Empty(t, driftReason, "a measured drift factor must be included in the composite")
	assert.InDelta(t, 0.85, score, 0.001, "the same alert reached via two connections must subtract only once")
}

// ============================================================================
// TEST: AIP-SPEC §6.1 composition rule — factors with no data are excluded
// and their weights redistributed proportionally
// ============================================================================

// stubSnapshotRepo is a minimal ComplianceSnapshotRepository for composition
// tests; only GetLatest is exercised by the trust calculator.
type stubSnapshotRepo struct {
	snapshot *domain.ComplianceSnapshot
	err      error
}

func (s *stubSnapshotRepo) Create(*domain.ComplianceSnapshot) error { return nil }
func (s *stubSnapshotRepo) GetByID(uuid.UUID) (*domain.ComplianceSnapshot, error) {
	return nil, nil
}
func (s *stubSnapshotRepo) GetByOrganization(uuid.UUID, int, int) ([]*domain.ComplianceSnapshot, error) {
	return nil, nil
}
func (s *stubSnapshotRepo) GetByFramework(uuid.UUID, domain.ComplianceFramework, int) ([]*domain.ComplianceSnapshot, error) {
	return nil, nil
}
func (s *stubSnapshotRepo) GetTrending(uuid.UUID, domain.ComplianceFramework, time.Time, time.Time) ([]*domain.ComplianceSnapshot, error) {
	return nil, nil
}
func (s *stubSnapshotRepo) GetLatest(uuid.UUID, domain.ComplianceFramework) (*domain.ComplianceSnapshot, error) {
	return s.snapshot, s.err
}
func (s *stubSnapshotRepo) DeleteOlderThan(uuid.UUID, time.Time) (int, error) { return 0, nil }

// compositionTestAgent returns a verified agent plus base mocks producing
// deterministic factor values: verification, uptime and success 0.95 (twenty
// verification events, the last three days ago, so the three factors have
// data and the agent is measured), security alerts 1.0, age 1.0 (200 days),
// drift 1.0 (wired repo, no alerts).
func compositionTestAgent(t *testing.T) (*TrustCalculator, *domain.Agent) {
	t.Helper()
	mockCapabilityRepo := new(MockCapabilityRepository)
	mockAlertRepo := new(TrustCalcMockAlertRepository)
	mockVerificationRepo := new(SharedMockVerificationEventRepository)
	mockVerificationRepo.On("GetAgentStatistics", mock.Anything, mock.Anything, mock.Anything).Return(&domain.AgentVerificationStatistics{
		TotalVerifications: 20, SuccessCount: 19, FailedCount: 1, SuccessRate: 0.95,
		LastVerification: time.Now().Add(-3 * 24 * time.Hour),
	}, nil).Maybe()

	calculator := NewTrustCalculatorWithVerification(
		new(AgentServiceMockTrustScoreRepository), new(MockAPIKeyRepository),
		new(AgentServiceMockAuditLogRepository), mockCapabilityRepo,
		new(TrustCalcMockAgentRepository), mockAlertRepo, mockVerificationRepo)

	agent := &domain.Agent{
		ID:             uuid.New(),
		OrganizationID: uuid.New(),
		Status:         domain.AgentStatusVerified,
		UpdatedAt:      time.Now(),
		CreatedAt:      time.Now().Add(-200 * 24 * time.Hour),
	}

	// Keyed on mock.Anything so a test can run the same agent through two
	// independently-constructed calculators (measured vs withheld).
	mockCapabilityRepo.On("GetViolationsByAgentID", mock.Anything, 500, 0).Return([]*domain.CapabilityViolation{}, 0, nil).Maybe()
	mockAlertRepo.On("GetUnacknowledgedByResourceID", mock.Anything).Return([]*domain.Alert{}, nil).Maybe()
	mockAlertRepo.On("GetByResourceID", mock.Anything, 100, 0).Return([]*domain.Alert{}, nil).Maybe()

	return calculator, agent
}

func TestTrustCalculator_Calculate_UnwiredFactors_ExcludedAndCapped(t *testing.T) {
	// Compliance, user feedback, and execution isolation repos un-wired: their
	// 0.10+0.02+0.10 weights are redistributed (AIP §6.1) — but for a GOOD
	// agent pure renormalization would hand each excluded factor the agent's
	// own high average, so withholding data would RAISE the score. The
	// anti-gaming ceiling caps the published composite at the neutral-imputed
	// sum: missing data can never help more than a neutral measurement would.
	calculator, agent := compositionTestAgent(t)

	score, err := calculator.Calculate(agent)
	assert.NoError(t, err)

	assert.Equal(t,
		[]string{"compliance", "execution_isolation", "user_feedback"},
		score.ExcludedFactors, "un-wired factors must be reported excluded (sorted)")

	f := score.Factors
	includedWeight := 0.25 + 0.15 + 0.15 + 0.15 + 0.05 + 0.03
	renormalized := (f.VerificationStatus*0.25 + f.Uptime*0.15 + f.SuccessRate*0.15 +
		f.SecurityAlerts*0.15 + f.Age*0.05 + f.DriftDetection*0.03) / includedWeight
	imputed := f.VerificationStatus*0.25 + f.Uptime*0.15 + f.SuccessRate*0.15 +
		f.SecurityAlerts*0.15 + 0.5*0.10 + f.Age*0.05 + f.DriftDetection*0.03 +
		0.5*0.02 + 0.3*0.10
	assert.Greater(t, renormalized, imputed,
		"precondition: for this all-good agent renormalization exceeds the neutral-imputed sum")
	assert.InDelta(t, imputed, score.Score, 1e-9,
		"the ceiling must bind: published composite = neutral-imputed sum, so withholding data cannot inflate the score")
}

func TestTrustCalculator_Calculate_BadAgentExclusions_NotProppedToNeutral(t *testing.T) {
	// For a POOR agent the renormalized composite is BELOW the neutral-imputed
	// sum, so the honest renormalized value is published — exclusion no longer
	// props a bad agent up toward 0.5 the way the fabricated neutrals did.
	mockCapabilityRepo := new(MockCapabilityRepository)
	mockAlertRepo := new(TrustCalcMockAlertRepository)

	// The agent has verification events, so verification, uptime and success
	// rate are measured: without them the three would have no data and the
	// agent would be unscored.
	verRepo := new(SharedMockVerificationEventRepository)
	verRepo.On("GetAgentStatistics", mock.Anything, mock.Anything, mock.Anything).Return(&domain.AgentVerificationStatistics{
		TotalVerifications: 10, SuccessCount: 2, SuccessRate: 0.2, LastVerification: time.Now().Add(-72 * time.Hour),
	}, nil).Maybe()
	calculator := NewTrustCalculatorWithVerification(
		new(AgentServiceMockTrustScoreRepository), new(MockAPIKeyRepository),
		new(AgentServiceMockAuditLogRepository), mockCapabilityRepo,
		new(TrustCalcMockAgentRepository), mockAlertRepo, verRepo)

	// Revoked, brand-new agent: verification 0.0 (revoked), uptime and
	// success from a 20% verification success rate, age 0.3; drift measured
	// 1.0; alerts factor dragged by violations. Its
	// included average sits BELOW the neutral mix, so the renormalized
	// composite is the smaller of the two and must be the one published.
	agent := &domain.Agent{
		ID:             uuid.New(),
		OrganizationID: uuid.New(),
		Status:         domain.AgentStatusRevoked,
		UpdatedAt:      time.Now(),
		CreatedAt:      time.Now(),
	}

	mockCapabilityRepo.On("GetViolationsByAgentID", agent.ID, 500, 0).Return([]*domain.CapabilityViolation{
		{Severity: domain.ViolationSeverityCritical, CreatedAt: time.Now()},
		{Severity: domain.ViolationSeverityCritical, CreatedAt: time.Now()},
	}, 2, nil).Maybe()
	mockAlertRepo.On("GetUnacknowledgedByResourceID", agent.ID).Return([]*domain.Alert{}, nil).Maybe()
	mockAlertRepo.On("GetByResourceID", agent.ID, 100, 0).Return([]*domain.Alert{}, nil).Maybe()

	score, err := calculator.Calculate(agent)
	assert.NoError(t, err)
	assert.False(t, score.IsUnscored())
	assert.Equal(t, []string{"compliance", "execution_isolation", "user_feedback"}, score.ExcludedFactors)

	f := score.Factors
	includedWeight := 0.25 + 0.15 + 0.15 + 0.15 + 0.05 + 0.03
	renormalized := (f.VerificationStatus*0.25 + f.Uptime*0.15 + f.SuccessRate*0.15 +
		f.SecurityAlerts*0.15 + f.Age*0.05 + f.DriftDetection*0.03) / includedWeight
	imputed := renormalized*includedWeight + 0.5*0.10 + 0.5*0.02 + 0.3*0.10
	assert.Less(t, renormalized, imputed,
		"precondition: for this poor agent the neutral-imputed sum exceeds renormalization")
	assert.InDelta(t, renormalized, score.Score, 1e-9,
		"the honest renormalized composite must be published — neutrals no longer prop up a bad agent")
}

func TestTrustCalculator_Calculate_WiredNoData_Excluded(t *testing.T) {
	// Repos wired but empty: compliance (no snapshot) and feedback (zero rows)
	// are no-data exclusions; isolation with no attestation stays INCLUDED at
	// the deliberate 0.3 incentive baseline.
	calculator, agent := compositionTestAgent(t)

	calculator.SetSnapshotRepo(&stubSnapshotRepo{snapshot: nil})

	feedbackRepo := new(MockUserFeedbackRepository)
	feedbackRepo.On("GetStats", agent.ID).Return(&domain.UserFeedbackStats{Total: 0}, nil)
	calculator.SetUserFeedbackRepo(feedbackRepo)

	isolationRepo := new(MockIsolationAttestationRepository)
	isolationRepo.On("GetLatest", agent.ID).Return(nil, nil)
	calculator.SetIsolationRepo(isolationRepo)

	score, err := calculator.Calculate(agent)
	assert.NoError(t, err)

	assert.Equal(t, []string{"compliance", "user_feedback"}, score.ExcludedFactors)

	f := score.Factors
	assert.Equal(t, 0.3, f.ExecutionIsolation)
	includedWeight := 0.25 + 0.15 + 0.15 + 0.15 + 0.05 + 0.03 + 0.10
	renormalized := (f.VerificationStatus*0.25 + f.Uptime*0.15 + f.SuccessRate*0.15 +
		f.SecurityAlerts*0.15 + f.Age*0.05 + f.DriftDetection*0.03 +
		f.ExecutionIsolation*0.10) / includedWeight
	imputed := renormalized*includedWeight + 0.5*0.10 + 0.5*0.02
	assert.InDelta(t, math.Min(renormalized, imputed), score.Score, 1e-9,
		"published composite is min(renormalized, neutral-imputed)")
}

func TestTrustCalculator_Calculate_WithholdingCannotBeatMeasuredGood(t *testing.T) {
	// The gaming vector the ceiling exists for: an org that never submits a
	// compliance snapshot must not outscore the same agent with a MEASURED
	// good (0.9) compliance snapshot.
	calcMeasured, agent := compositionTestAgent(t)
	calcMeasured.SetSnapshotRepo(&stubSnapshotRepo{snapshot: &domain.ComplianceSnapshot{Score: 90}})

	calcWithheld, _ := compositionTestAgent(t)
	calcWithheld.SetSnapshotRepo(&stubSnapshotRepo{snapshot: nil})
	// Same agent identity through both calculators.
	measured, err := calcMeasured.Calculate(agent)
	assert.NoError(t, err)
	withheld, err := calcWithheld.Calculate(agent)
	assert.NoError(t, err)

	assert.Equal(t, []string{"execution_isolation", "user_feedback"}, measured.ExcludedFactors,
		"compliance must be measured (included) on the snapshot-submitting side")
	assert.Contains(t, withheld.ExcludedFactors, "compliance")
	assert.Greater(t, measured.Score, withheld.Score,
		"a measured 0.9 compliance must outscore withheld compliance data")
}

func TestTrustCalculator_Calculate_FullyWiredWithData_NoExclusions(t *testing.T) {
	// Every factor measured: no exclusions, weights sum to 1.0, no renormalization.
	calculator, agent := compositionTestAgent(t)

	calculator.SetSnapshotRepo(&stubSnapshotRepo{snapshot: &domain.ComplianceSnapshot{Score: 80}})

	feedbackRepo := new(MockUserFeedbackRepository)
	feedbackRepo.On("GetStats", agent.ID).Return(&domain.UserFeedbackStats{Total: 12, PositiveCount: 11}, nil)
	calculator.SetUserFeedbackRepo(feedbackRepo)

	isolationRepo := new(MockIsolationAttestationRepository)
	// Verified and fresh, so factor 9 carries its full 0.72 into the composite.
	isolationRepo.On("GetLatest", agent.ID).Return(&domain.IsolationAttestation{
		ID: uuid.New(), AgentID: agent.ID, Score: 0.72,
		ReportedAt: time.Now(), Verified: true,
	}, nil)
	calculator.SetIsolationRepo(isolationRepo)

	score, err := calculator.Calculate(agent)
	assert.NoError(t, err)

	assert.Empty(t, score.ExcludedFactors, "fully measured agents must have no excluded factors")

	f := score.Factors
	assert.Equal(t, 0.8, f.Compliance)
	assert.Equal(t, 1.0, f.UserFeedback)
	assert.Equal(t, 0.72, f.ExecutionIsolation)
	expected := f.VerificationStatus*0.25 + f.Uptime*0.15 + f.SuccessRate*0.15 +
		f.SecurityAlerts*0.15 + f.Compliance*0.10 + f.Age*0.05 +
		f.DriftDetection*0.03 + f.UserFeedback*0.02 + f.ExecutionIsolation*0.10
	assert.InDelta(t, expected, score.Score, 1e-9,
		"with all 9 factors measured the composite is the plain weighted sum")
}
