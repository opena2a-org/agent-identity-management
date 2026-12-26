package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	infracrypto "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// ErrAttestationNotFound is returned by RevokeAttestation when the
// attestation does not exist OR exists in another organization. The two
// cases are deliberately collapsed to preserve existence-secrecy across
// tenant boundaries; see tenant_scope.go:41-46 in handlers.
var ErrAttestationNotFound = errors.New("attestation not found")

// ErrAttestationFailed is returned by VerifyAndRecordAttestation when
// the attestation cannot proceed because of an existence-or-ownership
// problem: the MCP server does not exist, the agent does not exist, the
// agent belongs to a different organization than the MCP server, the
// agent is unverified, or its trust score is too low. The cases are
// deliberately collapsed to a single sentinel so the HTTP layer cannot
// echo distinguishable error strings back to the caller — that would
// leak victim-org state (agent status enum, trust score, agent existence)
// to a same-token-different-body attacker.
var ErrAttestationFailed = errors.New("attestation failed")

// ErrAttestationInvalid is returned by VerifyAndRecordAttestation when
// the attestation payload itself is malformed or fails cryptographic
// validation: malformed agent_id, missing public key, signature
// verification failure, challenge replay, a timestamp older than
// MaxAttestationAge or further ahead of the server's clock than
// AttestationClockAllowance. Separate
// from ErrAttestationFailed because the HTTP layer maps both to a
// single 403 response — keeping them as distinct sentinels lets server
// logs differentiate the two without exposing the difference to the
// client.
var ErrAttestationInvalid = errors.New("attestation invalid")

// Multi-Agent Consensus Configuration
// These thresholds determine when an MCP server is considered "verified" by the community
const (
	// DefaultMinAgentsForConsensus is the minimum number of unique agents required
	// to verify an MCP server. Can be overridden via MCP_MIN_AGENTS_FOR_CONSENSUS env var.
	DefaultMinAgentsForConsensus = 3

	// DefaultMinOwnersForConsensus is the minimum number of unique agent owners required.
	// This ensures attestations come from truly independent sources.
	// Can be overridden via MCP_MIN_OWNERS_FOR_CONSENSUS env var.
	DefaultMinOwnersForConsensus = 2

	// MinConfidenceScoreForVerification is the minimum confidence score required
	// for automatic verification via consensus.
	MinConfidenceScoreForVerification = 60.0

	// MinAgentTrustScoreForAttestation is the minimum trust score required for an agent
	// to create attestations. Agents below this threshold are blocked.
	// Can be overridden via MCP_MIN_AGENT_TRUST_FOR_ATTESTATION env var.
	DefaultMinAgentTrustForAttestation = 0.30 // 30%

	// WarnAgentTrustScoreThreshold is the trust score below which we create a warning alert
	// but still allow the attestation. Between this and min threshold.
	// Can be overridden via MCP_WARN_AGENT_TRUST_THRESHOLD env var.
	DefaultWarnAgentTrustThreshold = 0.50 // 50%
)

// The time an agent's attestation states must be the server's current time,
// within these two bounds. Both are checked before the attestation's challenge
// is marked used and before anything is stored.
const (
	// MaxAttestationAge is how far behind the server's clock the timestamp of
	// an attestation may be.
	MaxAttestationAge = 5 * time.Minute

	// AttestationClockAllowance is how far ahead of the server's clock the
	// timestamp may be. It covers the difference between the agent's clock
	// and the server's, nothing more: a timestamp further ahead is refused,
	// as one older than MaxAttestationAge is.
	AttestationClockAllowance = time.Minute
)

// manualAttestationSignature is what a manual attestation stores in place of
// a signature. Nothing was signed; the text marks the row as a user's manual
// attestation wherever the attestations are read.
const manualAttestationSignature = "manual-attestation"

// getMinAgentsForConsensus returns the configured minimum agents for consensus
func getMinAgentsForConsensus() int {
	if val := os.Getenv("MCP_MIN_AGENTS_FOR_CONSENSUS"); val != "" {
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			return n
		}
	}
	return DefaultMinAgentsForConsensus
}

// getMinOwnersForConsensus returns the configured minimum owners for consensus
func getMinOwnersForConsensus() int {
	if val := os.Getenv("MCP_MIN_OWNERS_FOR_CONSENSUS"); val != "" {
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			return n
		}
	}
	return DefaultMinOwnersForConsensus
}

// getMinAgentTrustForAttestation returns the minimum trust score required for attestation
func getMinAgentTrustForAttestation() float64 {
	if val := os.Getenv("MCP_MIN_AGENT_TRUST_FOR_ATTESTATION"); val != "" {
		if n, err := strconv.ParseFloat(val, 64); err == nil && n >= 0 && n <= 1 {
			return n
		}
	}
	return DefaultMinAgentTrustForAttestation
}

// getWarnAgentTrustThreshold returns the trust score threshold for warnings
func getWarnAgentTrustThreshold() float64 {
	if val := os.Getenv("MCP_WARN_AGENT_TRUST_THRESHOLD"); val != "" {
		if n, err := strconv.ParseFloat(val, 64); err == nil && n >= 0 && n <= 1 {
			return n
		}
	}
	return DefaultWarnAgentTrustThreshold
}

// MCPAttestationService handles Agent Attestation operations
type MCPAttestationService struct {
	attestationRepo  *repository.MCPAttestationRepository
	agentRepo        *repository.AgentRepository
	mcpRepo          *repository.MCPServerRepository
	userRepo         *repository.UserRepository
	connectionRepo   *repository.AgentMCPConnectionRepository
	capabilityRepo   *repository.MCPServerCapabilityRepository
	alertRepo        *repository.AlertRepository
	cryptoService    *infracrypto.ED25519Service
	manifestService  *MCPManifestService
}

// SetManifestService wires the manifest/drift service in after construction. It is optional: when
// unset, attestations are recorded exactly as before with no manifest side effects. Kept as a setter
// (rather than a constructor parameter) so the two existing constructors and their callers/tests are
// unaffected and the consensus-gated drift hook stays a best-effort side effect.
func (s *MCPAttestationService) SetManifestService(m *MCPManifestService) {
	s.manifestService = m
}

func NewMCPAttestationService(
	attestationRepo *repository.MCPAttestationRepository,
	agentRepo *repository.AgentRepository,
	mcpRepo *repository.MCPServerRepository,
	userRepo *repository.UserRepository,
	connectionRepo *repository.AgentMCPConnectionRepository,
	capabilityRepo *repository.MCPServerCapabilityRepository,
) *MCPAttestationService {
	return &MCPAttestationService{
		attestationRepo:  attestationRepo,
		agentRepo:        agentRepo,
		mcpRepo:          mcpRepo,
		userRepo:         userRepo,
		connectionRepo:   connectionRepo,
		capabilityRepo:   capabilityRepo,
		cryptoService:    infracrypto.NewED25519Service(),
	}
}

// NewMCPAttestationServiceWithAlerts creates a new attestation service with alert support
func NewMCPAttestationServiceWithAlerts(
	attestationRepo *repository.MCPAttestationRepository,
	agentRepo *repository.AgentRepository,
	mcpRepo *repository.MCPServerRepository,
	userRepo *repository.UserRepository,
	connectionRepo *repository.AgentMCPConnectionRepository,
	capabilityRepo *repository.MCPServerCapabilityRepository,
	alertRepo *repository.AlertRepository,
) *MCPAttestationService {
	return &MCPAttestationService{
		attestationRepo:  attestationRepo,
		agentRepo:        agentRepo,
		mcpRepo:          mcpRepo,
		userRepo:         userRepo,
		connectionRepo:   connectionRepo,
		capabilityRepo:   capabilityRepo,
		alertRepo:        alertRepo,
		cryptoService:    infracrypto.NewED25519Service(),
	}
}

// AttestMCPRequest represents the request to attest an MCP server
type AttestMCPRequest struct {
	Attestation domain.AttestationPayload `json:"attestation"`
	Signature   string                     `json:"signature"`
}

// AttestMCPResponse represents the response after attestation
type AttestMCPResponse struct {
	Success            bool    `json:"success"`
	AttestationID      string  `json:"attestationId"`
	MCPConfidenceScore float64 `json:"mcpConfidenceScore"`
	AttestationCount   int     `json:"attestationCount"`
	Message            string  `json:"message"`
}

// ChallengeResponse represents a server-generated challenge for proof of key possession
type ChallengeResponse struct {
	Challenge   string    `json:"challenge"`    // Base64-encoded random nonce
	ExpiresAt   time.Time `json:"expiresAt"`    // When the challenge expires (5 minutes)
	MCPServerID string    `json:"mcpServerId"`  // MCP server this challenge is for
}

