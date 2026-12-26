package middleware

import (
	"context"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AuthMiddleware reads a token's revocation through the revoker's cache of
// "not revoked" answers. A request whose store read began before a
// revocation was written, and ended after the revocation returned, is
// answered once by what it read and caches nothing: the next request with
// that token reads the store again and is refused. From the moment a
// revocation has returned, the server that wrote it serves the token to no
// later request. The revoker's own tests, with its clock, are in the auth
// package (token_revocation_in_flight_test.go).

const (
	inFlightJTIKeyPrefix    = "revoked:jti:"
	inFlightFamilyKeyPrefix = "revoked:fam:"
)

// inFlightRevocationStore is a RevocationStore double that counts its reads
// and can hold one read open after it has taken its answer, so a request can
// be in flight while a revocation is written.
type inFlightRevocationStore struct {
	mu      sync.Mutex
	keys    map[string]bool
	reads   int
	holdKey string        // the next read of this key is held
	reading chan struct{} // closed when the held read has taken its answer
	release chan struct{} // the held read answers once this is closed
}

func newInFlightRevocationStore() *inFlightRevocationStore {
	return &inFlightRevocationStore{keys: map[string]bool{}}
}

func (s *inFlightRevocationStore) Exists(_ context.Context, key string) (bool, error) {
	s.mu.Lock()
	s.reads++
	answer := s.keys[key]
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
	return answer, nil
}

func (s *inFlightRevocationStore) Set(_ context.Context, key string, _ interface{}, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[key] = true
	return nil
}

// readsDuring is how many store reads the call made.
func (s *inFlightRevocationStore) readsDuring(call func()) int {
	s.mu.Lock()
	before := s.reads
	s.mu.Unlock()
	call()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads - before
}

// across arms the store to hold the next read of heldKey, starts check, runs
// write to completion once that read has taken its answer, and then lets the
// read answer.
func (s *inFlightRevocationStore) across(t *testing.T, heldKey string, check func(), write func()) {
	t.Helper()
	s.mu.Lock()
	s.holdKey = heldKey
	s.reading = make(chan struct{})
	s.release = make(chan struct{})
	reading, release := s.reading, s.release
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		check()
	}()
	select {
	case <-reading:
	case <-done:
		close(release)
		t.Fatalf("the check ended without reading %s", heldKey)
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatalf("the check never read %s", heldKey)
	}
	write()
	close(release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the check did not end")
	}
}

// inFlightNXRevocationStore is the store with set-if-absent.
type inFlightNXRevocationStore struct {
	*inFlightRevocationStore
}

func (s inFlightNXRevocationStore) SetWithNX(_ context.Context, key string, _ interface{}, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys[key] {
		return false, nil
	}
	s.keys[key] = true
	return true, nil
}

func inFlightService(t *testing.T, store auth.RevocationStore) *auth.JWTService {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret-key-for-testing-purposes-32chars")
	svc := auth.NewJWTService()
	svc.SetRevoker(auth.NewTokenRevoker(store, false))
	return svc
}

