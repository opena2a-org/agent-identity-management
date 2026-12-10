// Package ext is the root of the extension points: the named places where a
// build made in another module adds behaviour to the server without copying
// a file of it. The design is docs/design/extension-points.md at the
// repository's root.
//
// The rules of the tree. The test in architecture_test.go holds the import
// rule; the others are kept by review.
//
//   - The tree is public. Another module may import any package under it.
//     The rest of this module is not written to be imported from outside.
//   - A point is a small interface in a package of its own under ext, such as
//     ext/health. A point's package imports nothing under this module's
//     internal tree and nothing of the server, which is this module's cmd
//     tree. Test files are held to the same rule.
//   - Only the entry, ext/server, may import under internal. A later step of
//     the design adds it.
//   - An extension is a Go value with a name. The name is lower-case letters,
//     digits and hyphens. Two extensions of one name are refused at startup:
//     the server names the extension and the reason, and does not start.
//   - An extension takes part in a point by implementing that point's
//     interface. One that implements nothing adds nothing, and nothing an
//     extension adds can be required.
//   - The sample, ext/sample, is neutral. It shows each point with fixed
//     values and names no deployment, no product and no outside service.
//   - A breaking change to a point is named in the changelog and waits for a
//     major version. A change that leaves every extension compiling and
//     behaving as before may land in any version.
package ext
