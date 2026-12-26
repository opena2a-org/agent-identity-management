package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A check reads the store with the cache's lock released, and a revocation
// may be written meanwhile. Every writer (Revoke, Retire, the sign-out write
// that keeps the first value, RevokeFamily) counts its revocation and drops
// the cached answer after its store write has returned, and a check that
// sees the count moved caches nothing. So once a revocation has returned,
// this revoker never answers "not revoked" for that token from its cache.

// inFlightStore is a RevocationStore double that counts the reads of every
// key and can hold one read open after it has taken its answer, so a check
// can be in flight while a revocation is written.
type inFlightStore struct {
	mu      sync.Mutex
	keys    map[string]bool
	reads   map[string]int
	holdKey string        // the next read of this key is held
	reading chan struct{} // closed when the held read has taken its answer
	release chan struct{} // the held read answers once this is closed
	readErr error
	setErr  error
}

func newInFlightStore() *inFlightStore {
	return &inFlightStore{keys: map[string]bool{}, reads: map[string]int{}}
}

func (s *inFlightStore) Exists(_ context.Context, key string) (bool, error) {
	s.mu.Lock()
	s.reads[key]++
	answer, err := s.keys[key], s.readErr
	hold := s.holdKey != "" && key == s.holdKey
	if hold {
		s.holdKey = ""
	}
	reading, release := s.reading, s.release
	s.mu.Unlock()
	if hold {
		close(reading)
		<-release
	}
	if err != nil {
		return false, err
	}
	return answer, nil
}

func (s *inFlightStore) Set(_ context.Context, key string, _ interface{}, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setErr != nil {
		return s.setErr
	}
	s.keys[key] = true
	return nil
}

// put writes a key as another server on the same store would.
func (s *inFlightStore) put(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[key] = true
}

func (s *inFlightStore) failWrites(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setErr = err
}

func (s *inFlightStore) failReads(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readErr = err
}

// readCount is how often key has been read.
func (s *inFlightStore) readCount(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads[key]
}

// totalReads is how often any key has been read.
func (s *inFlightStore) totalReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.reads {
		n += c
	}
	return n
}

// readsDuring is how many store reads the call made.
func (s *inFlightStore) readsDuring(call func()) int {
	before := s.totalReads()
	call()
	return s.totalReads() - before
}

// inFlightNXStore is an inFlightStore with set-if-absent.
type inFlightNXStore struct {
	*inFlightStore
}

func (s inFlightNXStore) SetWithNX(_ context.Context, key string, _ interface{}, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setErr != nil {
		return false, s.setErr
	}
	if s.keys[key] {
		return false, nil
	}
	s.keys[key] = true
	return true, nil
}

// checkAcross runs one IsSessionRevoked(jti, family) whose read of heldKey
// takes its answer, waits while write runs to completion, and only then
// answers. It returns what the check answered.
func checkAcross(t *testing.T, r *TokenRevoker, store *inFlightStore, jti, family, heldKey string, write func()) bool {
	t.Helper()
	store.mu.Lock()
	store.holdKey = heldKey
	store.reading = make(chan struct{})
	store.release = make(chan struct{})
	reading, release := store.reading, store.release
	store.mu.Unlock()

	answer := make(chan bool, 1)
	go func() { answer <- r.IsSessionRevoked(context.Background(), jti, family) }()
	select {
	case <-reading:
	case got := <-answer:
		close(release)
		t.Fatalf("the check answered %v without reading %s", got, heldKey)
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatalf("the check never read %s", heldKey)
	}
	write()
	close(release)
	select {
	case got := <-answer:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("the check did not answer")
		return false
	}
}

// requireRefusedFromTheStore asserts the next check of (jti, family) reads
// the store again and answers "revoked", and that the one after it does too:
// nothing "not revoked" was cached for the id.
func requireRefusedFromTheStore(t *testing.T, r *TokenRevoker, store *inFlightStore, jti, family string) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		before := store.readCount(revokedKeyPrefix + jti)
		revoked := r.IsSessionRevoked(ctx, jti, family)
		assert.Equal(t, before+1, store.readCount(revokedKeyPrefix+jti), "check %d after the revocation reads the store", i+1)
		assert.True(t, revoked, "check %d after the revocation is refused", i+1)
	}
}

