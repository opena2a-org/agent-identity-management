package application

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"log"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

// issuerListLog collects what the list logs during one test.
type issuerListLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *issuerListLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *issuerListLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// lines returns how many lines logged hold text.
func (l *issuerListLog) lines(text string) int {
	return strings.Count(l.String(), text)
}

// requireNoIssuerKeyMaterial fails when text holds the seed or the private
// key of key, as hex or as base64. Its message names what was found and
// prints lengths, never the text.
func requireNoIssuerKeyMaterial(t *testing.T, key *crypto.SigningKey, what, text string) {
	t.Helper()
	private := key.PrivateKey()
	for name, secret := range map[string][]byte{"seed": private.Seed(), "private key": private} {
		for encoding, encoded := range map[string]string{
			"hex":                 hex.EncodeToString(secret),
			"upper-case hex":      strings.ToUpper(hex.EncodeToString(secret)),
			"base64":              base64.StdEncoding.EncodeToString(secret),
			"unpadded base64":     base64.RawStdEncoding.EncodeToString(secret),
			"URL base64":          base64.URLEncoding.EncodeToString(secret),
			"unpadded URL base64": base64.RawURLEncoding.EncodeToString(secret),
		} {
			if strings.Contains(text, encoded) {
				t.Errorf("%s (%d bytes) holds the %s as %s (%d bytes)", what, len(text), name, encoding, len(encoded))
			}
		}
	}
}

// captureIssuerListLog sends the log to a buffer for the test and, when the
// test ends, checks that nothing logged holds key material of key.
func captureIssuerListLog(t *testing.T, key *crypto.SigningKey) *issuerListLog {
	t.Helper()
	logged := &issuerListLog{}
	log.SetOutput(logged)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		requireNoIssuerKeyMaterial(t, key, "the log", logged.String())
	})
	return logged
}

// The store's clock and the server's clock are 10 minutes apart, in each
// direction. An agent is revoked at T by the store's clock. Its entry is on
// every list until the store's clock reads T + IssuerRevocationEntryLife, and
// on none from then on: the server's clock has no part in it.
func TestIssuerRevocationEntryLeavesByTheStoresClock(t *testing.T) {
	for name, serverAhead := range map[string]time.Duration{
		"the server's clock is 10 minutes ahead of the store's": 10 * time.Minute,
		"the server's clock is 10 minutes behind the store's":   -10 * time.Minute,
	} {
		t.Run(name, func(t *testing.T) {
			revokedAt := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
			storeClock := &issuerListClock{now: revokedAt}
			serverClock := &issuerListClock{now: revokedAt.Add(serverAhead)}
			setClocks := func(storeTime time.Time) {
				storeClock.Set(storeTime)
				serverClock.Set(storeTime.Add(serverAhead))
			}
			agents := newIssuerListAgents(storeClock.Now)
			key := newIssuerListTestKey(t)
			captureIssuerListLog(t, key)
			list, err := NewIssuerRevocationList(agents, key, serverClock.Now)
			require.NoError(t, err)

			agent := uuid.New()
			agents.revoke(agent, revokedAt)
			leaves := revokedAt.Add(IssuerRevocationEntryLife)
			for at := revokedAt; at.Before(leaves); at = at.Add(time.Minute) {
				setClocks(at)
				_, err := list.Sync(context.Background())
				require.NoError(t, err)
				require.True(t, issuerListNames(readIssuerList(t, list.Held()), agent),
					"the entry is on the list when the store's clock reads %s", at.Format(time.RFC3339))
			}
			setClocks(leaves.Add(-time.Second))
			_, err = list.Sync(context.Background())
			require.NoError(t, err)
			require.True(t, issuerListNames(readIssuerList(t, list.Held()), agent),
				"one second before the entry life ends by the store's clock the entry is on the list")
			_, err = readerAccepts(t, key, list.Held().Body, serverClock.Now())
			require.NoError(t, err)

			setClocks(leaves)
			built, err := list.Sync(context.Background())
			require.NoError(t, err)
			require.True(t, built, "the entry leaving is a new list")
			assert.False(t, issuerListNames(readIssuerList(t, list.Held()), agent),
				"when the entry life has passed by the store's clock the entry has left the list")
			assert.Equal(t, 0, list.Held().Entries)

			setClocks(leaves.Add(IssuerRevocationListRefreshEvery))
			_, err = list.Sync(context.Background())
			require.NoError(t, err)
			assert.False(t, issuerListNames(readIssuerList(t, list.Held()), agent))
		})
	}
}

