package handlers

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The signed verification routes record violations through the same decision
// as verify-capability, so they take the same cause: the older body as a
// member beside the signed ones, a signed statement as a member of its
// payload.

// verificationCauseFixture is a verification handler on both mounts whose
// capability decision keeps the cause it was asked with. The JWT mount is
// reached as the session of person.
type verificationCauseFixture struct {
	app     *fiber.App
	bodies  *riskLevelFixture
	agentID uuid.UUID
	person  uuid.UUID

	decisions int
	causes    []domain.ViolationCause
}

func newVerificationCauseFixture(t *testing.T) *verificationCauseFixture {
	t.Helper()
	signer := newStatementSigner(t)
	f := &verificationCauseFixture{bodies: &riskLevelFixture{signer: signer}, agentID: signer.agentID, person: uuid.New()}
	agent := &domain.Agent{
		ID:             signer.agentID,
		OrganizationID: uuid.New(),
		Name:           "cause-agent",
		DisplayName:    "Cause Agent",
		Status:         domain.AgentStatusVerified,
		PublicKey:      signer.registeredKey(),
		TrustScore:     0.8,
	}

	agentSvc := &MockAgentServiceForVerificationImpl{}
	agentSvc.GetAgentFunc = func(context.Context, uuid.UUID) (*domain.Agent, error) {
		copied := *agent
		return &copied, nil
	}
	agentSvc.VerifyCapabilityFunc = func(ctx context.Context, id uuid.UUID, _ string, _ string, _ map[string]interface{}, _ string) (bool, string, uuid.UUID, error) {
		f.decisions++
		f.causes = append(f.causes, application.ViolationCauseFor(ctx, id))
		return false, "Capability not granted", uuid.New(), nil
	}
	agentSvc.HasCapabilityNoAlertFunc = func(context.Context, uuid.UUID, string, string) (bool, error) {
		return false, nil
	}

	handler := NewVerificationHandlerWithInterfaces(
		agentSvc,
		&MockAuditServiceForVerificationImpl{},
		&MockAlertServiceForVerificationImpl{},
		&MockVerificationEventServiceForVerificationImpl{},
		&MockOrganizationRepositoryerImpl{GetByIDFunc: func(id uuid.UUID) (*domain.Organization, error) {
			return &domain.Organization{ID: id, EnforcementMode: domain.EnforcementModeStrict}, nil
		}},
	).WithActionRequestNonces(newMemoryAdmitter())

	f.app = fiber.New()
	f.app.Post(sdkVerificationsPath, handler.CreateVerification)
	jwt := f.app.Group(jwtVerificationsPath)
	jwt.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", agent.OrganizationID)
		c.Locals("user_id", f.person)
		return c.Next()
	})
	jwt.Post("/", handler.CreateVerification)
	return f
}

