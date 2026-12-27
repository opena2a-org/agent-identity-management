package config

import (
	"errors"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Every file of the package, this one too, imports the standard library
// alone, so no exported name of the point has a type of the server's
// internal tree, or of any other module.
func TestThePointImportsTheStandardLibraryAlone(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var pointFiles int
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "_test.go") {
			pointFiles++
		}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: import %s: %v", name, spec.Path.Value, err)
			}
			// A package of the standard library has no dot in the first
			// element of its path; a module's path has one.
			if first, _, _ := strings.Cut(imported, "/"); strings.Contains(first, ".") {
				t.Errorf("%s imports %q; the point imports the standard library alone", name, imported)
			}
		}
	}
	if pointFiles < 1 {
		t.Fatalf("read %d files of the point; it holds config.go", pointFiles)
	}
}

// Invalid names the variable and the reason, and is found as a KeyError.
func TestInvalidNamesTheVariable(t *testing.T) {
	err := Invalid("SAMPLE_BATCH_SIZE", "the value must be a whole number from 1 to 100")
	if got, want := err.Error(), "SAMPLE_BATCH_SIZE: the value must be a whole number from 1 to 100"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	var keyErr *KeyError
	if !errors.As(err, &keyErr) || keyErr.Key != "SAMPLE_BATCH_SIZE" {
		t.Errorf("Invalid gave %#v, want a KeyError of SAMPLE_BATCH_SIZE", err)
	}
}
