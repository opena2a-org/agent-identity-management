package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

const testAIPIssuer = "did:web:aim.example.com"

// memoryIdentityChallenges is a nonce store in memory with the rules of the
// agent_identity_challenges table: a row is found only under its organization
// and agent, and used once.
type memoryIdentityChallenges struct {
	mu   sync.Mutex
	rows map[string]*domain.AgentIdentityChallenge
	err  error
}

func newMemoryIdentityChallenges() *memoryIdentityChallenges {
	return &memoryIdentityChallenges{rows: map[string]*domain.AgentIdentityChallenge{}}
}

func (m *memoryIdentityChallenges) Create(_ context.Context, c *domain.AgentIdentityChallenge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	row := *c
	m.rows[c.Nonce] = &row
	return nil
}

func (m *memoryIdentityChallenges) Get(_ context.Context, orgID, agentID uuid.UUID, nonce string) (*domain.AgentIdentityChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	row, ok := m.rows[nonce]
	if !ok || row.OrganizationID != orgID || row.AgentID != agentID {
		return nil, domain.ErrAgentIdentityChallengeNotFound
	}
	found := *row
	return &found, nil
}

func (m *memoryIdentityChallenges) Consume(_ context.Context, orgID, agentID uuid.UUID, nonce string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.rows[nonce]
	if !ok || row.OrganizationID != orgID || row.AgentID != agentID || row.UsedAt != nil {
		return false, nil
	}
	row.UsedAt = &now
	return true, nil
}

func (m *memoryIdentityChallenges) DeleteExpired(context.Context, time.Time) (int64, error) {
	return 0, nil
}

// aipFixtures are the four transcripts of opena2a-standards/aip-conformance
// (commit f1e94accb084) by file name, with the SHA-256 its
// MANIFEST.sha256 gives each. The files are copies and are not edited here.
var aipFixtures = map[string]string{
	"challenge-response-replay.json":          "b742c9d06c314eb6ed765c1a3edab221b5a310c27121a8f14e54f9e6913d4ba1",
	"challenge-response-stale-challenge.json": "bc4b0ccd7156da12ad75e35f2b04b53cf0585e5080599b6f14279cd403092b2a",
	"challenge-response-valid.json":           "ad3485a3a01cadc6fdfd2fc593e21d714ad71d38a254b14f674140b2d5bd3fe0",
	"challenge-response-wrong-key.json":       "5c485cd1e18a193798b4033b63a775102e069c80992c0c7b9b6d1b561caae4f7",
}

type aipFixture struct {
	VerifierState struct {
		Clock          time.Time `json:"clockRfc3339"`
		TrustedIssuers []string  `json:"trustedIssuers"`
		AgentBindings  []struct {
			AgentDID     string `json:"agentDid"`
			PublicKeyHex string `json:"publicKeyHex"`
		} `json:"agentBindings"`
		SeenNonces []string `json:"seenNonces"`
	} `json:"verifierState"`
	Expected struct {
		VerifyResult   string `json:"verifyResult"`
		RejectCategory string `json:"rejectCategory"`
	} `json:"expected"`
	// ChallengeResponse is the transcript as Verify takes it, byte for byte.
	ChallengeResponse json.RawMessage `json:"challengeResponse"`
}

