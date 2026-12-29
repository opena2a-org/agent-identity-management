package domain

import (
	"fmt"
	"strings"
	"time"
)

// The answer record: the record of one answer the server gave about an
// agent's trust. docs/design/trust.md is the ruling these types follow:
// section 5.24 (the answer record), section 5.23 (who vouches for a figure),
// the rows of section 8 that begin "Answer record" and "A figure in the
// answer record", the row of section 6.2 that begins "The answer record is an
// audit record", and row 12 of the build order.
//
// These types are what an answer record says. They are not a record type of
// their own: section 5.24 has the record written through the audit record the
// server has, and makes no new one. So the place in the organisation's chain
// and the signature with the deployment's record key are held by that record,
// and nothing here repeats them. Nothing here is stored, served or read by
// other code yet.
//
// The signed bytes of an audit record hold no floating point number, so no
// member of these types is one. A standing and a figure are text.

// TrustAnswerRecordDecision is the decision of an answer. Section 5.6: the
// decision is one of three.
type TrustAnswerRecordDecision string

const (
	// TrustAnswerRecordDecisionRefuse: a part is revoked, or the value is
	// below the limit.
	TrustAnswerRecordDecisionRefuse TrustAnswerRecordDecision = "refuse"
	// TrustAnswerRecordDecisionAllow: the value is at or above the limit.
	TrustAnswerRecordDecisionAllow TrustAnswerRecordDecision = "allow"
	// TrustAnswerRecordDecisionAsk: ask a person, where policy says that an
	// act of this risk, below the limit, may be approved by hand.
	TrustAnswerRecordDecisionAsk TrustAnswerRecordDecision = "ask"
)

// TrustAnswerRecordStanding is a standing as the record holds it: text of one
// fixed form (section 5.24). Section 5.5 gives a standing three shapes, and
// each has one text:
//
//   - "unknown", when there is no evidence;
//   - "revoked", when a revocation in force names the subject;
//   - a value from 0 to 1, written as "0", as "1", or as "0." followed by
//     digits that do not end in 0.
//
// So one value has one text: "0.2" is a standing, and "0.20", ".2", "2e-1"
// and "1.0" are not. The page says the form is fixed and does not write it
// out; this is the form its own examples use.
type TrustAnswerRecordStanding string

const (
	// TrustAnswerRecordStandingUnknown is the standing of a subject with no
	// evidence.
	TrustAnswerRecordStandingUnknown TrustAnswerRecordStanding = "unknown"
	// TrustAnswerRecordStandingRevoked is the standing of a subject that a
	// revocation in force names.
	TrustAnswerRecordStandingRevoked TrustAnswerRecordStanding = "revoked"
)

// TrustAnswerRecordSubject names one subject as section 5.1 does: by its kind
// and its exact identifier.
type TrustAnswerRecordSubject struct {
	// Kind is the kind of subject, such as an agent, a skill or a tool
	// server.
	Kind string `json:"kind"`
	// ID is the exact identifier of the subject: an id or a digest.
	ID string `json:"id"`
}

// TrustAnswerRecordPart is one part of an answer: a subject, its standing as
// text, and the evidence that standing rests on, each piece by its
// identifier.
//
// Section 5.23: a figure is the number of ruling 8, or any value of a
// standing. So a part whose standing is a value holds a figure, and that
// figure does not travel alone either: the part has with it the part that
// bounded the value, what was not checked and the version of the rule that
// made it, held to the same rules as the three beside a
// TrustAnswerRecordFigure. A part whose standing is unknown or revoked holds
// no figure, and needs none of the three.
//
// The page does not say which part bounds the value of a standing that no
// other part lowered. The check asks that a part is named, and does not ask
// which.
type TrustAnswerRecordPart struct {
	Subject  TrustAnswerRecordSubject  `json:"subject"`
	Standing TrustAnswerRecordStanding `json:"standing"`
	Evidence []string                  `json:"evidence"`
	// BoundedBy is the part that bounded the value of the standing.
	BoundedBy TrustAnswerRecordSubject `json:"boundedBy,omitzero"`
	// NotChecked lists what was not checked, as beside a figure: every part
	// of the record that is unknown has an entry in it. A valued standing
	// with no list at all (nil) lacks it.
	NotChecked []TrustAnswerRecordNotChecked `json:"notChecked,omitzero"`
	// RuleVersion is the version of the rule that made the value of the
	// standing.
	RuleVersion string `json:"ruleVersion,omitempty"`
}

