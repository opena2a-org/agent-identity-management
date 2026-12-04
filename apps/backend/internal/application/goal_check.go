package application

import (
	"sort"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/goalsource"
)

// The goal check compares what was asked with what is allowed.
//
// K is every agent kind the export names, every kind the goal names, and one
// made-up kind, "any other", that no rule defines. R is every resource the
// export lists and every resource the goal names.
//
// For a kind with a name, asked is true when the goal holds the pair, by name
// or by a pattern that matches the name. Allowed is true when a setting of the
// resource accepts the kind, by name or by a pattern that matches the name.
//
// The "any other" kind stands for the kinds that do not exist yet. Only a
// pattern can reach it, and two different patterns reach different kinds. So
// for this kind, asked and allowed are compared pattern by pattern: the pair
// is extra when the export has a pattern the goal did not state, and missing
// when the goal states a pattern the export does not have.
//
// A condition that could not be decided never equals what was asked. Its pair
// counts as allowed and as extra, asked or not.

// Exit codes of a goal check.
const (
	GoalExitMatch   = 0
	GoalExitExtra   = 2
	GoalExitNotRead = 3
	GoalExitMissing = 4
)

// GoalPair is one agent kind and one resource.
type GoalPair struct {
	Kind     string
	Resource string
}

// GoalFindingType says which line of the report a finding becomes.
type GoalFindingType string

const (
	// GoalFindingExtraKind is a kind that can use a resource and was not asked.
	GoalFindingExtraKind GoalFindingType = "extra_kind"
	// GoalFindingExtraPattern is a pattern the goal did not state.
	GoalFindingExtraPattern GoalFindingType = "extra_pattern"
	// GoalFindingUndecided is a condition that could not be decided.
	GoalFindingUndecided GoalFindingType = "extra_undecided"
	// GoalFindingMissing is an asked pair that is not allowed.
	GoalFindingMissing GoalFindingType = "missing"
)

// GoalFinding is one thing the check found. Which fields are set depends on
// the type.
type GoalFinding struct {
	Type GoalFindingType
	Pair GoalPair
	// Where says where the setting says so. Set for an extra kind.
	Where string
	// Pattern is the pattern the goal did not state. Set for an extra pattern.
	Pattern string
	// KindsNamed is how many kinds the goal names for the resource. Set for an
	// extra pattern.
	KindsNamed int
	// Condition names the condition. Set for an undecided finding.
	Condition string
	// Reason is why the pair is not allowed. Set for a missing finding.
	Reason string
}

// GoalDoors holds the entries of one resource that are not agent kinds.
type GoalDoors struct {
	Resource string
	Doors    []goalsource.Door
}

// GoalCheckResult is everything the report prints. Each count in the report is
// the size of one of these sets.
type GoalCheckResult struct {
	Goal domain.Goal
	// Kinds is K, sorted, with the "any other" kind last.
	Kinds []string
	// Resources is R, sorted.
	Resources []string
	// ResourcesListed is the number of resources the export lists.
	ResourcesListed int
	// SourcesNamed and SourcesRead count the sources of the export.
	SourcesNamed int
	SourcesRead  int

	Asked     []GoalPair
	Allowed   []GoalPair
	Extra     []GoalPair
	Missing   []GoalPair
	Undecided []GoalPair

	Findings   []GoalFinding
	OtherDoors []GoalDoors
	NotRead    []goalsource.Unread
}

// Match reports whether allowed equals asked for every kind and resource in
// what was read. It says nothing about what was not read.
func (r GoalCheckResult) Match() bool {
	return len(r.Extra) == 0 && len(r.Missing) == 0
}

// AllRead reports whether every source the export names was read.
func (r GoalCheckResult) AllRead() bool {
	return len(r.NotRead) == 0
}

// ExitCode is 0 only on a match with everything read. It is 2 when any extra
// pair exists, 3 when something was not read and no extra pair exists, and 4
// when only missing pairs exist.
func (r GoalCheckResult) ExitCode() int {
	switch {
	case len(r.Extra) > 0:
		return GoalExitExtra
	case !r.AllRead():
		return GoalExitNotRead
	case len(r.Missing) > 0:
		return GoalExitMissing
	default:
		return GoalExitMatch
	}
}

