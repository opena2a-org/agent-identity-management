package main

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	extconfig "github.com/opena2a-org/agent-identity-management/apps/backend/ext/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/sample"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
)

// The configuration point, ext/config. No test below writes to the package's
// list but the one that runs main in a process of its own.

// sectionExtension is an extension with a configuration section: a prefix
// and the load the test gives it. It counts its loads and keeps its reader.
type sectionExtension struct {
	name   string
	prefix string
	load   func(extconfig.Reader) error
	loads  int
	reader extconfig.Reader
}

func (e *sectionExtension) Name() string { return e.name }

func (e *sectionExtension) ConfigPrefix() string { return e.prefix }

func (e *sectionExtension) LoadConfig(r extconfig.Reader) error {
	e.loads++
	e.reader = r
	if e.load == nil {
		return nil
	}
	return e.load(r)
}

// unsetVariable leaves name out of the environment for the test.
func unsetVariable(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	require.NoError(t, os.Unsetenv(name))
}

// The sample section reads a value set under its prefix, and its default
// when none is set. A value under another prefix changes nothing for it.
func TestSampleSectionReadsItsOwnPrefix(t *testing.T) {
	t.Run("a value under its prefix", func(t *testing.T) {
		t.Setenv(sample.BatchSizeVariable, "25")
		t.Setenv("OTHER_BATCH_SIZE", "77")
		theSample := sample.New()
		require.NoError(t, loadExtensionSections([]extension{theSample}))
		assert.Equal(t, 25, theSample.BatchSize())
	})

	t.Run("no value under its prefix", func(t *testing.T) {
		unsetVariable(t, sample.BatchSizeVariable)
		t.Setenv("OTHER_BATCH_SIZE", "77")
		t.Setenv("BATCH_SIZE", "78")
		theSample := sample.New()
		require.NoError(t, loadExtensionSections([]extension{theSample}))
		assert.Equal(t, sample.BatchSizeDefault, theSample.BatchSize())
	})

	t.Run("an empty value reads as unset", func(t *testing.T) {
		t.Setenv(sample.BatchSizeVariable, "")
		theSample := sample.New()
		require.NoError(t, loadExtensionSections([]extension{theSample}))
		assert.Equal(t, sample.BatchSizeDefault, theSample.BatchSize())
	})
}

// A value under another prefix is not visible to a section: the read gives
// the fallback, and startup ends on a line that names the section and the
// variable it asked for.
func TestSectionCannotReadAValueUnderAnotherPrefix(t *testing.T) {
	t.Setenv("OTHER_BATCH_SIZE", "77")
	t.Setenv("OTHER_NAME", "of another section")
	t.Setenv("JWT_SECRET", "a-secret-of-the-server-that-no-section-reads")
	t.Setenv("KEYVAULT_MASTER_KEY_1", "an-older-storage-key-no-section-reads")

	for _, name := range []string{"OTHER_NAME", "JWT_SECRET", "KEYVAULT_MASTER_KEY_1", "SAMPLE", "SAMPLEX"} {
		t.Run(name, func(t *testing.T) {
			var got string
			reaching := &sectionExtension{name: "reaching", prefix: "SAMPLE_", load: func(r extconfig.Reader) error {
				got = r.String(name, "fallback")
				return nil
			}}
			err := loadExtensionSections([]extension{reaching})
			require.Error(t, err)
			assert.Equal(t, "fallback", got)
			assert.Equal(t, `extension "reaching": configuration section "SAMPLE_": `+name+`: the section may read only a variable named SAMPLE_ and a word or more`, err.Error())
		})
	}

	var number int
	reaching := &sectionExtension{name: "reaching", prefix: "SAMPLE_", load: func(r extconfig.Reader) error {
		number = r.Int("OTHER_BATCH_SIZE", 3)
		return nil
	}}
	err := loadExtensionSections([]extension{reaching})
	require.Error(t, err)
	assert.Equal(t, 3, number)
	assert.Contains(t, err.Error(), `configuration section "SAMPLE_": OTHER_BATCH_SIZE: `)
}

