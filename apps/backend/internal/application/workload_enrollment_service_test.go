package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// These tests pin workload enrolment: a platform's signed token, checked
// against a stored rule's own key set, and a proof of the key make a verified
// agent; every other request is refused with the reason code of the check
// that failed, and nothing of the token reaches a log, an answer, an audit
// row or an error text. The issuer, the tenant, the keys and the tokens are
// all made up here; no request leaves the process.

const (
	workloadTestIssuer      = "https://tokens.example.test"
	workloadTestAudience    = "https://aim.example.test"
	workloadTestTenantClaim = "org_id"
	workloadTestTenantValue = "acme"
	workloadTestSubject     = "job:pipeline-41:run-7"
	workloadTestKeyID       = "wl-key-1"
	// workloadTestCanaryClaim is a claim no rule reads; its value must appear
	// nowhere.
	workloadTestCanaryClaim = "pipeline_ref"
	workloadTestCanaryValue = "refs/heads/canary-9c41d7"
)

var (
	workloadTestKeysOnce sync.Once
	workloadTestKey      *rsa.PrivateKey
	workloadTestOtherKey *rsa.PrivateKey
)

// workloadTestKeys returns the issuer's signing key and a key no rule holds,
// generated once for the package's run.
func workloadTestKeys(t testing.TB) (*rsa.PrivateKey, *rsa.PrivateKey) {
	t.Helper()
	workloadTestKeysOnce.Do(func() {
		var err error
		if workloadTestKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic("generating a test signing key failed")
		}
		if workloadTestOtherKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic("generating a test signing key failed")
		}
	})
	return workloadTestKey, workloadTestOtherKey
}

func workloadEnrollTestKeySet(key *rsa.PublicKey) json.RawMessage {
	set, _ := json.Marshal(map[string]interface{}{"keys": []map[string]string{{
		"kty": "RSA", "kid": workloadTestKeyID, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
	return set
}

// workloadRecorder collects, over every scenario that shares it, the values
// that must stay secret and every text an enrolment gave out.
type workloadRecorder struct {
	mu sync.Mutex
	// secrets maps a value that must appear nowhere to what it is.
	secrets map[string]string
	// outputs are answer bodies and error texts, by where they came from.
	outputs []workloadOutput
	// auditRows are the audit rows as JSON.
	auditRows []string
}

type workloadOutput struct{ where, text string }

func newWorkloadRecorder() *workloadRecorder {
	return &workloadRecorder{secrets: map[string]string{
		workloadTestTenantValue: "the tenant claim's value",
		workloadTestCanaryValue: "a claim value no rule reads",
	}}
}

func (r *workloadRecorder) secret(value, what string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if value != "" {
		r.secrets[value] = what
	}
}

func (r *workloadRecorder) output(where, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outputs = append(r.outputs, workloadOutput{where, text})
}

// workloadAgentStore keeps agents in memory, one name per organisation.
type workloadAgentStore struct {
	domain.AgentRepository
	mu     sync.Mutex
	agents map[uuid.UUID]*domain.Agent
}

func copyWorkloadAgent(agent *domain.Agent) *domain.Agent {
	copied := *agent
	if agent.PublicKey != nil {
		key := *agent.PublicKey
		copied.PublicKey = &key
	}
	return &copied
}

func (s *workloadAgentStore) Create(agent *domain.Agent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.agents {
		if other.OrganizationID == agent.OrganizationID && other.Name == agent.Name {
			return repository.ErrAgentNameTaken
		}
	}
	if agent.ID == uuid.Nil {
		agent.ID = uuid.New()
	}
	s.agents[agent.ID] = copyWorkloadAgent(agent)
	return nil
}

func (s *workloadAgentStore) Update(agent *domain.Agent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.agents[agent.ID]; !ok {
		return repository.ErrAgentNotFound
	}
	s.agents[agent.ID] = copyWorkloadAgent(agent)
	return nil
}

func (s *workloadAgentStore) GetByID(id uuid.UUID) (*domain.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if agent, ok := s.agents[id]; ok {
		return copyWorkloadAgent(agent), nil
	}
	return nil, repository.ErrAgentNotFound
}

func (s *workloadAgentStore) GetByName(orgID uuid.UUID, name string) (*domain.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, agent := range s.agents {
		if agent.OrganizationID == orgID && agent.Name == name {
			return copyWorkloadAgent(agent), nil
		}
	}
	return nil, repository.ErrAgentNotFound
}

func (s *workloadAgentStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.agents)
}

func (s *workloadAgentStore) setStatus(id uuid.UUID, status domain.AgentStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents[id].Status = status
}

// workloadCapabilityStore keeps the capabilities a registration grants.
type workloadCapabilityStore struct {
	domain.CapabilityRepository
	mu      sync.Mutex
	granted []string
}

func (s *workloadCapabilityStore) CreateCapability(capability *domain.AgentCapability) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.granted = append(s.granted, capability.CapabilityType)
	return nil
}

// workloadRuleStore answers the rules of an issuer from memory.
type workloadRuleStore struct {
	domain.WorkloadEnrollmentRuleRepository
	rules []*domain.WorkloadEnrollmentRule
}

func (s *workloadRuleStore) ListEnabledByIssuer(_ context.Context, issuer string) ([]*domain.WorkloadEnrollmentRule, error) {
	named := make([]*domain.WorkloadEnrollmentRule, 0, len(s.rules))
	for _, rule := range s.rules {
		if rule.Issuer == issuer && rule.Enabled {
			named = append(named, rule)
		}
	}
	return named, nil
}

// workloadTokenRows is the workload_enrollment_tokens table in memory.
type workloadTokenRows struct {
	mu   sync.Mutex
	rows map[[sha256.Size]byte]time.Time
}

func (s *workloadTokenRows) MarkUsed(_ context.Context, hash [sha256.Size]byte, _ uuid.UUID, expiresAt, _ time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[hash]; ok {
		return false, nil
	}
	s.rows[hash] = expiresAt
	return true, nil
}

func (s *workloadTokenRows) DeleteExpiredBefore(_ context.Context, cutoff time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for hash, expiresAt := range s.rows {
		if expiresAt.Before(cutoff) {
			delete(s.rows, hash)
			n++
		}
	}
	return n, nil
}

func (s *workloadTokenRows) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rows)
}

