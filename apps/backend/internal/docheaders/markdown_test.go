package docheaders

import (
	"regexp"
	"strings"
)

// Reasons a header option cannot be read as "Name: value".
const (
	reasonFromFile   = "the header is read from a file with @, so the command does not show what is sent"
	reasonFromShell  = "the header comes from a shell variable or substitution, so the command does not show what is sent"
	reasonNotAHeader = "the option's value is not in the form Name: value"
)

// docHeader is one -H or --header option of a curl command.
type docHeader struct {
	line   int    // line of the option, counted from 1
	name   string // as the document writes it; empty when unread is set
	value  string // after the colon, trimmed
	shown  string // the option's value as the document writes it, for unread ones
	unread string // the reason the option gave no name
}

// docCommand is one curl command of a fenced code block.
type docCommand struct {
	file    string
	line    int // line of the word curl, counted from 1
	urls    []string
	headers []docHeader
}

// addressedToAIM restates the rule of internal/curlbodydocs: one of the
// command's URLs has a path under /api/.
func (c docCommand) addressedToAIM() bool {
	for _, u := range c.urls {
		if strings.Contains(u, "/api/") {
			return true
		}
	}
	return false
}

type shellWord struct {
	val   string
	at    int  // offset of the word's first character in the block
	shell bool // holds a $variable, $(...) or `...` the shell would expand
}

// markdownCommands returns the curl commands in the fenced code blocks of
// src, whatever they are addressed to.
func markdownCommands(file, src string) []docCommand {
	var out []docCommand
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

func blockCommands(file, text string, firstLine int) []docCommand {
	var out []docCommand
	lineOf := func(offset int) int { return firstLine + strings.Count(text[:offset], "\n") }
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
		words, end := shellWords(text, start)
		pos = end
		if pos <= start {
			pos = start + 1
		}
		cmd := commandOf(words, lineOf)
		cmd.file = file
		cmd.line = lineOf(wordAt)
		out = append(out, cmd)
	}
	return out
}

// shellWords splits one command starting at pos into the words a POSIX shell
// would pass, without expanding anything. A backslash before a newline joins
// the lines; a quoted string may run over several lines. It stops at an
// unquoted newline, | ; & or ) and returns the offset it stopped at. A quote
// still open at the end of the block ends the command there.
func shellWords(text string, pos int) (words []shellWord, end int) {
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
			return words, i
		}
		if c == '#' {
			for i < n && text[i] != '\n' {
				i++
			}
			return words, i
		}
		// One word.
		var b strings.Builder
		w := shellWord{at: i}
	wordLoop:
		for i < n {
			c = text[i]
			switch {
			case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '|' || c == ';' || c == '&' || c == ')':
				break wordLoop
			case c == '\'':
				j := strings.IndexByte(text[i+1:], '\'')
				if j < 0 {
					b.WriteString(text[i+1:])
					i = n
					break wordLoop
				}
				b.WriteString(text[i+1 : i+1+j])
				i += j + 2
			case c == '"':
				i++
				for i < n {
					d := text[i]
					if d == '"' {
						i++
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
					b.WriteString(text[i:])
					w.shell = true
					i = n
					break wordLoop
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
		if i > n {
			i = n
		}
		w.val = b.String()
		words = append(words, w)
	}
	return words, n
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

// Short and long curl options that take a value. A value must be skipped so a
// header or an output file that happens to hold /api/ is not taken for the
// URL. They are the options internal/curlbodydocs skips, with its data and
// form options added: here a body is one more value to step over.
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
		"--request": true,
		"--data":    true, "--data-raw": true, "--data-binary": true, "--data-ascii": true, "--json": true,
		"--data-urlencode": true, "--form": true, "--form-string": true,
	}
)

// commandOf reads curl's arguments: its URLs and its header options.
func commandOf(words []shellWord, lineOf func(int) int) docCommand {
	var cmd docCommand
	for i := 0; i < len(words); i++ {
		w := words[i]
		next := func() (shellWord, bool) {
			if i+1 < len(words) {
				i++
				return words[i], true
			}
			return shellWord{}, false
		}
		v := w.val
		switch {
		case strings.HasPrefix(v, "--"):
			name, value, attached := strings.Cut(v, "=")
			take := func() (shellWord, bool) {
				if attached {
					return shellWord{val: value, at: w.at, shell: w.shell}, true
				}
				return next()
			}
			switch {
			case name == "--url":
				if a, has := take(); has {
					cmd.urls = append(cmd.urls, a.val)
				}
			case name == "--header":
				if a, has := take(); has {
					cmd.headers = append(cmd.headers, headerOf(a, lineOf(w.at))...)
				}
			case longWithValue[name]:
				take()
			}
		case strings.HasPrefix(v, "-") && len(v) > 1:
			// A cluster of short options: the first one that takes a value
			// takes the rest of the word, or the next word.
			for j := 1; j < len(v); j++ {
				ch := v[j]
				if !strings.ContainsRune(shortWithValue, rune(ch)) {
					continue
				}
				a := shellWord{val: v[j+1:], at: w.at, shell: w.shell}
				has := a.val != ""
				if !has {
					a, has = next()
				}
				if has && ch == 'H' {
					cmd.headers = append(cmd.headers, headerOf(a, lineOf(w.at))...)
				}
				break
			}
		default:
			cmd.urls = append(cmd.urls, v)
		}
	}
	return cmd
}

// headerName is an HTTP field name (RFC 9110 token).
var headerName = regexp.MustCompile("^[A-Za-z0-9!#%&'*+.^_`|~-]+$")

// headerOf reads the value of one header option. "Name:" with nothing after
// the colon makes curl send no such header, and gives none here.
func headerOf(w shellWord, line int) []docHeader {
	text := strings.TrimSpace(w.val)
	unread := func(reason string) []docHeader {
		return []docHeader{{line: line, shown: text, unread: reason}}
	}
	if strings.HasPrefix(text, "@") {
		return unread(reasonFromFile)
	}
	name, value, colon := strings.Cut(text, ":")
	if !colon {
		if bare, _, semicolon := strings.Cut(text, ";"); semicolon && headerName.MatchString(bare) {
			// "Name;" sends the header with an empty value.
			return []docHeader{{line: line, name: bare}}
		}
		if w.shell {
			return unread(reasonFromShell)
		}
		return unread(reasonNotAHeader)
	}
	name = strings.TrimSpace(name)
	if !headerName.MatchString(name) {
		if w.shell && strings.Contains(name, "$") {
			return unread(reasonFromShell)
		}
		return unread(reasonNotAHeader)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return []docHeader{{line: line, name: name, value: value}}
}
