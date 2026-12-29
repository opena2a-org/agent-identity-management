package domain

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sweepTestDigest      = "sha256:1f0c22aa9a41c07e1f0c22aa9a41c07e1f0c22aa9a41c07e1f0c22aa9a41c07e"
	sweepTestOtherDigest = "sha256:9a41c07e1f0c22aa9a41c07e1f0c22aa9a41c07e1f0c22aa9a41c07e1f0c22aa"
)

// sweepSample is a sweep with a found thing of every kind, and with every
// field of the form in it at least once.
func sweepSample() map[string]any {
	return map[string]any{
		"schema":       1,
		"sweepId":      "7b1e6c1e-2f0a-4d57-9a55-0c5d7e3a1f10",
		"machineId":    "c0a8e1f4-58d2-4c1b-b8a1-3f2d9e7a6b55",
		"machineLabel": "build box 2",
		"systemFamily": "linux",
		"toolVersion":  "0.9.1",
		"listVersion":  3,
		"startedAt":    "2026-12-28T09:00:00Z",
		"tookMs":       310,
		"scope":        "start-folder",
		"partial":      false,
		"skipped":      map[string]any{"tooLarge": 1, "unreadable": 2, "timeLimit": 0, "overCount": 0, "entryName": 0},
		"found": []any{
			map[string]any{"kind": "agent-program", "knownName": "listed-assistant", "place": "process-table", "processCount": 2},
			map[string]any{
				"kind": "agent-identity", "place": "sdk-credentials", "folderDigest": sweepTestOtherDigest,
				"agentId": "2f6f0f6e-8d1c-4a3b-9c1d-5e6f7a8b9c0d", "publicKeyDigest": sweepTestDigest,
				"serverHost": "aim.example.test",
			},
			map[string]any{
				"kind": "tool-server", "entryName": "@acme/files", "place": "start-folder-1", "transport": "stdio",
				"folderDigest": sweepTestOtherDigest,
				"package":      map[string]any{"ecosystem": "ecosystem-a", "name": "@acme/example-files-server", "version": "1.2.0"},
			},
			map[string]any{
				"kind": "tool-server", "entryName": "tickets", "place": "client-config-2", "transport": "sse",
				"remoteHostDigest": sweepTestDigest,
			},
			map[string]any{"kind": "local-model", "knownName": "listed-runtime", "place": "process-table", "processCount": 1},
			map[string]any{"kind": "ai-configuration-file", "knownName": "config-file-7", "place": "start-folder", "folderDigest": sweepTestOtherDigest},
			map[string]any{
				"kind": "framework-package", "knownName": "listed-framework", "place": "global-packages",
				"package": map[string]any{"ecosystem": "ecosystem-b", "name": "example_framework", "version": "2.0.0"},
			},
		},
	}
}

// Indexes of the things of sweepSample.
const (
	sweepSampleProgram = iota
	sweepSampleIdentity
	sweepSampleToolServer
	sweepSampleRemoteToolServer
	sweepSampleLocalModel
	sweepSampleConfigFile
	sweepSampleFramework
)

func sweepSampleThing(sample map[string]any, i int) map[string]any {
	return sample["found"].([]any)[i].(map[string]any)
}

// sweepBytes is the sample, changed by change, as a machine would send it.
func sweepBytes(t *testing.T, change func(sample map[string]any)) []byte {
	t.Helper()
	sample := sweepSample()
	if change != nil {
		change(sample)
	}
	payload, err := json.Marshal(sample)
	require.NoError(t, err)
	return payload
}

func requireSweepHeld(t *testing.T, payload []byte, msg string) *Sweep {
	t.Helper()
	sweep, refusal := CheckSweep(payload)
	if refusal != nil {
		require.FailNow(t, "the sweep was refused", "%s: %s", msg, refusal.Error())
	}
	require.NotNil(t, sweep, msg)
	return sweep
}

func requireSweepRefused(t *testing.T, payload []byte, field, reason, msg string) {
	t.Helper()
	sweep, refusal := CheckSweep(payload)
	require.NotNil(t, refusal, "%s: the sweep was not refused", msg)
	assert.Nil(t, sweep, "%s: a refused sweep is not handed on", msg)
	assert.Equal(t, field, refusal.Field, "%s: refused by the name of the field (%s)", msg, refusal.Reason)
	assert.Contains(t, refusal.Reason, reason, "%s: the refusal says why", msg)
	assert.Contains(t, refusal.Error(), field, "%s: the error names the field", msg)
}

