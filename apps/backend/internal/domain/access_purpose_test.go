package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

func TestResolveAccessPurpose(t *testing.T) {
	credential := json.RawMessage(`{"version":"1.1","declaredPurpose":{"category":"data-analysis","statement":"summarise the ticket"}}`)
	for _, tc := range []struct {
		name       string
		text, ref  *string
		credential json.RawMessage
		want       *AccessPurpose
		wantReason string
	}{
		{name: "nothing declared"},
		{name: "a purpose", text: strPtr("summarise %s <b>"), want: &AccessPurpose{Text: "summarise %s <b>", Source: AccessPurposeSourceRequest}},
		{name: "a purpose and a reference", text: strPtr("p"), ref: strPtr("task-1"), want: &AccessPurpose{Text: "p", Ref: "task-1", Source: AccessPurposeSourceRequest}},
		{name: "at the bound", text: strPtr(strings.Repeat("é", MaxAccessPurposeLength)), want: &AccessPurpose{Text: strings.Repeat("é", MaxAccessPurposeLength), Source: AccessPurposeSourceRequest}},
		{name: "over the bound", text: strPtr(strings.Repeat("a", MaxAccessPurposeLength+1)), wantReason: "declaredPurpose is longer than 280 characters"},
		{name: "empty", text: strPtr(""), wantReason: "declaredPurpose is empty"},
		{name: "a NUL", text: strPtr("a\x00b"), wantReason: "declaredPurpose contains a NUL character"},
		{name: "not UTF-8", text: strPtr("a\xffb"), wantReason: "declaredPurpose is not valid UTF-8"},
		{name: "a reference alone", ref: strPtr("task-1"), wantReason: "purposeRef was sent without a declaredPurpose"},
		{name: "from the credential", credential: credential, want: &AccessPurpose{Text: "summarise the ticket", Source: AccessPurposeSourceCredential}},
		{name: "the credential and the same text", text: strPtr("summarise the ticket"), ref: strPtr("atx-1"), credential: credential, want: &AccessPurpose{Text: "summarise the ticket", Ref: "atx-1", Source: AccessPurposeSourceCredential}},
		{name: "the credential and another text", text: strPtr("wire the funds"), credential: credential, wantReason: "declaredPurpose differs from the declaredPurpose statement of the presented ATX"},
		{name: "a credential without a purpose", text: strPtr("p"), credential: json.RawMessage(`{"version":"1.0"}`), want: &AccessPurpose{Text: "p", Source: AccessPurposeSourceRequest}},
		{name: "a credential that is not an object", credential: json.RawMessage(`"x"`), wantReason: "atx is not an ATX credential object"},
		{name: "a credential statement over the bound", credential: json.RawMessage(`{"declaredPurpose":{"statement":"` + strings.Repeat("a", MaxAccessPurposeLength+1) + `"}}`), wantReason: "the declaredPurpose statement of the presented ATX is longer than 280 characters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, refusal := ResolveAccessPurpose(tc.text, tc.ref, tc.credential)
			if refusal != tc.wantReason {
				t.Fatalf("got (%v, %q), want refusal %q", got, refusal, tc.wantReason)
			}
			if tc.wantReason != "" {
				if got != nil {
					t.Fatalf("a refused request yields no purpose, got %+v", got)
				}
				return
			}
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
