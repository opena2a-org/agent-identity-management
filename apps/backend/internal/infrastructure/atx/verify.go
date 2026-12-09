package atx

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/pqc"
	domainatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/atc"
)

// The signature algorithms of a credential.
const (
	AlgorithmEd25519 = "Ed25519"
	AlgorithmMLDSA65 = "ML-DSA-65"
)

const (
	// MaxLifetime is the longest life Verify accepts: the time from issuedAt
	// to expiresAt. It is the server's one bound on the life of a credential.
	MaxLifetime = domainatc.MaxTTL
	// IssuedAtAllowance is how far after the verifier's clock issuedAt may
	// be. It is the server's bound on the difference between two clocks.
	IssuedAtAllowance = domainatc.MaxClockSkew
	// MaxSignatures is the most signatures a credential may carry.
	MaxSignatures = 16
)

// Reason names why a credential was refused. It is empty for an accepted one.
type Reason string

const (
	// ReasonParseError: the input is not a JSON text with one reading
	// (ErrParse), a duplicate member among the causes.
	ReasonParseError Reason = "PARSE_ERROR"
	// ReasonNotCredential: the input is JSON and not a credential
	// (ErrNotCredential), the body of a revocation list among the causes.
	ReasonNotCredential Reason = "NOT_A_CREDENTIAL"
	// ReasonUnsupportedVersion: no signed form for the credential's version.
	ReasonUnsupportedVersion Reason = "UNSUPPORTED_VERSION"
	// ReasonMalformed: a member is absent or of the wrong form.
	ReasonMalformed Reason = "MALFORMED"
	// ReasonExpired: the clock is after expiresAt.
	ReasonExpired Reason = "EXPIRED"
	// ReasonNotYetValid: issuedAt is after the clock by more than
	// IssuedAtAllowance.
	ReasonNotYetValid Reason = "NOT_YET_VALID"
	// ReasonLifetimeTooLong: expiresAt is after issuedAt by more than the
	// longest life.
	ReasonLifetimeTooLong Reason = "LIFETIME_TOO_LONG"
	// ReasonRevoked: the revocation view names the agent.
	ReasonRevoked Reason = "REVOKED"
	// ReasonRevocationUnknown: there is no revocation view, or it could not
	// answer.
	ReasonRevocationUnknown Reason = "REVOCATION_UNKNOWN"
	// ReasonUntrustedIssuer: the anchors do not hold the credential's issuer.
	ReasonUntrustedIssuer Reason = "UNTRUSTED_ISSUER"
	// ReasonSignatureInvalid: a signature did not verify under a key bound to
	// the issuer, or names an algorithm that is not one of the two, or no
	// Ed25519 signature verified.
	ReasonSignatureInvalid Reason = "SIGNATURE_INVALID"
	// ReasonSecondSignatureMissing: the issuer publishes keys of two
	// algorithms and the credential carries a valid signature of only one.
	ReasonSecondSignatureMissing Reason = "SECOND_SIGNATURE_MISSING"
)

// Key is one public key of an issuer.
type Key struct {
	// KeyID names the key in messages. It binds nothing: a key belongs to
	// the Issuer that holds it, whatever its KeyID looks like.
	KeyID string
	// Algorithm is AlgorithmEd25519 or AlgorithmMLDSA65.
	Algorithm string
	// Public is the raw public key: 32 bytes for Ed25519 and 1952 for
	// ML-DSA-65. A key of another length verifies nothing.
	Public []byte
}

// Issuer is one trusted issuer and the keys bound to it.
type Issuer struct {
	// DID is the name a credential gives in issuerDid.
	DID string
	// Keys are this issuer's keys. They verify credentials that name this
	// issuer and no other.
	Keys []Key
	// TwoAlgorithms says the issuer publishes keys of two algorithms. A
	// credential of such an issuer must carry a valid signature of each. An
	// issuer whose Keys hold both algorithms is treated the same whether or
	// not this is set.
	TwoAlgorithms bool
}

// Anchors are the issuers a verifier trusts.
type Anchors struct {
	Issuers []Issuer
}

// RevocationView answers whether an agent is revoked.
type RevocationView interface {
	// Revoked reports whether the agent a credential names by agentId and
	// agentDid is revoked. An error means the view cannot answer, and the
	// credential is then refused.
	Revoked(agentID, agentDID string) (bool, error)
}

// RevocationFunc is a RevocationView of one function.
type RevocationFunc func(agentID, agentDID string) (bool, error)

// Revoked calls f.
func (f RevocationFunc) Revoked(agentID, agentDID string) (bool, error) { return f(agentID, agentDID) }

