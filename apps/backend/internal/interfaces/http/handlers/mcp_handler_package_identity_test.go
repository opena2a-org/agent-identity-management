package handlers

// The package identity of a tool server, through the server's own handler,
// MCP service and repository, on a database that holds the rows of
// mcp_servers in memory. POST /api/v1/mcp-servers and
// PUT /api/v1/mcp-servers/:id take packageEcosystem and packageName, and the
// routes that read a tool server return them. An ecosystem outside "npm",
// "pypi" and empty is answered 400 and writes nothing.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// packageTableDefaults are the columns of mcp_servers the repository reads
// and writes, each with the value a row holds when no statement wrote it.
// package_ecosystem and package_name are the columns of migration 149. A
// statement that names a column outside this list is refused, as a database
// without that column refuses it.
var packageTableDefaults = map[string]driver.Value{
	"id": nil, "organization_id": nil, "name": "", "description": nil, "url": "", "version": nil,
	"public_key": nil, "status": "pending", "is_verified": false, "last_verified_at": nil,
	"verification_url": nil, "capabilities": []byte("[]"), "trust_score": 0.0,
	"registered_by_agent": nil, "created_by": nil, "created_at": nil, "updated_at": nil,
	"verification_method": "manual", "attestation_count": int64(0), "confidence_score": 0.0,
	"last_attested_at": nil, "created_by_name": nil, "created_by_email": nil,
	"created_by_sdk_token_id": nil, "created_by_api_key_id": nil,
	"updated_by": nil, "updated_by_name": nil, "updated_by_email": nil,
	"package_ecosystem": "", "package_name": "",
}

// packageTable is a database with one table, mcp_servers. It answers the
// INSERT, UPDATE and SELECT statements of MCPServerRepository by the column
// names in them, and counts the rows each write changed.
type packageTable struct {
	mu      sync.Mutex
	rows    []map[string]driver.Value
	inserts int
	updates int
}

var (
	packageInsert    = regexp.MustCompile(`(?s)^INSERT INTO mcp_servers \((.*?)\) VALUES`)
	packageUpdateSet = regexp.MustCompile(`(?s)^UPDATE mcp_servers SET (.*?) WHERE id = \$(\d+) RETURNING updated_at$`)
	packageAssign    = regexp.MustCompile(`^(\w+) = \$(\d+)$`)
	packageSelect    = regexp.MustCompile(`(?s)^SELECT (.*?) FROM mcp_servers(?: m)? (?:LEFT JOIN .*? )?WHERE (.*?)(?: GROUP BY .*)?$`)
	packageCoalesce  = regexp.MustCompile(`COALESCE\((\w+), ''\)`)
)

func (p *packageTable) db() *sql.DB { return sql.OpenDB(packageConnector{p}) }

func (p *packageTable) counts() (inserts, updates int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inserts, p.updates
}

