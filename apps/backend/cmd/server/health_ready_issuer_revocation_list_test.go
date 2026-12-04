package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

// GET /health/ready carries dependencies.issuerRevocationList: the state of
// the revocation list this server's own issuer signs. It is ok while a list
// is held that the list client accepts by its bounds, and unavailable with
// one fixed word otherwise. The entry is not required: unavailable sets
// degraded, and the database alone decides ready and the HTTP status.

// readyIssuerAgents is a store of live revoked agents for these tests.
type readyIssuerAgents struct {
	mu     sync.Mutex
	live   []domain.RevokedAgent
	number int64
	// hang, when not nil, is a store that does not answer.
	hang chan struct{}
}

func (a *readyIssuerAgents) LiveRevoked(context.Context, time.Duration) ([]domain.RevokedAgent, error) {
	a.mu.Lock()
	hang := a.hang
	a.mu.Unlock()
	if hang != nil {
		<-hang
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]domain.RevokedAgent(nil), a.live...), nil
}

func (a *readyIssuerAgents) NextList(ctx context.Context, life time.Duration) (int64, []domain.RevokedAgent, error) {
	live, err := a.LiveRevoked(ctx, life)
	if err != nil {
		return 0, nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.number++
	return a.number, live, nil
}

// readyIssuerKey returns the ATC-issuer key of a ring derived from a master
// key the test draws.
func readyIssuerKey(t *testing.T) *crypto.SigningKey {
	t.Helper()
	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	kv, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)
	ring, err := crypto.LoadSigningKeyRing(kv, func(string) string { return "" })
	require.NoError(t, err)
	return ring.Key(crypto.PurposeATCIssuer)
}

// requireNoReadyIssuerKeyMaterial fails when text holds the seed or the
// private key of key, as hex or base64. Its message prints lengths only.
func requireNoReadyIssuerKeyMaterial(t *testing.T, key *crypto.SigningKey, what, text string) {
	t.Helper()
	private := key.PrivateKey()
	for name, secret := range map[string][]byte{"seed": private.Seed(), "private key": private} {
		for encoding, encoded := range map[string]string{
			"hex":             hex.EncodeToString(secret),
			"base64":          base64.StdEncoding.EncodeToString(secret),
			"unpadded base64": base64.RawStdEncoding.EncodeToString(secret),
			"URL base64":      base64.RawURLEncoding.EncodeToString(secret),
		} {
			if strings.Contains(text, encoded) {
				t.Errorf("%s (%d bytes) holds the %s as %s (%d bytes)", what, len(text), name, encoding, len(encoded))
			}
		}
	}
}

func issuerRevocationListEntry(t *testing.T, body []byte) map[string]any {
	t.Helper()
	deps, ok := aim07TopLevel(t, body)["dependencies"].(map[string]any)
	require.True(t, ok, "dependencies must be an object")
	entry, ok := deps["issuerRevocationList"].(map[string]any)
	require.True(t, ok, "dependencies carries no issuerRevocationList (%d bytes)", len(body))
	return entry
}

func issuerRevocationListReadyApp(checkDB func(context.Context) error, list *application.IssuerRevocationList) *fiber.App {
	app := fiber.New()
	app.Get("/health/ready", newHealthReadyHandler(checkDB, nil, nil, issuerRevocationListReadyCheck(list)))
	return app
}

func TestHealthReadyIssuerRevocationListIsNotConfiguredWithoutAList(t *testing.T) {
	schema := aim07LoadSchema(t)
	assert.Nil(t, issuerRevocationListReadyCheck(nil))
	for name, app := range map[string]*fiber.App{
		"no list":                     issuerRevocationListReadyApp(aim07CheckOK, nil),
		"a call that passes no check": revocationReadyApp(aim07CheckOK, nil),
	} {
		t.Run(name, func(t *testing.T) {
			status, _, body := aim07Get(t, app)
			require.Equal(t, http.StatusOK, status)
			aim07Validate(t, schema, body)
			assert.Equal(t, map[string]any{"status": "notConfigured", "required": false}, issuerRevocationListEntry(t, body))
			assert.Equal(t, false, aim07TopLevel(t, body)["degraded"])
		})
	}
}

