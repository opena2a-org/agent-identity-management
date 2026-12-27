package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// seedRules is an in-memory rule store and owner directory. The seed lists,
// disables and deletes no rule, so those methods come from the nil interface.
type seedRules struct {
	domain.WorkloadEnrollmentRuleRepository
	rules         []*domain.WorkloadEnrollmentRule
	org, admin    uuid.UUID
	hasAdmin      bool
	asked         int
	adminOrgAsked string
}

func (s *seedRules) FirstAdministrator(_ context.Context, orgDomain string) (uuid.UUID, uuid.UUID, error) {
	s.asked++
	s.adminOrgAsked = orgDomain
	if !s.hasAdmin {
		return uuid.Nil, uuid.Nil, domain.ErrWorkloadEnrollmentNoAdministrator
	}
	return s.org, s.admin, nil
}

func (s *seedRules) Create(_ context.Context, r *domain.WorkloadEnrollmentRule) error {
	c := *r
	s.rules = append(s.rules, &c)
	return nil
}

func (s *seedRules) Update(_ context.Context, r *domain.WorkloadEnrollmentRule) error {
	for i, held := range s.rules {
		if held.ID == r.ID {
			c := *r
			s.rules[i] = &c
			return nil
		}
	}
	return domain.ErrWorkloadEnrollmentRuleNotFound
}

