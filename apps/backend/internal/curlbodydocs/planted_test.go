package curlbodydocs

import (
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const (
	plantedRoot     = "testdata/planted"
	plantedRouteDir = "cmd/app"
)

func plantedSource() *Source {
	return &Source{ModuleDir: filepath.Join(plantedRoot, "server"), ModulePath: "example.test/fixture", Ext: ".go.txt"}
}

// The fixture's Markdown and Go files end in .txt so that the repository's
// other tests, which walk the tree for .md and .go files, do not read a
// fixture's commands, routes and handlers as the product's.
//
// TestPlantedUnknownKeyIsReported runs the scanner the main test runs over a
// fixture whose answers are known: a body with one right key and one planted
// wrong key gives exactly the planted key, and the forms a command takes in
// the documents (continued lines, either quoting, // inside a URL or a
// value) are read whole.
func TestPlantedUnknownKeyIsReported(t *testing.T) {
	report, err := Scan(readDocuments(t, plantedRoot, "docs/planted.md.txt"), plantedSource(), plantedRouteDir)
	if err != nil {
		t.Fatal(err)
	}
	if report.Found != 1 || report.Checked != 1 || len(report.Unread) != 0 {
		t.Fatalf("planted.md.txt has one command, which the fixture handler answers: found %d, checked %d, unread %v", report.Found, report.Checked, report.Unread)
	}
	want := []Mismatch{{File: "docs/planted.md.txt", Line: 7, Route: "POST /api/v1/widgets/", Key: "nmae"}}
	if !reflect.DeepEqual(report.Mismatches, want) {
		t.Fatalf("the planted key nmae, and not the right key name, must be the one mismatch\n got: %+v\nwant: %+v", report.Mismatches, want)
	}

	cases := []struct {
		name     string // the heading of the case in cases.md.txt
		route    string // method and path as the document writes them
		keys     []string
		reported []string // keys the scan reports as mismatches
		unread   string   // or the reason the command cannot be compared
	}{
		{name: "continued over several lines", route: "PUT /api/v1/widgets/$WIDGET_ID", keys: []string{"name", "size", "wieght"}, reported: []string{"wieght"}},
		{name: "body in single quotes", route: "POST /api/v1/notes", keys: []string{"text", "txet"}, reported: []string{"txet"}},
		{name: "body in double quotes", route: "POST /api/v1/notes", keys: []string{"lnik", "text"}, reported: []string{"lnik"}},
		{name: "slashes in a URL and a JSON string", route: "POST /api/v1/notes", keys: []string{"after", "link", "text"}, reported: []string{"after"}},
		{name: "snake case through the flexible decoder", route: "POST /api/v1/widgets/flexible", keys: []string{"display_name", "home_page"}, reported: []string{"home_page"}},
		{name: "helper handed the raw body", route: "POST /api/v1/widgets/strict", keys: []string{"color", "colour", "name"}, reported: []string{"color"}},
		{name: "body read from a file", route: "POST /api/v1/widgets", unread: ReasonBodyFromFile},
		{name: "body broken by a shell substitution", route: "POST /api/v1/widgets", unread: ReasonBodyShell},
		{name: "form data", route: "POST /api/v1/widgets", unread: ReasonBodyForm},
		{name: "body that is not JSON", route: "POST /api/v1/widgets", unread: ReasonBodyNotJSON},
		{name: "handler reads a map", route: "PUT /api/v1/widgets/WIDGET_ID/labels", keys: []string{"team"}, unread: ReasonHandlerMap},
		{name: "handler reads raw bytes", route: "POST /api/v1/import", keys: []string{"rows"}, unread: ReasonHandlerRaw},
		{name: "handler reads no body", route: "POST /api/v1/widgets/{id}/verify", keys: []string{"force"}, unread: ReasonHandlerNoBody},
		{name: "no such route", route: "POST /api/v1/gadgets", keys: []string{"name"}, unread: ReasonNoRoute},
	}

	const file = "docs/cases.md.txt"
	docs := readDocuments(t, plantedRoot, file)
	lines := strings.Split(docs[0].Text, "\n")
	// headingOf names the case a line belongs to: the nearest heading above.
	headingOf := func(line int) string {
		for i := line - 1; i >= 0; i-- {
			if name, ok := strings.CutPrefix(lines[i], "## "); ok {
				return name
			}
		}
		return ""
	}
	commands := map[string][]Command{}
	for _, cmd := range MarkdownCommands(file, docs[0].Text) {
		if !strings.Contains(lines[cmd.Line-1], "curl") {
			t.Errorf("%s:%d: the line the command is reported at has no curl on it: %q", file, cmd.Line, lines[cmd.Line-1])
		}
		commands[headingOf(cmd.Line)] = append(commands[headingOf(cmd.Line)], cmd)
	}
	report, err = Scan(docs, plantedSource(), plantedRouteDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := commands["not collected"]; len(got) != 0 {
		t.Errorf("the block under 'not collected' holds no command with a body to /api/, got %+v", got)
	}
	if report.Found != len(cases) {
		t.Errorf("cases.md.txt has %d commands with a body to /api/, the scan found %d", len(cases), report.Found)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := commands[tc.name]
			if len(got) != 1 {
				t.Fatalf("want one command under this heading, got %d: %+v", len(got), got)
			}
			cmd := got[0]
			if cmd.Route() != tc.route {
				t.Errorf("route: got %q, want %q", cmd.Route(), tc.route)
			}
			if !reflect.DeepEqual(cmd.Keys, tc.keys) {
				t.Errorf("top-level keys: got %q, want %q", cmd.Keys, tc.keys)
			}
			var reported []string
			for _, m := range report.Mismatches {
				if m.Line == cmd.Line {
					reported = append(reported, m.Key)
				}
			}
			sort.Strings(reported)
			if !reflect.DeepEqual(reported, tc.reported) {
				t.Errorf("reported keys: got %q, want %q", reported, tc.reported)
			}
			reason := ""
			for _, u := range report.Unread {
				if u.Line == cmd.Line {
					reason = u.Reason
				}
			}
			if reason != tc.unread {
				t.Errorf("unread reason: got %q, want %q", reason, tc.unread)
			}
		})
	}
}
