package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
)

// The agent card is written on two primary routes, POST /a2a/agents/:id/card
// and its /refresh, and on three alias routes the SDKs call. The aliases ask a
// user for member or above, as the primary routes do; that a viewer is refused
// and a member admitted is pinned with the other routes of the gate, in
// a2aMemberOrAgentRoutes. These tests pin the rest: a role that is not a known
// one, a request with no credential, and what an agent credential is answered.

// cardAttestationTestKey returns the card-attestation key of a ring derived
// from a master key the test draws.
func cardAttestationTestKey(t *testing.T) *crypto.SigningKey {
	t.Helper()
	master := make([]byte, 32)
	_, err := rand.Read(master)
	require.NoError(t, err)
	kv, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(master))
	require.NoError(t, err)
	ring, err := crypto.LoadSigningKeyRing(kv, func(string) string { return "" })
	require.NoError(t, err)
	return ring.Key(crypto.PurposeCardAttestation)
}

// a2aCardAliasTargets are the three alias routes for agent, with a body that
// names it where the route reads the agent from the body.
func a2aCardAliasTargets(agent uuid.UUID) []a2aGatedRoute {
	id := agent.String()
	return []a2aGatedRoute{
		{fiber.MethodPost, "/api/v1/a2a/cards", "/api/v1/a2a/cards", `{"agentId":"` + id + `","cardUrl":"` + cardURLLocalhost + `"}`},
		{fiber.MethodPut, "/api/v1/a2a/cards/:id", "/api/v1/a2a/cards/" + id, `{}`},
		{fiber.MethodPost, "/api/v1/a2a/cards/:id/attestation", "/api/v1/a2a/cards/" + id + "/attestation", `{}`},
	}
}

func TestA2ACardAliasesRefuseARoleThatIsNotAKnownOne(t *testing.T) {
	f := newA2AGateFixture(t)
	for _, route := range a2aCardAliasTargets(uuid.New()) {
		for _, role := range []domain.UserRole{"service", "owner", ""} {
			t.Run(fmt.Sprintf("%s %s as %q", route.method, route.route, role), func(t *testing.T) {
				status, body := f.send(t, route, role)
				assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
				assert.Contains(t, body, memberRefusal)
			})
		}
	}
}

