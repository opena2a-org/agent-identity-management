package routeauth

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// authenticationMiddleware are the server's middlewares that refuse a request
// whose caller they cannot identify, by the expression that builds them. Each
// was read in internal/interfaces/http/middleware: AuthMiddleware answers 401
// unless a signed-in user's token verifies or an earlier middleware of the
// chain already identified an API key, an agent's signature, a service token
// or an ATC; AuthMiddlewareUnlessAgentSigned is AuthMiddleware behind a check
// for an agent's verified signature.
//
// The middlewares that identify a caller when a credential is sent and pass
// the request on when none is (PQCAgentMiddleware, ATCAuthMiddleware,
// OptionalAPIKeyMiddleware, ServicePrincipalMiddleware,
// OptionalAuthMiddleware) are not here: alone they keep nobody out. Neither
// are the role middlewares, which ask who the caller is and do not establish
// it, nor metrics.MetricsAuthMiddleware, whose shared token names no caller.
var authenticationMiddleware = map[string]bool{
	"middleware.AuthMiddleware":                  true,
	"middleware.AuthMiddlewareUnlessAgentSigned": true,
}

// routeVerbs are the router methods that register a route, with the method
// the route answers.
var routeVerbs = map[string]string{
	"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE",
	"Head": "HEAD", "Options": "OPTIONS", "Connect": "CONNECT", "Trace": "TRACE", "All": "ALL",
}

// registration is one route as the source registers it.
type registration struct {
	Method, Path string
	// Authenticated is true when an authentication middleware runs before
	// the handler on every registration of the route.
	Authenticated bool
	// Where is the file and line of the first registration.
	Where string
}

// Name is the route's method and path, as the list names it.
func (r registration) Name() string { return r.Method + " " + r.Path }

// router is a Fiber app or a group of one: the app it belongs to and the
// path its routes are registered under.
type router struct {
	app    int
	prefix string
}

// bound is an expression with the scope its names are read in.
type bound struct {
	expr ast.Expr
	in   *scope
}

// scope is what one run of a function knows: which names are routers and
// what the other names were given.
type scope struct {
	routers map[string]router
	values  map[string]bound
}

func newScope() *scope {
	return &scope{routers: map[string]router{}, values: map[string]bound{}}
}

// event is one thing a run of the server's registration does, in the order
// it does it: it mounts a middleware on a prefix, or it registers a route.
type event struct {
	use    bool
	app    int
	method string
	path   string // of a use: the prefix
	chain  []string
	where  string
}

// reader runs the registration functions of one package read as source.
type reader struct {
	fset     *token.FileSet
	funcs    map[string]*ast.FuncDecl // functions, and methods as "Receiver.Name"
	ordered  []*ast.FuncDecl
	consts   map[string]ast.Expr
	events   []event
	read     map[token.Pos]bool // registration calls the run reached
	apps     int
	running  map[string]bool
	problems []string
}

// The two places the server registers routes out of a table and not by one
// call to a route. The reader knows what each does and reads the table; it
// holds each to the registration calls it had when that was written, so a
// change to either fails the test until the reader is brought up to it.
const (
	sdkTableMount = "mountSDKAPIRoutes"
	sdkTableRows  = "sdkAPIRouteTable"
	sdkTableBase  = "sdkAPIBasePath"
	boundAdd      = "agentBoundRouter.add"
)

var knownRegistrationCalls = map[string][]string{
	sdkTableMount: {
		"app.Get(path, deps.BareMiddleware, route.Handler)",
		"app.Get(path, route.Handler)",
		"app.Post(path, deps.BareMiddleware, route.Handler)",
		"app.Post(path, route.Handler)",
		"app.Group(sdkAPIBasePath)",
		"group.Use(mw)",
		"group.Get(route.Path, chain[0], chain[1:]...)",
		"group.Post(route.Path, chain[0], chain[1:]...)",
	},
	// The wrapper bindAgentRoutes and holdAgentRoutes return: it registers
	// on the group it wraps, with a binding in front that authenticates
	// nothing. The reader therefore reads a route of the wrapper as a route
	// of the group.
	boundAdd: {
		"r.group.Add([]string{…}, path, gate, chain...)",
	},
}

