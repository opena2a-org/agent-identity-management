package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// These tests pin the bodies, the answers and the audit rows of
// /api/v1/admin/workload-enrollment-rules. What the store refuses is pinned by
// the service's tests and by cmd/server's round trip against PostgreSQL.

// ruleRouteService holds rules in memory and answers err to every change.
type ruleRouteService struct {
	rules []*domain.WorkloadEnrollmentRule
	err   error
}

func (s *ruleRouteService) ListRules(_ context.Context, org uuid.UUID) ([]*domain.WorkloadEnrollmentRule, error) {
	var out []*domain.WorkloadEnrollmentRule
	for _, rule := range s.rules {
		if rule.OrganizationID == org {
			out = append(out, rule)
		}
	}
	return out, nil
}

func (s *ruleRouteService) GetRule(_ context.Context, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	for _, rule := range s.rules {
		if rule.ID == id {
			return rule, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

func (s *ruleRouteService) CreateAdminRule(_ context.Context, org, admin uuid.UUID, in application.WorkloadEnrollmentRuleInput) (*domain.WorkloadEnrollmentRule, error) {
	if s.err != nil {
		return nil, s.err
	}
	rule := &domain.WorkloadEnrollmentRule{
		ID: uuid.New(), OrganizationID: org, Name: in.Name, Issuer: in.Issuer, TenantClaim: in.TenantClaim,
		TenantValue: in.TenantValue, ClaimMatches: in.ClaimMatches, KeySet: in.KeySet, Capabilities: in.Capabilities,
		OwnerUserID: &admin, Source: domain.WorkloadEnrollmentSourceAdmin, Enabled: true,
	}
	s.rules = append(s.rules, rule)
	return rule, nil
}

func (s *ruleRouteService) DisableRule(ctx context.Context, _, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	if s.err != nil {
		return nil, s.err
	}
	rule, err := s.GetRule(ctx, id)
	if err == nil {
		rule.Enabled = false
	}
	return rule, err
}

func (s *ruleRouteService) DeleteRule(_ context.Context, _, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	if s.err != nil {
		return nil, s.err
	}
	for i, rule := range s.rules {
		if rule.ID == id {
			s.rules = append(s.rules[:i], s.rules[i+1:]...)
			return rule, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

const (
	ruleRoutePath = "/api/v1/admin/workload-enrollment-rules"
	ruleRouteKeyX = "bWFkZS11cC1rZXktZm9yLXRoZS1ydWxlLXJvdXRl"
	ruleRouteBody = `{"name":"ci","issuer":"https://ci.example.test","tenantClaim":"org_id","tenantValue":"acme",` +
		`"keySet":{"keys":[{"kty":"RSA","kid":"ci-1","n":"` + ruleRouteKeyX + `","e":"AQAB"},{"kty":"RSA","n":"` + ruleRouteKeyX + `","e":"AQAB"}]},` +
		`"capabilities":["read:files"]}`
)

type ruleRoute struct {
	t         *testing.T
	app       *fiber.App
	service   *ruleRouteService
	audit     *[]pamAuditRow
	org, user uuid.UUID
}

// newRuleRoute mounts the handler with no role gate: a request is the route's
// administrator in the route's organization.
func newRuleRoute(t *testing.T) *ruleRoute {
	t.Helper()
	r := &ruleRoute{t: t, service: &ruleRouteService{}, audit: &[]pamAuditRow{}, org: uuid.New(), user: uuid.New()}
	h := &WorkloadEnrollmentRuleHandler{rules: r.service, audit: pamAudit{rows: r.audit}}
	r.app = fiber.New()
	r.app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", r.org)
		c.Locals("user_id", r.user)
		return c.Next()
	})
	r.app.Get(ruleRoutePath, h.ListRules)
	r.app.Post(ruleRoutePath, h.CreateRule)
	r.app.Post(ruleRoutePath+"/:id/disable", h.DisableRule)
	r.app.Delete(ruleRoutePath+"/:id", h.DeleteRule)
	return r
}

func (r *ruleRoute) do(method, path, body string) (int, string) {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.app.Test(req)
	require.NoError(r.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(r.t, err)
	return resp.StatusCode, string(raw)
}

// Each change writes one audit row that names the rule, its issuer and the
// administrator, and neither an answer nor a row holds a key.
func TestWorkloadEnrollmentRuleRoutesAuditEveryChange(t *testing.T) {
	r := newRuleRoute(t)
	status, answer := r.do(http.MethodPost, ruleRoutePath, ruleRouteBody)
	require.Equal(t, fiber.StatusCreated, status, answer)
	require.Len(t, r.service.rules, 1)
	id := r.service.rules[0].ID
	assert.Contains(t, answer, `"id":"`+id.String()+`"`)
	assert.Contains(t, answer, `"keyIds":["ci-1"]`)
	assert.Contains(t, answer, `"claimMatches":{}`)
	assert.Contains(t, answer, `"source":"admin"`)
	assert.Contains(t, answer, `"hasOwner":true`)
	assert.NotContains(t, answer, ruleRouteKeyX)
	assert.NotContains(t, answer, r.user.String(), "the answer names no person")

	status, answer = r.do(http.MethodGet, ruleRoutePath, "")
	require.Equal(t, fiber.StatusOK, status, answer)
	assert.Contains(t, answer, `"total":1`)
	assert.NotContains(t, answer, ruleRouteKeyX)

	status, answer = r.do(http.MethodPost, ruleRoutePath+"/"+id.String()+"/disable", "")
	require.Equal(t, fiber.StatusOK, status, answer)
	assert.Contains(t, answer, `"enabled":false`)

	status, answer = r.do(http.MethodDelete, ruleRoutePath+"/"+id.String(), "")
	require.Equal(t, fiber.StatusNoContent, status, answer)

	status, answer = r.do(http.MethodGet, ruleRoutePath, "")
	require.Equal(t, fiber.StatusOK, status)
	assert.JSONEq(t, `{"rules":[],"total":0}`, answer)

	rows := *r.audit
	require.Len(t, rows, 3)
	for i, want := range []struct {
		action  domain.AuditAction
		enabled bool
	}{{domain.AuditActionCreate, true}, {domain.AuditActionUpdate, false}, {domain.AuditActionDelete, false}} {
		row := rows[i]
		assert.Equal(t, want.action, row.action)
		assert.Equal(t, r.org, row.org)
		assert.Equal(t, r.user, row.user, "the acting administrator")
		assert.Equal(t, "workload_enrollment_rule", row.resourceType)
		assert.Equal(t, id, row.resourceID)
		assert.Equal(t, map[string]interface{}{
			"ruleName": "ci", "issuer": "https://ci.example.test", "tenantClaim": "org_id", "tenantValue": "acme",
			"capabilities": []string{"read:files"}, "source": "admin", "enabled": want.enabled,
		}, row.metadata)
	}
}

// A body field the route does not know is refused by name, and what the
// server sets cannot be sent.
func TestWorkloadEnrollmentRuleCreateRefusesAnUnknownField(t *testing.T) {
	r := newRuleRoute(t)
	for _, field := range []string{"claim_matches", "source", "ownerUserId", "enabled", "organizationId"} {
		status, answer := r.do(http.MethodPost, ruleRoutePath, `{"`+field+`":{},`+ruleRouteBody[1:])
		assert.Equal(t, fiber.StatusBadRequest, status, field)
		assert.JSONEq(t, `{"error":"unknown field: `+field+`"}`, answer)
	}
	status, _ := r.do(http.MethodPost, ruleRoutePath, `[]`)
	assert.Equal(t, fiber.StatusBadRequest, status)
	assert.Empty(t, r.service.rules)
	assert.Empty(t, *r.audit)
}

// A rule of another organization is answered as one that does not exist, and
// is not changed.
func TestWorkloadEnrollmentRuleRoutesAnswerAnotherOrganizationsRuleAsNotFound(t *testing.T) {
	r := newRuleRoute(t)
	foreign := &domain.WorkloadEnrollmentRule{ID: uuid.New(), OrganizationID: uuid.New(), Name: "theirs", Enabled: true}
	r.service.rules = append(r.service.rules, foreign)

	for _, id := range []string{foreign.ID.String(), uuid.NewString()} {
		status, _ := r.do(http.MethodPost, ruleRoutePath+"/"+id+"/disable", "")
		assert.Equal(t, fiber.StatusNotFound, status)
		status, _ = r.do(http.MethodDelete, ruleRoutePath+"/"+id, "")
		assert.Equal(t, fiber.StatusNotFound, status)
	}
	status, _ := r.do(http.MethodDelete, ruleRoutePath+"/not-an-id", "")
	assert.Equal(t, fiber.StatusBadRequest, status)
	status, answer := r.do(http.MethodGet, ruleRoutePath, "")
	assert.Equal(t, fiber.StatusOK, status)
	assert.NotContains(t, answer, "theirs")

	assert.Len(t, r.service.rules, 1)
	assert.True(t, foreign.Enabled)
	assert.Empty(t, *r.audit)
}

// Each service error has one answer, a refused create writes no audit row, and
// a failure the service did not expect says nothing of its cause.
func TestWorkloadEnrollmentRuleRoutesAnswerEachServiceError(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		text   string
	}{
		{&application.WorkloadEnrollmentRuleInvalidError{Reason: domain.ErrWorkloadEnrollmentTenantClaimMissing.Error()},
			fiber.StatusBadRequest, domain.ErrWorkloadEnrollmentTenantClaimMissing.Error()},
		{domain.ErrWorkloadEnrollmentRuleHeld, fiber.StatusConflict, "another organization already holds"},
		{domain.ErrWorkloadEnrollmentRuleNameTaken, fiber.StatusConflict, "name is used by another workload enrolment rule"},
		{&domain.WorkloadEnrollmentRuleSourceError{Name: "x", StoredSource: "environment", Source: "admin"},
			fiber.StatusConflict, "name is used by another workload enrolment rule"},
		{errors.New("database error 57P01"), fiber.StatusInternalServerError, ServerErrorMessage},
	} {
		r := newRuleRoute(t)
		r.service.err = tc.err
		status, answer := r.do(http.MethodPost, ruleRoutePath, ruleRouteBody)
		assert.Equal(t, tc.status, status)
		assert.Contains(t, answer, tc.text)
		assert.NotContains(t, answer, "57P01")
		assert.Empty(t, *r.audit)
	}
}
