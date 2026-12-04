package atc

// What a program that writes a revocation list needs of the list client's
// reader: its bound on the entries of a list, and the canonical (RFC 8785)
// form of a string, the form the signature of a list is checked over.

// MaxRevocationListEntries is the most entries the list client accepts in one
// list. MaxRevocationListBytes, beside it, bounds the body.
const MaxRevocationListEntries = maxCRLEntries

// AppendCanonicalString appends s to out as the canonical form writes a
// string.
func AppendCanonicalString(out []byte, s string) []byte { return appendCanonicalString(out, s) }
