package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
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

// These tests drive the machine routes over HTTP with the real
// application.MachineService and a store in memory. What PostgreSQL holds is
// pinned by the repository's integration tests.

// machineRouteStore is an application.MachineStore in memory.
type machineRouteStore struct {
	tokens   map[string]*domain.MachineEnrollmentToken
	machines []*domain.Machine
	policies map[uuid.UUID]*domain.ScanPolicy
}

func (m *machineRouteStore) CreateEnrollmentToken(_ context.Context, token *domain.MachineEnrollmentToken) error {
	m.tokens[string(token.TokenHash)] = token
	return nil
}

func (m *machineRouteStore) EnrollMachine(_ context.Context, tokenHash []byte, machine *domain.Machine, now time.Time) (*domain.Machine, error) {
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

func (m *machineRouteStore) GetMachine(_ context.Context, id uuid.UUID) (*domain.Machine, error) {
	for _, machine := range m.machines {
		if machine.ID == id {
			return machine, nil
		}
	}
	return nil, domain.ErrMachineNotFound
}

func (m *machineRouteStore) ListMachines(_ context.Context, organizationID uuid.UUID) ([]*domain.Machine, error) {
	out := make([]*domain.Machine, 0)
	for _, machine := range m.machines {
		if machine.OrganizationID == organizationID {
			out = append(out, machine)
		}
	}
	return out, nil
}

func (m *machineRouteStore) SetMachineState(_ context.Context, organizationID, id uuid.UUID, state string) (*domain.Machine, error) {
	for _, machine := range m.machines {
		if machine.ID == id && machine.OrganizationID == organizationID {
			machine.State = state
			return machine, nil
		}
	}
	return nil, domain.ErrMachineNotFound
}

func (m *machineRouteStore) TouchMachine(_ context.Context, organizationID, id uuid.UUID, at time.Time) error {
	for _, machine := range m.machines {
		if machine.ID == id && machine.OrganizationID == organizationID {
			machine.LastSeenAt = at
		}
	}
	return nil
}

func (m *machineRouteStore) GetScanPolicy(_ context.Context, organizationID uuid.UUID) (*domain.ScanPolicy, error) {
	if policy, ok := m.policies[organizationID]; ok {
		return policy, nil
	}
	return nil, domain.ErrScanPolicyNotFound
}

func (m *machineRouteStore) PutScanPolicy(_ context.Context, organizationID uuid.UUID, ignores, waivers, thresholds json.RawMessage, at time.Time) (*domain.ScanPolicy, error) {
	version := 1
	if last, ok := m.policies[organizationID]; ok {
		version = last.Version + 1
	}
	policy := &domain.ScanPolicy{OrganizationID: organizationID, Version: version, Ignores: ignores, Waivers: waivers, Thresholds: thresholds, UpdatedAt: at}
	m.policies[organizationID] = policy
	return policy, nil
}

const (
	machineEnrollPath = "/api/v1/machines/enroll"
	machinePolicyPath = "/api/v1/machines/scan-policy"
	machineTokensPath = "/api/v1/admin/machine-enrollment-tokens"
	machinesAdminPath = "/api/v1/admin/machines"
	scanPolicyPath    = "/api/v1/admin/scan-policy"
)

// machineRoute mounts the handler as the server does, with no role gate: a
// request to an admin route is an administrator of the organization in org,
// which a test changes to speak as another organization's.
type machineRoute struct {
	t         *testing.T
	app       *fiber.App
	store     *machineRouteStore
	audit     *[]pamAuditRow
	org, user uuid.UUID
}

func newMachineRoute(t *testing.T) *machineRoute {
	t.Helper()
	r := &machineRoute{
		t:     t,
		store: &machineRouteStore{tokens: map[string]*domain.MachineEnrollmentToken{}, policies: map[uuid.UUID]*domain.ScanPolicy{}},
		audit: &[]pamAuditRow{}, org: uuid.New(), user: uuid.New(),
	}
	h := NewMachineHandler(application.NewMachineService(r.store), pamAudit{rows: r.audit})
	r.app = fiber.New()
	r.app.Post(machineEnrollPath, h.Enroll)
	r.app.Post(machinePolicyPath, h.ReadScanPolicy)
	admin := r.app.Group("/api/v1/admin", func(c fiber.Ctx) error {
		c.Locals("organization_id", r.org)
		c.Locals("user_id", r.user)
		return c.Next()
	})
	admin.Post("/machine-enrollment-tokens", h.MintEnrollmentToken)
	admin.Get("/machines", h.ListMachines)
	admin.Post("/machines/:id/suspend", h.SuspendMachine)
	admin.Post("/machines/:id/resume", h.ResumeMachine)
	admin.Delete("/machines/:id", h.RemoveMachine)
	admin.Get("/scan-policy", h.GetScanPolicy)
	admin.Put("/scan-policy", h.PutScanPolicy)
	return r
}

func (r *machineRoute) do(method, path, body string) (int, map[string]any, string) {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.app.Test(req)
	require.NoError(r.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(r.t, err)
	var answer map[string]any
	_ = json.Unmarshal(raw, &answer)
	return resp.StatusCode, answer, string(raw)
}

// mint mints a token as the administrator of org.
func (r *machineRoute) mint(org uuid.UUID, maxUses int) string {
	r.t.Helper()
	was := r.org
	r.org = org
	defer func() { r.org = was }()
	status, answer, raw := r.do(http.MethodPost, machineTokensPath, fmt.Sprintf(`{"maxUses":%d,"expiresInSeconds":3600}`, maxUses))
	require.Equal(r.t, fiber.StatusCreated, status, raw)
	return answer["token"].(string)
}

// routeMachine is a machine's side of the two routes it calls.
type routeMachine struct {
	public  string
	private ed25519.PrivateKey
}

func newRouteMachine(t *testing.T) *routeMachine {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return &routeMachine{public: base64.StdEncoding.EncodeToString(public), private: private}
}

func (m *routeMachine) sign(message []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(m.private, message))
}

func (m *routeMachine) enrollBody(token string) string {
	return fmt.Sprintf(`{"token":%q,"publicKey":%q,"proof":%q,"name":"build runner 7","tools":[{"name":"scanner","version":"1.4.0"},{"name":"browser-extension","version":"0.3.1"}]}`,
		token, m.public, m.sign(domain.MachineEnrollProofMessage(token, m.public)))
}

func (m *routeMachine) policyBody(org, machine string) string {
	timestamp := time.Now().UTC().Format(time.RFC3339)
	signature := "not-signed"
	orgID, errOrg := uuid.Parse(org)
	machineID, errMachine := uuid.Parse(machine)
	if errOrg == nil && errMachine == nil {
		signature = m.sign(domain.MachinePolicyProofMessage(orgID, machineID, timestamp))
	}
	return fmt.Sprintf(`{"organizationId":%q,"machineId":%q,"timestamp":%q,"signature":%q}`, org, machine, timestamp, signature)
}

// enroll enrols a new machine with org and answers it and its id.
func (r *machineRoute) enroll(org uuid.UUID) (*routeMachine, string) {
	r.t.Helper()
	machine := newRouteMachine(r.t)
	status, answer, raw := r.do(http.MethodPost, machineEnrollPath, machine.enrollBody(r.mint(org, 1)))
	require.Equal(r.t, fiber.StatusCreated, status, raw)
	return machine, answer["id"].(string)
}

func requireMachineRouteRefusal(t *testing.T, status int, answer map[string]any, raw string, wantStatus int, reason string) {
	t.Helper()
	require.Equal(t, wantStatus, status, raw)
	assert.Equal(t, machineRefused, answer["error"], raw)
	assert.Equal(t, reason, answer["reason"], raw)
	assert.NotEmpty(t, answer["message"], "a refusal carries a sentence the tool can print")
}

// An administrator mints a token; the answer is the only place its text is.
func TestMachineRouteMintEnrollmentToken(t *testing.T) {
	r := newMachineRoute(t)
	status, answer, raw := r.do(http.MethodPost, machineTokensPath, `{"maxUses":25,"expiresInSeconds":86400}`)
	require.Equal(t, fiber.StatusCreated, status, raw)
	token := answer["token"].(string)
	assert.True(t, strings.HasPrefix(token, domain.MachineEnrollmentTokenPrefix))
	assert.Equal(t, r.org.String(), answer["organizationId"])
	assert.Equal(t, float64(25), answer["maxUses"])
	expiresAt, err := time.Parse(time.RFC3339, answer["expiresAt"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(24*time.Hour), expiresAt, time.Minute)

	require.Len(t, r.store.tokens, 1)
	for _, stored := range r.store.tokens {
		assert.Equal(t, domain.HashMachineEnrollmentToken(token), stored.TokenHash)
		assert.Equal(t, r.org, stored.OrganizationID)
	}
	require.Len(t, *r.audit, 1)
	row := (*r.audit)[0]
	assert.Equal(t, "machine_enrollment_token", row.resourceType)
	assert.Equal(t, r.user, row.user)
	assert.NotContains(t, fmt.Sprint(row.metadata), token, "the audit row holds no token")

	for _, body := range []string{
		`{"maxUses":0,"expiresInSeconds":3600}`,
		`{"maxUses":5}`,
		`{"maxUses":5,"expiresInSeconds":59}`,
		`{"maxUses":5,"expiresInSeconds":2592001}`,
		`{"maxUses":5,"expiresInSeconds":9223372036854775807}`,
		`{"maxUses":10001,"expiresInSeconds":3600}`,
	} {
		status, answer, raw = r.do(http.MethodPost, machineTokensPath, body)
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusBadRequest, application.MachineReasonInvalidToken)
	}
	status, _, raw = r.do(http.MethodPost, machineTokensPath, `{"maxUses":5,"expiresInSeconds":3600,"organizationId":"`+uuid.NewString()+`"}`)
	assert.Equal(t, fiber.StatusBadRequest, status, raw)
	assert.Contains(t, raw, "unknown field: organizationId", "the organization is the caller's and never the body's")
	assert.Len(t, r.store.tokens, 1)
}

// A machine enrols by the token and gets its record: the fields listed, and
// no other.
func TestMachineRouteEnroll(t *testing.T) {
	r := newMachineRoute(t)
	token := r.mint(r.org, 2)
	machine := newRouteMachine(t)

	status, answer, raw := r.do(http.MethodPost, machineEnrollPath, machine.enrollBody(token))
	require.Equal(t, fiber.StatusCreated, status, raw)
	keys := make([]string, 0, len(answer))
	for key := range answer {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	assert.Equal(t, []string{"firstSeenAt", "id", "lastSeenAt", "name", "organizationId", "publicKey", "state", "tools"}, keys)
	assert.Equal(t, r.org.String(), answer["organizationId"])
	assert.Equal(t, machine.public, answer["publicKey"])
	assert.Equal(t, "build runner 7", answer["name"])
	assert.Equal(t, "active", answer["state"])
	assert.Equal(t, []any{
		map[string]any{"name": "scanner", "version": "1.4.0"},
		map[string]any{"name": "browser-extension", "version": "0.3.1"},
	}, answer["tools"])
	assert.NotContains(t, raw, token)

	// A machine that reports no tool has an empty list, not null.
	bare := newRouteMachine(t)
	status, _, raw = r.do(http.MethodPost, machineEnrollPath, fmt.Sprintf(`{"token":%q,"publicKey":%q,"proof":%q,"name":"laptop"}`,
		token, bare.public, bare.sign(domain.MachineEnrollProofMessage(token, bare.public))))
	require.Equal(t, fiber.StatusCreated, status, raw)
	assert.Contains(t, raw, `"tools":[]`)
}

func TestMachineRouteEnrollRefusals(t *testing.T) {
	r := newMachineRoute(t)
	token := r.mint(r.org, 1)

	t.Run("bad key proof", func(t *testing.T) {
		machine := newRouteMachine(t)
		body := fmt.Sprintf(`{"token":%q,"publicKey":%q,"proof":%q,"name":"n"}`, token, machine.public,
			newRouteMachine(t).sign(domain.MachineEnrollProofMessage(token, machine.public)))
		status, answer, raw := r.do(http.MethodPost, machineEnrollPath, body)
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonBadKeyProof)
	})
	t.Run("unknown token", func(t *testing.T) {
		status, answer, raw := r.do(http.MethodPost, machineEnrollPath, newRouteMachine(t).enrollBody(domain.MachineEnrollmentTokenPrefix+"never-minted"))
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonTokenUnknown)
	})
	t.Run("invalid key", func(t *testing.T) {
		status, answer, raw := r.do(http.MethodPost, machineEnrollPath, fmt.Sprintf(`{"token":%q,"publicKey":"AAAA","proof":"AAAA","name":"n"}`, token))
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusBadRequest, application.MachineReasonInvalidPublicKey)
	})
	t.Run("a body that is not an enrolment", func(t *testing.T) {
		status, _, _ := r.do(http.MethodPost, machineEnrollPath, `[]`)
		assert.Equal(t, fiber.StatusBadRequest, status)
		status, _, raw := r.do(http.MethodPost, machineEnrollPath, `{"token":"t","hostname":"desk-4"}`)
		assert.Equal(t, fiber.StatusBadRequest, status)
		assert.Contains(t, raw, "unknown field: hostname", "the record has no host name to put it in")
	})
	assert.Empty(t, r.store.machines)

	t.Run("expired token", func(t *testing.T) {
		expired := r.mint(r.org, 5)
		r.store.tokens[string(domain.HashMachineEnrollmentToken(expired))].ExpiresAt = time.Now().Add(-time.Second)
		status, answer, raw := r.do(http.MethodPost, machineEnrollPath, newRouteMachine(t).enrollBody(expired))
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonTokenExpired)
	})
	t.Run("used-up token", func(t *testing.T) {
		status, _, raw := r.do(http.MethodPost, machineEnrollPath, newRouteMachine(t).enrollBody(token))
		require.Equal(t, fiber.StatusCreated, status, raw)
		status, answer, raw := r.do(http.MethodPost, machineEnrollPath, newRouteMachine(t).enrollBody(token))
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonTokenUsedUp)
	})
	assert.Len(t, r.store.machines, 1)
}

