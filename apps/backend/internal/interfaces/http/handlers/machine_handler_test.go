package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// These tests drive the machine routes through application.MachineService
// with a store in memory: the bodies, the answers, the refusals and the audit
// rows. What the tables themselves refuse is held against PostgreSQL by
// internal/infrastructure/repository's machine integration test.

// machineMemoryStore is domain.MachineStore in memory, with the rules the
// tables hold: a token's uses and expiry, one machine per key, one policy per
// organization.
type machineMemoryStore struct {
	tokens   []*domain.MachineEnrollmentToken
	machines []*domain.Machine
	policies map[uuid.UUID]*domain.ScanPolicy
}

func (s *machineMemoryStore) CreateEnrollmentToken(_ context.Context, token *domain.MachineEnrollmentToken) error {
	s.tokens = append(s.tokens, token)
	return nil
}

func (s *machineMemoryStore) EnrollMachine(_ context.Context, hash [sha256.Size]byte, now time.Time, machine *domain.Machine) error {
	for _, token := range s.tokens {
		if token.TokenHash != hash {
			continue
		}
		if !token.ExpiresAt.After(now) {
			return domain.ErrMachineTokenExpired
		}
		if token.Uses >= token.MaxUses {
			return domain.ErrMachineTokenUsedUp
		}
		for _, held := range s.machines {
			if string(held.PublicKey) == string(machine.PublicKey) {
				return domain.ErrMachineKeyEnrolled
			}
		}
		token.Uses++
		machine.OrganizationID = token.OrganizationID
		s.machines = append(s.machines, machine)
		return nil
	}
	return domain.ErrMachineTokenUnknown
}

func (s *machineMemoryStore) GetMachine(_ context.Context, id uuid.UUID) (*domain.Machine, error) {
	for _, machine := range s.machines {
		if machine.ID == id {
			return machine, nil
		}
	}
	return nil, domain.ErrMachineNotFound
}

func (s *machineMemoryStore) ListMachines(_ context.Context, org uuid.UUID) ([]*domain.Machine, error) {
	out := make([]*domain.Machine, 0)
	for _, machine := range s.machines {
		if machine.OrganizationID == org {
			out = append(out, machine)
		}
	}
	return out, nil
}

func (s *machineMemoryStore) SetMachineState(ctx context.Context, org, id uuid.UUID, state domain.MachineState) (*domain.Machine, error) {
	machine, err := s.GetMachine(ctx, id)
	if err != nil || machine.OrganizationID != org || machine.State == domain.MachineStateRemoved {
		return nil, domain.ErrMachineNotFound
	}
	machine.State = state
	return machine, nil
}

func (s *machineMemoryStore) TouchMachine(ctx context.Context, org, id uuid.UUID, seenAt time.Time) error {
	if machine, err := s.GetMachine(ctx, id); err == nil && machine.OrganizationID == org {
		machine.LastSeenAt = seenAt
	}
	return nil
}

func (s *machineMemoryStore) GetScanPolicy(_ context.Context, org uuid.UUID) (*domain.ScanPolicy, error) {
	return s.policies[org], nil
}

func (s *machineMemoryStore) PutScanPolicy(_ context.Context, org uuid.UUID, document json.RawMessage, now time.Time) (*domain.ScanPolicy, error) {
	policy := &domain.ScanPolicy{OrganizationID: org, Version: 1, Document: document, UpdatedAt: &now}
	if held := s.policies[org]; held != nil {
		policy.Version = held.Version + 1
	}
	s.policies[org] = policy
	return policy, nil
}

const (
	machineEnrollPath = "/api/v1/machines/enroll"
	machinePolicyPath = "/api/v1/machines/policy"
	machineTokenPath  = "/api/v1/admin/machine-enrollment-tokens"
	machineListPath   = "/api/v1/admin/machines"
	scanPolicyPath    = "/api/v1/admin/scan-policy"
)

