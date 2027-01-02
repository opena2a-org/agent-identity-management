package handlers

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
)

// PublicRegistrationHandler handles public user registration and login (no auth required)
type PublicRegistrationHandler struct {
	registrationService *application.RegistrationService
	authService         *application.AuthService
	jwtService          *auth.JWTService
	auditService        *application.AuditService
	signInFailed        func(SignInFailure)
}

// SetSignInFailureObserver registers fn to receive each password sign-in
// Login refuses. fn runs on the request's goroutine, so it must not block.
// Set it before the handler serves requests; nil observes nothing.
func (h *PublicRegistrationHandler) SetSignInFailureObserver(fn func(SignInFailure)) {
	h.signInFailed = fn
}

// NewPublicRegistrationHandler creates a new public registration handler
func NewPublicRegistrationHandler(
	registrationService *application.RegistrationService,
	authService *application.AuthService,
	jwtService *auth.JWTService,
	auditService *application.AuditService,
) *PublicRegistrationHandler {
	return &PublicRegistrationHandler{
		registrationService: registrationService,
		authService:         authService,
		jwtService:          jwtService,
		auditService:        auditService,
	}
}

// RegisterUserRequest represents the public registration request
type RegisterUserRequest struct {
	Email         string                `json:"email" validate:"required,email"`
	FirstName     string                `json:"firstName" validate:"required,min=1,max=100"`
	LastName      string                `json:"lastName" validate:"required,min=1,max=100"`
	Password      string                `json:"password" validate:"required,min=8"`
	SignupProfile *SignupProfileRequest `json:"signupProfile,omitempty"`
}

// SignupProfileRequest carries the optional signup questionnaire answers.
// Values must come from the closed vocabularies in domain (SignupProfileRoles,
// SignupProfileUseCases, SignupProfileReferralSources).
type SignupProfileRequest struct {
	Role           string `json:"role,omitempty"`
	PrimaryUseCase string `json:"primaryUseCase,omitempty"`
	ReferralSource string `json:"referralSource,omitempty"`
}

// RegisterUserResponse represents the registration response
type RegisterUserResponse struct {
	Success             bool                            `json:"success"`
	Message             string                          `json:"message"`
	RegistrationRequest *domain.UserRegistrationRequest `json:"registrationRequest"`
	RequestID           uuid.UUID                       `json:"requestId"`
}

// RegisterUser creates a new user registration request for admin approval
// @Summary Register new user
// @Description Create a new user registration request for admin approval
// @Tags public
// @Accept json
// @Produce json
// @Param request body RegisterUserRequest true "User registration details"
// @Success 201 {object} RegisterUserResponse
// @Failure 400 {object} map[string]interface{}
// @Failure 409 {object} map[string]interface{}
// @Failure 500 {object} map[string]interface{}
// @Failure 503 {object} map[string]interface{}
// @Router /api/v1/public/register [post]
func (h *PublicRegistrationHandler) RegisterUser(c fiber.Ctx) error {
	var req RegisterUserRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid request body",
		})
	}

	// Basic validation (struct tags handle detailed validation)
	if strings.TrimSpace(req.Email) == "" || strings.TrimSpace(req.FirstName) == "" ||
		strings.TrimSpace(req.LastName) == "" || strings.TrimSpace(req.Password) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "All fields are required",
		})
	}

	// Normalize inputs
	email := strings.ToLower(strings.TrimSpace(req.Email))
	firstName := strings.TrimSpace(req.FirstName)
	lastName := strings.TrimSpace(req.LastName)

	// Validate the optional signup questionnaire answers (closed vocabulary)
	var signupProfile map[string]string
	if req.SignupProfile != nil {
		var profileErr error
		signupProfile, profileErr = domain.BuildSignupProfile(
			strings.TrimSpace(req.SignupProfile.Role),
			strings.TrimSpace(req.SignupProfile.PrimaryUseCase),
			strings.TrimSpace(req.SignupProfile.ReferralSource),
		)
		if profileErr != nil {
			member := "answers"
			var invalid *domain.SignupProfileError
			if errors.As(profileErr, &invalid) {
				member = invalid.Member
			}
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"success": false,
				"error":   "signupProfile." + member + " must be one of the listed values",
			})
		}
	}

	// Create manual registration request with password
	registrationRequest, err := h.registrationService.CreateManualRegistrationRequest(
		c.Context(),
		email,
		firstName,
		lastName,
		req.Password,
		signupProfile,
	)
	if err != nil {
		status, message := registrationErrorResponse(err)
		if status == fiber.StatusInternalServerError {
			// SECURITY: Log unexpected errors server-side, return generic message to client
			log.Printf("Registration request failed for email %s: %v", email, err)
		}
		body := registrationErrorBody(err, message)
		return c.Status(status).JSON(body)
	}

	return c.Status(fiber.StatusCreated).JSON(&RegisterUserResponse{
		Success:             true,
		Message:             RegistrationSubmittedMessage,
		RegistrationRequest: registrationRequest,
		RequestID:           registrationRequest.ID,
	})
}

