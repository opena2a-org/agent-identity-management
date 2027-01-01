package handlers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/testutil/mocks"
)

// The just-in-time flag, jit_access in the request's context, and the outcome
// of a verification.
//
// A request the server does not allow is denied. With the flag, in an
// organization in strict mode, it is a pending request that an admin decides
// and that keeps the server's reason. In monitoring mode nothing waits for an
// admin, so the flag changes nothing there: the request is denied with the
// server's reason, as it is without the flag. A request the server allows is
// approved with or without the flag; the one exception, a grant that names no
// one, is in verification_jit_automatic_grant_test.go.
//
// The tests drive CreateVerification with both body forms: the original body
// and the signed action-request statement.

const (
	jitCompromisedReason = "Agent is marked as compromised - all actions denied"
	jitStrictReason      = "Capability violation blocked by security policy 'default_policy': Agent does not have permission for capability 'db:read' (allowed: [db:list])"

	jitFlagSet = `{"jit_access":true}`
	jitNoFlag  = ""
)

// jitFixture is a verification handler on the SDK route with every audit
// entry and verification event it writes captured.
type jitFixture struct {
	app     *fiber.App
	handler *VerificationHandler
	agent   *domain.Agent
	signer  *statementSigner

	mu     sync.Mutex
	audits []*domain.AuditLog
	events []*application.CreateVerificationEventRequest
}

// jitOrganization answers the organization read with the given mode, or with
// err when the mode cannot be read.
func jitOrganization(mode domain.EnforcementMode, err error) *MockOrganizationRepositoryerImpl {
	return &MockOrganizationRepositoryerImpl{GetByIDFunc: func(id uuid.UUID) (*domain.Organization, error) {
		if err != nil {
			return nil, err
		}
		return &domain.Organization{ID: id, EnforcementMode: mode}, nil
	}}
}

// newJITFixture mounts the handler over the agent service agents builds for
// the fixture's agent.
func newJITFixture(t *testing.T, orgs OrganizationRepositoryer, agents func(*domain.Agent) AgentServicerForVerification) *jitFixture {
	t.Helper()
	f := &jitFixture{signer: newStatementSigner(t)}
	f.agent = &domain.Agent{
		ID:             f.signer.agentID,
		OrganizationID: uuid.New(),
		Name:           "jit-agent",
		DisplayName:    "JIT Agent",
		Status:         domain.AgentStatusVerified,
		PublicKey:      f.signer.registeredKey(),
		TrustScore:     0.8,
	}

	handler := NewVerificationHandlerWithInterfaces(
		agents(f.agent),
		&MockAuditServiceForVerificationImpl{LogFunc: func(_ context.Context, entry *domain.AuditLog) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.audits = append(f.audits, entry)
			return nil
		}},
		&MockAlertServiceForVerificationImpl{},
		&MockVerificationEventServiceForVerificationImpl{
			CreateVerificationEventFunc: func(_ context.Context, _ domain.VerificationEventSource, req *application.CreateVerificationEventRequest) (*domain.VerificationEvent, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.events = append(f.events, req)
				return &domain.VerificationEvent{ID: uuid.New(), OrganizationID: req.OrganizationID, AgentID: &req.AgentID}, nil
			},
		},
		orgs,
	).WithActionRequestNonces(newMemoryAdmitter())

	f.handler = handler
	f.app = fiber.New()
	f.app.Post(sdkVerificationsPath, handler.CreateVerification)
	return f
}

// jitDecision is an agent service whose capability decision is fixed.
func jitDecision(allowed bool, reason string, err error) func(*domain.Agent) AgentServicerForVerification {
	return func(agent *domain.Agent) AgentServicerForVerification {
		svc := &MockAgentServiceForVerificationImpl{}
		svc.GetAgentFunc = func(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
			if id != agent.ID {
				return nil, errors.New("agent not found")
			}
			copied := *agent
			return &copied, nil
		}
		svc.VerifyCapabilityFunc = func(context.Context, uuid.UUID, string, string, map[string]interface{}, string) (bool, string, uuid.UUID, error) {
			return allowed, reason, uuid.New(), err
		}
		svc.HasCapabilityNoAlertFunc = func(context.Context, uuid.UUID, string, string) (bool, error) {
			return allowed, nil
		}
		return svc
	}
}

