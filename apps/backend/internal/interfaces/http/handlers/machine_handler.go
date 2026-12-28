package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// machineService is what the handler asks of application.MachineService.
type machineService interface {
	MintEnrollmentToken(ctx context.Context, organizationID uuid.UUID, maxUses int, lifetime time.Duration) (string, *domain.MachineEnrollmentToken, error)
	Enroll(ctx context.Context, in application.MachineEnrollment) (*domain.Machine, error)
	ReadPolicy(ctx context.Context, organizationID, machineID uuid.UUID, timestamp int64, signature string) (*domain.ScanPolicy, error)
	GetPolicy(ctx context.Context, organizationID uuid.UUID) (*domain.ScanPolicy, error)
	PutPolicy(ctx context.Context, organizationID uuid.UUID, document []byte) (*domain.ScanPolicy, error)
	ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*domain.Machine, error)
	GetMachine(ctx context.Context, id uuid.UUID) (*domain.Machine, error)
	SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state domain.MachineState) (*domain.Machine, error)
}

// MachineHandler serves the enrolment of machines and the organization's scan
// policy. Two routes are a machine's own and stand behind no sign-in: the
// evidence is the enrolment token and the machine's key.
//
//	POST /api/v1/machines/enroll   a machine enrols by an enrolment token
//	GET  /api/v1/machines/policy   an enrolled machine reads its organization's policy
//
// The others are an administrator's, for the caller's organization only.
//
//	POST /api/v1/admin/machine-enrollment-tokens  mints an enrolment token
//	GET  /api/v1/admin/machines                   lists the machines
//	PUT  /api/v1/admin/machines/:id/state         makes one active, suspended or removed
//	GET  /api/v1/admin/scan-policy                reads the policy
//	PUT  /api/v1/admin/scan-policy                writes the policy
type MachineHandler struct {
	machines machineService
	audit    AuditServicer
}

// NewMachineHandler creates the handler.
func NewMachineHandler(machines *application.MachineService, audit AuditServicer) *MachineHandler {
	return &MachineHandler{machines: machines, audit: audit}
}

// The headers of a machine's policy read.
const (
	MachineOrganizationHeader = "X-AIM-Organization-ID"
	MachineIDHeader           = "X-AIM-Machine-ID"
	MachineTimestampHeader    = "X-AIM-Machine-Timestamp"
	MachineSignatureHeader    = "X-AIM-Machine-Signature"
)

// The reasons a machine's request is refused, as the "reason" of the answer.
// A tool can branch on the reason and print the "error" beside it.
const (
	machineReasonInvalidRequest = "invalid_request"
	machineReasonTokenUnknown   = "token_unknown"
	machineReasonTokenExpired   = "token_expired"
	machineReasonTokenUsedUp    = "token_used_up"
	machineReasonKeyEnrolled    = "key_already_enrolled"
	machineReasonBadProof       = "bad_proof"
	machineReasonSuspended      = "machine_suspended"
	machineReasonRemoved        = "machine_removed"
)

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
	tools := machine.Tools
	if tools == nil {
		tools = make([]domain.MachineTool, 0)
	}
	return machineAnswer{
		ID:             machine.ID.String(),
		OrganizationID: machine.OrganizationID.String(),
		PublicKey:      base64.StdEncoding.EncodeToString(machine.PublicKey),
		Name:           machine.Name,
		Tools:          tools,
		FirstSeenAt:    machine.FirstSeenAt.UTC(),
		LastSeenAt:     machine.LastSeenAt.UTC(),
		State:          string(machine.State),
	}
}

type scanPolicyAnswer struct {
	OrganizationID string          `json:"organizationId"`
	Version        int64           `json:"version"`
	Hash           string          `json:"hash"`
	Policy         json.RawMessage `json:"policy"`
	UpdatedAt      *time.Time      `json:"updatedAt"`
}

func answerScanPolicy(policy *domain.ScanPolicy) scanPolicyAnswer {
	return scanPolicyAnswer{
		OrganizationID: policy.OrganizationID.String(),
		Version:        policy.Version,
		Hash:           domain.ScanPolicyHash(policy.Document),
		Policy:         policy.Document,
		UpdatedAt:      policy.UpdatedAt,
	}
}

