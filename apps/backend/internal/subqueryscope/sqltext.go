package subqueryscope

import (
	"go/ast"
	"go/token"
	"strings"
)

// executed returns the query given to a database call, or nil when the call
// is not one. The drivers' packages are not loaded, so a call is known by its
// name: Get and Select are common names, and are database calls only when what
// comes before the query is written with &.
func (s *scanner) executed(call *ast.CallExpr) ast.Expr {
	pkg, name := s.external(call)
	if pkg != "" {
		return nil
	}
	name, withContext := strings.CutSuffix(name, "Context")
	i := 0
	switch name {
	case "Exec", "MustExec", "Query", "QueryRow", "Queryx", "QueryRowx", "Prepare", "Preparex", "NamedExec", "NamedQuery", "PrepareNamed":
	case "Get", "Select":
		i = 1
	default:
		return nil
	}
	if withContext {
		i++
	}
	if i >= len(call.Args) || isAddress(call.Args[i]) {
		return nil
	}
	if (name == "Get" || name == "Select") && !isAddress(call.Args[i-1]) {
		return nil
	}
	if id, ok := call.Fun.(*ast.SelectorExpr).X.(*ast.Ident); ok && s.request[s.object(id)] {
		return nil // the query string of an HTTP request
	}
	return call.Args[i]
}

func isAddress(e ast.Expr) bool {
	u, ok := e.(*ast.UnaryExpr)
	return ok && u.Op == token.AND
}

// traced reports whether the scanner read the query of a database call
// elsewhere: a constant, or a value that holds text it followed.
func (s *scanner) traced(e ast.Expr) bool {
	_, ok := s.constantText(e)
	return ok || s.holds(e)
}

// pieceWords begin a piece of a statement, or a statement that reads no row,
// when they are written in capitals.
var pieceWords = []string{
	"from", "where", "and", "or", "on", "join", "left", "right", "inner", "full", "cross", "using",
	"group", "order", "having", "limit", "offset", "union", "intersect", "except", "exists", "set",
	"values", "returning", "for", "alter", "create", "drop", "grant", "revoke", "truncate", "lock",
	"call", "do", "explain", "copy", "merge",
}

// aloneWords are those that are read as SQL with nothing after them, as a verb
// or a connective that is joined to the rest.
var aloneWords = []string{"where", "and", "or", "alter", "create", "drop", "grant", "revoke", "truncate"}

// looksLikeSQL reports whether a text is a statement or a piece of one: it
// begins as a statement does, in any case of letters; it begins with one of
// pieceWords in capitals, and is more than that word or is one of aloneWords;
// it holds a SELECT in a parenthesis; or it compares something with a bind
// parameter.
func looksLikeSQL(text string) bool {
	toks := lex(text)
	start := 0
	for start < len(toks) && (toks[start].punct("(") || toks[start].punct(")")) {
		start++
	}
	if start == len(toks) {
		return false
	}
	first, second := toks[start], tok{}
	if start+1 < len(toks) {
		second = toks[start+1]
	}
	holds := func(word string) bool {
		for _, t := range toks[start:] {
			if t.is(word) {
				return true
			}
		}
		return false
	}
	switch {
	case first.is("select") && (first.upper || holds("from")),
		first.is("insert") && second.is("into"),
		first.is("delete") && second.is("from"),
		first.is("update") && holds("set"),
		first.is("with") && holds("as") && holds("select"),
		first.is(aloneWords...) && first.upper,
		first.is(pieceWords...) && first.upper && second != tok{}:
		return true
	}
	for i := 1; i < len(toks); i++ {
		before := toks[i-1]
		if before.punct("(") && toks[i].is("select") {
			return true
		}
		if toks[i].kind == kBind && (before.punct("=") || before.punct("<") || before.punct(">") || before.is("like", "ilike", "limit", "offset")) {
			return true
		}
	}
	return false
}
