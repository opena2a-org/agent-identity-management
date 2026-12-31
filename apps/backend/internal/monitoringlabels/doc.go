// Package monitoringlabels holds the label names the queries under
// infrastructure/monitoring use to the labels the backend declares for the
// metric each is used with.
//
// The package has no code the server runs. A panel or an alert rule that
// filters or groups on a label the backend never sets for that metric shows
// nothing, or never fires, and says nothing about it. The test reads both
// sides and compares them. Nothing is run: no server, no network, no clock.
//
// The package monitoringnames holds the metric names of the same queries to
// the names the backend registers. A query on a metric no backend source
// registers is that package's matter: this one counts its label uses and sets
// them aside.
//
// The declared labels are read from the non-test Go files under apps/backend
// with go/parser: the label list of every Vec constructor of the Prometheus
// client, the ConstLabels of its options, and the labels of every NewDesc. A
// registration the scan cannot read is listed by file and line and fails the
// test.
//
// The label uses are read from every expr of the JSON and YAML files under
// infrastructure/monitoring: the matchers of a selector, the by and without
// clauses around it, and the labels a legend or an alert's annotations name.
//
// gaps.go lists the uses of a label the backend does not declare for the
// metric. The test fails for a gap the list does not hold and for a listed
// entry that is no longer a gap, so the list can only shrink.
package monitoringlabels
