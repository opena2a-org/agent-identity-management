package curlquerydocs

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The tests run in this package's directory,
// apps/backend/internal/curlquerydocs.
const repoDir = "../../../.."

// ---------------------------------------------------------------------------
// The documents
// ---------------------------------------------------------------------------

var (
	// Folders of installed packages and build output, at any depth.
	leftOutDir = regexp.MustCompile(`(^|/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)/`)
	walked     = regexp.MustCompile(`(?i)^(?:[^/]+|(?:docs|examples|sdk|infrastructure|apps|tests)/.+)\.(?:md|markdown|mdx)$`)
)

// trackedFiles lists the files git tracks under the pathspecs that exist in
// the working tree, as paths from the root of the repository.
func trackedFiles(t *testing.T, pathspecs ...string) []string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"ls-files", "-z", "--cached", "--"}, pathspecs...)...)
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	seen := map[string]bool{}
	var files []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" || seen[p] {
			continue
		}
		if _, err := os.Stat(filepath.Join(repoDir, filepath.FromSlash(p))); err != nil {
			continue
		}
		seen[p] = true
		files = append(files, p)
	}
	sort.Strings(files)
	return files
}

func readFile(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(file)))
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	return string(data)
}

// ---------------------------------------------------------------------------
// Shell blocks and shell words
// ---------------------------------------------------------------------------

var (
	shellTags  = map[string]bool{"": true, "bash": true, "sh": true, "shell": true, "console": true, "zsh": true}
	fenceOpen  = regexp.MustCompile("^\\s*(`{3,}|~{3,})\\s*([A-Za-z0-9_+-]*)")
	fenceClose = regexp.MustCompile("^\\s*(`{3,}|~{3,})\\s*$")
	curlSpan   = regexp.MustCompile("`([^`]*\\bcurl\\s[^`]*)`")
)

// block is a shell text of a document; firstLine is the line (1-based) of the
// document its first line stands on.
type block struct {
	firstLine int
	text      string
}

// shellBlocks gives the shell blocks of the document, at any indentation, and
// its inline code spans that hold a curl command.
func shellBlocks(markdown string) []block {
	var blocks []block
	lines := strings.Split(markdown, "\n")
	for i := 0; i < len(lines); {
		open := fenceOpen.FindStringSubmatch(lines[i])
		if open == nil {
			for _, span := range curlSpan.FindAllStringSubmatch(lines[i], -1) {
				blocks = append(blocks, block{i + 1, span[1]})
			}
			i++
			continue
		}
		fence, tag := open[1], strings.ToLower(open[2])
		var body []string
		i++
		first := i + 1
		for i < len(lines) {
			c := fenceClose.FindStringSubmatch(lines[i])
			if c != nil && c[1][0] == fence[0] && len(c[1]) >= len(fence) {
				break
			}
			body = append(body, lines[i])
			i++
		}
		i++
		if shellTags[tag] {
			blocks = append(blocks, block{first, strings.Join(body, "\n")})
		}
	}
	return blocks
}

// word is one shell word. A nil *word in a token list is where a command ends.
type word struct {
	text   string
	line   int    // 0-based, within the block
	quoted int    // number of quoted segments
	plain  string // the text outside quotes
}

var heredocOpen = regexp.MustCompile(`^<<-?[ \t]*(['"]?)([A-Za-z_][A-Za-z0-9_]*)(['"]?)`)

func tokenize(src string) []*word {
	// Join continued lines, keeping the line each remaining character stood on.
	var sb strings.Builder
	var lineOf []int
	line := 0
	for k := 0; k < len(src); k++ {
		if src[k] == '\\' && strings.HasPrefix(src[k+1:], "\n") {
			k++
			line++
			continue
		}
		if src[k] == '\\' && strings.HasPrefix(src[k+1:], "\r\n") {
			k += 2
			line++
			continue
		}
		sb.WriteByte(src[k])
		lineOf = append(lineOf, line)
		if src[k] == '\n' {
			line++
		}
	}
	s := sb.String()

	var toks []*word
	var heredocs []string
	var cur *word
	flush := func() {
		if cur != nil {
			toks = append(toks, cur)
		}
		cur = nil
	}
	i := 0
	for i < len(s) {
		c := s[i]
		if strings.IndexByte("\n;|&()", c) >= 0 {
			flush()
			toks = append(toks, nil)
			i++
			if c == '\n' {
				// The bodies of here-documents are not commands: skip them.
				for _, end := range heredocs {
					for i < len(s) {
						nl := strings.IndexByte(s[i:], '\n')
						stop := len(s)
						next := len(s)
						if nl >= 0 {
							stop, next = i+nl, i+nl+1
						}
						text := s[i:stop]
						i = next
						if strings.TrimSpace(text) == end {
							break
						}
					}
				}
				heredocs = nil
			}
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			flush()
			i++
			continue
		}
		if c == '#' && cur == nil {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		if strings.HasPrefix(s[i:], "<<") {
			flush()
			if m := heredocOpen.FindStringSubmatch(s[i:]); m != nil && m[1] == m[3] {
				heredocs = append(heredocs, m[2])
				i += len(m[0])
			} else {
				i += 2
			}
			continue
		}
		if cur == nil {
			cur = &word{line: lineOf[i]}
		}
		w := cur
		switch {
		case c == '\'':
			w.quoted++
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				w.text += s[i+1:]
				i = len(s)
			} else {
				w.text += s[i+1 : i+1+end]
				i += end + 2
			}
		case c == '"':
			w.quoted++
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' && i+1 < len(s) {
					if strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
						w.text += s[i+1 : i+2]
					} else {
						w.text += s[i : i+2]
					}
					i += 2
					continue
				}
				w.text += s[i : i+1]
				i++
			}
			i++
		case c == '\\' && i+1 < len(s):
			w.text += s[i+1 : i+2]
			w.plain += s[i+1 : i+2]
			i += 2
		default:
			w.text += s[i : i+1]
			w.plain += s[i : i+1]
			i++
		}
	}
	flush()
	return toks
}

// ---------------------------------------------------------------------------
// The documented requests that carry a query string
// ---------------------------------------------------------------------------

// request is one URL with a query string a document shows.
type request struct {
	file   string
	line   int // 1-based: the line the curl command or the request line starts on
	method string
	path   string   // without host and query; a variable or placeholder segment is written :param
	names  []string // the names of the query parameters, each once
}

var dataFlags = []string{"--data-urlencode", "--data-binary", "--data-raw", "--data", "--json", "-d"}

// Other curl options that take a value in the next word.
var valueFlags = map[string]bool{}

func init() {
	for _, f := range strings.Fields(`-H --header -o --output -u --user -A --user-agent -b --cookie -c --cookie-jar
		-w --write-out -m --max-time --connect-timeout --retry --retry-delay -e --referer
		-F --form -x --proxy --cacert --cert --key -E --resolve -K --config`) {
		valueFlags[f] = true
	}
}

