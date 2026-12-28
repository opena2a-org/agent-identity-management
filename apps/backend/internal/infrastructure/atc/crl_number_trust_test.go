package atc

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// numberedList returns testList(at, dids...) with crlNumber number.
func numberedList(at time.Time, number any, dids ...string) map[string]any {
	doc := testList(at, dids...)
	doc["crlNumber"] = number
	return doc
}

// holdsKeyMaterial reports whether text holds one of values as hex or as
// base64, in any of the forms a program prints them in.
func holdsKeyMaterial(text string, values ...[]byte) bool {
	lower := strings.ToLower(text)
	for _, value := range values {
		if len(value) == 0 {
			continue
		}
		if strings.Contains(lower, hex.EncodeToString(value)) {
			return true
		}
		for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if strings.Contains(text, encoding.EncodeToString(value)) {
				return true
			}
		}
	}
	return false
}

// requireNoKeyMaterial fails the test when the text of err holds one of
// values. Its failure names what was looked at and prints no value.
func requireNoKeyMaterial(t *testing.T, what string, err error, values ...[]byte) {
	t.Helper()
	if err != nil && holdsKeyMaterial(err.Error(), values...) {
		t.Fatalf("%s: the error text, %d bytes long, holds a key or a signature value", what, len(err.Error()))
	}
}

// signatureValues returns the signature values a list body carries, decoded.
func signatureValues(t *testing.T, body []byte) [][]byte {
	t.Helper()
	doc, err := parseCRL(body)
	if err != nil {
		t.Fatalf("the list is not one the client reads: %v", err)
	}
	values := make([][]byte, 0, len(doc.signatures))
	for _, s := range doc.signatures {
		value, err := decodeSignatureValue(s.value)
		if err != nil {
			t.Fatalf("a signature value is not base64 (%d characters)", len(s.value))
		}
		values = append(values, value)
	}
	return values
}

// Test a. A client that holds list number 7 refuses another list with number
// 7 made in the same second, and a list with number 6 and a later thisUpdate.
// The list held stays and answers.
func TestCRLClient_RefusesAListWhoseNumberDoesNotRise(t *testing.T) {
	signer := newEd25519Signer(t, testListKeyID)
	now := time.Now().UTC().Truncate(time.Second)
	a := newCRLAuthority(t, discoveryFor(signer))
	a.setList(signList(t, numberedList(now, 7, revokedDID), signer))
	c := newTestCRLClient(t, a, "", &now)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	requireAnswer(t, c, revokedDID, true)

	// The same number and the same thisUpdate over other entries.
	sameNumber := signList(t, numberedList(now, 7, otherDID), signer)
	a.setList(sameNumber)
	err := c.Refresh(context.Background())
	requireRefreshOutcome(t, err, CRLOutcomeRollback)
	requireNoKeyMaterial(t, "the same number over other entries", err, append(signatureValues(t, sameNumber), signer.public)...)
	requireAnswer(t, c, revokedDID, true)
	requireAnswer(t, c, otherDID, false)

	// A lower number with a later thisUpdate.
	lower := numberedList(now, 6, otherDID)
	lower["thisUpdate"] = now.Format(time.RFC3339)
	lowerBody := signList(t, lower, signer)
	a.setList(lowerBody)
	err = c.Refresh(context.Background())
	requireRefreshOutcome(t, err, CRLOutcomeRollback)
	requireNoKeyMaterial(t, "a lower number", err, append(signatureValues(t, lowerBody), signer.public)...)
	requireAnswer(t, c, revokedDID, true)
	requireAnswer(t, c, otherDID, false)

	// A higher number is held, with a thisUpdate before that of the list
	// held: when both lists carry a number, the number decides.
	higher := numberedList(now, 8, otherDID)
	higher["thisUpdate"] = now.Add(-2 * time.Minute).Format(time.RFC3339)
	a.setList(signList(t, higher, signer))
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh of a list with a higher number: %v", err)
	}
	requireAnswer(t, c, otherDID, true)
	requireAnswer(t, c, revokedDID, false)
}