func TestCheckSweep_ASampleWithAThingOfEveryKindHoldsTheForm(t *testing.T) {
	sweep := requireSweepHeld(t, sweepBytes(t, nil), "the sample")

	kinds := map[SweepKind]bool{}
	for _, finding := range sweep.Found {
		kinds[finding.Kind] = true
	}
	for _, kind := range SweepKinds {
		assert.True(t, kinds[kind], "the sample holds a thing of kind %s", kind)
	}

	assert.Equal(t, SweepSchemaVersion, sweep.Schema)
	assert.Equal(t, "7b1e6c1e-2f0a-4d57-9a55-0c5d7e3a1f10", sweep.SweepID)
	assert.Equal(t, "c0a8e1f4-58d2-4c1b-b8a1-3f2d9e7a6b55", sweep.MachineID)
	assert.Equal(t, "build box 2", sweep.MachineLabel)
	assert.Equal(t, SweepSystemLinux, sweep.SystemFamily)
	assert.Equal(t, "0.9.1", sweep.ToolVersion)
	assert.Equal(t, 3, sweep.ListVersion)
	assert.Equal(t, "2026-12-28T09:00:00Z", sweep.StartedAt.UTC().Format("2006-01-02T15:04:05Z"))
	assert.Equal(t, 310, sweep.TookMs)
	assert.Equal(t, SweepScopeStartFolder, sweep.Scope)
	assert.False(t, sweep.Partial)
	assert.Equal(t, SweepSkipped{TooLarge: 1, Unreadable: 2}, sweep.Skipped)
	require.Len(t, sweep.Found, 7)
	assert.Equal(t, SweepFinding{Kind: SweepKindAgentProgram, KnownName: "listed-assistant", Place: "process-table", ProcessCount: 2},
		sweep.Found[sweepSampleProgram])
	assert.Equal(t, SweepFinding{
		Kind: SweepKindAgentIdentity, Place: "sdk-credentials", FolderDigest: sweepTestOtherDigest,
		AgentID: "2f6f0f6e-8d1c-4a3b-9c1d-5e6f7a8b9c0d", PublicKeyDigest: sweepTestDigest, ServerHost: "aim.example.test",
	}, sweep.Found[sweepSampleIdentity])
	assert.Equal(t, SweepFinding{
		Kind: SweepKindToolServer, EntryName: "@acme/files", Place: "start-folder-1", Transport: SweepTransportStdio,
		FolderDigest: sweepTestOtherDigest,
		Package:      &SweepPackage{Ecosystem: "ecosystem-a", Name: "@acme/example-files-server", Version: "1.2.0"},
	}, sweep.Found[sweepSampleToolServer])
	assert.Equal(t, SweepFinding{
		Kind: SweepKindToolServer, EntryName: "tickets", Place: "client-config-2", Transport: SweepTransportSSE,
		RemoteHostDigest: sweepTestDigest,
	}, sweep.Found[sweepSampleRemoteToolServer])

	// What the check hands on writes back to the same form.
	again, err := json.Marshal(sweep)
	require.NoError(t, err)
	requireSweepHeld(t, again, "the sweep the check handed on, written again")

	// A sweep that found nothing holds the form too.
	requireSweepHeld(t, sweepBytes(t, func(s map[string]any) { s["found"] = []any{}; s["scope"] = "home" }), "an empty sweep")
}

func TestCheckSweep_RefusesAFieldOutsideTheFormByName(t *testing.T) {
	cases := []struct {
		field  string
		change func(s map[string]any)
	}{
		{"hostName", func(s map[string]any) { s["hostName"] = "box" }},
		{"userName", func(s map[string]any) { s["userName"] = "" }},
		{"skipped.other", func(s map[string]any) { s["skipped"].(map[string]any)["other"] = 0 }},
		{"found[0].processId", func(s map[string]any) { sweepSampleThing(s, sweepSampleProgram)["processId"] = 4211 }},
		{"found[2].commandLine", func(s map[string]any) { sweepSampleThing(s, sweepSampleToolServer)["commandLine"] = "run" }},
		{"found[2].riskWord", func(s map[string]any) { sweepSampleThing(s, sweepSampleToolServer)["riskWord"] = nil }},
		{"found[2].package.arguments", func(s map[string]any) {
			sweepSampleThing(s, sweepSampleToolServer)["package"].(map[string]any)["arguments"] = []any{}
		}},
		{"found[6].package.Name", func(s map[string]any) {
			sweepSampleThing(s, sweepSampleFramework)["package"].(map[string]any)["Name"] = "x"
		}},
		// A field of the form on a kind that does not carry it.
		{"found[0].agentId", func(s map[string]any) {
			sweepSampleThing(s, sweepSampleProgram)["agentId"] = "2f6f0f6e-8d1c-4a3b-9c1d-5e6f7a8b9c0d"
		}},
		{"found[1].processCount", func(s map[string]any) { sweepSampleThing(s, sweepSampleIdentity)["processCount"] = 1 }},
		{"found[4].entryName", func(s map[string]any) { sweepSampleThing(s, sweepSampleLocalModel)["entryName"] = "x" }},
		{"found[5].transport", func(s map[string]any) { sweepSampleThing(s, sweepSampleConfigFile)["transport"] = "stdio" }},
	}
	for _, tc := range cases {
		requireSweepRefused(t, sweepBytes(t, tc.change), tc.field, "not a field of the form", tc.field)
	}

	// Every field the form names is refused by name once it is spelled
	// another way, at every place of the sample.
	for _, leaf := range sweepLeaves(sweepSample()) {
		payload := sweepBytes(t, func(s map[string]any) {
			target := sweepLeaves(s)[leaf.index]
			target.parent[target.key+"X"] = target.parent[target.key]
		})
		requireSweepRefused(t, payload, leaf.path+"X", "not a field of the form", leaf.path+"X")
	}

	// A field given twice is refused by name: a second reader could keep
	// the other of the two.
	twice := strings.Replace(string(sweepBytes(t, nil)), `"machineLabel":"build box 2"`,
		`"machineLabel":"build box 2","machineLabel":"other"`, 1)
	requireSweepRefused(t, []byte(twice), "machineLabel", "given twice", "a field given twice")

	// A field that must be there and is not is refused by name.
	for _, field := range sweepRequiredFields {
		field := field
		requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { delete(s, field) }), field, "missing", "without "+field)
	}
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { delete(sweepSampleThing(s, 3), "place") }),
		"found[3].place", "missing", "a thing with no place")
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { delete(sweepSampleThing(s, 3), "kind") }),
		"found[3].kind", "missing", "a thing with no kind")

	// What is not one sweep is refused as a whole.
	for _, payload := range []string{``, `[]`, `"sweep"`, `{"schema":1`, string(sweepBytes(t, nil)) + `{}`} {
		_, refusal := CheckSweep([]byte(payload))
		require.NotNil(t, refusal, "payload %q", payload)
		assert.Equal(t, SweepWhole, refusal.Field, "payload %q", payload)
	}
}

// sweepLeaf is one field of a sample that holds a single value.
type sweepLeaf struct {
	index  int
	path   string
	parent map[string]any
	key    string
}

// sweepLeaves lists every field of a sample that holds a text, a number or
// a flag, in one fixed order.
func sweepLeaves(sample map[string]any) []sweepLeaf {
	var leaves []sweepLeaf
	var walk func(object map[string]any, path string)
	walk = func(object map[string]any, path string) {
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			field := sweepFieldPath(path, key)
			switch value := object[key].(type) {
			case map[string]any:
				walk(value, field)
			case []any:
				for i, item := range value {
					walk(item.(map[string]any), fmt.Sprintf("%s[%d]", field, i))
				}
			default:
				leaves = append(leaves, sweepLeaf{index: len(leaves), path: field, parent: object, key: key})
			}
		}
	}
	walk(sample, "")
	return leaves
}

