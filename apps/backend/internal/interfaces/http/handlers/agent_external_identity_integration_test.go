//go:build integration

package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// The outside identity of an enrolled agent, through the real handlers and a
// real Postgres: POST /api/v1/workload/enroll stores the token's issuer and
// subject and the rule's id in the agents columns of migration 149,
// GET /api/v1/agents/{id} answers them as externalIdentity, and
// GET /api/v1/agents?externalIssuer=&externalSubject= finds the agent by them,
// in the caller's organization only. An agent registered as the SDK's secure()
// registers one, with POST /api/v1/agents, has no externalIdentity.
//
// The issuer, the keys and the tokens are made up here; no request leaves the
// process.
//
// Build-tag gated: requires Postgres reachable via TEST_DATABASE_URL with the
// AIM schema applied.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestAgentExternalIdentity ./internal/interfaces/http/handlers/...

// externalIdentityStack is the enrolment route and the agent routes on the
// services cmd/server builds, for one organization with one rule.
type externalIdentityStack struct {
	app   *fiber.App
	route *workloadRoute
	orgID uuid.UUID
}

// newExternalIdentityStack seeds an organization with one enrolment rule that
// names issuer, and mounts the routes. The middleware stands in for the JWT
// middleware and the SDK token middleware: it sets the caller's organization
// and user, and marks a registration as the SDK's.
func newExternalIdentityStack(t *testing.T, db *sql.DB, issuer string, key *rsa.PrivateKey) *externalIdentityStack {
	t.Helper()
	ctx := context.Background()
	orgID, userID := seedQuickstartOrganization(t, db, ctx)

	keySet, err := json.Marshal(map[string]interface{}{"keys": []map[string]string{{
		"kty": "RSA", "kid": workloadRouteKeyID, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	rule := &domain.WorkloadEnrollmentRule{
		ID: uuid.New(), OrganizationID: orgID, Name: "environment", Issuer: issuer,
		TenantClaim: "org_id", TenantValue: "tenant-" + orgID.String()[:8], ClaimMatches: map[string]string{},
		KeySet: keySet, Capabilities: []string{}, OwnerUserID: &userID,
		Source: domain.WorkloadEnrollmentSourceEnvironment, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}
	ruleRepo := repository.NewWorkloadEnrollmentRuleRepository(db)
	require.NoError(t, ruleRepo.Create(ctx, rule))

	sqlxDB := sqlx.NewDb(db, "postgres")
	agentRepo := repository.NewAgentRepository(db)
	orgRepo := repository.NewOrganizationRepository(db)
	userRepo := repository.NewUserRepository(db)
	auditRepo := repository.NewAuditLogRepository(db)
	capRepo := repository.NewCapabilityRepository(sqlxDB)
	alertRepo := repository.NewAlertRepository(db)
	trustScoreRepo := repository.NewTrustScoreRepository(db)
	trustCalc := application.NewTrustCalculator(trustScoreRepo, repository.NewAPIKeyRepository(db), auditRepo, capRepo, agentRepo, alertRepo)
	capSvc := application.NewCapabilityService(capRepo, agentRepo, auditRepo, alertRepo, trustCalc, trustScoreRepo)
	capReqSvc := application.NewCapabilityRequestService(repository.NewCapabilityRequestRepository(sqlxDB), capRepo, agentRepo, orgRepo)
	agentSvc := application.NewAgentService(agentRepo, trustCalc, trustScoreRepo, nil, alertRepo, nil, capRepo,
		nil, repository.NewTagRepository(db), userRepo, orgRepo, capReqSvc)
	auditSvc := application.NewAuditService(auditRepo)

	enrollment := application.NewWorkloadEnrollmentService(workloadRouteAudience,
		application.NewWorkloadEnrollmentRuleService(ruleRepo, ruleRepo),
		repository.NewWorkloadEnrollmentTokenRepository(db), agentSvc, auditSvc)
	tagSvc := application.NewTagService(repository.NewTagRepository(db), agentRepo, repository.NewMCPServerRepository(db))
	agentHandler := NewAgentHandler(agentSvc, nil, auditSvc, nil, nil, nil, nil, capSvc, tagSvc, orgRepo, nil, nil)

	app := fiber.New()
	app.Post("/api/v1/workload/enroll", NewWorkloadEnrollmentHandler(enrollment).Enroll)
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		c.Locals("user_id", userID)
		c.Locals("is_sdk_registration", true)
		return c.Next()
	})
	app.Post("/api/v1/agents", agentHandler.CreateAgent)
	app.Get("/api/v1/agents", agentHandler.ListAgents)
	app.Get("/api/v1/agents/:id", agentHandler.GetAgent)

	return &externalIdentityStack{
		app:   app,
		route: &workloadRoute{t: t, app: app, key: key, rule: rule},
		orgID: orgID,
	}
}

// enroll enrols name with a token of the stack's rule for subject and returns
// the id of the agent.
func (s *externalIdentityStack) enroll(t *testing.T, name, subject string) string {
	t.Helper()
	token := s.route.token(func(claims jwt.MapClaims) {
		claims["iss"] = s.route.rule.Issuer
		claims["sub"] = subject
		claims["org_id"] = s.route.rule.TenantValue
	})
	body, _ := s.route.body(token, name)
	status, answer, text := s.route.postJSON(body)
	require.Equal(t, fiber.StatusOK, status, "body: %s", text)
	agentID, _ := answer["agentId"].(string)
	require.NotEmpty(t, agentID, "body: %s", text)
	return agentID
}

func (s *externalIdentityStack) do(t *testing.T, method, path string, body string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out), "body: %s", raw)
	return resp.StatusCode, out
}

