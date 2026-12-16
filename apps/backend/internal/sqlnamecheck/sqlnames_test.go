package sqlnamecheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The tests run in this package's directory, apps/backend/internal/sqlnamecheck.
const (
	backendDir    = "../.."
	migrationsDir = "../../migrations"
	internalDir   = ".."
)

// hole stands in a statement's text for a part the Go code adds at run time.
const hole = "\x00"

// ---------------------------------------------------------------------------
// Words of a statement
// ---------------------------------------------------------------------------

type kind int

const (
	kWord   kind = iota // a keyword or a name, bare or double-quoted
	kString             // a single-quoted value
	kValue              // a number or a numbered parameter
	kPunct              // any other single character
	kHole               // a part built at run time: a concatenated value or a format verb
)

type tok struct {
	kind       kind
	text       string // a bare word in lower case, a quoted name as written, a punctuation character
	quoted     bool
	start, end int
}

// is reports whether the token is one of the given keywords, written in lower case.
func (t tok) is(words ...string) bool {
	if t.kind != kWord || t.quoted {
		return false
	}
	for _, w := range words {
		if t.text == w {
			return true
		}
	}
	return false
}

func (t tok) punct(c string) bool { return t.kind == kPunct && t.text == c }

// formatVerb matches a Go format verb at the start of the text.
var formatVerb = regexp.MustCompile(`^%(\[\d+\])?[-+#0]*\d*(\.\d+)?[a-zA-Z]`)

func identStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

func identPart(c byte) bool { return identStart(c) || digit(c) }

// lex splits a statement into tokens. Comments are dropped, a single-quoted
// value is one token whatever it holds, and the delimiters of a dollar-quoted
// body are dropped so the body (a function, a DO block) is read as statements.
func lex(s string) []tok {
	var out []tok
	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '-' && i+1 < n && s[i+1] == '-':
			for i < n && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && s[i+1] == '*':
			if j := strings.Index(s[i+2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				i = n
			}
		case c == '\'':
			j := i + 1
			for j < n {
				if s[j] == '\'' {
					if j+1 < n && s[j+1] == '\'' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			if j < n {
				j++
			}
			out = append(out, tok{kind: kString, start: i, end: j})
			i = j
		case c == '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				i = n
				continue
			}
			out = append(out, tok{kind: kWord, text: s[i+1 : i+1+j], quoted: true, start: i, end: i + j + 2})
			i += j + 2
		case c == hole[0]:
			out = append(out, tok{kind: kHole, start: i, end: i + 1})
			i++
		case c == '%':
			if i+1 < n && s[i+1] == '%' {
				out = append(out, tok{kind: kPunct, text: "%", start: i, end: i + 2})
				i += 2
			} else if m := formatVerb.FindString(s[i:]); m != "" {
				out = append(out, tok{kind: kHole, start: i, end: i + len(m)})
				i += len(m)
			} else {
				out = append(out, tok{kind: kPunct, text: "%", start: i, end: i + 1})
				i++
			}
		case c == '$':
			j := i + 1
			for j < n && identPart(s[j]) {
				j++
			}
			switch {
			case j < n && s[j] == '$' && (j == i+1 || !digit(s[i+1])):
				i = j + 1 // a dollar-quote delimiter
			case j > i+1:
				out = append(out, tok{kind: kValue, start: i, end: j})
				i = j
			default:
				out = append(out, tok{kind: kPunct, text: "$", start: i, end: i + 1})
				i++
			}
		case identStart(c):
			j := i + 1
			for j < n && identPart(s[j]) {
				j++
			}
			out = append(out, tok{kind: kWord, text: strings.ToLower(s[i:j]), start: i, end: j})
			i = j
		case digit(c):
			j := i + 1
			for j < n && (identPart(s[j]) || s[j] == '.') {
				j++
			}
			out = append(out, tok{kind: kValue, start: i, end: j})
			i = j
		default:
			out = append(out, tok{kind: kPunct, text: string(c), start: i, end: i + 1})
			i++
		}
	}
	return out
}

