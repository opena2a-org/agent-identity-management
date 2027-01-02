package docheaders

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

const fixtureFile = "docs/made-up-guide.md"

const fence = "```"

// fixtureMarkdown is a small document. Each header in it has its own name,
// so a test can ask for the line it stands on.
var fixtureMarkdown = strings.Join([]string{
	"# A made-up guide",
	"",
	"List the agents:",
	"",
	fence + "bash",
	`curl -s -X GET "https://aim.example.com/api/v1/agents" \`,
	`  -H "Authorization: Bearer $TOKEN" \`,
	`  -H "X-Made-Up-Tenant: acme" \`,
	`  -H "Content-Type: application/json"`,
	fence,
	"",
	"Other ways to be refused:",
	"",
	fence + "sh",
	`$ curl --header 'Authorization: Madeup abc123' --header "X-API-Key: $KEY" http://localhost:8080/api/v1/agents/$ID`,
	`curl -H "X-Cache: HIT" -H "X-Form-Field: 1" http://localhost:8080/api/v1/ping`,
	`curl -H "$IDENTITY_HEADER" http://localhost:8080/api/v1/agents`,
	`curl -sH "authorization: bearer abc" -H "x-agent-statement: abc" http://localhost:8080/api/v1/agents`,
	`curl --header="If-None-Match: abc" -H "X-Listed-Principal: 1" -H "X-Allowed-By-Cors: 1" http://localhost:8080/api/v1/agents`,
	`curl -H "X-Other-Service: 1" -H "Authorization: Splunk abc" https://collector.example.com/services/collector`,
	fence,
	"",
	`Outside a block: curl -H "X-Not-In-A-Block: 1" http://localhost:8080/api/v1/agents`,
	"",
}, "\n")

// fixtureBackend is a small backend: a middleware that reads headers in each
// of the ways the reader follows, sets one on the response, and reads one
// from something that is not the request.
var fixtureBackend = map[string]string{
	"internal/interfaces/http/middleware/auth.go": `package middleware

import (
	"net/url"
	"strings"

	"example.com/made-up/internal/domain"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
)

var otherPrincipals = []string{"X-Listed-Principal"}

func Auth() fiber.Handler {
	return func(c fiber.Ctx) error {
		authHeader := c.Get(fiber.HeaderAuthorization)
		parts := strings.Split(authHeader, " ")
		if len(parts) == 2 && parts[0] == "Bearer" {
			return c.Next()
		}
		for _, name := range otherPrincipals {
			if len(c.Request().Header.PeekAll(name)) > 0 {
				return c.SendStatus(fiber.StatusBadRequest)
			}
		}
		if c.Get("X-API-Key") != "" || first(c, domain.StatementHeader) != "" {
			return c.Next()
		}
		if c.Get(fiber.HeaderIfNoneMatch) == "abc" {
			return c.SendStatus(fiber.StatusNotModified)
		}
		c.Set("X-Cache", "HIT")
		return c.SendStatus(fiber.StatusUnauthorized)
	}
}

func first(c fiber.Ctx, name string) string {
	return string(c.Request().Header.Peek(name))
}

func form(values url.Values) string { return values.Get("X-Form-Field") }

func CORS() fiber.Handler {
	return cors.New(cors.Config{AllowHeaders: []string{"X-Allowed-By-Cors"}})
}
`,
	"internal/domain/headers.go": `package domain

// StatementHeader carries the agent's signed statement.
const StatementHeader = "X-Agent-Statement"
`,
}

// lineOf returns the line of the fixture that holds the text.
func lineOf(t *testing.T, text string) int {
	t.Helper()
	for i, line := range strings.Split(fixtureMarkdown, "\n") {
		if strings.Contains(line, text) {
			return i + 1
		}
	}
	t.Fatalf("the fixture has no line with %q", text)
	return 0
}

func ids(found []finding) []string {
	out := make([]string, 0, len(found))
	for _, f := range found {
		out = append(out, gapID(f.file, f.line, f.header))
	}
	sort.Strings(out)
	return out
}

func reasonOf(found []finding, id string) string {
	for _, f := range found {
		if gapID(f.file, f.line, f.header) == id {
			return f.reason
		}
	}
	return ""
}

