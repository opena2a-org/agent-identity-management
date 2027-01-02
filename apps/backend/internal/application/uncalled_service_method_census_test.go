package application

// Census of every exported service method that nothing outside tests calls.
//
// A check that exists as a tested function, and that no route, job or
// start-up step ever calls, does not run. Its unit tests pass all the same,
// so the test run does not show that the function is not part of the product,
// and a reader takes a tested exported method for a working feature. This
// census makes the gap visible the day it opens.
//
// The set is derived from the source. Every non-test Go file of the backend
// module under cmd, internal and ext is read from disk, parsed, and
// type-checked package by package with go/types. The importer is written
// here: it maps an import path of this module to its folder and answers an
// empty package for every other path, the standard library included. The
// type errors that follow are collected and ignored; a selection on one of
// the module's own types is still resolved. No program is started and nothing
// outside the machine is reached.
//
// In scope: every exported method whose receiver is a named type declared at
// package level in a non-test file of internal/application. Every method of
// such a type, exported or not, is a point in a call graph. A method is
// called when a non-test file of the module calls it or takes it as a method
// value
//   - on its type or on a pointer to it, also when it is promoted through an
//     embedded field;
//   - through an interface that the type implements: the call counts for
//     every in-scope type that satisfies that interface, since the handlers
//     reach the services through interfaces.
//
// A call made inside a method of an in-scope type counts only when that
// method is itself reached, so a method called only by an uncalled method is
// reported with it, whichever in-scope type the caller belongs to. A call
// made anywhere else (a function, a handler, a package-level initialiser,
// cmd/server) always counts.
//
// The written list is uncalled_service_methods.tsv beside this file: one row
// per method with no caller, with one of a small fixed set of reason kinds
// and one sentence. The comparison fails in both directions: a method with no
// caller that is not listed, and a listed method that has a caller or no
// longer exists. The planted-control tests hand the same scanner a small
// module held in memory, with one method in each shape it must tell apart.
//
// Changing the list is a deliberate act: wire the method, remove it, or list
// it with a reason, in the same change that opens or closes the gap.
//
// Known limits, stated so a green run is not read as more than it is:
//   - a call made by reflection, or by a name held in a string, is not seen;
//   - a method reached only through an interface that its type happens to
//     satisfy is counted as called, even if no value of that type is ever put
//     behind the interface;
//   - an interface is matched on its method names and on the parts of each
//     signature that the module itself declares; a parameter whose type comes
//     from outside the module matches any other such parameter;
//   - the standard library calls some methods by their name alone: Unwrap,
//     Is and As of an error, String, MarshalJSON, UnmarshalJSON, MarshalText,
//     UnmarshalText, and Scan and Value of a database column. A method with
//     one of those names and the same number of parameters and results is
//     left out of the census, whether or not anything hands its type to the
//     standard library; Error is counted through the built-in error
//     interface. Any other method that only code outside the module calls,
//     through an interface declared outside the module, is reported and has
//     to be listed;
//   - a call on a value whose type the source does not spell out and that
//     comes from a function outside the module is not resolved;
//   - a method of a generic type is matched on direct calls only, not
//     through an interface;
//   - a file is read whatever its build constraint says, except one marked
//     "ignore";
//   - functions that are not methods, repositories, handlers and middleware
//     are out of scope: a handler method with no route, or a repository
//     method reached only from an uncalled service method, is not reported;
//   - "called" means a call is written, not that it runs: a call behind a
//     condition that is never true counts.

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// uncalledListFile is the written list, beside this file.
const uncalledListFile = "uncalled_service_methods.tsv"

// The reason kinds a row of the list may carry. The sentence of a row says
// what the kind leaves open: which decision, which later change, which other
// method, which task.
const (
	uncalledKindTestHook        = "test-hook"        // exists only so a test can reach inside
	uncalledKindProductDecision = "product-decision" // awaiting a product decision; the sentence says which
	uncalledKindStartUpLater    = "start-up-later"   // attached at start-up by a later change; the sentence says which
	uncalledKindDuplicate       = "duplicate"        // duplicate of another method that is the one in use; the sentence names it
	uncalledKindRemove          = "remove"           // to be removed; the sentence names the task or says "none yet"
)

var uncalledKinds = map[string]bool{
	uncalledKindTestHook:        true,
	uncalledKindProductDecision: true,
	uncalledKindStartUpLater:    true,
	uncalledKindDuplicate:       true,
	uncalledKindRemove:          true,
}

