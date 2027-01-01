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
// A registration the reader cannot follow fails the test by file and line.
// The reader accounts for every use of a router's name: a router handed to
// a method, to another package's function or to a function kept in a
// variable, kept in a struct or a field, built without a name, or used by a
// method the reader does not know, is named as a problem, and so is a
// function that takes a router and was never reached.
//
// It reads a registration only where it is a statement of its own. Fiber's
// registering methods answer with the router, so a call made on what
// another answers with (v1.Use(x).Get(p, h)) registers too, and so does one
// on a name taken from such an answer: each is named, and so is a
// registration that is deferred or run with go, which does not happen where
// it stands.
//
// Use takes a string among its arguments, wherever it stands, for the path
// it mounts on, and a []string for several. The reader has no types, so in
// a Use that mounts an authentication middleware every other argument must
// be a path it can read; one it cannot read is named, and that Use counts
// for nothing. A second middleware goes in a Use of its own.
//
// A name is read for one value. A path behind a name the function itself
// gives a value is not read, whether the name hides a constant or replaces
// what the caller handed over; a struct of middlewares given a value twice,
// or changed by a field, authenticates nothing; a router's name given a
// second router is named as a problem.
// The two registrations made out of a table, and the wrappers of
// agent_bound_routes.go, are read for what they do and held to the calls
// and returns they had when the reader was written.
//
// A route read as open and found, by reading its handler, to serve or
// change stored data with no reason in the source is listed with a reason
// that starts with gap, and audit_cases_test.go holds it to that word for
// as long as it stays open.
package routeauth
