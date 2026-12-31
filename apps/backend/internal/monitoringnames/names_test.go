package monitoringnames

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"
)

// The tests run in this package's directory,
// apps/backend/internal/monitoringnames.
const (
	backendDir    = "../.."
	repoDir       = "../../../.."
	monitoringDir = "infrastructure/monitoring" // from repoDir
)

const (
	promPath       = "github.com/prometheus/client_golang/prometheus"
	promautoPath   = "github.com/prometheus/client_golang/prometheus/promauto"
	collectorsPath = "github.com/prometheus/client_golang/prometheus/collectors"
)

// ---------------------------------------------------------------------------
// The names the backend registers
// ---------------------------------------------------------------------------

// kind is what a registered metric is, as far as its series names go.
type kind int

const (
	kindUnknown   kind = iota // a NewDesc or a bare Opts: what it is is decided where it is used
	kindPlain                 // a gauge or an untyped metric: one series, the name itself
	kindCounter               // one series
	kindHistogram             // name_bucket, name_sum, name_count
	kindSummary               // name, name_sum, name_count
)

// metric is one registered name, with what it is and where it is written.
type metric struct {
	name string
	kind kind
	otel bool   // an OpenTelemetry instrument, not a Prometheus client metric
	at   string // file:line, the file as a path from apps/backend
}

// unresolved is one constructor or options literal whose name the scan could
// not bring to a constant string.
type unresolved struct {
	at  string
	why string
}

// optsKinds are the options types of the Prometheus client that carry a name.
var optsKinds = map[string]kind{
	"Opts":          kindUnknown,
	"CounterOpts":   kindCounter,
	"GaugeOpts":     kindPlain,
	"UntypedOpts":   kindPlain,
	"HistogramOpts": kindHistogram,
	"SummaryOpts":   kindSummary,
}

// otelInstruments are the methods of an OpenTelemetry Meter that make an
// instrument; the first argument of each is the instrument's name.
var otelInstruments = map[string]kind{
	"Int64Counter":                   kindCounter,
	"Float64Counter":                 kindCounter,
	"Int64ObservableCounter":         kindCounter,
	"Float64ObservableCounter":       kindCounter,
	"Int64UpDownCounter":             kindPlain,
	"Float64UpDownCounter":           kindPlain,
	"Int64ObservableUpDownCounter":   kindPlain,
	"Float64ObservableUpDownCounter": kindPlain,
	"Int64Gauge":                     kindPlain,
	"Float64Gauge":                   kindPlain,
	"Int64ObservableGauge":           kindPlain,
	"Float64ObservableGauge":         kindPlain,
	"Int64Histogram":                 kindHistogram,
	"Float64Histogram":               kindHistogram,
}

// constMetricKinds are the client's functions that make a metric from a Desc,
// by what they make; kindUnknown stands for NewConstMetric, whose second
// argument says it.
var constMetricKinds = map[string]kind{
	"NewConstMetric":                         kindUnknown,
	"MustNewConstMetric":                     kindUnknown,
	"NewConstMetricWithCreatedTimestamp":     kindUnknown,
	"MustNewConstMetricWithCreatedTimestamp": kindUnknown,
	"NewConstHistogram":                      kindHistogram,
	"MustNewConstHistogram":                  kindHistogram,
	"NewConstSummary":                        kindSummary,
	"MustNewConstSummary":                    kindSummary,
}

var valueTypeKinds = map[string]kind{
	"CounterValue": kindCounter,
	"GaugeValue":   kindPlain,
	"UntypedValue": kindPlain,
}

type srcFile struct {
	path     string // a slash path from the root of the scan
	dir      string
	ast      *ast.File
	imports  map[string]string // the name a file uses for an import -> its path
	optsVars map[string]bool   // the variables and parameters the file declares as options
}

// scope is where an expression stands: its file and the functions around it,
// the outermost first. Each is an *ast.FuncDecl or an *ast.FuncLit.
type scope struct {
	file  *srcFile
	funcs []ast.Node
}

type constDecl struct {
	expr ast.Expr
	file *srcFile
}

type callSite struct {
	call *ast.CallExpr
	sc   scope
}

type scan struct {
	fset   *token.FileSet
	module string
	files  []*srcFile
	consts map[string]map[string]constDecl  // package directory -> constant -> its value
	calls  map[string]map[string][]callSite // package directory of the callee -> its name -> the calls
	// litNames is the name a function literal is assigned to, descNames the
	// name a NewDesc call is assigned to.
	litNames  map[*ast.FuncLit]string
	descNames map[*ast.CallExpr]string
	descKinds map[string]map[string]kind // package directory -> a Desc's name -> what is made from it

	metrics    []metric
	unresolved []unresolved
}

