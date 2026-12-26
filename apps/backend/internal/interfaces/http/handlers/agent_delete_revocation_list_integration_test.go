//go:build integration

package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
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
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// DELETE /api/v1/agents/:id and the two revocation lists, through the real
// handler, service and repositories. A deleted agent is listed on the issuer's
// signed list and on GET /api/v1/revocations for the list's entry life, and
// the Registry is asked to revoke the credentials it issued for it. The
// Registry is this file's own stub: nothing here reaches a real one.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run 'TestAgentDeleteRouteLists|TestDeletedAgentEntr' ./internal/interfaces/http/handlers/...

// deleteListRegistry is the Registry's side of the tests: the store the
// revocation requests are written to. It keeps them and sends none.
type deleteListRegistry struct {
	mu     sync.Mutex
	stored map[uuid.UUID]int
}

func newDeleteListRegistry() *deleteListRegistry {
	return &deleteListRegistry{stored: map[uuid.UUID]int{}}
}

func (r *deleteListRegistry) Store(_ context.Context, agentID uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stored[agentID]++
	return nil
}

func (r *deleteListRegistry) Claim(context.Context, int, time.Duration) ([]domain.RegistryATCRevocation, error) {
	return nil, nil
}

func (r *deleteListRegistry) Delete(context.Context, domain.RegistryATCRevocation) error {
	return nil
}

func (r *deleteListRegistry) Retry(context.Context, domain.RegistryATCRevocation, time.Duration) error {
	return nil
}

// RevokeATC fails the test's count: with a store wired no request is sent
// from memory, so a call here is counted as a second request.
func (r *deleteListRegistry) RevokeATC(_ context.Context, agentID, _ string) error {
	if id, err := uuid.Parse(agentID); err == nil {
		_ = r.Store(context.Background(), id)
	}
	return nil
}

func (r *deleteListRegistry) requests(agentID uuid.UUID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stored[agentID]
}

// deleteListFixture is one tenant, the product's agent service over the real
// repository with the stub Registry, and the store of the signed list.
type deleteListFixture struct {
	db       *sql.DB
	tenant   agentDeleteRouteTenant
	agents   *repository.AgentRepository
	service  *application.AgentService
	list     *repository.IssuerRevocationListRepository
	registry *deleteListRegistry
}

