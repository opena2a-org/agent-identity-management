package main

// The extension list and its first point, readiness: a named check of an
// extension is shown in the body of GET /health/ready and is never required.
//
// No test here writes to the package's list: each hands its own to
// checkExtensions and readinessChecks. No probe is left running when a test
// ends: the one that does not answer waits on a channel the test closes.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/types"
	"log"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/health"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/sample"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// namedExtension is an extension that takes part in no point.
type namedExtension string

func (e namedExtension) Name() string { return string(e) }

// checkingExtension is an extension with readiness checks. asked counts the
// calls of ReadinessChecks.
type checkingExtension struct {
	name   string
	checks []health.Check
	asked  int
}

func (e *checkingExtension) Name() string { return e.name }

func (e *checkingExtension) ReadinessChecks() []health.Check {
	e.asked++
	return e.checks
}

func probeOK(context.Context) error { return nil }

// checksOf is the readiness checks of list, which must keep the rules.
func checksOf(t *testing.T, list ...extension) []extensionCheck {
	t.Helper()
	require.NoError(t, checkExtensions(list))
	checks, err := readinessChecks(list)
	require.NoError(t, err)
	return checks
}

// extensionsApp serves the readiness route built with checks; the fixed
// checks are an ok database and nothing else configured.
func extensionsApp(checks []extensionCheck, checkDB func(context.Context) error) *fiber.App {
	app := fiber.New()
	app.Get("/health/ready", newHealthReadyHandlerWith(checks, checkDB, nil, nil))
	return app
}

func dependenciesOf(t *testing.T, body []byte) map[string]any {
	t.Helper()
	deps, ok := aim07TopLevel(t, body)["dependencies"].(map[string]any)
	require.True(t, ok, "dependencies must be an object: %s", body)
	return deps
}

// withoutClock decodes a readiness body and drops what differs from one
// request to the next: checkedAt and each dependency's latencyMs.
func withoutClock(t *testing.T, body []byte) map[string]any {
	t.Helper()
	m := aim07TopLevel(t, body)
	delete(m, "checkedAt")
	deps, ok := m["dependencies"].(map[string]any)
	require.True(t, ok)
	for _, entry := range deps {
		delete(entry.(map[string]any), "latencyMs")
	}
	return m
}

// lineLog collects the lines a check logs.
type lineLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *lineLog) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *lineLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// With the sample the body holds its dependency, ok and not required, keeps
// the contract, and ready, degraded and the status are what they are without
// it.
func TestReadinessBodyHoldsTheSampleCheck(t *testing.T) {
	schema := aim07LoadSchema(t)
	checks := checksOf(t, sample.New())
	require.Len(t, checks, 1)

	for _, cell := range []struct {
		name       string
		checkDB    func(context.Context) error
		wantStatus int
		wantReady  bool
	}{
		{"database ok", aim07CheckOK, http.StatusOK, true},
		{"database unavailable", func(context.Context) error { return errors.New("ping failed") }, http.StatusServiceUnavailable, false},
	} {
		t.Run(cell.name, func(t *testing.T) {
			status, header, body := aim07Get(t, extensionsApp(checks, cell.checkDB))
			t.Logf("readiness body with the sample: %s", body)
			aim07Validate(t, schema, body)
			assert.Equal(t, "no-store", header.Get("Cache-Control"))

			sampleStatus, sampleRequired := aim07DepStatus(t, body, "sample")
			assert.Equal(t, "ok", sampleStatus)
			assert.False(t, sampleRequired, "a check of an extension is never required")
			entry := dependenciesOf(t, body)["sample"].(map[string]any)
			assert.Contains(t, entry, "latencyMs")
			assert.NotContains(t, entry, "reason")

			baseStatus, _, baseBody := aim07Get(t, aim07App(cell.checkDB, nil))
			assert.Equal(t, cell.wantStatus, status)
			assert.Equal(t, baseStatus, status, "the status is the one without the sample")
			with, without := withoutClock(t, body), withoutClock(t, baseBody)
			assert.Equal(t, cell.wantReady, with["ready"])
			assert.Equal(t, false, with["degraded"])

			deps := with["dependencies"].(map[string]any)
			assert.Len(t, deps, 5, "the four of the server and the sample's")
			delete(deps, "sample")
			assert.Equal(t, without, with, "apart from the sample's entry the body is the one without it")
		})
	}
}