// jitGrantedCapabilities is a capability store that holds one granted
// capability for every agent. Every other method of the repository is unset:
// the decision these tests reach reads nothing else.
type jitGrantedCapabilities struct {
	domain.CapabilityRepository
	capability string
}

func (r jitGrantedCapabilities) GetActiveCapabilitiesByAgentID(agentID uuid.UUID) ([]*domain.AgentCapability, error) {
	return []*domain.AgentCapability{{ID: uuid.New(), AgentID: agentID, CapabilityType: r.capability}}, nil
}

// jitCompromisedStore is the real agent service over the test's own store, in
// which the agent's row is marked compromised and the agent is granted the
// capability it asks for. The decision is AgentService.VerifyCapability's.
func jitCompromisedStore(agent *domain.Agent) AgentServicerForVerification {
	agent.IsCompromised = true
	repo := &mocks.MockAgentRepository{}
	repo.On("GetByID", agent.ID).Return(agent, nil)
	return application.NewAgentService(repo, nil, nil, nil, nil, nil,
		jitGrantedCapabilities{capability: "db:read"}, nil, nil, nil, nil, nil)
}

// jitAnswer is what one request got and wrote.
type jitAnswer struct {
	status int
	body   VerificationResponse
	raw    string
	audit  *domain.AuditLog
	event  *application.CreateVerificationEventRequest
}

// jitForms are the two body forms of CreateVerification. Each asks for db:read
// on orders with the given context, a JSON object or "" for none.
var jitForms = []struct {
	name string
	body func(t *testing.T, f *jitFixture, contextJSON string) []byte
}{
	{"original body", func(t *testing.T, f *jitFixture, contextJSON string) []byte {
		req := VerificationRequest{
			AgentID:    f.agent.ID.String(),
			Capability: "db:read",
			Resource:   "orders",
			Timestamp:  strconv.FormatInt(time.Now().Unix(), 10),
			PublicKey:  base64.StdEncoding.EncodeToString(f.signer.pub),
		}
		if contextJSON != "" {
			require.NoError(t, json.Unmarshal([]byte(contextJSON), &req.Context))
		}
		message, err := verificationSigningMessage(req)
		require.NoError(t, err)
		req.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.signer.priv, message))
		raw, err := json.Marshal(req)
		require.NoError(t, err)
		return raw
	}},
	{"signed statement", func(t *testing.T, f *jitFixture, contextJSON string) []byte {
		extra := ""
		if contextJSON != "" {
			extra = `,"context":` + contextJSON
		}
		return f.signer.statement(f.signer.payload(t, extra))
	}},
}

// ask posts one request and returns its answer with the one audit entry and
// the one verification event the decision wrote.
func (f *jitFixture) ask(t *testing.T, body []byte) jitAnswer {
	t.Helper()
	f.mu.Lock()
	auditsBefore, eventsBefore := len(f.audits), len(f.events)
	f.mu.Unlock()

	req := httptest.NewRequest("POST", sdkVerificationsPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var raw json.RawMessage
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&raw))

	answer := jitAnswer{status: resp.StatusCode, raw: string(raw)}
	require.NoError(t, json.Unmarshal(raw, &answer.body), answer.raw)

	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.audits, auditsBefore+1, "the decision writes one audit entry: %s", answer.raw)
	require.Len(t, f.events, eventsBefore+1, "the decision writes one verification event: %s", answer.raw)
	answer.audit = f.audits[auditsBefore]
	answer.event = f.events[eventsBefore]
	return answer
}

// requireDenied checks every place a denial is written: the answer, the audit
// entry and the verification event.
func requireDenied(t *testing.T, a jitAnswer, reason string) {
	t.Helper()
	require.Equal(t, fiber.StatusForbidden, a.status, a.raw)
	assert.Equal(t, "denied", a.body.Status)
	assert.Equal(t, reason, a.body.DenialReason)
	assert.Empty(t, a.body.ApprovedBy, "a denial names no approver")
	assert.True(t, a.body.ExpiresAt.IsZero(), "a denial carries no expiry")

	assert.Equal(t, false, a.audit.Metadata["autoApproved"])
	assert.Equal(t, reason, a.audit.Metadata["denialReason"])
	assert.NotContains(t, a.audit.Metadata, pendingServerReasonKey)

	assert.Equal(t, domain.VerificationEventStatusFailed, a.event.Status)
	require.NotNil(t, a.event.Result)
	assert.Equal(t, domain.VerificationResultDenied, *a.event.Result)
	require.NotNil(t, a.event.ErrorReason)
	assert.Equal(t, reason, *a.event.ErrorReason)
	assert.Equal(t, false, a.event.Metadata["autoApproved"])
	assert.Equal(t, "denied", a.event.Metadata["displayStatus"])
	assert.Equal(t, reason, a.event.Metadata["denialReason"])
	assert.NotContains(t, a.event.Metadata, pendingServerReasonKey)
}

