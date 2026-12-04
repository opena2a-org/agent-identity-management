package main

import (
	"context"
	"database/sql"
	"log"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// seedWorkloadEnrollmentRule writes the workload enrolment rule the
// WORKLOAD_ENROLL_RULE_* variables describe, to the organization seedAdmin
// uses, owned by its first administrator. With none of the rule's variables
// set it does nothing and logs nothing. A refused rule logs one line with the
// reason and the server starts, as a refused seedAdmin does.
func seedWorkloadEnrollmentRule(db *sql.DB, cfg config.WorkloadEnrollConfig) {
	rules := repository.NewWorkloadEnrollmentRuleRepository(db)
	logWorkloadEnrollmentSeed(application.NewWorkloadEnrollmentRuleService(rules, rules), cfg)
}

// logWorkloadEnrollmentSeed applies the seed through service and writes its
// one log line. The line names the issuer and the tenant claim's name, never
// the key set.
func logWorkloadEnrollmentSeed(service *application.WorkloadEnrollmentRuleService, cfg config.WorkloadEnrollConfig) {
	rule, err := service.SeedFromEnvironment(context.Background(), cfg, adminSeedOrgDomain)
	if err != nil {
		log.Printf("Workload enrolment rule from the environment not applied: %v", err)
		return
	}
	if rule == nil {
		return
	}
	log.Printf("Workload enrolment rule from the environment applied: issuer %s, tenant claim %s", rule.Issuer, rule.TenantClaim)
}
