package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	atcdomain "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/atc"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

// IssuerRevocationEntryLife is how long an entry stays on the issuer's signed
// revocation list after the agent was revoked: the longest life of a
// credential the verifier accepts (atcdomain.MaxTTL) plus the clock allowance
// it grants (atcdomain.MaxClockSkew). After that no credential signed before
// the revocation still verifies, and the entry leaves the list. Both values
// are the verifier's own constants; this sum is typed nowhere else.
const IssuerRevocationEntryLife = atcdomain.MaxTTL + atcdomain.MaxClockSkew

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

	// issuerRevocationWatchEvery is how often Run reads the revoked agents of
	// the store. A revocation is on a new list at most this long after it is
	// stored, by this server or by another one on the same store.
	issuerRevocationWatchEvery = 5 * time.Second

	// issuerRevocationPageSize bounds one read of revoked agent ids.
	issuerRevocationPageSize = 500

	// issuerRevocationReason is the only reason an entry carries, as on
	// GET /api/v1/revocations.
	issuerRevocationReason = "revoked"
)

// RevokedAgentReader reads the revoked agents the list is built from.
type RevokedAgentReader interface {
	// ListRevokedIDs returns one page of revoked agent ids.
	ListRevokedIDs(limit, offset int) ([]uuid.UUID, error)
	// GetByID reads one agent.
	GetByID(id uuid.UUID) (*domain.Agent, error)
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

	// revoked is the revoked agent ids of the store when the list was built,
	// sorted.
	revoked []uuid.UUID
}

// IssuerRevocationList builds, signs and holds the revocation list of this
// server's own issuer, in the form the list client in
// infrastructure/atc/crl_client.go holds. A list is built by Sync and by
// nothing else: when the revoked agents of the store are not those of the
// list held, and when the list held is IssuerRevocationListRefreshEvery old.
// Held reads the list held and builds nothing.
//
// An entry names the agent by its DID (domain.BuildAgentDID) and stays for
// IssuerRevocationEntryLife. The store has no column for the time of a
// revocation, so an entry's revokedAt is the agent row's updated_at as first
// read after the revocation, or the time of that read when updated_at is
// later or cannot be read. A revocation writes updated_at, and no later write
// moves it back, so revokedAt is never before the revocation and an entry
// never leaves early; a later write to the row before the first read can keep
// an entry longer.
type IssuerRevocationList struct {
	agents RevokedAgentReader
	key    *crypto.SigningKey
	now    func() time.Time

	// mu serializes Sync and guards revokedAt, left and number.
	mu sync.Mutex
	// revokedAt holds the revokedAt of each revoked agent whose entry is on
	// the list.
	revokedAt map[uuid.UUID]time.Time
	// left holds each revoked agent whose entry has left the list.
	left map[uuid.UUID]struct{}
	// number is the Number of the last list built.
	number int64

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
	return &IssuerRevocationList{
		agents:    agents,
		key:       key,
		now:       now,
		revokedAt: map[uuid.UUID]time.Time{},
		left:      map[uuid.UUID]struct{}{},
	}, nil
}

// Held returns the list held, or nil when none has been built.
func (l *IssuerRevocationList) Held() *SignedRevocationList {
	return l.held.Load()
}

// Sync reads the revoked agents of the store and builds and signs a new list
// when none is held, when the revoked agents are not those of the list held,
// or when the list held is IssuerRevocationListRefreshEvery old. It reports
// whether it built one. After an error the list held stays.
func (l *IssuerRevocationList) Sync(ctx context.Context) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	revoked, err := l.readRevoked(ctx)
	if err != nil {
		return false, err
	}
	now := l.now()
	held := l.held.Load()
	if held != nil && now.Before(held.ThisUpdate.Add(IssuerRevocationListRefreshEvery)) && sameAgentIDs(held.revoked, revoked) {
		return false, nil
	}
	list, err := l.build(revoked, now)
	if err != nil {
		return false, err
	}
	l.held.Store(list)
	return true, nil
}

// readRevoked returns the id of every revoked agent of the store, sorted.
func (l *IssuerRevocationList) readRevoked(ctx context.Context) ([]uuid.UUID, error) {
	revoked := make([]uuid.UUID, 0)
	for offset := 0; ; offset += issuerRevocationPageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ids, err := l.agents.ListRevokedIDs(issuerRevocationPageSize, offset)
		if err != nil {
			return nil, fmt.Errorf("reading the revoked agents: %w", err)
		}
		revoked = append(revoked, ids...)
		if len(ids) < issuerRevocationPageSize {
			break
		}
	}
	sort.Slice(revoked, func(i, j int) bool { return bytes.Compare(revoked[i][:], revoked[j][:]) < 0 })
	// A walk by offset can read an agent twice when the store changes under
	// it; an agent is listed once.
	unique := revoked[:0]
	for i, id := range revoked {
		if i == 0 || id != revoked[i-1] {
			unique = append(unique, id)
		}
	}
	return unique, nil
}

