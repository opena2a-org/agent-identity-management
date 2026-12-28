package middleware

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// apiKeyCreatorDeniedMessage is the 401 body for a key whose creating user may
// not act through it now. It is the same whether the user's status or role
// decided it.
const apiKeyCreatorDeniedMessage = "API key cannot be used: the user who created it is not active or is below member"

// apiKeyCreator is what the API-key middlewares read of the user who created
// a key: the columns domain.User.CanActThroughAPIKey decides on. A NULL status
// or role scans as the empty value, which the rule refuses.
type apiKeyCreator struct {
	Status    sql.NullString
	Role      sql.NullString
	DeletedAt sql.NullTime
}

// mayAct reports whether a key this user created may act now.
func (c apiKeyCreator) mayAct() bool {
	user := &domain.User{
		Status: domain.UserStatus(c.Status.String),
		Role:   domain.UserRole(c.Role.String),
	}
	if c.DeletedAt.Valid {
		user.DeletedAt = &c.DeletedAt.Time
	}
	return user.CanActThroughAPIKey()
}

// APIKeyMiddleware validates API keys from Authorization header or X-API-Key header
// Used for SDK authentication and direct API calls
// SECURITY: No debug logging of API keys or auth headers to prevent credential leakage
func APIKeyMiddleware(db *sql.DB) fiber.Handler {
	return func(c fiber.Ctx) error {
		path := c.Path()

		// Skip API key middleware for verification endpoints (use signature auth instead)
		if path == "/api/v1/sdk-api/verifications" ||
			strings.HasPrefix(path, "/api/v1/sdk-api/verifications/") {
			return c.Next()
		}

		var apiKey string

		// Try Authorization header first (Bearer token format)
		authHeader := c.Get("Authorization")
		if authHeader != "" {
			parts := strings.Split(authHeader, " ")
			if len(parts) == 2 && parts[0] == "Bearer" {
				apiKey = parts[1]
			}
		}

		// Fallback to X-API-Key header
		if apiKey == "" {
			apiKey = c.Get("X-API-Key")
		}

		if apiKey == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "No API key provided",
			})
		}

		// Hash the API key
		hash := sha256.Sum256([]byte(apiKey))
		keyHash := base64.StdEncoding.EncodeToString(hash[:])

		// Look up API key in database and get the user who created it
		var keyData struct {
			ID             uuid.UUID  `db:"id"`
			OrganizationID uuid.UUID  `db:"organization_id"`
			AgentID        uuid.UUID  `db:"agent_id"`
			UserID         uuid.UUID  `db:"user_id"`
			Name           string     `db:"name"`
			IsActive       bool       `db:"is_active"`
			ExpiresAt      *time.Time `db:"expires_at"`
			AgentStatus    string     `db:"agent_status"`
		}
		var creator apiKeyCreator

		// SECURITY: joins `agents` so agent revocation is enforced on this path too.
		// `is_active` revokes the KEY (APIKeyRepository.Revoke sets it); it says nothing
		// about the AGENT the key authenticates as, and RevokeAgent does not touch the
		// agent's keys. Without this join a revoked agent kept working through any API key
		// issued before the revocation.
		//
		// INNER JOIN is deliberate and fail-closed: `api_keys.agent_id` is
		// NOT NULL REFERENCES agents(id), so a row always exists for a legitimate key. If
		// it somehow does not, the query returns no row and lands on the "Invalid API key"
		// 401 below rather than authenticating without a status to check.
		//
		// It joins `users` as well: a key acts as the user who created it (user_id
		// below is created_by), and AuthMiddleware reads no user record for a
		// request a key authenticated, so the creator's state is read here. The key
		// is refused while its creator is not active or is below member, and acts
		// again when the creator is active and member or above again; the key's row
		// is not changed either way. This join is an inner join for the same reason
		// as the agent's: `api_keys.created_by` is NOT NULL and cascades, so a key
		// with no user row returns no row and is answered "Invalid API key".
		query := `
		SELECT ak.id, ak.organization_id, ak.agent_id, ak.created_by as user_id, ak.name, ak.is_active, ak.expires_at, a.status,
		       u.status, u.role, u.deleted_at
		FROM api_keys ak
		JOIN agents a ON a.id = ak.agent_id
		JOIN users u ON u.id = ak.created_by
		WHERE ak.key_hash = $1
		LIMIT 1
	`

		err := db.QueryRow(query, keyHash).Scan(
			&keyData.ID,
			&keyData.OrganizationID,
			&keyData.AgentID,
			&keyData.UserID,
			&keyData.Name,
			&keyData.IsActive,
			&keyData.ExpiresAt,
			&keyData.AgentStatus,
			&creator.Status,
			&creator.Role,
			&creator.DeletedAt,
		)

		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Invalid API key",
			})
		}

		// Check if key is active
		if !keyData.IsActive {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "API key is inactive",
			})
		}

		// Check if key is expired
		if keyData.ExpiresAt != nil && keyData.ExpiresAt.Before(time.Now()) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "API key has expired",
			})
		}

		// Check that the agent this key authenticates as may still authenticate
		if agentStatus := domain.AgentStatus(keyData.AgentStatus); !agentStatusPermitsAuth(agentStatus) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": agentStatusDeniedMessage(agentStatus),
			})
		}

		// Check that the user who created the key, whom the key acts as, may
		// still act through it. One message for every refusal here: it does not
		// say whether the status or the role decided it.
		if !creator.mayAct() {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": apiKeyCreatorDeniedMessage,
			})
		}

		// Update last_used_at timestamp
		updateQuery := `UPDATE api_keys SET last_used_at = NOW() WHERE id = $1`
		_, _ = db.Exec(updateQuery, keyData.ID)

		// Set context for downstream handlers
		c.Locals("api_key_id", keyData.ID)
		c.Locals("organization_id", keyData.OrganizationID)
		c.Locals("agent_id", keyData.AgentID)
		c.Locals("user_id", keyData.UserID) // ✅ Set user_id for capability requests
		c.Locals("auth_method", "api_key")

		return c.Next()
	}
}

