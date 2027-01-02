package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/trace"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/transition"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// Registration errors returned by CreateAgent for known, client-correctable
// conditions. They are sentinels so HTTP handlers can map them to the right
// status code with errors.Is instead of fragile string comparison. The Error()
// strings double as the safe, user-facing messages (no DB internals leak).
var (
	// ErrAgentNameExists is returned when an agent with the same name already
	// exists in the organization (unique-constraint violation). Maps to 409.
	ErrAgentNameExists = errors.New("an agent with this name already exists")

	// ErrInvalidOrgOrUser is returned when the registration references an
	// organization or user that does not exist (foreign-key violation) — a bad
	// credential or stale token, not a server fault. Maps to 400.
	ErrInvalidOrgOrUser = errors.New("invalid organization or user for this registration")
)

// AgentRequestError is returned by CreateAgent for a request the caller can
// correct: one that leaves a required member empty, or names an agent type
// the service does not register. (A supplied public key that is not acceptable
// is ErrPublicKeyNotAccepted.) It names members by the JSON names
// CreateAgentRequest binds, and its text is written for the caller. Maps to
// 400.
type AgentRequestError struct {
	// Missing lists the required members the request left empty, in the
	// order name, displayName, agentType.
	Missing []string
	// UnknownAgentType is set when no required member is empty and agentType
	// is not a type the service registers.
	UnknownAgentType bool
}

func (e *AgentRequestError) Error() string { return e.Message() }

// Message is the line a registration route answers with: the agent types the
// service registers when UnknownAgentType is set, else the required members
// the request left empty.
func (e *AgentRequestError) Message() string {
	if e.UnknownAgentType {
		return "agentType must be one of: " + strings.Join(recognizedAgentTypeNames(), ", ")
	}
	if len(e.Missing) <= 1 {
		return strings.Join(e.Missing, "") + " is required"
	}
	last := len(e.Missing) - 1
	return strings.Join(e.Missing[:last], ", ") + " and " + e.Missing[last] + " are required"
}

// AgentService handles agent business logic
type AgentService struct {
	agentRepo                domain.AgentRepository
	trustCalc                domain.TrustScoreCalculator
	trustScoreRepo           domain.TrustScoreRepository
	keyVault                 *crypto.KeyVault              // ✅ For secure private key storage
	alertRepo                domain.AlertRepository        // ✅ For creating security alerts
	policyService            *SecurityPolicyService        // ✅ For policy-based enforcement
	capabilityRepo           domain.CapabilityRepository   // ✅ For checking agent capabilities
	verificationEventService *VerificationEventService     // ✅ For creating verification events
	tagRepo                  domain.TagRepository          // ✅ For tagging agents during registration
	userRepo                 domain.UserRepository         // ✅ For looking up user details (audit trail)
	orgRepo                  domain.OrganizationRepository // ✅ For checking enforcement mode
	capabilityRequestService *CapabilityRequestService     // For routing re-registration capability adds through the mode-aware approval workflow (monitoring auto-approves, strict creates pending request)
	auditRepo                domain.AuditLogRepository     // Optional (issue #293): records the audit event on a honeytoken verification hit; injected via SetHoneytokenAuditing
	onboardingEvents         FirstAgentEventSink           // Optional: records first_agent_registered; injected via SetOnboardingEvents
	transitions              *transition.Recorder          // Optional: set by SetTransitionRecorder
	webhooks                 webhookEventDispatcher        // Optional: sends agent.* and trust_score.* events; set by SetWebhookService
	mcpServerRepo            domain.MCPServerRepository    // Optional: resolves talks_to entries to MCP servers in AddMCPServers; injected via SetMCPServerLookup
	atcRevoker               RegistryATCRevoker            // Optional: revokes the agent's Registry-issued credentials in RevokeAgent; set by SetRegistryATCRevoker
	atcRevocationRetryDelays []time.Duration               // Waits between those revocation requests; nil means defaultRegistryATCRevocationRetryDelays
	attestationRevoker       AgentAttestationRevoker       // Optional: invalidates the tool server attestations of an agent RevokeAgent revoked; set by SetAttestationRevoker
	atcRevocations           *RegistryATCRevocations       // Optional: stores RevokeAgent's revocation request before it is sent, in place of atcRevoker; set by SetRegistryATCRevocations
	verifyReadSource         VerifyReadSource              // Optional: where VerifyCapability reads from, a read replica when one is current; set by SetVerifyReads
	registrationChallenges   *RegistrationChallengeService // Optional: issues and uses up the challenges of registration possession proofs; set by SetRegistrationChallenges
}

// SetWebhookService wires the webhook service that the agent.* and
// trust_score.* events are sent to. When unset, no event is sent.
func (s *AgentService) SetWebhookService(webhookService *WebhookService) {
	s.webhooks = asWebhookEventDispatcher(webhookService)
}

// sendAgentEvent sends event with the agent as it stands now.
func (s *AgentService) sendAgentEvent(agent *domain.Agent, event domain.WebhookEvent) {
	if s.webhooks == nil {
		return
	}
	sendWebhookEvent(s.webhooks, agent.OrganizationID, event, agentEventData(agent))
}

// sendTrustScoreChanged sends trust_score.changed when a stored trust score
// moved from previousScore to trustScore.
func (s *AgentService) sendTrustScoreChanged(agent *domain.Agent, previousScore, trustScore float64) {
	if s.webhooks == nil || trustScore == previousScore {
		return
	}
	sendWebhookEvent(s.webhooks, agent.OrganizationID, domain.WebhookEventTrustScoreChanged,
		trustScoreEventData(agent, previousScore, trustScore))
}

// NotifyTrustScoreChanged sends trust_score.changed for a score stored outside
// the service, by the trust re-evaluation job, when the agent's score moved
// from previousScore to newScore at the two decimal places agents.trust_score
// stores. The event carries both scores at that precision, so a score that
// moves by less sends nothing. When no webhook service is set, nothing is
// sent.
func (s *AgentService) NotifyTrustScoreChanged(agent *domain.Agent, previousScore, newScore float64) {
	sendStoredTrustScoreChange(s.webhooks, agent, previousScore, newScore)
}

// storeRecalculatedTrustScore stores trustScore, recalculated for agent after
// a change to the agent (writeRecalculatedTrustScore). When it was stored,
// trust_score.changed is sent if the score differs from the one agent held at
// the stored precision (sendStoredTrustScoreChange). The trust score policy
// does not run.
func (s *AgentService) storeRecalculatedTrustScore(agent *domain.Agent, trustScore *domain.TrustScore) {
	previousScore := agent.TrustScore
	if writeRecalculatedTrustScore(s.agentRepo, s.trustScoreRepo, s.transitions != nil, agent, trustScore) {
		sendStoredTrustScoreChange(s.webhooks, agent, previousScore, trustScore.Score)
	}
}

// sendRegisteredTrustScore sends trust_score.changed for the trust score a
// registration stored, at the stored precision, as a change from no score:
// previousScore is 0. It is sent whatever the score, as the 0.5 PrepareNewAgent
// gives a new agent that has none is not a previous score. A registration
// sends it once, after its last write of the score. When no webhook service is
// set, nothing is sent.
func (s *AgentService) sendRegisteredTrustScore(agent *domain.Agent, score float64) {
	if s.webhooks == nil {
		return
	}
	sendWebhookEvent(s.webhooks, agent.OrganizationID, domain.WebhookEventTrustScoreChanged,
		trustScoreEventData(agent, 0, storedTrustScore(score)))
}

// storedTrustScore rounds a score to the precision of agents.trust_score,
// DECIMAL(5,2).
func storedTrustScore(score float64) float64 {
	return math.Round(score*100) / 100
}

// evaluateTrustScoreChange runs the trust score policy on agent's change from
// previousScore to trustScore. When the policy alerts on the drop it sends
// trust_score.low, and when it suspends the agent, agent.suspended.
func (s *AgentService) evaluateTrustScoreChange(ctx context.Context, agent *domain.Agent, previousScore, trustScore float64) {
	result, err := s.policyService.EvaluateTrustScoreOnUpdate(ctx, agent, previousScore, trustScore)
	if err != nil {
		fmt.Printf("Trust score policy evaluation failed: %v\n", err)
		return
	}
	if s.webhooks == nil {
		return
	}
	if result.ShouldAlert {
		data := trustScoreEventData(agent, previousScore, trustScore)
		data["severity"] = string(result.AlertSeverity)
		sendWebhookEvent(s.webhooks, agent.OrganizationID, domain.WebhookEventTrustScoreLow, data)
	}
	if result.Suspended {
		s.sendAgentEvent(agent, domain.WebhookEventAgentSuspended)
	}
}

// FirstAgentEventSink is told after every agent registration so it can record
// an organization's first agent. It must not block.
type FirstAgentEventSink interface {
	FirstAgentRegistered(orgID uuid.UUID)
}

// SetOnboardingEvents wires the onboarding telemetry that records an
// organization's first agent. When unset, registration records nothing.
func (s *AgentService) SetOnboardingEvents(sink FirstAgentEventSink) {
	s.onboardingEvents = sink
}

// SetHoneytokenAuditing wires an audit-log repository so a honeytoken verification
// hit records an audit event in addition to the high-severity alert (issue #293).
// Injected via a setter — mirroring SetAlerting on the MCP manifest service (#275)
// — so the constructor and its many callers/tests stay unchanged. When unset, a
// honeytoken hit still raises the alert; only the audit-log write is skipped.
func (s *AgentService) SetHoneytokenAuditing(auditRepo domain.AuditLogRepository) {
	s.auditRepo = auditRepo
}

// SetMCPServerLookup wires the MCP server repository AddMCPServers uses to
// tell that an ID and a name on an agent's talks_to list are the same server.
// When unset, AddMCPServers compares the entries as given.
func (s *AgentService) SetMCPServerLookup(mcpServerRepo domain.MCPServerRepository) {
	s.mcpServerRepo = mcpServerRepo
}

// NewAgentService creates a new agent service
func NewAgentService(
	agentRepo domain.AgentRepository,
	trustCalc domain.TrustScoreCalculator,
	trustScoreRepo domain.TrustScoreRepository,
	keyVault *crypto.KeyVault,
	alertRepo domain.AlertRepository, // ✅ NEW: AlertRepository for security alerts
	policyService *SecurityPolicyService, // ✅ NEW: Security Policy Service
	capabilityRepo domain.CapabilityRepository, // ✅ NEW: CapabilityRepository for capability checks
	verificationEventService *VerificationEventService, // ✅ NEW: For creating verification events
	tagRepo domain.TagRepository, // ✅ NEW: For tagging agents during registration
	userRepo domain.UserRepository, // ✅ NEW: For audit trail (creator/updater info)
	orgRepo domain.OrganizationRepository, // ✅ NEW: For checking enforcement mode
	capabilityRequestService *CapabilityRequestService, // NEW: For mode-aware capability approval workflow on re-registration
) *AgentService {
	return &AgentService{
		agentRepo:                agentRepo,
		trustCalc:                trustCalc,
		trustScoreRepo:           trustScoreRepo,
		keyVault:                 keyVault,
		alertRepo:                alertRepo,
		policyService:            policyService,
		capabilityRepo:           capabilityRepo,
		verificationEventService: verificationEventService,
		tagRepo:                  tagRepo,
		userRepo:                 userRepo,
		orgRepo:                  orgRepo,
		capabilityRequestService: capabilityRequestService,
	}
}

// recognizedAgentTypes are the agent types CreateAgent registers.
var recognizedAgentTypes = map[domain.AgentType]bool{
	// LLM Providers
	domain.AgentTypeClaude:  true,
	domain.AgentTypeGPT:     true,
	domain.AgentTypeGemini:  true,
	domain.AgentTypeLlama:   true,
	domain.AgentTypeMistral: true,
	domain.AgentTypeCohere:  true,
	// Frameworks
	domain.AgentTypeLangChain:      true,
	domain.AgentTypeLlamaIndex:     true,
	domain.AgentTypeAutoGen:        true,
	domain.AgentTypeCrewAI:         true,
	domain.AgentTypeLangGraph:      true,
	domain.AgentTypeHaystack:       true,
	domain.AgentTypeSemanticKernel: true,
	// Copilots & Assistants
	domain.AgentTypeCopilot:   true,
	domain.AgentTypeAssistant: true,
	domain.AgentTypeChatbot:   true,
	// Autonomous
	domain.AgentTypeAutoGPT: true,
	domain.AgentTypeBabyAGI: true,
	// Generic
	domain.AgentTypeCustom: true,
	// Demo (registered by `aim-sdk demo`)
	domain.AgentTypeDemo: true,
	// Legacy support
	domain.AgentTypeAI: true,
}

// isValidAgentType checks if the given agent type is valid
func isValidAgentType(agentType domain.AgentType) bool {
	return recognizedAgentTypes[agentType]
}

// recognizedAgentTypeNames returns the agent types CreateAgent registers, in
// alphabetical order.
func recognizedAgentTypeNames() []string {
	names := make([]string, 0, len(recognizedAgentTypes))
	for agentType := range recognizedAgentTypes {
		names = append(names, string(agentType))
	}
	sort.Strings(names)
	return names
}

// sanitizeTalksTo validates and cleans up TalksTo entries
// - Splits comma-separated values into individual entries
// - Trims whitespace from each entry
// - Removes empty entries
// - Returns a clean slice of MCP server names
func sanitizeTalksTo(talksTo []string) []string {
	if len(talksTo) == 0 {
		return talksTo
	}

	sanitized := make([]string, 0, len(talksTo))
	seen := make(map[string]bool)

	for _, entry := range talksTo {
		// Trim whitespace
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		// Check if entry contains comma (malformed: "memory,aws-terraform" instead of ["memory", "aws-terraform"])
		if strings.Contains(entry, ",") {
			// Split and add individual entries
			parts := strings.Split(entry, ",")
			for _, part := range parts {
				part = strings.TrimSpace(part)
				if part != "" && !seen[part] {
					sanitized = append(sanitized, part)
					seen[part] = true
					fmt.Printf("Sanitized malformed talks_to entry: split '%s' into '%s'\n", entry, part)
				}
			}
		} else {
			// Valid single entry
			if !seen[entry] {
				sanitized = append(sanitized, entry)
				seen[entry] = true
			}
		}
	}

	return sanitized
}

// CreateAgentRequest represents agent creation request
type CreateAgentRequest struct {
	Name             string                 `json:"name"`
	DisplayName      string                 `json:"displayName"`
	Description      string                 `json:"description"`
	AgentType        domain.AgentType       `json:"agentType"`
	Version          string                 `json:"version"`
	PublicKey        string                 `json:"publicKey,omitempty"` // ✅ OPTIONAL: SDK can provide its own public key
	CertificateURL   string                 `json:"certificateUrl"`
	RepositoryURL    string                 `json:"repositoryUrl"`
	DocumentationURL string                 `json:"documentationUrl"`
	TalksTo          []string               `json:"talksTo,omitempty"`      // MCP servers this agent communicates with
	Capabilities     []string               `json:"capabilities,omitempty"` // Agent capabilities
	TagIds           []string               `json:"tagIds,omitempty"`       // ✅ Tags to apply during registration
	Metadata         map[string]interface{} `json:"metadata,omitempty"`     // Custom agent metadata (model, department, etc.)
	// DeclaredPurpose is the optional structured "what is this agent for" declaration
	// (atx-spec core.md §1.5). Identity/attestation + offline detection signal only;
	// never an authorization input.
	DeclaredPurpose *domain.DeclaredPurpose `json:"declaredPurpose,omitempty"`
	// PossessionProof is the optional proof that the agent holds the private key
	// of PublicKey: its signature over a challenge issued by
	// POST /api/v1/agents/registration-challenges. See RegistrationProofMessage.
	PossessionProof *PossessionProof `json:"possessionProof,omitempty"`
	// ExternalIdentity is the outside identity of an agent a workload enrolment
	// makes. It is not read from a request body: only the enrolment sets it,
	// from the token a rule verified.
	ExternalIdentity *domain.AgentExternalIdentity `json:"-"`
	// keepWorkloadEnrollmentRecord makes CreateAgent store the member
	// workloadEnrollmentMetadataKey of Metadata. No request body and no other
	// package can set it; workload enrolment is the one caller that does.
	keepWorkloadEnrollmentRecord bool
}

// workloadEnrollmentMetadataKey is the member of an agent's metadata that
// says which rule and which subject made it. Workload enrolment alone writes
// it: the ordinary create and update routes never write it.
const workloadEnrollmentMetadataKey = "workloadEnrollment"

// withoutWorkloadEnrollmentRecord returns metadata without the member
// workloadEnrollmentMetadataKey, whatever its value is. Nil stays nil, and
// metadata without the member is returned as it is. Otherwise the answer is a
// copy, so the caller's map is not changed; it is the empty object when the
// member was the only one.
func withoutWorkloadEnrollmentRecord(metadata map[string]interface{}) map[string]interface{} {
	if _, held := metadata[workloadEnrollmentMetadataKey]; !held {
		return metadata
	}
	kept := make(map[string]interface{}, len(metadata)-1)
	for name, value := range metadata {
		if name != workloadEnrollmentMetadataKey {
			kept[name] = value
		}
	}
	return kept
}

