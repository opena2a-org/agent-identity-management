//go:build integration

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record"
	recordstore "github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/store"
)

// aim-breakglass chain status and GET /api/v1/admin/audit-logs/chain/head
// both report a chain through the record store's one chain-state read.
//
// Build-tag gated: requires Postgres reachable via TEST_DATABASE_URL with the
// AIM schema applied.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration ./cmd/breakglass/...

func testDatabase(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping aim-breakglass integration test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())
	return db, dsn
}

// seedOrganization inserts one organization and removes it and its chain on
// cleanup.
func seedOrganization(t *testing.T, db *sql.DB) string {
	t.Helper()
	id := uuid.NewString()
	suffix := id[:8]
	t.Cleanup(func() { removeOrganization(db, id) })
	_, err := db.Exec(
		`INSERT INTO organizations (id, name, domain, created_at, updated_at)
		 VALUES ($1, $2, $3, NOW(), NOW())`,
		id, "breakglass-org-"+suffix, "breakglass-"+suffix+".example.com")
	require.NoError(t, err)
	return id
}

// removeOrganization deletes an organization and its chain.
func removeOrganization(db *sql.DB, id string) {
	_, _ = db.Exec(`DELETE FROM audit_records WHERE chain_id IN (SELECT id FROM record_chains WHERE organization_id = $1)`, id)
	_, _ = db.Exec(`DELETE FROM record_chains WHERE organization_id = $1`, id)
	_, _ = db.Exec(`DELETE FROM organizations WHERE id = $1`, id)
}

// plantChain writes a signed genesis for the organization with the same two
// rows the record store's writer writes. The writer itself refuses to start
// a chain on the schema as shipped, whose foreign keys still remove audit
// rows by cascade.
func plantChain(t *testing.T, db *sql.DB, organizationID string) (chainID string, head record.Head) {
	t.Helper()
	return plantChainWithKey(t, db, organizationID, newTestKey(t))
}

// plantChainWithKey is plantChain with the key that signs the genesis.
func plantChainWithKey(t *testing.T, db *sql.DB, organizationID string, key testKey) (chainID string, head record.Head) {
	t.Helper()
	ctx := context.Background()

	chainID, eventID := uuid.NewString(), uuid.NewString()
	timestamp := time.Now().UTC().Truncate(time.Microsecond)
	body, err := record.NewGenesis(record.Genesis{
		ChainID:  chainID,
		FirstKey: key.public,
		Draft:    record.Draft{EventID: eventID, Timestamp: timestamp},
	})
	require.NoError(t, err)
	rec, err := record.Sign(ctx, body, key)
	require.NoError(t, err)
	signature, err := base64.StdEncoding.DecodeString(rec.Envelope.Signatures[0].Sig)
	require.NoError(t, err)
	head = body.Head()

	_, err = db.ExecContext(ctx, `
INSERT INTO record_chains (id, organization_id, key_id, head_seq, head_hash)
VALUES ($1, $2, $3, $4, $5)`, chainID, organizationID, key.public.KeyID(), head.Seq, head.Hash)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
INSERT INTO audit_records (chain_id, seq, event_id, record_type, recorded_at, record_hash,
                           payload_type, payload, key_id, signature)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		chainID, head.Seq, eventID, record.TypeChainGenesis, timestamp,
		head.Hash, rec.Envelope.PayloadType, body.Canonical(), rec.Envelope.Signatures[0].KeyID, signature)
	require.NoError(t, err)
	return chainID, head
}

// plantRecord appends a signed record with a tenant part and a personal part
// to a planted chain: the record's row, and the chain row's new head.
func plantRecord(t *testing.T, db *sql.DB, key testKey, prev record.Head) record.Head {
	t.Helper()
	ctx := context.Background()
	draft := testDraft(t)
	body, err := record.NewRecord(prev, draft)
	require.NoError(t, err)
	rec, err := record.Sign(ctx, body, key)
	require.NoError(t, err)
	signature, err := base64.StdEncoding.DecodeString(rec.Envelope.Signatures[0].Sig)
	require.NoError(t, err)
	head := body.Head()

	_, err = db.ExecContext(ctx, `
INSERT INTO audit_records (chain_id, seq, event_id, record_type, recorded_at, record_hash,
                           payload_type, payload, key_id, signature,
                           tenant_part, tenant_salt, personal_part, personal_salt)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		head.ChainID, head.Seq, draft.EventID, draft.Type, draft.Timestamp,
		head.Hash, rec.Envelope.PayloadType, body.Canonical(), rec.Envelope.Signatures[0].KeyID, signature,
		rec.TenantPart, rec.TenantSalt, rec.PersonalPart, rec.PersonalSalt)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE record_chains SET head_seq = $2, head_hash = $3 WHERE id = $1`,
		head.ChainID, head.Seq, head.Hash)
	require.NoError(t, err)
	return head
}

