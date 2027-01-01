package routeauth

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
	// assigned counts, for each name, the places the function gives it a
	// value. A name given one is read for what it was given only when it is
	// given nothing else: see namesAssigned.
	assigned map[string]int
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
	// cond is the conditions the event happens under, outermost first: one
	// number for each entry into an arm of an if or a switch, a loop's body
	// or a function literal, and one for what follows an early return.
	cond []int
}

// reader runs the registration functions of one package read as source.
type reader struct {
	fset    *token.FileSet
	funcs   map[string]*ast.FuncDecl // functions, and methods as "Receiver.Name"
	ordered []*ast.FuncDecl
	consts  map[string]ast.Expr
	events  []event
	// read are the registration calls the run reached, by the call and not
	// by where it starts: v1.Use(x).Get(p, h) starts where v1.Use(x) does.
	read map[*ast.CallExpr]bool
	// dropped are the calls whose answer nothing takes: a statement of their
	// own. Fiber's registering methods answer with the router, and a router
	// taken from one under a name, as a receiver, an argument or a result is
	// one the reader does not follow.
	dropped map[*ast.CallExpr]bool
	// late are the calls of a defer or a go statement.
	late     map[*ast.CallExpr]bool
	apps     int
	running  map[string]bool
	problems []string
	// cond is the conditions the run stands under now; conds counts them.
	cond  []int
	conds int
	// accounted are the places a router's name is used in a way the reader
	// follows; ran are the functions the run entered.
	accounted map[token.Pos]bool
	ran       map[string]bool
	// routerFields are the fields of the package's structs that hold a router.
	routerFields map[string]bool
}

// routerWrappers are the functions that answer with a wrapper of the group
// they are handed, and what each returns. The reader reads the wrapper as
// the group and does not walk them; it holds each to these returns.
var routerWrappers = map[string]string{
	"bindAgentRoutes": `newAgentRouter("bindAgentRoutes", group, false)`,
	"holdAgentRoutes": `newAgentRouter("holdAgentRoutes", group, true)`,
	"newAgentRouter":  `agentBoundRouter{helper: helper, group: group, prefix: g.Prefix, hold: hold}`,
}

// quietMethods are the methods of a Fiber app that register nothing.
var quietMethods = map[string]bool{
	"Listen": true, "Listener": true, "Shutdown": true, "ShutdownWithContext": true, "ShutdownWithTimeout": true,
	"Test": true, "Hooks": true, "Config": true, "Stack": true, "GetRoutes": true, "HandlersCount": true,
	"Server": true, "Handler": true,
}

// isRouterType reports whether a declared type is a router's.
func isRouterType(e ast.Expr) bool {
	if e == nil {
		return false
	}
	typ := types.ExprString(e)
	return strings.Contains(typ, "fiber.Router") || strings.Contains(typ, "fiber.App") ||
		strings.Contains(typ, "fiber.Group") || strings.Contains(typ, "agentBoundRouter")
}

func takesRouter(fn *ast.FuncDecl) bool {
	for _, field := range fn.Type.Params.List {
		if isRouterType(field.Type) {
			return true
		}
	}
	return false
}

func answersRouter(fn *ast.FuncDecl) bool {
	if fn.Type.Results == nil {
		return false
	}
	for _, field := range fn.Type.Results.List {
		if isRouterType(field.Type) {
			return true
		}
	}
	return false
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
		read: map[*ast.CallExpr]bool{}, dropped: map[*ast.CallExpr]bool{}, late: map[*ast.CallExpr]bool{}, running: map[string]bool{},
		accounted: map[token.Pos]bool{}, ran: map[string]bool{}, routerFields: map[string]bool{},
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
	r.holdWrappers()
	r.findUnread()
	sort.Strings(r.problems)
	return r.routes(), slices.Compact(r.problems), nil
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
			r.declareRouters(d)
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

// declareRouters notes the struct fields that hold a router, and names a
// router kept in a variable of the package: the run follows a router from
// the function that builds it and no other way.
func (r *reader) declareRouters(d *ast.GenDecl) {
	for _, spec := range d.Specs {
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			st, ok := spec.Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, field := range st.Fields.List {
				if isRouterType(field.Type) {
					for _, name := range field.Names {
						r.routerFields[name.Name] = true
					}
				}
			}
		case *ast.ValueSpec:
			builds := isRouterType(spec.Type)
			for _, value := range spec.Values {
				ast.Inspect(value, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && (isAppConstructor(call) || sel.Sel.Name == "Group") {
						builds = true
					}
					return true
				})
			}
			if builds && d.Tok == token.VAR {
				r.problem(spec.Pos(), "the reader does not follow a router kept in a variable of the package: %s", spec.Names[0].Name)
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

// conditionalBlocks returns the parts of body that run only when something
// holds: each arm of an if, each case, a loop's body, a function literal.
func conditionalBlocks(body *ast.BlockStmt) map[ast.Node]bool {
	blocks := map[ast.Node]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.IfStmt:
			blocks[n.Body] = true
			if n.Else != nil {
				blocks[n.Else] = true
			}
		case *ast.ForStmt:
			blocks[n.Body] = true
		case *ast.RangeStmt:
			blocks[n.Body] = true
		case *ast.CaseClause, *ast.CommClause, *ast.FuncLit:
			blocks[n] = true
		}
		return true
	})
	return blocks
}