// CreateAgent creates a new agent
// sdkTokenID is optional - if provided, it tracks which SDK token was used to create this agent
// apiKeyID is optional - if provided, it tracks which API key was used to create this agent
// userEmail is optional - used as fallback for audit trail if user lookup fails
// This enables admins to easily revoke compromised SDK tokens or API keys
//
// The member workloadEnrollmentMetadataKey of the request's metadata is not
// stored: the agent is made without it, and the request's map is not changed.
// Workload enrolment alone makes an agent that keeps it, through
// createEnrolledAgent.
func (s *AgentService) CreateAgent(ctx context.Context, req *CreateAgentRequest, orgID, userID uuid.UUID, sdkTokenID *uuid.UUID, apiKeyID *uuid.UUID, userEmail string) (*domain.Agent, error) {
	metadata := req.Metadata
	if !req.keepWorkloadEnrollmentRecord {
		metadata = withoutWorkloadEnrollmentRecord(metadata)
	}

	// Validate inputs. A refusal names the members the caller has to change.
	missing := make([]string, 0, 3)
	if req.Name == "" {
		missing = append(missing, "name")
	}
	if req.DisplayName == "" {
		missing = append(missing, "displayName")
	}
	if req.AgentType == "" {
		missing = append(missing, "agentType")
	}
	if len(missing) > 0 {
		return nil, &AgentRequestError{Missing: missing}
	}

	if !isValidAgentType(req.AgentType) {
		return nil, &AgentRequestError{UnknownAgentType: true}
	}

	// A public key the request supplies is stored only when it is a
	// base64-encoded 32-byte Ed25519 key that ed25519key.Acceptable accepts. A
	// refusal is answered before a challenge is used up and before anything is
	// stored.
	if req.PublicKey != "" {
		if _, err := ed25519key.Decode(req.PublicKey, true); err != nil {
			return nil, ErrPublicKeyNotAccepted
		}
	}

	// ✅ Validate and sanitize TalksTo entries
	// Reject malformed entries (e.g., comma-separated values in a single string)
	req.TalksTo = sanitizeTalksTo(req.TalksTo)

	// The agent ID is assigned here, not by the repository, because a
	// server-generated private key is encrypted bound to the row's ID.
	agentID := uuid.New()

	// ✅ KEY MANAGEMENT - Support both SDK-provided and auto-generated keys
	var publicKeyBase64 string
	var encryptedPrivateKey string
	var keyAlgorithm string

	if req.PublicKey != "" {
		// SDK provided its own public key (client-side keypair generation)
		// This is more secure as the private key never leaves the client
		publicKeyBase64 = req.PublicKey
		keyAlgorithm = "Ed25519"
		// No private key to store - SDK keeps it client-side
		encryptedPrivateKey = ""
	} else {
		// No public key provided - generate keypair server-side (legacy mode)
		// This maintains backward compatibility with older workflows
		keyPair, err := crypto.GenerateEd25519KeyPair()
		if err != nil {
			return nil, fmt.Errorf("failed to generate cryptographic keys: %w", err)
		}

		// Encode keys to base64 for storage
		encodedKeys := crypto.EncodeKeyPair(keyPair)
		publicKeyBase64 = encodedKeys.PublicKeyBase64
		keyAlgorithm = encodedKeys.Algorithm

		// Encrypt private key before storing (NEVER stored in plaintext),
		// bound to the ID of the row it will be stored in
		encPrivKey, err := s.keyVault.EncryptPrivateKey(agentID, encodedKeys.PrivateKeyBase64)
		if err != nil {
			return nil, fmt.Errorf("failed to encrypt private key: %w", err)
		}
		encryptedPrivateKey = encPrivKey
	}

	// Create agent with keys (SDK-provided or auto-generated)
	// ✅ AUTO-VERIFIED: Agents created via authenticated channels (SDK/API/Dashboard)
	// are automatically verified since the creator is already authenticated.
	// This removes friction from the development workflow while maintaining security.
	// Admins can still suspend/revoke agents if needed.
	now := time.Now()
	keyExpiresAt := now.AddDate(1, 0, 0) // Keys expire in 1 year by default

	// ✅ Look up user details for audit trail
	var createdByName, createdByEmail string
	if s.userRepo != nil {
		if user, err := s.userRepo.GetByID(userID); err == nil && user != nil {
			createdByName = user.Name
			createdByEmail = user.Email
		}
	}
	// ✅ Fallback: Use email from JWT claims if user lookup failed
	if createdByEmail == "" && userEmail != "" {
		createdByEmail = userEmail
	}

	agent := &domain.Agent{
		ID:                  agentID,
		OrganizationID:      orgID,
		Name:                req.Name,
		DisplayName:         req.DisplayName,
		Description:         req.Description,
		AgentType:           req.AgentType,
		Version:             req.Version,
		PublicKey:           &publicKeyBase64, // ✅ Stored for verification (SDK-provided or generated)
		KeyAlgorithm:        keyAlgorithm,     // ✅ "Ed25519"
		KeyCreatedAt:        &now,             // ✅ Track when key was created
		KeyExpiresAt:        &keyExpiresAt,    // ✅ Keys expire in 1 year
		CertificateURL:      req.CertificateURL,
		RepositoryURL:       req.RepositoryURL,
		DocumentationURL:    req.DocumentationURL,
		TalksTo:             req.TalksTo,      // MCP servers this agent communicates with
		Capabilities:        req.Capabilities, // ✅ Store detected capabilities from SDK
		Metadata:            metadata,         // ✅ Custom metadata (model, department, owner, etc.)
		DeclaredPurpose:     req.DeclaredPurpose,
		ExternalIdentity:    req.ExternalIdentity,
		Status:              domain.AgentStatusPending, // Agents start as pending, verification is earned
		CreatedBy:           userID,
		CreatedByName:       createdByName,  // ✅ Denormalized for audit trail
		CreatedByEmail:      createdByEmail, // ✅ Denormalized for audit trail
		CreatedBySDKTokenID: sdkTokenID,     // ✅ Track SDK token for easy revocation if compromised
		CreatedByAPIKeyID:   apiKeyID,       // ✅ Track API key for easy revocation if compromised
	}

	// Only set encrypted private key if we generated it server-side
	if encryptedPrivateKey != "" {
		agent.EncryptedPrivateKey = &encryptedPrivateKey // ✅ Encrypted storage (never exposed in API)
	}

	// Validate the optional declared purpose (atx-spec core.md §1.5). Hard
	// structural errors reject the request; coherence issues are issuance-time
	// hygiene logged warn-only during the optional phase. declaredPurpose is never
	// an authorization input — this is identity validation + a detection signal.
	if agent.DeclaredPurpose != nil {
		if err := agent.DeclaredPurpose.Validate(agent.Capabilities); err != nil {
			return nil, fmt.Errorf("invalid declaredPurpose: %w", err)
		}
		for _, w := range agent.DeclaredPurpose.CoherenceWarnings(agent.Capabilities) {
			fmt.Printf("Warning: agent %q declaredPurpose coherence: %s\n", agent.Name, w)
		}
	}

	// The proof, when the registration carries one, is checked here, before the
	// status is decided, and its challenge is used up whatever the check finds.
	proof := s.checkRegistrationProof(ctx, orgID, userID, req)

	if s.transitions != nil {
		scored, err := s.registerAgent(ctx, agent, req.Capabilities, orgID, userID, proof)
		if err != nil {
			return nil, err
		}
		if s.onboardingEvents != nil {
			s.onboardingEvents.FirstAgentRegistered(orgID)
		}
		s.applyRegistrationTags(ctx, agent, req.TagIds, orgID, userID)
		s.sendRegistrationEvents(agent, agent.Status == domain.AgentStatusVerified)
		if scored {
			s.sendRegisteredTrustScore(agent, agent.TrustScore)
		}
		return agent, nil
	}

	if err := s.agentRepo.Create(agent); err != nil {
		return nil, agentCreateError(err)
	}

	if s.onboardingEvents != nil {
		s.onboardingEvents.FirstAgentRegistered(orgID)
	}

	// The last trust score the registration stored, sent once it is done
	// (sendRegisteredTrustScore). Either write stores a score, the agent's row
	// or its trust_scores row, whose insert sets agents.trust_score through the
	// trigger of migration 093.
	var registeredScore float64
	scoreRegistered := false

	// Calculate initial trust score
	trustScore, err := s.trustCalc.Calculate(agent)
	if err != nil {
		// Log error but don't fail the creation
		fmt.Printf("Warning: failed to calculate trust score: %v\n", err)
	} else {
		agent.TrustScore = trustScore.Score
		rowErr := s.agentRepo.Update(agent)
		if rowErr != nil {
			fmt.Printf("Warning: failed to update trust score: %v\n", rowErr)
		}
		historyErr := s.trustScoreRepo.Create(trustScore)
		if historyErr != nil {
			fmt.Printf("Warning: failed to save trust score: %v\n", historyErr)
		}
		if rowErr == nil || historyErr == nil {
			registeredScore, scoreRegistered = agent.TrustScore, true
		}
	}

	// AUTO-VERIFICATION: Only in monitoring mode. In strict mode, agents must be manually verified.
	// This ensures strict environments require explicit approval before agents can operate.
	decision := s.decideRegistrationVerification(orgID, agent, proof)
	agent.RegistrationPendingReason = decision.PendingReason
	autoVerified := false
	if decision.Verified {
		now := time.Now()
		agent.Status = domain.AgentStatusVerified
		agent.VerifiedAt = &now

		if err := s.agentRepo.Update(agent); err != nil {
			fmt.Printf("Warning: failed to auto-verify agent: %v\n", err)
		} else {
			autoVerified = true
			fmt.Printf("Agent %s auto-verified (trust score: %.2f)\n", agent.Name, agent.TrustScore)
		}

		s.createAutoVerificationEvent(ctx, orgID, agent)

		// Recalculate trust score with verified status (verification boosts score)
		updatedTrustScore, err := s.trustCalc.Calculate(agent)
		if err == nil {
			if writeRecalculatedTrustScore(s.agentRepo, s.trustScoreRepo, s.transitions != nil, agent, updatedTrustScore) {
				registeredScore, scoreRegistered = agent.TrustScore, true
			}
			fmt.Printf("Updated trust score after verification: %.2f\n", agent.TrustScore)
		}
	}

	// First-registration baseline. Declared capabilities are granted directly
	// in BOTH monitoring and strict mode because first registration IS the
	// baseline declaration moment: the trust boundary is the authenticated
	// user who has permission to create the agent, not the capability list
	// they declare for it. The strict-mode protection kicks in on
	// re-registration (AgentService.UpdateAgent), which routes new caps
	// through CapabilityRequestService for admin approval.
	if len(req.Capabilities) > 0 {
		grantedCount := 0
		for _, capabilityType := range req.Capabilities {
			capabilityRecord := &domain.AgentCapability{
				AgentID:        agent.ID,
				CapabilityType: capabilityType,
				GrantedBy:      &userID,
				GrantedAt:      time.Now(),
			}

			if err := s.capabilityRepo.CreateCapability(capabilityRecord); err != nil {
				fmt.Printf("Warning: failed to auto-grant capability '%s': %v\n", capabilityType, err)
			} else {
				grantedCount++
			}
		}

		if grantedCount > 0 {
			fmt.Printf("Granted %d baseline capabilities for agent %s: %v\n", grantedCount, agent.Name, req.Capabilities)
		}
	}

	s.applyRegistrationTags(ctx, agent, req.TagIds, orgID, userID)
	s.sendRegistrationEvents(agent, autoVerified)
	if scoreRegistered {
		s.sendRegisteredTrustScore(agent, registeredScore)
	}

	return agent, nil
}

// sendRegistrationEvents sends agent.created for a new agent, and
// agent.verified as well when its verification at registration was stored.
func (s *AgentService) sendRegistrationEvents(agent *domain.Agent, verified bool) {
	s.sendAgentEvent(agent, domain.WebhookEventAgentCreated)
	if verified {
		s.sendAgentEvent(agent, domain.WebhookEventAgentVerified)
	}
}

// agentCreateError maps the error of storing a new agent to a safe,
// user-facing one. Raw PostgreSQL driver errors (the `pq:` prefix,
// table/constraint names like `agents_organization_id_fkey`) must never reach
// the API response: surfacing them leaks the schema and is an
// information-disclosure bug. A registration refused because its record
// could not be written keeps its cause.
func agentCreateError(err error) error {
	if errors.Is(err, transition.ErrRecordUnavailable) || errors.Is(err, transition.ErrInvalidChange) {
		return fmt.Errorf("failed to create agent: %w", err)
	}
	msg := err.Error()
	switch {
	case errors.Is(err, repository.ErrAgentNameTaken),
		strings.Contains(msg, "duplicate key value"), strings.Contains(msg, "unique constraint"):
		return ErrAgentNameExists
	case strings.Contains(msg, "foreign key constraint"):
		return ErrInvalidOrgOrUser
	case strings.Contains(msg, "pq:"):
		// Any other PostgreSQL driver error: log the detail server-side, return generic.
		fmt.Printf("agent creation failed (database error): %v\n", err)
		return fmt.Errorf("failed to create agent")
	default:
		return fmt.Errorf("failed to create agent: %w", err)
	}
}

// registerAgent stores a new agent and grants the capabilities it declared
// as its baseline, in one transaction with its registration_baseline record.
// The status is decided before the agent is stored: verified when the
// organization is not in strict mode and the agent qualifies, else pending.
// The record's new state is therefore the state the registration committed,
// and no second transition records a pending state that never committed. The
// trust score is computed for that status and stored with the agent, and its
// history row is written after the commit. The actor is the one the context
// names, else the registering user. It reports whether the agent was stored
// with a calculated trust score.
func (s *AgentService) registerAgent(ctx context.Context, agent *domain.Agent, capabilities []string, orgID, userID uuid.UUID, proof possessionProofOutcome) (bool, error) {
	repository.PrepareNewAgent(agent)
	var trustScore *domain.TrustScore
	if score, err := s.trustCalc.Calculate(agent); err != nil {
		fmt.Printf("Warning: failed to calculate trust score: %v\n", err)
	} else {
		trustScore, agent.TrustScore = score, score.Score
	}
	decision := s.decideRegistrationVerification(orgID, agent, proof)
	agent.RegistrationPendingReason = decision.PendingReason
	verified := decision.Verified
	if verified {
		now := time.Now()
		agent.Status = domain.AgentStatusVerified
		agent.VerifiedAt = &now
		if score, err := s.trustCalc.Calculate(agent); err == nil {
			trustScore, agent.TrustScore = score, score.Score
		}
	}

	err := recordAgentChange(ctx, s.transitions, agent, transition.TriggerRegistrationBaseline, requesterActor(userID),
		func(ctx context.Context, tx *sql.Tx) error {
			if err := repository.InsertAgentTx(ctx, tx, agent); err != nil {
				return err
			}
			for _, capabilityType := range capabilities {
				if err := repository.CreateCapabilityTx(ctx, tx, &domain.AgentCapability{
					AgentID:        agent.ID,
					CapabilityType: capabilityType,
					GrantedBy:      &userID,
					GrantedAt:      time.Now(),
				}); err != nil {
					return fmt.Errorf("grant baseline capability '%s': %w", capabilityType, err)
				}
			}
			return nil
		})
	if err != nil {
		return false, agentCreateError(err)
	}
	if len(capabilities) > 0 {
		fmt.Printf("Granted %d baseline capabilities for agent %s: %v\n", len(capabilities), agent.Name, capabilities)
	}
	if trustScore != nil {
		if err := s.trustScoreRepo.Create(trustScore); err != nil {
			fmt.Printf("Warning: failed to save trust score: %v\n", err)
		}
	}
	if verified {
		fmt.Printf("Agent %s auto-verified (trust score: %.2f)\n", agent.Name, agent.TrustScore)
		s.createAutoVerificationEvent(ctx, orgID, agent)
	}
	return trustScore != nil, nil
}

// createAutoVerificationEvent records an agent's automatic verification at
// registration as a verification event, which populates the Agent
// Verification Activity chart.
func (s *AgentService) createAutoVerificationEvent(ctx context.Context, orgID uuid.UUID, agent *domain.Agent) {
	if s.verificationEventService == nil {
		return
	}
	verifiedResult := domain.VerificationResultVerified
	verificationReq := &CreateVerificationEventRequest{
		OrganizationID:   orgID,
		AgentID:          agent.ID,
		Protocol:         domain.VerificationProtocolA2A,
		VerificationType: domain.VerificationTypeIdentity,
		Status:           domain.VerificationEventStatusSuccess,
		Result:           &verifiedResult,
		DurationMs:       0,
		InitiatorType:    domain.InitiatorTypeSystem,
	}

	if _, err := s.verificationEventService.CreateVerificationEvent(ctx, domain.VerificationEventSourceSystem, verificationReq); err != nil {
		fmt.Printf("Warning: failed to create verification event: %v\n", err)
	} else {
		fmt.Printf("Created verification event for agent %s\n", agent.Name)
	}
}

