package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// A request acts under the role and status its user record holds now, not
// under the role its access token was issued with. A caller cannot change
// their own role or status, an organization keeps one active admin, and the
// role, status and password writes each set only their own columns, so a
// copy of the row read earlier puts nothing back. A password write and a
// deactivation clear an outstanding password reset link.

// roleRows is the users table in memory. Each write sets the columns the
// repository's statement of the same name sets, and no other. GetByID and
// GetByEmail leave the two reset-link columns out of the copy they return,
// as the repository's queries do.
type roleRows struct {
	domain.UserRepository
	mu   sync.Mutex
	rows map[uuid.UUID]*domain.User
}

func (r *roleRows) add(u *domain.User) *domain.User {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rows == nil {
		r.rows = map[uuid.UUID]*domain.User{}
	}
	r.rows[u.ID] = u
	return u
}

// row reads the stored row itself, every column, as a test reads the table.
func (r *roleRows) row(id uuid.UUID) domain.User {
	r.mu.Lock()
	defer r.mu.Unlock()
	return *r.rows[id]
}

func (r *roleRows) GetSessionState(_ context.Context, id uuid.UUID) (*domain.UserSessionState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.rows[id]
	if !ok {
		return nil, domain.ErrUserNotFound
	}
	return &domain.UserSessionState{
		PasswordChangedAt:   u.PasswordChangedAt,
		ForcePasswordChange: u.ForcePasswordChange,
		Deactivated:         u.Status == domain.UserStatusDeactivated || u.DeletedAt != nil,
		Role:                u.Role,
		Status:              u.Status,
	}, nil
}

func (r *roleRows) GetByID(id uuid.UUID) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.rows[id]
	if !ok {
		return nil, errors.New("user not found")
	}
	copied := *u
	copied.PasswordResetToken, copied.PasswordResetExpiresAt = nil, nil
	return &copied, nil
}

func (r *roleRows) GetByEmail(email string) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.rows {
		if u.Email == email {
			copied := *u
			copied.PasswordResetToken, copied.PasswordResetExpiresAt = nil, nil
			return &copied, nil
		}
	}
	return nil, errors.New("user not found")
}

func (r *roleRows) GetByPasswordResetToken(digest string) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.rows {
		if u.PasswordResetToken != nil && *u.PasswordResetToken == digest &&
			u.PasswordResetExpiresAt != nil && u.PasswordResetExpiresAt.After(time.Now()) && u.DeletedAt == nil {
			copied := *u
			return &copied, nil
		}
	}
	return nil, errors.New("invalid or expired reset token")
}

func (r *roleRows) GetByOrganization(orgID uuid.UUID) ([]*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.User
	for _, u := range r.rows {
		if u.OrganizationID == orgID {
			copied := *u
			out = append(out, &copied)
		}
	}
	return out, nil
}

// Update writes the name and the avatar, as the repository's statement does.
func (r *roleRows) Update(u *domain.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[u.ID]
	if !ok {
		return errors.New("user not found")
	}
	row.Name, row.AvatarURL = u.Name, u.AvatarURL
	return nil
}

func (r *roleRows) anotherActiveAdmin(u *domain.User) bool {
	for _, other := range r.rows {
		if other.ID != u.ID && other.OrganizationID == u.OrganizationID && other.Role == domain.RoleAdmin &&
			other.Status == domain.UserStatusActive && other.DeletedAt == nil {
			return true
		}
	}
	return false
}

func (r *roleRows) UpdateRole(id uuid.UUID, role domain.UserRole) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.rows[id]
	if !ok {
		return domain.ErrUserNotFound
	}
	activeAdmin := u.Role == domain.RoleAdmin && u.Status == domain.UserStatusActive && u.DeletedAt == nil
	if activeAdmin && role != domain.RoleAdmin && !r.anotherActiveAdmin(u) {
		return domain.ErrOnlyActiveAdmin
	}
	u.Role = role
	return nil
}

