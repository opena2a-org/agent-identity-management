package domain

import (
	"fmt"
	"sort"
	"strings"
)

// AnyOtherKind is the made-up agent kind that no rule defines. The goal check
// adds it to the kinds it tests, so a setting that would also accept a kind
// that does not exist yet shows up as a pair of its own.
const AnyOtherKind = "any other"

// GoalTriple is one line of a goal: agents of one kind may do one action on
// one resource. Kind is a kind name, or a pattern when it holds a "*".
type GoalTriple struct {
	Kind     string `json:"kind"`
	Action   string `json:"action"`
	Resource string `json:"resource"`
}

// IsPattern reports whether the triple states a pattern and not one kind.
func (t GoalTriple) IsPattern() bool {
	return IsKindPattern(t.Kind)
}

// Goal is a set of triples. "And nothing else" is part of every goal: a pair
// the goal does not hold is a pair nobody asked for.
type Goal struct {
	Triples []GoalTriple `json:"goal"`
}

// Validate refuses a goal that the check could not compare honestly.
func (g Goal) Validate() error {
	if len(g.Triples) == 0 {
		return fmt.Errorf("the goal holds no triple")
	}
	for i, t := range g.Triples {
		switch {
		case strings.TrimSpace(t.Kind) == "":
			return fmt.Errorf("goal triple %d has no kind", i+1)
		case t.Kind == AnyOtherKind:
			return fmt.Errorf("goal triple %d uses the reserved kind %q", i+1, AnyOtherKind)
		case strings.TrimSpace(t.Action) == "":
			return fmt.Errorf("goal triple %d has no action", i+1)
		case strings.TrimSpace(t.Resource) == "":
			return fmt.Errorf("goal triple %d has no resource", i+1)
		}
	}
	return nil
}

// Sentence states the goal in one sentence, in the order the triples were
// given.
func (g Goal) Sentence() string {
	parts := make([]string, 0, len(g.Triples))
	for _, t := range g.Triples {
		who := "agents of kind " + t.Kind
		if t.IsPattern() {
			who = "agents of any kind that matches " + t.Kind
		}
		parts = append(parts, fmt.Sprintf("%s may %s %s", who, t.Action, t.Resource))
	}
	return strings.Join(parts, "; ") + " and nothing else"
}

// Kinds returns the kinds the goal names one by one, sorted. Patterns are not
// kinds and are left out.
func (g Goal) Kinds() []string {
	seen := map[string]bool{}
	for _, t := range g.Triples {
		if !t.IsPattern() {
			seen[t.Kind] = true
		}
	}
	return sortedKeys(seen)
}

// Resources returns the resources the goal names, sorted.
func (g Goal) Resources() []string {
	seen := map[string]bool{}
	for _, t := range g.Triples {
		seen[t.Resource] = true
	}
	return sortedKeys(seen)
}

// KindsNamedFor returns the kinds the goal names one by one for a resource.
func (g Goal) KindsNamedFor(resource string) []string {
	seen := map[string]bool{}
	for _, t := range g.Triples {
		if t.Resource == resource && !t.IsPattern() {
			seen[t.Kind] = true
		}
	}
	return sortedKeys(seen)
}

// PatternsFor returns the patterns the goal states for a resource.
func (g Goal) PatternsFor(resource string) []string {
	seen := map[string]bool{}
	for _, t := range g.Triples {
		if t.Resource == resource && t.IsPattern() {
			seen[t.Kind] = true
		}
	}
	return sortedKeys(seen)
}

// IsKindPattern reports whether a kind is written as a pattern.
func IsKindPattern(kind string) bool {
	return strings.Contains(kind, "*")
}

// KindMatchesPattern reports whether a kind name matches a pattern. The only
// special character is "*", which stands for any run of characters, the empty
// run included.
func KindMatchesPattern(pattern, kind string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == kind
	}
	if !strings.HasPrefix(kind, parts[0]) {
		return false
	}
	rest := kind[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, mid := range parts[1 : len(parts)-1] {
		at := strings.Index(rest, mid)
		if at < 0 {
			return false
		}
		rest = rest[at+len(mid):]
	}
	return strings.HasSuffix(rest, last)
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