// workloadAuditRows keeps the audit rows an enrolment writes.
type workloadAuditRows struct {
	domain.AuditLogRepository
	mu       sync.Mutex
	rows     []*domain.AuditLog
	recorder *workloadRecorder
}

func (s *workloadAuditRows) Create(entry *domain.AuditLog) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, entry)
	row, _ := json.Marshal(entry)
	s.recorder.mu.Lock()
	s.recorder.auditRows = append(s.recorder.auditRows, string(row))
	s.recorder.mu.Unlock()
	return nil
}

func (s *workloadAuditRows) all() []*domain.AuditLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*domain.AuditLog(nil), s.rows...)
}

// workloadFixture is one server with one organisation and the planted rule.
type workloadFixture struct {
	t        *testing.T
	recorder *workloadRecorder
	service  *WorkloadEnrollmentService
	agents   *workloadAgentStore
	granted  *workloadCapabilityStore
	rules    *workloadRuleStore
	tokens   *workloadTokenRows
	audit    *workloadAuditRows
	org      *domain.Organization
	orgs     *proofOrgRepo
	rule     *domain.WorkloadEnrollmentRule
	key      *rsa.PrivateKey
	otherKey *rsa.PrivateKey
	clock    time.Time
}

func newWorkloadFixtureFor(t *testing.T, recorder *workloadRecorder, audience string) *workloadFixture {
	t.Helper()
	key, otherKey := workloadTestKeys(t)
	owner := uuid.New()
	org := &domain.Organization{ID: uuid.New(), Name: "Example Org", EnforcementMode: domain.EnforcementModeMonitoring}
	f := &workloadFixture{
		t:        t,
		recorder: recorder,
		agents:   &workloadAgentStore{agents: map[uuid.UUID]*domain.Agent{}},
		granted:  &workloadCapabilityStore{},
		tokens:   &workloadTokenRows{rows: map[[sha256.Size]byte]time.Time{}},
		audit:    &workloadAuditRows{recorder: recorder},
		org:      org,
		orgs:     &proofOrgRepo{orgs: map[uuid.UUID]*domain.Organization{org.ID: org}},
		key:      key,
		otherKey: otherKey,
		clock:    time.Now().UTC().Truncate(time.Second),
	}
	f.rule = &domain.WorkloadEnrollmentRule{
		ID:             uuid.New(),
		OrganizationID: org.ID,
		Name:           domain.WorkloadEnrollmentEnvironmentRuleName,
		Issuer:         workloadTestIssuer,
		TenantClaim:    workloadTestTenantClaim,
		TenantValue:    workloadTestTenantValue,
		ClaimMatches:   map[string]string{},
		KeySet:         workloadEnrollTestKeySet(&key.PublicKey),
		Capabilities:   []string{"read:files", "write:reports"},
		OwnerUserID:    &owner,
		Source:         domain.WorkloadEnrollmentSourceEnvironment,
		Enabled:        true,
	}
	f.rules = &workloadRuleStore{rules: []*domain.WorkloadEnrollmentRule{f.rule}}
	agentService := NewAgentService(f.agents, proofTrustCalculator{score: 0.9}, proofTrustScoreRepo{}, nil, nil, nil,
		f.granted, nil, nil, nil, f.orgs, nil)
	f.service = NewWorkloadEnrollmentService(audience, NewWorkloadEnrollmentRuleService(f.rules, nil), f.tokens,
		agentService, NewAuditService(f.audit))
	f.service.now = func() time.Time { return f.clock }
	return f
}

func newWorkloadFixture(t *testing.T, recorder *workloadRecorder) *workloadFixture {
	t.Helper()
	return newWorkloadFixtureFor(t, recorder, workloadTestAudience)
}

// claims returns the claims of a good token; edit changes them.
func (f *workloadFixture) claims(edit func(jwt.MapClaims)) jwt.MapClaims {
	claims := jwt.MapClaims{
		"iss":                   workloadTestIssuer,
		"aud":                   workloadTestAudience,
		"sub":                   workloadTestSubject,
		"iat":                   f.clock.Add(-time.Minute).Unix(),
		"exp":                   f.clock.Add(10 * time.Minute).Unix(),
		"jti":                   uuid.NewString(),
		workloadTestTenantClaim: workloadTestTenantValue,
		workloadTestCanaryClaim: workloadTestCanaryValue,
	}
	if edit != nil {
		edit(claims)
	}
	return claims
}

// remember records a token and its three parts as values that stay secret.
func (f *workloadFixture) remember(token string) string {
	f.recorder.secret(token, "the token")
	for i, part := range strings.Split(token, ".") {
		// The header is the same text for every token of one algorithm and
		// key id, and still a part of the token: it is recorded too.
		f.recorder.secret(part, []string{"the token's header", "the token's payload", "the token's signature"}[i%3])
	}
	return token
}

