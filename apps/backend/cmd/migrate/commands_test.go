package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseArgsAcceptsEachCommand(t *testing.T) {
	cases := []struct {
		args []string
		want command
	}{
		{nil, command{name: commandUp}},
		{[]string{"up"}, command{name: commandUp}},
		{[]string{"status"}, command{name: commandStatus}},
		{[]string{"create", "add_column_to_agents"}, command{name: commandCreate, migrationName: "add_column_to_agents"}},
		{[]string{"help"}, command{name: commandHelp}},
		{[]string{"-h"}, command{name: commandHelp}},
		{[]string{"--help"}, command{name: commandHelp}},
	}
	for _, c := range cases {
		got, err := parseArgs(c.args)
		require.NoError(t, err, "%q", c.args)
		assert.Equal(t, c.want, got, "%q", c.args)
	}
}

func TestParseArgsRefusesWhatItCannotDo(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"down", "1"}, "migrate down is not available: the migrations in migrations/ have no down scripts"},
		{[]string{"down"}, "migrate down is not available"},
		{[]string{"force", "001"}, "migrate force is not available"},
		{[]string{"drop"}, "migrate drop is not available: the tool does not delete data"},
		{[]string{"frobnicate"}, `unknown command "frobnicate"`},
		{[]string{"up", "1"}, `migrate up takes no arguments, got "1"`},
		{[]string{"status", "now"}, `migrate status takes no arguments, got "now"`},
		{[]string{"create"}, "migrate create takes one argument"},
		{[]string{"create", "a", "b"}, "migrate create takes one argument"},
		{[]string{"create", "Add-Column"}, `migration name "Add-Column" must be lowercase letters and digits joined by underscores`},
		{[]string{"create", "../escape"}, `migration name "../escape" must be lowercase`},
		{[]string{"create", ""}, `migration name "" must be lowercase`},
	}
	for _, c := range cases {
		_, err := parseArgs(c.args)
		require.Error(t, err, "%q", c.args)
		assert.Contains(t, err.Error(), c.want, "%q", c.args)
	}
}

// runMain runs main() in a child copy of the test binary with the given
// arguments, from dir, with DATABASE_URL naming a port nothing listens on: a
// command that reached the database would fail to ping it.
func runMain(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainHelperProcess$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"AIM_MIGRATE_HELPER_PROCESS=1",
		"AIM_MIGRATE_HELPER_ARGS="+strings.Join(args, "\x1f"),
		"DATABASE_URL=postgres://aim@127.0.0.1:1/none?sslmode=disable&connect_timeout=2",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	} else {
		require.NoError(t, err)
	}
	return code, stdout.String(), stderr.String()
}

func TestMainHelperProcess(t *testing.T) {
	if os.Getenv("AIM_MIGRATE_HELPER_PROCESS") != "1" {
		t.Skip("runs main() for runMain")
	}
	os.Args = []string{"migrate"}
	if raw := os.Getenv("AIM_MIGRATE_HELPER_ARGS"); raw != "" {
		os.Args = append(os.Args, strings.Split(raw, "\x1f")...)
	}
	main()
	os.Exit(0)
}

func TestMainRefusesACommandBeforeConnecting(t *testing.T) {
	for _, args := range [][]string{{"down", "1"}, {"force", "001"}, {"drop"}, {"frobnicate"}, {"status", "now"}} {
		code, stdout, stderr := runMain(t, t.TempDir(), args...)
		assert.Equal(t, 2, code, "%q: stderr %s", args, stderr)
		assert.Empty(t, stdout, "%q", args)
		assert.Contains(t, stderr, "Usage: migrate [command]", "%q", args)
		assert.NotContains(t, stderr, "Failed to ping database", "%q: a refused command must not reach the database", args)
	}
}

func TestMainStatusReachesTheDatabase(t *testing.T) {
	code, _, stderr := runMain(t, t.TempDir(), "status")
	assert.Equal(t, 1, code, stderr)
	assert.Contains(t, stderr, "Failed to ping database")
}