// query answers one statement with the column names and rows of its result.
func (p *packageTable) query(query string, args []driver.NamedValue) ([]string, [][]driver.Value, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	text := strings.Join(strings.Fields(query), " ")
	arg := func(position string) (driver.Value, error) {
		n, err := strconv.Atoi(position)
		if err != nil || n < 1 || n > len(args) {
			return nil, fmt.Errorf("packageTable: no argument $%s in: %s", position, text)
		}
		return args[n-1].Value, nil
	}

	if m := packageInsert.FindStringSubmatch(text); m != nil {
		row := make(map[string]driver.Value, len(packageTableDefaults))
		for column, value := range packageTableDefaults {
			row[column] = value
		}
		for i, column := range strings.Split(m[1], ",") {
			column = strings.TrimSpace(column)
			if _, ok := packageTableDefaults[column]; !ok {
				return nil, nil, fmt.Errorf("packageTable: column %q of mcp_servers does not exist", column)
			}
			if i >= len(args) {
				return nil, nil, fmt.Errorf("packageTable: no value for column %q", column)
			}
			row[column] = args[i].Value
		}
		p.rows = append(p.rows, row)
		p.inserts++
		return []string{"id", "created_at", "updated_at"}, [][]driver.Value{{row["id"], row["created_at"], row["updated_at"]}}, nil
	}

	if m := packageUpdateSet.FindStringSubmatch(text); m != nil {
		id, err := arg(m[2])
		if err != nil {
			return nil, nil, err
		}
		for _, row := range p.rows {
			if row["id"] != id {
				continue
			}
			for _, assignment := range strings.Split(m[1], ",") {
				a := packageAssign.FindStringSubmatch(strings.TrimSpace(assignment))
				if a == nil {
					return nil, nil, fmt.Errorf("packageTable: assignment not understood: %s", assignment)
				}
				if _, ok := packageTableDefaults[a[1]]; !ok {
					return nil, nil, fmt.Errorf("packageTable: column %q of mcp_servers does not exist", a[1])
				}
				value, err := arg(a[2])
				if err != nil {
					return nil, nil, err
				}
				row[a[1]] = value
			}
			p.updates++
			return []string{"updated_at"}, [][]driver.Value{{row["updated_at"]}}, nil
		}
		return []string{"updated_at"}, nil, nil
	}

	if m := packageSelect.FindStringSubmatch(text); m != nil {
		var match func(row map[string]driver.Value) bool
		switch where := strings.TrimSpace(strings.Split(m[2], " ORDER BY ")[0]); where {
		case "id = $1":
			match = func(row map[string]driver.Value) bool { return row["id"] == args[0].Value }
		case "url = $1 AND organization_id = $2":
			match = func(row map[string]driver.Value) bool {
				return row["url"] == args[0].Value && row["organization_id"] == args[1].Value
			}
		case "m.organization_id = $1":
			match = func(row map[string]driver.Value) bool { return row["organization_id"] == args[0].Value }
		case "organization_id = $1 AND name = $2":
			match = func(row map[string]driver.Value) bool {
				return row["organization_id"] == args[0].Value && row["name"] == args[1].Value
			}
		default:
			return nil, nil, fmt.Errorf("packageTable: condition not understood: %s", where)
		}
		// COALESCE(column, '') reads as "column?" and the count of the list
		// query as verification_count, so the list splits on its commas.
		list := packageCoalesce.ReplaceAllString(m[1], "$1?")
		list = strings.Replace(list, "COALESCE(COUNT(v.id), 0) AS verification_count", "verification_count", 1)
		var columns []string
		var orEmpty []bool
		for _, expression := range strings.Split(list, ",") {
			column := strings.TrimPrefix(strings.TrimSpace(expression), "m.")
			if column == "verification_count" {
				columns = append(columns, column)
				orEmpty = append(orEmpty, false)
				continue
			}
			coalesced := strings.HasSuffix(column, "?")
			column = strings.TrimSuffix(column, "?")
			if _, ok := packageTableDefaults[column]; !ok {
				return nil, nil, fmt.Errorf("packageTable: column %q of mcp_servers does not exist", column)
			}
			columns = append(columns, column)
			orEmpty = append(orEmpty, coalesced)
		}
		var out [][]driver.Value
		for _, row := range p.rows {
			if !match(row) {
				continue
			}
			values := make([]driver.Value, len(columns))
			for i, column := range columns {
				switch {
				case column == "verification_count":
					values[i] = int64(0)
				case orEmpty[i] && row[column] == nil:
					values[i] = ""
				default:
					values[i] = row[column]
				}
			}
			out = append(out, values)
		}
		return columns, out, nil
	}

	return nil, nil, fmt.Errorf("packageTable: statement not understood: %s", text)
}

type packageConnector struct{ table *packageTable }

func (c packageConnector) Connect(context.Context) (driver.Conn, error) { return packageConn(c), nil }
func (c packageConnector) Driver() driver.Driver                        { return packageDriver(c) }

