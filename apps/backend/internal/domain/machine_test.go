package domain

import (
	"crypto/sha256"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestValidMachineState(t *testing.T) {
	for _, state := range []string{MachineStateActive, MachineStateSuspended, MachineStateRemoved} {
		assert.True(t, ValidMachineState(state), state)
	}
	for _, state := range []string{"", "Active", "deleted", "pending"} {
		assert.False(t, ValidMachineState(state), state)
	}
}

func TestHashMachineEnrollmentTokenIsTheSHA256OfTheText(t *testing.T) {
	token := MachineEnrollmentTokenPrefix + "made-up-for-the-test"
	want := sha256.Sum256([]byte(token))
	assert.Equal(t, want[:], HashMachineEnrollmentToken(token))
	assert.Len(t, HashMachineEnrollmentToken(""), 32)
}

// The two messages a machine signs differ by their label, so a signature made
// to enrol never reads a policy, and each names what it is for.
func TestMachineProofMessages(t *testing.T) {
	org := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	machine := uuid.MustParse("22222222-2222-4222-8222-222222222222")

	assert.Equal(t, "aim-machine-enroll-v1\ntoken-text\nkey-text", string(MachineEnrollProofMessage("token-text", "key-text")))
	assert.Equal(t,
		"aim-machine-scan-policy-v1\n11111111-1111-4111-8111-111111111111\n22222222-2222-4222-8222-222222222222\n2026-12-27T19:00:00Z",
		string(MachinePolicyProofMessage(org, machine, "2026-12-27T19:00:00Z")))
	assert.NotEqual(t,
		MachinePolicyProofMessage(org, machine, "2026-12-27T19:00:00Z"),
		MachinePolicyProofMessage(machine, org, "2026-12-27T19:00:00Z"),
		"the organization and the machine are not interchangeable")
}

func TestEmptyScanPolicy(t *testing.T) {
	org := uuid.New()
	policy := EmptyScanPolicy(org)
	assert.Equal(t, org, policy.OrganizationID)
	assert.Equal(t, 0, policy.Version)
	assert.JSONEq(t, `[]`, string(policy.Ignores))
	assert.JSONEq(t, `[]`, string(policy.Waivers))
	assert.JSONEq(t, `{}`, string(policy.Thresholds))
	assert.True(t, policy.UpdatedAt.IsZero())
}

// The machine record is a record of an installation. This pins its fields, so
// a field about a person cannot be added without this test being read.
func TestMachineRecordHoldsOnlyTheListedFields(t *testing.T) {
	var names []string
	typ := reflect.TypeOf(Machine{})
	for i := 0; i < typ.NumField(); i++ {
		names = append(names, typ.Field(i).Name)
	}
	assert.Equal(t, []string{"ID", "OrganizationID", "PublicKey", "Name", "Tools", "FirstSeenAt", "LastSeenAt", "State"}, names)

	var toolFields []string
	typ = reflect.TypeOf(MachineTool{})
	for i := 0; i < typ.NumField(); i++ {
		toolFields = append(toolFields, typ.Field(i).Name)
	}
	assert.Equal(t, []string{"Name", "Version"}, toolFields)
}