// skipDir reports whether the scan leaves a folder out: the go tool does not
// build the files in it.
func skipDir(name string) bool {
	return name == "testdata" || name == "vendor" || name == "node_modules" ||
		strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// scanSources reads the non-test Go files of fsys and returns the metric
// names they register and the names it could not resolve. module is the
// module path of the root of fsys, by which an import of one of its own
// packages is found.
func scanSources(fsys fs.FS, module string) (*scan, error) {
	s := &scan{
		fset:      token.NewFileSet(),
		module:    module,
		consts:    map[string]map[string]constDecl{},
		calls:     map[string]map[string][]callSite{},
		litNames:  map[*ast.FuncLit]string{},
		descNames: map[*ast.CallExpr]string{},
		descKinds: map[string]map[string]kind{},
	}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && skipDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		parsed, err := parser.ParseFile(s.fset, p, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		f := &srcFile{path: p, dir: path.Dir(p), ast: parsed, imports: map[string]string{}, optsVars: map[string]bool{}}
		for _, imp := range parsed.Imports {
			ipath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			name := path.Base(ipath)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			if name == "." && (ipath == promPath || ipath == promautoPath || ipath == collectorsPath) {
				s.fail(imp, "the client is imported with a dot, so the scan cannot tell its names from the file's own")
			}
			f.imports[name] = ipath
		}
		s.files = append(s.files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, f := range s.files {
		s.index(f)
	}
	for _, f := range s.files {
		s.walk(f, s.register)
	}
	sort.Slice(s.metrics, func(i, j int) bool {
		a, b := s.metrics[i], s.metrics[j]
		if a.name != b.name {
			return a.name < b.name
		}
		return a.at < b.at
	})
	return s, nil
}

func (s *scan) at(n ast.Node) string {
	p := s.fset.Position(n.Pos())
	return fmt.Sprintf("%s:%d", p.Filename, p.Line)
}

func (s *scan) fail(n ast.Node, why string) {
	s.unresolved = append(s.unresolved, unresolved{s.at(n), why})
}

// walk visits every node of a file with the scope it stands in.
func (s *scan) walk(f *srcFile, visit func(n ast.Node, sc scope)) {
	var funcs, stack []ast.Node
	isFunc := func(n ast.Node) bool {
		switch n.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return true
		}
		return false
	}
	ast.Inspect(f.ast, func(n ast.Node) bool {
		if n == nil {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if isFunc(top) {
				funcs = funcs[:len(funcs)-1]
			}
			return true
		}
		stack = append(stack, n)
		visit(n, scope{f, funcs})
		if isFunc(n) {
			funcs = append(funcs, n)
		}
		return true
	})
}

// pkgSel reports the name an expression selects from an imported package,
// and that package's path: prometheus.NewDesc gives the client's path and
// "NewDesc".
func pkgSel(e ast.Expr, f *srcFile) (ipath, name string, ok bool) {
	sel, isSel := e.(*ast.SelectorExpr)
	if !isSel {
		return "", "", false
	}
	x, isIdent := sel.X.(*ast.Ident)
	if !isIdent {
		return "", "", false
	}
	ipath, ok = f.imports[x.Name]
	return ipath, sel.Sel.Name, ok
}

// optsKind reports whether a type expression is one of the client's options
// types, a pointer to one included, and what metric it is the options of.
func optsKind(e ast.Expr, f *srcFile) (kind, bool) {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	ipath, name, ok := pkgSel(e, f)
	if !ok || ipath != promPath {
		return 0, false
	}
	k, ok := optsKinds[name]
	return k, ok
}

// optsLit reports whether a value is an options literal written with its type.
func optsLit(e ast.Expr, f *srcFile) bool {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = u.X
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok || lit.Type == nil {
		return false
	}
	_, ok = optsKind(lit.Type, f)
	return ok
}

// lastName is the name an expression ends in: x for x, and for c.x.
func lastName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	}
	return ""
}

// index is the first pass over a file: the constants of its package, every
// call by the name called, the names function literals and Descs are given,
// what is made from each Desc, and the variables that hold options.
func (s *scan) index(f *srcFile) {
	for _, decl := range f.ast.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		if s.consts[f.dir] == nil {
			s.consts[f.dir] = map[string]constDecl{}
		}
		for name, expr := range constValues(gen) {
			s.consts[f.dir][name] = constDecl{expr, f}
		}
	}
	named := func(name string, value ast.Expr) {
		switch v := value.(type) {
		case *ast.FuncLit:
			s.litNames[v] = name
		case *ast.CallExpr:
			if ipath, fn, ok := pkgSel(v.Fun, f); ok && ipath == promPath && fn == "NewDesc" {
				s.descNames[v] = name
			}
		}
		if optsLit(value, f) {
			f.optsVars[name] = true
		}
	}
	s.walk(f, func(n ast.Node, sc scope) {
		switch n := n.(type) {
		case *ast.ValueSpec:
			for i, name := range n.Names {
				if i < len(n.Values) {
					named(name.Name, n.Values[i])
				}
				if n.Type != nil {
					if _, ok := optsKind(n.Type, f); ok {
						f.optsVars[name.Name] = true
					}
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				if i < len(n.Rhs) && len(n.Lhs) == len(n.Rhs) && lastName(lhs) != "" {
					named(lastName(lhs), n.Rhs[i])
				}
			}
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok {
				named(key.Name, n.Value)
			}
		case *ast.Field:
			if _, ok := optsKind(n.Type, f); ok {
				for _, name := range n.Names {
					f.optsVars[name.Name] = true
				}
			}
		case *ast.CallExpr:
			sc.funcs = slices.Clone(sc.funcs)
			dir, name := f.dir, ""
			switch fun := n.Fun.(type) {
			case *ast.Ident:
				name = fun.Name
			case *ast.SelectorExpr:
				name = fun.Sel.Name
				if ipath, _, ok := pkgSel(fun, f); ok {
					if ipath == promPath {
						s.indexConstMetric(f, name, n)
					}
					rel, own := strings.CutPrefix(ipath, s.module)
					if !own {
						return
					}
					dir = strings.TrimPrefix(rel, "/")
					if dir == "" {
						dir = "."
					}
				}
			}
			if name == "" {
				return
			}
			if s.calls[dir] == nil {
				s.calls[dir] = map[string][]callSite{}
			}
			s.calls[dir][name] = append(s.calls[dir][name], callSite{n, sc})
		}
	})
}

// indexConstMetric notes what a call of the client makes from a Desc. A Desc
// made into two different things is left unknown.
func (s *scan) indexConstMetric(f *srcFile, fn string, call *ast.CallExpr) {
	k, ok := constMetricKinds[fn]
	if !ok || len(call.Args) == 0 {
		return
	}
	desc := lastName(call.Args[0])
	if desc == "" {
		return
	}
	if k == kindUnknown && len(call.Args) > 1 {
		if ipath, vt, ok := pkgSel(call.Args[1], f); ok && ipath == promPath {
			k = valueTypeKinds[vt]
		}
	}
	if s.descKinds[f.dir] == nil {
		s.descKinds[f.dir] = map[string]kind{}
	}
	if old, seen := s.descKinds[f.dir][desc]; seen && old != k {
		k = kindUnknown
	}
	s.descKinds[f.dir][desc] = k
}

// constValues gives the value expression of each constant of a declaration.
// A constant written without a value repeats the one before it.
func constValues(gen *ast.GenDecl) map[string]ast.Expr {
	out := map[string]ast.Expr{}
	var last []ast.Expr
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		values := vs.Values
		if len(values) == 0 {
			values = last
		}
		last = values
		for i, name := range vs.Names {
			if i < len(values) {
				out[name.Name] = values[i]
			}
		}
	}
	return out
}

