package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/agentauth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/metrics"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// VerificationHandler handles agent action verification requests
type VerificationHandler struct {
	// Concrete service pointers (used by existing code)
	agentService             *application.AgentService
	auditService             *application.AuditService
	alertService             *application.AlertService
	trustService             *application.TrustCalculator
	verificationEventService *application.VerificationEventService
	orgRepo                  domain.OrganizationRepository

	// fgaEngine decides each verification with the five FGA steps, with
	// AgentService.VerifyCapability as step 1 (see decideAndRecord). Without
	// one, step 1 alone decides.
	fgaEngine *application.FGAEngine

	// Interface fields for testability (used when set)
	agentServicer             AgentServicerForVerification
	auditServicer             AuditServicerForVerification
	alertServicer             AlertServicerForVerification
	verificationEventServicer VerificationEventServicerForVerification
	orgRepoInterface          OrganizationRepositoryer

	// actionRequestNonces admits the nonces of signed action-request
	// statements. Without it every statement is refused with no write.
	actionRequestNonces ActionRequestNonceAdmitter
}

// WithActionRequestNonces sets the admission store for signed action-request
// statements and returns the handler.
func (h *VerificationHandler) WithActionRequestNonces(admitter ActionRequestNonceAdmitter) *VerificationHandler {
	h.actionRequestNonces = admitter
	return h
}

// NewVerificationHandler creates a new verification handler
func NewVerificationHandler(
	agentService *application.AgentService,
	auditService *application.AuditService,
	alertService *application.AlertService,
	trustService *application.TrustCalculator,
	verificationEventService *application.VerificationEventService,
	orgRepo domain.OrganizationRepository,
	fgaEngine *application.FGAEngine,
) *VerificationHandler {
	return &VerificationHandler{
		agentService:             agentService,
		auditService:             auditService,
		alertService:             alertService,
		trustService:             trustService,
		verificationEventService: verificationEventService,
		orgRepo:                  orgRepo,
		fgaEngine:                fgaEngine,
	}
}

// NewVerificationHandlerWithInterfaces creates a verification handler with interface dependencies for testing
func NewVerificationHandlerWithInterfaces(
	agentService AgentServicerForVerification,
	auditService AuditServicerForVerification,
	alertService AlertServicerForVerification,
	verificationEventService VerificationEventServicerForVerification,
	orgRepo OrganizationRepositoryer,
) *VerificationHandler {
	return &VerificationHandler{
		agentServicer:             agentService,
		auditServicer:             auditService,
		alertServicer:             alertService,
		verificationEventServicer: verificationEventService,
		orgRepoInterface:          orgRepo,
	}
}

// Helper methods to get the appropriate service (interface or concrete)
func (h *VerificationHandler) getAgentService() AgentServicerForVerification {
	if h.agentServicer != nil {
		return h.agentServicer
	}
	return h.agentService
}

func (h *VerificationHandler) getAuditService() AuditServicerForVerification {
	if h.auditServicer != nil {
		return h.auditServicer
	}
	return h.auditService
}

func (h *VerificationHandler) getAlertService() AlertServicerForVerification {
	if h.alertServicer != nil {
		return h.alertServicer
	}
	return h.alertService
}

func (h *VerificationHandler) getVerificationEventService() VerificationEventServicerForVerification {
	if h.verificationEventServicer != nil {
		return h.verificationEventServicer
	}
	return h.verificationEventService
}

func (h *VerificationHandler) getOrgRepo() OrganizationRepositoryer {
	if h.orgRepoInterface != nil {
		return h.orgRepoInterface
	}
	return h.orgRepo
}

// VerificationRequest represents a capability verification request from an agent
type VerificationRequest struct {
	AgentID    string                 `json:"agentId" validate:"required"`
	Capability string                 `json:"capability" validate:"required"`
	Resource   string                 `json:"resource"`
	Context    map[string]interface{} `json:"context"`
	Timestamp  string                 `json:"timestamp" validate:"required"`
	RiskLevel  string                 `json:"riskLevel,omitempty"` // Optional: can raise the level the server detects from the capability, never lower it
	// Optional, and outside the signed message, as riskLevel is: the agent's own
	// statement of what the call is for (at most 280 characters) and a reference
	// to the task or credential it came from. No decision is made from them.
	DeclaredPurpose *string `json:"declaredPurpose,omitempty"`
	PurposeRef      *string `json:"purposeRef,omitempty"`
	Signature       string  `json:"signature" validate:"required"`
	PublicKey       string  `json:"publicKey" validate:"required"`
}

// verificationTypeForRequest records what this endpoint checked. A request
// that names a capability is a capability check: the signature proves who is
// asking, and the grant decides whether it is allowed. The type used to be
// guessed from the capability NAME (a substring match on "capability" or
// "permission"), so every real capability (`http:post`, `fs:read`) fell back
// to "identity", and a denied out-of-grant action rendered on the timeline as
// "Verification: identity, Status: failed", which reads as a failed identity
// check rather than a blocked action.
func verificationTypeForRequest(req VerificationRequest) domain.VerificationType {
	if strings.TrimSpace(req.Capability) == "" {
		return domain.VerificationTypeIdentity
	}
	return domain.VerificationTypeCapability
}

// VerificationResponse represents the verification result
type VerificationResponse struct {
	ID               string    `json:"id"`
	Status           string    `json:"status"` // "approved", "denied", "pending"
	ApprovedBy       string    `json:"approvedBy,omitempty"`
	ExpiresAt        time.Time `json:"expiresAt,omitempty"`
	DenialReason     string    `json:"denialReason,omitempty"`
	TrustScore       float64   `json:"trustScore"`
	EnforcementMode  string    `json:"enforcementMode"`  // "strict" or "monitoring" - tells SDK what to do on denial
	RiskLevel        string    `json:"riskLevel"`        // The higher of the level detected from the capability and the level the request named
	RiskAutoDetected bool      `json:"riskAutoDetected"` // Whether the level is the one detected from the capability: false only when the request named a level at least as high
}

// CreateVerification handles POST /api/v1/verifications
// @Summary Request verification for an agent action
// @Description Verify agent identity and approve/deny action based on trust score. The risk level recorded and answered is the higher of the level the server detects from the capability and the level the request names (riskLevel in the body, risk_level in a signed statement): the named level can raise the detected one and cannot lower it. A named level that is empty or not low, medium, high or critical is ignored.
// @Tags verifications
// @Accept json
// @Produce json
// @Param request body VerificationRequest true "Verification request"
// @Success 201 {object} VerificationResponse "Verification created"
// @Failure 400 {object} ErrorResponse "Invalid request"
// @Failure 401 {object} ErrorResponse "Invalid signature"
// @Failure 403 {object} ErrorResponse "Action denied"
// @Failure 500 {object} ErrorResponse "Internal server error"
// @Router /api/v1/verifications [post]
func (h *VerificationHandler) CreateVerification(c fiber.Ctx) error {
	// A body naming signedBytes is a signed action-request statement
	// (action_request_statement.go). Any other body is the original form,
	// handled exactly as before, except that it may not carry the members only
	// a signed statement defines.
	if members, err := readJSONObjectMembers(c.Body()); err == nil {
		if members.has("signedBytes") {
			return h.createVerificationFromStatement(c, members)
		}
		if members.has("nonce") || members.has("delegationDigests") {
			return invalidStatement("%s", legacyFreshMemberLine).send(c)
		}
	}

	var req VerificationRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// Validate required fields
	if req.AgentID == "" || req.Capability == "" || req.Signature == "" || req.PublicKey == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "agentId, capability, signature, and publicKey are required",
		})
	}

	// Parse agent ID
	agentID, err := uuid.Parse(req.AgentID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agentId format",
		})
	}

	// The declared purpose is part of the request's shape, checked before any
	// agent is read: bounded and, when an ATX is presented, compared with the
	// credential's own statement. The reason never quotes the text.
	// An ATX the request presents under atx is read beside the members
	// VerificationRequest binds: no SDK sends one.
	purpose, refusal := domain.ResolveAccessPurpose(req.DeclaredPurpose, req.PurposeRef, presentedATX(c.Body()))
	if refusal != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": declaredPurposeRefusalPrefix + refusal,
		})
	}

	// The signed message and the signature's encoding are the request's shape: built and
	// decoded before any agent is read, so a malformed request gets the same answer
	// whichever agent it names.
	message, err := verificationSigningMessage(req)
	if err != nil {
		log.Printf("verification signature check failed for agent %s: %v", agentID, err)
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Signature verification failed",
		})
	}
	signatureBytes, err := base64.StdEncoding.DecodeString(req.Signature)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Signature verification failed: invalid signature encoding",
		})
	}

	// Only the agent's registered key is read before the signature verifies.
	keys := agentauth.KeySet(c.Context(), h.getAgentService(), agentID)

	// Residual, kept on purpose: this legacy route still answers an unknown agent 404,
	// until it converges on the signed-request scheme. Every other cause below (no
	// registered key, a registered key that does not decode, a different key) gets the
	// one merged refusal, and nothing about the agent's status is read before the
	// signature verifies.
	if !keys.Known() {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}

	// Verify the presented public key is the registered one, then the signature.
	verified, err := keys.VerifyEd25519(req.PublicKey, message, signatureBytes)
	if err != nil {
		if errors.Is(err, agentauth.ErrKeyNotRecognized) {
			return c.Status(fiber.StatusUnauthorized).JSON(agentauth.KeyNotRecognizedBody())
		}
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Signature verification failed: signature verification failed",
		})
	}

	// SECURITY: an agent in hybrid mode is authenticated only by an Ed25519 and an
	// ML-DSA signature together, and this body carries an Ed25519 signature alone. Read
	// after the signature verified and before the status, as in the signature
	// middlewares.
	if agentauth.RequiresHybrid(verified) {
		return c.Status(fiber.StatusUnauthorized).JSON(agentauth.HybridRequiredBody(ed25519AloneHybridRequiredMessage))
	}

	// Verify agent is active. The shared predicate, after the signature verified: the
	// status this names reaches only a caller holding the agent's key.
	agent := agentauth.LoadVerifiedAgent(verified)
	if !domain.AgentStatusPermitsAuth(agent.Status) {
		// The refusal is recorded, so the organisation sees a suspended agent that keeps
		// trying. A failed write still refuses.
		// No decision row is written for it, so the entry alone keeps the purpose.
		entry := h.statusRefusalAuditEntry(c, agent, agentID, req.Capability, req.Resource, fiber.StatusForbidden)
		for k, v := range h.declaredPurposeMetadata(purpose) {
			entry.Metadata[k] = v
		}
		_ = h.getAuditService().Log(c.Context(), entry)
		ctx, toolCall := telemetry.BeginToolCall(c.Context())
		telemetry.NoteToolCallDenied(ctx, telemetry.RuleAgentStatus)
		toolCall.EmitDecision(ctx, toolCallFacts(ctx, h.getAgentService(), agentID, req.Capability), telemetry.ToolCallRefused)
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": fmt.Sprintf("Agent status is %s, cannot perform actions", agent.Status),
		})
	}

	metrics.RecordAgentRequestAuthenticated(metrics.AgentRequestSchemeVerificationBody, c.Get("User-Agent"))
	return h.decideAndRecord(c, agent, agentID, verificationInput{
		capability: req.Capability,
		resource:   req.Resource,
		context:    req.Context,
		// Outside the signed message, and sent by the SDKs that use this form: a
		// hint that can raise the level detected from the capability, never lower it.
		riskLevel: req.RiskLevel,
		signature: req.Signature,
		publicKey: req.PublicKey,
		purpose:   purpose,
	})
}

