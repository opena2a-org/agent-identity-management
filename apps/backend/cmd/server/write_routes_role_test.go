package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// Every route the server registers with POST, PUT, PATCH or DELETE either
// carries a role requirement of manager or above, or is named in
// testdata/write_routes_without_role.txt with one word for why no such role
// is asked. A write route added with neither fails TestWriteRoutesNameARole,
// so a route that changes an organization is gated when it is written or its
// author writes down that it is not.
//
// The forms of a role requirement this test reads are the two the server
// uses, a role middleware on the route's own registration and a role
// middleware on the group the route sits in. It reads both the same way, by
// what they do: the routes are the ones mountAPIRoutes registers, walked as
// TestNoWriteRouteIsReachedByAViewerUnlessListed walks them (the same
// fixture, app.GetRoutes and a stand-in for the last handler), and each is
// sent a member's token and an admin's. A route carries a role requirement
// when the server's own middleware refuses the member 403 and lets the admin
// through to the stand-in, or refuses both with the platform admin gate's
// message, which is a requirement above admin.
//
// The third form, a role check the handler makes itself, is NOT read: the
// handler is behind the stand-in. No write route relies on one today (the two
// handler checks there are, for turning hybrid mode on, depend on the body).
// A route that comes to rely on one goes into the list as unreviewed until
// the check is moved onto the route.
//
// A route held to member or above only (MemberMiddleware and its kin) is not
// in state one: a member is the role the alert channel and webhook writes
// admitted before they were moved to manager. Such a route is listed.

// writeRoutesListFile is the list, beside this test.
const writeRoutesListFile = "testdata/write_routes_without_role.txt"

// The words a list entry gives for why its route asks no role.
const (
	writeRoutePublic     = "public"     // reached before sign-in
	writeRouteAgent      = "agent"      // called with an agent's or an SDK's credential, not a person's session
	writeRouteSelf       = "self"       // changes only the caller's own record
	writeRouteUnreviewed = "unreviewed" // nobody has yet said why a member, or anyone, may call it
)

var writeRouteWords = map[string]bool{
	writeRoutePublic: true, writeRouteAgent: true, writeRouteSelf: true, writeRouteUnreviewed: true,
}

// writeRoute is one registered route that writes, as the reader found it.
type writeRoute struct {
	Method, Path string
	// RoleRequired is true when the route asks for manager or above.
	RoleRequired bool
}

// listedWriteRoute is one entry of the list.
type listedWriteRoute struct {
	Method, Path, Why string
}

// checkWriteRoutes is the deciding step: it holds each route to exactly one
// of the two states and each list entry to a route that is registered and
// ungated, and returns one report for each that is in neither or in both.
// No report means the table and the list agree.
func checkWriteRoutes(routes []writeRoute, list []listedWriteRoute) []string {
	var reports []string
	listed := map[string]bool{}
	for _, entry := range list {
		name := entry.Method + " " + entry.Path
		if listed[name] {
			reports = append(reports, fmt.Sprintf("listed twice: %s", name))
		}
		listed[name] = true
		if !writeRouteWords[entry.Why] {
			reports = append(reports, fmt.Sprintf("unknown word %q for %s: the words are public, agent, self and unreviewed", entry.Why, name))
		}
	}

	registered := map[string]bool{}
	for _, route := range routes {
		name := route.Method + " " + route.Path
		registered[name] = true
		switch {
		case route.RoleRequired && listed[name]:
			reports = append(reports, fmt.Sprintf("listed but gated: %s now carries a role requirement; delete it from the list", name))
		case !route.RoleRequired && !listed[name]:
			reports = append(reports, fmt.Sprintf("ungated and not listed: %s asks for no role of manager or above; "+
				"put middleware.ManagerMiddleware() on the route, or add it to the list with its word", name))
		}
	}
	for _, entry := range list {
		if name := entry.Method + " " + entry.Path; !registered[name] {
			reports = append(reports, fmt.Sprintf("listed but not registered: the server no longer registers %s; delete it from the list", name))
		}
	}
	sort.Strings(reports)
	return reports
}

// readWriteRoutesList reads the list: one "METHOD /path word" to a line, with
// blank lines and lines that start with # left out.
func readWriteRoutesList(t *testing.T) []listedWriteRoute {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash(writeRoutesListFile))
	require.NoError(t, err)
	var list []listedWriteRoute
	for n, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		require.Len(t, fields, 3, "%s:%d: want METHOD /path word, got %q", writeRoutesListFile, n+1, line)
		list = append(list, listedWriteRoute{Method: fields[0], Path: fields[1], Why: fields[2]})
	}
	return list
}

