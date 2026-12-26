package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
)

var (
	ErrRegistrationNotFound      = errors.New("registration request not found")
	ErrRegistrationNotPending    = errors.New("registration request is not pending")
	ErrUserAlreadyExists         = errors.New("user with this email already exists")
	ErrRegistrationRequestExists = errors.New("registration request with this email already exists")
	// ErrNoAdministrators: the request would wait for an approval nobody in this deployment can give.
	ErrNoAdministrators = errors.New("no administrator can approve a registration request in this deployment")
	// ErrPlatformAdminAddress: the address is on AIM_PLATFORM_ADMINS, and no
	// registration, approval or role change makes the account of a platform
	// administrator.
	ErrPlatformAdminAddress = errors.New("this address is on the platform administrator list (AIM_PLATFORM_ADMINS): a platform administrator account is made by the start seed (ADMIN_EMAIL and ADMIN_PASSWORD) or by aim-bootstrap, not by a registration, an approval or a role change")
	// ErrOrganizationHasNoAdministrator: an approval would create the first
	// user of an organization. An approved registrant is a viewer, so the
	// organization would have a user and nobody to administer it.
	ErrOrganizationHasNoAdministrator = errors.New("the organization has no administrator: a registration is approved into an organization that already has one, made by the start seed (ADMIN_EMAIL and ADMIN_PASSWORD) or by aim-bootstrap")
	// ResetPassword refusals the caller can act on. A mismatched confirmation
	// is auth.ErrPasswordMismatch and a weak password is the validator's error.
	ErrResetTokenRequired  = errors.New("reset token is required")
	ErrNewPasswordRequired = errors.New("new password is required")
	ErrResetTokenInvalid   = errors.New("invalid or expired reset token")
)

// RegistrationRepository defines the interface for registration data persistence
type RegistrationRepository interface {
	// Registration requests
	CreateRegistrationRequest(ctx context.Context, req *domain.UserRegistrationRequest) error
	GetRegistrationRequest(ctx context.Context, id uuid.UUID) (*domain.UserRegistrationRequest, error)
	GetRegistrationRequestByEmail(ctx context.Context, email string) (*domain.UserRegistrationRequest, error)
	GetRegistrationRequestByEmailAnyStatus(ctx context.Context, email string) (*domain.UserRegistrationRequest, error)

	// What a reviewer's request reads and writes. Each carries the reviewer's
	// scope into the query, so a row outside it is never read or written.
	GetRegistrationRequestInScope(ctx context.Context, id uuid.UUID, scope domain.RegistrationReviewScope) (*domain.UserRegistrationRequest, error)
	ListPendingRegistrationRequests(ctx context.Context, scope domain.RegistrationReviewScope, limit, offset int) ([]*domain.UserRegistrationRequest, int, error)
	DecideRegistrationRequestInScope(ctx context.Context, req *domain.UserRegistrationRequest, scope domain.RegistrationReviewScope) (bool, error)
	// CountOrganizationsWithUsers counts the organizations that hold a user.
	CountOrganizationsWithUsers(ctx context.Context) (int, error)
}

// MayReviewUnassignedRequests is the one place that decides who may list,
// approve and reject a registration request that has no organization.
//
// A platform admin may, always. An organization admin may only while exactly
// one organization of the server holds a user: there the admin is the
// operator's own, and nobody else could decide the request. Such an install
// makes its first admin from ADMIN_EMAIL and ADMIN_PASSWORD or with
// aim-bootstrap, and neither puts the address on AIM_PLATFORM_ADMINS, so
// without this the requests would wait for nobody. Once a second organization
// holds a user, an organization admin sees the rows of its own organization
// and no others.
func MayReviewUnassignedRequests(platformAdmin bool, organizationsWithUsers int) bool {
	return platformAdmin || organizationsWithUsers == 1
}

// registrationReviewScope builds the scope of a reviewer of orgID.
func (s *RegistrationService) registrationReviewScope(ctx context.Context, orgID uuid.UUID, platformAdmin bool) (domain.RegistrationReviewScope, error) {
	scope := domain.RegistrationReviewScope{OrganizationID: orgID}
	if platformAdmin {
		scope.IncludeUnassigned = MayReviewUnassignedRequests(true, 0)
		return scope, nil
	}
	organizations, err := s.registrationRepo.CountOrganizationsWithUsers(ctx)
	if err != nil {
		return scope, fmt.Errorf("failed to count organizations: %w", err)
	}
	scope.IncludeUnassigned = MayReviewUnassignedRequests(false, organizations)
	return scope, nil
}

