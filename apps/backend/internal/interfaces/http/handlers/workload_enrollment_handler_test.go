package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// These tests pin the route POST /api/v1/workload/enroll: its body, its
// answer, and the status of a refusal. The issuer, the keys and the tokens
// are made up here; no request leaves the process.

const (
	workloadRouteIssuer   = "https://tokens.example.test"
	workloadRouteAudience = "https://aim.example.test"
	workloadRouteKeyID    = "wl-key-1"
)

type workloadRouteAgents struct {
	domain.AgentRepository
	mu     sync.Mutex
	agents map[uuid.UUID]*domain.Agent
}

func (s *workloadRouteAgents) Create(agent *domain.Agent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := *agent
	s.agents[agent.ID] = &copied
	return nil
}

func (s *workloadRouteAgents) Update(agent *domain.Agent) error {
	return s.Create(agent)
}

func (s *workloadRouteAgents) GetByID(id uuid.UUID) (*domain.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if agent, ok := s.agents[id]; ok {
		copied := *agent
		return &copied, nil
	}
	return nil, repository.ErrAgentNotFound
}

func (s *workloadRouteAgents) GetByName(orgID uuid.UUID, name string) (*domain.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, agent := range s.agents {
		if agent.OrganizationID == orgID && agent.Name == name {
			copied := *agent
			return &copied, nil
		}
	}
	return nil, repository.ErrAgentNotFound
}

func (s *workloadRouteAgents) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.agents)
}

type workloadRouteTrust struct{ domain.TrustScoreCalculator }

func (workloadRouteTrust) Calculate(*domain.Agent) (*domain.TrustScore, error) {
	return &domain.TrustScore{ID: uuid.New(), Score: 0.9}, nil
}

type workloadRouteScores struct{ domain.TrustScoreRepository }

func (workloadRouteScores) Create(*domain.TrustScore) error { return nil }

type workloadRouteOrgs struct {
	domain.OrganizationRepository
	org *domain.Organization
}

func (r workloadRouteOrgs) GetByID(uuid.UUID) (*domain.Organization, error) { return r.org, nil }

type workloadRouteCapabilities struct{ domain.CapabilityRepository }

func (workloadRouteCapabilities) CreateCapability(*domain.AgentCapability) error { return nil }

type workloadRouteRules struct {
	domain.WorkloadEnrollmentRuleRepository
	rules []*domain.WorkloadEnrollmentRule
}

func (s workloadRouteRules) ListEnabledByIssuer(_ context.Context, issuer string) ([]*domain.WorkloadEnrollmentRule, error) {
	named := make([]*domain.WorkloadEnrollmentRule, 0, len(s.rules))
	for _, rule := range s.rules {
		if rule.Issuer == issuer {
			named = append(named, rule)
		}
	}
	return named, nil
}

type workloadRouteTokens struct {
	mu   sync.Mutex
	rows map[[sha256.Size]byte]bool
}

func (s *workloadRouteTokens) MarkUsed(_ context.Context, hash [sha256.Size]byte, _ uuid.UUID, _, _ time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows[hash] {
		return false, nil
	}
	s.rows[hash] = true
	return true, nil
}

func (s *workloadRouteTokens) DeleteExpiredBefore(context.Context, time.Time) (int64, error) {
	return 0, nil
}

type workloadRouteAudit struct{ domain.AuditLogRepository }

func (workloadRouteAudit) Create(*domain.AuditLog) error { return nil }

// workloadRoute is the route on a server with one rule.
type workloadRoute struct {
	t      *testing.T
	app    *fiber.App
	agents *workloadRouteAgents
	tokens *workloadRouteTokens
	rule   *domain.WorkloadEnrollmentRule
	key    *rsa.PrivateKey
}

