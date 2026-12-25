package handlers

import (
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

type TrustScoreHandler struct {
	// Concrete service pointers (used by existing code)
	trustCalculator *application.TrustCalculator
	agentService    *application.AgentService
	auditService    *application.AuditService

	// Interface fields for testability (used when set)
	trustCalculatorServicer TrustCalculatorServicer
	agentServicer           AgentServicer
	auditServicer           AuditServicer
}

func NewTrustScoreHandler(
	trustCalculator *application.TrustCalculator,
	agentService *application.AgentService,
	auditService *application.AuditService,
) *TrustScoreHandler {
	return &TrustScoreHandler{
		trustCalculator: trustCalculator,
		agentService:    agentService,
		auditService:    auditService,
	}
}

// NewTrustScoreHandlerWithInterfaces creates a trust score handler with interface dependencies for testing
func NewTrustScoreHandlerWithInterfaces(
	trustCalculator TrustCalculatorServicer,
	agentService AgentServicer,
	auditService AuditServicer,
) *TrustScoreHandler {
	return &TrustScoreHandler{
		trustCalculatorServicer: trustCalculator,
		agentServicer:           agentService,
		auditServicer:           auditService,
	}
}

// Helper methods to get the appropriate service (interface or concrete)
func (h *TrustScoreHandler) getTrustCalculator() TrustCalculatorServicer {
	if h.trustCalculatorServicer != nil {
		return h.trustCalculatorServicer
	}
	return h.trustCalculator
}

func (h *TrustScoreHandler) getAgentService() AgentServicer {
	if h.agentServicer != nil {
		return h.agentServicer
	}
	return h.agentService
}

func (h *TrustScoreHandler) getAuditService() AuditServicer {
	if h.auditServicer != nil {
		return h.auditServicer
	}
	return h.auditService
}

// CalculateTrustScore recalculates trust score for an agent
func (h *TrustScoreHandler) CalculateTrustScore(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	userID := c.Locals("user_id").(uuid.UUID)
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Verify agent belongs to organization
	agent, err := h.getAgentService().GetAgent(c.Context(), agentID)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}

	if agent.OrganizationID != orgID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Access denied",
		})
	}

	// Calculate trust score
	score, err := h.getTrustCalculator().CalculateTrustScore(c.Context(), agentID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to calculate trust score",
		})
	}

	// Log audit
	if err := h.getAuditService().LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionCalculate,
		"trust_score",
		agentID,
		c.IP(),
		c.Get("User-Agent"),
		map[string]interface{}{
			"agentName":   agent.Name,
			"trustScore":  score.PublishedScore(),
			"scoreStatus": score.ScoreStatus,
			"factors":     score.Factors,
		},
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.JSON(calculatedTrustScoreResponse(agentID, score))
}

// calculatedTrustScoreResponse is the body CalculateTrustScore answers with
// for the score it has just calculated.
func calculatedTrustScoreResponse(agentID uuid.UUID, score *domain.TrustScore) fiber.Map {
	resp := fiber.Map{
		"agentId":      agentID,
		"score":        score.PublishedScore(),
		"factors":      score.Factors,
		"calculatedAt": score.LastCalculated,
	}
	writeTrustScoreState(resp, score)
	return resp
}

// writeTrustScoreState writes into resp what every trust score response says
// beside the composite: the AIP-SPEC §6.1 version-2 fields and the excluded
// factors. The three handlers that answer with an agent's trust score all
// call it, whether the score was just calculated or read from its stored row,
// and all write the composite itself as score.PublishedScore(), never as
// score.Score.
//
// An unscored agent has no composite, so PublishedScore is null there, not a
// number, and scoreStatus, unscoredReason and includedWeight say why. A stored
// row holds none of the version-2 fields; the score type restores the unscored
// state from the row's excluded factors. A score with no algorithm version
// after that (a stored row that is not unscored) is answered with its number
// and none of the four fields.
func writeTrustScoreState(resp fiber.Map, score *domain.TrustScore) {
	published := *score
	published.RestoreState()

	if published.AlgorithmVersion != 0 {
		resp["algorithmVersion"] = published.AlgorithmVersion
		resp["scoreStatus"] = published.ScoreStatus
		resp["includedWeight"] = published.IncludedWeight
		if published.UnscoredReason != "" {
			resp["unscoredReason"] = published.UnscoredReason
		}
	}
	// The factors that had no data. AIP §6.1 leaves them out of the weighted
	// mean (weights redistributed), and the cap on the composite counts them
	// at their placeholder values. Surface them so consumers never read the
	// placeholder factor values as measurements. Omitted entirely when every
	// factor was measured; a score stored before migration 103 reads back
	// with no exclusions and omits it too.
	if len(published.ExcludedFactors) > 0 {
		resp["excludedFactors"] = published.ExcludedFactors
	}
}

