package middleware

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The platform admin gate behind the real AuthMiddleware. The session's token
// carries the admin role and the address pc@example.com, which is on the
// list. The gate admits it only when the user record carries the mark of an
// account the start seed or aim-bootstrap made, read on this request.
func TestPlatformAdminGate_NeedsTheRoleTheListAndTheOperatorsMark(t *testing.T) {
	listed := func(email string) bool { return strings.EqualFold(email, "PC@example.com") }
	tests := []struct {
		name  string
		state *domain.UserSessionState
		want  int
	}{
		{"listed admin whose account the seed or the bootstrap made",
			&domain.UserSessionState{Role: domain.RoleAdmin, Status: domain.UserStatusActive, OperatorCreated: true}, fiber.StatusOK},
		{"listed admin whose account was made another way",
			&domain.UserSessionState{Role: domain.RoleAdmin, Status: domain.UserStatusActive, OperatorCreated: false}, fiber.StatusForbidden},
		{"marked account that no longer holds the admin role",
			&domain.UserSessionState{Role: domain.RoleManager, Status: domain.UserStatusActive, OperatorCreated: true}, fiber.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, access := passwordChangeTestService(t, &sessionStateFake{state: tt.state})
			app := fiber.New()
			app.Get("/platform", AuthMiddleware(svc), PlatformAdminAllowlistMiddleware(listed), func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusOK)
			})

			status, body := passwordChangeTestCall(t, app, "GET", "/platform", access)
			assert.Equal(t, tt.want, status)
			if tt.want == fiber.StatusForbidden {
				assert.Equal(t, PlatformAdminRequiredMessage, body["error"], "one message for every refusal")
				assert.Contains(t, PlatformAdminRequiredMessage, "ADMIN_EMAIL and ADMIN_PASSWORD")
				assert.Contains(t, PlatformAdminRequiredMessage, "aim-bootstrap")
			}
		})
	}

	t.Run("the mark is read from the user record, never from the token", func(t *testing.T) {
		// No record reader: the role falls back to the token's claim, and the mark to false.
		svc, access := passwordChangeTestService(t, nil)
		app := fiber.New()
		app.Get("/platform", AuthMiddleware(svc), PlatformAdminAllowlistMiddleware(listed), func(c fiber.Ctx) error {
			return c.SendStatus(fiber.StatusOK)
		})
		req := httptest.NewRequest("GET", "/platform", nil)
		req.Header.Set("Authorization", "Bearer "+access)
		resp, err := app.Test(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)
	})
}