func TestCheckSweep_RefusesAPathUnderAHomeFolderByField(t *testing.T) {
	// The path a home folder has on one system is joined here from its parts,
	// so that no line of this file holds one written out.
	homeFolder := strings.Join([]string{"", "Users", "alice"}, "/")
	paths := []string{
		homeFolder + "/work/agent",
		"/home/alice/.config/tool.json",
		`C:\Users\alice\AppData\Roaming`,
		"c:/users/alice",
		"~/projects/agent",
		"~alice/projects",
		"~",
		"/root/.ssh",
		"$HOME/agent",
		`%USERPROFILE%\agent`,
		"file://" + homeFolder + "/agent",
		"runs in /home/alice/agent today",
		`C:\Documents and Settings\alice`,
	}

	// Every text field of the sample, one at a time, with every path.
	texts := 0
	for _, leaf := range sweepLeaves(sweepSample()) {
		if _, isText := leaf.parent[leaf.key].(string); !isText {
			continue
		}
		texts++
		for _, path := range paths {
			payload := sweepBytes(t, func(s map[string]any) {
				target := sweepLeaves(s)[leaf.index]
				target.parent[target.key] = path
			})
			requireSweepRefused(t, payload, leaf.path, "path under a home folder", leaf.path+" = "+path)
		}
	}
	assert.Equal(t, 42, texts, "the sample holds every text field of every kind")

	// A text that names no home folder is not taken for one.
	for _, label := range []string{"home office laptop", "users of the lab", "build ~ 2", "a/b", "root", "C: drive", "@home"} {
		requireSweepHeld(t, sweepBytes(t, func(s map[string]any) { s["machineLabel"] = label }), "label "+label)
	}
	requireSweepHeld(t, sweepBytes(t, func(s map[string]any) {
		sweepSampleThing(s, sweepSampleToolServer)["entryName"] = "@home/files"
	}), "an entry name with a scope")
}

// A path under a home folder is refused however its separators are written:
// doubled, mixed, or with a segment of one dot between them.
func TestCheckSweep_RefusesAHomePathHoweverItsSeparatorsAreWritten(t *testing.T) {
	paths := []string{
		"/home//alice/agent",
		`C:\\Users\\alice`,
		"/Users///alice/work",
		"//home//alice",
		`/home\/alice`,
		`/home/\alice`,
		`c:\/users/\alice`,
		"/home/./alice",
		"/home/.//./alice",
		"/home//./alice",
		"//root/.ssh",
		"/./root/.ssh",
		`\\root\\.ssh`,
		"~//projects/agent",
		"~alice//projects",
		`~\\projects`,
		"$HOME//agent",
		`%USERPROFILE%\\agent`,
		"file:////Users//alice/agent",
		"runs in /home//alice/agent today",
		`C:\\Documents and Settings\\alice`,
		"/documents and settings//alice",
	}

	// Every text field of the sample, one at a time, with every path.
	texts := 0
	for _, leaf := range sweepLeaves(sweepSample()) {
		if _, isText := leaf.parent[leaf.key].(string); !isText {
			continue
		}
		texts++
		for _, path := range paths {
			payload := sweepBytes(t, func(s map[string]any) {
				target := sweepLeaves(s)[leaf.index]
				target.parent[target.key] = path
			})
			requireSweepRefused(t, payload, leaf.path, "path under a home folder", leaf.path+" = "+path)
		}
	}
	assert.Equal(t, 42, texts, "the sample holds every text field of every kind")

	// A text with the same separators that names no home folder is not taken
	// for one.
	for _, label := range []string{"a//b", "./run", "home//office", "/home//", `C:\\Users\\`, "users/./lab", "root//"} {
		requireSweepHeld(t, sweepBytes(t, func(s map[string]any) { s["machineLabel"] = label }), "label "+label)
	}
	requireSweepHeld(t, sweepBytes(t, func(s map[string]any) {
		sweepSampleThing(s, sweepSampleToolServer)["entryName"] = "@home//files"
	}), "an entry name with a doubled slash")
}

func TestCheckSweep_RefusesEachFixedWordOutsideItsSet(t *testing.T) {
	type place struct {
		field string
		set   func(s map[string]any, word any)
		words []string
	}
	places := []place{
		{"systemFamily", func(s map[string]any, w any) { s["systemFamily"] = w }, sweepWords(SweepSystemFamilies)},
		{"scope", func(s map[string]any, w any) { s["scope"] = w }, sweepWords(SweepScopes)},
		{"found[3].transport", func(s map[string]any, w any) { sweepSampleThing(s, sweepSampleRemoteToolServer)["transport"] = w },
			sweepWords(SweepTransports)},
		{"found[3].kind", func(s map[string]any, w any) { sweepSampleThing(s, sweepSampleRemoteToolServer)["kind"] = w }, nil},
	}
	assert.Len(t, SweepSystemFamilies, 3, "three system families")
	assert.Len(t, SweepTransports, 3, "three transports")
	assert.Len(t, SweepScopes, 2, "a start folder was read or it was not")
	assert.Len(t, SweepKinds, 6, "six kinds")

	for _, p := range places {
		for _, word := range p.words {
			payload := sweepBytes(t, func(s map[string]any) {
				p.set(s, word)
				if p.field == "scope" && word == string(SweepScopeHome) {
					for i := range s["found"].([]any) {
						delete(sweepSampleThing(s, i), "folderDigest")
					}
				}
			})
			requireSweepHeld(t, payload, p.field+" = "+word)
		}
		outside := []any{"other", "", " ", "LINUX", "Home", "STDIO", "Tool-Server", "linux ", "websocket", 1, true, nil,
			[]any{"linux"}, map[string]any{}}
		for _, word := range outside {
			payload := sweepBytes(t, func(s map[string]any) { p.set(s, word) })
			reason := "is not one of"
			if _, isText := word.(string); !isText {
				reason = "is not a text"
			}
			requireSweepRefused(t, payload, p.field, reason, fmt.Sprintf("%s = %#v", p.field, word))
		}
	}

	// Each kind is held with the fields it carries.
	for _, kind := range SweepKinds {
		payload := sweepBytes(t, func(s map[string]any) {
			s["found"] = []any{map[string]any{"kind": string(kind), "place": "somewhere"}}
			if kind == SweepKindToolServer {
				s["skipped"].(map[string]any)["entryName"] = 1
			}
		})
		sweep := requireSweepHeld(t, payload, "a thing of kind "+string(kind))
		assert.Equal(t, kind, sweep.Found[0].Kind)
	}
}