// GetTrustScore returns current trust score for an agent
func (h *TrustScoreHandler) GetTrustScore(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Verify agent belongs to organization
	agent, err := h.getAgentService().GetAgent(c.Context(), agentID)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}

	if agent.OrganizationID != orgID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Access denied",
		})
	}

	// Get latest trust score, or calculate on-the-fly if none exists
	score, err := h.getTrustCalculator().GetLatestTrustScore(c.Context(), agentID)
	if err != nil || score == nil {
		// No stored score - calculate one on-the-fly
		score, err = h.getTrustCalculator().CalculateTrustScore(c.Context(), agentID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to calculate trust score",
			})
		}
	}

	// Defensive nil check
	if score == nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Trust score calculation returned nil",
		})
	}

	resp := fiber.Map{
		"agentId":      agentID,
		"agentName":    agent.Name,
		"score":        score.PublishedScore(),
		"factors":      score.Factors,
		"calculatedAt": score.LastCalculated,
	}
	writeTrustScoreState(resp, score)
	return c.JSON(resp)
}

// GetTrustScoreBreakdown returns detailed trust score breakdown with weights and contributions
func (h *TrustScoreHandler) GetTrustScoreBreakdown(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Verify agent belongs to organization
	agent, err := h.getAgentService().GetAgent(c.Context(), agentID)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}

	if agent.OrganizationID != orgID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Access denied",
		})
	}

	// Get latest trust score, or calculate on-the-fly if none exists
	score, err := h.getTrustCalculator().GetLatestTrustScore(c.Context(), agentID)
	if err != nil || score == nil {
		// No stored score - calculate one on-the-fly (this also updates agent.TrustScore)
		score, err = h.getTrustCalculator().CalculateTrustScore(c.Context(), agentID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to calculate trust score",
			})
		}
	}
	// NOTE: We intentionally do NOT auto-sync/recalculate trust scores here.
	// The agent.TrustScore may differ from stored score.Score due to direct penalties
	// from violations. Recalculating would cause double-counting because the 9-factor
	// algorithm also considers security alerts created by violations.
	// Trust score recalculation should only happen on explicit user request or scheduled intervals.

	// Verify score is not nil (defensive check)
	if score == nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Trust score calculation returned invalid data",
		})
	}

	// Define weights (must match the 9-factor weights in trust_calculator.go;
	// these sum to exactly 1.0). Age, drift, and user feedback were reduced to
	// make room for the 10% execution isolation factor.
	weights := map[string]float64{
		"verificationStatus": 0.25,
		"uptime":             0.15,
		"successRate":        0.15,
		"securityAlerts":     0.15,
		"compliance":         0.10,
		"age":                0.05,
		"driftDetection":     0.03,
		"userFeedback":       0.02,
		"executionIsolation": 0.10,
	}

	// Calculate contributions (factor value × weight)
	contributions := map[string]float64{
		"verificationStatus": score.Factors.VerificationStatus * weights["verificationStatus"],
		"uptime":             score.Factors.Uptime * weights["uptime"],
		"successRate":        score.Factors.SuccessRate * weights["successRate"],
		"securityAlerts":     score.Factors.SecurityAlerts * weights["securityAlerts"],
		"compliance":         score.Factors.Compliance * weights["compliance"],
		"age":                score.Factors.Age * weights["age"],
		"driftDetection":     score.Factors.DriftDetection * weights["driftDetection"],
		"userFeedback":       score.Factors.UserFeedback * weights["userFeedback"],
		"executionIsolation": score.Factors.ExecutionIsolation * weights["executionIsolation"],
	}

	resp := fiber.Map{
		"agentId":   agentID,
		"agentName": agent.Name,
		// The composite, null for an unscored agent.
		"overall": score.PublishedScore(),
		"factors": map[string]float64{
			"verificationStatus": score.Factors.VerificationStatus,
			"uptime":             score.Factors.Uptime,
			"successRate":        score.Factors.SuccessRate,
			"securityAlerts":     score.Factors.SecurityAlerts,
			"compliance":         score.Factors.Compliance,
			"age":                score.Factors.Age,
			"driftDetection":     score.Factors.DriftDetection,
			"userFeedback":       score.Factors.UserFeedback,
			"executionIsolation": score.Factors.ExecutionIsolation,
		},
		"weights":       weights,
		"contributions": contributions,
		"confidence":    score.Confidence,
		"calculatedAt":  score.LastCalculated,
	}
	// The entries of the excluded factors in factors/contributions above are
	// neutral placeholders, not measurements, and the published overall is
	// min(renormalized, Σ contributions), so Σ contributions can exceed
	// overall when exclusions are present.
	writeTrustScoreState(resp, score)
	return c.JSON(resp)
}

