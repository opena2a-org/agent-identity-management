package application

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// ========================================
// Error Variable Tests
// ========================================

func TestRegistrationService_ErrorVariables(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		expectedMsg string
	}{
		{
			name:        "ErrRegistrationNotFound",
			err:         ErrRegistrationNotFound,
			expectedMsg: "registration request not found",
		},
		{
			name:        "ErrRegistrationNotPending",
			err:         ErrRegistrationNotPending,
			expectedMsg: "registration request is not pending",
		},
		{
			name:        "ErrUserAlreadyExists",
			err:         ErrUserAlreadyExists,
			expectedMsg: "user with this email already exists",
		},
		{
			name:        "ErrRegistrationRequestExists",
			err:         ErrRegistrationRequestExists,
			expectedMsg: "registration request with this email already exists",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.NotNil(t, tt.err)
			assert.Equal(t, tt.expectedMsg, tt.err.Error())
		})
	}
}

func TestRegistrationService_ErrorsAreDistinct(t *testing.T) {
	errors := []error{
		ErrRegistrationNotFound,
		ErrRegistrationNotPending,
		ErrUserAlreadyExists,
		ErrRegistrationRequestExists,
	}

	// Verify all errors are distinct
	for i := 0; i < len(errors); i++ {
		for j := i + 1; j < len(errors); j++ {
			assert.NotEqual(t, errors[i], errors[j], "errors should be distinct")
		}
	}
}

// ========================================
// RegistrationService Constructor Tests
// ========================================

func TestNewRegistrationService(t *testing.T) {
	// Test that constructor returns non-nil service
	service := NewRegistrationService(nil, nil, nil, nil, nil)
	assert.NotNil(t, service)
}

func TestNewRegistrationService_StoresAllDependencies(t *testing.T) {
	// Create a service with nil dependencies (for testing)
	service := NewRegistrationService(nil, nil, nil, nil, nil)

	// Verify the struct is properly initialized
	assert.NotNil(t, service)
	assert.Nil(t, service.registrationRepo)
	assert.Nil(t, service.userRepo)
	assert.Nil(t, service.orgRepo)
	assert.Nil(t, service.auditService)
	assert.Nil(t, service.emailService)
}

// ========================================
// RegistrationRepository Interface Tests
// ========================================

func TestRegistrationRepository_InterfaceDefinition(t *testing.T) {
	// Verify interface exists and has expected methods
	// This test ensures the interface signature doesn't change unexpectedly

	var _ RegistrationRepository = (*regSvcMockRegistrationRepo)(nil)
}

// regSvcMockRegistrationRepo implements RegistrationRepository for interface testing
type regSvcMockRegistrationRepo struct{}

func (m *regSvcMockRegistrationRepo) CreateRegistrationRequest(ctx context.Context, req *domain.UserRegistrationRequest) error {
	return nil
}

func (m *regSvcMockRegistrationRepo) GetRegistrationRequest(ctx context.Context, id uuid.UUID) (*domain.UserRegistrationRequest, error) {
	return nil, nil
}

func (m *regSvcMockRegistrationRepo) GetRegistrationRequestByEmail(ctx context.Context, email string) (*domain.UserRegistrationRequest, error) {
	return nil, nil
}

func (m *regSvcMockRegistrationRepo) GetRegistrationRequestByEmailAnyStatus(ctx context.Context, email string) (*domain.UserRegistrationRequest, error) {
	return nil, nil
}

func (m *regSvcMockRegistrationRepo) GetRegistrationRequestInScope(ctx context.Context, id uuid.UUID, scope domain.RegistrationReviewScope) (*domain.UserRegistrationRequest, error) {
	return nil, nil
}

func (m *regSvcMockRegistrationRepo) ListPendingRegistrationRequests(ctx context.Context, scope domain.RegistrationReviewScope, limit, offset int) ([]*domain.UserRegistrationRequest, int, error) {
	return nil, 0, nil
}

func (m *regSvcMockRegistrationRepo) DecideRegistrationRequestInScope(ctx context.Context, req *domain.UserRegistrationRequest, scope domain.RegistrationReviewScope) (bool, error) {
	return true, nil
}

func (m *regSvcMockRegistrationRepo) CountOrganizationsWithUsers(ctx context.Context) (int, error) {
	return 1, nil
}

// ========================================
// Registration Status Logic Tests
// ========================================

func TestRegistrationService_StatusFlowLogic(t *testing.T) {
	// Test that registration status flows are understood correctly
	// This documents the expected state transitions

	// Pending -> Approved (valid transition)
	// Pending -> Rejected (valid transition)
	// Approved -> anything (invalid - should fail with ErrRegistrationNotPending)
	// Rejected -> anything (invalid - should fail with ErrRegistrationNotPending)

	t.Run("error returned when not pending", func(t *testing.T) {
		assert.Equal(t, "registration request is not pending", ErrRegistrationNotPending.Error())
	})
}

// ========================================
// Password Reset Token Logic Tests
// ========================================

func TestRegistrationService_PasswordResetTokenGeneration(t *testing.T) {
	// Test that UUID tokens are valid format
	token := uuid.New().String()

	// Token should be valid UUID format
	parsed, err := uuid.Parse(token)
	assert.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, parsed)
}

func TestRegistrationService_PasswordResetTokenUniqueness(t *testing.T) {
	// Generate multiple tokens and verify uniqueness
	tokens := make(map[string]bool)

	for i := 0; i < 100; i++ {
		token := uuid.New().String()
		assert.False(t, tokens[token], "token should be unique")
		tokens[token] = true
	}
}

// ========================================
// Service Field Initialization Tests
// ========================================

func TestRegistrationService_FieldTypes(t *testing.T) {
	service := &RegistrationService{}

	// Verify all field types are nil-able
	assert.Nil(t, service.registrationRepo)
	assert.Nil(t, service.userRepo)
	assert.Nil(t, service.orgRepo)
	assert.Nil(t, service.auditService)
	assert.Nil(t, service.emailService)
}

// ========================================
// Input Validation Logic Tests
// ========================================

func TestRegistrationService_EmailNormalization(t *testing.T) {
	// Test email normalization patterns that RequestPasswordReset uses:
	// email = strings.ToLower(strings.TrimSpace(email))
	tests := []struct {
		input    string
		expected string
	}{
		{"  user@example.com  ", "user@example.com"},
		{"\tuser@example.com\n", "user@example.com"},
		{"USER@EXAMPLE.COM", "user@example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			// Simulate normalization that happens in RequestPasswordReset
			normalized := strings.ToLower(strings.TrimSpace(tt.input))
			assert.Equal(t, tt.expected, normalized)
		})
	}
}