// uncalledEntry is one row of the written list.
type uncalledEntry struct {
	method   string // Type.Method
	kind     string
	sentence string
	line     int
}

// uncalledParseList reads the written list: one row per method, three
// tab-separated columns (Type.Method, reason kind, one sentence). A line that
// is empty or starts with '#' is skipped. Every fault is returned as one
// sentence; a row with a fault is not returned as an entry.
func uncalledParseList(src string) (entries []uncalledEntry, faults []string) {
	seen := map[string]int{}
	sc := bufio.NewScanner(strings.NewReader(src))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 3 {
			faults = append(faults, fmt.Sprintf("line %d: want 3 tab-separated columns (Type.Method, kind, sentence), got %d", n, len(cols)))
			continue
		}
		e := uncalledEntry{method: strings.TrimSpace(cols[0]), kind: strings.TrimSpace(cols[1]), sentence: strings.TrimSpace(cols[2]), line: n}
		typ, method, ok := strings.Cut(e.method, ".")
		switch {
		case !ok || typ == "" || method == "" || strings.ContainsAny(e.method, " \t") || strings.Contains(method, "."):
			faults = append(faults, fmt.Sprintf("line %d: the first column must be Type.Method, got %q", n, e.method))
		case !uncalledKinds[e.kind]:
			faults = append(faults, fmt.Sprintf("line %d: %s has the reason kind %q, which is not one of the fixed set", n, e.method, e.kind))
		case e.sentence == "":
			faults = append(faults, fmt.Sprintf("line %d: %s has no sentence; say why it has no caller", n, e.method))
		case seen[e.method] != 0:
			faults = append(faults, fmt.Sprintf("line %d: %s is already listed on line %d", n, e.method, seen[e.method]))
		default:
			seen[e.method] = n
			entries = append(entries, e)
		}
	}
	return entries, faults
}

// uncalledModule is the source the scanner reads: a module path, its files
// by slash-separated path from the module root, and the folder whose types
// are in scope. Test files may be among the files; the scanner skips them.
type uncalledModule struct {
	path   string
	files  map[string]string
	target string
}

// uncalledScan is what the scanner found in one module.
type uncalledScan struct {
	// methods is every exported method in scope, as Type.Method, with the
	// place it is declared.
	methods map[string]string
	// callers is, for each method in scope that is reached, one place that
	// calls it.
	callers map[string]string
}

