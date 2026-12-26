package handlers

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// An administrator's deactivation of an account marks the user's sdk_tokens
// rows that are not yet revoked as revoked, with the reason
// account_deactivated. The rows stay revoked when the account is activated
// again, so an SDK-download token minted before the deactivation is refused
// at the refresh route from then on, without being recorded as a reuse, and
// the recovery route restores none of its family's tokens.

// fixtureAccount is the fixture user's record, read by the fixture's refresh
// and recovery routes and written by the services an administrator's
// deactivate and activate routes call. UpdateStatus writes the status alone,
// as the repository's statement does.
type fixtureAccount struct {
	domain.UserRepository
	user *domain.User
}

func (a *fixtureAccount) GetByID(id uuid.UUID) (*domain.User, error) {
	if id != a.user.ID {
		return nil, fmt.Errorf("user not found")
	}
	cp := *a.user
	return &cp, nil
}

func (a *fixtureAccount) UpdateStatus(id uuid.UUID, status domain.UserStatus, _ *uuid.UUID) error {
	if id != a.user.ID {
		return fmt.Errorf("user not found")
	}
	a.user.Status = status
	return nil
}

// newFixtureAccount gives the fixture a user record that can be deactivated
// and activated.
func newFixtureAccount(f *sdkFamilyFixture) *fixtureAccount {
	account := &fixtureAccount{user: activeUser(f.userID, f.orgID, domain.RoleAdmin, "sdkfam@example.com")}
	f.users.getByID = account.GetByID
	return account
}

// deactivate deactivates the fixture's account as POST
// /api/v1/admin/users/:id/deactivate does, through AuthService.DeactivateUser
// with the fixture's sdk_tokens model attached as cmd/server attaches the SDK
// token repository.
func (a *fixtureAccount) deactivate(t *testing.T, f *sdkFamilyFixture) {
	t.Helper()
	authSvc := application.NewAuthService(a, pwChangeOrgRepo{}, nil, nil, nil, nil)
	authSvc.SetSDKTokenRepository(f.repo)
	require.NoError(t, authSvc.DeactivateUser(context.Background(), f.userID, f.orgID, uuid.New()))
	require.Equal(t, domain.UserStatusDeactivated, a.user.Status)
}

// activate activates the fixture's account as POST
// /api/v1/admin/users/:id/activate does, through AdminService.ActivateUser,
// which writes the status and nothing else.
func (a *fixtureAccount) activate(t *testing.T, f *sdkFamilyFixture) {
	t.Helper()
	require.NoError(t, application.NewAdminService(a, nil).ActivateUser(context.Background(), f.userID, uuid.New(), f.orgID))
	require.Equal(t, domain.UserStatusActive, a.user.Status)
}

func TestAccountDeactivation_EndsTheUsersSDKTokensAlsoAfterAnActivation(t *testing.T) {
	f := newSDKFamilyFixture(t, nil)
	account := newFixtureAccount(f)
	chain := rotatedChain(t, f, 1)
	other := f.downloadSDK(t)
	live := []string{chain[1], other}
	require.Equal(t, 2, f.repo.activeRows(), "control: two downloads, each with one active row")

	account.deactivate(t, f)

	assert.Zero(t, f.repo.activeRows(), "no SDK token row of the user is left active")
	assert.True(t, f.repo.row(chain[0]).RevokedFor(domain.SDKTokenRevokeReasonRotation), "a row retired before the deactivation keeps its reason")
	for _, token := range live {
		assert.True(t, f.repo.row(token).RevokedFor(domain.SDKTokenRevokeReasonAccountDeactivated))
		body, status := postRefreshRaw(t, f.refresh, token)
		assert.Equal(t, fiber.StatusUnauthorized, status, "refused while the account is deactivated: %s", body)
	}

	account.activate(t, f)

	// The account is active again: the refusals below are the rows' own.
	for _, token := range live {
		body, status := postRefreshRaw(t, f.refresh, token)
		assert.Equal(t, fiber.StatusUnauthorized, status, body)
		assert.Contains(t, body, familyRefusal)
		assert.True(t, f.repo.row(token).RevokedFor(domain.SDKTokenRevokeReasonAccountDeactivated), "the activation writes no sdk_tokens row")
	}
	assert.Empty(t, f.reuseRows(), "a row a deactivation revoked is not a reuse")
	for i, token := range []string{chain[0], chain[1], other} {
		assertNotRecovered(t, f, token, fmt.Sprintf("token %d of an account that was deactivated and activated again", i))
	}

	// A download made after the activation is a new family and refreshes.
	fresh := f.downloadSDK(t)
	out, status := postRefresh(t, f.refresh, fresh)
	require.Equal(t, fiber.StatusOK, status, "control: the activated account's new SDK token refreshes")
	assert.NotEmpty(t, out.AccessToken)
}

// The same holds with a revocation store configured: the rows decide it.
func TestAccountDeactivation_EndsTheUsersSDKTokensWithARevocationStore(t *testing.T) {
	f := newSDKFamilyFixture(t, &rotationStore{})
	account := newFixtureAccount(f)
	token := f.downloadSDK(t)

	account.deactivate(t, f)
	account.activate(t, f)

	body, status := postRefreshRaw(t, f.refresh, token)
	assert.Equal(t, fiber.StatusUnauthorized, status, body)
	assert.Empty(t, f.reuseRows(), "a row a deactivation revoked is not a reuse")
	assertNotRecovered(t, f, token, "a token of an account that was deactivated and activated again")
}

// A deactivation whose revoke fails is answered as a failure, and the same
// request sent again ends the tokens.
func TestAccountDeactivation_ASecondRequestEndsTheTokensAFailedRevokeLeft(t *testing.T) {
	f := newSDKFamilyFixture(t, nil)
	account := newFixtureAccount(f)
	token := f.downloadSDK(t)

	authSvc := application.NewAuthService(account, pwChangeOrgRepo{}, nil, nil, nil, nil)
	authSvc.SetSDKTokenRepository(unrevokableRows{f.repo})
	err := authSvc.DeactivateUser(context.Background(), f.userID, f.orgID, uuid.New())
	require.ErrorIs(t, err, application.ErrSDKTokensNotEnded)
	assert.Equal(t, domain.UserStatusDeactivated, account.user.Status, "the deactivation stands")
	assert.Equal(t, 1, f.repo.activeRows())

	account.deactivate(t, f)
	assert.Zero(t, f.repo.activeRows())
	account.activate(t, f)
	_, status := postRefreshRaw(t, f.refresh, token)
	assert.Equal(t, fiber.StatusUnauthorized, status)
}

// unrevokableRows fails the revoke of a user's rows.
type unrevokableRows struct{ *sdkFamilyRepo }

func (unrevokableRows) RevokeAllForUser(uuid.UUID, string) error {
	return fmt.Errorf("connection refused")
}

func TestEndsFamily_ARowRevokedAtAnAccountDeactivationEndsItsFamily(t *testing.T) {
	now := time.Now()
	reason := domain.SDKTokenRevokeReasonAccountDeactivated
	assert.True(t, endsFamily(&domain.SDKToken{RevokedAt: &now, RevokeReason: &reason}))

	assert.False(t, endsFamily(&domain.SDKToken{RevokeReason: &reason}), "a row that is not revoked ends nothing")
	rotation := domain.SDKTokenRevokeReasonRotation
	assert.False(t, endsFamily(&domain.SDKToken{RevokedAt: &now, RevokeReason: &rotation}), "a rotation does not end its family by itself")
}
