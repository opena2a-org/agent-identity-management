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
	"runtime"
	"sort"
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
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/events"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/health"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/sample"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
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

// The events point, ext/events. No test below writes to the package's list.
// Each has a mock pool of its own under a real webhook service, and stops
// its dispatcher before it ends.

// webhookReadColumns are the columns the read of an organisation's webhooks
// selects, in its order.
var webhookReadColumns = []string{
	"id", "organization_id", "name", "url", "events", "secret", "is_active",
	"timeout_seconds", "max_retries", "retry_delay_seconds",
	"last_triggered", "success_count", "failure_count", "created_by", "created_at", "updated_at",
}

// expectWebhookReads tells the mock to answer the next n reads of the
// webhooks of organizationID with no webhook.
func expectWebhookReads(mock sqlmock.Sqlmock, organizationID uuid.UUID, n int) {
	for range n {
		mock.ExpectQuery(`FROM webhooks`).WithArgs(organizationID).WillReturnRows(sqlmock.NewRows(webhookReadColumns))
	}
}

// listeningExtension is an extension with subscriptions. It keeps how many
// times it was asked for them and the facade each call handed it.
type listeningExtension struct {
	name          string
	subscriptions []events.Subscription

	mu     sync.Mutex
	handed []core.Core
}

func (e *listeningExtension) Name() string { return e.name }

func (e *listeningExtension) Subscriptions(c core.Core) []events.Subscription {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.handed = append(e.handed, c)
	return e.subscriptions
}

// facades returns the facade of each call of Subscriptions.
func (e *listeningExtension) facades() []core.Core {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]core.Core(nil), e.handed...)
}

// listening is an extension called name with one subscription of kind.
func listening(name string, kind events.Kind, handle func(context.Context, events.Event) error) *listeningExtension {
	return &listeningExtension{name: name, subscriptions: []events.Subscription{{Kind: kind, Handle: handle}}}
}

// heardEvents collects the events a handler is handed.
type heardEvents struct {
	mu     sync.Mutex
	events []events.Event
}

func (h *heardEvents) handle(_ context.Context, e events.Event) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e)
	return nil
}

func (h *heardEvents) all() []events.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]events.Event(nil), h.events...)
}

// eventDispatcherStacks returns, by goroutine id, the stack of each goroutine
// of this process that a dispatcher of the events point started and that has
// not ended. It reads the line of each goroutine's stack that says who
// created it, which is there before the goroutine first runs. A goroutine id
// is never given twice in a process.
func eventDispatcherStacks() map[int64]string {
	stacks := make([]byte, 1<<20)
	for {
		n := runtime.Stack(stacks, true)
		if n < len(stacks) {
			stacks = stacks[:n]
			break
		}
		stacks = make([]byte, 2*len(stacks))
	}
	dispatchers := map[int64]string{}
	for _, stack := range strings.Split(string(stacks), "\n\n") {
		var id int64
		if _, err := fmt.Sscanf(stack, "goroutine %d ", &id); err != nil {
			continue
		}
		for _, line := range strings.Split(stack, "\n") {
			if strings.HasPrefix(line, "created by ") && strings.Contains(line, ".startEventDispatcher ") {
				dispatchers[id] = strings.TrimSpace(stack)
				break
			}
		}
	}
	return dispatchers
}

// eventDispatcherOwners names, by goroutine id, the test that started each
// dispatcher goroutine through endEventDispatchersWithTheTest and has not yet
// seen it end.
var eventDispatcherOwners sync.Map // int64 -> string

