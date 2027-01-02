package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
)

// The admin password aim-bootstrap sets needs twelve characters. Both
// fixtures hold an upper-case letter, a lower-case letter, a digit and a
// special character, so the length is the only rule the first one breaks.
const (
	elevenCharacterPassword = "Fixture-1ab"
	twelveCharacterPassword = "Fixture-1abc"
)

func TestValidateConfig_AdminPasswordNeedsTwelveCharacters(t *testing.T) {
	t.Parallel()
	if len(elevenCharacterPassword) != 11 || len(twelveCharacterPassword) != 12 {
		t.Fatal("the fixtures are not of eleven and twelve characters")
	}
	configWith := func(password string) *BootstrapConfig {
		return &BootstrapConfig{
			AdminEmail:    "admin@example.com",
			AdminPassword: password,
			OrgName:       "Example",
			DatabaseURL:   "postgres://aim@db.internal:5432/aim",
		}
	}

	err := validateConfig(configWith(elevenCharacterPassword))
	if !errors.Is(err, auth.ErrPasswordTooShort) {
		t.Fatalf("eleven characters: got %v, want %v", err, auth.ErrPasswordTooShort)
	}
	if want := "password validation failed: password must be at least 12 characters long"; err.Error() != want {
		t.Errorf("eleven characters: got %q, want %q", err.Error(), want)
	}
	if err := validateConfig(configWith(twelveCharacterPassword)); err != nil {
		t.Errorf("twelve characters: got %v, want no error", err)
	}
}

// The command itself: with DEFAULT_ADMIN_PASSWORD of eleven characters the
// run ends before it opens the database, with the rule and without the
// password; with twelve it goes on to the database, which is a directory
// that holds no socket here.
func TestMainRefusesAnElevenCharacterAdminPassword(t *testing.T) {
	dir := t.TempDir()
	env := func(password string) map[string]string {
		return map[string]string{
			"POSTGRES_HOST":          dir,
			"POSTGRES_PORT":          "6543",
			"POSTGRES_USER":          "aim",
			"POSTGRES_PASSWORD":      helperPassword,
			"POSTGRES_DB":            "aim",
			"DEFAULT_ADMIN_PASSWORD": password,
		}
	}
	const refusal = "Configuration error: password validation failed: password must be at least 12 characters long"

	code, output := runMain(t, env(elevenCharacterPassword))
	if code != 1 {
		t.Errorf("eleven characters: exit code %d, want 1", code)
	}
	if !strings.Contains(output, refusal) {
		t.Errorf("eleven characters: the output does not hold %q:\n%s", refusal, output)
	}
	if strings.Contains(output, "Connecting to database") {
		t.Error("eleven characters: the run went on to the database")
	}
	if strings.Contains(output, elevenCharacterPassword) {
		t.Error("eleven characters: the output holds the password")
	}

	code, output = runMain(t, env(twelveCharacterPassword))
	if code != 1 {
		t.Errorf("twelve characters: exit code %d, want 1", code)
	}
	if strings.Contains(output, "password validation failed") {
		t.Errorf("twelve characters: the password was refused:\n%s", output)
	}
	if want := "Failed to ping database: dial unix " + filepath.Join(dir, ".s.PGSQL.6543"); !strings.Contains(output, want) {
		t.Errorf("twelve characters: the output does not hold %q:\n%s", want, output)
	}
	if strings.Contains(output, twelveCharacterPassword) {
		t.Error("twelve characters: the output holds the password")
	}
}

// The bootstrap guide states the minimum and quotes the refusal; both are the
// ones the command prints.
func TestBootstrapGuideStatesThePasswordRefusalTheCommandPrints(t *testing.T) {
	t.Parallel()
	guide, err := os.ReadFile(filepath.Join(repoRoot, "docs", "guides", "BOOTSTRAP_GUIDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"- **Minimum 12 characters**",
		`### Error: "` + auth.ErrPasswordTooShort.Error() + `"`,
	} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("docs/guides/BOOTSTRAP_GUIDE.md does not hold %q", want)
		}
	}
	if got := auth.ErrPasswordTooShort.Error(); got != "password must be at least 12 characters long" {
		t.Errorf("the refusal is %q", got)
	}
}
