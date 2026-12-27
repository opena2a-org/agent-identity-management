package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// workloadRuleRoutes is every route that manages the workload enrolment rules.
var workloadRuleRoutes = map[string]bool{
	"GET /api/v1/admin/workload-enrollment-rules":              true,
	"POST /api/v1/admin/workload-enrollment-rules":             true,
	"POST /api/v1/admin/workload-enrollment-rules/:id/disable": true,
	"DELETE /api/v1/admin/workload-enrollment-rules/:id":       true,
}

// The rule routes stand in the admin group: each role below admin is answered
// 403 and a request with no session 401, before a handler runs. An
// administrator reaches the handler: it refuses the empty body of a create,
// and fails on the others, as it has no service here.
func TestWorkloadEnrollmentRuleRoutesAreForAdministratorsOnly(t *testing.T) {
	app, jwtService := strictCensusApp(t)

	found := map[string]bool{}
	for _, route := range app.GetRoutes(true) {
		if strings.Contains(route.Path, "workload-enrollment-rules") && route.Method != http.MethodHead {
			found[route.Method+" "+route.Path] = true
		}
	}
	require.Equal(t, workloadRuleRoutes, found)

	send := func(key, token string) int {
		t.Helper()
		method, path, _ := strings.Cut(key, " ")
		req := httptest.NewRequest(method, strings.ReplaceAll(path, ":id", uuid.NewString()), nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for key := range workloadRuleRoutes {
		assert.Equal(t, fiber.StatusUnauthorized, send(key, ""), "%s with no session", key)
		reached := fiber.StatusInternalServerError
		if key == "POST /api/v1/admin/workload-enrollment-rules" {
			reached = fiber.StatusBadRequest
		}
		for role, want := range map[domain.UserRole]int{
			domain.RoleViewer:  fiber.StatusForbidden,
			domain.RoleMember:  fiber.StatusForbidden,
			domain.RoleManager: fiber.StatusForbidden,
			domain.RoleAdmin:   reached,
		} {
			token, err := jwtService.GenerateAccessToken(uuid.NewString(), uuid.NewString(), "someone@example.invalid", string(role))
			require.NoError(t, err)
			assert.Equal(t, want, send(key, token), "%s as %s", key, role)
		}
	}
}
