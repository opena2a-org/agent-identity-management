// Command enroll-demo enrols one demo agent through the server's own route,
// POST /api/v1/workload/enroll, with material made for one install. The quick
// start runs it once on a first install; it is not a way to enrol a real
// workload, whose platform signs its token.
//
//	enroll-demo keys
//	enroll-demo enrol -audience A -issuer I -tenant-claim C -tenant-value V [-name N] <address>
//
// keys makes a fresh P-256 key pair. It prints the public key as a JWK Set on
// line 1, one line of JSON, and then the private key as PEM. It writes no
// file: the caller keeps the two apart, stores the key set in a workload
// enrolment rule, and hands the private key to enrol on standard input.
//
// enrol reads that PEM on standard input, signs one ES256 token with it (the
// issuer I, the subject "quickstart-demo-workload", the audience A, the claim
// C with the value V, a life of five minutes and a random jti), makes an
// Ed25519 key pair in memory, signs the server's proof bytes with it, and
// posts once to <address>/api/v1/workload/enroll with the name N and no
// capability. Neither private key outlives the run, and neither is printed,
// nor is the token.
//
// The address is this machine's: an http or https URL whose host is
// localhost or a loopback IP address (127.0.0.0/8, ::1), with no user name,
// query or fragment. The request is sent only to a loopback IP address, and
// no redirect is followed.
//
// Exit codes: 0 when the server answered that the agent is enrolled; 1 when
// it refused or was not reached, with the server's reason code on standard
// error; 2 for a usage error, which sends no request.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/golang-jwt/jwt/v5"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
)

const usage = `usage: enroll-demo keys
       enroll-demo enrol -audience A -issuer I -tenant-claim C -tenant-value V [-name N] <address>

keys makes a fresh P-256 key pair. Line 1 is the public key as a JWK Set, one
line of JSON. The private key follows as PEM. It writes no file.

enrol reads that PEM on standard input, signs one ES256 token of five minutes
with it (issuer I, audience A, claim C with value V), makes an Ed25519 key
pair in memory, and posts once to <address>/api/v1/workload/enroll with the
name N (default quickstart-demo-agent) and no capability. It prints one line
when the server enrolled the agent. Neither key is kept or printed.

<address> is this machine's: an http or https URL whose host is localhost or a
loopback IP address (127.0.0.0/8, ::1), with no user name, query or fragment.

Exit codes: 0 enrolled; 1 refused or not reached, with the server's reason
code on standard error; 2 for a usage error.
`

const (
	// demoSubject is the sub of every token this command signs.
	demoSubject = "quickstart-demo-workload"
	// defaultAgentName is the name enrolled without -name.
	defaultAgentName = "quickstart-demo-agent"
	// enrollPath is the server's route.
	enrollPath = "/api/v1/workload/enroll"
	// tokenLife is how long the token is good for.
	tokenLife = 5 * time.Minute
	// requestTimeout is the longest the one request may take.
	requestTimeout = 10 * time.Second
	// maxKeyBytes bounds the PEM read from standard input.
	maxKeyBytes = 16 << 10
	// maxAnswerBytes bounds the server's answer.
	maxAnswerBytes = 64 << 10
	// pemType is the type of the PEM block of a PKCS #8 key.
	pemType = "PRIVATE KEY"
)

// reservedClaims are the claims enrol sets itself; -tenant-claim names none.
var reservedClaims = map[string]bool{"iss": true, "sub": true, "aud": true, "iat": true, "exp": true, "jti": true}

// reasonCode is the form of the reason codes the route answers a refusal with.
var reasonCode = regexp.MustCompile(`^[a-z][a-z_]{0,63}$`)

// newTransport makes the transport of the one request. A test replaces it to
// count the requests of a run that must send none.
var newTransport = loopbackTransport

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run is the command. It returns the exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "keys":
		if len(args) != 1 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return keys(stdout, stderr)
	case "enrol":
		return enrol(args[1:], stdin, stdout, stderr)
	case "-h", "-help", "--help":
		fmt.Fprint(stderr, usage)
		return 0
	}
	fmt.Fprint(stderr, usage)
	return 2
}

