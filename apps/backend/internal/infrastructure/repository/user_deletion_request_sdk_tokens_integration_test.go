//go:build integration

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// A user's own deletion request revokes the user's sdk_tokens rows that are
// not yet revoked, with the reason account_deactivated, in the request's own
// transaction, as an administrator's deactivation revokes them. An activation
// that withdraws the request writes the status only, so it brings back no SDK
// token from before the request. A request that is refused revokes nothing.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestUserDeletionRequest ./internal/infrastructure/repository/...

// userDeletionSDKRow stores an SDK token row of the user and returns its id.
func userDeletionSDKRow(t *testing.T, tokens domain.SDKTokenRepository, orgID, userID uuid.UUID) uuid.UUID {
	t.Helper()
	marker := uuid.New().String()
	row := &domain.SDKToken{
		ID:             uuid.New(),
		UserID:         userID,
		OrganizationID: orgID,
		TokenHash:      "not-a-real-hash-" + marker,
		TokenID:        "jti-" + marker,
		CreatedAt:      time.Now().UTC(),
		ExpiresAt:      time.Now().UTC().Add(24 * time.Hour),
		Metadata:       map[string]interface{}{},
	}
	require.NoError(t, tokens.Create(row))
	return row.ID
}

// userDeletionSDKRowReason reads a row's revoke reason; it is not valid while
// the row is not revoked.
func userDeletionSDKRowReason(t *testing.T, db *sql.DB, ctx context.Context, id uuid.UUID) sql.NullString {
	t.Helper()
	var revokedAt sql.NullTime
	var reason sql.NullString
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT revoked_at, revoke_reason FROM sdk_tokens WHERE id = $1`, id).Scan(&revokedAt, &reason))
	if !revokedAt.Valid {
		return sql.NullString{}
	}
	return reason
}

func TestUserDeletionRequestRevokesTheUsersSDKTokenRows(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	repo := NewUserRepository(db)
	tokens := NewSDKTokenRepository(db)

	f := seedTenant(t, db, ctx, "deletion-sdk")
	member := userDeleteSeedUser(t, db, ctx, f.orgID, &f.userID)
	live := userDeletionSDKRow(t, tokens, f.orgID, member)
	rotated := userDeletionSDKRow(t, tokens, f.orgID, member)
	require.NoError(t, tokens.Revoke(rotated, domain.SDKTokenRevokeReasonRotation))
	colleagues := userDeletionSDKRow(t, tokens, f.orgID, f.userID)

	_, err := repo.RequestDeletion(ctx, member, time.Now().UTC())
	require.NoError(t, err)

	assert.Equal(t, sql.NullString{String: domain.SDKTokenRevokeReasonAccountDeactivated, Valid: true},
		userDeletionSDKRowReason(t, db, ctx, live), "the user's active row is revoked for the deactivation")
	assert.Equal(t, sql.NullString{String: domain.SDKTokenRevokeReasonRotation, Valid: true},
		userDeletionSDKRowReason(t, db, ctx, rotated), "a row revoked before the request keeps its reason")
	assert.False(t, userDeletionSDKRowReason(t, db, ctx, colleagues).Valid, "another user's row is not written")

	// The write an administrator's activation makes: the status only.
	require.NoError(t, repo.UpdateStatus(member, domain.UserStatusActive, &f.userID))
	assert.Equal(t, sql.NullString{String: domain.SDKTokenRevokeReasonAccountDeactivated, Valid: true},
		userDeletionSDKRowReason(t, db, ctx, live), "the activation brings back no SDK token row")
	count, err := tokens.GetActiveCount(member)
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestUserDeletionRequestThatIsRefusedRevokesNoSDKTokenRow(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()
	repo := NewUserRepository(db)
	tokens := NewSDKTokenRepository(db)

	// The organization's only active admin, with a colleague who stays.
	f := seedTenant(t, db, ctx, "deletion-sdk-refused")
	userDeleteSeedUser(t, db, ctx, f.orgID, &f.userID)
	_, err := db.ExecContext(ctx, `UPDATE users SET status = 'active' WHERE organization_id = $1`, f.orgID)
	require.NoError(t, err)
	row := userDeletionSDKRow(t, tokens, f.orgID, f.userID)

	_, err = repo.RequestDeletion(ctx, f.userID, time.Now().UTC())
	require.ErrorIs(t, err, domain.ErrLastActiveAdmin)
	assert.False(t, userDeletionSDKRowReason(t, db, ctx, row).Valid, "a refused request revokes nothing")
}
