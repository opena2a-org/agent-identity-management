package application

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	atcdomain "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/atc"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

// IssuerRevocationEntryLife is how long an entry stays on the issuer's signed
// revocation list after the agent was revoked, or was deleted without having
// been revoked: the longest life of a
// credential the verifier accepts (atcdomain.MaxTTL) plus the clock allowance
// it grants (atcdomain.MaxClockSkew). After that no credential signed before
// the revocation still verifies, and the entry leaves the list. Both values
// are the verifier's own constants; this sum is typed nowhere else.
const IssuerRevocationEntryLife = atcdomain.MaxTTL + atcdomain.MaxClockSkew

// DeletedAgentEntrySweepAge is the age at which the hourly cleanup removes a
// deleted agent's entry from deleted_agent_revocations: two entry lives. The
// list reads an entry for one entry life, so the sweep leaves a margin of one
// more and removes no entry the list still reads.
const DeletedAgentEntrySweepAge = 2 * IssuerRevocationEntryLife

// DeletedAgentEntrySweeper deletes the entries of deleted agents that are
// older than olderThan by the store's own clock, and returns how many.
// repository.IssuerRevocationListRepository implements it.
type DeletedAgentEntrySweeper interface {
	SweepDeletedAgentEntries(ctx context.Context, olderThan time.Duration) (int64, error)
}

// SweepDeletedAgentEntries removes from store the entries of deleted agents
// that are older than DeletedAgentEntrySweepAge, and returns how many it
// removed.
func SweepDeletedAgentEntries(ctx context.Context, store DeletedAgentEntrySweeper) (int64, error) {
	return store.SweepDeletedAgentEntries(ctx, DeletedAgentEntrySweepAge)
}

// The rhythm of the list, chosen from the limits of the reader in
// infrastructure/atc/crl_client.go. That reader answers from a held list for
// CRLMaxStaleAge after it read it, and until CRLClockSkew after the list's
// nextUpdate.
const (
	// IssuerRevocationListRefreshEvery is how long after its thisUpdate the
	// held list is replaced by a new one when no revocation replaced it
	// sooner.
	IssuerRevocationListRefreshEvery = infraatc.CRLMaxStaleAge

	// IssuerRevocationListValidity is nextUpdate less thisUpdate. A list is
	// replaced IssuerRevocationListRefreshEvery after its thisUpdate, so the
	// list a reader is given ends at least two CRLMaxStaleAge after the read,
	// twice as long as the reader answers from one read, and a build that
	// fails has one CRLMaxStaleAge of retries before that margin is used.
	IssuerRevocationListValidity = 3 * infraatc.CRLMaxStaleAge

	// issuerRevocationWatchEvery is how often Run reads the live revoked
	// agents of the store. A revocation is on a new list at most this long
	// after it is stored, by this server or by another one on the same store.
	issuerRevocationWatchEvery = 5 * time.Second

	// issuerRevocationQueryTimeout is the deadline of each read of the store
	// a Sync makes: the read of the live revoked agents, and the numbered
	// read a build is made from. It is below issuerRevocationWatchEvery, so a
	// read that does not answer has ended before Run's next tick.
	issuerRevocationQueryTimeout = 3 * time.Second

	// issuerRevocationReason is the only reason an entry carries, as on
	// GET /api/v1/revocations.
	issuerRevocationReason = "revoked"
)

// The reason words IssuerRevocationList.State returns for a list that is not
// ok. GET /health/ready prints them as the reason of issuerRevocationList.
const (
	// IssuerRevocationStateNoList: no list has been built yet.
	IssuerRevocationStateNoList = "noList"
	// IssuerRevocationStateOverReaderBound: the list held has more entries, or
	// a longer body, than the list client accepts.
	IssuerRevocationStateOverReaderBound = "overReaderBound"
)

// RevokedAgentReader reads what the list is built from. Both methods compare
// revoked_at with the store's own clock: life is IssuerRevocationEntryLife,
// and an agent revoked life ago or longer by that clock is not returned.
type RevokedAgentReader interface {
	// LiveRevoked returns the revoked agents whose entry is still alive,
	// ordered by the time of the revocation and then by id.
	LiveRevoked(ctx context.Context, life time.Duration) ([]domain.RevokedAgent, error)
	// NextList returns the number of the next list, higher than every number
	// it returned before to any server on the store, and the live revoked
	// agents as read after that number was taken.
	NextList(ctx context.Context, life time.Duration) (int64, []domain.RevokedAgent, error)
}

