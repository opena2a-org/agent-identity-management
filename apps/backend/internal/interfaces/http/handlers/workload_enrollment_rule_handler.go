package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// workloadEnrollmentRuleService is what the handler asks of
// application.WorkloadEnrollmentRuleService.
type workloadEnrollmentRuleService interface {
	ListRules(ctx context.Context, organizationID uuid.UUID) ([]*domain.WorkloadEnrollmentRule, error)
	GetRule(ctx context.Context, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error)
	CreateAdminRule(ctx context.Context, organizationID, administratorID uuid.UUID, in application.WorkloadEnrollmentRuleInput) (*domain.WorkloadEnrollmentRule, error)
	DisableRule(ctx context.Context, organizationID, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error)
	DeleteRule(ctx context.Context, organizationID, id uuid.UUID) (*domain.WorkloadEnrollmentRule, error)
}

// WorkloadEnrollmentRuleHandler serves the workload enrolment rules of the
// caller's organization. A rule decides which outside issuer's tokens can
// enrol an agent, so every route stands behind the admin role.
//
//	GET    /api/v1/admin/workload-enrollment-rules              lists them
//	POST   /api/v1/admin/workload-enrollment-rules              creates one
//	POST   /api/v1/admin/workload-enrollment-rules/:id/disable  disables one
//	DELETE /api/v1/admin/workload-enrollment-rules/:id          deletes one
type WorkloadEnrollmentRuleHandler struct {
	rules workloadEnrollmentRuleService
	audit AuditServicer
}

// NewWorkloadEnrollmentRuleHandler creates the handler.
func NewWorkloadEnrollmentRuleHandler(rules *application.WorkloadEnrollmentRuleService, audit AuditServicer) *WorkloadEnrollmentRuleHandler {
	return &WorkloadEnrollmentRuleHandler{rules: rules, audit: audit}
}

// workloadEnrollmentRuleBody is the body of a create.
type workloadEnrollmentRuleBody struct {
	Name         string            `json:"name"`
	Issuer       string            `json:"issuer"`
	TenantClaim  string            `json:"tenantClaim"`
	TenantValue  string            `json:"tenantValue"`
	ClaimMatches map[string]string `json:"claimMatches"`
	KeySet       json.RawMessage   `json:"keySet"`
	Capabilities []string          `json:"capabilities"`
}