// verificationInput is an authenticated verification request: what the
// capability decision and the records are made from. Both body forms of
// CreateVerification produce one once the key and the signature have been
// checked.
type verificationInput struct {
	capability string
	resource   string
	context    map[string]interface{}
	// riskLevel is the level the request named, as sent. It can raise the level
	// detected from the capability and never lowers it.
	riskLevel string
	signature string
	publicKey string
	// metadata is added to the audit entry and the verification event.
	metadata map[string]interface{}
	// purpose is the purpose the agent declared for the call, validated, or
	// nil. It takes no part in the decision or the answer. It is kept, in the
	// decision's access_attestations row, the audit entry and the verification
	// event, only when the deployment stores declared purposes.
	purpose *domain.AccessPurpose
}

// declaredPurposeMetadata is what the audit entry and the verification event
// keep of a call's declared purpose: nothing when the deployment does not
// store declared purposes or the call declared none.
func (h *VerificationHandler) declaredPurposeMetadata(purpose *domain.AccessPurpose) map[string]interface{} {
	if purpose == nil || !h.fgaEngine.StoresDeclaredPurpose() {
		return nil
	}
	meta := map[string]interface{}{
		domain.AccessPurposeMetadataKey:       purpose.Text,
		domain.AccessPurposeSourceMetadataKey: purpose.Source,
	}
	if purpose.Ref != "" {
		meta[domain.AccessPurposeRefMetadataKey] = purpose.Ref
	}
	return meta
}

// fgaRequestForVerification is the engine's request for an authenticated
// verification, with check as its step 1 and riskLevel setting the default
// policy's tier. The request's context may name what the call touches under
// the members POST /api/v1/agents/:id/authorize takes in its body:
// `attributes`, a list of field names, `action` and `dataClass`. The policy's
// attribute check reads them, and the tool call and attestation records keep
// them. A context without them names no attribute and no action, which no
// policy's attribute check denies.
func fgaRequestForVerification(agentID uuid.UUID, in verificationInput, riskLevel string, check application.CapabilityCheck) *application.FGARequest {
	req := &application.FGARequest{
		AgentID:         agentID,
		Capability:      in.capability,
		Resource:        in.resource,
		RiskLevel:       riskLevel,
		CapabilityCheck: check,
		Purpose:         in.purpose,
	}
	if v, ok := in.context["attributes"]; ok {
		req.Attributes = stringsFromContext(v)
	}
	if v, ok := in.context["action"].(string); ok {
		req.Action = v
	}
	if v, ok := in.context["dataClass"].(string); ok {
		req.DataClass = v
	}
	return req
}