// SignedRevocationList is a list IssuerRevocationList built and signed.
type SignedRevocationList struct {
	// Body is the JSON text served: crlNumber, entryCount, nextUpdate,
	// revocations, thisUpdate and signatures.
	Body []byte
	// ETag is a quoted hash of Body.
	ETag string
	// Number rises with every new list.
	Number     int64
	ThisUpdate time.Time
	NextUpdate time.Time
	// Entries is the number of entries of revocations.
	Entries int
	// OverReaderBound is true for a list with more entries than
	// infraatc.MaxRevocationListEntries or a body longer than
	// infraatc.MaxRevocationListBytes. Such a list is whole: no entry is left
	// out of it.
	OverReaderBound bool

	// live is a hash of the live revoked agents the list was built from: the
	// id and the time of each, in the store's order.
	live [sha256.Size]byte
}

// IssuerRevocationList builds, signs and holds the revocation list of this
// server's own issuer, in the form the list client in
// infrastructure/atc/crl_client.go holds. A list is built by Sync and by
// nothing else: when the live revoked agents of the store are not those of
// the list held, and when the list held is IssuerRevocationListRefreshEvery
// old. Held reads the list held and builds nothing.
//
// An entry names the agent by its DID (domain.BuildAgentDID) and stays for
// IssuerRevocationEntryLife after the agent's revoked_at. The store writes
// revoked_at with its own clock and compares it with that same clock: the
// store returns the agents whose entry is alive, and every one it returns is
// on the list. This server's clock decides thisUpdate, nextUpdate and the age
// at which a list is replaced, and nothing else.
//
// Between builds the object holds the list and one hash of the agents it was
// built from. It holds no record of an agent.
type IssuerRevocationList struct {
	agents RevokedAgentReader
	key    *crypto.SigningKey
	now    func() time.Time

	// mu serializes Sync and guards over.
	mu sync.Mutex
	// over is the OverReaderBound of the last list built.
	over bool

	held atomic.Pointer[SignedRevocationList]
}

// NewIssuerRevocationList returns a list of the revoked agents of agents,
// signed by key, the issuer's Ed25519 key. A nil now is time.Now.
func NewIssuerRevocationList(agents RevokedAgentReader, key *crypto.SigningKey, now func() time.Time) (*IssuerRevocationList, error) {
	if agents == nil {
		return nil, errors.New("the issuer's revocation list needs the agent store")
	}
	if key == nil {
		return nil, errors.New("the issuer's revocation list needs the issuer's signing key")
	}
	if now == nil {
		now = time.Now
	}
	return &IssuerRevocationList{agents: agents, key: key, now: now}, nil
}

// Held returns the list held, or nil when none has been built.
func (l *IssuerRevocationList) Held() *SignedRevocationList {
	return l.held.Load()
}

// State reports whether a list is held that the list client accepts by its
// bounds. When it is not, the second value is one fixed word:
// IssuerRevocationStateNoList or IssuerRevocationStateOverReaderBound.
func (l *IssuerRevocationList) State() (bool, string) {
	held := l.held.Load()
	switch {
	case held == nil:
		return false, IssuerRevocationStateNoList
	case held.OverReaderBound:
		return false, IssuerRevocationStateOverReaderBound
	}
	return true, ""
}

