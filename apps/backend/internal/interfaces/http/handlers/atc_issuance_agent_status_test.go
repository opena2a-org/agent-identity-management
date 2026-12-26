package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/registry"
)

// agentStatusAfterReads serves a copy of agent for its first reads reads and
// the agent with the status later on every later one.
type agentStatusAfterReads struct {
	agent *domain.Agent
	reads int
	later domain.AgentStatus
	read  int
}

func (r *agentStatusAfterReads) GetByID(uuid.UUID) (*domain.Agent, error) {
	r.read++
	agent := *r.agent
	if r.read > r.reads {
		agent.Status = r.later
	}
	return &agent, nil
}

// countingTrustScore answers every calculation with one score and counts the
// calculations. Each one recomputes and stores the agent's trust score.
type countingTrustScore struct{ calls int }

func (s *countingTrustScore) CalculateTrustScore(context.Context, uuid.UUID) (*domain.TrustScore, error) {
	s.calls++
	return &domain.TrustScore{Score: 0.8}, nil
}

// signingRegistry is the test's own Registry client. It answers each issuance
// with a credential a conforming issuer returns for the request, carrying the
// bytes the handler hands on, and counts the issuances.
type signingRegistry struct{ issued int }

func (r *signingRegistry) IssueATC(_ context.Context, req registry.ATCIssuanceRequest) (*registry.AgentTrustCredential, error) {
	r.issued++
	cred := &registry.AgentTrustCredential{
		AgentID:  req.AgentID,
		AgentDID: req.AgentDID,
		Signatures: []registry.ATCSignature{
			{KeyID: "did:opena2a:authority:registry.example#key-v1", Algorithm: "Ed25519", Value: "ed25519-signature"},
			{KeyID: "did:opena2a:authority:registry.example#pqc-v1", Algorithm: "ML-DSA-65", Value: "ml-dsa-65-signature"},
		},
	}
	if req.TrustScore != nil {
		cred.TrustScore = *req.TrustScore
	}
	if req.TrustLevel != nil {
		cred.TrustLevel = *req.TrustLevel
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return nil, err
	}
	cred.Raw = raw
	return cred, nil
}

// postATC answers POST /agents/:id/atc for a caller in callerOrg, with the
// handler reading its agents from a repository holding agent alone, and returns
// the status and the decoded body.
func postATC(t *testing.T, callerOrg uuid.UUID, agent *domain.Agent, issuanceService *application.ATCIssuanceService, agentID uuid.UUID) (int, map[string]interface{}, string) {
	t.Helper()
	agentService := application.NewAgentService(&oneAgentRepo{agent: agent}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewATCIssuanceHandler(issuanceService, agentService, application.NewAuditService(&cardReplaceAuditSink{}))
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", callerOrg)
		c.Locals("user_id", uuid.New())
		return c.Next()
	})
	app.Post("/agents/:id/atc", h.IssueATC)

	resp, err := app.Test(httptest.NewRequest("POST", "/agents/"+agentID.String()+"/atc", nil))
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode body %s: %v", raw, err)
	}
	return resp.StatusCode, body, string(raw)
}

// statusDeniedATCCases are statuses that do not permit authentication and are
// not revoked, with the line the route answers for each.
var statusDeniedATCCases = []struct {
	name    string
	status  domain.AgentStatus
	message string
}{
	{"suspended", domain.AgentStatusSuspended, "Agent is not permitted to authenticate (status: suspended), and no Agent Trust Credential is issued for it"},
	{"an unrecognised status", domain.AgentStatus("quarantined"), "Agent is not permitted to authenticate (status: quarantined), and no Agent Trust Credential is issued for it"},
	{"an empty status", domain.AgentStatus(""), "Agent is not permitted to authenticate (status: ), and no Agent Trust Credential is issued for it"},
}