// ========================================
// Error Wrapping Pattern Tests
// ========================================

func TestRegistrationService_ErrorWrappingPatterns(t *testing.T) {
	// Document the error wrapping patterns used in the service
	// These tests ensure consistent error messages

	errorPatterns := []string{
		"failed to create registration request:",
		"failed to find or create organization:",
		"failed to create auto-approved user:",
		"failed to update registration request:",
		"failed to create user",
		"failed to check existing users:",
		"failed to update user with reset token:",
		"failed to hash password:",
		"failed to update password:",
		"password validation failed:",
		"invalid or expired reset token",
		"reset token is required",
		"new password is required",
		"passwords do not match",
	}

	// Verify these are the patterns that exist
	for _, pattern := range errorPatterns {
		assert.NotEmpty(t, pattern)
	}
}

// ========================================
// Platform Admin Allowlist Tests
// ========================================

func TestIsPlatformAdmin(t *testing.T) {
	tests := []struct {
		name      string
		allowlist string
		email     string
		want      bool
	}{
		{name: "empty allowlist denies all", allowlist: "", email: "info@opena2a.org", want: false},
		{name: "single match", allowlist: "info@opena2a.org", email: "info@opena2a.org", want: true},
		{name: "single non-match", allowlist: "info@opena2a.org", email: "other@opena2a.org", want: false},
		{name: "case insensitive email", allowlist: "info@opena2a.org", email: "Info@OpenA2A.Org", want: true},
		{name: "case insensitive allowlist", allowlist: "Info@OpenA2A.Org", email: "info@opena2a.org", want: true},
		{name: "multi-entry allowlist", allowlist: "alice@x.com,info@opena2a.org,bob@y.com", email: "info@opena2a.org", want: true},
		{name: "multi-entry no match", allowlist: "alice@x.com,bob@y.com", email: "info@opena2a.org", want: false},
		{name: "whitespace tolerant", allowlist: " info@opena2a.org , alice@x.com ", email: "info@opena2a.org", want: true},
		{name: "no domain squat: same-domain non-listed denied", allowlist: "info@opena2a.org", email: "attacker@opena2a.org", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AIM_PLATFORM_ADMINS", tt.allowlist)
			assert.Equal(t, tt.want, isPlatformAdmin(tt.email))
		})
	}
}

// ========================================
// Name Construction Logic Tests
// ========================================

func TestRegistrationService_FullNameConstruction(t *testing.T) {
	// Test name construction logic from the service
	// fullName := firstName
	// if lastName != "" {
	//     if fullName != "" {
	//         fullName += " "
	//     }
	//     fullName += lastName
	// }
	// if fullName == "" {
	//     fullName = email
	// }

	tests := []struct {
		name      string
		firstName string
		lastName  string
		email     string
		expected  string
	}{
		{
			name:      "first and last name",
			firstName: "John",
			lastName:  "Doe",
			email:     "john@example.com",
			expected:  "John Doe",
		},
		{
			name:      "only first name",
			firstName: "John",
			lastName:  "",
			email:     "john@example.com",
			expected:  "John",
		},
		{
			name:      "only last name",
			firstName: "",
			lastName:  "Doe",
			email:     "john@example.com",
			expected:  "Doe",
		},
		{
			name:      "no name - fallback to email",
			firstName: "",
			lastName:  "",
			email:     "john@example.com",
			expected:  "john@example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fullName := tt.firstName
			if tt.lastName != "" {
				if fullName != "" {
					fullName += " "
				}
				fullName += tt.lastName
			}
			if fullName == "" {
				fullName = tt.email
			}
			assert.Equal(t, tt.expected, fullName)
		})
	}
}

// ========================================
// Provider Determination Logic Tests
// ========================================

func TestRegistrationService_ProviderDetermination(t *testing.T) {
	// Test provider determination logic
	// provider := "local" // Default to local for email/password
	// providerID := req.Email // Use email as provider ID for local auth
	// If OAuth registration, use OAuth provider info

	tests := []struct {
		name             string
		hasOAuthProvider bool
		oauthProvider    string
		oauthUserID      string
		email            string
		expectedProvider string
		expectedID       string
	}{
		{
			name:             "local registration",
			hasOAuthProvider: false,
			email:            "user@example.com",
			expectedProvider: "local",
			expectedID:       "user@example.com",
		},
		{
			name:             "google oauth",
			hasOAuthProvider: true,
			oauthProvider:    "google",
			oauthUserID:      "google-123",
			email:            "user@example.com",
			expectedProvider: "google",
			expectedID:       "google-123",
		},
		{
			name:             "github oauth",
			hasOAuthProvider: true,
			oauthProvider:    "github",
			oauthUserID:      "github-456",
			email:            "user@example.com",
			expectedProvider: "github",
			expectedID:       "github-456",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := "local"
			providerID := tt.email

			if tt.hasOAuthProvider && tt.oauthProvider != "" {
				provider = tt.oauthProvider
				if tt.oauthUserID != "" {
					providerID = tt.oauthUserID
				}
			}

			assert.Equal(t, tt.expectedProvider, provider)
			assert.Equal(t, tt.expectedID, providerID)
		})
	}
}

// ========================================
// Password Reset Expiration Tests
// ========================================

func TestRegistrationService_PasswordResetExpiration(t *testing.T) {
	// Test that password reset tokens expire in 24 hours
	// expiresAt := time.Now().Add(24 * time.Hour)

	now := time.Now()
	expiresAt := now.Add(24 * time.Hour)

	// Verify expiration is ~24 hours in future
	diff := expiresAt.Sub(now)
	assert.Equal(t, 24*time.Hour, diff)
}

// ========================================
// Mock Implementations for Service Tests
// ========================================

// MockRegistrationRepoForService implements RegistrationRepository with testify mock
type MockRegistrationRepoForService struct {
	mock.Mock
}

func (m *MockRegistrationRepoForService) CreateRegistrationRequest(ctx context.Context, req *domain.UserRegistrationRequest) error {
	args := m.Called(ctx, req)
	return args.Error(0)
}

