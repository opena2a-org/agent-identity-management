package handlers

// POST /api/v1/onboarding/bootstrap-tokens/exchange through the handler and the
// bootstrap token service, with a publicKey of a class the key helper refuses:
// the answer is 400 with the handler's error, no agent is created and the
// token is not consumed. The same token then registers an agent with a
// genuine key.

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key/ed25519keytest"
)

func TestBootstrapTokenHandler_ExchangeWithARefusedPublicKeyIs400AndCreatesNothing(t *testing.T) {
	rig := newBTRig(t)
	orgID := uuid.New()
	minted := rig.mint(t, orgID, uuid.New())

	refused := map[string][]byte{"off the curve": ed25519keytest.OffCurve()}
	for i, small := range ed25519key.SmallOrderEncodings() {
		refused["small order "+string(rune('a'+i))] = small
	}
	for name, key := range refused {
		t.Run(name, func(t *testing.T) {
			require.False(t, ed25519key.Acceptable(key))

			status, body, _ := rig.do(t, exchangeRequest(t, minted.Token, map[string]interface{}{
				"name": "bootstrapped", "publicKey": base64.StdEncoding.EncodeToString(key),
			}))

			assert.Equal(t, fiber.StatusBadRequest, status, "body: %v", body)
			assert.Equal(t, map[string]interface{}{"error": "publicKey must be a base64-encoded 32-byte Ed25519 public key"}, body)
			assert.Empty(t, rig.agents.inOrg(orgID), "no agent is created")
		})
	}

	// The control: the same token registers an agent with a genuine key.
	pub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	status, body, _ := rig.do(t, exchangeRequest(t, minted.Token, map[string]interface{}{
		"name": "bootstrapped", "publicKey": base64.StdEncoding.EncodeToString(pub),
	}))

	assert.Equal(t, fiber.StatusCreated, status, "body: %v", body)
	assert.Len(t, rig.agents.inOrg(orgID), 1)
}