var (
	schemeHost   = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://[^/]*`)
	queryOrFrag  = regexp.MustCompile(`[?#].*$`)
	placeholder  = regexp.MustCompile(`\$|^\{[^}]*\}$|^<[^>]*>$|^:\w+$`)
	trailSlashes = regexp.MustCompile(`/+$`)
	percentRun   = regexp.MustCompile(`(?:%[0-9A-Fa-f]{2})+`)
	gluedMethod  = regexp.MustCompile(`^(?:-X|--request=)[A-Za-z]+$`)
	getFlag      = regexp.MustCompile(`^-[sSfkLivg]*G[sSfkLivg]*$`)
	headFlag     = regexp.MustCompile(`^-[sSfkLivg]*I[sSfkLivg]*$`)
	redirection  = regexp.MustCompile(`^\d*[<>]`)
	redirectOnly = regexp.MustCompile(`^\d*[<>]+$`)
	writtenQuery = regexp.MustCompile(`\?([^#]*)`)
)

// pathOf gives the path of a URL: host, query and fragment dropped, a variable
// or placeholder segment written :param, no trailing slash.
func pathOf(u string) string {
	p := queryOrFrag.ReplaceAllString(u, "")
	p = schemeHost.ReplaceAllString(p, "")
	if at := strings.IndexByte(p, '/'); at > 0 {
		p = p[at:]
	}
	segments := strings.Split(p, "/")
	for i, s := range segments {
		if placeholder.MatchString(s) {
			segments[i] = ":param"
		}
	}
	p = strings.Join(segments, "/")
	if len(p) > 1 {
		p = trailSlashes.ReplaceAllString(p, "")
	}
	return p
}

// namesOf gives the names of the name=value pairs of a query string.
func namesOf(query string) []string {
	var names []string
	for _, pair := range strings.Split(query, "&") {
		name, _, _ := strings.Cut(pair, "=")
		name = strings.ReplaceAll(name, "+", " ")
		if name == "" {
			continue
		}
		name = percentRun.ReplaceAllStringFunc(name, func(run string) string {
			if decoded, err := url.PathUnescape(run); err == nil {
				return decoded
			}
			return run
		})
		names = append(names, name)
	}
	return names
}

func unique(names []string) []string {
	var out []string
	for _, n := range names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// readCommand reads the words of one curl command; ok is false when it sends
// no query parameter.
func readCommand(file string, line int, words []*word) (request, bool) {
	method, target := "", ""
	haveURL, get, head := false, false, false
	var data []string
	next := func(i *int) (string, bool) {
		if *i+1 < len(words) {
			*i++
			return words[*i].text, true
		}
		*i++
		return "", false
	}
	for i := 0; i < len(words); i++ {
		w := words[i]
		flag := ""
		if w.quoted == 0 || strings.HasPrefix(w.plain, "-") {
			flag = w.text
		}
		glued := ""
		for _, f := range dataFlags {
			g := f
			if f != "-d" {
				g = f + "="
			}
			if flag != g && strings.HasPrefix(w.plain, g) && strings.HasPrefix(flag, g) {
				glued = g
				break
			}
		}
		switch {
		case slices.Contains(dataFlags, flag):
			if v, ok := next(&i); ok {
				data = append(data, v)
			}
		case glued != "":
			data = append(data, w.text[len(glued):])
		case flag == "-X" || flag == "--request":
			method, _ = next(&i)
		case gluedMethod.MatchString(flag):
			method = strings.TrimPrefix(strings.TrimPrefix(flag, "--request="), "-X")
		case flag == "--url":
			target, haveURL = next(&i)
		case flag == "--get" || getFlag.MatchString(flag):
			get = true
		case flag == "--head" || headFlag.MatchString(flag):
			head = true
		case valueFlags[flag]:
			i++
		case !strings.HasPrefix(flag, "-") && !redirection.MatchString(w.plain):
			if !haveURL {
				target, haveURL = w.text, true
			}
		case redirectOnly.MatchString(w.plain):
			i++
		}
	}
	if !haveURL {
		return request{}, false
	}
	var names []string
	if m := writtenQuery.FindStringSubmatch(target); m != nil {
		names = namesOf(m[1])
	}
	if get {
		for _, d := range data {
			names = append(names, namesOf(d)...)
		}
	}
	names = unique(names)
	if len(names) == 0 {
		return request{}, false
	}
	if method == "" {
		switch {
		case head:
			method = "HEAD"
		case get || len(data) == 0:
			method = "GET"
		default:
			method = "POST"
		}
	}
	return request{file, line, strings.ToUpper(method), pathOf(target), names}, true
}

// curlRequests gives the curl commands of a document that carry a query string.
func curlRequests(file, markdown string) []request {
	var out []request
	for _, b := range shellBlocks(markdown) {
		toks := tokenize(b.text)
		for i := 0; i < len(toks); i++ {
			curl := toks[i]
			if curl == nil || curl.text != "curl" || curl.quoted > 0 {
				continue
			}
			var words []*word
			for i+1 < len(toks) && toks[i+1] != nil {
				words = append(words, toks[i+1])
				i++
			}
			if r, ok := readCommand(file, b.firstLine+curl.line, words); ok {
				out = append(out, r)
			}
		}
	}
	return out
}

// requestLine is a method followed by a path with a query string, with or
// without a host in front: `GET /api/v1/agents?limit=50`, in prose, in a
// table cell or in a block.
var requestLine = regexp.MustCompile(
	"\\b(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\\b[`*\\s|]*" +
		"(?:https?://[^\\s/`'\"]+|\\$\\{?\\w+\\}?|localhost:\\d+)?" +
		"(/(?:[A-Za-z0-9_.~{}$:%/-]|<[A-Za-z0-9_ -]+>)*)" +
		"\\?((?:[^\\s`'\"|)<>\\\\]|<[^<>`]*>)+)")

var (
	continued   = regexp.MustCompile(`\\\s*$`)
	trailPoints = regexp.MustCompile(`[.,;:]+$`)
	ellipsis    = regexp.MustCompile(`\.{3,}`)
)

// lineRequests gives the request lines of a document that carry a query
// string. A line continued with a backslash is read with the next one.
func lineRequests(file, markdown string) []request {
	var out []request
	lines := strings.Split(markdown, "\n")
	for i := 0; i < len(lines); i++ {
		start := i
		line := strings.TrimSuffix(lines[i], "\r")
		for continued.MatchString(line) && i+1 < len(lines) {
			i++
			line = continued.ReplaceAllString(line, " ") + strings.TrimSuffix(lines[i], "\r")
		}
		for _, m := range requestLine.FindAllStringSubmatch(line, -1) {
			// An elided value (limit=...) is a value; its points end no query.
			query := trailPoints.ReplaceAllString(ellipsis.ReplaceAllString(m[3], "x"), "")
			names := unique(namesOf(query))
			if len(names) == 0 {
				continue
			}
			out = append(out, request{file, start + 1, m[1], pathOf(m[2]), names})
		}
	}
	return out
}

// documentRequests gives every URL with a query string the document shows,
// each method, path and name of a line once.
func documentRequests(file, markdown string) []request {
	var out []request
	seen := map[string]bool{}
	for _, r := range append(curlRequests(file, markdown), lineRequests(file, markdown)...) {
		var names []string
		for _, n := range r.names {
			key := fmt.Sprintf("%d\x00%s\x00%s\x00%s", r.line, r.method, r.path, n)
			if !seen[key] {
				seen[key] = true
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			r.names = names
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].line < out[b].line })
	return out
}

// ---------------------------------------------------------------------------
// The Go source
// ---------------------------------------------------------------------------

type param struct{ name, typ string }

// goFunc is one function of the backend's source.
type goFunc struct {
	pkg          string // the name of its package
	name         string // the function's name, or Type.method for a method
	file         string
	receiverType string
	receiverName string
	params       []param
	results      string
	body         string
}

// registration is one route the server registers.
type registration struct {
	method  string // upper-case, or ALL for fiber's All()
	path    string
	handler string  // the handler's expression, the call's last argument
	fn      *goFunc // the function the expression stands in
}

func isWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// blankComments gives the source with every comment blanked to spaces;
// strings, runes and newlines are kept.
func blankComments(src string) string {
	out := []byte(src)
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == '"' || c == '\'':
			i++
			for i < len(src) && src[i] != c && src[i] != '\n' {
				if src[i] == '\\' {
					i++
				}
				i++
			}
			i++
		case c == '`':
			end := strings.IndexByte(src[i+1:], '`')
			if end < 0 {
				i = len(src)
			} else {
				i += end + 2
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				out[i] = ' '
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			stop := len(src)
			if end := strings.Index(src[i+2:], "*/"); end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				if src[i] != '\n' {
					out[i] = ' '
				}
			}
		default:
			i++
		}
	}
	return string(out)
}