// SubmitUserFeedback records an explicit user rating (1-5) for an agent. This is
// the collection side of the user feedback trust factor: ratings persisted here
// are what calculateUserFeedback reads on the next score computation.
func (h *TrustScoreHandler) SubmitUserFeedback(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	userID := c.Locals("user_id").(uuid.UUID)
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Verify agent belongs to the caller's organization before accepting feedback
	agent, err := h.getAgentService().GetAgent(c.Context(), agentID)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}
	if agent.OrganizationID != orgID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Access denied",
		})
	}

	var body struct {
		Rating  int    `json:"rating"`
		Comment string `json:"comment"`
	}
	if err := c.Bind().JSON(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}
	if body.Rating < 1 || body.Rating > 5 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Rating must be an integer between 1 and 5",
		})
	}

	feedback, err := h.getTrustCalculator().RecordUserFeedback(c.Context(), agentID, orgID, &userID, body.Rating, body.Comment)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to record user feedback",
		})
	}

	if err := h.getAuditService().LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionCreate,
		"user_feedback",
		agentID,
		c.IP(),
		c.Get("User-Agent"),
		map[string]interface{}{
			"agentName": agent.Name,
			"rating":    body.Rating,
		},
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"id":        feedback.ID,
		"agentId":   feedback.AgentID,
		"rating":    feedback.Rating,
		"comment":   feedback.Comment,
		"createdAt": feedback.CreatedAt,
	})
}

// GetUserFeedback returns a summary of the ratings users have given an agent:
// how many there are, how many are positive (4-5), neutral (3) and negative
// (1-2), and their average. The user feedback factor is calculated from the
// total and the positive and negative counts. It returns no rating's comment
// and not the user who left it.
//
// The server registers the route bound to its agent (bindAgentRoutes): a
// request made with an agent's own credential may name only that agent's ID.
// @Summary Get an agent's user feedback summary
// @Description Counts and average of the 1-5 ratings users have given an agent, without the ratings' comments or the users who left them. averageRating is null when the agent has no ratings. A request made with an agent's own credential may name only that agent's ID.
// @Tags agents
// @Produce json
// @Param id path string true "Agent ID"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} ErrorResponse "Invalid agent ID"
// @Failure 403 {object} ErrorResponse "Access denied, or another agent's ID named with an agent's own credential"
// @Failure 404 {object} ErrorResponse "Agent not found"
// @Router /agents/{id}/feedback [get]
func (h *TrustScoreHandler) GetUserFeedback(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Verify agent belongs to the caller's organization before reading its feedback
	agent, err := h.getAgentService().GetAgent(c.Context(), agentID)
	if err != nil || agent == nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}
	if agent.OrganizationID != orgID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Access denied",
		})
	}

	stats, err := h.getTrustCalculator().GetUserFeedbackStats(c.Context(), agentID)
	if err != nil || stats == nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to read user feedback",
		})
	}

	// A rating is 1 to 5, so with no ratings there is no average to report:
	// the 0 the stats query returns then is not a rating.
	var averageRating interface{}
	if stats.Total > 0 {
		averageRating = stats.AverageRating
	}

	return c.JSON(fiber.Map{
		"agentId":       agentID,
		"agentName":     agent.Name,
		"total":         stats.Total,
		"positiveCount": stats.PositiveCount,
		"neutralCount":  stats.NeutralCount,
		"negativeCount": stats.NegativeCount,
		"averageRating": averageRating,
	})
}