// CheckRegistrationStatus allows users to check the status of their registration
// @Summary Check registration status
// @Description Check the status of a registration request
// @Tags public
// @Accept json
// @Produce json
// @Param requestId path string true "Registration Request ID"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/public/register/{requestId}/status [get]
func (h *PublicRegistrationHandler) CheckRegistrationStatus(c fiber.Ctx) error {
	requestIDStr := c.Params("requestId")
	if requestIDStr == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Request ID is required",
		})
	}

	requestID, err := uuid.Parse(requestIDStr)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid request ID format",
		})
	}

	registrationRequest, err := h.registrationService.GetRegistrationRequest(c.Context(), requestID)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"success": false,
			"error":   "Registration request not found",
		})
	}

	var statusMessage string
	switch registrationRequest.Status {
	case domain.RegistrationStatusPending:
		statusMessage = "Your registration request is pending admin approval"
	case domain.RegistrationStatusApproved:
		statusMessage = "Your registration has been approved. You can now log in."
	case domain.RegistrationStatusRejected:
		statusMessage = "Your registration request has been rejected"
		if registrationRequest.RejectionReason != nil {
			statusMessage += ": " + *registrationRequest.RejectionReason
		}
	default:
		statusMessage = "Unknown status"
	}

	return c.JSON(fiber.Map{
		"success":     true,
		"status":      registrationRequest.Status,
		"message":     statusMessage,
		"requestId":   registrationRequest.ID,
		"email":       registrationRequest.Email,
		"firstName":   registrationRequest.FirstName,
		"lastName":    registrationRequest.LastName,
		"requestedAt": registrationRequest.RequestedAt,
		"reviewedAt":  registrationRequest.ReviewedAt,
	})
}

// LoginRequest represents the public login request
type LoginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
}

// LoginResponse represents the login response
type LoginResponse struct {
	Success                bool         `json:"success"`
	Message                string       `json:"message"`
	User                   *domain.User `json:"user"`
	AccessToken            *string      `json:"accessToken,omitempty"`
	RefreshToken           *string      `json:"refreshToken,omitempty"`
	IsApproved             bool         `json:"isApproved"`
	RequiresPasswordChange bool         `json:"requiresPasswordChange,omitempty"`
}

