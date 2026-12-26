package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// verifiedRequestRows is the a2a_request_nonces table in memory, with the
// repository's rules: a nonce is recorded once, and a request hash is marked
// once for an agent. The marks are held apart from the nonces here; in the
// table they are rows the cleanup does not delete.
type verifiedRequestRows struct {
	mu     sync.Mutex
	nonces map[string]bool
	marks  map[string]bool
}

func newVerifiedRequestRows() *verifiedRequestRows {
	return &verifiedRequestRows{nonces: map[string]bool{}, marks: map[string]bool{}}
}

func (s *verifiedRequestRows) Create(_ context.Context, nonce *domain.A2ARequestNonce) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nonces[nonce.Nonce] {
		return repository.ErrA2ANonceExists
	}
	s.nonces[nonce.Nonce] = true
	return nil
}

func (s *verifiedRequestRows) CreateVerified(_ context.Context, nonce *domain.A2ARequestNonce) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	mark := nonce.AgentID.String() + "/" + nonce.RequestHash
	if s.marks[mark] {
		return repository.ErrA2ARequestHashVerified
	}
	if s.nonces[nonce.Nonce] {
		return repository.ErrA2ANonceExists
	}
	s.marks[mark], s.nonces[nonce.Nonce] = true, true
	return nil
}

func (s *verifiedRequestRows) Exists(_ context.Context, nonce string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nonces[nonce], nil
}

// DeleteExpired removes every nonce, as the cleanup does once the nonces are
// old enough. It removes no mark.
func (s *verifiedRequestRows) DeleteExpired(context.Context, time.Duration) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.nonces)
	s.nonces = map[string]bool{}
	return n, nil
}

// The signature of an A2A request covers its request hash and nothing else:
// the nonce and the timestamp are stated by whoever sends the signature. A
// signature that verified once is refused when it comes again, with another
// nonce, another timestamp, the hash in upper case, or after the nonce
// cleanup ran. Another request of the same agent, and the same hash signed by
// another agent, verify.
func TestVerifyA2ARequestAcceptsASignedRequestHashOnce(t *testing.T) {
	ctx := context.Background()
	id, otherID, orgID := uuid.New(), uuid.New(), uuid.New()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	otherPub, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	agentDB, agentMock := newSQLMock(t)
	nonceDB, _ := newSQLMock(t)
	svc := a2aServiceForGrants(t, agentDB, nonceDB, &fakeCapabilityReader{grants: []*domain.AgentCapability{grant("api:call")}})
	rows := newVerifiedRequestRows()
	svc.nonceRepo = rows

	verify := func(agentID uuid.UUID, key ed25519.PublicKey, req VerifyA2ARequestRequest) *domain.A2ASignatureVerificationResult {
		t.Helper()
		expectAgentRow(agentMock, agentID, orgID, base64.StdEncoding.EncodeToString(key))
		result, err := svc.VerifyA2ARequest(ctx, req)
		if err != nil {
			t.Fatalf("VerifyA2ARequest: %v", err)
		}
		return result
	}
	refusedAsReplay := func(what string, req VerifyA2ARequestRequest) {
		t.Helper()
		result := verify(id, pub, req)
		if result.Valid {
			t.Fatalf("%s: a signature that already verified verified again", what)
		}
		if result.Error != A2ARequestAlreadyVerifiedMessage {
			t.Errorf("%s: error %q, want %q", what, result.Error, A2ARequestAlreadyVerifiedMessage)
		}
	}

	first := signedA2ARequest(t, id, priv)
	if result := verify(id, pub, first); !result.Valid {
		t.Fatalf("the first presentation did not verify: %q", result.Error)
	}

	again := first
	again.Nonce = uuid.New().String()
	refusedAsReplay("another nonce", again)

	later := first
	later.Nonce, later.Timestamp = uuid.New().String(), first.Timestamp+60
	refusedAsReplay("another nonce and timestamp", later)

	upper := first
	upper.Nonce, upper.RequestHash = uuid.New().String(), strings.ToUpper(first.RequestHash)
	if upper.RequestHash == first.RequestHash {
		t.Fatal("the test hash has no letter to spell in upper case")
	}
	refusedAsReplay("the hash in upper case", upper)

	if _, err := rows.DeleteExpired(ctx, 0); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	refusedAsReplay("the same nonce after the nonce cleanup", first)

	if len(rows.marks) != 1 {
		t.Errorf("%d marks are stored, want 1", len(rows.marks))
	}

	// Another request of the same agent.
	sum := sha256.Sum256([]byte("POST /tasks/2 " + id.String()))
	hash := sum[:]
	next := first
	next.Nonce = uuid.New().String()
	next.RequestHash = hex.EncodeToString(hash)
	next.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, hash))
	if result := verify(id, pub, next); !result.Valid {
		t.Fatalf("another request of the same agent did not verify: %q", result.Error)
	}

	// The same hash, signed by another agent.
	firstHash, err := hex.DecodeString(first.RequestHash)
	if err != nil {
		t.Fatalf("decode hash: %v", err)
	}
	others := first
	others.AgentID, others.Nonce = otherID, uuid.New().String()
	others.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(otherPriv, firstHash))
	if result := verify(otherID, otherPub, others); !result.Valid {
		t.Fatalf("the same hash signed by another agent did not verify: %q", result.Error)
	}
}

