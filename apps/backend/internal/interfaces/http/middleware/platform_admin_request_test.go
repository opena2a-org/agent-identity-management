package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// IsPlatformAdminRequest is the test PlatformAdminAllowlistMiddleware applies,
// as an answer for a handler: the admin role, a listed address, and a session
// of the user's own, all three.
func TestIsPlatformAdminRequest(t *testing.T) {
	listed := func(email string) bool { return email == "ops@example.com" }

	tests := []struct {
		name   string
		locals map[string]interface{}
		want   bool
	}{
		{"admin with a listed address whose account the seed or the bootstrap made", map[string]interface{}{"role": string(domain.RoleAdmin), "email": "ops@example.com", OperatorCreatedLocal: true}, true},
		{"admin with a listed address whose account was made another way", map[string]interface{}{"role": string(domain.RoleAdmin), "email": "ops@example.com", OperatorCreatedLocal: false}, false},
		{"admin with a listed address and no mark on the request", map[string]interface{}{"role": string(domain.RoleAdmin), "email": "ops@example.com"}, false},
		{"admin with a listed address and a mark that is not a bool", map[string]interface{}{"role": string(domain.RoleAdmin), "email": "ops@example.com", OperatorCreatedLocal: "true"}, false},
		{"admin with another address", map[string]interface{}{"role": string(domain.RoleAdmin), "email": "admin@a.example", OperatorCreatedLocal: true}, false},
		{"listed address without the admin role", map[string]interface{}{"role": string(domain.RoleManager), "email": "ops@example.com", OperatorCreatedLocal: true}, false},
		{"admin with no address", map[string]interface{}{"role": string(domain.RoleAdmin), OperatorCreatedLocal: true}, false},
		{"admin with an empty address", map[string]interface{}{"role": string(domain.RoleAdmin), "email": "", OperatorCreatedLocal: true}, false},
		{"no role", map[string]interface{}{"email": "ops@example.com", OperatorCreatedLocal: true}, false},
		{"token from an SDK credential", map[string]interface{}{"role": string(domain.RoleAdmin), "email": "ops@example.com", OperatorCreatedLocal: true, sdkTokenLocal: true}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got bool
			app := fiber.New()
			app.Get("/", func(c fiber.Ctx) error {
				for key, value := range tt.locals {
					c.Locals(key, value)
				}
				got = IsPlatformAdminRequest(c, listed)
				return c.SendStatus(fiber.StatusNoContent)
			})
			resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, tt.want, got)
		})
	}
}