func sameAgentIDs(a, b []uuid.UUID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// issuerRevocationEntry is one entry of revocations. Its members are written
// in the order of the canonical form (RFC 8785).
type issuerRevocationEntry struct {
	AgentDID  string `json:"agentDid"`
	Reason    string `json:"reason"`
	RevokedAt string `json:"revokedAt"`
}

// issuerRevocationSignature is one member of signatures.
type issuerRevocationSignature struct {
	KeyID     string `json:"keyId"`
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

// issuerRevocationDocument is the list. Its members but signatures are
// written in the order of the canonical form (RFC 8785), and each value is an
// integer or a string of characters the canonical form writes as
// encoding/json does, so the document without signatures, as encoding/json
// writes it, is the bytes the signature covers.
type issuerRevocationDocument struct {
	Number      int64                       `json:"crlNumber"`
	EntryCount  int                         `json:"entryCount"`
	NextUpdate  string                      `json:"nextUpdate"`
	Revocations []issuerRevocationEntry     `json:"revocations"`
	ThisUpdate  string                      `json:"thisUpdate"`
	Signatures  []issuerRevocationSignature `json:"signatures,omitempty"`
}

// build builds and signs the list of revoked at now. An agent first read as
// revoked gets its revokedAt; an entry whose IssuerRevocationEntryLife has
// passed leaves and does not come back while the agent stays revoked.
func (l *IssuerRevocationList) build(revoked []uuid.UUID, now time.Time) (*SignedRevocationList, error) {
	current := make(map[uuid.UUID]struct{}, len(revoked))
	entries := make([]issuerRevocationEntry, 0, len(revoked))
	for _, id := range revoked {
		current[id] = struct{}{}
		if _, gone := l.left[id]; gone {
			continue
		}
		at, known := l.revokedAt[id]
		if !known {
			at = l.readRevokedAt(id, now)
			l.revokedAt[id] = at
		}
		if !now.Before(at.Add(IssuerRevocationEntryLife)) {
			delete(l.revokedAt, id)
			l.left[id] = struct{}{}
			continue
		}
		entries = append(entries, issuerRevocationEntry{
			AgentDID:  domain.BuildAgentDID(id),
			Reason:    issuerRevocationReason,
			RevokedAt: at.UTC().Format(time.RFC3339),
		})
	}
	// An agent that is no longer revoked in the store is forgotten, so a
	// later revocation of it is a new entry.
	for id := range l.revokedAt {
		if _, still := current[id]; !still {
			delete(l.revokedAt, id)
		}
	}
	for id := range l.left {
		if _, still := current[id]; !still {
			delete(l.left, id)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].RevokedAt != entries[j].RevokedAt {
			return entries[i].RevokedAt < entries[j].RevokedAt
		}
		return entries[i].AgentDID < entries[j].AgentDID
	})

	number := now.UnixMilli()
	if number <= l.number {
		number = l.number + 1
	}
	thisUpdate := now.UTC().Truncate(time.Second)
	nextUpdate := thisUpdate.Add(IssuerRevocationListValidity)
	doc := issuerRevocationDocument{
		Number:      number,
		EntryCount:  len(entries),
		NextUpdate:  nextUpdate.Format(time.RFC3339),
		Revocations: entries,
		ThisUpdate:  thisUpdate.Format(time.RFC3339),
	}
	signed, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("writing the list: %w", err)
	}
	doc.Signatures = []issuerRevocationSignature{{
		KeyID:     l.key.KeyID,
		Algorithm: infraatc.CRLAlgorithmEd25519,
		Value:     base64.StdEncoding.EncodeToString(l.key.Sign(signed)),
	}}
	body, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("writing the list: %w", err)
	}
	l.number = number
	sum := sha256.Sum256(body)
	return &SignedRevocationList{
		Body:       body,
		ETag:       `"` + hex.EncodeToString(sum[:]) + `"`,
		Number:     number,
		ThisUpdate: thisUpdate,
		NextUpdate: nextUpdate,
		Entries:    len(entries),
		revoked:    revoked,
	}, nil
}

// readRevokedAt returns the revokedAt of an agent first read as revoked at
// now: the row's updated_at, or now when updated_at is later than now, is not
// set, or cannot be read.
func (l *IssuerRevocationList) readRevokedAt(id uuid.UUID, now time.Time) time.Time {
	agent, err := l.agents.GetByID(id)
	if err != nil || agent == nil || agent.UpdatedAt.IsZero() || agent.UpdatedAt.After(now) {
		return now
	}
	return agent.UpdatedAt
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