func TestCheckSweep_HoldsEachBoundAtItsEdge(t *testing.T) {
	digest := func(digits int) string { return "sha256:" + strings.Repeat("a", digits) }
	thing := func(i int, field string) func(s map[string]any, v any) {
		return func(s map[string]any, v any) { sweepSampleThing(s, i)[field] = v }
	}
	pkg := func(i int, field string) func(s map[string]any, v any) {
		return func(s map[string]any, v any) { sweepSampleThing(s, i)["package"].(map[string]any)[field] = v }
	}
	top := func(field string) func(s map[string]any, v any) {
		return func(s map[string]any, v any) { s[field] = v }
	}
	skipped := func(field string) func(s map[string]any, v any) {
		return func(s map[string]any, v any) { s["skipped"].(map[string]any)[field] = v }
	}

	cases := []struct {
		field   string
		set     func(s map[string]any, v any)
		held    []any
		refused []any
	}{
		{"schema", top("schema"), []any{1}, []any{0, 2, -1, "1", 1.5, nil}},
		{"sweepId", top("sweepId"), []any{"00000000-0000-0000-0000-000000000000"},
			[]any{"", "7b1e6c1e-2f0a-4d57-9a55-0c5d7e3a1f1", "7b1e6c1e-2f0a-4d57-9a55-0c5d7e3a1f100", "7B1E6C1E-2F0A-4D57-9A55-0C5D7E3A1F10", "box-of-alice-in-the-lab-at-the-window", 7}},
		{"machineId", top("machineId"), []any{"ffffffff-ffff-ffff-ffff-ffffffffffff"},
			[]any{"", "c0a8e1f4-58d2-4c1b-b8a1-3f2d9e7a6b5", "c0a8e1f458d24c1bb8a13f2d9e7a6b55aaaa", "00:1a:2b:3c:4d:5e"}},
		// 64 characters, not 64 bytes.
		{"machineLabel", top("machineLabel"), []any{"", strings.Repeat("a", 64), strings.Repeat("é", 64)},
			[]any{strings.Repeat("a", 65), strings.Repeat("é", 65), 5, nil}},
		{"toolVersion", top("toolVersion"), []any{"1", "1.2.3-beta.1+build.5", strings.Repeat("1", 64)},
			[]any{"", strings.Repeat("1", 65), "1.2 3", "1.2.3;", 1}},
		{"listVersion", top("listVersion"), []any{1, 2, 4000}, []any{0, -1, 1.5, "1"}},
		{"startedAt", top("startedAt"), []any{"2026-12-28T09:00:00Z", "2026-12-28T09:00:00.123+01:00"},
			[]any{"", "2026-12-28", "yesterday", "2026-12-28 09:00:00", "2026-13-28T09:00:00Z", 1798448400}},
		{"tookMs", top("tookMs"), []any{0, 5000}, []any{-1, 5001, 1.5, "310"}},
		{"partial", top("partial"), []any{false, true}, []any{"false", 0, nil}},
		{"skipped.tooLarge", skipped("tooLarge"), []any{0, 7}, []any{-1, 0.5, "0", nil}},
		{"skipped.unreadable", skipped("unreadable"), []any{0, 7}, []any{-1, 0.5, "0"}},
		{"found[0].processCount", thing(sweepSampleProgram, "processCount"), []any{1, 9}, []any{0, 10, -1, 1.5, "2"}},
		{"found[4].processCount", thing(sweepSampleLocalModel, "processCount"), []any{1, 9}, []any{0, 10}},
		{"found[0].knownName", thing(sweepSampleProgram, "knownName"), []any{"a", strings.Repeat("a", 64)},
			[]any{"", strings.Repeat("a", 65), "listed assistant", "node /srv/app.js", "a@b"}},
		// At most 64 characters, each a letter, a digit, a dot, a dash, an
		// underscore, an at sign or a slash.
		{"found[3].entryName", thing(sweepSampleRemoteToolServer, "entryName"),
			[]any{"a", "A.b-c_d@e/f9", strings.Repeat("n", 64)},
			[]any{"", strings.Repeat("n", 65), "my files", "files:prod", "files\tprod", "fichiers-é", "files?x=1", "a,b", "a\\b", 3}},
		{"found[3].place", thing(sweepSampleRemoteToolServer, "place"), []any{"p", strings.Repeat("p", 64)},
			[]any{"", strings.Repeat("p", 65), "client config", "/etc/tool/servers.json"}},
		{"found[3].remoteHostDigest", thing(sweepSampleRemoteToolServer, "remoteHostDigest"), []any{digest(64)},
			[]any{digest(63), digest(65), "", "sha256:9a41c07e", "tickets.example.test:443", "sha256:" + strings.Repeat("A", 64), "sha1:" + strings.Repeat("a", 64)}},
		{"found[1].publicKeyDigest", thing(sweepSampleIdentity, "publicKeyDigest"), []any{digest(64)},
			[]any{digest(63), digest(65), "", strings.Repeat("a", 64)}},
		{"found[5].folderDigest", thing(sweepSampleConfigFile, "folderDigest"), []any{digest(64)},
			[]any{digest(63), digest(65), "", "work/agent"}},
		{"found[1].agentId", thing(sweepSampleIdentity, "agentId"), []any{"a", strings.Repeat("a", 64)},
			[]any{"", strings.Repeat("a", 65), "agent one", 12}},
		{"found[1].serverHost", thing(sweepSampleIdentity, "serverHost"),
			[]any{"localhost", "localhost:8080", "aim.example.test:443", strings.Repeat("a", 253) + ":65535"},
			[]any{"", strings.Repeat("a", 260), "https://aim.example.test", "aim.example.test/api/v1", "alice@aim.example.test", "aim.example.test:port"}},
		{"found[2].package.ecosystem", pkg(sweepSampleToolServer, "ecosystem"), []any{"e", strings.Repeat("e", 64)},
			[]any{"", strings.Repeat("e", 65), "eco system"}},
		{"found[2].package.name", pkg(sweepSampleToolServer, "name"), []any{"n", "@scope/name", strings.Repeat("n", 214)},
			[]any{"", strings.Repeat("n", 215), "name --flag", "name@1.0.0 --key=abc"}},
		{"found[6].package.version", pkg(sweepSampleFramework, "version"), []any{"1", strings.Repeat("1", 64)},
			[]any{"", strings.Repeat("1", 65), "1.0 || 2.0"}},
	}
	for _, tc := range cases {
		for _, value := range tc.held {
			requireSweepHeld(t, sweepBytes(t, func(s map[string]any) { tc.set(s, value) }),
				fmt.Sprintf("%s = %#v", tc.field, value))
		}
		for _, value := range tc.refused {
			_, refusal := CheckSweep(sweepBytes(t, func(s map[string]any) { tc.set(s, value) }))
			if assert.NotNil(t, refusal, "%s = %#v is refused", tc.field, value) {
				assert.Equal(t, tc.field, refusal.Field, "%s = %#v is refused by field (%s)", tc.field, value, refusal.Reason)
			}
		}
	}

	// A text over its bound is refused as too long, whatever it holds.
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { s["machineLabel"] = strings.Repeat("a", 65) }),
		"machineLabel", "longer than 64 characters", "a label of 65")
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) {
		sweepSampleThing(s, sweepSampleRemoteToolServer)["entryName"] = strings.Repeat("n", 65)
	}), "found[3].entryName", "longer than 64 characters", "an entry name of 65")

	// 200 found things are held and 201 are not.
	things := func(n int) func(s map[string]any) {
		return func(s map[string]any) {
			found := make([]any, 0, n)
			for i := 0; i < n; i++ {
				found = append(found, map[string]any{"kind": "agent-program", "knownName": "listed-assistant", "place": "process-table", "processCount": 1})
			}
			s["found"] = found
			s["scope"] = "home"
		}
	}
	held := requireSweepHeld(t, sweepBytes(t, things(MaxSweepFound)), "200 things")
	assert.Len(t, held.Found, 200)
	requireSweepRefused(t, sweepBytes(t, things(MaxSweepFound+1)), "found", "more than 200", "201 things")
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { s["found"] = map[string]any{} }), "found", "not a list", "found as an object")
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { s["found"] = []any{"agent-program"} }), "found[0]", "not an object", "a thing as a text")

	// A payload of 64 KB is held and one byte more is not.
	payload := sweepBytes(t, nil)
	atEdge := append(append([]byte{}, payload...), []byte(strings.Repeat(" ", MaxSweepPayloadBytes-len(payload)))...)
	require.Len(t, atEdge, 64*1024)
	requireSweepHeld(t, atEdge, "a payload of 64 KB")
	requireSweepRefused(t, append(atEdge, ' '), SweepWhole, "larger than 65536 bytes", "a payload of 64 KB and one byte")
}