// aipFixtureVerifier puts a fixture's verifierState into the service: its clock,
// its trusted issuer, the agent with the key bound to it, the challenge as this
// server would have stored it at issue, and the nonces already seen.
func aipFixtureVerifier(t *testing.T, f aipFixture) (*AgentIdentityChallengeService, *domain.Agent) {
	t.Helper()
	var transcript struct {
		Challenge json.RawMessage `json:"challenge"`
	}
	require.NoError(t, json.Unmarshal(f.ChallengeResponse, &transcript))
	var body AIPChallengeBody
	_ = json.Unmarshal(transcript.Challenge, &body) // a body that cannot be read is the verifier's to refuse

	agent := &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Status: domain.AgentStatusVerified}
	did := ""
	for _, binding := range f.VerifierState.AgentBindings {
		if did == "" || binding.AgentDID == body.AgentDID {
			key, err := hex.DecodeString(binding.PublicKeyHex)
			require.NoError(t, err)
			encoded := base64.StdEncoding.EncodeToString(key)
			did, agent.PublicKey = binding.AgentDID, &encoded
		}
	}

	store := newMemoryIdentityChallenges()
	issuedAt, _ := time.Parse(time.RFC3339, body.IssuedAt)
	expiresAt, _ := time.Parse(time.RFC3339, body.ExpiresAt)
	store.rows[body.Nonce] = &domain.AgentIdentityChallenge{
		Nonce: body.Nonce, OrganizationID: agent.OrganizationID, AgentID: agent.ID,
		Challenge: body.Challenge, AgentDID: body.AgentDID, IssuerDID: body.IssuerDID, IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}
	for _, nonce := range f.VerifierState.SeenNonces {
		used := f.VerifierState.Clock.Add(-time.Minute)
		store.rows[nonce] = &domain.AgentIdentityChallenge{
			Nonce: nonce, OrganizationID: agent.OrganizationID, AgentID: agent.ID, UsedAt: &used,
		}
	}

	issuer := ""
	if len(f.VerifierState.TrustedIssuers) > 0 {
		issuer = f.VerifierState.TrustedIssuers[0]
	}
	s := NewAgentIdentityChallengeService(store, issuer)
	s.now = func() time.Time { return f.VerifierState.Clock }
	s.agentDID = func(uuid.UUID) string { return did }
	return s, agent
}

// Each published transcript gets the verdict and the reject category the
// conformance suite pins for it, and the accepted one is refused the second time.
func TestAIPConformanceTranscriptsGetTheirPinnedVerdict(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "aip-conformance", "challenge-response-*.json"))
	require.NoError(t, err)
	seen := 0
	for _, file := range files {
		name := filepath.Base(file)
		t.Run(strings.TrimSuffix(name, ".json"), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			require.NoError(t, err)
			if want, pinned := aipFixtures[name]; pinned {
				sum := sha256.Sum256(raw)
				require.Equal(t, want, hex.EncodeToString(sum[:]), "%s is not the published fixture", name)
				seen++
			}
			var f aipFixture
			require.NoError(t, json.Unmarshal(raw, &f))
			s, agent := aipFixtureVerifier(t, f)

			verdict, err := s.Verify(context.Background(), agent, f.ChallengeResponse)
			require.NoError(t, err)
			assert.Equal(t, f.Expected.RejectCategory, verdict.RejectCategory, verdict.Reason)
			assert.Equal(t, f.Expected.VerifyResult == "ACCEPT", verdict.Accepted())

			if verdict.Accepted() {
				again, err := s.Verify(context.Background(), agent, f.ChallengeResponse)
				require.NoError(t, err)
				assert.Equal(t, AIPRejectNonceReplay, again.RejectCategory)
			}
		})
	}
	assert.Equal(t, len(aipFixtures), seen, "a published transcript is missing from testdata")
}

// aipExchange is one agent with its key, and a service that issued a challenge
// for it.
type aipExchange struct {
	service *AgentIdentityChallengeService
	store   *memoryIdentityChallenges
	agent   *domain.Agent
	key     ed25519.PrivateKey
	issued  AIPChallengeBody
	clock   time.Time
}

func newAIPExchange(t *testing.T) *aipExchange {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	encoded := base64.StdEncoding.EncodeToString(pub)
	x := &aipExchange{
		store: newMemoryIdentityChallenges(),
		agent: &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Status: domain.AgentStatusVerified, PublicKey: &encoded},
		key:   priv,
		clock: time.Date(2026, 12, 24, 10, 0, 0, 987_000_000, time.UTC),
	}
	x.service = NewAgentIdentityChallengeService(x.store, testAIPIssuer)
	x.service.now = func() time.Time { return x.clock }
	issued, err := x.service.Issue(context.Background(), x.agent)
	require.NoError(t, err)
	x.issued = *issued
	return x
}

