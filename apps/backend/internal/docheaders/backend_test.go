package docheaders

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// frameworkHeaders are the constants the HTTP framework has for request
// headers, by the constant's name. The values are the framework's own, so a
// name here cannot drift from it. A constant the backend reads a request
// header with that is not here fails the test and is added.
var frameworkHeaders = map[string]string{
	"HeaderAccept":            fiber.HeaderAccept,
	"HeaderAcceptEncoding":    fiber.HeaderAcceptEncoding,
	"HeaderAcceptLanguage":    fiber.HeaderAcceptLanguage,
	"HeaderAuthorization":     fiber.HeaderAuthorization,
	"HeaderCacheControl":      fiber.HeaderCacheControl,
	"HeaderContentLength":     fiber.HeaderContentLength,
	"HeaderContentType":       fiber.HeaderContentType,
	"HeaderCookie":            fiber.HeaderCookie,
	"HeaderHost":              fiber.HeaderHost,
	"HeaderIfMatch":           fiber.HeaderIfMatch,
	"HeaderIfModifiedSince":   fiber.HeaderIfModifiedSince,
	"HeaderIfNoneMatch":       fiber.HeaderIfNoneMatch,
	"HeaderIfUnmodifiedSince": fiber.HeaderIfUnmodifiedSince,
	"HeaderOrigin":            fiber.HeaderOrigin,
	"HeaderReferer":           fiber.HeaderReferer,
	"HeaderUserAgent":         fiber.HeaderUserAgent,
	"HeaderXForwardedFor":     fiber.HeaderXForwardedFor,
	"HeaderXForwardedHost":    fiber.HeaderXForwardedHost,
	"HeaderXForwardedProto":   fiber.HeaderXForwardedProto,
	"HeaderXRequestID":        fiber.HeaderXRequestID,
}

// frameworkImport matches the import path of the HTTP framework.
var frameworkImport = regexp.MustCompile(`^github\.com/gofiber/fiber(/v\d+)?$`)

// authScheme is one Authorization scheme word the backend's source parses.
type authScheme struct {
	word string
	fold bool   // the source folds the case before it compares
	at   string // file:line
}

// backendReads is what the backend's source says about request headers.
type backendReads struct {
	names      map[string]string // lower-cased header name -> first file:line that reads it
	schemes    []authScheme
	unresolved []string // read sites whose header name could not be followed, file:line and why
	missing    []string // framework constants read with that frameworkHeaders lacks
}

func (b *backendReads) reads(header string) bool {
	_, ok := b.names[strings.ToLower(header)]
	return ok
}

// parses says whether the backend parses the scheme word as written.
func (b *backendReads) parses(word string) bool {
	for _, s := range b.schemes {
		if s.word == word || (s.fold && strings.EqualFold(s.word, word)) {
			return true
		}
	}
	return false
}

// schemeWords lists the scheme words the backend parses, sorted, once each.
func (b *backendReads) schemeWords() []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range b.schemes {
		if !seen[s.word] {
			seen[s.word] = true
			out = append(out, s.word)
		}
	}
	sort.Strings(out)
	return out
}

// goSource is the backend's Go source: the text of each non-test file, by
// its slash-separated name under the module's folder.
type goSource struct {
	module string
	texts  map[string]string
	fset   *token.FileSet
	files  map[string]*ast.File            // parsed on demand
	failed map[string]error                // files that did not parse
	byDir  map[string][]string             // folder -> its files, sorted
	decls  map[string]map[string]*declared // folder -> package-level const or var -> its value
}

// declared is a package-level const or var with one value.
type declared struct {
	file  string
	value ast.Expr
}

func newGoSource(module string, texts map[string]string) *goSource {
	s := &goSource{
		module: module, texts: texts, fset: token.NewFileSet(),
		files: map[string]*ast.File{}, failed: map[string]error{},
		byDir: map[string][]string{}, decls: map[string]map[string]*declared{},
	}
	for name := range texts {
		dir := path.Dir(name)
		s.byDir[dir] = append(s.byDir[dir], name)
	}
	for dir := range s.byDir {
		sort.Strings(s.byDir[dir])
	}
	return s
}

