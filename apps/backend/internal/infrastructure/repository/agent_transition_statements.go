package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The statements below each write only the columns of one lifecycle change,
// in the caller's transaction, so the change and its authorization_transition
// record commit together and the statement cannot write back a column some
// other change set meanwhile.

// ErrAgentStatusChanged is returned by SetAgentStatusTx for an agent whose
// status is no longer the one the caller read.
var ErrAgentStatusChanged = errors.New("agent status changed since it was read")

// SetAgentStatusTx moves an agent's status from the status the caller read to
// status in tx. A non-nil verifiedAt also sets verified_at. revoked_at becomes
// the database's NOW() when status is revoked and NULL otherwise. An agent whose
// status is no longer from, for instance one revoked since it was read, is left
// as it is and the error wraps ErrAgentStatusChanged.
func SetAgentStatusTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, from, status domain.AgentStatus, verifiedAt *time.Time) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE agents
		   SET status = $2, verified_at = COALESCE($3, verified_at), updated_at = NOW(),
		       revoked_at = CASE WHEN $2::varchar = 'revoked' THEN NOW() END
		 WHERE id = $1 AND status = $4`, id, status, verifiedAt, from)
	if err != nil {
		return fmt.Errorf("set agent status: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set agent status: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("set agent status of %s: %w", id, ErrAgentStatusChanged)
	}
	return nil
}

// RotateAgentKeyTx stores agent's new Ed25519 key in tx. The key it replaces
// becomes previous_public_key, and rotation_count goes up by one.
func RotateAgentKeyTx(ctx context.Context, tx *sql.Tx, agent *domain.Agent) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE agents
		   SET previous_public_key = COALESCE(public_key, previous_public_key),
		       public_key = $2, encrypted_private_key = $3, key_algorithm = $4,
		       key_created_at = $5, key_expires_at = $6,
		       rotation_count = rotation_count + 1, updated_at = NOW()
		 WHERE id = $1`,
		agent.ID, agent.PublicKey, agent.EncryptedPrivateKey, agent.KeyAlgorithm,
		agent.KeyCreatedAt, agent.KeyExpiresAt)
	if err != nil {
		return fmt.Errorf("rotate agent key: %w", err)
	}
	return oneRow(res, "rotate agent key")
}

// SetAgentPublicKeyTx stores the Ed25519 public key an agent registered for
// itself, in tx. The key it replaces becomes previous_public_key, and
// rotation_count goes up by one. The encrypted private key is left as it is.
func SetAgentPublicKeyTx(ctx context.Context, tx *sql.Tx, agent *domain.Agent) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE agents
		   SET previous_public_key = COALESCE(public_key, previous_public_key),
		       public_key = $2, key_algorithm = $3, key_created_at = $4, key_expires_at = $5,
		       rotation_count = rotation_count + 1, updated_at = NOW()
		 WHERE id = $1`,
		agent.ID, agent.PublicKey, agent.KeyAlgorithm, agent.KeyCreatedAt, agent.KeyExpiresAt)
	if err != nil {
		return fmt.Errorf("set agent public key: %w", err)
	}
	return oneRow(res, "set agent public key")
}

// SetAgentPQCKeyTx stores an agent's PQC public key, its algorithm and the
// hybrid mode flag in tx.
func SetAgentPQCKeyTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, publicKey, algorithm string, createdAt time.Time, hybrid bool) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE agents
		   SET pqc_public_key = $2, pqc_key_algorithm = $3, pqc_key_created_at = $4,
		       hybrid_mode_enabled = $5, updated_at = NOW()
		 WHERE id = $1`,
		id, publicKey, algorithm, createdAt, hybrid)
	if err != nil {
		return fmt.Errorf("set agent PQC key: %w", err)
	}
	return oneRow(res, "set agent PQC key")
}

// RotateAgentPQCKeyTx stores an agent's new PQC public key in tx. The key it
// replaces becomes previous_pqc_public_key, and rotation_count goes up by one.
func RotateAgentPQCKeyTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, publicKey, algorithm string, createdAt time.Time) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE agents
		   SET previous_pqc_public_key = pqc_public_key,
		       pqc_public_key = $2, pqc_key_algorithm = $3, pqc_key_created_at = $4,
		       rotation_count = rotation_count + 1, updated_at = NOW()
		 WHERE id = $1`,
		id, publicKey, algorithm, createdAt)
	if err != nil {
		return fmt.Errorf("rotate agent PQC key: %w", err)
	}
	return oneRow(res, "rotate agent PQC key")
}

// AgentTalksToTx reads an agent's talks_to entries in tx, as the agent's
// readers see them.
func AgentTalksToTx(ctx context.Context, tx *sql.Tx, id uuid.UUID) ([]string, error) {
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT talks_to FROM agents WHERE id = $1`, id).Scan(&raw); err != nil {
		return nil, fmt.Errorf("read agent talks_to: %w", err)
	}
	entries, err := domain.DecodeTalksTo(raw)
	if err != nil {
		return nil, fmt.Errorf("read agent talks_to: %w", err)
	}
	return entries, nil
}

