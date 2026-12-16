// Package sqlnamecheck holds the backend's own SQL against the schema the
// migrations leave standing.
//
// The package has no code the server runs. Its tests read the migration files
// under apps/backend/migrations in the order the migration tool applies them
// and work out the tables and their columns as they stand after the last one.
// They then read the string literals of the non-test Go files under
// apps/backend/internal, take the SQL statements in them, and require that
// every table a statement names, and every column an insert lists, is one the
// migrations create. Nothing is run: no database, no network, no clock.
//
// A statement whose table or column name is built at run time is left out and
// counted, never guessed. The table the migration runners (cmd/migrate and
// cmd/server) create to record applied migrations is read from their source,
// since it stands after the migrations though no migration file creates it.
//
// TestReaderOnSamples holds the two readers against the samples under
// testdata, which no program applies or runs.
//
// gaps.go lists the names the code uses today that the migrations do not
// create. The tests fail for a mismatch the list does not hold and for a listed
// entry that is no longer a mismatch, so the list can only shrink.
package sqlnamecheck
