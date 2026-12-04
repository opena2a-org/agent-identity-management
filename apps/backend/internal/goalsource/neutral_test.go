package goalsource_test

import (
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"
	"testing"
)

// coreFiles are the three files that must name no product: the goal, the
// comparison, and the interface a source implements. A product belongs in an
// implementation under this folder, never in these files.
var coreFiles = []string{
	"../domain/goal.go",
	"../application/goal_check.go",
	"source.go",
}

// productNames is the list this test keeps. A name is matched as a whole
// word, in any letter case. Add a name here when a new source is written.
var productNames = []string{
	"aim", "opena2a",
	"aws", "amazon", "iam", "sts", "cognito", "bedrock",
	"azure", "microsoft", "entra", "active directory",
	"gcp", "google", "vertex",
	"okta", "auth0", "onelogin", "jumpcloud", "duo", "keycloak", "pingidentity",
	"cyberark", "sailpoint", "hashicorp", "vault", "terraform",
	"kubernetes", "k8s", "openshift", "docker", "spiffe", "spire",
	"github", "gitlab", "bitbucket",
	"salesforce", "workday", "servicenow", "snowflake", "databricks", "oracle", "ibm",
	"openai", "anthropic", "claude", "gemini", "copilot",
}

func productPattern() *regexp.Regexp {
	quoted := make([]string, 0, len(productNames))
	for _, n := range productNames {
		quoted = append(quoted, regexp.QuoteMeta(n))
	}
	return regexp.MustCompile(`(?i)(^|[^a-z0-9])(` + strings.Join(quoted, "|") + `)([^a-z0-9]|$)`)
}

// withoutImportPaths returns the source with every import path blanked out.
// An import path is the address of a package in this repository, not a word
// the file says about a source of settings.
func withoutImportPaths(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %s: %v", path, err)
	}
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, path, raw, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("cannot parse %s: %v", path, err)
	}
	text := []byte(string(raw))
	for _, imp := range parsed.Imports {
		from := fset.Position(imp.Path.Pos()).Offset
		to := fset.Position(imp.Path.End()).Offset
		for i := from; i < to; i++ {
			text[i] = ' '
		}
	}
	return string(text)
}

// Test h: no product name in the three core files.
func TestCoreFilesNameNoProduct(t *testing.T) {
	re := productPattern()
	for _, path := range coreFiles {
		text := withoutImportPaths(t, path)
		for n, line := range strings.Split(text, "\n") {
			if m := re.FindStringSubmatch(line); m != nil {
				t.Errorf("%s:%d names the product %q: %s", path, n+1, m[2], strings.TrimSpace(line))
			}
		}
	}
}

// The test above is only worth something if the pattern finds a name when
// one is there.
func TestProductPatternFindsAName(t *testing.T) {
	re := productPattern()
	for _, line := range []string{
		"// reads roles from AWS",
		`const origin = "okta"`,
		"type AzureSource struct{}",
		"// an Active Directory group",
		"vault",
	} {
		probe := line
		if strings.HasPrefix(line, "type Azure") {
			// A name glued into an identifier is found once the identifier is
			// split at its capital letters, as the check below does.
			probe = splitCamel(line)
		}
		if !re.MatchString(probe) {
			t.Errorf("the pattern does not find a product name in %q", line)
		}
	}
	for _, line := range []string{
		"// a claim the export makes",
		"// the kinds a resource accepts",
		"type Pattern struct {",
	} {
		if re.MatchString(line) {
			t.Errorf("the pattern finds a product name in %q", line)
		}
	}
}

// Identifiers glue words together, so the core files are also checked with
// every identifier split at its capital letters.
func TestCoreFilesNameNoProductInsideIdentifiers(t *testing.T) {
	re := productPattern()
	for _, path := range coreFiles {
		text := splitCamel(withoutImportPaths(t, path))
		for n, line := range strings.Split(text, "\n") {
			if m := re.FindStringSubmatch(line); m != nil {
				t.Errorf("%s:%d names the product %q inside an identifier: %s", path, n+1, m[2], strings.TrimSpace(line))
			}
		}
	}
}

var camelEdge = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func splitCamel(s string) string {
	return camelEdge.ReplaceAllString(s, "$1 $2")
}
