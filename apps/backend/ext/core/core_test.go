package core

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// facadeNames are the exported names the facade declares.
var facadeNames = []string{"Agent", "Core", "ErrNotFound", "Queries"}

// majorVersionElement is the last element of an import path that is a major
// version, not the package's name.
var majorVersionElement = regexp.MustCompile(`^v[0-9]+$`)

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

// underInternalOrCmd says whether imported is a package under module's
// internal tree or its cmd tree.
func underInternalOrCmd(imported, module string) bool {
	for _, tree := range []string{"internal", "cmd"} {
		if imported == module+"/"+tree || strings.HasPrefix(imported, module+"/"+tree+"/") {
			return true
		}
	}
	return false
}

// sourceFile is one parsed file with the name each of its imports has in it.
type sourceFile struct {
	name    string
	imports map[string]string // the name in the file -> the import path
}

// localType is a type the package declares, with the file that declares it.
type localType struct {
	spec *ast.TypeSpec
	file *sourceFile
}

// facadeSources is the non-test Go files of one folder.
type facadeSources struct {
	module string
	types  map[string]localType
}

// held returns the types of module's internal or cmd tree that node holds,
// each written `<package>.<name>`. A type the package declares is followed
// into its own declaration, exported or not, so an internal type behind a
// local name is found. The body of a function literal is not a type and is
// not read.
func (s *facadeSources) held(node ast.Node, file *sourceFile, followed map[string]bool) []string {
	var found []string
	ast.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			found = append(found, s.held(n.Type, file, followed)...)
			return false
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok {
				if imported, ok := file.imports[pkg.Name]; ok {
					if underInternalOrCmd(imported, s.module) {
						found = append(found, imported+"."+n.Sel.Name)
					}
					return false
				}
			}
		case *ast.Ident:
			if local, ok := s.types[n.Name]; ok && !followed[n.Name] {
				followed[n.Name] = true
				found = append(found, s.held(local.spec, local.file, followed)...)
			}
		}
		return true
	})
	return found
}

// receiverName is the name of the type a method is declared on.
func receiverName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}

// exportedWithInternalTypes reads every exported declaration of the non-test
// Go files of dir: types, functions, methods of exported types, variables
// and constants. It returns the exported names of the package's top level,
// sorted, and one line for each declaration whose type holds a type from a
// package under module's internal or cmd tree, written
// `<file>: <declaration>: holds <package>.<type>`. A file that imports such
// a package with a dot is refused whole, since its names cannot be told
// apart.
func exportedWithInternalTypes(dir, module string) (exported, refused []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	sources := &facadeSources{module: module, types: map[string]localType{}}
	type parsed struct {
		file *sourceFile
		tree *ast.File
	}
	var files []parsed
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, err
		}
		file := &sourceFile{name: name, imports: map[string]string{}}
		for _, spec := range tree.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: import %s: %w", name, spec.Path.Value, err)
			}
			local := path.Base(imported)
			if majorVersionElement.MatchString(local) {
				local = path.Base(path.Dir(imported))
			}
			if spec.Name != nil {
				local = spec.Name.Name
			}
			switch {
			case local == ".":
				if underInternalOrCmd(imported, module) {
					refused = append(refused, fmt.Sprintf("%s: imports %q with a dot", name, imported))
				}
			case local != "_":
				file.imports[local] = imported
			}
		}
		for _, decl := range tree.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.TYPE {
				for _, spec := range gen.Specs {
					typeSpec := spec.(*ast.TypeSpec)
					sources.types[typeSpec.Name.Name] = localType{spec: typeSpec, file: file}
				}
			}
		}
		files = append(files, parsed{file: file, tree: tree})
	}

	judge := func(file *sourceFile, declaration string, nodes ...ast.Node) {
		var found []string
		for _, node := range nodes {
			if node != nil {
				found = append(found, sources.held(node, file, map[string]bool{})...)
			}
		}
		sort.Strings(found)
		for _, internal := range slices.Compact(found) {
			refused = append(refused, fmt.Sprintf("%s: %s: holds %s", file.name, declaration, internal))
		}
	}
	for _, f := range files {
		for _, decl := range f.tree.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if !decl.Name.IsExported() {
					continue
				}
				if decl.Recv == nil {
					exported = append(exported, decl.Name.Name)
					judge(f.file, decl.Name.Name, decl.Type)
					continue
				}
				if receiver := receiverName(decl.Recv); ast.IsExported(receiver) {
					judge(f.file, receiver+"."+decl.Name.Name, decl.Type)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						if spec.Name.IsExported() {
							exported = append(exported, spec.Name.Name)
							judge(f.file, spec.Name.Name, spec)
						}
					case *ast.ValueSpec:
						for _, name := range spec.Names {
							if !name.IsExported() {
								continue
							}
							exported = append(exported, name.Name)
							nodes := []ast.Node{}
							if spec.Type != nil {
								nodes = append(nodes, spec.Type)
							}
							for _, value := range spec.Values {
								nodes = append(nodes, value)
							}
							judge(f.file, name.Name, nodes...)
						}
					}
				}
			}
		}
	}
	sort.Strings(exported)
	sort.Strings(refused)
	return exported, refused, nil
}

