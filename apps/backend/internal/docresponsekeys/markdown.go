package docresponsekeys

import (
	"regexp"
	"strings"
)

// Block is one fenced JSON block a page presents as a response.
type Block struct {
	File string   // the Markdown file, slash-separated, under the repository root
	Line int      // the line (1-based) of the opening fence
	Body []string // the lines between the fences
	Why  string   // the label or sentence that makes it a response
}

// How docs/API.md and docs/api/direct-api-usage.md mark a response, as read
// off the pages. Only a fence opened as ```json is looked at; a fence with no
// language holds request headers or a command's output. Above such a fence
// the pages put one of three things, and ResponseBlocks asks for them in this
// order:
//
//  1. A label directly above the fence, blank lines aside: a bold line
//     ("**Response:**", "**Response** (200):", "**Response (201 Created):**
//     the channel.", "**A rule in an answer:**") or a heading
//     ("### Response"). The block is a response when the label begins with
//     "Response" or has the word "answer" in it. Under "**Request:**",
//     "**Request Body:**", "### Request Body" or any other label
//     ("### Webhook Payload") it is not one. A label may run on as a
//     paragraph of several lines; its first line decides.
//
//  2. A sentence directly above the fence that says the block is what the
//     server answers: it has the word "answer", "answers" or "answered"
//     ("A refused request answers 429 ... and this body:"), or a status in
//     backticks beside the word "body" ("The `409` body for a suspended
//     agent:"). Such a block is a response whatever label stands further up:
//     the 403 body under the "**Request:**" of the provider settings is one.
//
//  3. A sentence that says neither. The block then belongs to the label in
//     force, the nearest bold line or heading above it: under
//     "**Response:**" it carries on the response (the externalIdentity
//     member of GET /api/v1/agents/{id}), under anything else it is not one.
//     This is how the messages the server sends out, which are not answers
//     to the caller, are left aside: the export line under "#### The chain
//     as a file", and the bodies under "### Slack message", "### PagerDuty
//     event" and "### Teams message".
//
// Rule 3 reads one block generously: the registration with packageEcosystem
// under the "**Response:**" of POST /api/v1/mcp-servers is a body the caller
// sends. The page says beneath it that the answer carries the same members,
// so it is checked as one.
//
// JSON written inside a sentence or a table cell is not a fenced block and is
// not read.

var (
	fenceLine   = regexp.MustCompile("^\\s*(`{3,}|~{3,})\\s*([A-Za-z0-9_+-]*)")
	headingLine = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*\s*$`)
	boldLine    = regexp.MustCompile(`^\*\*(.+?)\*\*`)
	answerWord  = regexp.MustCompile(`(?i)\banswer(s|ed)?\b`)
	statusBody  = regexp.MustCompile("`[1-5][0-9][0-9]`")
	bodyWord    = regexp.MustCompile(`(?i)\bbody\b`)
)

// labelText returns the text of a label line, and whether the line is one: a
// heading, or a line that starts with bold text.
func labelText(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if m := headingLine.FindStringSubmatch(line); m != nil {
		return m[1], true
	}
	if m := boldLine.FindStringSubmatch(line); m != nil {
		return m[1], true
	}
	return "", false
}

// labelSaysResponse reports whether a label's text marks a response.
func labelSaysResponse(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(strings.ToLower(text), "response") || answerWord.MatchString(text)
}

// sentenceSaysResponse reports whether the prose directly above a fence says
// the block is what the server answers.
func sentenceSaysResponse(prose string) bool {
	return answerWord.MatchString(prose) || (statusBody.MatchString(prose) && bodyWord.MatchString(prose))
}

// jsonFence reports whether a fence's language names JSON.
func jsonFence(lang string) bool {
	switch strings.ToLower(lang) {
	case "json", "jsonc", "json5":
		return true
	}
	return false
}

// ResponseBlocks returns the fenced JSON blocks of one Markdown text that the
// page presents as a response, in the order of the page.
func ResponseBlocks(file, text string) []Block {
	var (
		blocks   []Block
		para     []string // the paragraph being read
		lead     []string // the last whole paragraph, kept across blank lines
		label    string   // the label in force
		hasLabel bool
		inFence  bool
		fence    string // the marker that opened the fence
		current  *Block // the block being read, nil in a fence that is not one
	)
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if inFence {
			if m := fenceLine.FindStringSubmatch(line); m != nil && m[2] == "" &&
				m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(line) == m[1] {
				if current != nil {
					blocks = append(blocks, *current)
				}
				inFence, current = false, nil
				para, lead = nil, nil
				continue
			}
			if current != nil {
				current.Body = append(current.Body, line)
			}
			continue
		}
		if m := fenceLine.FindStringSubmatch(line); m != nil {
			inFence, fence = true, m[1]
			if len(para) > 0 {
				lead = para
			}
			para = nil
			if !jsonFence(m[2]) {
				continue
			}
			why, ok := "", false
			switch {
			case len(lead) > 0:
				if text, isLabel := labelText(lead[0]); isLabel {
					why, ok = strings.TrimSpace(lead[0]), labelSaysResponse(text)
				} else if prose := strings.Join(lead, " "); sentenceSaysResponse(prose) {
					why, ok = strings.TrimSpace(lead[len(lead)-1]), true
				} else if hasLabel {
					why, ok = label, labelSaysResponse(label)
				}
			case hasLabel:
				why, ok = label, labelSaysResponse(label)
			}
			if ok {
				current = &Block{File: file, Line: i + 1, Why: why}
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			if len(para) > 0 {
				lead = para
			}
			para = nil
			continue
		}
		if text, ok := labelText(line); ok {
			label, hasLabel = text, true
		}
		para = append(para, line)
	}
	return blocks
}
