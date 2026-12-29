package oteldemo

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// The backend sets two sets of names on the fga.authorize span: the earlier
// agent.* names and the gen_ai.agent.* names. The dashboard and the backend
// smoke script in this directory must read both, and the README must say who
// sets which. These tests read the three files as text; they start no
// container.

// genAIAgentNames is every gen_ai.agent.* name SetGenAIAgentAttributes can
// set, from the constants it sets them by.
var genAIAgentNames = []string{
	telemetry.GenAIAgentID,
	telemetry.GenAIAgentCapability,
	telemetry.GenAIAgentPublicKeyAlgo,
	telemetry.GenAIAgentTrustScore,
	telemetry.GenAIAgentTrustMethod,
	telemetry.GenAIAgentDriftScore,
	telemetry.GenAIAgentDriftMethod,
	telemetry.GenAIAgentScanVerdict,
	telemetry.GenAIAgentScanMethod,
}

// earlierNames is what smoke-backend.sh required before the gen_ai.agent.*
// names: the names fga_engine.go sets on the parent span of a denied request
// for an agent that has a row in agent_security_contexts.
var earlierNames = []string{
	"agent.id",
	"agent.public_key.algorithm",
	"agent.capability",
	"agent.trust_score",
	"agent.drift_score",
	"agent.scan_verdict",
	"agent.active_alerts",
	"fga.outcome",
	"fga.denied_by",
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// requiredSpanAttrs returns the entries of the REQUIRED_SPAN_ATTRS array of
// script, in order.
func requiredSpanAttrs(t *testing.T, script string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?s)\nREQUIRED_SPAN_ATTRS=\(\n(.*?)\n\)\n`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal("smoke-backend.sh has no REQUIRED_SPAN_ATTRS=( ... ) array")
	}
	var names []string
	for _, line := range strings.Split(m[1], "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, err := strconv.Unquote(line)
		if err != nil {
			t.Fatalf("REQUIRED_SPAN_ATTRS entry %q is not one quoted name", line)
		}
		names = append(names, name)
	}
	return names
}

func TestSmokeBackendRequiresBothSetsOfNames(t *testing.T) {
	script := readText(t, "smoke-backend.sh")
	got := requiredSpanAttrs(t, script)
	want := append(append([]string{}, earlierNames...), genAIAgentNames...)

	have := map[string]int{}
	for _, n := range got {
		have[n]++
	}
	for _, n := range want {
		if have[n] != 1 {
			t.Errorf("REQUIRED_SPAN_ATTRS holds %q %d time(s), want once", n, have[n])
		}
		delete(have, n)
	}
	for n := range have {
		// The run seeds every signal; a name outside the two lists is one the
		// backend is not known here to set.
		t.Errorf("REQUIRED_SPAN_ATTRS requires %q, which is in neither list of this test", n)
	}

	// The counts the script prints come from the list, so they stay true when
	// the list changes.
	for _, msg := range []string{
		`missing ${#MISSING[@]} of ${#REQUIRED_SPAN_ATTRS[@]} required attrs`,
		`all ${#REQUIRED_SPAN_ATTRS[@]} required span attrs present`,
	} {
		if !strings.Contains(script, msg) {
			t.Errorf("smoke-backend.sh should print its count from the list: %q not found", msg)
		}
	}
	// The counts written in comments are checked against the lists.
	for _, c := range []string{
		strconv.Itoa(len(earlierNames)) + " earlier agent.* / fga.* names, " + strconv.Itoa(len(genAIAgentNames)) + " gen_ai.agent.* names",
		"so all " + strconv.Itoa(len(genAIAgentNames)) + " are required",
	} {
		if !strings.Contains(script, c) {
			t.Errorf("smoke-backend.sh comment should say %q", c)
		}
	}

	// gen_ai.agent.id is held to its value, the AIP identifier of the agent
	// the run created, built with the prefix BuildAgentDID uses.
	if want := `AGENT_DID="` + domain.AgentDIDPrefix + `${AGENT_ID}"`; !strings.Contains(script, want) {
		t.Errorf("smoke-backend.sh should build the expected gen_ai.agent.id as %s", want)
	}
}

type dashboard struct {
	Panels []struct {
		ID          int    `json:"id"`
		Type        string `json:"type"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Targets     []struct {
			Query string `json:"query"`
			Expr  string `json:"expr"`
		} `json:"targets"`
	} `json:"panels"`
	Templating struct {
		List []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"list"`
	} `json:"templating"`
}

