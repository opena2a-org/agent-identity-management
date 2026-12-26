package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// An access token minted from an SDK credential reaches the routes the SDKs
// call (middleware.SDKTokenRoutes) and no other route that reads a user's
// token. These tests read the routes the SDKs call from the SDK sources
// (readSDKPathSites) and send such a token, of a user who is an admin, to the
// routes the server mounts.

// sdkCalledRoutes returns each mounted route the SDKs call, keyed as routeKey
// keys it, with the first place that calls it. A call the server registers no
// route for, or that goes to the Registry, is left out: the path parity test
// holds the lists of both.
func sdkCalledRoutes(t *testing.T) map[string]string {
	t.Helper()
	app, _ := strictCensusApp(t)
	routes := app.GetRoutes(true)
	// Each route's segments, split once and not once for every call site.
	segments := make([][]string, len(routes))
	for i, r := range routes {
		segments[i] = routeSegments(r.Path)
	}
	elsewhere := map[string]bool{}
	for _, r := range sdkRegistryPaths {
		elsewhere[r.path] = true
	}
	for _, u := range sdkPathsUnregistered {
		elsewhere[u.method+" "+u.path] = true
	}
	called := map[string]string{}
	for _, site := range readSDKPathSites(t) {
		if elsewhere[site.path] || elsewhere[site.method+" "+site.path] {
			continue
		}
		want := routeSegments(site.path)
		found := false
		for i, r := range routes {
			// The first route that matches is the one the router runs.
			if r.Method != site.method || !segmentsMatch(segments[i], want) {
				continue
			}
			key := routeKey(r.Method, r.Path)
			if _, ok := called[key]; !ok {
				called[key] = fmt.Sprintf("%s:%d", site.file, site.line)
			}
			found = true
			break
		}
		assert.True(t, found, "%s:%d calls %s %s, which no mounted route serves", site.file, site.line, site.method, site.path)
	}
	return called
}

func TestSDKTokenRoutesAreTheRoutesTheSDKsCall(t *testing.T) {
	called := sdkCalledRoutes(t)
	require.Greater(t, len(called), 50, "the SDKs call far more routes than were read; the reader is broken")

	listed := map[string]bool{}
	for _, route := range middleware.SDKTokenRoutes() {
		key := routeKey(route.Method, route.Path)
		assert.False(t, listed[key], "%s is listed twice", key)
		listed[key] = true
		assert.Contains(t, called, key, "%s is in the SDK token route table and no SDK calls it: remove it", key)
		assert.False(t, strings.HasPrefix(route.Path, "/api/v1/admin") || strings.HasPrefix(route.Path, "/api/v1/compliance"),
			"%s is an administrator route", key)
	}
	var missing []string
	for key, where := range called {
		if !listed[key] {
			missing = append(missing, key+" ("+where+")")
		}
	}
	sort.Strings(missing)
	assert.Empty(t, missing, "routes the SDKs call that an SDK token does not reach:\n%s", strings.Join(missing, "\n"))
}

// sdkTokenOf mints an access token as the refresh route does for a downloaded
// SDK's refresh token.
func (f *roleGateFixture) sdkTokenOf(t *testing.T, role domain.UserRole) string {
	t.Helper()
	refresh, err := f.jwt.GenerateSDKRefreshToken(uuid.NewString(), f.org.String(), string(role)+"@example.com", string(role))
	require.NoError(t, err)
	access, _, err := f.jwt.RefreshTokenPair(refresh, string(role)+"@example.com", string(role))
	require.NoError(t, err)
	return access
}

// sendBearer sends one request with token to the mounted route.
func (f *roleGateFixture) sendBearer(t *testing.T, method, path, token string) (int, string) {
	t.Helper()
	f.mock.ExpectQuery(`FROM api_keys`).WillReturnError(sql.ErrNoRows)
	return f.do(t, method, concreteRoutePath(path), `{}`, map[string]string{"Authorization": "Bearer " + token})
}

// mountedRoutes returns each GET, POST, PUT, PATCH and DELETE route the
// fixture's server mounts under /api/v1, once.
func (f *roleGateFixture) mountedRoutes() []fiber.Route {
	var out []fiber.Route
	seen := map[string]bool{}
	for _, route := range f.app.GetRoutes(true) {
		switch route.Method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			continue
		}
		key := routeKey(route.Method, route.Path)
		if seen[key] || !strings.HasPrefix(route.Path, "/api/v1/") {
			continue
		}
		seen[key] = true
		out = append(out, route)
	}
	return out
}

