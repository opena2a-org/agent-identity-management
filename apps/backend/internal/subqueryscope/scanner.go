// Package subqueryscope holds the nested selects in the backend's SQL to one
// rule: each is scoped to an organization, or is listed with the reason it is
// not.
//
// One database serves many organizations, so a nested select that reads an
// organization's table with no predicate on the organization can count or
// return another organization's rows, however well the query around it is
// scoped. The package has no code the server runs. Its test scans the sources;
// it needs no database and no network.
//
// # What the scanner reads
//
//   - The Go files under apps/backend/internal and apps/backend/cmd whose names
//     do not end in _test.go, whatever their build constraints. Folders named
//     testdata, or that begin with a dot or an underscore, are left out, as the
//     go command leaves them out.
//   - Every string literal in the body of a function and in the value of a
//     package-level variable or constant, raw or interpreted. Struct tags and
//     import paths are not read. Each text is read for nested selects, whether
//     or not it is given to the database.
//   - A concatenation of constants, with constants of other packages of the
//     module, as the one text it makes. A constant is read where it is declared
//     and again in each concatenation it is part of.
//   - A concatenation with a part that is not constant, with a hole in the place
//     of that part. Its nested selects are held to the rule as far as they are
//     written there, and the place is reported as not readable as well.
//   - The .sql files of apps/backend/migrations, not those of its subfolders, in
//     the order of their names, to work out the tables that have an
//     organization_id column after the last one. It follows CREATE TABLE, ALTER
//     TABLE and DROP TABLE.
//
// # What is a nested select
//
// A SELECT or WITH in a parenthesis (which takes in EXISTS, IN and the scalar
// subquery of a select list), the body of a WITH clause, and an arm of a UNION,
// an INTERSECT or an EXCEPT, the outermost ones included. A WITH body that is a
// DELETE or an UPDATE is held to the rule for the tables of its FROM, USING and
// JOIN; the table an UPDATE or an INSERT writes to is not a table it reads.
//
// # When it passes
//
// For each organization-scoped table in its own FROM or JOIN, its own WHERE, or
// an ON that filters that table, has organization_id = X as a part that AND
// joins to the rest. X is a bind parameter ($1, or $ before a format verb) or
// the organization_id of a name that the nested select does not define itself,
// and either may carry a cast. So none of these passes: a comparison beside an
// OR or under a NOT, one with <>, IN or ANY, one in the ON of a LEFT JOIN for
// the table on its left, one with a literal, and one with the organization_id
// of another table of the same nested select. A table that is scoped in one of
// those ways is listed.
//
// # What is reported as not readable
//
// SQL text is a text that looksLikeSQL says is a statement or a piece of one.
// From the literal it is followed through assignments, struct fields, elements
// of slices and maps, parameters and results of the module's functions. These
// places are reported, each once, by the outermost expression:
//
//   - SQL text joined by + or += with a part that is not constant.
//   - SQL text given to fmt.Sprint, Sprintf, Sprintln, Append, Appendf or
//     Appendln, to Join, Replace, ReplaceAll, Repeat, Map or NewReplacer of
//     strings or bytes, or to a method Replace, ReplaceAllString or Parse, and
//     SQL text that is cut by a slice expression. A Sprintf is reported though
//     all its arguments are constant.
//   - SQL text written to a builder or another writer by Write, WriteString,
//     fmt.Fprint, Fprintf or Fprintln, but not to os.Stdout or os.Stderr.
//   - The query of a database call (Exec, Query, QueryRow, Queryx, QueryRowx,
//     MustExec, Prepare, Preparex, NamedExec, NamedQuery, PrepareNamed and their
//     Context forms, and Get and Select where a destination written with & comes
//     before the query) that is neither constant nor SQL text followed from a
//     literal. Calls are known by these names, since the drivers' packages are
//     not loaded. One on a parameter of type Ctx is the query string of a
//     request and is not reported.
//
// # What the scanner does not read
//
//   - A nested select on a table that has no organization_id column and belongs
//     to an organization through a key, as capability_violations does through
//     agent_id. It is neither flagged nor listed, so a fault like the one mended
//     in SecurityRepository.GetSecurityMetrics, whose inner select read that
//     table, would not be found here.
//   - The outermost query: a SELECT, UPDATE or DELETE that is not nested, or the
//     SELECT of an INSERT that is not nested, may have no predicate at all.
//   - Whether the value bound to the parameter is the caller's organization, and
//     whether the outer organization_id is itself scoped.
//   - Whether a reason in the list is true.
//   - SQL outside those Go files: the migrations' own queries, functions and
//     triggers, apps/backend/ext, and SQL read from a file or given by an
//     extension. The place that runs it is reported as not readable.
//   - How SQL is built by a means not named above, as a template or a package
//     outside the module. Its literals are read one by one, and nothing is
//     reported for what they make together. Nor is a text that looksLikeSQL
//     does not know for SQL reported when it is joined to another such text.
package subqueryscope

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
)

