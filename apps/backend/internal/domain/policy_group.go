package domain

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// This file is the first part of docs/design/policy-groups.md: the types of
// its section 2 and the reading of placement rules of its sections 2.2 and
// 3.2. Nothing stores these types yet and no registration calls
// PlacePolicyGroup.

// PolicyGroup is a name, a set of preset policies, and who made it. It belongs
// to one organisation, and an agent is in one group at a time.
type PolicyGroup struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	// Name is unique in the organisation.
	Name        string
	Description string
	Presets     []PresetPolicy
	// MadeBy is the administrator's user id; nil for a group the server made
	// itself.
	MadeBy *uuid.UUID
	// Revision goes up by one with every change to the group or its presets.
	Revision int
	Enabled  bool
	// IsDefault marks the organisation's default group.
	IsDefault bool
}

// PresetPolicy is one policy of a group. It applies to the agents of that
// group and to no other agent. It has no scope text, because its scope is its
// group, and no priority, because within a group the strictest preset that
// applies gives the group's answer.
type PresetPolicy struct {
	ID                uuid.UUID
	GroupID           uuid.UUID
	PolicyType        PolicyType
	EnforcementAction EnforcementAction
	SeverityThreshold AlertSeverity
	Rules             map[string]interface{}
	Enabled           bool
}

// PlacementField names the one field of a new agent that a placement rule
// reads. The list is closed: Validate refuses a field that is not on it.
type PlacementField string

const (
	// PlacementFieldAgentType is the type of the agent, as the registering
	// side states it. It is the only field read so far; the design's other
	// fields are added to this list by the work that builds each of them.
	PlacementFieldAgentType PlacementField = "agent_type"
)

// ErrPlacementRuleEmptySelector is returned by Validate for a rule that names
// no field or no value. Such a rule would hold for every agent; an agent that
// no rule matches is placed by the organisation's default group instead.
var ErrPlacementRuleEmptySelector = errors.New(
	"a placement rule needs a field and a value: a rule with neither would place every agent")

// ErrPlacementRuleFieldNotRead is returned by Validate, wrapped with the
// field's name, for a rule on a field that is not on the list of
// PlacementField.
var ErrPlacementRuleFieldNotRead = errors.New("a placement rule cannot read this field")

// ErrPlacementRuleNoOrganization is returned by Validate for a rule that
// belongs to no organisation.
var ErrPlacementRuleNoOrganization = errors.New("a placement rule belongs to one organisation")

// ErrPlacementRuleNoGroup is returned by Validate for a rule that names no
// group to place in.
var ErrPlacementRuleNoGroup = errors.New("a placement rule names the group it places in")

// PlacementRule reads one field of a new agent and names the group for it. A
// rule has one condition, and it reads only agents of its own organisation.
type PlacementRule struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	// Field and Value are the rule's one condition. The value is compared
	// exactly.
	Field PlacementField
	Value string
	// GroupID is the group the rule places in, a group of the same
	// organisation.
	GroupID uuid.UUID
	// Position orders the rules of an organisation, the lowest first. No two
	// rules of an organisation share one.
	Position int
	Revision int
	Enabled  bool
	// MadeBy is the administrator who wrote the rule.
	MadeBy *uuid.UUID
}

// Validate refuses a rule that could not be read as one condition of one
// organisation for one group: an empty field or value, a field that is not on
// the list of PlacementField, no organisation, or no group.
func (r *PlacementRule) Validate() error {
	if r == nil {
		return ErrPlacementRuleEmptySelector
	}
	if strings.TrimSpace(string(r.Field)) == "" || strings.TrimSpace(r.Value) == "" {
		return ErrPlacementRuleEmptySelector
	}
	switch r.Field {
	case PlacementFieldAgentType:
	default:
		return fmt.Errorf("%w: %q", ErrPlacementRuleFieldNotRead, string(r.Field))
	}
	if r.OrganizationID == uuid.Nil {
		return ErrPlacementRuleNoOrganization
	}
	if r.GroupID == uuid.Nil {
		return ErrPlacementRuleNoGroup
	}
	return nil
}

// holdsFor reports whether the rule's condition is true of the agent. It is
// asked only of a rule that Validate accepts.
func (r *PlacementRule) holdsFor(agent PlacementSubject) bool {
	if r.OrganizationID != agent.OrganizationID {
		return false
	}
	switch r.Field {
	case PlacementFieldAgentType:
		return r.Value == string(agent.AgentType)
	default:
		return false
	}
}

// before reports whether r is read before other: by position, the lowest
// first. Two rules of one organisation never share a position, so for the
// rules of a store that is the whole order. For a list that breaks this, the
// rule's id and then its group decide, so that the answer never depends on
// the order of the list.
func (r *PlacementRule) before(other *PlacementRule) bool {
	if r.Position != other.Position {
		return r.Position < other.Position
	}
	if c := bytes.Compare(r.ID[:], other.ID[:]); c != 0 {
		return c < 0
	}
	return bytes.Compare(r.GroupID[:], other.GroupID[:]) < 0
}

// PlacementSubject is what a placement rule may read of a new agent.
type PlacementSubject struct {
	// OrganizationID is the organisation the agent is made in. The caller
	// takes it from the sign-in or the enrolment rule, never from the request.
	OrganizationID uuid.UUID
	// AgentType is the type the registration states.
	AgentType AgentType
}

// PlacementChoice is the answer of PlacePolicyGroup. Its zero value means
// that no rule matched.
type PlacementChoice struct {
	// Matched is true when a rule placed the agent. When it is false the other
	// members are empty, and the agent is for the organisation's default
	// group, which the caller holds.
	Matched bool
	// GroupID is the group the agent is placed in.
	GroupID uuid.UUID
	// Rule is a copy of the rule that chose the group.
	Rule PlacementRule
}

// PlacePolicyGroup reads the rules for one new agent and returns the group of
// the first rule that holds, with that rule. The rules are read from the
// lowest position up, whatever the order of the list. A rule that is disabled,
// that Validate refuses, or that belongs to another organisation places
// nobody. When no rule holds, the answer is the zero PlacementChoice.
//
// It reads nothing but its arguments and changes neither of them.
func PlacePolicyGroup(agent PlacementSubject, rules []*PlacementRule) PlacementChoice {
	var first *PlacementRule
	for _, rule := range rules {
		if rule == nil || !rule.Enabled || rule.Validate() != nil || !rule.holdsFor(agent) {
			continue
		}
		if first == nil || rule.before(first) {
			first = rule
		}
	}
	if first == nil {
		return PlacementChoice{}
	}
	return PlacementChoice{Matched: true, GroupID: first.GroupID, Rule: *first}
}