// A store that does not answer: Sync returns an error within the deadline of
// its read, the list held stays, and the next Sync runs.
func TestIssuerRevocationSyncEndsWithinItsDeadlineWhenTheStoreDoesNotAnswer(t *testing.T) {
	require.Less(t, issuerRevocationQueryTimeout, issuerRevocationWatchEvery)
	assert.Equal(t, 3*time.Second, issuerRevocationQueryTimeout)

	clock := &issuerListClock{now: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}
	agents := newIssuerListAgents(clock.Now)
	key := newIssuerListTestKey(t)
	captureIssuerListLog(t, key)
	list, err := NewIssuerRevocationList(agents, key, clock.Now)
	require.NoError(t, err)
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	held := list.Held()
	require.NotNil(t, held)

	hang := make(chan struct{})
	agents.mu.Lock()
	agents.hang = hang
	agents.mu.Unlock()
	agents.revoke(uuid.New(), clock.Now())

	started := time.Now()
	built, err := list.Sync(context.Background())
	took := time.Since(started)
	require.Error(t, err)
	require.False(t, built)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.GreaterOrEqual(t, took, issuerRevocationQueryTimeout)
	assert.Less(t, took, issuerRevocationQueryTimeout+time.Second, "Sync returns at the deadline of one read")
	assert.Same(t, held, list.Held(), "the list held stays")
	requireNoIssuerKeyMaterial(t, key, "the error text", err.Error())

	// The store answers again: the next Sync runs and builds the list.
	agents.mu.Lock()
	agents.hang = nil
	agents.mu.Unlock()
	close(hang)
	built, err = list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	assert.Equal(t, 1, list.Held().Entries)
	assert.Greater(t, list.Held().Number, held.Number)
}

// 50,000 agents were revoked and 3 of them within the entry life. The list
// has 3 entries, built from one read of the live agents and one numbered
// read, and the list object holds nothing for the other agents: its only
// state besides the list held is a flag.
func TestIssuerRevocationListReadsAndKeepsOnlyTheLiveEntries(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clock := &issuerListClock{now: now}
	agents := newIssuerListAgents(clock.Now)
	for i := 0; i < 50_000-3; i++ {
		agents.revoke(uuid.New(), now.Add(-IssuerRevocationEntryLife-time.Duration(i)*time.Second))
	}
	alive := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	for i, id := range alive {
		agents.revoke(id, now.Add(-time.Duration(i+1)*time.Minute))
	}
	key := newIssuerListTestKey(t)
	captureIssuerListLog(t, key)
	list, err := NewIssuerRevocationList(agents, key, clock.Now)
	require.NoError(t, err)

	built, err := list.Sync(context.Background())
	require.NoError(t, err)
	require.True(t, built)
	doc := readIssuerList(t, list.Held())
	assert.Equal(t, 3, doc.EntryCount)
	require.Len(t, doc.Revocations, 3)
	for _, id := range alive {
		assert.True(t, issuerListNames(doc, id))
	}
	assert.Equal(t, 1, agents.liveReads, "one read of the live agents")
	assert.Equal(t, 1, agents.nextReads, "one numbered read for the list built")
	assert.Less(t, len(list.Held().Body), 1024, "the body holds the 3 entries only")

	// The reader's two methods are the only reads there are: none takes an
	// agent's id.
	reader := reflect.TypeOf((*RevokedAgentReader)(nil)).Elem()
	require.Equal(t, 2, reader.NumMethod())
	for i := 0; i < reader.NumMethod(); i++ {
		method := reader.Method(i)
		for in := 0; in < method.Type.NumIn(); in++ {
			assert.NotEqual(t, reflect.TypeOf(uuid.UUID{}), method.Type.In(in), "%s takes no agent id", method.Name)
		}
	}
	// The list object has no field that could hold a record per agent, and
	// the list held has none besides the body it serves.
	for _, holder := range []reflect.Type{reflect.TypeOf(IssuerRevocationList{}), reflect.TypeOf(SignedRevocationList{})} {
		for i := 0; i < holder.NumField(); i++ {
			field := holder.Field(i)
			if holder.Name() == "SignedRevocationList" && field.Name == "Body" {
				continue
			}
			assert.NotContains(t, []reflect.Kind{reflect.Map, reflect.Slice, reflect.Chan}, field.Type.Kind(),
				"%s.%s", holder.Name(), field.Name)
		}
	}
}

