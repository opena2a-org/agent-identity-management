package docresponsekeys

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// The test runs in this package's directory,
// apps/backend/internal/docresponsekeys.
const (
	backendDir = "../.."
	repoRoot   = "../../../.."
	serverDir  = "cmd/server"
)

// fenced writes a sample page: three single quotes stand for the three
// backticks a Go raw string cannot hold.
func fenced(text string) string {
	return strings.ReplaceAll(text, "'''", "```")
}

// lineOf returns the line (1-based) of the first line of text that holds
// needle.
func lineOf(t *testing.T, text, needle string) int {
	t.Helper()
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, needle) {
			return i + 1
		}
	}
	t.Fatalf("the sample has no line with %s", needle)
	return 0
}

// samplePage is a page in the manner of docs/API.md: a request, a response
// with a comment, a placeholder and dots, a refusal told in a sentence, a
// message the server sends out, and a fence that is not JSON.
var samplePage = fenced(`# Widgets

#### POST /api/v1/widgets

**Headers:**
'''
X-Widget: {"headerOnly": 1}
'''

**Request:**
'''json
{"requestOnly": 1}
'''

**Response** (201):
'''json
{
  "id": "w1",            // the widget's id
  "widgetName": "a",
  "ghostField": true,
  "owner": {"ownerId": "u1", "phantom": null},
  "items": [{"sku": "x", "stock": {"onHand": 2}}, ...],
  "metadata": {"anything": {"deeper": 1}},
  "...": "and the other members",
  "count": <count>
}
'''

Only a signed-in member may create one. A refusal answers ` + "`403`" + `:

'''json
{"error": "no", "reasonGone": "x"}
'''

### Widget message

The server posts this to the receiver:

'''json
{"outbound": 1}
'''
`)

// sampleSource is Go source that can emit some of the sample page's keys: by
// a json tag, by a map literal and by a key set on a map.
const sampleSource = `package sample

type Widget struct {
	ID       string         ` + "`json:\"id\"`" + `
	Name     string         ` + "`json:\"widgetName,omitempty\" db:\"widget_name\"`" + `
	Hidden   string         ` + "`json:\"-\"`" + `
	Untagged string
	Owner    Owner          ` + "`json:\"owner\"`" + `
	Items    []Item         ` + "`json:\"items\"`" + `
	Metadata map[string]any ` + "`json:\"metadata,omitempty\"`" + `
	Plain    int            ` + "`json:\",omitempty\"`" + `
}

type Owner struct {
	OwnerID string ` + "`json:\"ownerId\"`" + `
}

type Item struct {
	SKU   string         ` + "`json:\"sku\"`" + `
	Stock map[string]int ` + "`json:\"stock\"`" + `
}

func refuse(n int) map[string]any {
	answer := map[string]any{"error": "no", "nested": map[string]any{"onHand": n}}
	answer["count"] = n
	other := "ghostField"
	_ = other
	return answer
}
`

func sampleScan(t *testing.T) (Report, *Source) {
	t.Helper()
	src := NewSource()
	if err := src.Add("sample.go", []byte(sampleSource)); err != nil {
		t.Fatal(err)
	}
	return Scan([]Document{{Name: "docs/sample.md", Text: samplePage}}, src, []string{"metadata"}), src
}

