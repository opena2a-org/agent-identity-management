package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// allowedTrustAnswerRecord is a record the page allows, in the form of the
// block of section 5.6 of docs/design/trust.md. Its values are an
// illustration of the form, as the page's own are. Each call makes a new one,
// so a test may change what it gets.
func allowedTrustAnswerRecord() TrustAnswerRecord {
	return TrustAnswerRecord{
		Question: TrustAnswerRecordQuestion{
			Agent: "agent-a",
			Act:   "act-x",
			Place: "place-p",
			Time:  time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		},
		Decision: TrustAnswerRecordDecisionRefuse,
		Parts: []TrustAnswerRecordPart{
			valued(TrustAnswerRecordSubject{Kind: "agent", ID: "agent-a"}, "0.9", "e1", "e2"),
			valued(TrustAnswerRecordSubject{Kind: "agent configuration", ID: "sha256:c0"}, "0.9", "e3"),
			{Subject: TrustAnswerRecordSubject{Kind: "skill", ID: "sha256:k0"}, Standing: TrustAnswerRecordStandingUnknown},
			valued(TrustAnswerRecordSubject{Kind: "tool server", ID: "server-s"}, "0.2", "e7", "e9"),
			valued(TrustAnswerRecordSubject{Kind: "source: tool result", ID: "sha256:r0"}, "0.2", "e9"),
		},
		Figures: []TrustAnswerRecordFigure{
			{
				Value:       "0.2",
				BoundedBy:   TrustAnswerRecordSubject{Kind: "tool server", ID: "server-s"},
				NotChecked:  notCheckedOfTheAllowedRecord(),
				RuleVersion: "rule-1",
			},
		},
		Personal: &TrustAnswerRecordPersonal{Principal: "principal-u"},
	}
}

// valued is a part of the allowed record whose standing is a value. A value
// of a standing is a figure (section 5.23), so the part has the three with
// it. The page does not say which part bounds a standing that no other part
// lowered; this one names the part itself.
func valued(subject TrustAnswerRecordSubject, standing TrustAnswerRecordStanding, evidence ...string) TrustAnswerRecordPart {
	return TrustAnswerRecordPart{
		Subject:     subject,
		Standing:    standing,
		Evidence:    evidence,
		BoundedBy:   subject,
		NotChecked:  notCheckedOfTheAllowedRecord(),
		RuleVersion: "rule-1",
	}
}

// notCheckedOfTheAllowedRecord is what was not checked in the record the page
// allows: its one unknown part, named as a part, and the facet of the block of
// section 5.6 that is not proven. Each call makes a new list.
func notCheckedOfTheAllowedRecord() []TrustAnswerRecordNotChecked {
	return []TrustAnswerRecordNotChecked{
		{Part: &TrustAnswerRecordSubject{Kind: "skill", ID: "sha256:k0"}},
		{What: "the process facet of place-p is not proven"},
	}
}

// alsoNotChecked adds an unknown part to what was not checked beside every
// figure of the record: each of its figures and each of its valued standings.
func alsoNotChecked(r *TrustAnswerRecord, subject TrustAnswerRecordSubject) {
	for i := range r.Figures {
		named := subject
		r.Figures[i].NotChecked = append(r.Figures[i].NotChecked, TrustAnswerRecordNotChecked{Part: &named})
	}
	for i := range r.Parts {
		if r.Parts[i].NotChecked == nil {
			continue
		}
		named := subject
		r.Parts[i].NotChecked = append(r.Parts[i].NotChecked, TrustAnswerRecordNotChecked{Part: &named})
	}
}

// refusedBy fails the test unless err is a refusal that names the rule, both
// as a value and in its text.
func refusedBy(t *testing.T, err error, rule TrustAnswerRecordRule) {
	t.Helper()
	if err == nil {
		t.Fatalf("the record was accepted, want it refused by the rule %s", rule)
	}
	var refusal *TrustAnswerRecordRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("the error is %T (%v), want a *TrustAnswerRecordRefusal", err, err)
	}
	if refusal.Rule != rule {
		t.Fatalf("refused by the rule %s, want %s (%v)", refusal.Rule, rule, err)
	}
	if !strings.Contains(err.Error(), string(rule)) {
		t.Fatalf("the error text %q does not name the rule %s", err.Error(), rule)
	}
}

