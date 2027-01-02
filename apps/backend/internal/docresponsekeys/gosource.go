package docresponsekeys

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
)

// Source is the set of JSON keys Go source can emit: the names in the json
// tags of struct fields, and the string keys of maps, written in a map
// literal (fiber.Map{"error": msg}) or set on a map that exists
// (response["externalIdentity"] = identity). Each key is kept with the first
// place it was read at.
type Source struct {
	Files    int // the Go files read
	Packages int // the packages AddProgram read
	where    map[string]string
}

// NewSource returns an empty set.
func NewSource() *Source {
	return &Source{where: map[string]string{}}
}

// Emits reports whether the source read so far can emit the key.
func (s *Source) Emits(key string) bool {
	_, ok := s.where[key]
	return ok
}

// Where returns the first place the key was read at, as file:line, or "".
func (s *Source) Where(key string) string {
	return s.where[key]
}

// Len returns the number of distinct keys read.
func (s *Source) Len() int {
	return len(s.where)
}

// Add reads one Go file's text. name is only used to say where a key stands.
func (s *Source) Add(name string, src []byte) error {
	_, err := s.add(name, src)
	return err
}

// add reads one Go file's text and returns the import paths it names.
func (s *Source) add(name string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	s.Files++
	var imports []string
	for _, spec := range file.Imports {
		if p, err := strconv.Unquote(spec.Path.Value); err == nil {
			imports = append(imports, p)
		}
	}
	note := func(key string, pos token.Pos) {
		if key == "" {
			return
		}
		if _, ok := s.where[key]; !ok {
			s.where[key] = fmt.Sprintf("%s:%d", name, fset.Position(pos).Line)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.StructType:
			if n.Fields == nil {
				return true
			}
			for _, field := range n.Fields.List {
				if field.Tag == nil {
					continue
				}
				tag, err := strconv.Unquote(field.Tag.Value)
				if err != nil {
					continue
				}
				value, ok := reflect.StructTag(tag).Lookup("json")
				if !ok {
					continue
				}
				key, _, _ := strings.Cut(value, ",")
				switch {
				case key == "-" && value == "-":
					// The field is never written.
				case key != "":
					note(key, field.Tag.Pos())
				default:
					// `json:",omitempty"` names no key: the field's own
					// name is the one encoding/json writes.
					for _, id := range field.Names {
						note(id.Name, field.Tag.Pos())
					}
				}
			}
		case *ast.CompositeLit:
			// Only a map literal can have a string as the key of an element.
			for _, elt := range n.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				lit, ok := kv.Key.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				if key, err := strconv.Unquote(lit.Value); err == nil {
					note(key, lit.Pos())
				}
			}
		case *ast.AssignStmt:
			// A key set on a map that exists: m["key"] = value.
			for _, lhs := range n.Lhs {
				index, ok := lhs.(*ast.IndexExpr)
				if !ok {
					continue
				}
				lit, ok := index.Index.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				if key, err := strconv.Unquote(lit.Value); err == nil {
					note(key, lit.Pos())
				}
			}
		}
		return true
	})
	return imports, nil
}

// ModulePath returns the module path the go.mod in moduleDir declares.
func ModulePath(moduleDir string) (string, error) {
	mod, err := os.ReadFile(filepath.Join(moduleDir, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(mod), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "module" {
			return strings.Trim(fields[1], `"`), nil
		}
	}
	return "", fmt.Errorf("%s has no module line", filepath.Join(moduleDir, "go.mod"))
}

// AddProgram reads the Go source a program of the module is built from: the
// non-test files of the package in the folder mainDir, and of every package
// of the module it imports, directly or through another. moduleDir is the
// folder of go.mod; mainDir and the places of the keys are slash-separated
// paths under it.
//
// Source no program of that name links is not read: a key that stands only
// in a lint command, a generator or a test helper is not one the program can
// emit. A file whose name ends in _test.go is not read, and what it imports
// is not followed.
func (s *Source) AddProgram(moduleDir, mainDir string) error {
	module, err := ModulePath(moduleDir)
	if err != nil {
		return err
	}
	queue := []string{path.Clean(mainDir)}
	queued := map[string]bool{queue[0]: true}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(filepath.Join(moduleDir, filepath.FromSlash(dir)))
		if err != nil {
			return err
		}
		read := 0
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") ||
				strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				continue
			}
			rel := path.Join(dir, name)
			src, err := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(rel)))
			if err != nil {
				return err
			}
			imports, err := s.add(rel, src)
			if err != nil {
				return err
			}
			read++
			for _, imported := range imports {
				next := "."
				if imported != module {
					var inModule bool
					if next, inModule = strings.CutPrefix(imported, module+"/"); !inModule {
						continue
					}
				}
				if !queued[next] {
					queued[next] = true
					queue = append(queue, next)
				}
			}
		}
		if read == 0 {
			return fmt.Errorf("%s has no Go file to read", dir)
		}
		s.Packages++
	}
	return nil
}