// inFlightGet calls GET /api/v1/agents with the bearer token and returns the
// status and the body.
func inFlightGet(t *testing.T, app *fiber.App, token string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/agents", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// A request in flight while its bearer token is revoked by its own id, held
// on the read of the token id's key or on the read of its session's key: it
// is served once, by what it read, and every request after it is refused
// from the store.
func TestAuthMiddleware_ARequestInFlightAcrossARevocationCachesNothing(t *testing.T) {
	ctx := context.Background()
	for name, heldPrefix := range map[string]string{
		"held on the token id read": inFlightJTIKeyPrefix,
		"held on the session read":  inFlightFamilyKeyPrefix,
	} {
		t.Run(name, func(t *testing.T) {
			store := newInFlightRevocationStore()
			svc := inFlightService(t, store)
			app := sessionFamilyApp(svc)
			access, _, err := svc.GenerateTokenPair(uuid.New().String(), uuid.New().String(), "in-flight@example.com", "admin")
			require.NoError(t, err)
			claims, err := svc.ValidateToken(access)
			require.NoError(t, err)
			require.NotEmpty(t, claims.AccessFamilyID(), "a login access token carries its session")
			heldKey := inFlightJTIKeyPrefix + claims.ID
			if heldPrefix == inFlightFamilyKeyPrefix {
				heldKey = inFlightFamilyKeyPrefix + claims.AccessFamilyID()
			}

			var status int
			store.across(t, heldKey, func() {
				status, _ = inFlightGet(t, app, access)
			}, func() {
				revoked, err := svc.RevokeTokenChecked(ctx, access)
				require.NoError(t, err)
				require.True(t, revoked)
			})
			assert.Equal(t, fiber.StatusOK, status, "the request began before the revocation and read the key as absent")

			for i := 0; i < 2; i++ {
				var body string
				reads := store.readsDuring(func() { status, body = inFlightGet(t, app, access) })
				assert.Equal(t, fiber.StatusUnauthorized, status, "request %d after the revocation is refused", i+1)
				assert.JSONEq(t, `{"error":"Token has been revoked"}`, body)
				assert.Equal(t, 1, reads, "request %d after the revocation reads the store", i+1)
			}
		})
	}
}

// The same ordering through the other writers of a token id, each reached
// through the function the product calls: rotation (RetireTokenChecked) on a
// set-if-absent store and on a plain one, and sign-out
// (RevokeSessionCheckedFrom), which keeps the first value written. The check
// is the one the middlewares make, by the token's id.
func TestJWTService_ACheckInFlightAcrossARotationOrASignOutCachesNothing(t *testing.T) {
	ctx := context.Background()
	writers := map[string]func(t *testing.T, svc *auth.JWTService, refresh string){
		"rotation": func(t *testing.T, svc *auth.JWTService, refresh string) {
			retired, lost, err := svc.RetireTokenChecked(ctx, refresh)
			require.NoError(t, err)
			require.True(t, retired)
			require.False(t, lost)
		},
		"sign-out": func(t *testing.T, svc *auth.JWTService, refresh string) {
			revoked, err := svc.RevokeSessionCheckedFrom(ctx, refresh, auth.Client{Address: "203.0.113.7", UserAgent: "in-flight-test"})
			require.NoError(t, err)
			require.True(t, revoked)
		},
	}
	for name, write := range writers {
		for storeName, withNX := range map[string]bool{"set-if-absent store": true, "plain store": false} {
			t.Run(name+" on a "+storeName, func(t *testing.T) {
				store := newInFlightRevocationStore()
				var backing auth.RevocationStore = store
				if withNX {
					backing = inFlightNXRevocationStore{store}
				}
				svc := inFlightService(t, backing)
				_, refresh, err := svc.GenerateTokenPair(uuid.New().String(), uuid.New().String(), "in-flight@example.com", "admin")
				require.NoError(t, err)
				claims, err := svc.ValidateToken(refresh)
				require.NoError(t, err)

				var revoked bool
				store.across(t, inFlightJTIKeyPrefix+claims.ID, func() {
					revoked = svc.IsSessionRevoked(ctx, claims.ID, "")
				}, func() { write(t, svc, refresh) })
				assert.False(t, revoked, "the check began before the write and read the key as absent")

				for i := 0; i < 2; i++ {
					reads := store.readsDuring(func() { revoked = svc.IsSessionRevoked(ctx, claims.ID, "") })
					assert.True(t, revoked, "check %d after the write is refused", i+1)
					assert.Equal(t, 1, reads, "check %d after the write reads the store", i+1)
				}
			})
		}
	}
}

// With no revocation in flight the middleware does not read the store on
// every request: the second request with a token reads nothing.
func TestAuthMiddleware_WithNoRevocationInFlightTheSecondRequestReadsNoStore(t *testing.T) {
	store := newInFlightRevocationStore()
	svc := inFlightService(t, store)
	app := sessionFamilyApp(svc)
	access, _, err := svc.GenerateTokenPair(uuid.New().String(), uuid.New().String(), "in-flight@example.com", "admin")
	require.NoError(t, err)

	var status int
	assert.Equal(t, 2, store.readsDuring(func() { status, _ = inFlightGet(t, app, access) }),
		"the first request reads the token id's key and the session's key")
	require.Equal(t, fiber.StatusOK, status)
	for i := 0; i < 3; i++ {
		assert.Zero(t, store.readsDuring(func() { status, _ = inFlightGet(t, app, access) }), "a later request reads nothing")
		assert.Equal(t, fiber.StatusOK, status)
	}
}

// A revocation of one token while a request with another is in flight: the
// other token's request is served, its next request reads the store once
// more and is cached from then on, and the revoked token is refused.
func TestAuthMiddleware_ARevocationOfAnotherTokenCostsOneMoreStoreRead(t *testing.T) {
	ctx := context.Background()
	store := newInFlightRevocationStore()
	svc := inFlightService(t, store)
	app := sessionFamilyApp(svc)
	revokedToken, _, err := svc.GenerateTokenPair(uuid.New().String(), uuid.New().String(), "a@example.com", "admin")
	require.NoError(t, err)
	servedToken, _, err := svc.GenerateTokenPair(uuid.New().String(), uuid.New().String(), "b@example.com", "admin")
	require.NoError(t, err)
	servedClaims, err := svc.ValidateToken(servedToken)
	require.NoError(t, err)

	status, _ := inFlightGet(t, app, revokedToken)
	require.Equal(t, fiber.StatusOK, status, "control: served, and cached, before its revocation")

	store.across(t, inFlightJTIKeyPrefix+servedClaims.ID, func() {
		status, _ = inFlightGet(t, app, servedToken)
	}, func() {
		revoked, err := svc.RevokeTokenChecked(ctx, revokedToken)
		require.NoError(t, err)
		require.True(t, revoked)
	})
	assert.Equal(t, fiber.StatusOK, status, "the other token is not revoked")

	assert.Equal(t, 2, store.readsDuring(func() { status, _ = inFlightGet(t, app, servedToken) }),
		"its next request reads the store once more")
	assert.Equal(t, fiber.StatusOK, status)
	assert.Zero(t, store.readsDuring(func() { status, _ = inFlightGet(t, app, servedToken) }), "and is cached from then on")
	assert.Equal(t, fiber.StatusOK, status)

	status, body := inFlightGet(t, app, revokedToken)
	assert.Equal(t, fiber.StatusUnauthorized, status, "the revoked token is refused although its answer was cached")
	assert.JSONEq(t, `{"error":"Token has been revoked"}`, body)
}
