package domain

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The filter compares its issuer and its subject with an agent's outside
// identity: an agent without one passes neither, and an empty field does not
// narrow the list.
func TestAgentListFilterMatchesTheExternalIdentity(t *testing.T) {
	ruleID := uuid.New()
	enrolled := &Agent{Name: "enrolled", Status: AgentStatusVerified, ExternalIdentity: &AgentExternalIdentity{
		Issuer: "https://tokens.example.test", Subject: "job:1", EnrollmentRuleID: &ruleID,
	}}
	sibling := &Agent{Name: "sibling", Status: AgentStatusVerified, ExternalIdentity: &AgentExternalIdentity{
		Issuer: "https://tokens.example.test", Subject: "job:2", EnrollmentRuleID: &ruleID,
	}}
	registered := &Agent{Name: "registered", Status: AgentStatusVerified}
	agents := []*Agent{enrolled, sibling, registered}

	for _, tc := range []struct {
		name   string
		filter AgentListFilter
		want   []*Agent
	}{
		{"no filter", AgentListFilter{}, agents},
		{"issuer", AgentListFilter{ExternalIssuer: "https://tokens.example.test"}, []*Agent{enrolled, sibling}},
		{"issuer and subject", AgentListFilter{ExternalIssuer: "https://tokens.example.test", ExternalSubject: "job:1"}, []*Agent{enrolled}},
		{"another issuer", AgentListFilter{ExternalIssuer: "https://other.example.test", ExternalSubject: "job:1"}, []*Agent{}},
		{"a subject no agent has", AgentListFilter{ExternalIssuer: "https://tokens.example.test", ExternalSubject: "job:3"}, []*Agent{}},
		{"with a status", AgentListFilter{Status: AgentStatusRevoked, ExternalIssuer: "https://tokens.example.test"}, []*Agent{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, total := tc.filter.Page(agents, 0, 0)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, len(tc.want), total)
		})
	}
}

// An agent's own JSON does not hold its outside identity: only the agent read
// and list routes answer it, as externalIdentity.
func TestAgentJSONDoesNotHoldTheExternalIdentity(t *testing.T) {
	ruleID := uuid.New()
	raw, err := json.Marshal(&Agent{Name: "enrolled", ExternalIdentity: &AgentExternalIdentity{
		Issuer: "https://tokens.example.test", Subject: "job:1", EnrollmentRuleID: &ruleID,
	}})
	require.NoError(t, err)
	members := map[string]interface{}{}
	require.NoError(t, json.Unmarshal(raw, &members))
	assert.NotContains(t, members, "externalIdentity")
	assert.NotContains(t, string(raw), "tokens.example.test")
	assert.NotContains(t, string(raw), ruleID.String())

	identity, err := json.Marshal(AgentExternalIdentity{Issuer: "https://tokens.example.test", Subject: "job:1", EnrollmentRuleID: &ruleID})
	require.NoError(t, err)
	assert.JSONEq(t, `{"issuer": "https://tokens.example.test", "subject": "job:1", "enrollmentRuleId": "`+ruleID.String()+`"}`, string(identity))
}