// touchesHole reports whether the word at i has a run-time part written right
// against it, so the name the database sees is not the word in the source.
func touchesHole(toks []tok, i int) bool {
	if i > 0 && toks[i-1].kind == kHole && toks[i-1].end == toks[i].start {
		return true
	}
	return i+1 < len(toks) && toks[i+1].kind == kHole && toks[i+1].start == toks[i].end
}

// readName reads a name at i, with its schema when one is written. dynamic is
// set when any part of the name is built at run time.
func readName(toks []tok, i, hi int) (schemaName, name string, next int, dynamic, ok bool) {
	if i >= hi || (toks[i].kind != kWord && toks[i].kind != kHole) {
		return "", "", i, false, false
	}
	var parts []string
	next = i
	for {
		t := toks[next]
		if t.kind == kHole || touchesHole(toks, next) {
			dynamic = true
		}
		parts = append(parts, t.text)
		next++
		if next+1 < hi && toks[next].punct(".") && (toks[next+1].kind == kWord || toks[next+1].kind == kHole) {
			next++
			continue
		}
		break
	}
	name = parts[len(parts)-1]
	if len(parts) > 1 {
		schemaName = parts[len(parts)-2]
	}
	return schemaName, name, next, dynamic, true
}

// match returns the index of the parenthesis closing the one at i, or hi when
// it is not closed before hi.
func match(toks []tok, i, hi int) int {
	depth := 0
	for j := i; j < hi; j++ {
		switch {
		case toks[j].punct("("):
			depth++
		case toks[j].punct(")"):
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return hi
}

// splitTop splits tokens at the commas outside any parenthesis.
func splitTop(toks []tok) [][]tok {
	var parts [][]tok
	depth, start := 0, 0
	for i, t := range toks {
		switch {
		case t.punct("("):
			depth++
		case t.punct(")"):
			depth--
		case t.punct(",") && depth == 0:
			parts = append(parts, toks[start:i])
			start = i + 1
		}
	}
	return append(parts, toks[start:])
}

func skipWords(toks []tok, i, hi int, words ...string) int {
	for i < hi && toks[i].is(words...) {
		i++
	}
	return i
}

// ---------------------------------------------------------------------------
// Schema side: the migrations
// ---------------------------------------------------------------------------

type relation struct {
	columns map[string]bool
	// open is set when the migrations do not write the columns out (a table
	// made from a query or from another table's shape, a view).
	open bool
}

type schema map[string]*relation

// apply follows the statements of one migration that add, change or remove a
// table or a column.
func (s schema) apply(toks []tok) {
	n := len(toks)
	for i := 0; i < n; i++ {
		switch {
		case toks[i].is("create"):
			j := i + 1
			temporary := false
			for j < n && toks[j].is("or", "replace", "global", "local", "temp", "temporary", "unlogged", "recursive", "materialized") {
				if toks[j].is("temp", "temporary") {
					temporary = true
				}
				j++
			}
			if j >= n || !toks[j].is("table", "view") {
				continue
			}
			isTable := toks[j].is("table")
			j = skipWords(toks, j+1, n, "if", "not", "exists")
			_, name, next, dynamic, ok := readName(toks, j, n)
			if !ok || dynamic || temporary {
				continue
			}
			if _, standing := s[name]; standing && isTable {
				continue // a table that exists is left as it is
			}
			rel := &relation{columns: map[string]bool{}}
			if isTable && next < n && toks[next].punct("(") {
				closing := match(toks, next, n)
				for _, part := range splitTop(toks[next+1 : closing]) {
					switch {
					case len(part) == 0 || part[0].kind != kWord:
					case part[0].is("like"):
						rel.open = true
					case part[0].is("constraint", "primary", "unique", "check", "foreign", "exclude"):
					default:
						rel.columns[part[0].text] = true
					}
				}
				i = closing
			} else {
				rel.open = true
			}
			s[name] = rel
		case toks[i].is("alter") && i+1 < n && toks[i+1].is("table"):
			j := skipWords(toks, i+2, n, "if", "exists", "only")
			_, name, next, dynamic, ok := readName(toks, j, n)
			if !ok || dynamic {
				continue
			}
			end, depth := next, 0
			for ; end < n; end++ {
				if toks[end].punct("(") {
					depth++
				} else if toks[end].punct(")") {
					depth--
				} else if toks[end].punct(";") && depth <= 0 {
					break
				}
			}
			for _, action := range splitTop(toks[next:end]) {
				name = s.alter(name, action)
			}
			i = end
		case toks[i].is("drop"):
			j := skipWords(toks, i+1, n, "materialized")
			if j >= n || !toks[j].is("table", "view") {
				continue
			}
			j = skipWords(toks, j+1, n, "if", "exists")
			for {
				_, name, next, dynamic, ok := readName(toks, j, n)
				if !ok {
					break
				}
				if !dynamic {
					delete(s, name)
				}
				if next < n && toks[next].punct(",") {
					j = next + 1
					continue
				}
				break
			}
		}
	}
}

// alter follows one action of an ALTER TABLE and returns the table's name
// after it.
func (s schema) alter(name string, a []tok) string {
	rel := s[name]
	if rel == nil || len(a) < 2 {
		return name
	}
	n := len(a)
	switch {
	case a[0].is("add"):
		k := 1
		if a[k].is("column") {
			k++
		} else if a[k].is("constraint", "primary", "unique", "check", "foreign", "exclude") {
			return name
		}
		k = skipWords(a, k, n, "if", "not", "exists")
		if k < n && a[k].kind == kWord {
			rel.columns[a[k].text] = true
		}
	case a[0].is("drop"):
		k := 1
		if a[k].is("column") {
			k++
		} else if a[k].is("constraint") {
			return name
		}
		k = skipWords(a, k, n, "if", "exists")
		if k < n && a[k].kind == kWord {
			delete(rel.columns, a[k].text)
		}
	case a[0].is("rename"):
		switch {
		case a[1].is("constraint"):
		case a[1].is("to"):
			if n > 2 && a[2].kind == kWord {
				delete(s, name)
				s[a[2].text] = rel
				return a[2].text
			}
		default:
			k := skipWords(a, 1, 2, "column")
			if k+2 < n && a[k].kind == kWord && a[k+1].is("to") && a[k+2].kind == kWord {
				delete(rel.columns, a[k].text)
				rel.columns[a[k+2].text] = true
			}
		}
	}
	return name
}

// migrationFiles lists the migrations in the order cmd/migrate applies them:
// every .sql file of the folder but the consolidated schema, by file name.
func migrationFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") || strings.HasPrefix(e.Name(), "V1__consolidated") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

// runnerFiles are the two programs that apply the migrations, as paths from
// apps/backend. Each creates the table it records applied migrations in before
// it applies the first file, so that table stands after the migrations though
// no migration file creates it.
var runnerFiles = []string{"cmd/migrate/main.go", "cmd/server/main.go"}

// runnerTables reads the tables the migration runners create for themselves
// out of their source. A table's columns are those every runner that creates
// it gives it, since either may have created it.
func runnerTables(t *testing.T) schema {
	t.Helper()
	merged := schema{}
	for _, name := range runnerFiles {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filepath.Join(backendDir, filepath.FromSlash(name)), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("reading the migration runner %s: %v", name, err)
		}
		own := schema{}
		texts, _ := literalTexts(fset, file)
		for _, text := range texts {
			if toks := lex(text); len(toks) > 0 && toks[0].is("create") {
				own.apply(toks)
			}
		}
		for table, rel := range own {
			before := merged[table]
			if before == nil {
				merged[table] = rel
				continue
			}
			for column := range before.columns {
				if !rel.columns[column] {
					delete(before.columns, column)
				}
			}
			before.open = before.open || rel.open
		}
	}
	return merged
}

// schemaAfter applies the migrations of a folder in their order and returns
// the tables they leave standing, with the number of files read.
func schemaAfter(dir string) (schema, int, error) {
	names, err := migrationFiles(dir)
	if err != nil {
		return nil, 0, err
	}
	s := schema{}
	for _, name := range names {
		text, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, 0, err
		}
		s.apply(lex(string(text)))
	}
	return s, len(names), nil
}

