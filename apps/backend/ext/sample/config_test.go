package sample

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/config"
)

var _ config.Section = (*Extension)(nil)

// valuesReader is a reader over fixed values. It keeps every name it is
// asked for. The server's own reader is tested with the sample in the
// server's package.
type valuesReader struct {
	values map[string]string
	asked  []string
}

func (r *valuesReader) String(name, fallback string) string {
	r.asked = append(r.asked, name)
	if value := r.values[name]; value != "" {
		return value
	}
	return fallback
}

func (r *valuesReader) Int(name string, fallback int) int {
	number, err := strconv.Atoi(r.String(name, ""))
	if err != nil {
		return fallback
	}
	return number
}

func (r *valuesReader) Duration(name string, fallback time.Duration) time.Duration {
	duration, err := time.ParseDuration(r.String(name, ""))
	if err != nil {
		return fallback
	}
	return duration
}

// The sample asks for its one variable, under its own prefix, and keeps the
// value; with none it keeps its default.
func TestSampleSectionReadsOneNumberUnderItsPrefix(t *testing.T) {
	extension := New()
	if got := extension.BatchSize(); got != BatchSizeDefault {
		t.Fatalf("BatchSize() before a load = %d, want the default %d", got, BatchSizeDefault)
	}
	if got := extension.ConfigPrefix(); got != "SAMPLE_" {
		t.Fatalf("ConfigPrefix() = %q, want SAMPLE_", got)
	}

	reader := &valuesReader{values: map[string]string{
		"SAMPLE_BATCH_SIZE": "25",
		"OTHER_BATCH_SIZE":  "77",
		"BATCH_SIZE":        "78",
	}}
	if err := extension.LoadConfig(reader); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := extension.BatchSize(); got != 25 {
		t.Errorf("BatchSize() = %d, want the 25 set under the prefix", got)
	}
	if len(reader.asked) != 1 || reader.asked[0] != "SAMPLE_BATCH_SIZE" {
		t.Errorf("the sample asked for %q, want SAMPLE_BATCH_SIZE alone", reader.asked)
	}
	for _, name := range reader.asked {
		if !strings.HasPrefix(name, extension.ConfigPrefix()) {
			t.Errorf("the sample asked for %s, which is not under its prefix", name)
		}
	}

	extension = New()
	if err := extension.LoadConfig(&valuesReader{}); err != nil {
		t.Fatalf("LoadConfig with no value: %v", err)
	}
	if got := extension.BatchSize(); got != BatchSizeDefault {
		t.Errorf("BatchSize() with no value = %d, want the default %d", got, BatchSizeDefault)
	}
}

// A value outside the range is refused by the variable's name and not kept.
func TestSampleSectionRefusesAValueOutsideItsRange(t *testing.T) {
	for _, value := range []string{"0", "-1", "101", "1000000"} {
		extension := New()
		err := extension.LoadConfig(&valuesReader{values: map[string]string{"SAMPLE_BATCH_SIZE": value}})
		var keyErr *config.KeyError
		if !errors.As(err, &keyErr) {
			t.Errorf("LoadConfig with %s = %v, want a KeyError", value, err)
			continue
		}
		if keyErr.Key != "SAMPLE_BATCH_SIZE" {
			t.Errorf("LoadConfig with %s names %q, want SAMPLE_BATCH_SIZE", value, keyErr.Key)
		}
		if got := extension.BatchSize(); got != BatchSizeDefault {
			t.Errorf("BatchSize() after the refused %s = %d, want the default", value, got)
		}
	}
	for _, value := range []string{"1", "100"} {
		extension := New()
		if err := extension.LoadConfig(&valuesReader{values: map[string]string{"SAMPLE_BATCH_SIZE": value}}); err != nil {
			t.Errorf("LoadConfig with %s: %v, want it kept", value, err)
		}
		if got := strconv.Itoa(extension.BatchSize()); got != value {
			t.Errorf("BatchSize() = %s, want %s", got, value)
		}
	}
}
