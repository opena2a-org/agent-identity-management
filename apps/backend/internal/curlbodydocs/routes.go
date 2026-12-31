package curlbodydocs

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Source is a Go module read as source.
type Source struct {
	ModuleDir  string // directory of the module on disk
	ModulePath string // its import path
	// Ext is the ending of the module's Go files, ".go" when empty. The
	// fixture in testdata sets ".go.txt": its files are Go source by content
	// and are named so that no tool walking the tree for .go files takes a
	// fixture's routes and handlers for the server's.
	Ext  string
	pkgs map[string]*goPkg
}

type goFunc struct {
	decl *ast.FuncDecl
	file *ast.File
	pkg  *goPkg
}

type goType struct {
	spec *ast.TypeSpec
	file *ast.File
}

type goPkg struct {
	dir     string
	funcs   map[string]*goFunc // by name, and by "Receiver.Name" for methods
	types   map[string]*goType
	consts  map[string]ast.Expr
	ordered []*goFunc
}

// pkg parses the non-test Go files of dir (relative to the module).
func (s *Source) pkg(dir string) (*goPkg, error) {
	if p, ok := s.pkgs[dir]; ok {
		return p, nil
	}
	if s.pkgs == nil {
		s.pkgs = map[string]*goPkg{}
	}
	abs := filepath.Join(s.ModuleDir, filepath.FromSlash(dir))
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	p := &goPkg{dir: dir, funcs: map[string]*goFunc{}, types: map[string]*goType{}, consts: map[string]ast.Expr{}}
	fset := token.NewFileSet()
	var names []string
	ext := s.Ext
	if ext == "" {
		ext = ".go"
	}
	for _, e := range entries {
		if n := e.Name(); !e.IsDir() && strings.HasSuffix(n, ext) && !strings.HasSuffix(n, "_test"+ext) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		f, err := parser.ParseFile(fset, filepath.Join(abs, n), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				fn := &goFunc{decl: d, file: f, pkg: p}
				name := d.Name.Name
				if d.Recv != nil && len(d.Recv.List) == 1 {
					name = typeName(d.Recv.List[0].Type) + "." + name
				}
				p.funcs[name] = fn
				p.ordered = append(p.ordered, fn)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						p.types[spec.Name.Name] = &goType{spec: spec, file: f}
					case *ast.ValueSpec:
						if d.Tok == token.CONST {
							for i, id := range spec.Names {
								if i < len(spec.Values) {
									p.consts[id.Name] = spec.Values[i]
								}
							}
						}
					}
				}
			}
		}
	}
	s.pkgs[dir] = p
	return p, nil
}

// importDir returns the module directory the name pkgName stands for in file.
func (s *Source) importDir(file *ast.File, pkgName string) (string, bool) {
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		name := path[strings.LastIndexByte(path, '/')+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name != pkgName {
			continue
		}
		if path == s.ModulePath {
			return ".", true
		}
		if rest, ok := strings.CutPrefix(path, s.ModulePath+"/"); ok {
			return rest, true
		}
		return "", false
	}
	return "", false
}

// typeName returns the name of a type expression without its pointer star,
// type arguments or package qualifier.
func typeName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.StarExpr:
		return typeName(e.X)
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.IndexExpr:
		return typeName(e.X)
	case *ast.ParenExpr:
		return typeName(e.X)
	}
	return ""
}

func unstar(e ast.Expr) ast.Expr {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		default:
			return e
		}
	}
}

// RegisteredRoute is one method and path the server registers, with the
// expression of the handler the route ends in.
type RegisteredRoute struct {
	Method   string
	Path     string
	segments []string
	handler  ast.Expr
	in       *goFunc
}

// RouteTable is what one package registers.
type RouteTable struct {
	src    *Source
	pkg    *goPkg
	Routes []RegisteredRoute
	calls  map[string][]callSite // calls of the package's functions, by callee
	lits   []litSite
}

type callSite struct {
	args []ast.Expr
	in   *goFunc
}

type litSite struct {
	lit *ast.CompositeLit
	in  *goFunc
}

var routeMethods = map[string]string{
	"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE",
}