// listIDs returns the ids of the agents GET /api/v1/agents answers for query,
// and its total.
func (s *externalIdentityStack) listIDs(t *testing.T, query url.Values) ([]string, float64) {
	t.Helper()
	status, body := s.do(t, "GET", "/api/v1/agents?"+query.Encode(), "")
	require.Equal(t, fiber.StatusOK, status, "body: %v", body)
	agents, _ := body["agents"].([]any)
	ids := make([]string, 0, len(agents))
	for _, entry := range agents {
		agent, _ := entry.(map[string]any)
		id, _ := agent["id"].(string)
		ids = append(ids, id)
	}
	total, _ := body["total"].(float64)
	return ids, total
}

func TestAgentExternalIdentityOfAnEnrolledAgent(t *testing.T) {
	db := quickstartEnforcementTestDB(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	suffix := uuid.NewString()[:8]
	issuer := "https://tokens-" + suffix + ".example.test"
	subject := "job:pipeline-" + suffix + ":run-7"
	stack := newExternalIdentityStack(t, db, issuer, key)
	// A second organization whose rule names another issuer: its caller must
	// not find the first organization's agent by the first one's identity.
	other := newExternalIdentityStack(t, db, "https://tokens-other-"+suffix+".example.test", key)

	enrolledID := stack.enroll(t, "enrolled-"+suffix, subject)
	// A second agent of the same issuer and another subject, so the subject
	// narrows the list.
	siblingID := stack.enroll(t, "sibling-"+suffix, subject+"-sibling")

	// The registration secure() sends: POST /api/v1/agents with the SDK's key.
	public, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	registration, err := json.Marshal(map[string]any{
		"name": "secured-" + suffix, "displayName": "Secured", "agentType": "custom",
		"publicKey": base64.StdEncoding.EncodeToString(public),
		// A registration cannot name an outside identity for itself.
		"externalIdentity": map[string]any{"issuer": issuer, "subject": subject},
	})
	require.NoError(t, err)
	status, secured := stack.do(t, "POST", "/api/v1/agents", string(registration))
	require.Equal(t, fiber.StatusCreated, status, "body: %v", secured)
	securedID, _ := secured["id"].(string)
	require.NotEmpty(t, securedID)

	// The read route answers the issuer, the subject and the rule's id.
	status, read := stack.do(t, "GET", "/api/v1/agents/"+enrolledID, "")
	require.Equal(t, fiber.StatusOK, status, "body: %v", read)
	identity, ok := read["externalIdentity"].(map[string]any)
	require.True(t, ok, "the enrolled agent has no externalIdentity: %v", read)
	assert.Equal(t, issuer, identity["issuer"])
	assert.Equal(t, subject, identity["subject"])
	assert.Equal(t, stack.route.rule.ID.String(), identity["enrollmentRuleId"])
	assert.Len(t, identity, 3, "externalIdentity holds the three values and nothing of the token")

	// The columns hold the same three values as the metadata.
	var storedIssuer, storedSubject, storedRule, metaIssuer, metaSubject, metaRule string
	require.NoError(t, db.QueryRow(`
		SELECT external_issuer, external_subject, enrollment_rule_id::text,
		       metadata->'workloadEnrollment'->>'issuer',
		       metadata->'workloadEnrollment'->>'subject',
		       metadata->'workloadEnrollment'->>'ruleId'
		  FROM agents WHERE id = $1`, enrolledID).
		Scan(&storedIssuer, &storedSubject, &storedRule, &metaIssuer, &metaSubject, &metaRule))
	assert.Equal(t, []string{issuer, subject, stack.route.rule.ID.String()}, []string{storedIssuer, storedSubject, storedRule})
	assert.Equal(t, []string{metaIssuer, metaSubject, metaRule}, []string{storedIssuer, storedSubject, storedRule})

	// The list filter by issuer and subject returns exactly that agent.
	ids, total := stack.listIDs(t, url.Values{"externalIssuer": {issuer}, "externalSubject": {subject}})
	assert.Equal(t, []string{enrolledID}, ids)
	assert.Equal(t, float64(1), total)
	ids, total = stack.listIDs(t, url.Values{"externalIssuer": {issuer}, "externalSubject": {subject}, "limit": {"10"}})
	assert.Equal(t, []string{enrolledID}, ids)
	assert.Equal(t, float64(1), total, "the total of a paged list counts the agents that pass")

	// The issuer alone returns both enrolled agents, and not the registered one.
	ids, _ = stack.listIDs(t, url.Values{"externalIssuer": {issuer}})
	assert.ElementsMatch(t, []string{enrolledID, siblingID}, ids)

	// A subject no agent has returns none, and a subject without its issuer is
	// refused.
	ids, total = stack.listIDs(t, url.Values{"externalIssuer": {issuer}, "externalSubject": {"job:nobody"}})
	assert.Empty(t, ids)
	assert.Equal(t, float64(0), total)
	status, refused := stack.do(t, "GET", "/api/v1/agents?"+url.Values{"externalSubject": {subject}}.Encode(), "")
	assert.Equal(t, fiber.StatusBadRequest, status)
	assert.Equal(t, "externalSubject needs externalIssuer", refused["error"])

	// Another organization's caller finds nothing by the same identity, and
	// cannot read the agent.
	ids, total = other.listIDs(t, url.Values{"externalIssuer": {issuer}, "externalSubject": {subject}})
	assert.Empty(t, ids)
	assert.Equal(t, float64(0), total)
	status, _ = other.do(t, "GET", "/api/v1/agents/"+enrolledID, "")
	assert.Equal(t, fiber.StatusNotFound, status)

	// The agent secure() made has no externalIdentity, in the answer of its
	// registration, in the read route and in the list.
	assert.NotContains(t, secured, "externalIdentity")
	status, read = stack.do(t, "GET", "/api/v1/agents/"+securedID, "")
	require.Equal(t, fiber.StatusOK, status, "body: %v", read)
	assert.NotContains(t, read, "externalIdentity")
	status, all := stack.do(t, "GET", "/api/v1/agents", "")
	require.Equal(t, fiber.StatusOK, status)
	listed, _ := all["agents"].([]any)
	require.Len(t, listed, 3)
	for _, entry := range listed {
		agent, _ := entry.(map[string]any)
		if agent["id"] == securedID {
			assert.NotContains(t, agent, "externalIdentity")
		} else {
			assert.Contains(t, agent, "externalIdentity")
		}
	}

	// A later enrolment of the same rule, subject and name is the same agent,
	// and its identity is unchanged.
	again := stack.enroll(t, "enrolled-"+suffix, subject)
	assert.Equal(t, enrolledID, again)
	status, read = stack.do(t, "GET", "/api/v1/agents/"+enrolledID, "")
	require.Equal(t, fiber.StatusOK, status)
	assert.Equal(t, identity, read["externalIdentity"])
}