// register is the second pass: it takes the name of every options literal,
// every NewDesc and every OpenTelemetry instrument, and lists what it cannot
// read.
//
// A constructor of the client (NewCounterVec, promauto's and a factory's
// alike) takes its name from an options value, and an options value begins as
// a literal, or as a declaration without one whose fields are assigned later.
// The scan reads every literal wherever it stands and fails for the
// declaration and for the assignment, so a constructor handed a variable, a
// struct field or a helper's parameter is covered where that value is
// written.
func (s *scan) register(n ast.Node, sc scope) {
	f := sc.file
	switch n := n.(type) {
	case *ast.CompositeLit:
		if n.Type == nil {
			return
		}
		if k, ok := optsKind(n.Type, f); ok {
			if _, pointer := n.Type.(*ast.StarExpr); !pointer {
				s.optsLiteral(n, k, sc)
			}
			return
		}
		// A list or a map of options: each element may be written without its type.
		var elem ast.Expr
		switch t := n.Type.(type) {
		case *ast.ArrayType:
			elem = t.Elt
		case *ast.MapType:
			elem = t.Value
		}
		if elem == nil {
			return
		}
		if k, ok := optsKind(elem, f); ok {
			for _, e := range n.Elts {
				if kv, isKV := e.(*ast.KeyValueExpr); isKV {
					e = kv.Value
				}
				if lit, isLit := e.(*ast.CompositeLit); isLit && lit.Type == nil {
					s.optsLiteral(lit, k, sc)
				}
			}
		}
	case *ast.ValueSpec:
		if n.Type == nil || len(n.Values) > 0 {
			return
		}
		if _, isPointer := n.Type.(*ast.StarExpr); isPointer {
			return
		}
		if _, ok := optsKind(n.Type, f); ok {
			s.fail(n, "options declared without a literal: write the name in a literal so the scan can read it")
		}
	case *ast.AssignStmt:
		for _, lhs := range n.Lhs {
			sel, ok := lhs.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			x, ok := sel.X.(*ast.Ident)
			if !ok || !f.optsVars[x.Name] {
				continue
			}
			switch sel.Sel.Name {
			case "Name", "Namespace", "Subsystem":
				s.fail(n, fmt.Sprintf("%s.%s is set by assignment: write it in the options literal so the scan can read it", x.Name, sel.Sel.Name))
			}
		}
	case *ast.CallExpr:
		if fun, ok := n.Fun.(*ast.Ident); ok && fun.Name == "new" && len(n.Args) == 1 {
			if _, ok := optsKind(n.Args[0], f); ok {
				s.fail(n, "options made with new: write the name in a literal so the scan can read it")
			}
			return
		}
		sel, ok := n.Fun.(*ast.SelectorExpr)
		if !ok {
			return
		}
		ipath, fn, isPkg := pkgSel(sel, f)
		switch {
		case isPkg && ipath == promPath && fn == "NewDesc":
			if len(n.Args) == 0 {
				s.fail(n, "NewDesc with no name")
				return
			}
			k := kindUnknown
			if name, ok := s.descNames[n]; ok {
				k = s.descKinds[f.dir][name]
			}
			names, problems := s.eval(n.Args[0], sc, 0)
			s.add(n, k, false, names, problems)
		case isPkg && (ipath == promPath || ipath == collectorsPath) && strings.HasPrefix(fn, "New") && strings.HasSuffix(fn, "Collector"):
			s.fail(n, fn+" registers names of its own that the scan does not hold: teach the scan the names it makes")
		case !isPkg || !strings.HasPrefix(ipath, "go.opentelemetry.io/otel"):
			// A method of a Meter. metric.Int64Counter(x), on the package, is
			// a conversion to the instrument's type and makes nothing.
			k, ok := otelInstruments[sel.Sel.Name]
			if !ok {
				return
			}
			if len(n.Args) == 0 {
				s.fail(n, sel.Sel.Name+" with no name")
				return
			}
			names, problems := s.eval(n.Args[0], sc, 0)
			for i := range names {
				names[i] = otelSeriesName(names[i])
			}
			s.add(n, k, true, names, problems)
		}
	}
}

func (s *scan) add(n ast.Node, k kind, otel bool, names []string, problems []unresolved) {
	if len(problems) > 0 {
		s.unresolved = append(s.unresolved, problems...)
		return
	}
	for _, name := range names {
		if name == "" {
			s.fail(n, "the name is empty")
			continue
		}
		s.metrics = append(s.metrics, metric{name: name, kind: k, otel: otel, at: s.at(n)})
	}
}

// optsLiteral registers the name of one options literal.
func (s *scan) optsLiteral(lit *ast.CompositeLit, k kind, sc scope) {
	// Namespace, Subsystem and Name are the first three fields of Opts and of
	// the options of a histogram and of a summary, in that order.
	order := []string{"Namespace", "Subsystem", "Name"}
	fields := map[string]ast.Expr{}
	for i, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok {
				fields[key.Name] = kv.Value
			}
		} else if i < len(order) {
			fields[order[i]] = e
		}
	}
	if fields["Name"] == nil {
		s.fail(lit, "an options literal with no Name: write the name in the literal so the scan can read it")
		return
	}
	parts := make([][]string, len(order))
	var problems []unresolved
	for i, field := range order {
		if fields[field] == nil {
			parts[i] = []string{""}
			continue
		}
		values, p := s.eval(fields[field], sc, 0)
		parts[i], problems = values, append(problems, p...)
	}
	var names []string
	if len(problems) == 0 {
		for _, ns := range parts[0] {
			for _, sub := range parts[1] {
				for _, name := range parts[2] {
					names = append(names, fqName(ns, sub, name))
				}
			}
		}
	}
	s.add(lit, k, false, names, problems)
}

// fqName joins a namespace, a subsystem and a name as the client's
// BuildFQName does: the parts that are not empty, with an underscore between
// them, and nothing at all when the name is empty.
func fqName(namespace, subsystem, name string) string {
	if name == "" {
		return ""
	}
	var parts []string
	for _, p := range []string{namespace, subsystem, name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "_")
}

var notSeriesChar = regexp.MustCompile(`[^a-zA-Z0-9_:]`)

// otelSeriesName is the name an OpenTelemetry instrument has as a Prometheus
// series: each character a series name may not hold becomes an underscore.
// The translation may also add the unit (fga.latency_ms with the unit ms as
// fga_latency_ms_milliseconds); whether it does is a setting of the collector,
// which no file in the tree holds, so the unit is not added here, and a query
// on such a name fails until this rule says how the tree's collector is set.
func otelSeriesName(name string) string {
	return notSeriesChar.ReplaceAllString(name, "_")
}

const maxDepth = 8