// An organization with no policy answers the explicit empty policy; once an
// administrator sets one, the machine reads it as one document with a version
// and a hash.
func TestMachineRouteReadScanPolicy(t *testing.T) {
	r := newMachineRoute(t)
	machine, id := r.enroll(r.org)

	status, answer, raw := r.do(http.MethodPost, machinePolicyPath, machine.policyBody(r.org.String(), id))
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, r.org.String(), answer["organizationId"])
	assert.Equal(t, float64(0), answer["version"])
	assert.Equal(t, []any{}, answer["ignores"])
	assert.Equal(t, []any{}, answer["waivers"])
	assert.Equal(t, map[string]any{}, answer["thresholds"])
	assert.Nil(t, answer["updatedAt"])
	emptyHash := answer["hash"].(string)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, emptyHash)

	status, put, raw := r.do(http.MethodPut, scanPolicyPath,
		`{"ignores":[{"path":"vendor/**"}],"waivers":[{"rule":"SEC-12","until":"2027-03-01"}],"thresholds":{"failOn":"high"}}`)
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, float64(1), put["version"])

	status, answer, raw = r.do(http.MethodPost, machinePolicyPath, machine.policyBody(r.org.String(), id))
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, float64(1), answer["version"])
	assert.Equal(t, put["hash"], answer["hash"])
	assert.NotEqual(t, emptyHash, answer["hash"])
	assert.Equal(t, []any{map[string]any{"path": "vendor/**"}}, answer["ignores"])
	assert.Equal(t, []any{map[string]any{"rule": "SEC-12", "until": "2027-03-01"}}, answer["waivers"])
	assert.Equal(t, map[string]any{"failOn": "high"}, answer["thresholds"])
	assert.NotNil(t, answer["updatedAt"])

	status, admin, raw := r.do(http.MethodGet, scanPolicyPath, "")
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, answer, admin, "the administrator and the machine read one document")

	last := (*r.audit)[len(*r.audit)-1]
	assert.Equal(t, "scan_policy", last.resourceType)
	assert.Equal(t, 1, last.metadata["version"])

	status, bad, raw := r.do(http.MethodPut, scanPolicyPath, `{"ignores":{"path":"vendor/**"}}`)
	requireMachineRouteRefusal(t, status, bad, raw, fiber.StatusBadRequest, application.MachineReasonInvalidPolicy)
	status, _, raw = r.do(http.MethodPut, scanPolicyPath, `{"version":9}`)
	assert.Equal(t, fiber.StatusBadRequest, status, raw)
	assert.Contains(t, raw, "unknown field: version")
}