// F1: a check that read the token id's key before Revoke wrote it, and
// answers after Revoke returned, answers "not revoked" once and caches
// nothing: the next check reads the store again and refuses.
func TestTokenRevoker_ACheckInFlightAcrossARevokeIsNotCached(t *testing.T) {
	store := newInFlightStore()
	r := NewTokenRevoker(store, false)
	frozenAt(r)
	ctx := context.Background()

	revoked := checkAcross(t, r, store, "jti-1", "", revokedKeyPrefix+"jti-1", func() {
		require.NoError(t, r.Revoke(ctx, "jti-1", time.Hour))
	})
	assert.False(t, revoked, "the check began before the revocation and read the key as absent")
	requireRefusedFromTheStore(t, r, store, "jti-1", "")
}

// F2: the same with Retire on a set-if-absent store, when this call retired
// the token and when it lost to a key another server had written.
func TestTokenRevoker_ACheckInFlightAcrossARetireIsNotCached(t *testing.T) {
	ctx := context.Background()

	t.Run("this call retired the token", func(t *testing.T) {
		store := newInFlightStore()
		r := NewTokenRevoker(inFlightNXStore{store}, false)
		frozenAt(r)

		revoked := checkAcross(t, r, store, "jti-1", "", revokedKeyPrefix+"jti-1", func() {
			retired, lost, err := r.Retire(ctx, "jti-1", time.Hour)
			require.NoError(t, err)
			require.True(t, retired)
			require.False(t, lost)
		})
		assert.False(t, revoked)
		requireRefusedFromTheStore(t, r, store, "jti-1", "")
	})

	t.Run("the write lost to another server's key", func(t *testing.T) {
		store := newInFlightStore()
		r := NewTokenRevoker(inFlightNXStore{store}, false)
		frozenAt(r)

		revoked := checkAcross(t, r, store, "jti-1", "", revokedKeyPrefix+"jti-1", func() {
			store.put(revokedKeyPrefix + "jti-1")
			retired, lost, err := r.Retire(ctx, "jti-1", time.Hour)
			require.NoError(t, err)
			require.False(t, retired)
			require.True(t, lost, "another writer's key is in the store")
		})
		assert.False(t, revoked)
		requireRefusedFromTheStore(t, r, store, "jti-1", "")
	})

	t.Run("a store without set-if-absent", func(t *testing.T) {
		store := newInFlightStore()
		r := NewTokenRevoker(store, false)
		frozenAt(r)

		revoked := checkAcross(t, r, store, "jti-1", "", revokedKeyPrefix+"jti-1", func() {
			retired, _, err := r.Retire(ctx, "jti-1", time.Hour)
			require.NoError(t, err)
			require.True(t, retired)
		})
		assert.False(t, revoked)
		requireRefusedFromTheStore(t, r, store, "jti-1", "")
	})
}

// F3: the same with the sign-out write that keeps the first value, reached
// through JWTService.RevokeSessionCheckedFrom, on a set-if-absent store and
// on a plain one. The refresh token carries no family, so that write is the
// only one sign-out makes.
func TestTokenRevoker_ACheckInFlightAcrossASignOutIsNotCached(t *testing.T) {
	ctx := context.Background()
	client := Client{Address: "203.0.113.7", UserAgent: "in-flight-test"}

	for name, withNX := range map[string]bool{"set-if-absent store": true, "plain store": false} {
		t.Run(name, func(t *testing.T) {
			store := newInFlightStore()
			var backing RevocationStore = store
			if withNX {
				backing = inFlightNXStore{store}
			}
			svc := familyTestService(t, "168h")
			r := NewTokenRevoker(backing, false)
			frozenAt(r)
			svc.SetRevoker(r)
			refresh := preChangeRefreshToken(t, uuid.New().String(), uuid.New().String(), time.Hour)
			jti := validated(t, svc, refresh).ID

			revoked := checkAcross(t, r, store, jti, "", revokedKeyPrefix+jti, func() {
				written, err := svc.RevokeSessionCheckedFrom(ctx, refresh, client)
				require.NoError(t, err)
				require.True(t, written)
			})
			assert.False(t, revoked)
			requireRefusedFromTheStore(t, r, store, jti, "")
		})
	}
}

