package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/oauth"
)

// The values the quick start gives the rule and the command.
const (
	testIssuer      = "https://quickstart-demo.invalid"
	testAudience    = "http://localhost:18080"
	testTenantClaim = "tenant"
	testTenantValue = "quickstart-demo"
	testDID         = "did:aip:aim_00000000-0000-4000-8000-000000000001"
)

// keyPair is one output of the keys mode, split as the quick start splits it.
type keyPair struct {
	keySet  string // line 1
	private string // the rest: the PEM
}

// runKeys runs the keys mode and splits its output at the first line end.
func runKeys(t *testing.T) keyPair {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"keys"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("keys exited %d: %s", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("keys wrote to standard error: %s", stderr.String())
	}
	keySet, private, ok := strings.Cut(stdout.String(), "\n")
	if !ok || keySet == "" || private == "" {
		t.Fatal("keys did not print a first line and more after it")
	}
	return keyPair{keySet: keySet, private: private}
}

// signingKey decodes the PEM of a key pair into its P-256 private key.
func (k keyPair) signingKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	block, rest := pem.Decode([]byte(k.private))
	if block == nil {
		t.Fatal("what follows line 1 is not PEM")
	}
	if block.Type != pemType {
		t.Fatalf("the PEM block is a %q block", block.Type)
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		t.Fatal("something follows the PEM block")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("the PEM block is not a PKCS #8 key: %v", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		t.Fatal("the private key is not a P-256 key")
	}
	return key
}

// privateLines are the lines of the PEM body: what must be in no output.
func (k keyPair) privateLines() []string {
	var lines []string
	for _, line := range strings.Split(k.private, "\n") {
		if line != "" && !strings.HasPrefix(line, "-----") {
			lines = append(lines, line)
		}
	}
	return lines
}

// enrolServer stands in for the server's route. It holds a rule's key set and
// checks a request as the route does, with the server's own code: the token
// by oauth.VerifyWorkloadToken, the tenant claim by the verified claims, and
// the proof by an Ed25519 signature over
// application.WorkloadEnrollmentProofMessage. With refuse set it answers that
// status and reason instead.
type enrolServer struct {
	keySet       string
	refuseStatus int
	refuseReason string

	mu       sync.Mutex
	requests []enrolRequest
}

type enrolRequest struct {
	method, path string
	members      map[string]json.RawMessage
	body         enrollmentBody
	claims       *oauth.WorkloadTokenClaims
	problem      string
}

func (s *enrolServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	got := enrolRequest{method: r.Method, path: r.URL.Path}
	_ = json.Unmarshal(raw, &got.members)
	_ = json.Unmarshal(raw, &got.body)
	defer func() {
		s.mu.Lock()
		s.requests = append(s.requests, got)
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "application/json")
	answer := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(status int, reason, problem string) {
		got.problem = problem
		answer(status, map[string]string{"error": "enrolment refused", "reason": reason})
	}
	if s.refuseStatus != 0 {
		refuse(s.refuseStatus, s.refuseReason, "")
		return
	}
	claims, err := oauth.VerifyWorkloadToken(got.body.Token, []byte(s.keySet), testIssuer, testAudience, time.Now())
	if err != nil {
		refuse(http.StatusForbidden, oauth.WorkloadTokenReason(err), "the token check: "+err.Error())
		return
	}
	got.claims = claims
	if value, ok := claims.StringClaim(testTenantClaim); !ok || value != testTenantValue {
		refuse(http.StatusForbidden, application.WorkloadEnrollReasonTenant, "the tenant claim is not the rule's")
		return
	}
	key, err := ed25519key.Decode(got.body.PublicKey, true)
	if err != nil {
		refuse(http.StatusForbidden, application.WorkloadEnrollReasonProof, "the public key: "+err.Error())
		return
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(got.body.Proof)
	if err != nil || !ed25519.Verify(key, application.WorkloadEnrollmentProofMessage(testAudience, got.body.Token, got.body.PublicKey), signature) {
		refuse(http.StatusForbidden, application.WorkloadEnrollReasonProof, "the proof does not verify under the public key sent")
		return
	}
	answer(http.StatusOK, map[string]any{
		"agentId": "00000000-0000-4000-8000-000000000001", "agentDid": testDID, "status": string(domain.AgentStatusVerified),
		"grantedCapabilities": []string{}, "droppedCapabilities": []string{},
	})
}

func (s *enrolServer) seen() []enrolRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]enrolRequest(nil), s.requests...)
}

