package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the three registration request routes of the admin group on
// the real RegistrationService. Only the storage is a double: it keeps the
// rows in memory and applies the reviewer's scope the way the repository's
// queries do, so a row outside the scope is never handed to the service.
//
// What they hold: a registration request with no organization is listed,
// approved and rejected by a platform admin, and by an organization admin only
// while one organization of the server holds a user. On a server where two do,
// the admin of each lists none of it and gets 404 on approve and on reject.

const reviewScopePlatformAdmin = "ops@example.com"

// reviewScopeRequests is the storage double.
type reviewScopeRequests struct {
	application.RegistrationRepository
	rows                   map[uuid.UUID]*domain.UserRegistrationRequest
	organizationsWithUsers int
}

func reviewScopeHolds(scope domain.RegistrationReviewScope, req *domain.UserRegistrationRequest) bool {
	if req.OrganizationID == nil {
		return scope.IncludeUnassigned
	}
	return *req.OrganizationID == scope.OrganizationID
}

func (r *reviewScopeRequests) add(orgID *uuid.UUID, email string) uuid.UUID {
	hash := "not-a-real-password-hash"
	req := &domain.UserRegistrationRequest{
		ID:             uuid.New(),
		Email:          email,
		FirstName:      "Request",
		LastName:       "Filer",
		OrganizationID: orgID,
		PasswordHash:   &hash,
		Status:         domain.RegistrationStatusPending,
	}
	r.rows[req.ID] = req
	return req.ID
}

func (r *reviewScopeRequests) GetRegistrationRequestInScope(_ context.Context, id uuid.UUID, scope domain.RegistrationReviewScope) (*domain.UserRegistrationRequest, error) {
	req, ok := r.rows[id]
	if !ok || !reviewScopeHolds(scope, req) {
		return nil, nil
	}
	held := *req
	return &held, nil
}

func (r *reviewScopeRequests) ListPendingRegistrationRequests(_ context.Context, scope domain.RegistrationReviewScope, _, _ int) ([]*domain.UserRegistrationRequest, int, error) {
	listed := make([]*domain.UserRegistrationRequest, 0)
	for _, req := range r.rows {
		if req.IsPending() && reviewScopeHolds(scope, req) {
			held := *req
			listed = append(listed, &held)
		}
	}
	return listed, len(listed), nil
}

func (r *reviewScopeRequests) DecideRegistrationRequestInScope(_ context.Context, decided *domain.UserRegistrationRequest, scope domain.RegistrationReviewScope) (bool, error) {
	req, ok := r.rows[decided.ID]
	if !ok || !req.IsPending() || !reviewScopeHolds(scope, req) {
		return false, nil
	}
	req.Status = decided.Status
	req.ReviewedBy = decided.ReviewedBy
	return true, nil
}

func (r *reviewScopeRequests) CountOrganizationsWithUsers(context.Context) (int, error) {
	return r.organizationsWithUsers, nil
}

// reviewScopeUsers records the users an approval creates.
type reviewScopeUsers struct {
	domain.UserRepository
	created []*domain.User
}

func (r *reviewScopeUsers) GetByOrganization(uuid.UUID) ([]*domain.User, error) {
	return []*domain.User{{ID: uuid.New()}}, nil
}

func (r *reviewScopeUsers) GetByEmail(string) (*domain.User, error) {
	return nil, errors.New("user not found")
}

func (r *reviewScopeUsers) Create(user *domain.User) error {
	r.created = append(r.created, user)
	return nil
}

type reviewScopeCaller struct {
	orgID uuid.UUID
	email string
	// madeAnotherWay: the caller's account was not made by the start seed or
	// by aim-bootstrap.
	madeAnotherWay bool
}

type reviewScopeFixture struct {
	requests *reviewScopeRequests
	users    *reviewScopeUsers
	handler  *AdminHandler
}

func newReviewScopeFixture(t *testing.T, organizationsWithUsers int, platformAdmins string) *reviewScopeFixture {
	t.Helper()
	t.Setenv("AIM_PLATFORM_ADMINS", platformAdmins)

	f := &reviewScopeFixture{
		requests: &reviewScopeRequests{
			rows:                   map[uuid.UUID]*domain.UserRegistrationRequest{},
			organizationsWithUsers: organizationsWithUsers,
		},
		users: &reviewScopeUsers{},
	}
	service := application.NewRegistrationService(
		f.requests, f.users, nil,
		application.NewAuditService(&cardReplaceAuditSink{}), nil,
	)
	f.handler = NewAdminHandlerWithInterfaces(&MockAuthServiceImpl{}, nil, nil, nil, &MockAuditServiceImpl{}, nil, service, nil, nil)
	return f
}