func (r *roleRows) UpdateStatus(id uuid.UUID, status domain.UserStatus, approvedBy *uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.rows[id]
	if !ok {
		return domain.ErrUserNotFound
	}
	activeAdmin := u.Role == domain.RoleAdmin && u.Status == domain.UserStatusActive && u.DeletedAt == nil
	if activeAdmin && status != domain.UserStatusActive && !r.anotherActiveAdmin(u) {
		return domain.ErrOnlyActiveAdmin
	}
	u.Status = status
	if u.ApprovedBy == nil && approvedBy != nil {
		now := time.Now()
		u.ApprovedBy, u.ApprovedAt = approvedBy, &now
	}
	if status == domain.UserStatusDeactivated {
		u.PasswordResetToken, u.PasswordResetExpiresAt = nil, nil
	}
	return nil
}

func (r *roleRows) UpdatePassword(id uuid.UUID, passwordHash string, changedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.rows[id]
	if !ok {
		return domain.ErrUserNotFound
	}
	u.PasswordHash = &passwordHash
	u.ForcePasswordChange = false
	u.PasswordResetToken, u.PasswordResetExpiresAt = nil, nil
	if u.PasswordChangedAt == nil || changedAt.After(*u.PasswordChangedAt) {
		u.PasswordChangedAt = &changedAt
	}
	return nil
}

func (r *roleRows) SetPasswordResetToken(id uuid.UUID, digest string, expiresAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.rows[id]
	if !ok {
		return domain.ErrUserNotFound
	}
	u.PasswordResetToken, u.PasswordResetExpiresAt = &digest, &expiresAt
	return nil
}

func (r *roleRows) UpdateLastLogin(uuid.UUID, time.Time) error { return nil }

// roleMail keeps the reset link of the last reset mail.
type roleMail struct {
	domain.EmailService
	mu   sync.Mutex
	link string
}

func (m *roleMail) SendTemplatedEmail(_ domain.EmailTemplate, _ string, data interface{}) error {
	if d, ok := data.(domain.EmailTemplateData); ok {
		if link, ok := d.CustomData["ResetLink"].(string); ok {
			m.mu.Lock()
			m.link = link
			m.mu.Unlock()
		}
	}
	return nil
}

// resetToken is the token the last reset link carries.
func (m *roleMail) resetToken(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	_, token, found := strings.Cut(m.link, "token=")
	require.True(t, found, "a reset mail was sent with a link")
	return token
}

const roleTestPassword = "OldPassword1!"

// roleEnv is the server under test: the admin user routes behind the auth
// and admin middlewares, the public agent registration behind the optional
// auth middleware and its member test, and the password routes, each mounted
// as cmd/server/main.go mounts it, with the users table attached as the
// record every request reads.
type roleEnv struct {
	app   *fiber.App
	jwt   *auth.JWTService
	users *roleRows
	mail  *roleMail
	org   uuid.UUID
}

func newRoleEnv(t *testing.T) *roleEnv {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret-key-for-unit-tests-32")
	env := &roleEnv{jwt: auth.NewJWTService(), users: &roleRows{}, mail: &roleMail{}, org: uuid.New()}
	env.jwt.SetSessionStateReader(env.users)

	audit := application.NewAuditService(&familyAuditRepo{})
	authSvc := application.NewAuthService(env.users, pwChangeOrgRepo{}, nil, nil, nil, nil)
	// A password change hashes at the least cost, so it answers within the
	// test client's time under -race too.
	hasher, err := auth.NewPasswordHasherWithCost(bcrypt.MinCost)
	require.NoError(t, err)
	authSvc.SetPasswordHasher(hasher)
	adminSvc := application.NewAdminService(env.users, nil)
	registration := application.NewRegistrationService(nil, env.users, nil, audit, env.mail)
	admin := NewAdminHandler(authSvc, adminSvc, nil, nil, audit, nil, registration, nil, env.users)
	authHandler := NewAuthHandler(authSvc, env.jwt, pwChangeOrgRepo{}, nil, nil)
	public := &PublicRegistrationHandler{registrationService: registration, authService: authSvc, jwtService: env.jwt}

	env.app = fiber.New()
	pub := env.app.Group("/api/v1/public")
	pub.Use(middleware.OptionalAuthMiddleware(env.jwt))
	pub.Post("/agents/register", middleware.MemberUnlessAnonymousMiddleware(), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusCreated)
	})
	pub.Post("/forgot-password", public.ForgotPassword)
	pub.Post("/reset-password", public.ResetPassword)

	authProtected := env.app.Group("/api/v1/auth")
	authProtected.Use(middleware.AuthMiddleware(env.jwt))
	authProtected.Post("/change-password", authHandler.ChangePassword)

	adminRoutes := env.app.Group("/api/v1/admin")
	adminRoutes.Use(middleware.AuthMiddleware(env.jwt))
	adminRoutes.Use(middleware.AdminMiddleware())
	// The read stands in for any admin route: the two middlewares answer it.
	adminRoutes.Get("/users", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
	adminRoutes.Put("/users/:id/role", admin.UpdateUserRole)
	adminRoutes.Post("/users/:id/deactivate", admin.DeactivateUser)
	adminRoutes.Post("/users/:id/activate", admin.ActivateUser)
	return env
}