// routeBody calls the admin route as an admin of organizationID and returns
// its body.
func routeBody(t *testing.T, db *sql.DB, organizationID string) string {
	t.Helper()
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", uuid.MustParse(organizationID))
		return c.Next()
	})
	app.Get("/api/v1/admin/audit-logs/chain/head", handlers.NewAuditChainHandler(db).GetChainHead)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/admin/audit-logs/chain/head", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(raw)
}

// breakglass runs the command against the test database, configured the way
// aim-migrate is, through DATABASE_URL.
func breakglass(t *testing.T, dsn string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(context.Background(), args, envOf(map[string]string{"DATABASE_URL": dsn}), &out, &errOut)
	return code, out.String(), errOut.String()
}

// A cell plants notStarted, extendable and notExtendable, each in its own
// organization, and reads the same chainState from the record store's
// chain-state read, from aim-breakglass chain status and from the admin
// route. The command's --json output is the
// route's body, member for member.
func TestChainStatusReadsTheChainStateTheRouteReads(t *testing.T) {
	db, dsn := testDatabase(t)

	notStarted := seedOrganization(t, db)
	extendable := seedOrganization(t, db)
	extendableChain, extendableHead := plantChain(t, db, extendable)
	notExtendable := seedOrganization(t, db)
	brokenChain, _ := plantChain(t, db, notExtendable)
	_, err := db.Exec(`UPDATE record_chains SET head_hash = repeat('0', 64) WHERE organization_id = $1`, notExtendable)
	require.NoError(t, err)

	for _, tc := range []struct {
		org  string
		want record.ChainState
	}{
		{notStarted, record.ChainNotStarted},
		{extendable, record.ChainExtendable},
		{notExtendable, record.ChainNotExtendable},
	} {
		t.Run(string(tc.want), func(t *testing.T) {
			status, err := recordstore.ReadChainState(context.Background(), db, tc.org)
			require.NoError(t, err)
			require.Equal(t, tc.want, status.State)

			code, stdout, stderr := breakglass(t, dsn, "chain", "status", "--organization", tc.org, "--json")
			require.Equal(t, exitOK, code, stderr)
			var command struct {
				ChainState record.ChainState `json:"chainState"`
			}
			require.NoError(t, json.Unmarshal([]byte(stdout), &command), stdout)
			require.Equal(t, status.State, command.ChainState, "the command reports the chain-state read")

			route := routeBody(t, db, tc.org)
			var routed struct {
				ChainState record.ChainState `json:"chainState"`
			}
			require.NoError(t, json.Unmarshal([]byte(route), &routed), route)
			require.Equal(t, routed.ChainState, command.ChainState, "the command and the route read the same chainState")
			require.JSONEq(t, route, stdout, "the command's --json output is the route's body")
		})
	}

	t.Run("notStarted prints null chainId, head and latestCheckpoint", func(t *testing.T) {
		_, stdout, _ := breakglass(t, dsn, "chain", "status", "--organization", notStarted, "--json")
		require.JSONEq(t, `{"chainState":"notStarted","chainId":null,"head":null,"latestCheckpoint":null}`, stdout)
	})

	t.Run("extendable prints the chain and its head for a person", func(t *testing.T) {
		code, stdout, stderr := breakglass(t, dsn, "chain", "status", "--organization", extendable)
		require.Equal(t, exitOK, code, stderr)
		require.Contains(t, stdout, "chainState        extendable")
		require.Contains(t, stdout, "chainId           "+extendableChain)
		require.Contains(t, stdout, "head              seq 0, hash "+extendableHead.Hash)
		require.NotContains(t, stdout, "reason")
	})

	t.Run("notExtendable prints the stored head and the reason", func(t *testing.T) {
		code, stdout, stderr := breakglass(t, dsn, "chain", "status", "--organization", notExtendable)
		require.Equal(t, exitOK, code, stderr)
		require.Contains(t, stdout, "chainState        notExtendable")
		require.Contains(t, stdout, "chainId           "+brokenChain)
		require.Contains(t, stdout, "head              seq 0, hash 0000000000000000000000000000000000000000000000000000000000000000")
		require.Contains(t, stdout, "reason            head_mismatch")
	})

	t.Run("an organization id is read in any case the UUID parser accepts", func(t *testing.T) {
		code, stdout, stderr := breakglass(t, dsn, "chain", "status", "--organization", strings.ToUpper(extendable), "--json")
		require.Equal(t, exitOK, code, stderr)
		require.JSONEq(t, routeBody(t, db, extendable), stdout)
	})
}

