//go:build integration

package repository_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// WorkloadEnrollmentRuleRepository.Save and the service's SaveRule against
// PostgreSQL. The package is repository_test because the service imports the
// repository.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration -race \
//	  -run WorkloadEnrollment ./internal/infrastructure/repository/

func workloadSaveTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping workload enrolment rule save integration test")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("opening the test database failed (%T)", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("the test database does not answer (%T)", err)
	}
	return db
}

func workloadSaveSeedOrg(t *testing.T, db *sql.DB) uuid.UUID {
	t.Helper()
	orgID := uuid.New()
	suffix := orgID.String()[:8]
	if _, err := db.Exec(`INSERT INTO organizations (id, name, domain) VALUES ($1, $2, $3)`,
		orgID, "workload-save-"+suffix, "workload-save-"+suffix+".example.invalid"); err != nil {
		t.Fatalf("seeding an organization: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM organizations WHERE id = $1`, orgID) })
	return orgID
}

// workloadSaveKeyX is the x member of the made-up key set the rules hold.
const workloadSaveKeyX = "bWFkZS11cC1rZXktZm9yLXRoZS1zYXZlLXRlc3Q"

func workloadSaveRule(org uuid.UUID, name, issuer, tenantValue string) *domain.WorkloadEnrollmentRule {
	return &domain.WorkloadEnrollmentRule{
		OrganizationID: org, Name: name, Issuer: issuer, TenantClaim: "org_id", TenantValue: tenantValue,
		KeySet:       json.RawMessage(`{"keys":[{"kty":"OKP","crv":"Ed25519","x":"` + workloadSaveKeyX + `"}]}`),
		Capabilities: []string{"agents:register"},
		Source:       domain.WorkloadEnrollmentSourceAdmin, Enabled: true,
	}
}

func workloadSaveIssuer() string {
	return "https://tokens-" + uuid.NewString()[:8] + ".example.test"
}

func workloadSaveRowsHolding(t *testing.T, db *sql.DB, issuer, tenantValue string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM workload_enrollment_rules
		WHERE issuer = $1 AND tenant_claim = 'org_id' AND tenant_value = $2`, issuer, tenantValue).Scan(&n); err != nil {
		t.Fatalf("counting the rules: %v", err)
	}
	return n
}

// failIfKeyMember fails, printing lengths only, when err repeats the x member
// of the key set.
func failIfKeyMember(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), workloadSaveKeyX) {
		t.Errorf("%s repeats a member of the key set (the error is %d bytes, the member %d)", what, len(err.Error()), len(workloadSaveKeyX))
	}
}

func newWorkloadSaveService(db *sql.DB) *application.WorkloadEnrollmentRuleService {
	rules := repository.NewWorkloadEnrollmentRuleRepository(db)
	return application.NewWorkloadEnrollmentRuleService(rules, rules)
}

// The question and the write are one step. A transaction opened by hand holds
// the lock of the three values and organisation A's rule, not committed. The
// save of organisation B with the same three values waits for it, and after
// the commit it is refused and one row holds the three values.
func TestWorkloadEnrollmentRuleSaveWaitsForTheHolderOfTheSameThreeValues(t *testing.T) {
	db := workloadSaveTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	svc := newWorkloadSaveService(db)
	orgA, orgB := workloadSaveSeedOrg(t, db), workloadSaveSeedOrg(t, db)
	issuer := workloadSaveIssuer()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`,
		repository.WorkloadEnrollmentRuleLockKey(issuer, "org_id", "acme")); err != nil {
		t.Fatalf("taking the lock: %v", err)
	}
	a := workloadSaveRule(orgA, "platform", issuer, "acme")
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO workload_enrollment_rules (id, organization_id, name, issuer, tenant_claim, tenant_value, key_set, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		uuid.New(), a.OrganizationID, a.Name, a.Issuer, a.TenantClaim, a.TenantValue, []byte(a.KeySet), a.Source); err != nil {
		t.Fatalf("inserting organisation A's rule failed (%T)", err)
	}

	returned := make(chan error, 1)
	go func() { returned <- svc.SaveRule(ctx, workloadSaveRule(orgB, "platform", issuer, "acme")) }()

	select {
	case err := <-returned:
		failIfKeyMember(t, "the error of organisation B's save", err)
		t.Fatalf("organisation B's save returned before organisation A's transaction ended (refused as held: %t, no error: %t)",
			errors.Is(err, application.ErrWorkloadEnrollmentRuleHeld), err == nil)
	case <-time.After(300 * time.Millisecond):
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	select {
	case err := <-returned:
		failIfKeyMember(t, "the error of organisation B's save", err)
		if !errors.Is(err, application.ErrWorkloadEnrollmentRuleHeld) {
			t.Errorf("organisation B's save: refused as held: false, no error: %t; want ErrWorkloadEnrollmentRuleHeld", err == nil)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("organisation B's save did not return within 10 s of the commit")
	}
	if n := workloadSaveRowsHolding(t, db, issuer, "acme"); n != 1 {
		t.Errorf("%d rows hold the three values, want 1", n)
	}
}

// Two organisations save the same three values at the same moment, 20 times
// with a tenant value of each round. Every round ends with one row and one
// save refused.
func TestWorkloadEnrollmentRuleSaveOfTwoOrganisationsAtOnceStoresOneRow(t *testing.T) {
	db := workloadSaveTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	svc := newWorkloadSaveService(db)
	orgs := [2]uuid.UUID{workloadSaveSeedOrg(t, db), workloadSaveSeedOrg(t, db)}
	issuer := workloadSaveIssuer()

	for round := 0; round < 20; round++ {
		tenantValue := "tenant-" + uuid.NewString()[:8]
		name := "round-" + tenantValue
		var errs [2]error
		release := make(chan struct{})
		var done sync.WaitGroup
		for i := range orgs {
			done.Add(1)
			go func(i int) {
				defer done.Done()
				<-release
				errs[i] = svc.SaveRule(ctx, workloadSaveRule(orgs[i], name, issuer, tenantValue))
			}(i)
		}
		close(release)
		done.Wait()

		stored, refused := 0, 0
		for i, err := range errs {
			failIfKeyMember(t, "the error of a save", err)
			switch {
			case err == nil:
				stored++
			case errors.Is(err, application.ErrWorkloadEnrollmentRuleHeld):
				refused++
			default:
				t.Errorf("round %d, save %d: an error that is not the refusal (%d bytes)", round, i, len(err.Error()))
			}
		}
		if stored != 1 || refused != 1 {
			t.Errorf("round %d: %d saves stored and %d refused, want 1 and 1", round, stored, refused)
		}
		if n := workloadSaveRowsHolding(t, db, issuer, tenantValue); n != 1 {
			t.Errorf("round %d: %d rows hold the three values, want 1", round, n)
		}
	}
}

// One organisation saves its rule of one name twice at the same moment, 20
// times with a name of each round. Both saves succeed and one row is stored.
func TestWorkloadEnrollmentRuleSaveOfOneRuleTwiceAtOnceStoresOneRow(t *testing.T) {
	db := workloadSaveTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	svc := newWorkloadSaveService(db)
	org := workloadSaveSeedOrg(t, db)
	issuer := workloadSaveIssuer()

	for round := 0; round < 20; round++ {
		tenantValue := "tenant-" + uuid.NewString()[:8]
		name := "round-" + tenantValue
		var errs [2]error
		release := make(chan struct{})
		var done sync.WaitGroup
		for i := range errs {
			done.Add(1)
			go func(i int) {
				defer done.Done()
				<-release
				errs[i] = svc.SaveRule(ctx, workloadSaveRule(org, name, issuer, tenantValue))
			}(i)
		}
		close(release)
		done.Wait()

		for i, err := range errs {
			failIfKeyMember(t, "the error of a save", err)
			if err != nil {
				t.Errorf("round %d, save %d: an error (%d bytes, refused as held: %t)", round, i, len(err.Error()), errors.Is(err, application.ErrWorkloadEnrollmentRuleHeld))
			}
		}
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM workload_enrollment_rules WHERE organization_id = $1 AND name = $2`, org, name).Scan(&n); err != nil {
			t.Fatalf("counting the rules: %v", err)
		}
		if n != 1 {
			t.Errorf("round %d: %d rows of the organisation's rule of that name, want 1", round, n)
		}
	}
}

// Save through the repository: a new rule, the same name again, another
// source, another organisation, and two saves the database refuses. No error
// repeats a member of the key set.
func TestWorkloadEnrollmentRuleSaveStepsAndErrorsHoldNoKeyMember(t *testing.T) {
	db := workloadSaveTestDB(t)
	ctx := context.Background()
	repo := repository.NewWorkloadEnrollmentRuleRepository(db)
	orgA, orgB := workloadSaveSeedOrg(t, db), workloadSaveSeedOrg(t, db)
	issuer := workloadSaveIssuer()
	created := time.Now().UTC().Truncate(time.Microsecond)

	rule := workloadSaveRule(orgA, "platform", issuer, "acme")
	if err := repo.Save(ctx, rule, created); err != nil {
		failIfKeyMember(t, "the error of the first save", err)
		t.Fatalf("the first save failed (%d bytes)", len(err.Error()))
	}
	if rule.ID == uuid.Nil || !rule.CreatedAt.Equal(created) || !rule.UpdatedAt.Equal(created) {
		t.Errorf("a new rule did not get an ID and the time of the save")
	}

	next := workloadSaveRule(orgA, "platform", issuer, "acme-2")
	if err := repo.Save(ctx, next, created.Add(time.Second)); err != nil {
		failIfKeyMember(t, "the error of the second save", err)
		t.Fatalf("the second save failed (%d bytes)", len(err.Error()))
	}
	got, err := repo.GetByOrganizationAndName(ctx, orgA, "platform")
	if err != nil {
		t.Fatalf("reading the rule back failed (%d bytes)", len(err.Error()))
	}
	if got.ID != rule.ID || got.TenantValue != "acme-2" || !got.CreatedAt.Equal(created) || !got.UpdatedAt.Equal(created.Add(time.Second)) {
		t.Errorf("the rule was not replaced in place with its ID and creation time kept")
	}

	otherSource := workloadSaveRule(orgA, "platform", issuer, "acme-3")
	otherSource.Source = domain.WorkloadEnrollmentSourceEnvironment
	err = repo.Save(ctx, otherSource, created.Add(2*time.Second))
	var sourceErr *domain.WorkloadEnrollmentRuleSourceError
	if !errors.As(err, &sourceErr) {
		t.Errorf("a rule of another source: no *domain.WorkloadEnrollmentRuleSourceError (no error: %t)", err == nil)
	}
	failIfKeyMember(t, "the error for another source", err)

	err = repo.Save(ctx, workloadSaveRule(orgB, "platform", issuer, "acme-2"), created)
	if !errors.Is(err, domain.ErrWorkloadEnrollmentRuleHeld) {
		t.Errorf("another organisation: no ErrWorkloadEnrollmentRuleHeld (no error: %t)", err == nil)
	}
	failIfKeyMember(t, "the error for another organisation", err)

	// The database refuses a rule of an organisation that does not exist, and
	// a key set that is not JSON.
	err = repo.Save(ctx, workloadSaveRule(uuid.New(), "platform", issuer, "nobody"), created)
	if err == nil {
		t.Errorf("a rule of an organisation that does not exist was stored")
	}
	failIfKeyMember(t, "the error for an unknown organisation", err)

	notJSON := workloadSaveRule(orgB, "not-json", issuer, "globex")
	notJSON.KeySet = json.RawMessage(`{"keys":[` + workloadSaveKeyX)
	err = repo.Save(ctx, notJSON, created)
	if err == nil {
		t.Errorf("a key set that is not JSON was stored")
	}
	failIfKeyMember(t, "the error for a key set that is not JSON", err)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	err = repo.Save(cancelled, workloadSaveRule(orgB, "cancelled", issuer, "initech"), created)
	if err == nil {
		t.Errorf("a save with a cancelled context was stored")
	}
	failIfKeyMember(t, "the error of a cancelled save", err)

	if n := workloadSaveRowsHolding(t, db, issuer, "acme-2"); n != 1 {
		t.Errorf("%d rows hold the stored three values, want 1", n)
	}
	var total int
	if err := db.QueryRow(`SELECT count(*) FROM workload_enrollment_rules WHERE issuer = $1`, issuer).Scan(&total); err != nil {
		t.Fatalf("counting the rules: %v", err)
	}
	if total != 1 {
		t.Errorf("%d rules of the issuer stored, want 1", total)
	}
}

// A rule that carries a new ID is created and replaces none: of two creates of
// one name at the same moment, with different issuers so that neither waits
// for the other's lock, one is stored and one is refused for its name.
func TestWorkloadEnrollmentRuleSaveOfTwoNewRulesOfOneNameStoresOne(t *testing.T) {
	db := workloadSaveTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	svc := newWorkloadSaveService(db)
	org := workloadSaveSeedOrg(t, db)

	for round := 0; round < 20; round++ {
		name := "round-" + uuid.NewString()[:8]
		var errs [2]error
		var rules [2]*domain.WorkloadEnrollmentRule
		release := make(chan struct{})
		var done sync.WaitGroup
		for i := range errs {
			rules[i] = workloadSaveRule(org, name, workloadSaveIssuer(), "acme")
			rules[i].ID = uuid.New()
			done.Add(1)
			go func(i int) {
				defer done.Done()
				<-release
				errs[i] = svc.SaveRule(ctx, rules[i])
			}(i)
		}
		close(release)
		done.Wait()

		stored, refused := -1, 0
		for i, err := range errs {
			failIfKeyMember(t, "the error of a save", err)
			switch {
			case err == nil:
				stored = i
			case errors.Is(err, domain.ErrWorkloadEnrollmentRuleNameTaken):
				refused++
			default:
				t.Errorf("round %d, save %d: %v", round, i, err)
			}
		}
		if stored < 0 || refused != 1 {
			t.Fatalf("round %d: %d saves refused for the name, want 1 of 2", round, refused)
		}
		got, err := repository.NewWorkloadEnrollmentRuleRepository(db).GetByOrganizationAndName(ctx, org, name)
		if err != nil {
			t.Fatalf("reading the rule: %v", err)
		}
		if got.ID != rules[stored].ID || got.Issuer != rules[stored].Issuer {
			t.Errorf("round %d: the stored rule is not the one whose save succeeded", round)
		}
	}
}