// A check of an extension that fails, does not answer or panics sets degraded
// and nothing else: ready stays true and the status 200, the reason is one of
// the two fixed ones, and no text of the extension is in the body.
func TestReadinessCheckOfAnExtensionIsNeverRequired(t *testing.T) {
	schema := aim07LoadSchema(t)
	const secret = "dial tcp extension.internal:9000: connection refused"

	requireDegradedOnly := func(t *testing.T, checks []extensionCheck, name, wantReason string) {
		t.Helper()
		status, _, body := aim07Get(t, extensionsApp(checks, aim07CheckOK))
		require.Equal(t, http.StatusOK, status, "a check of an extension cannot change the status")
		aim07Validate(t, schema, body)

		m := aim07TopLevel(t, body)
		assert.Equal(t, true, m["ready"], "a check of an extension cannot change ready")
		assert.Equal(t, true, m["degraded"])
		entry, ok := dependenciesOf(t, body)[name].(map[string]any)
		require.True(t, ok, "dependency %q missing: %s", name, body)
		assert.Equal(t, "unavailable", entry["status"])
		assert.Equal(t, false, entry["required"])
		assert.Equal(t, wantReason, entry["reason"])
		assert.Contains(t, []string{reasonCheckFailed, reasonCheckTimedOut}, entry["reason"])
		for _, text := range []string{"extension.internal", "9000", "connection refused", "panicked"} {
			assert.NotContains(t, string(body), text, "no text of the probe's error is in the body")
		}
		dbStatus, dbRequired := aim07DepStatus(t, body, "database")
		assert.Equal(t, "ok", dbStatus)
		assert.True(t, dbRequired)
	}

	t.Run("the probe fails", func(t *testing.T) {
		logged := &lineLog{}
		checks := checksOf(t, &checkingExtension{name: "failing", checks: []health.Check{
			{Name: "upstream", Probe: func(context.Context) error { return errors.New(secret) }},
		}})
		checks[0].logf = logged.logf
		requireDegradedOnly(t, checks, "upstream", reasonCheckFailed)

		lines := logged.all()
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], `extension "failing"`)
		assert.Contains(t, lines[0], `check "upstream"`)
		assert.Contains(t, lines[0], secret, "the probe's error goes to the log")
	})

	t.Run("the probe never returns", func(t *testing.T) {
		release := make(chan struct{})
		returned := make(chan struct{})
		logged := &lineLog{}
		checks := checksOf(t, &checkingExtension{name: "silent", checks: []health.Check{
			{Name: "upstream", Probe: func(context.Context) error {
				defer close(returned)
				<-release // ignores its context
				return errors.New(secret)
			}},
		}})
		// The bound of two seconds is the same code with a longer wait.
		checks[0].timeout = 20 * time.Millisecond
		checks[0].logf = logged.logf
		t.Cleanup(func() {
			close(release)
			<-returned
		})
		requireDegradedOnly(t, checks, "upstream", reasonCheckTimedOut)

		lines := logged.all()
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], `extension "silent"`)
		assert.NotContains(t, lines[0], secret, "the probe had not answered, so its error is not known")
	})

	t.Run("the probe panics", func(t *testing.T) {
		logged := &lineLog{}
		checks := checksOf(t, &checkingExtension{name: "panicking", checks: []health.Check{
			{Name: "upstream", Probe: func(context.Context) error { panic(secret) }},
		}})
		checks[0].logf = logged.logf
		requireDegradedOnly(t, checks, "upstream", reasonCheckFailed)

		lines := logged.all()
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], "panicked")
	})

	t.Run("one failed check leaves the others ok", func(t *testing.T) {
		logged := &lineLog{}
		checks := checksOf(t,
			&checkingExtension{name: "failing", checks: []health.Check{
				{Name: "upstream", Probe: func(context.Context) error { return errors.New(secret) }},
			}},
			sample.New(),
		)
		checks[0].logf = logged.logf
		requireDegradedOnly(t, checks, "upstream", reasonCheckFailed)

		_, _, body := aim07Get(t, extensionsApp(checks, aim07CheckOK))
		sampleStatus, _ := aim07DepStatus(t, body, "sample")
		assert.Equal(t, "ok", sampleStatus)
	})
}

// The route is polled, so a failed check is logged when it first fails and
// once when it is ok again, not at every request.
func TestReadinessCheckOfAnExtensionIsLoggedWhenItChanges(t *testing.T) {
	var mu sync.Mutex
	var failure error
	set := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		failure = err
	}
	logged := &lineLog{}
	checks := checksOf(t, &checkingExtension{name: "flapping", checks: []health.Check{
		{Name: "upstream", Probe: func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			return failure
		}},
	}})
	checks[0].logf = logged.logf
	app := extensionsApp(checks, aim07CheckOK)
	get := func() { aim07Get(t, app) }

	get()
	assert.Empty(t, logged.all(), "a check that is ok logs nothing")

	set(errors.New("first failure"))
	get()
	get()
	set(nil)
	get()
	get()
	set(errors.New("second failure"))
	get()

	lines := logged.all()
	require.Len(t, lines, 3, "one line a change: %q", lines)
	assert.Contains(t, lines[0], "first failure")
	assert.Contains(t, lines[1], "ok again")
	assert.Contains(t, lines[2], "second failure")
	for _, line := range lines {
		assert.Contains(t, line, `extension "flapping"`)
		assert.Contains(t, line, `check "upstream"`)
	}
}