// With 10,000 live entries the list is within the list client's bound. With
// 10,001 it is over: the list still holds all 10,001, State says
// overReaderBound, and one line is logged when the list goes over and one
// when it is under again, however many lists are built in between.
func TestIssuerRevocationListOverTheReadersBoundIsServedWholeAndSaysSo(t *testing.T) {
	const overLine = "over the list client's bound"
	const underLine = "within the list client's bound again"
	require.Equal(t, 10_000, infraatc.MaxRevocationListEntries)

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clock := &issuerListClock{now: now}
	agents := newIssuerListAgents(clock.Now)
	key := newIssuerListTestKey(t)
	logged := captureIssuerListLog(t, key)
	list, err := NewIssuerRevocationList(agents, key, clock.Now)
	require.NoError(t, err)

	ok, word := list.State()
	assert.False(t, ok)
	assert.Equal(t, "noList", word)

	for i := 0; i < infraatc.MaxRevocationListEntries; i++ {
		agents.revoke(uuid.New(), now)
	}
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	atBound := list.Held()
	assert.Equal(t, infraatc.MaxRevocationListEntries, atBound.Entries)
	assert.False(t, atBound.OverReaderBound)
	ok, word = list.State()
	assert.True(t, ok)
	assert.Empty(t, word)
	checked, err := readerAccepts(t, key, atBound.Body, clock.Now())
	require.NoError(t, err, "the list client accepts a list of 10,000 entries")
	assert.Equal(t, infraatc.MaxRevocationListEntries, checked.Entries)
	assert.Equal(t, 0, logged.lines(overLine))

	oneMore := uuid.New()
	agents.revoke(oneMore, now)
	for build := 0; build < 3; build++ {
		clock.Set(clock.Now().Add(IssuerRevocationListRefreshEvery))
		built, err := list.Sync(context.Background())
		require.NoError(t, err)
		require.True(t, built)
		over := list.Held()
		assert.True(t, over.OverReaderBound)
		assert.Equal(t, infraatc.MaxRevocationListEntries+1, over.Entries)
		doc := readIssuerList(t, over)
		assert.Equal(t, infraatc.MaxRevocationListEntries+1, doc.EntryCount)
		assert.Len(t, doc.Revocations, infraatc.MaxRevocationListEntries+1, "no entry is left out")
		ok, word = list.State()
		assert.False(t, ok)
		assert.Equal(t, "overReaderBound", word)
	}
	_, err = readerAccepts(t, key, list.Held().Body, clock.Now())
	require.Error(t, err, "the list client refuses 10,001 entries: that is what the state says")
	requireNoIssuerKeyMaterial(t, key, "the reader's error text", err.Error())
	assert.Equal(t, 1, logged.lines(overLine), "one line over three builds")
	assert.Equal(t, 0, logged.lines(underLine))

	// One entry leaves: under the bound again, and one line says so.
	agents.mu.Lock()
	delete(agents.revoked, oneMore)
	agents.mu.Unlock()
	for build := 0; build < 2; build++ {
		clock.Set(clock.Now().Add(IssuerRevocationListRefreshEvery))
		_, err = list.Sync(context.Background())
		require.NoError(t, err)
	}
	assert.False(t, list.Held().OverReaderBound)
	ok, _ = list.State()
	assert.True(t, ok)
	assert.Equal(t, 1, logged.lines(overLine))
	assert.Equal(t, 1, logged.lines(underLine), "one line when it is under again")
}

