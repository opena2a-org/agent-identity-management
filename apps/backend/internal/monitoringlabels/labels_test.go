package monitoringlabels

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
// apps/backend/internal/monitoringlabels.
const (
	backendDir    = "../.."
	repoDir       = "../../../.."
	monitoringDir = "infrastructure/monitoring" // from repoDir
)

const (
	promPath     = "github.com/prometheus/client_golang/prometheus"
	promautoPath = "github.com/prometheus/client_golang/prometheus/promauto"
)

// ---------------------------------------------------------------------------
// The labels the backend declares
// ---------------------------------------------------------------------------

// kind is what a registered metric is, as far as its series and the labels the
// exposition adds to them go.
type kind int

const (
	kindPlain     kind = iota // a counter, a gauge or an untyped metric: one series, the name itself
	kindHistogram             // name_bucket with le, name_sum, name_count
	kindSummary               // name with quantile, name_sum, name_count
	kindUnknown               // a NewDesc no constant metric is made from in its package
)

// registration is one metric as the source registers it.
type registration struct {
	name   string
	kind   kind
	labels []string // the labels declared with it, the constant ones included
	// undeclared says the registration names no labels at all: an
	// OpenTelemetry instrument, whose attributes are given at each recording.
	undeclared  bool
	otelCounter bool
	at          string // file:line, the file as a path from the root of the scan
}

// unread is one registration the scan could not read.
type unread struct {
	at  string
	why string
}

// optsKinds are the options types of the Prometheus client that carry a name.
var optsKinds = map[string]kind{
	"Opts":          kindUnknown,
	"CounterOpts":   kindPlain,
	"GaugeOpts":     kindPlain,
	"UntypedOpts":   kindPlain,
	"HistogramOpts": kindHistogram,
	"SummaryOpts":   kindSummary,
}

// constructors are the functions of the client, of promauto and of a promauto
// factory that make a metric from options; true for those that take the list
// of labels as their second argument.
var constructors = map[string]bool{
	"NewCounter": false, "NewCounterVec": true, "NewCounterFunc": false,
	"NewGauge": false, "NewGaugeVec": true, "NewGaugeFunc": false,
	"NewHistogram": false, "NewHistogramVec": true,
	"NewSummary": false, "NewSummaryVec": true,
	"NewUntypedFunc": false,
}

// otelInstruments are the methods of an OpenTelemetry Meter that make an
// instrument: a counter, a histogram, or another; the first argument of each
// is the name.
var otelInstruments = map[string]string{
	"Int64Counter": "counter", "Float64Counter": "counter",
	"Int64ObservableCounter": "counter", "Float64ObservableCounter": "counter",
	"Int64UpDownCounter": "", "Float64UpDownCounter": "",
	"Int64ObservableUpDownCounter": "", "Float64ObservableUpDownCounter": "",
	"Int64Gauge": "", "Float64Gauge": "",
	"Int64ObservableGauge": "", "Float64ObservableGauge": "",
	"Int64Histogram": "histogram", "Float64Histogram": "histogram",
}

// constMetricKinds are the client's functions that make a metric from a Desc,
// by what they make: NewConstMetric makes a counter, a gauge or an untyped
// metric, one series each.
var constMetricKinds = map[string]kind{
	"NewConstMetric":                         kindPlain,
	"MustNewConstMetric":                     kindPlain,
	"NewConstMetricWithCreatedTimestamp":     kindPlain,
	"MustNewConstMetricWithCreatedTimestamp": kindPlain,
	"NewConstHistogram":                      kindHistogram,
	"MustNewConstHistogram":                  kindHistogram,
	"NewConstSummary":                        kindSummary,
	"MustNewConstSummary":                    kindSummary,
}

type srcFile struct {
	path    string
	dir     string
	ast     *ast.File
	imports map[string]string // the name a file uses for an import -> its path
}

type scan struct {
	fset   *token.FileSet
	module string
	consts map[string]map[string]ast.Expr // package directory -> constant -> its value
	file   map[string]*srcFile            // the file a constant's value stands in, by "dir name"
	// descNames is the name a NewDesc call is assigned to, descKinds what is
	// made from the Desc of that name in its package directory.
	descNames map[*ast.CallExpr]string
	descKinds map[string]map[string]kind

	registrations []registration
	unread        []unread
}