// answer signs a challenge body as an agent does and returns the response body.
func (x *aipExchange) answer(body AIPChallengeBody) map[string]any {
	message := strings.Join([]string{body.Challenge, body.AgentDID, body.Nonce, body.IssuedAt, body.ExpiresAt}, "|")
	return map[string]any{
		"agentDid": body.AgentDID, "challenge": body.Challenge, "nonce": body.Nonce,
		"issuedAt": body.IssuedAt, "expiresAt": body.ExpiresAt,
		"signature": base64.RawStdEncoding.EncodeToString(ed25519.Sign(x.key, []byte(message))),
		"publicKey": base64.RawStdEncoding.EncodeToString(x.key.Public().(ed25519.PublicKey)),
		"keyId":     body.AgentDID + "#key-1", "signedAt": body.IssuedAt, "algorithm": "Ed25519",
	}
}

func aipTranscriptJSON(t *testing.T, challenge, response any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"challenge": challenge, "response": response})
	require.NoError(t, err)
	return raw
}

func (x *aipExchange) verify(t *testing.T, transcript []byte) AIPVerdict {
	t.Helper()
	verdict, err := x.service.Verify(context.Background(), x.agent, transcript)
	require.NoError(t, err)
	return verdict
}

func TestAnIssuedChallengeHasTheSection511Form(t *testing.T) {
	x := newAIPExchange(t)

	assert.Regexp(t, `^[A-Za-z0-9+/]{43}$`, x.issued.Challenge)
	assert.Regexp(t, `^[A-Za-z0-9+/]{22}$`, x.issued.Nonce)
	assert.Equal(t, domain.BuildAgentDID(x.agent.ID), x.issued.AgentDID)
	assert.Equal(t, testAIPIssuer, x.issued.IssuerDID)
	assert.Equal(t, "2026-12-24T10:00:00Z", x.issued.IssuedAt)
	assert.Equal(t, "2026-12-24T10:05:00Z", x.issued.ExpiresAt)

	second, err := x.service.Issue(context.Background(), x.agent)
	require.NoError(t, err)
	assert.NotEqual(t, x.issued.Nonce, second.Nonce)
	assert.NotEqual(t, x.issued.Challenge, second.Challenge)
}

func TestNoChallengeIsIssuedThatNoResponseCouldAnswer(t *testing.T) {
	x := newAIPExchange(t)
	noKey, revoked, smallOrder := *x.agent, *x.agent, *x.agent
	noKey.PublicKey = nil
	revoked.Status = domain.AgentStatusRevoked
	identityPoint := base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, 31)...))
	smallOrder.PublicKey = &identityPoint
	for name, agent := range map[string]*domain.Agent{"no key": &noKey, "revoked": &revoked, "a small-order key": &smallOrder} {
		_, err := x.service.Issue(context.Background(), agent)
		assert.ErrorIs(t, err, ErrAIPAgentHoldsNoTrustedKey, name)
	}

	_, err := NewAgentIdentityChallengeService(x.store, "").Issue(context.Background(), x.agent)
	assert.ErrorIs(t, err, ErrAIPIssuerNotConfigured)
	assert.Len(t, x.store.rows, 1, "a refused request stored a challenge")
}

func TestAResponseIsAcceptedOnceUnderConcurrency(t *testing.T) {
	x := newAIPExchange(t)
	transcript := aipTranscriptJSON(t, x.issued, x.answer(x.issued))

	verdicts := make([]AIPVerdict, 20)
	var wg sync.WaitGroup
	for i := range verdicts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			verdicts[i], _ = x.service.Verify(context.Background(), x.agent, transcript)
		}()
	}
	wg.Wait()
	accepted := 0
	for _, v := range verdicts {
		if v.Accepted() {
			accepted++
			continue
		}
		assert.Equal(t, AIPRejectNonceReplay, v.RejectCategory)
	}
	assert.Equal(t, 1, accepted)
}

