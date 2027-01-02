// Package docresponsekeys holds the response examples of the API pages to
// the JSON keys the server can write.
//
// A reader who writes code against a response example reads a field by the
// name the page shows. A name the server never sends gives them a null and no
// error. The scanner here reads two things from source, starting no server:
//
//   - the fenced JSON blocks that docs/API.md and the Markdown under docs/api
//     present as a response, and every object key in them at every depth
//     (markdown.go, which says how the pages mark a response, and
//     jsonkeys.go),
//   - the keys the backend's Go source can emit: the name in a struct field's
//     json tag, and a string key of a map, in a literal or set on the map by
//     name. The source read is the server's: the non-test files of cmd/server
//     and of every package of the backend it is built from (gosource.go).
//
// A documented key that is none of those is a gap. Keys under a value the
// page presents as free-form are left out by the one rule of scan.go. The
// gaps the pages have today are listed in the test, which fails on one that
// is not listed and on a listed one that is gone.
//
// The check is of the name, not of the route: a key is held when any type or
// map of the backend carries it, whichever answer it belongs to. So it finds
// a name the server has nowhere, and does not find a name one answer borrows
// from another. Names are compared exactly, case included.
//
// Nothing in the server imports this package.
package docresponsekeys