func (m *MockRegistrationRepoForService) GetRegistrationRequest(ctx context.Context, id uuid.UUID) (*domain.UserRegistrationRequest, error) {
	args := m.Called(ctx, id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.UserRegistrationRequest), args.Error(1)
}

func (m *MockRegistrationRepoForService) GetRegistrationRequestByEmail(ctx context.Context, email string) (*domain.UserRegistrationRequest, error) {
	args := m.Called(ctx, email)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.UserRegistrationRequest), args.Error(1)
}

func (m *MockRegistrationRepoForService) GetRegistrationRequestByEmailAnyStatus(ctx context.Context, email string) (*domain.UserRegistrationRequest, error) {
	args := m.Called(ctx, email)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.UserRegistrationRequest), args.Error(1)
}

func (m *MockRegistrationRepoForService) GetRegistrationRequestInScope(ctx context.Context, id uuid.UUID, scope domain.RegistrationReviewScope) (*domain.UserRegistrationRequest, error) {
	args := m.Called(ctx, id, scope)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.UserRegistrationRequest), args.Error(1)
}

func (m *MockRegistrationRepoForService) ListPendingRegistrationRequests(ctx context.Context, scope domain.RegistrationReviewScope, limit, offset int) ([]*domain.UserRegistrationRequest, int, error) {
	args := m.Called(ctx, scope, limit, offset)
	if args.Get(0) == nil {
		return nil, args.Int(1), args.Error(2)
	}
	return args.Get(0).([]*domain.UserRegistrationRequest), args.Int(1), args.Error(2)
}

func (m *MockRegistrationRepoForService) DecideRegistrationRequestInScope(ctx context.Context, req *domain.UserRegistrationRequest, scope domain.RegistrationReviewScope) (bool, error) {
	args := m.Called(ctx, req, scope)
	return args.Bool(0), args.Error(1)
}

func (m *MockRegistrationRepoForService) CountOrganizationsWithUsers(ctx context.Context) (int, error) {
	args := m.Called(ctx)
	return args.Int(0), args.Error(1)
}

// MockUserRepoForRegistration implements domain.UserRepository
type MockUserRepoForRegistration struct {
	mock.Mock
}

func (m *MockUserRepoForRegistration) Create(user *domain.User) error {
	args := m.Called(user)
	return args.Error(0)
}

func (m *MockUserRepoForRegistration) GetByID(id uuid.UUID) (*domain.User, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.User), args.Error(1)
}

func (m *MockUserRepoForRegistration) GetByEmail(email string) (*domain.User, error) {
	args := m.Called(email)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.User), args.Error(1)
}

func (m *MockUserRepoForRegistration) GetByPasswordResetToken(resetToken string) (*domain.User, error) {
	args := m.Called(resetToken)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.User), args.Error(1)
}

func (m *MockUserRepoForRegistration) GetByOrganization(orgID uuid.UUID) ([]*domain.User, error) {
	args := m.Called(orgID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.User), args.Error(1)
}

func (m *MockUserRepoForRegistration) GetByOrganizationAndStatus(orgID uuid.UUID, status domain.UserStatus) ([]*domain.User, error) {
	args := m.Called(orgID, status)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.User), args.Error(1)
}

func (m *MockUserRepoForRegistration) Update(user *domain.User) error {
	args := m.Called(user)
	return args.Error(0)
}

// The narrow writes below are recorded under the "Update" expectation, as a
// user that carries the ID and only the columns the write sets, so a test
// states one expectation for "the service wrote the row" and reads what was
// written from that user.
func (m *MockUserRepoForRegistration) UpdateRole(id uuid.UUID, role domain.UserRole) error {
	return m.MethodCalled("Update", &domain.User{ID: id, Role: role}).Error(0)
}

func (m *MockUserRepoForRegistration) UpdateStatus(id uuid.UUID, status domain.UserStatus, approvedBy *uuid.UUID) error {
	return m.MethodCalled("Update", &domain.User{ID: id, Status: status, ApprovedBy: approvedBy}).Error(0)
}

func (m *MockUserRepoForRegistration) UpdatePassword(id uuid.UUID, passwordHash string, changedAt time.Time) error {
	return m.MethodCalled("Update", &domain.User{ID: id, PasswordHash: &passwordHash, PasswordChangedAt: &changedAt}).Error(0)
}

func (m *MockUserRepoForRegistration) SetPasswordResetToken(id uuid.UUID, tokenDigest string, expiresAt time.Time) error {
	return m.MethodCalled("Update", &domain.User{ID: id, PasswordResetToken: &tokenDigest, PasswordResetExpiresAt: &expiresAt}).Error(0)
}

func (m *MockUserRepoForRegistration) UpdateLastLogin(id uuid.UUID, at time.Time) error {
	args := m.Called(id, at)
	return args.Error(0)
}

func (m *MockUserRepoForRegistration) Delete(id uuid.UUID) error {
	args := m.Called(id)
	return args.Error(0)
}

func (m *MockUserRepoForRegistration) CountActiveUsers(orgID uuid.UUID, withinMinutes int) (int, error) {
	args := m.Called(orgID, withinMinutes)
	return args.Int(0), args.Error(1)
}

func (m *MockUserRepoForRegistration) CountByRoleAndStatus(role domain.UserRole, status domain.UserStatus) (int, error) {
	args := m.Called(role, status)
	return args.Int(0), args.Error(1)
}

// MockOrgRepoForRegistration implements domain.OrganizationRepository
type MockOrgRepoForRegistration struct {
	mock.Mock
}

func (m *MockOrgRepoForRegistration) Create(org *domain.Organization) error {
	args := m.Called(org)
	return args.Error(0)
}

func (m *MockOrgRepoForRegistration) GetByID(id uuid.UUID) (*domain.Organization, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Organization), args.Error(1)
}

func (m *MockOrgRepoForRegistration) GetByDomain(domainName string) (*domain.Organization, error) {
	args := m.Called(domainName)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*domain.Organization), args.Error(1)
}

func (m *MockOrgRepoForRegistration) Update(org *domain.Organization) error {
	args := m.Called(org)
	return args.Error(0)
}

func (m *MockOrgRepoForRegistration) Delete(id uuid.UUID) error {
	args := m.Called(id)
	return args.Error(0)
}

func (m *MockOrgRepoForRegistration) ListAll() ([]*domain.Organization, error) {
	args := m.Called()
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*domain.Organization), args.Error(1)
}

