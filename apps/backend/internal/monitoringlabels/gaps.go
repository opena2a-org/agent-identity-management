package monitoringlabels

// gap is one label a monitoring query uses with a metric the backend
// registers without it: the file, as a path from the root of the repository;
// where in the file, as the test names it ("panel " and the panel's title,
// "rule " and the rule's name, or "query " and the expression when it stands
// in neither); the metric as the query writes it; the label; and the reason
// in one phrase.
type gap struct {
	file   string
	where  string
	metric string
	label  string
	why    string
}

// knownGaps lists the gaps found. Mend the query or declare the label, then
// delete the entry: the test fails for an entry that is no longer a gap.
//
// It is empty today, and not because the dashboard is sound. The only file
// with queries, grafana/dashboards/aim-overview.json, names two metrics of the
// backend, http_requests_total and http_request_duration_seconds_bucket, and
// the backend registers neither under that name: both stand in the list of
// monitoringnames. Their labels (job, status, and method and path in the
// legends) are counted and set aside until the names are mended; from then on
// this test holds them to the labels of the metric the query names.
var knownGaps = []gap{}
