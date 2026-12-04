package handlers

import (
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v3"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
)

// WorkloadEnrollmentHandler serves POST /api/v1/workload/enroll.
type WorkloadEnrollmentHandler struct {
	enrollment *application.WorkloadEnrollmentService
}

// NewWorkloadEnrollmentHandler creates the handler.
func NewWorkloadEnrollmentHandler(enrollment *application.WorkloadEnrollmentService) *WorkloadEnrollmentHandler {
	return &WorkloadEnrollmentHandler{enrollment: enrollment}
}

// workloadEnrollmentBody is the body of an enrolment.
type workloadEnrollmentBody struct {
	Token        string   `json:"token"`
	PublicKey    string   `json:"publicKey"`
	Proof        string   `json:"proof"`
	Name         string   `json:"name"`
	DisplayName  string   `json:"displayName"`
	Description  string   `json:"description"`
	AgentType    string   `json:"agentType"`
	Capabilities []string `json:"capabilities"`
}

// workloadEnrollmentAnswer is the answer of an enrolment. It carries no
// token, key or secret.
type workloadEnrollmentAnswer struct {
	AgentID             string   `json:"agentId"`
	AgentDID            string   `json:"agentDid"`
	Status              string   `json:"status"`
	OrganizationID      string   `json:"organizationId"`
	RuleID              string   `json:"ruleId"`
	GrantedCapabilities []string `json:"grantedCapabilities"`
	DroppedCapabilities []string `json:"droppedCapabilities"`
}

// workloadEnrollmentRefused is the error text of every refusal.
const workloadEnrollmentRefused = "enrolment refused"

func refuseWorkloadEnrollment(c fiber.Ctx, status int, reason string) error {
	return c.Status(status).JSON(fiber.Map{"error": workloadEnrollmentRefused, "reason": reason})
}

// Enroll verifies a workload from its platform's signed token by a stored
// rule, and answers the verified agent it is. The route takes no sign-in: the
// token, checked against the rule's own key set, and the proof of the key are
// the evidence. It answers 403 with the reason code of the check that failed,
// and 503 when no audience is configured, before anything of the body is
// read.
func (h *WorkloadEnrollmentHandler) Enroll(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	if !h.enrollment.Configured() {
		return refuseWorkloadEnrollment(c, fiber.StatusServiceUnavailable, application.WorkloadEnrollReasonNotConfigured)
	}

	var body workloadEnrollmentBody
	if err := json.Unmarshal(c.Body(), &body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "the body is not the JSON object of an enrolment"})
	}

	result, err := h.enrollment.Enroll(c.Context(), &application.WorkloadEnrollmentRequest{
		Token:        body.Token,
		PublicKey:    body.PublicKey,
		Proof:        body.Proof,
		Name:         body.Name,
		DisplayName:  body.DisplayName,
		Description:  body.Description,
		AgentType:    body.AgentType,
		Capabilities: body.Capabilities,
		IPAddress:    c.IP(),
		UserAgent:    c.Get(fiber.HeaderUserAgent),
	})
	if err != nil {
		var refusal *application.WorkloadEnrollmentRefusal
		if errors.As(err, &refusal) {
			status := fiber.StatusForbidden
			if refusal.Reason == application.WorkloadEnrollReasonNotConfigured {
				status = fiber.StatusServiceUnavailable
			}
			return refuseWorkloadEnrollment(c, status, refusal.Reason)
		}
		var badRequest *application.AgentRequestError
		if errors.As(err, &badRequest) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": badRequest.Message()})
		}
		// The cause is not answered: it is a failure of the server, and its
		// text is not the caller's.
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "the enrolment could not be completed"})
	}

	granted, dropped := result.GrantedCapabilities, result.DroppedCapabilities
	if granted == nil {
		granted = make([]string, 0)
	}
	if dropped == nil {
		dropped = make([]string, 0)
	}
	return c.Status(fiber.StatusOK).JSON(workloadEnrollmentAnswer{
		AgentID:             result.AgentID.String(),
		AgentDID:            result.AgentDID,
		Status:              string(result.Status),
		OrganizationID:      result.OrganizationID.String(),
		RuleID:              result.RuleID.String(),
		GrantedCapabilities: granted,
		DroppedCapabilities: dropped,
	})
}