// Routes reads the routes the package in dir registers on a Fiber app: every
// x.Get, x.Post, x.Put, x.Patch and x.Delete whose receiver's path prefix is
// known. A prefix is known for a parameter of type *fiber.App (empty), for a
// variable assigned from x.Group("/p") of a known x, for a variable assigned
// from a function of the package that is handed a known router, and for the
// parameter of a function of the package that is called with one.
func (s *Source) Routes(dir string) (*RouteTable, error) {
	p, err := s.pkg(dir)
	if err != nil {
		return nil, err
	}
	t := &RouteTable{src: s, pkg: p, calls: map[string][]callSite{}}
	prefixes := map[*goFunc]map[string]string{}
	for _, fn := range p.ordered {
		prefixes[fn] = map[string]string{}
		for _, field := range fn.decl.Type.Params.List {
			if sel, ok := unstar(field.Type).(*ast.SelectorExpr); ok && sel.Sel.Name == "App" {
				for _, name := range field.Names {
					prefixes[fn][name.Name] = ""
				}
			}
		}
	}
	known := func(fn *goFunc, e ast.Expr) (string, bool) {
		id, ok := e.(*ast.Ident)
		if !ok {
			return "", false
		}
		prefix, ok := prefixes[fn][id.Name]
		return prefix, ok
	}
	// walk visits fn's body in source order. It learns prefixes, and when
	// collect is set records the routes, call sites and composite literals.
	walk := func(fn *goFunc, collect bool) (changed bool) {
		if fn.decl.Body == nil {
			return false
		}
		set := func(target *goFunc, name, prefix string) {
			if _, had := prefixes[target][name]; !had {
				prefixes[target][name] = prefix
				changed = true
			}
		}
		ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				if collect {
					t.lits = append(t.lits, litSite{lit: n, in: fn})
				}
			case *ast.AssignStmt:
				if len(n.Lhs) != 1 || len(n.Rhs) != 1 {
					return true
				}
				lhs, ok := n.Lhs[0].(*ast.Ident)
				call, isCall := n.Rhs[0].(*ast.CallExpr)
				if !ok || !isCall {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Group" {
					if prefix, ok := known(fn, sel.X); ok && len(call.Args) > 0 {
						if part, ok := t.stringOf(call.Args[0]); ok {
							set(fn, lhs.Name, prefix+part)
						}
					}
					return true
				}
				if callee, ok := call.Fun.(*ast.Ident); ok && p.funcs[callee.Name] != nil {
					for _, arg := range call.Args {
						if prefix, ok := known(fn, arg); ok {
							set(fn, lhs.Name, prefix)
							break
						}
					}
				}
			case *ast.CallExpr:
				if callee, ok := n.Fun.(*ast.Ident); ok && p.funcs[callee.Name] != nil {
					target := p.funcs[callee.Name]
					if collect {
						t.calls[callee.Name] = append(t.calls[callee.Name], callSite{args: n.Args, in: fn})
					}
					for i, arg := range n.Args {
						if prefix, ok := known(fn, arg); ok {
							if name := paramName(target, i); name != "" {
								set(target, name, prefix)
							}
						}
					}
					return true
				}
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || !collect || len(n.Args) < 2 {
					return true
				}
				method, ok := routeMethods[sel.Sel.Name]
				if !ok {
					return true
				}
				prefix, ok := known(fn, sel.X)
				if !ok {
					return true
				}
				part, ok := t.stringOf(n.Args[0])
				if !ok {
					return true
				}
				path := prefix + part
				t.Routes = append(t.Routes, RegisteredRoute{
					Method: method, Path: path, segments: pathSegments(path),
					handler: n.Args[len(n.Args)-1], in: fn,
				})
			}
			return true
		})
		return changed
	}
	for round := 0; round < 20; round++ {
		changed := false
		for _, fn := range p.ordered {
			if walk(fn, false) {
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, fn := range p.ordered {
		walk(fn, true)
	}
	return t, nil
}

func paramName(fn *goFunc, index int) string {
	i := 0
	for _, field := range fn.decl.Type.Params.List {
		if len(field.Names) == 0 {
			i++
			continue
		}
		for _, name := range field.Names {
			if i == index {
				return name.Name
			}
			i++
		}
	}
	return ""
}

func paramIndex(fn *goFunc, name string) (int, ast.Expr) {
	i := 0
	for _, field := range fn.decl.Type.Params.List {
		if len(field.Names) == 0 {
			i++
			continue
		}
		for _, n := range field.Names {
			if n.Name == name {
				return i, field.Type
			}
			i++
		}
	}
	return -1, nil
}

// stringOf returns the value of a string literal, a string constant of the
// package, or a concatenation of those.
func (t *RouteTable) stringOf(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.Ident:
		if value, ok := t.pkg.consts[e.Name]; ok {
			return t.stringOf(value)
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			left, ok1 := t.stringOf(e.X)
			right, ok2 := t.stringOf(e.Y)
			return left + right, ok1 && ok2
		}
	case *ast.ParenExpr:
		return t.stringOf(e.X)
	}
	return "", false
}

func pathSegments(path string) []string {
	path = strings.TrimSuffix(path, "/")
	if path == "" {
		return []string{""}
	}
	return strings.Split(path, "/")
}

// placeholder matches a path segment a reader substitutes: ALL_CAPS, :id, or
// anything holding a shell variable, braces or angle brackets.
var placeholder = regexp.MustCompile(`^(?:[A-Z][A-Z0-9_]*|:[A-Za-z_]+|.*[${}<>].*)$`)

// Resolve returns the registered route a request for method and docPath
// reaches. A placeholder segment reaches only a parameter segment; a literal
// segment reaches the same literal before it reaches a parameter.
func (t *RouteTable) Resolve(method, docPath string) (RegisteredRoute, bool) {
	want := pathSegments(docPath)
	best, bestScore := -1, -1
	for i, r := range t.Routes {
		if r.Method != method || len(r.segments) != len(want) {
			continue
		}
		score := 0
		ok := true
		for j, have := range r.segments {
			switch {
			case strings.HasPrefix(have, ":"):
			case placeholder.MatchString(want[j]) && want[j] != have:
				ok = false
			case have == want[j]:
				score++
			default:
				ok = false
			}
			if !ok {
				break
			}
		}
		if ok && score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return RegisteredRoute{}, false
	}
	return t.Routes[best], true
}

// handlerFunc finds the function declaration a route's handler expression
// names: a method reached through a struct of handlers (h.Agent.CreateAgent),
// a method of a parameter's type (h.Create), a function of the package, a
// handler handed to the mounting function as an argument, or one set in a
// field of a struct literal (deps.Create).
func (t *RouteTable) handlerFunc(e ast.Expr, in *goFunc, depth int) (*goFunc, string) {
	if depth > 6 {
		return nil, "the handler is passed along too many times to follow"
	}
	switch e := e.(type) {
	case *ast.ParenExpr:
		return t.handlerFunc(e.X, in, depth+1)
	case *ast.Ident:
		if index, _ := paramIndex(in, e.Name); index >= 0 {
			for _, site := range t.calls[in.decl.Name.Name] {
				if index < len(site.args) {
					if fn, _ := t.handlerFunc(site.args[index], site.in, depth+1); fn != nil {
						return fn, ""
					}
				}
			}
			return nil, fmt.Sprintf("the handler is the parameter %s and no call names a method for it", e.Name)
		}
		if value := localValue(in, e.Name); value != nil {
			return t.handlerFunc(value, in, depth+1)
		}
		if fn := t.pkg.funcs[e.Name]; fn != nil {
			return fn, ""
		}
	case *ast.SelectorExpr:
		typ, file := t.typeOf(e.X, in)
		switch typ := typ.(type) {
		case *ast.SelectorExpr:
			pkgName, ok := typ.X.(*ast.Ident)
			if !ok {
				break
			}
			dir, ok := t.src.importDir(file, pkgName.Name)
			if !ok {
				return nil, fmt.Sprintf("the handler's type %s.%s is outside the module", pkgName.Name, typ.Sel.Name)
			}
			p, err := t.src.pkg(dir)
			if err != nil {
				return nil, err.Error()
			}
			if fn := p.funcs[typ.Sel.Name+"."+e.Sel.Name]; fn != nil {
				return fn, ""
			}
			return nil, fmt.Sprintf("no method %s.%s in %s", typ.Sel.Name, e.Sel.Name, dir)
		case *ast.Ident:
			if fn := t.pkg.funcs[typ.Name+"."+e.Sel.Name]; fn != nil {
				return fn, ""
			}
			// A field of a struct of handlers, set in a struct literal.
			for _, site := range t.lits {
				if typeName(site.lit.Type) != typ.Name {
					continue
				}
				for _, element := range site.lit.Elts {
					kv, ok := element.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					if key, ok := kv.Key.(*ast.Ident); ok && key.Name == e.Sel.Name {
						if fn, _ := t.handlerFunc(kv.Value, site.in, depth+1); fn != nil {
							return fn, ""
						}
					}
				}
			}
			return nil, fmt.Sprintf("the handler is the field %s.%s and no struct literal sets it to a method", typ.Name, e.Sel.Name)
		}
	}
	return nil, "the handler is not a method or function the source names"
}

// localValue returns the expression name is first assigned in fn's body.
func localValue(fn *goFunc, name string) ast.Expr {
	var found ast.Expr
	if fn.decl.Body == nil {
		return nil
	}
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if found != nil {
			return false
		}
		if assign, ok := n.(*ast.AssignStmt); ok && len(assign.Lhs) == len(assign.Rhs) {
			for i, lhs := range assign.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && id.Name == name {
					found = assign.Rhs[i]
				}
			}
		}
		return true
	})
	return found
}