// Test b. The list held, served again byte for byte with no ETag, is held and
// counts as a read; the list with the next number replaces it.
func TestCRLClient_HoldsTheSameListReadAgainAndTheNextNumber(t *testing.T) {
	signer := newEd25519Signer(t, testListKeyID)
	start := time.Now().UTC().Truncate(time.Second)
	now := start
	doc := numberedList(now, 7, revokedDID)
	doc["nextUpdate"] = now.Add(time.Hour).Format(time.RFC3339)
	a := newCRLAuthority(t, discoveryFor(signer))
	a.setList(signList(t, doc, signer))
	c := newTestCRLClient(t, a, "", &now)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	now = start.Add(4 * time.Minute)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh of the list held, read again: %v", err)
	}
	if _, ifNoneMatch := a.requests(); len(ifNoneMatch) != 2 || ifNoneMatch[1] != "" {
		t.Fatalf("If-None-Match of the list requests: %q", ifNoneMatch)
	}
	// The second read is the one the list's age counts from.
	now = start.Add(4*time.Minute + crlMaxStaleAge)
	requireAnswer(t, c, revokedDID, true)
	now = start.Add(4*time.Minute + crlMaxStaleAge + time.Second)
	requireUnknown(t, c, revokedDID)

	next := numberedList(now, 8, otherDID)
	a.setList(signList(t, next, signer))
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh of the list with the next number: %v", err)
	}
	requireAnswer(t, c, otherDID, true)
	requireAnswer(t, c, revokedDID, false)
}

// Test c. A client that holds a list with a number refuses a list without
// one. A client that holds a list without a number takes a list with one, by
// the rule on thisUpdate, and holds its number from then on.
func TestCRLClient_RefusesAListWithoutANumberOnceItHoldsOne(t *testing.T) {
	signer := newEd25519Signer(t, testListKeyID)
	now := time.Now().UTC().Truncate(time.Second)
	a := newCRLAuthority(t, discoveryFor(signer))
	a.setList(signList(t, testList(now, revokedDID), signer))
	c := newTestCRLClient(t, a, "", &now)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh of a list without a number: %v", err)
	}

	a.setList(signList(t, numberedList(now, 3, revokedDID, otherDID), signer))
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh of a list with a number after one without: %v", err)
	}
	requireAnswer(t, c, otherDID, true)

	// Without a number, and with a later thisUpdate.
	unnumbered := testList(now.Add(time.Minute), revokedDID)
	a.setList(signList(t, unnumbered, signer))
	requireRefreshOutcome(t, c.Refresh(context.Background()), CRLOutcomeRollback)
	requireAnswer(t, c, revokedDID, true)
	requireAnswer(t, c, otherDID, true)

	a.setList(signList(t, numberedList(now, 2, revokedDID), signer))
	requireRefreshOutcome(t, c.Refresh(context.Background()), CRLOutcomeRollback)
	requireAnswer(t, c, otherDID, true)
}

// Test d. A crlNumber that is not an integer from 0 to 2^63-1 refuses the
// list as shape, and no list is held.
func TestCRLClient_RefusesACRLNumberThatIsNotAnInteger(t *testing.T) {
	signer := newEd25519Signer(t, testListKeyID)
	now := time.Now().UTC().Truncate(time.Second)
	cases := []struct {
		name   string
		number any
	}{
		{"a string", "7"},
		{"negative", -1},
		{"with a fraction", 7.5},
		{"above 2^63-1", uint64(1) << 63},
		{"null", nil},
		{"an object", map[string]any{"value": 7}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newCRLAuthority(t, discoveryFor(signer))
			a.setList(signList(t, numberedList(now, tc.number, revokedDID), signer))
			c := newTestCRLClient(t, a, "", &now)
			requireRefreshOutcome(t, c.Refresh(context.Background()), CRLOutcomeShape)
			requireUnknown(t, c, revokedDID)
		})
	}

	// The ends of the range are numbers a list is held with.
	for _, number := range []any{0, int64(1<<63 - 1)} {
		a := newCRLAuthority(t, discoveryFor(signer))
		a.setList(signList(t, numberedList(now, number, revokedDID), signer))
		c := newTestCRLClient(t, a, "", &now)
		if err := c.Refresh(context.Background()); err != nil {
			t.Fatalf("crlNumber %v: %v", number, err)
		}
	}
}