func migratedSchema(t *testing.T) schema {
	t.Helper()
	s, files, err := schemaAfter(migrationsDir)
	if err != nil {
		t.Fatalf("reading the migrations: %v", err)
	}
	if len(s) == 0 {
		t.Fatalf("the %d migration files under apps/backend/migrations leave no table standing: nothing to hold the code against", files)
	}
	for table, rel := range runnerTables(t) {
		if s[table] == nil {
			s[table] = rel
		}
	}
	return s
}

// ---------------------------------------------------------------------------
// Code side: the statements in the Go files
// ---------------------------------------------------------------------------

type statement struct {
	file string // path from apps/backend
	line int
	toks []tok
}

// isStatement reports whether a string's text is a statement that reads or
// writes rows, by its first words.
func isStatement(toks []tok) bool {
	n := len(toks)
	i := 0
	for i < n && toks[i].punct("(") {
		i++
	}
	if i+1 >= n {
		return false
	}
	next := toks[i+1]
	switch {
	case toks[i].is("insert"):
		return next.is("into")
	case toks[i].is("delete"):
		return next.is("from")
	case toks[i].is("update"):
		if next.kind != kWord && next.kind != kHole {
			return false
		}
		for _, t := range toks[i+2:] {
			if t.is("set") {
				return true
			}
		}
		return false
	case toks[i].is("select"):
		return true
	case toks[i].is("with"):
		return len(definedNames(toks[i:])) > 0
	}
	return false
}

