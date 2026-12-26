package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The A2A writes that name their acting agent through a row (a task's client,
// a consent's grantor) hold an agent credential to its own rows, and the sign
// routes sign only with a key the server already holds and record who asked.
// The body handlers are covered in a2a_body_channel_tenant_scope_test.go.

// rowBindingFixture adds to the body-channel fixture one task and one consent
// record of the caller's organization, both acted on by rowAgent.
type rowBindingFixture struct {
	*bodyChannelFixture
	rowAgent  uuid.UUID
	taskID    uuid.UUID
	consentID uuid.UUID
}

func newRowBindingFixture(rowAgent func(*bodyChannelFixture) uuid.UUID) *rowBindingFixture {
	f := &rowBindingFixture{bodyChannelFixture: newBodyChannelFixture(), taskID: uuid.New(), consentID: uuid.New()}
	f.rowAgent = rowAgent(f.bodyChannelFixture)
	f.handler.a2aReader = &MockA2AReaderImpl{
		GetA2ATaskFunc: func(_ context.Context, id uuid.UUID) (*domain.A2ATask, error) {
			return &domain.A2ATask{ID: id, ClientAgentID: f.rowAgent, RemoteAgentID: f.foreignAgent}, nil
		},
		GetConsentFunc: func(_ context.Context, id uuid.UUID) (*domain.A2AConsentRecord, error) {
			return &domain.A2AConsentRecord{ID: id, OrganizationID: &f.callerOrg, GrantorAgentID: f.rowAgent, RecipientAgentID: f.foreignAgent}, nil
		},
	}
	return f
}

type rowBindingSite struct {
	name, method, route string
	target              func(*rowBindingFixture) string
	handler             func(*A2AHandler) fiber.Handler
	body                string
	reached             func(*rowBindingFixture) bool
}

var rowBindingSites = []rowBindingSite{
	{
		name: "UpdateTaskState", method: "PUT", route: "/a2a/tasks/:id/state",
		target:  func(f *rowBindingFixture) string { return "/a2a/tasks/" + f.taskID.String() + "/state" },
		handler: func(h *A2AHandler) fiber.Handler { return h.UpdateTaskState },
		body:    `{"state":"COMPLETED"}`,
		reached: func(f *rowBindingFixture) bool {
			return f.writer.updatedTask != nil && *f.writer.updatedTask == f.taskID
		},
	},
	{
		name: "RevokeConsent", method: "POST", route: "/a2a/consent/:id/revoke",
		target:  func(f *rowBindingFixture) string { return "/a2a/consent/" + f.consentID.String() + "/revoke" },
		handler: func(h *A2AHandler) fiber.Handler { return h.RevokeConsent },
		body:    `{"reason":"no longer needed"}`,
		reached: func(f *rowBindingFixture) bool {
			return f.writer.revokedConsent != nil && *f.writer.revokedConsent == f.consentID
		},
	},
}

func callA2A(t *testing.T, h fiber.Handler, locals func(fiber.Ctx), method, route, target, body string) (int, string) {
	t.Helper()
	app := newTestApp()
	app.Add([]string{method}, route, func(c fiber.Ctx) error {
		locals(c)
		return h(c)
	})
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestA2ARowBinding_AnAgentActsOnlyOnItsOwnRows(t *testing.T) {
	for _, site := range rowBindingSites {
		t.Run(site.name+" row of the agent itself", func(t *testing.T) {
			f := newRowBindingFixture(func(b *bodyChannelFixture) uuid.UUID { return b.ownedAgent })
			status, body := callA2A(t, site.handler(f.handler), f.asAgent(f.ownedAgent), site.method, site.route, site.target(f), site.body)
			assert.Equal(t, fiber.StatusOK, status, "body: %s", body)
			assert.True(t, site.reached(f), "the service must be reached for the agent's own row")
		})
		t.Run(site.name+" row of a sibling agent of the same organization", func(t *testing.T) {
			f := newRowBindingFixture(func(b *bodyChannelFixture) uuid.UUID { return b.siblingAgent })
			status, body := callA2A(t, site.handler(f.handler), f.asAgent(f.ownedAgent), site.method, site.route, site.target(f), site.body)
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Contains(t, body, `"reasonCode":"agent_path_mismatch"`)
			assert.False(t, f.writer.reached(), "the service must not be reached for a sibling agent's row")
			assert.Empty(t, f.audit.rows, "a refused request writes no audit row")
			assert.NotContains(t, body, f.siblingAgent.String())
		})
		t.Run(site.name+" a user acts on any row of the organization", func(t *testing.T) {
			f := newRowBindingFixture(func(b *bodyChannelFixture) uuid.UUID { return b.siblingAgent })
			status, body := callA2A(t, site.handler(f.handler), f.asUser(), site.method, site.route, site.target(f), site.body)
			assert.Equal(t, fiber.StatusOK, status, "body: %s", body)
			assert.True(t, site.reached(f))
		})
	}
}

// A task of another organization stays not found for an agent credential: the
// organization is compared before the agent, so the binding's 403 never says
// that a foreign task exists.
func TestA2ARowBinding_AForeignTaskStaysNotFoundForAnAgent(t *testing.T) {
	site := rowBindingSites[0]
	f := newRowBindingFixture(func(b *bodyChannelFixture) uuid.UUID { return b.foreignAgent })
	status, body := callA2A(t, site.handler(f.handler), f.asAgent(f.ownedAgent), site.method, site.route, site.target(f), site.body)
	assert.Equal(t, fiber.StatusNotFound, status, "body: %s", body)
	assert.JSONEq(t, `{"error":"not found"}`, body)
	assert.False(t, f.writer.reached())
}

// A caller that authenticated with an agent's signature carries no user. The
// four handlers that record a user in the audit log answer it 401; they used
// to read the user with an unchecked type assertion, which panicked.
func TestA2AHandlersThatNeedAUserAnswerAnAgentSignedCaller401(t *testing.T) {
	for _, tc := range []struct {
		name, method, route string
		handler             func(*A2AHandler) fiber.Handler
		target              func(*bodyChannelFixture) string
		body                func(*bodyChannelFixture) string
	}{
		{
			name: "RecordConsent", method: "POST", route: "/a2a/consent",
			handler: func(h *A2AHandler) fiber.Handler { return h.RecordConsent },
			target:  func(*bodyChannelFixture) string { return "/a2a/consent" },
			body: func(f *bodyChannelFixture) string {
				return `{"userId":"end-user-1","grantorAgentId":"` + f.ownedAgent.String() + `","recipientAgentId":"` + f.foreignAgent.String() + `","scope":["calendar:read"]}`
			},
		},
		{
			name: "RegisterAgentCard", method: "POST", route: "/a2a/agents/:id/card",
			handler: func(h *A2AHandler) fiber.Handler { return h.RegisterAgentCard },
			target:  func(f *bodyChannelFixture) string { return "/a2a/agents/" + f.ownedAgent.String() + "/card" },
			body:    func(*bodyChannelFixture) string { return `{"cardUrl":"https://agent.example.com/card.json"}` },
		},
		{
			name: "RefreshCardAttestation", method: "POST", route: "/a2a/cards/:id/attestation",
			handler: func(h *A2AHandler) fiber.Handler { return h.RefreshCardAttestation },
			target:  func(f *bodyChannelFixture) string { return "/a2a/cards/" + f.ownedAgent.String() + "/attestation" },
			body:    func(*bodyChannelFixture) string { return `{}` },
		},
		{
			name: "ComputeA2ATrustScore", method: "POST", route: "/a2a/agents/:id/trust-score/compute",
			handler: func(h *A2AHandler) fiber.Handler { return h.ComputeA2ATrustScore },
			target: func(f *bodyChannelFixture) string {
				return "/a2a/agents/" + f.ownedAgent.String() + "/trust-score/compute"
			},
			body: func(*bodyChannelFixture) string { return `{}` },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBodyChannelFixture()
			agentSigned := func(c fiber.Ctx) {
				c.Locals("organization_id", f.callerOrg)
				c.Locals("agent_id", f.ownedAgent)
				c.Locals("auth_method", "ed25519")
			}
			status, body := callA2A(t, tc.handler(f.handler), agentSigned, tc.method, tc.route, tc.target(f), tc.body(f))
			assert.Equal(t, fiber.StatusUnauthorized, status, "body: %s", body)
			assert.JSONEq(t, `{"error":"User ID not found in context"}`, body)
			assert.False(t, f.writer.reached(), "no user, no write")
			assert.Empty(t, f.audit.rows)
		})
	}
}

type signSite struct {
	name, route string
	handler     func(*A2AHandler) fiber.Handler
	target      func(agent uuid.UUID) string
	body        func(agent uuid.UUID) string
}

// signedBody is the body the caller asks a signature over; signSecret marks it
// so a test can look for it where it must not be.
const signSecret = "do-not-record-this-body"

var signSites = []signSite{
	{
		name: "POST /a2a/agents/:id/sign", route: "/a2a/agents/:id/sign",
		handler: func(h *A2AHandler) fiber.Handler { return h.SignRequest },
		target:  func(agent uuid.UUID) string { return "/a2a/agents/" + agent.String() + "/sign" },
		body: func(uuid.UUID) string {
			return `{"method":"POST","path":"/api/v1/a2a/tasks","body":"` + signSecret + `"}`
		},
	},
	{
		name: "POST /a2a/sign", route: "/a2a/sign",
		handler: func(h *A2AHandler) fiber.Handler { return h.SignRequestAlt },
		target:  func(uuid.UUID) string { return "/a2a/sign" },
		body: func(agent uuid.UUID) string {
			return `{"agentId":"` + agent.String() + `","method":"POST","path":"/api/v1/a2a/tasks","body":"` + signSecret + `"}`
		},
	},
}

// A sign route answers an agent whose private key the server does not hold
// with 409 and the stated reason, not with a signature made by a key it just
// generated, and not with a 500.
func TestA2ASignRoutesRefuseAnAgentWithNoServerHeldKey(t *testing.T) {
	for _, site := range signSites {
		t.Run(site.name, func(t *testing.T) {
			f := newBodyChannelFixture()
			f.writer.signErr = application.ErrAgentNoServerSigningKey
			status, body := callA2A(t, site.handler(f.handler), f.asUser(), "POST", site.route, site.target(f.ownedAgent), site.body(f.ownedAgent))
			assert.Equal(t, fiber.StatusConflict, status, "body: %s", body)
			assert.JSONEq(t, `{"error":"`+A2ANoServerSigningKeyMessage+`"}`, body)
			assert.Contains(t, body, "no server-held signing key")

			require.Len(t, f.audit.rows, 1, "the refused asking is recorded")
			assert.Equal(t, "refused: no server-held signing key", f.audit.rows[0].Metadata["outcome"])
		})
	}
}

// Each sign route writes one audit row: who asked, the agent to sign as, the
// route, and the method and path of the request to sign. The body to sign and
// the signature are not in it.
func TestA2ASignRoutesWriteAnAuditRowWithoutTheBodyOrTheSignature(t *testing.T) {
	for _, site := range signSites {
		t.Run(site.name+" asked by a user", func(t *testing.T) {
			f := newBodyChannelFixture()
			status, body := callA2A(t, site.handler(f.handler), f.asUser(), "POST", site.route, site.target(f.siblingAgent), site.body(f.siblingAgent))
			require.Equal(t, fiber.StatusOK, status, "body: %s", body)
			require.Contains(t, body, `"signature":"sig"`)

			require.Len(t, f.audit.rows, 1)
			row := f.audit.rows[0]
			assert.Equal(t, f.callerOrg, row.OrganizationID)
			require.NotNil(t, row.UserID, "the user who asked")
			assert.Equal(t, f.userID, *row.UserID)
			assert.Equal(t, domain.AuditActionGenerate, row.Action)
			assert.Equal(t, "a2a_request_signature", row.ResourceType)
			assert.Equal(t, f.siblingAgent, row.ResourceID, "the agent to sign as")
			assert.Equal(t, f.siblingAgent, row.Metadata["agentId"])
			assert.Equal(t, "POST "+site.target(f.siblingAgent), row.Metadata["route"])
			assert.Equal(t, "POST", row.Metadata["method"])
			assert.Equal(t, "/api/v1/a2a/tasks", row.Metadata["path"])
			assert.Equal(t, "signed", row.Metadata["outcome"])

			written, err := json.Marshal(row)
			require.NoError(t, err)
			assert.NotContains(t, string(written), signSecret, "the body to sign is not recorded")
			assert.NotContains(t, string(written), `"sig"`, "the signature is not recorded")
			_, hasBody := row.Metadata["body"]
			assert.False(t, hasBody)
			_, hasSignature := row.Metadata["signature"]
			assert.False(t, hasSignature)
		})
		t.Run(site.name+" asked by an agent's signature", func(t *testing.T) {
			f := newBodyChannelFixture()
			agentSigned := func(c fiber.Ctx) {
				c.Locals("organization_id", f.callerOrg)
				c.Locals("agent_id", f.ownedAgent)
				c.Locals("auth_method", "ed25519")
			}
			status, body := callA2A(t, site.handler(f.handler), agentSigned, "POST", site.route, site.target(f.ownedAgent), site.body(f.ownedAgent))
			require.Equal(t, fiber.StatusOK, status, "body: %s", body)

			require.Len(t, f.audit.rows, 1)
			row := f.audit.rows[0]
			assert.Nil(t, row.UserID, "an agent's signature carries no user")
			require.NotNil(t, row.AgentID, "the agent that asked")
			assert.Equal(t, f.ownedAgent, *row.AgentID)
			assert.Equal(t, f.ownedAgent, row.ResourceID)
		})
	}
}

// The audit row keeps a bounded method and path: both come from the caller.
func TestA2ASignAuditRowBoundsTheMethodAndPath(t *testing.T) {
	site := signSites[1]
	f := newBodyChannelFixture()
	long := strings.Repeat("é", 4000)
	body := `{"agentId":"` + f.ownedAgent.String() + `","method":"` + long + `","path":"/` + long + `","body":""}`
	status, raw := callA2A(t, site.handler(f.handler), f.asUser(), "POST", site.route, site.target(f.ownedAgent), body)
	require.Equal(t, fiber.StatusOK, status, "body: %s", raw)
	require.Len(t, f.audit.rows, 1)
	method, _ := f.audit.rows[0].Metadata["method"].(string)
	path, _ := f.audit.rows[0].Metadata["path"].(string)
	assert.LessOrEqual(t, len(method), signAuditMethodMax)
	assert.LessOrEqual(t, len(path), signAuditPathMax)
	assert.True(t, strings.HasPrefix(long, method) && strings.HasPrefix("/"+long, path), "each is a prefix of what the caller sent")
	assert.True(t, json.Valid([]byte(`"`+method+`"`)), "cut on a rune boundary")
}
