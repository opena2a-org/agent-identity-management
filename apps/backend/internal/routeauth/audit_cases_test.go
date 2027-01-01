package routeauth

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldAsGap are routes a reading of the handler, its service and its
// repository found to give away or change stored data for a caller with no
// identity, where the source gives no reason for it. While one is registered
// with no authentication, its entry says gap; it may not be called public.
var heldAsGap = []string{
	"GET /api/v1/remediation/recent",
	"POST /api/v1/remediation/remediated",
	"GET /api/v1/remediation/stats",
}

// TestRoutesFoundOpenAreListedAsGaps holds the list to what was read: a
// route found to serve or change stored data for anyone is a gap until an
// authentication middleware stands before it.
func TestRoutesFoundOpenAreListedAsGaps(t *testing.T) {
	routes, _, err := readRegistrations(serverDir, ".go")
	require.NoError(t, err)
	open := map[string]bool{}
	for _, route := range routes {
		open[route.Name()] = !route.Authenticated
	}
	reasons := map[string]string{}
	for _, entry := range unauthenticatedRoutes {
		reasons[entry.Route] = entry.Reason
	}
	for _, name := range heldAsGap {
		if !open[name] {
			continue // mended or gone: the list test has the entry deleted
		}
		assert.True(t, isGap(reasons[name]), "%s is reached with no identified caller and is listed as %q; it is a gap", name, reasons[name])
	}
}

// TestReaderNamesARouterItLosesSightOf holds the reader to its word: a
// router handed to a method, to another package's function, to a function
// kept in a variable, or kept in a struct or a field, is a problem, and so
// is a registration by a method the reader does not know.
func TestReaderNamesARouterItLosesSightOf(t *testing.T) {
	routes, problems, err := readRegistrations("testdata/handedon", ".go.txt")
	require.NoError(t, err)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		"routes.go.txt:11: the reader does not follow the router v1 into h.Things.Register(v1)",
		"routes.go.txt:12: the reader does not follow the router v1 into things.RegisterRoutes(v1, jwt)",
		"routes.go.txt:16: the reader does not follow the router v1 into mount(v1)",
		"routes.go.txt:19: the reader does not follow the router v1 where it is used here",
		"routes.go.txt:20: the reader does not follow the router v1 where it is used here",
		"routes.go.txt:21: the reader does not follow the router v1 where it is used here",
		"routes.go.txt:25: the reader does not know what v1.Mount(\"/sub\", sub) registers",
		"routes.go.txt:26: the reader does not know what v1.Route(\"/nested\", nest) registers",
		"routes.go.txt:33: the reader did not reach a function that takes a router: mountLater",
		"routes.go.txt:34: the reader did not reach r.Get(hiddenPath(), listThings)",
		"routes.go.txt:37: the reader did not reach a function that takes a router: answer",
	} {
		assert.Contains(t, joined, want)
	}
	assert.Len(t, problems, 11, "each is named once:\n%s", joined)

	// Another name for a router is read as that router.
	require.Len(t, routes, 1)
	assert.Equal(t, "GET /api/v1/again", routes[0].Name())
}

// TestAuthenticationUnderAConditionDoesNotCount holds that a middleware
// mounted only when a condition holds authenticates the routes registered
// under that same condition and no other.
func TestAuthenticationUnderAConditionDoesNotCount(t *testing.T) {
	routes, problems, err := readRegistrations("testdata/conditional", ".go.txt")
	require.NoError(t, err)
	require.Empty(t, problems)

	authenticated := map[string]bool{}
	for _, route := range routes {
		authenticated[route.Name()] = route.Authenticated
	}
	assert.Equal(t, map[string]bool{
		"GET /api/v1/sometimes/things": false, // mounted under an if
		"GET /api/v1/either/things":    false, // in one arm of two
		"GET /api/v1/cased/things":     false, // in a case
		"GET /api/v1/looped/things":    false, // in a loop that may not run
		"GET /api/v1/later/things":     false, // in a function kept for later
		"GET /api/v1/guarded/things":   false, // after an early return
		"GET /api/v1/feature/things":   true,  // under the route's own condition
		"GET /api/v1/feature/more":     true,  // and a condition within it
		"GET /api/v1/whole/things":     true,  // after the early return the route is after too
		"GET /api/v1/nested/things":    true,  // mounted in the route's block, before a return within it
		"GET /api/v1/late/things":      false, // after that block, which mounted on the whole prefix
		"GET /api/v1/always/things":    true,  // mounted with no condition
	}, authenticated)
}