// An id that names no organization is refused with exit 1, never reported as
// a chain that has not started.
func TestChainStatusRefusesAnUnknownOrganization(t *testing.T) {
	_, dsn := testDatabase(t)
	unknown := uuid.NewString()
	code, stdout, stderr := breakglass(t, dsn, "chain", "status", "--organization", unknown, "--json")
	require.Equal(t, exitFailure, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "no organization has id "+unknown)
}

// chain export writes a three-record chain to a file, and chain verify checks
// that file after the database is closed, with no database setting: it prints
// "verified, 3 records". One changed byte in the second line fails at
// position 2. The file holds neither the tenant part nor the personal part.
func TestChainExportWritesAFileThatChainVerifyChecksWithNoDatabase(t *testing.T) {
	db, dsn := testDatabase(t)
	organization := seedOrganization(t, db)
	// The test closes db before it ends, so the rows are removed through a
	// connection of the cleanup's own.
	t.Cleanup(func() {
		cleanup, err := sql.Open("postgres", dsn)
		if err != nil {
			return
		}
		defer cleanup.Close()
		removeOrganization(cleanup, organization)
	})

	key := newTestKey(t)
	chainID, head := plantChainWithKey(t, db, organization, key)
	head = plantRecord(t, db, key, head)
	head = plantRecord(t, db, key, head)
	require.Equal(t, int64(2), head.Seq)

	path := filepath.Join(t.TempDir(), "chain.jsonl")
	code, stdout, stderr := breakglass(t, dsn, "chain", "export", "--organization", organization, "--out", path)
	require.Equal(t, exitOK, code, stderr)
	require.Equal(t, "exported 3 records of chain "+chainID+" to "+path+"\n", stdout)

	exported, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSuffix(string(exported), "\n"), "\n")
	require.Len(t, lines, 3)
	for i, raw := range lines {
		var members map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(raw), &members))
		require.Len(t, members, 4, raw)
		var line chainLine
		require.NoError(t, json.Unmarshal([]byte(raw), &line))
		require.NotNil(t, line.Seq)
		require.Equal(t, int64(i), *line.Seq)
		require.Equal(t, key.public.KeyID(), line.KeyID)
	}
	require.NotContains(t, string(exported), "kept-in-the-database")
	var stored []byte
	require.NoError(t, db.QueryRow(`SELECT tenant_part FROM audit_records WHERE chain_id = $1 AND seq = 1`, chainID).Scan(&stored))
	require.Contains(t, string(stored), "kept-in-the-database", "the tenant part stays in the database")
	require.NotContains(t, string(exported), base64.StdEncoding.EncodeToString(stored))

	t.Run("a file that exists is left as it is", func(t *testing.T) {
		code, stdout, stderr := breakglass(t, dsn, "chain", "export", "--organization", organization, "--out", path)
		require.Equal(t, exitFailure, code)
		require.Empty(t, stdout)
		require.Contains(t, stderr, "aim-breakglass chain export: ")
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, exported, after)
	})

	t.Run("an organization with no chain writes no file", func(t *testing.T) {
		notStarted := seedOrganization(t, db)
		absent := filepath.Join(t.TempDir(), "none.jsonl")
		code, _, stderr := breakglass(t, dsn, "chain", "export", "--organization", notStarted, "--out", absent)
		require.Equal(t, exitFailure, code)
		require.Contains(t, stderr, "has not started")
		require.NoFileExists(t, absent)
	})

	t.Run("an unknown organization writes no file", func(t *testing.T) {
		unknown := uuid.NewString()
		absent := filepath.Join(t.TempDir(), "none.jsonl")
		code, _, stderr := breakglass(t, dsn, "chain", "export", "--organization", unknown, "--out", absent)
		require.Equal(t, exitFailure, code)
		require.Contains(t, stderr, "aim-breakglass chain export: no organization has id "+unknown)
		require.NoFileExists(t, absent)
	})

	require.NoError(t, db.Close())

	code, stdout, stderr = verifyFile(t, path, key.hex())
	require.Equal(t, exitOK, code, stderr)
	require.Empty(t, stderr)
	require.Equal(t, "verified, 3 records\n"+
		"chainId           "+chainID+"\n"+
		"head              seq 2, hash "+head.Hash+"\n", stdout)

	changed := append([]byte(nil), exported...)
	secondLine := len(lines[0]) + 1
	changed[secondLine+len(lines[1])/2] ^= 0x01
	changedPath := filepath.Join(t.TempDir(), "changed.jsonl")
	require.NoError(t, os.WriteFile(changedPath, changed, 0o600))
	code, stdout, stderr = verifyFile(t, changedPath, key.hex())
	require.Equal(t, exitFailure, code)
	require.True(t, strings.HasPrefix(stdout, "failed at position 2: "), stdout)
	require.Empty(t, stderr)
}