// typeOf returns the type expression (without pointer star) of a parameter,
// or of a field reached from one, and the file that expression is written in.
func (t *RouteTable) typeOf(e ast.Expr, in *goFunc) (ast.Expr, *ast.File) {
	switch e := e.(type) {
	case *ast.Ident:
		if index, typ := paramIndex(in, e.Name); index >= 0 {
			return unstar(typ), in.file
		}
	case *ast.SelectorExpr:
		outer, file := t.typeOf(e.X, in)
		var owner *goType
		switch outer := outer.(type) {
		case *ast.Ident:
			owner = t.pkg.types[outer.Name]
		case *ast.SelectorExpr:
			if pkgName, ok := outer.X.(*ast.Ident); ok {
				if dir, ok := t.src.importDir(file, pkgName.Name); ok {
					if p, err := t.src.pkg(dir); err == nil {
						owner = p.types[outer.Sel.Name]
					}
				}
			}
		}
		if owner == nil {
			return nil, nil
		}
		st, ok := owner.spec.Type.(*ast.StructType)
		if !ok {
			return nil, nil
		}
		for _, field := range st.Fields.List {
			for _, name := range field.Names {
				if name.Name == e.Sel.Name {
					return unstar(field.Type), owner.file
				}
			}
		}
	}
	return nil, nil
}
