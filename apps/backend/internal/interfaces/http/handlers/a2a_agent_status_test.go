package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A member's request that would make the server sign, attest or vouch for an
// agent whose status does not permit it is answered 403 with one fixed body,
// on every route that reaches the A2A service for it. The status is named to
// a caller of the agent's organization, which each route has checked before
// the service is reached; for an agent of another organization, which only
// POST /attestations can name, the body names no status.
//
// The rows below carry the status the product's revoke operation stores,
// domain.AgentStatusRevoked: the application tests hold
// AgentService.RevokeAgent to storing it.

var a2aStatusesThatDoNotPermit = []domain.AgentStatus{
	domain.AgentStatusSuspended,
	domain.AgentStatusRevoked,
	domain.AgentStatus("disabled"),
}

type a2aStatusFixture struct {
	t     *testing.T
	mock  sqlmock.Sqlmock
	h     *A2AHandler
	vault *crypto.KeyVault
}

// newA2AStatusFixture is the handler over the real A2A service and one mock
// database, matched in any order. first registers the statement a test asks
// about, so that it is the one the mock names when it did not run.
func newA2AStatusFixture(t *testing.T, first func(sqlmock.Sqlmock)) *a2aStatusFixture {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)
	if first != nil {
		first(mock)
	}
	// The vault newA2AFailureHandler gives the service.
	vault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32)))
	require.NoError(t, err)
	return &a2aStatusFixture{t: t, mock: mock, h: newA2AFailureHandler(t, db, a2aRecordOwned), vault: vault}
}

// agent answers every read of a new agent of orgID in status and returns its
// ID. The server holds the agent's private key.
func (f *a2aStatusFixture) agent(orgID uuid.UUID, status domain.AgentStatus) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	pair, err := crypto.GenerateEd25519KeyPair()
	require.NoError(f.t, err)
	encoded := crypto.EncodeKeyPair(pair)
	encrypted, err := f.vault.EncryptPrivateKey(id, encoded.PrivateKeyBase64)
	require.NoError(f.t, err)
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		f.mock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(id).WillReturnRows(
			sqlmock.NewRows(a2aAgentColumns).AddRow(
				id.String(), orgID.String(), "billing-agent", "Billing Agent", nil, "ai_agent", string(status), nil,
				encoded.PublicKeyBase64, encrypted, "Ed25519", nil, nil, nil,
				0.8, nil, nil, []byte(`[]`), nil, at, at, a2aUser.String(), nil,
				nil, nil, nil, nil, nil,
				nil, nil, false, nil, nil, nil,
				"", "", nil, nil,
				nil, "", "",
				int64(0), false, nil,
				nil, nil, nil,
			))
	}
	return id
}

// ran reports whether the statement the fixture registered first ran.
func (f *a2aStatusFixture) ran(statement string) bool {
	err := f.mock.ExpectationsWereMet()
	return err == nil || !strings.Contains(err.Error(), statement)
}

// asMember is a member's token: a user of the caller's organization and no
// agent credential.
func asMember(c fiber.Ctx) {
	c.Locals("organization_id", a2aCallerOrg)
	c.Locals("user_id", a2aUser)
}

func statusDeniedBody(status domain.AgentStatus) string {
	body, _ := json.Marshal(map[string]string{
		"error":      domain.AgentStatusDeniedMessage(status),
		"reasonCode": "agentStatusDenied",
	})
	return string(body)
}

type a2aStatusSignRoute struct {
	name, route string
	handler     func(*A2AHandler) fiber.Handler
	target      func(uuid.UUID) string
	body        func(uuid.UUID) string
}

var a2aStatusSignRoutes = []a2aStatusSignRoute{
	{
		name: "POST /api/v1/a2a/agents/:id/sign", route: "/api/v1/a2a/agents/:id/sign",
		handler: func(h *A2AHandler) fiber.Handler { return h.SignRequest },
		target:  func(id uuid.UUID) string { return "/api/v1/a2a/agents/" + id.String() + "/sign" },
		body:    func(uuid.UUID) string { return `{"method":"POST","path":"/api/v1/a2a/tasks","body":"{}"}` },
	},
	{
		name: "POST /api/v1/a2a/sign", route: "/api/v1/a2a/sign",
		handler: func(h *A2AHandler) fiber.Handler { return h.SignRequestAlt },
		target:  func(uuid.UUID) string { return "/api/v1/a2a/sign" },
		body: func(id uuid.UUID) string {
			return `{"agentId":"` + id.String() + `","method":"POST","path":"/api/v1/a2a/tasks","body":"{}"}`
		},
	},
}