func TestA2ACardAliasesAnswerARequestWithNoCredential401(t *testing.T) {
	f := newCardURLFixture(t)
	for _, route := range a2aCardAliasTargets(f.agentID) {
		t.Run(route.method+" "+route.route, func(t *testing.T) {
			req := httptest.NewRequest(route.method, route.target, strings.NewReader(route.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := f.app.Test(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
		})
	}
}

// sendAsAgent sends route with an API key of the fixture's agent, through the
// /a2a group's own middleware.
func (f *cardURLFixture) sendAsAgent(t *testing.T, route a2aGatedRoute) (int, string) {
	t.Helper()
	req := httptest.NewRequest(route.method, route.target, strings.NewReader(route.body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "aim_test_card_alias_key")
	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

// expectAPIKey answers the group's API-key lookup with a key of the fixture's
// agent, created by an active member.
func (f *cardURLFixture) expectAPIKey() {
	f.mock.ExpectQuery(`FROM api_keys`).WillReturnRows(sqlmock.NewRows(
		[]string{"id", "organization_id", "agent_id", "user_id", "name", "is_active", "expires_at", "status",
			"user_status", "user_role", "user_deleted_at"},
	).AddRow(uuid.NewString(), f.orgID.String(), f.agentID.String(), f.userID.String(), "card", true, nil,
		string(domain.AgentStatusVerified), string(domain.UserStatusActive), string(domain.RoleMember), nil))
	f.mock.ExpectExec(`UPDATE api_keys SET last_used_at`).WillReturnResult(sqlmock.NewResult(0, 1))
}

// expectCardRefresh answers the reads and the write of a card refresh: the
// stored card, the agent, and the card's update.
func (f *cardURLFixture) expectCardRefresh() {
	now := time.Now().UTC()
	f.mock.ExpectQuery(`FROM a2a_agent_cards\s+WHERE agent_id = \$1`).WillReturnRows(sqlmock.NewRows([]string{
		"id", "agent_id", "card_url", "card_data", "card_hash", "protocol_version",
		"attestation_signature", "attestation_issued_at", "attestation_expires_at",
		"is_valid", "validation_error", "last_fetched_at", "fetch_count", "created_at", "updated_at",
		"attestation_key_id", "attestation_alg", "attestation_format",
	}).AddRow(
		uuid.NewString(), f.agentID.String(), "inline://"+f.agentID.String(), []byte(`{"name":"card-agent"}`), strings.Repeat("ab", 32), "0.3",
		nil, nil, nil,
		true, nil, nil, 1, now, now,
		nil, nil, nil,
	))
	f.expectAgentLookup()
	f.mock.ExpectQuery(`UPDATE a2a_agent_cards`).WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
}

// An agent credential carries no role. On each alias it passes the gate for
// its own ID and is answered by the handler: the two writes refuse the body
// sent here with their own 400, after the handler loaded the agent, and the
// attestation is refreshed, since an API key carries the user who created it
// and the handler records that user.
func TestA2ACardAliasesServeAnAgentItsOwnCard(t *testing.T) {
	expect := []struct {
		reads  func(f *cardURLFixture)
		status int
		body   string
	}{
		{func(f *cardURLFixture) { f.expectAgentLookup(); f.expectAgentLookup() }, fiber.StatusBadRequest, "cardUrl must be a public http or https URL"},
		{func(f *cardURLFixture) { f.expectAgentLookup() }, fiber.StatusBadRequest, "cardUrl or cardData is required"},
		{func(f *cardURLFixture) { f.expectAgentLookup(); f.expectCardRefresh() }, fiber.StatusOK, "Attestation refreshed successfully"},
	}
	for i, want := range expect {
		f := newCardURLFixture(t)
		route := a2aCardAliasTargets(f.agentID)[i]
		t.Run(route.method+" "+route.route, func(t *testing.T) {
			f.expectAPIKey()
			want.reads(f)
			status, body := f.sendAsAgent(t, route)
			assert.Equal(t, want.status, status, "body: %s", body)
			assert.Contains(t, body, want.body)
			assert.NoError(t, f.mock.ExpectationsWereMet(), "the request must reach the handler")
		})
	}
}

// An agent credential that names another agent is refused before any lookup of
// that agent: sqlmock fails a query it was not told to expect.
func TestA2ACardAliasesRefuseAnAgentAnotherAgentsCard(t *testing.T) {
	f := newCardURLFixture(t)
	for _, route := range a2aCardAliasTargets(uuid.New()) {
		t.Run(route.method+" "+route.route, func(t *testing.T) {
			f.expectAPIKey()
			status, body := f.sendAsAgent(t, route)
			assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
			assert.Contains(t, body, `"reasonCode":"`+middleware.AgentPathMismatchReasonCode+`"`)
			assert.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

// The primary routes keep MemberMiddleware, which needs a role: they answer an
// agent credential 401 for its own ID too.
func TestA2APrimaryCardRoutesAnswerAnAgentCredential401(t *testing.T) {
	f := newCardURLFixture(t)
	for _, path := range []string{"card", "card/refresh"} {
		t.Run("POST /a2a/agents/:id/"+path, func(t *testing.T) {
			f.expectAPIKey()
			status, body := f.sendAsAgent(t, a2aGatedRoute{
				method: fiber.MethodPost, target: "/api/v1/a2a/agents/" + f.agentID.String() + "/" + path, body: `{}`,
			})
			assert.Equal(t, fiber.StatusUnauthorized, status, "body: %s", body)
			assert.Contains(t, body, "Authentication required")
		})
	}
}