func (s *goSource) file(name string) *ast.File {
	if f, done := s.files[name]; done {
		return f
	}
	f, err := parser.ParseFile(s.fset, name, s.texts[name], parser.SkipObjectResolution)
	if err != nil {
		s.failed[name] = err
		f = nil
	}
	s.files[name] = f
	return f
}

func (s *goSource) pos(p token.Pos) string {
	at := s.fset.Position(p)
	return fmt.Sprintf("%s:%d", at.Filename, at.Line)
}

// majorVersion is the last element of an import path that only gives the
// module's major version, as in fiber/v3.
var majorVersion = regexp.MustCompile(`^v\d+$`)

// imports maps the names a file refers to its imports by to their paths.
func imports(f *ast.File) map[string]string {
	out := map[string]string{}
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(p)
		if majorVersion.MatchString(name) {
			name = path.Base(path.Dir(p))
		}
		if spec.Name != nil {
			name = spec.Name.Name
		}
		out[name] = p
	}
	return out
}

// declsOf returns the package-level consts and vars of a folder's files.
func (s *goSource) declsOf(dir string) map[string]*declared {
	if d, done := s.decls[dir]; done {
		return d
	}
	d := map[string]*declared{}
	s.decls[dir] = d
	for _, name := range s.byDir[dir] {
		f := s.file(name)
		if f == nil {
			continue
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				if len(vs.Values) != len(vs.Names) {
					continue
				}
				for i, n := range vs.Names {
					d[n.Name] = &declared{file: name, value: vs.Values[i]}
				}
			}
		}
	}
	return d
}

// scope is what is known where an expression stands.
type scope struct {
	parent  *scope
	file    string
	imports map[string]string
	ctx     map[string]bool     // names declared as fiber.Ctx
	params  map[string]int      // string parameters of the enclosing function declaration
	fn      string              // that declaration's name
	ranges  map[string]ast.Expr // value variable of a range loop -> what it ranges over
	consts  map[string]ast.Expr // consts declared in the function
}

func (sc *scope) child() *scope {
	return &scope{parent: sc, file: sc.file, imports: sc.imports, fn: sc.fn,
		ctx: map[string]bool{}, ranges: map[string]ast.Expr{}, consts: map[string]ast.Expr{}}
}

func (sc *scope) isCtx(name string) bool {
	for s := sc; s != nil; s = s.parent {
		if s.ctx[name] {
			return true
		}
	}
	return false
}

func (sc *scope) param(name string) (int, bool) {
	for s := sc; s != nil; s = s.parent {
		if i, ok := s.params[name]; ok {
			return i, true
		}
	}
	return 0, false
}

func (sc *scope) ranged(name string) ast.Expr {
	for s := sc; s != nil; s = s.parent {
		if e := s.ranges[name]; e != nil {
			return e
		}
	}
	return nil
}

func (sc *scope) local(name string) ast.Expr {
	for s := sc; s != nil; s = s.parent {
		if e := s.consts[name]; e != nil {
			return e
		}
	}
	return nil
}