// describeEventDispatchers says, for each goroutine of stacks, the test that
// started it when it is known, and its stack: what it is doing and who
// created it.
func describeEventDispatchers(stacks map[int64]string) string {
	ids := make([]int64, 0, len(stacks))
	for id := range stacks {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var b strings.Builder
	for _, id := range ids {
		owner := "a test that did not say"
		if name, ok := eventDispatcherOwners.Load(id); ok {
			owner = name.(string)
		}
		fmt.Fprintf(&b, "\n--- goroutine %d, started by %s:\n%s\n", id, owner, stacks[id])
	}
	return b.String()
}

// requireEventDispatcherGoroutines waits until the process has want
// goroutines of a dispatcher. A goroutine a stop has just ended may still be
// in the list for a moment; one that was started and not stopped stays. When
// the count is still wrong after the wait, the failure holds the stack of each
// dispatcher goroutine still alive and the test that started it.
func requireEventDispatcherGoroutines(t *testing.T, want int, why string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		stacks := eventDispatcherStacks()
		if len(stacks) == want {
			return
		}
		if time.Now().After(deadline) {
			require.Failf(t, "Condition never satisfied",
				"%s: want %d goroutines of a dispatcher, have %d:%s", why, want, len(stacks), describeEventDispatchers(stacks))
		}
		time.Sleep(time.Millisecond)
	}
}

// endEventDispatchersWithTheTest is called right after a start: the
// dispatcher goroutines that are new since before are the test's own. When
// the test ends, after the cleanups registered later, it stops them with stop
// and waits until each goroutine has ended, so no test that runs after it
// counts one of them. A goroutine that does not end fails the test with its
// stack.
func endEventDispatchersWithTheTest(t *testing.T, before map[int64]string, stop func()) {
	t.Helper()
	own := map[int64]bool{}
	for id := range eventDispatcherStacks() {
		if _, ok := before[id]; !ok {
			own[id] = true
			eventDispatcherOwners.Store(id, t.Name())
		}
	}
	t.Cleanup(func() {
		stop()
		deadline := time.Now().Add(5 * time.Second)
		for {
			alive := map[int64]string{}
			for id, stack := range eventDispatcherStacks() {
				if own[id] {
					alive[id] = stack
				}
			}
			if len(alive) == 0 {
				for id := range own {
					eventDispatcherOwners.Delete(id)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("the test returns with %d goroutines of a dispatcher it started still alive after the stop:%s",
					len(alive), describeEventDispatchers(alive))
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
}

// hasEventListener says whether the webhook service has a listener set.
func hasEventListener(t *testing.T, webhooks *application.WebhookService) bool {
	t.Helper()
	listener := reflect.ValueOf(webhooks).Elem().FieldByName("eventListener")
	require.True(t, listener.IsValid(), "the webhook service keeps its listener in the field eventListener")
	return !listener.IsNil()
}

// awaitHandler waits for a handler to say it was called, and fails the test
// when it does not.
func awaitHandler(t *testing.T, called <-chan struct{}) {
	t.Helper()
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler was not called")
	}
}

// eventsOver starts the events point of list on a real webhook service over
// a mock pool, with the facades extensionCores builds for the list. The
// dispatcher is stopped by the stop returned, and when the test ends, which
// waits until its goroutine has ended.
func eventsOver(t *testing.T, list ...extension) (*application.WebhookService, sqlmock.Sqlmock, func()) {
	t.Helper()
	require.NoError(t, checkExtensions(list))
	db, mock := mockPool(t)
	webhooks := application.NewWebhookService(repository.NewWebhookRepository(db))
	cores := extensionCores(list, db, repository.NewAgentRepository(db), &logCapture{})
	before := eventDispatcherStacks()
	stop, err := startExtensionEvents(list, cores, webhooks)
	require.NotNil(t, stop)
	endEventDispatchersWithTheTest(t, before, stop)
	require.NoError(t, err)
	return webhooks, mock, stop
}

// One agent.created raised for an organisation with no webhook is counted by
// the sample once and stays one. An event of another kind is not counted.
func TestExtensionEventsTheSampleHearsOneAgentMadeOnce(t *testing.T) {
	ctx := context.Background()
	heard := sample.New()
	webhooks, mock, stop := eventsOver(t, heard)
	require.True(t, hasEventListener(t, webhooks))
	assert.Zero(t, heard.AgentsCreated(), "nothing is counted before an agent is made")

	organizationID := uuid.New()
	expectWebhookReads(mock, organizationID, 3)
	data := map[string]any{"agentId": uuid.NewString(), "name": "billing-agent"}

	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentUpdated, data))
	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, data))
	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentDeleted, data))

	require.Eventually(t, func() bool { return heard.AgentsCreated() == 1 }, 5*time.Second, time.Millisecond,
		"the sample hears the agent made")
	assert.Never(t, func() bool { return heard.AgentsCreated() != 1 }, 100*time.Millisecond, 5*time.Millisecond,
		"the count stays one")
	require.NoError(t, mock.ExpectationsWereMet(), "each event went on to the read of the webhooks")

	stop()
	assert.Equal(t, int64(1), heard.AgentsCreated(), "one agent made is heard once, and the other kinds are not counted")

	t.Run("the zero value of the sample counts too", func(t *testing.T) {
		var zero sample.Extension
		subscriptions := zero.Subscriptions(nil)
		require.Len(t, subscriptions, 1)
		assert.Equal(t, events.Kind(domain.WebhookEventAgentCreated), subscriptions[0].Kind)
		require.NoError(t, subscriptions[0].Handle(ctx, events.Event{Kind: subscriptions[0].Kind}))
		require.NoError(t, subscriptions[0].Handle(ctx, events.Event{Kind: subscriptions[0].Kind}))
		assert.Equal(t, int64(2), zero.AgentsCreated())
		assert.Equal(t, int64(1), heard.AgentsCreated(), "the count is the extension's own, not the package's")
	})
}