// Login handles public user login with email and password
// @Summary Public user login
// @Description Login with email and password, returns user info and tokens if approved
// @Tags public
// @Accept json
// @Produce json
// @Param request body LoginRequest true "Login credentials"
// @Success 200 {object} LoginResponse
// @Failure 400 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/public/login [post]
func (h *PublicRegistrationHandler) Login(c fiber.Ctx) error {
	var req LoginRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid request body",
		})
	}

	// Validate required fields
	if strings.TrimSpace(req.Email) == "" || strings.TrimSpace(req.Password) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Email and password are required",
		})
	}

	// Normalize email
	email := strings.ToLower(strings.TrimSpace(req.Email))

	// Check users table first - if user exists there, they are automatically approved
	// SECURITY: Debug logging removed to prevent credential/PII leakage
	user, err := h.authService.GetUserByEmail(c.Context(), email)
	// The user the email matched, named in a refused sign-in's report.
	var userID, orgID uuid.UUID
	// compared is set once the given password was compared with a stored hash.
	compared := false
	if err == nil && user != nil {
		userID, orgID = user.ID, user.OrganizationID

		// Check if user account is deactivated
		if user.Status == domain.UserStatusDeactivated || user.DeletedAt != nil {
			reportSignInFailure(c, h.signInFailed, SignInFailedAccountDeactivated, userID, orgID)
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"success": false,
				"error":   "Your account has been deactivated. Please contact your administrator for assistance.",
			})
		}

		// Check if user has password hash for local authentication
		// SECURITY: No logging of password hashes or verification results
		if user.PasswordHash != nil && *user.PasswordHash != "" {
			// Verify password from users table
			passwordHasher := auth.NewPasswordHasher()
			compared = true
			if err := passwordHasher.VerifyPassword(req.Password, *user.PasswordHash); err == nil {
				// An organization that requires sign-in through its identity
				// provider refuses the password of a user who is not an
				// administrator, including one who must change it. The
				// requirement is read only once the password matched.
				if refused := h.authService.CheckPasswordSignIn(c.Context(), user); refused != nil {
					return h.refusePasswordSignIn(c, user, refused)
				}

				// Check if user must change password (e.g., default admin on first login)
				if user.ForcePasswordChange {
					// Generate tokens even for forced password change
					// so user can access the change password page
					return h.generatePasswordChangeRequiredResponse(c, user)
				}

				// User in users table = automatically approved, generate tokens
				return h.generateApprovedLoginResponse(c, user)
			}
			// Password verification failed - continue to check registration requests
		}
	}

	// Not found in users table or password mismatch, check registration_requests table
	regRequest, err := h.registrationService.GetRegistrationRequestByEmail(c.Context(), email)
	if err == nil && regRequest != nil {
		// Check if registration request has password hash
		if regRequest.PasswordHash != nil && *regRequest.PasswordHash != "" {
			// Found in registration requests - verify password
			passwordHasher := auth.NewPasswordHasher()
			compared = true
			if err := passwordHasher.VerifyPassword(req.Password, *regRequest.PasswordHash); err == nil {
				// Password correct - check status
				switch regRequest.Status {
				case domain.RegistrationStatusApproved:
					// Status = approved - this should not happen if approval process worked correctly
					// Return error indicating system issue
					return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
						"success": false,
						"error":   "Account approved but user not created. Please contact administrator.",
					})
				case domain.RegistrationStatusPending:
					// Status = pending, return not approved with user info
					var orgID uuid.UUID
					if regRequest.OrganizationID != nil {
						orgID = *regRequest.OrganizationID
					} else {
						// Default organization for registration requests without org
						orgID = uuid.MustParse("e7743fb0-d42d-4c3d-8684-38dc189f9ad4")
					}

					tempUser := &domain.User{
						ID:             regRequest.ID,
						OrganizationID: orgID,
						Email:          regRequest.Email,
						Name:           regRequest.FirstName + " " + regRequest.LastName,
						Role:           domain.RoleViewer,
					}

					return c.JSON(&LoginResponse{
						Success:    true,
						User:       tempUser,
						IsApproved: false,
						Message:    "Account not yet approved by administrator",
					})
				default:
					// Status = rejected
					reportSignInFailure(c, h.signInFailed, SignInFailedRegistrationRejected, userID, orgID)
					return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
						"success": false,
						"error":   "Registration request has been rejected",
					})
				}
			}
		}
	}

	// User not found in either table or password incorrect. A refusal that
	// compared the password with no stored hash compares it with one that
	// matches no password, so an address with no account and no request (one
	// on AIM_PLATFORM_ADMINS that registration refused among them) is not
	// answered sooner than an address whose account refused the password.
	if !compared {
		compareWithNoAccountHash(req.Password)
	}
	reportSignInFailure(c, h.signInFailed, SignInFailedEmailOrPasswordMismatch, userID, orgID)
	return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
		"success": false,
		"error":   "Invalid email or password",
	})
}

