//go:build integration

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The warning flag and the enforcement mode against a real database, with
// migration 157 applied: every statement that writes a result leaves the flag
// false on an event that is not allowed, whatever the event held before and
// whatever the statement asked for, and every read answers what is stored.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestVerificationEventWarningIntegration ./internal/infrastructure/repository/...
//
// The background expiry's statement is in cmd/server; its test is
// TestExpireOldVerifications_ClearsTheWarningFlag there.

func storedWarning(t *testing.T, db *sql.DB, ctx context.Context, id uuid.UUID) (bool, sql.NullString) {
	t.Helper()
	var flag bool
	var mode sql.NullString
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT allowed_with_warning, enforcement_mode FROM verification_events WHERE id = $1`, id).Scan(&flag, &mode))
	return flag, mode
}

func TestVerificationEventWarningIntegration(t *testing.T) {
	db := a2aScopeTestDB(t)
	ctx := context.Background()
	repo := NewVerificationEventRepository(db)
	tenant := seedTenant(t, db, ctx, "warning")
	_, err := db.ExecContext(ctx, `UPDATE organizations SET enforcement_mode = 'monitoring' WHERE id = $1`, tenant.orgID)
	require.NoError(t, err)

	verified, denied, expired := domain.VerificationResultVerified, domain.VerificationResultDenied, domain.VerificationResultExpired

	// create writes an event through Create, asking for the warning flag.
	create := func(t *testing.T, status domain.VerificationEventStatus, result *domain.VerificationResult, mode *domain.EnforcementMode) *domain.VerificationEvent {
		t.Helper()
		agentID := tenant.agentID
		event := &domain.VerificationEvent{
			OrganizationID: tenant.orgID, AgentID: &agentID,
			Protocol: domain.VerificationProtocolA2A, VerificationType: domain.VerificationTypeCapability,
			Status: status, Result: result, InitiatorType: domain.InitiatorTypeAgent, StartedAt: time.Now(),
			Metadata: map[string]interface{}{}, Source: domain.VerificationEventSourceService,
			AllowedWithWarning: true, EnforcementMode: mode,
		}
		require.NoError(t, repo.Create(event))
		id := event.ID
		t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE id = $1`, id) })
		return event
	}

	// assertNoWarning holds the stored row and every read of the event to a
	// false flag.
	assertNoWarning := func(t *testing.T, id uuid.UUID) {
		t.Helper()
		flag, _ := storedWarning(t, db, ctx, id)
		assert.False(t, flag, "stored row")

		byID, err := repo.GetByID(id)
		require.NoError(t, err)
		assert.False(t, byID.AllowedWithWarning, "GetByID")

		find := func(events []*domain.VerificationEvent) *domain.VerificationEvent {
			for _, e := range events {
				if e.ID == id {
					return e
				}
			}
			return nil
		}
		byOrg, _, err := repo.GetByOrganization(tenant.orgID, 1000, 0)
		require.NoError(t, err)
		byAgent, _, err := repo.GetByAgent(tenant.agentID, 1000, 0)
		require.NoError(t, err)
		recent, err := repo.GetRecentEvents(tenant.orgID, 60)
		require.NoError(t, err)
		searched, _, _, err := repo.SearchAdminVerifications(tenant.orgID, domain.VerificationQueryParams{Limit: 1000})
		require.NoError(t, err)
		for name, events := range map[string][]*domain.VerificationEvent{
			"GetByOrganization": byOrg, "GetByAgent": byAgent, "GetRecentEvents": recent, "SearchAdminVerifications": searched,
		} {
			got := find(events)
			require.NotNil(t, got, name)
			assert.False(t, got.AllowedWithWarning, name)
		}
	}

	t.Run("Create keeps the flag on an allowed event and records the mode", func(t *testing.T) {
		for _, result := range []*domain.VerificationResult{&verified, nil} {
			event := create(t, domain.VerificationEventStatusSuccess, result, nil)
			assert.True(t, event.AllowedWithWarning)
			require.NotNil(t, event.EnforcementMode)
			assert.Equal(t, domain.EnforcementModeMonitoring, *event.EnforcementMode, "the organization's mode at the insert")

			flag, mode := storedWarning(t, db, ctx, event.ID)
			assert.True(t, flag)
			assert.Equal(t, "monitoring", mode.String)

			read, err := repo.GetByID(event.ID)
			require.NoError(t, err)
			assert.True(t, read.AllowedWithWarning)
			require.NotNil(t, read.EnforcementMode)
			assert.Equal(t, domain.EnforcementModeMonitoring, *read.EnforcementMode)
		}

		strict := domain.EnforcementModeStrict
		named := create(t, domain.VerificationEventStatusSuccess, &verified, &strict)
		_, mode := storedWarning(t, db, ctx, named.ID)
		assert.Equal(t, "strict", mode.String, "the mode the writer named, not the organization's")
	})

	t.Run("Create with a denial stores no warning", func(t *testing.T) {
		event := create(t, domain.VerificationEventStatusFailed, &denied, nil)
		assert.False(t, event.AllowedWithWarning, "the event Create hands back")
		assertNoWarning(t, event.ID)
	})

	t.Run("Create of a pending event stores no warning, and DecidePending with a denial leaves none", func(t *testing.T) {
		event := create(t, domain.VerificationEventStatusPending, nil, nil)
		assertNoWarning(t, event.ID)

		pending, err := repo.GetPendingVerifications(tenant.orgID)
		require.NoError(t, err)
		for _, p := range pending {
			assert.False(t, p.AllowedWithWarning, "GetPendingVerifications")
		}

		reason := "not this one"
		require.NoError(t, repo.DecidePending(event.ID, tenant.orgID, denied, &reason, map[string]interface{}{"deniedBy": "admin"}))
		assertNoWarning(t, event.ID)
	})

	t.Run("UpdateResult with a denial clears the warning of an event that was let through", func(t *testing.T) {
		event := create(t, domain.VerificationEventStatusSuccess, &verified, nil)
		require.True(t, event.AllowedWithWarning)

		reason := "denied after the fact"
		require.NoError(t, repo.UpdateResult(event.ID, denied, &reason, map[string]interface{}{}))
		assertNoWarning(t, event.ID)

		_, mode := storedWarning(t, db, ctx, event.ID)
		assert.Equal(t, "monitoring", mode.String, "the mode the event was recorded under stays")
	})

	t.Run("UpdateResult with an expiry clears it too", func(t *testing.T) {
		event := create(t, domain.VerificationEventStatusSuccess, &verified, nil)
		reason := "lapsed"
		require.NoError(t, repo.UpdateResult(event.ID, expired, &reason, map[string]interface{}{}))
		assertNoWarning(t, event.ID)
	})

	t.Run("a statement of any other writer cannot put the flag on a denial", func(t *testing.T) {
		event := create(t, domain.VerificationEventStatusSuccess, &verified, nil)
		// A bulk statement that denies and asks for the flag in one write.
		_, err := db.ExecContext(ctx,
			`UPDATE verification_events SET result = 'denied', status = 'failed', allowed_with_warning = TRUE WHERE organization_id = $1 AND id = $2`,
			tenant.orgID, event.ID)
		require.NoError(t, err)
		assertNoWarning(t, event.ID)

		// And one that asks for the flag alone on the denied row.
		_, err = db.ExecContext(ctx, `UPDATE verification_events SET allowed_with_warning = TRUE WHERE id = $1`, event.ID)
		require.NoError(t, err)
		assertNoWarning(t, event.ID)
	})

	t.Run("the SDK's execution report writes no result and keeps the flag", func(t *testing.T) {
		event := create(t, domain.VerificationEventStatusSuccess, &verified, nil)
		require.NoError(t, repo.UpdateExecutionStatus(event.ID, true, false, time.Now(), nil))
		flag, _ := storedWarning(t, db, ctx, event.ID)
		assert.True(t, flag)
	})
}