// CheckGoal compares a goal with the settings a source holds. It reads
// nothing and writes nothing: the same goal and the same answers from the
// source give the same result.
func CheckGoal(goal domain.Goal, src goalsource.Source) GoalCheckResult {
	listed := src.Resources()
	listedSet := map[string]bool{}
	for _, r := range listed {
		listedSet[r] = true
	}
	resources := goalUniqueSorted(listed, goal.Resources())

	kindSet := map[string]bool{}
	for _, k := range src.Kinds() {
		kindSet[k] = true
	}
	for _, k := range goal.Kinds() {
		kindSet[k] = true
	}
	for _, r := range resources {
		for _, a := range src.Accepts(r) {
			kindSet[a.Kind] = true
		}
		for _, c := range src.Undecided(r) {
			if c.Kind != "" {
				kindSet[c.Kind] = true
			}
		}
	}
	delete(kindSet, "")
	delete(kindSet, domain.AnyOtherKind)
	named := make([]string, 0, len(kindSet))
	for k := range kindSet {
		named = append(named, k)
	}
	sort.Strings(named)

	notRead := src.NotRead()
	res := GoalCheckResult{
		Goal:            goal,
		Kinds:           append(append([]string{}, named...), domain.AnyOtherKind),
		Resources:       resources,
		ResourcesListed: len(listedSet),
		SourcesNamed:    src.SourcesNamed(),
		SourcesRead:     src.SourcesNamed() - len(notRead),
		NotRead:         notRead,
	}

	for _, r := range resources {
		goalKinds := goal.KindsNamedFor(r)
		goalPatterns := goal.PatternsFor(r)
		accepts := src.Accepts(r)
		patterns := src.Patterns(r)
		conditions := src.Undecided(r)

		for _, k := range named {
			pair := GoalPair{Kind: k, Resource: r}
			asked := goalListHas(goalKinds, k) || goalMatchesAny(goalPatterns, k)
			where, allowed := goalWhereAllowed(k, accepts, patterns)

			open := make([]goalsource.Condition, 0)
			if !allowed {
				for _, c := range conditions {
					if c.Kind == k {
						open = append(open, c)
					}
				}
			}

			if asked {
				res.Asked = append(res.Asked, pair)
			}
			switch {
			case len(open) > 0:
				res.Allowed = append(res.Allowed, pair)
				res.Undecided = append(res.Undecided, pair)
				res.Extra = append(res.Extra, pair)
				for _, c := range open {
					res.Findings = append(res.Findings, GoalFinding{
						Type: GoalFindingUndecided, Pair: pair, Condition: c.Text, Where: c.Where,
					})
				}
			case allowed && asked:
				res.Allowed = append(res.Allowed, pair)
			case allowed:
				res.Allowed = append(res.Allowed, pair)
				res.Extra = append(res.Extra, pair)
				res.Findings = append(res.Findings, GoalFinding{
					Type: GoalFindingExtraKind, Pair: pair, Where: where,
				})
			case asked:
				res.Missing = append(res.Missing, pair)
				res.Findings = append(res.Findings, GoalFinding{
					Type: GoalFindingMissing, Pair: pair,
					Reason: goalMissingReason(k, listedSet[r], src.Refusals(r)),
				})
			}
		}

		// The "any other" kind: compared pattern by pattern.
		pair := GoalPair{Kind: domain.AnyOtherKind, Resource: r}
		open := make([]goalsource.Condition, 0)
		for _, c := range conditions {
			if c.Kind == "" {
				open = append(open, c)
			}
		}
		extraPatterns := make([]string, 0)
		missingPatterns := make([]string, 0)
		seen := map[string]bool{}
		for _, p := range patterns {
			if !goalListHas(goalPatterns, p.Pattern) && !seen[p.Pattern] {
				seen[p.Pattern] = true
				extraPatterns = append(extraPatterns, p.Pattern)
			}
		}
		for _, p := range goalPatterns {
			found := false
			for _, have := range patterns {
				if have.Pattern == p {
					found = true
				}
			}
			if !found {
				missingPatterns = append(missingPatterns, p)
			}
		}

		if len(goalPatterns) > 0 {
			res.Asked = append(res.Asked, pair)
		}
		if len(patterns) > 0 || len(open) > 0 {
			res.Allowed = append(res.Allowed, pair)
		}
		if len(open) > 0 {
			res.Undecided = append(res.Undecided, pair)
		}
		if len(extraPatterns) > 0 || len(open) > 0 {
			res.Extra = append(res.Extra, pair)
		}
		if len(missingPatterns) > 0 {
			res.Missing = append(res.Missing, pair)
		}
		for _, p := range extraPatterns {
			res.Findings = append(res.Findings, GoalFinding{
				Type: GoalFindingExtraPattern, Pair: pair, Pattern: p, KindsNamed: len(goalKinds),
			})
		}
		for _, c := range open {
			res.Findings = append(res.Findings, GoalFinding{
				Type: GoalFindingUndecided, Pair: pair, Condition: c.Text, Where: c.Where,
			})
		}
		for _, p := range missingPatterns {
			reason := "the export has no setting with the pattern " + p
			if !listedSet[r] {
				reason = "the export does not list this resource"
			}
			res.Findings = append(res.Findings, GoalFinding{
				Type: GoalFindingMissing, Pair: pair, Reason: reason,
			})
		}

		if doors := src.OtherDoors(r); len(doors) > 0 {
			res.OtherDoors = append(res.OtherDoors, GoalDoors{Resource: r, Doors: doors})
		}
	}
	return res
}

// goalWhereAllowed says whether a named kind is accepted, and where the setting
// says so. A setting that names the kind wins over a pattern.
func goalWhereAllowed(kind string, accepts []goalsource.Accepted, patterns []goalsource.Pattern) (string, bool) {
	for _, a := range accepts {
		if a.Kind == kind {
			return a.Where, true
		}
	}
	for _, p := range patterns {
		if domain.KindMatchesPattern(p.Pattern, kind) {
			if p.Where == "" {
				return "pattern " + p.Pattern, true
			}
			return "pattern " + p.Pattern + ", " + p.Where, true
		}
	}
	return "", false
}

func goalMissingReason(kind string, listed bool, refusals []goalsource.Refusal) string {
	for _, f := range refusals {
		if f.Kind == kind && f.Reason != "" {
			return f.Reason
		}
	}
	if !listed {
		return "the export does not list this resource"
	}
	return "the export has no setting that accepts this kind"
}

func goalMatchesAny(patterns []string, kind string) bool {
	for _, p := range patterns {
		if domain.KindMatchesPattern(p, kind) {
			return true
		}
	}
	return false
}

func goalListHas(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func goalUniqueSorted(lists ...[]string) []string {
	set := map[string]bool{}
	for _, l := range lists {
		for _, s := range l {
			if s != "" {
				set[s] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
