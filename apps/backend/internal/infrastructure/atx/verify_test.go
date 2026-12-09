package atx

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/pqc"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

const hybridFixture = "v1_1-baseline-valid-hybrid.json"

// noRevocations is a view that names no agent.
var noRevocations = RevocationFunc(func(string, string) (bool, error) { return false, nil })

// members decodes a credential into its members, numbers kept as written.
func membersOf(t *testing.T, credential []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(credential))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		t.Fatalf("decoding the credential: %v", err)
	}
	return obj
}

func encode(t *testing.T, obj map[string]any) []byte {
	t.Helper()
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("encoding the credential: %v", err)
	}
	return out
}

// changed returns the credential with change applied to its members.
func changed(t *testing.T, credential []byte, change func(map[string]any)) []byte {
	t.Helper()
	obj := membersOf(t, credential)
	change(obj)
	return encode(t, obj)
}

// signaturesOf returns the signature entries of a credential by algorithm.
func signaturesOf(t *testing.T, credential []byte) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, entry := range membersOf(t, credential)["signatures"].([]any) {
		sig := entry.(map[string]any)
		value, err := base64.StdEncoding.DecodeString(sig["value"].(string))
		if err != nil {
			t.Fatalf("signature value: %v", err)
		}
		out[sig["algorithm"].(string)] = value
	}
	return out
}

