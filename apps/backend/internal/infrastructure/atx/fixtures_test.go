package atx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"text/tabwriter"
	"time"
)

// fixtureDir is the folder of the fixtures the Java SDK holds, from this
// package's directory. The fixtures are read where they are: no copy is kept
// here, so the two cannot drift apart.
var fixtureDir = filepath.Join("..", "..", "..", "..", "..", "sdk", "java", "src", "test", "resources", "atx-fixtures")

// fixtureMaxLifetime is the longest life the replay of the fixtures allows.
// The fixtures are issued in 2026 and expire at the end of 2099, far beyond
// MaxLifetime, and their times are under their signatures, so they cannot be
// shortened. The replay therefore states its own bound. Verify, with
// MaxLifetime, refuses them: TestFixtures_NoneIsAcceptedWithTheServersLongestLife.
const fixtureMaxLifetime = 75 * 366 * 24 * time.Hour

// fixtureVerdicts pins the verdict of each fixture by name: "ACCEPT", or
// "REJECT" and the reason. The reasons are the names the fixtures write in
// expected.rejectCategory, and the replay also checks each fixture's own
// expected member against this table.
var fixtureVerdicts = map[string]string{
	"baseline-valid.json":                         "ACCEPT",
	"baseline-valid-hybrid.json":                  "ACCEPT",
	"threshold-2of3-cosignature.json":             "ACCEPT",
	"tampered-signature.json":                     "REJECT SIGNATURE_INVALID",
	"expired.json":                                "REJECT EXPIRED",
	"revoked.json":                                "REJECT REVOKED",
	"wrong-issuer.json":                           "REJECT UNTRUSTED_ISSUER",
	"malformed-schema.json":                       "REJECT UNSUPPORTED_VERSION",
	"cross-issuer-key.json":                       "REJECT SIGNATURE_INVALID",
	"v1_1-baseline-valid.json":                    "ACCEPT",
	"v1_1-baseline-valid-hybrid.json":             "ACCEPT",
	"v1_1-hybrid-mldsa-tampered.json":             "REJECT SIGNATURE_INVALID",
	"v1_1-no-transparency-log-index.json":         "ACCEPT",
	"v1_1-declared-purpose-valid.json":            "ACCEPT",
	"v1_1-tampered-capabilities.json":             "REJECT SIGNATURE_INVALID",
	"v1_1-tampered-declared-purpose.json":         "REJECT SIGNATURE_INVALID",
	"v1_1-cross-issuer-key.json":                  "REJECT SIGNATURE_INVALID",
	"v1_1-untrusted-chain-authority.json":         "REJECT SIGNATURE_INVALID",
	"v1_1-declared-purpose-empty-whitespace.json": "ACCEPT",
	"v1_1-declared-purpose-array-injected.json":   "REJECT SIGNATURE_INVALID",
	"v1_1-declared-purpose-string-injected.json":  "REJECT SIGNATURE_INVALID",
	"v1_1-duplicate-purpose-member.json":          "REJECT PARSE_ERROR",
	"v1_1-case-variant-member.json":               "REJECT PARSE_ERROR",
}

// fixture is one fixture file as the replay reads it.
type fixture struct {
	name string
	// credential is the atx member byte for byte, so a duplicate member the
	// fixture wrote is still there.
	credential  []byte
	anchors     Anchors
	revocations RevocationView
	now         time.Time
	// expected is the verdict the fixture itself pins, in the form of
	// fixtureVerdicts, and reasonContains its expected.reasonContains.
	expected       string
	reasonContains string
}

type fixtureKey struct {
	Algorithm    string `json:"algorithm"`
	PublicKeyHex string `json:"publicKeyHex"`
	KeyID        string `json:"keyId"`
}

type fixtureFile struct {
	VerifierState struct {
		Clock          string       `json:"clockRfc3339"`
		TrustedIssuers []string     `json:"trustedIssuers"`
		PublicKeys     []fixtureKey `json:"publicKeys"`
		CRL            *struct {
			Entries []struct {
				AgentID string `json:"agentId"`
			} `json:"entries"`
		} `json:"crl"`
	} `json:"verifierState"`
	Expected struct {
		VerifyResult   string `json:"verifyResult"`
		RejectCategory string `json:"rejectCategory"`
		ReasonContains string `json:"reasonContains"`
	} `json:"expected"`
	ATX json.RawMessage `json:"atx"`
}