// SubmitIsolationAttestation records an agent's self-reported runtime isolation
// posture. This is the collection (write) side of the execution isolation trust
// factor (factor 9): without it the factor has nothing to read and stays at the
// 0.3 baseline. Agents call this over the SDK (Ed25519 agent auth), so the
// posture is self-asserted and NOT independently verified; the server computes
// the score from the posture (the agent cannot send a score) and rejects
// unrecognized posture values.
func (h *TrustScoreHandler) SubmitIsolationAttestation(c fiber.Ctx) error {
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Missing organization context",
		})
	}
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Verify the agent belongs to the caller's organization before accepting an
	// attestation. Under agent (Ed25519) auth the caller is the agent itself; the
	// org on the resolved agent must match the org the middleware authenticated.
	agent, err := h.getAgentService().GetAgent(c.Context(), agentID)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}
	if agent.OrganizationID != orgID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Access denied",
		})
	}

	// An agent may only report its OWN posture. That is enforced on the route,
	// not here: the SDK-API table binds :id to the authenticated agent
	// (middleware.AgentPathBinding), so an agent caller reaches this handler
	// only for itself. A user/JWT caller (e.g. an operator) may attest on an
	// agent's behalf, still constrained to the org check above.

	var body struct {
		Sandbox    string `json:"sandbox"`
		Network    string `json:"network"`
		Filesystem string `json:"filesystem"`
		Process    string `json:"process"`
	}
	if err := c.Bind().JSON(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	attestation, err := h.getTrustCalculator().RecordIsolationAttestation(
		c.Context(),
		agentID,
		domain.SandboxType(body.Sandbox),
		domain.NetworkIsolation(body.Network),
		domain.FilesystemIsolation(body.Filesystem),
		domain.ProcessIsolation(body.Process),
	)
	if err != nil {
		// Unrecognized posture values are a client error; everything else is a 500.
		if rule := isolationPostureRule(body.Sandbox, body.Network, body.Filesystem, body.Process); rule != "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error": rule,
			})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to record isolation attestation",
		})
	}

	// Audit: this endpoint is reachable by both agent (Ed25519) and user (JWT)
	// auth. Attribute the action to whichever actor the middleware authenticated.
	metadata := map[string]interface{}{
		"agentName":    agent.Name,
		"sandbox":      string(attestation.Sandbox),
		"network":      string(attestation.Network),
		"filesystem":   string(attestation.Filesystem),
		"process":      string(attestation.Process),
		"score":        attestation.Score,
		"selfReported": true,
	}
	if userID, ok := c.Locals("user_id").(uuid.UUID); ok {
		if err := h.getAuditService().LogAction(c.Context(), orgID, userID, domain.AuditActionAttest, "isolation_attestation", agentID, c.IP(), c.Get("User-Agent"), metadata); err != nil {
			logAuditFailure(c, err)
		}
	} else {
		if err := h.getAuditService().LogAgentAction(c.Context(), orgID, agentID, domain.AuditActionAttest, "isolation_attestation", agentID, c.IP(), c.Get("User-Agent"), metadata); err != nil {
			logAuditFailure(c, err)
		}
	}

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"id":         attestation.ID,
		"agentId":    attestation.AgentID,
		"sandbox":    attestation.Sandbox,
		"network":    attestation.Network,
		"filesystem": attestation.Filesystem,
		"process":    attestation.Process,
		"score":      attestation.Score,
		"reportedAt": attestation.ReportedAt,
	})
}

// GetTrustScoreHistory returns trust score audit trail for an agent
// Returns complete audit trail with who changed it, when, and why
func (h *TrustScoreHandler) GetTrustScoreHistory(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid agent ID",
		})
	}

	// Verify agent belongs to organization
	agent, err := h.getAgentService().GetAgent(c.Context(), agentID)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Agent not found",
		})
	}

	if agent.OrganizationID != orgID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Access denied",
		})
	}

	// Optional: limit results
	limit := 30 // Default to last 30 entries
	if limitStr := c.Query("limit"); limitStr != "" {
		if parsedLimit, err := strconv.Atoi(limitStr); err == nil && parsedLimit > 0 {
			limit = parsedLimit
		}
	}

	// Get trust score audit trail from trust_score_history table
	history, err := h.getTrustCalculator().GetTrustScoreHistoryAuditTrail(c.Context(), agentID, limit)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch trust score history",
		})
	}

	// Return audit trail with proper JSON field names for frontend
	// Domain model already has correct JSON tags mapping to frontend expectations
	return c.JSON(fiber.Map{
		"agentId":   agentID,
		"agentName": agent.Name,
		"history":   history,
		"total":     len(history),
	})
}

// isolationPostureRule names the first isolation posture member whose value
// is not one AIM recognizes, or returns "" when every value is recognized.
func isolationPostureRule(sandbox, network, filesystem, process string) string {
	switch {
	case !domain.SandboxType(sandbox).IsValid():
		return "sandbox is not a recognized sandbox type"
	case !domain.NetworkIsolation(network).IsValid():
		return "network is not a recognized network isolation"
	case !domain.FilesystemIsolation(filesystem).IsValid():
		return "filesystem is not a recognized filesystem isolation"
	case !domain.ProcessIsolation(process).IsValid():
		return "process is not a recognized process isolation"
	}
	return ""
}
