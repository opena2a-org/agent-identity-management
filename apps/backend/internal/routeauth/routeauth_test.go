package routeauth

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serverDir is the server's package, from this one.
const serverDir = "../../cmd/server"

// checkRoutes holds the routes to the list: every route with no
// authentication is listed, every entry names a registered route that has
// none, and every entry gives a reason. It returns one report for each that
// fails; no report means the source and the list agree.
func checkRoutes(routes []registration, list []listedRoute) []string {
	var reports []string
	listed := map[string]bool{}
	for _, entry := range list {
		if listed[entry.Route] {
			reports = append(reports, fmt.Sprintf("listed twice: %s", entry.Route))
		}
		listed[entry.Route] = true
		if reason := strings.TrimSpace(entry.Reason); reason == "" || reason == gapWord || reason == gapWord+":" {
			reports = append(reports, fmt.Sprintf("no reason: the entry for %s must say why no caller is identified", entry.Route))
		}
	}
	registered := map[string]bool{}
	for _, route := range routes {
		name := route.Name()
		registered[name] = true
		switch {
		case route.Authenticated && listed[name]:
			reports = append(reports, fmt.Sprintf("listed but authenticated: an authentication middleware now stands before %s; delete it from the list", name))
		case !route.Authenticated && !listed[name]:
			reports = append(reports, fmt.Sprintf("unauthenticated and not listed: %s (%s) is reached with no identified caller; "+
				"register it behind an authentication middleware, or add it to the list with its reason", name, route.Where))
		}
	}
	for _, entry := range list {
		if !registered[entry.Route] {
			reports = append(reports, fmt.Sprintf("listed but not registered: the server no longer registers %s; delete it from the list", entry.Route))
		}
	}
	sort.Strings(reports)
	return reports
}

// isGap reports whether a reason names its route a gap.
func isGap(reason string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(reason), gapWord)
	return ok && (rest == "" || rest[0] == ' ' || rest[0] == ':')
}

// TestEveryRouteIsAuthenticatedOrListed holds every route the server
// registers, of every method, to an authentication middleware before its
// handler or to an entry of unauthenticatedRoutes, and the list to the
// routes.
func TestEveryRouteIsAuthenticatedOrListed(t *testing.T) {
	routes, problems, err := readRegistrations(serverDir, ".go")
	require.NoError(t, err)
	for _, problem := range problems {
		t.Errorf("a registration the reader cannot read, so its route is held by nothing: %s", problem)
	}

	// The reader is reading the source only if it sees each form the server
	// registers a route in, and sees it the right way round.
	authenticated := map[string]bool{}
	registered := map[string]bool{}
	nAuthenticated := 0
	for _, route := range routes {
		registered[route.Name()] = true
		authenticated[route.Name()] = route.Authenticated
		if route.Authenticated {
			nAuthenticated++
		}
	}
	for name, want := range map[string]bool{
		"GET /health":                                           false, // on the app
		"POST /api/v1/public/login":                             false, // a group with no authentication
		"POST /api/v1/auth/refresh":                             false, // on /auth before its authentication is mounted
		"GET /api/v1/auth/me":                                   true,  // on /auth after
		"GET /api/v1/agents/":                                   true,  // a group's Use
		"POST /api/v1/detection/agents/:id/report":              true,  // through bindAgentRoutes
		"GET /api/v1/agents/:id":                                true,  // through holdAgentRoutes
		"GET /api/v1/pam/tiers":                                 true,  // middleware from a struct of dependencies
		"POST /api/v1/onboarding/bootstrap-tokens/exchange":     false, // the same form, with none
		"POST /api/v1/sdk-api/verifications":                    false, // a bare row of the SDK table
		"GET /api/v1/sdk-api/agents/:identifier":                true,  // a grouped row of it
		"POST /api/v1/mcp-servers/:id/attest":                   true,  // authentication on the route's own line
		"GET /api/v1/mcp-servers/:id/attestations":              false, // the agent-side registration of the path
		"POST /api/v1/a2a/verify":                               false, // mounted before the /a2a group
		"POST /api/v1/a2a/tasks":                                true,  // in it
		"POST /api/v1/credentials/verify":                       true,  // a group built in a function of its own
		"GET /api/v1/verification-events/":                      true,
		"DELETE /api/v1/admin/users/:id":                        true,
		"PATCH /api/v1/api-keys/:id/disable":                    true,
		"PUT /api/v1/a2a/security/settings":                     true,
		"GET /api/v1/platform-admin/onboarding-metrics":         true,
		"POST /api/v1/onboarding/bootstrap-tokens":              true,
		"POST /api/v1/sdk-api/agents/:id/isolation-attestation": true,
	} {
		assert.True(t, registered[name], "the reader must find %s", name)
		assert.Equal(t, want, authenticated[name], "authenticated, as the reader reads %s", name)
	}
	// Zero is inconclusive: a walk that found little proves nothing.
	assert.Greater(t, len(routes), 300, "the reader must cover the route table")
	assert.Greater(t, nAuthenticated, 250, "most routes stand behind an authentication middleware")

	for _, report := range checkRoutes(routes, unauthenticatedRoutes) {
		t.Errorf("%s (listed_routes_test.go)", report)
	}

	var gaps []string
	for _, entry := range unauthenticatedRoutes {
		if isGap(entry.Reason) {
			gaps = append(gaps, entry.Route)
		}
	}
	t.Logf("%d routes: %d behind an authentication middleware, %d listed as reached without one, of which %d gaps %v",
		len(routes), nAuthenticated, len(unauthenticatedRoutes), len(gaps), gaps)
}