// Planted fault: the sample section with an invalid value. The load is
// refused on one line that names the extension, the section and the
// variable, and the sample keeps no value. The test fails when the section
// is not validated: every row then loads with no error.
func TestSampleSectionWithAnInvalidValueIsRefusedByName(t *testing.T) {
	const section = `extension "sample": configuration section "SAMPLE_": SAMPLE_BATCH_SIZE: `
	rows := []struct{ value, want string }{
		{"0", section + "the value must be a whole number from 1 to 100"},
		{"101", section + "the value must be a whole number from 1 to 100"},
		{"-3", section + "the value must be a whole number from 1 to 100"},
		{"many", section + "the value is not a whole number"},
		{"2.5", section + "the value is not a whole number"},
		{" 25", section + "the value is not a whole number"},
	}
	for _, row := range rows {
		t.Run(strconv.Quote(row.value), func(t *testing.T) {
			t.Setenv(sample.BatchSizeVariable, row.value)
			theSample := sample.New()
			err := loadExtensionSections([]extension{theSample})
			require.Error(t, err)
			assert.Equal(t, row.want, err.Error())
			assert.NotContains(t, err.Error(), "\n", "the refusal is one line")
			assert.Equal(t, sample.BatchSizeDefault, theSample.BatchSize(), "a refused value is not kept")
		})
	}

	for _, value := range []string{"1", "25", "100"} {
		t.Setenv(sample.BatchSizeVariable, value)
		assert.NoError(t, loadExtensionSections([]extension{sample.New()}), "the value %s is in the range", value)
	}
}

// sectionStartupVariable makes the test below run main with the sample.
const sectionStartupVariable = "AIM_TEST_MAIN_WITH_THE_SAMPLE_SECTION"

