package oauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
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
			"jti":    "token-id-71c2",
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

	t.Run("a jti is not required", func(t *testing.T) {
		seen := map[[sha256.Size]byte]string{}
		for name, edit := range map[string]func(jwt.MapClaims){
			"a jti":         nil,
			"no jti":        func(c jwt.MapClaims) { delete(c, "jti") },
			"an empty jti":  func(c jwt.MapClaims) { c["jti"] = "" },
			"a number":      func(c jwt.MapClaims) { c["jti"] = 7 },
			"no jti, later": func(c jwt.MapClaims) { delete(c, "jti"); c["iat"] = now.Unix() },
		} {
			token := rs256(edit)
			claims, err := VerifyWorkloadToken(token, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now)
			if err != nil {
				t.Errorf("%s: refused with reason %q", name, WorkloadTokenReason(err))
				continue
			}
			if claims.SignedTextHash != sha256.Sum256([]byte(token[:strings.LastIndex(token, ".")])) {
				t.Errorf("%s: the hash is not of the token's first two parts and the dot between them", name)
			}
			if other, ok := seen[claims.SignedTextHash]; ok {
				t.Errorf("two tokens, %q and %q, have one hash", name, other)
			}
			seen[claims.SignedTextHash] = name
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

// workloadTokenTestSpellings returns other texts of the same signed token:
// the signature part spelt another way, for the same signature bytes. A
// 2048-bit RSA signature is 256 bytes, 342 characters of base64url whose last
// character carries four bits that are no part of the signature.
func workloadTokenTestSpellings(t *testing.T, token string) map[string]string {
	t.Helper()
	cut := strings.LastIndex(token, ".") + 1
	head, signature := token[:cut], token[cut:]
	raw, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || len(raw) != 256 {
		t.Fatal("the test token's signature is not 256 bytes of base64url")
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	last := strings.IndexByte(alphabet, signature[len(signature)-1])
	if last < 0 || last%16 != 0 {
		t.Fatal("the test token's signature does not end as the encoder writes it")
	}
	return map[string]string{
		"stray bits in the last character": head + signature[:len(signature)-1] + string(alphabet[last+1]),
		"padding":                          token + "==",
		"a line break inside":              head + signature[:100] + "\n" + signature[100:],
	}
}

// The open question, settled with the library version in go.mod: can one
// signed token pass in a second text? It can. The parser as it was built
// before (the algorithms and no claims validation, no strict decoding) takes
// a signature whose last character carries stray bits, and one with a line
// break inside; it refuses padding. Strict decoding refuses the stray bits
// and still takes the line break, because the decoder skips line breaks in
// every mode. So VerifyWorkloadToken, which now decodes strictly, refuses two
// of the three, and for the third it answers the same hash of the signed text
// as for the first: that hash, and not one of the whole text, is what a
// single use is keyed on.
func TestWorkloadTokenSecondText(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generating the test key failed")
	}
	keySet := workloadTokenTestKeySet(t, &key.PublicKey)
	now := time.Now().UTC().Truncate(time.Second)
	token := workloadTokenTestSign(t, jwt.SigningMethodRS256, key, jwt.MapClaims{
		"iss": workloadTokenTestIssuer, "aud": workloadTokenTestAudience, "sub": "job:pipeline-41:run-7",
		"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": "token-id-71c2",
	})
	first, err := VerifyWorkloadToken(token, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now)
	if err != nil {
		t.Fatalf("the token as signed is refused with reason %q", WorkloadTokenReason(err))
	}

	var keys jsonWebKeySet
	if err := json.Unmarshal(keySet, &keys); err != nil {
		t.Fatal("decoding the test key set failed")
	}
	parses := func(text string, options ...jwt.ParserOption) bool {
		options = append([]jwt.ParserOption{jwt.WithValidMethods(idTokenAlgorithms), jwt.WithoutClaimsValidation()}, options...)
		_, err := jwt.NewParser(options...).ParseWithClaims(text, jwt.MapClaims{}, func(token *jwt.Token) (interface{}, error) {
			return keys.verificationKey(token)
		})
		return err == nil
	}

	cases := []struct {
		spelling string
		// before is what the parser without strict decoding answers, strict
		// what the parser with it answers, and now what VerifyWorkloadToken
		// answers.
		before, strict, now bool
	}{
		{"stray bits in the last character", true, false, false},
		{"padding", false, false, false},
		{"a line break inside", true, true, true},
	}
	texts := workloadTokenTestSpellings(t, token)
	for _, c := range cases {
		t.Run(c.spelling, func(t *testing.T) {
			text := texts[c.spelling]
			if text == token {
				t.Fatal("the second text is the first")
			}
			if got := parses(text); got != c.before {
				t.Errorf("the parser without strict decoding: accepted %v, recorded %v", got, c.before)
			}
			if got := parses(text, jwt.WithStrictDecoding()); got != c.strict {
				t.Errorf("the parser with strict decoding: accepted %v, recorded %v", got, c.strict)
			}
			claims, err := VerifyWorkloadToken(text, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now)
			if (err == nil) != c.now {
				t.Fatalf("VerifyWorkloadToken: accepted %v, want %v", err == nil, c.now)
			}
			if err != nil {
				if got := WorkloadTokenReason(err); got != WorkloadTokenReasonInvalid {
					t.Errorf("refused with %q, want %q", got, WorkloadTokenReasonInvalid)
				}
				return
			}
			if claims.SignedTextHash != first.SignedTextHash {
				t.Error("a second text of the token answers another hash of the signed text than the first")
			}
		})
	}
}

// workloadTokenTestSpelling is one change of the text of a signed token.
type workloadTokenTestSpelling struct {
	// change says what was changed, and part in which of the three parts: 0,
	// 1 or 2.
	change string
	part   int
	text   string
}

// workloadTokenTestEverySpelling returns the texts made from token by one
// change: at every place of every part one of the characters a lenient
// decoder may skip or trim, in place of the last character of every part
// each other character of the alphabet, and padding after every part. It
// adds some line breaks at once in the third part.
func workloadTokenTestEverySpelling(t *testing.T, token string) []workloadTokenTestSpelling {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("the test token is not three parts")
	}
	var spellings []workloadTokenTestSpelling
	add := func(change string, part int, text string) {
		changed := append([]string(nil), parts...)
		changed[part] = text
		spellings = append(spellings, workloadTokenTestSpelling{change, part, strings.Join(changed, ".")})
	}
	inserted := []struct{ name, text string }{
		{"a line feed", "\n"}, {"a carriage return", "\r"}, {"a carriage return and a line feed", "\r\n"},
		{"a space", " "}, {"a tab", "\t"}, {"a zero byte", "\x00"}, {"an equals sign", "="},
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_+/"
	for i, part := range parts {
		for _, insert := range inserted {
			for at := 0; at <= len(part); at++ {
				add(insert.name, i, part[:at]+insert.text+part[at:])
			}
		}
		for _, c := range alphabet {
			if last := part[:len(part)-1] + string(c); last != part {
				add("another last character", i, last)
			}
		}
		for _, padding := range []string{"=", "==", "==="} {
			add("padding", i, part+padding)
		}
	}
	third := parts[2]
	add("line breaks at once", 2, "\n"+third[:10]+"\r\n"+third[10:20]+"\n\n"+third[20:]+"\r")
	return spellings
}

// The text a signature covers is one text for one token, with the library
// version in go.mod. Of all the texts one change makes of a signed token,
// VerifyWorkloadToken accepts only those with line feeds and carriage returns
// inside the third part. A change in the first or the second part is
// refused, also one that decodes to the same bytes: the signature is made
// over the text of the two parts and not over what they decode to. So every
// accepted text has the same first two parts.
func TestWorkloadTokenEveryAcceptedTextHasTheSameSignedText(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generating the test key failed")
	}
	keySet := workloadTokenTestKeySet(t, &rsaKey.PublicKey)
	now := time.Now().UTC().Truncate(time.Second)
	token := workloadTokenTestSign(t, jwt.SigningMethodRS256, rsaKey, jwt.MapClaims{
		"iss": workloadTokenTestIssuer, "aud": workloadTokenTestAudience, "sub": "job:pipeline-41:run-7",
		"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": "token-id-71c2",
	})
	signedText := token[:strings.LastIndex(token, ".")]
	verify := func(text string) error {
		claims, err := VerifyWorkloadToken(text, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now)
		if err == nil && claims.SignedTextHash != sha256.Sum256([]byte(signedText)) {
			t.Error("an accepted text answers another hash than that of the signed text")
		}
		return err
	}
	if err := verify(token); err != nil {
		t.Fatalf("the token as signed is refused with reason %q", WorkloadTokenReason(err))
	}

	accepted, sameBytes := map[string]int{}, 0
	for _, spelling := range workloadTokenTestEverySpelling(t, token) {
		err := verify(spelling.text)
		if err == nil {
			accepted[spelling.change]++
			if spelling.text[:strings.LastIndex(spelling.text, ".")] != signedText {
				t.Errorf("accepted with %s in part %d: the first two parts are not the signed ones", spelling.change, spelling.part+1)
			}
			if spelling.part != 2 {
				t.Errorf("accepted with %s in part %d", spelling.change, spelling.part+1)
			}
			continue
		}
		// A text that still parses, so that both parts decode, and is refused
		// for its signature: the change of spelling alone breaks it.
		if spelling.part < 2 {
			if _, _, parseErr := jwt.NewParser(jwt.WithStrictDecoding()).ParseUnverified(spelling.text, jwt.MapClaims{}); parseErr == nil {
				if strings.NewReplacer("\r", "", "\n", "").Replace(spelling.text) == token {
					sameBytes++
				}
				if got := WorkloadTokenReason(err); got != WorkloadTokenReasonSignature {
					t.Errorf("%s in part %d: refused with %q, want %q", spelling.change, spelling.part+1, got, WorkloadTokenReasonSignature)
				}
			}
		}
	}
	if sameBytes == 0 {
		t.Error("no change in the first two parts decoded to the same bytes, so the signature check was not what refused it")
	}
	places := len(token) - len(signedText)
	want := map[string]int{
		"a line feed": places, "a carriage return": places, "a carriage return and a line feed": places,
		"line breaks at once": 1,
	}
	if !reflect.DeepEqual(accepted, want) {
		t.Errorf("accepted spellings, by change: %v, want %v", accepted, want)
	}
	t.Logf("accepted spellings, by change: %v; refused for the signature though parts 1 and 2 decode to the same bytes: %d", accepted, sameBytes)
}

// An ECDSA signature has a second value that verifies over the same text:
// with r and s, also r and the order of the curve less s. That is another
// third part for the same first two, so it is the same token as well.
func TestWorkloadTokenSecondSignatureValueHasTheSameSignedText(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal("generating the test key failed")
	}
	point, err := key.PublicKey.Bytes()
	if err != nil || len(point) != 65 {
		t.Fatal("encoding the test key failed")
	}
	keySet, err := json.Marshal(map[string]interface{}{"keys": []map[string]string{{
		"kty": "EC", "crv": "P-256", "kid": workloadTokenTestKeyID, "use": "sig",
		"x": base64.RawURLEncoding.EncodeToString(point[1:33]),
		"y": base64.RawURLEncoding.EncodeToString(point[33:]),
	}}})
	if err != nil {
		t.Fatal("encoding the test key set failed")
	}
	now := time.Now().UTC().Truncate(time.Second)
	token := workloadTokenTestSign(t, jwt.SigningMethodES256, key, jwt.MapClaims{
		"iss": workloadTokenTestIssuer, "aud": workloadTokenTestAudience, "sub": "job:pipeline-41:run-7",
		"exp": now.Add(5 * time.Minute).Unix(), "jti": "token-id-71c2",
	})
	cut := strings.LastIndex(token, ".") + 1
	signature, err := base64.RawURLEncoding.DecodeString(token[cut:])
	if err != nil || len(signature) != 64 {
		t.Fatal("the test token's signature is not 64 bytes of base64url")
	}
	other := new(big.Int).Sub(elliptic.P256().Params().N, new(big.Int).SetBytes(signature[32:]))
	other.FillBytes(signature[32:])
	second := token[:cut] + base64.RawURLEncoding.EncodeToString(signature)
	if second == token {
		t.Fatal("the second text is the first")
	}
	for name, text := range map[string]string{"as signed": token, "the second value": second} {
		claims, err := VerifyWorkloadToken(text, keySet, workloadTokenTestIssuer, workloadTokenTestAudience, now)
		if err != nil {
			t.Errorf("%s: refused with reason %q", name, WorkloadTokenReason(err))
		} else if claims.SignedTextHash != sha256.Sum256([]byte(token[:cut-1])) {
			t.Errorf("%s: the hash is not of the token's first two parts and the dot between them", name)
		}
	}
}
