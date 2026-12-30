package envdocs

import (
	"sort"
	"strings"
	"testing"
)

// gap is one name that breaks a rule today, with the file that shows it.
type gap struct {
	name string
	// file is a path from the repository's root: for exampleGaps the example
	// file that assigns the name, for backendGaps a Go file that reads it.
	file string
}

// exampleGaps are the names .env.example or .env.quickstart assigns that no
// program file of the repository names. There is none today.
//
// Write a name here in lower case; the test gives it its upper case back.
// sdk/typescript/tests/docs-env-vars.test.ts takes a name written in upper
// case in any file under apps/ as read, this file included, so a name listed
// here as it is spelt would turn that test's own entry for it stale.
var exampleGaps = []gap{}

// backendGaps are the names the backend's non-test Go source reads from the
// environment that neither example file and no Markdown file at the root or
// under docs/ names. The file is the first, by path, of those that read it.
var backendGaps = []gap{
	{name: "A2A_MIN_TRUST_SCORE", file: "apps/backend/internal/application/a2a_service.go"},
	{name: "A2A_NONCE_EXPIRY_MINUTES", file: "apps/backend/internal/application/a2a_service.go"},
	{name: "ADMIN_NAME", file: "apps/backend/internal/config/config.go"},
	{name: "AIM_PUBLIC_URL", file: "apps/backend/internal/interfaces/http/handlers/sdk_handler.go"},
	{name: "AWS_SECRETS_KMS_KEY_ID", file: "apps/backend/internal/config/config.go"},
	{name: "AWS_SECRETS_PREFIX", file: "apps/backend/internal/config/config.go"},
	{name: "GOOGLE_REDIRECT_URI", file: "apps/backend/internal/infrastructure/auth/oauth.go"},
	{name: "GOOGLE_REDIRECT_URL", file: "apps/backend/internal/config/config.go"},
	{name: "MCP_MIN_AGENTS_FOR_CONSENSUS", file: "apps/backend/internal/application/mcp_attestation_service.go"},
	{name: "MCP_MIN_AGENT_TRUST_FOR_ATTESTATION", file: "apps/backend/internal/application/mcp_attestation_service.go"},
	{name: "MCP_MIN_OWNERS_FOR_CONSENSUS", file: "apps/backend/internal/application/mcp_attestation_service.go"},
	{name: "MCP_WARN_AGENT_TRUST_THRESHOLD", file: "apps/backend/internal/application/mcp_attestation_service.go"},
	{name: "MICROSOFT_REDIRECT_URI", file: "apps/backend/internal/infrastructure/auth/oauth.go"},
	{name: "MICROSOFT_REDIRECT_URL", file: "apps/backend/internal/config/config.go"},
	{name: "OKTA_REDIRECT_URI", file: "apps/backend/internal/infrastructure/auth/oauth.go"},
	{name: "OKTA_REDIRECT_URL", file: "apps/backend/internal/config/config.go"},
	{name: "OP_CONNECT_TOKEN", file: "apps/backend/internal/config/config.go"},
	{name: "OP_VAULT_UUID", file: "apps/backend/internal/config/config.go"},
	{name: "OTEL_SERVICE_NAME", file: "apps/backend/internal/telemetry/init.go"},
	{name: "RATE_LIMIT_DEFAULT_MAX", file: "apps/backend/internal/interfaces/http/middleware/redis_rate_limit.go"},
	{name: "RATE_LIMIT_DEFAULT_WINDOW_SEC", file: "apps/backend/internal/interfaces/http/middleware/redis_rate_limit.go"},
	{name: "RATE_LIMIT_STRICT_MAX", file: "apps/backend/internal/interfaces/http/middleware/redis_rate_limit.go"},
	{name: "RATE_LIMIT_STRICT_WINDOW_SEC", file: "apps/backend/internal/interfaces/http/middleware/redis_rate_limit.go"},
	{name: "SUPPORT_EMAIL", file: "apps/backend/internal/application/registration_service.go"},
	{name: "VAULT_AUTH_PATH", file: "apps/backend/internal/config/config.go"},
	{name: "VAULT_JWT", file: "apps/backend/internal/infrastructure/secrets/hashicorp_vault.go"},
	{name: "VAULT_MOUNT_PATH", file: "apps/backend/internal/config/config.go"},
	{name: "VAULT_NAMESPACE", file: "apps/backend/internal/config/config.go"},
	{name: "VAULT_ROLE", file: "apps/backend/internal/config/config.go"},
	{name: "VAULT_TOKEN", file: "apps/backend/internal/config/config.go"},
}

