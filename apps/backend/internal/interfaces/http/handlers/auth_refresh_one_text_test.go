package handlers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refreshSecondTexts returns other texts of the same signed token: the
// signature part spelt another way for the same signature bytes.
func refreshSecondTexts(t *testing.T, token string) map[string]string {
	t.Helper()
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	cut := strings.LastIndex(token, ".") + 1
	head, signature := token[:cut], token[cut:]
	last := strings.IndexByte(alphabet, signature[len(signature)-1])
	require.True(t, len(signature) == 43 && last >= 0 && last%4 == 0, "the signature is not as the encoder writes it")
	return map[string]string{
		"stray bits in the last character": head + signature[:len(signature)-1] + string(alphabet[last+1]),
		"a line break in the signature":    head + signature[:20] + "\n" + signature[20:],
		"a line break at the end":          token + "\n",
	}
}

// The sdk_tokens row of a refresh token is found by the hash of the token's
// text. A second text of the same token has another hash, so it must not
// pass the signature check: with no revocation store, the row is the only
// place that says a recovered credential was revoked. A revoked recovered
// credential is refused in every text, and so is the SDK-download token it
// was recovered from; neither refresh nor recovery mints anything for one.
func TestRefreshToken_SecondTextOfARevokedCredentialIsRefused(t *testing.T) {
	f := newSDKFamilyFixture(t, nil)
	s1 := f.downloadSDK(t)
	require.NoError(t, f.repo.Revoke(f.repo.row(s1).ID, "user_revoked"))

	status, body := f.recoverWith(t, s1)
	require.Equal(t, fiber.StatusOK, status, body)
	var recovered struct {
		RefreshToken string `json:"refreshToken"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &recovered))
	require.NotEmpty(t, recovered.RefreshToken)
	row := f.repo.row(recovered.RefreshToken)
	require.NotNil(t, row, "the recovered credential has a row")
	require.NoError(t, f.repo.Revoke(row.ID, "user_revoked"))
	rows := len(f.repo.rows)

	_, status = postRefresh(t, f.refresh, recovered.RefreshToken)
	require.Equal(t, fiber.StatusUnauthorized, status, "the revoked credential as it was minted")

	for _, token := range []string{recovered.RefreshToken, s1} {
		for spelling, text := range refreshSecondTexts(t, token) {
			require.Nil(t, f.repo.row(text), "the second text has another hash")
			body, status := postRefreshRaw(t, f.refresh, text)
			assert.Equal(t, fiber.StatusUnauthorized, status, spelling)
			assert.NotContains(t, body, "accessToken", spelling)

			status, body = f.recoverWith(t, text)
			assert.NotEqual(t, fiber.StatusOK, status, spelling)
			assert.NotContains(t, body, "accessToken", spelling)
		}
	}
	assert.Len(t, f.repo.rows, rows, "no row was made for a second text")
}

// A live SDK token in a second text is refused too, and its row stays live
// for the text it was minted in.
func TestRefreshToken_SecondTextOfALiveSDKTokenIsRefused(t *testing.T) {
	f := newSDKFamilyFixture(t, nil)
	s1 := f.downloadSDK(t)
	for spelling, text := range refreshSecondTexts(t, s1) {
		_, status := postRefreshRaw(t, f.refresh, text)
		assert.Equal(t, fiber.StatusUnauthorized, status, spelling)
	}
	require.True(t, f.repo.row(s1).IsActive())
	out, status := postRefresh(t, f.refresh, s1)
	require.Equal(t, fiber.StatusOK, status)
	require.True(t, out.Rotated)
}