func expectNonceWrite(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`INSERT INTO a2a_request_nonces`).WillReturnResult(sqlmock.NewResult(0, 1))
}

func TestA2ASignRoutesRefuseAnAgentWhoseStatusDoesNotPermit(t *testing.T) {
	for _, site := range a2aStatusSignRoutes {
		for _, status := range a2aStatusesThatDoNotPermit {
			t.Run(site.name+" "+string(status), func(t *testing.T) {
				f := newA2AStatusFixture(t, expectNonceWrite)
				id := f.agent(a2aCallerOrg, status)

				code, body := callA2A(t, site.handler(f.h), asMember, "POST", site.route, site.target(id), site.body(id))
				assert.Equal(t, fiber.StatusForbidden, code, "body: %s", body)
				assert.JSONEq(t, statusDeniedBody(status), body)
				assert.NotContains(t, body, "signature")
				assert.False(t, f.ran("a2a_request_nonces"), "a nonce was recorded for a refused request")
			})
		}
	}
}

func TestA2ASignRoutesSignForAVerifiedAndAPendingAgent(t *testing.T) {
	for _, site := range a2aStatusSignRoutes {
		for _, status := range []domain.AgentStatus{domain.AgentStatusVerified, domain.AgentStatusPending} {
			t.Run(site.name+" "+string(status), func(t *testing.T) {
				f := newA2AStatusFixture(t, expectNonceWrite)
				id := f.agent(a2aCallerOrg, status)

				code, body := callA2A(t, site.handler(f.h), asMember, "POST", site.route, site.target(id), site.body(id))
				require.Equal(t, fiber.StatusOK, code, "body: %s", body)
				var got map[string]any
				require.NoError(t, json.Unmarshal([]byte(body), &got))
				assert.NotEmpty(t, got["signature"], "body: %s", body)
				assert.False(t, f.ran("a2a_request_nonces"), "signing recorded the nonce of the signature it made: verification records it")
			})
		}
	}
}

func expectAttestationWrite(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`INSERT INTO a2a_agent_attestations`).WillReturnResult(sqlmock.NewResult(0, 1))
}

func postAttestation(t *testing.T, f *a2aStatusFixture, attesting, attested uuid.UUID) (int, string) {
	t.Helper()
	return callA2A(t, f.h.AttestSkill, asMember, "POST", "/api/v1/a2a/attestations", "/api/v1/a2a/attestations",
		`{"attestingAgentId":"`+attesting.String()+`","attestedAgentId":"`+attested.String()+`"}`)
}

func TestAttestSkillRouteRefusesAnAttestingAgentWhoseStatusDoesNotPermit(t *testing.T) {
	for _, status := range a2aStatusesThatDoNotPermit {
		t.Run(string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t, expectAttestationWrite)
			attesting := f.agent(a2aCallerOrg, status)
			attested := f.agent(a2aOtherOrg, domain.AgentStatusVerified)

			code, body := postAttestation(t, f, attesting, attested)
			assert.Equal(t, fiber.StatusForbidden, code, "body: %s", body)
			assert.JSONEq(t, statusDeniedBody(status), body)
			assert.False(t, f.ran("a2a_agent_attestations"), "an attestation row was written")
		})
	}
}

// The attested agent of the caller's own organization is refused with its
// status named.
func TestAttestSkillRouteRefusesAnAttestedAgentWhoseStatusDoesNotPermit(t *testing.T) {
	for _, status := range a2aStatusesThatDoNotPermit {
		t.Run(string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t, expectAttestationWrite)
			attesting := f.agent(a2aCallerOrg, domain.AgentStatusVerified)
			attested := f.agent(a2aCallerOrg, status)

			code, body := postAttestation(t, f, attesting, attested)
			assert.Equal(t, fiber.StatusForbidden, code, "body: %s", body)
			assert.JSONEq(t, statusDeniedBody(status), body)
			assert.False(t, f.ran("a2a_agent_attestations"), "an attestation row was written")
		})
	}
}