// statementsIn returns the statements a string's text holds: the text itself
// when it is a statement; the text itself when it is the rest of a statement
// from its FROM on, which the code joins to a column list written elsewhere;
// otherwise each sub-select written in it, as a condition the code appends to
// a statement holds one.
func statementsIn(text string, toks []tok) [][]tok {
	if isStatement(toks) {
		return [][]tok{toks}
	}
	if len(toks) > 1 && toks[0].is("from") && text[toks[0].start:toks[0].end] == "FROM" &&
		(toks[1].kind == kWord || toks[1].kind == kHole) {
		return [][]tok{toks}
	}
	var out [][]tok
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].punct("(") && toks[i+1].is("select") {
			closing := match(toks, i, len(toks))
			out = append(out, toks[i+1:closing])
			i = closing
		}
	}
	return out
}

// definedNames returns the names a statement gives its own WITH queries.
func definedNames(toks []tok) map[string]bool {
	defined := map[string]bool{}
	n := len(toks)
	for i := 0; i < n; i++ {
		if !toks[i].is("with") {
			continue
		}
		j := skipWords(toks, i+1, n, "recursive")
		for j < n && toks[j].kind == kWord {
			k := j + 1
			if k < n && toks[k].punct("(") {
				k = match(toks, k, n) + 1
			}
			if k >= n || !toks[k].is("as") {
				break
			}
			k = skipWords(toks, k+1, n, "not", "materialized")
			if k >= n || !toks[k].punct("(") {
				break
			}
			defined[toks[j].text] = true
			k = match(toks, k, n) + 1
			if k >= n || !toks[k].punct(",") {
				break
			}
			j = k + 1
		}
	}
	return defined
}

type insert struct {
	table   string
	columns []string
	dynamic bool // the table or a column of the list is built at run time
}