// skipString gives the index of the last character of the string or rune that
// opens at i, or len(text) when a raw string does not close.
func skipString(text string, i int) int {
	c := text[i]
	if c == '`' {
		end := strings.IndexByte(text[i+1:], '`')
		if end < 0 {
			return len(text)
		}
		return i + 1 + end
	}
	i++
	for i < len(text) && text[i] != c && text[i] != '\n' {
		if text[i] == '\\' {
			i++
		}
		i++
	}
	return i
}

// closeOf gives the index just past the bracket that closes the one at open,
// skipping strings and runes.
func closeOf(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch c := text[i]; c {
		case '"', '\'', '`':
			i = skipString(text, i)
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			if depth > 0 {
				depth--
			}
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(text)
}

// splitTop gives the top-level comma-separated pieces of an argument list's inside.
func splitTop(text string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '"', '\'', '`':
			i = skipString(text, i)
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(text[start:i]))
				start = i + 1
			}
		}
	}
	if start <= len(text) {
		if last := strings.TrimSpace(text[start:]); last != "" {
			out = append(out, last)
		}
	}
	return out
}

// inside gives the text between the bracket at open and the one that closes it.
func inside(text string, open int) string {
	end := closeOf(text, open) - 1
	if end < open+1 {
		return ""
	}
	return text[open+1 : end]
}

// callArgs gives the arguments of the call whose ( is at open.
func callArgs(text string, open int) []string { return splitTop(inside(text, open)) }

func arg(args []string, i int) string {
	if i >= 0 && i < len(args) {
		return args[i]
	}
	return ""
}

var (
	funcHead  = regexp.MustCompile(`(?m)^func\s+(?:\(\s*(\w+)\s+\*?(\w+)\s*\)\s*)?(\w+)\s*(?:\[[^\]\n]*\])?\(`)
	paramDecl = regexp.MustCompile(`^(\w+)\s+(.+)$`)
)

func goFunctions(pkg, file, text string) []*goFunc {
	var out []*goFunc
	for _, m := range funcHead.FindAllStringSubmatchIndex(text, -1) {
		group := func(n int) string {
			if m[2*n] < 0 {
				return ""
			}
			return text[m[2*n]:m[2*n+1]]
		}
		open := m[1] - 1
		paramsEnd := closeOf(text, open)
		depth, bodyOpen := 0, -1
		for i := paramsEnd; i < len(text) && bodyOpen < 0; i++ {
			switch text[i] {
			case '(':
				depth++
			case ')':
				depth--
			case '{':
				before := strings.TrimRight(text[paramsEnd:i], " \t")
				if strings.HasSuffix(before, "interface") || strings.HasSuffix(before, "struct") {
					// A result type such as interface{} or struct{}: not the body.
					i = closeOf(text, i) - 1
				} else if depth == 0 {
					bodyOpen = i
				}
			}
		}
		if bodyOpen < 0 {
			continue
		}
		pieces := splitTop(text[open+1 : paramsEnd-1])
		params := make([]param, len(pieces))
		pending := ""
		for k := len(pieces) - 1; k >= 0; k-- {
			if p := paramDecl.FindStringSubmatch(pieces[k]); p != nil {
				pending = strings.TrimSpace(p[2])
				params[k] = param{p[1], pending}
			} else {
				params[k] = param{pieces[k], pending}
			}
		}
		f := &goFunc{
			pkg: pkg, name: group(3), file: file,
			receiverName: group(1), receiverType: group(2),
			params:  params,
			results: strings.TrimSpace(text[paramsEnd:bodyOpen]),
			body:    text[bodyOpen:closeOf(text, bodyOpen)],
		}
		if f.receiverType != "" {
			f.name = f.receiverType + "." + f.name
		}
		out = append(out, f)
	}
	return out
}

var (
	routerType   = regexp.MustCompile(`^(?:\*?fiber\.(?:App|Group)|fiber\.Router)$`)
	constBlock   = regexp.MustCompile(`(?ms)^const\s*\((.*?)^\)`)
	constLine    = regexp.MustCompile(`(?m)^const\s+(\w+(?:\s+string)?\s*=.*)$`)
	constAssign  = regexp.MustCompile(`^\s*(\w+)(?:\s+string)?\s*=\s*(.+?)\s*$`)
	quotedString = regexp.MustCompile(`^"((?:[^"\\]|\\.)*)"$`)
	rawString    = regexp.MustCompile("^`([^`]*)`$")
	escaped      = regexp.MustCompile(`\\(.)`)
)

// goStringConstants gives the package's string constants, evaluated (a
// constant may concatenate others).
func goStringConstants(texts []string) map[string]string {
	raw := map[string]string{}
	var order []string
	take := func(body string) {
		for _, line := range strings.Split(body, "\n") {
			if m := constAssign.FindStringSubmatch(line); m != nil {
				if _, ok := raw[m[1]]; !ok {
					order = append(order, m[1])
				}
				raw[m[1]] = m[2]
			}
		}
	}
	for _, text := range texts {
		for _, m := range constBlock.FindAllStringSubmatch(text, -1) {
			take(m[1])
		}
		for _, m := range constLine.FindAllStringSubmatch(text, -1) {
			take(m[1])
		}
	}
	out := map[string]string{}
	for changed := true; changed; {
		changed = false
		for _, name := range order {
			if _, ok := out[name]; ok {
				continue
			}
			if v, ok := evalString(raw[name], out); ok {
				out[name] = v
				changed = true
			}
		}
	}
	return out
}

// evalString evaluates a Go string expression of literals and known constants
// joined by +.
func evalString(expr string, consts map[string]string) (string, bool) {
	out := ""
	for _, part := range strings.Split(expr, "+") {
		part = strings.TrimSpace(part)
		if m := quotedString.FindStringSubmatch(part); m != nil {
			out += escaped.ReplaceAllString(m[1], "$1")
		} else if m := rawString.FindStringSubmatch(part); m != nil {
			out += m[1]
		} else if v, ok := consts[part]; ok {
			out += v
		} else {
			return "", false
		}
	}
	return out, true
}

