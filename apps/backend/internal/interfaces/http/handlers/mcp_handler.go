package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

type MCPHandler struct {
	// Concrete service pointers (used by existing code)
	mcpService                  *application.MCPService
	mcpCapabilityService        *application.MCPCapabilityService
	auditService                *application.AuditService
	agentRepository             *repository.AgentRepository
	verificationEventRepository domain.VerificationEventRepository
	tagService                  *application.TagService            // ✅ For fetching MCP server tags in responses
	attestationService          *application.MCPAttestationService // ✅ For rich audit trail with attestations

	// Interface fields for testability (used when set)
	mcpServicer                   MCPServicerExtended
	mcpCapabilityServicer         MCPCapabilityServicer
	auditServicer                 AuditServicer
	agentRepositoryer             AgentRepositoryer
	verificationEventRepositoryer VerificationEventRepositoryer
	tagServicer                   TagServicer
	attestationServicer           MCPAttestationServicerExtended
}

func NewMCPHandler(
	mcpService *application.MCPService,
	mcpCapabilityService *application.MCPCapabilityService,
	auditService *application.AuditService,
	agentRepository *repository.AgentRepository,
	verificationEventRepository domain.VerificationEventRepository,
	tagService *application.TagService, // ✅ For fetching MCP server tags in responses
	attestationService *application.MCPAttestationService, // ✅ For rich audit trail with attestations
) *MCPHandler {
	return &MCPHandler{
		mcpService:                  mcpService,
		mcpCapabilityService:        mcpCapabilityService,
		auditService:                auditService,
		agentRepository:             agentRepository,
		verificationEventRepository: verificationEventRepository,
		tagService:                  tagService,
		attestationService:          attestationService,
	}
}

// NewMCPHandlerWithInterfaces creates an MCPHandler with interface-based dependencies for testing
func NewMCPHandlerWithInterfaces(
	mcpService MCPServicerExtended,
	mcpCapabilityService MCPCapabilityServicer,
	auditService AuditServicer,
	agentRepository AgentRepositoryer,
	verificationEventRepository VerificationEventRepositoryer,
	tagService TagServicer,
	attestationService MCPAttestationServicerExtended,
) *MCPHandler {
	return &MCPHandler{
		mcpServicer:                   mcpService,
		mcpCapabilityServicer:         mcpCapabilityService,
		auditServicer:                 auditService,
		agentRepositoryer:             agentRepository,
		verificationEventRepositoryer: verificationEventRepository,
		tagServicer:                   tagService,
		attestationServicer:           attestationService,
	}
}

// Helper methods to get the appropriate service (interface or concrete)
func (h *MCPHandler) getMCPService() MCPServicerExtended {
	if h.mcpServicer != nil {
		return h.mcpServicer
	}
	return h.mcpService
}

// mcpServerLoader adapts the service's GetMCPServer to the loader LoadOwned takes.
func (h *MCPHandler) mcpServerLoader(c fiber.Ctx, svc MCPServicerExtended) func(uuid.UUID) (*domain.MCPServer, error) {
	return func(id uuid.UUID) (*domain.MCPServer, error) {
		return svc.GetMCPServer(c.Context(), id)
	}
}

func (h *MCPHandler) getMCPCapabilityService() MCPCapabilityServicer {
	if h.mcpCapabilityServicer != nil {
		return h.mcpCapabilityServicer
	}
	if h.mcpCapabilityService == nil {
		return nil
	}
	return h.mcpCapabilityService
}

func (h *MCPHandler) getAuditService() AuditServicer {
	if h.auditServicer != nil {
		return h.auditServicer
	}
	return h.auditService
}

func (h *MCPHandler) getAgentRepository() AgentRepositoryer {
	if h.agentRepositoryer != nil {
		return h.agentRepositoryer
	}
	return h.agentRepository
}

func (h *MCPHandler) getVerificationEventRepository() VerificationEventRepositoryer {
	if h.verificationEventRepositoryer != nil {
		return h.verificationEventRepositoryer
	}
	return h.verificationEventRepository
}

func (h *MCPHandler) getTagService() TagServicer {
	if h.tagServicer != nil {
		return h.tagServicer
	}
	return h.tagService
}

func (h *MCPHandler) getAttestationService() MCPAttestationServicerExtended {
	if h.attestationServicer != nil {
		return h.attestationServicer
	}
	if h.attestationService == nil {
		return nil
	}
	return h.attestationService
}

// enrichMCPServerResponse adds tags to a single MCP server response. List
// endpoints should use mcpServerResponse with prefetched tags instead, to
// avoid a per-server tag query.
func (h *MCPHandler) enrichMCPServerResponse(c fiber.Ctx, server *domain.MCPServer) fiber.Map {
	// ✅ Fetch tags from mcp_server_tags table
	serverTags := make([]*domain.Tag, 0)
	if tagSvc := h.getTagService(); tagSvc != nil {
		// Log error but don't fail - return empty tags
		if fetched, err := tagSvc.GetMCPServerTags(c.Context(), server.ID); err == nil && fetched != nil {
			serverTags = fetched
		}
	}
	return mcpServerResponse(server, serverTags)
}