type packageDriver struct{ table *packageTable }

func (d packageDriver) Open(string) (driver.Conn, error) { return packageConn(d), nil }

type packageConn struct{ table *packageTable }

func (c packageConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("packageTable: prepared statements are not answered")
}
func (c packageConn) Close() error { return nil }
func (c packageConn) Begin() (driver.Tx, error) {
	return nil, errors.New("packageTable: transactions are not answered")
}

func (c packageConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	return nil, fmt.Errorf("packageTable: statement not understood: %s", query)
}

func (c packageConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	columns, rows, err := c.table.query(query, args)
	if err != nil {
		return nil, err
	}
	return &packageRows{columns: columns, rows: rows}, nil
}

type packageRows struct {
	columns []string
	rows    [][]driver.Value
}

func (r *packageRows) Columns() []string { return r.columns }
func (r *packageRows) Close() error      { return nil }
func (r *packageRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

// packageNoTags answers the tag lookups of the read routes with no tags.
type packageNoTags struct{ TagServicer }

func (packageNoTags) GetMCPServerTags(context.Context, uuid.UUID) ([]*domain.Tag, error) {
	return nil, nil
}

func (packageNoTags) GetMCPServerTagsByServerIDs(context.Context, []uuid.UUID) (map[uuid.UUID][]*domain.Tag, error) {
	return nil, nil
}

// packageRoutes is the tool server routes of one organization over one
// packageTable.
type packageRoutes struct {
	app   *fiber.App
	table *packageTable
}

func newPackageRoutes(t *testing.T) *packageRoutes {
	t.Helper()
	table := &packageTable{}
	db := table.db()
	t.Cleanup(func() { _ = db.Close() })
	mcpService := application.NewMCPService(repository.NewMCPServerRepository(db), nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler := NewMCPHandler(mcpService, nil, application.NewAuditService(&cardReplaceAuditSink{}), nil, nil, nil, nil)
	handler.tagServicer = packageNoTags{}
	orgID, userID := uuid.New(), uuid.New()
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		c.Locals("user_id", userID)
		return c.Next()
	})
	app.Post("/api/v1/mcp-servers", handler.CreateMCPServer)
	app.Get("/api/v1/mcp-servers", handler.ListMCPServers)
	// by-name is mounted twice, as in cmd/server: once beside the other
	// routes and once in the table of routes an agent's SDK calls.
	app.Get("/api/v1/mcp-servers/by-name", handler.GetMCPServerByName)
	app.Get("/api/v1/sdk-api/agents/:id/mcp-servers/by-name", handler.GetMCPServerByName)
	app.Get("/api/v1/mcp-servers/:id", handler.GetMCPServer)
	app.Put("/api/v1/mcp-servers/:id", handler.UpdateMCPServer)
	return &packageRoutes{app: app, table: table}
}

// send sends one request and returns the status and the JSON answer.
func (r *packageRoutes) send(t *testing.T, method, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = strings.NewReader(string(raw))
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var answer map[string]any
	require.NoError(t, json.Unmarshal(out, &answer), "the answer is JSON: %s", out)
	return resp.StatusCode, answer
}

// listed returns the entry of GET /api/v1/mcp-servers with the given id.
func (r *packageRoutes) listed(t *testing.T, id string) map[string]any {
	t.Helper()
	status, answer := r.send(t, "GET", "/api/v1/mcp-servers", nil)
	require.Equal(t, fiber.StatusOK, status, "answer: %v", answer)
	servers, _ := answer["mcpServers"].([]any)
	for _, entry := range servers {
		if server, _ := entry.(map[string]any); server["id"] == id {
			return server
		}
	}
	require.Failf(t, "server not listed", "no server %s in %v", id, answer)
	return nil
}