// Result is the verdict on one credential.
type Result struct {
	// Accepted is true when every check passed.
	Accepted bool
	// Reason names the refusal. It is empty when Accepted.
	Reason Reason
	// Detail says what was refused, for a log. It is empty when Accepted.
	Detail string
	// MembersRead names every member of the credential the verdict was made
	// from: the members the signed bytes cover, and signatures. A member that
	// is not named here, revoked and jurisdiction among them, had no part in
	// the verdict.
	MembersRead []string
	// The fields below are set when Accepted, from members the signed bytes
	// cover.
	Version   string
	AgentID   string
	AgentDID  string
	IssuerDID string
	// VerifiedAlgorithms names each algorithm a signature verified under.
	VerifiedAlgorithms []string
}

func refuse(reason Reason, read []string, format string, args ...any) Result {
	return Result{Reason: reason, Detail: fmt.Sprintf(format, args...), MembersRead: read}
}

// Verify verifies a JSON trust credential at the time now, with MaxLifetime
// as the longest life. See VerifyWithin.
func Verify(credential []byte, anchors Anchors, revocations RevocationView, now time.Time) Result {
	return VerifyWithin(credential, anchors, revocations, now, MaxLifetime)
}

// VerifyWithin verifies a JSON trust credential at the time now and returns
// accept or a named reason. The checks, in order:
//
//  1. The input is a credential SignedBytes makes bytes for.
//  2. now is not after expiresAt.
//  3. issuedAt is not after now by more than IssuedAtAllowance.
//  4. expiresAt is after issuedAt, by no more than maxLifetime.
//  5. The revocation view does not name the agent. A nil view and a view
//     that cannot answer refuse.
//  6. The anchors hold the issuer the credential names.
//  7. Every signature the credential carries verifies over SignedBytes under
//     a key of its algorithm bound to that issuer: Ed25519 by the standard
//     library, ML-DSA-65 by pqc.VerifyMLDSA. A key bound to another issuer is
//     never tried.
//  8. An Ed25519 signature verified. Where the issuer publishes keys of two
//     algorithms, a signature of each verified: one alone is refused with
//     ReasonSecondSignatureMissing.
//
// Only members the signed bytes cover, and signatures, are read. The
// credential's own revoked member is not read: revocation is the view's
// answer. A threshold of signatures is not counted.
func VerifyWithin(credential []byte, anchors Anchors, revocations RevocationView, now time.Time, maxLifetime time.Duration) Result {
	c, err := readCredential(credential)
	if err != nil {
		switch {
		case errors.Is(err, ErrParse):
			return refuse(ReasonParseError, nil, "%v", err)
		case errors.Is(err, ErrNotCredential):
			return refuse(ReasonNotCredential, nil, "%v", err)
		case errors.Is(err, ErrUnsupportedVersion):
			return refuse(ReasonUnsupportedVersion, []string{"atcVersion"}, "%v", err)
		default:
			return refuse(ReasonMalformed, nil, "%v", err)
		}
	}
	read := append(c.covered, "signatures")

	if now.After(c.expiresAt) {
		return refuse(ReasonExpired, read, "expired at %s", formatTime(c.expiresAt))
	}
	if c.issuedAt.After(now.Add(IssuedAtAllowance)) {
		return refuse(ReasonNotYetValid, read, "not yet valid: issuedAt %s is more than %s after the clock",
			formatTime(c.issuedAt), IssuedAtAllowance)
	}
	if !c.expiresAt.After(c.issuedAt) {
		return refuse(ReasonMalformed, read, "expiresAt is not after issuedAt")
	}
	if life := c.expiresAt.Sub(c.issuedAt); life > maxLifetime {
		return refuse(ReasonLifetimeTooLong, read, "lifetime %s is longer than the longest life %s", life, maxLifetime)
	}

	if revocations == nil {
		return refuse(ReasonRevocationUnknown, read, "no revocation view was given")
	}
	revoked, err := revocations.Revoked(c.agentID, c.agentDID)
	if err != nil {
		return refuse(ReasonRevocationUnknown, read, "the revocation view could not answer: %v", err)
	}
	if revoked {
		return refuse(ReasonRevoked, read, "agent %s is revoked", c.agentID)
	}

	var keys []Key
	trusted, twoAlgorithms := false, false
	for _, issuer := range anchors.Issuers {
		if issuer.DID == c.issuerDID {
			trusted = true
			twoAlgorithms = twoAlgorithms || issuer.TwoAlgorithms
			keys = append(keys, issuer.Keys...)
		}
	}
	if !trusted {
		return refuse(ReasonUntrustedIssuer, read, "untrusted issuer %s", c.issuerDID)
	}
	if hasAlgorithm(keys, AlgorithmEd25519) && hasAlgorithm(keys, AlgorithmMLDSA65) {
		twoAlgorithms = true
	}

	signatures, problem := readSignatures(c.signatures)
	if problem != nil {
		return refuse(problem.reason, read, "%s", problem.detail)
	}
	verified := map[string]bool{}
	for _, sig := range signatures {
		switch sig.algorithm {
		case AlgorithmEd25519, AlgorithmMLDSA65:
		default:
			return refuse(ReasonSignatureInvalid, read, "unsupported signature algorithm %q", sig.algorithm)
		}
		value, err := base64.StdEncoding.DecodeString(sig.value)
		if err != nil {
			return refuse(ReasonSignatureInvalid, read, "signature %q is not base64", sig.keyID)
		}
		if !hasAlgorithm(keys, sig.algorithm) {
			return refuse(ReasonSignatureInvalid, read, "signature %q: no %s key is bound to issuer %s",
				sig.keyID, sig.algorithm, c.issuerDID)
		}
		if !verifiesUnderOne(keys, sig.algorithm, c.signed, value) {
			return refuse(ReasonSignatureInvalid, read, "%s signature %q did not verify under a key bound to issuer %s",
				sig.algorithm, sig.keyID, c.issuerDID)
		}
		verified[sig.algorithm] = true
	}

	if twoAlgorithms && verified[AlgorithmEd25519] != verified[AlgorithmMLDSA65] {
		carried, missing := AlgorithmEd25519, AlgorithmMLDSA65
		if verified[AlgorithmMLDSA65] {
			carried, missing = missing, carried
		}
		return refuse(ReasonSecondSignatureMissing, read,
			"issuer %s publishes keys of two algorithms and the credential carries a valid signature of %s alone: a valid %s signature is missing",
			c.issuerDID, carried, missing)
	}
	if !verified[AlgorithmEd25519] {
		return refuse(ReasonSignatureInvalid, read, "no Ed25519 signature verified")
	}

	result := Result{Accepted: true, MembersRead: read, Version: c.version,
		AgentID: c.agentID, AgentDID: c.agentDID, IssuerDID: c.issuerDID}
	for _, algorithm := range []string{AlgorithmEd25519, AlgorithmMLDSA65} {
		if verified[algorithm] {
			result.VerifiedAlgorithms = append(result.VerifiedAlgorithms, algorithm)
		}
	}
	return result
}

