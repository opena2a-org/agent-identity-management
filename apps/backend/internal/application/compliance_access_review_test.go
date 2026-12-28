package application

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The report's review date is read from the reviewers' decisions of the
// organization's certification campaigns. These tests run GetAccessReview over
// CertificationRecords on a sqlmock database, so the statement and the
// organization it is asked for are the real ones.

// latestDecisionQuery is the statement CertificationRecords runs.
const latestDecisionQuery = `SELECT MAX\(d\.decided_at\)\s+FROM certification_decisions d\s+JOIN certification_campaigns c ON c\.id = d\.campaign_id\s+WHERE c\.organization_id = \$1 AND d\.decision IS NOT NULL`

// certificationRecordsMock returns the records reader on a sqlmock database.
// The test fails if an expected statement is not run.
func certificationRecordsMock(t *testing.T) (*CertificationRecords, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, mock.ExpectationsWereMet())
		_ = db.Close()
	})
	return NewCertificationRecords(db), mock
}

// expectLatestDecision answers the read of orgID's newest decision with the
// time given, and with the NULL an organization with no decision gets when
// the time is nil.
func expectLatestDecision(mock sqlmock.Sqlmock, orgID uuid.UUID, decidedAt *time.Time) {
	var value interface{}
	if decidedAt != nil {
		value = *decidedAt
	}
	mock.ExpectQuery(latestDecisionQuery).WithArgs(orgID).
		WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(value))
}

// recordedDecisionTime records a reviewer's decision through the PAM service
// with its clock at decidedAt, in an active campaign of orgID, and returns the
// time the service stored with it.
func recordedDecisionTime(t *testing.T, orgID uuid.UUID, decidedAt time.Time) time.Time {
	t.Helper()
	svc, mock := newPAMServiceMock(t, decidedAt)
	campaign, agent := uuid.New(), uuid.New()
	reviewer := uuid.NewString()
	expectPAMCampaign(mock, campaign, orgID, "ALL", "", decidedAt.Add(-time.Hour), decidedAt.Add(time.Hour))
	var stored time.Time
	mock.ExpectQuery(`INSERT INTO certification_decisions`).
		WithArgs(sqlmock.AnyArg(), campaign, agent, "db.read", "CERTIFIED", reviewer, nil, storedTime{&stored}, orgID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.NewString()))

	require.NoError(t, svc.RecordCertificationDecision(context.Background(), orgID, &CertificationDecision{
		CampaignID: campaign, AgentID: agent, Capability: "db.read", Decision: "CERTIFIED", ReviewerID: reviewer,
	}))
	require.False(t, stored.IsZero(), "the decision was stored with no time")
	return stored
}

// storedTime keeps the time a statement was given.
type storedTime struct{ at *time.Time }

func (m storedTime) Match(v driver.Value) bool {
	at, ok := v.(time.Time)
	if ok {
		*m.at = at
	}
	return ok
}

// accessReviewEvidenceRepo is an evidence repository that keeps what Create
// is given and answers the read by check name from it.
type accessReviewEvidenceRepo struct {
	domain.ComplianceEvidenceRepository
	rows []*domain.ComplianceEvidence
}

func (r *accessReviewEvidenceRepo) Create(e *domain.ComplianceEvidence) error {
	r.rows = append(r.rows, e)
	return nil
}

func (r *accessReviewEvidenceRepo) GetByCheckName(orgID uuid.UUID, checkName string) ([]*domain.ComplianceEvidence, error) {
	return r.rows, nil
}