// RegistrationService handles user registration and approval workflows
type RegistrationService struct {
	registrationRepo RegistrationRepository
	userRepo         domain.UserRepository
	orgRepo          domain.OrganizationRepository
	auditService     *AuditService
	emailService     domain.EmailService
	sdkTokenRepo     domain.SDKTokenRepository
}

// SetSDKTokenRepository attaches the sdk_tokens rows a password reset
// revokes: ResetPassword marks each row of the user not yet revoked as
// revoked, with the reason domain.SDKTokenRevokeReasonPasswordChanged. With
// none attached, a reset revokes no row.
func (s *RegistrationService) SetSDKTokenRepository(repo domain.SDKTokenRepository) {
	s.sdkTokenRepo = repo
}

func NewRegistrationService(
	registrationRepo RegistrationRepository,
	userRepo domain.UserRepository,
	orgRepo domain.OrganizationRepository,
	auditService *AuditService,
	emailService domain.EmailService,
) *RegistrationService {
	return &RegistrationService{
		registrationRepo: registrationRepo,
		userRepo:         userRepo,
		orgRepo:          orgRepo,
		auditService:     auditService,
		emailService:     emailService,
	}
}

// CreateManualRegistrationRequest creates a registration request for email/password user registration.
// signupProfile holds optional, already-validated questionnaire answers
// (see domain.BuildSignupProfile); pass nil when none were given.
func (s *RegistrationService) CreateManualRegistrationRequest(
	ctx context.Context,
	email, firstName, lastName, password string,
	signupProfile map[string]string,
) (*domain.UserRegistrationRequest, error) {
	// Check if user already exists
	existingUser, err := s.userRepo.GetByEmail(email)
	if err == nil && existingUser != nil {
		return nil, ErrUserAlreadyExists
	}

	// Check if a registration request already exists for this email
	existingRequest, err := s.registrationRepo.GetRegistrationRequestByEmail(ctx, email)
	if err == nil && existingRequest != nil && existingRequest.IsPending() {
		return nil, ErrRegistrationRequestExists
	}

	// An address on AIM_PLATFORM_ADMINS is refused before anything is written.
	if err := refuseListedAddress(email, "registration"); err != nil {
		return nil, err
	}

	// Hash and validate password
	passwordHasher := auth.NewPasswordHasher()
	if err := passwordHasher.ValidatePassword(password); err != nil {
		return nil, fmt.Errorf("password validation failed: %w", err)
	}

	hashedPassword, err := passwordHasher.HashPassword(password)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}

	// Every request made here is pending until an existing administrator approves
	// it. The address is typed by the caller and nothing here proves the caller
	// holds its mailbox, so no address is approved by this path, and not one in
	// a domain an organization already has. An address on the
	// AIM_PLATFORM_ADMINS list stores no request at all (refuseListedAddress,
	// above). This path writes no user row and reads no organization. The first
	// administrator comes from the server's start (ADMIN_EMAIL and
	// ADMIN_PASSWORD) or from aim-bootstrap, which both need access to the server.
	if err := s.ensureApproverExists(); err != nil {
		return nil, err
	}

	// Create new manual registration request
	req := domain.NewUserRegistrationRequestManual(
		email,
		firstName,
		lastName,
		hashedPassword,
	)

	if len(signupProfile) > 0 {
		req.Metadata = map[string]interface{}{
			domain.SignupProfileMetadataKey: signupProfile,
		}
	}

	// Save registration request
	if err := s.registrationRepo.CreateRegistrationRequest(ctx, req); err != nil {
		return nil, fmt.Errorf("failed to create registration request: %w", err)
	}

	// Send registration confirmation email
	if s.emailService != nil {
		frontendURL := os.Getenv("FRONTEND_URL")
		if frontendURL == "" {
			frontendURL = "http://localhost:3000"
		}

		supportEmail := os.Getenv("SUPPORT_EMAIL")
		if supportEmail == "" {
			supportEmail = "info@opena2a.org"
		}

		// Combine first and last name
		fullName := firstName
		if lastName != "" {
			if fullName != "" {
				fullName += " "
			}
			fullName += lastName
		}
		if fullName == "" {
			fullName = email // Fallback to email if no name
		}

		templateData := domain.EmailTemplateData{
			UserName:     fullName,
			UserEmail:    email,
			DashboardURL: frontendURL,
			SupportEmail: supportEmail,
			Timestamp:    time.Now(),
			CustomData: map[string]interface{}{
				"FirstName": firstName,
				"LastName":  lastName,
			},
		}

		if err := s.emailService.SendTemplatedEmail(domain.TemplateWelcome, email, templateData); err != nil {
			// Log error but don't fail the request (email is non-critical). The request id names
			// the registrant; the provider's error is redacted since an SMTP reply often echoes the recipient.
			fmt.Printf("registration confirmation email not sent for registration request %s: %s\n", req.ID, redactEmailAddresses(err.Error()))
		} else {
			fmt.Printf("registration confirmation email sent for registration request %s\n", req.ID)
		}
	}

	return req, nil
}