// requireTrustRefusal fails the test unless err is a signature refusal whose
// text is exactly the fixed text of want.
func requireTrustRefusal(t *testing.T, err error, want error) {
	t.Helper()
	requireRefreshOutcome(t, err, CRLOutcomeSignature)
	if !errors.Is(err, want) || err.Error() != "revocation list signature: "+want.Error() {
		t.Fatalf("the refusal is %q, want the fixed text %q", err, want)
	}
}

// Test e. A client that trusts K1 reads a document that lists K1 and K2: it
// refuses a list K2 signed and holds one K1 signed. A refused list is not
// held and the list held before stays.
func TestCRLClient_TrustOnlyHoldsNoListSignedByAnotherKey(t *testing.T) {
	k1 := newEd25519Signer(t, "did:web:registry.example#k1")
	k2 := newEd25519Signer(t, "did:web:registry.example#k2")
	now := time.Now().UTC().Truncate(time.Second)
	a := newCRLAuthority(t, discoveryFor(k1, k2))
	c := newTestCRLClient(t, a, "", &now)
	if err := c.TrustOnly(k1.public); err != nil {
		t.Fatalf("TrustOnly: %v", err)
	}
	keyMaterial := func(body []byte) [][]byte {
		return append(signatureValues(t, body), k1.public, k2.public)
	}

	byK2 := signList(t, numberedList(now, 1, otherDID), k2)
	a.setList(byK2)
	err := c.Refresh(context.Background())
	requireTrustRefusal(t, err, errNotSignedByTrustedKey)
	requireNoKeyMaterial(t, "a list signed by another key", err, keyMaterial(byK2)...)
	requireUnknown(t, c, otherDID)

	a.setList(signList(t, numberedList(now, 2, revokedDID), k1))
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh of a list the trusted key signed: %v", err)
	}
	requireAnswer(t, c, revokedDID, true)

	// A later list by the other key, with a higher number, is refused and
	// the list held stays.
	a.setList(signList(t, numberedList(now, 3, otherDID), k2))
	requireTrustRefusal(t, c.Refresh(context.Background()), errNotSignedByTrustedKey)
	requireAnswer(t, c, revokedDID, true)
	requireAnswer(t, c, otherDID, false)

	// A signature by the other key under the trusted key's keyId is refused
	// with the same text.
	impostor := k2
	impostor.keyID = k1.keyID
	byImpostor := signList(t, numberedList(now, 4, otherDID), impostor)
	a.setList(byImpostor)
	err = c.Refresh(context.Background())
	requireTrustRefusal(t, err, errNotSignedByTrustedKey)
	requireNoKeyMaterial(t, "a list signed under the trusted key's keyId", err, keyMaterial(byImpostor)...)
	requireAnswer(t, c, revokedDID, true)

	// A list both keys signed is held: the other key's signature is not read.
	a.setList(signList(t, numberedList(now, 5, otherDID), k2, k1))
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh of a list both keys signed: %v", err)
	}
	requireAnswer(t, c, otherDID, true)

	// A client without a trusted key holds the list K2 signed, as before.
	plain := newTestCRLClient(t, a, "", &now)
	a.setList(byK2)
	if err := plain.Refresh(context.Background()); err != nil {
		t.Fatalf("a client without a trusted key: %v", err)
	}
	requireAnswer(t, plain, otherDID, true)
}

