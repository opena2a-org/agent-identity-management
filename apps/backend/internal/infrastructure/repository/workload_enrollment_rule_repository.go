package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// WorkloadEnrollmentRuleRepository implements
// domain.WorkloadEnrollmentRuleRepository with the workload_enrollment_rules
// table (migration 143). No error it returns carries a key set.
type WorkloadEnrollmentRuleRepository struct {
	db *sql.DB
}

// NewWorkloadEnrollmentRuleRepository creates the repository.
func NewWorkloadEnrollmentRuleRepository(db *sql.DB) *WorkloadEnrollmentRuleRepository {
	return &WorkloadEnrollmentRuleRepository{db: db}
}

var _ domain.WorkloadEnrollmentRuleRepository = (*WorkloadEnrollmentRuleRepository)(nil)

const workloadEnrollmentRuleColumns = `id, organization_id, name, issuer, tenant_claim, tenant_value,
	claim_matches, key_set, capabilities, owner_user_id, source, enabled, created_at, updated_at`

// workloadEnrollmentRuleNameConstraint is the name PostgreSQL gives the
// UNIQUE (organization_id, name) of migration 143.
const workloadEnrollmentRuleNameConstraint = "workload_enrollment_rules_organization_id_name_key"

type workloadEnrollmentRuleScanner interface {
	Scan(dest ...any) error
}

func scanWorkloadEnrollmentRule(row workloadEnrollmentRuleScanner) (*domain.WorkloadEnrollmentRule, error) {
	rule := &domain.WorkloadEnrollmentRule{}
	var claimMatches, keySet []byte
	var capabilities pq.StringArray
	var owner uuid.NullUUID
	if err := row.Scan(&rule.ID, &rule.OrganizationID, &rule.Name, &rule.Issuer, &rule.TenantClaim, &rule.TenantValue,
		&claimMatches, &keySet, &capabilities, &owner, &rule.Source, &rule.Enabled, &rule.CreatedAt, &rule.UpdatedAt); err != nil {
		return nil, err
	}
	rule.ClaimMatches = map[string]string{}
	if err := json.Unmarshal(claimMatches, &rule.ClaimMatches); err != nil {
		return nil, errors.New("read the claim matches of a workload enrolment rule")
	}
	rule.KeySet = json.RawMessage(keySet)
	rule.Capabilities = append(make([]string, 0, len(capabilities)), capabilities...)
	if owner.Valid {
		id := owner.UUID
		rule.OwnerUserID = &id
	}
	return rule, nil
}

func workloadEnrollmentRuleArgs(rule *domain.WorkloadEnrollmentRule) (claimMatches []byte, owner uuid.NullUUID, err error) {
	matches := rule.ClaimMatches
	if matches == nil {
		matches = map[string]string{}
	}
	claimMatches, err = json.Marshal(matches)
	if err != nil {
		return nil, owner, errors.New("encode the claim matches of a workload enrolment rule")
	}
	if rule.OwnerUserID != nil {
		owner = uuid.NullUUID{UUID: *rule.OwnerUserID, Valid: true}
	}
	return claimMatches, owner, nil
}

func capabilitiesArg(rule *domain.WorkloadEnrollmentRule) pq.StringArray {
	return append(pq.StringArray{}, rule.Capabilities...)
}