// strings returns the strings an expression stands for: one for a literal or
// a constant, several for a []string. ok is false when it cannot be followed;
// why then says what stopped it.
func (s *goSource) strings(e ast.Expr, sc *scope, depth int) (out []string, ok bool, why string) {
	if depth > 8 {
		return nil, false, "the name is declared too deep to follow"
	}
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return nil, false, "the name is not a string"
		}
		text, err := strconv.Unquote(v.Value)
		if err != nil {
			return nil, false, "the name is not a readable string"
		}
		return []string{text}, true, ""
	case *ast.ParenExpr:
		return s.strings(v.X, sc, depth+1)
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			break
		}
		left, lok, lwhy := s.strings(v.X, sc, depth+1)
		right, rok, rwhy := s.strings(v.Y, sc, depth+1)
		if !lok || len(left) != 1 {
			return nil, false, lwhy
		}
		if !rok || len(right) != 1 {
			return nil, false, rwhy
		}
		return []string{left[0] + right[0]}, true, ""
	case *ast.CompositeLit:
		for _, el := range v.Elts {
			one, eok, ewhy := s.strings(el, sc, depth+1)
			if !eok {
				return nil, false, ewhy
			}
			out = append(out, one...)
		}
		return out, true, ""
	case *ast.Ident:
		if sc == nil {
			break
		}
		if local := sc.local(v.Name); local != nil {
			return s.strings(local, sc, depth+1)
		}
		if d := s.declsOf(path.Dir(sc.file))[v.Name]; d != nil {
			return s.strings(d.value, s.fileScope(d.file), depth+1)
		}
		return nil, false, fmt.Sprintf("%s is not a constant of the package", v.Name)
	case *ast.SelectorExpr:
		pkg, isIdent := v.X.(*ast.Ident)
		if !isIdent || sc == nil {
			break
		}
		imp, imported := sc.imports[pkg.Name]
		if !imported {
			break
		}
		if frameworkImport.MatchString(imp) {
			if name, known := frameworkHeaders[v.Sel.Name]; known {
				return []string{name}, true, ""
			}
			return nil, false, "framework constant " + pkg.Name + "." + v.Sel.Name
		}
		if imp == s.module || strings.HasPrefix(imp, s.module+"/") {
			dir := strings.TrimPrefix(strings.TrimPrefix(imp, s.module), "/")
			if dir == "" {
				dir = "."
			}
			if d := s.declsOf(dir)[v.Sel.Name]; d != nil {
				return s.strings(d.value, s.fileScope(d.file), depth+1)
			}
		}
		return nil, false, fmt.Sprintf("%s.%s is not a constant the source declares", pkg.Name, v.Sel.Name)
	}
	return nil, false, "the name is computed"
}

func (s *goSource) fileScope(name string) *scope {
	f := s.file(name)
	sc := &scope{file: name, ctx: map[string]bool{}, ranges: map[string]ast.Expr{}, consts: map[string]ast.Expr{}}
	if f != nil {
		sc.imports = imports(f)
	}
	return sc
}

// isCtxType says whether a parameter's type is the framework's request
// context, fiber.Ctx.
func isCtxType(t ast.Expr, sc *scope) bool {
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	sel, ok := t.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Ctx" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && frameworkImport.MatchString(sc.imports[pkg.Name])
}

func isStringType(t ast.Expr) bool {
	id, ok := t.(*ast.Ident)
	return ok && id.Name == "string"
}

// helper is a function that hands one of its string parameters to a request
// header lookup: calling it reads the header the argument names.
type helper struct {
	dir   string
	name  string
	index int // of the argument
}

// reader walks the source and collects the request headers it reads.
type reader struct {
	src     *goSource
	out     *backendReads
	helpers map[helper]bool
	// authReads are the calls that read the Authorization header, by the
	// top-level declaration they stand in.
	authReads map[ast.Decl][]ast.Node
	current   ast.Decl
}