func TestFGATracesDashboardFindsAnAgentByEitherKey(t *testing.T) {
	var d dashboard
	if err := json.Unmarshal([]byte(readText(t, "grafana/dashboards/fga-traces.json")), &d); err != nil {
		t.Fatalf("fga-traces.json is not valid JSON: %v", err)
	}
	textbox := false
	for _, v := range d.Templating.List {
		if v.Name == "agent_id" && v.Type == "textbox" {
			textbox = true
		}
	}
	if !textbox {
		t.Fatal("the dashboard has no agent_id textbox variable")
	}
	if len(d.Panels) != 3 {
		t.Fatalf("want 3 panels, got %d", len(d.Panels))
	}

	found := 0
	for _, p := range d.Panels {
		if len(p.Targets) != 1 {
			t.Fatalf("panel %q: want 1 target, got %d", p.Title, len(p.Targets))
		}
		q := p.Targets[0].Query
		if !strings.Contains(q, "$agent_id") {
			continue
		}
		found++
		// One typed value, matched as written against each key, either one
		// enough.
		const want = `{name="fga.authorize" && (.gen_ai.agent.id="$agent_id" || .agent.id="$agent_id")}`
		if q != want {
			t.Errorf("panel %q query\n got %s\nwant %s", p.Title, q, want)
		}
		// smoke-backend.sh step 7c finds the panel by this.
		if !strings.Contains(p.Title, telemetry.GenAIAgentID) || !strings.Contains(p.Title, "agent.id") {
			t.Errorf("panel title %q should name both keys", p.Title)
		}
		// The two keys hold different forms; the panel says which.
		for _, s := range []string{telemetry.GenAIAgentID, domain.AgentDIDPrefix, "agent.id holds the bare UUID"} {
			if !strings.Contains(p.Description, s) {
				t.Errorf("panel description should say %q; got %q", s, p.Description)
			}
		}
	}
	if found != 1 {
		t.Errorf("want 1 panel filtered by $agent_id, got %d", found)
	}

	// The panels this change left alone.
	if q := d.Panels[0].Targets[0].Query; q != `{name="fga.authorize"}` {
		t.Errorf("panel %q query changed: %s", d.Panels[0].Title, q)
	}
	if e := d.Panels[2].Targets[0].Expr; e != `sum by (fga_outcome) (rate(fga_decisions_total[1m]))` {
		t.Errorf("panel %q expr changed: %s", d.Panels[2].Title, e)
	}
}

func TestReadmeSaysWhoEmitsWhichNames(t *testing.T) {
	readme := readText(t, "README.md")
	const heading = "\n## Who emits what\n"
	if strings.Count(readme, heading) != 1 {
		t.Fatalf("README.md should have one %q section", strings.TrimSpace(heading))
	}
	section := readme[strings.Index(readme, heading)+len(heading):]
	if i := strings.Index(section, "\n## "); i >= 0 {
		section = section[:i]
	}
	for _, n := range append(append([]string{}, earlierNames...), genAIAgentNames...) {
		if !strings.Contains(section, "`"+n+"`") {
			t.Errorf("README section %q does not name `%s`", strings.TrimSpace(heading), n)
		}
	}
	for _, s := range []string{
		"The AIM backend sets both sets, since platform 2.0.0.",
		"This example sets the `gen_ai.agent.*` set only.",
		"dashboard-migration window",
		domain.AgentDIDPrefix,
	} {
		if !strings.Contains(section, s) {
			t.Errorf("README section %q should say %q", strings.TrimSpace(heading), s)
		}
	}

	// What the README says of the generator is what gen-signal.sh does: every
	// gen_ai.agent.* name, agent.id, and no other earlier agent.* name.
	gen := readText(t, "gen-signal.sh")
	for _, n := range append([]string{"agent.id"}, genAIAgentNames...) {
		if !strings.Contains(gen, `attribute.String("`+n+`"`) && !strings.Contains(gen, `attribute.Float64("`+n+`"`) {
			t.Errorf("gen-signal.sh does not set %q on its span", n)
		}
	}
	for _, n := range earlierNames {
		if n == "agent.id" || !strings.HasPrefix(n, "agent.") {
			continue
		}
		if regexp.MustCompile(`attribute\.\w+\("` + regexp.QuoteMeta(n) + `"`).MatchString(gen) {
			t.Errorf("gen-signal.sh sets the earlier name %q, which the README says it omits", n)
		}
	}
}
