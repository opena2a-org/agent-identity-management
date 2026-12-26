package handlers

// An answer that describes one MCP server starts from mcpServerIdentity, the
// one place that writes packageEcosystem and packageName. This test reads the
// non-test files of this package and fails when a function elsewhere builds
// an answer by hand that would leave them out.
//
// What it looks for, in composite literals (`"url": x.URL`, `URL: x.URL`) and
// in map assignments (`m["url"] = x.URL`):
//
//   - a member named url, or a field named URL, whose value is read from a
//     field named URL. Each function that does so is listed in urlWriters
//     with what its URL belongs to; a function outside the list fails.
//   - a member named packageEcosystem or packageName. Only mcpServerIdentity
//     writes them.
//
// The files hold no type information here, so a URL member of something that
// is not an MCP server is flagged too, and is then listed in urlWriters with
// a line saying what it is. An answer that holds a whole domain.MCPServer is
// not read by this test: that type carries both members in its own JSON.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// urlWriters are the functions that may write a url member from a URL field.
var urlWriters = map[string]string{
	"mcp_handler.go: mcpServerIdentity": "the MCP server's identity, with its package",
	"webhook_handler.go: TestWebhook":   "a webhook's URL, not an MCP server's",
}

// packageWriters are the functions that may write the package members.
var packageWriters = map[string]bool{
	"mcp_handler.go: mcpServerIdentity": true,
}

// answerMembers returns, for the Go source of one file, the functions that
// write a url member from a URL field and the functions that write a package
// member, each as "file: function".
func answerMembers(t *testing.T, file string, source any) (urls, packages []string) {
	t.Helper()
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file, source, 0)
	require.NoError(t, err)

	memberName := func(key ast.Expr) string {
		switch k := key.(type) {
		case *ast.BasicLit:
			if k.Kind == token.STRING {
				if name, err := strconv.Unquote(k.Value); err == nil {
					return name
				}
			}
		case *ast.Ident:
			return k.Name
		}
		return ""
	}
	readsURL := func(value ast.Expr) bool {
		selector, ok := value.(*ast.SelectorExpr)
		return ok && selector.Sel.Name == "URL"
	}

	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		where := file + ": " + fn.Name.Name
		seen := map[string]bool{}
		note := func(list *[]string, kind string) {
			if !seen[kind] {
				seen[kind] = true
				*list = append(*list, where)
			}
		}
		member := func(key, value ast.Expr) {
			switch name := memberName(key); name {
			case "url", "URL":
				if readsURL(value) {
					note(&urls, "url")
				}
			case "packageEcosystem", "packageName", "PackageEcosystem", "PackageName":
				note(&packages, "package")
			}
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.KeyValueExpr:
				member(node.Key, node.Value)
			case *ast.AssignStmt:
				for i, lhs := range node.Lhs {
					index, ok := lhs.(*ast.IndexExpr)
					if !ok || i >= len(node.Rhs) {
						continue
					}
					member(index.Index, node.Rhs[i])
				}
			}
			return true
		})
	}
	return urls, packages
}

func TestAnAnswerThatGivesAServersURLStartsFromItsIdentity(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	var urls, packages []string
	read := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		read++
		u, p := answerMembers(t, file, nil)
		urls = append(urls, u...)
		packages = append(packages, p...)
	}
	require.Greater(t, read, 20, "the handler files were read")
	sort.Strings(urls)
	sort.Strings(packages)

	for _, where := range urls {
		_, listed := urlWriters[where]
		assert.True(t, listed,
			"%s writes a url member from a URL field. If it describes an MCP server, start the answer from "+
				"mcpServerIdentity so it carries packageEcosystem and packageName; if the URL is something else's, "+
				"list the function in urlWriters and say what.", where)
	}
	for _, where := range packages {
		assert.True(t, packageWriters[where],
			"%s writes a package member. mcpServerIdentity is the one place that does; start the answer from it.", where)
	}
	// The one place is still there, and still writes both.
	assert.Contains(t, urls, "mcp_handler.go: mcpServerIdentity")
	assert.Contains(t, packages, "mcp_handler.go: mcpServerIdentity")
}

// The reading above finds each of the three forms an answer is built by
// hand in, and passes over a member that is not read from a URL field.
func TestAnswerMembersFindsEachFormOfAHandBuiltAnswer(t *testing.T) {
	source := `package fixture

func byHand(server *Server) map[string]any {
	return map[string]any{"id": server.ID, "url": server.URL}
}

func assigned(server *Server) map[string]any {
	answer := map[string]any{}
	answer["url"] = server.URL
	answer["packageName"] = server.PackageName
	return answer
}

func structure(server *Server) Summary {
	return Summary{Name: server.Name, URL: server.URL, PackageEcosystem: server.PackageEcosystem}
}

func typed(endpoint string) map[string]any {
	return map[string]any{"url": endpoint, "serverUrl": endpoint}
}
`
	urls, packages := answerMembers(t, "mcp_server_answers_fixture", source)
	assert.Equal(t, []string{
		"mcp_server_answers_fixture: byHand",
		"mcp_server_answers_fixture: assigned",
		"mcp_server_answers_fixture: structure",
	}, urls)
	assert.Equal(t, []string{
		"mcp_server_answers_fixture: assigned",
		"mcp_server_answers_fixture: structure",
	}, packages)
}
