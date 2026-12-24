package handlers

// This file reads the backend's own source and holds that the error a handler
// or a service gets from a call is returned, logged or otherwise used, never
// dropped. It parses every non-test .go file directly under this folder and
// under internal/application. It parses only: it has no type information, so it
// goes by the shape of the code and by names.
//
// Which calls it looks at. Inside a method, a call to a method reached through
// the receiver: through a field (s.agentRepo.GetByID), through a getter of the
// receiver that takes no argument (h.getAgentService().GetAgent), through a
// local variable set from such a field or getter (svc := h.getAgentService(),
// then svc.GetAgent), and a method of the receiver itself (s.GetSecuritySettings).
// Calls in a function literal inside the method, a goroutine included, count
// as calls of that method.
//
// Which shapes it reports.
//
//  1. The blank identifier takes the last result of the call: `_ = s.repo.Save(x)`
//     and `agent, _ := s.repo.Get(id)`, as a statement, in the header of an if or
//     a switch, or in a var declaration. A call of a method of the receiver
//     itself is reported only when the method is declared in the same folder with
//     error as its last result.
//  2. A variable whose name contains "err" takes the last result, and from there
//     until it is set again nothing uses it. These are not uses: comparing it
//     with nil, assigning it to the blank identifier, printing it with
//     fmt.Print, fmt.Printf or fmt.Println (or fmt.Fprint, Fprintf or Fprintln to
//     os.Stdout or os.Stderr), and a mention where it can only be nil, which is
//     the body of `if err == nil`, the else of `if err != nil`, and what follows
//     an `if err != nil` whose body leaves by return, continue, break, goto or
//     panic. So an `if err != nil` block that answers a fixed message, or
//     returns a new error, without mentioning err is reported: the cause is lost.
//     An `if err == nil` that has no path for the failure is reported too.
//
// Printing to standard output is not logging here because that is the shape
// DetectCapabilities had: the call ran in a goroutine and its error went only to
// fmt.Printf, not to the server log.
//
// Any other mention of the variable is a use and is not reported: returning it,
// wrapping it, logging it, passing it to any other function (errors.Is
// included), writing it in a response, or assigning it to another variable. A
// bare return is a use when the variable is a named result.
//
// Which shapes it cannot see.
//
//   - A call whose results are not assigned at all: `s.repo.Save(x)` as a
//     statement, or after go or defer. Without types nothing in that line says
//     that the method returns an error.
//   - A call compared or passed on where it stands, such as
//     `if s.repo.Save(x) != nil`.
//   - A call made in a function that has no receiver, a call to a package-level
//     function, and a call on a parameter, on a package variable or on a value
//     another call returned (a transaction, a set of rows, a response body).
//   - An error kept in a variable whose name does not contain "err", or in a
//     field or an element of a slice or map.
//   - An error that is used on one path and dropped on another, an errors.Is
//     whose remaining case says nothing, and an error handed to a function or a
//     variable that then drops it.
//   - Whether the last result a blank identifier takes from a call through a
//     field is an error: it is reported whatever its type.
//   - Files in subfolders and in the backend's other packages.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// droppedErrorSite names a place by file, enclosing function and called method.
// It carries no line number, since lines move.
type droppedErrorSite struct {
	file   string // "handlers/x.go" or "application/x.go"
	fn     string // "Type.Method" of the enclosing method
	method string // the method whose error is dropped
}

func (s droppedErrorSite) String() string {
	return fmt.Sprintf("%s: %s drops the error of %s", s.file, s.fn, s.method)
}

// scanDroppedErrors returns the dropped errors in one folder's files, keyed by
// site, with the line of each occurrence. files maps the name a site carries to
// the parsed file.
func scanDroppedErrors(fset *token.FileSet, files map[string]*ast.File) map[droppedErrorSite][]int {
	returnsError := map[string]bool{}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Type.Results == nil {
				continue
			}
			results := fn.Type.Results.List
			last, ok := results[len(results)-1].Type.(*ast.Ident)
			if ok && last.Name == "error" {
				returnsError[receiverTypeName(fn)+"."+fn.Name.Name] = true
			}
		}
	}

	found := map[droppedErrorSite][]int{}
	for name, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv == nil || len(fn.Recv.List[0].Names) == 0 {
				continue
			}
			scan := newDroppedErrorScan(fn, returnsError)
			for _, call := range scan.dropped() {
				site := droppedErrorSite{name, scan.typeName + "." + fn.Name.Name, call.Fun.(*ast.SelectorExpr).Sel.Name}
				found[site] = append(found[site], fset.Position(call.Pos()).Line)
			}
		}
	}
	return found
}

func receiverTypeName(fn *ast.FuncDecl) string {
	expr := fn.Recv.List[0].Type
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		default:
			return "?"
		}
	}
}

// droppedErrorScan holds what the scan of one method needs. Identifiers are
// told apart by the object the parser resolved them to, so two variables of the
// same name in different scopes are two variables.
type droppedErrorScan struct {
	fn           *ast.FuncDecl
	typeName     string
	receiver     *ast.Ident
	returnsError map[string]bool
	parents      map[ast.Node]ast.Node
	assignments  []errorAssignment
	services     []*ast.Ident // local variables that hold a service of the receiver
}

// errorAssignment is one statement or var declaration that sets variables.
type errorAssignment struct {
	node ast.Node
	lhs  []ast.Expr
	rhs  []ast.Expr
}

func newDroppedErrorScan(fn *ast.FuncDecl, returnsError map[string]bool) *droppedErrorScan {
	s := &droppedErrorScan{
		fn:           fn,
		typeName:     receiverTypeName(fn),
		receiver:     fn.Recv.List[0].Names[0],
		returnsError: returnsError,
		parents:      map[ast.Node]ast.Node{},
	}
	var stack []ast.Node
	ast.Inspect(fn, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			s.parents[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.AssignStmt:
			s.assignments = append(s.assignments, errorAssignment{node: n, lhs: n.Lhs, rhs: n.Rhs})
		case *ast.ValueSpec:
			lhs := make([]ast.Expr, len(n.Names))
			for i, name := range n.Names {
				lhs[i] = name
			}
			s.assignments = append(s.assignments, errorAssignment{node: n, lhs: lhs, rhs: n.Values})
		}
		return true
	})
	// ast.Inspect visits in source order, so a variable is known to hold a
	// service before a second variable is set from it.
	for _, a := range s.assignments {
		if len(a.lhs) != len(a.rhs) {
			continue
		}
		for i, rhs := range a.rhs {
			if id, ok := a.lhs[i].(*ast.Ident); ok && id.Name != "_" && !s.isReceiver(rhs) && s.isService(rhs) {
				s.services = append(s.services, id)
			}
		}
	}
	return s
}

func sameVariable(a, b *ast.Ident) bool {
	return a.Name == b.Name && a.Obj != nil && a.Obj == b.Obj
}

func (s *droppedErrorScan) isReceiver(expr ast.Expr) bool {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && sameVariable(id, s.receiver)
}

// isService says whether expr is the receiver or a value reached through it: a
// field, a getter of the receiver without arguments, or a local variable set
// from one.
func (s *droppedErrorScan) isService(expr ast.Expr) bool {
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if s.isReceiver(e) {
			return true
		}
		for _, id := range s.services {
			if sameVariable(id, e) {
				return true
			}
		}
	case *ast.SelectorExpr:
		return s.isService(e.X)
	case *ast.CallExpr:
		getter, ok := e.Fun.(*ast.SelectorExpr)
		return ok && len(e.Args) == 0 && s.isReceiver(getter.X)
	}
	return false
}

// dropped returns the calls whose error the method drops.
func (s *droppedErrorScan) dropped() []*ast.CallExpr {
	var calls []*ast.CallExpr
	for _, a := range s.assignments {
		// One call gives all the values, or each value has its own call.
		for i, rhs := range a.rhs {
			call, ok := ast.Unparen(rhs).(*ast.CallExpr)
			if !ok {
				continue
			}
			target, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !s.isService(target.X) {
				continue
			}
			last := a.lhs[i]
			if len(a.rhs) == 1 {
				last = a.lhs[len(a.lhs)-1]
			}
			id, ok := last.(*ast.Ident)
			if !ok {
				continue
			}
			switch {
			case id.Name == "_":
				if !s.isReceiver(target.X) || s.returnsError[s.typeName+"."+target.Sel.Name] {
					calls = append(calls, call)
				}
			case strings.Contains(strings.ToLower(id.Name), "err"):
				if !s.isUsedAfter(id, a.node) {
					calls = append(calls, call)
				}
			}
		}
	}
	return calls
}

// isUsedAfter says whether something uses the error that set gave to variable.
func (s *droppedErrorScan) isUsedAfter(variable *ast.Ident, set ast.Node) bool {
	// ends are the points after which, in the block that holds them, the
	// variable no longer carries this error: it is set again, or it was checked
	// and the failure left.
	type end struct {
		at    token.Pos
		block ast.Node
	}
	var ends []end
	for _, a := range s.assignments {
		if a.node.Pos() <= set.Pos() {
			continue
		}
		for _, lhs := range a.lhs {
			if id, ok := lhs.(*ast.Ident); ok && sameVariable(id, variable) {
				ends = append(ends, end{a.node.End(), s.scopeOf(a.node)})
			}
		}
	}
	ast.Inspect(s.fn.Body, func(n ast.Node) bool {
		if check, ok := n.(*ast.IfStmt); ok && check.Body.Pos() > set.Pos() &&
			impliedNil(check.Cond, variable, token.LOR, token.NEQ) && leaves(check.Body) {
			ends = append(ends, end{check.End(), s.scopeOf(check)})
		}
		return true
	})

	used := false
	ast.Inspect(s.fn.Body, func(n ast.Node) bool {
		if used || n == nil {
			return false
		}
		switch n := n.(type) {
		case *ast.Ident:
			if !sameVariable(n, variable) || s.isNoUse(n) {
				return true
			}
		case *ast.ReturnStmt:
			if len(n.Results) > 0 || !s.isNamedResultAt(variable, n) {
				return true
			}
		default:
			return true
		}
		if n.Pos() < set.End() {
			// Earlier in the source: reached only by the next turn of a loop
			// that the variable outlives.
			used = s.sharesOuterLoop(variable, set, n)
			return true
		}
		if s.inOtherBranch(set, n) || s.knownNil(variable, set, n) {
			return true
		}
		for _, e := range ends {
			if e.at <= n.Pos() && nodeHolds(e.block, n) {
				return true
			}
		}
		used = true
		return true
	})
	return used
}