// CreateAccessRequest creates an access request without password (for request-access endpoint)
// This differs from CreateManualRegistrationRequest by not requiring a password
func (s *RegistrationService) CreateAccessRequest(
	ctx context.Context,
	email, firstName, lastName, reason string,
	organizationName *string,
) (*domain.UserRegistrationRequest, error) {
	// Check if user already exists
	existingUser, err := s.userRepo.GetByEmail(email)
	if err == nil && existingUser != nil {
		return nil, ErrUserAlreadyExists
	}

	// Check if a registration request already exists for this email
	existingRequest, err := s.registrationRepo.GetRegistrationRequestByEmail(ctx, email)
	if err == nil && existingRequest != nil && existingRequest.IsPending() {
		return nil, ErrRegistrationRequestExists
	}

	// An address on AIM_PLATFORM_ADMINS is refused before anything is written.
	if err := refuseListedAddress(email, "access request"); err != nil {
		return nil, err
	}

	// An access request waits for an administrator, so it needs one to exist.
	if err := s.ensureApproverExists(); err != nil {
		return nil, err
	}

	// Create new access request (no password)
	now := time.Now()
	localProvider := domain.OAuthProviderLocal

	req := &domain.UserRegistrationRequest{
		ID:                 uuid.New(),
		Email:              email,
		FirstName:          firstName,
		LastName:           lastName,
		PasswordHash:       nil, // No password for access requests
		OAuthProvider:      &localProvider,
		OAuthUserID:        nil,
		Status:             domain.RegistrationStatusPending,
		RequestedAt:        now,
		OAuthEmailVerified: false,
		Metadata: map[string]interface{}{
			"reason": reason,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}

	// Add organization name to metadata if provided
	if organizationName != nil && *organizationName != "" {
		req.Metadata["organization_name"] = *organizationName
	}

	// Save access request
	if err := s.registrationRepo.CreateRegistrationRequest(ctx, req); err != nil {
		return nil, fmt.Errorf("failed to create access request: %w", err)
	}

	return req, nil
}

// GetRegistrationRequest retrieves a registration request by ID
func (s *RegistrationService) GetRegistrationRequest(ctx context.Context, requestID uuid.UUID) (*domain.UserRegistrationRequest, error) {
	return s.registrationRepo.GetRegistrationRequest(ctx, requestID)
}

// GetRegistrationRequestByEmail retrieves a registration request by email
func (s *RegistrationService) GetRegistrationRequestByEmail(ctx context.Context, email string) (*domain.UserRegistrationRequest, error) {
	// Use the any status method to find registration requests regardless of status
	return s.registrationRepo.GetRegistrationRequestByEmailAnyStatus(ctx, email)
}

// ListPendingRegistrationRequests returns the pending registration requests a
// reviewer of orgID may decide: the requests of that organization, and the
// requests with no organization only when MayReviewUnassignedRequests allows.
// platformAdmin says whether the reviewer passed the platform-admin test.
func (s *RegistrationService) ListPendingRegistrationRequests(
	ctx context.Context,
	orgID uuid.UUID,
	platformAdmin bool,
	limit, offset int,
) ([]*domain.UserRegistrationRequest, int, error) {
	scope, err := s.registrationReviewScope(ctx, orgID, platformAdmin)
	if err != nil {
		return nil, 0, err
	}
	return s.registrationRepo.ListPendingRegistrationRequests(ctx, scope, limit, offset)
}

// loadRegistrationRequestForReview reads the request a reviewer is about to
// decide, inside the reviewer's scope. A request outside the scope answers
// ErrRegistrationNotFound, as one that does not exist does.
func (s *RegistrationService) loadRegistrationRequestForReview(
	ctx context.Context,
	requestID, orgID uuid.UUID,
	platformAdmin bool,
) (*domain.UserRegistrationRequest, domain.RegistrationReviewScope, error) {
	scope, err := s.registrationReviewScope(ctx, orgID, platformAdmin)
	if err != nil {
		return nil, scope, err
	}
	req, err := s.registrationRepo.GetRegistrationRequestInScope(ctx, requestID, scope)
	if err != nil {
		return nil, scope, fmt.Errorf("failed to load registration request: %w", err)
	}
	if req == nil {
		return nil, scope, ErrRegistrationNotFound
	}
	if !req.IsPending() {
		return nil, scope, ErrRegistrationNotPending
	}
	return req, scope, nil
}

// decideRegistrationRequest writes the decision already set on req, inside the
// reviewer's scope. A request that left the scope or was decided since it was
// read answers ErrRegistrationNotFound.
func (s *RegistrationService) decideRegistrationRequest(
	ctx context.Context,
	req *domain.UserRegistrationRequest,
	scope domain.RegistrationReviewScope,
) error {
	written, err := s.registrationRepo.DecideRegistrationRequestInScope(ctx, req, scope)
	if err != nil {
		return fmt.Errorf("failed to update registration request: %w", err)
	}
	if !written {
		return ErrRegistrationNotFound
	}
	return nil
}

// ApproveRegistrationRequest approves a registration request and creates the
// user account in the reviewer's organization, with the viewer role. The
// request is read and written inside the reviewer's scope (see
// ListPendingRegistrationRequests); one outside it answers
// ErrRegistrationNotFound. Three requests are refused and stay pending, with
// no user written: one whose address is on AIM_PLATFORM_ADMINS
// (ErrPlatformAdminAddress), one whose address an account already has in any
// letter case (ErrUserAlreadyExists), and one decided for an organization
// that has no user (ErrOrganizationHasNoAdministrator).
func (s *RegistrationService) ApproveRegistrationRequest(
	ctx context.Context,
	requestID uuid.UUID,
	reviewerID uuid.UUID,
	orgID uuid.UUID,
	platformAdmin bool,
) (*domain.User, error) {
	req, scope, err := s.loadRegistrationRequestForReview(ctx, requestID, orgID, platformAdmin)
	if err != nil {
		return nil, err
	}

	// Use the approving admin's organization so the user joins the same org
	targetOrgID := orgID

	// The refusals below come before the decision is written, so a refused
	// request stays pending and no user row is written for it.
	//
	// No approval makes the account of an address on AIM_PLATFORM_ADMINS,
	// whichever organization's admin decides it and however long ago the
	// request was made. The request can still be rejected.
	if isPlatformAdmin(req.Email) {
		log.Printf("approval of registration request %s refused: its address is on AIM_PLATFORM_ADMINS; a platform administrator account is made by the start seed (ADMIN_EMAIL and ADMIN_PASSWORD) or by aim-bootstrap", req.ID)
		return nil, ErrPlatformAdminAddress
	}

	// An account with the address, in any letter case, is an existing account.
	// A lookup that fails approves nothing.
	exists, err := s.accountExists(req.Email)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrUserAlreadyExists
	}

	// An approved registrant is a viewer, always. An organization with no
	// user has no administrator, and an approval does not make one: its first
	// administrator comes from the start seed or from aim-bootstrap. The admin
	// route passes the reviewer's own organization, which holds the reviewer,
	// so this is not reached through it today; it stays a refusal.
	existingUsers, err := s.userRepo.GetByOrganization(targetOrgID)
	if err != nil {
		return nil, fmt.Errorf("failed to check existing users: %w", err)
	}
	if len(existingUsers) == 0 {
		return nil, ErrOrganizationHasNoAdministrator
	}

	// Approve request
	req.Approve(reviewerID)
	if err := s.decideRegistrationRequest(ctx, req, scope); err != nil {
		return nil, err
	}

	// Create user account
	// Combine first and last name for the Name field
	fullName := req.FirstName
	if req.LastName != "" {
		if fullName != "" {
			fullName += " "
		}
		fullName += req.LastName
	}
	if fullName == "" {
		fullName = req.Email // Fallback to email if no name provided
	}

	// Determine provider based on registration request type
	provider := "local"     // Default to local for email/password
	providerID := req.Email // Use email as provider ID for local auth

	// If OAuth registration, use OAuth provider info
	if req.OAuthProvider != nil && *req.OAuthProvider != "" {
		provider = string(*req.OAuthProvider) // Convert OAuthProvider enum to string
		if req.OAuthUserID != nil {
			providerID = *req.OAuthUserID
		}
	}

	user := &domain.User{
		ID:             uuid.New(),
		OrganizationID: targetOrgID, // Use the approving admin's organization
		Email:          req.Email,
		Name:           fullName,
		Role:           domain.RoleViewer, // Always: no approval creates an administrator
		Provider:       provider,
		ProviderID:     providerID,
		PasswordHash:   req.PasswordHash, // Will be set for email/password registrations
		ApprovedBy:     &reviewerID,
		ApprovedAt:     &time.Time{},
		Status:         domain.UserStatusActive, // Set user as active upon approval
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	if req.PasswordHash != nil && *req.PasswordHash != "" {
		fmt.Printf("Approving user with password hash for registration request %s\n", req.ID)
	} else {
		fmt.Printf("WARNING: Approving user without password hash - this should not happen for email/password registrations\n")
	}

	// Set approval timestamp
	now := time.Now()
	user.ApprovedAt = &now

	// Create user via repository
	if err := s.userRepo.Create(user); err != nil {
		// Log detailed error for debugging. The registration request id names the
		// registrant; the address is not written, and neither is the provider ID,
		// which is the address for an email/password registration. The database's
		// error is redacted, since a constraint violation can echo the address.
		fmt.Printf("CRITICAL ERROR: Failed to create user account after approval\n")
		fmt.Printf("   Registration request: %s\n", req.ID)
		fmt.Printf("   Organization ID: %s\n", user.OrganizationID)
		fmt.Printf("   Provider: %s\n", user.Provider)
		fmt.Printf("   Role: %s\n", user.Role)
		fmt.Printf("   Status: %s\n", user.Status)
		fmt.Printf("   Password Hash Present: %v\n", user.PasswordHash != nil && *user.PasswordHash != "")
		fmt.Printf("   Error: %s\n", redactEmailAddresses(err.Error()))

		return nil, fmt.Errorf("failed to create the user of registration request %s in database: %w", req.ID, err)
	}

	// Success logging
	fmt.Printf("Successfully created user account %s for registration request %s\n", user.ID, req.ID)

	// Log audit
	s.auditService.LogAction(
		ctx,
		orgID,
		reviewerID,
		domain.AuditActionCreate,
		"user",
		user.ID,
		"", // IP address
		"", // User agent
		map[string]interface{}{
			"registration_id":     req.ID,
			"registration_method": "email_password_registration",
		},
	)

	// Send approval email to user
	if s.emailService != nil {
		frontendURL := os.Getenv("FRONTEND_URL")
		if frontendURL == "" {
			frontendURL = "http://localhost:3000"
		}

		supportEmail := os.Getenv("SUPPORT_EMAIL")
		if supportEmail == "" {
			supportEmail = "info@opena2a.org"
		}

		loginURL := fmt.Sprintf("%s/auth/login", frontendURL)

		templateData := domain.EmailTemplateData{
			UserName:     fullName,
			UserEmail:    user.Email,
			DashboardURL: frontendURL,
			SupportEmail: supportEmail,
			Timestamp:    now,
			CustomData: map[string]interface{}{
				"LoginURL": loginURL,
				"Role":     string(user.Role),
			},
		}

		if err := s.emailService.SendTemplatedEmail(domain.TemplateUserApproved, user.Email, templateData); err != nil {
			// Log error but don't fail the request (email is non-critical). The account id names
			// the user; the provider's error is redacted since an SMTP reply often echoes the recipient.
			fmt.Printf("approval email not sent for user %s: %s\n", user.ID, redactEmailAddresses(err.Error()))
		} else {
			fmt.Printf("approval email sent for user %s\n", user.ID)
		}
	}

	return user, nil
}

// RejectRegistrationRequest rejects a registration request. The request is
// read and written inside the reviewer's scope, as ApproveRegistrationRequest
// does; one outside it answers ErrRegistrationNotFound.
func (s *RegistrationService) RejectRegistrationRequest(
	ctx context.Context,
	requestID uuid.UUID,
	reviewerID uuid.UUID,
	orgID uuid.UUID,
	platformAdmin bool,
	reason string,
) error {
	req, scope, err := s.loadRegistrationRequestForReview(ctx, requestID, orgID, platformAdmin)
	if err != nil {
		return err
	}

	// Reject request
	req.Reject(reviewerID, reason)
	if err := s.decideRegistrationRequest(ctx, req, scope); err != nil {
		return err
	}

	// TODO: Send rejection email to user

	return nil
}

// RequestPasswordReset generates a password reset token for a user and sends a reset email
// emailAddressPattern matches anything shaped like an email address, so a mail provider's error
// (an SMTP RCPT reply often echoes the recipient) can be logged without the address.
var emailAddressPattern = regexp.MustCompile(`[^\s<>"'(),;:@\[\]]+@[^\s<>"'(),;:@\[\]]+`)

func redactEmailAddresses(s string) string {
	return emailAddressPattern.ReplaceAllString(s, "[address]")
}

func (s *RegistrationService) RequestPasswordReset(
	ctx context.Context,
	email string,
) error {
	// Normalize email
	email = strings.ToLower(strings.TrimSpace(email))

	// Get user by email (fail silently for security)
	user, err := s.userRepo.GetByEmail(email)
	if err != nil || user == nil {
		// Don't reveal if user exists - always return success
		return nil
	}

	// Check if user account is deactivated
	if user.Status == domain.UserStatusDeactivated || user.DeletedAt != nil {
		// Don't reveal if user is deactivated - always return success
		return nil
	}

	// Generate password reset token (UUID format). The token goes to the user in the
	// reset link; only its digest is stored.
	resetToken := uuid.New().String()
	tokenDigest := hashPasswordResetToken(resetToken)

	// Set expiration to 24 hours from now
	expiresAt := time.Now().Add(24 * time.Hour)

	// Store the reset token digest and expiration, and nothing else of the
	// copy read above.
	if err := s.userRepo.SetPasswordResetToken(user.ID, tokenDigest, expiresAt); err != nil {
		return fmt.Errorf("failed to update user with reset token: %w", err)
	}

	// Send password reset email using template
	if s.emailService != nil {
		frontendURL := os.Getenv("FRONTEND_URL")
		if frontendURL == "" {
			frontendURL = "http://localhost:3000"
		}

		supportEmail := os.Getenv("SUPPORT_EMAIL")
		if supportEmail == "" {
			supportEmail = "info@opena2a.org"
		}

		resetLink := fmt.Sprintf("%s/auth/reset-password?token=%s", frontendURL, resetToken)

		templateData := domain.EmailTemplateData{
			UserName:     user.Name,
			UserEmail:    user.Email,
			DashboardURL: frontendURL,
			SupportEmail: supportEmail,
			Timestamp:    time.Now(),
			ExpiresAt:    expiresAt,
			CustomData: map[string]interface{}{
				"ResetLink": resetLink,
				"ExpiresIn": "24 hours",
			},
		}

		if err := s.emailService.SendTemplatedEmail(domain.TemplatePasswordReset, user.Email, templateData); err != nil {
			// Log error but don't fail the request (email is non-critical). The account id names
			// the user; the provider's error is redacted since an SMTP reply often echoes the recipient.
			fmt.Printf("password reset email not sent for user %s: %s\n", user.ID, redactEmailAddresses(err.Error()))
		}
	}

	return nil
}

// ResetPassword resets a user's password using a valid reset token
func (s *RegistrationService) ResetPassword(
	ctx context.Context,
	resetToken string,
	newPassword string,
	confirmPassword string,
) error {
	// Validate inputs
	if strings.TrimSpace(resetToken) == "" {
		return ErrResetTokenRequired
	}
	if strings.TrimSpace(newPassword) == "" {
		return ErrNewPasswordRequired
	}
	if newPassword != confirmPassword {
		return auth.ErrPasswordMismatch
	}

	// Find user by reset token digest (automatically validates expiration)
	user, err := s.userRepo.GetByPasswordResetToken(hashPasswordResetToken(resetToken))
	if err != nil {
		return ErrResetTokenInvalid
	}

	// Validate password strength
	passwordHasher := auth.NewPasswordHasher()
	if err := passwordHasher.ValidatePassword(newPassword); err != nil {
		return err
	}

	// Hash new password
	hashedPassword, err := passwordHasher.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}

	// Update user password and clear reset token. The reset is a password
	// change: every session signed in before it is refused from now on.
	// The write sets the password's own columns, ends a required password
	// change, and clears the reset token in the same statement.
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.userRepo.UpdatePassword(user.ID, hashedPassword, now); err != nil {
		return fmt.Errorf("failed to update password: %w", err)
	}
	revokeSDKTokenRowsAtPasswordChange(s.sdkTokenRepo, user.ID)

	// Log audit event
	s.auditService.LogAction(
		ctx,
		user.OrganizationID,
		user.ID,
		domain.AuditActionUpdate,
		"user",
		user.ID,
		"", // IP address
		"", // User agent
		map[string]interface{}{
			"action": "password_reset_completed",
		},
	)

	return nil
}