// F4: a check that carries a family, in flight while its single token id is
// revoked, held on either of its two reads.
func TestTokenRevoker_ACheckWithAFamilyInFlightAcrossARevokeIsNotCached(t *testing.T) {
	ctx := context.Background()
	for name, heldKey := range map[string]string{
		"held on the token id read": revokedKeyPrefix + "jti-1",
		"held on the family read":   revokedFamilyKeyPrefix + "fam-1",
	} {
		t.Run(name, func(t *testing.T) {
			store := newInFlightStore()
			r := NewTokenRevoker(store, false)
			frozenAt(r)

			revoked := checkAcross(t, r, store, "jti-1", "fam-1", heldKey, func() {
				require.NoError(t, r.Revoke(ctx, "jti-1", time.Hour))
			})
			assert.False(t, revoked)
			requireRefusedFromTheStore(t, r, store, "jti-1", "fam-1")
		})
	}
}

// F5: RevokeFamily behaves as before: a check with the family, held on its
// token id read or its family read while the family is revoked, caches
// nothing. A check that names no family caches nothing either, although the
// family key is not one it reads.
func TestTokenRevoker_ACheckInFlightAcrossARevokeFamilyIsNotCached(t *testing.T) {
	ctx := context.Background()
	for name, heldKey := range map[string]string{
		"held on the token id read": revokedKeyPrefix + "jti-1",
		"held on the family read":   revokedFamilyKeyPrefix + "fam-1",
	} {
		t.Run(name, func(t *testing.T) {
			store := newInFlightStore()
			r := NewTokenRevoker(store, false)
			frozenAt(r)

			revoked := checkAcross(t, r, store, "jti-1", "fam-1", heldKey, func() {
				require.NoError(t, r.RevokeFamily(ctx, "fam-1", time.Hour))
			})
			if heldKey == revokedFamilyKeyPrefix+"fam-1" {
				assert.False(t, revoked, "the family key was read as absent")
			} else {
				assert.True(t, revoked, "the family key was read after it was written")
			}
			before := store.readCount(revokedFamilyKeyPrefix + "fam-1")
			assert.True(t, r.IsSessionRevoked(ctx, "jti-1", "fam-1"), "the next check reads the family key")
			assert.Equal(t, before+1, store.readCount(revokedFamilyKeyPrefix+"fam-1"))
		})
	}

	t.Run("a check that names no family", func(t *testing.T) {
		store := newInFlightStore()
		r := NewTokenRevoker(store, false)
		frozenAt(r)

		revoked := checkAcross(t, r, store, "jti-1", "", revokedKeyPrefix+"jti-1", func() {
			require.NoError(t, r.RevokeFamily(ctx, "fam-1", time.Hour))
		})
		assert.False(t, revoked)
		assert.Equal(t, 1, store.readsDuring(func() {
			assert.False(t, r.IsSessionRevoked(ctx, "jti-1", ""))
		}), "the next check reads the store once more")
		assert.Zero(t, store.readsDuring(func() {
			assert.False(t, r.IsSessionRevoked(ctx, "jti-1", ""))
		}), "and its answer is cached")
	})
}

// F6: with no revocation in flight a check caches its answer, so the request
// middleware does not read the store on every request: a second check inside
// negCacheTTL reads nothing, and the first one after it reads again.
func TestTokenRevoker_WithNoRevocationInFlightTheAnswerIsCached(t *testing.T) {
	store := newInFlightStore()
	r := NewTokenRevoker(store, false)
	clock := frozenAt(r)
	ctx := context.Background()

	assert.Equal(t, 1, store.readsDuring(func() { assert.False(t, r.IsSessionRevoked(ctx, "jti-1", "")) }))
	assert.Equal(t, 2, store.readsDuring(func() { assert.False(t, r.IsSessionRevoked(ctx, "jti-2", "fam-2")) }))

	*clock = clock.Add(negCacheTTL - time.Second)
	assert.Zero(t, store.readsDuring(func() {
		assert.False(t, r.IsSessionRevoked(ctx, "jti-1", ""))
		assert.False(t, r.IsSessionRevoked(ctx, "jti-2", "fam-2"))
	}), "inside negCacheTTL the store is not read")

	*clock = clock.Add(time.Second)
	assert.Equal(t, 3, store.readsDuring(func() {
		assert.False(t, r.IsSessionRevoked(ctx, "jti-1", ""))
		assert.False(t, r.IsSessionRevoked(ctx, "jti-2", "fam-2"))
	}), "after negCacheTTL the store is read again")
}

