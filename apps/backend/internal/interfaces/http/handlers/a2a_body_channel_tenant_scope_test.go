package handlers

import (
	"context"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The seven A2A write handlers that resolve the ACTING agent out of the
// request body (or, failing that, out of the context principal) hold the
// caller to it before any store is touched:
//
//   - an agent credential acts only as itself. Its own ID is admitted; any
//     other ID, a sibling agent of its own organization or an agent of another
//     one, is refused 403 agent_path_mismatch before any lookup, the answer
//     the path binding gives (middleware.BindAgentID);
//   - a user acts for any agent of the user's organization, and an agent of
//     another organization is refused with the read side's not-found shape.
//
// Subject-side identifiers (the attested agent, the security-check target,
// the task's remote agent, the consent's recipient) stay cross-organization
// by protocol.

// bodyWriterDouble stands in for A2AService on the write paths. Every call is
// recorded so a test can prove the service was, or was never, reached.
type bodyWriterDouble struct {
	registeredSkill   *domain.A2ASkill
	attestReq         *application.AttestSkillRequest
	securityReq       *domain.A2ASecurityCheckRequest
	signedAgentID     *uuid.UUID
	registeredCardReq *application.RegisterAgentCardRequest
	loggedTask        *application.LogA2ATaskRequest
	consentReq        *application.RecordConsentRequest
	updatedTask       *uuid.UUID
	revokedConsent    *uuid.UUID
	// deletedSkill is the skill id, organization and agent DeleteSkill was
	// given; deleteSkillErr, when set, is what it answers.
	deletedSkill   *[3]uuid.UUID
	deleteSkillErr error
	// signErr, when set, is what SignA2ARequest answers.
	signErr error
	// grantorOwned stands in for the service's own check of a consent's
	// grantor, which RecordConsent leaves to the service.
	grantorOwned func(uuid.UUID) bool
}

func (d *bodyWriterDouble) RegisterSkill(_ context.Context, skill *domain.A2ASkill) error {
	d.registeredSkill = skill
	return nil
}

func (d *bodyWriterDouble) DeleteSkill(_ context.Context, skillID, orgID, agentID uuid.UUID) error {
	d.deletedSkill = &[3]uuid.UUID{skillID, orgID, agentID}
	return d.deleteSkillErr
}

func (d *bodyWriterDouble) AttestSkill(_ context.Context, req application.AttestSkillRequest) (*domain.A2AAgentAttestation, error) {
	d.attestReq = &req
	return &domain.A2AAgentAttestation{ID: uuid.New(), AttestingAgentID: req.AttestingAgentID, AttestedAgentID: req.AttestedAgentID, SkillID: req.SkillID}, nil
}

func (d *bodyWriterDouble) CheckA2ASecurity(_ context.Context, req *domain.A2ASecurityCheckRequest) (*domain.A2ASecurityCheckResult, error) {
	d.securityReq = req
	return &domain.A2ASecurityCheckResult{Allowed: true}, nil
}

func (d *bodyWriterDouble) SignA2ARequest(_ context.Context, agentID uuid.UUID, _, _ string, _ []byte) (*domain.A2ARequestSignature, error) {
	d.signedAgentID = &agentID
	if d.signErr != nil {
		return nil, d.signErr
	}
	return &domain.A2ARequestSignature{AgentID: agentID, Signature: "sig"}, nil
}

func (d *bodyWriterDouble) RegisterAgentCard(_ context.Context, req application.RegisterAgentCardRequest) (*application.RegisterAgentCardResponse, error) {
	d.registeredCardReq = &req
	return &application.RegisterAgentCardResponse{}, nil
}

func (d *bodyWriterDouble) LogA2ATask(_ context.Context, req application.LogA2ATaskRequest) (*domain.A2ATask, error) {
	d.loggedTask = &req
	return &domain.A2ATask{ID: uuid.New(), ClientAgentID: req.ClientAgentID, RemoteAgentID: req.RemoteAgentID}, nil
}

func (d *bodyWriterDouble) UpdateA2ATaskState(_ context.Context, taskID uuid.UUID, _ domain.A2ATaskState, _, _ string) error {
	d.updatedTask = &taskID
	return nil
}

func (d *bodyWriterDouble) RecordConsent(_ context.Context, req application.RecordConsentRequest) (*domain.A2AConsentRecord, error) {
	if d.grantorOwned != nil && !d.grantorOwned(req.GrantorAgentID) {
		return nil, application.ErrConsentGrantorNotOwned
	}
	d.consentReq = &req
	return &domain.A2AConsentRecord{ID: uuid.New(), GrantorAgentID: req.GrantorAgentID, RecipientAgentID: req.RecipientAgentID}, nil
}

func (d *bodyWriterDouble) RevokeConsent(_ context.Context, consentID uuid.UUID, _ string) error {
	d.revokedConsent = &consentID
	return nil
}

func (d *bodyWriterDouble) reached() bool {
	return d.registeredSkill != nil || d.attestReq != nil || d.securityReq != nil || d.signedAgentID != nil ||
		d.registeredCardReq != nil || d.loggedTask != nil || d.consentReq != nil || d.updatedTask != nil || d.revokedConsent != nil ||
		d.deletedSkill != nil
}

// bodyChannelFixture: the caller's organization owns ownedAgent and
// siblingAgent; every other agent id the loader sees belongs to victimOrg.
type bodyChannelFixture struct {
	callerOrg, victimOrg uuid.UUID
	ownedAgent           uuid.UUID
	siblingAgent         uuid.UUID
	foreignAgent         uuid.UUID
	userID               uuid.UUID
	writer               *bodyWriterDouble
	audit                *cardReplaceAuditSink
	handler              *A2AHandler
	loaded               []uuid.UUID
}

func newBodyChannelFixture() *bodyChannelFixture {
	f := &bodyChannelFixture{
		callerOrg: uuid.New(), victimOrg: uuid.New(),
		ownedAgent: uuid.New(), siblingAgent: uuid.New(), foreignAgent: uuid.New(),
		userID: uuid.New(),
		audit:  &cardReplaceAuditSink{},
	}
	inCallerOrg := func(id uuid.UUID) bool { return id == f.ownedAgent || id == f.siblingAgent }
	agentSvc := &MockAgentServiceImpl{
		GetAgentFunc: func(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
			f.loaded = append(f.loaded, id)
			org := f.victimOrg
			if inCallerOrg(id) {
				org = f.callerOrg
			}
			return &domain.Agent{ID: id, OrganizationID: org, Name: "agent"}, nil
		},
	}
	// a2aService stays nil in every fixture: a call that went round the
	// double surfaces as a nil dereference, never as the asserted answer.
	f.writer = &bodyWriterDouble{grantorOwned: inCallerOrg}
	f.handler = &A2AHandler{
		a2aService:   nil,
		a2aWriter:    f.writer,
		agentService: agentSvc,
		auditService: application.NewAuditService(f.audit),
	}
	return f
}

// asAgent authenticates the caller as agent of the fixture's organization. It
// carries a user too, as an API key does: the key's owner.
func (f *bodyChannelFixture) asAgent(agent uuid.UUID) func(fiber.Ctx) {
	return func(c fiber.Ctx) {
		c.Locals("organization_id", f.callerOrg)
		c.Locals("agent_id", agent)
		c.Locals("user_id", f.userID)
		c.Locals("auth_method", "api_key")
	}
}

// asUser authenticates the caller as a member of the fixture's organization,
// with no agent principal, as a user JWT does.
func (f *bodyChannelFixture) asUser() func(fiber.Ctx) {
	return func(c fiber.Ctx) {
		c.Locals("organization_id", f.callerOrg)
		c.Locals("user_id", f.userID)
		c.Locals("role", string(domain.RoleMember))
	}
}

type bodyChannelSite struct {
	name    string
	route   string
	handler func(*A2AHandler) fiber.Handler
	// body renders the request for the given ACTOR id ("" = omit the actor
	// field so the handler falls back to the context principal); the subject
	// id, where the endpoint has one, is always the foreign agent.
	body func(actor string, foreign uuid.UUID) string
	// reached reports whether the double saw the call, and with which actor.
	reached func(*bodyWriterDouble) (bool, uuid.UUID)
	success int
	// alreadyBound marks the one site that bound an agent credential to its
	// own id before this rule covered the other six.
	alreadyBound bool
	// scopedByService marks a site whose handler leaves the organization
	// check of the acting agent to the service and has no context fallback:
	// the actor is a required member of the body.
	scopedByService bool
	// notFound is the body a user naming an agent of another organization is
	// answered with.
	notFound string
}

var bodyChannelSites = []bodyChannelSite{
	{
		name: "RegisterSkill", route: "/a2a/skills",
		handler: func(h *A2AHandler) fiber.Handler { return h.RegisterSkill },
		body: func(actor string, _ uuid.UUID) string {
			if actor == "" {
				return `{"id":"skill-1","name":"Skill"}`
			}
			return `{"agentId":"` + actor + `","id":"skill-1","name":"Skill"}`
		},
		reached: func(d *bodyWriterDouble) (bool, uuid.UUID) {
			if d.registeredSkill == nil {
				return false, uuid.Nil
			}
			return true, d.registeredSkill.AgentID
		},
		success: fiber.StatusCreated,
	},
	{
		name: "AttestSkill", route: "/a2a/attestations",
		handler: func(h *A2AHandler) fiber.Handler { return h.AttestSkill },
		body: func(actor string, foreign uuid.UUID) string {
			attested := `"attestedAgentId":"` + foreign.String() + `","skillId":"skill-1","attestationType":"peer","confidence":0.9`
			if actor == "" {
				return `{` + attested + `}`
			}
			return `{"attestingAgentId":"` + actor + `",` + attested + `}`
		},
		reached: func(d *bodyWriterDouble) (bool, uuid.UUID) {
			if d.attestReq == nil {
				return false, uuid.Nil
			}
			return true, d.attestReq.AttestingAgentID
		},
		success: fiber.StatusCreated,
	},
	{
		name: "CheckSecurity", route: "/a2a/security/check",
		handler: func(h *A2AHandler) fiber.Handler { return h.CheckSecurity },
		body: func(actor string, foreign uuid.UUID) string {
			target := `"targetAgentId":"` + foreign.String() + `","skillId":"skill-1"`
			if actor == "" {
				return `{` + target + `}`
			}
			return `{"requestingAgentId":"` + actor + `",` + target + `}`
		},
		reached: func(d *bodyWriterDouble) (bool, uuid.UUID) {
			if d.securityReq == nil {
				return false, uuid.Nil
			}
			return true, d.securityReq.RequestingAgentID
		},
		success: fiber.StatusOK,
	},
	{
		name: "SignRequestAlt", route: "/a2a/sign",
		handler: func(h *A2AHandler) fiber.Handler { return h.SignRequestAlt },
		body: func(actor string, _ uuid.UUID) string {
			if actor == "" {
				return `{"method":"POST","path":"/x","body":"{}"}`
			}
			return `{"agentId":"` + actor + `","method":"POST","path":"/x","body":"{}"}`
		},
		reached: func(d *bodyWriterDouble) (bool, uuid.UUID) {
			if d.signedAgentID == nil {
				return false, uuid.Nil
			}
			return true, *d.signedAgentID
		},
		success: fiber.StatusOK,
	},
	{
		name: "LogTask", route: "/a2a/tasks",
		handler: func(h *A2AHandler) fiber.Handler { return h.LogTask },
		body: func(actor string, foreign uuid.UUID) string {
			task := `"targetAgentId":"` + foreign.String() + `","taskId":"task-1","taskType":"summarize"`
			if actor == "" {
				return `{` + task + `}`
			}
			return `{"clientAgentId":"` + actor + `",` + task + `}`
		},
		reached: func(d *bodyWriterDouble) (bool, uuid.UUID) {
			if d.loggedTask == nil {
				return false, uuid.Nil
			}
			return true, d.loggedTask.ClientAgentID
		},
		success: fiber.StatusCreated,
	},
	{
		name: "RecordConsent", route: "/a2a/consent",
		handler: func(h *A2AHandler) fiber.Handler { return h.RecordConsent },
		body: func(actor string, foreign uuid.UUID) string {
			consent := `"userId":"end-user-1","recipientAgentId":"` + foreign.String() + `","scope":["calendar:read"],"purpose":"scheduling"`
			if actor == "" {
				return `{` + consent + `}`
			}
			return `{"grantorAgentId":"` + actor + `",` + consent + `}`
		},
		reached: func(d *bodyWriterDouble) (bool, uuid.UUID) {
			if d.consentReq == nil {
				return false, uuid.Nil
			}
			return true, d.consentReq.GrantorAgentID
		},
		success:         fiber.StatusCreated,
		scopedByService: true,
		notFound:        `{"error":"Grantor agent not found"}`,
	},
	{
		name: "RegisterAgentCardAlt", route: "/a2a/cards",
		handler: func(h *A2AHandler) fiber.Handler { return h.RegisterAgentCardAlt },
		body: func(actor string, _ uuid.UUID) string {
			if actor == "" {
				return `{"cardUrl":"https://agent.example.com/.well-known/agent.json"}`
			}
			return `{"agentId":"` + actor + `","cardUrl":"https://agent.example.com/.well-known/agent.json"}`
		},
		reached: func(d *bodyWriterDouble) (bool, uuid.UUID) {
			if d.registeredCardReq == nil {
				return false, uuid.Nil
			}
			return true, d.registeredCardReq.AgentID
		},
		success:      fiber.StatusCreated,
		alreadyBound: true,
	},
}

func postBodyChannel(t *testing.T, site bodyChannelSite, h *A2AHandler, locals func(fiber.Ctx), body string) (int, string) {
	t.Helper()
	// The package's test app preserves a response the handler already wrote
	// when it returns ErrUnauthorized, which is how the 401 the guard writes
	// is observable here (the default fiber error handler would overwrite it).
	app := newTestApp()
	app.Post(site.route, func(c fiber.Ctx) error {
		locals(c)
		return site.handler(h)(c)
	})
	req := httptest.NewRequest("POST", site.route, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// An agent credential naming its own ID as the actor is admitted, and the
// service sees that ID. The subject may be an agent of another organization.
func TestA2ABodyChannel_AnAgentActingAsItselfReachesTheService(t *testing.T) {
	for _, site := range bodyChannelSites {
		t.Run(site.name+" own agent, foreign subject", func(t *testing.T) {
			f := newBodyChannelFixture()
			status, body := postBodyChannel(t, site, f.handler, f.asAgent(f.ownedAgent), site.body(f.ownedAgent.String(), f.foreignAgent))
			assert.Equal(t, site.success, status, "body: %s", body)
			reached, actor := site.reached(f.writer)
			assert.True(t, reached, "the service must be reached for the agent's own ID")
			assert.Equal(t, f.ownedAgent, actor, "the service must see the resolved actor")
		})
	}
}

// An agent credential naming a sibling agent of its own organization as the
// actor is refused before any lookup, with the path binding's answer, and the
// service is never reached. Sharing an organization is not enough.
func TestA2ABodyChannel_AnAgentNamingASiblingAgentIsRefused(t *testing.T) {
	for _, site := range bodyChannelSites {
		t.Run(site.name+" sibling agent of the same organization in the body", func(t *testing.T) {
			f := newBodyChannelFixture()
			status, body := postBodyChannel(t, site, f.handler, f.asAgent(f.ownedAgent), site.body(f.siblingAgent.String(), f.foreignAgent))
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Contains(t, body, `"reasonCode":"agent_path_mismatch"`)
			assert.Empty(t, f.loaded, "refused before any lookup")
			assert.False(t, f.writer.reached(), "the service must not be reached for a sibling agent")
			assert.Empty(t, f.audit.rows, "a refused request writes no audit row")
			assert.NotContains(t, body, f.siblingAgent.String())
		})
	}
}

// An agent credential naming an agent of another organization gets the same
// refusal as for a sibling: the answer does not say which it was.
func TestA2ABodyChannel_CrossOrgActorInTheBodyIsRefused(t *testing.T) {
	for _, site := range bodyChannelSites {
		t.Run(site.name+" agent credential, foreign actor in the body", func(t *testing.T) {
			f := newBodyChannelFixture()
			sibling, _ := postBodyChannel(t, site, f.handler, f.asAgent(f.ownedAgent), site.body(f.siblingAgent.String(), f.foreignAgent))
			status, body := postBodyChannel(t, site, f.handler, f.asAgent(f.ownedAgent), site.body(f.foreignAgent.String(), f.foreignAgent))
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Equal(t, sibling, status, "a foreign agent and a sibling agent are answered alike")
			assert.Contains(t, body, `"reasonCode":"agent_path_mismatch"`)
			assert.Empty(t, f.loaded, "bound before any lookup")
			assert.False(t, f.writer.reached(), "no write for a foreign actor")
			assert.NotContains(t, body, f.foreignAgent.String())
			assert.NotContains(t, body, f.victimOrg.String())
		})
		t.Run(site.name+" user, foreign actor in the body", func(t *testing.T) {
			f := newBodyChannelFixture()
			status, body := postBodyChannel(t, site, f.handler, f.asUser(), site.body(f.foreignAgent.String(), f.foreignAgent))
			assert.Equal(t, fiber.StatusNotFound, status, "body: %s", body)
			if site.scopedByService {
				assert.JSONEq(t, site.notFound, body)
			} else {
				assert.JSONEq(t, `{"error":"not found"}`, body, "the refusal is silent about existence")
				assert.Contains(t, f.loaded, f.foreignAgent, "the guard must load the resolved actor")
			}
			assert.False(t, f.writer.reached(), "no write for a foreign actor")
			assert.NotContains(t, body, f.foreignAgent.String())
			assert.NotContains(t, body, f.victimOrg.String())
		})
	}
}

// A user has no agent to be bound to: any agent of the user's organization
// may be named as the actor. The route's role middleware decides which users
// get this far.
func TestA2ABodyChannel_AUserActsForAnyAgentOfTheOrganization(t *testing.T) {
	for _, site := range bodyChannelSites {
		t.Run(site.name, func(t *testing.T) {
			f := newBodyChannelFixture()
			for _, agent := range []uuid.UUID{f.ownedAgent, f.siblingAgent} {
				status, body := postBodyChannel(t, site, f.handler, f.asUser(), site.body(agent.String(), f.foreignAgent))
				assert.Equal(t, site.success, status, "body: %s", body)
				reached, actor := site.reached(f.writer)
				assert.True(t, reached)
				assert.Equal(t, agent, actor)
			}
		})
	}
}

func TestA2ABodyChannel_ContextFallbackIsStillChecked(t *testing.T) {
	for _, site := range bodyChannelSites {
		if site.scopedByService {
			// The actor is a required member: with none in the body the
			// agent credential named no ID of its own and is refused.
			t.Run(site.name+" absent actor field is not the agent's own ID", func(t *testing.T) {
				f := newBodyChannelFixture()
				status, body := postBodyChannel(t, site, f.handler, f.asAgent(f.ownedAgent), site.body("", f.foreignAgent))
				assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
				assert.False(t, f.writer.reached())
			})
			continue
		}
		t.Run(site.name+" absent actor field, owned principal", func(t *testing.T) {
			f := newBodyChannelFixture()
			status, body := postBodyChannel(t, site, f.handler, f.asAgent(f.ownedAgent), site.body("", f.foreignAgent))
			assert.Equal(t, site.success, status, "body: %s", body)
			reached, actor := site.reached(f.writer)
			assert.True(t, reached)
			assert.Equal(t, f.ownedAgent, actor)
		})
		t.Run(site.name+" absent actor field, foreign principal is refused", func(t *testing.T) {
			f := newBodyChannelFixture()
			status, body := postBodyChannel(t, site, f.handler, f.asAgent(f.foreignAgent), site.body("", f.foreignAgent))
			assert.Equal(t, fiber.StatusNotFound, status, "body: %s", body)
			assert.JSONEq(t, `{"error":"not found"}`, body)
			assert.False(t, f.writer.reached())
		})
	}
}

func TestA2ABodyChannel_NoOrganizationInContextIs401(t *testing.T) {
	for _, site := range bodyChannelSites {
		t.Run(site.name, func(t *testing.T) {
			f := newBodyChannelFixture()
			status, body := postBodyChannel(t, site, f.handler, func(c fiber.Ctx) {
				c.Locals("agent_id", f.ownedAgent)
				c.Locals("user_id", f.userID)
			}, site.body(f.ownedAgent.String(), f.foreignAgent))
			assert.Equal(t, fiber.StatusUnauthorized, status, "body: %s", body)
			assert.JSONEq(t, `{"error":"Organization ID not found in context"}`, body)
			assert.False(t, f.writer.reached(), "no organization, no write")
		})
	}
}

// Every site but the one bound before this rule is one the rule changed: the
// list names them so a site added without the binding is noticed here.
func TestA2ABodyChannel_SitesCoverTheSixBodyHandlersAndTheCardAlias(t *testing.T) {
	var newlyBound, already []string
	for _, site := range bodyChannelSites {
		if site.alreadyBound {
			already = append(already, site.name)
		} else {
			newlyBound = append(newlyBound, site.name)
		}
	}
	assert.Equal(t, []string{"RegisterSkill", "AttestSkill", "CheckSecurity", "SignRequestAlt", "LogTask", "RecordConsent"}, newlyBound)
	assert.Equal(t, []string{"RegisterAgentCardAlt"}, already)
}

func TestCapabilityHandler_HasNoVerifyActionMethod(t *testing.T) {
	// The unmounted request-body handler is gone from the tree; the service
	// method of the same name (CapabilityService.VerifyAction) is untouched.
	_, found := reflect.TypeOf(&CapabilityHandler{}).MethodByName("VerifyAction")
	assert.False(t, found, "CapabilityHandler.VerifyAction must be absent: it took agentId from the body with no organization predicate and no route served it")
}
