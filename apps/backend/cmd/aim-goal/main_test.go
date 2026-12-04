package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/goalsource/file"
)

// examples is the folder a stranger runs the command on.
const examples = "../../../../examples/goal-check"

func example(name string) string {
	return filepath.Join(examples, name)
}

// check runs "aim-goal check GOAL --from FOLDER" and returns what it printed
// and its exit code.
func check(t *testing.T, goal, folder string) (string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", goal, "--from", folder}, &stdout, &stderr)
	if stderr.Len() != 0 {
		t.Fatalf("the check wrote to stderr: %s", stderr.String())
	}
	return stdout.String(), code
}

// writeFiles writes a folder of files and returns its path.
func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func hasLine(out, line string) bool {
	for _, l := range strings.Split(out, "\n") {
		if l == line {
			return true
		}
	}
	return false
}

func wantLine(t *testing.T, out, line string) {
	t.Helper()
	if !hasLine(out, line) {
		t.Errorf("the report has no line\n  %s\nreport:\n%s", line, out)
	}
}

// verdictOf returns the last word or words of the counts line.
func verdictOf(t *testing.T, out string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^ASKED \d+     ALLOWED \d+     EXTRA \d+     MISSING \d+        (.+)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("the report has no counts line:\n%s", out)
	}
	return m[1]
}

// Test a.
func TestCheck_EqualSetsMatchAndExitZero(t *testing.T) {
	out, code := check(t, example("goal.json"), example("match"))

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	wantLine(t, out, "GOAL   agents of kind invoice-reader may use role-a and nothing else")
	wantLine(t, out, "READ   3 of 3 sources, 3 resources")
	wantLine(t, out, "ASKED 1     ALLOWED 1     EXTRA 0     MISSING 0        MATCH")
	wantLine(t, out, "  asked + allowed   invoice-reader -> role-a")
	for _, word := range []string{"EXTRA:", "EXTRA,", "MISSING:", "NOT READ:"} {
		if strings.Contains(out, word) {
			t.Errorf("a match must print no finding, got %q in:\n%s", word, out)
		}
	}
}

// Test b.
func TestCheck_OneMoreKindIsExtraAndExitTwo(t *testing.T) {
	out, code := check(t, example("goal.json"), example("wider"))

	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	wantLine(t, out, "ASKED 1     ALLOWED 2     EXTRA 1     MISSING 0        EXTRA")
	wantLine(t, out, "  allowed only      payments-writer -> role-a")
	wantLine(t, out, "EXTRA: agents of kind payments-writer can use role-a. Nobody asked for it. Source: roles.json, role-a rule 4.")
	if n := strings.Count(out, "\nEXTRA"); n != 1 {
		t.Errorf("the wider example must print one EXTRA line, got %d:\n%s", n, out)
	}
}

// Test c.
func TestCheck_OpenPattern(t *testing.T) {
	out, code := check(t, example("goal.json"), example("open-pattern"))
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	wantLine(t, out, "EXTRA: role-a accepts any agent (pattern invoice-*). The goal names one kind.")
	wantLine(t, out, "  allowed only      any other -> role-a")

	out, code = check(t, example("goal-pattern.json"), example("open-pattern"))
	if code != 0 || verdictOf(t, out) != "MATCH" {
		t.Errorf("the same pattern stated in the goal: exit code = %d, verdict = %q, want 0 and MATCH\n%s",
			code, verdictOf(t, out), out)
	}
	wantLine(t, out, "GOAL   agents of any kind that matches invoice-* may use role-a and nothing else")
}

// Test d.
func TestCheck_UnknownConditionCannotBeDecided(t *testing.T) {
	out, code := check(t, example("goal.json"), example("unknown-condition"))

	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	wantLine(t, out, "EXTRA, cannot decide: role-a has a condition this check does not understand: "+
		"source-network (the caller comes from network 10.20.0.0/16). Counted as extra.")
	wantLine(t, out, "  cannot decide     payments-writer -> role-a")
	wantLine(t, out, "ASKED 1     ALLOWED 2     EXTRA 1     MISSING 0        EXTRA")
}

