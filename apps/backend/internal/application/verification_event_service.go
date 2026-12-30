package application

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// ErrVerificationEventAgentNotFound is returned by CreateVerificationEvent and
// LogVerificationEvent when the agent does not exist or belongs to a different
// organization than the event. CreateVerificationEvent returns this one value
// in both cases so they cannot be told apart; when the agent read itself
// failed, it writes the cause to the log rather than into the error.
var ErrVerificationEventAgentNotFound = errors.New("agent not found")

// VerificationEventService handles verification event business logic
type VerificationEventService struct {
	eventRepo      domain.VerificationEventRepository
	agentRepo      domain.AgentRepository
	driftDetection *DriftDetectionService
}

// NewVerificationEventService creates a new verification event service
func NewVerificationEventService(
	eventRepo domain.VerificationEventRepository,
	agentRepo domain.AgentRepository,
	driftDetection *DriftDetectionService,
) *VerificationEventService {
	return &VerificationEventService{
		eventRepo:      eventRepo,
		agentRepo:      agentRepo,
		driftDetection: driftDetection,
	}
}

// LogVerificationEvent creates a new verification event (for automatic logging).
// source is set by the calling code path, never from a request body; an
// unknown source is refused before anything is read or written.
func (s *VerificationEventService) LogVerificationEvent(
	ctx context.Context,
	source domain.VerificationEventSource,
	orgID uuid.UUID,
	agentID uuid.UUID,
	protocol domain.VerificationProtocol,
	verificationType domain.VerificationType,
	status domain.VerificationEventStatus,
	durationMs int,
	initiatorType domain.InitiatorType,
	initiatorID *uuid.UUID,
	metadata map[string]interface{},
	marks ...VerificationEventMark,
) (*domain.VerificationEvent, error) {
	if !source.IsKnown() {
		return nil, fmt.Errorf("%w: got %q", domain.ErrVerificationEventSourceRequired, source)
	}

	// The agent must belong to the organization the event is recorded under.
	// Callers check ownership before they call; this comparison does not rely
	// on that. An organization of uuid.Nil is refused on either side.
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		// The cause stays on the server: an unknown agent, an agent of another
		// organization and a failed lookup all answer the same error, as
		// CreateVerificationEvent does.
		log.Printf("Verification event refused: agent %s could not be read: %v", agentID, err)
		return nil, ErrVerificationEventAgentNotFound
	}
	if agent == nil || orgID == uuid.Nil || agent.OrganizationID != orgID {
		return nil, ErrVerificationEventAgentNotFound
	}

	now := time.Now()
	agentIDPtr := &agentID
	agentNamePtr := &agent.DisplayName

	// Calculate confidence based on agent status and trust score
	// Since this is automatic logging without cryptographic verification,
	// we use a simplified calculation:
	// - Agent status contributes 40% (verified=0.40, pending=0.20, other=0)
	// - Trust score contributes 40% (trust score is already 0-1 in database)
	// - Event success contributes 20% (success=0.20, failed=0)
	confidence := 0.0
	switch agent.Status {
	case domain.AgentStatusVerified:
		confidence += 0.40
	case domain.AgentStatusPending:
		confidence += 0.20
	}
	// Trust score is stored as 0-1 in database (e.g., 0.88 = 88%)
	confidence += agent.TrustScore * 0.40
	if status == domain.VerificationEventStatusSuccess {
		confidence += 0.20
	}
	// Ensure confidence is between 0.0 and 1.0
	if confidence > 1.0 {
		confidence = 1.0
	}

	event := &domain.VerificationEvent{
		OrganizationID:   orgID,
		AgentID:          agentIDPtr,
		AgentName:        agentNamePtr,
		Protocol:         protocol,
		VerificationType: verificationType,
		Status:           status,
		Confidence:       confidence,
		TrustScore:       agent.TrustScore,
		DurationMs:       durationMs,
		InitiatorType:    initiatorType,
		InitiatorID:      initiatorID,
		StartedAt:        now.Add(-time.Duration(durationMs) * time.Millisecond),
		CompletedAt:      &now,
		CreatedAt:        now,
		Metadata:         metadata,
		Source:           source,
	}
	for _, mark := range marks {
		mark(event)
	}

	if err := s.eventRepo.Create(event); err != nil {
		return nil, fmt.Errorf("failed to create verification event: %w", err)
	}

	return event, nil
}