// No list yet, a list of 10,000 entries, and a list of 10,001: the last is
// over the list client's bound. The dependency reads unavailable with the
// word overReaderBound, degraded is true and ready stays true.
func TestHealthReadyIssuerRevocationListSaysWhenTheListIsOverTheReadersBound(t *testing.T) {
	schema := aim07LoadSchema(t)
	key := readyIssuerKey(t)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		requireNoReadyIssuerKeyMaterial(t, key, "the log", logged.String())
	})

	agents := &readyIssuerAgents{}
	list, err := application.NewIssuerRevocationList(agents, key, nil)
	require.NoError(t, err)
	app := issuerRevocationListReadyApp(aim07CheckOK, list)

	read := func() (int, map[string]any, map[string]any) {
		status, _, body := aim07Get(t, app)
		aim07Validate(t, schema, body)
		requireNoReadyIssuerKeyMaterial(t, key, "the readiness body", string(body))
		return status, aim07TopLevel(t, body), issuerRevocationListEntry(t, body)
	}

	status, top, entry := read()
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"status": "unavailable", "required": false, "reason": "noList"}, entry)
	assert.Equal(t, true, top["degraded"])
	assert.Equal(t, true, top["ready"])

	revokedAt := time.Now().Add(-time.Minute)
	for i := 0; i < infraatc.MaxRevocationListEntries; i++ {
		agents.live = append(agents.live, domain.RevokedAgent{ID: uuid.New(), RevokedAt: revokedAt})
	}
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	status, top, entry = read()
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"status": "ok", "required": false}, entry)
	assert.Equal(t, false, top["degraded"])
	assert.Equal(t, true, top["ready"])

	agents.live = append(agents.live, domain.RevokedAgent{ID: uuid.New(), RevokedAt: revokedAt})
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	require.Equal(t, infraatc.MaxRevocationListEntries+1, list.Held().Entries, "the list is whole")
	status, top, entry = read()
	require.Equal(t, http.StatusOK, status, "the list is not required")
	assert.Equal(t, map[string]any{"status": "unavailable", "required": false, "reason": "overReaderBound"}, entry)
	assert.Equal(t, true, top["degraded"])
	assert.Equal(t, true, top["ready"], "ready is the database's alone")

	// The database decides the status with the list over its bound too.
	failing := issuerRevocationListReadyApp(func(context.Context) error { return context.DeadlineExceeded }, list)
	status, _, body := aim07Get(t, failing)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	aim07Validate(t, schema, body)
}

// The first build at startup is bounded: with a store that does not answer,
// startIssuerRevocationList returns, no list is held, and the readiness
// dependency says noList.
func TestStartIssuerRevocationListReturnsWhenTheStoreDoesNotAnswer(t *testing.T) {
	key := readyIssuerKey(t)
	var logged bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logged.Write(p)
	}))
	hang := make(chan struct{})
	agents := &readyIssuerAgents{hang: hang}
	list, err := application.NewIssuerRevocationList(agents, key, nil)
	require.NoError(t, err)

	started := time.Now()
	returned := make(chan func(), 1)
	go func() { returned <- startIssuerRevocationList(list) }()
	var stop func()
	select {
	case stop = <-returned:
	case <-time.After(10 * time.Second):
		close(hang)
		t.Fatal("startIssuerRevocationList did not return within 10 s of a store that does not answer")
	}
	assert.Less(t, time.Since(started), 5*time.Second, "the startup call returns at the deadline of the first read")
	assert.Nil(t, list.Held())
	ok, word := issuerRevocationListReadyCheck(list)()
	assert.False(t, ok)
	assert.Equal(t, "noList", word)

	close(hang)
	agents.mu.Lock()
	agents.hang = nil
	agents.mu.Unlock()
	stop()
	log.SetOutput(os.Stderr)
	mu.Lock()
	text := logged.String()
	mu.Unlock()
	assert.Contains(t, text, "Issuer revocation list: not built at startup")
	requireNoReadyIssuerKeyMaterial(t, key, "the log", text)
}

// writerFunc is an io.Writer made of a function.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// Both issuer routes carry the general rate limiter, as GET
// /api/v1/revocations does.
func TestIssuerRoutesCarryTheRateLimiter(t *testing.T) {
	source, err := os.ReadFile("main.go")
	require.NoError(t, err)
	mainGo := string(source)
	for _, route := range []string{
		`app.Get("/.well-known/atp", middleware.RateLimitMiddleware(), h.Issuer.GetDiscovery)`,
		`app.Get("/.well-known/atp/revocations", middleware.RateLimitMiddleware(), h.Issuer.GetRevocationList)`,
		`v1.Get("/revocations", middleware.RateLimitMiddleware(), h.Lifecycle.GetRevocationList)`,
	} {
		assert.Equal(t, 1, strings.Count(mainGo, route), "main.go registers once: %s", route)
	}
}