func TestMCPHandler_PackageIdentity_RegisteredWithNpmAndANameItIsReadBackWithBoth(t *testing.T) {
	routes := newPackageRoutes(t)

	status, created := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name":             "filesystem",
		"url":              "https://files.example.com",
		"version":          "2.1.0",
		"packageEcosystem": "npm",
		"packageName":      "  @modelcontextprotocol/server-filesystem ",
	})

	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)
	assert.Equal(t, "npm", created["packageEcosystem"])
	assert.Equal(t, "@modelcontextprotocol/server-filesystem", created["packageName"], "stored without the white space around it")
	id, _ := created["id"].(string)
	require.NotEmpty(t, id)

	status, read := routes.send(t, "GET", "/api/v1/mcp-servers/"+id, nil)
	require.Equal(t, fiber.StatusOK, status, "answer: %v", read)
	assert.Equal(t, "npm", read["packageEcosystem"])
	assert.Equal(t, "@modelcontextprotocol/server-filesystem", read["packageName"])
	assert.Equal(t, "filesystem", read["name"])
	assert.Equal(t, "2.1.0", read["version"])

	listed := routes.listed(t, id)
	assert.Equal(t, "npm", listed["packageEcosystem"])
	assert.Equal(t, "@modelcontextprotocol/server-filesystem", listed["packageName"])
}

func TestMCPHandler_PackageIdentity_AnEcosystemOutsideTheListIs400AndStoresNothing(t *testing.T) {
	routes := newPackageRoutes(t)

	for _, ecosystem := range []string{"foo", "NPM", "npm ", "cargo"} {
		t.Run("create with "+strconv.Quote(ecosystem), func(t *testing.T) {
			status, answer := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
				"name":             "filesystem",
				"url":              "https://files.example.com",
				"packageEcosystem": ecosystem,
				"packageName":      "server-filesystem",
			})

			assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", answer)
			assert.Equal(t, map[string]any{"error": `packageEcosystem must be "npm", "pypi" or empty`}, answer)
		})
	}
	t.Run("create with a name longer than the column", func(t *testing.T) {
		status, answer := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
			"name":             "filesystem",
			"url":              "https://files.example.com",
			"packageEcosystem": "pypi",
			"packageName":      strings.Repeat("a", domain.MCPServerPackageNameMaxLength+1),
		})

		assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", answer)
		assert.Equal(t, map[string]any{"error": "packageName must be at most 214 characters and hold no control character"}, answer)
	})
	inserts, updates := routes.table.counts()
	assert.Zero(t, inserts, "no row is stored after a refusal")
	assert.Zero(t, updates)

	// The control: the same body with an ecosystem of the list is stored, and
	// a name of exactly the column's width with it.
	longest := strings.Repeat("a", domain.MCPServerPackageNameMaxLength)
	status, created := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name":             "filesystem",
		"url":              "https://files.example.com",
		"packageEcosystem": "pypi",
		"packageName":      longest,
	})
	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)
	assert.Equal(t, "pypi", created["packageEcosystem"])
	assert.Equal(t, longest, created["packageName"])
	id, _ := created["id"].(string)

	// An update to an ecosystem outside the list is refused the same way and
	// leaves the row as it was.
	status, answer := routes.send(t, "PUT", "/api/v1/mcp-servers/"+id, map[string]any{"packageEcosystem": "foo"})
	assert.Equal(t, fiber.StatusBadRequest, status, "answer: %v", answer)
	assert.Equal(t, map[string]any{"error": `packageEcosystem must be "npm", "pypi" or empty`}, answer)
	_, updates = routes.table.counts()
	assert.Zero(t, updates, "the refused update writes nothing")
	_, read := routes.send(t, "GET", "/api/v1/mcp-servers/"+id, nil)
	assert.Equal(t, "pypi", read["packageEcosystem"])
}

