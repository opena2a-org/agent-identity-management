package handlers

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// The TypeScript and Java SDKs verify a request as the request pinned in
// sdk/typescript/tests/fixtures/sdk_requests/a2a_verify_request.json;
// verifyRequest.wire.test.ts and A2AVerifyRequestWireTest.java hold the clients
// to it. The test below holds the server to it: POST /a2a/verify binds every
// member, and a request with those members, signed now with the agent's key,
// verifies. The clients sent publicKey, method, path and body and no agentId or
// requestHash, so every request was looked up as the zero agent and answered
// 401 "agent not found".

func TestSDKVerifyRequestIsReadAndVerifiedByVerifyRequest(t *testing.T) {
	fx := readTSRequestFixture(t, "a2a_verify_request")
	require.Equal(t, fiber.MethodPost, fx.Method)
	require.Equal(t, "/api/v1/a2a/verify", fx.Path)
	requireBodyIsRequestType(t, fx, &application.VerifyA2ARequestRequest{})

	var pinned application.VerifyA2ARequestRequest
	decodeTSBody(t, fx, &pinned)
	require.NotEqual(t, uuid.Nil, pinned.AgentID)
	hash, err := hex.DecodeString(pinned.RequestHash)
	require.NoError(t, err)

	// The pinned timestamp is long past and the pinned signature is a
	// placeholder, so both are replaced; every other member is sent as pinned.
	var body map[string]any
	require.NoError(t, json.Unmarshal(fx.Body, &body))
	body["timestamp"] = time.Now().UTC().Unix()
	body["signature"] = base64.StdEncoding.EncodeToString(ed25519.Sign(a2aAgentKey, hash))
	sent, err := json.Marshal(body)
	require.NoError(t, err)

	agentDB, agentMock := newSQLMock(t)
	nonceDB, nonceMock := newSQLMock(t)
	cardDB, cardMock := newSQLMock(t)
	agentMock.ExpectQuery(`FROM agents\s+WHERE id = \$1`).WithArgs(pinned.AgentID).
		WillReturnRows(a2aAgentRow(a2aCallerOrg, domain.AgentStatusVerified))
	nonceMock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM a2a_request_nonces WHERE nonce = \$1\)`).WithArgs(pinned.Nonce).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	nonceMock.ExpectExec(`INSERT INTO a2a_request_nonces`).
		WithArgs(pinned.Nonce, pinned.AgentID, sqlmock.AnyArg(), sqlmock.AnyArg(), pinned.RequestHash,
			domain.A2AVerifiedRequestMark(pinned.AgentID, pinned.RequestHash)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	cardMock.ExpectQuery(`FROM a2a_agent_cards`).WithArgs(pinned.AgentID).WillReturnRows(sqlmock.NewRows(nil))

	svc := application.NewA2AService(
		repository.NewA2AAgentCardRepository(cardDB),
		nil, nil, nil, nil, nil,
		repository.NewA2ARequestNonceRepository(nonceDB),
		nil, nil, nil, nil,
		repository.NewAgentRepository(agentDB),
		noCapabilityGrants{},
		nil, nil,
	)
	app := fiber.New()
	app.Post(fx.Path, NewA2AHandler(svc, nil, nil).VerifyRequest)

	status, answer := sendTSRequest(t, app, fx.Method, fx.Path, sent)

	require.Equal(t, fiber.StatusOK, status, "answer: %v", answer)
	assert.Equal(t, true, answer["valid"])
	assert.Equal(t, "billing-agent", answer["agentName"])
	assert.NoError(t, agentMock.ExpectationsWereMet(), "the agent the body names is read")
	assert.NoError(t, nonceMock.ExpectationsWereMet(), "the body's nonce is checked and recorded")
}
