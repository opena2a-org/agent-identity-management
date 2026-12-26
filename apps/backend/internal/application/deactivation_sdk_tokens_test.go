package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// An administrator's deactivation of an account marks the user's sdk_tokens
// rows that are not yet revoked as revoked, with the reason
// account_deactivated, once the status is written, so an activation of the
// account brings back no SDK token from before the deactivation. A status
// write that fails revokes nothing; a revoke that fails leaves the account
// deactivated and is answered as a failure, so the request can be sent again.

// deactivationUsers is a one-user record. UpdateStatus writes the status
// alone, as the repository's statement does, unless failStatus is set.
type deactivationUsers struct {
	domain.UserRepository
	user       *domain.User
	failStatus error
	statuses   []domain.UserStatus
}

func (r *deactivationUsers) GetByID(id uuid.UUID) (*domain.User, error) {
	if id != r.user.ID {
		return nil, errors.New("user not found")
	}
	cp := *r.user
	return &cp, nil
}

func (r *deactivationUsers) UpdateStatus(id uuid.UUID, status domain.UserStatus, _ *uuid.UUID) error {
	if r.failStatus != nil {
		return r.failStatus
	}
	r.user.Status = status
	r.statuses = append(r.statuses, status)
	return nil
}

func deactivationService(t *testing.T) (*AuthService, *deactivationUsers) {
	t.Helper()
	users := &deactivationUsers{user: createTestUser("leaver@example.com")}
	return NewAuthService(users, new(MockOrganizationRepository), new(MockAPIKeyRepository), nil, nil, new(MockEmailService)), users
}

func TestAuthService_DeactivateUser_RevokesTheUsersSDKTokenRows(t *testing.T) {
	service, users := deactivationService(t)
	rows := &sdkRowRevocations{onRevoke: func() {
		assert.Equal(t, domain.UserStatusDeactivated, users.user.Status, "the rows are revoked after the status is written")
	}}
	service.SetSDKTokenRepository(rows)

	require.NoError(t, service.DeactivateUser(context.Background(), users.user.ID, users.user.OrganizationID, uuid.New()))

	assert.Equal(t, domain.UserStatusDeactivated, users.user.Status)
	assert.Equal(t, []string{users.user.ID.String() + " " + domain.SDKTokenRevokeReasonAccountDeactivated}, rows.calls,
		"one revocation of the user's rows, with the reason account_deactivated")
	assert.Equal(t, "account_deactivated", domain.SDKTokenRevokeReasonAccountDeactivated)
}

func TestAuthService_DeactivateUser_RevokesNoRowWhenTheStatusIsNotWritten(t *testing.T) {
	t.Run("the status write fails", func(t *testing.T) {
		service, users := deactivationService(t)
		users.failStatus = errors.New("connection refused")
		rows := &sdkRowRevocations{}
		service.SetSDKTokenRepository(rows)

		require.Error(t, service.DeactivateUser(context.Background(), users.user.ID, users.user.OrganizationID, uuid.New()))
		assert.Empty(t, rows.calls)
		assert.Equal(t, domain.UserStatusActive, users.user.Status)
	})

	t.Run("the organization's only active admin is refused", func(t *testing.T) {
		service, users := deactivationService(t)
		users.failStatus = domain.ErrOnlyActiveAdmin
		rows := &sdkRowRevocations{}
		service.SetSDKTokenRepository(rows)

		require.ErrorIs(t, service.DeactivateUser(context.Background(), users.user.ID, users.user.OrganizationID, uuid.New()), domain.ErrOnlyActiveAdmin)
		assert.Empty(t, rows.calls)
	})

	t.Run("the user is of another organization", func(t *testing.T) {
		service, users := deactivationService(t)
		rows := &sdkRowRevocations{}
		service.SetSDKTokenRepository(rows)

		require.Error(t, service.DeactivateUser(context.Background(), users.user.ID, uuid.New(), uuid.New()))
		assert.Empty(t, rows.calls)
		assert.Empty(t, users.statuses)
	})

	t.Run("the caller's own account", func(t *testing.T) {
		service, users := deactivationService(t)
		rows := &sdkRowRevocations{}
		service.SetSDKTokenRepository(rows)

		require.Error(t, service.DeactivateUser(context.Background(), users.user.ID, users.user.OrganizationID, users.user.ID))
		assert.Empty(t, rows.calls)
		assert.Empty(t, users.statuses)
	})
}

func TestAuthService_DeactivateUser_AFailedRevocationIsAnsweredAsAFailureAndTheDeactivationStands(t *testing.T) {
	service, users := deactivationService(t)
	rows := &sdkRowRevocations{err: errors.New("connection refused")}
	service.SetSDKTokenRepository(rows)

	err := service.DeactivateUser(context.Background(), users.user.ID, users.user.OrganizationID, uuid.New())

	require.ErrorIs(t, err, ErrSDKTokensNotEnded, "the administrator is told the SDK tokens were not ended")
	assert.Contains(t, err.Error(), "SDK tokens were not ended")
	assert.Contains(t, err.Error(), "connection refused")
	assert.Equal(t, domain.UserStatusDeactivated, users.user.Status, "the deactivation stands")
	assert.Len(t, rows.calls, 1)

	// The request is sent again: the account is already deactivated, the
	// status is written again and the rows are revoked.
	rows.err = nil
	require.NoError(t, service.DeactivateUser(context.Background(), users.user.ID, users.user.OrganizationID, uuid.New()))
	assert.Equal(t, domain.UserStatusDeactivated, users.user.Status)
	assert.Equal(t, []domain.UserStatus{domain.UserStatusDeactivated, domain.UserStatusDeactivated}, users.statuses)
	assert.Len(t, rows.calls, 2, "the second call revokes again")
}

func TestAuthService_DeactivateUser_WithNoSDKTokenRepositoryRevokesNothing(t *testing.T) {
	service, users := deactivationService(t)

	require.NoError(t, service.DeactivateUser(context.Background(), users.user.ID, users.user.OrganizationID, uuid.New()))
	assert.Equal(t, domain.UserStatusDeactivated, users.user.Status)
}

// A role change is refused per request by the user record, and by the
// API-key middlewares for the user's keys; it revokes no sdk_tokens row.
func TestAuthService_UpdateUserRole_RevokesNoSDKTokenRow(t *testing.T) {
	users := new(MockUserRepository)
	service := NewAuthService(users, new(MockOrganizationRepository), new(MockAPIKeyRepository), nil, nil, new(MockEmailService))
	rows := &sdkRowRevocations{}
	service.SetSDKTokenRepository(rows)
	user := createTestUser("demoted@example.com")
	users.On("GetByID", user.ID).Return(user, nil)
	users.On("Update", &domain.User{ID: user.ID, Role: domain.RoleViewer}).Return(nil)

	updated, err := service.UpdateUserRole(context.Background(), user.ID, user.OrganizationID, domain.RoleViewer, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, domain.RoleViewer, updated.Role)
	assert.Empty(t, rows.calls)
}