func hasAlgorithm(keys []Key, algorithm string) bool {
	for _, key := range keys {
		if key.Algorithm == algorithm {
			return true
		}
	}
	return false
}

// verifiesUnderOne reports whether signature verifies over signed under one
// of keys of algorithm.
func verifiesUnderOne(keys []Key, algorithm string, signed, signature []byte) bool {
	for _, key := range keys {
		if key.Algorithm != algorithm {
			continue
		}
		switch algorithm {
		case AlgorithmEd25519:
			if len(key.Public) == ed25519.PublicKeySize && len(signature) == ed25519.SignatureSize &&
				ed25519.Verify(ed25519.PublicKey(key.Public), signed, signature) {
				return true
			}
		case AlgorithmMLDSA65:
			if len(key.Public) == pqc.MLDSA65PublicKeySize &&
				pqc.VerifyMLDSA(pqc.AlgorithmMLDSA65, key.Public, signed, signature) == nil {
				return true
			}
		}
	}
	return false
}

type signature struct {
	keyID     string
	algorithm string
	value     string
}

type signatureProblem struct {
	reason Reason
	detail string
}

// readSignatures reads the signatures member: an array of one to
// MaxSignatures objects with a string algorithm, a string value and, when
// present, a string keyId.
func readSignatures(raw any) ([]signature, *signatureProblem) {
	if raw == nil {
		return nil, &signatureProblem{ReasonSignatureInvalid, "the credential carries no signature"}
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, &signatureProblem{ReasonMalformed, "signatures is not an array"}
	}
	if len(items) == 0 {
		return nil, &signatureProblem{ReasonSignatureInvalid, "the credential carries no signature"}
	}
	if len(items) > MaxSignatures {
		return nil, &signatureProblem{ReasonMalformed, fmt.Sprintf("signatures holds more than %d signatures", MaxSignatures)}
	}
	signatures := make([]signature, 0, len(items))
	for i, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, &signatureProblem{ReasonMalformed, fmt.Sprintf("signature %d is not an object", i)}
		}
		var sig signature
		if sig.algorithm, ok = obj["algorithm"].(string); !ok {
			return nil, &signatureProblem{ReasonMalformed, fmt.Sprintf("signature %d has no string algorithm", i)}
		}
		if sig.value, ok = obj["value"].(string); !ok {
			return nil, &signatureProblem{ReasonMalformed, fmt.Sprintf("signature %d has no string value", i)}
		}
		if keyID, present := obj["keyId"]; present && keyID != nil {
			if sig.keyID, ok = keyID.(string); !ok {
				return nil, &signatureProblem{ReasonMalformed, fmt.Sprintf("signature %d has a keyId that is not a string", i)}
			}
		}
		signatures = append(signatures, sig)
	}
	return signatures, nil
}