// requirePending checks every place a pending request is written, and that it
// keeps reason as the server's reason and grants nothing.
func requirePending(t *testing.T, a jitAnswer, reason string) {
	t.Helper()
	require.Equal(t, fiber.StatusCreated, a.status, a.raw)
	assert.Equal(t, "pending", a.body.Status)
	assert.Empty(t, a.body.ApprovedBy, "a pending request names no approver")
	assert.True(t, a.body.ExpiresAt.IsZero(), "a pending request carries no expiry")

	assert.Equal(t, false, a.audit.Metadata["autoApproved"])
	assert.Equal(t, reason, a.audit.Metadata[pendingServerReasonKey])
	assert.NotContains(t, a.audit.Metadata, "denialReason", "the agent page reads denialReason as a refused call")

	assert.Equal(t, domain.VerificationEventStatusPending, a.event.Status)
	assert.Nil(t, a.event.Result)
	assert.Nil(t, a.event.ErrorReason)
	assert.Equal(t, false, a.event.Metadata["autoApproved"])
	assert.Equal(t, "pending", a.event.Metadata["displayStatus"])
	assert.Equal(t, reason, a.event.Metadata[pendingServerReasonKey])
	assert.NotContains(t, a.event.Metadata, "denialReason", "DenyVerification writes the admin's reason there")
}

// decisionOf is what an answer says and records, without the members that
// differ between any two requests: the event's id, the times and the context.
func decisionOf(a jitAnswer) map[string]interface{} {
	return map[string]interface{}{
		"httpStatus":        a.status,
		"status":            a.body.Status,
		"denialReason":      a.body.DenialReason,
		"approvedBy":        a.body.ApprovedBy,
		"hasExpiry":         !a.body.ExpiresAt.IsZero(),
		"enforcementMode":   a.body.EnforcementMode,
		"auditAutoApproved": a.audit.Metadata["autoApproved"],
		"auditDenialReason": a.audit.Metadata["denialReason"],
		"eventStatus":       a.event.Status,
		"eventResult":       a.event.Result,
		"eventErrorReason":  a.event.ErrorReason,
		"eventAutoApproved": a.event.Metadata["autoApproved"],
		"eventDisplay":      a.event.Metadata["displayStatus"],
		"eventDenialReason": a.event.Metadata["denialReason"],
	}
}

// In monitoring mode an agent whose row is marked compromised is denied, and
// the flag does not change that: the answer, the audit entry and the event are
// those of the same request without the flag.
func TestJITFlag_MonitoringModeDenialOfACompromisedAgentStaysDenied(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			f := newJITFixture(t, jitOrganization(domain.EnforcementModeMonitoring, nil), jitCompromisedStore)

			withFlag := f.ask(t, form.body(t, f, jitFlagSet))
			requireDenied(t, withFlag, jitCompromisedReason)
			assert.Equal(t, "monitoring", withFlag.body.EnforcementMode)

			withoutFlag := f.ask(t, form.body(t, f, jitNoFlag))
			requireDenied(t, withoutFlag, jitCompromisedReason)

			assert.Equal(t, decisionOf(withoutFlag), decisionOf(withFlag), "the flag changes nothing in monitoring mode")
		})
	}
}

// The same holds for any decision that does not allow the request in
// monitoring mode, whatever its reason.
func TestJITFlag_MonitoringModeDenialStaysDeniedWhateverItsReason(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			const reason = "Action denied by a check that monitoring mode does not override"
			f := newJITFixture(t, jitOrganization(domain.EnforcementModeMonitoring, nil), jitDecision(false, reason, nil))

			withFlag := f.ask(t, form.body(t, f, jitFlagSet))
			requireDenied(t, withFlag, reason)

			withoutFlag := f.ask(t, form.body(t, f, jitNoFlag))
			requireDenied(t, withoutFlag, reason)
			assert.Equal(t, decisionOf(withoutFlag), decisionOf(withFlag))
		})
	}
}