// GenerateChallenge creates a server-side nonce for proof of private key possession
// The agent must include this challenge in their signed attestation payload
func (s *MCPAttestationService) GenerateChallenge(
	ctx context.Context,
	agentID uuid.UUID,
	mcpServerID uuid.UUID,
) (*ChallengeResponse, error) {
	// Verify agent exists and is verified
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return nil, fmt.Errorf("agent not found: %w", err)
	}

	if agent.Status != domain.AgentStatusVerified {
		return nil, fmt.Errorf("only verified agents can request attestation challenges")
	}

	// Verify MCP server exists
	if _, err := s.mcpRepo.GetByID(mcpServerID); err != nil {
		return nil, fmt.Errorf("mcp server not found: %w", err)
	}

	// Generate cryptographically secure random nonce (32 bytes)
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("failed to generate challenge nonce: %w", err)
	}

	challenge := base64.StdEncoding.EncodeToString(nonce)
	now := time.Now().UTC()
	expiresAt := now.Add(5 * time.Minute)

	// Store challenge in database
	challengeRecord := &domain.AttestationChallenge{
		ID:          uuid.New(),
		Challenge:   challenge,
		AgentID:     agentID,
		MCPServerID: mcpServerID,
		ExpiresAt:   expiresAt,
		CreatedAt:   now,
	}

	if err := s.attestationRepo.CreateChallenge(challengeRecord); err != nil {
		return nil, fmt.Errorf("failed to store challenge: %w", err)
	}

	fmt.Printf("Generated attestation challenge for agent %s -> MCP %s (expires: %s)\n",
		agentID, mcpServerID, expiresAt.Format(time.RFC3339))

	return &ChallengeResponse{
		Challenge:   challenge,
		ExpiresAt:   expiresAt,
		MCPServerID: mcpServerID.String(),
	}, nil
}