// readRegistrations reads every route the package in dir registers and
// whether an authentication middleware runs before its handler. ext is the
// ending of the package's Go files. problems names each registration the
// reader could not read; a caller fails on any.
func readRegistrations(dir, ext string) (routes []registration, problems []string, err error) {
	r := &reader{
		fset: token.NewFileSet(), funcs: map[string]*ast.FuncDecl{}, consts: map[string]ast.Expr{},
		read: map[token.Pos]bool{}, running: map[string]bool{},
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ext) || strings.HasSuffix(n, "_test"+ext) {
			continue
		}
		f, err := parser.ParseFile(r.fset, filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, err
		}
		r.declare(f)
	}

	// Every function that builds an app is a start: the run follows each
	// call that hands a router on, in the order the source makes it.
	for _, fn := range r.ordered {
		if fn.Recv == nil && buildsApp(fn) {
			r.run(fn, newScope())
		}
	}
	r.holdKnownCalls()
	r.findUnread()
	sort.Strings(r.problems)
	return r.routes(), r.problems, nil
}

func (r *reader) declare(f *ast.File) {
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) == 1 {
				name = receiverName(d.Recv.List[0].Type) + "." + name
			}
			r.funcs[name] = d
			r.ordered = append(r.ordered, d)
		case *ast.GenDecl:
			if d.Tok != token.CONST {
				continue
			}
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, id := range vs.Names {
					if i < len(vs.Values) {
						r.consts[id.Name] = vs.Values[i]
					}
				}
			}
		}
	}
}

func receiverName(e ast.Expr) string {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func isAppConstructor(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	return ok && types.ExprString(call.Fun) == "fiber.New"
}

func buildsApp(fn *ast.FuncDecl) bool {
	found := false
	if fn.Body == nil {
		return false
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if e, ok := n.(ast.Expr); ok && isAppConstructor(e) {
			found = true
		}
		return !found
	})
	return found
}

func (r *reader) where(pos token.Pos) string {
	p := r.fset.Position(pos)
	return fmt.Sprintf("%s:%d", filepath.Base(p.Filename), p.Line)
}

func (r *reader) problem(pos token.Pos, format string, args ...any) {
	r.problems = append(r.problems, r.where(pos)+": "+fmt.Sprintf(format, args...))
}

// run walks fn's body in source order with what sc knows. Both arms of a
// condition are walked: a route registered with an authentication middleware
// in one arm and without in the other is registered twice, and is
// authenticated only when both are.
func (r *reader) run(fn *ast.FuncDecl, sc *scope) {
	name := fn.Name.Name
	if fn.Body == nil || r.running[name] {
		return
	}
	r.running[name] = true
	defer delete(r.running, name)

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			r.assign(n, sc)
		case *ast.CallExpr:
			r.call(n, sc)
		}
		return true
	})
}

func (r *reader) assign(n *ast.AssignStmt, sc *scope) {
	if len(n.Lhs) != 1 || len(n.Rhs) != 1 {
		return
	}
	lhs, ok := n.Lhs[0].(*ast.Ident)
	if !ok {
		return
	}
	rhs := n.Rhs[0]
	if unary, ok := rhs.(*ast.UnaryExpr); ok && unary.Op == token.AND {
		rhs = unary.X
	}
	if _, ok := rhs.(*ast.CompositeLit); ok {
		sc.values[lhs.Name] = bound{expr: rhs, in: sc}
		return
	}
	call, ok := rhs.(*ast.CallExpr)
	if !ok {
		return
	}
	if isAppConstructor(call) {
		r.apps++
		sc.routers[lhs.Name] = router{app: r.apps}
		return
	}
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		from, ok := routerOf(sc, fun.X)
		if !ok || fun.Sel.Name != "Group" || len(call.Args) == 0 {
			return
		}
		r.read[call.Pos()] = true
		part, ok := r.stringOf(call.Args[0], sc)
		if !ok {
			r.problem(call.Pos(), "the prefix of %s is not a string the reader can read", types.ExprString(call))
			return
		}
		group := router{app: from.app, prefix: from.prefix + part}
		sc.routers[lhs.Name] = group
		if len(call.Args) > 1 {
			r.events = append(r.events, event{use: true, app: group.app, path: group.prefix,
				chain: r.names(call.Args[1:], sc), where: r.where(call.Pos())})
		}
	case *ast.Ident:
		// A function of the package handed a router answers with that
		// router: the wrappers of agent_bound_routes.go.
		if r.funcs[fun.Name] == nil {
			return
		}
		for _, arg := range call.Args {
			if from, ok := routerOf(sc, arg); ok {
				sc.routers[lhs.Name] = from
				return
			}
		}
	}
}