// The organization boundary over HTTP: a machine of organization A, with its
// own key and a true signature, asks for organization B's policy and gets a
// refusal that holds nothing of B's policy.
func TestMachineRouteNeverServesAnotherOrganizationsPolicy(t *testing.T) {
	r := newMachineRoute(t)
	orgA, orgB := r.org, uuid.New()
	r.org = orgB
	status, _, raw := r.do(http.MethodPut, scanPolicyPath, `{"thresholds":{"owner":"organization-B-only"}}`)
	require.Equal(t, fiber.StatusOK, status, raw)
	r.org = orgA

	machineA, idA := r.enroll(orgA)
	_, idB := r.enroll(orgB)

	status, answer, raw := r.do(http.MethodPost, machinePolicyPath, machineA.policyBody(orgB.String(), idA))
	assert.NotContains(t, raw, "organization-B-only", "a machine of organization A read the policy of organization B")
	requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonWrongOrganization)

	// A's key signing as B's machine is a bad proof.
	status, answer, raw = r.do(http.MethodPost, machinePolicyPath, machineA.policyBody(orgB.String(), idB))
	assert.NotContains(t, raw, "organization-B-only")
	requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonBadKeyProof)

	// What A's machine reads is A's: the empty policy.
	status, answer, raw = r.do(http.MethodPost, machinePolicyPath, machineA.policyBody(orgA.String(), idA))
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, orgA.String(), answer["organizationId"])
	assert.Equal(t, float64(0), answer["version"])
	assert.NotContains(t, raw, "organization-B-only")
}