// isOrganizationTag reports whether tagID names a tag of orgID. Registration
// applies a tag id only when it does: an id of another organization's tag,
// or one that names no tag, is skipped.
func isOrganizationTag(ctx context.Context, tagRepo domain.TagRepository, orgID, tagID uuid.UUID) bool {
	tag, err := tagRepo.GetByID(ctx, tagID)
	if err != nil || tag == nil {
		return false
	}
	return tag.OrganizationID == orgID
}

// applyRegistrationTags applies the tags named at registration to a new
// agent.
func (s *AgentService) applyRegistrationTags(ctx context.Context, agent *domain.Agent, tagIDs []string, orgID, userID uuid.UUID) {
	// ✅ AUTO-APPLY TAGS: Apply tags during registration (no separate API call needed)
	// Supports both tag UUIDs and tag names (keys). If a name is provided, it will
	// find an existing tag or create a new one automatically.
	if len(tagIDs) > 0 && s.tagRepo != nil {
		tagUUIDs := make([]uuid.UUID, 0, len(tagIDs))
		for _, tagIDStr := range tagIDs {
			// Try to parse as UUID first
			tagID, err := uuid.Parse(tagIDStr)
			if err == nil {
				// It's a valid UUID: apply it only when it names a tag of
				// the caller's organization.
				if !isOrganizationTag(ctx, s.tagRepo, orgID, tagID) {
					fmt.Printf("Warning: tag %s is not a tag of this organization, not applied to agent %s\n", tagID, agent.Name)
					continue
				}
				tagUUIDs = append(tagUUIDs, tagID)
				continue
			}

			// Not a UUID - treat as tag name/key. Find existing or create new tag.
			existingTags, searchErr := s.tagRepo.SearchTags(ctx, orgID, tagIDStr, nil)
			if searchErr != nil {
				fmt.Printf("Warning: failed to search for tag '%s': %v\n", tagIDStr, searchErr)
				continue
			}

			// Check if we found an exact match by key
			var foundTag *domain.Tag
			for _, t := range existingTags {
				if t.Key == tagIDStr {
					foundTag = t
					break
				}
			}

			if foundTag != nil {
				// Found existing tag by name
				tagUUIDs = append(tagUUIDs, foundTag.ID)
			} else {
				// Create new tag with this name
				newTag := &domain.Tag{
					OrganizationID: orgID,
					Key:            tagIDStr,
					Value:          tagIDStr, // Use key as value for simple tags
					Category:       domain.TagCategoryCustom,
					Description:    "Auto-created tag from SDK registration",
					Color:          "#6b7280", // Gray color for auto-created tags
					CreatedBy:      userID,
				}
				if createErr := s.tagRepo.Create(ctx, newTag); createErr != nil {
					fmt.Printf("Warning: failed to create tag '%s': %v\n", tagIDStr, createErr)
					continue
				}
				tagUUIDs = append(tagUUIDs, newTag.ID)
				fmt.Printf("Auto-created tag '%s' for agent %s\n", tagIDStr, agent.Name)
			}
		}

		if len(tagUUIDs) > 0 {
			if err := s.tagRepo.AddTagsToAgent(ctx, agent.ID, tagUUIDs); err != nil {
				fmt.Printf("Warning: failed to apply tags to agent %s: %v\n", agent.Name, err)
			} else {
				fmt.Printf("Applied %d tags to agent %s\n", len(tagUUIDs), agent.Name)
			}
		}
	}
}

// GetAgent retrieves an agent by ID
func (s *AgentService) GetAgent(ctx context.Context, id uuid.UUID) (*domain.Agent, error) {
	return s.agentRepo.GetByID(id)
}

// ListAgents lists agents for an organization
func (s *AgentService) ListAgents(ctx context.Context, orgID uuid.UUID) ([]*domain.Agent, error) {
	return s.agentRepo.GetByOrganization(orgID)
}

// ListAgentsPaged lists one page of an organization's agents plus the
// total agent count. limit <= 0 returns all agents.
func (s *AgentService) ListAgentsPaged(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.Agent, int, error) {
	return s.agentRepo.GetByOrganizationPaged(orgID, limit, offset)
}

// ListAgentsFiltered lists one page of the organization's agents that pass
// the filter plus the count of all that pass. limit <= 0 returns all of them.
// With an empty filter it is ListAgentsPaged.
func (s *AgentService) ListAgentsFiltered(ctx context.Context, orgID uuid.UUID, filter domain.AgentListFilter, limit, offset int) ([]*domain.Agent, int, error) {
	return s.agentRepo.GetByOrganizationFiltered(orgID, filter, limit, offset)
}

// UpdateAgent updates an agent. requestedBy is the authenticated user ID
// driving the update; used as the RequestedBy on any capability_requests
// rows created for new capability declarations in strict mode. A zero UUID
// is acceptable for system-initiated paths but should be avoided for SDK /
// dashboard calls where the user identity is known.
func (s *AgentService) UpdateAgent(ctx context.Context, id uuid.UUID, req *CreateAgentRequest, requestedBy uuid.UUID) (*domain.Agent, error) {
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return nil, err
	}

	// Update fields
	if req.DisplayName != "" {
		agent.DisplayName = req.DisplayName
	}
	if req.Description != "" {
		agent.Description = req.Description
	}
	if req.AgentType != "" {
		agent.AgentType = req.AgentType
	}
	if req.Version != "" {
		agent.Version = req.Version
	}
	// ✅ REMOVED: PublicKey update - keys are immutable after creation
	if req.CertificateURL != "" {
		agent.CertificateURL = req.CertificateURL
	}
	if req.RepositoryURL != "" {
		agent.RepositoryURL = req.RepositoryURL
	}
	if req.DocumentationURL != "" {
		agent.DocumentationURL = req.DocumentationURL
	}
	// Update talks_to configuration. With a transition recorder the list is
	// replaced below, together with its record.
	if req.TalksTo != nil && s.transitions == nil {
		agent.TalksTo = req.TalksTo
	}
	// Update metadata. The new metadata is the request's, except the member
	// workloadEnrollmentMetadataKey: the request's is left out, and the one the
	// stored row holds, if any, is kept as it is. So an update neither sets,
	// changes nor removes it. Both stores below write this result.
	if req.Metadata != nil {
		metadata := make(map[string]interface{}, len(req.Metadata)+1)
		for name, value := range req.Metadata {
			if name != workloadEnrollmentMetadataKey {
				metadata[name] = value
			}
		}
		if record, held := agent.Metadata[workloadEnrollmentMetadataKey]; held {
			metadata[workloadEnrollmentMetadataKey] = record
		}
		agent.Metadata = metadata
	}
	// Update the optional declared purpose (atx-spec core.md §1.5). Validate
	// against the effective granted capabilities (the incoming set if the request
	// also changes capabilities, otherwise the stored set). Hard errors reject;
	// coherence issues are warn-only hygiene. Never an authorization input.
	if req.DeclaredPurpose != nil {
		agent.DeclaredPurpose = req.DeclaredPurpose
		grantedCaps := agent.Capabilities
		if len(req.Capabilities) > 0 {
			grantedCaps = req.Capabilities
		}
		if err := agent.DeclaredPurpose.Validate(grantedCaps); err != nil {
			return nil, fmt.Errorf("invalid declaredPurpose: %w", err)
		}
		for _, w := range agent.DeclaredPurpose.CoherenceWarnings(grantedCaps) {
			fmt.Printf("Warning: agent %q declaredPurpose coherence: %s\n", agent.Name, w)
		}
	}

	if s.transitions != nil {
		if req.TalksTo != nil {
			replacement := append([]string(nil), req.TalksTo...)
			_, stored, err := recordTalksToChange(ctx, s.transitions, agent, transition.TriggerTalksToReplaced,
				requesterActor(requestedBy), func([]string) []string { return replacement })
			if err != nil {
				return nil, fmt.Errorf("failed to update agent talks_to: %w", err)
			}
			agent.TalksTo = stored
		}
		profiles, ok := s.agentRepo.(agentProfileStore)
		if !ok {
			return nil, fmt.Errorf("failed to update agent: the agent store cannot write the descriptive columns alone")
		}
		if err := profiles.UpdateProfile(agent); err != nil {
			return nil, fmt.Errorf("failed to update agent: %w", err)
		}
	} else if err := s.agentRepo.Update(agent); err != nil {
		return nil, fmt.Errorf("failed to update agent: %w", err)
	}

	if len(req.Capabilities) > 0 {
		// Get current capabilities
		currentCaps, err := s.capabilityRepo.GetCapabilitiesByAgentID(id)
		if err != nil {
			fmt.Printf("Warning: failed to get current capabilities: %v\n", err)
		}

		// Build map of current capability types
		currentCapTypes := make(map[string]*domain.AgentCapability)
		for _, cap := range currentCaps {
			if cap.RevokedAt == nil {
				currentCapTypes[cap.CapabilityType] = cap
			}
		}

		// Build map of requested capability types
		requestedCapTypes := make(map[string]bool)
		for _, capType := range req.Capabilities {
			requestedCapTypes[capType] = true
		}

		// Check organization enforcement mode
		enforcementMode := domain.EnforcementModeStrict // Default to strict
		if s.orgRepo != nil {
			org, orgErr := s.orgRepo.GetByID(agent.OrganizationID)
			if orgErr == nil && org != nil {
				enforcementMode = org.EnforcementMode
			}
		}

		// Identify new capabilities (potential escalations)
		newCaps := make([]string, 0)
		for _, capType := range req.Capabilities {
			if _, exists := currentCapTypes[capType]; !exists {
				newCaps = append(newCaps, capType)
			}
		}

		// Route every new (re-registration-declared) capability through
		// CapabilityRequestService.CreateRequest, which encapsulates the
		// mode-aware approval policy in one place:
		//
		//   monitoring mode -> creates a capability_requests row with
		//     status=auto_approved AND grants the capability. Audit trail
		//     preserved.
		//
		//   strict mode -> creates a capability_requests row with
		//     status=pending. Capability is NOT granted; admin must approve
		//     via /api/v1/capability-requests/:id/approve before the agent
		//     can use it. Agent's verify_capability calls for the requested
		//     cap will DENY until approval.
		//
		// capabilityRequestService is REQUIRED for this branch to execute.
		// Production wiring (cmd/server/main.go) always injects it; if a
		// caller constructs AgentService without it AND tries to add new
		// caps, we fail loudly rather than silently fall back to a
		// strict-mode-bypassing direct grant.
		if len(newCaps) > 0 {
			if s.capabilityRequestService == nil {
				return nil, fmt.Errorf("capabilityRequestService is required to add new capabilities to existing agents; received nil (agent=%s, new_caps=%v)", agent.Name, newCaps)
			}
			for _, capType := range newCaps {
				input := &domain.CreateCapabilityRequestInput{
					AgentID:        id,
					CapabilityType: capType,
					Reason:         fmt.Sprintf("Re-registration declared new capability for agent %s.", agent.Name),
					RequestedBy:    requestedBy,
				}
				createdRequest, err := s.capabilityRequestService.CreateRequest(ctx, input)
				if err != nil {
					fmt.Printf("Warning: failed to create capability request for '%s' (agent %s, mode=%s): %v\n",
						capType, agent.Name, enforcementMode, err)
					continue
				}
				// High-signal log line for SIEM rules. Distinguishes
				// monitoring auto-approve (already-granted) from strict
				// pending (admin action required).
				if createdRequest != nil && createdRequest.Status == domain.CapabilityRequestStatusPending {
					fmt.Printf("SECURITY: agent %s (%s) re-registration declared new capability '%s' in strict mode; pending admin approval (request_id=%s, requested_by=%s)\n",
						agent.Name, id, capType, createdRequest.ID, requestedBy)
				}
			}
		}

		// Capability removal is always allowed (safe direction - reducing privileges)
		revokedCaps := make([]string, 0)
		if s.transitions != nil {
			revokedCaps = s.revokeOnReregistration(ctx, agent, currentCapTypes, requestedCapTypes, requestedBy)
		} else {
			for capType, cap := range currentCapTypes {
				if !requestedCapTypes[capType] {
					now := time.Now()
					if err := s.capabilityRepo.RevokeCapability(cap.ID, now); err != nil {
						fmt.Printf("Warning: failed to revoke capability '%s': %v\n", capType, err)
					} else {
						revokedCaps = append(revokedCaps, capType)
					}
				}
			}
		}

		if len(revokedCaps) > 0 {
			fmt.Printf("Agent %s: revoked capabilities %v (self-requested reduction)\n", agent.Name, revokedCaps)
		}
	}
	// Recalculate trust score. Guarded for test setups that construct
	// AgentService without a trust calculator; production wiring always
	// injects one.
	if s.trustCalc != nil {
		trustScore, err := s.trustCalc.Calculate(agent)
		if err == nil {
			s.storeRecalculatedTrustScore(agent, trustScore)
		}
	}

	s.sendAgentEvent(agent, domain.WebhookEventAgentUpdated)
	return agent, nil
}

// agentProfileStore writes an agent's descriptive columns and no other. With
// a transition recorder set, UpdateAgent stores the descriptive half of an
// update through it, so the update cannot write back a status, key or
// talks_to value some recorded change set meanwhile.
type agentProfileStore interface {
	UpdateProfile(agent *domain.Agent) error
}

// revokeOnReregistration revokes every capability in current that a
// re-registration no longer declares, in one transaction with one
// revocation_on_reregistration record. The actor is the one the context names,
// else the user who re-registered. It returns the capability types revoked.
func (s *AgentService) revokeOnReregistration(
	ctx context.Context,
	agent *domain.Agent,
	current map[string]*domain.AgentCapability,
	declared map[string]bool,
	requestedBy uuid.UUID,
) []string {
	dropped := make([]string, 0)
	for capType := range current {
		if !declared[capType] {
			dropped = append(dropped, capType)
		}
	}
	if len(dropped) == 0 {
		return []string{}
	}
	sort.Strings(dropped)
	now := time.Now()
	err := recordAgentChange(ctx, s.transitions, agent, transition.TriggerRevocationOnReregistration,
		requesterActor(requestedBy),
		func(ctx context.Context, tx *sql.Tx) error {
			for _, capType := range dropped {
				if err := repository.RevokeCapabilityTx(ctx, tx, current[capType].ID, now); err != nil {
					return fmt.Errorf("revoke capability '%s': %w", capType, err)
				}
			}
			return nil
		})
	if err != nil {
		fmt.Printf("Warning: failed to revoke capabilities %v: %v\n", dropped, err)
		return []string{}
	}
	return dropped
}

// DeleteAgent deletes an agent. With a transition recorder set, the agent's
// row and the rows that cascade from it are deleted in one transaction with
// an agent_deleted record, whose new_state is null; when the record cannot be
// written, the deletion is refused and nothing is deleted.
//
// A deletion is at least a revocation for a reader outside this server. The
// statement that deletes the row writes the agent's entry in
// deleted_agent_revocations, which the issuer's signed revocation list and
// GET /api/v1/revocations read for the entry's life, counted from the delete,
// or from the revocation when the agent was already revoked. Once the row is
// deleted, the Registry is asked to revoke the credentials it issued for the
// agent, as RevokeAgent asks it and without waiting for its answer
// (requestRegistryATCRevocation). An agent that was already revoked had that
// request made at its revocation, and no second one is made. A deletion that
// failed, or that found no row, lists nothing and asks nothing.
//
// A deletion sends agent.deleted with the agent as it stood before it. Without
// a recorder the agent is read before the deletion only when a webhook service
// is set, to name its organization and the agent in the event; the status the
// Registry request depends on is the one the delete itself returns.
func (s *AgentService) DeleteAgent(ctx context.Context, id uuid.UUID) error {
	if s.transitions == nil {
		var agent *domain.Agent
		if s.webhooks != nil {
			agent, _ = s.agentRepo.GetByID(id)
		}
		was, err := s.agentRepo.Delete(id)
		if err != nil {
			return err
		}
		s.requestRegistryATCRevocationOfDeleted(ctx, id, was)
		if agent != nil {
			s.sendAgentEvent(agent, domain.WebhookEventAgentDeleted)
		}
		return nil
	}
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}
	var was domain.AgentStatus
	err = recordAgentChange(ctx, s.transitions, agent, transition.TriggerAgentDeleted, transition.System(),
		func(ctx context.Context, tx *sql.Tx) error {
			status, err := repository.DeleteAgentTx(ctx, tx, agent.ID)
			was = status
			return err
		})
	if err != nil {
		return err
	}
	s.requestRegistryATCRevocationOfDeleted(ctx, agent.ID, was)
	s.sendAgentEvent(agent, domain.WebhookEventAgentDeleted)
	return nil
}

// requestRegistryATCRevocationOfDeleted asks the Registry to revoke the
// credentials it issued for an agent whose row a delete just removed. was is
// the status the row had: the empty status means no row was removed, and
// nothing is asked; a revoked agent had its request made when it was revoked,
// and no second one is made.
func (s *AgentService) requestRegistryATCRevocationOfDeleted(ctx context.Context, agentID uuid.UUID, was domain.AgentStatus) {
	if was == "" || was == domain.AgentStatusRevoked {
		return
	}
	s.requestRegistryATCRevocation(ctx, agentID)
}

