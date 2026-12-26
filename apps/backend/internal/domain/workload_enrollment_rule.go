package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// WorkloadEnrollmentSourceEnvironment marks the one rule the install writes
	// from its environment, named WorkloadEnrollmentEnvironmentRuleName.
	WorkloadEnrollmentSourceEnvironment = "environment"
	// WorkloadEnrollmentSourceAdmin marks a rule an administrator wrote.
	WorkloadEnrollmentSourceAdmin = "admin"

	// WorkloadEnrollmentEnvironmentRuleName is the name of the rule written from
	// the environment.
	WorkloadEnrollmentEnvironmentRuleName = "environment"

	// MaxWorkloadEnrollmentKeySetBytes is the largest key set a rule holds.
	MaxWorkloadEnrollmentKeySetBytes = 64 * 1024
	// MaxWorkloadEnrollmentCapabilities is the most capabilities a rule names.
	MaxWorkloadEnrollmentCapabilities = 64
)

// ErrWorkloadEnrollmentTenantClaimMissing is returned by Validate for a rule
// that names no tenant claim.
var ErrWorkloadEnrollmentTenantClaimMissing = errors.New(
	"A workload enrolment rule needs a claim that names your organisation at its issuer. " +
		"Without it, any tenant of that issuer could enrol here.")

// ErrWorkloadEnrollmentRuleNotFound is returned by GetByID,
// GetByOrganizationAndName, Disable and Delete for a rule that does not exist.
var ErrWorkloadEnrollmentRuleNotFound = errors.New("workload enrolment rule not found")

// ErrWorkloadEnrollmentRuleHeld is returned by Save for a rule whose issuer,
// tenant claim and tenant value another organisation holds.
var ErrWorkloadEnrollmentRuleHeld = errors.New("another organisation already holds a workload enrolment rule for this issuer, tenant claim and tenant value")

// ErrWorkloadEnrollmentRuleNameTaken is returned by Save for a rule that
// carries an ID while the organisation has another rule of that name.
var ErrWorkloadEnrollmentRuleNameTaken = errors.New("the organisation already has a workload enrolment rule of this name")

// WorkloadEnrollmentRuleSourceError is returned by Save for a rule that would
// replace the rule of the same name written by another source.
type WorkloadEnrollmentRuleSourceError struct {
	Name         string
	StoredSource string
	Source       string
}

func (e *WorkloadEnrollmentRuleSourceError) Error() string {
	return fmt.Sprintf("the workload enrolment rule %q was written by source %s and is not replaced by source %s", e.Name, e.StoredSource, e.Source)
}

// WorkloadEnrollmentRule states that the server believes tokens signed by one
// outside issuer, for the tenant of that issuer that is this organisation. The
// rule holds the issuer's public keys: nothing is fetched to read it.
type WorkloadEnrollmentRule struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	Name           string
	Issuer         string
	// TenantClaim is the claim of the issuer's tokens that names the tenant, and
	// TenantValue the value of it that means this organisation.
	TenantClaim string
	TenantValue string
	// ClaimMatches are further claims that must equal these values exactly.
	ClaimMatches map[string]string
	// KeySet is a JWK Set (RFC 7517) of public keys, as JSON.
	KeySet       json.RawMessage
	Capabilities []string
	// OwnerUserID is the administrator the rule belongs to; nil once that
	// account is deleted, and a rule with no owner admits nobody.
	OwnerUserID *uuid.UUID
	// Source is WorkloadEnrollmentSourceEnvironment or WorkloadEnrollmentSourceAdmin.
	Source    string
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// WorkloadEnrollmentRuleRepository stores workload enrolment rules.
type WorkloadEnrollmentRuleRepository interface {
	// Create stores a new rule.
	Create(ctx context.Context, rule *WorkloadEnrollmentRule) error
	// Update replaces the rule with the same ID, except its organisation, its
	// source and its creation time.
	Update(ctx context.Context, rule *WorkloadEnrollmentRule) error
	// GetByID returns the rule, or ErrWorkloadEnrollmentRuleNotFound.
	GetByID(ctx context.Context, id uuid.UUID) (*WorkloadEnrollmentRule, error)
	// ListEnabledByIssuer returns the enabled rules that name issuer, whether or
	// not they have an owner.
	ListEnabledByIssuer(ctx context.Context, issuer string) ([]*WorkloadEnrollmentRule, error)
	// GetByOrganizationAndName returns the organisation's rule of that name, or
	// ErrWorkloadEnrollmentRuleNotFound.
	GetByOrganizationAndName(ctx context.Context, organizationID uuid.UUID, name string) (*WorkloadEnrollmentRule, error)
	// HeldByOtherOrganization reports whether an organisation other than
	// organizationID holds a rule, enabled or not, with this issuer, tenant claim
	// and tenant value.
	HeldByOtherOrganization(ctx context.Context, organizationID uuid.UUID, issuer, tenantClaim, tenantValue string) (bool, error)
	// Save stores the rule of its organisation with this name as one step: it
	// asks whether another organisation holds the rule's issuer, tenant claim
	// and tenant value, and creates the rule or replaces the one that exists,
	// so that no two organisations hold the same three values at any moment.
	// It returns ErrWorkloadEnrollmentRuleHeld when another organisation holds
	// them, and a *WorkloadEnrollmentRuleSourceError when the rule that exists
	// was written by another source; neither stores anything. A new rule gets
	// an ID when it has none and now as both of its times; a replaced rule
	// keeps its ID and creation time and gets now as its update time. Save
	// writes these to rule. A rule that carries an ID replaces only the rule
	// with that ID: when the rule of its name has another one, Save returns
	// ErrWorkloadEnrollmentRuleNameTaken and stores nothing, so a caller that
	// gives a new ID creates a rule and replaces none.
	Save(ctx context.Context, rule *WorkloadEnrollmentRule, now time.Time) error
	// ListByOrganization returns every rule of the organisation, of either
	// source, enabled or not, the oldest first.
	ListByOrganization(ctx context.Context, organizationID uuid.UUID) ([]*WorkloadEnrollmentRule, error)
	// Disable makes the organisation's rule with this ID admit nobody, with now
	// as its update time, and returns it. A rule that is disabled stays so. It
	// returns ErrWorkloadEnrollmentRuleNotFound when the organisation has no
	// such rule.
	Disable(ctx context.Context, organizationID, id uuid.UUID, now time.Time) (*WorkloadEnrollmentRule, error)
	// Delete removes the organisation's rule with this ID and returns the rule
	// it removed, or ErrWorkloadEnrollmentRuleNotFound when the organisation
	// has no such rule.
	Delete(ctx context.Context, organizationID, id uuid.UUID) (*WorkloadEnrollmentRule, error)
}