// uncalled returns the exported methods in scope that nothing reaches.
func (s *uncalledScan) uncalled() []string {
	var out []string
	for m := range s.methods {
		if _, ok := s.callers[m]; !ok {
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

// uncalledScanner type-checks the module's packages from their parsed source.
// It is its own importer.
type uncalledScanner struct {
	mod      uncalledModule
	fset     *token.FileSet
	dirs     map[string][]*ast.File
	pkgs     map[string]*types.Package
	infos    map[string]*types.Info
	checking map[string]bool
	outside  map[string]*types.Package
}

// Import answers the module's own package for one of its import paths and an
// empty package for every other path.
func (s *uncalledScanner) Import(importPath string) (*types.Package, error) {
	if importPath == "unsafe" {
		return types.Unsafe, nil
	}
	if importPath == s.mod.path || strings.HasPrefix(importPath, s.mod.path+"/") {
		dir := strings.TrimPrefix(strings.TrimPrefix(importPath, s.mod.path), "/")
		if pkg := s.check(dir); pkg != nil {
			return pkg, nil
		}
	}
	if pkg, ok := s.outside[importPath]; ok {
		return pkg, nil
	}
	name := path.Base(importPath)
	if len(name) > 1 && name[0] == 'v' && strings.Trim(name[1:], "0123456789") == "" {
		name = path.Base(path.Dir(importPath))
	}
	pkg := types.NewPackage(importPath, name)
	pkg.MarkComplete()
	s.outside[importPath] = pkg
	return pkg, nil
}

// check type-checks the package in dir once. Type errors are expected, since
// nothing outside the module is known, and are ignored. A folder that imports
// itself through others is answered nil while it is being checked.
func (s *uncalledScanner) check(dir string) *types.Package {
	if pkg, ok := s.pkgs[dir]; ok {
		return pkg
	}
	files := s.dirs[dir]
	if len(files) == 0 || s.checking[dir] {
		return nil
	}
	s.checking[dir] = true
	info := &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: s, Error: func(error) {}, FakeImportC: true}
	importPath := s.mod.path
	if dir != "" {
		importPath += "/" + dir
	}
	pkg, _ := conf.Check(importPath, s.fset, files, info)
	s.pkgs[dir] = pkg
	s.infos[dir] = info
	return pkg
}

// uncalledRun parses and type-checks the module and builds the call graph of
// the methods in scope.
func uncalledRun(mod uncalledModule) (*uncalledScan, error) {
	s := &uncalledScanner{
		mod:      mod,
		fset:     token.NewFileSet(),
		dirs:     map[string][]*ast.File{},
		pkgs:     map[string]*types.Package{},
		infos:    map[string]*types.Info{},
		checking: map[string]bool{},
		outside:  map[string]*types.Package{},
	}

	names := make([]string, 0, len(mod.files))
	for name := range mod.files {
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	parsed := map[string][]*ast.File{}
	for _, name := range names {
		file, err := parser.ParseFile(s.fset, name, mod.files[name], parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		if uncalledBuildIgnored(file) {
			continue
		}
		parsed[path.Dir(name)] = append(parsed[path.Dir(name)], file)
	}
	// A folder holds one package; if a stray file names another, keep the
	// package most of the folder's files name.
	for dir, files := range parsed {
		count := map[string]int{}
		best := ""
		for _, f := range files {
			count[f.Name.Name]++
			if count[f.Name.Name] > count[best] || (count[f.Name.Name] == count[best] && f.Name.Name < best) {
				best = f.Name.Name
			}
		}
		for _, f := range files {
			if f.Name.Name == best {
				s.dirs[dir] = append(s.dirs[dir], f)
			}
		}
	}

	target := s.check(mod.target)
	if target == nil {
		return nil, fmt.Errorf("no package in %s", mod.target)
	}
	dirs := make([]string, 0, len(s.dirs))
	for dir := range s.dirs {
		dirs = append(dirs, dir)
		s.check(dir)
	}
	sort.Strings(dirs)

	// The types in scope and their methods.
	scan := &uncalledScan{methods: map[string]string{}, callers: map[string]string{}}
	var scope []*types.Named
	scopeNames := target.Scope().Names()
	for _, name := range scopeNames {
		tn, ok := target.Scope().Lookup(name).(*types.TypeName)
		if !ok || tn.IsAlias() {
			continue
		}
		named, ok := tn.Type().(*types.Named)
		if !ok {
			continue
		}
		scope = append(scope, named)
		for i := 0; i < named.NumMethods(); i++ {
			m := named.Method(i)
			if m.Exported() && !uncalledByStandardLibrary(m) {
				scan.methods[name+"."+m.Name()] = s.fset.Position(m.Pos()).String()
			}
		}
	}

	// key names a method of an in-scope type, exported or not; "" otherwise.
	key := func(fn *types.Func) string {
		sig, ok := fn.Type().(*types.Signature)
		if !ok || sig.Recv() == nil {
			return ""
		}
		t := types.Unalias(sig.Recv().Type())
		if p, ok := t.(*types.Pointer); ok {
			t = types.Unalias(p.Elem())
		}
		named, ok := t.(*types.Named)
		if !ok {
			return ""
		}
		obj := named.Origin().Obj()
		if obj.Pkg() != target || obj.Parent() != target.Scope() {
			return ""
		}
		return obj.Name() + "." + fn.Name()
	}

	// implementers answers, for an interface, the in-scope types whose
	// pointer satisfies it.
	implCache := map[*types.Interface][]*types.Named{}
	implementers := func(iface *types.Interface) []*types.Named {
		if out, ok := implCache[iface]; ok {
			return out
		}
		var out []*types.Named
		if iface.NumMethods() > 0 {
			for _, named := range scope {
				if named.TypeParams().Len() > 0 || types.IsInterface(named) {
					continue
				}
				if m, _ := types.MissingMethod(types.NewPointer(named), iface, true); m == nil {
					out = append(out, named)
				}
			}
		}
		implCache[iface] = out
		return out
	}

	// edges[caller] lists what the caller calls; the caller "" is every place
	// that is not a method of an in-scope type.
	type edge struct{ to, at string }
	edges := map[string][]edge{}
	for _, dir := range dirs {
		info := s.infos[dir]
		if info == nil {
			continue
		}
		for _, file := range s.dirs[dir] {
			for _, decl := range file.Decls {
				caller := ""
				if fd, ok := decl.(*ast.FuncDecl); ok {
					if fn, ok := info.Defs[fd.Name].(*types.Func); ok {
						caller = key(fn)
					}
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					se, ok := n.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					sel := info.Selections[se]
					if sel == nil || sel.Kind() == types.FieldVal {
						return true
					}
					fn, ok := sel.Obj().(*types.Func)
					if !ok {
						return true
					}
					fn = fn.Origin()
					at := s.fset.Position(se.Sel.Pos()).String()
					if caller != "" {
						at += " (in " + caller + ")"
					}
					var iface *types.Interface
					if i, ok := sel.Recv().Underlying().(*types.Interface); ok {
						iface = i
					} else if sig, ok := fn.Type().(*types.Signature); ok && sig.Recv() != nil {
						if i, ok := sig.Recv().Type().Underlying().(*types.Interface); ok {
							iface = i
						}
					}
					if iface == nil {
						if to := key(fn); to != "" {
							edges[caller] = append(edges[caller], edge{to, at})
						}
						return true
					}
					for _, named := range implementers(iface) {
						obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(named), true, target, fn.Name())
						if m, ok := obj.(*types.Func); ok {
							if to := key(m.Origin()); to != "" {
								edges[caller] = append(edges[caller], edge{to, at + " through an interface"})
							}
						}
					}
					return true
				})
			}
		}
	}

	// Reach every method from the places that are not methods in scope.
	queue := []string{""}
	for len(queue) > 0 {
		from := queue[0]
		queue = queue[1:]
		for _, e := range edges[from] {
			if _, seen := scan.callers[e.to]; seen {
				continue
			}
			scan.callers[e.to] = e.at
			queue = append(queue, e.to)
		}
	}
	return scan, nil
}

// uncalledStandardLibraryNames is the methods the standard library calls by
// name, each with its number of parameters and results.
var uncalledStandardLibraryNames = map[string][2]int{
	"Unwrap":        {0, 1},
	"Is":            {1, 1},
	"As":            {1, 1},
	"String":        {0, 1},
	"MarshalJSON":   {0, 2},
	"UnmarshalJSON": {1, 1},
	"MarshalText":   {0, 2},
	"UnmarshalText": {1, 1},
	"Scan":          {1, 1},
	"Value":         {0, 2},
}

// uncalledByStandardLibrary reports whether a method has a name and a shape
// the standard library calls without the module writing the call.
func uncalledByStandardLibrary(m *types.Func) bool {
	shape, ok := uncalledStandardLibraryNames[m.Name()]
	if !ok {
		return false
	}
	sig, ok := m.Type().(*types.Signature)
	return ok && sig.Params().Len() == shape[0] && sig.Results().Len() == shape[1]
}

// uncalledBuildIgnored reports whether a file is marked "//go:build ignore".
func uncalledBuildIgnored(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "//go:build") && strings.Contains(c.Text, "ignore") {
				return true
			}
		}
	}
	return false
}

