package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// These tests hold two rules. No approval creates an administrator: an
// approved registrant is a viewer, and an approval into an organization with
// no user is refused. And an address on AIM_PLATFORM_ADMINS gets its account
// only from the start seed or from aim-bootstrap: registration, access
// request, approval and a role change to admin all refuse it.

// storedUsers is a user store that returns what was stored in it and nothing
// else. GetByEmail compares the address without regard to letter case, as
// UserRepository.GetByEmail does in SQL (getUserByEmailQuery).
type storedUsers struct {
	domain.UserRepository
	rows []*domain.User
}

func (s *storedUsers) Create(user *domain.User) error {
	s.rows = append(s.rows, user)
	return nil
}

func (s *storedUsers) GetByID(id uuid.UUID) (*domain.User, error) {
	for _, u := range s.rows {
		if u.ID == id {
			copied := *u
			return &copied, nil
		}
	}
	return nil, errors.New("user not found")
}

func (s *storedUsers) GetByEmail(email string) (*domain.User, error) {
	for _, u := range s.rows {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}
	return nil, errors.New("user not found")
}

func (s *storedUsers) GetByOrganization(orgID uuid.UUID) ([]*domain.User, error) {
	var members []*domain.User
	for _, u := range s.rows {
		if u.OrganizationID == orgID {
			members = append(members, u)
		}
	}
	return members, nil
}

func (s *storedUsers) UpdateRole(id uuid.UUID, role domain.UserRole) error {
	for _, u := range s.rows {
		if u.ID == id {
			u.Role = role
			return nil
		}
	}
	return domain.ErrUserNotFound
}

func (s *storedUsers) CountByRoleAndStatus(role domain.UserRole, status domain.UserStatus) (int, error) {
	n := 0
	for _, u := range s.rows {
		if u.Role == role && u.Status == status {
			n++
		}
	}
	return n, nil
}

// storedRequests is a registration request store that returns what was
// stored in it. decided counts the decisions written.
type storedRequests struct {
	RegistrationRepository
	rows    []*domain.UserRegistrationRequest
	decided int
}

func (s *storedRequests) CreateRegistrationRequest(_ context.Context, req *domain.UserRegistrationRequest) error {
	s.rows = append(s.rows, req)
	return nil
}

func (s *storedRequests) GetRegistrationRequestByEmail(_ context.Context, email string) (*domain.UserRegistrationRequest, error) {
	for _, r := range s.rows {
		if r.Email == email {
			return r, nil
		}
	}
	return nil, errors.New("not found")
}