// A request hash that is empty, or longer than a SHA-256, is no request hash.
func TestVerifyA2ARequestRefusesARequestHashOfAnotherLength(t *testing.T) {
	id, orgID := uuid.New(), uuid.New()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	for name, hash := range map[string][]byte{"empty": {}, "thirty-three bytes": make([]byte, MaxA2ARequestHashBytes+1)} {
		t.Run(name, func(t *testing.T) {
			agentDB, agentMock := newSQLMock(t)
			nonceDB, _ := newSQLMock(t)
			svc := a2aServiceForGrants(t, agentDB, nonceDB, &fakeCapabilityReader{})
			rows := newVerifiedRequestRows()
			svc.nonceRepo = rows

			req := signedA2ARequest(t, id, priv)
			req.RequestHash = hex.EncodeToString(hash)
			req.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, hash))
			expectAgentRow(agentMock, id, orgID, base64.StdEncoding.EncodeToString(pub))
			result, err := svc.VerifyA2ARequest(context.Background(), req)
			if err != nil {
				t.Fatalf("VerifyA2ARequest: %v", err)
			}
			if result.Valid || result.Error != "invalid request hash format" {
				t.Fatalf("valid %v, error %q; want the request hash refused", result.Valid, result.Error)
			}
			if len(rows.marks)+len(rows.nonces) != 0 {
				t.Error("a refused request left a row")
			}
		})
	}
}

// The repository writes the mark and the nonce in one statement, with the
// hash it is given, and names the two ways the statement does not record: no
// row inserted is a request hash that already verified, and a unique
// violation is a nonce that is already recorded.
func TestA2ARequestNonceRepositoryCreateVerified(t *testing.T) {
	record := &domain.A2ARequestNonce{
		Nonce: uuid.New().String(), AgentID: uuid.New(), UsedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(5 * time.Minute), RequestHash: strings.Repeat("ab", 32),
	}
	mark := domain.A2AVerifiedRequestMark(record.AgentID, record.RequestHash)
	if !strings.HasPrefix(mark, domain.A2AVerifiedRequestMarkPrefix) || len(mark) > MaxA2ANonceLength || validA2ANonce(mark) {
		t.Fatalf("the mark %q fits the nonce column and is no nonce a caller may send: one of the two does not hold", mark)
	}
	if other := domain.A2AVerifiedRequestMark(uuid.New(), record.RequestHash); other == mark {
		t.Fatal("two agents have one mark for the same hash")
	}
	statement := `(?s)WITH mark AS \(\s+INSERT INTO a2a_request_nonces .*VALUES \(\$6::varchar, \$2::uuid, .*ON CONFLICT \(nonce\) DO NOTHING.*INSERT INTO a2a_request_nonces .*SELECT \$1::varchar, .*WHERE EXISTS \(SELECT 1 FROM mark\)`
	cases := []struct {
		name   string
		expect func(e *sqlmock.ExpectedExec)
		want   error
	}{
		{"recorded", func(e *sqlmock.ExpectedExec) { e.WillReturnResult(sqlmock.NewResult(0, 1)) }, nil},
		{"hash already verified", func(e *sqlmock.ExpectedExec) { e.WillReturnResult(sqlmock.NewResult(0, 0)) }, repository.ErrA2ARequestHashVerified},
		{"nonce already recorded", func(e *sqlmock.ExpectedExec) { e.WillReturnError(&pq.Error{Code: "23505"}) }, repository.ErrA2ANonceExists},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db, mock := newSQLMock(t)
			c.expect(mock.ExpectExec(statement).WithArgs(record.Nonce, record.AgentID, record.UsedAt, record.ExpiresAt, record.RequestHash, mark))
			if err := repository.NewA2ARequestNonceRepository(db).CreateVerified(context.Background(), record); err != c.want {
				t.Fatalf("error %v, want %v", err, c.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("statement: %v", err)
			}
		})
	}
}

// A nonce that starts with the prefix of a mark is no nonce: a caller cannot
// write a row where a mark would go.
func TestVerifyA2ARequestRefusesANonceWithTheMarkPrefix(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	agentDB, _ := newSQLMock(t)
	nonceDB, _ := newSQLMock(t)
	svc := a2aServiceForGrants(t, agentDB, nonceDB, &fakeCapabilityReader{})
	req := signedA2ARequest(t, uuid.New(), priv)
	req.Nonce = domain.A2AVerifiedRequestMark(req.AgentID, req.RequestHash)
	if _, err := svc.VerifyA2ARequest(context.Background(), req); err != ErrInvalidA2ANonce {
		t.Fatalf("error %v, want ErrInvalidA2ANonce", err)
	}
}