// user adds an active user of the organization with the role, created at
// the given age, so the oldest admin is the one the test means it to be.
func (e *roleEnv) user(t *testing.T, role domain.UserRole, age time.Duration) *domain.User {
	t.Helper()
	hashed, err := bcrypt.GenerateFromPassword([]byte(roleTestPassword), bcrypt.MinCost)
	require.NoError(t, err)
	hash := string(hashed)
	id := uuid.New()
	return e.users.add(&domain.User{
		ID:             id,
		OrganizationID: e.org,
		Email:          string(role) + "-" + id.String()[:8] + "@example.com",
		Name:           "Role Test",
		Role:           role,
		Provider:       "local",
		Status:         domain.UserStatusActive,
		PasswordHash:   &hash,
		CreatedAt:      time.Now().Add(-age),
	})
}

// token mints a login access token for the user with the role the row holds
// at this moment, as sign-in does.
func (e *roleEnv) token(t *testing.T, id uuid.UUID) string {
	t.Helper()
	u := e.users.row(id)
	access, _, err := e.jwt.GenerateTokenPair(u.ID.String(), u.OrganizationID.String(), u.Email, string(u.Role))
	require.NoError(t, err)
	return access
}

func (e *roleEnv) do(t *testing.T, method, path, token, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, readErr := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if readErr != nil {
			break
		}
	}
	return resp.StatusCode, sb.String()
}

// A member's token issued before the member became a viewer is held to the
// viewer role at the public agent registration, which the optional auth
// middleware feeds.
func TestPublicAgentRegistrationReadsTheRoleTheRecordHoldsNow(t *testing.T) {
	env := newRoleEnv(t)
	member := env.user(t, domain.RoleMember, time.Hour)
	token := env.token(t, member.ID)

	status, _ := env.do(t, http.MethodPost, "/api/v1/public/agents/register", token, `{}`)
	require.Equal(t, http.StatusCreated, status, "a member registers an agent")

	require.NoError(t, env.users.UpdateRole(member.ID, domain.RoleViewer))

	status, body := env.do(t, http.MethodPost, "/api/v1/public/agents/register", token, `{}`)
	assert.Equal(t, http.StatusForbidden, status, "the token issued before the demotion acts as a viewer: %s", body)
}

// An admin's token issued before the admin became a viewer is refused at an
// admin route on the next request, and cannot give its own user the admin
// role back.
func TestAdminRouteReadsTheRoleTheRecordHoldsNow(t *testing.T) {
	env := newRoleEnv(t)
	first := env.user(t, domain.RoleAdmin, 2*time.Hour)
	second := env.user(t, domain.RoleAdmin, time.Hour)
	token := env.token(t, second.ID)

	status, _ := env.do(t, http.MethodGet, "/api/v1/admin/users", token, "")
	require.Equal(t, http.StatusOK, status, "an admin reads the users")

	firstToken := env.token(t, first.ID)
	status, body := env.do(t, http.MethodPut, "/api/v1/admin/users/"+second.ID.String()+"/role", firstToken, `{"role":"viewer"}`)
	require.Equal(t, http.StatusOK, status, body)

	status, body = env.do(t, http.MethodGet, "/api/v1/admin/users", token, "")
	assert.Equal(t, http.StatusForbidden, status, "the next request of the earlier token is a viewer's: %s", body)

	status, body = env.do(t, http.MethodPut, "/api/v1/admin/users/"+second.ID.String()+"/role", token, `{"role":"admin"}`)
	assert.Equal(t, http.StatusForbidden, status, "the earlier token cannot give its own user the role back: %s", body)
	assert.Equal(t, domain.RoleViewer, env.users.row(second.ID).Role)
}