// Test e. A document that does not list the trusted key is refused as
// signature, and so is one that lists its bytes under another algorithm. No
// list is read.
func TestCRLClient_TrustOnlyRefusesADocumentThatDoesNotListTheKey(t *testing.T) {
	k1 := newEd25519Signer(t, "did:web:registry.example#k1")
	k2 := newEd25519Signer(t, "did:web:registry.example#k2")
	now := time.Now().UTC().Truncate(time.Second)

	otherAlgorithm := k1
	otherAlgorithm.algorithm = "ML-DSA-65"
	for name, discovery := range map[string]map[string]any{
		"another key":                       discoveryFor(k2),
		"no key":                            discoveryFor(),
		"the bytes under another algorithm": discoveryFor(otherAlgorithm, k2),
	} {
		t.Run(name, func(t *testing.T) {
			a := newCRLAuthority(t, discovery)
			a.setList(signList(t, numberedList(now, 1, revokedDID), k2))
			c := newTestCRLClient(t, a, "", &now)
			if err := c.TrustOnly(k1.public); err != nil {
				t.Fatalf("TrustOnly: %v", err)
			}
			err := c.Refresh(context.Background())
			requireTrustRefusal(t, err, errTrustedKeyNotListed)
			requireNoKeyMaterial(t, name, err, k1.public, k2.public)
			requireUnknown(t, c, revokedDID)
			if paths, _ := a.requests(); len(paths) != 0 {
				t.Fatalf("the list was read %d times under a document that does not list the trusted key", len(paths))
			}
		})
	}

	// The document that lists the key again is used, and its list held.
	a := newCRLAuthority(t, discoveryFor(k2))
	a.setList(signList(t, numberedList(now, 1, revokedDID), k1))
	c := newTestCRLClient(t, a, "", &now)
	if err := c.TrustOnly(k1.public); err != nil {
		t.Fatalf("TrustOnly: %v", err)
	}
	requireTrustRefusal(t, c.Refresh(context.Background()), errTrustedKeyNotListed)
	a.setDiscovery(t, discoveryFor(k2, k1))
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh once the document lists the trusted key: %v", err)
	}
	requireAnswer(t, c, revokedDID, true)
}

// Test e. TrustOnly refuses a key of another length without quoting it, and a
// list held before TrustOnly is no longer held.
func TestCRLClient_TrustOnlyRefusesAKeyOfAnotherLength(t *testing.T) {
	k1 := newEd25519Signer(t, "did:web:registry.example#k1")
	k2 := newEd25519Signer(t, "did:web:registry.example#k2")
	now := time.Now().UTC().Truncate(time.Second)
	a := newCRLAuthority(t, discoveryFor(k1, k2))
	a.setList(signList(t, numberedList(now, 1, revokedDID), k2))
	c := newTestCRLClient(t, a, "", &now)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	at, _ := url.Parse("https://issuer.example.test/.well-known/atp")
	issuer, err := ReadDiscoveryDocument(at, exportedCheckDiscovery("/lists/revocations", k1.keyID, k1.public))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range [][]byte{nil, {}, k1.public[:ed25519.PublicKeySize-1], append(append([]byte{}, k1.public...), 0)} {
		for what, err := range map[string]error{"the client": c.TrustOnly(key), "the document read": issuer.TrustOnly(key)} {
			if err == nil {
				t.Fatalf("%s: TrustOnly took a key of %d bytes", what, len(key))
			}
			requireNoKeyMaterial(t, what, err, key, k1.public)
		}
	}
	// A refused key changes nothing: the list held still answers, and the
	// document read still counts its key.
	requireAnswer(t, c, revokedDID, true)
	if issuer.Keys() != 1 {
		t.Fatalf("the document read counts %d keys after a refused key", issuer.Keys())
	}

	if err := c.TrustOnly(k1.public); err != nil {
		t.Fatalf("TrustOnly: %v", err)
	}
	requireUnknown(t, c, revokedDID)
	requireTrustRefusal(t, c.Refresh(context.Background()), errNotSignedByTrustedKey)
	requireUnknown(t, c, revokedDID)
}

