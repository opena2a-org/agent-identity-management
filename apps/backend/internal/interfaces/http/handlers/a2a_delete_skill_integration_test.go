//go:build integration

package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// DELETE /api/v1/a2a/skills/:id through the real handler, service and
// repository, against the a2a_skills and agents tables of a migrated database.
// The skill is registered through POST /api/v1/a2a/skills and read back
// through GET /api/v1/a2a/agents/:id/skills, the search and the intent
// routing, so what the delete leaves is what a caller sees.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestA2ADeleteSkillAgainstTheDatabase ./internal/interfaces/http/handlers/...

type skillDeleteTenant struct {
	org, user uuid.UUID
}

func seedSkillDeleteTenant(t *testing.T, db *sql.DB, ctx context.Context) skillDeleteTenant {
	t.Helper()
	f := skillDeleteTenant{org: uuid.New(), user: uuid.New()}
	suffix := f.org.String()[:8]
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE organization_id = $1`, f.org)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, f.user)
		_, _ = db.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, f.org)
	})
	_, err := db.ExecContext(ctx,
		`INSERT INTO organizations (id, name, domain, created_at, updated_at) VALUES ($1, $2, $3, NOW(), NOW())`,
		f.org, "skill-delete-org-"+suffix, "skill-delete-"+suffix+".example.com")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO users (id, organization_id, email, name, password_hash, role, provider, provider_id, created_at, updated_at)
		 VALUES ($1, $2, $3, 'skill delete user', 'x', 'member', 'local', $4, NOW(), NOW())`,
		f.user, f.org, "skill-delete-"+suffix+"@example.com", "local-"+suffix)
	require.NoError(t, err)
	return f
}

func seedSkillDeleteAgent(t *testing.T, db *sql.DB, ctx context.Context, f skillDeleteTenant) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := db.ExecContext(ctx,
		`INSERT INTO agents (id, organization_id, name, display_name, description, agent_type,
		                     status, public_key, trust_score, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Skill Delete Agent', 'seeded by the skill delete suite',
		         'ai_agent', 'verified', 'unused-for-this-route', 0.5, $4, NOW(), NOW())`,
		id, f.org, "skill-delete-"+id.String()[:8], f.user)
	require.NoError(t, err)
	return id
}

// skillDeleteCaller is what the authentication middlewares leave for a
// handler: a user of an organization, or an agent credential.
type skillDeleteCaller struct {
	org, user, agent uuid.UUID
}

func (c skillDeleteCaller) locals(ctx fiber.Ctx) {
	ctx.Locals("organization_id", c.org)
	if c.agent != uuid.Nil {
		ctx.Locals("agent_id", c.agent)
		ctx.Locals("auth_method", "api_key")
		return
	}
	ctx.Locals("user_id", c.user)
	ctx.Locals("role", string(domain.RoleMember))
}

