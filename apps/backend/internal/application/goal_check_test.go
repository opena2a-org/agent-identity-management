package application

import (
	"reflect"
	"testing"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/goalsource"
)

// fakeGoalSource is a source of settings held in memory.
type fakeGoalSource struct {
	kinds     []string
	resources []string
	accepts   map[string][]goalsource.Accepted
	patterns  map[string][]goalsource.Pattern
	undecided map[string][]goalsource.Condition
	doors     map[string][]goalsource.Door
	refusals  map[string][]goalsource.Refusal
	named     int
	notRead   []goalsource.Unread
}

func (f fakeGoalSource) Kinds() []string                        { return f.kinds }
func (f fakeGoalSource) Resources() []string                    { return f.resources }
func (f fakeGoalSource) Accepts(r string) []goalsource.Accepted { return f.accepts[r] }
func (f fakeGoalSource) Patterns(r string) []goalsource.Pattern { return f.patterns[r] }
func (f fakeGoalSource) Undecided(r string) []goalsource.Condition {
	return f.undecided[r]
}
func (f fakeGoalSource) OtherDoors(r string) []goalsource.Door  { return f.doors[r] }
func (f fakeGoalSource) Refusals(r string) []goalsource.Refusal { return f.refusals[r] }
func (f fakeGoalSource) SourcesNamed() int                      { return f.named }
func (f fakeGoalSource) NotRead() []goalsource.Unread           { return f.notRead }

func goalOf(triples ...domain.GoalTriple) domain.Goal {
	return domain.Goal{Triples: triples}
}

func use(kind, resource string) domain.GoalTriple {
	return domain.GoalTriple{Kind: kind, Action: "use", Resource: resource}
}

// baseGoalSource accepts invoice-reader on role-a and nothing else.
func baseGoalSource() fakeGoalSource {
	return fakeGoalSource{
		kinds:     []string{"invoice-reader", "payments-writer"},
		resources: []string{"role-a", "role-b"},
		accepts: map[string][]goalsource.Accepted{
			"role-a": {{Kind: "invoice-reader", Where: "role-a rule 1"}},
		},
		patterns:  map[string][]goalsource.Pattern{},
		undecided: map[string][]goalsource.Condition{},
		doors:     map[string][]goalsource.Door{},
		refusals:  map[string][]goalsource.Refusal{},
		named:     2,
	}
}

func findingsOfType(r GoalCheckResult, t GoalFindingType) []GoalFinding {
	var out []GoalFinding
	for _, f := range r.Findings {
		if f.Type == t {
			out = append(out, f)
		}
	}
	return out
}

// Test a: equal sets are a match.
func TestCheckGoal_EqualSetsMatch(t *testing.T) {
	res := CheckGoal(goalOf(use("invoice-reader", "role-a")), baseGoalSource())

	want := []GoalPair{{Kind: "invoice-reader", Resource: "role-a"}}
	if !reflect.DeepEqual(res.Asked, want) {
		t.Errorf("Asked = %v, want %v", res.Asked, want)
	}
	if !reflect.DeepEqual(res.Allowed, want) {
		t.Errorf("Allowed = %v, want %v", res.Allowed, want)
	}
	if len(res.Extra) != 0 || len(res.Missing) != 0 || len(res.Findings) != 0 {
		t.Errorf("want no extra, no missing, no finding; got extra %v, missing %v, findings %v",
			res.Extra, res.Missing, res.Findings)
	}
	if !res.Match() || !res.AllRead() {
		t.Errorf("Match() = %v, AllRead() = %v, want true, true", res.Match(), res.AllRead())
	}
	if res.ExitCode() != GoalExitMatch {
		t.Errorf("ExitCode() = %d, want %d", res.ExitCode(), GoalExitMatch)
	}
}