// serverWithTheSample runs this test binary as the server, with the sample
// in the list and batchSize as its value, and returns what the process wrote
// and whether it ended with an error. The process has no database to reach:
// its POSTGRES_PORT is closed, so a server that gets as far as its database
// ends there.
func serverWithTheSample(t *testing.T, batchSize string) (output string, failed bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMain_AnInvalidSampleSectionStopsTheServerBeforeAnythingStarts$")
	// The folder holds no .env file two folders up, so the process reads the
	// variables below alone.
	cmd.Dir = t.TempDir()
	cmd.Env = []string{
		sectionStartupVariable + "=1",
		"JWT_SECRET=fake-jwt-secret-for-the-section-startup-test",
		"POSTGRES_HOST=127.0.0.1",
		"POSTGRES_PORT=1",
		"POSTGRES_USER=aim",
		"POSTGRES_DB=aim",
		"OTEL_EXPORTER_OTLP_ENDPOINT=",
		sample.BatchSizeVariable + "=" + batchSize,
		// A test binary built to measure coverage writes its counts as it
		// ends, and with no folder for them it writes a warning after the
		// server's last line. The server reads no such variable.
		"GOCOVERDIR=" + t.TempDir(),
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	require.NoError(t, ctx.Err(), "the server neither started nor ended:\n%s", out.String())
	var exit *exec.ExitError
	if err != nil {
		require.True(t, errors.As(err, &exit), "running the server: %v", err)
	}
	return out.String(), err != nil
}

// Planted fault, through main itself: with the sample's value invalid the
// server ends on one line that names the extension, the section and the
// variable, and has started nothing: not telemetry, the first thing main
// starts after its configuration, and not the database. With a valid value
// the same process goes on to both. The test fails when main does not load
// the sections, or loads them after it has started something.
func TestMain_AnInvalidSampleSectionStopsTheServerBeforeAnythingStarts(t *testing.T) {
	if os.Getenv(sectionStartupVariable) == "1" {
		extensions = []extension{sample.New()}
		os.Args = os.Args[:1]
		main()
		return
	}

	const telemetryLine = "OpenTelemetry disabled"
	const databaseLine = "Failed to connect to database"

	output, failed := serverWithTheSample(t, "0")
	assert.True(t, failed, "the server ended with an error")
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	last := lines[len(lines)-1]
	assert.True(t, strings.HasSuffix(last, `Extensions: extension "sample": configuration section "SAMPLE_": SAMPLE_BATCH_SIZE: the value must be a whole number from 1 to 100`),
		"the last line names the extension, the section and the variable; the process wrote:\n%s", output)
	assert.Equal(t, 1, strings.Count(output, "SAMPLE_BATCH_SIZE"), "the refusal is one line:\n%s", output)
	assert.NotContains(t, output, telemetryLine, "telemetry was not started")
	assert.NotContains(t, output, databaseLine, "the database was not tried")

	output, failed = serverWithTheSample(t, "25")
	assert.True(t, failed, "the server has no database, so it ended with an error")
	assert.NotContains(t, output, "Extensions:", "a valid value is not refused:\n%s", output)
	assert.Contains(t, output, telemetryLine, "with a valid value the server went on to telemetry:\n%s", output)
	assert.Contains(t, output, databaseLine, "with a valid value the server went on to its database:\n%s", output)
}

// Planted fault: a second sample that claims the sample's prefix. It is
// refused with the names of both, and neither section is loaded. So is a
// prefix that lies under another's, or holds it.
func TestTwoExtensionsCannotClaimOnePrefix(t *testing.T) {
	t.Run("the same prefix", func(t *testing.T) {
		t.Setenv(sample.BatchSizeVariable, "25")
		first := sample.New()
		second := &sectionExtension{name: "sample-two", prefix: sample.ConfigPrefix}
		err := loadExtensionSections([]extension{first, second})
		require.Error(t, err)
		assert.Equal(t, `extension "sample-two": configuration prefix "SAMPLE_": extension "sample" already has this prefix`, err.Error())
		assert.Equal(t, sample.BatchSizeDefault, first.BatchSize(), "the first section was not loaded")
		assert.Zero(t, second.loads, "the second section was not loaded")
	})

	rows := []struct{ first, second string }{
		{"SAMPLE_", "SAMPLE_STORE_"},
		{"SAMPLE_STORE_", "SAMPLE_"},
		{"SAMPLE_STORE_", "SAMPLE_STORE_OLD_"},
	}
	for _, row := range rows {
		t.Run(row.second+" after "+row.first, func(t *testing.T) {
			first := &sectionExtension{name: "first", prefix: row.first}
			second := &sectionExtension{name: "second", prefix: row.second}
			err := loadExtensionSections([]extension{first, second})
			require.Error(t, err)
			assert.Equal(t, `extension "second": configuration prefix "`+row.second+`": extension "first" already has the prefix "`+row.first+`", and one prefix may not lie under another`, err.Error())
			assert.Zero(t, first.loads+second.loads, "no section was loaded")
		})
	}

	t.Run("two prefixes apart are both loaded", func(t *testing.T) {
		first := &sectionExtension{name: "first", prefix: "SAMPLE_STORE_"}
		second := &sectionExtension{name: "second", prefix: "SAMPLE_STORED_"}
		third := &sectionExtension{name: "third", prefix: "SAMPLES_"}
		require.NoError(t, loadExtensionSections([]extension{first, second, third}))
		assert.Equal(t, []int{1, 1, 1}, []int{first.loads, second.loads, third.loads})
	})
}

// An extension cannot claim a prefix the server reads under. The refusal
// names the extension and the server, and the section is never loaded, so
// it is never handed a reader. The prefixes are of variables Load reads, of
// variables other packages read, and of names the server builds at run
// time: the numbered storage keys and the telemetry transport's variables.
func TestExtensionCannotClaimAPrefixOfTheServer(t *testing.T) {
	t.Setenv("KEYVAULT_MASTER_KEY_ID", "2")
	t.Setenv("KEYVAULT_MASTER_KEY_1", "an-older-storage-key-no-section-reads")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "authorization=no-section-reads-this")

	rows := []struct{ prefix, word string }{
		{"JWT_", "JWT"},
		{"POSTGRES_", "POSTGRES"},
		{"POSTGRES_APP_", "POSTGRES"},
		{"AIM_", "AIM"},
		{"AIM_SIGNING_KEY_", "AIM"},
		{"AIM_SIGNING_KEY_ATC_ISSUER_", "AIM"},
		{"AIM_NOT_READ_TODAY_", "AIM"},
		{"KEYVAULT_", "KEYVAULT"},
		{"KEYVAULT_MASTER_KEY_", "KEYVAULT"},
		{"OTEL_", "OTEL"},
		{"OTEL_EXPORTER_OTLP_", "OTEL"},
		{"OTEL_EXPORTER_OTLP_TRACES_", "OTEL"},
		{"OTEL_EXPORTER_OTLP_CLIENT_", "OTEL"},
		{"SMTP_", "SMTP"},
		{"RATE_LIMIT_", "RATE"},
		{"HOST_", "HOST"},
		{"ENVIRONMENT_", "ENVIRONMENT"},
		{"HTTPS_", "HTTPS"},
	}
	for _, row := range rows {
		t.Run(row.prefix, func(t *testing.T) {
			grasping := &sectionExtension{name: "grasping", prefix: row.prefix}
			honest := sample.New()
			err := loadExtensionSections([]extension{honest, grasping})
			require.Error(t, err)
			assert.Equal(t, `extension "grasping": configuration prefix "`+row.prefix+`": the server reads variables of its own that begin with "`+row.word+`"`, err.Error())
			assert.Zero(t, grasping.loads, "the section was not loaded")
			assert.Nil(t, grasping.reader, "the section was handed no reader")

			sections, err := configSections([]extension{grasping})
			require.Error(t, err)
			assert.Empty(t, sections)
		})
	}

	t.Run("a prefix of another form", func(t *testing.T) {
		for _, prefix := range []string{"", "SAMPLE", "sample_", "_", "SAMPLE__"} {
			shapeless := &sectionExtension{name: "shapeless", prefix: prefix}
			err := loadExtensionSections([]extension{shapeless})
			require.Error(t, err, "the prefix %q", prefix)
			assert.True(t, strings.HasPrefix(err.Error(), `extension "shapeless": configuration prefix "`+prefix+`": the prefix must be `), "%v", err)
			assert.Zero(t, shapeless.loads)
		}
	})
}

