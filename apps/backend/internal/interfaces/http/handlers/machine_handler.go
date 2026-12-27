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

// machineService is what the handler asks of application.MachineService.
type machineService interface {
	MintEnrollmentToken(ctx context.Context, organizationID uuid.UUID, maxUses int, lifetime time.Duration) (*domain.MachineEnrollmentToken, string, error)
	Enroll(ctx context.Context, req application.MachineEnrollRequest) (*domain.Machine, error)
	ReadScanPolicy(ctx context.Context, req application.MachinePolicyRequest) (*application.ScanPolicyDocument, error)
	ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*domain.Machine, error)
	GetMachine(ctx context.Context, id uuid.UUID) (*domain.Machine, error)
	SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state string) (*domain.Machine, error)
	GetScanPolicy(ctx context.Context, organizationID uuid.UUID) (*application.ScanPolicyDocument, error)
	PutScanPolicy(ctx context.Context, organizationID uuid.UUID, in application.ScanPolicyInput) (*application.ScanPolicyDocument, error)
}

// MachineHandler serves the enrolled machines of an organization and its scan
// policy.
//
// A machine calls two routes, with no sign-in; its evidence is the enrolment
// token and then its own key:
//
//	POST   /api/v1/machines/enroll                     enrols by an enrolment token
//	POST   /api/v1/machines/scan-policy                reads its organization's scan policy
//
// An administrator calls the rest, each for the caller's own organization:
//
//	POST   /api/v1/admin/machine-enrollment-tokens     mints an enrolment token
//	GET    /api/v1/admin/machines                      lists the machines
//	POST   /api/v1/admin/machines/:id/suspend          suspends one
//	POST   /api/v1/admin/machines/:id/resume           makes a suspended one active
//	DELETE /api/v1/admin/machines/:id                  removes one
//	GET    /api/v1/admin/scan-policy                   reads the policy
//	PUT    /api/v1/admin/scan-policy                   replaces the policy
type MachineHandler struct {
	machines machineService
	audit    AuditServicer
}

// NewMachineHandler creates the handler.
func NewMachineHandler(machines *application.MachineService, audit AuditServicer) *MachineHandler {
	return &MachineHandler{machines: machines, audit: audit}
}

// machineRefused is the error text of every refusal; the reason and the
// message beside it say which.
const machineRefused = "machine request refused"