func TestTrustAnswerRecordThePageAllowsIsAccepted(t *testing.T) {
	if err := CheckTrustAnswerRecord(allowedTrustAnswerRecord()); err != nil {
		t.Fatalf("a record the page allows was refused: %v", err)
	}
}

func TestTrustAnswerRecordAcceptsEachDecisionOfTheThree(t *testing.T) {
	for _, decision := range []TrustAnswerRecordDecision{
		TrustAnswerRecordDecisionRefuse,
		TrustAnswerRecordDecisionAllow,
		TrustAnswerRecordDecisionAsk,
	} {
		r := allowedTrustAnswerRecord()
		r.Decision = decision
		if err := CheckTrustAnswerRecord(r); err != nil {
			t.Errorf("the decision %q was refused: %v", decision, err)
		}
	}
}

// The default question is the question asked without an act (section 5.6).
func TestTrustAnswerRecordOfTheDefaultQuestionIsAccepted(t *testing.T) {
	r := allowedTrustAnswerRecord()
	r.Question.Act = ""
	if err := CheckTrustAnswerRecord(r); err != nil {
		t.Fatalf("the record of an answer to the default question was refused: %v", err)
	}
}

func TestTrustAnswerRecordRefusesADecisionThatIsNotOneOfTheThree(t *testing.T) {
	for _, decision := range []TrustAnswerRecordDecision{"", "permit", "Refuse", "allow ", "unknown"} {
		t.Run(string(decision), func(t *testing.T) {
			r := allowedTrustAnswerRecord()
			r.Decision = decision
			refusedBy(t, CheckTrustAnswerRecord(r), TrustAnswerRecordRuleDecision)
		})
	}
}

func TestTrustAnswerRecordAcceptsAStandingInTheFixedForm(t *testing.T) {
	for _, standing := range []TrustAnswerRecordStanding{
		TrustAnswerRecordStandingUnknown,
		TrustAnswerRecordStandingRevoked,
		"0", "1", "0.2", "0.05", "0.999", "0.123456789012345678901234567890123456789",
	} {
		r := allowedTrustAnswerRecord()
		r.Parts[0].Standing = standing
		if standing == TrustAnswerRecordStandingUnknown {
			// A part that is unknown is named in what was not checked.
			alsoNotChecked(&r, r.Parts[0].Subject)
		}
		if err := CheckTrustAnswerRecord(r); err != nil {
			t.Errorf("the standing %q was refused: %v", standing, err)
		}
	}
}

func TestTrustAnswerRecordRefusesAStandingThatIsNotTextOfTheFixedForm(t *testing.T) {
	for _, standing := range []TrustAnswerRecordStanding{
		"", "0.20", "0.0", "1.0", "01", "00.2", ".2", "0.", "2", "1.1", "-0.2", "+0.2",
		"2e-1", "0,2", "0.2 ", " 0.2", "0.٢", "NaN", "Unknown", "REVOKED", "measured",
	} {
		t.Run(string(standing), func(t *testing.T) {
			r := allowedTrustAnswerRecord()
			r.Parts[3].Standing = standing
			refusedBy(t, CheckTrustAnswerRecord(r), TrustAnswerRecordRuleStandingText)
		})
	}
}

// A figure is written as text of the fixed form too (section 5.24). A figure
// is a value, so unknown and revoked are not figures.
func TestTrustAnswerRecordRefusesAFigureThatIsNotTextOfTheFixedForm(t *testing.T) {
	for _, value := range []TrustAnswerRecordStanding{
		"", "0.20", "1.0", "20", "0.2e0", TrustAnswerRecordStandingUnknown, TrustAnswerRecordStandingRevoked,
	} {
		t.Run(string(value), func(t *testing.T) {
			r := allowedTrustAnswerRecord()
			r.Figures[0].Value = value
			refusedBy(t, CheckTrustAnswerRecord(r), TrustAnswerRecordRuleStandingText)
		})
	}
}