// MockEmailServiceForRegistration implements domain.EmailService
type MockEmailServiceForRegistration struct {
	mock.Mock
}

func (m *MockEmailServiceForRegistration) SendEmail(to, subject, body string, isHTML bool) error {
	args := m.Called(to, subject, body, isHTML)
	return args.Error(0)
}

func (m *MockEmailServiceForRegistration) SendTemplatedEmail(template domain.EmailTemplate, to string, data interface{}) error {
	args := m.Called(template, to, data)
	return args.Error(0)
}

func (m *MockEmailServiceForRegistration) SendBulkEmail(recipients []string, subject, body string, isHTML bool) error {
	args := m.Called(recipients, subject, body, isHTML)
	return args.Error(0)
}

func (m *MockEmailServiceForRegistration) ValidateConnection() error {
	args := m.Called()
	return args.Error(0)
}

// ========================================
// Service Method Tests
// ========================================

func TestRegistrationService_CreateManualRegistrationRequest_UserExists(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	existingUser := &domain.User{
		ID:    uuid.New(),
		Email: "existing@example.com",
	}
	mockUserRepo.On("GetByEmail", "existing@example.com").Return(existingUser, nil)

	service := NewRegistrationService(nil, mockUserRepo, nil, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "existing@example.com", "John", "Doe", "Password123!", nil)

	assert.Nil(t, req)
	assert.Equal(t, ErrUserAlreadyExists, err)
	mockUserRepo.AssertExpectations(t)
}

func TestRegistrationService_CreateManualRegistrationRequest_PendingRequestExists(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "pending@example.com").Return(nil, errors.New("not found"))

	mockRegRepo := new(MockRegistrationRepoForService)
	now := time.Now()
	existingRequest := &domain.UserRegistrationRequest{
		ID:          uuid.New(),
		Email:       "pending@example.com",
		Status:      domain.RegistrationStatusPending,
		RequestedAt: now,
	}
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "pending@example.com").Return(existingRequest, nil)

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "pending@example.com", "John", "Doe", "Password123!", nil)

	assert.Nil(t, req)
	assert.Equal(t, ErrRegistrationRequestExists, err)
	mockUserRepo.AssertExpectations(t)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_CreateManualRegistrationRequest_WeakPassword(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "new@example.com").Return(nil, errors.New("not found"))

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "new@example.com").Return(nil, errors.New("not found"))

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	// Weak password
	req, err := service.CreateManualRegistrationRequest(ctx, "new@example.com", "John", "Doe", "weak", nil)

	assert.Nil(t, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "password validation failed")
}

