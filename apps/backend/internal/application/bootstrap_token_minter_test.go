package application

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// A bootstrap token registers an agent as the user who minted it, so an
// exchange reads that user: it registers nothing, and does not consume the
// token, unless the user is still active and a member or above, the rule an
// API key the user created is held to.

// bootstrapMinter is the one user record an exchange reads.
type bootstrapMinter struct {
	user *domain.User
	err  error
}

func (m *bootstrapMinter) GetByID(id uuid.UUID) (*domain.User, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.user == nil || m.user.ID != id {
		return nil, domain.ErrUserNotFound
	}
	cp := *m.user
	return &cp, nil
}

func TestBootstrapExchange_ReadsTheMintingUser(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status domain.UserStatus
		role   domain.UserRole
		want   bool
	}{
		{"active member", domain.UserStatusActive, domain.RoleMember, true},
		{"active admin", domain.UserStatusActive, domain.RoleAdmin, true},
		{"deactivated member", domain.UserStatusDeactivated, domain.RoleMember, false},
		{"suspended member", domain.UserStatusSuspended, domain.RoleMember, false},
		{"member made a viewer", domain.UserStatusActive, domain.RoleViewer, false},
		{"unrecognised status", "archived", domain.RoleMember, false},
		{"empty role", domain.UserStatusActive, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newBootstrapTestRig(t)
			orgID := uuid.New()
			minter := &bootstrapMinter{user: &domain.User{ID: uuid.New(), OrganizationID: orgID, Status: domain.UserStatusActive, Role: domain.RoleMember}}
			rig.svc.SetMinterReader(minter)
			minted := rig.mint(t, orgID, minter.user.ID)

			// The user's record changes after the mint.
			minter.user.Status, minter.user.Role = tc.status, tc.role
			result, err := rig.exchange(minted.Plaintext, BootstrapExchangeRequest{})

			if tc.want {
				require.NoError(t, err)
				require.Len(t, rig.agents.registrations(), 1)
				assert.Equal(t, minter.user.ID, result.Agent.CreatedBy)
				return
			}
			require.ErrorIs(t, err, ErrBootstrapTokenMinterCannotAct)
			assert.Nil(t, result)
			assert.Empty(t, rig.agents.registrations(), "no agent is registered")

			// The token was not consumed: it registers once the user may act again.
			minter.user.Status, minter.user.Role = domain.UserStatusActive, domain.RoleMember
			_, err = rig.exchange(minted.Plaintext, BootstrapExchangeRequest{})
			require.NoError(t, err)
			assert.Len(t, rig.agents.registrations(), 1)
		})
	}
}

func TestBootstrapExchange_AMintingUserThatCannotBeReadRegistersNothing(t *testing.T) {
	rig := newBootstrapTestRig(t)
	orgID, userID := uuid.New(), uuid.New()
	minter := &bootstrapMinter{err: errors.New("connection refused")}
	rig.svc.SetMinterReader(minter)
	minted := rig.mint(t, orgID, userID)

	_, err := rig.exchange(minted.Plaintext, BootstrapExchangeRequest{})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrBootstrapTokenMinterCannotAct, "a failed read is not answered as a refusal of the user")
	assert.Empty(t, rig.agents.registrations())

	t.Run("a user with no record", func(t *testing.T) {
		minter.err = nil
		_, err := rig.exchange(minted.Plaintext, BootstrapExchangeRequest{})
		require.ErrorIs(t, err, ErrBootstrapTokenMinterCannotAct)
		assert.Empty(t, rig.agents.registrations())
	})
}