// runEnrol runs the enrol mode with the quick start's flags against address,
// with private on standard input.
func runEnrol(private, address string, extra ...string) (code int, stdout, stderr string) {
	args := append([]string{"enrol",
		"-audience", testAudience, "-issuer", testIssuer,
		"-tenant-claim", testTenantClaim, "-tenant-value", testTenantValue,
	}, extra...)
	var out, errOut bytes.Buffer
	code = run(append(args, address), strings.NewReader(private), &out, &errOut)
	return code, out.String(), errOut.String()
}

// (a) keys: line 1 passes the rule's check as a key set and holds no private
// member, a PEM private key follows, two runs differ, and the working folder
// and the home folder stay empty.
func TestKeys_PrintsAPublicKeySetThenThePrivateKeyAndWritesNoFile(t *testing.T) {
	work, home := t.TempDir(), t.TempDir()
	t.Chdir(work)
	t.Setenv("HOME", home)

	first := runKeys(t)
	second := runKeys(t)

	if strings.ContainsAny(first.keySet, "'\r") {
		t.Fatal("line 1 holds a single quote or a carriage return")
	}
	rule := domain.WorkloadEnrollmentRule{
		Name: domain.WorkloadEnrollmentEnvironmentRuleName, Issuer: testIssuer,
		TenantClaim: testTenantClaim, TenantValue: testTenantValue,
		Source: domain.WorkloadEnrollmentSourceEnvironment, KeySet: json.RawMessage(first.keySet),
	}
	if err := rule.Validate(); err != nil {
		t.Fatalf("the rule's check refuses line 1 as a key set: %v", err)
	}
	var set struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.Unmarshal([]byte(first.keySet), &set); err != nil || len(set.Keys) != 1 {
		t.Fatalf("line 1 is not a JWK Set of one key: %v", err)
	}
	jwk := set.Keys[0]
	for _, member := range []string{"d", "p", "q", "dp", "dq", "qi", "k"} {
		if _, held := jwk[member]; held {
			t.Errorf("the key set holds the private member %q", member)
		}
	}
	if jwk["kty"] != "EC" || jwk["crv"] != "P-256" {
		t.Errorf("the key is %s %s, not EC P-256", jwk["kty"], jwk["crv"])
	}

	// The PEM is the private key of the key the set publishes.
	private := first.signingKey(t)
	point, err := private.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if jwk["x"] != base64.RawURLEncoding.EncodeToString(point[1:33]) || jwk["y"] != base64.RawURLEncoding.EncodeToString(point[33:]) {
		t.Error("the key set does not publish the public key of the PEM that follows it")
	}
	for _, line := range first.privateLines() {
		if strings.Contains(first.keySet, line) {
			t.Error("line 1 holds a line of the private key")
		}
	}

	if first.keySet == second.keySet || first.private == second.private {
		t.Error("two runs printed the same key")
	}
	for name, dir := range map[string]string{"working": work, "home": home} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("the %s folder holds %d entries after keys ran; it writes no file", name, len(entries))
		}
	}
}