// readBackend reads the request headers the Go source names where a request
// header is read or matched, and the Authorization schemes it parses.
func readBackend(module string, texts map[string]string) (*backendReads, error) {
	src := newGoSource(module, texts)
	r := &reader{src: src, out: &backendReads{names: map[string]string{}},
		helpers: map[helper]bool{}, authReads: map[ast.Decl][]ast.Node{}}

	// Only a file that names the request context or a CORS list can read a
	// request header; the others are parsed when a constant is looked up.
	var names []string
	for name, text := range texts {
		if strings.Contains(text, ".Ctx") || strings.Contains(text, "AllowHeaders") {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	// A helper found in one file may be called in a file walked before it, so
	// the walk is repeated until no new helper turns up.
	for round := 0; round < 4; round++ {
		before := len(r.helpers)
		r.out.unresolved, r.out.missing = nil, nil
		r.authReads = map[ast.Decl][]ast.Node{}
		for _, name := range names {
			f := src.file(name)
			if f == nil {
				continue
			}
			sc := src.fileScope(name)
			for _, decl := range f.Decls {
				r.current = decl
				r.walk(decl, sc)
			}
		}
		if len(r.helpers) == before {
			break
		}
	}
	for name, err := range src.failed {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}

	// The schemes, in the declarations that read the Authorization header.
	var decls []ast.Decl
	for decl := range r.authReads {
		decls = append(decls, decl)
	}
	sort.Slice(decls, func(i, j int) bool { return decls[i].Pos() < decls[j].Pos() })
	for _, decl := range decls {
		name := src.fset.Position(decl.Pos()).Filename
		r.out.schemes = append(r.out.schemes, r.schemesOf(decl, r.authReads[decl], src.fileScope(name))...)
	}
	sort.Strings(r.out.unresolved)
	sort.Strings(r.out.missing)
	return r.out, nil
}

// walk visits a node with the scope it stands in.
func (r *reader) walk(n ast.Node, sc *scope) {
	if n == nil {
		return
	}
	ast.Inspect(n, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncDecl:
			inner := sc.child()
			inner.fn = v.Name.Name
			inner.params = map[string]int{}
			r.declare(v.Type, inner, true)
			if v.Body != nil {
				r.walk(v.Body, inner)
			}
			return false
		case *ast.FuncLit:
			inner := sc.child()
			r.declare(v.Type, inner, false)
			r.walk(v.Body, inner)
			return false
		case *ast.RangeStmt:
			r.walk(v.X, sc)
			inner := sc.child()
			if id, ok := v.Value.(*ast.Ident); ok {
				inner.ranges[id.Name] = v.X
			}
			r.walk(v.Body, inner)
			return false
		case *ast.DeclStmt:
			if gen, ok := v.Decl.(*ast.GenDecl); ok && gen.Tok == token.CONST {
				for _, spec := range gen.Specs {
					vs := spec.(*ast.ValueSpec)
					if len(vs.Values) == len(vs.Names) {
						for i, name := range vs.Names {
							sc.consts[name.Name] = vs.Values[i]
						}
					}
				}
			}
		case *ast.KeyValueExpr:
			if key, ok := v.Key.(*ast.Ident); ok && key.Name == "AllowHeaders" {
				r.list(v.Value, sc)
			}
		case *ast.IndexExpr:
			// c.GetReqHeaders()["Name"]
			if call, ok := v.X.(*ast.CallExpr); ok && r.ctxMethod(call.Fun, sc) == "GetReqHeaders" {
				r.read(v.Index, v, sc)
			}
		case *ast.CallExpr:
			r.call(v, sc)
		}
		return true
	})
}

// declare notes the parameters of a function: the ones typed fiber.Ctx, and,
// for a declared function, the string ones by their place.
func (r *reader) declare(t *ast.FuncType, sc *scope, named bool) {
	if t.Params == nil {
		return
	}
	index := 0
	for _, field := range t.Params.List {
		if len(field.Names) == 0 {
			index++
			continue
		}
		for _, name := range field.Names {
			switch {
			case isCtxType(field.Type, sc):
				sc.ctx[name.Name] = true
			case named && isStringType(field.Type):
				sc.params[name.Name] = index
			}
			index++
		}
	}
}

// ctxMethod returns the method name when fun is a method of a name declared
// as fiber.Ctx, as in c.Get.
func (r *reader) ctxMethod(fun ast.Expr, sc *scope) string {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	if id, ok := sel.X.(*ast.Ident); ok && sc.isCtx(id.Name) {
		return sel.Sel.Name
	}
	return ""
}

// requestHeaderTable says whether e is the header table of the request of a
// fiber.Ctx: c.Request().Header or c.RequestCtx().Request.Header.
func (r *reader) requestHeaderTable(e ast.Expr, sc *scope) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Header" {
		return false
	}
	switch req := sel.X.(type) {
	case *ast.CallExpr:
		return r.ctxMethod(req.Fun, sc) == "Request"
	case *ast.SelectorExpr:
		if req.Sel.Name != "Request" {
			return false
		}
		call, ok := req.X.(*ast.CallExpr)
		return ok && r.ctxMethod(call.Fun, sc) == "RequestCtx"
	}
	return false
}

