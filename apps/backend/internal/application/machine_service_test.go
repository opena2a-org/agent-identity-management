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
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// memoryMachineStore is a MachineStore in memory that keeps the rules of
// repository.MachineRepository: a use is spent only by an accepted enrolment,
// a machine is one per organization and key, and a policy's version grows by
// one.
type memoryMachineStore struct {
	tokens   map[string]*domain.MachineEnrollmentToken
	machines []*domain.Machine
	policies map[uuid.UUID]*domain.ScanPolicy
	touched  int
}

func newMemoryMachineStore() *memoryMachineStore {
	return &memoryMachineStore{tokens: map[string]*domain.MachineEnrollmentToken{}, policies: map[uuid.UUID]*domain.ScanPolicy{}}
}

func (m *memoryMachineStore) CreateEnrollmentToken(_ context.Context, token *domain.MachineEnrollmentToken) error {
	m.tokens[string(token.TokenHash)] = token
	return nil
}

func (m *memoryMachineStore) EnrollMachine(_ context.Context, tokenHash []byte, machine *domain.Machine, now time.Time) (*domain.Machine, error) {
	token, ok := m.tokens[string(tokenHash)]
	switch {
	case !ok:
		return nil, domain.ErrMachineEnrollmentTokenUnknown
	case !token.ExpiresAt.After(now):
		return nil, domain.ErrMachineEnrollmentTokenExpired
	case token.Uses >= token.MaxUses:
		return nil, domain.ErrMachineEnrollmentTokenUsedUp
	}
	for _, known := range m.machines {
		if known.OrganizationID == token.OrganizationID && known.PublicKey == machine.PublicKey {
			switch known.State {
			case domain.MachineStateSuspended:
				return nil, domain.ErrMachineSuspended
			case domain.MachineStateRemoved:
				return nil, domain.ErrMachineRemoved
			}
			token.Uses++
			known.Name, known.Tools, known.LastSeenAt = machine.Name, machine.Tools, machine.LastSeenAt
			return known, nil
		}
	}
	token.Uses++
	stored := *machine
	stored.OrganizationID = token.OrganizationID
	m.machines = append(m.machines, &stored)
	return &stored, nil
}

func (m *memoryMachineStore) GetMachine(_ context.Context, id uuid.UUID) (*domain.Machine, error) {
	for _, machine := range m.machines {
		if machine.ID == id {
			return machine, nil
		}
	}
	return nil, domain.ErrMachineNotFound
}

func (m *memoryMachineStore) ListMachines(_ context.Context, organizationID uuid.UUID) ([]*domain.Machine, error) {
	out := make([]*domain.Machine, 0)
	for _, machine := range m.machines {
		if machine.OrganizationID == organizationID {
			out = append(out, machine)
		}
	}
	return out, nil
}

func (m *memoryMachineStore) SetMachineState(_ context.Context, organizationID, id uuid.UUID, state string) (*domain.Machine, error) {
	for _, machine := range m.machines {
		if machine.ID == id && machine.OrganizationID == organizationID {
			machine.State = state
			return machine, nil
		}
	}
	return nil, domain.ErrMachineNotFound
}

func (m *memoryMachineStore) TouchMachine(_ context.Context, organizationID, id uuid.UUID, at time.Time) error {
	for _, machine := range m.machines {
		if machine.ID == id && machine.OrganizationID == organizationID {
			machine.LastSeenAt = at
			m.touched++
		}
	}
	return nil
}

func (m *memoryMachineStore) GetScanPolicy(_ context.Context, organizationID uuid.UUID) (*domain.ScanPolicy, error) {
	if policy, ok := m.policies[organizationID]; ok {
		return policy, nil
	}
	return nil, domain.ErrScanPolicyNotFound
}

func (m *memoryMachineStore) PutScanPolicy(_ context.Context, organizationID uuid.UUID, ignores, waivers, thresholds json.RawMessage, at time.Time) (*domain.ScanPolicy, error) {
	version := 1
	if last, ok := m.policies[organizationID]; ok {
		version = last.Version + 1
	}
	policy := &domain.ScanPolicy{OrganizationID: organizationID, Version: version, Ignores: ignores, Waivers: waivers, Thresholds: thresholds, UpdatedAt: at}
	m.policies[organizationID] = policy
	return policy, nil
}

