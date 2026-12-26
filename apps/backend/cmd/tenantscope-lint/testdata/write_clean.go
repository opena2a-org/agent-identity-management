// Test fixture for tenantscope-lint: handlers that take an id from the path
// and write by it, each held to the caller in one of the ways the lint
// accepts. The lint must flag none of them.
//
//go:build ignore_lint_testdata

package testdata

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type scopedService interface {
	GetByID(id uuid.UUID) (*Resource, error)
	UpdateThing(ctx context.Context, id uuid.UUID, result string) error
	DecideThing(ctx context.Context, id, orgID uuid.UUID, result string) error
	Log(ctx context.Context, row *AuditRow) error
}

type LintTestWriteCleanHandler struct {
	service scopedService
}

// ApproveLoaded loads the row with LoadOwned before it writes.
func (h *LintTestWriteCleanHandler) ApproveLoaded(c fiber.Ctx) error {
	id, ok := parseThingIDParam(c)
	if !ok {
		return nil
	}
	callerOrgID, _ := c.Locals("organization_id").(uuid.UUID)
	if _, err := LoadOwned(c, h.service.GetByID, id, callerOrgID, func(r *Resource) uuid.UUID {
		return r.OrganizationID
	}); err != nil {
		return err
	}
	return h.service.UpdateThing(c.Context(), id, "approved")
}

// ApproveCompared loads the row and compares its organization itself.
func (h *LintTestWriteCleanHandler) ApproveCompared(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.SendStatus(fiber.StatusBadRequest)
	}
	orgID, _ := c.Locals("organization_id").(uuid.UUID)
	row, err := h.service.GetByID(id)
	if err != nil || row.OrganizationID != orgID {
		return c.SendStatus(fiber.StatusNotFound)
	}
	return h.service.UpdateThing(c.Context(), id, "approved")
}

// ApproveScopedByTheWrite hands the caller's organization to the write.
func (h *LintTestWriteCleanHandler) ApproveScopedByTheWrite(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.SendStatus(fiber.StatusBadRequest)
	}
	orgID, _ := c.Locals("organization_id").(uuid.UUID)
	if err := h.service.DecideThing(c.Context(), id, orgID, "approved"); err != nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	_ = h.service.Log(c.Context(), &AuditRow{OrganizationID: orgID, ResourceID: id})
	return c.SendStatus(fiber.StatusOK)
}
