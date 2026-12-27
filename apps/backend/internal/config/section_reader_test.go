package config

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// unsetVariable leaves name out of the environment for the test.
func unsetVariable(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
}

// sectionReader returns a reader bound to prefix.
func sectionReader(t *testing.T, prefix string) *SectionReader {
	t.Helper()
	reader, err := NewSectionReader(prefix)
	if err != nil {
		t.Fatalf("NewSectionReader(%q): %v", prefix, err)
	}
	return reader
}

// A reader reads the values set under its prefix with Load's rule for empty
// and unset values.
func TestSectionReaderReadsTheValuesUnderItsPrefix(t *testing.T) {
	t.Setenv("SAMPLE_NAME", "a value")
	t.Setenv("SAMPLE_SPACES", "  ")
	t.Setenv("SAMPLE_EMPTY", "")
	unsetVariable(t, "SAMPLE_UNSET")
	t.Setenv("SAMPLE_BATCH_SIZE", "42")
	t.Setenv("SAMPLE_WAIT", "90s")

	reader := sectionReader(t, "SAMPLE_")
	if got := reader.Prefix(); got != "SAMPLE_" {
		t.Errorf("Prefix() = %q, want SAMPLE_", got)
	}
	if got := reader.String("SAMPLE_NAME", "fallback"); got != "a value" {
		t.Errorf("String of a set variable = %q, want the value", got)
	}
	if got := reader.String("SAMPLE_SPACES", "fallback"); got != "  " {
		t.Errorf("String of a value of spaces = %q, want it as written", got)
	}
	if got := reader.String("SAMPLE_EMPTY", "fallback"); got != "fallback" {
		t.Errorf("String of an empty variable = %q, want the fallback", got)
	}
	if got := reader.String("SAMPLE_UNSET", "fallback"); got != "fallback" {
		t.Errorf("String of an unset variable = %q, want the fallback", got)
	}
	if got := reader.Int("SAMPLE_BATCH_SIZE", 7); got != 42 {
		t.Errorf("Int of a set variable = %d, want 42", got)
	}
	if got := reader.Int("SAMPLE_UNSET", 7); got != 7 {
		t.Errorf("Int of an unset variable = %d, want the fallback", got)
	}
	if got := reader.Int("SAMPLE_EMPTY", 7); got != 7 {
		t.Errorf("Int of an empty variable = %d, want the fallback", got)
	}
	if got := reader.Duration("SAMPLE_WAIT", time.Second); got != 90*time.Second {
		t.Errorf("Duration of a set variable = %s, want 1m30s", got)
	}
	if got := reader.Duration("SAMPLE_UNSET", time.Second); got != time.Second {
		t.Errorf("Duration of an unset variable = %s, want the fallback", got)
	}
	if err := reader.Err(); err != nil {
		t.Errorf("Err() = %v after reads that are all good, want nil", err)
	}
}