func TestCheckSweep_HoldsACountTogetherWithWhatItCounts(t *testing.T) {
	leftOut := func(count any) func(s map[string]any) {
		return func(s map[string]any) {
			delete(sweepSampleThing(s, sweepSampleRemoteToolServer), "entryName")
			if count == nil {
				delete(s["skipped"].(map[string]any), "entryName")
				return
			}
			s["skipped"].(map[string]any)["entryName"] = count
		}
	}
	// An entry name that was left out is counted.
	sweep := requireSweepHeld(t, sweepBytes(t, leftOut(1)), "one entry name left out and counted")
	assert.Equal(t, 1, sweep.Skipped.EntryName)
	assert.Empty(t, sweep.Found[sweepSampleRemoteToolServer].EntryName)
	requireSweepRefused(t, sweepBytes(t, leftOut(0)), "skipped.entryName", "1 tool servers carry no entry name", "left out, counted as 0")
	requireSweepRefused(t, sweepBytes(t, leftOut(nil)), "skipped.entryName", "1 tool servers carry no entry name", "left out, no count")
	requireSweepRefused(t, sweepBytes(t, leftOut(2)), "skipped.entryName", "counts 2", "left out once, counted twice")
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { s["skipped"].(map[string]any)["entryName"] = 1 }),
		"skipped.entryName", "counts 1", "counted, none left out")
	// With none left out the count may be absent: it reads as none.
	requireSweepHeld(t, sweepBytes(t, func(s map[string]any) { delete(s["skipped"].(map[string]any), "entryName") }), "no count, none left out")

	// A sweep that a bound stopped is marked partial.
	for _, reason := range []string{"timeLimit", "overCount"} {
		reason := reason
		stopped := func(partial bool) func(s map[string]any) {
			return func(s map[string]any) { s["skipped"].(map[string]any)[reason] = 3; s["partial"] = partial }
		}
		requireSweepHeld(t, sweepBytes(t, stopped(true)), reason+" with partial")
		requireSweepRefused(t, sweepBytes(t, stopped(false)), "partial", "skipped."+reason, reason+" without partial")
	}

	// A folder digest is for a thing found in a start folder.
	requireSweepRefused(t, sweepBytes(t, func(s map[string]any) { s["scope"] = "home" }),
		"found[1].folderDigest", "start folder", "a folder digest in a sweep that read no start folder")
}

