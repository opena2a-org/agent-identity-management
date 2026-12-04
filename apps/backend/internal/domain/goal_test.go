package domain

import (
	"reflect"
	"testing"
)

func TestKindMatchesPattern(t *testing.T) {
	cases := []struct {
		pattern, kind string
		want          bool
	}{
		{"*", "invoice-reader", true},
		{"*", "", true},
		{"invoice-*", "invoice-reader", true},
		{"invoice-*", "invoice-", true},
		{"invoice-*", "payments-writer", false},
		{"*-reader", "invoice-reader", true},
		{"*-reader", "invoice-writer", false},
		{"in*-r*er", "invoice-reader", true},
		{"a*a", "a", false},
		{"a*b*c", "abc", true},
		{"a*b*c", "acb", false},
		{"invoice-reader", "invoice-reader", true},
		{"invoice-reader", "invoice-reader-2", false},
	}
	for _, c := range cases {
		if got := KindMatchesPattern(c.pattern, c.kind); got != c.want {
			t.Errorf("KindMatchesPattern(%q, %q) = %v, want %v", c.pattern, c.kind, got, c.want)
		}
	}
}

func TestGoal_SentenceEndsWithNothingElse(t *testing.T) {
	one := Goal{Triples: []GoalTriple{{Kind: "invoice-reader", Action: "use", Resource: "role-a"}}}
	if got, want := one.Sentence(), "agents of kind invoice-reader may use role-a and nothing else"; got != want {
		t.Errorf("Sentence() = %q, want %q", got, want)
	}

	two := Goal{Triples: []GoalTriple{
		{Kind: "invoice-reader", Action: "use", Resource: "role-a"},
		{Kind: "report-*", Action: "read", Resource: "bucket-reports"},
	}}
	want := "agents of kind invoice-reader may use role-a; " +
		"agents of any kind that matches report-* may read bucket-reports and nothing else"
	if got := two.Sentence(); got != want {
		t.Errorf("Sentence() = %q, want %q", got, want)
	}
	if got := two.Kinds(); !reflect.DeepEqual(got, []string{"invoice-reader"}) {
		t.Errorf("Kinds() = %v, want the named kind only", got)
	}
	if got := two.PatternsFor("bucket-reports"); !reflect.DeepEqual(got, []string{"report-*"}) {
		t.Errorf("PatternsFor() = %v", got)
	}
}

func TestGoal_Validate(t *testing.T) {
	ok := Goal{Triples: []GoalTriple{{Kind: "invoice-reader", Action: "use", Resource: "role-a"}}}
	if err := ok.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
	bad := []Goal{
		{},
		{Triples: []GoalTriple{{Kind: "", Action: "use", Resource: "role-a"}}},
		{Triples: []GoalTriple{{Kind: "invoice-reader", Action: "", Resource: "role-a"}}},
		{Triples: []GoalTriple{{Kind: "invoice-reader", Action: "use", Resource: " "}}},
		{Triples: []GoalTriple{{Kind: AnyOtherKind, Action: "use", Resource: "role-a"}}},
	}
	for i, g := range bad {
		if err := g.Validate(); err == nil {
			t.Errorf("bad goal %d: Validate() = nil, want an error", i)
		}
	}
}
