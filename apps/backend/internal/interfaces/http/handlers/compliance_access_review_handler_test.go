package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The access review tests run the handler over the real compliance service,
// so what they read is what the two routes serve. Each stub answers the one
// read the report makes and panics on any other.

type accessReviewUsers struct {
	domain.UserRepository
	users []*domain.User
}

func (r *accessReviewUsers) GetByOrganization(orgID uuid.UUID) ([]*domain.User, error) {
	return r.users, nil
}

type accessReviewAgents struct {
	domain.AgentRepository
}

func (r *accessReviewAgents) GetByOrganization(orgID uuid.UUID) ([]*domain.Agent, error) {
	return []*domain.Agent{}, nil
}

type accessReviewEvidence struct {
	domain.ComplianceEvidenceRepository
	orgID uuid.UUID
	rows  []*domain.ComplianceEvidence
}

func (r *accessReviewEvidence) GetByCheckName(orgID uuid.UUID, checkName string) ([]*domain.ComplianceEvidence, error) {
	if orgID != r.orgID || checkName != "admin_access_review" {
		return nil, nil
	}
	return r.rows, nil
}

// accessReviewRoutes are the two paths cmd/server registers for the report.
var accessReviewRoutes = []string{"/compliance/access-review", "/compliance/audit-log/access-review"}

// serveAccessReview answers both routes for a caller of orgID from a service
// over one user and the evidence rows given, and returns each route's fields
// as JSON text.
func serveAccessReview(t *testing.T, orgID uuid.UUID, rows []*domain.ComplianceEvidence) map[string]map[string]json.RawMessage {
	t.Helper()
	users := &accessReviewUsers{users: []*domain.User{{
		ID: uuid.New(), OrganizationID: orgID, Email: "admin@example.com", Name: "Admin",
		Role: domain.RoleAdmin, Status: domain.UserStatusActive,
	}}}
	svc := application.NewComplianceServiceFull(nil, &accessReviewAgents{}, users, nil,
		&accessReviewEvidence{orgID: orgID, rows: rows}, nil, nil)
	handler := NewComplianceHandlerWithInterfaces(svc, &MockAuditServiceImpl{})

	app := fiber.New()
	for _, route := range accessReviewRoutes {
		app.Get(route, func(c fiber.Ctx) error {
			c.Locals("organization_id", orgID)
			c.Locals("user_id", uuid.New())
			return handler.GetAccessReview(c)
		})
	}

	served := map[string]map[string]json.RawMessage{}
	for _, route := range accessReviewRoutes {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, route, nil))
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(body, &fields), string(body))
		served[route] = fields
	}
	return served
}

func TestComplianceHandler_GetAccessReview_BothDatesAreNullWithNoRecordedReview(t *testing.T) {
	for route, fields := range serveAccessReview(t, uuid.New(), nil) {
		for _, key := range []string{"lastReviewDate", "nextReviewDate"} {
			value, present := fields[key]
			require.True(t, present, "%s: %s is missing from the report", route, key)
			assert.Equal(t, "null", string(value), "%s: %s", route, key)
		}
		// The other fields are served as before.
		assert.Equal(t, "1", string(fields["totalUsers"]), route)
		assert.Equal(t, "0", string(fields["totalAgents"]), route)
		assert.Equal(t, "1", string(fields["usersWithAccess"]), route)
		assert.Contains(t, string(fields["users"]), "admin@example.com", route)
	}
}

func TestComplianceHandler_GetAccessReview_LastReviewDateIsTheRecordedOne(t *testing.T) {
	orgID := uuid.New()
	review := func(at time.Time) *domain.ComplianceEvidence {
		return &domain.ComplianceEvidence{
			ID: uuid.New(), OrganizationID: orgID, CheckName: "admin_access_review",
			EvidenceType: domain.EvidenceTypeAccessReview, CollectedAt: at,
		}
	}
	rows := []*domain.ComplianceEvidence{
		review(time.Date(2022, 5, 17, 10, 0, 0, 0, time.UTC)),
		review(time.Date(2021, 3, 4, 10, 0, 0, 0, time.UTC)),
	}

	for route, fields := range serveAccessReview(t, orgID, rows) {
		assert.Equal(t, `"2022-05-17"`, string(fields["lastReviewDate"]), route)
		assert.Equal(t, "null", string(fields["nextReviewDate"]), route)
	}
}

// Another organization's review is not this one's.
func TestComplianceHandler_GetAccessReview_AnotherOrganizationsReviewIsNotServed(t *testing.T) {
	otherOrg := uuid.New()
	rows := []*domain.ComplianceEvidence{{
		ID: uuid.New(), OrganizationID: otherOrg, CheckName: "admin_access_review",
		EvidenceType: domain.EvidenceTypeAccessReview, CollectedAt: time.Date(2022, 5, 17, 10, 0, 0, 0, time.UTC),
	}}
	callerOrg := uuid.New()
	users := &accessReviewUsers{}
	svc := application.NewComplianceServiceFull(nil, &accessReviewAgents{}, users, nil,
		&accessReviewEvidence{orgID: otherOrg, rows: rows}, nil, nil)
	handler := NewComplianceHandlerWithInterfaces(svc, &MockAuditServiceImpl{})

	app := fiber.New()
	app.Get("/compliance/access-review", func(c fiber.Ctx) error {
		c.Locals("organization_id", callerOrg)
		c.Locals("user_id", uuid.New())
		return handler.GetAccessReview(c)
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/compliance/access-review", nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var fields map[string]json.RawMessage
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&fields))
	assert.Equal(t, "null", string(fields["lastReviewDate"]))
	assert.Equal(t, "null", string(fields["nextReviewDate"]))
}