// VerifyAndRecordAttestation verifies and records an agent's attestation of an MCP server.
//
// Gate ordering is security-critical (see todo
// 2026-05-21-attestmcp-body-agentid-class2-idor.md). The body-supplied
// AgentID lets a holder of org-A's Ed25519 token target a victim agent
// in org B. Every existence- and ownership-related check MUST happen
// BEFORE any status / trust / signature path that would leak victim
// state or write into the victim's alert table:
//
//	1. Parse agent_id from the body payload.
//	2. Load the path-MCP. Not-found → ErrAttestationFailed.
//	3. Load the body-Agent.  Not-found → ErrAttestationFailed.
//	4. ORG ISOLATION: mcpServer.OrganizationID == agent.OrganizationID.
//	   Mismatch → ErrAttestationFailed.
//	5. Only NOW: status, trust score, alert writes, signature, challenge,
//	   timestamp, persistence.
//
// All early-gate failures collapse to a single sentinel
// (ErrAttestationFailed) so the HTTP layer cannot leak which check
// fired. Post-gate signature/payload errors collapse to
// ErrAttestationInvalid.
func (s *MCPAttestationService) VerifyAndRecordAttestation(
	ctx context.Context,
	mcpServerID uuid.UUID,
	req *AttestMCPRequest,
) (*AttestMCPResponse, error) {
	// 1. Parse agent ID from attestation
	agentID, err := uuid.Parse(req.Attestation.AgentID)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid agent_id in attestation: %v", ErrAttestationInvalid, err)
	}

	// 2. Verify MCP server exists FIRST (before any agent lookup or alert
	// write). Collapsing not-found to ErrAttestationFailed prevents a
	// cross-tenant MCP-ID probe from differentiating "MCP exists in
	// another org" from "MCP does not exist."
	mcpServer, err := s.mcpRepo.GetByID(mcpServerID)
	if err != nil || mcpServer == nil {
		fmt.Printf("AttestMCP: mcp server lookup failed for %s: %v\n", mcpServerID, err)
		return nil, ErrAttestationFailed
	}

	// 3. Load agent. Same sentinel for not-found.
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil || agent == nil {
		fmt.Printf("AttestMCP: agent lookup failed for %s: %v\n", agentID, err)
		return nil, ErrAttestationFailed
	}

	// 4. ORGANIZATION ISOLATION: agent and MCP server must share an
	// organization. This check MUST precede every status / trust /
	// alert / signature path — otherwise a holder of org-A's Ed25519
	// token can use a body-supplied victim AgentID in org B to probe
	// victim agent status, leak the victim's trust score, and plant
	// attacker-controlled Alert rows in the victim org. The check is
	// the single trust boundary for body-supplied AgentIDs and replaces
	// what would otherwise be a handler-layer LoadOwned (which the
	// handler comment correctly rejects because Ed25519 signature is
	// the canonical caller-identity proof).
	//
	// Defense-in-depth: explicitly reject uuid.Nil on either side. The
	// DB enforces NOT NULL on agents.organization_id and
	// mcp_servers.organization_id, so production rows never have
	// uuid.Nil here — but a future repo bug that returns a zero-valued
	// struct on miss would otherwise satisfy the equality check
	// (uuid.Nil == uuid.Nil). Failing fast on uuid.Nil collapses both
	// "row not found" and "row has zero org" into ErrAttestationFailed
	// without touching the cross-org disclosure surface.
	if agent.OrganizationID == uuid.Nil || mcpServer.OrganizationID == uuid.Nil ||
		mcpServer.OrganizationID != agent.OrganizationID {
		fmt.Printf("AttestMCP organization isolation: agent %s (org: %s) targeted MCP %s (org: %s)\n",
			agentID, agent.OrganizationID, mcpServerID, mcpServer.OrganizationID)
		return nil, ErrAttestationFailed
	}

	fmt.Printf("Agent fetched from DB: ID=%s, Status=%s, VerifiedAt=%v\n", agent.ID, agent.Status, agent.VerifiedAt)

	if agent.Status != domain.AgentStatusVerified {
		fmt.Printf("Agent status check failed: expected %s, got %s\n", domain.AgentStatusVerified, agent.Status)
		return nil, fmt.Errorf("%w: agent status %s", ErrAttestationFailed, agent.Status)
	}

	fmt.Printf("Agent status check passed: %s\n", agent.Status)

	// 5. Check agent trust score - block if too low, warn if borderline.
	// SAFE: any alert.Create below runs with agent.OrganizationID, which
	// EQUALS mcpServer.OrganizationID by the gate at step 4.
	minTrust := getMinAgentTrustForAttestation()
	warnThreshold := getWarnAgentTrustThreshold()

	fmt.Printf("Agent trust score: %.2f%% (min: %.0f%%, warn: %.0f%%)\n",
		agent.TrustScore*100, minTrust*100, warnThreshold*100)

	if agent.TrustScore < minTrust {
		// BLOCK: Agent trust score is too low
		fmt.Printf("Agent trust score %.2f%% is below minimum %.0f%% - BLOCKING attestation\n",
			agent.TrustScore*100, minTrust*100)

		// Create security alert for blocked attestation
		if s.alertRepo != nil {
			alert := &domain.Alert{
				ID:             uuid.New(),
				OrganizationID: agent.OrganizationID,
				AlertType:      domain.AlertLowTrustAttestationBlock,
				Severity:       domain.AlertSeverityHigh,
				Title:          fmt.Sprintf("Low-trust agent blocked from attesting MCP server"),
				Description:    fmt.Sprintf("Agent '%s' (trust score: %.1f%%) attempted to attest MCP server '%s' but was blocked due to trust score below threshold (%.0f%%).", agent.DisplayName, agent.TrustScore*100, mcpServer.Name, minTrust*100),
				ResourceType:   "agent",
				ResourceID:     agent.ID,
				AgentName:      agent.DisplayName,
				Metadata: map[string]interface{}{
					"agentTrustScore": agent.TrustScore * 100,
					"minThreshold":    minTrust * 100,
					"mcpServerId":     mcpServerID.String(),
					"mcpServerName":   mcpServer.Name,
					"action":          "blocked",
				},
				CreatedAt: time.Now().UTC(),
			}
			if err := s.alertRepo.Create(alert); err != nil {
				fmt.Printf("Failed to create alert for blocked attestation: %v\n", err)
			} else {
				fmt.Printf("Created alert for blocked low-trust attestation attempt\n")
			}
		}

		return nil, fmt.Errorf("%w: trust score %.1f%% below minimum %.0f%%", ErrAttestationFailed, agent.TrustScore*100, minTrust*100)
	}

	// Check for borderline trust score - allow but create warning alert
	if agent.TrustScore < warnThreshold && s.alertRepo != nil {
		fmt.Printf("Agent trust score %.2f%% is below warning threshold %.0f%% - creating alert\n",
			agent.TrustScore*100, warnThreshold*100)

		alert := &domain.Alert{
			ID:             uuid.New(),
			OrganizationID: agent.OrganizationID,
			AlertType:      domain.AlertLowTrustAttestation,
			Severity:       domain.AlertSeverityWarning,
			Title:          fmt.Sprintf("Low-trust agent attesting MCP server"),
			Description:    fmt.Sprintf("Agent '%s' (trust score: %.1f%%) is attesting MCP server '%s'. This attestation will have reduced weight in confidence calculations.", agent.DisplayName, agent.TrustScore*100, mcpServer.Name),
			ResourceType:   "agent",
			ResourceID:     agent.ID,
			AgentName:      agent.DisplayName,
			Metadata: map[string]interface{}{
				"agentTrustScore": agent.TrustScore * 100,
				"warnThreshold":   warnThreshold * 100,
				"mcpServerId":     mcpServerID.String(),
				"mcpServerName":   mcpServer.Name,
				"action":          "allowed_with_warning",
			},
			CreatedAt: time.Now().UTC(),
		}
		if err := s.alertRepo.Create(alert); err != nil {
			fmt.Printf("Failed to create warning alert for low-trust attestation: %v\n", err)
		} else {
			fmt.Printf("Created warning alert for low-trust attestation\n")
		}
	}

	if agent.PublicKey == nil || *agent.PublicKey == "" {
		return nil, fmt.Errorf("%w: agent has no public key registered", ErrAttestationInvalid)
	}

	// 6. Verify signature using agent's public key
	attestationJSON, err := req.Attestation.ToCanonicalJSON()
	if err != nil {
		return nil, fmt.Errorf("%w: failed to serialize attestation: %v", ErrAttestationInvalid, err)
	}

	// Debug: Print what we're verifying
	fmt.Printf("Backend attestation verification:\n")
	fmt.Printf("   Canonical JSON (first 200): %s\n", string(attestationJSON)[:min(200, len(attestationJSON))])
	fmt.Printf("   Signature (first 40): %s\n", req.Signature[:min(40, len(req.Signature))])
	fmt.Printf("   Agent public key (first 20): %s\n", (*agent.PublicKey)[:min(20, len(*agent.PublicKey))])

	valid, err := s.cryptoService.Verify(*agent.PublicKey, attestationJSON, req.Signature)
	if err != nil {
		fmt.Printf("Crypto verification error: %v\n", err)
		return nil, fmt.Errorf("%w: signature verification error: %v", ErrAttestationInvalid, err)
	}

	if !valid {
		fmt.Printf("Signature verification returned FALSE\n")
		return nil, ErrAttestationInvalid
	}

	fmt.Printf("Attestation signature verification PASSED\n")

	// 7. PROOF OF KEY POSSESSION: Validate server-generated challenge (prevents replay attacks)
	// If a challenge is provided, validate it. For backward compatibility, challenge is optional
	// but required for new attestations (when challenge is present in payload)
	var challengeRecord *domain.AttestationChallenge
	if req.Attestation.Challenge != "" {
		challengeRecord, err = s.attestationRepo.GetChallengeByValue(req.Attestation.Challenge)
		if err != nil {
			fmt.Printf("Challenge not found: %s\n", req.Attestation.Challenge)
			return nil, fmt.Errorf("%w: invalid or unknown challenge", ErrAttestationInvalid)
		}

		// Validate challenge hasn't expired
		if time.Now().UTC().After(challengeRecord.ExpiresAt) {
			fmt.Printf("Challenge expired at %s\n", challengeRecord.ExpiresAt)
			return nil, fmt.Errorf("%w: challenge expired", ErrAttestationInvalid)
		}

		// Validate challenge hasn't been used (replay attack prevention)
		if challengeRecord.UsedAt != nil {
			fmt.Printf("Challenge already used at %s (replay attack detected)\n", challengeRecord.UsedAt)
			return nil, fmt.Errorf("%w: challenge already used", ErrAttestationInvalid)
		}

		// Validate challenge was issued for this agent
		if challengeRecord.AgentID != agentID {
			fmt.Printf("Challenge was issued for different agent: %s (expected %s)\n",
				challengeRecord.AgentID, agentID)
			return nil, fmt.Errorf("%w: challenge agent mismatch", ErrAttestationInvalid)
		}

		// Validate challenge was issued for this MCP server
		if challengeRecord.MCPServerID != mcpServerID {
			fmt.Printf("Challenge was issued for different MCP: %s (expected %s)\n",
				challengeRecord.MCPServerID, mcpServerID)
			return nil, fmt.Errorf("%w: challenge mcp mismatch", ErrAttestationInvalid)
		}

		fmt.Printf("Challenge validated: proof of private key possession confirmed\n")
	} else {
		fmt.Printf("No challenge provided (legacy attestation mode - consider upgrading SDK)\n")
	}

	// 8. Check the attestation states the current time: no older than
	// MaxAttestationAge and no further ahead of this server's clock than
	// AttestationClockAllowance. This runs before the challenge is marked
	// used, so a refused attestation leaves its challenge unused.
	attestedAt, err := time.Parse(time.RFC3339, req.Attestation.Timestamp)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid timestamp format: %v", ErrAttestationInvalid, err)
	}

	age := time.Since(attestedAt)
	if age > MaxAttestationAge {
		return nil, fmt.Errorf("%w: attestation expired (older than %s)", ErrAttestationInvalid, MaxAttestationAge)
	}
	if age < -AttestationClockAllowance {
		return nil, fmt.Errorf("%w: attestation timestamp is more than %s ahead of the server's clock", ErrAttestationInvalid, AttestationClockAllowance)
	}

	// 7. Mark challenge as used (MUST happen before storing attestation to prevent race conditions)
	if challengeRecord != nil {
		if err := s.attestationRepo.MarkChallengeUsed(challengeRecord.ID); err != nil {
			return nil, fmt.Errorf("failed to mark challenge as used: %w", err)
		}
		fmt.Printf("Challenge marked as used (replay protection active)\n")
	}

	// 8. Store attestation
	now := time.Now().UTC()
	attestation := &domain.MCPAttestation{
		ID:                uuid.New(),
		MCPServerID:       mcpServerID,
		AgentID:           &agentID, // Pointer for nullable support
		AttestationData:   req.Attestation,
		Signature:         req.Signature,
		SignatureVerified: true,
		VerifiedAt:        &now,
		ExpiresAt:         now.Add(30 * 24 * time.Hour), // 30 days
		IsValid:           true,
		CreatedAt:         now,
	}

	if err := s.attestationRepo.CreateAttestation(attestation); err != nil {
		return nil, fmt.Errorf("failed to store attestation: %w", err)
	}

	// 6.5 Sync capabilities from attestation to mcp_server_capabilities table
	// This updates the Capabilities tab with actual tool names discovered by agents
	if s.capabilityRepo != nil && len(req.Attestation.CapabilitiesFound) > 0 {
		if err := s.capabilityRepo.UpsertFromAttestation(mcpServerID, req.Attestation.CapabilitiesFound); err != nil {
			// Log but don't fail the attestation if capability sync fails
			fmt.Printf("Failed to sync capabilities from attestation: %v\n", err)
		} else {
			fmt.Printf("Synced %d capabilities from attestation to MCP server\n", len(req.Attestation.CapabilitiesFound))
		}
	}

	// 7. Update MCP confidence score
	confidenceScore, attestationCount, err := s.updateMCPConfidenceScore(ctx, mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to update confidence score: %w", err)
	}

	// 8. Update or create agent-MCP connection
	if err := s.updateAgentMCPConnection(ctx, agentID, mcpServerID, now); err != nil {
		return nil, fmt.Errorf("failed to update agent-MCP connection: %w", err)
	}

	// 9. Recompute the manifest baseline from the tool names this attestation observed and record drift
	// if it diverges from the trusted baseline. Divergence is only treated as server drift once the
	// server has reached multi-agent consensus, so a single rogue or misconfigured agent cannot poison
	// the baseline. consensusMet is read after the confidence-score update above so it reflects this
	// attestation. It is the agent, owner and confidence thresholds without the agreement criterion,
	// because a diverging report is what makes the attestations disagree. Best-effort: a
	// drift-tracking failure must not fail the attestation.
	if s.manifestService != nil && len(req.Attestation.CapabilitiesFound) > 0 {
		consensusMet := false
		if status, err := s.GetConsensusStatus(ctx, mcpServerID); err != nil {
			fmt.Printf("Failed to read consensus status for manifest drift on %s: %v\n", mcpServerID, err)
		} else {
			consensusMet = status.thresholdsMet()
		}
		if drift, err := s.manifestService.RecomputeFromAttestation(ctx, mcpServerID, req.Attestation.CapabilitiesFound, consensusMet); err != nil {
			fmt.Printf("Failed to recompute MCP manifest from attestation for %s: %v\n", mcpServerID, err)
		} else if drift != nil {
			fmt.Printf("MCP manifest drift detected from attestation for %s (severity=%s, +%d/-%d tools)\n",
				mcpServerID, drift.Severity, len(drift.AddedTools), len(drift.RemovedTools))
		}
	}

	return &AttestMCPResponse{
		Success:            true,
		AttestationID:      attestation.ID.String(),
		MCPConfidenceScore: confidenceScore,
		AttestationCount:   attestationCount,
		Message:            "MCP attestation verified and recorded",
	}, nil
}