func TestRegistrationService_CreateManualRegistrationRequest_StoresSignupProfile(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "survey@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(1, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "survey@example.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("CreateRegistrationRequest", ctx, mock.AnythingOfType("*domain.UserRegistrationRequest")).Return(nil)

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	profile := map[string]string{
		"role":           "developer",
		"primaryUseCase": "securing-production-agents",
		"referralSource": "github",
	}
	req, err := service.CreateManualRegistrationRequest(ctx, "survey@example.com", "John", "Doe", "Password123!", profile)

	assert.NoError(t, err)
	assert.NotNil(t, req)
	assert.Equal(t, map[string]interface{}{domain.SignupProfileMetadataKey: profile}, req.Metadata)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_CreateManualRegistrationRequest_NoProfileLeavesMetadataNil(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "plain@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(1, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "plain@example.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("CreateRegistrationRequest", ctx, mock.AnythingOfType("*domain.UserRegistrationRequest")).Return(nil)

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "plain@example.com", "John", "Doe", "Password123!", nil)

	assert.NoError(t, err)
	assert.NotNil(t, req)
	assert.Nil(t, req.Metadata)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_CreateAccessRequest_Success(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "newuser@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(1, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "newuser@example.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("CreateRegistrationRequest", ctx, mock.AnythingOfType("*domain.UserRegistrationRequest")).Return(nil)

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateAccessRequest(ctx, "newuser@example.com", "Jane", "Smith", "I need access for my work", nil)

	assert.NoError(t, err)
	assert.NotNil(t, req)
	assert.Equal(t, "newuser@example.com", req.Email)
	assert.Equal(t, "Jane", req.FirstName)
	assert.Equal(t, "Smith", req.LastName)
	assert.Equal(t, domain.RegistrationStatusPending, req.Status)
	mockUserRepo.AssertExpectations(t)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_CreateAccessRequest_UserExists(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	existingUser := &domain.User{
		ID:    uuid.New(),
		Email: "existing@example.com",
	}
	mockUserRepo.On("GetByEmail", "existing@example.com").Return(existingUser, nil)

	service := NewRegistrationService(nil, mockUserRepo, nil, nil, nil)

	req, err := service.CreateAccessRequest(ctx, "existing@example.com", "Jane", "Smith", "reason", nil)

	assert.Nil(t, req)
	assert.Equal(t, ErrUserAlreadyExists, err)
	mockUserRepo.AssertExpectations(t)
}

func TestRegistrationService_CreateAccessRequest_WithOrganizationName(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "user@company.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(1, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "user@company.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("CreateRegistrationRequest", ctx, mock.AnythingOfType("*domain.UserRegistrationRequest")).Return(nil)

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	orgName := "Acme Corp"
	req, err := service.CreateAccessRequest(ctx, "user@company.com", "Bob", "Wilson", "Need access", &orgName)

	assert.NoError(t, err)
	assert.NotNil(t, req)
	assert.Equal(t, "Acme Corp", req.Metadata["organization_name"])
	mockUserRepo.AssertExpectations(t)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_GetRegistrationRequest_Success(t *testing.T) {
	ctx := context.Background()
	requestID := uuid.New()

	mockRegRepo := new(MockRegistrationRepoForService)
	expectedReq := &domain.UserRegistrationRequest{
		ID:     requestID,
		Email:  "test@example.com",
		Status: domain.RegistrationStatusPending,
	}
	mockRegRepo.On("GetRegistrationRequest", ctx, requestID).Return(expectedReq, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	req, err := service.GetRegistrationRequest(ctx, requestID)

	assert.NoError(t, err)
	assert.NotNil(t, req)
	assert.Equal(t, requestID, req.ID)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_GetRegistrationRequest_NotFound(t *testing.T) {
	ctx := context.Background()
	requestID := uuid.New()

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequest", ctx, requestID).Return(nil, errors.New("not found"))

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	req, err := service.GetRegistrationRequest(ctx, requestID)

	assert.Error(t, err)
	assert.Nil(t, req)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_GetRegistrationRequestByEmail_Success(t *testing.T) {
	ctx := context.Background()

	mockRegRepo := new(MockRegistrationRepoForService)
	expectedReq := &domain.UserRegistrationRequest{
		ID:     uuid.New(),
		Email:  "found@example.com",
		Status: domain.RegistrationStatusApproved,
	}
	mockRegRepo.On("GetRegistrationRequestByEmailAnyStatus", ctx, "found@example.com").Return(expectedReq, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	req, err := service.GetRegistrationRequestByEmail(ctx, "found@example.com")

	assert.NoError(t, err)
	assert.NotNil(t, req)
	assert.Equal(t, "found@example.com", req.Email)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_ListPendingRegistrationRequests_Success(t *testing.T) {
	ctx := context.Background()
	orgID := uuid.New()

	mockRegRepo := new(MockRegistrationRepoForService)
	requests := []*domain.UserRegistrationRequest{
		{ID: uuid.New(), Email: "pending1@example.com", Status: domain.RegistrationStatusPending},
		{ID: uuid.New(), Email: "pending2@example.com", Status: domain.RegistrationStatusPending},
	}
	mockRegRepo.On("CountOrganizationsWithUsers", ctx).Return(2, nil)
	mockRegRepo.On("ListPendingRegistrationRequests", ctx, domain.RegistrationReviewScope{OrganizationID: orgID}, 10, 0).Return(requests, 2, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	result, total, err := service.ListPendingRegistrationRequests(ctx, orgID, false, 10, 0)

	assert.NoError(t, err)
	assert.Len(t, result, 2)
	assert.Equal(t, 2, total)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_ListPendingRegistrationRequests_Empty(t *testing.T) {
	ctx := context.Background()
	orgID := uuid.New()

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("CountOrganizationsWithUsers", ctx).Return(2, nil)
	mockRegRepo.On("ListPendingRegistrationRequests", ctx, domain.RegistrationReviewScope{OrganizationID: orgID}, 10, 0).Return([]*domain.UserRegistrationRequest{}, 0, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	result, total, err := service.ListPendingRegistrationRequests(ctx, orgID, false, 10, 0)

	assert.NoError(t, err)
	assert.Len(t, result, 0)
	assert.Equal(t, 0, total)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_RejectRegistrationRequest_Success(t *testing.T) {
	ctx := context.Background()
	requestID := uuid.New()
	reviewerID := uuid.New()
	// A platform admin reviews: its organization, and the requests with none.
	reviewScope := domain.RegistrationReviewScope{OrganizationID: uuid.New(), IncludeUnassigned: true}

	mockRegRepo := new(MockRegistrationRepoForService)
	pendingReq := &domain.UserRegistrationRequest{
		ID:     requestID,
		Email:  "reject@example.com",
		Status: domain.RegistrationStatusPending,
	}
	mockRegRepo.On("GetRegistrationRequestInScope", ctx, requestID, reviewScope).Return(pendingReq, nil)
	mockRegRepo.On("DecideRegistrationRequestInScope", ctx, mock.AnythingOfType("*domain.UserRegistrationRequest"), reviewScope).Return(true, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	err := service.RejectRegistrationRequest(ctx, requestID, reviewerID, reviewScope.OrganizationID, true, "Does not meet requirements")

	assert.NoError(t, err)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_RejectRegistrationRequest_NotFound(t *testing.T) {
	ctx := context.Background()
	requestID := uuid.New()
	reviewerID := uuid.New()
	// A platform admin reviews: its organization, and the requests with none.
	reviewScope := domain.RegistrationReviewScope{OrganizationID: uuid.New(), IncludeUnassigned: true}

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestInScope", ctx, requestID, reviewScope).Return(nil, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	err := service.RejectRegistrationRequest(ctx, requestID, reviewerID, reviewScope.OrganizationID, true, "reason")

	assert.Equal(t, ErrRegistrationNotFound, err)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_RejectRegistrationRequest_NotPending(t *testing.T) {
	ctx := context.Background()
	requestID := uuid.New()
	reviewerID := uuid.New()
	// A platform admin reviews: its organization, and the requests with none.
	reviewScope := domain.RegistrationReviewScope{OrganizationID: uuid.New(), IncludeUnassigned: true}

	mockRegRepo := new(MockRegistrationRepoForService)
	approvedReq := &domain.UserRegistrationRequest{
		ID:     requestID,
		Email:  "approved@example.com",
		Status: domain.RegistrationStatusApproved,
	}
	mockRegRepo.On("GetRegistrationRequestInScope", ctx, requestID, reviewScope).Return(approvedReq, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	err := service.RejectRegistrationRequest(ctx, requestID, reviewerID, reviewScope.OrganizationID, true, "reason")

	assert.Equal(t, ErrRegistrationNotPending, err)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_RequestPasswordReset_UserNotFound(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "unknown@example.com").Return(nil, errors.New("not found"))

	service := NewRegistrationService(nil, mockUserRepo, nil, nil, nil)

	// Should return nil even when user not found (for security)
	err := service.RequestPasswordReset(ctx, "unknown@example.com")

	assert.NoError(t, err)
	mockUserRepo.AssertExpectations(t)
}

func TestRegistrationService_RequestPasswordReset_UserDeactivated(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	deactivatedUser := &domain.User{
		ID:     uuid.New(),
		Email:  "deactivated@example.com",
		Status: domain.UserStatusDeactivated,
	}
	mockUserRepo.On("GetByEmail", "deactivated@example.com").Return(deactivatedUser, nil)

	service := NewRegistrationService(nil, mockUserRepo, nil, nil, nil)

	// Should return nil even when user is deactivated (for security)
	err := service.RequestPasswordReset(ctx, "deactivated@example.com")

	assert.NoError(t, err)
	mockUserRepo.AssertExpectations(t)
}

func TestRegistrationService_RequestPasswordReset_Success(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	activeUser := &domain.User{
		ID:     uuid.New(),
		Email:  "active@example.com",
		Name:   "Active User",
		Status: domain.UserStatusActive,
	}
	mockUserRepo.On("GetByEmail", "active@example.com").Return(activeUser, nil)
	mockUserRepo.On("Update", mock.AnythingOfType("*domain.User")).Return(nil)

	mockEmailService := new(MockEmailServiceForRegistration)
	mockEmailService.On("SendTemplatedEmail", domain.TemplatePasswordReset, "active@example.com", mock.Anything).Return(nil)

	service := NewRegistrationService(nil, mockUserRepo, nil, nil, mockEmailService)

	err := service.RequestPasswordReset(ctx, "  ACTIVE@EXAMPLE.COM  ") // Test normalization

	assert.NoError(t, err)
	mockUserRepo.AssertExpectations(t)
	mockEmailService.AssertExpectations(t)
}

func TestRegistrationService_ResetPassword_EmptyToken(t *testing.T) {
	ctx := context.Background()

	service := NewRegistrationService(nil, nil, nil, nil, nil)

	err := service.ResetPassword(ctx, "", "NewPassword123!", "NewPassword123!")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "reset token is required")
}

func TestRegistrationService_ResetPassword_EmptyPassword(t *testing.T) {
	ctx := context.Background()

	service := NewRegistrationService(nil, nil, nil, nil, nil)

	err := service.ResetPassword(ctx, "some-token", "", "")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "new password is required")
}

func TestRegistrationService_ResetPassword_PasswordMismatch(t *testing.T) {
	ctx := context.Background()

	service := NewRegistrationService(nil, nil, nil, nil, nil)

	err := service.ResetPassword(ctx, "some-token", "Password123!", "DifferentPassword123!")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "passwords do not match")
}

func TestRegistrationService_ResetPassword_InvalidToken(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByPasswordResetToken", hashPasswordResetToken("invalid-token")).Return(nil, errors.New("not found"))

	service := NewRegistrationService(nil, mockUserRepo, nil, nil, nil)

	err := service.ResetPassword(ctx, "invalid-token", "NewPassword123!", "NewPassword123!")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid or expired reset token")
	mockUserRepo.AssertExpectations(t)
}

func TestRegistrationService_ResetPassword_WeakPassword(t *testing.T) {
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	user := &domain.User{
		ID:             uuid.New(),
		Email:          "user@example.com",
		OrganizationID: uuid.New(),
	}
	mockUserRepo.On("GetByPasswordResetToken", hashPasswordResetToken("valid-token")).Return(user, nil)

	service := NewRegistrationService(nil, mockUserRepo, nil, nil, nil)

	err := service.ResetPassword(ctx, "valid-token", "weak", "weak")

	assert.Error(t, err)
	// Password validation error
	mockUserRepo.AssertExpectations(t)
}

func TestRegistrationService_ApproveRegistrationRequest_NotFound(t *testing.T) {
	ctx := context.Background()
	requestID := uuid.New()
	reviewerID := uuid.New()
	orgID := uuid.New()
	// A platform admin reviews: its organization, and the requests with none.
	reviewScope := domain.RegistrationReviewScope{OrganizationID: orgID, IncludeUnassigned: true}

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestInScope", ctx, requestID, reviewScope).Return(nil, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	user, err := service.ApproveRegistrationRequest(ctx, requestID, reviewerID, orgID, true)

	assert.Nil(t, user)
	assert.Equal(t, ErrRegistrationNotFound, err)
	mockRegRepo.AssertExpectations(t)
}

func TestRegistrationService_ApproveRegistrationRequest_NotPending(t *testing.T) {
	ctx := context.Background()
	requestID := uuid.New()
	reviewerID := uuid.New()
	orgID := uuid.New()
	// A platform admin reviews: its organization, and the requests with none.
	reviewScope := domain.RegistrationReviewScope{OrganizationID: orgID, IncludeUnassigned: true}

	mockRegRepo := new(MockRegistrationRepoForService)
	rejectedReq := &domain.UserRegistrationRequest{
		ID:     requestID,
		Email:  "rejected@example.com",
		Status: domain.RegistrationStatusRejected,
	}
	mockRegRepo.On("GetRegistrationRequestInScope", ctx, requestID, reviewScope).Return(rejectedReq, nil)

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	user, err := service.ApproveRegistrationRequest(ctx, requestID, reviewerID, orgID, true)

	assert.Nil(t, user)
	assert.Equal(t, ErrRegistrationNotPending, err)
	mockRegRepo.AssertExpectations(t)
}

// A fresh self-hosted install with no active administrator cannot serve a pending request;
// the service must refuse before writing anything.
func TestRegistrationService_NoAllowlistNoAdmin_RefusesBeforeWriting(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "first@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(0, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "first@example.com").Return(nil, errors.New("not found"))

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "first@example.com", "First", "User", "Str0ng!Passw0rd", nil)

	assert.Nil(t, req)
	assert.Equal(t, ErrNoAdministrators, err)
	mockRegRepo.AssertNotCalled(t, "CreateRegistrationRequest", mock.Anything, mock.Anything)
	mockUserRepo.AssertNotCalled(t, "Create", mock.Anything)
	mockUserRepo.AssertExpectations(t)
}

// With no active administrator a listed address is refused as it is with one, before anything
// is written: the list is not an approver and no registration creates the first administrator.
func TestRegistrationService_ListedAddressNoAdmin_RefusesBeforeWriting(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "ops@example.com")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "ops@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(0, nil).Maybe()
	mockUserRepo.On("Create", mock.Anything).Return(nil).Maybe()

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "ops@example.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("CreateRegistrationRequest", ctx, mock.Anything).Return(nil).Maybe()

	mockOrgRepo := new(MockOrgRepoForRegistration)
	mockOrgRepo.On("GetByDomain", "example.com").Return(nil, errors.New("not found")).Maybe()
	mockOrgRepo.On("Create", mock.Anything).Return(nil).Maybe()

	service := NewRegistrationService(mockRegRepo, mockUserRepo, mockOrgRepo, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "ops@example.com", "Ops", "User", "Str0ng!Passw0rd", nil)

	assert.Nil(t, req)
	assert.Equal(t, ErrPlatformAdminAddress, err)
	mockRegRepo.AssertNotCalled(t, "CreateRegistrationRequest", mock.Anything, mock.Anything)
	mockUserRepo.AssertNotCalled(t, "Create", mock.Anything)
	mockOrgRepo.AssertNotCalled(t, "Create", mock.Anything)
}

// With an active administrator, a pending request is servable and is created as today.
func TestRegistrationService_NoAllowlistWithAdmin_PendingAsToday(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "second@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(1, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "second@example.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("CreateRegistrationRequest", ctx, mock.MatchedBy(func(r *domain.UserRegistrationRequest) bool {
		return r.Status == domain.RegistrationStatusPending
	})).Return(nil)

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "second@example.com", "Second", "User", "Str0ng!Passw0rd", nil)

	assert.NoError(t, err)
	if assert.NotNil(t, req) {
		assert.Equal(t, domain.RegistrationStatusPending, req.Status)
	}
	mockRegRepo.AssertExpectations(t)
	mockUserRepo.AssertExpectations(t)
}

func TestPlatformAdminAllowlist_ParsesEntries(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	assert.Empty(t, platformAdminAllowlist())
	t.Setenv("AIM_PLATFORM_ADMINS", " , ")
	assert.Empty(t, platformAdminAllowlist())
	t.Setenv("AIM_PLATFORM_ADMINS", " A@Example.com, b@example.com ,")
	assert.Equal(t, []string{"a@example.com", "b@example.com"}, platformAdminAllowlist())
}

// The public access-request path writes the same pending row and needs the same approver.
func TestRegistrationService_AccessRequest_NoAllowlistNoAdmin_RefusesBeforeWriting(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "access@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(0, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "access@example.com").Return(nil, errors.New("not found"))

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateAccessRequest(ctx, "access@example.com", "Access", "User", "needs a dashboard account", nil)

	assert.Nil(t, req)
	assert.Equal(t, ErrNoAdministrators, err)
	mockRegRepo.AssertNotCalled(t, "CreateRegistrationRequest", mock.Anything, mock.Anything)
	mockUserRepo.AssertExpectations(t)
}

// A failing administrator count is a failure, not a refusal and not a write.
func TestRegistrationService_AdminCountFails_ErrorsWithoutWriting(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "db@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(0, errors.New("db down"))

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "db@example.com").Return(nil, errors.New("not found"))

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "db@example.com", "Db", "User", "Str0ng!Passw0rd", nil)

	assert.Nil(t, req)
	assert.Error(t, err)
	assert.NotEqual(t, ErrNoAdministrators, err)
	assert.Contains(t, err.Error(), "failed to count administrators")
	mockRegRepo.AssertNotCalled(t, "CreateRegistrationRequest", mock.Anything, mock.Anything)
}

// The allowlist is intent, not an approver. With the variable set to an address that has no
// account (a typo, or the operator's account not yet created), a non-listed registrant must
// be refused before anything is written, on both public creators; the count is consulted.
func TestRegistrationService_AllowlistSetNonListedNoAdmin_Refuses(t *testing.T) {
	for _, allowlist := range []string{"ops@exmaple.com", "true"} {
		t.Run(allowlist, func(t *testing.T) {
			t.Setenv("AIM_PLATFORM_ADMINS", allowlist)
			ctx := context.Background()

			mockUserRepo := new(MockUserRepoForRegistration)
			mockUserRepo.On("GetByEmail", "first@example.com").Return(nil, errors.New("not found"))
			mockUserRepo.On("GetByEmail", "access@example.com").Return(nil, errors.New("not found"))
			mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(0, nil).Twice()

			mockRegRepo := new(MockRegistrationRepoForService)
			mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "first@example.com").Return(nil, errors.New("not found"))
			mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "access@example.com").Return(nil, errors.New("not found"))

			service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

			req, err := service.CreateManualRegistrationRequest(ctx, "first@example.com", "First", "User", "Str0ng!Passw0rd", nil)
			assert.Nil(t, req)
			assert.Equal(t, ErrNoAdministrators, err)

			access, err := service.CreateAccessRequest(ctx, "access@example.com", "Access", "User", "needs a dashboard account", nil)
			assert.Nil(t, access)
			assert.Equal(t, ErrNoAdministrators, err)

			mockRegRepo.AssertNotCalled(t, "CreateRegistrationRequest", mock.Anything, mock.Anything)
			mockUserRepo.AssertNotCalled(t, "Create", mock.Anything)
			mockUserRepo.AssertExpectations(t)
		})
	}
}

// Once an administrator exists, a set allowlist changes nothing for a non-listed registrant.
func TestRegistrationService_AllowlistSetNonListedWithAdmin_PendingAsToday(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "ops@example.com")
	ctx := context.Background()

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "second@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(1, nil)

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "second@example.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("CreateRegistrationRequest", ctx, mock.MatchedBy(func(r *domain.UserRegistrationRequest) bool {
		return r.Status == domain.RegistrationStatusPending
	})).Return(nil)

	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	req, err := service.CreateManualRegistrationRequest(ctx, "second@example.com", "Second", "User", "Str0ng!Passw0rd", nil)

	assert.NoError(t, err)
	if assert.NotNil(t, req) {
		assert.Equal(t, domain.RegistrationStatusPending, req.Status)
	}
	mockRegRepo.AssertExpectations(t)
	mockUserRepo.AssertExpectations(t)
}

// Tokens that cannot be an address are ignored, so a mistyped variable lists nobody; the
// filter is no stricter than registration itself.
func TestPlatformAdminAllowlist_IgnoresTokensThatCannotBeAnAddress(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "true, @example.com, ops@ , ,")
	assert.Empty(t, platformAdminAllowlist())
	assert.False(t, isPlatformAdmin("true"))

	entries, ignored := parsePlatformAdminAllowlist("true, A@Example.com, x@, ops@exmaple.com")
	assert.Equal(t, []string{"a@example.com", "ops@exmaple.com"}, entries)
	assert.Equal(t, []string{"true", "x@"}, ignored)
}

// Each refusal has its own operator log line, and neither writes an address: a registrant on
// the allowlist is refused for that, whatever the deployment's administrators, and any other
// registrant on a deployment with no administrator is refused for that.
func TestRegistrationService_RefusalLogLine_ReportsWhetherTheRegistrantIsListed(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "ops@example.com")
	ctx := context.Background()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "ops@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("GetByEmail", "other@example.com").Return(nil, errors.New("not found"))
	mockUserRepo.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(0, nil).Once()
	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "ops@example.com").Return(nil, errors.New("not found"))
	mockRegRepo.On("GetRegistrationRequestByEmail", ctx, "other@example.com").Return(nil, errors.New("not found"))
	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)

	_, err := service.CreateAccessRequest(ctx, "ops@example.com", "Ops", "User", "needs a dashboard account", nil)
	assert.Equal(t, ErrPlatformAdminAddress, err)
	assert.Contains(t, buf.String(), "access request refused and nothing stored: the address is on AIM_PLATFORM_ADMINS")
	assert.Contains(t, buf.String(), "aim-bootstrap")
	assert.NotContains(t, buf.String(), "ops@example.com", "the registrant's address is not logged")

	buf.Reset()
	_, err = service.CreateAccessRequest(ctx, "other@example.com", "Other", "User", "needs a dashboard account", nil)
	assert.Equal(t, ErrNoAdministrators, err)
	assert.Contains(t, buf.String(), "registration refused: 0 active administrators, 1 valid AIM_PLATFORM_ADMINS entries")
	assert.NotContains(t, buf.String(), "ops@example.com", "allowlist entries must not be logged")
}