// NotReadable stands in place of a table for SQL the scanner cannot read whole.
const NotReadable = "(not readable)"

// Finding is one place that must be listed: a nested select with no predicate
// on the organization_id of a table it reads, or SQL that is not readable.
type Finding struct {
	File  string // path from the scanned root
	Line  int
	Where string // the enclosing function, type.method, variable or constant
	Table string // the table, or NotReadable
	What  string // the form of the nested select, or why the SQL is not readable
}

// Result is what a scan read and what it found.
type Result struct {
	Files, Literals, Nested int
	Findings                []Finding
}

// Scan reads the non-test Go files under the given folders of fsys, whose root
// is the root of the Go module named module, and holds the SQL in them to the
// rule for the given organization-scoped tables.
func Scan(fsys fs.FS, module string, dirs []string, tables map[string]bool) (Result, error) {
	s := &scanner{
		fsys: fsys, module: module, tables: tables,
		fset:   token.NewFileSet(),
		loaded: map[string][]*pkg{},
		info: &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{},
			Defs:  map[*ast.Ident]types.Object{},
			Uses:  map[*ast.Ident]types.Object{},
		},
		held: map[types.Object]bool{},
		sql:  map[string]bool{},

		request: map[types.Object]bool{},
	}
	var scanned []*ast.File
	for _, dir := range dirs {
		err := fs.WalkDir(fsys, dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return err
			}
			if base := d.Name(); name != dir && (base == "testdata" || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_")) {
				return fs.SkipDir
			}
			pkgs, err := s.load(name)
			for _, p := range pkgs {
				scanned = append(scanned, p.files...)
			}
			return err
		})
		if err != nil {
			return Result{}, err
		}
	}
	for s.trace() {
	}
	for _, file := range scanned {
		s.out.Files++
		s.file(file)
	}
	return s.out, nil
}

type pkg struct {
	files []*ast.File
	types *types.Package
}

type scanner struct {
	fsys   fs.FS
	module string
	tables map[string]bool
	fset   *token.FileSet
	info   *types.Info
	loaded map[string][]*pkg     // by folder
	held   map[types.Object]bool // the variables that hold SQL text
	sql    map[string]bool       // isSQL's answers
	where  string                // the declaration being read

	request map[types.Object]bool // the parameters of type fiber.Ctx
	out     Result
}

// ---------------------------------------------------------------------------
// The packages
// ---------------------------------------------------------------------------

// load parses the non-test files of a folder, whatever their build
// constraints, and resolves their names and constants.
func (s *scanner) load(dir string) ([]*pkg, error) {
	if pkgs, done := s.loaded[dir]; done {
		return pkgs, nil
	}
	s.loaded[dir] = nil
	entries, err := fs.ReadDir(s.fsys, dir)
	if err != nil {
		return nil, err
	}
	byName := map[string]*pkg{}
	var pkgs []*pkg
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		name := path.Join(dir, e.Name())
		src, err := fs.ReadFile(s.fsys, name)
		if err != nil {
			return nil, err
		}
		file, err := parser.ParseFile(s.fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		p := byName[file.Name.Name]
		if p == nil {
			p = &pkg{}
			byName[file.Name.Name] = p
			pkgs = append(pkgs, p)
		}
		p.files = append(p.files, file)
	}
	conf := types.Config{
		Importer: s,
		// Packages outside the module are not loaded, so what comes from them
		// has no type and the errors that follow say nothing.
		Error: func(error) {},
	}
	for _, p := range pkgs {
		p.types, _ = conf.Check(path.Join(s.module, dir), s.fset, p.files, s.info)
	}
	s.loaded[dir] = pkgs
	return pkgs, nil
}

// Import gives the type checker a package of the module.
func (s *scanner) Import(name string) (*types.Package, error) {
	dir, inside := strings.CutPrefix(name, s.module+"/")
	if !inside {
		return nil, fs.ErrNotExist
	}
	pkgs, err := s.load(dir)
	if err != nil {
		return nil, err
	}
	for _, p := range pkgs {
		if p.types != nil && p.types.Name() != "main" {
			return p.types, nil
		}
	}
	return nil, fs.ErrNotExist
}

