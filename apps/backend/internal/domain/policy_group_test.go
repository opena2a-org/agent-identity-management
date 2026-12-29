package domain

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

var (
	placementOrg        = uuid.MustParse("11111111-1111-4111-8111-111111111111")
	placementOtherOrg   = uuid.MustParse("22222222-2222-4222-8222-222222222222")
	placementGroupA     = uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	placementGroupB     = uuid.MustParse("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	placementGroupC     = uuid.MustParse("cccccccc-cccc-4ccc-8ccc-cccccccccccc")
	placementRuleFirst  = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	placementRuleSecond = uuid.MustParse("00000000-0000-4000-8000-000000000002")
	placementRuleThird  = uuid.MustParse("00000000-0000-4000-8000-000000000003")
)

// placementRule returns an enabled rule of placementOrg on the type of the
// agent.
func placementRule(id uuid.UUID, agentType AgentType, group uuid.UUID, position int) *PlacementRule {
	return &PlacementRule{
		ID:             id,
		OrganizationID: placementOrg,
		Field:          PlacementFieldAgentType,
		Value:          string(agentType),
		GroupID:        group,
		Position:       position,
		Revision:       1,
		Enabled:        true,
	}
}

func placementAgent(agentType AgentType) PlacementSubject {
	return PlacementSubject{OrganizationID: placementOrg, AgentType: agentType}
}

// permutations returns every order of rules.
func permutations(rules []*PlacementRule) [][]*PlacementRule {
	if len(rules) <= 1 {
		return [][]*PlacementRule{append([]*PlacementRule(nil), rules...)}
	}
	var out [][]*PlacementRule
	for i := range rules {
		rest := make([]*PlacementRule, 0, len(rules)-1)
		rest = append(rest, rules[:i]...)
		rest = append(rest, rules[i+1:]...)
		for _, tail := range permutations(rest) {
			out = append(out, append([]*PlacementRule{rules[i]}, tail...))
		}
	}
	return out
}

func TestPolicyGroupPlacementByAgentType(t *testing.T) {
	rule := placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 1)
	rules := []*PlacementRule{rule}

	got := PlacePolicyGroup(placementAgent(AgentTypeCustom), rules)
	if !got.Matched {
		t.Fatal("an agent of the type the rule names was not placed")
	}
	if got.GroupID != placementGroupA {
		t.Errorf("group = %s, want the rule's group %s", got.GroupID, placementGroupA)
	}
	if !reflect.DeepEqual(got.Rule, *rule) {
		t.Errorf("rule = %+v, want the rule that chose, %+v", got.Rule, *rule)
	}

	if other := PlacePolicyGroup(placementAgent(AgentTypeClaude), rules); other.Matched {
		t.Errorf("an agent of another type was placed in %s", other.GroupID)
	}
}

// The organisation is not a value a rule compares: a rule and the agents it
// reads are always of one organisation.
func TestPolicyGroupPlacementByOrganisation(t *testing.T) {
	own := placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 2)
	foreign := placementRule(placementRuleSecond, AgentTypeCustom, placementGroupB, 1)
	foreign.OrganizationID = placementOtherOrg
	rules := []*PlacementRule{foreign, own}

	got := PlacePolicyGroup(placementAgent(AgentTypeCustom), rules)
	if !got.Matched || got.GroupID != placementGroupA || got.Rule.ID != placementRuleFirst {
		t.Errorf("placement = %+v, want the group of the rule of the agent's own organisation, though the other rule stands first", got)
	}

	if only := PlacePolicyGroup(placementAgent(AgentTypeCustom), []*PlacementRule{foreign}); only.Matched {
		t.Errorf("a rule of another organisation placed the agent in %s", only.GroupID)
	}

	// An agent with no organisation is not placed by a rule with none.
	orphan := placementRule(placementRuleThird, AgentTypeCustom, placementGroupC, 1)
	orphan.OrganizationID = uuid.Nil
	if !errors.Is(orphan.Validate(), ErrPlacementRuleNoOrganization) {
		t.Errorf("Validate() = %v, want ErrPlacementRuleNoOrganization", orphan.Validate())
	}
	nobody := PlacementSubject{AgentType: AgentTypeCustom}
	if got := PlacePolicyGroup(nobody, []*PlacementRule{orphan}); got.Matched {
		t.Errorf("a rule with no organisation placed an agent with none in %s", got.GroupID)
	}
}