// reading is what one statement names.
type reading struct {
	tables       []string // after FROM, JOIN, INSERT INTO, UPDATE and DELETE FROM
	dynamicTable bool     // a table's name is built at run time
	inserts      []insert // each INSERT INTO with a column list
}

type reader struct {
	toks    []tok
	defined map[string]bool
	out     reading
}

func read(toks []tok) reading {
	r := &reader{toks: toks, defined: definedNames(toks)}
	r.scan(0, len(toks), "")
	return r.out
}

// catalog reports whether a name is one of the database's own relations.
func catalog(schemaName, name string) bool {
	if schemaName == "information_schema" || schemaName == "pg_catalog" {
		return true
	}
	return schemaName == "" && strings.HasPrefix(name, "pg_")
}

// scan reads one parenthesis level. opener is the word written before the
// parenthesis that opened it.
func (r *reader) scan(lo, hi int, opener string) {
	toks := r.toks
	for i := lo; i < hi; i++ {
		t := toks[i]
		switch {
		case t.punct("("):
			closing := match(toks, i, hi)
			word := ""
			if i > 0 && toks[i-1].kind == kWord && !toks[i-1].quoted {
				word = toks[i-1].text
			}
			r.scan(i+1, closing, word)
			i = closing
		case t.is("from"):
			// EXTRACT(x FROM y) and its like, and IS DISTINCT FROM, name no table.
			if opener == "extract" || opener == "substring" || opener == "trim" || opener == "overlay" {
				continue
			}
			if i > lo && toks[i-1].is("distinct") {
				continue
			}
			i = r.fromList(i+1, hi) - 1
		case t.is("join"):
			i = r.item(i+1, hi) - 1
		case t.is("into") && i > lo && toks[i-1].is("insert"):
			i = r.insert(i+1, hi) - 1
		case t.is("update"):
			// FOR UPDATE, FOR NO KEY UPDATE and DO UPDATE SET name no table.
			if i > lo && toks[i-1].is("for", "key", "do", "on") {
				continue
			}
			j := skipWords(toks, i+1, hi, "only")
			if j < hi && toks[j].is("set") {
				continue
			}
			_, next := r.table(j, hi)
			i = next - 1
		}
	}
}

// table reads a table's name at i and records it unless the statement defines
// the name itself or the name is the database's own.
func (r *reader) table(i, hi int) (name string, next int) {
	schemaName, name, next, dynamic, ok := readName(r.toks, i, hi)
	if !ok {
		return "", i
	}
	if dynamic {
		r.out.dynamicTable = true
		return "", next
	}
	if catalog(schemaName, name) || (schemaName == "" && r.defined[name]) {
		return "", next
	}
	if schemaName != "" && schemaName != "public" {
		name = schemaName + "." + name
	}
	r.out.tables = append(r.out.tables, name)
	return name, next
}

func (r *reader) fromList(i, hi int) int {
	for {
		next := r.item(i, hi)
		if next > i && next < hi && r.toks[next].punct(",") {
			i = next + 1
			continue
		}
		if next < i {
			return i
		}
		return next
	}
}

// item reads one entry of a FROM list or the entry after JOIN: a table, a
// sub-select or a function call, each with the alias written after it.
func (r *reader) item(i, hi int) int {
	toks := r.toks
	i = skipWords(toks, i, hi, "lateral", "only")
	if i >= hi {
		return i
	}
	switch t := toks[i]; {
	case t.punct("("):
		closing := match(toks, i, hi)
		r.scan(i+1, closing, "")
		return r.alias(closing+1, hi)
	case t.kind == kWord && i+1 < hi && toks[i+1].punct("(") && !touchesHole(toks, i):
		// A function where a table would be: its rows are not a table's.
		closing := match(toks, i+1, hi)
		r.scan(i+2, closing, t.text)
		return r.alias(closing+1, hi)
	case t.kind == kWord || t.kind == kHole:
		_, next := r.table(i, hi)
		return r.alias(next, hi)
	}
	return i
}