// uncalledCompare compares what the scanner found with the written list, in
// both directions, and returns one sentence per difference.
func uncalledCompare(scan *uncalledScan, entries []uncalledEntry) []string {
	const what = "In the same change, wire it to a route, a job or a start-up step, remove it, or list it in " + uncalledListFile + " with a reason."
	listed := map[string]bool{}
	var out []string
	for _, e := range entries {
		listed[e.method] = true
		if _, ok := scan.methods[e.method]; !ok {
			out = append(out, fmt.Sprintf("%s is listed on line %d of %s as a method nothing calls, but no exported method of that name exists on that type any more. Remove its row in the same change that removed or renamed it.", e.method, e.line, uncalledListFile))
			continue
		}
		if at, ok := scan.callers[e.method]; ok {
			out = append(out, fmt.Sprintf("%s is listed on line %d of %s as a method nothing calls, but it now has a caller at %s. Remove its row in the same change that wired it.", e.method, e.line, uncalledListFile, at))
		}
	}
	for _, m := range scan.uncalled() {
		if !listed[m] {
			out = append(out, fmt.Sprintf("%s (%s) is an exported service method that nothing outside tests calls, so what it does is not part of the running product. %s", m, scan.methods[m], what))
		}
	}
	return out
}

// uncalledBackend reads every Go file of the backend module under cmd,
// internal and ext from disk.
func uncalledBackend(t *testing.T) (uncalledModule, string) {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "runtime.Caller failed")
	here := filepath.Dir(thisFile)
	root := filepath.Clean(filepath.Join(here, "..", ".."))

	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	require.NoError(t, err)
	mod := uncalledModule{files: map[string]string{}, target: "internal/application"}
	for _, line := range strings.Split(string(gomod), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			mod.path = strings.TrimSpace(rest)
			break
		}
	}
	require.NotEmpty(t, mod.path, "go.mod names no module")

	for _, top := range []string{"cmd", "internal", "ext"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			mod.files[filepath.ToSlash(rel)] = string(src)
			return nil
		})
		require.NoError(t, err)
	}
	return mod, filepath.Join(here, uncalledListFile)
}