// Row 12: the function that builds the record refuses a figure that lacks one
// of the three.
func TestTrustAnswerRecordRefusesAFigureThatLacksOneOfTheThree(t *testing.T) {
	cases := []struct {
		name string
		lack func(f *TrustAnswerRecordFigure)
		rule TrustAnswerRecordRule
	}{
		{"no bounding part", func(f *TrustAnswerRecordFigure) { f.BoundedBy = TrustAnswerRecordSubject{} }, TrustAnswerRecordRuleFigureBoundingPart},
		{"bounding part with no kind", func(f *TrustAnswerRecordFigure) { f.BoundedBy.Kind = "" }, TrustAnswerRecordRuleFigureBoundingPart},
		{"bounding part with no identifier", func(f *TrustAnswerRecordFigure) { f.BoundedBy.ID = " " }, TrustAnswerRecordRuleFigureBoundingPart},
		{"no list of what was not checked", func(f *TrustAnswerRecordFigure) { f.NotChecked = nil }, TrustAnswerRecordRuleFigureNotChecked},
		{"an entry of what was not checked that names nothing", func(f *TrustAnswerRecordFigure) {
			f.NotChecked = append(f.NotChecked, TrustAnswerRecordNotChecked{What: " "})
		}, TrustAnswerRecordRuleFigureNotChecked},
		{"an entry of what was not checked that names a part with no identifier", func(f *TrustAnswerRecordFigure) {
			f.NotChecked = append(f.NotChecked, TrustAnswerRecordNotChecked{Part: &TrustAnswerRecordSubject{Kind: "skill"}})
		}, TrustAnswerRecordRuleFigureNotChecked},
		{"an entry of what was not checked that names a part with no kind", func(f *TrustAnswerRecordFigure) {
			f.NotChecked = append(f.NotChecked, TrustAnswerRecordNotChecked{Part: &TrustAnswerRecordSubject{ID: "sha256:k0"}})
		}, TrustAnswerRecordRuleFigureNotChecked},
		{"no version of the rule", func(f *TrustAnswerRecordFigure) { f.RuleVersion = "" }, TrustAnswerRecordRuleFigureRuleVersion},
		{"a blank version of the rule", func(f *TrustAnswerRecordFigure) { f.RuleVersion = "\t" }, TrustAnswerRecordRuleFigureRuleVersion},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := allowedTrustAnswerRecord()
			c.lack(&r.Figures[0])
			refusedBy(t, CheckTrustAnswerRecord(r), c.rule)
		})
	}
}

// Every figure of a record is held to the rule, not the first one alone.
func TestTrustAnswerRecordRefusesALaterFigureThatLacksOneOfTheThree(t *testing.T) {
	r := allowedTrustAnswerRecord()
	second := r.Figures[0]
	second.RuleVersion = ""
	r.Figures = append(r.Figures, second)
	err := CheckTrustAnswerRecord(r)
	refusedBy(t, err, TrustAnswerRecordRuleFigureRuleVersion)
	if !strings.Contains(err.Error(), "figure 1") {
		t.Fatalf("the error %q does not say which figure lacks its rule version", err.Error())
	}
}

// A list with no entry says that nothing was left unchecked. That is true
// only of a record with no unknown part (section 5.23), so this record has
// none. The list is a list, so the figure does not lack it, and it is still a
// list after it was written and read back.
func TestTrustAnswerRecordAcceptsAFigureWithNothingLeftUnchecked(t *testing.T) {
	r := recordWithNoUnknownPart()
	r.Figures[0].NotChecked = []TrustAnswerRecordNotChecked{}
	for i := range r.Parts {
		r.Parts[i].NotChecked = []TrustAnswerRecordNotChecked{}
	}
	if err := CheckTrustAnswerRecord(r); err != nil {
		t.Fatalf("a figure whose list of what was not checked is empty, in a record with no unknown part, was refused: %v", err)
	}

	written, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("writing the record: %v", err)
	}
	var back TrustAnswerRecord
	if err := json.Unmarshal(written, &back); err != nil {
		t.Fatalf("reading the record back: %v", err)
	}
	if err := CheckTrustAnswerRecord(back); err != nil {
		t.Fatalf("the record read back was refused: %v", err)
	}
}

// recordWithNoUnknownPart is the allowed record without its unknown part, the
// skill.
func recordWithNoUnknownPart() TrustAnswerRecord {
	r := allowedTrustAnswerRecord()
	var parts []TrustAnswerRecordPart
	for _, part := range r.Parts {
		if part.Standing != TrustAnswerRecordStandingUnknown {
			parts = append(parts, part)
		}
	}
	r.Parts = parts
	return r
}

