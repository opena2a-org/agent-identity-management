// Package curlbodydocs holds the JSON bodies of the curl commands in the
// repository's Markdown to the request types the server's handlers parse.
//
// A reader who copies a curl command whose body has a misspelt or renamed key
// sends a request the server accepts without that field, or refuses with an
// error that names something else. The scanner here reads three things from
// source, starting no server:
//
//   - the curl commands in fenced code blocks that send a body to a path
//     under /api/ (markdown.go),
//   - the routes the server registers and the handler each one ends in, from
//     the Go source of the package that mounts them (routes.go),
//   - the type each handler parses the request body into, and the JSON names
//     of its fields (bodytype.go).
//
// A top-level key of a curl body that is not a JSON field name of the type is
// a mismatch. A command whose body, route or body type cannot be read is not
// passed silently: it is reported as unread, with the reason. The mismatches
// and the unread commands the tree has today are listed in gaps.go, and the
// test fails on any that is not listed and on any listed one that is gone.
//
// Names are compared exactly as written. encoding/json would also take a key
// that differs from a field name only in case; a document that relies on
// that is reported.
//
// Nothing in the server imports this package.
package curlbodydocs