// In strict mode the flag turns a denial into a pending request, as before,
// and the audit entry and the event now hold the server's reason.
func TestJITFlag_StrictModeDenialIsPendingAndKeepsTheServersReason(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			f := newJITFixture(t, jitOrganization(domain.EnforcementModeStrict, nil), jitDecision(false, jitStrictReason, nil))

			a := f.ask(t, form.body(t, f, jitFlagSet))
			requirePending(t, a, jitStrictReason)
			assert.NotContains(t, a.raw, "denialReason", "the answer of a pending request is as before")
		})
	}
}

// A decision that gives no reason is stored with the handler's fixed sentence
// for that case, never with an empty reason.
func TestJITFlag_APendingRequestNeverStoresAnEmptyReason(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			f := newJITFixture(t, jitOrganization(domain.EnforcementModeStrict, nil), jitDecision(false, "", nil))

			requirePending(t, f.ask(t, form.body(t, f, jitFlagSet)), noReasonGivenReason)
		})
	}
}

// A request the server allows is approved at once, with or without the flag,
// and stores no reason.
func TestJITFlag_AnAllowedRequestIsApprovedWithOrWithoutTheFlag(t *testing.T) {
	cases := []struct {
		mode       domain.EnforcementMode
		status     string
		approvedBy string
	}{
		{domain.EnforcementModeStrict, "approved", "system"},
		{domain.EnforcementModeMonitoring, "auto-approved", "monitoring-mode"},
	}
	for _, tc := range cases {
		for _, form := range jitForms {
			for _, contextJSON := range []string{jitFlagSet, jitNoFlag} {
				t.Run(string(tc.mode)+"/"+form.name+"/context "+contextJSON, func(t *testing.T) {
					f := newJITFixture(t, jitOrganization(tc.mode, nil), jitDecision(true, "allowed", nil))

					a := f.ask(t, form.body(t, f, contextJSON))
					require.Equal(t, fiber.StatusCreated, a.status, a.raw)
					assert.Equal(t, tc.status, a.body.Status)
					assert.Equal(t, tc.approvedBy, a.body.ApprovedBy)
					assert.False(t, a.body.ExpiresAt.IsZero())
					assert.Equal(t, true, a.audit.Metadata["autoApproved"])
					assert.NotContains(t, a.audit.Metadata, pendingServerReasonKey)
					assert.Equal(t, domain.VerificationEventStatusSuccess, a.event.Status)
					assert.NotContains(t, a.event.Metadata, pendingServerReasonKey)
				})
			}
		}
	}
}

// Only the JSON boolean true sets the flag. Any other value is "not set": in
// strict mode the request is denied, not pending.
func TestJITFlag_OnlyTheBooleanTrueSetsTheFlag(t *testing.T) {
	notSet := []string{
		`{"jit_access":"true"}`,
		`{"jit_access":1}`,
		`{"jit_access":null}`,
		`{"jit_access":false}`,
		`{"jit_access":{"value":true}}`,
		`{"other":true}`,
		jitNoFlag,
	}
	for _, form := range jitForms {
		for _, contextJSON := range notSet {
			t.Run(form.name+"/context "+contextJSON, func(t *testing.T) {
				f := newJITFixture(t, jitOrganization(domain.EnforcementModeStrict, nil), jitDecision(false, jitStrictReason, nil))

				requireDenied(t, f.ask(t, form.body(t, f, contextJSON)), jitStrictReason)
			})
		}
	}
}

// When the organization's mode cannot be read the handler treats the
// organization as strict, so a denial with the flag is pending and grants
// nothing; it is never an approval.
func TestJITFlag_AnUnreadableModeNeverYieldsAnApproval(t *testing.T) {
	for _, form := range jitForms {
		t.Run(form.name, func(t *testing.T) {
			f := newJITFixture(t, jitOrganization("", errors.New("organizations: connection refused")), jitDecision(false, jitStrictReason, nil))

			requirePending(t, f.ask(t, form.body(t, f, jitFlagSet)), jitStrictReason)
		})
	}
}

// A decision that failed is denied in both modes, whatever the flag says.
func TestJITFlag_AFailedDecisionIsDeniedWhateverTheFlagSays(t *testing.T) {
	for _, mode := range []domain.EnforcementMode{domain.EnforcementModeStrict, domain.EnforcementModeMonitoring} {
		for _, form := range jitForms {
			t.Run(string(mode)+"/"+form.name, func(t *testing.T) {
				f := newJITFixture(t, jitOrganization(mode, nil), jitDecision(false, "", errors.New("agent_capabilities: connection refused")))

				requireDenied(t, f.ask(t, form.body(t, f, jitFlagSet)), verificationErrorReason)
			})
		}
	}
}