// An admin cannot change the role or the status of their own account, with
// another admin present or not.
func TestAdminCannotChangeTheirOwnRoleOrStatus(t *testing.T) {
	env := newRoleEnv(t)
	env.user(t, domain.RoleAdmin, 2*time.Hour)
	admin := env.user(t, domain.RoleAdmin, time.Hour)
	token := env.token(t, admin.ID)
	self := "/api/v1/admin/users/" + admin.ID.String()

	status, body := env.do(t, http.MethodPut, self+"/role", token, `{"role":"viewer"}`)
	assert.Equal(t, http.StatusForbidden, status, body)
	status, body = env.do(t, http.MethodPut, self+"/role", token, `{"role":"admin"}`)
	assert.Equal(t, http.StatusForbidden, status, body)
	status, body = env.do(t, http.MethodPost, self+"/deactivate", token, "")
	assert.Equal(t, http.StatusBadRequest, status, body)
	status, body = env.do(t, http.MethodPost, self+"/activate", token, "")
	assert.Equal(t, http.StatusForbidden, status, body)

	row := env.users.row(admin.ID)
	assert.Equal(t, domain.RoleAdmin, row.Role)
	assert.Equal(t, domain.UserStatusActive, row.Status)

	// The services refuse the same, for a caller that reaches them another way.
	authSvc := application.NewAuthService(env.users, pwChangeOrgRepo{}, nil, nil, nil, nil)
	_, err := authSvc.UpdateUserRole(context.Background(), admin.ID, env.org, domain.RoleViewer, admin.ID)
	assert.ErrorIs(t, err, application.ErrOwnAccount)
	adminSvc := application.NewAdminService(env.users, nil)
	assert.ErrorIs(t, adminSvc.DeactivateUser(context.Background(), admin.ID, admin.ID, env.org), application.ErrOwnAccount)
	assert.ErrorIs(t, adminSvc.SuspendUser(context.Background(), admin.ID, admin.ID, env.org), application.ErrOwnAccount)
}

// The organization's only active admin keeps the role and the active status.
// The admin routes admit only an active admin, and never on their own
// account, so the caller is a second admin whose own record stopped counting
// after the request's role was read; the write refuses then, and the route
// answers the refusal 409.
func TestOnlyActiveAdminKeepsRoleAndStatus(t *testing.T) {
	env := newRoleEnv(t)
	only := env.user(t, domain.RoleAdmin, 2*time.Hour)
	other := env.user(t, domain.RoleAdmin, time.Hour)
	env.users.mu.Lock()
	env.users.rows[other.ID].Status = domain.UserStatusSuspended
	env.users.mu.Unlock()

	authSvc := application.NewAuthService(env.users, pwChangeOrgRepo{}, nil, nil, nil, nil)
	_, err := authSvc.UpdateUserRole(context.Background(), only.ID, env.org, domain.RoleViewer, other.ID)
	assert.ErrorIs(t, err, domain.ErrOnlyActiveAdmin)
	assert.ErrorIs(t, authSvc.DeactivateUser(context.Background(), only.ID, env.org, other.ID), domain.ErrOnlyActiveAdmin)
	adminSvc := application.NewAdminService(env.users, nil)
	assert.ErrorIs(t, adminSvc.SuspendUser(context.Background(), only.ID, other.ID, env.org), domain.ErrOnlyActiveAdmin)
	row := env.users.row(only.ID)
	assert.Equal(t, domain.RoleAdmin, row.Role)
	assert.Equal(t, domain.UserStatusActive, row.Status)

	assert.Equal(t, http.StatusConflict, userChangeRefusalStatus(t, domain.ErrOnlyActiveAdmin))
	assert.Equal(t, http.StatusForbidden, userChangeRefusalStatus(t, application.ErrOwnAccount))
}

