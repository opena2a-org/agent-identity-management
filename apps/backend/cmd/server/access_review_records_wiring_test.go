package main

import (
	"go/ast"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The access review report reads its review date from the certification
// decisions. initServices gives the compliance service that read on the
// server's database, outside the PAM_ENABLED branch: a decision recorded while
// the PAM routes were served is still the organization's newest review when
// they are turned off.
func TestInitServices_GivesTheComplianceServiceTheCertificationRecords(t *testing.T) {
	initServices := funcDecl(t, "main.go", "initServices")

	var given int
	for _, stmt := range initServices.Body.List {
		expr, ok := stmt.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := expr.X.(*ast.CallExpr)
		if !ok {
			continue
		}
		method, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || method.Sel.Name != "SetAccessReviewRecords" {
			continue
		}
		given++
		assert.Equal(t, "complianceService", identName(method.X))
		require.Len(t, call.Args, 1)
		records, ok := call.Args[0].(*ast.CallExpr)
		require.True(t, ok, "the records are built in the call")
		build, ok := records.Fun.(*ast.SelectorExpr)
		require.True(t, ok)
		assert.Equal(t, "application", identName(build.X))
		assert.Equal(t, "NewCertificationRecords", build.Sel.Name)
		require.Len(t, records.Args, 1)
		assert.Equal(t, "db", identName(records.Args[0]))
	}
	assert.Equal(t, 1, given, "initServices gives the compliance service its review records once, as a statement of its own body")
}