// call sends one request as the caller, an administrator signed in with its
// own session, and returns the status and the body.
func (f *reviewScopeFixture) call(t *testing.T, caller reviewScopeCaller, method, path string) (int, string) {
	t.Helper()
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", caller.orgID)
		c.Locals("user_id", uuid.New())
		c.Locals("role", string(domain.RoleAdmin))
		c.Locals("email", caller.email)
		c.Locals(middleware.OperatorCreatedLocal, !caller.madeAnotherWay)
		return c.Next()
	})
	app.Get("/admin/users", f.handler.ListUsers)
	app.Get("/admin/registration-requests", f.handler.ListRegistrationRequests)
	app.Post("/admin/registration-requests/:id/approve", f.handler.ApproveRegistrationRequest)
	app.Post("/admin/registration-requests/:id/reject", f.handler.RejectRegistrationRequest)

	var req = httptest.NewRequest(method, path, nil)
	if strings.HasSuffix(path, "/reject") {
		req = httptest.NewRequest(method, path, strings.NewReader(`{"reason":"not expected"}`))
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// listed returns the ids GET /admin/registration-requests answers the caller,
// and holds that GET /admin/users names the same pending requests.
func (f *reviewScopeFixture) listed(t *testing.T, caller reviewScopeCaller) []string {
	t.Helper()
	status, body := f.call(t, caller, "GET", "/admin/registration-requests")
	require.Equal(t, fiber.StatusOK, status, body)
	var answer struct {
		Requests []struct {
			ID string `json:"id"`
		} `json:"requests"`
		Total int `json:"total"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &answer))
	ids := make([]string, 0, len(answer.Requests))
	for _, r := range answer.Requests {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, len(ids), answer.Total, "total counts the rows the caller may see and no others")

	status, usersBody := f.call(t, caller, "GET", "/admin/users")
	require.Equal(t, fiber.StatusOK, status, usersBody)
	for id := range f.requests.rows {
		assert.Equal(t, strings.Contains(body, id.String()), strings.Contains(usersBody, id.String()),
			"GET /admin/users names request %s exactly when the request list does", id)
	}
	return ids
}

func TestRegistrationRequests_TwoOrganizations_UnassignedRequestIsAPlatformAdminsOnly(t *testing.T) {
	f := newReviewScopeFixture(t, 2, reviewScopePlatformAdmin)
	orgA, orgB := uuid.New(), uuid.New()
	adminA := reviewScopeCaller{orgID: orgA, email: "admin@a.example"}
	adminB := reviewScopeCaller{orgID: orgB, email: "admin@b.example"}
	platformAdmin := reviewScopeCaller{orgID: orgA, email: reviewScopePlatformAdmin}

	unassigned := f.requests.add(nil, "first@example.com")
	alsoUnassigned := f.requests.add(nil, "second@example.com")

	for name, caller := range map[string]reviewScopeCaller{"admin of organization A": adminA, "admin of organization B": adminB} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, f.listed(t, caller), "an organization admin lists no request with no organization")

			for _, action := range []string{"approve", "reject"} {
				status, body := f.call(t, caller, "POST", "/admin/registration-requests/"+unassigned.String()+"/"+action)
				assert.Equal(t, fiber.StatusNotFound, status, "%s: %s", action, body)
				assert.JSONEq(t, `{"error":"not found"}`, body, action)
			}
			assert.True(t, f.requests.rows[unassigned].IsPending(), "the request is still pending")
			assert.Empty(t, f.users.created, "no user is created")
		})
	}

	t.Run("platform admin", func(t *testing.T) {
		assert.ElementsMatch(t, []string{unassigned.String(), alsoUnassigned.String()}, f.listed(t, platformAdmin))

		status, body := f.call(t, platformAdmin, "POST", "/admin/registration-requests/"+unassigned.String()+"/approve")
		require.Equal(t, fiber.StatusOK, status, body)
		assert.True(t, f.requests.rows[unassigned].IsApproved())
		require.Len(t, f.users.created, 1)
		assert.Equal(t, orgA, f.users.created[0].OrganizationID, "the user joins the organization of the admin who approved")

		status, body = f.call(t, platformAdmin, "POST", "/admin/registration-requests/"+alsoUnassigned.String()+"/reject")
		require.Equal(t, fiber.StatusOK, status, body)
		assert.True(t, f.requests.rows[alsoUnassigned].IsRejected())
	})
}

func TestRegistrationRequests_TwoOrganizations_ARequestOfOneIsNotTheOthers(t *testing.T) {
	f := newReviewScopeFixture(t, 2, reviewScopePlatformAdmin)
	orgA, orgB := uuid.New(), uuid.New()
	adminA := reviewScopeCaller{orgID: orgA, email: "admin@a.example"}
	adminB := reviewScopeCaller{orgID: orgB, email: "admin@b.example"}
	// A platform admin is an admin of one organization. The list it passes
	// opens the requests with no organization, not another organization's.
	platformAdminOfB := reviewScopeCaller{orgID: orgB, email: reviewScopePlatformAdmin}

	ofA := f.requests.add(&orgA, "joiner@a.example")

	for name, caller := range map[string]reviewScopeCaller{"admin of organization B": adminB, "platform admin in organization B": platformAdminOfB} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, f.listed(t, caller))
			for _, action := range []string{"approve", "reject"} {
				status, body := f.call(t, caller, "POST", "/admin/registration-requests/"+ofA.String()+"/"+action)
				assert.Equal(t, fiber.StatusNotFound, status, "%s: %s", action, body)
				assert.JSONEq(t, `{"error":"not found"}`, body, action)
			}
			assert.True(t, f.requests.rows[ofA].IsPending())
		})
	}

	assert.Equal(t, []string{ofA.String()}, f.listed(t, adminA))
	status, body := f.call(t, adminA, "POST", "/admin/registration-requests/"+ofA.String()+"/approve")
	require.Equal(t, fiber.StatusOK, status, body)
	assert.True(t, f.requests.rows[ofA].IsApproved())
}

// A server where one organization holds a user: its admin is the operator's
// own and is on no list, and still lists and decides the requests with no
// organization.
func TestRegistrationRequests_SingleOrganization_ItsAdminDecidesUnassignedRequests(t *testing.T) {
	f := newReviewScopeFixture(t, 1, "")
	admin := reviewScopeCaller{orgID: uuid.New(), email: "admin@opena2a.org"}

	toApprove := f.requests.add(nil, "first@example.com")
	toReject := f.requests.add(nil, "second@example.com")

	assert.ElementsMatch(t, []string{toApprove.String(), toReject.String()}, f.listed(t, admin))

	status, body := f.call(t, admin, "POST", "/admin/registration-requests/"+toApprove.String()+"/approve")
	require.Equal(t, fiber.StatusOK, status, body)
	assert.True(t, f.requests.rows[toApprove].IsApproved())
	require.Len(t, f.users.created, 1)
	assert.Equal(t, admin.orgID, f.users.created[0].OrganizationID)

	status, body = f.call(t, admin, "POST", "/admin/registration-requests/"+toReject.String()+"/reject")
	require.Equal(t, fiber.StatusOK, status, body)
	assert.True(t, f.requests.rows[toReject].IsRejected())

	// The same server once a second organization holds a user: the admin
	// lists and decides the requests with no organization no longer.
	later := f.requests.add(nil, "third@example.com")
	f.requests.organizationsWithUsers = 2
	assert.Empty(t, f.listed(t, admin))
	status, body = f.call(t, admin, "POST", "/admin/registration-requests/"+later.String()+"/approve")
	assert.Equal(t, fiber.StatusNotFound, status, body)
	assert.True(t, f.requests.rows[later].IsPending())
}

// The platform-admin test needs the admin role as well as a listed address.
// The admin group admits only admins; this holds the handler to the same test
// should it ever be mounted elsewhere.
// An admin whose address is on the list, and whose account neither the start
// seed nor aim-bootstrap made, is no platform admin: with two organizations a
// request with no organization is not found for it.
func TestRegistrationRequests_AListedAdminWhoseAccountWasMadeAnotherWayIsNoPlatformAdmin(t *testing.T) {
	f := newReviewScopeFixture(t, 2, reviewScopePlatformAdmin)
	unassigned := f.requests.add(nil, "first@example.com")
	caller := reviewScopeCaller{orgID: uuid.New(), email: reviewScopePlatformAdmin, madeAnotherWay: true}

	status, _ := f.call(t, caller, "POST", "/admin/registration-requests/"+unassigned.String()+"/approve")
	assert.Equal(t, fiber.StatusNotFound, status)
	assert.True(t, f.requests.rows[unassigned].IsPending())
	assert.Empty(t, f.users.created, "no user is written")

	// The same caller with an account one of the two made is a platform
	// admin, and its approval creates a viewer.
	caller.madeAnotherWay = false
	status, _ = f.call(t, caller, "POST", "/admin/registration-requests/"+unassigned.String()+"/approve")
	assert.Equal(t, fiber.StatusOK, status)
	if assert.Len(t, f.users.created, 1) {
		assert.Equal(t, domain.RoleViewer, f.users.created[0].Role)
	}
}

func TestRegistrationRequests_AnAddressOnTheListWithoutTheAdminRoleIsNoPlatformAdmin(t *testing.T) {
	f := newReviewScopeFixture(t, 2, reviewScopePlatformAdmin)
	unassigned := f.requests.add(nil, "first@example.com")

	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", uuid.New())
		c.Locals("user_id", uuid.New())
		c.Locals("role", string(domain.RoleManager))
		c.Locals("email", reviewScopePlatformAdmin)
		return c.Next()
	})
	app.Post("/admin/registration-requests/:id/approve", f.handler.ApproveRegistrationRequest)

	resp, err := app.Test(httptest.NewRequest("POST", "/admin/registration-requests/"+unassigned.String()+"/approve", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, fiber.StatusNotFound, resp.StatusCode)
	assert.True(t, f.requests.rows[unassigned].IsPending())
}