// mcpServerResponse renders an MCP server plus its prefetched tags. The
// same response shape is used by single-server and bulk-list paths.
func mcpServerResponse(server *domain.MCPServer, serverTags []*domain.Tag) fiber.Map {
	tags := make([]fiber.Map, 0, len(serverTags))
	for _, tag := range serverTags {
		tags = append(tags, fiber.Map{
			"id":          tag.ID,
			"key":         tag.Key,
			"value":       tag.Value,
			"category":    tag.Category,
			"description": tag.Description,
			"color":       tag.Color,
		})
	}

	return fiber.Map{
		"id":                  server.ID,
		"organizationId":      server.OrganizationID,
		"name":                server.Name,
		"description":         server.Description,
		"url":                 server.URL,
		"version":             server.Version,
		"packageEcosystem":    server.PackageEcosystem, // "npm", "pypi" or empty
		"packageName":         server.PackageName,
		"publicKey":           server.PublicKey,
		"status":              server.Status,
		"isVerified":          server.IsVerified,
		"verificationUrl":     server.VerificationURL,
		"trustScore":          server.TrustScore,
		"capabilities":        server.Capabilities,
		"tags":                tags, // ✅ Include tags in response
		"createdAt":           server.CreatedAt,
		"updatedAt":           server.UpdatedAt,
		"createdBy":           server.CreatedBy,
		"createdByName":       server.CreatedByName,       // ✅ Audit trail: creator name
		"createdByEmail":      server.CreatedByEmail,      // ✅ Audit trail: creator email
		"createdBySdkTokenId": server.CreatedBySDKTokenID, // ✅ SDK token tracking
		"updatedBy":           server.UpdatedBy,           // ✅ Audit trail: last updater
		"updatedByName":       server.UpdatedByName,       // ✅ Audit trail: updater name
		"updatedByEmail":      server.UpdatedByEmail,      // ✅ Audit trail: updater email
		"lastVerifiedAt":      server.LastVerifiedAt,
		"verificationCount":   server.VerificationCount,
		"registeredByAgent":   server.RegisteredByAgent,
		"attestationCount":    server.AttestationCount, // ✅ MCP attestation count
		"confidenceScore":     server.ConfidenceScore,  // ✅ MCP confidence score
		"lastAttestedAt":      server.LastAttestedAt,   // ✅ Last attestation timestamp
	}
}

// CreateMCPServer creates a new MCP server
// @Summary Create MCP server
// @Description Register a new Model Context Protocol server
// @Tags mcp-servers
// @Accept json
// @Produce json
// @Param request body application.CreateMCPServerRequest true "MCP server details"
// @Success 201 {object} domain.MCPServer
// @Failure 400 {object} map[string]interface{}
// @Failure 500 {object} map[string]interface{}
// @Router /api/v1/mcp-servers [post]
func (h *MCPHandler) CreateMCPServer(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	// This route's path names no agent, and no path parameter is read for it.
	return h.registerMCPServer(c, mcpRegistrationScope{OrganizationID: orgID})
}

// CreateMCPServerForAgent creates a new MCP server on the route that names
// the registering agent in its path.
// @Summary Create MCP server for an agent
// @Description Register a new Model Context Protocol server on the SDK route of the registering agent
// @Tags mcp-servers
// @Accept json
// @Produce json
// @Param id path string true "Agent ID"
// @Param request body application.CreateMCPServerRequest true "MCP server details"
// @Success 201 {object} domain.MCPServer
// @Failure 400 {object} map[string]interface{}
// @Failure 500 {object} map[string]interface{}
// @Router /api/v1/sdk-api/agents/{id}/mcp-servers [post]
func (h *MCPHandler) CreateMCPServerForAgent(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	// The route declares :id, the registering agent. It is read here, where
	// the route is known to declare it, and handed on as a plain value. It
	// selects no row: it is only compared with the authenticated agent, and
	// the server is stored in the caller's organization.
	return h.registerMCPServer(c, mcpRegistrationScope{
		OrganizationID:  orgID,
		RouteNamesAgent: true,
		RouteAgent:      c.Params("id"),
	})
}

// mcpRegistrationScope is what a registration's handler establishes from its
// own request and route before the shared registration runs.
type mcpRegistrationScope struct {
	// OrganizationID is the caller's organization, from RequireOrganizationID.
	// The server is stored in it, whatever the route or the body names.
	OrganizationID uuid.UUID
	// RouteNamesAgent says whether the route's path names the registering
	// agent.
	RouteNamesAgent bool
	// RouteAgent is the text of that path parameter. It is read only when
	// RouteNamesAgent is true.
	RouteAgent string
}