// machineRig is a service over a memory store with a clock the test moves.
type machineRig struct {
	t       *testing.T
	store   *memoryMachineStore
	service *MachineService
	clock   time.Time
}

func newMachineRig(t *testing.T) *machineRig {
	t.Helper()
	rig := &machineRig{t: t, store: newMemoryMachineStore(), clock: time.Date(2026, 12, 27, 19, 0, 0, 0, time.UTC)}
	rig.service = NewMachineService(rig.store)
	rig.service.now = func() time.Time { return rig.clock }
	return rig
}

func (r *machineRig) mint(org uuid.UUID, maxUses int, lifetime time.Duration) string {
	r.t.Helper()
	_, text, err := r.service.MintEnrollmentToken(context.Background(), org, maxUses, lifetime)
	require.NoError(r.t, err)
	return text
}

// testMachine is a machine's side: its key pair and what it signs.
type testMachine struct {
	public  string
	private ed25519.PrivateKey
}

func newTestMachine(t *testing.T) *testMachine {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return &testMachine{public: base64.StdEncoding.EncodeToString(public), private: private}
}

func (m *testMachine) enrollRequest(token string) MachineEnrollRequest {
	return MachineEnrollRequest{
		Token:     token,
		PublicKey: m.public,
		Proof:     base64.StdEncoding.EncodeToString(ed25519.Sign(m.private, domain.MachineEnrollProofMessage(token, m.public))),
		Name:      "build runner 7",
		Tools:     []domain.MachineTool{{Name: "scanner", Version: "1.4.0"}, {Name: "secrets-tool", Version: "0.9.2"}},
	}
}

func (m *testMachine) policyRequest(org, machine uuid.UUID, at time.Time) MachinePolicyRequest {
	timestamp := at.UTC().Format(time.RFC3339)
	return MachinePolicyRequest{
		OrganizationID: org,
		MachineID:      machine,
		Timestamp:      timestamp,
		Signature:      base64.StdEncoding.EncodeToString(ed25519.Sign(m.private, domain.MachinePolicyProofMessage(org, machine, timestamp))),
	}
}

func requireMachineRefusal(t *testing.T, err error, reason string) *MachineRefusal {
	t.Helper()
	var refusal *MachineRefusal
	require.True(t, errors.As(err, &refusal), "want a refusal with reason %s, got %v", reason, err)
	assert.Equal(t, reason, refusal.Reason)
	assert.NotEmpty(t, refusal.Message, "a refusal says something a tool can print")
	return refusal
}

// A minted token is stored by its hash only, is good for as many machines as
// it says, and each machine it admits lands in the token's organization.
func TestMachineEnrollByAMultiUseToken(t *testing.T) {
	rig := newMachineRig(t)
	org := uuid.New()
	record, token, err := rig.service.MintEnrollmentToken(context.Background(), org, 2, time.Hour)
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(token, domain.MachineEnrollmentTokenPrefix))
	assert.Equal(t, domain.HashMachineEnrollmentToken(token), record.TokenHash)
	assert.Equal(t, rig.clock.Add(time.Hour), record.ExpiresAt)
	stored, err := json.Marshal(rig.store.tokens)
	require.NoError(t, err)
	assert.NotContains(t, string(stored), token, "the store holds no token text")

	first, second, third := newTestMachine(t), newTestMachine(t), newTestMachine(t)
	machine, err := rig.service.Enroll(context.Background(), first.enrollRequest(token))
	require.NoError(t, err)
	assert.Equal(t, org, machine.OrganizationID)
	assert.Equal(t, first.public, machine.PublicKey)
	assert.Equal(t, "build runner 7", machine.Name)
	assert.Equal(t, []domain.MachineTool{{Name: "scanner", Version: "1.4.0"}, {Name: "secrets-tool", Version: "0.9.2"}}, machine.Tools)
	assert.Equal(t, domain.MachineStateActive, machine.State)
	assert.Equal(t, rig.clock, machine.FirstSeenAt)
	assert.Equal(t, rig.clock, machine.LastSeenAt)

	_, err = rig.service.Enroll(context.Background(), second.enrollRequest(token))
	require.NoError(t, err)

	_, err = rig.service.Enroll(context.Background(), third.enrollRequest(token))
	requireMachineRefusal(t, err, MachineReasonTokenUsedUp)
	assert.Len(t, rig.store.machines, 2)
}

