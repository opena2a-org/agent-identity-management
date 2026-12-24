//go:build integration

package repository

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Migration 147 and AgentIdentityChallengeRepository against PostgreSQL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestAgentIdentityChallenge ./internal/infrastructure/repository/...

func TestAgentIdentityChallengeRepository_UsedOnceInsideItsAgent(t *testing.T) {
	db := bootstrapTestDB(t)
	ctx := context.Background()
	repo := NewAgentIdentityChallengeRepository(db)
	orgID, userID := bootstrapSeedOrgUser(t, db)
	agentID := uuid.New()
	_, err := db.Exec(`INSERT INTO agents (id, organization_id, name, display_name, agent_type, status, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, 'Challenged', 'ai_agent', 'verified', $4, NOW(), NOW())`, agentID, orgID, "challenged-"+agentID.String()[:8], userID)
	require.NoError(t, err)

	issuedAt := time.Now().UTC().Truncate(time.Second)
	stored := func(expiresAt time.Time) *domain.AgentIdentityChallenge {
		c := &domain.AgentIdentityChallenge{
			Nonce: strings.ReplaceAll(uuid.NewString(), "-", "")[:22], OrganizationID: orgID, AgentID: agentID,
			Challenge: strings.Repeat("c", 43), AgentDID: domain.BuildAgentDID(agentID), IssuerDID: "did:web:aim.example.com",
			IssuedAt: issuedAt, ExpiresAt: expiresAt,
		}
		require.NoError(t, repo.Create(ctx, c))
		return c
	}
	live := stored(issuedAt.Add(domain.AgentIdentityChallengeLifetime))

	got, err := repo.Get(ctx, orgID, agentID, live.Nonce)
	require.NoError(t, err)
	assert.Nil(t, got.UsedAt)
	assert.True(t, got.IssuedAt.Equal(live.IssuedAt) && got.ExpiresAt.Equal(live.ExpiresAt))
	got.IssuedAt, got.ExpiresAt = live.IssuedAt, live.ExpiresAt
	assert.Equal(t, live, got)
	require.Error(t, repo.Create(ctx, live), "a nonce is stored once")

	// Another organization and another agent neither find nor use it.
	for _, other := range [][2]uuid.UUID{{uuid.New(), agentID}, {orgID, uuid.New()}} {
		_, err = repo.Get(ctx, other[0], other[1], live.Nonce)
		assert.ErrorIs(t, err, domain.ErrAgentIdentityChallengeNotFound)
		first, err := repo.Consume(ctx, other[0], other[1], live.Nonce, issuedAt)
		require.NoError(t, err)
		assert.False(t, first)
	}

	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			first, err := repo.Consume(ctx, orgID, agentID, live.Nonce, time.Now())
			assert.NoError(t, err)
			if first {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 1, wins.Load())
	got, err = repo.Get(ctx, orgID, agentID, live.Nonce)
	require.NoError(t, err)
	assert.NotNil(t, got.UsedAt)

	expired := stored(issuedAt.Add(-time.Second))
	deleted, err := repo.DeleteExpired(ctx, issuedAt)
	require.NoError(t, err)
	assert.Positive(t, deleted)
	_, err = repo.Get(ctx, orgID, agentID, expired.Nonce)
	assert.ErrorIs(t, err, domain.ErrAgentIdentityChallengeNotFound)
	_, err = repo.Get(ctx, orgID, agentID, live.Nonce)
	assert.NoError(t, err, "a challenge that has not expired stays")

	_, err = db.Exec(`DELETE FROM agents WHERE id = $1`, agentID)
	require.NoError(t, err)
	_, err = repo.Get(ctx, orgID, agentID, live.Nonce)
	assert.ErrorIs(t, err, domain.ErrAgentIdentityChallengeNotFound, "deleting the agent deletes its challenges")
}