// hashPasswordResetToken returns the hex SHA-256 digest of a password reset token.
// The users table stores this digest, so a copy of the table does not yield a usable
// reset link. The token is random and high-entropy, so a fast unsalted digest keeps
// the lookup deterministic and indexed without exposing the token to guessing.
func hashPasswordResetToken(resetToken string) string {
	sum := sha256.Sum256([]byte(resetToken))
	return hex.EncodeToString(sum[:])
}

// accountExists reports whether an account has the address, compared without
// regard to letter case (UserRepository.GetByEmail). The repository answers
// an address nobody has with an error that says "not found"; any other error
// is returned.
func (s *RegistrationService) accountExists(email string) (bool, error) {
	existing, err := s.userRepo.GetByEmail(email)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) || strings.Contains(err.Error(), "not found") {
			return false, nil
		}
		return false, fmt.Errorf("failed to look up an account with the address of the registration request: %s", redactEmailAddresses(err.Error()))
	}
	return existing != nil, nil
}

// refuseListedAddress answers ErrPlatformAdminAddress for an address on
// AIM_PLATFORM_ADMINS, compared as isPlatformAdmin compares it, and nil for
// any other. what names the refused request in the operator's log line, which
// does not write the address. The public routes answer this refusal exactly
// as they answer an address that already has an account, so the answer does
// not say which addresses are on the list.
func refuseListedAddress(email, what string) error {
	if !isPlatformAdmin(email) {
		return nil
	}
	log.Printf("%s refused and nothing stored: the address is on AIM_PLATFORM_ADMINS; a platform administrator account is made by the start seed (ADMIN_EMAIL and ADMIN_PASSWORD) or by aim-bootstrap", what)
	return ErrPlatformAdminAddress
}

