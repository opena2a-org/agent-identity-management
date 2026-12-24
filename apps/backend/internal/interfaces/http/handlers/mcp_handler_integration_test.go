package handlers

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ===========================
// MCPHandler Integration Tests
// ===========================
// These tests use mock implementations via NewMCPHandlerWithInterfaces

// Helper to create an MCPHandler with mocks for integration tests
func createMCPHandlerWithMocks(
	mcpService MCPServicerExtended,
	mcpCapabilityService MCPCapabilityServicer,
	auditService AuditServicer,
	agentRepository AgentRepositoryer,
	verificationEventRepository VerificationEventRepositoryer,
	tagService TagServicer,
	attestationService MCPAttestationServicerExtended,
) *MCPHandler {
	return NewMCPHandlerWithInterfaces(
		mcpService,
		mcpCapabilityService,
		auditService,
		agentRepository,
		verificationEventRepository,
		tagService,
		attestationService,
	)
}

// ===========================
// ListMCPServers Tests
// ===========================

func TestMCPHandler_ListMCPServers_Success(t *testing.T) {
	orgID := uuid.New()
	serverID1 := uuid.New()
	serverID2 := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		ListMCPServersFunc: func(ctx context.Context, oID uuid.UUID) ([]*domain.MCPServer, error) {
			return []*domain.MCPServer{
				{ID: serverID1, OrganizationID: oID, Name: "Server1", Status: domain.MCPServerStatusVerified},
				{ID: serverID2, OrganizationID: oID, Name: "Server2", Status: domain.MCPServerStatusPending},
			}, nil
		},
	}

	mockCapabilityService := &MockMCPCapabilityServiceImpl{
		GetCapabilitiesFunc: func(ctx context.Context, mcpServerID uuid.UUID) ([]*domain.MCPServerCapability, error) {
			return []*domain.MCPServerCapability{
				{ID: uuid.New(), CapabilityType: "tool", Name: "test-tool"},
			}, nil
		},
	}

	mockTagService := &MockTagServiceImpl{
		GetMCPServerTagsFunc: func(ctx context.Context, mcpServerID uuid.UUID) ([]*domain.Tag, error) {
			return []*domain.Tag{}, nil
		},
	}

	handler := createMCPHandlerWithMocks(
		mockMCPService,
		mockCapabilityService,
		nil,
		nil,
		nil,
		mockTagService,
		nil,
	)

	app := fiber.New()
	app.Get("/mcp-servers", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.ListMCPServers(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, float64(2), result["total"])
	servers := result["mcpServers"].([]interface{})
	assert.Len(t, servers, 2)
}