func (s *seedRules) GetByID(_ context.Context, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	for _, r := range s.rules {
		if r.ID == id {
			c := *r
			return &c, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

func (s *seedRules) ListEnabledByIssuer(_ context.Context, issuer string) ([]*domain.WorkloadEnrollmentRule, error) {
	var out []*domain.WorkloadEnrollmentRule
	for _, r := range s.rules {
		if r.Issuer == issuer && r.Enabled {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *seedRules) GetByOrganizationAndName(_ context.Context, org uuid.UUID, name string) (*domain.WorkloadEnrollmentRule, error) {
	for _, r := range s.rules {
		if r.OrganizationID == org && r.Name == name {
			c := *r
			return &c, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

func (s *seedRules) HeldByOtherOrganization(_ context.Context, org uuid.UUID, issuer, claim, value string) (bool, error) {
	for _, r := range s.rules {
		if r.OrganizationID != org && r.Issuer == issuer && r.TenantClaim == claim && r.TenantValue == value {
			return true, nil
		}
	}
	return false, nil
}

func (s *seedRules) Save(ctx context.Context, r *domain.WorkloadEnrollmentRule, now time.Time) error {
	if held, _ := s.HeldByOtherOrganization(ctx, r.OrganizationID, r.Issuer, r.TenantClaim, r.TenantValue); held {
		return domain.ErrWorkloadEnrollmentRuleHeld
	}
	existing, err := s.GetByOrganizationAndName(ctx, r.OrganizationID, r.Name)
	if err != nil {
		if r.ID == uuid.Nil {
			r.ID = uuid.New()
		}
		r.CreatedAt, r.UpdatedAt = now, now
		return s.Create(ctx, r)
	}
	if existing.Source != r.Source {
		return &domain.WorkloadEnrollmentRuleSourceError{Name: r.Name, StoredSource: existing.Source, Source: r.Source}
	}
	r.ID, r.CreatedAt, r.UpdatedAt = existing.ID, existing.CreatedAt, now
	return s.Update(ctx, r)
}

func newSeedRules(hasAdmin bool) *seedRules {
	return &seedRules{org: uuid.New(), admin: uuid.New(), hasAdmin: hasAdmin}
}

// seedEnvironment returns the six settings of a rule, with a public key made
// for the test, and the x value of that key.
func seedEnvironment(t *testing.T) (config.WorkloadEnrollConfig, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating a key: %v", err)
	}
	x := base64.RawURLEncoding.EncodeToString(pub)
	return config.WorkloadEnrollConfig{
		Audience:     "https://aim.example.test",
		Issuer:       "https://tokens.example.test",
		TenantClaim:  "org_id",
		TenantValue:  "acme",
		JWKS:         fmt.Sprintf(`{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"test-key","x":%q}]}`, x),
		Capabilities: []string{"agents:register"},
	}, x
}

func runWorkloadSeed(t *testing.T, store *seedRules, cfg config.WorkloadEnrollConfig) string {
	t.Helper()
	return captureProcessOutput(t, func() {
		logWorkloadEnrollmentSeed(application.NewWorkloadEnrollmentRuleService(store, store), cfg)
	})
}

func assertNoKeyMember(t *testing.T, what, text, x string) {
	t.Helper()
	if strings.Contains(text, x) {
		t.Errorf("%s repeats the x member of the key set (%s is %d bytes, the member %d)", what, what, len(text), len(x))
	}
}

func TestWorkloadEnrollmentRuleSeed_AllSixVariablesWriteOneRuleAndASecondStartKeepsIt(t *testing.T) {
	store := newSeedRules(true)
	cfg, x := seedEnvironment(t)

	out := runWorkloadSeed(t, store, cfg)
	assertNoKeyMember(t, "the log", out, x)
	if want := "Workload enrolment rule from the environment applied: issuer https://tokens.example.test, tenant claim org_id"; !strings.Contains(out, want) {
		t.Errorf("log = %q, want a line with %q", out, want)
	}
	if got := strings.Count(strings.TrimSpace(out), "\n") + 1; got != 1 {
		t.Errorf("%d log lines, want 1", got)
	}
	if store.adminOrgAsked != adminSeedOrgDomain {
		t.Errorf("the rule was looked up for organization %q, want %q", store.adminOrgAsked, adminSeedOrgDomain)
	}
	if len(store.rules) != 1 {
		t.Fatalf("%d rules, want 1", len(store.rules))
	}
	rule := store.rules[0]
	if rule.Source != domain.WorkloadEnrollmentSourceEnvironment || rule.Name != "environment" ||
		rule.OrganizationID != store.org || rule.OwnerUserID == nil || *rule.OwnerUserID != store.admin || !rule.Enabled {
		t.Errorf("the rule is not the environment rule of the first administrator's organization")
	}
	id := rule.ID

	runWorkloadSeed(t, store, cfg)
	if len(store.rules) != 1 || store.rules[0].ID != id {
		t.Errorf("a second start left %d rules, want the same one", len(store.rules))
	}

	cfg.TenantValue = "globex"
	cfg.Capabilities = []string{"agents:register", "agents:read"}
	out = runWorkloadSeed(t, store, cfg)
	assertNoKeyMember(t, "the log", out, x)
	if len(store.rules) != 1 || store.rules[0].ID != id || store.rules[0].TenantValue != "globex" || len(store.rules[0].Capabilities) != 2 {
		t.Errorf("a changed value did not update the one rule: %d rules", len(store.rules))
	}
}

func TestWorkloadEnrollmentRuleSeed_AnAdministratorsDisabledRuleStaysDisabled(t *testing.T) {
	store := newSeedRules(true)
	cfg, _ := seedEnvironment(t)
	runWorkloadSeed(t, store, cfg)
	store.rules[0].Enabled = false
	runWorkloadSeed(t, store, cfg)
	if store.rules[0].Enabled {
		t.Error("a restart enabled a rule an administrator disabled")
	}
}

func TestWorkloadEnrollmentRuleSeed_RefusedSeedLogsOneLineAndStoresNothing(t *testing.T) {
	cases := map[string]struct {
		mutate   func(*config.WorkloadEnrollConfig)
		hasAdmin bool
		want     string
	}{
		"tenant claim unset": {func(c *config.WorkloadEnrollConfig) { c.TenantClaim = "" }, true,
			"A workload enrolment rule needs a claim that names your organisation at its issuer."},
		"audience unset":   {func(c *config.WorkloadEnrollConfig) { c.Audience = "" }, true, "WORKLOAD_ENROLL_AUDIENCE"},
		"bad key set":      {func(c *config.WorkloadEnrollConfig) { c.JWKS = `{"keys":[{"kty":"oct","k":"c2VjcmV0"}]}` }, true, "symmetric key"},
		"key set not JSON": {func(c *config.WorkloadEnrollConfig) { c.JWKS = "c2VjcmV0" }, true, "not a JSON Web Key Set"},
		"http issuer":      {func(c *config.WorkloadEnrollConfig) { c.Issuer = "http://tokens.example.test" }, true, "https"},
		"no administrator": {func(c *config.WorkloadEnrollConfig) {}, false, "no administrator exists yet; the first start that finds one applies it"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			store := newSeedRules(tc.hasAdmin)
			cfg, x := seedEnvironment(t)
			tc.mutate(&cfg)
			out := runWorkloadSeed(t, store, cfg)
			assertNoKeyMember(t, "the log", out, x)
			failIfSecret(t, out, "c2VjcmV0")
			if !strings.Contains(out, "Workload enrolment rule from the environment not applied: ") || !strings.Contains(out, tc.want) {
				t.Errorf("log = %q, want the not-applied line with %q", out, tc.want)
			}
			if got := strings.Count(strings.TrimSpace(out), "\n") + 1; got != 1 {
				t.Errorf("%d log lines, want 1", got)
			}
			if len(store.rules) != 0 {
				t.Errorf("%d rules stored, want none", len(store.rules))
			}
		})
	}
}

func failIfSecret(t *testing.T, text, secret string) {
	t.Helper()
	if strings.Contains(text, secret) {
		t.Errorf("the log repeats a key set member (the log is %d bytes)", len(text))
	}
}

func TestWorkloadEnrollmentRuleSeed_NoVariableSetDoesNothingAndLogsNothing(t *testing.T) {
	store := newSeedRules(true)
	out := runWorkloadSeed(t, store, config.WorkloadEnrollConfig{Capabilities: []string{}})
	if out != "" {
		t.Errorf("a start with no variable set logged %d bytes", len(out))
	}
	if len(store.rules) != 0 || store.asked != 0 {
		t.Errorf("%d rules stored, %d lookups; want none", len(store.rules), store.asked)
	}

	// The audience alone describes no rule.
	out = runWorkloadSeed(t, store, config.WorkloadEnrollConfig{Audience: "https://aim.example.test"})
	if out != "" || len(store.rules) != 0 {
		t.Errorf("the audience alone logged %d bytes and stored %d rules", len(out), len(store.rules))
	}
}