// found is one match of a pattern that no word character or point stands in
// front of: at is where it starts, open where its ( is.
type found struct {
	groups   []string
	at, open int
}

// findCalls gives the matches of re (which must end with the call's opening
// parenthesis) in text that are not preceded by one of the characters of not,
// or by a word character.
func findCalls(text string, re *regexp.Regexp, not string) []found {
	var out []found
	for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > 0 && (isWord(text[m[0]-1]) || strings.IndexByte(not, text[m[0]-1]) >= 0) {
			continue
		}
		groups := make([]string, len(m)/2)
		for n := range groups {
			if m[2*n] >= 0 {
				groups[n] = text[m[2*n]:m[2*n+1]]
			}
		}
		out = append(out, found{groups, m[0], m[1] - 1})
	}
	return out
}

var (
	newApp       = regexp.MustCompile(`\b(\w+)\s*:?=\s*fiber\.New\(`)
	groupAssign  = regexp.MustCompile(`\b(\w+)\s*:?=\s*(\w+)\.Group\(`)
	callAssign   = regexp.MustCompile(`\b(\w+)\s*:?=\s*(\w+)\(`)
	registerCall = regexp.MustCompile(`([\w.]+)\.(Get|Post|Put|Patch|Delete|Head|Options|All|Add)\(`)
	addMethod    = regexp.MustCompile(`http\.Method(\w+)|"([A-Z]+)"`)
	tableEntry   = regexp.MustCompile(`\{\s*Method:\s*http\.Method(\w+)\s*,\s*Path:\s*([^,}\n]+)`)
	handlerField = regexp.MustCompile(`(?s)^Handler:\s*(.+)$`)
	wrapperVerb  = regexp.MustCompile(`\.(Get|Post)$`)
)

// Table-driven registrations: a function that mounts routes in a loop over a
// table; the table function's entries give each method and path, with the
// base path in front.
var tableDriven = []struct{ registrar, table, base string }{
	{"mountSDKAPIRoutes", "sdkAPIRouteTable", "sdkAPIBasePath"},
}

type prefixSet map[string]bool

// registeredRoutes gives the routes a Go package registers, from its
// functions and its string constants.
func registeredRoutes(funcs []*goFunc, consts map[string]string) []registration {
	byName := map[string]*goFunc{}
	wrapperTypes := map[string]bool{}
	for _, f := range funcs {
		if f.receiverType == "" {
			byName[f.name] = f
		} else if wrapperVerb.MatchString(f.name) {
			// A wrapper type: a type of the package with its own Get or Post method.
			wrapperTypes[f.receiverType] = true
		}
	}
	wrapperFactories := map[string]bool{}
	var routerParamFuncs []*goFunc
	paramPrefixes := map[string]map[string]prefixSet{}
	for _, f := range funcs {
		if f.receiverType != "" {
			continue
		}
		if wrapperTypes[f.results] {
			wrapperFactories[f.name] = true
		}
		for _, p := range f.params {
			if routerType.MatchString(p.typ) {
				if paramPrefixes[f.name] == nil {
					paramPrefixes[f.name] = map[string]prefixSet{}
					routerParamFuncs = append(routerParamFuncs, f)
				}
				paramPrefixes[f.name][p.name] = prefixSet{}
			}
		}
	}

	// The router variables of one function and their prefixes, as far as they resolve now.
	environment := func(f *goFunc) map[string]prefixSet {
		env := map[string]prefixSet{}
		if f.receiverType == "" {
			for name, set := range paramPrefixes[f.name] {
				env[name] = prefixSet{}
				for p := range set {
					env[name][p] = true
				}
			}
		}
		for _, m := range newApp.FindAllStringSubmatch(f.body, -1) {
			env[m[1]] = prefixSet{"": true}
		}
		assigns := groupAssign.FindAllStringSubmatchIndex(f.body, -1)
		wrapped := callAssign.FindAllStringSubmatchIndex(f.body, -1)
		for changed := true; changed; {
			changed = false
			for _, m := range assigns {
				name, base := f.body[m[2]:m[3]], env[f.body[m[4]:m[5]]]
				if _, ok := env[name]; ok || base == nil {
					continue
				}
				path, ok := evalString(arg(callArgs(f.body, m[1]-1), 0), consts)
				if !ok {
					continue
				}
				env[name] = prefixSet{}
				for p := range base {
					env[name][p+path] = true
				}
				changed = true
			}
			for _, m := range wrapped {
				name := f.body[m[2]:m[3]]
				if _, ok := env[name]; ok || !wrapperFactories[f.body[m[4]:m[5]]] {
					continue
				}
				for _, a := range callArgs(f.body, m[1]-1) {
					if router, ok := env[a]; ok {
						env[name] = prefixSet{}
						for p := range router {
							env[name][p] = true
						}
						changed = true
						break
					}
				}
			}
		}
		return env
	}

	// Propagate the prefixes from callers to router parameters until nothing changes.
	callsOf := map[string]*regexp.Regexp{}
	for _, g := range routerParamFuncs {
		callsOf[g.name] = regexp.MustCompile(`\b` + regexp.QuoteMeta(g.name) + `\(`)
	}
	for changed := true; changed; {
		changed = false
		for _, f := range funcs {
			env := environment(f)
			for _, g := range routerParamFuncs {
				if g == f || !strings.Contains(f.body, g.name+"(") {
					continue
				}
				for _, call := range findCalls(f.body, callsOf[g.name], ".") {
					args := callArgs(f.body, call.open)
					for i, p := range g.params {
						if !routerType.MatchString(p.typ) {
							continue
						}
						to := paramPrefixes[g.name][p.name]
						for prefix := range env[strings.TrimSpace(arg(args, i))] {
							if !to[prefix] {
								to[prefix] = true
								changed = true
							}
						}
					}
				}
			}
		}
	}

	sorted := func(set prefixSet) []string {
		var out []string
		for p := range set {
			out = append(out, p)
		}
		sort.Strings(out)
		return out
	}
	var routes []registration
	for _, f := range funcs {
		env := environment(f)
		for _, m := range registerCall.FindAllStringSubmatchIndex(f.body, -1) {
			prefixes, ok := env[f.body[m[2]:m[3]]]
			if !ok {
				continue
			}
			verb := f.body[m[4]:m[5]]
			args := callArgs(f.body, m[1]-1)
			add := verb == "Add"
			pathArg := 0
			if add {
				pathArg = 1
			}
			path, ok := evalString(arg(args, pathArg), consts)
			if !ok {
				continue
			}
			methods := []string{strings.ToUpper(verb)}
			if add {
				methods = nil
				for _, a := range addMethod.FindAllStringSubmatch(arg(args, 0), -1) {
					methods = append(methods, strings.ToUpper(a[1]+a[2]))
				}
			}
			for _, prefix := range sorted(prefixes) {
				for _, method := range methods {
					routes = append(routes, registration{method, prefix + path, args[len(args)-1], f})
				}
			}
		}

		for _, table := range tableDriven {
			tableFunc := byName[table.table]
			base, ok := consts[table.base]
			if table.registrar != f.name || f.receiverType != "" || tableFunc == nil || !ok {
				continue
			}
			var prefixes []string
			for _, set := range paramPrefixes[f.name] {
				prefixes = append(prefixes, sorted(set)...)
			}
			sort.Strings(prefixes)
			for _, e := range tableEntry.FindAllStringSubmatchIndex(tableFunc.body, -1) {
				handler := ""
				for _, piece := range splitTop(inside(tableFunc.body, e[0])) {
					if h := handlerField.FindStringSubmatch(piece); h != nil && handler == "" {
						handler = h[1]
					}
				}
				path, ok := evalString(strings.TrimSpace(tableFunc.body[e[4]:e[5]]), consts)
				if !ok || handler == "" {
					continue
				}
				for _, prefix := range prefixes {
					routes = append(routes, registration{strings.ToUpper(tableFunc.body[e[2]:e[3]]), prefix + base + path, handler, tableFunc})
				}
			}
		}
	}
	return routes
}