// noAccountHash is a hash of a random value nobody is given, made on first
// use at the cost the sign-in hasher hashes at.
var noAccountHash = sync.OnceValue(func() string {
	hash, err := auth.NewPasswordHasher().HashPassword("Aa1!" + uuid.NewString())
	if err != nil {
		return ""
	}
	return hash
})

// compareWithNoAccountHash spends the work of one password comparison and
// accepts nothing.
func compareWithNoAccountHash(password string) {
	if hash := noAccountHash(); hash != "" {
		_ = auth.NewPasswordHasher().VerifyPassword(password, hash)
	}
}

// refusePasswordSignIn answers a sign-in with the user's own password that
// CheckPasswordSignIn refused, and reports it as a refused sign-in: 403 with
// the code provider_sign_in_required, or 500 when the organization's
// requirement could not be read.
func (h *PublicRegistrationHandler) refusePasswordSignIn(c fiber.Ctx, user *domain.User, refused error) error {
	var refusal *application.SignInRefusal
	if !errors.As(refused, &refusal) {
		reportSignInFailure(c, h.signInFailed, signInFailedUnclassified, user.ID, user.OrganizationID)
		return respondServerError(c, fiber.StatusInternalServerError, refused)
	}
	reportSignInFailure(c, h.signInFailed, SignInFailedProviderSignInRequired, user.ID, user.OrganizationID)
	answer := providerSignInRequiredAnswer(user.OrganizationID)
	answer["success"] = false
	return c.Status(fiber.StatusForbidden).JSON(answer)
}

// generateApprovedLoginResponse generates tokens and response for approved users
// SECURITY: No logging of user credentials or token generation details
func (h *PublicRegistrationHandler) generateApprovedLoginResponse(c fiber.Ctx, user *domain.User) error {
	// Update last login timestamp (silent failure - non-critical)
	_ = h.authService.UpdateLastLogin(c.Context(), user)

	// Generate tokens. The forced change answers through here with the user
	// read after the change: the pair's sign-in time is at least the change's
	// boundary, so the change that ended the earlier sessions keeps this one.
	accessToken, refreshToken, err := h.jwtService.GenerateTokenPairSince(
		user.ID.String(),
		user.OrganizationID.String(),
		user.Email,
		string(user.Role),
		user.PasswordChangedAt,
	)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"success": false,
			"error":   "Failed to generate tokens",
		})
	}
	recordSignIn(c, h.auditService, h.jwtService, refreshToken, fiber.Map{"method": "password"})

	// The whole user row is serialised: name the sign-in instant in UTC, as
	// /api/v1/auth/me does.
	user.LastLoginAt = utcTime(user.LastLoginAt)
	response := &LoginResponse{
		Success:      true,
		User:         user,
		IsApproved:   true,
		AccessToken:  &accessToken,
		RefreshToken: &refreshToken,
		Message:      "Login successful",
	}

	return c.JSON(response)
}

// generatePasswordChangeRequiredResponse generates tokens for users who must change password
func (h *PublicRegistrationHandler) generatePasswordChangeRequiredResponse(c fiber.Ctx, user *domain.User) error {
	// Generate tokens so user can access the change password page
	accessToken, refreshToken, err := h.jwtService.GenerateTokenPair(
		user.ID.String(),
		user.OrganizationID.String(),
		user.Email,
		string(user.Role),
	)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"success": false,
			"error":   "Failed to generate tokens",
		})
	}
	recordSignIn(c, h.auditService, h.jwtService, refreshToken, fiber.Map{"method": "password"})

	user.LastLoginAt = utcTime(user.LastLoginAt)
	response := &LoginResponse{
		Success:                true,
		User:                   user,
		IsApproved:             true,
		AccessToken:            &accessToken,
		RefreshToken:           &refreshToken,
		RequiresPasswordChange: true,
		Message:                "You must change your password before continuing",
	}

	return c.JSON(response)
}

// ChangePasswordRequest represents the password change request
type ChangePasswordRequest struct {
	Email       string `json:"email" validate:"required,email"`
	OldPassword string `json:"oldPassword" validate:"required"`
	NewPassword string `json:"newPassword" validate:"required,min=8"`
}

