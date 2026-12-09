package atx

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// The versions of the credential this package has a signed form for.
const (
	Version10 = "1.0"
	Version11 = "1.1"
)

// revocationListMembers are the members of a revocation list's body. A text
// that carries one of them is not read as a credential, whatever else it
// carries: a thing signed as a list is never accepted as a credential.
var revocationListMembers = []string{"revocations", "entryCount", "crlNumber", "thisUpdate", "nextUpdate"}

// membersV10 are the members the signed bytes of version 1.0 cover, in the
// order the bytes write them.
var membersV10 = []string{"agentId", "agentDid", "version", "contentHash", "buildAttestation", "issuerDid",
	"trustLevel", "trustScore", "issuedAt", "expiresAt", "atcVersion"}

// membersV11 are the members the signed bytes of version 1.1 cover.
// declaredPurpose is covered when the credential carries one.
var membersV11 = []string{"atcVersion", "agentId", "agentDid", "publisher", "publisherDid", "version", "contentHash",
	"buildAttestation", "capabilities", "declaredPurpose", "behavioralProfile", "scanSummary", "trustScore",
	"trustLevel", "issuedAt", "expiresAt", "issuerDid", "issuerChain"}

// SignedBytes returns the bytes a JSON trust credential is signed over. Every
// signer and verifier on the server makes them by this function.
//
// Version 1.1: the RFC 8785 form of a projection of the members atcVersion,
// agentId, agentDid, publisher, publisherDid, version, contentHash,
// buildAttestation, capabilities, declaredPurpose (when present and not an
// empty object), behavioralProfile (null when absent, else checksum,
// generatedAt and observationDays), scanSummary (always its six members),
// trustScore (a string with six decimals), trustLevel, issuedAt, expiresAt
// (both in UTC to the second), issuerDid and issuerChain.
//
// Version 1.0: eleven fields joined by "|": agentId, agentDid, version,
// contentHash, buildAttestation, issuerDid, trustLevel, trustScore with six
// decimals, issuedAt, expiresAt and the literal 1.0. A field that holds "|"
// is refused, because the joined bytes would then have two readings.
//
// No other member changes the bytes: id, transparencyLogIndex, signatures,
// revoked and jurisdiction are among those outside them.
//
// The error wraps ErrParse, ErrNotCredential, ErrUnsupportedVersion or
// ErrMalformed. The body of a revocation list is refused with
// ErrNotCredential.
func SignedBytes(credential []byte) ([]byte, error) {
	c, err := readCredential(credential)
	if err != nil {
		return nil, err
	}
	return c.signed, nil
}

// credential is what the verifier reads of a credential. Every value in it
// but signatures comes from a member the signed bytes cover.
type credential struct {
	version   string
	agentID   string
	agentDID  string
	issuerDID string
	issuedAt  time.Time
	expiresAt time.Time
	// signed is what SignedBytes returns.
	signed []byte
	// covered names the members the signed bytes were made from.
	covered []string
	// signatures is the signatures member as it was parsed, nil when absent.
	signatures any
}