// A value under another prefix is not visible to a reader: the read gives
// its fallback, the environment is never asked for the name, and the reader
// keeps the name as its error.
func TestSectionReaderRefusesANameOutsideItsPrefix(t *testing.T) {
	t.Setenv("OTHER_BATCH_SIZE", "42")
	t.Setenv("OTHER_NAME", "of another section")
	t.Setenv("OTHER_WAIT", "90s")
	t.Setenv("JWT_SECRET", "a-secret-of-the-server-that-no-section-reads")
	t.Setenv("SAMPLEX", "not under the prefix")
	t.Setenv("SAMPLE_", "the prefix alone")
	t.Setenv("SAMPLE_lower", "not a variable's name")

	for _, name := range []string{"OTHER_NAME", "JWT_SECRET", "SAMPLEX", "SAMPLE_", "SAMPLE_lower", "SAMPLE__X", ""} {
		t.Run("String "+name, func(t *testing.T) {
			asked := recordLookups(t)
			reader := sectionReader(t, "SAMPLE_")
			if got := reader.String(name, "fallback"); got != "fallback" {
				t.Errorf("String(%q) = %q, want the fallback", name, got)
			}
			if len(asked) != 0 {
				t.Errorf("the environment was asked for %q, want no lookup", sortedNames(asked))
			}
			var keyErr *SectionKeyError
			if err := reader.Err(); err == nil {
				t.Fatalf("Err() = nil after a read of %q, want the name refused", name)
			} else if keyErr = err.(*SectionKeyError); keyErr.Key != name {
				t.Errorf("Err() names %q, want %q", keyErr.Key, name)
			}
		})
	}

	asked := recordLookups(t)
	reader := sectionReader(t, "SAMPLE_")
	if got := reader.Int("OTHER_BATCH_SIZE", 7); got != 7 {
		t.Errorf("Int of another prefix = %d, want the fallback", got)
	}
	if got := reader.Duration("OTHER_WAIT", time.Second); got != time.Second {
		t.Errorf("Duration of another prefix = %s, want the fallback", got)
	}
	if len(asked) != 0 {
		t.Errorf("the environment was asked for %q, want no lookup", sortedNames(asked))
	}
	// The first refusal is the one kept.
	if err := reader.Err(); err == nil || !strings.HasPrefix(err.Error(), "OTHER_BATCH_SIZE: ") {
		t.Errorf("Err() = %v, want the first name refused, OTHER_BATCH_SIZE", err)
	}
}

// A number or a duration that does not parse gives the fallback and is kept
// as the reader's error, which names the variable and not its value.
func TestSectionReaderKeepsAValueThatDoesNotParse(t *testing.T) {
	t.Setenv("SAMPLE_BATCH_SIZE", "many-items")
	t.Setenv("SAMPLE_WAIT", "a-long-while")

	reader := sectionReader(t, "SAMPLE_")
	if got := reader.Int("SAMPLE_BATCH_SIZE", 7); got != 7 {
		t.Errorf("Int of a value that is no number = %d, want the fallback", got)
	}
	err := reader.Err()
	if err == nil || err.Error() != "SAMPLE_BATCH_SIZE: the value is not a whole number" {
		t.Errorf("Err() = %v, want SAMPLE_BATCH_SIZE named as not a whole number", err)
	}

	reader = sectionReader(t, "SAMPLE_")
	if got := reader.Duration("SAMPLE_WAIT", time.Second); got != time.Second {
		t.Errorf("Duration of a value that is no duration = %s, want the fallback", got)
	}
	err = reader.Err()
	if err == nil || err.Error() != "SAMPLE_WAIT: the value is not a duration such as 30s or 5m" {
		t.Errorf("Err() = %v, want SAMPLE_WAIT named as not a duration", err)
	}
	if strings.Contains(err.Error(), "a-long-while") {
		t.Errorf("Err() = %v holds the value", err)
	}
}

// After Close a read gives its fallback and asks the environment nothing.
func TestSectionReaderReadsNothingAfterClose(t *testing.T) {
	t.Setenv("SAMPLE_NAME", "a value")
	reader := sectionReader(t, "SAMPLE_")
	reader.Close()
	asked := recordLookups(t)
	if got := reader.String("SAMPLE_NAME", "fallback"); got != "fallback" {
		t.Errorf("String after Close = %q, want the fallback", got)
	}
	if got := reader.Int("SAMPLE_NAME", 7); got != 7 {
		t.Errorf("Int after Close = %d, want the fallback", got)
	}
	if len(asked) != 0 {
		t.Errorf("the environment was asked for %q after Close, want no lookup", sortedNames(asked))
	}
	if err := reader.Err(); err != nil {
		t.Errorf("Err() = %v, want nil: a read after Close is not a refusal", err)
	}
}

// A prefix of another form is refused.
func TestNewSectionReaderRefusesAPrefixOfAnotherForm(t *testing.T) {
	for _, prefix := range []string{"", "_", "SAMPLE", "sample_", "Sample_", "_SAMPLE_", "SAMPLE__", "SAMPLE__STORE_", "1SAMPLE_", "SAMPLE _", "SAMPLE-STORE_", "SAMPLE_ ", "SÄMPLE_"} {
		if reader, err := NewSectionReader(prefix); err == nil || reader != nil {
			t.Errorf("NewSectionReader(%q) gave a reader, want it refused", prefix)
		}
	}
	for _, prefix := range []string{"SAMPLE_", "SAMPLE_STORE_", "S_", "SAMPLE2_", "SAMPLE_2_"} {
		if _, err := NewSectionReader(prefix); err != nil {
			t.Errorf("NewSectionReader(%q): %v, want a reader", prefix, err)
		}
	}
}