// RequestAccessRequest represents the access request request
type RequestAccessRequest struct {
	Email            string  `json:"email" validate:"required,email"`
	FullName         string  `json:"fullName" validate:"required,min=1,max=200"`
	OrganizationName *string `json:"organizationName,omitempty"`
	Reason           string  `json:"reason" validate:"required,min=10,max=1000"`
}

// RequestAccessResponse represents the access request response
type RequestAccessResponse struct {
	Success   bool      `json:"success"`
	Message   string    `json:"message"`
	RequestID uuid.UUID `json:"requestId"`
	Status    string    `json:"status"`
}

// RequestAccess allows users to request access to the platform
// @Summary Request platform access
// @Description Submit a request for platform access with email, name, and reason
// @Tags public
// @Accept json
// @Produce json
// @Param request body RequestAccessRequest true "Access request details"
// @Success 201 {object} RequestAccessResponse
// @Failure 400 {object} map[string]interface{}
// @Failure 409 {object} map[string]interface{}
// @Failure 500 {object} map[string]interface{}
// @Failure 503 {object} map[string]interface{}
// @Router /api/v1/public/request-access [post]
func (h *PublicRegistrationHandler) RequestAccess(c fiber.Ctx) error {
	var req RequestAccessRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid request body",
		})
	}

	// Validate required fields
	if strings.TrimSpace(req.Email) == "" || strings.TrimSpace(req.FullName) == "" || strings.TrimSpace(req.Reason) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Email, full name, and reason are required",
		})
	}

	// Validate reason length (minimum 10 characters)
	if len(strings.TrimSpace(req.Reason)) < 10 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Reason must be at least 10 characters",
		})
	}

	// Enforce length caps explicitly: this endpoint is unauthenticated and the
	// reason/organizationName values are persisted to registration metadata,
	// and the struct validate tags are not wired to a fiber StructValidator.
	if len(req.Reason) > 1000 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Reason must be at most 1000 characters",
		})
	}
	if len(req.FullName) > 200 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Full name must be at most 200 characters",
		})
	}
	if req.OrganizationName != nil && len(*req.OrganizationName) > 200 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Organization name must be at most 200 characters",
		})
	}

	// Normalize inputs
	email := strings.ToLower(strings.TrimSpace(req.Email))
	fullName := strings.TrimSpace(req.FullName)
	reason := strings.TrimSpace(req.Reason)

	// Split full name into first and last name (simple approach)
	nameParts := strings.Fields(fullName)
	firstName := nameParts[0]
	lastName := ""
	if len(nameParts) > 1 {
		lastName = strings.Join(nameParts[1:], " ")
	}

	// Check if user already exists
	existingUser, err := h.authService.GetUserByEmail(c.Context(), email)
	if err == nil && existingUser != nil {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"success": false,
			"error":   UserAlreadyExistsMessage,
		})
	}

	// Check if registration request already exists
	existingRequest, err := h.registrationService.GetRegistrationRequestByEmail(c.Context(), email)
	if err == nil && existingRequest != nil && existingRequest.Status == domain.RegistrationStatusPending {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"success": false,
			"error":   "An access request with this email is already pending approval",
		})
	}

	// Create access request (stored as registration request with no password)
	// This uses the existing registration request infrastructure
	registrationRequest, err := h.registrationService.CreateAccessRequest(
		c.Context(),
		email,
		firstName,
		lastName,
		reason,
		req.OrganizationName,
	)
	if err != nil {
		// Handle specific error cases
		switch err {
		case application.ErrUserAlreadyExists, application.ErrPlatformAdminAddress:
			// One answer for both; see UserAlreadyExistsMessage.
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{
				"success": false,
				"error":   UserAlreadyExistsMessage,
			})
		case application.ErrRegistrationRequestExists:
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{
				"success": false,
				"error":   "An access request with this email is already pending approval",
			})
		default:
			status, message := registrationErrorResponse(err)
			if status == fiber.StatusInternalServerError {
				log.Printf("Access request failed for email %s: %v", email, err)
			}
			body := registrationErrorBody(err, message)
			return c.Status(status).JSON(body)
		}
	}

	return c.Status(fiber.StatusCreated).JSON(&RequestAccessResponse{
		Success:   true,
		Message:   "Access request submitted successfully. You will receive an email once your request is reviewed.",
		RequestID: registrationRequest.ID,
		Status:    "pending",
	})
}