// updateMCPConfidenceScore calculates and updates the confidence score for an MCP server
// The scoring system weights SDK attestations (cryptographically verified) higher than manual attestations
// A user's manual attestations count once: only the newest valid one takes part in the score
// (see newestManualAttestationPerUser).
// MULTI-AGENT CONSENSUS: If enough independent agents attest, the MCP is automatically verified
func (s *MCPAttestationService) updateMCPConfidenceScore(
	ctx context.Context,
	mcpServerID uuid.UUID,
) (float64, int, error) {
	// Get all valid attestations for this MCP
	attestations, err := s.attestationRepo.GetValidAttestationsByMCP(mcpServerID)
	if err != nil {
		return 0, 0, err
	}
	attestations = newestManualAttestationPerUser(attestationsCountingTowardConsensus(attestations))

	if len(attestations) == 0 {
		// No attestations - confidence is 0
		return 0, 0, nil
	}

	// Confidence calculation factors:
	// 1. SDK attestations (cryptographically verified): 20 points each, max 100 points
	// 2. Manual attestations (nothing signed): 5 points for each user who made one, max 25 points
	// 3. Average trust score of attesting agents (0-50 points)
	// 4. Recency of attestations (0-25 points)

	uniqueAgents := make(map[uuid.UUID]bool)
	var totalTrust float64
	var sdkAttestations int
	var manualAttestations int
	var mostRecentAttestation time.Time

	for _, att := range attestations {
		// Track most recent attestation
		if att.VerifiedAt != nil && att.VerifiedAt.After(mostRecentAttestation) {
			mostRecentAttestation = *att.VerifiedAt
		}

		// Count SDK attestations (with agent_id and cryptographic signature)
		if !isManualAttestation(att) {
			uniqueAgents[*att.AgentID] = true
			totalTrust += att.AgentTrustScore
			sdkAttestations++
		} else {
			// Manual attestation - lower trust weight. The list holds one per user.
			manualAttestations++
		}
	}

	// Factor 1: SDK attestations with cryptographic proof (20 points each, max 100)
	// These are higher trust because they use challenge-response and Ed25519 signatures
	agentCount := len(uniqueAgents)
	sdkPoints := float64(agentCount) * 20.0
	if sdkPoints > 100.0 {
		sdkPoints = 100.0
	}

	// Factor 2: Manual attestations with reduced weight (5 points for each user, max 25)
	// These are lower trust because they lack cryptographic proof
	manualPoints := float64(manualAttestations) * 5.0
	if manualPoints > 25.0 {
		manualPoints = 25.0
	}

	// Factor 3: Average trust score of attesting agents (0-50 points)
	// Trust score is stored as 0-1 in database (e.g., 0.88 = 88%)
	var trustPoints float64
	if sdkAttestations > 0 {
		avgTrust := totalTrust / float64(sdkAttestations)
		trustPoints = avgTrust * 50.0 // Scale 0-1 trust to 0-50 points
	}

	// Factor 4: Recency factor (% of attestations in last 7 days, 0-25 points)
	recentCount := 0
	for _, att := range attestations {
		if att.VerifiedAt != nil && time.Since(*att.VerifiedAt) < 7*24*time.Hour {
			recentCount++
		}
	}
	recencyFactor := float64(recentCount) / float64(len(attestations))
	recencyPoints := recencyFactor * 25.0

	// Calculate final confidence score (0-100)
	// Weighted sum: SDK (max 100) + Manual (max 25) + Trust (max 50) + Recency (max 25) = 200 max
	// Normalize to 0-100 scale
	rawScore := sdkPoints + manualPoints + trustPoints + recencyPoints
	confidenceScore := rawScore / 2.0 // Normalize from 0-200 to 0-100
	if confidenceScore > 100.0 {
		confidenceScore = 100.0
	}

	// Log the breakdown for debugging
	fmt.Printf("MCP %s confidence score breakdown:\n", mcpServerID)
	fmt.Printf("   SDK attestations: %d (%.1f points)\n", sdkAttestations, sdkPoints)
	fmt.Printf("   Manual attestations: %d (%.1f points)\n", manualAttestations, manualPoints)
	fmt.Printf("   Trust score: %.1f points\n", trustPoints)
	fmt.Printf("   Recency: %.1f points\n", recencyPoints)
	fmt.Printf("   Final score: %.2f%%\n", confidenceScore)

	// Update MCP server
	err = s.attestationRepo.UpdateMCPConfidenceScore(
		mcpServerID,
		confidenceScore,
		len(attestations),
		mostRecentAttestation,
	)
	if err != nil {
		return 0, 0, err
	}

	// MULTI-AGENT CONSENSUS: Check if MCP should be auto-verified
	// Requirements:
	// 1. Minimum number of unique agents
	// 2. Minimum number of unique agent owners (independence)
	// 3. Confidence score above threshold
	// 4. Every attesting agent connected and reported the same tool set
	if err := s.checkAndApplyConsensusVerification(ctx, mcpServerID, confidenceScore); err != nil {
		// Log but don't fail - attestation was still recorded successfully
		fmt.Printf("Warning: failed to check consensus verification: %v\n", err)
	}

	return confidenceScore, len(attestations), nil
}

// checkAndApplyConsensusVerification checks if an MCP server has reached multi-agent consensus
// and automatically updates its status to "verified" if all criteria are met. A server that
// consensus already verified loses that status when its attestations stop agreeing.
func (s *MCPAttestationService) checkAndApplyConsensusVerification(
	ctx context.Context,
	mcpServerID uuid.UUID,
	confidenceScore float64,
) error {
	mcpServer, err := s.mcpRepo.GetByID(mcpServerID)
	if err != nil {
		return fmt.Errorf("failed to get MCP server: %w", err)
	}

	if mcpServer.Status == domain.MCPServerStatusVerified {
		_, err := s.withdrawConsensusVerificationOnDisagreement(mcpServerID)
		return err
	}

	// Get consensus thresholds
	minAgents := getMinAgentsForConsensus()
	minOwners := getMinOwnersForConsensus()

	// Check 1: Minimum unique agents
	uniqueAgentCount, err := s.attestationRepo.GetUniqueAttestingAgentCount(mcpServerID)
	if err != nil {
		return fmt.Errorf("failed to get unique agent count: %w", err)
	}

	if uniqueAgentCount < minAgents {
		fmt.Printf("MCP %s: Consensus not reached - need %d agents, have %d\n",
			mcpServerID, minAgents, uniqueAgentCount)
		return nil
	}

	// Check 2: Minimum unique agent owners (for true independence)
	uniqueOwnerCount, err := s.attestationRepo.GetUniqueAgentOwnerCount(mcpServerID)
	if err != nil {
		return fmt.Errorf("failed to get unique owner count: %w", err)
	}

	if uniqueOwnerCount < minOwners {
		fmt.Printf("MCP %s: Consensus not reached - need %d owners, have %d\n",
			mcpServerID, minOwners, uniqueOwnerCount)
		return nil
	}

	// Check 3: Confidence score threshold
	if confidenceScore < MinConfidenceScoreForVerification {
		fmt.Printf("MCP %s: Consensus not reached - need %.1f%% confidence, have %.1f%%\n",
			mcpServerID, MinConfidenceScoreForVerification, confidenceScore)
		return nil
	}

	// Check 4: The attestations agree. Checks 1-3 count attestations; this one compares what they
	// report. Every attesting agent's latest attestation must report a successful connection and the
	// same tool set, so the agent and owner counts above are counts of agents that agree.
	attestations, err := s.attestationRepo.GetValidAttestationsByMCP(mcpServerID)
	if err != nil {
		return fmt.Errorf("failed to get attestations: %w", err)
	}
	agreement := evaluateAttestationAgreement(attestationsCountingTowardConsensus(attestations))
	if !agreement.agree() {
		fmt.Printf("MCP %s: Consensus not reached - attestations disagree (%d of %d agents agree, %d failed connections, %d tool sets)\n",
			mcpServerID, agreement.AgreeingAgents, agreement.Agents, agreement.ConnectionFailures, agreement.DistinctToolSets)
		return nil
	}

	// 🎉 All consensus criteria met! Auto-verify the MCP server
	fmt.Printf("MULTI-AGENT CONSENSUS REACHED for MCP %s:\n", mcpServerID)
	fmt.Printf("Unique agents: %d (required: %d)\n", uniqueAgentCount, minAgents)
	fmt.Printf("Unique owners: %d (required: %d)\n", uniqueOwnerCount, minOwners)
	fmt.Printf("Confidence: %.1f%% (required: %.1f%%)\n", confidenceScore, MinConfidenceScoreForVerification)
	fmt.Printf("Agreement: %d agents connected and reported the same tool set\n", agreement.AgreeingAgents)
	fmt.Printf("   → Auto-verifying MCP server\n")

	// Update MCP status to verified
	err = s.attestationRepo.UpdateMCPVerificationStatus(
		mcpServerID,
		string(domain.MCPServerStatusVerified),
		true,
	)
	if err != nil {
		return fmt.Errorf("failed to update MCP verification status: %w", err)
	}

	fmt.Printf("MCP server %s automatically verified via multi-agent consensus\n", mcpServerID)
	return nil
}

