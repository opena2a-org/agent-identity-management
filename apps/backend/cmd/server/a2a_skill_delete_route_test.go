package main

import (
	"database/sql"
	"fmt"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// DELETE /api/v1/a2a/skills/:id for a well-formed skill id, through the
// server's route table (mountAPIRoutes), its authentication and its role
// middleware, to the real handler, A2AService and skill repository. The skill
// store is a sqlmock database of its own, so every statement the route issues
// for a caller is one the test expected: a viewer's request issues none, and a
// member's issues the one delete, bound to the organization of the member's
// token.

type skillDeleteRouteFixture struct {
	app    *fiber.App
	jwt    *auth.JWTService
	keys   sqlmock.Sqlmock // the api_keys lookup the /a2a group makes first
	skills sqlmock.Sqlmock // the store behind the A2A service
	org    uuid.UUID
	client int
}

func newSkillDeleteRouteFixture(t *testing.T) *skillDeleteRouteFixture {
	t.Helper()
	withEnvironment(t, "", false)
	t.Setenv("JWT_SECRET", "skill-delete-route-test-secret-of-at-least-32-chars")
	t.Setenv("TRUSTED_PROXIES", "0.0.0.0")

	keysDB, keys, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = keysDB.Close() })
	skillsDB, skills, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = skillsDB.Close() })

	f := &skillDeleteRouteFixture{jwt: auth.NewJWTService(), keys: keys, skills: skills, org: uuid.New()}
	svc := application.NewA2AService(
		nil, repository.NewA2ASkillRepository(skillsDB),
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	h := &Handlers{A2A: handlers.NewA2AHandler(svc, nil, nil)}
	f.app = fiber.New(fiber.Config{ErrorHandler: customErrorHandler})
	f.app.Use(middleware.RecoveryMiddleware())
	mountAPIRoutes(f.app, h, &Services{Secrets: &application.SecretsService{}}, f.jwt, nil, keysDB)
	return f
}

// delete sends the request as a user of the fixture's organization with role.
func (f *skillDeleteRouteFixture) delete(t *testing.T, skill uuid.UUID, role domain.UserRole) (int, string) {
	t.Helper()
	token, err := f.jwt.GenerateAccessToken(uuid.NewString(), f.org.String(), string(role)+"@example.com", string(role))
	require.NoError(t, err)

	f.client++
	req := httptest.NewRequest(fiber.MethodDelete, "/api/v1/a2a/skills/"+skill.String(), nil)
	req.Header.Set("X-Real-IP", fmt.Sprintf("192.0.2.%d", f.client))
	req.Header.Set("Authorization", "Bearer "+token)
	f.keys.ExpectQuery(`FROM api_keys`).WillReturnError(sql.ErrNoRows)

	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

const skillDeleteRouteStatement = `DELETE FROM a2a_skills s\s+USING agents a\s+WHERE s\.id = \$1\s+AND a\.id = s\.agent_id\s+AND a\.organization_id = \$2`

func TestSkillDeleteRouteRefusesAViewerBeforeAnyStatement(t *testing.T) {
	f := newSkillDeleteRouteFixture(t)

	status, body := f.delete(t, uuid.New(), domain.RoleViewer)

	assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
	assert.Contains(t, body, "Member access required", "the role middleware refused it, not the handler")
	require.NoError(t, f.skills.ExpectationsWereMet(), "a viewer's request reaches no store")
}

func TestSkillDeleteRouteDeletesForAMemberOrAboveOfTheTokensOrganization(t *testing.T) {
	for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleManager, domain.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			f := newSkillDeleteRouteFixture(t)
			skill := uuid.New()
			f.skills.ExpectExec(skillDeleteRouteStatement).
				WithArgs(skill, f.org, nil).
				WillReturnResult(sqlmock.NewResult(0, 1))

			status, body := f.delete(t, skill, role)

			assert.Equal(t, fiber.StatusNoContent, status, "body: %s", body)
			assert.Empty(t, body)
			require.NoError(t, f.skills.ExpectationsWereMet())
		})
	}
}

// The statement deletes no row for a skill of another organization, as for
// one that does not exist: the member is answered 404 either way.
func TestSkillDeleteRouteAnswersNoRowDeletedNotFound(t *testing.T) {
	f := newSkillDeleteRouteFixture(t)
	skill := uuid.New()
	f.skills.ExpectExec(skillDeleteRouteStatement).
		WithArgs(skill, f.org, nil).
		WillReturnResult(sqlmock.NewResult(0, 0))

	status, body := f.delete(t, skill, domain.RoleMember)

	assert.Equal(t, fiber.StatusNotFound, status, "body: %s", body)
	assert.JSONEq(t, `{"error":"not found"}`, body)
	require.NoError(t, f.skills.ExpectationsWereMet())
}