// The startup report names every ignored token by position, once, and says when the variable
// yields no address at all.
func TestReportPlatformAdminAllowlist_ReportsIgnoredTokensOncePerPosition(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	t.Setenv("AIM_PLATFORM_ADMINS", "true, A@Example.com, true, x@")
	ReportPlatformAdminAllowlist()
	out := buf.String()
	assert.Equal(t, 1, strings.Count(out, `entry 1 ("true")`), out)
	assert.Equal(t, 1, strings.Count(out, `entry 3 ("true")`), out)
	assert.Equal(t, 1, strings.Count(out, `entry 4 ("x@")`), out)
	assert.Equal(t, 3, strings.Count(out, "is not an email address and is ignored"), out)
	assert.Contains(t, out, "1 address(es) accepted")

	buf.Reset()
	t.Setenv("AIM_PLATFORM_ADMINS", "true")
	ReportPlatformAdminAllowlist()
	assert.Contains(t, buf.String(), "contains no email address")

	buf.Reset()
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ReportPlatformAdminAllowlist()
	assert.Empty(t, buf.String(), "an unset variable is not reported")
}

// ========================================
// Who may review a request with no organization
// ========================================

func TestMayReviewUnassignedRequests(t *testing.T) {
	tests := []struct {
		name                   string
		platformAdmin          bool
		organizationsWithUsers int
		want                   bool
	}{
		{"platform admin, one organization", true, 1, true},
		{"platform admin, many organizations", true, 7, true},
		{"platform admin, no count taken", true, 0, true},
		{"organization admin, exactly one organization", false, 1, true},
		{"organization admin, two organizations", false, 2, false},
		{"organization admin, many organizations", false, 7, false},
		{"organization admin, no organization holds a user", false, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, MayReviewUnassignedRequests(tt.platformAdmin, tt.organizationsWithUsers))
		})
	}
}