// publicJWK is the public key of a P-256 key pair as a JWK (RFC 7518,
// section 6.2.1). It has no private member.
type publicJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// jwkOf returns the JWK of a P-256 public key. Its kid is the key's RFC 7638
// thumbprint, so keys and enrol name the same key without sharing anything
// but the key itself.
func jwkOf(public *ecdsa.PublicKey) (publicJWK, error) {
	point, err := public.Bytes()
	if err != nil || public.Curve != elliptic.P256() || len(point) != 65 || point[0] != 0x04 {
		return publicJWK{}, errors.New("the key is not a P-256 key")
	}
	x := base64.RawURLEncoding.EncodeToString(point[1:33])
	y := base64.RawURLEncoding.EncodeToString(point[33:65])
	// The members of the thumbprint input are in the order RFC 7638 gives.
	thumbprint := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + x + `","y":"` + y + `"}`))
	return publicJWK{
		Kty: "EC", Crv: "P-256", Use: "sig", Alg: jwt.SigningMethodES256.Alg(),
		Kid: base64.RawURLEncoding.EncodeToString(thumbprint[:]),
		X:   x, Y: y,
	}, nil
}

// keys prints a fresh key pair: the public JWK Set on line 1, then the
// private key as PEM.
func keys(stdout, stderr io.Writer) int {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		fmt.Fprintln(stderr, "enroll-demo: no key pair was made")
		return 1
	}
	jwk, err := jwkOf(&private.PublicKey)
	if err != nil {
		fmt.Fprintf(stderr, "enroll-demo: %v\n", err)
		return 1
	}
	set, err := json.Marshal(struct {
		Keys []publicJWK `json:"keys"`
	}{Keys: []publicJWK{jwk}})
	if err != nil || bytes.ContainsAny(set, "'\n") {
		fmt.Fprintln(stderr, "enroll-demo: the key set could not be written as one line")
		return 1
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		fmt.Fprintln(stderr, "enroll-demo: the private key could not be encoded")
		return 1
	}
	var out bytes.Buffer
	out.Write(set)
	out.WriteByte('\n')
	if err := pem.Encode(&out, &pem.Block{Type: pemType, Bytes: der}); err != nil {
		fmt.Fprintln(stderr, "enroll-demo: the private key could not be encoded")
		return 1
	}
	if _, err := stdout.Write(out.Bytes()); err != nil {
		return 1
	}
	return 0
}

// enrollmentBody is the body of the one request: the required members of the
// route's body and nothing else.
type enrollmentBody struct {
	Token     string `json:"token"`
	PublicKey string `json:"publicKey"`
	Proof     string `json:"proof"`
	Name      string `json:"name"`
}

// enrol signs the token and the proof and posts them once.
func enrol(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("enroll-demo enrol", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	audience := flags.String("audience", "", "the audience the server is configured with")
	issuer := flags.String("issuer", "", "the issuer the rule names")
	tenantClaim := flags.String("tenant-claim", "", "the rule's tenant claim")
	tenantValue := flags.String("tenant-value", "", "the rule's value of that claim")
	name := flags.String("name", defaultAgentName, "the agent's name")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	for _, required := range []struct{ flag, value string }{
		{"-audience", *audience}, {"-issuer", *issuer}, {"-tenant-claim", *tenantClaim}, {"-tenant-value", *tenantValue}, {"-name", *name},
	} {
		if strings.TrimSpace(required.value) == "" {
			fmt.Fprintf(stderr, "enroll-demo: %s is required\n", required.flag)
			return 2
		}
	}
	if reservedClaims[*tenantClaim] {
		fmt.Fprintln(stderr, "enroll-demo: -tenant-claim names a claim the token already sets (iss, sub, aud, iat, exp, jti)")
		return 2
	}
	base, err := localAddress(flags.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "enroll-demo: the address is refused: %v\n", err)
		return 2
	}
	signer, err := readSigningKey(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "enroll-demo: standard input: %v\n", err)
		return 2
	}

	body, err := enrollment(signer, *audience, *issuer, *tenantClaim, *tenantValue, *name, time.Now())
	if err != nil {
		fmt.Fprintf(stderr, "enroll-demo: %v\n", err)
		return 1
	}
	at := base.String()
	answer, err := post(at+enrollPath, body, requestTimeout)
	if err != nil {
		fmt.Fprintf(stderr, "enroll-demo: the server at %s %v\n", at, err)
		return 1
	}
	fmt.Fprintf(stdout, "Demo agent enrolled at %s: %s, %s, status %s.\n", at, *name, answer.AgentDID, answer.Status)
	return 0
}

