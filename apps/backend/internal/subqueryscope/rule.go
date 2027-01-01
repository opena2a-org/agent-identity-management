package subqueryscope

import "maps"

// node is a token, or a parenthesis with what stands inside it.
type node struct {
	tok
	paren    bool
	children []node
}

// tree groups tokens by their parentheses. A closing parenthesis with no
// opening one (a text that is the rest of a statement) ends a part, and each
// part is returned on its own, as is each statement ended by a semicolon. An
// opening one that is not closed runs to the end of the text.
func tree(toks []tok) [][]node {
	var parts [][]node
	stack := [][]node{nil}
	closeTop := func() {
		children := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		stack[len(stack)-1] = append(stack[len(stack)-1], node{paren: true, children: children})
	}
	for _, t := range toks {
		switch {
		case t.punct("("):
			stack = append(stack, nil)
		case t.punct(")") && len(stack) > 1:
			closeTop()
		case len(stack) == 1 && (t.punct(")") || t.punct(";")):
			parts = append(parts, stack[0])
			stack[0] = nil
		default:
			stack[len(stack)-1] = append(stack[len(stack)-1], node{tok: t})
		}
	}
	for len(stack) > 1 {
		closeTop()
	}
	return append(parts, stack[0])
}

func (n node) is(words ...string) bool { return !n.paren && n.tok.is(words...) }
func (n node) isPunct(c string) bool   { return !n.paren && n.tok.punct(c) }
func (n node) isWord() bool            { return !n.paren && n.kind == kWord }

// at returns the node at i, or an empty one past the end.
func at(nodes []node, i int) node {
	if i < len(nodes) {
		return nodes[i]
	}
	return node{tok: tok{kind: kPunct}}
}

// holdsQuery reports whether the node is a parenthesis with a query in it.
func holdsQuery(n node) bool { return n.paren && at(n.children, 0).is("select", "with") }

// find returns the index of the first of the words at or after i, outside any
// parenthesis, or the number of nodes when there is none.
func find(nodes []node, i int, words ...string) int {
	for ; i < len(nodes); i++ {
		if nodes[i].is(words...) {
			return i
		}
	}
	return len(nodes)
}

// unscoped is a nested select that reads an organization-scoped table with no
// predicate on its organization_id.
type unscoped struct {
	kind  string // the form of the nested select
	table string
}

// ruler holds one text to the rule.
type ruler struct {
	tables   map[string]bool // the organization-scoped ones
	nested   int             // nested selects read
	unscoped []unscoped
}

func (r *ruler) text(toks []tok) {
	for _, part := range tree(toks) {
		r.query(part, nil, "")
	}
}

// query reads a query, a statement or a piece of one. form names the nested
// select it is, and is empty for an outermost one. defined holds the names of
// the WITH queries that can be seen from here.
func (r *ruler) query(nodes []node, defined map[string]bool, form string) {
	nodes, defined = r.with(nodes, defined)
	var arms [][]node
	start := 0
	for i := range nodes {
		if nodes[i].is("union", "intersect", "except") {
			arms = append(arms, nodes[start:i])
			start = i + 1
			if at(nodes, start).is("all", "distinct") {
				start++
			}
		}
	}
	arms = append(arms, nodes[start:])
	for _, arm := range arms {
		switch {
		case len(arms) == 1:
			r.level(arm, defined, form)
		case len(arm) > 0 && holdsQuery(arm[0]):
			r.level(arm, defined, "") // the arm is the query in the parenthesis
		case len(arm) > 0:
			r.level(arm, defined, "UNION arm")
		}
	}
}

// with reads the bodies of a WITH clause and returns what is left without it.
func (r *ruler) with(nodes []node, defined map[string]bool) ([]node, map[string]bool) {
	for i := range nodes {
		if !nodes[i].is("with") {
			continue
		}
		j := i + 1
		recursive := at(nodes, j).is("recursive")
		if recursive {
			j++
		}
		seen := maps.Clone(defined)
		if seen == nil {
			seen = map[string]bool{}
		}
		found := false
		for at(nodes, j).isWord() {
			name := nodes[j].text
			k := j + 1
			if at(nodes, k).paren {
				k++ // the query's own column names
			}
			if !at(nodes, k).is("as") {
				break
			}
			k++
			for at(nodes, k).is("not", "materialized") {
				k++
			}
			if !at(nodes, k).paren {
				break
			}
			found = true
			if recursive {
				seen[name] = true
			}
			r.query(nodes[k].children, seen, "WITH body")
			seen[name] = true
			j = k + 1
			if !at(nodes, j).isPunct(",") {
				break
			}
			j++
		}
		if found {
			rest := append(append([]node{}, nodes[:i]...), nodes[j:]...)
			return rest, seen
		}
	}
	return nodes, defined
}

// source is one entry of a level's FROM clause.
type source struct {
	table string // empty for a sub-select, a function, a WITH query or a name built at run time
	alias string // the name its columns are written with
}