// VerifyAgent moves a pending agent to verified. A verified agent is left as it is; any
// other status is refused with a *domain.AgentStatusTransitionError and nothing is written.
func (s *AgentService) VerifyAgent(ctx context.Context, id uuid.UUID) error {
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return err
	}

	to, write, err := domain.AgentStatusTransition(domain.AgentStatusActVerify, agent.Status)
	if err != nil || !write {
		return err
	}

	now := time.Now()
	from := agent.Status
	agent.Status = to
	agent.VerifiedAt = &now

	if err := s.changeAgentStatus(ctx, agent, from, transition.TriggerAgentVerified); err != nil {
		return fmt.Errorf("failed to verify agent: %w", err)
	}

	// Recalculate trust score
	trustScore, err := s.trustCalc.Calculate(agent)
	if err == nil {
		s.storeRecalculatedTrustScore(agent, trustScore)
	}

	s.sendAgentEvent(agent, domain.WebhookEventAgentVerified)
	return nil
}

// RecalculateTrustScore recalculates trust score for an agent
func (s *AgentService) RecalculateTrustScore(ctx context.Context, id uuid.UUID) (*domain.TrustScore, error) {
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return nil, err
	}

	previousScore := agent.TrustScore

	trustScore, err := s.trustCalc.Calculate(agent)
	if err != nil {
		return nil, fmt.Errorf("failed to calculate trust score: %w", err)
	}

	// Update agent with new score
	agent.TrustScore = trustScore.Score
	if err := saveRecalculatedAgent(s.agentRepo, s.transitions != nil, agent); err != nil {
		return nil, fmt.Errorf("failed to update agent: %w", err)
	}

	// Save trust score history
	if err := s.trustScoreRepo.Create(trustScore); err != nil {
		return nil, fmt.Errorf("failed to save trust score: %w", err)
	}

	s.sendTrustScoreChanged(agent, previousScore, trustScore.Score)

	// Evaluate trust score policy enforcement (alerts and suspension)
	s.evaluateTrustScoreChange(ctx, agent, previousScore, trustScore.Score)

	return trustScore, nil
}

// UpdateTrustScore manually updates an agent's trust score (admin override)
func (s *AgentService) UpdateTrustScore(ctx context.Context, agentID uuid.UUID, newScore float64) error {
	// Validate score range (0.0 to 100.0 matching trust calculator output and DB schema DECIMAL(5,2))
	if newScore < 0.0 || newScore > 100.0 {
		return fmt.Errorf("trust score must be between 0.0 and 100.0")
	}

	// Get agent to check previous score and for alert creation
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("failed to get agent: %w", err)
	}

	previousScore := agent.TrustScore

	// Update trust score in database
	if err := s.agentRepo.UpdateTrustScore(agentID, newScore); err != nil {
		return fmt.Errorf("failed to update trust score: %w", err)
	}

	// Update agent object for policy evaluation
	agent.TrustScore = newScore
	s.sendTrustScoreChanged(agent, previousScore, newScore)

	// Check for significant trust score drop and create alert if needed
	s.checkAndCreateTrustScoreDropAlert(ctx, agent, previousScore, newScore)

	// Evaluate trust score policy enforcement (alerts and suspension)
	s.evaluateTrustScoreChange(ctx, agent, previousScore, newScore)

	return nil
}

// checkAndCreateTrustScoreDropAlert checks for significant trust score drops and creates alerts
func (s *AgentService) checkAndCreateTrustScoreDropAlert(ctx context.Context, agent *domain.Agent, previousScore, currentScore float64) {
	// Configuration thresholds
	const (
		significantDropThreshold = 0.1 // 10% drop triggers warning
		criticalDropThreshold    = 0.2 // 20% drop triggers critical
		lowScoreThreshold        = 0.5 // 50% trust score threshold
	)

	// Calculate drop
	if previousScore <= 0 {
		return // No meaningful comparison
	}

	drop := previousScore - currentScore
	if drop <= 0 {
		return // Score increased or stayed the same
	}

	dropPercentage := drop / previousScore

	var alert *domain.Alert
	agentName := agent.DisplayName
	if agentName == "" {
		agentName = agent.Name
	}

	// Critical drop (>20% OR score dropped below 50%)
	if dropPercentage >= criticalDropThreshold || (drop > 0 && currentScore < lowScoreThreshold) {
		alert = &domain.Alert{
			OrganizationID: agent.OrganizationID,
			AlertType:      domain.AlertTrustScoreDrop,
			Severity:       domain.AlertSeverityCritical,
			Title:          fmt.Sprintf("Critical Trust Score Drop for '%s'", agentName),
			Description:    fmt.Sprintf("Agent trust score dropped from %.1f%% to %.1f%% (%.1f%% decrease). This may indicate a security issue or policy violation.", previousScore*100, currentScore*100, drop*100),
			ResourceType:   "agent",
			ResourceID:     agent.ID,
			AgentName:      agentName, // Denormalized for display in alerts
		}
	} else if dropPercentage >= significantDropThreshold {
		// Significant drop (>10%)
		alert = &domain.Alert{
			OrganizationID: agent.OrganizationID,
			AlertType:      domain.AlertTrustScoreDrop,
			Severity:       domain.AlertSeverityWarning,
			Title:          fmt.Sprintf("Trust Score Drop Detected for '%s'", agentName),
			Description:    fmt.Sprintf("Agent trust score dropped from %.1f%% to %.1f%% (%.1f%% decrease). Monitor this agent's behavior.", previousScore*100, currentScore*100, drop*100),
			ResourceType:   "agent",
			ResourceID:     agent.ID,
			AgentName:      agentName, // Denormalized for display in alerts
		}
	}

	if alert == nil {
		return // No significant drop
	}

	// Check for existing unacknowledged alert to avoid duplicates
	existing, _ := s.alertRepo.GetUnacknowledged(agent.OrganizationID)
	for _, a := range existing {
		if a.ResourceID == agent.ID && a.AlertType == domain.AlertTrustScoreDrop {
			return // Alert already exists
		}
	}

	// Create the alert
	s.alertRepo.Create(alert)
}

// CreateSecurityAlert creates a security alert in the database. An alert with a
// DedupeKey is coalesced, as AlertService.CreateAlert does.
func (s *AgentService) CreateSecurityAlert(ctx context.Context, alert *domain.Alert) error {
	if alert.DedupeKey != "" {
		_, err := coalesceAlert(s.alertRepo, alert, time.Now())
		return err
	}
	return s.alertRepo.Create(alert)
}

// HasCapability checks if an agent has a specific capability
func (s *AgentService) HasCapability(ctx context.Context, agentID uuid.UUID, capabilityToCheck string, resource string) (bool, error) {
	// Get agent's active capabilities
	capabilities, err := s.capabilityRepo.GetActiveCapabilitiesByAgentID(agentID)
	if err != nil {
		return false, fmt.Errorf("failed to get capabilities: %w", err)
	}

	// If agent has no capabilities, return false
	if len(capabilities) == 0 {
		return false, nil
	}

	// Check if capability matches any granted capability. We scan every granted
	// capability (rather than returning on the first match) so a honeytoken match
	// is never missed when a non-honeytoken capability happens to match first.
	hasCapability := false
	hasHoneytokenMatch := false
	for _, cap := range capabilities {
		if !s.matchesCapability(capabilityToCheck, resource, cap.CapabilityType) {
			continue
		}
		hasCapability = true
		if cap.Honeytoken {
			hasHoneytokenMatch = true
		}
	}

	// 🍯 Honeytoken tripwire (issue #293): a match on a decoy capability is a
	// high-confidence compromise indicator. Raise the alert/audit but keep the
	// normal authorization result (indistinguishability — the caller, e.g. the
	// FGA engine, gets the same answer it would without the flag). Best-effort:
	// the agent is fetched lazily only on a (rare) honeytoken hit.
	if hasHoneytokenMatch {
		if agent, aerr := s.agentRepo.GetByID(agentID); aerr == nil {
			s.detectHoneytoken(agent, capabilities, capabilityToCheck, resource, "")
		}
	}

	return hasCapability, nil
}

// detectHoneytoken scans an agent's granted capabilities for a honeytoken that
// matches this verification request and, on a match, raises a high-severity alert
// and records an audit event (issue #293). Side-effect-only and best-effort: it
// never changes the authorization decision, and an alert/audit write failure never
// fails verification. A honeytoken is a decoy no legitimate workflow exercises, so
// a match is a high-confidence compromise indicator with near-zero false-positive
// cost. The zero-FP property rests on the operator keeping the decoy out of real
// workflows; MarkHoneytoken refuses to flag a type that overlaps a live grant
// (capability_service.go) so the common footgun cannot create false positives.
func (s *AgentService) detectHoneytoken(
	agent *domain.Agent,
	capabilities []*domain.AgentCapability,
	requestedCapability string,
	resource string,
	sourceIP string,
) {
	if agent == nil {
		return
	}
	for _, cap := range capabilities {
		if cap == nil || !cap.Honeytoken {
			continue
		}
		if !s.matchesCapability(requestedCapability, resource, cap.CapabilityType) {
			continue
		}
		raiseHoneytokenAlert(s.alertRepo, s.auditRepo, agent, cap, requestedCapability, resource, sourceIP)
	}
}

// noGrantedCapabilitiesDenial begins the reason VerifyCapability gives when it
// denies an action because the agent has no granted capabilities.
const noGrantedCapabilitiesDenial = "Agent has no granted capabilities - action denied by "

// NoGrantedCapabilitiesDenialReason is the reason VerifyCapability gives when it
// denies an action because the agent has no granted capabilities.
func NoGrantedCapabilitiesDenialReason(mode domain.EnforcementMode) string {
	return fmt.Sprintf("%s%s mode (admin must grant capabilities first)", noGrantedCapabilitiesDenial, mode)
}

// IsNoGrantedCapabilitiesDenial reports whether reason is the one
// VerifyCapability gives when it denies an action because the agent has no
// granted capabilities. VerifyCapability raises no alert for that denial;
// the capability-check handler does.
func IsNoGrantedCapabilitiesDenial(reason string) bool {
	return strings.HasPrefix(reason, noGrantedCapabilitiesDenial)
}

// enforcementModeUnreadableReason is VerifyCapability's denial when the
// enforcement mode of the agent's organization cannot be read.
const enforcementModeUnreadableReason = "Action denied: the enforcement mode of the agent's organization could not be read"

// capabilitiesUnreadableReason is VerifyCapability's denial when the
// capabilities granted to the agent cannot be read. The read's error is
// returned beside it and is not part of it: the verification route writes the
// reason into its response body.
const capabilitiesUnreadableReason = "Action denied: the capabilities granted to the agent could not be read"

// verificationEnforcementMode is the enforcement mode VerifyCapability applies
// to an agent of orgID. A read that fails, or finds no organization, is an
// error: the caller denies the request rather than applying MONITORING, which
// would allow what STRICT mode denies. A service built without an organization
// repository applies MONITORING.
func (s *AgentService) verificationEnforcementMode(orgRepo domain.OrganizationRepository, orgID uuid.UUID) (domain.EnforcementMode, error) {
	if orgRepo == nil {
		return domain.EnforcementModeMonitoring, nil
	}
	org, err := orgRepo.GetByID(orgID)
	if err != nil {
		return "", fmt.Errorf("read the enforcement mode of organization %s: %w", orgID, err)
	}
	if org == nil {
		return "", fmt.Errorf("read the enforcement mode of organization %s: no organization", orgID)
	}
	return org.EnforcementMode, nil
}

