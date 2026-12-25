package application

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// docsPythonBlock is one fenced Python example of a page.
type docsPythonBlock struct {
	rel  string
	line int // line of the opening fence, from 1
	code string
}

// docsPythonBlocks returns the fenced Python examples of every Markdown page
// under docs/.
func docsPythonBlocks(t *testing.T, root string) []docsPythonBlock {
	t.Helper()
	var blocks []docsPythonBlock
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		var open bool
		var start int
		var code []string
		for i, line := range strings.Split(aim02ReadFile(t, root, rel), "\n") {
			fence := strings.HasPrefix(strings.TrimSpace(line), "```")
			switch {
			case !open && fence && strings.HasPrefix(strings.TrimSpace(line), "```python"):
				open, start, code = true, i+1, nil
			case open && fence:
				blocks = append(blocks, docsPythonBlock{rel: rel, line: start, code: strings.Join(code, "\n")})
				open = false
			case open:
				code = append(code, line)
			}
		}
		return nil
	})
	require.NoError(t, err)
	return blocks
}

// docsScoreKept matches a Python line that keeps the score of
// get_trust_score()'s answer in a variable, which it captures.
var docsScoreKept = regexp.MustCompile(`(?m)^\s*(\w+)\s*=\s*.*\[['"]score['"]\]\s*$`)

// docsUsesScoreAsNumber reports whether a Python example formats the score of
// get_trust_score()'s answer as a float or compares it with a number: the
// subscripted answer itself, or a variable the example keeps it in. A factor
// value, which is always a number, does not count.
func docsUsesScoreAsNumber(code string) bool {
	names := []string{`\[['"]score['"]\]`}
	for _, kept := range docsScoreKept.FindAllStringSubmatch(code, -1) {
		names = append(names, `\b`+regexp.QuoteMeta(kept[1])+`\b`)
	}
	asNumber := regexp.MustCompile(`(` + strings.Join(names, "|") + `)\s*(:\.\d+f\}|(<=|>=|<|>)\s*[0-9.])`)
	return asNumber.MatchString(code)
}

// get_trust_score() answers an unscored agent, such as one with no
// verification events in the last 30 days, with "score": None. An example
// that formats that score as a float or compares it with a number raises
// TypeError for such an agent, so every example that does either says what it
// does with None first.
func TestTrustScoreDocs_PythonExamplesHandleAnUnscoredAgent(t *testing.T) {
	root := repoRoot(t)

	readers, numeric := 0, 0
	for _, block := range docsPythonBlocks(t, root) {
		if !strings.Contains(block.code, "get_trust_score(") {
			continue
		}
		readers++
		if !docsUsesScoreAsNumber(block.code) {
			continue
		}
		numeric++
		assert.Regexp(t, `\bis (not )?None\b`, block.code,
			"%s:%d: the example uses the score of get_trust_score() as a number and does not handle None, the score of an unscored agent",
			block.rel, block.line)
	}
	// The pages that show get_trust_score() are known: a walk that finds
	// fewer has stopped reading them.
	assert.GreaterOrEqual(t, readers, 14, "examples that call get_trust_score()")
	assert.GreaterOrEqual(t, numeric, 13, "examples that use its score as a number")
}