func TestCheckGoal_KindsHoldTheAnyOtherKindLast(t *testing.T) {
	res := CheckGoal(goalOf(use("invoice-reader", "role-a")), baseGoalSource())

	want := []string{"invoice-reader", "payments-writer", domain.AnyOtherKind}
	if !reflect.DeepEqual(res.Kinds, want) {
		t.Errorf("Kinds = %v, want %v", res.Kinds, want)
	}
	if !reflect.DeepEqual(res.Resources, []string{"role-a", "role-b"}) {
		t.Errorf("Resources = %v", res.Resources)
	}
	if res.SourcesNamed != 2 || res.SourcesRead != 2 || res.ResourcesListed != 2 {
		t.Errorf("sources %d of %d, resources %d; want 2 of 2, 2",
			res.SourcesRead, res.SourcesNamed, res.ResourcesListed)
	}
}

// Test b: one more kind accepted is extra.
func TestCheckGoal_OneMoreKindIsExtra(t *testing.T) {
	src := baseGoalSource()
	src.accepts["role-a"] = append(src.accepts["role-a"],
		goalsource.Accepted{Kind: "payments-writer", Where: "role-a rule 4"})

	res := CheckGoal(goalOf(use("invoice-reader", "role-a")), src)

	wantExtra := []GoalPair{{Kind: "payments-writer", Resource: "role-a"}}
	if !reflect.DeepEqual(res.Extra, wantExtra) {
		t.Fatalf("Extra = %v, want %v", res.Extra, wantExtra)
	}
	got := findingsOfType(res, GoalFindingExtraKind)
	if len(got) != 1 || got[0].Pair != wantExtra[0] || got[0].Where != "role-a rule 4" {
		t.Errorf("extra kind findings = %+v", got)
	}
	if len(res.Asked) != 1 || len(res.Allowed) != 2 || len(res.Missing) != 0 {
		t.Errorf("asked %d, allowed %d, missing %d; want 1, 2, 0",
			len(res.Asked), len(res.Allowed), len(res.Missing))
	}
	if res.ExitCode() != GoalExitExtra {
		t.Errorf("ExitCode() = %d, want %d", res.ExitCode(), GoalExitExtra)
	}
}

// Test c: an open pattern is extra, and the same pattern in the goal matches.
func TestCheckGoal_OpenPattern(t *testing.T) {
	src := baseGoalSource()
	src.kinds = []string{"invoice-reader"}
	src.accepts = map[string][]goalsource.Accepted{}
	src.patterns["role-a"] = []goalsource.Pattern{{Pattern: "invoice-*", Where: "role-a rule 1"}}

	t.Run("the goal names one kind", func(t *testing.T) {
		res := CheckGoal(goalOf(use("invoice-reader", "role-a")), src)

		wantExtra := []GoalPair{{Kind: domain.AnyOtherKind, Resource: "role-a"}}
		if !reflect.DeepEqual(res.Extra, wantExtra) {
			t.Fatalf("Extra = %v, want %v", res.Extra, wantExtra)
		}
		got := findingsOfType(res, GoalFindingExtraPattern)
		if len(got) != 1 || got[0].Pattern != "invoice-*" || got[0].KindsNamed != 1 {
			t.Errorf("extra pattern findings = %+v", got)
		}
		if res.ExitCode() != GoalExitExtra {
			t.Errorf("ExitCode() = %d, want %d", res.ExitCode(), GoalExitExtra)
		}
	})

	t.Run("the goal states the same pattern", func(t *testing.T) {
		res := CheckGoal(goalOf(use("invoice-*", "role-a")), src)

		if !res.Match() || res.ExitCode() != GoalExitMatch {
			t.Fatalf("want a match; extra %v, missing %v, findings %+v", res.Extra, res.Missing, res.Findings)
		}
		want := []GoalPair{
			{Kind: "invoice-reader", Resource: "role-a"},
			{Kind: domain.AnyOtherKind, Resource: "role-a"},
		}
		if !reflect.DeepEqual(res.Asked, want) || !reflect.DeepEqual(res.Allowed, want) {
			t.Errorf("Asked = %v, Allowed = %v, want both %v", res.Asked, res.Allowed, want)
		}
	})

	t.Run("the goal states another pattern", func(t *testing.T) {
		res := CheckGoal(goalOf(use("invoice-reader-*", "role-a"), use("invoice-reader", "role-a")), src)

		pair := GoalPair{Kind: domain.AnyOtherKind, Resource: "role-a"}
		if !reflect.DeepEqual(res.Extra, []GoalPair{pair}) || !reflect.DeepEqual(res.Missing, []GoalPair{pair}) {
			t.Errorf("Extra = %v, Missing = %v, want both [%v]", res.Extra, res.Missing, pair)
		}
	})

	t.Run("a pattern also reaches a kind that exists", func(t *testing.T) {
		wide := baseGoalSource()
		wide.patterns["role-a"] = []goalsource.Pattern{{Pattern: "*", Where: "role-a rule 9"}}

		res := CheckGoal(goalOf(use("invoice-reader", "role-a")), wide)

		want := []GoalPair{
			{Kind: "payments-writer", Resource: "role-a"},
			{Kind: domain.AnyOtherKind, Resource: "role-a"},
		}
		if !reflect.DeepEqual(res.Extra, want) {
			t.Errorf("Extra = %v, want %v", res.Extra, want)
		}
		got := findingsOfType(res, GoalFindingExtraKind)
		if len(got) != 1 || got[0].Where != "pattern *, role-a rule 9" {
			t.Errorf("extra kind findings = %+v", got)
		}
	})
}