func nodeHolds(outer, inner ast.Node) bool {
	return outer.Pos() <= inner.Pos() && inner.End() <= outer.End()
}

// scopeOf returns the innermost block, case or branch that holds n: whatever
// comes after n inside it runs after n. The header of an if or a switch runs
// whenever the statement does, so it belongs to the block around it.
func (s *droppedErrorScan) scopeOf(n ast.Node) ast.Node {
	child := n
	for p := s.parents[n]; p != nil; p = s.parents[p] {
		switch p := p.(type) {
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause, *ast.ForStmt:
			return p
		case *ast.IfStmt:
			if p.Else == child {
				return child
			}
		}
		child = p
	}
	return s.fn
}

// isNoUse says whether a mention of the variable does nothing with the error.
func (s *droppedErrorScan) isNoUse(id *ast.Ident) bool {
	switch p := s.parents[id].(type) {
	case *ast.BinaryExpr:
		if isNilComparison(p, id) {
			return true
		}
	case *ast.AssignStmt:
		for i, lhs := range p.Lhs {
			if lhs == ast.Expr(id) {
				return true
			}
			if blank, ok := lhs.(*ast.Ident); ok && blank.Name == "_" && len(p.Lhs) == len(p.Rhs) && p.Rhs[i] == ast.Expr(id) {
				return true
			}
		}
	case *ast.ValueSpec:
		for _, name := range p.Names {
			if name == id {
				return true
			}
		}
	}
	for p := s.parents[id]; p != nil; p = s.parents[p] {
		if call, ok := p.(*ast.CallExpr); ok && printsToStandardOutput(call) {
			return true
		}
		if _, ok := p.(ast.Stmt); ok {
			break
		}
	}
	return false
}

func printsToStandardOutput(call *ast.CallExpr) bool {
	pkg, name := packageSelector(call.Fun)
	if pkg != "fmt" {
		return false
	}
	switch name {
	case "Print", "Printf", "Println":
		return true
	case "Fprint", "Fprintf", "Fprintln":
		if len(call.Args) == 0 {
			return false
		}
		pkg, stream := packageSelector(call.Args[0])
		return pkg == "os" && (stream == "Stdout" || stream == "Stderr")
	}
	return false
}

func packageSelector(expr ast.Expr) (pkg, name string) {
	if sel, ok := expr.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); ok {
			return id.Name, sel.Sel.Name
		}
	}
	return "", ""
}

func isNilComparison(e *ast.BinaryExpr, variable *ast.Ident) bool {
	if e.Op != token.EQL && e.Op != token.NEQ {
		return false
	}
	isNil := func(x ast.Expr) bool { id, ok := x.(*ast.Ident); return ok && id.Name == "nil" }
	isVariable := func(x ast.Expr) bool { id, ok := x.(*ast.Ident); return ok && sameVariable(id, variable) }
	return isVariable(e.X) && isNil(e.Y) || isNil(e.X) && isVariable(e.Y)
}

// impliedNil says whether cond is a comparison of the variable with nil by op,
// alone or as one side of a chain joined by join. With || and != the variable
// is nil when cond is false; with && and == it is nil when cond is true.
func impliedNil(cond ast.Expr, variable *ast.Ident, join, op token.Token) bool {
	e, ok := ast.Unparen(cond).(*ast.BinaryExpr)
	if !ok {
		return false
	}
	if e.Op == join {
		return impliedNil(e.X, variable, join, op) || impliedNil(e.Y, variable, join, op)
	}
	return e.Op == op && isNilComparison(e, variable)
}

// leaves says whether a block ends by leaving the code around it.
func leaves(body *ast.BlockStmt) bool {
	if len(body.List) == 0 {
		return false
	}
	switch last := body.List[len(body.List)-1].(type) {
	case *ast.ReturnStmt, *ast.BranchStmt:
		return true
	case *ast.ExprStmt:
		call, ok := last.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		id, ok := call.Fun.(*ast.Ident)
		return ok && id.Name == "panic"
	}
	return false
}

// knownNil says whether n stands where a check made after set has shown the
// variable to be nil.
func (s *droppedErrorScan) knownNil(variable *ast.Ident, set, n ast.Node) bool {
	for p := s.parents[n]; p != nil; p = s.parents[p] {
		check, ok := p.(*ast.IfStmt)
		if !ok || check.Body.Pos() < set.Pos() {
			continue
		}
		if nodeHolds(check.Body, n) && impliedNil(check.Cond, variable, token.LAND, token.EQL) {
			return true
		}
		if check.Else != nil && nodeHolds(check.Else, n) && impliedNil(check.Cond, variable, token.LOR, token.NEQ) {
			return true
		}
	}
	return false
}

// inOtherBranch says whether set and n stand in two branches of one if, switch
// or select, so that n never runs after set.
func (s *droppedErrorScan) inOtherBranch(set, n ast.Node) bool {
	for p := s.parents[n]; p != nil; p = s.parents[p] {
		switch p := p.(type) {
		case *ast.IfStmt:
			if p.Else != nil && nodeHolds(p.Body, set) && nodeHolds(p.Else, n) {
				return true
			}
		case *ast.CaseClause, *ast.CommClause:
			if !nodeHolds(p, set) && nodeHolds(s.parents[p], set) {
				return true
			}
		}
	}
	return false
}

// sharesOuterLoop says whether a loop holds both set and n while the variable is
// declared outside it, so that n can see the error on the loop's next turn.
func (s *droppedErrorScan) sharesOuterLoop(variable *ast.Ident, set, n ast.Node) bool {
	for p := s.parents[set]; p != nil; p = s.parents[p] {
		switch p.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			if nodeHolds(p, n) && !nodeHolds(set, n) && variable.Obj.Pos() < p.Pos() {
				return true
			}
		}
	}
	return false
}

// isNamedResultAt says whether the variable is a named result of the function
// the return statement leaves.
func (s *droppedErrorScan) isNamedResultAt(variable *ast.Ident, ret ast.Node) bool {
	for p := s.parents[ret]; p != nil; p = s.parents[p] {
		var results *ast.FieldList
		switch fn := p.(type) {
		case *ast.FuncLit:
			results = fn.Type.Results
		case *ast.FuncDecl:
			results = fn.Type.Results
		default:
			continue
		}
		if results != nil {
			for _, field := range results.List {
				for _, name := range field.Names {
					if sameVariable(name, variable) {
						return true
					}
				}
			}
		}
		return false
	}
	return false
}

// compareDroppedErrors returns one line for each site found more often than the
// list says, and one for each entry found less often.
func compareDroppedErrors(found map[droppedErrorSite][]int, known map[droppedErrorSite]int) []string {
	var problems []string
	for site, lines := range found {
		if len(lines) > known[site] {
			problems = append(problems, fmt.Sprintf(
				"%s: %d found at line(s) %v, %d on the list. Return or log the error.", site, len(lines), lines, known[site]))
		}
	}
	for site, count := range known {
		if len(found[site]) < count {
			problems = append(problems, fmt.Sprintf(
				"%s: %d on the list of known gaps, %d found. Correct or remove the entry.", site, count, len(found[site])))
		}
	}
	sort.Strings(problems)
	return problems
}

// droppedErrorFixtures are methods of one service. Each names the calls the
// scanner must report, in source order.
var droppedErrorFixtures = []struct {
	name   string
	source string
	want   []string
}{
	{
		name: "printed to standard output in a goroutine, as DetectCapabilities was before it was logged",
		source: `func (s *Service) Verify(id string) error {
			if s.capabilityService != nil {
				go func() {
					bgCtx := context.Background()
					if err := s.capabilityService.DetectCapabilities(bgCtx, id); err != nil {
						fmt.Printf("Failed to detect capabilities for MCP server %s: %v\n", id, err)
					}
				}()
			}
			return nil
		}`,
		want: []string{"DetectCapabilities"},
	},
	{
		name: "printed to standard output from a method of the receiver, as a VerifyMCPServer call",
		source: `func (s *Service) Create(id string) {
			go func() {
				if err := s.VerifyMCPServer(context.Background(), id); err != nil {
					fmt.Printf("Automatic verification failed for MCP server %s: %v\n", id, err)
				} else {
					fmt.Printf("Automatic verification succeeded for MCP server %s\n", id)
				}
			}()
		}`,
		want: []string{"VerifyMCPServer"},
	},
	{
		name: "blank identifier in the last result position",
		source: `func (s *Service) Blank(id string) {
			_ = s.repo.Save(id)
			agent, _ := s.repo.Get(id)
			if score, _ := s.repo.Score(id); score != nil {
				agent.Score = score
			}
			var tags, _ = s.repo.Tags(id)
			agent.Tags = tags
		}`,
		want: []string{"Save", "Get", "Score", "Tags"},
	},
	{
		name: "service read through a getter and through a local variable",
		source: `func (s *Service) Getter(id string) {
			_ = s.getRepo().Save(id)
			repo := s.getRepo()
			_ = repo.Delete(id)
			field := s.repo
			_ = field.Touch(id)
		}`,
		want: []string{"Save", "Delete", "Touch"},
	},
	{
		name: "blank identifier for a method of the receiver only when it returns an error",
		source: `func (s *Service) load(id string) (*Agent, error) { return s.repo.Get(id) }
		func (s *Service) known(id string) (*Agent, bool) { return nil, false }
		func (s *Service) Own(id string) {
			a, _ := s.load(id)
			b, _ := s.known(id)
			s.keep(a, b)
		}`,
		want: []string{"load"},
	},
	{
		name: "checked, and the cause mentioned nowhere",
		source: `func (s *Service) Checked(id string) error {
			agent, err := s.repo.Get(id)
			if err != nil || agent == nil {
				return errors.New("agent not found")
			}
			if err := s.repo.Save(id); err != nil {
				// nothing
			}
			if score, err := s.repo.Score(id); err == nil {
				agent.Score = score
			}
			tags, tagsErr := s.repo.Tags(id)
			if tagsErr != nil {
				log.Printf("tags of %s could not be read", id)
			}
			agent.Tags = tags
			return nil
		}`,
		want: []string{"Get", "Save", "Score", "Tags"},
	},
	{
		name: "a later error of the same variable does not stand for the first",
		source: `func (s *Service) Again(id string) error {
			err := s.repo.Save(id)
			err = s.repo.Touch(id)
			if err != nil {
				return errors.New("touch failed")
			}
			err = s.repo.Delete(id)
			return err
		}`,
		want: []string{"Save", "Touch"},
	},
	{
		name: "mentioned only where it is nil, or assigned to the blank identifier",
		source: `func (s *Service) Nil(id string) (*Agent, error) {
			if agent, err := s.repo.Get(id); err == nil {
				return agent, err
			}
			err := s.repo.Save(id)
			_ = err
			return nil, nil
		}`,
		want: []string{"Get", "Save"},
	},
	{
		name: "returned",
		source: `func (s *Service) Returned(id string) error {
			if err := s.repo.Save(id); err != nil {
				return err
			}
			agent, err := s.repo.Get(id)
			if err != nil {
				return fmt.Errorf("get agent: %w", err)
			}
			s.keep(agent)
			err = s.repo.Touch(id)
			return err
		}`,
	},
	{
		name: "returned by a bare return of a named result",
		source: `func (s *Service) Named(id string) (err error) {
			err = s.repo.Save(id)
			return
		}`,
	},
	{
		name: "logged",
		source: `func (s *Service) Logged(id string) {
			if err := s.capabilityService.DetectCapabilities(context.Background(), id); err != nil {
				log.Printf("DetectCapabilities failed for MCP server %s: %v", id, err)
			}
			if err := s.repo.Save(id); err != nil {
				slog.Default().Error("save failed", slog.String("error", err.Error()))
			}
		}`,
	},
	{
		name: "set in either branch and returned after both",
		source: `func (s *Service) Branches(id string, first bool) error {
			var err error
			if first {
				err = s.repo.Save(id)
			} else {
				err = s.repo.Touch(id)
			}
			if err != nil {
				return err
			}
			return nil
		}`,
	},
	{
		name: "kept in a loop and returned after it",
		source: `func (s *Service) Loop(id string) error {
			var lastErr error
			for i := 0; i < 3; i++ {
				err := s.repo.Save(id)
				if err == nil {
					return nil
				}
				lastErr = err
			}
			return lastErr
		}`,
	},
	{
		name: "calls that are not made through the receiver",
		source: `func (s *Service) Elsewhere(m map[string]string, body io.Reader) {
			data, _ := io.ReadAll(body)
			name, _ := m["name"]
			s.keep(data, name)
		}`,
	},
}