// condition is an expression of which every row read makes the parts joined by
// AND true: the WHERE clause, or an ON clause for the sources it filters.
type condition struct {
	expr    []node
	filters func(source int) bool
}

type level struct {
	defined    map[string]bool
	sources    []source
	conditions []condition
}

// clauseWords are the words that end a FROM clause, a WHERE or an ON.
var clauseWords = []string{
	"where", "group", "order", "having", "limit", "offset", "window", "fetch", "for",
	"returning", "on", "set", "values", "select",
}

// joins reports whether a join is written at i. LEFT and RIGHT before a
// parenthesis are functions.
func joins(nodes []node, i int) bool {
	n := at(nodes, i)
	return n.is("join", "inner", "full", "cross", "natural") || (n.is("left", "right") && !at(nodes, i+1).paren)
}

// level reads one SELECT (or the one UPDATE, DELETE or INSERT of a WITH body)
// without the nested selects in it, then reads those.
func (r *ruler) level(nodes []node, defined map[string]bool, form string) {
	if form != "" {
		r.nested++
		l := &level{defined: defined}
		if at(nodes, 0).is("update") {
			// The row an UPDATE changes is not read by FROM or JOIN; its name
			// is kept so that it is not taken for an outer one.
			l.sources = append(l.sources, source{alias: l.target(nodes)})
		}
		for i := 0; i < len(nodes); i++ {
			if nodes[i].is("from") && !(i > 0 && nodes[i-1].is("distinct")) {
				i = l.from(nodes, i+1) - 1
			} else if nodes[i].is("where") {
				end := find(nodes, i+1, clauseWords...)
				l.conditions = append(l.conditions, condition{nodes[i+1 : end], func(int) bool { return true }})
				i = end - 1
			}
		}
		for i, src := range l.sources {
			if r.tables[src.table] && !r.scoped(l, i) {
				r.unscoped = append(r.unscoped, unscoped{form, src.table})
			}
		}
	}
	r.inside(nodes, defined)
}

// inside reads the nested selects in the parentheses of a level.
func (r *ruler) inside(nodes []node, defined map[string]bool) {
	for _, n := range nodes {
		if holdsQuery(n) {
			r.query(n.children, defined, "subquery")
		} else if n.paren {
			// An arm of a UNION may open with a parenthesis of its own.
			if find(n.children, 0, "union", "intersect", "except") < len(n.children) {
				r.query(n.children, defined, "subquery")
			} else {
				r.inside(n.children, defined)
			}
		}
	}
}

// target returns the name the columns of an UPDATE's table are written with.
func (l *level) target(nodes []node) string {
	i := 1
	if at(nodes, i).is("only") {
		i++
	}
	_, alias, _ := l.named(nodes, i)
	return alias
}

// named reads a table's name at i and the alias after it.
func (l *level) named(nodes []node, i int) (table, alias string, next int) {
	qualified := false
	for at(nodes, i+1).isPunct(".") {
		qualified = qualified || nodes[i].text != "public"
		i += 2
	}
	n := at(nodes, i)
	if n.isWord() {
		alias = n.text
		if !qualified && !l.defined[n.text] {
			table = n.text
		}
	}
	if given, next := readAlias(nodes, i+1); given != "" {
		return table, given, next
	}
	return table, alias, i + 1
}

// readAlias reads the alias written after a table, a sub-select or a function.
func readAlias(nodes []node, i int) (alias string, next int) {
	if at(nodes, i).is("with") && at(nodes, i+1).is("ordinality") {
		i += 2
	}
	if at(nodes, i).is("as") {
		i++
	} else if n := at(nodes, i); n.is(clauseWords...) || joins(nodes, i) || n.is("using", "tablesample") {
		return "", i
	}
	if !at(nodes, i).isWord() {
		return "", i
	}
	alias = nodes[i].text
	i++
	if at(nodes, i).paren {
		i++ // the alias's own column names
	}
	return alias, i
}

// from reads a FROM clause from i on and returns where it ends. The tables of
// a DELETE's USING are read as entries of its FROM.
func (l *level) from(nodes []node, i int) int {
	clause := len(l.sources) // the clause's first source
	i = l.item(nodes, i)
	for i < len(nodes) {
		n := nodes[i]
		switch {
		case n.isPunct(","), n.is("using") && !at(nodes, i+1).paren:
			clause = len(l.sources)
			i = l.item(nodes, i+1)
		case joins(nodes, i):
			side := "inner"
			for joins(nodes, i) || at(nodes, i).is("outer") {
				if nodes[i].is("left", "right", "full") {
					side = nodes[i].text
				}
				i++
				if nodes[i-1].is("join") {
					break
				}
			}
			joined := len(l.sources)
			i = l.item(nodes, i)
			after := len(l.sources)
			if !at(nodes, i).is("on") {
				continue
			}
			end := i + 1
			for end < len(nodes) && !joins(nodes, end) && !nodes[end].isPunct(",") && !nodes[end].is(clauseWords...) {
				end++
			}
			// An outer join keeps the rows of its own side that the ON clause
			// does not match, so the clause filters the other side only.
			first := clause
			l.conditions = append(l.conditions, condition{nodes[i+1 : end], func(s int) bool {
				left, right := s >= first && s < joined, s >= joined && s < after
				return (left && (side == "inner" || side == "right")) || (right && (side == "inner" || side == "left"))
			}})
			i = end
		case n.paren: // USING (columns), TABLESAMPLE's argument
			i++
		case n.is("using", "tablesample"):
			i++
		default:
			if n.is(clauseWords...) || !n.isWord() {
				return i
			}
			i++
		}
	}
	return i
}