// writeRouteReached is what the stand-in for every write route's handler
// answers in readWriteRoutes.
const writeRouteReached = fiber.StatusTeapot

// readWriteRoutes reads every POST, PUT, PATCH and DELETE route the server
// registers and whether each asks for manager or above.
func readWriteRoutes(t *testing.T) []writeRoute {
	t.Helper()
	f := newRoleGateFixture(t, nil)
	reached := func(c fiber.Ctx) error { return c.SendStatus(writeRouteReached) }

	writes := map[string]bool{fiber.MethodPost: true, fiber.MethodPut: true, fiber.MethodPatch: true, fiber.MethodDelete: true}
	var routes []writeRoute
	seen := map[string]bool{}
	for _, route := range f.app.GetRoutes(true) {
		if !writes[route.Method] {
			continue
		}
		require.NotEmpty(t, route.Handlers, "%s %s", route.Method, route.Path)
		// The copy GetRoutes hands out shares its Handlers with the router;
		// the control below fails if that changes.
		own := len(route.Handlers) - 1
		if route.Method == fiber.MethodPost && route.Path == "/api/v1/a2a/verify" {
			// mountA2AVerifyRoute registers the POST and then every method on
			// the one path, and Fiber joins the chains: limiter, handler, 405.
			require.Len(t, route.Handlers, 3, "POST /api/v1/a2a/verify")
			own = 1
		}
		route.Handlers[own] = reached
		if name := route.Method + " " + route.Path; !seen[name] {
			seen[name] = true
			routes = append(routes, writeRoute{Method: route.Method, Path: route.Path})
		}
	}

	// Control: DELETE /agents/:id is held to manager on its own line. Behind
	// the gate the stand-in answers, so a 403 is the middleware's.
	const control = "/api/v1/agents/" + concreteSDKAPIPathID
	status, body := f.sendAs(t, fiber.MethodDelete, control, `{}`, domain.RoleAdmin)
	require.Equal(t, writeRouteReached, status, "an admin must reach the stand-in for DELETE /agents/:id; body: %s", body)
	status, _ = f.sendAs(t, fiber.MethodDelete, control, `{}`, domain.RoleMember)
	require.Equal(t, fiber.StatusForbidden, status, "a member must be refused DELETE /agents/:id")

	for i := range routes {
		route := &routes[i]
		name := route.Method + " " + route.Path
		target := concreteRoutePath(route.Path)
		member, _ := f.sendAs(t, route.Method, target, `{}`, domain.RoleMember)
		admin, adminBody := f.sendAs(t, route.Method, target, `{}`, domain.RoleAdmin)
		for role, status := range map[domain.UserRole]int{domain.RoleMember: member, domain.RoleAdmin: admin} {
			switch status {
			case writeRouteReached, fiber.StatusUnauthorized, fiber.StatusForbidden:
			default:
				t.Errorf("%s answered a %s %d: neither a refusal nor the stand-in, so the reader cannot tell", name, role, status)
			}
		}
		switch {
		case member != fiber.StatusForbidden:
			// The member reached the route, or the group takes no user token
			// at all (401): no role is what kept anyone out.
		case admin == writeRouteReached:
			route.RoleRequired = true
		case admin == fiber.StatusForbidden && strings.Contains(adminBody, middleware.PlatformAdminRequiredMessage):
			route.RoleRequired = true
		}
	}
	return routes
}

// alertDeliveryWritesHeldToManager are the nine alert channel and webhook writes that
// were moved from member to manager. The reader must see that gate.
var alertDeliveryWritesHeldToManager = []string{
	"POST /api/v1/webhooks/",
	"PUT /api/v1/webhooks/:id",
	"DELETE /api/v1/webhooks/:id",
	"POST /api/v1/webhooks/:id/rotate-secret",
	"POST /api/v1/webhooks/:id/test",
	"POST /api/v1/alert-channels/",
	"PUT /api/v1/alert-channels/:id",
	"DELETE /api/v1/alert-channels/:id",
	"POST /api/v1/alert-channels/:id/test",
}