// Section 5.23: what was not checked is every part that is unknown. So a
// figure whose list leaves out an unknown part of its record is refused, and
// a list with no entry is such a list when the record has an unknown part.
func TestTrustAnswerRecordRefusesAFigureWhoseNotCheckedLeavesOutAnUnknownPart(t *testing.T) {
	skill := TrustAnswerRecordSubject{Kind: "skill", ID: "sha256:k0"}
	cases := []struct {
		name       string
		notChecked []TrustAnswerRecordNotChecked
	}{
		{"a list with no entry", []TrustAnswerRecordNotChecked{}},
		{"a list that names only a facet", []TrustAnswerRecordNotChecked{{What: "the process facet of place-p is not proven"}}},
		{"a list that names the unknown part in words only", []TrustAnswerRecordNotChecked{{What: "skill sha256:k0 is unknown"}}},
		{"a list that names another part", []TrustAnswerRecordNotChecked{{Part: &TrustAnswerRecordSubject{Kind: "skill", ID: "sha256:k1"}}}},
		{"a list that names the identifier under another kind", []TrustAnswerRecordNotChecked{{Part: &TrustAnswerRecordSubject{Kind: "tool server", ID: "sha256:k0"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := allowedTrustAnswerRecord()
			if r.Parts[2].Subject != skill || r.Parts[2].Standing != TrustAnswerRecordStandingUnknown {
				t.Fatalf("the allowed record no longer has the unknown skill as its part 2: %+v", r.Parts[2])
			}
			r.Figures[0].NotChecked = c.notChecked
			err := CheckTrustAnswerRecord(r)
			refusedBy(t, err, TrustAnswerRecordRuleNotCheckedUnknownParts)
			if !strings.Contains(err.Error(), skill.ID) {
				t.Fatalf("the error %q does not say which unknown part was left out", err.Error())
			}
		})
	}
}

// Every unknown part is named, not the first one alone, and every figure of
// the record is held to that.
func TestTrustAnswerRecordRefusesAFigureThatNamesOneUnknownPartOfTwo(t *testing.T) {
	r := allowedTrustAnswerRecord()
	r.Figures = append(r.Figures, TrustAnswerRecordFigure{
		Value:       "0.2",
		BoundedBy:   TrustAnswerRecordSubject{Kind: "tool server", ID: "server-s"},
		NotChecked:  notCheckedOfTheAllowedRecord(),
		RuleVersion: "rule-1",
	})
	r.Parts[4].Standing = TrustAnswerRecordStandingUnknown
	second := r.Parts[4].Subject
	// The valued standings name it, so that the figures are what is tested.
	for i := range r.Parts[:4] {
		if r.Parts[i].NotChecked != nil {
			r.Parts[i].NotChecked = append(r.Parts[i].NotChecked, TrustAnswerRecordNotChecked{Part: &second})
		}
	}

	// Neither figure names the second unknown part.
	err := CheckTrustAnswerRecord(r)
	refusedBy(t, err, TrustAnswerRecordRuleNotCheckedUnknownParts)
	if !strings.Contains(err.Error(), "figure 0") || !strings.Contains(err.Error(), second.ID) {
		t.Fatalf("the error %q does not name figure 0 and the unknown part %q", err.Error(), second.ID)
	}

	// The first figure names it and the second does not.
	r.Figures[0].NotChecked = append(r.Figures[0].NotChecked, TrustAnswerRecordNotChecked{Part: &second})
	err = CheckTrustAnswerRecord(r)
	refusedBy(t, err, TrustAnswerRecordRuleNotCheckedUnknownParts)
	if !strings.Contains(err.Error(), "figure 1") {
		t.Fatalf("the error %q does not name figure 1", err.Error())
	}

	// Both name both, and the record is allowed.
	r.Figures[1].NotChecked = append(r.Figures[1].NotChecked, TrustAnswerRecordNotChecked{Part: &second})
	if err := CheckTrustAnswerRecord(r); err != nil {
		t.Fatalf("a record whose figures name every unknown part was refused: %v", err)
	}
}

// Section 5.23: a figure is the number of ruling 8, or any value of a
// standing. So a part whose standing is a value is held to the rule of row 12
// as a figure is: it is refused when it lacks one of the three.
func TestTrustAnswerRecordRefusesAValuedStandingThatLacksOneOfTheThree(t *testing.T) {
	cases := []struct {
		name string
		lack func(p *TrustAnswerRecordPart)
		rule TrustAnswerRecordRule
	}{
		{"no bounding part", func(p *TrustAnswerRecordPart) { p.BoundedBy = TrustAnswerRecordSubject{} }, TrustAnswerRecordRuleFigureBoundingPart},
		{"bounding part with no kind", func(p *TrustAnswerRecordPart) { p.BoundedBy.Kind = "" }, TrustAnswerRecordRuleFigureBoundingPart},
		{"bounding part with no identifier", func(p *TrustAnswerRecordPart) { p.BoundedBy.ID = " " }, TrustAnswerRecordRuleFigureBoundingPart},
		{"no list of what was not checked", func(p *TrustAnswerRecordPart) { p.NotChecked = nil }, TrustAnswerRecordRuleFigureNotChecked},
		{"an entry of what was not checked that names nothing", func(p *TrustAnswerRecordPart) {
			p.NotChecked = append(p.NotChecked, TrustAnswerRecordNotChecked{What: " "})
		}, TrustAnswerRecordRuleFigureNotChecked},
		{"a list of what was not checked with no entry, in a record with an unknown part", func(p *TrustAnswerRecordPart) {
			p.NotChecked = []TrustAnswerRecordNotChecked{}
		}, TrustAnswerRecordRuleNotCheckedUnknownParts},
		{"a list of what was not checked that leaves out the unknown part", func(p *TrustAnswerRecordPart) {
			p.NotChecked = []TrustAnswerRecordNotChecked{{What: "the process facet of place-p is not proven"}}
		}, TrustAnswerRecordRuleNotCheckedUnknownParts},
		{"no version of the rule", func(p *TrustAnswerRecordPart) { p.RuleVersion = "" }, TrustAnswerRecordRuleFigureRuleVersion},
		{"a blank version of the rule", func(p *TrustAnswerRecordPart) { p.RuleVersion = "\t" }, TrustAnswerRecordRuleFigureRuleVersion},
	}
	// Part 0 is the first valued part of the allowed record and part 4 the
	// last: every valued standing is held to the rule, not the first alone.
	for _, at := range []int{0, 4} {
		for _, c := range cases {
			t.Run(fmt.Sprintf("part %d: %s", at, c.name), func(t *testing.T) {
				r := allowedTrustAnswerRecord()
				if !isTrustAnswerRecordValue(string(r.Parts[at].Standing)) {
					t.Fatalf("part %d of the allowed record no longer has a value: %q", at, r.Parts[at].Standing)
				}
				c.lack(&r.Parts[at])
				err := CheckTrustAnswerRecord(r)
				refusedBy(t, err, c.rule)
				if want := fmt.Sprintf("part %d", at); !strings.Contains(err.Error(), want) {
					t.Fatalf("the error %q does not say that it is %s that lacks it", err.Error(), want)
				}
			})
		}
	}
}

// A valued standing with nothing beside it at all, as a part was written
// before the three were asked of it, is refused.
func TestTrustAnswerRecordRefusesAValuedStandingThatTravelsAlone(t *testing.T) {
	for _, standing := range []TrustAnswerRecordStanding{"0", "0.2", "0.9", "1"} {
		t.Run(string(standing), func(t *testing.T) {
			r := allowedTrustAnswerRecord()
			r.Parts[1] = TrustAnswerRecordPart{Subject: r.Parts[1].Subject, Standing: standing, Evidence: []string{"e3"}}
			refusedBy(t, CheckTrustAnswerRecord(r), TrustAnswerRecordRuleFigureBoundingPart)
		})
	}
}

// A standing that is unknown or revoked is no value, so it is no figure and
// needs none of the three. It is still not written with them when the record
// is written, and the record read back is allowed.
func TestTrustAnswerRecordAcceptsAnUnknownOrRevokedStandingWithNothingBesideIt(t *testing.T) {
	for _, standing := range []TrustAnswerRecordStanding{TrustAnswerRecordStandingUnknown, TrustAnswerRecordStandingRevoked} {
		t.Run(string(standing), func(t *testing.T) {
			r := allowedTrustAnswerRecord()
			r.Parts[2] = TrustAnswerRecordPart{Subject: r.Parts[2].Subject, Standing: standing}
			if err := CheckTrustAnswerRecord(r); err != nil {
				t.Fatalf("a part with the standing %q and nothing beside it was refused: %v", standing, err)
			}

			written, err := json.Marshal(r)
			if err != nil {
				t.Fatalf("writing the record: %v", err)
			}
			var loose struct {
				Parts []map[string]json.RawMessage `json:"parts"`
			}
			if err := json.Unmarshal(written, &loose); err != nil {
				t.Fatalf("reading the record loosely: %v", err)
			}
			for _, member := range []string{"boundedBy", "notChecked", "ruleVersion"} {
				if raw, ok := loose.Parts[2][member]; ok {
					t.Errorf("the part with the standing %q is written with the member %q: %s", standing, member, raw)
				}
			}
			var back TrustAnswerRecord
			if err := json.Unmarshal(written, &back); err != nil {
				t.Fatalf("reading the record back: %v", err)
			}
			if err := CheckTrustAnswerRecord(back); err != nil {
				t.Fatalf("the record read back was refused: %v", err)
			}
			if !reflect.DeepEqual(back, r) {
				t.Fatalf("the record read back is not the record written:\n got %+v\nwant %+v", back, r)
			}
		})
	}
}

// A valued standing written without one of the three is refused when it is
// read back, as a figure is: a member that is absent is not made up.
func TestTrustAnswerRecordValuedStandingReadBackWithoutOneOfTheThreeIsRefused(t *testing.T) {
	cases := []struct {
		member string
		rule   TrustAnswerRecordRule
	}{
		{"boundedBy", TrustAnswerRecordRuleFigureBoundingPart},
		{"notChecked", TrustAnswerRecordRuleFigureNotChecked},
		{"ruleVersion", TrustAnswerRecordRuleFigureRuleVersion},
	}
	for _, c := range cases {
		t.Run(c.member, func(t *testing.T) {
			written, err := json.Marshal(allowedTrustAnswerRecord())
			if err != nil {
				t.Fatalf("writing the record: %v", err)
			}
			var loose map[string]any
			if err := json.Unmarshal(written, &loose); err != nil {
				t.Fatalf("reading the record loosely: %v", err)
			}
			part := loose["parts"].([]any)[3].(map[string]any)
			if _, ok := part[c.member]; !ok {
				t.Fatalf("the written part has no member %q: %s", c.member, written)
			}
			delete(part, c.member)
			without, err := json.Marshal(loose)
			if err != nil {
				t.Fatalf("writing the record without %s: %v", c.member, err)
			}
			var back TrustAnswerRecord
			if err := json.Unmarshal(without, &back); err != nil {
				t.Fatalf("reading the record back: %v", err)
			}
			refusedBy(t, CheckTrustAnswerRecord(back), c.rule)
		})
	}
}

// An empty list of what was not checked beside a valued standing is still a
// list after the record was written and read back.
func TestTrustAnswerRecordValuedStandingKeepsAnEmptyNotCheckedListWhenReadBack(t *testing.T) {
	r := recordWithNoUnknownPart()
	for i := range r.Parts {
		r.Parts[i].NotChecked = []TrustAnswerRecordNotChecked{}
	}
	written, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("writing the record: %v", err)
	}
	var back TrustAnswerRecord
	if err := json.Unmarshal(written, &back); err != nil {
		t.Fatalf("reading the record back: %v", err)
	}
	for i, part := range back.Parts {
		if part.NotChecked == nil {
			t.Fatalf("part %d was read back with no list of what was not checked: %s", i, written)
		}
	}
	if err := CheckTrustAnswerRecord(back); err != nil {
		t.Fatalf("the record read back was refused: %v", err)
	}
}

// A figure written without one of the three is refused when it is read back:
// a member that is absent is not made up.
func TestTrustAnswerRecordReadBackWithoutOneOfTheThreeIsRefused(t *testing.T) {
	cases := []struct {
		member string
		rule   TrustAnswerRecordRule
	}{
		{"boundedBy", TrustAnswerRecordRuleFigureBoundingPart},
		{"notChecked", TrustAnswerRecordRuleFigureNotChecked},
		{"ruleVersion", TrustAnswerRecordRuleFigureRuleVersion},
	}
	for _, c := range cases {
		t.Run(c.member, func(t *testing.T) {
			written, err := json.Marshal(allowedTrustAnswerRecord())
			if err != nil {
				t.Fatalf("writing the record: %v", err)
			}
			var loose map[string]any
			if err := json.Unmarshal(written, &loose); err != nil {
				t.Fatalf("reading the record loosely: %v", err)
			}
			figure := loose["figures"].([]any)[0].(map[string]any)
			if _, ok := figure[c.member]; !ok {
				t.Fatalf("the written figure has no member %q: %s", c.member, written)
			}
			delete(figure, c.member)
			without, err := json.Marshal(loose)
			if err != nil {
				t.Fatalf("writing the record without %s: %v", c.member, err)
			}
			var back TrustAnswerRecord
			if err := json.Unmarshal(without, &back); err != nil {
				t.Fatalf("reading the record back: %v", err)
			}
			refusedBy(t, CheckTrustAnswerRecord(back), c.rule)
		})
	}
}

// Section 5.24: the principal sits in a part of the record that can be
// erased. Erasing it leaves the rest of the record as it was and still
// allowed, and the written record no longer holds the principal anywhere.
func TestTrustAnswerRecordWithItsPersonalPartErasedIsAccepted(t *testing.T) {
	r := allowedTrustAnswerRecord()
	principal := r.Personal.Principal
	r.Personal = nil

	if err := CheckTrustAnswerRecord(r); err != nil {
		t.Fatalf("a record whose personal part was erased was refused: %v", err)
	}

	want := allowedTrustAnswerRecord()
	want.Personal = nil
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("erasing the personal part changed the rest of the record:\n got %+v\nwant %+v", r, want)
	}

	written, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("writing the record: %v", err)
	}
	if strings.Contains(string(written), principal) {
		t.Fatalf("the written record still holds the principal after its personal part was erased: %s", written)
	}
	if strings.Contains(string(written), "personal") {
		t.Fatalf("the written record still holds a personal part after it was erased: %s", written)
	}
}

