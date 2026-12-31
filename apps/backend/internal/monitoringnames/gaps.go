package monitoringnames

// gap is one metric name a monitoring file queries that no backend source
// registers: the file, as a path from the root of the repository, the name as
// the query writes it, and the reason in one line.
type gap struct {
	file string
	name string
	why  string
}

// knownGaps lists the queried names no source registers. Mend the query or
// register the metric, then delete the entry: the test fails for an entry
// that is no longer a mismatch.
var knownGaps = []gap{
	{
		"infrastructure/monitoring/grafana/dashboards/aim-overview.json",
		"http_requests_total",
		"the request rate and error rate panels read it; the backend registers aim_http_requests_total",
	},
	{
		"infrastructure/monitoring/grafana/dashboards/aim-overview.json",
		"http_request_duration_seconds_bucket",
		"the response time panel reads it; the backend registers the histogram aim_http_request_duration_seconds",
	},
}

// foreign is one queried metric name that is not the backend's to register:
// another program exports it, or the monitoring server makes it itself.
type foreign struct {
	name string
	why  string
}

// notTheBackends lists the queried names that are not the backend's own. The
// test fails for an entry no query uses and for one the backend registers.
var notTheBackends = []foreign{
	{
		"pg_stat_database_numbackends",
		"a postgres_exporter metric; no file in the tree deploys that exporter, prometheus.yml scrapes the database port",
	},
	{
		"redis_memory_used_bytes",
		"a redis_exporter metric; no file in the tree deploys that exporter, prometheus.yml scrapes the Redis port",
	},
}