// respondMachineError answers a service error. A refusal is 400 when it is
// about what the request says and 403 otherwise, with its reason code and a
// message a tool can print; a machine that is gone is the uniform 404; and
// anything else is respondServerError.
func respondMachineError(c fiber.Ctx, err error) error {
	var refusal *application.MachineRefusal
	switch {
	case errors.As(err, &refusal):
		status := fiber.StatusForbidden
		if refusal.Invalid() {
			status = fiber.StatusBadRequest
		} else if refusal.Reason == application.MachineReasonInvalidState {
			status = fiber.StatusConflict
		}
		return c.Status(status).JSON(fiber.Map{"error": machineRefused, "reason": refusal.Reason, "message": refusal.Message})
	case errors.Is(err, domain.ErrMachineNotFound):
		respondResourceNotFound(c)
		return nil
	default:
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
}

// machineAnswer is a machine in an answer: every field of the record.
type machineAnswer struct {
	ID             string               `json:"id"`
	OrganizationID string               `json:"organizationId"`
	PublicKey      string               `json:"publicKey"`
	Name           string               `json:"name"`
	Tools          []domain.MachineTool `json:"tools"`
	FirstSeenAt    time.Time            `json:"firstSeenAt"`
	LastSeenAt     time.Time            `json:"lastSeenAt"`
	State          string               `json:"state"`
}

func answerMachine(machine *domain.Machine) machineAnswer {
	answer := machineAnswer{
		ID:             machine.ID.String(),
		OrganizationID: machine.OrganizationID.String(),
		PublicKey:      machine.PublicKey,
		Name:           machine.Name,
		Tools:          machine.Tools,
		FirstSeenAt:    machine.FirstSeenAt.UTC(),
		LastSeenAt:     machine.LastSeenAt.UTC(),
		State:          machine.State,
	}
	if answer.Tools == nil {
		answer.Tools = make([]domain.MachineTool, 0)
	}
	return answer
}

// machineEnrollBody is the body of an enrolment.
type machineEnrollBody struct {
	Token     string               `json:"token"`
	PublicKey string               `json:"publicKey"`
	Proof     string               `json:"proof"`
	Name      string               `json:"name"`
	Tools     []domain.MachineTool `json:"tools"`
}

// Enroll admits a machine by an organization's enrolment token and answers
// its record with 201. The route takes no sign-in: the token and the proof of
// the key are the evidence. The answer is never stored by a cache.
func (h *MachineHandler) Enroll(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	var body machineEnrollBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason})
	}
	machine, err := h.machines.Enroll(c.Context(), application.MachineEnrollRequest{
		Token:     body.Token,
		PublicKey: body.PublicKey,
		Proof:     body.Proof,
		Name:      body.Name,
		Tools:     body.Tools,
	})
	if err != nil {
		return respondMachineError(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(answerMachine(machine))
}

// machinePolicyBody is the body of a machine's policy read.
type machinePolicyBody struct {
	OrganizationID string `json:"organizationId"`
	MachineID      string `json:"machineId"`
	Timestamp      string `json:"timestamp"`
	Signature      string `json:"signature"`
}

// ReadScanPolicy answers the scan policy of the machine's own organization
// to a machine that proves its key. The route takes no sign-in. The ids come
// in the body and not in the path; the service refuses a machine that names
// an organization other than its own.
func (h *MachineHandler) ReadScanPolicy(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	var body machinePolicyBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason})
	}
	organizationID, err := uuid.Parse(body.OrganizationID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "organizationId is not a UUID"})
	}
	machineID, err := uuid.Parse(body.MachineID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "machineId is not a UUID"})
	}
	policy, err := h.machines.ReadScanPolicy(c.Context(), application.MachinePolicyRequest{
		OrganizationID: organizationID,
		MachineID:      machineID,
		Timestamp:      body.Timestamp,
		Signature:      body.Signature,
	})
	if err != nil {
		return respondMachineError(c, err)
	}
	return c.JSON(policy)
}

// machineEnrollmentTokenBody is the body of a mint.
type machineEnrollmentTokenBody struct {
	MaxUses          int   `json:"maxUses"`
	ExpiresInSeconds int64 `json:"expiresInSeconds"`
}

// MintEnrollmentToken mints an enrolment token for the caller's organization
// and answers it with 201. The token text is in this answer and nowhere else.
func (h *MachineHandler) MintEnrollmentToken(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	var body machineEnrollmentTokenBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason})
	}
	lifetime := application.MachineEnrollmentTokenMaxLifetime + time.Second
	if body.ExpiresInSeconds <= int64(application.MachineEnrollmentTokenMaxLifetime/time.Second) {
		lifetime = time.Duration(body.ExpiresInSeconds) * time.Second
	}
	token, text, err := h.machines.MintEnrollmentToken(c.Context(), organizationID, body.MaxUses, lifetime)
	if err != nil {
		return respondMachineError(c, err)
	}
	h.log(c, organizationID, userID, domain.AuditActionCreate, "machine_enrollment_token", token.ID, map[string]interface{}{
		"maxUses":   token.MaxUses,
		"expiresAt": token.ExpiresAt.UTC().Format(time.RFC3339),
	})
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"id":             token.ID.String(),
		"organizationId": token.OrganizationID.String(),
		"token":          text,
		"maxUses":        token.MaxUses,
		"expiresAt":      token.ExpiresAt.UTC(),
	})
}

// ListMachines answers the machines of the caller's organization, the oldest
// first, in any state.
func (h *MachineHandler) ListMachines(c fiber.Ctx) error {
	organizationID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	machines, err := h.machines.ListMachines(c.Context(), organizationID)
	if err != nil {
		return respondMachineError(c, err)
	}
	answers := make([]machineAnswer, 0, len(machines))
	for _, machine := range machines {
		answers = append(answers, answerMachine(machine))
	}
	return c.JSON(fiber.Map{"machines": answers, "total": len(answers)})
}

// SuspendMachine makes a machine of the caller's organization suspended: its
// next policy read is refused until it is resumed.
func (h *MachineHandler) SuspendMachine(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": invalidMachineID})
	}
	owned := LoadOwned(c, h.machineLoader(c), id, organizationID, machineOrgID)
	if owned == nil {
		return nil
	}
	return h.setState(c, organizationID, userID, owned, domain.MachineStateSuspended, domain.AuditActionUpdate)
}