// Test d: a condition that cannot be decided counts as extra and is named.
func TestCheckGoal_UnknownConditionIsExtra(t *testing.T) {
	t.Run("on a kind nobody asked for", func(t *testing.T) {
		src := baseGoalSource()
		src.undecided["role-a"] = []goalsource.Condition{{Text: "source-network", Kind: "payments-writer"}}

		res := CheckGoal(goalOf(use("invoice-reader", "role-a")), src)

		pair := GoalPair{Kind: "payments-writer", Resource: "role-a"}
		if !reflect.DeepEqual(res.Extra, []GoalPair{pair}) || !reflect.DeepEqual(res.Undecided, []GoalPair{pair}) {
			t.Fatalf("Extra = %v, Undecided = %v, want both [%v]", res.Extra, res.Undecided, pair)
		}
		got := findingsOfType(res, GoalFindingUndecided)
		if len(got) != 1 || got[0].Condition != "source-network" {
			t.Errorf("undecided findings = %+v", got)
		}
		if len(findingsOfType(res, GoalFindingExtraKind)) != 0 {
			t.Errorf("an undecided pair must not also be reported as a decided extra: %+v", res.Findings)
		}
		if res.ExitCode() != GoalExitExtra {
			t.Errorf("ExitCode() = %d, want %d", res.ExitCode(), GoalExitExtra)
		}
	})

	t.Run("on the asked kind", func(t *testing.T) {
		src := baseGoalSource()
		src.accepts = map[string][]goalsource.Accepted{}
		src.undecided["role-a"] = []goalsource.Condition{{Text: "time-of-day", Kind: "invoice-reader"}}

		res := CheckGoal(goalOf(use("invoice-reader", "role-a")), src)

		pair := GoalPair{Kind: "invoice-reader", Resource: "role-a"}
		if !reflect.DeepEqual(res.Extra, []GoalPair{pair}) || len(res.Missing) != 0 {
			t.Errorf("Extra = %v, Missing = %v; want [%v] and none", res.Extra, res.Missing, pair)
		}
		if res.Match() {
			t.Error("a pair that cannot be decided must not match")
		}
	})

	t.Run("on no kind", func(t *testing.T) {
		src := baseGoalSource()
		src.undecided["role-b"] = []goalsource.Condition{{Text: "tag-equals"}}

		res := CheckGoal(goalOf(use("invoice-reader", "role-a")), src)

		pair := GoalPair{Kind: domain.AnyOtherKind, Resource: "role-b"}
		if !reflect.DeepEqual(res.Extra, []GoalPair{pair}) {
			t.Errorf("Extra = %v, want [%v]", res.Extra, pair)
		}
	})

	t.Run("a kind accepted with no condition elsewhere is decided", func(t *testing.T) {
		src := baseGoalSource()
		src.undecided["role-a"] = []goalsource.Condition{{Text: "time-of-day", Kind: "invoice-reader"}}

		res := CheckGoal(goalOf(use("invoice-reader", "role-a")), src)

		if !res.Match() {
			t.Errorf("want a match; extra %v, findings %+v", res.Extra, res.Findings)
		}
	})
}