// eval brings an expression to the constant strings it can be: one, or one
// for each call when it is a helper's parameter. What it cannot read is
// returned as a problem at the place that could not be read.
func (s *scan) eval(e ast.Expr, sc scope, depth int) ([]string, []unresolved) {
	problem := func(why string) ([]string, []unresolved) {
		return nil, []unresolved{{s.at(e), why}}
	}
	if depth > maxDepth {
		return problem("the name passes through too many helpers for the scan to follow")
	}
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return problem("the name is not a string")
		}
		v, err := strconv.Unquote(e.Value)
		if err != nil {
			return problem("the name is not a string the scan can read")
		}
		return []string{v}, nil
	case *ast.ParenExpr:
		return s.eval(e.X, sc, depth)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return problem("the name is built with an operator other than +")
		}
		left, lp := s.eval(e.X, sc, depth)
		right, rp := s.eval(e.Y, sc, depth)
		if problems := append(lp, rp...); len(problems) > 0 {
			return nil, problems
		}
		var out []string
		for _, l := range left {
			for _, r := range right {
				out = append(out, l+r)
			}
		}
		return out, nil
	case *ast.CallExpr:
		if ipath, fn, ok := pkgSel(e.Fun, sc.file); !ok || ipath != promPath || fn != "BuildFQName" || len(e.Args) != 3 {
			return problem("the name is the result of a call, made at run time")
		}
		var parts [3][]string
		var problems []unresolved
		for i, arg := range e.Args {
			values, p := s.eval(arg, sc, depth)
			parts[i], problems = values, append(problems, p...)
		}
		if len(problems) > 0 {
			return nil, problems
		}
		var out []string
		for _, ns := range parts[0] {
			for _, sub := range parts[1] {
				for _, name := range parts[2] {
					out = append(out, fqName(ns, sub, name))
				}
			}
		}
		return out, nil
	case *ast.SelectorExpr:
		ipath, name, ok := pkgSel(e, sc.file)
		if !ok {
			return problem("the name is a field, read at run time")
		}
		rel, own := strings.CutPrefix(ipath, s.module)
		if !own {
			return problem(fmt.Sprintf("the name is %s of %s, a package the scan does not read", name, ipath))
		}
		dir := strings.TrimPrefix(rel, "/")
		if dir == "" {
			dir = "."
		}
		c, ok := s.consts[dir][name]
		if !ok {
			return problem(fmt.Sprintf("%s of %s is not a constant", name, ipath))
		}
		return s.eval(c.expr, scope{file: c.file}, depth+1)
	case *ast.Ident:
		return s.evalIdent(e, sc, depth)
	}
	return problem("the name is not a constant string")
}

// evalIdent brings a bare name to its values: a constant of the function or of
// the package, or a parameter of a function around it.
func (s *scan) evalIdent(id *ast.Ident, sc scope, depth int) ([]string, []unresolved) {
	problem := func(why string) ([]string, []unresolved) {
		return nil, []unresolved{{s.at(id), why}}
	}
	for i := len(sc.funcs) - 1; i >= 0; i-- {
		var body *ast.BlockStmt
		var ftype *ast.FuncType
		switch fn := sc.funcs[i].(type) {
		case *ast.FuncDecl:
			body, ftype = fn.Body, fn.Type
		case *ast.FuncLit:
			body, ftype = fn.Body, fn.Type
		}
		value, isConst, isVar := localDecl(body, id.Name)
		if isConst {
			return s.eval(value, scope{sc.file, sc.funcs[:i+1]}, depth+1)
		}
		if isVar {
			return problem(id.Name + " is a variable, not a constant")
		}
		if idx := paramIndex(ftype, id.Name); idx >= 0 {
			return s.evalParam(id, sc.funcs[i], idx, sc.file, depth)
		}
	}
	if c, ok := s.consts[sc.file.dir][id.Name]; ok {
		return s.eval(c.expr, scope{file: c.file}, depth+1)
	}
	return problem(id.Name + " is not a constant")
}

// evalParam reads a helper's parameter at every call of the helper the scan
// finds: a call by the bare name or as a method in the helper's own package,
// and a call through an import of that package.
func (s *scan) evalParam(id *ast.Ident, fn ast.Node, idx int, f *srcFile, depth int) ([]string, []unresolved) {
	problem := func(why string) ([]string, []unresolved) {
		return nil, []unresolved{{s.at(id), why}}
	}
	name := ""
	switch fn := fn.(type) {
	case *ast.FuncDecl:
		name = fn.Name.Name
	case *ast.FuncLit:
		name = s.litNames[fn]
	}
	if name == "" {
		return problem(id.Name + " is a parameter of a function literal the scan cannot find the calls of")
	}
	sites := s.calls[f.dir][name]
	if len(sites) == 0 {
		return problem(fmt.Sprintf("%s is a parameter of %s, which nothing the scan reads calls", id.Name, name))
	}
	var out []string
	var problems []unresolved
	for _, site := range sites {
		if idx >= len(site.call.Args) || site.call.Ellipsis.IsValid() {
			problems = append(problems, unresolved{s.at(site.call), fmt.Sprintf("the call of %s does not write the argument %s takes", name, id.Name)})
			continue
		}
		values, p := s.eval(site.call.Args[idx], site.sc, depth+1)
		out, problems = append(out, values...), append(problems, p...)
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return out, nil
}

// localDecl looks in a function's body, the function literals inside it left
// out, for a declaration of a name: a constant with its value, or a variable.
func localDecl(body *ast.BlockStmt, name string) (value ast.Expr, isConst, isVar bool) {
	if body == nil {
		return nil, false, false
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.GenDecl:
			if n.Tok == token.CONST {
				if v, ok := constValues(n)[name]; ok {
					value, isConst = v, true
				}
				return false
			}
			for _, spec := range n.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for _, id := range vs.Names {
						isVar = isVar || id.Name == name
					}
				}
			}
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				for _, lhs := range n.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name == name {
						isVar = true
					}
				}
			}
		case *ast.RangeStmt:
			if n.Tok == token.DEFINE {
				for _, e := range []ast.Expr{n.Key, n.Value} {
					if id, ok := e.(*ast.Ident); ok && id.Name == name {
						isVar = true
					}
				}
			}
		}
		return true
	})
	return value, isConst, isVar
}

// paramIndex is the place of a name among a function's parameters, -1 when it
// is not one.
func paramIndex(ftype *ast.FuncType, name string) int {
	if ftype == nil || ftype.Params == nil {
		return -1
	}
	i := 0
	for _, field := range ftype.Params.List {
		if len(field.Names) == 0 {
			i++
			continue
		}
		for _, id := range field.Names {
			if id.Name == name {
				return i
			}
			i++
		}
	}
	return -1
}

// ---------------------------------------------------------------------------
// The names the monitoring files query
// ---------------------------------------------------------------------------

// queried is one metric name in one query expression of one file.
type queried struct {
	file string // a path from the root of the repository
	name string
	expr string
}

// monitoring is what the files under infrastructure/monitoring hold.
type monitoring struct {
	files    []string        // every file read
	queried  []queried       // every metric name of every query expression
	recorded map[string]bool // the names recording rules in those files make
	logQL    int             // targets left out because they ask the log store
}