// userChangeRefusalStatus is the status userChangeRefusal answers err with.
func userChangeRefusalStatus(t *testing.T, err error) int {
	t.Helper()
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		answered, answer := userChangeRefusal(c, err)
		require.True(t, answered)
		return answer
	})
	resp, testErr := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
	require.NoError(t, testErr)
	defer resp.Body.Close()
	return resp.StatusCode
}

// A deactivated user's earlier token is refused, at a route behind the auth
// middleware and at the public agent registration.
func TestDeactivatedUsersEarlierTokenIsRefused(t *testing.T) {
	env := newRoleEnv(t)
	admin := env.user(t, domain.RoleAdmin, 2*time.Hour)
	second := env.user(t, domain.RoleAdmin, time.Hour)
	token := env.token(t, second.ID)

	status, body := env.do(t, http.MethodPost, "/api/v1/admin/users/"+second.ID.String()+"/deactivate", env.token(t, admin.ID), "")
	require.Equal(t, http.StatusOK, status, body)
	require.Equal(t, domain.UserStatusDeactivated, env.users.row(second.ID).Status)

	status, body = env.do(t, http.MethodGet, "/api/v1/admin/users", token, "")
	assert.Equal(t, http.StatusUnauthorized, status, body)
	status, body = env.do(t, http.MethodPut, "/api/v1/admin/users/"+second.ID.String()+"/role", token, `{"role":"admin"}`)
	assert.Equal(t, http.StatusUnauthorized, status, body)
	// The optional middleware leaves the request without a user, and the
	// stand-in for the handler is reached as an anonymous caller reaches it.
	status, _ = env.do(t, http.MethodPost, "/api/v1/public/agents/register", token, `{}`)
	assert.Equal(t, http.StatusCreated, status, "the request carries no user and no role")
}

// A password reset link asked for before the password was changed with the
// old password sets no password after the change.
func TestPasswordChangeEndsAnOutstandingResetLink(t *testing.T) {
	env := newRoleEnv(t)
	member := env.user(t, domain.RoleMember, time.Hour)
	token := env.token(t, member.ID)

	status, body := env.do(t, http.MethodPost, "/api/v1/public/forgot-password", "", `{"email":"`+member.Email+`"}`)
	require.Equal(t, http.StatusOK, status, body)
	link := env.mail.resetToken(t)
	require.NotNil(t, env.users.row(member.ID).PasswordResetToken, "the link is outstanding")

	status, body = env.do(t, http.MethodPost, "/api/v1/auth/change-password", token,
		`{"currentPassword":"`+roleTestPassword+`","newPassword":"NewPassword2!"}`)
	require.Equal(t, http.StatusOK, status, body)
	changed := env.users.row(member.ID)
	assert.Nil(t, changed.PasswordResetToken, "the change clears the link")
	assert.Nil(t, changed.PasswordResetExpiresAt)

	status, body = env.do(t, http.MethodPost, "/api/v1/public/reset-password", "",
		`{"resetToken":"`+link+`","newPassword":"ThirdPassword3!","confirmPassword":"ThirdPassword3!"}`)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, strings.ToLower(body), "invalid or expired")
	assert.Equal(t, *changed.PasswordHash, *env.users.row(member.ID).PasswordHash, "the link set no password")
}