// VerificationEventMark sets a member of an event LogVerificationEvent is about
// to write.
type VerificationEventMark func(*domain.VerificationEvent)

// LetThroughWithWarning marks the event as one of an action that was let
// through although a rule objected to it. The repository stores the mark only
// on an event that is allowed (domain.VerificationEvent.AllowedWithWarning).
func LetThroughWithWarning(warned bool) VerificationEventMark {
	return func(event *domain.VerificationEvent) {
		event.AllowedWithWarning = warned
	}
}

// CreateVerificationEvent creates a verification event with full details.
// source is set by the calling code path and is deliberately not a field of
// CreateVerificationEventRequest, so nothing bound from a request can set it.
// An unknown source is refused before anything is read or written.
func (s *VerificationEventService) CreateVerificationEvent(
	ctx context.Context,
	source domain.VerificationEventSource,
	req *CreateVerificationEventRequest,
) (*domain.VerificationEvent, error) {
	if !source.IsKnown() {
		return nil, fmt.Errorf("%w: got %q", domain.ErrVerificationEventSourceRequired, source)
	}

	// The agent must belong to the organization the event is recorded under.
	// This comparison runs before any attribute of the agent is read and
	// before drift detection or the event repository is called, so an agent
	// of another organization is neither changed nor described. An unknown
	// agent and an agent of another organization return the same error.
	agent, err := s.agentRepo.GetByID(req.AgentID)
	if err != nil {
		log.Printf("Verification event refused: agent %s could not be read: %v", req.AgentID, err)
		return nil, ErrVerificationEventAgentNotFound
	}
	if agent == nil || agent.OrganizationID != req.OrganizationID {
		return nil, ErrVerificationEventAgentNotFound
	}

	agentIDPtr := &req.AgentID
	agentNamePtr := &agent.DisplayName

	// Set timestamps: StartedAt, CompletedAt, CreatedAt
	now := time.Now()
	startedAt := req.StartedAt
	if startedAt.IsZero() {
		startedAt = now
	}

	completedAt := req.CompletedAt
	if completedAt == nil && (req.Status == domain.VerificationEventStatusSuccess || req.Status == domain.VerificationEventStatusFailed) {
		completedAt = &now
	}

	event := &domain.VerificationEvent{
		OrganizationID:   req.OrganizationID,
		AgentID:          agentIDPtr,
		AgentName:        agentNamePtr,
		Protocol:         req.Protocol,
		VerificationType: req.VerificationType,
		Status:           req.Status,
		Result:           req.Result,
		Signature:        req.Signature,
		MessageHash:      req.MessageHash,
		Nonce:            req.Nonce,
		PublicKey:        req.PublicKey,
		Confidence:       req.Confidence,
		TrustScore:       agent.TrustScore,
		DurationMs:       req.DurationMs,
		ErrorCode:        req.ErrorCode,
		ErrorReason:      req.ErrorReason,
		InitiatorType:    req.InitiatorType,
		InitiatorID:      req.InitiatorID,
		InitiatorName:    req.InitiatorName,
		InitiatorIP:      req.InitiatorIP,
		Action:           req.Action,
		ResourceType:     req.ResourceType,
		ResourceID:       req.ResourceID,
		Location:         req.Location,
		StartedAt:        startedAt,
		CompletedAt:      completedAt,
		CreatedAt:        now,
		Details:          req.Details,
		Metadata:         req.Metadata,
		Source:           source,

		AllowedWithWarning: req.AllowedWithWarning,
		EnforcementMode:    req.EnforcementMode,

		// Store runtime configuration for drift tracking
		CurrentMCPServers:   req.CurrentMCPServers,
		CurrentCapabilities: req.CurrentCapabilities,
	}

	// Perform drift detection if runtime configuration provided
	if len(req.CurrentMCPServers) > 0 || len(req.CurrentCapabilities) > 0 {
		driftResult, err := s.driftDetection.DetectDrift(
			req.AgentID,
			req.CurrentMCPServers,
			req.CurrentCapabilities,
		)

		if err != nil {
			// Log error but don't fail the verification event creation
			log.Printf("Drift detection failed: %v", err)
		} else if driftResult != nil {
			// Store drift detection results in the event
			event.DriftDetected = driftResult.DriftDetected
			event.MCPServerDrift = driftResult.MCPServerDrift
			event.CapabilityDrift = driftResult.CapabilityDrift
		}
	}

	if err := s.eventRepo.Create(event); err != nil {
		return nil, fmt.Errorf("failed to create verification event: %w", err)
	}

	return event, nil
}