// workloadEnrollmentRuleExecer is the part of *sql.DB and *sql.Tx the rule
// statements need, so that one statement text serves both.
type workloadEnrollmentRuleExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertWorkloadEnrollmentRule(ctx context.Context, db workloadEnrollmentRuleExecer, rule *domain.WorkloadEnrollmentRule) error {
	claimMatches, owner, err := workloadEnrollmentRuleArgs(rule)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO workload_enrollment_rules (`+workloadEnrollmentRuleColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`, rule.ID, rule.OrganizationID, rule.Name, rule.Issuer, rule.TenantClaim, rule.TenantValue,
		claimMatches, []byte(rule.KeySet), capabilitiesArg(rule), owner, rule.Source, rule.Enabled, rule.CreatedAt, rule.UpdatedAt)
	if err != nil {
		// Two creates of one name at the same moment: the second waits for the
		// first at the index of organisation and name, and is refused by it.
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" && pqErr.Constraint == workloadEnrollmentRuleNameConstraint {
			return domain.ErrWorkloadEnrollmentRuleNameTaken
		}
		return fmt.Errorf("insert workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return nil
}

func updateWorkloadEnrollmentRule(ctx context.Context, db workloadEnrollmentRuleExecer, rule *domain.WorkloadEnrollmentRule) error {
	claimMatches, owner, err := workloadEnrollmentRuleArgs(rule)
	if err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `
		UPDATE workload_enrollment_rules
		SET name = $2, issuer = $3, tenant_claim = $4, tenant_value = $5, claim_matches = $6,
		    key_set = $7, capabilities = $8, owner_user_id = $9, enabled = $10, updated_at = $11
		WHERE id = $1
	`, rule.ID, rule.Name, rule.Issuer, rule.TenantClaim, rule.TenantValue, claimMatches,
		[]byte(rule.KeySet), capabilitiesArg(rule), owner, rule.Enabled, rule.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update workload enrolment rule: %w", err)
	}
	if n == 0 {
		return domain.ErrWorkloadEnrollmentRuleNotFound
	}
	return nil
}

// Create stores a new rule.
func (r *WorkloadEnrollmentRuleRepository) Create(ctx context.Context, rule *domain.WorkloadEnrollmentRule) error {
	return insertWorkloadEnrollmentRule(ctx, r.db, rule)
}

// Update replaces the rule with the same ID, except its organisation, its
// source and its creation time.
func (r *WorkloadEnrollmentRuleRepository) Update(ctx context.Context, rule *domain.WorkloadEnrollmentRule) error {
	return updateWorkloadEnrollmentRule(ctx, r.db, rule)
}

