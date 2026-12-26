package application

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A registration body cannot name an outside identity: the member of
// CreateAgentRequest that holds one is set by the workload enrolment only, and
// is no member of the request's JSON.
func TestCreateAgentRequestDoesNotReadAnExternalIdentity(t *testing.T) {
	var req CreateAgentRequest
	require.NoError(t, json.Unmarshal([]byte(`{
		"name": "registered",
		"externalIdentity": {"issuer": "https://tokens.example.test", "subject": "job:1"},
		"ExternalIdentity": {"issuer": "https://tokens.example.test", "subject": "job:1"},
		"external_identity": {"issuer": "https://tokens.example.test", "subject": "job:1"}
	}`), &req))
	assert.Equal(t, "registered", req.Name)
	assert.Nil(t, req.ExternalIdentity)
}
