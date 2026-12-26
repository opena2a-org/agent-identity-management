package handlers

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/registry"
)

// ATCIssuanceHandler exposes POST /agents/:id/atc. It issues a portable Agent
// Trust Credential carrying AIM's behavioral trust score, by delegating signing +
// transparency-log recording to the Registry (the Certificate Authority).
type ATCIssuanceHandler struct {
	service      *application.ATCIssuanceService
	agentService *application.AgentService
	auditService *application.AuditService
}

// NewATCIssuanceHandler wires the handler.
func NewATCIssuanceHandler(
	service *application.ATCIssuanceService,
	agentService *application.AgentService,
	auditService *application.AuditService,
) *ATCIssuanceHandler {
	return &ATCIssuanceHandler{
		service:      service,
		agentService: agentService,
		auditService: auditService,
	}
}

// AgentRevokedCode is the machine-readable reason IssueATC refuses a revoked
// agent with.
const AgentRevokedCode = "agentRevoked"

// agentRevokedATCMessage is the line IssueATC refuses a revoked agent with.
const agentRevokedATCMessage = "This agent is revoked, and no Agent Trust Credential is issued for a revoked agent: register a new agent to replace it"

// AgentStatusDeniedATCCode is the machine-readable reason IssueATC refuses an
// agent with whose status does not permit authentication and is not revoked.
// It is the reason the routes that authenticate an agent refuse such a status
// with.
const AgentStatusDeniedATCCode = "agentStatusDenied"

// agentStatusDeniedATCMessage is the line IssueATC refuses such an agent with.
// It names the status in the words of domain.AgentStatusDeniedMessage, to a
// caller IssueATC has first checked to be of the agent's own organization.
func agentStatusDeniedATCMessage(status domain.AgentStatus) string {
	return domain.AgentStatusDeniedMessage(status) + ", and no Agent Trust Credential is issued for it"
}

// IssueATC handles POST /agents/:id/atc. A credential is issued only for an
// agent whose status permits authentication (pending or verified). A revoked
// agent, including one revoked while the Registry was issuing, is answered 409
// with reasonCode agentRevoked and no credential. A suspended agent, and an
// agent whose stored status is none of the known ones, is answered 409 with
// reasonCode agentStatusDenied and no credential, when it has that status
// before the request and when it has it once the Registry has answered.
func (h *ATCIssuanceHandler) IssueATC(c fiber.Ctx) error {
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	// Reject a missing or zero organization. A Nil orgID would otherwise compare
	// equal to an agent whose OrganizationID is also Nil, collapsing the tenant
	// check below — fail closed instead of issuing a credential cross-tenant.
	if !ok || orgID == uuid.Nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Unauthorized"})
	}
	userID, _ := c.Locals("user_id").(uuid.UUID)

	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid agent ID"})
	}

	// Authorize: the agent must belong to the caller's organization, so a
	// credential can only be issued for an agent the caller owns. Another
	// organization's agent answers 404 like a missing one, as GET
	// /agents/:id does, so the response does not reveal that the ID exists.
	agent := LoadOwned(c, func(id uuid.UUID) (*domain.Agent, error) {
		return h.agentService.GetAgent(c.Context(), id)
	}, agentID, orgID, agentOrgID)
	if agent == nil {
		return nil
	}

	result, err := h.service.IssueForAgent(c.Context(), agentID)
	if err != nil {
		if errors.Is(err, application.ErrATCAgentRevoked) {
			return c.Status(fiber.StatusConflict).JSON(withReasonCode(fiber.Map{
				"error": agentRevokedATCMessage,
			}, AgentRevokedCode))
		}
		if errors.Is(err, application.ErrATCAgentStatusNotPermitted) {
			// The status named is the one the issuance service read. The
			// organization check above has already passed.
			status := agent.Status
			var denied *application.ATCAgentStatusError
			if errors.As(err, &denied) {
				status = denied.Status
			}
			return c.Status(fiber.StatusConflict).JSON(withReasonCode(fiber.Map{
				"error": agentStatusDeniedATCMessage(status),
			}, AgentStatusDeniedATCCode))
		}
		// A missing service-account token is a server configuration problem, not a
		// client error — surface it distinctly so operators can spot an unprovisioned
		// REGISTRY_ATC_TOKEN (Phase C) rather than misreading it as a bad request.
		if errors.Is(err, registry.ErrTokenNotConfigured) {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"error": "ATC issuance is not configured (registry service-account token missing)",
			})
		}
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
			"error": "Failed to issue Agent Trust Credential",
		})
	}

	cred := result.Credential

	// Audit the issuance. Best-effort: a logging failure must not fail an
	// otherwise-successful issuance.
	_ = h.auditService.LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionGenerate,
		"atc",
		agentID,
		c.IP(),
		c.Get("User-Agent"),
		map[string]interface{}{
			"agentName":            agent.Name,
			"agentDid":             cred.AgentDID,
			"trustScore":           cred.TrustScore,
			"trustLevel":           cred.TrustLevel,
			"transparencyLogIndex": cred.TransparencyLogIndex,
		},
	)

	// Return the Registry's VERBATIM signed credential bytes (cred.Raw), not the
	// parsed mirror struct. The hybrid signature covers JCS(TBS) over the full field
	// set (scanSummary, issuerChain, publisherDid, buildAttestation, declaredPurpose);
	// AIM's AgentTrustCredential models only the subset it needs for audit/UX, so
	// re-marshalling it would strip signed fields and yield a credential whose
	// signature no longer verifies. AIM is a pass-through for the signed artifact;
	// the Registry is the CA. The parsed struct above is used only for the audit log.
	//
	// The unsigned provenance context (confidence, isolation caveat) keeps the badge
	// honest about factor 9 until a verified isolation writer exists.
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"credential": cred.Raw,
		"provenance": fiber.Map{
			"confidence":            result.Confidence,
			"isolationSelfReported": result.IsolationSelfReported,
			"note":                  "trustScore is AIM's 9-factor behavioral score; factor 9 (execution isolation) is self-reported until verified-isolation attestation ships.",
		},
	})
}
