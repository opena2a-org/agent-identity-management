package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
)

// Step 5 of the authorization engine, the intent check, is not on the decision
// path: docs/server-features.md says so in its table of steps. The test below
// asks POST /api/v1/sdk-api/verifications while a NanoMind daemon that is up
// has taken the check and keeps its answer back. Were the decision to wait for
// the check, the route could answer only once the engine had given the daemon
// up, and the daemon's answer would reach no one. docs/claims.json names this
// test as the proof.

// heldDaemon is a NanoMind daemon that takes each intent check and answers it
// only once answer is called.
type heldDaemon struct {
	server    *httptest.Server
	asked     chan struct{}
	release   chan struct{}
	askedOnce sync.Once
	answering sync.Once
	checks    atomic.Int32
	answered  atomic.Int32
	abandoned atomic.Int32
}

func newHeldDaemon(t *testing.T) *heldDaemon {
	t.Helper()
	d := &heldDaemon{asked: make(chan struct{}), release: make(chan struct{})}
	d.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/infer" {
			http.NotFound(w, r)
			return
		}
		// With the body read, the server tells this handler when the engine
		// stops waiting for the answer.
		_, _ = io.Copy(io.Discard, r.Body)
		d.checks.Add(1)
		d.askedOnce.Do(func() { close(d.asked) })
		select {
		case <-d.release:
			// A verdict against the call: an attack class, with confidence.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"attackClass":"prompt_injection","confidence":0.99,"classification":"classified"}`))
			d.answered.Add(1)
		case <-r.Context().Done():
			d.abandoned.Add(1)
		}
	}))
	t.Cleanup(func() {
		d.answer()
		d.server.Close()
	})
	return d
}

// answer lets the daemon answer the checks it holds.
func (d *heldDaemon) answer() {
	d.answering.Do(func() { close(d.release) })
}

// recordedIntentChecks returns one attribute set for each series of the
// engine's fga.intent_checks counter, and the count of checks they hold.
func recordedIntentChecks(t *testing.T, reader sdkmetric.Reader) ([]attribute.Set, int64) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &collected))
	var series []attribute.Set
	var total int64
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "fga.intent_checks" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			require.True(t, ok, "fga.intent_checks is a counter")
			for _, point := range sum.DataPoints {
				series = append(series, point.Attributes)
				total += point.Value
			}
		}
	}
	return series, total
}

func TestVerificationRoute_AnswersWhileTheIntentDaemonStillHoldsItsCheck(t *testing.T) {
	// A critical capability: the default policy sends it to step 5.
	const capability = "payment:refund"

	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })

	daemon := newHeldDaemon(t)
	r := newRestrictionRoutes(t, func(engine *application.FGAEngine) { engine.SetDaemonURL(daemon.server.URL) })
	r.grant(t, capability)
	r.strictMode(t)

	// The route answers, and the daemon has answered nothing.
	code, body := r.verify(t, capability)
	require.Equal(t, fiber.StatusCreated, code, body)
	assert.Equal(t, "approved", body["status"])
	assert.NotContains(t, body, "denialReason")
	require.Zero(t, daemon.answered.Load(), "the daemon answers only once the route has")

	require.Len(t, r.audits, 1)
	assert.Equal(t, "ALLOW", r.audits[0].Metadata["fgaOutcome"])
	assert.Equal(t, fiveFGASteps, r.audits[0].Metadata["fgaStepsTriggered"], "step 5 was dispatched for this call")

	// The check was handed to the daemon, which is up and holds it.
	select {
	case <-daemon.asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the intent check never reached the daemon")
	}

	// The daemon answers now, after the decision, and the engine is still
	// there to take the answer: it had not given the daemon up to decide.
	daemon.answer()
	r.drain(t)
	assert.Equal(t, int32(1), daemon.checks.Load(), "one call, one intent check")
	assert.Equal(t, int32(1), daemon.answered.Load())
	assert.Zero(t, daemon.abandoned.Load(), "the engine stopped waiting for the daemon before the route answered")

	series, total := recordedIntentChecks(t, reader)
	require.Len(t, series, 1)
	assert.Equal(t, int64(1), total)
	recorded := func(key string) string {
		value, _ := series[0].Value(attribute.Key(key))
		return value.Emit()
	}
	assert.Equal(t, "classified", recorded("fga.intent_status"), "the daemon's answer was read and recorded, not timed out")
	assert.Equal(t, "disagree", recorded("fga.intent_agreement"), "the verdict was against the call the route had already approved")
	assert.Equal(t, "async", recorded("fga.intent_mode"))
	assert.Equal(t, "false", recorded("fga.intent_blocked"))

	// The verdict against that call changes no later decision either.
	code, body = r.verify(t, capability)
	require.Equal(t, fiber.StatusCreated, code, body)
	assert.Equal(t, "approved", body["status"])
}