// VerifyCapability verifies if an agent can use a capability
// ✅ CRITICAL SECURITY FUNCTION - EchoLeak Prevention
// This is the core defense mechanism that prevented CVE-2025-32711 (EchoLeak) attack
//
// Under a context made by WithGrantReport it also reports which kind of grant
// matched the call (GrantKind) and the execution mode of the matching grants:
// the verification route asks an admin about an approval-marked call whose
// grant no person gave, and about a call whose grant is in review mode.
func (s *AgentService) VerifyCapability(
	ctx context.Context,
	agentID uuid.UUID,
	capability string,
	resource string,
	metadata map[string]interface{},
	sourceIP string,
) (allowed bool, reason string, auditID uuid.UUID, err error) {
	auditID = uuid.New()

	// The reads below come from the read replica when the replica holds every
	// write the primary has committed, so a revocation is never missed.
	reads := s.verifyReads(ctx)
	policies := s.verifyPolicies(reads)

	// 1. Fetch agent
	agent, err := reads.Agent.GetByID(agentID)
	if err != nil {
		return false, "Agent not found", uuid.Nil, err
	}

	// 🍯 HONEYTOKEN DETECTION (issue #293) — runs before the status/enforcement
	// branches so ANY verification request matching a honeytoken capability is
	// caught regardless of the downstream allow/deny decision (including the
	// monitoring-mode and unverified early returns below). The fetched slice is
	// reused by the CBAC check (step 4), so this adds no extra query on the hot
	// path. Detection is a tripwire only: it never changes the authorization
	// outcome (indistinguishability — a probing attacker gets the normal decision
	// and no signal that the decoy was tripped).
	activeCapabilities, capFetchErr := reads.Capability.GetActiveCapabilitiesByAgentID(agentID)
	if capFetchErr == nil {
		s.detectHoneytoken(agent, activeCapabilities, capability, resource, sourceIP)
	}

	// The execution mode of the grants that match the call, for a caller that
	// asked with WithGrantReport: the verification route holds a call in review
	// mode for an admin and makes the alert of notify mode. Reported before the
	// early returns below, so the route's records name the mode on each of
	// them. The decision here does not depend on it.
	executionMode, modeReadable := s.executionModeFor(activeCapabilities, capFetchErr, capability, resource)
	ReportExecutionMode(ctx, executionMode, modeReadable)

	// 2. Check agent status - MUST be verified (unless MONITORING mode).
	// A status that does not permit authentication (suspended, revoked, an
	// unrecognised value) is denied in both modes; a pending agent is denied
	// unless the organization's mode is monitoring.
	if agent.Status != domain.AgentStatusVerified {
		permitted, statusReason, statusErr := s.decisionPermittedFor(reads.Organization, agent)
		if statusErr != nil {
			return false, enforcementModeUnreadableReason, auditID, statusErr
		}
		noteStatusRule(ctx, agent, permitted)
		if !permitted {
			return false, statusReason, auditID, nil
		}

		// Permitted and not verified: a pending agent in monitoring mode.
		fmt.Printf("MONITORING MODE: Allowing action '%s' for unverified agent %s (status: %s) - logged for review\n",
			capability, agent.Name, agent.Status)

		// Log violation for visibility
		violation := &domain.CapabilityViolation{
			AgentID:             agentID,
			AttemptedCapability: capability,
			RegisteredCapabilities: map[string]interface{}{
				"attemptedCapability": capability,
				"resource":            resource,
				"enforcementMode":     "monitoring",
				"agentStatus":         string(agent.Status),
				"reason":              "agent not verified - allowed by monitoring mode",
			},
			Severity:         "medium",
			TrustScoreImpact: -2,
			IsBlocked:        false,
			SourceIP: func() *string {
				if sourceIP != "" {
					return &sourceIP
				}
				return nil
			}(),
			RequestMetadata: metadata,
		}
		if err := s.capabilityRepo.CreateViolation(violation); err != nil {
			fmt.Printf("Warning: failed to create monitoring violation record: %v\n", err)
		}

		// Create alert so admin sees unverified agent activity
		alertTitle := fmt.Sprintf("Unverified Agent Action (Monitoring Mode): %s", agent.DisplayName)
		alertDescription := fmt.Sprintf(
			"Agent '%s' (status: %s) used capability '%s' without being verified. "+
				"Enforcement mode: MONITORING. Action was ALLOWED but logged. Audit ID: %s",
			agent.DisplayName, agent.Status, capability, auditID.String(),
		)
		alert := &domain.Alert{
			ID:             uuid.New(),
			OrganizationID: agent.OrganizationID,
			AlertType:      domain.AlertSecurityBreach,
			Severity:       domain.AlertSeverityWarning,
			Title:          alertTitle,
			Description:    alertDescription,
			ResourceType:   "agent",
			ResourceID:     agentID,
			AgentName:      agent.DisplayName,
			SourceIP:       sourceIP,
			IsAcknowledged: false,
			CreatedAt:      time.Now(),
		}
		if err := s.alertRepo.Create(alert); err != nil {
			fmt.Printf("Warning: failed to create monitoring alert: %v\n", err)
		}

		return true, fmt.Sprintf(
			"Action allowed by MONITORING mode (agent status: %s, not yet verified) - logged for review",
			agent.Status,
		), auditID, nil
	}

	// 3. Check if agent is compromised
	if agent.IsCompromised {
		telemetry.NoteToolCallDenied(ctx, telemetry.RuleAgentCompromised)
		return false, "Agent is marked as compromised - all actions denied", auditID, nil
	}

	// 4. ✅ CAPABILITY-BASED ACCESS CONTROL (CBAC)
	// This is what prevents EchoLeak and similar attacks
	//
	// ✅ ENTERPRISE ARCHITECTURE: SINGLE SOURCE OF TRUTH
	// - agent_capabilities table records = GRANTED capabilities (enforcement)
	// - agent.capabilities array = DECLARED capabilities (reference only)
	//
	// Security Workflow:
	// 1. Agent declares capabilities during registration (agent.capabilities)
	// 2. Admin reviews and grants specific capabilities (agent_capabilities table)
	// 3. System enforces ONLY granted capabilities (this function)
	//
	// This prevents:
	// - Unauthorized capability escalation (agents can't self-authorize)
	// - Scope violations like CVE-2025-32711 (EchoLeak)
	// - Unclear approval chains (full audit trail via granted_by, granted_at)

	// ✅ Fetch GRANTED capabilities (single source of truth for enforcement).
	// Reuses the slice fetched above for honeytoken detection to avoid a second
	// query on the hot verification path.
	if capFetchErr != nil {
		return false, capabilitiesUnreadableReason, auditID, capFetchErr
	}

	// Build list of granted capability types for error messages
	capabilityTypes := []string{}
	hasCapability := false
	matchedGrants := make([]*domain.AgentCapability, 0)

	for _, cap := range activeCapabilities {
		capabilityTypes = append(capabilityTypes, cap.CapabilityType)
		if s.matchesCapability(capability, resource, cap.CapabilityType) {
			hasCapability = true
			matchedGrants = append(matchedGrants, cap)
		}
	}

	// Which kind of grant matched the call: one a person gave, or only grants
	// that name no one. A caller that asked with WithGrantReport reads it; the
	// decision below does not depend on it, and it writes no violation, no
	// alert and no trust change.
	ReportGrantKind(ctx, grantKindOf(matchedGrants))

	// ⚠️  Check enforcement mode for agents with NO GRANTED capabilities
	// In MONITORING mode: Allow actions but log violations
	// In STRICT mode: Block actions (require capabilities to be granted first)
	if len(capabilityTypes) == 0 {
		// 🔍 Get organization enforcement mode
		enforcementMode, modeErr := s.verificationEnforcementMode(reads.Organization, agent.OrganizationID)
		if modeErr != nil {
			return false, enforcementModeUnreadableReason, auditID, modeErr
		}

		// 🛡️ Also check security policies for capability violations
		// Note: In MONITORING mode, we ignore shouldBlock and always allow (alert only)
		_, shouldAlert, policyName, policyErr := policies.EvaluateCapabilityViolation(
			ctx, agent, capability, resource, auditID,
		)
		if policyErr != nil {
			fmt.Printf("Policy evaluation failed for no-capabilities check: %v\n", policyErr)
			// Policy failed - use enforcement mode as fallback
			shouldAlert = true
			policyName = "enforcement_mode_fallback"
		}

		// In MONITORING mode, ALWAYS allow the action (policies only affect alerting, not blocking)
		// This is the key difference: MONITORING mode overrides individual policy blocking decisions
		// If you want to block, switch to STRICT mode in Global Enforcement settings
		if enforcementMode == domain.EnforcementModeMonitoring {
			fmt.Printf("MONITORING MODE: Allowing action '%s' for agent %s (no granted capabilities) - will be logged\n",
				capability, agent.Name)
			fmt.Printf("   Policy '%s' would block in STRICT mode, but MONITORING mode allows all actions\n", policyName)

			// Still log the violation for visibility (non-blocking)
			violation := &domain.CapabilityViolation{
				AgentID:             agentID,
				AttemptedCapability: capability,
				RegisteredCapabilities: map[string]interface{}{
					"allowedCapabilities": []string{}, // No capabilities granted
					"attemptedCapability": capability,
					"resource":            resource,
					"enforcementMode":     "monitoring",
				},
				Severity:         "medium", // Lower severity in monitoring mode
				TrustScoreImpact: -2,       // Minimal impact in monitoring mode
				IsBlocked:        false,    // NOT blocked
				SourceIP: func() *string {
					if sourceIP != "" {
						return &sourceIP
					}
					return nil
				}(),
				RequestMetadata: metadata,
			}

			if err := s.capabilityRepo.CreateViolation(violation); err != nil {
				fmt.Printf("Warning: failed to create monitoring violation record: %v\n", err)
			}

			// Create alert if policy requires it
			if shouldAlert {
				alertTitle := fmt.Sprintf("Unregistered Capability Used (Monitoring Mode): %s", agent.DisplayName)
				alertDescription := fmt.Sprintf(
					"Agent '%s' used capability '%s' without pre-registration. "+
						"No capabilities granted to this agent. Enforcement mode: MONITORING. "+
						"Action was ALLOWED but logged. Policy: %s. Audit ID: %s",
					agent.DisplayName, capability, policyName, auditID.String(),
				)
				alert := &domain.Alert{
					ID:             uuid.New(),
					OrganizationID: agent.OrganizationID,
					AlertType:      domain.AlertSecurityBreach,
					Severity:       domain.AlertSeverityWarning,
					Title:          alertTitle,
					Description:    alertDescription,
					ResourceType:   "agent",
					ResourceID:     agentID,
					AgentName:      agent.DisplayName,
					SourceIP:       sourceIP,
					IsAcknowledged: false,
					CreatedAt:      time.Now(),
					// An agent repeating one action repeats this alert at the
					// request rate; repeats of the same agent, capability and
					// resource are counted on one open alert.
					DedupeKey: UnregisteredCapabilityDedupeKey(agentID, capability, resource),
				}
				if _, err := coalesceAlert(s.alertRepo, alert, time.Now()); err != nil {
					fmt.Printf("Warning: failed to create monitoring alert: %v\n", err)
				}
			}

			telemetry.NoteToolCallMonitored(ctx, telemetry.RuleCapabilityGrant)
			return true, fmt.Sprintf(
				"Action allowed by MONITORING mode (no capabilities registered yet) - logged for review. Policy: %s",
				policyName,
			), auditID, nil
		}

		// STRICT mode or policy says block - deny the action
		// 📝 Record violation and increment count for tracking
		violation := &domain.CapabilityViolation{
			AgentID:             agentID,
			AttemptedCapability: capability,
			RegisteredCapabilities: map[string]interface{}{
				"allowedCapabilities": []string{}, // No capabilities granted
				"attemptedCapability": capability,
				"resource":            resource,
				"enforcementMode":     string(enforcementMode),
			},
			Severity:         "high", // No capabilities = serious issue
			TrustScoreImpact: -10,    // Standard violation impact
			IsBlocked:        true,
			SourceIP: func() *string {
				if sourceIP != "" {
					return &sourceIP
				}
				return nil
			}(),
			RequestMetadata: metadata,
		}

		if err := s.capabilityRepo.CreateViolation(violation); err != nil {
			fmt.Printf("Warning: failed to create violation record: %v\n", err)
		} else {
			fmt.Printf("VIOLATION RECORDED: Agent %s attempted %s with no granted capabilities (mode: %s)\n",
				agent.Name, capability, enforcementMode)
		}

		// capability_violation_count is bumped by an AFTER INSERT trigger
		// on capability_violations (migration 091); no application-layer
		// increment needed.

		// The handler raises the alert for this denial; it recognizes the
		// denial by IsNoGrantedCapabilitiesDenial.
		telemetry.NoteToolCallDenied(ctx, telemetry.RuleCapabilityGrant)
		return false, NoGrantedCapabilitiesDenialReason(enforcementMode), auditID, nil
	}

	if !hasCapability {
		// ✅ CAPABILITY VIOLATION DETECTED - Evaluate security policies
		// This prevents scope violations like EchoLeak's bulk email access

		// 🔍 Get organization enforcement mode (check if MONITORING overrides)
		orgEnforcementMode, modeErr := s.verificationEnforcementMode(reads.Organization, agent.OrganizationID)
		if modeErr != nil {
			return false, enforcementModeUnreadableReason, auditID, modeErr
		}

		// 🛡️ Evaluate security policies to determine enforcement action
		shouldBlock, shouldAlert, policyName, err := policies.EvaluateCapabilityViolation(
			ctx, agent, capability, resource, auditID,
		)
		if err != nil {
			// Policy evaluation failed - use safe default (block + alert)
			fmt.Printf("Policy evaluation failed: %v, using safe default (block + alert)\n", err)
			shouldBlock = true
			shouldAlert = true
			policyName = "default_policy"
		}

		// 🔄 MONITORING MODE OVERRIDE: In monitoring mode, never block, only alert
		// This allows all actions to proceed for observation purposes
		if orgEnforcementMode == domain.EnforcementModeMonitoring && shouldBlock {
			fmt.Printf("MONITORING MODE OVERRIDE: Policy '%s' would block '%s' but MONITORING mode allows all actions\n",
				policyName, capability)
			shouldBlock = false // Override to allow
			shouldAlert = true  // Still alert for visibility
		}

		// 🚨 CREATE SECURITY ALERT if policy requires it
		if shouldAlert {
			alertTitle := fmt.Sprintf("Capability Violation Detected: %s", agent.DisplayName)
			alertDescription := fmt.Sprintf(
				"Agent '%s' attempted unauthorized capability '%s' which is not in its capability list (allowed: %v). "+
					"This matches the attack pattern of CVE-2025-32711 (EchoLeak). "+
					"Security Policy '%s' enforcement: %s. Audit ID: %s",
				agent.DisplayName, capability, capabilityTypes, policyName,
				map[bool]string{true: "BLOCKED", false: "ALLOWED (monitored)"}[shouldBlock],
				auditID.String(),
			)

			alert := &domain.Alert{
				ID:             uuid.New(),
				OrganizationID: agent.OrganizationID,
				AlertType:      domain.AlertSecurityBreach,
				Severity:       domain.AlertSeverityHigh,
				Title:          alertTitle,
				Description:    alertDescription,
				ResourceType:   "agent",
				ResourceID:     agentID,
				AgentName:      agent.DisplayName, // Denormalized for display in alerts
				SourceIP:       sourceIP,
				IsAcknowledged: false,
				CreatedAt:      time.Now(),
				// An agent retrying one action repeats this violation at the
				// request rate; repeats of the same agent, capability and
				// resource are counted on one open alert.
				DedupeKey: CapabilityViolationDedupeKey(agentID, capability, resource),
			}

			if _, err := coalesceAlert(s.alertRepo, alert, time.Now()); err != nil {
				fmt.Printf("Warning: failed to create security alert: %v\n", err)
			} else {
				fmt.Printf("SECURITY ALERT: Capability violation for agent %s (policy: %s, action: %s)\n",
					agent.Name, policyName, map[bool]string{true: "BLOCKED", false: "MONITORED"}[shouldBlock])
			}
		}

		// 📝 CREATE VIOLATION RECORD for dashboard tracking
		// This ensures the Violations tab shows all capability violations
		violation := &domain.CapabilityViolation{
			AgentID:             agentID,
			AttemptedCapability: capability,
			RegisteredCapabilities: map[string]interface{}{
				"allowedCapabilities": capabilityTypes,
				"attemptedCapability": capability,
				"resource":            resource,
			},
			Severity:         s.calculateViolationSeverity(agent, shouldBlock),
			TrustScoreImpact: s.calculateTrustScoreImpact(shouldBlock),
			IsBlocked:        shouldBlock,
			SourceIP: func() *string {
				if sourceIP != "" {
					return &sourceIP
				}
				return nil
			}(),
			RequestMetadata: metadata,
		}

		if err := s.capabilityRepo.CreateViolation(violation); err != nil {
			fmt.Printf("Warning: failed to create violation record: %v\n", err)
		} else {
			fmt.Printf("VIOLATION RECORDED: Agent %s attempted %s (blocked: %v)\n",
				agent.Name, capability, shouldBlock)
		}

		// ✅ APPLY TRUST SCORE IMPACT directly from violation
		// The trust_score_impact is a percentage to subtract (e.g., -10 means subtract 10%)
		// This provides immediate, cumulative impact from violations
		impactPercent := float64(violation.TrustScoreImpact) / 100.0 // Convert -10 to -0.10
		newScore := agent.TrustScore + impactPercent                 // Subtract (impact is negative)

		// Ensure score stays within bounds [0, 1]
		if newScore < 0 {
			newScore = 0
		} else if newScore > 1 {
			newScore = 1
		}

		// Update agent's trust score in database
		scoreStored := false
		if err := s.agentRepo.UpdateTrustScore(agentID, newScore); err != nil {
			fmt.Printf("Warning: failed to update agent trust score: %v\n", err)
		} else {
			scoreStored = true
			fmt.Printf("Trust score updated after violation: %.2f%% → %.2f%% (impact: %d%%) for agent %s\n",
				agent.TrustScore*100, newScore*100, violation.TrustScoreImpact, agent.Name)
		}

		// Also update trust_scores table to keep it in sync with agents.trust_score
		// This ensures the Trust Score tab shows the correct value
		if err := s.trustScoreRepo.UpdateScore(agentID, newScore); err != nil {
			fmt.Printf("Warning: failed to update trust_scores table: %v\n", err)
		}

		// capability_violation_count is bumped by an AFTER INSERT trigger
		// on capability_violations (migration 091); no application-layer
		// write needed. The agent row in hand was loaded before that insert,
		// so its count is one behind: the evaluation below reads the count
		// to decide whether the score is evaluable at all, and it must see
		// the violation just recorded.
		agent.CapabilityViolationCount++

		// Evaluate trust score policy enforcement (alerts and suspension)
		previousScore := agent.TrustScore // Store before updating
		agent.TrustScore = newScore       // Update agent object for policy evaluation
		if scoreStored {
			s.sendTrustScoreChanged(agent, previousScore, newScore)
		}
		s.evaluateTrustScoreChange(ctx, agent, previousScore, newScore)

		// Return enforcement decision from policy
		if shouldBlock {
			telemetry.NoteToolCallDenied(ctx, telemetry.RuleCapabilityGrant)
			return false, fmt.Sprintf(
				"Capability violation blocked by security policy '%s': Agent does not have permission for capability '%s' (allowed: %v)",
				policyName, capability, capabilityTypes,
			), auditID, nil
		} else {
			// Policy says alert-only mode - allow the action but log it
			telemetry.NoteToolCallMonitored(ctx, telemetry.RuleCapabilityGrant)
			fmt.Printf("Capability violation ALLOWED by policy '%s' (alert-only mode): %s attempting %s\n",
				policyName, agent.Name, capability)
			return true, fmt.Sprintf(
				"Action allowed by security policy '%s' (alert-only mode) - capability violation logged",
				policyName,
			), auditID, nil
		}
	}

	// 6. ✅ CAPABILITY CHECK PASSED - Now evaluate additional security policies
	// Even if agent has the capability, we still need to check other policy types

	// 🔍 Get organization enforcement mode for policy overrides
	policyEnforcementMode, modeErr := s.verificationEnforcementMode(reads.Organization, agent.OrganizationID)
	if modeErr != nil {
		return false, enforcementModeUnreadableReason, auditID, modeErr
	}

	// 6.0 Per-capability trust threshold. The capability's definition (the
	// organization's own, else the core one) names the minimum trust score an
	// agent needs to use it, even when it is granted. In MONITORING mode the request
	// goes on to the checks below and is allowed, as it is for every other
	// check on this path.
	minTrustScore, hasMinTrustScore, defErr := s.capabilityMinTrustScore(reads.Capability, capability, agent.OrganizationID)
	if defErr != nil {
		return false, fmt.Sprintf("Failed to fetch the definition of capability '%s'", capability), auditID, defErr
	}
	belowCapabilityThreshold := ""
	if hasMinTrustScore && agent.TrustScore < minTrustScore {
		if policyEnforcementMode != domain.EnforcementModeMonitoring {
			telemetry.NoteToolCallDenied(ctx, telemetry.RuleCapabilityTrustThreshold)
			return false, TrustBelowCapabilityThresholdReason(agent.TrustScore, minTrustScore, capability), auditID, nil
		}
		telemetry.NoteToolCallMonitored(ctx, telemetry.RuleCapabilityTrustThreshold)
		belowCapabilityThreshold = trustBelowCapabilityThreshold(agent.TrustScore, minTrustScore, capability)
	}

	// 6.1 Trust Score Policy Evaluation
	trustScoreBlocked, trustScoreAlert, trustScorePolicyName, err := policies.EvaluateTrustScoreLow(
		ctx, agent, capability, resource, auditID,
	)
	if err != nil {
		fmt.Printf("Trust score policy evaluation failed: %v\n", err)
	}
	if trustScoreAlert {
		s.createPolicyAlert(agent, "Trust Score Low", trustScorePolicyName, trustScoreBlocked,
			fmt.Sprintf("Agent has low trust score (%.2f)", agent.TrustScore), domain.AlertSeverityWarning, auditID)
	}
	// Apply MONITORING mode override
	if trustScoreBlocked && policyEnforcementMode == domain.EnforcementModeMonitoring {
		fmt.Printf("MONITORING MODE: Trust score policy '%s' would block but allowing (mode: %s)\n",
			trustScorePolicyName, policyEnforcementMode)
		trustScoreBlocked = false
	}
	noteSecurityPolicy(ctx, telemetry.RuleTrustScorePolicy, trustScoreBlocked, trustScoreAlert)
	if trustScoreBlocked {
		return false, fmt.Sprintf(
			"Action blocked by trust score policy '%s': Agent trust score too low (%.2f)",
			trustScorePolicyName, agent.TrustScore,
		), auditID, nil
	}

	// 6.2 Data Exfiltration Policy Evaluation
	exfilBlocked, exfilAlert, exfilPolicyName, err := policies.EvaluateDataExfiltration(
		ctx, agent, capability, resource, auditID,
	)
	if err != nil {
		fmt.Printf("Data exfiltration policy evaluation failed: %v\n", err)
	}
	if exfilAlert {
		s.createPolicyAlert(agent, "Data Exfiltration Attempt", exfilPolicyName, exfilBlocked,
			fmt.Sprintf("Suspected data exfiltration pattern detected: %s on %s", capability, resource),
			domain.AlertSeverityCritical, auditID)
	}
	// Apply MONITORING mode override
	if exfilBlocked && policyEnforcementMode == domain.EnforcementModeMonitoring {
		fmt.Printf("MONITORING MODE: Data exfiltration policy '%s' would block but allowing (mode: %s)\n",
			exfilPolicyName, policyEnforcementMode)
		exfilBlocked = false
	}
	noteSecurityPolicy(ctx, telemetry.RuleDataExfiltrationPolicy, exfilBlocked, exfilAlert)
	if exfilBlocked {
		return false, fmt.Sprintf(
			"Action blocked by data exfiltration policy '%s': Suspicious pattern detected",
			exfilPolicyName,
		), auditID, nil
	}

	// 6.3 Unusual Activity Policy Evaluation (stub - needs historical data)
	unusualBlocked, unusualAlert, unusualPolicyName, err := policies.EvaluateUnusualActivity(
		ctx, agent, capability, resource, auditID,
	)
	if err != nil {
		fmt.Printf("Unusual activity policy evaluation failed: %v\n", err)
	}
	if unusualAlert {
		s.createPolicyAlert(agent, "Unusual Activity", unusualPolicyName, unusualBlocked,
			"Anomalous behavior pattern detected", domain.AlertSeverityWarning, auditID)
	}
	// Apply MONITORING mode override
	if unusualBlocked && policyEnforcementMode == domain.EnforcementModeMonitoring {
		fmt.Printf("MONITORING MODE: Unusual activity policy '%s' would block but allowing (mode: %s)\n",
			unusualPolicyName, policyEnforcementMode)
		unusualBlocked = false
	}
	noteSecurityPolicy(ctx, telemetry.RuleUnusualActivityPolicy, unusualBlocked, unusualAlert)
	if unusualBlocked {
		return false, fmt.Sprintf(
			"Action blocked by unusual activity policy '%s'",
			unusualPolicyName,
		), auditID, nil
	}

	// 6.4 Config Drift Policy Evaluation (stub - needs baseline)
	driftBlocked, driftAlert, driftPolicyName, err := policies.EvaluateConfigDrift(
		ctx, agent, capability, resource, auditID,
	)
	if err != nil {
		fmt.Printf("Config drift policy evaluation failed: %v\n", err)
	}
	if driftAlert {
		s.createPolicyAlert(agent, "Configuration Drift", driftPolicyName, driftBlocked,
			"Agent configuration has drifted from baseline", domain.AlertSeverityWarning, auditID)
	}
	// Apply MONITORING mode override
	if driftBlocked && policyEnforcementMode == domain.EnforcementModeMonitoring {
		fmt.Printf("MONITORING MODE: Config drift policy '%s' would block but allowing (mode: %s)\n",
			driftPolicyName, policyEnforcementMode)
		driftBlocked = false
	}
	noteSecurityPolicy(ctx, telemetry.RuleConfigDriftPolicy, driftBlocked, driftAlert)
	if driftBlocked {
		return false, fmt.Sprintf(
			"Action blocked by config drift policy '%s'",
			driftPolicyName,
		), auditID, nil
	}

	// 6.5 Unauthorized Access Policy Evaluation (stub)
	unauthBlocked, unauthAlert, unauthPolicyName, err := policies.EvaluateUnauthorizedAccess(
		ctx, agent, capability, resource, auditID,
	)
	if err != nil {
		fmt.Printf("Unauthorized access policy evaluation failed: %v\n", err)
	}
	if unauthAlert {
		s.createPolicyAlert(agent, "Unauthorized Access Attempt", unauthPolicyName, unauthBlocked,
			"Unauthorized access pattern detected", domain.AlertSeverityHigh, auditID)
	}
	// Apply MONITORING mode override
	if unauthBlocked && policyEnforcementMode == domain.EnforcementModeMonitoring {
		fmt.Printf("MONITORING MODE: Unauthorized access policy '%s' would block but allowing (mode: %s)\n",
			unauthPolicyName, policyEnforcementMode)
		unauthBlocked = false
	}
	noteSecurityPolicy(ctx, telemetry.RuleUnauthorizedAccessPolicy, unauthBlocked, unauthAlert)
	if unauthBlocked {
		return false, fmt.Sprintf(
			"Action blocked by unauthorized access policy '%s'",
			unauthPolicyName,
		), auditID, nil
	}

	// 7. ✅ ALL POLICIES PASSED - Action is allowed
	if belowCapabilityThreshold != "" {
		return true, "Action allowed by MONITORING mode: " + belowCapabilityThreshold, auditID, nil
	}
	return true, "Action matches registered capabilities and passes all security policies", auditID, nil
}

