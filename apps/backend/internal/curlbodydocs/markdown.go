package curlbodydocs

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Reasons a command's body is not read as JSON.
const (
	ReasonBodyFromFile   = "the body is read from a file with @"
	ReasonBodyShell      = "the body is built from a shell substitution that breaks the JSON"
	ReasonBodyForm       = "the body is form data"
	ReasonBodyNotJSON    = "the body is not readable as JSON"
	ReasonBodyNotObject  = "the body is JSON but not an object"
	ReasonBodyUnfinished = "the command's quoting does not end inside its code block"
)

// Command is one curl command of a Markdown file that sends a body to a path
// under /api/.
type Command struct {
	File   string
	Line   int // line of the word curl, counted from 1
	Method string
	Path   string // from /api/ on, without query or fragment
	Keys   []string
	// Unread is the reason the body gave no keys; empty when Keys were read.
	Unread string
}

// Route is the command's method and path as the document writes them.
func (c Command) Route() string { return c.Method + " " + c.Path }

type word struct {
	val   string
	shell bool // holds a $variable, $(...) or `...` the shell would expand
}

// MarkdownCommands returns the curl commands in the fenced code blocks of
// src that send a body to a path under /api/.
func MarkdownCommands(file, src string) []Command {
	var out []Command
	lines := strings.Split(src, "\n")
	inFence := false
	var fence string
	var block []string
	blockStart := 0
	for i, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimLeft(line, " \t>")
		if !inFence {
			if f := fenceOf(trimmed); f != "" {
				inFence, fence, block, blockStart = true, f, nil, i+2
			}
			continue
		}
		if f := fenceOf(trimmed); f != "" && f[0] == fence[0] && len(f) >= len(fence) && strings.TrimSpace(trimmed[len(f):]) == "" {
			out = append(out, blockCommands(file, strings.Join(block, "\n"), blockStart)...)
			inFence = false
			continue
		}
		block = append(block, line)
	}
	if inFence {
		out = append(out, blockCommands(file, strings.Join(block, "\n"), blockStart)...)
	}
	return out
}

func fenceOf(trimmed string) string {
	for _, ch := range []byte{'`', '~'} {
		n := 0
		for n < len(trimmed) && trimmed[n] == ch {
			n++
		}
		if n >= 3 {
			return trimmed[:n]
		}
	}
	return ""
}

// curlAt matches the word curl where a shell would start a command: at the
// start of a line, after a prompt, or after ( | ; & or a backquote.
var curlAt = regexp.MustCompile("(?m)(?:^|[\\s(|;&`])curl(?:[ \\t\\\\])")