// The schema file and the types say the same thing. The form the check
// holds is written out here from the check's own lists and bounds, and the
// file must equal it; the fields of each type must be the fields of each
// list. A field added to the file, to a type or to the check alone fails.
func TestSweepSchemaFileAndTypesSayTheSameThing(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "sweep.schema.json"))
	require.NoError(t, err, "the schema file is there")
	var file map[string]any
	require.NoError(t, json.Unmarshal(raw, &file), "the schema file is JSON")
	assert.Equal(t, "https://json-schema.org/draft/2020-12/schema", file["$schema"])
	assert.Equal(t, "https://opena2a.org/contracts/sweep.schema.json", file["$id"])

	said := sweepSchemaWithoutWords(file).(map[string]any)
	expected := sweepSchemaFromTheCheck(t)
	if !assert.Equal(t, expected, said, "the schema file says what the check holds") {
		want, _ := json.MarshalIndent(expected, "", "  ")
		t.Logf("the form the check holds:\n%s", want)
	}

	// The types carry the fields of the form and no other.
	typeFields := func(of any) (all, required []string) {
		typ := reflect.TypeOf(of)
		for i := 0; i < typ.NumField(); i++ {
			name, options, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			require.NotEmpty(t, name, "%s.%s has a field name", typ.Name(), typ.Field(i).Name)
			all = append(all, name)
			if options != "omitempty" {
				required = append(required, name)
			}
		}
		return all, required
	}
	all, required := typeFields(Sweep{})
	assert.Equal(t, sweepFields, all, "Sweep")
	assert.Equal(t, sweepRequiredFields, required, "Sweep, the fields that must be there")
	all, required = typeFields(SweepSkipped{})
	assert.Equal(t, sweepSkippedFields, all, "SweepSkipped")
	assert.Equal(t, sweepSkippedRequiredFields, required, "SweepSkipped, the fields that must be there")
	all, required = typeFields(SweepPackage{})
	assert.Equal(t, sweepPackageFields, all, "SweepPackage")
	assert.Equal(t, sweepPackageRequiredFields, required, "SweepPackage, the fields that must be there")
	all, required = typeFields(SweepFinding{})
	assert.Equal(t, sweepFindingRequiredFields, required, "SweepFinding, the fields that must be there")
	carried := map[string]bool{}
	require.Len(t, sweepFindingFields, len(SweepKinds), "every kind has its fields")
	for _, kind := range SweepKinds {
		for _, field := range sweepFindingFields[kind] {
			carried[field] = true
			assert.Contains(t, all, field, "kind %s carries a field SweepFinding does not have", kind)
		}
	}
	for _, field := range all {
		assert.True(t, carried[field], "SweepFinding.%s is carried by no kind", field)
	}

	// The sample holds every field, so every field the form names is one
	// the check takes.
	inSample := map[string]bool{}
	for _, leaf := range sweepLeaves(sweepSample()) {
		inSample[leaf.key] = true
	}
	for _, field := range append(append(append([]string{}, sweepSkippedFields...), sweepPackageFields...), all...) {
		if field != "package" {
			assert.True(t, inSample[field], "the sample holds no %s", field)
		}
	}
}

// sweepSchemaWithoutWords drops what a schema says to its reader and not to
// a validator.
func sweepSchemaWithoutWords(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, each := range v {
			switch key {
			case "$schema", "$id", "title", "description", "$comment":
				continue
			}
			out[key] = sweepSchemaWithoutWords(each)
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for _, each := range v {
			out = append(out, sweepSchemaWithoutWords(each))
		}
		return out
	}
	return value
}

// sweepSchemaFromTheCheck writes the form as a schema from the lists and the
// bounds the check itself uses.
func sweepSchemaFromTheCheck(t *testing.T) map[string]any {
	list := func(words []string) []any {
		out := make([]any, 0, len(words))
		for _, word := range words {
			out = append(out, word)
		}
		return out
	}
	text := func(rule sweepTextRule) map[string]any {
		schema := map[string]any{"type": "string", "maxLength": float64(rule.max)}
		if rule.min > 0 {
			schema["minLength"] = float64(rule.min)
		}
		if rule.pattern != "" {
			schema["pattern"] = rule.pattern
		}
		return schema
	}
	count := func() map[string]any { return map[string]any{"type": "integer", "minimum": float64(0)} }
	object := func(required []string, properties map[string]any) map[string]any {
		return map[string]any{
			"type": "object", "additionalProperties": false,
			"required": list(required), "properties": properties,
		}
	}
	startedAt := text(sweepRuleStartedAt)
	startedAt["format"] = "date-time"

	defs := map[string]any{
		"knownName":    text(sweepRuleListWord),
		"entryName":    text(sweepRuleEntryName),
		"place":        text(sweepRuleListWord),
		"folderDigest": text(sweepRuleDigest),
		"package": object(sweepPackageRequiredFields, map[string]any{
			"ecosystem": text(sweepRuleListWord),
			"name":      text(sweepRulePackageName),
			"version":   text(sweepRuleVersion),
		}),
		"remoteHostDigest": text(sweepRuleDigest),
		"transport":        map[string]any{"enum": list(sweepWords(SweepTransports))},
		"agentId":          text(sweepRuleListWord),
		"publicKeyDigest":  text(sweepRuleDigest),
		"serverHost":       text(sweepRuleServerHost),
		"processCount": map[string]any{
			"type": "integer", "minimum": float64(MinSweepProcessCount), "maximum": float64(MaxSweepProcessCount),
		},
	}

	kinds := make([]any, 0, len(SweepKinds))
	for _, kind := range SweepKinds {
		properties := map[string]any{}
		for _, field := range sweepFindingFields[kind] {
			if field == "kind" {
				properties[field] = map[string]any{"const": string(kind)}
				continue
			}
			require.Contains(t, defs, field, "kind %s carries a field with no rule", kind)
			properties[field] = map[string]any{"$ref": "#/$defs/" + field}
		}
		kinds = append(kinds, object(sweepFindingRequiredFields, properties))
	}

	skipped := map[string]any{}
	for _, field := range sweepSkippedFields {
		skipped[field] = count()
	}

	form := object(sweepRequiredFields, map[string]any{
		"schema":       map[string]any{"const": float64(SweepSchemaVersion)},
		"sweepId":      text(sweepRuleRandomID),
		"machineId":    text(sweepRuleRandomID),
		"machineLabel": text(sweepRuleMachineLabel),
		"systemFamily": map[string]any{"enum": list(sweepWords(SweepSystemFamilies))},
		"toolVersion":  text(sweepRuleVersion),
		"listVersion":  map[string]any{"type": "integer", "minimum": float64(1)},
		"startedAt":    startedAt,
		"tookMs":       map[string]any{"type": "integer", "minimum": float64(0), "maximum": float64(MaxSweepTookMs)},
		"scope":        map[string]any{"enum": list(sweepWords(SweepScopes))},
		"partial":      map[string]any{"type": "boolean"},
		"skipped":      object(sweepSkippedRequiredFields, skipped),
		"found": map[string]any{
			"type": "array", "maxItems": float64(MaxSweepFound),
			"items": map[string]any{"oneOf": kinds},
		},
	})
	form["$defs"] = defs

	properties := form["properties"].(map[string]any)
	require.Len(t, properties, len(sweepFields), "every field of the form has its rule")
	for _, field := range sweepFields {
		require.Contains(t, properties, field)
	}
	return form
}

