package curlbodydocs

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"strconv"
	"strings"
)

// Reasons a handler's body type gives no field names.
const (
	ReasonHandlerMap     = "the handler reads the body into a map"
	ReasonHandlerRaw     = "the handler reads the body as raw bytes"
	ReasonHandlerNoBody  = "the handler parses no request body"
	ReasonHandlerUntyped = "the handler reads the body into a value whose type is not a struct in the source"
)

// snakeKeyDecoders are the decoders that rewrite a snake_case key of the
// body to camelCase before they match it with a field: a handler that decodes
// through one takes agent_type for agentType.
var snakeKeyDecoders = map[string]bool{"UnmarshalFlexibleJSON": true}

// BodyType is the type a handler parses the request body into.
type BodyType struct {
	Fields map[string]bool // JSON names of the fields
	// SnakeAsCamel is set when the handler decodes through one of
	// snakeKeyDecoders.
	SnakeAsCamel bool
}

// Reads reports whether a top-level body key is one the type has a field for.
func (b *BodyType) Reads(key string) bool {
	if b.Fields[key] {
		return true
	}
	return b.SnakeAsCamel && b.Fields[snakeToCamel(key)]
}

// snakeToCamel is the rewriting the snakeKeyDecoders do.
func snakeToCamel(s string) string {
	parts := strings.Split(s, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

// BodyFields returns the type the route's handler parses the request body
// into, or the reason it cannot be read.
func (t *RouteTable) BodyFields(r RegisteredRoute) (*BodyType, string) {
	fn, reason := t.handlerFunc(r.handler, r.in, 0)
	if fn == nil {
		return nil, reason
	}
	return t.src.bodyFields(fn, 0)
}

// bodyFields looks in fn for the value the request body is decoded into:
// the argument of c.Bind().JSON or c.Bind().Body, the address handed to a
// call beside the raw body (decode(c.Body(), &v)), the argument of
// json.Unmarshal or a decoder's Decode in a function that reads c.Body(), or
// of a helper of the same package that does one of those with its parameter. When fn decodes
// nothing itself, the functions of its package it calls are tried in order.
func (s *Source) bodyFields(fn *goFunc, depth int) (*BodyType, string) {
	if fn.decl.Body == nil || depth > 4 {
		return nil, ReasonHandlerNoBody
	}
	target, via, raw := decodeTarget(fn, "")
	if target == nil {
		// A helper that decodes into the address it is handed.
		ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || target != nil {
				return target == nil
			}
			callee := s.callee(fn, call)
			if callee == nil {
				return true
			}
			for i, arg := range call.Args {
				if unary, ok := arg.(*ast.UnaryExpr); !ok || unary.Op != token.AND {
					continue
				}
				if name := paramName(callee, i); name != "" {
					if got, _, _ := decodeTarget(callee, name); got != nil {
						target = arg
						return false
					}
				}
			}
			return true
		})
	}
	if target != nil {
		typ, file, ok := valueType(fn, target)
		if !ok {
			return nil, ReasonHandlerUntyped
		}
		names, reason := s.fieldNames(fn.pkg, file, typ, 0)
		if names == nil {
			return nil, reason
		}
		return &BodyType{Fields: names, SnakeAsCamel: snakeKeyDecoders[via]}, ""
	}
	// Nothing decoded here: follow the package's own functions it calls.
	var fields *BodyType
	reason := ""
	sawRaw := raw
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if fields != nil || reason != "" {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		callee := s.callee(fn, call)
		if callee == nil || callee == fn {
			return true
		}
		got, why := s.bodyFields(callee, depth+1)
		switch {
		case got != nil:
			fields = got
		case why == ReasonHandlerRaw:
			sawRaw = true
		case why != ReasonHandlerNoBody:
			reason = why
		}
		return true
	})
	switch {
	case fields != nil:
		return fields, ""
	case reason != "":
		return nil, reason
	case sawRaw:
		return nil, ReasonHandlerRaw
	}
	return nil, ReasonHandlerNoBody
}

// callee returns the function of fn's package a call names: f(...), or
// x.m(...) where m is a method of fn's own receiver type.
func (s *Source) callee(fn *goFunc, call *ast.CallExpr) *goFunc {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fn.pkg.funcs[fun.Name]
	case *ast.SelectorExpr:
		if fn.decl.Recv == nil || len(fn.decl.Recv.List) != 1 || len(fn.decl.Recv.List[0].Names) != 1 {
			return nil
		}
		if x, ok := fun.X.(*ast.Ident); ok && x.Name == fn.decl.Recv.List[0].Names[0].Name {
			return fn.pkg.funcs[typeName(fn.decl.Recv.List[0].Type)+"."+fun.Sel.Name]
		}
	}
	return nil
}

