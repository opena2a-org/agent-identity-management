package docresponsekeys

import (
	"strconv"
	"strings"
)

// Key is one object key of a response block.
type Key struct {
	Line int    // the line (1-based) of the Markdown file the key stands on
	Name string // the key
	Path string // the keys it stands under, as "agents[].metadata"; "" at the top
}

// frame is one open object or array of a block.
type frame struct {
	open byte   // '{' or '['
	key  string // the key whose value it is, "" for an element or the top
}

// keyPath writes the keys of the open objects and arrays, outermost first.
func keyPath(stack []frame) string {
	var b strings.Builder
	for _, f := range stack {
		if f.key != "" {
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(f.key)
		}
		if f.open == '[' {
			b.WriteString("[]")
		}
	}
	return b.String()
}

// under reports whether a path runs through the named key.
func under(path, key string) bool {
	for _, part := range strings.Split(path, ".") {
		if strings.TrimSuffix(part, "[]") == key {
			return true
		}
	}
	return false
}

// Keys returns every object key of a block, at every depth, in the order of
// the page. firstLine is the line of the Markdown file the first line of body
// stands on.
//
// The pages do not always write JSON a parser takes: a value may be a
// placeholder (<count>), a run of dots may stand for what is left out, and a
// line may end in a comment. So the block is not parsed as a document. It is
// read as tokens: braces and brackets open and close objects and arrays, a
// string followed by a colon inside an object is a key, and a // or #
// comment, a /* */ comment and everything else between are passed over. A
// key made of dots alone ("...": "same fields as allTime") is the page
// leaving members out, and is not a key. A block that is sound JSON gives
// exactly its keys.
func Keys(body []string, firstLine int) []Key {
	text := strings.Join(body, "\n")
	var (
		keys    []Key
		stack   []frame
		pending string // the key whose value comes next
		line    = firstLine
	)
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '\n':
			line++
		case '#':
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
		case '/':
			if i+1 < len(text) && text[i+1] == '/' {
				for i+1 < len(text) && text[i+1] != '\n' {
					i++
				}
			} else if i+1 < len(text) && text[i+1] == '*' {
				rest := text[i+2:]
				end := strings.Index(rest, "*/")
				if end < 0 {
					end = len(rest)
				} else {
					end += 2
				}
				line += strings.Count(rest[:end], "\n")
				i += 2 + end - 1
			}
		case '{', '[':
			stack = append(stack, frame{open: c, key: pending})
			pending = ""
		case '}', ']':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			pending = ""
		case ',':
			pending = ""
		case '"':
			// A string ends at its closing quote, or at the end of the line
			// when the page left it open.
			j := i + 1
			for j < len(text) && text[j] != '"' && text[j] != '\n' {
				if text[j] == '\\' && j+1 < len(text) && text[j+1] != '\n' {
					j++
				}
				j++
			}
			if j >= len(text) || text[j] != '"' {
				i = j - 1
				continue
			}
			raw := text[i : j+1]
			i = j
			k := j + 1
			for k < len(text) && (text[k] == ' ' || text[k] == '\t') {
				k++
			}
			if k < len(text) && text[k] == ':' && len(stack) > 0 && stack[len(stack)-1].open == '{' {
				name, err := strconv.Unquote(raw)
				if err != nil {
					name = raw[1 : len(raw)-1]
				}
				if strings.Trim(name, ".\u2026 ") != "" {
					keys = append(keys, Key{Line: line, Name: name, Path: keyPath(stack)})
				}
				pending = name
				i = k
			}
		}
	}
	return keys
}