// ChangePassword handles password changes (including forced changes for default admin)
// @Summary Change user password
// @Description Change password for a user (supports forced password changes)
// @Tags public
// @Accept json
// @Produce json
// @Param request body ChangePasswordRequest true "Password change details"
// @Success 200 {object} LoginResponse
// @Failure 400 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/public/change-password [post]
func (h *PublicRegistrationHandler) ChangePassword(c fiber.Ctx) error {
	var req ChangePasswordRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid request body",
		})
	}

	// Validate required fields
	if strings.TrimSpace(req.Email) == "" || strings.TrimSpace(req.OldPassword) == "" || strings.TrimSpace(req.NewPassword) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Email, old password, and new password are required",
		})
	}

	// A new password shorter than auth.MinPasswordLength is refused before
	// the account is read, in the words the change itself refuses it with.
	if rule, short := passwordTooShortRule(req.NewPassword, "newPassword"); short {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   rule,
		})
	}

	// Normalize email
	email := strings.ToLower(strings.TrimSpace(req.Email))

	// Get user from database
	user, err := h.authService.GetUserByEmail(c.Context(), email)
	if err != nil || user == nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid email or password",
		})
	}

	// Check if user account is deactivated
	if user.Status == domain.UserStatusDeactivated || user.DeletedAt != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"success": false,
			"error":   "Your account has been deactivated",
		})
	}

	// SECURITY: Public (unauthenticated) password change is only allowed for forced password changes.
	// Normal password changes must go through the authenticated /api/v1/auth/change-password endpoint.
	if !user.ForcePasswordChange {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"success": false,
			"error":   "Password change via this endpoint is only available for forced password changes. Use the authenticated endpoint.",
		})
	}

	// Use AuthService.ChangePassword (handles validation, hashing, and force_password_change flag)
	if err := h.authService.ChangePassword(c.Context(), user.ID, req.OldPassword, req.NewPassword); err != nil {
		if rule, ok := changePasswordRule(err, "oldPassword"); ok {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"success": false,
				"error":   rule,
			})
		}
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Fetch updated user (password was changed)
	user, err = h.authService.GetUserByEmail(c.Context(), email)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"success": false,
			"error":   "Failed to retrieve user after password change",
		})
	}

	// A user whose organization requires sign-in through its identity
	// provider is issued no pair for a password, and neither is one whose
	// requirement could not be read: the change stands, and the user signs
	// in again.
	if refused := h.authService.CheckPasswordSignIn(c.Context(), user); refused != nil {
		answer := fiber.Map{"success": true, "message": "Password changed successfully. Sign in again to continue."}
		var refusal *application.SignInRefusal
		if errors.As(refused, &refusal) {
			answer["message"] = "Password changed successfully. " + providerSignInRequiredMessage
			answer["code"] = refusal.Reason
			answer["organizationId"] = user.OrganizationID
		} else {
			log.Printf("Forced password change: no pair issued for user %s: %v", user.ID, refused)
		}
		return c.JSON(answer)
	}

	// Generate new tokens and return successful login response
	return h.generateApprovedLoginResponse(c, user)
}

// ForgotPasswordRequest represents the forgot password request
type ForgotPasswordRequest struct {
	Email string `json:"email" validate:"required,email"`
}