// mint signs a token with the issuer's key.
func (f *workloadFixture) mint(edit func(jwt.MapClaims)) string {
	f.t.Helper()
	return f.mintWith(f.key, f.claims(edit))
}

func (f *workloadFixture) mintWith(key *rsa.PrivateKey, claims jwt.MapClaims) string {
	f.t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = workloadTestKeyID
	signed, err := token.SignedString(key)
	if err != nil {
		f.t.Fatal("signing a test token failed")
	}
	if jti, ok := claims["jti"].(string); ok {
		f.recorder.secret(jti, "the token's jti")
	}
	return f.remember(signed)
}

// workloadTestAgentKey is the key pair of a workload.
type workloadTestAgentKey struct {
	private ed25519.PrivateKey
	public  string
}

func newWorkloadTestAgentKey(t *testing.T) workloadTestAgentKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("generating an agent key failed")
	}
	return workloadTestAgentKey{private: private, public: base64.StdEncoding.EncodeToString(public)}
}

// prove returns the proof of key over token, as a workload makes it.
func (f *workloadFixture) prove(key workloadTestAgentKey, token string) string {
	proof := base64.StdEncoding.EncodeToString(ed25519.Sign(key.private, WorkloadEnrollmentProofMessage(workloadTestAudience, token, key.public)))
	f.recorder.secret(proof, "the proof")
	return proof
}

// request is a good enrolment of name with key and token.
func (f *workloadFixture) request(token string, key workloadTestAgentKey, name string) *WorkloadEnrollmentRequest {
	return &WorkloadEnrollmentRequest{
		Token:       token,
		PublicKey:   key.public,
		Proof:       f.prove(key, token),
		Name:        name,
		Description: "Runs the nightly reports",
		IPAddress:   "192.0.2.10",
		UserAgent:   "workload-test",
	}
}

// send enrols and records what the service gave out.
func (f *workloadFixture) send(req *WorkloadEnrollmentRequest) (*WorkloadEnrollmentResult, error) {
	if len(req.PublicKey) >= 16 {
		f.recorder.secret(req.PublicKey, "the public key")
	}
	result, err := f.service.Enroll(context.Background(), req)
	if err != nil {
		f.recorder.output("an error text", err.Error())
	}
	if result != nil {
		body, _ := json.Marshal(result)
		f.recorder.output("an answer", string(body))
	}
	return result, err
}

// enroll sends a good enrolment and requires that it passed.
func (f *workloadFixture) enroll(token string, key workloadTestAgentKey, name string) *WorkloadEnrollmentResult {
	f.t.Helper()
	result, err := f.send(f.request(token, key, name))
	if err != nil {
		f.t.Fatalf("the enrolment was not accepted: reason %q", workloadRefusalReason(err))
	}
	return result
}

// refused sends the enrolment and requires the refusal with this reason.
func (f *workloadFixture) refused(req *WorkloadEnrollmentRequest, reason string) {
	f.t.Helper()
	result, err := f.send(req)
	if result != nil {
		f.t.Fatalf("the enrolment was accepted; it must be refused with %q", reason)
	}
	if !errors.Is(err, ErrWorkloadEnrollmentRefused) {
		f.t.Fatalf("the enrolment failed with an error that is not a refusal; it must be refused with %q", reason)
	}
	if got := workloadRefusalReason(err); got != reason {
		f.t.Fatalf("refused with %q, want %q", got, reason)
	}
}

func workloadRefusalReason(err error) string {
	var refusal *WorkloadEnrollmentRefusal
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return "(not a refusal)"
}

// nothingWritten requires that no agent and no token row exists.
func (f *workloadFixture) nothingWritten() {
	f.t.Helper()
	require.Equal(f.t, 0, f.agents.count(), "agent rows")
	require.Equal(f.t, 0, f.tokens.count(), "token rows")
}

// refusalRows returns the audit rows of refusals with this reason.
func (f *workloadFixture) refusalRows(reason string) []*domain.AuditLog {
	var rows []*domain.AuditLog
	for _, row := range f.audit.all() {
		if row.Metadata["outcome"] == "refused" && row.Metadata["reason"] == reason {
			rows = append(rows, row)
		}
	}
	return rows
}

// workloadScenarios are cases a to n and the further cases of the rule's
// matching, each on a fixture of its own.
var workloadScenarios = []struct {
	name string
	run  func(t *testing.T, recorder *workloadRecorder)
}{
	{"a_good_token_fresh_key_good_proof_is_verified", workloadScenarioEnrols},
	{"b_issuer_no_rule_names", workloadScenarioNoRule},
	{"c_wrong_audience", workloadScenarioAudience},
	{"d_expired_and_not_yet_valid", workloadScenarioTimes},
	{"e_tenant_claim_other_or_absent", workloadScenarioTenant},
	{"e_claim_matches_not_equal", workloadScenarioClaimMatches},
	{"f_signature", workloadScenarioSignature},
	{"g_replayed", workloadScenarioReplayed},
	{"h_proof", workloadScenarioProof},
	{"i_same_subject_and_name_again", workloadScenarioAgain},
	{"j_name_taken", workloadScenarioNameTaken},
	{"k_revoked_agent", workloadScenarioNotActive},
	{"l_capabilities_beyond_the_rule", workloadScenarioCapabilities},
	{"m_strict_mode", workloadScenarioStrictMode},
	{"n_no_audience_configured", workloadScenarioNotConfigured},
	{"ambiguous_rule_of_two_organisations", workloadScenarioAmbiguous},
	{"token_too_long_or_unreadable", workloadScenarioTokenInvalid},
	{"q_cleanup_after_the_allowance", workloadScenarioCleanup},
}