// sweepBytesAllocated says how many bytes one check of a payload allocates.
// It is the least of a few runs, so that what another part of the test
// program allocated in the meantime is not counted.
func sweepBytesAllocated(payload []byte) uint64 {
	least := ^uint64(0)
	for run := 0; run < 3; run++ {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		CheckSweep(payload)
		runtime.ReadMemStats(&after)
		if allocated := after.TotalAlloc - before.TotalAlloc; allocated < least {
			least = allocated
		}
	}
	return least
}

// What one check may allocate: a fixed number of bytes for each byte of the
// payload, and a small sum beside. So the cost of a check grows with the size
// of the payload and with nothing else, and the largest payload costs a few
// megabytes however it is written. The cost is measured on payloads that are
// refused before any text of theirs is tested, so that it is the cost of the
// reading and is the same on every run.
const (
	sweepTestBytesPerPayloadByte = 256
	sweepTestBytesBeside         = 64 * 1024
)

func requireSweepCostHeldBySize(t *testing.T, payload []byte, msg string) {
	t.Helper()
	bound := uint64(sweepTestBytesBeside + sweepTestBytesPerPayloadByte*len(payload))
	if allocated := sweepBytesAllocated(payload); allocated > bound {
		require.FailNow(t, "the check cost more than the size of the payload allows",
			"%s: %d bytes allocated for a payload of %d bytes, and the bound is %d", msg, allocated, len(payload), bound)
	}
}

// sweepNested is a value nested depth deep: lists, or objects of one field.
func sweepNested(depth int, asObjects bool) any {
	var value any = 0
	for i := 0; i < depth; i++ {
		if asObjects {
			value = map[string]any{"a": value}
		} else {
			value = []any{value}
		}
	}
	return value
}

// A payload nested deeper than the form is refused, and refusing it costs no
// more than its size allows: the check does not go deeper than the form does
// and builds no name of a field until it refuses one. The depths rise, and
// the first one that costs too much ends the test, so a check whose cost
// grows with the depth is caught long before the largest payload is tried.
func TestCheckSweep_RefusesADeeplyNestedPayloadAtACostHeldByItsSize(t *testing.T) {
	const field = `{"a":`
	for _, depth := range []int{sweepFormDepth + 1, 64, 1024, 8192, MaxSweepPayloadBytes / 2, MaxSweepPayloadBytes} {
		// Lists that are opened and never closed.
		open := []byte(strings.Repeat("[", depth))
		requireSweepCostHeldBySize(t, open, fmt.Sprintf("%d lists opened", depth))
		requireSweepRefused(t, open, SweepWhole, "not valid JSON", fmt.Sprintf("%d lists opened", depth))

		// Lists that are closed again: valid JSON, and no sweep.
		if 2*depth <= MaxSweepPayloadBytes {
			closed := []byte(strings.Repeat("[", depth) + strings.Repeat("]", depth))
			requireSweepCostHeldBySize(t, closed, fmt.Sprintf("%d lists", depth))
			requireSweepRefused(t, closed, SweepWhole, "not an object", fmt.Sprintf("%d lists", depth))
		}

		// Objects of one field, opened and never closed, then closed again.
		if depth*len(field) <= MaxSweepPayloadBytes {
			open := []byte(strings.Repeat(field, depth))
			requireSweepCostHeldBySize(t, open, fmt.Sprintf("%d objects opened", depth))
			requireSweepRefused(t, open, SweepWhole, "not valid JSON", fmt.Sprintf("%d objects opened", depth))
		}
		if depth*(len(field)+1) < MaxSweepPayloadBytes {
			closed := []byte(strings.Repeat(field, depth) + "0" + strings.Repeat("}", depth))
			requireSweepCostHeldBySize(t, closed, fmt.Sprintf("%d objects", depth))
			requireSweepRefused(t, closed, "a", "not a field of the form", fmt.Sprintf("%d objects", depth))
		}
	}

	// The largest payload there is, all of it one opening after another.
	largest := []byte(strings.Repeat("[", MaxSweepPayloadBytes))
	require.Len(t, largest, MaxSweepPayloadBytes)
	requireSweepCostHeldBySize(t, largest, "the largest payload of lists opened")

	// The same at the deepest place of the form, where a found thing's
	// package holds its name: opened and never closed, and closed again.
	const deepestPlace = `{"found":[{"package":{"name":`
	room := MaxSweepPayloadBytes - len(deepestPlace) - len(`}}]}`)
	for _, depth := range []int{1, 64, 1024, 8192, room / 2} {
		open := []byte(deepestPlace + strings.Repeat("[", depth))
		requireSweepCostHeldBySize(t, open, fmt.Sprintf("%d lists opened at the deepest place", depth))
		requireSweepRefused(t, open, SweepWhole, "not valid JSON", fmt.Sprintf("%d lists opened at the deepest place", depth))

		closed := []byte(deepestPlace + strings.Repeat("[", depth) + strings.Repeat("]", depth) + `}}]}`)
		require.LessOrEqual(t, len(closed), MaxSweepPayloadBytes)
		requireSweepCostHeldBySize(t, closed, fmt.Sprintf("%d lists at the deepest place", depth))
		requireSweepRefused(t, closed, "schema", "missing", fmt.Sprintf("%d lists at the deepest place", depth))
	}

	// A long name of a field above many values: the name is not written
	// again for each of them.
	longName := strings.Repeat("k", MaxSweepPayloadBytes/2)
	many := strings.Repeat("0,", MaxSweepPayloadBytes/4-8) + "0"
	for name, payload := range map[string]string{
		"a long name above many values":          `{"` + longName + `":[` + many + `]}`,
		"a long name above many values, deep in": `{"found":[{"package":{"` + longName + `":[` + many[:len(many)-64] + `]}}]}`,
	} {
		require.LessOrEqual(t, len(payload), MaxSweepPayloadBytes, name)
		requireSweepCostHeldBySize(t, []byte(payload), name)
		_, refusal := CheckSweep([]byte(payload))
		require.NotNil(t, refusal, name)
	}
}