// The route scopes only the attesting agent to the caller's organization. An
// attested agent of another organization is refused all the same, and the
// answer does not say which status it is in.
func TestAttestSkillRouteRefusesAnotherOrganizationsAttestedAgentWithoutNamingItsStatus(t *testing.T) {
	for _, status := range a2aStatusesThatDoNotPermit {
		t.Run(string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t, expectAttestationWrite)
			attesting := f.agent(a2aCallerOrg, domain.AgentStatusVerified)
			attested := f.agent(a2aOtherOrg, status)

			code, body := postAttestation(t, f, attesting, attested)
			assert.Equal(t, fiber.StatusForbidden, code, "body: %s", body)
			assert.JSONEq(t, `{"error":"`+A2AOtherAgentStatusDeniedMessage+`","reasonCode":"agentStatusDenied"}`, body)
			assert.NotContains(t, body, string(status))
			assert.False(t, f.ran("a2a_agent_attestations"), "an attestation row was written")
		})
	}
}

func TestAttestSkillRouteAttestsBetweenAgentsWhoseStatusPermits(t *testing.T) {
	f := newA2AStatusFixture(t, expectAttestationWrite)
	attesting := f.agent(a2aCallerOrg, domain.AgentStatusVerified)
	attested := f.agent(a2aOtherOrg, domain.AgentStatusPending)

	code, body := postAttestation(t, f, attesting, attested)
	assert.Equal(t, fiber.StatusCreated, code, "body: %s", body)
	assert.True(t, f.ran("a2a_agent_attestations"), "the attestation row is written")
}

var a2aStatusCardColumns = []string{
	"id", "agent_id", "card_url", "card_data", "card_hash", "protocol_version",
	"attestation_signature", "attestation_issued_at", "attestation_expires_at",
	"is_valid", "validation_error", "last_fetched_at", "fetch_count", "created_at", "updated_at",
	"attestation_key_id", "attestation_alg", "attestation_format",
}

func expectCardAttestationWrite(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`UPDATE a2a_agent_cards SET`).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now().UTC()))
}

// card answers the read of agentID's card: one whose attestation has expired.
func (f *a2aStatusFixture) card(agentID uuid.UUID) {
	expired := time.Now().UTC().Add(-time.Hour)
	f.mock.ExpectQuery(`FROM a2a_agent_cards\s+WHERE agent_id = \$1`).WithArgs(agentID).WillReturnRows(
		sqlmock.NewRows(a2aStatusCardColumns).AddRow(
			uuid.New().String(), agentID.String(), "inline://"+agentID.String(), []byte(`{"name":"billing-agent"}`), strings.Repeat("ab", 32), "1.0.0",
			"b2xkLXNpZ25hdHVyZQ==", expired.Add(-24*time.Hour), expired,
			true, nil, nil, 1, expired, expired,
			"old-key", "Ed25519", "aim-card-attestation-v2",
		))
}

var a2aStatusRefreshRoutes = []struct {
	name, route string
	target      func(uuid.UUID) string
}{
	{"POST /api/v1/a2a/agents/:id/card/refresh", "/api/v1/a2a/agents/:id/card/refresh",
		func(id uuid.UUID) string { return "/api/v1/a2a/agents/" + id.String() + "/card/refresh" }},
	{"POST /api/v1/a2a/cards/:id/attestation", "/api/v1/a2a/cards/:id/attestation",
		func(id uuid.UUID) string { return "/api/v1/a2a/cards/" + id.String() + "/attestation" }},
}

func TestCardAttestationRefreshRoutesRefuseAnAgentWhoseStatusDoesNotPermitAndLeaveTheCard(t *testing.T) {
	for _, site := range a2aStatusRefreshRoutes {
		for _, status := range a2aStatusesThatDoNotPermit {
			t.Run(site.name+" "+string(status), func(t *testing.T) {
				f := newA2AStatusFixture(t, expectCardAttestationWrite)
				id := f.agent(a2aCallerOrg, status)
				f.card(id)

				code, body := callA2A(t, f.h.RefreshCardAttestation, asMember, "POST", site.route, site.target(id), "")
				assert.Equal(t, fiber.StatusForbidden, code, "body: %s", body)
				assert.JSONEq(t, statusDeniedBody(status), body)
				assert.False(t, f.ran("UPDATE a2a_agent_cards"), "the card's attestation was written")
			})
		}
	}
}