// ---------------------------------------------------------------------------
// Which expressions hold SQL
// ---------------------------------------------------------------------------

// constantText returns the value of a constant string expression.
func (s *scanner) constantText(e ast.Expr) (string, bool) {
	if tv, ok := s.info.Types[e]; ok && tv.Value != nil {
		if tv.Value.Kind() == constant.String {
			return constant.StringVal(tv.Value), true
		}
		return "", false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			text, err := strconv.Unquote(x.Value)
			return text, err == nil
		}
	case *ast.ParenExpr:
		return s.constantText(x.X)
	case *ast.Ident, *ast.SelectorExpr:
		if c, ok := s.object(e).(*types.Const); ok && c.Val().Kind() == constant.String {
			return constant.StringVal(c.Val()), true
		}
	}
	return "", false
}

// object returns what a name or a selector names.
func (s *scanner) object(e ast.Expr) types.Object {
	switch x := e.(type) {
	case *ast.Ident:
		if o := s.info.Defs[x]; o != nil {
			return o
		}
		return s.info.Uses[x]
	case *ast.SelectorExpr:
		return s.info.Uses[x.Sel]
	case *ast.ParenExpr:
		return s.object(x.X)
	case *ast.StarExpr:
		return s.object(x.X)
	case *ast.UnaryExpr:
		return s.object(x.X)
	case *ast.IndexExpr:
		return s.object(x.X)
	}
	return nil
}

func (s *scanner) isSQL(text string) bool {
	is, known := s.sql[text]
	if !known {
		is = looksLikeSQL(text)
		s.sql[text] = is
	}
	return is
}

// external returns the package path and the name of a function called from a
// package, as in fmt.Sprintf.
func (s *scanner) external(call *ast.CallExpr) (pkg, name string) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	if id, ok := sel.X.(*ast.Ident); ok {
		if p, ok := s.info.Uses[id].(*types.PkgName); ok {
			return p.Imported().Path(), sel.Sel.Name
		}
	}
	return "", sel.Sel.Name
}

func (s *scanner) signature(e ast.Expr) *types.Signature {
	if tv, ok := s.info.Types[e]; ok && tv.Type != nil {
		sig, _ := tv.Type.Underlying().(*types.Signature)
		return sig
	}
	if f, ok := s.object(e).(*types.Func); ok {
		sig, _ := f.Type().(*types.Signature)
		return sig
	}
	return nil
}

// holds reports whether an expression's value holds SQL text from the source,
// as far as the scanner follows it.
func (s *scanner) holds(e ast.Expr) bool {
	if e == nil {
		return false
	}
	if text, ok := s.constantText(e); ok {
		return s.isSQL(text)
	}
	switch x := e.(type) {
	case *ast.Ident, *ast.SelectorExpr:
		return s.held[s.object(e)]
	case *ast.ParenExpr:
		return s.holds(x.X)
	case *ast.StarExpr:
		return s.holds(x.X)
	case *ast.UnaryExpr:
		return s.holds(x.X)
	case *ast.IndexExpr:
		return s.holds(x.X)
	case *ast.SliceExpr:
		return s.holds(x.X)
	case *ast.BinaryExpr:
		return x.Op == token.ADD && (s.holds(x.X) || s.holds(x.Y))
	case *ast.CompositeLit:
		if s.structOf(x) != nil {
			return false // its fields are followed each on its own
		}
		for _, elt := range x.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				elt = kv.Value
			}
			if s.holds(elt) {
				return true
			}
		}
	case *ast.CallExpr:
		if s.info.Types[x.Fun].IsType() || s.info.Types[x.Fun].IsBuiltin() || s.textCall(x) {
			return slices.ContainsFunc(x.Args, s.holds)
		}
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "String" || sel.Sel.Name == "Bytes") && s.holds(sel.X) {
			return true
		}
		if sig := s.signature(x.Fun); sig != nil && sig.Results().Len() > 0 {
			return s.held[sig.Results().At(0)]
		}
	}
	return false
}