// ensureApproverExists refuses a request that would wait for an approval nobody in this
// deployment can give. On an install with no active administrator, a pending request would
// wait forever and nothing would say so; the refusal happens before anything is written
// (never write-then-refuse). Every public request that is stored needs an approver.
func (s *RegistrationService) ensureApproverExists() error {
	// The allowlist is intent; the users table is state. A listed address is not an
	// approver until an account for it exists, so the count runs for every request.
	approvers, err := s.userRepo.CountByRoleAndStatus(domain.RoleAdmin, domain.UserStatusActive)
	if err != nil {
		return fmt.Errorf("failed to count administrators: %w", err)
	}
	if approvers == 0 {
		// The client receives one message for every sub-case; the sub-case is operator-only.
		// The refusal comes before a registration request is stored, so there is no id to
		// name, and the address is not written. A registrant on the list never reaches
		// this line: refuseListedAddress answered it first.
		log.Printf("registration refused: 0 active administrators, %d valid AIM_PLATFORM_ADMINS entries", len(platformAdminAllowlist()))
		return ErrNoAdministrators
	}
	return nil
}

// platformAdminAllowlist returns the lower-cased, trimmed entries of AIM_PLATFORM_ADMINS
// that could be an email address (something@something). An unset, empty or separator-only
// variable yields no entries; a token that cannot be an address is ignored (reported once at
// startup by ReportPlatformAdminAllowlist). The filter is deliberately no stricter than what
// registration itself accepts.
func platformAdminAllowlist() []string {
	entries, _ := parsePlatformAdminAllowlist(os.Getenv("AIM_PLATFORM_ADMINS"))
	return entries
}

