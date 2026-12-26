package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/oauth"
)

// ErrWorkloadEnrollmentRuleHeld is returned by SaveRule for a rule whose
// issuer, tenant claim and tenant value another organisation already holds.
var ErrWorkloadEnrollmentRuleHeld = domain.ErrWorkloadEnrollmentRuleHeld

// MaxWorkloadEnrollmentRuleNameLength is the longest name, in characters, of a
// rule an administrator creates.
const MaxWorkloadEnrollmentRuleNameLength = 255

// WorkloadEnrollmentRuleInvalidError is returned by SaveRule and
// CreateAdminRule for a rule refused for what it says, before the store is
// asked. Its text is the reason and repeats no key set.
type WorkloadEnrollmentRuleInvalidError struct {
	Reason string
	cause  error
}

func (e *WorkloadEnrollmentRuleInvalidError) Error() string { return e.Reason }

// Unwrap returns the error the reason was taken from.
func (e *WorkloadEnrollmentRuleInvalidError) Unwrap() error { return e.cause }

func invalidWorkloadEnrollmentRule(cause error) error {
	return &WorkloadEnrollmentRuleInvalidError{Reason: cause.Error(), cause: cause}
}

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
// source, or one with another ID than the rule carries. A refused rule is not
// stored. The question who holds the three values and the write are one step of
// the store (its Save). A refusal for what the rule itself says is a
// *WorkloadEnrollmentRuleInvalidError.
func (s *WorkloadEnrollmentRuleService) SaveRule(ctx context.Context, rule *domain.WorkloadEnrollmentRule) error {
	if err := rule.Validate(); err != nil {
		return invalidWorkloadEnrollmentRule(err)
	}
	if err := oauth.CheckOIDCIssuer(rule.Issuer); err != nil {
		return invalidWorkloadEnrollmentRule(fmt.Errorf("the issuer of a workload enrolment rule is refused: %w", err))
	}
	return s.rules.Save(ctx, rule, s.now().UTC())
}

// WorkloadEnrollmentRuleInput is what an administrator says of a new rule.
type WorkloadEnrollmentRuleInput struct {
	Name         string
	Issuer       string
	TenantClaim  string
	TenantValue  string
	ClaimMatches map[string]string
	KeySet       json.RawMessage
	Capabilities []string
}

// CreateAdminRule stores a new, enabled rule of the organisation through
// SaveRule, with the source admin, owned by the administrator who asks. It
// replaces no rule: a name the organisation uses is refused with
// domain.ErrWorkloadEnrollmentRuleNameTaken, or with a
// *domain.WorkloadEnrollmentRuleSourceError when the rule of that name came
// from the environment. The name of the environment's rule is refused also
// while no such rule is stored, so that a later start can write it.
func (s *WorkloadEnrollmentRuleService) CreateAdminRule(ctx context.Context, organizationID, administratorID uuid.UUID, in WorkloadEnrollmentRuleInput) (*domain.WorkloadEnrollmentRule, error) {
	name := strings.TrimSpace(in.Name)
	if name == domain.WorkloadEnrollmentEnvironmentRuleName {
		return nil, invalidWorkloadEnrollmentRule(fmt.Errorf("the name %q belongs to the rule the server writes from its environment", name))
	}
	if utf8.RuneCountInString(name) > MaxWorkloadEnrollmentRuleNameLength {
		return nil, invalidWorkloadEnrollmentRule(fmt.Errorf("a workload enrolment rule's name holds at most %d characters", MaxWorkloadEnrollmentRuleNameLength))
	}
	matches := make(map[string]string, len(in.ClaimMatches))
	for claim, value := range in.ClaimMatches {
		matches[claim] = value
	}
	rule := &domain.WorkloadEnrollmentRule{
		// A new ID makes the store refuse a name in use instead of replacing
		// the rule that has it.
		ID:             uuid.New(),
		OrganizationID: organizationID,
		Name:           name,
		Issuer:         in.Issuer,
		TenantClaim:    in.TenantClaim,
		TenantValue:    in.TenantValue,
		ClaimMatches:   matches,
		KeySet:         in.KeySet,
		Capabilities:   append(make([]string, 0, len(in.Capabilities)), in.Capabilities...),
		OwnerUserID:    &administratorID,
		Source:         domain.WorkloadEnrollmentSourceAdmin,
		Enabled:        true,
	}
	if err := s.SaveRule(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

// ListRules returns every rule of the organisation, of either source, enabled
// or not, the oldest first.
func (s *WorkloadEnrollmentRuleService) ListRules(ctx context.Context, organizationID uuid.UUID) ([]*domain.WorkloadEnrollmentRule, error) {
	return s.rules.ListByOrganization(ctx, organizationID)
}

// GetRule returns the rule, or domain.ErrWorkloadEnrollmentRuleNotFound. The
// caller checks whose it is.
func (s *WorkloadEnrollmentRuleService) GetRule(ctx context.Context, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	return s.rules.GetByID(ctx, id)
}

// DisableRule makes the organisation's rule admit nobody and returns it. The
// rule written from the environment stays disabled over later starts, since
// SeedFromEnvironment keeps whether a rule is enabled.
func (s *WorkloadEnrollmentRuleService) DisableRule(ctx context.Context, organizationID, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	return s.rules.Disable(ctx, organizationID, id, s.now().UTC())
}

// DeleteRule removes the organisation's rule and returns the rule it removed.
// The agents the rule enrolled stay. The rule written from the environment is
// written again, enabled, by the next start that has its variables.
func (s *WorkloadEnrollmentRuleService) DeleteRule(ctx context.Context, organizationID, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	return s.rules.Delete(ctx, organizationID, id)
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