// clauseWords are the words that follow a table without being its alias.
var clauseWords = []string{
	"where", "join", "inner", "left", "right", "full", "cross", "natural", "on", "using",
	"group", "order", "limit", "offset", "having", "union", "intersect", "except", "for",
	"returning", "set", "window", "fetch", "tablesample", "with", "values", "select",
}

// alias steps over the alias written after a table, a sub-select or a function.
func (r *reader) alias(i, hi int) int {
	toks := r.toks
	if i+1 < hi && toks[i].is("with") && toks[i+1].is("ordinality") {
		i += 2
	}
	named := false
	if i < hi && toks[i].is("as") {
		i++
		if i < hi && toks[i].kind == kWord {
			i++
			named = true
		}
	} else if i < hi && toks[i].kind == kWord && !toks[i].is(clauseWords...) {
		i++
		named = true
	}
	if named && i < hi && toks[i].punct("(") {
		i = match(toks, i, hi) + 1 // the alias's own column names
	}
	return i
}

// insert reads the table after INSERT INTO and its column list.
func (r *reader) insert(i, hi int) int {
	toks := r.toks
	_, _, after, dynamic, ok := readName(toks, i, hi)
	if !ok {
		return i
	}
	name, _ := r.table(i, hi)
	ins := insert{table: name, dynamic: dynamic}
	next := after
	if next+1 < hi && toks[next].is("as") {
		next += 2
	}
	if next >= hi || !toks[next].punct("(") {
		return next
	}
	closing := match(toks, next, hi)
	if next+1 < closing && toks[next+1].is("select", "with", "values") {
		return next // rows from a query in parentheses, not a column list
	}
	for _, part := range splitTop(toks[next+1 : closing]) {
		if len(part) == 1 && part[0].kind == kWord && !touchesHole(toks, indexOf(toks, part[0])) {
			ins.columns = append(ins.columns, part[0].text)
		} else {
			ins.dynamic = true
		}
	}
	if name != "" || ins.dynamic {
		r.out.inserts = append(r.out.inserts, ins)
	}
	return closing + 1
}

// indexOf finds a token of the statement by where it starts.
func indexOf(toks []tok, t tok) int {
	return sort.Search(len(toks), func(i int) bool { return toks[i].start >= t.start })
}

// literalTexts returns the text of each string in a file. Strings joined with
// + are one text, with a hole where a part is not a string in the source.
func literalTexts(fset *token.FileSet, file *ast.File) (texts []string, lines []int) {
	tags := map[*ast.BasicLit]bool{}
	add := func(text string, pos token.Pos) {
		texts = append(texts, text)
		lines = append(lines, fset.Position(pos).Line)
	}
	value := func(lit *ast.BasicLit) (string, bool) {
		if lit.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(lit.Value)
		return v, err == nil
	}
	var operands func(e ast.Expr, out []ast.Expr) []ast.Expr
	operands = func(e ast.Expr, out []ast.Expr) []ast.Expr {
		switch x := e.(type) {
		case *ast.ParenExpr:
			return operands(x.X, out)
		case *ast.BinaryExpr:
			if x.Op == token.ADD {
				return operands(x.Y, operands(x.X, out))
			}
		}
		return append(out, e)
	}
	var visit func(n ast.Node)
	visit = func(n ast.Node) {
		ast.Inspect(n, func(x ast.Node) bool {
			switch e := x.(type) {
			case *ast.ImportSpec:
				return false
			case *ast.Field:
				if e.Tag != nil {
					tags[e.Tag] = true
				}
			case *ast.BinaryExpr:
				if e.Op != token.ADD {
					return true
				}
				ops := operands(e, nil)
				var b strings.Builder
				var rest []ast.Expr
				found := false
				for _, op := range ops {
					if lit, isLit := op.(*ast.BasicLit); isLit {
						if v, isString := value(lit); isString {
							b.WriteString(v)
							found = true
							continue
						}
					}
					b.WriteString(hole)
					rest = append(rest, op)
				}
				if !found {
					return true
				}
				add(b.String(), e.Pos())
				for _, op := range rest {
					visit(op)
				}
				return false
			case *ast.BasicLit:
				if v, isString := value(e); isString && !tags[e] {
					add(v, e.Pos())
				}
			}
			return true
		})
	}
	visit(file)
	return texts, lines
}

