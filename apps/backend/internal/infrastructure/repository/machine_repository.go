package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// MachineRepository implements domain.MachineStore with the tables of
// migration 153: machine_enrollment_tokens, machines and
// organization_scan_policies.
type MachineRepository struct {
	db *sql.DB
}

// NewMachineRepository creates the repository.
func NewMachineRepository(db *sql.DB) *MachineRepository {
	return &MachineRepository{db: db}
}

var _ domain.MachineStore = (*MachineRepository)(nil)

const machineColumns = `id, organization_id, public_key, name, tools, first_seen_at, last_seen_at, state`

// machineKeyConstraint is the unique constraint of machines.public_key.
const machineKeyConstraint = "machines_public_key_key"

func scanMachine(row interface{ Scan(dest ...any) error }) (*domain.Machine, error) {
	machine := &domain.Machine{}
	var tools []byte
	if err := row.Scan(&machine.ID, &machine.OrganizationID, &machine.PublicKey, &machine.Name, &tools,
		&machine.FirstSeenAt, &machine.LastSeenAt, &machine.State); err != nil {
		return nil, err
	}
	machine.Tools = make([]domain.MachineTool, 0)
	if err := json.Unmarshal(tools, &machine.Tools); err != nil {
		return nil, fmt.Errorf("read machine tools: %w", err)
	}
	return machine, nil
}