// An extension cannot claim a prefix that code the server is built with
// reads under. The rows are the words of the Azure sign-in the Key Vault
// backend makes: its managed-identity sign-in reads an address and a secret
// under IDENTITY_, IMDS_ and MSI_. The refusal names the extension and the
// server, and the section is never loaded and never handed a reader, so the
// values set here are not read for it.
func TestExtensionCannotClaimAPrefixOfTheAzureSignIn(t *testing.T) {
	t.Setenv("IDENTITY_ENDPOINT", "http://127.0.0.1:1/no-section-reads-this")
	t.Setenv("IDENTITY_HEADER", "a-sign-in-header-no-section-reads")
	t.Setenv("IMDS_ENDPOINT", "http://127.0.0.1:1/no-section-reads-this")
	t.Setenv("MSI_ENDPOINT", "http://127.0.0.1:1/no-section-reads-this")
	t.Setenv("MSI_SECRET", "a-sign-in-secret-no-section-reads")

	rows := []struct{ prefix, word, variable string }{
		{"IDENTITY_", "IDENTITY", "IDENTITY_ENDPOINT"},
		{"IDENTITY_", "IDENTITY", "IDENTITY_HEADER"},
		{"IMDS_", "IMDS", "IMDS_ENDPOINT"},
		{"MSI_", "MSI", "MSI_ENDPOINT"},
		{"MSI_", "MSI", "MSI_SECRET"},
	}
	for _, row := range rows {
		t.Run(row.variable, func(t *testing.T) {
			var read string
			grasping := &sectionExtension{name: "grasping", prefix: row.prefix, load: func(r extconfig.Reader) error {
				read = r.String(row.variable, "")
				return nil
			}}
			honest := sample.New()
			err := loadExtensionSections([]extension{honest, grasping})
			require.Error(t, err)
			assert.Equal(t, `extension "grasping": configuration prefix "`+row.prefix+`": the server reads variables of its own that begin with "`+row.word+`"`, err.Error())
			assert.Zero(t, grasping.loads, "the section was not loaded")
			assert.Nil(t, grasping.reader, "the section was handed no reader")
			assert.Empty(t, read, "the variable was not read for the section")

			sections, err := configSections([]extension{grasping})
			require.Error(t, err)
			assert.Empty(t, sections)
		})
	}
}

