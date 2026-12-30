package jobs

import (
	"context"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
)

// modulePath reads the module's path from the go.mod two folders above this
// package.
func modulePath(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("read the module file: %v", err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	t.Fatal("the module file names no module")
	return ""
}

// Every Go file of the package, the test files too, imports the standard
// library and the facade's package and nothing else. The files are read from
// the folder, so a file added later is held to the same.
func TestThePackageImportsTheStandardLibraryAndTheFacadeOnly(t *testing.T) {
	facade := modulePath(t) + "/ext/core"
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 2 {
		t.Fatalf("read %d Go files in the package; it holds at least two, so the read is wrong", len(files))
	}
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: import %s: %v", file, spec.Path.Value, err)
			}
			// A package of the standard library has no dot in the first
			// element of its path; every other import path has one.
			first, _, _ := strings.Cut(imported, "/")
			if imported != facade && strings.Contains(first, ".") {
				t.Errorf("%s imports %q: the package imports the standard library and %s only", file, imported, facade)
			}
		}
	}
}

// Job and Provider are the ones of section 3.5 of the design: the fields and
// the method, with their types, and no other.
func TestJobAndProviderAreTheOnesOfTheDesign(t *testing.T) {
	job := reflect.TypeOf(Job{})
	want := []struct {
		name string
		kind reflect.Type
	}{
		{"Name", reflect.TypeOf("")},
		{"Interval", reflect.TypeOf(time.Duration(0))},
		{"Run", reflect.TypeOf(func(context.Context) error { return nil })},
	}
	if job.NumField() != len(want) {
		t.Fatalf("Job has %d fields, want %d", job.NumField(), len(want))
	}
	for i, field := range want {
		got := job.Field(i)
		if got.Name != field.name || got.Type != field.kind {
			t.Errorf("field %d of Job is %s %s, want %s %s", i+1, got.Name, got.Type, field.name, field.kind)
		}
	}

	provider := reflect.TypeOf((*Provider)(nil)).Elem()
	if provider.NumMethod() != 1 {
		t.Fatalf("Provider has %d methods, want one", provider.NumMethod())
	}
	method := provider.Method(0)
	wantMethod := reflect.TypeOf(func(core.Core) []Job { return nil })
	if method.Name != "Jobs" || method.Type != wantMethod {
		t.Errorf("the method of Provider is %s %s, want Jobs %s", method.Name, method.Type, wantMethod)
	}
}