// A handler that returns an error and a handler that panics fail no call and
// stop no webhook: TriggerEvent returns nil, the read of the webhooks still
// runs, the line is logged with the extension's name, and the next handler
// and a later event are still handled.
func TestExtensionEventsAHandlersErrorAndPanicChangeNothing(t *testing.T) {
	ctx := context.Background()
	logged := captureLog(t)
	const failure = "the handler's own failure"
	const panicText = "the handler's own panic"

	failing := listening("failing", "agent.created", func(context.Context, events.Event) error { return errors.New(failure) })
	panicking := listening("panicking", "agent.created", func(context.Context, events.Event) error { panic(panicText) })
	after := sample.New()
	webhooks, mock, stop := eventsOver(t, failing, panicking, after)

	organizationID := uuid.New()
	expectWebhookReads(mock, organizationID, 2)
	data := map[string]any{"agentId": uuid.NewString()}

	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, data),
		"a handler's error and a handler's panic never reach the caller")
	require.Eventually(t, func() bool { return after.AgentsCreated() == 1 }, 5*time.Second, time.Millisecond,
		"the handler after the two is still called")
	assert.Len(t, logged.lines(failure), 1)
	assert.Len(t, logged.lines(panicText), 1)

	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, data))
	require.Eventually(t, func() bool { return after.AgentsCreated() == 2 }, 5*time.Second, time.Millisecond,
		"a later event is still handled")
	require.NoError(t, mock.ExpectationsWereMet(), "the read of the webhooks ran for each event")
	stop()

	failed := logged.lines(failure)
	require.Len(t, failed, 2, "one line for each event: %q", logged.String())
	panicked := logged.lines(panicText)
	require.Len(t, panicked, 2, "one line for each event: %q", logged.String())
	for _, line := range failed {
		assert.Contains(t, line, `extension "failing"`)
		assert.Contains(t, line, `"agent.created"`)
		assert.Contains(t, line, "failed")
	}
	for _, line := range panicked {
		assert.Contains(t, line, `extension "panicking"`)
		assert.Contains(t, line, `"agent.created"`)
		assert.Contains(t, line, "panicked")
	}
	assert.Empty(t, logged.lines(`extension "sample"`), "a handler that returns nil logs nothing")
}