// withdrawConsensusVerificationOnDisagreement returns a verified server to pending when multi-agent
// consensus verified it and its attestations no longer agree: the latest attestation of an attesting
// agent reports a failed connection, or the agents report different tool sets. It reports whether
// the verification was withdrawn.
//
// A server verified through SDK registration or challenge-response verification keeps its status,
// because that verification does not rest on the attestations. A server with no valid agent
// attestation left keeps its status too: expired or revoked attestations are not a disagreement.
// Consensus can verify the server again when a later attestation finds the attestations agreeing
// and the thresholds met.
func (s *MCPAttestationService) withdrawConsensusVerificationOnDisagreement(mcpServerID uuid.UUID) (bool, error) {
	attestations, err := s.attestationRepo.GetValidAttestationsByMCP(mcpServerID)
	if err != nil {
		return false, fmt.Errorf("failed to get attestations: %w", err)
	}
	agreement := evaluateAttestationAgreement(attestationsCountingTowardConsensus(attestations))
	if agreement.Agents == 0 || agreement.agree() {
		return false, nil
	}

	withdrawn, err := s.attestationRepo.WithdrawConsensusVerification(mcpServerID)
	if err != nil {
		return false, err
	}
	if withdrawn {
		fmt.Printf("MCP %s: consensus verification withdrawn - attestations disagree (%d of %d agents agree, %d failed connections, %d tool sets)\n",
			mcpServerID, agreement.AgreeingAgents, agreement.Agents, agreement.ConnectionFailures, agreement.DistinctToolSets)
	}
	return withdrawn, nil
}

// ConsensusRecheckResult reports what one run of RecheckConsensusVerifications did.
type ConsensusRecheckResult struct {
	Checked   int
	Withdrawn int
	// Failed lists the servers that could not be rechecked. Their status is unchanged.
	Failed []uuid.UUID
}

// RecheckConsensusVerifications withdraws the verification of every server that multi-agent
// consensus verified and whose attestations no longer agree. A server is rechecked whenever one of
// its attestations is recorded or revoked; this pass covers the servers that see neither, including
// servers verified before verification compared what the attestations report. Running it again is
// harmless: a server whose attestations agree is left as it is.
func (s *MCPAttestationService) RecheckConsensusVerifications(ctx context.Context) (*ConsensusRecheckResult, error) {
	ids, err := s.attestationRepo.ListConsensusVerifiedMCPServerIDs()
	if err != nil {
		return nil, err
	}

	result := &ConsensusRecheckResult{}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return result, fmt.Errorf("consensus recheck stopped after %d of %d servers: %w", result.Checked+len(result.Failed), len(ids), err)
		}
		withdrawn, err := s.withdrawConsensusVerificationOnDisagreement(id)
		if err != nil {
			fmt.Printf("Consensus recheck: failed to recheck MCP server %s, status left unchanged: %v\n", id, err)
			result.Failed = append(result.Failed, id)
			continue
		}
		result.Checked++
		if withdrawn {
			result.Withdrawn++
		}
	}
	return result, nil
}

// attestationAgreement compares what the agents attesting an MCP server report. Only each agent's
// most recent valid SDK attestation counts, so an agent that re-attests after the server changes
// replaces its earlier report instead of disagreeing with itself. Manual attestations are not agent
// reports and are left out, as they are from the agent and owner counts.
type attestationAgreement struct {
	Agents             int // agents with a valid SDK attestation
	AgreeingAgents     int // largest group of agents that connected and reported the same tool set
	ConnectionFailures int // agents whose latest attestation reports a failed connection
	DistinctToolSets   int // distinct tool sets reported by agents that connected
}

// agree reports whether every attesting agent connected and all of them reported the same tool set.
func (a attestationAgreement) agree() bool {
	return a.Agents > 0 && a.AgreeingAgents == a.Agents
}

// attestationsCountingTowardConsensus returns the attestations the consensus checks weigh: the
// manual ones and those of agents in good standing. The attestation of a suspended or revoked
// agent is left out of the agreement check and of the confidence score, as it is left out of the
// counts of attesting agents and owners, so the three always describe the same agents. A suspended
// agent's attestations stay valid and are weighed again once it is reactivated.
func attestationsCountingTowardConsensus(attestations []*domain.MCPAttestation) []*domain.MCPAttestation {
	counted := make([]*domain.MCPAttestation, 0, len(attestations))
	for _, attestation := range attestations {
		if attestation.CountsTowardConsensus() {
			counted = append(counted, attestation)
		}
	}
	return counted
}

// isManualAttestation reports whether an attestation is a user's manual one rather than an agent's
// signed one: it has no agent, or it carries the manual marker in place of a signature.
func isManualAttestation(att *domain.MCPAttestation) bool {
	return att.AgentID == nil || att.Signature == manualAttestationSignature
}

// manualAttestationUser returns the user who made a manual attestation. RecordManualAttestation
// stores the user's ID in the attestation data's agent ID. The second result is false when no user
// ID can be read there.
func manualAttestationUser(att *domain.MCPAttestation) (uuid.UUID, bool) {
	userID, err := uuid.Parse(att.AttestationData.AgentID)
	if err != nil || userID == uuid.Nil {
		return uuid.Nil, false
	}
	return userID, true
}

// newestManualAttestationPerUser returns the attestations the confidence score weighs: every agent
// attestation, and of each user's manual attestations only the newest. A user who attests a server
// by hand again replaces the earlier attestation in the score rather than adding to it, so the
// manual points, the recency share and the attestation count are those of distinct users. Manual
// attestations whose user cannot be read count together as one user's. The order of the
// attestations is kept, and no stored row is changed: the rule is applied each time the score is
// computed.
func newestManualAttestationPerUser(attestations []*domain.MCPAttestation) []*domain.MCPAttestation {
	// uuid.Nil is the key of the manual attestations whose user cannot be read.
	newest := make(map[uuid.UUID]*domain.MCPAttestation)
	for _, att := range attestations {
		if att == nil || !isManualAttestation(att) {
			continue
		}
		userID, _ := manualAttestationUser(att)
		if prev, ok := newest[userID]; !ok || attestationTime(att).After(attestationTime(prev)) {
			newest[userID] = att
		}
	}

	counted := make([]*domain.MCPAttestation, 0, len(attestations))
	for _, att := range attestations {
		if att == nil {
			continue
		}
		if isManualAttestation(att) {
			userID, _ := manualAttestationUser(att)
			if newest[userID] != att {
				continue
			}
		}
		counted = append(counted, att)
	}
	return counted
}

// evaluateAttestationAgreement groups the latest attestation of each agent by the tool set it
// reports. A tool set is the set of reported tool names: order, duplicates and the generic
// capability-category tokens do not change it. An empty tool set is a tool set like any other.
func evaluateAttestationAgreement(attestations []*domain.MCPAttestation) attestationAgreement {
	latest := make(map[uuid.UUID]*domain.MCPAttestation)
	for _, att := range attestations {
		if att == nil || !att.IsValid || att.AgentID == nil || att.Signature == "manual-attestation" {
			continue
		}
		if prev, ok := latest[*att.AgentID]; !ok || attestationTime(att).After(attestationTime(prev)) {
			latest[*att.AgentID] = att
		}
	}

	result := attestationAgreement{Agents: len(latest)}
	agentsPerToolSet := make(map[string]int)
	for _, att := range latest {
		if !att.AttestationData.ConnectionSuccessful {
			result.ConnectionFailures++
			continue
		}
		key := toolSetKey(att.AttestationData.CapabilitiesFound)
		agentsPerToolSet[key]++
		if agentsPerToolSet[key] > result.AgreeingAgents {
			result.AgreeingAgents = agentsPerToolSet[key]
		}
	}
	result.DistinctToolSets = len(agentsPerToolSet)
	return result
}

// attestationTime is when an attestation was verified, or when it was stored if that is unknown.
func attestationTime(att *domain.MCPAttestation) time.Time {
	if att.VerifiedAt != nil {
		return *att.VerifiedAt
	}
	return att.CreatedAt
}

// toolSetKey returns a comparable key for the set of tool names in an attestation.
func toolSetKey(names []string) string {
	seen := make(map[string]struct{})
	tools := make([]string, 0, len(names))
	for _, name := range filterAttestedToolNames(names) {
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		tools = append(tools, name)
	}
	sort.Strings(tools)
	// JSON keeps the key unambiguous whatever characters a tool name holds.
	key, _ := json.Marshal(tools)
	return string(key)
}

