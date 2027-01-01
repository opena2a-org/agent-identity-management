package subqueryscope

import (
	"regexp"
	"strings"
)

// hole stands in a text for a part the Go code adds at run time.
const hole = "\x00"

type kind int

const (
	kWord   kind = iota // a keyword or a name, bare or double-quoted
	kString             // a single-quoted value
	kBind               // a bind parameter: $1, or $ before a format verb
	kNumber             // a number
	kPunct              // any other single character
	kHole               // a part added at run time: a joined value or a format verb
)

type tok struct {
	kind   kind
	text   string // a bare word in lower case, otherwise as written
	quoted bool   // a double-quoted name
	upper  bool   // a bare word written in capitals
}

// is reports whether the token is one of the given keywords, written in lower case.
func (t tok) is(words ...string) bool {
	if t.kind != kWord || t.quoted {
		return false
	}
	for _, w := range words {
		if t.text == w {
			return true
		}
	}
	return false
}

func (t tok) punct(c string) bool { return t.kind == kPunct && t.text == c }

var (
	formatVerb = regexp.MustCompile(`^%(\[\d+\])?[-+#0]*\d*(\.\d+)?[a-zA-Z]`)
	dollarTag  = regexp.MustCompile(`^\$([A-Za-z_][A-Za-z0-9_]*)?\$`)
	bindNumber = regexp.MustCompile(`^\$\d+`)
)

func identStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

func identPart(c byte) bool { return identStart(c) || digit(c) }

// lex splits a text into tokens. Comments are dropped and a single-quoted
// value is one token whatever it holds. The delimiters of a dollar-quoted body
// are dropped, so the body of a DO block is read as statements.
func lex(s string) []tok {
	var out []tok
	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		rest := s[i:]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case strings.HasPrefix(rest, "--"):
			for i < n && s[i] != '\n' {
				i++
			}
		case strings.HasPrefix(rest, "/*"):
			if j := strings.Index(rest[2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				i = n
			}
		case c == '\'':
			j := i + 1
			for j < n {
				if s[j] == '\'' {
					if j+1 < n && s[j+1] == '\'' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			j = min(j+1, n)
			out = append(out, tok{kind: kString, text: s[i:j]})
			i = j
		case c == '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				i++
				continue
			}
			out = append(out, tok{kind: kWord, text: s[i+1 : i+1+j], quoted: true})
			i += j + 2
		case c == hole[0]:
			out = append(out, tok{kind: kHole})
			i++
		case c == '%':
			if verb := formatVerb.FindString(rest); verb != "" {
				out = append(out, tok{kind: kHole})
				i += len(verb)
			} else {
				out = append(out, tok{kind: kPunct, text: "%"})
				i++
			}
		case c == '$':
			if tag := dollarTag.FindString(rest); tag != "" {
				i += len(tag)
			} else if bind := bindNumber.FindString(rest); bind != "" {
				out = append(out, tok{kind: kBind, text: bind})
				i += len(bind)
			} else if verb := formatVerb.FindString(rest[1:]); verb != "" {
				out = append(out, tok{kind: kBind, text: "$" + verb})
				i += 1 + len(verb)
			} else {
				out = append(out, tok{kind: kPunct, text: "$"})
				i++
			}
		case identStart(c):
			j := i + 1
			for j < n && identPart(s[j]) {
				j++
			}
			out = append(out, tok{kind: kWord, text: strings.ToLower(s[i:j]), upper: s[i:j] == strings.ToUpper(s[i:j])})
			i = j
		case digit(c):
			j := i + 1
			for j < n && (identPart(s[j]) || s[j] == '.') {
				j++
			}
			out = append(out, tok{kind: kNumber, text: s[i:j]})
			i = j
		default:
			out = append(out, tok{kind: kPunct, text: string(c)})
			i++
		}
	}
	return out
}
