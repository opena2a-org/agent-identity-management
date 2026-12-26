//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// One run of the background expiry against a real verification_events table:
// a pending event past its window is stored as expired and is no longer stored
// as pending, a pending event inside the window is left as it is, an approved
// event past its 24 hours is expired with its status kept, and a denied event
// is left as it is. After the run a decision on the expired event is refused
// as no longer pending, and one on the event inside the window is written.
//
// The UPDATE is table-wide by design, so it also expires other suites' events
// that are past the same bounds.
//
// Build-tag gated: requires a database reachable via TEST_DATABASE_URL with
// the AIM schema already applied (run migrations first).
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestExpireOldVerifications_RealRows ./cmd/server/...
func TestExpireOldVerifications_RealRows(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping verification expiry test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Ping())

	ctx := context.Background()
	orgID, userID, agentID := uuid.New(), uuid.New(), uuid.New()
	suffix := orgID.String()[:8]

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE organization_id = $1`, orgID)
		_, _ = db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, agentID)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, userID)
		_, _ = db.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, orgID)
	})

	_, err = db.ExecContext(ctx,
		`INSERT INTO organizations (id, name, domain, created_at, updated_at)
		 VALUES ($1, $2, $3, NOW(), NOW())`,
		orgID, "expiry-sweep-org-"+suffix, "expiry-sweep-"+suffix+".example.com")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO users (id, organization_id, email, name, password_hash, role,
		                    provider, provider_id, created_at, updated_at)
		 VALUES ($1, $2, $3, 'expiry sweep user', 'x', 'admin', 'local', $4, NOW(), NOW())`,
		userID, orgID, "expiry-sweep-"+suffix+"@example.com", "local-"+suffix)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO agents (id, organization_id, name, display_name, description, agent_type,
		                     status, public_key, trust_score, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Expiry Sweep Agent', 'seeded by the verification expiry test', 'ai_agent',
		         'verified', 'unused', 0.5, $4, NOW(), NOW())`,
		agentID, orgID, "expiry-sweep-agent-"+suffix, userID)
	require.NoError(t, err)

	// seed inserts one event the database dates age before its own clock.
	seed := func(status string, result any, age time.Duration, metadata string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		require.NoError(t, db.QueryRowContext(ctx,
			`INSERT INTO verification_events (
				organization_id, agent_id, protocol, verification_type, status, result,
				initiator_type, started_at, created_at, metadata, source
			 ) VALUES ($1, $2, 'A2A', 'capability', $3, $4, 'agent',
			           NOW() - make_interval(secs => $5::double precision),
			           NOW() - make_interval(secs => $5::double precision),
			           $6::jsonb, 'service')
			 RETURNING id`,
			orgID, agentID, status, result, age.Seconds(), metadata).Scan(&id))
		return id
	}

	type stored struct {
		status   string
		result   sql.NullString
		reason   sql.NullString
		metadata map[string]interface{}
	}
	read := func(id uuid.UUID) stored {
		t.Helper()
		var s stored
		var raw []byte
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT status, result, reason, metadata FROM verification_events WHERE id = $1`, id,
		).Scan(&s.status, &s.result, &s.reason, &raw))
		require.NoError(t, json.Unmarshal(raw, &s.metadata))
		return s
	}

	created := `{"verificationId":"v-1","displayStatus":"pending"}`
	pastWindow := seed("pending", nil, domain.PendingVerificationWindow+time.Minute, created)
	nullMetadata := seed("pending", nil, domain.PendingVerificationWindow+time.Minute, `null`)
	insideWindow := seed("pending", nil, domain.PendingVerificationWindow-time.Minute, created)
	approvedOld := seed("success", "verified", 25*time.Hour, `{"displayStatus":"approved"}`)
	approvedFresh := seed("success", "verified", 2*time.Hour, `{"displayStatus":"approved"}`)
	deniedOld := seed("failed", "denied", 25*time.Hour, `{"displayStatus":"denied"}`)

	insideBefore, approvedFreshBefore, deniedBefore := read(insideWindow), read(approvedFresh), read(deniedOld)

	require.NoError(t, expireOldVerifications(db))

	expired := read(pastWindow)
	assert.Equal(t, "expired", expired.result.String)
	assert.Equal(t, "timeout", expired.status, "an expired request is no longer stored as pending")
	assert.Equal(t, "Pending verification expired after 1 hour (automatic)", expired.reason.String)
	assert.Equal(t, "pending", expired.metadata["originalResult"])
	assert.Equal(t, "automatic_background_cleanup", expired.metadata["expirationReason"])
	assert.NotEmpty(t, expired.metadata["expiredAt"])
	assert.Equal(t, "v-1", expired.metadata["verificationId"], "the keys the event had stay")

	expiredNull := read(nullMetadata)
	assert.Equal(t, "expired", expiredNull.result.String)
	assert.Equal(t, "pending", expiredNull.metadata["originalResult"])

	assert.Equal(t, insideBefore, read(insideWindow), "a pending event inside its window is left alone")
	assert.Equal(t, approvedFreshBefore, read(approvedFresh), "an approved event inside its 24 hours is left alone")
	assert.Equal(t, deniedBefore, read(deniedOld), "a denied event is left alone")

	approvedExpired := read(approvedOld)
	assert.Equal(t, "expired", approvedExpired.result.String)
	assert.Equal(t, "success", approvedExpired.status, "an approved event keeps its status")
	assert.Equal(t, "verified", approvedExpired.metadata["originalResult"])
	assert.Equal(t, "Approved access expired after 24 hours (automatic)", approvedExpired.reason.String)

	// A second run changes nothing more.
	require.NoError(t, expireOldVerifications(db))
	assert.Equal(t, expired, read(pastWindow))
	assert.Equal(t, insideBefore, read(insideWindow))

	// The stored state now refuses a decision on its own, and the event inside
	// the window is still decided.
	events := repository.NewVerificationEventRepository(db)
	err = events.DecidePending(pastWindow, orgID, domain.VerificationResultVerified, nil, nil)
	require.ErrorIs(t, err, domain.ErrVerificationEventNotPending)
	assert.Equal(t, expired, read(pastWindow))
	require.NoError(t, events.DecidePending(insideWindow, orgID, domain.VerificationResultVerified, nil, nil))
}
