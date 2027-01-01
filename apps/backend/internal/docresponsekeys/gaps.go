package docresponsekeys

import "sort"

// Gap is a key a response example shows today that the source cannot emit.
// Mending one is a change to the page or to the server, made in its own task;
// the entry is removed with it.
type Gap struct {
	File string // the Markdown file, slash-separated, under the repository root
	Line int    // the line (1-based) the key stands on
	Key  string
	Note string // what the reader gets instead, in one phrase; not matched
}

// Difference is how the gaps a scan found differ from a list of them.
type Difference struct {
	Unlisted []Finding // found, and not in the list
	Gone     []Gap     // in the list, and not found
	Twice    []Gap     // in the list more than once
}

// Empty reports whether the list names exactly the gaps found.
func (d Difference) Empty() bool {
	return len(d.Unlisted) == 0 && len(d.Gone) == 0 && len(d.Twice) == 0
}

type place struct {
	file string
	line int
	key  string
}

// Compare holds the gaps found against the list. A gap is the same one when
// its file, line and key are the same.
func Compare(found []Finding, listed []Gap) Difference {
	var diff Difference
	inList := map[place]bool{}
	for _, g := range listed {
		p := place{g.File, g.Line, g.Key}
		if inList[p] {
			diff.Twice = append(diff.Twice, g)
		}
		inList[p] = true
	}
	seen := map[place]bool{}
	for _, f := range found {
		p := place{f.File, f.Line, f.Key}
		if !inList[p] && !seen[p] {
			diff.Unlisted = append(diff.Unlisted, f)
		}
		seen[p] = true
	}
	for _, g := range listed {
		if p := (place{g.File, g.Line, g.Key}); !seen[p] {
			diff.Gone = append(diff.Gone, g)
			seen[p] = true
		}
	}
	sort.SliceStable(diff.Unlisted, func(i, j int) bool {
		a, b := diff.Unlisted[i], diff.Unlisted[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	return diff
}