// accessReviewService is a compliance service over two users and one agent of
// orgID that reads its review date from the records given. Nil records is a
// service built without them.
func accessReviewService(orgID uuid.UUID, records AccessReviewRecords, evidence domain.ComplianceEvidenceRepository) *ComplianceService {
	users := new(SharedMockUserRepository)
	users.On("GetByOrganization", orgID).Return([]*domain.User{
		{ID: uuid.New(), OrganizationID: orgID, Email: "a@example.com", Name: "A", Role: domain.RoleAdmin, Status: domain.UserStatusActive},
		{ID: uuid.New(), OrganizationID: orgID, Email: "b@example.com", Name: "B", Role: domain.RoleMember, Status: domain.UserStatusActive},
	}, nil)
	agents := new(SharedMockAgentRepository)
	agents.On("GetByOrganization", orgID).Return([]*domain.Agent{{ID: uuid.New(), OrganizationID: orgID}}, nil)
	s := NewComplianceServiceFull(nil, agents, users, nil, evidence, nil, nil)
	if records != nil {
		s.SetAccessReviewRecords(records)
	}
	return s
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
	cases := []struct {
		name    string
		records func(t *testing.T) AccessReviewRecords
	}{
		{"a service with no review records", func(t *testing.T) AccessReviewRecords { return nil }},
		{"an organization with no decision in any campaign", func(t *testing.T) AccessReviewRecords {
			records, mock := certificationRecordsMock(t)
			expectLatestDecision(mock, orgID, nil)
			return records
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := servedAccessReview(t, accessReviewService(orgID, tc.records(t), nil), orgID)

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

// The date is the UTC date of the newest reviewer's decision the organization's
// campaigns hold, whatever today's date is.
func TestGetAccessReview_LastReviewDateIsTheNewestRecordedDecision(t *testing.T) {
	orgID := uuid.New()
	newYork := time.FixedZone("UTC-5", -5*60*60)
	cases := []struct {
		name      string
		decidedAt time.Time
		want      string
	}{
		{"a decision years before today", time.Date(2021, 3, 4, 12, 0, 0, 0, time.UTC), "2021-03-04"},
		{"the date is the UTC one", time.Date(2024, 2, 29, 23, 30, 0, 0, newYork), "2024-03-01"},
		// A date no reading of today's clock gives, a day or a month either way.
		{"a decision stamped after today", time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC), "2099-12-31"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored := recordedDecisionTime(t, orgID, tc.decidedAt)
			records, mock := certificationRecordsMock(t)
			expectLatestDecision(mock, orgID, &stored)
			expectLatestDecision(mock, orgID, &stored)
			s := accessReviewService(orgID, records, nil)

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

// A failed read is an error: null says no review is recorded, which a failed
// read does not tell.
func TestGetAccessReview_ReturnsTheErrorOfAFailedRecordsRead(t *testing.T) {
	orgID := uuid.New()
	readErr := errors.New("connection refused")
	records, mock := certificationRecordsMock(t)
	mock.ExpectQuery(latestDecisionQuery).WithArgs(orgID).WillReturnError(readErr)
	s := accessReviewService(orgID, records, nil)

	review, err := s.GetAccessReview(context.Background(), orgID)

	assert.Nil(t, review)
	assert.ErrorIs(t, err, readErr)
}

// Collecting evidence for the admin_access_review check stores a list of the
// organization's admins, made on one request with no reviewer's decision in
// it. It is not a review, and the report gives no date for it.
func TestGetAccessReview_CollectedAdminListIsNotAReview(t *testing.T) {
	orgID := uuid.New()
	evidence := &accessReviewEvidenceRepo{}
	records, mock := certificationRecordsMock(t)
	expectLatestDecision(mock, orgID, nil)
	s := accessReviewService(orgID, records, evidence)

	stored, err := s.CollectEvidence(context.Background(), orgID, domain.FrameworkAIM, "admin_access_review", uuid.New())
	require.NoError(t, err)
	require.Equal(t, domain.EvidenceTypeAccessReview, stored.EvidenceType)
	require.Len(t, evidence.rows, 1)

	fields := servedAccessReview(t, s, orgID)
	assert.Equal(t, "null", string(fields["lastReviewDate"]))
	assert.Equal(t, "null", string(fields["nextReviewDate"]))
}

// With both kinds of record, the date is the decision's and not the day the
// admin list was collected.
func TestGetAccessReview_DateIsTheDecisionsWhenAnAdminListWasCollectedLater(t *testing.T) {
	orgID := uuid.New()
	decided := recordedDecisionTime(t, orgID, time.Date(2022, 5, 17, 10, 0, 0, 0, time.UTC))
	evidence := &accessReviewEvidenceRepo{}
	records, mock := certificationRecordsMock(t)
	expectLatestDecision(mock, orgID, &decided)
	s := accessReviewService(orgID, records, evidence)

	_, err := s.CollectEvidence(context.Background(), orgID, domain.FrameworkAIM, "admin_access_review", uuid.New())
	require.NoError(t, err)

	fields := servedAccessReview(t, s, orgID)
	assert.Equal(t, `"2022-05-17"`, string(fields["lastReviewDate"]))
	assert.Equal(t, "null", string(fields["nextReviewDate"]))
}

// The read answers the newest decision of one organization: the statement
// takes the latest time over the decisions of that organization's campaigns.
func TestCertificationRecords_LatestDecisionOfTheOrganizationAsked(t *testing.T) {
	orgID := uuid.New()
	decided := time.Date(2023, 6, 1, 8, 0, 0, 0, time.UTC)

	records, mock := certificationRecordsMock(t)
	expectLatestDecision(mock, orgID, &decided)
	got, err := records.LatestCertificationDecisionAt(context.Background(), orgID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, decided.Equal(*got))

	records, mock = certificationRecordsMock(t)
	expectLatestDecision(mock, orgID, nil)
	got, err = records.LatestCertificationDecisionAt(context.Background(), orgID)
	require.NoError(t, err)
	assert.Nil(t, got)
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

	// The read of the records, in the file that keeps them, reads none either.
	records, err := parser.ParseFile(fset, "pam_service.go", nil, 0)
	require.NoError(t, err)
	var read *ast.FuncDecl
	for _, decl := range records.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "LatestCertificationDecisionAt" {
			read = fn
		}
	}
	require.NotNil(t, read, "pam_service.go has no LatestCertificationDecisionAt")
	ast.Inspect(read.Body, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, isIdent := sel.X.(*ast.Ident); isIdent && pkg.Name == "time" && clockReads[sel.Sel.Name] {
			t.Errorf("LatestCertificationDecisionAt reads the clock with time.%s at %s", sel.Sel.Name, fset.Position(sel.Pos()))
		}
		if sel.Sel.Name == "now" {
			t.Errorf("LatestCertificationDecisionAt reads a clock at %s", fset.Position(sel.Pos()))
		}
		return true
	})
}