// missingNames returns the names of want that exported does not hold.
func missingNames(exported, want []string) []string {
	var missing []string
	for _, name := range want {
		if !slices.Contains(exported, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// plantSource writes one Go file of package core into dir.
func plantSource(t *testing.T, dir, name, src string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("package core\n\n"+src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// No exported name of the facade has a type from the module's internal tree
// or its cmd tree in it, the facade declares its four names, and the rule
// refuses planted sources that break it.
func TestNoExportedNameOfCoreHasAnInternalType(t *testing.T) {
	module := modulePath(t)
	domain := module + "/internal/domain"
	server := module + "/cmd/server"

	t.Run("the facade", func(t *testing.T) {
		exported, refused, err := exportedWithInternalTypes(".", module)
		if err != nil {
			t.Fatal(err)
		}
		if len(exported) < len(facadeNames) {
			t.Errorf("read %d exported names, %q; the facade declares at least %d", len(exported), exported, len(facadeNames))
		}
		for _, name := range missingNames(exported, facadeNames) {
			t.Errorf("the facade does not declare %s; its exported names are %q", name, exported)
		}
		for _, line := range refused {
			t.Errorf("%s: no exported name of ext/core may have a type from the module's internal or cmd tree", line)
		}
	})

	planted := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "a field of an exported struct",
			src:  fmt.Sprintf("import %q\n\ntype Agent struct {\n\tName string\n\tInner *domain.Agent\n}\n", domain),
			want: []string{"planted.go: Agent: holds " + domain + ".Agent"},
		},
		{
			name: "a method of an exported interface",
			src:  fmt.Sprintf("import %q\n\ntype Core interface {\n\tAgent() ([]domain.Agent, error)\n}\n", domain),
			want: []string{"planted.go: Core: holds " + domain + ".Agent"},
		},
		{
			name: "a parameter of an exported function, under another import name",
			src:  fmt.Sprintf("import inner %q\n\nfunc Read(status map[string]inner.AgentStatus) {}\n", domain),
			want: []string{"planted.go: Read: holds " + domain + ".AgentStatus"},
		},
		{
			name: "an exported variable and an exported constant",
			src:  fmt.Sprintf("import %q\n\nvar Default domain.Agent\n\nvar Made = domain.Agent{}\n\nconst Kind domain.AgentType = \"x\"\n", domain),
			want: []string{
				"planted.go: Default: holds " + domain + ".Agent",
				"planted.go: Kind: holds " + domain + ".AgentType",
				"planted.go: Made: holds " + domain + ".Agent",
			},
		},
		{
			name: "a method of an exported type",
			src:  fmt.Sprintf("import %q\n\ntype Agent struct{}\n\nfunc (a *Agent) Inner() domain.Agent { return domain.Agent{} }\n", domain),
			want: []string{"planted.go: Agent.Inner: holds " + domain + ".Agent"},
		},
		{
			name: "an internal type behind a name of the package",
			src:  fmt.Sprintf("import %q\n\ntype hidden = domain.Agent\n\ntype wrapped struct{ inner hidden }\n\ntype Agent struct{ w []wrapped }\n", domain),
			want: []string{"planted.go: Agent: holds " + domain + ".Agent"},
		},
		{
			name: "a type of the server",
			src:  fmt.Sprintf("import %q\n\ntype Core interface{ Server() server.Thing }\n", server),
			want: []string{"planted.go: Core: holds " + server + ".Thing"},
		},
		{
			name: "an import with a dot",
			src:  fmt.Sprintf("import . %q\n\ntype Core interface{ Inner() Agent }\n", domain),
			want: []string{fmt.Sprintf("planted.go: imports %q with a dot", domain)},
		},
		{
			name: "types of the standard library and of other modules pass",
			src: "import (\n\t\"context\"\n\t\"database/sql\"\n\t\"log/slog\"\n\n\t\"example.com/other/internal/domain\"\n\t\"github.com/google/uuid\"\n)\n\n" +
				"type Core interface {\n\tLogger() *slog.Logger\n\tAgent(ctx context.Context, id uuid.UUID) (*sql.Rows, domain.Agent)\n}\n",
		},
		{
			name: "a name that is not exported is not judged",
			src:  fmt.Sprintf("import %q\n\ntype hidden struct{ inner domain.Agent }\n\nfunc read() domain.Agent { return domain.Agent{} }\n\nfunc (h hidden) Inner() domain.Agent { return h.inner }\n\ntype Agent struct{ Name string }\n", domain),
		},
	}
	for _, plant := range planted {
		t.Run("planted: "+plant.name, func(t *testing.T) {
			dir := t.TempDir()
			plantSource(t, dir, "planted.go", plant.src)
			_, refused, err := exportedWithInternalTypes(dir, module)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(refused, plant.want) {
				t.Fatalf("refused %q; want %q", refused, plant.want)
			}
		})
	}

	t.Run("planted: a test file is not read", func(t *testing.T) {
		dir := t.TempDir()
		plantSource(t, dir, "planted.go", "type Agent struct{ Name string }\n")
		plantSource(t, dir, "planted_test.go", fmt.Sprintf("import %q\n\ntype Fixture struct{ inner domain.Agent }\n", domain))
		exported, refused, err := exportedWithInternalTypes(dir, module)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(exported, []string{"Agent"}) || len(refused) != 0 {
			t.Fatalf("exported %q, refused %q; want only Agent and none refused", exported, refused)
		}
	})

	t.Run("planted: a facade short of a name is told", func(t *testing.T) {
		dir := t.TempDir()
		plantSource(t, dir, "planted.go", "import \"errors\"\n\ntype Core interface{}\n\ntype Agent struct{}\n\nvar ErrNotFound = errors.New(\"core: not found\")\n")
		exported, _, err := exportedWithInternalTypes(dir, module)
		if err != nil {
			t.Fatal(err)
		}
		if missing := missingNames(exported, facadeNames); len(exported) != 3 || !slices.Equal(missing, []string{"Queries"}) {
			t.Fatalf("exported %q, missing %q; want three names and Queries missing", exported, missing)
		}
	})
}