func TestMachineEnrollRefusals(t *testing.T) {
	rig := newMachineRig(t)
	org := uuid.New()
	token := rig.mint(org, 5, time.Hour)
	machine := newTestMachine(t)

	t.Run("a token the server never minted", func(t *testing.T) {
		_, err := rig.service.Enroll(context.Background(), machine.enrollRequest(domain.MachineEnrollmentTokenPrefix+"never-minted"))
		requireMachineRefusal(t, err, MachineReasonTokenUnknown)
		_, err = rig.service.Enroll(context.Background(), machine.enrollRequest("no-prefix"))
		requireMachineRefusal(t, err, MachineReasonTokenUnknown)
	})

	t.Run("a proof made by another key", func(t *testing.T) {
		req := machine.enrollRequest(token)
		req.Proof = newTestMachine(t).enrollRequest(token).Proof
		_, err := rig.service.Enroll(context.Background(), req)
		requireMachineRefusal(t, err, MachineReasonBadKeyProof)
	})

	t.Run("a proof made for another token", func(t *testing.T) {
		req := machine.enrollRequest(token)
		req.Proof = machine.enrollRequest(rig.mint(org, 1, time.Hour)).Proof
		_, err := rig.service.Enroll(context.Background(), req)
		requireMachineRefusal(t, err, MachineReasonBadKeyProof)
	})

	t.Run("a proof that is not a signature", func(t *testing.T) {
		req := machine.enrollRequest(token)
		req.Proof = "not base64 !"
		_, err := rig.service.Enroll(context.Background(), req)
		requireMachineRefusal(t, err, MachineReasonBadKeyProof)
	})

	t.Run("a key that is not an Ed25519 public key", func(t *testing.T) {
		req := machine.enrollRequest(token)
		req.PublicKey = base64.StdEncoding.EncodeToString([]byte("short"))
		_, err := rig.service.Enroll(context.Background(), req)
		assert.True(t, requireMachineRefusal(t, err, MachineReasonInvalidPublicKey).Invalid())
	})

	t.Run("no name, and a name with a control character", func(t *testing.T) {
		for _, name := range []string{"", "   ", "line\nbreak", strings.Repeat("n", 129)} {
			req := machine.enrollRequest(token)
			req.Name = name
			_, err := rig.service.Enroll(context.Background(), req)
			requireMachineRefusal(t, err, MachineReasonInvalidName)
		}
	})

	t.Run("tools the record cannot hold", func(t *testing.T) {
		many := make([]domain.MachineTool, 65)
		for i := range many {
			many[i] = domain.MachineTool{Name: "tool-" + strings.Repeat("x", i+1), Version: "1"}
		}
		for name, tools := range map[string][]domain.MachineTool{
			"no name":        {{Name: "", Version: "1"}},
			"a space":        {{Name: "two words", Version: "1"}},
			"long name":      {{Name: strings.Repeat("n", 65), Version: "1"}},
			"long version":   {{Name: "scanner", Version: strings.Repeat("9", 65)}},
			"control":        {{Name: "scanner", Version: "1\x00"}},
			"named twice":    {{Name: "scanner", Version: "1"}, {Name: "scanner", Version: "2"}},
			"more than room": many,
		} {
			req := machine.enrollRequest(token)
			req.Tools = tools
			_, err := rig.service.Enroll(context.Background(), req)
			requireMachineRefusal(t, err, MachineReasonInvalidTools)
			_ = name
		}
	})

	assert.Empty(t, rig.store.machines, "no refused enrolment left a machine")
	assert.Equal(t, 0, rig.store.tokens[string(domain.HashMachineEnrollmentToken(token))].Uses, "no refused enrolment spent a use")
}

