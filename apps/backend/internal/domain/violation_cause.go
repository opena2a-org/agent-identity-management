package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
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
// accepted: an unknown kind, a reference that is too long, or a reference
// that is the address of a machine or a network.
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
// not one of the six, a reference longer than MaxViolationCauseRefLength, and
// a reference that IsMachineOrNetworkAddress.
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

// IsMachineOrNetworkAddress reports whether ref is the address of a machine or
// a network rather than a reference to a source. It is true for:
//
//   - an IP address, version 4 or 6, bare, in brackets or with a zone;
//   - an IP range in CIDR form;
//   - a hardware (MAC) address;
//   - a host and a port, whatever the host ("10.0.0.7:8443", "db.internal:5432");
//   - "localhost";
//   - a URL whose host is an IP address or localhost, and a URL that names
//     only a host (no path, query or fragment).
//
// A URL of a document on a named host ("https://docs.example.com/page") is a
// reference to content and is not an address. A bare host name without a port
// cannot be told from a file name and is not treated as an address.
func IsMachineOrNetworkAddress(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	if isIPLiteral(ref) {
		return true
	}
	if _, err := netip.ParsePrefix(ref); err == nil {
		return true
	}
	if _, err := net.ParseMAC(ref); err == nil {
		return true
	}
	if strings.EqualFold(ref, "localhost") {
		return true
	}
	if strings.Contains(ref, "://") {
		parsed, err := url.Parse(ref)
		if err != nil {
			return false
		}
		host := parsed.Hostname()
		if host == "" {
			return false
		}
		if isIPLiteral(host) || strings.EqualFold(host, "localhost") {
			return true
		}
		onlyHost := (parsed.Path == "" || parsed.Path == "/") && parsed.RawQuery == "" && parsed.Fragment == ""
		return onlyHost
	}
	if host, port, err := net.SplitHostPort(ref); err == nil && host != "" && !strings.ContainsAny(host, " \t/") {
		if n, convErr := strconv.Atoi(port); convErr == nil && n >= 0 && n <= 65535 {
			return true
		}
	}
	return false
}

// isIPLiteral reports whether s is an IP address, allowing the brackets and
// the zone an IPv6 address can carry.
func isIPLiteral(s string) bool {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}

// AppliedPenaltyBetween is the applied penalty of a violation whose handling
// moved the stored score from before to after: the change in the stored
// score, on the score's own 0.0 to 1.0 scale, negative when the score fell.
// It is rounded to four places, the precision the record stores.
func AppliedPenaltyBetween(before, after float64) float64 {
	return math.Round((after-before)*10000) / 10000
}
