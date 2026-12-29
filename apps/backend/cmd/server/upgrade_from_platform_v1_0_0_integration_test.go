//go:build integration

package main

import (
	"database/sql"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// platform100Tag is the tag of the newest platform release before this one.
const platform100Tag = "platform-v1.0.0"

// platform100TagMigrations returns the migration files the platform-v1.0.0
// tag carries, by file name, read from the tag by git. A 1.0.0 database was
// migrated with these bytes: some of the files have been edited on main since
// the tag, and the tree's copy is not what a 1.0.0 server applied. The test is
// skipped in a checkout that does not hold the tag (a shallow clone).
func platform100TagMigrations(t *testing.T, root string) map[string][]byte {
	t.Helper()
	git := func(args ...string) ([]byte, error) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...) //nolint:gosec // G204: fixed arguments and the repository's own paths
		return cmd.Output()
	}
	if _, err := git("rev-parse", "--verify", "--quiet", platform100Tag+"^{commit}"); err != nil {
		t.Skipf("this checkout does not hold the tag %s (git fetch --tags brings it); skipping the upgrade test", platform100Tag)
	}
	listing, err := git("ls-tree", "--name-only", platform100Tag, "apps/backend/migrations/")
	require.NoError(t, err, "git ls-tree of %s failed", platform100Tag)
	files := map[string][]byte{}
	for _, p := range strings.Fields(string(listing)) {
		if !strings.HasSuffix(p, ".sql") {
			continue
		}
		content, err := git("show", platform100Tag+":"+p)
		require.NoError(t, err, "git show %s:%s failed", platform100Tag, p)
		files[path.Base(p)] = content
	}
	return files
}

// recordedMigrations returns the versions schema_migrations holds, sorted.
func recordedMigrations(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT version FROM schema_migrations ORDER BY version`)
	require.NoError(t, err)
	defer rows.Close()
	var recorded []string
	for rows.Next() {
		var version string
		require.NoError(t, rows.Scan(&version))
		recorded = append(recorded, version)
	}
	require.NoError(t, rows.Err())
	sort.Strings(recorded)
	return recorded
}

// A database at the schema of platform-v1.0.0 takes every later migration at
// the server's start, without an error and without a step by hand.
//
// The database is an empty one, made as the first administrator seed test
// makes its own. The start-up migration step first runs over the migration
// files of the 1.0.0 tag, read from the tag by git, so the database holds the
// schema, the rows and the schema_migrations names a 1.0.0 server left. The
// same step then runs over the migration files of the tree, as the first start
// of this release does. It must apply every file the tag does not carry, in
// the order the runner sorts them, and a start after that must apply nothing.
//
// Build-tag gated: requires TEST_DATABASE_URL, a postgres:// URL for a role
// that may create a database, and a checkout that holds the tag.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestRunMigrations_Platform100DatabaseTakesEveryLaterMigration ./cmd/server/...
func TestRunMigrations_Platform100DatabaseTakesEveryLaterMigration(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping the upgrade from platform-v1.0.0 test")
	}
	root := aim03RepoRoot(t)
	tagged := platform100TagMigrations(t, root)
	require.Len(t, tagged, platform100Migrations, "the tag %s does not carry %d migration files", platform100Tag, platform100Migrations)

	shipped := filepath.Join(root, "apps", "backend", "migrations")
	entries, err := os.ReadDir(shipped)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	carried, later := platform100UpgradeMigrations(names)
	require.Len(t, carried, platform100Migrations, "a migration file was added among the ones the 1.0.0 tag carries")
	for _, name := range carried {
		require.Contains(t, tagged, name, "the tree carries %s among the 1.0.0 migrations and the tag does not", name)
	}
	require.NotEmpty(t, later, "the tree carries no migration after %s", platform100LastMigration)

	db := emptySeedTestDatabase(t)

	// The 1.0.0 schema: the tag's files, applied by the start-up step.
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "migrations"), 0o755))
	for name, content := range tagged {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "migrations", name), content, 0o644))
	}
	t.Chdir(dir)
	require.NoError(t, runMigrations(db), "the migrations of %s did not apply to an empty database", platform100Tag)
	require.Equal(t, carried, recordedMigrations(t, db), "the database is not at the schema of %s", platform100Tag)

	// The first start of this release: the tree's files over that database.
	for _, name := range names {
		content, err := os.ReadFile(filepath.Join(shipped, name)) //nolint:gosec // G304: the repository's own migrations
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "migrations", name), content, 0o644))
	}
	require.NoError(t, runMigrations(db),
		"a database at the schema of %s did not take the %d later migrations, %s to %s",
		platform100Tag, len(later), later[0], later[len(later)-1])
	want := append(append([]string{}, carried...), later...)
	sort.Strings(want)
	require.Equal(t, want, recordedMigrations(t, db), "schema_migrations does not record each migration file of the tree once")

	// A start after the upgrade finds nothing to apply.
	require.NoError(t, runMigrations(db))
	require.Equal(t, want, recordedMigrations(t, db), "a second start changed schema_migrations")
}