// stringsFromContext reads a list of strings from a decoded JSON context
// member; members of the list that are not strings are left out.
func stringsFromContext(v interface{}) []string {
	switch list := v.(type) {
	case []string:
		return list
	case []interface{}:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// fgaDecisionMetadata is what the audit entry and the verification event
// record of the engine's decision: its outcome, the steps that ran and, for
// a denial, the step and the reason. Nil when no engine decided.
func fgaDecisionMetadata(result *application.FGAResult) map[string]interface{} {
	if result == nil {
		return nil
	}
	m := map[string]interface{}{
		"fgaOutcome":        result.Outcome,
		"fgaStepsTriggered": result.StepsTriggered,
	}
	if result.DeniedBy != "" {
		m["fgaDeniedBy"] = result.DeniedBy
		m["fgaDeniedReason"] = result.DeniedReason
	}
	return m
}

// statusRefusalAuditEntry is the audit entry for a verification request refused
// because the agent's status does not permit it to act, answered with httpStatus.
// Called only after the signature verified. It names the refusal and what was
// asked, never the signature, the presented key, the signed message or the
// request context.
func (h *VerificationHandler) statusRefusalAuditEntry(c fiber.Ctx, agent *domain.Agent, agentID uuid.UUID, capability, resource string, httpStatus int) *domain.AuditLog {
	// The mode is recorded, not consulted: the refusal is the same in both.
	enforcementMode := "unknown"
	if orgRepo := h.getOrgRepo(); orgRepo != nil {
		org, err := orgRepo.GetByID(agent.OrganizationID)
		if err == nil && org != nil && org.EnforcementMode != "" {
			enforcementMode = string(org.EnforcementMode)
		}
	}
	return &domain.AuditLog{
		ID:             uuid.New(),
		OrganizationID: agent.OrganizationID,
		UserID:         &agent.CreatedBy,
		AgentID:        &agentID,
		Action:         domain.AuditActionVerificationRefused,
		ResourceType:   "agent_action",
		ResourceID:     agentID,
		IPAddress:      c.IP(),
		UserAgent:      c.Get("User-Agent"),
		Metadata: map[string]interface{}{
			"refusal":         "agent_status",
			"agentStatus":     string(agent.Status),
			"enforcementMode": enforcementMode,
			"capability":      capability,
			"resource":        resource,
			"httpStatus":      httpStatus,
		},
		Timestamp: time.Now(),
	}
}

// The denial reasons of a verification whose decision failed. The response
// body, the audit entry and the verification event carry the reason; the
// error goes to the server log, since a driver's error names tables and hosts.
const (
	// fgaPolicyUnreadableReason: the agent's FGA policy could not be read,
	// so step 1 never ran.
	fgaPolicyUnreadableReason = "Action denied: the agent's FGA policy for this capability could not be read"
	// verificationErrorReason: the decision failed and step 1 gave no reason.
	verificationErrorReason = "Action denied: the verification could not be completed"
	// noReasonGivenReason: the decision did not allow the request, did not
	// fail, and gave no reason. A pending request stores it, so the reason an
	// admin reads is never empty.
	noReasonGivenReason = "Action denied: the decision gave no reason"
	// automaticGrantReason: the decision allowed the request, and the grant
	// that allowed it names no one. In strict mode, with the just-in-time
	// flag, the request is pending and stores this reason.
	automaticGrantReason = "Approval needed: the agent's grant for this capability was automatic (it names no one who gave it, as a capability the agent registers in monitoring mode is granted), so an admin decides this call"
	// reviewModeReason: the decision allowed the request, and the grant that
	// allowed it is in review mode. In strict mode the request is pending and
	// stores this reason.
	reviewModeReason = "Approval needed: the agent's grant for this capability is in review mode, so an admin decides this call"
	// unreadableModeReason: as reviewModeReason, for a grant whose execution
	// mode is not auto, notify or review.
	unreadableModeReason = "Approval needed: the execution mode of the agent's grant for this capability could not be read and counts as review, so an admin decides this call"
)

// The members of the audit entry and the verification event that name the
// execution mode of the grant, written when that mode is review.
// executionModeUnreadableKey is set, to true, only when the stored mode could
// not be read and counts as review.
const (
	executionModeKey           = "executionMode"
	executionModeUnreadableKey = "executionModeUnreadable"
)

// executionModeMetadata is what the audit entry and the verification event
// record of the execution mode: nothing unless it is review.
func executionModeMetadata(mode string, readable bool) map[string]interface{} {
	if mode != domain.ExecutionModeReview {
		return nil
	}
	m := map[string]interface{}{executionModeKey: mode}
	if !readable {
		m[executionModeUnreadableKey] = true
	}
	return m
}

// pendingServerReasonKey is the member of a pending request's audit entry and
// verification event that holds the reason the server did not allow the
// request, so the admin who decides it can read it.
//
// It is not denialReason, the member a denied entry uses, for two reasons. The
// agent page reads denialReason on an audit entry as "AIM refused this call"
// (apps/web/lib/refused-call.ts), and a pending request is not refused. And
// DenyVerification writes the admin's own reason to the event under
// denialReason, which would replace the server's.
const pendingServerReasonKey = "serverReason"

// decideAndRecord makes the capability decision for an authenticated request
// and writes its audit entry, alert and verification event.
func (h *VerificationHandler) decideAndRecord(c fiber.Ctx, agent *domain.Agent, agentID uuid.UUID, in verificationInput) error {
	// The risk level is the server's: the higher of the level detected from the
	// capability and the level the request named. The named level can raise the
	// detected one and never lowers it. riskAutoDetected is false only when the
	// named level is the result.
	detectedRiskLevel, riskAutoDetected := domain.DetectRiskLevelWithHint(in.capability, in.riskLevel)

	// The caller checked both before calling.
	publicKeyMatched := true
	signatureVerified := true

	// Use agent's base trust score for display/storage (consistency across app)
	// The risk-adjusted calculation is used internally for security decisions
	// Trust score is already stored as 0-1 in database (e.g., 0.88 = 88%)
	trustScore := agent.TrustScore

	// The decision is FGAEngine.Authorize's five steps, with
	// AgentService.VerifyCapability as step 1. VerifyCapability checks the
	// capabilities granted to the agent, the organization's enforcement mode
	// and its security policies, and writes the violation record and the alert
	// a violation calls for. The engine then runs the attribute, context and
	// chain checks of the agent's FGA policy for the capability, or of the
	// default policy when it has none, and dispatches the intent check for
	// HIGH and MEDIUM risk. Without an engine, step 1 alone decides.
	//
	// The engine's answer is not yet the route's: monitoring mode, the
	// just-in-time flag and a failed read change it below. So this route, not
	// the engine, emits the tool call decision event, once the status is set.
	decisionCtx, toolCall := telemetry.BeginToolCall(c.Context())
	// Step 1 reports which kind of grant matched the call: one a person gave,
	// or only grants that name no one. It also reports their execution mode.
	decisionCtx, grantReport := application.WithGrantReport(decisionCtx)
	auditIDFromVerify := uuid.New()
	var (
		allowed      bool
		denialReason string
		err          error
	)
	verifyCapability := func(ctx context.Context) (bool, string, error) {
		allowed, denialReason, auditIDFromVerify, err = h.getAgentService().VerifyCapability(
			ctx,
			agentID,
			in.capability,
			in.resource,
			in.context,
			c.IP(), // Capture source IP for security tracking
		)
		return allowed, denialReason, err
	}
	var fgaResult *application.FGAResult
	if h.fgaEngine != nil {
		var fgaErr error
		fgaResult, fgaErr = h.fgaEngine.Authorize(decisionCtx, fgaRequestForVerification(agentID, in, detectedRiskLevel, verifyCapability))
		if fgaErr != nil && err == nil {
			// The policy could not be read, so step 1 never ran: a verification
			// error, denied below like a failed VerifyCapability.
			allowed = false
			err = fgaErr
			denialReason = fgaPolicyUnreadableReason
		}
	} else {
		_, _, _ = verifyCapability(decisionCtx)
	}

	// The request's context may carry the just-in-time flag, jit_access. Only
	// the JSON boolean true sets it; a string, a number, null or no member
	// leaves it unset. In strict mode it turns a denial into a pending request
	// that an admin decides, and so it does an allowed call whose grant no
	// person gave. It never turns a denial into an approval. A grant in review
	// mode needs no flag.
	isJITRequest := false
	if jitAccess, ok := in.context["jit_access"].(bool); ok && jitAccess {
		isJITRequest = true
	}

	// Get organization's enforcement mode to distinguish auto-approved vs approved.
	// A mode that cannot be read is treated as strict, so it never yields an
	// approval.
	isMonitoringMode := false
	orgRepo := h.getOrgRepo()
	if orgRepo != nil {
		org, orgErr := orgRepo.GetByID(agent.OrganizationID)
		if orgErr == nil && org != nil {
			isMonitoringMode = org.EnforcementMode == domain.EnforcementModeMonitoring
		}
	}

	// A denial by the policy's attribute, context or chain check is enforced as
	// the organization's mode enforces every other denial on this route: in
	// strict mode the call is denied with the check's reason; in monitoring
	// mode it runs, and the audit entry and the verification event record the
	// denial under fgaDeniedBy and fgaDeniedReason.
	if fgaResult != nil && err == nil && !fgaResult.Allowed && fgaResult.DeniedBy != "capability_check" && !isMonitoringMode {
		allowed = false
		denialReason = fgaResult.DeniedReason
	}

	// The execution mode of the grant that matched the call. review holds an
	// allowed call for an admin in strict mode, as does a mode that could not be
	// read; in monitoring mode the call runs and the records name the mode.
	// notify runs the call and makes an info alert. The mode never turns a
	// denial into an approval or a pending request.
	executionMode, executionModeReadable := grantReport.ExecutionMode()

	// SECURITY: Debug logging removed to prevent information leakage
	var status string
	// approvalReason is why an allowed call is pending; empty for every other.
	approvalReason := ""
	if err != nil {
		// Error during verification - deny by default for security
		log.Printf("verification decision failed for agent %s: %v", agentID, err)
		status = "denied"
		if denialReason == "" {
			denialReason = verificationErrorReason
		}
	} else if allowed && isJITRequest && !isMonitoringMode && grantReport.Kind() == application.GrantKindAutomatic {
		// Allowed, with the just-in-time flag, in strict mode, by a grant that
		// names no one: the grant RegisterCapability makes in monitoring mode,
		// which stays when the organization moves to strict mode. No person
		// decided it, so the call the agent marked as needing approval is a
		// pending request, stored and answered as one that was not allowed is.
		// A grant that names who gave it is approved below, whichever path
		// set the name.
		status = "pending"
		approvalReason = automaticGrantReason
		telemetry.NoteToolCallDenied(decisionCtx, telemetry.RuleCapabilityGrant)
	} else if allowed && !isMonitoringMode && executionMode == domain.ExecutionModeReview {
		// Allowed, in strict mode, by a grant in review mode, whoever gave it
		// and with or without the just-in-time flag: the same pending request.
		status = "pending"
		approvalReason = reviewModeReason
		if !executionModeReadable {
			approvalReason = unreadableModeReason
		}
		telemetry.NoteToolCallDenied(decisionCtx, telemetry.RuleCapabilityExecutionMode)
	} else if allowed {
		// Distinguish between manual approval and auto-approval in monitoring mode
		if isMonitoringMode {
			status = "auto-approved"
		} else {
			status = "approved"
		}
	} else if isJITRequest && !isMonitoringMode {
		// Not allowed, with the just-in-time flag, in strict mode: a pending
		// request that an admin approves or denies. It grants nothing until an
		// admin approves it.
		status = "pending"
	} else {
		// Not allowed. In monitoring mode nothing waits for an admin, so the
		// flag changes nothing: the request is denied with the server's reason,
		// as it is without the flag.
		status = "denied"
	}

	answer := telemetry.ToolCallRefused
	switch status {
	case "approved", "auto-approved":
		answer = telemetry.ToolCallAllowed
		if fgaResult != nil && !fgaResult.Allowed {
			// A later step of the engine denied and monitoring mode let it run.
			telemetry.NoteToolCallMonitored(decisionCtx, fgaResult.DeniedBy)
		}
		if executionMode == domain.ExecutionModeReview {
			// Monitoring mode let a call run that strict mode holds.
			telemetry.NoteToolCallMonitored(decisionCtx, telemetry.RuleCapabilityExecutionMode)
		}
	case "pending":
		answer = telemetry.ToolCallPending
	}
	if err != nil {
		telemetry.NoteToolCallDenied(decisionCtx, telemetry.RuleDecisionFailed)
	}
	toolCall.EmitDecision(decisionCtx, toolCallFacts(decisionCtx, h.getAgentService(), agentID, in.capability), answer)

	// A pending request keeps the reason the server did not allow it.
	serverReason := ""
	if approvalReason != "" {
		serverReason = approvalReason
	} else if status == "pending" {
		serverReason = denialReason
		if serverReason == "" {
			serverReason = noReasonGivenReason
		}
	}
	// Create verification ID
	verificationID := uuid.New()

	// CHECK FOR CAPABILITY VIOLATIONS - Create alert based on risk level
	// Low-risk actions: No alerts needed, just tracking
	// Medium/High-risk actions: Alert if action is denied or lacks capability
	// SECURITY: No debug logging to prevent information leakage
	shouldCreateAlert := false
	// HasCapabilityNoAlert (not HasCapability): VerifyCapability above already ran
	// honeytoken detection for this request; using the alerting variant here would
	// double-fire the honeytoken alert/audit for a single verification (#293).
	hasCapability, err := h.getAgentService().HasCapabilityNoAlert(c.Context(), agentID, in.capability, in.resource)
	if err == nil && !hasCapability {
		// Determine if this action warrants an alert based on risk level and approval status
		isLowRisk := isLowRiskCapability(in.capability)
		isDenied := status == "denied"

		if isDenied {
			// Always alert on denied actions
			shouldCreateAlert = true
		} else if !isLowRisk && detectedRiskLevel != domain.RiskLevelLow {
			// Alert for medium/high risk actions without capability (even if approved).
			// The level is the server's, so a request that names low for an action
			// the server rates higher does not go without its alert.
			shouldCreateAlert = true
		}
		// Low-risk approved actions: No alert, no logging needed
	}

	// Create audit log entry - Use the audit ID from VerifyCapability so alerts can link to it
	auditEntry := &domain.AuditLog{
		ID:             auditIDFromVerify, // Use same ID so alerts link correctly
		OrganizationID: agent.OrganizationID,
		UserID:         &agent.CreatedBy, // Creator of the agent (now a pointer)
		AgentID:        &agentID,         // Set AgentID so GetByAgent queries work
		Action:         domain.AuditAction(in.capability),
		ResourceType:   "agent_action",
		ResourceID:     agentID,
		IPAddress:      c.IP(),
		UserAgent:      c.Get("User-Agent"),
		Metadata: map[string]interface{}{
			"verificationId":   verificationID.String(),
			"trustScore":       trustScore,
			"autoApproved":     status == "approved" || status == "auto-approved",
			"actionType":       in.capability,
			"resource":         in.resource,
			"context":          in.context,
			"riskLevel":        detectedRiskLevel,
			"riskAutoDetected": riskAutoDetected,
		},
		Timestamp: time.Now(),
	}

	if status == "denied" {
		auditEntry.Metadata["denialReason"] = denialReason
	}
	if status == "pending" {
		auditEntry.Metadata[pendingServerReasonKey] = serverReason
	}
	for k, v := range in.metadata {
		auditEntry.Metadata[k] = v
	}
	for k, v := range h.declaredPurposeMetadata(in.purpose) {
		auditEntry.Metadata[k] = v
	}
	for k, v := range fgaDecisionMetadata(fgaResult) {
		auditEntry.Metadata[k] = v
	}
	for k, v := range executionModeMetadata(executionMode, executionModeReadable) {
		auditEntry.Metadata[k] = v
	}

	// Save audit log - errors don't block the request. The entry is queued
	// for a batch write when the audit service batches them, so the
	// response does not wait on the insert.
	// SECURITY: No error logging to prevent information leakage
	_ = h.getAuditService().LogVerification(c.Context(), auditEntry)

	// ✅ CREATE SECURITY ALERT if capability violation detected
	if shouldCreateAlert {
		// Determine alert type and messaging based on action type
		var alertTitle, alertDescription string
		var alertType domain.AlertType
		var severity domain.AlertSeverity

		if isDemoHighRiskCapability(in.capability) {
			// Demo high-risk actions get informational monitoring alerts (not scary breach alerts)
			alertType = domain.AlertUnusualActivity // Info-level, not breach
			severity = domain.AlertSeverityInfo
			alertTitle = fmt.Sprintf("High-Risk Action Monitored: %s", agent.Name)
			alertDescription = fmt.Sprintf(
				"Agent '%s' performed high-risk action '%s' on resource '%s'. "+
					"This action was approved (trust score: %.2f) and logged for monitoring. "+
					"Consider granting explicit capability for production use.",
				agent.Name, in.capability, in.resource, trustScore,
			)
		} else {
			// Real security concern - create breach alert
			alertType = domain.AlertSecurityBreach
			severity = h.determineAlertSeverity(in.capability, in.context, detectedRiskLevel)
			alertTitle = fmt.Sprintf("Unauthorized Action Detected: %s", agent.Name)

			// Use correct message based on status and enforcement mode
			if status == "denied" {
				alertDescription = fmt.Sprintf(
					"Agent '%s' attempted unauthorized action '%s' on resource '%s' without proper capability. "+
						"This action was DENIED. Grant the required capability to allow this action.",
					agent.Name, in.capability, in.resource,
				)
			} else if status == "pending" {
				alertDescription = fmt.Sprintf(
					"Agent '%s' requested JIT access for action '%s' on resource '%s' without pre-granted capability. "+
						"This action is PENDING admin approval (strict mode). Approve or deny in the JIT Requests dashboard.",
					agent.Name, in.capability, in.resource,
				)
			} else if isMonitoringMode {
				alertDescription = fmt.Sprintf(
					"Agent '%s' performed action '%s' on resource '%s' without explicit capability grant. "+
						"This action was ALLOWED (monitoring mode) but logged for review. Consider granting the capability explicitly.",
					agent.Name, in.capability, in.resource,
				)
			} else {
				alertDescription = fmt.Sprintf(
					"Agent '%s' performed action '%s' on resource '%s'. "+
						"This action was APPROVED. Enforcement mode: strict.",
					agent.Name, in.capability, in.resource,
				)
			}
		}

		alert := &domain.Alert{
			ID:             uuid.New(),
			OrganizationID: agent.OrganizationID,
			AlertType:      alertType,
			Severity:       severity,
			Title:          alertTitle,
			Description:    alertDescription,
			ResourceType:   "agent",
			ResourceID:     agentID,
			AuditID:        &auditEntry.ID, // Link to the audit log entry
			AgentName:      agent.Name,
			SourceIP:       c.IP(), // Capture source IP for security tracking
			Metadata: map[string]interface{}{
				"capability":       in.capability,
				"resource":         in.resource,
				"trustScore":       trustScore,
				"verificationId":   verificationID.String(),
				"riskLevel":        detectedRiskLevel,
				"riskAutoDetected": riskAutoDetected,
				"status":           status,
				"ipAddress":        c.IP(),
			},
			IsAcknowledged: false,
			CreatedAt:      time.Now(),
		}

		// Save alert to database using AgentService's alert repository
		// Create security alert - errors don't block the request
		// SECURITY: No logging to prevent information leakage
		_ = h.getAgentService().CreateSecurityAlert(c.Context(), alert)

		// NOTE: Violation record is already created by VerifyAction() with correct is_blocked and severity
		// Do NOT create a duplicate here - it was causing dashboard to show incorrect data
	}

	// A grant in notify mode: the call runs and makes an info alert. Repeats of
	// the same agent, capability and resource are counted on one open alert. An
	// alert that cannot be written is logged and does not block the request.
	if executionMode == domain.ExecutionModeNotify && (status == "approved" || status == "auto-approved") {
		if alertErr := h.getAgentService().CreateSecurityAlert(c.Context(), &domain.Alert{
			ID:             uuid.New(),
			OrganizationID: agent.OrganizationID,
			AlertType:      domain.AlertUnusualActivity,
			Severity:       domain.AlertSeverityInfo,
			Title:          fmt.Sprintf("Capability used (notify mode): %s", in.capability),
			Description: fmt.Sprintf("Agent '%s' was allowed capability '%s' on resource '%s' by a grant in notify mode",
				agent.DisplayName, in.capability, in.resource),
			ResourceType: "agent",
			ResourceID:   agentID,
			AuditID:      &auditEntry.ID,
			AgentName:    agent.DisplayName,
			SourceIP:     c.IP(),
			CreatedAt:    time.Now(),
			DedupeKey:    application.NotifyModeDedupeKey(agentID, in.capability, in.resource),
		}); alertErr != nil {
			log.Printf("notify mode alert not written for agent %s: %v", agentID, alertErr)
		}
	}

	// ✅ Create verification event for dashboard visibility
	startTime := time.Now()
	verificationDurationMs := 10 // Estimate: signature verification + trust calculation

	// Determine verification protocol based on action type
	protocol := domain.VerificationProtocolA2A // Default to A2A (Agent-to-Agent)
	if strings.Contains(in.capability, "mcp") || strings.Contains(in.capability, "azure_openai") {
		protocol = domain.VerificationProtocolMCP
	}

	verificationType := verificationTypeForRequest(VerificationRequest{Capability: in.capability})

	// Map status to verification event status
	var eventStatus domain.VerificationEventStatus
	var result *domain.VerificationResult
	switch status {
	case "approved", "auto-approved":
		eventStatus = domain.VerificationEventStatusSuccess
		verifiedResult := domain.VerificationResultVerified
		result = &verifiedResult
	case "denied":
		eventStatus = domain.VerificationEventStatusFailed
		deniedResult := domain.VerificationResultDenied
		result = &deniedResult
	default:
		eventStatus = domain.VerificationEventStatusPending
	}

	// Create verification event metadata
	eventMetadata := map[string]interface{}{
		"verificationId":   verificationID.String(),
		"actionType":       in.capability,
		"resource":         in.resource,
		"context":          in.context,
		"trustScore":       trustScore,
		"autoApproved":     status == "approved" || status == "auto-approved",
		"displayStatus":    status, // Store actual status for frontend (approved/auto-approved/pending/denied)
		"monitoringMode":   isMonitoringMode,
		"riskLevel":        detectedRiskLevel,
		"riskAutoDetected": riskAutoDetected,
	}
	if status == "denied" {
		eventMetadata["denialReason"] = denialReason
	}
	if status == "pending" {
		eventMetadata[pendingServerReasonKey] = serverReason
	}
	for k, v := range in.metadata {
		eventMetadata[k] = v
	}
	for k, v := range h.declaredPurposeMetadata(in.purpose) {
		eventMetadata[k] = v
	}
	for k, v := range fgaDecisionMetadata(fgaResult) {
		eventMetadata[k] = v
	}
	for k, v := range executionModeMetadata(executionMode, executionModeReadable) {
		eventMetadata[k] = v
	}

	// Create verification event using service
	var errorReasonPtr *string
	if status == "denied" {
		errorReasonPtr = &denialReason
	}

	// Calculate confidence score based on verification factors
	confidence := h.calculateVerificationConfidence(agent, status, signatureVerified, publicKeyMatched)

	completedAt := startTime
	verificationEventReq := &application.CreateVerificationEventRequest{
		OrganizationID:   agent.OrganizationID,
		AgentID:          agentID,
		Protocol:         protocol,
		VerificationType: verificationType,
		Status:           eventStatus,
		Result:           result,
		Signature:        &in.signature,
		PublicKey:        &in.publicKey,
		Confidence:       confidence,
		DurationMs:       verificationDurationMs,
		ErrorReason:      errorReasonPtr,
		InitiatorType:    domain.InitiatorTypeAgent,
		InitiatorID:      &agentID,
		InitiatorName:    &agent.DisplayName,
		Action:           &in.capability,
		ResourceType:     &in.resource,
		StartedAt:        startTime.Add(-time.Duration(verificationDurationMs) * time.Millisecond),
		CompletedAt:      &completedAt,
		Metadata:         eventMetadata,
	}

	// Save verification event using service
	// SECURITY: No error logging to prevent information leakage
	// The server decided this outcome itself, so the event is an observation.
	event, err := h.getVerificationEventService().CreateVerificationEvent(c.Context(), domain.VerificationEventSourceService, verificationEventReq)
	if err == nil {
		// Use the actual database ID from the created event
		verificationID = event.ID
	}

	// ============================================================================
	// UNUSUAL ACCESS PATTERN DETECTION
	// Run anomaly detection after each verification to catch suspicious behavior
	// ============================================================================
	// UNUSUAL ACCESS PATTERN DETECTION (async, non-blocking)
	// SECURITY: No error logging to prevent information leakage
	alertSvc := h.getAlertService()
	if alertSvc != nil {
		orgID := agent.OrganizationID
		agentIDCopy := agentID
		go func() {
			ctx := context.Background()
			_, _ = alertSvc.DetectUnusualAccessPatterns(ctx, orgID, agentIDCopy)
		}()
	}

	// Get organization to determine enforcement mode
	enforcementMode := "monitoring" // Default to safe mode
	if orgRepo != nil {
		org, err := orgRepo.GetByID(agent.OrganizationID)
		if err == nil && org != nil {
			enforcementMode = string(org.EnforcementMode)
		}
	}

	// Build response
	response := VerificationResponse{
		ID:               verificationID.String(),
		Status:           status,
		TrustScore:       trustScore,
		EnforcementMode:  enforcementMode,
		RiskLevel:        detectedRiskLevel,
		RiskAutoDetected: riskAutoDetected,
	}

	switch status {
	case "approved", "auto-approved":
		if status == "auto-approved" {
			response.ApprovedBy = "monitoring-mode" // Auto-approved due to monitoring mode
		} else {
			response.ApprovedBy = "system" // Auto-approved by policy
		}
		response.ExpiresAt = time.Now().Add(24 * time.Hour)
	case "denied":
		response.DenialReason = denialReason
	}

	statusCode := fiber.StatusCreated
	if status == "denied" {
		statusCode = fiber.StatusForbidden
	}

	return c.Status(statusCode).JSON(response)
}

// customJSONFormat adds spaces after colons and commas to match Python's json.dumps format
// This only adds spaces outside of string values to avoid changing string content
func customJSONFormat(jsonStr string) string {
	var result strings.Builder
	inString := false
	escape := false

	for i, char := range jsonStr {
		result.WriteRune(char)

		if escape {
			escape = false
			continue
		}

		if char == '\\' {
			escape = true
			continue
		}

		if char == '"' {
			inString = !inString
			continue
		}

		if !inString {
			// Add space after : if not already there
			if char == ':' && i+1 < len(jsonStr) && jsonStr[i+1] != ' ' {
				result.WriteRune(' ')
			}
			// Add space after , if not already there
			if char == ',' && i+1 < len(jsonStr) && jsonStr[i+1] != ' ' {
				result.WriteRune(' ')
			}
		}
	}

	return result.String()
}

// verificationSigningMessage is the message the SDK signs for a verification request.
func verificationSigningMessage(req VerificationRequest) ([]byte, error) {
	// Recreate the signature message (same as SDK)
	// MUST use same approach as Python SDK: json.dumps(sort_keys=True)

	// Build payload in Go map (will be sorted by json.Marshal)
	signaturePayload := make(map[string]interface{})
	signaturePayload["action_type"] = req.Capability
	signaturePayload["agent_id"] = req.AgentID

	// Handle context carefully
	if len(req.Context) > 0 {
		signaturePayload["context"] = req.Context
	} else {
		signaturePayload["context"] = make(map[string]interface{})
	}

	// Handle resource carefully - Python SDK uses null, not empty string
	if req.Resource == "" {
		signaturePayload["resource"] = nil // Match Python's null
	} else {
		signaturePayload["resource"] = req.Resource
	}
	signaturePayload["timestamp"] = req.Timestamp

	// riskLevel is not signed: it is read only as a hint that can raise the detected level.

	// Create deterministic JSON matching Python's json.dumps(sort_keys=True, separators=(', ', ': '))
	// Python's separators=(', ', ': ') adds space after comma and colon
	// Use json.MarshalIndent with SetIndent("", " ") BUT that doesn't work for spaces
	// Instead, use json.Marshal and then use a proper JSON formatter

	jsonBytes, err := json.Marshal(signaturePayload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal signature payload: %w", err)
	}

	// Parse back and re-encode with proper spacing
	var parsed interface{}
	if err := json.Unmarshal(jsonBytes, &parsed); err != nil {
		return nil, fmt.Errorf("failed to unmarshal for formatting: %w", err)
	}

	// Use custom encoder to match Python's format exactly
	buffer := new(bytes.Buffer)
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "")

	if err := encoder.Encode(parsed); err != nil {
		return nil, fmt.Errorf("failed to encode with formatting: %w", err)
	}

	// Remove trailing newline
	messageBytes := bytes.TrimRight(buffer.Bytes(), "\n")

	// Manually add spaces to match Python's separators=(', ', ': ')
	// This is the ONLY reliable way to match Python's exact format
	messageStr := customJSONFormat(string(messageBytes))
	messageBytes = []byte(messageStr)

	return messageBytes, nil
}

// calculateCapabilityTrustScore calculates trust score for specific capability
func (h *VerificationHandler) calculateCapabilityTrustScore(agent *domain.Agent, capability, resource string) float64 {
	// Start with agent's base trust score
	score := agent.TrustScore

	// Adjust based on capability (high-risk capabilities reduce effective trust)
	riskAdjustment := h.getCapabilityRiskAdjustment(capability)
	score = score * riskAdjustment

	return score
}

// getCapabilityRiskAdjustment returns multiplier based on capability risk
func (h *VerificationHandler) getCapabilityRiskAdjustment(capability string) float64 {
	riskLevels := map[string]float64{
		// Low risk (read-only)
		"read_database": 1.0,
		"read_file":     1.0,
		"query_api":     1.0,
		// Medium risk (modifications)
		"write_database": 0.8,
		"write_file":     0.8,
		"send_email":     0.8,
		"modify_config":  0.7,
		// High risk (destructive)
		"delete_data":     0.5,
		"delete_file":     0.5,
		"execute_command": 0.3,
		"admin_action":    0.3,
	}

	if adjustment, ok := riskLevels[capability]; ok {
		return adjustment
	}

	// Default: medium risk
	return 0.8
}

// isLowRiskCapability checks if a capability is considered low-risk (read-only, informational)
// Low-risk capabilities don't generate security alerts when approved by trust score alone
func isLowRiskCapability(capability string) bool {
	lowRiskCapabilities := map[string]bool{
		// Read-only database operations
		"db:read":   true,
		"file:read": true,
		"api:read":  true,
		// Demo-friendly capabilities (low and medium risk from demo_agent.py)
		"weather:check":   true,
		"products:search": true,
		"user:read":       true, // Medium in demo but really just a read
		"orders:read":     true, // Medium in demo but really just a read
		// General read operations
		"data:fetch": true,
		"items:list": true,
		"status:get": true,
		"search":     true,
		"lookup":     true,
		"view":       true,
		"read":       true,
		// Legacy format support
		"read_database": true,
		"read_file":     true,
		"query_api":     true,
	}
	return lowRiskCapabilities[capability]
}

// isDemoHighRiskCapability checks if this is a high-risk demo capability that should
// generate informational alerts (not security breach alerts) to demonstrate monitoring
func isDemoHighRiskCapability(capability string) bool {
	demoHighRisk := map[string]bool{
		"notification:send": true,
		"refund:process":    true,
		// Legacy format support
		"send_notification": true,
		"process_refund":    true,
	}
	return demoHighRisk[capability]
}

func normalizeVerificationStatus(status domain.VerificationEventStatus) string {
	switch status {
	case domain.VerificationEventStatusPending:
		return "pending"
	case domain.VerificationEventStatusSuccess:
		return "approved"
	case domain.VerificationEventStatusFailed:
		return "denied"
	default:
		return strings.ToLower(string(status))
	}
}

// determineVerificationStatus determines if action should be auto-approved
func (h *VerificationHandler) determineVerificationStatus(
	agent *domain.Agent,
	actionType string,
	trustScore float64,
) (status string, denialReason string) {
	// Minimum trust score thresholds
	const (
		MinTrustForLowRisk    = 0.3 // 30%
		MinTrustForMediumRisk = 0.5 // 50%
		MinTrustForHighRisk   = 0.7 // 70%
		MinTrustForCritical   = 0.9 // 90% - Critical actions require very high trust OR manual approval
	)

	// Define critical actions that ALWAYS require manual approval regardless of trust score
	criticalActions := map[string]bool{
		"delete_production_data": true,
		"drop_database":          true,
		"execute_shell_command":  true,
		"access_sensitive_data":  true,
		"modify_security_policy": true,
		"grant_admin_access":     true,
		"revoke_all_permissions": true,
		"export_all_data":        true,
		"system_shutdown":        true,
		"modify_authentication":  true,
	}

	// Define high-risk actions that require approval below certain trust thresholds
	highRiskActions := map[string]bool{
		"delete_data":        true,
		"delete_file":        true,
		"execute_command":    true,
		"admin_action":       true,
		"modify_permissions": true,
		"create_admin_user":  true,
		"access_audit_logs":  true,
		"modify_config":      true,
	}

	// ============================================================================
	// CRITICAL ACTION BLOCKING
	// These actions ALWAYS require manual admin approval regardless of trust score
	// ============================================================================
	// SECURITY: No debug logging to prevent information leakage
	if criticalActions[actionType] {
		return "pending", fmt.Sprintf("Critical action '%s' requires manual admin approval", actionType)
	}

	// ============================================================================
	// HIGH-RISK ACTION EVALUATION
	// High-risk actions with low trust score require manual approval
	// ============================================================================
	// SECURITY: No debug logging to prevent information leakage
	if highRiskActions[actionType] && trustScore < MinTrustForCritical {
		if trustScore < MinTrustForHighRisk {
			// Very low trust - deny outright
			return "denied", fmt.Sprintf("Trust score %.2f below required %.2f for high-risk action %s", trustScore, MinTrustForHighRisk, actionType)
		}
		// Medium-high trust but not high enough for auto-approval - require manual review
		return "pending", fmt.Sprintf("High-risk action '%s' with trust score %.2f requires admin review (auto-approve threshold: %.2f)", actionType, trustScore, MinTrustForCritical)
	}

	// ============================================================================
	// STANDARD ACTION EVALUATION
	// Normal actions evaluated purely on trust score thresholds
	// ============================================================================
	var requiredTrust float64
	switch actionType {
	// Low-risk actions: read-only, informational, no side effects
	case "read_database", "read_file", "query_api",
		"check_weather", "search_products", "get_user_profile", "query_orders",
		"fetch_data", "list_items", "get_status", "search", "lookup":
		requiredTrust = MinTrustForLowRisk
	// Demo high-risk actions: Allow at medium threshold for demo UX
	// These create info alerts but are auto-approved to show monitoring value
	case "send_notification", "process_refund":
		requiredTrust = MinTrustForMediumRisk
	// High-risk actions: destructive or privileged operations
	case "delete_data", "delete_file", "execute_command", "admin_action":
		requiredTrust = MinTrustForHighRisk
	// Medium-risk: default for unknown actions that may have side effects
	default:
		requiredTrust = MinTrustForMediumRisk
	}

	// Check if trust score meets requirement
	if trustScore < requiredTrust {
		return "denied", fmt.Sprintf("Trust score %.2f below required %.2f for action %s", trustScore, requiredTrust, actionType)
	}

	// Auto-approve
	return "approved", ""
}

// GetVerification retrieves verification status by ID (JWT route, org-scoped).
// @Summary Get verification status
// @Description Retrieve the status of a verification request by ID. Caller's org (from JWT)
// must match the event's organization; cross-org reads return 404 to avoid an existence oracle.
// @Tags verifications
// @Produce json
// @Param id path string true "Verification ID (UUID)"
// @Success 200 {object} VerificationResponse "Verification found"
// @Failure 400 {object} ErrorResponse "Invalid verification ID"
// @Failure 401 {object} ErrorResponse "Missing organization context"
// @Failure 404 {object} ErrorResponse "Verification not found or not visible to caller"
// @Failure 500 {object} ErrorResponse "Internal server error"
// @Router /api/v1/verifications/{id} [get]
func (h *VerificationHandler) GetVerification(c fiber.Ctx) error {
	vid, ok := parseVerificationIDParam(c)
	if !ok {
		return nil
	}

	callerOrgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "missing organization context",
		})
	}

	event, err := h.getVerificationEventService().GetVerificationEvent(c.Context(), vid)
	if err != nil || event == nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Verification not found or expired",
		})
	}

	// Defect #23: cross-org access returns 404, not 403, so the response does not
	// distinguish "exists but not yours" from "does not exist".
	if event.OrganizationID != callerOrgID {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Verification not found or expired",
		})
	}

	return h.writeVerificationResponse(c, event)
}

