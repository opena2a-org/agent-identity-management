package subqueryscope

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	module   = "github.com/opena2a-org/agent-identity-management/apps/backend"
	listFile = "testdata/nested_selects_without_organization.txt"
)

// entry is one line of the list file.
type entry struct {
	line                       int
	file, where, table, reason string
}

// place is what an entry and a finding are matched by.
type place struct{ file, where, table string }

// readList reads the entries of a list file, and says what is wrong with the
// lines that are not entries.
func readList(text string) (entries []entry, wrong []string) {
	for i, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		for k := range parts {
			parts[k] = strings.TrimSpace(parts[k])
		}
		if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			wrong = append(wrong, fmt.Sprintf("%s:%d is not file | function or variable | table | reason", listFile, i+1))
			continue
		}
		entries = append(entries, entry{i + 1, parts[0], parts[1], parts[2], parts[3]})
	}
	return entries, wrong
}

// compare says where the findings and the entries differ. One entry stands for
// one finding, so a second nested select on a listed table in the same
// function needs an entry of its own.
func compare(findings []Finding, entries []entry) []string {
	var wrong []string
	found, listed := map[place][]Finding{}, map[place][]entry{}
	for _, f := range findings {
		p := place{f.File, f.Where, f.Table}
		found[p] = append(found[p], f)
	}
	for _, e := range entries {
		p := place{e.file, e.where, e.table}
		listed[p] = append(listed[p], e)
		if strings.TrimSpace(strings.TrimPrefix(e.reason, "unscoped:")) == "" {
			wrong = append(wrong, fmt.Sprintf("%s:%d gives no reason", listFile, e.line))
		}
	}
	for p, fs := range found {
		if len(fs) <= len(listed[p]) {
			continue
		}
		var places []string
		for _, f := range fs {
			places = append(places, fmt.Sprintf("line %d (%s)", f.Line, f.What))
		}
		say := "a nested select reads " + p.table + " with no predicate on its organization_id: add organization_id = the caller's organization to it"
		if p.table == NotReadable {
			say = "SQL is built at run time and cannot be read whole: write it as constants"
		}
		wrong = append(wrong, fmt.Sprintf("%s, %s: %s, or list it in %s with the reason. Listed %d of %d: %s",
			p.file, p.where, say, listFile, len(listed[p]), len(fs), strings.Join(places, ", ")))
	}
	for p, es := range listed {
		if len(es) > len(found[p]) {
			wrong = append(wrong, fmt.Sprintf("%s:%d: %s, %s, %s has %d entries and the scanner finds %d: delete what is no longer there",
				listFile, es[len(es)-1].line, p.file, p.where, p.table, len(es), len(found[p])))
		}
	}
	slices.Sort(wrong)
	return wrong
}

func TestNestedSelectsScopedToOrganization(t *testing.T) {
	backend := os.DirFS("../..")
	tables, err := OrganizationTables(backend, "migrations")
	if err != nil {
		t.Fatalf("reading the migrations: %v", err)
	}
	if len(tables) == 0 {
		t.Fatal("the migrations leave no table with an organization_id column: nothing to hold the SQL to")
	}
	result, err := Scan(backend, module, []string{"internal", "cmd"}, tables)
	if err != nil {
		t.Fatalf("scanning the backend: %v", err)
	}
	t.Logf("read %d files, %d string literals and %d nested selects, against %d tables with an organization_id column; %d places are to be listed",
		result.Files, result.Literals, result.Nested, len(tables), len(result.Findings))
	if result.Files == 0 || result.Literals == 0 || result.Nested == 0 {
		t.Error("one of the counts is zero: the scanner did not read the backend's SQL")
	}

	text, err := os.ReadFile(listFile)
	if err != nil {
		t.Fatal(err)
	}
	entries, wrong := readList(string(text))
	for _, w := range append(wrong, compare(result.Findings, entries)...) {
		t.Error(w)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.reason, "unscoped:") {
			t.Logf("%s, %s, %s is listed as %s", e.file, e.where, e.table, e.reason)
		}
	}
}

// scanSource scans one Go file, beside a package that holds a constant, and
// returns the result and each finding as "where table what".
func scanSource(t *testing.T, source string) (Result, []string) {
	t.Helper()
	fsys := fstest.MapFS{
		"internal/a/a.go":       {Data: []byte("package a\n" + source)},
		"internal/a/a_test.go":  {Data: []byte("package a\nconst inTest = `SELECT (SELECT 1 FROM agents)`\n")},
		"internal/b/columns.go": {Data: []byte("package b\nconst Live = \" WHERE status = 'live'\"\n")},
	}
	result, err := Scan(fsys, "example.test/m", []string{"internal"}, map[string]bool{"agents": true, "alerts": true})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range result.Findings {
		got = append(got, f.Where+" "+f.Table+" "+f.What)
	}
	return result, got
}