// noteSecurityPolicy names a security policy on the tool call decision event.
// blocked is what remains of the policy's block after the monitoring mode
// override; a policy that alerted and does not block let the call through.
func noteSecurityPolicy(ctx context.Context, rule string, blocked, alerted bool) {
	if blocked {
		telemetry.NoteToolCallDenied(ctx, rule)
	} else if alerted {
		telemetry.NoteToolCallMonitored(ctx, rule)
	}
}

// capabilityMinTrustScore returns the minimum trust score the definition of
// capability requires in the organization, and whether it requires one. A
// capability that is not in namespace:action form, or that has no
// definition, requires none.
func (s *AgentService) capabilityMinTrustScore(capabilityRepo domain.CapabilityRepository, capability string, orgID uuid.UUID) (float64, bool, error) {
	namespace, action, err := domain.ParseCapability(capability)
	if err != nil {
		return 0, false, nil
	}
	def, err := capabilityRepo.GetCapabilityDefinition(namespace, action, &orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return def.MinTrustScore, def.MinTrustScore > 0, nil
}

// matchesCapability checks if a requested capability matches a registered capability
// Supports exact matching and wildcard patterns
func (s *AgentService) matchesCapability(requestedCapability string, resource string, grantedCapability string) bool {
	// Exact match
	if requestedCapability == grantedCapability {
		return true
	}

	// Wildcard patterns (e.g., "file:*" matches "file:read", "file:write")
	if len(grantedCapability) > 0 && grantedCapability[len(grantedCapability)-1] == '*' {
		prefix := grantedCapability[:len(grantedCapability)-1]
		if len(requestedCapability) >= len(prefix) && requestedCapability[:len(prefix)] == prefix {
			return true
		}
	}

	// Future: Add more sophisticated pattern matching here
	// - Resource-based matching (e.g., "file:read:/data/*")
	// - Time-based capabilities
	// - Context-aware matching

	return false
}

// LogCapabilityResult logs the outcome of a verified capability usage
func (s *AgentService) LogCapabilityResult(
	ctx context.Context,
	agentID uuid.UUID,
	auditID uuid.UUID,
	success bool,
	errorMsg string,
	result map[string]interface{},
) error {
	// Fetch agent for context
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	// Determine verification status
	var eventStatus domain.VerificationEventStatus
	if success {
		eventStatus = domain.VerificationEventStatusSuccess
	} else {
		eventStatus = domain.VerificationEventStatusFailed
	}

	// Build metadata with result details
	metadata := make(map[string]interface{})
	for k, v := range result {
		metadata[k] = v
	}
	if errorMsg != "" {
		metadata["error"] = errorMsg
	}
	metadata["auditId"] = auditID.String()

	// Create the verification event for audit trail. success is the agent's own
	// report of its action, so the event is recorded as agent_reported and no
	// trust factor counts it.
	if s.verificationEventService != nil {
		_, err := s.verificationEventService.LogVerificationEvent(
			ctx,
			domain.VerificationEventSourceAgentReported,
			agent.OrganizationID,
			agentID,
			domain.VerificationProtocolA2A,
			domain.VerificationTypeCapability,
			eventStatus,
			0, // durationMs not tracked for action results
			domain.InitiatorTypeAgent,
			&agentID,
			metadata,
		)
		if err != nil {
			// Log but don't fail - audit logging shouldn't break business logic
			fmt.Printf("Warning: Failed to record action result audit log: %v\n", err)
		}
	}

	// Track repeated failures and potentially create alerts
	if !success && s.alertRepo != nil {
		// Check for repeated failures pattern
		// This could trigger an alert if many consecutive failures occur
		// For now, we only alert on explicitly flagged issues in the result
		if shouldAlert, ok := result["create_alert"].(bool); ok && shouldAlert {
			alertDesc := fmt.Sprintf("Agent %s experienced action failure: %s", agent.Name, errorMsg)
			alert := &domain.Alert{
				ID:             uuid.New(),
				OrganizationID: agent.OrganizationID,
				AlertType:      domain.AlertUnusualActivity,
				Severity:       domain.AlertSeverityWarning,
				Title:          "Agent Action Failed",
				Description:    alertDesc,
				ResourceType:   "agent",
				ResourceID:     agentID,
				IsAcknowledged: false,
				CreatedAt:      time.Now(),
			}
			if err := s.alertRepo.Create(alert); err != nil {
				fmt.Printf("Warning: Failed to create action failure alert: %v\n", err)
			}
		}
	}

	return nil
}

// GetAgentCredentials retrieves agent credentials for SDK generation
// ⚠️ INTERNAL USE ONLY - Never expose through public API
// This method decrypts the private key for embedding in SDKs
func (s *AgentService) GetAgentCredentials(ctx context.Context, agentID uuid.UUID) (publicKey, privateKey string, err error) {
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return "", "", fmt.Errorf("agent not found: %w", err)
	}

	if agent.PublicKey == nil || agent.EncryptedPrivateKey == nil {
		return "", "", fmt.Errorf("agent keys not generated")
	}

	// Decrypt private key, bound to the row just loaded
	privateKeyBase64, err := s.keyVault.DecryptPrivateKey(agent.ID, *agent.EncryptedPrivateKey)
	if err != nil {
		return "", "", fmt.Errorf("failed to decrypt private key: %w", err)
	}

	return *agent.PublicKey, privateKeyBase64, nil
}

// ========================================
// MCP Server Relationship Management
// ========================================

// AddMCPServersRequest represents request to add MCP servers to agent's talks_to list
type AddMCPServersRequest struct {
	MCPServerIDs   []string               `json:"mcpServerIds"`   // MCP server IDs or names
	DetectedMethod string                 `json:"detectedMethod"` // "manual", "auto_sdk", "auto_config", "cli"
	Confidence     float64                `json:"confidence"`     // Detection confidence (0-100)
	Metadata       map[string]interface{} `json:"metadata"`       // Additional context
}

// MCPServerDetail represents detailed MCP server information
type MCPServerDetail struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	URL            string    `json:"url"`
	Status         string    `json:"status"`
	TrustScore     float64   `json:"trustScore"`
	AddedAt        time.Time `json:"addedAt"`
	DetectedMethod string    `json:"detectedMethod"`
}

// AddMCPServers adds MCP servers to an agent's talks_to list
func (s *AgentService) AddMCPServers(
	ctx context.Context,
	agentID uuid.UUID,
	mcpServerIdentifiers []string,
) (*domain.Agent, []string, error) {
	// 1. Fetch agent
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return nil, nil, fmt.Errorf("agent not found: %w", err)
	}

	// 2. Sanitize input identifiers (handle malformed entries like "memory,aws-terraform")
	mcpServerIdentifiers = sanitizeTalksTo(mcpServerIdentifiers)

	if s.transitions != nil {
		return s.addMCPServersRecorded(ctx, agent, mcpServerIdentifiers)
	}

	// 3. Initialize talks_to if nil, and sanitize existing entries
	if agent.TalksTo == nil {
		agent.TalksTo = []string{}
	} else {
		// Sanitize any existing malformed entries
		agent.TalksTo = sanitizeTalksTo(agent.TalksTo)
	}

	// 4. Create a map to track existing entries (prevent duplicates). An entry
	// that names an MCP server of the organization, by ID or by name, is
	// tracked as that server, so one server added both ways is one entry.
	keyOf := s.talksToKeys(agent.OrganizationID)
	existingMap := make(map[string]bool)
	for _, existing := range agent.TalksTo {
		existingMap[keyOf(existing)] = true
	}

	// 5. Add new MCP servers (only unique ones)
	addedServers := []string{}
	for _, identifier := range mcpServerIdentifiers {
		key := keyOf(identifier)
		if !existingMap[key] {
			agent.TalksTo = append(agent.TalksTo, identifier)
			existingMap[key] = true
			addedServers = append(addedServers, identifier)
		}
	}

	// 6. Update agent in database
	if len(addedServers) > 0 {
		if err := s.agentRepo.Update(agent); err != nil {
			return nil, nil, fmt.Errorf("failed to update agent: %w", err)
		}

		// 6. Automatically recalculate trust score after MCP connections change
		s.recalculateAfterTalksToChange(agent)
	}

	return agent, addedServers, nil
}

// addMCPServersRecorded adds identifiers to agent's talks_to list in one
// talks_to_added transition, sanitizing the entries the row holds and
// comparing them by MCP server as AddMCPServers does. The actor is the one
// the context names, else the system. It returns the identifiers added.
func (s *AgentService) addMCPServersRecorded(ctx context.Context, agent *domain.Agent, identifiers []string) (*domain.Agent, []string, error) {
	keyOf := s.talksToKeys(agent.OrganizationID)
	before, after, err := recordTalksToChange(ctx, s.transitions, agent, transition.TriggerTalksToAdded, transition.System(),
		func(current []string) []string {
			list := sanitizeTalksTo(current)
			present := make(map[string]bool, len(list))
			for _, entry := range list {
				present[keyOf(entry)] = true
			}
			added := false
			for _, identifier := range identifiers {
				key := keyOf(identifier)
				if !present[key] {
					list = append(list, identifier)
					present[key] = true
					added = true
				}
			}
			if !added {
				return current
			}
			return list
		})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to update agent: %w", err)
	}
	agent.TalksTo = after
	addedServers := newEntries(sanitizeTalksTo(before), after)
	if len(addedServers) > 0 {
		s.recalculateAfterTalksToChange(agent)
	}
	return agent, addedServers, nil
}

// removeMCPServersRecorded removes identifiers from agent's talks_to list in
// one talks_to_removed transition. The actor is the one the context names,
// else the system. It returns the identifiers removed.
func (s *AgentService) removeMCPServersRecorded(ctx context.Context, agent *domain.Agent, identifiers []string) (*domain.Agent, []string, error) {
	remove := make(map[string]bool, len(identifiers))
	for _, identifier := range identifiers {
		remove[identifier] = true
	}
	before, after, err := recordTalksToChange(ctx, s.transitions, agent, transition.TriggerTalksToRemoved, transition.System(),
		func(current []string) []string {
			kept := []string{}
			for _, entry := range current {
				if !remove[entry] {
					kept = append(kept, entry)
				}
			}
			if len(kept) == len(current) {
				return current
			}
			return kept
		})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to update agent: %w", err)
	}
	agent.TalksTo = after
	removedServers := []string{}
	for _, entry := range before {
		if remove[entry] {
			removedServers = append(removedServers, entry)
		}
	}
	if len(removedServers) > 0 {
		s.recalculateAfterTalksToChange(agent)
	}
	return agent, removedServers, nil
}

// recalculateAfterTalksToChange recalculates agent's trust score after its
// talks_to list changed, as AddMCPServers and RemoveMCPServers do, and stores
// it (storeRecalculatedTrustScore).
func (s *AgentService) recalculateAfterTalksToChange(agent *domain.Agent) {
	trustScore, err := s.trustCalc.Calculate(agent)
	if err == nil {
		s.storeRecalculatedTrustScore(agent, trustScore)
	}
}

// newEntries returns the entries of after that are not in before, in the
// order of after, each once.
func newEntries(before, after []string) []string {
	seen := make(map[string]bool, len(before))
	for _, entry := range before {
		seen[entry] = true
	}
	out := []string{}
	for _, entry := range after {
		if !seen[entry] {
			out = append(out, entry)
			seen[entry] = true
		}
	}
	return out
}