// A token stops admitting machines at its expiry, to the second.
func TestMachineEnrollRefusesAnExpiredToken(t *testing.T) {
	rig := newMachineRig(t)
	token := rig.mint(uuid.New(), 5, time.Hour)

	rig.clock = rig.clock.Add(time.Hour - time.Second)
	_, err := rig.service.Enroll(context.Background(), newTestMachine(t).enrollRequest(token))
	require.NoError(t, err)

	rig.clock = rig.clock.Add(time.Second)
	_, err = rig.service.Enroll(context.Background(), newTestMachine(t).enrollRequest(token))
	requireMachineRefusal(t, err, MachineReasonTokenExpired)
	assert.Len(t, rig.store.machines, 1)
}

func TestMintMachineEnrollmentTokenBounds(t *testing.T) {
	rig := newMachineRig(t)
	for _, c := range []struct {
		maxUses  int
		lifetime time.Duration
	}{
		{0, time.Hour}, {-1, time.Hour}, {MachineEnrollmentTokenMaxUses + 1, time.Hour},
		{1, 0}, {1, time.Second}, {1, MachineEnrollmentTokenMaxLifetime + time.Second},
	} {
		_, text, err := rig.service.MintEnrollmentToken(context.Background(), uuid.New(), c.maxUses, c.lifetime)
		assert.True(t, requireMachineRefusal(t, err, MachineReasonInvalidToken).Invalid())
		assert.Empty(t, text)
	}
	assert.Empty(t, rig.store.tokens)

	_, _, err := rig.service.MintEnrollmentToken(context.Background(), uuid.New(), MachineEnrollmentTokenMaxUses, MachineEnrollmentTokenMaxLifetime)
	require.NoError(t, err)
}

// The same key enrolling again in its organization is the same machine: one
// row, with the name and tools it sent last.
func TestMachineEnrollAgainIsTheSameMachine(t *testing.T) {
	rig := newMachineRig(t)
	token := rig.mint(uuid.New(), 5, time.Hour)
	machine := newTestMachine(t)

	first, err := rig.service.Enroll(context.Background(), machine.enrollRequest(token))
	require.NoError(t, err)

	rig.clock = rig.clock.Add(10 * time.Minute)
	req := machine.enrollRequest(token)
	req.Tools = []domain.MachineTool{{Name: "scanner", Version: "1.5.0"}}
	second, err := rig.service.Enroll(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, first.ID, second.ID)
	assert.Len(t, rig.store.machines, 1)
	assert.Equal(t, []domain.MachineTool{{Name: "scanner", Version: "1.5.0"}}, second.Tools)
	assert.Equal(t, rig.clock, second.LastSeenAt)
	assert.Equal(t, rig.clock.Add(-10*time.Minute), second.FirstSeenAt)
}

// An organization that has set no policy has the empty policy, with a version
// and a hash, and not an error.
func TestMachineReadsTheEmptyPolicy(t *testing.T) {
	rig := newMachineRig(t)
	org := uuid.New()
	machine := newTestMachine(t)
	enrolled, err := rig.service.Enroll(context.Background(), machine.enrollRequest(rig.mint(org, 1, time.Hour)))
	require.NoError(t, err)

	rig.clock = rig.clock.Add(time.Hour)
	doc, err := rig.service.ReadScanPolicy(context.Background(), machine.policyRequest(org, enrolled.ID, rig.clock))
	require.NoError(t, err)
	assert.Equal(t, org.String(), doc.OrganizationID)
	assert.Equal(t, 0, doc.Version)
	assert.JSONEq(t, `[]`, string(doc.Ignores))
	assert.JSONEq(t, `[]`, string(doc.Waivers))
	assert.JSONEq(t, `{}`, string(doc.Thresholds))
	assert.Nil(t, doc.UpdatedAt)
	want := sha256.Sum256([]byte(`{"ignores":[],"thresholds":{},"version":0,"waivers":[]}`))
	assert.Equal(t, "sha256:"+hex.EncodeToString(want[:]), doc.Hash)
	assert.Equal(t, rig.clock, enrolled.LastSeenAt, "a read is when the machine was last seen")
}

