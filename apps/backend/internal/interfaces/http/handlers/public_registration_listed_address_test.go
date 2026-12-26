package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
)

// An address on AIM_PLATFORM_ADMINS that has no account is refused by the
// public registration route and the public access-request route, and nothing
// is stored for it. Every public route answers it exactly as it answers an
// address that already has an account: the same status and the same body, on
// the first request and on every one after it. So the answers do not say
// which addresses are on the list. The route's answer for an ordinary address
// with no account (201, a pending request and its id) is the control.

// listedUsers is a user store that returns what was stored in it. GetByEmail
// compares without regard to letter case, as the repository's query does.
type listedUsers struct {
	domain.UserRepository
	rows        []*domain.User
	resetTokens int
}

func (r *listedUsers) GetByEmail(email string) (*domain.User, error) {
	for _, u := range r.rows {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}
	return nil, errors.New("user not found")
}

func (r *listedUsers) CountByRoleAndStatus(role domain.UserRole, status domain.UserStatus) (int, error) {
	n := 0
	for _, u := range r.rows {
		if u.Role == role && u.Status == status {
			n++
		}
	}
	return n, nil
}

func (r *listedUsers) Create(user *domain.User) error {
	r.rows = append(r.rows, user)
	return nil
}

func (r *listedUsers) SetPasswordResetToken(uuid.UUID, string, time.Time) error {
	r.resetTokens++
	return nil
}

// listedRequests is a registration request store that returns what was
// stored in it.
type listedRequests struct {
	application.RegistrationRepository
	rows []*domain.UserRegistrationRequest
}

func (r *listedRequests) byEmail(email string) (*domain.UserRegistrationRequest, error) {
	for _, req := range r.rows {
		if req.Email == email {
			return req, nil
		}
	}
	return nil, errors.New("not found")
}

func (r *listedRequests) GetRegistrationRequestByEmail(_ context.Context, email string) (*domain.UserRegistrationRequest, error) {
	return r.byEmail(email)
}

func (r *listedRequests) GetRegistrationRequestByEmailAnyStatus(_ context.Context, email string) (*domain.UserRegistrationRequest, error) {
	return r.byEmail(email)
}

func (r *listedRequests) GetRegistrationRequest(_ context.Context, id uuid.UUID) (*domain.UserRegistrationRequest, error) {
	for _, req := range r.rows {
		if req.ID == id {
			return req, nil
		}
	}
	return nil, errors.New("not found")
}

func (r *listedRequests) CreateRegistrationRequest(_ context.Context, req *domain.UserRegistrationRequest) error {
	r.rows = append(r.rows, req)
	return nil
}

type listedAddressFixture struct {
	app      *fiber.App
	users    *listedUsers
	requests *listedRequests
}

const (
	listedAddressOnTheList   = "ops@example.test"
	listedAddressWithAccount = "Taken@Example.test" // stored in this case
)

func newListedAddressFixture(t *testing.T) *listedAddressFixture {
	t.Helper()
	// The list holds the address in another case and with space around it.
	t.Setenv("AIM_PLATFORM_ADMINS", " Ops@Example.TEST ,")

	hasher, err := auth.NewPasswordHasherWithCost(bcrypt.MinCost)
	require.NoError(t, err)
	hash, err := hasher.HashPassword("The-Account's-0wn-Pw!")
	require.NoError(t, err)
	orgID := uuid.New()
	f := &listedAddressFixture{
		users: &listedUsers{rows: []*domain.User{
			{ID: uuid.New(), OrganizationID: orgID, Email: "admin@example.test", Role: domain.RoleAdmin, Status: domain.UserStatusActive},
			{ID: uuid.New(), OrganizationID: orgID, Email: listedAddressWithAccount, Role: domain.RoleViewer, Status: domain.UserStatusActive, PasswordHash: &hash},
		}},
		requests: &listedRequests{},
	}
	service := application.NewRegistrationService(f.requests, f.users, nil, nil, nil)
	authService := application.NewAuthService(f.users, nil, nil, nil, nil, nil)
	handler := NewPublicRegistrationHandler(service, authService, nil, nil)

	f.app = fiber.New()
	f.app.Post("/register", handler.RegisterUser)
	f.app.Get("/register/:requestId/status", handler.CheckRegistrationStatus)
	f.app.Post("/request-access", handler.RequestAccess)
	f.app.Post("/login", handler.Login)
	f.app.Post("/forgot-password", handler.ForgotPassword)
	return f
}

