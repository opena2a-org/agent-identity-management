// Package monitoringnames holds the metric names the files under
// infrastructure/monitoring query to the names the backend registers.
//
// The package has no code the server runs. A dashboard panel that queries a
// metric nobody registers shows nothing, and an alert rule on it never fires;
// neither says so. The test reads both sides and compares them. Nothing is
// run: no server, no network, no clock.
//
// The registered names are read from the non-test Go files under apps/backend
// with go/parser: every options literal of the Prometheus client (CounterOpts,
// GaugeOpts, HistogramOpts, SummaryOpts, UntypedOpts, Opts) wherever it
// stands, with Namespace, Subsystem and Name joined as the client's
// BuildFQName joins them; every NewDesc; and every OpenTelemetry instrument.
// A name may be a string, a constant, a sum of them, a BuildFQName call, or a
// parameter of a helper, which is read at each call of the helper. A name the
// scan cannot bring to a constant string is listed by file and line and fails
// the test.
//
// The queried names are read from every expr of the JSON and YAML files under
// infrastructure/monitoring: dashboard panels, alert rules and recording
// rules. A target that asks the log store, not the metric store, is left out
// and counted.
//
// gaps.go lists the queried names no source registers, and the queried names
// that are not the backend's own. The test fails for a queried name neither
// list holds and for a listed entry that is no longer needed, so the lists can
// only shrink.
package monitoringnames
