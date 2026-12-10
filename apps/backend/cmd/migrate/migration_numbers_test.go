package main

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sharedMigrationNumbers lists the one number two released migrations share.
// Both runners key a migration by its full file name, so renaming either file
// would apply it again on every database that recorded it under this name.
var sharedMigrationNumbers = map[string][]string{
	"032": {"032_add_changed_by_to_trust_score_history.sql", "032_sync_trust_scores.sql"},
}

// Every migration file starts with a number no other file uses. Two files with
// one number both apply, but their order then rests on the rest of the name.
func TestMigrationNumbersAreUnique(t *testing.T) {
	requirePublicRepositoryFiles(t)

	migrations, err := readMigrationFiles(filepath.Join("..", "..", "migrations"))
	require.NoError(t, err)
	require.NotEmpty(t, migrations, "the scan must find the migrations directory")

	byNumber := make(map[string][]string)
	for _, m := range migrations {
		number, _, ok := strings.Cut(m.Filename, "_")
		require.True(t, ok && number != "" && strings.Trim(number, "0123456789") == "",
			"%s: a migration file name starts with its number and an underscore", m.Filename)
		byNumber[number] = append(byNumber[number], m.Filename)
	}
	require.Contains(t, byNumber, "032", "the scan must see the shared pair, so a pass is not a scan that matched nothing")

	for number, names := range byNumber {
		if len(names) == 1 {
			continue
		}
		sort.Strings(names)
		assert.Equal(t, sharedMigrationNumbers[number], names,
			"migration number %s is used by %d files; give the newer file the next free number", number, len(names))
	}
}

// reservedMigrationFileNames returns the names whose leading number is in the
// reserved range, in the order given. A name that does not start with a number
// and an underscore is not a numbered migration and is never returned.
func reservedMigrationFileNames(names []string) []string {
	var reserved []string
	for _, name := range names {
		number, _, ok := strings.Cut(name, "_")
		if !ok || number == "" || strings.Trim(number, "0123456789") != "" {
			continue
		}
		n, err := strconv.Atoi(number)
		if err != nil {
			continue
		}
		if migrationNumberReserved(n) {
			reserved = append(reserved, name)
		}
	}
	return reserved
}

func TestMigrationNumberReserved(t *testing.T) {
	for _, tc := range []struct {
		number int
		want   bool
	}{
		{199, false},
		{200, true},
		{250, true},
		{299, true},
		{300, false},
		{0, false},
		{145, false},
	} {
		assert.Equal(t, tc.want, migrationNumberReserved(tc.number), "number %d", tc.number)
	}
}

func TestReservedMigrationFileNamesReturnsTheNamesInTheRange(t *testing.T) {
	names := []string{
		"199_c.sql",
		"200_a.sql",
		"299_b.sql",
		"300_d.sql",
		"notes.sql",
		"V1__consolidated_schema.sql",
	}
	assert.Equal(t, []string{"200_a.sql", "299_b.sql"}, reservedMigrationFileNames(names))
	assert.Empty(t, reservedMigrationFileNames(nil))
}

// No migration file this repository ships is numbered in the reserved range.
// `migrate create` never writes one there; this holds a file added by hand.
func TestNoMigrationFileIsNumberedInTheReservedRange(t *testing.T) {
	requirePublicRepositoryFiles(t)

	migrations, err := readMigrationFiles(filepath.Join("..", "..", "migrations"))
	require.NoError(t, err)
	require.NotEmpty(t, migrations, "the scan must find the migrations directory")

	names := make([]string, 0, len(migrations))
	for _, m := range migrations {
		names = append(names, m.Filename)
	}
	for _, shared := range sharedMigrationNumbers["032"] {
		require.Contains(t, names, shared, "the scan must see the shared pair, so a pass is not a scan that matched nothing")
	}

	for _, name := range reservedMigrationFileNames(names) {
		assert.Fail(t, "a migration file is numbered in the reserved range",
			"%s: numbers %d to %d are reserved; give the file the next free number, %d or above",
			name, reservedMigrationNumberFirst, reservedMigrationNumberLast, reservedMigrationNumberLast+1)
	}
}