// Every refusal below leaves the nonce unused: the agent's own response to the
// same challenge is still accepted after it.
func TestARefusedResponseDoesNotUseTheChallenge(t *testing.T) {
	cases := map[string]struct {
		transcript func(t *testing.T, x *aipExchange) []byte
		want       string
	}{
		"an echoed nonce that differs": {func(t *testing.T, x *aipExchange) []byte {
			r := x.answer(x.issued)
			r["nonce"] = strings.Repeat("A", 22)
			return aipTranscriptJSON(t, x.issued, r)
		}, AIPRejectSignatureInvalid},
		"an echoed time in another form": {func(t *testing.T, x *aipExchange) []byte {
			r := x.answer(x.issued)
			r["issuedAt"] = strings.Replace(x.issued.IssuedAt, "Z", "+00:00", 1)
			return aipTranscriptJSON(t, x.issued, r)
		}, AIPRejectSignatureInvalid},
		"a signature over other bytes": {func(t *testing.T, x *aipExchange) []byte {
			r := x.answer(x.issued)
			r["signature"] = base64.RawStdEncoding.EncodeToString(ed25519.Sign(x.key, []byte("other")))
			return aipTranscriptJSON(t, x.issued, r)
		}, AIPRejectSignatureInvalid},
		"a key in padded base64": {func(t *testing.T, x *aipExchange) []byte {
			r := x.answer(x.issued)
			r["publicKey"] = *x.agent.PublicKey
			return aipTranscriptJSON(t, x.issued, r)
		}, AIPRejectSignatureInvalid},
		"a key the agent is not registered with": {func(t *testing.T, x *aipExchange) []byte {
			other := newAIPExchange(t)
			return aipTranscriptJSON(t, x.issued, other.answer(x.issued))
		}, AIPRejectUntrustedKey},
		"a challenge for another agent": {func(t *testing.T, x *aipExchange) []byte {
			body := x.issued
			body.AgentDID = domain.BuildAgentDID(uuid.New())
			return aipTranscriptJSON(t, body, x.answer(body))
		}, AIPRejectUntrustedKey},
		// The agent can sign any body, so its signature does not show that the
		// server issued the challenge: only the stored row does.
		"a challenge the agent made itself": {func(t *testing.T, x *aipExchange) []byte {
			body := x.issued
			body.Nonce = strings.Repeat("A", 22)
			return aipTranscriptJSON(t, body, x.answer(body))
		}, AIPRejectUntrustedIssuer},
		"an issued challenge with a later expiry": {func(t *testing.T, x *aipExchange) []byte {
			body := x.issued
			body.ExpiresAt = "2026-12-25T10:05:00Z"
			return aipTranscriptJSON(t, body, x.answer(body))
		}, AIPRejectUntrustedIssuer},
		"another issuer": {func(t *testing.T, x *aipExchange) []byte {
			body := x.issued
			body.IssuerDID = "did:web:other.example.com"
			return aipTranscriptJSON(t, body, x.answer(body))
		}, AIPRejectUntrustedIssuer},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			x := newAIPExchange(t)
			refused := x.verify(t, tc.transcript(t, x))
			assert.Equal(t, tc.want, refused.RejectCategory, refused.Reason)
			good := x.verify(t, aipTranscriptJSON(t, x.issued, x.answer(x.issued)))
			assert.True(t, good.Accepted(), "%s: %s", good.RejectCategory, good.Reason)
		})
	}
}

func TestAResponseIsRefusedFromTheExpiryOn(t *testing.T) {
	x := newAIPExchange(t)
	transcript := aipTranscriptJSON(t, x.issued, x.answer(x.issued))
	expiry := time.Date(2026, 12, 24, 10, 5, 0, 0, time.UTC)

	x.clock = expiry
	assert.Equal(t, AIPRejectChallengeExpired, x.verify(t, transcript).RejectCategory)
	x.clock = expiry.Add(-time.Millisecond)
	assert.True(t, x.verify(t, transcript).Accepted())
}

func TestAResponseOfASuspendedOrRevokedAgentIsRefused(t *testing.T) {
	for _, status := range []domain.AgentStatus{domain.AgentStatusSuspended, domain.AgentStatusRevoked} {
		x := newAIPExchange(t)
		x.agent.Status = status
		verdict := x.verify(t, aipTranscriptJSON(t, x.issued, x.answer(x.issued)))
		assert.Equal(t, AIPRejectUntrustedKey, verdict.RejectCategory, string(status))
	}
}

