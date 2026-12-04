package main

import (
	"fmt"
	"strings"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
)

// Row labels of the table under the counts.
const (
	rowBoth      = "asked + allowed"
	rowExtra     = "allowed only"
	rowUndecided = "cannot decide"
	rowMissing   = "asked only"
	rowDoors     = "other doors"
)

// verdict is the last word of the counts line. It is the bare word MATCH only
// when allowed equals asked and every source was read.
func verdict(r application.GoalCheckResult) string {
	var parts []string
	if len(r.Extra) > 0 {
		parts = append(parts, "EXTRA")
	}
	if len(r.Missing) > 0 {
		parts = append(parts, "MISSING")
	}
	word := "MATCH"
	if len(parts) > 0 {
		word = strings.Join(parts, " and ")
	}
	if !r.AllRead() {
		word += " in what was read"
	}
	return word
}

// renderReport turns a result into the report. Every value comes from the
// result: each count is the size of a set, and each row is one pair of a set.
func renderReport(r application.GoalCheckResult) string {
	var b strings.Builder

	fmt.Fprintf(&b, "GOAL   %s\n", r.Goal.Sentence())
	fmt.Fprintf(&b, "READ   %d of %d %s, %d %s\n",
		r.SourcesRead, r.SourcesNamed, plural(r.SourcesNamed, "source", "sources"),
		r.ResourcesListed, plural(r.ResourcesListed, "resource", "resources"))
	fmt.Fprintf(&b, "ASKED %d     ALLOWED %d     EXTRA %d     MISSING %d        %s\n",
		len(r.Asked), len(r.Allowed), len(r.Extra), len(r.Missing), verdict(r))

	extra := pairSet(r.Extra)
	missing := pairSet(r.Missing)
	undecided := pairSet(r.Undecided)
	allowed := pairSet(r.Allowed)

	for _, p := range r.Asked {
		if allowed[p] && !extra[p] && !missing[p] {
			writeRow(&b, rowBoth, p)
		}
	}
	for _, p := range r.Extra {
		if !undecided[p] {
			writeRow(&b, rowExtra, p)
		}
	}
	for _, p := range r.Undecided {
		writeRow(&b, rowUndecided, p)
	}
	for _, p := range r.Missing {
		writeRow(&b, rowMissing, p)
	}
	// Doors of the resources the report is about are listed one by one. Doors
	// of the other resources are counted in one row, so a large export does
	// not bury the result.
	about := map[string]bool{}
	for _, name := range r.Goal.Resources() {
		about[name] = true
	}
	for _, p := range r.Allowed {
		about[p.Resource] = true
	}
	otherEntries, otherResources := 0, 0
	for _, d := range r.OtherDoors {
		n := len(d.Doors)
		if !about[d.Resource] {
			otherEntries += n
			otherResources++
			continue
		}
		fmt.Fprintf(&b, "  %-17s %d %s may also use %s\n", rowDoors, n,
			plural(n, "entry that is not an agent kind", "entries that are not agent kinds"), d.Resource)
		for _, door := range d.Doors {
			kind := door.Type
			if kind == "" {
				kind = "entry"
			}
			fmt.Fprintf(&b, "  %-17s   %s: %s (%s)\n", "", kind, door.Name, door.Where)
		}
	}
	if otherEntries > 0 {
		fmt.Fprintf(&b, "  %-17s %d %s may use %d %s that no agent kind may use\n", rowDoors, otherEntries,
			plural(otherEntries, "entry that is not an agent kind", "entries that are not agent kinds"),
			otherResources, plural(otherResources, "resource", "resources"))
	}

	for _, f := range r.Findings {
		switch f.Type {
		case application.GoalFindingExtraKind:
			fmt.Fprintf(&b, "EXTRA: agents of kind %s can use %s. Nobody asked for it. Source: %s.\n",
				f.Pair.Kind, f.Pair.Resource, f.Where)
		case application.GoalFindingExtraPattern:
			fmt.Fprintf(&b, "EXTRA: %s accepts any agent (pattern %s). %s\n",
				f.Pair.Resource, f.Pattern, goalNames(r, f))
		case application.GoalFindingUndecided:
			fmt.Fprintf(&b, "EXTRA, cannot decide: %s has a condition this check does not understand: %s. Counted as extra.\n",
				f.Pair.Resource, f.Condition)
		case application.GoalFindingMissing:
			fmt.Fprintf(&b, "MISSING: agents of kind %s cannot use %s: %s.\n",
				f.Pair.Kind, f.Pair.Resource, f.Reason)
		}
	}
	for _, u := range r.NotRead {
		fmt.Fprintf(&b, "NOT READ: %s: %s. The result holds only for what was read.\n", u.Source, u.Reason)
	}
	return b.String()
}

// goalNames says what the goal names for the resource of an open pattern.
func goalNames(r application.GoalCheckResult, f application.GoalFinding) string {
	if stated := r.Goal.PatternsFor(f.Pair.Resource); len(stated) > 0 {
		return fmt.Sprintf("The goal states another pattern (%s).", strings.Join(stated, ", "))
	}
	switch f.KindsNamed {
	case 0:
		return "The goal names no kind."
	case 1:
		return "The goal names one kind."
	}
	return fmt.Sprintf("The goal names %d kinds.", f.KindsNamed)
}

func writeRow(b *strings.Builder, label string, p application.GoalPair) {
	fmt.Fprintf(b, "  %-17s %s -> %s\n", label, p.Kind, p.Resource)
}

func pairSet(pairs []application.GoalPair) map[application.GoalPair]bool {
	set := make(map[application.GoalPair]bool, len(pairs))
	for _, p := range pairs {
		set[p] = true
	}
	return set
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
