package atc

import (
	"testing"
	"time"

	"github.com/google/uuid"

	atcdomain "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/atc"
)

// newCacheExpiryVerifier returns a verifier whose clock the test sets, the
// clock, set to the current whole second, and an ATC with the given lifetime
// issued at that second.
func newCacheExpiryVerifier(t *testing.T, source atcdomain.RevocationSource, lifetime time.Duration) (*RealATCVerifier, *time.Time, string) {
	t.Helper()
	pub, priv := testIssuerKey()
	issuerURI := "https://aim.test.opena2a.org"
	verifier := NewRealATCVerifier([]atcdomain.TrustedIssuer{{URI: issuerURI, PublicKey: []byte(pub)}}, source)
	token := issueTestATC(t, priv, uuid.New(), issuerURI, []string{"secrets:resolve"}, lifetime)

	clock := time.Now()
	verifier.now = func() time.Time { return clock }
	claims, err := verifier.Verify(token)
	if err != nil {
		t.Fatalf("first Verify failed: %v", err)
	}
	clock = claims.IssuedAt
	verifier.cache.Clear()
	return verifier, &clock, token
}

func mustVerify(t *testing.T, verifier *RealATCVerifier, token string) *atcdomain.ATCClaims {
	t.Helper()
	claims, err := verifier.Verify(token)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	return claims
}

func requireRefused(t *testing.T, verifier *RealATCVerifier, token, code string) {
	t.Helper()
	claims, err := verifier.Verify(token)
	if claims != nil {
		t.Fatalf("the ATC was accepted, want %s", code)
	}
	requireATCErrorCode(t, err, code)
}

// An ATC with a 60 second lifetime, verified once, is refused as expired by
// the same verifier 120 seconds later.
func TestVerify_ACachedATCIsRefusedAfterItsSignedExpiry(t *testing.T) {
	verifier, clock, token := newCacheExpiryVerifier(t, notRevoked(), 60*time.Second)
	mustVerify(t, verifier, token)

	*clock = clock.Add(120 * time.Second)
	requireRefused(t, verifier, token, atcdomain.ErrCodeExpired)
}

// A cached ATC is accepted up to its signed expiry plus the clock skew, that
// moment included, and refused after it, as an ATC that is not cached is.
func TestVerify_ACachedATCHasTheClockSkewOfAnUncachedOne(t *testing.T) {
	verifier, clock, token := newCacheExpiryVerifier(t, notRevoked(), 60*time.Second)
	lastValid := clock.Add(60*time.Second + atcdomain.MaxClockSkew)

	for _, cached := range []bool{true, false} {
		for _, tc := range []struct {
			at       time.Time
			accepted bool
		}{
			{lastValid.Add(-time.Nanosecond), true},
			{lastValid, true},
			{lastValid.Add(time.Nanosecond), false},
		} {
			verifier.cache.Clear()
			if cached {
				*clock = lastValid.Add(-60 * time.Second)
				mustVerify(t, verifier, token)
			}
			*clock = tc.at
			if tc.accepted {
				mustVerify(t, verifier, token)
			} else {
				requireRefused(t, verifier, token, atcdomain.ErrCodeExpired)
			}
		}
	}
}

// An entry lapses at the earlier of the cache lifetime and the signed expiry
// plus the clock skew.
func TestVerify_ACacheEntryLapsesNoLaterThanTheSignedExpiry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lifetime time.Duration
		want     time.Duration
	}{
		{"the signed expiry is earlier", 60 * time.Second, 60*time.Second + atcdomain.MaxClockSkew},
		{"the cache lifetime is earlier", 30 * time.Minute, 5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifier, clock, token := newCacheExpiryVerifier(t, notRevoked(), tc.lifetime)
			mustVerify(t, verifier, token)

			entry, ok := verifier.cache.Load(token)
			if !ok {
				t.Fatal("the verified ATC was not cached")
			}
			if got := entry.(*realCacheEntry).expiresAt.Sub(*clock); got != tc.want {
				t.Fatalf("the entry lapses after %s, want %s", got, tc.want)
			}
		})
	}
}

// A hit checks the signed expiry itself: an entry that outlives it is refused.
func TestVerify_AHitChecksTheSignedExpiryWhateverTheEntrySays(t *testing.T) {
	verifier, clock, token := newCacheExpiryVerifier(t, notRevoked(), 60*time.Second)
	claims := mustVerify(t, verifier, token)
	verifier.cache.Store(token, &realCacheEntry{claims: claims, expiresAt: clock.Add(time.Hour)})

	*clock = clock.Add(120 * time.Second)
	requireRefused(t, verifier, token, atcdomain.ErrCodeExpired)
}

// A hit checks the signed issue time too, so a clock set back to before it is
// answered as it is for an ATC that is not cached.
func TestVerify_ACachedATCIsRefusedBeforeItIsValid(t *testing.T) {
	verifier, clock, token := newCacheExpiryVerifier(t, notRevoked(), 5*time.Minute)
	mustVerify(t, verifier, token)
	issuedAt := *clock

	*clock = issuedAt.Add(-atcdomain.MaxClockSkew)
	mustVerify(t, verifier, token)
	*clock = issuedAt.Add(-atcdomain.MaxClockSkew - time.Nanosecond)
	requireRefused(t, verifier, token, atcdomain.ErrCodeExpired)
}

// An ATC inside its lifetime is served from the cache: the second call returns
// the claims the first one stored.
func TestVerify_AnATCInsideItsLifetimeIsServedFromTheCache(t *testing.T) {
	verifier, clock, token := newCacheExpiryVerifier(t, notRevoked(), 60*time.Second)
	first := mustVerify(t, verifier, token)

	*clock = clock.Add(30 * time.Second)
	if second := mustVerify(t, verifier, token); second != first {
		t.Fatal("the second call verified the ATC again instead of answering from the cache")
	}
}

// A cached ATC inside its lifetime is refused once its agent is revoked.
func TestVerify_ACachedATCOfARevokedAgentIsRefused(t *testing.T) {
	source := notRevoked()
	verifier, clock, token := newCacheExpiryVerifier(t, source, 60*time.Second)
	mustVerify(t, verifier, token)

	source.setRevoked(true)
	*clock = clock.Add(30 * time.Second)
	requireRefused(t, verifier, token, atcdomain.ErrCodeRevoked)
}
