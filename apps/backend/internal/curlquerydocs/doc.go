// Package curlquerydocs holds the query parameters the Markdown's request
// URLs send to what the handler of each route reads.
//
// The package has no code the server runs. A reader who copies a documented
// URL with a filter, a page size or a sort key the handler never reads gets
// the unfiltered or default answer and no error. The test reads both sides
// and compares them. Nothing is run and nothing is sent.
//
// THE DOCUMENTS. The tracked Markdown files the curl tests of the TypeScript
// SDK walk (sdk/typescript/tests/markdown-curl-headers.test.ts and
// markdown-curl-query-params.test.ts): those at the root of the repository
// and under docs/, examples/, sdk/, infrastructure/, apps/ and tests/,
// without node_modules and build output.
//
// THE URLS. Two ways a document shows a request are read:
//
//   - a curl command in a shell block or in an inline code span, with
//     continued lines joined; its URL's query string, and its data where -G
//     turns the data into one. The method is the one -X gives, or the one
//     curl would choose.
//   - a request line: a method followed by a path with a query string, with
//     or without a host in front, wherever it stands (prose, a table, a
//     block), as docs/API.md and the files under docs/api write them.
//
// A URL is kept when its path is under /api/ or is one the server registers,
// such as /.well-known/agent.json. A variable or placeholder segment of the
// path ($ID, {id}, <id>, :id) is written :param.
//
// THE ROUTE. Method and path are matched to the routes apps/backend/cmd/server
// registers, read from its source; a path parameter of the route matches any
// one segment, and the match with the most written segments is taken.
//
// THE READS. The route's handler expression is followed to its function. The
// names it reads are those of c.Query("name"), fiber.Query[T](c, "name"),
// c.Bind().Query(&v) and c.QueryParser(&v) (the struct's `query` names,
// matched without regard to case), in the handler and in the functions it
// hands its fiber.Ctx to (a name passed as an argument is followed, so a
// shared helper for paging counts). Middleware is not the handler and is not
// counted. These are the rules of
// sdk/typescript/tests/typescript-sdk-request-query-params.test.ts, repeated
// here in Go.
//
// gaps.go lists the parameters documented today that the handler does not
// read, and the URLs whose route or handler cannot be found. The test fails
// for a gap the list does not hold and for a listed gap that is no longer
// found, so the list can only shrink. It also fails when it finds no
// documented URL with a query string at all.
package curlquerydocs