// ResumeMachine makes a suspended machine of the caller's organization
// active again.
func (h *MachineHandler) ResumeMachine(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": invalidMachineID})
	}
	owned := LoadOwned(c, h.machineLoader(c), id, organizationID, machineOrgID)
	if owned == nil {
		return nil
	}
	return h.setState(c, organizationID, userID, owned, domain.MachineStateActive, domain.AuditActionUpdate)
}

// RemoveMachine makes a machine of the caller's organization removed. The
// row stays, so that the same key is refused with the reason and cannot
// enrol again.
func (h *MachineHandler) RemoveMachine(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": invalidMachineID})
	}
	owned := LoadOwned(c, h.machineLoader(c), id, organizationID, machineOrgID)
	if owned == nil {
		return nil
	}
	return h.setState(c, organizationID, userID, owned, domain.MachineStateRemoved, domain.AuditActionDelete)
}

// invalidMachineID is the answer to an id that is not a UUID.
const invalidMachineID = "invalid machine id"

// setState sets the state of a machine LoadOwned found in the caller's
// organization, writes the audit row of the change and answers the machine.
func (h *MachineHandler) setState(c fiber.Ctx, organizationID, userID uuid.UUID, owned *domain.Machine, state string, action domain.AuditAction) error {
	machine, err := h.machines.SetMachineState(c.Context(), organizationID, owned.ID, state)
	if err != nil {
		return respondMachineError(c, err)
	}
	h.log(c, organizationID, userID, action, "machine", machine.ID, map[string]interface{}{
		"machineName": machine.Name,
		"state":       machine.State,
	})
	return c.JSON(answerMachine(machine))
}

// machineLoader reads a machine by its id for LoadOwned.
func (h *MachineHandler) machineLoader(c fiber.Ctx) func(uuid.UUID) (*domain.Machine, error) {
	return func(id uuid.UUID) (*domain.Machine, error) { return h.machines.GetMachine(c.Context(), id) }
}

// machineOrgID extracts OrganizationID from a *domain.Machine for LoadOwned.
func machineOrgID(machine *domain.Machine) uuid.UUID {
	return machine.OrganizationID
}

// GetScanPolicy answers the scan policy of the caller's organization, the
// empty policy when it has set none.
func (h *MachineHandler) GetScanPolicy(c fiber.Ctx) error {
	organizationID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	policy, err := h.machines.GetScanPolicy(c.Context(), organizationID)
	if err != nil {
		return respondMachineError(c, err)
	}
	return c.JSON(policy)
}

// scanPolicyBody is the body of a policy change.
type scanPolicyBody struct {
	Ignores    json.RawMessage `json:"ignores"`
	Waivers    json.RawMessage `json:"waivers"`
	Thresholds json.RawMessage `json:"thresholds"`
}

// PutScanPolicy replaces the scan policy of the caller's organization and
// answers the new document. A field the body may not carry is refused by
// name.
func (h *MachineHandler) PutScanPolicy(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	var body scanPolicyBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason})
	}
	policy, err := h.machines.PutScanPolicy(c.Context(), organizationID, application.ScanPolicyInput{
		Ignores:    body.Ignores,
		Waivers:    body.Waivers,
		Thresholds: body.Thresholds,
	})
	if err != nil {
		return respondMachineError(c, err)
	}
	h.log(c, organizationID, userID, domain.AuditActionUpdate, "scan_policy", organizationID, map[string]interface{}{
		"version": policy.Version,
		"hash":    policy.Hash,
	})
	return c.JSON(policy)
}

// log writes the audit row of an administrator's change. It holds no token
// and no key. A row that is not written is logged.
func (h *MachineHandler) log(c fiber.Ctx, organizationID, userID uuid.UUID, action domain.AuditAction, resourceType string, resourceID uuid.UUID, metadata map[string]interface{}) {
	if err := h.audit.LogAction(c.Context(), organizationID, userID, action, resourceType, resourceID,
		recordedClientIP(c), c.Get(fiber.HeaderUserAgent), metadata); err != nil {
		logAuditFailure(c, err)
	}
}