// Test e.
func TestCheck_NotReadNeverPrintsTheBareWordMatch(t *testing.T) {
	out, code := check(t, example("goal.json"), example("not-read"))

	if code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
	wantLine(t, out, "READ   3 of 4 sources, 3 resources")
	wantLine(t, out, "ASKED 1     ALLOWED 1     EXTRA 0     MISSING 0        MATCH in what was read")
	wantLine(t, out, "NOT READ: roles of team b: file not found. The result holds only for what was read.")

	all := strings.Count(out, "MATCH")
	qualified := strings.Count(out, "MATCH in what was read")
	if all == 0 || all != qualified {
		t.Errorf("MATCH is printed %d times and %d of them say \"in what was read\":\n%s", all, qualified, out)
	}
}

func TestCheck_NotReadWithAnExtraPairExitsTwo(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"manifest.json": `{"sources": [{"file": "roles.json"}, {"name": "team b", "notRead": "the exporter was refused access"}]}`,
		"roles.json": `{"resources": [{"name": "role-a", "accepts": [
		  {"kind": "invoice-reader"}, {"kind": "payments-writer", "where": "rule 2"}]}]}`,
	})
	out, code := check(t, example("goal.json"), dir)

	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if got := verdictOf(t, out); got != "EXTRA in what was read" {
		t.Errorf("verdict = %q, want %q", got, "EXTRA in what was read")
	}
	wantLine(t, out, "NOT READ: team b: the exporter was refused access. The result holds only for what was read.")
}

// Test f.
func TestCheck_AskedAndNotAllowedIsMissingAndExitFour(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"manifest.json": `{"sources": [{"file": "roles.json"}]}`,
		"roles.json": `{"kinds": ["invoice-reader"], "resources": [{"name": "role-a",
		  "refuses": [{"kind": "invoice-reader", "reason": "role-a rule 1 was removed on review"}]}]}`,
	})
	out, code := check(t, example("goal.json"), dir)

	if code != 4 {
		t.Errorf("exit code = %d, want 4", code)
	}
	wantLine(t, out, "ASKED 1     ALLOWED 0     EXTRA 0     MISSING 1        MISSING")
	wantLine(t, out, "  asked only        invoice-reader -> role-a")
	wantLine(t, out, "MISSING: agents of kind invoice-reader cannot use role-a: role-a rule 1 was removed on review.")
}

// Test g.
func TestCheck_OtherDoorsAreListedAndDoNotChangeTheResult(t *testing.T) {
	with, withCode := check(t, example("goal.json"), example("match"))

	wantLine(t, with, "  other doors       2 entries that are not agent kinds may also use role-a")
	wantLine(t, with, "                      person: dana@example.com (roles.json, role-a rule 2)")
	wantLine(t, with, "                      system: nightly-backup (roles.json, role-a rule 3)")
	wantLine(t, with, "  other doors       2 entries that are not agent kinds may use 2 resources that no agent kind may use")

	bare := writeFiles(t, map[string]string{
		"manifest.json": `{"sources": [{"file": "kinds.json"}, {"file": "roles.json"}, {"file": "storage.json"}]}`,
		"kinds.json":    `{"kinds": ["invoice-reader", "payments-writer", "report-builder"]}`,
		"roles.json": `{"resources": [
		  {"name": "role-a", "accepts": [{"kind": "invoice-reader", "where": "role-a rule 1"}]},
		  {"name": "role-b"}]}`,
		"storage.json": `{"resources": [{"name": "bucket-reports"}]}`,
	})
	without, withoutCode := check(t, example("goal.json"), bare)

	if strings.Contains(without, "other doors") {
		t.Fatalf("the export with no door prints doors:\n%s", without)
	}
	if withCode != withoutCode || withCode != 0 {
		t.Errorf("exit codes %d with doors and %d without, want 0 and 0", withCode, withoutCode)
	}
	var kept []string
	for _, line := range strings.Split(with, "\n") {
		if !strings.HasPrefix(line, "  other doors") && !strings.HasPrefix(line, "                    ") {
			kept = append(kept, line)
		}
	}
	if got := strings.Join(kept, "\n"); got != without {
		t.Errorf("apart from the doors the reports differ:\n-- with doors\n%s\n-- without\n%s", got, without)
	}
}