// The repository and the stated role are fields of later parts of the design.
// Until each is built, a rule on it is refused by its name and places nobody.
func TestPolicyGroupPlacementRepositoryAndRoleAreNotReadYet(t *testing.T) {
	for _, field := range []PlacementField{"repository", "stated_role", "organisation", "name"} {
		t.Run(string(field), func(t *testing.T) {
			rule := placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 1)
			rule.Field = field

			err := rule.Validate()
			if !errors.Is(err, ErrPlacementRuleFieldNotRead) {
				t.Fatalf("Validate() = %v, want ErrPlacementRuleFieldNotRead", err)
			}
			if !strings.Contains(err.Error(), `"`+string(field)+`"`) {
				t.Errorf("Validate() = %q, want it to name the field %q", err, field)
			}
			if got := PlacePolicyGroup(placementAgent(AgentTypeCustom), []*PlacementRule{rule}); got.Matched {
				t.Errorf("a rule on the field %q placed the agent in %s", field, got.GroupID)
			}
		})
	}
}

// The design has one order, by position, and no order between kinds of field:
// the first enabled rule that holds places the agent.
func TestPolicyGroupPlacementLowestPositionPlaces(t *testing.T) {
	a := placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 10)
	b := placementRule(placementRuleSecond, AgentTypeCustom, placementGroupB, 20)
	elsewhere := placementRule(placementRuleThird, AgentTypeClaude, placementGroupC, 1)
	rules := []*PlacementRule{b, elsewhere, a}
	agent := placementAgent(AgentTypeCustom)

	if got := PlacePolicyGroup(agent, rules); !got.Matched || got.GroupID != placementGroupA || got.Rule.ID != placementRuleFirst {
		t.Errorf("placement = %+v, want the group of the lower position, %s", got, placementGroupA)
	}

	a.Position, b.Position = b.Position, a.Position
	if got := PlacePolicyGroup(agent, rules); !got.Matched || got.GroupID != placementGroupB || got.Rule.ID != placementRuleSecond {
		t.Errorf("with the positions exchanged, placement = %+v, want %s", got, placementGroupB)
	}

	b.Enabled = false
	if got := PlacePolicyGroup(agent, rules); !got.Matched || got.GroupID != placementGroupA {
		t.Errorf("with the first rule disabled, placement = %+v, want the next rule's group %s", got, placementGroupA)
	}

	a.Enabled = false
	if got := PlacePolicyGroup(agent, rules); got.Matched {
		t.Errorf("disabled rules placed the agent in %s", got.GroupID)
	}
}

func TestPolicyGroupPlacementSameAnswerOnEveryRun(t *testing.T) {
	agent := placementAgent(AgentTypeCustom)

	t.Run("distinct positions", func(t *testing.T) {
		rules := []*PlacementRule{
			placementRule(placementRuleThird, AgentTypeCustom, placementGroupC, 3),
			placementRule(placementRuleSecond, AgentTypeCustom, placementGroupB, 1),
			placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 2),
		}
		for _, order := range permutations(rules) {
			for run := 0; run < 3; run++ {
				got := PlacePolicyGroup(agent, order)
				if !got.Matched || got.GroupID != placementGroupB || got.Rule.ID != placementRuleSecond {
					t.Fatalf("placement = %+v, want the rule of position 1 in every order of the list", got)
				}
			}
		}
	})

	// A store lets no two rules share a position. A list that breaks this
	// still gives one answer, whatever its order.
	t.Run("one position", func(t *testing.T) {
		rules := []*PlacementRule{
			placementRule(placementRuleThird, AgentTypeCustom, placementGroupA, 5),
			placementRule(placementRuleFirst, AgentTypeCustom, placementGroupC, 5),
			placementRule(placementRuleSecond, AgentTypeCustom, placementGroupB, 5),
		}
		for _, order := range permutations(rules) {
			got := PlacePolicyGroup(agent, order)
			if !got.Matched || got.GroupID != placementGroupC || got.Rule.ID != placementRuleFirst {
				t.Fatalf("placement = %+v, want the rule %s in every order of the list", got, placementRuleFirst)
			}
		}
	})

	t.Run("one position and one id", func(t *testing.T) {
		rules := []*PlacementRule{
			placementRule(placementRuleFirst, AgentTypeCustom, placementGroupB, 5),
			placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 5),
		}
		for _, order := range permutations(rules) {
			if got := PlacePolicyGroup(agent, order); !got.Matched || got.GroupID != placementGroupA {
				t.Fatalf("placement = %+v, want the group %s in every order of the list", got, placementGroupA)
			}
		}
	})
}

