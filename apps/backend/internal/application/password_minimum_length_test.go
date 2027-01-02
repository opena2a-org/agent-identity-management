package application

import (
	"context"
	"errors"
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// A password needs twelve characters when it is set or changed. Both fixtures
// hold an upper-case letter, a lower-case letter, a digit and a special
// character, so the length is the only rule the first one breaks.
const (
	elevenCharacterPassword = "Fixture-1ab"
	twelveCharacterPassword = "Fixture-1abc"
)

func TestPasswordLengthFixturesAreElevenAndTwelveCharacters(t *testing.T) {
	assert.Len(t, elevenCharacterPassword, 11)
	assert.Len(t, twelveCharacterPassword, 12)
}

func TestRegistrationService_CreateManualRegistrationRequest_NeedsTwelveCharacters(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	ctx := context.Background()

	t.Run("eleven characters are refused and nothing is stored", func(t *testing.T) {
		users := new(MockUserRepoForRegistration)
		users.On("GetByEmail", "new@example.com").Return(nil, errors.New("not found"))
		requests := new(MockRegistrationRepoForService)
		requests.On("GetRegistrationRequestByEmail", ctx, "new@example.com").Return(nil, errors.New("not found"))
		service := NewRegistrationService(requests, users, nil, nil, nil)

		req, err := service.CreateManualRegistrationRequest(ctx, "new@example.com", "John", "Doe", elevenCharacterPassword, nil)

		assert.Nil(t, req)
		require.ErrorIs(t, err, auth.ErrPasswordTooShort)
		assert.Contains(t, err.Error(), "password validation failed")
		assert.NotContains(t, err.Error(), elevenCharacterPassword)
		requests.AssertNotCalled(t, "CreateRegistrationRequest", mock.Anything, mock.Anything)
	})

	t.Run("twelve characters are accepted", func(t *testing.T) {
		users := new(MockUserRepoForRegistration)
		users.On("GetByEmail", "new@example.com").Return(nil, errors.New("not found"))
		users.On("CountByRoleAndStatus", domain.RoleAdmin, domain.UserStatusActive).Return(1, nil)
		requests := new(MockRegistrationRepoForService)
		requests.On("GetRegistrationRequestByEmail", ctx, "new@example.com").Return(nil, errors.New("not found"))
		requests.On("CreateRegistrationRequest", ctx, mock.AnythingOfType("*domain.UserRegistrationRequest")).Return(nil)
		service := NewRegistrationService(requests, users, nil, nil, nil)

		req, err := service.CreateManualRegistrationRequest(ctx, "new@example.com", "John", "Doe", twelveCharacterPassword, nil)

		require.NoError(t, err)
		require.NotNil(t, req)
		requests.AssertExpectations(t)
	})
}

func TestAuthService_ChangePassword_NeedsTwelveCharacters(t *testing.T) {
	newService := func() (*AuthService, *MockUserRepository, *domain.User) {
		users := new(MockUserRepository)
		service := NewAuthService(users, new(MockOrganizationRepository), new(MockAPIKeyRepository), nil, nil, new(MockEmailService))
		service.SetPasswordHasher(testPasswordHasher())
		user := createTestUser("change@example.com")
		users.On("GetByID", user.ID).Return(user, nil)
		return service, users, user
	}

	t.Run("eleven characters are refused and nothing is written", func(t *testing.T) {
		service, users, user := newService()
		stored := *user.PasswordHash

		err := service.ChangePassword(context.Background(), user.ID, "SecurePass123!", elevenCharacterPassword)

		require.ErrorIs(t, err, auth.ErrPasswordTooShort)
		assert.NotContains(t, err.Error(), elevenCharacterPassword)
		assert.Equal(t, stored, *user.PasswordHash, "the stored password is the one before the refused change")
		users.AssertNotCalled(t, "Update", mock.Anything)
	})

	t.Run("twelve characters are accepted", func(t *testing.T) {
		service, users, user := newService()
		users.On("Update", mock.AnythingOfType("*domain.User")).Return(nil)

		require.NoError(t, service.ChangePassword(context.Background(), user.ID, "SecurePass123!", twelveCharacterPassword))

		users.AssertExpectations(t)
	})
}

func TestRegistrationService_ResetPassword_NeedsTwelveCharacters(t *testing.T) {
	t.Run("eleven characters are refused and the stored password stays", func(t *testing.T) {
		svc, repo, mail := storageResetService(t)
		require.NoError(t, svc.RequestPasswordReset(context.Background(), resetProbeAddress))
		token := mailedResetToken(t, mail)
		stored := repo.user.PasswordHash

		err := svc.ResetPassword(context.Background(), token, elevenCharacterPassword, elevenCharacterPassword)

		require.ErrorIs(t, err, auth.ErrPasswordTooShort)
		assert.Equal(t, stored, repo.user.PasswordHash)
		assert.Nil(t, repo.user.PasswordChangedAt)
	})

	t.Run("twelve characters are accepted", func(t *testing.T) {
		svc, repo, mail := storageResetService(t)
		require.NoError(t, svc.RequestPasswordReset(context.Background(), resetProbeAddress))
		token := mailedResetToken(t, mail)

		require.NoError(t, svc.ResetPassword(context.Background(), token, twelveCharacterPassword, twelveCharacterPassword))

		assert.NotNil(t, repo.user.PasswordChangedAt)
	})
}

// The minimum is asked of a password that is set or changed, not of a stored
// one: an account whose password was set when the minimum was eight
// characters still signs in with it.
func TestAuthService_LoginWithPassword_AStoredEightCharacterPasswordSignsIn(t *testing.T) {
	const stored = "Aa1!aaaa"
	require.Len(t, stored, 8)
	require.ErrorIs(t, auth.NewPasswordHasher().ValidatePassword(stored), auth.ErrPasswordTooShort,
		"the fixture is a password the rule no longer accepts as a new one")
	// The hash is written as the server wrote it before the minimum was
	// raised; HashPassword refuses this password today.
	hash, err := bcrypt.GenerateFromPassword([]byte(stored), bcrypt.MinCost)
	require.NoError(t, err)
	storedHash := string(hash)

	users := new(MockUserRepository)
	service := NewAuthService(users, new(MockOrganizationRepository), new(MockAPIKeyRepository), nil, nil, new(MockEmailService))
	user := createTestUser("longstanding@example.com")
	user.PasswordHash = &storedHash
	users.On("GetByEmail", "longstanding@example.com").Return(user, nil)
	users.On("UpdateLastLogin", user.ID, mock.AnythingOfType("time.Time")).Return(nil)

	signedIn, err := service.LoginWithPassword(context.Background(), "longstanding@example.com", stored)

	require.NoError(t, err)
	require.NotNil(t, signedIn)
	assert.Equal(t, user.ID, signedIn.ID)
	assert.False(t, signedIn.ForcePasswordChange, "the sign-in asks for no password change")
	users.AssertNotCalled(t, "Update", mock.Anything)
	users.AssertExpectations(t)

	// And that account can move to a password of the new minimum.
	service.SetPasswordHasher(testPasswordHasher())
	users.On("GetByID", user.ID).Return(user, nil)
	users.On("Update", mock.AnythingOfType("*domain.User")).Return(nil)
	require.NoError(t, service.ChangePassword(context.Background(), user.ID, stored, twelveCharacterPassword))
}