// The handlers hear the events in the order they were raised, with the
// kind, the organisation's id and the time. Each handler has a copy of the
// data of its own: what one does to it, nested values too, another does not
// read, and the caller's data is left as it was.
func TestExtensionEventsAreHandledInOrderEachWithItsOwnData(t *testing.T) {
	ctx := context.Background()
	var order lineLog
	changing := listening("changing", "agent.updated", func(_ context.Context, e events.Event) error {
		order.logf("changing %v", e.Data["n"])
		e.Data["n"] = "changed"
		e.Data["added"] = true
		e.Data["nested"].(map[string]any)["key"] = "changed"
		e.Data["list"].([]any)[0] = "changed"
		e.Data["list"].([]any)[1].(map[string]any)["key"] = "changed"
		return nil
	})
	reading := &heardEvents{}
	reader := listening("reading", "agent.updated", func(c context.Context, e events.Event) error {
		order.logf("reading %v", e.Data["n"])
		return reading.handle(c, e)
	})
	webhooks, mock, stop := eventsOver(t, changing, reader)

	const raised = 20
	organizationID := uuid.New()
	expectWebhookReads(mock, organizationID, raised)
	dataOf := func(n int) map[string]any {
		return map[string]any{
			"n":      n,
			"nested": map[string]any{"key": "kept"},
			"list":   []any{"kept", map[string]any{"key": "kept"}},
		}
	}
	before := time.Now().UTC()
	sent := make([]map[string]any, raised)
	for n := range raised {
		sent[n] = dataOf(n)
		require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentUpdated, sent[n]))
	}
	after := time.Now().UTC()
	require.Eventually(t, func() bool { return len(reading.all()) == raised }, 5*time.Second, time.Millisecond)
	stop()

	var wantOrder []string
	for n, e := range reading.all() {
		wantOrder = append(wantOrder, fmt.Sprintf("changing %d", n), fmt.Sprintf("reading %d", n))
		assert.Equal(t, events.Kind("agent.updated"), e.Kind)
		assert.Equal(t, organizationID, e.OrganizationID)
		assert.Equal(t, time.UTC, e.At.Location())
		assert.False(t, e.At.Before(before) || e.At.After(after), "the time is the time of the call: %s", e.At)
		assert.Equal(t, dataOf(n), e.Data, "the second handler reads what was raised, not what the first made of it")
		assert.Equal(t, dataOf(n), sent[n], "the caller's data is left as it was")
	}
	assert.Equal(t, wantOrder, order.all(), "events in the order raised, handlers in the list's order")
	require.NoError(t, mock.ExpectationsWereMet())
}

// A full queue drops the event and logs a line, and TriggerEvent does not
// wait: it returns nil and goes on to the read of the webhooks. The events
// that were queued are handled once the handler in hand returns.
func TestExtensionEventsAFullQueueDropsAndDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	logged := captureLog(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	handled := 0
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return handled
	}
	slow := listening("slow", "agent.created", func(context.Context, events.Event) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release // ignores its context
		mu.Lock()
		defer mu.Unlock()
		handled++
		return nil
	})
	webhooks, mock, stop := eventsOver(t, slow)
	var released sync.Once
	t.Cleanup(func() { released.Do(func() { close(release) }) })

	organizationID := uuid.New()
	// One event in hand, a full queue, and two over it.
	const over = 2
	expectWebhookReads(mock, organizationID, 1+extensionEventQueueLength+over)
	raise := func() error {
		return webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, map[string]any{"agentId": uuid.NewString()})
	}

	require.NoError(t, raise())
	awaitHandler(t, started)
	for range extensionEventQueueLength {
		require.NoError(t, raise())
	}
	assert.Empty(t, logged.lines("is dropped"), "the queue takes %d events with none dropped", extensionEventQueueLength)

	returned := make(chan error, over)
	go func() {
		for range over {
			returned <- raise()
		}
	}()
	for range over {
		select {
		case err := <-returned:
			require.NoError(t, err, "a dropped event fails no call")
		case <-time.After(5 * time.Second):
			t.Fatal("TriggerEvent waited on a full queue")
		}
	}
	require.NoError(t, mock.ExpectationsWereMet(), "every event went on to the read of the webhooks, the dropped ones too")

	dropped := logged.lines("is dropped")
	require.Len(t, dropped, over, "one line for each dropped event: %q", logged.String())
	for _, line := range dropped {
		assert.Contains(t, line, "agent.created")
		assert.Contains(t, line, organizationID.String())
		assert.Contains(t, line, fmt.Sprintf("the queue of %d is full", extensionEventQueueLength))
	}

	released.Do(func() { close(release) })
	require.Eventually(t, func() bool { return count() == 1+extensionEventQueueLength }, 10*time.Second, time.Millisecond,
		"the event in hand and the queued ones are handled")
	assert.Never(t, func() bool { return count() != 1+extensionEventQueueLength }, 50*time.Millisecond, 5*time.Millisecond,
		"a dropped event is never handled")
	stop()
}