// Test e: a source that was not read is said, and changes the exit code.
func TestCheckGoal_NotReadIsKept(t *testing.T) {
	src := baseGoalSource()
	src.named = 3
	src.notRead = []goalsource.Unread{{Source: "roles of team b", Reason: "file not found"}}

	res := CheckGoal(goalOf(use("invoice-reader", "role-a")), src)

	if !res.Match() || res.AllRead() {
		t.Errorf("Match() = %v, AllRead() = %v, want true, false", res.Match(), res.AllRead())
	}
	if res.SourcesNamed != 3 || res.SourcesRead != 2 {
		t.Errorf("read %d of %d, want 2 of 3", res.SourcesRead, res.SourcesNamed)
	}
	if !reflect.DeepEqual(res.NotRead, src.notRead) {
		t.Errorf("NotRead = %v", res.NotRead)
	}
	if res.ExitCode() != GoalExitNotRead {
		t.Errorf("ExitCode() = %d, want %d", res.ExitCode(), GoalExitNotRead)
	}

	// An extra pair wins over a source that was not read.
	src.accepts["role-b"] = []goalsource.Accepted{{Kind: "payments-writer"}}
	if got := CheckGoal(goalOf(use("invoice-reader", "role-a")), src).ExitCode(); got != GoalExitExtra {
		t.Errorf("ExitCode() with an extra pair = %d, want %d", got, GoalExitExtra)
	}
}

// Test f: an asked pair that is not allowed is missing.
func TestCheckGoal_AskedAndNotAllowedIsMissing(t *testing.T) {
	src := baseGoalSource()
	src.refusals["role-b"] = []goalsource.Refusal{{Kind: "invoice-reader", Reason: "role-b has no rule for agents"}}
	goal := goalOf(use("invoice-reader", "role-a"), use("invoice-reader", "role-b"), use("report-builder", "role-c"))

	res := CheckGoal(goal, src)

	want := []GoalPair{
		{Kind: "invoice-reader", Resource: "role-b"},
		{Kind: "report-builder", Resource: "role-c"},
	}
	if !reflect.DeepEqual(res.Missing, want) {
		t.Fatalf("Missing = %v, want %v", res.Missing, want)
	}
	got := findingsOfType(res, GoalFindingMissing)
	if len(got) != 2 {
		t.Fatalf("missing findings = %+v", got)
	}
	if got[0].Reason != "role-b has no rule for agents" {
		t.Errorf("reason = %q, want the reason the export gives", got[0].Reason)
	}
	if got[1].Reason != "the export does not list this resource" {
		t.Errorf("reason = %q", got[1].Reason)
	}
	if len(res.Extra) != 0 || res.ExitCode() != GoalExitMissing {
		t.Errorf("Extra = %v, ExitCode() = %d, want none and %d", res.Extra, res.ExitCode(), GoalExitMissing)
	}

	// With no reason in the export, the check says so in its own words.
	src.refusals = map[string][]goalsource.Refusal{}
	plain := findingsOfType(CheckGoal(goalOf(use("invoice-reader", "role-b")), src), GoalFindingMissing)
	if len(plain) != 1 || plain[0].Reason != "the export has no setting that accepts this kind" {
		t.Errorf("missing findings = %+v", plain)
	}
}