// item reads one entry of a FROM clause at i and returns where it ends.
func (l *level) item(nodes []node, i int) int {
	for at(nodes, i).is("lateral", "only") {
		i++
	}
	n := at(nodes, i)
	switch {
	case i >= len(nodes):
		return i
	case holdsQuery(n):
		alias, next := readAlias(nodes, i+1)
		l.sources = append(l.sources, source{alias: alias})
		return next
	case n.paren: // a join in parentheses
		l.from(n.children, 0)
		_, next := readAlias(nodes, i+1)
		return next
	case n.isWord() && at(nodes, i+1).paren: // a function's rows
		alias, next := readAlias(nodes, i+2)
		if alias == "" {
			alias = n.text
		}
		l.sources = append(l.sources, source{alias: alias})
		return next
	case n.isWord() || n.kind == kHole:
		table, alias, next := l.named(nodes, i)
		l.sources = append(l.sources, source{table, alias})
		return next
	}
	return i
}

// scoped reports whether a condition that filters the source holds the
// predicate: organization_id = a bind parameter or an outer organization_id.
func (r *ruler) scoped(l *level, i int) bool {
	for _, c := range l.conditions {
		if !c.filters(i) {
			continue
		}
		for _, part := range conjuncts(c.expr) {
			eq := -1
			for k, n := range part {
				if n.isPunct("=") {
					eq = k
				}
			}
			if eq < 0 {
				continue
			}
			left, right := readOperand(part[:eq]), readOperand(part[eq+1:])
			if (r.own(l, i, left) && l.outer(right)) || (r.own(l, i, right) && l.outer(left)) {
				return true
			}
		}
	}
	return false
}

// conjuncts returns the parts of an expression joined by AND, through
// parentheses. It returns none for an expression with an OR, where no one part
// holds for every row. A CASE is kept whole.
func conjuncts(expr []node) [][]node {
	if find(expr, 0, "or") < len(expr) {
		return nil
	}
	var parts [][]node
	add := func(part []node) {
		if len(part) == 1 && part[0].paren && !holdsQuery(part[0]) {
			parts = append(parts, conjuncts(part[0].children)...)
			return
		}
		parts = append(parts, part)
	}
	start, cases := 0, 0
	for i, n := range expr {
		switch {
		case n.is("case"):
			cases++
		case n.is("end"):
			cases--
		case n.is("and") && cases == 0:
			add(expr[start:i])
			start = i + 1
		}
	}
	add(expr[start:])
	return parts
}

// operand is one side of a comparison, when it is a bind parameter or an
// organization_id column and nothing else.
type operand struct {
	bind, column bool
	qualifier    string
}

func readOperand(nodes []node) operand {
	// A cast: a second colon and a type's name.
	if n := len(nodes); n > 3 && nodes[n-3].isPunct(":") && nodes[n-2].isPunct(":") && nodes[n-1].isWord() {
		nodes = nodes[:n-3]
	}
	n := len(nodes)
	switch {
	case n == 1 && !nodes[0].paren && nodes[0].kind == kBind:
		return operand{bind: true}
	case n == 0 || !nodes[n-1].isWord() || nodes[n-1].text != organizationColumn:
		return operand{}
	case n == 1:
		return operand{column: true}
	case n == 3 && nodes[0].isWord() && nodes[1].isPunct("."):
		return operand{column: true, qualifier: nodes[0].text}
	}
	return operand{}
}

// own reports whether the operand is the source's own organization_id. One
// written without a qualifier is, when no other table of the level has one.
func (r *ruler) own(l *level, i int, o operand) bool {
	if !o.column {
		return false
	}
	if o.qualifier != "" {
		return o.qualifier == l.sources[i].alias
	}
	for k, src := range l.sources {
		if k != i && r.tables[src.table] {
			return false
		}
	}
	return true
}

// outer reports whether the operand is a bind parameter or the organization_id
// of a name this level does not define, which is then a name outside it.
func (l *level) outer(o operand) bool {
	if o.bind {
		return true
	}
	if !o.column || o.qualifier == "" {
		return false
	}
	for _, src := range l.sources {
		if src.alias == o.qualifier {
			return false
		}
	}
	return true
}