// ConsensusStatus represents the current multi-agent consensus status for an MCP server
type ConsensusStatus struct {
	MCPServerID         string  `json:"mcpServerId"`
	Status              string  `json:"status"`            // "pending", "verified", etc.
	IsVerified          bool    `json:"isVerified"`
	UniqueAgents        int     `json:"uniqueAgents"`      // Current count
	RequiredAgents      int     `json:"requiredAgents"`    // Threshold
	UniqueOwners        int     `json:"uniqueOwners"`      // Current count
	RequiredOwners      int     `json:"requiredOwners"`    // Threshold
	ConfidenceScore     float64 `json:"confidenceScore"`   // Current score
	RequiredConfidence  float64 `json:"requiredConfidence"`// Threshold
	AttestationsAgree   bool    `json:"attestationsAgree"` // Every attesting agent connected and reported the same tool set
	AgreeingAgents      int     `json:"agreeingAgents"`    // Largest group of agents that connected and reported the same tool set
	ConnectionFailures  int     `json:"connectionFailures"`// Agents whose latest attestation reports a failed connection
	DistinctToolSets    int     `json:"distinctToolSets"`  // Distinct tool sets reported by agents that connected
	ConsensusReached    bool    `json:"consensusReached"`  // All criteria met
	ProgressPercent     float64 `json:"progressPercent"`   // Overall progress 0-100
	MissingCriteria     []string `json:"missingCriteria"`  // What's still needed
}

// thresholdsMet reports whether the agent, owner and confidence thresholds are met, without the
// agreement criterion. Manifest drift detection keys on this: an attestation that disagrees with the
// others is the input it exists to record, so disagreement must not switch it off.
func (c *ConsensusStatus) thresholdsMet() bool {
	return c.UniqueAgents >= c.RequiredAgents &&
		c.UniqueOwners >= c.RequiredOwners &&
		c.ConfidenceScore >= c.RequiredConfidence
}

// GetConsensusStatus returns the current multi-agent consensus status for an MCP server
// Useful for dashboard to show verification progress
func (s *MCPAttestationService) GetConsensusStatus(
	ctx context.Context,
	mcpServerID uuid.UUID,
) (*ConsensusStatus, error) {
	// Get MCP server details
	mcpServer, err := s.mcpRepo.GetByID(mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("mcp server not found: %w", err)
	}

	// Get thresholds
	minAgents := getMinAgentsForConsensus()
	minOwners := getMinOwnersForConsensus()

	// Get current counts
	uniqueAgentCount, err := s.attestationRepo.GetUniqueAttestingAgentCount(mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get unique agent count: %w", err)
	}

	uniqueOwnerCount, err := s.attestationRepo.GetUniqueAgentOwnerCount(mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get unique owner count: %w", err)
	}

	// Calculate progress and missing criteria
	missingCriteria := make([]string, 0)
	agentsProgress := float64(uniqueAgentCount) / float64(minAgents) * 100
	if agentsProgress > 100 {
		agentsProgress = 100
	}
	if uniqueAgentCount < minAgents {
		missingCriteria = append(missingCriteria,
			fmt.Sprintf("Need %d more agent attestations", minAgents-uniqueAgentCount))
	}

	ownersProgress := float64(uniqueOwnerCount) / float64(minOwners) * 100
	if ownersProgress > 100 {
		ownersProgress = 100
	}
	if uniqueOwnerCount < minOwners {
		missingCriteria = append(missingCriteria,
			fmt.Sprintf("Need attestations from %d more independent owners", minOwners-uniqueOwnerCount))
	}

	confidenceProgress := mcpServer.ConfidenceScore / MinConfidenceScoreForVerification * 100
	if confidenceProgress > 100 {
		confidenceProgress = 100
	}
	if mcpServer.ConfidenceScore < MinConfidenceScoreForVerification {
		missingCriteria = append(missingCriteria,
			fmt.Sprintf("Need %.1f%% more confidence score", MinConfidenceScoreForVerification-mcpServer.ConfidenceScore))
	}

	// Agreement: share of attesting agents that connected and reported the same tool set.
	attestations, err := s.attestationRepo.GetValidAttestationsByMCP(mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get attestations: %w", err)
	}
	agreement := evaluateAttestationAgreement(attestationsCountingTowardConsensus(attestations))
	var agreementProgress float64
	if agreement.Agents > 0 {
		agreementProgress = float64(agreement.AgreeingAgents) / float64(agreement.Agents) * 100
	}
	if agreement.ConnectionFailures == 1 {
		missingCriteria = append(missingCriteria, "1 attesting agent reports a failed connection")
	} else if agreement.ConnectionFailures > 1 {
		missingCriteria = append(missingCriteria,
			fmt.Sprintf("%d attesting agents report a failed connection", agreement.ConnectionFailures))
	}
	if agreement.DistinctToolSets > 1 {
		missingCriteria = append(missingCriteria,
			fmt.Sprintf("Attesting agents report %d different tool sets", agreement.DistinctToolSets))
	}

	// Overall progress is the minimum of all criteria (all must be met)
	overallProgress := agentsProgress
	if ownersProgress < overallProgress {
		overallProgress = ownersProgress
	}
	if confidenceProgress < overallProgress {
		overallProgress = confidenceProgress
	}
	if agreementProgress < overallProgress {
		overallProgress = agreementProgress
	}

	consensusReached := len(missingCriteria) == 0 && agreement.agree()

	return &ConsensusStatus{
		MCPServerID:        mcpServerID.String(),
		Status:             string(mcpServer.Status),
		IsVerified:         mcpServer.IsVerified,
		UniqueAgents:       uniqueAgentCount,
		RequiredAgents:     minAgents,
		UniqueOwners:       uniqueOwnerCount,
		RequiredOwners:     minOwners,
		ConfidenceScore:    mcpServer.ConfidenceScore,
		RequiredConfidence: MinConfidenceScoreForVerification,
		AttestationsAgree:  agreement.agree(),
		AgreeingAgents:     agreement.AgreeingAgents,
		ConnectionFailures: agreement.ConnectionFailures,
		DistinctToolSets:   agreement.DistinctToolSets,
		ConsensusReached:   consensusReached,
		ProgressPercent:    overallProgress,
		MissingCriteria:    missingCriteria,
	}, nil
}

// updateAgentMCPConnection updates or creates the connection between agent and MCP
func (s *MCPAttestationService) updateAgentMCPConnection(
	ctx context.Context,
	agentID uuid.UUID,
	mcpServerID uuid.UUID,
	attestedAt time.Time,
) error {
	// Check if connection already exists
	connection, err := s.attestationRepo.GetConnectionByAgentAndMCP(agentID, mcpServerID)
	if err != nil {
		return err
	}

	if connection == nil {
		// Create new connection
		connection = &domain.AgentMCPConnection{
			ID:               uuid.New(),
			AgentID:          agentID,
			MCPServerID:      mcpServerID,
			ConnectionType:   domain.ConnectionTypeAttested,
			FirstConnectedAt: attestedAt,
			LastAttestedAt:   &attestedAt,
			AttestationCount: 1,
			IsActive:         true,
			CreatedAt:        attestedAt,
			UpdatedAt:        attestedAt,
		}

		return s.attestationRepo.CreateConnection(connection)
	}

	// Update existing connection
	connection.LastAttestedAt = &attestedAt
	connection.AttestationCount++
	connection.IsActive = true
	connection.ConnectionType = domain.ConnectionTypeAttested

	return s.attestationRepo.UpdateConnection(connection)
}