func TestMachineRouteReadScanPolicyRefusals(t *testing.T) {
	r := newMachineRoute(t)
	machine, id := r.enroll(r.org)

	t.Run("bad key proof", func(t *testing.T) {
		status, answer, raw := r.do(http.MethodPost, machinePolicyPath, newRouteMachine(t).policyBody(r.org.String(), id))
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonBadKeyProof)
	})
	t.Run("a signature over an old timestamp", func(t *testing.T) {
		machineID := uuid.MustParse(id)
		old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		body := fmt.Sprintf(`{"organizationId":%q,"machineId":%q,"timestamp":%q,"signature":%q}`, r.org.String(), id, old,
			machine.sign(domain.MachinePolicyProofMessage(r.org, machineID, old)))
		status, answer, raw := r.do(http.MethodPost, machinePolicyPath, body)
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonStaleTimestamp)
	})
	t.Run("a machine that never enrolled", func(t *testing.T) {
		status, answer, raw := r.do(http.MethodPost, machinePolicyPath, machine.policyBody(r.org.String(), uuid.NewString()))
		requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonMachineUnknown)
	})
	t.Run("ids that are not ids", func(t *testing.T) {
		status, _, raw := r.do(http.MethodPost, machinePolicyPath, machine.policyBody("acme", id))
		assert.Equal(t, fiber.StatusBadRequest, status, raw)
		status, _, raw = r.do(http.MethodPost, machinePolicyPath, machine.policyBody(r.org.String(), "runner-7"))
		assert.Equal(t, fiber.StatusBadRequest, status, raw)
		status, _, raw = r.do(http.MethodPost, machinePolicyPath, `not json`)
		assert.Equal(t, fiber.StatusBadRequest, status, raw)
	})
}