// With no extension the dependencies are the four the server has, and the
// body of the second constructor with no check is the body of the first, the
// time and the latencies left out.
func TestReadinessBodyWithNoExtensionIsTheOneBefore(t *testing.T) {
	schema := aim07LoadSchema(t)
	none := checksOf(t)
	require.Empty(t, none)

	failed := func(context.Context) error { return errors.New("ping failed") }
	listOK := func() (bool, string) { return true, "" }
	listStale := func() (bool, string) { return false, "stale" }

	for _, cell := range []struct {
		name            string
		checkDB         func(context.Context) error
		checkRedis      func(context.Context) error
		checkRevocation func() (bool, string)
		checkIssuerList []func() (bool, string)
	}{
		{name: "database ok, nothing else configured", checkDB: aim07CheckOK},
		{name: "database unavailable", checkDB: failed},
		{name: "every dependency configured and ok", checkDB: aim07CheckOK, checkRedis: aim07CheckOK,
			checkRevocation: listOK, checkIssuerList: []func() (bool, string){listOK}},
		{name: "redis unavailable and a stale list", checkDB: aim07CheckOK, checkRedis: failed,
			checkRevocation: listStale, checkIssuerList: []func() (bool, string){listStale}},
	} {
		t.Run(cell.name, func(t *testing.T) {
			before := fiber.New()
			before.Get("/health/ready", newHealthReadyHandler(cell.checkDB, cell.checkRedis, cell.checkRevocation, cell.checkIssuerList...))
			after := fiber.New()
			after.Get("/health/ready", newHealthReadyHandlerWith(none, cell.checkDB, cell.checkRedis, cell.checkRevocation, cell.checkIssuerList...))
			viaList := fiber.New()
			viaList.Get("/health/ready", healthReadyExtensionChecks(none).newHealthReadyHandler(cell.checkDB, cell.checkRedis, cell.checkRevocation, cell.checkIssuerList...))

			beforeStatus, beforeHeader, beforeBody := aim07Get(t, before)
			for name, app := range map[string]*fiber.App{"the second constructor": after, "the call main makes": viaList} {
				status, header, body := aim07Get(t, app)
				aim07Validate(t, schema, body)
				assert.Equal(t, beforeStatus, status, name)
				assert.Equal(t, beforeHeader.Get("Cache-Control"), header.Get("Cache-Control"), name)
				assert.Equal(t, withoutClock(t, beforeBody), withoutClock(t, body), name)

				deps := dependenciesOf(t, body)
				names := make([]string, 0, len(deps))
				for dep := range deps {
					names = append(names, dep)
				}
				assert.ElementsMatch(t, []string{"database", "redis", "revocationState", "issuerRevocationList"}, names, name)

				// The keys of each entry too: latencyMs is there or not as before.
				var beforeKeys, keys map[string]any
				require.NoError(t, json.Unmarshal(beforeBody, &beforeKeys))
				require.NoError(t, json.Unmarshal(body, &keys))
				for dep, entry := range keys["dependencies"].(map[string]any) {
					_, timedBefore := beforeKeys["dependencies"].(map[string]any)[dep].(map[string]any)["latencyMs"]
					_, timed := entry.(map[string]any)["latencyMs"]
					assert.Equal(t, timedBefore, timed, "%s: latencyMs of %s", name, dep)
				}
			}
		})
	}
}

// The list of this repository is empty, and an empty list keeps the rules and
// has no check.
func TestExtensionListOfThisRepositoryIsEmpty(t *testing.T) {
	assert.Empty(t, extensions)
	require.NoError(t, checkExtensions(extensions))
	checks, err := readinessChecks(extensions)
	require.NoError(t, err)
	assert.Empty(t, checks)
}