func TestMCPHandler_PackageIdentity_WithoutTheFieldsAServerIsRegisteredAsBeforeWithBothEmpty(t *testing.T) {
	routes := newPackageRoutes(t)

	status, created := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name":        "filesystem",
		"description": "Reads files",
		"url":         "https://files.example.com",
		"version":     "2.1.0",
	})

	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)
	assert.Equal(t, "", created["packageEcosystem"])
	assert.Equal(t, "", created["packageName"])
	id, _ := created["id"].(string)
	require.NotEmpty(t, id)

	status, read := routes.send(t, "GET", "/api/v1/mcp-servers/"+id, nil)
	require.Equal(t, fiber.StatusOK, status, "answer: %v", read)
	assert.Equal(t, "", read["packageEcosystem"])
	assert.Equal(t, "", read["packageName"])
	assert.Equal(t, "filesystem", read["name"])
	assert.Equal(t, "Reads files", read["description"])
	assert.Equal(t, "https://files.example.com", read["url"])
	assert.Equal(t, "2.1.0", read["version"])
	assert.Equal(t, "pending", read["status"])
	assert.Equal(t, false, read["isVerified"])

	// An update gives the server a package identity.
	status, updated := routes.send(t, "PUT", "/api/v1/mcp-servers/"+id, map[string]any{
		"packageEcosystem": "pypi",
		"packageName":      "mcp-server-files",
	})
	require.Equal(t, fiber.StatusOK, status, "answer: %v", updated)
	assert.Equal(t, "pypi", updated["packageEcosystem"])
	assert.Equal(t, "mcp-server-files", updated["packageName"])

	// An update that does not send the members leaves them.
	status, updated = routes.send(t, "PUT", "/api/v1/mcp-servers/"+id, map[string]any{"description": "Reads and lists files"})
	require.Equal(t, fiber.StatusOK, status, "answer: %v", updated)
	_, read = routes.send(t, "GET", "/api/v1/mcp-servers/"+id, nil)
	assert.Equal(t, "Reads and lists files", read["description"])
	assert.Equal(t, "pypi", read["packageEcosystem"])
	assert.Equal(t, "mcp-server-files", read["packageName"])

	// An update that sends them empty clears them.
	status, updated = routes.send(t, "PUT", "/api/v1/mcp-servers/"+id, map[string]any{"packageEcosystem": "", "packageName": ""})
	require.Equal(t, fiber.StatusOK, status, "answer: %v", updated)
	_, read = routes.send(t, "GET", "/api/v1/mcp-servers/"+id, nil)
	assert.Equal(t, "", read["packageEcosystem"])
	assert.Equal(t, "", read["packageName"])
	assert.Equal(t, "filesystem", read["name"], "the other members keep their values")
}

// A second registration at a URL the organization already holds is answered
// 409 as before, and the package identity of the stored server is not
// replaced by the one the second request carries.
func TestMCPHandler_PackageIdentity_ASecondRegistrationAtTheSameURLKeepsTheStoredIdentity(t *testing.T) {
	routes := newPackageRoutes(t)
	status, created := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name": "filesystem", "url": "https://files.example.com",
		"packageEcosystem": "npm", "packageName": "server-filesystem",
	})
	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)
	id, _ := created["id"].(string)

	status, answer := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name": "filesystem", "url": "https://files.example.com", "version": "3.0.0",
		"capabilities":     []string{"read_file"},
		"packageEcosystem": "pypi", "packageName": "other",
	})

	assert.Equal(t, fiber.StatusConflict, status, "answer: %v", answer)
	assert.Equal(t, id, answer["existingId"])
	_, read := routes.send(t, "GET", "/api/v1/mcp-servers/"+id, nil)
	assert.Equal(t, "npm", read["packageEcosystem"])
	assert.Equal(t, "server-filesystem", read["packageName"])
	assert.Equal(t, "3.0.0", read["version"], "the version the second registration found is stored, as before")
}