// The number comes from the store. A second list object on the same store,
// with its clock one hour behind, and two list objects building in turn all
// get rising numbers: none repeats and none is below one given before.
func TestIssuerRevocationListNumberRisesAcrossListObjectsAndClocks(t *testing.T) {
	start := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	storeClock := &issuerListClock{now: start}
	agents := newIssuerListAgents(storeClock.Now)
	key := newIssuerListTestKey(t)
	captureIssuerListLog(t, key)

	firstClock := &issuerListClock{now: start}
	first, err := NewIssuerRevocationList(agents, key, firstClock.Now)
	require.NoError(t, err)
	_, err = first.Sync(context.Background())
	require.NoError(t, err)
	last := first.Held().Number

	// A restart with the server's clock set back one hour.
	secondClock := &issuerListClock{now: start.Add(-time.Hour)}
	second, err := NewIssuerRevocationList(agents, key, secondClock.Now)
	require.NoError(t, err)
	_, err = second.Sync(context.Background())
	require.NoError(t, err)
	require.Greater(t, second.Held().Number, last, "the list built after the clock went back has a higher number")
	last = second.Held().Number

	// Two servers on one store, building in turn.
	seen := map[int64]bool{first.Held().Number: true, last: true}
	for turn := 0; turn < 20; turn++ {
		list := first
		if turn%2 == 1 {
			list = second
		}
		agents.revoke(uuid.New(), storeClock.Now())
		built, err := list.Sync(context.Background())
		require.NoError(t, err)
		require.True(t, built)
		number := list.Held().Number
		require.Greater(t, number, last, "turn %d", turn)
		require.False(t, seen[number], "turn %d: the number repeats", turn)
		assert.Equal(t, number, readIssuerList(t, list.Held()).Number)
		seen[number] = true
		last = number
	}
}

// revokedAt is the stored time rounded up to the whole minute, in UTC with
// Z: never before the stored time and less than one minute after it.
func TestIssuerRevocationEntryRevokedAtIsTheStoredTimeRoundedUpToTheMinute(t *testing.T) {
	minute := time.Date(2026, 12, 4, 9, 7, 0, 0, time.UTC)
	assert.Equal(t, "2026-12-04T09:07:00Z", issuerRevokedAtText(minute))
	assert.Equal(t, "2026-12-04T09:08:00Z", issuerRevokedAtText(minute.Add(time.Nanosecond)))
	assert.Equal(t, "2026-12-04T09:08:00Z", issuerRevokedAtText(minute.Add(59*time.Second+999*time.Millisecond)))
	assert.Equal(t, "2026-12-04T09:08:00Z", issuerRevokedAtText(minute.Add(time.Minute).In(time.FixedZone("east", 5*3600+1800))))

	for _, stored := range []time.Time{
		minute,
		minute.Add(time.Microsecond),
		minute.Add(29 * time.Second),
		minute.Add(30*time.Second + 500*time.Millisecond),
		minute.Add(time.Minute - time.Nanosecond),
		time.Date(2026, 12, 31, 23, 59, 59, 1, time.UTC),
		time.Date(2026, 12, 4, 2, 15, 44, 123456000, time.FixedZone("west", -7*3600)),
	} {
		text := issuerRevokedAtText(stored)
		require.True(t, strings.HasSuffix(text, ":00Z"), "%s is a whole minute in UTC", text)
		written, err := time.Parse(time.RFC3339, text)
		require.NoError(t, err)
		assert.False(t, written.Before(stored), "%s is not before %s", text, stored)
		assert.Less(t, written.Sub(stored), time.Minute, "%s is less than one minute after %s", text, stored)
	}

	// On a list: the entry of an agent revoked at 09:07:21.5 reads 09:08.
	clock := &issuerListClock{now: minute.Add(5 * time.Minute)}
	agents := newIssuerListAgents(clock.Now)
	key := newIssuerListTestKey(t)
	captureIssuerListLog(t, key)
	list, err := NewIssuerRevocationList(agents, key, clock.Now)
	require.NoError(t, err)
	agents.revoke(uuid.New(), minute.Add(21*time.Second+500*time.Millisecond))
	_, err = list.Sync(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "2026-12-04T09:08:00Z", readIssuerList(t, list.Held()).Revocations[0].RevokedAt)
}

