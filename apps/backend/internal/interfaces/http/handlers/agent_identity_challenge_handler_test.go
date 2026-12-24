package handlers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The AIP section 5.1 exchange over HTTP: a relying party asks for a challenge,
// the agent signs it, and the relying party sends both bodies back.

type identityChallengeAgentMap map[uuid.UUID]*domain.Agent

func (m identityChallengeAgentMap) GetAgent(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
	if a, ok := m[id]; ok {
		return a, nil
	}
	return nil, errors.New("agent not found")
}

// identityChallengeRows holds the challenges the handler stored, by nonce.
type identityChallengeRows map[string]*domain.AgentIdentityChallenge

func (r identityChallengeRows) Create(_ context.Context, c *domain.AgentIdentityChallenge) error {
	r[c.Nonce] = c
	return nil
}

func (r identityChallengeRows) Get(_ context.Context, orgID, agentID uuid.UUID, nonce string) (*domain.AgentIdentityChallenge, error) {
	if c, ok := r[nonce]; ok && c.OrganizationID == orgID && c.AgentID == agentID {
		return c, nil
	}
	return nil, domain.ErrAgentIdentityChallengeNotFound
}

func (r identityChallengeRows) Consume(_ context.Context, _, _ uuid.UUID, nonce string, now time.Time) (bool, error) {
	if r[nonce].UsedAt != nil {
		return false, nil
	}
	r[nonce].UsedAt = &now
	return true, nil
}

func (r identityChallengeRows) DeleteExpired(context.Context, time.Time) (int64, error) {
	return 0, nil
}

// identityChallengeApp serves the two routes to a caller of callerOrg.
func identityChallengeApp(t *testing.T, callerOrg uuid.UUID, agent *domain.Agent, rows identityChallengeRows) func(path, body string) (int, map[string]any) {
	t.Helper()
	h := NewAgentIdentityChallengeHandler(identityChallengeAgentMap{agent.ID: agent}, rows)
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", callerOrg)
		return c.Next()
	})
	app.Post("/agents/:id/challenge", h.Issue)
	app.Post("/agents/:id/challenge/verify", h.Verify)
	return func(path, body string) (int, map[string]any) {
		resp, err := app.Test(httptest.NewRequest("POST", path, bytes.NewBufferString(body)))
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var answer map[string]any
		require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
		if resp.StatusCode < 300 {
			assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
		}
		return resp.StatusCode, answer
	}
}

func challengedAgent(t *testing.T) (*domain.Agent, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	encoded := base64.StdEncoding.EncodeToString(pub)
	return &domain.Agent{ID: uuid.New(), OrganizationID: uuid.New(), Status: domain.AgentStatusVerified, PublicKey: &encoded}, priv
}

// signChallenge returns the transcript body for the challenge, signed with key.
func signChallenge(t *testing.T, challenge map[string]any, key ed25519.PrivateKey) string {
	t.Helper()
	response := map[string]any{"keyId": challenge["agentDid"].(string) + "#key-1", "signedAt": challenge["issuedAt"], "algorithm": "Ed25519"}
	var signed []string
	for _, name := range []string{"challenge", "agentDid", "nonce", "issuedAt", "expiresAt"} {
		response[name] = challenge[name]
		signed = append(signed, challenge[name].(string))
	}
	response["signature"] = base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, []byte(strings.Join(signed, "|"))))
	response["publicKey"] = base64.RawStdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	raw, err := json.Marshal(map[string]any{"challenge": challenge, "response": response})
	require.NoError(t, err)
	return string(raw)
}

func TestTheAIPExchangeOverHTTP(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://aim.opena2a.org")
	agent, key := challengedAgent(t)
	post := identityChallengeApp(t, agent.OrganizationID, agent, identityChallengeRows{})
	path := "/agents/" + agent.ID.String() + "/challenge"

	status, challenge := post(path, "")
	require.Equal(t, 201, status, "%v", challenge)
	names := make([]string, 0, len(challenge))
	for name := range challenge {
		names = append(names, name)
	}
	assert.ElementsMatch(t, []string{"challenge", "agentDid", "nonce", "issuedAt", "expiresAt", "issuerDid"}, names)
	assert.Equal(t, fetchDiscovery(t, "aim.opena2a.org")["providerDid"], challenge["issuerDid"],
		"the issuer is the provider the discovery document names")

	_, otherKey := challengedAgent(t)
	status, answer := post(path+"/verify", signChallenge(t, challenge, otherKey))
	assert.Equal(t, 422, status)
	assert.Equal(t, "REJECT", answer["verifyResult"])
	assert.Equal(t, "UNTRUSTED_KEY", answer["rejectCategory"])

	status, answer = post(path+"/verify", "{}")
	assert.Equal(t, 400, status)
	assert.Equal(t, "PARSE_ERROR", answer["rejectCategory"])

	transcript := signChallenge(t, challenge, key)
	status, answer = post(path+"/verify", transcript)
	assert.Equal(t, 200, status, "%v", answer)
	assert.Equal(t, map[string]any{"verifyResult": "ACCEPT", "agentId": agent.ID.String(),
		"agentDid": challenge["agentDid"], "agentStatus": "verified"}, answer)

	status, answer = post(path+"/verify", transcript)
	assert.Equal(t, 422, status)
	assert.Equal(t, "NONCE_REPLAY", answer["rejectCategory"])
}

// An agent of another organization is answered as one that does not exist.
func TestTheAIPExchangeStaysInsideTheOrganization(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://aim.opena2a.org")
	agent, _ := challengedAgent(t)
	rows := identityChallengeRows{}
	post := identityChallengeApp(t, uuid.New(), agent, rows)
	for _, route := range []string{"/challenge", "/challenge/verify"} {
		status, foreign := post("/agents/"+agent.ID.String()+route, "{}")
		assert.Equal(t, 404, status, route)
		status, unknown := post("/agents/"+uuid.NewString()+route, "{}")
		assert.Equal(t, 404, status, route)
		assert.Equal(t, unknown, foreign, route)
		status, _ = post("/agents/not-an-id"+route, "{}")
		assert.Equal(t, 400, status, route)
	}
	assert.Empty(t, rows)
}

func TestAChallengeThatCannotBeIssuedSaysWhy(t *testing.T) {
	agent, _ := challengedAgent(t)

	t.Setenv("FRONTEND_URL", "https://:3000")
	status, answer := identityChallengeApp(t, agent.OrganizationID, agent, identityChallengeRows{})("/agents/"+agent.ID.String()+"/challenge", "")
	assert.Equal(t, 503, status, "%v", answer)

	t.Setenv("FRONTEND_URL", "https://aim.opena2a.org")
	agent.Status = domain.AgentStatusRevoked
	status, answer = identityChallengeApp(t, agent.OrganizationID, agent, identityChallengeRows{})("/agents/"+agent.ID.String()+"/challenge", "")
	assert.Equal(t, 409, status, "%v", answer)
}