// machineRoute is the routes over one store. The administrator of a request
// is the one in admin, of the organization in org; a test changes org to act
// for another organization.
type machineRoute struct {
	t         *testing.T
	app       *fiber.App
	store     *machineMemoryStore
	audit     *[]pamAuditRow
	now       time.Time
	org, user uuid.UUID
}

func newMachineRoute(t *testing.T) *machineRoute {
	t.Helper()
	r := &machineRoute{
		t: t, store: &machineMemoryStore{policies: map[uuid.UUID]*domain.ScanPolicy{}}, audit: &[]pamAuditRow{},
		now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), org: uuid.New(), user: uuid.New(),
	}
	service := application.NewMachineService(r.store)
	service.SetClock(func() time.Time { return r.now })
	h := &MachineHandler{machines: service, audit: pamAudit{rows: r.audit}}
	r.app = fiber.New()
	r.app.Post(machineEnrollPath, h.Enroll)
	r.app.Get(machinePolicyPath, h.ReadPolicy)
	admin := r.app.Group("/api/v1/admin", func(c fiber.Ctx) error {
		c.Locals("organization_id", r.org)
		c.Locals("user_id", r.user)
		return c.Next()
	})
	admin.Post("/machine-enrollment-tokens", h.MintToken)
	admin.Get("/machines", h.ListMachines)
	admin.Put("/machines/:id/state", h.SetMachineState)
	admin.Get("/scan-policy", h.GetPolicy)
	admin.Put("/scan-policy", h.PutPolicy)
	return r
}

