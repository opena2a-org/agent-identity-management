//go:build integration

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// DecidePending against a real database: the organization, the pending state
// and the pending window are predicates of the statement, and the metadata is
// merged by the database.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestVerificationEventDecidePendingIntegration ./internal/infrastructure/repository/...

// seedPendingVerificationEvent inserts a pending event with the given metadata
// text and returns its id.
func seedPendingVerificationEvent(t *testing.T, db *sql.DB, ctx context.Context, f tenantFixture, metadata string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO verification_events (
			organization_id, agent_id, protocol, verification_type, status,
			initiator_type, started_at, metadata, source
		 ) VALUES ($1, $2, 'A2A', 'capability', 'pending', 'agent', NOW(), $3::jsonb, 'service')
		 RETURNING id`,
		f.orgID, f.agentID, metadata).Scan(&id))
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE id = $1`, id) })
	return id
}

// seedPendingVerificationEventAged inserts a pending event the database dates
// age before its own clock, and returns its id.
func seedPendingVerificationEventAged(t *testing.T, db *sql.DB, ctx context.Context, f tenantFixture, metadata string, age time.Duration) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO verification_events (
			organization_id, agent_id, protocol, verification_type, status,
			initiator_type, started_at, created_at, metadata, source
		 ) VALUES ($1, $2, 'A2A', 'capability', 'pending', 'agent',
		           NOW() - make_interval(secs => $4::double precision),
		           NOW() - make_interval(secs => $4::double precision),
		           $3::jsonb, 'service')
		 RETURNING id`,
		f.orgID, f.agentID, metadata, age.Seconds()).Scan(&id))
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE id = $1`, id) })
	return id
}

type storedDecision struct {
	status   string
	result   sql.NullString
	reason   sql.NullString
	metadata map[string]interface{}
}