// registerMCPServer is the registration behind CreateMCPServer and
// CreateMCPServerForAgent. It reads no path parameter and resolves no
// organization: each of the two handlers hands over the caller's organization
// and what its route says about the registering agent.
func (h *MCPHandler) registerMCPServer(c fiber.Ctx, scope mcpRegistrationScope) error {
	orgID := scope.OrganizationID

	// Two facts about the agent are kept apart here:
	//
	//   agentID      the agent the registration is linked to (registeredByAgent
	//                and the agent-MCP connection). Tracking only.
	//   agentProved  that agent authenticated this request with its own
	//                credential. The only ground on which the service stores
	//                the server verified.
	//
	// An agent authenticator of the route (a signature, or another agent
	// credential the route's middleware accepts) sets c.Locals("agent_id")
	// and nothing else does, so that value is the agent's proof. A user
	// session proves the user and no agent.
	var userID uuid.UUID
	var agentID *uuid.UUID
	agentProved := false

	sessionUserID, hasUser := c.Locals("user_id").(uuid.UUID)
	principalID, hasAgent := c.Locals("agent_id").(uuid.UUID)
	hasAgent = hasAgent && principalID != uuid.Nil

	switch {
	case hasAgent:
		// The authenticated agent is the registering agent.
		agentID = &principalID
		agentProved = registeringAgentIsRouteAgent(scope.RouteNamesAgent, scope.RouteAgent, principalID)
		if hasUser {
			// A credential that also names its user (an API key).
			userID = sessionUserID
		} else {
			// Use agent's creator as the user_id for audit logging
			agent, err := h.getAgentRepository().GetByID(principalID)
			if err != nil || agent == nil {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"error": "Agent not found",
				})
			}
			userID = agent.CreatedBy
		}
	case hasUser:
		// JWT authentication - user creating MCP server. No agent has proved
		// anything on this request.
		userID = sessionUserID
	default:
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Authentication required",
		})
	}

	var req application.CreateMCPServerRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// Bind does not enforce the request type's validate tags. A body without
	// a name and a URL (one meant for the route that adds servers to an
	// agent's list, for example) stored a server with both empty, and the
	// next such body was answered 409 on the empty URL.
	missing := make([]string, 0)
	if strings.TrimSpace(req.Name) == "" {
		missing = append(missing, "name")
	}
	if strings.TrimSpace(req.URL) == "" {
		missing = append(missing, "url")
	}
	if len(missing) > 0 {
		verb := "is"
		if len(missing) > 1 {
			verb = "are"
		}
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": strings.Join(missing, " and ") + " " + verb + " required",
		})
	}

	// A caller that is not an agent may name the agent to link the server to
	// in registeredByAgent. The value is used for connection tracking only: it
	// leaves agentProved false, so the server is stored pending, as on a
	// registration that names no agent. An authenticated agent is linked as
	// itself, and the body value is not read for it: it replaces nothing and
	// proves nothing.
	//
	// SECURITY (defect #18): the body-supplied agent ID is attacker-controlled.
	// Before this check, an SDK token for org A could register an MCP linked to
	// an agent in org B by passing B's agent UUID in RegisteredByAgent. Verify
	// the referenced agent belongs to the caller's org; if not (or the agent
	// does not exist), silently drop the link (treat it as if the field was
	// not supplied) rather than 404 the whole request — the MCP registration
	// itself is otherwise valid.
	if req.RegisteredByAgent != "" && agentID == nil {
		if parsedAgentID, err := uuid.Parse(req.RegisteredByAgent); err == nil {
			if agent, err := h.getAgentRepository().GetByID(parsedAgentID); err == nil && agent != nil && agent.OrganizationID == orgID {
				agentID = &parsedAgentID
			}
		}
	}

	// ✅ Extract SDK token ID from context (set by SDK token tracking middleware)
	var sdkTokenID *uuid.UUID
	if sdkTokenIDLocal := c.Locals("sdk_token_id"); sdkTokenIDLocal != nil {
		if tokenIDStr, ok := sdkTokenIDLocal.(string); ok && tokenIDStr != "" {
			if parsedID, err := uuid.Parse(tokenIDStr); err == nil {
				sdkTokenID = &parsedID
			}
		}
	}

	// ✅ Extract API key ID from context (set by API key middleware)
	var apiKeyID *uuid.UUID
	if apiKeyIDLocal := c.Locals("api_key_id"); apiKeyIDLocal != nil {
		if apiKeyIDVal, ok := apiKeyIDLocal.(uuid.UUID); ok {
			apiKeyID = &apiKeyIDVal
		}
	}

	// SECURITY: No error logging to prevent information leakage
	server, err := h.getMCPService().CreateMCPServer(withTransitionActor(c), &req, orgID, userID, agentID, agentProved, sdkTokenID, apiKeyID)
	if err != nil {
		// Return 409 Conflict for duplicate URL errors - include existing server ID for SDK
		if err.Error() == "mcp server with this URL already exists" {
			response := fiber.Map{
				"error": "mcp server with this URL already exists",
			}
			// ✅ Include existing server ID so SDK can still use it for attestation
			if server != nil {
				response["existingId"] = server.ID.String()
				response["name"] = server.Name
			}
			return c.Status(fiber.StatusConflict).JSON(response)
		}

		if errors.Is(err, application.ErrPublicKeyNotAccepted) {
			return publicKeyNotAccepted(c)
		}
		if refusal := packageIdentityRefusal(err); refusal != "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": refusal})
		}

		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Log audit
	if err := h.getAuditService().LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionCreate,
		"mcp_server",
		server.ID,
		c.IP(),
		c.Get("User-Agent"),
		map[string]interface{}{
			"serverName":         server.Name,
			"serverUrl":          server.URL,
			"authMethod":         c.Locals("auth_method"), // Ed25519 or JWT
			"status":             server.Status,
			"verificationMethod": server.VerificationMethod,
		},
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.Status(fiber.StatusCreated).JSON(server)
}

// registeringAgentIsRouteAgent reports whether the authenticated agent's
// proof counts for the registration, given what the route says about the
// registering agent.
//
// routeNamesAgent is false on a route whose path names no agent (POST
// /api/v1/mcp-servers): the authenticated agent stands for itself, and the
// answer is true. routeAgent is not read.
//
// routeNamesAgent is true on a route whose path names the registering agent
// (POST /sdk-api/agents/:id/mcp-servers), and routeAgent is the text of that
// path parameter: the answer is true only when the text parses as a UUID and
// equals the authenticated agent. The proof of one agent is not a proof for
// another, and an empty or malformed text is not a proof. The route's
// AgentPathBinding refuses such a request before the handler; this holds if a
// mount ever lacks the binding.
//
// Whether the route names an agent is told by the handler mounted on it, and
// is not inferred from the text.
func registeringAgentIsRouteAgent(routeNamesAgent bool, routeAgent string, principalID uuid.UUID) bool {
	if !routeNamesAgent {
		return true
	}
	routeAgentID, err := uuid.Parse(routeAgent)
	return err == nil && routeAgentID == principalID
}

