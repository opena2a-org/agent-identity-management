package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record"
	recordstore "github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/store"
)

func envOf(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// Usage and configuration errors exit 2 before any database is opened: none
// of these invocations names a database, so a read would fail with exit 1.
func TestUsageErrorsExitTwoAndOpenNoDatabase(t *testing.T) {
	const org = "1b4e28ba-2fa1-11d2-883f-0016d3cca427"
	for _, tc := range []struct {
		name   string
		args   []string
		env    map[string]string
		stderr string
	}{
		{"no command", nil, nil, "Usage: aim-breakglass"},
		{"unknown command", []string{"agent"}, nil, `unknown command "agent"`},
		{"chain without a subcommand", []string{"chain"}, nil, "name a subcommand"},
		{"unknown chain subcommand", []string{"chain", "repair"}, nil, `unknown subcommand "repair"`},
		{"no organization", []string{"chain", "status"}, nil, "--organization is required"},
		{"organization not a UUID", []string{"chain", "status", "--organization", "acme"}, nil, `--organization "acme" is not a UUID`},
		{"unknown flag", []string{"chain", "status", "--org", org}, nil, "flag provided but not defined: -org"},
		{"extra argument", []string{"chain", "status", "--organization", org, "now"}, nil, `unexpected argument "now"`},
		{"no database configured", []string{"chain", "status", "--organization", org}, nil, "no database is configured"},
		{"POSTGRES_HOST without its user and database", []string{"chain", "status", "--organization", org},
			map[string]string{"POSTGRES_HOST": "db"}, "POSTGRES_HOST is set but POSTGRES_USER and POSTGRES_DB are not"},
		{"export without an organization", []string{"chain", "export", "--out", "chain.jsonl"}, nil, "chain export: --organization is required"},
		{"export with an organization that is not a UUID", []string{"chain", "export", "--organization", "acme", "--out", "chain.jsonl"}, nil,
			`chain export: --organization "acme" is not a UUID`},
		{"export without a file", []string{"chain", "export", "--organization", org}, nil, "chain export: --out is required"},
		{"export with an extra argument", []string{"chain", "export", "--organization", org, "--out", "chain.jsonl", "now"}, nil,
			`chain export: unexpected argument "now"`},
		{"export with no database configured", []string{"chain", "export", "--organization", org, "--out", "chain.jsonl"}, nil,
			"no database is configured"},
		{"verify without a file", []string{"chain", "verify", "--public-key", strings.Repeat("ab", 32)}, nil, "chain verify: --in is required"},
		{"verify without a key", []string{"chain", "verify", "--in", "chain.jsonl"}, nil, "chain verify: --public-key is required"},
		{"verify with a key that is not hex", []string{"chain", "verify", "--in", "chain.jsonl", "--public-key", strings.Repeat("xy", 32)}, nil,
			"--public-key is not an Ed25519 public key in hex, 64 characters"},
		{"verify with a key of another length", []string{"chain", "verify", "--in", "chain.jsonl", "--public-key", "abcd"}, nil,
			"--public-key is not an Ed25519 public key in hex, 64 characters"},
		{"verify with an extra argument", []string{"chain", "verify", "--in", "chain.jsonl", "--public-key", strings.Repeat("ab", 32), "now"}, nil,
			`chain verify: unexpected argument "now"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), tc.args, envOf(tc.env), &stdout, &stderr)
			require.Equal(t, exitUsage, code, stderr.String())
			require.Contains(t, stderr.String(), tc.stderr)
			require.Empty(t, stdout.String())
		})
	}
}

func TestHelpExitsZero(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"--help"}, {"-h"}, {"chain", "help"}} {
		var stdout, stderr bytes.Buffer
		require.Equal(t, exitOK, run(context.Background(), args, envOf(nil), &stdout, &stderr), args)
		require.Contains(t, stdout.String(), "chain status --organization <id> [--json]", args)
		require.Contains(t, stdout.String(), "chain export --organization <id> --out <file>", args)
		require.Contains(t, stdout.String(), "chain verify --in <file> --public-key <hex>", args)
	}
	var stdout, stderr bytes.Buffer
	require.Equal(t, exitOK, run(context.Background(), []string{"chain", "status", "-h"}, envOf(nil), &stdout, &stderr))
	require.Contains(t, stderr.String(), "-organization")
	require.Contains(t, stderr.String(), "-json")

	stderr.Reset()
	require.Equal(t, exitOK, run(context.Background(), []string{"chain", "export", "-h"}, envOf(nil), &stdout, &stderr))
	require.Contains(t, stderr.String(), "-organization")
	require.Contains(t, stderr.String(), "-out")

	stderr.Reset()
	require.Equal(t, exitOK, run(context.Background(), []string{"chain", "verify", "-h"}, envOf(nil), &stdout, &stderr))
	require.Contains(t, stderr.String(), "-in")
	require.Contains(t, stderr.String(), "-public-key")
}

// The command reads the server's database: the server's POSTGRES_* variables
// win over DATABASE_URL, and a password with characters that need quoting
// reaches the driver unchanged.
func TestDatabaseDSN(t *testing.T) {
	const password = `p'a\ss w@rd:/?#%`
	dsn, err := databaseDSN(envOf(map[string]string{
		"POSTGRES_HOST":     "db.internal",
		"POSTGRES_PORT":     "6543",
		"POSTGRES_USER":     "aim",
		"POSTGRES_PASSWORD": password,
		"POSTGRES_DB":       "aim",
		"POSTGRES_SSL_MODE": "require",
		"DATABASE_URL":      "postgres://other@elsewhere/other",
	}))
	require.NoError(t, err)
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, "db.internal:6543", u.Host)
	require.Equal(t, "/aim", u.Path)
	require.Equal(t, "require", u.Query().Get("sslmode"))
	require.Equal(t, "aim", u.User.Username())
	got, ok := u.User.Password()
	require.True(t, ok)
	require.Equal(t, password, got)
	_, err = pq.ParseURL(dsn)
	require.NoError(t, err, "the driver accepts the connection string")

	dsn, err = databaseDSN(envOf(map[string]string{"POSTGRES_HOST": "db", "POSTGRES_USER": "aim", "POSTGRES_DB": "aim"}))
	require.NoError(t, err)
	require.Equal(t, "postgres://aim@db:5432/aim?sslmode=disable", dsn, "the server's defaults: port 5432, sslmode disable, no password")

	dsn, err = databaseDSN(envOf(map[string]string{"DATABASE_URL": "postgres://aim@db/aim"}))
	require.NoError(t, err)
	require.Equal(t, "postgres://aim@db/aim", dsn)
}

// A configuration error names the variable, never a value it holds.
func TestDatabaseDSNErrorsCarryNoValue(t *testing.T) {
	const secret = "s3cr3t-value"
	for _, env := range []map[string]string{
		{"POSTGRES_HOST": "db", "POSTGRES_PASSWORD": secret},
		{"POSTGRES_HOST": "db", "POSTGRES_USER": "aim", "POSTGRES_DB": "aim", "POSTGRES_PORT": secret},
		{"DATABASE_URL": "postgres://aim:" + secret + "@db:port/aim"},
	} {
		_, err := databaseDSN(envOf(env))
		require.Error(t, err)
		require.NotContains(t, err.Error(), secret)
	}
}

func TestWriteChainStatus(t *testing.T) {
	const org = "1b4e28ba-2fa1-11d2-883f-0016d3cca427"
	chainID := "6f1c3a52-9d0e-4b7a-8c2f-3e5d7a9b1c04"
	hash := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		status recordstore.ChainStatus
		want   string
	}{
		{recordstore.ChainStatus{State: record.ChainNotStarted}, `organization      1b4e28ba-2fa1-11d2-883f-0016d3cca427
chainState        notStarted (no genesis record)
chainId           none
head              none
latestCheckpoint  none
`},
		{recordstore.ChainStatus{State: record.ChainExtendable, ChainID: &chainID, Head: &recordstore.HeadView{Seq: 41, Hash: hash}},
			`organization      1b4e28ba-2fa1-11d2-883f-0016d3cca427
chainState        extendable (the next record can link to the stored head)
chainId           6f1c3a52-9d0e-4b7a-8c2f-3e5d7a9b1c04
head              seq 41, hash ` + hash + `
latestCheckpoint  none
`},
		{recordstore.ChainStatus{State: record.ChainNotExtendable, ChainID: &chainID, Head: &recordstore.HeadView{Seq: 0, Hash: hash},
			Reason: recordstore.NotExtendableHeadMismatch},
			`organization      1b4e28ba-2fa1-11d2-883f-0016d3cca427
chainState        notExtendable (the chain started, but its stored head cannot be linked to)
chainId           6f1c3a52-9d0e-4b7a-8c2f-3e5d7a9b1c04
head              seq 0, hash ` + hash + `
latestCheckpoint  none
reason            head_mismatch (the stored head does not name the chain's newest record)
`},
	} {
		var out bytes.Buffer
		writeChainStatus(&out, org, tc.status)
		require.Equal(t, tc.want, out.String())
	}
}

// Every chain state and every reason the record store defines has a meaning
// to print.
func TestEveryStateAndReasonHasAMeaning(t *testing.T) {
	for _, state := range []record.ChainState{record.ChainNotStarted, record.ChainExtendable, record.ChainNotExtendable} {
		require.NotEmpty(t, stateMeaning[state], state)
	}
	for _, reason := range []recordstore.NotExtendableReason{
		recordstore.NotExtendableNoRecords, recordstore.NotExtendableHeadMismatch, recordstore.NotExtendableRecordModified,
	} {
		require.NotEmpty(t, reasonMeaning[reason], reason)
	}
}

// A connection string the driver refuses exits 2 without echoing it: the
// driver's own error would quote it, password included.
func TestARefusedConnectionStringIsNotEchoed(t *testing.T) {
	const secret = "s3cr3t-value"
	var stdout, stderr bytes.Buffer
	code := run(context.Background(),
		[]string{"chain", "status", "--organization", "1b4e28ba-2fa1-11d2-883f-0016d3cca427"},
		envOf(map[string]string{"DATABASE_URL": "mysql://aim:" + secret + "@db/aim"}), &stdout, &stderr)
	require.Equal(t, exitUsage, code, stderr.String())
	require.Contains(t, stderr.String(), "not one the driver accepts")
	require.NotContains(t, stderr.String(), secret)
	require.Empty(t, stdout.String())
}

// A connection string the driver would accept but for PGCLIENTENCODING or
// PGDATESTYLE, which it reads from the environment, exits 2 with the name of
// the variable, as aim-bootstrap answers it, and not as a refused connection
// string. The answer holds neither the string nor the variable's value.
func TestADriverVariableRefusedFromTheEnvironmentIsNamed(t *testing.T) {
	const secret = "not-a-real-password-1234"
	databaseURL := "postgres://aim:" + secret + "@db.internal:6543/aim?sslmode=disable"
	serverVariables := map[string]string{
		"POSTGRES_HOST": "db.internal", "POSTGRES_PORT": "6543", "POSTGRES_USER": "aim",
		"POSTGRES_PASSWORD": secret, "POSTGRES_DB": "aim",
	}
	for _, tc := range []struct {
		name   string
		env    map[string]string
		driver map[string]string
		want   string
	}{
		{"PGCLIENTENCODING with DATABASE_URL", map[string]string{"DATABASE_URL": databaseURL},
			map[string]string{"PGCLIENTENCODING": "LATIN1"}, "PGCLIENTENCODING must be unset or UTF8"},
		{"PGCLIENTENCODING with the POSTGRES_* variables", serverVariables,
			map[string]string{"PGCLIENTENCODING": "LATIN1"}, "PGCLIENTENCODING must be unset or UTF8"},
		{"PGDATESTYLE with DATABASE_URL", map[string]string{"DATABASE_URL": databaseURL},
			map[string]string{"PGDATESTYLE": "German"}, `PGDATESTYLE must be unset or "ISO, MDY"`},
		{"both with DATABASE_URL", map[string]string{"DATABASE_URL": databaseURL},
			map[string]string{"PGCLIENTENCODING": "LATIN1", "PGDATESTYLE": "German"},
			`PGCLIENTENCODING must be unset or UTF8, and PGDATESTYLE must be unset or "ISO, MDY"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The driver reads these two from the process environment, not
			// from the getenv run is given.
			for _, name := range []string{"PGCLIENTENCODING", "PGDATESTYLE"} {
				value, set := tc.driver[name]
				t.Setenv(name, value)
				if !set {
					// The Setenv above restores the variable when the test ends.
					require.NoError(t, os.Unsetenv(name))
				}
			}

			var stdout, stderr bytes.Buffer
			code := run(context.Background(),
				[]string{"chain", "status", "--organization", "1b4e28ba-2fa1-11d2-883f-0016d3cca427"},
				envOf(tc.env), &stdout, &stderr)
			require.Equal(t, exitUsage, code, stderr.String())
			require.Contains(t, stderr.String(), "aim-breakglass: the driver refuses a setting it reads from the environment, not from the database connection string: "+tc.want)
			require.NotContains(t, stderr.String(), "not one the driver accepts")
			for _, part := range []string{secret, "db.internal", "6543", "LATIN1", "German"} {
				require.NotContains(t, stderr.String(), part)
			}
			require.Empty(t, stdout.String())
		})
	}
}

// testKey is a record key held in memory.
type testKey struct {
	public  record.PublicKey
	private ed25519.PrivateKey
}

func newTestKey(t *testing.T) testKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return testKey{public: record.PublicKey{Alg: record.AlgEd25519, Key: public}, private: private}
}

func (k testKey) SignPayload(_ context.Context, class record.PayloadClass, payload record.Payload) (string, []byte, error) {
	message, err := record.SigningInput(class, payload)
	if err != nil {
		return "", nil, err
	}
	return k.public.KeyID(), ed25519.Sign(k.private, message), nil
}

func (k testKey) PublicKey(context.Context) (record.PublicKey, error) {
	return k.public, nil
}

func (k testKey) hex() string { return hex.EncodeToString(k.public.Key) }

func testSalt(t *testing.T) []byte {
	t.Helper()
	salt := make([]byte, record.SaltSize)
	_, err := rand.Read(salt)
	require.NoError(t, err)
	return salt
}

// testDraft is a record with a tenant part and a personal part, each with a
// member the chain file must not hold.
func testDraft(t *testing.T) record.Draft {
	t.Helper()
	return record.Draft{
		EventID:      uuid.NewString(),
		Type:         "breakglass.test",
		Timestamp:    time.Now().UTC().Truncate(time.Microsecond),
		Tenant:       map[string]any{"tenant_note": "kept-in-the-database"},
		TenantSalt:   testSalt(t),
		Personal:     map[string]any{"personal_note": "kept-in-the-database"},
		PersonalSalt: testSalt(t),
	}
}

// signedChain builds a chain in memory: a genesis that key signs and n-1
// records after it, each with a tenant part and a personal part.
func signedChain(t *testing.T, key testKey, n int) []record.Record {
	t.Helper()
	ctx := context.Background()
	body, err := record.NewGenesis(record.Genesis{
		ChainID:  uuid.NewString(),
		FirstKey: key.public,
		Draft:    record.Draft{EventID: uuid.NewString(), Timestamp: time.Now().UTC().Truncate(time.Microsecond)},
	})
	require.NoError(t, err)
	rec, err := record.Sign(ctx, body, key)
	require.NoError(t, err)
	records := []record.Record{rec}
	for len(records) < n {
		body, err = record.NewRecord(body.Head(), testDraft(t))
		require.NoError(t, err)
		rec, err = record.Sign(ctx, body, key)
		require.NoError(t, err)
		records = append(records, rec)
	}
	return records
}

// chainFile writes records to a new file the way chain export writes them.
func chainFile(t *testing.T, records []record.Record) string {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, writeChainFile(&out, records))
	path := filepath.Join(t.TempDir(), "chain.jsonl")
	require.NoError(t, os.WriteFile(path, out.Bytes(), 0o600))
	return path
}

// verifyFile runs chain verify with no variable of the environment set, so
// with no database setting.
func verifyFile(t *testing.T, path, publicKey string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(context.Background(), []string{"chain", "verify", "--in", path, "--public-key", publicKey}, envOf(nil), &out, &errOut)
	return code, out.String(), errOut.String()
}

// A line of a chain file holds seq, keyId, recordHash and the signed
// envelope, and nothing of the tenant part or the personal part.
func TestAChainFileLineHoldsTheEnvelopeAndNeitherErasablePart(t *testing.T) {
	key := newTestKey(t)
	records := signedChain(t, key, 3)
	var out bytes.Buffer
	require.NoError(t, writeChainFile(&out, records))

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, lines, 3)
	for i, line := range lines {
		var members map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(line), &members))
		require.Len(t, members, 4, line)
		var got chainLine
		require.NoError(t, json.Unmarshal([]byte(line), &got))
		require.NotNil(t, got.Seq)
		require.Equal(t, int64(i), *got.Seq)
		require.Equal(t, key.public.KeyID(), got.KeyID)
		require.Equal(t, records[i].RecordHash, got.RecordHash)
		require.Equal(t, records[i].Envelope, got.Envelope)
	}
	for _, rec := range records[1:] {
		require.NotEmpty(t, rec.TenantPart)
		require.NotEmpty(t, rec.PersonalPart)
		for _, left := range [][]byte{rec.TenantPart, rec.TenantSalt, rec.PersonalPart, rec.PersonalSalt} {
			require.NotContains(t, out.String(), base64.StdEncoding.EncodeToString(left))
		}
	}
	require.NotContains(t, out.String(), "kept-in-the-database")
}

// chain verify reads a file and a key and nothing else: no variable of the
// environment is set here. A changed byte anywhere in the second line fails
// at position 2.
func TestChainVerifyChecksAFileWithNoDatabase(t *testing.T) {
	key := newTestKey(t)
	records := signedChain(t, key, 3)
	path := chainFile(t, records)

	code, stdout, stderr := verifyFile(t, path, key.hex())
	require.Equal(t, exitOK, code, stderr)
	require.Empty(t, stderr)
	head := records[2].RecordHash
	require.True(t, strings.HasPrefix(stdout, "verified, 3 records\n"), stdout)
	require.Contains(t, stdout, "head              seq 2, hash "+head+"\n")

	original, err := os.ReadFile(path)
	require.NoError(t, err)
	start := bytes.IndexByte(original, '\n') + 1
	end := start + bytes.IndexByte(original[start:], '\n')
	changedPath := filepath.Join(t.TempDir(), "changed.jsonl")
	for offset := start; offset < end; offset++ {
		for _, bit := range []byte{0x01, 0x20} {
			changed := append([]byte(nil), original...)
			changed[offset] ^= bit
			require.NoError(t, os.WriteFile(changedPath, changed, 0o600))
			code, stdout, stderr := verifyFile(t, changedPath, key.hex())
			require.Equal(t, exitFailure, code, "byte %d of line 2 changed by %#x", offset-start, bit)
			require.True(t, strings.HasPrefix(stdout, "failed at position 2: "), "byte %d of line 2 changed by %#x: %s", offset-start, bit, stdout)
			require.Empty(t, stderr)
		}
	}
}

func TestChainVerifyNamesTheFirstPositionThatFails(t *testing.T) {
	key := newTestKey(t)
	records := signedChain(t, key, 3)
	original, err := os.ReadFile(chainFile(t, records))
	require.NoError(t, err)
	lines := bytes.SplitAfter(bytes.TrimSuffix(original, []byte("\n")), []byte("\n"))
	require.Len(t, lines, 3)
	lines[2] = append(lines[2], '\n')
	otherKey := newTestKey(t)

	write := func(t *testing.T, parts ...[]byte) string {
		path := filepath.Join(t.TempDir(), "chain.jsonl")
		require.NoError(t, os.WriteFile(path, bytes.Join(parts, nil), 0o600))
		return path
	}
	for _, tc := range []struct {
		name string
		path string
		key  string
		want string
	}{
		{"a record removed from the middle", write(t, lines[0], lines[2]), key.hex(), "failed at position 2: removed_record: "},
		{"two records in the other order", write(t, lines[0], lines[2], lines[1]), key.hex(), "failed at position 2: reordered_records: "},
		{"a line that is not JSON", write(t, lines[0], lines[1], []byte("not a record\n")), key.hex(), "failed at position 3: not_an_export_line: "},
		{"an empty line", write(t, lines[0], []byte("\n"), lines[1]), key.hex(), "failed at position 2: not_an_export_line: "},
		{"a line with a member chain export does not write",
			write(t, lines[0], append([]byte(`{"note":"added",`), lines[1][1:]...)), key.hex(), "failed at position 2: not_an_export_line: "},
		{"a key other than the chain's first key", write(t, lines...), otherKey.hex(), "failed at position 1: bad_signature: "},
		{"a file with no record", write(t), key.hex(), "failed: the file holds no record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := verifyFile(t, tc.path, tc.key)
			require.Equal(t, exitFailure, code)
			require.True(t, strings.HasPrefix(stdout, tc.want), stdout)
			require.Empty(t, stderr)
		})
	}

	t.Run("a file whose last line has no line end verifies", func(t *testing.T) {
		code, stdout, stderr := verifyFile(t, write(t, bytes.TrimSuffix(original, []byte("\n"))), key.hex())
		require.Equal(t, exitOK, code, stderr)
		require.True(t, strings.HasPrefix(stdout, "verified, 3 records\n"), stdout)
	})

	t.Run("a file that cannot be read exits 1", func(t *testing.T) {
		code, stdout, stderr := verifyFile(t, filepath.Join(t.TempDir(), "absent.jsonl"), key.hex())
		require.Equal(t, exitFailure, code)
		require.Empty(t, stdout)
		require.Contains(t, stderr, "aim-breakglass chain verify: ")
	})
}

// A later key is accepted through the chain's key rotation record, from the
// first key alone; the later key is not accepted as the first key.
func TestChainVerifyAcceptsALaterKeyThroughARotationRecord(t *testing.T) {
	ctx := context.Background()
	first, next := newTestKey(t), newTestKey(t)
	records := signedChain(t, first, 1)

	var genesis struct {
		OpenA2A struct {
			Chain struct {
				ID string `json:"id"`
			} `json:"chain"`
		} `json:"opena2a"`
	}
	payload, err := base64.StdEncoding.DecodeString(records[0].Envelope.Payload)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(payload, &genesis))
	head := record.Head{ChainID: genesis.OpenA2A.Chain.ID, Seq: 0, Hash: records[0].RecordHash}

	rotation, err := record.NewKeyRotation(head, record.KeyRotation{
		NextKey: next.public,
		Reason:  record.RotationScheduled,
		Draft:   record.Draft{EventID: uuid.NewString(), Timestamp: time.Now().UTC().Truncate(time.Microsecond)},
	})
	require.NoError(t, err)
	rec, err := record.Sign(ctx, rotation, first)
	require.NoError(t, err)
	records = append(records, rec)

	after, err := record.NewRecord(rotation.Head(), testDraft(t))
	require.NoError(t, err)
	rec, err = record.Sign(ctx, after, next)
	require.NoError(t, err)
	records = append(records, rec)
	path := chainFile(t, records)

	code, stdout, stderr := verifyFile(t, path, first.hex())
	require.Equal(t, exitOK, code, stderr)
	require.True(t, strings.HasPrefix(stdout, "verified, 3 records\n"), stdout)

	code, stdout, _ = verifyFile(t, path, next.hex())
	require.Equal(t, exitFailure, code)
	require.True(t, strings.HasPrefix(stdout, "failed at position 1: "), stdout)

	// The same record after the rotation, signed by the retired key.
	rec, err = record.Sign(ctx, after, first)
	require.NoError(t, err)
	code, stdout, _ = verifyFile(t, chainFile(t, append(records[:2:2], rec)), first.hex())
	require.Equal(t, exitFailure, code)
	require.True(t, strings.HasPrefix(stdout, "failed at position 3: retired_key: "), stdout)
}

func TestCountRecords(t *testing.T) {
	require.Equal(t, "1 record", countRecords(1))
	require.Equal(t, "3 records", countRecords(3))
}