// TestWriteRoutesNameARole holds every write route the server registers to a
// role requirement or to an entry of the list, and the list to the routes.
func TestWriteRoutesNameARole(t *testing.T) {
	routes := readWriteRoutes(t)
	list := readWriteRoutesList(t)

	gated := map[string]bool{}
	registered := map[string]bool{}
	for _, route := range routes {
		registered[route.Method+" "+route.Path] = true
		gated[route.Method+" "+route.Path] = route.RoleRequired
	}
	listed := map[string]bool{}
	unreviewed := 0
	for _, entry := range list {
		listed[entry.Method+" "+entry.Path] = true
		if entry.Why == writeRouteUnreviewed {
			unreviewed++
		}
	}

	// The reader is reading the right form only if it sees the manager gate
	// on the alert channel and webhook writes.
	for _, name := range alertDeliveryWritesHeldToManager {
		assert.True(t, registered[name], "the server registers %s", name)
		assert.True(t, gated[name], "%s is held to manager, and the reader must see that", name)
		assert.False(t, listed[name], "%s is gated and must not be in %s", name, writeRoutesListFile)
	}

	for _, report := range checkWriteRoutes(routes, list) {
		t.Errorf("%s (%s)", report, writeRoutesListFile)
	}

	// Zero is inconclusive: a walk that found nothing proves nothing.
	nGated := 0
	for _, route := range routes {
		if route.RoleRequired {
			nGated++
		}
	}
	assert.Greater(t, len(routes), 100, "the reader must cover the route table")
	assert.Greater(t, nGated, 30, "many write routes are held to manager or above")
	t.Logf("%d write routes: %d carry a role requirement, %d are listed, of which %d unreviewed entries",
		len(routes), nGated, len(list), unreviewed)
}

// TestWriteRoutesCheckReportsUngatedAndStale feeds checkWriteRoutes a made-up
// table and list and proves its three reports, and that it is silent when
// the two agree.
func TestWriteRoutesCheckReportsUngatedAndStale(t *testing.T) {
	routes := []writeRoute{
		{Method: "POST", Path: "/api/v1/things", RoleRequired: true},
		{Method: "DELETE", Path: "/api/v1/things/:id", RoleRequired: true},
		{Method: "POST", Path: "/api/v1/things/:id/report", RoleRequired: false},
		{Method: "PUT", Path: "/api/v1/things/:id", RoleRequired: false},
		{Method: "POST", Path: "/api/v1/sign-in", RoleRequired: false},
	}
	agreeing := []listedWriteRoute{
		{Method: "POST", Path: "/api/v1/things/:id/report", Why: writeRouteAgent},
		{Method: "PUT", Path: "/api/v1/things/:id", Why: writeRouteUnreviewed},
		{Method: "POST", Path: "/api/v1/sign-in", Why: writeRoutePublic},
	}
	assert.Empty(t, checkWriteRoutes(routes, agreeing), "a table and a list that agree yield no report")

	t.Run("an ungated write route that is not listed", func(t *testing.T) {
		reports := checkWriteRoutes(routes, agreeing[:2])
		require.Len(t, reports, 1)
		assert.Contains(t, reports[0], "ungated and not listed: POST /api/v1/sign-in ")
	})

	t.Run("a listed route that is not registered", func(t *testing.T) {
		list := append(append([]listedWriteRoute{}, agreeing...),
			listedWriteRoute{Method: "PATCH", Path: "/api/v1/gone", Why: writeRouteSelf})
		reports := checkWriteRoutes(routes, list)
		require.Len(t, reports, 1)
		assert.Contains(t, reports[0], "listed but not registered: the server no longer registers PATCH /api/v1/gone;")
	})

	t.Run("a listed route that is gated", func(t *testing.T) {
		list := append(append([]listedWriteRoute{}, agreeing...),
			listedWriteRoute{Method: "DELETE", Path: "/api/v1/things/:id", Why: writeRouteUnreviewed})
		reports := checkWriteRoutes(routes, list)
		require.Len(t, reports, 1)
		assert.Contains(t, reports[0], "listed but gated: DELETE /api/v1/things/:id ")
	})

	t.Run("the method is part of the name", func(t *testing.T) {
		// POST /things is registered and gated; a PUT on the same path is
		// another route, and one the table does not hold.
		list := []listedWriteRoute{{Method: "PUT", Path: "/api/v1/things", Why: writeRouteUnreviewed}}
		reports := checkWriteRoutes(routes[:1], list)
		require.Len(t, reports, 1)
		assert.Contains(t, reports[0], "listed but not registered: the server no longer registers PUT /api/v1/things;")
	})

	t.Run("a word that is not one of the four, and an entry given twice", func(t *testing.T) {
		list := append(append([]listedWriteRoute{}, agreeing...),
			listedWriteRoute{Method: "POST", Path: "/api/v1/sign-in", Why: "open"})
		reports := checkWriteRoutes(routes, list)
		require.Len(t, reports, 2)
		assert.Contains(t, reports[0], "listed twice: POST /api/v1/sign-in")
		assert.Contains(t, reports[1], `unknown word "open" for POST /api/v1/sign-in`)
	})
}
