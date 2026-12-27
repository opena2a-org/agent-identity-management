package application

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessReviewEvidenceRepo is an evidence repository that answers the read by
// check name from the rows it holds, and records what it was asked.
type accessReviewEvidenceRepo struct {
	domain.ComplianceEvidenceRepository
	rows       []*domain.ComplianceEvidence
	readErr    error
	askedOrg   []uuid.UUID
	askedCheck []string
}

func (r *accessReviewEvidenceRepo) GetByCheckName(orgID uuid.UUID, checkName string) ([]*domain.ComplianceEvidence, error) {
	r.askedOrg = append(r.askedOrg, orgID)
	r.askedCheck = append(r.askedCheck, checkName)
	if r.readErr != nil {
		return nil, r.readErr
	}
	return r.rows, nil
}

// collectedAccessReview is a stored access review collected at the instant.
func collectedAccessReview(orgID uuid.UUID, collectedAt time.Time) *domain.ComplianceEvidence {
	return &domain.ComplianceEvidence{
		ID:             uuid.New(),
		OrganizationID: orgID,
		Framework:      domain.FrameworkAIM,
		CheckName:      "admin_access_review",
		EvidenceType:   domain.EvidenceTypeAccessReview,
		Title:          "Admin Access Review Report",
		CollectedAt:    collectedAt,
		IsAutomatic:    true,
		CreatedAt:      collectedAt,
	}
}

// accessReviewService is a compliance service over two users and one agent of
// orgID, with the evidence repository given. A nil evidence is a service built
// without one.
func accessReviewService(orgID uuid.UUID, evidence domain.ComplianceEvidenceRepository) *ComplianceService {
	users := new(SharedMockUserRepository)
	users.On("GetByOrganization", orgID).Return([]*domain.User{
		{ID: uuid.New(), OrganizationID: orgID, Email: "a@example.com", Name: "A", Role: domain.RoleAdmin, Status: domain.UserStatusActive},
		{ID: uuid.New(), OrganizationID: orgID, Email: "b@example.com", Name: "B", Role: domain.RoleMember, Status: domain.UserStatusActive},
	}, nil)
	agents := new(SharedMockAgentRepository)
	agents.On("GetByOrganization", orgID).Return([]*domain.Agent{{ID: uuid.New(), OrganizationID: orgID}}, nil)
	if evidence == nil {
		return NewComplianceService(nil, agents, users, nil)
	}
	return NewComplianceServiceFull(nil, agents, users, nil, evidence, nil, nil)
}

// servedAccessReview returns the report as a client reads it: each field's
// JSON text by its name.
func servedAccessReview(t *testing.T, s *ComplianceService, orgID uuid.UUID) map[string]json.RawMessage {
	t.Helper()
	review, err := s.GetAccessReview(context.Background(), orgID)
	require.NoError(t, err)
	body, err := json.Marshal(review)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &fields))
	return fields
}

func TestGetAccessReview_BothDatesAreNullWithNoRecordedReview(t *testing.T) {
	orgID := uuid.New()
	notAReview := collectedAccessReview(orgID, time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC))
	notAReview.EvidenceType = domain.EvidenceTypeSystemCheck

	cases := []struct {
		name     string
		evidence domain.ComplianceEvidenceRepository
	}{
		{"a service with no evidence repository", nil},
		{"an organization with no evidence", &accessReviewEvidenceRepo{}},
		{"evidence under the check that is not an access review", &accessReviewEvidenceRepo{rows: []*domain.ComplianceEvidence{notAReview}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := servedAccessReview(t, accessReviewService(orgID, tc.evidence), orgID)

			for _, key := range []string{"lastReviewDate", "nextReviewDate"} {
				value, present := fields[key]
				require.True(t, present, "%s is missing from the report", key)
				assert.Equal(t, "null", string(value), key)
			}
			// The other fields are as they were.
			assert.Equal(t, "2", string(fields["totalUsers"]))
			assert.Equal(t, "1", string(fields["totalAgents"]))
			assert.Equal(t, "2", string(fields["usersWithAccess"]))
			var users []map[string]interface{}
			require.NoError(t, json.Unmarshal(fields["users"], &users))
			assert.Len(t, users, 2)
			assert.Len(t, fields, 6)
		})
	}
}

