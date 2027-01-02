// Package docheaders holds the request headers the repository's Markdown
// tells a reader to send to AIM to the headers the backend reads.
//
// The package has no code the server runs. The header is the part of a
// documented curl command that carries the caller's identity: a header the
// server ignores, or an Authorization scheme it does not parse, is refused on
// the reader's first call with no hint that the name is the cause. The test
// reads both sides from source and compares them. No curl is run and nothing
// is sent.
//
// THE DOCUMENTS. Every .md, .mdx and .markdown file under the root of the
// repository. Left out are folders whose name starts with a dot (.git,
// .venv, .next) and the dependency, build and fixture folders leftOutDirs
// names (node_modules, dist, target, testdata and the like).
//
// THE COMMANDS. The curl commands in fenced code blocks, split into the words
// a shell would pass; a backslash at the end of a line joins it to the next,
// and a quoted word may run over lines. A header is what -H or --header
// gives in the form "Name: value". "Name:" with no value sends nothing and is
// not counted. A header that is not written in the command (a shell variable,
// @file) is a gap: nothing can be said for it.
//
// ADDRESSED TO AIM. A command is addressed to AIM when one of its URLs has a
// path under /api/. That is the rule of internal/curlbodydocs (the test of
// the JSON body keys), restated here because its reader returns only the
// commands that send a body and does not return their headers. The test
// holds the two readers together: every command that reader returns must be
// one this reader takes as addressed to AIM. The commands with headers that
// are left out are counted and logged.
//
// READ BY THE BACKEND. The non-test Go files under apps/backend, without
// testdata. A header's name is read, compared without regard to case, where
// one of these names it:
//
//   - a getter on the request's fiber.Ctx: c.Get(name), c.GetReqHeaders()[name]
//     and fiber.GetReqHeader(c, name);
//   - a lookup in the request's header table: c.Request().Header.Peek(name)
//     or PeekAll, also through c.RequestCtx();
//   - a call to a function that hands its name parameter to one of the two
//     above (a middleware's helper);
//   - a list of request headers: the []string a loop of such lookups ranges
//     over, and the AllowHeaders of the CORS configuration.
//
// The name may be a string literal, a constant of the backend, or the
// constant the HTTP framework has for the header (fiber.HeaderAuthorization).
// A name given only to c.Set, to an outgoing request or to a response's
// header table is not read. A getter on anything that is not a fiber.Ctx
// (url.Values, an *http.Request of a stand-in for another service, the
// response of an outgoing call) is not counted: the AIM server is a fiber
// application and reads its requests through fiber.Ctx.
//
// The test holds that the backend reads the name, not that the route of the
// command in question does.
//
// THE HTTP STACK. stackHeaders lists the headers the HTTP stack handles
// itself, each with its reason. They are not looked for in the source.
//
// AUTHORIZATION. The first word of an Authorization header's value is its
// scheme. It must be one the backend parses: in a function that reads the
// Authorization header, a word the header's value is compared with
// (parts[0] == "Bearer", a case of a switch) or tested for as a prefix
// (strings.HasPrefix, TrimPrefix, CutPrefix). The word is compared as the
// backend compares it: exactly, unless the source folds the case. A value
// with no scheme word is a gap.
//
// gaps.go lists the gaps the tree has today, one per line. The test fails for
// a gap the list does not hold and for a listed line that is no longer a gap.
// It also fails when it finds no curl command addressed to AIM at all.
package docheaders