func (f *listedAddressFixture) post(t *testing.T, path string, payload map[string]any) (int, string) {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest("POST", path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.app.Test(req, fiber.TestConfig{Timeout: 60 * time.Second, FailOnTimeout: true})
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// publicAnswers is every public request a caller can make about an address
// it holds no credential for, in the order a caller would make them, with a
// repeat of each submission.
func (f *listedAddressFixture) publicAnswers(t *testing.T, address string) []string {
	t.Helper()
	register := map[string]any{"email": address, "firstName": "Ops", "lastName": "User", "password": "Str0ng!Passw0rd"}
	weak := map[string]any{"email": address, "firstName": "Ops", "lastName": "User", "password": "weak"}
	access := map[string]any{"email": address, "fullName": "Ops User", "reason": "needs a dashboard account"}
	login := map[string]any{"email": address, "password": "Str0ng!Passw0rd"}
	forgot := map[string]any{"email": address}

	var answers []string
	add := func(step string, path string, payload map[string]any) {
		status, body := f.post(t, path, payload)
		answers = append(answers, fmt.Sprintf("%s: %d %s", step, status, body))
	}
	add("register", "/register", register)
	add("register again", "/register", register)
	add("register with a password the policy refuses", "/register", weak)
	add("sign in with the password just given", "/login", login)
	add("request access", "/request-access", access)
	add("request access again", "/request-access", access)
	add("forgot password", "/forgot-password", forgot)
	add("register after all of it", "/register", register)
	return answers
}

func TestPublicRoutes_AListedAddressIsAnsweredAsAnAddressThatHasAnAccount(t *testing.T) {
	for _, typed := range []string{listedAddressOnTheList, "Ops@Example.Test", "OPS@EXAMPLE.TEST", "  ops@example.test  "} {
		t.Run(typed, func(t *testing.T) {
			f := newListedAddressFixture(t)
			usersBefore := len(f.users.rows)

			listed := f.publicAnswers(t, typed)
			assert.Empty(t, f.requests.rows, "nothing is stored for the listed address")
			assert.Len(t, f.users.rows, usersBefore, "no user is written for the listed address")

			taken := f.publicAnswers(t, strings.ToLower(listedAddressWithAccount))
			assert.Empty(t, f.requests.rows, "nothing is stored for the address that has an account")

			require.Equal(t, len(taken), len(listed))
			for i := range listed {
				assert.Equal(t, taken[i], listed[i], "the listed address is answered as the address that has an account")
			}

			// What those answers are: a refusal that carries no request id, so
			// there is no status to read, and a sign-in that is refused.
			assert.Equal(t, `register: 409 {"error":"A user with this email already exists","success":false}`, listed[0])
			assert.Equal(t, listed[0][len("register: "):], listed[1][len("register again: "):], "a repeat is answered as the first")
			for _, answer := range listed {
				assert.NotContains(t, answer, "requestId")
				assert.NotContains(t, answer, "registrationRequest")
				assert.NotContains(t, strings.ToLower(answer), "platform")
				assert.NotContains(t, answer, "AIM_PLATFORM_ADMINS")
				assert.NotContains(t, answer, "bootstrap")
			}
			assert.Contains(t, listed[3], `401 {"error":"Invalid email or password","success":false}`)
		})
	}
}

// The control: an ordinary address with no account is stored as a pending
// request, and its answers are what the listed address's would have been had
// a request been stored for it. They differ from the listed address's from
// the first answer on, as the answers for an address that has an account do.
func TestPublicRoutes_AnOrdinaryAddressIsStoredAsPending(t *testing.T) {
	f := newListedAddressFixture(t)
	const ordinary = "new@example.test"

	status, body := f.post(t, "/register", map[string]any{"email": ordinary, "firstName": "New", "lastName": "User", "password": "Str0ng!Passw0rd"})
	require.Equal(t, fiber.StatusCreated, status, body)
	var answer struct {
		RequestID uuid.UUID `json:"requestId"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &answer))
	require.Len(t, f.requests.rows, 1)
	assert.Equal(t, f.requests.rows[0].ID, answer.RequestID)
	assert.Equal(t, domain.RegistrationStatusPending, f.requests.rows[0].Status)

	resp, err := f.app.Test(httptest.NewRequest("GET", "/register/"+answer.RequestID.String()+"/status", nil))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	status, _ = f.post(t, "/register", map[string]any{"email": ordinary, "firstName": "New", "lastName": "User", "password": "Str0ng!Passw0rd"})
	assert.Equal(t, fiber.StatusConflict, status)
	status, body = f.post(t, "/login", map[string]any{"email": ordinary, "password": "Str0ng!Passw0rd"})
	assert.Equal(t, fiber.StatusOK, status)
	assert.Contains(t, body, "Account not yet approved by administrator")
}

// A second registration, and a second access request, whose address differs
// only in letter case from an existing account is answered as existing.
func TestPublicRoutes_AnAddressInAnotherLetterCaseIsTheExistingAccount(t *testing.T) {
	f := newListedAddressFixture(t)
	for _, typed := range []string{"taken@example.test", "TAKEN@EXAMPLE.TEST", "tAkEn@eXaMpLe.TeSt"} {
		status, body := f.post(t, "/register", map[string]any{"email": typed, "firstName": "T", "lastName": "User", "password": "Str0ng!Passw0rd"})
		assert.Equal(t, fiber.StatusConflict, status, typed)
		assert.Contains(t, body, UserAlreadyExistsMessage)
		status, body = f.post(t, "/request-access", map[string]any{"email": typed, "fullName": "T User", "reason": "needs a dashboard account"})
		assert.Equal(t, fiber.StatusConflict, status, typed)
		assert.Contains(t, body, UserAlreadyExistsMessage)
	}
	assert.Empty(t, f.requests.rows)
	assert.Equal(t, listedAddressWithAccount, f.users.rows[1].Email, "the stored address is as it was")
}

// The administrator routes answer the refusals of an approval and of a role
// change with 409 and a message that names the two ways a platform
// administrator account is made.
func TestAdminRoutes_RefusalsForAListedAddressNameTheTwoWays(t *testing.T) {
	app := fiber.New()
	app.Get("/role", func(c fiber.Ctx) error {
		_, answer := userChangeRefusal(c, application.ErrPlatformAdminAddress)
		return answer
	})
	app.Get("/approve", func(c fiber.Ctx) error {
		_, answer := registrationApprovalRefusal(c, application.ErrPlatformAdminAddress)
		return answer
	})
	app.Get("/approve-empty", func(c fiber.Ctx) error {
		_, answer := registrationApprovalRefusal(c, application.ErrOrganizationHasNoAdministrator)
		return answer
	})
	for _, path := range []string{"/role", "/approve", "/approve-empty"} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, fiber.StatusConflict, resp.StatusCode, path)
		assert.Contains(t, string(body), "ADMIN_EMAIL and ADMIN_PASSWORD", path)
		assert.Contains(t, string(body), "aim-bootstrap", path)
	}
	answered, _ := registrationApprovalRefusal(nil, errors.New("another error"))
	assert.False(t, answered)
}