// A value nested deeper than the form goes is refused by the name of the
// field that holds it, for the same reason as any other value the field does
// not hold, at every place of the form and at every depth.
func TestCheckSweep_RefusesAValueNestedDeeperThanTheFormByField(t *testing.T) {
	pkg := func(s map[string]any) map[string]any {
		return sweepSampleThing(s, sweepSampleToolServer)["package"].(map[string]any)
	}
	cases := []struct {
		field  string
		reason string
		put    func(s map[string]any, deep any)
	}{
		{"machineLabel", "not a text", func(s map[string]any, deep any) { s["machineLabel"] = deep }},
		{"skipped.tooLarge", "not a whole number", func(s map[string]any, deep any) { s["skipped"].(map[string]any)["tooLarge"] = deep }},
		{"found[0]", "not an object", func(s map[string]any, deep any) { s["found"] = []any{[]any{deep}} }},
		{"found[0].processCount", "not a whole number", func(s map[string]any, deep any) {
			sweepSampleThing(s, sweepSampleProgram)["processCount"] = deep
		}},
		{"found[2].transport", "not a text", func(s map[string]any, deep any) {
			sweepSampleThing(s, sweepSampleToolServer)["transport"] = deep
		}},
		// The fields at the deepest place of the form.
		{"found[2].package.ecosystem", "not a text", func(s map[string]any, deep any) { pkg(s)["ecosystem"] = deep }},
		{"found[2].package.name", "not a text", func(s map[string]any, deep any) { pkg(s)["name"] = deep }},
		{"found[2].package.version", "not a text", func(s map[string]any, deep any) { pkg(s)["version"] = deep }},
		// A field outside the form is refused as one, whatever it holds.
		{"found[2].package.arguments", "not a field of the form", func(s map[string]any, deep any) { pkg(s)["arguments"] = deep }},
		{"hostName", "not a field of the form", func(s map[string]any, deep any) { s["hostName"] = deep }},
	}
	for _, tc := range cases {
		for _, depth := range []int{1, 2, sweepFormDepth, sweepFormDepth + 1, 1000} {
			for _, asObjects := range []bool{false, true} {
				payload := sweepBytes(t, func(s map[string]any) { tc.put(s, sweepNested(depth, asObjects)) })
				msg := fmt.Sprintf("%s nested %d deep (objects: %v)", tc.field, depth, asObjects)
				requireSweepRefused(t, payload, tc.field, tc.reason, msg)
			}
		}
	}

	// What is passed over is still read as JSON: a fault inside it refuses
	// the payload as a whole.
	sample := string(sweepBytes(t, nil))
	const name = `"name":"@acme/example-files-server"`
	require.Contains(t, sample, name)
	for _, fault := range []string{`{"a":]}`, `[1,}`, `{"a" 1}`, `[[[[[[1]]]]]`, `{1:2}`} {
		payload := strings.Replace(sample, name, `"name":`+fault, 1)
		requireSweepRefused(t, []byte(payload), SweepWhole, "not valid JSON", "a package name of "+fault)
	}
}

// The depth the check reads to is the depth of the form: the sample, which
// holds every field of the form, nests that deep and no deeper.
func TestSweepFormDepthIsTheDepthOfTheForm(t *testing.T) {
	var depthOf func(value any) int
	depthOf = func(value any) int {
		deepest := 0
		switch inner := value.(type) {
		case map[string]any:
			for _, each := range inner {
				deepest = max(deepest, depthOf(each))
			}
		case []any:
			for _, each := range inner {
				deepest = max(deepest, depthOf(each))
			}
		default:
			return 0
		}
		return deepest + 1
	}
	assert.Equal(t, sweepFormDepth, depthOf(sweepSample()), "the sample nests as deep as the check reads")
}

// The check reads nothing but its argument: the file that holds it reaches
// for no clock, no network, no file and no store.
func TestSweepCheckReadsNothingButItsArgument(t *testing.T) {
	source, err := os.ReadFile("sweep.go")
	require.NoError(t, err)
	parsed, err := parser.ParseFile(token.NewFileSet(), "sweep.go", source, parser.ImportsOnly)
	require.NoError(t, err)
	allowed := map[string]bool{
		`"bytes"`: true, `"encoding/json"`: true, `"fmt"`: true, `"io"`: true, `"regexp"`: true,
		`"strconv"`: true, `"strings"`: true, `"time"`: true, `"unicode/utf8"`: true,
	}
	for _, imported := range parsed.Imports {
		assert.True(t, allowed[imported.Path.Value], "sweep.go imports %s", imported.Path.Value)
	}
	for _, call := range []string{"time.Now", "time.Since", "time.Until", "time.After", "time.Sleep", "time.Tick"} {
		assert.NotContains(t, string(source), call+"(", "sweep.go reads the clock")
	}

	// The same bytes get the same answer.
	payload := sweepBytes(t, nil)
	first, _ := CheckSweep(payload)
	second, _ := CheckSweep(payload)
	assert.Equal(t, first, second)
}