// An event of a kind nobody subscribed to is not queued: with the handler
// held, more of them than the queue holds drop nothing and log nothing.
func TestExtensionEventsOfAKindWithNoSubscriberAreNotQueued(t *testing.T) {
	ctx := context.Background()
	logged := captureLog(t)
	started := make(chan struct{}, 1)
	// The handler is held until the stop ends its context. It says that it
	// was called without waiting for anyone to hear it: a send that waits
	// would hold a later call, which the context does not end, past the test.
	held := listening("held", "agent.created", func(c context.Context, _ events.Event) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-c.Done()
		return nil
	})
	webhooks, mock, _ := eventsOver(t, held)

	organizationID := uuid.New()
	const others = extensionEventQueueLength + 10
	expectWebhookReads(mock, organizationID, 1+others+extensionEventQueueLength)

	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, nil))
	awaitHandler(t, started)
	for range others {
		require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentDeleted, nil))
	}
	// The queue is still empty: it takes its full length of the kind that is
	// subscribed to.
	for range extensionEventQueueLength {
		require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, nil))
	}
	assert.Empty(t, logged.lines("is dropped"), "%q", logged.String())
	require.NoError(t, mock.ExpectationsWereMet())
}

// A kind that is not a webhook kind and a subscription with no handler are
// refused with an error that names the extension and the kind. A refusal
// sets no listener and starts no goroutine.
func TestExtensionEventsRefusesByName(t *testing.T) {
	handle := func(context.Context, events.Event) error { return nil }
	for _, cell := range []struct {
		name string
		list []extension
		want []string // each is in the error
	}{
		{"a kind that is not a webhook kind",
			[]extension{sample.New(), listening("first", "agent.renamed", handle)},
			[]string{`extension "first"`, `subscription to "agent.renamed"`, "not a webhook kind"}},
		{"an empty kind",
			[]extension{listening("first", "", handle)},
			[]string{`extension "first"`, `subscription to ""`, "not a webhook kind"}},
		{"a webhook kind in another case",
			[]extension{listening("first", "Agent.Created", handle)},
			[]string{`extension "first"`, `subscription to "Agent.Created"`}},
		{"the kind of a test delivery, which no webhook subscribes to",
			[]extension{listening("first", "webhook.test", handle)},
			[]string{`extension "first"`, `subscription to "webhook.test"`}},
		{"a subscription with no handler",
			[]extension{listening("first", "agent.created", handle), listening("second", "agent.deleted", nil)},
			[]string{`extension "second"`, `subscription to "agent.deleted"`, "no handler"}},
		{"the second subscription of an extension",
			[]extension{&listeningExtension{name: "first", subscriptions: []events.Subscription{
				{Kind: "agent.created", Handle: handle}, {Kind: "agent.made", Handle: handle},
			}}},
			[]string{`extension "first"`, `subscription to "agent.made"`}},
	} {
		t.Run(cell.name, func(t *testing.T) {
			require.NoError(t, checkExtensions(cell.list), "the list itself keeps the rules")
			db, mock := mockPool(t)
			webhooks := application.NewWebhookService(repository.NewWebhookRepository(db))
			cores := extensionCores(cell.list, db, repository.NewAgentRepository(db), &logCapture{})

			subscriptions, err := eventSubscriptions(cell.list, cores)
			require.Error(t, err)
			assert.Nil(t, subscriptions)
			for _, want := range cell.want {
				assert.Contains(t, err.Error(), want)
			}

			stop, joinErr := startExtensionEvents(cell.list, cores, webhooks)
			require.Error(t, joinErr)
			assert.Equal(t, err.Error(), joinErr.Error(), "the startup error is the collector's")
			require.NotNil(t, stop)
			assert.NotPanics(t, stop)
			assert.False(t, hasEventListener(t, webhooks), "a refusal sets no listener")
			requireEventDispatcherGoroutines(t, 0, "a refusal starts no goroutine")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("every webhook kind is taken", func(t *testing.T) {
		var subscriptions []events.Subscription
		for _, kind := range domain.AllWebhookEvents() {
			subscriptions = append(subscriptions, events.Subscription{Kind: events.Kind(kind), Handle: handle})
		}
		list := []extension{&listeningExtension{name: "first", subscriptions: subscriptions}}
		collected, err := eventSubscriptions(list, extensionCores(list, nil, nil, &logCapture{}))
		require.NoError(t, err)
		assert.Len(t, collected, len(domain.AllWebhookEvents()))
	})

	t.Run("a subscriber with no facade at its place is refused by name", func(t *testing.T) {
		list := []extension{namedExtension("no-point"), listening("first", "agent.created", handle)}
		for _, cores := range [][]core.Core{nil, extensionCores(list[:1], nil, nil, &logCapture{})} {
			subscriptions, err := eventSubscriptions(list, cores)
			require.Error(t, err)
			assert.Nil(t, subscriptions)
			assert.Contains(t, err.Error(), `extension "first"`)
			assert.Contains(t, err.Error(), "no facade")
		}
		assert.Empty(t, list[1].(*listeningExtension).facades(), "it is not asked without its facade")
	})

	t.Run("subscriptions with no webhook service are refused", func(t *testing.T) {
		list := []extension{sample.New()}
		stop, err := startExtensionEvents(list, extensionCores(list, nil, nil, &logCapture{}), nil)
		require.Error(t, err)
		require.NotNil(t, stop)
		assert.NotPanics(t, stop)
		requireEventDispatcherGoroutines(t, 0, "a refusal starts no goroutine")
	})
}

// Each extension is asked for its subscriptions once, with the facade at its
// place, and the subscriptions come in the list's order and each extension's
// own. No event asks again.
func TestExtensionEventsAsksEachExtensionOnceWithItsOwnFacade(t *testing.T) {
	ctx := context.Background()
	heard := &heardEvents{}
	first := &listeningExtension{name: "first", subscriptions: []events.Subscription{
		{Kind: "agent.deleted", Handle: heard.handle},
		{Kind: "agent.created", Handle: heard.handle},
	}}
	second := listening("second", "agent.created", heard.handle)
	list := []extension{first, namedExtension("no-point"), &checkingExtension{name: "checking"}, second}
	require.NoError(t, checkExtensions(list))

	db, mock := mockPool(t)
	cores := extensionCores(list, db, repository.NewAgentRepository(db), &logCapture{})
	require.Len(t, cores, len(list))

	t.Run("the collector", func(t *testing.T) {
		collector := []extension{
			&listeningExtension{name: "first", subscriptions: first.subscriptions},
			list[1], list[2],
			&listeningExtension{name: "second", subscriptions: second.subscriptions},
		}
		subscriptions, err := eventSubscriptions(collector, cores)
		require.NoError(t, err)
		var got []string
		for _, subscription := range subscriptions {
			got = append(got, subscription.extension+"/"+string(subscription.kind))
		}
		assert.Equal(t, []string{"first/agent.deleted", "first/agent.created", "second/agent.created"}, got)
		for _, place := range []int{0, 3} {
			facades := collector[place].(*listeningExtension).facades()
			require.Len(t, facades, 1, "%s is asked once", collector[place].Name())
			assert.Same(t, cores[place], facades[0], "%s is handed the facade at its place", collector[place].Name())
		}
	})

	webhooks := application.NewWebhookService(repository.NewWebhookRepository(db))
	before := eventDispatcherStacks()
	stop, err := startExtensionEvents(list, cores, webhooks)
	require.NotNil(t, stop)
	endEventDispatchersWithTheTest(t, before, stop)
	require.NoError(t, err)

	organizationID := uuid.New()
	expectWebhookReads(mock, organizationID, 2)
	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, map[string]any{"n": 1}))
	require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentDeleted, map[string]any{"n": 2}))
	// agent.created has two handlers and agent.deleted one.
	require.Eventually(t, func() bool { return len(heard.all()) == 3 }, 5*time.Second, time.Millisecond)
	stop()
	require.NoError(t, mock.ExpectationsWereMet())

	for place, ext := range map[int]*listeningExtension{0: first, 3: second} {
		facades := ext.facades()
		require.Len(t, facades, 1, "%s is asked once, at startup, and by no event", ext.name)
		assert.Same(t, cores[place], facades[0], "%s is handed the facade at its place", ext.name)
		built, ok := facades[0].(*extensionCore)
		require.True(t, ok)
		assert.Equal(t, ext.name, built.name, "the facade is bound to the extension's own name")
	}
}