func (s *scanner) structOf(lit *ast.CompositeLit) *types.Struct {
	t := s.info.Types[lit].Type
	if t == nil {
		return nil
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	st, _ := t.Underlying().(*types.Struct)
	return st
}

// textCall reports whether a call is one whose result holds the text given to
// it: the functions of package strings, and those of fmt that return text.
func (s *scanner) textCall(call *ast.CallExpr) bool {
	pkg, name := s.external(call)
	return pkg == "strings" || pkg == "bytes" ||
		(pkg == "fmt" && (strings.HasPrefix(name, "Sprint") || strings.HasPrefix(name, "Append")))
}

// trace follows SQL text one step further, from each expression to the
// variables, fields, parameters and results it is given to, and reports
// whether it went anywhere new.
func (s *scanner) trace() bool {
	moved := false
	give := func(to types.Object, from bool) {
		if v, ok := to.(*types.Var); ok && from && !s.held[v] {
			s.held[v] = true
			moved = true
		}
	}
	assign := func(n int, left func(int) types.Object, right []ast.Expr) {
		if len(right) == n {
			for i := range n {
				give(left(i), s.holds(right[i]))
			}
		} else if len(right) == 1 {
			if call, ok := right[0].(*ast.CallExpr); ok {
				if sig := s.signature(call.Fun); sig != nil && sig.Results().Len() == n {
					for i := range n {
						give(left(i), s.held[sig.Results().At(i)])
					}
				}
			}
		}
	}
	var visit func(root ast.Node, results *types.Tuple)
	visit = func(root ast.Node, results *types.Tuple) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				if f, ok := s.info.Defs[x.Name].(*types.Func); ok && x.Body != nil {
					visit(x.Type, nil)
					visit(x.Body, f.Type().(*types.Signature).Results())
				}
				return false
			case *ast.FuncLit:
				if sig := s.signature(x); sig != nil {
					visit(x.Type, nil)
					visit(x.Body, sig.Results())
					return false
				}
			case *ast.Field:
				if sel, ok := x.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Ctx" {
					for _, name := range x.Names {
						s.request[s.info.Defs[name]] = true
					}
				}
			case *ast.ReturnStmt:
				if results != nil {
					assign(results.Len(), func(i int) types.Object { return results.At(i) }, x.Results)
				}
			case *ast.AssignStmt:
				assign(len(x.Lhs), func(i int) types.Object { return s.object(x.Lhs[i]) }, x.Rhs)
			case *ast.ValueSpec:
				assign(len(x.Names), func(i int) types.Object { return s.info.Defs[x.Names[i]] }, x.Values)
			case *ast.RangeStmt:
				if x.Value != nil {
					give(s.object(x.Value), s.holds(x.X))
				}
			case *ast.CompositeLit:
				st := s.structOf(x)
				for i, elt := range x.Elts {
					if kv, ok := elt.(*ast.KeyValueExpr); ok {
						if key, ok := kv.Key.(*ast.Ident); ok && st != nil {
							give(s.info.Uses[key], s.holds(kv.Value))
						}
					} else if st != nil && i < st.NumFields() {
						give(st.Field(i), s.holds(elt))
					}
				}
			case *ast.CallExpr:
				if to, ok := s.writes(x); ok {
					give(s.object(to), true)
				}
				if sig := s.signature(x.Fun); sig != nil && sig.Params().Len() > 0 {
					for i, arg := range x.Args {
						give(sig.Params().At(min(i, sig.Params().Len()-1)), s.holds(arg))
					}
				}
			}
			return true
		})
	}
	for _, pkgs := range s.loaded {
		for _, p := range pkgs {
			for _, file := range p.files {
				visit(file, nil)
			}
		}
	}
	return moved
}

// ---------------------------------------------------------------------------
// The places
// ---------------------------------------------------------------------------

// file reads the declarations of a file.
func (s *scanner) file(file *ast.File) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			s.where = d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				if t := receiver(d.Recv.List[0].Type); t != "" {
					s.where = t + "." + s.where
				}
			}
			s.visit(d, false)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				v, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue // an import or a type: its strings are paths and tags
				}
				for i, value := range v.Values {
					s.where = v.Names[min(i, len(v.Names)-1)].Name
					s.visit(value, false)
				}
			}
		}
	}
}

func receiver(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return receiver(x.X)
	case *ast.IndexExpr:
		return receiver(x.X)
	case *ast.IndexListExpr:
		return receiver(x.X)
	}
	return ""
}

func (s *scanner) find(n ast.Node, table, what string) {
	p := s.fset.Position(n.Pos())
	s.out.Findings = append(s.out.Findings, Finding{p.Filename, p.Line, s.where, table, what})
}

// text holds one text to the rule.
func (s *scanner) text(n ast.Node, text string) {
	r := &ruler{tables: s.tables}
	r.text(lex(text))
	s.out.Nested += r.nested
	for _, u := range r.unscoped {
		s.find(n, u.table, u.kind)
	}
}

