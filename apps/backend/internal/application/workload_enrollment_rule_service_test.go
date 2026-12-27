package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// fakeWorkloadRules is an in-memory domain.WorkloadEnrollmentRuleRepository.
type fakeWorkloadRules struct {
	mu    sync.Mutex
	rules []*domain.WorkloadEnrollmentRule
	// saves counts the calls of Save; creates and updates count the calls of
	// Create and Update that Save did not make.
	saves, creates, updates int
}

func (f *fakeWorkloadRules) Create(_ context.Context, r *domain.WorkloadEnrollmentRule) error {
	f.creates++
	c := *r
	f.rules = append(f.rules, &c)
	return nil
}

func (f *fakeWorkloadRules) Update(_ context.Context, r *domain.WorkloadEnrollmentRule) error {
	f.updates++
	for i, held := range f.rules {
		if held.ID == r.ID {
			c := *r
			c.OrganizationID, c.Source, c.CreatedAt = held.OrganizationID, held.Source, held.CreatedAt
			f.rules[i] = &c
			return nil
		}
	}
	return domain.ErrWorkloadEnrollmentRuleNotFound
}

func (f *fakeWorkloadRules) GetByID(_ context.Context, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	for _, r := range f.rules {
		if r.ID == id {
			c := *r
			return &c, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

func (f *fakeWorkloadRules) ListEnabledByIssuer(_ context.Context, issuer string) ([]*domain.WorkloadEnrollmentRule, error) {
	var out []*domain.WorkloadEnrollmentRule
	for _, r := range f.rules {
		if r.Issuer == issuer && r.Enabled {
			c := *r
			out = append(out, &c)
		}
	}
	return out, nil
}

func (f *fakeWorkloadRules) GetByOrganizationAndName(_ context.Context, org uuid.UUID, name string) (*domain.WorkloadEnrollmentRule, error) {
	for _, r := range f.rules {
		if r.OrganizationID == org && r.Name == name {
			c := *r
			return &c, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

func (f *fakeWorkloadRules) HeldByOtherOrganization(_ context.Context, org uuid.UUID, issuer, claim, value string) (bool, error) {
	for _, r := range f.rules {
		if r.OrganizationID != org && r.Issuer == issuer && r.TenantClaim == claim && r.TenantValue == value {
			return true, nil
		}
	}
	return false, nil
}

// Save is the one step of the store: the question who holds the three values
// and the write, with nothing between them. saves counts its calls.
func (f *fakeWorkloadRules) Save(ctx context.Context, r *domain.WorkloadEnrollmentRule, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves++
	if held, _ := f.HeldByOtherOrganization(ctx, r.OrganizationID, r.Issuer, r.TenantClaim, r.TenantValue); held {
		return domain.ErrWorkloadEnrollmentRuleHeld
	}
	existing, err := f.GetByOrganizationAndName(ctx, r.OrganizationID, r.Name)
	if errors.Is(err, domain.ErrWorkloadEnrollmentRuleNotFound) {
		if r.ID == uuid.Nil {
			r.ID = uuid.New()
		}
		r.CreatedAt, r.UpdatedAt = now, now
		f.creates--
		return f.Create(ctx, r)
	}
	if existing.Source != r.Source {
		return &domain.WorkloadEnrollmentRuleSourceError{Name: r.Name, StoredSource: existing.Source, Source: r.Source}
	}
	if r.ID != uuid.Nil && r.ID != existing.ID {
		return domain.ErrWorkloadEnrollmentRuleNameTaken
	}
	r.ID, r.CreatedAt, r.UpdatedAt = existing.ID, existing.CreatedAt, now
	f.updates--
	return f.Update(ctx, r)
}

func (f *fakeWorkloadRules) ListByOrganization(_ context.Context, org uuid.UUID) ([]*domain.WorkloadEnrollmentRule, error) {
	out := make([]*domain.WorkloadEnrollmentRule, 0)
	for _, r := range f.rules {
		if r.OrganizationID == org {
			c := *r
			out = append(out, &c)
		}
	}
	return out, nil
}

func (f *fakeWorkloadRules) Disable(_ context.Context, org, id uuid.UUID, now time.Time) (*domain.WorkloadEnrollmentRule, error) {
	for _, r := range f.rules {
		if r.OrganizationID == org && r.ID == id {
			r.Enabled, r.UpdatedAt = false, now
			c := *r
			return &c, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

func (f *fakeWorkloadRules) Delete(_ context.Context, org, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	for i, r := range f.rules {
		if r.OrganizationID == org && r.ID == id {
			f.rules = append(f.rules[:i], f.rules[i+1:]...)
			return r, nil
		}
	}
	return nil, domain.ErrWorkloadEnrollmentRuleNotFound
}

type noWorkloadOwners struct{}

func (noWorkloadOwners) FirstAdministrator(context.Context, string) (uuid.UUID, uuid.UUID, error) {
	return uuid.Nil, uuid.Nil, domain.ErrWorkloadEnrollmentNoAdministrator
}

func newWorkloadRuleService() (*WorkloadEnrollmentRuleService, *fakeWorkloadRules) {
	repo := &fakeWorkloadRules{}
	return NewWorkloadEnrollmentRuleService(repo, noWorkloadOwners{}), repo
}

// workloadTestKeySet returns a JWK Set holding a public key made for the test,
// and the x value of that key.
func workloadTestKeySet(t *testing.T) (set json.RawMessage, x string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating a key: %v", err)
	}
	x = base64.RawURLEncoding.EncodeToString(pub)
	return json.RawMessage(fmt.Sprintf(`{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"test-key","x":%q}]}`, x)), x
}

func workloadTestRule(t *testing.T, org uuid.UUID) (*domain.WorkloadEnrollmentRule, string) {
	t.Helper()
	set, x := workloadTestKeySet(t)
	owner := uuid.New()
	return &domain.WorkloadEnrollmentRule{
		OrganizationID: org,
		Name:           "platform",
		Issuer:         "https://tokens.example.test",
		TenantClaim:    "org_id",
		TenantValue:    "acme",
		KeySet:         set,
		Capabilities:   []string{"agents:register"},
		OwnerUserID:    &owner,
		Source:         domain.WorkloadEnrollmentSourceAdmin,
		Enabled:        true,
	}, x
}

// failIfRepeated fails, printing lengths only, when text holds any of values.
func failIfRepeated(t *testing.T, what, text string, values ...string) {
	t.Helper()
	for _, v := range values {
		if v != "" && strings.Contains(text, v) {
			t.Errorf("%s repeats a member of the key set (%s is %d bytes, the member %d)", what, what, len(text), len(v))
		}
	}
}

func TestWorkloadEnrollmentRuleService_SavedRuleIsReadBackForItsIssuer(t *testing.T) {
	svc, _ := newWorkloadRuleService()
	rule, _ := workloadTestRule(t, uuid.New())
	if err := svc.SaveRule(context.Background(), rule); err != nil {
		t.Fatalf("SaveRule: %v", err)
	}
	got, err := svc.RulesForIssuer(context.Background(), "https://tokens.example.test")
	if err != nil {
		t.Fatalf("RulesForIssuer: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("RulesForIssuer returned %d rules, want 1", len(got))
	}
	if got[0].TenantClaim != "org_id" || got[0].TenantValue != "acme" || got[0].OrganizationID != rule.OrganizationID {
		t.Errorf("the rule read back does not match the rule saved")
	}
	if string(got[0].KeySet) != string(rule.KeySet) {
		t.Errorf("the key set read back differs from the key set saved")
	}
}

func TestWorkloadEnrollmentRuleService_EmptyTenantClaimIsRefusedAndNothingStored(t *testing.T) {
	svc, repo := newWorkloadRuleService()
	rule, _ := workloadTestRule(t, uuid.New())
	rule.TenantClaim = ""
	err := svc.SaveRule(context.Background(), rule)
	const want = "A workload enrolment rule needs a claim that names your organisation at its issuer. Without it, any tenant of that issuer could enrol here."
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want exactly %q", err, want)
	}
	if len(repo.rules) != 0 {
		t.Errorf("%d rules stored, want none", len(repo.rules))
	}
}

func TestWorkloadEnrollmentRuleService_PrivateAndSymmetricKeysAreRefused(t *testing.T) {
	const secretD, secretK = "cHJpdmF0ZS1tZW1iZXItdmFsdWU", "c3ltbWV0cmljLW1lbWJlci12YWx1ZQ"
	for name, set := range map[string]string{
		"private member": fmt.Sprintf(`{"keys":[{"kty":"OKP","crv":"Ed25519","x":"cHVibGljLXZhbHVl","d":%q}]}`, secretD),
		"symmetric key":  fmt.Sprintf(`{"keys":[{"kty":"oct","k":%q}]}`, secretK),
	} {
		t.Run(name, func(t *testing.T) {
			svc, repo := newWorkloadRuleService()
			rule, _ := workloadTestRule(t, uuid.New())
			rule.KeySet = json.RawMessage(set)
			err := svc.SaveRule(context.Background(), rule)
			if err == nil {
				t.Fatal("the rule was accepted")
			}
			failIfRepeated(t, "the error", err.Error(), secretD, secretK, "cHVibGljLXZhbHVl")
			if len(repo.rules) != 0 {
				t.Errorf("%d rules stored, want none", len(repo.rules))
			}
		})
	}
}

func TestWorkloadEnrollmentRuleService_IssuerMustBeAnHTTPSURLWithoutQuery(t *testing.T) {
	for _, issuer := range []string{"http://tokens.example.test", "https://tokens.example.test/?tenant=acme", "https://tokens.example.test#frag", "tokens.example.test"} {
		svc, repo := newWorkloadRuleService()
		rule, _ := workloadTestRule(t, uuid.New())
		rule.Issuer = issuer
		if err := svc.SaveRule(context.Background(), rule); err == nil {
			t.Errorf("the issuer %q was accepted", issuer)
		}
		if len(repo.rules) != 0 {
			t.Errorf("a rule with the issuer %q was stored", issuer)
		}
	}
}

func TestWorkloadEnrollmentRuleService_AnotherOrganisationCannotHoldTheSameTenant(t *testing.T) {
	svc, repo := newWorkloadRuleService()
	a, _ := workloadTestRule(t, uuid.New())
	if err := svc.SaveRule(context.Background(), a); err != nil {
		t.Fatalf("organisation A: %v", err)
	}
	b, _ := workloadTestRule(t, uuid.New())
	if err := svc.SaveRule(context.Background(), b); !errors.Is(err, ErrWorkloadEnrollmentRuleHeld) {
		t.Fatalf("organisation B: error = %v, want ErrWorkloadEnrollmentRuleHeld", err)
	}
	if len(repo.rules) != 1 {
		t.Errorf("%d rules stored, want 1", len(repo.rules))
	}
	// Another tenant value at the same issuer is a different rule.
	b.TenantValue = "globex"
	if err := svc.SaveRule(context.Background(), b); err != nil {
		t.Errorf("organisation B with its own tenant value: %v", err)
	}
}

func TestWorkloadEnrollmentRuleService_SavingTheSameNameReplacesTheRule(t *testing.T) {
	svc, repo := newWorkloadRuleService()
	org := uuid.New()
	rule, _ := workloadTestRule(t, org)
	if err := svc.SaveRule(context.Background(), rule); err != nil {
		t.Fatal(err)
	}
	next, _ := workloadTestRule(t, org)
	next.TenantValue = "acme-2"
	if err := svc.SaveRule(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	if len(repo.rules) != 1 || repo.rules[0].TenantValue != "acme-2" || repo.rules[0].ID != rule.ID {
		t.Errorf("the rule was not replaced in place: %d rules", len(repo.rules))
	}
}

func TestWorkloadEnrollmentRuleService_RulesForIssuerNamesOnlyEnabledOwnedRules(t *testing.T) {
	ctx := context.Background()
	svc, _ := newWorkloadRuleService()
	if got, err := svc.RulesForIssuer(ctx, "https://tokens.example.test"); err != nil || len(got) != 0 {
		t.Errorf("no rule saved: got %d rules, err %v", len(got), err)
	}

	rule, _ := workloadTestRule(t, uuid.New())
	if err := svc.SaveRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.RulesForIssuer(ctx, "https://other.example.test"); len(got) != 0 {
		t.Errorf("an issuer no rule names returned %d rules", len(got))
	}

	rule.Enabled = false
	if err := svc.SaveRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.RulesForIssuer(ctx, "https://tokens.example.test"); len(got) != 0 {
		t.Errorf("a disabled rule returned %d rules", len(got))
	}

	rule.Enabled, rule.OwnerUserID = true, nil
	if err := svc.SaveRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.RulesForIssuer(ctx, "https://tokens.example.test"); len(got) != 0 {
		t.Errorf("a rule with no owner returned %d rules", len(got))
	}
}

// SaveRule asks and writes through the store's Save and makes no write of its
// own, for a new rule, a replaced rule and a refused rule.
func TestWorkloadEnrollmentRuleService_SaveRuleWritesOnlyThroughSave(t *testing.T) {
	ctx := context.Background()
	svc, repo := newWorkloadRuleService()
	org := uuid.New()
	first, _ := workloadTestRule(t, org)
	if err := svc.SaveRule(ctx, first); err != nil {
		t.Fatalf("a new rule: %v", err)
	}
	if first.ID == uuid.Nil || first.CreatedAt.IsZero() || !first.CreatedAt.Equal(first.UpdatedAt) {
		t.Errorf("a new rule did not get an ID and one time for its creation and its update")
	}
	next, _ := workloadTestRule(t, org)
	if err := svc.SaveRule(ctx, next); err != nil {
		t.Fatalf("the same name again: %v", err)
	}
	if next.ID != first.ID || !next.CreatedAt.Equal(first.CreatedAt) {
		t.Errorf("a replaced rule did not keep its ID and its creation time")
	}
	other, _ := workloadTestRule(t, uuid.New())
	if err := svc.SaveRule(ctx, other); !errors.Is(err, ErrWorkloadEnrollmentRuleHeld) {
		t.Fatalf("another organisation: error = %v, want ErrWorkloadEnrollmentRuleHeld", err)
	}
	if repo.saves != 3 || repo.creates != 0 || repo.updates != 0 {
		t.Errorf("%d calls of Save, %d of Create and %d of Update outside it; want 3, 0 and 0", repo.saves, repo.creates, repo.updates)
	}
	if len(repo.rules) != 1 {
		t.Errorf("%d rules stored, want 1", len(repo.rules))
	}
}

// A rule is not replaced by a rule of another source, the stored rule stays as
// it was, and the refusal repeats no member of either key set.
func TestWorkloadEnrollmentRuleService_AnotherSourceDoesNotReplaceARule(t *testing.T) {
	ctx := context.Background()
	svc, repo := newWorkloadRuleService()
	org := uuid.New()
	stored, storedX := workloadTestRule(t, org)
	if err := svc.SaveRule(ctx, stored); err != nil {
		t.Fatal(err)
	}
	asked, askedX := workloadTestRule(t, org)
	asked.Source, asked.TenantValue = domain.WorkloadEnrollmentSourceEnvironment, "globex"
	err := svc.SaveRule(ctx, asked)
	const want = `the workload enrolment rule "platform" was written by source admin and is not replaced by source environment`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want exactly %q", err, want)
	}
	var sourceErr *domain.WorkloadEnrollmentRuleSourceError
	if !errors.As(err, &sourceErr) {
		t.Errorf("the error is not a *domain.WorkloadEnrollmentRuleSourceError")
	}
	failIfRepeated(t, "the error", err.Error(), storedX, askedX)
	if len(repo.rules) != 1 || repo.rules[0].TenantValue != "acme" || repo.rules[0].Source != domain.WorkloadEnrollmentSourceAdmin {
		t.Errorf("the stored rule changed: %d rules", len(repo.rules))
	}
}

// The refusal for a rule another organisation holds keeps its text and repeats
// no member of either key set.
func TestWorkloadEnrollmentRuleService_HeldRefusalKeepsItsTextAndNoKeyMember(t *testing.T) {
	ctx := context.Background()
	svc, _ := newWorkloadRuleService()
	a, aX := workloadTestRule(t, uuid.New())
	if err := svc.SaveRule(ctx, a); err != nil {
		t.Fatal(err)
	}
	b, bX := workloadTestRule(t, uuid.New())
	err := svc.SaveRule(ctx, b)
	if !errors.Is(err, ErrWorkloadEnrollmentRuleHeld) || !errors.Is(err, domain.ErrWorkloadEnrollmentRuleHeld) {
		t.Fatalf("error = %v, want ErrWorkloadEnrollmentRuleHeld", err)
	}
	const want = "another organisation already holds a workload enrolment rule for this issuer, tenant claim and tenant value"
	if err.Error() != want {
		t.Errorf("error = %q, want exactly %q", err.Error(), want)
	}
	failIfRepeated(t, "the error", err.Error(), aX, bX)
}

func workloadTestRuleInput(t *testing.T, name, issuer string) (WorkloadEnrollmentRuleInput, string) {
	t.Helper()
	set, x := workloadTestKeySet(t)
	return WorkloadEnrollmentRuleInput{
		Name: name, Issuer: issuer, TenantClaim: "org_id", TenantValue: "acme",
		KeySet: set, Capabilities: []string{"read:files"},
	}, x
}

// An organisation holds more than one rule an administrator created. Each is
// enabled, has the source admin and belongs to the administrator who asked.
func TestWorkloadEnrollmentRuleService_AnAdministratorCreatesMoreThanOneRule(t *testing.T) {
	ctx := context.Background()
	svc, repo := newWorkloadRuleService()
	org, admin := uuid.New(), uuid.New()
	for _, name := range []string{"ci", " cluster "} {
		in, _ := workloadTestRuleInput(t, name, "https://"+strings.TrimSpace(name)+".example.test")
		rule, err := svc.CreateAdminRule(ctx, org, admin, in)
		if err != nil {
			t.Fatalf("creating %q: %v", name, err)
		}
		if rule.Name != strings.TrimSpace(name) || rule.Source != domain.WorkloadEnrollmentSourceAdmin || !rule.Enabled ||
			rule.OrganizationID != org || rule.OwnerUserID == nil || *rule.OwnerUserID != admin {
			t.Errorf("the rule %q is not an enabled admin rule of the organisation and the administrator", name)
		}
		if named, err := svc.RulesForIssuer(ctx, rule.Issuer); err != nil || len(named) != 1 {
			t.Errorf("%d rules named for the issuer of %q (error %v), want 1", len(named), name, err)
		}
	}
	if rules, err := svc.ListRules(ctx, org); err != nil || len(rules) != 2 {
		t.Errorf("%d rules listed (error %v), want 2", len(rules), err)
	}
	if rules, err := svc.ListRules(ctx, uuid.New()); err != nil || len(rules) != 0 {
		t.Errorf("%d rules listed for another organisation (error %v), want 0", len(rules), err)
	}
	if repo.saves != 2 || repo.creates != 0 || repo.updates != 0 {
		t.Errorf("%d calls of Save, %d of Create and %d of Update outside it; want 2, 0 and 0", repo.saves, repo.creates, repo.updates)
	}
}

// A create replaces no rule: a name in use, the name of the environment's
// rule and a rule refused for what it says store nothing.
func TestWorkloadEnrollmentRuleService_ACreateReplacesNoRule(t *testing.T) {
	ctx := context.Background()
	svc, repo := newWorkloadRuleService()
	org, admin := uuid.New(), uuid.New()
	first, _ := workloadTestRuleInput(t, "ci", "https://ci.example.test")
	if _, err := svc.CreateAdminRule(ctx, org, admin, first); err != nil {
		t.Fatal(err)
	}

	again, x := workloadTestRuleInput(t, "ci", "https://other.example.test")
	_, err := svc.CreateAdminRule(ctx, org, admin, again)
	if !errors.Is(err, domain.ErrWorkloadEnrollmentRuleNameTaken) {
		t.Fatalf("a name in use: error = %v, want ErrWorkloadEnrollmentRuleNameTaken", err)
	}
	failIfRepeated(t, "the error", err.Error(), x)

	for what, edit := range map[string]func(*WorkloadEnrollmentRuleInput){
		"the environment's name": func(in *WorkloadEnrollmentRuleInput) { in.Name = " environment" },
		"a name too long": func(in *WorkloadEnrollmentRuleInput) {
			in.Name = strings.Repeat("n", MaxWorkloadEnrollmentRuleNameLength+1)
		},
		"no name":         func(in *WorkloadEnrollmentRuleInput) { in.Name = "  " },
		"no tenant claim": func(in *WorkloadEnrollmentRuleInput) { in.TenantClaim = "" },
		"an http issuer":  func(in *WorkloadEnrollmentRuleInput) { in.Issuer = "http://ci.example.test" },
		"no key set":      func(in *WorkloadEnrollmentRuleInput) { in.KeySet = nil },
	} {
		in, _ := workloadTestRuleInput(t, "second", "https://second.example.test")
		edit(&in)
		_, err := svc.CreateAdminRule(ctx, org, admin, in)
		var invalid *WorkloadEnrollmentRuleInvalidError
		if !errors.As(err, &invalid) {
			t.Errorf("%s: error = %v, want a *WorkloadEnrollmentRuleInvalidError", what, err)
		}
	}
	if len(repo.rules) != 1 || repo.rules[0].Issuer != "https://ci.example.test" {
		t.Errorf("the stored rule changed: %d rules", len(repo.rules))
	}
}

// A disabled rule of the environment stays disabled when the server starts
// again with the same settings, and a deleted one is written again, enabled.
func TestWorkloadEnrollmentRuleService_DisableAndDeleteOfTheEnvironmentRule(t *testing.T) {
	ctx := context.Background()
	repo := &fakeWorkloadRules{}
	org, admin := uuid.New(), uuid.New()
	svc := NewWorkloadEnrollmentRuleService(repo, oneWorkloadOwner{org: org, admin: admin})
	set, _ := workloadTestKeySet(t)
	cfg := config.WorkloadEnrollConfig{
		Audience: "https://aim.example.test", Issuer: "https://tokens.example.test",
		TenantClaim: "org_id", TenantValue: "acme", JWKS: string(set),
	}
	start := func() *domain.WorkloadEnrollmentRule {
		t.Helper()
		rule, err := svc.SeedFromEnvironment(ctx, cfg, "example.test")
		if err != nil {
			t.Fatalf("a start: %v", err)
		}
		return rule
	}

	first := start()
	if _, err := svc.DisableRule(ctx, uuid.New(), first.ID); !errors.Is(err, domain.ErrWorkloadEnrollmentRuleNotFound) {
		t.Errorf("another organisation's disable: error = %v, want ErrWorkloadEnrollmentRuleNotFound", err)
	}
	if rule, err := svc.DisableRule(ctx, org, first.ID); err != nil || rule.Enabled {
		t.Fatalf("the rule was not disabled: %v", err)
	}
	if again := start(); again.Enabled || again.ID != first.ID {
		t.Errorf("the disabled rule is not the one kept by a later start")
	}

	if _, err := svc.DeleteRule(ctx, uuid.New(), first.ID); !errors.Is(err, domain.ErrWorkloadEnrollmentRuleNotFound) {
		t.Errorf("another organisation's delete: error = %v, want ErrWorkloadEnrollmentRuleNotFound", err)
	}
	if rule, err := svc.DeleteRule(ctx, org, first.ID); err != nil || rule.ID != first.ID {
		t.Fatalf("the rule was not deleted: %v", err)
	}
	if again := start(); !again.Enabled || again.ID == first.ID {
		t.Errorf("a start after the delete did not write a new, enabled rule")
	}
}

// oneWorkloadOwner is a directory with one organisation and its administrator.
type oneWorkloadOwner struct{ org, admin uuid.UUID }

func (o oneWorkloadOwner) FirstAdministrator(context.Context, string) (uuid.UUID, uuid.UUID, error) {
	return o.org, o.admin, nil
}