func routerOf(sc *scope, e ast.Expr) (router, bool) {
	id, ok := e.(*ast.Ident)
	if !ok {
		return router{}, false
	}
	found, ok := sc.routers[id.Name]
	return found, ok
}

func (r *reader) call(n *ast.CallExpr, sc *scope) {
	switch fun := n.Fun.(type) {
	case *ast.Ident:
		callee := r.funcs[fun.Name]
		if callee == nil {
			return
		}
		inner := newScope()
		handsRouter := false
		i := 0
		for _, field := range callee.Type.Params.List {
			for _, param := range field.Names {
				if i < len(n.Args) {
					if from, ok := routerOf(sc, n.Args[i]); ok {
						inner.routers[param.Name] = from
						handsRouter = true
					} else {
						inner.values[param.Name] = bound{expr: n.Args[i], in: sc}
					}
				}
				i++
			}
		}
		switch {
		case !handsRouter:
		case fun.Name == sdkTableMount:
			r.readSDKTable(n, inner)
		default:
			r.run(callee, inner)
		}
	case *ast.SelectorExpr:
		on, ok := routerOf(sc, fun.X)
		if !ok {
			return
		}
		verb := fun.Sel.Name
		switch {
		case verb == "Use":
			r.read[n.Pos()] = true
			prefix, handlers := on.prefix, n.Args
			if len(handlers) > 0 {
				if part, ok := r.stringOf(handlers[0], sc); ok {
					prefix, handlers = prefix+part, handlers[1:]
				}
			}
			r.events = append(r.events, event{use: true, app: on.app, path: prefix,
				chain: r.names(handlers, sc), where: r.where(n.Pos())})
		case routeVerbs[verb] != "":
			r.read[n.Pos()] = true
			if len(n.Args) < 2 {
				r.problem(n.Pos(), "%s names no handler", types.ExprString(n))
				return
			}
			part, ok := r.stringOf(n.Args[0], sc)
			if !ok {
				r.problem(n.Pos(), "the path of %s is not a string the reader can read", types.ExprString(n))
				return
			}
			r.events = append(r.events, event{app: on.app, method: routeVerbs[verb], path: on.prefix + part,
				chain: r.names(n.Args[1:len(n.Args)-1], sc), where: r.where(n.Pos())})
		}
	}
}

// readSDKTable reads what mountSDKAPIRoutes does with the table
// sdkAPIRouteTable returns: the rows marked Bare are registered on the app
// with deps.BareMiddleware, then deps.GroupMiddleware is mounted on the base
// path, then the other rows are registered under it.
func (r *reader) readSDKTable(n *ast.CallExpr, sc *scope) {
	app, ok := sc.routers["app"]
	base, okBase := r.stringOf(ast.NewIdent(sdkTableBase), sc)
	rows := r.funcs[sdkTableRows]
	if !ok || !okBase || rows == nil || rows.Body == nil {
		r.problem(n.Pos(), "the SDK route table is not where the reader looks for it")
		return
	}
	var table *ast.CompositeLit
	ast.Inspect(rows.Body, func(node ast.Node) bool {
		if ret, ok := node.(*ast.ReturnStmt); ok && len(ret.Results) == 1 && table == nil {
			table, _ = ret.Results[0].(*ast.CompositeLit)
		}
		return table == nil
	})
	if table == nil || len(table.Elts) == 0 {
		r.problem(rows.Pos(), "%s does not return a table the reader can read", sdkTableRows)
		return
	}
	deps := ast.NewIdent("deps")
	bare := r.names([]ast.Expr{&ast.SelectorExpr{X: deps, Sel: ast.NewIdent("BareMiddleware")}}, sc)
	group := r.names([]ast.Expr{&ast.SelectorExpr{X: deps, Sel: ast.NewIdent("GroupMiddleware")}}, sc)

	var grouped []event
	for _, elt := range table.Elts {
		row, ok := elt.(*ast.CompositeLit)
		if !ok {
			r.problem(elt.Pos(), "a row of the SDK route table is not a literal")
			continue
		}
		var method, path string
		isBare := false
		for _, field := range row.Elts {
			kv, ok := field.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			switch types.ExprString(kv.Key) {
			case "Method":
				method = strings.ToUpper(strings.TrimPrefix(types.ExprString(kv.Value), "http.Method"))
			case "Path":
				path, _ = r.stringOf(kv.Value, sc)
			case "Bare":
				isBare = types.ExprString(kv.Value) == "true"
			}
		}
		if (method != "GET" && method != "POST") || path == "" {
			r.problem(row.Pos(), "a row of the SDK route table has a method or path the reader cannot read")
			continue
		}
		if isBare {
			r.events = append(r.events, event{app: app.app, method: method, path: base + path, chain: bare, where: r.where(row.Pos())})
		} else {
			grouped = append(grouped, event{app: app.app, method: method, path: base + path, where: r.where(row.Pos())})
		}
	}
	r.events = append(r.events, event{use: true, app: app.app, path: base, chain: group, where: r.where(n.Pos())})
	r.events = append(r.events, grouped...)
}