// skipDir reports whether the scan leaves a folder out: the go tool does not
// build the files in it.
func skipDir(name string) bool {
	return name == "testdata" || name == "vendor" || name == "node_modules" ||
		strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// scanSources reads the non-test Go files of fsys and returns the metrics they
// register, each with its labels, and the registrations it could not read.
// module is the module path of the root of fsys.
func scanSources(fsys fs.FS, module string) (*scan, error) {
	s := &scan{
		fset:   token.NewFileSet(),
		module: module,
		consts: map[string]map[string]ast.Expr{},
		file:   map[string]*srcFile{},

		descNames: map[*ast.CallExpr]string{},
		descKinds: map[string]map[string]kind{},
	}
	var files []*srcFile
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
		f := &srcFile{path: p, dir: path.Dir(p), ast: parsed, imports: map[string]string{}}
		for _, imp := range parsed.Imports {
			ipath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			name := path.Base(ipath)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			f.imports[name] = ipath
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		for _, decl := range f.ast.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			if s.consts[f.dir] == nil {
				s.consts[f.dir] = map[string]ast.Expr{}
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						s.consts[f.dir][name.Name] = vs.Values[i]
						s.file[f.dir+" "+name.Name] = f
					}
				}
			}
		}
	}
	for _, f := range files {
		s.indexDescs(f)
	}
	for _, f := range files {
		s.register(f)
	}
	sort.Slice(s.registrations, func(i, j int) bool {
		a, b := s.registrations[i], s.registrations[j]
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
	s.unread = append(s.unread, unread{s.at(n), why})
}

// pkgSel reports the name an expression selects from an imported package, and
// that package's path.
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

// optsLit reports whether a value is an options literal of the client written
// with its type, and what metric it is the options of.
func optsLit(e ast.Expr, f *srcFile) (*ast.CompositeLit, kind, bool) {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = u.X
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok || lit.Type == nil {
		return nil, 0, false
	}
	ipath, name, ok := pkgSel(lit.Type, f)
	if !ok || ipath != promPath {
		return nil, 0, false
	}
	k, ok := optsKinds[name]
	return lit, k, ok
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

// indexDescs notes the name each NewDesc of a file is given, and what the
// client's calls in the file make from a Desc of each name. A Desc made into
// two different things is left unknown.
func (s *scan) indexDescs(f *srcFile) {
	named := func(name string, value ast.Expr) {
		call, ok := value.(*ast.CallExpr)
		if !ok || name == "" {
			return
		}
		if ipath, fn, ok := pkgSel(call.Fun, f); ok && ipath == promPath && fn == "NewDesc" {
			s.descNames[call] = name
		}
	}
	ast.Inspect(f.ast, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			for i, name := range n.Names {
				if i < len(n.Values) {
					named(name.Name, n.Values[i])
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				if len(n.Lhs) == len(n.Rhs) {
					named(lastName(lhs), n.Rhs[i])
				}
			}
		case *ast.KeyValueExpr:
			named(lastName(n.Key), n.Value)
		case *ast.CallExpr:
			ipath, fn, ok := pkgSel(n.Fun, f)
			if !ok || ipath != promPath || len(n.Args) == 0 {
				return true
			}
			k, ok := constMetricKinds[fn]
			desc := lastName(n.Args[0])
			if !ok || desc == "" {
				return true
			}
			if s.descKinds[f.dir] == nil {
				s.descKinds[f.dir] = map[string]kind{}
			}
			if old, seen := s.descKinds[f.dir][desc]; seen && old != k {
				k = kindUnknown
			}
			s.descKinds[f.dir][desc] = k
		}
		return true
	})
}

// register lists every registration of a file: a constructor of the client
// with its options literal, a NewDesc, and an OpenTelemetry instrument. An
// options literal that is not written in the constructor's call fails: the
// scan cannot tell which labels are declared with it.
func (s *scan) register(f *srcFile) {
	inCall := map[*ast.CompositeLit]bool{}
	ast.Inspect(f.ast, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if lit, _, ok := optsLit(n, f); ok && !inCall[lit] {
				s.fail(n, "an options literal outside the call of its constructor: write it in the call, with the labels beside it, so the scan can read them")
			}
		case *ast.CallExpr:
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			fn := sel.Sel.Name
			ipath, _, isPkg := pkgSel(sel, f)
			switch {
			case isPkg && ipath == promPath && fn == "NewDesc":
				s.desc(n, f)
			case isKnown(constructors, fn):
				if len(n.Args) == 0 {
					return true
				}
				lit, k, ok := optsLit(n.Args[0], f)
				if !ok {
					if isPkg && (ipath == promPath || ipath == promautoPath) {
						s.fail(n, fn+" is not handed an options literal: write the literal in the call so the scan can read the name and the labels")
					}
					return true
				}
				inCall[lit] = true
				s.constructor(n, lit, k, constructors[fn], f)
			case isKnown(otelInstruments, fn) && !(isPkg && strings.HasPrefix(ipath, "go.opentelemetry.io/otel")):
				// A method of a Meter. metric.Int64Counter(x), on the package,
				// is a conversion to the instrument's type and makes nothing.
				if len(n.Args) == 0 {
					s.fail(n, fn+" with no name")
					return true
				}
				name, ok := s.str(n.Args[0], f, 0)
				if !ok || name == "" {
					s.fail(n, "the name of the instrument is not a constant string the scan can read")
					return true
				}
				r := registration{name: otelSeriesName(name), undeclared: true, at: s.at(n)}
				switch otelInstruments[fn] {
				case "counter":
					r.otelCounter = true
				case "histogram":
					r.kind = kindHistogram
				}
				s.registrations = append(s.registrations, r)
			}
		}
		return true
	})
}

func isKnown[V any](m map[string]V, name string) bool {
	_, ok := m[name]
	return ok
}

var notSeriesChar = regexp.MustCompile(`[^a-zA-Z0-9_:]`)

// otelSeriesName is the name an OpenTelemetry instrument has as a Prometheus
// series: each character a series name may not hold becomes an underscore.
func otelSeriesName(name string) string {
	return notSeriesChar.ReplaceAllString(name, "_")
}

// constructor registers the metric one constructor call makes.
func (s *scan) constructor(call *ast.CallExpr, lit *ast.CompositeLit, k kind, vec bool, f *srcFile) {
	fields := map[string]ast.Expr{}
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			s.fail(lit, "an options literal written without field names: name the fields so the scan can read them")
			return
		}
		if key, ok := kv.Key.(*ast.Ident); ok {
			fields[key.Name] = kv.Value
		}
	}
	// Namespace, Subsystem and Name are joined as the client's BuildFQName
	// joins them: the parts that are not empty, with an underscore between.
	var parts []string
	for _, field := range []string{"Namespace", "Subsystem", "Name"} {
		if fields[field] == nil {
			continue
		}
		v, ok := s.str(fields[field], f, 0)
		if !ok {
			s.fail(fields[field], field+" is not a constant string the scan can read")
			return
		}
		if v != "" {
			parts = append(parts, v)
		}
	}
	if fields["Name"] == nil || len(parts) == 0 {
		s.fail(lit, "an options literal with no Name")
		return
	}
	var labels []string
	if vec {
		if len(call.Args) < 2 {
			s.fail(call, "a Vec constructor with no list of labels")
			return
		}
		own, ok := s.strList(call.Args[1], f)
		if !ok {
			s.fail(call.Args[1], "the labels are not a list of constant strings written in the call")
			return
		}
		labels = own
	}
	if fields["ConstLabels"] != nil {
		keys, ok := s.labelKeys(fields["ConstLabels"], f)
		if !ok {
			s.fail(fields["ConstLabels"], "ConstLabels is not a literal with constant keys")
			return
		}
		labels = append(labels, keys...)
	}
	s.registrations = append(s.registrations, registration{
		name: strings.Join(parts, "_"), kind: k, labels: labels, at: s.at(call),
	})
}

// desc registers the metric of one NewDesc(name, help, labels, constLabels).
func (s *scan) desc(call *ast.CallExpr, f *srcFile) {
	if len(call.Args) != 4 {
		s.fail(call, "NewDesc without its four arguments")
		return
	}
	name, ok := s.str(call.Args[0], f, 0)
	if !ok || name == "" {
		s.fail(call.Args[0], "the name of the Desc is not a constant string the scan can read")
		return
	}
	labels, ok := s.strList(call.Args[2], f)
	if !ok {
		s.fail(call.Args[2], "the labels are not a list of constant strings written in the call")
		return
	}
	keys, ok := s.labelKeys(call.Args[3], f)
	if !ok {
		s.fail(call.Args[3], "the constant labels are not a literal with constant keys")
		return
	}
	k := kindUnknown
	if made, ok := s.descKinds[f.dir][s.descNames[call]]; ok {
		k = made
	}
	s.registrations = append(s.registrations, registration{
		name: name, kind: k, labels: append(labels, keys...), at: s.at(call),
	})
}