// ForgotPasswordResponse represents the forgot password response
type ForgotPasswordResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// ForgotPassword handles forgot password requests
// @Summary Request password reset
// @Description Request a password reset token to be sent via email
// @Tags public
// @Accept json
// @Produce json
// @Param request body ForgotPasswordRequest true "Email address"
// @Success 200 {object} ForgotPasswordResponse
// @Failure 400 {object} map[string]interface{}
// @Router /api/v1/public/forgot-password [post]
func (h *PublicRegistrationHandler) ForgotPassword(c fiber.Ctx) error {
	var req ForgotPasswordRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid request body",
		})
	}

	// Validate email format
	if strings.TrimSpace(req.Email) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Email is required",
		})
	}

	// Request password reset (always succeeds for security - don't reveal if email exists)
	// SECURITY: No error logging to prevent information leakage
	_ = h.registrationService.RequestPasswordReset(c.Context(), req.Email)

	// Always return success message for security (timing-attack prevention)
	return c.JSON(&ForgotPasswordResponse{
		Success: true,
		Message: "If an account with that email exists, a password reset link has been sent.",
	})
}

// ResetPasswordRequest represents the reset password request
type ResetPasswordRequest struct {
	ResetToken      string `json:"resetToken" validate:"required"`
	NewPassword     string `json:"newPassword" validate:"required,min=8"`
	ConfirmPassword string `json:"confirmPassword" validate:"required"`
}

// ResetPasswordResponse represents the reset password response
type ResetPasswordResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// ResetPassword handles password reset using a valid token
// @Summary Reset password
// @Description Reset user password using a valid reset token
// @Tags public
// @Accept json
// @Produce json
// @Param request body ResetPasswordRequest true "Reset password details"
// @Success 200 {object} ResetPasswordResponse
// @Failure 400 {object} map[string]interface{}
// @Router /api/v1/public/reset-password [post]
func (h *PublicRegistrationHandler) ResetPassword(c fiber.Ctx) error {
	var req ResetPasswordRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Invalid request body",
		})
	}

	// Validate required fields
	if strings.TrimSpace(req.ResetToken) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Reset token is required",
		})
	}
	if strings.TrimSpace(req.NewPassword) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "New password is required",
		})
	}
	if strings.TrimSpace(req.ConfirmPassword) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Password confirmation is required",
		})
	}

	// Validate passwords match
	if req.NewPassword != req.ConfirmPassword {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   "Passwords do not match",
		})
	}

	// A new password shorter than auth.MinPasswordLength is refused before
	// the reset token is read, in the words the reset itself refuses it with.
	if rule, short := passwordTooShortRule(req.NewPassword, "newPassword"); short {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"success": false,
			"error":   rule,
		})
	}

	// Reset password
	if err := h.registrationService.ResetPassword(
		c.Context(),
		req.ResetToken,
		req.NewPassword,
		req.ConfirmPassword,
	); err != nil {
		if rule, ok := resetPasswordRule(err); ok {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"success": false,
				"error":   rule,
			})
		}
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	return c.JSON(&ResetPasswordResponse{
		Success: true,
		Message: "Password has been reset successfully. You can now log in with your new password.",
	})
}

// RegisterRoutes registers the public registration and login routes
func (h *PublicRegistrationHandler) RegisterRoutes(app *fiber.App) {
	public := app.Group("/api/v1/public")

	// User registration and login endpoints
	public.Post("/register", h.RegisterUser)
	public.Get("/register/:requestId/status", h.CheckRegistrationStatus)
	public.Post("/login", h.Login)
	public.Post("/change-password", h.ChangePassword)
	public.Post("/forgot-password", h.ForgotPassword)
}

// NoAdministratorsMessage is shown verbatim on the sign-up page when nobody in the deployment
// could approve the request (no active administrator). It names the server-side step that
// creates the first administrator; no registration does.
const NoAdministratorsMessage = "This deployment has no active administrator, so new accounts cannot be approved yet. If you operate it: set ADMIN_EMAIL and ADMIN_PASSWORD in the server's environment and restart; the server creates the first administrator at start. If an administrator account exists but is not active, run aim-bootstrap on the server to create one. No registration creates an administrator."

// NoAdministratorsCode is the machine-readable form of that refusal.
const NoAdministratorsCode = "noAdministrators"