func (r *reader) call(call *ast.CallExpr, sc *scope) {
	fun := call.Fun
	if idx, ok := fun.(*ast.IndexExpr); ok {
		fun = idx.X // fiber.GetReqHeader[int](c, "Name")
	}

	// A getter on the request context.
	if r.ctxMethod(fun, sc) == "Get" && len(call.Args) > 0 {
		r.read(call.Args[0], call, sc)
		return
	}
	if sel, ok := fun.(*ast.SelectorExpr); ok {
		// A lookup in the request's header table.
		if (sel.Sel.Name == "Peek" || sel.Sel.Name == "PeekAll") && len(call.Args) > 0 && r.requestHeaderTable(sel.X, sc) {
			r.read(call.Args[0], call, sc)
			return
		}
		// The framework's typed getter.
		if pkg, ok := sel.X.(*ast.Ident); ok && sel.Sel.Name == "GetReqHeader" && frameworkImport.MatchString(sc.imports[pkg.Name]) && len(call.Args) > 1 {
			r.read(call.Args[1], call, sc)
			return
		}
	}

	// A call to a helper that hands its parameter to one of the above.
	dir, name := "", ""
	switch f := fun.(type) {
	case *ast.Ident:
		dir, name = path.Dir(sc.file), f.Name
	case *ast.SelectorExpr:
		dir, name = path.Dir(sc.file), f.Sel.Name
		if pkg, ok := f.X.(*ast.Ident); ok {
			if imp, imported := sc.imports[pkg.Name]; imported && strings.HasPrefix(imp, r.src.module+"/") {
				dir = strings.TrimPrefix(imp, r.src.module+"/")
			}
		}
	}
	for i, arg := range call.Args {
		if r.helpers[helper{dir: dir, name: name, index: i}] {
			r.read(arg, call, sc)
		}
	}
}

// read records the header an argument of a lookup names.
func (r *reader) read(arg ast.Expr, site ast.Node, sc *scope) {
	if id, ok := arg.(*ast.Ident); ok {
		if index, isParam := sc.param(id.Name); isParam && sc.local(id.Name) == nil {
			// The function looks up whatever header its caller names.
			r.helpers[helper{dir: path.Dir(sc.file), name: sc.fn, index: index}] = true
			return
		}
		if over := sc.ranged(id.Name); over != nil {
			r.list(over, sc)
			return
		}
	}
	names, ok, why := r.src.strings(arg, sc, 0)
	if !ok || len(names) != 1 {
		r.cannotFollow(site, why)
		return
	}
	r.name(names[0], site)
	if strings.EqualFold(names[0], fiber.HeaderAuthorization) && r.current != nil {
		r.authReads[r.current] = append(r.authReads[r.current], site)
	}
}

// list records every header of a list of request headers.
func (r *reader) list(e ast.Expr, sc *scope) {
	names, ok, why := r.src.strings(e, sc, 0)
	if !ok {
		r.cannotFollow(e, why)
		return
	}
	for _, joined := range names {
		// An older CORS configuration gives the list as one string.
		for _, name := range strings.Split(joined, ",") {
			if name = strings.TrimSpace(name); name != "" {
				r.name(name, e)
			}
		}
	}
}

func (r *reader) name(name string, site ast.Node) {
	key := strings.ToLower(name)
	at := r.src.pos(site.Pos())
	if had, ok := r.out.names[key]; !ok || at < had {
		r.out.names[key] = at
	}
}

func (r *reader) cannotFollow(site ast.Node, why string) {
	at := r.src.pos(site.Pos())
	if strings.HasPrefix(why, "framework constant ") {
		r.out.missing = append(r.out.missing, at+": "+strings.TrimPrefix(why, "framework constant "))
		return
	}
	r.out.unresolved = append(r.out.unresolved, at+": "+why)
}