// TrustAnswerRecordNotChecked is one entry of what was not checked beside a
// figure. Section 5.23: what was not checked is every part that is unknown,
// every facet that is not proven, and everything the signer did not verify
// itself.
//
// An unknown part is named as a part is named everywhere else in the record,
// by its subject, so that the check can hold the list to the parts of the
// record. The record holds no facet and cannot tell what a signer verified,
// so those two are said in words and the check asks only that an entry names
// something.
type TrustAnswerRecordNotChecked struct {
	// Part is the part that is unknown, when the entry is about one.
	Part *TrustAnswerRecordSubject `json:"part,omitempty"`
	// What says what was not checked when the entry is not about a part: a
	// facet that is not proven, or a thing the signer did not verify itself.
	What string `json:"what,omitempty"`
}

// TrustAnswerRecordFigure is a figure as the record keeps it. Section 5.23: a
// figure never travels alone. Beside it the record holds the part that
// bounded it, what was not checked and the version of the rule that made it.
//
// This type holds the number of ruling 8. The other figure of section 5.23,
// a value of a standing, sits in its TrustAnswerRecordPart with the same
// three beside it.
//
// The record does not name a party that vouches for the figure. The page puts
// that party in a credential (row 50), not here: an answer record is signed
// as a whole with the deployment's record key, by the server that computed
// the answer.
type TrustAnswerRecordFigure struct {
	// Value is the figure, as text of the fixed form of a standing's value.
	Value TrustAnswerRecordStanding `json:"value"`
	// BoundedBy is the part that bounded the figure.
	BoundedBy TrustAnswerRecordSubject `json:"boundedBy"`
	// NotChecked lists what was not checked: every part that is unknown,
	// every facet that is not proven, and everything the signer did not
	// verify itself. Every part of the record whose standing is unknown has
	// an entry here that names it. A list with no entry says that nothing
	// was left unchecked, and so it is allowed only in a record with no
	// unknown part. A figure with no list at all (nil) lacks it.
	NotChecked []TrustAnswerRecordNotChecked `json:"notChecked"`
	// RuleVersion is the version of the rule that made the figure.
	RuleVersion string `json:"ruleVersion"`
}

// TrustAnswerRecordQuestion is the question an answer was given to, without
// its principal. Section 5.6: the question names an agent, an act, a place, a
// time and a principal. The default question is asked without an act, and
// then Act is empty.
type TrustAnswerRecordQuestion struct {
	Agent string    `json:"agent"`
	Act   string    `json:"act,omitempty"`
	Place string    `json:"place"`
	Time  time.Time `json:"time"`
}

// TrustAnswerRecordPersonal is the part of an answer record that can be
// erased. Section 5.24: a personal field sits in a part of the record that
// can be erased, and the principal sits there.
type TrustAnswerRecordPersonal struct {
	// Principal is the person or organisation the act is done for.
	Principal string `json:"principal"`
}

// TrustAnswerRecord is what the record of one answer says: the question, the
// decision, the parts with the evidence they name, and each figure with what
// travels beside it. It is kept in the organisation's database and never in
// the registry.
type TrustAnswerRecord struct {
	Question TrustAnswerRecordQuestion `json:"question"`
	Decision TrustAnswerRecordDecision `json:"decision"`
	Parts    []TrustAnswerRecordPart   `json:"parts"`
	Figures  []TrustAnswerRecordFigure `json:"figures"`
	// Personal is the part that can be erased. It is nil once it has been
	// erased, and the rest of the record stands as it was.
	Personal *TrustAnswerRecordPersonal `json:"personal,omitempty"`
}