func TestMainCreateNeedsNoDatabase(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "migrations"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "migrations", "001_initial_schema.sql"), []byte("SELECT 1;\n"), 0o644))

	code, stdout, stderr := runMain(t, dir, "create", "add_column_to_agents")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "Created "+filepath.Join("migrations", "002_add_column_to_agents.sql")+"\n", stdout)
	assert.FileExists(t, filepath.Join(dir, "migrations", "002_add_column_to_agents.sql"))
}

func TestCreateMigrationNumbersAfterTheHighestFile(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"001_initial_schema.sql", "009_b.sql", "010_c.sql", "V1__consolidated_schema.sql", "notes.txt", "README.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("SELECT 1;\n"), 0o644))
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "999_dir.sql"), 0o755))

	path, err := createMigration(dir, "add_column_to_agents")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "011_add_column_to_agents.sql"), path)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(content), "-- Migration 011: add column to agents\n"), string(content))

	migrations, err := readMigrationFiles(dir)
	require.NoError(t, err)
	assert.Equal(t, "011_add_column_to_agents.sql", migrations[len(migrations)-1].Filename, "the new file sorts last, so up applies it last")

	path, err = createMigration(dir, "add_index")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "012_add_index.sql"), path)
}

// The numbers 200 to 299 are reserved: the number after 199 is 300, and a
// folder that already holds a file numbered in the range gets 300 too.
func TestCreateMigrationSkipsTheReservedRange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing []string
		want     string
		header   string
	}{
		{"highest 198 writes 199", []string{"001_a.sql", "198_b.sql"}, "199_add_index.sql", "-- Migration 199: add index\n"},
		{"highest 199 writes 300", []string{"001_a.sql", "199_b.sql"}, "300_add_index.sql", "-- Migration 300: add index\n"},
		{"highest 300 writes 301", []string{"199_a.sql", "300_b.sql"}, "301_add_index.sql", "-- Migration 301: add index\n"},
		{"a folder holding 200 writes 300", []string{"001_a.sql", "200_b.sql"}, "300_add_index.sql", "-- Migration 300: add index\n"},
		{"a folder holding 250 and 299 writes 300", []string{"250_a.sql", "299_b.sql"}, "300_add_index.sql", "-- Migration 300: add index\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeMigrations(t, tc.existing...)
			path, err := createMigration(dir, "add_index")
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(dir, tc.want), path)
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(string(content), tc.header), string(content))
		})
	}
}

// Nothing changes below the reserved range: the file after 145 is 146, with
// the header the tool wrote before the range was reserved.
func TestCreateMigrationBelowTheReservedRangeIsUnchanged(t *testing.T) {
	dir := writeMigrations(t, "001_initial_schema.sql", "145_agent_revoked_at.sql")
	path, err := createMigration(dir, "add_column_to_agents")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "146_add_column_to_agents.sql"), path)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "-- Migration 146: add column to agents\n"+
		"--\n"+
		"-- `migrate up` applies this file once, in one transaction, and records it in\n"+
		"-- schema_migrations by file name. There is no down script: to reverse this\n"+
		"-- change, add another migration.\n\n", string(content))
}

// The usage text of create says the reserved range.
func TestUsageSaysTheReservedRange(t *testing.T) {
	var out bytes.Buffer
	printUsage(&out)
	var createLine string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "create <name>") {
			createLine = line
		}
	}
	require.NotEmpty(t, createLine, out.String())
	assert.Contains(t, createLine, fmt.Sprintf("%d to %d are reserved", reservedMigrationNumberFirst, reservedMigrationNumberLast))
	assert.Contains(t, createLine, fmt.Sprintf("%d is followed by %d", reservedMigrationNumberFirst-1, reservedMigrationNumberLast+1))
}

func TestCreateMigrationNeedsTheDirectory(t *testing.T) {
	_, err := createMigration(filepath.Join(t.TempDir(), "missing"), "x")
	require.Error(t, err)
}