// A refusal never repeats the principal: an error is logged and carried
// further than the part that can be erased.
func TestTrustAnswerRecordRefusalDoesNotRepeatThePrincipal(t *testing.T) {
	breaks := []func(r *TrustAnswerRecord){
		func(r *TrustAnswerRecord) { r.Decision = "permit" },
		func(r *TrustAnswerRecord) { r.Parts[0].Standing = "0.90" },
		func(r *TrustAnswerRecord) { r.Parts[0].BoundedBy = TrustAnswerRecordSubject{} },
		func(r *TrustAnswerRecord) { r.Parts[0].NotChecked = nil },
		func(r *TrustAnswerRecord) { r.Parts[0].NotChecked = []TrustAnswerRecordNotChecked{} },
		func(r *TrustAnswerRecord) { r.Parts[0].RuleVersion = "" },
		func(r *TrustAnswerRecord) { r.Figures[0].Value = "0.20" },
		func(r *TrustAnswerRecord) { r.Figures[0].BoundedBy = TrustAnswerRecordSubject{} },
		func(r *TrustAnswerRecord) { r.Figures[0].NotChecked = nil },
		func(r *TrustAnswerRecord) { r.Figures[0].NotChecked = []TrustAnswerRecordNotChecked{} },
		func(r *TrustAnswerRecord) { r.Figures[0].RuleVersion = "" },
	}
	for i, breakIt := range breaks {
		r := allowedTrustAnswerRecord()
		breakIt(&r)
		err := CheckTrustAnswerRecord(r)
		if err == nil {
			t.Fatalf("case %d was accepted, want it refused", i)
		}
		if strings.Contains(err.Error(), r.Personal.Principal) {
			t.Fatalf("case %d: the refusal %q repeats the principal", i, err.Error())
		}
	}
}