// GetVerificationSDK retrieves verification status via Ed25519 signature auth (SDK route,
// agent-scoped). Caller must own the event (event.AgentID == header agent ID).
//
// Required headers:
//   - X-AIM-Agent-ID: UUID of the calling agent (canonical lowercase form)
//   - X-AIM-Timestamp: Unix seconds (must be within -60s..+300s of server clock)
//   - X-AIM-Signature: base64 Ed25519 signature over the canonical message
//
// Canonical signed message (newline-separated, no trailing newline):
//
//	GET\n/api/v1/sdk-api/verifications/<id>\n<agent_id>\n<timestamp>
//
// SDK 1.22.0+ produces these headers; older clients receive 401.
//
// Replay window: the 5-minute past-skew permits the same captured signature to
// be replayed against the same verification ID by the same agent until ts+300s.
// This is intentional for now: the endpoint is an idempotent read of a single
// agent's own verification event, and the fire-and-forget expiration update is
// idempotent. Tightening to a single-use nonce/JTI cache is tracked as a
// follow-up; see the post-#160 TODO. Sigs cannot be cross-replayed: the
// canonical message includes the verification ID and the agent ID, both of
// which are verified server-side against the requested path and the agent's
// registered public key.
//
// @Summary Get verification status (SDK)
// @Tags verifications
// @Produce json
// @Param id path string true "Verification ID (UUID)"
// @Param X-AIM-Agent-ID header string true "Caller agent UUID"
// @Param X-AIM-Timestamp header string true "Unix seconds"
// @Param X-AIM-Signature header string true "Base64 Ed25519 signature"
// @Success 200 {object} VerificationResponse "Verification found"
// @Failure 400 {object} ErrorResponse "Invalid verification ID"
// @Failure 401 {object} ErrorResponse "Signature missing or invalid"
// @Failure 404 {object} ErrorResponse "Verification not found or not owned by caller"
// @Router /api/v1/sdk-api/verifications/{id} [get]
func (h *VerificationHandler) GetVerificationSDK(c fiber.Ctx) error {
	vid, ok := parseVerificationIDParam(c)
	if !ok {
		return nil
	}

	agentIDStr := c.Get("X-AIM-Agent-ID")
	tsStr := c.Get("X-AIM-Timestamp")
	sigStr := c.Get("X-AIM-Signature")
	if agentIDStr == "" || tsStr == "" || sigStr == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "missing X-AIM-Agent-ID, X-AIM-Timestamp, or X-AIM-Signature; SDK 1.22.0+ required",
		})
	}
	agentID, err := uuid.Parse(agentIDStr)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "invalid X-AIM-Agent-ID",
		})
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "invalid X-AIM-Timestamp",
		})
	}
	skew := time.Now().Unix() - ts
	if skew < -60 || skew > 300 {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "X-AIM-Timestamp outside acceptable window",
		})
	}

	sigBytes, err := base64.StdEncoding.DecodeString(sigStr)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "invalid signature encoding",
		})
	}

	canonical := fmt.Sprintf("GET\n/api/v1/sdk-api/verifications/%s\n%s\n%d",
		vid.String(), agentID.String(), ts)

	// Only the agent's registered key is read before the signature verifies. An unknown
	// agent, an agent with no registered key and a registered key that does not decode
	// get the one refusal, so this answer tells a caller who holds only an agent id
	// nothing about that agent.
	verified, err := agentauth.KeySet(c.Context(), h.getAgentService(), agentID).
		VerifyEd25519("", []byte(canonical), sigBytes)
	if err != nil {
		if errors.Is(err, agentauth.ErrKeyNotRecognized) {
			return c.Status(fiber.StatusUnauthorized).JSON(agentauth.KeyNotRecognizedBody())
		}
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "signature verification failed",
		})
	}

	// SECURITY: an agent in hybrid mode is authenticated only by an Ed25519 and an
	// ML-DSA signature together, and this read is signed with Ed25519 alone. Read after
	// the signature verified and before the status, as in the signature middlewares.
	if agentauth.RequiresHybrid(verified) {
		return c.Status(fiber.StatusUnauthorized).JSON(agentauth.HybridRequiredBody(ed25519AloneHybridRequiredMessage))
	}

	// Revocation: a revoked or suspended agent stops reading its own verification
	// events, as it stops on every other signed route. After the signature verifies, so
	// the status this names reaches only a caller holding the agent's key.
	agent := agentauth.LoadVerifiedAgent(verified)
	if !domain.AgentStatusPermitsAuth(agent.Status) {
		return c.Status(fiber.StatusUnauthorized).JSON(agentauth.StatusDeniedBody(agent.Status))
	}
	metrics.RecordAgentRequestAuthenticated(metrics.AgentRequestSchemeVerificationRead, c.Get("User-Agent"))

	event, err := h.getVerificationEventService().GetVerificationEvent(c.Context(), vid)
	if err != nil || event == nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Verification not found or expired",
		})
	}

	// Defect #23: caller must own the event. 404 (not 403) so the response does
	// not distinguish "exists but not yours" from "does not exist".
	if event.AgentID == nil || *event.AgentID != agentID {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Verification not found or expired",
		})
	}

	return h.writeVerificationResponse(c, event)
}