// run walks fn's body in source order with what sc knows. Both arms of a
// condition are walked: a route registered with an authentication middleware
// in one arm and without in the other is registered twice, and is
// authenticated only when both are. Each event is recorded with the
// conditions it happens under, and what follows a return made under a
// condition is under one too: a middleware mounted only sometimes stands
// before a route only where the route is registered under the same
// condition.
func (r *reader) run(fn *ast.FuncDecl, sc *scope) {
	name := fn.Name.Name
	if fn.Body == nil || r.running[name] {
		return
	}
	r.running[name] = true
	defer delete(r.running, name)
	r.ran[name] = true

	sc.assigned = namesAssigned(fn.Body)
	for _, param := range slices.Sorted(maps.Keys(sc.assigned)) {
		// A parameter the function gives another value is not what the
		// caller handed over.
		delete(sc.values, param)
		if _, isRouter := sc.routers[param]; isRouter {
			delete(sc.routers, param)
			r.problem(fn.Pos(), "the reader does not follow a router's name that is given more than one router: %s", param)
		}
	}

	base := len(r.cond)
	defer func() { r.cond = r.cond[:base] }()
	blocks := conditionalBlocks(fn.Body)
	const plain, block, literal = 0, 1, 2
	var entered []int
	literals, returned, after := 0, false, 0

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			last := entered[len(entered)-1]
			entered = entered[:len(entered)-1]
			if top := len(r.cond) - 1; last != plain && returned && r.cond[top] == after && top > base {
				// A block that was open at the return closes: what follows
				// it is still after the return.
				r.cond = append(r.cond[:top-1], after)
			} else if last != plain {
				r.cond = r.cond[:top]
			}
			if last == literal {
				literals--
			}
			return true
		}
		kind := plain
		if blocks[n] {
			kind = block
			if _, ok := n.(*ast.FuncLit); ok {
				kind = literal
				literals++
			}
			r.conds++
			r.cond = append(r.cond, r.conds)
		}
		entered = append(entered, kind)

		switch n := n.(type) {
		case *ast.ExprStmt:
			if call, ok := n.X.(*ast.CallExpr); ok {
				r.dropped[call] = true
			}
		case *ast.DeferStmt:
			r.late[n.Call] = true
		case *ast.GoStmt:
			r.late[n.Call] = true
		case *ast.KeyValueExpr:
			// An app built into a field that holds a router: every
			// registration on that field is one findUnread names.
			key, isName := n.Key.(*ast.Ident)
			if call, ok := n.Value.(*ast.CallExpr); ok && isName && r.routerFields[key.Name] {
				r.read[call] = true
			}
		case *ast.ReturnStmt:
			if answersRouter(fn) && !takesRouter(fn) && buildsApp(fn) {
				// The app a function built is answered with; assign and
				// the rule above take it from there.
				for _, result := range n.Results {
					r.routerOf(sc, result)
				}
			}
			depth := len(r.cond) - base
			if depth > 0 && literals == 0 && !returned {
				// The rest of the function runs only when this return is
				// not taken: one more condition, within the blocks open
				// now and around every block opened later.
				returned = true
				r.conds++
				after = r.conds
				r.cond = append(r.cond, after)
			}
		case *ast.AssignStmt:
			r.assign(n, sc)
		case *ast.CallExpr:
			r.call(n, sc)
		}
		return true
	})
	r.findLostRouters(fn, sc)
}