// Sync reads the live revoked agents of the store and builds and signs a new
// list when none is held, when those agents are not the ones of the list
// held, or when the list held is IssuerRevocationListRefreshEvery old. It
// reports whether it built one. Each read of the store ends within
// issuerRevocationQueryTimeout. After an error the list held stays.
func (l *IssuerRevocationList) Sync(ctx context.Context) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	live, err := issuerRevocationRead(ctx, func(ctx context.Context) ([]domain.RevokedAgent, error) {
		return l.agents.LiveRevoked(ctx, IssuerRevocationEntryLife)
	})
	if err != nil {
		return false, fmt.Errorf("reading the revoked agents: %w", err)
	}
	held := l.held.Load()
	if held != nil && l.now().Before(held.ThisUpdate.Add(IssuerRevocationListRefreshEvery)) && held.live == hashRevokedAgents(live) {
		return false, nil
	}

	next, err := issuerRevocationRead(ctx, func(ctx context.Context) (numberedRevokedAgents, error) {
		number, agents, err := l.agents.NextList(ctx, IssuerRevocationEntryLife)
		return numberedRevokedAgents{number: number, agents: agents}, err
	})
	if err != nil {
		return false, fmt.Errorf("reading the next list: %w", err)
	}
	list := l.build(next.number, next.agents, l.now())
	l.held.Store(list)
	if list.OverReaderBound != l.over {
		l.over = list.OverReaderBound
		if l.over {
			log.Printf("Issuer revocation list: over the list client's bound (%d entries, %d bytes; the bound is %d entries, %d bytes). It is served whole.",
				list.Entries, len(list.Body), infraatc.MaxRevocationListEntries, infraatc.MaxRevocationListBytes)
		} else {
			log.Printf("Issuer revocation list: within the list client's bound again (%d entries, %d bytes)", list.Entries, len(list.Body))
		}
	}
	return true, nil
}

// numberedRevokedAgents is what RevokedAgentReader.NextList returns.
type numberedRevokedAgents struct {
	number int64
	agents []domain.RevokedAgent
}

// issuerRevocationRead runs one read of the store under a deadline of
// issuerRevocationQueryTimeout and returns when the deadline passes, also
// when the read has not returned by then.
func issuerRevocationRead[T any](parent context.Context, read func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(parent, issuerRevocationQueryTimeout)
	defer cancel()

	type answer struct {
		value T
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		value, err := read(ctx)
		done <- answer{value: value, err: err}
	}()
	select {
	case a := <-done:
		return a.value, a.err
	case <-ctx.Done():
		var none T
		return none, fmt.Errorf("no answer within %s: %w", issuerRevocationQueryTimeout, ctx.Err())
	}
}