type machineEnrollBody struct {
	Token     string               `json:"token"`
	PublicKey string               `json:"publicKey"`
	Name      string               `json:"name"`
	Tools     []domain.MachineTool `json:"tools"`
	Timestamp int64                `json:"timestamp"`
	Signature string               `json:"signature"`
}

// Enroll admits a machine by an enrolment token and answers its record with
// 201. A refusal carries a reason the tool can print.
func (h *MachineHandler) Enroll(c fiber.Ctx) error {
	var body machineEnrollBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason, "reason": machineReasonInvalidRequest})
	}
	machine, err := h.machines.Enroll(c.Context(), application.MachineEnrollment{
		Token:     body.Token,
		PublicKey: body.PublicKey,
		Name:      body.Name,
		Tools:     body.Tools,
		Timestamp: body.Timestamp,
		Signature: body.Signature,
	})
	if err != nil {
		return respondMachineError(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(answerMachine(machine))
}

// ReadPolicy answers the scan policy of the organization the calling machine
// is enrolled in. The four headers name the organization and the machine and
// carry the proof of the machine's key.
func (h *MachineHandler) ReadPolicy(c fiber.Ctx) error {
	organizationID, orgErr := uuid.Parse(c.Get(MachineOrganizationHeader))
	machineID, machineErr := uuid.Parse(c.Get(MachineIDHeader))
	timestamp, timeErr := strconv.ParseInt(c.Get(MachineTimestampHeader), 10, 64)
	signature := c.Get(MachineSignatureHeader)
	if orgErr != nil || machineErr != nil || timeErr != nil || signature == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "the request needs the headers " + MachineOrganizationHeader + ", " + MachineIDHeader + ", " +
				MachineTimestampHeader + " and " + MachineSignatureHeader,
			"reason": machineReasonInvalidRequest,
		})
	}
	policy, err := h.machines.ReadPolicy(c.Context(), organizationID, machineID, timestamp, signature)
	if err != nil {
		return respondMachineError(c, err)
	}
	return c.JSON(answerScanPolicy(policy))
}

type machineTokenBody struct {
	MaxUses          int   `json:"maxUses"`
	ExpiresInSeconds int64 `json:"expiresInSeconds"`
}

// MintToken mints an enrolment token of the caller's organization and answers
// its text once, with 201. The server keeps only the token's SHA-256.
func (h *MachineHandler) MintToken(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	var body machineTokenBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason})
	}
	if body.ExpiresInSeconds < 0 || body.ExpiresInSeconds > int64(application.MachineTokenMaxLifetime/time.Second) {
		body.ExpiresInSeconds = 0 // out of range; the service names the range
	}
	text, token, err := h.machines.MintEnrollmentToken(c.Context(), organizationID, body.MaxUses, time.Duration(body.ExpiresInSeconds)*time.Second)
	if err != nil {
		return respondMachineError(c, err)
	}
	h.log(c, organizationID, userID, domain.AuditActionCreate, "machine_enrollment_token", token.ID, map[string]interface{}{
		"maxUses":   token.MaxUses,
		"expiresAt": token.ExpiresAt.UTC(),
	})
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"id":        token.ID.String(),
		"token":     text,
		"maxUses":   token.MaxUses,
		"expiresAt": token.ExpiresAt.UTC(),
	})
}

// ListMachines answers the machines of the caller's organization, the oldest
// first.
func (h *MachineHandler) ListMachines(c fiber.Ctx) error {
	organizationID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	machines, err := h.machines.ListMachines(c.Context(), organizationID)
	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
	answers := make([]machineAnswer, 0, len(machines))
	for _, machine := range machines {
		answers = append(answers, answerMachine(machine))
	}
	return c.JSON(fiber.Map{"machines": answers, "total": len(answers)})
}

type machineStateBody struct {
	State string `json:"state"`
}

