package siem

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// A declared purpose kept in an audit entry stays inside the deployment: the
// event forwarded to a SIEM holds none of its members, and the entry itself is
// left as it was.
func TestEventFromAuditLog_LeavesTheDeclaredPurposeOut(t *testing.T) {
	const planted = `<script>alert("p")</script> %s %n {0} ${jndi:x}`
	agentID := uuid.New()
	entry := &domain.AuditLog{
		ID:             uuid.New(),
		OrganizationID: uuid.New(),
		AgentID:        &agentID,
		Action:         domain.AuditAction("db:read"),
		ResourceType:   "agent_action",
		ResourceID:     agentID,
		Timestamp:      time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
		Metadata: map[string]interface{}{
			"resource":                            "customers",
			domain.AccessPurposeMetadataKey:       planted,
			domain.AccessPurposeRefMetadataKey:    "task-42-ref",
			domain.AccessPurposeSourceMetadataKey: domain.AccessPurposeSourceRequest,
		},
	}

	event := EventFromAuditLog(entry)
	raw, err := json.Marshal(event)
	require.NoError(t, err)

	for _, absent := range []string{"alert(", "jndi", "%n", "task-42-ref", "declaredPurpose", "purposeRef", "purposeSource"} {
		assert.NotContains(t, string(raw), absent)
	}
	assert.Contains(t, string(raw), `"resource":"customers"`, "the rest of the metadata is forwarded as before")
	assert.Equal(t, planted, entry.Metadata[domain.AccessPurposeMetadataKey], "the entry keeps the purpose unchanged")

	// An entry without a purpose is forwarded with its metadata as it is.
	plain := *entry
	plain.Metadata = map[string]interface{}{"resource": "customers"}
	plainRaw, err := json.Marshal(EventFromAuditLog(&plain))
	require.NoError(t, err)
	assert.JSONEq(t, string(plainRaw), string(raw))

	// An entry whose only metadata is the purpose forwards no metadata member.
	only := *entry
	only.Metadata = map[string]interface{}{domain.AccessPurposeMetadataKey: planted}
	assert.NotContains(t, EventFromAuditLog(&only).Details, "metadata")
}