// names returns what each expression of a chain builds its middleware with:
// the function called, read through a parameter to the argument it was given
// and through a field to the value a struct literal sets.
func (r *reader) names(chain []ast.Expr, sc *scope) []string {
	var out []string
	for _, e := range chain {
		out = append(out, r.name(e, sc, 0)...)
	}
	return out
}

func (r *reader) name(e ast.Expr, sc *scope, depth int) []string {
	if depth > 12 {
		return []string{types.ExprString(e)}
	}
	switch e := e.(type) {
	case *ast.ParenExpr:
		return r.name(e.X, sc, depth+1)
	case *ast.UnaryExpr:
		return r.name(e.X, sc, depth+1)
	case *ast.CallExpr:
		return []string{types.ExprString(e.Fun)}
	case *ast.CompositeLit:
		var out []string
		for _, elt := range e.Elts {
			out = append(out, r.name(elt, sc, depth+1)...)
		}
		return out
	case *ast.Ident:
		if given, ok := sc.values[e.Name]; ok {
			return r.name(given.expr, given.in, depth+1)
		}
	case *ast.SelectorExpr:
		owner, ok := e.X.(*ast.Ident)
		if !ok {
			break
		}
		if lit, in := literalOf(sc, owner.Name); lit != nil {
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if ok && types.ExprString(kv.Key) == e.Sel.Name {
					return r.name(kv.Value, in, depth+1)
				}
			}
		}
	}
	return []string{types.ExprString(e)}
}

// literalOf follows name, through the parameters it was handed along, to the
// struct literal it stands for.
func literalOf(sc *scope, name string) (*ast.CompositeLit, *scope) {
	for range 12 {
		given, ok := sc.values[name]
		if !ok {
			return nil, nil
		}
		e := given.expr
		if unary, ok := e.(*ast.UnaryExpr); ok {
			e = unary.X
		}
		switch e := e.(type) {
		case *ast.CompositeLit:
			return e, given.in
		case *ast.Ident:
			sc, name = given.in, e.Name
		default:
			return nil, nil
		}
	}
	return nil, nil
}

// stringOf returns the value of a string literal, a string constant of the
// package, a parameter given one, or a sum of those.
func (r *reader) stringOf(e ast.Expr, sc *scope) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.Ident:
		if sc != nil {
			if given, ok := sc.values[e.Name]; ok && given.expr != ast.Expr(e) {
				return r.stringOf(given.expr, given.in)
			}
		}
		if value, ok := r.consts[e.Name]; ok {
			return r.stringOf(value, nil)
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			left, ok1 := r.stringOf(e.X, sc)
			right, ok2 := r.stringOf(e.Y, sc)
			return left + right, ok1 && ok2
		}
	case *ast.ParenExpr:
		return r.stringOf(e.X, sc)
	}
	return "", false
}

