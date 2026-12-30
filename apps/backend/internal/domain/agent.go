package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// AgentType represents the type of AI agent
type AgentType string

const (
	// LLM Provider-based agents
	AgentTypeClaude  AgentType = "claude"
	AgentTypeGPT     AgentType = "gpt"
	AgentTypeGemini  AgentType = "gemini"
	AgentTypeLlama   AgentType = "llama"
	AgentTypeMistral AgentType = "mistral"
	AgentTypeCohere  AgentType = "cohere"

	// Framework-based agents
	AgentTypeLangChain      AgentType = "langchain"
	AgentTypeLlamaIndex     AgentType = "llamaindex"
	AgentTypeAutoGen        AgentType = "autogen"
	AgentTypeCrewAI         AgentType = "crewai"
	AgentTypeLangGraph      AgentType = "langgraph"
	AgentTypeHaystack       AgentType = "haystack"
	AgentTypeSemanticKernel AgentType = "semantic_kernel"

	// Copilot/Assistant types
	AgentTypeCopilot   AgentType = "copilot"
	AgentTypeAssistant AgentType = "assistant"
	AgentTypeChatbot   AgentType = "chatbot"

	// Autonomous agents
	AgentTypeAutoGPT AgentType = "autogpt"
	AgentTypeBabyAGI AgentType = "babyagi"

	// Generic types
	AgentTypeCustom AgentType = "custom"

	// Demo agents registered by `aim-sdk demo`: visibly a demo everywhere they
	// appear, and excluded from adoption/trust analytics by this one value.
	AgentTypeDemo AgentType = "demo"

	// Legacy support
	AgentTypeAI AgentType = "ai_agent"
)

// AgentStatus represents the verification status
type AgentStatus string

const (
	AgentStatusPending   AgentStatus = "pending"
	AgentStatusVerified  AgentStatus = "verified"
	AgentStatusSuspended AgentStatus = "suspended"
	AgentStatusRevoked   AgentStatus = "revoked"
)

// Agent represents an AI agent or MCP server
type Agent struct {
	ID                       uuid.UUID   `json:"id"`
	OrganizationID           uuid.UUID   `json:"organizationId"`
	Name                     string      `json:"name"`
	DisplayName              string      `json:"displayName"`
	Description              string      `json:"description"`
	AgentType                AgentType   `json:"agentType"`
	Status                   AgentStatus `json:"status"`
	Version                  string      `json:"version"`
	PublicKey                *string     `json:"publicKey"`
	EncryptedPrivateKey      *string     `json:"-"` // Stored encrypted, never exposed in API
	KeyAlgorithm             string      `json:"keyAlgorithm"`
	CertificateURL           string      `json:"certificateUrl"`
	RepositoryURL            string      `json:"repositoryUrl"`
	DocumentationURL         string      `json:"documentationUrl"`
	TrustScore               float64     `json:"trustScore"`
	VerifiedAt               *time.Time  `json:"verifiedAt"`
	LastCapabilityCheckAt    *time.Time  `json:"lastCapabilityCheckAt"`
	CapabilityViolationCount int         `json:"capabilityViolationCount"`
	IsCompromised            bool        `json:"isCompromised"`
	// Capability-based access control (simple MVP)
	TalksTo      []string `json:"talksTo"`      // List of MCP server names/IDs this agent can communicate with
	Capabilities []string `json:"capabilities"` // Agent capabilities (e.g., ["file:read", "api:call"])
	// Key rotation support
	KeyCreatedAt          *time.Time `json:"keyCreatedAt"`
	KeyExpiresAt          *time.Time `json:"keyExpiresAt"`
	KeyRotationGraceUntil *time.Time `json:"keyRotationGraceUntil,omitempty"`
	PreviousPublicKey     *string    `json:"-"` // Not in the agent's JSON; kept for display and the transition record, no verifier accepts it
	RotationCount         int        `json:"rotationCount"`
	// Post-Quantum Cryptography (PQC) support
	PQCPublicKey         *string    `json:"pqcPublicKey,omitempty"`
	PQCKeyAlgorithm      *string    `json:"pqcKeyAlgorithm,omitempty"` // ML-DSA-44, ML-DSA-65, ML-DSA-87
	HybridModeEnabled    bool       `json:"hybridModeEnabled"`
	PQCKeyCreatedAt      *time.Time `json:"pqcKeyCreatedAt,omitempty"`
	PQCKeyExpiresAt      *time.Time `json:"pqcKeyExpiresAt,omitempty"`
	PreviousPQCPublicKey *string    `json:"-"` // Not in the agent's JSON; kept for display and the transition record, no verifier accepts it
	CreatedAt            time.Time  `json:"createdAt"`
	UpdatedAt            time.Time  `json:"updatedAt"`
	CreatedBy            uuid.UUID  `json:"createdBy"`
	CreatedByName        string     `json:"createdByName"`                 // Denormalized for display
	CreatedByEmail       string     `json:"createdByEmail"`                // Denormalized for display
	CreatedBySDKTokenID  *uuid.UUID `json:"createdBySdkTokenId,omitempty"` // SDK token used to create this agent
	CreatedByAPIKeyID    *uuid.UUID `json:"createdByApiKeyId,omitempty"`   // API key used to create this agent
	UpdatedBy            *uuid.UUID `json:"updatedBy,omitempty"`           // User who last updated this agent
	UpdatedByName        string     `json:"updatedByName,omitempty"`       // Denormalized for display
	UpdatedByEmail       string     `json:"updatedByEmail,omitempty"`      // Denormalized for display
	// Tags applied to this agent (populated by join)
	Tags []Tag `json:"tags"`
	// Track when agent last performed an action (updated on every verify-action call)
	LastActive *time.Time `json:"lastActive"`
	// Track heartbeat for liveness monitoring
	LastHeartbeat *time.Time `json:"lastHeartbeat"`
	// Custom metadata for the agent (model, department, owner, etc.)
	Metadata map[string]interface{} `json:"metadata,omitempty"`
	// DeclaredPurpose is the publisher's optional structured declaration of what
	// the agent is for (atx-spec core.md §1.5). Identity/attestation + offline
	// detection signal only; never an authorization input. Nil = not declared.
	DeclaredPurpose *DeclaredPurpose `json:"declaredPurpose,omitempty"`
	// ExternalIdentity is the identity an outside platform gave the workload a
	// workload enrolment made this agent from. Nil for an agent no enrolment
	// made. It is not a member of the agent's own JSON: the agent read and list
	// routes answer it as externalIdentity.
	ExternalIdentity *AgentExternalIdentity `json:"-"`
	// RegistrationPendingReason says why a registration left the agent pending.
	// It is set by the registration that created the agent, empty when the agent
	// was verified, and not stored.
	RegistrationPendingReason string `json:"-"`
}