func blockCommands(file, text string, firstLine int) []Command {
	var out []Command
	pos := 0
	for pos < len(text) {
		loc := curlAt.FindStringIndex(text[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[1] - 1 // just after the word curl
		wordAt := start - len("curl")
		lineStart := strings.LastIndexByte(text[:wordAt], '\n') + 1
		if strings.HasPrefix(strings.TrimLeft(text[lineStart:wordAt], " \t"), "#") {
			pos = start // a shell comment that talks about curl
			continue
		}
		words, end, finished := shellWords(text, start)
		pos = end
		if pos <= start {
			pos = start + 1
		}
		cmd, ok := commandOf(words)
		if !ok {
			continue
		}
		cmd.File = file
		cmd.Line = firstLine + strings.Count(text[:wordAt], "\n")
		if !finished && cmd.Unread == "" {
			cmd.Keys, cmd.Unread = nil, ReasonBodyUnfinished
		}
		out = append(out, cmd)
	}
	return out
}

// shellWords splits one command starting at pos into the words a POSIX shell
// would pass, without expanding anything. A backslash before a newline joins
// the lines; a quoted string may run over several lines. It stops at an
// unquoted newline, | ; & or ) and returns the offset it stopped at. finished
// is false when a quote was still open at the end of the text.
func shellWords(text string, pos int) (words []word, end int, finished bool) {
	i := pos
	n := len(text)
	for i < n {
		// Between words.
		c := text[i]
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '\\' {
			if j := continuationEnd(text, i); j > 0 {
				i = j
				continue
			}
		}
		if c == '\n' || c == '|' || c == ';' || c == '&' || c == ')' {
			return words, i, true
		}
		if c == '#' {
			for i < n && text[i] != '\n' {
				i++
			}
			return words, i, true
		}
		// One word.
		var b strings.Builder
		w := word{}
	wordLoop:
		for i < n {
			c = text[i]
			switch {
			case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '|' || c == ';' || c == '&' || c == ')':
				break wordLoop
			case c == '\'':
				j := strings.IndexByte(text[i+1:], '\'')
				if j < 0 {
					return words, n, false
				}
				b.WriteString(text[i+1 : i+1+j])
				i += j + 2
			case c == '"':
				i++
				closed := false
				for i < n {
					d := text[i]
					if d == '"' {
						i++
						closed = true
						break
					}
					if d == '\\' && i+1 < n {
						switch text[i+1] {
						case '"', '\\', '$', '`':
							b.WriteByte(text[i+1])
							i += 2
							continue
						case '\n':
							i += 2
							continue
						}
					}
					if d == '$' && i+1 < n && text[i+1] == '(' {
						j := parenEnd(text, i+1)
						b.WriteString(text[i:j])
						w.shell = true
						i = j
						continue
					}
					if d == '`' || (d == '$' && i+1 < n && isVarStart(text[i+1])) {
						w.shell = true
					}
					b.WriteByte(d)
					i++
				}
				if !closed {
					return words, n, false
				}
			case c == '\\':
				if j := continuationEnd(text, i); j > 0 {
					i = j
					continue
				}
				if i+1 < n {
					b.WriteByte(text[i+1])
				}
				i += 2
			case c == '$' && i+1 < n && text[i+1] == '(':
				j := parenEnd(text, i+1)
				b.WriteString(text[i:j])
				w.shell = true
				i = j
			case c == '`':
				j := strings.IndexByte(text[i+1:], '`')
				if j < 0 {
					return words, n, false
				}
				b.WriteString(text[i : i+j+2])
				w.shell = true
				i += j + 2
			default:
				if c == '$' && i+1 < n && isVarStart(text[i+1]) {
					w.shell = true
				}
				b.WriteByte(c)
				i++
			}
		}
		w.val = b.String()
		words = append(words, w)
	}
	return words, n, true
}

// continuationEnd returns the offset after a backslash that ends a line
// (spaces before the newline are forgiven), or 0 when text[i] is not one.
func continuationEnd(text string, i int) int {
	j := i + 1
	for j < len(text) && (text[j] == ' ' || text[j] == '\t' || text[j] == '\r') {
		j++
	}
	if j < len(text) && text[j] == '\n' {
		return j + 1
	}
	return 0
}

// parenEnd returns the offset after the parenthesis that closes text[open].
func parenEnd(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(text)
}

func isVarStart(c byte) bool {
	return c == '{' || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// Short and long curl options that take a value, other than the ones read
// below. A value must be skipped so a header or an output file that happens
// to hold /api/ is not taken for the URL.
var (
	shortWithValue = "HoubcwmTxKEeArDCyYzUFdX"
	longWithValue  = map[string]bool{
		"--header": true, "--output": true, "--user": true, "--cookie": true, "--cookie-jar": true,
		"--write-out": true, "--max-time": true, "--connect-timeout": true, "--retry": true,
		"--retry-delay": true, "--retry-max-time": true, "--upload-file": true, "--cacert": true,
		"--cert": true, "--key": true, "--proxy": true, "--config": true, "--resolve": true,
		"--referer": true, "--user-agent": true, "--range": true, "--dump-header": true,
		"--oauth2-bearer": true, "--capath": true, "--limit-rate": true, "--max-redirs": true,
		"--unix-socket": true, "--interface": true, "--proxy-user": true, "--aws-sigv4": true,
		"--cert-type": true, "--key-type": true, "--pass": true, "--ciphers": true, "--proto": true,
	}
	longData = map[string]bool{"--data": true, "--data-raw": true, "--data-binary": true, "--data-ascii": true, "--json": true}
	longForm = map[string]bool{"--data-urlencode": true, "--form": true, "--form-string": true}
)

type bodyArg struct {
	word
	form bool
}

// commandOf reads curl's arguments. ok is false when the command sends no
// body or its URL has no path under /api/.
func commandOf(words []word) (cmd Command, ok bool) {
	var bodies []bodyArg
	var urls []string
	method := ""
	get := false
	for i := 0; i < len(words); i++ {
		w := words[i]
		next := func() (word, bool) {
			if i+1 < len(words) {
				i++
				return words[i], true
			}
			return word{}, false
		}
		v := w.val
		switch {
		case strings.HasPrefix(v, "--"):
			name, value, attached := strings.Cut(v, "=")
			take := func() (word, bool) {
				if attached {
					return word{val: value, shell: w.shell}, true
				}
				return next()
			}
			switch {
			case name == "--request":
				if a, has := take(); has {
					method = strings.ToUpper(a.val)
				}
			case name == "--url":
				if a, has := take(); has {
					urls = append(urls, a.val)
				}
			case name == "--get":
				get = true
			case longData[name]:
				if a, has := take(); has {
					bodies = append(bodies, bodyArg{word: a})
				}
			case longForm[name]:
				if a, has := take(); has {
					bodies = append(bodies, bodyArg{word: a, form: true})
				}
			case longWithValue[name]:
				take()
			}
		case strings.HasPrefix(v, "-") && len(v) > 1:
			// A cluster of short options: the first one that takes a value
			// takes the rest of the word, or the next word.
			for j := 1; j < len(v); j++ {
				ch := v[j]
				if ch == 'G' {
					get = true
					continue
				}
				if !strings.ContainsRune(shortWithValue, rune(ch)) {
					continue
				}
				a := word{val: v[j+1:], shell: w.shell}
				has := a.val != ""
				if !has {
					a, has = next()
				}
				if has {
					switch ch {
					case 'X':
						method = strings.ToUpper(a.val)
					case 'd':
						bodies = append(bodies, bodyArg{word: a})
					case 'F':
						bodies = append(bodies, bodyArg{word: a, form: true})
					}
				}
				break
			}
		default:
			urls = append(urls, v)
		}
	}
	if len(bodies) == 0 || get {
		return Command{}, false
	}
	path := ""
	for _, u := range urls {
		if at := strings.Index(u, "/api/"); at >= 0 {
			path = u[at:]
			break
		}
	}
	if path == "" {
		return Command{}, false
	}
	if at := strings.IndexAny(path, "?#"); at >= 0 {
		path = path[:at]
	}
	if method == "" {
		method = "POST"
	}
	cmd = Command{Method: method, Path: path}
	cmd.Keys, cmd.Unread = bodyKeys(bodies)
	return cmd, true
}

var formPair = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]+=`)

// bodyKeys returns the top-level keys of the JSON object the body options
// send, sorted, or the reason they cannot be read.
func bodyKeys(bodies []bodyArg) ([]string, string) {
	if len(bodies) > 1 {
		return nil, ReasonBodyForm // curl joins several data options with &
	}
	b := bodies[0]
	text := strings.TrimSpace(b.val)
	if b.form {
		return nil, ReasonBodyForm
	}
	if strings.HasPrefix(text, "@") {
		return nil, ReasonBodyFromFile
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &object); err != nil {
		var any interface{}
		switch {
		case json.Unmarshal([]byte(text), &any) == nil:
			return nil, ReasonBodyNotObject
		case b.shell:
			return nil, ReasonBodyShell
		case formPair.MatchString(text):
			return nil, ReasonBodyForm
		}
		return nil, ReasonBodyNotJSON
	}
	if object == nil {
		return nil, ReasonBodyNotObject
	}
	keys := make([]string, 0, len(object))
	for k := range object {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, ""
}