// TestDetectorReportsUnauthenticatedFixtureRoute proves the detector on the
// made-up registration in testdata/fixture: a route outside any
// authenticated group is reported and a route inside one is not.
func TestDetectorReportsUnauthenticatedFixtureRoute(t *testing.T) {
	routes, problems, err := readRegistrations("testdata/fixture", ".go.txt")
	require.NoError(t, err)
	require.Empty(t, problems, "the reader reads every registration of the fixture")

	authenticated := map[string]bool{}
	for _, route := range routes {
		authenticated[route.Name()] = route.Authenticated
	}
	assert.Equal(t, map[string]bool{
		"GET /health":                    false, // on the app
		"GET /api/v1/open/things":        false, // outside any authenticated group
		"GET /api/v1/things/early":       false, // before the group's authentication was mounted
		"GET /api/v1/things/":            true,  // inside the authenticated group
		"POST /api/v1/things/":           true,
		"DELETE /api/v1/things/:id":      true,  // another group variable on the authenticated prefix
		"GET /api/v1/maybe/things":       false, // only middlewares that pass an unidentified caller on
		"GET /api/v1/maybe/things/:id":   true,  // authentication on the route's own line
		"POST /api/v1/reports":           true,  // authentication from a struct of dependencies
		"POST /api/v1/reports/anonymous": false, // the same struct, and only its limiter
		"GET /api/v1/thingsmith":         false, // a path that only begins like the authenticated prefix
	}, authenticated)

	// Nothing listed: each unauthenticated route is reported, by name and
	// place, and no authenticated one is.
	reports := checkRoutes(routes, nil)
	require.Len(t, reports, 6)
	joined := strings.Join(reports, "\n")
	assert.Contains(t, joined, "unauthenticated and not listed: GET /api/v1/open/things (routes.go.txt:")
	assert.NotContains(t, joined, "GET /api/v1/things/ ", "the route inside the authenticated group is not reported")
	assert.NotContains(t, joined, "POST /api/v1/reports ")

	list := []listedRoute{
		{"GET /health", "public: liveness probe"},
		{"GET /api/v1/open/things", "public: the catalogue"},
		{"GET /api/v1/things/early", "gap: answers every organization's things"},
		{"GET /api/v1/maybe/things", "gap: answers every organization's things"},
		{"POST /api/v1/reports/anonymous", "public: takes a report from anyone"},
		{"GET /api/v1/thingsmith", "public: the maker's page"},
	}
	assert.Empty(t, checkRoutes(routes, list), "a source and a list that agree yield no report")
	assert.True(t, isGap(list[2].Reason))
	assert.False(t, isGap(list[0].Reason))

	t.Run("a listed route that has become authenticated", func(t *testing.T) {
		reports := checkRoutes(routes, append(list[:6:6], listedRoute{"GET /api/v1/things/", "public: was open once"}))
		require.Len(t, reports, 1)
		assert.Contains(t, reports[0], "listed but authenticated: an authentication middleware now stands before GET /api/v1/things/;")
	})
	t.Run("a listed route that no longer exists", func(t *testing.T) {
		reports := checkRoutes(routes, append(list[:6:6], listedRoute{"GET /api/v1/gone", "public: was there once"}))
		require.Len(t, reports, 1)
		assert.Contains(t, reports[0], "listed but not registered: the server no longer registers GET /api/v1/gone;")
	})
	t.Run("an entry with an empty reason", func(t *testing.T) {
		for _, reason := range []string{"", "  ", "gap", "gap:"} {
			with := append(list[:5:5], listedRoute{"GET /api/v1/thingsmith", reason})
			reports := checkRoutes(routes, with)
			require.Len(t, reports, 1, "reason %q", reason)
			assert.Contains(t, reports[0], "no reason: the entry for GET /api/v1/thingsmith ")
		}
	})
	t.Run("the method is part of the name", func(t *testing.T) {
		reports := checkRoutes(routes, append(list[:6:6], listedRoute{"PUT /api/v1/open/things", "public: the catalogue"}))
		require.Len(t, reports, 1)
		assert.Contains(t, reports[0], "listed but not registered: the server no longer registers PUT /api/v1/open/things;")
	})
	t.Run("a registration the reader does not follow is a problem", func(t *testing.T) {
		_, problems, err := readRegistrations("testdata/unread", ".go.txt")
		require.NoError(t, err)
		require.Len(t, problems, 2)
		joined := strings.Join(problems, "\n")
		assert.Contains(t, joined, "routes.go.txt:13: the reader did not reach s.router.Get(\"/hidden\", listThings)")
		assert.Contains(t, joined, "routes.go.txt:8: the reader does not follow a group that is not given a name of its own: app.Group(\"/api/v1\")")
	})
}
