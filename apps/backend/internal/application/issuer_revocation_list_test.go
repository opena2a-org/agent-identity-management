package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	atcdomain "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/atc"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

// issuerListAgents is a store of revoked agents for the list's tests. It has
// a clock of its own, as the database has: a revocation is dated by it, and
// the store decides by it which entries are alive.
type issuerListAgents struct {
	mu      sync.Mutex
	now     func() time.Time
	revoked map[uuid.UUID]time.Time // id -> revoked_at; the zero time is a row with none
	number  int64
	listErr error
	// hang, when not nil, is a store that does not answer: a read waits for
	// it to be closed and does not look at its context.
	hang      chan struct{}
	liveReads int
	nextReads int
}

// newIssuerListAgents returns an empty store whose clock is now.
func newIssuerListAgents(now func() time.Time) *issuerListAgents {
	return &issuerListAgents{now: now, revoked: map[uuid.UUID]time.Time{}}
}

// revoke stores the revocation of id at revokedAt, a time of the store's clock.
func (a *issuerListAgents) revoke(id uuid.UUID, revokedAt time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.revoked[id] = revokedAt
}

// revokeUndated stores a revoked row that holds no revoked_at.
func (a *issuerListAgents) revokeUndated(id uuid.UUID) {
	a.revoke(id, time.Time{})
}

// live returns the agents revoked less than life ago by the store's clock,
// by time and then id. The caller holds mu.
func (a *issuerListAgents) live(life time.Duration) []domain.RevokedAgent {
	now := a.now()
	live := make([]domain.RevokedAgent, 0)
	for id, at := range a.revoked {
		if at.IsZero() {
			at = now
		}
		if at.After(now.Add(-life)) {
			live = append(live, domain.RevokedAgent{ID: id, RevokedAt: at})
		}
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].RevokedAt.Equal(live[j].RevokedAt) {
			return live[i].RevokedAt.Before(live[j].RevokedAt)
		}
		return live[i].ID.String() < live[j].ID.String()
	})
	return live
}

func (a *issuerListAgents) wait() {
	a.mu.Lock()
	hang := a.hang
	a.mu.Unlock()
	if hang != nil {
		<-hang
	}
}

func (a *issuerListAgents) LiveRevoked(_ context.Context, life time.Duration) ([]domain.RevokedAgent, error) {
	a.wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.liveReads++
	if a.listErr != nil {
		return nil, a.listErr
	}
	return a.live(life), nil
}

func (a *issuerListAgents) NextList(_ context.Context, life time.Duration) (int64, []domain.RevokedAgent, error) {
	a.wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextReads++
	if a.listErr != nil {
		return 0, nil, a.listErr
	}
	a.number++
	return a.number, a.live(life), nil
}