func TestMCPHandler_ListMCPServers_ServiceError(t *testing.T) {
	orgID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		ListMCPServersFunc: func(ctx context.Context, oID uuid.UUID) ([]*domain.MCPServer, error) {
			return nil, assert.AnError
		},
	}

	handler := createMCPHandlerWithMocks(
		mockMCPService,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	app := fiber.New()
	app.Get("/mcp-servers", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.ListMCPServers(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusInternalServerError, resp.StatusCode)
}

// TestMCPHandler_ListMCPServers_BulkPrefetch locks the N+1 fix: the list
// path must use the bulk tag/capability queries (keyed by server) and must
// NOT fall back to a per-server query inside the loop.
func TestMCPHandler_ListMCPServers_BulkPrefetch(t *testing.T) {
	orgID := uuid.New()
	serverID1 := uuid.New()
	serverID2 := uuid.New()
	tagID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		ListMCPServersFunc: func(ctx context.Context, oID uuid.UUID) ([]*domain.MCPServer, error) {
			return []*domain.MCPServer{
				{ID: serverID1, OrganizationID: oID, Name: "Server1", Status: domain.MCPServerStatusVerified},
				{ID: serverID2, OrganizationID: oID, Name: "Server2", Status: domain.MCPServerStatusPending},
			}, nil
		},
	}

	mockCapabilityService := &MockMCPCapabilityServiceImpl{
		// Per-server query must never be called from the list path.
		GetCapabilitiesFunc: func(ctx context.Context, mcpServerID uuid.UUID) ([]*domain.MCPServerCapability, error) {
			t.Errorf("per-server GetCapabilities called for %s; list path must use the bulk query", mcpServerID)
			return nil, nil
		},
		GetCapabilitiesByServerIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]*domain.MCPServerCapability, error) {
			assert.ElementsMatch(t, []uuid.UUID{serverID1, serverID2}, ids)
			return map[uuid.UUID][]*domain.MCPServerCapability{
				serverID1: {
					{ID: uuid.New(), CapabilityType: "tool", Name: "tool-a"},
					{ID: uuid.New(), CapabilityType: "tool", Name: "tool-b"},
					{ID: uuid.New(), CapabilityType: "prompt", Name: "prompt-a"},
				},
			}, nil
		},
	}

	mockTagService := &MockTagServiceImpl{
		GetMCPServerTagsFunc: func(ctx context.Context, mcpServerID uuid.UUID) ([]*domain.Tag, error) {
			t.Errorf("per-server GetMCPServerTags called for %s; list path must use the bulk query", mcpServerID)
			return nil, nil
		},
		GetMCPServerTagsByServerIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]*domain.Tag, error) {
			assert.ElementsMatch(t, []uuid.UUID{serverID1, serverID2}, ids)
			return map[uuid.UUID][]*domain.Tag{
				serverID1: {{ID: tagID, Key: "env", Value: "prod"}},
			}, nil
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, mockCapabilityService, nil, nil, nil, mockTagService, nil)

	app := fiber.New()
	app.Get("/mcp-servers", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.ListMCPServers(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))

	servers := result["mcpServers"].([]interface{})
	require.Len(t, servers, 2)

	byID := map[string]map[string]interface{}{}
	for _, s := range servers {
		m := s.(map[string]interface{})
		byID[m["id"].(string)] = m
	}

	// Server1: 2 tools (prompt excluded) and 1 tag from the bulk maps.
	s1 := byID[serverID1.String()]
	assert.Equal(t, float64(2), s1["toolCount"])
	assert.Len(t, s1["tags"].([]interface{}), 1)

	// Server2: absent from both bulk maps -> zero tools, empty tags.
	s2 := byID[serverID2.String()]
	assert.Equal(t, float64(0), s2["toolCount"])
	assert.Empty(t, s2["tags"].([]interface{}))
}

