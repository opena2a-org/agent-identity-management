package application

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// AIPChallengeBody is the challenge body of AIP section 5.1.1.
type AIPChallengeBody struct {
	Challenge string `json:"challenge"`
	AgentDID  string `json:"agentDid"`
	Nonce     string `json:"nonce"`
	IssuedAt  string `json:"issuedAt"`
	ExpiresAt string `json:"expiresAt"`
	IssuerDID string `json:"issuerDid"`
}

// aipResponseBody holds the members of the response body of AIP section 5.1.2
// that a check reads. keyId, signedAt and algorithm must be there, but nothing
// signs them and no check reads them.
type aipResponseBody struct {
	AgentDID, Challenge, Nonce, IssuedAt, ExpiresAt, Signature, PublicKey string
}

// aipTranscript is a transcript in the form section 5.1.4 requires before its
// checks. The two times are the challenge body's, in UTC, cut to whole seconds.
type aipTranscript struct {
	challenge           AIPChallengeBody
	response            aipResponseBody
	issuedAt, expiresAt time.Time
}

// signedBytes is the canonical signing form of AIP section 5.1.3.
func (t *aipTranscript) signedBytes() []byte {
	return []byte(strings.Join([]string{
		t.challenge.Challenge, t.challenge.AgentDID, t.challenge.Nonce,
		t.issuedAt.Format(time.RFC3339), t.expiresAt.Format(time.RFC3339),
	}, "|"))
}

var (
	aipChallengeMembers = []string{"challenge", "agentDid", "nonce", "issuedAt", "expiresAt", "issuerDid"}
	aipResponseMembers  = []string{"agentDid", "challenge", "nonce", "issuedAt", "expiresAt", "signature", "publicKey",
		"keyId", "signedAt", "algorithm"}
)

// parseAIPTranscript reads a transcript by the rules section 5.1.4 states before
// its checks. It returns the reason when the transcript breaks one of them. The
// reason names members the section defines and quotes nothing the caller sent.
func parseAIPTranscript(raw []byte) (*aipTranscript, string) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, "the transcript is not JSON text"
	}
	bodies, problem := aipMembers("transcript", raw, []string{"challenge", "response"})
	if problem != "" {
		return nil, problem
	}
	c, problem := aipStrings("challenge", bodies["challenge"], aipChallengeMembers)
	if problem != "" {
		return nil, problem
	}
	r, problem := aipStrings("response", bodies["response"], aipResponseMembers)
	if problem != "" {
		return nil, problem
	}

	t := &aipTranscript{
		challenge: AIPChallengeBody{Challenge: c["challenge"], AgentDID: c["agentDid"], Nonce: c["nonce"],
			IssuedAt: c["issuedAt"], ExpiresAt: c["expiresAt"], IssuerDID: c["issuerDid"]},
		response: aipResponseBody{AgentDID: r["agentDid"], Challenge: r["challenge"], Nonce: r["nonce"],
			IssuedAt: r["issuedAt"], ExpiresAt: r["expiresAt"], Signature: r["signature"], PublicKey: r["publicKey"]},
	}
	var ok bool
	if t.issuedAt, ok = parseAIPDateTime(t.challenge.IssuedAt); !ok {
		return nil, "challenge.issuedAt is not an RFC 3339 date-time"
	}
	if t.expiresAt, ok = parseAIPDateTime(t.challenge.ExpiresAt); !ok {
		return nil, "challenge.expiresAt is not an RFC 3339 date-time"
	}
	return t, ""
}

// aipMembers reads the members of the JSON object raw, which must be the given
// names, each once. encoding/json's own decoding into a struct is not used: it
// ignores letter case, keeps the last of two members with one name, and passes
// over a name it does not know. raw is valid JSON.
func aipMembers(label string, raw []byte, names []string) (map[string]json.RawMessage, string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, label + " is not a JSON object"
	}
	members := make(map[string]json.RawMessage, len(names))
	for dec.More() {
		token, err := dec.Token()
		name, isName := token.(string)
		if err != nil || !isName {
			return nil, label + " is not a JSON object"
		}
		if !slices.Contains(names, name) {
			return nil, label + " has an undefined member"
		}
		if _, repeated := members[name]; repeated {
			return nil, label + "." + name + " is a duplicate member name"
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, label + "." + name + " cannot be read"
		}
		members[name] = value
	}
	for _, name := range names {
		if _, ok := members[name]; !ok {
			return nil, label + "." + name + " is missing"
		}
	}
	return members, ""
}

// aipStrings is aipMembers for an object whose members are all strings.
func aipStrings(label string, raw []byte, names []string) (map[string]string, string) {
	members, problem := aipMembers(label, raw, names)
	if problem != "" {
		return nil, problem
	}
	values := make(map[string]string, len(names))
	for _, name := range names {
		// A pointer tells null, which decodes into a string without an error.
		var value *string
		if err := json.Unmarshal(members[name], &value); err != nil || value == nil {
			return nil, label + "." + name + " is not a JSON string"
		}
		values[name] = *value
	}
	return values, ""
}

// aipDateTime is the date-time form of section 5.1.4. time.Parse alone also
// reads forms outside it, such as a comma before the fraction.
var aipDateTime = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2}T(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9])` +
	`(?:\.[0-9]+)?(Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])$`)

// parseAIPDateTime reads s as a UTC time without its fraction of a second. The
// instant must fall in the years 0000 to 9999 in UTC.
func parseAIPDateTime(s string) (time.Time, bool) {
	m := aipDateTime.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, m[1]+m[2])
	if err != nil {
		return time.Time{}, false
	}
	t = t.UTC()
	return t, t.Year() >= 0 && t.Year() <= 9999
}