// parseVerificationIDParam parses :id; on failure, writes a 400 and returns ok=false
// so the caller can `return nil` immediately.
func parseVerificationIDParam(c fiber.Ctx) (uuid.UUID, bool) {
	return parseVerificationIDText(c, c.Params("id"))
}

// parseVerificationIDText parses the text a handler read from :id; on failure,
// writes the same 400 as parseVerificationIDParam and returns ok=false. The
// handler reads the path parameter itself and hands the text here.
func parseVerificationIDText(c fiber.Ctx, idStr string) (uuid.UUID, bool) {
	if idStr == "" {
		_ = c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "verificationId is required",
		})
		return uuid.Nil, false
	}
	vid, err := uuid.Parse(idStr)
	if err != nil {
		_ = c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid verificationId format",
		})
		return uuid.Nil, false
	}
	return vid, true
}

// writeVerificationResponse builds and writes the VerificationResponse for an event.
// Shared by GetVerification (JWT) and GetVerificationSDK. Includes the auto-expire
// fire-and-forget update.
func (h *VerificationHandler) writeVerificationResponse(c fiber.Ctx, event *domain.VerificationEvent) error {
	enforcementMode := "monitoring"
	if orgRepoForEvent := h.getOrgRepo(); orgRepoForEvent != nil {
		if org, err := orgRepoForEvent.GetByID(event.OrganizationID); err == nil && org != nil {
			enforcementMode = string(org.EnforcementMode)
		}
	}

	response := VerificationResponse{
		ID:              event.ID.String(),
		TrustScore:      event.TrustScore,
		EnforcementMode: enforcementMode,
	}

	var expiresAt time.Time
	if event.Result != nil && *event.Result == domain.VerificationResultVerified {
		expiresAt = event.CreatedAt.Add(24 * time.Hour)
	} else {
		expiresAt = event.CreatedAt.Add(domain.PendingVerificationWindow)
	}

	isExpired := time.Now().After(expiresAt)
	verifSvc := h.getVerificationEventService()
	if isExpired && event.Result != nil && *event.Result != domain.VerificationResultExpired && *event.Result != domain.VerificationResultDenied {
		go func() {
			expiredResult := domain.VerificationResultExpired
			reason := "Access expired automatically after time limit"
			_ = verifSvc.UpdateVerificationResult(
				context.Background(),
				event.ID,
				expiredResult,
				&reason,
				map[string]interface{}{
					"expiredAt":        time.Now().Format(time.RFC3339),
					"originalResult":   string(*event.Result),
					"expirationReason": "automatic_time_limit",
				},
			)
		}()
	}

	if isExpired {
		response.Status = "expired"
		response.ExpiresAt = expiresAt
	} else if event.Result != nil {
		switch *event.Result {
		case domain.VerificationResultVerified:
			response.Status = "approved"
			response.ApprovedBy = "system"
			response.ExpiresAt = expiresAt
		case domain.VerificationResultDenied:
			response.Status = "denied"
			if event.ErrorReason != nil {
				response.DenialReason = *event.ErrorReason
			}
		case domain.VerificationResultExpired:
			response.Status = "expired"
			response.ExpiresAt = expiresAt
		default:
			response.Status = "pending"
			response.ExpiresAt = expiresAt
		}
	} else {
		response.Status = "pending"
		response.ExpiresAt = expiresAt
	}

	return c.Status(fiber.StatusOK).JSON(response)
}

