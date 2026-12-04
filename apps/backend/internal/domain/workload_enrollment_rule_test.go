package domain

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// workloadTestKeySet returns a JWK Set holding one public key made for the test.
func workloadTestKeySet(t *testing.T) json.RawMessage {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating a key: %v", err)
	}
	return json.RawMessage(fmt.Sprintf(`{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"test-key","x":%q}]}`,
		base64.RawURLEncoding.EncodeToString(pub)))
}

func validWorkloadEnrollmentRule(t *testing.T) *WorkloadEnrollmentRule {
	t.Helper()
	owner := uuid.New()
	return &WorkloadEnrollmentRule{
		OrganizationID: uuid.New(),
		Name:           "test",
		Issuer:         "https://tokens.example.test",
		TenantClaim:    "org_id",
		TenantValue:    "acme",
		KeySet:         workloadTestKeySet(t),
		OwnerUserID:    &owner,
		Source:         WorkloadEnrollmentSourceAdmin,
		Enabled:        true,
	}
}

func TestWorkloadEnrollmentRuleValidate_AcceptsAPublicKeySet(t *testing.T) {
	if err := validWorkloadEnrollmentRule(t).Validate(); err != nil {
		t.Fatalf("a rule with a tenant claim and a public key set was refused: %v", err)
	}
}

func TestWorkloadEnrollmentRuleValidate_MissingTenantClaimText(t *testing.T) {
	const want = "A workload enrolment rule needs a claim that names your organisation at its issuer. Without it, any tenant of that issuer could enrol here."
	rule := validWorkloadEnrollmentRule(t)
	rule.TenantClaim = ""
	err := rule.Validate()
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want exactly %q", err, want)
	}
}

func TestWorkloadEnrollmentRuleValidate_Refusals(t *testing.T) {
	many := make([]string, MaxWorkloadEnrollmentCapabilities+1)
	for i := range many {
		many[i] = fmt.Sprintf("capability-%d", i)
	}
	big := json.RawMessage(`{"keys":[{"kty":"OKP","x":"` + strings.Repeat("A", MaxWorkloadEnrollmentKeySetBytes) + `"}]}`)
	cases := map[string]func(r *WorkloadEnrollmentRule){
		"empty tenant value": func(r *WorkloadEnrollmentRule) { r.TenantValue = "" },
		"empty key set":      func(r *WorkloadEnrollmentRule) { r.KeySet = nil },
		"no keys":            func(r *WorkloadEnrollmentRule) { r.KeySet = json.RawMessage(`{"keys":[]}`) },
		"not a key set":      func(r *WorkloadEnrollmentRule) { r.KeySet = json.RawMessage(`[1,2`) },
		"private member d": func(r *WorkloadEnrollmentRule) {
			r.KeySet = json.RawMessage(`{"keys":[{"kty":"OKP","crv":"Ed25519","x":"AAAA","d":"BBBB"}]}`)
		},
		"private member qi": func(r *WorkloadEnrollmentRule) {
			r.KeySet = json.RawMessage(`{"keys":[{"kty":"RSA","n":"AAAA","e":"AQAB","qi":"BBBB"}]}`)
		},
		"symmetric key": func(r *WorkloadEnrollmentRule) {
			r.KeySet = json.RawMessage(`{"keys":[{"kty":"oct","k":"SECRETVALUE"}]}`)
		},
		"key set too large":     func(r *WorkloadEnrollmentRule) { r.KeySet = big },
		"too many capabilities": func(r *WorkloadEnrollmentRule) { r.Capabilities = many },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			rule := validWorkloadEnrollmentRule(t)
			mutate(rule)
			err := rule.Validate()
			if err == nil {
				t.Fatal("the rule was accepted")
			}
			for _, leak := range []string{"SECRETVALUE", "BBBB", "AAAA"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("the error repeats a member of the key set (error is %d bytes)", len(err.Error()))
				}
			}
		})
	}
}