// TrustAnswerRecordRule names one rule of the page that a record is checked
// against.
type TrustAnswerRecordRule string

const (
	// TrustAnswerRecordRuleDecision: the decision is one of three
	// (section 5.6).
	TrustAnswerRecordRuleDecision TrustAnswerRecordRule = "decision-is-one-of-three"
	// TrustAnswerRecordRuleStandingText: a standing is written as text of one
	// fixed form, and so is a figure (section 5.24).
	TrustAnswerRecordRuleStandingText TrustAnswerRecordRule = "standing-is-text-of-the-fixed-form"
	// The four rules that follow hold every figure of the record: each
	// TrustAnswerRecordFigure, and each part whose standing is a value.

	// TrustAnswerRecordRuleFigureBoundingPart: a figure has with it the part
	// that bounded it (section 5.23, row 12).
	TrustAnswerRecordRuleFigureBoundingPart TrustAnswerRecordRule = "figure-has-the-part-that-bounded-it"
	// TrustAnswerRecordRuleFigureNotChecked: a figure has with it what was
	// not checked (section 5.23, row 12).
	TrustAnswerRecordRuleFigureNotChecked TrustAnswerRecordRule = "figure-has-what-was-not-checked"
	// TrustAnswerRecordRuleNotCheckedUnknownParts: what was not checked
	// beside a figure is every part that is unknown (section 5.23). A list
	// that leaves out an unknown part of the record is refused.
	TrustAnswerRecordRuleNotCheckedUnknownParts TrustAnswerRecordRule = "what-was-not-checked-names-every-unknown-part"
	// TrustAnswerRecordRuleFigureRuleVersion: a figure has with it the
	// version of the rule that made it (section 5.23, row 12).
	TrustAnswerRecordRuleFigureRuleVersion TrustAnswerRecordRule = "figure-has-the-version-of-its-rule"
)

// TrustAnswerRecordRefusal is the error CheckTrustAnswerRecord returns. It
// names the rule that refused the record and where in the record it failed.
// It never repeats the principal.
type TrustAnswerRecordRefusal struct {
	Rule   TrustAnswerRecordRule
	Detail string
}

func (e *TrustAnswerRecordRefusal) Error() string {
	return fmt.Sprintf("trust answer record refused by the rule %s: %s", e.Rule, e.Detail)
}

// CheckTrustAnswerRecord checks a record against the rules the page states
// for it and returns nil for a record the page allows. A record the page does
// not allow is refused with a *TrustAnswerRecordRefusal that names the rule,
// and the first rule that fails is the one named: the decision, then each
// part in order, then each figure in order. Within a part the order is the
// text of its standing and then, when the standing is a value, what travels
// beside it. Within a figure the order is its value and then what travels
// beside it. What travels beside a value is checked in this order: the part
// that bounded it, its list of what was not checked, the unknown parts that
// list must name, and the version of its rule.
//
// The check is pure. It reads the record and changes nothing in it, and the
// same record always gets the same result.
//
// It does not check the chain or the signature. A record changed after the
// fact fails the check of its chain, and that check belongs to the audit
// record the answer is written through.
func CheckTrustAnswerRecord(r TrustAnswerRecord) error {
	switch r.Decision {
	case TrustAnswerRecordDecisionRefuse, TrustAnswerRecordDecisionAllow, TrustAnswerRecordDecisionAsk:
	default:
		return &TrustAnswerRecordRefusal{
			Rule:   TrustAnswerRecordRuleDecision,
			Detail: fmt.Sprintf("the decision %q is not refuse, allow or ask", string(r.Decision)),
		}
	}

	// The parts whose standing is unknown, in the order of the record. What
	// was not checked beside a figure names each of them.
	var unknown []TrustAnswerRecordSubject
	for _, part := range r.Parts {
		if part.Standing == TrustAnswerRecordStandingUnknown {
			unknown = append(unknown, part.Subject)
		}
	}

	for i, part := range r.Parts {
		s := part.Standing
		if s == TrustAnswerRecordStandingUnknown || s == TrustAnswerRecordStandingRevoked {
			continue
		}
		if !isTrustAnswerRecordValue(string(s)) {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleStandingText,
				Detail: fmt.Sprintf("part %d has the standing %q, which is not unknown, revoked or a value from 0 to 1 in the fixed form", i, string(s)),
			}
		}
		// A value of a standing is a figure (section 5.23).
		if refusal := checkTrustAnswerRecordBeside(fmt.Sprintf("the valued standing of part %d", i), part.BoundedBy, part.NotChecked, part.RuleVersion, unknown); refusal != nil {
			return refusal
		}
	}

	for i, figure := range r.Figures {
		if !isTrustAnswerRecordValue(string(figure.Value)) {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleStandingText,
				Detail: fmt.Sprintf("figure %d has the value %q, which is not a value from 0 to 1 in the fixed form", i, string(figure.Value)),
			}
		}
		if refusal := checkTrustAnswerRecordBeside(fmt.Sprintf("figure %d", i), figure.BoundedBy, figure.NotChecked, figure.RuleVersion, unknown); refusal != nil {
			return refusal
		}
	}

	return nil
}