// visit reads the strings under a node. built is set inside an expression
// that is reported as not readable already, so that one place is reported once.
func (s *scanner) visit(root ast.Node, built bool) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			s.visit(x.Type, built) // not its tag
			return false
		case *ast.FuncLit:
			s.visit(x.Body, false)
			return false
		case *ast.AssignStmt:
			if x.Tok != token.ADD_ASSIGN || !(s.holds(x.Lhs[0]) || s.holds(x.Rhs[0])) {
				return true
			}
			if !built {
				s.find(x, NotReadable, "text added to a variable")
			}
			s.joined(x, append([]ast.Expr{x.Lhs[0]}, operands(x.Rhs[0])...), true)
			return false
		case ast.Expr:
			return s.expr(x, built)
		}
		return true
	})
}

// expr reads one expression and reports whether those in it are still to read.
func (s *scanner) expr(e ast.Expr, built bool) bool {
	if text, ok := s.constantText(e); ok {
		switch e.(type) {
		case *ast.Ident, *ast.SelectorExpr:
			return false // read where the constant is declared
		}
		s.out.Literals += literals(e)
		s.text(e, text)
		return false
	}
	switch x := e.(type) {
	case *ast.BinaryExpr:
		if x.Op != token.ADD || !s.holds(x) {
			return true
		}
		if !built {
			s.find(x, NotReadable, "joined with a part that is not constant")
		}
		s.joined(x, operands(x), true)
		return false
	case *ast.SliceExpr:
		if s.holds(x.X) && !built {
			s.find(x, NotReadable, "cut from a longer text")
		}
	case *ast.CallExpr:
		why := ""
		if _, ok := s.writes(x); ok {
			why = "written to a builder"
		} else if s.builds(x) {
			why = "built by a call"
		} else if arg := s.executed(x); arg != nil && !s.traced(arg) {
			why = "given to a database call from a source that is not followed"
		}
		if why == "" {
			return true
		}
		if !built {
			s.find(x, NotReadable, why)
		}
		s.visit(x.Fun, true)
		for _, arg := range x.Args {
			s.visit(arg, true)
		}
		return false
	}
	return true
}

// joined reads a concatenation as one text, with a hole for each part that is
// not constant, then the parts that are not.
func (s *scanner) joined(n ast.Node, parts []ast.Expr, built bool) {
	var b strings.Builder
	for _, part := range parts {
		if text, ok := s.constantText(part); ok {
			b.WriteString(text)
			s.out.Literals += literals(part)
			continue
		}
		b.WriteString(hole)
		s.visit(part, built)
	}
	s.text(n, b.String())
}

// operands returns the parts of a concatenation.
func operands(e ast.Expr) []ast.Expr {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return operands(x.X)
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			return append(operands(x.X), operands(x.Y)...)
		}
	}
	return []ast.Expr{e}
}

// literals counts the string literals of an expression.
func literals(e ast.Expr) int {
	count := 0
	ast.Inspect(e, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			count++
		}
		return true
	})
	return count
}

// writes reports whether a call writes SQL to a builder, a buffer or another
// writer, and returns that writer. What goes to the terminal is a message.
func (s *scanner) writes(call *ast.CallExpr) (to ast.Expr, ok bool) {
	pkg, name := s.external(call)
	switch {
	case (pkg == "fmt" && strings.HasPrefix(name, "Fprint")) || (pkg == "io" && name == "WriteString"):
		if len(call.Args) > 1 && !isTerminal(call.Args[0]) && slices.ContainsFunc(call.Args[1:], s.holds) {
			return call.Args[0], true
		}
	case pkg == "" && (name == "WriteString" || name == "Write"):
		if slices.ContainsFunc(call.Args, s.holds) {
			return call.Fun.(*ast.SelectorExpr).X, true
		}
	}
	return nil, false
}

func isTerminal(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "Stderr" || sel.Sel.Name == "Stdout")
}

// builds reports whether a call makes a new text out of SQL.
func (s *scanner) builds(call *ast.CallExpr) bool {
	pkg, name := s.external(call)
	switch {
	case pkg == "fmt":
		return s.textCall(call) && s.holds(call)
	case pkg == "strings" || pkg == "bytes":
		switch name {
		case "Join", "Replace", "ReplaceAll", "Repeat", "Map", "NewReplacer":
			return s.holds(call)
		}
	case pkg == "" && (name == "Replace" || name == "ReplaceAllString" || name == "Parse"):
		return slices.ContainsFunc(call.Args, s.holds)
	}
	return false
}
