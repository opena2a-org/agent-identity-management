// Package envdocs holds the settings a person who self-hosts the server is
// shown against the settings the code reads.
//
// The package has no code the server runs. Its tests read the two example
// files at the repository's root, .env.example and .env.quickstart, the
// Markdown at the root and under docs/, and the tree's own files. Nothing is
// run: no database, no network, no clock.
//
// TestEnvExampleNamesAreRead requires that every variable the two example
// files assign, commented-out assignments included, is named by at least one
// file of the repository that is neither Markdown nor one of the two: a
// setting nothing names does nothing for the person who sets it.
//
// TestEnvBackendNamesAreDocumented requires that every variable the non-test
// Go source under apps/backend reads from the environment by a fixed name is
// named in one of the two example files or in a Markdown file at the root or
// under docs/: a setting no file names cannot be found without reading the
// source.
//
// names.go reads the files. The test file lists today's gaps, each with the
// file that shows it. A test fails for a gap its list does not hold and for a
// listed entry that is no longer a gap, so the lists can only shrink.
package envdocs