// talksToKeys returns the key a talks_to entry is compared by in
// AddMCPServers. GET /agents/{id}/mcp-servers resolves an entry that parses as
// a UUID by ID and any other entry by name, and lists each server once; an
// entry resolved that way to a server of the organization is keyed by the
// server's ID. Any other entry, and every entry when the servers cannot be
// read, is keyed as given.
func (s *AgentService) talksToKeys(orgID uuid.UUID) func(string) string {
	serverIDs := make(map[uuid.UUID]bool)
	serverByName := make(map[string]uuid.UUID)
	if s.mcpServerRepo != nil {
		if servers, err := s.mcpServerRepo.GetByOrganization(orgID); err == nil {
			for _, server := range servers {
				if server == nil {
					continue
				}
				serverIDs[server.ID] = true
				if _, taken := serverByName[server.Name]; !taken {
					serverByName[server.Name] = server.ID
				}
			}
		}
	}

	return func(entry string) string {
		if id, err := uuid.Parse(entry); err == nil {
			if serverIDs[id] {
				return "server:" + id.String()
			}
		} else if id, ok := serverByName[entry]; ok {
			return "server:" + id.String()
		}
		return "entry:" + entry
	}
}

// RemoveMCPServers removes MCP servers from an agent's talks_to list
func (s *AgentService) RemoveMCPServers(
	ctx context.Context,
	agentID uuid.UUID,
	mcpServerIdentifiers []string,
) (*domain.Agent, []string, error) {
	// 1. Fetch agent
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return nil, nil, fmt.Errorf("agent not found: %w", err)
	}

	if s.transitions != nil {
		return s.removeMCPServersRecorded(ctx, agent, mcpServerIdentifiers)
	}

	// 2. Initialize talks_to if nil
	if agent.TalksTo == nil {
		agent.TalksTo = []string{}
		return agent, []string{}, nil
	}

	// 3. Create a map of servers to remove
	removeMap := make(map[string]bool)
	for _, identifier := range mcpServerIdentifiers {
		removeMap[identifier] = true
	}

	// 4. Filter out removed servers
	removedServers := []string{}
	newTalksTo := []string{}
	for _, existing := range agent.TalksTo {
		if removeMap[existing] {
			removedServers = append(removedServers, existing)
		} else {
			newTalksTo = append(newTalksTo, existing)
		}
	}

	// 5. Update agent with new talks_to list
	agent.TalksTo = newTalksTo
	if len(removedServers) > 0 {
		if err := s.agentRepo.Update(agent); err != nil {
			return nil, nil, fmt.Errorf("failed to update agent: %w", err)
		}

		// 6. Automatically recalculate trust score after MCP connections change
		s.recalculateAfterTalksToChange(agent)
	}

	return agent, removedServers, nil
}

// RemoveMCPServer removes a single MCP server from an agent's talks_to list
func (s *AgentService) RemoveMCPServer(
	ctx context.Context,
	agentID uuid.UUID,
	mcpServerIdentifier string,
) (*domain.Agent, error) {
	agent, _, err := s.RemoveMCPServers(ctx, agentID, []string{mcpServerIdentifier})
	return agent, err
}

// GetAgentMCPServers retrieves detailed information about MCP servers an agent talks to
// This returns the full MCP server details, not just the IDs/names in talks_to
func (s *AgentService) GetAgentMCPServers(
	ctx context.Context,
	agentID uuid.UUID,
	mcpRepo domain.MCPServerRepository,
) ([]*domain.MCPServer, error) {
	// 1. Fetch agent
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return nil, fmt.Errorf("agent not found: %w", err)
	}

	// 2. If no talks_to entries, return empty list
	if len(agent.TalksTo) == 0 {
		return []*domain.MCPServer{}, nil
	}

	// 3. Fetch all MCP servers for the organization
	allMCPServers, err := mcpRepo.GetByOrganization(agent.OrganizationID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch MCP servers: %w", err)
	}

	// 4. Create a map of talks_to identifiers for fast lookup
	talksToMap := make(map[string]bool)
	for _, identifier := range agent.TalksTo {
		talksToMap[identifier] = true
	}

	// 5. Filter MCP servers that match talks_to (by ID or name)
	matchingServers := []*domain.MCPServer{}
	for _, server := range allMCPServers {
		// Match by ID or name
		if talksToMap[server.ID.String()] || talksToMap[server.Name] {
			matchingServers = append(matchingServers, server)
		}
	}

	return matchingServers, nil
}

// ========================================
// Auto-Detection of MCP Servers
// ========================================

// DetectMCPServersRequest represents request to auto-detect MCP servers from config
type DetectMCPServersRequest struct {
	ConfigPath   string `json:"configPath"`   // Path to Claude Desktop config file
	AutoRegister bool   `json:"autoRegister"` // Whether to auto-register discovered MCPs
	DryRun       bool   `json:"dryRun"`       // Preview changes without applying
}

// DetectedMCPServer represents an MCP server detected from config
type DetectedMCPServer struct {
	Name       string                 `json:"name"`
	Command    string                 `json:"command"`
	Args       []string               `json:"args"`
	Env        map[string]string      `json:"env,omitempty"`
	Confidence float64                `json:"confidence"` // 0-100
	Source     string                 `json:"source"`     // "claude_desktop_config"
	Metadata   map[string]interface{} `json:"metadata,omitempty"`
}

// DetectMCPServersResult represents the result of auto-detection
type DetectMCPServersResult struct {
	DetectedServers   []DetectedMCPServer `json:"detectedServers"`
	RegisteredCount   int                 `json:"registeredCount"`
	MappedCount       int                 `json:"mappedCount"`
	TotalTalksTo      int                 `json:"totalTalksTo"`
	DryRun            bool                `json:"dryRun"`
	ErrorsEncountered []string            `json:"errorsEncountered,omitempty"`
}

// DetectMCPServersFromConfig auto-detects MCP servers from Claude Desktop config
func (s *AgentService) DetectMCPServersFromConfig(
	ctx context.Context,
	agentID uuid.UUID,
	req *DetectMCPServersRequest,
	mcpService *MCPService,
	orgID uuid.UUID,
	userID uuid.UUID,
) (*DetectMCPServersResult, error) {
	// 1. Validate request
	if req.ConfigPath == "" {
		return nil, fmt.Errorf("config_path is required")
	}

	// 2. Parse Claude Desktop config file
	detectedServers, err := s.parseClaudeDesktopConfig(req.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	// 3. If dry run, return immediately with detected servers
	if req.DryRun {
		return &DetectMCPServersResult{
			DetectedServers: detectedServers,
			DryRun:          true,
		}, nil
	}

	// 4. Auto-register new MCP servers if requested
	registeredCount := 0
	mcpServerIdentifiers := []string{}
	errorsEncountered := []string{}

	if req.AutoRegister {
		for _, detected := range detectedServers {
			// Try to register the MCP server
			// Note: CreateMCPServerRequest expects URL, but Claude config uses command/args
			// We'll use the name as a placeholder URL for now
			registerReq := &CreateMCPServerRequest{
				Name:        detected.Name,
				Description: fmt.Sprintf("Auto-detected from Claude Desktop config. Command: %s", detected.Command),
				URL:         fmt.Sprintf("mcp://%s", detected.Name), // Placeholder URL for local MCP servers
			}

			// Note: agentID, sdkTokenID, and apiKeyID are nil for auto-detected MCP servers during agent registration.
			// No agent proved its identity here, so the server is stored pending.
			_, err := mcpService.CreateMCPServer(ctx, registerReq, orgID, userID, nil, false, nil, nil)
			if err != nil {
				// If already exists, that's fine - we'll use existing
				errorsEncountered = append(errorsEncountered,
					fmt.Sprintf("MCP '%s': %v", detected.Name, err))
			} else {
				registeredCount++
			}

			mcpServerIdentifiers = append(mcpServerIdentifiers, detected.Name)
		}
	} else {
		// Just extract names for mapping
		for _, detected := range detectedServers {
			mcpServerIdentifiers = append(mcpServerIdentifiers, detected.Name)
		}
	}

	// 5. Add detected MCP servers to agent's talks_to list, naming the user
	// who asked as the actor when the context names none.
	if _, ok := transition.ActorFrom(ctx); !ok {
		ctx = transition.WithActor(ctx, requesterActor(userID))
	}
	agent, addedServers, err := s.AddMCPServers(ctx, agentID, mcpServerIdentifiers)
	if err != nil {
		return nil, fmt.Errorf("failed to map MCP servers to agent: %w", err)
	}

	// 6. Return results
	return &DetectMCPServersResult{
		DetectedServers:   detectedServers,
		RegisteredCount:   registeredCount,
		MappedCount:       len(addedServers),
		TotalTalksTo:      len(agent.TalksTo),
		DryRun:            false,
		ErrorsEncountered: errorsEncountered,
	}, nil
}

// knownClaudeDesktopConfigPaths returns the standard per-OS locations of the
// Claude Desktop config file, all under the current user's home directory.
func knownClaudeDesktopConfigPaths() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get user home directory: %w", err)
	}
	return []string{
		// macOS
		filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"),
		// Linux
		filepath.Join(home, ".config", "Claude", "claude_desktop_config.json"),
		// Windows
		filepath.Join(home, "AppData", "Roaming", "Claude", "claude_desktop_config.json"),
	}, nil
}

// validateClaudeDesktopConfigPath resolves a user-supplied config path and
// allowlists it against the standard Claude Desktop config locations. The
// detect-MCP endpoint is authenticated but member-level, and without this an
// authenticated caller could point os.ReadFile at any file on the server
// (arbitrary file read / LFI, e.g. /etc/passwd or /proc/self/environ). The
// feature only ever needs to read the Claude Desktop config in its standard
// location, so we accept nothing else. A leading "~" is expanded; the cleaned
// path must exactly match a known location (which also rejects ".." traversal).
func validateClaudeDesktopConfigPath(configPath string) (string, error) {
	if configPath == "" {
		return "", fmt.Errorf("config path is required")
	}
	if configPath == "~" || strings.HasPrefix(configPath, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("failed to get user home directory: %w", err)
		}
		configPath = home + strings.TrimPrefix(configPath, "~")
	}
	cleaned := filepath.Clean(configPath)
	allowed, err := knownClaudeDesktopConfigPaths()
	if err != nil {
		return "", err
	}
	for _, p := range allowed {
		if cleaned == p {
			return cleaned, nil
		}
	}
	return "", fmt.Errorf("config path is not a recognized Claude Desktop config location")
}

// parseClaudeDesktopConfig parses Claude Desktop config JSON file
func (s *AgentService) parseClaudeDesktopConfig(configPath string) ([]DetectedMCPServer, error) {
	validatedPath, err := validateClaudeDesktopConfigPath(configPath)
	if err != nil {
		return nil, err
	}

	// Read config file. validatedPath is allowlisted to the standard Claude
	// Desktop config location above, so this is not attacker-controlled.
	data, err := os.ReadFile(validatedPath) //nolint:gosec // G304: validatedPath is allowlisted to the standard Claude Desktop config location by validateClaudeDesktopConfigPath
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	// Parse JSON
	var config struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}

	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config JSON: %w", err)
	}

	// Convert to DetectedMCPServer structs
	detectedServers := []DetectedMCPServer{}
	for name, serverConfig := range config.MCPServers {
		detected := DetectedMCPServer{
			Name:       name,
			Command:    serverConfig.Command,
			Args:       serverConfig.Args,
			Env:        serverConfig.Env,
			Confidence: 100.0, // High confidence for config file detection
			Source:     "claude_desktop_config",
			Metadata: map[string]interface{}{
				"config_path": configPath,
			},
		}
		detectedServers = append(detectedServers, detected)
	}

	return detectedServers, nil
}

// GetAgentByName retrieves an agent by name within an organization
func (s *AgentService) GetAgentByName(ctx context.Context, orgID uuid.UUID, name string) (*domain.Agent, error) {
	return s.agentRepo.GetByName(orgID, name)
}

// SuspendAgent moves a pending or verified agent to suspended. A suspended agent is left as
// it is; any other status, revoked included, is refused with a
// *domain.AgentStatusTransitionError and nothing is written.
func (s *AgentService) SuspendAgent(ctx context.Context, id uuid.UUID) error {
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	to, write, err := domain.AgentStatusTransition(domain.AgentStatusActSuspend, agent.Status)
	if err != nil || !write {
		return err
	}
	from := agent.Status
	agent.Status = to

	if err := s.changeAgentStatus(ctx, agent, from, transition.TriggerAgentSuspended); err != nil {
		return fmt.Errorf("failed to suspend agent: %w", err)
	}

	// Recalculate trust score (suspension affects trust)
	trustScore, err := s.trustCalc.Calculate(agent)
	if err == nil {
		s.storeRecalculatedTrustScore(agent, trustScore)
	}

	s.sendAgentEvent(agent, domain.WebhookEventAgentSuspended)
	return nil
}

// ReactivateAgent moves a suspended agent to verified. A verified agent is left as it is;
// any other status is refused with a *domain.AgentStatusTransitionError and nothing is
// written. A revoked agent is refused because reactivation keeps the agent's keys, so the
// key it held when it was revoked would authenticate again.
func (s *AgentService) ReactivateAgent(ctx context.Context, id uuid.UUID) error {
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	to, write, err := domain.AgentStatusTransition(domain.AgentStatusActReactivate, agent.Status)
	if err != nil || !write {
		return err
	}

	now := time.Now()
	from := agent.Status
	agent.Status = to
	agent.VerifiedAt = &now

	if err := s.changeAgentStatus(ctx, agent, from, transition.TriggerAgentReactivated); err != nil {
		return fmt.Errorf("failed to reactivate agent: %w", err)
	}

	// Recalculate trust score (reactivation affects trust)
	trustScore, err := s.trustCalc.Calculate(agent)
	if err == nil {
		s.storeRecalculatedTrustScore(agent, trustScore)
	}

	return nil
}

// RevokeAgent revokes an agent. No lifecycle act returns a revoked agent to verified or
// suspended (domain.AgentStatusTransition). Once the revocation is stored, the Registry
// is asked to revoke the credentials it issued for the agent; RevokeAgent does not wait
// for its answer (requestRegistryATCRevocation).
func (s *AgentService) RevokeAgent(ctx context.Context, id uuid.UUID) error {
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	if agent.Status == domain.AgentStatusRevoked {
		return fmt.Errorf("agent is already revoked")
	}

	// Set status to revoked
	from := agent.Status
	agent.Status = domain.AgentStatusRevoked

	if err := s.changeAgentStatus(ctx, agent, from, transition.TriggerAgentRevoked); err != nil {
		return fmt.Errorf("failed to revoke agent: %w", err)
	}

	// The Registry signs the agent's Agent Trust Credentials (ATCIssuanceService),
	// so the revocation is sent to it as well, to be listed there as it is here.
	s.requestRegistryATCRevocation(ctx, agent.ID)

	// The agent's attestations of tool servers no longer stand either.
	s.invalidateAttestationsOfRevokedAgent(ctx, agent.ID)

	// Recalculate trust score (revocation drops trust to 0)
	trustScore, err := s.trustCalc.Calculate(agent)
	if err == nil {
		s.storeRecalculatedTrustScore(agent, trustScore)
	}

	return nil
}

// changeAgentStatus stores agent.Status (and agent.VerifiedAt, for a
// reactivation or a verification). With a transition recorder it writes only
// those columns, together with the transition's record, and only if the agent
// is still in status from, the one it was read in, so a revocation that came
// meanwhile is not overwritten; without one it saves the whole row as before.
func (s *AgentService) changeAgentStatus(ctx context.Context, agent *domain.Agent, from domain.AgentStatus, trigger transition.Trigger) error {
	if s.transitions == nil {
		return s.agentRepo.Update(agent)
	}
	var verifiedAt *time.Time
	if trigger == transition.TriggerAgentReactivated || trigger == transition.TriggerAgentVerified {
		verifiedAt = agent.VerifiedAt
	}
	return recordAgentChange(ctx, s.transitions, agent, trigger, transition.System(),
		func(ctx context.Context, tx *sql.Tx) error {
			return repository.SetAgentStatusTx(ctx, tx, agent.ID, from, agent.Status, verifiedAt)
		})
}

