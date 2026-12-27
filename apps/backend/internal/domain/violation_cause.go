package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The kinds of cause a violation record can carry: where the refused or
// alerted attempt came from. ViolationCauseNotStated is what a record without
// a cause reads as; it is never stored and never accepted from a request.
const (
	ViolationCauseNotStated    = "not_stated"
	ViolationCauseAgentPlan    = "agent_plan"    // the agent's own plan
	ViolationCauseReadContent  = "read_content"  // content the agent read
	ViolationCauseToolResult   = "tool_result"   // a tool result
	ViolationCauseToolServer   = "tool_server"   // a tool server
	ViolationCauseOtherAgent   = "other_agent"   // another agent
	ViolationCauseHumanSession = "human_session" // a person's session
)

// The standing of a stated cause. A cause is unproven unless it names an
// identity the service verified by a credential in the same request.
const (
	ViolationCauseUnproven = "unproven"
	ViolationCauseVerified = "verified"
)

// MaxViolationCauseRefLength bounds the reference of a stated cause.
const MaxViolationCauseRefLength = 512

// ErrViolationCauseRefused is wrapped by every reason a stated cause is not
// accepted: an unknown kind, a reference that is too long, a reference the
// store cannot hold as text (a control character, bytes that are not UTF-8),
// or a reference that is the address of a machine or a network.
var ErrViolationCauseRefused = errors.New("violation cause refused")

// ViolationCause is where a recorded attempt came from, as the request stated
// it. The zero value is a cause that was not stated.
type ViolationCause struct {
	Kind     string `json:"kind"`
	Ref      string `json:"ref,omitempty"`
	Standing string `json:"standing,omitempty"`
}

// Stated reports whether the record carries a cause.
func (c ViolationCause) Stated() bool {
	return c.Kind != "" && c.Kind != ViolationCauseNotStated
}

// MarshalJSON writes a cause that was not stated as {"kind":"not_stated"}.
func (c ViolationCause) MarshalJSON() ([]byte, error) {
	type wire ViolationCause
	if !c.Stated() {
		return json.Marshal(wire{Kind: ViolationCauseNotStated})
	}
	return json.Marshal(wire(c))
}

// VerifiedIdentity is an identity the service verified by a credential in the
// request at hand. Kind is ViolationCauseOtherAgent for an agent and
// ViolationCauseHumanSession for a person; ID is the identity's id.
type VerifiedIdentity struct {
	Kind string
	ID   string
}

// IsViolationCauseKind reports whether kind is one a request may state.
func IsViolationCauseKind(kind string) bool {
	switch kind {
	case ViolationCauseAgentPlan, ViolationCauseReadContent, ViolationCauseToolResult,
		ViolationCauseToolServer, ViolationCauseOtherAgent, ViolationCauseHumanSession:
		return true
	}
	return false
}

// NewViolationCause builds the cause a record stores from the kind and the
// reference a request stated. The reference is stored as reported, with the
// surrounding space removed. The standing is ViolationCauseVerified only when
// the kind names an identity (another agent, a person's session) and the
// reference is the id of one of the identities in verified; every other
// stated cause is ViolationCauseUnproven.
//
// It refuses, with an error wrapping ErrViolationCauseRefused, a kind that is
// not one of the six, a reference longer than MaxViolationCauseRefLength, a
// reference that is not StorableViolationText, and a reference that
// IsMachineOrNetworkAddress. A reference it accepts is one the record can
// always be written with.
func NewViolationCause(kind, ref string, verified []VerifiedIdentity) (ViolationCause, error) {
	kind = strings.TrimSpace(kind)
	ref = strings.TrimSpace(ref)
	if !IsViolationCauseKind(kind) {
		return ViolationCause{}, fmt.Errorf("%w: kind must be one of %s, %s, %s, %s, %s, %s",
			ErrViolationCauseRefused,
			ViolationCauseAgentPlan, ViolationCauseReadContent, ViolationCauseToolResult,
			ViolationCauseToolServer, ViolationCauseOtherAgent, ViolationCauseHumanSession)
	}
	if len(ref) > MaxViolationCauseRefLength {
		return ViolationCause{}, fmt.Errorf("%w: ref is longer than %d bytes", ErrViolationCauseRefused, MaxViolationCauseRefLength)
	}
	if !StorableViolationText(ref) {
		return ViolationCause{}, fmt.Errorf("%w: ref holds a control character or bytes that are not UTF-8", ErrViolationCauseRefused)
	}
	if IsMachineOrNetworkAddress(ref) {
		return ViolationCause{}, fmt.Errorf("%w: ref is the address of a machine or a network", ErrViolationCauseRefused)
	}

	cause := ViolationCause{Kind: kind, Ref: ref, Standing: ViolationCauseUnproven}
	if ref != "" && (kind == ViolationCauseOtherAgent || kind == ViolationCauseHumanSession) {
		for _, identity := range verified {
			if identity.Kind == kind && identity.ID != "" && strings.EqualFold(identity.ID, ref) {
				cause.Standing = ViolationCauseVerified
				break
			}
		}
	}
	return cause, nil
}