func TestDroppedErrorScannerReportsFixture(t *testing.T) {
	for _, fixture := range droppedErrorFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "fixture.go", "package p\n"+fixture.source, 0)
			if err != nil {
				t.Fatal(err)
			}
			type call struct {
				line   int
				method string
			}
			var calls []call
			for site, lines := range scanDroppedErrors(fset, map[string]*ast.File{"fixture.go": file}) {
				for _, line := range lines {
					calls = append(calls, call{line, site.method})
				}
			}
			sort.Slice(calls, func(i, j int) bool { return calls[i].line < calls[j].line })
			var got []string
			for _, c := range calls {
				got = append(got, c.method)
			}
			if strings.Join(got, " ") != strings.Join(fixture.want, " ") {
				t.Errorf("reported %q, want %q", got, fixture.want)
			}
		})
	}

	t.Run("comparison with the list", func(t *testing.T) {
		listed := droppedErrorSite{"handlers/a.go", "A.Listed", "Get"}
		added := droppedErrorSite{"handlers/a.go", "A.Added", "Get"}
		mended := droppedErrorSite{"handlers/a.go", "A.Mended", "Get"}
		found := map[droppedErrorSite][]int{listed: {3}, added: {9}}

		if problems := compareDroppedErrors(found, map[droppedErrorSite]int{listed: 1, added: 1}); len(problems) != 0 {
			t.Errorf("a list that matches has problems: %q", problems)
		}
		problems := compareDroppedErrors(found, map[droppedErrorSite]int{listed: 1, mended: 1})
		if len(problems) != 2 || !strings.HasPrefix(problems[0], added.String()) || !strings.HasPrefix(problems[1], mended.String()) {
			t.Errorf("want the added site and the mended entry named, got %q", problems)
		}
		found[listed] = []int{3, 5}
		if problems := compareDroppedErrors(found, map[droppedErrorSite]int{listed: 1, added: 1}); len(problems) != 1 {
			t.Errorf("a second dropped call at a listed site: got %q, want one problem", problems)
		}
	})
}

func TestServiceCallErrorsAreNotDropped(t *testing.T) {
	folders := []struct{ name, path string }{
		{"handlers", "."},
		{"application", filepath.Join("..", "..", "..", "application")},
	}
	found := map[droppedErrorSite][]int{}
	for _, folder := range folders {
		entries, err := os.ReadDir(folder.path)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		files := map[string]*ast.File{}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			file, err := parser.ParseFile(fset, filepath.Join(folder.path, entry.Name()), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files[folder.name+"/"+entry.Name()] = file
		}
		if len(files) == 0 {
			t.Fatalf("no non-test .go file was parsed in %s", folder.path)
		}
		for site, lines := range scanDroppedErrors(fset, files) {
			found[site] = lines
		}
	}
	for _, problem := range compareDroppedErrors(found, knownDroppedErrors) {
		t.Error(problem)
	}
}