// listedVerification reads one event's row of the admin list, decoded and raw.
func listedVerification(t *testing.T, app *fiber.App, id uuid.UUID) (PendingVerificationResponse, map[string]json.RawMessage) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/admin/verifications/pending?status=all", nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var list struct {
		Verifications []json.RawMessage `json:"verifications"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&list))
	for _, raw := range list.Verifications {
		var item PendingVerificationResponse
		require.NoError(t, json.Unmarshal(raw, &item))
		if item.ID == id.String() {
			var members map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(raw, &members))
			return item, members
		}
	}
	t.Fatalf("event %s is not in the admin list", id)
	return PendingVerificationResponse{}, nil
}

// The admin list gives the reason a pending request stored, as CreateVerification
// stored it: the event listed here is the one a strict-mode request wrote.
func TestListPendingVerifications_APendingItemCarriesTheServersReason(t *testing.T) {
	f := newJITFixture(t, jitOrganization(domain.EnforcementModeStrict, nil), jitDecision(false, jitStrictReason, nil))
	written := f.ask(t, jitForms[0].body(t, f, jitFlagSet)).event

	event := &domain.VerificationEvent{
		ID:             uuid.New(),
		OrganizationID: decisionOrgA,
		AgentID:        &written.AgentID,
		Status:         written.Status,
		Result:         written.Result,
		Action:         written.Action,
		ResourceType:   written.ResourceType,
		CreatedAt:      time.Now(),
		Metadata:       written.Metadata,
	}
	app := decisionApp(newDecisionEventStore(event), &decisionAuditLog{}, decisionOrgA)

	item, _ := listedVerification(t, app, event.ID)
	assert.Equal(t, "pending", item.Status)
	assert.Equal(t, jitStrictReason, item.ServerReason)
}

// An event written before the reason was kept has the member, empty.
func TestListPendingVerifications_AnOlderPendingItemHasAnEmptyReason(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	require.NotContains(t, event.Metadata, pendingServerReasonKey)
	app := decisionApp(newDecisionEventStore(event), &decisionAuditLog{}, decisionOrgA)

	item, members := listedVerification(t, app, event.ID)
	assert.Equal(t, "pending", item.Status)
	assert.Empty(t, item.ServerReason)
	assert.JSONEq(t, `""`, string(members["serverReason"]), "the member is there, empty")
}

// A value under the key that is not text is not a reason.
func TestListPendingVerifications_AReasonThatIsNotTextIsEmpty(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	event.Metadata[pendingServerReasonKey] = map[string]interface{}{"text": "not a reason"}
	app := decisionApp(newDecisionEventStore(event), &decisionAuditLog{}, decisionOrgA)

	item, _ := listedVerification(t, app, event.ID)
	assert.Empty(t, item.ServerReason)
}

// Only an event stored as pending is read for the reason: the metadata of an
// event with another status may hold members the agent sent with its own
// report, and those are not the server's reason.
func TestListPendingVerifications_AnEventNotStoredAsPendingGivesNoReason(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	event.Status = domain.VerificationEventStatusSuccess
	event.Metadata = map[string]interface{}{pendingServerReasonKey: "text an agent reported"}
	app := decisionApp(newDecisionEventStore(event), &decisionAuditLog{}, decisionOrgA)

	item, _ := listedVerification(t, app, event.ID)
	assert.Empty(t, item.ServerReason)
}

// DenyVerification is unchanged: it writes the admin's reason under
// denialReason, and the server's reason stays beside it on the event.
func TestDenyVerification_LeavesTheServersReasonOnTheEvent(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	event.Metadata[pendingServerReasonKey] = jitStrictReason
	store := newDecisionEventStore(event)
	app := decisionApp(store, &decisionAuditLog{}, decisionOrgA)

	status, body := decide(t, app, event.ID, "deny")
	require.Equal(t, fiber.StatusOK, status, body)

	stored := store.stored(t, event.ID)
	assert.Equal(t, "reviewed", stored.Metadata["denialReason"])
	assert.Equal(t, jitStrictReason, stored.Metadata[pendingServerReasonKey])
}
