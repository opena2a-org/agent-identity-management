package auth

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tokenSecondTexts returns other texts of the same signed token: the
// signature part spelt another way for the same signature bytes. An
// HMAC-SHA256 signature is 32 bytes, 43 characters of base64url whose last
// character carries two bits that are no part of the signature.
func tokenSecondTexts(t *testing.T, token string) map[string]string {
	t.Helper()
	cut := strings.LastIndex(token, ".") + 1
	head, signature := token[:cut], token[cut:]
	last := strings.IndexByte(base64URLAlphabet, signature[len(signature)-1])
	require.True(t, len(signature) == 43 && last >= 0 && last%4 == 0, "the signature is not as the encoder writes it")
	return map[string]string{
		"stray bits in the last character": head + signature[:len(signature)-1] + string(base64URLAlphabet[last+1]),
		"padding":                          token + "=",
		"a line break in the signature":    head + signature[:20] + "\n" + signature[20:],
		"a line break at the end":          token + "\n",
		"a line break in the claims":       token[:cut-5] + "\r\n" + token[cut-5:],
	}
}

// A session, refresh or SDK token has one text. The sdk_tokens row of a
// refresh token is found by the hash of its text, so a second text of the
// same token that still passed would miss its row: its use, its revocation
// and its family would not be read. Every other spelling of the signature is
// refused, by ValidateToken and by GetTokenID.
func TestToken_HasOneAcceptedText(t *testing.T) {
	setupJWTTest(t)
	service := NewJWTService()
	userID, orgID := uuid.NewString(), uuid.NewString()

	access, refresh, err := service.GenerateTokenPair(userID, orgID, "one@example.com", "member")
	require.NoError(t, err)
	sdk, err := service.GenerateSDKRefreshToken(userID, orgID, "one@example.com", "member")
	require.NoError(t, err)

	for name, token := range map[string]string{"access": access, "refresh": refresh, "sdk": sdk} {
		claims, err := service.ValidateToken(token)
		require.NoError(t, err, name)
		id, err := service.GetTokenID(token)
		require.NoError(t, err, name)
		require.Equal(t, claims.ID, id)

		for spelling, text := range tokenSecondTexts(t, token) {
			t.Run(name+"/"+spelling, func(t *testing.T) {
				require.NotEqual(t, token, text)
				got, err := service.ValidateToken(text)
				assert.Error(t, err, "ValidateToken accepted a second text of the token")
				assert.Nil(t, got)
				id, err := service.GetTokenID(text)
				assert.Error(t, err, "GetTokenID read a second text of the token")
				assert.Empty(t, id)
			})
		}
	}
}