// schemeWord is an Authorization scheme: a token, with the space a prefix
// test may carry after it.
var schemeWord = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9._~+-]*) ?$`)

var prefixTests = map[string]bool{"HasPrefix": true, "TrimPrefix": true, "CutPrefix": true}

// schemesOf returns the scheme words the code of one declaration compares the
// Authorization header's value with. The value is followed through the names
// it is assigned to and through the strings functions that cut it up
// (authHeader, then parts := strings.Split(authHeader, " "), then parts[0]);
// what a function makes of the credential is not the header's value.
func (r *reader) schemesOf(decl ast.Node, reads []ast.Node, fileScope *scope) []authScheme {
	isRead := map[ast.Node]bool{}
	for _, n := range reads {
		isRead[n] = true
	}
	const (
		isValue  = 1 // the name holds the header's value or a part of it
		isFolded = 2 // and its case was folded on the way
	)
	held := map[string]int{}
	var value func(e ast.Expr) int
	value = func(e ast.Expr) int {
		if isRead[e] {
			return isValue
		}
		switch v := e.(type) {
		case *ast.Ident:
			return held[v.Name]
		case *ast.ParenExpr:
			return value(v.X)
		case *ast.IndexExpr:
			return value(v.X)
		case *ast.SliceExpr:
			return value(v.X)
		case *ast.CallExpr:
			sel, ok := v.Fun.(*ast.SelectorExpr)
			if !ok {
				return 0
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "strings" {
				return 0
			}
			got := 0
			for _, arg := range v.Args {
				got |= value(arg)
			}
			if got != 0 && (sel.Sel.Name == "ToLower" || sel.Sel.Name == "ToUpper") {
				got |= isFolded
			}
			return got
		}
		return 0
	}
	for pass := 0; pass < 3; pass++ {
		ast.Inspect(decl, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.AssignStmt:
				for _, rhs := range v.Rhs {
					if got := value(rhs); got != 0 {
						for _, lhs := range v.Lhs {
							if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
								held[id.Name] |= got
							}
						}
					}
				}
			case *ast.ValueSpec:
				for _, rhs := range v.Values {
					if got := value(rhs); got != 0 {
						for _, name := range v.Names {
							held[name.Name] |= got
						}
					}
				}
			}
			return true
		})
	}

	// Constants of the function, for a prefix held in one.
	sc := fileScope.child()
	ast.Inspect(decl, func(n ast.Node) bool {
		if stmt, ok := n.(*ast.DeclStmt); ok {
			if gen, ok := stmt.Decl.(*ast.GenDecl); ok && gen.Tok == token.CONST {
				for _, spec := range gen.Specs {
					vs := spec.(*ast.ValueSpec)
					if len(vs.Values) == len(vs.Names) {
						for i, name := range vs.Names {
							sc.consts[name.Name] = vs.Values[i]
						}
					}
				}
			}
		}
		return true
	})
	word := func(e ast.Expr) (string, bool) {
		if value(e) != 0 {
			return "", false
		}
		names, ok, _ := r.src.strings(e, sc, 0)
		if !ok || len(names) != 1 {
			return "", false
		}
		m := schemeWord.FindStringSubmatch(names[0])
		if m == nil {
			return "", false
		}
		return m[1], true
	}

	var out []authScheme
	add := func(w string, fold bool, at ast.Node) {
		out = append(out, authScheme{word: w, fold: fold, at: r.src.pos(at.Pos())})
	}
	ast.Inspect(decl, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			sel, ok := v.Fun.(*ast.SelectorExpr)
			if !ok || len(v.Args) != 2 {
				break
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "strings" {
				break
			}
			switch {
			case prefixTests[sel.Sel.Name]:
				if got := value(v.Args[0]); got != 0 {
					if w, ok := word(v.Args[1]); ok {
						add(w, got&isFolded != 0, v)
					}
				}
			case sel.Sel.Name == "EqualFold":
				for i, arg := range v.Args {
					if w, ok := word(arg); ok && value(v.Args[1-i]) != 0 {
						add(w, true, v)
					}
				}
			}
		case *ast.BinaryExpr:
			if v.Op != token.EQL && v.Op != token.NEQ {
				break
			}
			for _, pair := range [][2]ast.Expr{{v.X, v.Y}, {v.Y, v.X}} {
				if got := value(pair[1]); got != 0 {
					if w, ok := word(pair[0]); ok {
						add(w, got&isFolded != 0, v)
					}
				}
			}
		case *ast.SwitchStmt:
			if v.Tag == nil {
				break
			}
			got := value(v.Tag)
			if got == 0 {
				break
			}
			for _, stmt := range v.Body.List {
				for _, e := range stmt.(*ast.CaseClause).List {
					if w, ok := word(e); ok {
						add(w, got&isFolded != 0, e)
					}
				}
			}
		}
		return true
	})
	return out
}