// GetVerificationEvent retrieves a verification event by ID
func (s *VerificationEventService) GetVerificationEvent(ctx context.Context, id uuid.UUID) (*domain.VerificationEvent, error) {
	return s.eventRepo.GetByID(id)
}

// ListVerificationEvents retrieves verification events for an organization
func (s *VerificationEventService) ListVerificationEvents(
	ctx context.Context,
	orgID uuid.UUID,
	limit, offset int,
) ([]*domain.VerificationEvent, int, error) {
	return s.eventRepo.GetByOrganization(orgID, limit, offset)
}

// ListAgentVerificationEvents retrieves verification events for a specific agent
func (s *VerificationEventService) ListAgentVerificationEvents(
	ctx context.Context,
	agentID uuid.UUID,
	limit, offset int,
) ([]*domain.VerificationEvent, int, error) {
	return s.eventRepo.GetByAgent(agentID, limit, offset)
}

// ListMCPVerificationEvents retrieves verification events for a specific MCP server
func (s *VerificationEventService) ListMCPVerificationEvents(
	ctx context.Context,
	mcpServerID uuid.UUID,
	limit, offset int,
) ([]*domain.VerificationEvent, int, error) {
	return s.eventRepo.GetByMCPServer(mcpServerID, limit, offset)
}

// GetRecentEvents retrieves recent verification events (for real-time monitoring)
func (s *VerificationEventService) GetRecentEvents(ctx context.Context, orgID uuid.UUID, minutes int) ([]*domain.VerificationEvent, error) {
	return s.eventRepo.GetRecentEvents(orgID, minutes)
}

// GetStatistics calculates verification statistics for a time range
func (s *VerificationEventService) GetStatistics(
	ctx context.Context,
	orgID uuid.UUID,
	startTime, endTime time.Time,
) (*domain.VerificationStatistics, error) {
	return s.eventRepo.GetStatistics(orgID, startTime, endTime)
}

// GetLast24HoursStatistics calculates statistics for the last 24 hours
func (s *VerificationEventService) GetLast24HoursStatistics(ctx context.Context, orgID uuid.UUID) (*domain.VerificationStatistics, error) {
	endTime := time.Now()
	startTime := endTime.Add(-24 * time.Hour)
	return s.eventRepo.GetStatistics(orgID, startTime, endTime)
}

// DecisionDisplayStatus is the word the admin list shows for a decided event.
// CreateVerification stores it in the event's metadata under displayStatus
// ("pending" on an event that waits for a decision), and the list prefers that
// value to the status column, so a decision has to write it.
func DecisionDisplayStatus(result domain.VerificationResult) (string, bool) {
	switch result {
	case domain.VerificationResultVerified:
		return "approved", true
	case domain.VerificationResultDenied:
		return "denied", true
	}
	return "", false
}

