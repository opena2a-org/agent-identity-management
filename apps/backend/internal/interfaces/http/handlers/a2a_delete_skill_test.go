package handlers

// DELETE /api/v1/a2a/skills/:id deletes the one stored skill its id names,
// and only for a caller the skill belongs to.
//
// The handler runs on a store that holds skill rows, each with the agent that
// holds it, and agents, each with its organization: what a2a_skills and
// agents hold. GET /api/v1/a2a/agents/:id/skills reads the same store, so a
// deleted skill is shown to leave the list and a refused delete to leave it
// there. The statements themselves are covered beside the repository.

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

type deleteSkillStore struct {
	mu     sync.Mutex
	agents map[uuid.UUID]uuid.UUID // agent -> its organization
	skills []*domain.A2ASkill
}

func (s *deleteSkillStore) GetAgentSkills(_ context.Context, agentID uuid.UUID) ([]*domain.A2ASkill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*domain.A2ASkill, 0)
	for _, skill := range s.skills {
		if skill.AgentID == agentID {
			cp := *skill
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (s *deleteSkillStore) GetSkillOwner(_ context.Context, skillID uuid.UUID) (*domain.A2ASkillOwner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, skill := range s.skills {
		if skill.ID == skillID {
			return &domain.A2ASkillOwner{ID: skill.ID, AgentID: skill.AgentID, OrganizationID: s.agents[skill.AgentID]}, nil
		}
	}
	return nil, nil
}

func (s *deleteSkillStore) DeleteSkill(_ context.Context, skillID, agentID uuid.UUID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, skill := range s.skills {
		if skill.ID == skillID && skill.AgentID == agentID {
			s.skills = append(s.skills[:i], s.skills[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

// deleteSkillCaller is what the authentication middleware leaves in the
// request context: a user session carries a role and no agent, an agent
// credential carries an agent and no role.
type deleteSkillCaller struct {
	org   uuid.UUID
	role  domain.UserRole
	agent uuid.UUID
}

type deleteSkillFixture struct {
	store *deleteSkillStore
	h     *A2AHandler

	org, otherOrg           uuid.UUID
	agent, sibling, foreign uuid.UUID // sibling is in org, foreign in otherOrg
	summarize, translate    uuid.UUID // two skills of agent
	siblingSkill            uuid.UUID
}

func newDeleteSkillFixture() *deleteSkillFixture {
	f := &deleteSkillFixture{
		org: uuid.New(), otherOrg: uuid.New(),
		agent: uuid.New(), sibling: uuid.New(), foreign: uuid.New(),
		summarize: uuid.New(), translate: uuid.New(), siblingSkill: uuid.New(),
	}
	f.store = &deleteSkillStore{
		agents: map[uuid.UUID]uuid.UUID{f.agent: f.org, f.sibling: f.org, f.foreign: f.otherOrg},
		skills: []*domain.A2ASkill{
			{ID: f.summarize, AgentID: f.agent, SkillID: "summarize", Name: "Summarize"},
			{ID: f.translate, AgentID: f.agent, SkillID: "translate", Name: "Translate"},
			// The sibling names its skill as the agent names one of its own:
			// a skillId is unique within one agent only.
			{ID: f.siblingSkill, AgentID: f.sibling, SkillID: "summarize", Name: "Summarize"},
		},
	}
	f.h = &A2AHandler{
		a2aSkills: f.store,
		agentService: &MockAgentServiceImpl{
			GetAgentFunc: func(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
				org, ok := f.store.agents[id]
				if !ok {
					return nil, assert.AnError
				}
				return &domain.Agent{ID: id, OrganizationID: org}, nil
			},
		},
	}
	return f
}

func (f *deleteSkillFixture) member(org uuid.UUID) deleteSkillCaller {
	return deleteSkillCaller{org: org, role: domain.RoleMember}
}

func (f *deleteSkillFixture) credential(agent uuid.UUID) deleteSkillCaller {
	return deleteSkillCaller{org: f.store.agents[agent], agent: agent}
}

func (f *deleteSkillFixture) do(t *testing.T, caller deleteSkillCaller, method, target string) (int, string) {
	t.Helper()
	app := fiber.New()
	as := func(c fiber.Ctx) error {
		c.Locals("organization_id", caller.org)
		if caller.agent != uuid.Nil {
			c.Locals("agent_id", caller.agent)
		} else {
			c.Locals("user_id", uuid.New())
			c.Locals("role", string(caller.role))
		}
		return c.Next()
	}
	app.Delete("/api/v1/a2a/skills/:id", as, f.h.DeleteSkill)
	app.Get("/api/v1/a2a/agents/:id/skills", as, f.h.GetAgentSkills)

	resp, err := app.Test(httptest.NewRequest(method, target, nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

func (f *deleteSkillFixture) delete(t *testing.T, caller deleteSkillCaller, id string) (int, string) {
	t.Helper()
	return f.do(t, caller, fiber.MethodDelete, "/api/v1/a2a/skills/"+id)
}

// listed is the stored ids GET /api/v1/a2a/agents/:id/skills lists for agent,
// read as a member of the agent's organization.
func (f *deleteSkillFixture) listed(t *testing.T, agent uuid.UUID) []string {
	t.Helper()
	status, body := f.do(t, f.member(f.store.agents[agent]), fiber.MethodGet, "/api/v1/a2a/agents/"+agent.String()+"/skills")
	require.Equal(t, fiber.StatusOK, status, body)
	var reply struct {
		Skills []struct {
			ID string `json:"id"`
		} `json:"skills"`
		Count int `json:"count"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &reply), body)
	ids := make([]string, 0, len(reply.Skills))
	for _, skill := range reply.Skills {
		ids = append(ids, skill.ID)
	}
	require.Equal(t, len(ids), reply.Count)
	return ids
}

const deleteSkillNotFound = `{"error":"not found"}`

func TestDeleteSkillByAMemberOfTheOwningOrganizationTakesItOutOfTheList(t *testing.T) {
	for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleManager, domain.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			f := newDeleteSkillFixture()
			require.ElementsMatch(t, []string{f.summarize.String(), f.translate.String()}, f.listed(t, f.agent))

			status, body := f.delete(t, deleteSkillCaller{org: f.org, role: role}, f.summarize.String())
			assert.Equal(t, fiber.StatusNoContent, status, body)
			assert.Empty(t, body)

			assert.Equal(t, []string{f.translate.String()}, f.listed(t, f.agent), "the one skill named is gone and no other")
			assert.Equal(t, []string{f.siblingSkill.String()}, f.listed(t, f.sibling), "another agent's skill of the same skillId stays")

			// It is gone, so naming it again is naming nothing.
			status, body = f.delete(t, deleteSkillCaller{org: f.org, role: role}, f.summarize.String())
			assert.Equal(t, fiber.StatusNotFound, status)
			assert.JSONEq(t, deleteSkillNotFound, body)
		})
	}
}

func TestDeleteSkillByTheAgentsOwnCredentialTakesItOutOfTheList(t *testing.T) {
	f := newDeleteSkillFixture()

	status, body := f.delete(t, f.credential(f.agent), f.translate.String())
	assert.Equal(t, fiber.StatusNoContent, status, body)
	assert.Equal(t, []string{f.summarize.String()}, f.listed(t, f.agent))
}

// A skill that is not the caller's is answered as a skill that does not
// exist is, byte for byte, and stays where it was.
func TestDeleteSkillThatIsNotTheCallersChangesNothingAndAnswersNotFound(t *testing.T) {
	f := newDeleteSkillFixture()
	missingStatus, missingBody := f.delete(t, f.member(f.org), uuid.NewString())
	require.Equal(t, fiber.StatusNotFound, missingStatus)
	require.JSONEq(t, deleteSkillNotFound, missingBody)

	for name, caller := range map[string]deleteSkillCaller{
		"a member of another organization":                   f.member(f.otherOrg),
		"an admin of another organization":                   {org: f.otherOrg, role: domain.RoleAdmin},
		"the credential of another organization's agent":     f.credential(f.foreign),
		"the credential of another agent of the same org":    f.credential(f.sibling),
		"an agent credential asking for an unknown skill id": f.credential(f.agent),
	} {
		t.Run(name, func(t *testing.T) {
			id := f.summarize.String()
			if name == "an agent credential asking for an unknown skill id" {
				id = uuid.NewString()
			}
			status, body := f.delete(t, caller, id)
			assert.Equal(t, missingStatus, status)
			assert.Equal(t, missingBody, body, "the answer is the one a skill that does not exist gets")
			assert.ElementsMatch(t, []string{f.summarize.String(), f.translate.String()}, f.listed(t, f.agent), "nothing is deleted")
		})
	}
}

// An agent credential whose agent_id could not be read as an agent's UUID
// takes the agent path and owns nothing; it is never read as a user.
func TestDeleteSkillWithAnUnreadableAgentPrincipalOwnsNothing(t *testing.T) {
	f := newDeleteSkillFixture()
	app := fiber.New()
	app.Delete("/api/v1/a2a/skills/:id", func(c fiber.Ctx) error {
		c.Locals("organization_id", f.org)
		c.Locals("agent_id", f.agent.String()) // text, not the UUID the authenticators set
		c.Locals("role", string(domain.RoleAdmin))
		return f.h.DeleteSkill(c)
	})
	resp, err := app.Test(httptest.NewRequest(fiber.MethodDelete, "/api/v1/a2a/skills/"+f.summarize.String(), nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	assert.Equal(t, fiber.StatusNotFound, resp.StatusCode)
	assert.JSONEq(t, deleteSkillNotFound, string(raw))
	assert.Len(t, f.listed(t, f.agent), 2)
}

// A user below the member role is refused before the id is read, with the
// answer the member gate gives on the other member writes.
func TestDeleteSkillIsRefusedToAUserBelowMember(t *testing.T) {
	for _, role := range []domain.UserRole{domain.RoleViewer, "service", ""} {
		t.Run("role "+string(role), func(t *testing.T) {
			f := newDeleteSkillFixture()
			for _, id := range []string{f.summarize.String(), uuid.NewString(), "summarize"} {
				status, body := f.delete(t, deleteSkillCaller{org: f.org, role: role}, id)
				assert.Equal(t, fiber.StatusForbidden, status)
				assert.JSONEq(t, `{"error":"Member access required (viewers cannot perform this action)"}`, body)
			}
			assert.ElementsMatch(t, []string{f.summarize.String(), f.translate.String()}, f.listed(t, f.agent), "nothing is deleted")
		})
	}
}

// The id is the UUID a skill is stored under. A skill's own skillId names a
// skill of each agent that uses it, so it is refused, not looked up.
func TestDeleteSkillRefusesAnIDThatIsNotAStoredSkillID(t *testing.T) {
	f := newDeleteSkillFixture()
	for _, caller := range []deleteSkillCaller{f.member(f.org), f.credential(f.agent)} {
		for _, id := range []string{"summarize", "skill-123", f.summarize.String() + "0"} {
			status, body := f.delete(t, caller, id)
			assert.Equal(t, fiber.StatusBadRequest, status, id)
			assert.JSONEq(t, `{"error":"id must be the UUID of a stored skill: the \"id\" a skill is listed with, not its \"skillId\""}`, body)
		}
	}
	assert.Len(t, f.listed(t, f.agent), 2, "nothing is deleted")
}