// findLostRouters names every use of a router's name in fn that the run did
// not follow: a router kept in a struct or a field, returned, or used in any
// way the reader does not know is out of its sight, and a route registered
// on it there would be held by nothing.
func (r *reader) findLostRouters(fn *ast.FuncDecl, sc *scope) {
	skip := map[token.Pos]bool{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			skip[n.Sel.Pos()] = true
		case *ast.KeyValueExpr:
			skip[n.Key.Pos()] = true
		case *ast.Ident:
			if _, isRouter := sc.routers[n.Name]; isRouter && !skip[n.Pos()] && !r.accounted[n.Pos()] {
				r.problem(n.Pos(), "the reader does not follow the router %s where it is used here", n.Name)
			}
		}
		return true
	})
}

// record records an event with the conditions the run stands under.
func (r *reader) record(ev event) {
	ev.cond = slices.Clone(r.cond)
	r.events = append(r.events, ev)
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
	// Another name for a router, or a wrapper of one, is that router.
	if from, ok := r.routerOf(sc, rhs); ok {
		r.bind(sc, lhs, from)
		return
	}
	if unary, ok := rhs.(*ast.UnaryExpr); ok && unary.Op == token.AND {
		rhs = unary.X
	}
	if _, ok := rhs.(*ast.CompositeLit); ok {
		if sc.assigned[lhs.Name] == 1 {
			sc.values[lhs.Name] = bound{expr: rhs, in: sc}
		}
		return
	}
	call, ok := rhs.(*ast.CallExpr)
	if !ok {
		return
	}
	if isAppConstructor(call) {
		r.apps++
		r.read[call] = true
		r.bind(sc, lhs, router{app: r.apps})
		return
	}
	if built, ok := call.Fun.(*ast.Ident); ok {
		// A function that builds an app of its own and answers with it: the
		// name is that app, which the run of the function has read.
		if callee := r.funcs[built.Name]; callee != nil && buildsApp(callee) && answersRouter(callee) && !takesRouter(callee) {
			r.apps++
			r.read[call] = true
			r.bind(sc, lhs, router{app: r.apps})
		}
		return
	}
	fun, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || fun.Sel.Name != "Group" || len(call.Args) == 0 {
		return
	}
	from, ok := r.routerOf(sc, fun.X)
	if !ok {
		return
	}
	r.read[call] = true
	part, ok := r.stringOf(call.Args[0], sc)
	if !ok {
		r.problem(call.Pos(), "the prefix of %s is not a string the reader can read", types.ExprString(call))
		return
	}
	group := router{app: from.app, prefix: from.prefix + part}
	r.bind(sc, lhs, group)
	if len(call.Args) > 1 {
		r.record(event{use: true, app: group.app, path: group.prefix,
			chain: r.names(call.Args[1:], sc), where: r.where(call.Pos())})
	}
}

// bind gives a name its router. A name the function gives a value more than
// once is given none: which router it stands for where it is used depends on
// the way the function ran, and the reader names it instead of choosing.
func (r *reader) bind(sc *scope, name *ast.Ident, to router) {
	r.accounted[name.Pos()] = true
	if sc.assigned[name.Name] > 1 {
		delete(sc.routers, name.Name)
		r.problem(name.Pos(), "the reader does not follow a router's name that is given more than one router: %s", name.Name)
		return
	}
	sc.routers[name.Name] = to
}

// namesAssigned counts, for each name, the places body gives it a value: an
// assignment, a declaration, a range, an increment, a parameter of a
// function literal. It counts by name over the whole body, so a name
// declared again in a block within counts twice.
func namesAssigned(body *ast.BlockStmt) map[string]int {
	counts := map[string]int{}
	count := func(e ast.Expr) {
		// A field or an element given a value changes what its name holds.
		for {
			switch x := e.(type) {
			case *ast.SelectorExpr:
				e = x.X
				continue
			case *ast.IndexExpr:
				e = x.X
				continue
			case *ast.StarExpr:
				e = x.X
				continue
			case *ast.ParenExpr:
				e = x.X
				continue
			}
			break
		}
		if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
			counts[id.Name]++
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				count(lhs)
			}
		case *ast.ValueSpec:
			for _, name := range n.Names {
				count(name)
			}
		case *ast.RangeStmt:
			if n.Key != nil {
				count(n.Key)
			}
			if n.Value != nil {
				count(n.Value)
			}
		case *ast.IncDecStmt:
			count(n.X)
		case *ast.FuncLit:
			for _, field := range n.Type.Params.List {
				for _, name := range field.Names {
					count(name)
				}
			}
		}
		return true
	})
	return counts
}