func (r *machineRoute) do(method, path, body string, headers map[string]string) (int, map[string]any, string) {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := r.app.Test(req)
	require.NoError(r.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(r.t, err)
	answer := map[string]any{}
	if len(raw) > 0 {
		require.NoError(r.t, json.Unmarshal(raw, &answer), string(raw))
	}
	return resp.StatusCode, answer, string(raw)
}

// mint mints a token of the organization as its administrator.
func (r *machineRoute) mint(org uuid.UUID, maxUses, seconds int) string {
	r.t.Helper()
	r.org = org
	status, answer, raw := r.do(http.MethodPost, machineTokenPath,
		`{"maxUses":`+strconv.Itoa(maxUses)+`,"expiresInSeconds":`+strconv.Itoa(seconds)+`}`, nil)
	require.Equal(r.t, fiber.StatusCreated, status, raw)
	return answer["token"].(string)
}

// testMachine is the machine's side: a key it made, and what the server
// answered when it enrolled.
type testMachine struct {
	private ed25519.PrivateKey
	public  string
	id, org string
}

func newTestMachine(t *testing.T) *testMachine {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	return &testMachine{private: private, public: base64.StdEncoding.EncodeToString(public)}
}

// enrollBody is the body the machine sends to enrol with the token at signedAt.
func (m *testMachine) enrollBody(token string, signedAt time.Time) string {
	message := domain.MachineEnrollProofMessage(sha256.Sum256([]byte(token)), m.public, signedAt.Unix())
	body, _ := json.Marshal(map[string]any{
		"token": token, "publicKey": m.public, "name": "build-box-7",
		"tools":     []map[string]string{{"name": "scanner", "version": "0.9.1"}, {"name": "secrets-tool", "version": "2.0.0"}},
		"timestamp": signedAt.Unix(), "signature": base64.StdEncoding.EncodeToString(ed25519.Sign(m.private, message)),
	})
	return string(body)
}

// enroll enrols the machine and keeps its id and organization.
func (r *machineRoute) enroll(m *testMachine, token string) {
	r.t.Helper()
	status, answer, raw := r.do(http.MethodPost, machineEnrollPath, m.enrollBody(token, r.now), nil)
	require.Equal(r.t, fiber.StatusCreated, status, raw)
	m.id, m.org = answer["id"].(string), answer["organizationId"].(string)
}

// policyHeaders is the headers of a policy read the machine signs for the
// organization org at signedAt.
func (m *testMachine) policyHeaders(org string, signedAt time.Time) map[string]string {
	message := domain.MachinePolicyProofMessage(uuid.MustParse(org), uuid.MustParse(m.id), signedAt.Unix())
	return map[string]string{
		MachineOrganizationHeader: org,
		MachineIDHeader:           m.id,
		MachineTimestampHeader:    strconv.FormatInt(signedAt.Unix(), 10),
		MachineSignatureHeader:    base64.StdEncoding.EncodeToString(ed25519.Sign(m.private, message)),
	}
}

func (r *machineRoute) readPolicy(m *testMachine, org string) (int, map[string]any, string) {
	r.t.Helper()
	return r.do(http.MethodGet, machinePolicyPath, "", m.policyHeaders(org, r.now))
}

// An administrator mints a token whose text is answered once and stored only
// as a hash; a machine enrols with it and the record holds what the machine
// sent and nothing about a person.
func TestMachineEnrollsByAnOrganizationToken(t *testing.T) {
	r := newMachineRoute(t)
	org := r.org
	token := r.mint(org, 2, 3600)
	require.True(t, strings.HasPrefix(token, application.MachineTokenPrefix))
	require.Len(t, r.store.tokens, 1)
	stored := r.store.tokens[0]
	assert.Equal(t, sha256.Sum256([]byte(token)), stored.TokenHash, "the store holds the token's hash")
	assert.Equal(t, r.now.Add(time.Hour), stored.ExpiresAt)

	rows := *r.audit
	require.Len(t, rows, 1)
	assert.Equal(t, "machine_enrollment_token", rows[0].resourceType)
	assert.Equal(t, r.user, rows[0].user)
	assert.NotContains(t, rows[0].metadata, "token")

	m := newTestMachine(t)
	status, answer, raw := r.do(http.MethodPost, machineEnrollPath, m.enrollBody(token, r.now), nil)
	require.Equal(t, fiber.StatusCreated, status, raw)
	keys := make([]string, 0, len(answer))
	for key := range answer {
		keys = append(keys, key)
	}
	assert.ElementsMatch(t, []string{"id", "organizationId", "publicKey", "name", "tools", "firstSeenAt", "lastSeenAt", "state"}, keys,
		"the record holds these fields and no other")
	assert.Equal(t, org.String(), answer["organizationId"])
	assert.Equal(t, m.public, answer["publicKey"])
	assert.Equal(t, "build-box-7", answer["name"])
	assert.Equal(t, "active", answer["state"])
	assert.Equal(t, []any{
		map[string]any{"name": "scanner", "version": "0.9.1"},
		map[string]any{"name": "secrets-tool", "version": "2.0.0"},
	}, answer["tools"])
	assert.NotContains(t, raw, token)
	assert.Equal(t, 1, stored.Uses)

	status, list, raw := r.do(http.MethodGet, machineListPath, "", nil)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.EqualValues(t, 1, list["total"])
}

// A token admits as many machines as it allows and none after its expiry, and
// each refusal says why.
func TestMachineEnrollRefusals(t *testing.T) {
	r := newMachineRoute(t)
	token := r.mint(r.org, 1, 3600)

	refused := func(body string, wantStatus int, wantReason string) {
		t.Helper()
		status, answer, raw := r.do(http.MethodPost, machineEnrollPath, body, nil)
		assert.Equal(t, wantStatus, status, raw)
		assert.Equal(t, wantReason, answer["reason"], raw)
		assert.NotEmpty(t, answer["error"], "a line the tool can print")
	}

	// A token the server did not mint.
	refused(newTestMachine(t).enrollBody("aim_enroll_made-up", r.now), fiber.StatusUnauthorized, "token_unknown")

	// A signature by another key than the one sent.
	other, sent := newTestMachine(t), newTestMachine(t)
	forged := strings.Replace(other.enrollBody(token, r.now), other.public, sent.public, 1)
	refused(forged, fiber.StatusUnauthorized, "bad_proof")
	// A signature of a time outside the window.
	refused(newTestMachine(t).enrollBody(token, r.now.Add(-domain.MachineProofWindow-time.Second)), fiber.StatusUnauthorized, "bad_proof")
	// A field the route does not know, and a key that is not a key.
	refused(`{"organizationId":"`+uuid.NewString()+`"}`, fiber.StatusBadRequest, "invalid_request")
	refused(`{"token":"`+token+`","publicKey":"bm90LWEta2V5","name":"x","timestamp":1,"signature":"AA=="}`, fiber.StatusBadRequest, "invalid_request")
	assert.Empty(t, r.store.machines, "no refusal stored a machine")
	assert.Equal(t, 0, r.store.tokens[0].Uses, "no refusal used the token")

	// The one use, then the same key again, then a second machine.
	first := newTestMachine(t)
	r.enroll(first, token)
	refused(newTestMachine(t).enrollBody(token, r.now), fiber.StatusUnauthorized, "token_used_up")

	// An expired token, with uses left.
	short := r.mint(r.org, 5, 60)
	r.now = r.now.Add(61 * time.Second)
	refused(newTestMachine(t).enrollBody(short, r.now), fiber.StatusUnauthorized, "token_expired")

	// A key that is enrolled does not enrol twice.
	fresh := r.mint(r.org, 5, 3600)
	refused(first.enrollBody(fresh, r.now), fiber.StatusConflict, "key_already_enrolled")
	assert.Len(t, r.store.machines, 1)
}

// A token's limits are bounded, and a mint outside them stores nothing.
func TestMachineTokenMintRefusesLimitsOutOfRange(t *testing.T) {
	r := newMachineRoute(t)
	for _, body := range []string{
		`{"maxUses":0,"expiresInSeconds":3600}`,
		`{"maxUses":10001,"expiresInSeconds":3600}`,
		`{"maxUses":1,"expiresInSeconds":59}`,
		`{"maxUses":1,"expiresInSeconds":2592001}`,
		`{"maxUses":1}`,
		`{"maxUses":1,"expiresInSeconds":3600,"organizationId":"` + uuid.NewString() + `"}`,
	} {
		status, _, raw := r.do(http.MethodPost, machineTokenPath, body, nil)
		assert.Equal(t, fiber.StatusBadRequest, status, "%s: %s", body, raw)
	}
	assert.Empty(t, r.store.tokens)
	assert.Empty(t, *r.audit)
}

// An enrolled machine reads its organization's policy as one document with a
// version and a hash. An organization that wrote none has the empty policy,
// version 0, and not an error.
func TestMachineReadsItsOrganizationsPolicy(t *testing.T) {
	r := newMachineRoute(t)
	org := r.org
	m := newTestMachine(t)
	r.enroll(m, r.mint(org, 1, 3600))

	status, answer, raw := r.readPolicy(m, m.org)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.EqualValues(t, 0, answer["version"])
	assert.Equal(t, map[string]any{"ignores": []any{}, "waivers": []any{}, "thresholds": map[string]any{}}, answer["policy"])
	assert.Equal(t, domain.ScanPolicyHash([]byte(domain.EmptyScanPolicyDocument)), answer["hash"])
	assert.Nil(t, answer["updatedAt"])

	document := `{
		"waivers": [{"finding": "CVE-2026-0001", "until": "2027-01-31", "reason": "vendor fix pending"}],
		"ignores": [{"path": "testdata/**"}],
		"thresholds": {"failOn": "high", "maxFindings": 10}
	}`
	status, written, raw := r.do(http.MethodPut, scanPolicyPath, document, nil)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.EqualValues(t, 1, written["version"])

	r.now = r.now.Add(time.Minute)
	status, answer, raw = r.readPolicy(m, m.org)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.EqualValues(t, 1, answer["version"])
	assert.Equal(t, org.String(), answer["organizationId"])
	assert.Equal(t, written["hash"], answer["hash"])
	assert.Contains(t, raw, `"policy":{"ignores":[{"path":"testdata/**"}],"thresholds":{"failOn":"high","maxFindings":10},"waivers":[{"finding":"CVE-2026-0001","reason":"vendor fix pending","until":"2027-01-31"}]}`)
	assert.Equal(t, r.now, r.store.machines[0].LastSeenAt, "a read is when the machine was last seen")

	// A second write of the same document is the next version with the same hash.
	status, again, raw := r.do(http.MethodPut, scanPolicyPath, document, nil)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.EqualValues(t, 2, again["version"])
	assert.Equal(t, written["hash"], again["hash"])

	// The administrator reads the same policy.
	status, seen, raw := r.do(http.MethodGet, scanPolicyPath, "", nil)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, again["hash"], seen["hash"])

	// A document that is not the one shape is refused and changes nothing.
	for _, bad := range []string{`[]`, `{"ignores":"all"}`, `{"waivers":[1]}`, `{"thresholds":[]}`, `{"rules":[]}`, `{"ignores":[null]}`} {
		status, _, raw = r.do(http.MethodPut, scanPolicyPath, bad, nil)
		assert.Equal(t, fiber.StatusBadRequest, status, "%s: %s", bad, raw)
	}
	assert.EqualValues(t, 2, r.store.policies[org].Version)
}

