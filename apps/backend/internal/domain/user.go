package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// UserRole represents user permission levels
type UserRole string

const (
	RoleAdmin   UserRole = "admin"
	RoleManager UserRole = "manager"
	RoleMember  UserRole = "member"
	RoleViewer  UserRole = "viewer"
)

// UserStatus represents user account status
type UserStatus string

// CanHoldSession reports whether the account may keep or mint a session. It is
// an allow-list — users.status has no CHECK constraint, so an unrecognised
// value must fail closed — and a soft-deleted user never qualifies. Used by
// token refresh and SDK token recovery; pending is admitted because login
// admits it.
func (u *User) CanHoldSession() bool {
	if u == nil || u.DeletedAt != nil {
		return false
	}
	return u.Status == UserStatusActive || u.Status == UserStatusPending
}

// CanActThroughAPIKey reports whether an API key this user created may still
// act. A key acts as its creating user, so it acts only while that user may
// hold a session (CanHoldSession) and holds the role of a member or above. It
// is an allow-list: an empty or unrecognised status or role answers false.
func (u *User) CanActThroughAPIKey() bool {
	if !u.CanHoldSession() {
		return false
	}
	switch u.Role {
	case RoleAdmin, RoleManager, RoleMember:
		return true
	}
	return false
}

const (
	UserStatusPending     UserStatus = "pending"     // Awaiting admin approval
	UserStatusActive      UserStatus = "active"      // Can use system
	UserStatusSuspended   UserStatus = "suspended"   // Temporarily blocked
	UserStatusDeactivated UserStatus = "deactivated" // Permanently disabled
)

// User represents a platform user
type User struct {
	ID                     uuid.UUID  `json:"id"`
	OrganizationID         uuid.UUID  `json:"organizationId"`
	Email                  string     `json:"email"`
	Name                   string     `json:"name"`
	AvatarURL              *string    `json:"avatarUrl"` // Nullable for local users
	Role                   UserRole   `json:"role"`
	Provider               string     `json:"provider"`   // Auth provider: "local", "google", "github", "microsoft"
	ProviderID             string     `json:"providerId"` // Provider-specific user ID
	Status                 UserStatus `json:"status"`     // pending, active, suspended, deactivated
	PasswordHash           *string    `json:"-"`          // Never expose in JSON
	ForcePasswordChange    bool       `json:"forcePasswordChange"`
	PasswordChangedAt      *time.Time `json:"-"`                    // When the password last changed, nil until it first changes; sessions signed in before it are refused
	PasswordResetToken     *string    `json:"-"`                    // SHA-256 digest of the reset token; never expose in JSON
	PasswordResetExpiresAt *time.Time `json:"-"`                    // Never expose in JSON
	ApprovedBy             *uuid.UUID `json:"approvedBy,omitempty"` // Admin who approved this user
	ApprovedAt             *time.Time `json:"approvedAt,omitempty"` // When user was approved
	LastLoginAt            *time.Time `json:"lastLoginAt"`
	DeletedAt              *time.Time `json:"deletedAt,omitempty"` // When user was soft-deleted (deactivated)
	// OperatorCreated is set on an account the start seed (ADMIN_EMAIL and
	// ADMIN_PASSWORD) or aim-bootstrap made. No route of the API sets it, and
	// UserRepository.Create does not write it. The platform administrator
	// test requires it, with the admin role and a listed address.
	OperatorCreated bool      `json:"-"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// UserSessionState is the part of a user record an authenticated request reads
// on every request to decide whether its session may act.
type UserSessionState struct {
	// PasswordChangedAt is the instant the password last changed, nil until
	// it first changes.
	PasswordChangedAt *time.Time
	// ForcePasswordChange is set while the account must change its password
	// before it may do anything else.
	ForcePasswordChange bool
	// Deactivated is set while the account is deactivated: its status is
	// deactivated, or it carries deleted_at. Sign-in refuses both.
	Deactivated bool
	// Role is the role the user record holds now. A request acts under this
	// role, not under the role its access token was issued with.
	Role UserRole
	// Status is the status the user record holds now.
	Status UserStatus
	// OperatorCreated is the record's mark of an account the start seed or
	// aim-bootstrap made (users.operator_created).
	OperatorCreated bool
}

// ErrUserNotFound is returned when no user has the requested ID.
var ErrUserNotFound = errors.New("user not found")

// ErrOnlyActiveAdmin refuses a role change or a status change that would
// leave an organization with no active admin.
var ErrOnlyActiveAdmin = errors.New("the organization's only active admin cannot be demoted or deactivated")

// UserRepository defines the interface for user persistence
type UserRepository interface {
	Create(user *User) error
	GetByID(id uuid.UUID) (*User, error)
	// GetByEmail reads the user with the address, compared without regard
	// to letter case. The stored address is returned as it is stored.
	GetByEmail(email string) (*User, error)
	GetByPasswordResetToken(tokenDigest string) (*User, error)
	GetByOrganization(orgID uuid.UUID) ([]*User, error)
	GetByOrganizationAndStatus(orgID uuid.UUID, status UserStatus) ([]*User, error)
	// Update writes a user's name and avatar and nothing else. Role, status,
	// password and reset link each have their own write below, so a copy of
	// the row read earlier never puts back a value another write replaced.
	Update(user *User) error
	// UpdateRole writes the role only. It answers ErrOnlyActiveAdmin when
	// the write would leave the organization with no active admin.
	UpdateRole(id uuid.UUID, role UserRole) error
	// UpdateStatus writes the status only, and the approver when the record
	// has none and approvedBy is given. A deactivation also clears an
	// outstanding password reset link. It answers ErrOnlyActiveAdmin when the
	// write would leave the organization with no active admin.
	UpdateStatus(id uuid.UUID, status UserStatus, approvedBy *uuid.UUID) error
	// UpdatePassword writes the password hash and the instant it changed,
	// ends a required password change, and clears an outstanding password
	// reset link.
	UpdatePassword(id uuid.UUID, passwordHash string, changedAt time.Time) error
	// SetPasswordResetToken writes the digest of a password reset token and
	// its expiry only.
	SetPasswordResetToken(id uuid.UUID, tokenDigest string, expiresAt time.Time) error
	// UpdateLastLogin records a sign-in by writing last_login_at and updated_at only, so a
	// sign-in never writes back the rest of a row it read before verifying the password.
	UpdateLastLogin(id uuid.UUID, at time.Time) error
	Delete(id uuid.UUID) error
	CountActiveUsers(orgID uuid.UUID, withinMinutes int) (int, error)
	// CountByRoleAndStatus counts users across every organization with the given role and status
	// (soft-deleted users excluded); the registration path uses it to learn whether anyone can approve.
	CountByRoleAndStatus(role UserRole, status UserStatus) (int, error)
}