// chainRoot returns what a receiver was first called on, when the receiver
// is what a call answers with: v1 for the receiver of Get in
// v1.Use(x).Get(p, h). It looks through brackets, and through no method
// that answers with something other than a router.
func chainRoot(e ast.Expr) (root ast.Expr, chained bool) {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
			continue
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && !quietMethods[sel.Sel.Name] {
				e, chained = sel.X, true
				continue
			}
		}
		return e, chained
	}
}

// routerOf returns the router an expression stands for: a name the scope
// knows for one, or a wrapper's call handed one. It accounts for the name.
func (r *reader) routerOf(sc *scope, e ast.Expr) (router, bool) {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return r.routerOf(sc, e.X)
	case *ast.Ident:
		found, ok := sc.routers[e.Name]
		if ok {
			r.accounted[e.Pos()] = true
		}
		return found, ok
	case *ast.CallExpr:
		fun, ok := e.Fun.(*ast.Ident)
		if ok && routerWrappers[fun.Name] != "" && r.funcs[fun.Name] != nil && len(e.Args) == 1 {
			return r.routerOf(sc, e.Args[0])
		}
	}
	return router{}, false
}

func (r *reader) call(n *ast.CallExpr, sc *scope) {
	if isAppConstructor(n) {
		if !r.read[n] {
			r.problem(n.Pos(), "the reader does not follow an app that is not given a name where it is built")
		}
		return
	}
	// Every router among the arguments goes where the reader follows it,
	// or is named.
	fun, _ := n.Fun.(*ast.Ident)
	var callee *ast.FuncDecl
	if fun != nil {
		if _, shadowed := sc.values[fun.Name]; !shadowed {
			callee = r.funcs[fun.Name]
		}
	}
	handsRouter := false
	for _, arg := range n.Args {
		id, isName := arg.(*ast.Ident)
		if _, ok := r.routerOf(sc, arg); !ok {
			continue
		}
		handsRouter = true
		if callee == nil && isName {
			r.problem(n.Pos(), "the reader does not follow the router %s into %s", id.Name, types.ExprString(n))
		}
	}
	switch {
	case callee == nil:
	case routerWrappers[fun.Name] != "":
		// Read as the router it wraps, by routerOf.
	case answersRouter(callee) && !r.read[n]:
		r.problem(n.Pos(), "the reader does not follow the router %s answers with", fun.Name)
	case fun.Name == sdkTableMount:
		inner := r.hand(n, callee, sc)
		if handsRouter {
			r.ran[fun.Name] = true
			r.readSDKTable(n, inner)
		}
	default:
		inner := r.hand(n, callee, sc)
		if handsRouter {
			r.run(callee, inner)
		}
	}

	sel, ok := n.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	on, ok := r.routerOf(sc, sel.X)
	if !ok {
		// A call on what a call on a router answered with: Fiber's methods
		// answer with the router, so this registers on it too.
		if root, chained := chainRoot(sel.X); chained {
			_, onRouter := r.routerOf(sc, root)
			if field, isField := root.(*ast.SelectorExpr); isField && r.routerFields[field.Sel.Name] {
				onRouter = true
			}
			if inner, isCall := ast.Unparen(sel.X).(*ast.CallExpr); isCall && onRouter {
				// Named here, once, and not again as an answer taken.
				r.dropped[inner] = true
			}
			if onRouter {
				r.read[n] = true
				r.problem(n.Pos(), "the reader does not follow a registration made on what another call answers with: %s", types.ExprString(n))
			}
		}
		return
	}
	verb := sel.Sel.Name
	switch registers := verb == "Use" || verb == "Group" || routeVerbs[verb] != ""; {
	case registers && r.late[n]:
		// It runs when the function ends or beside it, and not where it
		// stands among the other registrations.
		r.problem(n.Pos(), "the reader does not follow a registration that is deferred or run beside the function: %s", types.ExprString(n))
		r.read[n] = true
		return
	case registers && verb != "Group" && !r.dropped[n]:
		r.problem(n.Pos(), "the reader does not follow the router %s answers with", types.ExprString(n))
	}
	switch {
	case verb == "Use":
		r.read[n] = true
		r.use(n, on, sc)
	case routeVerbs[verb] != "":
		r.read[n] = true
		if len(n.Args) < 2 {
			r.problem(n.Pos(), "%s names no handler", types.ExprString(n))
			return
		}
		part, ok := r.stringOf(n.Args[0], sc)
		if !ok {
			r.problem(n.Pos(), "the path of %s is not a string the reader can read", types.ExprString(n))
			return
		}
		r.record(event{app: on.app, method: routeVerbs[verb], path: on.prefix + part,
			chain: r.names(n.Args[1:len(n.Args)-1], sc), where: r.where(n.Pos())})
	case verb == "Group":
		if !r.read[n] {
			r.read[n] = true
			r.problem(n.Pos(), "the reader does not follow a group that is not given a name of its own: %s", types.ExprString(n))
		}
	case !quietMethods[verb]:
		r.read[n] = true
		r.problem(n.Pos(), "the reader does not know what %s registers", types.ExprString(n))
	}
}

