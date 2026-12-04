package oauth

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	workloadTokenTestIssuer   = "https://tokens.example.test"
	workloadTokenTestAudience = "https://aim.example.test"
	workloadTokenTestKeyID    = "wl-key-1"
)

func workloadTokenTestKeySet(t *testing.T, key *rsa.PublicKey) []byte {
	t.Helper()
	set, err := json.Marshal(map[string]interface{}{"keys": []map[string]string{{
		"kty": "RSA", "kid": workloadTokenTestKeyID, "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
	if err != nil {
		t.Fatal("encoding the test key set failed")
	}
	return set
}

func workloadTokenTestSign(t *testing.T, method jwt.SigningMethod, key interface{}, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	token.Header["kid"] = workloadTokenTestKeyID
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal("signing a test token failed")
	}
	return signed
}

// VerifyWorkloadToken accepts a token signed by a key of the key set it is
// given, and refuses every other with the reason code of the check that
// failed. No refusal's text holds the token or the value of a claim.
func TestWorkloadTokenVerification(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generating the test key failed")
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generating the test key failed")
	}
	keySet := workloadTokenTestKeySet(t, &key.PublicKey)
	now := time.Now().UTC().Truncate(time.Second)
	good := func(edit func(jwt.MapClaims)) jwt.MapClaims {
		claims := jwt.MapClaims{
			"iss":    workloadTokenTestIssuer,
			"aud":    workloadTokenTestAudience,
			"sub":    "job:pipeline-41:run-7",
			"iat":    now.Add(-time.Minute).Unix(),
			"exp":    now.Add(5 * time.Minute).Unix(),
			"org_id": "tenant-value-4e2",
			"count":  3,
		}
		if edit != nil {
			edit(claims)
		}
		return claims
	}
	rs256 := func(edit func(jwt.MapClaims)) string {
		return workloadTokenTestSign(t, jwt.SigningMethodRS256, key, good(edit))
	}

	t.Run("a good token gives its claims", func(t *testing.T) {
		claims, err := VerifyWorkloadToken(rs256(nil), keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now)
		if err != nil {
			t.Fatalf("refused with reason %q", WorkloadTokenReason(err))
		}
		if claims.Issuer != workloadTokenTestIssuer || claims.Subject != "job:pipeline-41:run-7" {
			t.Error("the issuer or the subject is not the token's")
		}
		if !claims.ExpiresAt.Equal(now.Add(5 * time.Minute)) {
			t.Error("the expiry is not the token's exp")
		}
		if value, ok := claims.StringClaim("org_id"); !ok || value != "tenant-value-4e2" {
			t.Error("a string claim is not read")
		}
		if _, ok := claims.StringClaim("count"); ok {
			t.Error("a number is read as a string claim")
		}
		if _, ok := claims.StringClaim("absent"); ok {
			t.Error("an absent claim is read")
		}
	})

	t.Run("an audience list that holds ours passes, and the leeway holds", func(t *testing.T) {
		list := rs256(func(c jwt.MapClaims) { c["aud"] = []string{"https://other.example.test", workloadTokenTestAudience} })
		if _, err := VerifyWorkloadToken(list, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now); err != nil {
			t.Errorf("refused with reason %q", WorkloadTokenReason(err))
		}
		justPassed := rs256(func(c jwt.MapClaims) { c["exp"] = now.Add(-idTokenLeeway + time.Second).Unix() })
		if _, err := VerifyWorkloadToken(justPassed, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now); err != nil {
			t.Errorf("an exp inside the leeway is refused with reason %q", WorkloadTokenReason(err))
		}
		justAhead := rs256(func(c jwt.MapClaims) { c["nbf"] = now.Add(idTokenLeeway - time.Second).Unix() })
		if _, err := VerifyWorkloadToken(justAhead, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now); err != nil {
			t.Errorf("an nbf inside the leeway is refused with reason %q", WorkloadTokenReason(err))
		}
	})

	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, good(nil)).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal("making an unsigned test token failed")
	}
	goodToken := rs256(nil)
	refusals := []struct {
		name   string
		token  string
		keySet []byte
		reason string
	}{
		{"signed by a key the set does not hold", workloadTokenTestSign(t, jwt.SigningMethodRS256, otherKey, good(nil)), keySet, WorkloadTokenReasonSignature},
		{"alg none", unsigned, keySet, WorkloadTokenReasonSignature},
		{"HS256 keyed with the public modulus", workloadTokenTestSign(t, jwt.SigningMethodHS256, key.PublicKey.N.Bytes(), good(nil)), keySet, WorkloadTokenReasonSignature},
		{"a key set that is not JSON", goodToken, []byte("not a key set"), WorkloadTokenReasonSignature},
		{"an empty key set", goodToken, []byte(`{"keys":[]}`), WorkloadTokenReasonSignature},
		{"not a token", "not-a-token", keySet, WorkloadTokenReasonInvalid},
		{"another issuer", rs256(func(c jwt.MapClaims) { c["iss"] = "https://elsewhere.example.test" }), keySet, WorkloadTokenReasonIssuer},
		{"another audience", rs256(func(c jwt.MapClaims) { c["aud"] = "https://other.example.test" }), keySet, WorkloadTokenReasonAudience},
		{"an audience list without ours", rs256(func(c jwt.MapClaims) { c["aud"] = []string{"https://other.example.test"} }), keySet, WorkloadTokenReasonAudience},
		{"no audience", rs256(func(c jwt.MapClaims) { delete(c, "aud") }), keySet, WorkloadTokenReasonAudience},
		{"an audience that is a number", rs256(func(c jwt.MapClaims) { c["aud"] = 7 }), keySet, WorkloadTokenReasonAudience},
		{"expired", rs256(func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Minute).Unix() }), keySet, WorkloadTokenReasonExpired},
		{"no exp", rs256(func(c jwt.MapClaims) { delete(c, "exp") }), keySet, WorkloadTokenReasonInvalid},
		{"an exp that is a string", rs256(func(c jwt.MapClaims) { c["exp"] = "tomorrow" }), keySet, WorkloadTokenReasonInvalid},
		{"nbf ahead", rs256(func(c jwt.MapClaims) { c["nbf"] = now.Add(5 * time.Minute).Unix() }), keySet, WorkloadTokenReasonNotYetValid},
		{"iat ahead", rs256(func(c jwt.MapClaims) { c["iat"] = now.Add(5 * time.Minute).Unix() }), keySet, WorkloadTokenReasonNotYetValid},
		{"an iat that is a string", rs256(func(c jwt.MapClaims) { c["iat"] = "now" }), keySet, WorkloadTokenReasonInvalid},
		{"an nbf that is a string", rs256(func(c jwt.MapClaims) { c["nbf"] = "now" }), keySet, WorkloadTokenReasonInvalid},
		{"a sub that is a number", rs256(func(c jwt.MapClaims) { c["sub"] = 7 }), keySet, WorkloadTokenReasonInvalid},
		{"an iss that is a number", rs256(func(c jwt.MapClaims) { c["iss"] = 7 }), keySet, WorkloadTokenReasonInvalid},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			claims, err := VerifyWorkloadToken(refusal.token, refusal.keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now)
			if claims != nil || err == nil {
				t.Fatalf("accepted; it must be refused with %q", refusal.reason)
			}
			if !errors.Is(err, ErrWorkloadTokenRefused) {
				t.Error("the error does not wrap ErrWorkloadTokenRefused")
			}
			if got := WorkloadTokenReason(err); got != refusal.reason {
				t.Errorf("reason %q, want %q", got, refusal.reason)
			}
			if err.Error() != "workload token refused: "+refusal.reason {
				t.Errorf("the error text is not the reason code alone (%d bytes)", len(err.Error()))
			}
			for _, part := range strings.Split(refusal.token, ".") {
				if len(part) > 8 && strings.Contains(err.Error(), part) {
					t.Errorf("the error text holds a part of the token (%d bytes)", len(part))
				}
			}
		})
	}

	t.Run("no issuer or audience to hold the token to", func(t *testing.T) {
		empty := rs256(func(c jwt.MapClaims) { c["iss"] = ""; c["aud"] = "" })
		if _, err := VerifyWorkloadToken(empty, keySet, "", workloadTokenTestAudience, now); WorkloadTokenReason(err) != WorkloadTokenReasonIssuer {
			t.Errorf("an empty issuer: reason %q", WorkloadTokenReason(err))
		}
		emptyAudience := rs256(func(c jwt.MapClaims) { c["aud"] = "" })
		if _, err := VerifyWorkloadToken(emptyAudience, keySet, workloadTokenTestIssuer, "", now); WorkloadTokenReason(err) != WorkloadTokenReasonAudience {
			t.Errorf("an empty audience: reason %q", WorkloadTokenReason(err))
		}
	})
}