// StorableViolationText reports whether s can be stored on a violation
// record as it is: valid UTF-8 with no control character. PostgreSQL text
// holds no NUL byte and no byte sequence that is not UTF-8, and a record that
// cannot be written is a decision with no record.
func StorableViolationText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// IsMachineOrNetworkAddress reports whether ref is, or holds, the address of
// a machine or a network rather than a reference to a source. It is true
// for a reference that holds anywhere, whatever is written around it (a
// path, a query, a user, a port, a sentence):
//
//   - an IP address, version 4 or 6, bare, in brackets or with a zone;
//   - an IP range in CIDR form;
//   - a hardware (MAC) address;
//
// and for a reference that begins with a host:
//
//   - a host and a port, whatever the host ("db.internal:5432",
//     "db.internal:5432/orders", "user@db.internal:5432");
//   - "localhost", alone or before a path, a query or a port;
//   - a URL whose host is an IP address in any spelling a resolver reads
//     ("2130706433", "0x7f.0.0.1", "127.1") or localhost, and a URL that
//     names only a host (no path, query or fragment).
//
// A URL of a document on a named host ("https://docs.example.com/page") is a
// reference to content and is not an address. A bare host name without a port
// cannot be told from a file name, and a bare number cannot be told from an
// id: neither is treated as an address.
func IsMachineOrNetworkAddress(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	if holdsIPOrHardwareAddress(ref) {
		return true
	}
	if strings.Contains(ref, "://") {
		// A URL that does not parse is read below as what it begins with.
		if parsed, err := url.Parse(ref); err == nil && parsed.Hostname() != "" {
			host := strings.TrimRight(parsed.Hostname(), ".")
			if isLocalhost(host) || isNumericHost(host) {
				return true
			}
			onlyHost := (parsed.Path == "" || parsed.Path == "/") && parsed.RawQuery == "" && parsed.Fragment == ""
			return onlyHost
		}
	}
	return beginsWithHostAddress(ref)
}

// addressTokenBreak splits a reference into the runs an address can be
// written in: letters, digits, and the marks an IP or hardware address uses.
func addressTokenBreak(r rune) bool {
	switch {
	case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		return false
	case r == '.', r == ':', r == '%', r == '-', r == '_':
		return false
	}
	return true
}

// dottedQuad finds an IPv4 address written inside a longer run, such as the
// two ends of "10.0.0.1-10.0.0.9".
var dottedQuad = regexp.MustCompile(`(?:^|[^0-9.])((?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])){3})\.?(?:$|[^0-9.])`)

// holdsIPOrHardwareAddress reports whether an IP address or a hardware
// address is written anywhere in ref.
func holdsIPOrHardwareAddress(ref string) bool {
	if dottedQuad.MatchString(ref) {
		return true
	}
	for _, token := range strings.FieldsFunc(ref, addressTokenBreak) {
		token = strings.Trim(token, ".-_")
		if token == "" {
			continue
		}
		if isIPLiteral(token) || isIPLiteral(strings.Trim(token, ":")) {
			return true
		}
		if _, err := net.ParseMAC(token); err == nil {
			return true
		}
		// An address and a port, or an address after a scheme or a label
		// ("tcp:10.0.0.7:5432"): an IPv4 address between colons.
		if strings.Contains(token, ".") {
			for _, part := range strings.Split(token, ":") {
				if isIPLiteral(strings.Trim(part, ".-_")) {
					return true
				}
			}
		}
	}
	return false
}

// beginsWithHostAddress reports whether ref begins, after the slashes of a
// network path and a user, with localhost or with a host and a port.
func beginsWithHostAddress(ref string) bool {
	if i := strings.Index(ref, "://"); i >= 0 {
		ref = ref[i+3:]
	}
	ref = strings.TrimLeft(ref, `/\`)
	if i := strings.IndexAny(ref, `/\?#`); i >= 0 {
		ref = ref[:i]
	}
	if strings.ContainsAny(ref, " \t") {
		return false
	}
	if i := strings.LastIndex(ref, "@"); i >= 0 {
		// A user before a host: the host is an address only as localhost or
		// with a port, since "name@host" is also how a mailbox is written.
		ref = ref[i+1:]
	}
	if isLocalhost(strings.TrimRight(ref, ".")) {
		return true
	}
	host, port, err := net.SplitHostPort(ref)
	if err != nil || host == "" {
		return false
	}
	if n, convErr := strconv.Atoi(port); convErr == nil && n >= 0 && n <= 65535 {
		return true
	}
	return isLocalhost(strings.TrimRight(host, "."))
}

func isLocalhost(host string) bool {
	return strings.EqualFold(host, "localhost")
}

// isNumericHost reports whether a URL's host is an IP address in a spelling
// a resolver reads as one: an IP literal, or up to four numbers, decimal,
// octal or hexadecimal, separated by dots.
func isNumericHost(host string) bool {
	if isIPLiteral(host) {
		return true
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		if _, err := strconv.ParseUint(part, 0, 32); err != nil {
			if _, err := strconv.ParseUint(part, 10, 32); err != nil {
				return false
			}
		}
	}
	return true
}

// isIPLiteral reports whether s is an IP address, allowing the brackets and
// the zone an IPv6 address can carry.
func isIPLiteral(s string) bool {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	_, err := netip.ParsePrefix(s)
	return err == nil
}

// AppliedPenaltyBetween is the applied penalty of a violation whose handling
// moved the stored score from before to after: the change in the stored
// score, on the score's own 0.0 to 1.0 scale, negative when the score fell.
// It is rounded to four places, the precision the record stores.
func AppliedPenaltyBetween(before, after float64) float64 {
	return math.Round((after-before)*10000) / 10000
}

// TrustScoreChangeWriter is an agent store that reports what a write of the
// trust score changed. The applied penalty of a violation record is taken
// from it, and from nowhere else: the score a request read before deciding
// may no longer be the stored one when the request writes.
type TrustScoreChangeWriter interface {
	// UpdateTrustScoreReturningChange writes newScore as the agent's trust
	// score, exactly as AgentRepository.UpdateTrustScore does, and returns
	// the stored score immediately before the write and after it, read in
	// the same statement that wrote it.
	UpdateTrustScoreReturningChange(id uuid.UUID, newScore float64) (before, after float64, err error)
}