// byNamePaths are the two paths GET by-name is mounted at.
func byNamePaths(name string) []string {
	return []string{
		"/api/v1/mcp-servers/by-name?name=" + name,
		"/api/v1/sdk-api/agents/" + uuid.NewString() + "/mcp-servers/by-name?name=" + name,
	}
}

func TestMCPHandler_PackageIdentity_ReadByNameReturnsBoth(t *testing.T) {
	routes := newPackageRoutes(t)
	status, created := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name":             "filesystem",
		"url":              "https://files.example.com",
		"packageEcosystem": "npm",
		"packageName":      "@modelcontextprotocol/server-filesystem",
		"capabilities":     []string{"tools"},
	})
	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)

	for _, path := range byNamePaths("filesystem") {
		status, read := routes.send(t, "GET", path, nil)
		require.Equal(t, fiber.StatusOK, status, "%s: %v", path, read)
		assert.Equal(t, "npm", read["packageEcosystem"], path)
		assert.Equal(t, "@modelcontextprotocol/server-filesystem", read["packageName"], path)
		// The members the answer held before are still there.
		assert.Equal(t, created["id"], read["id"], path)
		assert.Equal(t, "filesystem", read["name"], path)
		assert.Equal(t, "https://files.example.com", read["url"], path)
		assert.Equal(t, []any{"tools"}, read["capabilities"], path)
		assert.Equal(t, true, read["hasCachedCapabilities"], path)
		assert.Equal(t, float64(1), read["toolCount"], path)
	}
}

func TestMCPHandler_PackageIdentity_ReadByNameOfAServerWithoutThemReturnsBothEmpty(t *testing.T) {
	routes := newPackageRoutes(t)
	status, created := routes.send(t, "POST", "/api/v1/mcp-servers", map[string]any{
		"name": "plain",
		"url":  "https://plain.example.com",
	})
	require.Equal(t, fiber.StatusCreated, status, "answer: %v", created)

	for _, path := range byNamePaths("plain") {
		status, read := routes.send(t, "GET", path, nil)
		require.Equal(t, fiber.StatusOK, status, "%s: %v", path, read)
		for _, member := range []string{"packageEcosystem", "packageName"} {
			value, present := read[member]
			assert.True(t, present, "%s: %s is in the answer", path, member)
			assert.Equal(t, "", value, "%s: %s", path, member)
		}
	}
}

