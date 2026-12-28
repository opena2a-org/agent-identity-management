package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The access review tests run the handler over the real compliance service,
// and the service over the real read of the certification decisions, so what
// they read is what the two routes serve. Each stub answers the one read the
// report makes and panics on any other.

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

// accessReviewRecords returns the certification records on a sqlmock
// database: the read of the newest decision is answered for each organization
// given, in the order given, and the test fails if one is not asked.
func accessReviewRecords(t *testing.T, reads ...accessReviewRead) *application.CertificationRecords {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, mock.ExpectationsWereMet())
		_ = db.Close()
	})
	for _, read := range reads {
		var value interface{}
		if read.decidedAt != nil {
			value = *read.decidedAt
		}
		mock.ExpectQuery(`SELECT MAX\(d\.decided_at\)\s+FROM certification_decisions d\s+JOIN certification_campaigns c ON c\.id = d\.campaign_id\s+WHERE c\.organization_id = \$1 AND d\.decision IS NOT NULL`).
			WithArgs(read.orgID).
			WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(value))
	}
	return application.NewCertificationRecords(db)
}

// accessReviewRead is one read of an organization's newest decision and the
// time it answers; nil is an organization with no decision.
type accessReviewRead struct {
	orgID     uuid.UUID
	decidedAt *time.Time
}

// accessReviewRoutes are the two paths cmd/server registers for the report.
var accessReviewRoutes = []string{"/compliance/access-review", "/compliance/audit-log/access-review"}

// serveAccessReview answers both routes for a caller of orgID from a service
// over one user whose newest certification decision was recorded at decidedAt
// (nil: none), and returns each route's fields as JSON text.
func serveAccessReview(t *testing.T, orgID uuid.UUID, decidedAt *time.Time) map[string]map[string]json.RawMessage {
	t.Helper()
	users := &accessReviewUsers{users: []*domain.User{{
		ID: uuid.New(), OrganizationID: orgID, Email: "admin@example.com", Name: "Admin",
		Role: domain.RoleAdmin, Status: domain.UserStatusActive,
	}}}
	svc := application.NewComplianceServiceFull(nil, &accessReviewAgents{}, users, nil, nil, nil, nil)
	// One read for each route.
	svc.SetAccessReviewRecords(accessReviewRecords(t,
		accessReviewRead{orgID, decidedAt}, accessReviewRead{orgID, decidedAt}))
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
	decidedAt := time.Date(2022, 5, 17, 10, 0, 0, 0, time.UTC)

	for route, fields := range serveAccessReview(t, uuid.New(), &decidedAt) {
		assert.Equal(t, `"2022-05-17"`, string(fields["lastReviewDate"]), route)
		assert.Equal(t, "null", string(fields["nextReviewDate"]), route)
	}
}

// Another organization's review is not this one's: the read is made with the
// organization of the session and no other.
func TestComplianceHandler_GetAccessReview_AnotherOrganizationsReviewIsNotServed(t *testing.T) {
	callerOrg := uuid.New()
	svc := application.NewComplianceServiceFull(nil, &accessReviewAgents{}, &accessReviewUsers{}, nil, nil, nil, nil)
	svc.SetAccessReviewRecords(accessReviewRecords(t, accessReviewRead{callerOrg, nil}))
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
