package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/oauth"
)

// ErrWorkloadEnrollmentRuleHeld is returned by SaveRule for a rule whose
// issuer, tenant claim and tenant value another organisation already holds.
var ErrWorkloadEnrollmentRuleHeld = errors.New("another organisation already holds a workload enrolment rule for this issuer, tenant claim and tenant value")

// WorkloadEnrollmentRuleService stores workload enrolment rules and answers
// which rules name an issuer. It fetches nothing: a rule holds its key set.
type WorkloadEnrollmentRuleService struct {
	rules  domain.WorkloadEnrollmentRuleRepository
	owners domain.WorkloadEnrollmentOwnerDirectory
	now    func() time.Time
}

// NewWorkloadEnrollmentRuleService creates the service.
func NewWorkloadEnrollmentRuleService(rules domain.WorkloadEnrollmentRuleRepository, owners domain.WorkloadEnrollmentOwnerDirectory) *WorkloadEnrollmentRuleService {
	return &WorkloadEnrollmentRuleService{rules: rules, owners: owners, now: time.Now}
}

// SaveRule stores the rule of its organisation with this name: it creates it,
// or replaces the one that exists. It refuses a rule that fails Validate, a
// rule whose issuer is not an https URL with a host and no user information,
// query or fragment, a rule whose issuer, tenant claim and tenant value
// another organisation holds, and a rule that would replace one of another
// source. A refused rule is not stored.
func (s *WorkloadEnrollmentRuleService) SaveRule(ctx context.Context, rule *domain.WorkloadEnrollmentRule) error {
	if err := rule.Validate(); err != nil {
		return err
	}
	if err := oauth.CheckOIDCIssuer(rule.Issuer); err != nil {
		return fmt.Errorf("the issuer of a workload enrolment rule is refused: %w", err)
	}
	held, err := s.rules.HeldByOtherOrganization(ctx, rule.OrganizationID, rule.Issuer, rule.TenantClaim, rule.TenantValue)
	if err != nil {
		return err
	}
	if held {
		return ErrWorkloadEnrollmentRuleHeld
	}

	now := s.now().UTC()
	existing, err := s.rules.GetByOrganizationAndName(ctx, rule.OrganizationID, rule.Name)
	switch {
	case errors.Is(err, domain.ErrWorkloadEnrollmentRuleNotFound):
		if rule.ID == uuid.Nil {
			rule.ID = uuid.New()
		}
		rule.CreatedAt, rule.UpdatedAt = now, now
		return s.rules.Create(ctx, rule)
	case err != nil:
		return err
	}
	if existing.Source != rule.Source {
		return fmt.Errorf("the workload enrolment rule %q was written by source %s and is not replaced by source %s", rule.Name, existing.Source, rule.Source)
	}
	rule.ID, rule.CreatedAt, rule.UpdatedAt = existing.ID, existing.CreatedAt, now
	return s.rules.Update(ctx, rule)
}

// RulesForIssuer returns the enabled rules that name issuer and have an owner.
// A rule with no owner admits nobody, so it is not returned.
func (s *WorkloadEnrollmentRuleService) RulesForIssuer(ctx context.Context, issuer string) ([]*domain.WorkloadEnrollmentRule, error) {
	rules, err := s.rules.ListEnabledByIssuer(ctx, issuer)
	if err != nil {
		return nil, err
	}
	owned := make([]*domain.WorkloadEnrollmentRule, 0, len(rules))
	for _, rule := range rules {
		if rule.Enabled && rule.OwnerUserID != nil {
			owned = append(owned, rule)
		}
	}
	return owned, nil
}

// SeedFromEnvironment writes or updates the one rule named "environment" from
// the WORKLOAD_ENROLL_RULE_* settings, in the organisation with domain
// organizationDomain, owned by that organisation's first administrator. It
// returns the rule it stored, or nil with no error when none of the rule's
// variables is set. It fetches nothing.
//
// A refusal is an error whose text names the reason and never repeats the key
// set. Without an administrator the rule is not written; the first start that
// finds one writes it. An update keeps the rule's owner and whether it is
// enabled, so an administrator who disabled it keeps it disabled; a rule with
// no owner is given to the first administrator.
func (s *WorkloadEnrollmentRuleService) SeedFromEnvironment(ctx context.Context, cfg config.WorkloadEnrollConfig, organizationDomain string) (*domain.WorkloadEnrollmentRule, error) {
	if cfg.Issuer == "" && cfg.TenantClaim == "" && cfg.TenantValue == "" && cfg.JWKS == "" && len(cfg.Capabilities) == 0 {
		return nil, nil
	}
	if cfg.TenantClaim == "" {
		return nil, domain.ErrWorkloadEnrollmentTenantClaimMissing
	}
	if cfg.Audience == "" {
		return nil, errors.New("WORKLOAD_ENROLL_AUDIENCE is not set: a workload token must carry this server's public address as its audience")
	}
	if cfg.Issuer == "" {
		return nil, errors.New("WORKLOAD_ENROLL_RULE_ISSUER is not set")
	}

	organizationID, ownerID, err := s.owners.FirstAdministrator(ctx, organizationDomain)
	if errors.Is(err, domain.ErrWorkloadEnrollmentNoAdministrator) {
		return nil, errors.New("no administrator exists yet; the first start that finds one applies it")
	}
	if err != nil {
		return nil, err
	}

	rule := &domain.WorkloadEnrollmentRule{
		OrganizationID: organizationID,
		Name:           domain.WorkloadEnrollmentEnvironmentRuleName,
		Issuer:         cfg.Issuer,
		TenantClaim:    cfg.TenantClaim,
		TenantValue:    cfg.TenantValue,
		ClaimMatches:   map[string]string{},
		KeySet:         json.RawMessage(cfg.JWKS),
		Capabilities:   append(make([]string, 0, len(cfg.Capabilities)), cfg.Capabilities...),
		OwnerUserID:    &ownerID,
		Source:         domain.WorkloadEnrollmentSourceEnvironment,
		Enabled:        true,
	}
	existing, err := s.rules.GetByOrganizationAndName(ctx, organizationID, rule.Name)
	switch {
	case errors.Is(err, domain.ErrWorkloadEnrollmentRuleNotFound):
	case err != nil:
		return nil, err
	default:
		rule.Enabled = existing.Enabled
		rule.ClaimMatches = existing.ClaimMatches
		if existing.OwnerUserID != nil {
			rule.OwnerUserID = existing.OwnerUserID
		}
	}
	if err := s.SaveRule(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}