func TestWorkloadEnroll(t *testing.T) {
	for _, scenario := range workloadScenarios {
		t.Run(scenario.name, func(t *testing.T) {
			scenario.run(t, newWorkloadRecorder())
		})
	}
	t.Run("o_secrecy", func(t *testing.T) { workloadRunAlone(t, testWorkloadEnrollSecrecy) })
	t.Run("p_no_request_leaves", func(t *testing.T) { workloadRunAlone(t, testWorkloadEnrollSendsNoRequest) })
}

// workloadAloneEnv names, in a process started by workloadRunAlone, the one
// subtest that process runs.
const workloadAloneEnv = "AIM_TEST_WORKLOAD_ENROLL_ALONE"

// workloadRunAlone runs the subtest's body in a process of its own: the test
// binary is started again for this one subtest, and the body runs there. The
// two bodies it runs replace a variable of the whole process (the standard
// output, http.DefaultTransport); alone in a process, no goroutine another
// test of the package left behind reads the variable while it is replaced.
func workloadRunAlone(t *testing.T, body func(t *testing.T)) {
	if os.Getenv(workloadAloneEnv) == t.Name() {
		body(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+strings.ReplaceAll(t.Name(), "/", "$/^")+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), workloadAloneEnv+"="+t.Name())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the subtest failed in a process of its own:\n%s", out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("the process started for the subtest did not run it:\n%s", out)
	}
}

// a. A good token, a fresh key and a good proof make a verified agent whose
// key is the one sent, and one audit entry names the rule, the issuer and
// the subject.
func workloadScenarioEnrols(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)

	result := f.enroll(f.mint(nil), key, "report-runner")

	require.Equal(t, domain.AgentStatusVerified, result.Status)
	require.Equal(t, f.org.ID, result.OrganizationID)
	require.Equal(t, f.rule.ID, result.RuleID)
	require.Equal(t, domain.BuildAgentDID(result.AgentID), result.AgentDID)
	require.NotNil(t, result.GrantedCapabilities)
	require.NotNil(t, result.DroppedCapabilities)

	stored, err := f.agents.GetByID(result.AgentID)
	require.NoError(t, err)
	require.Equal(t, domain.AgentStatusVerified, stored.Status)
	require.NotNil(t, stored.VerifiedAt)
	require.NotNil(t, stored.PublicKey)
	require.True(t, *stored.PublicKey == key.public, "the stored key is not the key sent")
	require.Equal(t, f.org.ID, stored.OrganizationID)
	require.Equal(t, *f.rule.OwnerUserID, stored.CreatedBy)
	require.Nil(t, stored.EncryptedPrivateKey, "the server holds no private key of an enrolled workload")
	require.Equal(t, 1, f.agents.count())
	require.Equal(t, 1, f.tokens.count())

	// The issuer, the subject and the rule's id are the agent's outside
	// identity, the same three values its metadata holds.
	require.NotNil(t, stored.ExternalIdentity, "the enrolled agent has no outside identity")
	require.Equal(t, workloadTestIssuer, stored.ExternalIdentity.Issuer)
	require.Equal(t, workloadTestSubject, stored.ExternalIdentity.Subject)
	require.NotNil(t, stored.ExternalIdentity.EnrollmentRuleID)
	require.Equal(t, f.rule.ID, *stored.ExternalIdentity.EnrollmentRuleID)
	require.Equal(t, map[string]interface{}{
		"ruleId": f.rule.ID.String(), "issuer": workloadTestIssuer, "subject": workloadTestSubject,
	}, stored.Metadata[workloadEnrollmentMetadataKey])

	rows := f.audit.all()
	require.Len(t, rows, 1)
	require.Equal(t, f.org.ID, rows[0].OrganizationID)
	require.NotNil(t, rows[0].AgentID)
	require.Equal(t, result.AgentID, *rows[0].AgentID)
	require.Equal(t, "enrolled", rows[0].Metadata["outcome"])
	require.Equal(t, f.rule.ID.String(), rows[0].Metadata["ruleId"])
	require.Equal(t, workloadTestIssuer, rows[0].Metadata["issuer"])
	require.Equal(t, workloadTestSubject, rows[0].Metadata["subject"])
}

// b. A token whose issuer no rule names.
func workloadScenarioNoRule(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	token := f.mint(func(c jwt.MapClaims) { c["iss"] = "https://elsewhere.example.test" })

	f.refused(f.request(token, newWorkloadTestAgentKey(t), "report-runner"), WorkloadEnrollReasonNoRule)

	f.nothingWritten()
	require.Empty(t, f.audit.all(), "a refusal no rule is about has no organisation to be written under")
}