func TestDocumentedResponseKeys(t *testing.T) {
	// The response examples of the real pages against the backend's source.
	t.Run("Pages", func(t *testing.T) {
		if _, err := os.Stat(filepath.Join(backendDir, "go.mod")); err != nil {
			t.Fatalf("apps/backend was not found from this directory: %v", err)
		}
		files, err := MarkdownFiles(repoRoot)
		if err != nil {
			t.Fatal(err)
		}
		docs, err := ReadDocuments(repoRoot, files)
		if err != nil {
			t.Fatal(err)
		}
		// The source of the server: cmd/server and every package of the
		// backend it is built from.
		src := NewSource()
		if err := src.AddProgram(backendDir, serverDir); err != nil {
			t.Fatal(err)
		}
		if src.Packages < 2 || src.Len() == 0 {
			t.Fatalf("read %d packages, %d Go files and %d keys from %s; the scanner reads nothing", src.Packages, src.Files, src.Len(), serverDir)
		}
		if where := src.Where("error"); where == "" {
			t.Fatal("the source read has no \"error\" key, which every refusal of the server carries; the scanner reads nothing")
		}
		report := Scan(docs, src, FreeForm)
		if len(report.Blocks) == 0 {
			t.Fatalf("no response block was read from %s; the scanner reads nothing", strings.Join(files, ", "))
		}
		if report.Keys == 0 {
			t.Fatalf("no key was checked in %d response blocks; the scanner checks nothing", len(report.Blocks))
		}
		for _, free := range FreeForm {
			if report.FreeForm[free] == 0 {
				t.Errorf("FreeForm names %q and no response block has a key under it; remove it from the rule", free)
			}
		}

		for _, g := range knownGaps {
			if strings.TrimSpace(g.Note) == "" {
				t.Errorf("gap %s:%d %q has no note", g.File, g.Line, g.Key)
			}
		}
		diff := Compare(report.Gaps, knownGaps)
		for _, f := range diff.Unlisted {
			under := "at the top of the block"
			if f.Path != "" {
				under = "under " + f.Path
			}
			t.Errorf("%s:%d: the response example shows %q (%s), and no json tag or map key of the backend's source has that name\n\tmend the page or the server, or list it: {File: %q, Line: %d, Key: %q, Note: \"\"},",
				f.File, f.Line, f.Key, under, f.File, f.Line, f.Key)
		}
		for _, g := range diff.Gone {
			t.Errorf("listed gap is no longer a gap, remove it from knownGaps (or give its new line, if the page only moved): %s:%d %q", g.File, g.Line, g.Key)
		}
		for _, g := range diff.Twice {
			t.Errorf("gap is listed twice: %s:%d %q", g.File, g.Line, g.Key)
		}

		perFile := map[string]int{}
		for _, b := range report.Blocks {
			perFile[b.File]++
		}
		var counts []string
		for _, f := range files {
			counts = append(counts, fmt.Sprintf("%s %d", f, perFile[f]))
		}
		left := 0
		for _, n := range report.FreeForm {
			left += n
		}
		t.Logf("response blocks: %d (%s); keys checked: %d against %d names from %d Go files of %d packages; %d keys left out as free-form; %d gaps, %d listed",
			len(report.Blocks), strings.Join(counts, ", "), report.Keys, src.Len(), src.Files, src.Packages, left, len(report.Gaps), len(knownGaps))
	})

	// A key with no json tag and no map key is reported, at its line.
	t.Run("AKeyTheSourceCannotEmitIsReported", func(t *testing.T) {
		report, _ := sampleScan(t)
		want := []Finding{
			{File: "docs/sample.md", Line: lineOf(t, samplePage, `"ghostField"`), Key: "ghostField"},
			{File: "docs/sample.md", Line: lineOf(t, samplePage, `"phantom"`), Key: "phantom", Path: "owner"},
			{File: "docs/sample.md", Line: lineOf(t, samplePage, `"reasonGone"`), Key: "reasonGone"},
		}
		if !reflect.DeepEqual(report.Gaps, want) {
			t.Errorf("gaps of the sample:\n got %+v\nwant %+v", report.Gaps, want)
		}
	})

	// A key the source has is not reported: by a json tag (id, widgetName,
	// owner, ownerId, items, sku, stock, metadata), by a map literal (error,
	// onHand) or set on a map (count).
	t.Run("AKeyTheSourceCanEmitIsNotReported", func(t *testing.T) {
		report, src := sampleScan(t)
		held := []string{"id", "widgetName", "owner", "ownerId", "items", "sku", "stock", "onHand", "metadata", "count", "error"}
		for _, key := range held {
			if !src.Emits(key) {
				t.Errorf("the sample source emits %q and the scanner did not read it", key)
			}
			for _, g := range report.Gaps {
				if g.Key == key {
					t.Errorf("%q is reported at line %d and the sample source emits it", key, g.Line)
				}
			}
		}
		// 13 keys of the response and 2 of the refusal are checked; the two
		// under metadata are not, nor is the key of dots.
		if want := len(held) + 3; report.Keys != want {
			t.Errorf("checked %d keys of the sample, want %d", report.Keys, want)
		}
		if report.FreeForm["metadata"] != 2 {
			t.Errorf("left out %d keys under metadata, want 2 (anything, deeper)", report.FreeForm["metadata"])
		}
	})

	// The keys under a free-form value are reported once the rule is gone, so
	// the rule is what leaves them out.
	t.Run("FreeFormIsOneRule", func(t *testing.T) {
		src := NewSource()
		if err := src.Add("sample.go", []byte(sampleSource)); err != nil {
			t.Fatal(err)
		}
		report := Scan([]Document{{Name: "docs/sample.md", Text: samplePage}}, src, nil)
		var got []string
		for _, g := range report.Gaps {
			got = append(got, g.Path+"/"+g.Key)
		}
		want := []string{"/ghostField", "owner/phantom", "metadata/anything", "metadata.anything/deeper", "/reasonGone"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("gaps of the sample with no free-form rule:\n got %v\nwant %v", got, want)
		}
	})

	// Only the blocks the page presents as a response are read.
	t.Run("ResponseBlocksAreToldFromTheOthers", func(t *testing.T) {
		blocks := ResponseBlocks("docs/sample.md", samplePage)
		var lines []int
		for _, b := range blocks {
			lines = append(lines, b.Line)
		}
		want := []int{lineOf(t, samplePage, "**Response** (201):") + 1, lineOf(t, samplePage, `"reasonGone"`) - 1}
		if !reflect.DeepEqual(lines, want) {
			t.Errorf("response blocks of the sample open at lines %v, want %v", lines, want)
		}

		cases := []struct {
			name  string
			above string
			want  bool
		}{
			{"bold label", "**Response:**\n", true},
			{"bold label with a status", "**Response** (`201`):\n", true},
			{"bold label with words after it", "**Response (201 Created):** the channel.\n", true},
			{"bold label over a blank line", "**Response:**\n\n", true},
			{"label running on for several lines", "**Response** (factor values are 0-1 scores;\nfactors with no data are placeholders):\n", true},
			{"answer label", "**A rule in an answer:**\n", true},
			{"heading", "### Response\n", true},
			{"heading and a sentence", "### Response\n\n201 Created, with the record. An abridged example:\n", true},
			{"request label", "**Request:**\n", false},
			{"request body label", "**Request Body:**\n", false},
			{"request heading", "### Request Body\n", false},
			{"request body of a create", "**Request body of a create:**\n", false},
			{"another heading", "### Webhook Payload\n\n", false},
			{"no label at all", "Some text about a thing:\n\n", false},
			{"sentence with a status and body", "**Request:**\n\nText.\n\nThe `409` body for a suspended agent:\n\n", true},
			{"sentence that says answers", "**Request:**\n\nA refused request answers 429 and this body:\n\n", true},
			{"sentence that says answered, over two lines", "### Test\n\nOtherwise it is `502`, with the status the destination answered\nand the class of the failure.\n", true},
			{"sentence under a response label", "**Response:**\n\n'''json\n{}\n'''\n\nAn enrolled agent also has this member:\n\n", true},
			{"sentence under a request label", "**Request:**\n\n'''json\n{}\n'''\n\nA registration may also name these:\n\n", false},
			{"sentence under another heading", "**Response:**\n\n'''json\n{}\n'''\n\n### Slack message\n\nA POST with a body that carries text:\n\n", false},
			{"a number that is no status", "### File\n\nEach line has the SHA-256 of the body:\n\n", false},
		}
		for _, c := range cases {
			page := fenced(c.above + "'''json\n{\"marked\": 1}\n'''\n")
			got := false
			for _, b := range ResponseBlocks("p.md", page) {
				if len(b.Body) == 1 && strings.Contains(b.Body[0], "marked") {
					got = true
				}
			}
			if got != c.want {
				t.Errorf("%s: block read as a response = %v, want %v", c.name, got, c.want)
			}
		}

		// A fence that is not JSON is not read, whatever stands above it.
		for _, lang := range []string{"", "bash", "text"} {
			page := fenced("**Response:**\n'''" + lang + "\n{\"marked\": 1}\n'''\n")
			if got := ResponseBlocks("p.md", page); len(got) != 0 {
				t.Errorf("a fence of language %q under a response label was read as a response", lang)
			}
		}
	})

	// Every key at every depth is collected, with its line, from text a JSON
	// parser would refuse.
	t.Run("KeysAreReadLeniently", func(t *testing.T) {
		body := strings.Split(`{
  "a": 1, // "notAKey": 1
  "b": {"c": [{"d": "x: \"y\": z"}, ...], "e": <count>},
  /* "hidden": 1,
     "alsoHidden": 2 */
  "f": "value with a { brace",
  "...": "the rest",
  ...
  "g": ["h", "i:"],
  "j": {"k": {"l": null}}
}`, "\n")
		var got []string
		for _, k := range Keys(body, 10) {
			got = append(got, fmt.Sprintf("%d %s/%s", k.Line, k.Path, k.Name))
		}
		want := []string{"11 /a", "12 /b", "12 b/c", "12 b.c[]/d", "12 b/e", "15 /f", "18 /g", "19 /j", "19 j/k", "19 j.k/l"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("keys:\n got %v\nwant %v", got, want)
		}
		if got := Keys([]string{`["a", "b"]`, `"c": 1`}, 1); len(got) != 0 {
			t.Errorf("keys outside any object: %+v, want none", got)
		}
	})

	// What the Go scanner takes as a key, and the files it reads.
	t.Run("SourceKeysAreJSONTagsAndMapKeys", func(t *testing.T) {
		src := NewSource()
		if err := src.Add("sample.go", []byte(sampleSource)); err != nil {
			t.Fatal(err)
		}
		// Plain is the name encoding/json writes for a tag with no name.
		for _, key := range []string{"id", "widgetName", "error", "nested", "onHand", "count", "Plain"} {
			if !src.Emits(key) {
				t.Errorf("%q is not read from the sample source", key)
			}
		}
		// Not a key: a field written "-", a field with no tag, a Go name, a
		// db tag, a string that is no key.
		for _, key := range []string{"-", "Hidden", "Untagged", "ID", "widget_name", "ghostField", "no"} {
			if src.Emits(key) {
				t.Errorf("%q is read as a key from the sample source at %s", key, src.Where(key))
			}
		}
		if got := src.Where("count"); !strings.HasPrefix(got, "sample.go:") {
			t.Errorf("count is placed at %q, want a line of sample.go", got)
		}
		if err := NewSource().Add("broken.go", []byte("package broken\nfunc {")); err == nil {
			t.Error("a Go file that does not parse was read without an error")
		}

	})

	// The source read is the program's: the package named and what it
	// imports from its module, not the tests and not what nothing links.
	t.Run("SourceIsWhatTheServerIsBuiltFrom", func(t *testing.T) {
		dir := t.TempDir()
		write := func(rel, text string) {
			t.Helper()
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		pkg := func(name, key string, imports ...string) string {
			text := "package " + name + "\n\n"
			for _, imported := range imports {
				text += "import _ \"" + imported + "\"\n"
			}
			return text + "\nvar _ = map[string]int{\"" + key + "\": 1}\n"
		}
		write("go.mod", "module example.test/sample\n\ngo 1.22\n")
		write("cmd/app/main.go", pkg("main", "fromMain", "example.test/sample/internal/handlers", "fmt"))
		write("cmd/app/main_test.go", pkg("main", "fromTest", "example.test/sample/internal/onlytests"))
		write("cmd/lint/main.go", pkg("main", "fromLint", "example.test/sample/internal/handlers"))
		write("internal/handlers/h.go", pkg("handlers", "fromHandler", "example.test/sample/internal/model", "example.test/other/pkg"))
		write("internal/handlers/notes.txt", pkg("handlers", "fromText"))
		write("internal/handlers/testdata/case.go", pkg("testdata", "fromTestdata"))
		write("internal/model/m.go", pkg("model", "fromModel", "example.test/sample/internal/handlers"))
		write("internal/onlytests/o.go", pkg("onlytests", "fromOnlyTests"))
		write("internal/unlinked/u.go", pkg("unlinked", "fromUnlinked"))

		src := NewSource()
		if err := src.AddProgram(dir, "cmd/app"); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"fromMain", "fromHandler", "fromModel"} {
			if !src.Emits(key) {
				t.Errorf("%q, of a package the program is built from, was not read", key)
			}
		}
		for _, key := range []string{"fromTest", "fromLint", "fromText", "fromTestdata", "fromOnlyTests", "fromUnlinked"} {
			if src.Emits(key) {
				t.Errorf("%q was read, from %s", key, src.Where(key))
			}
		}
		if src.Packages != 3 || src.Files != 3 {
			t.Errorf("read %d packages and %d files, want 3 and 3", src.Packages, src.Files)
		}
		if got := src.Where("fromModel"); !strings.HasPrefix(got, "internal/model/m.go:") {
			t.Errorf("fromModel is placed at %q, want a line of internal/model/m.go", got)
		}
		if err := NewSource().AddProgram(dir, "cmd/none"); err == nil {
			t.Error("a program folder that does not exist was read without an error")
		}
	})

	// The list is held both ways: a gap it lacks and an entry that is no
	// longer a gap are both named, and a list that matches gives nothing.
	t.Run("TheListIsHeldBothWays", func(t *testing.T) {
		report, _ := sampleScan(t)
		var all []Gap
		for _, f := range report.Gaps {
			all = append(all, Gap{File: f.File, Line: f.Line, Key: f.Key, Note: "sample"})
		}
		if diff := Compare(report.Gaps, all); !diff.Empty() {
			t.Errorf("a list of exactly the gaps found differs: %+v", diff)
		}

		short := all[1:]
		diff := Compare(report.Gaps, short)
		if len(diff.Unlisted) != 1 || diff.Unlisted[0].Key != "ghostField" || len(diff.Gone) != 0 {
			t.Errorf("a list without ghostField: unlisted %+v, gone %+v; want ghostField unlisted", diff.Unlisted, diff.Gone)
		}

		mended := Gap{File: "docs/sample.md", Line: lineOf(t, samplePage, `"widgetName"`), Key: "widgetName", Note: "sample"}
		moved := Gap{File: "docs/sample.md", Line: all[0].Line + 1, Key: "ghostField", Note: "sample"}
		diff = Compare(report.Gaps, append([]Gap{mended, moved}, short...))
		var gone []string
		for _, g := range diff.Gone {
			gone = append(gone, g.Key)
		}
		sort.Strings(gone)
		if !reflect.DeepEqual(gone, []string{"ghostField", "widgetName"}) || len(diff.Unlisted) != 1 {
			t.Errorf("a list with a mended key and a wrong line: gone %v, unlisted %+v; want both gone and ghostField unlisted", gone, diff.Unlisted)
		}

		if diff := Compare(report.Gaps, append(all, all[0])); len(diff.Twice) != 1 {
			t.Errorf("an entry listed twice: %+v, want it named once", diff.Twice)
		}
	})
}