// registrationErrorResponse maps a registration failure to the status and message the client
// receives. Unexpected errors map to 500 with a generic message; the caller logs them.
// UserAlreadyExistsMessage is the 409 a public registration or access request
// answers for an address that cannot be registered because it is taken: an
// account has it, or it is on AIM_PLATFORM_ADMINS, whose accounts the start
// seed and aim-bootstrap make. Both answer this one status and body, nothing
// is stored for either and neither answer carries a request id, so the answer
// does not say which addresses are on the list. The operator's log names the
// second case (application.ErrPlatformAdminAddress).
const UserAlreadyExistsMessage = "A user with this email already exists"

func registrationErrorResponse(err error) (int, string) {
	switch err {
	case application.ErrUserAlreadyExists, application.ErrPlatformAdminAddress:
		// An address on AIM_PLATFORM_ADMINS is answered as an address that has
		// an account (see UserAlreadyExistsMessage).
		return fiber.StatusConflict, UserAlreadyExistsMessage
	case application.ErrRegistrationRequestExists:
		return fiber.StatusConflict, "A registration request with this email already exists and is pending approval"
	case application.ErrNoAdministrators:
		// The deployment, not the request, is the problem: unavailable until an operator configures it.
		return fiber.StatusServiceUnavailable, NoAdministratorsMessage
	}
	// A password the policy rejects is the caller's to fix
	if strings.Contains(err.Error(), "password validation failed") {
		if rule, ok := passwordRule(err, "password"); ok {
			return fiber.StatusBadRequest, rule
		}
		return fiber.StatusBadRequest, "password does not meet the password policy"
	}
	return fiber.StatusInternalServerError, ServerErrorMessage
}

// passwordRule states the policy rule a rejected password breaks, naming the
// request member that carried it. ok is false for any other error.
func passwordRule(err error, member string) (rule string, ok bool) {
	switch {
	case errors.Is(err, auth.ErrPasswordTooShort):
		return fmt.Sprintf("%s must be at least %d characters long", member, auth.MinPasswordLength), true
	case errors.Is(err, auth.ErrPasswordTooWeak):
		return member + " must contain an uppercase letter, a lowercase letter, a number and a special character", true
	}
	return "", false
}

// passwordTooShortRule is passwordRule for a password that has fewer than
// auth.MinPasswordLength characters; short is false for any other password,
// which the service that sets it judges.
func passwordTooShortRule(password, member string) (rule string, short bool) {
	err := auth.NewPasswordHasher().ValidatePassword(password)
	if !errors.Is(err, auth.ErrPasswordTooShort) {
		return "", false
	}
	return passwordRule(err, member)
}

// changePasswordRule states why AuthService.ChangePassword refused the
// change; currentMember names the request member holding the current
// password. ok is false for a server failure.
func changePasswordRule(err error, currentMember string) (rule string, ok bool) {
	switch {
	case errors.Is(err, application.ErrCurrentPasswordIncorrect):
		return currentMember + " is incorrect", true
	case errors.Is(err, application.ErrPasswordNotConfigured):
		return "Password not configured for this account, please contact administrator", true
	}
	return passwordRule(err, "newPassword")
}

// resetPasswordRule states why RegistrationService.ResetPassword refused the
// reset. ok is false for a server failure.
func resetPasswordRule(err error) (rule string, ok bool) {
	switch {
	case errors.Is(err, application.ErrResetTokenRequired):
		return "resetToken is required", true
	case errors.Is(err, application.ErrNewPasswordRequired):
		return "newPassword is required", true
	case errors.Is(err, auth.ErrPasswordMismatch):
		return "newPassword and confirmPassword must match", true
	case errors.Is(err, application.ErrResetTokenInvalid):
		return "Invalid or expired reset token", true
	}
	return passwordRule(err, "newPassword")
}

// RegistrationSubmittedMessage answers every accepted sign-up. The request waits for an
// administrator whatever its address: the route approves none.
const RegistrationSubmittedMessage = "Registration request submitted successfully. Please wait for admin approval."

// registrationErrorBody is the JSON body for a refused registration or access request; the
// operator-actionable refusal carries a machine-readable reason as well as its message.
func registrationErrorBody(err error, message string) fiber.Map {
	body := fiber.Map{"success": false, "error": message}
	if err == application.ErrNoAdministrators {
		withReasonCode(body, NoAdministratorsCode)
	}
	return body
}
