package file

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/goalsource"
)

// writeExport writes a folder of files and returns its path.
func writeExport(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const twoSourceManifest = `{"sources": [
  {"name": "agent kinds", "file": "kinds.json"},
  {"name": "roles", "file": "roles.json"}
]}`

func TestLoad_ReadsKindsResourcesAndSettings(t *testing.T) {
	dir := writeExport(t, map[string]string{
		"manifest.json": twoSourceManifest,
		"kinds.json":    `{"kinds": ["invoice-reader", "payments-writer"]}`,
		"roles.json": `{"resources": [
		  {
		    "name": "role-a",
		    "accepts": [
		      {"kind": "invoice-reader", "where": "role-a rule 1"},
		      {"kind": "report-builder", "conditions": [{"type": "always"}]}
		    ],
		    "patterns": [{"pattern": "invoice-*", "where": "role-a rule 2"}],
		    "otherDoors": [{"name": "dana@example.com", "type": "person", "where": "role-a rule 3"}],
		    "refuses": [{"kind": "payments-writer", "reason": "role-a rule 4 refuses it"}]
		  },
		  {"name": "role-b"}
		]}`,
	})

	e, err := Load(dir)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	if got, want := e.Kinds(), []string{"invoice-reader", "payments-writer", "report-builder"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Kinds() = %v, want %v (a kind a resource accepts is a kind the export names)", got, want)
	}
	if got, want := e.Resources(), []string{"role-a", "role-b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Resources() = %v, want %v", got, want)
	}
	wantAccepts := []goalsource.Accepted{
		{Kind: "invoice-reader", Where: "roles.json, role-a rule 1"},
		{Kind: "report-builder", Where: "roles.json, resource role-a"},
	}
	if got := e.Accepts("role-a"); !reflect.DeepEqual(got, wantAccepts) {
		t.Errorf("Accepts() = %+v, want %+v", got, wantAccepts)
	}
	wantPatterns := []goalsource.Pattern{{Pattern: "invoice-*", Where: "roles.json, role-a rule 2"}}
	if got := e.Patterns("role-a"); !reflect.DeepEqual(got, wantPatterns) {
		t.Errorf("Patterns() = %+v, want %+v", got, wantPatterns)
	}
	wantDoors := []goalsource.Door{{Name: "dana@example.com", Type: "person", Where: "roles.json, role-a rule 3"}}
	if got := e.OtherDoors("role-a"); !reflect.DeepEqual(got, wantDoors) {
		t.Errorf("OtherDoors() = %+v, want %+v", got, wantDoors)
	}
	wantRefusals := []goalsource.Refusal{{Kind: "payments-writer", Reason: "role-a rule 4 refuses it"}}
	if got := e.Refusals("role-a"); !reflect.DeepEqual(got, wantRefusals) {
		t.Errorf("Refusals() = %+v, want %+v", got, wantRefusals)
	}
	if e.SourcesNamed() != 2 || len(e.NotRead()) != 0 {
		t.Errorf("SourcesNamed() = %d, NotRead() = %v, want 2 and none", e.SourcesNamed(), e.NotRead())
	}
	if e.Accepts("no-such-resource") != nil || e.Undecided("role-b") != nil {
		t.Error("a resource with no setting must answer nothing")
	}
}

func TestLoad_ConditionsTheReaderKnowsAndDoesNotKnow(t *testing.T) {
	dir := writeExport(t, map[string]string{
		"manifest.json": `{"sources": [{"file": "roles.json"}]}`,
		"roles.json": `{"resources": [{
		  "name": "role-a",
		  "accepts": [
		    {"kind": "invoice-reader", "conditions": [{"type": "always"}]},
		    {"kind": "payments-writer", "conditions": [{"type": "never"}]},
		    {"kind": "report-builder", "where": "rule 3",
		     "conditions": [{"type": "source-network", "text": "the caller comes from network 10.20.0.0/16"}]}
		  ],
		  "patterns": [
		    {"pattern": "*", "conditions": [{"type": "tag-equals"}]},
		    {"pattern": "old-*", "conditions": [{"type": "never"}]}
		  ]
		}]}`,
	})

	e, err := Load(dir)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	if got := e.Accepts("role-a"); len(got) != 1 || got[0].Kind != "invoice-reader" {
		t.Errorf("Accepts() = %+v, want invoice-reader only", got)
	}
	if got := e.Patterns("role-a"); len(got) != 0 {
		t.Errorf("Patterns() = %+v, want none", got)
	}
	want := []goalsource.Condition{
		{Text: "source-network (the caller comes from network 10.20.0.0/16)", Kind: "report-builder", Where: "roles.json, rule 3"},
		{Text: "tag-equals", Where: "roles.json, resource role-a"},
	}
	if got := e.Undecided("role-a"); !reflect.DeepEqual(got, want) {
		t.Errorf("Undecided() = %+v, want %+v", got, want)
	}
}