// SubmitVerificationResult refuses every caller.
//
// SECURITY: `result` and
// `status` are the authorization-decision channel. Their only legitimate writers
// are CreateVerification, ApproveVerification, DenyVerification and the expiry
// job. This endpoint was the execution-outcome channel writing into that column
// pair, so an agent reporting its own action as "success" set result='verified',
// which writeVerificationResponse projects to the SDK as status:"approved",
// approvedBy:"system" (:1126-1131) and the SDK executes on. The party whose
// action is pending approval is handed the verification ID by CreateVerification
// itself, so this was self-approval.
//
// Authentication does not fix that: in the primary scenario the attacker IS the
// owning agent and holds its own signing key, so a correctly-signed request from
// the legitimate owner must still be refused. Both chiefs independently ruled
// that the guarantee must hold BY CONSTRUCTION rather than by evaluation — the
// call to UpdateVerificationResult is deleted from this handler, not guarded, so
// `grep -n 'UpdateVerificationResult(' verification_handler.go` proves it in one
// command instead of a reviewer having to reason about guard coverage across two
// authentication middlewares and a future mount.
//
// The execution outcome gets its own CHECK-constrained columns in Stage 2
// (the execution-outcome follow-up, which adds them by migration).
// Until then this endpoint accepts nothing from anyone. Losing the telemetry is
// a net improvement, not a regression: every caller reaches this route after the
// authorization decision and after execution, and what it currently records is
// an overwrite of that decision.
//
// 403 with a distinct machine-readable code, deliberately NOT 404: 404 collides
// with the "Verification not found or update failed" body this handler used to
// emit, which would make a refusal indistinguishable from the pre-fix behaviour
// and hide the degradation. There is no existence oracle to protect because no
// lookup happens. 410 was considered and not used: the follow-up restores a
// write channel here, and 410 asserts a condition "likely to be permanent".
//
// @Summary Submit verification result (withdrawn)
// @Description Withdrawn in Stage 1. Returns 403 for every caller; the execution-outcome channel moves to its own columns in Stage 2.
// @Tags verifications
// @Produce json
// @Param id path string true "Verification ID (UUID)"
// @Failure 403 {object} ErrorResponse "Endpoint withdrawn"
// @Router /api/v1/sdk-api/verifications/{id}/result [post]
func (h *VerificationHandler) SubmitVerificationResult(c fiber.Ctx) error {
	return c.Status(fiber.StatusForbidden).JSON(withReasonCode(fiber.Map{
		"error": "verification result reporting is not accepted on this endpoint; " +
			"result and status are the authorization-decision channel",
	}, ExecutionOutcomeNotAcceptedCode))
}

// Machine-readable reasons the SDK write endpoints refuse with.
const (
	// ExecutionOutcomeNotAcceptedCode: SubmitVerificationResult refuses every caller.
	ExecutionOutcomeNotAcceptedCode = "executionOutcomeNotAccepted"
	// EnforcementModeUnavailableCode: UpdateExecutionStatus cannot read the organization's enforcement mode.
	EnforcementModeUnavailableCode = "enforcementModeUnavailable"
)

// determineAlertSeverity is the severity of the alert for an action. riskLevel
// is the server's level for the action, and when it is one of the known words
// it decides the severity. Otherwise the severity comes from the action type's
// patterns, and a risk_level in the request's context can raise it and never
// lowers it.
func (h *VerificationHandler) determineAlertSeverity(actionType string, context map[string]interface{}, riskLevel string) domain.AlertSeverity {
	// 1. The server's risk level
	if severity, ok := alertSeverityForRiskWord(riskLevel); ok {
		return severity
	}

	// 2. The action type's patterns, raised by the context's risk_level
	severity := alertSeverityForActionType(actionType)
	if contextRiskLevel, ok := context["risk_level"].(string); ok {
		if named, ok := alertSeverityForRiskWord(contextRiskLevel); ok {
			namedRank, _ := domain.AlertSeverityRank(named)
			rank, _ := domain.AlertSeverityRank(severity)
			if namedRank > rank {
				severity = named
			}
		}
	}
	return severity
}

// alertSeverityForRiskWord maps a risk level word to an alert severity, and
// reports false for a word it does not know.
func alertSeverityForRiskWord(word string) (domain.AlertSeverity, bool) {
	switch strings.ToLower(strings.TrimSpace(word)) {
	case "critical":
		return domain.AlertSeverityCritical, true
	case "high":
		return domain.AlertSeverityHigh, true
	case "medium", "warning":
		return domain.AlertSeverityWarning, true
	case "low", "info":
		return domain.AlertSeverityInfo, true
	}
	return "", false
}

// alertSeverityForActionType is the severity the action type's name gives.
func alertSeverityForActionType(actionType string) domain.AlertSeverity {
	actionLower := strings.ToLower(actionType)

	// CRITICAL: Destructive operations, system access, credential operations
	criticalPatterns := []string{
		"delete", "drop", "truncate", "destroy", "remove",
		"admin", "root", "sudo", "execute", "exec", "run",
		"credential", "password", "secret", "key", "token",
		"privilege", "permission", "grant", "revoke",
		"system", "kernel", "process",
	}
	for _, pattern := range criticalPatterns {
		if strings.Contains(actionLower, pattern) {
			return domain.AlertSeverityCritical
		}
	}

	// HIGH: Write operations, modifications, sensitive data access
	highPatterns := []string{
		"write", "update", "modify", "edit", "change", "alter",
		"create", "insert", "add", "post", "put", "patch",
		"payment", "transaction", "financial", "billing",
		"user", "account", "profile",
		"config", "setting", "configuration",
	}
	for _, pattern := range highPatterns {
		if strings.Contains(actionLower, pattern) {
			return domain.AlertSeverityHigh
		}
	}

	// WARNING: Read operations on sensitive data
	warningPatterns := []string{
		"read", "get", "fetch", "retrieve", "query", "search",
		"list", "view", "show", "display",
		"download", "export",
	}
	for _, pattern := range warningPatterns {
		if strings.Contains(actionLower, pattern) {
			return domain.AlertSeverityWarning
		}
	}

	// INFO: Everything else (monitoring, logging, etc.)
	return domain.AlertSeverityInfo
}

// calculateVerificationConfidence calculates confidence score for verification events
// Returns a value between 0.0 and 1.0 based on multiple factors
func (h *VerificationHandler) calculateVerificationConfidence(agent *domain.Agent, status string, signatureVerified bool, publicKeyMatched bool) float64 {
	confidence := 0.0

	// Base confidence from successful verification steps (60% of total)
	if signatureVerified {
		confidence += 0.30 // Cryptographic signature verified
	}
	if publicKeyMatched {
		confidence += 0.30 // Public key matches registered key
	}

	// Agent status contributes to confidence (20% of total)
	switch agent.Status {
	case domain.AgentStatusVerified:
		confidence += 0.20 // Fully verified agent
	case domain.AgentStatusPending:
		confidence += 0.10 // Pending verification
	default:
		confidence += 0.0 // Suspended/revoked agents get no confidence bonus
	}

	// Trust score contributes to confidence (20% of total)
	// Trust score is stored as 0-1 in database (e.g., 0.88 = 88%)
	trustScoreContribution := agent.TrustScore * 0.20
	confidence += trustScoreContribution

	// Final verification status can reduce confidence
	if status == "denied" {
		confidence *= 0.5 // Reduce confidence by half for denied requests
	}

	// Ensure confidence is between 0.0 and 1.0
	if confidence < 0.0 {
		confidence = 0.0
	}
	if confidence > 1.0 {
		confidence = 1.0
	}

	return confidence
}

// ============================================================================
// ADMIN VERIFICATION APPROVAL ENDPOINTS
// These enable the require_approval decorator in the SDK
// ============================================================================

// PendingVerificationResponse represents a pending verification for admin review.
// ServerReason is the reason the server did not allow the request, as stored
// when the request became pending; it is empty when the event holds none.
type PendingVerificationResponse struct {
	ID           string                 `json:"id"`
	AgentID      string                 `json:"agentId"`
	AgentName    string                 `json:"agentName"`
	ActionType   string                 `json:"capability"`
	Resource     string                 `json:"resource"`
	Context      map[string]interface{} `json:"context"`
	RiskLevel    string                 `json:"riskLevel"`
	TrustScore   float64                `json:"trustScore"`
	Status       string                 `json:"status"`
	ServerReason string                 `json:"serverReason"`
	RequestedAt  time.Time              `json:"requestedAt"`
	ExpiresAt    time.Time              `json:"expiresAt"`
}

// storedRiskLevel is the risk level the server stored in a verification
// event's metadata under riskLevel when it recorded the request. An event
// without the member, or with a value that is not low, medium, high or
// critical, is medium. The request's context is not read.
func storedRiskLevel(event *domain.VerificationEvent) string {
	if event != nil && event.Metadata != nil {
		if level, ok := event.Metadata["riskLevel"].(string); ok {
			switch level {
			case domain.RiskLevelLow, domain.RiskLevelMedium, domain.RiskLevelHigh, domain.RiskLevelCritical:
				return level
			}
		}
	}
	return domain.DefaultRiskLevel
}

type PendingVerificationListResponse struct {
	Verifications []PendingVerificationResponse `json:"verifications"`
	Pagination    struct {
		Page       int `json:"page"`
		PageSize   int `json:"pageSize"`
		Total      int `json:"total"`
		TotalPages int `json:"totalPages"`
	} `json:"pagination"`
	StatusCounts domain.VerificationStatusCounts `json:"statusCounts"`
}

