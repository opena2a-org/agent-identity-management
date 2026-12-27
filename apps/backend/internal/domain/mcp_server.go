package domain

import (
	"context"
	"errors"
	"strings"
	"time"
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

// The ecosystems a tool server's package can be named in. The list is closed:
// the empty text, for a server that names no package, is the only other value
// mcp_servers.package_ecosystem holds.
const (
	MCPPackageEcosystemNPM  = "npm"
	MCPPackageEcosystemPyPI = "pypi"
)

// MCPPackageNameMaxLength is the most characters a tool server's package name
// may have. It is the longest name npm accepts, and the limit of
// mcp_servers.package_name.
const MCPPackageNameMaxLength = 214

// The refusals of a package identity. Each names the member by the JSON name
// the routes bind and is written for the caller; a route answers it with 400.
var (
	ErrMCPPackageEcosystemNotAccepted = errors.New(`packageEcosystem must be "npm", "pypi" or empty`)
	ErrMCPPackageNameNotAccepted      = errors.New("packageName must be UTF-8 text of at most 214 characters without a control character")
)

// NormalizeMCPPackageIdentity returns the ecosystem and package name as they
// are stored: each with the spaces around it removed. It refuses an ecosystem
// that is not "npm", "pypi" or empty, and a name that is longer than
// MCPPackageNameMaxLength characters, is not UTF-8 or holds a control
// character. Both are optional and neither is derived from anything else: an
// empty value stays empty.
func NormalizeMCPPackageIdentity(ecosystem, name string) (string, string, error) {
	ecosystem = strings.TrimSpace(ecosystem)
	switch ecosystem {
	case "", MCPPackageEcosystemNPM, MCPPackageEcosystemPyPI:
	default:
		return "", "", ErrMCPPackageEcosystemNotAccepted
	}

	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MCPPackageNameMaxLength {
		return "", "", ErrMCPPackageNameNotAccepted
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", "", ErrMCPPackageNameNotAccepted
		}
	}
	return ecosystem, name, nil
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
	// published as: the ecosystem ("npm" or "pypi") and the name in it. Both
	// are what the registering caller stated, and both are empty for a server
	// that names no package.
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
	// UpdateWithdrawingVerification writes the fields a caller edits, as Update
	// does, and withdraws the server's verification when the write changes its
	// URL, public key or verification URL. MCPService.UpdateMCPServer is its
	// only caller.
	UpdateWithdrawingVerification(ctx context.Context, server *MCPServer) (*MCPServerUpdateOutcome, error)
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

// MCPServerUpdateOutcome is what MCPServerRepository.UpdateWithdrawingVerification
// stored and what the row held before it.
type MCPServerUpdateOutcome struct {
	// Server is the row as stored by the update.
	Server *MCPServer
	// URLChanged, PublicKeyChanged and VerificationURLChanged say which of the
	// three differed from the stored value at the moment of the write.
	URLChanged             bool
	PublicKeyChanged       bool
	VerificationURLChanged bool
	// PreviousURL, PreviousPublicKey and PreviousVerificationURL are the stored
	// values the write replaced.
	PreviousURL             string
	PreviousPublicKey       string
	PreviousVerificationURL string
	// VerificationWithdrawn is true when the server was verified before the
	// write and the write returned it to pending.
	VerificationWithdrawn bool
	// AttestationsInvalidated is the number of attestations of the server the
	// write marked not valid.
	AttestationsInvalidated int
}

// EndpointChanged reports whether the write changed the URL, the public key or
// the verification URL.
func (o *MCPServerUpdateOutcome) EndpointChanged() bool {
	return o.URLChanged || o.PublicKeyChanged || o.VerificationURLChanged
}