// ListMCPServers lists all MCP servers for the organization
// @Summary List MCP servers
// @Description Get all MCP servers for the authenticated organization
// @Tags mcp-servers
// @Produce json
// @Success 200 {object} map[string]interface{}
// @Failure 500 {object} map[string]interface{}
// @Router /api/v1/mcp-servers [get]
func (h *MCPHandler) ListMCPServers(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}

	mcpSvc := h.getMCPService()
	servers, err := mcpSvc.ListMCPServers(c.Context(), orgID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch MCP servers",
		})
	}

	// Prefetch tags and capabilities for the whole page in one query
	// each, instead of two queries per server (the old 1+2N pattern).
	serverIDs := make([]uuid.UUID, len(servers))
	for i, server := range servers {
		serverIDs[i] = server.ID
	}

	var tagsByServer map[uuid.UUID][]*domain.Tag
	if tagSvc := h.getTagService(); tagSvc != nil {
		// Log error but don't fail - servers degrade to empty tags
		tagsByServer, _ = tagSvc.GetMCPServerTagsByServerIDs(c.Context(), serverIDs)
	}

	capsByServer := map[uuid.UUID][]*domain.MCPServerCapability{}
	if capSvc := h.getMCPCapabilityService(); capSvc != nil {
		// Log error but don't fail - servers degrade to a zero tool count
		if fetched, err := capSvc.GetCapabilitiesByServerIDs(c.Context(), serverIDs); err == nil && fetched != nil {
			capsByServer = fetched
		}
	}

	enriched := make([]fiber.Map, 0, len(servers))
	for _, server := range servers {
		serverMap := mcpServerResponse(server, tagsByServer[server.ID])

		// ✅ Add actual tool count from mcp_server_capabilities table
		// (count only tools, not prompts/resources)
		toolCount := 0
		for _, cap := range capsByServer[server.ID] {
			if cap.CapabilityType == "tool" {
				toolCount++
			}
		}
		serverMap["toolCount"] = toolCount

		enriched = append(enriched, serverMap)
	}

	return c.JSON(fiber.Map{
		"mcpServers": enriched,
		"total":      len(enriched),
	})
}

// GetMCPServer retrieves a single MCP server
// @Summary Get MCP server
// @Description Get details of a specific MCP server
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Success 200 {object} domain.MCPServer
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id} [get]
func (h *MCPHandler) GetMCPServer(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	server := LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}

	// ✅ Enrich response with tags
	return c.JSON(h.enrichMCPServerResponse(c, server))
}

// GetMCPServerByName retrieves an MCP server by name (for SDK capability caching)
// @Summary Get MCP server by name
// @Description Get details of an MCP server by name - useful for SDK capability caching
// @Tags mcp-servers
// @Produce json
// @Param name query string true "MCP Server name"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/by-name [get]
func (h *MCPHandler) GetMCPServerByName(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	name := c.Query("name")
	if name == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Name query parameter is required",
		})
	}
	// name reaches the lookup as a text parameter.
	if queryTextError("name", name) != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": queryTextMessage("name")})
	}

	mcpSvc := h.getMCPService()
	server, err := mcpSvc.GetMCPServerByName(c.Context(), orgID, name)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error":   "MCP server not found",
			"name":    name,
			"message": "No cached capabilities available - SDK should run local discovery",
		})
	}

	// Return server with capabilities (for SDK caching)
	return c.JSON(fiber.Map{
		"id":                    server.ID,
		"name":                  server.Name,
		"url":                   server.URL,
		"capabilities":          server.Capabilities,
		"hasCachedCapabilities": len(server.Capabilities) > 0,
		"toolCount":             len(server.Capabilities),
	})
}

// UpdateMCPServer updates an MCP server
// @Summary Update MCP server
// @Description Update an existing MCP server
// @Tags mcp-servers
// @Accept json
// @Produce json
// @Param id path string true "MCP Server ID"
// @Param request body application.UpdateMCPServerRequest true "Updated MCP server details"
// @Success 200 {object} domain.MCPServer
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id} [put]
func (h *MCPHandler) UpdateMCPServer(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	userID := c.Locals("user_id").(uuid.UUID)
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	var req application.UpdateMCPServerRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// Verify server belongs to organization first
	if LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), serverID, orgID, mcpServerOrgID) == nil {
		return nil
	}

	outcome, err := h.mcpService.UpdateMCPServerWithOutcome(c.Context(), serverID, &req)
	if err != nil {
		if errors.Is(err, application.ErrPublicKeyNotAccepted) {
			return publicKeyNotAccepted(c)
		}
		if refusal := packageIdentityRefusal(err); refusal != "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": refusal})
		}
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}
	// The row as stored: a change of URL, public key or verification URL has
	// returned the server to pending, and the answer shows it.
	server := outcome.Server

	// Log audit
	if err := h.auditService.LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionUpdate,
		"mcp_server",
		server.ID,
		c.IP(),
		c.Get("User-Agent"),
		mcpServerUpdateAuditMetadata(outcome),
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.JSON(server)
}

// packageIdentityRefusal is the line a route answers, with 400, when the
// service refused the package ecosystem or package name of a request, and the
// empty text for any other error. The line is one of two fixed sentences that
// name the member; nothing the caller sent is copied into it.
func packageIdentityRefusal(err error) string {
	switch {
	case errors.Is(err, domain.ErrMCPPackageEcosystemNotAccepted):
		return domain.ErrMCPPackageEcosystemNotAccepted.Error()
	case errors.Is(err, domain.ErrMCPPackageNameNotAccepted):
		return domain.ErrMCPPackageNameNotAccepted.Error()
	}
	return ""
}

// mcpServerUpdateAuditMetadata is the metadata of the audit row of an MCP
// server update. It says whether the update withdrew the server's
// verification and, for each of the URL, the verification URL and the public
// key the update changed, what the record held before and holds now, so a
// reader of the audit trail can see what the server pointed at when it was
// verified. A public key is recorded as a fingerprint, never as the key.
func mcpServerUpdateAuditMetadata(outcome *domain.MCPServerUpdateOutcome) map[string]interface{} {
	metadata := map[string]interface{}{
		"serverName":            outcome.Server.Name,
		"verificationWithdrawn": outcome.VerificationWithdrawn,
	}
	if outcome.EndpointChanged() {
		metadata["attestationsInvalidated"] = outcome.AttestationsInvalidated
	}
	if outcome.URLChanged {
		metadata["previousUrl"] = outcome.PreviousURL
		metadata["newUrl"] = outcome.Server.URL
	}
	if outcome.VerificationURLChanged {
		metadata["previousVerificationUrl"] = outcome.PreviousVerificationURL
		metadata["newVerificationUrl"] = outcome.Server.VerificationURL
	}
	if outcome.PublicKeyChanged {
		metadata["previousPublicKeyFingerprint"] = mcpPublicKeyFingerprint(outcome.PreviousPublicKey)
		metadata["newPublicKeyFingerprint"] = mcpPublicKeyFingerprint(outcome.Server.PublicKey)
	}
	return metadata
}