// issuerListClock is a clock the tests drive.
type issuerListClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *issuerListClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *issuerListClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// newIssuerListTestKey returns the ATC-issuer key of a ring derived from a
// master key the test draws.
func newIssuerListTestKey(t *testing.T) *crypto.SigningKey {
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

// issuerListDocument is a list body as a test reads it.
type issuerListDocument struct {
	Number      int64  `json:"crlNumber"`
	EntryCount  int    `json:"entryCount"`
	ThisUpdate  string `json:"thisUpdate"`
	NextUpdate  string `json:"nextUpdate"`
	Revocations []struct {
		AgentDID  string `json:"agentDid"`
		Reason    string `json:"reason"`
		RevokedAt string `json:"revokedAt"`
	} `json:"revocations"`
	Signatures []struct {
		KeyID     string `json:"keyId"`
		Algorithm string `json:"algorithm"`
		Value     string `json:"value"`
	} `json:"signatures"`
}

func readIssuerList(t *testing.T, list *SignedRevocationList) issuerListDocument {
	t.Helper()
	require.NotNil(t, list)
	var doc issuerListDocument
	require.NoError(t, json.Unmarshal(list.Body, &doc))
	return doc
}

func issuerListNames(doc issuerListDocument, id uuid.UUID) bool {
	for _, entry := range doc.Revocations {
		if entry.AgentDID == domain.BuildAgentDID(id) {
			return true
		}
	}
	return false
}

// readerAccepts checks body with the list client's own exported checks, under
// the one key the test's issuer signs with.
func readerAccepts(t *testing.T, key *crypto.SigningKey, body []byte, now time.Time) (*infraatc.CheckedRevocationList, error) {
	t.Helper()
	discovery, err := json.Marshal(map[string]any{
		"endpoints": map[string]string{"revocations": "/.well-known/atp/revocations"},
		"publicKeys": []map[string]string{{
			"keyId":        key.KeyID,
			"algorithm":    "Ed25519",
			"publicKeyHex": hexOf(key.PublicKey()),
		}},
	})
	require.NoError(t, err)
	at, err := url.Parse("https://issuer.example.test/.well-known/atp")
	require.NoError(t, err)
	issuer, err := infraatc.ReadDiscoveryDocument(at, discovery)
	require.NoError(t, err)
	require.Equal(t, 1, issuer.Keys())
	return issuer.CheckRevocationList(body, now)
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

// An entry stays for the longest life of a credential the verifier accepts,
// atcdomain.MaxTTL (one hour), plus the clock allowance the verifier grants,
// atcdomain.MaxClockSkew (30 seconds), and the list code reads those two
// constants: it holds no second copy of either number.
func TestIssuerRevocationEntryLifeIsTheVerifiersMaxTTLPlusMaxClockSkew(t *testing.T) {
	assert.Equal(t, atcdomain.MaxTTL+atcdomain.MaxClockSkew, IssuerRevocationEntryLife)
	assert.Equal(t, time.Hour, atcdomain.MaxTTL, "the verifier's bound on a credential's life")
	assert.Equal(t, 30*time.Second, atcdomain.MaxClockSkew, "the verifier's clock allowance")
}

// Test c: the entry is on every list until MaxTTL + MaxClockSkew after the
// revocation, and on none from then on.
func TestIssuerRevocationEntryLeavesAfterMaxTTLPlusMaxClockSkewAndNotBefore(t *testing.T) {
	revokedAt := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	clock := &issuerListClock{now: revokedAt}
	agents := newIssuerListAgents(clock.Now)
	key := newIssuerListTestKey(t)
	list, err := NewIssuerRevocationList(agents, key, clock.Now)
	require.NoError(t, err)

	agent := uuid.New()
	agents.revoke(agent, revokedAt)
	built, err := list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	first := readIssuerList(t, list.Held())
	require.True(t, issuerListNames(first, agent))
	assert.Equal(t, "2026-12-04T09:00:00Z", first.Revocations[0].RevokedAt)
	assert.Equal(t, "revoked", first.Revocations[0].Reason)

	// The whole way to one second before the end, each new list holds it.
	leaves := revokedAt.Add(atcdomain.MaxTTL + atcdomain.MaxClockSkew)
	for at := revokedAt.Add(IssuerRevocationListRefreshEvery); at.Before(leaves); at = at.Add(IssuerRevocationListRefreshEvery) {
		clock.Set(at)
		built, err := list.Sync(context.Background())
		require.NoError(t, err)
		require.True(t, built, "a list %s old is replaced", IssuerRevocationListRefreshEvery)
		require.True(t, issuerListNames(readIssuerList(t, list.Held()), agent), "the entry is on the list at %s", at)
	}
	clock.Set(leaves.Add(-time.Second))
	agents.revoke(uuid.New(), clock.Now()) // a revocation, so a new list is built now
	built, err = list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	before := readIssuerList(t, list.Held())
	require.True(t, issuerListNames(before, agent), "one second before MaxTTL + MaxClockSkew the entry is still on the list")
	require.Equal(t, 2, before.EntryCount)

	// At MaxTTL + MaxClockSkew it leaves, and it does not come back while the
	// agent stays revoked.
	clock.Set(leaves)
	agents.revoke(uuid.New(), clock.Now())
	built, err = list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	after := readIssuerList(t, list.Held())
	assert.False(t, issuerListNames(after, agent), "at MaxTTL + MaxClockSkew the entry has left the list")
	assert.Equal(t, 2, after.EntryCount)
	_, err = readerAccepts(t, key, list.Held().Body, clock.Now())
	require.NoError(t, err, "the reader accepts the list the entry left")

	clock.Set(leaves.Add(IssuerRevocationListRefreshEvery))
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	assert.False(t, issuerListNames(readIssuerList(t, list.Held()), agent))
}

// Test b at the list: a revocation makes the next list, which holds the agent
// and has a higher number. With no revocation, Sync builds nothing until the
// list held is IssuerRevocationListRefreshEvery old.
func TestIssuerRevocationListIsBuiltOnARevocationAndNearItsEndOnly(t *testing.T) {
	start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	clock := &issuerListClock{now: start}
	agents := newIssuerListAgents(clock.Now)
	key := newIssuerListTestKey(t)
	list, err := NewIssuerRevocationList(agents, key, clock.Now)
	require.NoError(t, err)
	require.Nil(t, list.Held(), "no list is held before the first Sync")

	built, err := list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	empty := list.Held()
	assert.Equal(t, 0, empty.Entries)
	doc := readIssuerList(t, empty)
	assert.Equal(t, "2026-12-04T09:00:00Z", doc.ThisUpdate)
	assert.Equal(t, start.Add(IssuerRevocationListValidity).Format(time.RFC3339), doc.NextUpdate)
	require.Len(t, doc.Signatures, 1)
	assert.Equal(t, key.KeyID, doc.Signatures[0].KeyID)
	assert.Equal(t, "Ed25519", doc.Signatures[0].Algorithm)

	// Nothing changed and the list is young: no new list, however often asked.
	for _, later := range []time.Duration{time.Second, time.Minute, IssuerRevocationListRefreshEvery - time.Second} {
		clock.Set(start.Add(later))
		built, err := list.Sync(context.Background())
		require.NoError(t, err)
		require.False(t, built, "%s after the list was built", later)
		require.Same(t, empty, list.Held())
	}

	// A revocation: the next list holds it and its number is higher.
	agent := uuid.New()
	clock.Set(start.Add(2 * time.Minute))
	agents.revoke(agent, clock.Now())
	built, err = list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	withAgent := list.Held()
	assert.True(t, issuerListNames(readIssuerList(t, withAgent), agent))
	assert.Greater(t, withAgent.Number, empty.Number)
	assert.Equal(t, withAgent.Number, readIssuerList(t, withAgent).Number)
	assert.NotEqual(t, empty.ETag, withAgent.ETag)
	checked, err := readerAccepts(t, key, withAgent.Body, clock.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, checked.Entries)
	assert.True(t, checked.Revoked(domain.BuildAgentDID(agent)))

	// Near its end the list is replaced, with a higher number again. Each of
	// the three lists was built from one numbered read of the store.
	clock.Set(withAgent.ThisUpdate.Add(IssuerRevocationListRefreshEvery))
	built, err = list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	assert.Greater(t, list.Held().Number, withAgent.Number)
	assert.Equal(t, 3, agents.nextReads)

	// Two lists built within one millisecond still have rising numbers.
	agents.revoke(uuid.New(), clock.Now())
	previous := list.Held().Number
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	assert.Greater(t, list.Held().Number, previous)
}

// The reader answers from a held list for CRLMaxStaleAge after a read, and
// until CRLClockSkew after the list's nextUpdate. Whenever a reader reads, the
// list it is given ends at least CRLMaxStaleAge later, so a reader with those
// limits never finds it stale while the server is up, and that holds through
// one whole CRLMaxStaleAge of failed builds.
func TestIssuerRevocationListRhythmKeepsTheReadersListFresh(t *testing.T) {
	t.Parallel()
	assert.GreaterOrEqual(t, IssuerRevocationListValidity-IssuerRevocationListRefreshEvery, 2*infraatc.CRLMaxStaleAge)
	assert.LessOrEqual(t, IssuerRevocationListRefreshEvery, infraatc.CRLMaxStaleAge)

	start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	clock := &issuerListClock{now: start}
	agents := newIssuerListAgents(clock.Now)
	key := newIssuerListTestKey(t)
	list, err := NewIssuerRevocationList(agents, key, clock.Now)
	require.NoError(t, err)

	// Two hours of the server's watch, one Sync each issuerRevocationWatchEvery.
	// The store cannot be read from 09:30 for one CRLMaxStaleAge.
	outage := start.Add(30 * time.Minute)
	for at := start; at.Before(start.Add(2 * time.Hour)); at = at.Add(issuerRevocationWatchEvery) {
		clock.Set(at)
		agents.mu.Lock()
		agents.listErr = nil
		if !at.Before(outage) && at.Before(outage.Add(infraatc.CRLMaxStaleAge)) {
			agents.listErr = errors.New("the store is not reachable")
		}
		agents.mu.Unlock()
		_, _ = list.Sync(context.Background())

		held := list.Held()
		require.NotNil(t, held)
		// A reader that reads now holds the list, and answers from it for
		// CRLMaxStaleAge: the list must not end within that time.
		_, err := readerAccepts(t, key, held.Body, at)
		require.NoError(t, err, "at %s", at)
		require.False(t, held.NextUpdate.Before(at.Add(infraatc.CRLMaxStaleAge)),
			"at %s the list held ends at %s, inside the time a reader answers from it", at, held.NextUpdate)
	}
}

// After a restart the list is built from the store: an agent revoked
// MaxTTL + MaxClockSkew ago or longer is not listed again, and a later one is
// listed with that time. A revoked row that holds no time of revocation is
// listed from the time of the read, never left out.
func TestIssuerRevocationListAfterARestart(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clock := &issuerListClock{now: now}
	agents := newIssuerListAgents(clock.Now)
	old, recent := uuid.New(), uuid.New()
	agents.revoke(old, now.Add(-(atcdomain.MaxTTL + atcdomain.MaxClockSkew)))
	agents.revoke(recent, now.Add(-10*time.Minute))
	list, err := NewIssuerRevocationList(agents, newIssuerListTestKey(t), clock.Now)
	require.NoError(t, err)

	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	doc := readIssuerList(t, list.Held())
	assert.False(t, issuerListNames(doc, old))
	require.True(t, issuerListNames(doc, recent))
	assert.Equal(t, 1, doc.EntryCount)
	assert.Equal(t, "2026-12-04T11:50:00Z", doc.Revocations[0].RevokedAt)

	undated := uuid.New()
	agents.revokeUndated(undated)
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	doc = readIssuerList(t, list.Held())
	assert.True(t, issuerListNames(doc, undated))
	assert.Equal(t, 2, doc.EntryCount)
}

// A store that cannot be read builds no list, and the list held stays.
func TestIssuerRevocationListKeepsTheListHeldWhenTheStoreFails(t *testing.T) {
	clock := &issuerListClock{now: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}
	agents := newIssuerListAgents(clock.Now)
	list, err := NewIssuerRevocationList(agents, newIssuerListTestKey(t), clock.Now)
	require.NoError(t, err)

	agents.listErr = errors.New("the store is not reachable")
	built, err := list.Sync(context.Background())
	require.Error(t, err)
	require.False(t, built)
	require.Nil(t, list.Held())

	agents.listErr = nil
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	held := list.Held()
	require.NotNil(t, held)

	agents.listErr = errors.New("the store is not reachable")
	clock.Set(clock.Now().Add(IssuerRevocationListRefreshEvery))
	_, err = list.Sync(context.Background())
	require.Error(t, err)
	assert.Same(t, held, list.Held())

	_, err = NewIssuerRevocationList(nil, newIssuerListTestKey(t), nil)
	require.Error(t, err)
	_, err = NewIssuerRevocationList(agents, nil, nil)
	require.Error(t, err)
}