// prefixesOf returns every prefix a section could take to read name: name up
// to and with each of its underscores. A name with no underscore has none.
func prefixesOf(name string) []string {
	var prefixes []string
	for i := 0; i < len(name); i++ {
		if name[i] == '_' {
			prefixes = append(prefixes, name[:i+1])
		}
	}
	return prefixes
}

// requireUnreadable fails when a section could read name: when its first
// word is not reserved, when a prefix that name begins with is given a
// reader, or when the name with an underscore after it is.
func requireUnreadable(t *testing.T, name string) {
	t.Helper()
	if !serverVariableWords[firstWord(name)] {
		t.Errorf("%s: its first word %q is not in serverVariableWords, so a section may read under it", name, firstWord(name))
	}
	for _, prefix := range append(prefixesOf(name), strings.TrimSuffix(name, "_")+"_") {
		reader, err := NewSectionReader(prefix)
		if err == nil {
			t.Errorf("%s: NewSectionReader(%q) gave a reader, which reads %s_ and what follows", name, prefix, strings.TrimSuffix(prefix, "_"))
			continue
		}
		if reader != nil {
			t.Errorf("%s: NewSectionReader(%q) returned a reader beside its error", name, prefix)
		}
		if want := fmt.Sprintf("%q", firstWord(name)); !strings.Contains(err.Error(), "the server reads") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: NewSectionReader(%q): %v, want the server named with the word %s", name, prefix, err, want)
		}
	}
}

// The names the server builds at run time, which no scan of its source
// finds whole: the numbered storage keys and the telemetry transport's
// variables for one signal.
func TestNoSectionReadsANameTheServerBuilds(t *testing.T) {
	names := []string{"KEYVAULT_MASTER_KEY", "KEYVAULT_MASTER_KEY_ID"}
	for n := 1; n <= 255; n++ {
		names = append(names, "KEYVAULT_MASTER_KEY_"+strconv.Itoa(n))
	}
	for _, signal := range []string{"TRACES", "METRICS", "LOGS", "CLIENT"} {
		for _, suffix := range []string{"ENDPOINT", "INSECURE", "CERTIFICATE", "KEY", "HEADERS"} {
			names = append(names, "OTEL_EXPORTER_OTLP_"+suffix, "OTEL_EXPORTER_OTLP_"+signal+"_"+suffix)
		}
	}
	for _, name := range names {
		requireUnreadable(t, name)
	}
	for _, prefix := range []string{"KEYVAULT_", "KEYVAULT_MASTER_", "KEYVAULT_MASTER_KEY_", "OTEL_", "OTEL_EXPORTER_", "OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_TRACES_", "OTEL_EXPORTER_OTLP_CLIENT_", "OTEL_ANYTHING_ELSE_"} {
		if _, err := NewSectionReader(prefix); err == nil {
			t.Errorf("NewSectionReader(%q) gave a reader, want it refused", prefix)
		}
	}
}

