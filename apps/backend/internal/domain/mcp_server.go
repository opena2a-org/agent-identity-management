package domain

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// MCPServerStatus represents the verification status of an MCP server
type MCPServerStatus string

const (
	MCPServerStatusPending   MCPServerStatus = "pending"
	MCPServerStatusVerified  MCPServerStatus = "verified"
	MCPServerStatusSuspended MCPServerStatus = "suspended"
	MCPServerStatusRevoked   MCPServerStatus = "revoked"
)

// The package indexes a tool server's package can be named in. The list is
// closed: a server carries one of these or no ecosystem at all.
const (
	MCPServerPackageEcosystemNPM  = "npm"
	MCPServerPackageEcosystemPyPI = "pypi"
)

// MCPServerPackageNameMaxLength is the longest package name a tool server
// carries, in characters. It is the width of mcp_servers.package_name.
const MCPServerPackageNameMaxLength = 214

var (
	// ErrMCPServerPackageEcosystem is returned for a package ecosystem
	// outside the closed list.
	ErrMCPServerPackageEcosystem = errors.New(`packageEcosystem must be "npm", "pypi" or empty`)
	// ErrMCPServerPackageName is returned for a package name that is too
	// long or holds a control character.
	ErrMCPServerPackageName = errors.New("packageName must be at most 214 characters and hold no control character")
)

// NormalizeMCPServerPackageName returns a package name as it is stored: the
// name given, without the white space around it.
func NormalizeMCPServerPackageName(name string) string {
	return strings.TrimSpace(name)
}

// ValidateMCPServerPackage checks the package identity of a tool server: the
// ecosystem is "npm", "pypi" or empty, spelled exactly so, and the name is
// valid UTF-8 of at most MCPServerPackageNameMaxLength characters with no
// control character. Either may be empty. The name is checked as stored, so
// pass it through NormalizeMCPServerPackageName first.
func ValidateMCPServerPackage(ecosystem, name string) error {
	switch ecosystem {
	case "", MCPServerPackageEcosystemNPM, MCPServerPackageEcosystemPyPI:
	default:
		return ErrMCPServerPackageEcosystem
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MCPServerPackageNameMaxLength {
		return ErrMCPServerPackageName
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return ErrMCPServerPackageName
		}
	}
	return nil
}

// MCPServer represents a Model Context Protocol server
type MCPServer struct {
	ID                   uuid.UUID       `json:"id"`
	OrganizationID       uuid.UUID       `json:"organizationId"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	URL                  string          `json:"url"`
	Version              string          `json:"version"`
	// PackageEcosystem and PackageName name the package the server is
	// published as: the index ("npm", "pypi", or empty) and the name in it.
	// Both are what the caller gave; neither is derived from Name or URL.
	PackageEcosystem     string          `json:"packageEcosystem"`
	PackageName          string          `json:"packageName"`
	PublicKey            string          `json:"publicKey"`
	Status               MCPServerStatus `json:"status"`
	IsVerified           bool            `json:"isVerified"`
	LastVerifiedAt       *time.Time      `json:"lastVerifiedAt"`
	VerificationURL      string          `json:"verificationUrl"`
	Capabilities         []string        `json:"capabilities"` // e.g., ["tools", "prompts", "resources"]
	TrustScore           float64         `json:"trustScore"`
	VerificationCount    int             `json:"verificationCount,omitempty"` // Fetched via JOIN/COUNT
	RegisteredByAgent    *uuid.UUID      `json:"registeredByAgent"`           // Agent that registered this server (nullable)
	CreatedBy            uuid.UUID       `json:"createdBy"`                   // User who created this server
	CreatedByName        string          `json:"createdByName"`               // Denormalized for audit trail
	CreatedByEmail       string          `json:"createdByEmail"`              // Denormalized for audit trail
	CreatedBySDKTokenID  *uuid.UUID      `json:"createdBySdkTokenId,omitempty"` // SDK token used to create this server
	CreatedByAPIKeyID    *uuid.UUID      `json:"createdByApiKeyId,omitempty"`   // API key used to create this server
	UpdatedBy            *uuid.UUID      `json:"updatedBy,omitempty"`         // User who last updated this server
	UpdatedByName        string          `json:"updatedByName,omitempty"`     // Denormalized for audit trail
	UpdatedByEmail       string          `json:"updatedByEmail,omitempty"`    // Denormalized for audit trail
	CreatedAt            time.Time       `json:"createdAt"`
	UpdatedAt            time.Time       `json:"updatedAt"`
	// ✅ NEW: Tags applied to this MCP server (populated by join)
	Tags []Tag `json:"tags"`
	// ✅ NEW: Agent Attestation fields
	VerificationMethod   string     `json:"verificationMethod"` // agent_attestation, api_key, or manual
	AttestationCount     int        `json:"attestationCount"`   // Number of verified agent attestations
	ConfidenceScore      float64    `json:"confidenceScore"`    // Calculated from attestations (0-100)
	LastAttestedAt       *time.Time `json:"lastAttestedAt"`     // Most recent attestation timestamp
	// Populated via JOIN queries
	AttestedBy           []string `json:"attestedBy,omitempty"`           // Agent names that have attested
	ConnectedAgentsCount int      `json:"connectedAgentsCount,omitempty"` // Number of connected agents
	CapabilitiesCount    int      `json:"capabilitiesCount,omitempty"`    // Number of capabilities
}

// MCPServerRepository defines the interface for MCP server persistence
type MCPServerRepository interface {
	Create(server *MCPServer) error
	GetByID(id uuid.UUID) (*MCPServer, error)
	GetByOrganization(orgID uuid.UUID) ([]*MCPServer, error)
	// GetByURL returns the MCP server with the given URL within the
	// caller's organization, or nil if none exists. The orgID filter is
	// load-bearing: the mcp_servers table has UNIQUE(organization_id,
	// url), so the same URL can legally exist in multiple organizations.
	// A nil-org lookup would leak cross-tenant existence (defect #40).
	GetByURL(url string, orgID uuid.UUID) (*MCPServer, error)
	Update(server *MCPServer) error
	Delete(id uuid.UUID) error
	List(limit, offset int) ([]*MCPServer, error)
	GetVerificationStatus(id uuid.UUID) (*MCPServerVerificationStatus, error)
}

// MCPServerVerificationStatus represents the verification status details
type MCPServerVerificationStatus struct {
	ServerID       uuid.UUID       `json:"serverId"`
	IsVerified     bool            `json:"isVerified"`
	LastVerifiedAt *time.Time      `json:"lastVerifiedAt"`
	TrustScore     float64         `json:"trustScore"`
	PublicKeyCount int             `json:"publicKeyCount"`
	Status         MCPServerStatus `json:"status"`
}
