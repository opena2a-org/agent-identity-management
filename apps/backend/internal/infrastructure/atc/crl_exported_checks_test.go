package atc

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"
)

// exportedCheckDiscovery returns a discovery document that names revocations
// as its list address and lists public under keyID.
func exportedCheckDiscovery(revocations, keyID string, public ed25519.PublicKey) []byte {
	return []byte(fmt.Sprintf(`{"endpoints":{"revocations":%q},"publicKeys":[{"keyId":%q,"algorithm":"Ed25519","publicKeyHex":%q}]}`,
		revocations, keyID, hex.EncodeToString(public)))
}

// The exported checks are the client's own: a document the client reads is
// read the same way, and a list is held or refused with the same outcome.
func TestExportedChecksAreTheListClientsChecks(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := url.Parse("https://issuer.example.test/.well-known/atp")
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

	issuer, err := ReadDiscoveryDocument(at, exportedCheckDiscovery("/lists/revocations", "key-1", public))
	if err != nil {
		t.Fatal(err)
	}
	if issuer.Keys() != 1 || issuer.Revocations.String() != "https://issuer.example.test/lists/revocations" {
		t.Fatalf("read %d keys and list address %s", issuer.Keys(), issuer.Revocations)
	}

	signed := `{"entryCount":1,"nextUpdate":"2026-12-04T09:15:00Z","revocations":[{"agentDid":"did:aip:aim_one","revokedAt":"2026-12-04T08:59:00Z"}],"thisUpdate":"2026-12-04T09:00:00Z"}`
	body := func(signed string) []byte {
		value := base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(signed)))
		return []byte(signed[:len(signed)-1] + `,"signatures":[{"keyId":"key-1","algorithm":"Ed25519","value":"` + value + `"}]}`)
	}
	list, err := issuer.CheckRevocationList(body(signed), now)
	if err != nil {
		t.Fatal(err)
	}
	if list.Entries != 1 || !list.Revoked("did:aip:aim_one") || list.Revoked("did:aip:aim_two") {
		t.Fatalf("the list read back: %+v", list)
	}
	if !list.NextUpdate.Equal(now.Add(15*time.Minute)) || !list.ThisUpdate.Equal(now) {
		t.Fatalf("times %s to %s", list.ThisUpdate, list.NextUpdate)
	}

	outcome := func(err error) string {
		var refusal *CRLRefreshError
		if !errors.As(err, &refusal) {
			t.Fatalf("not a *CRLRefreshError: %v", err)
		}
		return refusal.Outcome
	}
	changed := bytes.Replace(body(signed), []byte("aim_one"), []byte("aim_two"), 1)
	if _, err := issuer.CheckRevocationList(changed, now); outcome(err) != CRLOutcomeSignature {
		t.Fatalf("a list changed after signing: %v", err)
	}
	if _, err := issuer.CheckRevocationList([]byte(signed), now); outcome(err) != CRLOutcomeSignature {
		t.Fatalf("a list with no signature: %v", err)
	}
	if _, err := issuer.CheckRevocationList(body(signed), list.NextUpdate.Add(CRLClockSkew+time.Second)); outcome(err) != CRLOutcomeExpired {
		t.Fatalf("a list past its nextUpdate and the clock skew: %v", err)
	}
	if _, err := issuer.CheckRevocationList(make([]byte, MaxRevocationListBytes+1), now); outcome(err) != CRLOutcomeShape {
		t.Fatalf("a list longer than the bound: %v", err)
	}
	if _, err := ReadDiscoveryDocument(at, make([]byte, MaxDiscoveryDocumentBytes+1)); outcome(err) != CRLOutcomeShape {
		t.Fatalf("a document longer than the bound: %v", err)
	}
	if _, err := ReadDiscoveryDocument(at, []byte(`{"publicKeys":[]}`)); outcome(err) != CRLOutcomeShape {
		t.Fatalf("a document with no list address: %v", err)
	}
	if _, err := ReadDiscoveryDocument(at, []byte(`not json`)); outcome(err) != CRLOutcomeParse {
		t.Fatalf("a document that is not JSON: %v", err)
	}
}

// ReadDiscoveryDocument leaves the scheme of the list address to its caller.
// The list client keeps its own rule: it refuses the same document, and it is
// not built for an http address.
func TestListClientStillRefusesHTTPAddresses(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := url.Parse("https://issuer.example.test/.well-known/atp")
	document := exportedCheckDiscovery("http://issuer.example.test/lists/revocations", "key-1", public)

	issuer, err := ReadDiscoveryDocument(at, document)
	if err != nil || issuer.Revocations.Scheme != "http" {
		t.Fatalf("the exported read: %v, %v", issuer, err)
	}

	client, err := NewCachedCRLClient("https://issuer.example.test", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.readDiscovery(at, document); err == nil || err.Error() != "endpoints.revocations is not an https address" {
		t.Fatalf("the list client read a document that names an http list address: %v", err)
	}
	if _, err := NewCachedCRLClient("http://localhost:8080", "", nil); err == nil {
		t.Fatal("the list client was built for an http address")
	}
	if _, err := NewCachedCRLClient("https://issuer.example.test", "http://localhost:8080/list", nil); err == nil {
		t.Fatal("the list client was built with an http list address")
	}

	if CRLMaxStaleAge != crlMaxStaleAge || CRLClockSkew != crlClockSkew || IssuerDiscoveryPath != discoveryPaths[0] {
		t.Fatal("an exported limit is not the client's own")
	}
}