// TestUncalledServiceMethodCensus_ListMatchesSource is the census: the
// exported service methods that nothing outside tests calls are exactly the
// rows of the written list.
func TestUncalledServiceMethodCensus_ListMatchesSource(t *testing.T) {
	t.Parallel()
	mod, listPath := uncalledBackend(t)
	list, err := os.ReadFile(listPath)
	require.NoError(t, err, "the written list of service methods that nothing calls must be beside this test")
	entries, faults := uncalledParseList(string(list))
	for _, f := range faults {
		t.Errorf("%s: %s", uncalledListFile, f)
	}

	scan, err := uncalledRun(mod)
	require.NoError(t, err)

	// The scanner must have seen the tree: a census that resolves nothing
	// would report every method, and one that reads nothing would report none.
	require.Greater(t, len(scan.methods), 300, "the scanner found too few exported service methods to have read internal/application")
	require.Greater(t, len(scan.callers), 300, "the scanner resolved too few calls to have type-checked the module")

	for _, problem := range uncalledCompare(scan, entries) {
		t.Error(problem)
	}
}

// TestUncalledServiceMethodCensus_EveryEntryHasAKindAndASentence asserts the
// shape of the written list on its own, without reading the source.
func TestUncalledServiceMethodCensus_EveryEntryHasAKindAndASentence(t *testing.T) {
	_, listPath := uncalledBackend(t)
	list, err := os.ReadFile(listPath)
	require.NoError(t, err)
	entries, faults := uncalledParseList(string(list))
	assert.Empty(t, faults)
	require.NotEmpty(t, entries)
	for _, e := range entries {
		assert.True(t, uncalledKinds[e.kind], "%s: kind %q", e.method, e.kind)
		assert.NotEmpty(t, e.sentence, "%s: sentence", e.method)
		assert.GreaterOrEqual(t, len(strings.Fields(e.sentence)), 4, "%s: the sentence must say why, in words", e.method)
	}
}

// TestUncalledServiceMethodCensus_ListFaultsAreReported hands the list reader
// one row with each fault it must refuse.
func TestUncalledServiceMethodCensus_ListFaultsAreReported(t *testing.T) {
	src := strings.Join([]string{
		"# a comment",
		"",
		"Service.Good\ttest-hook\tOnly a test sets it.",
		"Service.NoSentence\tremove\t",
		"Service.Blank\tremove\t   ",
		"Service.BadKind\tunused\tNobody needs it.",
		"Service.TwoColumns\tremove",
		"JustAName\tremove\tNo type is named.",
		"Service.Good\tremove\tListed twice.",
	}, "\n")
	entries, faults := uncalledParseList(src)
	require.Len(t, entries, 1)
	assert.Equal(t, uncalledEntry{method: "Service.Good", kind: uncalledKindTestHook, sentence: "Only a test sets it.", line: 3}, entries[0])
	require.Len(t, faults, 6)
	joined := strings.Join(faults, "\n")
	assert.Contains(t, joined, "line 4: Service.NoSentence has no sentence")
	assert.Contains(t, joined, "line 5: Service.Blank has no sentence")
	assert.Contains(t, joined, `line 6: Service.BadKind has the reason kind "unused"`)
	assert.Contains(t, joined, "line 7: want 3 tab-separated columns")
	assert.Contains(t, joined, `line 8: the first column must be Type.Method, got "JustAName"`)
	assert.Contains(t, joined, "line 9: Service.Good is already listed on line 3")
}