// The organization boundary of the policy read: a machine of one organization
// never reads another's policy, whatever organization it names and signs, and
// an administrator never sees or changes another organization's machine.
func TestMachineNeverReadsAnotherOrganizationsPolicy(t *testing.T) {
	r := newMachineRoute(t)
	orgA, orgB := uuid.New(), uuid.New()
	tokenA, tokenB := r.mint(orgA, 1, 3600), r.mint(orgB, 1, 3600)
	machineA, machineB := newTestMachine(t), newTestMachine(t)
	r.enroll(machineA, tokenA)
	r.enroll(machineB, tokenB)
	require.Equal(t, orgA.String(), machineA.org)
	require.Equal(t, orgB.String(), machineB.org)

	r.org = orgA
	status, _, raw := r.do(http.MethodPut, scanPolicyPath, `{"thresholds":{"owner":"policy-of-a"}}`, nil)
	require.Equal(t, fiber.StatusOK, status, raw)
	r.org = orgB
	status, _, raw = r.do(http.MethodPut, scanPolicyPath, `{"thresholds":{"owner":"policy-of-b"}}`, nil)
	require.Equal(t, fiber.StatusOK, status, raw)

	// Each machine reads its own organization's policy.
	status, _, raw = r.readPolicy(machineA, orgA.String())
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Contains(t, raw, "policy-of-a")
	assert.NotContains(t, raw, "policy-of-b")
	status, _, raw = r.readPolicy(machineB, orgB.String())
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Contains(t, raw, "policy-of-b")
	assert.NotContains(t, raw, "policy-of-a")

	// A's machine names B, with a signature of its own key that is good for
	// what it names: it is refused as a machine B does not know, and reads
	// neither policy.
	status, answer, raw := r.readPolicy(machineA, orgB.String())
	assert.Equal(t, fiber.StatusUnauthorized, status, "a machine of A that names B is refused: %s", raw)
	assert.Equal(t, "bad_proof", answer["reason"], raw)
	assert.NotContains(t, raw, "policy-of-b")
	assert.NotContains(t, raw, "policy-of-a")

	// B's administrator lists B's machine only and cannot suspend A's.
	r.org = orgB
	status, list, raw := r.do(http.MethodGet, machineListPath, "", nil)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.EqualValues(t, 1, list["total"])
	assert.NotContains(t, raw, machineA.id)
	status, _, raw = r.do(http.MethodPut, machineListPath+"/"+machineA.id+"/state", `{"state":"suspended"}`, nil)
	assert.Equal(t, fiber.StatusNotFound, status, raw)
	status, _, raw = r.readPolicy(machineA, orgA.String())
	assert.Equal(t, fiber.StatusOK, status, "A's machine is still active: %s", raw)
}

