package repository

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// OrganizationRepository implements domain.OrganizationRepository
type OrganizationRepository struct {
	db *sql.DB
}

// NewOrganizationRepository creates a new organization repository
func NewOrganizationRepository(db *sql.DB) *OrganizationRepository {
	return &OrganizationRepository{db: db}
}

// Create creates a new organization
func (r *OrganizationRepository) Create(org *domain.Organization) error {
	query := `
		INSERT INTO organizations (id, name, domain, plan_type, max_agents, max_users, is_active, enforcement_mode, community_intelligence_enabled, community_intelligence_consented_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`

	now := time.Now()
	org.ID = uuid.New()
	org.CreatedAt = now
	org.UpdatedAt = now

	// Default to monitoring mode if not set
	if org.EnforcementMode == "" {
		org.EnforcementMode = domain.EnforcementModeMonitoring
	}

	_, err := r.db.Exec(query,
		org.ID,
		org.Name,
		org.Domain,
		org.PlanType,
		org.MaxAgents,
		org.MaxUsers,
		org.IsActive,
		org.EnforcementMode,
		org.CommunityIntelligenceEnabled,
		org.CommunityIntelligenceConsentedAt,
		org.CreatedAt,
		org.UpdatedAt,
	)

	return err
}

// GetByID retrieves an organization by ID
func (r *OrganizationRepository) GetByID(id uuid.UUID) (*domain.Organization, error) {
	query := `
		SELECT id, name, domain, plan_type, max_agents, max_users, is_active, COALESCE(enforcement_mode, 'monitoring'), community_intelligence_enabled, community_intelligence_consented_at, created_at, updated_at
		FROM organizations
		WHERE id = $1
	`

	org := &domain.Organization{}
	err := r.db.QueryRow(query, id).Scan(
		&org.ID,
		&org.Name,
		&org.Domain,
		&org.PlanType,
		&org.MaxAgents,
		&org.MaxUsers,
		&org.IsActive,
		&org.EnforcementMode,
		&org.CommunityIntelligenceEnabled,
		&org.CommunityIntelligenceConsentedAt,
		&org.CreatedAt,
		&org.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("organization not found")
	}
	if err != nil {
		return nil, err
	}

	return org, nil
}

// GetByDomain retrieves an organization by domain
func (r *OrganizationRepository) GetByDomain(domainName string) (*domain.Organization, error) {
	query := `
		SELECT id, name, domain, plan_type, max_agents, max_users, is_active, COALESCE(enforcement_mode, 'monitoring'), community_intelligence_enabled, community_intelligence_consented_at, created_at, updated_at
		FROM organizations
		WHERE domain = $1
	`

	org := &domain.Organization{}
	err := r.db.QueryRow(query, domainName).Scan(
		&org.ID,
		&org.Name,
		&org.Domain,
		&org.PlanType,
		&org.MaxAgents,
		&org.MaxUsers,
		&org.IsActive,
		&org.EnforcementMode,
		&org.CommunityIntelligenceEnabled,
		&org.CommunityIntelligenceConsentedAt,
		&org.CreatedAt,
		&org.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, nil // Organization doesn't exist yet
	}
	if err != nil {
		return nil, err
	}

	return org, nil
}

// Update updates an organization
func (r *OrganizationRepository) Update(org *domain.Organization) error {
	query := `
		UPDATE organizations
		SET name = $1, plan_type = $2, max_agents = $3, max_users = $4, is_active = $5, enforcement_mode = $6, community_intelligence_enabled = $7, community_intelligence_consented_at = $8, updated_at = $9
		WHERE id = $10
	`

	org.UpdatedAt = time.Now()

	// Default to monitoring mode if not set
	if org.EnforcementMode == "" {
		org.EnforcementMode = domain.EnforcementModeMonitoring
	}

	_, err := r.db.Exec(query,
		org.Name,
		org.PlanType,
		org.MaxAgents,
		org.MaxUsers,
		org.IsActive,
		org.EnforcementMode,
		org.CommunityIntelligenceEnabled,
		org.CommunityIntelligenceConsentedAt,
		org.UpdatedAt,
		org.ID,
	)

	return err
}

// ListAll returns all active organizations
func (r *OrganizationRepository) ListAll() ([]*domain.Organization, error) {
	query := `
		SELECT id, name, domain, plan_type, max_agents, max_users, is_active, COALESCE(enforcement_mode, 'monitoring'), community_intelligence_enabled, community_intelligence_consented_at, created_at, updated_at
		FROM organizations
		WHERE is_active = true
		ORDER BY created_at ASC
	`

	rows, err := r.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orgs := make([]*domain.Organization, 0)
	for rows.Next() {
		org := &domain.Organization{}
		if err := rows.Scan(
			&org.ID,
			&org.Name,
			&org.Domain,
			&org.PlanType,
			&org.MaxAgents,
			&org.MaxUsers,
			&org.IsActive,
			&org.EnforcementMode,
			&org.CommunityIntelligenceEnabled,
			&org.CommunityIntelligenceConsentedAt,
			&org.CreatedAt,
			&org.UpdatedAt,
		); err != nil {
			return nil, err
		}
		orgs = append(orgs, org)
	}

	return orgs, rows.Err()
}

// Delete deletes an organization. Its audit log rows and verification events
// are kept: in the same statement their references to the organization and to
// its users, agents and MCP servers become NULL and their text columns are
// cleared (migration 149). No route reads a row with no organization.
func (r *OrganizationRepository) Delete(id uuid.UUID) error {
	query := `DELETE FROM organizations WHERE id = $1`
	_, err := r.db.Exec(query, id)
	return err
}