// F7: a revocation of token A while a check of token B is in flight. B's
// answer is correct, B's next check reads the store once more and is then
// cached, and A is refused from the moment its revocation returned.
func TestTokenRevoker_ARevocationOfAnotherTokenCostsOneMoreRead(t *testing.T) {
	store := newInFlightStore()
	r := NewTokenRevoker(store, false)
	frozenAt(r)
	ctx := context.Background()

	require.False(t, r.IsSessionRevoked(ctx, "jti-a", ""), "control: A is served, and cached, before its revocation")
	require.Zero(t, store.readsDuring(func() { r.IsSessionRevoked(ctx, "jti-a", "") }))

	revoked := checkAcross(t, r, store, "jti-b", "", revokedKeyPrefix+"jti-b", func() {
		require.NoError(t, r.Revoke(ctx, "jti-a", time.Hour))
	})
	assert.False(t, revoked, "B is not revoked")
	assert.Equal(t, 1, store.readsDuring(func() {
		assert.False(t, r.IsSessionRevoked(ctx, "jti-b", ""))
	}), "B's next check reads the store once more")
	assert.Zero(t, store.readsDuring(func() {
		assert.False(t, r.IsSessionRevoked(ctx, "jti-b", ""))
	}), "and B's answer is cached from then on")

	requireRefusedFromTheStore(t, r, store, "jti-a", "")
}

// F8: a cached answer is dropped when the revocation's store write returns,
// also when the store reported an error; and a check in flight across a
// write the store refused caches nothing, because the write may have landed.
func TestTokenRevoker_ARevocationTheStoreRefusedStillDropsTheCachedAnswer(t *testing.T) {
	ctx := context.Background()
	down := errors.New("store down")

	writers := map[string]func(r *TokenRevoker, svc *JWTService, token string, jti string) error{
		"Revoke": func(r *TokenRevoker, _ *JWTService, _ string, jti string) error {
			return r.Revoke(ctx, jti, time.Hour)
		},
		"Retire": func(r *TokenRevoker, _ *JWTService, _ string, jti string) error {
			_, _, err := r.Retire(ctx, jti, time.Hour)
			return err
		},
		"sign-out": func(_ *TokenRevoker, svc *JWTService, token string, _ string) error {
			_, err := svc.RevokeSessionCheckedFrom(ctx, token, Client{Address: "203.0.113.7"})
			return err
		},
	}
	for name, write := range writers {
		for _, withNX := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, set-if-absent %v", name, withNX), func(t *testing.T) {
				store := newInFlightStore()
				var backing RevocationStore = store
				if withNX {
					backing = inFlightNXStore{store}
				}
				svc := familyTestService(t, "168h")
				r := NewTokenRevoker(backing, false)
				frozenAt(r)
				svc.SetRevoker(r)
				token := preChangeRefreshToken(t, uuid.New().String(), uuid.New().String(), time.Hour)
				jti := validated(t, svc, token).ID

				require.False(t, r.IsSessionRevoked(ctx, jti, ""))
				require.Zero(t, store.readsDuring(func() { r.IsSessionRevoked(ctx, jti, "") }), "control: the answer is cached")

				store.failWrites(down)
				require.ErrorIs(t, write(r, svc, token, jti), down)
				assert.Equal(t, 1, store.readsDuring(func() { r.IsSessionRevoked(ctx, jti, "") }),
					"the cached answer was dropped although the store refused the write")

				other := "other-" + jti
				checkAcross(t, r, store, other, "", revokedKeyPrefix+other, func() {
					require.ErrorIs(t, write(r, svc, token, jti), down)
				})
				assert.Equal(t, 1, store.readsDuring(func() { r.IsSessionRevoked(ctx, other, "") }),
					"a check in flight across the refused write cached nothing")
			})
		}
	}
}

