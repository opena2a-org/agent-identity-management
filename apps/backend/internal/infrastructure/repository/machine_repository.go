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

// MachineRepository holds the enrolled machines, their enrolment tokens and
// the organizations' scan policies (migration 153). Every statement that
// reads or changes a row an organization owns names that organization, but
// for GetMachine, whose caller compares it.
type MachineRepository struct {
	db *sql.DB
}

// NewMachineRepository creates the repository.
func NewMachineRepository(db *sql.DB) *MachineRepository {
	return &MachineRepository{db: db}
}

const machineColumns = `id, organization_id, public_key, name, tools, first_seen_at, last_seen_at, state`

type machineScanner interface {
	Scan(dest ...any) error
}

func scanMachine(row machineScanner) (*domain.Machine, error) {
	machine := &domain.Machine{}
	var tools []byte
	if err := row.Scan(&machine.ID, &machine.OrganizationID, &machine.PublicKey, &machine.Name, &tools,
		&machine.FirstSeenAt, &machine.LastSeenAt, &machine.State); err != nil {
		return nil, err
	}
	machine.Tools = make([]domain.MachineTool, 0)
	if err := json.Unmarshal(tools, &machine.Tools); err != nil {
		return nil, errors.New("read the tools of a machine")
	}
	return machine, nil
}

// CreateEnrollmentToken stores a minted token's record.
func (r *MachineRepository) CreateEnrollmentToken(ctx context.Context, token *domain.MachineEnrollmentToken) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO machine_enrollment_tokens (id, organization_id, token_hash, max_uses, uses, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, token.ID, token.OrganizationID, token.TokenHash, token.MaxUses, token.Uses, token.ExpiresAt, token.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert machine enrolment token: %w", err)
	}
	return nil
}

// EnrollMachine spends one use of the token with this hash and stores the
// machine in the token's organization, in one transaction. The use is counted
// by one UPDATE that also checks the bound and the expiry, so two enrolments
// at the same moment cannot both take the last use. A refused enrolment rolls
// the use back.
func (r *MachineRepository) EnrollMachine(ctx context.Context, tokenHash []byte, machine *domain.Machine, now time.Time) (*domain.Machine, error) {
	tools := machine.Tools
	if tools == nil {
		tools = make([]domain.MachineTool, 0)
	}
	toolsJSON, err := json.Marshal(tools)
	if err != nil {
		return nil, errors.New("encode the tools of a machine")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin machine enrolment: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var organizationID uuid.UUID
	err = tx.QueryRowContext(ctx, `
		UPDATE machine_enrollment_tokens
		SET uses = uses + 1
		WHERE token_hash = $1 AND uses < max_uses AND expires_at > $2
		RETURNING organization_id
	`, tokenHash, now).Scan(&organizationID)
	if errors.Is(err, sql.ErrNoRows) {
		var uses, maxUses int
		var expiresAt time.Time
		err = tx.QueryRowContext(ctx, `
			SELECT uses, max_uses, expires_at FROM machine_enrollment_tokens WHERE token_hash = $1
		`, tokenHash).Scan(&uses, &maxUses, &expiresAt)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil, domain.ErrMachineEnrollmentTokenUnknown
		case err != nil:
			return nil, fmt.Errorf("read machine enrolment token: %w", err)
		case !expiresAt.After(now):
			return nil, domain.ErrMachineEnrollmentTokenExpired
		default:
			return nil, domain.ErrMachineEnrollmentTokenUsedUp
		}
	}
	if err != nil {
		return nil, fmt.Errorf("spend machine enrolment token: %w", err)
	}

	// A machine with this key in this organization is the same machine. Its
	// row is replaced only while it is active; a suspended or removed one
	// returns no row and is refused below.
	stored, err := scanMachine(tx.QueryRowContext(ctx, `
		INSERT INTO machines (id, organization_id, public_key, name, tools, first_seen_at, last_seen_at, state)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (organization_id, public_key) DO UPDATE
		SET name = EXCLUDED.name, tools = EXCLUDED.tools, last_seen_at = EXCLUDED.last_seen_at
		WHERE machines.state = 'active'
		RETURNING id, organization_id, public_key, name, tools, first_seen_at, last_seen_at, state
	`,
		machine.ID, organizationID, machine.PublicKey, machine.Name, toolsJSON, machine.FirstSeenAt, machine.LastSeenAt, domain.MachineStateActive))
	if errors.Is(err, sql.ErrNoRows) {
		var state string
		if err := tx.QueryRowContext(ctx, `
			SELECT state FROM machines WHERE organization_id = $1 AND public_key = $2
		`, organizationID, machine.PublicKey).Scan(&state); err != nil {
			return nil, fmt.Errorf("read the state of a machine: %w", err)
		}
		if state == domain.MachineStateSuspended {
			return nil, domain.ErrMachineSuspended
		}
		return nil, domain.ErrMachineRemoved
	}
	if err != nil {
		return nil, fmt.Errorf("store machine: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit machine enrolment: %w", err)
	}
	return stored, nil
}

