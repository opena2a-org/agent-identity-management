package handlers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atx"
)

// credentialFixtureDir is the folder of the fixtures the verifier's own tests
// replay (internal/infrastructure/atx/fixtures_test.go), from this package's
// directory. They are read where they are; no copy is kept here.
var credentialFixtureDir = filepath.Join("..", "..", "..", "..", "..", "..", "sdk", "java", "src", "test", "resources", "atx-fixtures")

// credentialFixtureMaxLifetime is the longest life the fixture tests allow,
// the bound the verifier's own replay states. The fixtures expire at the end
// of 2099 and their times are under their signatures, so atx.Verify, with the
// server's bound of one hour, refuses each of them for its life before it
// reaches the checks these tests are about:
// TestCredentialVerify_TheShippedBoundRefusesAFixtureForItsLife. The route as
// shipped is tested with a credential of a short life,
// TestCredentialVerify_AcceptsAShortLivedCredentialAsShipped.
const credentialFixtureMaxLifetime = 75 * 366 * 24 * time.Hour

const (
	credentialFixtureIssuer   = "did:opena2a:authority:opena2a.org"
	credentialFixtureAgentID  = "agent_conformance_test_001"
	credentialFixtureAgentDID = "did:opena2a:agent:agent_conformance_test_001"
)

// credentialFixture is one fixture: the credential byte for byte, the
// fixture's clock, and its trusted issuers and their keys in the form of
// CREDENTIAL_TRUST_ANCHORS.
type credentialFixture struct {
	credential []byte
	now        time.Time
	anchors    string
}

