package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxAccessPurposeLength bounds the declared purpose of an access request, in
// Unicode code points. It is the bound of the ATX declaredPurpose statement
// (MaxPurposeStatementLength), so a purpose read from a credential and one
// sent beside it have the same room.
const MaxAccessPurposeLength = MaxPurposeStatementLength

// MaxAccessPurposeRefLength bounds the optional reference to the task or
// credential the purpose came from, in Unicode code points.
const MaxAccessPurposeRefLength = 128

// MaxAccessPurposeCredentialBytes bounds the ATX a request may present for its
// declared purpose to be read from.
const MaxAccessPurposeCredentialBytes = 64 * 1024

// Where the stored purpose of an access request was read from.
const (
	AccessPurposeSourceRequest    = "request"
	AccessPurposeSourceCredential = "credential"
)

// AccessPurpose is the purpose an agent declared for one access request. It is
// the agent's own statement: the server bounds it, keeps it beside the
// decision when the deployment stores declared purposes, and makes no decision
// from it. It is untrusted text: it is never written into a log line, a span,
// a query's text or an event that leaves the deployment.
type AccessPurpose struct {
	// Text is the purpose, as sent. Never empty.
	Text string
	// Ref optionally names the task or credential the purpose came from.
	Ref string
	// Source is AccessPurposeSourceRequest or AccessPurposeSourceCredential.
	Source string
}

// boundedText checks one text member: valid UTF-8, no NUL (the database's text
// type cannot hold one), and at most max code points.
// The answer is the reason the member is refused, or the empty text.
func boundedText(name, value string, max int) string {
	if !utf8.ValidString(value) {
		return name + " is not valid UTF-8"
	}
	if strings.ContainsRune(value, 0) {
		return name + " contains a NUL character"
	}
	if n := utf8.RuneCountInString(value); n > max {
		return fmt.Sprintf("%s is longer than %d characters", name, max)
	}
	return ""
}

// ResolveAccessPurpose validates what an access request said about its
// purpose and returns the purpose to keep, or nil when the request declared
// none.
//
// text and ref are the request's declaredPurpose and purposeRef members; nil
// means the member was absent. credential is the ATX the request presented
// under atx, or empty. When the credential carries declaredPurpose.statement
// the purpose is read from there, and a declaredPurpose member in the request
// that differs from it is refused. The credential's signature is not checked
// here: the statement is kept as the agent's own text either way.
//
// refusal is empty when the request is accepted. Otherwise it is the reason,
// a fixed line per cause that names the member and the rule and never quotes
// the purpose.
func ResolveAccessPurpose(text, ref *string, credential json.RawMessage) (purpose *AccessPurpose, refusal string) {
	if text != nil {
		if reason := boundedText("declaredPurpose", *text, MaxAccessPurposeLength); reason != "" {
			return nil, reason
		}
		if strings.TrimSpace(*text) == "" {
			return nil, "declaredPurpose is empty"
		}
	}
	refValue := ""
	if ref != nil {
		if reason := boundedText("purposeRef", *ref, MaxAccessPurposeRefLength); reason != "" {
			return nil, reason
		}
		refValue = *ref
	}

	statement, carried, reason := credentialPurposeStatement(credential)
	if reason != "" {
		return nil, reason
	}
	if carried {
		if text != nil && *text != statement {
			return nil, "declaredPurpose differs from the declaredPurpose statement of the presented ATX"
		}
		return &AccessPurpose{Text: statement, Ref: refValue, Source: AccessPurposeSourceCredential}, ""
	}
	if text == nil {
		if ref != nil {
			return nil, "purposeRef was sent without a declaredPurpose"
		}
		return nil, ""
	}
	return &AccessPurpose{Text: *text, Ref: refValue, Source: AccessPurposeSourceRequest}, ""
}

// credentialPurposeStatement reads declaredPurpose.statement from a presented
// ATX. carried is false when no credential was presented or it declares no
// statement. refusal is the reason the credential cannot be read, or empty.
func credentialPurposeStatement(credential json.RawMessage) (statement string, carried bool, refusal string) {
	trimmed := bytes.TrimSpace(credential)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false, ""
	}
	if len(trimmed) > MaxAccessPurposeCredentialBytes {
		return "", false, fmt.Sprintf("atx is larger than %d bytes", MaxAccessPurposeCredentialBytes)
	}
	var doc struct {
		DeclaredPurpose *struct {
			Statement *string `json:"statement"`
		} `json:"declaredPurpose"`
	}
	if trimmed[0] != '{' || json.Unmarshal(trimmed, &doc) != nil {
		return "", false, "atx is not an ATX credential object"
	}
	if doc.DeclaredPurpose == nil || doc.DeclaredPurpose.Statement == nil {
		return "", false, ""
	}
	statement = *doc.DeclaredPurpose.Statement
	if reason := boundedText("the declaredPurpose statement of the presented ATX", statement, MaxAccessPurposeLength); reason != "" {
		return "", false, reason
	}
	if strings.TrimSpace(statement) == "" {
		return "", false, ""
	}
	return statement, true, ""
}

// Members of an audit entry's and a verification event's metadata that hold a
// declared purpose. siem.EventFromAuditLog leaves them out of the event it
// forwards.
const (
	AccessPurposeMetadataKey       = "declaredPurpose"
	AccessPurposeRefMetadataKey    = "purposeRef"
	AccessPurposeSourceMetadataKey = "purposeSource"
)

// AccessPurposeMetadataKeys lists the metadata members above.
var AccessPurposeMetadataKeys = []string{
	AccessPurposeMetadataKey,
	AccessPurposeRefMetadataKey,
	AccessPurposeSourceMetadataKey,
}
