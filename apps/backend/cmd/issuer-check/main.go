// Command issuer-check reads back what an issuer publishes for programs that
// verify its agents without calling it for every check: the discovery
// document at /.well-known/atp and the signed revocation list the document
// names. It checks both with the code the server's own list client holds a
// list by (infrastructure/atc: ReadDiscoveryDocument and
// CheckRevocationList), and prints one line.
//
//	issuer-check [-timeout 10s] <address>
//
// The address is an https URL. An http URL is accepted for a loopback address
// (localhost, 127.0.0.0/8, ::1) and for nothing else, and the same rule holds
// for the list address the document names and for every redirect.
//
// Exit codes: 0 when the document and the list were read and the list's
// signature verified under a key the document lists; 1 when a read or a check
// failed; 2 for a usage error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

const usage = `usage: issuer-check [-timeout 10s] <address>

Reads the issuer's discovery document at <address>/.well-known/atp and the
signed revocation list the document names, checks the list's signature under
the keys the document lists, and prints one line.

<address> is an https URL. An http URL is accepted for a loopback address
(localhost, 127.0.0.0/8, ::1) and for nothing else. The same rule holds for
the list address the document names and for every redirect.

Exit codes: 0 when both were read and the signature verified, 1 when a read
or a check failed, 2 for a usage error.
`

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
	line, err := check(flags.Arg(0), *timeout)
	if err != nil {
		fmt.Fprintf(stderr, "issuer-check: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, line)
	return 0
}

// check reads the discovery document and the list of the issuer at address
// and returns the line of a check that passed.
func check(address string, timeout time.Duration) (string, error) {
	base, err := url.Parse(address)
	if err != nil || base.Host == "" {
		return "", errors.New("the address is not a URL with a host")
	}
	if err := allowed(base); err != nil {
		return "", fmt.Errorf("the address %s: %w", shown(base), err)
	}
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if err := allowed(req.URL); err != nil {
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
	if err := allowed(issuer.Revocations); err != nil {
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
	return fmt.Sprintf("Issuer ready at %s: %s published, revocation list signed, %s, read back and verified.",
		shown(base), count(issuer.Keys(), "key", "keys"), count(list.Entries, "entry", "entries")), nil
}

// allowed returns nil for an https address with a host, and for an http
// address whose host is localhost or a loopback IP address.
func allowed(u *url.URL) error {
	switch {
	case u.Host == "":
		return errors.New("it has no host")
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && loopback(u.Hostname()):
		return nil
	case u.Scheme == "http":
		return errors.New("http is accepted for a loopback address only (localhost, 127.0.0.0/8, ::1); use https")
	}
	return errors.New("it is not an https address")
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