// uncalledPlanted is a small module held in memory with one method in each
// shape the scanner must tell apart. The letters are those of the test below.
func uncalledPlanted() uncalledModule {
	return uncalledModule{
		path:   "planted.example/mod",
		target: "internal/application",
		files: map[string]string{
			"internal/application/alpha.go": `package application

import (
	"context"

	"github.com/google/uuid"
)

type Alpha struct{ beta *Beta }

// (a) nothing calls it.
func (a *Alpha) Nothing(ctx context.Context, id uuid.UUID) error { return nil }

// (b) only a test file calls it.
func (a *Alpha) OnlyFromTest() {}

// (c) called only through an interface that Alpha implements.
func (a *Alpha) ThroughInterface(ctx context.Context, id uuid.UUID) (string, error) { return "", nil }

// (d) Alpha.Deactivate is called; Beta.Deactivate is not.
func (a *Alpha) Deactivate(ctx context.Context, id uuid.UUID) error { return nil }

// (e) taken as a method value.
func (a *Alpha) AsValue() {}

// (f) Sweep is not called; SweepOne is called only by Sweep, through an
// unexported method.
func (a *Alpha) Sweep() { a.sweepEach() }
func (a *Alpha) sweepEach() { a.SweepOne() }
func (a *Alpha) SweepOne() {}

// Called from cmd/server, and calls Beta.Helped: a call from another
// in-scope type counts when its caller is reached.
func (a *Alpha) Run() { a.beta.Helped() }

// Called by nothing, and the only caller of Beta.OnlyFromUncalled.
func (a *Alpha) Idle() { a.beta.OnlyFromUncalled() }

// Two methods that call each other and that nothing else calls.
func (a *Alpha) Ping() { a.Pong() }
func (a *Alpha) Pong() { a.Ping() }

// NewAlpha is a function, not a method: its call counts.
func NewAlpha() *Alpha {
	a := &Alpha{}
	a.FromConstructor()
	return a
}
func (a *Alpha) FromConstructor() {}
`,
			"internal/application/beta.go": `package application

import (
	"context"

	"github.com/google/uuid"
)

type Beta struct{}

func (b *Beta) Deactivate(ctx context.Context, id uuid.UUID) error { return nil }
func (b *Beta) Helped()                                           {}
func (b *Beta) OnlyFromUncalled()                                 {}

// Beta has ThroughInterface too, with another signature, so it does not
// satisfy the handlers' interface and the call there is not a call of it.
func (b *Beta) ThroughInterface(n int) (string, error) { return "", nil }

// Embedded promotes Base.Promoted; the call is written on Embedded.
type Base struct{}

func (b *Base) Promoted() {}
func (b *Base) Unpromoted() {}

type Embedded struct{ Base }

// failure implements the built-in error interface.
type failure struct{}

func (f *failure) Error() string { return "" }

// errors.Is calls Unwrap by its name; the module writes no call of it.
func (f *failure) Unwrap() error { return nil }

// Scan has the name of a database column's method and another shape.
func (b *Beta) Scan(ctx context.Context, id uuid.UUID) error { return nil }
`,
			"internal/application/alpha_test.go": `package application

import "testing"

func TestAlpha(t *testing.T) {
	a := &Alpha{}
	a.OnlyFromTest()
	a.Nothing(nil, [16]byte{})
	(&Beta{}).Deactivate(nil, [16]byte{})
}
`,
			"internal/handlers/interfaces.go": `package handlers

import (
	"context"

	"github.com/google/uuid"
)

type AlphaService interface {
	ThroughInterface(ctx context.Context, id uuid.UUID) (string, error)
}

type Handler struct{ alpha AlphaService }

func (h *Handler) Get(ctx context.Context, id uuid.UUID) (string, error) {
	return h.alpha.ThroughInterface(ctx, id)
}
`,
			"cmd/server/main.go": `package main

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"planted.example/mod/internal/application"
)

func main() {
	alpha := application.NewAlpha()
	if err := alpha.Deactivate(context.Background(), uuid.New()); err != nil {
		fmt.Println(err.Error())
	}
	schedule(alpha.AsValue)
	alpha.Run()
	var e application.Embedded
	e.Promoted()
}

func schedule(f func()) { f() }
`,
		},
	}
}

