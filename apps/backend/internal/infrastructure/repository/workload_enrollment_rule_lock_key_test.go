package repository

import "testing"

// The key of an issuer, tenant claim and tenant value: the lengths keep apart
// two triples whose values joined end to end are the same text, the same
// triple always gives the same key, and one made-up triple gives the value
// written here, so a change of the function shows.
func TestWorkloadEnrollmentRuleLockKey(t *testing.T) {
	if a, b := WorkloadEnrollmentRuleLockKey("a", "bc", "d"), WorkloadEnrollmentRuleLockKey("ab", "c", "d"); a == b {
		t.Errorf(`("a", "bc", "d") and ("ab", "c", "d") give the same key %d`, a)
	}
	if a, b := WorkloadEnrollmentRuleLockKey("a", "b", ""), WorkloadEnrollmentRuleLockKey("a", "", "b"); a == b {
		t.Errorf(`("a", "b", "") and ("a", "", "b") give the same key %d`, a)
	}
	first := WorkloadEnrollmentRuleLockKey("https://tokens.example.test", "org_id", "acme")
	if again := WorkloadEnrollmentRuleLockKey("https://tokens.example.test", "org_id", "acme"); again != first {
		t.Errorf("the same three values gave %d and then %d", first, again)
	}
	const want int64 = -905551283412225495
	if first != want {
		t.Errorf("the key of the made-up triple is %d, want %d", first, want)
	}
}