// CreateEnrollmentToken stores a minted token's hash and limits.
func (r *MachineRepository) CreateEnrollmentToken(ctx context.Context, token *domain.MachineEnrollmentToken) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO machine_enrollment_tokens (id, organization_id, token_hash, max_uses, uses, expires_at, created_at)
		VALUES ($1, $2, $3, $4, 0, $5, $6)
	`, token.ID, token.OrganizationID, token.TokenHash[:], token.MaxUses, token.ExpiresAt, token.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert machine enrolment token: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return nil
}

// EnrollMachine counts one use of the token and stores the machine in the
// token's organization, in one transaction: a machine that is not stored uses
// up nothing. The count is one UPDATE that only matches a token with a use
// left and time left, so two machines cannot share a token's last use.
func (r *MachineRepository) EnrollMachine(ctx context.Context, tokenHash [sha256.Size]byte, now time.Time, machine *domain.Machine) error {
	tools, err := json.Marshal(machine.Tools)
	if err != nil {
		return fmt.Errorf("write machine tools: %w", err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin machine enrolment: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var organizationID uuid.UUID
	err = tx.QueryRowContext(ctx, `
		UPDATE machine_enrollment_tokens SET uses = uses + 1
		WHERE token_hash = $1 AND uses < max_uses AND expires_at > $2
		RETURNING organization_id
	`, tokenHash[:], now).Scan(&organizationID)
	if errors.Is(err, sql.ErrNoRows) {
		return r.tokenRefusal(ctx, tx, tokenHash, now)
	}
	if err != nil {
		return fmt.Errorf("use machine enrolment token: %w", sanitizeWorkloadEnrollmentError(err))
	}

	machine.OrganizationID = organizationID
	_, err = tx.ExecContext(ctx, `
		INSERT INTO machines (`+machineColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, machine.ID, machine.OrganizationID, machine.PublicKey, machine.Name, tools,
		machine.FirstSeenAt, machine.LastSeenAt, string(machine.State))
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" && pqErr.Constraint == machineKeyConstraint {
			return domain.ErrMachineKeyEnrolled
		}
		return fmt.Errorf("insert machine: %w", sanitizeWorkloadEnrollmentError(err))
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit machine enrolment: %w", err)
	}
	return nil
}

// tokenRefusal names why the token with this hash admits nobody at now.
func (r *MachineRepository) tokenRefusal(ctx context.Context, tx *sql.Tx, tokenHash [sha256.Size]byte, now time.Time) error {
	var expiresAt time.Time
	err := tx.QueryRowContext(ctx, `SELECT expires_at FROM machine_enrollment_tokens WHERE token_hash = $1`, tokenHash[:]).Scan(&expiresAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return domain.ErrMachineTokenUnknown
	case err != nil:
		return fmt.Errorf("read machine enrolment token: %w", sanitizeWorkloadEnrollmentError(err))
	case !expiresAt.After(now):
		return domain.ErrMachineTokenExpired
	default:
		return domain.ErrMachineTokenUsedUp
	}
}

// GetMachine reads a machine by its id. The caller compares the machine's
// organization with the one it acts for.
func (r *MachineRepository) GetMachine(ctx context.Context, id uuid.UUID) (*domain.Machine, error) {
	machine, err := scanMachine(r.db.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrMachineNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read machine: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return machine, nil
}

// ListMachines reads the machines of one organization, the oldest first.
func (r *MachineRepository) ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*domain.Machine, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+machineColumns+` FROM machines WHERE organization_id = $1 ORDER BY first_seen_at, id
	`, organizationID)
	if err != nil {
		return nil, fmt.Errorf("list machines: %w", sanitizeWorkloadEnrollmentError(err))
	}
	defer func() { _ = rows.Close() }()
	machines := make([]*domain.Machine, 0)
	for rows.Next() {
		machine, err := scanMachine(rows)
		if err != nil {
			return nil, fmt.Errorf("list machines: %w", err)
		}
		machines = append(machines, machine)
	}
	return machines, rows.Err()
}

// SetMachineState changes the state of a machine of the organization. A
// removed machine stays removed: the statement does not match it.
func (r *MachineRepository) SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state domain.MachineState) (*domain.Machine, error) {
	machine, err := scanMachine(r.db.QueryRowContext(ctx, `
		UPDATE machines SET state = $3
		WHERE id = $1 AND organization_id = $2 AND state <> 'removed'
		RETURNING `+machineColumns, id, organizationID, string(state)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrMachineNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("set machine state: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return machine, nil
}

// TouchMachine sets when a machine of the organization was last seen.
func (r *MachineRepository) TouchMachine(ctx context.Context, organizationID, id uuid.UUID, seenAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE machines SET last_seen_at = $3 WHERE id = $1 AND organization_id = $2
	`, id, organizationID, seenAt)
	if err != nil {
		return fmt.Errorf("touch machine: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return nil
}

// GetScanPolicy reads the organization's policy; nil when it wrote none.
func (r *MachineRepository) GetScanPolicy(ctx context.Context, organizationID uuid.UUID) (*domain.ScanPolicy, error) {
	return scanScanPolicy(r.db.QueryRowContext(ctx, `
		SELECT organization_id, version, document, updated_at
		FROM organization_scan_policies WHERE organization_id = $1
	`, organizationID))
}

// PutScanPolicy stores the organization's policy document. The first write is
// version 1 and every later write is one more, decided by the one statement.
func (r *MachineRepository) PutScanPolicy(ctx context.Context, organizationID uuid.UUID, document json.RawMessage, now time.Time) (*domain.ScanPolicy, error) {
	return scanScanPolicy(r.db.QueryRowContext(ctx, `
		INSERT INTO organization_scan_policies (organization_id, version, document, updated_at)
		VALUES ($1, 1, $2, $3)
		ON CONFLICT (organization_id) DO UPDATE
		SET version = organization_scan_policies.version + 1, document = EXCLUDED.document, updated_at = EXCLUDED.updated_at
		RETURNING organization_id, version, document, updated_at
	`, organizationID, string(document), now))
}

func scanScanPolicy(row *sql.Row) (*domain.ScanPolicy, error) {
	policy := &domain.ScanPolicy{}
	var document string
	var updatedAt time.Time
	err := row.Scan(&policy.OrganizationID, &policy.Version, &document, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scan policy: %w", sanitizeWorkloadEnrollmentError(err))
	}
	policy.Document = json.RawMessage(document)
	policy.UpdatedAt = &updatedAt
	return policy, nil
}