// registrationCalls returns every call in fn that registers a route, a
// group or a middleware: a call of one of those methods on a name that is a
// router by its type or by what it was assigned, or with a path for its
// first argument.
func (r *reader) registrationCalls(fn *ast.FuncDecl) []*ast.CallExpr {
	if fn.Body == nil {
		return nil
	}
	routers := map[string]bool{}
	for _, field := range fn.Type.Params.List {
		typ := types.ExprString(field.Type)
		if strings.Contains(typ, "fiber.Router") || strings.Contains(typ, "fiber.App") ||
			strings.Contains(typ, "fiber.Group") || typ == "agentBoundRouter" {
			for _, name := range field.Names {
				routers[name.Name] = true
			}
		}
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			return true
		}
		lhs, isName := assign.Lhs[0].(*ast.Ident)
		call, isCall := assign.Rhs[0].(*ast.CallExpr)
		if !isName || !isCall {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			if isAppConstructor(call) || fun.Sel.Name == "Group" {
				routers[lhs.Name] = true
			}
		case *ast.Ident:
			if fun.Name == "bindAgentRoutes" || fun.Name == "holdAgentRoutes" {
				routers[lhs.Name] = true
			}
		}
		return true
	})
	var calls []*ast.CallExpr
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		verb := sel.Sel.Name
		if routeVerbs[verb] == "" && verb != "Use" && verb != "Group" && verb != "Add" {
			return true
		}
		if isAppConstructor(call) {
			return true
		}
		onRouter := false
		if id, ok := sel.X.(*ast.Ident); ok && routers[id.Name] {
			onRouter = true
		}
		hasPath := false
		for i, arg := range call.Args {
			if i > 1 {
				break
			}
			if s, ok := r.stringOf(arg, nil); ok && strings.HasPrefix(s, "/") {
				hasPath = true
			}
		}
		if onRouter || (hasPath && verb != "Add") || strings.HasSuffix(types.ExprString(sel.X), ".group") {
			calls = append(calls, call)
		}
		return true
	})
	return calls
}

// holdKnownCalls holds the two table registrations to the calls the reader
// was written against.
func (r *reader) holdKnownCalls() {
	names := make([]string, 0, len(knownRegistrationCalls))
	for name := range knownRegistrationCalls {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fn := r.funcs[name]
		if fn == nil {
			// A package with neither has nothing the reader reads specially.
			continue
		}
		var got []string
		for _, call := range r.registrationCalls(fn) {
			got = append(got, types.ExprString(call))
		}
		if want := knownRegistrationCalls[name]; strings.Join(got, "\n") != strings.Join(want, "\n") {
			r.problem(fn.Pos(), "%s no longer registers as the reader reads it; it has\n\t%s\nand the reader knows\n\t%s",
				name, strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
		}
	}
}

// findUnread reports every registration call of the package the run did not
// reach: a route mounted in a way the reader does not follow must fail the
// test, not go unseen.
func (r *reader) findUnread() {
	for _, fn := range r.ordered {
		name := fn.Name.Name
		if fn.Recv != nil && len(fn.Recv.List) == 1 {
			name = receiverName(fn.Recv.List[0].Type) + "." + name
		}
		if knownRegistrationCalls[name] != nil {
			continue
		}
		for _, call := range r.registrationCalls(fn) {
			if !r.read[call.Pos()] {
				r.problem(call.Pos(), "the reader did not reach %s", types.ExprString(call))
			}
		}
	}
}

// covers reports whether a middleware mounted on prefix runs for path.
func covers(prefix, path string) bool {
	prefix = strings.TrimSuffix(prefix, "/")
	return prefix == "" || path == prefix || strings.HasPrefix(path, prefix+"/")
}

func authenticates(chain []string) bool {
	for _, name := range chain {
		if authenticationMiddleware[name] {
			return true
		}
	}
	return false
}

// routes folds the events into one entry for each method and path. Fiber
// runs a request through its handlers in the order they were registered, so
// a middleware mounted on a prefix runs before a route only when it was
// mounted first, whichever group variable either was written on.
func (r *reader) routes() []registration {
	byName := map[string]*registration{}
	var order []string
	for i, ev := range r.events {
		if ev.use {
			continue
		}
		authenticated := authenticates(ev.chain)
		for _, earlier := range r.events[:i] {
			if earlier.use && earlier.app == ev.app && covers(earlier.path, ev.path) && authenticates(earlier.chain) {
				authenticated = true
			}
		}
		name := ev.method + " " + ev.path
		if have := byName[name]; have != nil {
			have.Authenticated = have.Authenticated && authenticated
			continue
		}
		byName[name] = &registration{Method: ev.method, Path: ev.path, Authenticated: authenticated, Where: ev.where}
		order = append(order, name)
	}
	sort.Strings(order)
	out := make([]registration, 0, len(order))
	for _, name := range order {
		out = append(out, *byName[name])
	}
	return out
}