func (s *storedRequests) GetRegistrationRequestInScope(_ context.Context, id uuid.UUID, _ domain.RegistrationReviewScope) (*domain.UserRegistrationRequest, error) {
	for _, r := range s.rows {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, nil
}

func (s *storedRequests) DecideRegistrationRequestInScope(context.Context, *domain.UserRegistrationRequest, domain.RegistrationReviewScope) (bool, error) {
	s.decided++
	return true, nil
}

func (s *storedRequests) CountOrganizationsWithUsers(context.Context) (int, error) {
	return 2, nil
}

func activeAdmin(orgID uuid.UUID, email string) *domain.User {
	return &domain.User{ID: uuid.New(), OrganizationID: orgID, Email: email, Role: domain.RoleAdmin, Status: domain.UserStatusActive}
}

func TestApproval_CreatesAViewerInAnOrganizationThatHasUsers(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	orgID := uuid.New()
	reviewer := activeAdmin(orgID, "admin@example.test")
	users := &storedUsers{rows: []*domain.User{reviewer}}
	requests := &storedRequests{}
	pending := domain.NewUserRegistrationRequestManual("new@example.test", "New", "User", "stored-hash")
	pending.OrganizationID = &orgID
	requests.rows = append(requests.rows, pending)
	svc := NewRegistrationService(requests, users, nil, NewAuditService(discardAuditRepo{}), nil)

	var created *domain.User
	captureAllOutput(t, func() {
		var err error
		created, err = svc.ApproveRegistrationRequest(context.Background(), pending.ID, reviewer.ID, orgID, false)
		require.NoError(t, err)
	})

	require.Len(t, users.rows, 2, "the approval stores one user")
	stored, err := users.GetByID(created.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.RoleViewer, stored.Role, "the stored user is a viewer")
	assert.False(t, stored.OperatorCreated, "an approval never marks the account as the operator's")
	assert.Equal(t, orgID, stored.OrganizationID)
	assert.Equal(t, domain.RegistrationStatusApproved, pending.Status)
	admins, err := users.CountByRoleAndStatus(domain.RoleAdmin, domain.UserStatusActive)
	require.NoError(t, err)
	assert.Equal(t, 1, admins, "the organization has the administrator it had")
}

func TestApproval_IntoAnOrganizationWithNoUsersIsRefusedAndWritesNoUser(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	emptyOrgID := uuid.New()
	// The store holds a user of another organization, and none of emptyOrgID.
	users := &storedUsers{rows: []*domain.User{activeAdmin(uuid.New(), "admin@example.test")}}
	requests := &storedRequests{}
	pending := domain.NewUserRegistrationRequestManual("first@example.test", "First", "User", "stored-hash")
	requests.rows = append(requests.rows, pending)
	svc := NewRegistrationService(requests, users, nil, NewAuditService(discardAuditRepo{}), nil)

	for _, platformAdmin := range []bool{false, true} {
		user, err := svc.ApproveRegistrationRequest(context.Background(), pending.ID, uuid.New(), emptyOrgID, platformAdmin)
		require.ErrorIs(t, err, ErrOrganizationHasNoAdministrator)
		assert.Contains(t, err.Error(), "the organization has no administrator")
		assert.Nil(t, user)
	}
	assert.Len(t, users.rows, 1, "no user is written")
	assert.Zero(t, requests.decided, "no decision is written")
	assert.Equal(t, domain.RegistrationStatusPending, pending.Status, "the request stays pending")
}

// listedSpellings are one address as a caller may type it. The list holds it
// in yet another case, with space around it, as its reader accepts.
var listedSpellings = []string{"ops@example.test", "Ops@Example.Test", "OPS@EXAMPLE.TEST", "  ops@Example.test "}

func TestListedAddress_PublicRequestsStoreNothing(t *testing.T) {
	for _, address := range listedSpellings {
		t.Run(address, func(t *testing.T) {
			t.Setenv("AIM_PLATFORM_ADMINS", "first@example.test, oPs@eXample.test ,")
			users := &storedUsers{rows: []*domain.User{activeAdmin(uuid.New(), "admin@example.test")}}
			requests := &storedRequests{}
			svc := NewRegistrationService(requests, users, nil, NewAuditService(discardAuditRepo{}), nil)

			out := captureAllOutput(t, func() {
				req, err := svc.CreateManualRegistrationRequest(context.Background(), address, "Ops", "User", "FAKE-not-real-Pw1!", nil)
				assert.ErrorIs(t, err, ErrPlatformAdminAddress)
				assert.Nil(t, req)

				req, err = svc.CreateAccessRequest(context.Background(), address, "Ops", "User", "needs a dashboard account", nil)
				assert.ErrorIs(t, err, ErrPlatformAdminAddress)
				assert.Nil(t, req)
			})

			assert.Empty(t, requests.rows, "no registration request is stored")
			assert.Len(t, users.rows, 1, "no user is written")
			assert.Contains(t, ErrPlatformAdminAddress.Error(), "ADMIN_EMAIL and ADMIN_PASSWORD")
			assert.Contains(t, ErrPlatformAdminAddress.Error(), "aim-bootstrap")
			assert.Contains(t, out, "aim-bootstrap", "the operator's log names the two ways")
			assert.NotContains(t, strings.ToLower(out), "ops@example.test", "the address is not logged")
		})
	}
}

func TestListedAddress_AnOlderPendingRequestIsNotApproved(t *testing.T) {
	for _, address := range listedSpellings {
		t.Run(address, func(t *testing.T) {
			t.Setenv("AIM_PLATFORM_ADMINS", "oPs@eXample.test")
			orgID := uuid.New()
			reviewer := activeAdmin(orgID, "admin@example.test")
			users := &storedUsers{rows: []*domain.User{reviewer}}
			requests := &storedRequests{}
			// Stored before the public routes refused the address; with no
			// organization, so every reviewer scope that includes such
			// requests reaches it.
			older := domain.NewUserRegistrationRequestManual(address, "Ops", "User", "stored-hash")
			requests.rows = append(requests.rows, older)
			svc := NewRegistrationService(requests, users, nil, NewAuditService(discardAuditRepo{}), nil)

			for _, platformAdmin := range []bool{false, true} {
				captureAllOutput(t, func() {
					user, err := svc.ApproveRegistrationRequest(context.Background(), older.ID, reviewer.ID, orgID, platformAdmin)
					assert.ErrorIs(t, err, ErrPlatformAdminAddress)
					assert.Nil(t, user)
				})
			}
			assert.Len(t, users.rows, 1, "no user is written")
			assert.Zero(t, requests.decided, "no decision is written")
			assert.Equal(t, domain.RegistrationStatusPending, older.Status, "the request stays pending and can be rejected")
		})
	}
}

func TestListedAddress_RoleChangeToAdminNeedsTheOperatorsMark(t *testing.T) {
	for _, address := range listedSpellings {
		t.Run(address, func(t *testing.T) {
			t.Setenv("AIM_PLATFORM_ADMINS", "oPs@eXample.test")
			orgID := uuid.New()
			caller := activeAdmin(orgID, "admin@example.test")
			unmarked := &domain.User{ID: uuid.New(), OrganizationID: orgID, Email: address, Role: domain.RoleViewer, Status: domain.UserStatusActive}
			marked := &domain.User{ID: uuid.New(), OrganizationID: orgID, Email: address, Role: domain.RoleViewer, Status: domain.UserStatusActive, OperatorCreated: true}
			other := &domain.User{ID: uuid.New(), OrganizationID: orgID, Email: "member@example.test", Role: domain.RoleViewer, Status: domain.UserStatusActive}
			users := &storedUsers{rows: []*domain.User{caller, unmarked, marked, other}}
			authService := NewAuthService(users, nil, nil, nil, nil, nil)
			adminService := NewAdminService(users, nil)
			ctx := context.Background()

			_, err := authService.UpdateUserRole(ctx, unmarked.ID, orgID, domain.RoleAdmin, caller.ID)
			assert.ErrorIs(t, err, ErrPlatformAdminAddress, "the route's service refuses")
			err = adminService.UpdateUserRole(ctx, unmarked.ID, orgID, domain.RoleAdmin)
			assert.ErrorIs(t, err, ErrPlatformAdminAddress, "the admin service refuses")
			assert.Equal(t, domain.RoleViewer, unmarked.Role, "the role is not written")

			// Any other role is given as before.
			_, err = authService.UpdateUserRole(ctx, unmarked.ID, orgID, domain.RoleManager, caller.ID)
			assert.NoError(t, err)
			assert.Equal(t, domain.RoleManager, unmarked.Role)

			// An account the start seed or aim-bootstrap made takes the role.
			_, err = authService.UpdateUserRole(ctx, marked.ID, orgID, domain.RoleAdmin, caller.ID)
			assert.NoError(t, err)
			assert.Equal(t, domain.RoleAdmin, marked.Role)

			// An address that is not on the list takes the role without the mark.
			_, err = authService.UpdateUserRole(ctx, other.ID, orgID, domain.RoleAdmin, caller.ID)
			assert.NoError(t, err)
			assert.Equal(t, domain.RoleAdmin, other.Role)
		})
	}
}

// An account stored in one letter case is the existing account of the same
// address typed in another: a second registration, a second access request
// and an approval all treat it as existing, and the stored address is not
// changed.
func TestExistingAccount_IsFoundWhateverTheLetterCase(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	orgID := uuid.New()
	existing := activeAdmin(orgID, "Jo.Smith@Example.test")
	users := &storedUsers{rows: []*domain.User{existing}}
	requests := &storedRequests{}
	svc := NewRegistrationService(requests, users, nil, NewAuditService(discardAuditRepo{}), nil)
	ctx := context.Background()

	for _, typed := range []string{"jo.smith@example.test", "JO.SMITH@EXAMPLE.TEST", "Jo.Smith@Example.test"} {
		req, err := svc.CreateManualRegistrationRequest(ctx, typed, "Jo", "Smith", "FAKE-not-real-Pw1!", nil)
		assert.ErrorIs(t, err, ErrUserAlreadyExists, typed)
		assert.Nil(t, req)
		req, err = svc.CreateAccessRequest(ctx, typed, "Jo", "Smith", "needs a dashboard account", nil)
		assert.ErrorIs(t, err, ErrUserAlreadyExists, typed)
		assert.Nil(t, req)
	}
	assert.Empty(t, requests.rows, "no registration request is stored")

	// A pending request for the address in another case is not approved into a second account.
	pending := domain.NewUserRegistrationRequestManual("jo.smith@example.test", "Jo", "Smith", "stored-hash")
	requests.rows = append(requests.rows, pending)
	user, err := svc.ApproveRegistrationRequest(ctx, pending.ID, existing.ID, orgID, false)
	assert.ErrorIs(t, err, ErrUserAlreadyExists)
	assert.Nil(t, user)
	assert.Len(t, users.rows, 1, "no second account is written")
	assert.Equal(t, "Jo.Smith@Example.test", users.rows[0].Email, "the stored address is as it was")
	assert.Equal(t, domain.RegistrationStatusPending, pending.Status)
}