// noQueries are the kinds of file under infrastructure/monitoring that hold no
// query expression the test reads. A file of any other kind that is not JSON
// or YAML fails the test, so a new kind is never left out without a word.
var noQueries = []string{".md", ".txt"}

func readMonitoring(fsys fs.FS, root string) (*monitoring, error) {
	m := &monitoring{recorded: map[string]bool{}}
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		var docs []any
		switch ext := strings.ToLower(path.Ext(p)); {
		case ext == ".json":
			text, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			var doc any
			if err := json.Unmarshal(text, &doc); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			docs = append(docs, doc)
		case ext == ".yml" || ext == ".yaml" || ext == ".rules":
			file, err := fsys.Open(p)
			if err != nil {
				return err
			}
			defer file.Close()
			dec := yaml.NewDecoder(file)
			for {
				var doc any
				if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					return fmt.Errorf("%s: %w", p, err)
				}
				docs = append(docs, doc)
			}
		case slices.Contains(noQueries, ext):
			return nil
		default:
			return fmt.Errorf("%s: a kind of file the test does not read; give it a reader, or list its ending in noQueries if it holds no query", p)
		}
		m.files = append(m.files, p)
		for _, doc := range docs {
			m.exprs(p, doc, false, nil)
		}
		return nil
	})
	return m, err
}

var loki = regexp.MustCompile(`(?i)loki`)

// asksLogStore reports whether a datasource, a name or an object, is Loki.
func asksLogStore(ds any) bool {
	if ds == nil {
		return false
	}
	text, err := json.Marshal(ds)
	return err == nil && loki.Match(text)
}

// exprs takes the metric names of every expr under a parsed document, and
// the name of every record beside one. A dashboard target whose datasource is
// Loki, or that stands in a panel of the type logs, holds a log query and is
// left out and counted.
func (m *monitoring) exprs(file string, doc any, inLogs bool, panelDS any) {
	switch doc := doc.(type) {
	case []any:
		for _, d := range doc {
			m.exprs(file, d, inLogs, panelDS)
		}
	case map[any]any:
		byName := map[string]any{}
		for k, v := range doc {
			byName[fmt.Sprint(k)] = v
		}
		m.exprs(file, byName, inLogs, panelDS)
	case map[string]any:
		_, isPanel := doc["targets"].([]any)
		logs := inLogs || (isPanel && doc["type"] == "logs")
		ds := panelDS
		if own, ok := doc["datasource"]; ok && isPanel {
			ds = own
		}
		if expr, ok := doc["expr"].(string); ok {
			own := ds
			if d, ok := doc["datasource"]; ok {
				own = d
			}
			if logs || asksLogStore(own) {
				m.logQL++
			} else {
				for _, name := range promQLNames(expr) {
					m.queried = append(m.queried, queried{file, name, expr})
				}
				if record, ok := doc["record"].(string); ok {
					m.recorded[record] = true
				}
			}
		}
		keys := make([]string, 0, len(doc))
		for k := range doc {
			if k != "expr" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			m.exprs(file, doc[k], logs, ds)
		}
	}
}

var (
	promComment    = regexp.MustCompile(`#[^\n]*`)
	promMatchers   = regexp.MustCompile(`\{[^{}]*\}`)
	promNameLabel  = regexp.MustCompile("__name__\\s*=\\s*[\"'`]([a-zA-Z_:][a-zA-Z0-9_:]*)[\"'`]")
	promString     = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)*\"|'(?:[^'\\\\]|\\\\.)*'|`[^`]*`")
	promRange      = regexp.MustCompile(`\[[^\]]*\]`)
	promVariable   = regexp.MustCompile(`\$\{[^}]*\}|\$[a-zA-Z_][a-zA-Z0-9_]*`)
	promLabelList  = regexp.MustCompile(`\b(by|without|on|ignoring|group_left|group_right)\s*\([^()]*\)`)
	promOffset     = regexp.MustCompile(`\boffset\s+-?[0-9a-zA-Z.]+`)
	promAtModifier = regexp.MustCompile(`@\s*(?:start\s*\(\s*\)|end\s*\(\s*\)|[0-9.]+)`)
)

// promKeywords are the words of a query that are neither a metric nor a
// function.
var promKeywords = []string{
	"by", "without", "on", "ignoring", "group_left", "group_right", "bool", "offset",
	"and", "or", "unless", "atan2", "start", "end", "inf", "nan",
}

// promQLNames gives the metric names a query expression selects, each once,
// in the order they stand. Comments, label matchers, strings, ranges,
// dashboard variables, the label lists of by, without, on, ignoring,
// group_left and group_right, and the offset and @ modifiers are taken out
// first; a matcher on __name__ names its value. Of the words left, one
// followed by an opening bracket is a function or an aggregation, a keyword
// is a keyword, and every other is a metric name.
func promQLNames(expr string) []string {
	var names []string
	add := func(name string) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	s := promComment.ReplaceAllString(expr, " ")
	s = promMatchers.ReplaceAllStringFunc(s, func(matchers string) string {
		if m := promNameLabel.FindStringSubmatch(matchers); m != nil {
			add(m[1])
		}
		return " "
	})
	s = promString.ReplaceAllString(s, " ")
	s = promRange.ReplaceAllString(s, " ")
	s = promVariable.ReplaceAllString(s, " ")
	s = promLabelList.ReplaceAllString(s, " ")
	s = promOffset.ReplaceAllString(s, " ")
	s = promAtModifier.ReplaceAllString(s, " ")

	letter := func(c byte) bool {
		return c == '_' || c == ':' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case digit(c) || (c == '.' && i+1 < len(s) && digit(s[i+1])):
			// A number or a duration: 0.95, 1e3, 0x1f, 5m, 1h30m.
			for i < len(s) && (digit(s[i]) || letter(s[i]) || s[i] == '.') {
				i++
			}
		case letter(c):
			start := i
			for i < len(s) && (letter(s[i]) || digit(s[i])) {
				i++
			}
			word := s[start:i]
			j := i
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
				j++
			}
			if j < len(s) && s[j] == '(' {
				continue
			}
			if slices.Contains(promKeywords, strings.ToLower(word)) {
				continue
			}
			add(word)
		default:
			i++
		}
	}
	return names
}

// ---------------------------------------------------------------------------
// The comparison
// ---------------------------------------------------------------------------

