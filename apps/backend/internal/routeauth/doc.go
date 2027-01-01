// Package routeauth holds one rule for the whole server: a request reaches a
// registered route's handler only after one of the server's authentication
// middlewares has identified the caller, or the route is named in the list
// in listed_routes_test.go with a reason.
//
// The package has no code the server runs. Its test reads cmd/server as
// source with go/parser and runs nothing: no server, no database, no
// network. The test that holds a role on every write route, in cmd/server,
// walks the mounted app; that walk is in package main and cannot be imported
// here, so this one reads the same registrations from the source, for every
// method.
//
// The reader starts at each function that builds a Fiber app and follows the
// registration in the order the source makes it: a group and its prefix, a
// middleware mounted on a prefix, a route and the middlewares on its own
// line, a function handed a router, a middleware handed on through a
// parameter or a struct of dependencies. Fiber runs a request through its
// handlers in the order they were registered, so a middleware mounted on a
// prefix stands before a route only when it was mounted first, and the
// reader decides it so. A route counts as authenticated when one of the
// middlewares named in authenticationMiddleware stands before it on every
// registration of it.
//
// What it does not read: a HEAD route, which Fiber derives from a GET with
// the GET's chain; and a check a handler makes itself. A route whose handler
// identifies its caller with no middleware before it is in the list, with
// that for its reason.
//
// A middleware mounted under a condition (an arm of an if or a switch, a
// loop's body, a function literal, or what follows an early return) stands
// before a route only when the route is registered under that same
// condition: mounted only sometimes, it authenticates nothing that is always
// there.
//
// A registration the reader cannot follow fails the test by file and line;
// it is never passed over. The reader accounts for every use of a router's
// name: a router handed to a method, to another package's function or to a
// function kept in a variable, kept in a struct or a field, built without a
// name, or used by a method the reader does not know, is named as a
// problem, and so is a function that takes a router and was never reached.
// The two registrations made out of a table, and the wrappers of
// agent_bound_routes.go, are read for what they do and held to the calls
// and returns they had when the reader was written.
//
// A route read as open and found, by reading its handler, to serve or
// change stored data with no reason in the source is listed with a reason
// that starts with gap, and audit_cases_test.go holds it to that word for
// as long as it stays open.
package routeauth