// The variables that code the server is built with reads itself, by the
// package that reads each, at the versions go.mod pins. No scan of the
// server's source finds them, so they are named here. The first rows are the
// variables of the Azure sign-in the Key Vault backend makes
// (azidentity.NewDefaultAzureCredential): its managed-identity sign-in reads
// an address and a secret under IDENTITY_, IMDS_ and MSI_.
func TestNoSectionReadsAVariableOfLinkedCode(t *testing.T) {
	names := []string{
		// azidentity, managed_identity_client.go, and the sign-in library
		// beneath it, apps/managedidentity.
		"IDENTITY_ENDPOINT", "IDENTITY_HEADER", "IDENTITY_SERVER_THUMBPRINT",
		"IMDS_ENDPOINT",
		"MSI_ENDPOINT", "MSI_SECRET",
		"DEFAULT_IDENTITY_CLIENT_ID",
		// azidentity, the environment, workload and pipelines credentials.
		"AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_TENANT_ID",
		"AZURE_CLIENT_CERTIFICATE_PATH", "AZURE_CLIENT_CERTIFICATE_PASSWORD",
		"AZURE_FEDERATED_TOKEN_FILE", "AZURE_AUTHORITY_HOST",
		"AZURE_TOKEN_CREDENTIALS", "AZURE_USERNAME", "AZURE_PASSWORD",
		"SYSTEM_OIDCREQUESTURI",
		// The sign-in library's region.
		"MSAL_FORCE_REGION", "REGION_NAME",
		// The Google clients' transport.
		"S2A_ACCESS_TOKEN", "S2A_TIMEOUT", "EXPERIMENTAL_GOOGLE_API_USE_S2A",
		"GCE_METADATA_HOST",
		// The tracing client that telemetry's packages bring.
		"JAEGER_ENDPOINT", "JAEGER_USER", "JAEGER_PASSWORD", "JAEGER_AGENT_HOST",
		// The database driver, the web framework, the wire format.
		"PGCONNECT_TIMEOUT", "FIBER_PREFORK_CHILD", "GOLANG_PROTOBUF_REGISTRATION_CONFLICT",
		// Go's standard library and its HTTP/2 transport.
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "REQUEST_METHOD",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "RES_OPTIONS", "ASR_CONFIG",
		"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "DEBUG_HTTP2_GOROUTINES",
	}
	for _, name := range names {
		requireUnreadable(t, name)
	}

	// A value set under such a word is never looked up for a section: the
	// prefix gets no reader to ask with.
	t.Setenv("MSI_SECRET", "a-sign-in-secret-no-section-reads")
	t.Setenv("IDENTITY_HEADER", "a-sign-in-header-no-section-reads")
	for _, prefix := range []string{"IDENTITY_", "IMDS_", "MSI_", "IDENTITY_SERVER_", "MSI_ANYTHING_ELSE_"} {
		if reader, err := NewSectionReader(prefix); err == nil || reader != nil {
			t.Errorf("NewSectionReader(%q) gave a reader, want it refused", prefix)
		}
	}
}

// No section reads a variable of the environment table, the variables Load
// reads.
func TestNoSectionReadsAVariableOfTheEnvironmentTable(t *testing.T) {
	variables := readEnvironmentTable(t).variables()
	if len(variables) < 50 {
		t.Fatalf("the environment table names %d variables, want the server's", len(variables))
	}
	for _, name := range variables {
		requireUnreadable(t, name)
	}
}

// environmentCallee matches the name of a function that reads a variable by
// its name: os.Getenv, os.LookupEnv, this package's getEnv helpers and the
// like of them in other packages, and a reader handed in as lookup or
// required.
var environmentCallee = regexp.MustCompile(`(?i)env|^lookup$|^required$`)

// environmentConstant matches the name of a constant that holds a
// variable's name.
var environmentConstant = regexp.MustCompile(`(?i)env`)

