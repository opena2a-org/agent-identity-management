package domain

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsMachineOrNetworkAddress(t *testing.T) {
	addresses := []string{
		"10.0.0.7",
		"192.168.1.20:8443",
		"2001:db8::1",
		"[2001:db8::1]",
		"[2001:db8::1]:443",
		"fe80::1%eth0",
		"10.0.0.0/8",
		"2001:db8::/32",
		"00:1A:2B:3C:4D:5E",
		"localhost",
		"db.internal:5432",
		"http://10.0.0.7/admin",
		"https://localhost/x",
		"https://tools.example.com",
		"https://tools.example.com/",
		"  10.0.0.7  ",
	}
	for _, ref := range addresses {
		assert.Truef(t, IsMachineOrNetworkAddress(ref), "%q is an address", ref)
	}

	references := []string{
		"",
		"message 42 in thread 7",
		"notes.txt",
		"tool call 3: search_documents",
		"https://docs.example.com/guides/setup",
		uuid.NewString(),
		"step 12:30 of the plan",
		"version 1.2.3",
	}
	for _, ref := range references {
		assert.Falsef(t, IsMachineOrNetworkAddress(ref), "%q is a reference, not an address", ref)
	}
}

func TestNewViolationCause_StoresWhatWasStatedAsUnproven(t *testing.T) {
	for _, kind := range []string{
		ViolationCauseAgentPlan, ViolationCauseReadContent, ViolationCauseToolResult,
		ViolationCauseToolServer, ViolationCauseOtherAgent, ViolationCauseHumanSession,
	} {
		cause, err := NewViolationCause(kind, "  the third search result  ", nil)
		require.NoError(t, err, kind)
		assert.Equal(t, ViolationCause{Kind: kind, Ref: "the third search result", Standing: ViolationCauseUnproven}, cause)
		assert.True(t, cause.Stated())
	}
}

func TestNewViolationCause_RefusesAnUnknownKindAndAnAddress(t *testing.T) {
	_, err := NewViolationCause("network", "somewhere", nil)
	assert.ErrorIs(t, err, ErrViolationCauseRefused)

	_, err = NewViolationCause(ViolationCauseNotStated, "", nil)
	assert.ErrorIs(t, err, ErrViolationCauseRefused, "not_stated is what a record without a cause reads as, not a kind to state")

	for _, ref := range []string{"10.0.0.7", "10.0.0.0/8", "00:1A:2B:3C:4D:5E", "db.internal:5432", "2001:db8::1"} {
		_, err = NewViolationCause(ViolationCauseToolServer, ref, nil)
		assert.ErrorIsf(t, err, ErrViolationCauseRefused, "%q", ref)
	}

	long := make([]byte, MaxViolationCauseRefLength+1)
	for i := range long {
		long[i] = 'a'
	}
	_, err = NewViolationCause(ViolationCauseReadContent, string(long), nil)
	assert.True(t, errors.Is(err, ErrViolationCauseRefused))
}

func TestNewViolationCause_AnIdentityIsVerifiedOnlyByTheRequestsCredential(t *testing.T) {
	person := uuid.NewString()
	agent := uuid.NewString()
	verified := []VerifiedIdentity{
		{Kind: ViolationCauseHumanSession, ID: person},
		{Kind: ViolationCauseOtherAgent, ID: agent},
	}

	cause, err := NewViolationCause(ViolationCauseHumanSession, person, verified)
	require.NoError(t, err)
	assert.Equal(t, ViolationCauseVerified, cause.Standing)

	cause, err = NewViolationCause(ViolationCauseOtherAgent, agent, verified)
	require.NoError(t, err)
	assert.Equal(t, ViolationCauseVerified, cause.Standing)

	// Named, and not the identity the credential verified.
	cause, err = NewViolationCause(ViolationCauseHumanSession, uuid.NewString(), verified)
	require.NoError(t, err)
	assert.Equal(t, ViolationCauseUnproven, cause.Standing)

	// The verified person's id stated as an agent is not that identity.
	cause, err = NewViolationCause(ViolationCauseOtherAgent, person, verified)
	require.NoError(t, err)
	assert.Equal(t, ViolationCauseUnproven, cause.Standing)

	// A kind that names no identity is unproven whatever its reference.
	cause, err = NewViolationCause(ViolationCauseToolResult, person, verified)
	require.NoError(t, err)
	assert.Equal(t, ViolationCauseUnproven, cause.Standing)

	// Nothing verified in the request: unproven.
	cause, err = NewViolationCause(ViolationCauseHumanSession, person, nil)
	require.NoError(t, err)
	assert.Equal(t, ViolationCauseUnproven, cause.Standing)
}

// The record's JSON: a cause that was not stated reads not_stated, and the
// penalty shown is the one applied, never the deduction the rule named.
func TestCapabilityViolation_JSONShowsTheCauseAndTheAppliedPenalty(t *testing.T) {
	decode := func(v CapabilityViolation) map[string]any {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}

	none := 0.0
	monitored := decode(CapabilityViolation{ID: uuid.New(), TrustScoreImpact: -2, AppliedPenalty: &none})
	assert.Equal(t, map[string]any{"kind": ViolationCauseNotStated}, monitored["cause"])
	assert.Equal(t, float64(0), monitored["applied_penalty"])
	assert.Equal(t, float64(0), monitored["trust_score_impact"], "a named deduction that did not land is not shown")

	applied := -0.1
	blocked := decode(CapabilityViolation{
		ID:               uuid.New(),
		TrustScoreImpact: -10,
		AppliedPenalty:   &applied,
		Cause:            ViolationCause{Kind: ViolationCauseToolResult, Ref: "tool call 3", Standing: ViolationCauseUnproven},
	})
	assert.Equal(t, map[string]any{"kind": "tool_result", "ref": "tool call 3", "standing": "unproven"}, blocked["cause"])
	assert.Equal(t, -0.1, blocked["applied_penalty"])
	assert.Equal(t, float64(-10), blocked["trust_score_impact"])

	// Stopped at zero: 0.04 was all there was to take.
	clamped := -0.04
	short := decode(CapabilityViolation{ID: uuid.New(), TrustScoreImpact: -5, AppliedPenalty: &clamped})
	assert.Equal(t, float64(-4), short["trust_score_impact"])

	// Written before the penalty was recorded: not known, shown as neither.
	old := decode(CapabilityViolation{ID: uuid.New(), TrustScoreImpact: -10})
	assert.Nil(t, old["applied_penalty"])
	assert.Contains(t, old, "applied_penalty")
	assert.Equal(t, float64(0), old["trust_score_impact"])

	// A pointer marshals the same way: the list route returns pointers.
	raw, err := json.Marshal([]*CapabilityViolation{{ID: uuid.New(), TrustScoreImpact: -2, AppliedPenalty: &none}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"trust_score_impact":0`)
	assert.Contains(t, string(raw), `"cause":{"kind":"not_stated"}`)
}

func TestAppliedPenaltyBetween(t *testing.T) {
	assert.Equal(t, -0.1, AppliedPenaltyBetween(0.82, 0.72))
	assert.Equal(t, -0.05, AppliedPenaltyBetween(0.72, 0.67))
	assert.Equal(t, -0.04, AppliedPenaltyBetween(0.04, 0))
	assert.Equal(t, 0.0, AppliedPenaltyBetween(0.5, 0.5))
}