// parsePlatformAdminAllowlist splits the variable into accepted entries and ignored tokens.
func parsePlatformAdminAllowlist(raw string) (entries []string, ignored []string) {
	entries = make([]string, 0)
	ignored = make([]string, 0)
	for _, entry := range strings.Split(raw, ",") {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		at := strings.Index(e, "@")
		if at <= 0 || at == len(e)-1 {
			ignored = append(ignored, e)
			continue
		}
		entries = append(entries, e)
	}
	return entries, ignored
}

// ReportPlatformAdminAllowlist logs, once at startup, how AIM_PLATFORM_ADMINS was read: the
// number of accepted addresses and every ignored token by position, so a mistyped variable is
// visible to the operator without refusing to boot.
func ReportPlatformAdminAllowlist() {
	raw := os.Getenv("AIM_PLATFORM_ADMINS")
	if strings.TrimSpace(raw) == "" {
		return
	}
	entries, _ := parsePlatformAdminAllowlist(raw)
	for i, tok := range strings.Split(raw, ",") {
		t := strings.ToLower(strings.TrimSpace(tok))
		if t == "" {
			continue
		}
		// One line per position, so a token that appears twice is reported where it appears.
		if accepted, _ := parsePlatformAdminAllowlist(t); len(accepted) == 0 {
			log.Printf("AIM_PLATFORM_ADMINS entry %d (%q) is not an email address and is ignored", i+1, t)
		}
	}
	if len(entries) == 0 {
		log.Printf("AIM_PLATFORM_ADMINS is set but contains no email address; no address is on the platform admin list")
		return
	}
	log.Printf("AIM_PLATFORM_ADMINS: %d address(es) accepted", len(entries))
}