// Test i: the numbers in the report equal the sizes of the sets. The sets are
// counted here from the rows of the table and from the result of the check.
func TestCheck_TheNumbersEqualTheSizesOfTheSets(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"manifest.json": `{"sources": [{"file": "kinds.json"}, {"file": "roles.json"}, {"name": "team b", "file": "gone.json"}]}`,
		"kinds.json":    `{"kinds": ["invoice-reader", "payments-writer", "report-builder"]}`,
		"roles.json": `{"resources": [
		  {"name": "role-a", "accepts": [{"kind": "invoice-reader"}, {"kind": "payments-writer"}]},
		  {"name": "role-b", "accepts": [
		    {"kind": "report-builder"},
		    {"kind": "payments-writer", "conditions": [{"type": "time-of-day"}]}]},
		  {"name": "role-c", "patterns": [{"pattern": "report-*"}]},
		  {"name": "role-d"}
		]}`,
	})
	goal := filepath.Join(writeFiles(t, map[string]string{"goal.json": `{"goal": [
	  {"kind": "invoice-reader", "action": "use", "resource": "role-a"},
	  {"kind": "invoice-reader", "action": "use", "resource": "role-b"},
	  {"kind": "report-builder", "action": "use", "resource": "role-b"}
	]}`}), "goal.json")

	out, code := check(t, goal, dir)
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}

	// Counted by hand from the settings above.
	// Asked:   invoice-reader/role-a, invoice-reader/role-b, report-builder/role-b.
	// Allowed: invoice-reader/role-a, payments-writer/role-a, report-builder/role-b,
	//          payments-writer/role-b (cannot decide), report-builder/role-c, any other/role-c.
	// Extra:   payments-writer/role-a, payments-writer/role-b, report-builder/role-c, any other/role-c.
	// Missing: invoice-reader/role-b.
	wantLine(t, out, "READ   2 of 3 sources, 4 resources")
	wantLine(t, out, "ASKED 3     ALLOWED 6     EXTRA 4     MISSING 1        EXTRA and MISSING in what was read")

	m := regexp.MustCompile(`(?m)^ASKED (\d+)     ALLOWED (\d+)     EXTRA (\d+)     MISSING (\d+) `).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no counts line in:\n%s", out)
	}
	printed := make([]int, 4)
	for i := range printed {
		printed[i], _ = strconv.Atoi(m[i+1])
	}

	// The same sets, from the result the report was made of.
	g, err := readGoal(goal)
	if err != nil {
		t.Fatal(err)
	}
	export, err := file.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	res := application.CheckGoal(g, export)
	sets := []int{len(res.Asked), len(res.Allowed), len(res.Extra), len(res.Missing)}
	for i, name := range []string{"ASKED", "ALLOWED", "EXTRA", "MISSING"} {
		if printed[i] != sets[i] {
			t.Errorf("%s: the report prints %d and the set holds %d", name, printed[i], sets[i])
		}
	}

	// And from the rows of the table: one row per pair.
	rows := map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		for _, label := range []string{rowBoth, rowExtra, rowUndecided, rowMissing} {
			if strings.HasPrefix(line, "  "+label+" ") && strings.Contains(line, " -> ") {
				rows[label]++
			}
		}
	}
	if got := rows[rowBoth] + rows[rowMissing]; got != printed[0] {
		t.Errorf("rows asked = %d, the report prints ASKED %d", got, printed[0])
	}
	if got := rows[rowBoth] + rows[rowExtra] + rows[rowUndecided]; got != printed[1] {
		t.Errorf("rows allowed = %d, the report prints ALLOWED %d", got, printed[1])
	}
	if got := rows[rowExtra] + rows[rowUndecided]; got != printed[2] {
		t.Errorf("rows extra = %d, the report prints EXTRA %d", got, printed[2])
	}
	if rows[rowMissing] != printed[3] {
		t.Errorf("rows missing = %d, the report prints MISSING %d", rows[rowMissing], printed[3])
	}

	// One finding line per finding, and one NOT READ line per unread source.
	if got := strings.Count(out, "\nEXTRA: ") + strings.Count(out, "\nEXTRA, cannot decide: "); got != printed[2] {
		t.Errorf("EXTRA lines = %d, the report prints EXTRA %d", got, printed[2])
	}
	if got := strings.Count(out, "\nMISSING: "); got != printed[3] {
		t.Errorf("MISSING lines = %d, the report prints MISSING %d", got, printed[3])
	}
	if got := strings.Count(out, "\nNOT READ: "); got != 1 {
		t.Errorf("NOT READ lines = %d, want 1", got)
	}
}