// TestUncalledServiceMethodCensus_PlantedControls runs the scanner over the
// planted module and asserts which methods it reports.
func TestUncalledServiceMethodCensus_PlantedControls(t *testing.T) {
	scan, err := uncalledRun(uncalledPlanted())
	require.NoError(t, err)
	reported := scan.uncalled()

	for _, c := range []struct {
		method   string
		reported bool
		why      string
	}{
		{"Alpha.Nothing", true, "(a) nothing calls it"},
		{"Alpha.OnlyFromTest", true, "(b) only a _test.go file calls it"},
		{"Alpha.ThroughInterface", false, "(c) called through an interface Alpha implements"},
		{"Beta.ThroughInterface", true, "(c) same name, but Beta does not satisfy the interface"},
		{"Alpha.Deactivate", false, "(d) the one of the two that is called"},
		{"Beta.Deactivate", true, "(d) the one of the two that is not called"},
		{"Alpha.AsValue", false, "(e) taken as a method value"},
		{"Alpha.Sweep", true, "(f) nothing calls it"},
		{"Alpha.SweepOne", true, "(f) called only by the uncalled Sweep"},
		{"Alpha.Run", false, "called from cmd/server"},
		{"Beta.Helped", false, "called by Alpha.Run, which is called"},
		{"Alpha.Idle", true, "nothing calls it"},
		{"Beta.OnlyFromUncalled", true, "called only by the uncalled Alpha.Idle"},
		{"Alpha.Ping", true, "called only by Pong, which only Ping calls"},
		{"Alpha.Pong", true, "called only by Ping, which only Pong calls"},
		{"Alpha.FromConstructor", false, "called from a function that is not a method"},
		{"Base.Promoted", false, "called as a promoted method of Embedded"},
		{"Base.Unpromoted", true, "nothing calls it"},
		{"failure.Error", false, "called through the built-in error interface"},
		{"Beta.Scan", true, "nothing calls it, and its shape is not the one the standard library calls"},
	} {
		_, exists := scan.methods[c.method]
		require.True(t, exists, "%s is not among the methods the scanner derived", c.method)
		if c.reported {
			assert.Contains(t, reported, c.method, c.why)
		} else {
			assert.NotContains(t, reported, c.method, c.why)
		}
	}
	// Every method of the planted module is named above, so nothing is
	// reported or passed over without a stated expectation.
	assert.Len(t, scan.methods, 20)
	// Unwrap of an error is called by the standard library, by name.
	assert.NotContains(t, scan.methods, "failure.Unwrap")
}

// TestUncalledServiceMethodCensus_BothDirectionsFail compares the planted
// module with lists that are wrong in each direction.
func TestUncalledServiceMethodCensus_BothDirectionsFail(t *testing.T) {
	scan, err := uncalledRun(uncalledPlanted())
	require.NoError(t, err)

	var rows []string
	for _, m := range scan.uncalled() {
		rows = append(rows, m+"\t"+uncalledKindRemove+"\tPlanted for this test; none yet.")
	}
	exact, faults := uncalledParseList(strings.Join(rows, "\n"))
	require.Empty(t, faults)
	require.Empty(t, uncalledCompare(scan, exact), "the list of exactly the uncalled methods matches")

	// A method with no caller that is not on the list.
	var short []uncalledEntry
	for _, e := range exact {
		if e.method != "Beta.Deactivate" {
			short = append(short, e)
		}
	}
	problems := uncalledCompare(scan, short)
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0], "Beta.Deactivate (internal/application/beta.go:11:")
	assert.Contains(t, problems[0], "nothing outside tests calls")
	assert.Contains(t, problems[0], "wire it to a route, a job or a start-up step, remove it, or list it in "+uncalledListFile+" with a reason")
	assert.NotContains(t, problems[0], "Alpha.Deactivate")

	// A listed method that has a caller.
	wired := append(append([]uncalledEntry{}, exact...), uncalledEntry{method: "Alpha.Deactivate", kind: uncalledKindRemove, sentence: "none yet", line: 99})
	problems = uncalledCompare(scan, wired)
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0], "Alpha.Deactivate is listed on line 99")
	assert.Contains(t, problems[0], "it now has a caller at cmd/server/main.go:14:")

	// A listed method that no longer exists.
	gone := append(append([]uncalledEntry{}, exact...), uncalledEntry{method: "Alpha.Removed", kind: uncalledKindRemove, sentence: "none yet", line: 98})
	problems = uncalledCompare(scan, gone)
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0], "Alpha.Removed is listed on line 98")
	assert.Contains(t, problems[0], "no exported method of that name exists on that type any more")
}
