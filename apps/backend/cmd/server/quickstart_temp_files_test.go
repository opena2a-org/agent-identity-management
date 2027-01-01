package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A first install of scripts/quickstart.sh makes two temporary files: one for
// the demo enrolment and one for the read-back of the issuer. The mktemp of
// macOS reads TMPDIR for neither a call with no template nor one with -t, so
// the script gives each call a full template. These tests put a mktemp stub
// first on PATH and read what it recorded.

// quickstartTempFiles is the number of mktemp calls of a first install.
const quickstartTempFiles = 2

// quickstartMktempStubHead finds the harness folder (work) from the stub's own
// path and the real mktemp with the stub's folder taken off PATH, and records
// the call's arguments, one line a call.
const quickstartMktempStubHead = `#!/usr/bin/env bash
bin=$(dirname "$0")
work=$(dirname "$bin")
real=$(PATH=${PATH#"$bin":}; command -v mktemp) || { echo "mktemp stub: no real mktemp on PATH" >&2; exit 1; }
printf '%s\n' "$*" >> "$work/mktemp.args"
`

// quickstartMktempInsideStub refuses a call whose TMPDIR is empty or outside
// the harness folder, hands every other call to the real mktemp unchanged, and
// records the path it printed.
const quickstartMktempInsideStub = quickstartMktempStubHead + `case "${TMPDIR:-}" in
  "$work"/*) ;;
  *) echo "mktemp stub: TMPDIR is '${TMPDIR:-}', not a folder under $work" >&2; exit 1 ;;
esac
made=$("$real" "$@") || exit $?
printf '%s\n' "$made" >> "$work/mktemp.made"
printf '%s\n' "$made"
`

// quickstartMktempSlashTmpStub takes only a template directly under /tmp and
// makes its file in the harness folder instead: a test writes nothing outside
// its own folder, and /tmp may not be writable where it runs.
const quickstartMktempSlashTmpStub = quickstartMktempStubHead + `case "$*" in
  /tmp/*/*) ;;
  /tmp/*) exec "$real" "$work/${1#/tmp/}" ;;
esac
echo "mktemp stub: '$*' is not a template under /tmp" >&2
exit 1
`

// recorded returns the lines a mktemp stub wrote to this file of the harness
// folder and fails the test unless there is one for each call of a first
// install.
func (h *quickstartHarness) recorded(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.work, file))
	if err != nil {
		t.Fatalf("the mktemp stub recorded nothing: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != quickstartTempFiles {
		t.Fatalf("%s holds %d lines, want one for each of the %d mktemp calls of a first install: %q", file, len(lines), quickstartTempFiles, lines)
	}
	return lines
}

// Every temporary file of a run is made under the folder the harness gives the
// script, and is gone when the script ends.
func TestQuickstart_MakesNoTemporaryFileOutsideTheFolderItIsGiven(t *testing.T) {
	h := newQuickstartHarness(t)
	h.stub(t, "mktemp", quickstartMktempInsideStub)

	run := h.run(t, "", nil)
	if run.code != 0 {
		t.Fatalf("quickstart.sh exited %d:\n%s", run.code, run.report())
	}
	for _, made := range h.recorded(t, "mktemp.made") {
		if !strings.HasPrefix(made, h.work+string(filepath.Separator)) {
			t.Errorf("the script made %s, outside %s", made, h.work)
		}
		if _, err := os.Lstat(made); !os.IsNotExist(err) {
			t.Errorf("the script left its temporary file %s (Lstat: %v)", made, err)
		}
	}
}

// Each mktemp call carries a template directly under the folder TMPDIR names,
// with or without a slash at the end of TMPDIR.
func TestQuickstart_GivesMktempATemplateUnderTMPDIR(t *testing.T) {
	for name, suffix := range map[string]string{"no slash at the end": "", "a slash at the end": "/"} {
		t.Run(name, func(t *testing.T) {
			h := newQuickstartHarness(t)
			h.stub(t, "mktemp", quickstartMktempInsideStub)
			h.tmpdirEnv = func(folder string) []string { return []string{"TMPDIR=" + folder + suffix} }

			run := h.run(t, "", nil)
			if run.code != 0 {
				t.Fatalf("quickstart.sh exited %d:\n%s", run.code, run.report())
			}
			for _, args := range h.recorded(t, "mktemp.args") {
				file, ok := strings.CutPrefix(args, run.tmp+"/")
				if !ok || strings.Contains(file, "/") || !strings.HasSuffix(file, "XXXXXX") {
					t.Errorf("mktemp was called with %q, want one template directly under %s", args, run.tmp)
				}
			}
		})
	}
}

// With TMPDIR unset or empty the script runs to its end and asks for its
// temporary files under /tmp.
func TestQuickstart_UsesSlashTmpWithoutTMPDIR(t *testing.T) {
	for name, env := range map[string][]string{"unset": nil, "empty": {"TMPDIR="}} {
		t.Run(name, func(t *testing.T) {
			h := newQuickstartHarness(t)
			h.stub(t, "mktemp", quickstartMktempSlashTmpStub)
			h.tmpdirEnv = func(string) []string { return env }

			run := h.run(t, "", nil)
			if run.code != 0 {
				t.Fatalf("quickstart.sh exited %d:\n%s", run.code, run.report())
			}
			h.recorded(t, "mktemp.args")
		})
	}
}