// With no subscriber, the empty list and a list of extensions that implement
// no point, no goroutine is started, the service has no listener, the stop
// does nothing, and an event goes to the read of the webhooks as before.
func TestExtensionEventsWithNoSubscriberStartsNothing(t *testing.T) {
	ctx := context.Background()
	assert.Empty(t, extensions, "the list of this repository is empty")
	for _, cell := range []struct {
		name string
		list []extension
	}{
		{"a nil list", nil},
		{"an empty list", []extension{}},
		{"the list of this repository", extensions},
		{"extensions that implement no point", []extension{namedExtension("no-point"), namedExtension("no-point-2")}},
		{"an extension of another point only", []extension{&checkingExtension{name: "checking", checks: []health.Check{{Name: "upstream", Probe: probeOK}}}}},
		{"a subscriber with no subscription", []extension{&listeningExtension{name: "silent"}}},
	} {
		t.Run(cell.name, func(t *testing.T) {
			logged := captureLog(t)
			webhooks, mock, stop := eventsOver(t, cell.list...)
			assert.False(t, hasEventListener(t, webhooks), "no listener is set")
			requireEventDispatcherGoroutines(t, 0, "no goroutine is started")

			subscriptions, err := eventSubscriptions(cell.list, extensionCores(cell.list, nil, nil, &logCapture{}))
			require.NoError(t, err)
			assert.Empty(t, subscriptions)

			organizationID := uuid.New()
			expectWebhookReads(mock, organizationID, 1)
			require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, map[string]any{"agentId": uuid.NewString()}))
			require.NoError(t, mock.ExpectationsWereMet())

			assert.NotPanics(t, stop)
			assert.NotPanics(t, stop)
			assert.Zero(t, logged.Len(), "nothing is logged")
		})
	}

	t.Run("no webhook service is needed either", func(t *testing.T) {
		stop, err := startExtensionEvents(extensions, nil, nil)
		require.NoError(t, err)
		require.NotNil(t, stop)
		assert.NotPanics(t, stop)
		requireEventDispatcherGoroutines(t, 0, "no goroutine is started")
	})
}

