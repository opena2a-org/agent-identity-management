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
type TrustAnswerRecordPart struct {
	Subject  TrustAnswerRecordSubject  `json:"subject"`
	Standing TrustAnswerRecordStanding `json:"standing"`
	Evidence []string                  `json:"evidence"`
}

// TrustAnswerRecordFigure is a figure as the record keeps it. Section 5.23: a
// figure never travels alone. Beside it the record holds the part that
// bounded it, what was not checked and the version of the rule that made it.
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
	// verify itself. A list with no entry says that nothing was left
	// unchecked. A figure with no list at all (nil) lacks it.
	NotChecked []string `json:"notChecked"`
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
	// TrustAnswerRecordRuleFigureBoundingPart: a figure has with it the part
	// that bounded it (section 5.23, row 12).
	TrustAnswerRecordRuleFigureBoundingPart TrustAnswerRecordRule = "figure-has-the-part-that-bounded-it"
	// TrustAnswerRecordRuleFigureNotChecked: a figure has with it what was
	// not checked (section 5.23, row 12).
	TrustAnswerRecordRuleFigureNotChecked TrustAnswerRecordRule = "figure-has-what-was-not-checked"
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
// part in order, then each figure in order.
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

	for i, part := range r.Parts {
		s := part.Standing
		if s != TrustAnswerRecordStandingUnknown && s != TrustAnswerRecordStandingRevoked && !isTrustAnswerRecordValue(string(s)) {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleStandingText,
				Detail: fmt.Sprintf("part %d has the standing %q, which is not unknown, revoked or a value from 0 to 1 in the fixed form", i, string(s)),
			}
		}
	}

	for i, figure := range r.Figures {
		if !isTrustAnswerRecordValue(string(figure.Value)) {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleStandingText,
				Detail: fmt.Sprintf("figure %d has the value %q, which is not a value from 0 to 1 in the fixed form", i, string(figure.Value)),
			}
		}
		if strings.TrimSpace(figure.BoundedBy.Kind) == "" || strings.TrimSpace(figure.BoundedBy.ID) == "" {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleFigureBoundingPart,
				Detail: fmt.Sprintf("figure %d does not name the part that bounded it by kind and identifier", i),
			}
		}
		if figure.NotChecked == nil {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleFigureNotChecked,
				Detail: fmt.Sprintf("figure %d has no list of what was not checked", i),
			}
		}
		for j, entry := range figure.NotChecked {
			if strings.TrimSpace(entry) == "" {
				return &TrustAnswerRecordRefusal{
					Rule:   TrustAnswerRecordRuleFigureNotChecked,
					Detail: fmt.Sprintf("figure %d has an entry %d of what was not checked that names nothing", i, j),
				}
			}
		}
		if strings.TrimSpace(figure.RuleVersion) == "" {
			return &TrustAnswerRecordRefusal{
				Rule:   TrustAnswerRecordRuleFigureRuleVersion,
				Detail: fmt.Sprintf("figure %d does not name the version of the rule that made it", i),
			}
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