// c. A wrong audience, and a list without ours. A list that holds ours passes.
func workloadScenarioAudience(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)

	other := f.mint(func(c jwt.MapClaims) { c["aud"] = "https://other-server.example.test" })
	f.refused(f.request(other, key, "report-runner"), WorkloadEnrollReasonAudience)
	list := f.mint(func(c jwt.MapClaims) {
		c["aud"] = []string{"https://other-server.example.test", "https://third.example.test"}
	})
	f.refused(f.request(list, key, "report-runner"), WorkloadEnrollReasonAudience)
	absent := f.mint(func(c jwt.MapClaims) { delete(c, "aud") })
	f.refused(f.request(absent, key, "report-runner"), WorkloadEnrollReasonAudience)
	f.nothingWritten()
	require.Len(t, f.refusalRows(WorkloadEnrollReasonAudience), 3)

	// The audience is the configured one, never the request's: a proof made
	// over the token's own audience does not help either.
	holdsOurs := f.mint(func(c jwt.MapClaims) {
		c["aud"] = []string{"https://other-server.example.test", workloadTestAudience}
	})
	require.Equal(t, domain.AgentStatusVerified, f.enroll(holdsOurs, key, "report-runner").Status)
}

// d. An expired token, and one not yet valid.
func workloadScenarioTimes(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)

	expired := f.mint(func(c jwt.MapClaims) { c["exp"] = f.clock.Add(-5 * time.Minute).Unix() })
	f.refused(f.request(expired, key, "report-runner"), WorkloadEnrollReasonExpired)
	notYet := f.mint(func(c jwt.MapClaims) { c["nbf"] = f.clock.Add(5 * time.Minute).Unix() })
	f.refused(f.request(notYet, key, "report-runner"), WorkloadEnrollReasonNotYetValid)
	issuedAhead := f.mint(func(c jwt.MapClaims) { c["iat"] = f.clock.Add(5 * time.Minute).Unix() })
	f.refused(f.request(issuedAhead, key, "report-runner"), WorkloadEnrollReasonNotYetValid)
	noExpiry := f.mint(func(c jwt.MapClaims) { delete(c, "exp") })
	f.refused(f.request(noExpiry, key, "report-runner"), WorkloadEnrollReasonTokenInvalid)

	f.nothingWritten()
	require.Len(t, f.refusalRows(WorkloadEnrollReasonExpired), 1)
	require.Len(t, f.refusalRows(WorkloadEnrollReasonNotYetValid), 2)
}

// e. A tenant claim with another value, and one absent.
func workloadScenarioTenant(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)
	recorder.secret("another-tenant-5b1", "the tenant claim's value")

	other := f.mint(func(c jwt.MapClaims) { c[workloadTestTenantClaim] = "another-tenant-5b1" })
	f.refused(f.request(other, key, "report-runner"), WorkloadEnrollReasonTenant)
	absent := f.mint(func(c jwt.MapClaims) { delete(c, workloadTestTenantClaim) })
	f.refused(f.request(absent, key, "report-runner"), WorkloadEnrollReasonTenant)
	// A value that is not a string equals no rule's value.
	list := f.mint(func(c jwt.MapClaims) { c[workloadTestTenantClaim] = []string{workloadTestTenantValue} })
	f.refused(f.request(list, key, "report-runner"), WorkloadEnrollReasonTenant)

	f.nothingWritten()
	rows := f.refusalRows(WorkloadEnrollReasonTenant)
	require.Len(t, rows, 3)
	require.Equal(t, workloadTestIssuer, rows[0].Metadata["issuer"])
	require.Equal(t, workloadTestSubject, rows[0].Metadata["subject"])
	require.Equal(t, f.rule.ID.String(), rows[0].Metadata["ruleId"])
}

// A claim the rule matches that is not equal, or absent.
func workloadScenarioClaimMatches(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)
	f.rule.ClaimMatches = map[string]string{"stage": "release-lane-3"}
	recorder.secret("release-lane-3", "a matched claim's value")
	recorder.secret("review-lane-8", "a matched claim's value")

	other := f.mint(func(c jwt.MapClaims) { c["stage"] = "review-lane-8" })
	f.refused(f.request(other, key, "report-runner"), WorkloadEnrollReasonClaims)
	f.refused(f.request(f.mint(nil), key, "report-runner"), WorkloadEnrollReasonClaims)
	f.nothingWritten()

	equal := f.mint(func(c jwt.MapClaims) { c["stage"] = "release-lane-3" })
	require.Equal(t, domain.AgentStatusVerified, f.enroll(equal, key, "report-runner").Status)
}

// f. A token signed by a key the rule does not hold; alg none; HS256 keyed
// with the rule's public key.
func workloadScenarioSignature(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)

	otherKey := f.mintWith(f.otherKey, f.claims(nil))
	f.refused(f.request(otherKey, key, "report-runner"), WorkloadEnrollReasonSignature)

	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, f.claims(nil)).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	f.refused(f.request(f.remember(unsigned), key, "report-runner"), WorkloadEnrollReasonSignature)

	der, err := x509.MarshalPKIXPublicKey(&f.key.PublicKey)
	require.NoError(t, err)
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	for _, secret := range [][]byte{publicPEM, der, f.key.PublicKey.N.Bytes()} {
		symmetric := jwt.NewWithClaims(jwt.SigningMethodHS256, f.claims(nil))
		symmetric.Header["kid"] = workloadTestKeyID
		signed, err := symmetric.SignedString(secret)
		require.NoError(t, err)
		f.refused(f.request(f.remember(signed), key, "report-runner"), WorkloadEnrollReasonSignature)
	}

	// A good token whose signature is cut.
	good := f.mint(nil)
	cut := f.remember(good[:len(good)-6])
	f.refused(f.request(cut, key, "report-runner"), WorkloadEnrollReasonSignature)

	f.nothingWritten()
	require.Len(t, f.refusalRows(WorkloadEnrollReasonSignature), 6)
}