// F9: a call that writes nothing counts nothing, so a check in flight across
// it caches its answer as usual.
func TestTokenRevoker_ANoOpRevocationLeavesAnInFlightCheckCached(t *testing.T) {
	ctx := context.Background()
	noOps := map[string]func(r *TokenRevoker){
		"Revoke of an empty id":           func(r *TokenRevoker) { require.NoError(t, r.Revoke(ctx, "", time.Hour)) },
		"Revoke with no lifetime left":    func(r *TokenRevoker) { require.NoError(t, r.Revoke(ctx, "jti-1", 0)) },
		"Retire of an empty id":           func(r *TokenRevoker) { _, _, err := r.Retire(ctx, "", time.Hour); require.NoError(t, err) },
		"Retire with no lifetime left":    func(r *TokenRevoker) { _, _, err := r.Retire(ctx, "jti-1", -time.Second); require.NoError(t, err) },
		"RevokeFamily of an empty family": func(r *TokenRevoker) { require.NoError(t, r.RevokeFamily(ctx, "", time.Hour)) },
		"RevokeFamily with no lifetime":   func(r *TokenRevoker) { require.NoError(t, r.RevokeFamily(ctx, "fam-1", 0)) },
		"a revoker with no store":         func(*TokenRevoker) { require.NoError(t, NewTokenRevoker(nil, false).Revoke(ctx, "jti-1", time.Hour)) },
		"no revoker":                      func(*TokenRevoker) { var none *TokenRevoker; require.NoError(t, none.Revoke(ctx, "jti-1", time.Hour)) },
	}
	for name, noOp := range noOps {
		t.Run(name, func(t *testing.T) {
			store := newInFlightStore()
			r := NewTokenRevoker(inFlightNXStore{store}, false)
			frozenAt(r)

			revoked := checkAcross(t, r, store, "jti-1", "fam-1", revokedKeyPrefix+"jti-1", func() { noOp(r) })
			assert.False(t, revoked)
			assert.Zero(t, store.readsDuring(func() {
				assert.False(t, r.IsSessionRevoked(ctx, "jti-1", "fam-1"))
			}), "the answer was cached")
		})
	}
}

// F10: a store error during the check answers by the fail-closed setting and
// caches nothing, with a revocation in flight or without, and an empty token
// id is never revoked and never read.
func TestTokenRevoker_AStoreErrorDuringTheCheckCachesNothing(t *testing.T) {
	ctx := context.Background()
	for _, failOpen := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail-open %v", failOpen), func(t *testing.T) {
			store := newInFlightStore()
			r := NewTokenRevoker(store, failOpen)
			frozenAt(r)

			store.failReads(errors.New("store down"))
			for i := 0; i < 2; i++ {
				assert.Equal(t, 1, store.readsDuring(func() {
					assert.Equal(t, !failOpen, r.IsSessionRevoked(ctx, "jti-1", "fam-1"))
				}), "every check reads the store: nothing was cached")
			}
			revoked := checkAcross(t, r, store, "jti-2", "", revokedKeyPrefix+"jti-2", func() {
				require.NoError(t, r.Revoke(ctx, "jti-3", time.Hour))
			})
			assert.Equal(t, !failOpen, revoked)

			store.failReads(nil)
			assert.Equal(t, 2, store.readsDuring(func() {
				assert.False(t, r.IsSessionRevoked(ctx, "jti-1", "fam-1"))
			}), "once the store answers the check reads both keys")
			assert.Equal(t, 1, store.readsDuring(func() {
				assert.False(t, r.IsSessionRevoked(ctx, "jti-2", ""))
			}))

			assert.Zero(t, store.readsDuring(func() {
				assert.False(t, r.IsSessionRevoked(ctx, "", "fam-1"))
			}), "an empty token id is not revoked and reads nothing")
		})
	}
}

// F11: the cache stays bounded by negCacheMaxLen. At the cap, with no entry
// lapsed, a check answers from the store and adds nothing; a revocation
// still drops its entry.
func TestTokenRevoker_TheCacheStaysBoundedAtTheCap(t *testing.T) {
	store := newInFlightStore()
	r := NewTokenRevoker(store, false)
	clock := frozenAt(r)
	fillToTheCap(r, clock.Add(time.Hour))
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		assert.Equal(t, 1, store.readsDuring(func() {
			assert.False(t, r.IsSessionRevoked(ctx, "jti-over-the-cap", ""))
		}))
	}
	assert.Len(t, r.negCache, negCacheMaxLen)

	require.NoError(t, r.Revoke(ctx, "jti-0", time.Hour))
	assert.Len(t, r.negCache, negCacheMaxLen-1)
	assert.True(t, r.IsSessionRevoked(ctx, "jti-0", "fam-0"))
}