// The check is pure: it does not change the value it is given, whether it
// accepts the record or refuses it, and it gives the same result each time.
func TestTrustAnswerRecordCheckDoesNotChangeTheValueItIsGiven(t *testing.T) {
	cases := []struct {
		name    string
		breakIt func(r *TrustAnswerRecord)
	}{
		{"accepted", func(r *TrustAnswerRecord) {}},
		{"refused for its decision", func(r *TrustAnswerRecord) { r.Decision = "permit" }},
		{"refused for a standing", func(r *TrustAnswerRecord) { r.Parts[1].Standing = " 0.9 " }},
		{"refused for a valued standing's bounding part", func(r *TrustAnswerRecord) { r.Parts[0].BoundedBy.ID = " " }},
		{"refused for what was not checked beside a valued standing", func(r *TrustAnswerRecord) {
			r.Parts[3].NotChecked = []TrustAnswerRecordNotChecked{}
		}},
		{"refused for a valued standing's rule version", func(r *TrustAnswerRecord) { r.Parts[4].RuleVersion = "" }},
		{"refused for a figure's bounding part", func(r *TrustAnswerRecord) { r.Figures[0].BoundedBy.ID = " " }},
		{"refused for what was not checked", func(r *TrustAnswerRecord) {
			r.Figures[0].NotChecked = []TrustAnswerRecordNotChecked{{What: " "}}
		}},
		{"refused for an unknown part left out of what was not checked", func(r *TrustAnswerRecord) {
			r.Figures[0].NotChecked = []TrustAnswerRecordNotChecked{}
		}},
		{"refused for a figure's rule version", func(r *TrustAnswerRecord) { r.Figures[0].RuleVersion = " " }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			given := allowedTrustAnswerRecord()
			c.breakIt(&given)
			// A second record, built the same way, shares no slice and no
			// pointer with the one that is checked.
			before := allowedTrustAnswerRecord()
			c.breakIt(&before)

			first := CheckTrustAnswerRecord(given)
			second := CheckTrustAnswerRecord(given)

			if !reflect.DeepEqual(given, before) {
				t.Fatalf("the check changed the record:\n got %+v\nwant %+v", given, before)
			}
			if (first == nil) != (second == nil) || (first != nil && first.Error() != second.Error()) {
				t.Fatalf("the check gave two results for one record: %v, then %v", first, second)
			}
		})
	}
}