// g. The same token twice, the second time also with another key.
func workloadScenarioReplayed(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	first, second := newWorkloadTestAgentKey(t), newWorkloadTestAgentKey(t)
	token := f.mint(nil)
	result := f.enroll(token, first, "report-runner")

	f.refused(f.request(token, first, "report-runner"), WorkloadEnrollReasonReplayed)
	f.refused(f.request(token, second, "report-runner"), WorkloadEnrollReasonReplayed)

	stored, err := f.agents.GetByID(result.AgentID)
	require.NoError(t, err)
	require.True(t, *stored.PublicKey == first.public, "a replayed token replaced the agent's key")
	require.Equal(t, domain.AgentStatusVerified, stored.Status)
	require.Equal(t, 1, f.agents.count())
	require.Equal(t, 1, f.tokens.count())
	require.Len(t, f.refusalRows(WorkloadEnrollReasonReplayed), 2)
}

// h. A proof by another key, and a proof over another token.
func workloadScenarioProof(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key, other := newWorkloadTestAgentKey(t), newWorkloadTestAgentKey(t)
	token := f.mint(nil)

	byOther := f.request(token, key, "report-runner")
	byOther.Proof = f.prove(workloadTestAgentKey{private: other.private, public: key.public}, token)
	f.refused(byOther, WorkloadEnrollReasonProof)

	overOther := f.request(token, key, "report-runner")
	overOther.Proof = f.prove(key, f.mint(nil))
	f.refused(overOther, WorkloadEnrollReasonProof)

	// A proof over another audience than the configured one.
	otherAudience := f.request(token, key, "report-runner")
	otherAudience.Proof = base64.StdEncoding.EncodeToString(ed25519.Sign(key.private,
		WorkloadEnrollmentProofMessage("https://other-server.example.test", token, key.public)))
	recorder.secret(otherAudience.Proof, "the proof")
	f.refused(otherAudience, WorkloadEnrollReasonProof)

	for _, proof := range []string{"", "not base64", base64.StdEncoding.EncodeToString([]byte("short"))} {
		bad := f.request(token, key, "report-runner")
		bad.Proof = proof
		f.refused(bad, WorkloadEnrollReasonProof)
	}
	noKey := f.request(token, key, "report-runner")
	noKey.PublicKey = "AAAA"
	f.refused(noKey, WorkloadEnrollReasonProof)

	f.nothingWritten()
	// The token was not used up by a refused proof: it still enrols.
	require.Equal(t, domain.AgentStatusVerified, f.enroll(token, key, "report-runner").Status)
}

// i. A second token of the same subject and name: the same agent, the new key.
func workloadScenarioAgain(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	first, second := newWorkloadTestAgentKey(t), newWorkloadTestAgentKey(t)
	before := f.enroll(f.mint(nil), first, "report-runner")

	after := f.enroll(f.mint(nil), second, "report-runner")

	require.Equal(t, before.AgentID, after.AgentID)
	require.Equal(t, domain.AgentStatusVerified, after.Status)
	stored, err := f.agents.GetByID(after.AgentID)
	require.NoError(t, err)
	require.True(t, *stored.PublicKey == second.public, "the agent's key is not the new key")
	require.Equal(t, domain.AgentStatusVerified, stored.Status)
	require.Equal(t, 1, f.agents.count())
	require.Equal(t, 2, f.tokens.count())
}

// j. The same name from another subject, and a name a person registered.
func workloadScenarioNameTaken(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	first, second := newWorkloadTestAgentKey(t), newWorkloadTestAgentKey(t)
	enrolled := f.enroll(f.mint(nil), first, "report-runner")

	otherSubject := f.mint(func(c jwt.MapClaims) { c["sub"] = "job:pipeline-99:run-1" })
	f.refused(f.request(otherSubject, second, "report-runner"), WorkloadEnrollReasonNameTaken)

	personsKey := newWorkloadTestAgentKey(t)
	persons := &domain.Agent{
		ID: uuid.New(), OrganizationID: f.org.ID, Name: "registered-by-a-person", DisplayName: "Registered by a person",
		Status: domain.AgentStatusPending, PublicKey: &personsKey.public, CreatedBy: uuid.New(),
	}
	require.NoError(t, f.agents.Create(persons))
	f.refused(f.request(f.mint(nil), second, "registered-by-a-person"), WorkloadEnrollReasonNameTaken)

	// An agent another rule made is not this rule's either.
	otherRules := &domain.Agent{
		ID: uuid.New(), OrganizationID: f.org.ID, Name: "made-by-another-rule", DisplayName: "Made by another rule",
		Status: domain.AgentStatusVerified, PublicKey: &personsKey.public, CreatedBy: uuid.New(),
		Metadata: map[string]interface{}{workloadEnrollmentMetadataKey: map[string]interface{}{
			"ruleId": uuid.NewString(), "issuer": workloadTestIssuer, "subject": workloadTestSubject,
		}},
	}
	require.NoError(t, f.agents.Create(otherRules))
	f.refused(f.request(f.mint(nil), second, "made-by-another-rule"), WorkloadEnrollReasonNameTaken)

	stored, err := f.agents.GetByID(enrolled.AgentID)
	require.NoError(t, err)
	require.True(t, *stored.PublicKey == first.public, "a refused enrolment replaced the agent's key")
	unchanged, err := f.agents.GetByID(persons.ID)
	require.NoError(t, err)
	require.Equal(t, domain.AgentStatusPending, unchanged.Status)
	require.True(t, *unchanged.PublicKey == personsKey.public, "a refused enrolment replaced a person's agent's key")
	require.Equal(t, 3, f.agents.count())
	require.Equal(t, 1, f.tokens.count(), "a refused enrolment used up its token")
}