// Suspending a machine makes its next policy read fail with a reason and a
// message; resuming lets it read; removing refuses it for good.
func TestMachineRouteSuspendResumeRemove(t *testing.T) {
	r := newMachineRoute(t)
	machine, id := r.enroll(r.org)
	read := func() (int, map[string]any, string) {
		return r.do(http.MethodPost, machinePolicyPath, machine.policyBody(r.org.String(), id))
	}
	status, _, raw := read()
	require.Equal(t, fiber.StatusOK, status, raw)

	status, answer, raw := r.do(http.MethodPost, machinesAdminPath+"/"+id+"/suspend", "")
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, "suspended", answer["state"])
	status, answer, raw = read()
	requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonMachineSuspended)
	assert.Contains(t, answer["message"], "suspended")

	status, answer, raw = r.do(http.MethodPost, machinesAdminPath+"/"+id+"/resume", "")
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, "active", answer["state"])
	status, _, raw = read()
	require.Equal(t, fiber.StatusOK, status, raw)

	status, answer, raw = r.do(http.MethodDelete, machinesAdminPath+"/"+id, "")
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, "removed", answer["state"])
	status, answer, raw = read()
	requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusForbidden, application.MachineReasonMachineRemoved)
	assert.Contains(t, answer["message"], "removed")

	status, answer, raw = r.do(http.MethodPost, machinesAdminPath+"/"+id+"/resume", "")
	requireMachineRouteRefusal(t, status, answer, raw, fiber.StatusConflict, application.MachineReasonInvalidState)

	var changes []string
	for _, row := range *r.audit {
		if row.resourceType == "machine" {
			changes = append(changes, fmt.Sprint(row.metadata["state"]))
			assert.Equal(t, id, row.resourceID.String())
		}
	}
	assert.Equal(t, []string{"suspended", "active", "removed"}, changes, "each change of state wrote one audit row")

	status, _, raw = r.do(http.MethodPost, machinesAdminPath+"/runner-7/suspend", "")
	assert.Equal(t, fiber.StatusBadRequest, status, raw)
}

