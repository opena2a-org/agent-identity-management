//go:build integration

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/attach"
)

// Migration 146 and AttachmentRepository against PostgreSQL.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestAttachment ./internal/infrastructure/repository/...

func attachmentMigration146(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "migrations", "146_extension_attachments.sql"))
	require.NoError(t, err)
	return string(raw)
}

// attachmentRows counts the rows of one organization.
func attachmentRows(t *testing.T, db *sql.DB, orgID uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(
		`SELECT count(*) FROM extension_attachments WHERE organization_id = $1`, orgID).Scan(&n))
	return n
}

// A value put is the value got, compared as JSON. A second Put replaces it
// and leaves one row, Delete removes it, and deleting the organization
// removes its rows.
func TestAttachmentRepository_RoundTrip(t *testing.T) {
	db := bootstrapTestDB(t)
	ctx := context.Background()
	repo := NewAttachmentRepository(db)
	orgID, _ := bootstrapSeedOrgUser(t, db)
	// The record id names no row: the table holds no reference to the record.
	k := attach.Key{OrganizationID: orgID, Kind: "agent", RecordID: uuid.New(), Namespace: "sample"}

	value, found, err := repo.Get(ctx, k)
	require.NoError(t, err)
	assert.False(t, found, "a value was found before any was put")
	assert.Nil(t, value)

	first := json.RawMessage(`{"count": 1, "labels": ["a", "b"], "nested": {"on": true}}`)
	require.NoError(t, repo.Put(ctx, k, first))
	value, found, err = repo.Get(ctx, k)
	require.NoError(t, err)
	require.True(t, found)
	assert.JSONEq(t, string(first), string(value))
	assert.Equal(t, 1, attachmentRows(t, db, orgID))

	var created, updated sql.NullTime
	require.NoError(t, db.QueryRow(
		`SELECT created_at, updated_at FROM extension_attachments WHERE organization_id = $1`, orgID).Scan(&created, &updated))
	require.True(t, created.Valid && updated.Valid)

	second := json.RawMessage(`{"count": 2}`)
	require.NoError(t, repo.Put(ctx, k, second))
	value, found, err = repo.Get(ctx, k)
	require.NoError(t, err)
	require.True(t, found)
	assert.JSONEq(t, string(second), string(value))
	assert.Equal(t, 1, attachmentRows(t, db, orgID), "the second Put added a row")

	var createdAfter, updatedAfter sql.NullTime
	require.NoError(t, db.QueryRow(
		`SELECT created_at, updated_at FROM extension_attachments WHERE organization_id = $1`, orgID).Scan(&createdAfter, &updatedAfter))
	assert.True(t, createdAfter.Time.Equal(created.Time), "the second Put changed created_at")
	assert.False(t, updatedAfter.Time.Before(updated.Time), "the second Put moved updated_at back")

	// A value that is JSON and not an object is kept as it is.
	scalar := k
	scalar.Namespace = "sample-scalar"
	require.NoError(t, repo.Put(ctx, scalar, json.RawMessage(`7`)))
	value, found, err = repo.Get(ctx, scalar)
	require.NoError(t, err)
	require.True(t, found)
	assert.JSONEq(t, `7`, string(value))
	assert.Equal(t, 2, attachmentRows(t, db, orgID))

	require.NoError(t, repo.Delete(ctx, k))
	_, found, err = repo.Get(ctx, k)
	require.NoError(t, err)
	assert.False(t, found, "the value was found after it was deleted")
	assert.Equal(t, 1, attachmentRows(t, db, orgID), "Delete removes the row of its key and no other")
	require.NoError(t, repo.Delete(ctx, k), "a key with no row is no error")

	// A key with a part missing is refused, and an organization that does
	// not exist cannot hold a value.
	require.Error(t, repo.Put(ctx, attach.Key{OrganizationID: orgID, Kind: "agent", RecordID: k.RecordID}, second))
	require.Error(t, repo.Put(ctx, attach.Key{OrganizationID: uuid.New(), Kind: "agent", RecordID: k.RecordID, Namespace: "sample"}, second))

	_, err = db.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, orgID)
	require.NoError(t, err)
	assert.Equal(t, 0, attachmentRows(t, db, orgID), "deleting the organization left its rows")
}