// use records the middlewares a Use mounts and the paths it mounts them on.
// Fiber takes a string among Use's arguments, wherever it stands, for the
// path, a []string for several paths, and anything else for a middleware.
// The reader has no types, so when the Use mounts an authentication
// middleware every other argument must be a path it can read: one it cannot
// read may be a path, and the middleware would then stand before that path
// only. Such a Use is named and mounts nothing.
func (r *reader) use(n *ast.CallExpr, on router, sc *scope) {
	var paths, chain []string
	var unread []ast.Expr
	nPaths := 0
	for _, arg := range n.Args {
		if part, ok := r.stringOf(arg, sc); ok {
			paths, nPaths = []string{part}, nPaths+1
			continue
		}
		if several, ok := r.stringsOf(arg, sc); ok {
			paths, nPaths = several, nPaths+1
			continue
		}
		names := r.name(arg, sc, 0)
		chain = append(chain, names...)
		// Only an authentication middleware is known for a middleware, and
		// a list spread over the arguments may hold a path.
		if len(names) == 0 || slices.ContainsFunc(names, authenticatesNot) || n.Ellipsis.IsValid() {
			unread = append(unread, arg)
		}
	}
	switch {
	case nPaths > 1:
		r.problem(n.Pos(), "a Use names two paths: %s", types.ExprString(n))
		return
	case authenticates(chain) && len(unread) > 0:
		for _, arg := range unread {
			r.problem(n.Pos(), "the reader cannot tell a path from a middleware in a Use that authenticates: %s in %s",
				types.ExprString(arg), types.ExprString(n))
		}
		return
	}
	if len(paths) == 0 {
		paths = []string{""}
	}
	for _, path := range paths {
		r.record(event{use: true, app: on.app, path: on.prefix + path, chain: chain, where: r.where(n.Pos())})
	}
}

func authenticatesNot(name string) bool { return !authenticationMiddleware[name] }

// stringsOf returns the values of a []string literal whose every element is
// a string the reader can read.
func (r *reader) stringsOf(e ast.Expr, sc *scope) ([]string, bool) {
	lit, ok := e.(*ast.CompositeLit)
	if !ok || lit.Type == nil || types.ExprString(lit.Type) != "[]string" || len(lit.Elts) == 0 {
		return nil, false
	}
	var out []string
	for _, elt := range lit.Elts {
		value, ok := r.stringOf(elt, sc)
		if !ok {
			return nil, false
		}
		out = append(out, value)
	}
	return out, true
}

// hand gives the callee's parameters what the call's arguments are.
func (r *reader) hand(n *ast.CallExpr, callee *ast.FuncDecl, sc *scope) *scope {
	inner := newScope()
	i := 0
	for _, field := range callee.Type.Params.List {
		for _, param := range field.Names {
			if i < len(n.Args) {
				if from, ok := r.routerOf(sc, n.Args[i]); ok {
					inner.routers[param.Name] = from
				} else {
					inner.values[param.Name] = bound{expr: n.Args[i], in: sc}
				}
			}
			i++
		}
	}
	return inner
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
			r.record(event{app: app.app, method: method, path: base + path, chain: bare, where: r.where(row.Pos())})
		} else {
			grouped = append(grouped, event{app: app.app, method: method, path: base + path, where: r.where(row.Pos())})
		}
	}
	r.record(event{use: true, app: app.app, path: base, chain: group, where: r.where(n.Pos())})
	for _, ev := range grouped {
		r.record(ev)
	}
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
// package, a parameter given one, or a sum of those. A name the function
// gives a value itself is not read: it may hide the constant or replace
// what the caller handed over, and it may be given another value later.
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
			if sc.assigned[e.Name] > 0 {
				return "", false
			}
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