func loadCredentialFixture(t *testing.T, name string) credentialFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(credentialFixtureDir, name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	var file struct {
		VerifierState struct {
			Clock          string   `json:"clockRfc3339"`
			TrustedIssuers []string `json:"trustedIssuers"`
			PublicKeys     []struct {
				KeyID        string `json:"keyId"`
				Algorithm    string `json:"algorithm"`
				PublicKeyHex string `json:"publicKeyHex"`
			} `json:"publicKeys"`
		} `json:"verifierState"`
		ATX json.RawMessage `json:"atx"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	if len(file.ATX) == 0 {
		t.Fatalf("fixture %s has no atx member", name)
	}
	f := credentialFixture{credential: file.ATX}
	if f.now, err = time.Parse(time.RFC3339, file.VerifierState.Clock); err != nil {
		t.Fatalf("fixture %s: clockRfc3339: %v", name, err)
	}

	// A fixture names the issuer of a key by the part of its keyId before "#".
	type anchorKey struct {
		KeyID        string `json:"keyId"`
		Algorithm    string `json:"algorithm"`
		PublicKeyHex string `json:"publicKeyHex"`
	}
	type anchor struct {
		IssuerDID  string      `json:"issuerDid"`
		PublicKeys []anchorKey `json:"publicKeys"`
	}
	var anchors []anchor
	for _, did := range file.VerifierState.TrustedIssuers {
		a := anchor{IssuerDID: did}
		for _, key := range file.VerifierState.PublicKeys {
			if issuer, _, _ := strings.Cut(key.KeyID, "#"); issuer == did {
				a.PublicKeys = append(a.PublicKeys, anchorKey{KeyID: key.KeyID, Algorithm: key.Algorithm, PublicKeyHex: key.PublicKeyHex})
			}
		}
		anchors = append(anchors, a)
	}
	setting, err := json.Marshal(anchors)
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	f.anchors = string(setting)
	return f
}

// credentialCheckEntry is one call of LogAction.
type credentialCheckEntry struct {
	orgID, userID uuid.UUID
	action        domain.AuditAction
	resourceType  string
	resourceID    uuid.UUID
	metadata      map[string]interface{}
}

// credentialCheckEntries records the audit entries a handler writes, and
// fails each write with err when it is set.
type credentialCheckEntries struct {
	entries []credentialCheckEntry
	err     error
}

func (a *credentialCheckEntries) LogAction(_ context.Context, orgID, userID uuid.UUID, action domain.AuditAction,
	resourceType string, resourceID uuid.UUID, _, _ string, metadata map[string]interface{}) error {
	a.entries = append(a.entries, credentialCheckEntry{orgID, userID, action, resourceType, resourceID, metadata})
	return a.err
}

// listNaming is a revocation list held that names the agents in it.
type listNaming map[string]bool

func (l listNaming) IsRevoked(agentDID string) (bool, error) { return l[agentDID], nil }

// credentialCheck is one handler behind the route's path, with the caller's
// organization and user set as the route's authentication sets them.
type credentialCheck struct {
	app           *fiber.App
	audit         *credentialCheckEntries
	orgID, userID uuid.UUID
}

// newCredentialCheck builds a handler from the value of
// CREDENTIAL_TRUST_ANCHORS and the list held, nil for none. With a zero now
// it is the handler as shipped; otherwise its clock is now and its longest
// life the fixtures' bound.
func newCredentialCheck(t *testing.T, anchorsSetting string, list HeldRevocationList, now time.Time) *credentialCheck {
	t.Helper()
	anchors, err := ParseCredentialTrustAnchors(anchorsSetting)
	if err != nil {
		t.Fatalf("ParseCredentialTrustAnchors: %v", err)
	}
	check := &credentialCheck{audit: &credentialCheckEntries{}, orgID: uuid.New(), userID: uuid.New()}
	h := NewCredentialVerifyHandler(anchors, list, check.audit)
	if !now.IsZero() {
		h.now = func() time.Time { return now }
		h.verify = func(credential []byte, anchors atx.Anchors, revocations atx.RevocationView, now time.Time) atx.Result {
			return atx.VerifyWithin(credential, anchors, revocations, now, credentialFixtureMaxLifetime)
		}
	}
	check.app = fiber.New()
	check.app.Post("/api/v1/credentials/verify", func(c fiber.Ctx) error {
		c.Locals("organization_id", check.orgID)
		c.Locals("user_id", check.userID)
		return c.Next()
	}, h.Verify)
	return check
}

// post sends credential to the route and returns the status and the body.
func (check *credentialCheck) post(t *testing.T, credential []byte) (int, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/credentials/verify", bytes.NewReader(credential))
	req.Header.Set("Content-Type", "application/json")
	resp, err := check.app.Test(req)
	if err != nil {
		t.Fatalf("POST /api/v1/credentials/verify: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("the answer is not a JSON object: %s", raw)
	}
	return resp.StatusCode, body
}

// expectVerdict checks the answer of one check and the one audit entry it
// left: the action, the caller's organization and user, and a metadata of the
// verdict's four members and no other.
func (check *credentialCheck) expectVerdict(t *testing.T, credential []byte, accepted bool, reason atx.Reason, issuerDID, agentID string) {
	t.Helper()
	status, body := check.post(t, credential)
	if status != fiber.StatusOK {
		t.Fatalf("status = %d, want 200: %v", status, body)
	}
	want := map[string]interface{}{"accepted": accepted, "reason": string(reason), "issuerDid": issuerDID, "agentId": agentID}
	if !sameMembers(body, want) {
		t.Errorf("answer = %v, want %v", body, want)
	}
	if len(check.audit.entries) != 1 {
		t.Fatalf("the check left %d audit entries, want 1", len(check.audit.entries))
	}
	entry := check.audit.entries[0]
	wantAction := domain.AuditActionCredentialRefused
	if accepted {
		wantAction = domain.AuditActionCredentialAccepted
	}
	if entry.action != wantAction {
		t.Errorf("audit action = %q, want %q", entry.action, wantAction)
	}
	if entry.orgID != check.orgID || entry.userID != check.userID {
		t.Errorf("the audit entry is not in the caller's organization under the caller's user id")
	}
	if entry.resourceType != "credential" || entry.resourceID != uuid.Nil {
		t.Errorf("audit resource = %q %s, want credential and the nil id", entry.resourceType, entry.resourceID)
	}
	if !sameMembers(entry.metadata, want) {
		t.Errorf("audit metadata = %v, want %v", entry.metadata, want)
	}
}

// sameMembers reports whether got holds exactly the members of want.
func sameMembers(got, want map[string]interface{}) bool {
	if len(got) != len(want) {
		return false
	}
	for name, value := range want {
		if got[name] != value {
			return false
		}
	}
	return true
}

// With the fixture's key as anchor and a list that does not name the agent,
// the credential is accepted, and the check leaves one credential_accepted
// entry with the issuer and the agent id.
func TestCredentialVerify_AcceptsAFixtureUnderItsKey(t *testing.T) {
	for _, name := range []string{"v1_1-baseline-valid.json", "v1_1-baseline-valid-hybrid.json"} {
		t.Run(name, func(t *testing.T) {
			f := loadCredentialFixture(t, name)
			check := newCredentialCheck(t, f.anchors, listNaming{}, f.now)
			check.expectVerdict(t, f.credential, true, "", credentialFixtureIssuer, credentialFixtureAgentID)
		})
	}
}

// With no anchor the same credential is answered UNTRUSTED_ISSUER, and the
// entry names the issuer and the agent id the credential gives.
func TestCredentialVerify_NoAnchorIsUntrustedIssuer(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	check := newCredentialCheck(t, "", listNaming{}, f.now)
	check.expectVerdict(t, f.credential, false, atx.ReasonUntrustedIssuer, credentialFixtureIssuer, credentialFixtureAgentID)
}

// With one byte of a signed member changed the credential is refused.
func TestCredentialVerify_OneByteChangedIsRefused(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	at := bytes.Index(f.credential, []byte(credentialFixtureAgentID+`"`))
	if at < 0 {
		t.Fatal("the fixture does not carry the agent id")
	}
	changed := bytes.Clone(f.credential)
	changed[at+len(credentialFixtureAgentID)-1] = '2'
	if differing := differingBytes(f.credential, changed); differing != 1 {
		t.Fatalf("%d bytes differ, want 1", differing)
	}
	check := newCredentialCheck(t, f.anchors, listNaming{}, f.now)
	check.expectVerdict(t, changed, false, atx.ReasonSignatureInvalid, credentialFixtureIssuer, "agent_conformance_test_002")
}

func differingBytes(a, b []byte) int {
	if len(a) != len(b) {
		return -1
	}
	n := 0
	for i := range a {
		if a[i] != b[i] {
			n++
		}
	}
	return n
}

// With no list held the revocation view cannot answer, and the credential is
// answered REVOCATION_UNKNOWN though its issuer is an anchor.
func TestCredentialVerify_NoListHeldIsRevocationUnknown(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	check := newCredentialCheck(t, f.anchors, nil, f.now)
	check.expectVerdict(t, f.credential, false, atx.ReasonRevocationUnknown, credentialFixtureIssuer, credentialFixtureAgentID)
}

// A list held that cannot answer, as the list client does when its list is
// too old, gives the same answer.
func TestCredentialVerify_AListThatCannotAnswerIsRevocationUnknown(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	check := newCredentialCheck(t, f.anchors, listThatCannotAnswer{}, f.now)
	check.expectVerdict(t, f.credential, false, atx.ReasonRevocationUnknown, credentialFixtureIssuer, credentialFixtureAgentID)
}

type listThatCannotAnswer struct{}

func (listThatCannotAnswer) IsRevoked(string) (bool, error) {
	return false, errors.New("the list held is too old")
}

// The list held is asked by the credential's agentDid: a list that names it
// refuses the credential as REVOKED.
func TestCredentialVerify_AListNamingTheAgentIsRevoked(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	check := newCredentialCheck(t, f.anchors, listNaming{credentialFixtureAgentDID: true}, f.now)
	check.expectVerdict(t, f.credential, false, atx.ReasonRevoked, credentialFixtureIssuer, credentialFixtureAgentID)
}

// The handler as shipped calls atx.Verify with the server's longest life,
// which a fixture's life is far beyond: it is refused for its life, with its
// key as anchor.
func TestCredentialVerify_TheShippedBoundRefusesAFixtureForItsLife(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	check := newCredentialCheck(t, f.anchors, listNaming{}, time.Time{})
	check.expectVerdict(t, f.credential, false, atx.ReasonLifetimeTooLong, credentialFixtureIssuer, credentialFixtureAgentID)
}

// shortLivedCredential is the fixture credential with a life of thirty
// minutes around the clock, signed again by a key made here, and that key as
// the value of CREDENTIAL_TRUST_ANCHORS.
func shortLivedCredential(t *testing.T) (credential []byte, anchors string) {
	t.Helper()
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	var members map[string]interface{}
	if err := json.Unmarshal(f.credential, &members); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	members["issuedAt"] = now.Add(-time.Minute).Format(time.RFC3339)
	members["expiresAt"] = now.Add(29 * time.Minute).Format(time.RFC3339)
	delete(members, "signatures")
	unsigned, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := atx.SignedBytes(unsigned)
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	members["signatures"] = []map[string]string{{
		"keyId":     credentialFixtureIssuer + "#test-key",
		"algorithm": atx.AlgorithmEd25519,
		"value":     base64.StdEncoding.EncodeToString(ed25519.Sign(private, signed)),
	}}
	if credential, err = json.Marshal(members); err != nil {
		t.Fatal(err)
	}
	setting, err := json.Marshal([]map[string]interface{}{{
		"issuerDid": credentialFixtureIssuer,
		"publicKeys": []map[string]string{{
			"keyId":        credentialFixtureIssuer + "#test-key",
			"algorithm":    atx.AlgorithmEd25519,
			"publicKeyHex": hex.EncodeToString(public),
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return credential, string(setting)
}

// The handler as shipped, with atx.Verify, its own clock and the server's
// longest life, accepts a credential of a short life under its issuer's key,
// and answers UNTRUSTED_ISSUER for it with no anchor.
func TestCredentialVerify_AcceptsAShortLivedCredentialAsShipped(t *testing.T) {
	credential, anchors := shortLivedCredential(t)

	check := newCredentialCheck(t, anchors, listNaming{}, time.Time{})
	check.expectVerdict(t, credential, true, "", credentialFixtureIssuer, credentialFixtureAgentID)

	check = newCredentialCheck(t, "", listNaming{}, time.Time{})
	check.expectVerdict(t, credential, false, atx.ReasonUntrustedIssuer, credentialFixtureIssuer, credentialFixtureAgentID)

	check = newCredentialCheck(t, anchors, nil, time.Time{})
	check.expectVerdict(t, credential, false, atx.ReasonRevocationUnknown, credentialFixtureIssuer, credentialFixtureAgentID)
}

// A body that is not a credential is answered with the verifier's reason and
// no name, and still leaves one entry.
func TestCredentialVerify_ABodyThatIsNotACredential(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		reason atx.Reason
	}{
		{"empty", "", atx.ReasonParseError},
		{"not JSON", "not json", atx.ReasonParseError},
		{"a member twice", `{"issuerDid":"did:example:a","issuerDid":"did:example:b"}`, atx.ReasonParseError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := newCredentialCheck(t, "", listNaming{}, time.Time{})
			check.expectVerdict(t, []byte(tc.body), false, tc.reason, "", "")
		})
	}
}

// A name of a refused credential that is longer than the bound is left out
// of the answer and of the entry.
func TestCredentialVerify_ALongNameOfARefusedCredentialIsLeftOut(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	long := strings.Repeat("a", maxCredentialNameLength+1)
	changed := bytes.Replace(f.credential, []byte(`"`+credentialFixtureAgentID+`"`), []byte(`"`+long+`"`), 1)
	if bytes.Equal(changed, f.credential) {
		t.Fatal("the fixture does not carry the agent id")
	}
	check := newCredentialCheck(t, "", listNaming{}, f.now)
	check.expectVerdict(t, changed, false, atx.ReasonUntrustedIssuer, credentialFixtureIssuer, "")
}

// A name of a refused credential that holds a NUL character, which the audit
// log's JSON column does not store, is left out too.
func TestCredentialVerify_ANameWithANULOfARefusedCredentialIsLeftOut(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	changed := bytes.Replace(f.credential, []byte(`"`+credentialFixtureAgentID+`"`), []byte(`"agent\u0000one"`), 1)
	if bytes.Equal(changed, f.credential) {
		t.Fatal("the fixture does not carry the agent id")
	}
	check := newCredentialCheck(t, "", listNaming{}, f.now)
	check.expectVerdict(t, changed, false, atx.ReasonUntrustedIssuer, credentialFixtureIssuer, "")
}

// When the audit entry cannot be written the route answers 500 without a
// verdict.
func TestCredentialVerify_NoVerdictWithoutAnAuditEntry(t *testing.T) {
	f := loadCredentialFixture(t, "v1_1-baseline-valid.json")
	check := newCredentialCheck(t, f.anchors, listNaming{}, f.now)
	check.audit.err = errors.New("the audit log is not reachable")
	status, body := check.post(t, f.credential)
	if status != fiber.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", status)
	}
	for _, member := range []string{"accepted", "reason", "issuerDid", "agentId"} {
		if _, present := body[member]; present {
			t.Errorf("the answer carries %s though no entry was written", member)
		}
	}
}

// A request that carries no organization is answered 401 before any check,
// and leaves no entry.
func TestCredentialVerify_NoOrganizationNoCheck(t *testing.T) {
	audit := &credentialCheckEntries{}
	h := NewCredentialVerifyHandler(atx.Anchors{}, nil, audit)
	h.verify = func([]byte, atx.Anchors, atx.RevocationView, time.Time) atx.Result {
		t.Error("a request without an organization reached the verifier")
		return atx.Result{}
	}
	app := fiber.New()
	app.Post("/api/v1/credentials/verify", h.Verify)
	resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/v1/credentials/verify", strings.NewReader("{}")))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
	if len(audit.entries) != 0 {
		t.Errorf("the request left %d audit entries, want 0", len(audit.entries))
	}
}

// The setting is empty by default and then holds no issuer. A value holds
// each issuer with its keys, and an issuer with a key of each algorithm.
func TestParseCredentialTrustAnchors_ReadsIssuersAndKeys(t *testing.T) {
	anchors, err := ParseCredentialTrustAnchors("")
	if err != nil || len(anchors.Issuers) != 0 {
		t.Fatalf("the empty value: %d issuers, %v; want none", len(anchors.Issuers), err)
	}
	if anchors, err = ParseCredentialTrustAnchors("[]"); err != nil || len(anchors.Issuers) != 0 {
		t.Fatalf("an empty array: %d issuers, %v; want none", len(anchors.Issuers), err)
	}

	f := loadCredentialFixture(t, "v1_1-baseline-valid-hybrid.json")
	anchors, err = ParseCredentialTrustAnchors(f.anchors)
	if err != nil {
		t.Fatalf("the hybrid fixture's anchors: %v", err)
	}
	if len(anchors.Issuers) != 1 || anchors.Issuers[0].DID != credentialFixtureIssuer {
		t.Fatalf("issuers = %+v, want the fixture's one", anchors.Issuers)
	}
	var algorithms []string
	for _, key := range anchors.Issuers[0].Keys {
		algorithms = append(algorithms, key.Algorithm)
	}
	sort.Strings(algorithms)
	if len(algorithms) < 2 || algorithms[0] != atx.AlgorithmEd25519 || algorithms[len(algorithms)-1] != atx.AlgorithmMLDSA65 {
		t.Errorf("key algorithms = %v, want both Ed25519 and ML-DSA-65", algorithms)
	}
}

// A value that is not a list of issuers with their keys is an error, and the
// error does not quote the value.
func TestParseCredentialTrustAnchors_RefusesAValueItCannotRead(t *testing.T) {
	const key = "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	issuer := func(did, keys string) string { return `{"issuerDid":"` + did + `","publicKeys":[` + keys + `]}` }
	ed := `{"algorithm":"Ed25519","publicKeyHex":"` + key + `"}`
	for _, tc := range []struct {
		name, value, want string
	}{
		{"not JSON", "did:example:issuer=" + key, "is not a JSON array of issuers"},
		{"an object", issuer("did:example:issuer", ed), "is not a JSON array of issuers"},
		{"no issuerDid", "[" + issuer("", ed) + "]", "issuer 0 has no issuerDid"},
		{"no key", "[" + issuer("did:example:issuer", "") + "]", "issuer 0 has no publicKeys"},
		{"an issuer twice", "[" + issuer("did:example:issuer", ed) + "," + issuer("did:example:issuer", ed) + "]", "issuer 1 is named twice"},
		{"a key that is not hex", "[" + issuer("did:example:issuer", `{"algorithm":"Ed25519","publicKeyHex":"zz"}`) + "]", "publicKeyHex is not hex"},
		{"a key of another length", "[" + issuer("did:example:issuer", `{"algorithm":"Ed25519","publicKeyHex":"d75a"}`) + "]", "a key of 2 bytes is not an Ed25519 key"},
		{"a key of one algorithm named as the other", "[" + issuer("did:example:issuer", `{"algorithm":"ML-DSA-65","publicKeyHex":"`+key+`"}`) + "]", "a key of 32 bytes is not an ML-DSA-65 key"},
		{"another algorithm", "[" + issuer("did:example:issuer", `{"algorithm":"RSA","publicKeyHex":"`+key+`"}`) + "]", "algorithm is not Ed25519 or ML-DSA-65"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			anchors, err := ParseCredentialTrustAnchors(tc.value)
			if err == nil {
				t.Fatalf("no error; %d issuers", len(anchors.Issuers))
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to say %q", err, tc.want)
			}
			if strings.Contains(err.Error(), key) {
				t.Errorf("the error quotes a key: %q", err)
			}
			if len(anchors.Issuers) != 0 {
				t.Errorf("an unreadable value left %d issuers", len(anchors.Issuers))
			}
		})
	}
}