// Section 5.24: the signed bytes of an audit record hold no floating point
// number. So no member of the answer record is one, however deep.
func TestTrustAnswerRecordHoldsNoFloatingPointNumber(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(path string, typ reflect.Type)
	walk = func(path string, typ reflect.Type) {
		if seen[typ] {
			return
		}
		seen[typ] = true
		switch typ.Kind() {
		case reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
			t.Errorf("%s is a floating point number (%s)", path, typ)
		case reflect.Interface:
			t.Errorf("%s is an interface (%s), which could hold a floating point number", path, typ)
		case reflect.Pointer, reflect.Slice, reflect.Array:
			walk(path+"[]", typ.Elem())
		case reflect.Map:
			walk(path+"[key]", typ.Key())
			walk(path+"[value]", typ.Elem())
		case reflect.Struct:
			if typ == reflect.TypeOf(time.Time{}) {
				return
			}
			for i := 0; i < typ.NumField(); i++ {
				walk(path+"."+typ.Field(i).Name, typ.Field(i).Type)
			}
		}
	}
	walk("TrustAnswerRecord", reflect.TypeOf(TrustAnswerRecord{}))
}

// Section 8 puts three things beside a figure in the answer record: the part
// that bounded it, what was not checked and the version of the rule. It puts
// the party that computed or verified a figure in a credential, not in the
// answer record. This test holds the figure to those members, so that a new
// one is a decision and not an accident.
func TestTrustAnswerRecordFigureHoldsTheThreeAndNoVouchingParty(t *testing.T) {
	typ := reflect.TypeOf(TrustAnswerRecordFigure{})
	var got []string
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, typ.Field(i).Name)
	}
	want := []string{"Value", "BoundedBy", "NotChecked", "RuleVersion"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the figure of an answer record has the members %v, want %v", got, want)
	}
}

// The principal has one place in the record: the part that can be erased.
func TestTrustAnswerRecordKeepsThePrincipalOnlyInThePartThatCanBeErased(t *testing.T) {
	written, err := json.Marshal(allowedTrustAnswerRecord())
	if err != nil {
		t.Fatalf("writing the record: %v", err)
	}
	var loose map[string]json.RawMessage
	if err := json.Unmarshal(written, &loose); err != nil {
		t.Fatalf("reading the record loosely: %v", err)
	}
	const principal = "principal-u"
	for member, raw := range loose {
		holds := strings.Contains(string(raw), principal)
		if member == "personal" && !holds {
			t.Errorf("the personal part does not hold the principal: %s", raw)
		}
		if member != "personal" && holds {
			t.Errorf("the member %q holds the principal outside the part that can be erased: %s", member, raw)
		}
	}
	if _, ok := loose["personal"]; !ok {
		t.Fatalf("the written record has no personal part: %s", written)
	}
}
