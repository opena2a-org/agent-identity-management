package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// VerificationProtocol represents the protocol used for verification
type VerificationProtocol string

const (
	VerificationProtocolMCP   VerificationProtocol = "MCP"
	VerificationProtocolA2A   VerificationProtocol = "A2A"
	VerificationProtocolACP   VerificationProtocol = "ACP"
	VerificationProtocolDID   VerificationProtocol = "DID"
	VerificationProtocolOAuth VerificationProtocol = "OAuth"
	VerificationProtocolSAML  VerificationProtocol = "SAML"
)

// VerificationType represents the type of verification
type VerificationType string

const (
	VerificationTypeIdentity   VerificationType = "identity"
	VerificationTypeCapability VerificationType = "capability"
	VerificationTypePermission VerificationType = "permission"
	VerificationTypeTrust      VerificationType = "trust"
)

// VerificationEventStatus represents the status of a verification event
type VerificationEventStatus string

const (
	VerificationEventStatusSuccess VerificationEventStatus = "success"
	VerificationEventStatusFailed  VerificationEventStatus = "failed"
	VerificationEventStatusPending VerificationEventStatus = "pending"
	VerificationEventStatusTimeout VerificationEventStatus = "timeout"
)

// VerificationResult represents the result of a verification
type VerificationResult string

const (
	VerificationResultVerified VerificationResult = "verified"
	VerificationResultDenied   VerificationResult = "denied"
	VerificationResultExpired  VerificationResult = "expired"
)

// InitiatorType represents who initiated the verification
type InitiatorType string

const (
	InitiatorTypeUser      InitiatorType = "user"
	InitiatorTypeAgent     InitiatorType = "agent"
	InitiatorTypeSystem    InitiatorType = "system"
	InitiatorTypeScheduler InitiatorType = "scheduler"
)

// VerificationEventSource records who stands behind an event's outcome. The
// server sets it from the code path that writes the event; no request body
// can set it.
type VerificationEventSource string

const (
	// VerificationEventSourceService: the server ran the check and set the outcome.
	VerificationEventSourceService VerificationEventSource = "service"
	// VerificationEventSourceSystem: a server-internal process recorded the event.
	VerificationEventSourceSystem VerificationEventSource = "system"
	// VerificationEventSourceCallerReported: an API caller's claim about the agent.
	VerificationEventSourceCallerReported VerificationEventSource = "caller_reported"
	// VerificationEventSourceAgentReported: the agent's own report about itself.
	VerificationEventSourceAgentReported VerificationEventSource = "agent_reported"
)

// ErrVerificationEventSourceRequired is returned for an event whose source is
// empty or not one the server records. No verification event is written
// without a known source.
var ErrVerificationEventSourceRequired = errors.New("verification event source is required")

// ErrVerificationEventNotFound is returned by a decision on an id that names no
// event of the given organization. An event of another organization is the same
// answer as no event.
var ErrVerificationEventNotFound = errors.New("verification event not found")

// ErrVerificationEventNotPending is returned by a decision on an event of the
// given organization that is no longer pending: it was approved, denied,
// expired or completed before. Nothing is written.
var ErrVerificationEventNotPending = errors.New("verification event is not pending")

// PendingVerificationWindow is how long a pending verification event can be
// approved or denied, counted from its creation. Past it the event reads as
// expired, a decision on it is refused, and the background expiry stores it as
// expired. The read route, the decision statement and the background expiry all
// read this one figure.
const PendingVerificationWindow = time.Hour

// ErrVerificationEventExpired is returned by a decision on an event of the
// given organization that is still stored as pending but was created longer
// ago than PendingVerificationWindow. Nothing is written; the agent has to ask
// again.
var ErrVerificationEventExpired = errors.New("verification event is past its pending window")

// IsKnown reports whether s is one of the sources a writer may record.
func (s VerificationEventSource) IsKnown() bool {
	switch s {
	case VerificationEventSourceService, VerificationEventSourceSystem,
		VerificationEventSourceCallerReported, VerificationEventSourceAgentReported:
		return true
	}
	return false
}