// The policy is one document: what the administrator set, a version that
// grows by one, and a hash that changes with the content and with nothing
// else.
func TestScanPolicyVersionAndHash(t *testing.T) {
	rig := newMachineRig(t)
	org := uuid.New()

	first, err := rig.service.PutScanPolicy(context.Background(), org, ScanPolicyInput{
		Ignores:    json.RawMessage(`[ {"path": "vendor/**", "rule": "*"} ]`),
		Waivers:    json.RawMessage(`[{"rule":"SEC-12","until":"2027-03-01","reason":"<fixed upstream>"}]`),
		Thresholds: json.RawMessage(`{"failOn": "high", "maxFindings": 10.0}`),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, first.Version)
	assert.Equal(t, `[{"path":"vendor/**","rule":"*"}]`, string(first.Ignores))
	assert.Equal(t, `[{"reason":"<fixed upstream>","rule":"SEC-12","until":"2027-03-01"}]`, string(first.Waivers))
	assert.Equal(t, `{"failOn":"high","maxFindings":10.0}`, string(first.Thresholds), "a number stays as it was written")
	require.NotNil(t, first.UpdatedAt)

	read, err := rig.service.GetScanPolicy(context.Background(), org)
	require.NoError(t, err)
	assert.Equal(t, first, read)

	// The same content in another key order: a new version, so a new hash.
	second, err := rig.service.PutScanPolicy(context.Background(), org, ScanPolicyInput{
		Ignores:    json.RawMessage(`[{"rule":"*","path":"vendor/**"}]`),
		Waivers:    first.Waivers,
		Thresholds: first.Thresholds,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, second.Version)
	assert.Equal(t, string(first.Ignores), string(second.Ignores))
	assert.NotEqual(t, first.Hash, second.Hash)

	empty, err := rig.service.GetScanPolicy(context.Background(), uuid.New())
	require.NoError(t, err)
	assert.Equal(t, 0, empty.Version)
	assert.NotEqual(t, empty.Hash, first.Hash)

	// A part left out is empty.
	third, err := rig.service.PutScanPolicy(context.Background(), org, ScanPolicyInput{Thresholds: json.RawMessage(`null`)})
	require.NoError(t, err)
	assert.Equal(t, 3, third.Version)
	assert.Equal(t, `[]`, string(third.Ignores))
	assert.Equal(t, `{}`, string(third.Thresholds))
}

func TestPutScanPolicyRefusesWhatIsNotAPolicy(t *testing.T) {
	rig := newMachineRig(t)
	org := uuid.New()
	for name, in := range map[string]ScanPolicyInput{
		"ignores an object":   {Ignores: json.RawMessage(`{}`)},
		"waivers a string":    {Waivers: json.RawMessage(`"all"`)},
		"thresholds an array": {Thresholds: json.RawMessage(`[]`)},
		"ignores cut short":   {Ignores: json.RawMessage(`[1,`)},
		"two values":          {Thresholds: json.RawMessage(`{} {}`)},
		"too large":           {Ignores: json.RawMessage(`["` + strings.Repeat("a", scanPolicyMaxBytes) + `"]`)},
	} {
		_, err := rig.service.PutScanPolicy(context.Background(), org, in)
		assert.True(t, requireMachineRefusal(t, err, MachineReasonInvalidPolicy).Invalid(), name)
	}
	assert.Empty(t, rig.store.policies)
}

// The organization boundary. A machine of one organization can never read
// another's policy: it is refused when it names the other organization, with
// its own valid signature over that request, and what it reads by naming its
// own is its own.
func TestMachineNeverReadsAnotherOrganizationsPolicy(t *testing.T) {
	rig := newMachineRig(t)
	ctx := context.Background()
	orgA, orgB := uuid.New(), uuid.New()
	_, err := rig.service.PutScanPolicy(ctx, orgA, ScanPolicyInput{Thresholds: json.RawMessage(`{"owner":"organization A"}`)})
	require.NoError(t, err)
	_, err = rig.service.PutScanPolicy(ctx, orgB, ScanPolicyInput{Thresholds: json.RawMessage(`{"owner":"organization B"}`)})
	require.NoError(t, err)

	machineA := newTestMachine(t)
	enrolledA, err := rig.service.Enroll(ctx, machineA.enrollRequest(rig.mint(orgA, 1, time.Hour)))
	require.NoError(t, err)
	machineB := newTestMachine(t)
	enrolledB, err := rig.service.Enroll(ctx, machineB.enrollRequest(rig.mint(orgB, 1, time.Hour)))
	require.NoError(t, err)

	// A's machine, A's key, a true signature — over a request for B's policy.
	doc, err := rig.service.ReadScanPolicy(ctx, machineA.policyRequest(orgB, enrolledA.ID, rig.clock))
	require.Error(t, err, "a machine of organization A read the policy of organization B")
	assert.Nil(t, doc)
	requireMachineRefusal(t, err, MachineReasonWrongOrganization)
	assert.NotContains(t, err.Error(), orgB.String())

	// A's key cannot speak for B's machine either.
	_, err = rig.service.ReadScanPolicy(ctx, machineA.policyRequest(orgB, enrolledB.ID, rig.clock))
	requireMachineRefusal(t, err, MachineReasonBadKeyProof)

	// Each reads its own.
	doc, err = rig.service.ReadScanPolicy(ctx, machineA.policyRequest(orgA, enrolledA.ID, rig.clock))
	require.NoError(t, err)
	assert.Equal(t, orgA.String(), doc.OrganizationID)
	assert.Equal(t, `{"owner":"organization A"}`, string(doc.Thresholds))
	doc, err = rig.service.ReadScanPolicy(ctx, machineB.policyRequest(orgB, enrolledB.ID, rig.clock))
	require.NoError(t, err)
	assert.Equal(t, `{"owner":"organization B"}`, string(doc.Thresholds))
}

// A suspended machine's next read fails with its reason, a resumed one reads
// again, and a removed one is refused for good, at the read and at the
// enrolment.
func TestSuspendedAndRemovedMachinesAreRefusedWithAReason(t *testing.T) {
	rig := newMachineRig(t)
	ctx := context.Background()
	org := uuid.New()
	token := rig.mint(org, 10, time.Hour)
	machine := newTestMachine(t)
	enrolled, err := rig.service.Enroll(ctx, machine.enrollRequest(token))
	require.NoError(t, err)
	read := func() error {
		_, err := rig.service.ReadScanPolicy(ctx, machine.policyRequest(org, enrolled.ID, rig.clock))
		return err
	}
	require.NoError(t, read())

	_, err = rig.service.SetMachineState(ctx, org, enrolled.ID, domain.MachineStateSuspended)
	require.NoError(t, err)
	refusal := requireMachineRefusal(t, read(), MachineReasonMachineSuspended)
	assert.Contains(t, refusal.Message, "suspended")
	_, err = rig.service.Enroll(ctx, machine.enrollRequest(token))
	requireMachineRefusal(t, err, MachineReasonMachineSuspended)

	_, err = rig.service.SetMachineState(ctx, org, enrolled.ID, domain.MachineStateActive)
	require.NoError(t, err)
	require.NoError(t, read())

	_, err = rig.service.SetMachineState(ctx, org, enrolled.ID, domain.MachineStateRemoved)
	require.NoError(t, err)
	refusal = requireMachineRefusal(t, read(), MachineReasonMachineRemoved)
	assert.Contains(t, refusal.Message, "removed")
	_, err = rig.service.Enroll(ctx, machine.enrollRequest(token))
	requireMachineRefusal(t, err, MachineReasonMachineRemoved)

	_, err = rig.service.SetMachineState(ctx, org, enrolled.ID, domain.MachineStateActive)
	requireMachineRefusal(t, err, MachineReasonInvalidState)
	_, err = rig.service.SetMachineState(ctx, org, enrolled.ID, "paused")
	requireMachineRefusal(t, err, MachineReasonInvalidState)

	// Another organization's administrator changes nothing of this machine.
	_, err = rig.service.SetMachineState(ctx, uuid.New(), enrolled.ID, domain.MachineStateSuspended)
	assert.ErrorIs(t, err, domain.ErrMachineNotFound)
	_, err = rig.service.SetMachineState(ctx, org, uuid.New(), domain.MachineStateSuspended)
	assert.ErrorIs(t, err, domain.ErrMachineNotFound)
}

func TestMachinePolicyReadRefusesABadKeyProof(t *testing.T) {
	rig := newMachineRig(t)
	ctx := context.Background()
	org := uuid.New()
	machine := newTestMachine(t)
	enrolled, err := rig.service.Enroll(ctx, machine.enrollRequest(rig.mint(org, 1, time.Hour)))
	require.NoError(t, err)
	touched := rig.store.touched

	t.Run("signed by another key", func(t *testing.T) {
		_, err := rig.service.ReadScanPolicy(ctx, newTestMachine(t).policyRequest(org, enrolled.ID, rig.clock))
		requireMachineRefusal(t, err, MachineReasonBadKeyProof)
	})
	t.Run("a timestamp other than the signed one", func(t *testing.T) {
		req := machine.policyRequest(org, enrolled.ID, rig.clock)
		req.Timestamp = rig.clock.Add(time.Second).Format(time.RFC3339)
		_, err := rig.service.ReadScanPolicy(ctx, req)
		requireMachineRefusal(t, err, MachineReasonBadKeyProof)
	})
	t.Run("the enrolment proof sent as the read's", func(t *testing.T) {
		req := machine.policyRequest(org, enrolled.ID, rig.clock)
		req.Signature = machine.enrollRequest("any").Proof
		_, err := rig.service.ReadScanPolicy(ctx, req)
		requireMachineRefusal(t, err, MachineReasonBadKeyProof)
	})
	t.Run("a true signature over an old or a far timestamp", func(t *testing.T) {
		for _, at := range []time.Time{rig.clock.Add(-domain.MachineProofWindow - time.Second), rig.clock.Add(domain.MachineProofWindow + time.Second)} {
			_, err := rig.service.ReadScanPolicy(ctx, machine.policyRequest(org, enrolled.ID, at))
			requireMachineRefusal(t, err, MachineReasonStaleTimestamp)
		}
		req := machine.policyRequest(org, enrolled.ID, rig.clock)
		req.Timestamp = "yesterday"
		req.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(machine.private, domain.MachinePolicyProofMessage(org, enrolled.ID, "yesterday")))
		_, err := rig.service.ReadScanPolicy(ctx, req)
		requireMachineRefusal(t, err, MachineReasonStaleTimestamp)
	})
	t.Run("a machine that never enrolled", func(t *testing.T) {
		_, err := rig.service.ReadScanPolicy(ctx, machine.policyRequest(org, uuid.New(), rig.clock))
		requireMachineRefusal(t, err, MachineReasonMachineUnknown)
	})
	assert.Equal(t, touched, rig.store.touched, "a refused read is not a sighting of the machine")

	_, err = rig.service.ReadScanPolicy(ctx, machine.policyRequest(org, enrolled.ID, rig.clock.Add(domain.MachineProofWindow)))
	require.NoError(t, err, "the edge of the window is inside it")
}

func TestListMachinesIsOneOrganizations(t *testing.T) {
	rig := newMachineRig(t)
	ctx := context.Background()
	orgA, orgB := uuid.New(), uuid.New()
	a, err := rig.service.Enroll(ctx, newTestMachine(t).enrollRequest(rig.mint(orgA, 1, time.Hour)))
	require.NoError(t, err)
	_, err = rig.service.Enroll(ctx, newTestMachine(t).enrollRequest(rig.mint(orgB, 1, time.Hour)))
	require.NoError(t, err)

	machines, err := rig.service.ListMachines(ctx, orgA)
	require.NoError(t, err)
	require.Len(t, machines, 1)
	assert.Equal(t, a.ID, machines[0].ID)

	got, err := rig.service.GetMachine(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, orgA, got.OrganizationID)
}