// A proof that does not verify reads nothing, and the answer does not say
// whether the machine exists.
func TestMachinePolicyReadRefusesABadKeyProof(t *testing.T) {
	r := newMachineRoute(t)
	m, other := newTestMachine(t), newTestMachine(t)
	r.enroll(m, r.mint(r.org, 1, 3600))
	other.id = m.id

	refused := func(headers map[string]string, wantStatus int, wantReason string) {
		t.Helper()
		status, answer, raw := r.do(http.MethodGet, machinePolicyPath, "", headers)
		assert.Equal(t, wantStatus, status, raw)
		assert.Equal(t, wantReason, answer["reason"], raw)
		assert.NotContains(t, raw, `"policy"`)
	}
	// Another key's signature for this machine.
	refused(other.policyHeaders(m.org, r.now), fiber.StatusUnauthorized, "bad_proof")
	// The machine's own signature of an old time, and of a time ahead.
	refused(m.policyHeaders(m.org, r.now.Add(-domain.MachineProofWindow-time.Second)), fiber.StatusUnauthorized, "bad_proof")
	refused(m.policyHeaders(m.org, r.now.Add(domain.MachineProofWindow+time.Second)), fiber.StatusUnauthorized, "bad_proof")
	// A signature of one time sent with another.
	moved := m.policyHeaders(m.org, r.now)
	moved[MachineTimestampHeader] = strconv.FormatInt(r.now.Unix()+1, 10)
	refused(moved, fiber.StatusUnauthorized, "bad_proof")
	// A machine nobody enrolled is answered the same.
	unknown := newTestMachine(t)
	unknown.id = uuid.NewString()
	refused(unknown.policyHeaders(m.org, r.now), fiber.StatusUnauthorized, "bad_proof")
	// A request without the headers.
	refused(nil, fiber.StatusBadRequest, "invalid_request")
	noSignature := m.policyHeaders(m.org, r.now)
	delete(noSignature, MachineSignatureHeader)
	refused(noSignature, fiber.StatusBadRequest, "invalid_request")
}