func TestAStoreThatFailsIsAnErrorAndNotAVerdict(t *testing.T) {
	x := newAIPExchange(t)
	x.store.err = errors.New("store down")
	_, err := x.service.Verify(context.Background(), x.agent, aipTranscriptJSON(t, x.issued, x.answer(x.issued)))
	assert.ErrorContains(t, err, "store down")
	_, err = x.service.Issue(context.Background(), x.agent)
	assert.ErrorContains(t, err, "store down")
}

// The form rules of section 5.1.4 come before its checks.
func TestATranscriptOutsideTheSection514FormIsAParseError(t *testing.T) {
	x := newAIPExchange(t)
	good := string(aipTranscriptJSON(t, x.issued, x.answer(x.issued)))
	edit := func(old, replacement string) string {
		require.Contains(t, good, old)
		return strings.Replace(good, old, replacement, 1)
	}
	nonce := `"nonce":"` + x.issued.Nonce + `"`
	for name, tc := range map[string]struct{ transcript, reason string }{
		"empty":                  {"", "not JSON"},
		"trailing text":          {good + "{}", "not JSON"},
		"not UTF-8":              {edit(`"Ed25519"`, "\"\xff\""), "not JSON"},
		"an array":               {"[]", "transcript is not a JSON object"},
		"no response":            {`{"challenge":{}}`, "transcript.response is missing"},
		"another member":         {edit(`{"challenge":{`, `{"extra":1,"challenge":{`), "undefined member"},
		"a body that is null":    {`{"challenge":null,"response":{}}`, "challenge is not a JSON object"},
		"a member written twice": {edit(nonce, nonce+","+nonce), "challenge.nonce is a duplicate"},
		"twice by an escape":     {edit(nonce, nonce+`,"n\u006fnce":"x"`), "challenge.nonce is a duplicate"},
		"another letter case":    {edit(`"nonce"`, `"Nonce"`), "undefined member"},
		"a missing member":       {edit(`"algorithm":"Ed25519",`, ""), "response.algorithm is missing"},
		"a null member":          {edit(`"Ed25519"`, "null"), "response.algorithm is not a JSON string"},
		"a number":               {edit(`"Ed25519"`, "1"), "response.algorithm is not a JSON string"},
		"a time with a space":    {edit(`"issuedAt":"2026-12-24T`, `"issuedAt":"2026-12-24 `), "challenge.issuedAt is not"},
	} {
		t.Run(name, func(t *testing.T) {
			verdict := x.verify(t, []byte(tc.transcript))
			assert.Equal(t, AIPRejectParseError, verdict.RejectCategory)
			assert.Contains(t, verdict.Reason, tc.reason)
		})
	}
	assert.True(t, x.verify(t, []byte(good)).Accepted())
}

// The examples are those of section 5.1.3 and section 5.1.4.
func TestAIPDateTimeForm(t *testing.T) {
	for in, want := range map[string]string{
		"2026-05-27T23:58:00Z":        "2026-05-27T23:58:00Z",
		"2026-05-28T01:58:00.5+02:00": "2026-05-27T23:58:00Z",
		"2026-05-27T23:59:59.999Z":    "2026-05-27T23:59:59Z",
		"0000-01-01T00:00:00Z":        "0000-01-01T00:00:00Z",
	} {
		got, ok := parseAIPDateTime(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got.Format(time.RFC3339), in)
	}
	for _, in := range []string{
		"2026-05-27t23:58:00z", "2026-05-27T23:58:60Z", "2026-05-27 23:58:00Z", "2026-02-30T00:00:00Z",
		"2026-05-27T23:58:00", "0000-01-01T00:00:00+00:01", "9999-12-31T23:59:00-00:01",
		"2026-05-27T23:58:00,5Z", "2026-05-27T23:58:00+24:00", "2026-05-27T24:00:00Z", "",
	} {
		_, ok := parseAIPDateTime(in)
		assert.False(t, ok, in)
	}
}