func refusedToSDKToken(status int, body string) bool {
	return strings.Contains(body, middleware.SDKTokenRefusalMessage) ||
		(status == fiber.StatusUnauthorized && strings.Contains(body, middleware.CredentialRefusalMessage))
}

// Every route whose role gate asks for an admin, as the gate itself says when a
// member calls it, refuses an SDK token of an admin, and passes the same user's
// sign-in token on to its handler.
func TestAdministratorRoutesRefuseAnSDKToken(t *testing.T) {
	f := newRoleGateFixture(t, nil)
	admin := 0
	for _, route := range f.mountedRoutes() {
		key := routeKey(route.Method, route.Path)
		status, body := f.sendAs(t, route.Method, concreteRoutePath(route.Path), `{}`, domain.RoleMember)
		isAdmin := status == fiber.StatusForbidden && strings.Contains(strings.ToLower(body), "admin access required") && !strings.Contains(body, managerRefusal)
		underAdmin := strings.HasPrefix(route.Path, "/api/v1/admin/") || strings.HasPrefix(route.Path, "/api/v1/compliance/")
		assert.False(t, underAdmin && !isAdmin, "%s answers a member %d %s", key, status, body)
		if !isAdmin {
			continue
		}
		admin++

		status, body = f.sendBearer(t, route.Method, route.Path, f.sdkTokenOf(t, domain.RoleAdmin))
		assert.Contains(t, []int{fiber.StatusUnauthorized, fiber.StatusForbidden}, status, "%s: %s", key, body)
		assert.True(t, refusedToSDKToken(status, body), "%s answers an SDK token %d %s", key, status, body)

		if strings.HasPrefix(route.Path, "/api/v1/platform-admin/") {
			continue // its list of platform administrators refuses this admin too
		}
		status, body = f.sendAs(t, route.Method, concreteRoutePath(route.Path), `{}`, domain.RoleAdmin)
		assert.False(t, status == fiber.StatusForbidden || refusedToSDKToken(status, body), "%s answers an admin's sign-in %d %s", key, status, body)
	}
	assert.Greater(t, admin, 50, "the walk found too few administrator routes")
	t.Logf("%d administrator routes", admin)
}

// Every mounted route that asks for a user's token answers an SDK token as it
// answers the user's sign-in token when it is in the SDK token route table, and
// refuses it when it is not.
func TestSDKTokenReachesExactlyItsRoutes(t *testing.T) {
	f := newRoleGateFixture(t, nil)
	listed := map[string]bool{}
	for _, route := range middleware.SDKTokenRoutes() {
		listed[routeKey(route.Method, route.Path)] = true
	}
	reached, refused := 0, 0
	for _, route := range f.mountedRoutes() {
		key := routeKey(route.Method, route.Path)
		status, body := f.sendBearer(t, route.Method, route.Path, f.sdkTokenOf(t, domain.RoleAdmin))
		if listed[key] {
			reached++
			assert.False(t, refusedToSDKToken(status, body), "%s is a route the SDKs call and answers an SDK token %d %s", key, status, body)
			signedIn, signedInBody := f.sendAs(t, route.Method, concreteRoutePath(route.Path), `{}`, domain.RoleAdmin)
			assert.Equal(t, signedIn, status, "%s answers a sign-in token %d %s and an SDK token %d %s", key, signedIn, signedInBody, status, body)
			continue
		}
		_, anonymous := f.do(t, route.Method, concreteRoutePath(route.Path), `{}`, nil)
		if !strings.Contains(anonymous, "No authentication token provided") {
			continue // the route reads no user token
		}
		refused++
		assert.True(t, refusedToSDKToken(status, body), "%s is not a route the SDKs call and answers an SDK token %d %s", key, status, body)
	}
	assert.Equal(t, len(listed), reached, "every route of the table is mounted")
	assert.Greater(t, refused, 100, "the walk found too few routes that ask for a user's token")
	t.Logf("%d routes answer an SDK token, %d refuse it", reached, refused)
}