// An administrator lists and changes the machines of its own organization
// and no other's.
func TestMachineRouteAdminKeepsToItsOrganization(t *testing.T) {
	r := newMachineRoute(t)
	orgA, orgB := r.org, uuid.New()
	_, idA := r.enroll(orgA)
	machineB, idB := r.enroll(orgB)

	status, answer, raw := r.do(http.MethodGet, machinesAdminPath, "")
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.Equal(t, float64(1), answer["total"])
	assert.Contains(t, raw, idA)
	assert.NotContains(t, raw, idB)

	for _, change := range [][2]string{
		{http.MethodPost, machinesAdminPath + "/" + idB + "/suspend"},
		{http.MethodPost, machinesAdminPath + "/" + idB + "/resume"},
		{http.MethodDelete, machinesAdminPath + "/" + idB},
		{http.MethodPost, machinesAdminPath + "/" + uuid.NewString() + "/suspend"},
	} {
		status, _, raw = r.do(change[0], change[1], "")
		assert.Equal(t, fiber.StatusNotFound, status, "%s %s: %s", change[0], change[1], raw)
	}
	status, _, raw = r.do(http.MethodPost, machinePolicyPath, machineB.policyBody(orgB.String(), idB))
	assert.Equal(t, fiber.StatusOK, status, "organization B's machine still reads: %s", raw)

	// An organization with no machine lists none, as an empty list.
	r.org = uuid.New()
	status, _, raw = r.do(http.MethodGet, machinesAdminPath, "")
	require.Equal(t, fiber.StatusOK, status, raw)
	assert.JSONEq(t, `{"machines":[],"total":0}`, raw)
}