// The signed bytes are the canonical form for every character: values that
// hold <, & and U+2028 are written as those characters, the list client
// accepts the list, and it refuses the list with one byte changed.
func TestIssuerRevocationSignedBytesAreTheCanonicalFormForEveryCharacter(t *testing.T) {
	key := newIssuerListTestKey(t)
	captureIssuerListLog(t, key)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	thisUpdate := now.Format(time.RFC3339)
	nextUpdate := now.Add(IssuerRevocationListValidity).Format(time.RFC3339)
	entries := []issuerRevocationEntry{
		{AgentDID: "did:example:a<b&c\u2028d", Reason: "a < b && c\u2028\u2029 \"quoted\" \\ \t", RevokedAt: "2026-12-04T11:00:00Z"},
		{AgentDID: domain.BuildAgentDID(uuid.New()), Reason: issuerRevocationReason, RevokedAt: "2026-12-04T11:30:00Z"},
	}

	signed := issuerRevocationSignedBytes(7, nextUpdate, entries, thisUpdate)
	assert.True(t, bytes.HasPrefix(signed, []byte(`{"crlNumber":7,"entryCount":2,"nextUpdate":"`+nextUpdate+`","revocations":[{"agentDid":"did:example:a<b&c`+"\u2028"+`d","reason":"a < b && c`)),
		"the signed bytes (%d) start with the members in canonical order and the characters as they are", len(signed))
	assert.True(t, bytes.HasSuffix(signed, []byte(`"}],"thisUpdate":"`+thisUpdate+`"}`)))
	assert.NotContains(t, string(signed), `\u003c`, "< is written as it is, not as an escape")
	assert.NotContains(t, string(signed), `\u0026`, "& is written as it is, not as an escape")
	assert.NotContains(t, string(signed), `\u2028`, "U+2028 is written as its UTF-8 bytes, not as an escape")
	assert.Contains(t, string(signed), "a<b&c\u2028d")
	assert.Contains(t, string(signed), `\"quoted\" \\ \t`)

	body := issuerRevocationSignedBody(key, 7, nextUpdate, entries, thisUpdate)
	requireNoIssuerKeyMaterial(t, key, "the list body", string(body))
	checked, err := readerAccepts(t, key, body, now)
	require.NoError(t, err, "the list client accepts the list")
	assert.Equal(t, 2, checked.Entries)
	assert.True(t, checked.Revoked("did:example:a<b&c\u2028d"))

	at := bytes.Index(body, []byte("a<b&c"))
	require.Positive(t, at)
	changed := append([]byte(nil), body...)
	changed[at+1] = '>'
	_, err = readerAccepts(t, key, changed, now)
	require.Error(t, err, "the list client refuses the list with one byte changed")
	requireNoIssuerKeyMaterial(t, key, "the reader's error text", err.Error())
}