// mcpPublicKeyFingerprint is the first 16 hexadecimal digits of the SHA-256 of
// a stored public key's text: enough to tell two keys apart in the audit
// trail, without the key. No key gives the empty text.
func mcpPublicKeyFingerprint(publicKey string) string {
	if publicKey == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(publicKey))
	return hex.EncodeToString(sum[:8])
}

// DeleteMCPServer deletes an MCP server
// @Summary Delete MCP server
// @Description Delete an MCP server
// @Tags mcp-servers
// @Param id path string true "MCP Server ID"
// @Success 204
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id} [delete]
func (h *MCPHandler) DeleteMCPServer(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	userID := c.Locals("user_id").(uuid.UUID)
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	// Verify server belongs to organization first
	if LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), serverID, orgID, mcpServerOrgID) == nil {
		return nil
	}

	if err := h.mcpService.DeleteMCPServer(c.Context(), serverID); err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Log audit
	if err := h.auditService.LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionDelete,
		"mcp_server",
		serverID,
		c.IP(),
		c.Get("User-Agent"),
		nil,
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.SendStatus(fiber.StatusNoContent)
}

// VerifyMCPServer performs cryptographic verification of an MCP server
// @Summary Verify MCP server
// @Description Perform cryptographic verification of an MCP server
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/verify [post]
func (h *MCPHandler) VerifyMCPServer(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	userID := c.Locals("user_id").(uuid.UUID)
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	mcpSvc := h.getMCPService()
	auditSvc := h.getAuditService()

	// Verify server belongs to organization first
	server := LoadOwned(c, h.mcpServerLoader(c, mcpSvc), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}

	// Generate verification challenge
	challenge, err := mcpSvc.GenerateVerificationChallenge(c.Context(), serverID)
	if err != nil {
		log.Printf("mcp server %s: failed to generate verification challenge: %v", serverID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to generate verification challenge",
		})
	}

	// Perform verification with user context
	if err := mcpSvc.VerifyMCPServer(c.Context(), serverID, userID, c.IP()); err != nil {
		// Verification failed (e.g. DNS resolution, unreachable server) -- return
		// structured failure response instead of 500 so callers can inspect the result.
		// The reason can name the address a refused connection was aimed at, and
		// the organization's members read the audit log, so the reason stays in
		// the server log.
		log.Printf("mcp server %s: verification failed: %v", serverID, err)
		if err := auditSvc.LogAction(
			c.Context(),
			orgID,
			userID,
			domain.AuditActionVerify,
			"mcp_server",
			server.ID,
			c.IP(),
			c.Get("User-Agent"),
			map[string]interface{}{
				"serverName": server.Name,
				"status":     "unreachable",
			},
		); err != nil {
			logAuditFailure(c, err)
		}

		return c.JSON(fiber.Map{
			"verified":  false,
			"status":    "unreachable",
			"message":   "Verification failed: server is unreachable",
			"checkedAt": time.Now(),
		})
	}

	// Get updated server to return in response
	server, _ = mcpSvc.GetMCPServer(c.Context(), serverID)

	// Log audit
	if err := auditSvc.LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionVerify,
		"mcp_server",
		server.ID,
		c.IP(),
		c.Get("User-Agent"),
		map[string]interface{}{
			"serverName": server.Name,
			"trustScore": server.TrustScore,
			"challenge":  challenge,
		},
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.JSON(fiber.Map{
		"verified":        true,
		"trustScore":      server.TrustScore,
		"verifiedAt":      server.LastVerifiedAt,
		"challenge":       challenge,
		"verificationUrl": server.VerificationURL,
	})
}

// AddPublicKey adds a public key to an MCP server
// @Summary Add public key
// @Description Add a public key to an MCP server for cryptographic verification
// @Tags mcp-servers
// @Accept json
// @Produce json
// @Param id path string true "MCP Server ID"
// @Param request body application.AddPublicKeyRequest true "Public key details"
// @Success 201 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/keys [post]
func (h *MCPHandler) AddPublicKey(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	userID := c.Locals("user_id").(uuid.UUID)
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	var req application.AddPublicKeyRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// Verify server belongs to organization first
	server := LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}

	if err := h.mcpService.AddPublicKey(c.Context(), serverID, &req); err != nil {
		if errors.Is(err, application.ErrPublicKeyNotAccepted) {
			return publicKeyNotAccepted(c)
		}
		if errors.Is(err, application.ErrPublicKeyTypeNotSupported) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error": `keyType must be "ed25519"`,
			})
		}
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Log audit
	if err := h.auditService.LogAction(
		c.Context(),
		orgID,
		userID,
		domain.AuditActionUpdate,
		"mcp_server",
		serverID,
		c.IP(),
		c.Get("User-Agent"),
		map[string]interface{}{
			"action":  "add_public_key",
			"keyType": req.KeyType,
		},
	); err != nil {
		logAuditFailure(c, err)
	}

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"message":  "Public key added successfully",
		"serverId": serverID,
		"keyType":  req.KeyType,
	})
}

// GetVerificationStatus retrieves the verification status of an MCP server
// @Summary Get verification status
// @Description Get the current verification status of an MCP server
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Success 200 {object} domain.MCPServerVerificationStatus
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/verification-status [get]
func (h *MCPHandler) GetVerificationStatus(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	// Verify server belongs to organization first
	server := LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}

	status, err := h.mcpService.GetVerificationStatus(c.Context(), serverID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to get verification status",
		})
	}

	return c.JSON(status)
}