func TestCardAttestationRefreshRoutesRefreshAVerifiedAgentsCard(t *testing.T) {
	for _, site := range a2aStatusRefreshRoutes {
		t.Run(site.name, func(t *testing.T) {
			f := newA2AStatusFixture(t, expectCardAttestationWrite)
			id := f.agent(a2aCallerOrg, domain.AgentStatusVerified)
			f.card(id)

			code, body := callA2A(t, f.h.RefreshCardAttestation, asMember, "POST", site.route, site.target(id), "")
			assert.Equal(t, fiber.StatusOK, code, "body: %s", body)
			assert.True(t, f.ran("UPDATE a2a_agent_cards"), "the card's attestation is written")
		})
	}
}

// The two card registration routes that take a document reach the service
// for an agent of the caller's organization and refuse it the same way.
func TestCardRegistrationRoutesRefuseAnAgentWhoseStatusDoesNotPermit(t *testing.T) {
	const doc = `{"cardData":{"name":"billing-agent","url":"https://agents.example.com/billing"}}`
	for _, status := range a2aStatusesThatDoNotPermit {
		t.Run("POST /api/v1/a2a/agents/:id/card "+string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t, nil)
			id := f.agent(a2aCallerOrg, status)
			code, body := callA2A(t, f.h.RegisterAgentCard, asMember, "POST", "/api/v1/a2a/agents/:id/card", "/api/v1/a2a/agents/"+id.String()+"/card", doc)
			assert.Equal(t, fiber.StatusForbidden, code, "body: %s", body)
			assert.JSONEq(t, statusDeniedBody(status), body)
		})
		t.Run("PUT /api/v1/a2a/cards/:id "+string(status), func(t *testing.T) {
			f := newA2AStatusFixture(t, nil)
			id := f.agent(a2aCallerOrg, status)
			code, body := callA2A(t, f.h.UpdateAgentCard, asMember, "PUT", "/api/v1/a2a/cards/:id", "/api/v1/a2a/cards/"+id.String(), doc)
			assert.Equal(t, fiber.StatusForbidden, code, "body: %s", body)
			assert.JSONEq(t, statusDeniedBody(status), body)
		})
	}
}

// POST /api/v1/a2a/security/check lists the revoked-agent violation for a
// requesting agent whose status does not permit, and for such a target.
func TestSecurityCheckRouteListsTheRevokedAgentViolationByStatus(t *testing.T) {
	check := func(t *testing.T, requesting, target domain.AgentStatus) map[string]any {
		t.Helper()
		f := newA2AStatusFixture(t, nil)
		requestingID, targetID := f.agent(a2aCallerOrg, requesting), f.agent(a2aOtherOrg, target)
		code, body := callA2A(t, f.h.CheckSecurity, asMember, "POST", "/api/v1/a2a/security/check", "/api/v1/a2a/security/check",
			`{"requestingAgentId":"`+requestingID.String()+`","targetAgentId":"`+targetID.String()+`"}`)
		require.Equal(t, fiber.StatusOK, code, "body: %s", body)
		var got map[string]any
		require.NoError(t, json.Unmarshal([]byte(body), &got))
		return got
	}
	revokedAgent := string(domain.A2AViolationRevokedAgent)

	got := check(t, domain.AgentStatusRevoked, domain.AgentStatusVerified)
	assert.Contains(t, got["violations"], revokedAgent)
	assert.Contains(t, got["reason"], "requesting agent")

	got = check(t, domain.AgentStatusVerified, domain.AgentStatusSuspended)
	assert.Contains(t, got["violations"], revokedAgent)
	assert.Contains(t, got["reason"], "target agent")
	assert.NotContains(t, got["reason"], "suspended", "another organization's target has its status unnamed")

	got = check(t, domain.AgentStatusVerified, domain.AgentStatusVerified)
	assert.NotContains(t, got["violations"], revokedAgent)
}
