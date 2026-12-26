// Test fixture for tenantscope-lint: handlers that take an id from the path
// and write by it through their own service, with nothing that holds the row
// to the caller. The lint must flag each of them.
//
//go:build ignore_lint_testdata

package testdata

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type AuditRow struct {
	OrganizationID uuid.UUID
	ResourceID     uuid.UUID
}

type decisionService interface {
	UpdateDecision(ctx context.Context, id uuid.UUID, result string) error
	DeleteDecision(ctx context.Context, id uuid.UUID) error
	UpdateDecisionOf(ctx context.Context, id, orgID uuid.UUID, result string) error
	GetByID(id uuid.UUID) (*Resource, error)
	Log(ctx context.Context, row *AuditRow) error
}

type LintTestWriteViolatingHandler struct {
	service decisionService
}

func (h *LintTestWriteViolatingHandler) getService() decisionService { return h.service }

// ApproveThing writes by the path id and names OrganizationID only to fill the
// audit row afterwards. That mention is not a check.
func (h *LintTestWriteViolatingHandler) ApproveThing(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.SendStatus(fiber.StatusBadRequest)
	}
	if err := h.getService().UpdateDecision(c.Context(), id, "approved"); err != nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	orgID, _ := c.Locals("organization_id").(uuid.UUID)
	_ = h.getService().Log(c.Context(), &AuditRow{OrganizationID: orgID, ResourceID: id})
	return c.SendStatus(fiber.StatusOK)
}

// DeleteThing reads the id through the package's own parameter reader and
// deletes by it.
func (h *LintTestWriteViolatingHandler) DeleteThing(c fiber.Ctx) error {
	id, ok := parseThingIDParam(c)
	if !ok {
		return nil
	}
	if err := h.service.DeleteDecision(c.Context(), id); err != nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// ApproveWithTheRowsOwnOrganization loads the row and hands the row's own
// organization to the write. Nothing is held to the caller.
func (h *LintTestWriteViolatingHandler) ApproveWithTheRowsOwnOrganization(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.SendStatus(fiber.StatusBadRequest)
	}
	row, err := h.service.GetByID(id)
	if err != nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	return h.service.UpdateDecisionOf(c.Context(), id, row.OrganizationID, "approved")
}

// parseThingIDParam reads the id for a handler. It is a plain function, so the
// handler that calls it has no c.Params in its own body.
func parseThingIDParam(c fiber.Ctx) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		_ = c.SendStatus(fiber.StatusBadRequest)
		return uuid.Nil, false
	}
	return id, true
}
