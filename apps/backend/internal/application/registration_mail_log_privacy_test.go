package application

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Registering a user and approving the request writes no line that carries the
// user's address, whether the welcome and approval mails are sent or fail. The
// log names the registration request id and the user id instead, and a
// provider's failure, which often echoes the recipient, is redacted.

const mailLogProbeAddress = "mail.log.probe@example.test"

// mailLogRegistrationRepo keeps the one registration request it is given.
type mailLogRegistrationRepo struct {
	RegistrationRepository
	req *domain.UserRegistrationRequest
}

func (r *mailLogRegistrationRepo) GetRegistrationRequestByEmail(context.Context, string) (*domain.UserRegistrationRequest, error) {
	return nil, fmt.Errorf("not found")
}

func (r *mailLogRegistrationRepo) CreateRegistrationRequest(_ context.Context, req *domain.UserRegistrationRequest) error {
	r.req = req
	return nil
}

func (r *mailLogRegistrationRepo) GetRegistrationRequest(_ context.Context, id uuid.UUID) (*domain.UserRegistrationRequest, error) {
	if r.req == nil || r.req.ID != id {
		return nil, fmt.Errorf("not found")
	}
	return r.req, nil
}

func (r *mailLogRegistrationRepo) GetRegistrationRequestInScope(_ context.Context, id uuid.UUID, _ domain.RegistrationReviewScope) (*domain.UserRegistrationRequest, error) {
	if r.req == nil || r.req.ID != id {
		return nil, nil
	}
	return r.req, nil
}

func (r *mailLogRegistrationRepo) DecideRegistrationRequestInScope(context.Context, *domain.UserRegistrationRequest, domain.RegistrationReviewScope) (bool, error) {
	return true, nil
}

func (r *mailLogRegistrationRepo) CountOrganizationsWithUsers(context.Context) (int, error) {
	return 1, nil
}

// mailLogUserRepo has one active administrator, so registration is accepted,
// and every organization has that administrator, so an approval into it is
// accepted too.
type mailLogUserRepo struct {
	domain.UserRepository
	created *domain.User
}

func (r *mailLogUserRepo) GetByEmail(string) (*domain.User, error) {
	return nil, fmt.Errorf("not found")
}

func (r *mailLogUserRepo) CountByRoleAndStatus(domain.UserRole, domain.UserStatus) (int, error) {
	return 1, nil
}

func (r *mailLogUserRepo) GetByOrganization(orgID uuid.UUID) ([]*domain.User, error) {
	return []*domain.User{{ID: uuid.New(), OrganizationID: orgID, Role: domain.RoleAdmin, Status: domain.UserStatusActive}}, nil
}

func (r *mailLogUserRepo) Create(user *domain.User) error {
	r.created = user
	return nil
}

func TestRegistrationAndApprovalLogsCarryNoAddress(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	cases := []struct {
		name    string
		sendErr error
	}{
		{"mail sent", nil},
		{"mail failed", fmt.Errorf("RCPT TO failed: 550 5.1.1 <%s>: recipient rejected", mailLogProbeAddress)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			regRepo := &mailLogRegistrationRepo{}
			userRepo := &mailLogUserRepo{}
			mail := &privacyEmailService{sendErr: tc.sendErr}
			svc := NewRegistrationService(regRepo, userRepo, nil, NewAuditService(discardAuditRepo{}), mail)

			out := captureAllOutput(t, func() {
				_, err := svc.CreateManualRegistrationRequest(context.Background(), mailLogProbeAddress, "Mail", "Probe", "FAKE-not-real-Pw1!", nil)
				require.NoError(t, err)
				require.NotNil(t, regRepo.req, "the registration request is stored")
				_, err = svc.ApproveRegistrationRequest(context.Background(), regRepo.req.ID, uuid.New(), uuid.New(), false)
				require.NoError(t, err)
			})

			require.Len(t, mail.sent, 2, "control: the welcome and the approval mail are both attempted")
			require.NotNil(t, userRepo.created, "control: the user is created")
			assert.NotContains(t, out, mailLogProbeAddress, "the user's address is not logged")
			assert.Contains(t, out, regRepo.req.ID.String(), "control: the registration request id is logged")
			assert.Contains(t, out, userRepo.created.ID.String(), "control: the user id is logged")
			if tc.sendErr != nil {
				assert.Contains(t, out, "RCPT TO failed", "control: the provider's failure is logged")
				assert.Contains(t, out, "<[address]>", "the address in the provider's failure is redacted")
			}
		})
	}
}

// The other registration lines name ids too: an approval whose account cannot
// be created, and a registration refused because no administrator could
// approve it.

// mailLogOrgRepo counts the organizations read by domain and keeps the one it
// is given. existing, when set, is the organization every domain has.
type mailLogOrgRepo struct {
	domain.OrganizationRepository
	existing *domain.Organization
	reads    int
	created  *domain.Organization
}

func (r *mailLogOrgRepo) GetByDomain(string) (*domain.Organization, error) {
	r.reads++
	if r.existing == nil {
		return nil, fmt.Errorf("not found")
	}
	return r.existing, nil
}

func (r *mailLogOrgRepo) Create(org *domain.Organization) error {
	r.created = org
	return nil
}