// The stop ends the goroutine. It ends the context of the handler in hand
// and waits for it up to a bound. After it no event is handled, and
// TriggerEvent still returns nil.
func TestExtensionEventsStopEndsTheGoroutine(t *testing.T) {
	ctx := context.Background()

	t.Run("the goroutine runs until the stop", func(t *testing.T) {
		heard := sample.New()
		webhooks, mock, stop := eventsOver(t, heard)
		requireEventDispatcherGoroutines(t, 1, "one goroutine for the list")
		require.True(t, hasEventListener(t, webhooks))

		organizationID := uuid.New()
		expectWebhookReads(mock, organizationID, 2)
		require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, nil))
		require.Eventually(t, func() bool { return heard.AgentsCreated() == 1 }, 5*time.Second, time.Millisecond)

		stop()
		requireEventDispatcherGoroutines(t, 0, "the stop ends the goroutine")

		require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, nil),
			"an event after the stop fails no call")
		require.NoError(t, mock.ExpectationsWereMet(), "and still goes on to the read of the webhooks")
		assert.Never(t, func() bool { return heard.AgentsCreated() != 1 }, 50*time.Millisecond, 5*time.Millisecond,
			"an event after the stop is not handled")
		assert.NotPanics(t, stop, "a second stop does nothing")
	})

	t.Run("the handler's context ends at the stop", func(t *testing.T) {
		logged := captureLog(t)
		started := make(chan struct{})
		ended := make(chan error, 1)
		waiting := listening("waiting", "agent.created", func(c context.Context, _ events.Event) error {
			close(started)
			<-c.Done()
			ended <- c.Err()
			return nil
		})
		webhooks, mock, stop := eventsOver(t, waiting)
		organizationID := uuid.New()
		expectWebhookReads(mock, organizationID, 1)
		require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, nil))
		awaitHandler(t, started)
		select {
		case <-ended:
			t.Fatal("the handler's context ended before the stop")
		case <-time.After(20 * time.Millisecond):
		}

		begun := time.Now()
		stop()
		assert.Less(t, time.Since(begun), extensionEventStopTimeout, "the stop does not wait out its bound for a handler that ends with its context")
		select {
		case err := <-ended:
			assert.ErrorIs(t, err, context.Canceled)
		default:
			t.Fatal("the stop returned before the handler in hand")
		}
		requireEventDispatcherGoroutines(t, 0, "the stop ends the goroutine")
		assert.Empty(t, logged.lines("still running"))
	})

	t.Run("the stop waits for a handler that ignores its context up to its bound", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		calls := &lineLog{}
		handle := func(name string) func(context.Context, events.Event) error {
			return func(context.Context, events.Event) error {
				calls.logf("%s", name)
				if name == "stuck" {
					close(started)
					<-release
				}
				return nil
			}
		}
		var released sync.Once
		before := eventDispatcherStacks()
		dispatcher := startEventDispatcher([]eventSubscription{
			{extension: "stuck", kind: "agent.created", handle: handle("stuck")},
			{extension: "next", kind: "agent.created", handle: handle("next")},
		})
		// On a path that fails early too, the handler is let go and the
		// goroutine ends before the test returns.
		endEventDispatchersWithTheTest(t, before, func() {
			released.Do(func() { close(release) })
			dispatcher.stop(5 * time.Second)
		})
		dispatcher.raise(events.Event{Kind: "agent.created"})
		dispatcher.raise(events.Event{Kind: "agent.created"})
		awaitHandler(t, started)

		assert.False(t, dispatcher.stop(20*time.Millisecond), "the handler in hand had not returned inside the bound")
		requireEventDispatcherGoroutines(t, 1, "the goroutine is still in the handler")

		released.Do(func() { close(release) })
		assert.True(t, dispatcher.stop(5*time.Second), "the goroutine ends once the handler in hand returns")
		requireEventDispatcherGoroutines(t, 0, "the goroutine ends once the handler in hand returns")
		assert.Equal(t, []string{"stuck"}, calls.all(), "after the stop no other handler and no queued event is called")
	})

	t.Run("the stop of the list logs a handler that outlasts the bound", func(t *testing.T) {
		if testing.Short() {
			t.Skip("waits out the stop's bound")
		}
		logged := captureLog(t)
		started := make(chan struct{})
		release := make(chan struct{})
		returned := make(chan struct{})
		stuck := listening("stuck", "agent.created", func(context.Context, events.Event) error {
			defer close(returned)
			close(started)
			<-release
			return nil
		})
		webhooks, mock, stop := eventsOver(t, stuck)
		t.Cleanup(func() {
			close(release)
			// A handler that was called has returned before the test ends.
			select {
			case <-started:
				<-returned
			default:
			}
		})
		organizationID := uuid.New()
		expectWebhookReads(mock, organizationID, 1)
		require.NoError(t, webhooks.TriggerEvent(ctx, organizationID, domain.WebhookEventAgentCreated, nil))
		awaitHandler(t, started)

		begun := time.Now()
		stop()
		waited := time.Since(begun)
		assert.GreaterOrEqual(t, waited, extensionEventStopTimeout)
		assert.Less(t, waited, extensionEventStopTimeout+3*time.Second, "the stop is bounded")
		assert.Len(t, logged.lines("still running"), 1)
	})
}
