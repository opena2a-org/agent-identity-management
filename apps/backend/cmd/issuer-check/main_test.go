package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
)

// checkAgents is a store of revoked agents. Every agent of revoked is alive,
// dated at the first read, and each list gets the next number.
type checkAgents struct {
	revoked []uuid.UUID
	at      time.Time
	number  int64
}

func (a *checkAgents) LiveRevoked(_ context.Context, life time.Duration) ([]domain.RevokedAgent, error) {
	if life <= 0 {
		return nil, errors.New("the entry life is not positive")
	}
	if a.at.IsZero() {
		a.at = time.Now()
	}
	live := make([]domain.RevokedAgent, 0, len(a.revoked))
	for _, id := range a.revoked {
		live = append(live, domain.RevokedAgent{ID: id, RevokedAt: a.at})
	}
	return live, nil
}

func (a *checkAgents) NextList(ctx context.Context, life time.Duration) (int64, []domain.RevokedAgent, error) {
	live, err := a.LiveRevoked(ctx, life)
	if err != nil {
		return 0, nil, err
	}
	a.number++
	return a.number, live, nil
}

// newRing returns a signing key ring derived from a master key the test draws.
func newRing(t *testing.T) *crypto.SigningKeyRing {
	t.Helper()
	master := make([]byte, 32)
	if _, err := rand.Read(master); err != nil {
		t.Fatal(err)
	}
	kv, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	if err != nil {
		t.Fatal(err)
	}
	ring, err := crypto.LoadSigningKeyRing(kv, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

// signedList returns a list of the revoked agents of agents that the issuer
// key of ring signed.
func signedList(t *testing.T, ring *crypto.SigningKeyRing, agents *checkAgents) *application.IssuerRevocationList {
	t.Helper()
	list, err := application.NewIssuerRevocationList(agents, ring.Key(crypto.PurposeATCIssuer), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := list.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	return list
}

// issuer is a test server with the server's two issuer routes, on a loopback
// http address. A test may take the document away or replace the list's body.
type issuer struct {
	*httptest.Server
	mu         sync.Mutex
	noDocument bool
	listBody   []byte
}

func newIssuer(t *testing.T, ring *crypto.SigningKeyRing, list *application.IssuerRevocationList) *issuer {
	t.Helper()
	handler := handlers.NewIssuerHandler(ring, list)
	app := fiber.New()
	app.Get("/.well-known/atp", handler.GetDiscovery)
	app.Get("/.well-known/atp/revocations", handler.GetRevocationList)

	s := &issuer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		noDocument, listBody := s.noDocument, s.listBody
		s.mu.Unlock()
		switch {
		case noDocument && strings.HasPrefix(r.URL.Path, "/.well-known/"):
			http.NotFound(w, r)
			return
		case listBody != nil && r.URL.Path == "/.well-known/atp/revocations":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(listBody)
			return
		}
		resp, err := app.Test(httptest.NewRequest(r.Method, r.URL.RequestURI(), nil))
		if err != nil {
			http.Error(w, "the app did not answer", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for name, values := range resp.Header {
			w.Header()[name] = values
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(s.Close)
	return s
}

// runCheck runs the command and returns its exit code and what it wrote.
func runCheck(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// oneLine fails the test unless s is one line that ends in a newline.
func oneLine(t *testing.T, s string) string {
	t.Helper()
	if !strings.HasSuffix(s, "\n") || strings.Count(s, "\n") != 1 {
		t.Fatalf("not one line: %q", s)
	}
	return strings.TrimSuffix(s, "\n")
}

// Test f: against a server that serves the document and a list its issuer key
// signed, the command exits 0 and prints one line from what it read back.
func TestIssuerCheckExitsZeroAgainstAServer(t *testing.T) {
	ring := newRing(t)
	agents := &checkAgents{}
	s := newIssuer(t, ring, signedList(t, ring, agents))

	code, stdout, stderr := runCheck(s.URL)
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	want := "Issuer ready at " + s.URL + ": 1 key published, revocation list signed, 0 entries, read back and consistent."
	if got := oneLine(t, stdout); got != want {
		t.Fatalf("line\n got %q\nwant %q", got, want)
	}

	// The counts are the ones read back: two revoked agents, two entries.
	agents.revoked = []uuid.UUID{uuid.New(), uuid.New()}
	s2 := newIssuer(t, ring, signedList(t, ring, agents))
	code, stdout, _ = runCheck("-timeout", "5s", s2.URL)
	if code != 0 || !strings.Contains(stdout, "revocation list signed, 2 entries, read back and consistent.") {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
}

// Test f: a list signed by another key than the document lists, and a list
// changed after signing, exit non-zero with a line that names the signature.
func TestIssuerCheckRefusesAWrongSignature(t *testing.T) {
	ring := newRing(t)
	agents := &checkAgents{revoked: []uuid.UUID{uuid.New()}}
	list := signedList(t, ring, agents)
	s := newIssuer(t, ring, list)

	s.listBody = signedList(t, newRing(t), agents).Held().Body
	code, stdout, stderr := runCheck(s.URL)
	if code != 1 || stdout != "" {
		t.Fatalf("a list signed by another key: exit %d, stdout %q", code, stdout)
	}
	line := oneLine(t, stderr)
	if !strings.HasPrefix(line, "issuer-check: the revocation list at "+s.URL+"/.well-known/atp/revocations was refused: ") ||
		!strings.Contains(line, "signature") {
		t.Fatalf("line %q", line)
	}

	body := string(list.Held().Body)
	changed := strings.Replace(body, domain.BuildAgentDID(agents.revoked[0]), domain.BuildAgentDID(uuid.New()), 1)
	if changed == body {
		t.Fatal("the list does not name the revoked agent")
	}
	s.mu.Lock()
	s.listBody = []byte(changed)
	s.mu.Unlock()
	code, stdout, stderr = runCheck(s.URL)
	if code != 1 || stdout != "" || !strings.Contains(oneLine(t, stderr), "signature by") || !strings.Contains(stderr, "does not verify") {
		t.Fatalf("a list changed after signing: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// Test f: a server with no discovery document exits non-zero with a line that
// says so.
func TestIssuerCheckSaysWhenTheDocumentIsMissing(t *testing.T) {
	ring := newRing(t)
	s := newIssuer(t, ring, signedList(t, ring, &checkAgents{}))
	s.noDocument = true

	code, stdout, stderr := runCheck(s.URL)
	want := "issuer-check: the discovery document at " + s.URL + "/.well-known/atp was not read: it answered 404"
	if code != 1 || stdout != "" || oneLine(t, stderr) != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want %q", code, stdout, stderr, want)
	}
}

// Test f: http is refused for an address that is not loopback, before any
// request is made, and accepted for loopback addresses.
func TestIssuerCheckAcceptsHTTPForLoopbackOnly(t *testing.T) {
	for _, address := range []string{
		"http://issuer.example.test",
		"http://issuer.example.test:8080/",
		"http://192.0.2.10:8080",
		"http://localhost.example.test",
		"http://[2001:db8::1]:8080",
	} {
		code, stdout, stderr := runCheck("-timeout", "1s", address)
		if code != 1 || stdout != "" {
			t.Fatalf("%s: exit %d, stdout %q", address, code, stdout)
		}
		line := oneLine(t, stderr)
		if !strings.Contains(line, "http is accepted for a loopback address only") {
			t.Fatalf("%s: line %q", address, line)
		}
	}
	for _, host := range []string{"localhost", "127.0.0.1", "127.8.9.10", "::1"} {
		if !loopback(host) {
			t.Errorf("%s is a loopback host", host)
		}
	}
	for _, host := range []string{"issuer.example.test", "192.0.2.10", "0.0.0.0", "10.0.0.1", "2001:db8::1", ""} {
		if loopback(host) {
			t.Errorf("%s is not a loopback host", host)
		}
	}

	// Another scheme, and an address that is no URL with a host, are refused too.
	for _, address := range []string{"ftp://localhost/", "localhost:8080", "/.well-known/atp"} {
		if code, stdout, stderr := runCheck(address); code != 1 || stdout != "" || !strings.HasPrefix(stderr, "issuer-check: ") {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", address, code, stdout, stderr)
		}
	}
}

// A document on a loopback http address that names a list on an http address
// that is not loopback is refused, and the list is not read.
func TestIssuerCheckAppliesTheRuleToTheListAddress(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"endpoints":{"revocations":"http://issuer.example.test/list"},"publicKeys":[]}`)
	}))
	defer s.Close()
	code, stdout, stderr := runCheck(s.URL)
	if code != 1 || stdout != "" || !strings.Contains(oneLine(t, stderr), "the list address http://issuer.example.test/list the discovery document names: http is accepted for a loopback address only") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// The help text says which addresses http is accepted for, and a usage error
// exits 2.
func TestIssuerCheckUsage(t *testing.T) {
	if !strings.Contains(usage, "An http URL is accepted for a loopback address") || !strings.Contains(usage, "for nothing else") {
		t.Fatalf("the help text does not say when http is accepted: %q", usage)
	}
	code, stdout, stderr := runCheck("-h")
	if code != 0 || stdout != "" || stderr != usage {
		t.Fatalf("-h: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	for _, args := range [][]string{{}, {"https://a.example.test", "https://b.example.test"}, {"-timeout", "0s", "https://a.example.test"}} {
		if code, stdout, _ := runCheck(args...); code != 2 || stdout != "" {
			t.Fatalf("%v: exit %d, stdout %q", args, code, stdout)
		}
	}
}

// issuerKey returns the public key of the issuer key of ring.
func issuerKey(ring *crypto.SigningKeyRing) []byte {
	return ring.Key(crypto.PurposeATCIssuer).PublicKey()
}

// signatureValues returns the signature values a list body carries, decoded.
func signatureValues(t *testing.T, body []byte) [][]byte {
	t.Helper()
	var list struct {
		Signatures []struct {
			Value string `json:"value"`
		} `json:"signatures"`
	}
	if err := json.Unmarshal(body, &list); err != nil || len(list.Signatures) == 0 {
		t.Fatalf("the list body carries no signature that can be read: %v", err)
	}
	values := make([][]byte, 0, len(list.Signatures))
	for _, s := range list.Signatures {
		value, err := base64.StdEncoding.DecodeString(s.Value)
		if err != nil {
			t.Fatalf("a signature value is not base64 (%d characters)", len(s.Value))
		}
		values = append(values, value)
	}
	return values
}

// requireNoKeyMaterial fails the test when what the command wrote holds one
// of values as hex or base64, or one of texts as it is. Its failure prints
// lengths and no value.
func requireNoKeyMaterial(t *testing.T, written string, values [][]byte, texts ...string) {
	t.Helper()
	lower := strings.ToLower(written)
	for i, value := range values {
		if len(value) == 0 {
			continue
		}
		found := strings.Contains(lower, hex.EncodeToString(value))
		for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			found = found || strings.Contains(written, encoding.EncodeToString(value))
		}
		if found {
			t.Fatalf("the output, %d bytes long, holds value %d of %d bytes as hex or base64", len(written), i, len(value))
		}
	}
	for i, text := range texts {
		if text != "" && strings.Contains(written, text) {
			t.Fatalf("the output, %d bytes long, holds text %d of %d characters", len(written), i, len(text))
		}
	}
}

// randomHex returns n random bytes as hex.
func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// Test f: with the issuer's key given, the line says the list was verified
// under it; without, it says the document and the list are consistent.
func TestIssuerCheckVerifiesUnderTheKeyGiven(t *testing.T) {
	ring := newRing(t)
	list := signedList(t, ring, &checkAgents{})
	s := newIssuer(t, ring, list)
	key := hex.EncodeToString(issuerKey(ring))
	material := append(signatureValues(t, list.Held().Body), issuerKey(ring))

	code, stdout, stderr := runCheck("-key", key, s.URL)
	if code != 0 || stderr != "" {
		t.Fatalf("with the issuer's key: exit %d, stderr %d bytes", code, len(stderr))
	}
	want := "Issuer ready at " + s.URL + ": 1 key published, revocation list signed, 0 entries, read back and verified under the key given."
	if got := oneLine(t, stdout); got != want {
		t.Fatalf("line\n got %q\nwant %q", got, want)
	}
	requireNoKeyMaterial(t, stdout, material, key)

	// The key in upper case is the same key.
	if code, stdout, _ := runCheck("-key="+strings.ToUpper(key), s.URL); code != 0 || !strings.HasSuffix(stdout, "verified under the key given.\n") {
		t.Fatalf("with the issuer's key in upper case: exit %d", code)
	}

	code, stdout, stderr = runCheck(s.URL)
	if code != 0 || stderr != "" {
		t.Fatalf("without a key: exit %d, stderr %q", code, stderr)
	}
	line := oneLine(t, stdout)
	if !strings.HasSuffix(line, ", read back and consistent.") || strings.Contains(line, "verified") {
		t.Fatalf("without a key the line is %q", line)
	}
	requireNoKeyMaterial(t, stdout, material)
}

// Test f: with a key the document does not list, and with a list another key
// signed, the command exits 1 and names no key.
func TestIssuerCheckRefusesAnotherKeyThanTheOneGiven(t *testing.T) {
	ring, other := newRing(t), newRing(t)
	agents := &checkAgents{}
	list := signedList(t, ring, agents)
	s := newIssuer(t, ring, list)
	key, otherKey := hex.EncodeToString(issuerKey(ring)), hex.EncodeToString(issuerKey(other))
	byOther := signedList(t, other, agents).Held().Body
	material := append(append(signatureValues(t, list.Held().Body), signatureValues(t, byOther)...), issuerKey(ring), issuerKey(other))

	code, stdout, stderr := runCheck("-key", otherKey, s.URL)
	if code != 1 || stdout != "" {
		t.Fatalf("with another key: exit %d, stdout %d bytes", code, len(stdout))
	}
	want := "issuer-check: the discovery document at " + s.URL + "/.well-known/atp was refused: revocation list signature: the discovery document does not list the key this reader trusts"
	if line := oneLine(t, stderr); line != want {
		t.Fatalf("line\n got %q\nwant %q", line, want)
	}
	requireNoKeyMaterial(t, stderr, material, key, otherKey)

	// The document lists the key given and another key signed the list.
	s.mu.Lock()
	s.listBody = byOther
	s.mu.Unlock()
	code, stdout, stderr = runCheck("-key", key, s.URL)
	if code != 1 || stdout != "" {
		t.Fatalf("a list signed by another key: exit %d, stdout %d bytes", code, len(stdout))
	}
	want = "issuer-check: the revocation list at " + s.URL + "/.well-known/atp/revocations was refused: revocation list signature: the list is not signed by the key this reader trusts"
	if line := oneLine(t, stderr); line != want {
		t.Fatalf("line\n got %q\nwant %q", line, want)
	}
	requireNoKeyMaterial(t, stderr, material, key, otherKey)
}

// Test f: a -key that is not 64 hex characters is a usage error with a fixed
// text, and the value is not in the output. No request is made.
func TestIssuerCheckRefusesABadKeyAsAUsageError(t *testing.T) {
	var requests atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	defer s.Close()

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	good := hex.EncodeToString(raw)
	for name, value := range map[string]string{
		"empty":             "",
		"31 bytes":          good[:62],
		"33 bytes":          good + "00",
		"63 characters":     good[:63],
		"not hex":           good[:63] + "g",
		"base64":            base64.StdEncoding.EncodeToString(raw),
		"hex with a prefix": "0x" + good[:62],
		"hex with a space":  good[:32] + " " + good[33:],
	} {
		code, stdout, stderr := runCheck("-key", value, s.URL)
		if code != 2 || stdout != "" || stderr != badKeyText+"\n" {
			t.Fatalf("%s: exit %d, stdout %d bytes, stderr %d bytes, want exit 2 and the fixed text", name, code, len(stdout), len(stderr))
		}
		requireNoKeyMaterial(t, stderr, [][]byte{raw}, value, good)
	}
	// -key with no value is a usage error too.
	if code, stdout, _ := runCheck(s.URL, "-key"); code != 2 || stdout != "" {
		t.Fatalf("an address before -key: exit %d", code)
	}
	if code, _, _ := runCheck("-key"); code != 2 {
		t.Fatalf("-key with no value: exit %d", code)
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("%d requests were made for a usage error", n)
	}
}

// plantedIssuer is what test g plants: the discovery document and the signed
// list of one issuer, a plain http loopback server that serves both and
// counts the connections made to it, and the issuer's key.
type plantedIssuer struct {
	plain       *httptest.Server
	connections atomic.Int64
	document    map[string]any
	list        []byte
	key         []byte
}

// documentNaming returns the planted document with revocations as its list
// address.
func (p *plantedIssuer) documentNaming(t *testing.T, revocations string) []byte {
	t.Helper()
	doc := map[string]any{}
	for name, value := range p.document {
		doc[name] = value
	}
	doc["endpoints"] = map[string]any{"revocations": revocations}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func plantIssuer(t *testing.T) *plantedIssuer {
	t.Helper()
	ring := newRing(t)
	list := signedList(t, ring, &checkAgents{})
	source := newIssuer(t, ring, list)
	resp, err := http.Get(source.URL + "/.well-known/atp")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	p := &plantedIssuer{list: list.Held().Body, key: issuerKey(ring)}
	if err := json.NewDecoder(resp.Body).Decode(&p.document); err != nil {
		t.Fatal(err)
	}
	p.plain = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/.well-known/atp" {
			_, _ = w.Write(p.documentNaming(t, "/list"))
			return
		}
		_, _ = w.Write(p.list)
	}))
	p.plain.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			p.connections.Add(1)
		}
	}
	p.plain.Start()
	t.Cleanup(p.plain.Close)
	return p
}

// startTLS starts a TLS test server with handler and makes the command trust
// its certificate for the length of the test.
func startTLS(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewTLSServer(handler)
	t.Cleanup(s.Close)
	before := httpsTransport
	httpsTransport = s.Client().Transport
	t.Cleanup(func() { httpsTransport = before })
	return s
}

// Test g: a run that started at an https address makes no connection to an
// http address, loopback or not: not for the list address the document
// names, and not for a redirect. The http server would have answered with a
// list that passes.
func TestIssuerCheckFromHTTPSMakesNoHTTPConnection(t *testing.T) {
	p := plantIssuer(t)
	const refusal = "http is accepted only in a run that started at an http loopback address, and this one started at https"

	// The http server answers a run that started at it with a list that
	// passes, so a refusal below is the rule's and not the server's.
	code, stdout, stderr := runCheck("-key", hex.EncodeToString(p.key), p.plain.URL)
	if code != 0 || !strings.HasSuffix(stdout, "verified under the key given.\n") {
		t.Fatalf("an http loopback start: exit %d, stderr %q", code, stderr)
	}
	if p.connections.Load() == 0 {
		t.Fatal("the http server counted no connection for a run that read it")
	}
	p.connections.Store(0)

	cases := []struct {
		name    string
		handler http.HandlerFunc
		says    string
	}{
		{"the document names an http loopback list address", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(p.documentNaming(t, p.plain.URL+"/list"))
		}, "the list address " + p.plain.URL + "/list the discovery document names: " + refusal},
		{"the list address redirects to http loopback", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/list" {
				http.Redirect(w, r, p.plain.URL+"/list", http.StatusFound)
				return
			}
			_, _ = w.Write(p.documentNaming(t, "/list"))
		}, "refused a redirect to " + p.plain.URL + "/list: " + refusal},
		{"the document's address redirects to http loopback", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, p.plain.URL+"/.well-known/atp", http.StatusTemporaryRedirect)
		}, "refused a redirect to " + p.plain.URL + "/.well-known/atp: " + refusal},
		{"the document names an http address off loopback", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(p.documentNaming(t, "http://issuer.example.test/list"))
		}, "http is accepted for a loopback address only"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := startTLS(t, tc.handler)
			for _, args := range [][]string{{s.URL}, {"-key", hex.EncodeToString(p.key), s.URL}} {
				code, stdout, stderr := runCheck(args...)
				if code != 1 || stdout != "" {
					t.Fatalf("exit %d, stdout %d bytes", code, len(stdout))
				}
				if line := oneLine(t, stderr); !strings.Contains(line, tc.says) {
					t.Fatalf("line %q does not say %q", line, tc.says)
				}
				requireNoKeyMaterial(t, stderr, append(signatureValues(t, p.list), p.key), hex.EncodeToString(p.key))
			}
			if n := p.connections.Load(); n != 0 {
				t.Fatalf("%d connections were made to the http server", n)
			}
		})
	}

	// An https start that stays on https passes.
	s := startTLS(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/list" {
			_, _ = w.Write(p.list)
			return
		}
		_, _ = w.Write(p.documentNaming(t, "/list"))
	})
	if code, stdout, stderr := runCheck(s.URL); code != 0 || !strings.HasSuffix(stdout, "read back and consistent.\n") {
		t.Fatalf("an https start that stays on https: exit %d, stderr %q", code, stderr)
	}
	if n := p.connections.Load(); n != 0 {
		t.Fatalf("%d connections were made to the http server", n)
	}
}

// Test g: a plain http connection is made only to a loopback IP address. A
// name that passes as localhost and resolves off loopback is refused when the
// connection is made. The resolver is a stand-in.
func TestIssuerCheckConnectsOverHTTPOnlyToALoopbackIP(t *testing.T) {
	p := plantIssuer(t)
	_, port, err := net.SplitHostPort(p.plain.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	before := resolvePlain
	t.Cleanup(func() { resolvePlain = before })
	var asked []string
	resolveTo := func(ips ...string) {
		resolvePlain = func(_ context.Context, host string) ([]net.IPAddr, error) {
			asked = append(asked, host)
			resolved := make([]net.IPAddr, 0, len(ips))
			for _, ip := range ips {
				resolved = append(resolved, net.IPAddr{IP: net.ParseIP(ip)})
			}
			return resolved, nil
		}
	}

	for _, off := range [][]string{{"192.0.2.10"}, {"2001:db8::1"}, {"0.0.0.0"}, {"10.0.0.1", "192.0.2.10"}, {}} {
		resolveTo(off...)
		code, stdout, stderr := runCheck("-timeout", "2s", "http://localhost:"+port)
		if code != 1 || stdout != "" {
			t.Fatalf("localhost resolved to %v: exit %d, stdout %q", off, code, stdout)
		}
		line := oneLine(t, stderr)
		wantText := "refused a plain http connection to an address that is not a loopback IP address"
		if len(off) == 0 {
			wantText = "the host resolves to no address"
		}
		if !strings.Contains(line, "was not read") || !strings.Contains(line, wantText) {
			t.Fatalf("localhost resolved to %v: line %q", off, line)
		}
	}
	if n := p.connections.Load(); n != 0 {
		t.Fatalf("%d connections were made to the http server", n)
	}
	if len(asked) == 0 || asked[0] != "localhost" {
		t.Fatalf("the stand-in resolver was asked for %q", asked)
	}

	// The same name resolved to loopback is read.
	resolveTo("192.0.2.10", "127.0.0.1")
	if code, stdout, stderr := runCheck("http://localhost:" + port); code != 0 || !strings.HasSuffix(stdout, "read back and consistent.\n") {
		t.Fatalf("localhost resolved to loopback: exit %d, stderr %q", code, stderr)
	}
	if p.connections.Load() == 0 {
		t.Fatal("no connection was made to the http server")
	}

	// The check where the connection is made, on its own.
	for address, refused := range map[string]bool{
		"127.0.0.1:80": false, "127.8.9.10:8080": false, "[::1]:80": false, "[::ffff:127.0.0.1]:80": false,
		"192.0.2.10:80": true, "0.0.0.0:80": true, "[2001:db8::1]:80": true, "[fe80::1%lo0]:80": true, "localhost:80": true, "": true,
	} {
		if err := loopbackOnly("tcp", address, nil); (err != nil) != refused {
			t.Errorf("a connection to %q: %v", address, err)
		}
	}
}

// Test h: the command stops after 10 redirects, so an eleventh request is
// never made.
func TestIssuerCheckStopsAfterTenRedirects(t *testing.T) {
	var requests atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "/.well-known/atp", http.StatusFound)
	}))
	defer s.Close()

	code, stdout, stderr := runCheck(s.URL)
	want := "issuer-check: the discovery document at " + s.URL + "/.well-known/atp was not read: stopped after 10 redirects"
	if code != 1 || stdout != "" || oneLine(t, stderr) != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want %q", code, stdout, stderr, want)
	}
	if n := requests.Load(); n != 10 {
		t.Fatalf("%d requests were made, want 10", n)
	}
}

// Test h: an answer held past -timeout ends the run with exit 1, for the
// document and for the list.
func TestIssuerCheckEndsAnAnswerHeldPastTheTimeout(t *testing.T) {
	p := plantIssuer(t)
	release := make(chan struct{})
	var held atomic.Value // the path whose answer is held
	held.Store("/.well-known/atp")
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == held.Load().(string) {
			// Headers first, then nothing: the body is what is held.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		_, _ = w.Write(p.documentNaming(t, "/list"))
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(release) })

	for _, tc := range []struct{ path, says string }{
		{"/.well-known/atp", "the discovery document at " + s.URL + "/.well-known/atp was not read: "},
		{"/list", "the revocation list at " + s.URL + "/list was not read: "},
	} {
		held.Store(tc.path)
		start := time.Now()
		code, stdout, stderr := runCheck("-timeout", "300ms", s.URL)
		if took := time.Since(start); took > 10*time.Second {
			t.Fatalf("%s: the run took %s under a timeout of 300ms", tc.path, took)
		}
		if code != 1 || stdout != "" || !strings.HasPrefix(oneLine(t, stderr), "issuer-check: "+tc.says) {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", tc.path, code, stdout, stderr)
		}
	}
}

// Test h: a document or a list over its bound is refused with a line that
// says "longer than".
func TestIssuerCheckSaysWhenAnAnswerIsOverItsBound(t *testing.T) {
	p := plantIssuer(t)
	var long atomic.Value
	long.Store("/.well-known/atp")
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != long.Load().(string) {
			_, _ = w.Write(p.documentNaming(t, "/list"))
			return
		}
		limit := infraatc.MaxDiscoveryDocumentBytes
		if r.URL.Path == "/list" {
			limit = infraatc.MaxRevocationListBytes
		}
		_, _ = w.Write(bytes.Repeat([]byte(" "), limit+1))
	}))
	defer s.Close()

	for _, tc := range []struct{ path, says string }{
		{"/.well-known/atp", "the discovery document at " + s.URL + "/.well-known/atp was not read: it is longer than 65536 bytes"},
		{"/list", "the revocation list at " + s.URL + "/list was not read: it is longer than "},
	} {
		long.Store(tc.path)
		code, stdout, stderr := runCheck(s.URL)
		if code != 1 || stdout != "" || !strings.HasPrefix(oneLine(t, stderr), "issuer-check: "+tc.says) {
			t.Fatalf("%s: exit %d, stdout %q, stderr %d bytes", tc.path, code, stdout, len(stderr))
		}
	}
}

// Test h: an address that carries a user name or a password is a usage error
// with a fixed text, and no request is made. User information in a list
// address or a redirect is in no output either.
func TestIssuerCheckPrintsNoUserInformation(t *testing.T) {
	p := plantIssuer(t)
	user, password := "u"+randomHex(t, 6), "p"+randomHex(t, 12)
	host := strings.TrimPrefix(p.plain.URL, "http://")

	for _, address := range []string{
		"http://" + user + ":" + password + "@" + host,
		"http://" + user + "@" + host,
		"https://" + user + ":" + password + "@issuer.example.test/",
		"http://:" + password + "@" + host,
	} {
		for _, args := range [][]string{{address}, {"-key", hex.EncodeToString(p.key), address}} {
			code, stdout, stderr := runCheck(args...)
			if code != 2 || stdout != "" || stderr != badAddressText+"\n" {
				t.Fatalf("exit %d, stdout %d bytes, stderr %d bytes, want exit 2 and the fixed text", code, len(stdout), len(stderr))
			}
			requireNoKeyMaterial(t, stderr, [][]byte{p.key}, user, password, hex.EncodeToString(p.key))
		}
	}
	// An address that is no URL at all is named in no output either.
	code, stdout, stderr := runCheck("http://" + user + ":" + password + "@" + host + "/%zz")
	if code == 0 || stdout != "" {
		t.Fatalf("an address that is not a URL: exit %d", code)
	}
	requireNoKeyMaterial(t, stderr, nil, user, password)
	if n := p.connections.Load(); n != 0 {
		t.Fatalf("%d connections were made for a usage error", n)
	}

	// A list address and a redirect that carry user information are named
	// without it.
	withUser := "http://" + user + ":" + password + "@issuer.example.test/list"
	for name, handler := range map[string]http.HandlerFunc{
		"a list address": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(p.documentNaming(t, withUser))
		},
		"a redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, withUser, http.StatusFound)
		},
	} {
		s := httptest.NewServer(handler)
		code, stdout, stderr := runCheck(s.URL)
		s.Close()
		if code != 1 || stdout != "" || !strings.Contains(oneLine(t, stderr), "http://issuer.example.test/list") {
			t.Fatalf("%s: exit %d, stdout %q, stderr %d bytes", name, code, stdout, len(stderr))
		}
		requireNoKeyMaterial(t, stderr, nil, user, password)
	}
}

// The document carries no signature. A server that publishes its own key and a
// list that key signed passes a check with no key given, and is refused by a
// check that is given the key of the issuer it stands in for.
func TestIssuerCheckWithoutAKeyProvesOnlyThatDocumentAndListAgree(t *testing.T) {
	issuerRing, otherRing := newRing(t), newRing(t)
	other := newIssuer(t, otherRing, signedList(t, otherRing, &checkAgents{}))

	resp, err := http.Get(other.URL + "/.well-known/atp")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	document, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || strings.Contains(string(document), `"signature`) {
		t.Fatalf("the document answered %d with %s", resp.StatusCode, document)
	}

	if code, stdout, stderr := runCheck(other.URL); code != 0 || !strings.HasSuffix(stdout, ", read back and consistent.\n") {
		t.Fatalf("without a key: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if code, _, _ := runCheck("-key", hex.EncodeToString(issuerKey(issuerRing)), other.URL); code != 1 {
		t.Fatalf("with the issuer's key: exit %d", code)
	}
}