// checkExtensions refuses a list that breaks a rule and names the extension.
func TestCheckExtensionsRefusesByName(t *testing.T) {
	for _, cell := range []struct {
		name string
		list []extension
		want []string // each is in the error
	}{
		{"two extensions of one name", []extension{namedExtension("twin"), sample.New(), namedExtension("twin")}, []string{`extension "twin"`, "two extensions"}},
		{"a name with an upper-case letter", []extension{namedExtension("Sample")}, []string{`extension "Sample"`, "lower-case"}},
		{"a name with a space", []extension{namedExtension("two words")}, []string{`extension "two words"`}},
		{"a name with a dot", []extension{namedExtension("a.b")}, []string{`extension "a.b"`}},
		{"an empty name", []extension{sample.New(), namedExtension("")}, []string{"place 2", "empty name"}},
		{"a nil extension", []extension{nil}, []string{"place 1", "nil"}},
	} {
		t.Run(cell.name, func(t *testing.T) {
			err := checkExtensions(cell.list)
			require.Error(t, err)
			for _, want := range cell.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}

	t.Run("a list that keeps the rules passes", func(t *testing.T) {
		require.NoError(t, checkExtensions([]extension{sample.New(), namedExtension("other-2"), namedExtension("0")}))
		require.NoError(t, checkExtensions(nil))
	})
}

// readinessChecks refuses a check that breaks a rule and names the extension
// and the check.
func TestReadinessChecksRefusesByName(t *testing.T) {
	with := func(name string, checks ...health.Check) *checkingExtension {
		return &checkingExtension{name: name, checks: checks}
	}
	long := strings.Repeat("a", extensionCheckNameMax+1)

	cells := []struct {
		name string
		list []extension
		want []string // each is in the error
	}{
		{"two extensions with one check name",
			[]extension{with("first", health.Check{Name: "shared", Probe: probeOK}), with("second", health.Check{Name: "shared", Probe: probeOK})},
			[]string{`extension "second"`, `check "shared"`, `extension "first"`}},
		{"one extension with a check name twice",
			[]extension{with("first", health.Check{Name: "shared", Probe: probeOK}, health.Check{Name: "shared", Probe: probeOK})},
			[]string{`extension "first"`, `check "shared"`}},
		{"a check with no probe",
			[]extension{with("first", health.Check{Name: "probeless"})},
			[]string{`extension "first"`, `check "probeless"`, "no probe"}},
		{"a check name with an upper-case letter",
			[]extension{with("first", health.Check{Name: "Upstream", Probe: probeOK})},
			[]string{`extension "first"`, `check "Upstream"`, "lower-case"}},
		{"a check name with text of its own",
			[]extension{with("first", health.Check{Name: "see example.com/now", Probe: probeOK})},
			[]string{`extension "first"`, "lower-case"}},
		{"an empty check name",
			[]extension{with("first", health.Check{Probe: probeOK})},
			[]string{`extension "first"`, "empty"}},
		{"a check name longer than the bound",
			[]extension{with("first", health.Check{Name: long, Probe: probeOK})},
			[]string{`extension "first"`, "longer than 64"}},
	}
	for _, used := range []string{"database", "redis", "revocationState", "issuerRevocationList"} {
		cells = append(cells, struct {
			name string
			list []extension
			want []string
		}{"a check named " + used,
			[]extension{with("first", health.Check{Name: used, Probe: probeOK})},
			[]string{`extension "first"`, fmt.Sprintf("check %q", used), "the server uses this name"}})
	}
	for _, cell := range cells {
		t.Run(cell.name, func(t *testing.T) {
			require.NoError(t, checkExtensions(cell.list), "the list itself keeps the rules")
			checks, err := readinessChecks(cell.list)
			require.Error(t, err)
			assert.Nil(t, checks)
			for _, want := range cell.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}

	t.Run("checks are collected in the list's order, each extension asked once", func(t *testing.T) {
		first := with("first", health.Check{Name: "b", Probe: probeOK}, health.Check{Name: "a", Probe: probeOK})
		second := with("second", health.Check{Name: strings.Repeat("c", extensionCheckNameMax), Probe: probeOK})
		checks := checksOf(t, first, namedExtension("no-point"), second)

		var got []string
		for _, check := range checks {
			got = append(got, check.extension+"/"+check.name)
		}
		assert.Equal(t, []string{"first/b", "first/a", "second/" + strings.Repeat("c", extensionCheckNameMax)}, got)
		assert.Equal(t, 1, first.asked)
		assert.Equal(t, 1, second.asked)

		// No request asks an extension for its checks again.
		app := extensionsApp(checks, aim07CheckOK)
		aim07Get(t, app)
		aim07Get(t, app)
		assert.Equal(t, 1, first.asked)
		assert.Equal(t, 1, second.asked)
	})
}

// main checks the list and collects its readiness checks before it mounts the
// readiness route, hands the route those checks, and ends startup on either
// error.
func TestMain_ChecksTheExtensionsBeforeItMountsTheReadinessRoute(t *testing.T) {
	mainFunc := funcDecl(t, "main.go", "main")

	listChecks := callsIn(mainFunc.Body, "checkExtensions")
	require.Len(t, listChecks, 1)
	require.Len(t, listChecks[0].Args, 1)
	assert.Equal(t, "extensions", identName(listChecks[0].Args[0]))

	collects := callsIn(mainFunc.Body, "readinessChecks")
	require.Len(t, collects, 1)
	require.Len(t, collects[0].Args, 1)
	assert.Equal(t, "extensions", identName(collects[0].Args[0]))

	// ends lists the if statements of main that end startup with log.Fatal.
	var collected string
	var ends []*ast.IfStmt
	ast.Inspect(mainFunc.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			if len(node.Rhs) == 1 && node.Rhs[0] == ast.Expr(collects[0]) && len(node.Lhs) == 2 {
				collected = identName(node.Lhs[0])
			}
		case *ast.IfStmt:
			if len(callsIn(node.Body, "Fatal")) == 1 {
				ends = append(ends, node)
			}
		}
		return true
	})
	require.NotEmpty(t, collected, "main keeps the checks readinessChecks returns")

	handlers := callsIn(mainFunc.Body, "newHealthReadyHandler")
	require.Len(t, handlers, 1)
	method, ok := handlers[0].Fun.(*ast.SelectorExpr)
	require.True(t, ok, "main builds the route through the extensions' checks")
	conversion, ok := method.X.(*ast.CallExpr)
	require.True(t, ok)
	assert.Equal(t, "healthReadyExtensionChecks", identName(conversion.Fun))
	require.Len(t, conversion.Args, 1)
	assert.Equal(t, collected, identName(conversion.Args[0]), "the route is handed the checks main collected")

	assert.Less(t, listChecks[0].Pos(), collects[0].Pos(), "the list is checked before its checks are collected")
	assert.Less(t, collects[0].Pos(), handlers[0].Pos(), "the checks are collected before the route is mounted")

	// The list's check is the init statement of an if that ends startup; the
	// first if after the collection ends startup, before the route.
	var listEnds, collectEnds bool
	var afterCollect *ast.IfStmt
	for _, end := range ends {
		if end.Pos() < listChecks[0].Pos() && listChecks[0].End() < end.Body.Pos() {
			listEnds = true
		}
		if end.Pos() > collects[0].End() && (afterCollect == nil || end.Pos() < afterCollect.Pos()) {
			afterCollect = end
		}
	}
	if afterCollect != nil {
		collectEnds = afterCollect.End() < handlers[0].Pos() && types.ExprString(afterCollect.Cond) == "err != nil"
	}
	assert.True(t, listEnds, "an error of checkExtensions ends startup")
	assert.True(t, collectEnds, "an error of readinessChecks ends startup before the route is mounted")
}

// The facade, ext/core. No test below writes to the package's list, and each
// has a mock pool of its own.

// agentReadStatement matches the one statement the facade's read of an agent
// runs: the agent's id first, the organisation's id second.
const agentReadStatement = `FROM agents WHERE id IN \(\$1\) AND organization_id = \$2`

// agentReadColumns are the columns that statement selects, in its order.
var agentReadColumns = []string{
	"id", "organization_id", "name", "display_name", "status", "agent_type", "trust_score",
	"last_heartbeat", "last_active", "created_at", "updated_at",
}

// mockPool is a pool that refuses every statement it was not told to expect.
func mockPool(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, mock
}

// coreOver is the facade of the extension called name over a mock pool. Its
// logger writes to the capture it returns.
func coreOver(t *testing.T, name string) (core.Core, sqlmock.Sqlmock, *logCapture) {
	t.Helper()
	db, mock := mockPool(t)
	logged := &logCapture{}
	cores := extensionCores([]extension{namedExtension(name)}, db, repository.NewAgentRepository(db), logged)
	require.Len(t, cores, 1)
	return cores[0], mock, logged
}

// queriedBodies runs statement through the handle and returns the one text
// column of each row.
func queriedBodies(ctx context.Context, handle core.Queries, statement string, args ...any) ([]string, error) {
	rows, err := handle.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bodies []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		bodies = append(bodies, body)
	}
	return bodies, rows.Err()
}

// The read gives an agent of the caller's organisation as the public struct.
// The statement carries the organisation's id. An agent of another
// organisation and a missing agent give the same answer, and so does a nil
// organisation id, which runs no statement. A failed read is another error.
func TestExtensionCoreReadsAnAgentOfItsOrganisationOnly(t *testing.T) {
	ctx := context.Background()
	organizationID, otherOrganizationID := uuid.New(), uuid.New()
	agentID := uuid.New()
	createdAt := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	t.Run("an agent of the organisation comes back with every field", func(t *testing.T) {
		facade, mock, _ := coreOver(t, "sample-one")
		mock.ExpectQuery(agentReadStatement).WithArgs(agentID, organizationID).
			WillReturnRows(sqlmock.NewRows(agentReadColumns).AddRow(
				agentID.String(), organizationID.String(), "billing-agent", "Billing agent", "verified", "langchain", 0.75,
				nil, nil, createdAt, createdAt.Add(time.Hour)))

		agent, err := facade.Agent(ctx, organizationID, agentID)
		require.NoError(t, err)
		assert.Equal(t, core.Agent{
			ID:             agentID,
			OrganizationID: organizationID,
			Name:           "billing-agent",
			DisplayName:    "Billing agent",
			AgentType:      "langchain",
			Status:         "verified",
			CreatedAt:      createdAt,
		}, agent)
		assert.Equal(t, 7, reflect.TypeOf(agent).NumField(), "the public struct has seven fields, each compared above")
		require.NoError(t, mock.ExpectationsWereMet(), "the statement held the agent's id and the organisation's id")
	})

	// notFound reads agentID for caller, whose statement finds no row, and
	// returns what the read gave.
	notFound := func(t *testing.T, caller, agent uuid.UUID) (core.Agent, error) {
		t.Helper()
		facade, mock, _ := coreOver(t, "sample-one")
		mock.ExpectQuery(agentReadStatement).WithArgs(agent, caller).
			WillReturnRows(sqlmock.NewRows(agentReadColumns))
		got, err := facade.Agent(ctx, caller, agent)
		require.NoError(t, mock.ExpectationsWereMet(), "the statement held the caller's organisation id")
		return got, err
	}

	t.Run("an agent of another organisation and a missing agent give one answer", func(t *testing.T) {
		// agentID belongs to organizationID. The other organisation asks for
		// it: its statement holds its own id, so the row is not selected.
		ofAnother, errOfAnother := notFound(t, otherOrganizationID, agentID)
		missing, errMissing := notFound(t, organizationID, uuid.New())

		require.ErrorIs(t, errOfAnother, core.ErrNotFound)
		require.ErrorIs(t, errMissing, core.ErrNotFound)
		assert.True(t, errOfAnother == errMissing, "the two errors are one value: %v, %v", errOfAnother, errMissing)
		assert.True(t, errOfAnother == core.ErrNotFound, "the error is ErrNotFound itself, with nothing wrapped around it")
		assert.Equal(t, errMissing.Error(), errOfAnother.Error())
		assert.Equal(t, core.Agent{}, ofAnother)
		assert.Equal(t, core.Agent{}, missing)
	})

	t.Run("a nil organisation id gives the same answer and runs no statement", func(t *testing.T) {
		// The mock expects nothing: a statement would fail, and the failure
		// would not be ErrNotFound.
		facade, mock, _ := coreOver(t, "sample-one")
		agent, err := facade.Agent(ctx, uuid.Nil, agentID)
		assert.True(t, err == core.ErrNotFound, "got %v", err)
		assert.Equal(t, core.Agent{}, agent)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed read is not ErrNotFound", func(t *testing.T) {
		facade, mock, _ := coreOver(t, "sample-one")
		failure := errors.New("the pool is closed")
		mock.ExpectQuery(agentReadStatement).WithArgs(agentID, organizationID).WillReturnError(failure)

		agent, err := facade.Agent(ctx, organizationID, agentID)
		require.Error(t, err)
		assert.NotErrorIs(t, err, core.ErrNotFound)
		assert.ErrorIs(t, err, failure)
		assert.Contains(t, err.Error(), `extension "sample-one"`)
		assert.Equal(t, core.Agent{}, agent)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a statement the pool refuses is not ErrNotFound", func(t *testing.T) {
		// No expectation: the mock refuses the statement.
		facade, _, _ := coreOver(t, "sample-one")
		_, err := facade.Agent(ctx, organizationID, agentID)
		require.Error(t, err)
		assert.NotErrorIs(t, err, core.ErrNotFound)
	})
}

// With no extension no facade is built and no statement runs. Building for a
// list runs none either: only a call does.
func TestExtensionCoreWithNoExtensionAddsNoQuery(t *testing.T) {
	// refused says that the mock, which expects nothing, was reached by a
	// statement and refused it.
	refused := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "was not expected")
	}

	t.Run("an empty list builds nothing", func(t *testing.T) {
		db, mock := mockPool(t)
		agents := repository.NewAgentRepository(db)
		logged := &logCapture{}

		assert.Nil(t, extensionCores(nil, db, agents, logged))
		assert.Nil(t, extensionCores([]extension{}, db, agents, logged))
		assert.Empty(t, extensions, "the list of this repository is empty")
		assert.Nil(t, extensionCores(extensions, db, agents, logged))

		require.NoError(t, mock.ExpectationsWereMet())
		assert.Zero(t, logged.Len(), "nothing is logged either")
	})

	t.Run("an empty list reaches neither the pool nor the repository", func(t *testing.T) {
		// A statement on a nil pool panics, so a builder that ran one would
		// not return.
		assert.NotPanics(t, func() {
			assert.Nil(t, extensionCores(extensions, nil, nil, nil))
		})
	})

	t.Run("a pool that takes any one statement of each kind is left whole", func(t *testing.T) {
		// The mock takes one Exec and one Query, whatever their text. A
		// builder that ran either would use it up, and the test's own
		// statement after the build would be refused.
		db, mock := mockPool(t)
		mock.MatchExpectationsInOrder(false)
		mock.ExpectExec(".*").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"body"}).AddRow("kept"))
		agents := repository.NewAgentRepository(db)

		assert.Nil(t, extensionCores(extensions, db, agents, &logCapture{}))
		assert.Len(t, extensionCores([]extension{namedExtension("sample-one")}, db, agents, &logCapture{}), 1)
		require.Error(t, mock.ExpectationsWereMet(), "the builds used up nothing")

		_, err := db.ExecContext(context.Background(), "DELETE FROM sample_notes")
		require.NoError(t, err, "the Exec the mock takes is still there")
		bodies, err := queriedBodies(context.Background(), extensionQueries{pool: db}, "SELECT body FROM sample_notes")
		require.NoError(t, err, "the Query the mock takes is still there")
		assert.Equal(t, []string{"kept"}, bodies)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("building for one extension runs no statement", func(t *testing.T) {
		assert.NotPanics(t, func() {
			assert.Len(t, extensionCores([]extension{namedExtension("sample-one")}, nil, nil, nil), 1)
		}, "the builder reaches neither the pool nor the repository")

		facade, mock, logged := coreOver(t, "sample-one")
		require.NotNil(t, facade.Logger())
		require.NotNil(t, facade.DB())
		require.NoError(t, mock.ExpectationsWereMet())
		assert.Zero(t, logged.Len())

		// The facade is bound to the pool all the same: each call reaches the
		// mock, which expects nothing and refuses it.
		_, err := facade.DB().ExecContext(context.Background(), "DELETE FROM sample_notes")
		refused(t, err)
		_, err = queriedBodies(context.Background(), facade.DB(), "SELECT body FROM sample_notes")
		refused(t, err)
		_, err = facade.Agent(context.Background(), uuid.New(), uuid.New())
		refused(t, err)
	})

	t.Run("one facade for each extension, each bound to its name", func(t *testing.T) {
		db, mock := mockPool(t)
		list := []extension{namedExtension("sample-one"), &checkingExtension{name: "sample-two"}, namedExtension("sample-three")}
		cores := extensionCores(list, db, repository.NewAgentRepository(db), &logCapture{})
		require.Len(t, cores, len(list))
		for i, facade := range cores {
			built, ok := facade.(*extensionCore)
			require.True(t, ok)
			assert.Equal(t, list[i].Name(), built.name)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// The handle passes each of its three methods to the pool, is not the pool
// and has no other method. Every line of the logger holds the extension's
// name.
func TestExtensionCoreHandleAndLogger(t *testing.T) {
	ctx := context.Background()

	t.Run("each method reaches the pool with its statement and arguments", func(t *testing.T) {
		facade, mock, _ := coreOver(t, "sample-one")
		handle := facade.DB()

		const update = "UPDATE sample_notes SET body = $1 WHERE id = $2"
		mock.ExpectExec(regexp.QuoteMeta(update)).WithArgs("a new body", 7).WillReturnResult(sqlmock.NewResult(0, 1))
		result, err := handle.ExecContext(ctx, update, "a new body", 7)
		require.NoError(t, err)
		changed, err := result.RowsAffected()
		require.NoError(t, err)
		assert.Equal(t, int64(1), changed)

		const list = "SELECT body FROM sample_notes WHERE owner = $1 AND id > $2"
		mock.ExpectQuery(regexp.QuoteMeta(list)).WithArgs("someone", 3).
			WillReturnRows(sqlmock.NewRows([]string{"body"}).AddRow("first").AddRow("second"))
		bodies, err := queriedBodies(ctx, handle, list, "someone", 3)
		require.NoError(t, err)
		assert.Equal(t, []string{"first", "second"}, bodies, "the rows are handed back to the caller")

		const one = "SELECT count(*) FROM sample_notes WHERE owner = $1"
		mock.ExpectQuery(regexp.QuoteMeta(one)).WithArgs("someone").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		var count int
		require.NoError(t, handle.QueryRowContext(ctx, one, "someone").Scan(&count))
		assert.Equal(t, 2, count)

		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the context is the caller's", func(t *testing.T) {
		// The pool refuses a context that has ended before it asks the mock,
		// which expects nothing.
		facade, mock, _ := coreOver(t, "sample-one")
		ended, cancel := context.WithCancel(ctx)
		cancel()

		_, err := facade.DB().ExecContext(ended, "DELETE FROM sample_notes")
		assert.ErrorIs(t, err, context.Canceled)
		_, err = queriedBodies(ended, facade.DB(), "SELECT body FROM sample_notes")
		assert.ErrorIs(t, err, context.Canceled)
		var body string
		assert.ErrorIs(t, facade.DB().QueryRowContext(ended, "SELECT body FROM sample_notes").Scan(&body), context.Canceled)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the handle is not the pool and has exactly three methods", func(t *testing.T) {
		facade, _, _ := coreOver(t, "sample-one")
		handle := facade.DB()

		_, isPool := handle.(*sql.DB)
		assert.False(t, isPool, "the handle must not be the pool itself")

		handleType := reflect.TypeOf(handle)
		var methods []string
		for i := range handleType.NumMethod() {
			methods = append(methods, handleType.Method(i).Name)
		}
		assert.Equal(t, []string{"ExecContext", "QueryContext", "QueryRowContext"}, methods)
		assert.Equal(t, 3, reflect.TypeOf((*core.Queries)(nil)).Elem().NumMethod(), "core.Queries has three methods")

		_, begins := handle.(interface {
			BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
		})
		assert.False(t, begins, "no transaction")
		_, closes := handle.(interface{ Close() error })
		assert.False(t, closes, "no close")
		_, sets := handle.(interface{ SetMaxOpenConns(int) })
		assert.False(t, sets, "no pool setting")

		require.Equal(t, reflect.Struct, handleType.Kind())
		for i := range handleType.NumField() {
			assert.False(t, handleType.Field(i).IsExported(), "the handle shows no field: %s", handleType.Field(i).Name)
		}
	})

	t.Run("every line holds the extension's name, and each logger its own", func(t *testing.T) {
		db, _ := mockPool(t)
		logged := &logCapture{}
		cores := extensionCores([]extension{namedExtension("sample-one"), namedExtension("sample-two")}, db, repository.NewAgentRepository(db), logged)
		require.Len(t, cores, 2)

		write := func(logger interface {
			Info(string, ...any)
			Warn(string, ...any)
			Error(string, ...any)
		}, marker string) {
			logger.Info("started " + marker)
			logger.Warn("slow "+marker, "elapsed", "2s")
			logger.Error("failed "+marker, "error", errors.New("no answer"))
		}
		write(cores[0].Logger(), "first")
		write(cores[1].Logger(), "second")
		write(cores[0].Logger().With("job", "sweep").WithGroup("run"), "derived")

		lines := strings.Split(strings.TrimSuffix(logged.String(), "\n"), "\n")
		require.Len(t, lines, 9)
		for _, line := range lines {
			switch {
			case strings.Contains(line, "second"):
				assert.Contains(t, line, "extension=sample-two")
				assert.NotContains(t, line, "sample-one")
			default:
				assert.Contains(t, line, "extension=sample-one")
				assert.NotContains(t, line, "sample-two")
			}
		}
		assert.Len(t, logged.lines("extension=sample-one"), 6)
		assert.Len(t, logged.lines("extension=sample-two"), 3)
		assert.Len(t, logged.lines("job=sweep"), 3, "a logger made from the extension's keeps the name: %q", lines)
	})

	t.Run("with no writer the lines go where the server's log goes", func(t *testing.T) {
		db, _ := mockPool(t)
		logged := captureLog(t)
		cores := extensionCores([]extension{namedExtension("sample-one")}, db, repository.NewAgentRepository(db), nil)
		require.Len(t, cores, 1)

		cores[0].Logger().Info("a line of the extension")
		log.Printf("a line of the server")

		assert.Len(t, logged.lines("a line of the extension"), 1)
		assert.Len(t, logged.lines("extension=sample-one"), 1)
		assert.Len(t, logged.lines("a line of the server"), 1)
	})
}