func TestScannerFlagsUnscopedNestedSelect(t *testing.T) {
	// Each query is the one constant of a function f.
	queries := []struct {
		name, sql string
		want      []string // the tables flagged, with the form of the nested select
	}{
		{"an unscoped scalar subquery", `SELECT (SELECT max(created_at) FROM agents) FROM alerts WHERE organization_id = $1`, []string{"agents subquery"}},
		{"an unscoped IN subquery", `SELECT 1 FROM alerts WHERE organization_id = $1 AND agent_id IN (SELECT id FROM agents WHERE status = $2)`, []string{"agents subquery"}},
		{"an unscoped EXISTS", `SELECT EXISTS (SELECT 1 FROM agents WHERE id = $1)`, []string{"agents subquery"}},
		{"an unscoped subquery in FROM", `SELECT n FROM (SELECT count(*) AS n FROM public.agents) c`, []string{"agents subquery"}},
		{"an unscoped WITH body", `WITH a AS (SELECT id FROM agents) SELECT id FROM a`, []string{"agents WITH body"}},
		{"the second of two WITH bodies", `WITH a AS (SELECT id FROM agents WHERE organization_id = $1), b AS MATERIALIZED (SELECT id FROM alerts) SELECT 1 FROM a, b`, []string{"alerts WITH body"}},
		{"a WITH body that deletes", `WITH gone AS (DELETE FROM agents WHERE id = $1 RETURNING id) SELECT id FROM gone`, []string{"agents WITH body"}},
		{"an unscoped UNION arm", `SELECT id FROM agents WHERE organization_id = $1 UNION ALL SELECT id FROM alerts`, []string{"alerts UNION arm"}},
		{"an unscoped UNION arm in parentheses", `(SELECT id FROM agents) UNION (SELECT id FROM alerts WHERE organization_id = $1)`, []string{"agents subquery"}},
		{"an unscoped joined table", `SELECT (SELECT count(*) FROM alerts t JOIN agents a ON a.id = t.agent_id WHERE t.organization_id = $1)`, []string{"agents subquery"}},
		{"a subquery in a subquery", `SELECT 1 FROM x WHERE id IN (SELECT id FROM alerts WHERE organization_id = $1 AND agent_id IN (SELECT id FROM agents))`, []string{"agents subquery"}},

		{"a scoped subquery", `SELECT (SELECT count(*) FROM agents WHERE status = 'live' AND organization_id = $1)`, nil},
		{"a scoped subquery with a cast", `SELECT (SELECT count(*) FROM agents a WHERE ($1::uuid = a.organization_id))`, nil},
		{"a scoped WITH body", `WITH a AS (SELECT id FROM agents WHERE organization_id = $1) SELECT id FROM a`, nil},
		{"scoped UNION arms", `SELECT id FROM agents WHERE organization_id = $1 UNION SELECT id FROM alerts WHERE organization_id = $1`, nil},
		{"a subquery scoped by the outer organization_id", `SELECT 1 FROM alerts t WHERE EXISTS (SELECT 1 FROM agents a WHERE a.organization_id = t.organization_id)`, nil},
		{"a LEFT JOIN scoped in its ON", `SELECT (SELECT count(a.id) FROM alerts t LEFT JOIN agents a ON a.id = t.agent_id AND a.organization_id = $1 WHERE t.organization_id = $1)`, nil},
		{"a table with no organization_id", `SELECT (SELECT count(*) FROM settings)`, nil},
		{"an outermost query", `SELECT id FROM agents`, nil},
		{"FROM that names no table", `SELECT (SELECT EXTRACT(EPOCH FROM agents) FROM settings WHERE a IS DISTINCT FROM agents)`, nil},
		{"SQL in a comment and in a value", `SELECT '(SELECT 1 FROM agents)' -- (SELECT 1 FROM agents)`, nil},

		{"a correlated subquery with no organization predicate", `SELECT (SELECT a.name FROM agents a WHERE a.id = t.agent_id) FROM alerts t WHERE t.organization_id = $1`, []string{"agents subquery"}},
		{"a predicate beside an OR", `SELECT (SELECT count(*) FROM agents WHERE organization_id = $1 OR shared)`, []string{"agents subquery"}},
		{"an OR after IS DISTINCT FROM", `SELECT (SELECT count(*) FROM agents WHERE organization_id = $1 AND a IS DISTINCT FROM b OR shared)`, []string{"agents subquery"}},
		{"a predicate under a NOT", `SELECT (SELECT count(*) FROM agents WHERE NOT (organization_id = $1))`, []string{"agents subquery"}},
		{"a predicate in a CASE", `SELECT (SELECT count(*) FROM agents WHERE CASE WHEN a AND organization_id = $1 AND b THEN true ELSE true END)`, []string{"agents subquery"}},
		{"a predicate in the select list", `SELECT (SELECT bool_and(organization_id = $1) FROM agents)`, []string{"agents subquery"}},
		{"other organizations", `SELECT EXISTS (SELECT 1 FROM agents WHERE organization_id <> $1)`, []string{"agents subquery"}},
		{"the ON of a LEFT JOIN for its left table", `SELECT (SELECT count(*) FROM agents a LEFT JOIN x ON a.organization_id = $1)`, []string{"agents subquery"}},
		{"the organization_id of another table beside it", `SELECT (SELECT count(*) FROM agents a JOIN alerts t ON t.organization_id = a.organization_id WHERE a.organization_id = $1)`, []string{"alerts subquery"}},
		{"a predicate of the query around it", `SELECT (SELECT count(*) FROM agents) FROM alerts WHERE organization_id = $1`, []string{"agents subquery"}},
	}
	for _, q := range queries {
		t.Run(q.name, func(t *testing.T) {
			var want []string
			for _, w := range q.want {
				want = append(want, "f "+w)
			}
			if _, got := scanSource(t, "func f() string { return `"+q.sql+"` }"); !slices.Equal(got, want) {
				t.Errorf("%s\nwant %q\n got %q", q.sql, want, got)
			}
		})
	}

	sources := []struct {
		name, source string
		want         []string
	}{
		{"a package-level variable", "var q = `SELECT (SELECT 1 FROM agents)`", []string{"q agents subquery"}},
		{"a package-level constant in a group", "const (\n n = 1\n q = \"SELECT (SELECT 1 FROM agents)\"\n)", []string{"q agents subquery"}},
		{"a method", "type T struct{ x int `db:\"(SELECT 1 FROM agents)\"` }\nfunc (t *T) Get() string { return `SELECT (SELECT 1 FROM agents)` }", []string{"T.Get agents subquery"}},
		{"a concatenation of constants", "const table = `agents`\nfunc f() string { return `SELECT (SELECT 1 FROM ` + table + \")\" }", []string{"f agents subquery"}},
		{"a constant of another package", "import \"example.test/m/internal/b\"\nfunc f() string { return `SELECT (SELECT 1 FROM agents` + b.Live + `)` }", []string{"f agents subquery"}},
		{"a concatenation of constants that is scoped", "const mine = `organization_id = $1`\nfunc f() string { return `SELECT (SELECT 1 FROM agents WHERE ` + mine + `)` }", nil},

		{"a concatenation with a variable", "func f(where string) string { return `SELECT id FROM agents WHERE ` + where }",
			[]string{"f (not readable) joined with a part that is not constant"}},
		{"an unscoped subquery beside a variable", "func f(where string) string { return `SELECT (SELECT 1 FROM agents) FROM x WHERE ` + where }",
			[]string{"f (not readable) joined with a part that is not constant", "f agents subquery"}},
		{"text added to a query", "func f(live bool) string {\n q := `SELECT id FROM agents`\n if live { q += ` WHERE live` }\n return q }",
			[]string{"f (not readable) text added to a variable"}},
		{"fmt.Sprintf", "import \"fmt\"\nfunc f(n int) string { return fmt.Sprintf(`SELECT (SELECT 1 FROM agents WHERE organization_id = $%d)`, n) }",
			[]string{"f (not readable) built by a call"}},
		{"a string builder", "import \"strings\"\nfunc f() string { var b strings.Builder; b.WriteString(`SELECT id FROM agents`); return b.String() }",
			[]string{"f (not readable) written to a builder"}},
		{"two variables that hold SQL", "func f(live bool) string {\n q, w := `SELECT id FROM agents`, ``\n return q + w }",
			[]string{"f (not readable) joined with a part that is not constant"}},
		{"SQL that reaches a concatenation as an argument", "func f() string { return g(`SELECT id FROM agents`) }\nfunc g(q string) string { return q + tail() }\nfunc tail() string { return `` }",
			[]string{"g (not readable) joined with a part that is not constant"}},
		{"a query the scanner did not follow", "import \"database/sql\"\nfunc f(db *sql.DB, q string) { db.Exec(q) }",
			[]string{"f (not readable) given to a database call from a source that is not followed"}},
		{"a query followed from its literal", "import \"database/sql\"\nfunc f(db *sql.DB) { q := `SELECT 1 FROM agents`; db.Exec(q) }", nil},
		{"text that is not SQL", "import \"fmt\"\nfunc f(name string) string { return \"from \" + name + fmt.Sprintf(\" and %s\", name) }", nil},
	}
	for _, s := range sources {
		t.Run(s.name, func(t *testing.T) {
			result, got := scanSource(t, s.source)
			if !slices.Equal(got, s.want) {
				t.Errorf("%s\nwant %q\n got %q", s.source, s.want, got)
			}
			if result.Files != 2 {
				t.Errorf("read %d files, want 2: a.go and columns.go, and not a_test.go", result.Files)
			}
		})
	}
}

