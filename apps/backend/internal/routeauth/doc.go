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
// A registration the reader cannot follow fails the test by file and line;
// it is never passed over. The two registrations made out of a table are
// read for what they do and held to the calls they had when the reader was
// written.
package routeauth