// A suspended or removed machine's next policy read fails with a reason the
// tool can print; a suspended machine reads again once it is active, and a
// removed one stays removed.
func TestSuspendedOrRemovedMachineCannotReadThePolicy(t *testing.T) {
	r := newMachineRoute(t)
	m := newTestMachine(t)
	r.enroll(m, r.mint(r.org, 1, 3600))
	statePath := machineListPath + "/" + m.id + "/state"

	setState := func(state string, want int) {
		t.Helper()
		status, answer, raw := r.do(http.MethodPut, statePath, `{"state":"`+state+`"}`, nil)
		require.Equal(t, want, status, raw)
		if want == fiber.StatusOK {
			assert.Equal(t, state, answer["state"])
		}
	}

	setState("suspended", fiber.StatusOK)
	status, answer, raw := r.readPolicy(m, m.org)
	assert.Equal(t, fiber.StatusForbidden, status, raw)
	assert.Equal(t, "machine_suspended", answer["reason"])
	assert.Equal(t, "this machine is suspended by an administrator of its organization", answer["error"])
	assert.NotContains(t, raw, `"policy"`)

	// Only the holder of the key is told the state.
	other := newTestMachine(t)
	other.id = m.id
	status, answer, raw = r.do(http.MethodGet, machinePolicyPath, "", other.policyHeaders(m.org, r.now))
	assert.Equal(t, fiber.StatusUnauthorized, status, raw)
	assert.Equal(t, "bad_proof", answer["reason"])

	setState("active", fiber.StatusOK)
	status, _, raw = r.readPolicy(m, m.org)
	assert.Equal(t, fiber.StatusOK, status, raw)

	setState("paused", fiber.StatusBadRequest)
	setState("removed", fiber.StatusOK)
	status, answer, raw = r.readPolicy(m, m.org)
	assert.Equal(t, fiber.StatusForbidden, status, raw)
	assert.Equal(t, "machine_removed", answer["reason"])
	assert.NotEmpty(t, answer["error"])
	setState("active", fiber.StatusNotFound)

	rows := *r.audit
	require.Len(t, rows, 4, "the mint and the three changes of state")
	for _, row := range rows[1:] {
		assert.Equal(t, "machine", row.resourceType)
		assert.Equal(t, m.id, row.resourceID.String())
	}
}
