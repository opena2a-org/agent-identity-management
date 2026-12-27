//go:build integration

package main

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
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// workloadRulesSigner is a made-up outside issuer: its name, its key and the
// key set a rule holds of it.
type workloadRulesSigner struct {
	issuer string
	key    *rsa.PrivateKey
	keySet json.RawMessage
}

func newWorkloadRulesSigner(t *testing.T) workloadRulesSigner {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keySet, err := json.Marshal(map[string]interface{}{"keys": []map[string]string{{
		"kty": "RSA", "kid": "signer-key-1", "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
	require.NoError(t, err)
	return workloadRulesSigner{issuer: "https://tokens-" + uuid.NewString()[:8] + ".example.test", key: key, keySet: keySet}
}

// An organization that has the rule of its server's environment gets a second
// one through POST /api/v1/admin/workload-enrollment-rules, and an agent
// enrols with a token of that second issuer. The first rule goes on enrolling.
// A member is refused with 403. The same issuer, tenant claim and tenant value
// are refused with 409 in another organization, and so is a name in use. A
// disabled rule and a deleted one enrol nobody. Each change left one audit row
// with the administrator's id, the rule and the issuer.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestWorkloadEnrollmentRulesRoundTrip ./cmd/server/
func TestWorkloadEnrollmentRulesRoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping workload enrolment rules integration test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())

	withEnvironment(t, "", false)
	t.Setenv("JWT_SECRET", "workload-rules-integration-secret-of-32-chars")
	ctx := context.Background()
	const audience = "https://aim.example.test"

	jwtService := auth.NewJWTService()
	seedOrg := func(role domain.UserRole) (org, user uuid.UUID, orgDomain, token string) {
		t.Helper()
		org, user = uuid.New(), uuid.New()
		name := "workload-rules-" + org.String()[:8]
		orgDomain = name + ".example.invalid"
		_, err := db.ExecContext(ctx, `INSERT INTO organizations (id, name, domain) VALUES ($1, $2, $3)`, org, name, orgDomain)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO users (id, organization_id, email, name, provider, provider_id, role, password_hash, status)
			VALUES ($1, $2, $3, 'workload rules test user', 'local', $4, $5, 'x', 'active')`,
			user, org, name+"@example.invalid", user.String(), string(role))
		require.NoError(t, err)
		t.Cleanup(func() {
			agents := `SELECT id FROM agents WHERE organization_id = $1`
			_, _ = db.ExecContext(ctx, `DELETE FROM workload_enrollment_rules WHERE organization_id = $1`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM agent_capabilities WHERE agent_id IN (`+agents+`)`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM trust_scores WHERE agent_id IN (`+agents+`)`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE organization_id = $1`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM alerts WHERE organization_id = $1`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM audit_logs WHERE organization_id = $1`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE organization_id = $1`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE organization_id = $1`, org)
			_, _ = db.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, org)
		})
		token, err = jwtService.GenerateAccessToken(user.String(), org.String(), name+"@example.invalid", string(role))
		require.NoError(t, err)
		return org, user, orgDomain, token
	}
	org, admin, orgDomain, adminToken := seedOrg(domain.RoleAdmin)
	_, _, _, otherAdminToken := seedOrg(domain.RoleAdmin)
	memberToken, err := jwtService.GenerateAccessToken(uuid.NewString(), org.String(), "member@example.invalid", string(domain.RoleMember))
	require.NoError(t, err)

	// The services the two route families reach, from the constructors
	// initServices uses.
	repos, _ := initRepositories(db)
	masterKey := make([]byte, 32)
	_, err = rand.Read(masterKey)
	require.NoError(t, err)
	keyVault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(masterKey))
	require.NoError(t, err)
	auditService := application.NewAuditService(repos.AuditLog)
	policyService := application.NewSecurityPolicyService(repos.SecurityPolicy, repos.Alert, repos.AuditLog)
	trustCalc := application.NewTrustCalculatorWithVerification(repos.TrustScore, repos.APIKey, repos.AuditLog, repos.Capability, repos.Agent, repos.Alert, repos.VerificationEvent)
	verificationEvents := application.NewVerificationEventService(repos.VerificationEvent, repos.Agent, application.NewDriftDetectionService(repos.Agent, repos.Alert))
	agentService := application.NewAgentService(repos.Agent, trustCalc, repos.TrustScore, keyVault, repos.Alert, policyService, repos.Capability,
		verificationEvents, repos.Tag, repos.User, repos.Organization, nil)
	rules := application.NewWorkloadEnrollmentRuleService(repos.WorkloadEnrollment, repos.WorkloadEnrollment)
	enrollment := application.NewWorkloadEnrollmentService(audience, rules, repository.NewWorkloadEnrollmentTokenRepository(db), agentService, auditService)

	app := fiber.New(fiber.Config{ErrorHandler: customErrorHandler})
	app.Use(middleware.RecoveryMiddleware())
	mountAPIRoutes(app, &Handlers{
		WorkloadEnrollment:      handlers.NewWorkloadEnrollmentHandler(enrollment),
		WorkloadEnrollmentRules: handlers.NewWorkloadEnrollmentRuleHandler(rules, auditService),
	}, &Services{Secrets: &application.SecretsService{}}, jwtService, nil, db)

	do := func(method, path, token string, body interface{}) (int, map[string]interface{}) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			reader = strings.NewReader(string(raw))
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		answer := map[string]interface{}{}
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
		}
		return resp.StatusCode, answer
	}
	enrol := func(signer workloadRulesSigner, name string) (int, map[string]interface{}) {
		t.Helper()
		now := time.Now()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": signer.issuer, "aud": audience, "sub": "job:" + name, "org_id": "acme", "jti": uuid.NewString(),
			"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(10 * time.Minute).Unix(),
		})
		token.Header["kid"] = "signer-key-1"
		signed, err := token.SignedString(signer.key)
		require.NoError(t, err)
		public, private, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		publicKey := base64.StdEncoding.EncodeToString(public)
		proof := ed25519.Sign(private, application.WorkloadEnrollmentProofMessage(audience, signed, publicKey))
		return do(fiber.MethodPost, "/api/v1/workload/enroll", "", map[string]interface{}{
			"token": signed, "publicKey": publicKey, "proof": base64.StdEncoding.EncodeToString(proof),
			"name": name, "capabilities": []string{"read:files"},
		})
	}
	ruleBody := func(name string, signer workloadRulesSigner) map[string]interface{} {
		return map[string]interface{}{
			"name": name, "issuer": signer.issuer, "tenantClaim": "org_id", "tenantValue": "acme",
			"keySet": signer.keySet, "capabilities": []string{"read:files"},
		}
	}
	const path = "/api/v1/admin/workload-enrollment-rules"

	// The rule of the environment, written as a start writes it.
	first, second := newWorkloadRulesSigner(t), newWorkloadRulesSigner(t)
	environmentRule, err := rules.SeedFromEnvironment(ctx, config.WorkloadEnrollConfig{
		Audience: audience, Issuer: first.issuer, TenantClaim: "org_id", TenantValue: "acme",
		JWKS: string(first.keySet), Capabilities: []string{"read:files"},
	}, orgDomain)
	require.NoError(t, err)

	// Before the second rule, a token of its issuer enrols nobody; a member
	// cannot create it.
	status, answer := enrol(second, "second-runner")
	require.Equal(t, fiber.StatusForbidden, status, "%v", answer)
	assert.Equal(t, "no_rule", answer["reason"])
	for method, target := range map[string]string{
		fiber.MethodGet:    path,
		fiber.MethodPost:   path,
		fiber.MethodDelete: path + "/" + environmentRule.ID.String(),
	} {
		status, answer = do(method, target, memberToken, nil)
		assert.Equal(t, fiber.StatusForbidden, status, "a member's %s: %v", method, answer)
	}

	status, created := do(fiber.MethodPost, path, adminToken, ruleBody("second", second))
	require.Equal(t, fiber.StatusCreated, status, "%v", created)
	assert.Equal(t, "admin", created["source"])
	ruleID, err := uuid.Parse(created["id"].(string))
	require.NoError(t, err)

	status, answer = enrol(second, "second-runner")
	require.Equal(t, fiber.StatusOK, status, "%v", answer)
	assert.Equal(t, "verified", answer["status"])
	assert.Equal(t, ruleID.String(), answer["ruleId"])
	assert.Equal(t, org.String(), answer["organizationId"])
	var stored string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status FROM agents WHERE id = $1 AND organization_id = $2`, answer["agentId"], org).Scan(&stored))
	assert.Equal(t, "verified", stored)

	status, answer = enrol(first, "first-runner")
	require.Equal(t, fiber.StatusOK, status, "the environment's rule: %v", answer)
	assert.Equal(t, environmentRule.ID.String(), answer["ruleId"])

	// Refused: the same three values in another organization, a name in use,
	// and another organization's reach for this rule.
	status, answer = do(fiber.MethodPost, path, otherAdminToken, ruleBody("theirs", second))
	assert.Equal(t, fiber.StatusConflict, status)
	assert.Contains(t, answer["error"], "another organization already holds")
	status, answer = do(fiber.MethodPost, path, adminToken, ruleBody("second", newWorkloadRulesSigner(t)))
	assert.Equal(t, fiber.StatusConflict, status)
	assert.Contains(t, answer["error"], "name is used by another workload enrolment rule")
	status, answer = do(fiber.MethodPost, path, adminToken, ruleBody("environment", newWorkloadRulesSigner(t)))
	assert.Equal(t, fiber.StatusBadRequest, status, "%v", answer)
	status, _ = do(fiber.MethodPost, path+"/"+ruleID.String()+"/disable", otherAdminToken, nil)
	assert.Equal(t, fiber.StatusNotFound, status)
	status, _ = do(fiber.MethodDelete, path+"/"+ruleID.String(), otherAdminToken, nil)
	assert.Equal(t, fiber.StatusNotFound, status)

	status, answer = do(fiber.MethodGet, path, adminToken, nil)
	require.Equal(t, fiber.StatusOK, status)
	listed := map[string]interface{}{}
	for _, entry := range answer["rules"].([]interface{}) {
		rule := entry.(map[string]interface{})
		listed[rule["name"].(string)] = rule["issuer"]
	}
	assert.Equal(t, map[string]interface{}{"environment": first.issuer, "second": second.issuer}, listed)
	status, answer = do(fiber.MethodGet, path, otherAdminToken, nil)
	require.Equal(t, fiber.StatusOK, status)
	assert.Equal(t, []interface{}{}, answer["rules"])

	// Disabled, then deleted: a token of the issuer enrols nobody. The agent
	// it enrolled stays.
	status, answer = do(fiber.MethodPost, path+"/"+ruleID.String()+"/disable", adminToken, nil)
	require.Equal(t, fiber.StatusOK, status, "%v", answer)
	assert.Equal(t, false, answer["enabled"])
	status, answer = enrol(second, "late-runner")
	assert.Equal(t, fiber.StatusForbidden, status)
	assert.Equal(t, "no_rule", answer["reason"])
	status, answer = do(fiber.MethodDelete, path+"/"+ruleID.String(), adminToken, nil)
	require.Equal(t, fiber.StatusNoContent, status, "%v", answer)
	status, answer = enrol(second, "late-runner")
	assert.Equal(t, fiber.StatusForbidden, status)
	assert.Equal(t, "no_rule", answer["reason"])
	var agents int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM agents WHERE organization_id = $1 AND status = 'verified'`, org).Scan(&agents))
	assert.Equal(t, 2, agents)

	// One audit row for each change, by the administrator, with the rule and
	// the issuer.
	auditRows, err := db.QueryContext(ctx, `SELECT action, user_id, metadata->>'ruleName', metadata->>'issuer' FROM audit_logs
		WHERE organization_id = $1 AND resource_type = 'workload_enrollment_rule' AND resource_id = $2 AND user_id IS NOT NULL
		  AND metadata->>'ruleName' IS NOT NULL ORDER BY timestamp`, org, ruleID)
	require.NoError(t, err)
	defer func() { _ = auditRows.Close() }()
	var actions []string
	for auditRows.Next() {
		var action, ruleName, issuer string
		var user uuid.UUID
		require.NoError(t, auditRows.Scan(&action, &user, &ruleName, &issuer))
		assert.Equal(t, admin, user)
		assert.Equal(t, "second", ruleName)
		assert.Equal(t, second.issuer, issuer)
		actions = append(actions, action)
	}
	require.NoError(t, auditRows.Err())
	assert.Equal(t, []string{"create", "update", "delete"}, actions)
}