// The caller's own agent whose status does not permit authentication is
// answered 409 with reasonCode agentStatusDenied, a line that names the status,
// and no credential: when it has the status before the request, and when it
// gets it while the Registry is issuing. Before the request, the Registry is
// not asked and the trust score is not computed.
func TestATCIssuanceHandler_AgentWhoseStatusDoesNotPermitAuthenticationAnswersConflict(t *testing.T) {
	for _, sc := range statusDeniedATCCases {
		for _, tc := range []struct {
			name string
			// permittedReads is how many of the issuance service's reads of
			// the agent find it verified.
			permittedReads int
			wantIssued     int
			wantScored     int
		}{
			{name: "before the request", permittedReads: 0, wantIssued: 0, wantScored: 0},
			{name: "while the Registry issues", permittedReads: 1, wantIssued: 1, wantScored: 1},
		} {
			t.Run(sc.name+" "+tc.name, func(t *testing.T) {
				agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Name: "agent", Status: domain.AgentStatusVerified}
				reg := &signingRegistry{}
				scorer := &countingTrustScore{}
				issuanceService := application.NewATCIssuanceService(
					&agentStatusAfterReads{agent: agent, reads: tc.permittedReads, later: sc.status},
					noCapabilityGrants{}, nil, scorer, reg, "https://aim.example")

				status, body, raw := postATC(t, agent.OrganizationID, agent, issuanceService, agent.ID)

				if status != http.StatusConflict {
					t.Fatalf("status = %d, want 409; body %s", status, raw)
				}
				assertReasonCode(t, body, "agentStatusDenied")
				if body["error"] != sc.message {
					t.Errorf("error = %v, want %q", body["error"], sc.message)
				}
				if _, ok := body["credential"]; ok {
					t.Errorf("the refusal carries a credential: %s", raw)
				}
				if reg.issued != tc.wantIssued {
					t.Errorf("the Registry was asked for %d credential(s), want %d", reg.issued, tc.wantIssued)
				}
				if scorer.calls != tc.wantScored {
					t.Errorf("the trust score was computed %d time(s), want %d", scorer.calls, tc.wantScored)
				}
			})
		}
	}
}

// A verified agent and a pending agent of the caller's organization are issued
// a credential: 201 with the Registry's credential and no reasonCode.
func TestATCIssuanceHandler_VerifiedAndPendingAgentsAreIssuedACredential(t *testing.T) {
	for _, status := range []domain.AgentStatus{domain.AgentStatusVerified, domain.AgentStatusPending} {
		t.Run(string(status), func(t *testing.T) {
			agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Name: "agent", Status: status}
			reg := &signingRegistry{}
			issuanceService := application.NewATCIssuanceService(
				&agentStatusAfterReads{agent: agent, reads: 2, later: status},
				noCapabilityGrants{}, nil, &countingTrustScore{}, reg, "https://aim.example")

			code, body, raw := postATC(t, agent.OrganizationID, agent, issuanceService, agent.ID)

			if code != http.StatusCreated {
				t.Fatalf("status = %d, want 201; body %s", code, raw)
			}
			credential, ok := body["credential"].(map[string]interface{})
			if !ok {
				t.Fatalf("the answer carries no credential: %s", raw)
			}
			if want := domain.BuildAgentDID(agent.ID); credential["agentDid"] != want {
				t.Errorf("credential agentDid = %v, want %s", credential["agentDid"], want)
			}
			if _, ok := body["reasonCode"]; ok {
				t.Errorf("an issued credential carries a reasonCode: %s", raw)
			}
			if reg.issued != 1 {
				t.Errorf("the Registry was asked for %d credential(s), want 1", reg.issued)
			}
		})
	}
}

// The organization check comes before the status is read: another
// organization's suspended agent is answered like a missing agent, with no
// status named, and the issuance service is not reached.
func TestATCIssuanceHandler_OtherOrganizationsSuspendedAgentAnswersLikeAMissingOne(t *testing.T) {
	other := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Name: "other-org-agent", Status: domain.AgentStatusSuspended}
	reads := &agentStatusAfterReads{agent: other, reads: 0, later: domain.AgentStatusSuspended}
	reg := &signingRegistry{}
	issuanceService := application.NewATCIssuanceService(reads, noCapabilityGrants{}, nil, &countingTrustScore{}, reg, "https://aim.example")
	caller := uuid.New()

	crossStatus, _, crossRaw := postATC(t, caller, other, issuanceService, other.ID)
	missingStatus, _, missingRaw := postATC(t, caller, other, issuanceService, uuid.New())

	if crossStatus != http.StatusNotFound || missingStatus != http.StatusNotFound {
		t.Errorf("status = %d for another organization's agent and %d for a missing one, want 404 for both", crossStatus, missingStatus)
	}
	if crossRaw != missingRaw {
		t.Errorf("another organization's suspended agent answers %s, a missing agent %s; want the same body", crossRaw, missingRaw)
	}
	if reads.read != 0 || reg.issued != 0 {
		t.Errorf("the issuance service read the agent %d time(s) and the Registry was asked %d time(s), want none", reads.read, reg.issued)
	}
}
