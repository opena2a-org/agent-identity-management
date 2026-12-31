package curlbodydocs

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const routePackage = "cmd/server"

func repoSource(t *testing.T) (root string, src *Source) {
	t.Helper()
	module, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(module, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	m := regexp.MustCompile(`(?m)^module\s+(\S+)`).FindSubmatch(mod)
	if m == nil {
		t.Fatal("go.mod has no module line")
	}
	return filepath.Dir(filepath.Dir(module)), &Source{ModuleDir: module, ModulePath: string(m[1])}
}

// readDocuments reads the Markdown files (slash-separated names under root)
// the scanner is handed.
func readDocuments(t *testing.T, root string, names ...string) []Document {
	t.Helper()
	docs := make([]Document, 0, len(names))
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		docs = append(docs, Document{Name: name, Text: string(data)})
	}
	return docs
}

func TestMarkdownCurlBodyKeys(t *testing.T) {
	root, src := repoSource(t)
	files, err := MarkdownFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Scan(readDocuments(t, root, files...), src, routePackage)
	if err != nil {
		t.Fatal(err)
	}
	if report.Found == 0 {
		t.Fatal("the scan found no curl command that sends a body to a path under /api/; the scanner reads nothing")
	}
	if report.Checked == 0 {
		t.Fatal("the scan resolved no curl command to a handler's body type; the scanner checks nothing")
	}

	// The decoders named as rewriting snake_case keys are still in the tree.
	utils, err := src.pkg("internal/infrastructure/utils")
	if err != nil {
		t.Fatal(err)
	}
	for name := range snakeKeyDecoders {
		if utils.funcs[name] == nil {
			t.Errorf("snakeKeyDecoders names %s, which internal/infrastructure/utils no longer has", name)
		}
	}

	// Mismatches against the listed gaps.
	listed := map[string]bool{}
	for _, g := range knownGaps {
		if strings.TrimSpace(g.Note) == "" {
			t.Errorf("gap %s %s %q has no note", g.File, g.Route, g.Key)
		}
		id := g.File + "|" + g.Route + "|" + g.Key
		if listed[id] {
			t.Errorf("gap %s %s %q is listed twice", g.File, g.Route, g.Key)
		}
		listed[id] = true
	}
	seen := map[string]bool{}
	for _, m := range report.Mismatches {
		id := m.File + "|" + m.Route + "|" + m.Key
		seen[id] = true
		if !listed[id] {
			t.Errorf("%s:%d: the curl body sends %q to %s, and the handler's body type has no JSON field of that name\n\tmend the document or the handler, or list it: {File: %q, Route: %q, Key: %q, Note: \"\"},",
				m.File, m.Line, m.Key, m.Route, m.File, m.Route, m.Key)
		}
	}
	for _, g := range knownGaps {
		if !seen[g.File+"|"+g.Route+"|"+g.Key] {
			t.Errorf("listed gap is no longer a mismatch, remove it from knownGaps: %s %s %q", g.File, g.Route, g.Key)
		}
	}

	// Unread commands against the listed ones.
	want := map[string]int{}
	for _, u := range knownUnread {
		id := u.File + "|" + u.Route + "|" + u.Reason
		if _, twice := want[id]; twice {
			t.Errorf("unread entry is listed twice: %s %s (%s)", u.File, u.Route, u.Reason)
		}
		if u.Count < 1 || strings.TrimSpace(u.Reason) == "" {
			t.Errorf("unread entry needs a count and a reason: %s %s", u.File, u.Route)
		}
		want[id] = u.Count
	}
	got := map[string]int{}
	lines := map[string][]string{}
	for _, u := range report.Unread {
		id := u.File + "|" + u.Route + "|" + u.Reason
		got[id]++
		lines[id] = append(lines[id], fmt.Sprint(u.Line))
	}
	var ids []string
	for id := range got {
		ids = append(ids, id)
	}
	for id := range want {
		if _, also := got[id]; !also {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if got[id] == want[id] {
			continue
		}
		part := strings.SplitN(id, "|", 3)
		if got[id] == 0 {
			t.Errorf("listed unread command is gone, remove it from knownUnread: %s %s (%s)", part[0], part[1], part[2])
			continue
		}
		t.Errorf("%s lines %s: %d curl command(s) to %s cannot be compared (%s) and knownUnread lists %d\n\t{File: %q, Route: %q, Reason: %q, Count: %d},",
			part[0], strings.Join(lines[id], ", "), got[id], part[1], part[2], want[id], part[0], part[1], part[2], got[id])
	}

	t.Logf("curl commands with a body to /api/: %d found, %d checked against a handler's body type, %d unread; %d mismatching keys, %d listed as gaps",
		report.Found, report.Checked, len(report.Unread), len(report.Mismatches), len(knownGaps))
}