// AgentExternalIdentity is who an outside platform says an enrolled agent is:
// the issuer and the subject of the token that enrolled it, and the id of the
// workload enrolment rule that accepted the token. It is stored in the agents
// columns external_issuer, external_subject and enrollment_rule_id. The
// token's text is not part of it and is stored nowhere.
type AgentExternalIdentity struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	// EnrollmentRuleID is the id the rule had at the enrolment. It stays when
	// the rule is deleted.
	EnrollmentRuleID *uuid.UUID `json:"enrollmentRuleId,omitempty"`
}

// AgentListFilter narrows a list of an organization's agents to the agents
// whose status, type and outside identity equal its fields. An empty field
// does not narrow the list. The comparison is exact, so a value no agent holds
// matches no agent. ExternalIssuer and ExternalSubject are compared with the
// issuer and the subject of an agent's ExternalIdentity; an agent without one
// passes neither.
type AgentListFilter struct {
	Status          AgentStatus
	AgentType       AgentType
	ExternalIssuer  string
	ExternalSubject string
}

// Matches reports whether the agent passes the filter.
func (f AgentListFilter) Matches(agent *Agent) bool {
	if f.ExternalIssuer != "" && (agent.ExternalIdentity == nil || agent.ExternalIdentity.Issuer != f.ExternalIssuer) {
		return false
	}
	if f.ExternalSubject != "" && (agent.ExternalIdentity == nil || agent.ExternalIdentity.Subject != f.ExternalSubject) {
		return false
	}
	return (f.Status == "" || agent.Status == f.Status) &&
		(f.AgentType == "" || agent.AgentType == f.AgentType)
}

// Page returns the agents that pass the filter, cut to one page, and the count
// of all that pass. limit <= 0 returns all of them. A repository that holds
// its agents in memory answers GetByOrganizationFiltered with it.
func (f AgentListFilter) Page(agents []*Agent, limit, offset int) ([]*Agent, int) {
	matching := make([]*Agent, 0, len(agents))
	for _, agent := range agents {
		if f.Matches(agent) {
			matching = append(matching, agent)
		}
	}
	total := len(matching)
	if limit <= 0 {
		return matching, total
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return []*Agent{}, total
	}
	matching = matching[offset:]
	if len(matching) > limit {
		matching = matching[:limit]
	}
	return matching, total
}