// TestMCPHandler_ListMCPServers_BulkDegradesOnError locks that a failure of
// either bulk query degrades to empty tags / zero tool count with a 200,
// matching the old per-server behavior.
func TestMCPHandler_ListMCPServers_BulkDegradesOnError(t *testing.T) {
	orgID := uuid.New()
	serverID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		ListMCPServersFunc: func(ctx context.Context, oID uuid.UUID) ([]*domain.MCPServer, error) {
			return []*domain.MCPServer{
				{ID: serverID, OrganizationID: oID, Name: "Server1", Status: domain.MCPServerStatusVerified},
			}, nil
		},
	}
	mockCapabilityService := &MockMCPCapabilityServiceImpl{
		GetCapabilitiesByServerIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]*domain.MCPServerCapability, error) {
			return nil, assert.AnError
		},
	}
	mockTagService := &MockTagServiceImpl{
		GetMCPServerTagsByServerIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]*domain.Tag, error) {
			return nil, assert.AnError
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, mockCapabilityService, nil, nil, nil, mockTagService, nil)

	app := fiber.New()
	app.Get("/mcp-servers", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.ListMCPServers(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
	servers := result["mcpServers"].([]interface{})
	require.Len(t, servers, 1)
	s := servers[0].(map[string]interface{})
	assert.Equal(t, float64(0), s["toolCount"])
	assert.Empty(t, s["tags"].([]interface{}))
}

// ===========================
// GetMCPServer Tests
// ===========================

func TestMCPHandler_GetMCPServer_Success(t *testing.T) {
	orgID := uuid.New()
	serverID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		GetMCPServerFunc: func(ctx context.Context, id uuid.UUID) (*domain.MCPServer, error) {
			return &domain.MCPServer{
				ID:             serverID,
				OrganizationID: orgID,
				Name:           "TestServer",
				Status:         domain.MCPServerStatusVerified,
			}, nil
		},
	}

	mockTagService := &MockTagServiceImpl{
		GetMCPServerTagsFunc: func(ctx context.Context, mcpServerID uuid.UUID) ([]*domain.Tag, error) {
			return []*domain.Tag{
				{ID: uuid.New(), Key: "env", Value: "production"},
			}, nil
		},
	}

	handler := createMCPHandlerWithMocks(
		mockMCPService,
		nil,
		nil,
		nil,
		nil,
		mockTagService,
		nil,
	)

	app := fiber.New()
	app.Get("/mcp-servers/:id", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServer(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/"+serverID.String(), nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, serverID.String(), result["id"])
	assert.Equal(t, "TestServer", result["name"])
}

func TestMCPHandler_GetMCPServer_InvalidID_Integration(t *testing.T) {
	orgID := uuid.New()

	handler := createMCPHandlerWithMocks(nil, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServer(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/invalid-uuid", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

func TestMCPHandler_GetMCPServer_NotFound(t *testing.T) {
	orgID := uuid.New()
	serverID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		GetMCPServerFunc: func(ctx context.Context, id uuid.UUID) (*domain.MCPServer, error) {
			return nil, assert.AnError
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServer(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/"+serverID.String(), nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusNotFound, resp.StatusCode)
}

// Another organization's server answers 404, the same as an unknown ID, so
// the response does not confirm that the ID exists.
func TestMCPHandler_GetMCPServer_OtherOrganizationNotFound(t *testing.T) {
	orgID := uuid.New()
	otherOrgID := uuid.New()
	serverID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		GetMCPServerFunc: func(ctx context.Context, id uuid.UUID) (*domain.MCPServer, error) {
			return &domain.MCPServer{
				ID:             serverID,
				OrganizationID: otherOrgID, // Different org
				Name:           "TestServer",
			}, nil
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServer(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/"+serverID.String(), nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusNotFound, resp.StatusCode)
}

// ===========================
// GetMCPServerByName Tests
// ===========================

func TestMCPHandler_GetMCPServerByName_Success(t *testing.T) {
	orgID := uuid.New()
	serverID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		GetMCPServerByNameFunc: func(ctx context.Context, oID uuid.UUID, name string) (*domain.MCPServer, error) {
			return &domain.MCPServer{
				ID:             serverID,
				OrganizationID: oID,
				Name:           name,
				Capabilities:   []string{"tool1", "tool2"},
			}, nil
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/by-name", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServerByName(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/by-name?name=TestServer", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, "TestServer", result["name"])
	assert.Equal(t, true, result["hasCachedCapabilities"])
	assert.Equal(t, float64(2), result["toolCount"])
}

func TestMCPHandler_GetMCPServerByName_MissingName_Integration(t *testing.T) {
	orgID := uuid.New()

	handler := createMCPHandlerWithMocks(nil, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/by-name", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServerByName(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/by-name", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

func TestMCPHandler_GetMCPServerByName_NotFound(t *testing.T) {
	orgID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		GetMCPServerByNameFunc: func(ctx context.Context, oID uuid.UUID, name string) (*domain.MCPServer, error) {
			return nil, assert.AnError
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/by-name", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServerByName(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/by-name?name=NonExistent", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusNotFound, resp.StatusCode)
}

// ===========================
// GetMCPServerCapabilities Tests
// ===========================

func TestMCPHandler_GetMCPServerCapabilities_Success(t *testing.T) {
	orgID := uuid.New()
	serverID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		GetMCPServerFunc: func(ctx context.Context, id uuid.UUID) (*domain.MCPServer, error) {
			return &domain.MCPServer{
				ID:             serverID,
				OrganizationID: orgID,
				Name:           "TestServer",
			}, nil
		},
	}

	mockCapabilityService := &MockMCPCapabilityServiceImpl{
		GetCapabilitiesFunc: func(ctx context.Context, mcpServerID uuid.UUID) ([]*domain.MCPServerCapability, error) {
			return []*domain.MCPServerCapability{
				{ID: uuid.New(), CapabilityType: "tool", Name: "read_file"},
				{ID: uuid.New(), CapabilityType: "tool", Name: "write_file"},
				{ID: uuid.New(), CapabilityType: "prompt", Name: "summarize"},
			}, nil
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, mockCapabilityService, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id/capabilities", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServerCapabilities(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/"+serverID.String()+"/capabilities", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, float64(3), result["total"])
}

func TestMCPHandler_GetMCPServerCapabilities_InvalidID_Integration(t *testing.T) {
	orgID := uuid.New()

	handler := createMCPHandlerWithMocks(nil, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id/capabilities", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServerCapabilities(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/invalid-uuid/capabilities", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

// ===========================
// GetMCPServerAgents Tests
// ===========================

func TestMCPHandler_GetMCPServerAgents_Success(t *testing.T) {
	orgID := uuid.New()
	serverID := uuid.New()
	agentID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		GetMCPServerFunc: func(ctx context.Context, id uuid.UUID) (*domain.MCPServer, error) {
			return &domain.MCPServer{
				ID:             serverID,
				OrganizationID: orgID,
				Name:           "TestServer",
			}, nil
		},
	}

	mockAgentRepo := &MockAgentRepositoryerImpl{
		GetByMCPServerFunc: func(mcpServerID, oID uuid.UUID) ([]*domain.Agent, error) {
			return []*domain.Agent{
				{ID: agentID, Name: "TestAgent", Status: domain.AgentStatusVerified},
			}, nil
		},
		GetByMCPServerNameFunc: func(mcpServerName string, oID uuid.UUID) ([]*domain.Agent, error) {
			return []*domain.Agent{}, nil
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, nil, nil, mockAgentRepo, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id/agents", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServerAgents(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/"+serverID.String()+"/agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, float64(1), result["total"])
}

func TestMCPHandler_GetMCPServerAgents_InvalidID_Integration(t *testing.T) {
	orgID := uuid.New()

	handler := createMCPHandlerWithMocks(nil, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id/agents", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetMCPServerAgents(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/invalid-uuid/agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

// ===========================
// GetConnectedAgents Tests
// ===========================

func TestMCPHandler_GetConnectedAgents_Success(t *testing.T) {
	serverID := uuid.New()
	orgID := uuid.New()

	mockMCPService := &MockMCPServiceExtendedImpl{
		// The server is the caller's (#358: the handler checks ownership first).
		GetMCPServerFunc: func(ctx context.Context, id uuid.UUID) (*domain.MCPServer, error) {
			return &domain.MCPServer{ID: id, OrganizationID: orgID}, nil
		},
		GetConnectedAgentsFunc: func(ctx context.Context, mcpServerID uuid.UUID) ([]application.ConnectedAgent, error) {
			return []application.ConnectedAgent{
				{ID: uuid.New(), Name: "Agent1"},
				{ID: uuid.New(), Name: "Agent2"},
			}, nil
		},
	}

	handler := createMCPHandlerWithMocks(mockMCPService, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id/connected-agents", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.GetConnectedAgents(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/"+serverID.String()+"/connected-agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, float64(2), result["count"])
}

func TestMCPHandler_GetConnectedAgents_InvalidID_Integration(t *testing.T) {
	handler := createMCPHandlerWithMocks(nil, nil, nil, nil, nil, nil, nil)

	app := fiber.New()
	app.Get("/mcp-servers/:id/connected-agents", func(c fiber.Ctx) error {
		return handler.GetConnectedAgents(c)
	})

	req := httptest.NewRequest("GET", "/mcp-servers/invalid-uuid/connected-agents", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

// ===========================
// NewMCPHandlerWithInterfaces Tests
// ===========================

func TestNewMCPHandlerWithInterfaces_NilDeps(t *testing.T) {
	handler := NewMCPHandlerWithInterfaces(nil, nil, nil, nil, nil, nil, nil)
	assert.NotNil(t, handler)
}

func TestNewMCPHandlerWithInterfaces_WithMocks(t *testing.T) {
	mockMCP := &MockMCPServiceExtendedImpl{}
	mockCap := &MockMCPCapabilityServiceImpl{}
	mockAudit := &MockAuditServiceImpl{}
	mockAgentRepo := &MockAgentRepositoryerImpl{}
	mockVerifRepo := &MockVerificationEventRepositoryerImpl{}
	mockTag := &MockTagServiceImpl{}
	mockAttest := &MockMCPAttestationServiceExtendedImpl{}

	handler := NewMCPHandlerWithInterfaces(
		mockMCP, mockCap, mockAudit, mockAgentRepo,
		mockVerifRepo, mockTag, mockAttest,
	)

	assert.NotNil(t, handler)
	assert.NotNil(t, handler.mcpServicer)
	assert.NotNil(t, handler.mcpCapabilityServicer)
	assert.NotNil(t, handler.auditServicer)
	assert.NotNil(t, handler.agentRepositoryer)
	assert.NotNil(t, handler.verificationEventRepositoryer)
	assert.NotNil(t, handler.tagServicer)
	assert.NotNil(t, handler.attestationServicer)
}
