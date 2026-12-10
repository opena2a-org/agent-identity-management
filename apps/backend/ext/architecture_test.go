package ext

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// entryFolder is the one folder under the tree whose files may import under
// the module's internal tree and its cmd tree: the entry, ext/server.
const entryFolder = "server"

// modulePath reads the module's path from the go.mod in the folder above this
// package.
func modulePath(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "go.mod"))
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

// refusedImports reads the imports of every Go file under root, test files
// too, and returns one line for each import of a package under module's
// internal or cmd tree, written `<file>: imports "<package>"` with the file's
// path from root. A file under root's server folder is not judged. It also
// returns how many files it read.
func refusedImports(root, module string) (refused []string, read int, err error) {
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		read++
		if strings.HasPrefix(rel, entryFolder+"/") {
			return nil
		}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("%s: import %s: %w", rel, spec.Path.Value, err)
			}
			for _, tree := range []string{"internal", "cmd"} {
				if imported == module+"/"+tree || strings.HasPrefix(imported, module+"/"+tree+"/") {
					refused = append(refused, fmt.Sprintf("%s: imports %q", rel, imported))
				}
			}
		}
		return nil
	})
	return refused, read, err
}

// plant writes a Go file at rel under root that imports each of imports.
func plant(t *testing.T, root, rel string, imports ...string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	src.WriteString("package planted\n\n")
	for _, imported := range imports {
		fmt.Fprintf(&src, "import _ %q\n", imported)
	}
	if err := os.WriteFile(path, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// No file of the tree imports a package under the module's internal tree or
// its cmd tree.
func TestNoPackageUnderExtImportsInternalOrTheServer(t *testing.T) {
	refused, read, err := refusedImports(".", modulePath(t))
	if err != nil {
		t.Fatal(err)
	}
	if read < 4 {
		t.Fatalf("read %d Go files under the tree; it holds at least four, so the walk is wrong", read)
	}
	for _, line := range refused {
		t.Errorf("%s: only the entry, ext/%s, may import under internal or cmd", line, entryFolder)
	}
}

// The rule refuses a planted file by its path and its import, in a test file
// as in any other, and lets the same file be under the entry's folder.
func TestTheImportRuleRefusesAPlantedFileAndAllowsTheEntry(t *testing.T) {
	module := modulePath(t)
	internalPackage := module + "/internal/domain"
	serverPackage := module + "/cmd/server"

	t.Run("a file of a point that imports under internal is refused", func(t *testing.T) {
		root := t.TempDir()
		plant(t, root, "health/planted.go", "context", internalPackage)
		refused, read, err := refusedImports(root, module)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("health/planted.go: imports %q", internalPackage)
		if read != 1 || len(refused) != 1 || refused[0] != want {
			t.Fatalf("read %d files, refused %q; want one file read and one line, %q", read, refused, want)
		}
	})

	t.Run("a test file is held to the same rule", func(t *testing.T) {
		root := t.TempDir()
		plant(t, root, "sample/planted_test.go", internalPackage)
		refused, _, err := refusedImports(root, module)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("sample/planted_test.go: imports %q", internalPackage)
		if len(refused) != 1 || refused[0] != want {
			t.Fatalf("refused %q; want one line, %q", refused, want)
		}
	})

	t.Run("an import of the server is refused", func(t *testing.T) {
		root := t.TempDir()
		plant(t, root, "planted.go", serverPackage)
		refused, _, err := refusedImports(root, module)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("planted.go: imports %q", serverPackage)
		if len(refused) != 1 || refused[0] != want {
			t.Fatalf("refused %q; want one line, %q", refused, want)
		}
	})

	t.Run("the same file under the entry's folder passes", func(t *testing.T) {
		root := t.TempDir()
		plant(t, root, entryFolder+"/planted.go", "context", internalPackage, serverPackage)
		refused, read, err := refusedImports(root, module)
		if err != nil {
			t.Fatal(err)
		}
		if read != 1 || len(refused) != 0 {
			t.Fatalf("read %d files, refused %q; want one file read and none refused", read, refused)
		}
	})

	t.Run("a package of another name is not taken for internal", func(t *testing.T) {
		root := t.TempDir()
		plant(t, root, "health/planted.go", module+"/internalised/thing", module+"/ext/health", "example.com/other/internal/thing")
		refused, _, err := refusedImports(root, module)
		if err != nil {
			t.Fatal(err)
		}
		if len(refused) != 0 {
			t.Fatalf("refused %q; want none", refused)
		}
	})
}
