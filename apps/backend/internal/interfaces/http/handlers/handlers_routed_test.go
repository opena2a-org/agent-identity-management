package handlers_test

// TestHandlerMethodsAreRouted finds handler methods that were written but that
// no route reaches (every call to one would answer 404).
//
// What counts as a handler method: an exported method, declared in a non-test
// file of this package, on a named type (pointer or value receiver) whose
// signature is fiber.Ctx -> error, i.e. `func (h *T) Name(c fiber.Ctx) error`.
//
// Where registrations are read from: every non-test .go file in
// apps/backend/cmd/server (main.go sets up the routes; pam_routes.go and the
// other files there register more). A registration is a call to a method named
// Get, Post, Put, Patch, Delete, Head, Options or All whose first argument is
// a string literal path. A handler method is referred to when a selector
// expression X.Name appears in such a call's arguments, or as a value in a
// composite literal (the route tables that feed those calls), or in the
// arguments of a call to a function named mount* or register* (helpers that
// register a route for the handler they are given). When X is
// `something.Field` and Field is a struct field typed *handlers.T somewhere in
// cmd/server, the reference counts for T.Name only; when X cannot be resolved
// that way (a local variable), the reference counts for every type with a
// method of that name.
//
// Gaps: unroutedGaps lists, by Type.Method, handler methods no registration
// refers to. The test fails on an unlisted unrouted method, and on a listed
// entry that is now routed or no longer exists. It also fails if it finds
// fewer than twenty handler methods or twenty registrations.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var unroutedGaps = map[string]bool{
	"MCPAttestationHandler.GetAgentMCPServers": true,
	"MCPAttestationHandler.GetConnectedAgents": true,
	"MCPDiscoveryHandler.IgnoreDiscoveredMCP":  true,
	"MCPHandler.GetConnectedAgents":            true,
	"PublicMCPHandler.ListMCPServersForAgent":  true,
	"PublicMCPHandler.RegisterMCPServer":       true,
	"PublicMCPHandler.VerifyMCPAction":         true,
}

func TestHandlerMethodsAreRouted(t *testing.T) {
	fset := token.NewFileSet()

	// Handler methods in this package.
	methods := map[string]bool{}    // "Type.Name"
	byName := map[string][]string{} // Name -> types
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || len(fd.Recv.List) != 1 || !fd.Name.IsExported() {
				continue
			}
			if !isHandlerSig(fd.Type) {
				continue
			}
			rt := fd.Recv.List[0].Type
			if s, ok := rt.(*ast.StarExpr); ok {
				rt = s.X
			}
			id, ok := rt.(*ast.Ident)
			if !ok {
				continue
			}
			key := id.Name + "." + fd.Name.Name
			methods[key] = true
			byName[fd.Name.Name] = append(byName[fd.Name.Name], id.Name)
		}
	}
	if len(methods) < 20 {
		t.Fatalf("found only %d handler methods, expected at least 20; layout changed?", len(methods))
	}

	// Registrations in cmd/server.
	srcs, err := filepath.Glob("../../../../cmd/server/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var parsed []*ast.File
	fieldType := map[string]map[string]bool{} // field name -> handler types
	for _, f := range srcs {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, file)
		ast.Inspect(file, func(n ast.Node) bool {
			st, ok := n.(*ast.StructType)
			if !ok {
				return true
			}
			for _, fl := range st.Fields.List {
				ft := fl.Type
				if s, ok := ft.(*ast.StarExpr); ok {
					ft = s.X
				}
				sel, ok := ft.(*ast.SelectorExpr)
				if !ok {
					continue
				}
				if p, ok := sel.X.(*ast.Ident); !ok || p.Name != "handlers" {
					continue
				}
				for _, nm := range fl.Names {
					if fieldType[nm.Name] == nil {
						fieldType[nm.Name] = map[string]bool{}
					}
					fieldType[nm.Name][sel.Sel.Name] = true
				}
			}
			return true
		})
	}

	routeVerbs := map[string]bool{"Get": true, "Post": true, "Put": true, "Patch": true,
		"Delete": true, "Head": true, "Options": true, "All": true}
	routed := map[string]bool{}
	registrations := 0
	refer := func(n ast.Node) {
		ast.Inspect(n, func(m ast.Node) bool {
			sel, ok := m.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			types := byName[sel.Sel.Name]
			if len(types) == 0 {
				return true
			}
			if inner, ok := sel.X.(*ast.SelectorExpr); ok {
				if ft := fieldType[inner.Sel.Name]; ft != nil {
					for _, ty := range types {
						if ft[ty] {
							routed[ty+"."+sel.Sel.Name] = true
						}
					}
					return true
				}
			}
			for _, ty := range types {
				routed[ty+"."+sel.Sel.Name] = true
			}
			return true
		})
	}
	for _, file := range parsed {
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && (strings.HasPrefix(id.Name, "mount") || strings.HasPrefix(id.Name, "register")) {
					for _, a := range x.Args {
						refer(a)
					}
					return true
				}
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok || !routeVerbs[sel.Sel.Name] || len(x.Args) < 2 {
					return true
				}
				if lit, ok := x.Args[0].(*ast.BasicLit); !ok || lit.Kind != token.STRING {
					return true
				}
				registrations++
				for _, a := range x.Args[1:] {
					refer(a)
				}
			case *ast.CompositeLit:
				for _, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						refer(kv.Value)
					}
				}
			}
			return true
		})
	}
	if registrations < 20 {
		t.Fatalf("found only %d route registrations, expected at least 20; layout changed?", registrations)
	}

	var unlisted, stale []string
	for k := range methods {
		if !routed[k] && !unroutedGaps[k] {
			unlisted = append(unlisted, k)
		}
	}
	for k := range unroutedGaps {
		if !methods[k] {
			stale = append(stale, k+" (no longer exists)")
		} else if routed[k] {
			stale = append(stale, k+" (now routed)")
		}
	}
	sort.Strings(unlisted)
	sort.Strings(stale)
	for _, k := range unlisted {
		t.Errorf("handler method %s is not referred to by any route registration; route it or add it to unroutedGaps", k)
	}
	for _, k := range stale {
		t.Errorf("unroutedGaps entry %s; remove it from the list", k)
	}
	t.Logf("%d handler methods, %d registrations, %d gaps", len(methods), registrations, len(unroutedGaps))
}

func isHandlerSig(ft *ast.FuncType) bool {
	if ft.Params == nil || len(ft.Params.List) != 1 || len(ft.Params.List[0].Names) > 1 {
		return false
	}
	p, ok := ft.Params.List[0].Type.(*ast.SelectorExpr)
	if !ok || p.Sel.Name != "Ctx" {
		return false
	}
	if x, ok := p.X.(*ast.Ident); !ok || x.Name != "fiber" {
		return false
	}
	if ft.Results == nil || len(ft.Results.List) != 1 {
		return false
	}
	r, ok := ft.Results.List[0].Type.(*ast.Ident)
	return ok && r.Name == "error"
}