func writeMigrations(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("SELECT 1;\n"), 0o644))
	}
	return dir
}

// The mock answers only the statements expected below, so a status that
// created a table or applied a migration fails on the unexpected statement.
func TestPrintStatusOnADatabaseWithoutTheTable(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery("SELECT to_regclass('schema_migrations') IS NOT NULL").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	dir := writeMigrations(t, "001_a.sql", "002_b.sql")
	var out bytes.Buffer
	require.NoError(t, printStatus(context.Background(), db, dir, &out))
	require.NoError(t, mock.ExpectationsWereMet())

	assert.Equal(t, "Migration files in "+dir+"/: 2\n"+
		"schema_migrations does not exist yet; `migrate up` creates it\n"+
		"Applied: 0\n"+
		"Pending: 2\n"+
		"  pending  001_a.sql\n"+
		"  pending  002_b.sql\n", out.String())
}

func TestPrintStatusListsPendingAndUnknownRecords(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery("SELECT to_regclass('schema_migrations') IS NOT NULL").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery("SELECT version FROM schema_migrations").
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow("001_a.sql").AddRow("002_b.sql").AddRow("001_a"))

	dir := writeMigrations(t, "001_a.sql", "002_b.sql", "003_c.sql")
	var out bytes.Buffer
	require.NoError(t, printStatus(context.Background(), db, dir, &out))
	require.NoError(t, mock.ExpectationsWereMet())

	assert.Equal(t, "Migration files in "+dir+"/: 3\n"+
		"Applied: 2 (last: 002_b.sql)\n"+
		"Pending: 1\n"+
		"  pending  003_c.sql\n"+
		"Recorded in schema_migrations with no file in "+dir+"/: 1\n"+
		"  recorded 001_a\n", out.String())
}

func TestPrintStatusWithEveryMigrationApplied(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery("SELECT to_regclass('schema_migrations') IS NOT NULL").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery("SELECT version FROM schema_migrations").
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow("002_b.sql").AddRow("001_a.sql"))

	dir := writeMigrations(t, "001_a.sql", "002_b.sql")
	var out bytes.Buffer
	require.NoError(t, printStatus(context.Background(), db, dir, &out))
	require.NoError(t, mock.ExpectationsWereMet())

	assert.Equal(t, "Migration files in "+dir+"/: 2\n"+
		"Applied: 2 (last: 002_b.sql)\n"+
		"Pending: 0\n", out.String())
}

// isPictograph reports whether r is one of the characters that
// sdk/python/tests/test_no_emoji_in_console_output.py keeps out of the Python
// SDK's console output: the same blocks and the same four code points.
func isPictograph(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) ||
		(r >= 0x2600 && r <= 0x27BF) ||
		(r >= 0x2B00 && r <= 0x2BFF) ||
		r == 0xFE0F || r == 0x2139 || r == 0x23F3 || r == 0x23F8
}

// The migrate command's status and error lines say what happened in words.
// Most of them are printed only against a live database, so main.go is read
// for every line that carries a mark, and the one error reachable without a
// database is checked as printed.
func TestMigrateMessagesCarryNoPictographs(t *testing.T) {
	src, err := os.ReadFile("main.go")
	require.NoError(t, err)
	var marked []string
	for i, line := range strings.Split(string(src), "\n") {
		if strings.IndexFunc(line, isPictograph) != -1 {
			marked = append(marked, fmt.Sprintf("main.go:%d: %s", i+1, strings.TrimSpace(line)))
		}
	}
	assert.Empty(t, marked, "lines of the migrate command that print a pictographic mark:\n%s", strings.Join(marked, "\n"))

	code, _, stderr := runMain(t, t.TempDir(), "status")
	assert.Equal(t, 1, code, stderr)
	assert.Contains(t, stderr, "Failed to ping database")
	assert.Equal(t, -1, strings.IndexFunc(stderr, isPictograph), "the error line carries a pictographic mark: %s", stderr)
}