// An address on the AIM_PLATFORM_ADMINS list is refused by registration:
// nothing is stored, no account and no organization is written, no
// organization is read, and no line carries the address. A pending request
// for the address made before the refusal existed is not approved either, by
// an organization's admin or by a platform admin, and stays pending.
func TestListedAddressRegistrationIsRefusedAndAnOlderRequestIsNotApproved(t *testing.T) {
	cases := []struct {
		name     string
		existing *domain.Organization
	}{
		{"no organization has the domain", nil},
		{"an organization has the domain", &domain.Organization{ID: uuid.New(), Name: "example.test", Domain: "example.test", IsActive: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AIM_PLATFORM_ADMINS", mailLogProbeAddress)
			regRepo := &mailLogRegistrationRepo{}
			userRepo := &mailLogUserRepo{}
			orgRepo := &mailLogOrgRepo{existing: tc.existing}
			svc := NewRegistrationService(regRepo, userRepo, orgRepo, NewAuditService(discardAuditRepo{}), &privacyEmailService{})

			out := captureAllOutput(t, func() {
				_, err := svc.CreateManualRegistrationRequest(context.Background(), mailLogProbeAddress, "Mail", "Probe", "FAKE-not-real-Pw1!", nil)
				require.ErrorIs(t, err, ErrPlatformAdminAddress)
			})

			assert.Nil(t, regRepo.req, "no registration request is stored")
			assert.Nil(t, userRepo.created, "registration writes no user row")
			assert.Nil(t, orgRepo.created, "registration creates no organization")
			assert.Zero(t, orgRepo.reads, "registration reads no organization by the address's domain")
			assert.NotContains(t, out, mailLogProbeAddress, "the user's address is not logged")
			assert.Contains(t, out, "registration refused and nothing stored", "the operator's log says why")

			// A request stored before the refusal existed.
			older := domain.NewUserRegistrationRequestManual(mailLogProbeAddress, "Mail", "Probe", "stored-hash")
			regRepo.req = older
			for _, platformAdmin := range []bool{false, true} {
				out = captureAllOutput(t, func() {
					user, err := svc.ApproveRegistrationRequest(context.Background(), older.ID, uuid.New(), uuid.New(), platformAdmin)
					require.ErrorIs(t, err, ErrPlatformAdminAddress)
					assert.Nil(t, user)
				})
				assert.Nil(t, userRepo.created, "the approval writes no user row")
				assert.Equal(t, domain.RegistrationStatusPending, older.Status, "the request stays pending")
				assert.Nil(t, older.ReviewedBy)
				assert.NotContains(t, out, mailLogProbeAddress, "the user's address is not logged")
				assert.Contains(t, out, older.ID.String(), "the operator's log names the request")
			}
		})
	}
}

// failingCreateUserRepo refuses to create the account with a database error
// that echoes the address.
type failingCreateUserRepo struct {
	mailLogUserRepo
	createErr error
}

func (r *failingCreateUserRepo) Create(*domain.User) error { return r.createErr }

func TestFailedAccountCreationLogCarriesNoAddress(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	regRepo := &mailLogRegistrationRepo{}
	dbErr := fmt.Errorf(`pq: duplicate key value violates unique constraint "users_email_key": Key (email)=(%s) already exists`, mailLogProbeAddress)
	userRepo := &failingCreateUserRepo{createErr: dbErr}
	svc := NewRegistrationService(regRepo, userRepo, nil, NewAuditService(discardAuditRepo{}), nil)

	var approveErr error
	out := captureAllOutput(t, func() {
		_, err := svc.CreateManualRegistrationRequest(context.Background(), mailLogProbeAddress, "Mail", "Probe", "FAKE-not-real-Pw1!", nil)
		require.NoError(t, err)
		require.NotNil(t, regRepo.req, "the registration request is stored")
		_, approveErr = svc.ApproveRegistrationRequest(context.Background(), regRepo.req.ID, uuid.New(), uuid.New(), false)
	})

	require.ErrorIs(t, approveErr, dbErr, "control: the account is not created")
	assert.NotContains(t, out, mailLogProbeAddress, "the user's address is not logged")
	assert.Contains(t, out, "Registration request: "+regRepo.req.ID.String())
	assert.Contains(t, out, "Key (email)=([address]) already exists", "the address in the database's error is redacted")
	// The returned error is logged by the route that answers 500. Its own text
	// names the registration request; the database's error follows it as given.
	own := strings.TrimSuffix(approveErr.Error(), dbErr.Error())
	assert.NotContains(t, own, mailLogProbeAddress)
	assert.Contains(t, own, regRepo.req.ID.String())
}

// noAdministratorUserRepo has no active administrator.
type noAdministratorUserRepo struct{ mailLogUserRepo }

func (r *noAdministratorUserRepo) CountByRoleAndStatus(domain.UserRole, domain.UserStatus) (int, error) {
	return 0, nil
}

func TestRegistrationRefusedForNoAdministratorLogCarriesNoAddress(t *testing.T) {
	t.Setenv("AIM_PLATFORM_ADMINS", "")
	regRepo := &mailLogRegistrationRepo{}
	svc := NewRegistrationService(regRepo, &noAdministratorUserRepo{}, nil, NewAuditService(discardAuditRepo{}), nil)

	out := captureAllOutput(t, func() {
		_, err := svc.CreateManualRegistrationRequest(context.Background(), mailLogProbeAddress, "Mail", "Probe", "FAKE-not-real-Pw1!", nil)
		require.ErrorIs(t, err, ErrNoAdministrators)
	})

	assert.Nil(t, regRepo.req, "control: nothing is stored")
	assert.NotContains(t, out, mailLogProbeAddress, "the user's address is not logged")
	assert.Contains(t, out, "registration refused: 0 active administrators, 0 valid AIM_PLATFORM_ADMINS entries")
}
