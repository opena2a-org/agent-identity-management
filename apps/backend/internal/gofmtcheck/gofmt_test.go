package gofmtcheck

import (
	"bytes"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The test runs in this package's directory, apps/backend/internal/gofmtcheck.
const backendDir = "../.."

// leftOut lists the folders, as paths under apps/backend, whose files the
// test does not read.
var leftOut = []string{
	"internal/domain/secrets",
	"internal/infrastructure/secrets",
}

// goFiles lists the Go files under dir as gofmt finds them when it is given a
// folder: every file in every folder below it whose name ends in .go and does
// not start with a dot. A folder named in skip is not entered. The paths are
// relative to dir and written with slashes.
func goFiles(dir string, skip []string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if slices.Contains(skip, rel) {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".go") && !strings.HasPrefix(name, ".") {
			files = append(files, rel)
		}
		return nil
	})
	return files, err
}

// unformatted returns the files of the list that format.Source would change.
func unformatted(dir string, files []string) ([]string, error) {
	var changed []string
	for _, rel := range files {
		src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		formatted, err := format.Source(src)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(src, formatted) {
			changed = append(changed, rel)
		}
	}
	return changed, nil
}

// Every Go file under apps/backend outside the folders of leftOut is
// gofmt-formatted.
func TestBackendGoFilesAreGofmtFormatted(t *testing.T) {
	if _, err := os.Stat(filepath.Join(backendDir, "go.mod")); err != nil {
		t.Fatalf("apps/backend was not found from this directory: %v", err)
	}
	for _, dir := range leftOut {
		info, err := os.Stat(filepath.Join(backendDir, filepath.FromSlash(dir)))
		if err != nil || !info.IsDir() {
			t.Errorf("leftOut names %s, which is not a folder under apps/backend: take it off the list", dir)
		}
	}

	files, err := goFiles(backendDir, leftOut)
	if err != nil {
		t.Fatalf("list the Go files under apps/backend: %v", err)
	}
	// The list holds this file and files of other parts of the backend, so a
	// walk that went wrong fails here instead of checking nothing.
	for _, want := range []string{
		"internal/gofmtcheck/gofmt_test.go",
		"cmd/server/main.go",
		"tests/integration/test_helper.go",
	} {
		if !slices.Contains(files, want) {
			t.Fatalf("the walk of apps/backend did not find %s among its %d Go files", want, len(files))
		}
	}
	for _, rel := range files {
		for _, dir := range leftOut {
			if strings.HasPrefix(rel, dir+"/") {
				t.Fatalf("the walk read %s, which is under the left-out folder %s", rel, dir)
			}
		}
	}

	changed, err := unformatted(backendDir, files)
	if err != nil {
		t.Fatalf("format the Go files under apps/backend: %v", err)
	}
	for _, rel := range changed {
		t.Errorf("apps/backend/%s is not gofmt-formatted: run gofmt -w on it", rel)
	}
}

// The walk and the comparison, held against folders the test writes: a file
// gofmt would change is named, a formatted one is not, a folder on the skip
// list is not entered, and the names gofmt passes over are passed over.
func TestWalkNamesTheFilesGofmtWouldChange(t *testing.T) {
	const formatted = "package p\n\nfunc f() int {\n\treturn 1\n}\n"
	const spaced = "package p\n\nfunc f() int {\n    return 1\n}\n"

	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a/formatted.go", formatted)
	write("a/spaced.go", spaced)
	write("a/spaced_test.go", spaced)
	write("a/testdata/spaced.go", spaced)
	write("a/notes.txt", spaced)
	write("a/.hidden.go", spaced)
	write("a/skipped/spaced.go", spaced)
	write("b/skipped/spaced.go", spaced)

	files, err := goFiles(dir, []string{"a/skipped"})
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := []string{
		"a/formatted.go",
		"a/spaced.go",
		"a/spaced_test.go",
		"a/testdata/spaced.go",
		"b/skipped/spaced.go",
	}
	if !slices.Equal(files, wantFiles) {
		t.Fatalf("goFiles listed %v, want %v", files, wantFiles)
	}

	changed, err := unformatted(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	wantChanged := []string{
		"a/spaced.go",
		"a/spaced_test.go",
		"a/testdata/spaced.go",
		"b/skipped/spaced.go",
	}
	if !slices.Equal(changed, wantChanged) {
		t.Fatalf("unformatted named %v, want %v", changed, wantChanged)
	}

	write("c/broken.go", "package p\n\nfunc f( {\n")
	if _, err := unformatted(dir, []string{"c/broken.go"}); err == nil {
		t.Fatal("unformatted gave no error for a file that does not parse")
	}
}