// GetMCPServerCapabilities retrieves all capabilities for an MCP server
// @Summary Get MCP server capabilities
// @Description Get all detected capabilities for an MCP server (tools, resources, prompts)
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/capabilities [get]
func (h *MCPHandler) GetMCPServerCapabilities(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	// Verify server belongs to organization first
	mcpSvc := h.getMCPService()
	server := LoadOwned(c, h.mcpServerLoader(c, mcpSvc), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}

	// Fetch detailed capabilities from mcp_server_capabilities table
	capSvc := h.getMCPCapabilityService()
	capabilities, err := capSvc.GetCapabilities(c.Context(), serverID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch capabilities",
		})
	}

	// Return detailed capabilities with full metadata
	return c.JSON(fiber.Map{
		"capabilities": capabilities,
		"total":        len(capabilities),
	})
}

// DetectCapabilities manually triggers capability detection for an MCP server
// @Summary Detect capabilities
// @Description Manually trigger capability detection from the MCP server
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/detect-capabilities [post]
func (h *MCPHandler) DetectCapabilities(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	// Verify server belongs to organization first
	server := LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}

	capabilitySvc := h.getMCPCapabilityService()

	// Trigger capability detection
	if err := capabilitySvc.DetectCapabilities(c.Context(), serverID); err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Fetch the newly detected capabilities
	capabilities, err := capabilitySvc.GetCapabilities(c.Context(), serverID)
	if err != nil {
		log.Printf("mcp server %s: failed to fetch capabilities after detection: %v", serverID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch capabilities after detection",
		})
	}

	return c.JSON(fiber.Map{
		"success":      true,
		"message":      "Capabilities detected successfully",
		"capabilities": capabilities,
		"total":        len(capabilities),
	})
}

// GetMCPServerAgents retrieves all agents that talk to an MCP server
// @Summary Get agents for MCP server
// @Description Get all agents that are configured to communicate with this MCP server
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/agents [get]
func (h *MCPHandler) GetMCPServerAgents(c fiber.Ctx) error {
	log.Printf("GetMCPServerAgents: HANDLER CALLED")
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	log.Printf("GetMCPServerAgents: serverID=%s, orgID=%s", serverID, orgID)

	// Verify server belongs to organization first
	mcpSvc := h.getMCPService()
	server := LoadOwned(c, h.mcpServerLoader(c, mcpSvc), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}
	log.Printf("GetMCPServerAgents: Found MCP server '%s' (orgID=%s)", server.Name, server.OrganizationID)

	// Fetch agents that have this MCP server in their talks_to array
	// Try both by ID and by NAME (agents often use names, not IDs)
	log.Printf("GetMCPServerAgents: Searching for agents by MCP server ID and name...")
	agentRepo := h.getAgentRepository()
	agentsByID, err := agentRepo.GetByMCPServer(serverID, orgID)
	if err != nil {
		log.Printf("GetMCPServerAgents: Failed to fetch agents by ID: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch agents by ID",
		})
	}
	log.Printf("GetMCPServerAgents: Found %d agents by ID", len(agentsByID))

	agentsByName, err := agentRepo.GetByMCPServerName(server.Name, orgID)
	if err != nil {
		log.Printf("GetMCPServerAgents: Failed to fetch agents by name: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch agents by name",
		})
	}
	log.Printf("GetMCPServerAgents: Found %d agents by name", len(agentsByName))

	// Combine and deduplicate
	agentMap := make(map[uuid.UUID]*domain.Agent)
	for _, agent := range agentsByID {
		agentMap[agent.ID] = agent
	}
	for _, agent := range agentsByName {
		agentMap[agent.ID] = agent
	}

	agents := make([]*domain.Agent, 0, len(agentMap))
	for _, agent := range agentMap {
		agents = append(agents, agent)
	}

	// Map to simple response with just the info needed for the modal
	agentSummaries := make([]fiber.Map, 0, len(agents))
	for _, agent := range agents {
		agentSummaries = append(agentSummaries, fiber.Map{
			"id":          agent.ID,
			"name":        agent.Name,
			"displayName": agent.DisplayName,
			"agentType":   agent.AgentType,
			"status":      agent.Status,
		})
	}

	return c.JSON(fiber.Map{
		"agents": agentSummaries,
		"total":  len(agentSummaries),
	})
}

// GetMCPVerificationEvents retrieves verification events for a specific MCP server
// @Summary Get MCP server verification events
// @Description Get all verification events for a specific MCP server with pagination
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Param limit query int false "Number of events to return" default(50)
// @Param offset query int false "Number of events to skip" default(0)
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/verification-events [get]
func (h *MCPHandler) GetMCPVerificationEvents(c fiber.Ctx) error {
	orgID, err := RequireOrganizationID(c)
	if err != nil {
		return err
	}
	serverID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	// Verify server belongs to organization first
	server := LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), serverID, orgID, mcpServerOrgID)
	if server == nil {
		return nil
	}

	// Parse pagination parameters
	limit := 50
	if limitStr := c.Query("limit"); limitStr != "" {
		if parsedLimit, err := strconv.Atoi(limitStr); err == nil && parsedLimit > 0 && parsedLimit <= 100 {
			limit = parsedLimit
		}
	}

	offset := 0
	if offsetStr := c.Query("offset"); offsetStr != "" {
		if parsedOffset, err := strconv.Atoi(offsetStr); err == nil && parsedOffset >= 0 {
			offset = parsedOffset
		}
	}

	// Get verification events for this MCP server
	events, total, err := h.verificationEventRepository.GetByMCPServer(serverID, limit, offset)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch verification events",
		})
	}

	return c.JSON(fiber.Map{
		"events": events,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// GetMCPAuditLogs retrieves audit logs for a specific MCP server
// @Summary Get MCP server audit logs
// @Description Get all audit logs for a specific MCP server with pagination
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Param limit query int false "Number of logs to return" default(50)
// @Param offset query int false "Number of logs to skip" default(0)
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// VerifyMCPAction verifies if an MCP server can perform the requested action
// @Summary Verify MCP capability authorization
// @Description Verify if an MCP server is authorized to use a specific capability
// @Tags mcp-servers
// @Accept json
// @Produce json
// @Param id path string true "MCP Server ID"
// @Param request body VerifyMCPCapabilityRequest true "Capability verification request"
// @Success 200 {object} VerifyCapabilityResponse
// @Failure 403 {object} ErrorResponse "Capability denied"
// @Router /mcp-servers/{id}/verify-capability [post]
func (h *MCPHandler) VerifyMCPCapability(c fiber.Ctx) error {
	mcpID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP ID",
		})
	}

	var req struct {
		Capability    string                 `json:"capability"`    // "db:query", "api:call", "file:access"
		Resource      string                 `json:"resource"`      // e.g., "SELECT * FROM table" or "POST /api/endpoint"
		TargetService string                 `json:"targetService"` // e.g., "postgresql://prod-db"
		Metadata      map[string]interface{} `json:"metadata"`
	}

	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	// The server must belong to the caller's organization (#358). Without
	// this, any authenticated user could probe another organization's server
	// and write a verification event into that organization's audit trail.
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}
	mcpSvc := h.getMCPService()
	if LoadOwned(c, h.mcpServerLoader(c, mcpSvc), mcpID, orgID, mcpServerOrgID) == nil {
		return nil
	}

	// Verify MCP capability
	decision, reason, auditID, err := mcpSvc.VerifyMCPCapability(
		c.Context(),
		mcpID,
		req.Capability,
		req.Resource,
		req.TargetService,
		req.Metadata,
	)

	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Verification failed",
		})
	}

	if !decision {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"allowed": false,
			"reason":  reason,
			"auditId": auditID,
		})
	}

	return c.JSON(fiber.Map{
		"allowed": true,
		"reason":  reason,
		"auditId": auditID,
	})
}

