// Command issuer-check reads back what an issuer publishes for programs that
// verify its agents without calling it for every check: the discovery
// document at /.well-known/atp and the signed revocation list the document
// names. It checks both with the code the server's own list client holds a
// list by (infrastructure/atc: ReadDiscoveryDocument, TrustOnly and
// CheckRevocationList), and prints one line.
//
//	issuer-check [-timeout 10s] [-key <hex>] <address>
//
// Without -key the list's signature is checked under the keys the document
// lists, and the line ends "read back and consistent.": the document and the
// list agree with each other. The document is not signed, so the line names
// no key the reader held before it read.
//
// -key is the issuer's Ed25519 public key as the reader already holds it: 64
// hex characters, the form of publicKeyHex in the document. With it the list
// must be signed by that key and by no other, and the line ends "read back
// and verified under the key given."
//
// The address is an https URL with no user name and no password. An http URL
// is accepted for a loopback address (localhost, 127.0.0.0/8, ::1) and for
// nothing else. A run that started at an http loopback address accepts http
// for a loopback list address and a loopback redirect too, and connects over
// http only to an address that is a loopback IP once its name is resolved. A
// run that started at an https address refuses every http address.
//
// Exit codes: 0 when the document and the list were read and the list is
// consistent with the document or, with -key, verified under the key given;
// 1 when a read or a check failed; 2 for a usage error.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"syscall"
	"time"

	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

const usage = `usage: issuer-check [-timeout 10s] [-key <hex>] <address>

Reads the issuer's discovery document at <address>/.well-known/atp and the
signed revocation list the document names, checks the list's signature, and
prints one line.

Without -key the signature is checked under the keys the document lists, and
the line ends "read back and consistent.": the document and the list agree
with each other. The document is not signed.

-key <hex> is the issuer's Ed25519 public key as you already hold it: 64 hex
characters, the form of publicKeyHex in the document. With it the list must
be signed by that key and by no other, and the line ends "read back and
verified under the key given."

<address> is an https URL with no user name and no password.
An http URL is accepted for a loopback address (localhost, 127.0.0.0/8, ::1)
and for nothing else. A run that started at an http loopback address accepts
http for a loopback list address and a loopback redirect too, and connects
over http only to a loopback IP address. A run that started at an https
address refuses every http address.

Exit codes: 0 when both were read and the list is consistent with the
document or, with -key, verified under the key given; 1 when a read or a
check failed; 2 for a usage error.
`

// The fixed texts of the usage errors that are about a value. Neither repeats
// the value.
const (
	badKeyText     = "issuer-check: -key is not an Ed25519 public key written as 64 hex characters"
	badAddressText = "issuer-check: the address carries a user name or a password; give it without them"
)