// (b) enrol: the token passes the server's token check under the key set of
// keys, with the issuer and the audience given, and carries the tenant claim;
// the proof verifies under the public key sent, over the server's proof
// bytes; exactly one request is sent; the line is printed; the exit is 0.
func TestEnrol_SendsOneRequestTheServersOwnChecksAccept(t *testing.T) {
	pair := runKeys(t)
	server := &enrolServer{keySet: pair.keySet}
	listener := httptest.NewServer(server)
	defer listener.Close()

	before := time.Now()
	code, stdout, stderr := runEnrol(pair.private, listener.URL)
	if code != 0 {
		t.Fatalf("enrol exited %d: %s", code, stderr)
	}
	requests := server.seen()
	if len(requests) != 1 {
		t.Fatalf("enrol sent %d requests, want exactly one", len(requests))
	}
	got := requests[0]
	if got.problem != "" {
		t.Fatalf("the server's checks refused the request: %s", got.problem)
	}
	if got.method != http.MethodPost || got.path != "/api/v1/workload/enroll" {
		t.Errorf("the request is %s %s", got.method, got.path)
	}
	if got.claims == nil {
		t.Fatal("the token was not verified")
	}
	if got.claims.Issuer != testIssuer || got.claims.Subject != "quickstart-demo-workload" {
		t.Errorf("the token is of issuer %q and subject %q", got.claims.Issuer, got.claims.Subject)
	}
	if value, ok := got.claims.StringClaim(testTenantClaim); !ok || value != testTenantValue {
		t.Errorf("the token's %s claim is %q", testTenantClaim, value)
	}
	if id, ok := got.claims.StringClaim("jti"); !ok || len(id) < 16 {
		t.Error("the token carries no random jti")
	}
	life := got.claims.ExpiresAt.Sub(before)
	if life < 4*time.Minute || life > 5*time.Minute+time.Second {
		t.Errorf("the token ends %s after the run started, want five minutes", life)
	}
	if got.body.Name != "quickstart-demo-agent" {
		t.Errorf("the name sent is %q", got.body.Name)
	}
	for member := range got.members {
		switch member {
		case "token", "publicKey", "proof", "name":
		default:
			t.Errorf("the body holds the member %q; it asks for no capability and sends nothing else", member)
		}
	}
	want := "Demo agent enrolled at " + listener.URL + ": quickstart-demo-agent, " + testDID + ", status verified.\n"
	if stdout != want {
		t.Errorf("standard output is %q, want %q", stdout, want)
	}
	if stderr != "" {
		t.Errorf("standard error is %q", stderr)
	}

	// Controls: the same server refuses a token signed by another key, and a
	// second run sends another agent key and another token.
	other := runKeys(t)
	if code, _, stderr := runEnrol(other.private, listener.URL); code != 1 || !strings.Contains(stderr, oauth.WorkloadTokenReasonSignature) {
		t.Errorf("a token signed by a key outside the key set: exit %d, %q", code, stderr)
	}
	if code, stdout, _ := runEnrol(pair.private, listener.URL, "-name", "another-name"); code != 0 || !strings.Contains(stdout, ": another-name, ") {
		t.Errorf("-name: exit %d, %q", code, stdout)
	}
	requests = server.seen()
	last := requests[len(requests)-1]
	if last.body.PublicKey == got.body.PublicKey || last.body.Token == got.body.Token {
		t.Error("two runs sent the same agent key or the same token")
	}
}

// closedPort returns the address of a local port nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := "http://" + l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

// (c) a refusal with a reason, a server with no audience configured and a
// closed port: exit 1, the reason on standard error, no "enrolled" line.
// (d) the private key and the token are in no output of enrol.
func TestEnrol_RefusedOrNotReachedExitsOneAndPrintsNoSecret(t *testing.T) {
	pair := runKeys(t)
	for _, tc := range []struct {
		name   string
		status int
		reason string
		says   string
	}{
		{name: "the rule refuses the tenant", status: http.StatusForbidden, reason: application.WorkloadEnrollReasonTenant, says: "403, reason " + application.WorkloadEnrollReasonTenant},
		{name: "no audience is configured", status: http.StatusServiceUnavailable, reason: application.WorkloadEnrollReasonNotConfigured, says: "503, reason " + application.WorkloadEnrollReasonNotConfigured},
		{name: "a refusal whose reason is not a reason code", status: http.StatusForbidden, reason: "Not A Code\n", says: "403 with no reason code"},
		{name: "a closed port", says: "was not reached"},
		{name: "enrolled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &enrolServer{keySet: pair.keySet, refuseStatus: tc.status, refuseReason: tc.reason}
			listener := httptest.NewServer(server)
			defer listener.Close()
			address := listener.URL
			if tc.status == 0 && tc.says != "" {
				address = closedPort(t)
			}

			code, stdout, stderr := runEnrol(pair.private, address)
			if tc.says == "" {
				if code != 0 || !strings.Contains(stdout, "enrolled") {
					t.Fatalf("the control run did not enrol: exit %d, %q", code, stderr)
				}
			} else {
				if code != 1 {
					t.Errorf("exit %d, want 1", code)
				}
				if !strings.Contains(stderr, tc.says) {
					t.Errorf("standard error %q lacks %q", stderr, tc.says)
				}
				if strings.Contains(stdout+stderr, "enrolled") {
					t.Errorf("a run that did not enrol says enrolled: %q %q", stdout, stderr)
				}
				if stdout != "" {
					t.Errorf("standard output is %q", stdout)
				}
				if strings.Count(strings.TrimRight(stderr, "\n"), "\n") != 0 {
					t.Errorf("standard error is more than one line: %q", stderr)
				}
			}

			output := stdout + stderr
			for _, line := range pair.privateLines() {
				if strings.Contains(output, line) {
					t.Fatal("the output holds a line of the private key")
				}
			}
			requests := server.seen()
			if address == listener.URL && len(requests) != 1 {
				t.Fatalf("enrol sent %d requests, want exactly one", len(requests))
			}
			for _, request := range requests {
				sent := request.body.Token
				if strings.Count(sent, ".") != 2 {
					t.Fatal("the request carried no token of three parts")
				}
				for _, part := range append(strings.Split(sent, "."), request.body.Proof) {
					if strings.Contains(output, part) {
						t.Fatal("the output holds a part of the token or the proof")
					}
				}
			}
		})
	}
}