// AgentRepository defines the interface for agent persistence
type AgentRepository interface {
	Create(agent *Agent) error
	GetByID(id uuid.UUID) (*Agent, error)
	GetByName(orgID uuid.UUID, name string) (*Agent, error)
	GetByOrganization(orgID uuid.UUID) ([]*Agent, error)
	GetByOrganizationPaged(orgID uuid.UUID, limit, offset int) ([]*Agent, int, error)
	// GetByOrganizationFiltered returns one page of the organization's agents
	// that pass the filter, newest first, and the count of all that pass.
	// limit <= 0 returns all of them. With an empty filter it is
	// GetByOrganizationPaged.
	//
	// The filter is a predicate of the query, not a pass over its rows: a
	// page of a filtered list reads the rows of that page, and its total
	// counts the agents that pass, not the organization's.
	GetByOrganizationFiltered(orgID uuid.UUID, filter AgentListFilter, limit, offset int) ([]*Agent, int, error)
	Update(agent *Agent) error
	// Delete deletes the agent's row and returns the status the row had. In
	// the same statement it writes the entry that keeps the agent on the
	// revocation lists. When no agent has the id it deletes nothing, writes
	// no entry and returns the empty status and no error.
	Delete(id uuid.UUID) (AgentStatus, error)
	List(limit, offset int) ([]*Agent, error)
	// ListRevokedIDs returns one page of the ids the revocation list names,
	// newest first: the revoked agents, and the deleted agents whose entry
	// the delete wrote.
	//
	// Separate from List because the revocation list is served on an unauthenticated
	// route: filtering in Go means every request reads every agent row, including the
	// JSONB columns, to emit the revoked subset. The predicate belongs in SQL.
	ListRevokedIDs(limit, offset int) ([]uuid.UUID, error)
	// SuspendAgentsWithExpiredKeys suspends every agent whose key expired before now
	// and whose rotation grace window, if any, has closed, and returns their ids.
	//
	// A dedicated write, not a read followed by Update: Update writes every column from
	// the struct, so a partial read destroys the columns it did not populate (#359).
	SuspendAgentsWithExpiredKeys(now time.Time) ([]uuid.UUID, error)
	UpdateTrustScore(id uuid.UUID, newScore float64) error
	MarkAsCompromised(id uuid.UUID) error
	UpdateLastActive(ctx context.Context, agentID uuid.UUID) error
	// UpdateHeartbeat sets last_heartbeat to the database's current time and returns
	// it. It writes no other agent column besides updated_at.
	UpdateHeartbeat(ctx context.Context, agentID uuid.UUID) (time.Time, error)
	// UpdateLastCapabilityCheck sets last_capability_check_at to the database's
	// current time and returns it. It writes no other agent column besides
	// updated_at.
	UpdateLastCapabilityCheck(ctx context.Context, agentID uuid.UUID) (time.Time, error)
	GetStaleAgents(ctx context.Context, staleSince time.Time) ([]*Agent, error)
	// GetByIDs returns the agents among ids that belong to callerOrgID. The
	// organization predicate is REQUIRED and runs in SQL — see the implementation.
	GetByIDs(ctx context.Context, callerOrgID uuid.UUID, ids []uuid.UUID) ([]*Agent, error)
}

// AgentStatusPermitsAuth reports whether an agent in this status may authenticate.
//
// SECURITY: allow-list, deliberately. `agents.status` is a plain VARCHAR(50) with no
// CHECK constraint (migration 001), so a value outside the four domain constants is
// storable, and a deny-list on {revoked, suspended} would authenticate every such value.
// An unrecognised status must fail closed.
//
// `pending` PASSES deliberately. AgentService.RegisterAgent sets it at registration, so
// it is the default state of an honestly registered agent, not an earned one. Denying it
// would break enrollment for every new agent while blocking nothing an attacker holds.
//
// This lives in domain because it is a property of AgentStatus, and because more than one
// package has to enforce it: the auth middlewares gate signature and API-key requests on
// it, and the OAuth token endpoint gates token ISSUANCE on it. Those two enforce it at
// different moments — issuance and use — and a second copy of the allow-list would be a
// second thing to keep in step.
func AgentStatusPermitsAuth(status AgentStatus) bool {
	switch status {
	case AgentStatusVerified, AgentStatusPending:
		return true
	default:
		return false
	}
}

// AgentStatusesPermittingAuth returns the statuses AgentStatusPermitsAuth admits, for a
// query that has to apply the rule in SQL: the counts of agents whose attestations
// count toward consensus pass this list as a parameter. It is the same allow-list as the
// function above, kept next to it, and TestAgentStatusesPermittingAuthAgreesWithTheRule
// fails when the two differ. Each call returns a new slice.
func AgentStatusesPermittingAuth() []AgentStatus {
	return []AgentStatus{AgentStatusVerified, AgentStatusPending}
}

// AgentStatusNamesPermittingAuth returns AgentStatusesPermittingAuth as the text values
// the agents.status column holds.
func AgentStatusNamesPermittingAuth() []string {
	statuses := AgentStatusesPermittingAuth()
	names := make([]string, len(statuses))
	for i, status := range statuses {
		names[i] = string(status)
	}
	return names
}

// AgentStatusDeniedMessage is the denial body for a status-denied request. It names the
// status so an operator whose agent stopped working can see why without opening a support
// ticket. That is safe only because every caller sends it after the credential verified:
// the API-key and service-token paths verify the credential before they read the status,
// and the signature authenticators read the agent row only through agentauth, which hands
// back the status only once the signature has verified. So it is only reached by a caller
// already holding valid credentials for that specific agent.
//
// The A2A routes that sign, attest or vouch for an agent also send it, to an
// authenticated caller the route has first checked to be of the agent's own
// organization. An agent of another organization is answered without its status.
func AgentStatusDeniedMessage(status AgentStatus) string {
	return "Agent is not permitted to authenticate (status: " + string(status) + ")"
}