// What a test replaces: the transport of https requests, so that a test
// server's certificate is accepted, and the resolver of the host of a plain
// http request. The command itself changes neither.
var (
	httpsTransport http.RoundTripper = http.DefaultTransport
	resolvePlain                     = net.DefaultResolver.LookupIPAddr
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the command. It writes the one line of a check that passed to
// stdout, and the one line of a check that failed, or the usage, to stderr.
func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("issuer-check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	timeout := flags.Duration("timeout", 10*time.Second, "the longest one read may take")
	keyHex := flags.String("key", "", "the issuer's Ed25519 public key, as 64 hex characters")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 || *timeout <= 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var trusted ed25519.PublicKey
	keyGiven := false
	flags.Visit(func(f *flag.Flag) { keyGiven = keyGiven || f.Name == "key" })
	if keyGiven {
		var ok bool
		if trusted, ok = parseKey(*keyHex); !ok {
			fmt.Fprintln(stderr, badKeyText)
			return 2
		}
	}
	if base, err := url.Parse(flags.Arg(0)); err == nil && base.User != nil {
		fmt.Fprintln(stderr, badAddressText)
		return 2
	}
	line, err := check(flags.Arg(0), *timeout, trusted)
	if err != nil {
		fmt.Fprintf(stderr, "issuer-check: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, line)
	return 0
}

// parseKey reads the value of -key: an Ed25519 public key as 64 hex
// characters, the form of publicKeyHex in a discovery document. The length
// is the key size of crypto/ed25519; the algorithm itself is named in one
// place, by TrustOnly in infrastructure/atc, which says how a second one is
// added.
func parseKey(value string) (ed25519.PublicKey, bool) {
	if len(value) != 2*ed25519.PublicKeySize {
		return nil, false
	}
	public, err := hex.DecodeString(value)
	if err != nil {
		return nil, false
	}
	return ed25519.PublicKey(public), true
}

// check reads the discovery document and the list of the issuer at address
// and returns the line of a check that passed. With trusted, the list must be
// signed by that key; without, by a key the document lists.
func check(address string, timeout time.Duration, trusted ed25519.PublicKey) (string, error) {
	base, err := url.Parse(address)
	if err != nil || base.Host == "" {
		return "", errors.New("the address is not a URL with a host")
	}
	// The start address is the one address http is judged for on its own:
	// every later one is judged by how the run started.
	if err := allowed(base, true); err != nil {
		return "", fmt.Errorf("the address %s: %w", shown(base), err)
	}
	httpLoopback := base.Scheme == "http"
	client := &http.Client{
		Timeout:   timeout,
		Transport: byScheme{https: httpsTransport, plain: plainTransport(timeout)},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if err := allowed(req.URL, httpLoopback); err != nil {
				return fmt.Errorf("refused a redirect to %s: %w", shown(req.URL), err)
			}
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}
	ctx := context.Background()

	at := base.ResolveReference(&url.URL{Path: infraatc.IssuerDiscoveryPath})
	body, err := get(ctx, client, at, infraatc.MaxDiscoveryDocumentBytes)
	if err != nil {
		return "", fmt.Errorf("the discovery document at %s was not read: %w", shown(at), err)
	}
	issuer, err := infraatc.ReadDiscoveryDocument(at, body)
	if err != nil {
		return "", fmt.Errorf("the discovery document at %s was refused: %w", shown(at), err)
	}
	published := issuer.Keys()
	if trusted != nil {
		if err := issuer.TrustOnly(trusted); err != nil {
			return "", fmt.Errorf("the discovery document at %s was refused: %w", shown(at), err)
		}
	}
	if err := allowed(issuer.Revocations, httpLoopback); err != nil {
		return "", fmt.Errorf("the list address %s the discovery document names: %w", shown(issuer.Revocations), err)
	}
	body, err = get(ctx, client, issuer.Revocations, infraatc.MaxRevocationListBytes)
	if err != nil {
		return "", fmt.Errorf("the revocation list at %s was not read: %w", shown(issuer.Revocations), err)
	}
	list, err := issuer.CheckRevocationList(body, time.Now())
	if err != nil {
		return "", fmt.Errorf("the revocation list at %s was refused: %w", shown(issuer.Revocations), err)
	}
	// The line says "verified" only when the list was checked under a key
	// the caller gave. Without one, the check shows that the document and
	// the list agree, and the line says "consistent".
	ending := "read back and consistent."
	if trusted != nil {
		ending = "read back and verified under the key given."
	}
	return fmt.Sprintf("Issuer ready at %s: %s published, revocation list signed, %s, %s",
		shown(base), count(published, "key", "keys"), count(list.Entries, "entry", "entries"), ending), nil
}

// allowed returns nil for an https address with a host, and for an http
// address whose host is localhost or a loopback IP address when httpLoopback
// is set: the run started at an http loopback address. A run that started at
// an https address is given no http address, loopback or not.
func allowed(u *url.URL, httpLoopback bool) error {
	switch {
	case u.Host == "":
		return errors.New("it has no host")
	case u.Scheme == "https":
		return nil
	case u.Scheme != "http":
		return errors.New("it is not an https address")
	case !loopback(u.Hostname()):
		return errors.New("http is accepted for a loopback address only (localhost, 127.0.0.0/8, ::1); use https")
	case !httpLoopback:
		return errors.New("http is accepted only in a run that started at an http loopback address, and this one started at https")
	}
	return nil
}

// byScheme sends an https request to one transport and a plain http request
// to another, so that the rule of plainTransport holds for every http
// connection and for no https one.
type byScheme struct {
	https, plain http.RoundTripper
}

func (t byScheme) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == "http" {
		return t.plain.RoundTrip(req)
	}
	return t.https.RoundTrip(req)
}

// plainTransport is the transport of plain http requests. It uses no proxy
// and keeps no connection. It resolves the host with resolvePlain and
// connects to the addresses in turn through a dialer that connects only to a
// loopback IP address: loopbackOnly is the dialer's Control function, which
// runs on the address a connection is about to be made to.
func plainTransport(timeout time.Duration) http.RoundTripper {
	dialer := &net.Dialer{Timeout: timeout, Control: loopbackOnly}
	return &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, errors.New("the address has no host and port")
			}
			resolved, err := resolvePlain(ctx, host)
			if err != nil {
				return nil, err
			}
			err = errors.New("the host resolves to no address")
			for _, ip := range resolved {
				var conn net.Conn
				if conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
					return conn, nil
				}
			}
			return nil, err
		},
	}
}

// loopbackOnly refuses a connection to an address that is not a loopback IP
// address. address is the IP address and port the dialer is about to connect
// to.
func loopbackOnly(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil || !to.Addr().Unmap().IsLoopback() {
		return errors.New("refused a plain http connection to an address that is not a loopback IP address")
	}
	return nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// shown is u as a line names it: scheme, host and path, with no user
// information and no query.
func shown(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String()
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// get reads the body of a 200 answer at at, of at most limit bytes.
func get(ctx context.Context, client *http.Client, at *url.URL, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at.String(), nil)
	if err != nil {
		return nil, errors.New("the address is not one a request can be made to")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			// The error of the HTTP client quotes the whole address; name
			// the cause only.
			return nil, urlErr.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it answered %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("it is longer than %d bytes", limit)
	}
	return body, nil
}
