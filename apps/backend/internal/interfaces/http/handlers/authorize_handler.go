package handlers

import (
	"context"
	"encoding/json"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// FGAAuthorizer is the slice of FGAEngine that AuthorizeHandler depends on.
// Defined as an interface so handler tests can substitute a fake without
// constructing the full FGAEngine dependency tree (DB, AgentService, NanoMind
// daemon, Registry ASC).
type FGAAuthorizer interface {
	Authorize(ctx context.Context, req *application.FGARequest) (*application.FGAResult, error)
}

// AuthorizeHandler exposes FGAEngine.Authorize over HTTP. It is the entry
// point that produces the parent `fga.authorize` span and its 5-step child
// tree against the real backend (vs the synthetic gen-signal harness).
//
// SECURITY: FGAEngine is org-blind — FGARequest carries no caller-org
// field, and FGAEngine.Authorize never reads any caller context.
// The handler-layer agentRepo + LoadOwned is the SOLE tenant-scope
// gate. Without it, any authenticated caller in org A could POST
// /agents/<victim-agent-in-org-B>/authorize and receive the full
// 5-step FGA decision against the victim's policies + trust score +
// scan verdict, plus pollute the fga.authorize OTel span tree
// against the victim org.
type AuthorizeHandler struct {
	fga       FGAAuthorizer
	agentRepo domain.AgentRepository
}

// NewAuthorizeHandler constructs an AuthorizeHandler against a concrete
// FGAEngine. Test code should use NewAuthorizeHandlerWithInterface.
func NewAuthorizeHandler(fga *application.FGAEngine, agentRepo domain.AgentRepository) *AuthorizeHandler {
	return &AuthorizeHandler{fga: fga, agentRepo: agentRepo}
}

// NewAuthorizeHandlerWithInterface constructs an AuthorizeHandler against any
// FGAAuthorizer implementation, for testability.
func NewAuthorizeHandlerWithInterface(fga FGAAuthorizer, agentRepo domain.AgentRepository) *AuthorizeHandler {
	return &AuthorizeHandler{fga: fga, agentRepo: agentRepo}
}

// authorizationEngineErrorReason is the deniedReason of the ERROR result the
// route answers with HTTP 500. FGAEngine.Authorize returns an error when the
// agent's FGA policy, its status, the enforcement mode of its organization or
// the capabilities granted to it cannot be read.
const authorizationEngineErrorReason = "Authorization error: the agent's FGA policy, its status, its organization's enforcement mode or its granted capabilities could not be read"

// authorizeRequestBody mirrors application.FGARequest minus AgentID, RiskLevel
// and CapabilityCheck: the agent ID is taken from the URL path so the route
// parameter is the single source of truth and cannot be spoofed by a request
// body that disagrees, the risk level of an agent with no stored policy is
// detected from the capability, and step 1 is the engine's own: the check that
// the agent's status permits a decision, and then the grant check.
type authorizeRequestBody struct {
	AgentID    *uuid.UUID `json:"agentId,omitempty"`
	Capability string     `json:"capability"`
	Resource   string     `json:"resource,omitempty"`
	Attributes []string   `json:"attributes,omitempty"`
	Action     string     `json:"action,omitempty"`
	DataClass  string     `json:"dataClass,omitempty"`
	// DeclaredPurpose is the agent's own statement of what the request is
	// for, at most domain.MaxAccessPurposeLength characters, and PurposeRef an
	// optional reference to the task or credential it came from. ATX is an ATX
	// credential the caller presents: when it carries a declaredPurpose
	// statement, the purpose is read from there and a DeclaredPurpose that
	// differs is refused. None of the three takes part in the decision.
	DeclaredPurpose *string         `json:"declaredPurpose,omitempty"`
	PurposeRef      *string         `json:"purposeRef,omitempty"`
	ATX             json.RawMessage `json:"atx,omitempty" swaggertype:"object"`
}

// Authorize executes an FGA decision for the agent in the URL path.
//
// @Summary FGA authorization decision
// @Description Run the 5-step Fine-Grained Authorization flow for an agent and capability. Returns the decision plus the steps that were evaluated. DENY is returned with HTTP 200 (the request succeeded; the result is in the body); HTTP 5xx is reserved for infrastructure failures.
// @Tags agents
// @Accept json
// @Produce json
// @Param id path string true "Agent ID"
// @Param request body authorizeRequestBody true "FGA authorization request"
// @Success 200 {object} application.FGAResult
// @Failure 400 {object} ErrorResponse "Invalid agent ID or request body"
// @Failure 500 {object} ErrorResponse "Authorization engine failure"
// @Router /agents/{id}/authorize [post]
func (h *AuthorizeHandler) Authorize(c fiber.Ctx) error {
	agentID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error: "Invalid agent ID",
		})
	}

	var body authorizeRequestBody
	if err := c.Bind().JSON(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error: "Invalid request body",
		})
	}

	// If the body sets agentId, it must agree with the path. The path wins.
	if body.AgentID != nil && *body.AgentID != agentID {
		return c.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error: "agentId in body does not match path parameter",
		})
	}

	if body.Capability == "" {
		return c.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error: "capability is required",
		})
	}

	// The declared purpose is part of the request's shape: bounded and, when
	// an ATX is presented, compared with the credential's own statement,
	// before any agent is read. The reason names the member and the rule,
	// never the text.
	purpose, refusal := domain.ResolveAccessPurpose(body.DeclaredPurpose, body.PurposeRef, body.ATX)
	if refusal != "" {
		return c.Status(fiber.StatusBadRequest).JSON(ErrorResponse{
			Error: declaredPurposeRefusalPrefix + refusal,
		})
	}

	// SECURITY: tenant-scope the agent before invoking FGAEngine.
	// FGAEngine is org-blind (no CallerOrgID field on FGARequest;
	// no caller-context reads in FGAEngine.Authorize), so the
	// handler-layer LoadOwned is the only gate. Cross-tenant and
	// not-found both collapse to a fixed 404, preventing
	// cross-tenant FGA decision leaks and victim-org OTel span
	// pollution.
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	if LoadOwned(c, h.agentRepo.GetByID, agentID, orgID, agentOrgID) == nil {
		return nil
	}

	req := &application.FGARequest{
		AgentID:    agentID,
		Capability: body.Capability,
		Resource:   body.Resource,
		Attributes: body.Attributes,
		Action:     body.Action,
		DataClass:  body.DataClass,
		Purpose:    purpose,
	}

	result, err := h.fga.Authorize(c.Context(), req)
	if err != nil {
		// FGAEngine's deferred span finalizer already emits the
		// outcome=ERROR metric/log, with the error on the span and in the
		// fga.decision log line, so we just translate to HTTP. The engine
		// returns its synthesized ERROR result via the named return, whose
		// DeniedReason is the error's text; surface the result with a fixed
		// reason instead, since a driver's error names tables and hosts.
		status := fiber.StatusInternalServerError
		if result == nil {
			return c.Status(status).JSON(ErrorResponse{Error: "authorization engine failure"})
		}
		answer := *result
		answer.DeniedReason = authorizationEngineErrorReason
		return c.Status(status).JSON(answer)
	}

	return c.Status(fiber.StatusOK).JSON(result)
}

// declaredPurposeRefusalPrefix starts the error text of a request whose
// declared purpose domain.ResolveAccessPurpose refused; the reason follows it.
const declaredPurposeRefusalPrefix = "Invalid declared purpose: "

// presentedATX is the atx member of a JSON body, as sent, or nil when the
// body has none. A member that is not an object is refused by
// domain.ResolveAccessPurpose.
func presentedATX(body []byte) json.RawMessage {
	var members struct {
		ATX json.RawMessage `json:"atx"`
	}
	if json.Unmarshal(body, &members) != nil {
		return nil
	}
	return members.ATX
}
