package application

// MCPService.AddPublicKey on a database that records every statement it
// receives. A key whose type or whose bytes are refused reaches no statement at
// all: no lookup, no insert, no update. A genuine key reaches the lookup and
// exactly one insert, of the key as sent.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key/ed25519keytest"
	infracrypto "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// recordedStatement is one statement a statementLog received.
type recordedStatement struct {
	query string
	args  []driver.Value
}

// statementLog is a database that records every statement it receives, of any
// kind, and refuses none. It answers a lookup of mcp_servers with one server
// (the id asked for, in orgID) and every other statement with one row affected
// and no rows.
type statementLog struct {
	mu         sync.Mutex
	statements []recordedStatement
	orgID      uuid.UUID
}

func (l *statementLog) record(query string, args []driver.NamedValue) {
	l.mu.Lock()
	defer l.mu.Unlock()
	values := make([]driver.Value, len(args))
	for i, a := range args {
		values[i] = a.Value
	}
	l.statements = append(l.statements, recordedStatement{query: query, args: values})
}

func (l *statementLog) all() []recordedStatement {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]recordedStatement(nil), l.statements...)
}

// writes returns the INSERT and UPDATE statements received.
func (l *statementLog) writes() []recordedStatement {
	var out []recordedStatement
	for _, s := range l.all() {
		verb := strings.ToUpper(strings.Fields(s.query + " ")[0])
		if verb == "INSERT" || verb == "UPDATE" {
			out = append(out, s)
		}
	}
	return out
}

func (l *statementLog) db() *sql.DB { return sql.OpenDB(statementLogConnector{l}) }

type statementLogConnector struct{ log *statementLog }

func (c statementLogConnector) Connect(context.Context) (driver.Conn, error) {
	return statementLogConn(c), nil
}
func (c statementLogConnector) Driver() driver.Driver { return statementLogDriver(c) }

type statementLogDriver struct{ log *statementLog }

func (d statementLogDriver) Open(string) (driver.Conn, error) { return statementLogConn(d), nil }

type statementLogConn struct{ log *statementLog }

var errStatementLogPrepare = errors.New("statementLog: prepared statements are not answered")

func (c statementLogConn) Prepare(query string) (driver.Stmt, error) {
	c.log.record(query, nil)
	return nil, errStatementLogPrepare
}
func (c statementLogConn) Close() error { return nil }
func (c statementLogConn) Begin() (driver.Tx, error) {
	c.log.record("BEGIN", nil)
	return nil, errors.New("statementLog: transactions are not answered")
}

func (c statementLogConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.log.record(query, args)
	return driver.RowsAffected(1), nil
}

func (c statementLogConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.log.record(query, args)
	if strings.Contains(query, "FROM mcp_servers") && len(args) == 1 {
		return &statementLogServerRow{id: args[0].Value, orgID: c.log.orgID.String()}, nil
	}
	return &statementLogServerRow{done: true}, nil
}

// statementLogServerRow is the one server row the lookup in
// MCPServerRepository.GetByID reads, in its column order.
type statementLogServerRow struct {
	id    driver.Value
	orgID string
	done  bool
}

func (r *statementLogServerRow) Columns() []string {
	return []string{
		"id", "organization_id", "name", "description", "url", "version",
		"public_key", "status", "is_verified", "last_verified_at", "verification_url",
		"capabilities", "trust_score", "registered_by_agent", "created_by", "created_at", "updated_at",
		"verification_method", "attestation_count", "confidence_score", "last_attested_at",
		"created_by_name", "created_by_email", "created_by_sdk_token_id", "created_by_api_key_id",
		"updated_by", "updated_by_name", "updated_by_email",
		"package_ecosystem", "package_name",
	}
}

func (r *statementLogServerRow) Close() error { return nil }

func (r *statementLogServerRow) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	now := time.Now().UTC()
	copy(dest, []driver.Value{
		r.id, r.orgID, "files", nil, "https://files.example.com", nil,
		nil, "pending", false, nil, nil,
		[]byte("[]"), 0.5, nil, uuid.NewString(), now, now,
		"", int64(0), 0.0, nil,
		"", "", nil, nil,
		nil, "", "",
		"", "",
	})
	return nil
}

func TestToolServerKeyRefusedForItsTypeOrItsBytesReachesNoStatementAndAGenuineKeyReachesExactlyTheInsert(t *testing.T) {
	log := &statementLog{orgID: uuid.New()}
	db := log.db()
	t.Cleanup(func() { _ = db.Close() })
	svc := &MCPService{
		mcpRepo:       repository.NewMCPServerRepository(db),
		cryptoService: infracrypto.NewED25519Service(),
		challenges:    make(map[string]ChallengeData),
	}
	serverID := uuid.New()

	// A genuine key under a type that is not Ed25519.
	for _, keyType := range []string{"", "rsa"} {
		err := svc.AddPublicKey(context.Background(), serverID, &AddPublicKeyRequest{PublicKey: newEd25519PublicKey(t), KeyType: keyType})
		assert.ErrorIs(t, err, ErrPublicKeyTypeNotSupported, "key type %q", keyType)
	}
	// The key helper's refused classes under the Ed25519 type.
	refused := append(ed25519key.SmallOrderEncodings(), ed25519keytest.OffCurve())
	for _, key := range refused {
		require.False(t, ed25519key.Acceptable(key))
		err := svc.AddPublicKey(context.Background(), serverID, &AddPublicKeyRequest{PublicKey: base64.StdEncoding.EncodeToString(key), KeyType: "ed25519"})
		assert.ErrorIs(t, err, ErrPublicKeyNotAccepted, "key %x", key)
	}

	assert.Empty(t, log.writes(), "no insert and no update after a refused key")
	assert.Empty(t, log.all(), "no statement of any kind after a refused key")

	// The control: a genuine key is looked up for and inserted, once.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	genuine := base64.StdEncoding.EncodeToString(pub)

	require.NoError(t, svc.AddPublicKey(context.Background(), serverID, &AddPublicKeyRequest{PublicKey: genuine, KeyType: "ed25519"}))

	writes := log.writes()
	require.Len(t, writes, 1, "exactly one write after the genuine key: %v", log.all())
	assert.Contains(t, writes[0].query, "INSERT INTO mcp_server_keys")
	require.Len(t, writes[0].args, 5)
	assert.Equal(t, serverID.String(), writes[0].args[1])
	assert.Equal(t, genuine, writes[0].args[2])
	assert.Equal(t, "ed25519", writes[0].args[3])
	assert.Len(t, log.all(), 2, "the lookup and the insert")
}