func readCredential(data []byte) (*credential, error) {
	doc, err := strictParse(data)
	if err != nil {
		return nil, err
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: it is not a JSON object", ErrNotCredential)
	}
	for _, name := range revocationListMembers {
		if _, listed := obj[name]; listed {
			return nil, fmt.Errorf("%w: it carries %s, a member of a revocation list", ErrNotCredential, name)
		}
	}
	rawVersion, ok := obj["atcVersion"]
	if !ok {
		return nil, fmt.Errorf("%w: it has no atcVersion member", ErrNotCredential)
	}
	version, ok := rawVersion.(string)
	if !ok {
		return nil, fmt.Errorf("%w: atcVersion is not a string", ErrMalformed)
	}
	if version != Version10 && version != Version11 {
		return nil, fmt.Errorf("%w: unsupported atcVersion %q", ErrUnsupportedVersion, version)
	}

	m := &members{obj: obj}
	c := &credential{
		version:    version,
		agentID:    m.requiredString("agentId"),
		agentDID:   m.requiredString("agentDid"),
		issuerDID:  m.requiredString("issuerDid"),
		issuedAt:   m.time("issuedAt"),
		expiresAt:  m.time("expiresAt"),
		signatures: obj["signatures"],
	}
	trustScore := m.trustScore()
	trustLevel := m.integer(obj, "trustLevel", "trustLevel", true)
	if trustLevel < math.MinInt32 || trustLevel > math.MaxInt32 {
		m.fail("trustLevel is beyond the range of a 32-bit integer")
	}
	issuedAt, expiresAt := formatTime(c.issuedAt), formatTime(c.expiresAt)

	if version == Version10 {
		fields := []string{
			c.agentID,
			c.agentDID,
			m.presentString("version"),
			m.presentString("contentHash"),
			m.optionalString(obj, "buildAttestation", "buildAttestation"),
			c.issuerDID,
			strconv.FormatInt(trustLevel, 10),
			trustScore,
			issuedAt,
			expiresAt,
			Version10,
		}
		for i, field := range fields {
			if strings.Contains(field, "|") {
				m.fail(membersV10[i] + " holds the separator | of the version 1.0 form")
			}
		}
		if m.err != nil {
			return nil, m.err
		}
		c.signed = []byte(strings.Join(fields, "|"))
		c.covered = append([]string(nil), membersV10...)
		return c, nil
	}

	tbs := map[string]any{
		"atcVersion":        version,
		"agentId":           c.agentID,
		"agentDid":          c.agentDID,
		"publisher":         m.optionalString(obj, "publisher", "publisher"),
		"publisherDid":      m.optionalString(obj, "publisherDid", "publisherDid"),
		"version":           m.presentString("version"),
		"contentHash":       m.presentString("contentHash"),
		"buildAttestation":  m.optionalString(obj, "buildAttestation", "buildAttestation"),
		"capabilities":      m.strings("capabilities"),
		"behavioralProfile": m.behavioralProfile(),
		"scanSummary":       m.scanSummary(),
		"trustScore":        trustScore,
		"trustLevel":        trustLevel,
		"issuedAt":          issuedAt,
		"expiresAt":         expiresAt,
		"issuerDid":         c.issuerDID,
		"issuerChain":       m.strings("issuerChain"),
	}
	// An absent declaredPurpose, a null one and an empty object are left out
	// of the bytes, so a credential without a purpose has the bytes it had
	// before the member existed. Any other value is covered as it is written.
	purpose := obj["declaredPurpose"]
	if empty, isObject := purpose.(map[string]any); purpose != nil && !(isObject && len(empty) == 0) {
		tbs["declaredPurpose"] = purpose
	}
	if m.err != nil {
		return nil, m.err
	}
	signed, err := appendCanonical(make([]byte, 0, 1024), tbs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	c.signed = signed
	for _, name := range membersV11 {
		if _, covered := tbs[name]; covered {
			c.covered = append(c.covered, name)
		}
	}
	return c, nil
}

// members reads the members of a credential the signed bytes cover. It keeps
// the first fault it meets in err, which wraps ErrMalformed.
type members struct {
	obj map[string]any
	err error
}

func (m *members) fail(what string) {
	if m.err == nil {
		m.err = fmt.Errorf("%w: %s", ErrMalformed, what)
	}
}

// requiredString reads a member that must be a string that is not empty.
func (m *members) requiredString(name string) string {
	s, ok := m.obj[name].(string)
	if !ok || s == "" {
		m.fail(name + " is not a string that is not empty")
	}
	return s
}

// presentString reads a member that must be a string.
func (m *members) presentString(name string) string {
	s, ok := m.obj[name].(string)
	if !ok {
		m.fail(name + " is not a string")
	}
	return s
}

// optionalString reads member name of obj, which is "" when absent or null
// and must be a string otherwise. path names the member in a fault.
func (m *members) optionalString(obj map[string]any, name, path string) string {
	switch v := obj[name].(type) {
	case nil:
		return ""
	case string:
		return v
	}
	m.fail(path + " is not a string")
	return ""
}

// integer reads member name of obj as a whole number a binary64 holds
// exactly. An absent or null member is 0 unless required.
func (m *members) integer(obj map[string]any, name, path string, required bool) int64 {
	raw := obj[name]
	if raw == nil && !required {
		return 0
	}
	n, ok := raw.(json.Number)
	if !ok {
		m.fail(path + " is not a number")
		return 0
	}
	const maxExact = 1<<53 - 1
	if i, err := strconv.ParseInt(string(n), 10, 64); err == nil {
		if i < -maxExact || i > maxExact {
			m.fail(path + " is beyond the whole numbers a binary64 holds exactly")
		}
		return i
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || f != math.Trunc(f) || math.Abs(f) > maxExact {
		m.fail(path + " is not a whole number a binary64 holds exactly")
		return 0
	}
	return int64(f)
}

// trustScore writes the score with six decimals, rounding the binary64 value
// half to even, the form every signer of this credential writes.
func (m *members) trustScore() string {
	n, ok := m.obj["trustScore"].(json.Number)
	if !ok {
		m.fail("trustScore is not a number")
		return ""
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		m.fail("trustScore is beyond the binary64 range")
		return ""
	}
	s := strconv.FormatFloat(f, 'f', 6, 64)
	if s == "-0.000000" {
		// A score that rounds to zero has one form, without a sign.
		s = "0.000000"
	}
	return s
}

// time reads a member that must be an RFC 3339 time.
func (m *members) time(name string) time.Time {
	s, ok := m.obj[name].(string)
	if !ok {
		m.fail(name + " is not a string")
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		m.fail(name + " is not an RFC 3339 time")
	}
	return t
}

// formatTime writes t in UTC to the second, the form the signed bytes hold.
func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// strings reads a member that is an array of strings. An absent or null
// member is the empty array.
func (m *members) strings(name string) []any {
	raw := m.obj[name]
	if raw == nil {
		return []any{}
	}
	items, ok := raw.([]any)
	if !ok {
		m.fail(name + " is not an array")
		return []any{}
	}
	for _, item := range items {
		if _, ok := item.(string); !ok {
			m.fail(name + " holds a member that is not a string")
			return []any{}
		}
	}
	return items
}

// behavioralProfile projects the member: null when absent or null, else its
// three members, each in its form whether or not the credential wrote it.
func (m *members) behavioralProfile() any {
	raw := m.obj["behavioralProfile"]
	if raw == nil {
		return nil
	}
	profile, ok := raw.(map[string]any)
	if !ok {
		m.fail("behavioralProfile is not an object")
		return nil
	}
	generatedAt := m.optionalString(profile, "generatedAt", "behavioralProfile.generatedAt")
	if generatedAt != "" {
		t, err := time.Parse(time.RFC3339, generatedAt)
		if err != nil {
			m.fail("behavioralProfile.generatedAt is not an RFC 3339 time")
		}
		generatedAt = formatTime(t)
	}
	return map[string]any{
		"checksum":        m.optionalString(profile, "checksum", "behavioralProfile.checksum"),
		"generatedAt":     generatedAt,
		"observationDays": m.integer(profile, "observationDays", "behavioralProfile.observationDays", false),
	}
}

// scanSummary projects the member to its six members, always all six.
func (m *members) scanSummary() any {
	scan := map[string]any{}
	if raw := m.obj["scanSummary"]; raw != nil {
		var ok bool
		if scan, ok = raw.(map[string]any); !ok {
			m.fail("scanSummary is not an object")
			scan = map[string]any{}
		}
	}
	return map[string]any{
		"hma":              m.optionalString(scan, "hma", "scanSummary.hma"),
		"criticalFindings": m.integer(scan, "criticalFindings", "scanSummary.criticalFindings", false),
		"highFindings":     m.integer(scan, "highFindings", "scanSummary.highFindings", false),
		"secretless":       m.optionalString(scan, "secretless", "scanSummary.secretless"),
		"cryptoServe":      m.optionalString(scan, "cryptoServe", "scanSummary.cryptoServe"),
		"oasbLevel":        m.optionalString(scan, "oasbLevel", "scanSummary.oasbLevel"),
	}
}