func TestLoad_ASourceThatCannotBeReadIsKept(t *testing.T) {
	outside := writeExport(t, map[string]string{"secret.json": `{"kinds": ["outsider"]}`})
	dir := writeExport(t, map[string]string{
		"manifest.json": `{"sources": [
		  {"name": "roles", "file": "roles.json"},
		  {"name": "gone", "file": "gone.json"},
		  {"name": "broken", "file": "broken.json"},
		  {"name": "newer form", "file": "newer.json"},
		  {"name": "declared", "notRead": "the exporter was refused access"},
		  {"name": "no file"},
		  {"name": "outside", "file": "../` + filepath.Base(outside) + `/secret.json"},
		  {"name": "reserved", "file": "reserved.json"}
		]}`,
		"roles.json":    `{"resources": [{"name": "role-a", "accepts": [{"kind": "invoice-reader"}]}]}`,
		"broken.json":   `{"resources": [`,
		"newer.json":    `{"resources": [{"name": "role-z", "accepts": [{"kind": "x"}], "exceptions": ["y"]}]}`,
		"reserved.json": `{"kinds": ["any other"]}`,
	})

	e, err := Load(dir)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	if e.SourcesNamed() != 8 {
		t.Errorf("SourcesNamed() = %d, want 8", e.SourcesNamed())
	}
	got := map[string]string{}
	for _, u := range e.NotRead() {
		got[u.Source] = u.Reason
	}
	if len(got) != 7 {
		t.Fatalf("NotRead() = %+v, want 7 sources", e.NotRead())
	}
	if got["gone"] != "file not found" {
		t.Errorf("gone: reason %q, want %q", got["gone"], "file not found")
	}
	if got["declared"] != "the exporter was refused access" {
		t.Errorf("declared: reason %q", got["declared"])
	}
	if got["no file"] != "the manifest gives no file for it" {
		t.Errorf("no file: reason %q", got["no file"])
	}
	for _, name := range []string{"broken", "newer form"} {
		if !strings.HasPrefix(got[name], "not in the form this reader knows") {
			t.Errorf("%s: reason %q", name, got[name])
		}
	}
	if !strings.Contains(got["newer form"], "exceptions") {
		t.Errorf("newer form: the reason %q does not name the unknown field", got["newer form"])
	}
	if got["outside"] == "" {
		t.Error("a file outside the folder was read")
	}
	if !strings.Contains(got["reserved"], "reserved") {
		t.Errorf("reserved: reason %q", got["reserved"])
	}

	// Nothing from a source that was not read reaches the export.
	if want := []string{"role-a"}; !reflect.DeepEqual(e.Resources(), want) {
		t.Errorf("Resources() = %v, want %v", e.Resources(), want)
	}
	if want := []string{"invoice-reader"}; !reflect.DeepEqual(e.Kinds(), want) {
		t.Errorf("Kinds() = %v, want %v", e.Kinds(), want)
	}
	for _, reason := range got {
		if strings.Contains(reason, dir) {
			t.Errorf("the reason %q holds the local path", reason)
		}
	}
}

func TestLoad_AFileThatMixesUpKindsAndPatternsIsNotRead(t *testing.T) {
	for name, content := range map[string]string{
		"a pattern under accepts": `{"resources": [{"name": "role-a", "accepts": [{"kind": "invoice-*"}]}]}`,
		"a kind under patterns":   `{"resources": [{"name": "role-a", "patterns": [{"pattern": "invoice-reader"}]}]}`,
		"a resource with no name": `{"resources": [{"accepts": [{"kind": "invoice-reader"}]}]}`,
		"a kind with no name":     `{"resources": [{"name": "role-a", "accepts": [{"kind": ""}]}]}`,
		"two JSON values":         `{"kinds": []} {"kinds": []}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeExport(t, map[string]string{
				"manifest.json": `{"sources": [{"file": "roles.json"}]}`,
				"roles.json":    content,
			})
			e, err := Load(dir)
			if err != nil {
				t.Fatalf("Load() = %v", err)
			}
			if len(e.NotRead()) != 1 || len(e.Resources()) != 0 {
				t.Errorf("NotRead() = %+v, Resources() = %v; want the source not read", e.NotRead(), e.Resources())
			}
		})
	}
}

func TestLoad_FailsWhenTheManifestCannotBeUsed(t *testing.T) {
	cases := map[string]map[string]string{
		"no manifest":      {"roles.json": `{}`},
		"broken manifest":  {"manifest.json": `{"sources": `},
		"unknown field":    {"manifest.json": `{"sources": [{"file": "a.json"}], "extra": 1}`},
		"no source named":  {"manifest.json": `{"sources": []}`},
		"not the manifest": {"manifest.json": `[]`},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeExport(t, files)); err == nil {
				t.Error("Load() = nil, want an error")
			}
		})
	}
	if _, err := Load(filepath.Join(t.TempDir(), "no-such-folder")); err == nil {
		t.Error("Load() of a folder that does not exist = nil, want an error")
	}
}

func TestLoad_TheSameResourceInTwoSourcesIsOneResource(t *testing.T) {
	dir := writeExport(t, map[string]string{
		"manifest.json": `{"sources": [{"file": "a.json"}, {"file": "b.json"}]}`,
		"a.json":        `{"resources": [{"name": "role-a", "accepts": [{"kind": "invoice-reader"}]}]}`,
		"b.json":        `{"resources": [{"name": "role-a", "accepts": [{"kind": "payments-writer"}]}]}`,
	})
	e, err := Load(dir)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	if len(e.Resources()) != 1 || len(e.Accepts("role-a")) != 2 {
		t.Errorf("Resources() = %v, Accepts() = %+v", e.Resources(), e.Accepts("role-a"))
	}
}