// A value put under one organization is not found, not replaced and not
// deleted through a key that differs only in the organization id.
func TestAttachmentRepository_CrossTenant(t *testing.T) {
	db := bootstrapTestDB(t)
	ctx := context.Background()
	repo := NewAttachmentRepository(db)
	ownerOrg, _ := bootstrapSeedOrgUser(t, db)
	otherOrg, _ := bootstrapSeedOrgUser(t, db)

	owner := attach.Key{OrganizationID: ownerOrg, Kind: "agent", RecordID: uuid.New(), Namespace: "sample"}
	other := owner
	other.OrganizationID = otherOrg

	ownersValue := json.RawMessage(`{"count": 1}`)
	require.NoError(t, repo.Put(ctx, owner, ownersValue))

	ownerStillHolds := func(step string) {
		t.Helper()
		value, found, err := repo.Get(ctx, owner)
		require.NoError(t, err)
		require.True(t, found, "%s: the owner's value is gone", step)
		assert.JSONEq(t, string(ownersValue), string(value), "%s: the owner's value changed", step)
		assert.Equal(t, 1, attachmentRows(t, db, ownerOrg), step)
	}

	value, found, err := repo.Get(ctx, other)
	require.NoError(t, err)
	assert.False(t, found, "another organization read the value")
	assert.Nil(t, value)

	// A delete through the other key, while the other organization holds no
	// row, removes nothing.
	require.NoError(t, repo.Delete(ctx, other))
	ownerStillHolds("after a delete through the other organization's key")

	// A put through the other key writes the other organization's own row.
	require.NoError(t, repo.Put(ctx, other, json.RawMessage(`{"count": 99}`)))
	ownerStillHolds("after a put through the other organization's key")
	value, found, err = repo.Get(ctx, other)
	require.NoError(t, err)
	require.True(t, found)
	assert.JSONEq(t, `{"count": 99}`, string(value))

	// A delete through the other key removes the other organization's row
	// and leaves the owner's.
	require.NoError(t, repo.Delete(ctx, other))
	assert.Equal(t, 0, attachmentRows(t, db, otherOrg))
	ownerStillHolds("after the other organization deleted its own value")

	// The other parts of the key keep values apart in the same way.
	otherNamespace := owner
	otherNamespace.Namespace = "sample-other"
	otherKind := owner
	otherKind.Kind = "mcp_server"
	otherRecord := owner
	otherRecord.RecordID = uuid.New()
	for name, k := range map[string]attach.Key{"namespace": otherNamespace, "kind": otherKind, "record id": otherRecord} {
		_, found, err := repo.Get(ctx, k)
		require.NoError(t, err)
		assert.False(t, found, "a key with another %s read the value", name)
		require.NoError(t, repo.Delete(ctx, k))
		ownerStillHolds("after a delete through a key with another " + name)
	}
}

// The migration adds the table to a database that has migration 145 and no
// 146, a second run keeps it, and it changes no row of organizations, users
// or agents. With no extension the table is empty. The test drops the table
// inside a transaction it rolls back.
func TestAttachmentMigrationOnlyAddsATable(t *testing.T) {
	db := bootstrapTestDB(t)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	count := func(table string) int {
		var n int
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n))
		return n
	}
	_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS extension_attachments`)
	require.NoError(t, err)

	orgs, users, agents := count("organizations"), count("users"), count("agents")
	for run := 1; run <= 2; run++ {
		_, err = tx.ExecContext(ctx, attachmentMigration146(t))
		require.NoError(t, err, "run %d of the migration", run)
	}
	assert.Equal(t, orgs, count("organizations"))
	assert.Equal(t, users, count("users"))
	assert.Equal(t, agents, count("agents"))
	assert.Equal(t, 0, count("extension_attachments"))
}