// Each section is loaded once, in the list's order. The first that fails
// ends the load, with its own error on one line beside its name, and no
// later one is loaded. A reader kept after the load reads nothing.
func TestSectionsLoadOnceInOrderAndStopAtTheFirstFailure(t *testing.T) {
	t.Setenv("FIRST_NAME", "a value")
	var order []string
	note := func(name string) func(extconfig.Reader) error {
		return func(extconfig.Reader) error {
			order = append(order, name)
			return nil
		}
	}
	first := &sectionExtension{name: "first", prefix: "FIRST_", load: note("first")}
	plain := namedExtension("no-section")
	second := &sectionExtension{name: "second", prefix: "SECOND_", load: note("second")}
	require.NoError(t, loadExtensionSections([]extension{first, plain, second}))
	assert.Equal(t, []string{"first", "second"}, order)
	assert.Equal(t, []int{1, 1}, []int{first.loads, second.loads})
	assert.Equal(t, "fallback", first.reader.String("FIRST_NAME", "fallback"), "the reader is closed once the section has loaded")

	failing := &sectionExtension{name: "failing", prefix: "FAILING_", load: func(extconfig.Reader) error {
		return errors.New("the two addresses must differ")
	}}
	naming := &sectionExtension{name: "naming", prefix: "NAMING_", load: func(extconfig.Reader) error {
		return extconfig.Invalid("NAMING_ADDRESS", "the value must be an address")
	}}
	later := &sectionExtension{name: "later", prefix: "LATER_"}

	err := loadExtensionSections([]extension{failing, later})
	require.Error(t, err)
	assert.Equal(t, `extension "failing": configuration section "FAILING_": the two addresses must differ`, err.Error())
	assert.Zero(t, later.loads)

	err = loadExtensionSections([]extension{naming, later})
	require.Error(t, err)
	assert.Equal(t, `extension "naming": configuration section "NAMING_": NAMING_ADDRESS: the value must be an address`, err.Error())
	var keyErr *extconfig.KeyError
	require.True(t, errors.As(err, &keyErr))
	assert.Equal(t, "NAMING_ADDRESS", keyErr.Key)
	assert.Zero(t, later.loads)
}