func newWorkloadRoute(t *testing.T, audience string) *workloadRoute {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generating the test signing key failed")
	}
	keySet, err := json.Marshal(map[string]interface{}{"keys": []map[string]string{{
		"kty": "RSA", "kid": workloadRouteKeyID, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
	}}})
	require.NoError(t, err)
	owner := uuid.New()
	org := &domain.Organization{ID: uuid.New(), Name: "Example Org", EnforcementMode: domain.EnforcementModeMonitoring}
	r := &workloadRoute{
		t:      t,
		agents: &workloadRouteAgents{agents: map[uuid.UUID]*domain.Agent{}},
		tokens: &workloadRouteTokens{rows: map[[sha256.Size]byte]bool{}},
		key:    key,
		rule: &domain.WorkloadEnrollmentRule{
			ID: uuid.New(), OrganizationID: org.ID, Name: "environment", Issuer: workloadRouteIssuer,
			TenantClaim: "org_id", TenantValue: "acme", ClaimMatches: map[string]string{},
			KeySet: keySet, Capabilities: []string{"read:files"}, OwnerUserID: &owner,
			Source: domain.WorkloadEnrollmentSourceEnvironment, Enabled: true,
		},
	}
	agentService := application.NewAgentService(r.agents, workloadRouteTrust{}, workloadRouteScores{}, nil, nil, nil,
		workloadRouteCapabilities{}, nil, nil, nil, workloadRouteOrgs{org: org}, nil)
	rules := application.NewWorkloadEnrollmentRuleService(workloadRouteRules{rules: []*domain.WorkloadEnrollmentRule{r.rule}}, nil)
	service := application.NewWorkloadEnrollmentService(audience, rules, r.tokens, agentService,
		application.NewAuditService(workloadRouteAudit{}))
	r.app = fiber.New()
	r.app.Post("/api/v1/workload/enroll", NewWorkloadEnrollmentHandler(service).Enroll)
	return r
}

// token mints a token of the rule's issuer; edit changes its claims.
func (r *workloadRoute) token(edit func(jwt.MapClaims)) string {
	r.t.Helper()
	now := time.Now()
	claims := jwt.MapClaims{
		"iss": workloadRouteIssuer, "aud": workloadRouteAudience, "sub": "job:pipeline-41:run-7",
		"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(10 * time.Minute).Unix(),
		"jti": uuid.NewString(), "org_id": "acme",
	}
	if edit != nil {
		edit(claims)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = workloadRouteKeyID
	signed, err := token.SignedString(r.key)
	if err != nil {
		r.t.Fatal("signing a test token failed")
	}
	return signed
}

// body is the body of a good enrolment of name with a fresh key, and the
// public key it carries.
func (r *workloadRoute) body(token, name string) (map[string]interface{}, string) {
	r.t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		r.t.Fatal("generating an agent key failed")
	}
	publicKey := base64.StdEncoding.EncodeToString(public)
	proof := ed25519.Sign(private, application.WorkloadEnrollmentProofMessage(workloadRouteAudience, token, publicKey))
	return map[string]interface{}{
		"token": token, "publicKey": publicKey, "proof": base64.StdEncoding.EncodeToString(proof), "name": name,
	}, publicKey
}

// post sends raw as the body and returns the status and the answer.
func (r *workloadRoute) post(raw []byte) (int, map[string]interface{}, string) {
	r.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workload/enroll", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	require.NoError(r.t, err)
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	require.NoError(r.t, err)
	answer := map[string]interface{}{}
	require.NoError(r.t, json.Unmarshal(text, &answer), "the answer is not a JSON object")
	return resp.StatusCode, answer, string(text)
}

func (r *workloadRoute) postJSON(body map[string]interface{}) (int, map[string]interface{}, string) {
	r.t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(r.t, err)
	return r.post(raw)
}

// A good token, a fresh key and a good proof answer 200 with the verified
// agent, and the answer carries no token, key or proof.
func TestWorkloadEnrollRouteAnswersTheVerifiedAgent(t *testing.T) {
	r := newWorkloadRoute(t, workloadRouteAudience)
	token := r.token(nil)
	body, publicKey := r.body(token, "report-runner")
	body["displayName"] = "Report runner"
	body["description"] = "Runs the nightly reports"
	body["agentType"] = "custom"
	body["capabilities"] = []string{"read:files", "delete:everything"}

	status, answer, text := r.postJSON(body)

	require.Equal(t, http.StatusOK, status)
	members := make([]string, 0, len(answer))
	for member := range answer {
		members = append(members, member)
	}
	sort.Strings(members)
	require.Equal(t, []string{"agentDid", "agentId", "droppedCapabilities", "grantedCapabilities", "organizationId", "ruleId", "status"}, members)
	require.Equal(t, "verified", answer["status"])
	require.Equal(t, r.rule.OrganizationID.String(), answer["organizationId"])
	require.Equal(t, r.rule.ID.String(), answer["ruleId"])
	require.Equal(t, []interface{}{"read:files"}, answer["grantedCapabilities"])
	require.Equal(t, []interface{}{"delete:everything"}, answer["droppedCapabilities"])
	agentID, err := uuid.Parse(answer["agentId"].(string))
	require.NoError(t, err)
	require.Equal(t, domain.BuildAgentDID(agentID), answer["agentDid"])

	stored, err := r.agents.GetByID(agentID)
	require.NoError(t, err)
	require.Equal(t, domain.AgentStatusVerified, stored.Status)
	require.True(t, stored.PublicKey != nil && *stored.PublicKey == publicKey, "the stored key is not the key sent")
	require.Equal(t, "Report runner", stored.DisplayName)

	for what, secret := range map[string]string{"the token": token, "the public key": publicKey, "the proof": body["proof"].(string)} {
		require.False(t, strings.Contains(text, secret), "the answer holds %s (%d bytes)", what, len(secret))
	}
}