// agentServersRoute is GET /api/v1/agents/:id/mcp-servers of one agent whose
// three servers reach the answer by its three ways: a recorded connection, a
// talks_to entry that is a server's id, and one that is a server's name.
func agentServersRoute(t *testing.T) (send func() map[string]map[string]any, connected, byID, byName *domain.MCPServer) {
	t.Helper()
	orgID, userID, agentID := uuid.New(), uuid.New(), uuid.New()
	connected = &domain.MCPServer{
		ID: uuid.New(), OrganizationID: orgID, Name: "connected", URL: "https://connected.example.com",
		Status: domain.MCPServerStatusVerified, PackageEcosystem: "npm", PackageName: "@example/connected",
	}
	byID = &domain.MCPServer{
		ID: uuid.New(), OrganizationID: orgID, Name: "by-id", URL: "https://by-id.example.com",
		Status: domain.MCPServerStatusPending, PackageEcosystem: "pypi", PackageName: "example-by-id",
	}
	byName = &domain.MCPServer{
		ID: uuid.New(), OrganizationID: orgID, Name: "by-name",
		Status: domain.MCPServerStatusPending,
	}
	handler := NewAgentHandlerWithInterfaces(
		&MockAgentServiceImpl{
			GetAgentFunc: func(context.Context, uuid.UUID) (*domain.Agent, error) {
				return &domain.Agent{
					ID: agentID, OrganizationID: orgID, Name: "agent",
					TalksTo: []string{byID.ID.String(), byName.Name},
				}, nil
			},
		},
		&MockMCPServiceImpl{
			GetMCPServerFunc: func(_ context.Context, id uuid.UUID) (*domain.MCPServer, error) {
				if id == byID.ID {
					return byID, nil
				}
				return nil, errors.New("mcp server not found")
			},
			ListMCPServersFunc: func(context.Context, uuid.UUID) ([]*domain.MCPServer, error) {
				return []*domain.MCPServer{connected, byID, byName}, nil
			},
		},
		&MockAuditServiceImpl{},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		&MockOrganizationRepository{},
		&MockMCPAttestationServiceImpl{
			GetMCPServersForAgentFunc: func(context.Context, uuid.UUID) ([]*domain.MCPServer, error) {
				return []*domain.MCPServer{connected}, nil
			},
		},
	)
	app := createTestAppWithAuth(handler, orgID, userID)
	app.Get("/api/v1/agents/:id/mcp-servers", handler.GetAgentMCPServers)

	send = func() map[string]map[string]any {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/agents/"+agentID.String()+"/mcp-servers", nil))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, fiber.StatusOK, resp.StatusCode, "answer: %s", out)
		var answer struct {
			MCPServers []map[string]any `json:"mcpServers"`
			Total      int              `json:"total"`
		}
		require.NoError(t, json.Unmarshal(out, &answer), "the answer is JSON: %s", out)
		require.Equal(t, 3, answer.Total, "answer: %s", out)
		byServerID := map[string]map[string]any{}
		for _, entry := range answer.MCPServers {
			id, _ := entry["id"].(string)
			byServerID[id] = entry
		}
		require.Len(t, byServerID, 3, "answer: %s", out)
		return byServerID
	}
	return send, connected, byID, byName
}

func TestAgentHandler_PackageIdentity_AnAgentsServersAreListedWithBoth(t *testing.T) {
	send, connected, byID, byName := agentServersRoute(t)
	listed := send()

	entry := listed[connected.ID.String()]
	require.NotNil(t, entry, "the server of a recorded connection is listed")
	assert.Equal(t, "npm", entry["packageEcosystem"])
	assert.Equal(t, "@example/connected", entry["packageName"])
	assert.Equal(t, "attestation", entry["source"])

	entry = listed[byID.ID.String()]
	require.NotNil(t, entry, "the server a talks_to entry names by id is listed")
	assert.Equal(t, "pypi", entry["packageEcosystem"])
	assert.Equal(t, "example-by-id", entry["packageName"])
	assert.Equal(t, "talks_to", entry["source"])

	entry = listed[byName.ID.String()]
	require.NotNil(t, entry, "the server a talks_to entry names by name is listed")
	for _, member := range []string{"packageEcosystem", "packageName"} {
		value, present := entry[member]
		assert.True(t, present, "%s is in the entry of a server without one", member)
		assert.Equal(t, "", value, member)
	}
	assert.Equal(t, "talks_to", entry["source"])
}

// The entry keeps the members it held before, and leaves out the ones it
// left out before when the server has none.
func TestAgentHandler_PackageIdentity_AnEntryKeepsItsOtherMembers(t *testing.T) {
	send, connected, _, byName := agentServersRoute(t)
	connected.Description = "files of the build"
	connected.Capabilities = []string{"tools"}
	listed := send()

	assert.Equal(t, map[string]any{
		"id":               connected.ID.String(),
		"name":             "connected",
		"description":      "files of the build",
		"status":           "verified",
		"url":              "https://connected.example.com",
		"packageEcosystem": "npm",
		"packageName":      "@example/connected",
		"source":           "attestation",
		"capabilities":     []any{"tools"},
	}, listed[connected.ID.String()])

	assert.Equal(t, map[string]any{
		"id":               byName.ID.String(),
		"name":             "by-name",
		"status":           "pending",
		"packageEcosystem": "",
		"packageName":      "",
		"source":           "talks_to",
	}, listed[byName.ID.String()])
}
