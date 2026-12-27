package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// ErrOwnAccount refuses a role change or a status change a caller asks for
// on their own account.
var ErrOwnAccount = errors.New("a user cannot change the role or status of their own account")

// AdminService handles administrative operations
type AdminService struct {
	userRepo domain.UserRepository
	orgRepo  domain.OrganizationRepository
}

// NewAdminService creates a new admin service
func NewAdminService(
	userRepo domain.UserRepository,
	orgRepo domain.OrganizationRepository,
) *AdminService {
	return &AdminService{
		userRepo: userRepo,
		orgRepo:  orgRepo,
	}
}

// GetAllUsers returns all users in admin's organization
func (s *AdminService) GetAllUsers(ctx context.Context, adminOrgID uuid.UUID) ([]*domain.User, error) {
	return s.userRepo.GetByOrganization(adminOrgID)
}

// GetPendingUsers returns users awaiting approval
func (s *AdminService) GetPendingUsers(ctx context.Context, adminOrgID uuid.UUID) ([]*domain.User, error) {
	return s.userRepo.GetByOrganizationAndStatus(adminOrgID, domain.UserStatusPending)
}

// ApproveUser approves a pending user
func (s *AdminService) ApproveUser(ctx context.Context, userID, adminID, adminOrgID uuid.UUID) error {
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	}

	// SECURITY: Verify target user belongs to admin's organization
	if user.OrganizationID != adminOrgID {
		return fmt.Errorf("unauthorized: user belongs to a different organization")
	}

	if user.Status != domain.UserStatusPending {
		return fmt.Errorf("user is not pending approval (status: %s)", user.Status)
	}

	// The status and the approver are written alone: nothing else of the
	// copy read above goes back to the row.
	if err := s.userRepo.UpdateStatus(userID, domain.UserStatusActive, &adminID); err != nil {
		return fmt.Errorf("failed to approve user: %w", err)
	}

	return nil
}

// RejectUser rejects a pending user by deleting their account
func (s *AdminService) RejectUser(ctx context.Context, userID, adminID, adminOrgID uuid.UUID, reason string) error {
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	}

	// SECURITY: Verify target user belongs to admin's organization
	if user.OrganizationID != adminOrgID {
		return fmt.Errorf("unauthorized: user belongs to a different organization")
	}

	if user.Status != domain.UserStatusPending {
		return fmt.Errorf("user is not pending approval (status: %s)", user.Status)
	}

	// TODO: Log rejection reason in audit log

	// Delete the user
	if err := s.userRepo.Delete(userID); err != nil {
		return fmt.Errorf("failed to reject user: %w", err)
	}

	return nil
}

// UpdateUserRole updates a user's role. The repository refuses, with
// domain.ErrOnlyActiveAdmin, a change that takes the admin role from the
// organization's only active admin. The admin role is not given to a user
// whose address is on AIM_PLATFORM_ADMINS unless the start seed or
// aim-bootstrap made the account (ErrPlatformAdminAddress).
func (s *AdminService) UpdateUserRole(ctx context.Context, userID, adminOrgID uuid.UUID, role domain.UserRole) error {
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	}

	// SECURITY: Verify target user belongs to admin's organization
	if user.OrganizationID != adminOrgID {
		return fmt.Errorf("unauthorized: user belongs to a different organization")
	}

	if user.Status != domain.UserStatusActive {
		return fmt.Errorf("cannot change role of non-active user (status: %s)", user.Status)
	}

	if err := RefuseAdminRoleForListedAddress(user, role); err != nil {
		return err
	}

	if err := s.userRepo.UpdateRole(userID, role); err != nil {
		return fmt.Errorf("failed to update user role: %w", err)
	}

	return nil
}

// SuspendUser suspends a user account. A caller cannot suspend their own
// account, and the organization's only active admin cannot be suspended.
func (s *AdminService) SuspendUser(ctx context.Context, userID, adminID, adminOrgID uuid.UUID) error {
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	}

	// SECURITY: Verify target user belongs to admin's organization
	if user.OrganizationID != adminOrgID {
		return fmt.Errorf("unauthorized: user belongs to a different organization")
	}

	if userID == adminID {
		return ErrOwnAccount
	}

	if user.Status == domain.UserStatusSuspended {
		return fmt.Errorf("user is already suspended")
	}

	if err := s.userRepo.UpdateStatus(userID, domain.UserStatusSuspended, nil); err != nil {
		return fmt.Errorf("failed to suspend user: %w", err)
	}

	return nil
}

// ActivateUser activates a suspended or deactivated user account. A caller
// cannot activate their own account.
func (s *AdminService) ActivateUser(ctx context.Context, userID, adminID, adminOrgID uuid.UUID) error {
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	}

	// SECURITY: Verify target user belongs to admin's organization
	if user.OrganizationID != adminOrgID {
		return fmt.Errorf("unauthorized: user belongs to a different organization")
	}

	if userID == adminID {
		return ErrOwnAccount
	}

	if user.Status == domain.UserStatusActive && user.DeletedAt == nil {
		return fmt.Errorf("user is already active")
	}

	// The status is written alone, with the approver when the record has
	// none. deleted_at is not written here.
	if err := s.userRepo.UpdateStatus(userID, domain.UserStatusActive, &adminID); err != nil {
		return fmt.Errorf("failed to activate user: %w", err)
	}

	return nil
}

