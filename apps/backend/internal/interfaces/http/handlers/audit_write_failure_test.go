package handlers

// A handler writes its audit row and its verification event after the act they
// describe. When that write fails the act stands and so does the answer, and
// the server log says that the row is missing.

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureServerLog collects what the server log receives until the test ends.
func captureServerLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	before := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(before) })
	return &logged
}

// recordWriteMethods are the service methods that write a row about an act and
// return the error of that write.
var recordWriteMethods = map[string]bool{
	"LogAction":            true,
	"LogAgentAction":       true,
	"LogVerificationEvent": true,
}

// discardedRecordWrites counts the calls of recordWriteMethods in file and
// returns the position of each one that stands as a statement of its own, after
// go and defer included: nothing reads the error it returns.
func discardedRecordWrites(file *ast.File) (calls int, discarded []token.Pos) {
	isRecordWrite := func(expr ast.Expr) bool {
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		return ok && recordWriteMethods[sel.Sel.Name]
	}
	ast.Inspect(file, func(n ast.Node) bool {
		var statement ast.Expr
		switch s := n.(type) {
		case *ast.CallExpr:
			if isRecordWrite(s) {
				calls++
			}
		case *ast.ExprStmt:
			statement = s.X
		case *ast.GoStmt:
			statement = s.Call
		case *ast.DeferStmt:
			statement = s.Call
		}
		if statement != nil && isRecordWrite(statement) {
			discarded = append(discarded, statement.Pos())
		}
		return true
	})
	return calls, discarded
}

func TestHandlersReadTheErrorOfEveryRecordWrite(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	require.NoError(t, err)

	fset := token.NewFileSet()
	total := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		require.NoError(t, err)
		calls, discarded := discardedRecordWrites(file)
		total += calls
		for _, pos := range discarded {
			t.Errorf("%s: the error of this write is discarded; log it (logAuditFailure for an audit row)", fset.Position(pos))
		}
	}
	require.NotZero(t, total, "no record writes found; the scan is not reading the handler files")
}

func TestDiscardedRecordWritesFindsEachStatementForm(t *testing.T) {
	const probe = `package handlers

func (h *H) probe(c fiber.Ctx) {
	h.auditService.LogAction(c)
	h.getAuditService().LogAgentAction(c)
	go h.events.LogVerificationEvent(c)
	defer h.auditService.LogAction(c)
	if err := h.auditService.LogAction(c); err != nil {
		logAuditFailure(c, err)
	}
	h.auditService.GetAuditLogs(c)
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "probe.go", probe, 0)
	require.NoError(t, err)

	calls, discarded := discardedRecordWrites(file)
	lines := make([]int, 0, len(discarded))
	for _, pos := range discarded {
		lines = append(lines, fset.Position(pos).Line)
	}
	assert.Equal(t, 5, calls)
	assert.Equal(t, []int{4, 5, 6, 7}, lines)
}

func TestDeleteAgentLogsAnAuditRowThatWasNotWritten(t *testing.T) {
	logged := captureServerLog(t)
	orgID, userID, agentID := uuid.New(), uuid.New(), uuid.New()
	planted := "planted-" + uuid.NewString()
	handler := NewAgentHandlerWithInterfaces(
		&MockAgentServiceImpl{
			GetAgentFunc: func(context.Context, uuid.UUID) (*domain.Agent, error) {
				return &domain.Agent{ID: agentID, OrganizationID: orgID}, nil
			},
			DeleteAgentFunc: func(context.Context, uuid.UUID) error { return nil },
		},
		&MockMCPServiceImpl{},
		&MockAuditServiceImpl{
			LogActionFunc: func(context.Context, uuid.UUID, uuid.UUID, domain.AuditAction, string, uuid.UUID, string, string, map[string]interface{}) error {
				return errors.New(planted)
			},
		},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		&MockOrganizationRepository{},
		&MockMCPAttestationServiceImpl{},
	)
	app := createTestAppWithAuth(handler, orgID, userID)
	app.Delete("/api/v1/agents/:id", handler.DeleteAgent)
	path := "/api/v1/agents/" + agentID.String()

	resp, err := app.Test(httptest.NewRequest("DELETE", path, nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode, "the agent is deleted, so the answer does not change")
	assert.Contains(t, logged.String(), "audit row for DELETE "+path+" not written: "+planted)
}

func TestVerifyCapabilityLogsAVerificationEventThatWasNotWritten(t *testing.T) {
	logged := captureServerLog(t)
	orgID, userID, agentID := uuid.New(), uuid.New(), uuid.New()
	planted := "planted-" + uuid.NewString()
	handler := NewAgentHandlerWithInterfaces(
		&MockAgentServiceImpl{
			GetAgentFunc: func(context.Context, uuid.UUID) (*domain.Agent, error) {
				return &domain.Agent{ID: agentID, OrganizationID: orgID}, nil
			},
			VerifyCapabilityFunc: func(context.Context, uuid.UUID, string, string, map[string]interface{}, string) (bool, string, uuid.UUID, error) {
				return true, "granted", uuid.New(), nil
			},
		},
		&MockMCPServiceImpl{},
		&MockAuditServiceImpl{},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{
			LogVerificationEventFunc: func(context.Context, domain.VerificationEventSource, uuid.UUID, uuid.UUID, domain.VerificationProtocol, domain.VerificationType, domain.VerificationEventStatus, int, domain.InitiatorType, *uuid.UUID, map[string]interface{}) (*domain.VerificationEvent, error) {
				return nil, errors.New(planted)
			},
		},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		&MockOrganizationRepository{},
		&MockMCPAttestationServiceImpl{},
	)
	app := createTestAppWithAuth(handler, orgID, userID)
	app.Post("/agents/:id/verify-capability", handler.VerifyCapability)

	req := httptest.NewRequest("POST", "/agents/"+agentID.String()+"/verify-capability",
		strings.NewReader(`{"capability":"file:read","resource":"/tmp/a"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode, "the decision stands, so the answer does not change")
	assert.Contains(t, logged.String(), "agent "+agentID.String()+": the capability verification event was not written: "+planted)
}

func TestGetAgentActivityLogsACountQueryThatFailed(t *testing.T) {
	logged := captureServerLog(t)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	planted := "planted-" + uuid.NewString()
	mock.ExpectQuery(`WITH unified_activities AS`).WillReturnRows(sqlmock.NewRows(
		[]string{"id", "agent_id", "agent_name", "action", "status", "timestamp", "details", "trust_score"}))
	mock.ExpectQuery(`SELECT COUNT`).WillReturnError(errors.New(planted))

	handler := &AnalyticsHandler{db: db}
	app := fiber.New()
	app.Get("/analytics/agents", func(c fiber.Ctx) error {
		c.Locals("organization_id", uuid.New())
		return handler.GetAgentActivity(c)
	})
	status, body := decodeErrorBody(t, app, "GET", "/analytics/agents")

	assert.Equal(t, fiber.StatusOK, status)
	assert.NotContains(t, body, "error")
	assert.Contains(t, logged.String(), "agent activity count query failed")
	assert.Contains(t, logged.String(), planted)
	require.NoError(t, mock.ExpectationsWereMet())
}