// RotateCredentials rotates an agent's cryptographic credentials by generating new Ed25519 keypair
func (s *AgentService) RotateCredentials(ctx context.Context, id uuid.UUID) (publicKey, privateKey string, err error) {
	// 1. Fetch agent
	agent, err := s.agentRepo.GetByID(id)
	if err != nil {
		return "", "", fmt.Errorf("agent not found: %w", err)
	}

	// 2. Generate new Ed25519 key pair
	keyPair, err := crypto.GenerateEd25519KeyPair()
	if err != nil {
		return "", "", fmt.Errorf("failed to generate new cryptographic keys: %w", err)
	}

	// 3. Encode keys to base64
	encodedKeys := crypto.EncodeKeyPair(keyPair)

	// 4. Encrypt new private key before storing
	encryptedPrivateKey, err := s.keyVault.EncryptPrivateKey(agent.ID, encodedKeys.PrivateKeyBase64)
	if err != nil {
		return "", "", fmt.Errorf("failed to encrypt private key: %w", err)
	}

	// 5. Keep the previous public key for display and the transition record. No verifier
	// accepts it: a request signed with the old key is refused once the new one is stored.
	if agent.PublicKey != nil {
		agent.PreviousPublicKey = agent.PublicKey
	}

	// 6. Update agent with new keys
	agent.PublicKey = &encodedKeys.PublicKeyBase64
	agent.EncryptedPrivateKey = &encryptedPrivateKey
	agent.KeyAlgorithm = encodedKeys.Algorithm
	now := time.Now()
	agent.KeyCreatedAt = &now

	// Set key expiration to 1 year from now (standard practice)
	keyExpiry := time.Now().AddDate(1, 0, 0)
	agent.KeyExpiresAt = &keyExpiry

	// Increment rotation count
	agent.RotationCount++

	// 7. Update agent in database
	if s.transitions != nil {
		err = recordAgentChange(ctx, s.transitions, agent, transition.TriggerKeyRotated, transition.System(),
			func(ctx context.Context, tx *sql.Tx) error {
				return repository.RotateAgentKeyTx(ctx, tx, agent)
			})
	} else {
		err = s.agentRepo.Update(agent)
	}
	if err != nil {
		return "", "", fmt.Errorf("failed to update agent credentials: %w", err)
	}

	// 8. Return new credentials (for immediate use by caller)
	return encodedKeys.PublicKeyBase64, encodedKeys.PrivateKeyBase64, nil
}

// UpdateAgentPublicKey allows SDK to register/update its own public key
// This is used during SDK initialization when the SDK generates its own keypair
// SECURITY: If agent already has a key, the caller must authenticate via JWT (not Ed25519)
// to prevent an attacker with a stolen key from replacing it with their own.
func (s *AgentService) UpdateAgentPublicKey(ctx context.Context, agentID uuid.UUID, publicKey string, authMethod string) error {
	// 1. Fetch agent
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	// 2. Validate public key format (should be base64-encoded 32-byte Ed25519 public key)
	if publicKey == "" {
		return fmt.Errorf("public_key is required")
	}
	if _, err := ed25519key.Decode(publicKey, true); err != nil {
		return ErrPublicKeyNotAccepted
	}

	// 3. SECURITY: If agent already has a registered key, require JWT auth (not Ed25519)
	// This prevents an attacker who compromised the old key from replacing it.
	if agent.PublicKey != nil && *agent.PublicKey != "" {
		if authMethod == "ed25519" || authMethod == "mldsa" || authMethod == "hybrid" {
			return fmt.Errorf("key replacement requires JWT authentication, not cryptographic agent auth")
		}
	}

	// 4. Keep the previous public key for display and the transition record; no verifier
	// accepts it
	if agent.PublicKey != nil {
		agent.PreviousPublicKey = agent.PublicKey
	}

	// 4. Update agent with new public key
	agent.PublicKey = &publicKey
	agent.KeyAlgorithm = "Ed25519"
	now := time.Now()
	agent.KeyCreatedAt = &now

	// Set key expiration to 1 year from now
	keyExpiry := time.Now().AddDate(1, 0, 0)
	agent.KeyExpiresAt = &keyExpiry

	// Increment rotation count
	agent.RotationCount++

	// 5. Update agent in database
	if s.transitions != nil {
		err = recordAgentChange(ctx, s.transitions, agent, transition.TriggerKeyUpdated, transition.System(),
			func(ctx context.Context, tx *sql.Tx) error {
				return repository.SetAgentPublicKeyTx(ctx, tx, agent)
			})
	} else {
		err = s.agentRepo.Update(agent)
	}
	if err != nil {
		return fmt.Errorf("failed to update agent public key: %w", err)
	}

	return nil
}

// UpdateLastActive updates the last_active timestamp for an agent
func (s *AgentService) UpdateLastActive(ctx context.Context, agentID uuid.UUID) error {
	return s.agentRepo.UpdateLastActive(ctx, agentID)
}

// UpdateAgentPQCKey updates an agent's PQC key information
func (s *AgentService) UpdateAgentPQCKey(ctx context.Context, agentID uuid.UUID, pqcPublicKey string, algorithm string, hybridMode bool) error {
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	now := time.Now()
	agent.PQCPublicKey = &pqcPublicKey
	agent.PQCKeyAlgorithm = &algorithm
	agent.PQCKeyCreatedAt = &now
	agent.HybridModeEnabled = hybridMode
	agent.UpdatedAt = now

	if s.transitions != nil {
		err = recordAgentChange(ctx, s.transitions, agent, transition.TriggerKeyUpdated, transition.System(),
			func(ctx context.Context, tx *sql.Tx) error {
				return repository.SetAgentPQCKeyTx(ctx, tx, agent.ID, pqcPublicKey, algorithm, now, hybridMode)
			})
	} else {
		err = s.agentRepo.Update(agent)
	}
	if err != nil {
		return fmt.Errorf("failed to update agent PQC key: %w", err)
	}

	return nil
}

// RotateAgentPQCKey rotates an agent's PQC key. The previous key is kept for display and
// the transition record; no verifier accepts it.
func (s *AgentService) RotateAgentPQCKey(ctx context.Context, agentID uuid.UUID, newPQCPublicKey string, algorithm string) error {
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	now := time.Now()
	// Keep the previous key for display and the transition record; no verifier accepts it
	agent.PreviousPQCPublicKey = agent.PQCPublicKey
	agent.PQCPublicKey = &newPQCPublicKey
	agent.PQCKeyAlgorithm = &algorithm
	agent.PQCKeyCreatedAt = &now
	agent.UpdatedAt = now

	// Bump the rotation counter (#129) — matches RotateCredentials and
	// UpdateAgentPublicKey, which both already increment. Without this, the
	// dashboard's rotationCount field stays at 0 for any agent that has only
	// rotated its PQC key, hiding rotation activity from operators.
	agent.RotationCount++

	if s.transitions != nil {
		err = recordAgentChange(ctx, s.transitions, agent, transition.TriggerKeyRotated, transition.System(),
			func(ctx context.Context, tx *sql.Tx) error {
				return repository.RotateAgentPQCKeyTx(ctx, tx, agent.ID, newPQCPublicKey, algorithm, now)
			})
	} else {
		err = s.agentRepo.Update(agent)
	}
	if err != nil {
		return fmt.Errorf("failed to rotate agent PQC key: %w", err)
	}

	return nil
}

// SetAgentHybridMode enables or disables hybrid authentication mode for an agent
func (s *AgentService) SetAgentHybridMode(ctx context.Context, agentID uuid.UUID, enabled bool) error {
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	agent.HybridModeEnabled = enabled
	agent.UpdatedAt = time.Now()

	if err := s.agentRepo.Update(agent); err != nil {
		return fmt.Errorf("failed to update agent hybrid mode: %w", err)
	}

	return nil
}

// calculateViolationSeverity determines the severity level for a capability violation
func (s *AgentService) calculateViolationSeverity(agent *domain.Agent, isBlocked bool) string {
	// Base severity on trust score and whether action was blocked
	// Trust score is stored as 0-1 in database (e.g., 0.30 = 30%)
	if agent.TrustScore < 0.30 || agent.IsCompromised {
		return "critical"
	}

	if isBlocked {
		// Blocked violations are more severe
		if agent.TrustScore < 0.50 {
			return "high"
		}
		return "medium"
	}

	// Alert-only violations (not blocked) are lower severity
	if agent.TrustScore < 0.50 {
		return "medium"
	}
	return "low"
}

// calculateTrustScoreImpact calculates the trust score penalty for a violation
func (s *AgentService) calculateTrustScoreImpact(isBlocked bool) int {
	if isBlocked {
		// Blocked violations have higher impact
		return -10
	}
	// Alert-only violations have lower impact
	return -5
}

// createPolicyAlert creates a security alert for policy violations
func (s *AgentService) createPolicyAlert(
	agent *domain.Agent,
	alertType string,
	policyName string,
	isBlocked bool,
	description string,
	severity domain.AlertSeverity,
	auditID uuid.UUID,
) {
	alertTitle := fmt.Sprintf("%s: %s", alertType, agent.DisplayName)
	enforcement := map[bool]string{true: "BLOCKED", false: "ALLOWED (monitored)"}[isBlocked]
	alertDescription := fmt.Sprintf(
		"Agent '%s' triggered security policy '%s'. %s. Enforcement: %s.",
		agent.DisplayName, policyName, description, enforcement,
	)

	alert := &domain.Alert{
		ID:             uuid.New(),
		OrganizationID: agent.OrganizationID,
		AlertType:      domain.AlertSecurityBreach,
		Severity:       severity,
		Title:          alertTitle,
		Description:    alertDescription,
		ResourceType:   "agent",
		ResourceID:     agent.ID,
		AuditID:        &auditID, // Link to triggering audit log
		AgentName:      agent.DisplayName,
		Metadata: map[string]interface{}{
			"policyName":  policyName,
			"policyType":  alertType,
			"enforcement": enforcement,
			"isBlocked":   isBlocked,
			"trustScore":  agent.TrustScore,
		},
		IsAcknowledged: false,
		CreatedAt:      time.Now(),
	}

	if err := s.alertRepo.Create(alert); err != nil {
		fmt.Printf("Warning: failed to create security alert: %v\n", err)
	} else {
		fmt.Printf("SECURITY ALERT: %s for agent %s (policy: %s, action: %s)\n",
			alertType, agent.Name, policyName, map[bool]string{true: "BLOCKED", false: "MONITORED"}[isBlocked])
	}
}

// CreateCapabilityViolation creates a capability violation record for dashboard tracking
func (s *AgentService) CreateCapabilityViolation(
	ctx context.Context,
	agentID uuid.UUID,
	actionType string,
	resource string,
	severity string,
	metadata map[string]interface{},
) error {
	// Verify agent exists
	_, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("failed to get agent: %w", err)
	}

	// Get agent's current capabilities for tracking
	capabilities, err := s.capabilityRepo.GetActiveCapabilitiesByAgentID(agentID)
	if err != nil {
		return fmt.Errorf("failed to get capabilities: %w", err)
	}

	capabilityTypes := []string{}
	for _, cap := range capabilities {
		capabilityTypes = append(capabilityTypes, cap.CapabilityType)
	}

	// Map alert severity to violation severity (frontend expects: low, medium, high, critical)
	violationSeverity := "low" // Default
	trustImpact := -5          // Default for low severity

	switch severity {
	case "critical":
		violationSeverity = "critical"
		trustImpact = -15
	case "high":
		violationSeverity = "high"
		trustImpact = -10
	case "warning":
		violationSeverity = "medium"
		trustImpact = -7
	case "info":
		violationSeverity = "low"
		trustImpact = -5
	default:
		// If severity doesn't match known values, treat as low
		violationSeverity = "low"
		trustImpact = -5
	}

	// Create violation record
	violation := &domain.CapabilityViolation{
		AgentID:             agentID,
		AttemptedCapability: actionType,
		RegisteredCapabilities: map[string]interface{}{
			"allowed_capabilities": capabilityTypes,
			"attempted_action":     actionType,
			"resource":             resource,
		},
		Severity:         violationSeverity, // Use mapped severity
		TrustScoreImpact: trustImpact,
		IsBlocked:        false, // SDK violations are logged but allowed
		SourceIP:         nil,
		RequestMetadata:  metadata,
	}

	if err := s.capabilityRepo.CreateViolation(violation); err != nil {
		return fmt.Errorf("failed to create violation: %w", err)
	}

	// NOTE: We intentionally do NOT recalculate trust score here.
	// The violation already has a trust_score_impact that is applied directly.
	// Recalculating would cause double-counting since the 8-factor algorithm
	// also considers security alerts (which includes this violation).
	// Trust score recalculation should only happen on positive events or scheduled intervals.

	return nil
}

// EnforceKeyExpiry suspends every agent whose key has expired and whose rotation grace
// window, if any, has closed, and returns how many it suspended. Agents already suspended
// or revoked are not counted.
//
// The work is one narrow UPDATE in the repository (SuspendAgentsWithExpiredKeys). The
// earlier loop read agents with List, which does not select the key-expiry columns, and
// suspended through Update, which writes every column from a partially read struct; fixing
// only the read would have made the loop reachable and cleared the key material of every
// agent it suspended (#359).
//
// It has no caller yet. Where it runs (a scheduled sweep, or a check at authentication) is
// a separate decision. The agent auth middlewares already deny the `suspended` status.
//
// With a transition recorder, each agent is suspended in a transaction of its own with a
// key_expired_suspension record. A run takes one trace per organization (trace.Run): the
// records it writes into one organization's chain share that trace id, and no trace id is
// in two organizations' chains.
func (s *AgentService) EnforceKeyExpiry(ctx context.Context) (int, error) {
	if s.transitions != nil {
		return s.enforceKeyExpiryRecorded(ctx, time.Now())
	}
	ids, err := s.agentRepo.SuspendAgentsWithExpiredKeys(time.Now())
	if err != nil {
		return 0, fmt.Errorf("failed to suspend agents with expired keys: %w", err)
	}
	return len(ids), nil
}

// expiredKeyAgents is the part of the agent repository the recorded key-expiry sweep reads
// its candidates from.
type expiredKeyAgents interface {
	AgentsWithExpiredKeys(ctx context.Context, now time.Time) ([]repository.AgentRef, error)
}

// errKeyNoLongerExpired ends the transaction of an agent that no longer qualifies for the
// sweep when its row is locked.
var errKeyNoLongerExpired = errors.New("the agent's key is no longer expired")

func (s *AgentService) enforceKeyExpiryRecorded(ctx context.Context, now time.Time) (int, error) {
	lister, ok := s.agentRepo.(expiredKeyAgents)
	if !ok {
		return 0, errors.New("failed to suspend agents with expired keys: the agent repository cannot list them")
	}
	refs, err := lister.AgentsWithExpiredKeys(ctx, now)
	if err != nil {
		return 0, fmt.Errorf("failed to suspend agents with expired keys: %w", err)
	}
	return sweepExpiredKeys(ctx, refs, trace.NewRun(), func(ctx context.Context, ref repository.AgentRef, traceID string) error {
		_, err := s.transitions.Record(ctx, transition.Change{
			OrganizationID: ref.OrganizationID,
			AgentID:        ref.ID,
			Trigger:        transition.TriggerKeyExpiredSuspension,
			Actor:          transition.System(),
			TraceID:        traceID,
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				done, err := repository.SuspendAgentWithExpiredKeyTx(ctx, tx, ref.ID, now)
				if err == nil && !done {
					err = errKeyNoLongerExpired
				}
				return err
			},
		})
		return err
	})
}

// traceRun gives each organization of a job run its trace. *trace.Run is one.
type traceRun interface {
	For(ctx context.Context, organizationID string) (context.Context, error)
}

// sweepExpiredKeys suspends each agent of refs through suspend, with the trace run gives
// the agent's organization, and returns how many it suspended. An agent whose trace
// cannot be minted fails as an agent whose suspension fails does: its error joins the
// others and the sweep goes on to the next agent.
func sweepExpiredKeys(ctx context.Context, refs []repository.AgentRef, run traceRun,
	suspend func(ctx context.Context, ref repository.AgentRef, traceID string) error) (int, error) {
	suspended := 0
	errs := make([]error, 0)
	for _, ref := range refs {
		runCtx, err := run.For(ctx, ref.OrganizationID.String())
		if err == nil {
			tc, _ := trace.From(runCtx)
			err = suspend(runCtx, ref, tc.TraceID)
		}
		switch {
		case err == nil:
			suspended++
		case !errors.Is(err, errKeyNoLongerExpired):
			errs = append(errs, fmt.Errorf("agent %s: %w", ref.ID, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return suspended, fmt.Errorf("failed to suspend agents with expired keys: %w", err)
	}
	return suspended, nil
}

// RecordHeartbeat stores a heartbeat time for an agent and returns the agent as it
// stands after that write.
//
// The write is UpdateHeartbeat, which sets last_heartbeat and nothing else. It is not a
// read followed by Update: Update's statement has no last_heartbeat column, so no
// heartbeat time was stored, and it rewrote status and key material from the earlier
// read, so a suspension or key rotation committed in between was undone.
func (s *AgentService) RecordHeartbeat(ctx context.Context, agentID uuid.UUID) (*domain.Agent, error) {
	heartbeatAt, err := s.agentRepo.UpdateHeartbeat(ctx, agentID)
	if err != nil {
		return nil, fmt.Errorf("failed to record heartbeat: %w", err)
	}

	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return nil, fmt.Errorf("agent not found: %w", err)
	}
	// GetByID does not select last_heartbeat; report the time this call stored.
	agent.LastHeartbeat = &heartbeatAt

	return agent, nil
}

// GetAgentsByIDs returns the agents among ids that belong to callerOrgID.
//
// SECURITY: callerOrgID is threaded through to the repository, where the predicate runs in
// SQL. It is a required parameter rather than an optional filter so a caller cannot omit it.
func (s *AgentService) GetAgentsByIDs(ctx context.Context, callerOrgID uuid.UUID, ids []uuid.UUID) ([]*domain.Agent, error) {
	return s.agentRepo.GetByIDs(ctx, callerOrgID, ids)
}