// fixtureNames lists the fixture files. It fails the test, and does not skip
// it, when the folder cannot be read.
func fixtureNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(fixtureDir)
	if err != nil {
		t.Fatalf("the fixture folder %s cannot be read: %v", fixtureDir, err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

// loadFixture reads one fixture the way the Java conformance test does: the
// clock, the trusted issuers, the keys and the revocation entries from
// verifierState, and the credential from the bytes of atx.
//
// A fixture names the issuer of a key by the part of its keyId before "#".
// The loader binds each key to that issuer when verifierState trusts it. A
// key of an issuer the fixture does not trust has no anchor to be bound to
// and is left out. An issuer publishes keys of two algorithms when the
// fixture gives it a key of each.
func loadFixture(t *testing.T, name string) fixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	var file fixtureFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	if len(file.ATX) == 0 {
		t.Fatalf("fixture %s has no atx member", name)
	}
	f := fixture{name: name, credential: file.ATX, reasonContains: file.Expected.ReasonContains}
	if f.now, err = time.Parse(time.RFC3339, file.VerifierState.Clock); err != nil {
		t.Fatalf("fixture %s: clockRfc3339: %v", name, err)
	}
	f.expected = file.Expected.VerifyResult
	if file.Expected.RejectCategory != "" {
		f.expected += " " + file.Expected.RejectCategory
	}

	issuers := map[string]*Issuer{}
	for _, did := range file.VerifierState.TrustedIssuers {
		issuers[did] = &Issuer{DID: did}
	}
	for _, key := range file.VerifierState.PublicKeys {
		did, _, bound := strings.Cut(key.KeyID, "#")
		if !bound {
			t.Fatalf("fixture %s: key %q names no issuer", name, key.KeyID)
		}
		issuer, trusted := issuers[did]
		if !trusted {
			continue
		}
		public, err := hex.DecodeString(key.PublicKeyHex)
		if err != nil {
			t.Fatalf("fixture %s: key %q: %v", name, key.KeyID, err)
		}
		issuer.Keys = append(issuer.Keys, Key{KeyID: key.KeyID, Algorithm: key.Algorithm, Public: public})
	}
	for _, did := range file.VerifierState.TrustedIssuers {
		issuer := issuers[did]
		issuer.TwoAlgorithms = hasAlgorithm(issuer.Keys, AlgorithmEd25519) && hasAlgorithm(issuer.Keys, AlgorithmMLDSA65)
		f.anchors.Issuers = append(f.anchors.Issuers, *issuer)
	}

	revoked := map[string]bool{}
	if file.VerifierState.CRL != nil {
		for _, entry := range file.VerifierState.CRL.Entries {
			revoked[entry.AgentID] = true
		}
	}
	f.revocations = RevocationFunc(func(agentID, _ string) (bool, error) { return revoked[agentID], nil })
	return f
}

func verdictOf(r Result) string {
	if r.Accepted {
		return "ACCEPT"
	}
	return "REJECT " + string(r.Reason)
}

// The folder must be there and hold the 23 fixtures the table names. A
// missing folder or a missing file fails: a replay that skipped would pass
// while proving nothing.
func TestFixtures_TheFolderHoldsThe23FixturesTheTableNames(t *testing.T) {
	names := fixtureNames(t)
	if len(names) < 23 {
		t.Fatalf("the fixture folder %s holds %d fixtures, fewer than 23: %v", fixtureDir, len(names), names)
	}
	onDisk := map[string]bool{}
	for _, name := range names {
		onDisk[name] = true
		if _, pinned := fixtureVerdicts[name]; !pinned {
			t.Errorf("fixture %s is in the folder and has no pinned verdict", name)
		}
	}
	for name := range fixtureVerdicts {
		if !onDisk[name] {
			t.Errorf("fixture %s has a pinned verdict and is not in the folder", name)
		}
	}
	if len(fixtureVerdicts) != 23 {
		t.Errorf("the table pins %d fixtures, not 23", len(fixtureVerdicts))
	}
}

// Test (a): every fixture, by name, reaches its pinned verdict, and its
// refusal says what the fixture's reasonContains asks for.
func TestFixtures_EachReachesItsPinnedVerdict(t *testing.T) {
	names := fixtureNames(t)
	if len(names) < 23 {
		t.Fatalf("the fixture folder %s holds %d fixtures, fewer than 23", fixtureDir, len(names))
	}
	var table bytes.Buffer
	w := tabwriter.NewWriter(&table, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "fixture\texpected\tgot")
	for _, name := range names {
		f := loadFixture(t, name)
		pinned, ok := fixtureVerdicts[name]
		if !ok {
			t.Errorf("fixture %s has no pinned verdict", name)
			continue
		}
		if f.expected != pinned {
			t.Errorf("fixture %s itself expects %q and the table pins %q", name, f.expected, pinned)
		}
		result := VerifyWithin(f.credential, f.anchors, f.revocations, f.now, fixtureMaxLifetime)
		got := verdictOf(result)
		fmt.Fprintf(w, "%s\t%s\t%s\n", name, pinned, got)
		if got != pinned {
			t.Errorf("fixture %s: expected %q, got %q (%s)", name, pinned, got, result.Detail)
		}
		if !strings.Contains(strings.ToLower(result.Detail), strings.ToLower(f.reasonContains)) {
			t.Errorf("fixture %s: the refusal %q does not say %q", name, result.Detail, f.reasonContains)
		}
		if result.Accepted && (result.Reason != "" || result.Detail != "") {
			t.Errorf("fixture %s: accepted with reason %q and detail %q", name, result.Reason, result.Detail)
		}
	}
	w.Flush()
	t.Logf("\n%s", table.String())
}

// The fixtures live for more than seventy years. With the server's longest
// life none of them is accepted, and each one the replay accepts is refused
// for its life.
func TestFixtures_NoneIsAcceptedWithTheServersLongestLife(t *testing.T) {
	for _, name := range fixtureNames(t) {
		f := loadFixture(t, name)
		result := Verify(f.credential, f.anchors, f.revocations, f.now)
		if result.Accepted {
			t.Errorf("fixture %s is accepted with a life longer than %s", name, MaxLifetime)
		}
		if fixtureVerdicts[name] == "ACCEPT" && result.Reason != ReasonLifetimeTooLong {
			t.Errorf("fixture %s: expected %s, got %s (%s)", name, ReasonLifetimeTooLong, result.Reason, result.Detail)
		}
	}
}

// The signed bytes of the hybrid fixture are pinned by their SHA-256 and
// their length. Both of its signatures, made by an issuer this package never
// saw, verify over them, which is what proves the bytes.
func TestFixtures_TheSignedBytesOfTheHybridFixtureArePinned(t *testing.T) {
	const (
		wantSum    = "5ea38237161ec06e83eb23c5829aed20e31c9ea02c8e061fb68352b0ac486b03"
		wantLength = 914
	)
	f := loadFixture(t, "v1_1-baseline-valid-hybrid.json")
	signed, err := SignedBytes(f.credential)
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	sum := sha256.Sum256(signed)
	t.Logf("v1_1-baseline-valid-hybrid.json: signed bytes SHA-256 %s, length %d", hex.EncodeToString(sum[:]), len(signed))
	if got := hex.EncodeToString(sum[:]); got != wantSum || len(signed) != wantLength {
		t.Errorf("signed bytes: SHA-256 %s and length %d, want %s and %d\n%s", got, len(signed), wantSum, wantLength, signed)
	}

	// The one-signature fixture carries the same covered members, so its
	// bytes are the same bytes.
	single, err := SignedBytes(loadFixture(t, "v1_1-baseline-valid.json").credential)
	if err != nil {
		t.Fatalf("SignedBytes: %v", err)
	}
	if !bytes.Equal(single, signed) {
		t.Errorf("the one-signature fixture has other signed bytes:\n%s\n%s", single, signed)
	}
}