// ListPendingVerifications returns all pending verifications awaiting admin approval
// @Summary List pending verifications
// @Description Get all verification requests awaiting admin approval. Each request stored as pending carries serverReason, the reason the server did not allow it; serverReason is empty on an event that holds none. riskLevel is the level the server stored when it recorded the request, and medium for an event that holds none; it is not read from the request's context.
// @Tags admin,verifications
// @Produce json
// @Success 200 {array} PendingVerificationResponse "List of pending verifications"
// @Failure 401 {object} ErrorResponse "Unauthorized"
// @Failure 500 {object} ErrorResponse "Internal server error"
// @Router /api/v1/admin/verifications/pending [get]
func (h *VerificationHandler) ListPendingVerifications(c fiber.Ctx) error {
	// Get organization ID from context (set by auth middleware)
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Organization context not found",
		})
	}

	pageParam := c.Query("page", "1")
	pageSizeParam := c.Query("page_size", "10")
	page, err := strconv.Atoi(pageParam)
	if err != nil || page < 1 {
		page = 1
	}
	pageSize, err := strconv.Atoi(pageSizeParam)
	if err != nil || pageSize <= 0 {
		pageSize = 10
	}
	if pageSize > 100 {
		pageSize = 100
	}

	status := c.Query("status", "pending")
	risk := c.Query("risk", "all")
	search := c.Query("search", "")
	searchField := c.Query("search_field", "all")

	// risk and search reach the search statement as text parameters, and
	// status and search_field are compared with fixed words; a value of any of
	// them that is not text is refused the same way. The check reads the values
	// as sent: strings.ToLower turns a byte that is not UTF-8 into U+FFFD.
	for _, param := range []struct{ name, value string }{
		{"status", status},
		{"risk", risk},
		{"search", search},
		{"search_field", searchField},
	} {
		if queryTextError(param.name, param.value) != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": queryTextMessage(param.name)})
		}
	}
	status = strings.ToLower(status)
	risk = strings.ToLower(risk)
	searchField = strings.ToLower(searchField)

	params := domain.VerificationQueryParams{
		Status:      status,
		RiskLevel:   risk,
		Search:      search,
		SearchField: searchField,
		Limit:       pageSize,
		Offset:      (page - 1) * pageSize,
	}

	events, total, counts, err := h.getVerificationEventService().SearchVerifications(c.Context(), orgID, params)
	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	totalPages := 1
	if pageSize > 0 {
		totalPages = int(math.Ceil(float64(total) / float64(pageSize)))
		if totalPages == 0 {
			totalPages = 1
		}
	}

	// Prefetch names for events that lack an inline initiator/agent name in
	// one bulk query, instead of one GetAgent call per event.
	agentNameByID := make(map[uuid.UUID]string)
	missingNameIDs := make([]uuid.UUID, 0)
	seenAgentID := make(map[uuid.UUID]bool)
	for _, event := range events {
		hasInlineName := (event.InitiatorName != nil && *event.InitiatorName != "") ||
			(event.AgentName != nil && *event.AgentName != "")
		if !hasInlineName && event.AgentID != nil && !seenAgentID[*event.AgentID] {
			seenAgentID[*event.AgentID] = true
			missingNameIDs = append(missingNameIDs, *event.AgentID)
		}
	}
	if len(missingNameIDs) > 0 {
		// Log error but don't fail - names degrade to empty, same as the
		// old per-event lookup which left the name blank on error.
		// orgID is the caller's, already resolved above and used to scope the search that
		// produced these events, so the name lookup is scoped to the same organization.
		if agents, err := h.getAgentService().GetAgentsByIDs(c.Context(), orgID, missingNameIDs); err == nil {
			for _, agent := range agents {
				name := agent.DisplayName
				if name == "" {
					name = agent.Name
				}
				agentNameByID[agent.ID] = name
			}
		}
	}

	// One reading of the server's clock decides, for every row of this answer,
	// whether a pending event is still inside its window.
	listedAt := time.Now()

	responseItems := make([]PendingVerificationResponse, 0)
	for _, event := range events {
		// Get agent name with fallbacks
		agentName := ""
		if event.InitiatorName != nil && *event.InitiatorName != "" {
			agentName = *event.InitiatorName
		} else if event.AgentName != nil && *event.AgentName != "" {
			agentName = *event.AgentName
		}

		// If still no name, use the bulk-prefetched name
		if agentName == "" && event.AgentID != nil {
			agentName = agentNameByID[*event.AgentID]
		}

		actionType := ""
		if event.Action != nil {
			actionType = *event.Action
		}

		resource := ""
		if event.ResourceType != nil {
			resource = *event.ResourceType
		}

		riskLevel := storedRiskLevel(event)

		// Get trust score with fallback to metadata
		trustScore := event.TrustScore
		if trustScore == 0 && event.Metadata != nil {
			if ts, ok := event.Metadata["trustScore"].(float64); ok {
				trustScore = ts
			}
		}

		agentIDStr := ""
		if event.AgentID != nil {
			agentIDStr = event.AgentID.String()
		}

		displayStatus := listedVerificationStatus(event, listedAt)

		responseItems = append(responseItems, PendingVerificationResponse{
			ID:           event.ID.String(),
			AgentID:      agentIDStr,
			AgentName:    agentName,
			ActionType:   actionType,
			Resource:     resource,
			Context:      event.Metadata,
			RiskLevel:    riskLevel,
			TrustScore:   trustScore, // Use computed trustScore with fallback
			Status:       displayStatus,
			ServerReason: pendingServerReason(event),
			RequestedAt:  event.CreatedAt,
			ExpiresAt:    event.CreatedAt.Add(domain.PendingVerificationWindow),
		})
	}

	var statusCounts domain.VerificationStatusCounts
	if counts != nil {
		statusCounts = *counts
	}

	payload := PendingVerificationListResponse{
		Verifications: responseItems,
		StatusCounts:  statusCounts,
	}
	payload.Pagination.Page = page
	payload.Pagination.PageSize = pageSize
	payload.Pagination.Total = total
	payload.Pagination.TotalPages = totalPages

	return c.Status(fiber.StatusOK).JSON(payload)
}

// pendingServerReason is the reason the server did not allow the request of an
// event stored as pending, as decideAndRecord stored it, or "" when the event
// holds none (an event written before the reason was kept).
//
// Only an event stored as pending is read. decideAndRecord is the one writer
// of a pending event and builds its metadata itself; the metadata of an event
// with another status may hold members an agent sent (LogCapabilityResult
// stores the agent's own result object there), and those are not the server's
// reason.
func pendingServerReason(event *domain.VerificationEvent) string {
	if event.Status != domain.VerificationEventStatusPending || event.Metadata == nil {
		return ""
	}
	reason, _ := event.Metadata[pendingServerReasonKey].(string)
	return reason
}

// listedVerificationStatus is the status the admin list reports for one event
// at the time now.
//
// An event stored as expired is "expired", and so is an event still stored as
// pending that was created domain.PendingVerificationWindow or longer before
// now: the list says what a decision on the row would be told, so the page can
// offer Approve and Deny on a "pending" row only. Any other event shows the
// display status stored in its metadata, or the status column when the metadata
// holds none.
func listedVerificationStatus(event *domain.VerificationEvent, now time.Time) string {
	if event.Result != nil && *event.Result == domain.VerificationResultExpired {
		return "expired"
	}
	if event.Status == domain.VerificationEventStatusPending && event.Result == nil &&
		!now.Before(event.CreatedAt.Add(domain.PendingVerificationWindow)) {
		return "expired"
	}
	if event.Metadata != nil {
		if ds, ok := event.Metadata["displayStatus"].(string); ok && ds != "" {
			return ds
		}
	}
	return normalizeVerificationStatus(event.Status)
}

// ApproveVerificationRequest represents the request body for approving a verification
type ApproveVerificationRequest struct {
	Reason string `json:"reason,omitempty"`
}

// verificationAlreadyDecidedCode is the machine-readable reason on the 409 that
// ApproveVerification and DenyVerification answer for an event that is no
// longer pending.
const verificationAlreadyDecidedCode = "verification_already_decided"

// verificationExpiredCode is the machine-readable reason on the 409 that
// ApproveVerification and DenyVerification answer for an event that is still
// pending but past domain.PendingVerificationWindow.
const verificationExpiredCode = "verification_expired"

// respondVerificationDecisionRefused writes the answer for a decision the service refused.
// An event that is no longer pending is a 409 that says so. A pending event
// past its window is a 409 with a code of its own, which tells the admin the
// agent has to ask again. An event the statement did not find in the
// organization is the same 404 as a missing one.
func respondVerificationDecisionRefused(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, domain.ErrVerificationEventExpired):
		return c.Status(fiber.StatusConflict).JSON(withReasonCode(fiber.Map{
			"error": "Verification request expired before it was decided; the agent must ask again",
		}, verificationExpiredCode))
	case errors.Is(err, domain.ErrVerificationEventNotPending):
		return c.Status(fiber.StatusConflict).JSON(withReasonCode(fiber.Map{
			"error": "Verification was already decided; a decided, expired or completed verification cannot be approved or denied",
		}, verificationAlreadyDecidedCode))
	case errors.Is(err, domain.ErrVerificationEventNotFound):
		respondResourceNotFound(c)
		return nil
	}
	return respondServerError(c, fiber.StatusInternalServerError, err)
}

// ApproveVerification approves a pending verification request of the caller's
// organization.
//
// The event is loaded and held to the caller's organization before anything is
// written. The write itself names the organization, the pending state and the
// pending window, so an event that was already decided stays as it is and the
// answer is 409, and a pending event past domain.PendingVerificationWindow
// stays as it is and the answer is 409 with the code verification_expired. The
// approver's fields are merged into the event's metadata, and the audit row is
// written for the organization that owns the event.
// @Summary Approve verification
// @Description Approve a pending verification request of the caller's organization, inside its one-hour window, allowing the agent action to proceed
// @Tags admin,verifications
// @Accept json
// @Produce json
// @Param id path string true "Verification ID (UUID)"
// @Param request body ApproveVerificationRequest false "Approval details"
// @Success 200 {object} map[string]interface{} "Verification approved"
// @Failure 400 {object} ErrorResponse "Invalid request"
// @Failure 404 {object} ErrorResponse "Verification not found in the caller's organization"
// @Failure 409 {object} ErrorResponse "Verification was already decided (code verification_already_decided), or is pending but past its one-hour window (code verification_expired)"
// @Failure 500 {object} ErrorResponse "Internal server error"
// @Router /api/v1/admin/verifications/{id}/approve [post]
func (h *VerificationHandler) ApproveVerification(c fiber.Ctx) error {
	vid, ok := parseVerificationIDText(c, c.Params("id"))
	if !ok {
		return nil // helper already wrote the 400
	}

	// Parse optional request body
	var req ApproveVerificationRequest
	_ = c.Bind().JSON(&req) // Ignore error - body is optional

	// Load the event and hold it to the caller's organization before any write.
	// An id that names no event and an id that names an event of another
	// organization get the same 404 with the same body, so the route does not
	// say which ids exist.
	callerOrgID, _ := c.Locals("organization_id").(uuid.UUID)
	event := LoadOwned(c,
		func(id uuid.UUID) (*domain.VerificationEvent, error) {
			return h.getVerificationEventService().GetVerificationEvent(c.Context(), id)
		},
		vid, callerOrgID,
		func(e *domain.VerificationEvent) uuid.UUID { return e.OrganizationID },
	)
	if event == nil {
		return nil // helper already wrote the 404
	}

	// Get admin user info from context
	userID, _ := c.Locals("user_id").(uuid.UUID)
	userName := "admin"
	if name, ok := c.Locals("user_name").(string); ok {
		userName = name
	}

	approvedAt := time.Now().Format(time.RFC3339)
	fields := map[string]interface{}{
		"approvedBy":     userName,
		"approvedById":   userID.String(),
		"approvedAt":     approvedAt,
		"approvalReason": req.Reason,
		"manualApproval": true,
	}

	if err := h.getVerificationEventService().DecideVerification(
		c.Context(), event.ID, event.OrganizationID, domain.VerificationResultVerified, nil, fields,
	); err != nil {
		return respondVerificationDecisionRefused(c, err)
	}

	// The audit row belongs to the organization that owns the event.
	auditEntry := &domain.AuditLog{
		ID:             uuid.New(),
		OrganizationID: event.OrganizationID,
		UserID:         &userID,
		Action:         domain.AuditActionUpdate,
		ResourceType:   "verification",
		ResourceID:     event.ID,
		IPAddress:      c.IP(),
		UserAgent:      c.Get("User-Agent"),
		Metadata: map[string]interface{}{
			"action":         "approve_verification",
			"verificationId": event.ID.String(),
			"approvalReason": req.Reason,
		},
		Timestamp: time.Now(),
	}
	_ = h.getAuditService().Log(c.Context(), auditEntry)

	// SECURITY: No logging of approval events to prevent information leakage

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"id":         event.ID.String(),
		"status":     "approved",
		"approvedBy": userName,
		"approvedAt": approvedAt,
		"message":    "Verification approved - agent action can now proceed",
	})
}

