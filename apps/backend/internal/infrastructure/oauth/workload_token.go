package oauth

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ErrWorkloadTokenRefused is wrapped by every refusal of a workload token.
var ErrWorkloadTokenRefused = errors.New("workload token refused")

// The reason codes a refusal of a workload token carries. None of them holds
// the token or the value of a claim.
const (
	// WorkloadTokenReasonInvalid: the text is not a signed token of three
	// parts, or a claim it needs is absent or of another type.
	WorkloadTokenReasonInvalid = "token_invalid"
	// WorkloadTokenReasonSignature: the token is not signed with one of
	// idTokenAlgorithms by a key of the key set.
	WorkloadTokenReasonSignature = "signature"
	// WorkloadTokenReasonIssuer: the token names another issuer.
	WorkloadTokenReasonIssuer = "issuer"
	// WorkloadTokenReasonAudience: the audience is not among the token's.
	WorkloadTokenReasonAudience = "audience"
	// WorkloadTokenReasonExpired: the token's exp has passed.
	WorkloadTokenReasonExpired = "expired"
	// WorkloadTokenReasonNotYetValid: the token's iat or nbf is ahead of the
	// clock beyond the leeway.
	WorkloadTokenReasonNotYetValid = "not_yet_valid"
)

// WorkloadTokenError is the error of a refused workload token. Its text is
// the reason code and nothing of the token.
type WorkloadTokenError struct {
	Reason string
}

func (e *WorkloadTokenError) Error() string {
	return ErrWorkloadTokenRefused.Error() + ": " + e.Reason
}

// Unwrap makes errors.Is(err, ErrWorkloadTokenRefused) true.
func (e *WorkloadTokenError) Unwrap() error { return ErrWorkloadTokenRefused }

func workloadTokenRefused(reason string) error {
	return &WorkloadTokenError{Reason: reason}
}

// WorkloadTokenReason returns the reason code of a refusal, or the empty
// string for an error that is not one.
func WorkloadTokenReason(err error) string {
	var refused *WorkloadTokenError
	if errors.As(err, &refused) {
		return refused.Reason
	}
	return ""
}

// WorkloadTokenClaims are the claims of a verified workload token.
type WorkloadTokenClaims struct {
	Issuer    string
	Subject   string
	ExpiresAt time.Time
	// claims holds every claim of the token as it was decoded.
	claims jwt.MapClaims
}

// StringClaim returns the claim of that name when the token carries it as a
// JSON string. A claim that is absent or of another type is not a match for
// anything, so ok is false.
func (c *WorkloadTokenClaims) StringClaim(name string) (value string, ok bool) {
	value, ok = c.claims[name].(string)
	return value, ok
}