// GetConnectedAgents returns all agents using an MCP server
// @Summary Get connected agents
// @Description Get list of agents that use this MCP server
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]interface{}
// @Failure 404 {object} map[string]interface{}
// @Router /api/v1/mcp-servers/{id}/connected-agents [get]
func (h *MCPHandler) GetConnectedAgents(c fiber.Ctx) error {
	mcpServerID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	// Get connected agents
	// Scoped to the caller's organization (#358); not mounted today, but a
	// handler that answers for any server ID must not become reachable as is.
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}
	mcpSvc := h.getMCPService()
	if LoadOwned(c, h.mcpServerLoader(c, mcpSvc), mcpServerID, orgID, mcpServerOrgID) == nil {
		return nil
	}
	agents, err := mcpSvc.GetConnectedAgents(c.Context(), mcpServerID)
	if err != nil {
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	return c.JSON(fiber.Map{
		"connectedAgents": agents,
		"count":           len(agents),
	})
}

// GetMCPServerAuditLogs returns a unified audit timeline for a specific MCP server
// @Summary Get MCP server audit logs
// @Description Get a unified audit timeline including audit logs, attestation events, and capability changes. Only an admin's audit events carry ipAddress and metadata; every other caller gets each audit event without them.
// @Tags mcp-servers
// @Produce json
// @Param id path string true "MCP Server ID"
// @Param limit query int false "Number of logs to return (default: 50, max: 100)"
// @Param offset query int false "Offset for pagination (default: 0)"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]string "Invalid MCP server ID"
// @Failure 404 {object} map[string]string "MCP server not found in the caller's organization"
// @Router /api/v1/mcp-servers/{id}/audit-logs [get]
func (h *MCPHandler) GetMCPServerAuditLogs(c fiber.Ctx) error {
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	mcpServerID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid MCP server ID",
		})
	}

	// Parse pagination parameters
	limit := 50 // default
	if limitStr := c.Query("limit"); limitStr != "" {
		if _, err := fmt.Sscanf(limitStr, "%d", &limit); err == nil {
			if limit > 100 {
				limit = 100 // enforce max
			}
			if limit < 1 {
				limit = 50 // reset to default
			}
		}
	}

	offset := 0 // default
	if offsetStr := c.Query("offset"); offsetStr != "" {
		if _, err := fmt.Sscanf(offsetStr, "%d", &offset); err != nil || offset < 0 {
			offset = 0 // read an offset that is negative or not a number as the first page
		}
	}

	// Verify MCP server belongs to organization. An unknown ID and another
	// organization's ID get the same 404, so the response does not reveal
	// which server IDs exist.
	mcpServer := LoadOwned(c, h.mcpServerLoader(c, h.getMCPService()), mcpServerID, orgID, mcpServerOrgID)
	if mcpServer == nil {
		return nil
	}

	// Build unified timeline from multiple sources
	type TimelineEvent struct {
		ID          string                 `json:"id"`
		EventType   string                 `json:"eventType"` // "audit", "attestation", "capability"
		Action      string                 `json:"action"`    // create, update, verify, attest, revoke, etc.
		Timestamp   interface{}            `json:"timestamp"`
		ActorType   string                 `json:"actorType"` // "user", "agent", "system"
		ActorID     *string                `json:"actorId,omitempty"`
		ActorName   string                 `json:"actorName,omitempty"`
		Description string                 `json:"description"`
		Metadata    map[string]interface{} `json:"metadata,omitempty"`
		IPAddress   string                 `json:"ipAddress,omitempty"`
	}

	timeline := make([]TimelineEvent, 0)

	// 1. Get audit logs
	logs, _, err := h.getAuditService().GetAuditLogs(
		c.Context(),
		orgID,
		"",           // action filter (empty = all)
		"mcp_server", // entity_type
		&mcpServerID, // entity_id filter
		nil,          // user_id filter (nil = all users)
		nil,          // start_date
		nil,          // end_date
		100,          // Get more, we'll combine and re-sort
		0,
	)
	if err == nil && logs != nil {
		// The address and metadata of an audit record go to admins only; see
		// callerSeesAuditRequestDetail.
		seesRequestDetail := callerSeesAuditRequestDetail(c)
		for _, log := range logs {
			actorType, actorID, actorName := auditTimelineActor(log)

			// Build description based on action
			description := h.buildAuditDescription(string(log.Action), mcpServer.Name, log.Metadata)

			event := TimelineEvent{
				ID:          log.ID.String(),
				EventType:   "audit",
				Action:      string(log.Action),
				Timestamp:   log.Timestamp,
				ActorType:   actorType,
				ActorID:     actorID,
				ActorName:   actorName,
				Description: description,
			}
			if seesRequestDetail {
				event.Metadata = log.Metadata
				event.IPAddress = log.IPAddress
			}
			timeline = append(timeline, event)
		}
	}

	// 2. Get attestation events (if attestation service is available)
	if attSvc := h.getAttestationService(); attSvc != nil {
		attestations, _, _, err := attSvc.GetMCPAttestations(c.Context(), mcpServerID)
		if err == nil && attestations != nil {
			for _, att := range attestations {
				actorType := "agent"
				actorID := att.AgentID.String()
				actorName := att.AgentName
				if actorName == "" {
					actorName = "Agent"
				}

				action := "attest"
				if !att.IsValid {
					action = "attestation_expired"
				}

				description := fmt.Sprintf("%s attested to %s", actorName, mcpServer.Name)
				if !att.IsValid {
					description = fmt.Sprintf("Attestation from %s expired", actorName)
				}

				metadata := map[string]interface{}{
					"agentTrustScore":     att.AgentTrustScore,
					"healthCheckPassed":   att.HealthCheckPassed,
					"connectionLatencyMs": att.ConnectionLatencyMs,
					"isValid":             att.IsValid,
				}
				if len(att.CapabilitiesConfirmed) > 0 {
					metadata["capabilitiesConfirmed"] = att.CapabilitiesConfirmed
				}

				timeline = append(timeline, TimelineEvent{
					ID:          att.ID.String(),
					EventType:   "attestation",
					Action:      action,
					Timestamp:   att.VerifiedAt,
					ActorType:   actorType,
					ActorID:     &actorID,
					ActorName:   actorName,
					Description: description,
					Metadata:    metadata,
				})
			}
		}
	}

	// 3. Get capability detection events (from capability service)
	if capSvc := h.getMCPCapabilityService(); capSvc != nil {
		capabilities, err := capSvc.GetCapabilities(c.Context(), mcpServerID)
		if err == nil && capabilities != nil {
			for _, cap := range capabilities {
				description := fmt.Sprintf("Capability '%s' (%s) detected", cap.Name, cap.CapabilityType)

				timeline = append(timeline, TimelineEvent{
					ID:          cap.ID.String(),
					EventType:   "capability",
					Action:      "capability_detected",
					Timestamp:   cap.DetectedAt,
					ActorType:   "system",
					ActorName:   "MCP Discovery",
					Description: description,
					Metadata: map[string]interface{}{
						"capabilityName": cap.Name,
						"capabilityType": cap.CapabilityType,
						"description":    cap.Description,
						"isActive":       cap.IsActive,
					},
				})
			}
		}
	}

	// Sort by timestamp (most recent first) - using a simple bubble sort for clarity
	// In production, you might use sort.Slice with proper timestamp comparison
	for i := 0; i < len(timeline)-1; i++ {
		for j := 0; j < len(timeline)-i-1; j++ {
			// Compare timestamps - handle different timestamp types
			t1 := h.getTimestamp(timeline[j].Timestamp)
			t2 := h.getTimestamp(timeline[j+1].Timestamp)
			if t1.Before(t2) {
				timeline[j], timeline[j+1] = timeline[j+1], timeline[j]
			}
		}
	}

	// Apply pagination
	total := len(timeline)
	if offset >= total {
		timeline = []TimelineEvent{}
	} else {
		end := offset + limit
		if end > total {
			end = total
		}
		timeline = timeline[offset:end]
	}

	return c.JSON(fiber.Map{
		"logs":   timeline,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// auditTimelineActor names the party an audit row's act belongs to on an MCP
// server's timeline: the row's own actorType, the id that type names, and a
// display name.
func auditTimelineActor(log *domain.AuditLog) (actorType string, actorID *string, actorName string) {
	kind := log.ActorType()
	if id := log.ActorID(); id != nil {
		idStr := id.String()
		actorID = &idStr
	}
	switch kind {
	case domain.AuditActorAgent:
		actorName = log.AgentName
		if actorName == "" {
			actorName = "Agent"
		}
	case domain.AuditActorUser:
		actorName = log.UserName
		if actorName == "" {
			actorName = "User"
		}
	default:
		actorName = "System"
	}
	return string(kind), actorID, actorName
}

// buildAuditDescription creates a human-readable description for audit events
func (h *MCPHandler) buildAuditDescription(action, serverName string, metadata map[string]interface{}) string {
	switch action {
	case "create":
		return fmt.Sprintf("MCP server '%s' was registered", serverName)
	case "update":
		return fmt.Sprintf("MCP server '%s' was updated", serverName)
	case "delete":
		return fmt.Sprintf("MCP server '%s' was deleted", serverName)
	case "verify":
		return fmt.Sprintf("MCP server '%s' verification requested", serverName)
	case "attest":
		return fmt.Sprintf("Attestation submitted for '%s'", serverName)
	case "revoke":
		if reason, ok := metadata["reason"].(string); ok {
			return fmt.Sprintf("Attestation revoked: %s", reason)
		}
		return "Attestation revoked"
	default:
		return fmt.Sprintf("Action '%s' performed on '%s'", action, serverName)
	}
}

// getTimestamp extracts time.Time from various timestamp types
func (h *MCPHandler) getTimestamp(ts interface{}) time.Time {
	switch v := ts.(type) {
	case time.Time:
		return v
	case *time.Time:
		if v != nil {
			return *v
		}
	case string:
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t
		}
	}
	return time.Time{}
}

// publicKeyNotAccepted answers a request whose Ed25519 public key is refused;
// nothing was stored.
func publicKeyNotAccepted(c fiber.Ctx) error {
	return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
		"error": "publicKey must be a base64-encoded 32-byte Ed25519 public key",
	})
}