// ownFolder holds the lists above, which name variables and read none.
const ownFolder = backendFolder + "/internal/envdocs"

func root(t *testing.T) string {
	t.Helper()
	dir, err := repoRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// hold compares the gaps found, as name -> the files that show the gap, with
// a list: a found name must have an entry, and an entry must name a gap that
// is found and a file that shows it.
func hold(t *testing.T, found map[string][]string, listed []gap, list, mend string) {
	t.Helper()
	entries := map[string]bool{}
	for _, g := range listed {
		if entries[g.name] {
			t.Errorf("%s lists %s twice", list, g.name)
		}
		entries[g.name] = true
		files, isGap := found[g.name]
		switch {
		case !isGap:
			t.Errorf("%s lists %s (%s), which is not a gap any more: take it off the list", list, g.name, g.file)
		case !contains(files, g.file):
			t.Errorf("%s lists %s with %s, and the gap shows in %s: correct the entry", list, g.name, g.file, strings.Join(files, ", "))
		}
	}
	var names []string
	for name := range found {
		if !entries[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		t.Errorf("%s (%s): %s, or list it in %s", name, found[name][0], mend, list)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestEnvExampleNamesAreRead(t *testing.T) {
	dir := root(t)
	assigned, err := exampleNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	words, err := treeWords(dir, ownFolder)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) == 0 {
		t.Fatal("no word was read from the files of the repository")
	}

	// The check itself: a name no file holds is reported, one a file holds is not.
	made := strings.Join([]string{"AIM", "NOTHING", "NAMES", "THIS", "7316"}, "_")
	if got := unnamed([]string{made, "JWT_SECRET"}, words); len(got) != 1 || got[0] != made {
		t.Fatalf("of %s and JWT_SECRET only the first is named by no program file, got %v", made, got)
	}

	found := map[string][]string{}
	for _, file := range exampleFiles {
		if len(assigned[file]) == 0 {
			t.Fatalf("%s: no assigned variable name was collected", file)
		}
		for _, name := range unnamed(assigned[file], words) {
			found[name] = append(found[name], file)
		}
	}

	listed := make([]gap, len(exampleGaps))
	for i, g := range exampleGaps {
		if g.name != strings.ToLower(g.name) {
			t.Errorf("exampleGaps holds %s: write it in lower case", g.name)
		}
		listed[i] = gap{name: strings.ToUpper(g.name), file: g.file}
	}
	hold(t, found, listed, "exampleGaps", "no file of the repository but Markdown and env files names it; take it out of the example file or make a program read it")
}

func TestEnvBackendNamesAreDocumented(t *testing.T) {
	dir := root(t)
	reads, err := backendReads(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reads) == 0 {
		t.Fatalf("no variable name read from the environment was collected under %s", backendFolder)
	}
	documented, err := documentedWords(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(documented) == 0 {
		t.Fatal("no word was read from the example files and the documents")
	}

	// Each way of reading is seen: os.Getenv with a literal, a helper of the
	// repository's own, a function handed its getenv, and a named constant.
	// A way the reader lost would drop names and pass for a document mended.
	for name, file := range map[string]string{
		"DATABASE_URL":           backendFolder + "/cmd/migrate/main.go",
		"JWT_SECRET":             backendFolder + "/internal/config/config.go",
		"POSTGRES_SSL_MODE":      backendFolder + "/cmd/breakglass/main.go",
		"KEYVAULT_MASTER_KEY_ID": backendFolder + "/internal/crypto/keyvault.go",
	} {
		if !contains(reads[name], file) {
			t.Errorf("%s is read in %s, and the reader of the Go source did not see it there (it saw %v)", name, file, reads[name])
		}
	}

	found := map[string][]string{}
	for name, files := range reads {
		if !documented[name] {
			found[name] = files
		}
	}
	hold(t, found, backendGaps, "backendGaps", "the backend reads it and no example file or document names it; name it in "+exampleFiles[0]+" or in a document")
}