// GetMachine reads a machine by its id alone. The caller compares its
// organization with the one that asks.
func (r *MachineRepository) GetMachine(ctx context.Context, id uuid.UUID) (*domain.Machine, error) {
	machine, err := scanMachine(r.db.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrMachineNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read machine: %w", err)
	}
	return machine, nil
}

// ListMachines reads the machines of one organization, the oldest first.
func (r *MachineRepository) ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*domain.Machine, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+machineColumns+` FROM machines WHERE organization_id = $1 ORDER BY first_seen_at, id
	`, organizationID)
	if err != nil {
		return nil, fmt.Errorf("list machines: %w", err)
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
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list machines: %w", err)
	}
	return machines, nil
}

// SetMachineState sets the state of a machine of the organization.
func (r *MachineRepository) SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state string) (*domain.Machine, error) {
	machine, err := scanMachine(r.db.QueryRowContext(ctx, `
		UPDATE machines SET state = $3 WHERE id = $1 AND organization_id = $2 RETURNING `+machineColumns,
		id, organizationID, state))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrMachineNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("set the state of a machine: %w", err)
	}
	return machine, nil
}

// TouchMachine sets the last-seen time of a machine of the organization.
func (r *MachineRepository) TouchMachine(ctx context.Context, organizationID, id uuid.UUID, at time.Time) error {
	if _, err := r.db.ExecContext(ctx, `
		UPDATE machines SET last_seen_at = $3 WHERE id = $1 AND organization_id = $2
	`, id, organizationID, at); err != nil {
		return fmt.Errorf("set the last-seen time of a machine: %w", err)
	}
	return nil
}

const scanPolicyColumns = `organization_id, version, ignores, waivers, thresholds, updated_at`

func scanScanPolicy(row machineScanner) (*domain.ScanPolicy, error) {
	policy := &domain.ScanPolicy{}
	var ignores, waivers, thresholds []byte
	if err := row.Scan(&policy.OrganizationID, &policy.Version, &ignores, &waivers, &thresholds, &policy.UpdatedAt); err != nil {
		return nil, err
	}
	policy.Ignores, policy.Waivers, policy.Thresholds = ignores, waivers, thresholds
	return policy, nil
}

// GetScanPolicy reads the policy of one organization, or
// domain.ErrScanPolicyNotFound when it has set none.
func (r *MachineRepository) GetScanPolicy(ctx context.Context, organizationID uuid.UUID) (*domain.ScanPolicy, error) {
	policy, err := scanScanPolicy(r.db.QueryRowContext(ctx, `
		SELECT `+scanPolicyColumns+` FROM organization_scan_policies WHERE organization_id = $1
	`, organizationID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrScanPolicyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read scan policy: %w", err)
	}
	return policy, nil
}

// PutScanPolicy replaces the policy of one organization. The first is
// version 1 and each later one is one more than the last, counted by the
// statement itself so that two changes at the same moment get two versions.
func (r *MachineRepository) PutScanPolicy(ctx context.Context, organizationID uuid.UUID, ignores, waivers, thresholds json.RawMessage, at time.Time) (*domain.ScanPolicy, error) {
	policy, err := scanScanPolicy(r.db.QueryRowContext(ctx, `
		INSERT INTO organization_scan_policies (organization_id, version, ignores, waivers, thresholds, updated_at)
		VALUES ($1, 1, $2, $3, $4, $5)
		ON CONFLICT (organization_id) DO UPDATE
		SET version = organization_scan_policies.version + 1, ignores = EXCLUDED.ignores,
		    waivers = EXCLUDED.waivers, thresholds = EXCLUDED.thresholds, updated_at = EXCLUDED.updated_at
		RETURNING organization_id, version, ignores, waivers, thresholds, updated_at
	`,
		organizationID, []byte(ignores), []byte(waivers), []byte(thresholds), at))
	if err != nil {
		return nil, fmt.Errorf("store scan policy: %w", err)
	}
	return policy, nil
}