// otherRegistering are the router methods that register a route and are not
// named for the method it answers.
var otherRegistering = map[string]bool{"Add": true, "Mount": true, "Route": true, "Static": true}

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
		if isRouterType(field.Type) {
			for _, name := range field.Names {
				routers[name.Name] = true
			}
		}
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if spec, ok := n.(*ast.ValueSpec); ok && isRouterType(spec.Type) {
			for _, name := range spec.Names {
				routers[name.Name] = true
			}
		}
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
			// What a call on a router answers with is a router.
			if root, _ := chainRoot(call); root != ast.Expr(call) {
				if id, ok := root.(*ast.Ident); ok && routers[id.Name] {
					routers[lhs.Name] = true
				}
			}
		case *ast.Ident:
			if callee := r.funcs[fun.Name]; callee != nil && answersRouter(callee) {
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
		if routeVerbs[verb] == "" && verb != "Use" && verb != "Group" && !otherRegistering[verb] {
			return true
		}
		if isAppConstructor(call) {
			return true
		}
		onRouter := false
		root, _ := chainRoot(sel.X)
		if id, ok := root.(*ast.Ident); ok && routers[id.Name] {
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
		if field, ok := root.(*ast.SelectorExpr); ok && r.routerFields[field.Sel.Name] {
			onRouter = true
		}
		if onRouter || (hasPath && !otherRegistering[verb]) {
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

// holdWrappers holds the wrappers the reader reads as the group they wrap to
// what each returned when the reader was written.
func (r *reader) holdWrappers() {
	for _, name := range slices.Sorted(maps.Keys(routerWrappers)) {
		fn := r.funcs[name]
		if fn == nil || fn.Body == nil {
			continue
		}
		var got []string
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if ret, ok := n.(*ast.ReturnStmt); ok {
				for _, result := range ret.Results {
					var text strings.Builder
					if err := printer.Fprint(&text, r.fset, result); err != nil {
						r.problem(result.Pos(), "a return of %s cannot be printed: %v", name, err)
					}
					got = append(got, text.String())
				}
			}
			return true
		})
		if want := routerWrappers[name]; strings.Join(got, "\n") != want {
			r.problem(fn.Pos(), "%s no longer answers as the reader reads it; it returns\n\t%s\nand the reader knows\n\t%s",
				name, strings.Join(got, "\n\t"), want)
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
		if knownRegistrationCalls[name] != nil || routerWrappers[name] != "" {
			continue
		}
		if fn.Recv == nil && takesRouter(fn) && !r.ran[name] {
			r.problem(fn.Pos(), "the reader did not reach a function that takes a router: %s", name)
		}
		for _, call := range r.registrationCalls(fn) {
			if !r.read[call] {
				r.problem(call.Pos(), "the reader did not reach %s", types.ExprString(call))
			}
		}
		if fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			for _, arg := range call.Args {
				if field, ok := arg.(*ast.SelectorExpr); ok && r.routerFields[field.Sel.Name] {
					r.problem(call.Pos(), "the reader does not follow the router in %s into %s", types.ExprString(arg), types.ExprString(call))
				}
			}
			return true
		})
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
// mounted first, whichever group variable either was written on; and a
// middleware mounted under a condition counts only for a route registered
// under that condition, so that it is there whenever the route is.
func (r *reader) routes() []registration {
	byName := map[string]*registration{}
	var order []string
	for i, ev := range r.events {
		if ev.use {
			continue
		}
		authenticated := authenticates(ev.chain)
		for _, earlier := range r.events[:i] {
			if earlier.use && earlier.app == ev.app && covers(earlier.path, ev.path) && authenticates(earlier.chain) &&
				len(earlier.cond) <= len(ev.cond) && slices.Equal(earlier.cond, ev.cond[:len(earlier.cond)]) {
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