// k. A revoked agent enrols again, and a suspended one.
func workloadScenarioNotActive(t *testing.T, recorder *workloadRecorder) {
	for _, status := range []domain.AgentStatus{domain.AgentStatusRevoked, domain.AgentStatusSuspended} {
		f := newWorkloadFixture(t, recorder)
		first, second := newWorkloadTestAgentKey(t), newWorkloadTestAgentKey(t)
		enrolled := f.enroll(f.mint(nil), first, "report-runner")
		f.agents.setStatus(enrolled.AgentID, status)

		f.refused(f.request(f.mint(nil), second, "report-runner"), WorkloadEnrollReasonAgentNotActive)

		stored, err := f.agents.GetByID(enrolled.AgentID)
		require.NoError(t, err)
		require.Equal(t, status, stored.Status)
		require.True(t, *stored.PublicKey == first.public, "a refused enrolment replaced the agent's key")
		require.Equal(t, 1, f.tokens.count())
		require.Len(t, f.refusalRows(WorkloadEnrollReasonAgentNotActive), 1)
	}
}

// l. Capabilities asked beyond the rule's list.
func workloadScenarioCapabilities(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	req := f.request(f.mint(nil), newWorkloadTestAgentKey(t), "report-runner")
	req.Capabilities = []string{"read:files", "delete:everything", "write:reports", "admin:users", "read:files"}

	result, err := f.send(req)
	require.NoError(t, err)

	require.Equal(t, []string{"read:files", "write:reports"}, result.GrantedCapabilities)
	require.Equal(t, []string{"delete:everything", "admin:users"}, result.DroppedCapabilities)
	require.Equal(t, []string{"read:files", "write:reports"}, f.granted.granted)
	stored, err := f.agents.GetByID(result.AgentID)
	require.NoError(t, err)
	require.Equal(t, []string{"read:files", "write:reports"}, stored.Capabilities)

	rows := f.audit.all()
	require.Len(t, rows, 1)
	require.Equal(t, []string{"read:files", "write:reports"}, rows[0].Metadata["grantedCapabilities"])
	require.Equal(t, []string{"delete:everything", "admin:users"}, rows[0].Metadata["droppedCapabilities"])
}

// m. An organisation in strict mode: the rule verifies the agent.
func workloadScenarioStrictMode(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	f.org.EnforcementMode = domain.EnforcementModeStrict

	result := f.enroll(f.mint(nil), newWorkloadTestAgentKey(t), "report-runner")

	require.Equal(t, domain.AgentStatusVerified, result.Status)
	stored, err := f.agents.GetByID(result.AgentID)
	require.NoError(t, err)
	require.Equal(t, domain.AgentStatusVerified, stored.Status)
}

// n. No audience configured: nothing is read.
func workloadScenarioNotConfigured(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixtureFor(t, recorder, "")
	require.False(t, f.service.Configured())

	f.refused(f.request(f.mint(nil), newWorkloadTestAgentKey(t), "report-runner"), WorkloadEnrollReasonNotConfigured)

	f.nothingWritten()
	require.Empty(t, f.audit.all())
}

// Two organisations each hold a rule for the same issuer, with different
// tenant claim names that are both true of one token.
func workloadScenarioAmbiguous(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	otherOrg := &domain.Organization{ID: uuid.New(), Name: "Second Org", EnforcementMode: domain.EnforcementModeMonitoring}
	f.orgs.orgs[otherOrg.ID] = otherOrg
	otherOwner := uuid.New()
	second := *f.rule
	second.ID, second.OrganizationID, second.OwnerUserID = uuid.New(), otherOrg.ID, &otherOwner
	second.TenantClaim, second.TenantValue = "workspace", "team-blue-77"
	recorder.secret("team-blue-77", "the tenant claim's value")
	f.rules.rules = append(f.rules.rules, &second)

	both := f.mint(func(c jwt.MapClaims) { c["workspace"] = "team-blue-77" })
	f.refused(f.request(both, newWorkloadTestAgentKey(t), "report-runner"), WorkloadEnrollReasonAmbiguousRule)

	f.nothingWritten()
	require.Empty(t, f.audit.all(), "a refusal about two organisations is written under neither")

	// A token only one of the two rules accepts enrols in that organisation.
	onlyFirst := f.enroll(f.mint(nil), newWorkloadTestAgentKey(t), "report-runner")
	require.Equal(t, f.org.ID, onlyFirst.OrganizationID)
	onlySecond := f.enroll(f.mint(func(c jwt.MapClaims) {
		delete(c, workloadTestTenantClaim)
		c["workspace"] = "team-blue-77"
	}), newWorkloadTestAgentKey(t), "report-runner")
	require.Equal(t, otherOrg.ID, onlySecond.OrganizationID)
	require.Equal(t, second.ID, onlySecond.RuleID)
}