// workloadEnrollmentRuleAnswer is one rule of an answer. It names the keys of
// the key set by their ids and does not repeat the set. HasOwner is false once
// the owner's account is deleted; such a rule admits nobody.
type workloadEnrollmentRuleAnswer struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Issuer       string            `json:"issuer"`
	TenantClaim  string            `json:"tenantClaim"`
	TenantValue  string            `json:"tenantValue"`
	ClaimMatches map[string]string `json:"claimMatches"`
	KeyIDs       []string          `json:"keyIds"`
	Capabilities []string          `json:"capabilities"`
	Source       string            `json:"source"`
	Enabled      bool              `json:"enabled"`
	HasOwner     bool              `json:"hasOwner"`
	CreatedAt    time.Time         `json:"createdAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
}

func answerWorkloadEnrollmentRule(rule *domain.WorkloadEnrollmentRule) workloadEnrollmentRuleAnswer {
	answer := workloadEnrollmentRuleAnswer{
		ID:           rule.ID.String(),
		Name:         rule.Name,
		Issuer:       rule.Issuer,
		TenantClaim:  rule.TenantClaim,
		TenantValue:  rule.TenantValue,
		ClaimMatches: rule.ClaimMatches,
		KeyIDs:       workloadEnrollmentRuleKeyIDs(rule.KeySet),
		Capabilities: rule.Capabilities,
		Source:       rule.Source,
		Enabled:      rule.Enabled,
		HasOwner:     rule.OwnerUserID != nil,
		CreatedAt:    rule.CreatedAt.UTC(),
		UpdatedAt:    rule.UpdatedAt.UTC(),
	}
	if answer.ClaimMatches == nil {
		answer.ClaimMatches = map[string]string{}
	}
	if answer.Capabilities == nil {
		answer.Capabilities = make([]string, 0)
	}
	return answer
}

// workloadEnrollmentRuleKeyIDs returns the kid of each key of a stored key
// set that has one, in the order of the set.
func workloadEnrollmentRuleKeyIDs(keySet json.RawMessage) []string {
	ids := make([]string, 0)
	var set struct {
		Keys []map[string]json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(keySet, &set); err != nil {
		return ids
	}
	for _, key := range set.Keys {
		var id string
		if err := json.Unmarshal(key["kid"], &id); err == nil && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// ListRules answers every rule of the caller's organization, of either
// source, enabled or not, the oldest first.
func (h *WorkloadEnrollmentRuleHandler) ListRules(c fiber.Ctx) error {
	organizationID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	rules, err := h.rules.ListRules(c.Context(), organizationID)
	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
	answers := make([]workloadEnrollmentRuleAnswer, 0, len(rules))
	for _, rule := range rules {
		answers = append(answers, answerWorkloadEnrollmentRule(rule))
	}
	return c.JSON(fiber.Map{"rules": answers, "total": len(answers)})
}

// CreateRule stores a new rule of the caller's organization, owned by the
// caller, and answers it with 201. It replaces no rule. A field the body may
// not carry is refused by name: dropped, a misspelt claimMatches would leave a
// rule that accepts more tokens than its administrator asked for.
func (h *WorkloadEnrollmentRuleHandler) CreateRule(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	var body workloadEnrollmentRuleBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason})
	}
	rule, err := h.rules.CreateAdminRule(c.Context(), organizationID, userID, application.WorkloadEnrollmentRuleInput{
		Name:         body.Name,
		Issuer:       body.Issuer,
		TenantClaim:  body.TenantClaim,
		TenantValue:  body.TenantValue,
		ClaimMatches: body.ClaimMatches,
		KeySet:       body.KeySet,
		Capabilities: body.Capabilities,
	})
	if err != nil {
		return respondWorkloadEnrollmentRuleError(c, err)
	}
	h.logRule(c, organizationID, userID, domain.AuditActionCreate, rule)
	return c.Status(fiber.StatusCreated).JSON(answerWorkloadEnrollmentRule(rule))
}

// DisableRule makes a rule of the caller's organization admit nobody, and
// answers the rule. The agents it enrolled stay as they are.
func (h *WorkloadEnrollmentRuleHandler) DisableRule(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": invalidWorkloadEnrollmentRuleID})
	}
	owned := LoadOwned(c, h.ruleLoader(c), id, organizationID, workloadEnrollmentRuleOrgID)
	if owned == nil {
		return nil
	}
	rule, err := h.rules.DisableRule(c.Context(), organizationID, owned.ID)
	if err != nil {
		return respondWorkloadEnrollmentRuleError(c, err)
	}
	h.logRule(c, organizationID, userID, domain.AuditActionUpdate, rule)
	return c.JSON(answerWorkloadEnrollmentRule(rule))
}

// DeleteRule removes a rule of the caller's organization and answers 204. The
// agents it enrolled stay as they are.
func (h *WorkloadEnrollmentRuleHandler) DeleteRule(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": invalidWorkloadEnrollmentRuleID})
	}
	owned := LoadOwned(c, h.ruleLoader(c), id, organizationID, workloadEnrollmentRuleOrgID)
	if owned == nil {
		return nil
	}
	rule, err := h.rules.DeleteRule(c.Context(), organizationID, owned.ID)
	if err != nil {
		return respondWorkloadEnrollmentRuleError(c, err)
	}
	h.logRule(c, organizationID, userID, domain.AuditActionDelete, rule)
	return c.SendStatus(fiber.StatusNoContent)
}

// invalidWorkloadEnrollmentRuleID is the answer to an id that is not a UUID.
const invalidWorkloadEnrollmentRuleID = "invalid workload enrolment rule id"

// ruleLoader reads a rule by its id for LoadOwned.
func (h *WorkloadEnrollmentRuleHandler) ruleLoader(c fiber.Ctx) func(uuid.UUID) (*domain.WorkloadEnrollmentRule, error) {
	return func(id uuid.UUID) (*domain.WorkloadEnrollmentRule, error) { return h.rules.GetRule(c.Context(), id) }
}

// workloadEnrollmentRuleOrgID extracts OrganizationID from a
// *domain.WorkloadEnrollmentRule for LoadOwned.
func workloadEnrollmentRuleOrgID(rule *domain.WorkloadEnrollmentRule) uuid.UUID {
	return rule.OrganizationID
}

// respondWorkloadEnrollmentRuleError answers a service error: a rule refused
// for what it says is 400 with the reason, one that collides with a stored
// rule is 409, a rule that is gone is 404, and anything else is
// respondServerError.
func respondWorkloadEnrollmentRuleError(c fiber.Ctx, err error) error {
	var invalid *application.WorkloadEnrollmentRuleInvalidError
	var otherSource *domain.WorkloadEnrollmentRuleSourceError
	switch {
	case errors.As(err, &invalid):
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": invalid.Reason})
	case errors.Is(err, domain.ErrWorkloadEnrollmentRuleHeld):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error": "another organization already holds a workload enrolment rule for this issuer, tenant claim and tenant value",
		})
	case errors.Is(err, domain.ErrWorkloadEnrollmentRuleNameTaken), errors.As(err, &otherSource):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "name is used by another workload enrolment rule of the organization"})
	case errors.Is(err, domain.ErrWorkloadEnrollmentRuleNotFound):
		respondResourceNotFound(c)
		return nil
	default:
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
}

// logRule writes the audit row of a change: the acting administrator is the
// row's user and the rule its resource, and the metadata names the rule and
// its issuer. It holds no key. A row that is not written is logged.
func (h *WorkloadEnrollmentRuleHandler) logRule(c fiber.Ctx, organizationID, userID uuid.UUID, action domain.AuditAction, rule *domain.WorkloadEnrollmentRule) {
	if err := h.audit.LogAction(c.Context(), organizationID, userID, action, "workload_enrollment_rule", rule.ID,
		recordedClientIP(c), c.Get(fiber.HeaderUserAgent), map[string]interface{}{
			"ruleName":     rule.Name,
			"issuer":       rule.Issuer,
			"tenantClaim":  rule.TenantClaim,
			"tenantValue":  rule.TenantValue,
			"capabilities": rule.Capabilities,
			"source":       rule.Source,
			"enabled":      rule.Enabled,
		}); err != nil {
		logAuditFailure(c, err)
	}
}