// str brings an expression to a constant string: a string, a constant of the
// package or of another package of the module, or a sum of them.
func (s *scan) str(e ast.Expr, f *srcFile, depth int) (string, bool) {
	if depth > 8 {
		return "", false
	}
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.ParenExpr:
		return s.str(e.X, f, depth)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		l, lok := s.str(e.X, f, depth)
		r, rok := s.str(e.Y, f, depth)
		return l + r, lok && rok
	case *ast.Ident:
		return s.constant(f.dir, e.Name, depth)
	case *ast.SelectorExpr:
		ipath, name, ok := pkgSel(e, f)
		if !ok {
			return "", false
		}
		rel, own := strings.CutPrefix(ipath, s.module)
		if !own {
			return "", false
		}
		dir := strings.TrimPrefix(rel, "/")
		if dir == "" {
			dir = "."
		}
		return s.constant(dir, name, depth)
	}
	return "", false
}

func (s *scan) constant(dir, name string, depth int) (string, bool) {
	value, ok := s.consts[dir][name]
	if !ok {
		return "", false
	}
	return s.str(value, s.file[dir+" "+name], depth+1)
}

// strList reads a list of labels: nil, or a []string literal of constants.
func (s *scan) strList(e ast.Expr, f *srcFile) ([]string, bool) {
	if id, ok := e.(*ast.Ident); ok && id.Name == "nil" {
		return nil, true
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	arr, ok := lit.Type.(*ast.ArrayType)
	if !ok {
		return nil, false
	}
	if elt, ok := arr.Elt.(*ast.Ident); !ok || elt.Name != "string" {
		return nil, false
	}
	var out []string
	for _, e := range lit.Elts {
		v, ok := s.str(e, f, 0)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// labelKeys reads the keys of constant labels: nil, or a map literal.
func (s *scan) labelKeys(e ast.Expr, f *srcFile) ([]string, bool) {
	if id, ok := e.(*ast.Ident); ok && id.Name == "nil" {
		return nil, true
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var out []string
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return nil, false
		}
		v, ok := s.str(kv.Key, f, 0)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// ---------------------------------------------------------------------------
// The labels a query uses
// ---------------------------------------------------------------------------

// labelUse is one label a query uses with one metric, and how: in the
// metric's "selector", in a "by" or a "without" clause around it, or in a
// "template" (a legend, or the text of an alert).
type labelUse struct {
	metric string
	label  string
	how    string
}

// parsed is what one query expression holds.
type parsed struct {
	metrics []string        // the metric names it selects, each once
	uses    []labelUse      // each once
	made    map[string]bool // the labels it makes itself, with label_replace or label_join
}

type tok struct {
	kind byte // 'i' a word, 's' a string, 'n' a number or a duration, 'v' a dashboard variable, or the character itself
	text string
}

func lex(s string) []tok {
	letter := func(c byte) bool {
		return c == '_' || c == ':' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	var out []tok
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '#':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '"' || c == '\'' || c == '`':
			j := i + 1
			for j < len(s) && s[j] != c {
				if s[j] == '\\' && c != '`' {
					j++
				}
				j++
			}
			out = append(out, tok{'s', s[i+1 : min(j, len(s))]})
			i = min(j+1, len(s))
		case c == '$':
			j := i + 1
			if j < len(s) && s[j] == '{' {
				for j < len(s) && s[j] != '}' {
					j++
				}
				j = min(j+1, len(s))
			} else {
				for j < len(s) && (letter(s[j]) || digit(s[j])) {
					j++
				}
			}
			out = append(out, tok{'v', s[i:j]})
			i = j
		case digit(c) || (c == '.' && i+1 < len(s) && digit(s[i+1])):
			j := i
			for j < len(s) && (digit(s[j]) || letter(s[j]) || s[j] == '.') {
				j++
			}
			out = append(out, tok{'n', s[i:j]})
			i = j
		case letter(c):
			j := i
			for j < len(s) && (letter(s[j]) || digit(s[j])) {
				j++
			}
			out = append(out, tok{'i', s[i:j]})
			i = j
		default:
			out = append(out, tok{c, string(c)})
			i++
		}
	}
	return out
}

// listWords are the words whose brackets hold a list of labels, not an
// expression.
var listWords = []string{"by", "without", "on", "ignoring", "group_left", "group_right"}

// promKeywords are the words of a query that are neither a metric nor a
// function.
var promKeywords = []string{
	"by", "without", "on", "ignoring", "group_left", "group_right", "bool", "offset",
	"and", "or", "unless", "atan2", "start", "end", "inf", "nan",
}

// group is one pair of round brackets of a query.
type group struct {
	head    string // the word before the opening bracket, in lower case
	parent  int    // the group around it, -1 for none
	open    int
	close   int
	list    bool // a list of labels
	clauses []labelUse
}

// parsePromQL reads the metrics a query expression selects and the labels it
// uses with each.
//
//   - A matcher between the braces of a selector is a use of its label with
//     the selector's metric; a matcher on __name__ names the metric instead.
//   - A by or a without clause applies to every metric inside the brackets of
//     its aggregation, written before them or after. The lists of on,
//     ignoring, group_left and group_right are not read: they match two sides
//     of an operator, and which side must carry the label is not the
//     backend's alone to say.
//   - A label the query makes itself, the destination of label_replace or of
//     label_join, is no use of a label of any metric.
//   - __name__ is the name of the series, not a label the backend sets.
func parsePromQL(expr string) parsed {
	toks := lex(expr)
	p := parsed{made: map[string]bool{}}

	// The brackets. Round brackets do not stand between braces or square
	// brackets, so those are passed over.
	var groups []group
	inner := make([]int, len(toks)) // the innermost group each token stands in
	nested := make([]bool, len(toks))
	openAt, closeAt := map[int]int{}, map[int]int{}
	cur, depth := -1, 0
	for i, t := range toks {
		inner[i], nested[i] = cur, depth > 0
		switch t.kind {
		case '{', '[':
			depth++
		case '}', ']':
			if depth > 0 {
				depth--
			}
		case '(':
			if depth > 0 {
				continue
			}
			head := ""
			if i > 0 && toks[i-1].kind == 'i' {
				head = strings.ToLower(toks[i-1].text)
			}
			groups = append(groups, group{head: head, parent: cur, open: i, close: len(toks), list: slices.Contains(listWords, head)})
			cur = len(groups) - 1
			openAt[i] = cur
		case ')':
			if depth > 0 || cur < 0 {
				continue
			}
			groups[cur].close = i
			closeAt[i] = cur
			cur = groups[cur].parent
		}
	}

	// The clauses, and the labels the query makes.
	for gi, g := range groups {
		switch g.head {
		case "by", "without":
			target, found := 0, false
			if before := g.open - 2; before >= 0 && toks[before].kind == ')' {
				target, found = closeAt[before]
			} else if after := g.close + 1; after < len(toks) && toks[after].kind == '(' {
				target, found = openAt[after]
			}
			if !found {
				continue
			}
			for i := g.open + 1; i < g.close; i++ {
				if toks[i].kind == 'i' {
					groups[target].clauses = append(groups[target].clauses, labelUse{label: toks[i].text, how: g.head})
				}
			}
		case "label_replace", "label_join":
			for i := g.open + 1; i < g.close; i++ {
				if toks[i].kind == ',' && inner[i] == gi && !nested[i] {
					if i+1 < len(toks) && toks[i+1].kind == 's' {
						p.made[toks[i+1].text] = true
					}
					break
				}
			}
		}
	}

	// The selectors.
	seen := map[labelUse]bool{}
	use := func(metric, label, how string) {
		u := labelUse{metric, label, how}
		if label == "__name__" || seen[u] {
			return
		}
		seen[u] = true
		p.uses = append(p.uses, u)
	}
	selector := func(metric string, labels []string, at int) {
		if !slices.Contains(p.metrics, metric) {
			p.metrics = append(p.metrics, metric)
		}
		for _, l := range labels {
			use(metric, l, "selector")
		}
		for g := inner[at]; g >= 0; g = groups[g].parent {
			for _, c := range groups[g].clauses {
				use(metric, c.label, c.how)
			}
		}
	}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch t.kind {
		case '[':
			for i < len(toks) && toks[i].kind != ']' {
				i++
			}
		case '{':
			// Braces with no name before them: {__name__="x", job="y"}.
			at := i
			labels, name, end := matchers(toks, i)
			i = end
			if name != "" {
				selector(name, labels, at)
			}
		case 'i':
			if g := inner[i]; g >= 0 && groups[g].list {
				continue
			}
			if i+1 < len(toks) && toks[i+1].kind == '(' {
				continue // a function or an aggregation
			}
			if i+2 < len(toks) && toks[i+1].kind == 'i' && toks[i+2].kind == '(' {
				if next := strings.ToLower(toks[i+1].text); next == "by" || next == "without" {
					continue // an aggregation with its clause before its brackets
				}
			}
			if slices.Contains(promKeywords, strings.ToLower(t.text)) {
				continue
			}
			at := i
			var labels []string
			if i+1 < len(toks) && toks[i+1].kind == '{' {
				labels, _, i = matchers(toks, i+1)
			}
			selector(t.text, labels, at)
		}
	}

	kept := p.uses[:0]
	for _, u := range p.uses {
		if !p.made[u.label] {
			kept = append(kept, u)
		}
	}
	p.uses = kept
	return p
}

// matchers reads the label matchers between the braces that open at toks[open]:
// the labels matched, the metric a matcher on __name__ names, and where the
// braces close.
func matchers(toks []tok, open int) (labels []string, name string, end int) {
	j := open + 1
	for ; j < len(toks) && toks[j].kind != '}'; j++ {
		if toks[j].kind != 'i' {
			continue
		}
		label, op := toks[j].text, ""
		k := j + 1
		for k < len(toks) && (toks[k].kind == '=' || toks[k].kind == '!' || toks[k].kind == '~') {
			op += toks[k].text
			k++
		}
		if op == "" {
			continue
		}
		if label != "__name__" {
			labels = append(labels, label)
		} else if op == "=" && k < len(toks) && toks[k].kind == 's' {
			name = toks[k].text
		}
		j = k - 1
	}
	return labels, name, min(j, len(toks)-1)
}

// ---------------------------------------------------------------------------
// The monitoring files
// ---------------------------------------------------------------------------

// query is one query expression of one file, with the labels the templates
// beside it name.
type query struct {
	file      string // a path from the root of the repository
	where     string // "panel <title>", "rule <name>", or "query <expr>"
	expr      string
	templates []string
}

// monitoring is what the files under infrastructure/monitoring hold.
type monitoring struct {
	files   []string
	queries []query
	logQL   int             // targets left out because they ask the log store
	target  map[string]bool // the labels the configuration attaches to a scraped series
}

// noQueries are the kinds of file under infrastructure/monitoring that hold no
// query expression. A file of any other kind that is not JSON or YAML fails
// the test, so a new kind is never left out without a word.
var noQueries = []string{".md", ".txt"}

func readMonitoring(fsys fs.FS, root string) (*monitoring, error) {
	m := &monitoring{target: map[string]bool{}}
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
			text, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			dec := yaml.NewDecoder(strings.NewReader(string(text)))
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
			m.walk(p, doc, "", false, nil)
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

// asMap gives a parsed JSON or YAML object with its keys as strings.
func asMap(v any) (map[string]any, bool) {
	switch v := v.(type) {
	case map[string]any:
		return v, true
	case map[any]any:
		out := map[string]any{}
		for k, e := range v {
			out[fmt.Sprint(k)] = e
		}
		return out, true
	}
	return nil, false
}

var (
	// {{method}} in the legend of a dashboard target.
	legendLabel = regexp.MustCompile(`\{\{\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*\}\}`)
	// {{ $labels.method }} in the annotations and the labels of an alert rule.
	alertLabel = regexp.MustCompile(`\$labels\.([a-zA-Z_][a-zA-Z0-9_]*)`)
)

// walk takes every expr under a parsed document as a query, with the panel or
// the rule it stands in. A dashboard target whose datasource is Loki, or that
// stands in a panel of the type logs, holds a log query and is left out and
// counted. A scrape configuration gives its target labels.
func (m *monitoring) walk(file string, doc any, where string, inLogs bool, panelDS any) {
	if list, ok := doc.([]any); ok {
		for _, d := range list {
			m.walk(file, d, where, inLogs, panelDS)
		}
		return
	}
	obj, ok := asMap(doc)
	if !ok {
		return
	}
	_, isPanel := obj["targets"].([]any)
	if title, ok := obj["title"].(string); ok && isPanel {
		where = "panel " + title
	}
	logs := inLogs || (isPanel && obj["type"] == "logs")
	ds := panelDS
	if own, ok := obj["datasource"]; ok && isPanel {
		ds = own
	}
	m.targetLabels(obj)
	if expr, ok := obj["expr"].(string); ok {
		own := ds
		if d, ok := obj["datasource"]; ok {
			own = d
		}
		if logs || asksLogStore(own) {
			m.logQL++
		} else {
			q := query{file: file, where: where, expr: expr}
			for _, key := range []string{"alert", "record"} {
				if name, ok := obj[key].(string); ok {
					q.where = "rule " + name
				}
			}
			if q.where == "" {
				q.where = "query " + expr
			}
			add := func(label string) {
				if !slices.Contains(q.templates, label) {
					q.templates = append(q.templates, label)
				}
			}
			if legend, ok := obj["legendFormat"].(string); ok {
				for _, l := range legendLabel.FindAllStringSubmatch(legend, -1) {
					add(l[1])
				}
			}
			if _, isAlert := obj["alert"]; isAlert {
				for _, key := range []string{"annotations", "labels"} {
					texts, _ := asMap(obj[key])
					for _, name := range sortedKeys(texts) {
						for _, l := range alertLabel.FindAllStringSubmatch(fmt.Sprint(texts[name]), -1) {
							add(l[1])
						}
					}
				}
			}
			m.queries = append(m.queries, q)
		}
	}
	for _, k := range sortedKeys(obj) {
		if k != "expr" {
			m.walk(file, obj[k], where, logs, ds)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// targetLabels takes the labels a scrape configuration attaches to the series
// it scrapes.
//
// The rule for target labels. Prometheus gives every series it scrapes the
// labels job and instance. It adds the labels written under static_configs,
// and whatever a relabel_configs or a metric_relabel_configs entry names as
// its target_label; a label that begins with two underscores is dropped
// before the series is stored. The labels of every scrape job of the tree are
// held together: which job scrapes which metric is not written in the query.
// The external_labels are not held: Prometheus adds them to what it sends on,
// not to what a query of its own store reads. Nor are the labels of
// Promtail's scrape_configs, which go on log streams: a document with clients
// or positions beside its scrape_configs is Promtail's.
func (m *monitoring) targetLabels(obj map[string]any) {
	jobs, ok := obj["scrape_configs"].([]any)
	if !ok {
		return
	}
	for _, key := range []string{"clients", "positions"} {
		if _, ok := obj[key]; ok {
			return // Promtail's configuration: its labels go on log streams
		}
	}
	m.target["job"], m.target["instance"] = true, true
	for _, j := range jobs {
		job, _ := asMap(j)
		statics, _ := job["static_configs"].([]any)
		for _, s := range statics {
			static, _ := asMap(s)
			labels, _ := asMap(static["labels"])
			for name := range labels {
				if !strings.HasPrefix(name, "__") {
					m.target[name] = true
				}
			}
		}
		for _, key := range []string{"relabel_configs", "metric_relabel_configs"} {
			rules, _ := job[key].([]any)
			for _, r := range rules {
				rule, _ := asMap(r)
				if name, ok := rule["target_label"].(string); ok {
					m.target[name] = true
				}
			}
		}
	}
}

// use is one label one query of one file uses with one metric.
type use struct {
	file   string
	where  string
	metric string
	label  string
	how    string
	expr   string
}

// uses gives the label uses of the queries: those of each expression, and
// each label a template beside it names, held to every metric the expression
// selects, since the series a legend or an alert describes carry the labels of
// those metrics.
func uses(queries []query) []use {
	var out []use
	for _, q := range queries {
		p := parsePromQL(q.expr)
		for _, u := range p.uses {
			out = append(out, use{q.file, q.where, u.metric, u.label, u.how, q.expr})
		}
		for _, label := range q.templates {
			if label == "__name__" || p.made[label] {
				continue
			}
			for _, metric := range p.metrics {
				out = append(out, use{q.file, q.where, metric, label, "template", q.expr})
			}
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// The comparison
// ---------------------------------------------------------------------------

func byName(regs []registration) map[string][]registration {
	out := map[string][]registration{}
	for _, r := range regs {
		out[r.name] = append(out[r.name], r)
	}
	return out
}

// resolve gives the registrations a queried name is a series of, and the
// suffix the exposition added to their name: the name as written, _bucket,
// _sum and _count on a histogram and on a metric whose kind the source does
// not say where it is named, _sum and _count on a summary, and _total on a
// counter that is an OpenTelemetry instrument. It is the rule monitoringnames
// holds the names by.
func resolve(name string, registered map[string][]registration) (regs []registration, suffix string) {
	if regs := registered[name]; len(regs) > 0 {
		return regs, ""
	}
	for _, suffix := range []string{"_bucket", "_sum", "_count", "_total"} {
		base, ok := strings.CutSuffix(name, suffix)
		if !ok {
			continue
		}
		var regs []registration
		for _, r := range registered[base] {
			switch {
			case suffix == "_total":
				if r.otelCounter {
					regs = append(regs, r)
				}
			case r.kind == kindHistogram || r.kind == kindUnknown:
				regs = append(regs, r)
			case r.kind == kindSummary && suffix != "_bucket":
				regs = append(regs, r)
			}
		}
		if len(regs) > 0 {
			return regs, suffix
		}
	}
	return nil, ""
}

type verdict int

const (
	held       verdict = iota // the backend declares the label, or a rule holds it
	missing                   // a gap
	aside                     // the metric is not one the backend registers: monitoringnames has it
	unreadable                // the registration declares no labels the scan can read
)

// judge holds one label used with one queried metric to the registrations.
//
// The rule for the labels a kind adds by itself. A histogram's _bucket series
// carry le, the bound of the bucket, and a summary's own series carry
// quantile; a metric whose kind the source does not say may be either, so it
// is given both.
//
// The rule for target labels is at targetLabels.
func judge(metric, label string, registered map[string][]registration, target map[string]bool) verdict {
	regs, suffix := resolve(metric, registered)
	if len(regs) == 0 {
		return aside
	}
	if target[label] {
		return held
	}
	undeclared := false
	for _, r := range regs {
		switch {
		case label == "le" && suffix == "_bucket":
			return held // resolve gives _bucket to a histogram and to an unknown kind only
		case label == "quantile" && suffix == "" && (r.kind == kindSummary || r.kind == kindUnknown):
			return held
		case slices.Contains(r.labels, label):
			return held
		}
		undeclared = undeclared || r.undeclared
	}
	if undeclared {
		return unreadable
	}
	return missing
}

// result is what holding the uses to the registrations gives.
type result struct {
	gaps     []gap    // each place, metric and label once; why holds how the label is used
	faults   []string // uses the test cannot judge
	compared int      // uses on a metric the backend registers
	aside    int      // uses on a metric it does not
}

func check(us []use, registered map[string][]registration, target map[string]bool) result {
	var res result
	seen := map[gap]bool{}
	for _, u := range us {
		switch judge(u.metric, u.label, registered, target) {
		case aside:
			res.aside++
		case held:
			res.compared++
		case unreadable:
			res.compared++
			res.faults = append(res.faults, fmt.Sprintf("%s, %s: %s is used with %s (%s, in %s), an OpenTelemetry instrument whose labels are given at each recording, not where it is registered: teach the scan where to read them",
				u.file, u.where, u.label, u.metric, u.how, u.expr))
		case missing:
			res.compared++
			g := gap{file: u.file, where: u.where, metric: u.metric, label: u.label}
			if !seen[g] {
				seen[g] = true
				regs, _ := resolve(u.metric, registered)
				g.why = fmt.Sprintf("used in a %s of %s; registered at %s with the labels %q", u.how, u.expr, regs[0].at, regs[0].labels)
				res.gaps = append(res.gaps, g)
			}
		}
	}
	return res
}

// compare holds the gaps found to the list, and returns one line for each
// fault: a gap the list does not hold, a listed entry that is no longer a
// gap, an entry with no reason, and an entry written twice.
func compare(found, listed []gap) []string {
	var faults []string
	key := func(g gap) gap { return gap{file: g.file, where: g.where, metric: g.metric, label: g.label} }
	isListed, isFound := map[gap]bool{}, map[gap]bool{}
	for _, g := range listed {
		if isListed[key(g)] {
			faults = append(faults, fmt.Sprintf("knownGaps lists %s on %s for %s, %s twice: delete one", g.label, g.metric, g.file, g.where))
		}
		isListed[key(g)] = true
		if strings.TrimSpace(g.why) == "" {
			faults = append(faults, fmt.Sprintf("knownGaps lists %s on %s for %s, %s with no reason: say why in one phrase", g.label, g.metric, g.file, g.where))
		}
	}
	for _, g := range found {
		isFound[key(g)] = true
		if !isListed[key(g)] {
			faults = append(faults, fmt.Sprintf("%s, %s: the label %s is used with %s, and the backend does not declare it for that metric (%s): mend the query, or list the gap in gaps.go with its reason", g.file, g.where, g.label, g.metric, g.why))
		}
	}
	for _, g := range listed {
		if !isFound[key(g)] {
			faults = append(faults, fmt.Sprintf("knownGaps lists %s on %s for %s, %s, which is no longer a gap: delete the entry", g.label, g.metric, g.file, g.where))
		}
	}
	return faults
}

// ---------------------------------------------------------------------------
// The tests
// ---------------------------------------------------------------------------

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

// The sample registration and the sample query of the self-checks.
const sampleSource = `package sample

import "github.com/prometheus/client_golang/prometheus"

var requests = prometheus.NewCounterVec(
	prometheus.CounterOpts{Name: "sample_requests_total", Help: "h"},
	[]string{"method", "status"},
)

var duration = prometheus.NewHistogramVec(
	prometheus.HistogramOpts{Namespace: "sample", Name: "duration_seconds", Help: "h"},
	[]string{"method"},
)
`

func sampleRegistrations(t *testing.T) map[string][]registration {
	t.Helper()
	s, err := scanSources(fstest.MapFS{"sample/metrics.go": {Data: []byte(sampleSource)}}, "example.test/sample")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.unread) > 0 {
		t.Fatalf("the sample has registrations the scan cannot read: %v", s.unread)
	}
	return byName(s.registrations)
}

func labelsOf(gaps []gap) []string {
	var out []string
	for _, g := range gaps {
		out = append(out, g.metric+" "+g.label)
	}
	sort.Strings(out)
	return out
}

func TestMonitoringQueryLabels(t *testing.T) {
	scanned, err := scanSources(os.DirFS(backendDir), modulePath(t))
	if err != nil {
		t.Fatal(err)
	}
	registered := byName(scanned.registrations)
	m, err := readMonitoring(os.DirFS(repoDir), monitoringDir)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("the queries of the monitoring files", func(t *testing.T) {
		for _, u := range scanned.unread {
			t.Errorf("%s: %s", u.at, u.why)
		}
		withLabels := 0
		for _, r := range scanned.registrations {
			if len(r.labels) > 0 {
				withLabels++
			}
		}
		if len(scanned.registrations) == 0 || withLabels == 0 {
			t.Fatalf("the scan read %d registrations under apps/backend, %d of them with labels: it reads nothing to hold a label to", len(scanned.registrations), withLabels)
		}
		us := uses(m.queries)
		res := check(us, registered, m.target)
		t.Logf("%d files, %d queries (%d log queries left out), %d label uses: %d on a metric the backend registers, %d set aside on a metric it does not; %d registrations, %d with labels; target labels %v",
			len(m.files), len(m.queries), m.logQL, len(us), res.compared, res.aside, len(scanned.registrations), withLabels, sortedKeys(m.target))
		if len(m.queries) == 0 {
			t.Fatalf("no query was read from the files under %s: the test reads nothing", monitoringDir)
		}
		// Every use counted here was brought to a verdict: held, a gap, or set
		// aside because the backend registers no metric of that name. Today
		// all are set aside (see gaps.go), so this count, not the count of
		// uses held to a declaration, is the one that cannot be zero; the real
		// registrations are proved to bite in the sub-test below.
		if len(us) == 0 {
			t.Fatalf("no label use was read from the %d queries under %s: the test checks nothing", len(m.queries), monitoringDir)
		}
		if res.compared+res.aside != len(us) {
			t.Fatalf("%d label uses were read and %d were judged", len(us), res.compared+res.aside)
		}
		for _, f := range res.faults {
			t.Error(f)
		}
		for _, f := range compare(res.gaps, knownGaps) {
			t.Error(f)
		}
	})

	// The proof over a sample: a label the registration lacks is reported, a
	// declared one is not.
	t.Run("a label the sample registration lacks is reported and a declared one is not", func(t *testing.T) {
		sample := sampleRegistrations(t)
		target := map[string]bool{"job": true, "instance": true}
		queries := []query{{
			file: "sample.json", where: "panel Sample",
			expr:      `sum by (method, region) (rate(sample_requests_total{job="backend", status=~"5..", tenant="a"}[5m]))`,
			templates: []string{"method", "pod"},
		}}
		res := check(uses(queries), sample, target)
		want := []string{"sample_requests_total pod", "sample_requests_total region", "sample_requests_total tenant"}
		if got := labelsOf(res.gaps); !slices.Equal(got, want) {
			t.Fatalf("gaps = %q, want %q", got, want)
		}
		if res.compared != 7 || res.aside != 0 {
			t.Fatalf("compared %d uses and set %d aside, want 7 and 0", res.compared, res.aside)
		}
		for _, g := range res.gaps {
			if g.file != "sample.json" || g.where != "panel Sample" {
				t.Errorf("the gap %+v does not say where it is", g)
			}
		}
		if faults := compare(res.gaps, nil); len(faults) != 3 {
			t.Errorf("an empty list gives %d faults for three gaps: %q", len(faults), faults)
		}
	})

	// The same proof on the backend's own registrations: a query written here
	// on a metric the real scan found, with one of its declared labels and
	// one no metric has.
	t.Run("a label a real registration lacks is reported and a declared one is not", func(t *testing.T) {
		for _, r := range scanned.registrations {
			if len(r.labels) == 0 || r.kind == kindUnknown {
				continue
			}
			series := r.name
			if r.kind == kindHistogram {
				series += "_bucket"
			}
			queries := []query{{
				file: "sample.json", where: "panel Sample",
				expr: fmt.Sprintf(`sum by (%s) (rate(%s{no_such_label_of_any_metric="x"}[5m]))`, r.labels[0], series),
			}}
			res := check(uses(queries), registered, m.target)
			if got, want := labelsOf(res.gaps), []string{series + " no_such_label_of_any_metric"}; !slices.Equal(got, want) {
				t.Fatalf("on %s (%s): gaps = %q, want %q", r.name, r.at, got, want)
			}
			if res.compared != 2 || res.aside != 0 {
				t.Fatalf("on %s: compared %d uses and set %d aside, want 2 and 0", r.name, res.compared, res.aside)
			}
			return
		}
		t.Fatal("no registration with labels to prove the check on")
	})

	t.Run("the list can only shrink", func(t *testing.T) {
		g := gap{"f.json", "panel P", "m_total", "l", "why"}
		other := gap{"f.json", "panel P", "m_total", "other", "why"}
		for _, c := range []struct {
			name          string
			found, listed []gap
			faults        int
		}{
			{"a listed gap is held", []gap{g}, []gap{g}, 0},
			{"a gap the list does not hold", []gap{g, other}, []gap{g}, 1},
			{"a listed entry that is no longer a gap", nil, []gap{g}, 1},
			{"an entry with no reason", []gap{g}, []gap{{g.file, g.where, g.metric, g.label, " "}}, 1},
			{"an entry written twice", []gap{g}, []gap{g, g}, 1},
		} {
			if faults := compare(c.found, c.listed); len(faults) != c.faults {
				t.Errorf("%s: %d faults, want %d: %q", c.name, len(faults), c.faults, faults)
			}
		}
	})

	t.Run("the labels a kind adds and the target labels", func(t *testing.T) {
		sample := sampleRegistrations(t)
		sample["sample_latency"] = []registration{{name: "sample_latency", kind: kindSummary, labels: []string{"op"}}}
		sample["sample_desc"] = []registration{{name: "sample_desc", kind: kindUnknown, labels: []string{"adapter"}}}
		sample["sample_gauge_desc"] = []registration{{name: "sample_gauge_desc", kind: kindPlain, labels: []string{"adapter"}}}
		sample["sample_otel"] = []registration{{name: "sample_otel", undeclared: true, otelCounter: true}}
		sample["sample_otel_ms"] = []registration{{name: "sample_otel_ms", undeclared: true, kind: kindHistogram}}
		target := map[string]bool{"job": true, "instance": true}
		for _, c := range []struct {
			metric, label string
			want          verdict
		}{
			{"sample_requests_total", "method", held},
			{"sample_requests_total", "path", missing},
			{"sample_requests_total", "job", held},
			{"sample_requests_total", "instance", held},
			{"sample_requests_total", "cluster", missing},
			{"sample_requests_total", "le", missing},
			{"sample_requests_total", "quantile", missing},
			{"sample_duration_seconds_bucket", "le", held},
			{"sample_duration_seconds_bucket", "method", held},
			{"sample_duration_seconds_bucket", "status", missing},
			{"sample_duration_seconds_sum", "le", missing},
			{"sample_duration_seconds_count", "method", held},
			{"sample_duration_seconds", "quantile", missing},
			{"sample_latency", "quantile", held},
			{"sample_latency", "op", held},
			{"sample_latency_sum", "quantile", missing},
			{"sample_latency_bucket", "le", aside},
			{"sample_desc", "adapter", held},
			{"sample_desc", "quantile", held},
			{"sample_desc_bucket", "le", held},
			{"sample_desc", "other", missing},
			{"sample_gauge_desc", "adapter", held},
			{"sample_gauge_desc", "quantile", missing},
			{"sample_gauge_desc_bucket", "le", aside},
			{"sample_otel", "decision", unreadable},
			{"sample_otel_bucket", "le", aside},
			{"sample_otel_ms_bucket", "le", held},
			{"sample_otel_ms_bucket", "decision", unreadable},
			{"sample_otel_ms_total", "decision", aside},
			{"sample_otel_total", "decision", unreadable},
			{"sample_otel_total", "job", held},
			{"requests_total", "method", aside},
			{"pg_stat_database_numbackends", "datname", aside},
		} {
			if got := judge(c.metric, c.label, sample, target); got != c.want {
				t.Errorf("judge(%s, %s) = %d, want %d", c.metric, c.label, got, c.want)
			}
		}
		res := check([]use{{"f.json", "panel P", "sample_otel", "decision", "selector", "sample_otel{decision=\"x\"}"}}, sample, target)
		if len(res.faults) != 1 || len(res.gaps) != 0 {
			t.Errorf("a label on an OpenTelemetry instrument gives %d faults and %d gaps, want 1 and 0", len(res.faults), len(res.gaps))
		}
	})

	t.Run("the labels a query uses", func(t *testing.T) {
		for _, c := range []struct {
			expr    string
			metrics string
			uses    string
		}{
			{`rate(http_requests_total{job="backend",status=~"5.."}[5m])`,
				"http_requests_total", "http_requests_total.job:selector http_requests_total.status:selector"},
			{`histogram_quantile(0.95, sum by (le, path) (rate(d_bucket{job="b"}[5m])))`,
				"d_bucket", "d_bucket.job:selector d_bucket.le:by d_bucket.path:by"},
			{`sum(rate(a_total[5m])) by (method) / sum(rate(b_total[5m])) without (instance)`,
				"a_total b_total", "a_total.method:by b_total.instance:without"},
			{`sum by (x) (a) + on (y) group_left (z) count without (w) (b{v!="1"})`,
				"a b", "a.x:by b.v:selector b.w:without"},
			{`sum by (outer) (max by (inner) (m{l="1"}))`,
				"m", "m.l:selector m.inner:by m.outer:by"},
			{`{__name__="named", job=~"a|b"} > bool 5 and up offset 5m`,
				"named up", "named.job:selector"},
			{`sum by (dst) (label_replace(m{src="a"}, "dst", "$1", "src", "(.*)"))`,
				"m", "m.src:selector"},
			{"sum(rate(m{a=\"}\", b='(', c=`[`}[$__rate_interval])) by (d) # by (e)",
				"m", "m.a:selector m.b:selector m.c:selector m.d:by"},
			{`m{env="$env", pod=~"${pod:regex}"} * 100 > 1e3`,
				"m", "m.env:selector m.pod:selector"},
			{`avg_over_time(m[5m:1m]) / ignoring (code) group_left n`,
				"m n", ""},
		} {
			p := parsePromQL(c.expr)
			var got []string
			for _, u := range p.uses {
				got = append(got, u.metric+"."+u.label+":"+u.how)
			}
			if strings.Join(p.metrics, " ") != c.metrics || strings.Join(got, " ") != c.uses {
				t.Errorf("%s:\n got %q, %q\nwant %q, %q", c.expr, strings.Join(p.metrics, " "), strings.Join(got, " "), c.metrics, c.uses)
			}
		}
	})

	t.Run("the reader on sample files", func(t *testing.T) {
		fsys := fstest.MapFS{
			"mon/dash.json": {Data: []byte(`{"dashboard": {"panels": [
				{"title": "Rate", "type": "graph", "targets": [
					{"expr": "rate(sample_requests_total{job=\"backend\"}[5m])", "legendFormat": "{{method}} {{ path }}"}]},
				{"title": "Logs", "type": "logs", "targets": [{"expr": "{job=\"backend\"}"}]},
				{"title": "Loki", "datasource": "Loki", "targets": [{"expr": "{app=\"x\"}"}]}]}}`)},
			"mon/rules.yml": {Data: []byte(`groups:
  - name: g
    rules:
      - alert: Slow
        expr: sample_duration_seconds_bucket{le="1", zone="a"} > 5
        labels:
          severity: page
        annotations:
          summary: "slow on {{ $labels.method }} in {{ $labels.shard }}"
      - record: job:sample:rate5m
        expr: sum by (job) (rate(sample_requests_total[5m]))
`)},
			"mon/prometheus.yml": {Data: []byte(`global:
  external_labels:
    cluster: c
scrape_configs:
  - job_name: backend
    static_configs:
      - targets: ['backend:9464']
        labels:
          service: backend
    metric_relabel_configs:
      - source_labels: [path]
        target_label: route
`)},
			"mon/promtail.yml": {Data: []byte(`clients:
  - url: http://loki:3100/loki/api/v1/push
scrape_configs:
  - job_name: logs
    static_configs:
      - labels:
          stream: backend
          __path__: /var/log/*.log
`)},
			"mon/README.md": {Data: []byte("sum by (nothing) (read_here)")},
		}
		m, err := readMonitoring(fsys, "mon")
		if err != nil {
			t.Fatal(err)
		}
		if len(m.files) != 4 || len(m.queries) != 3 || m.logQL != 2 {
			t.Fatalf("read %d files, %d queries and %d log queries, want 4, 3 and 2", len(m.files), len(m.queries), m.logQL)
		}
		if got, want := sortedKeys(m.target), []string{"instance", "job", "route", "service"}; !slices.Equal(got, want) {
			t.Errorf("target labels = %q, want %q", got, want)
		}
		res := check(uses(m.queries), sampleRegistrations(t), m.target)
		var got []string
		for _, g := range res.gaps {
			got = append(got, g.file+" | "+g.where+" | "+g.metric+" | "+g.label)
		}
		sort.Strings(got)
		want := []string{
			"mon/dash.json | panel Rate | sample_requests_total | path",
			"mon/rules.yml | rule Slow | sample_duration_seconds_bucket | shard",
			"mon/rules.yml | rule Slow | sample_duration_seconds_bucket | zone",
		}
		if !slices.Equal(got, want) {
			t.Errorf("gaps:\n got %q\nwant %q", got, want)
		}
		if _, err := readMonitoring(fstest.MapFS{"mon/panel.libsonnet": {Data: []byte("{}")}}, "mon"); err == nil {
			t.Error("a file of a kind the test does not read passes without a word")
		}
	})

	t.Run("the scan on sample sources", func(t *testing.T) {
		src := `package sample

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"example.test/sample/names"
)

const prefix = "sample_"

var factory = promauto.With(nil)

var (
	a = factory.NewCounterVec(prometheus.CounterOpts{Name: prefix + "a_total"}, []string{"x", names.Label})
	b = promauto.NewGauge(prometheus.GaugeOpts{Namespace: "sample", Subsystem: "sub", Name: "b",
		ConstLabels: prometheus.Labels{"fixed": "1"}})
	c = prometheus.NewDesc(names.Metric, "h", []string{"adapter"}, prometheus.Labels{"zone": "z"})
	d = prometheus.NewDesc("sample_d", "h", nil, nil)
	e = prometheus.NewSummaryVec(prometheus.SummaryOpts{Name: "sample_e"}, []string{"op"})
)

func collect(ch chan<- prometheus.Metric) {
	ch <- prometheus.MustNewConstMetric(c, prometheus.GaugeValue, 1, "a")
	ch <- prometheus.MustNewConstHistogram(f, 1, 1, nil)
}

var f = prometheus.NewDesc("sample_f", "h", nil, nil)

func instruments(meter interface {
	Int64Counter(string) int
	Int64Histogram(string) int
}) {
	meter.Int64Counter("sample.decisions")
	meter.Int64Histogram("sample.latency_ms")
}
`
		names := `package names

const (
	Label  = "y"
	Metric = "sample_c"
)
`
		s, err := scanSources(fstest.MapFS{
			"metrics.go":         {Data: []byte(src)},
			"names/names.go":     {Data: []byte(names)},
			"metrics_test.go":    {Data: []byte("package sample\nvar x = prometheus.NewCounterVec(prometheus.CounterOpts{Name: \"in_a_test\"}, []string{\"l\"})\n")},
			"testdata/skip.go":   {Data: []byte("package skip\n")},
			"vendor/v/skip.go":   {Data: []byte("package v\n")},
			"other/unrelated.go": {Data: []byte("package other\nfunc NewGauge(n int) int { return n }\nvar g = NewGauge(1)\n")},
		}, "example.test/sample")
		if err != nil {
			t.Fatal(err)
		}
		if len(s.unread) > 0 {
			t.Fatalf("unread: %v", s.unread)
		}
		var got []string
		for _, r := range s.registrations {
			labels := strings.Join(r.labels, ",")
			if r.undeclared {
				labels = "?"
			}
			got = append(got, fmt.Sprintf("%s[%s]%d", r.name, labels, r.kind))
		}
		want := []string{
			"sample_a_total[x,y]0", "sample_c[adapter,zone]0", "sample_d[]3",
			"sample_decisions[?]0", "sample_e[op]2", "sample_f[]1",
			"sample_latency_ms[?]1", "sample_sub_b[fixed]0",
		}
		if !slices.Equal(got, want) {
			t.Errorf("registrations:\n got %q\nwant %q", got, want)
		}

		// What the scan cannot read fails, each by its place.
		for name, body := range map[string]string{
			"options in a variable":   "var o = prometheus.CounterOpts{Name: \"n\"}\nvar m = prometheus.NewCounterVec(o, []string{\"l\"})",
			"labels in a variable":    "var ls = []string{\"l\"}\nvar m = prometheus.NewCounterVec(prometheus.CounterOpts{Name: \"n\"}, ls)",
			"a name made at run time": "var m = prometheus.NewCounter(prometheus.CounterOpts{Name: name()})\nfunc name() string { return \"n\" }",
			"a Desc with a variable":  "var ls []string\nvar m = prometheus.NewDesc(\"n\", \"h\", ls, nil)",
		} {
			s, err := scanSources(fstest.MapFS{"m.go": {Data: []byte("package sample\n\nimport \"github.com/prometheus/client_golang/prometheus\"\n\n" + body + "\n")}}, "example.test/sample")
			if err != nil {
				t.Fatal(err)
			}
			if len(s.unread) == 0 {
				t.Errorf("%s: the scan reads it without a word, as %+v", name, s.registrations)
			}
		}
	})
}