// OptionalAPIKeyMiddleware is like APIKeyMiddleware but doesn't fail if no API key
// Useful for endpoints that work both authenticated and unauthenticated
func OptionalAPIKeyMiddleware(db *sql.DB) fiber.Handler {
	return func(c fiber.Ctx) error {
		var apiKey string

		// Try Authorization header first
		authHeader := c.Get("Authorization")
		if authHeader != "" {
			parts := strings.Split(authHeader, " ")
			if len(parts) == 2 && parts[0] == "Bearer" {
				apiKey = parts[1]
			}
		}

		// Fallback to X-API-Key header
		if apiKey == "" {
			apiKey = c.Get("X-API-Key")
		}

		// If no API key, continue without setting context
		if apiKey == "" {
			return c.Next()
		}

		// Hash the API key
		hash := sha256.Sum256([]byte(apiKey))
		keyHash := base64.StdEncoding.EncodeToString(hash[:])

		// Look up API key
		var keyData struct {
			ID             uuid.UUID  `db:"id"`
			OrganizationID uuid.UUID  `db:"organization_id"`
			AgentID        uuid.UUID  `db:"agent_id"`
			UserID         uuid.UUID  `db:"user_id"`
			Name           string     `db:"name"`
			IsActive       bool       `db:"is_active"`
			ExpiresAt      *time.Time `db:"expires_at"`
			AgentStatus    string     `db:"agent_status"`
		}
		var creator apiKeyCreator

		// SECURITY: same agent-status join and same join of the key's creating user
		// as APIKeyMiddleware — see the comment there.
		query := `
		SELECT ak.id, ak.organization_id, ak.agent_id, ak.created_by as user_id, ak.name, ak.is_active, ak.expires_at, a.status,
		       u.status, u.role, u.deleted_at
		FROM api_keys ak
		JOIN agents a ON a.id = ak.agent_id
		JOIN users u ON u.id = ak.created_by
		WHERE ak.key_hash = $1
		LIMIT 1
	`

		err := db.QueryRow(query, keyHash).Scan(
			&keyData.ID,
			&keyData.OrganizationID,
			&keyData.AgentID,
			&keyData.UserID,
			&keyData.Name,
			&keyData.IsActive,
			&keyData.ExpiresAt,
			&keyData.AgentStatus,
			&creator.Status,
			&creator.Role,
			&creator.DeletedAt,
		)

		// If key not found or invalid, continue without auth
		if err != nil {
			return c.Next()
		}

		// Check if key is active and not expired
		if !keyData.IsActive || (keyData.ExpiresAt != nil && keyData.ExpiresAt.Before(time.Now())) {
			return c.Next()
		}

		// Check that the agent this key authenticates as may still authenticate.
		// This middleware is optional-auth, so a denied agent continues WITHOUT auth
		// context rather than 401ing — the same shape as the inactive-key branch above.
		// Downstream handlers see no organization_id / agent_id and reject on their own.
		if !agentStatusPermitsAuth(domain.AgentStatus(keyData.AgentStatus)) {
			return c.Next()
		}

		// Check that the user who created the key may still act through it. A
		// refused key continues WITHOUT auth context, as the branches above do.
		if !creator.mayAct() {
			return c.Next()
		}

		// Update last_used_at
		updateQuery := `UPDATE api_keys SET last_used_at = NOW() WHERE id = $1`
		_, _ = db.Exec(updateQuery, keyData.ID)

		// Set context
		c.Locals("api_key_id", keyData.ID)
		c.Locals("organization_id", keyData.OrganizationID)
		c.Locals("agent_id", keyData.AgentID)
		c.Locals("user_id", keyData.UserID)
		c.Locals("auth_method", "api_key")

		return c.Next()
	}
}