func TestA2ADeleteSkillAgainstTheDatabase(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping skill delete integration test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())
	ctx := context.Background()

	owner := seedSkillDeleteTenant(t, db, ctx)
	other := seedSkillDeleteTenant(t, db, ctx)
	agent := seedSkillDeleteAgent(t, db, ctx, owner)
	sibling := seedSkillDeleteAgent(t, db, ctx, owner)
	foreignAgent := seedSkillDeleteAgent(t, db, ctx, other)

	agentRepo := repository.NewAgentRepository(db)
	svc := application.NewA2AService(
		nil, repository.NewA2ASkillRepository(db),
		nil, nil, nil, repository.NewA2ATrustScoreRepository(db), nil, nil, nil, nil, nil,
		agentRepo, nil, nil, nil,
	)
	agentSvc := application.NewAgentService(agentRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewA2AHandler(svc, agentSvc, nil)

	send := func(as skillDeleteCaller, method, target, body string) (int, string) {
		t.Helper()
		app := fiber.New()
		app.Use(func(c fiber.Ctx) error {
			as.locals(c)
			return c.Next()
		})
		app.Post("/api/v1/a2a/skills", h.RegisterSkill)
		app.Get("/api/v1/a2a/agents/:id/skills", h.GetAgentSkills)
		app.Get("/api/v1/a2a/skills/search", h.SearchSkills)
		app.Delete("/api/v1/a2a/skills/:id", h.DeleteSkill)
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(raw)
	}

	ownerMember := skillDeleteCaller{org: owner.org, user: owner.user}
	otherMember := skillDeleteCaller{org: other.org, user: other.user}
	ownAgent := skillDeleteCaller{org: owner.org, agent: agent}
	siblingAgent := skillDeleteCaller{org: owner.org, agent: sibling}
	foreignCredential := skillDeleteCaller{org: other.org, agent: foreignAgent}

	// register stores a skill of the agent and returns the id it is answered with.
	name := "skill-delete-" + uuid.NewString()[:8]
	// word is in the description of each skill and of nothing else stored.
	word := "ledgerword" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	register := func(skillID string) string {
		t.Helper()
		status, body := send(ownerMember, fiber.MethodPost, "/api/v1/a2a/skills",
			`{"agentId":"`+agent.String()+`","id":"`+skillID+`","name":"`+name+" "+skillID+`","description":"reconciles `+word+`"}`)
		require.Equal(t, fiber.StatusCreated, status, body)
		var stored struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &stored))
		require.Len(t, stored.ID, 36, body)
		return stored.ID
	}
	// listed are the ids GET /api/v1/a2a/agents/:id/skills answers the owner.
	listed := func() []string {
		t.Helper()
		status, body := send(ownerMember, fiber.MethodGet, "/api/v1/a2a/agents/"+agent.String()+"/skills", "")
		require.Equal(t, fiber.StatusOK, status, body)
		var answer struct {
			Skills []struct {
				ID string `json:"id"`
			} `json:"skills"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &answer))
		ids := make([]string, 0, len(answer.Skills))
		for _, s := range answer.Skills {
			ids = append(ids, s.ID)
		}
		return ids
	}
	searched := func() string {
		t.Helper()
		status, body := send(ownerMember, fiber.MethodGet, "/api/v1/a2a/skills/search?q="+name, "")
		require.Equal(t, fiber.StatusOK, status, body)
		return body
	}
	// routed counts the agent's skills the intent routing matches.
	routed := func() int {
		t.Helper()
		agents, err := repository.NewA2ASkillRepository(db).SearchByIntent(ctx, word, 0, 100)
		require.NoError(t, err)
		n := 0
		for _, a := range agents {
			if a.AgentID == agent {
				n++
			}
		}
		return n
	}

	kept, target := register("keep"), register("reconcile")
	require.ElementsMatch(t, []string{kept, target}, listed())
	require.Contains(t, searched(), target)

	missing := uuid.NewString()
	missingStatus, missingBody := send(ownerMember, fiber.MethodDelete, "/api/v1/a2a/skills/"+missing, "")
	require.Equal(t, fiber.StatusNotFound, missingStatus)
	require.JSONEq(t, `{"error":"not found"}`, missingBody)

	for _, refused := range []struct {
		name string
		as   skillDeleteCaller
	}{
		{"a member of another organization", otherMember},
		{"another agent of the owning organization", siblingAgent},
		{"an agent of another organization", foreignCredential},
	} {
		t.Run(refused.name+" changes nothing and is answered as for a skill that does not exist", func(t *testing.T) {
			status, body := send(refused.as, fiber.MethodDelete, "/api/v1/a2a/skills/"+target, "")
			assert.Equal(t, missingStatus, status)
			assert.Equal(t, missingBody, body, "the same bytes a missing skill is answered with")
			assert.ElementsMatch(t, []string{kept, target}, listed())
			assert.Contains(t, searched(), target)
		})
	}

	t.Run("an id in the skillId form is a bad request and changes nothing", func(t *testing.T) {
		status, body := send(ownerMember, fiber.MethodDelete, "/api/v1/a2a/skills/reconcile", "")
		assert.Equal(t, fiber.StatusBadRequest, status, body)
		assert.ElementsMatch(t, []string{kept, target}, listed())
	})

	t.Run("a member of the owning organization deletes the one skill named", func(t *testing.T) {
		require.Equal(t, 2, routed(), "both skills are routed to before the delete")
		status, body := send(ownerMember, fiber.MethodDelete, "/api/v1/a2a/skills/"+target, "")
		assert.Equal(t, fiber.StatusNoContent, status, body)
		assert.Empty(t, body)
		assert.Equal(t, []string{kept}, listed(), "the deleted skill is no longer listed; the other one is")
		assert.NotContains(t, searched(), target)
		assert.Contains(t, searched(), kept)
		assert.Equal(t, 1, routed(), "the deleted skill is no longer routed to")

		status, body = send(ownerMember, fiber.MethodDelete, "/api/v1/a2a/skills/"+target, "")
		assert.Equal(t, missingStatus, status, "a second delete finds no skill")
		assert.Equal(t, missingBody, body)
	})

	t.Run("an agent credential deletes its own skill", func(t *testing.T) {
		status, body := send(ownAgent, fiber.MethodDelete, "/api/v1/a2a/skills/"+kept, "")
		assert.Equal(t, fiber.StatusNoContent, status, body)
		assert.Empty(t, listed())
		assert.Zero(t, routed(), "an agent with no skill is not routed to")
	})
}