func readDecision(t *testing.T, db *sql.DB, ctx context.Context, id uuid.UUID) storedDecision {
	t.Helper()
	var d storedDecision
	var raw []byte
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT status, result, error_reason, metadata FROM verification_events WHERE id = $1`, id,
	).Scan(&d.status, &d.result, &d.reason, &raw))
	require.NoError(t, json.Unmarshal(raw, &d.metadata))
	return d
}

func TestVerificationEventDecidePendingIntegration(t *testing.T) {
	db := a2aScopeTestDB(t)
	ctx := context.Background()
	repo := NewVerificationEventRepository(db)
	orgA := seedTenant(t, db, ctx, "decide-a")
	orgB := seedTenant(t, db, ctx, "decide-b")
	created := `{"verificationId":"v-1","actionType":"delete_data","displayStatus":"pending","context":{"risk_level":"high"}}`

	t.Run("another organization writes nothing", func(t *testing.T) {
		id := seedPendingVerificationEvent(t, db, ctx, orgA, created)
		before := readDecision(t, db, ctx, id)

		for _, result := range []domain.VerificationResult{domain.VerificationResultVerified, domain.VerificationResultDenied} {
			reason := "from elsewhere"
			err := repo.DecidePending(id, orgB.orgID, result, &reason, map[string]interface{}{"displayStatus": "approved"})
			require.ErrorIs(t, err, domain.ErrVerificationEventNotFound)
		}
		assert.Equal(t, before, readDecision(t, db, ctx, id))
	})

	t.Run("the owner decides once and the metadata is merged", func(t *testing.T) {
		id := seedPendingVerificationEvent(t, db, ctx, orgA, created)

		require.NoError(t, repo.DecidePending(id, orgA.orgID, domain.VerificationResultVerified, nil,
			map[string]interface{}{"approvedBy": "admin", "displayStatus": "approved"}))

		approved := readDecision(t, db, ctx, id)
		assert.Equal(t, "success", approved.status)
		assert.Equal(t, "verified", approved.result.String)
		assert.Equal(t, map[string]interface{}{
			"verificationId": "v-1",
			"actionType":     "delete_data",
			"context":        map[string]interface{}{"risk_level": "high"},
			"approvedBy":     "admin",
			"displayStatus":  "approved",
		}, approved.metadata)

		reason := "second thoughts"
		err := repo.DecidePending(id, orgA.orgID, domain.VerificationResultDenied, &reason,
			map[string]interface{}{"deniedBy": "admin", "displayStatus": "denied"})
		require.ErrorIs(t, err, domain.ErrVerificationEventNotPending)
		assert.Equal(t, approved, readDecision(t, db, ctx, id))
	})

	t.Run("a denial stores its reason", func(t *testing.T) {
		id := seedPendingVerificationEvent(t, db, ctx, orgA, created)
		reason := "not this one"

		require.NoError(t, repo.DecidePending(id, orgA.orgID, domain.VerificationResultDenied, &reason,
			map[string]interface{}{"displayStatus": "denied"}))

		denied := readDecision(t, db, ctx, id)
		assert.Equal(t, "failed", denied.status)
		assert.Equal(t, "denied", denied.result.String)
		assert.Equal(t, reason, denied.reason.String)
		assert.Equal(t, "denied", denied.metadata["displayStatus"])
		assert.Equal(t, "v-1", denied.metadata["verificationId"])
	})

	t.Run("metadata that is JSON null becomes the decision's fields", func(t *testing.T) {
		id := seedPendingVerificationEvent(t, db, ctx, orgA, `null`)

		require.NoError(t, repo.DecidePending(id, orgA.orgID, domain.VerificationResultVerified, nil,
			map[string]interface{}{"approvedBy": "admin"}))

		assert.Equal(t, map[string]interface{}{"approvedBy": "admin"}, readDecision(t, db, ctx, id).metadata)
	})

	t.Run("a pending event past its window is not decided", func(t *testing.T) {
		for _, result := range []domain.VerificationResult{domain.VerificationResultVerified, domain.VerificationResultDenied} {
			id := seedPendingVerificationEventAged(t, db, ctx, orgA, created, domain.PendingVerificationWindow+time.Minute)
			before := readDecision(t, db, ctx, id)
			require.Equal(t, "pending", before.status)
			require.False(t, before.result.Valid)

			reason := "too late"
			err := repo.DecidePending(id, orgA.orgID, result, &reason,
				map[string]interface{}{"decidedBy": "admin", "displayStatus": "approved"})

			require.ErrorIs(t, err, domain.ErrVerificationEventExpired, "a decision of %s", result)
			assert.Equal(t, before, readDecision(t, db, ctx, id), "the event is unchanged after a decision of %s", result)

			// Another organization still gets the answer of a missing event.
			err = repo.DecidePending(id, orgB.orgID, result, &reason, nil)
			require.ErrorIs(t, err, domain.ErrVerificationEventNotFound)
		}
	})

	t.Run("a pending event near the end of its window is still decided", func(t *testing.T) {
		id := seedPendingVerificationEventAged(t, db, ctx, orgA, created, domain.PendingVerificationWindow-time.Minute)

		require.NoError(t, repo.DecidePending(id, orgA.orgID, domain.VerificationResultVerified, nil,
			map[string]interface{}{"displayStatus": "approved"}))

		approved := readDecision(t, db, ctx, id)
		assert.Equal(t, "success", approved.status)
		assert.Equal(t, "verified", approved.result.String)
	})

	t.Run("of decisions sent at once exactly one is written", func(t *testing.T) {
		id := seedPendingVerificationEvent(t, db, ctx, orgA, created)

		const senders = 8
		errs := make([]error, senders)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < senders; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				result, display := domain.VerificationResultVerified, "approved"
				if i%2 == 1 {
					result, display = domain.VerificationResultDenied, "denied"
				}
				reason := display
				<-start
				errs[i] = repo.DecidePending(id, orgA.orgID, result, &reason,
					map[string]interface{}{"displayStatus": display, "sender": i})
			}(i)
		}
		close(start)
		wg.Wait()

		written := -1
		for i, err := range errs {
			if err == nil {
				require.Equal(t, -1, written, "senders %d and %d were both written", written, i)
				written = i
				continue
			}
			require.ErrorIs(t, err, domain.ErrVerificationEventNotPending, "sender %d", i)
		}
		require.NotEqual(t, -1, written, "no decision was written")

		// The stored row is the one decision that was written, whole.
		stored := readDecision(t, db, ctx, id)
		wantResult, wantStatus, wantDisplay := "verified", "success", "approved"
		if written%2 == 1 {
			wantResult, wantStatus, wantDisplay = "denied", "failed", "denied"
		}
		assert.Equal(t, wantResult, stored.result.String)
		assert.Equal(t, wantStatus, stored.status)
		assert.Equal(t, wantDisplay, stored.metadata["displayStatus"])
		assert.Equal(t, float64(written), stored.metadata["sender"])
	})

	t.Run("an expired event is not decided, and the automatic expiry still writes by id", func(t *testing.T) {
		id := seedPendingVerificationEvent(t, db, ctx, orgA, created)
		require.NoError(t, repo.DecidePending(id, orgA.orgID, domain.VerificationResultVerified, nil, nil))

		reason := "Access expired automatically after time limit"
		require.NoError(t, repo.UpdateResult(id, domain.VerificationResultExpired, &reason,
			map[string]interface{}{"originalResult": "verified", "expirationReason": "automatic_time_limit"}))

		expired := readDecision(t, db, ctx, id)
		assert.Equal(t, "expired", expired.result.String)
		assert.Equal(t, map[string]interface{}{"originalResult": "verified", "expirationReason": "automatic_time_limit"}, expired.metadata)

		err := repo.DecidePending(id, orgA.orgID, domain.VerificationResultVerified, nil, nil)
		require.ErrorIs(t, err, domain.ErrVerificationEventNotPending)
		assert.Equal(t, expired, readDecision(t, db, ctx, id))
	})
}