// TestListIsHeldToTheFindings shows each way the list and the findings differ.
func TestListIsHeldToTheFindings(t *testing.T) {
	found := Finding{File: "a.go", Line: 7, Where: "f", Table: "agents", What: "subquery"}
	cases := []struct {
		name     string
		findings []Finding
		list     string
		want     string // a part of the one thing said, or empty for none
	}{
		{"listed", []Finding{found}, "# a comment\n\na.go | f | agents | by design", ""},
		{"not listed", []Finding{found}, "", "a.go, f: a nested select reads agents"},
		{"one of two listed", []Finding{found, found}, "a.go | f | agents | by design", "Listed 1 of 2"},
		{"no longer found", nil, "a.go | f | agents | by design", "delete what is no longer there"},
		{"an empty reason", []Finding{found}, "a.go | f | agents | ", "gives no reason"},
		{"unscoped with nothing after it", []Finding{found}, "a.go | f | agents | unscoped:", "gives no reason"},
		{"a line that is not an entry", nil, "a.go | f", "is not file"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			entries, wrong := readList(c.list)
			wrong = append(wrong, compare(c.findings, entries)...)
			if c.want == "" && len(wrong) == 0 {
				return
			}
			if len(wrong) != 1 || c.want == "" || !strings.Contains(wrong[0], c.want) {
				t.Errorf("want one failure with %q, got %q", c.want, wrong)
			}
		})
	}
}