// A token over 16 KiB, and texts that are no token.
func workloadScenarioTokenInvalid(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)

	long := f.mint(func(c jwt.MapClaims) { c["padding"] = strings.Repeat("p", maxWorkloadTokenBytes) })
	f.refused(f.request(long, key, "report-runner"), WorkloadEnrollReasonTokenInvalid)
	for _, text := range []string{"", "not-a-token", "a.b.c"} {
		f.refused(f.request(text, key, "report-runner"), WorkloadEnrollReasonTokenInvalid)
	}
	f.nothingWritten()
	require.Empty(t, f.audit.all())

	// A rule with no owner admits nobody.
	f.rule.OwnerUserID = nil
	f.refused(f.request(f.mint(nil), key, "report-runner"), WorkloadEnrollReasonNoRule)
	f.nothingWritten()
}

// q. The cleanup removes a token row only after expires_at plus the
// allowance, and a replay just before that moment is still refused.
func workloadScenarioCleanup(t *testing.T, recorder *workloadRecorder) {
	f := newWorkloadFixture(t, recorder)
	key := newWorkloadTestAgentKey(t)
	expiresAt := f.clock.Add(2 * time.Minute)
	token := f.mint(func(c jwt.MapClaims) { c["exp"] = expiresAt.Unix() })
	f.enroll(token, key, "report-runner")
	require.Equal(t, 1, f.tokens.count())
	sweep := func() int64 {
		n, err := SweepWorkloadEnrollmentTokens(context.Background(), f.tokens, f.clock)
		require.NoError(t, err)
		return n
	}

	// Past exp but inside the leeway the token would still verify: its row
	// is there, and it is refused as replayed.
	f.clock = expiresAt.Add(10 * time.Second)
	require.EqualValues(t, 0, sweep())
	f.refused(f.request(token, key, "report-runner"), WorkloadEnrollReasonReplayed)

	// Just before exp plus the allowance the row is still there.
	f.clock = expiresAt.Add(WorkloadTokenSeenAllowance - time.Second)
	require.EqualValues(t, 0, sweep())
	require.Equal(t, 1, f.tokens.count())
	f.refused(f.request(token, key, "report-runner"), WorkloadEnrollReasonExpired)

	// After it the row goes, and the token is long expired.
	f.clock = expiresAt.Add(WorkloadTokenSeenAllowance + time.Second)
	require.EqualValues(t, 1, sweep())
	require.Equal(t, 0, f.tokens.count())
	f.refused(f.request(token, key, "report-runner"), WorkloadEnrollReasonExpired)
	require.Equal(t, 0, f.tokens.count())
}

// o. Over every scenario above: the log, every answer, every audit row and
// every error text hold neither the token, nor one of its three parts, nor
// the proof, nor the public key, nor a claim's value; an audit row names the
// issuer and the subject and no other claim. A finding prints what was found
// and its length, never the value.
func testWorkloadEnrollSecrecy(t *testing.T) {
	recorder := newWorkloadRecorder()
	logged := captureSignInAlertLogOutput(t, func() {
		for _, scenario := range workloadScenarios {
			scenario.run(t, recorder)
		}
	})
	if t.Failed() {
		return
	}
	require.NotEmpty(t, logged, "the scenarios logged nothing, so the check of the log would pass vacuously")
	require.NotEmpty(t, recorder.outputs)
	require.NotEmpty(t, recorder.auditRows)
	require.Greater(t, len(recorder.secrets), 100, "values recorded as secret")

	finding := func(where, text string, allowed map[string]bool) {
		for secret, what := range recorder.secrets {
			if !allowed[secret] && strings.Contains(text, secret) {
				t.Errorf("%s holds %s (%d bytes)", where, what, len(secret))
			}
		}
	}
	identity := map[string]string{workloadTestIssuer: "the issuer", workloadTestSubject: "the subject"}
	for value, what := range identity {
		if strings.Contains(logged, value) {
			t.Errorf("the log holds %s (%d bytes)", what, len(value))
		}
	}
	finding("the log", logged, nil)
	for _, output := range recorder.outputs {
		finding(output.where, output.text, nil)
		for value, what := range identity {
			if strings.Contains(output.text, value) {
				t.Errorf("%s holds %s (%d bytes)", output.where, what, len(value))
			}
		}
	}
	for _, row := range recorder.auditRows {
		finding("an audit row", row, nil)
	}
}

// workloadRequestCounter stands in for http.DefaultTransport and counts the
// requests sent while an enrolment runs. It answers none.
type workloadRequestCounter struct {
	mu       sync.Mutex
	enrolled int
}

func (c *workloadRequestCounter) RoundTrip(*http.Request) (*http.Response, error) {
	// A request counts when the goroutine that sends it runs the enrolment,
	// or was started by it: the test's own name is on that stack. A request
	// another test's goroutine still has in flight is not this test's.
	if stack := string(debug.Stack()); strings.Contains(stack, "WorkloadEnroll") || strings.Contains(stack, "workload_") {
		c.mu.Lock()
		c.enrolled++
		c.mu.Unlock()
	}
	return nil, errors.New("no request leaves this test")
}

// p. No request leaves: the service takes no HTTP client, and with the
// default transport replaced by one that counts, a good enrolment sends none.
func testWorkloadEnrollSendsNoRequest(t *testing.T) {
	counter := &workloadRequestCounter{}
	previous := http.DefaultTransport
	http.DefaultTransport = counter
	defer func() { http.DefaultTransport = previous }()

	// The counter does count a request sent from here.
	_, err := http.Get("https://tokens.example.test/.well-known/jwks.json")
	require.Error(t, err)
	require.Equal(t, 1, counter.enrolled, "the stand-in transport does not see this test's requests")

	workloadScenarioEnrols(t, newWorkloadRecorder())

	require.Equal(t, 1, counter.enrolled, "an enrolment sent a request")
}