// decodeTarget returns the expression fn decodes the request body into. With
// param set, only a decode into that parameter counts. raw reports that fn
// calls Body() or BodyRaw() on something; via is the name of the function the
// raw body and the target were handed to, when that is how it is decoded.
func decodeTarget(fn *goFunc, param string) (target ast.Expr, via string, raw bool) {
	// The names the raw body is kept under: body := c.Body().
	bodyVars := map[string]bool{}
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if isBodyCall(n) {
				raw = true
			}
		case *ast.AssignStmt:
			if len(n.Lhs) != len(n.Rhs) {
				return true
			}
			for i, rhs := range n.Rhs {
				if id, ok := n.Lhs[i].(*ast.Ident); ok && isBodyCall(rhs) {
					bodyVars[id.Name] = true
				}
			}
		}
		return true
	})
	isBody := func(e ast.Expr) bool {
		if id, ok := e.(*ast.Ident); ok {
			return bodyVars[id.Name]
		}
		return isBodyCall(e)
	}
	accept := func(e ast.Expr) bool {
		if target != nil {
			return false
		}
		if param != "" {
			if id, ok := e.(*ast.Ident); !ok || id.Name != param {
				return false
			}
		}
		target = e
		return true
	}
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		// decode(c.Body(), &v): a call handed the raw body and an address.
		for _, arg := range call.Args {
			if !isBody(arg) {
				continue
			}
			for _, other := range call.Args {
				if unary, ok := other.(*ast.UnaryExpr); ok && unary.Op == token.AND && accept(other) {
					via = typeName(call.Fun)
				}
			}
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "JSON", "Body":
			if inner, ok := sel.X.(*ast.CallExpr); ok && len(call.Args) == 1 {
				if bind, ok := inner.Fun.(*ast.SelectorExpr); ok && bind.Sel.Name == "Bind" {
					accept(call.Args[0])
				}
			}
		case "Unmarshal":
			if raw && len(call.Args) == 2 {
				accept(call.Args[1])
			}
		case "Decode":
			if raw && len(call.Args) == 1 {
				accept(call.Args[0])
			}
		}
		return true
	})
	return target, via, raw
}

// isBodyCall reports whether e is x.Body() or x.BodyRaw().
func isBodyCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "Body" || sel.Sel.Name == "BodyRaw")
}

// valueType returns the type expression of the value target points at: the
// type of v for &v or v, read from fn's parameters and from the var
// declaration or short assignment that introduces v.
func valueType(fn *goFunc, target ast.Expr) (ast.Expr, *ast.File, bool) {
	if unary, ok := target.(*ast.UnaryExpr); ok && unary.Op == token.AND {
		target = unary.X
	}
	id, ok := target.(*ast.Ident)
	if !ok {
		return nil, nil, false
	}
	if index, typ := paramIndex(fn, id.Name); index >= 0 {
		return typ, fn.file, true
	}
	var found ast.Expr
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if found != nil {
			return false
		}
		switch n := n.(type) {
		case *ast.ValueSpec:
			for i, name := range n.Names {
				if name.Name != id.Name {
					continue
				}
				if n.Type != nil {
					found = n.Type
				} else if i < len(n.Values) {
					found = literalType(n.Values[i])
				}
			}
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE || len(n.Lhs) != len(n.Rhs) {
				return true
			}
			for i, lhs := range n.Lhs {
				if l, ok := lhs.(*ast.Ident); ok && l.Name == id.Name {
					found = literalType(n.Rhs[i])
				}
			}
		}
		return true
	})
	return found, fn.file, found != nil
}

// literalType returns T for T{...}, &T{...} and new(T).
func literalType(e ast.Expr) ast.Expr {
	switch e := e.(type) {
	case *ast.CompositeLit:
		return e.Type
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return literalType(e.X)
		}
	case *ast.CallExpr:
		if fun, ok := e.Fun.(*ast.Ident); ok && fun.Name == "new" && len(e.Args) == 1 {
			return e.Args[0]
		}
	}
	return nil
}

// fieldNames returns the JSON names of the fields of typ, a type expression
// written in file of pkg. An embedded struct with no name of its own gives
// its fields to the struct that embeds it, as encoding/json has it.
func (s *Source) fieldNames(pkg *goPkg, file *ast.File, typ ast.Expr, depth int) (map[string]bool, string) {
	if depth > 8 {
		return nil, ReasonHandlerUntyped
	}
	switch typ := typ.(type) {
	case *ast.StarExpr:
		return s.fieldNames(pkg, file, typ.X, depth+1)
	case *ast.ParenExpr:
		return s.fieldNames(pkg, file, typ.X, depth+1)
	case *ast.MapType:
		return nil, ReasonHandlerMap
	case *ast.Ident:
		if named := pkg.types[typ.Name]; named != nil {
			return s.fieldNames(pkg, named.file, named.spec.Type, depth+1)
		}
	case *ast.SelectorExpr:
		pkgName, ok := typ.X.(*ast.Ident)
		if !ok {
			break
		}
		dir, ok := s.importDir(file, pkgName.Name)
		if !ok {
			return nil, fmt.Sprintf("the handler reads the body into %s.%s, a type outside the module", pkgName.Name, typ.Sel.Name)
		}
		other, err := s.pkg(dir)
		if err != nil {
			return nil, err.Error()
		}
		if named := other.types[typ.Sel.Name]; named != nil {
			return s.fieldNames(other, named.file, named.spec.Type, depth+1)
		}
	case *ast.StructType:
		names := map[string]bool{}
		for _, field := range typ.Fields.List {
			tagged, dash := "", false
			if field.Tag != nil {
				if raw, err := strconv.Unquote(field.Tag.Value); err == nil {
					value := reflect.StructTag(raw).Get("json")
					tagged, _, _ = strings.Cut(value, ",")
					dash = value == "-"
				}
			}
			if dash {
				continue
			}
			if len(field.Names) == 0 {
				if tagged != "" {
					names[tagged] = true
					continue
				}
				if inner, _ := s.fieldNames(pkg, file, field.Type, depth+1); inner != nil {
					for name := range inner {
						names[name] = true
					}
				}
				continue
			}
			for _, name := range field.Names {
				switch {
				case tagged != "":
					names[tagged] = true
				case name.IsExported():
					names[name.Name] = true
				}
			}
		}
		return names, ""
	}
	return nil, ReasonHandlerUntyped
}