// VerificationEvent represents a real-time verification event for monitoring
type VerificationEvent struct {
	ID             uuid.UUID `json:"id"`
	OrganizationID uuid.UUID `json:"organizationId"`

	// Target can be either an Agent or MCP Server (one must be set, not both)
	AgentID       *uuid.UUID `json:"agentId,omitempty"`
	AgentName     *string    `json:"agentName,omitempty"`
	MCPServerID   *uuid.UUID `json:"mcpServerId,omitempty"`
	MCPServerName *string    `json:"mcpServerName,omitempty"`

	// Verification details
	Protocol         VerificationProtocol    `json:"protocol"`
	VerificationType VerificationType        `json:"verificationType"`
	Status           VerificationEventStatus `json:"status"`
	Result           *VerificationResult     `json:"result,omitempty"`

	// AllowedWithWarning is true on an event of an action that was let through
	// although a rule objected to it: the agent was not granted the capability,
	// is not yet verified, is below the capability's trust threshold, or a
	// security policy or an FGA check objected, and the organization's mode or
	// the policy let the action run. The writer of the event sets it; the
	// database then stores it true only on a row whose status is success and
	// whose result is verified or absent (migration 157: one trigger function,
	// on every insert and on every update that names the status, the result or
	// the flag). So an event that is written or left denied, failed, pending,
	// timed out or expired reads false, whatever it was before.
	AllowedWithWarning bool `json:"allowedWithWarning"`
	// EnforcementMode is the enforcement mode of the event's organization when
	// the event was recorded: the mode the writer applied when it names one,
	// else the organization's mode at the insert. A later write to the event
	// does not change it. It is absent on an event recorded before migration
	// 157. It is not StrictMode, which is the SDK's own report after the act.
	EnforcementMode *EnforcementMode `json:"enforcementMode,omitempty"`

	// Cryptographic proof
	Signature   *string `json:"signature,omitempty"`
	MessageHash *string `json:"messageHash,omitempty"`
	Nonce       *string `json:"nonce,omitempty"`
	PublicKey   *string `json:"publicKey,omitempty"`

	// Metrics
	Confidence float64 `json:"confidence"`
	TrustScore float64 `json:"trustScore"`
	DurationMs int     `json:"durationMs"`

	// Error handling
	ErrorCode   *string `json:"errorCode,omitempty"`
	ErrorReason *string `json:"errorReason,omitempty"`

	// Initiator information
	InitiatorType InitiatorType `json:"initiatorType"`
	InitiatorID   *uuid.UUID    `json:"initiatorId,omitempty"`
	InitiatorName *string       `json:"initiatorName,omitempty"`
	InitiatorIP   *string       `json:"initiatorIp,omitempty"`

	// Who stands behind the outcome. Written on create; not yet read back by
	// the list and detail queries, so it is not serialized.
	Source VerificationEventSource `json:"-"`

	// Context
	Action       *string `json:"action,omitempty"`
	ResourceType *string `json:"resourceType,omitempty"`
	ResourceID   *string `json:"resourceId,omitempty"`
	Location     *string `json:"location,omitempty"`

	// Configuration Drift Detection (WHO and WHAT)
	CurrentMCPServers   []string `json:"currentMcpServers,omitempty"`   // Runtime: MCP servers being communicated with
	CurrentCapabilities []string `json:"currentCapabilities,omitempty"` // Runtime: Capabilities being used
	DriftDetected       bool     `json:"driftDetected"`                 // Whether configuration drift was detected
	MCPServerDrift      []string `json:"mcpServerDrift,omitempty"`      // Unregistered MCP servers detected
	CapabilityDrift     []string `json:"capabilityDrift,omitempty"`     // Undeclared capabilities detected

	// Timestamps
	StartedAt   time.Time  `json:"startedAt"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`

	// SDK Execution Status (reported by SDK after verification decision)
	Executed       *bool      `json:"executed,omitempty"`       // Whether the function was actually executed
	StrictMode     *bool      `json:"strictMode,omitempty"`     // Whether SDK was in strict mode
	ExecutedAt     *time.Time `json:"executedAt,omitempty"`     // When execution occurred
	ExecutionError *string    `json:"executionError,omitempty"` // Error if execution failed

	// Additional data
	Details  *string                `json:"details,omitempty"`
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// VerificationQueryParams defines filters for admin verification queries
type VerificationQueryParams struct {
	Status      string
	RiskLevel   string
	Search      string
	SearchField string
	Limit       int
	Offset      int
}

// VerificationStatusCounts represents counts per verification status bucket
type VerificationStatusCounts struct {
	Pending  int `json:"pending"`
	Approved int `json:"approved"`
	Denied   int `json:"denied"`
	Expired  int `json:"expired"`
}

// VerificationEventRepository defines the interface for verification event storage
type VerificationEventRepository interface {
	Create(event *VerificationEvent) error
	GetByID(id uuid.UUID) (*VerificationEvent, error)
	GetByOrganization(orgID uuid.UUID, limit, offset int) ([]*VerificationEvent, int, error)
	GetByAgent(agentID uuid.UUID, limit, offset int) ([]*VerificationEvent, int, error)
	GetByMCPServer(mcpServerID uuid.UUID, limit, offset int) ([]*VerificationEvent, int, error)
	GetRecentEvents(orgID uuid.UUID, minutes int) ([]*VerificationEvent, error)
	GetPendingVerifications(orgID uuid.UUID) ([]*VerificationEvent, error)
	SearchAdminVerifications(orgID uuid.UUID, params VerificationQueryParams) ([]*VerificationEvent, int, *VerificationStatusCounts, error)
	GetStatistics(orgID uuid.UUID, startTime, endTime time.Time) (*VerificationStatistics, error)
	GetAgentStatistics(agentID uuid.UUID, startTime, endTime time.Time) (*AgentVerificationStatistics, error)
	// UpdateResult writes a result on the event with this id, whatever its
	// organization and status, and replaces its metadata. It is the write of the
	// automatic expiry, which has loaded the event and checked its owner before.
	// An administrator's decision goes through DecidePending.
	UpdateResult(id uuid.UUID, result VerificationResult, reason *string, metadata map[string]interface{}) error
	// DecidePending writes an administrator's decision on the event with this id
	// only when the event belongs to orgID, is still pending and was created
	// less than PendingVerificationWindow ago by the database's clock, and
	// merges metadata into the event's own. No row of orgID with this id is
	// ErrVerificationEventNotFound; a row that is no longer pending is
	// ErrVerificationEventNotPending; a pending row past its window is
	// ErrVerificationEventExpired. None of the three changes anything.
	DecidePending(id, orgID uuid.UUID, result VerificationResult, reason *string, metadata map[string]interface{}) error
	UpdateExecutionStatus(id uuid.UUID, executed bool, strictMode bool, executedAt time.Time, executionError *string) error
	Delete(id uuid.UUID) error
}

// VerificationStatistics represents aggregated verification metrics
type VerificationStatistics struct {
	TotalVerifications     int            `json:"totalVerifications"`
	SuccessCount           int            `json:"successCount"`
	FailedCount            int            `json:"failedCount"`
	PendingCount           int            `json:"pendingCount"`
	TimeoutCount           int            `json:"timeoutCount"`
	SuccessRate            float64        `json:"successRate"`
	AvgDurationMs          float64        `json:"avgDurationMs"`
	AvgConfidence          float64        `json:"avgConfidence"`
	AvgTrustScore          float64        `json:"avgTrustScore"`
	VerificationsPerMinute float64        `json:"verificationsPerMinute"`
	UniqueAgentsVerified   int            `json:"uniqueAgentsVerified"`
	ProtocolDistribution   map[string]int `json:"protocolDistribution"`
	TypeDistribution       map[string]int `json:"typeDistribution"`
	InitiatorDistribution  map[string]int `json:"initiatorDistribution"`
}

// AgentVerificationStatistics represents per-agent verification metrics for trust scoring
type AgentVerificationStatistics struct {
	AgentID            uuid.UUID `json:"agentId"`
	TotalVerifications int       `json:"totalVerifications"`
	SuccessCount       int       `json:"successCount"`
	FailedCount        int       `json:"failedCount"`
	SuccessRate        float64   `json:"successRate"` // 0.0-1.0
	AvgDurationMs      float64   `json:"avgDurationMs"`
	AvgConfidence      float64   `json:"avgConfidence"`
	LastVerification   time.Time `json:"lastVerification"`
}
