package docheaders

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/curlbodydocs"
)

// stackHeaders are the request headers the HTTP stack handles itself, lower
// case, each with its reason. They are not looked for in the backend's source.
var stackHeaders = map[string]string{
	"content-type":   "the framework's body binder chooses its decoder by it; no handler has to name it",
	"accept":         "content negotiation; the API answers JSON whatever it says",
	"content-length": "curl computes it and the HTTP server reads it to frame the body",
	"host":           "the HTTP server routes by it before any handler runs",
	"user-agent":     "curl sends one on every request; the server records it and decides nothing by it",
}

// leftOutDirs are the folders the walk does not enter, at any depth, beside
// those whose name starts with a dot: installed packages, build output, and
// the fixtures of tests, which are not documents a reader follows.
var leftOutDirs = map[string]bool{
	"node_modules": true, "vendor": true, "venv": true, "site-packages": true, "__pycache__": true,
	"dist": true, "build": true, "out": true, "target": true, "coverage": true, "tmp": true,
	"test-results": true, "playwright-report": true,
	"testdata": true, "fixtures": true,
}

var markdownName = regexp.MustCompile(`(?i)\.(md|mdx|markdown)$`)

// document is one Markdown file: its slash-separated name under the root of
// the repository, and its text.
type document struct {
	name string
	text string
}

// finding is one gap the check found.
type finding struct {
	file   string
	line   int
	header string
	reason string
}

func gapID(file string, line int, header string) string {
	return fmt.Sprintf("%s:%d: %s", file, line, strings.ToLower(header))
}

// tally counts what one check looked at.
type tally struct {
	commands     int // curl commands in fenced code blocks
	addressed    int // of those, addressed to AIM
	otherHeaders int // headers of the commands that are not addressed to AIM
	headers      int // headers of the commands addressed to AIM
	stack        int // of those, handled by the HTTP stack
	read         int // of those, read by the backend
	schemes      int // Authorization schemes compared
}

