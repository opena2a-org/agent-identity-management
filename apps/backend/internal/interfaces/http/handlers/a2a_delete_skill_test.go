package handlers

// DELETE /api/v1/a2a/skills/:id through the real handler, A2AService and
// skill repository over a sqlmock database.
//
// The route deletes with one statement that carries the ownership: the skill's
// agent belongs to the caller's organization and, for an agent credential, is
// the calling agent. These tests hold the handler to what it hands that
// statement (the id, the caller's organization, and the calling agent or
// NULL) and to what it answers for a row deleted and for no row deleted. What
// the statement itself deletes is asserted against a database in
// a2a_delete_skill_integration_test.go.

import (
	"database/sql/driver"
	"errors"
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
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// ownedSkillDelete matches the one statement the route may issue.
const ownedSkillDelete = `DELETE FROM a2a_skills s\s+USING agents a\s+WHERE s\.id = \$1\s+AND a\.id = s\.agent_id\s+AND a\.organization_id = \$2\s+AND \(\$3::uuid IS NULL OR s\.agent_id = \$3::uuid\)`

type deleteSkillFixture struct {
	mock    sqlmock.Sqlmock
	handler *A2AHandler
	org     uuid.UUID
}

func newDeleteSkillFixture(t *testing.T) *deleteSkillFixture {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc := application.NewA2AService(
		nil, repository.NewA2ASkillRepository(db),
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	return &deleteSkillFixture{mock: mock, handler: NewA2AHandler(svc, nil, nil), org: uuid.New()}
}

// asMember is what a user JWT leaves: an organization, a user, a role and no
// agent principal.
func (f *deleteSkillFixture) asMember(c fiber.Ctx) {
	c.Locals("organization_id", f.org)
	c.Locals("user_id", uuid.New())
	c.Locals("role", string(domain.RoleMember))
}

// asAgent is what an agent credential leaves: the agent's organization and
// the agent, with no role.
func (f *deleteSkillFixture) asAgent(agent uuid.UUID) func(fiber.Ctx) {
	return func(c fiber.Ctx) {
		c.Locals("organization_id", f.org)
		c.Locals("agent_id", agent)
		c.Locals("auth_method", "api_key")
	}
}

func (f *deleteSkillFixture) delete(t *testing.T, as func(fiber.Ctx), target string) (int, string) {
	t.Helper()
	app := fiber.New()
	app.Delete("/api/v1/a2a/skills/:id", func(c fiber.Ctx) error {
		as(c)
		return c.Next()
	}, f.handler.DeleteSkill)
	resp, err := app.Test(httptest.NewRequest(fiber.MethodDelete, target, nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

func TestDeleteSkill_AMemberDeletesASkillOfTheOrganization(t *testing.T) {
	f := newDeleteSkillFixture(t)
	skill := uuid.New()
	// The third argument is NULL: a user is held to the organization only.
	f.mock.ExpectExec(ownedSkillDelete).
		WithArgs(skill, f.org, nil).
		WillReturnResult(sqlmock.NewResult(0, 1))

	status, body := f.delete(t, f.asMember, "/api/v1/a2a/skills/"+skill.String())

	assert.Equal(t, fiber.StatusNoContent, status)
	assert.Empty(t, body)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func TestDeleteSkill_AnAgentCredentialIsHeldToItsOwnSkills(t *testing.T) {
	f := newDeleteSkillFixture(t)
	skill, agent := uuid.New(), uuid.New()
	f.mock.ExpectExec(ownedSkillDelete).
		WithArgs(skill, f.org, agent).
		WillReturnResult(sqlmock.NewResult(0, 1))

	status, body := f.delete(t, f.asAgent(agent), "/api/v1/a2a/skills/"+skill.String())

	assert.Equal(t, fiber.StatusNoContent, status)
	assert.Empty(t, body)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// The statement deletes no row for a skill that does not exist, for one of an
// agent of another organization and for one of another agent. The route has
// one answer for no row, whoever the caller is, so the three cannot be told
// apart from outside.
func TestDeleteSkill_NoRowDeletedIsNotFoundForAUserAndForAnAgent(t *testing.T) {
	skill, agent := uuid.New(), uuid.New()
	var answers []string
	for _, caller := range []struct {
		name  string
		as    func(*deleteSkillFixture) func(fiber.Ctx)
		third driver.Value
	}{
		{"a user", func(f *deleteSkillFixture) func(fiber.Ctx) { return f.asMember }, nil},
		{"an agent credential", func(f *deleteSkillFixture) func(fiber.Ctx) { return f.asAgent(agent) }, agent},
	} {
		t.Run(caller.name, func(t *testing.T) {
			f := newDeleteSkillFixture(t)
			f.mock.ExpectExec(ownedSkillDelete).
				WithArgs(skill, f.org, caller.third).
				WillReturnResult(sqlmock.NewResult(0, 0))

			status, body := f.delete(t, caller.as(f), "/api/v1/a2a/skills/"+skill.String())

			assert.Equal(t, fiber.StatusNotFound, status)
			assert.JSONEq(t, `{"error":"not found"}`, body)
			require.NoError(t, f.mock.ExpectationsWereMet())
			answers = append(answers, body)
		})
	}
	require.Len(t, answers, 2)
	assert.Equal(t, answers[0], answers[1], "the same bytes for both callers")
}

// The path takes the id a stored skill is listed with: the 36
// characters of a UUID. Anything else is answered 400 and reaches no store;
// the spellings of a UUID that are not the stored form are among them.
func TestDeleteSkill_AnIDNotInTheStoredFormIsABadRequest(t *testing.T) {
	stored := uuid.MustParse("5f0c1c2e-7f7b-4c55-9a3e-0d6a4f1f2b90")
	for _, tc := range []struct{ name, id string }{
		{"a skillId name", "summarize"},
		{"a UUID without hyphens", "5f0c1c2e7f7b4c559a3e0d6a4f1f2b90"},
		{"a UUID in braces", "%7B" + stored.String() + "%7D"},
		{"a UUID with the urn prefix", "urn:uuid:" + stored.String()},
		{"a UUID one character short", stored.String()[:35]},
		{"36 characters that are not a UUID", "5f0c1c2e-7f7b-4c55-9a3e-0d6a4f1f2bzz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeleteSkillFixture(t)

			status, body := f.delete(t, f.asMember, "/api/v1/a2a/skills/"+tc.id)

			assert.Equal(t, fiber.StatusBadRequest, status, body)
			assert.JSONEq(t, `{"error":"Invalid skill ID: the route takes the id of a stored skill (a UUID), not its skillId"}`, body)
			require.NoError(t, f.mock.ExpectationsWereMet(), "no statement is issued")
		})
	}
}

// An upper-case spelling is the same 36-character form and names the same row.
func TestDeleteSkill_TheStoredFormIsReadInEitherCase(t *testing.T) {
	f := newDeleteSkillFixture(t)
	skill := uuid.MustParse("5f0c1c2e-7f7b-4c55-9a3e-0d6a4f1f2b90")
	f.mock.ExpectExec(ownedSkillDelete).
		WithArgs(skill, f.org, nil).
		WillReturnResult(sqlmock.NewResult(0, 1))

	status, _ := f.delete(t, f.asMember, "/api/v1/a2a/skills/5F0C1C2E-7F7B-4C55-9A3E-0D6A4F1F2B90")

	assert.Equal(t, fiber.StatusNoContent, status)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// An agent principal the handler cannot read is not treated as a user: the
// request is answered 500 and nothing is deleted.
func TestDeleteSkill_AnAgentPrincipalThatCannotBeReadDeletesNothing(t *testing.T) {
	f := newDeleteSkillFixture(t)
	unreadable := func(c fiber.Ctx) {
		c.Locals("organization_id", f.org)
		c.Locals("agent_id", uuid.NewString()) // a string, where the middlewares set a uuid.UUID
	}

	status, body := f.delete(t, unreadable, "/api/v1/a2a/skills/"+uuid.NewString())

	assert.Equal(t, fiber.StatusInternalServerError, status, body)
	require.NoError(t, f.mock.ExpectationsWereMet(), "no statement is issued")
}

// A caller with no organization deletes nothing.
func TestDeleteSkill_ACallerWithNoOrganizationDeletesNothing(t *testing.T) {
	f := newDeleteSkillFixture(t)

	status, _ := f.delete(t, func(fiber.Ctx) {}, "/api/v1/a2a/skills/"+uuid.NewString())

	assert.Equal(t, fiber.StatusUnauthorized, status)
	require.NoError(t, f.mock.ExpectationsWereMet(), "no statement is issued")
}

// A store failure is answered with the fixed 500 line and none of its text.
func TestDeleteSkill_AStoreFailureIsAServerError(t *testing.T) {
	f := newDeleteSkillFixture(t)
	skill := uuid.New()
	f.mock.ExpectExec(ownedSkillDelete).
		WithArgs(skill, f.org, nil).
		WillReturnError(errors.New(`pq: relation "a2a_skills" does not exist`))

	status, body := f.delete(t, f.asMember, "/api/v1/a2a/skills/"+skill.String())

	assert.Equal(t, fiber.StatusInternalServerError, status)
	assert.JSONEq(t, `{"error":"`+ServerErrorMessage+`"}`, body)
	assert.NotContains(t, body, "a2a_skills")
}

// The handler hands the service the path's skill, the caller's organization
// and the calling agent, and nothing from the request decides the owner.
func TestDeleteSkill_HandsTheServiceTheCallersOrganizationAndAgent(t *testing.T) {
	f := newBodyChannelFixture()
	skill := uuid.New()
	app := fiber.New()
	app.Delete("/api/v1/a2a/skills/:id", func(c fiber.Ctx) error {
		f.asAgent(f.ownedAgent)(c)
		return c.Next()
	}, f.handler.DeleteSkill)

	resp, err := app.Test(httptest.NewRequest(fiber.MethodDelete, "/api/v1/a2a/skills/"+skill.String(), nil))
	require.NoError(t, err)
	_ = resp.Body.Close()

	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode)
	require.NotNil(t, f.writer.deletedSkill)
	assert.Equal(t, [3]uuid.UUID{skill, f.callerOrg, f.ownedAgent}, *f.writer.deletedSkill)
	assert.Empty(t, f.loaded, "the owner is checked by the delete statement, not by a read before it")
}