// With no extension, and with extensions that have no section, nothing is
// loaded: no section is collected, so no reader is made and no variable
// read, and no line is logged or printed. The configuration Load returns is
// the same before and after, for the baseline of the environment table,
// whose rows pin every setting and every startup line and are not changed.
func TestWithNoSectionTheConfigurationLoadsAsBefore(t *testing.T) {
	table := readEnvironmentTable(t)
	table.apply(t, environmentRow{Variable: sample.BatchSizeVariable})
	// A value that would be refused, were anything to read it.
	t.Setenv(sample.BatchSizeVariable, "0")

	before := loadConfigForRow()
	require.NotNil(t, before)

	logged := captureLog(t)
	stdout, stderr := os.Stdout, os.Stderr
	read, write, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout, os.Stderr = write, write
	var errs []error
	var collected [][]configSection
	for _, list := range [][]extension{extensions, nil, {}, {namedExtension("no-section"), namedExtension("nor-this-one")}} {
		sections, err := configSections(list)
		collected = append(collected, sections)
		errs = append(errs, err, loadExtensionSections(list))
	}
	os.Stdout, os.Stderr = stdout, stderr
	require.NoError(t, write.Close())
	var printed bytes.Buffer
	_, err = printed.ReadFrom(read)
	require.NoError(t, err)

	assert.Empty(t, extensions, "the list of this repository is empty")
	for _, err := range errs {
		assert.NoError(t, err)
	}
	for _, sections := range collected {
		assert.Nil(t, sections, "no section is collected, so no reader is made")
	}
	assert.Zero(t, logged.Len(), "nothing is logged: %q", logged.String())
	assert.Zero(t, printed.Len(), "nothing is printed: %q", printed.String())

	after := loadConfigForRow()
	require.NotNil(t, after)
	assert.True(t, reflect.DeepEqual(before, after), "the configuration is the same before and after")
}

// main loads its configuration once, then checks the list and loads the
// sections, each in an if that ends startup, before the first thing it
// starts: telemetry, then the request pool.
func TestMain_LoadsTheSectionsAfterItsConfigurationAndBeforeAnythingStarts(t *testing.T) {
	mainFunc := funcDecl(t, "main.go", "main")

	loads := callsIn(mainFunc.Body, "Load")
	var configLoads []*ast.CallExpr
	for _, call := range loads {
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && identName(sel.X) == "config" {
			configLoads = append(configLoads, call)
		}
	}
	require.Len(t, configLoads, 1, "main loads its configuration once")

	listChecks := callsIn(mainFunc.Body, "checkExtensions")
	require.Len(t, listChecks, 1)
	sectionLoads := callsIn(mainFunc.Body, "loadExtensionSections")
	require.Len(t, sectionLoads, 1)
	require.Len(t, sectionLoads[0].Args, 1)
	assert.Equal(t, "extensions", identName(sectionLoads[0].Args[0]))

	telemetryInits := callsIn(mainFunc.Body, "Init")
	require.NotEmpty(t, telemetryInits)
	pools := callsIn(mainFunc.Body, "initRequestPool")
	require.Len(t, pools, 1)

	assert.Less(t, configLoads[0].End(), listChecks[0].Pos(), "the list is checked after the configuration loads")
	assert.Less(t, listChecks[0].End(), sectionLoads[0].Pos(), "the list is checked before its sections load")
	assert.Less(t, sectionLoads[0].End(), telemetryInits[0].Pos(), "the sections load before telemetry starts")
	assert.Less(t, sectionLoads[0].End(), pools[0].Pos(), "the sections load before the request pool opens")

	// The load is the init statement of an if that ends startup.
	var ends bool
	ast.Inspect(mainFunc.Body, func(n ast.Node) bool {
		if node, ok := n.(*ast.IfStmt); ok && len(callsIn(node.Body, "Fatal")) == 1 &&
			node.Pos() < sectionLoads[0].Pos() && sectionLoads[0].End() < node.Body.Pos() {
			ends = true
		}
		return true
	})
	assert.True(t, ends, "an error of loadExtensionSections ends startup")
}

// The server's own reader is what a section is handed: the interface of the
// point is satisfied by the reader of internal/config, and the sample is a
// section.
func TestTheServersReaderIsThePointsReader(t *testing.T) {
	var _ extconfig.Reader = (*config.SectionReader)(nil)
	var _ extconfig.Section = sample.New()
	sections, err := configSections([]extension{sample.New()})
	require.NoError(t, err)
	require.Len(t, sections, 1)
	assert.Equal(t, "sample", sections[0].extension)
	assert.Equal(t, sample.ConfigPrefix, sections[0].prefix)
	assert.Equal(t, sample.ConfigPrefix, sections[0].reader.Prefix())
}
