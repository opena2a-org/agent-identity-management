package handlers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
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
	atcdomain "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/atc"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/testutil/mocks"
)

// issuerTestAgents is a store of revoked agents for the issuer routes' tests.
// Every agent revoked stays alive, and each list gets the next number.
type issuerTestAgents struct {
	mu      sync.Mutex
	revoked []domain.RevokedAgent
	number  int64
}

func (a *issuerTestAgents) revoke(id uuid.UUID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.revoked = append(a.revoked, domain.RevokedAgent{ID: id, RevokedAt: time.Now()})
}

func (a *issuerTestAgents) LiveRevoked(_ context.Context, life time.Duration) ([]domain.RevokedAgent, error) {
	if life <= 0 {
		return nil, errors.New("the entry life is not positive")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]domain.RevokedAgent(nil), a.revoked...), nil
}

func (a *issuerTestAgents) NextList(ctx context.Context, life time.Duration) (int64, []domain.RevokedAgent, error) {
	live, err := a.LiveRevoked(ctx, life)
	if err != nil {
		return 0, nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.number++
	return a.number, live, nil
}

// issuerTestServer serves the two issuer routes of a real fiber app over
// https, the scheme the server's own list client reads. A test may replace the
// body the list route answers with.
type issuerTestServer struct {
	*httptest.Server
	agents *issuerTestAgents
	list   *application.IssuerRevocationList
	ring   *crypto.SigningKeyRing

	mu       sync.Mutex
	listBody []byte // when set, served in place of the list held
}

func (s *issuerTestServer) serveListBody(body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listBody = body
}

func newIssuerTestServer(t *testing.T) *issuerTestServer {
	t.Helper()
	return newIssuerTestServerWithRing(t, newJWKSTestRing(t))
}

// newIssuerTestServerWithRing is newIssuerTestServer over the key ring ring.
func newIssuerTestServerWithRing(t *testing.T, ring *crypto.SigningKeyRing) *issuerTestServer {
	t.Helper()
	s := &issuerTestServer{agents: &issuerTestAgents{}, ring: ring}
	var err error
	s.list, err = application.NewIssuerRevocationList(s.agents, s.ring.Key(crypto.PurposeATCIssuer), nil)
	require.NoError(t, err)
	_, err = s.list.Sync(context.Background())
	require.NoError(t, err)

	handler := NewIssuerHandler(s.ring, s.list)
	app := fiber.New()
	app.Get("/.well-known/atp", handler.GetDiscovery)
	app.Get("/.well-known/atp/revocations", handler.GetRevocationList)

	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		replaced := s.listBody
		s.mu.Unlock()
		if replaced != nil && r.URL.Path == IssuerRevocationListPath {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(replaced)
			return
		}
		req := httptest.NewRequest(r.Method, r.URL.RequestURI(), nil)
		req.Header = r.Header.Clone()
		resp, err := app.Test(req)
		if err != nil {
			http.Error(w, "the app did not answer", http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		for name, values := range resp.Header {
			w.Header()[name] = values
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(s.Close)
	return s
}

// listClient returns the server's own list client, pointed at s.
func (s *issuerTestServer) listClient(t *testing.T) *infraatc.CachedCRLClient {
	t.Helper()
	client, err := infraatc.NewCachedCRLClient(s.URL, "", s.Client())
	require.NoError(t, err)
	return client
}

// Test a: the server's own list client, pointed at the document and the list
// the server serves, holds the list and answers from it.
func TestIssuerListIsHeldByTheServersOwnListClient(t *testing.T) {
	s := newIssuerTestServer(t)
	client := s.listClient(t)

	_, err := client.IsRevoked(domain.BuildAgentDID(uuid.New()))
	require.ErrorIs(t, err, infraatc.ErrCRLStateUnknown, "before a refresh the client holds no list")

	require.NoError(t, client.Refresh(context.Background()))
	revoked, err := client.IsRevoked(domain.BuildAgentDID(uuid.New()))
	require.NoError(t, err, "the client holds the list and reports it valid")
	assert.False(t, revoked)

	// The second read carries the list's ETag and is answered 304, which the
	// client counts as a read of the list held.
	require.NoError(t, client.Refresh(context.Background()))
	_, err = client.IsRevoked(domain.BuildAgentDID(uuid.New()))
	require.NoError(t, err)
}

// Test b: after an agent is revoked, the next list holds it, the list's
// number is higher, and the client that held the list before holds the new one.
func TestIssuerListHoldsARevokedAgentInTheNextList(t *testing.T) {
	s := newIssuerTestServer(t)
	client := s.listClient(t)
	require.NoError(t, client.Refresh(context.Background()))
	before := s.list.Held()

	agent := uuid.New()
	s.agents.revoke(agent)
	built, err := s.list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	after := s.list.Held()
	assert.Greater(t, after.Number, before.Number)
	assert.Equal(t, 1, after.Entries)

	revoked, err := client.IsRevoked(domain.BuildAgentDID(agent))
	require.NoError(t, err)
	assert.False(t, revoked, "the client still holds the list read before the revocation")

	require.NoError(t, client.Refresh(context.Background()))
	revoked, err = client.IsRevoked(domain.BuildAgentDID(agent))
	require.NoError(t, err)
	assert.True(t, revoked)
	revoked, err = client.IsRevoked(domain.BuildAgentDID(uuid.New()))
	require.NoError(t, err)
	assert.False(t, revoked)

	var served struct {
		Number      int64 `json:"crlNumber"`
		Revocations []struct {
			AgentDID string `json:"agentDid"`
		} `json:"revocations"`
	}
	require.NoError(t, json.Unmarshal(after.Body, &served))
	assert.Equal(t, after.Number, served.Number)
	require.Len(t, served.Revocations, 1)
	assert.Equal(t, domain.BuildAgentDID(agent), served.Revocations[0].AgentDID)
}

// Test d: the reader refuses a list signed by another key, and a list whose
// bytes were changed after signing. Each refusal names the signature.
func TestIssuerListSignedByAnotherKeyOrChangedAfterSigningIsRefused(t *testing.T) {
	s := newIssuerTestServer(t)
	agent := uuid.New()
	s.agents.revoke(agent)
	_, err := s.list.Sync(context.Background())
	require.NoError(t, err)

	refused := func(t *testing.T, body []byte) {
		t.Helper()
		s.serveListBody(body)
		client := s.listClient(t)
		err := client.Refresh(context.Background())
		var refusal *infraatc.CRLRefreshError
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, infraatc.CRLOutcomeSignature, refusal.Outcome)
		_, err = client.IsRevoked(domain.BuildAgentDID(agent))
		require.ErrorIs(t, err, infraatc.ErrCRLStateUnknown, "a refused list is not held")
	}

	t.Run("signed by another key", func(t *testing.T) {
		other, err := application.NewIssuerRevocationList(s.agents, newJWKSTestRing(t).Key(crypto.PurposeATCIssuer), nil)
		require.NoError(t, err)
		_, err = other.Sync(context.Background())
		require.NoError(t, err)
		refused(t, other.Held().Body)
	})

	t.Run("signed by another key under the issuer's keyId", func(t *testing.T) {
		other, err := application.NewIssuerRevocationList(s.agents, newJWKSTestRing(t).Key(crypto.PurposeATCIssuer), nil)
		require.NoError(t, err)
		_, err = other.Sync(context.Background())
		require.NoError(t, err)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(other.Held().Body, &doc))
		doc["signatures"].([]any)[0].(map[string]any)["keyId"] = s.ring.Key(crypto.PurposeATCIssuer).KeyID
		body, err := json.Marshal(doc)
		require.NoError(t, err)
		refused(t, body)
	})

	t.Run("an entry changed after signing", func(t *testing.T) {
		body := string(s.list.Held().Body)
		changed := strings.Replace(body, domain.BuildAgentDID(agent), domain.BuildAgentDID(uuid.New()), 1)
		require.NotEqual(t, body, changed)
		refused(t, []byte(changed))
	})

	t.Run("the entry removed after signing", func(t *testing.T) {
		var doc map[string]any
		require.NoError(t, json.Unmarshal(s.list.Held().Body, &doc))
		doc["revocations"] = []any{}
		doc["entryCount"] = 0
		body, err := json.Marshal(doc)
		require.NoError(t, err)
		refused(t, body)
	})

	// The list as it was signed is held.
	s.serveListBody(nil)
	client := s.listClient(t)
	require.NoError(t, client.Refresh(context.Background()))
	revoked, err := client.IsRevoked(domain.BuildAgentDID(agent))
	require.NoError(t, err)
	assert.True(t, revoked)
}

// The document lists the ATC-issuer keys and no other, names the list route,
// carries no private key material, and claims no conformance.
func TestIssuerDiscoveryDocument(t *testing.T) {
	s := newIssuerTestServer(t)
	resp, err := s.Client().Get(s.URL + IssuerDiscoveryPath)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var doc struct {
		Endpoints  map[string]string   `json:"endpoints"`
		PublicKeys []map[string]string `json:"publicKeys"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	assert.Equal(t, map[string]string{"revocations": "/.well-known/atp/revocations", "jwks": "/.well-known/jwks.json"}, doc.Endpoints)
	issuer := s.ring.Key(crypto.PurposeATCIssuer)
	require.Len(t, doc.PublicKeys, 1, "the issuer's one active key, and not the card-attestation key")
	assert.Equal(t, map[string]string{
		"keyId":        issuer.KeyID,
		"algorithm":    "Ed25519",
		"publicKeyHex": hexEncode(issuer.PublicKey()),
		"status":       "active",
	}, doc.PublicKeys[0])
	assert.NotContains(t, string(body), s.ring.Key(crypto.PurposeCardAttestation).KeyID)
	assert.NotContains(t, strings.ToLower(string(body)), "conform")

	var top map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &top))
	assert.Len(t, top, 3, "endpoints, publicKeys and revocationScope, and no signature")
	assert.Contains(t, top, "revocationScope")
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

// A request is answered from the list held: it builds and signs nothing, a
// matching If-None-Match is answered 304, and 503 is the answer while no list
// is held.
func TestIssuerListRouteAnswersFromTheListHeld(t *testing.T) {
	s := newIssuerTestServer(t)
	held := s.list.Held()

	get := func(etag string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, s.URL+IssuerRevocationListPath, nil)
		require.NoError(t, err)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := s.Client().Do(req)
		require.NoError(t, err)
		return resp
	}
	for i := 0; i < 3; i++ {
		resp := get("")
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, string(held.Body), string(body))
		assert.Equal(t, held.ETag, resp.Header.Get("ETag"))
		assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")
	}
	assert.Same(t, held, s.list.Held(), "no request built a list")

	resp := get(held.ETag)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotModified, resp.StatusCode)

	empty, err := application.NewIssuerRevocationList(s.agents, s.ring.Key(crypto.PurposeATCIssuer), nil)
	require.NoError(t, err)
	app := fiber.New()
	app.Get("/.well-known/atp/revocations", NewIssuerHandler(s.ring, empty).GetRevocationList)
	unbuilt, err := app.Test(httptest.NewRequest("GET", "/.well-known/atp/revocations", nil))
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusServiceUnavailable, unbuilt.StatusCode)
	assert.Nil(t, empty.Held())
}

// The list shows nothing the old route does not: for each revoked agent its
// id, here inside its DID, the reason word, and a time; and for the list its
// times, its number and its signature.
func TestIssuerListCarriesNoMoreThanTheOldRouteAndItsSignature(t *testing.T) {
	s := newIssuerTestServer(t)
	agent := uuid.New()
	s.agents.revoke(agent)
	_, err := s.list.Sync(context.Background())
	require.NoError(t, err)

	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(s.list.Held().Body, &doc))
	names := make([]string, 0, len(doc))
	for name := range doc {
		names = append(names, name)
	}
	assert.ElementsMatch(t, []string{"crlNumber", "entryCount", "nextUpdate", "revocations", "thisUpdate", "signatures"}, names)

	var entries []map[string]string
	require.NoError(t, json.Unmarshal(doc["revocations"], &entries))
	require.Len(t, entries, 1)
	assert.Equal(t, "did:aip:aim_"+agent.String(), entries[0]["agentDid"])
	assert.Equal(t, "revoked", entries[0]["reason"])
	_, err = time.Parse(time.RFC3339, entries[0]["revokedAt"])
	require.NoError(t, err)
	assert.Len(t, entries[0], 3)
}

// Source-wiring guard: both routes are registered on the root app, outside
// every authenticated group, as the key set is, and the list route is the
// address the document names.
func TestIssuerRoutesAreMountedOnTheRootApp(t *testing.T) {
	mainGo := readBackendFile(t, "cmd/server/main.go")
	assert.Equal(t, 1, strings.Count(mainGo, `app.Get("/.well-known/atp", middleware.RateLimitMiddleware(), h.Issuer.GetDiscovery)`))
	assert.Equal(t, 1, strings.Count(mainGo, `app.Get("/.well-known/atp/revocations", middleware.RateLimitMiddleware(), h.Issuer.GetRevocationList)`))
	assert.Equal(t, 1, strings.Count(mainGo, `app.Get("/.well-known/jwks.json", h.JWKS.GetJWKS)`), "the key set stays where it is")
	assert.Equal(t, "/.well-known/atp", IssuerDiscoveryPath)
	assert.Equal(t, "/.well-known/atp/revocations", IssuerRevocationListPath)
}

// oldRevocationRouteBody is the body GET /api/v1/revocations answered with
// before the issuer routes were added, for the two agents of
// TestOldRevocationRouteBodyIsUnchanged, with the value of generatedAt, the
// time of the request, written as <time>.
const oldRevocationRouteBody = `{"generatedAt":"<time>","revocations":[{"agentId":"6f1d2c3b-4a59-4e68-9f70-8a1b2c3d4e5f","reason":"revoked"},{"agentId":"0a9b8c7d-6e5f-4a3b-8c2d-1e0f9a8b7c6d","reason":"revoked"}],"total":2}`

// oldRevocationRouteETag is the ETag of that answer.
const oldRevocationRouteETag = `"170d67fe805051cc882baf8356e04191dead989daca54272c13dc9d5be3edf12"`

// Test e: the old route answers with the bytes it answered with before.
func TestOldRevocationRouteBodyIsUnchanged(t *testing.T) {
	repo := new(mocks.MockAgentRepository)
	repo.On("ListRevokedIDs", 500, 0).Return([]uuid.UUID{
		uuid.MustParse("6f1d2c3b-4a59-4e68-9f70-8a1b2c3d4e5f"),
		uuid.MustParse("0a9b8c7d-6e5f-4a3b-8c2d-1e0f9a8b7c6d"),
	}, nil)
	app := fiber.New()
	app.Get("/api/v1/revocations", NewLifecycleHandler(nil, repo).GetRevocationList)

	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/revocations", nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	generatedAt := regexp.MustCompile(`"generatedAt":"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z"`)
	require.Len(t, generatedAt.FindAll(body, -1), 1)
	assert.Equal(t, oldRevocationRouteBody, string(generatedAt.ReplaceAll(body, []byte(`"generatedAt":"<time>"`))))
	assert.Equal(t, oldRevocationRouteETag, resp.Header.Get("ETag"))
	assert.Equal(t, "max-age=300", resp.Header.Get("Cache-Control"))
	assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")
}

// issuerKeyMaterialForms returns the forms in which the bytes of b could
// appear in a body, a log or an error text: hex, base64 in its four
// encodings, and a list of decimal bytes as fmt prints a byte slice.
func issuerKeyMaterialForms(b []byte) map[string]string {
	decimal := make([]string, len(b))
	for i, c := range b {
		decimal[i] = strconv.Itoa(int(c))
	}
	return map[string]string{
		"hex":                hex.EncodeToString(b),
		"upper hex":          strings.ToUpper(hex.EncodeToString(b)),
		"base64":             base64.StdEncoding.EncodeToString(b),
		"raw base64":         base64.RawStdEncoding.EncodeToString(b),
		"base64url":          base64.URLEncoding.EncodeToString(b),
		"raw base64url":      base64.RawURLEncoding.EncodeToString(b),
		"decimal bytes":      strings.Join(decimal, " "),
		"comma decimal list": strings.Join(decimal, ", "),
	}
}

// assertIssuerTextHoldsNoPrivateKey fails when text holds the seed or the
// private key of one of keys. A failure names the text and the form and
// prints lengths, never the text or the key.
func assertIssuerTextHoldsNoPrivateKey(t *testing.T, name, text string, keys ...*crypto.SigningKey) {
	t.Helper()
	for _, key := range keys {
		private := key.PrivateKey()
		for what, secret := range map[string][]byte{"seed": private.Seed(), "private key": private} {
			for form, value := range issuerKeyMaterialForms(secret) {
				assert.False(t, strings.Contains(text, value),
					"%s (%d bytes) holds the %s %s as %s", name, len(text), key.Purpose, what, form)
			}
		}
	}
}

// captureIssuerLog sends the standard logger's output to a buffer until the
// test ends, and returns the buffer.
func captureIssuerLog(t *testing.T) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	previous := log.Writer()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(previous) })
	return buf
}

// lockedBuffer is a bytes.Buffer safe for the writes of several goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// issuerRingWithRetiredKey returns a key ring whose atc-issuer purpose has one
// retired key, planted through the getenv argument of LoadSigningKeyRing, and
// the signing key of that retired key. Both seeds are made here.
func issuerRingWithRetiredKey(t *testing.T) (*crypto.SigningKeyRing, *crypto.SigningKey) {
	t.Helper()
	newVault := func() *crypto.KeyVault {
		master := make([]byte, 32)
		_, err := rand.Read(master)
		require.NoError(t, err)
		kv, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
		require.NoError(t, err)
		return kv
	}
	seed := make([]byte, ed25519.SeedSize)
	_, err := rand.Read(seed)
	require.NoError(t, err)
	issuerVar := crypto.SigningKeyEnvVar(crypto.PurposeATCIssuer)

	before, err := crypto.LoadSigningKeyRing(newVault(), func(name string) string {
		if name == issuerVar {
			return base64.StdEncoding.EncodeToString(seed)
		}
		return ""
	})
	require.NoError(t, err)
	retired := before.Key(crypto.PurposeATCIssuer)

	ring, err := crypto.LoadSigningKeyRing(newVault(), func(name string) string {
		if name == issuerVar+"_RETIRED" {
			return base64.StdEncoding.EncodeToString(retired.PublicKey())
		}
		return ""
	})
	require.NoError(t, err)
	require.Len(t, ring.RetiredPublicKeys(crypto.PurposeATCIssuer), 1)
	require.NotEqual(t, retired.KeyID, ring.Key(crypto.PurposeATCIssuer).KeyID)
	return ring, retired
}

// getIssuerBody answers the body of GET path on s.
func getIssuerBody(t *testing.T, s *issuerTestServer, path string) []byte {
	t.Helper()
	resp, err := s.Client().Get(s.URL + path)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return body
}

// The document says what the list covers: the issuer's ATCs, the longest life
// the verifier accepts for one and how long an entry stays, both computed from
// the constants, and the statement.
func TestIssuerDiscoveryDocumentSaysWhatTheListCovers(t *testing.T) {
	logged := captureIssuerLog(t)
	s := newIssuerTestServer(t)
	body := getIssuerBody(t, s, IssuerDiscoveryPath)

	var top map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &top))
	raw, ok := top["revocationScope"]
	require.True(t, ok, "the document has a member revocationScope")

	var scope map[string]any
	require.NoError(t, json.Unmarshal(raw, &scope))
	assert.Len(t, scope, 4)
	assert.Equal(t, "atc", scope["credential"])
	assert.Equal(t, float64(atcdomain.MaxTTL/time.Second), scope["maxCredentialLifeSeconds"])
	assert.Equal(t, float64(3600), scope["maxCredentialLifeSeconds"])
	assert.Equal(t, float64(application.IssuerRevocationEntryLife/time.Second), scope["entryLifeSeconds"])
	assert.Equal(t, IssuerRevocationScopeStatement, scope["statement"])
	assert.Contains(t, scope["statement"], "must not be used to judge an agent")

	// The members come in this order.
	last := -1
	for _, name := range []string{"credential", "maxCredentialLifeSeconds", "entryLifeSeconds", "statement"} {
		at := strings.Index(string(raw), `"`+name+`"`)
		require.Greater(t, at, last, "%s comes after the member before it", name)
		last = at
	}

	assertIssuerTextHoldsNoPrivateKey(t, "the document", string(body), s.ring.Keys()...)
	assertIssuerTextHoldsNoPrivateKey(t, "the list", string(getIssuerBody(t, s, IssuerRevocationListPath)), s.ring.Keys()...)
	assertIssuerTextHoldsNoPrivateKey(t, "the log", logged.String(), s.ring.Keys()...)
}

// The document lists the issuer's active key only. The retired key stays in
// the key set.
func TestIssuerDiscoveryDocumentListsOnlyTheActiveKey(t *testing.T) {
	logged := captureIssuerLog(t)
	ring, retired := issuerRingWithRetiredKey(t)
	s := newIssuerTestServerWithRing(t, ring)
	body := getIssuerBody(t, s, IssuerDiscoveryPath)

	var doc struct {
		PublicKeys []map[string]string `json:"publicKeys"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	active := ring.Key(crypto.PurposeATCIssuer)
	require.Len(t, doc.PublicKeys, 1, "the issuer's active key and no retired key")
	assert.Equal(t, active.KeyID, doc.PublicKeys[0]["keyId"])
	assert.Equal(t, "active", doc.PublicKeys[0]["status"])
	assert.NotContains(t, string(body), retired.KeyID)
	assert.NotContains(t, string(body), hexEncode(retired.PublicKey()))

	var inKeySet []crypto.JWK
	for _, jwk := range ring.JWKS().Keys {
		if jwk.Kid == retired.KeyID {
			inKeySet = append(inKeySet, jwk)
		}
	}
	require.Len(t, inKeySet, 1, "the retired key stays in the key set")
	assert.Equal(t, "retired", inKeySet[0].Status)
	assert.Equal(t, string(crypto.PurposeATCIssuer), inKeySet[0].Purpose)

	keys := append(ring.Keys(), retired)
	assertIssuerTextHoldsNoPrivateKey(t, "the document", string(body), keys...)
	assertIssuerTextHoldsNoPrivateKey(t, "the list", string(getIssuerBody(t, s, IssuerRevocationListPath)), keys...)
	assertIssuerTextHoldsNoPrivateKey(t, "the log", logged.String(), keys...)
}

// A list signed by a retired key is refused by the reader of the document,
// and a list signed by the active key passes.
func TestIssuerListSignedByARetiredKeyIsRefused(t *testing.T) {
	logged := captureIssuerLog(t)
	ring, retired := issuerRingWithRetiredKey(t)
	s := newIssuerTestServerWithRing(t, ring)
	agent := uuid.New()
	s.agents.revoke(agent)
	_, err := s.list.Sync(context.Background())
	require.NoError(t, err)

	at, err := url.Parse(s.URL + IssuerDiscoveryPath)
	require.NoError(t, err)
	issuer, err := infraatc.ReadDiscoveryDocument(at, getIssuerBody(t, s, IssuerDiscoveryPath))
	require.NoError(t, err)

	byRetired, err := application.NewIssuerRevocationList(s.agents, retired, nil)
	require.NoError(t, err)
	_, err = byRetired.Sync(context.Background())
	require.NoError(t, err)

	_, refusedErr := issuer.CheckRevocationList(byRetired.Held().Body, time.Now())
	var refusal *infraatc.CRLRefreshError
	require.ErrorAs(t, refusedErr, &refusal)
	assert.Equal(t, infraatc.CRLOutcomeSignature, refusal.Outcome)

	checked, err := issuer.CheckRevocationList(getIssuerBody(t, s, IssuerRevocationListPath), time.Now())
	require.NoError(t, err, "a list signed by the active key passes")
	assert.Equal(t, 1, checked.Entries)

	// The server's own list client refuses the retired key's list too.
	s.serveListBody(byRetired.Held().Body)
	clientErr := s.listClient(t).Refresh(context.Background())
	require.ErrorAs(t, clientErr, &refusal)
	assert.Equal(t, infraatc.CRLOutcomeSignature, refusal.Outcome)

	keys := append(ring.Keys(), retired)
	assertIssuerTextHoldsNoPrivateKey(t, "the refusal", refusedErr.Error(), keys...)
	assertIssuerTextHoldsNoPrivateKey(t, "the client's refusal", clientErr.Error(), keys...)
	assertIssuerTextHoldsNoPrivateKey(t, "the retired key's list", string(byRetired.Held().Body), keys...)
	assertIssuerTextHoldsNoPrivateKey(t, "the log", logged.String(), keys...)
}
