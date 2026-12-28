// Package gofmtcheck holds the backend's Go files to the formatting gofmt
// gives them.
//
// The package has no code the server runs. Its test walks apps/backend as
// gofmt does when given that folder, reads every Go file it finds, tests and
// testdata included, and requires that go/format, which formats as gofmt
// does, leaves the file as it is. Nothing is rewritten: a file that fails is
// named, and gofmt -w on it is the fix.
//
// The files under the folders listed in leftOut are not read.
package gofmtcheck