// workloadKeySetPrivateMembers are the members of a JWK that belong to a
// private key (RFC 7518, sections 6.2.2 and 6.3.2).
var workloadKeySetPrivateMembers = []string{"d", "p", "q", "dp", "dq", "qi"}

// workloadKeySetKeyTypes are the key types a rule's key set may hold: public
// keys that verify a signature. A symmetric key (kty oct) is not among them.
var workloadKeySetKeyTypes = map[string]bool{"RSA": true, "EC": true, "OKP": true}

// Validate refuses a rule that could admit more than its own organisation, or
// that holds a key it must not hold. No error text repeats the key set.
func (r *WorkloadEnrollmentRule) Validate() error {
	if strings.TrimSpace(r.TenantClaim) == "" {
		return ErrWorkloadEnrollmentTenantClaimMissing
	}
	if strings.TrimSpace(r.TenantValue) == "" {
		return errors.New("a workload enrolment rule needs the value of the tenant claim that means your organisation")
	}
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("a workload enrolment rule needs a name")
	}
	if strings.TrimSpace(r.Issuer) == "" {
		return errors.New("a workload enrolment rule needs an issuer")
	}
	if r.Source != WorkloadEnrollmentSourceEnvironment && r.Source != WorkloadEnrollmentSourceAdmin {
		return errors.New("a workload enrolment rule's source is environment or admin")
	}
	for claim := range r.ClaimMatches {
		if strings.TrimSpace(claim) == "" {
			return errors.New("a workload enrolment rule's claim matches need a claim name")
		}
	}
	if len(r.Capabilities) > MaxWorkloadEnrollmentCapabilities {
		return fmt.Errorf("a workload enrolment rule names at most %d capabilities, not %d", MaxWorkloadEnrollmentCapabilities, len(r.Capabilities))
	}
	for _, capability := range r.Capabilities {
		if strings.TrimSpace(capability) == "" {
			return errors.New("a workload enrolment rule's capabilities must not be empty")
		}
	}
	return validateWorkloadKeySet(r.KeySet)
}

func validateWorkloadKeySet(keySet json.RawMessage) error {
	if len(keySet) == 0 {
		return errors.New("a workload enrolment rule needs a key set")
	}
	if len(keySet) > MaxWorkloadEnrollmentKeySetBytes {
		return fmt.Errorf("the key set is %d bytes; a rule holds at most %d", len(keySet), MaxWorkloadEnrollmentKeySetBytes)
	}
	// The members are decoded only to be checked by name; no error below
	// carries one.
	var set struct {
		Keys []map[string]json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(keySet, &set); err != nil {
		return errors.New("the key set is not a JSON Web Key Set: a JSON object with a keys array of objects")
	}
	if len(set.Keys) == 0 {
		return errors.New("a workload enrolment rule needs a key set with at least one key")
	}
	for i, key := range set.Keys {
		for _, member := range workloadKeySetPrivateMembers {
			if _, ok := key[member]; ok {
				return fmt.Errorf("key %d of the key set holds a private member; a rule holds public keys only", i)
			}
		}
		var kty string
		if raw, ok := key["kty"]; ok {
			_ = json.Unmarshal(raw, &kty)
		}
		if kty == "oct" {
			return fmt.Errorf("key %d of the key set is a symmetric key; a rule holds public keys only", i)
		}
		if !workloadKeySetKeyTypes[kty] {
			return fmt.Errorf("key %d of the key set has no supported key type (RSA, EC or OKP)", i)
		}
	}
	return nil
}

// ErrWorkloadEnrollmentNoAdministrator is returned by a
// WorkloadEnrollmentOwnerDirectory when the organisation does not exist or has
// no administrator yet.
var ErrWorkloadEnrollmentNoAdministrator = errors.New("no administrator exists yet")

// WorkloadEnrollmentOwnerDirectory finds who owns the rule written from the
// environment.
type WorkloadEnrollmentOwnerDirectory interface {
	// FirstAdministrator returns the organisation with this domain and its
	// first administrator (the oldest account with the admin role that is not
	// deleted), or ErrWorkloadEnrollmentNoAdministrator.
	FirstAdministrator(ctx context.Context, organizationDomain string) (organizationID, userID uuid.UUID, err error)
}