// knownDroppedErrors are the sites the scanner finds today, each with the number
// of times the function drops that method's error. Mending one means removing
// its entry, or lowering its number, in the same change.
var knownDroppedErrors = map[droppedErrorSite]int{
	{"application/a2a_service.go", "A2AService.AttestSkill", "GetByID"}:                                                                              2,
	{"application/a2a_service.go", "A2AService.AttestSkill", "IsRevoked"}:                                                                            1,
	{"application/a2a_service.go", "A2AService.AutoAttestAfterTask", "GetByID"}:                                                                      1,
	{"application/a2a_service.go", "A2AService.AutoAttestAfterTask", "IsRevoked"}:                                                                    1,
	{"application/a2a_service.go", "A2AService.CheckA2ASecurity", "Exists"}:                                                                          1,
	{"application/a2a_service.go", "A2AService.CheckA2ASecurity", "GetByAgentID"}:                                                                    1,
	{"application/a2a_service.go", "A2AService.CheckA2ASecurity", "GetByID"}:                                                                         1,
	{"application/a2a_service.go", "A2AService.CheckA2ASecurity", "GetBySkillID"}:                                                                    1,
	{"application/a2a_service.go", "A2AService.CheckA2ASecurity", "GetSecuritySettings"}:                                                             1,
	{"application/a2a_service.go", "A2AService.CheckA2ASecurity", "IsRevoked"}:                                                                       1,
	{"application/a2a_service.go", "A2AService.ComputeA2ATrustScore", "ComputeAveragePeerTrust"}:                                                     1,
	{"application/a2a_service.go", "A2AService.ComputeA2ATrustScore", "GetByAgentID"}:                                                                1,
	{"application/a2a_service.go", "A2AService.ComputeA2ATrustScore", "GetByID"}:                                                                     1,
	{"application/a2a_service.go", "A2AService.EvaluateA2APolicy", "GetByAgentID"}:                                                                   2,
	{"application/a2a_service.go", "A2AService.GetConsensusStatus", "CountUniqueAttesters"}:                                                          1,
	{"application/a2a_service.go", "A2AService.GetConsensusStatus", "CountUniqueOwners"}:                                                             1,
	{"application/a2a_service.go", "A2AService.GetConsensusStatus", "GetByAttestedAgent"}:                                                            1,
	{"application/a2a_service.go", "A2AService.GetEnhancedAgentCard", "GetByAgentID"}:                                                                3,
	{"application/a2a_service.go", "A2AService.GetEnhancedAgentCard", "GetByID"}:                                                                     1,
	{"application/a2a_service.go", "A2AService.GetSecuritySettings", "GetByOrganization"}:                                                            1,
	{"application/a2a_service.go", "A2AService.GetViolationStats", "CountByType"}:                                                                    1,
	{"application/a2a_service.go", "A2AService.LogA2ATask", "GetByAgentID"}:                                                                          2,
	{"application/a2a_service.go", "A2AService.RefreshAttestation", "GetByID"}:                                                                       1,
	{"application/a2a_service.go", "A2AService.RefreshExpiredCards", "RefreshAttestation"}:                                                           1,
	{"application/a2a_service.go", "A2AService.RegisterAgentCard", "Create"}:                                                                         1,
	{"application/a2a_service.go", "A2AService.RegisterSkill", "GetByID"}:                                                                            1,
	{"application/a2a_service.go", "A2AService.RegisterSkill", "GetBySkillID"}:                                                                       1,
	{"application/a2a_service.go", "A2AService.SignA2ARequest", "Create"}:                                                                            1,
	{"application/a2a_service.go", "A2AService.SignA2ARequest", "GetByID"}:                                                                           1,
	{"application/a2a_service.go", "A2AService.UpdateA2ATaskState", "IncrementTaskStats"}:                                                            2,
	{"application/a2a_service.go", "A2AService.UpdateSecuritySettings", "GetByOrganization"}:                                                         1,
	{"application/a2a_service.go", "A2AService.VerifyA2ARequest", "GetByAgentID"}:                                                                    1,
	{"application/a2a_service.go", "A2AService.checkAndApplyA2AConsensus", "CountUniqueAttesters"}:                                                   1,
	{"application/a2a_service.go", "A2AService.checkAndApplyA2AConsensus", "CountUniqueOwners"}:                                                      1,
	{"application/a2a_service.go", "A2AService.signAttestation", "GetByID"}:                                                                          1,
	{"application/a2a_service.go", "A2AService.updatePeerTrust", "GetByPeer"}:                                                                        2,
	{"application/a2a_service.go", "A2AService.updatePeerTrust", "Upsert"}:                                                                           2,
	{"application/agent_registration_verification.go", "AgentService.registrationMode", "GetByID"}:                                                   1,
	{"application/agent_service.go", "AgentService.CreateAgent", "Calculate"}:                                                                        2,
	{"application/agent_service.go", "AgentService.CreateAgent", "CreateCapability"}:                                                                 1,
	{"application/agent_service.go", "AgentService.CreateAgent", "Create"}:                                                                           1,
	{"application/agent_service.go", "AgentService.CreateAgent", "GetByID"}:                                                                          1,
	{"application/agent_service.go", "AgentService.CreateAgent", "Update"}:                                                                           2,
	{"application/agent_service.go", "AgentService.DeleteAgent", "GetByID"}:                                                                          1,
	{"application/agent_service.go", "AgentService.HasCapability", "GetByID"}:                                                                        1,
	{"application/agent_service.go", "AgentService.LogCapabilityResult", "Create"}:                                                                   1,
	{"application/agent_service.go", "AgentService.LogCapabilityResult", "LogVerificationEvent"}:                                                     1,
	{"application/agent_service.go", "AgentService.ReactivateAgent", "Calculate"}:                                                                    1,
	{"application/agent_service.go", "AgentService.RevokeAgent", "Calculate"}:                                                                        1,
	{"application/agent_service.go", "AgentService.SuspendAgent", "Calculate"}:                                                                       1,
	{"application/agent_service.go", "AgentService.UpdateAgent", "Calculate"}:                                                                        1,
	{"application/agent_service.go", "AgentService.UpdateAgent", "CreateRequest"}:                                                                    1,
	{"application/agent_service.go", "AgentService.UpdateAgent", "GetByID"}:                                                                          1,
	{"application/agent_service.go", "AgentService.UpdateAgent", "GetCapabilitiesByAgentID"}:                                                         1,
	{"application/agent_service.go", "AgentService.UpdateAgent", "RevokeCapability"}:                                                                 1,
	{"application/agent_service.go", "AgentService.VerifyAgent", "Calculate"}:                                                                        1,
	{"application/agent_service.go", "AgentService.VerifyCapability", "CreateViolation"}:                                                             4,
	{"application/agent_service.go", "AgentService.VerifyCapability", "Create"}:                                                                      1,
	{"application/agent_service.go", "AgentService.VerifyCapability", "UpdateScore"}:                                                                 1,
	{"application/agent_service.go", "AgentService.VerifyCapability", "UpdateTrustScore"}:                                                            1,
	{"application/agent_service.go", "AgentService.applyRegistrationTags", "AddTagsToAgent"}:                                                         1,
	{"application/agent_service.go", "AgentService.applyRegistrationTags", "Create"}:                                                                 1,
	{"application/agent_service.go", "AgentService.applyRegistrationTags", "SearchTags"}:                                                             1,
	{"application/agent_service.go", "AgentService.checkAndCreateTrustScoreDropAlert", "GetUnacknowledged"}:                                          1,
	{"application/agent_service.go", "AgentService.createAutoVerificationEvent", "CreateVerificationEvent"}:                                          1,
	{"application/agent_service.go", "AgentService.createPolicyAlert", "Create"}:                                                                     1,
	{"application/agent_service.go", "AgentService.evaluateTrustScoreChange", "EvaluateTrustScoreOnUpdate"}:                                          1,
	{"application/agent_service.go", "AgentService.recalculateAfterTalksToChange", "Calculate"}:                                                      1,
	{"application/agent_service.go", "AgentService.registerAgent", "Calculate"}:                                                                      2,
	{"application/agent_service.go", "AgentService.registerAgent", "Create"}:                                                                         1,
	{"application/agent_service.go", "AgentService.talksToKeys", "GetByOrganization"}:                                                                1,
	{"application/alert_service.go", "AlertService.AcknowledgeAlert", "GetByID"}:                                                                     1,
	{"application/alert_service.go", "AlertService.CheckTrustScoreDrop", "GetUnacknowledged"}:                                                        1,
	{"application/alert_service.go", "AlertService.CheckTrustScores", "GetUnacknowledged"}:                                                           1,
	{"application/alert_service.go", "AlertService.DetectUnusualAccessPatterns", "Create"}:                                                           1,
	{"application/alert_service.go", "AlertService.DetectUnusualAccessPatterns", "GetUnacknowledged"}:                                                1,
	{"application/alert_service.go", "AlertService.DetectUnusualAccessPatterns", "checkFailedVerificationSpike"}:                                     1,
	{"application/alert_service.go", "AlertService.DetectUnusualAccessPatterns", "checkHighVolumeAccess"}:                                            1,
	{"application/alert_service.go", "AlertService.DetectUnusualAccessPatterns", "checkOffHoursAccess"}:                                              1,
	{"application/alert_service.go", "AlertService.DetectUnusualAccessPatterns", "checkUnusualResourceAccess"}:                                       1,
	{"application/alert_service.go", "AlertService.ResolveAlert", "GetByID"}:                                                                         1,
	{"application/alert_service.go", "AlertService.checkFailedVerificationSpike", "GetByID"}:                                                         1,
	{"application/alert_service.go", "AlertService.checkHighVolumeAccess", "GetByID"}:                                                                1,
	{"application/alert_service.go", "AlertService.checkOffHoursAccess", "GetByID"}:                                                                  1,
	{"application/alert_service.go", "AlertService.checkUnusualResourceAccess", "GetByID"}:                                                           1,
	{"application/alert_service.go", "AlertService.triggerAlertWebhook", "TriggerEvent"}:                                                             1,
	{"application/atc_issuance_service.go", "ATCIssuanceService.resolvePublisher", "GetByID"}:                                                        1,
	{"application/auth_service.go", "AuthService.ChangePassword", "GetByID"}:                                                                         1,
	{"application/auth_service.go", "AuthService.ChangePassword", "VerifyPassword"}:                                                                  1,
	{"application/auth_service.go", "AuthService.LoginWithPasswordExtended", "GetByEmail"}:                                                           1,
	{"application/auth_service.go", "AuthService.ValidateAPIKey", "UpdateLastUsed"}:                                                                  1,
	{"application/behavior_analysis_service.go", "BehaviorAnalysisService.DetectAnomalies", "RecordAnomaly"}:                                         1,
	{"application/behavior_analysis_service.go", "BehaviorAnalysisService.DetectAnomalies", "getCurrentVelocity"}:                                    1,
	{"application/behavior_analysis_service.go", "BehaviorAnalysisService.RecordActivity", "updateVelocityStats"}:                                    1,
	{"application/bootstrap_token_service.go", "BootstrapTokenService.Exchange", "GetByHash"}:                                                        1,
	{"application/capability_request_service.go", "CapabilityRequestService.ApproveRequest", "UpdateStatus"}:                                         1,
	{"application/capability_request_service.go", "CapabilityRequestService.CreateRequest", "CreateCapability"}:                                      1,
	{"application/capability_request_service.go", "CapabilityRequestService.CreateRequest", "GetByID"}:                                               1,
	{"application/capability_request_service.go", "CapabilityRequestService.CreateRequest", "UpdateStatus"}:                                          1,
	{"application/capability_service.go", "CapabilityService.GrantCapability", "Calculate"}:                                                          1,
	{"application/capability_service.go", "CapabilityService.GrantCapability", "Create"}:                                                             1,
	{"application/capability_service.go", "CapabilityService.GrantCapability", "GetCapabilityDefinition"}:                                            1,
	{"application/capability_service.go", "CapabilityService.MarkHoneytoken", "Create"}:                                                              1,
	{"application/capability_service.go", "CapabilityService.RevokeCapability", "Calculate"}:                                                         1,
	{"application/capability_service.go", "CapabilityService.RevokeCapability", "Create"}:                                                            1,
	{"application/capability_service.go", "CapabilityService.ValidateAndRegisterCapability", "GetCapabilityDefinition"}:                              2,
	{"application/capability_service.go", "CapabilityService.VerifyAction", "Create"}:                                                                1,
	{"application/capability_service.go", "CapabilityService.VerifyAction", "GetCapabilityDefinition"}:                                               1,
	{"application/capability_service.go", "CapabilityService.VerifyAction", "UpdateLastCapabilityCheck"}:                                             1,
	{"application/compliance_service.go", "ComplianceService.CollectEvidence", "GetByOrganization"}:                                                  4,
	{"application/compliance_service.go", "ComplianceService.ExportComplianceReportFull", "GetByFramework"}:                                          1,
	{"application/compliance_service.go", "ComplianceService.ExportComplianceReportFull", "GetByOrganization"}:                                       2,
	{"application/compliance_service.go", "ComplianceService.ExportComplianceReportFull", "GetTrending"}:                                             1,
	{"application/compliance_service.go", "ComplianceService.ExportToCSV", "GetByOrganization"}:                                                      1,
	{"application/compliance_service.go", "ComplianceService.GenerateComplianceReport", "GetByOrganization"}:                                         1,
	{"application/compliance_service.go", "ComplianceService.GetComplianceStatus", "GetByOrganization"}:                                              1,
	{"application/compliance_service.go", "ComplianceService.GetDataRetentionPolicies", "GetByOrganization"}:                                         2,
	{"application/compliance_service.go", "ComplianceService.GetDataRetentionStatus", "GetByOrganization"}:                                           1,
	{"application/compliance_service.go", "ComplianceService.buildSecurityAlertsReport", "GetByOrganization"}:                                        1,
	{"application/compliance_service.go", "ComplianceService.evaluateCheckWithDetails", "CountByOrganization"}:                                       1,
	{"application/compliance_service.go", "ComplianceService.evaluateCheckWithDetails", "GetByOrganization"}:                                         9,
	{"application/compliance_service.go", "ComplianceService.evaluateCheckWithDetails", "GetUnacknowledged"}:                                         1,
	{"application/detection_service.go", "DetectionService.GetDetectionStatus", "QueryContext"}:                                                      1,
	{"application/detection_service.go", "DetectionService.ReportDetections", "ExecContext"}:                                                         2,
	{"application/detection_service.go", "DetectionService.updateSDKHeartbeat", "ExecContext"}:                                                       1,
	{"application/device_auth_service.go", "DeviceAuthService.ApproveDeviceCode", "GetByUserCode"}:                                                   1,
	{"application/device_auth_service.go", "DeviceAuthService.DenyDeviceCode", "GetByUserCode"}:                                                      1,
	{"application/device_auth_service.go", "DeviceAuthService.PollToken", "GetByDeviceCode"}:                                                         1,
	{"application/drift_detection_service.go", "DriftDetectionService.DetectDrift", "applyTrustScorePenalty"}:                                        1,
	{"application/drift_detection_service.go", "DriftDetectionService.DetectDrift", "createDriftAlert"}:                                              1,
	{"application/fga_engine.go", "FGAEngine.Authorize", "GetAgent"}:                                                                                 1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.GetConnectedAgentsForMCP", "GetByID"}:                                          1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.GetMCPAttestations", "GetByID"}:                                                4,
	{"application/mcp_attestation_service.go", "MCPAttestationService.GetMCPServersForAgent", "GetByID"}:                                             1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RecalculateAllConfidenceScores", "updateMCPConfidenceScore"}:                   1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RecheckConsensusVerifications", "withdrawConsensusVerificationOnDisagreement"}: 1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RecordAgentMCPConnection", "GetByAgentAndMCPServer"}:                           1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RecordMCPUsageReport", "GetByAgentAndMCPServer"}:                               1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RevokeAllAttestationsByAgent", "InvalidateAttestation"}:                        1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RevokeAllAttestationsByAgent", "updateMCPConfidenceScore"}:                     1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RevokeAttestation", "GetAttestationByID"}:                                      1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RevokeAttestation", "GetByID"}:                                                 2,
	{"application/mcp_attestation_service.go", "MCPAttestationService.RevokeAttestation", "updateMCPConfidenceScore"}:                                1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.VerifyAndRecordAttestation", "Create"}:                                         2,
	{"application/mcp_attestation_service.go", "MCPAttestationService.VerifyAndRecordAttestation", "GetByID"}:                                        2,
	{"application/mcp_attestation_service.go", "MCPAttestationService.VerifyAndRecordAttestation", "GetChallengeByValue"}:                            1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.VerifyAndRecordAttestation", "GetConsensusStatus"}:                             1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.VerifyAndRecordAttestation", "RecomputeFromAttestation"}:                       1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.VerifyAndRecordAttestation", "UpsertFromAttestation"}:                          1,
	{"application/mcp_attestation_service.go", "MCPAttestationService.updateMCPConfidenceScore", "checkAndApplyConsensusVerification"}:               1,
	{"application/mcp_capability_service.go", "MCPCapabilityService.DetectCapabilities", "RecomputeFromWellKnown"}:                                   1,
	{"application/mcp_manifest_service.go", "MCPManifestService.raiseDriftAlert", "Create"}:                                                          1,
	{"application/mcp_manifest_service.go", "MCPManifestService.raiseDriftAlert", "GetByID"}:                                                         1,
	{"application/mcp_policy_evaluator.go", "MCPPolicyEvaluator.EvaluateAllMCPServers", "EvaluateMCPServer"}:                                         1,
	{"application/mcp_policy_evaluator.go", "MCPPolicyEvaluator.EvaluateMCPServer", "evaluatePolicy"}:                                                1,
	{"application/mcp_service.go", "MCPService.CreateMCPServer", "Create"}:                                                                           3,
	{"application/mcp_service.go", "MCPService.CreateMCPServer", "GetByAgentAndMCPServer"}:                                                           1,
	{"application/mcp_service.go", "MCPService.CreateMCPServer", "GetByID"}:                                                                          1,
	{"application/mcp_service.go", "MCPService.CreateMCPServer", "GetByURL"}:                                                                         1,
	{"application/mcp_service.go", "MCPService.CreateMCPServer", "Update"}:                                                                           1,
	{"application/mcp_service.go", "MCPService.VerifyMCPCapability", "Create"}:                                                                       1,
	{"application/mcp_service.go", "MCPService.VerifyMCPServer", "Create"}:                                                                           1,
	{"application/mcp_service.go", "MCPService.VerifyMCPServer", "GetByID"}:                                                                          1,
	{"application/mcp_service.go", "MCPService.applyRegistrationTags", "AddTagsToMCPServer"}:                                                         1,
	{"application/mcp_service.go", "MCPService.scoreServer", "CalculateTrustScore"}:                                                                  1,
	{"application/mcp_service.go", "MCPService.updateAgentTalksTo", "GetByID"}:                                                                       1,
	{"application/mcp_service.go", "MCPService.updateAgentTalksTo", "Update"}:                                                                        2,
	{"application/mcp_trust_calculator.go", "MCPTrustCalculator.calculateCapabilityStability", "GetByServerID"}:                                      1,
	{"application/mcp_trust_calculator.go", "MCPTrustCalculator.calculateConnectionHealth", "GetValidAttestationsByMCP"}:                             1,
	{"application/mcp_trust_calculator.go", "MCPTrustCalculator.calculateSecurityPosture", "GetUnacknowledgedByResourceID"}:                          1,
	{"application/oidc_sign_in_service.go", "OIDCSignInService.CompleteSignIn", "usersWithEmail"}:                                                    1,
	{"application/oidc_sign_in_service.go", "OIDCSignInService.openFlow", "OpenOIDCSignInFlow"}:                                                      1,
	{"application/registration_service.go", "RegistrationService.ApproveRegistrationRequest", "GetRegistrationRequest"}:                              1,
	{"application/registration_service.go", "RegistrationService.ApproveRegistrationRequest", "SendTemplatedEmail"}:                                  1,
	{"application/registration_service.go", "RegistrationService.CreateAccessRequest", "GetByEmail"}:                                                 1,
	{"application/registration_service.go", "RegistrationService.CreateAccessRequest", "GetRegistrationRequestByEmail"}:                              1,
	{"application/registration_service.go", "RegistrationService.CreateManualRegistrationRequest", "GetByEmail"}:                                     1,
	{"application/registration_service.go", "RegistrationService.CreateManualRegistrationRequest", "GetRegistrationRequestByEmail"}:                  1,
	{"application/registration_service.go", "RegistrationService.CreateManualRegistrationRequest", "SendTemplatedEmail"}:                             1,
	{"application/registration_service.go", "RegistrationService.RejectRegistrationRequest", "GetRegistrationRequest"}:                               1,
	{"application/registration_service.go", "RegistrationService.RequestPasswordReset", "GetByEmail"}:                                                1,
	{"application/registration_service.go", "RegistrationService.RequestPasswordReset", "SendTemplatedEmail"}:                                        1,
	{"application/registration_service.go", "RegistrationService.ResetPassword", "GetByPasswordResetToken"}:                                          1,
	{"application/registration_service.go", "RegistrationService.findOrCreateOrganization", "GetByDomain"}:                                           1,
	{"application/registry_bridge_service.go", "RegistryBridgeService.buildOrgContribution", "GetByAgent"}:                                           1,
	{"application/remediation_service.go", "RemediationService.RecordFinding", "GetByFindingAndAgent"}:                                               1,
	{"application/sdk_token_service.go", "SDKTokenService.FamilyOf", "GetByID"}:                                                                      1,
	{"application/sdk_token_service.go", "SDKTokenService.RevokeTokenRow", "GetByID"}:                                                                1,
	{"application/secrets_service.go", "SecretsService.Resolve", "GetByID"}:                                                                          1,
	{"application/secrets_service.go", "SecretsService.RotateCredential", "GetByID"}:                                                                 1,
	{"application/secrets_service.go", "SecretsService.StoreCredential", "GetByID"}:                                                                  1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateAuthFailures", "Create"}:                                               2,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateAuthFailures", "GetByOrganization"}:                                    1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateConfigDrift", "GetRecentActionsByAgent"}:                               1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateDataExfiltration", "GetCumulativeSize"}:                                1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateTrustScoreOnUpdate", "createTrustScoreAlert"}:                          2,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateTrustScoreOnUpdate", "suspendAgentForLowTrustScore"}:                   1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateUnauthorizedAccess", "GetRecentActionsByAgent"}:                        1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateUnusualActivity", "CountActionsByAgentInTimeWindow"}:                   1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateUnusualActivity", "DetectAnomalies"}:                                   1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateUnusualActivity", "GetByType"}:                                         1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateUnusualActivity", "GetRecentActionsByAgent"}:                           1,
	{"application/security_policy_service.go", "SecurityPolicyService.EvaluateUnusualActivity", "RecordActivity"}:                                    1,
	{"application/security_policy_service.go", "SecurityPolicyService.createDataExfiltrationAlert", "Create"}:                                        1,
	{"application/security_policy_service.go", "SecurityPolicyService.createDataExfiltrationAlert", "GetByOrganization"}:                             1,
	{"application/security_policy_service.go", "SecurityPolicyService.createTrustScoreAlert", "GetByOrganization"}:                                   1,
	{"application/security_policy_service.go", "SecurityPolicyService.trustScoreEvaluable", "GetAgentStatistics"}:                                    1,
	{"application/security_service.go", "SecurityService.performSecurityScanAsync", "GetByOrganization"}:                                             1,
	{"application/security_service.go", "SecurityService.performSecurityScanAsync", "UpdateSecurityScan"}:                                            1,
	{"application/security_service.go", "SecurityService.performSecurityScan", "GetByOrganization"}:                                                  1,
	{"application/tag_service.go", "TagService.SuggestTagsForAgent", "GetAgentTags"}:                                                                 1,
	{"application/tag_service.go", "TagService.SuggestTagsForAgent", "List"}:                                                                         1,
	{"application/tag_service.go", "TagService.SuggestTagsForMCPServer", "GetMCPServerTags"}:                                                         1,
	{"application/tag_service.go", "TagService.SuggestTagsForMCPServer", "List"}:                                                                     1,
	{"application/trust_calculator.go", "TrustCalculator.calculateConfidence", "GetAgentStatistics"}:                                                 1,
	{"application/trust_calculator.go", "TrustCalculator.calculateConfidence", "GetByResourceID"}:                                                    1,
	{"application/trust_calculator.go", "TrustCalculator.calculateConfidence", "GetLatestTMEScore"}:                                                  1,
	{"application/trust_calculator.go", "TrustCalculator.calculateConfidence", "GetLatest"}:                                                          1,
	{"application/trust_calculator.go", "TrustCalculator.calculateDriftDetection", "GetByResourceID"}:                                                1,
	{"application/trust_calculator.go", "TrustCalculator.calculateDriftDetection", "ListByAgent"}:                                                    1,
	{"application/trust_calculator.go", "TrustCalculator.calculateExecutionIsolation", "GetLatest"}:                                                  1,
	{"application/trust_calculator.go", "TrustCalculator.calculateFactorsDetailed", "GetLatestTMEScore"}:                                             1,
	{"application/trust_calculator.go", "TrustCalculator.calculateSecurityAlerts", "GetUnacknowledgedByResourceID"}:                                  1,
	{"application/trust_calculator.go", "TrustCalculator.calculateSecurityAlerts", "GetViolationsByAgentID"}:                                         1,
	{"application/trust_calculator.go", "TrustCalculator.calculateSuccessRate", "GetAgentStatistics"}:                                                1,
	{"application/trust_calculator.go", "TrustCalculator.calculateUptime", "GetAgentStatistics"}:                                                     1,
	{"application/trust_calculator.go", "TrustCalculator.calculateVerificationStatus", "GetAgentStatistics"}:                                         1,
	{"application/workload_enrollment_service.go", "WorkloadEnrollmentService.Enroll", "LogAgentAction"}:                                             1,
	{"application/workload_enrollment_service.go", "WorkloadEnrollmentService.Enroll", "MarkUsed"}:                                                   1,
	{"application/workload_enrollment_service.go", "WorkloadEnrollmentService.refuse", "LogAction"}:                                                  1,
	{"application/workload_enrollment_service.go", "WorkloadEnrollmentService.refuse", "LogAgentAction"}:                                             1,
	{"handlers/a2a_handler.go", "A2AHandler.AttestSkill", "getAgentIDFromContext"}:                                                                   1,
	{"handlers/a2a_handler.go", "A2AHandler.CheckSecurity", "getAgentIDFromContext"}:                                                                 1,
	{"handlers/a2a_handler.go", "A2AHandler.ComputeA2ATrustScore", "GetAgent"}:                                                                       1,
	{"handlers/a2a_handler.go", "A2AHandler.GetA2ATrustScore", "GetA2ATrustScore"}:                                                                   1,
	{"handlers/a2a_handler.go", "A2AHandler.GetAgentCard", "GetEnhancedAgentCard"}:                                                                   1,
	{"handlers/a2a_handler.go", "A2AHandler.GetPeerTrustScore", "GetPeerTrustScore"}:                                                                 1,
	{"handlers/a2a_handler.go", "A2AHandler.GetPublicAgentCard", "GetEnhancedAgentCard"}:                                                             1,
	{"handlers/a2a_handler.go", "A2AHandler.GetSecuritySettings", "getOrgIDFromContext"}:                                                             1,
	{"handlers/a2a_handler.go", "A2AHandler.GetSecurityViolations", "getOrgIDFromContext"}:                                                           1,
	{"handlers/a2a_handler.go", "A2AHandler.GetTrustScoreAlt", "GetA2ATrustScore"}:                                                                   1,
	{"handlers/a2a_handler.go", "A2AHandler.ListPeerTrusts", "getAgentIDFromContext"}:                                                                1,
	{"handlers/a2a_handler.go", "A2AHandler.LogTask", "getAgentIDFromContext"}:                                                                       2,
	{"handlers/a2a_handler.go", "A2AHandler.RecordInteraction", "GetPeerTrustScore"}:                                                                 1,
	{"handlers/a2a_handler.go", "A2AHandler.RecordInteraction", "getAgentIDFromContext"}:                                                             1,
	{"handlers/a2a_handler.go", "A2AHandler.RefreshCardAttestation", "GetAgent"}:                                                                     1,
	{"handlers/a2a_handler.go", "A2AHandler.RegisterAgentCardAlt", "getAgentIDFromContext"}:                                                          1,
	{"handlers/a2a_handler.go", "A2AHandler.RegisterAgentCard", "GetAgent"}:                                                                          1,
	{"handlers/a2a_handler.go", "A2AHandler.RegisterSkill", "getAgentIDFromContext"}:                                                                 1,
	{"handlers/a2a_handler.go", "A2AHandler.SignRequestAlt", "getAgentIDFromContext"}:                                                                1,
	{"handlers/a2a_handler.go", "A2AHandler.UpdateSecuritySettings", "getOrgIDFromContext"}:                                                          1,
	{"handlers/a2a_handler.go", "A2AHandler.UpdateTaskState", "GetA2ATask"}:                                                                          1,
	{"handlers/a2a_handler.go", "A2AHandler.recordCardReplaced", "getAgentIDFromContext"}:                                                            1,
	{"handlers/account_deletion_handler.go", "AccountDeletionHandler.RequestDeletion", "GetByID"}:                                                    1,
	{"handlers/action_request_statement.go", "VerificationHandler.createVerificationFromStatement", "Log"}:                                           1,
	{"handlers/admin_handler.go", "AdminHandler.ApproveRegistrationRequest", "GetRegistrationRequest"}:                                               1,
	{"handlers/admin_handler.go", "AdminHandler.BulkAcknowledgeAlerts", "BulkAcknowledgeAlerts"}:                                                     1,
	{"handlers/admin_handler.go", "AdminHandler.ExportAuditLogs", "GetAuditLogs"}:                                                                    1,
	{"handlers/admin_handler.go", "AdminHandler.GetAlerts", "CountBySeverity"}:                                                                       1,
	{"handlers/admin_handler.go", "AdminHandler.GetAlerts", "CountUnacknowledged"}:                                                                   1,
	{"handlers/admin_handler.go", "AdminHandler.GetAlerts", "GetAlerts"}:                                                                             1,
	{"handlers/admin_handler.go", "AdminHandler.GetAuditLogs", "GetAuditLogs"}:                                                                       1,
	{"handlers/admin_handler.go", "AdminHandler.GetDashboardStats", "CountActiveUsers"}:                                                              1,
	{"handlers/admin_handler.go", "AdminHandler.GetDashboardStats", "CountOpenIncidents"}:                                                            1,
	{"handlers/admin_handler.go", "AdminHandler.GetDashboardStats", "GetAlerts"}:                                                                     1,
	{"handlers/admin_handler.go", "AdminHandler.GetDashboardStats", "GetUsersByOrganization"}:                                                        1,
	{"handlers/admin_handler.go", "AdminHandler.GetDashboardStats", "ListAgents"}:                                                                    1,
	{"handlers/admin_handler.go", "AdminHandler.GetDashboardStats", "ListMCPServers"}:                                                                1,
	{"handlers/admin_handler.go", "AdminHandler.GetEnforcementSettings", "GetEnforcementSettings"}:                                                   1,
	{"handlers/admin_handler.go", "AdminHandler.GetOrganizationSettings", "GetOrganizationSettings"}:                                                 1,
	{"handlers/admin_handler.go", "AdminHandler.GetPendingUsers", "GetPendingUsers"}:                                                                 1,
	{"handlers/admin_handler.go", "AdminHandler.ListRegistrationRequests", "ListPendingRegistrationRequests"}:                                        1,
	{"handlers/admin_handler.go", "AdminHandler.ListUsers", "GetUsersByOrganization"}:                                                                1,
	{"handlers/admin_handler.go", "AdminHandler.RejectRegistrationRequest", "GetRegistrationRequest"}:                                                1,
	{"handlers/admin_handler.go", "AdminHandler.UpdateEnforcementSettings", "GetEnforcementSettings"}:                                                1,
	{"handlers/agent_handler.go", "AgentHandler.CreateAgent", "GenerateAPIKey"}:                                                                      1,
	{"handlers/agent_handler.go", "AgentHandler.DownloadSDK", "GetAgentCredentials"}:                                                                 1,
	{"handlers/agent_handler.go", "AgentHandler.GetAgentActivity", "GetAgentActivity"}:                                                               1,
	{"handlers/agent_handler.go", "AgentHandler.GetAgentAlerts", "GetAlertsByAgent"}:                                                                 1,
	{"handlers/agent_handler.go", "AgentHandler.GetAgentByIdentifier", "GetAgentByName"}:                                                             1,
	{"handlers/agent_handler.go", "AgentHandler.GetAgentMCPServers", "GetMCPServersForAgent"}:                                                        1,
	{"handlers/agent_handler.go", "AgentHandler.GetAgentMCPServers", "GetMCPServer"}:                                                                 1,
	{"handlers/agent_handler.go", "AgentHandler.GetAgentMCPServers", "ListMCPServers"}:                                                               1,
	{"handlers/agent_handler.go", "AgentHandler.GetCredentials", "GetAgentCredentials"}:                                                              1,
	{"handlers/agent_handler.go", "AgentHandler.ListAgents", "GetAgentTagsByAgentIDs"}:                                                               1,
	{"handlers/agent_handler.go", "AgentHandler.ListAgents", "GetCapabilitiesByAgentIDs"}:                                                            1,
	{"handlers/agent_handler.go", "AgentHandler.ListAgents", "ListAgentsFiltered"}:                                                                   1,
	{"handlers/agent_handler.go", "AgentHandler.LogCapabilityResult", "LogCapabilityResult"}:                                                         1,
	{"handlers/agent_handler.go", "AgentHandler.ReactivateAgent", "GetAgent"}:                                                                        1,
	{"handlers/agent_handler.go", "AgentHandler.RevokeAgent", "GetAgent"}:                                                                            1,
	{"handlers/agent_handler.go", "AgentHandler.RotateCredentials", "GetAgent"}:                                                                      1,
	{"handlers/agent_handler.go", "AgentHandler.SuspendAgent", "GetAgent"}:                                                                           1,
	{"handlers/agent_handler.go", "AgentHandler.UpdateAgentKeys", "GetAgent"}:                                                                        1,
	{"handlers/agent_handler.go", "AgentHandler.UpdateAgentTrustScore", "GetAgent"}:                                                                  1,
	{"handlers/agent_handler.go", "AgentHandler.UpdateAgentTrustScore", "UpdateTrustScore"}:                                                          1,
	{"handlers/agent_handler.go", "AgentHandler.VerifyAgent", "GetAgent"}:                                                                            1,
	{"handlers/agent_handler.go", "AgentHandler.VerifyCapability", "CreateAlert"}:                                                                    1,
	{"handlers/agent_handler.go", "AgentHandler.VerifyCapability", "GetByID"}:                                                                        1,
	{"handlers/agent_handler.go", "AgentHandler.VerifyCapability", "LogVerification"}:                                                                1,
	{"handlers/agent_handler.go", "AgentHandler.VerifyCapability", "UpdateLastActive"}:                                                               1,
	{"handlers/agent_handler.go", "AgentHandler.VerifyCapability", "VerifyCapability"}:                                                               1,
	{"handlers/agent_handler.go", "AgentHandler.agentTags", "GetAgentTags"}:                                                                          1,
	{"handlers/agent_security_endpoints.go", "AgentHandler.GetAgentAuditLogs", "GetAuditLogs"}:                                                       1,
	{"handlers/aip_handler.go", "AIPHandler.ResolveDID", "GetByID"}:                                                                                  1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetDashboardStats", "GetAlerts"}:                                                             1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetDashboardStats", "GetIncidents"}:                                                          1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetDashboardStats", "GetLast24HoursStatistics"}:                                              1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetDashboardStats", "GetUsersByOrganization"}:                                                1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetDashboardStats", "ListMCPServers"}:                                                        1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetTrustScoreTrends", "ListAgents"}:                                                          4,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetTrustScoreTrends", "Query"}:                                                               2,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetUsageStatistics", "ListAgents"}:                                                           1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetVerificationActivity", "ListAgents"}:                                                      1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetVerificationActivity", "ListMCPServers"}:                                                  1,
	{"handlers/analytics_handler.go", "AnalyticsHandler.GetVerificationActivity", "Query"}:                                                           1,
	{"handlers/api_key_handler.go", "APIKeyHandler.DisableAPIKey", "RevokeAPIKey"}:                                                                   1,
	{"handlers/api_key_handler.go", "APIKeyHandler.ListAPIKeys", "ListAPIKeys"}:                                                                      1,
	{"handlers/atc_issuance_handler.go", "ATCIssuanceHandler.IssueATC", "LogAction"}:                                                                 1,
	{"handlers/auth_handler.go", "AuthHandler.GetCurrentOrganization", "GetByID"}:                                                                    1,
	{"handlers/auth_handler.go", "AuthHandler.LocalLogin", "GenerateTokenPair"}:                                                                      1,
	{"handlers/auth_handler.go", "AuthHandler.Logout", "RevokeSessionCheckedFrom"}:                                                                   1,
	{"handlers/auth_handler.go", "AuthHandler.Logout", "RevokeTokenChecked"}:                                                                         1,
	{"handlers/auth_handler.go", "AuthHandler.Logout", "ValidateToken"}:                                                                              1,
	{"handlers/auth_handler.go", "AuthHandler.Me", "GetByID"}:                                                                                        1,
	{"handlers/auth_handler.go", "AuthHandler.Me", "GetUserByID"}:                                                                                    1,
	{"handlers/auth_handler.go", "AuthHandler.logoutPrincipal", "ValidateToken"}:                                                                     2,
	{"handlers/auth_handler.go", "AuthHandler.retireSDKTokenRow", "GetByTokenHash"}:                                                                  1,
	{"handlers/auth_reauth_handler.go", "AuthReauthHandler.Reauthenticate", "ValidateToken"}:                                                         2,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.RefreshToken", "GetByTokenHash"}:                                                        2,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.RefreshToken", "GetTokenID"}:                                                            1,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.RefreshToken", "RefreshTokenPair"}:                                                      1,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.RefreshToken", "ValidateToken"}:                                                         2,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.classifySDKRowReuse", "SuccessorOf"}:                                                    1,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.refreshPrincipal", "GetByID"}:                                                           1,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.reuseDetected", "ValidateToken"}:                                                        1,
	{"handlers/auth_refresh_handler.go", "AuthRefreshHandler.sdkRowRefused", "ValidateToken"}:                                                        1,
	{"handlers/authorize_handler.go", "AuthorizeHandler.Authorize", "Authorize"}:                                                                     1,
	{"handlers/bootstrap_token_handler.go", "BootstrapTokenHandler.Exchange", "RevokeExposed"}:                                                       1,
	{"handlers/bootstrap_token_handler.go", "BootstrapTokenHandler.Mint", "Mint"}:                                                                    1,
	{"handlers/bootstrap_token_handler.go", "BootstrapTokenHandler.Revoke", "Revoke"}:                                                                1,
	{"handlers/capability_handler.go", "CapabilityHandler.GrantCapability", "getUserIDFromContext"}:                                                  1,
	{"handlers/capability_handler.go", "CapabilityHandler.MarkHoneytoken", "GetByID"}:                                                                1,
	{"handlers/capability_handler.go", "CapabilityHandler.MarkHoneytoken", "GetCapabilityByID"}:                                                      1,
	{"handlers/capability_handler.go", "CapabilityHandler.MarkHoneytoken", "getUserIDFromContext"}:                                                   1,
	{"handlers/capability_handler.go", "CapabilityHandler.RegisterCapability", "GetAgentCapabilities"}:                                               1,
	{"handlers/capability_handler.go", "CapabilityHandler.RegisterCapability", "GetByID"}:                                                            1,
	{"handlers/capability_handler.go", "CapabilityHandler.RevokeCapability", "GetByID"}:                                                              1,
	{"handlers/capability_handler.go", "CapabilityHandler.RevokeCapability", "GetCapabilityByID"}:                                                    1,
	{"handlers/capability_handler.go", "CapabilityHandler.RevokeCapability", "getUserIDFromContext"}:                                                 1,
	{"handlers/capability_request_handler.go", "CapabilityRequestHandlers.ListAgentCapabilityRequests", "ListRequests"}:                              1,
	{"handlers/capability_request_handler.go", "CapabilityRequestHandlers.ListCapabilityRequests", "ListRequests"}:                                   1,
	{"handlers/compliance_handler.go", "ComplianceHandler.ExportComplianceReport", "ExportComplianceReportFull"}:                                     1,
	{"handlers/compliance_handler.go", "ComplianceHandler.ExportComplianceReport", "ExportToCSV"}:                                                    1,
	{"handlers/compliance_handler.go", "ComplianceHandler.GetAccessReview", "GetAccessReview"}:                                                       1,
	{"handlers/compliance_handler.go", "ComplianceHandler.GetComplianceMetrics", "GetComplianceMetrics"}:                                             1,
	{"handlers/compliance_handler.go", "ComplianceHandler.GetComplianceStatus", "GetComplianceStatus"}:                                               1,
	{"handlers/compliance_handler.go", "ComplianceHandler.GetComplianceTrending", "GetComplianceTrending"}:                                           1,
	{"handlers/compliance_handler.go", "ComplianceHandler.GetEvidenceForCheck", "GetEvidenceForCheck"}:                                               1,
	{"handlers/compliance_handler.go", "ComplianceHandler.ListEvidence", "ListEvidence"}:                                                             1,
	{"handlers/compliance_handler.go", "ComplianceHandler.RecordComplianceSnapshot", "RecordComplianceSnapshot"}:                                     1,
	{"handlers/compliance_handler.go", "ComplianceHandler.RunComplianceCheck", "RunComplianceCheck"}:                                                 1,
	{"handlers/device_auth_handler.go", "DeviceAuthHandler.GetDeviceVerification", "GetDeviceCodeByUserCode"}:                                        1,
	{"handlers/device_auth_handler.go", "DeviceAuthHandler.RequestDeviceCode", "InitiateDeviceAuth"}:                                                 1,
	{"handlers/lifecycle_handler.go", "LifecycleHandler.BulkStatus", "GetAgentsByIDs"}:                                                               1,
	{"handlers/lifecycle_handler.go", "LifecycleHandler.GetRevocationList", "ListRevokedIDs"}:                                                        1,
	{"handlers/lifecycle_handler.go", "LifecycleHandler.Heartbeat", "RecordHeartbeat"}:                                                               1,
	{"handlers/mcp_attestation_handler.go", "MCPAttestationHandler.RecordMCPUsageReport", "RecordMCPUsageReport"}:                                    1,
	{"handlers/mcp_graph_handler.go", "MCPGraphHandler.GetConnectionGraph", "GetValidAttestationsByMCP"}:                                             1,
	{"handlers/mcp_graph_handler.go", "MCPGraphHandler.GetMCPServerConnections", "GetValidAttestationsByMCP"}:                                        1,
	{"handlers/mcp_handler.go", "MCPHandler.CreateMCPServer", "GetByID"}:                                                                             2,
	{"handlers/mcp_handler.go", "MCPHandler.GetMCPServerAuditLogs", "GetAuditLogs"}:                                                                  1,
	{"handlers/mcp_handler.go", "MCPHandler.GetMCPServerAuditLogs", "GetCapabilities"}:                                                               1,
	{"handlers/mcp_handler.go", "MCPHandler.GetMCPServerAuditLogs", "GetMCPAttestations"}:                                                            1,
	{"handlers/mcp_handler.go", "MCPHandler.GetMCPServerByName", "GetMCPServerByName"}:                                                               1,
	{"handlers/mcp_handler.go", "MCPHandler.GetMCPServerCapabilities", "GetCapabilities"}:                                                            1,
	{"handlers/mcp_handler.go", "MCPHandler.GetMCPVerificationEvents", "GetByMCPServer"}:                                                             1,
	{"handlers/mcp_handler.go", "MCPHandler.GetVerificationStatus", "GetVerificationStatus"}:                                                         1,
	{"handlers/mcp_handler.go", "MCPHandler.ListMCPServers", "GetCapabilitiesByServerIDs"}:                                                           1,
	{"handlers/mcp_handler.go", "MCPHandler.ListMCPServers", "GetMCPServerTagsByServerIDs"}:                                                          1,
	{"handlers/mcp_handler.go", "MCPHandler.ListMCPServers", "ListMCPServers"}:                                                                       1,
	{"handlers/mcp_handler.go", "MCPHandler.VerifyMCPCapability", "VerifyMCPCapability"}:                                                             1,
	{"handlers/mcp_handler.go", "MCPHandler.VerifyMCPServer", "GetMCPServer"}:                                                                        1,
	{"handlers/mcp_handler.go", "MCPHandler.enrichMCPServerResponse", "GetMCPServerTags"}:                                                            1,
	{"handlers/oauth_token_handler.go", "OAuthTokenHandler.processTokenRequest", "GenerateServiceToken"}:                                             1,
	{"handlers/oidc_sign_in_handler.go", "OIDCSignInHandler.CompleteSignIn", "GenerateTokenPair"}:                                                    1,
	{"handlers/onboarding_telemetry_handler.go", "OnboardingTelemetryHandler.GetBaseline", "Baseline"}:                                               1,
	{"handlers/pqc_endpoints.go", "AgentHandler.GetPQCKeyVault", "GetAgent"}:                                                                         1,
	{"handlers/pqc_endpoints.go", "AgentHandler.RegisterPQCKey", "GetAgent"}:                                                                         1,
	{"handlers/pqc_endpoints.go", "AgentHandler.RegisterPQCKey", "UpdateAgentPQCKey"}:                                                                1,
	{"handlers/pqc_endpoints.go", "AgentHandler.RotatePQCKey", "GetAgent"}:                                                                           1,
	{"handlers/pqc_endpoints.go", "AgentHandler.RotatePQCKey", "RotateAgentPQCKey"}:                                                                  1,
	{"handlers/pqc_endpoints.go", "AgentHandler.SetHybridMode", "GetAgent"}:                                                                          1,
	{"handlers/pqc_endpoints.go", "AgentHandler.SetHybridMode", "SetAgentHybridMode"}:                                                                1,
	{"handlers/public_mcp_handler.go", "PublicMCPHandler.ListMCPServersForAgent", "GetAgent"}:                                                        1,
	{"handlers/public_mcp_handler.go", "PublicMCPHandler.ListMCPServersForAgent", "ListMCPServers"}:                                                  1,
	{"handlers/public_mcp_handler.go", "PublicMCPHandler.RegisterMCPServer", "GetAgent"}:                                                             1,
	{"handlers/public_mcp_handler.go", "PublicMCPHandler.VerifyMCPAction", "GetAgent"}:                                                               1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.ChangePassword", "GetUserByEmail"}:                                        2,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.CheckRegistrationStatus", "GetRegistrationRequest"}:                       1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.ForgotPassword", "RequestPasswordReset"}:                                  1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.Login", "GetRegistrationRequestByEmail"}:                                  1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.Login", "GetUserByEmail"}:                                                 1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.RequestAccess", "GetRegistrationRequestByEmail"}:                          1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.RequestAccess", "GetUserByEmail"}:                                         1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.generateApprovedLoginResponse", "GenerateTokenPairSince"}:                 1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.generateApprovedLoginResponse", "UpdateLastLogin"}:                        1,
	{"handlers/public_registration_handler.go", "PublicRegistrationHandler.generatePasswordChangeRequiredResponse", "GenerateTokenPair"}:             1,
	{"handlers/remediation_handler.go", "RemediationHandler.GetStats", "GetStats"}:                                                                   1,
	{"handlers/remediation_handler.go", "RemediationHandler.ListRecent", "ListRecent"}:                                                               1,
	{"handlers/remediation_handler.go", "RemediationHandler.RecordFinding", "RecordFinding"}:                                                         1,
	{"handlers/remediation_handler.go", "RemediationHandler.RecordRemediation", "RecordRemediation"}:                                                 1,
	{"handlers/sdk_handler.go", "SDKHandler.DownloadSDK", "Create"}:                                                                                  1,
	{"handlers/sdk_token_handler.go", "SDKTokenHandler.GetActiveTokenCount", "GetActiveTokenCount"}:                                                  1,
	{"handlers/sdk_token_handler.go", "SDKTokenHandler.ListUserTokens", "GetUserTokens"}:                                                             1,
	{"handlers/sdk_token_handler.go", "SDKTokenHandler.RevokeAllTokens", "RevokeAllUserTokenRows"}:                                                   1,
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.RecoverRevokedToken", "CreateToken"}:                                         1,
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.RecoverRevokedToken", "GenerateTokenPair"}:                                   1,
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.RecoverRevokedToken", "GetByID"}:                                             1,
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.RecoverRevokedToken", "GetByTokenHash"}:                                      1,
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.RecoverRevokedToken", "GetTokenID"}:                                          2,
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.RecoverRevokedToken", "familyEnded"}:                                         1,
	// The last result here is a bool, whether the revocation store could answer, not an error.
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.familyEnded", "CheckFamilyRevoked"}:                          1,
	{"handlers/sdk_token_recovery_handler.go", "SDKTokenRecoveryHandler.familyEnded", "ValidateToken"}:                               1,
	{"handlers/security_handler.go", "SecurityHandler.GetAnomalies", "GetAnomalies"}:                                                 1,
	{"handlers/security_handler.go", "SecurityHandler.GetSecurityDashboard", "CountUnacknowledged"}:                                  1,
	{"handlers/security_handler.go", "SecurityHandler.GetSecurityDashboard", "GetAlerts"}:                                            1,
	{"handlers/security_handler.go", "SecurityHandler.GetSecurityDashboard", "GetAnomalies"}:                                         1,
	{"handlers/security_handler.go", "SecurityHandler.GetSecurityDashboard", "GetSecurityMetrics"}:                                   1,
	{"handlers/security_handler.go", "SecurityHandler.GetSecurityDashboard", "GetThreats"}:                                           1,
	{"handlers/security_handler.go", "SecurityHandler.GetSecurityDashboard", "ListAgents"}:                                           1,
	{"handlers/security_handler.go", "SecurityHandler.GetSecurityMetrics", "GetSecurityMetrics"}:                                     1,
	{"handlers/security_handler.go", "SecurityHandler.GetThreats", "GetThreats"}:                                                     1,
	{"handlers/security_handler.go", "SecurityHandler.GetViolations", "GetViolationsByOrganization"}:                                 1,
	{"handlers/security_handler.go", "SecurityHandler.ListSecurityAlerts", "CountUnacknowledged"}:                                    1,
	{"handlers/security_handler.go", "SecurityHandler.ListSecurityAlerts", "GetAlerts"}:                                              1,
	{"handlers/security_policy_handler.go", "SecurityPolicyHandler.CreatePolicy", "CreatePolicy"}:                                    1,
	{"handlers/security_policy_handler.go", "SecurityPolicyHandler.DeletePolicy", "DeletePolicy"}:                                    1,
	{"handlers/security_policy_handler.go", "SecurityPolicyHandler.ListPolicies", "ListPolicies"}:                                    1,
	{"handlers/security_policy_handler.go", "SecurityPolicyHandler.TogglePolicy", "DisablePolicy"}:                                   1,
	{"handlers/security_policy_handler.go", "SecurityPolicyHandler.TogglePolicy", "EnablePolicy"}:                                    1,
	{"handlers/security_policy_handler.go", "SecurityPolicyHandler.TogglePolicy", "GetPolicy"}:                                       1,
	{"handlers/security_policy_handler.go", "SecurityPolicyHandler.UpdatePolicy", "UpdatePolicy"}:                                    1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.CalculateTrustScore", "CalculateTrustScore"}:                              1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.CalculateTrustScore", "GetAgent"}:                                         1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScoreBreakdown", "CalculateTrustScore"}:                           1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScoreBreakdown", "GetAgent"}:                                      1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScoreBreakdown", "GetLatestTrustScore"}:                           1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScoreHistory", "GetAgent"}:                                        1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScoreHistory", "GetTrustScoreHistoryAuditTrail"}:                  1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScore", "CalculateTrustScore"}:                                    1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScore", "GetAgent"}:                                               1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetTrustScore", "GetLatestTrustScore"}:                                    1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetUserFeedback", "GetAgent"}:                                             1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.GetUserFeedback", "GetUserFeedbackStats"}:                                 1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.SubmitIsolationAttestation", "GetAgent"}:                                  1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.SubmitIsolationAttestation", "RecordIsolationAttestation"}:                1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.SubmitUserFeedback", "GetAgent"}:                                          1,
	{"handlers/trust_score_handler.go", "TrustScoreHandler.SubmitUserFeedback", "RecordUserFeedback"}:                                1,
	{"handlers/verification_event_handler.go", "VerificationEventHandler.DeleteVerificationEvent", "DeleteVerificationEvent"}:        1,
	{"handlers/verification_event_handler.go", "VerificationEventHandler.GetAgentVerificationEvents", "ListAgentVerificationEvents"}: 1,
	{"handlers/verification_event_handler.go", "VerificationEventHandler.GetMCPVerificationEvents", "ListMCPVerificationEvents"}:     1,
	{"handlers/verification_event_handler.go", "VerificationEventHandler.GetVerificationStats", "GetStatistics"}:                     1,
	{"handlers/verification_handler.go", "VerificationHandler.ApproveVerification", "Log"}:                                           1,
	{"handlers/verification_handler.go", "VerificationHandler.ApproveVerification", "UpdateVerificationResult"}:                      1,
	{"handlers/verification_handler.go", "VerificationHandler.CreateVerification", "Log"}:                                            1,
	{"handlers/verification_handler.go", "VerificationHandler.DenyVerification", "Log"}:                                              1,
	{"handlers/verification_handler.go", "VerificationHandler.DenyVerification", "UpdateVerificationResult"}:                         1,
	{"handlers/verification_handler.go", "VerificationHandler.GetVerificationSDK", "GetVerificationEvent"}:                           1,
	{"handlers/verification_handler.go", "VerificationHandler.GetVerification", "GetVerificationEvent"}:                              1,
	{"handlers/verification_handler.go", "VerificationHandler.ListPendingVerifications", "GetAgentsByIDs"}:                           1,
	{"handlers/verification_handler.go", "VerificationHandler.UpdateExecutionStatus", "GetByID"}:                                     1,
	{"handlers/verification_handler.go", "VerificationHandler.UpdateExecutionStatus", "UpdateExecutionStatus"}:                       1,
	{"handlers/verification_handler.go", "VerificationHandler.decideAndRecord", "CreateSecurityAlert"}:                               1,
	{"handlers/verification_handler.go", "VerificationHandler.decideAndRecord", "CreateVerificationEvent"}:                           1,
	{"handlers/verification_handler.go", "VerificationHandler.decideAndRecord", "DetectUnusualAccessPatterns"}:                       1,
	{"handlers/verification_handler.go", "VerificationHandler.decideAndRecord", "GetByID"}:                                           1,
	{"handlers/verification_handler.go", "VerificationHandler.decideAndRecord", "HasCapabilityNoAlert"}:                              1,
	{"handlers/verification_handler.go", "VerificationHandler.decideAndRecord", "LogVerification"}:                                   1,
	{"handlers/verification_handler.go", "VerificationHandler.statusRefusalAuditEntry", "GetByID"}:                                   1,
	{"handlers/verification_handler.go", "VerificationHandler.writeVerificationResponse", "GetByID"}:                                 1,
	{"handlers/verification_handler.go", "VerificationHandler.writeVerificationResponse", "UpdateVerificationResult"}:                1,
	{"handlers/webhook_handler.go", "WebhookHandler.DeleteWebhook", "GetWebhook"}:                                                    1,
	{"handlers/webhook_handler.go", "WebhookHandler.GetWebhook", "GetWebhook"}:                                                       1,
	{"handlers/webhook_handler.go", "WebhookHandler.ListWebhooks", "ListWebhooks"}:                                                   1,
	{"handlers/webhook_handler.go", "WebhookHandler.RotateWebhookSecret", "GetWebhook"}:                                              1,
	{"handlers/webhook_handler.go", "WebhookHandler.TestWebhook", "GetWebhook"}:                                                      1,
	{"handlers/webhook_handler.go", "WebhookHandler.UpdateWebhook", "GetWebhook"}:                                                    1,
}