func TestPolicyGroupPlacementNoRuleMatched(t *testing.T) {
	agent := placementAgent(AgentTypeCustom)
	cases := map[string][]*PlacementRule{
		"no list":      nil,
		"empty list":   {},
		"nil rule":     {nil},
		"another type": {placementRule(placementRuleFirst, AgentTypeClaude, placementGroupA, 1)},
		"type in other letters": {
			placementRule(placementRuleFirst, AgentType("Custom"), placementGroupA, 1),
			placementRule(placementRuleSecond, AgentType("custom "), placementGroupB, 2),
			placementRule(placementRuleThird, AgentType("cust"), placementGroupC, 3),
		},
	}
	for name, rules := range cases {
		t.Run(name, func(t *testing.T) {
			got := PlacePolicyGroup(agent, rules)
			if !reflect.DeepEqual(got, PlacementChoice{}) {
				t.Errorf("placement = %+v, want the zero PlacementChoice", got)
			}
		})
	}
}

func TestPolicyGroupPlacementRefusesEmptySelector(t *testing.T) {
	cases := map[string]func(*PlacementRule){
		"no field":          func(r *PlacementRule) { r.Field = "" },
		"no value":          func(r *PlacementRule) { r.Value = "" },
		"neither":           func(r *PlacementRule) { r.Field, r.Value = "", "" },
		"a field of spaces": func(r *PlacementRule) { r.Field = "  " },
		"a value of spaces": func(r *PlacementRule) { r.Value = " \t\n" },
		"a value, no field": func(r *PlacementRule) { r.Field = ""; r.Value = "custom" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			rule := placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 1)
			change(rule)

			if err := rule.Validate(); !errors.Is(err, ErrPlacementRuleEmptySelector) {
				t.Fatalf("Validate() = %v, want ErrPlacementRuleEmptySelector", err)
			}
			// Such a rule holds for no agent: not one of a named type, and not
			// one whose type is as empty as the rule.
			for _, agentType := range []AgentType{AgentTypeCustom, "", AgentType(rule.Value)} {
				if got := PlacePolicyGroup(placementAgent(agentType), []*PlacementRule{rule}); got.Matched {
					t.Errorf("an empty rule placed an agent of type %q in %s", agentType, got.GroupID)
				}
			}
		})
	}

	var none *PlacementRule
	if err := none.Validate(); !errors.Is(err, ErrPlacementRuleEmptySelector) {
		t.Errorf("Validate() of no rule = %v, want ErrPlacementRuleEmptySelector", err)
	}

	if err := placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 1).Validate(); err != nil {
		t.Errorf("Validate() of a whole rule = %v, want nil", err)
	}

	noGroup := placementRule(placementRuleFirst, AgentTypeCustom, uuid.Nil, 1)
	if err := noGroup.Validate(); !errors.Is(err, ErrPlacementRuleNoGroup) {
		t.Errorf("Validate() = %v, want ErrPlacementRuleNoGroup", err)
	}
	if got := PlacePolicyGroup(placementAgent(AgentTypeCustom), []*PlacementRule{noGroup}); got.Matched {
		t.Error("a rule that names no group placed the agent")
	}
}

func TestPolicyGroupPlacementChangesNeitherArgument(t *testing.T) {
	rules := []*PlacementRule{
		placementRule(placementRuleThird, AgentTypeCustom, placementGroupC, 3),
		placementRule(placementRuleFirst, AgentTypeCustom, placementGroupA, 1),
		placementRule(placementRuleSecond, AgentTypeCustom, placementGroupB, 2),
	}
	order := append([]*PlacementRule(nil), rules...)
	before := []PlacementRule{*rules[0], *rules[1], *rules[2]}

	got := PlacePolicyGroup(placementAgent(AgentTypeCustom), rules)
	got.Rule.Value = "changed"
	got.Rule.GroupID = placementGroupC

	for i := range rules {
		if rules[i] != order[i] {
			t.Errorf("rule %d of the list was moved", i)
		}
		if !reflect.DeepEqual(*rules[i], before[i]) {
			t.Errorf("rule %d = %+v, want it as it was, %+v", i, *rules[i], before[i])
		}
	}
}