// A password reset link asked for before the account was deactivated sets no
// password after the deactivation.
func TestDeactivationEndsAnOutstandingResetLink(t *testing.T) {
	env := newRoleEnv(t)
	admin := env.user(t, domain.RoleAdmin, 2*time.Hour)
	member := env.user(t, domain.RoleMember, time.Hour)
	before := *env.users.row(member.ID).PasswordHash

	status, body := env.do(t, http.MethodPost, "/api/v1/public/forgot-password", "", `{"email":"`+member.Email+`"}`)
	require.Equal(t, http.StatusOK, status, body)
	link := env.mail.resetToken(t)
	require.NotNil(t, env.users.row(member.ID).PasswordResetToken, "the link is outstanding")

	status, body = env.do(t, http.MethodPost, "/api/v1/admin/users/"+member.ID.String()+"/deactivate", env.token(t, admin.ID), "")
	require.Equal(t, http.StatusOK, status, body)
	deactivated := env.users.row(member.ID)
	assert.Nil(t, deactivated.PasswordResetToken, "the deactivation clears the link")
	assert.Nil(t, deactivated.PasswordResetExpiresAt)

	status, body = env.do(t, http.MethodPost, "/api/v1/public/reset-password", "",
		`{"resetToken":"`+link+`","newPassword":"ThirdPassword3!","confirmPassword":"ThirdPassword3!"}`)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, strings.ToLower(body), "invalid or expired")
	assert.Equal(t, before, *env.users.row(member.ID).PasswordHash, "the link set no password")
}

// A role change that lands between another caller's read of the row and
// that caller's write stays: no write puts the role of the earlier copy
// back. Each caller that reads the row and writes it is tried: a password
// change, a reset request, a deactivation's status write and an activation.
func TestAWriteFromAnEarlierCopyDoesNotPutTheRoleBack(t *testing.T) {
	ctx := context.Background()
	for name, write := range map[string]func(t *testing.T, env *roleEnv, between func(), target *domain.User){
		"password change": func(t *testing.T, env *roleEnv, between func(), target *domain.User) {
			svc := application.NewAuthService(&readThenChange{roleRows: env.users, afterRead: between}, pwChangeOrgRepo{}, nil, nil, nil, nil)
			require.NoError(t, svc.ChangePassword(ctx, target.ID, roleTestPassword, "NewPassword2!"))
		},
		"reset request": func(t *testing.T, env *roleEnv, between func(), target *domain.User) {
			svc := application.NewRegistrationService(nil, &readThenChange{roleRows: env.users, afterRead: between}, nil,
				application.NewAuditService(&familyAuditRepo{}), env.mail)
			require.NoError(t, svc.RequestPasswordReset(ctx, target.Email))
		},
		"activation": func(t *testing.T, env *roleEnv, between func(), target *domain.User) {
			env.users.mu.Lock()
			env.users.rows[target.ID].Status = domain.UserStatusSuspended
			env.users.mu.Unlock()
			svc := application.NewAdminService(&readThenChange{roleRows: env.users, afterRead: between}, nil)
			require.NoError(t, svc.ActivateUser(ctx, target.ID, uuid.New(), env.org))
		},
		"deactivation": func(t *testing.T, env *roleEnv, between func(), target *domain.User) {
			svc := application.NewAuthService(&readThenChange{roleRows: env.users, afterRead: between}, pwChangeOrgRepo{}, nil, nil, nil, nil)
			require.NoError(t, svc.DeactivateUser(ctx, target.ID, env.org, uuid.New()))
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := newRoleEnv(t)
			env.user(t, domain.RoleAdmin, 3*time.Hour)
			target := env.user(t, domain.RoleAdmin, time.Hour)
			changed := false
			write(t, env, func() {
				if !changed {
					changed = true
					require.NoError(t, env.users.UpdateRole(target.ID, domain.RoleViewer))
				}
			}, target)
			require.True(t, changed, "the role changed between the read and the write")
			assert.Equal(t, domain.RoleViewer, env.users.row(target.ID).Role, "the earlier copy's role is not written back")
		})
	}
}

// readThenChange runs afterRead once a caller has read a row and before the
// caller writes, the window a role change by someone else lands in.
type readThenChange struct {
	*roleRows
	afterRead func()
}

func (r *readThenChange) GetByID(id uuid.UUID) (*domain.User, error) {
	u, err := r.roleRows.GetByID(id)
	r.afterRead()
	return u, err
}

func (r *readThenChange) GetByEmail(email string) (*domain.User, error) {
	u, err := r.roleRows.GetByEmail(email)
	r.afterRead()
	return u, err
}