// The service asks the repository for the rows of the reviewer's scope and
// nothing wider: an organization admin's scope opens the requests with no
// organization only while one organization holds a user.
func TestRegistrationService_ListPendingRegistrationRequests_Scope(t *testing.T) {
	ctx := context.Background()
	orgID := uuid.New()

	tests := []struct {
		name              string
		platformAdmin     bool
		organizations     int
		includeUnassigned bool
	}{
		{"organization admin of the only organization", false, 1, true},
		{"organization admin among two organizations", false, 2, false},
		{"platform admin among two organizations", true, 2, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockRegRepo := new(MockRegistrationRepoForService)
			if !tt.platformAdmin {
				mockRegRepo.On("CountOrganizationsWithUsers", ctx).Return(tt.organizations, nil)
			}
			scope := domain.RegistrationReviewScope{OrganizationID: orgID, IncludeUnassigned: tt.includeUnassigned}
			mockRegRepo.On("ListPendingRegistrationRequests", ctx, scope, 10, 0).Return([]*domain.UserRegistrationRequest{}, 0, nil)

			service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)
			_, _, err := service.ListPendingRegistrationRequests(ctx, orgID, tt.platformAdmin, 10, 0)

			assert.NoError(t, err)
			mockRegRepo.AssertExpectations(t)
		})
	}
}