func keysOf(anchors Anchors, algorithm string) []Key {
	var keys []Key
	for _, issuer := range anchors.Issuers {
		for _, key := range issuer.Keys {
			if key.Algorithm == algorithm {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// withoutAlgorithm returns the anchors without the keys of algorithm, and
// with no issuer said to publish keys of two algorithms.
func withoutAlgorithm(anchors Anchors, algorithm string) Anchors {
	var out Anchors
	for _, issuer := range anchors.Issuers {
		kept := Issuer{DID: issuer.DID}
		for _, key := range issuer.Keys {
			if key.Algorithm != algorithm {
				kept.Keys = append(kept.Keys, key)
			}
		}
		out.Issuers = append(out.Issuers, kept)
	}
	return out
}

func expectRefusal(t *testing.T, what string, result Result, reason Reason, says ...string) {
	t.Helper()
	if result.Accepted || result.Reason != reason {
		t.Errorf("%s: got %s (%s), want REJECT %s", what, verdictOf(result), result.Detail, reason)
		return
	}
	for _, text := range says {
		if !strings.Contains(result.Detail, text) {
			t.Errorf("%s: the refusal %q does not say %q", what, result.Detail, text)
		}
	}
	t.Logf("%s: %s: %s", what, result.Reason, result.Detail)
}

func expectAccept(t *testing.T, what string, result Result) {
	t.Helper()
	if !result.Accepted {
		t.Errorf("%s: got %s (%s), want ACCEPT", what, verdictOf(result), result.Detail)
	}
}

// Test (b): the hybrid fixture with its second signature entry removed is
// refused where the issuer publishes keys of two algorithms, with the
// downgrade reason. With an anchor of one key it is accepted.
func TestVerify_OneSignatureIsRefusedWhereTheIssuerPublishesTwoKeys(t *testing.T) {
	f := loadFixture(t, hybridFixture)
	expectAccept(t, "the fixture with both signatures", VerifyWithin(f.credential, f.anchors, f.revocations, f.now, fixtureMaxLifetime))

	edOnly := changed(t, f.credential, func(obj map[string]any) {
		obj["signatures"] = obj["signatures"].([]any)[:1]
	})
	if algorithm := membersOf(t, edOnly)["signatures"].([]any)[0].(map[string]any)["algorithm"]; algorithm != AlgorithmEd25519 {
		t.Fatalf("the first signature of the fixture is %v, not Ed25519", algorithm)
	}
	expectRefusal(t, "the second signature removed, the anchor holds keys of two algorithms",
		VerifyWithin(edOnly, f.anchors, f.revocations, f.now, fixtureMaxLifetime),
		ReasonSecondSignatureMissing, "publishes keys of two algorithms", "ML-DSA-65 signature is missing")

	// The anchor holds only the Ed25519 keys and says the issuer publishes two.
	said := withoutAlgorithm(f.anchors, AlgorithmMLDSA65)
	for i := range said.Issuers {
		said.Issuers[i].TwoAlgorithms = true
	}
	expectRefusal(t, "the second signature removed, the anchor says the issuer publishes two",
		VerifyWithin(edOnly, said, f.revocations, f.now, fixtureMaxLifetime), ReasonSecondSignatureMissing)

	// An anchor of one algorithm accepts the one signature.
	expectAccept(t, "the second signature removed, an anchor of Ed25519 keys alone",
		VerifyWithin(edOnly, withoutAlgorithm(f.anchors, AlgorithmMLDSA65), f.revocations, f.now, fixtureMaxLifetime))

	// The other way round: the ML-DSA-65 signature alone.
	pqOnly := changed(t, f.credential, func(obj map[string]any) {
		obj["signatures"] = obj["signatures"].([]any)[1:]
	})
	expectRefusal(t, "the first signature removed, the anchor holds keys of two algorithms",
		VerifyWithin(pqOnly, f.anchors, f.revocations, f.now, fixtureMaxLifetime),
		ReasonSecondSignatureMissing, "Ed25519 signature is missing")
	expectRefusal(t, "the ML-DSA-65 signature alone, an anchor of ML-DSA-65 keys alone",
		VerifyWithin(pqOnly, withoutAlgorithm(f.anchors, AlgorithmEd25519), f.revocations, f.now, fixtureMaxLifetime),
		ReasonSignatureInvalid, "no Ed25519 signature verified")

	// No signature at all.
	none := changed(t, f.credential, func(obj map[string]any) { obj["signatures"] = []any{} })
	expectRefusal(t, "no signature", VerifyWithin(none, f.anchors, f.revocations, f.now, fixtureMaxLifetime), ReasonSignatureInvalid)
	absent := changed(t, f.credential, func(obj map[string]any) { delete(obj, "signatures") })
	expectRefusal(t, "no signatures member", VerifyWithin(absent, f.anchors, f.revocations, f.now, fixtureMaxLifetime), ReasonSignatureInvalid)
}

// Test (c): one byte of a covered member changed is refused by both
// signatures. A member outside the signed bytes changed leaves the bytes, and
// the verdict, as they were.
func TestVerify_ACoveredMemberIsUnderBothSignaturesAndAnOutsideMemberUnderNone(t *testing.T) {
	f := loadFixture(t, hybridFixture)
	original, err := SignedBytes(f.credential)
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	signatures := signaturesOf(t, f.credential)
	edKeys, pqKeys := keysOf(f.anchors, AlgorithmEd25519), keysOf(f.anchors, AlgorithmMLDSA65)

	// Both signatures verify over the bytes of the fixture as it is.
	if !verifiesUnderOne(edKeys, AlgorithmEd25519, original, signatures[AlgorithmEd25519]) {
		t.Fatal("the Ed25519 signature of the fixture does not verify over its signed bytes")
	}
	if !verifiesUnderOne(pqKeys, AlgorithmMLDSA65, original, signatures[AlgorithmMLDSA65]) {
		t.Fatal("the ML-DSA-65 signature of the fixture does not verify over its signed bytes")
	}

	tampered := changed(t, f.credential, func(obj map[string]any) {
		id := obj["agentId"].(string)
		obj["agentId"] = id[:len(id)-1] + "2" // agent_conformance_test_001 -> ..._002
	})
	tamperedBytes, err := SignedBytes(tampered)
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	if len(tamperedBytes) != len(original) || bytes.Equal(tamperedBytes, original) {
		t.Fatalf("the change of one byte of agentId did not change one byte of the signed bytes")
	}
	if verifiesUnderOne(edKeys, AlgorithmEd25519, tamperedBytes, signatures[AlgorithmEd25519]) {
		t.Error("the Ed25519 signature verifies over the changed bytes")
	}
	if verifiesUnderOne(pqKeys, AlgorithmMLDSA65, tamperedBytes, signatures[AlgorithmMLDSA65]) {
		t.Error("the ML-DSA-65 signature verifies over the changed bytes")
	}
	expectRefusal(t, "a covered member changed, Ed25519 signature first",
		VerifyWithin(tampered, f.anchors, f.revocations, f.now, fixtureMaxLifetime), ReasonSignatureInvalid, "Ed25519 signature")
	pqFirst := changed(t, tampered, func(obj map[string]any) {
		entries := obj["signatures"].([]any)
		obj["signatures"] = []any{entries[1], entries[0]}
	})
	expectRefusal(t, "a covered member changed, ML-DSA-65 signature first",
		VerifyWithin(pqFirst, f.anchors, f.revocations, f.now, fixtureMaxLifetime), ReasonSignatureInvalid, "ML-DSA-65 signature")

	// Each covered member is under the signatures: a change of any of them
	// changes the bytes.
	for name, value := range map[string]any{
		"agentDid": "did:opena2a:agent:other", "publisher": "other", "publisherDid": "did:other", "version": "9.9.9",
		"contentHash": "ff", "buildAttestation": "other", "capabilities": []any{"db:read"},
		"declaredPurpose": map[string]any{"category": "other"}, "behavioralProfile": nil,
		"scanSummary": map[string]any{"hma": "failed"}, "trustScore": json.Number("87.500001"),
		"trustLevel": json.Number("5"), "issuedAt": "2026-05-23T00:00:01Z", "expiresAt": "2099-12-31T23:59:58Z",
		"issuerChain": []any{"did:opena2a:authority:opena2a.org"},
	} {
		got, err := SignedBytes(changed(t, f.credential, func(obj map[string]any) { obj[name] = value }))
		if err != nil {
			t.Errorf("%s changed: %v", name, err)
		} else if bytes.Equal(got, original) {
			t.Errorf("%s changed and the signed bytes are the same", name)
		}
	}

	// Members outside the signed bytes.
	outside := changed(t, f.credential, func(obj map[string]any) {
		obj["id"] = "ffffffff-ffff-ffff-ffff-ffffffffffff"
		obj["transparencyLogIndex"] = json.Number("999999")
		obj["revoked"] = true
		obj["jurisdiction"] = []any{"XX"}
		obj["createdAt"] = "1999-01-01T00:00:00Z"
		obj["notAMember"] = map[string]any{"a": []any{nil}}
	})
	outsideBytes, err := SignedBytes(outside)
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	if !bytes.Equal(outsideBytes, original) {
		t.Errorf("members outside the signed bytes changed them:\n%s\n%s", outsideBytes, original)
	}
	result := VerifyWithin(outside, f.anchors, f.revocations, f.now, fixtureMaxLifetime)
	expectAccept(t, "members outside the signed bytes changed, revoked among them", result)

	// The result names what it read: the covered members and signatures.
	want := "atcVersion agentId agentDid publisher publisherDid version contentHash buildAttestation capabilities " +
		"behavioralProfile scanSummary trustScore trustLevel issuedAt expiresAt issuerDid issuerChain signatures"
	if got := strings.Join(result.MembersRead, " "); got != want {
		t.Errorf("MembersRead:\ngot  %s\nwant %s", got, want)
	}
	if got := strings.Join(result.VerifiedAlgorithms, " "); got != "Ed25519 ML-DSA-65" {
		t.Errorf("VerifiedAlgorithms: got %q", got)
	}
	if result.AgentID != "agent_conformance_test_001" || result.IssuerDID != "did:opena2a:authority:opena2a.org" || result.Version != Version11 {
		t.Errorf("the accepted result names agent %q, issuer %q, version %q", result.AgentID, result.IssuerDID, result.Version)
	}

	// Version 1.0 covers fewer members, and its result says so.
	old := loadFixture(t, "baseline-valid-hybrid.json")
	oldResult := VerifyWithin(old.credential, old.anchors, old.revocations, old.now, fixtureMaxLifetime)
	expectAccept(t, "the version 1.0 hybrid fixture", oldResult)
	want = "agentId agentDid version contentHash buildAttestation issuerDid trustLevel trustScore issuedAt expiresAt atcVersion signatures"
	if got := strings.Join(oldResult.MembersRead, " "); got != want {
		t.Errorf("MembersRead of version 1.0:\ngot  %s\nwant %s", got, want)
	}
	oldBytes, err := SignedBytes(old.credential)
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	wantOld := "agent_conformance_test_001|did:opena2a:agent:agent_conformance_test_001|1.0.0|" +
		"0000111122223333444455556666777788889999aaaabbbbccccddddeeeeffff|https://slsa.dev/provenance/v1#opena2a-conformance|" +
		"did:opena2a:authority:opena2a.org|4|87.500000|2026-05-23T00:00:00Z|2099-12-31T23:59:59Z|1.0"
	if string(oldBytes) != wantOld {
		t.Errorf("signed bytes of version 1.0:\ngot  %s\nwant %s", oldBytes, wantOld)
	}
}

// Test (d): a key verifies only for the issuer the anchor binds it to. The
// key that made the fixture's signature, bound to another issuer under the
// same key id, verifies nothing for the issuer the credential names.
func TestVerify_AKeyOfAnotherIssuerWithTheSameKeyIDIsRefused(t *testing.T) {
	f := loadFixture(t, "v1_1-baseline-valid.json")
	expectAccept(t, "the fixture under its own anchors", VerifyWithin(f.credential, f.anchors, f.revocations, f.now, fixtureMaxLifetime))

	const issuer, other = "did:opena2a:authority:opena2a.org", "did:opena2a:authority:other.example"
	signing := f.anchors.Issuers[0].Keys[0]
	if f.anchors.Issuers[0].DID != issuer || signing.KeyID != issuer+"#key-1" {
		t.Fatalf("the fixture's first key is %q of %q", signing.KeyID, f.anchors.Issuers[0].DID)
	}
	unrelated, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	anchors := Anchors{Issuers: []Issuer{
		{DID: issuer, Keys: []Key{{KeyID: signing.KeyID, Algorithm: AlgorithmEd25519, Public: unrelated}}},
		{DID: other, Keys: []Key{{KeyID: signing.KeyID, Algorithm: AlgorithmEd25519, Public: signing.Public}}},
	}}
	expectRefusal(t, "the signing key bound to another issuer under the same key id",
		VerifyWithin(f.credential, anchors, f.revocations, f.now, fixtureMaxLifetime),
		ReasonSignatureInvalid, "did not verify under a key bound to issuer "+issuer)

	// The same key bound only to the other issuer: the credential's issuer is
	// not trusted at all.
	expectRefusal(t, "the signing key bound to another issuer, the credential's issuer not in the anchors",
		VerifyWithin(f.credential, Anchors{Issuers: anchors.Issuers[1:]}, f.revocations, f.now, fixtureMaxLifetime),
		ReasonUntrustedIssuer, issuer)
}

// revocationList returns a list body in the form the server publishes, signed
// by key, and the discovery document that lists the key.
func revocationList(t *testing.T, public ed25519.PublicKey, private ed25519.PrivateKey, now time.Time) (list, discovery []byte) {
	t.Helper()
	const keyID = "did:opena2a:authority:test.example#key-1"
	signed := fmt.Sprintf(`{"crlNumber":7,"entryCount":1,"nextUpdate":%q,"revocations":[{"agentDid":"did:opena2a:agent:agent_conformance_test_001","reason":"key compromise (test)","revokedAt":%q}],"thisUpdate":%q}`,
		now.Add(time.Hour).UTC().Format(time.RFC3339), now.Add(-time.Hour).UTC().Format(time.RFC3339), now.Add(-time.Minute).UTC().Format(time.RFC3339))
	value := base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(signed)))
	list = []byte(fmt.Sprintf(`%s,"signatures":[{"keyId":%q,"algorithm":"Ed25519","value":%q}]}`, signed[:len(signed)-1], keyID, value))
	discovery = []byte(fmt.Sprintf(`{"endpoints":{"revocations":"/api/v1/revocations"},"publicKeys":[{"keyId":%q,"algorithm":"Ed25519","publicKeyHex":%q}]}`,
		keyID, hex.EncodeToString(public)))
	return list, discovery
}

// Test (e): the body of a revocation list is refused by the byte function
// and by the verifier, also when it is dressed with every member of a
// credential.
func TestVerify_ARevocationListIsNotACredential(t *testing.T) {
	now := time.Date(2026, 5, 24, 0, 0, 0, 0, time.UTC)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	list, discovery := revocationList(t, public, private, now)

	// The body is a list the existing list reader accepts.
	at, _ := url.Parse("https://issuer.test.example" + infraatc.IssuerDiscoveryPath)
	issuer, err := infraatc.ReadDiscoveryDocument(at, discovery)
	if err != nil {
		t.Fatalf("the discovery document: %v", err)
	}
	checked, err := issuer.CheckRevocationList(list, now)
	if err != nil {
		t.Fatalf("the list reader refused the list: %v", err)
	}
	if !checked.Revoked("did:opena2a:agent:agent_conformance_test_001") {
		t.Fatal("the list does not name its agent")
	}

	anchors := Anchors{Issuers: []Issuer{{DID: "did:opena2a:authority:test.example",
		Keys: []Key{{KeyID: "did:opena2a:authority:test.example#key-1", Algorithm: AlgorithmEd25519, Public: public}}}}}

	_, err = SignedBytes(list)
	if !errors.Is(err, ErrNotCredential) {
		t.Fatalf("SignedBytes of a list body: got %v, want ErrNotCredential", err)
	}
	t.Logf("SignedBytes of a list body: %v", err)
	expectRefusal(t, "a list body given as a credential", Verify(list, anchors, noRevocations, now), ReasonNotCredential)

	// A list body that also carries every member of a credential is still a
	// list.
	f := loadFixture(t, hybridFixture)
	dressed := membersOf(t, list)
	for name, value := range membersOf(t, f.credential) {
		if name != "signatures" {
			dressed[name] = value
		}
	}
	dressed["issuerDid"] = "did:opena2a:authority:test.example"
	_, err = SignedBytes(encode(t, dressed))
	if !errors.Is(err, ErrNotCredential) {
		t.Errorf("SignedBytes of a list body with the members of a credential: got %v, want ErrNotCredential", err)
	}
	expectRefusal(t, "a list body with the members of a credential",
		VerifyWithin(encode(t, dressed), anchors, noRevocations, f.now, fixtureMaxLifetime),
		ReasonNotCredential, "a member of a revocation list")

	// One list member is enough.
	for _, name := range revocationListMembers {
		one := changed(t, f.credential, func(obj map[string]any) { obj[name] = json.Number("1") })
		if _, err := SignedBytes(one); !errors.Is(err, ErrNotCredential) {
			t.Errorf("a credential with the list member %s: got %v, want ErrNotCredential", name, err)
		}
	}
}

// The reverse, as a reading of what the existing list reader does with the
// bytes of a credential. The reader is not changed by this test.
func TestListReader_RefusesTheBytesOfACredential(t *testing.T) {
	f := loadFixture(t, hybridFixture)
	// A discovery document that lists the very keys that signed the
	// credential, so the reader is not refusing for want of a key.
	var keys []string
	for _, key := range f.anchors.Issuers[0].Keys {
		keys = append(keys, fmt.Sprintf(`{"keyId":%q,"algorithm":%q,"publicKeyHex":%q}`, key.KeyID, key.Algorithm, hex.EncodeToString(key.Public)))
	}
	discovery := `{"endpoints":{"revocations":"/api/v1/revocations"},"publicKeys":[` + strings.Join(keys, ",") + `]}`
	at, _ := url.Parse("https://issuer.test.example" + infraatc.IssuerDiscoveryPath)
	issuer, err := infraatc.ReadDiscoveryDocument(at, []byte(discovery))
	if err != nil {
		t.Fatalf("the discovery document: %v", err)
	}
	if issuer.Keys() != len(f.anchors.Issuers[0].Keys) {
		t.Fatalf("the reader holds %d keys of %d", issuer.Keys(), len(f.anchors.Issuers[0].Keys))
	}

	list, err := issuer.CheckRevocationList(f.credential, f.now)
	if err == nil || list != nil {
		t.Fatalf("the list reader read a credential as a list of %d entries", list.Entries)
	}
	var refused *infraatc.CRLRefreshError
	if !errors.As(err, &refused) {
		t.Fatalf("the list reader's error is %T: %v", err, err)
	}
	t.Logf("the list reader, given the bytes of a credential: outcome %q: %v", refused.Outcome, err)
	if !strings.Contains(err.Error(), "the list has no revocations member") {
		t.Errorf("the list reader refused with %q, not for the missing revocations member", err)
	}

	// The signed bytes of the credential, which are JSON too, are refused the
	// same way.
	signed, err := SignedBytes(f.credential)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.CheckRevocationList(signed, f.now); err == nil {
		t.Error("the list reader read the signed bytes of a credential as a list")
	} else {
		t.Logf("the list reader, given the signed bytes of a credential: %v", err)
	}
}

// testIssuer is an issuer whose keys are made in the test.
type testIssuer struct {
	did       string
	edPublic  ed25519.PublicKey
	edPrivate ed25519.PrivateKey
	pq        *pqc.KeyPair
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pq, err := pqc.GenerateMLDSA65KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return &testIssuer{did: "did:opena2a:authority:test.example", edPublic: public, edPrivate: private, pq: pq}
}

func (i *testIssuer) anchors() Anchors {
	return Anchors{Issuers: []Issuer{{DID: i.did, TwoAlgorithms: true, Keys: []Key{
		{KeyID: i.did + "#key-1", Algorithm: AlgorithmEd25519, Public: i.edPublic},
		{KeyID: i.did + "#key-1-pqc", Algorithm: AlgorithmMLDSA65, Public: i.pq.PublicKey},
	}}}}
}

// issue returns a version 1.1 credential of this issuer with both
// signatures. The test signs the bytes SignedBytes returns: the package has
// no signer.
func (i *testIssuer) issue(t *testing.T, issuedAt, expiresAt time.Time) []byte {
	t.Helper()
	obj := map[string]any{
		"id":          "00000000-0000-0000-0000-00000000000a",
		"atcVersion":  Version11,
		"agentId":     "agent_clock_test",
		"agentDid":    "did:opena2a:agent:agent_clock_test",
		"version":     "1.0.0",
		"contentHash": "00",
		"trustScore":  json.Number("50"),
		"trustLevel":  json.Number("2"),
		"issuedAt":    issuedAt.UTC().Format(time.RFC3339),
		"expiresAt":   expiresAt.UTC().Format(time.RFC3339),
		"issuerDid":   i.did,
	}
	signed, err := SignedBytes(encode(t, obj))
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	pqSignature, err := pqc.SignMLDSA(pqc.AlgorithmMLDSA65, i.pq.PrivateKey, signed)
	if err != nil {
		t.Fatal(err)
	}
	obj["signatures"] = []any{
		map[string]any{"keyId": i.did + "#key-1", "algorithm": AlgorithmEd25519,
			"value": base64.StdEncoding.EncodeToString(ed25519.Sign(i.edPrivate, signed))},
		map[string]any{"keyId": i.did + "#key-1-pqc", "algorithm": AlgorithmMLDSA65,
			"value": base64.StdEncoding.EncodeToString(pqSignature)},
	}
	return encode(t, obj)
}

// Test (f): under a set clock, an expired credential, one not yet valid and
// one that lives a second longer than the longest life are each refused with
// their own reason. The same credential at each bound is accepted, so each
// refusal is for the time and nothing else.
func TestVerify_TheClockAndTheLongestLife(t *testing.T) {
	issuer := newTestIssuer(t)
	anchors := issuer.anchors()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	if MaxLifetime != time.Hour || IssuedAtAllowance != 30*time.Second {
		t.Fatalf("the longest life is %s and the allowance %s: this test states them as one hour and 30 seconds", MaxLifetime, IssuedAtAllowance)
	}

	issued := now.Add(-10 * time.Minute)
	expectAccept(t, "issued ten minutes ago for one hour", Verify(issuer.issue(t, issued, issued.Add(MaxLifetime)), anchors, noRevocations, now))
	expectRefusal(t, "a life one second longer than the longest life",
		Verify(issuer.issue(t, issued, issued.Add(MaxLifetime+time.Second)), anchors, noRevocations, now),
		ReasonLifetimeTooLong, "1h0m1s", "1h0m0s")

	expectAccept(t, "expires at the clock's second", Verify(issuer.issue(t, now.Add(-30*time.Minute), now), anchors, noRevocations, now))
	expectRefusal(t, "expired one second ago",
		Verify(issuer.issue(t, now.Add(-30*time.Minute), now.Add(-time.Second)), anchors, noRevocations, now),
		ReasonExpired, "expired at 2026-12-01T11:59:59Z")

	expectAccept(t, "issued at the end of the allowance",
		Verify(issuer.issue(t, now.Add(IssuedAtAllowance), now.Add(30*time.Minute)), anchors, noRevocations, now))
	expectRefusal(t, "issued one second after the allowance",
		Verify(issuer.issue(t, now.Add(IssuedAtAllowance+time.Second), now.Add(30*time.Minute)), anchors, noRevocations, now),
		ReasonNotYetValid, "issuedAt 2026-12-01T12:00:31Z", "30s")

	expectRefusal(t, "expires when it is issued",
		Verify(issuer.issue(t, issued, issued), anchors, noRevocations, issued), ReasonMalformed, "expiresAt is not after issuedAt")
	expectRefusal(t, "a longest life of zero",
		VerifyWithin(issuer.issue(t, issued, now.Add(time.Minute)), anchors, noRevocations, now, 0), ReasonLifetimeTooLong)

	// The time is the argument: the same credential, a later clock.
	credential := issuer.issue(t, issued, issued.Add(MaxLifetime))
	expectAccept(t, "at the clock", Verify(credential, anchors, noRevocations, now))
	expectRefusal(t, "two hours later", Verify(credential, anchors, noRevocations, now.Add(2*time.Hour)), ReasonExpired)
	expectRefusal(t, "two hours earlier", Verify(credential, anchors, noRevocations, now.Add(-2*time.Hour)), ReasonNotYetValid)
}

// The revocation view decides revocation. No view, and a view that cannot
// answer, refuse.
func TestVerify_TheRevocationView(t *testing.T) {
	issuer := newTestIssuer(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	credential := issuer.issue(t, now.Add(-time.Minute), now.Add(time.Minute))

	var askedID, askedDID string
	view := RevocationFunc(func(agentID, agentDID string) (bool, error) {
		askedID, askedDID = agentID, agentDID
		return true, nil
	})
	expectRefusal(t, "the view names the agent", Verify(credential, issuer.anchors(), view, now), ReasonRevoked, "agent_clock_test")
	if askedID != "agent_clock_test" || askedDID != "did:opena2a:agent:agent_clock_test" {
		t.Errorf("the view was asked about %q and %q", askedID, askedDID)
	}
	expectRefusal(t, "no view", Verify(credential, issuer.anchors(), nil, now), ReasonRevocationUnknown)
	failing := RevocationFunc(func(string, string) (bool, error) { return false, errors.New("the list is stale") })
	expectRefusal(t, "a view that cannot answer", Verify(credential, issuer.anchors(), failing, now), ReasonRevocationUnknown, "the list is stale")
	expectAccept(t, "the view does not name the agent", Verify(credential, issuer.anchors(), noRevocations, now))
}

// What a signature entry may be.
func TestVerify_SignatureEntries(t *testing.T) {
	issuer := newTestIssuer(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	credential := issuer.issue(t, now.Add(-time.Minute), now.Add(time.Minute))
	verify := func(change func(entries []any) any) Result {
		return Verify(changed(t, credential, func(obj map[string]any) {
			obj["signatures"] = change(obj["signatures"].([]any))
		}), issuer.anchors(), noRevocations, now)
	}
	entry := func(entries []any, i int) map[string]any { return entries[i].(map[string]any) }

	expectRefusal(t, "an algorithm that is not one of the two", verify(func(e []any) any {
		entry(e, 1)["algorithm"] = "ML-DSA-87"
		return e
	}), ReasonSignatureInvalid, "unsupported signature algorithm")
	expectRefusal(t, "an algorithm in another case", verify(func(e []any) any {
		entry(e, 0)["algorithm"] = "ed25519"
		return e
	}), ReasonSignatureInvalid, "unsupported signature algorithm")
	expectRefusal(t, "a value that is not base64", verify(func(e []any) any {
		entry(e, 0)["value"] = "***"
		return e
	}), ReasonSignatureInvalid, "not base64")
	expectRefusal(t, "an Ed25519 signature named ML-DSA-65", verify(func(e []any) any {
		entry(e, 1)["value"] = entry(e, 0)["value"]
		return e
	}), ReasonSignatureInvalid, "ML-DSA-65 signature")
	expectRefusal(t, "signatures that is not an array", verify(func(e []any) any { return "x" }), ReasonMalformed)
	expectRefusal(t, "an entry that is not an object", verify(func(e []any) any { return []any{"x"} }), ReasonMalformed)
	expectRefusal(t, "more signatures than the bound", verify(func(e []any) any {
		for len(e) <= MaxSignatures {
			e = append(e, e[0])
		}
		return e
	}), ReasonMalformed)
	// The key id of an entry selects nothing and proves nothing.
	expectAccept(t, "entries with other key ids", verify(func(e []any) any {
		entry(e, 0)["keyId"] = "did:opena2a:authority:other.example#key-9"
		delete(entry(e, 1), "keyId")
		return e
	}))

	// An ML-DSA-65 signature where the anchor holds no such key is refused,
	// not passed over.
	edOnly := withoutAlgorithm(issuer.anchors(), AlgorithmMLDSA65)
	expectRefusal(t, "an ML-DSA-65 signature and an anchor without such a key",
		Verify(credential, edOnly, noRevocations, now), ReasonSignatureInvalid, "no ML-DSA-65 key is bound to issuer")
	// A key of the wrong length verifies nothing.
	short := issuer.anchors()
	short.Issuers[0].Keys[0].Public = short.Issuers[0].Keys[0].Public[:31]
	expectRefusal(t, "an Ed25519 key of 31 bytes", Verify(credential, short, noRevocations, now), ReasonSignatureInvalid)
}

// Test (g): the bytes do not depend on the order of the members or on white
// space.
func TestSignedBytes_AreTheSameForAnotherOrderAndOtherWhiteSpace(t *testing.T) {
	for _, name := range []string{hybridFixture, "v1_1-declared-purpose-valid.json", "baseline-valid.json"} {
		f := loadFixture(t, name)
		want, err := SignedBytes(f.credential)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// encoding/json writes the members of a map in the order of their
		// names, which is not the order the fixture writes them in.
		reordered, err := json.MarshalIndent(membersOf(t, f.credential), "\t\t", "      ")
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(bytes.Join(bytes.Fields(reordered), nil), bytes.Join(bytes.Fields(f.credential), nil)) {
			t.Fatalf("%s: the members are in the same order", name)
		}
		reordered = append([]byte("\r\n \t"), append(reordered, "\n\n"...)...)
		got, err := SignedBytes(reordered)
		if err != nil {
			t.Fatalf("%s reordered: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: other bytes for another order:\n%s\n%s", name, got, want)
		}
		expectAccept(t, name+" reordered", VerifyWithin(reordered, f.anchors, f.revocations, f.now, fixtureMaxLifetime))
	}

	// The same time written with an offset or a fraction of a second, and the
	// same number written another way, are the same bytes.
	f := loadFixture(t, hybridFixture)
	want, _ := SignedBytes(f.credential)
	same := changed(t, f.credential, func(obj map[string]any) {
		obj["issuedAt"] = "2026-05-23T02:00:00.250+02:00"
		obj["trustScore"] = json.Number("8.75e1")
		obj["trustLevel"] = json.Number("4.0")
	})
	if got, err := SignedBytes(same); err != nil || !bytes.Equal(got, want) {
		t.Errorf("the same values written another way: %v\n%s\n%s", err, got, want)
	}
}

// The projection of version 1.1 where members are absent.
func TestSignedBytes_WritesAbsentMembersInTheirCanonicalForm(t *testing.T) {
	credential := `{"atcVersion":"1.1","agentId":"a","agentDid":"did:a","version":"1","contentHash":"h",
		"trustScore":0.0000005,"trustLevel":0,"issuedAt":"2026-01-01T00:00:00Z","expiresAt":"2026-01-01T01:00:00Z",
		"issuerDid":"did:i","declaredPurpose":{ }}`
	want := `{"agentDid":"did:a","agentId":"a","atcVersion":"1.1","behavioralProfile":null,"buildAttestation":"",` +
		`"capabilities":[],"contentHash":"h","expiresAt":"2026-01-01T01:00:00Z","issuedAt":"2026-01-01T00:00:00Z",` +
		`"issuerChain":[],"issuerDid":"did:i","publisher":"","publisherDid":"",` +
		`"scanSummary":{"criticalFindings":0,"cryptoServe":"","highFindings":0,"hma":"","oasbLevel":"","secretless":""},` +
		`"trustLevel":0,"trustScore":"0.000000","version":"1"}`
	got, err := SignedBytes([]byte(credential))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// An empty behavioralProfile is its three members, and the score is
	// rounded half to even on its binary64 value.
	for _, tc := range []struct{ member, value, want string }{
		{"behavioralProfile", `{}`, `"behavioralProfile":{"checksum":"","generatedAt":"","observationDays":0}`},
		{"behavioralProfile", `{"generatedAt":"2026-05-19T02:00:00+02:00","observationDays":14,"other":1}`,
			`"behavioralProfile":{"checksum":"","generatedAt":"2026-05-19T00:00:00Z","observationDays":14}`},
		{"trustScore", `87.5`, `"trustScore":"87.500000"`},
		{"trustScore", `0.0000005`, `"trustScore":"0.000000"`},
		{"trustScore", `0.0000015`, `"trustScore":"0.000002"`},
		{"trustScore", `0.0000025`, `"trustScore":"0.000003"`},
		{"trustScore", `-0.0000001`, `"trustScore":"0.000000"`},
		{"trustScore", `-0.0`, `"trustScore":"0.000000"`},
		{"trustScore", `100`, `"trustScore":"100.000000"`},
		{"declaredPurpose", `null`, `"contentHash"`},
		{"declaredPurpose", `"x"`, `"declaredPurpose":"x"`},
		{"declaredPurpose", `[]`, `"declaredPurpose":[]`},
		{"declaredPurpose", `{"b":1.50,"a":[true]}`, `"declaredPurpose":{"a":[true],"b":1.5}`},
	} {
		doc := changed(t, []byte(credential), func(obj map[string]any) { obj[tc.member] = json.RawMessage(tc.value) })
		got, err := SignedBytes(doc)
		if err != nil {
			t.Errorf("%s %s: %v", tc.member, tc.value, err)
			continue
		}
		if !strings.Contains(string(got), tc.want) {
			t.Errorf("%s %s: the bytes do not hold %s:\n%s", tc.member, tc.value, tc.want, got)
		}
		if tc.member == "declaredPurpose" && tc.value == "null" && strings.Contains(string(got), "declaredPurpose") {
			t.Errorf("a null declaredPurpose is in the bytes:\n%s", got)
		}
	}
}

// Test (h): malformed input, a duplicate member and a member whose name
// differs only by case are each refused, the last two as their fixtures pin.
func TestSignedBytes_RefusesWhatIsNotACredential(t *testing.T) {
	anchors := newTestIssuer(t).anchors()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	refused := func(what string, input []byte, wantErr error, reason Reason, says string) {
		t.Helper()
		_, err := SignedBytes(input)
		if !errors.Is(err, wantErr) {
			t.Errorf("%s: SignedBytes: got %v, want %v", what, err, wantErr)
		} else if !strings.Contains(err.Error(), says) {
			t.Errorf("%s: SignedBytes: %q does not say %q", what, err, says)
		}
		expectRefusal(t, what, VerifyWithin(input, anchors, noRevocations, now, fixtureMaxLifetime), reason, says)
	}

	for what, input := range map[string]string{
		"no input": "", "white space": " \n", "cut short": `{"atcVersion":"1.1"`, "not JSON": "atx", "two texts": `{}{}`,
		"invalid UTF-8": "{\"atcVersion\":\"1.1\xff\"}",
	} {
		refused(what, []byte(input), ErrParse, ReasonParseError, "")
	}
	refused("a nil credential", nil, ErrParse, ReasonParseError, "")
	for what, input := range map[string]string{
		"null": "null", "a number": "5", "a string": `"x"`, "true": "true", "an array": "[]", "an empty object": "{}",
		"an object of other members": `{"agentId":"a"}`,
	} {
		refused(what, []byte(input), ErrNotCredential, ReasonNotCredential, "")
	}

	// The two fixtures.
	duplicate := loadFixture(t, "v1_1-duplicate-purpose-member.json")
	refused("the fixture with a duplicate member", duplicate.credential, ErrParse, ReasonParseError, "duplicate member")
	variant := loadFixture(t, "v1_1-case-variant-member.json")
	refused("the fixture with a member that differs by case", variant.credential, ErrParse, ReasonParseError, `duplicate member "trustLevel" (first written "TRUSTLEVEL")`)
	if fixtureVerdicts["v1_1-duplicate-purpose-member.json"] != "REJECT "+string(ReasonParseError) ||
		fixtureVerdicts["v1_1-case-variant-member.json"] != "REJECT "+string(ReasonParseError) {
		t.Error("the two fixtures are not pinned to PARSE_ERROR")
	}

	// A duplicate of a member outside the signed bytes is refused too: the
	// text has no single reading.
	f := loadFixture(t, hybridFixture)
	doubled := append([]byte(`{"id":"x",`), bytes.TrimSpace(f.credential)[1:]...)
	refused("a duplicate of a member outside the signed bytes", doubled, ErrParse, ReasonParseError, `duplicate member "id"`)

	// Covered members of the wrong form.
	valid := []byte(`{"atcVersion":"1.1","agentId":"a","agentDid":"did:a","version":"1","contentHash":"h",
		"trustScore":1,"trustLevel":1,"issuedAt":"2026-01-01T00:00:00Z","expiresAt":"2026-01-01T01:00:00Z","issuerDid":"did:i"}`)
	if _, err := SignedBytes(valid); err != nil {
		t.Fatalf("the smallest credential: %v", err)
	}
	for _, tc := range []struct{ member, value, says string }{
		{"atcVersion", `1.1`, "atcVersion is not a string"},
		{"agentId", `""`, "agentId"},
		{"agentId", `7`, "agentId"},
		{"agentDid", `null`, "agentDid"},
		{"issuerDid", `["did:i"]`, "issuerDid"},
		{"version", `1`, "version is not a string"},
		{"contentHash", `null`, "contentHash is not a string"},
		{"publisher", `{}`, "publisher is not a string"},
		{"buildAttestation", `false`, "buildAttestation is not a string"},
		{"capabilities", `"db:read"`, "capabilities is not an array"},
		{"capabilities", `["db:read",1]`, "capabilities holds a member that is not a string"},
		{"issuerChain", `[null]`, "issuerChain holds a member that is not a string"},
		{"behavioralProfile", `[]`, "behavioralProfile is not an object"},
		{"behavioralProfile", `{"generatedAt":"yesterday"}`, "behavioralProfile.generatedAt"},
		{"behavioralProfile", `{"observationDays":1.5}`, "behavioralProfile.observationDays"},
		{"behavioralProfile", `{"checksum":1}`, "behavioralProfile.checksum"},
		{"scanSummary", `"clean"`, "scanSummary is not an object"},
		{"scanSummary", `{"criticalFindings":"0"}`, "scanSummary.criticalFindings"},
		{"scanSummary", `{"highFindings":9007199254740992}`, "scanSummary.highFindings"},
		{"scanSummary", `{"hma":true}`, "scanSummary.hma"},
		{"trustScore", `"87.5"`, "trustScore is not a number"},
		{"trustScore", `1e999`, "trustScore is beyond the binary64 range"},
		{"trustLevel", `"4"`, "trustLevel is not a number"},
		{"trustLevel", `4.5`, "trustLevel"},
		{"trustLevel", `4294967296`, "trustLevel is beyond the range"},
		{"issuedAt", `1779494400`, "issuedAt is not a string"},
		{"issuedAt", `"2026-05-23"`, "issuedAt is not an RFC 3339 time"},
		{"expiresAt", `"2099-12-31T23:59:59"`, "expiresAt is not an RFC 3339 time"},
		{"declaredPurpose", `{"n":1e999}`, "beyond the binary64 range"},
	} {
		doc := changed(t, valid, func(obj map[string]any) { obj[tc.member] = json.RawMessage(tc.value) })
		refused(tc.member+" "+tc.value, doc, ErrMalformed, ReasonMalformed, tc.says)
	}
	for _, member := range []string{"agentId", "agentDid", "version", "contentHash", "trustScore", "trustLevel", "issuedAt", "expiresAt", "issuerDid"} {
		doc := changed(t, valid, func(obj map[string]any) { delete(obj, member) })
		refused("no "+member, doc, ErrMalformed, ReasonMalformed, member)
	}

	// A version there is no signed form for.
	refused("version 2.0", changed(t, valid, func(obj map[string]any) { obj["atcVersion"] = "2.0" }),
		ErrUnsupportedVersion, ReasonUnsupportedVersion, `unsupported atcVersion "2.0"`)
	refused("version 1.10", changed(t, valid, func(obj map[string]any) { obj["atcVersion"] = "1.10" }),
		ErrUnsupportedVersion, ReasonUnsupportedVersion, "unsupported atcVersion")

	// Version 1.0 joins its fields by "|": a field that holds one is refused,
	// because two credentials would otherwise have the same bytes.
	old := changed(t, valid, func(obj map[string]any) { obj["atcVersion"] = Version10 })
	if _, err := SignedBytes(old); err != nil {
		t.Fatalf("the smallest version 1.0 credential: %v", err)
	}
	refused("a version 1.0 field with the separator", changed(t, old, func(obj map[string]any) { obj["agentId"] = "a|did:a" }),
		ErrMalformed, ReasonMalformed, "agentId holds the separator |")
	if _, err := SignedBytes(changed(t, valid, func(obj map[string]any) { obj["agentId"] = "a|did:a" })); err != nil {
		t.Errorf("a version 1.1 member with | was refused: %v", err)
	}
}