// localAddress reads the address of a server on this machine and returns its
// scheme and host. An address that names another machine is refused before
// anything is sent. No error text repeats the address.
func localAddress(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("it is not a URL with a host")
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, errors.New("it is not an http or https URL")
	case u.User != nil:
		return nil, errors.New("it carries a user name; give it without one")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return nil, errors.New("it carries a query or a fragment")
	case strings.Trim(u.Path, "/") != "":
		return nil, errors.New("it carries a path; give the scheme, the host and the port only")
	case !loopback(u.Hostname()):
		return nil, errors.New("it is not this machine (localhost, 127.0.0.0/8, ::1)")
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// readSigningKey reads the PEM keys printed: a PKCS #8 P-256 private key. No
// error text repeats what was read.
func readSigningKey(stdin io.Reader) (*ecdsa.PrivateKey, error) {
	text, err := io.ReadAll(io.LimitReader(stdin, maxKeyBytes+1))
	if err != nil {
		return nil, errors.New("the private key could not be read")
	}
	if len(text) > maxKeyBytes {
		return nil, fmt.Errorf("it is longer than %d bytes", maxKeyBytes)
	}
	block, _ := pem.Decode(text)
	if block == nil || block.Type != pemType {
		return nil, errors.New("it holds no PEM private key; pipe the private key that keys printed")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the PEM block is not a PKCS #8 private key")
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("the private key is not a P-256 key")
	}
	return key, nil
}

// enrollment builds the body of the request: the token signed by signer, a
// fresh Ed25519 public key, and the proof that its private key is held, over
// the bytes the server's own function gives.
func enrollment(signer *ecdsa.PrivateKey, audience, issuer, tenantClaim, tenantValue, name string, now time.Time) (*enrollmentBody, error) {
	jwk, err := jwkOf(&signer.PublicKey)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, errors.New("no token identifier was made")
	}
	unsigned := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"iss":       issuer,
		"sub":       demoSubject,
		"aud":       audience,
		tenantClaim: tenantValue,
		"iat":       now.Unix(),
		"exp":       now.Add(tokenLife).Unix(),
		"jti":       hex.EncodeToString(id),
	})
	unsigned.Header["kid"] = jwk.Kid
	token, err := unsigned.SignedString(signer)
	if err != nil {
		return nil, errors.New("the token could not be signed")
	}

	agentPublic, agentPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, errors.New("no agent key pair was made")
	}
	publicKey := base64.StdEncoding.EncodeToString(agentPublic)
	proof := ed25519.Sign(agentPrivate, application.WorkloadEnrollmentProofMessage(audience, token, publicKey))
	return &enrollmentBody{
		Token:     token,
		PublicKey: publicKey,
		Proof:     base64.StdEncoding.EncodeToString(proof),
		Name:      name,
	}, nil
}

// enrolled is what the line names of the server's answer.
type enrolled struct {
	AgentDID string `json:"agentDid"`
	Status   string `json:"status"`
}

// post sends the body once and returns the answer of an enrolment. Its error
// completes "the server at <address> ...": refused with the server's reason
// code, or not reached.
func post(at string, body *enrollmentBody, timeout time.Duration) (*enrolled, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, errors.New("was sent nothing: the request could not be encoded")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, at, bytes.NewReader(encoded))
	if err != nil {
		return nil, errors.New("was sent nothing: the address is not one a request can be made to")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := &http.Client{
		Transport: newTransport(timeout),
		// The request is sent once, to the address given.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			// The error of the HTTP client quotes the whole address; name
			// the cause only.
			err = urlErr.Err
		}
		return nil, fmt.Errorf("was not reached: %v", err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
	if err != nil {
		return nil, fmt.Errorf("answered %d and its answer could not be read", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		var refusal struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(answer, &refusal)
		if !reasonCode.MatchString(refusal.Reason) {
			return nil, fmt.Errorf("refused the enrolment: it answered %d with no reason code", resp.StatusCode)
		}
		return nil, fmt.Errorf("refused the enrolment: it answered %d, reason %s", resp.StatusCode, refusal.Reason)
	}
	var result enrolled
	if err := json.Unmarshal(answer, &result); err != nil || !plain(result.AgentDID) || !plain(result.Status) {
		return nil, errors.New("answered 200 with no agent and status this command can read")
	}
	return &result, nil
}

// plain reports whether a value of the server's answer can stand in the one
// line: not empty, short, and without a space or a control character.
func plain(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// loopbackTransport is the transport of the one request. It uses no proxy,
// keeps no connection, and connects only to a loopback IP address:
// loopbackOnly is the dialer's Control function, which runs on the address a
// connection is about to be made to, after the host's name is resolved.
func loopbackTransport(timeout time.Duration) http.RoundTripper {
	dialer := &net.Dialer{Timeout: timeout, Control: loopbackOnly}
	return &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext:       dialer.DialContext,
	}
}

// loopbackOnly refuses a connection to an address that is not a loopback IP
// address. address is the IP address and port the dialer is about to connect
// to.
func loopbackOnly(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil || !to.Addr().Unmap().IsLoopback() {
		return errors.New("refused a connection to an address that is not a loopback IP address")
	}
	return nil
}