// DecideVerification writes an administrator's approval or denial on a pending
// verification event of orgID.
//
// The fields given are merged into the event's metadata, and displayStatus is
// set to the decision with them, so the admin list stops showing the event as
// pending. The repository refuses on its own: an id that names no event of
// orgID is domain.ErrVerificationEventNotFound, an event that is no longer
// pending is domain.ErrVerificationEventNotPending, and a pending event past
// domain.PendingVerificationWindow is domain.ErrVerificationEventExpired. None
// of the three changes anything.
func (s *VerificationEventService) DecideVerification(
	ctx context.Context,
	id uuid.UUID,
	orgID uuid.UUID,
	result domain.VerificationResult,
	reason *string,
	fields map[string]interface{},
) error {
	displayStatus, ok := DecisionDisplayStatus(result)
	if !ok {
		return fmt.Errorf("decide verification event %s: %q is not an approval or a denial", id, result)
	}
	metadata := make(map[string]interface{}, len(fields)+1)
	for k, v := range fields {
		metadata[k] = v
	}
	metadata["displayStatus"] = displayStatus
	return s.eventRepo.DecidePending(id, orgID, result, reason, metadata)
}

// UpdateVerificationResult writes a result on the event with this id, whatever
// its organization and status, and replaces its metadata. Only the automatic
// expiry calls it, on an event it has loaded and whose owner it has checked.
// An administrator's decision goes through DecideVerification.
func (s *VerificationEventService) UpdateVerificationResult(
	ctx context.Context,
	id uuid.UUID,
	result domain.VerificationResult,
	reason *string,
	metadata map[string]interface{},
) error {
	return s.eventRepo.UpdateResult(id, result, reason, metadata)
}

// UpdateExecutionStatus updates the SDK execution status for a verification event
func (s *VerificationEventService) UpdateExecutionStatus(
	ctx context.Context,
	id uuid.UUID,
	executed bool,
	strictMode bool,
	executedAt time.Time,
	executionError *string,
) error {
	return s.eventRepo.UpdateExecutionStatus(id, executed, strictMode, executedAt, executionError)
}

// DeleteVerificationEvent deletes a verification event
func (s *VerificationEventService) DeleteVerificationEvent(ctx context.Context, id uuid.UUID) error {
	return s.eventRepo.Delete(id)
}

// GetPendingVerifications retrieves all pending verification requests awaiting approval
func (s *VerificationEventService) GetPendingVerifications(ctx context.Context, orgID uuid.UUID) ([]*domain.VerificationEvent, error) {
	return s.eventRepo.GetPendingVerifications(orgID)
}

// SearchVerifications returns paginated verification events for admin workflows
func (s *VerificationEventService) SearchVerifications(
	ctx context.Context,
	orgID uuid.UUID,
	params domain.VerificationQueryParams,
) ([]*domain.VerificationEvent, int, *domain.VerificationStatusCounts, error) {
	return s.eventRepo.SearchAdminVerifications(orgID, params)
}

// CreateVerificationEventRequest represents a request to create a verification event
type CreateVerificationEventRequest struct {
	OrganizationID   uuid.UUID
	AgentID          uuid.UUID
	Protocol         domain.VerificationProtocol
	VerificationType domain.VerificationType
	Status           domain.VerificationEventStatus
	Result           *domain.VerificationResult
	Signature        *string
	MessageHash      *string
	Nonce            *string
	PublicKey        *string
	Confidence       float64
	DurationMs       int
	ErrorCode        *string
	ErrorReason      *string
	InitiatorType    domain.InitiatorType
	InitiatorID      *uuid.UUID
	InitiatorName    *string
	InitiatorIP      *string
	Action           *string
	ResourceType     *string
	ResourceID       *string
	Location         *string
	StartedAt        time.Time
	CompletedAt      *time.Time
	Details          *string
	Metadata         map[string]interface{}

	// AllowedWithWarning: the action was let through although a rule objected
	// to it. The repository stores it only on an event that is allowed.
	AllowedWithWarning bool
	// EnforcementMode is the mode the caller applied to the decision. Nil
	// records the organization's mode as the insert reads it.
	EnforcementMode *domain.EnforcementMode

	// Configuration Drift Detection (WHO and WHAT)
	CurrentMCPServers   []string // Runtime: MCP servers being communicated with
	CurrentCapabilities []string // Runtime: Capabilities being used
}
