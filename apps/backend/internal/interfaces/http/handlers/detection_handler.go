package handlers

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// DetectionHandler handles detection-related HTTP requests
type DetectionHandler struct {
	detectionService *application.DetectionService
	auditService     *application.AuditService
}

// NewDetectionHandler creates a new detection handler
func NewDetectionHandler(
	detectionService *application.DetectionService,
	auditService *application.AuditService,
) *DetectionHandler {
	return &DetectionHandler{
		detectionService: detectionService,
		auditService:     auditService,
	}
}

// ReportDetection handles detection reports from SDKs or Direct API calls
// POST /api/v1/detection/agents/:id/report, and for SDK agents
// POST /api/v1/sdk-api/agents/:id/detection/report
// @Summary Report MCP detections
// @Description Report detected MCP servers from SDK or Direct API
// @Tags detection
// @Accept json
// @Produce json
// @Param id path string true "Agent ID"
// @Param request body domain.DetectionReportRequest true "Detection events"
// @Success 200 {object} domain.DetectionReportResponse
// @Failure 400 {object} ErrorResponse "Invalid request"
// @Failure 403 {object} ErrorResponse "Access denied"
// @Failure 404 {object} ErrorResponse "Agent not found"
// @Router /detection/agents/{id}/report [post]
func (h *DetectionHandler) ReportDetection(c fiber.Ctx) error {
	// Get agent ID from URL
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Get organization ID from auth context (set by either JWT or API key middleware)
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	// Check authentication method
	authMethod, _ := c.Locals("auth_method").(string)
	var userID uuid.UUID

	if authMethod == "api_key" || agentKeyAuthMethods[authMethod] {
		// For API key auth, or a request the agent signed with its own key (Ed25519,
		// ML-DSA or both), use a nil UUID to indicate system/agent action
		userID = uuid.Nil
	} else {
		// For JWT auth, require user_id
		var ok bool
		userID, ok = c.Locals("user_id").(uuid.UUID)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized",
			})
		}
	}

	// Parse request body
	var req domain.DetectionReportRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// Validate request
	if len(req.Detections) == 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "detections array is required and must not be empty",
		})
	}

	// Process detections
	response, err := h.detectionService.ReportDetections(
		c.Context(), agentID, orgID, &req)

	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Log audit
	if err := h.auditService.LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionCreate,
		"mcp_detection",
		agentID,
		c.IP(),
		c.Get("User-Agent"),
		map[string]interface{}{
			"detectionsProcessed": response.DetectionsProcessed,
			"newMcps":             len(response.NewMCPs),
			"existingMcps":        len(response.ExistingMCPs),
		},
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.Status(fiber.StatusOK).JSON(response)
}

// GetDetectionStatus returns the current detection status for an agent
// GET /api/v1/detection/agents/:id/status
// @Summary Get detection status
// @Description Get current MCP detection status for an agent including SDK installation and detected MCPs
// @Tags detection
// @Produce json
// @Param id path string true "Agent ID"
// @Success 200 {object} domain.DetectionStatusResponse
// @Failure 400 {object} ErrorResponse "Invalid agent ID"
// @Failure 403 {object} ErrorResponse "Access denied"
// @Failure 404 {object} ErrorResponse "Agent not found"
// @Router /detection/agents/{id}/status [get]
func (h *DetectionHandler) GetDetectionStatus(c fiber.Ctx) error {
	// Get agent ID from URL
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Get organization ID from auth context
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	// Get detection status
	status, err := h.detectionService.GetDetectionStatus(c.Context(), agentID, orgID)
	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	return c.Status(fiber.StatusOK).JSON(status)
}

// ReportCapabilities handles agent capability detection reports from SDKs
// POST /api/v1/detection/agents/:id/capabilities/report
// @Summary Report agent capabilities
// @Description Report detected agent capabilities (file system, database, code execution, etc.)
// @Tags detection
// @Accept json
// @Produce json
// @Param id path string true "Agent ID"
// @Param request body domain.AgentCapabilityReport true "Agent capability detection results"
// @Success 200 {object} domain.CapabilityReportResponse
// @Failure 400 {object} ErrorResponse "Invalid request"
// @Failure 403 {object} ErrorResponse "Access denied"
// @Failure 404 {object} ErrorResponse "Agent not found"
// @Router /detection/agents/{id}/capabilities/report [post]
func (h *DetectionHandler) ReportCapabilities(c fiber.Ctx) error {
	// Get agent ID from URL
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Get organization ID from auth context (set by either JWT or API key middleware)
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	// Check authentication method
	authMethod, _ := c.Locals("auth_method").(string)
	var userID uuid.UUID

	if authMethod == "api_key" || agentKeyAuthMethods[authMethod] {
		// For API key auth, or a request the agent signed with its own key (Ed25519,
		// ML-DSA or both), use a nil UUID to indicate system/agent action
		userID = uuid.Nil
	} else {
		// For JWT auth, require user_id
		var ok bool
		userID, ok = c.Locals("user_id").(uuid.UUID)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized",
			})
		}
	}

	// Parse request body
	var req domain.AgentCapabilityReport
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// Validate request
	if req.DetectedAt == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "detectedAt is required",
		})
	}

	// Process capability report
	response, err := h.detectionService.ReportCapabilities(
		c.Context(), agentID, orgID, &req)

	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Log audit with security alert details if present
	auditData := map[string]interface{}{
		"detectedAt":     req.DetectedAt,
		"riskLevel":      req.RiskAssessment.RiskLevel,
		"riskScore":      req.RiskAssessment.OverallRiskScore,
		"trustImpact":    req.RiskAssessment.TrustScoreImpact,
		"securityAlerts": len(req.RiskAssessment.Alerts),
	}

	// Add critical alerts to audit log
	for _, alert := range req.RiskAssessment.Alerts {
		if alert.Severity == "CRITICAL" {
			auditData["critical_alert"] = alert.Message
			break
		}
	}

	if err := h.auditService.LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionCreate,
		"agent_capability_detection",
		agentID,
		c.IP(),
		c.Get("User-Agent"),
		auditData,
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.Status(fiber.StatusOK).JSON(response)
}

// GetLatestCapabilityReport returns the latest capability report for an agent
// GET /api/v1/detection/agents/:id/capabilities/latest
// An agent that has sent no capability report yet (a new agent) is answered
// 204 with no body, so the dashboard's agent page, which reads the latest
// report on every load, gets no failed request for it.
// @Summary Get latest capability report
// @Description Get the most recent capability report for an agent; 204 when the agent has sent none yet
// @Tags detection
// @Produce json
// @Param id path string true "Agent ID"
// @Success 200 {object} domain.AgentCapabilityReport
// @Success 204 "The agent has sent no capability report yet"
// @Failure 400 {object} ErrorResponse "Invalid agent ID"
// @Failure 403 {object} ErrorResponse "Access denied"
// @Failure 404 {object} ErrorResponse "Agent not found"
// @Router /detection/agents/{id}/capabilities/latest [get]
func (h *DetectionHandler) GetLatestCapabilityReport(c fiber.Ctx) error {
	// Get agent ID from URL
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Get organization ID from auth context
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	// Get latest capability report
	report, err := h.detectionService.GetLatestCapabilityReport(c.Context(), agentID, orgID)
	if err != nil {
		switch err.Error() {
		case "agent not found":
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
				"error": "agent not found",
			})
		case "no capability reports found for this agent":
			return c.SendStatus(fiber.StatusNoContent)
		}
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	return c.Status(fiber.StatusOK).JSON(report)
}
