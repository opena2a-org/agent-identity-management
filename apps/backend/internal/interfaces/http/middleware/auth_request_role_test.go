package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Both middlewares that set a request's role set it from the user record
// read on that request, not from the access token's claim. The token here is
// issued with the admin role (passwordChangeTestService).
func TestRequestRoleIsTheRoleTheUserRecordHoldsNow(t *testing.T) {
	for name, mount := range map[string]func(app *fiber.App, reader *sessionStateFake) (token string){
		"AuthMiddleware": func(app *fiber.App, reader *sessionStateFake) string {
			svc, token := passwordChangeTestService(t, reader)
			app.Use(AuthMiddleware(svc))
			return token
		},
		"OptionalAuthMiddleware": func(app *fiber.App, reader *sessionStateFake) string {
			svc, token := passwordChangeTestService(t, reader)
			app.Use(OptionalAuthMiddleware(svc))
			return token
		},
	} {
		t.Run(name, func(t *testing.T) {
			reader := &sessionStateFake{state: &domain.UserSessionState{Role: domain.RoleAdmin, Status: domain.UserStatusActive}}
			app := fiber.New()
			token := mount(app, reader)
			var role string
			var hasRole bool
			app.Get("/", func(c fiber.Ctx) error {
				role, hasRole = c.Locals("role").(string)
				return c.SendStatus(fiber.StatusOK)
			})
			get := func() {
				t.Helper()
				role, hasRole = "", false
				req := httptest.NewRequest("GET", "/", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := app.Test(req)
				require.NoError(t, err)
				require.Equal(t, fiber.StatusOK, resp.StatusCode)
			}

			get()
			assert.Equal(t, "admin", role)

			reader.state = &domain.UserSessionState{Role: domain.RoleViewer, Status: domain.UserStatusActive}
			get()
			assert.Equal(t, "viewer", role, "the same token acts under the role the record holds now")

			reader.state = &domain.UserSessionState{Status: domain.UserStatusActive}
			get()
			assert.True(t, hasRole)
			assert.Empty(t, role, "a record without a role gives the request none, whatever the token says")
		})
	}
}

// Without a reader attached no record is read, and the role is the token's
// claim. The server attaches the reader at start.
func TestRequestRoleWithoutAReaderIsTheTokensClaim(t *testing.T) {
	svc, token := passwordChangeTestService(t, nil)
	app := fiber.New()
	app.Use(AuthMiddleware(svc))
	var role string
	app.Get("/", func(c fiber.Ctx) error {
		role, _ = c.Locals("role").(string)
		return c.SendStatus(fiber.StatusOK)
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.Equal(t, "admin", role)
}