// With no capabilities asked the two lists are empty arrays, not null.
func TestWorkloadEnrollRouteAnswersEmptyCapabilityLists(t *testing.T) {
	r := newWorkloadRoute(t, workloadRouteAudience)
	body, _ := r.body(r.token(nil), "report-runner")

	status, _, text := r.postJSON(body)

	require.Equal(t, http.StatusOK, status)
	require.Contains(t, text, `"grantedCapabilities":[]`)
	require.Contains(t, text, `"droppedCapabilities":[]`)
}

// Each refusal answers 403 with the fixed error text and its own reason code,
// and nothing else.
func TestWorkloadEnrollRouteRefusesWithAReasonCode(t *testing.T) {
	r := newWorkloadRoute(t, workloadRouteAudience)
	expectRefusal := func(body map[string]interface{}, reason string) {
		t.Helper()
		status, answer, _ := r.postJSON(body)
		require.Equal(t, http.StatusForbidden, status, "reason %s", reason)
		require.Equal(t, map[string]interface{}{"error": "enrolment refused", "reason": reason}, answer)
	}
	tokenBody := func(edit func(jwt.MapClaims)) map[string]interface{} {
		body, _ := r.body(r.token(edit), "report-runner")
		return body
	}

	expectRefusal(tokenBody(func(c jwt.MapClaims) { c["iss"] = "https://elsewhere.example.test" }), "no_rule")
	expectRefusal(tokenBody(func(c jwt.MapClaims) { c["aud"] = "https://other.example.test" }), "audience")
	expectRefusal(tokenBody(func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-5 * time.Minute).Unix() }), "expired")
	expectRefusal(tokenBody(func(c jwt.MapClaims) { c["nbf"] = time.Now().Add(5 * time.Minute).Unix() }), "not_yet_valid")
	expectRefusal(tokenBody(func(c jwt.MapClaims) { c["org_id"] = "another-tenant" }), "tenant")
	cut := tokenBody(nil)
	cut["token"] = cut["token"].(string)[:len(cut["token"].(string))-6]
	expectRefusal(cut, "signature")
	wrongProof := tokenBody(nil)
	wrongProof["proof"] = tokenBody(nil)["proof"]
	expectRefusal(wrongProof, "proof")
	expectRefusal(map[string]interface{}{"token": "not-a-token"}, "token_invalid")
	require.Equal(t, 0, r.agents.count(), "a refused enrolment made an agent")

	// A replayed token: the second answer is the refusal.
	good := tokenBody(nil)
	status, _, _ := r.postJSON(good)
	require.Equal(t, http.StatusOK, status)
	expectRefusal(good, "replayed")
	require.Equal(t, 1, r.agents.count())
}

// A body that is not JSON, and an enrolment that names no agent or an agent
// type the server does not know, answer 400 and write nothing.
func TestWorkloadEnrollRouteAnswers400ForABodyItCannotUse(t *testing.T) {
	r := newWorkloadRoute(t, workloadRouteAudience)

	status, answer, _ := r.post([]byte("{not json"))
	require.Equal(t, http.StatusBadRequest, status)
	require.NotEmpty(t, answer["error"])

	noName, _ := r.body(r.token(nil), "")
	status, answer, _ = r.postJSON(noName)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "name is required", answer["error"])

	unknownType, _ := r.body(r.token(nil), "report-runner")
	unknownType["agentType"] = "no-such-type"
	status, _, _ = r.postJSON(unknownType)
	require.Equal(t, http.StatusBadRequest, status)

	require.Equal(t, 0, r.agents.count())
	require.Empty(t, r.tokens.rows, "a body the server cannot use used up a token")
}

// With no audience configured the route answers 503 not_configured, before
// anything of the body is read: a body that is not JSON gets the same answer.
func TestWorkloadEnrollRouteAnswers503WhenNoAudienceIsConfigured(t *testing.T) {
	r := newWorkloadRoute(t, "")
	good, _ := r.body(r.token(nil), "report-runner")
	raw, err := json.Marshal(good)
	require.NoError(t, err)

	for _, body := range [][]byte{raw, []byte("{not json"), nil} {
		status, answer, _ := r.post(body)
		require.Equal(t, http.StatusServiceUnavailable, status)
		require.Equal(t, map[string]interface{}{"error": "enrolment refused", "reason": "not_configured"}, answer)
	}
	require.Equal(t, 0, r.agents.count())
	require.Empty(t, r.tokens.rows)
}