// ---------------------------------------------------------------------------
// From a route to the query parameters its handler reads
// ---------------------------------------------------------------------------

type goPackage struct {
	texts  []string
	funcs  map[string]*goFunc
	order  []*goFunc
	consts map[string]string
}

// reads is what is read of the query string.
type reads struct {
	names   map[string]bool // names read as written
	bound   map[string]bool // names of bound struct fields, lower-cased: the binder ignores case
	unknown []string        // reads whose names this test cannot tell
}

type backend struct {
	packages map[string]*goPackage
	routes   []registration
}

var packageClause = regexp.MustCompile(`(?m)^package\s+(\w+)`)

// newBackend reads the Go files' source by path; the routes are read from
// package main.
func newBackend(files map[string]string) *backend {
	b := &backend{packages: map[string]*goPackage{}}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		name := ""
		if m := packageClause.FindStringSubmatch(files[p]); m != nil {
			name = m[1]
		}
		pkg := b.packages[name]
		if pkg == nil {
			pkg = &goPackage{funcs: map[string]*goFunc{}}
			b.packages[name] = pkg
		}
		text := blankComments(files[p])
		pkg.texts = append(pkg.texts, text)
		for _, f := range goFunctions(name, p, text) {
			pkg.funcs[f.name] = f
			pkg.order = append(pkg.order, f)
		}
	}
	for _, pkg := range b.packages {
		pkg.consts = goStringConstants(pkg.texts)
	}
	if main := b.packages["main"]; main != nil {
		b.routes = registeredRoutes(main.order, main.consts)
	}
	return b
}

func (b *backend) fn(pkg, name string) *goFunc {
	if p := b.packages[pkg]; p != nil {
		return p.funcs[name]
	}
	return nil
}

// match gives the route a request reaches: the match with the most written
// segments.
func (b *backend) match(method, path string) *registration {
	asked := strings.Split(path, "/")
	var best *registration
	bestWritten := -1
	for i := range b.routes {
		r := &b.routes[i]
		if r.method != method && r.method != "ALL" {
			continue
		}
		routePath := r.path
		if len(routePath) > 1 {
			routePath = strings.TrimSuffix(routePath, "/")
		}
		segments := strings.Split(routePath, "/")
		if len(segments) != len(asked) {
			continue
		}
		written, ok := 0, true
		for k, s := range segments {
			if strings.HasPrefix(s, ":") {
				ok = ok && asked[k] != ""
			} else {
				ok = ok && s == asked[k]
				written++
			}
		}
		if ok && written > bestWritten {
			best, bestWritten = r, written
		}
	}
	return best
}

var (
	wrappedHandler = regexp.MustCompile(`^[\w.]+\(([\w.]+)\)$`)
	keyedField     = regexp.MustCompile(`^(\w+):\s*([\w.]+)$`)
)

