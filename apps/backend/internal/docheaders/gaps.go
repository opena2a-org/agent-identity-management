package docheaders

// gap is one header a curl command of the Markdown sends to AIM that the
// backend does not read, or one Authorization scheme it does not parse.
type gap struct {
	file   string // the Markdown file, as a path from the root of the repository
	line   int    // the line (1-based) the header's -H or --header option stands on
	header string // the header's name as the document writes it
	reason string // what the reader gets, in a few words; for the reader, not matched
}

// knownGaps lists the gaps the Markdown has today, one per line:
//
//	{"docs/guides/EXAMPLE.md", 12, "X-Example-Key", "the backend reads X-API-Key; this name is ignored"},
//
// Mend the document or the backend, then delete the line: the test fails for
// a line that is no longer a gap, and for a gap that is not listed here.
var knownGaps = []gap{}