// variableStem matches the beginning of a name that code completes at run
// time, such as "OTEL_EXPORTER_OTLP_".
var variableStem = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*_$`)

// stringLiteral returns the text of a string literal, "" for another node.
func stringLiteral(e ast.Expr) string {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	text, err := strconv.Unquote(lit.Value)
	if err != nil {
		return ""
	}
	return text
}

// serverVariableNames reads every Go file under roots, test files excepted,
// and returns the variable names it finds, each with the first place it was
// found: a string that is an argument of a function matching
// environmentCallee, the value of a constant or variable matching
// environmentConstant, and a stem joined to something by +.
func serverVariableNames(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	found := map[string]string{}
	fset := token.NewFileSet()
	keep := func(name string, pos token.Pos) {
		if _, ok := found[name]; !ok {
			found[name] = fset.Position(pos).String()
		}
	}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.CallExpr:
					var callee string
					switch fun := node.Fun.(type) {
					case *ast.Ident:
						callee = fun.Name
					case *ast.SelectorExpr:
						callee = fun.Sel.Name
					}
					if !environmentCallee.MatchString(callee) {
						return true
					}
					for _, arg := range node.Args {
						if name := stringLiteral(arg); isVariableName(name) {
							keep(name, arg.Pos())
						}
					}
				case *ast.ValueSpec:
					for i, value := range node.Values {
						if i < len(node.Names) && environmentConstant.MatchString(node.Names[i].Name) {
							if name := stringLiteral(value); isVariableName(name) {
								keep(name, value.Pos())
							}
						}
					}
				case *ast.BinaryExpr:
					if node.Op == token.ADD {
						if stem := stringLiteral(node.X); variableStem.MatchString(stem) {
							keep(stem, node.X.Pos())
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("reading the source under %s: %v", root, err)
		}
	}
	return found
}

// Every variable name in the server's source, in this module's internal tree
// and its cmd tree, begins with a reserved word, so no section can be given
// a reader that reads it. A new variable under a new first word fails here
// until the word is added to serverVariableWords.
func TestEveryServerVariableBeginsWithAReservedWord(t *testing.T) {
	found := serverVariableNames(t, "..", filepath.Join("..", "..", "cmd"))
	if len(found) < 120 {
		t.Fatalf("the scan found %d variable names; the server reads more, so the scan is wrong", len(found))
	}
	// Names read in four different ways, so each way of the scan is held.
	for _, name := range []string{
		"JWT_SECRET",          // this package's getEnvRequired
		"SMTP_HOST",           // another package's helper
		"A2A_MIN_TRUST_SCORE", // os.Getenv
		"KEYVAULT_MASTER_KEY", // a constant
		"OTEL_EXPORTER_OTLP_", // a stem completed at run time
		"OTEL_SERVICE_NAME",
		"KUBERNETES_SERVICE_HOST",
	} {
		if _, ok := found[name]; !ok {
			t.Errorf("the scan did not find %s", name)
		}
	}
	names := make([]string, 0, len(found))
	for name := range found {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if !serverVariableWords[firstWord(name)] {
				t.Errorf("%s (%s): its first word %q is not in serverVariableWords", name, found[name], firstWord(name))
			}
			requireUnreadable(t, name)
		})
	}
}

// The scan finds a planted name in each of its ways, so a new variable of
// the server is held to the rule however it is read.
func TestTheVariableScanFindsAPlantedName(t *testing.T) {
	root := t.TempDir()
	source := `package planted

import "os"

const PlantedEnvVar = "PLANTEDCONST_KEY"

func read(lookup func(string) (string, bool), n string) string {
	direct := os.Getenv("PLANTEDDIRECT_VALUE")
	helper := getEnvAsInt("PLANTEDHELPER_COUNT", 3)
	handed, _ := lookup("PLANTEDHANDED_NAME")
	built := os.Getenv("PLANTEDSTEM_KEY_" + n)
	_ = say("NOT_A_VARIABLE")
	return direct + helper + handed + built
}
`
	writeFile(t, filepath.Join(root, "planted.go"), source)
	writeFile(t, filepath.Join(root, "planted_test.go"), `package planted

import "os"

var _ = os.Getenv("PLANTEDTEST_VALUE")
`)
	found := serverVariableNames(t, root)
	var names []string
	for name := range found {
		names = append(names, name)
	}
	sort.Strings(names)
	want := []string{"PLANTEDCONST_KEY", "PLANTEDDIRECT_VALUE", "PLANTEDHANDED_NAME", "PLANTEDHELPER_COUNT", "PLANTEDSTEM_KEY_"}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("the scan found %q, want %q", names, want)
	}
	for _, name := range names {
		if serverVariableWords[firstWord(name)] {
			t.Errorf("%s: the planted name's first word is reserved, so the plant shows nothing", name)
		}
		if _, err := NewSectionReader(firstWord(name) + "_"); err != nil {
			t.Errorf("%s: a word that is not reserved is refused: %v", name, err)
		}
	}
}

// writeFile writes one file of a planted tree.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