func TestMarkdownCurlHeadersCatchesAnUnreadHeader(t *testing.T) {
	backend, err := readBackend("example.com/made-up", fixtureBackend)
	if err != nil {
		t.Fatal(err)
	}
	if len(backend.unresolved) != 0 || len(backend.missing) != 0 {
		t.Fatalf("the fixture backend has lookups the reader cannot follow: %v %v", backend.unresolved, backend.missing)
	}
	if got := strings.Join(backend.schemeWords(), ","); got != "Bearer" {
		t.Fatalf("the fixture backend parses the scheme Bearer; the reader found %q", got)
	}
	commands := markdownCommands(fixtureFile, fixtureMarkdown)
	found, n := check(commands, backend)

	madeUpHeader := gapID(fixtureFile, lineOf(t, "X-Made-Up-Tenant"), "X-Made-Up-Tenant")
	madeUpScheme := gapID(fixtureFile, lineOf(t, "Madeup abc123"), "Authorization")
	want := []string{
		madeUpHeader,
		madeUpScheme,
		// Set on the response only.
		gapID(fixtureFile, lineOf(t, "X-Cache"), "X-Cache"),
		// Read from url.Values, not from the request's headers.
		gapID(fixtureFile, lineOf(t, "X-Form-Field"), "X-Form-Field"),
		// Not written in the command.
		gapID(fixtureFile, lineOf(t, "$IDENTITY_HEADER"), "$IDENTITY_HEADER"),
		// The fixture backend compares the scheme exactly.
		gapID(fixtureFile, lineOf(t, "bearer abc"), "authorization"),
	}
	sort.Strings(want)
	got := ids(found)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the check reported\n\t%s\nand the fixture's gaps are\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
	if reason := reasonOf(found, madeUpHeader); !strings.Contains(reason, "reads a request header of this name") {
		t.Errorf("the made-up header X-Made-Up-Tenant is not reported as unread; reason %q", reason)
	}
	if reason := reasonOf(found, madeUpScheme); !strings.Contains(reason, `no Authorization scheme "Madeup"`) || !strings.Contains(reason, "Bearer") {
		t.Errorf("the made-up scheme Madeup is not reported as unparsed; reason %q", reason)
	}

	// What the fixture sends that is read, each in its own way, and is not
	// reported: the count says they were looked at, not skipped.
	if want := (tally{commands: 7, addressed: 6, otherHeaders: 2, headers: 13, stack: 1, read: 8, schemes: 3}); n != want {
		t.Errorf("the check counted %+v, and the fixture has %+v", n, want)
	}

	// The same document against the backend of this repository: the two
	// made-up ones are gaps there too, and the Bearer header is not.
	real, _ := check(commands, repository(t).backend)
	realIDs := strings.Join(ids(real), "\n")
	for _, id := range []string{madeUpHeader, madeUpScheme} {
		if !strings.Contains(realIDs, id) {
			t.Errorf("against the repository's backend the check does not report %s", id)
		}
	}
	if bearer := gapID(fixtureFile, lineOf(t, "Bearer $TOKEN"), "Authorization"); strings.Contains(realIDs, bearer) {
		t.Errorf("against the repository's backend the check reports %s, a scheme the backend parses", bearer)
	}

	// The list: a gap it does not hold fails, and so does a line that is no
	// longer a gap.
	var listed []gap
	for _, f := range found {
		listed = append(listed, gap{file: f.file, line: f.line, header: f.header, reason: "made up"})
	}
	if unlisted, stale := compareWithList(found, listed); len(unlisted) != 0 || len(stale) != 0 {
		t.Errorf("with every gap listed the comparison still reports %v and %v", unlisted, stale)
	}
	unlisted, stale := compareWithList(found, nil)
	if len(unlisted) != len(want) || len(stale) != 0 {
		t.Errorf("with an empty list the comparison reports %d unlisted and %d stale, want %d and 0", len(unlisted), len(stale), len(want))
	}
	gone := gap{file: fixtureFile, line: lineOf(t, "Content-Type"), header: "Content-Type", reason: "mended"}
	unlisted, stale = compareWithList(found, append(listed, gone))
	if len(unlisted) != 0 || len(stale) != 1 || !strings.Contains(stale[0], fmt.Sprintf("%s:%d", gone.file, gone.line)) {
		t.Errorf("a listed line that is no longer a gap is not reported: unlisted %v, stale %v", unlisted, stale)
	}

	// A document with no command addressed to AIM counts none, which is what
	// the test of the tree refuses.
	if _, none := check(markdownCommands("docs/other.md", fence+"\ncurl -H \"X-Thing: 1\" https://collector.example.com/services\n"+fence+"\n"), backend); none.addressed != 0 || none.commands != 1 {
		t.Errorf("a document whose only curl command goes elsewhere counted %+v", none)
	}
}