// checkTrustAnswerRecordBeside checks the three things that travel beside a
// figure (section 5.23): the part that bounded it, what was not checked and
// the version of the rule that made it. which says whose they are, for the
// refusal. unknown is every part of the record whose standing is unknown, and
// each of them has to be named in what was not checked.
func checkTrustAnswerRecordBeside(which string, boundedBy TrustAnswerRecordSubject, notChecked []TrustAnswerRecordNotChecked, ruleVersion string, unknown []TrustAnswerRecordSubject) *TrustAnswerRecordRefusal {
	if strings.TrimSpace(boundedBy.Kind) == "" || strings.TrimSpace(boundedBy.ID) == "" {
		return &TrustAnswerRecordRefusal{
			Rule:   TrustAnswerRecordRuleFigureBoundingPart,
			Detail: fmt.Sprintf("%s does not name the part that bounded it by kind and identifier", which),
		}
	}
	if notChecked == nil {
		return &TrustAnswerRecordRefusal{
			Rule:   TrustAnswerRecordRuleFigureNotChecked,
			Detail: fmt.Sprintf("%s has no list of what was not checked", which),
		}
	}
	for j, entry := range notChecked {
		if entry.Part == nil && strings.TrimSpace(entry.What) == "" {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleFigureNotChecked,
				Detail: fmt.Sprintf("%s has an entry %d of what was not checked that names nothing", which, j),
			}
		}
		if entry.Part != nil && (strings.TrimSpace(entry.Part.Kind) == "" || strings.TrimSpace(entry.Part.ID) == "") {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleFigureNotChecked,
				Detail: fmt.Sprintf("%s has an entry %d of what was not checked that does not name its part by kind and identifier", which, j),
			}
		}
	}
	for _, subject := range unknown {
		named := false
		for _, entry := range notChecked {
			if entry.Part != nil && *entry.Part == subject {
				named = true
				break
			}
		}
		if !named {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleNotCheckedUnknownParts,
				Detail: fmt.Sprintf("%s has a list of what was not checked that leaves out the unknown part %q %q", which, subject.Kind, subject.ID),
			}
		}
	}
	if strings.TrimSpace(ruleVersion) == "" {
		return &TrustAnswerRecordRefusal{
			Rule:   TrustAnswerRecordRuleFigureRuleVersion,
			Detail: fmt.Sprintf("%s does not name the version of the rule that made it", which),
		}
	}
	return nil
}

// isTrustAnswerRecordValue reports whether s is a value from 0 to 1 in the
// fixed form: "0", "1", or "0." followed by digits that do not end in 0. It
// reads the text as text and makes no floating point number of it.
func isTrustAnswerRecordValue(s string) bool {
	if s == "0" || s == "1" {
		return true
	}
	digits, ok := strings.CutPrefix(s, "0.")
	if !ok || digits == "" {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return digits[len(digits)-1] != '0'
}
