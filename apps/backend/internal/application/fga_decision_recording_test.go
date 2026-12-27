package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// testdata/fga_decision_recording.json is every span and every log record the
// engine exported for the decisions of recordedDecisions, recorded at commit
// f912b828, before the server had a tool call decision event. It is what the
// engine must still export with that event off, and, the event itself aside,
// with it on. Record it again only for a deliberate change of the fga.*
// output: AIM_RECORD_FGA_DECISIONS=1 go test -run FGADecisionRecording.
const fgaDecisionRecording = "testdata/fga_decision_recording.json"

// recordedLogs is a log exporter that keeps what it is given.
type recordedLogs struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (r *recordedLogs) Export(_ context.Context, records []sdklog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range records {
		r.records = append(r.records, rec.Clone())
	}
	return nil
}
func (r *recordedLogs) Shutdown(context.Context) error   { return nil }
func (r *recordedLogs) ForceFlush(context.Context) error { return nil }

// events returns the records that carry an event name.
func (r *recordedLogs) events() []sdklog.Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []sdklog.Record
	for _, rec := range r.records {
		if rec.EventName() != "" {
			out = append(out, rec)
		}
	}
	return out
}

// recordSignals installs global trace and log providers that record, for the
// length of the test.
func recordSignals(t *testing.T) (*tracetest.SpanRecorder, *recordedLogs) {
	t.Helper()
	spans, logs := tracetest.NewSpanRecorder(), &recordedLogs{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logs)))
	prevTP, prevLP := otel.GetTracerProvider(), global.GetLoggerProvider()
	otel.SetTracerProvider(tp)
	global.SetLoggerProvider(lp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		global.SetLoggerProvider(prevLP)
		_ = tp.Shutdown(context.Background())
		_ = lp.Shutdown(context.Background())
	})
	return spans, logs
}

// recordedDecision is one request the recording makes: the engine's step 1,
// the agent's stored policy, if any, and the request.
type recordedDecision struct {
	name    string
	check   CapabilityCheck
	policy  *sqlmock.Rows
	polErr  error
	request FGARequest
}

var recordedAgentID = uuid.MustParse("5b0f7a52-3a0e-4b63-9c43-0d8a7f0f4a11")

func recordedStep1(allowed bool, reason string, err error) CapabilityCheck {
	return func(context.Context) (bool, string, error) { return allowed, reason, err }
}

// recordedPolicyRows is a stored LOW risk policy that allows the action read
// alone.
func recordedPolicyRows() *sqlmock.Rows {
	return sqlmock.NewRows(aim08PolicyColumns).AddRow(
		recordedAgentID.String(), recordedAgentID.String(), "db:read",
		"{}", "{}", "{}", "{read}",
		[]byte(`{}`), []byte(`{}`), []byte(`{}`), []byte(`{}`), "LOW",
	)
}

func recordedDecisions() []recordedDecision {
	const monitoring = "Action allowed by MONITORING mode (no capabilities registered yet) - logged for review. Policy: none"
	request := FGARequest{AgentID: recordedAgentID, Capability: "db:read", Resource: "customers"}
	deleting, writing := request, request
	deleting.Action = "delete"
	writing.Capability = "db:write"
	return []recordedDecision{
		{name: "allow", check: recordedStep1(true, "granted", nil), request: request},
		{name: "allow with the intent check dispatched", check: recordedStep1(true, "granted", nil), request: writing},
		{name: "deny at step 1", check: recordedStep1(false, "Agent not verified - all actions denied", nil), request: request},
		{name: "deny by the stored policy", check: recordedStep1(true, "granted", nil), policy: recordedPolicyRows(), request: deleting},
		{name: "let through in monitoring mode", check: recordedStep1(true, monitoring, nil), request: request},
		{name: "step 1 failed", check: recordedStep1(false, "", errors.New("enforcement mode unreadable")), request: request},
		{name: "policy unreadable", check: recordedStep1(true, "granted", nil), polErr: errors.New("no policy table"), request: request},
	}
}