// held reports whether a queried name is a series of a registered metric.
//
// The rule for the suffixes the exposition adds. A queried name is held when
// it is a registered name as written. It is also held when it is a registered
// name with a suffix that the exposition adds to a metric of that kind:
//
//   - _bucket, _sum, _count on a histogram;
//   - _sum, _count on a summary;
//   - _bucket, _sum, _count on a metric whose kind the source does not say
//     where it is named (a NewDesc no constant metric is made from in its
//     package, a bare Opts);
//   - _total on a counter that is an OpenTelemetry instrument: the translation
//     to Prometheus names a counter's series with _total. The Prometheus
//     client adds no _total in the text format the backend serves
//     (PrometheusHandler encodes expfmt.TypeTextPlain), so a client counter is
//     held by its registered name only.
//
// No other suffix is taken off, and none is taken off a gauge.
func held(name string, registered map[string][]metric) bool {
	if len(registered[name]) > 0 {
		return true
	}
	for _, suffix := range []string{"_bucket", "_sum", "_count", "_total"} {
		base, ok := strings.CutSuffix(name, suffix)
		if !ok {
			continue
		}
		for _, m := range registered[base] {
			switch {
			case suffix == "_total":
				if m.otel && m.kind == kindCounter {
					return true
				}
			case m.kind == kindHistogram || m.kind == kindUnknown:
				return true
			case m.kind == kindSummary && suffix != "_bucket":
				return true
			}
		}
	}
	return false
}

func byName(metrics []metric) map[string][]metric {
	out := map[string][]metric{}
	for _, m := range metrics {
		out[m.name] = append(out[m.name], m)
	}
	return out
}

// compare holds the queried names to the registered ones and to the two
// lists, and returns one line for each fault: a queried name that is neither
// registered, nor made by a recording rule of the monitoring files, nor
// listed; and a listed entry that is no longer needed.
func compare(qs []queried, registered map[string][]metric, recorded map[string]bool, gaps []gap, foreigns []foreign) []string {
	var faults []string
	seen := map[string]bool{}
	fault := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		if !seen[line] {
			seen[line] = true
			faults = append(faults, line)
		}
	}
	isForeign := func(name string) bool {
		return slices.ContainsFunc(foreigns, func(f foreign) bool { return f.name == name })
	}
	ours := func(name string) bool { return held(name, registered) || recorded[name] }

	for _, q := range qs {
		if ours(q.name) || isForeign(q.name) {
			continue
		}
		if slices.ContainsFunc(gaps, func(g gap) bool { return g.file == q.file && g.name == q.name }) {
			continue
		}
		fault("%s queries %s (in %s), which no backend source registers: mend the query, or list the name in gaps.go with its reason", q.file, q.name, q.expr)
	}
	for _, g := range gaps {
		used := slices.ContainsFunc(qs, func(q queried) bool { return q.file == g.file && q.name == g.name })
		switch {
		case !used:
			fault("knownGaps lists %s for %s, which no longer queries it: delete the entry", g.name, g.file)
		case ours(g.name):
			fault("knownGaps lists %s for %s, and the name is registered now: delete the entry", g.name, g.file)
		case isForeign(g.name):
			fault("knownGaps lists %s for %s, and notTheBackends lists it too: keep one", g.name, g.file)
		}
	}
	for _, f := range foreigns {
		used := slices.ContainsFunc(qs, func(q queried) bool { return q.name == f.name })
		switch {
		case !used:
			fault("notTheBackends lists %s, which no query uses: delete the entry", f.name)
		case ours(f.name):
			fault("notTheBackends lists %s, and the backend registers it: delete the entry", f.name)
		}
	}
	return faults
}

// ---------------------------------------------------------------------------
// The tests
// ---------------------------------------------------------------------------