// (e) an address that is not this machine is a usage error and no request is
// sent. Controls: the addresses of this machine pass the same check.
func TestEnrol_RefusesAnAddressThatIsNotThisMachine(t *testing.T) {
	pair := runKeys(t)
	sent := 0
	real := newTransport
	newTransport = func(timeout time.Duration) http.RoundTripper {
		sent++
		return real(timeout)
	}
	t.Cleanup(func() { newTransport = real })

	withUser := (&url.URL{Scheme: "http", User: url.User("someone"), Host: "localhost:8080"}).String()
	for _, address := range []string{
		"http://quickstart-demo.invalid:8080",
		"https://aim.example.com",
		"http://192.0.2.10:8080",
		"http://[2001:db8::1]:8080",
		"http://localhost.example.com:8080",
		"http://0.0.0.0:8080",
		"ftp://localhost:8080",
		"localhost:8080",
		"http://localhost:8080/other",
		"http://localhost:8080?next=1",
		withUser,
		"",
	} {
		code, stdout, stderr := runEnrol(pair.private, address)
		if code != 2 {
			t.Errorf("%q: exit %d, want 2 (%q)", address, code, stderr)
		}
		if stdout != "" || stderr == "" {
			t.Errorf("%q: standard output %q, standard error %q", address, stdout, stderr)
		}
	}
	if sent != 0 {
		t.Fatalf("%d requests were prepared for addresses that are not this machine", sent)
	}

	for _, address := range []string{"http://localhost:8080", "http://127.0.0.1:8080", "http://127.8.9.10:1", "http://[::1]:8080", "https://localhost:8443", "http://localhost:8080/"} {
		if _, err := localAddress(address); err != nil {
			t.Errorf("%q is this machine and was refused: %v", address, err)
		}
	}

	// The transport connects to a loopback IP address only, whatever a name
	// resolves to.
	if err := loopbackOnly("tcp4", "192.0.2.10:8080", nil); err == nil {
		t.Error("the transport would connect to an address that is not loopback")
	}
	if err := loopbackOnly("tcp4", "127.0.0.1:8080", nil); err != nil {
		t.Errorf("the transport refuses a loopback address: %v", err)
	}
}

// A usage error sends nothing and says what is missing; standard input that
// is not the PEM of keys is one, and its text is not repeated.
func TestEnrol_UsageErrorsExitTwo(t *testing.T) {
	pair := runKeys(t)
	server := &enrolServer{keySet: pair.keySet}
	listener := httptest.NewServer(server)
	defer listener.Close()

	const notAKey = "NOT-A-KEY-PLACEHOLDER"
	for name, tc := range map[string]struct {
		args  []string
		stdin string
	}{
		"no mode":              {args: nil},
		"an unknown mode":      {args: []string{"enroll"}},
		"keys with an operand": {args: []string{"keys", "extra"}},
		"no address":           {args: []string{"enrol", "-audience", testAudience, "-issuer", testIssuer, "-tenant-claim", testTenantClaim, "-tenant-value", testTenantValue}},
		"no audience":          {args: []string{"enrol", "-issuer", testIssuer, "-tenant-claim", testTenantClaim, "-tenant-value", testTenantValue, listener.URL}, stdin: pair.private},
		"a reserved claim":     {args: []string{"enrol", "-audience", testAudience, "-issuer", testIssuer, "-tenant-claim", "sub", "-tenant-value", testTenantValue, listener.URL}, stdin: pair.private},
		"no key on standard input": {args: []string{"enrol", "-audience", testAudience, "-issuer", testIssuer, "-tenant-claim", testTenantClaim, "-tenant-value", testTenantValue, listener.URL},
			stdin: notAKey},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(tc.args, strings.NewReader(tc.stdin), &stdout, &stderr); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
		if stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("%s: standard output %q, standard error %q", name, stdout.String(), stderr.String())
		}
		if strings.Contains(stderr.String(), notAKey) {
			t.Errorf("%s: standard error repeats standard input", name)
		}
	}
	if n := len(server.seen()); n != 0 {
		t.Fatalf("%d requests were sent by runs that are usage errors", n)
	}
}