// DenyVerificationRequest represents the request body for denying a verification
type DenyVerificationRequest struct {
	Reason string `json:"reason" validate:"required"`
}

// DenyVerification denies a pending verification request of the caller's
// organization. It holds the event to the caller's organization, to the
// pending state and to the pending window the way ApproveVerification does.
// @Summary Deny verification
// @Description Deny a pending verification request of the caller's organization, inside its one-hour window, blocking the agent action
// @Tags admin,verifications
// @Accept json
// @Produce json
// @Param id path string true "Verification ID (UUID)"
// @Param request body DenyVerificationRequest true "Denial details"
// @Success 200 {object} map[string]interface{} "Verification denied"
// @Failure 400 {object} ErrorResponse "Invalid request"
// @Failure 404 {object} ErrorResponse "Verification not found in the caller's organization"
// @Failure 409 {object} ErrorResponse "Verification was already decided (code verification_already_decided), or is pending but past its one-hour window (code verification_expired)"
// @Failure 500 {object} ErrorResponse "Internal server error"
// @Router /api/v1/admin/verifications/{id}/deny [post]
func (h *VerificationHandler) DenyVerification(c fiber.Ctx) error {
	vid, ok := parseVerificationIDText(c, c.Params("id"))
	if !ok {
		return nil // helper already wrote the 400
	}

	// Parse request body
	var req DenyVerificationRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	if req.Reason == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "reason is required when denying a verification",
		})
	}

	// Load the event and hold it to the caller's organization before any write.
	// An id that names no event and an id that names an event of another
	// organization get the same 404 with the same body, so the route does not
	// say which ids exist.
	callerOrgID, _ := c.Locals("organization_id").(uuid.UUID)
	event := LoadOwned(c,
		func(id uuid.UUID) (*domain.VerificationEvent, error) {
			return h.getVerificationEventService().GetVerificationEvent(c.Context(), id)
		},
		vid, callerOrgID,
		func(e *domain.VerificationEvent) uuid.UUID { return e.OrganizationID },
	)
	if event == nil {
		return nil // helper already wrote the 404
	}

	// Get admin user info from context
	userID, _ := c.Locals("user_id").(uuid.UUID)
	userName := "admin"
	if name, ok := c.Locals("user_name").(string); ok {
		userName = name
	}

	deniedAt := time.Now().Format(time.RFC3339)
	fields := map[string]interface{}{
		"deniedBy":     userName,
		"deniedById":   userID.String(),
		"deniedAt":     deniedAt,
		"denialReason": req.Reason,
		"manualDenial": true,
	}

	if err := h.getVerificationEventService().DecideVerification(
		c.Context(), event.ID, event.OrganizationID, domain.VerificationResultDenied, &req.Reason, fields,
	); err != nil {
		return respondVerificationDecisionRefused(c, err)
	}

	// The audit row belongs to the organization that owns the event.
	auditEntry := &domain.AuditLog{
		ID:             uuid.New(),
		OrganizationID: event.OrganizationID,
		UserID:         &userID,
		Action:         domain.AuditActionUpdate,
		ResourceType:   "verification",
		ResourceID:     event.ID,
		IPAddress:      c.IP(),
		UserAgent:      c.Get("User-Agent"),
		Metadata: map[string]interface{}{
			"action":         "deny_verification",
			"verificationId": event.ID.String(),
			"denialReason":   req.Reason,
		},
		Timestamp: time.Now(),
	}
	_ = h.getAuditService().Log(c.Context(), auditEntry)

	// SECURITY: No logging of denial events to prevent information leakage

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"id":           event.ID.String(),
		"status":       "denied",
		"deniedBy":     userName,
		"deniedAt":     deniedAt,
		"denialReason": req.Reason,
		"message":      "Verification denied - agent action blocked",
	})
}

// ============================================================================
// SDK EXECUTION STATUS REPORTING
// Allows the SDK to report whether a function was actually executed after verification
// ============================================================================

// UpdateExecutionStatusRequest represents the request body for reporting execution status.
//
// SECURITY: there is deliberately no StrictMode field. Strict mode is OUR
// configuration, not the reporting agent's to assert. An agent supplying
// {"executed":false,"strictMode":true} stored the inputs from which
// apps/web/components/alerts/alert-detail-panel.tsx derives its enforcement
// text, including the string "Action BLOCKED (strict mode enforced)".
//
// Measured, so the record is accurate rather than dramatic: those four columns
// are WRITE-ONLY in this backend today. No SELECT in
// verification_event_repository.go lists them and nothing populates
// domain.VerificationEvent.Executed, so the panel's `executed !== undefined`
// guard never passes and the forged text does not currently reach an operator.
// The forgery is stored and latent, not rendered: it renders the moment anyone
// adds these columns to a read query, which is a one-line change with no reason
// to look dangerous. That is why this is fixed at the write rather than left to
// the reader.
//
// It is now derived server-side from the event's organization. Do not
// reintroduce the field; UpdateExecutionStatus ignores anything sent under that
// name and a guard test pins its absence.
//
// CAVEAT, recorded rather than silently absorbed: migration 053 documents
// strict_mode as "whether the SDK was in strict mode when verification was
// requested". This now stores the ORGANIZATION's mode at report time. Those can
// differ — sdk/python/aim_sdk/decorators.py lets AIM_STRICT_MODE override the
// backend mode locally — and rows written before this change carry the old,
// agent-asserted meaning with no discriminator column to tell them apart.
// Reconciling the column comment and labelling rows by provenance belongs to the
// execution-outcome unit that adds the dedicated columns.
type UpdateExecutionStatusRequest struct {
	Executed       bool    `json:"executed"`                 // Whether the function was executed
	ExecutedAt     string  `json:"executedAt"`               // Timestamp of execution (RFC3339)
	ExecutionError *string `json:"executionError,omitempty"` // Error message if execution failed
}

// UpdateExecutionStatus reports the SDK execution status for a verification event
// @Summary Report SDK execution status
// @Description SDK reports whether the decorated function was actually executed after verification
// @Tags sdk-api,verifications
// @Accept json
// @Produce json
// @Param id path string true "Verification ID (UUID)"
// @Param request body UpdateExecutionStatusRequest true "Execution status"
// @Success 200 {object} map[string]interface{} "Status recorded"
// @Failure 400 {object} ErrorResponse "Invalid request"
// @Failure 404 {object} ErrorResponse "Verification not found"
// @Failure 500 {object} ErrorResponse "Internal server error"
// @Router /api/v1/sdk-api/verifications/{id}/execution-status [post]
func (h *VerificationHandler) UpdateExecutionStatus(c fiber.Ctx) error {
	// SECURITY: the sdkAPI group authenticates *an* agent — and, through its JWT
	// fall-through (pqc_agent_auth.go:39-41, :50-52), a human user of any
	// organization. Neither establishes that this caller owns this event. The
	// principal gate fires before any database read so a non-agent caller gets no
	// existence signal for an ID it guessed.
	callerAgentID := CallerAgentID(c)
	if callerAgentID == uuid.Nil {
		respondResourceNotFound(c)
		return nil
	}

	vid, ok := parseVerificationIDParam(c)
	if !ok {
		return nil // helper already wrote the 400
	}

	// Ownership: mirrors GetVerificationSDK:1050-1053. 404 on every failure path,
	// never 403, so "exists but not yours" is indistinguishable from "does not
	// exist" and the route cannot be used to enumerate other agents' events.
	event := LoadOwnedByAgent(c,
		func(id uuid.UUID) (*domain.VerificationEvent, error) {
			return h.getVerificationEventService().GetVerificationEvent(c.Context(), id)
		},
		vid, callerAgentID,
		func(e *domain.VerificationEvent) *uuid.UUID { return e.AgentID },
	)
	if event == nil {
		return nil // helper already wrote the 404
	}

	// Parse request body
	var req UpdateExecutionStatusRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// SECURITY: strict mode is derived from the event's organization, never from
	// the request body. The reporting agent is the party being audited; letting it
	// assert what our enforcement configuration was let it forge the operator-facing
	// "Action BLOCKED (strict mode enforced)" string. Same lookup as
	// writeVerificationResponse:1083-1088. Caveat: this reflects the organization's
	// mode at report time, not at decision time.
	//
	// If the mode cannot be established we record NOTHING, rather than defaulting.
	// strict_mode is rendered to an operator as a statement about OUR configuration,
	// so an unknown must not be coerced into one of the two labels: writing `false`
	// on a lookup failure would print "enforcement mode: monitoring" for what may
	// have been a strict organization, which is the same class of false claim this
	// change exists to remove — merely in the quieter direction. Losing one
	// post-execution telemetry row is the cheaper error. writeVerificationResponse
	// defaults to "monitoring" on the same failure, but that value is transient
	// response data, not a persisted record an incident is later reconstructed from.
	orgRepo := h.getOrgRepo()
	if orgRepo == nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(withReasonCode(fiber.Map{
			"error": "cannot determine organization enforcement mode; execution status not recorded",
		}, EnforcementModeUnavailableCode))
	}
	org, err := orgRepo.GetByID(event.OrganizationID)
	if err != nil || org == nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(withReasonCode(fiber.Map{
			"error": "cannot determine organization enforcement mode; execution status not recorded",
		}, EnforcementModeUnavailableCode))
	}
	strictMode := org.EnforcementMode == domain.EnforcementModeStrict

	// Parse execution timestamp
	var executedAt time.Time
	if req.ExecutedAt != "" {
		var err error
		executedAt, err = time.Parse(time.RFC3339, req.ExecutedAt)
		if err != nil {
			// Try parsing without timezone
			executedAt, err = time.Parse("2006-01-02T15:04:05", req.ExecutedAt)
			if err != nil {
				executedAt = time.Now() // Default to now if parsing fails
			}
		}
	} else {
		executedAt = time.Now()
	}

	// Update execution status in database. The repository write is append-once
	// (AND executed IS NULL), so a report cannot be overwritten by a later one.
	err = h.getVerificationEventService().UpdateExecutionStatus(
		c.Context(),
		vid,
		req.Executed,
		strictMode,
		executedAt,
		req.ExecutionError,
	)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Verification not found or update failed",
		})
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"id":         vid.String(),
		"status":     "execution_status_recorded",
		"executed":   req.Executed,
		"strictMode": strictMode,
		"executedAt": executedAt.Format(time.RFC3339),
	})
}