// TestOrganizationTablesFollowsTheMigrations holds the reading of the
// migrations to samples of what changes whether a table has the column.
func TestOrganizationTablesFollowsTheMigrations(t *testing.T) {
	fsys := fstest.MapFS{
		"m/001_a.sql": {Data: []byte(`
			CREATE TABLE IF NOT EXISTS kept (id UUID, organization_id UUID NOT NULL, UNIQUE (organization_id, id));
			CREATE TABLE public.renamed (organization_id UUID);
			CREATE TABLE dropped (organization_id UUID);
			CREATE TABLE lost (id UUID, organization_id UUID);
			CREATE TABLE plain (id UUID, note TEXT DEFAULT 'organization_id UUID', UNIQUE (id)); -- organization_id
			CREATE TEMP TABLE passing (organization_id UUID);
			CREATE TABLE added (id UUID);`)},
		"m/002_b.sql": {Data: []byte(`
			ALTER TABLE renamed RENAME TO named;
			DROP TABLE IF EXISTS dropped;
			ALTER TABLE lost DROP COLUMN IF EXISTS organization_id;
			DO $$ BEGIN
				ALTER TABLE added ADD COLUMN IF NOT EXISTS n INT, ADD COLUMN IF NOT EXISTS organization_id UUID REFERENCES organizations(id);
			END $$;`)},
		"m/down/001_a.sql": {Data: []byte(`DROP TABLE kept;`)},
	}
	tables, err := OrganizationTables(fsys, "m")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"kept": true, "named": true, "added": true}
	if fmt.Sprint(tables) != fmt.Sprint(want) {
		t.Errorf("want %v, got %v", want, tables)
	}

	fsys["m/003_c.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE copied AS SELECT * FROM kept;`)}
	if _, err := OrganizationTables(fsys, "m"); err == nil {
		t.Error("a table made from a query is passed over: its columns are not written out")
	}
}
