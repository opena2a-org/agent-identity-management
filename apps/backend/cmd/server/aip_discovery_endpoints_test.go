package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
)

// Every endpoint /.well-known/aip advertises is a route the server mounts, with
// the method a client calls it by. The document named /agents/{agentId}/trust,
// /agents/{agentId}/audit and /agents/{agentId}/challenge while none was served.
func TestEveryEndpointTheAIPDiscoveryDocumentAdvertisesIsServed(t *testing.T) {
	app := fiber.New()
	app.Get("/.well-known/aip", handlers.NewAIPHandler(nil).WellKnownAIP)
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/.well-known/aip", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	var doc struct {
		Endpoints map[string]string `json:"endpoints"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&doc))

	methods := map[string]string{
		"agents":       http.MethodGet,
		"challenge":    http.MethodPost,
		"verify":       http.MethodPost,
		"capabilities": http.MethodGet,
		"trustScore":   http.MethodGet,
		"atc":          http.MethodPost,
		"audit":        http.MethodGet,
		"didResolve":   http.MethodGet,
	}
	table := serverRouteTable(t)
	for name, path := range doc.Endpoints {
		method, known := methods[name]
		if assert.True(t, known, "add the method of the advertised endpoint %s to this test", name) {
			assert.True(t, answers(table, method, path), "%s is advertised as %s, and the server mounts no %s route there", name, path, method)
		}
	}
	assert.Len(t, doc.Endpoints, len(methods))

	assert.Equal(t, "/api/v1/agents/{agentId}/trust-score", doc.Endpoints["trustScore"])
	assert.Equal(t, "/api/v1/agents/{agentId}/audit-logs", doc.Endpoints["audit"])
	assert.Equal(t, doc.Endpoints["challenge"]+"/verify", doc.Endpoints["verify"],
		"verify is the check of the response to a challenge, not the manager's POST /agents/:id/verify")
}

// The five-minute cleanup deletes the expired identity challenges and logs how
// many, or the error.
func TestExpirationCleanup_DeletesExpiredAgentIdentityChallenges(t *testing.T) {
	for name, tc := range map[string]struct {
		expect func(*sqlmock.ExpectedExec)
		want   string
	}{
		"deleted": {func(e *sqlmock.ExpectedExec) { e.WillReturnResult(sqlmock.NewResult(0, 3)) },
			"Deleted 3 expired agent identity challenge(s)"},
		"failed": {func(e *sqlmock.ExpectedExec) { e.WillReturnError(errors.New("challenge sweep down")) },
			"challenge sweep down"},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := newSeedMock(t)
			logs := captureLog(t)
			expectVerificationSweep(mock).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			expectResetTokenSweep(mock).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`DELETE FROM agent_registration_challenges`).WillReturnResult(sqlmock.NewResult(0, 0))
			tc.expect(mock.ExpectExec(`^DELETE FROM agent_identity_challenges WHERE expires_at <= \$1$`))

			runExpirationCleanup(db)

			if !strings.Contains(logs.String(), tc.want) {
				t.Errorf("log does not carry %q:\n%s", tc.want, logs.String())
			}
		})
	}
}
