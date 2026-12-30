//go:build integration

package main

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// The background expiry is one of the statements that write a result. After a
// run, an event it stored as expired holds no warning flag, in the stored row
// and in the read, whether it was pending or was approved with a warning; an
// approved event inside its 24 hours keeps the flag it had.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestExpireOldVerifications_ClearsTheWarningFlag ./cmd/server/...
func TestExpireOldVerifications_ClearsTheWarningFlag(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping verification expiry warning test")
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
		orgID, "expiry-warning-org-"+suffix, "expiry-warning-"+suffix+".example.com")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO users (id, organization_id, email, name, password_hash, role,
		                    provider, provider_id, created_at, updated_at)
		 VALUES ($1, $2, $3, 'expiry warning user', 'x', 'admin', 'local', $4, NOW(), NOW())`,
		userID, orgID, "expiry-warning-"+suffix+"@example.com", "local-"+suffix)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO agents (id, organization_id, name, display_name, description, agent_type,
		                     status, public_key, trust_score, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Expiry Warning Agent', 'seeded by the expiry warning test', 'ai_agent',
		         'verified', 'unused', 0.5, $4, NOW(), NOW())`,
		agentID, orgID, "expiry-warning-agent-"+suffix, userID)
	require.NoError(t, err)

	// seed inserts one event, asking for the warning flag, that the database
	// dates age before its own clock.
	seed := func(status string, result any, age time.Duration) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		require.NoError(t, db.QueryRowContext(ctx,
			`INSERT INTO verification_events (
				organization_id, agent_id, protocol, verification_type, status, result,
				initiator_type, started_at, created_at, metadata, source, allowed_with_warning
			 ) VALUES ($1, $2, 'A2A', 'capability', $3, $4, 'agent',
			           NOW() - make_interval(secs => $5::double precision),
			           NOW() - make_interval(secs => $5::double precision),
			           '{}'::jsonb, 'service', TRUE)
			 RETURNING id`,
			orgID, agentID, status, result, age.Seconds()).Scan(&id))
		return id
	}
	stored := func(id uuid.UUID) (flag bool, result sql.NullString) {
		t.Helper()
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT allowed_with_warning, result FROM verification_events WHERE id = $1`, id).Scan(&flag, &result))
		return flag, result
	}

	pendingPast := seed("pending", nil, 2*time.Hour)
	approvedPast := seed("success", "verified", 25*time.Hour)
	approvedInside := seed("success", "verified", time.Hour)

	flag, _ := stored(pendingPast)
	require.False(t, flag, "a pending event is stored without the flag")
	flag, _ = stored(approvedPast)
	require.True(t, flag, "an approved event keeps the flag it was written with")

	require.NoError(t, expireOldVerifications(db))

	repo := repository.NewVerificationEventRepository(db)
	for name, id := range map[string]uuid.UUID{"pending past its window": pendingPast, "approved past its 24 hours": approvedPast} {
		flag, result := stored(id)
		assert.Equal(t, "expired", result.String, name)
		assert.False(t, flag, name)

		read, err := repo.GetByID(id)
		require.NoError(t, err)
		require.NotNil(t, read.Result, name)
		assert.Equal(t, domain.VerificationResultExpired, *read.Result, name)
		assert.False(t, read.AllowedWithWarning, name)
	}

	flag, result := stored(approvedInside)
	assert.Equal(t, "verified", result.String)
	assert.True(t, flag, "an approved event inside its 24 hours is not written and keeps the flag")
}
