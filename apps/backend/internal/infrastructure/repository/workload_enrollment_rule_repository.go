package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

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

// Create stores a new rule.
func (r *WorkloadEnrollmentRuleRepository) Create(ctx context.Context, rule *domain.WorkloadEnrollmentRule) error {
	claimMatches, owner, err := workloadEnrollmentRuleArgs(rule)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `
		INSERT INTO workload_enrollment_rules (`+workloadEnrollmentRuleColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`, rule.ID, rule.OrganizationID, rule.Name, rule.Issuer, rule.TenantClaim, rule.TenantValue,
		claimMatches, []byte(rule.KeySet), capabilitiesArg(rule), owner, rule.Source, rule.Enabled, rule.CreatedAt, rule.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert workload enrolment rule: %w", sanitizeWorkloadEnrollmentError(err))
	}
	return nil
}

// Update replaces the rule with the same ID, except its organisation, its
// source and its creation time.
func (r *WorkloadEnrollmentRuleRepository) Update(ctx context.Context, rule *domain.WorkloadEnrollmentRule) error {
	claimMatches, owner, err := workloadEnrollmentRuleArgs(rule)
	if err != nil {
		return err
	}
	result, err := r.db.ExecContext(ctx, `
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

// GetByOrganizationAndName returns the organisation's rule of that name.
func (r *WorkloadEnrollmentRuleRepository) GetByOrganizationAndName(ctx context.Context, organizationID uuid.UUID, name string) (*domain.WorkloadEnrollmentRule, error) {
	rule, err := scanWorkloadEnrollmentRule(r.db.QueryRowContext(ctx,
		`SELECT `+workloadEnrollmentRuleColumns+` FROM workload_enrollment_rules
		 WHERE organization_id = $1 AND name = $2`, organizationID, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrWorkloadEnrollmentRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read workload enrolment rule: %w", err)
	}
	return rule, nil
}

// HeldByOtherOrganization reports whether another organisation holds a rule
// with this issuer, tenant claim and tenant value.
func (r *WorkloadEnrollmentRuleRepository) HeldByOtherOrganization(ctx context.Context, organizationID uuid.UUID, issuer, tenantClaim, tenantValue string) (bool, error) {
	var held bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM workload_enrollment_rules
			WHERE organization_id <> $1 AND issuer = $2 AND tenant_claim = $3 AND tenant_value = $4
		)
	`, organizationID, issuer, tenantClaim, tenantValue).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("check who holds a workload enrolment rule: %w", err)
	}
	return held, nil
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