// post sends body to path and returns the status, and the cause the decision
// was made with when one was made.
func (f *verificationCauseFixture) post(t *testing.T, path string, body []byte) (status int, cause domain.ViolationCause, decided bool) {
	t.Helper()
	before := f.decisions
	req := httptest.NewRequest("POST", path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.ReadAll(resp.Body)
	if f.decisions == before {
		return resp.StatusCode, domain.ViolationCause{}, false
	}
	return resp.StatusCode, f.causes[len(f.causes)-1], true
}

func (f *verificationCauseFixture) older(t *testing.T, cause any) []byte {
	t.Helper()
	extra := map[string]any{}
	if cause != nil {
		extra["cause"] = cause
	}
	return f.bodies.olderBody(t, "db:write", extra)
}

func (f *verificationCauseFixture) statement(t *testing.T, causeMember string) []byte {
	t.Helper()
	extra := ""
	if causeMember != "" {
		extra = `,"cause":` + causeMember
	}
	return f.bodies.statement(t, "db:write", extra)
}

// Both body forms, on both mounts, carry the stated cause to the decision
// that records the violation; a request without one states none.
func TestVerification_BothBodyFormsCarryTheStatedCause(t *testing.T) {
	want := domain.ViolationCause{Kind: domain.ViolationCauseToolResult, Ref: "tool call 3: search_documents", Standing: domain.ViolationCauseUnproven}

	for _, path := range []string{sdkVerificationsPath, jwtVerificationsPath} {
		t.Run(path, func(t *testing.T) {
			f := newVerificationCauseFixture(t)

			_, cause, decided := f.post(t, path, f.older(t, map[string]any{"kind": "tool_result", "ref": "tool call 3: search_documents"}))
			require.True(t, decided, "the older body is decided")
			assert.Equal(t, want, cause, "the older body")

			_, cause, decided = f.post(t, path, f.statement(t, `{"kind":"tool_result","ref":"tool call 3: search_documents"}`))
			require.True(t, decided, "the signed statement is decided")
			assert.Equal(t, want, cause, "the signed statement")

			_, cause, decided = f.post(t, path, f.statement(t, `{"kind":"agent_plan"}`))
			require.True(t, decided)
			assert.Equal(t, domain.ViolationCause{Kind: domain.ViolationCauseAgentPlan, Standing: domain.ViolationCauseUnproven}, cause, "a kind alone")

			_, cause, decided = f.post(t, path, f.older(t, nil))
			require.True(t, decided)
			assert.False(t, cause.Stated(), "the older body without a cause")

			_, cause, decided = f.post(t, path, f.statement(t, ""))
			require.True(t, decided)
			assert.False(t, cause.Stated(), "the signed statement without a cause")
		})
	}
}

// A cause the service does not accept is answered 400 on both forms, and
// nothing is decided or recorded.
func TestVerification_BothBodyFormsRefuseACauseTheServiceDoesNotAccept(t *testing.T) {
	f := newVerificationCauseFixture(t)
	for _, tc := range []struct {
		name      string
		older     any
		statement string
	}{
		{"an IP address", map[string]any{"kind": "tool_server", "ref": "10.0.0.7"}, `{"kind":"tool_server","ref":"10.0.0.7"}`},
		{"an IP address with a path", map[string]any{"kind": "tool_server", "ref": "10.0.0.7/admin"}, `{"kind":"tool_server","ref":"10.0.0.7/admin"}`},
		{"a host and a port", map[string]any{"kind": "tool_server", "ref": "db.internal:5432"}, `{"kind":"tool_server","ref":"db.internal:5432"}`},
		{"a NUL byte", map[string]any{"kind": "tool_result", "ref": "tool\x00call"}, `{"kind":"tool_result","ref":"tool\u0000call"}`},
		{"a kind outside the six", map[string]any{"kind": "source_ip", "ref": "somewhere"}, `{"kind":"source_ip","ref":"somewhere"}`},
		{"no kind", map[string]any{"ref": "somewhere"}, `{"ref":"somewhere"}`},
		{"a member the cause does not have", map[string]any{"kind": "tool_result", "ref": "x", "standing": "verified"}, `{"kind":"tool_result","ref":"x","standing":"verified"}`},
		{"a cause that is not an object", "tool_result", `"tool_result"`},
		{"a reference that is not text", map[string]any{"kind": "tool_result", "ref": 7}, `{"kind":"tool_result","ref":7}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, decided := f.post(t, sdkVerificationsPath, f.older(t, tc.older))
			assert.Equal(t, fiber.StatusBadRequest, status, "the older body")
			assert.False(t, decided, "the older body is not decided")

			status, _, decided = f.post(t, sdkVerificationsPath, f.statement(t, tc.statement))
			assert.Equal(t, fiber.StatusBadRequest, status, "the signed statement")
			assert.False(t, decided, "the signed statement is not decided")
		})
	}
}

// On these routes the signature proves the agent the violation is recorded
// against, which is not another agent, and a person is verified only by
// their own session on the mount that has one.
func TestVerification_ACauseNamingAnIdentityIsUnprovenUnlessTheRequestVerifiedIt(t *testing.T) {
	f := newVerificationCauseFixture(t)
	person := func(id uuid.UUID) map[string]any {
		return map[string]any{"kind": "human_session", "ref": id.String()}
	}

	_, cause, decided := f.post(t, jwtVerificationsPath, f.older(t, person(f.person)))
	require.True(t, decided)
	assert.Equal(t, domain.ViolationCauseVerified, cause.Standing, "the person whose session carried the request")

	_, cause, _ = f.post(t, jwtVerificationsPath, f.statement(t, `{"kind":"human_session","ref":"`+f.person.String()+`"}`))
	assert.Equal(t, domain.ViolationCauseVerified, cause.Standing, "the same person, in a signed statement")

	_, cause, _ = f.post(t, jwtVerificationsPath, f.older(t, person(uuid.New())))
	assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing, "a person the request only names")

	_, cause, _ = f.post(t, sdkVerificationsPath, f.older(t, person(f.person)))
	assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing, "no session carried the request on the SDK mount")

	_, cause, _ = f.post(t, jwtVerificationsPath, f.older(t, map[string]any{"kind": "other_agent", "ref": f.agentID.String()}))
	assert.Equal(t, domain.ViolationCauseUnproven, cause.Standing, "the agent that signed is the agent the record is against")
}