// schemeToken is a scheme written as a word, not as a variable or placeholder.
var schemeToken = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._~+-]*$`)

// check holds the headers of the commands addressed to AIM to what the
// backend reads. It is the one check both tests run.
func check(commands []docCommand, backend *backendReads) ([]finding, tally) {
	var found []finding
	var n tally
	for _, cmd := range commands {
		n.commands++
		if !cmd.addressedToAIM() {
			n.otherHeaders += len(cmd.headers)
			continue
		}
		n.addressed++
		for _, h := range cmd.headers {
			n.headers++
			gapFor := func(header, reason string) {
				found = append(found, finding{file: cmd.file, line: h.line, header: header, reason: reason})
			}
			if h.unread != "" {
				gapFor(h.shown, h.unread)
				continue
			}
			if _, stack := stackHeaders[strings.ToLower(h.name)]; stack {
				n.stack++
				continue
			}
			if !backend.reads(h.name) {
				gapFor(h.name, "no non-test Go file of the backend reads a request header of this name")
				continue
			}
			n.read++
			if !strings.EqualFold(h.name, "Authorization") {
				continue
			}
			n.schemes++
			parsed := strings.Join(backend.schemeWords(), ", ")
			if parsed == "" {
				parsed = "none"
			}
			words := strings.Fields(h.value)
			switch {
			case len(words) < 2:
				gapFor(h.name, "the value shows no scheme word before the credential; the backend parses: "+parsed)
			case !schemeToken.MatchString(words[0]):
				gapFor(h.name, fmt.Sprintf("the scheme %q is not written as a word; the backend parses: %s", words[0], parsed))
			case !backend.parses(words[0]):
				gapFor(h.name, fmt.Sprintf("the backend parses no Authorization scheme %q; it parses: %s", words[0], parsed))
			}
		}
	}
	return found, n
}

// compareWithList returns the found gaps the list does not hold and the
// listed ones that were not found.
func compareWithList(found []finding, listed []gap) (unlisted, stale []string) {
	inList := map[string]bool{}
	for _, g := range listed {
		inList[gapID(g.file, g.line, g.header)] = true
	}
	seen := map[string]bool{}
	for _, f := range found {
		id := gapID(f.file, f.line, f.header)
		if !inList[id] && !seen[id] {
			unlisted = append(unlisted, fmt.Sprintf("%s:%d: header %q: %s\n\tmend the document or the backend, or list it in gaps.go: {%q, %d, %q, \"\"},",
				f.file, f.line, f.header, f.reason, f.file, f.line, f.header))
		}
		seen[id] = true
	}
	for _, g := range listed {
		if !seen[gapID(g.file, g.line, g.header)] {
			stale = append(stale, fmt.Sprintf("%s:%d: header %q is listed in gaps.go and is no longer a gap; delete the line", g.file, g.line, g.header))
		}
	}
	return unlisted, stale
}

// --- The tree ---

// walk returns the files under dir whose slash-separated name keep accepts,
// with their text. It does not enter a folder whose name starts with a dot or
// that skip names.
func walk(dir string, skip map[string]bool, keep func(name string) bool) ([]document, error) {
	tree := os.DirFS(dir)
	var out []document
	err := fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		base := path.Base(name)
		if entry.IsDir() {
			if name != "." && (strings.HasPrefix(base, ".") || skip[base]) {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !keep(name) {
			return nil
		}
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		out = append(out, document{name: name, text: string(data)})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, err
}

var moduleLine = regexp.MustCompile(`(?m)^module\s+(\S+)`)

type tree struct {
	documents []document
	backend   *backendReads
	goFiles   int
	err       error
}

var (
	readTree sync.Once
	theTree  tree
)

// repository reads the Markdown of the repository and the Go source of the
// backend, once for both tests.
func repository(t *testing.T) tree {
	t.Helper()
	readTree.Do(func() {
		moduleDir, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			theTree.err = err
			return
		}
		root := filepath.Dir(filepath.Dir(moduleDir))

		theTree.documents, err = walk(root, leftOutDirs, markdownName.MatchString)
		if err != nil {
			theTree.err = fmt.Errorf("read the Markdown under %s: %w", root, err)
			return
		}

		var module string
		source, err := walk(moduleDir, map[string]bool{"testdata": true, "node_modules": true, "vendor": true}, func(name string) bool {
			return name == "go.mod" || (strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"))
		})
		if err != nil {
			theTree.err = fmt.Errorf("read the Go source under %s: %w", moduleDir, err)
			return
		}
		texts := map[string]string{}
		for _, file := range source {
			if file.name == "go.mod" {
				if m := moduleLine.FindStringSubmatch(file.text); m != nil {
					module = m[1]
				}
				continue
			}
			if strings.HasSuffix(file.name, ".go") {
				texts[file.name] = file.text
			}
		}
		if module == "" {
			theTree.err = fmt.Errorf("%s has no go.mod with a module line", moduleDir)
			return
		}
		theTree.goFiles = len(texts)
		theTree.backend, theTree.err = readBackend(module, texts)
	})
	if theTree.err != nil {
		t.Fatal(theTree.err)
	}
	return theTree
}

func commandsOf(documents []document) []docCommand {
	var out []docCommand
	for _, doc := range documents {
		out = append(out, markdownCommands(doc.name, doc.text)...)
	}
	return out
}

func TestMarkdownCurlHeadersAreRead(t *testing.T) {
	repo := repository(t)
	backend := repo.backend

	// The backend's side was read.
	if len(backend.names) == 0 {
		t.Fatalf("no request header read was found in the %d Go files of the backend; the source reader reads nothing", repo.goFiles)
	}
	if !backend.reads("Authorization") || len(backend.schemes) == 0 {
		t.Fatalf("the source reader found no read of the Authorization header with a scheme it is compared with; it reads too little to judge a document")
	}
	for _, missing := range backend.missing {
		t.Errorf("%s is read as a request header and frameworkHeaders does not have it; add it there", missing)
	}
	for _, site := range backend.unresolved {
		t.Logf("a request header lookup whose name could not be followed, not counted as a read: %s", site)
	}
	for name, reason := range stackHeaders {
		if name != strings.ToLower(name) || strings.TrimSpace(reason) == "" {
			t.Errorf("stackHeaders entry %q needs a lower-case name and a reason", name)
		}
	}

	// The documents' side was read.
	commands := commandsOf(repo.documents)
	found, n := check(commands, backend)
	if n.addressed == 0 {
		t.Fatalf("no curl command addressed to AIM was found in %d Markdown files (%d curl commands in all); the Markdown reader reads nothing",
			len(repo.documents), n.commands)
	}
	if n.headers == 0 {
		t.Fatalf("the %d curl commands addressed to AIM give no header; the Markdown reader reads no -H option", n.addressed)
	}

	// "Addressed to AIM" is decided as internal/curlbodydocs decides it:
	// every command its reader returns is one this reader holds too.
	addressed := map[string]bool{}
	for _, cmd := range commands {
		if cmd.addressedToAIM() {
			addressed[fmt.Sprintf("%s:%d", cmd.file, cmd.line)] = true
		}
	}
	shared := 0
	for _, doc := range repo.documents {
		for _, cmd := range curlbodydocs.MarkdownCommands(doc.name, doc.text) {
			shared++
			if !addressed[fmt.Sprintf("%s:%d", cmd.File, cmd.Line)] {
				t.Errorf("%s:%d: internal/curlbodydocs reads a curl command to %s here and this reader does not take it as addressed to AIM; the two rules have parted",
					cmd.File, cmd.Line, cmd.Path)
			}
		}
	}
	if shared == 0 {
		t.Errorf("internal/curlbodydocs returned no command for the same documents; the comparison of the two readers compares nothing")
	}

	// The gaps against the list.
	ids := map[string]bool{}
	for _, g := range knownGaps {
		id := gapID(g.file, g.line, g.header)
		if ids[id] {
			t.Errorf("gaps.go lists %s twice", id)
		}
		ids[id] = true
		if strings.TrimSpace(g.reason) == "" {
			t.Errorf("gaps.go: %s has no reason", id)
		}
	}
	unlisted, stale := compareWithList(found, knownGaps)
	for _, line := range unlisted {
		t.Error(line)
	}
	for _, line := range stale {
		t.Error(line)
	}

	t.Logf("%d Markdown files, %d curl commands in fenced code blocks, %d addressed to AIM (%d of them also read by internal/curlbodydocs)",
		len(repo.documents), n.commands, n.addressed, shared)
	t.Logf("%d headers checked: %d handled by the HTTP stack, %d read by the backend, %d Authorization schemes compared; %d gaps, %d listed",
		n.headers, n.stack, n.read, n.schemes, len(found), len(knownGaps))
	t.Logf("%d headers of commands not addressed to AIM were left alone", n.otherHeaders)
	names := make([]string, 0, len(backend.names))
	for name := range backend.names {
		names = append(names, name)
	}
	sort.Strings(names)
	t.Logf("the backend reads %d request headers in %d Go files (%s) and parses the Authorization schemes %s",
		len(names), repo.goFiles, strings.Join(names, ", "), strings.Join(backend.schemeWords(), ", "))
}