// GetMCPAttestations retrieves all attestations for an MCP server
func (s *MCPAttestationService) GetMCPAttestations(
	ctx context.Context,
	mcpServerID uuid.UUID,
) ([]*domain.AttestationWithAgentDetails, float64, time.Time, error) {
	// Get MCP server to verify it exists
	mcpServer, err := s.mcpRepo.GetByID(mcpServerID)
	if err != nil {
		return nil, 0, time.Time{}, fmt.Errorf("mcp server not found: %w", err)
	}

	// Get all attestations (both valid and expired for historical view)
	attestations, err := s.attestationRepo.GetAttestationsByMCP(mcpServerID)
	if err != nil {
		return nil, 0, time.Time{}, err
	}

	// Convert to response format with enriched metadata
	result := make([]*domain.AttestationWithAgentDetails, 0)
	var lastAttestedAt time.Time

	for _, att := range attestations {
		if att.VerifiedAt != nil && att.VerifiedAt.After(lastAttestedAt) {
			lastAttestedAt = *att.VerifiedAt
		}

		var verifiedAtStr, expiresAtStr string
		if att.VerifiedAt != nil {
			verifiedAtStr = att.VerifiedAt.Format(time.RFC3339)
		}
		expiresAtStr = att.ExpiresAt.Format(time.RFC3339)

		// Determine attestation type and who performed it
		var attestationType, attestedBy, attesterType string

		// Check if this is a manual attestation (signature == "manual-attestation")
		if att.Signature == "manual-attestation" {
			attestationType = "manual"
			attesterType = "user"

			// Parse user ID from AttestationData.AgentID (for manual attestations, this holds the userID)
			if userID, err := uuid.Parse(att.AttestationData.AgentID); err == nil {
				// Fetch user details
				if user, err := s.userRepo.GetByID(userID); err == nil && user != nil {
					attestedBy = user.Name
				} else {
					attestedBy = "Unknown User"
				}
			} else {
				attestedBy = "Unknown User"
			}
		} else {
			// SDK/Agent attestation
			attestationType = "sdk"
			attesterType = "agent"

			var agentOwnerName string
			var agentOwnerID uuid.UUID

			if att.AgentName != "" {
				attestedBy = att.AgentName
			} else if att.AgentID != nil {
				// Fallback: fetch agent name if not already populated
				if agent, err := s.agentRepo.GetByID(*att.AgentID); err == nil && agent != nil {
					attestedBy = agent.Name
				} else {
					attestedBy = "Unknown Agent"
				}
			} else {
				attestedBy = "Unknown Agent"
			}

			// Fetch agent owner information for SDK attestations
			if att.AgentID != nil {
				if agent, err := s.agentRepo.GetByID(*att.AgentID); err == nil && agent != nil {
					agentOwnerID = agent.CreatedBy
					// Fetch the user who created/owns this agent
					if owner, err := s.userRepo.GetByID(agentOwnerID); err == nil && owner != nil {
						agentOwnerName = owner.Name
					}
				}
			}

			// For SDK attestations, dereference the AgentID pointer
			agentIDValue := uuid.Nil
			if att.AgentID != nil {
				agentIDValue = *att.AgentID
			}

			result = append(result, &domain.AttestationWithAgentDetails{
				ID:                    att.ID,
				AgentID:               agentIDValue,
				AgentName:             att.AgentName,
				AgentTrustScore:       att.AgentTrustScore,
				VerifiedAt:            verifiedAtStr,
				ExpiresAt:             expiresAtStr,
				CapabilitiesConfirmed: att.AttestationData.CapabilitiesFound,
				ConnectionLatencyMs:   att.AttestationData.ConnectionLatencyMs,
				HealthCheckPassed:     att.AttestationData.HealthCheckPassed,
				IsValid:               att.IsValid,

				// New metadata fields
				AttestationType:      attestationType,
				AttestedBy:           attestedBy,
				AttesterType:         attesterType,
				SignatureVerified:    att.SignatureVerified,
				SDKVersion:           att.AttestationData.SDKVersion,
				ConnectionSuccessful: att.AttestationData.ConnectionSuccessful,
				AgentOwnerName:       agentOwnerName,
				AgentOwnerID:         agentOwnerID,
			})
			continue
		}

		// For manual attestations, use uuid.Nil since there's no agent
		result = append(result, &domain.AttestationWithAgentDetails{
			ID:                    att.ID,
			AgentID:               uuid.Nil,
			AgentName:             att.AgentName,
			AgentTrustScore:       att.AgentTrustScore,
			VerifiedAt:            verifiedAtStr,
			ExpiresAt:             expiresAtStr,
			CapabilitiesConfirmed: att.AttestationData.CapabilitiesFound,
			ConnectionLatencyMs:   att.AttestationData.ConnectionLatencyMs,
			HealthCheckPassed:     att.AttestationData.HealthCheckPassed,
			IsValid:               att.IsValid,

			// New metadata fields
			AttestationType:      attestationType,
			AttestedBy:           attestedBy,
			AttesterType:         attesterType,
			SignatureVerified:    att.SignatureVerified,
			SDKVersion:           att.AttestationData.SDKVersion,
			ConnectionSuccessful: att.AttestationData.ConnectionSuccessful,
		})
	}

	return result, mcpServer.ConfidenceScore, lastAttestedAt, nil
}

// GetConnectedAgentsForMCP retrieves all agents connected to an MCP server
func (s *MCPAttestationService) GetConnectedAgentsForMCP(
	ctx context.Context,
	mcpServerID uuid.UUID,
) ([]*domain.Agent, error) {
	// Get all connections for this MCP
	connections, err := s.attestationRepo.GetConnectionsByMCP(mcpServerID)
	if err != nil {
		return nil, err
	}

	// Fetch agent details
	agents := make([]*domain.Agent, 0)
	for _, conn := range connections {
		if !conn.IsActive {
			continue // Skip inactive connections
		}

		agent, err := s.agentRepo.GetByID(conn.AgentID)
		if err != nil {
			continue // Skip if agent not found
		}

		agents = append(agents, agent)
	}

	return agents, nil
}

// GetMCPServersForAgent retrieves all MCP servers connected to an agent
func (s *MCPAttestationService) GetMCPServersForAgent(
	ctx context.Context,
	agentID uuid.UUID,
) ([]*domain.MCPServer, error) {
	// Get all connections for this agent
	connections, err := s.attestationRepo.GetConnectionsByAgent(agentID)
	if err != nil {
		return nil, err
	}

	// Fetch MCP server details
	mcpServers := make([]*domain.MCPServer, 0)
	for _, conn := range connections {
		if !conn.IsActive {
			continue // Skip inactive connections
		}

		mcpServer, err := s.mcpRepo.GetByID(conn.MCPServerID)
		if err != nil {
			continue // Skip if MCP not found
		}

		mcpServers = append(mcpServers, mcpServer)
	}

	return mcpServers, nil
}

// InvalidateExpiredAttestations is a background job to invalidate expired attestations
func (s *MCPAttestationService) InvalidateExpiredAttestations(ctx context.Context) error {
	return s.attestationRepo.InvalidateExpiredAttestations()
}

// RevokeAttestation revokes a specific attestation with a reason (supply chain security)
// This is critical for incident response when an agent's private key is compromised
func (s *MCPAttestationService) RevokeAttestation(
	ctx context.Context,
	attestationID uuid.UUID,
	callerOrgID uuid.UUID,
	revokerID uuid.UUID,
	reason string,
) error {
	// Get the attestation to find the MCP server ID
	attestation, err := s.attestationRepo.GetAttestationByID(attestationID)
	if err != nil || attestation == nil {
		return ErrAttestationNotFound
	}

	// SECURITY (A3c #47): tenant-scope the revocation. The attestation
	// belongs to either the attester's org (when AgentID is set) or the
	// attested MCP server's org (for manual attestations). Verify the
	// caller's org matches; on mismatch, return ErrAttestationNotFound
	// (same as "not in DB") to avoid disclosing cross-tenant existence.
	var attestationOrgID uuid.UUID
	if attestation.AgentID != nil {
		agent, err := s.agentRepo.GetByID(*attestation.AgentID)
		if err != nil || agent == nil {
			return ErrAttestationNotFound
		}
		attestationOrgID = agent.OrganizationID
	} else {
		mcpServer, err := s.mcpRepo.GetByID(attestation.MCPServerID)
		if err != nil || mcpServer == nil {
			return ErrAttestationNotFound
		}
		attestationOrgID = mcpServer.OrganizationID
	}
	if attestationOrgID != callerOrgID {
		return ErrAttestationNotFound
	}

	// Invalidate the attestation
	if err := s.attestationRepo.InvalidateAttestation(attestationID); err != nil {
		return fmt.Errorf("failed to revoke attestation: %w", err)
	}

	// Recalculate MCP confidence score after revocation
	_, _, err = s.updateMCPConfidenceScore(ctx, attestation.MCPServerID)
	if err != nil {
		// Log but don't fail - revocation was successful
		fmt.Printf("Warning: failed to recalculate confidence score after revocation: %v\n", err)
	}

	fmt.Printf("Attestation %s revoked by %s: %s\n", attestationID, revokerID, reason)
	return nil
}

// RevokeAllAttestationsByAgent revokes all attestations made by a specific agent
// Use when an agent's private key is compromised
func (s *MCPAttestationService) RevokeAllAttestationsByAgent(
	ctx context.Context,
	agentID uuid.UUID,
	revokerID uuid.UUID,
	reason string,
) (int, error) {
	// Get all attestations by this agent
	attestations, err := s.attestationRepo.GetAttestationsByAgent(agentID)
	if err != nil {
		return 0, fmt.Errorf("failed to get attestations by agent: %w", err)
	}

	revokedCount := 0
	affectedMCPs := make(map[uuid.UUID]bool)

	for _, attestation := range attestations {
		if attestation.IsValid {
			if err := s.attestationRepo.InvalidateAttestation(attestation.ID); err != nil {
				fmt.Printf("Warning: failed to revoke attestation %s: %v\n", attestation.ID, err)
				continue
			}
			revokedCount++
			affectedMCPs[attestation.MCPServerID] = true
		}
	}

	// Recalculate confidence scores for affected MCPs
	for mcpID := range affectedMCPs {
		_, _, err = s.updateMCPConfidenceScore(ctx, mcpID)
		if err != nil {
			fmt.Printf("Warning: failed to recalculate confidence score for MCP %s: %v\n", mcpID, err)
		}
	}

	fmt.Printf("Revoked %d attestations by agent %s (reason: %s)\n", revokedCount, agentID, reason)
	return revokedCount, nil
}