// SetAgentTalksToTx stores an agent's talks_to entries in tx, as an array of
// strings. No entries are stored as an empty array.
func SetAgentTalksToTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, entries []string) error {
	if entries == nil {
		entries = []string{}
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return fmt.Errorf("set agent talks_to: %w", err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE agents SET talks_to = $2, updated_at = NOW() WHERE id = $1`, id, raw)
	if err != nil {
		return fmt.Errorf("set agent talks_to: %w", err)
	}
	return oneRow(res, "set agent talks_to")
}

// UpdateProfile stores an agent's descriptive columns: its display name,
// description, type, version, links, metadata and declared purpose. It writes
// no status, key, talks_to, capability or trust score column.
func (r *AgentRepository) UpdateProfile(agent *domain.Agent) error {
	metadata := []byte("{}")
	if agent.Metadata != nil {
		raw, err := json.Marshal(agent.Metadata)
		if err != nil {
			return fmt.Errorf("update agent profile: metadata: %w", err)
		}
		metadata = raw
	}
	var declaredPurpose interface{}
	if agent.DeclaredPurpose != nil {
		raw, err := json.Marshal(agent.DeclaredPurpose)
		if err != nil {
			return fmt.Errorf("update agent profile: declared purpose: %w", err)
		}
		declaredPurpose = raw
	}
	agent.UpdatedAt = time.Now()
	res, err := r.db.Exec(`
		UPDATE agents
		   SET display_name = $2, description = $3, agent_type = $4, version = $5,
		       certificate_url = $6, repository_url = $7, documentation_url = $8,
		       metadata = $9, declared_purpose = $10, updated_at = $11
		 WHERE id = $1`,
		agent.ID, agent.DisplayName, agent.Description, agent.AgentType, agent.Version,
		agent.CertificateURL, agent.RepositoryURL, agent.DocumentationURL,
		metadata, declaredPurpose, agent.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update agent profile: %w", err)
	}
	return oneRow(res, "update agent profile")
}

// expiredKeyPredicate selects an agent whose key expired before $2, whose
// rotation grace window, if any, has closed, and which is neither suspended
// ($1) nor revoked ($3).
const expiredKeyPredicate = `
		key_expires_at IS NOT NULL
		  AND key_expires_at < $2
		  AND (key_rotation_grace_until IS NULL OR key_rotation_grace_until <= $2)
		  AND status NOT IN ($1, $3)`

// AgentRef names an agent and its organization.
type AgentRef struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
}

// AgentsWithExpiredKeys returns the agents SuspendAgentsWithExpiredKeys would
// suspend at now, without changing them.
func (r *AgentRepository) AgentsWithExpiredKeys(ctx context.Context, now time.Time) ([]AgentRef, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, organization_id FROM agents WHERE`+expiredKeyPredicate+`
		ORDER BY organization_id, id`,
		string(domain.AgentStatusSuspended), now, string(domain.AgentStatusRevoked))
	if err != nil {
		return nil, fmt.Errorf("agents with expired keys: %w", err)
	}
	defer rows.Close()
	refs := []AgentRef{}
	for rows.Next() {
		var ref AgentRef
		if err := rows.Scan(&ref.ID, &ref.OrganizationID); err != nil {
			return nil, fmt.Errorf("agents with expired keys: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agents with expired keys: %w", err)
	}
	return refs, nil
}

// SuspendAgentWithExpiredKeyTx suspends one agent in tx if its key is still
// expired at now, and reports whether it did. An agent whose key was rotated,
// or which was suspended or revoked, since it was selected is left as it is.
func SuspendAgentWithExpiredKeyTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, now time.Time) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE agents SET status = $1, updated_at = $2 WHERE id = $4 AND`+expiredKeyPredicate,
		string(domain.AgentStatusSuspended), now, string(domain.AgentStatusRevoked), id)
	if err != nil {
		return false, fmt.Errorf("suspend agent with expired key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("suspend agent with expired key: %w", err)
	}
	return n == 1, nil
}

// SuspendActiveAgentTx suspends an agent in tx unless it is already
// suspended or revoked, and reports whether it did. It writes only the
// status.
func SuspendActiveAgentTx(ctx context.Context, tx *sql.Tx, id uuid.UUID) (bool, error) {
	res, err := tx.ExecContext(ctx, `
		UPDATE agents
		   SET status = $2, updated_at = NOW()
		 WHERE id = $1 AND status NOT IN ($2, $3)`,
		id, string(domain.AgentStatusSuspended), string(domain.AgentStatusRevoked))
	if err != nil {
		return false, fmt.Errorf("suspend agent: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("suspend agent: %w", err)
	}
	return n == 1, nil
}

// deleteAgentListedQuery deletes the agent row with id $1 and, in the same
// statement, writes the agent's entry in deleted_agent_revocations, which the
// issuer's revocation list and GET /api/v1/revocations read once the row is
// gone. The entry counts from the agent's own revoked_at when the agent was
// revoked, and else from statement_timestamp(), the clock the list reads with.
// A revoked row that holds no revoked_at is dated at the delete, as the list
// dated it at each read. The statement returns the status the row had, and no
// row when no agent has the id: then it writes no entry. When the entry cannot
// be written the statement fails and no row is deleted. An id that already has
// an entry gets the time of this delete.
const deleteAgentListedQuery = `
	WITH gone AS (
		DELETE FROM agents
		 WHERE id = $1
		RETURNING id, status, revoked_at
	), listed AS (
		INSERT INTO deleted_agent_revocations (agent_id, revoked_at)
		SELECT id,
		       COALESCE(CASE WHEN status = 'revoked' THEN revoked_at END, statement_timestamp())
		  FROM gone
		ON CONFLICT (agent_id) DO UPDATE SET revoked_at = EXCLUDED.revoked_at
	)
	SELECT status FROM gone`

// rowQueryer is the part of *sql.DB and *sql.Tx deleteAgentListed runs its
// statement through.
type rowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// deleteAgentListed runs deleteAgentListedQuery for id through q. It returns
// the status the deleted row had, and whether a row was deleted.
func deleteAgentListed(ctx context.Context, q rowQueryer, id uuid.UUID) (domain.AgentStatus, bool, error) {
	var status string
	err := q.QueryRowContext(ctx, deleteAgentListedQuery, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return domain.AgentStatus(status), true, nil
}

// DeleteAgentTx deletes an agent's row in tx, and with it the rows that
// cascade from it, and writes in the same statement the entry that keeps the
// agent on the revocation lists (deleteAgentListedQuery). It returns the
// status the row had. It fails when no agent has the id.
func DeleteAgentTx(ctx context.Context, tx *sql.Tx, id uuid.UUID) (domain.AgentStatus, error) {
	status, deleted, err := deleteAgentListed(ctx, tx, id)
	if err != nil {
		return "", fmt.Errorf("delete agent: %w", err)
	}
	if !deleted {
		return "", fmt.Errorf("delete agent: 0 rows changed, not 1")
	}
	return status, nil
}

// CreateCapabilityRequestTx runs the statement of the capability request
// repository's Create in tx: a pending request. A request that already has an
// id keeps it, so the id is known before the statement runs.
func CreateCapabilityRequestTx(ctx context.Context, tx *sql.Tx, req *domain.CapabilityRequest) error {
	return insertCapabilityRequest(ctx, tx, req)
}

// ErrCapabilityRequestNotPending is returned by DecideCapabilityRequestTx for
// a request that is not pending.
var ErrCapabilityRequestNotPending = errors.New("capability request is not pending")

// DecideCapabilityRequestTx moves a pending capability request to status in
// tx, naming its reviewer. A request that is no longer pending is left as it
// is, and the error wraps ErrCapabilityRequestNotPending.
func DecideCapabilityRequestTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, status domain.CapabilityRequestStatus, reviewedBy uuid.UUID) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE capability_requests
		   SET status = $2, reviewed_by = $3, reviewed_at = NOW(), updated_at = NOW()
		 WHERE id = $1 AND status = $4`,
		id, status, userRef(reviewedBy), domain.CapabilityRequestStatusPending)
	if err != nil {
		return fmt.Errorf("decide capability request: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("decide capability request: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("decide capability request %s: %w", id, ErrCapabilityRequestNotPending)
	}
	return nil
}

func oneRow(res sql.Result, what string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n != 1 {
		return fmt.Errorf("%s: %d rows changed, not 1", what, n)
	}
	return nil
}