// DeactivateUser deactivates a user account. A caller cannot deactivate
// their own account, and the organization's only active admin cannot be
// deactivated. The write clears an outstanding password reset link.
func (s *AdminService) DeactivateUser(ctx context.Context, userID, adminID, adminOrgID uuid.UUID) error {
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	}

	// SECURITY: Verify target user belongs to admin's organization
	if user.OrganizationID != adminOrgID {
		return fmt.Errorf("unauthorized: user belongs to a different organization")
	}

	if userID == adminID {
		return ErrOwnAccount
	}

	if user.Status == domain.UserStatusDeactivated && user.DeletedAt != nil {
		return fmt.Errorf("user is already deactivated")
	}

	if err := s.userRepo.UpdateStatus(userID, domain.UserStatusDeactivated, nil); err != nil {
		return fmt.Errorf("failed to deactivate user: %w", err)
	}

	return nil
}

// PermanentlyDeleteUser permanently deletes a user from the database (hard delete)
// This is irreversible and should only be used in specific circumstances
func (s *AdminService) PermanentlyDeleteUser(ctx context.Context, userID, adminID, adminOrgID uuid.UUID) error {
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	}

	// SECURITY: Verify target user belongs to admin's organization
	if user.OrganizationID != adminOrgID {
		return fmt.Errorf("unauthorized: user belongs to a different organization")
	}

	// Prevent self-deletion
	if userID == adminID {
		return fmt.Errorf("cannot delete your own account")
	}

	// Recommend deactivation for active users
	if user.Status == domain.UserStatusActive && user.DeletedAt == nil {
		return fmt.Errorf("active users should be deactivated first. Use permanent delete only for already deactivated users")
	}

	// Permanently delete the user
	if err := s.userRepo.Delete(userID); err != nil {
		return fmt.Errorf("failed to permanently delete user: %w", err)
	}

	return nil
}

// GetOrganizationSettings retrieves organization settings
func (s *AdminService) GetOrganizationSettings(ctx context.Context, orgID uuid.UUID) (*domain.Organization, error) {
	return s.orgRepo.GetByID(orgID)
}

// EnforcementSettings represents the enforcement configuration for an organization
type EnforcementSettings struct {
	EnforcementMode domain.EnforcementMode `json:"enforcementMode"`
	Description     string                 `json:"description"`
	Explanation     string                 `json:"explanation"`
	Impact          string                 `json:"impact"`
}

// GetEnforcementSettings retrieves the enforcement settings for an organization
func (s *AdminService) GetEnforcementSettings(ctx context.Context, orgID uuid.UUID) (*EnforcementSettings, error) {
	org, err := s.orgRepo.GetByID(orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to get organization: %w", err)
	}

	settings := &EnforcementSettings{
		EnforcementMode: org.EnforcementMode,
	}

	// Add descriptions based on mode
	switch org.EnforcementMode {
	case domain.EnforcementModeStrict:
		settings.Description = "Strict Mode"
		settings.Explanation = "When verification fails, agent actions are blocked. This provides maximum security by preventing any unauthorized operations."
		settings.Impact = "Agents cannot execute actions that fail verification. Use this in production environments where security is critical."
	case domain.EnforcementModeMonitoring:
		settings.Description = "Monitoring Mode"
		settings.Explanation = "When verification fails, actions are logged but allowed to proceed. This helps you understand agent behavior before enforcing strict policies."
		settings.Impact = "Agents can execute all actions, but verification failures are logged as alerts. Use this during initial deployment to gather data."
	default:
		// Default to monitoring if unknown
		settings.EnforcementMode = domain.EnforcementModeMonitoring
		settings.Description = "Monitoring Mode"
		settings.Explanation = "When verification fails, actions are logged but allowed to proceed."
		settings.Impact = "Agents can execute all actions, but verification failures are logged."
	}

	return settings, nil
}

// UpdateEnforcementMode updates the enforcement mode for an organization
func (s *AdminService) UpdateEnforcementMode(ctx context.Context, orgID uuid.UUID, mode domain.EnforcementMode) error {
	// Validate mode
	if mode != domain.EnforcementModeStrict && mode != domain.EnforcementModeMonitoring {
		return fmt.Errorf("invalid enforcement mode: %s (must be 'strict' or 'monitoring')", mode)
	}

	org, err := s.orgRepo.GetByID(orgID)
	if err != nil {
		return fmt.Errorf("failed to get organization: %w", err)
	}

	org.EnforcementMode = mode

	if err := s.orgRepo.Update(org); err != nil {
		return fmt.Errorf("failed to update organization: %w", err)
	}

	return nil
}

// RegistryContributionSettings is an organization's choice about the Registry
// bridge: whether the bridge may send for it, and when its administrator said
// yes. ConsentedAt is nil while the setting is off.
type RegistryContributionSettings struct {
	Enabled     bool       `json:"enabled"`
	ConsentedAt *time.Time `json:"consentedAt"`
}

// SetRegistryContribution turns an organization's Registry bridge opt-in on or
// off. Turning it on stores the time of consent; an organization that is
// already on keeps the time it has. Turning it off clears the time. The bridge
// reads the setting each time it builds a batch, and it runs at all only when
// the server was started with REGISTRY_BRIDGE_ENABLED=true.
func (s *AdminService) SetRegistryContribution(ctx context.Context, orgID uuid.UUID, enabled bool) (*RegistryContributionSettings, error) {
	org, err := s.orgRepo.GetByID(orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to get organization: %w", err)
	}

	if enabled {
		if !org.CommunityIntelligenceEnabled || org.CommunityIntelligenceConsentedAt == nil {
			now := time.Now().UTC()
			org.CommunityIntelligenceConsentedAt = &now
		}
	} else {
		org.CommunityIntelligenceConsentedAt = nil
	}
	org.CommunityIntelligenceEnabled = enabled

	if err := s.orgRepo.Update(org); err != nil {
		return nil, fmt.Errorf("failed to update organization: %w", err)
	}

	return &RegistryContributionSettings{
		Enabled:     org.CommunityIntelligenceEnabled,
		ConsentedAt: org.CommunityIntelligenceConsentedAt,
	}, nil
}