// IsPlatformAdmin reports whether email is on the AIM_PLATFORM_ADMINS allowlist,
// for gates outside registration.
func IsPlatformAdmin(email string) bool {
	return isPlatformAdmin(email)
}

// PlatformAdminAddresses returns the addresses on AIM_PLATFORM_ADMINS, in
// lower case and trimmed, as platformAdminAllowlist reads them.
func PlatformAdminAddresses() []string {
	return platformAdminAllowlist()
}

// RefuseAdminRoleForListedAddress answers ErrPlatformAdminAddress when user
// would be made an admin by a role change while its address is on
// AIM_PLATFORM_ADMINS and its account was not made by the start seed or by
// aim-bootstrap (User.OperatorCreated). Any other role, any other address and
// an account one of those two made answer nil.
func RefuseAdminRoleForListedAddress(user *domain.User, role domain.UserRole) error {
	if role != domain.RoleAdmin || user == nil || user.OperatorCreated || !isPlatformAdmin(user.Email) {
		return nil
	}
	return ErrPlatformAdminAddress
}

// isPlatformAdmin returns true if the email is in the AIM_PLATFORM_ADMINS allowlist.
// Platform admins are the operators of the deployment, distinct from the admins
// of an organization. The allowlist is a comma-separated env var, e.g.:
//
//	AIM_PLATFORM_ADMINS=ops@example.com,second@example.com
//
// Email comparison is case-insensitive and trims whitespace. The list approves
// no registration and creates no account: an address on it gets its account
// only from the start seed (ADMIN_EMAIL and ADMIN_PASSWORD) or from
// aim-bootstrap, and a registration, an approval and a role change to admin
// refuse it (ErrPlatformAdminAddress). It is read for a signed-in admin whose
// account one of those two made, by the gate on the routes that read every
// organization (middleware.PlatformAdminAllowlistMiddleware) and by the
// registration request routes, where a platform admin reviews the requests
// that have no organization (MayReviewUnassignedRequests).
func isPlatformAdmin(email string) bool {
	target := strings.ToLower(strings.TrimSpace(email))
	for _, entry := range platformAdminAllowlist() {
		if entry == target {
			return true
		}
	}
	return false
}