// RecalculateAllConfidenceScores recalculates confidence scores for all MCPs (background job)
func (s *MCPAttestationService) RecalculateAllConfidenceScores(ctx context.Context) error {
	// Get all MCP servers
	mcpServers, err := s.mcpRepo.List(1000, 0) // Get up to 1000 MCPs
	if err != nil {
		return err
	}

	// Recalculate each one
	for _, mcp := range mcpServers {
		_, _, err := s.updateMCPConfidenceScore(ctx, mcp.ID)
		if err != nil {
			// Log error but continue with next MCP
			fmt.Printf("Failed to update confidence score for MCP %s: %v\n", mcp.ID, err)
		}
	}

	return nil
}

// ToCanonicalJSON is a helper to ensure consistent JSON serialization
func toCanonicalJSON(v interface{}) ([]byte, error) {
	return json.Marshal(v)
}

// RecordManualAttestation records a manual attestation from a user (no cryptographic signature required)
// This allows users without SDK integration to manually attest MCP servers they've verified
// Nothing is signed, so the row is stored with SignatureVerified false.
// SECURITY: Manual attestations have lower trust weight than SDK attestations, and a user's manual
// attestations count once in the confidence score (see updateMCPConfidenceScore)
// SECURITY: Organization isolation - users can only attest MCP servers within their organization
func (s *MCPAttestationService) RecordManualAttestation(
	ctx context.Context,
	mcpServerID uuid.UUID,
	userID uuid.UUID,
	organizationID uuid.UUID,
	capabilitiesVerified []string,
	connectionTested bool,
	healthCheckPassed bool,
	notes string,
) (*AttestMCPResponse, error) {
	// 1. Verify MCP server exists
	mcpServer, err := s.mcpRepo.GetByID(mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("mcp server not found: %w", err)
	}

	// 2. ORGANIZATION ISOLATION: Verify user can only attest MCP servers in their organization
	if mcpServer.OrganizationID != organizationID {
		fmt.Printf("Organization isolation violation: user %s (org: %s) attempted to attest MCP %s (org: %s)\n",
			userID, organizationID, mcpServerID, mcpServer.OrganizationID)
		return nil, fmt.Errorf("cannot attest MCP servers from other organizations")
	}

	// 3. Create attestation record (manual type, no cryptographic signature)
	now := time.Now().UTC()
	attestation := &domain.MCPAttestation{
		ID:            uuid.New(),
		MCPServerID:   mcpServerID,
		AgentID:       nil, // No agent involved in manual attestations
		AttestationData: domain.AttestationPayload{
			AgentID:              userID.String(), // Use user ID as the "agent" for tracking
			MCPURL:               mcpServer.URL,
			MCPName:              mcpServer.Name,
			CapabilitiesFound:    capabilitiesVerified,
			ConnectionSuccessful: connectionTested,
			HealthCheckPassed:    healthCheckPassed,
			ConnectionLatencyMs:  0, // Not measured for manual attestations
			Timestamp:            now.Format(time.RFC3339),
			SDKVersion:           "manual-v1.0.0",
		},
		Signature:         manualAttestationSignature, // No cryptographic signature for manual attestations
		SignatureVerified: false,                      // Nothing was signed, so no signature was verified
		VerifiedAt:        &now,
		ExpiresAt:         now.Add(90 * 24 * time.Hour), // Manual attestations expire after 90 days
		IsValid:           true,
		CreatedAt:         now,
	}

	// 3. Store attestation
	if err := s.attestationRepo.CreateAttestation(attestation); err != nil {
		return nil, fmt.Errorf("failed to store manual attestation: %w", err)
	}

	fmt.Printf("Manual attestation created: %s for MCP %s by user %s\n", attestation.ID, mcpServerID, userID)

	// 4. Update MCP server confidence score and attestation count
	// Use the updateMCPConfidenceScore helper which recalculates from all attestations
	confidenceScore, attestationCount, err := s.updateMCPConfidenceScore(ctx, mcpServerID)
	if err != nil {
		return nil, fmt.Errorf("failed to update confidence score: %w", err)
	}

	fmt.Printf("Updated MCP server %s: confidence_score=%.2f%%, attestation_count=%d\n",
		mcpServerID, confidenceScore, attestationCount)

	return &AttestMCPResponse{
		Success:            true,
		AttestationID:      attestation.ID.String(),
		MCPConfidenceScore: confidenceScore,
		AttestationCount:   attestationCount,
		Message:            fmt.Sprintf("Manual attestation recorded successfully. MCP confidence score: %.2f%%", confidenceScore),
	}, nil
}

// RecordAgentMCPConnection creates or updates an agent-MCP connection when agent uses MCP tools
func (s *MCPAttestationService) RecordAgentMCPConnection(
	ctx context.Context,
	agentID uuid.UUID,
	mcpServerID uuid.UUID,
	toolName string,
) (*domain.AgentMCPConnection, error) {
	// 1. Check if connection already exists
	existingConnection, err := s.connectionRepo.GetByAgentAndMCPServer(ctx, agentID, mcpServerID)
	if err == nil && existingConnection != nil {
		// Update existing connection
		if err := s.connectionRepo.UpdateAttestation(ctx, agentID, mcpServerID); err != nil {
			return nil, fmt.Errorf("failed to update connection: %w", err)
		}

		// Fetch updated connection
		updatedConnection, err := s.connectionRepo.GetByAgentAndMCPServer(ctx, agentID, mcpServerID)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch updated connection: %w", err)
		}

		return updatedConnection, nil
	}

	// 2. Create new connection
	now := time.Now().UTC()
	connection := &domain.AgentMCPConnection{
		ID:               uuid.New(),
		AgentID:          agentID,
		MCPServerID:      mcpServerID,
		DetectionID:      nil,
		ConnectionType:   domain.ConnectionTypeAttested,
		FirstConnectedAt: now,
		LastAttestedAt:   &now,
		AttestationCount: 1,
		IsActive:         true,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := s.connectionRepo.Create(ctx, connection); err != nil {
		return nil, fmt.Errorf("failed to create connection: %w", err)
	}

	fmt.Printf("Created agent-MCP connection: agent=%s, mcp=%s, tool=%s\n",
		agentID, mcpServerID, toolName)

	return connection, nil
}

// ToolUsageEntry represents usage statistics for a single MCP tool
type ToolUsageEntry struct {
	Count     int    `json:"count"`
	FirstUsed string `json:"firstUsed"`
	LastUsed  string `json:"lastUsed"`
}

// RecordMCPUsageReport records MCP tool usage analytics from an agent for supply chain visibility
func (s *MCPAttestationService) RecordMCPUsageReport(
	ctx context.Context,
	agentID uuid.UUID,
	mcpServerID uuid.UUID,
	toolUsage map[string]ToolUsageEntry,
	capabilitiesAttested []string,
	confidenceScore *float64,
	lastAttestedAt *string,
	firstSeenAt *string,
	totalInvocations int,
) error {
	// 1. Verify the agent exists
	_, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return fmt.Errorf("agent not found: %w", err)
	}

	// 2. Verify the MCP server exists
	mcpServer, err := s.mcpRepo.GetByID(mcpServerID)
	if err != nil {
		return fmt.Errorf("MCP server not found: %w", err)
	}

	// 3. Update or create the agent-MCP connection with usage data
	existingConnection, err := s.connectionRepo.GetByAgentAndMCPServer(ctx, agentID, mcpServerID)
	if err == nil && existingConnection != nil {
		// Update existing connection with new usage data
		if err := s.connectionRepo.UpdateAttestation(ctx, agentID, mcpServerID); err != nil {
			return fmt.Errorf("failed to update connection: %w", err)
		}
	} else {
		// Create new connection if it doesn't exist
		now := time.Now().UTC()
		connection := &domain.AgentMCPConnection{
			ID:               uuid.New(),
			AgentID:          agentID,
			MCPServerID:      mcpServerID,
			DetectionID:      nil,
			ConnectionType:   domain.ConnectionTypeAttested,
			FirstConnectedAt: now,
			LastAttestedAt:   &now,
			AttestationCount: 1,
			IsActive:         true,
			CreatedAt:        now,
			UpdatedAt:        now,
		}

		if err := s.connectionRepo.Create(ctx, connection); err != nil {
			return fmt.Errorf("failed to create connection: %w", err)
		}
	}

	// 4. Update MCP server metrics (increment usage count)
	// This helps track overall usage patterns across all agents
	if mcpServer != nil {
		// Log the usage report (for now, we track this through connections)
		// Future: store detailed tool usage in a separate table
		fmt.Printf("MCP Usage Report: agent=%s, server=%s, tools=%d, invocations=%d\n",
			agentID, mcpServerID, len(toolUsage), totalInvocations)

		// Log individual tool usage
		for toolName, usage := range toolUsage {
			fmt.Printf("   └─ %s: count=%d, first=%s, last=%s\n",
				toolName, usage.Count, usage.FirstUsed, usage.LastUsed)
		}
	}

	return nil
}
