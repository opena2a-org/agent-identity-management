//go:build integration

package repository

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The warning flag and the enforcement mode of an event survive the round trip
// through every read, a change of the organization's mode and the update that
// replaces the event's metadata; the statistics count a warned action once.
func TestVerificationEventWarning_RoundTrip(t *testing.T) {
	f := newSourceFixture(t)
	create := func(mode domain.EnforcementMode, warned bool, metadata map[string]interface{}) uuid.UUID {
		event := &domain.VerificationEvent{
			OrganizationID: f.orgID, AgentID: &f.agentID, Protocol: domain.VerificationProtocolA2A,
			VerificationType: domain.VerificationTypeCapability, Status: domain.VerificationEventStatusSuccess,
			InitiatorType: domain.InitiatorTypeAgent, StartedAt: time.Now(), Source: domain.VerificationEventSourceService,
			AllowedWithWarning: warned, EnforcementMode: mode, Metadata: metadata,
		}
		require.NoError(t, f.repo.Create(event))
		return event.ID
	}
	warned := create(domain.EnforcementModeStrict, true, map[string]interface{}{"warningReason": "no permission", "resource": "trip"})
	unnamed := create("", false, nil)

	_, err := f.db.Exec(`UPDATE organizations SET enforcement_mode = 'strict' WHERE id = $1`, f.orgID)
	require.NoError(t, err)

	check := func(events []*domain.VerificationEvent) {
		t.Helper()
		require.Len(t, events, 2)
		for _, event := range events {
			assert.Equal(t, event.ID == warned, event.AllowedWithWarning)
			want := domain.EnforcementModeStrict
			if event.ID == unnamed {
				want = domain.EnforcementModeMonitoring // the organization's mode when it was written
			}
			assert.Equal(t, want, event.EnforcementMode)
		}
	}
	events, _, err := f.repo.GetByOrganization(f.orgID, 10, 0)
	require.NoError(t, err)
	check(events)
	events, _, err = f.repo.GetByAgent(f.agentID, 10, 0)
	require.NoError(t, err)
	check(events)
	events, err = f.repo.GetRecentEvents(f.orgID, 10)
	require.NoError(t, err)
	check(events)
	events, _, _, err = f.repo.SearchAdminVerifications(f.orgID, domain.VerificationQueryParams{Status: "approved"})
	require.NoError(t, err)
	check(events)

	stats, err := f.repo.GetStatistics(f.orgID, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, stats.SuccessCount)
	assert.Equal(t, 1, stats.AllowedWithWarningCount)

	require.NoError(t, f.repo.UpdateResult(warned, domain.VerificationResultExpired, nil, map[string]interface{}{"expiredAt": "later"}))
	event, err := f.repo.GetByID(warned)
	require.NoError(t, err)
	assert.True(t, event.AllowedWithWarning)
	assert.Equal(t, domain.EnforcementModeStrict, event.EnforcementMode)
	assert.Equal(t, map[string]interface{}{"allowedWithWarning": true, "enforcementMode": "strict",
		"warningReason": "no permission", "expiredAt": "later"}, event.Metadata)
}