// VerifyWorkloadToken verifies a token a platform signed for a workload,
// against a key set it is given: it sends no request. The token must be
// signed with one of idTokenAlgorithms by a key of keySet (a JWK Set, RFC
// 7517; an RSA key of at least minRSAKeyBits); name issuer exactly; hold
// audience in its aud, a string or a list; carry an exp that has not passed;
// and carry no iat or nbf ahead of now. The three times are compared with
// idTokenLeeway. Any other token is refused with a *WorkloadTokenError, which
// wraps ErrWorkloadTokenRefused and carries a reason code, never the token or
// the value of a claim.
//
// The signature algorithms are named in one place, idTokenAlgorithms. To
// accept another, add it there and teach jsonWebKey.publicKey its key type;
// to stop accepting one, remove it there. HMAC algorithms and "none" are not
// among them, so a token keyed with a public key or left unsigned is refused
// before a key is looked up.
func VerifyWorkloadToken(raw string, keySet []byte, issuer, audience string, now time.Time) (*WorkloadTokenClaims, error) {
	var keys jsonWebKeySet
	keySetErr := json.Unmarshal(keySet, &keys)

	// The claims are checked below, one by one, so each refusal has its own
	// reason; the parser checks the algorithm and the signature only.
	parser := jwt.NewParser(
		jwt.WithValidMethods(idTokenAlgorithms),
		jwt.WithoutClaimsValidation(),
	)
	claims := jwt.MapClaims{}
	_, err := parser.ParseWithClaims(raw, claims, func(token *jwt.Token) (interface{}, error) {
		if keySetErr != nil {
			return nil, errors.New("the key set is not a JWK Set")
		}
		return keys.verificationKey(token)
	})
	if err != nil {
		if errors.Is(err, jwt.ErrTokenMalformed) {
			return nil, workloadTokenRefused(WorkloadTokenReasonInvalid)
		}
		return nil, workloadTokenRefused(WorkloadTokenReasonSignature)
	}

	tokenIssuer, err := claims.GetIssuer()
	if err != nil {
		return nil, workloadTokenRefused(WorkloadTokenReasonInvalid)
	}
	if issuer == "" || tokenIssuer != issuer {
		return nil, workloadTokenRefused(WorkloadTokenReasonIssuer)
	}

	audiences, err := claims.GetAudience()
	if err != nil {
		return nil, workloadTokenRefused(WorkloadTokenReasonAudience)
	}
	held := false
	for _, a := range audiences {
		if audience != "" && a == audience {
			held = true
		}
	}
	if !held {
		return nil, workloadTokenRefused(WorkloadTokenReasonAudience)
	}

	expiresAt, err := claims.GetExpirationTime()
	if err != nil || expiresAt == nil {
		return nil, workloadTokenRefused(WorkloadTokenReasonInvalid)
	}
	if !now.Before(expiresAt.Add(idTokenLeeway)) {
		return nil, workloadTokenRefused(WorkloadTokenReasonExpired)
	}

	issuedAt, err := claims.GetIssuedAt()
	if err != nil {
		return nil, workloadTokenRefused(WorkloadTokenReasonInvalid)
	}
	notBefore, err := claims.GetNotBefore()
	if err != nil {
		return nil, workloadTokenRefused(WorkloadTokenReasonInvalid)
	}
	for _, from := range []*jwt.NumericDate{issuedAt, notBefore} {
		if from != nil && from.After(now.Add(idTokenLeeway)) {
			return nil, workloadTokenRefused(WorkloadTokenReasonNotYetValid)
		}
	}

	subject, err := claims.GetSubject()
	if err != nil {
		return nil, workloadTokenRefused(WorkloadTokenReasonInvalid)
	}
	return &WorkloadTokenClaims{
		Issuer:    tokenIssuer,
		Subject:   subject,
		ExpiresAt: expiresAt.Time,
		claims:    claims,
	}, nil
}

// WorkloadTokenIssuer reads the iss of a token without verifying anything.
// The answer is not trusted: it only says which stored rules to try, and
// VerifyWorkloadToken then holds the token to the rule's issuer and keys. A
// text that is not a token of three parts with a string iss is refused with
// WorkloadTokenReasonInvalid.
func WorkloadTokenIssuer(raw string) (string, error) {
	claims, err := workloadTokenUnverifiedClaims(raw)
	if err != nil {
		return "", err
	}
	issuer, err := claims.GetIssuer()
	if err != nil || issuer == "" {
		return "", workloadTokenRefused(WorkloadTokenReasonInvalid)
	}
	return issuer, nil
}

// WorkloadTokenSubject reads the sub of a token without verifying anything,
// for the record of a refusal only. It returns the empty string for a text
// that is not a token or carries no string sub.
func WorkloadTokenSubject(raw string) string {
	claims, err := workloadTokenUnverifiedClaims(raw)
	if err != nil {
		return ""
	}
	subject, err := claims.GetSubject()
	if err != nil {
		return ""
	}
	return subject
}

func workloadTokenUnverifiedClaims(raw string) (jwt.MapClaims, error) {
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(raw, claims); err != nil {
		return nil, workloadTokenRefused(WorkloadTokenReasonInvalid)
	}
	return claims, nil
}