// hashRevokedAgents hashes the id and the time of each agent, in order.
func hashRevokedAgents(agents []domain.RevokedAgent) [sha256.Size]byte {
	h := sha256.New()
	var at [8]byte
	for _, agent := range agents {
		h.Write(agent.ID[:])
		binary.BigEndian.PutUint64(at[:], uint64(agent.RevokedAt.UnixNano()))
		h.Write(at[:])
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

// issuerRevocationEntry is one entry of revocations.
type issuerRevocationEntry struct {
	AgentDID  string
	Reason    string
	RevokedAt string
}

// issuerRevokedAtText is an entry's revokedAt: the stored time of the
// revocation rounded up to the whole minute, in UTC with Z. It is never
// before the stored time and less than one minute after it. Nothing reads it
// back to decide when the entry leaves; the store decides that from the
// stored time.
func issuerRevokedAtText(revokedAt time.Time) string {
	minute := revokedAt.UTC().Truncate(time.Minute)
	if minute.Before(revokedAt) {
		minute = minute.Add(time.Minute)
	}
	return minute.Format(time.RFC3339)
}

// issuerRevocationSignedBytes writes the bytes the signature covers: the list
// without signatures in the canonical form (RFC 8785). The members are
// written in the canonical order, which for these names is the order below,
// integers as their digits, and strings by infraatc.AppendCanonicalString.
func issuerRevocationSignedBytes(number int64, nextUpdate string, entries []issuerRevocationEntry, thisUpdate string) []byte {
	out := make([]byte, 0, 160+len(entries)*128)
	out = append(out, `{"crlNumber":`...)
	out = strconv.AppendInt(out, number, 10)
	out = append(out, `,"entryCount":`...)
	out = strconv.AppendInt(out, int64(len(entries)), 10)
	out = append(out, `,"nextUpdate":`...)
	out = infraatc.AppendCanonicalString(out, nextUpdate)
	out = append(out, `,"revocations":[`...)
	for i, entry := range entries {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, `{"agentDid":`...)
		out = infraatc.AppendCanonicalString(out, entry.AgentDID)
		out = append(out, `,"reason":`...)
		out = infraatc.AppendCanonicalString(out, entry.Reason)
		out = append(out, `,"revokedAt":`...)
		out = infraatc.AppendCanonicalString(out, entry.RevokedAt)
		out = append(out, '}')
	}
	out = append(out, `],"thisUpdate":`...)
	out = infraatc.AppendCanonicalString(out, thisUpdate)
	return append(out, '}')
}

// issuerRevocationSignedBody signs the list and returns the body served: the
// signed members, then signatures with one signature by key.
//
// The algorithm is named here and nowhere else in this file:
// infraatc.CRLAlgorithmEd25519, the signature crypto.SigningKey.Sign makes.
// To replace it, sign with the new key type here and write its name; the
// list client picks the check by the name each signature carries.
func issuerRevocationSignedBody(key *crypto.SigningKey, number int64, nextUpdate string, entries []issuerRevocationEntry, thisUpdate string) []byte {
	signed := issuerRevocationSignedBytes(number, nextUpdate, entries, thisUpdate)
	signature := base64.StdEncoding.EncodeToString(key.Sign(signed))

	body := make([]byte, 0, len(signed)+len(signature)+len(key.KeyID)+64)
	body = append(body, signed[:len(signed)-1]...)
	body = append(body, `,"signatures":[{"keyId":`...)
	body = infraatc.AppendCanonicalString(body, key.KeyID)
	body = append(body, `,"algorithm":`...)
	body = infraatc.AppendCanonicalString(body, infraatc.CRLAlgorithmEd25519)
	body = append(body, `,"value":`...)
	body = infraatc.AppendCanonicalString(body, signature)
	return append(body, `}]}`...)
}

// build builds and signs list number of agents, the live revoked agents the
// store returned. Every agent is an entry: no entry is left out for the time
// on this server's clock or for the size of the list. now is this server's
// clock and sets thisUpdate and nextUpdate only.
func (l *IssuerRevocationList) build(number int64, agents []domain.RevokedAgent, now time.Time) *SignedRevocationList {
	entries := make([]issuerRevocationEntry, 0, len(agents))
	for _, agent := range agents {
		entries = append(entries, issuerRevocationEntry{
			AgentDID:  domain.BuildAgentDID(agent.ID),
			Reason:    issuerRevocationReason,
			RevokedAt: issuerRevokedAtText(agent.RevokedAt),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].RevokedAt != entries[j].RevokedAt {
			return entries[i].RevokedAt < entries[j].RevokedAt
		}
		return entries[i].AgentDID < entries[j].AgentDID
	})

	thisUpdate := now.UTC().Truncate(time.Second)
	nextUpdate := thisUpdate.Add(IssuerRevocationListValidity)
	body := issuerRevocationSignedBody(l.key, number, nextUpdate.Format(time.RFC3339), entries, thisUpdate.Format(time.RFC3339))
	sum := sha256.Sum256(body)
	return &SignedRevocationList{
		Body:            body,
		ETag:            `"` + hex.EncodeToString(sum[:]) + `"`,
		Number:          number,
		ThisUpdate:      thisUpdate,
		NextUpdate:      nextUpdate,
		Entries:         len(entries),
		OverReaderBound: len(entries) > infraatc.MaxRevocationListEntries || len(body) > infraatc.MaxRevocationListBytes,
		live:            hashRevokedAgents(agents),
	}
}

// Run calls Sync every issuerRevocationWatchEvery until ctx is done. It logs
// a line when a Sync fails after one that did not, and when one succeeds
// after one that failed. No request waits for it.
func (l *IssuerRevocationList) Run(ctx context.Context) {
	ticker := time.NewTicker(issuerRevocationWatchEvery)
	defer ticker.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		_, err := l.Sync(ctx)
		switch {
		case err != nil && ctx.Err() != nil:
			return
		case err != nil && !failing:
			log.Printf("Issuer revocation list: not rebuilt, the list held stays: %v", err)
		case err == nil && failing:
			log.Print("Issuer revocation list: rebuilt again")
		}
		failing = err != nil
	}
}