// Test g: other doors are listed and do not change the result.
func TestCheckGoal_OtherDoorsDoNotChangeTheResult(t *testing.T) {
	goal := goalOf(use("invoice-reader", "role-a"))
	without := CheckGoal(goal, baseGoalSource())

	src := baseGoalSource()
	src.doors["role-a"] = []goalsource.Door{
		{Name: "dana@example.com", Type: "person"},
		{Name: "nightly-backup", Type: "system"},
	}
	src.doors["role-b"] = []goalsource.Door{{Name: "lee@example.com", Type: "person"}}
	with := CheckGoal(goal, src)

	if len(with.OtherDoors) != 2 || with.OtherDoors[0].Resource != "role-a" || len(with.OtherDoors[0].Doors) != 2 {
		t.Fatalf("OtherDoors = %+v", with.OtherDoors)
	}
	if !with.Match() || with.ExitCode() != GoalExitMatch {
		t.Errorf("other doors changed the result: extra %v, missing %v", with.Extra, with.Missing)
	}
	with.OtherDoors = nil
	if !reflect.DeepEqual(with, without) {
		t.Errorf("apart from the doors the results differ:\n with    %+v\n without %+v", with, without)
	}
}

// Test i, at the level of the sets: each set holds exactly the pairs that a
// plain count over K and R gives.
func TestCheckGoal_SetsEqualACountOverKindsAndResources(t *testing.T) {
	src := baseGoalSource()
	src.kinds = []string{"invoice-reader", "payments-writer", "report-builder"}
	src.resources = []string{"role-a", "role-b", "role-c"}
	src.accepts["role-a"] = append(src.accepts["role-a"], goalsource.Accepted{Kind: "payments-writer"})
	src.accepts["role-b"] = []goalsource.Accepted{{Kind: "report-builder"}}
	src.patterns["role-c"] = []goalsource.Pattern{{Pattern: "report-*"}}
	goal := goalOf(use("invoice-reader", "role-a"), use("invoice-reader", "role-b"), use("report-builder", "role-b"))

	res := CheckGoal(goal, src)

	// Counted by hand from the settings above.
	// Asked:   invoice-reader/role-a, invoice-reader/role-b, report-builder/role-b.
	// Allowed: invoice-reader/role-a, payments-writer/role-a, report-builder/role-b,
	//          report-builder/role-c, any other/role-c.
	// Extra:   payments-writer/role-a, report-builder/role-c, any other/role-c.
	// Missing: invoice-reader/role-b.
	if len(res.Asked) != 3 || len(res.Allowed) != 5 || len(res.Extra) != 3 || len(res.Missing) != 1 {
		t.Fatalf("asked %d, allowed %d, extra %d, missing %d; want 3, 5, 3, 1",
			len(res.Asked), len(res.Allowed), len(res.Extra), len(res.Missing))
	}

	asked, allowed := map[GoalPair]bool{}, map[GoalPair]bool{}
	for _, p := range res.Asked {
		asked[p] = true
	}
	for _, p := range res.Allowed {
		allowed[p] = true
	}
	extra, missing := 0, 0
	for _, k := range res.Kinds {
		for _, r := range res.Resources {
			p := GoalPair{Kind: k, Resource: r}
			if allowed[p] && !asked[p] {
				extra++
			}
			if asked[p] && !allowed[p] {
				missing++
			}
		}
	}
	if extra != len(res.Extra) || missing != len(res.Missing) {
		t.Errorf("counted extra %d and missing %d over K and R; the result holds %d and %d",
			extra, missing, len(res.Extra), len(res.Missing))
	}
	if len(asked) != len(res.Asked) || len(allowed) != len(res.Allowed) {
		t.Error("a set holds the same pair twice")
	}
	if res.ExitCode() != GoalExitExtra {
		t.Errorf("ExitCode() = %d, want %d", res.ExitCode(), GoalExitExtra)
	}
}
