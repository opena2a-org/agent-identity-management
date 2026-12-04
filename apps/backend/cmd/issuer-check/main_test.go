package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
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
	want := "Issuer ready at " + s.URL + ": 1 key published, revocation list signed, 0 entries, read back and verified."
	if got := oneLine(t, stdout); got != want {
		t.Fatalf("line\n got %q\nwant %q", got, want)
	}

	// The counts are the ones read back: two revoked agents, two entries.
	agents.revoked = []uuid.UUID{uuid.New(), uuid.New()}
	s2 := newIssuer(t, ring, signedList(t, ring, agents))
	code, stdout, _ = runCheck("-timeout", "5s", s2.URL)
	if code != 0 || !strings.Contains(stdout, "revocation list signed, 2 entries, read back and verified.") {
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