func newDeleteListFixture(t *testing.T) *deleteListFixture {
	t.Helper()
	db := agentDeleteRouteDB(t)
	ctx := context.Background()
	f := &deleteListFixture{
		db:       db,
		tenant:   seedAgentDeleteRouteTenant(t, db, ctx),
		agents:   repository.NewAgentRepository(db),
		list:     repository.NewIssuerRevocationListRepository(db),
		registry: newDeleteListRegistry(),
	}
	f.service = application.NewAgentService(f.agents, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	f.service.SetRegistryATCRevocations(application.NewRegistryATCRevocations(f.registry, f.registry))
	return f
}

// agent inserts an agent of the tenant with the status given. A revoked agent
// was revoked revokedAgo ago by the database's clock. The agent's entry in
// deleted_agent_revocations is removed when the test ends.
func (f *deleteListFixture) agent(t *testing.T, status string, revokedAgo time.Duration) uuid.UUID {
	t.Helper()
	id := uuid.New()
	t.Cleanup(func() {
		_, _ = f.db.Exec(`DELETE FROM deleted_agent_revocations WHERE agent_id = $1`, id)
	})
	var revokedAt any
	if status == "revoked" {
		revokedAt = f.dbNow(t).Add(-revokedAgo)
	}
	_, err := f.db.Exec(
		`INSERT INTO agents (id, organization_id, name, display_name, description, agent_type,
		                     status, public_key, trust_score, created_by, created_at, updated_at, revoked_at)
		 VALUES ($1, $2, $3, 'Agent Delete List Agent', 'seeded by the agent delete list suite',
		         'ai_agent', $4, 'unused-for-this-route', 0.5, $5, NOW(), NOW(), $6)`,
		id, f.tenant.orgID, "agent-delete-list-"+id.String()[:8], status, f.tenant.userID, revokedAt)
	require.NoError(t, err)
	return id
}

func (f *deleteListFixture) dbNow(t *testing.T) time.Time {
	t.Helper()
	var now time.Time
	require.NoError(t, f.db.QueryRow(`SELECT clock_timestamp()`).Scan(&now))
	return now
}

// deleteThroughRoute sends DELETE /api/v1/agents/:id to the real handler over
// the fixture's service and returns the status answered.
func (f *deleteListFixture) deleteThroughRoute(t *testing.T, agentID uuid.UUID) int {
	t.Helper()
	handler := NewAgentHandlerWithInterfaces(
		f.service,
		&MockMCPServiceImpl{},
		&MockAuditServiceImpl{},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		&MockOrganizationRepository{},
		&MockMCPAttestationServiceImpl{},
	)
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", f.tenant.orgID)
		c.Locals("user_id", f.tenant.userID)
		return c.Next()
	})
	app.Delete("/api/v1/agents/:id", handler.DeleteAgent)

	resp, err := app.Test(httptest.NewRequest("DELETE", "/api/v1/agents/"+agentID.String(), nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func (f *deleteListFixture) agentRowExists(t *testing.T, id uuid.UUID) bool {
	t.Helper()
	return agentDeleteRouteRowExists(t, f.db, context.Background(), "agents", id)
}

// entry reads the agent's row of deleted_agent_revocations.
func (f *deleteListFixture) entry(t *testing.T, id uuid.UUID) (time.Time, bool) {
	t.Helper()
	var at time.Time
	err := f.db.QueryRow(`SELECT revoked_at FROM deleted_agent_revocations WHERE agent_id = $1`, id).Scan(&at)
	if err == sql.ErrNoRows {
		return time.Time{}, false
	}
	require.NoError(t, err)
	return at, true
}

// live reads LiveRevoked for the list's entry life and returns the time the
// agent's entry counts from.
func (f *deleteListFixture) live(t *testing.T, id uuid.UUID) (time.Time, bool) {
	t.Helper()
	agents, err := f.list.LiveRevoked(context.Background(), application.IssuerRevocationEntryLife)
	require.NoError(t, err)
	var at time.Time
	found := 0
	for _, agent := range agents {
		if agent.ID == id {
			at = agent.RevokedAt
			found++
		}
	}
	require.LessOrEqual(t, found, 1, "an agent is listed once")
	return at, found == 1
}

// deleteListDocument is a signed list as a reader decodes it.
type deleteListDocument struct {
	Number      int64 `json:"crlNumber"`
	Revocations []struct {
		AgentDID  string `json:"agentDid"`
		Reason    string `json:"reason"`
		RevokedAt string `json:"revokedAt"`
	} `json:"revocations"`
}

// signedList returns a signed list over the database, built by its first Sync.
func (f *deleteListFixture) signedList(t *testing.T) *application.IssuerRevocationList {
	t.Helper()
	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	kv, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)
	ring, err := crypto.LoadSigningKeyRing(kv, func(string) string { return "" })
	require.NoError(t, err)
	list, err := application.NewIssuerRevocationList(f.list, ring.Key(crypto.PurposeATCIssuer), nil)
	require.NoError(t, err)
	return list
}

func readDeleteListDocument(t *testing.T, list *application.IssuerRevocationList) deleteListDocument {
	t.Helper()
	held := list.Held()
	require.NotNil(t, held, "no signed list is held")
	var doc deleteListDocument
	require.NoError(t, json.Unmarshal(held.Body, &doc))
	return doc
}

// signedEntry returns the revokedAt text of the agent's entry on the list held.
func signedEntry(t *testing.T, list *application.IssuerRevocationList, id uuid.UUID) (string, bool) {
	t.Helper()
	for _, entry := range readDeleteListDocument(t, list).Revocations {
		if entry.AgentDID == "did:aip:aim_"+id.String() {
			assert.Equal(t, "revoked", entry.Reason, "an entry's reason is always revoked")
			return entry.RevokedAt, true
		}
	}
	return "", false
}

// unsignedListNames reports how often GET /api/v1/revocations names the agent.
func (f *deleteListFixture) unsignedListNames(t *testing.T, id uuid.UUID) int {
	t.Helper()
	app := fiber.New()
	app.Get("/api/v1/revocations", NewLifecycleHandler(f.service, f.agents).GetRevocationList)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/revocations", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var body struct {
		Revocations []struct {
			AgentID uuid.UUID `json:"agentId"`
			Reason  string    `json:"reason"`
		} `json:"revocations"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	named := 0
	for _, entry := range body.Revocations {
		if entry.AgentID == id {
			assert.Equal(t, "revoked", entry.Reason)
			named++
		}
	}
	return named
}

// A verified, a pending and a suspended agent, each deleted through the
// route: the row is gone, LiveRevoked and the next signed list carry the id
// with the time of the delete, GET /api/v1/revocations lists it, and one
// revocation request for it was stored. The list number rises and the list is
// rebuilt by the delete, and by nothing after it.
func TestAgentDeleteRouteListsTheDeletedAgentAndAsksTheRegistryToRevoke(t *testing.T) {
	for _, status := range []string{"verified", "pending", "suspended"} {
		t.Run(status, func(t *testing.T) {
			f := newDeleteListFixture(t)
			ctx := context.Background()
			id := f.agent(t, status, 0)

			list := f.signedList(t)
			built, err := list.Sync(ctx)
			require.NoError(t, err)
			require.True(t, built, "the first sync builds a list")
			before := readDeleteListDocument(t, list).Number
			_, listed := signedEntry(t, list, id)
			require.False(t, listed, "an agent that is neither revoked nor deleted is not listed")
			_, listed = f.live(t, id)
			require.False(t, listed)
			require.Zero(t, f.unsignedListNames(t, id))

			start := f.dbNow(t)
			require.Equal(t, fiber.StatusNoContent, f.deleteThroughRoute(t, id))
			end := f.dbNow(t)

			assert.False(t, f.agentRowExists(t, id), "the agent row must be gone")

			at, listed := f.live(t, id)
			require.True(t, listed, "LiveRevoked does not carry the deleted agent")
			assert.False(t, at.Before(start), "the entry counts from before the delete: %s < %s", at, start)
			assert.False(t, at.After(end), "the entry counts from after the delete: %s > %s", at, end)

			built, err = list.Sync(ctx)
			require.NoError(t, err)
			assert.True(t, built, "the delete did not rebuild the signed list")
			assert.Greater(t, readDeleteListDocument(t, list).Number, before, "the list number did not rise")
			text, listed := signedEntry(t, list, id)
			require.True(t, listed, "the signed list does not carry the deleted agent")
			signedAt, err := time.Parse(time.RFC3339, text)
			require.NoError(t, err)
			assert.False(t, signedAt.Before(at.Truncate(time.Minute)), "revokedAt is the time of the delete, rounded up to the minute")
			assert.False(t, signedAt.After(at.Add(time.Minute)), "revokedAt is the time of the delete, rounded up to the minute")

			assert.Equal(t, 1, f.unsignedListNames(t, id), "GET /api/v1/revocations names the deleted agent once")
			assert.Equal(t, 1, f.registry.requests(id), "one revocation request is stored for the deleted agent")
		})
	}
}

// An agent revoked five minutes ago is deleted: its entry stays on both lists
// with the time of the revocation, the signed list is not rebuilt because
// nothing on it changed, and no second Registry request is made.
func TestAgentDeleteRouteListsARevokedAgentFromItsRevocationAndAsksTheRegistryNothing(t *testing.T) {
	f := newDeleteListFixture(t)
	ctx := context.Background()
	id := f.agent(t, "revoked", 5*time.Minute)

	revokedAt, listed := f.live(t, id)
	require.True(t, listed)
	list := f.signedList(t)
	_, err := list.Sync(ctx)
	require.NoError(t, err)
	textBefore, listed := signedEntry(t, list, id)
	require.True(t, listed)

	require.Equal(t, fiber.StatusNoContent, f.deleteThroughRoute(t, id))
	assert.False(t, f.agentRowExists(t, id), "the agent row must be gone")

	at, listed := f.live(t, id)
	require.True(t, listed, "a revoked agent left the list when it was deleted")
	assert.True(t, at.Equal(revokedAt), "the entry counts from the revocation, not from the delete: %s, revoked %s", at, revokedAt)
	entryAt, written := f.entry(t, id)
	require.True(t, written)
	assert.True(t, entryAt.Equal(revokedAt))

	_, err = list.Sync(ctx)
	require.NoError(t, err)
	textAfter, listed := signedEntry(t, list, id)
	require.True(t, listed, "the signed list lost the revoked agent when it was deleted")
	assert.Equal(t, textBefore, textAfter)
	assert.Equal(t, 1, f.unsignedListNames(t, id))
	assert.Zero(t, f.registry.requests(id), "the request was made at the revocation; the delete makes no second one")
}

// An agent revoked longer ago than the entry life is deleted: the signed list
// does not carry it, as before the delete, and no Registry request is made.
func TestAgentDeleteRouteDoesNotListAnAgentRevokedLongerAgoThanTheEntryLife(t *testing.T) {
	f := newDeleteListFixture(t)
	ctx := context.Background()
	id := f.agent(t, "revoked", application.IssuerRevocationEntryLife+time.Minute)

	_, listed := f.live(t, id)
	require.False(t, listed)

	require.Equal(t, fiber.StatusNoContent, f.deleteThroughRoute(t, id))
	assert.False(t, f.agentRowExists(t, id))

	_, listed = f.live(t, id)
	assert.False(t, listed, "a delete put an agent back on the list whose entry had left it")
	list := f.signedList(t)
	_, err := list.Sync(ctx)
	require.NoError(t, err)
	_, listed = signedEntry(t, list, id)
	assert.False(t, listed)
	assert.Zero(t, f.registry.requests(id))
}

// An entry older than the entry life is not on the signed list. The sweep the
// hourly cleanup runs removes an entry once it is older than two entry lives,
// and never one the list still reads.
func TestDeletedAgentEntriesLeaveTheListAfterTheEntryLifeAndTheSweepRemovesOnlyThose(t *testing.T) {
	f := newDeleteListFixture(t)
	ctx := context.Background()
	life := application.IssuerRevocationEntryLife

	young, pastLife, pastSweep := uuid.New(), uuid.New(), uuid.New()
	t.Cleanup(func() {
		for _, id := range []uuid.UUID{young, pastLife, pastSweep} {
			_, _ = f.db.Exec(`DELETE FROM deleted_agent_revocations WHERE agent_id = $1`, id)
		}
	})
	for id, age := range map[uuid.UUID]time.Duration{
		young:     life - time.Minute,
		pastLife:  life + time.Minute,
		pastSweep: application.DeletedAgentEntrySweepAge + time.Minute,
	} {
		_, err := f.db.Exec(
			`INSERT INTO deleted_agent_revocations (agent_id, revoked_at)
			 VALUES ($1, statement_timestamp() - $2::double precision * INTERVAL '1 second')`,
			id, age.Seconds())
		require.NoError(t, err)
	}

	list := f.signedList(t)
	_, err := list.Sync(ctx)
	require.NoError(t, err)
	_, listed := signedEntry(t, list, young)
	assert.True(t, listed, "an entry younger than the entry life is on the signed list")
	for _, id := range []uuid.UUID{pastLife, pastSweep} {
		_, listed = signedEntry(t, list, id)
		assert.False(t, listed, "an entry older than the entry life is not on the signed list")
		_, listed = f.live(t, id)
		assert.False(t, listed)
	}

	_, err = application.SweepDeletedAgentEntries(ctx, f.list)
	require.NoError(t, err)

	_, kept := f.entry(t, pastSweep)
	assert.False(t, kept, "the sweep left an entry older than two entry lives")
	_, kept = f.entry(t, pastLife)
	assert.True(t, kept, "the sweep keeps a margin of one entry life past the one the list reads")
	_, kept = f.entry(t, young)
	assert.True(t, kept, "the sweep removed an entry the list still reads")
	_, listed = f.live(t, young)
	assert.True(t, listed)
	assert.Equal(t, 1, f.unsignedListNames(t, young))
}

// A delete of an id with no row writes no entry and makes no request, through
// the route, which answers that there is no such agent, and through the
// service.
func TestAgentDeleteOfAnIDWithNoRowListsNothingAndAsksTheRegistryNothing(t *testing.T) {
	f := newDeleteListFixture(t)
	id := uuid.New()
	t.Cleanup(func() { _, _ = f.db.Exec(`DELETE FROM deleted_agent_revocations WHERE agent_id = $1`, id) })

	assert.Equal(t, fiber.StatusNotFound, f.deleteThroughRoute(t, id))
	require.NoError(t, f.service.DeleteAgent(context.Background(), id))

	_, written := f.entry(t, id)
	assert.False(t, written, "a delete that removed no row wrote an entry")
	_, listed := f.live(t, id)
	assert.False(t, listed)
	assert.Zero(t, f.unsignedListNames(t, id))
	assert.Zero(t, f.registry.requests(id))
}

// When the entry cannot be written, the delete fails: the agent row is still
// there, nothing is listed and nothing is asked of the Registry. A check on
// the entries, created by this test for this agent's id and dropped when it
// ends, makes the database refuse the entry.
func TestAgentDeleteRouteKeepsTheAgentWhenItsEntryCannotBeWritten(t *testing.T) {
	f := newDeleteListFixture(t)
	id := f.agent(t, "verified", 0)

	constraint := "deleted_agent_revocations_test_" + f.tenant.suffix
	t.Cleanup(func() {
		_, _ = f.db.Exec(`ALTER TABLE deleted_agent_revocations DROP CONSTRAINT IF EXISTS ` + constraint)
	})
	_, err := f.db.Exec(`ALTER TABLE deleted_agent_revocations ADD CONSTRAINT ` + constraint +
		` CHECK (agent_id <> '` + id.String() + `'::uuid) NOT VALID`)
	require.NoError(t, err)

	assert.Equal(t, fiber.StatusInternalServerError, f.deleteThroughRoute(t, id))

	assert.True(t, f.agentRowExists(t, id), "the agent was deleted without its entry")
	_, written := f.entry(t, id)
	assert.False(t, written)
	assert.Zero(t, f.registry.requests(id), "a delete that failed asked the Registry to revoke")

	_, err = f.db.Exec(`ALTER TABLE deleted_agent_revocations DROP CONSTRAINT ` + constraint)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusNoContent, f.deleteThroughRoute(t, id))
	assert.False(t, f.agentRowExists(t, id))
	assert.Equal(t, 1, f.registry.requests(id))
}

// Deleting an agent and registering a new one with the same name works as
// before: the name is free at once, and the new agent is not on either list.
func TestAgentDeleteRouteFreesTheNameForANewRegistration(t *testing.T) {
	f := newDeleteListFixture(t)
	id := f.agent(t, "verified", 0)
	var name string
	require.NoError(t, f.db.QueryRow(`SELECT name FROM agents WHERE id = $1`, id).Scan(&name))

	require.Equal(t, fiber.StatusNoContent, f.deleteThroughRoute(t, id))

	again := &domain.Agent{
		OrganizationID: f.tenant.orgID,
		Name:           name,
		DisplayName:    "Agent Delete List Agent",
		Description:    "registered again under the name of a deleted agent",
		AgentType:      domain.AgentTypeAI,
		CreatedBy:      f.tenant.userID,
	}
	require.NoError(t, f.agents.Create(again), "the name of a deleted agent is free for a new registration")
	require.NotEqual(t, id, again.ID)

	_, listed := f.live(t, again.ID)
	assert.False(t, listed, "the new agent is on the list of the deleted one")
	assert.Zero(t, f.unsignedListNames(t, again.ID))
	_, listed = f.live(t, id)
	assert.True(t, listed, "the deleted agent stays listed after its name is taken again")
}