// modulePath reads the module path from go.mod.
func modulePath(t *testing.T) string {
	t.Helper()
	text, err := os.ReadFile(backendDir + "/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(text), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	t.Fatal("go.mod names no module")
	return ""
}

func scanBackend(t *testing.T) *scan {
	t.Helper()
	s, err := scanSources(os.DirFS(backendDir), modulePath(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readRepoMonitoring(t *testing.T) *monitoring {
	t.Helper()
	m, err := readMonitoring(os.DirFS(repoDir), monitoringDir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Every metric name a file under infrastructure/monitoring queries is one the
// backend registers, or is listed in gaps.go; and every entry there is needed.
func TestQueriedNamesAreRegistered(t *testing.T) {
	s := scanBackend(t)
	m := readRepoMonitoring(t)

	for _, u := range s.unresolved {
		t.Errorf("%s: the scan cannot read this metric's name: %s", u.at, u.why)
	}
	for _, g := range knownGaps {
		if strings.TrimSpace(g.why) == "" {
			t.Errorf("knownGaps lists %s without a reason", g.name)
		}
	}
	for _, f := range notTheBackends {
		if strings.TrimSpace(f.why) == "" {
			t.Errorf("notTheBackends lists %s without a reason", f.name)
		}
	}
	for _, fault := range compare(m.queried, byName(s.metrics), m.recorded, knownGaps, notTheBackends) {
		t.Error(fault)
	}

	names := map[string]bool{}
	for _, q := range m.queried {
		names[q.name] = true
	}
	t.Logf("%d registered names in %d Go files; %d queried names in %d monitoring files, %d log queries left out; %d known gaps, %d names not the backend's",
		len(byName(s.metrics)), len(s.files), len(names), len(m.files), m.logQL, len(knownGaps), len(notTheBackends))
}

// The check bites: a queried name nobody registers is reported, and the scan
// and the reader each found something to compare.
func TestCheckBites(t *testing.T) {
	s := scanBackend(t)
	m := readRepoMonitoring(t)
	if len(s.metrics) == 0 {
		t.Fatal("the scan found no registered metric name under apps/backend")
	}
	if len(m.queried) == 0 {
		t.Fatal("the reader found no queried metric name under infrastructure/monitoring")
	}
	registered := byName(s.metrics)
	for _, want := range []string{"aim_http_requests_total", "aim_record_append_lock_wait_seconds", "aim_siem_events_sent_total", "fga_decisions"} {
		if len(registered[want]) == 0 {
			t.Errorf("the scan did not find %s, which the backend registers", want)
		}
	}

	const madeUp = "aim_made_up_for_the_test_total"
	const file = "infrastructure/monitoring/made-up.json"
	withMadeUp := append(slices.Clone(m.queried), queried{file, madeUp, "rate(" + madeUp + "[5m])"})
	faults := compare(withMadeUp, registered, m.recorded, knownGaps, notTheBackends)
	reported := slices.ContainsFunc(faults, func(f string) bool {
		return strings.Contains(f, file+" queries "+madeUp)
	})
	if !reported {
		t.Errorf("a queried name nobody registers is not reported; the faults were %q", faults)
	}

	// A registered name is not reported, with the suffix its kind has or without.
	for _, name := range []string{"aim_http_requests_total", "aim_http_request_duration_seconds_bucket"} {
		faults := compare([]queried{{file, name, name}}, registered, nil, nil, nil)
		if len(faults) != 0 {
			t.Errorf("%s is registered and is reported: %q", name, faults)
		}
	}

	// A list entry that is no longer needed is reported.
	stale := compare(nil, registered, nil, []gap{{file, madeUp, "x"}}, []foreign{{"up", "x"}})
	if len(stale) != 2 {
		t.Errorf("a gap nothing queries and a foreign name nothing queries should each be reported, got %q", stale)
	}
	listedAndRegistered := compare([]queried{{file, "aim_http_requests_total", "x"}}, registered, nil,
		[]gap{{file, "aim_http_requests_total", "x"}}, nil)
	if len(listedAndRegistered) != 1 {
		t.Errorf("a gap whose name is registered should be reported, got %q", listedAndRegistered)
	}
}

const sampleModule = "example.test/app"

// The scan on samples of each place a name can stand.
func TestScanOnSamples(t *testing.T) {
	const metricsFile = `package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"example.test/app/names"
)

const ns = "app"

const (
	first = "first_" + suffix
	suffix = "seconds"
)

var packageVar = promauto.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Subsystem: "http", Name: "requests_total"}, nil)

var factory = promauto.With(nil)

var fromFactory = factory.NewHistogram(prometheus.HistogramOpts{Name: first})

type holder struct {
	field prometheus.Gauge
	desc  *prometheus.Desc
}

func build() *holder {
	const local = "in_body"
	opts := prometheus.SummaryOpts{Name: names.Shared}
	return &holder{
		field: prometheus.NewGauge(prometheus.GaugeOpts{Name: local}),
		desc:  prometheus.NewDesc(prometheus.BuildFQName(ns, "", "from_desc"), "help", nil, nil),
	}
}

func counter(name, help string) prometheus.Counter {
	return prometheus.NewCounter(prometheus.CounterOpts{Namespace: ns, Name: name, Help: help})
}

var (
	one = counter("helper_one_total", "help")
	two = counter("helper_" + "two_total", "help")
)

var listed = []prometheus.GaugeOpts{{Name: "listed_a"}, {Name: "listed_b"}}

var unkeyed = prometheus.UntypedOpts{"n", "s", "unkeyed", "help", nil}

var histDesc = prometheus.NewDesc("const_hist", "help", nil, nil)
var countDesc = prometheus.NewDesc("const_count_total", "help", nil, nil)

func collect(h *holder) {
	prometheus.MustNewConstHistogram(histDesc, 1, 2, nil)
	prometheus.MustNewConstMetric(countDesc, prometheus.CounterValue, 1)
	prometheus.MustNewConstMetric(h.desc, prometheus.GaugeValue, 1)
}

func instruments(m metric.Meter) {
	otel.Meter("x").Int64Counter("otel.requests")
	m.Float64Histogram("otel.latency_ms", metric.WithUnit("ms"))
	var asType = metric.Int64Counter(nil)
	_ = asType
}
`
	const namesFile = `package names

const Shared = "shared_seconds"
`
	const callerFile = `package other

import "example.test/app/metrics"

var three = metrics.Counter("not_the_helper", "the helper is not exported, so this call is of another function")
`
	const brokenFile = `package broken

import (
	"os"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"go.opentelemetry.io/otel/metric"
)

var fromEnv = prometheus.NewCounter(prometheus.CounterOpts{Name: os.Getenv("NAME")})

var fromVar = prometheus.NewDesc(variable, "help", nil, nil)

var variable = "a_variable"

var later prometheus.GaugeOpts

func set(m metric.Meter, name string) {
	later.Name = "set_later"
	local := "local"
	m.Int64Gauge(local)
	m.Int64Gauge(name)
	prometheus.NewGauge(prometheus.GaugeOpts{Help: "no name"})
	collectors.NewGoCollector()
}
`
	const testFile = `package metrics

import "github.com/prometheus/client_golang/prometheus"

var inTest = prometheus.NewCounter(prometheus.CounterOpts{Name: "in_a_test_file"})
`
	fsys := fstest.MapFS{
		"metrics/metrics.go":       {Data: []byte(metricsFile)},
		"metrics/metrics_test.go":  {Data: []byte(testFile)},
		"metrics/testdata/data.go": {Data: []byte(testFile)},
		"names/names.go":           {Data: []byte(namesFile)},
		"other/caller.go":          {Data: []byte(callerFile)},
		"broken/broken.go":         {Data: []byte(brokenFile)},
	}
	s, err := scanSources(fsys, sampleModule)
	if err != nil {
		t.Fatal(err)
	}

	kinds := map[kind]string{kindUnknown: "unknown", kindPlain: "plain", kindCounter: "counter", kindHistogram: "histogram", kindSummary: "summary"}
	var got []string
	for _, m := range s.metrics {
		line := m.name + " " + kinds[m.kind]
		if m.otel {
			line += " otel"
		}
		got = append(got, line)
	}
	want := []string{
		"app_from_desc plain",
		"app_helper_one_total counter",
		"app_helper_two_total counter",
		"app_http_requests_total counter",
		"const_count_total counter",
		"const_hist histogram",
		"first_seconds histogram",
		"in_body plain",
		"listed_a plain",
		"listed_b plain",
		"n_s_unkeyed plain",
		"otel_latency_ms histogram otel",
		"otel_requests counter otel",
		"shared_seconds summary",
	}
	if !slices.Equal(got, want) {
		t.Errorf("registered names of the samples:\n got  %q\n want %q", got, want)
	}

	var gotUnresolved []string
	for _, u := range s.unresolved {
		gotUnresolved = append(gotUnresolved, u.at)
	}
	sort.Strings(gotUnresolved)
	wantUnresolved := []string{
		"broken/broken.go:11", // a name read from the environment
		"broken/broken.go:13", // a name held in a variable
		"broken/broken.go:17", // options declared without a literal
		"broken/broken.go:20", // a name set by assignment
		"broken/broken.go:22", // a local variable
		"broken/broken.go:23", // a parameter of a function nothing calls
		"broken/broken.go:24", // an options literal with no Name
		"broken/broken.go:25", // a collector with names of its own
	}
	if !slices.Equal(gotUnresolved, wantUnresolved) {
		t.Errorf("unresolved names of the samples:\n got  %q\n want %q", gotUnresolved, wantUnresolved)
		for _, u := range s.unresolved {
			t.Logf("%s: %s", u.at, u.why)
		}
	}
}

func TestFQNameJoinsAsTheClientDoes(t *testing.T) {
	cases := []struct{ namespace, subsystem, name, want string }{
		{"", "", "n", "n"},
		{"a", "", "n", "a_n"},
		{"", "b", "n", "b_n"},
		{"a", "b", "n", "a_b_n"},
		{"a", "b", "", ""},
	}
	for _, c := range cases {
		if got := fqName(c.namespace, c.subsystem, c.name); got != c.want {
			t.Errorf("fqName(%q, %q, %q) = %q, want %q", c.namespace, c.subsystem, c.name, got, c.want)
		}
	}
}

func TestSuffixRule(t *testing.T) {
	registered := byName([]metric{
		{name: "c_total", kind: kindCounter},
		{name: "c_plain", kind: kindCounter},
		{name: "g", kind: kindPlain},
		{name: "h_seconds", kind: kindHistogram},
		{name: "s_seconds", kind: kindSummary},
		{name: "d", kind: kindUnknown},
		{name: "o_requests", kind: kindCounter, otel: true},
		{name: "o_latency", kind: kindHistogram, otel: true},
	})
	cases := map[string]bool{
		"c_total":           true,
		"c":                 false,
		"c_total_total":     false,
		"c_plain_total":     false, // the client adds no _total in the text format
		"g":                 true,
		"g_count":           false,
		"g_total":           false,
		"h_seconds":         true,
		"h_seconds_bucket":  true,
		"h_seconds_sum":     true,
		"h_seconds_count":   true,
		"h_seconds_total":   false,
		"h_seconds_created": false,
		"s_seconds":         true,
		"s_seconds_sum":     true,
		"s_seconds_count":   true,
		"s_seconds_bucket":  false,
		"d":                 true,
		"d_bucket":          true,
		"d_total":           false,
		"o_requests":        true,
		"o_requests_total":  true,
		"o_latency_bucket":  true,
		"o_latency_total":   false,
		"nobody":            false,
	}
	for name, want := range cases {
		if got := held(name, registered); got != want {
			t.Errorf("held(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestPromQLNames(t *testing.T) {
	cases := []struct {
		expr string
		want []string
	}{
		{`rate(http_requests_total{job="backend",status=~"5.."}[5m])`, []string{"http_requests_total"}},
		{`histogram_quantile(0.95, sum by (le, path) (rate(req_seconds_bucket{job="x"}[$__rate_interval])))`, []string{"req_seconds_bucket"}},
		{`sum(rate(a_total[5m])) without (instance) / on(job) group_left(team) b_info offset 1h`, []string{"a_total", "b_info"}},
		{`up == 0 and ignoring(x) c unless bool d > 3`, []string{"up", "c", "d"}},
		{`{__name__="by_name_metric", job="y"}`, []string{"by_name_metric"}},
		{`{job="backend"}`, nil},
		{`count_values("version", build_info) by (version)`, []string{"build_info"}},
		{`max_over_time(gauge_x[1h:5m] @ end()) - ns:rule:rate5m`, []string{"gauge_x", "ns:rule:rate5m"}},
		{`label_replace(m1, "dst", "$1", "src", "(.*)") * ${factor}`, []string{"m1"}},
		{"m2 > 1e3 # a comment naming not_a_metric\n or m2 < 0x1f + 5m", []string{"m2"}},
	}
	for _, c := range cases {
		if got := promQLNames(c.expr); !slices.Equal(got, c.want) {
			t.Errorf("promQLNames(%q) = %q, want %q", c.expr, got, c.want)
		}
	}
}

// The reader on samples: a dashboard in JSON, rules in YAML, a log panel left
// out, a recorded name held as made by the monitoring server, and a file of a
// kind the reader does not know refused.
func TestReaderOnSamples(t *testing.T) {
	const dashboard = `{"dashboard": {"panels": [
		{"type": "graph", "targets": [{"expr": "rate(app_requests_total[5m])"}, {"expr": "job:app:rate5m"}]},
		{"type": "logs", "targets": [{"expr": "{job=\"app\"}"}]},
		{"type": "graph", "datasource": {"type": "loki"}, "targets": [{"expr": "count_over_time({job=\"app\"}[5m])"}]},
		{"type": "row", "panels": [{"type": "stat", "targets": [{"expr": "nested_gauge"}]}]}
	]}}`
	const rules = `groups:
  - name: app
    rules:
      - record: job:app:rate5m
        expr: sum by (job) (rate(app_requests_total[5m]))
      - alert: Down
        expr: up{job="app"} == 0
---
groups:
  - name: second
    rules:
      - alert: Slow
        expr: histogram_quantile(0.9, rate(app_seconds_bucket[5m])) > 1
`
	fsys := fstest.MapFS{
		"mon/dash/app.json":   {Data: []byte(dashboard)},
		"mon/rules/app.yml":   {Data: []byte(rules)},
		"mon/README.md":       {Data: []byte("up is not read here")},
		"elsewhere/other.yml": {Data: []byte("expr: outside_the_folder")},
	}
	m, err := readMonitoring(fsys, "mon")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range m.queried {
		got = append(got, q.file+" "+q.name)
	}
	want := []string{
		"mon/dash/app.json app_requests_total",
		"mon/dash/app.json job:app:rate5m",
		"mon/dash/app.json nested_gauge",
		"mon/rules/app.yml app_requests_total",
		"mon/rules/app.yml up",
		"mon/rules/app.yml app_seconds_bucket",
	}
	if !slices.Equal(got, want) {
		t.Errorf("queried names of the samples:\n got  %q\n want %q", got, want)
	}
	if m.logQL != 2 {
		t.Errorf("%d log queries left out, want 2", m.logQL)
	}
	if !m.recorded["job:app:rate5m"] || len(m.recorded) != 1 {
		t.Errorf("recorded names %v, want job:app:rate5m alone", m.recorded)
	}

	registered := byName([]metric{{name: "app_requests_total", kind: kindCounter}, {name: "app_seconds", kind: kindHistogram}})
	faults := compare(m.queried, registered, m.recorded, nil, []foreign{{"up", "the monitoring server makes it for each target"}})
	if len(faults) != 1 || !strings.Contains(faults[0], "mon/dash/app.json queries nested_gauge") {
		t.Errorf("the one fault should be nested_gauge, got %q", faults)
	}

	fsys["mon/notes.promql"] = &fstest.MapFile{Data: []byte("up")}
	if _, err := readMonitoring(fsys, "mon"); err == nil {
		t.Error("a file of a kind the reader does not know is read without a word")
	}
}