// decideRecorded runs one recorded decision through a real engine and returns
// once its detached work is done.
func decideRecorded(t *testing.T, d recordedDecision) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	query := mock.ExpectQuery("FROM fga_policies")
	switch {
	case d.polErr != nil:
		query.WillReturnError(d.polErr)
	case d.policy != nil:
		query.WillReturnRows(d.policy)
	default:
		query.WillReturnRows(sqlmock.NewRows(aim08PolicyColumns))
	}
	agentSvc := &AgentService{agentRepo: &genaiAgentIDRepo{row: &domain.Agent{ID: recordedAgentID, TrustScore: 0.8, KeyAlgorithm: "Ed25519"}}}
	engine := NewFGAEngine(db, agentSvc, telemetry.Logger("aim-fga"))
	engine.SetDaemonURL("http://127.0.0.1:1")
	req := d.request
	req.CapabilityCheck = d.check
	_, _ = engine.Authorize(context.Background(), &req)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, engine.Shutdown(ctx))
}

// renderSignals renders spans and log records without what differs between two
// runs of one decision (ids, times, latencies) and without the text of an
// error, which here is the mock database's. A span names its parent.
func renderSignals(spans []sdktrace.ReadOnlySpan, logs []sdklog.Record) []string {
	names := map[string]string{}
	for _, s := range spans {
		names[s.SpanContext().SpanID().String()] = s.Name()
	}
	value := func(key, v string) string {
		if key == "fga.latency_ms" || key == "error" {
			v = "-"
		}
		return key + "=" + v
	}
	var out []string
	for _, s := range spans {
		var attrs, events []string
		for _, kv := range s.Attributes() {
			attrs = append(attrs, value(string(kv.Key), kv.Value.Emit()))
		}
		sort.Strings(attrs)
		for _, e := range s.Events() {
			events = append(events, e.Name)
		}
		out = append(out, fmt.Sprintf("span %s scope=%s parent=%s kind=%s status=%s/%q attrs=%q events=%q",
			s.Name(), s.InstrumentationScope().Name, names[s.Parent().SpanID().String()], s.SpanKind(), s.Status().Code, s.Status().Description, attrs, events))
	}
	for _, r := range logs {
		var attrs []string
		r.WalkAttributes(func(kv otellog.KeyValue) bool {
			attrs = append(attrs, value(kv.Key, kv.Value.String()))
			return true
		})
		out = append(out, fmt.Sprintf("log %q event=%q scope=%s severity=%s span=%s attrs=%q",
			r.Body().String(), r.EventName(), r.InstrumentationScope().Name, r.Severity(), names[r.SpanID().String()], attrs))
	}
	sort.Strings(out)
	return out
}

// recordDecisions runs every recorded decision and renders what the engine
// exported for each. skipEvents leaves out the records with an event name.
func recordDecisions(t *testing.T, skipEvents bool) map[string][]string {
	t.Helper()
	got := map[string][]string{}
	for _, d := range recordedDecisions() {
		t.Run("record/"+d.name, func(t *testing.T) {
			spans, logs := recordSignals(t)
			decideRecorded(t, d)
			var kept []sdklog.Record
			for _, r := range logs.records {
				if !skipEvents || r.EventName() == "" {
					kept = append(kept, r)
				}
			}
			got[d.name] = renderSignals(spans.Ended(), kept)
		})
	}
	return got
}

func TestFGADecisionRecording_IsWhatTheEngineExportsByDefault(t *testing.T) {
	got := recordDecisions(t, false)
	if os.Getenv("AIM_RECORD_FGA_DECISIONS") != "" {
		raw, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(fgaDecisionRecording, append(raw, '\n'), 0o644))
	}
	require.Equal(t, readFGADecisionRecording(t), got)
}

func readFGADecisionRecording(t *testing.T) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile(fgaDecisionRecording)
	require.NoError(t, err)
	var want map[string][]string
	require.NoError(t, json.Unmarshal(raw, &want))
	require.Len(t, want, len(recordedDecisions()))
	return want
}
