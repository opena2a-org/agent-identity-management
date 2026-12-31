package curlquerydocs

// gap is one query parameter a document shows on a request URL that the
// route's handler does not read, or one whose route or handler cannot be
// found.
type gap struct {
	file   string // the Markdown file, as a path from the root of the repository
	line   int    // the line (1-based) the curl command or the request line starts on
	method string // the method the document gives, or the one curl would choose
	path   string // the documented path; a variable or placeholder segment is written :param
	param  string // the query parameter's name
	why    string // what the reader gets instead, in one line; for the reader, not matched
}

// knownGaps lists the gaps the Markdown has today. Mend the document or the
// handler, then delete the entry: the test fails for an entry that is no
// longer a gap, and for a gap that is not listed here.
var knownGaps = []gap{}