// codeStatements reads the statements in the non-test Go files under
// apps/backend/internal.
func codeStatements(t *testing.T) []statement {
	t.Helper()
	var out []statement
	files := 0
	err := filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != internalDir && (name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
		files++
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		root, err := filepath.Abs(backendDir)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return err
		}
		texts, lines := literalTexts(fset, file)
		for i, text := range texts {
			for _, toks := range statementsIn(text, lex(text)) {
				out = append(out, statement{file: filepath.ToSlash(rel), line: lines[i], toks: toks})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reading the Go files under apps/backend/internal: %v", err)
	}
	if len(out) == 0 {
		t.Fatalf("the %d non-test Go files under apps/backend/internal hold no SQL statement: nothing was checked", files)
	}
	return out
}

// ---------------------------------------------------------------------------
// The gap list
// ---------------------------------------------------------------------------

// holdGaps fails for a mismatch the list does not hold and for a listed entry
// that is no longer a mismatch. where gives a line of the file for each
// mismatch found.
func holdGaps(t *testing.T, what, listName string, listed []gap, found map[gap]int) {
	t.Helper()
	known := map[gap]bool{}
	for _, g := range listed {
		if known[g] {
			t.Errorf("%s holds {%q, %q} twice: one entry each", listName, g.file, g.name)
		}
		known[g] = true
	}
	var unlisted, mended []gap
	for g := range found {
		if !known[g] {
			unlisted = append(unlisted, g)
		}
	}
	for g := range known {
		if _, still := found[g]; !still {
			mended = append(mended, g)
		}
	}
	order := func(gs []gap) {
		sort.Slice(gs, func(i, j int) bool {
			if gs[i].file != gs[j].file {
				return gs[i].file < gs[j].file
			}
			return gs[i].name < gs[j].name
		})
	}
	order(unlisted)
	order(mended)
	for _, g := range unlisted {
		t.Errorf("%s:%d names %s %s, which the migrations under apps/backend/migrations do not leave standing: mend the statement or add the migration (or, for a gap known today, add {%q, %q} to %s in gaps.go)",
			g.file, found[g], what, g.name, g.file, g.name, listName)
	}
	for _, g := range mended {
		t.Errorf("%s in gaps.go holds {%q, %q}, which is no longer a mismatch: delete the entry", listName, g.file, g.name)
	}
}

// ---------------------------------------------------------------------------
// The tests
// ---------------------------------------------------------------------------

// TestSQLTablesAreMigrated holds every table the backend's statements name
// after FROM, JOIN, INSERT INTO, UPDATE or DELETE FROM against the tables the
// migrations leave standing.
func TestSQLTablesAreMigrated(t *testing.T) {
	migrated := migratedSchema(t)
	statements := codeStatements(t)

	found := map[gap]int{}
	checked, leftOut := 0, 0
	for _, st := range statements {
		r := read(st.toks)
		if r.dynamicTable {
			leftOut++
			continue
		}
		for _, table := range r.tables {
			checked++
			if migrated[table] == nil {
				g := gap{file: st.file, name: table}
				if _, seen := found[g]; !seen {
					found[g] = st.line
				}
			}
		}
	}
	t.Logf("read %d SQL statements against %d migrated tables, checked %d table names, left out %d statements whose table name is built at run time",
		len(statements), len(migrated), checked, leftOut)
	if checked == 0 {
		t.Errorf("no table name was checked in %d statements: the test read nothing it could hold against the migrations", len(statements))
	}
	holdGaps(t, "table", "tableGaps", tableGaps, found)
}

// TestSQLInsertColumnsAreMigrated holds every column in the column list of an
// INSERT INTO against the columns the migrations leave on that table.
func TestSQLInsertColumnsAreMigrated(t *testing.T) {
	migrated := migratedSchema(t)
	statements := codeStatements(t)

	found := map[gap]int{}
	lists, checked, leftOut, unmigrated := 0, 0, 0, 0
	for _, st := range statements {
		dynamic := false
		for _, ins := range read(st.toks).inserts {
			lists++
			rel := migrated[ins.table]
			switch {
			case ins.dynamic:
				dynamic = true
			case rel == nil || rel.open:
				unmigrated++ // TestSQLTablesAreMigrated holds the table's name
			default:
				for _, column := range ins.columns {
					checked++
					if !rel.columns[column] {
						g := gap{file: st.file, name: ins.table + "." + column}
						if _, seen := found[g]; !seen {
							found[g] = st.line
						}
					}
				}
			}
		}
		if dynamic {
			leftOut++
		}
	}
	t.Logf("read %d SQL statements against %d migrated tables, %d column lists of an insert among them, checked %d column names, left out %d statements whose table or column name is built at run time, and %d column lists of a table the migrations do not leave standing",
		len(statements), len(migrated), lists, checked, leftOut, unmigrated)
	if checked == 0 {
		t.Errorf("no column name was checked in %d statements: the test read nothing it could hold against the migrations", len(statements))
	}
	holdGaps(t, "column", "insertColumnGaps", insertColumnGaps, found)
}

// TestReaderOnSamples holds the two readers against samples kept under
// testdata, where each construct the tests above depend on is written once:
// the migrations there rename and drop, which the real ones may not do today.
func TestReaderOnSamples(t *testing.T) {
	s, files, err := schemaAfter(filepath.Join("testdata", "migrations"))
	if err != nil || files != 2 {
		t.Fatalf("reading the sample migrations: %d files, %v", files, err)
	}
	got := map[string]string{}
	for name, rel := range s {
		var columns []string
		for column := range rel.columns {
			columns = append(columns, column)
		}
		sort.Strings(columns)
		got[name] = strings.Join(columns, " ")
		if rel.open {
			t.Errorf("sample table %s: its columns are written out, the reader says they are not", name)
		}
	}
	want := map[string]string{
		"widgets": "Label colour id in_block name price size",
		"gizmos":  "id new_name weight",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the sample migrations leave\n  %v\nthe reader worked out\n  %v", want, got)
	}

	text, err := os.ReadFile(filepath.Join("testdata", "statements.txt"))
	if err != nil {
		t.Fatalf("reading the sample statements: %v", err)
	}
	blocks := strings.Split("\n"+string(text), "\n== ")[1:]
	if len(blocks) == 0 {
		t.Fatal("testdata/statements.txt holds no sample statement")
	}
	for _, block := range blocks {
		header, body, _ := strings.Cut(block, "\n")
		body = strings.ReplaceAll(body, "{hole}", hole)
		found := statementsIn(body, lex(body))
		if len(found) != 1 {
			t.Errorf("sample %q: read as %d statements, want 1", header, len(found))
			continue
		}
		r := read(found[0])
		said := "tables: " + strings.Join(r.tables, " ")
		if r.dynamicTable {
			said = "left out"
		}
		for _, ins := range r.inserts {
			if ins.dynamic {
				said += " ; insert left out"
			} else {
				said += " ; insert: " + ins.table + "(" + strings.Join(ins.columns, " ") + ")"
			}
		}
		if strings.TrimSpace(said) != strings.TrimSpace(header) {
			t.Errorf("sample statement\n%s\nwant %q\n got %q", strings.TrimSpace(body), strings.TrimSpace(header), strings.TrimSpace(said))
		}
	}
}