// SetMachineState makes a machine of the caller's organization active,
// suspended or removed, and answers the machine. A machine of another
// organization is answered as one that does not exist.
func (h *MachineHandler) SetMachineState(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid machine id"})
	}
	var body machineStateBody
	if reason := decodePAMBody(c.Body(), &body); reason != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": reason})
	}
	owned := LoadOwned(c, func(id uuid.UUID) (*domain.Machine, error) { return h.machines.GetMachine(c.Context(), id) },
		id, organizationID, machineOrgID)
	if owned == nil {
		return nil
	}
	machine, err := h.machines.SetMachineState(c.Context(), organizationID, owned.ID, domain.MachineState(body.State))
	if err != nil {
		return respondMachineError(c, err)
	}
	h.log(c, organizationID, userID, domain.AuditActionUpdate, "machine", machine.ID, map[string]interface{}{
		"state": string(machine.State),
	})
	return c.JSON(answerMachine(machine))
}

// machineOrgID extracts OrganizationID from a *domain.Machine for LoadOwned.
func machineOrgID(machine *domain.Machine) uuid.UUID { return machine.OrganizationID }

// GetPolicy answers the scan policy of the caller's organization, or the
// empty policy with version 0 when it wrote none.
func (h *MachineHandler) GetPolicy(c fiber.Ctx) error {
	organizationID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	policy, err := h.machines.GetPolicy(c.Context(), organizationID)
	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
	return c.JSON(answerScanPolicy(policy))
}

// PutPolicy writes the scan policy of the caller's organization. The body is
// the policy document; the answer is the policy with its new version.
func (h *MachineHandler) PutPolicy(c fiber.Ctx) error {
	organizationID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	policy, err := h.machines.PutPolicy(c.Context(), organizationID, c.Body())
	if err != nil {
		return respondMachineError(c, err)
	}
	answer := answerScanPolicy(policy)
	h.log(c, organizationID, userID, domain.AuditActionUpdate, "scan_policy", organizationID, map[string]interface{}{
		"version": answer.Version,
		"hash":    answer.Hash,
	})
	return c.JSON(answer)
}

// respondMachineError answers a service error with its status, a line a tool
// can print ("error") and, for a machine's own routes, a fixed "reason".
func respondMachineError(c fiber.Ctx, err error) error {
	refuse := func(status int, reason string, message string) error {
		return c.Status(status).JSON(fiber.Map{"error": message, "reason": reason})
	}
	var invalid *application.MachineRequestError
	switch {
	case errors.As(err, &invalid):
		return refuse(fiber.StatusBadRequest, machineReasonInvalidRequest, invalid.Reason)
	case errors.Is(err, domain.ErrMachineTokenUnknown):
		return refuse(fiber.StatusUnauthorized, machineReasonTokenUnknown, "enrolment token is not known to this server")
	case errors.Is(err, domain.ErrMachineTokenExpired):
		return refuse(fiber.StatusUnauthorized, machineReasonTokenExpired, "enrolment token has expired; ask an administrator for a new one")
	case errors.Is(err, domain.ErrMachineTokenUsedUp):
		return refuse(fiber.StatusUnauthorized, machineReasonTokenUsedUp, "enrolment token has admitted as many machines as it allows; ask an administrator for a new one")
	case errors.Is(err, domain.ErrMachineKeyEnrolled):
		return refuse(fiber.StatusConflict, machineReasonKeyEnrolled, "this key is already enrolled")
	case errors.Is(err, domain.ErrMachineBadProof):
		return refuse(fiber.StatusUnauthorized, machineReasonBadProof, "the machine is not known in this organization, or its signature or signed time did not verify")
	case errors.Is(err, domain.ErrMachineSuspended):
		return refuse(fiber.StatusForbidden, machineReasonSuspended, "this machine is suspended by an administrator of its organization")
	case errors.Is(err, domain.ErrMachineRemoved):
		return refuse(fiber.StatusForbidden, machineReasonRemoved, "this machine was removed by an administrator of its organization; enrol again with a new key")
	case errors.Is(err, domain.ErrMachineNotFound):
		respondResourceNotFound(c)
		return nil
	default:
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
}

// log writes the audit row of an administrator's change. It holds no token
// and no key. A row that is not written is logged.
func (h *MachineHandler) log(c fiber.Ctx, organizationID, userID uuid.UUID, action domain.AuditAction, resourceType string, resourceID uuid.UUID, metadata map[string]interface{}) {
	if err := h.audit.LogAction(c.Context(), organizationID, userID, action, resourceType, resourceID,
		recordedClientIP(c), c.Get(fiber.HeaderUserAgent), metadata); err != nil {
		logAuditFailure(c, err)
	}
}