// handler gives the function a handler expression of package main stands for.
func (b *backend) handler(expr string, within *goFunc) *goFunc {
	main := b.packages["main"]
	// A middleware that wraps the handler: DeferBearerRequests(h.X.Y).
	if m := wrappedHandler.FindStringSubmatch(expr); m != nil {
		return b.handler(m[1], within)
	}
	parts := strings.Split(expr, ".")
	if len(parts) == 1 {
		return main.funcs[expr]
	}
	// A parameter of the registering function, or a local it fills from a call, as main() does.
	typ := ""
	for _, p := range within.params {
		if p.name == parts[0] {
			typ = p.typ
		}
	}
	if typ == "" {
		made := regexp.MustCompile(`\b` + regexp.QuoteMeta(parts[0]) + `\s*:=\s*(\w+)\(`).FindStringSubmatch(within.body)
		if made != nil && main.funcs[made[1]] != nil {
			typ = main.funcs[made[1]].results
		}
	}
	typ = strings.TrimPrefix(typ, "*")
	for _, field := range parts[1 : len(parts)-1] {
		if typ == "" {
			break
		}
		typ = strings.TrimPrefix(b.fieldType(typ, field), "*")
	}
	if typ == "" {
		return nil
	}
	last := parts[len(parts)-1]
	pkg, name := "main", typ
	if before, after, ok := strings.Cut(typ, "."); ok {
		pkg, name = before, after
	}
	if method := b.fn(pkg, name+"."+last); method != nil || pkg != "main" {
		return method
	}
	// A field of a struct of handlers: find what the package fills it with.
	literal := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\{`)
	for _, f := range main.order {
		for _, m := range literal.FindAllStringIndex(f.body, -1) {
			for _, piece := range splitTop(inside(f.body, m[1]-1)) {
				kv := keyedField.FindStringSubmatch(piece)
				if kv == nil || kv[1] != last {
					continue
				}
				if found := b.handler(kv[2], f); found != nil {
					return found
				}
				break
			}
		}
	}
	return nil
}

// fieldType gives the type of a field of a struct of package main.
func (b *backend) fieldType(structName, field string) string {
	body, ok := b.structBody("main", structName)
	if !ok {
		return ""
	}
	m := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(field) + `\s+(\*?[\w.]+)`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// structBody gives the inside of a struct type's braces; ok is false unless
// the package declares it once.
func (b *backend) structBody(pkg, name string) (string, bool) {
	p := b.packages[pkg]
	if p == nil {
		return "", false
	}
	decl := regexp.MustCompile(`(?m)^type\s+` + regexp.QuoteMeta(name) + `\s+struct\s*\{`)
	var bodies []string
	for _, t := range p.texts {
		for _, m := range decl.FindAllStringIndex(t, -1) {
			bodies = append(bodies, inside(t, m[1]-1))
		}
	}
	if len(bodies) != 1 {
		return "", false
	}
	return bodies[0], true
}

// callee gives the function of the backend a call in f names.
func (b *backend) callee(pkg string, f *goFunc, name string) *goFunc {
	parts := strings.Split(name, ".")
	switch {
	case len(parts) == 1:
		return b.fn(pkg, name)
	case len(parts) == 2 && f.receiverName != "" && parts[0] == f.receiverName:
		return b.fn(pkg, f.receiverType+"."+parts[1])
	case len(parts) == 2:
		return b.fn(parts[0], parts[1])
	}
	return nil
}

// readsOf gives what the handler and the helpers it hands its context to read
// of the query string.
func (b *backend) readsOf(handler *goFunc) *reads {
	out := &reads{names: map[string]bool{}, bound: map[string]bool{}}
	b.collect(handler, map[string]string{}, out, map[string]bool{})
	return out
}

var (
	ctxDecl    = regexp.MustCompile(`\b(\w+)\s+fiber\.Ctx\b`)
	fiberQuery = regexp.MustCompile(`\bfiber\.Query(?:\[[^\]\n]*\])?\(`)
	anyCall    = regexp.MustCompile(`([A-Za-z_]\w*(?:\.\w+)*)(?:\[[^\]\n]*\])?\(`)
)

// collect adds the query reads of f; values holds the string arguments its
// caller wrote.
func (b *backend) collect(f *goFunc, values map[string]string, out *reads, seen map[string]bool) {
	var passedKeys []string
	for k, v := range values {
		passedKeys = append(passedKeys, k+"="+v)
	}
	sort.Strings(passedKeys)
	key := f.pkg + "." + f.name + " " + strings.Join(passedKeys, "\x00")
	if seen[key] {
		return
	}
	seen[key] = true

	// The function's own fiber.Ctx, and those of the closures it returns.
	var ctxs []string
	for _, p := range f.params {
		if p.typ == "fiber.Ctx" && !slices.Contains(ctxs, p.name) {
			ctxs = append(ctxs, p.name)
		}
	}
	for _, m := range ctxDecl.FindAllStringSubmatch(f.body, -1) {
		if !slices.Contains(ctxs, m[1]) {
			ctxs = append(ctxs, m[1])
		}
	}
	consts := map[string]string{}
	if p := b.packages[f.pkg]; p != nil {
		consts = p.consts
	}
	valueOf := func(expr string) (string, bool) {
		if v, ok := values[expr]; ok {
			return v, true
		}
		return evalString(expr, consts)
	}
	read := func(expr string) {
		if name, ok := valueOf(expr); ok {
			out.names[name] = true
		} else {
			out.unknown = append(out.unknown, fmt.Sprintf("%s reads a query parameter named %s", f.name, expr))
		}
	}
	for _, ctx := range ctxs {
		q := regexp.QuoteMeta(ctx)
		for _, m := range findCalls(f.body, regexp.MustCompile(q+`\.Query\(`), ".") {
			read(arg(callArgs(f.body, m.open), 0))
		}
		for _, m := range fiberQuery.FindAllStringIndex(f.body, -1) {
			if args := callArgs(f.body, m[1]-1); arg(args, 0) == ctx {
				read(arg(args, 1))
			}
		}
		for _, m := range findCalls(f.body, regexp.MustCompile(q+`\.(?:Bind\(\)(?:\.\w+\(\))*\.Query|QueryParser)\(`), ".") {
			b.bindInto(f, arg(callArgs(f.body, m.open), 0), m.at, out)
		}
		if len(findCalls(f.body, regexp.MustCompile(q+`\.(?:Queries|Request\(\)\.URI\(\)\.(?:QueryArgs|QueryString))\(`), ".")) > 0 {
			out.unknown = append(out.unknown, f.name+" reads the query string by hand")
		}
	}
	for _, call := range findCalls(f.body, anyCall, ".)") {
		if call.groups[1] == "func" {
			continue
		}
		args := callArgs(f.body, call.open)
		if !slices.ContainsFunc(args, func(a string) bool { return slices.Contains(ctxs, a) }) {
			continue
		}
		next := b.callee(f.pkg, f, call.groups[1])
		if next == nil {
			continue
		}
		passed := map[string]string{}
		for i, p := range next.params {
			if v, ok := valueOf(arg(args, i)); ok && i < len(args) {
				passed[p.name] = v
			}
		}
		b.collect(next, passed, out, seen)
	}
}

var (
	bindTarget   = regexp.MustCompile(`^&?(\w+)$`)
	inlineStruct = regexp.MustCompile(`^struct\s*\{`)
	namedType    = regexp.MustCompile(`^(?:(\w+)\.)?(\w+)`)
	fieldTag     = regexp.MustCompile("`([^`]*)`$")
	queryTag     = regexp.MustCompile(`(?:^|\s)query:"([^"]*)"`)
	fieldNames   = regexp.MustCompile(`^(\w+(?:\s*,\s*\w+)*)\s`)
	commaSpace   = regexp.MustCompile(`\s*,\s*`)
)

// fieldDeclarations gives the field declarations of a struct's inside, one
// text each.
func fieldDeclarations(body string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(body); i++ {
		switch {
		case i == len(body) || body[i] == '\n' || body[i] == ';':
			if text := strings.TrimSpace(body[start:i]); text != "" {
				out = append(out, text)
			}
			start = i + 1
		case body[i] == '`':
			if end := strings.IndexByte(body[i+1:], '`'); end < 0 {
				i = len(body) - 1
			} else {
				i += end + 1
			}
		case strings.IndexByte("({[", body[i]) >= 0:
			i = closeOf(body, i) - 1
		}
	}
	return out
}

// bindInto adds the names a binding into target (an argument such as &req) of
// f, at offset at, reads.
func (b *backend) bindInto(f *goFunc, target string, at int, out *reads) {
	variable := ""
	if m := bindTarget.FindStringSubmatch(target); m != nil {
		variable = m[1]
	}
	before := f.body[:at]
	body, ok := "", false
	if variable != "" {
		v := regexp.QuoteMeta(variable)
		declared := regexp.MustCompile(`\bvar\s+`+v+`\s+|\b`+v+`\s*:=\s*(?:&|new\()?`).FindAllStringIndex(before, -1)
		if len(declared) > 0 {
			typ := f.body[declared[len(declared)-1][1]:]
			if m := inlineStruct.FindString(typ); m != "" {
				body, ok = inside(typ, len(m)-1), true
			} else if m := namedType.FindStringSubmatch(typ); m != nil && !strings.HasPrefix(typ[len(m[0]):], ".") && !strings.HasPrefix(typ[len(m[0]):], "[") {
				local := regexp.MustCompile(`\btype\s+` + regexp.QuoteMeta(m[2]) + `\s+struct\s*\{`).FindStringIndex(before)
				switch {
				case m[1] == "" && local != nil:
					body, ok = inside(before, local[1]-1), true
				case m[1] == "":
					body, ok = b.structBody(f.pkg, m[2])
				default:
					body, ok = b.structBody(m[1], m[2])
				}
			}
		}
	}
	if !ok {
		out.unknown = append(out.unknown, fmt.Sprintf("%s binds the query into %s, whose fields cannot be read", f.name, target))
		return
	}
	for _, declaration := range fieldDeclarations(body) {
		rest := declaration
		if tagged := fieldTag.FindStringSubmatchIndex(declaration); tagged != nil {
			rest = declaration[:tagged[0]]
			if q := queryTag.FindStringSubmatch(declaration[tagged[2]:tagged[3]]); q != nil {
				tag, _, _ := strings.Cut(q[1], ",")
				if tag == "-" {
					continue
				}
				if tag != "" {
					out.bound[strings.ToLower(tag)] = true
					continue
				}
			}
		}
		rest = strings.TrimSpace(rest)
		fields := fieldNames.FindStringSubmatch(rest)
		if fields == nil {
			out.unknown = append(out.unknown, fmt.Sprintf("%s binds the query into a struct that embeds %s", f.name, rest))
			continue
		}
		for _, field := range commaSpace.Split(fields[1], -1) {
			if field != "" && field[0] >= 'A' && field[0] <= 'Z' {
				out.bound[strings.ToLower(field)] = true
			}
		}
	}
}

// ---------------------------------------------------------------------------
// The check
// ---------------------------------------------------------------------------

// finding is one gap found, with the reason in one line.
type finding struct {
	id   string
	text string
}

type findings struct {
	requests   int // URLs with a query string shown for an AIM route, those with no route included
	resolved   int // those whose route and handler were found
	parameters int // parameters compared with what the handler reads
	checked    []string
	gaps       []finding
}

func gapID(file string, line int, method, path, name string) string {
	return fmt.Sprintf("%s:%d %s %s ?%s", file, line, method, path, name)
}

func (g gap) id() string { return gapID(g.file, g.line, g.method, g.path, g.param) }

var notAName = regexp.MustCompile("[$`<>{}]")

func check(requests []request, b *backend) findings {
	var out findings
	for _, r := range requests {
		route := b.match(r.method, r.path)
		// Another server's endpoint: neither under /api/ nor registered by the backend.
		if route == nil && !strings.HasPrefix(r.path, "/api/") {
			continue
		}
		out.requests++
		var handler *goFunc
		var read *reads
		if route != nil {
			if handler = b.handler(route.handler, route.fn); handler != nil {
				read = b.readsOf(handler)
				out.resolved++
				out.checked = append(out.checked, fmt.Sprintf("%s:%d %s %s ?%s -> %s", r.file, r.line, r.method, route.path, strings.Join(r.names, "&"), handler.name))
			}
		}
		for _, name := range r.names {
			id := gapID(r.file, r.line, r.method, r.path, name)
			why := ""
			switch {
			case route == nil:
				why = "cannot be decided: the method and path match no route the server registers"
			case handler == nil:
				why = fmt.Sprintf("cannot be decided: the handler %s cannot be followed to a function", route.handler)
			default:
				out.parameters++
				switch {
				case read.names[name] || read.bound[strings.ToLower(name)]:
					continue
				case notAName.MatchString(name):
					why = "cannot be decided: the name is a variable or a placeholder"
				case len(read.unknown) > 0:
					why = "cannot be decided: " + strings.Join(read.unknown, "; ")
				default:
					why = fmt.Sprintf("is not read by %s in %s", handler.name, handler.file)
				}
			}
			out.gaps = append(out.gaps, finding{id, id + " " + why})
		}
	}
	return out
}

// compareWithList gives the gaps the list does not hold, and the listed ones
// that were not found.
func compareWithList(found []finding, listed []gap) (unlisted, stale []string) {
	inList := map[string]bool{}
	for _, g := range listed {
		inList[g.id()] = true
	}
	inFound := map[string]bool{}
	for _, f := range found {
		inFound[f.id] = true
		if !inList[f.id] {
			unlisted = append(unlisted, f.text)
		}
	}
	for _, g := range listed {
		if !inFound[g.id()] {
			stale = append(stale, g.id()+": no longer a gap; remove the entry or correct its line")
		}
	}
	return unlisted, stale
}

// ---------------------------------------------------------------------------
// The checker, on a made-up page and backend
// ---------------------------------------------------------------------------

const madeUpMain = `package main
type Handlers struct {
	Thing *handlers.ThingHandler
}
func mount(app *fiber.App, h *Handlers) {
	v1 := app.Group("/api/v1")
	things := v1.Group("/things")
	things.Use(middleware.Tenant())
	things.Get("/:id/parts", middleware.Trace("trace"), h.Thing.List)
	v1.Get("/others", h.Thing.List)
	v1.Get("/byhand", h.Thing.ByHand)
	v1.Get("/lost", h.Gone.List)
}
func main() {
	app := fiber.New()
	h := newHandlers()
	mount(app, h)
	app.Get("/.well-known/card", h.Thing.List)
}
func newHandlers() *Handlers { return &Handlers{} }
`

const madeUpHandlers = "package handlers\n" +
	"type Filter struct {\n" +
	"\tStatus string `query:\"status\"`\n" +
	"\tSort   string\n" +
	"}\n" + `
func page(c fiber.Ctx, name string) string { return c.Query(name) }
func asMap(c fiber.Ctx) map[string]interface{} { return map[string]interface{}{"deep": c.Query("deep")} }
func (h *ThingHandler) List(c fiber.Ctx) error {
	var f Filter
	_ = c.Bind().Query(&f)
	_ = c.Query("q", "all") // c.Query("commented")
	_ = page(c, "limit")
	_ = asMap(c)
	_ = h.db.Query("select")
	return nil
}
func (h *ThingHandler) ByHand(c fiber.Ctx) error {
	_ = c.Queries()
	return nil
}
`

const madeUpMiddleware = `package middleware
func Tenant() fiber.Handler {
	return func(c fiber.Ctx) error { _ = c.Query("tenant"); return c.Next() }
}
func Trace(prefix string) fiber.Handler {
	return func(c fiber.Ctx) error { _ = c.Query("trace"); return c.Next() }
}
`

func madeUpBackend() *backend {
	return newBackend(map[string]string{
		"server/main.go":    madeUpMain,
		"handlers/thing.go": madeUpHandlers,
		"middleware/m.go":   madeUpMiddleware,
	})
}

// madeUpPage is a document with the lines in a shell block; the first of them
// is line 4.
func madeUpPage(lines ...string) string {
	return "Text.\n\n```bash\n" + strings.Join(lines, "\n") + "\n```\n"
}

func texts(found []finding) []string {
	out := []string{}
	for _, f := range found {
		out = append(out, f.text)
	}
	return out
}

// unread gives the names of the gaps the document's requests have.
func unread(b *backend, markdown string) []string {
	out := []string{}
	for _, g := range check(documentRequests("made-up.md", markdown), b).gaps {
		out = append(out, g.id[strings.Index(g.id, "?")+1:])
	}
	return out
}

func TestCheckerReportsAPlantedParameter(t *testing.T) {
	b := madeUpBackend()
	found := check(documentRequests("made-up.md", madeUpPage("echo first", "curl -s \\", `  "$URL/api/v1/things/$ID/parts?limit=5&colour=red"`)), b)
	want := []string{"made-up.md:5 GET /api/v1/things/:param/parts ?colour is not read by ThingHandler.List in handlers/thing.go"}
	if got := texts(found.gaps); !slices.Equal(got, want) {
		t.Fatalf("gaps = %q, want %q", got, want)
	}
	if found.requests != 1 || found.resolved != 1 || found.parameters != 2 {
		t.Errorf("requests, resolved, parameters = %d, %d, %d, want 1, 1, 2", found.requests, found.resolved, found.parameters)
	}

	listed := gap{file: "made-up.md", line: 5, method: "GET", path: "/api/v1/things/:param/parts", param: "colour"}
	if unlisted, stale := compareWithList(found.gaps, nil); len(unlisted) != 1 || len(stale) != 0 {
		t.Errorf("with an empty list: unlisted %q, stale %q", unlisted, stale)
	}
	if unlisted, stale := compareWithList(found.gaps, []gap{listed}); len(unlisted) != 0 || len(stale) != 0 {
		t.Errorf("with the gap listed: unlisted %q, stale %q", unlisted, stale)
	}
	if unlisted, stale := compareWithList(nil, []gap{listed}); len(unlisted) != 0 || len(stale) != 1 {
		t.Errorf("with the gap mended: unlisted %q, stale %q", unlisted, stale)
	}
	moved := listed
	moved.line = 6
	if unlisted, stale := compareWithList(found.gaps, []gap{moved}); len(unlisted) != 1 || len(stale) != 1 {
		t.Errorf("with the gap listed on another line: unlisted %q, stale %q", unlisted, stale)
	}
}

func TestCheckerReadsCurlCommandsAndRequestLines(t *testing.T) {
	b := madeUpBackend()
	cases := []struct {
		name     string
		markdown string
		want     []string
	}{
		{"the handler, a helper given the name, a helper with a braced result type, and a bound struct",
			madeUpPage(`curl "$URL/api/v1/things/1/parts?q=a&limit=1&deep=2&status=x&SORT=y"`), []string{}},
		{"middleware is not the handler, and a comment reads nothing",
			madeUpPage(`curl "$URL/api/v1/things/1/parts?q=a&tenant=t&trace=1&commented=1&name=n"`), []string{"tenant", "trace", "commented", "name"}},
		{"a route outside /api/ that the server registers",
			madeUpPage(`curl "$URL/.well-known/card?q=a&other=t"`), []string{"other"}},
		{"-G turns the data into a query string",
			madeUpPage(`curl -G $URL/api/v1/others --data-urlencode "q=a b" -d page=2`), []string{"page"}},
		{"data without -G is a body, and a URL without a query string sends none",
			madeUpPage(`curl $URL/api/v1/others`, `curl $URL/api/v1/others -d 'colour=1'`), []string{}},
		{"another server's endpoint is left out",
			madeUpPage(`curl "http://localhost:9090/metrics?a=1"`) + "\nSee `GET /metrics?b=1`.\n", []string{}},
		{"an inline curl command",
			"Run `curl -s http://localhost:8080/api/v1/others?colour=red` now.\n", []string{"colour"}},
		{"a request line in prose, with placeholders written three ways",
			"Ask `GET /api/v1/things/{id}/parts?limit=5&shape=<shape>` or GET /api/v1/things/:id/parts?size=1, or\n" +
				"`GET https://aim.example.com/api/v1/things/<id>/parts?weight=...&q=...`.\n", []string{"shape", "size", "weight"}},
		{"a request line in a table and in a block of another language",
			"| `GET` | `/api/v1/others?colour=red` | list |\n\n```http\nGET /api/v1/others?page=2 HTTP/1.1\n```\n", []string{"colour", "page"}},
		{"a curl command that is also a request line is read once",
			madeUpPage(`curl -X GET http://localhost:8080/api/v1/others?colour=red`), []string{"colour"}},
		{"a method with no path, and a path with no method, are no request line",
			"Use GET with `?colour=red`, or open `/api/v1/others?colour=red`.\n", []string{}},
	}
	for _, c := range cases {
		if got := unread(b, c.markdown); !slices.Equal(got, c.want) {
			t.Errorf("%s: unread = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCheckerReportsWhatItCannotDecide(t *testing.T) {
	b := madeUpBackend()
	cases := []struct{ line, want string }{
		{`curl "$URL/api/v1/nowhere?a=1"`, "made-up.md:4 GET /api/v1/nowhere ?a cannot be decided: the method and path match no route the server registers"},
		{`curl -X DELETE "$URL/api/v1/others?q=1"`, "made-up.md:4 DELETE /api/v1/others ?q cannot be decided: the method and path match no route the server registers"},
		{`curl "$URL/api/v1/lost?a=1"`, "made-up.md:4 GET /api/v1/lost ?a cannot be decided: the handler h.Gone.List cannot be followed to a function"},
		{`curl "$URL/api/v1/byhand?a=1"`, "made-up.md:4 GET /api/v1/byhand ?a cannot be decided: ThingHandler.ByHand reads the query string by hand"},
		{`curl "$URL/api/v1/others?$FILTER=1"`, "made-up.md:4 GET /api/v1/others ?$FILTER cannot be decided: the name is a variable or a placeholder"},
	}
	for _, c := range cases {
		got := texts(check(documentRequests("made-up.md", madeUpPage(c.line)), b).gaps)
		if !slices.Equal(got, []string{c.want}) {
			t.Errorf("%s: gaps = %q, want %q", c.line, got, []string{c.want})
		}
	}
}

// ---------------------------------------------------------------------------
// The documents of this repository against its server
// ---------------------------------------------------------------------------

func TestDocumentedQueryParametersAreReadByTheHandler(t *testing.T) {
	var files []string
	for _, p := range trackedFiles(t, ".") {
		if walked.MatchString(p) && !leftOutDir.MatchString(p) {
			files = append(files, p)
		}
	}
	var requests []request
	for _, f := range files {
		requests = append(requests, documentRequests(f, readFile(t, f))...)
	}
	sources := map[string]string{}
	for _, p := range trackedFiles(t, "apps/backend/cmd/server", "apps/backend/internal") {
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			sources[p] = readFile(t, p)
		}
	}
	b := newBackend(sources)
	found := check(requests, b)

	t.Logf("%d Markdown files, %d routes the server registers; %d documented URLs with a query string for an AIM route, "+
		"%d resolved to a handler, %d query parameters compared, %d gaps",
		len(files), len(b.routes), found.requests, found.resolved, found.parameters, len(found.gaps))
	for _, line := range found.checked {
		t.Log("  " + line)
	}

	// The test must not pass on nothing.
	if len(files) == 0 || len(b.routes) == 0 {
		t.Fatalf("found %d Markdown files and %d registered routes: the readers found nothing to compare", len(files), len(b.routes))
	}
	if found.requests == 0 {
		t.Fatal("no documented URL with a query string was found for an AIM route: nothing was compared")
	}
	if found.resolved == 0 || found.parameters == 0 {
		t.Fatalf("%d documented URLs were resolved to a handler and %d parameters compared: nothing was compared", found.resolved, found.parameters)
	}

	seen := map[string]bool{}
	for _, g := range knownGaps {
		if seen[g.id()] {
			t.Errorf("knownGaps lists %s twice", g.id())
		}
		seen[g.id()] = true
		if strings.TrimSpace(g.why) == "" || strings.Contains(g.why, "\n") {
			t.Errorf("knownGaps: %s needs a reason in one line", g.id())
		}
	}

	unlisted, stale := compareWithList(found.gaps, knownGaps)
	for _, text := range unlisted {
		t.Errorf("not in knownGaps: %s", text)
	}
	for _, text := range stale {
		t.Errorf("knownGaps: %s", text)
	}
}