func TestHelp_StatesTheExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--help"}, &stdout, &stderr); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	help := stdout.String()
	for _, want := range []string{
		"aim-goal check GOAL.json --from FOLDER",
		"0   MATCH",
		"2   EXTRA",
		"3   NOT READ",
		"4   MISSING",
		"no network call",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the help text does not hold %q:\n%s", want, help)
		}
	}
}

func TestRun_ACheckThatCannotRunExitsOneAndPrintsNoReport(t *testing.T) {
	badGoal := filepath.Join(writeFiles(t, map[string]string{"goal.json": `{"goal": []}`}), "goal.json")
	unknownField := filepath.Join(writeFiles(t, map[string]string{
		"goal.json": `{"goal": [{"kind": "a", "action": "use", "resource": "r", "unless": "x"}]}`,
	}), "goal.json")
	cases := map[string][]string{
		"no arguments":         {},
		"unknown command":      {"compare", example("goal.json"), "--from", example("match")},
		"no folder":            {"check", example("goal.json")},
		"no goal":              {"check", "--from", example("match")},
		"two goals":            {"check", example("goal.json"), example("goal.json"), "--from", example("match")},
		"unknown flag":         {"check", example("goal.json"), "--from", example("match"), "--live"},
		"flag with no value":   {"check", example("goal.json"), "--from"},
		"goal not found":       {"check", example("no-such-goal.json"), "--from", example("match")},
		"empty goal":           {"check", badGoal, "--from", example("match")},
		"goal with a new word": {"check", unknownField, "--from", example("match")},
		"folder not found":     {"check", example("goal.json"), "--from", example("no-such-folder")},
		"folder, no manifest":  {"check", example("goal.json"), "--from", examples},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(args, &stdout, &stderr); code != exitUsage {
				t.Errorf("exit code = %d, want %d", code, exitUsage)
			}
			if stdout.Len() != 0 {
				t.Errorf("a check that did not run printed a report:\n%s", stdout.String())
			}
			if stderr.Len() == 0 {
				t.Error("a check that did not run said nothing")
			}
		})
	}
}

func TestCheck_TheFlagMayComeFirstOrUseAnEqualsSign(t *testing.T) {
	want, _ := check(t, example("goal.json"), example("wider"))
	for _, args := range [][]string{
		{"check", "--from", example("wider"), example("goal.json")},
		{"check", example("goal.json"), "--from=" + example("wider")},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 || stdout.String() != want {
			t.Errorf("run(%v) = %d with report:\n%s", args, code, stdout.String())
		}
	}
}

// The README of the examples shows the output of the wider example. This
// keeps the pasted text equal to what the command prints.
func TestExamplesReadme_ShowsTheRealOutputOfTheWiderExample(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join(examples, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := check(t, example("goal.json"), example("wider"))
	if !strings.Contains(string(readme), out) {
		t.Errorf("examples/goal-check/README.md does not hold the real output of the wider example:\n%s", out)
	}
	first := strings.SplitN(string(readme), "\n", 2)[0]
	command := "go -C apps/backend run ./cmd/aim-goal check ../../examples/goal-check/goal.json --from ../../examples/goal-check/wider"
	if !strings.Contains(first, command) {
		t.Errorf("the first line of the README is not the command a stranger runs:\n%s", first)
	}
}