func TestGetAccessReview_LastReviewDateIsTheNewestCollectedReview(t *testing.T) {
	orgID := uuid.New()
	newYork := time.FixedZone("UTC-5", -5*60*60)
	cases := []struct {
		name        string
		collectedAt []time.Time
		want        string
	}{
		{
			name:        "one review, years before today",
			collectedAt: []time.Time{time.Date(2021, 3, 4, 12, 0, 0, 0, time.UTC)},
			want:        "2021-03-04",
		},
		{
			name: "the newest of three, whatever order they are read in",
			collectedAt: []time.Time{
				time.Date(2023, 6, 1, 8, 0, 0, 0, time.UTC),
				time.Date(2024, 11, 20, 8, 0, 0, 0, time.UTC),
				time.Date(2022, 1, 9, 8, 0, 0, 0, time.UTC),
			},
			want: "2024-11-20",
		},
		{
			name:        "the date is the UTC one",
			collectedAt: []time.Time{time.Date(2024, 2, 29, 23, 30, 0, 0, newYork)},
			want:        "2024-03-01",
		},
		{
			// A date no reading of today's clock gives, a day or a month either way.
			name:        "a review stamped after today",
			collectedAt: []time.Time{time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)},
			want:        "2099-12-31",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &accessReviewEvidenceRepo{}
			for _, at := range tc.collectedAt {
				repo.rows = append(repo.rows, collectedAccessReview(orgID, at))
			}
			s := accessReviewService(orgID, repo)

			fields := servedAccessReview(t, s, orgID)
			assert.Equal(t, `"`+tc.want+`"`, string(fields["lastReviewDate"]))
			// No review interval is configured, so no record gives a next date.
			assert.Equal(t, "null", string(fields["nextReviewDate"]))

			again := servedAccessReview(t, s, orgID)
			assert.Equal(t, string(fields["lastReviewDate"]), string(again["lastReviewDate"]))
			assert.Equal(t, "null", string(again["nextReviewDate"]))
		})
	}
}

func TestGetAccessReview_ReadsTheAccessReviewEvidenceOfTheOrganizationAsked(t *testing.T) {
	orgID := uuid.New()
	repo := &accessReviewEvidenceRepo{}

	servedAccessReview(t, accessReviewService(orgID, repo), orgID)

	assert.Equal(t, []uuid.UUID{orgID}, repo.askedOrg)
	assert.Equal(t, []string{"admin_access_review"}, repo.askedCheck)
}

// A failed evidence read is an error: null says no review is recorded, which a
// failed read does not tell.
func TestGetAccessReview_ReturnsTheErrorOfAFailedEvidenceRead(t *testing.T) {
	orgID := uuid.New()
	readErr := errors.New("connection refused")
	s := accessReviewService(orgID, &accessReviewEvidenceRepo{readErr: readErr})

	review, err := s.GetAccessReview(context.Background(), orgID)

	assert.Nil(t, review)
	assert.ErrorIs(t, err, readErr)
}

// What CollectEvidence stores for the check is what the report reads back.
func TestGetAccessReview_ReadsBackTheReviewCollectEvidenceStores(t *testing.T) {
	orgID := uuid.New()
	repo := &collectingAccessReviewRepo{}
	s := accessReviewService(orgID, repo)

	stored, err := s.CollectEvidence(context.Background(), orgID, domain.FrameworkAIM, "admin_access_review", uuid.New())
	require.NoError(t, err)
	require.Equal(t, domain.EvidenceTypeAccessReview, stored.EvidenceType)

	fields := servedAccessReview(t, s, orgID)
	assert.Equal(t, `"`+stored.CollectedAt.UTC().Format("2006-01-02")+`"`, string(fields["lastReviewDate"]))
	assert.Equal(t, "null", string(fields["nextReviewDate"]))
}

// collectingAccessReviewRepo keeps what Create is given and reads it back by
// check name.
type collectingAccessReviewRepo struct {
	accessReviewEvidenceRepo
}

func (r *collectingAccessReviewRepo) Create(e *domain.ComplianceEvidence) error {
	r.rows = append(r.rows, e)
	return nil
}

// Neither date can come from the current time: GetAccessReview, and every
// function of its file it reaches, reads no clock. The check is on the source,
// because a date made from today's would pass any test that runs today.
func TestGetAccessReview_ReadsNoClock(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "compliance_service.go", nil, 0)
	require.NoError(t, err)

	bodies := map[string]*ast.BlockStmt{}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			bodies[fn.Name.Name] = fn.Body
		}
	}
	require.Contains(t, bodies, "GetAccessReview")

	clockReads := map[string]bool{"Now": true, "Since": true, "Until": true}
	seen := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		ast.Inspect(bodies[name], func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.SelectorExpr:
				pkg, isIdent := node.X.(*ast.Ident)
				if !isIdent {
					return true
				}
				if pkg.Name == "time" && clockReads[node.Sel.Name] {
					t.Errorf("%s reads the clock with time.%s at %s", name, node.Sel.Name, fset.Position(node.Pos()))
				}
				// A method of the service called on its receiver.
				if _, ok := bodies[node.Sel.Name]; ok && pkg.Name == "s" {
					visit(node.Sel.Name)
				}
			case *ast.CallExpr:
				if callee, ok := node.Fun.(*ast.Ident); ok {
					if _, ok := bodies[callee.Name]; ok {
						visit(callee.Name)
					}
				}
			}
			return true
		})
	}
	visit("GetAccessReview")

	assert.True(t, seen["lastAccessReviewDate"], "the walk did not reach the function that reads the review date")
}