// Tests c and e, through the exported checks: a checked list says its number,
// and a document read that trusts one key checks a list under that key alone.
func TestExportedChecksCarryTheNumberAndTheTrustedKey(t *testing.T) {
	k1 := newEd25519Signer(t, "key-1")
	k2 := newEd25519Signer(t, "key-2")
	now := time.Now().UTC().Truncate(time.Second)
	at, _ := url.Parse("https://issuer.example.test/.well-known/atp")
	read := func(signers ...crlSigner) *DiscoveredIssuer {
		t.Helper()
		doc := discoveryFor(signers...)
		a := &crlAuthority{}
		a.setDiscovery(t, doc)
		issuer, err := ReadDiscoveryDocument(at, a.discovery)
		if err != nil {
			t.Fatal(err)
		}
		return issuer
	}

	issuer := read(k1, k2)
	numbered, err := issuer.CheckRevocationList(signList(t, numberedList(now, 41, revokedDID), k2), now)
	if err != nil {
		t.Fatal(err)
	}
	if !numbered.HasNumber || numbered.Number != 41 {
		t.Fatalf("the number read back: %d, %v", numbered.Number, numbered.HasNumber)
	}
	unnumbered, err := issuer.CheckRevocationList(signList(t, testList(now, revokedDID), k2), now)
	if err != nil {
		t.Fatal(err)
	}
	if unnumbered.HasNumber || unnumbered.Number != 0 {
		t.Fatalf("a list without a number read back with %d, %v", unnumbered.Number, unnumbered.HasNumber)
	}

	if err := issuer.TrustOnly(k1.public); err != nil {
		t.Fatalf("TrustOnly: %v", err)
	}
	if issuer.Keys() != 1 {
		t.Fatalf("a document read that trusts one key uses %d keys", issuer.Keys())
	}
	byK2 := signList(t, numberedList(now, 42, revokedDID), k2)
	_, err = issuer.CheckRevocationList(byK2, now)
	requireTrustRefusal(t, err, errNotSignedByTrustedKey)
	requireNoKeyMaterial(t, "a list signed by another key", err, append(signatureValues(t, byK2), k1.public, k2.public)...)
	if _, err := issuer.CheckRevocationList(signList(t, numberedList(now, 42, revokedDID), k1), now); err != nil {
		t.Fatalf("a list the trusted key signed: %v", err)
	}
	// A refusal for another reason keeps its outcome.
	_, err = issuer.CheckRevocationList(signList(t, numberedList(now, "42", revokedDID), k1), now)
	requireRefreshOutcome(t, err, CRLOutcomeShape)

	notListed := read(k2)
	err = notListed.TrustOnly(k1.public)
	requireTrustRefusal(t, err, errTrustedKeyNotListed)
	requireNoKeyMaterial(t, "a document that does not list the key", err, k1.public, k2.public)
	if notListed.Keys() != 0 {
		t.Fatalf("a document that does not list the trusted key uses %d keys", notListed.Keys())
	}
	_, err = notListed.CheckRevocationList(byK2, now)
	requireTrustRefusal(t, err, errNotSignedByTrustedKey)
}

// The number is held in memory only: a client started after a restart holds
// a list with a lower number than the one the client before it held, and
// refuses one that is past its times.
func TestCRLClient_AfterARestartTheFirstListIsAnyListInsideItsTimes(t *testing.T) {
	signer := newEd25519Signer(t, testListKeyID)
	now := time.Now().UTC().Truncate(time.Second)
	a := newCRLAuthority(t, discoveryFor(signer))
	a.setList(signList(t, numberedList(now, 7, revokedDID), signer))
	before := newTestCRLClient(t, a, "", &now)
	if err := before.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	a.setList(signList(t, numberedList(now, 3, otherDID), signer))
	requireRefreshOutcome(t, before.Refresh(context.Background()), CRLOutcomeRollback)
	restarted := newTestCRLClient(t, a, "", &now)
	if err := restarted.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh after a restart: %v", err)
	}
	requireAnswer(t, restarted, otherDID, true)

	a.setList(signList(t, numberedList(now.Add(-24*time.Hour), 9, revokedDID), signer))
	late := newTestCRLClient(t, a, "", &now)
	if err := late.Refresh(context.Background()); err == nil {
		t.Fatal("a list past its times was held after a restart")
	}
	requireUnknown(t, late, revokedDID)
}

// A list with the number of the list held is taken when it is that list, and
// refused when it is another.
func TestCRLClient_TakesTheNumberItHoldsOnlyWithTheSameList(t *testing.T) {
	signer := newEd25519Signer(t, testListKeyID)
	now := time.Now().UTC().Truncate(time.Second)
	a := newCRLAuthority(t, discoveryFor(signer))
	held := signList(t, numberedList(now, 7, revokedDID), signer)
	a.setList(held)
	c := newTestCRLClient(t, a, "", &now)
	for i := 0; i < 2; i++ {
		if err := c.Refresh(context.Background()); err != nil {
			t.Fatalf("read %d of the same list: %v", i+1, err)
		}
	}
	a.setList(signList(t, numberedList(now, 7, otherDID), signer))
	requireRefreshOutcome(t, c.Refresh(context.Background()), CRLOutcomeRollback)
	a.setList(held)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("the list held, read after a refusal: %v", err)
	}
	requireAnswer(t, c, revokedDID, true)
	requireAnswer(t, c, otherDID, false)
}