// GetByID returns the rule, or domain.ErrWorkloadEnrollmentRuleNotFound.
func (r *WorkloadEnrollmentRuleRepository) GetByID(ctx context.Context, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	rule, err := scanWorkloadEnrollmentRule(r.db.QueryRowContext(ctx,
		`SELECT `+workloadEnrollmentRuleColumns+` FROM workload_enrollment_rules WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrWorkloadEnrollmentRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read workload enrolment rule: %w", err)
	}
	return rule, nil
}

// ListEnabledByIssuer returns the enabled rules that name issuer.
func (r *WorkloadEnrollmentRuleRepository) ListEnabledByIssuer(ctx context.Context, issuer string) ([]*domain.WorkloadEnrollmentRule, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+workloadEnrollmentRuleColumns+` FROM workload_enrollment_rules
		 WHERE issuer = $1 AND enabled ORDER BY created_at, id`, issuer)
	if err != nil {
		return nil, fmt.Errorf("list workload enrolment rules: %w", err)
	}
	return collectWorkloadEnrollmentRules(rows)
}

// ListByOrganization returns every rule of the organisation, the oldest first.
func (r *WorkloadEnrollmentRuleRepository) ListByOrganization(ctx context.Context, organizationID uuid.UUID) ([]*domain.WorkloadEnrollmentRule, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+workloadEnrollmentRuleColumns+` FROM workload_enrollment_rules
		 WHERE organization_id = $1 ORDER BY created_at, id`, organizationID)
	if err != nil {
		return nil, fmt.Errorf("list workload enrolment rules: %w", err)
	}
	return collectWorkloadEnrollmentRules(rows)
}

// Disable makes the organisation's rule with this ID admit nobody and returns
// it. Only enabled and updated_at change.
func (r *WorkloadEnrollmentRuleRepository) Disable(ctx context.Context, organizationID, id uuid.UUID, now time.Time) (*domain.WorkloadEnrollmentRule, error) {
	return r.changeOne(ctx, "disable workload enrolment rule", `
		UPDATE workload_enrollment_rules SET enabled = FALSE, updated_at = $3
		WHERE id = $1 AND organization_id = $2
		RETURNING `+workloadEnrollmentRuleColumns, id, organizationID, now)
}

// Delete removes the organisation's rule with this ID and returns it. The
// rows of the tokens it accepted go with it (migration 144).
func (r *WorkloadEnrollmentRuleRepository) Delete(ctx context.Context, organizationID, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	return r.changeOne(ctx, "delete workload enrolment rule", `
		DELETE FROM workload_enrollment_rules
		WHERE id = $1 AND organization_id = $2
		RETURNING `+workloadEnrollmentRuleColumns, id, organizationID)
}

// changeOne runs a statement that changes at most one rule and returns it, or
// domain.ErrWorkloadEnrollmentRuleNotFound when it changed none.
func (r *WorkloadEnrollmentRuleRepository) changeOne(ctx context.Context, what, statement string, args ...any) (*domain.WorkloadEnrollmentRule, error) {
	rule, err := scanWorkloadEnrollmentRule(r.db.QueryRowContext(ctx, statement, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrWorkloadEnrollmentRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, sanitizeWorkloadEnrollmentError(err))
	}
	return rule, nil
}

// collectWorkloadEnrollmentRules reads every row and closes rows.
func collectWorkloadEnrollmentRules(rows *sql.Rows) ([]*domain.WorkloadEnrollmentRule, error) {
	defer rows.Close()
	rules := make([]*domain.WorkloadEnrollmentRule, 0)
	for rows.Next() {
		rule, err := scanWorkloadEnrollmentRule(rows)
		if err != nil {
			return nil, fmt.Errorf("list workload enrolment rules: %w", err)
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list workload enrolment rules: %w", err)
	}
	return rules, nil
}

const workloadEnrollmentRuleByOrganizationAndName = `SELECT ` + workloadEnrollmentRuleColumns + ` FROM workload_enrollment_rules
	WHERE organization_id = $1 AND name = $2`

// GetByOrganizationAndName returns the organisation's rule of that name.
func (r *WorkloadEnrollmentRuleRepository) GetByOrganizationAndName(ctx context.Context, organizationID uuid.UUID, name string) (*domain.WorkloadEnrollmentRule, error) {
	rule, err := scanWorkloadEnrollmentRule(r.db.QueryRowContext(ctx, workloadEnrollmentRuleByOrganizationAndName, organizationID, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrWorkloadEnrollmentRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read workload enrolment rule: %w", err)
	}
	return rule, nil
}

const workloadEnrollmentRuleHeldByOtherOrganization = `
	SELECT EXISTS (
		SELECT 1 FROM workload_enrollment_rules
		WHERE organization_id <> $1 AND issuer = $2 AND tenant_claim = $3 AND tenant_value = $4
	)`

// HeldByOtherOrganization reports whether another organisation holds a rule
// with this issuer, tenant claim and tenant value.
func (r *WorkloadEnrollmentRuleRepository) HeldByOtherOrganization(ctx context.Context, organizationID uuid.UUID, issuer, tenantClaim, tenantValue string) (bool, error) {
	var held bool
	err := r.db.QueryRowContext(ctx, workloadEnrollmentRuleHeldByOtherOrganization,
		organizationID, issuer, tenantClaim, tenantValue).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("check who holds a workload enrolment rule: %w", err)
	}
	return held, nil
}

// WorkloadEnrollmentRuleLockKey returns the advisory lock key of an issuer,
// tenant claim and tenant value: the first 8 bytes, read as a signed
// big-endian number, of the SHA-256 of the three values, each written after
// its length as 8 big-endian bytes. The lengths make the hashed bytes of two
// different triples different.
//
// Two different triples may share a key by chance. The only effect is that
// their saves wait for each other; what is stored is decided by the question
// Save asks under the lock, never by the key.
//
// The key is held for one transaction and stored nowhere, so the hash is
// replaced by changing this function and the fixed value in its test, with no
// change to the data. Servers that run the old function and servers that run
// the new one do not wait for each other, so the two do not run side by side.
//
// Save takes the lock with the one-key form of pg_advisory_xact_lock, whose
// keys are apart from those of the two-key form the other repositories use.
func WorkloadEnrollmentRuleLockKey(issuer, tenantClaim, tenantValue string) int64 {
	hash := sha256.New()
	var length [8]byte
	for _, value := range []string{issuer, tenantClaim, tenantValue} {
		binary.BigEndian.PutUint64(length[:], uint64(len(value)))
		hash.Write(length[:])
		hash.Write([]byte(value))
	}
	return int64(binary.BigEndian.Uint64(hash.Sum(nil)[:8]))
}

// Save stores the rule of its organisation with this name in one transaction.
// It takes the transaction's advisory lock of the rule's issuer, tenant claim
// and tenant value (WorkloadEnrollmentRuleLockKey), so one save of the three
// values runs at a time; asks whether another organisation holds them and
// returns domain.ErrWorkloadEnrollmentRuleHeld when one does; and else creates
// the rule or replaces the one of that name, which keeps its ID and creation
// time. A rule of that name written by another source is not replaced: Save
// returns a *domain.WorkloadEnrollmentRuleSourceError. Nor is one with another
// ID than the one rule carries: Save returns
// domain.ErrWorkloadEnrollmentRuleNameTaken. The lock ends with the
// transaction, and the transaction makes no call but to the database.
func (r *WorkloadEnrollmentRuleRepository) Save(ctx context.Context, rule *domain.WorkloadEnrollmentRule, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin the save of a workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`,
		WorkloadEnrollmentRuleLockKey(rule.Issuer, rule.TenantClaim, rule.TenantValue)); err != nil {
		return fmt.Errorf("lock the issuer, tenant claim and tenant value of a workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	}

	var held bool
	if err := tx.QueryRowContext(ctx, workloadEnrollmentRuleHeldByOtherOrganization,
		rule.OrganizationID, rule.Issuer, rule.TenantClaim, rule.TenantValue).Scan(&held); err != nil {
		return fmt.Errorf("check who holds a workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	}
	if held {
		return domain.ErrWorkloadEnrollmentRuleHeld
	}

	existing, err := scanWorkloadEnrollmentRule(tx.QueryRowContext(ctx, workloadEnrollmentRuleByOrganizationAndName, rule.OrganizationID, rule.Name))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if rule.ID == uuid.Nil {
			rule.ID = uuid.New()
		}
		rule.CreatedAt, rule.UpdatedAt = now, now
		if err := insertWorkloadEnrollmentRule(ctx, tx, rule); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("read workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	case existing.Source != rule.Source:
		return &domain.WorkloadEnrollmentRuleSourceError{Name: rule.Name, StoredSource: existing.Source, Source: rule.Source}
	case rule.ID != uuid.Nil && rule.ID != existing.ID:
		return domain.ErrWorkloadEnrollmentRuleNameTaken
	default:
		rule.ID, rule.CreatedAt, rule.UpdatedAt = existing.ID, existing.CreatedAt, now
		if err := updateWorkloadEnrollmentRule(ctx, tx, rule); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit the save of a workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return nil
}

// sanitizeWorkloadEnrollmentError keeps the database's error class and drops
// its detail, which can repeat a value of the row, the key set among them.
func sanitizeWorkloadEnrollmentError(err error) error {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return fmt.Errorf("database error %s", pqErr.Code)
	}
	return err
}

var _ domain.WorkloadEnrollmentOwnerDirectory = (*WorkloadEnrollmentRuleRepository)(nil)

// FirstAdministrator returns the organisation with this domain and its first
// administrator: the oldest account with the admin role that is not deleted.
func (r *WorkloadEnrollmentRuleRepository) FirstAdministrator(ctx context.Context, organizationDomain string) (uuid.UUID, uuid.UUID, error) {
	var organizationID, userID uuid.UUID
	err := r.db.QueryRowContext(ctx, `
		SELECT o.id, u.id
		FROM organizations o
		JOIN users u ON u.organization_id = o.id
		WHERE o.domain = $1 AND u.role = 'admin' AND u.deleted_at IS NULL
		ORDER BY u.created_at, u.id
		LIMIT 1
	`, organizationDomain).Scan(&organizationID, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, uuid.Nil, domain.ErrWorkloadEnrollmentNoAdministrator
	}
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("find the first administrator: %w", err)
	}
	return organizationID, userID, nil
}