// WorkloadTokenIssuer and WorkloadTokenSubject read a token nobody verified.
func TestWorkloadTokenIssuerIsReadWithoutTrust(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generating the test key failed")
	}
	token := workloadTokenTestSign(t, jwt.SigningMethodRS256, key, jwt.MapClaims{"iss": workloadTokenTestIssuer, "sub": "job:1"})
	issuer, err := WorkloadTokenIssuer(token)
	if err != nil || issuer != workloadTokenTestIssuer {
		t.Errorf("the issuer of a token is not read: reason %q", WorkloadTokenReason(err))
	}
	if WorkloadTokenSubject(token) != "job:1" {
		t.Error("the subject of a token is not read")
	}

	noIssuer := workloadTokenTestSign(t, jwt.SigningMethodRS256, key, jwt.MapClaims{"sub": 7})
	for name, raw := range map[string]string{"no token": "not-a-token", "no iss": noIssuer, "empty": ""} {
		if _, err := WorkloadTokenIssuer(raw); !errors.Is(err, ErrWorkloadTokenRefused) || WorkloadTokenReason(err) != WorkloadTokenReasonInvalid {
			t.Errorf("%s: reason %q, want %q", name, WorkloadTokenReason(err), WorkloadTokenReasonInvalid)
		}
		if WorkloadTokenSubject(raw) != "" {
			t.Errorf("%s: a subject is read", name)
		}
	}
	if WorkloadTokenReason(errors.New("another error")) != "" {
		t.Error("an error that is no refusal has a reason")
	}
}
