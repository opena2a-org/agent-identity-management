package sqlnamecheck

// gap is one name the backend's SQL uses that the migrations do not leave
// standing: the Go file that holds the statement, as a path from apps/backend,
// and the name.
type gap struct {
	file string
	name string
}

// tableGaps lists the tables the backend's SQL names that no migration leaves
// standing. Mend the code or add the migration, then delete the entry: the
// test fails for an entry that is no longer a mismatch.
var tableGaps = []gap{
	{"internal/application/detection_service.go", "sdk_installations"},
	{"internal/application/detection_service.go", "security_alerts"},
	{"internal/application/fga_engine.go", "agent_security_contexts"},
	{"internal/infrastructure/repository/security_repository.go", "security_incidents"},
	{"internal/infrastructure/repository/security_repository.go", "security_scans"},
	{"internal/infrastructure/repository/security_repository.go", "security_threats"},
}

// insertColumnGaps lists the columns the backend's inserts name that the
// migrations do not leave on the table. The name is written table.column.
var insertColumnGaps = []gap{}