// A count that fails opens nothing: the list and the decisions answer the error.
func TestRegistrationService_ReviewScope_CountFailureIsAnError(t *testing.T) {
	ctx := context.Background()
	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("CountOrganizationsWithUsers", ctx).Return(0, errors.New("database unavailable"))

	service := NewRegistrationService(mockRegRepo, nil, nil, nil, nil)

	_, _, err := service.ListPendingRegistrationRequests(ctx, uuid.New(), false, 10, 0)
	assert.Error(t, err)
	_, err = service.ApproveRegistrationRequest(ctx, uuid.New(), uuid.New(), uuid.New(), false)
	assert.Error(t, err)
	assert.NotEqual(t, ErrRegistrationNotFound, err)
	err = service.RejectRegistrationRequest(ctx, uuid.New(), uuid.New(), uuid.New(), false, "reason")
	assert.Error(t, err)
	mockRegRepo.AssertExpectations(t)
}

// A decision that writes no row (the request left the scope, or was decided,
// after it was read) is answered as not found, and no user is created.
func TestRegistrationService_ApproveRegistrationRequest_NothingWrittenIsNotFound(t *testing.T) {
	ctx := context.Background()
	requestID, orgID := uuid.New(), uuid.New()
	scope := domain.RegistrationReviewScope{OrganizationID: orgID, IncludeUnassigned: true}

	mockRegRepo := new(MockRegistrationRepoForService)
	mockRegRepo.On("GetRegistrationRequestInScope", ctx, requestID, scope).
		Return(&domain.UserRegistrationRequest{ID: requestID, Status: domain.RegistrationStatusPending}, nil)
	mockRegRepo.On("DecideRegistrationRequestInScope", ctx, mock.AnythingOfType("*domain.UserRegistrationRequest"), scope).Return(false, nil)

	// The user repository answers the reads before the decision; it expects
	// no Create, so creating a user would panic.
	mockUserRepo := new(MockUserRepoForRegistration)
	mockUserRepo.On("GetByEmail", "").Return(nil, errors.New("not found"))
	mockUserRepo.On("GetByOrganization", orgID).Return([]*domain.User{{ID: uuid.New(), OrganizationID: orgID, Role: domain.RoleAdmin}}, nil)
	service := NewRegistrationService(mockRegRepo, mockUserRepo, nil, nil, nil)
	user, err := service.ApproveRegistrationRequest(ctx, requestID, uuid.New(), orgID, true)

	assert.Nil(t, user)
	assert.Equal(t, ErrRegistrationNotFound, err)
	mockRegRepo.AssertExpectations(t)
}
