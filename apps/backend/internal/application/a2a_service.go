package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/agentauth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/utils"
)

// ErrConsentGrantorNotOwned is returned when a consent record names a grantor
// the caller's organization does not own. It deliberately covers both "no such
// agent" and "that agent belongs to someone else": telling those apart would
// answer whether an arbitrary agent id exists, for agents the caller cannot
// otherwise see.
var ErrConsentGrantorNotOwned = errors.New("grantor agent not found in this organization")

// ErrAgentCardURLRefused is wrapped by a card fetch the server refuses by
// policy before any card is read: a URL that does not parse, is not http or
// https, has no host or names a host the check refuses by name, a host the
// resolver reports does not exist, or an address the egress address policy
// refuses, whether it is found when the URL is checked or when the client
// connects. A lookup that fails for another
// reason, such as a timeout, is a fault on the server's side and does not wrap
// it. The rest of the error is for the server log, not for the caller.
var ErrAgentCardURLRefused = errors.New("invalid agent card URL")

// ErrAgentStatusNotPermitted is the refusal of an A2A operation that would
// make the server sign, attest or vouch for an agent whose status does not
// permit it: one domain.AgentStatusPermitsAuth answers false for. A function
// returns it as an *AgentStatusNotPermittedError, which carries the status.
var ErrAgentStatusNotPermitted = errors.New("the agent's status does not permit this")

// AgentStatusNotPermittedError is ErrAgentStatusNotPermitted for one agent. It
// carries the agent's organization so a handler can name the status to a
// caller of that organization and to nobody else.
type AgentStatusNotPermittedError struct {
	AgentID        uuid.UUID
	OrganizationID uuid.UUID
	Status         domain.AgentStatus
}

func (e *AgentStatusNotPermittedError) Error() string {
	return fmt.Sprintf("%s (agent %s, status: %s)", ErrAgentStatusNotPermitted.Error(), e.AgentID, e.Status)
}

// Is makes errors.Is(err, ErrAgentStatusNotPermitted) true for the error.
func (e *AgentStatusNotPermittedError) Is(target error) bool {
	return target == ErrAgentStatusNotPermitted
}

// agentStatusRefusal is nil for an agent whose status permits, by
// domain.AgentStatusPermitsAuth, and the refusal for any other. It is the one
// place the A2A service turns an agent row into that refusal.
func agentStatusRefusal(agent *domain.Agent) error {
	if domain.AgentStatusPermitsAuth(agent.Status) {
		return nil
	}
	return &AgentStatusNotPermittedError{AgentID: agent.ID, OrganizationID: agent.OrganizationID, Status: agent.Status}
}

// MaxA2ANonceLength is the longest nonce, in characters, a verified A2A request
// may carry: the width of a2a_request_nonces.nonce, VARCHAR(64).
const MaxA2ANonceLength = 64

// InvalidA2ANonceMessage is the line a handler answers, with 400, for a request
// VerifyA2ARequest refused with ErrInvalidA2ANonce.
var InvalidA2ANonceMessage = fmt.Sprintf("nonce must be 1 to %d characters of UTF-8 text without a NUL character, and must not start with %s", MaxA2ANonceLength, domain.A2AVerifiedRequestMarkPrefix)

// ErrInvalidA2ANonce is returned by VerifyA2ARequest for a request whose nonce
// cannot be recorded: an empty one, one longer than MaxA2ANonceLength
// characters, one that is not UTF-8 text without a NUL character, or one that
// starts with domain.A2AVerifiedRequestMarkPrefix. It is a malformed request,
// not a verdict on one.
var ErrInvalidA2ANonce = errors.New(InvalidA2ANonceMessage)

// a2aHybridRequiredMessage is the error VerifyA2ARequest reports for an agent in
// hybrid mode whose request's Ed25519 signature verified: the words the
// agent-signature routes that verify an Ed25519 signature alone answer it with.
const a2aHybridRequiredMessage = "Agent is in hybrid mode and this route verifies an Ed25519 signature alone"

// A2A Configuration Constants
const (
	// DefaultMinTrustScoreForA2A is the minimum trust score for A2A communication
	DefaultMinTrustScoreForA2A = 0.7

	// DefaultAttestationValidityHours is how long an attestation is valid
	DefaultAttestationValidityHours = 24

	// DefaultNonceExpiryMinutes is how long a nonce is valid
	DefaultNonceExpiryMinutes = 5

	// MaxA2ARequestHashBytes is the longest request hash a verification
	// reads: a SHA-256, the hash the signing route and the SDKs make.
	MaxA2ARequestHashBytes = 32

	// A2ARequestAlreadyVerifiedMessage is the error of a verification whose
	// request hash already verified for the agent.
	A2ARequestAlreadyVerifiedMessage = "request already verified (replay attack)"

	// DefaultSignatureTimestampToleranceSeconds is the allowed clock skew
	DefaultSignatureTimestampToleranceSeconds = 300 // 5 minutes

	// NonceCleanupInterval is how often the server deletes request nonces
	// that can no longer be replayed
	NonceCleanupInterval = 60 * time.Second
)

// Configuration helpers
func getMinTrustScoreForA2A() float64 {
	if val := os.Getenv("A2A_MIN_TRUST_SCORE"); val != "" {
		if n, err := strconv.ParseFloat(val, 64); err == nil && n >= 0 && n <= 1 {
			return n
		}
	}
	return DefaultMinTrustScoreForA2A
}

func getAttestationValidityHours() int {
	if val := os.Getenv("A2A_ATTESTATION_VALIDITY_HOURS"); val != "" {
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			return n
		}
	}
	return DefaultAttestationValidityHours
}

func getNonceExpiryMinutes() int {
	if val := os.Getenv("A2A_NONCE_EXPIRY_MINUTES"); val != "" {
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			return n
		}
	}
	return DefaultNonceExpiryMinutes
}

// A2AService handles A2A (Agent-to-Agent) protocol operations
type A2AService struct {
	cardRepo        *repository.A2AAgentCardRepository
	skillRepo       *repository.A2ASkillRepository
	taskRepo        *repository.A2ATaskRepository
	peerTrustRepo   *repository.A2APeerTrustRepository
	consentRepo     *repository.A2AConsentRepository
	trustScoreRepo  *repository.A2ATrustScoreRepository
	nonceRepo       domain.A2ARequestNonceRepository
	policyRepo      *repository.A2APolicyRepository
	attestationRepo *repository.A2AAgentAttestationRepository
	securityRepo    *repository.A2ASecuritySettingsRepository
	violationRepo   *repository.A2ASecurityViolationRepository
	agentRepo       *repository.AgentRepository
	// capabilityRepo is the agent_capabilities table. The capabilities the agent
	// card's AIM extension and the request verification result serve are the
	// agent's active grants, the same list an issued trust credential carries,
	// never the list the SDK reported at registration.
	capabilityRepo activeCapabilityReader
	keyVault       *crypto.KeyVault
	// cardAttestationKey signs agent card attestations and nothing else.
	cardAttestationKey *crypto.SigningKey
	httpClient         *http.Client
}

// NewA2AService creates a new A2A service
func NewA2AService(
	cardRepo *repository.A2AAgentCardRepository,
	skillRepo *repository.A2ASkillRepository,
	taskRepo *repository.A2ATaskRepository,
	peerTrustRepo *repository.A2APeerTrustRepository,
	consentRepo *repository.A2AConsentRepository,
	trustScoreRepo *repository.A2ATrustScoreRepository,
	nonceRepo *repository.A2ARequestNonceRepository,
	policyRepo *repository.A2APolicyRepository,
	attestationRepo *repository.A2AAgentAttestationRepository,
	securityRepo *repository.A2ASecuritySettingsRepository,
	violationRepo *repository.A2ASecurityViolationRepository,
	agentRepo *repository.AgentRepository,
	capabilityRepo activeCapabilityReader,
	keyVault *crypto.KeyVault,
	cardAttestationKey *crypto.SigningKey,
) *A2AService {
	return &A2AService{
		cardRepo:           cardRepo,
		skillRepo:          skillRepo,
		taskRepo:           taskRepo,
		peerTrustRepo:      peerTrustRepo,
		consentRepo:        consentRepo,
		trustScoreRepo:     trustScoreRepo,
		nonceRepo:          nonceRepo,
		policyRepo:         policyRepo,
		attestationRepo:    attestationRepo,
		securityRepo:       securityRepo,
		violationRepo:      violationRepo,
		agentRepo:          agentRepo,
		capabilityRepo:     capabilityRepo,
		keyVault:           keyVault,
		cardAttestationKey: cardAttestationKey,
		// SECURITY: The agent card URL is agent-supplied. The egress client follows no
		// redirect (a safe URL could redirect to an internal address such as the cloud
		// metadata endpoint) and checks the address of every connection it opens.
		httpClient: utils.NewEgressClient(30 * time.Second),
	}
}

// ============================================================================
// Agent Card Operations
// ============================================================================

// RegisterAgentCardRequest is the request to register an A2A agent card
type RegisterAgentCardRequest struct {
	AgentID  uuid.UUID       `json:"agentId"`
	CardURL  string          `json:"cardUrl"`
	CardData json.RawMessage `json:"cardData"`
}

// RegisterAgentCardResponse is the response after registering an agent card
type RegisterAgentCardResponse struct {
	CardID             uuid.UUID `json:"cardId"`
	AgentID            uuid.UUID `json:"agentId"`
	CardURL            string    `json:"cardUrl"`
	AttestationExpires time.Time `json:"attestationExpires"`
	Skills             []string  `json:"skills"`
}

// RegisterAgentCard registers an A2A agent card and creates AIM attestation.
// An agent whose status does not permit is refused with
// ErrAgentStatusNotPermitted before any card is fetched, attested or stored.
func (s *A2AService) RegisterAgentCard(ctx context.Context, req RegisterAgentCardRequest) (*RegisterAgentCardResponse, error) {
	// 1. Fetch the agent
	agent, err := s.agentRepo.GetByID(req.AgentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get agent: %w", err)
	}
	if agent == nil {
		return nil, fmt.Errorf("agent not found")
	}
	if err := agentStatusRefusal(agent); err != nil {
		return nil, err
	}

	// 2. Get card data: use provided cardData directly, or fetch from URL
	var cardData []byte
	if len(req.CardData) > 0 {
		cardData = []byte(req.CardData)
	} else {
		var fetchErr error
		cardData, fetchErr = s.fetchAgentCard(req.CardURL)
		if fetchErr != nil {
			return nil, fmt.Errorf("failed to fetch agent card: %w", fetchErr)
		}
	}

	// 3. Parse the card
	var parsedCard domain.A2AAgentCardParsed
	if err := json.Unmarshal(cardData, &parsedCard); err != nil {
		return nil, fmt.Errorf("failed to parse agent card: %w", err)
	}

	// 4. Calculate card hash
	cardHash := sha256.Sum256(cardData)
	cardHashStr := hex.EncodeToString(cardHash[:])

	// 5. Create attestation signature
	now := time.Now().UTC()
	attestation, err := s.createCardAttestation(agent, cardHashStr, now, now.Add(time.Duration(getAttestationValidityHours())*time.Hour))
	if err != nil {
		return nil, fmt.Errorf("failed to create attestation: %w", err)
	}

	// 6. Save the agent card
	cardURL := req.CardURL
	if cardURL == "" {
		cardURL = fmt.Sprintf("inline://%s", req.AgentID.String())
	}
	card := &domain.A2AAgentCard{
		ID:              uuid.New(),
		AgentID:         req.AgentID,
		CardURL:         cardURL,
		CardData:        cardData,
		CardHash:        cardHashStr,
		ProtocolVersion: parsedCard.Version,
		IsValid:         true,
		LastFetchedAt:   &now,
		FetchCount:      1,
	}
	attestation.applyTo(card)

	if err := s.cardRepo.Create(ctx, card); err != nil {
		return nil, fmt.Errorf("failed to save agent card: %w", err)
	}

	// 7. Parse and save skills
	skillIDs := make([]string, 0)
	for _, skillDef := range parsedCard.Skills {
		skill := &domain.A2ASkill{
			AgentID:     req.AgentID,
			SkillID:     skillDef.ID,
			Name:        skillDef.Name,
			Description: skillDef.Description,
			Tags:        skillDef.Tags,
			InputModes:  skillDef.InputModes,
			OutputModes: skillDef.OutputModes,
			Examples:    skillDef.Examples,
		}
		if err := s.skillRepo.Create(ctx, skill); err != nil {
			// Log but don't fail - skills can be updated later
			continue
		}
		skillIDs = append(skillIDs, skillDef.ID)
	}

	return &RegisterAgentCardResponse{
		CardID:             card.ID,
		AgentID:            card.AgentID,
		CardURL:            card.CardURL,
		AttestationExpires: attestation.expiresAt,
		Skills:             skillIDs,
	}, nil
}

// GetAgentCard retrieves the AIM-attested agent card
func (s *A2AService) GetAgentCard(ctx context.Context, agentID uuid.UUID) (*domain.A2AAgentCard, error) {
	return s.cardRepo.GetByAgentID(ctx, agentID)
}

// ListAgentCards returns valid agent cards belonging to orgID. SECURITY: orgID
// is required; without it any authenticated caller could page every tenant's
// agent cards off GET /api/v1/a2a/cards.
func (s *A2AService) ListAgentCards(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2AAgentCard, error) {
	return s.cardRepo.GetValidCards(ctx, orgID, limit, offset)
}

// GetEnhancedAgentCard returns the agent card with AIM extensions
// If no stored card exists, it dynamically builds one from the agent and its registered skills
func (s *A2AService) GetEnhancedAgentCard(ctx context.Context, agentID uuid.UUID) (*domain.A2AAgentCardParsed, error) {
	// Get the agent first - required for building the card
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil || agent == nil {
		return nil, fmt.Errorf("agent not found")
	}

	// Try to get stored card
	card, _ := s.cardRepo.GetByAgentID(ctx, agentID)

	var parsed domain.A2AAgentCardParsed

	if card != nil && len(card.CardData) > 0 {
		// Parse the stored card
		if err := json.Unmarshal(card.CardData, &parsed); err != nil {
			return nil, fmt.Errorf("failed to parse card data: %w", err)
		}
	} else {
		// Build card dynamically from agent and registered skills
		parsed = domain.A2AAgentCardParsed{
			Name:               agent.Name,
			Description:        agent.Description,
			URL:                fmt.Sprintf("/api/v1/a2a/agents/%s", agentID),
			Version:            "1.0.0",
			DefaultInputModes:  []string{"text"},
			DefaultOutputModes: []string{"text"},
		}

		// Get registered skills for this agent
		skills, _ := s.skillRepo.GetByAgentID(ctx, agentID)
		if len(skills) > 0 {
			parsed.Skills = make([]domain.A2ASkillDefinition, 0, len(skills))
			for _, skill := range skills {
				parsed.Skills = append(parsed.Skills, domain.A2ASkillDefinition{
					ID:          skill.SkillID,
					Name:        skill.Name,
					Description: skill.Description,
					Tags:        skill.Tags,
					InputModes:  skill.InputModes,
					OutputModes: skill.OutputModes,
				})
			}
		}
	}

	// Get A2A trust score
	trustScore, _ := s.trustScoreRepo.GetByAgentID(ctx, agentID)

	// The card serves the agent's active capability grants, the list an issued
	// trust credential carries. A failed read fails the card: the registration-time
	// list on the agent row is a declaration and is never served as capabilities.
	capabilities, _, err := activeCapabilityTokens(s.capabilityRepo, agentID)
	if err != nil {
		return nil, fmt.Errorf("failed to load capability grants: %w", err)
	}

	// Add AIM extension
	parsed.AIM = &domain.A2AAIMExtension{
		AgentID:      agentID,
		PublicKey:    stringValue(agent.PublicKey),
		TrustScore:   agent.TrustScore,
		Capabilities: capabilities,
	}

	parsed.AIM.Attestation = servedCardAttestation(card)

	if trustScore != nil {
		parsed.AIM.Behavior = &domain.A2ABehavior{
			TotalTasksCompleted: int64(trustScore.TasksCompleted),
			SuccessRate:         calculateSuccessRate(trustScore),
			AvgResponseTimeMs:   intValue(trustScore.AvgResponseTimeMs),
			LastActive:          timeValue(trustScore.ComputedAt),
		}
	}

	return &parsed, nil
}

// RefreshAttestation refreshes the attestation for an agent card. An agent
// whose status does not permit is refused with ErrAgentStatusNotPermitted and
// its card row is left as it was.
func (s *A2AService) RefreshAttestation(ctx context.Context, agentID uuid.UUID) (*domain.A2AAgentCard, error) {
	// Get existing card
	card, err := s.cardRepo.GetByAgentID(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if card == nil {
		return nil, fmt.Errorf("agent card not found")
	}

	// Get agent
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil || agent == nil {
		return nil, fmt.Errorf("agent not found")
	}
	if err := agentStatusRefusal(agent); err != nil {
		return nil, err
	}

	// Create new attestation. card.CardHash is the hash of the registered card bytes;
	// card.CardData has been through JSONB and no longer hashes to it.
	now := time.Now().UTC()
	attestation, err := s.createCardAttestation(agent, card.CardHash, now, now.Add(time.Duration(getAttestationValidityHours())*time.Hour))
	if err != nil {
		return nil, fmt.Errorf("failed to create attestation: %w", err)
	}

	// Update card
	attestation.applyTo(card)

	if err := s.cardRepo.Update(ctx, card); err != nil {
		return nil, fmt.Errorf("failed to update card: %w", err)
	}

	return card, nil
}

// ============================================================================
// Request Signing & Verification
// ============================================================================

// ErrAgentNoServerSigningKey is returned by SignA2ARequest for an agent whose
// private key the server does not hold: an agent that registered its own
// public key signs with the private key it kept.
var ErrAgentNoServerSigningKey = errors.New("the agent has no server-held signing key")

// SignA2ARequest signs an A2A request with the private key the server holds
// for the agent. It reads the agent and never writes it: an agent with no
// server-held private key is refused with ErrAgentNoServerSigningKey, and no
// key is generated or stored for it. An agent whose status does not permit is
// refused with ErrAgentStatusNotPermitted before its key is read or opened.
// It writes nothing to the request-nonce table either: the nonce it makes is
// unused until VerifyA2ARequest accepts the request and records it.
func (s *A2AService) SignA2ARequest(
	ctx context.Context,
	agentID uuid.UUID,
	method, path string,
	body []byte,
) (*domain.A2ARequestSignature, error) {
	// Get agent with private key
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil || agent == nil {
		return nil, fmt.Errorf("agent not found")
	}
	if err := agentStatusRefusal(agent); err != nil {
		return nil, err
	}

	if agent.EncryptedPrivateKey == nil || *agent.EncryptedPrivateKey == "" {
		return nil, ErrAgentNoServerSigningKey
	}

	// Decrypt private key
	privateKeyB64, err := s.keyVault.DecryptPrivateKey(agent.ID, *agent.EncryptedPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt private key: %w", err)
	}
	privateKey, err := base64.StdEncoding.DecodeString(privateKeyB64)
	if err != nil {
		return nil, fmt.Errorf("failed to decode private key: %w", err)
	}

	// Generate nonce
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}
	nonce := hex.EncodeToString(nonceBytes)

	// Create timestamp
	timestamp := time.Now().UTC().Unix()

	// Create canonical request
	bodyHash := sha256.Sum256(body)
	canonical := fmt.Sprintf("%s\n%s\n%d\n%s\n%s",
		method,
		path,
		timestamp,
		nonce,
		hex.EncodeToString(bodyHash[:]),
	)
	canonicalHash := sha256.Sum256([]byte(canonical))

	// Sign
	signature := ed25519.Sign(privateKey, canonicalHash[:])
	signatureB64 := base64.StdEncoding.EncodeToString(signature)

	// The nonce is not recorded here. A nonce is marked used by the party
	// that accepts a request, in VerifyA2ARequest, never by the party that
	// makes it: a nonce recorded at signing is refused as used the first time
	// the request is verified.
	return &domain.A2ARequestSignature{
		AgentID:   agentID,
		Timestamp: timestamp,
		Nonce:     nonce,
		Signature: signatureB64,
	}, nil
}

// VerifyA2ARequestRequest is the request to verify an A2A request signature
type VerifyA2ARequestRequest struct {
	AgentID     uuid.UUID `json:"agentId"`
	Timestamp   int64     `json:"timestamp"`
	Nonce       string    `json:"nonce"`
	Signature   string    `json:"signature"`
	RequestHash string    `json:"requestHash"`
}

// a2aDecoyVerify spends the signature verification a known agent's invalid signature
// costs, for a refusal that has no key to verify against, so the time a refusal takes
// does not tell a caller holding only an agent id whether that agent exists. A signature
// or hash that does not decode is refused before verification for every agent, so it
// verifies nothing here either.
func a2aDecoyVerify(req VerifyA2ARequestRequest) {
	signature, err := base64.StdEncoding.DecodeString(req.Signature)
	if err != nil {
		return
	}
	requestHash, err := hex.DecodeString(req.RequestHash)
	if err != nil {
		return
	}
	agentauth.DecoyVerifyEd25519(requestHash, signature)
}

// VerifyA2ARequest verifies an incoming A2A request signature. A result that is
// not valid is a verdict on the request. A read that fails (the nonce table, the
// agent row, the agent's grants), or a nonce that cannot be recorded, is
// returned as an error instead: it says nothing about the request, and the
// caller must not report it as an authentication failure. A nonce no request
// may carry is returned as ErrInvalidA2ANonce before anything is read.
func (s *A2AService) VerifyA2ARequest(
	ctx context.Context,
	req VerifyA2ARequestRequest,
) (*domain.A2ASignatureVerificationResult, error) {
	if !validA2ANonce(req.Nonce) {
		return nil, ErrInvalidA2ANonce
	}

	result := &domain.A2ASignatureVerificationResult{
		Valid: false,
	}

	// 1. Check timestamp is within tolerance
	now := time.Now().UTC().Unix()
	tolerance := int64(DefaultSignatureTimestampToleranceSeconds)
	if req.Timestamp < now-tolerance || req.Timestamp > now+tolerance {
		result.Error = "timestamp outside tolerance window"
		return result, nil
	}

	// 2. Check nonce hasn't been used (replay protection)
	nonceExists, err := s.nonceRepo.Exists(ctx, req.Nonce)
	if err != nil {
		return nil, err
	}
	if nonceExists {
		result.Error = "nonce already used (replay attack)"
		return result, nil
	}

	// 3. Get the agent. Only an agent that is not stored is a verdict; a read
	// that failed is returned as an error, as a failed nonce read is.
	agent, err := s.agentRepo.GetByID(req.AgentID)
	if err != nil && !errors.Is(err, repository.ErrAgentNotFound) {
		return nil, fmt.Errorf("failed to load agent: %w", err)
	}
	if agent == nil {
		a2aDecoyVerify(req)
		result.Error = "agent not found"
		return result, nil
	}

	if agent.PublicKey == nil || *agent.PublicKey == "" {
		a2aDecoyVerify(req)
		result.Error = "agent has no public key"
		return result, nil
	}

	// 4. Parse and verify signature
	publicKey, err := base64.StdEncoding.DecodeString(*agent.PublicKey)
	if err != nil || !ed25519key.Acceptable(publicKey) {
		a2aDecoyVerify(req)
		result.Error = "invalid public key format"
		return result, nil
	}

	signature, err := base64.StdEncoding.DecodeString(req.Signature)
	if err != nil {
		result.Error = "invalid signature format"
		return result, nil
	}

	// The request hash is what the agent signed, and with the agent it is what
	// a verified request is marked by. It is 1 to MaxA2ARequestHashBytes
	// bytes in hex; the mark holds it in one spelling, lowercase.
	requestHashBytes, err := hex.DecodeString(req.RequestHash)
	if err != nil || len(requestHashBytes) == 0 || len(requestHashBytes) > MaxA2ARequestHashBytes {
		result.Error = "invalid request hash format"
		return result, nil
	}
	requestHash := hex.EncodeToString(requestHashBytes)

	if !ed25519.Verify(publicKey, requestHashBytes, signature) {
		result.Error = "signature verification failed"
		return result, nil
	}

	// SECURITY: an agent in hybrid mode is authenticated only by an Ed25519 and an
	// ML-DSA signature together, and this request carries an Ed25519 signature
	// alone. Read after the signature verified and before the status, as in the
	// agent-signature middlewares, with the words and reasonCode of
	// Ed25519AgentMiddleware's refusal.
	if agent.HybridModeEnabled {
		result.Error = a2aHybridRequiredMessage
		result.ReasonCode = agentauth.HybridRequiredReason
		return result, nil
	}

	// A suspended or revoked agent is not permitted to authenticate, so a request
	// it signed is not valid. The same allow-list the auth middlewares apply, so
	// an unrecognised status is refused too. Checked once the signature has
	// verified, so only a request signed with the agent's key learns its status.
	if !domain.AgentStatusPermitsAuth(agent.Status) {
		result.Error = domain.AgentStatusDeniedMessage(agent.Status)
		return result, nil
	}

	// The result serves the agent's active capability grants, the list an issued
	// trust credential carries. Read before the nonce is spent so a failed read
	// does not burn the caller's nonce, and fail closed: the registration-time
	// list on the agent row is never served as capabilities.
	capabilities, _, err := activeCapabilityTokens(s.capabilityRepo, req.AgentID)
	if err != nil {
		return nil, fmt.Errorf("failed to load capability grants: %w", err)
	}

	// 5. Record the request to prevent replay. The signature covers the
	// request hash and nothing else: the nonce and the timestamp are stated by
	// the caller, so the same signature could be sent again with another
	// nonce. The mark is therefore keyed on the agent and the request hash,
	// and written with the nonce in one statement. A request is valid only
	// once that is recorded. A request hash that already verified for the
	// agent is refused as a replay, whatever its nonce; a nonce recorded
	// since the check in step 2 was used by another request in the meantime
	// and is refused as step 2 refuses it. Any other failed write says
	// nothing about the request and is returned as an error.
	nonceRecord := &domain.A2ARequestNonce{
		Nonce:       req.Nonce,
		AgentID:     req.AgentID,
		UsedAt:      time.Now().UTC(),
		ExpiresAt:   time.Now().UTC().Add(time.Duration(getNonceExpiryMinutes()) * time.Minute),
		RequestHash: requestHash,
	}
	if err := s.nonceRepo.CreateVerified(ctx, nonceRecord); err != nil {
		if errors.Is(err, repository.ErrA2ARequestHashVerified) {
			result.Error = A2ARequestAlreadyVerifiedMessage
			return result, nil
		}
		if errors.Is(err, repository.ErrA2ANonceExists) {
			result.Error = "nonce already used (replay attack)"
			return result, nil
		}
		return nil, fmt.Errorf("failed to record nonce: %w", err)
	}

	// 6. Check agent card attestation
	card, _ := s.cardRepo.GetByAgentID(ctx, req.AgentID)
	attestationValid := cardAttestationCurrent(card, time.Now().UTC())

	// 7. Return success
	result.Valid = true
	result.AgentID = agent.ID
	result.AgentName = agent.Name
	result.TrustScore = agent.TrustScore
	result.Capabilities = capabilities
	result.AttestationValid = attestationValid

	return result, nil
}

// validA2ANonce reports whether nonce can be recorded in a2a_request_nonces:
// at least one and at most MaxA2ANonceLength characters, counted as Postgres
// counts a VARCHAR, of UTF-8 text without the NUL character Postgres refuses.
// A nonce that starts with domain.A2AVerifiedRequestMarkPrefix is refused:
// that prefix is kept for the rows that mark a verified request.
func validA2ANonce(nonce string) bool {
	return nonce != "" &&
		!strings.HasPrefix(nonce, domain.A2AVerifiedRequestMarkPrefix) &&
		utf8.ValidString(nonce) &&
		!strings.ContainsRune(nonce, 0) &&
		utf8.RuneCountInString(nonce) <= MaxA2ANonceLength
}

// cardAttestationCurrent reports whether card is valid and carries an
// attestation whose expiry is after now. An attestation without an expiry is
// not current.
func cardAttestationCurrent(card *domain.A2AAgentCard, now time.Time) bool {
	return card != nil &&
		card.IsValid &&
		card.AttestationExpiresAt != nil &&
		card.AttestationExpiresAt.After(now)
}

// ============================================================================
// Trust Score Operations
// ============================================================================

// GetA2ATrustScore returns the A2A-specific trust score for an agent
func (s *A2AService) GetA2ATrustScore(ctx context.Context, agentID uuid.UUID) (*domain.A2ATrustScore, error) {
	score, err := s.trustScoreRepo.GetByAgentID(ctx, agentID)
	if err != nil || score == nil {
		return score, err
	}
	score.ScoreStatus = domain.A2AScoreStatusOf(score.A2ATrustScore)
	return score, nil
}

// GetPeerTrustScore returns the trust score between two agents
func (s *A2AService) GetPeerTrustScore(ctx context.Context, agentID, peerID uuid.UUID) (*domain.A2APeerTrust, error) {
	return s.peerTrustRepo.GetByPeer(ctx, agentID, peerID)
}

// ListPeerTrusts returns all peer trust relationships for an agent
func (s *A2AService) ListPeerTrusts(ctx context.Context, agentID uuid.UUID) ([]*domain.A2APeerTrust, error) {
	return s.peerTrustRepo.GetByAgentID(ctx, agentID)
}

// ComputeA2ATrustScore computes and stores the A2A trust score for an agent
func (s *A2AService) ComputeA2ATrustScore(ctx context.Context, agentID uuid.UUID) (*domain.A2ATrustScore, error) {
	// Verify agent exists before attempting to upsert (FK constraint on a2a_trust_scores)
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil || agent == nil {
		return nil, fmt.Errorf("agent %s not found", agentID)
	}

	// Get existing score or create new
	score, err := s.trustScoreRepo.GetByAgentID(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if score == nil {
		score = &domain.A2ATrustScore{AgentID: agentID}
	}

	// Calculate peer trust average
	peerAvg, err := s.peerTrustRepo.ComputeAveragePeerTrust(ctx, agentID)
	if err != nil {
		peerAvg = 0
	}
	score.PeerTrustAverage = &peerAvg

	// Count unique peers
	peers, err := s.peerTrustRepo.GetByAgentID(ctx, agentID)
	if err == nil {
		score.UniquePeersCount = len(peers)
	}

	// Compute overall A2A trust score
	score.A2ATrustScore = composeA2ATrustScore(score, peerAvg)
	score.ScoreStatus = domain.A2AScoreStatusOf(score.A2ATrustScore)
	now := time.Now().UTC()
	score.ComputedAt = &now

	// Save
	if err := s.trustScoreRepo.Upsert(ctx, score); err != nil {
		return nil, fmt.Errorf("failed to save trust score: %w", err)
	}

	return score, nil
}

// ============================================================================
// Task Logging
// ============================================================================

// ListA2ATasks returns paginated A2A tasks with optional filters
func (s *A2AService) ListA2ATasks(ctx context.Context, callerOrgID uuid.UUID, agentID *uuid.UUID, state string, limit, offset int) ([]*domain.A2ATask, int, error) {
	return s.taskRepo.ListTasks(ctx, callerOrgID, agentID, state, limit, offset)
}

// LogA2ATaskRequest is the request to log an A2A task
type LogA2ATaskRequest struct {
	ExternalTaskID string    `json:"externalTaskId"`
	ContextID      string    `json:"contextId"`
	ClientAgentID  uuid.UUID `json:"clientAgentId"`
	RemoteAgentID  uuid.UUID `json:"remoteAgentId"`
	SkillID        string    `json:"skillId"`
}

// LogA2ATask logs an A2A task for audit trail
func (s *A2AService) LogA2ATask(ctx context.Context, req LogA2ATaskRequest) (*domain.A2ATask, error) {
	// Get trust scores at time of task
	var clientTrust, remoteTrust *float64
	if clientScore, _ := s.trustScoreRepo.GetByAgentID(ctx, req.ClientAgentID); clientScore != nil {
		clientTrust = clientScore.A2ATrustScore
	}
	if remoteScore, _ := s.trustScoreRepo.GetByAgentID(ctx, req.RemoteAgentID); remoteScore != nil {
		remoteTrust = remoteScore.A2ATrustScore
	}

	task := &domain.A2ATask{
		ExternalTaskID:           req.ExternalTaskID,
		ContextID:                req.ContextID,
		ClientAgentID:            req.ClientAgentID,
		RemoteAgentID:            req.RemoteAgentID,
		SkillID:                  req.SkillID,
		State:                    domain.A2ATaskStateSubmitted,
		ClientTrustScoreSnapshot: clientTrust,
		RemoteTrustScoreSnapshot: remoteTrust,
	}

	if err := s.taskRepo.Create(ctx, task); err != nil {
		return nil, fmt.Errorf("failed to log task: %w", err)
	}

	return task, nil
}

// GetA2ATask loads an A2A task by ID. Returns nil + nil when not found.
// This accessor exists so the HTTP layer can run a LoadOwnedViaAgent
// tenant-ownership check (via the task's ClientAgentID) before
// UpdateA2ATaskState (audit doc A3d-vii.b).
func (s *A2AService) GetA2ATask(ctx context.Context, taskID uuid.UUID) (*domain.A2ATask, error) {
	return s.taskRepo.GetByID(ctx, taskID)
}

// ErrA2ATaskStateFinal refuses a state report for a task that has already
// reached a final state other than the one reported. A final state is kept.
var ErrA2ATaskStateFinal = errors.New("the task has already reached a final state")

// ErrA2ATaskStateMoveNotAllowed refuses a state report for a task that is not
// final and cannot move from its stored state to the one reported.
var ErrA2ATaskStateMoveNotAllowed = errors.New("the task cannot move from its stored state to the reported one")

// maxA2ATaskMoveAttempts bounds how often one report is judged again because
// another report moved the task between its read and its write.
const maxA2ATaskMoveAttempts = 5

// UpdateA2ATaskState records the state the task's client reports.
//
// The moves a task may make are domain.A2ATaskState.CanMoveTo. A report of the
// stored state is a success that writes nothing and counts nothing. A report
// the stored state has no move to is refused and writes nothing: with
// ErrA2ATaskStateFinal when the stored state is final, and with
// ErrA2ATaskStateMoveNotAllowed when it is not.
//
// A task counts once, at its move into a final state, in the transaction that
// stores the state. COMPLETED adds to a completed count; FAILED and CANCELLED
// add to a failed count. It counts for the client agent: on its task counters
// and on its peer row for the remote agent. When the remote agent belongs to
// another organization, it also counts on the remote agent's row in
// a2a_cross_org_task_reports, which no score and no agent card reads. The
// remote agent's own counters and peer rows are not written: they are the
// remote side's to report. A count that cannot be written fails the report and
// leaves the task where it was, so the report can be sent again.
func (s *A2AService) UpdateA2ATaskState(
	ctx context.Context,
	taskID uuid.UUID,
	state domain.A2ATaskState,
	errorCode, errorMessage string,
) error {
	for attempt := 0; attempt < maxA2ATaskMoveAttempts; attempt++ {
		task, err := s.taskRepo.GetByID(ctx, taskID)
		if err != nil {
			return err
		}
		if task == nil {
			return fmt.Errorf("task not found")
		}

		from := task.State
		if from == state {
			return nil
		}
		if !from.CanMoveTo(state) {
			if from.IsFinal() {
				return ErrA2ATaskStateFinal
			}
			return ErrA2ATaskStateMoveNotAllowed
		}

		now := time.Now().UTC()
		task.State = state
		task.ErrorCode = errorCode
		task.ErrorMessage = errorMessage
		switch {
		case state == domain.A2ATaskStateWorking:
			task.StartedAt = &now
		case state.IsFinal():
			task.CompletedAt = &now
			if task.StartedAt != nil {
				task.DurationMs = int(now.Sub(*task.StartedAt).Milliseconds())
			}
		}

		// The statement names the state read above. When it changes no row,
		// another report moved the task after the read, and this one is
		// judged again from the state stored now.
		moved, err := s.taskRepo.MoveState(ctx, task, from)
		if err != nil {
			return fmt.Errorf("a2a task %s was not moved from %s to %s: %w", taskID, from, state, err)
		}
		if moved {
			return nil
		}
	}
	return fmt.Errorf("a2a task %s was moved by another report at each of %d attempts to store %s", taskID, maxA2ATaskMoveAttempts, state)
}

// ============================================================================
// Consent Management
// ============================================================================

// RecordConsentRequest is the request to record user consent
type RecordConsentRequest struct {
	UserID           string     `json:"userId"`
	OrganizationID   *uuid.UUID `json:"organizationId"`
	GrantorAgentID   uuid.UUID  `json:"grantorAgentId"`
	RecipientAgentID uuid.UUID  `json:"recipientAgentId"`
	Scope            []string   `json:"scope"`
	Purpose          string     `json:"purpose"`
	DataTypes        []string   `json:"dataTypes"`
	ExpiresInHours   int        `json:"expiresInHours"`
	ConsentMethod    string     `json:"consentMethod"`
	Evidence         string     `json:"evidence"`
	IPAddress        string     `json:"ipAddress"`
	UserAgent        string     `json:"userAgent"`
}

// RecordConsent records user consent for cross-agent data sharing
func (s *A2AService) RecordConsent(ctx context.Context, req RecordConsentRequest) (*domain.A2AConsentRecord, error) {
	// SECURITY: the caller must own the grantor. This is the check that makes
	// organization_id mean anything.
	//
	// The handler stamps organization_id from the caller's authenticated org,
	// but both agent IDs come straight off the request body and the only
	// constraint on them is a foreign key to agents(id) — which requires a real
	// agent, not one of yours. So without this check a caller could name any
	// organization's agent as grantor and have the row stamped with their own
	// org, and organization_id would diverge from the grantor's org on every
	// such write. Migration 097 asserts that ownership model when it backfills
	// organization_id from the grantor's agent, but that is a one-time backfill
	// of legacy NULL rows, not an enforced invariant. This is the enforcement.
	//
	// It lives at the service layer rather than the handler so the next caller
	// of RecordConsent inherits it. A handler-only check protects one route.
	if req.OrganizationID == nil || *req.OrganizationID == uuid.Nil {
		return nil, ErrConsentGrantorNotOwned
	}
	// GetByIDs rather than GetByID, because the org predicate belongs in the
	// query. GetByID would need the caller to compare organization_id after the
	// fact, and it reports a missing agent as an untyped "agent not found"
	// error — so a nonexistent grantor and a foreign one would come back
	// distinguishable, which is the enumeration oracle this check exists to
	// close. Here both are simply an empty result.
	owned, err := s.agentRepo.GetByIDs(ctx, *req.OrganizationID, []uuid.UUID{req.GrantorAgentID})
	if err != nil {
		return nil, fmt.Errorf("failed to verify consent grantor: %w", err)
	}
	if len(owned) == 0 {
		return nil, ErrConsentGrantorNotOwned
	}

	// The RECIPIENT is deliberately not checked. Naming another organization's
	// agent as recipient is what cross-agent consent is for.

	var expiresAt *time.Time
	if req.ExpiresInHours > 0 {
		t := time.Now().UTC().Add(time.Duration(req.ExpiresInHours) * time.Hour)
		expiresAt = &t
	}

	consent := &domain.A2AConsentRecord{
		UserID:           req.UserID,
		OrganizationID:   req.OrganizationID,
		GrantorAgentID:   req.GrantorAgentID,
		RecipientAgentID: req.RecipientAgentID,
		Scope:            req.Scope,
		Purpose:          req.Purpose,
		DataTypes:        req.DataTypes,
		ExpiresAt:        expiresAt,
		ConsentMethod:    domain.A2AConsentMethod(req.ConsentMethod),
		Evidence:         req.Evidence,
		UserAgent:        req.UserAgent,
	}

	if req.IPAddress != "" {
		consent.IPAddress = parseIPAddress(req.IPAddress)
	}

	if err := s.consentRepo.Create(ctx, consent); err != nil {
		return nil, fmt.Errorf("failed to record consent: %w", err)
	}

	return consent, nil
}

// CheckConsent reports whether callerOrgID holds consent for a specific scope.
// SECURITY: callerOrgID is required; see the repository method for why the
// unscoped form was a cross-tenant oracle over user_id.
func (s *A2AService) CheckConsent(
	ctx context.Context,
	callerOrgID uuid.UUID,
	userID string,
	grantorAgentID, recipientAgentID uuid.UUID,
	scope string,
) (bool, error) {
	return s.consentRepo.CheckConsent(ctx, callerOrgID, userID, grantorAgentID, recipientAgentID, scope)
}

// RevokeConsent revokes a consent record
func (s *A2AService) RevokeConsent(ctx context.Context, consentID uuid.UUID, reason string) error {
	return s.consentRepo.Revoke(ctx, consentID, reason)
}

// GetConsent loads a consent record by ID. Returns nil + nil when not
// found. This accessor exists so the HTTP layer can run a LoadOwned
// tenant-ownership check before RevokeConsent (audit doc A3d-vii.b).
func (s *A2AService) GetConsent(ctx context.Context, consentID uuid.UUID) (*domain.A2AConsentRecord, error) {
	return s.consentRepo.GetByID(ctx, consentID)
}

// ListUserConsents lists all consent records for a user
// ListUserConsents lists consent records for a userID that belong to
// the caller's organization. SECURITY (A3c #42): orgID is required;
// without it, any authenticated caller could enumerate consents across
// tenants by walking userIDs.
func (s *A2AService) ListUserConsents(ctx context.Context, userID string, orgID uuid.UUID, includeRevoked bool) ([]*domain.A2AConsentRecord, error) {
	return s.consentRepo.ListByUser(ctx, userID, orgID, includeRevoked)
}

// ListAllConsents lists consent records belonging to orgID. SECURITY: orgID is
// required; without it any authenticated caller could page every tenant's
// consent records off GET /api/v1/a2a/consents.
func (s *A2AService) ListAllConsents(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2AConsentRecord, int, error) {
	return s.consentRepo.ListAll(ctx, orgID, limit, offset)
}

// ListAllTrustScores lists A2A trust scores for agents in orgID. SECURITY:
// orgID is required; see ListAllConsents.
// composeA2ATrustScore folds the recorded task, peer and response figures into
// the composite, or returns nil when there is nothing to measure.
//
// Formula: 0.4 * success_rate + 0.3 * peer_trust + 0.2 * response_quality + 0.1 * account_age.
// An agent with no completed or failed task is UNSCORED: the first term has
// nothing to measure, and a default in its place once made a no-data agent
// (0.5 + 0.1 + 0.1 = 0.7) outrank an agent with a perfect task record (0.6).
// Data that was never measured contributes nothing: no neutral credit for a
// missing response time.
func composeA2ATrustScore(score *domain.A2ATrustScore, peerAvg float64) *float64 {
	total := score.TasksCompleted + score.TasksFailed
	if total <= 0 {
		return nil
	}

	// Success rate component (40%)
	a2aScore := 0.4 * (float64(score.TasksCompleted) / float64(total))

	// Peer trust component (30%)
	a2aScore += 0.3 * peerAvg

	// Response quality component (20%) - based on response time; nothing when unmeasured
	if score.AvgResponseTimeMs != nil {
		// Lower response time = better score. Cap at 5000ms
		responseScore := 1.0 - float64(*score.AvgResponseTimeMs)/5000.0
		if responseScore < 0 {
			responseScore = 0
		}
		a2aScore += 0.2 * responseScore
	}

	// Account age component (10%) - would need agent creation time
	a2aScore += 0.1 // Assume established

	return &a2aScore
}

func (s *A2AService) ListAllTrustScores(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2ATrustScore, int, error) {
	return s.trustScoreRepo.ListAll(ctx, orgID, limit, offset)
}

// ============================================================================
// Policy Evaluation
// ============================================================================

// EvaluateA2APolicyRequest is the request to evaluate A2A policies
type EvaluateA2APolicyRequest struct {
	Event          string    `json:"event"` // task.create, task.received, etc.
	ClientAgentID  uuid.UUID `json:"clientAgentId"`
	RemoteAgentID  uuid.UUID `json:"remoteAgentId"`
	SkillID        string    `json:"skillId"`
	OrganizationID uuid.UUID `json:"organizationId"`
}

// EvaluateA2APolicy evaluates A2A policies for a given action
func (s *A2AService) EvaluateA2APolicy(ctx context.Context, req EvaluateA2APolicyRequest) (*domain.A2APolicyDecision, error) {
	// Get active policies for the organization
	policies, err := s.policyRepo.GetActivePolicies(ctx, req.OrganizationID)
	if err != nil {
		return nil, fmt.Errorf("failed to get policies: %w", err)
	}

	// If no policies, default allow
	if len(policies) == 0 {
		return &domain.A2APolicyDecision{
			Decision:          "ALLOW",
			PoliciesEvaluated: []string{},
			EvaluatedAt:       time.Now().UTC(),
		}, nil
	}

	// Get agent trust scores for policy evaluation. A score is read only for an
	// agent of the organization whose policies are evaluated: another
	// organization's agent is answered as an agent with no score, as an id with no
	// agent is, so neither the decision nor its reason tells the caller anything
	// about it. The lookup's query names the organization (GetByIDs), so the two
	// cases are one empty result.
	owned, err := s.agentRepo.GetByIDs(ctx, req.OrganizationID, []uuid.UUID{req.ClientAgentID, req.RemoteAgentID})
	if err != nil {
		return nil, fmt.Errorf("failed to read the agents: %w", err)
	}
	inOrganization := make(map[uuid.UUID]bool, len(owned))
	for _, agent := range owned {
		inOrganization[agent.ID] = true
	}
	var clientTrust, remoteTrust float64
	if inOrganization[req.ClientAgentID] {
		if clientScore, _ := s.trustScoreRepo.GetByAgentID(ctx, req.ClientAgentID); clientScore != nil && clientScore.A2ATrustScore != nil {
			clientTrust = *clientScore.A2ATrustScore
		}
	}
	if inOrganization[req.RemoteAgentID] {
		if remoteScore, _ := s.trustScoreRepo.GetByAgentID(ctx, req.RemoteAgentID); remoteScore != nil && remoteScore.A2ATrustScore != nil {
			remoteTrust = *remoteScore.A2ATrustScore
		}
	}

	// Evaluate policies (simplified - in production would use CEL or OPA)
	evaluatedPolicies := make([]string, 0)
	for _, policy := range policies {
		evaluatedPolicies = append(evaluatedPolicies, policy.Name)

		// Check if policy applies to this agent/skill
		if !policyApplies(policy, req.ClientAgentID.String(), req.SkillID) {
			continue
		}

		// Basic trust score check (would be more complex with CEL)
		minTrust := getMinTrustScoreForA2A()
		if clientTrust < minTrust || remoteTrust < minTrust {
			return &domain.A2APolicyDecision{
				Decision:          "DENY",
				PoliciesEvaluated: evaluatedPolicies,
				Reason:            fmt.Sprintf("Trust score below threshold (client: %.2f, remote: %.2f, required: %.2f)", clientTrust, remoteTrust, minTrust),
				EvaluatedAt:       time.Now().UTC(),
			}, nil
		}
	}

	return &domain.A2APolicyDecision{
		Decision:          "ALLOW",
		PoliciesEvaluated: evaluatedPolicies,
		EvaluatedAt:       time.Now().UTC(),
	}, nil
}

// ============================================================================
// Skill Operations
// ============================================================================

// RegisterSkill registers a skill directly for an agent
func (s *A2AService) RegisterSkill(ctx context.Context, skill *domain.A2ASkill) error {
	// Check if agent exists
	agent, err := s.agentRepo.GetByID(skill.AgentID)
	if err != nil || agent == nil {
		return fmt.Errorf("agent not found")
	}

	// Check if skill already exists
	existing, _ := s.skillRepo.GetBySkillID(ctx, skill.AgentID, skill.SkillID)
	if existing != nil {
		// Update existing skill
		existing.Name = skill.Name
		existing.Description = skill.Description
		existing.Tags = skill.Tags
		existing.InputModes = skill.InputModes
		existing.OutputModes = skill.OutputModes
		existing.Examples = skill.Examples
		return s.skillRepo.Update(ctx, existing)
	}

	// Create new skill
	return s.skillRepo.Create(ctx, skill)
}

// ErrA2ASkillNotFound is DeleteSkill's answer for a skill the caller cannot
// delete: one that does not exist, one of an agent of another organization and
// one of another agent. The three are one error, so a caller cannot tell which
// it met.
var ErrA2ASkillNotFound = errors.New("a2a skill not found")

// DeleteSkill deletes the stored skill skillID, the id an agent's skills are
// listed with, for a caller of orgID. agentID is the calling
// agent when the caller is an agent credential, which deletes only its own
// skills; uuid.Nil is a user, who deletes a skill of any agent of orgID. The
// ownership is checked by the statement that deletes, and a skill outside it
// is left as it is and answered ErrA2ASkillNotFound.
//
// Only the row of a2a_skills is deleted: the skill is no longer listed, found
// by search or routed to by intent. The stored agent card document and the
// attestations made of the skill are not changed.
func (s *A2AService) DeleteSkill(ctx context.Context, skillID, orgID, agentID uuid.UUID) error {
	deleted, err := s.skillRepo.DeleteOwned(ctx, skillID, orgID, agentID)
	if err != nil {
		return err
	}
	if !deleted {
		return ErrA2ASkillNotFound
	}
	return nil
}

// GetAgentSkills returns all skills for an agent
func (s *A2AService) GetAgentSkills(ctx context.Context, agentID uuid.UUID) ([]*domain.A2ASkill, error) {
	return s.skillRepo.GetByAgentID(ctx, agentID)
}

// SearchSkills searches for skills across all agents
func (s *A2AService) SearchSkills(ctx context.Context, query string, limit int) ([]*domain.A2ASkill, error) {
	return s.skillRepo.Search(ctx, query, limit)
}

// IncrementSkillUsage updates skill usage statistics
func (s *A2AService) IncrementSkillUsage(ctx context.Context, skillID uuid.UUID, success bool, durationMs int) error {
	return s.skillRepo.IncrementUsage(ctx, skillID, success, durationMs)
}

// ============================================================================
// Intent-Based Discovery
// ============================================================================

// RouteByIntent finds the best agent for a given intent using FTS
func (s *A2AService) RouteByIntent(ctx context.Context, intent string, minTrustScore float64) (*domain.RouteIntentResponse, error) {
	// Search for agents matching the intent
	agents, err := s.skillRepo.SearchByIntent(ctx, intent, minTrustScore, 10)
	if err != nil {
		return nil, fmt.Errorf("failed to search by intent: %w", err)
	}

	if len(agents) == 0 {
		return &domain.RouteIntentResponse{
			Agent:        nil,
			Alternatives: 0,
		}, nil
	}

	// Best match is first (sorted by relevance * trust)
	return &domain.RouteIntentResponse{
		Agent:        agents[0],
		Alternatives: len(agents) - 1,
	}, nil
}

// CapableOf returns all agents capable of a given intent
func (s *A2AService) CapableOf(ctx context.Context, intent string, minTrustScore float64, limit int) ([]*domain.RoutedAgent, error) {
	return s.skillRepo.SearchByIntent(ctx, intent, minTrustScore, limit)
}

// ============================================================================
// Agent-to-Agent Attestation (Multi-Agent Consensus)
// ============================================================================

// Consensus thresholds
const (
	DefaultMinAgentsForA2AConsensus  = 3
	DefaultMinOwnersForA2AConsensus  = 2
	MinA2AConfidenceForVerification  = 60.0
	DefaultMinTrustForA2AAttestation = 0.30
	DefaultAttestationValidityDays   = 30
)

// AutoAttestAfterTask creates attestation after successful A2A task
// It has no caller and stays unwired: COMPLETED is the client's own report, not evidence of the remote agent's skill.
func (s *A2AService) AutoAttestAfterTask(ctx context.Context, task *domain.A2ATask) error {
	if task.State != domain.A2ATaskStateCompleted {
		return nil // Only attest successful tasks
	}

	// Check if client agent can attest (trust score threshold)
	clientAgent, err := s.agentRepo.GetByID(task.ClientAgentID)
	if err != nil || clientAgent == nil {
		return nil
	}
	if !domain.AgentStatusPermitsAuth(clientAgent.Status) {
		return nil // An agent whose status does not permit attests nothing
	}
	if clientAgent.TrustScore < DefaultMinTrustForA2AAttestation {
		return nil // Low trust agents can't attest
	}

	// The remote agent is attested only when its row is read and its status
	// permits: a row that cannot be read means no attestation.
	remoteAgent, err := s.agentRepo.GetByID(task.RemoteAgentID)
	if err != nil {
		log.Printf("a2a: no attestation after task %s: remote agent %s could not be read: %v", task.ID, task.RemoteAgentID, err)
		return nil
	}
	if remoteAgent == nil || !domain.AgentStatusPermitsAuth(remoteAgent.Status) {
		return nil
	}

	// Create attestation
	attestation := &domain.A2AAgentAttestation{
		AttestingAgentID:   task.ClientAgentID,
		AttestedAgentID:    task.RemoteAgentID,
		SkillID:            task.SkillID,
		TaskID:             &task.ID,
		TaskCompleted:      true,
		ResponseTimeMs:     task.DurationMs,
		AttesterTrustScore: clientAgent.TrustScore,
		ExpiresAt:          time.Now().Add(time.Duration(DefaultAttestationValidityDays) * 24 * time.Hour),
	}

	// Sign attestation
	signature, err := s.signAttestation(ctx, task.ClientAgentID, attestation)
	if err != nil {
		return fmt.Errorf("failed to sign attestation: %w", err)
	}
	attestation.AttestationSignature = signature

	// Save attestation
	if err := s.attestationRepo.Create(ctx, attestation); err != nil {
		return fmt.Errorf("failed to save attestation: %w", err)
	}

	// Check consensus and possibly verify skill
	if task.SkillID != "" {
		s.checkAndApplyA2AConsensus(ctx, task.RemoteAgentID, task.SkillID)
	}

	return nil
}

// signAttestation signs an attestation with the attesting agent's key
func (s *A2AService) signAttestation(ctx context.Context, agentID uuid.UUID, att *domain.A2AAgentAttestation) (string, error) {
	// Get agent with private key
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil || agent == nil {
		return "", fmt.Errorf("agent not found")
	}

	if agent.EncryptedPrivateKey == nil || *agent.EncryptedPrivateKey == "" {
		return "", fmt.Errorf("agent has no private key")
	}

	// Decrypt private key
	privateKeyB64, err := s.keyVault.DecryptPrivateKey(agent.ID, *agent.EncryptedPrivateKey)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt private key: %w", err)
	}
	privateKey, err := base64.StdEncoding.DecodeString(privateKeyB64)
	if err != nil {
		return "", fmt.Errorf("failed to decode private key: %w", err)
	}

	// Create attestation payload
	payload := fmt.Sprintf("%s:%s:%s:%t:%d",
		att.AttestingAgentID.String(),
		att.AttestedAgentID.String(),
		att.SkillID,
		att.TaskCompleted,
		time.Now().UnixNano(),
	)

	hash := sha256.Sum256([]byte(payload))
	signature := ed25519.Sign(privateKey, hash[:])
	return base64.StdEncoding.EncodeToString(signature), nil
}

// checkAndApplyA2AConsensus checks if a skill meets consensus thresholds
func (s *A2AService) checkAndApplyA2AConsensus(ctx context.Context, agentID uuid.UUID, skillID string) {
	// Count unique attesters
	uniqueAttesters, _ := s.attestationRepo.CountUniqueAttesters(ctx, agentID, skillID)
	if uniqueAttesters < DefaultMinAgentsForA2AConsensus {
		return // Not enough attesters yet
	}

	// Count unique owners (organizations)
	uniqueOwners, _ := s.attestationRepo.CountUniqueOwners(ctx, agentID, skillID)
	if uniqueOwners < DefaultMinOwnersForA2AConsensus {
		return // Not enough independent owners
	}

	// Calculate confidence score
	confidence := float64(uniqueAttesters*10 + uniqueOwners*20)
	if confidence < MinA2AConfidenceForVerification {
		return
	}

	// Mark skill as verified (update a2a_skills table)
	s.skillRepo.MarkVerified(ctx, agentID, skillID)
}

// GetAgentAttestations returns attestations for an agent
func (s *A2AService) GetAgentAttestations(ctx context.Context, agentID uuid.UUID, skillID string) ([]*domain.A2AAgentAttestation, error) {
	return s.attestationRepo.GetByAttestedAgent(ctx, agentID, skillID)
}

// AttestSkillRequest is the request to manually attest a skill
type AttestSkillRequest struct {
	AttestingAgentID uuid.UUID              `json:"attestingAgentId"`
	AttestedAgentID  uuid.UUID              `json:"attestedAgentId"`
	SkillID          string                 `json:"skillId"`
	AttestationType  string                 `json:"attestationType"`
	Confidence       float64                `json:"confidence"`
	Evidence         map[string]interface{} `json:"evidence"`
}

// AttestSkill creates a manual attestation for another agent's skill. Either
// agent with a status that does not permit is refused with
// ErrAgentStatusNotPermitted, and no attestation is signed or stored.
func (s *A2AService) AttestSkill(ctx context.Context, req AttestSkillRequest) (*domain.A2AAgentAttestation, error) {
	// Validate attesting agent exists and has sufficient trust
	attestingAgent, err := s.agentRepo.GetByID(req.AttestingAgentID)
	if err != nil || attestingAgent == nil {
		return nil, fmt.Errorf("attesting agent not found")
	}
	if err := agentStatusRefusal(attestingAgent); err != nil {
		return nil, err
	}
	if attestingAgent.TrustScore < DefaultMinTrustForA2AAttestation {
		return nil, fmt.Errorf("attesting agent trust score too low: %.2f < %.2f", attestingAgent.TrustScore, DefaultMinTrustForA2AAttestation)
	}

	// Validate attested agent exists
	attestedAgent, err := s.agentRepo.GetByID(req.AttestedAgentID)
	if err != nil || attestedAgent == nil {
		return nil, fmt.Errorf("attested agent not found")
	}

	if err := agentStatusRefusal(attestedAgent); err != nil {
		return nil, err
	}

	// Serialize evidence
	var evidenceJSON []byte
	if req.Evidence != nil {
		evidenceJSON, _ = json.Marshal(req.Evidence)
	}

	// Create attestation
	attestation := &domain.A2AAgentAttestation{
		AttestingAgentID:   req.AttestingAgentID,
		AttestedAgentID:    req.AttestedAgentID,
		SkillID:            req.SkillID,
		TaskCompleted:      true, // Manual attestation assumes verified
		AttesterTrustScore: attestingAgent.TrustScore,
		ExpiresAt:          time.Now().Add(time.Duration(DefaultAttestationValidityDays) * 24 * time.Hour),
	}

	// Store attestation type and evidence in notes (if field exists) or ignore
	_ = evidenceJSON // Would be used if schema supports it

	// Sign attestation
	signature, err := s.signAttestation(ctx, req.AttestingAgentID, attestation)
	if err != nil {
		return nil, fmt.Errorf("failed to sign attestation: %w", err)
	}
	attestation.AttestationSignature = signature

	// Save attestation
	if err := s.attestationRepo.Create(ctx, attestation); err != nil {
		return nil, fmt.Errorf("failed to save attestation: %w", err)
	}

	// Check consensus and possibly verify skill
	if req.SkillID != "" {
		s.checkAndApplyA2AConsensus(ctx, req.AttestedAgentID, req.SkillID)
	}

	return attestation, nil
}

// GetConsensusStatus returns the consensus verification status for a skill
func (s *A2AService) GetConsensusStatus(ctx context.Context, agentID uuid.UUID, skillID string) (*domain.A2AConsensusResult, error) {
	attesters, _ := s.attestationRepo.CountUniqueAttesters(ctx, agentID, skillID)
	owners, _ := s.attestationRepo.CountUniqueOwners(ctx, agentID, skillID)
	attestations, _ := s.attestationRepo.GetByAttestedAgent(ctx, agentID, skillID)

	confidence := float64(attesters*10 + owners*20)
	isVerified := attesters >= DefaultMinAgentsForA2AConsensus &&
		owners >= DefaultMinOwnersForA2AConsensus &&
		confidence >= MinA2AConfidenceForVerification

	return &domain.A2AConsensusResult{
		SkillID:          skillID,
		AgentID:          agentID,
		AttestationCount: len(attestations),
		UniqueAttesters:  attesters,
		UniqueOwners:     owners,
		ConfidenceScore:  confidence,
		IsVerified:       isVerified,
	}, nil
}

// ============================================================================
// A2A Security Policy Enforcement
// ============================================================================

// GetSecuritySettings returns the A2A security settings for an organization
func (s *A2AService) GetSecuritySettings(ctx context.Context, orgID uuid.UUID) (*domain.A2ASecuritySettings, error) {
	settings, err := s.securityRepo.GetByOrganization(ctx, orgID)
	if err != nil {
		// Return default settings if none exist
		return &domain.A2ASecuritySettings{
			OrganizationID:         orgID,
			EnforcementMode:        domain.A2AEnforcementMonitor,
			RequireVerifiedSkills:  false,
			MinTrustScore:          0.0,
			MinAttestationCount:    0,
			RequireRequestSigning:  true,
			RequireNonceValidation: true,
			NonceValiditySeconds:   300,
			MaxRequestsPerMinute:   60,
			MaxRequestsPerHour:     1000,
		}, nil
	}
	return settings, nil
}

// UpdateSecuritySettings updates the A2A security settings for an organization
func (s *A2AService) UpdateSecuritySettings(ctx context.Context, settings *domain.A2ASecuritySettings) error {
	existing, err := s.securityRepo.GetByOrganization(ctx, settings.OrganizationID)
	if err != nil {
		// Create new settings
		settings.ID = uuid.New()
		settings.CreatedAt = time.Now()
		settings.UpdatedAt = time.Now()
		return s.securityRepo.Create(ctx, settings)
	}
	// Update existing
	settings.ID = existing.ID
	settings.UpdatedAt = time.Now()
	return s.securityRepo.Update(ctx, settings)
}

// The reasons CheckA2ASecurity states for a status violation, one for each of
// the two agents of the request.
const (
	a2aRequestingAgentStatusReason = "the requesting agent's status does not permit A2A requests, or the agent could not be read"
	a2aTargetAgentStatusReason     = "the target agent's status does not permit A2A requests"
)

// CheckA2ASecurity evaluates all security policies for an A2A request.
//
// Each of the two agents is held to domain.AgentStatusPermitsAuth on its row.
// A requesting agent whose row is missing or cannot be read is not treated as
// in good standing. Either agent failing the rule adds one
// A2AViolationRevokedAgent, and the reason says which agent it was without
// naming the status: the target may belong to another organization.
func (s *A2AService) CheckA2ASecurity(ctx context.Context, req *domain.A2ASecurityCheckRequest) (*domain.A2ASecurityCheckResult, error) {
	// Get target agent to find organization
	targetAgent, err := s.agentRepo.GetByID(req.TargetAgentID)
	if err != nil || targetAgent == nil {
		return &domain.A2ASecurityCheckResult{
			Allowed:    false,
			Violations: []domain.A2AViolationType{domain.A2AViolationAgentBlocked},
			Reason:     "target agent not found",
			Mode:       domain.A2AEnforcementStrict,
		}, nil
	}

	// Get security settings for the target agent's organization
	settings, _ := s.GetSecuritySettings(ctx, targetAgent.OrganizationID)
	violations := make([]domain.A2AViolationType, 0)

	// Check 1: does each agent's status permit? The requesting agent's row is
	// read here; the target's was read above.
	statusReasons := make([]string, 0)
	requestingAgent, err := s.agentRepo.GetByID(req.RequestingAgentID)
	if err != nil {
		log.Printf("a2a: security check: requesting agent %s could not be read and is not treated as in good standing: %v", req.RequestingAgentID, err)
	}
	if err != nil || requestingAgent == nil || !domain.AgentStatusPermitsAuth(requestingAgent.Status) {
		statusReasons = append(statusReasons, a2aRequestingAgentStatusReason)
	}
	if !domain.AgentStatusPermitsAuth(targetAgent.Status) {
		statusReasons = append(statusReasons, a2aTargetAgentStatusReason)
	}
	if len(statusReasons) > 0 {
		violations = append(violations, domain.A2AViolationRevokedAgent)
	}

	// Check 2: Is requesting agent blocked?
	for _, blockedID := range settings.BlockedAgentIDs {
		if blockedID == req.RequestingAgentID {
			violations = append(violations, domain.A2AViolationAgentBlocked)
			break
		}
	}

	// Check 3: Is requesting agent in allowed list (if list is not empty)?
	if len(settings.AllowedAgentIDs) > 0 {
		allowed := false
		for _, allowedID := range settings.AllowedAgentIDs {
			if allowedID == req.RequestingAgentID {
				allowed = true
				break
			}
		}
		if !allowed {
			violations = append(violations, domain.A2AViolationAgentBlocked)
		}
	}

	// Check 4: Trust score requirement
	if settings.MinTrustScore > 0 {
		trustScore, _ := s.trustScoreRepo.GetByAgentID(ctx, req.RequestingAgentID)
		if trustScore == nil || trustScore.A2ATrustScore == nil || *trustScore.A2ATrustScore < settings.MinTrustScore {
			violations = append(violations, domain.A2AViolationLowTrust)
		}
	}

	// Check 5: Verified skill requirement
	if settings.RequireVerifiedSkills && req.SkillID != "" {
		skill, _ := s.skillRepo.GetBySkillID(ctx, req.TargetAgentID, req.SkillID)
		if skill == nil || !skill.IsVerified {
			violations = append(violations, domain.A2AViolationUnverifiedSkill)
		}
	}

	// Check 6: Request signing requirement
	if settings.RequireRequestSigning && req.RequestSignature == "" {
		violations = append(violations, domain.A2AViolationUnsignedRequest)
	}

	// Check 7: Nonce validation requirement
	if settings.RequireNonceValidation && req.RequestNonce != "" {
		// Check if nonce exists (unused nonces are valid)
		exists, _ := s.nonceRepo.Exists(ctx, req.RequestNonce)
		if exists {
			// Nonce already used - invalid
			violations = append(violations, domain.A2AViolationNonceInvalid)
		}
	}

	// Determine if request is allowed based on mode
	allowed := len(violations) == 0
	action := domain.A2ASecurityActionLogged
	if settings.EnforcementMode == domain.A2AEnforcementStrict && !allowed {
		action = domain.A2ASecurityActionBlocked
	} else if settings.EnforcementMode == domain.A2AEnforcementMonitor {
		// Monitor mode: allow request but log violations
		allowed = true
	}

	// Log violations
	if len(violations) > 0 {
		for _, v := range violations {
			violation := &domain.A2ASecurityViolation{
				ID:                uuid.New(),
				OrganizationID:    targetAgent.OrganizationID,
				RequestingAgentID: &req.RequestingAgentID,
				TargetAgentID:     &req.TargetAgentID,
				SkillID:           req.SkillID,
				TaskID:            req.TaskID,
				ViolationType:     v,
				ActionTaken:       action,
				RequestSignature:  req.RequestSignature,
				RequestNonce:      req.RequestNonce,
				RequestTimestamp:  req.RequestTimestamp,
				CreatedAt:         time.Now(),
			}
			s.violationRepo.Create(ctx, violation)
		}
	}

	// The reason of a request that is not allowed counts its violations. A
	// status violation is named in the reason whatever the mode, so the
	// caller can tell which of the two agents it was.
	reasons := make([]string, 0, 1+len(statusReasons))
	if !allowed {
		reasons = append(reasons, fmt.Sprintf("blocked due to %d security violations", len(violations)))
	}
	reasons = append(reasons, statusReasons...)
	reason := strings.Join(reasons, "; ")

	return &domain.A2ASecurityCheckResult{
		Allowed:    allowed,
		Violations: violations,
		Reason:     reason,
		Mode:       settings.EnforcementMode,
	}, nil
}

// GetSecurityViolations returns security violations for an organization
func (s *A2AService) GetSecurityViolations(ctx context.Context, orgID uuid.UUID, limit, offset int) ([]*domain.A2ASecurityViolation, error) {
	return s.violationRepo.GetByOrganization(ctx, orgID, limit, offset)
}

// GetSecurityViolationsByType returns security violations filtered by type
func (s *A2AService) GetSecurityViolationsByType(ctx context.Context, orgID uuid.UUID, violationType domain.A2AViolationType, limit, offset int) ([]*domain.A2ASecurityViolation, error) {
	return s.violationRepo.GetByType(ctx, orgID, violationType, limit, offset)
}

// GetViolationStats returns violation counts for an organization
func (s *A2AService) GetViolationStats(ctx context.Context, orgID uuid.UUID, since time.Time) (map[domain.A2AViolationType]int, int, error) {
	total, err := s.violationRepo.CountByOrganization(ctx, orgID, since)
	if err != nil {
		return nil, 0, err
	}

	stats := make(map[domain.A2AViolationType]int)
	violationTypes := []domain.A2AViolationType{
		domain.A2AViolationLowTrust,
		domain.A2AViolationUnverifiedSkill,
		domain.A2AViolationUnsignedRequest,
		domain.A2AViolationNonceInvalid,
		domain.A2AViolationAgentBlocked,
		domain.A2AViolationRateLimited,
		domain.A2AViolationPolicyDenied,
		domain.A2AViolationRevokedAgent,
	}

	for _, vt := range violationTypes {
		count, _ := s.violationRepo.CountByType(ctx, orgID, vt, since)
		if count > 0 {
			stats[vt] = count
		}
	}

	return stats, total, nil
}

// ============================================================================
// Maintenance Operations
// ============================================================================

// CleanupExpiredNonces deletes request nonces, and the request hash stored
// with each, once they can no longer be replayed. A nonce is kept for the
// signature timestamp tolerance past its expiry: a request whose timestamp
// is still inside that window would pass the replay check again once its
// nonce is gone. The scheduled cleanup job and the admin maintenance route
// both call this.
func (s *A2AService) CleanupExpiredNonces(ctx context.Context) (int, error) {
	return s.nonceRepo.DeleteExpired(ctx, DefaultSignatureTimestampToleranceSeconds*time.Second)
}

// RefreshExpiredCards refreshes cards with expired attestations and returns
// how many it refreshed. A card RefreshAttestation refuses, such as the card
// of an agent whose status does not permit, is left as it is and not counted,
// and the sweep goes on to the next card.
func (s *A2AService) RefreshExpiredCards(ctx context.Context) (int, error) {
	cards, err := s.cardRepo.GetExpiredCards(ctx)
	if err != nil {
		return 0, err
	}

	refreshed := 0
	for _, card := range cards {
		if _, err := s.RefreshAttestation(ctx, card.AgentID); err == nil {
			refreshed++
		}
	}

	return refreshed, nil
}

// ============================================================================
// Helper Functions
// ============================================================================

func (s *A2AService) fetchAgentCard(url string) ([]byte, error) {
	// SECURITY: Validate URL to prevent SSRF attacks
	if err := utils.ValidateExternalURL(url); err != nil {
		// A lookup that failed for any reason but the name not existing (a
		// timeout, a resolver that did not answer) says nothing about the
		// caller's URL.
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && !dnsErr.IsNotFound {
			return nil, fmt.Errorf("card URL host lookup failed: %w", err)
		}
		return nil, fmt.Errorf("%w: %w", ErrAgentCardURLRefused, err)
	}

	resp, err := s.httpClient.Get(url)
	if err != nil {
		// The egress client refuses an address the policy denies when it
		// connects, so a host that resolves to such an address only after
		// the check above is refused here.
		var refused *utils.EgressRefusedError
		if errors.As(err, &refused) {
			return nil, fmt.Errorf("%w: %w", ErrAgentCardURLRefused, err)
		}
		return nil, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	// Limit response size to 1MB to prevent memory exhaustion
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	return body, nil
}

// CardAttestationFormatV2 is the v2 label of an agent card attestation. The signing
// input is this label, a newline, and the JSON form of cardAttestationPayload; the
// signature is Ed25519 over the SHA-256 digest of that input. Every value in the payload
// is served with the card, so a third party verifies it with /.well-known/jwks.json alone.
// docs/specs/card-attestation-v2.md is the published procedure.
const CardAttestationFormatV2 = "opena2a-aim/card-attestation/v2"

// cardAttestationIssuer is the issuer member of every card attestation payload.
const cardAttestationIssuer = "aim-server"

// cardAttestationPayload is the signed payload. Its JSON form, as encoding/json writes
// it (members in this order, no whitespace, timestamps in RFC 3339), is part of the
// format: changing a member, its order or its type needs a new label.
type cardAttestationPayload struct {
	CardHash  string    `json:"cardHash"`
	AgentID   string    `json:"agentId"`
	Issuer    string    `json:"issuer"`
	IssuedAt  time.Time `json:"issuedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// normalizeAttestationTime puts t in UTC with whole seconds, the precision that survives
// storage and that a verifier rebuilds as YYYY-MM-DDTHH:MM:SSZ.
func normalizeAttestationTime(t time.Time) time.Time {
	return t.UTC().Truncate(time.Second)
}

// cardAttestationSigningInput returns the v2 signing input for the given values. The
// timestamps are normalized first, so the input matches what is stored and served.
func cardAttestationSigningInput(cardHash string, agentID uuid.UUID, issuedAt, expiresAt time.Time) ([]byte, error) {
	payload, err := json.Marshal(cardAttestationPayload{
		CardHash:  cardHash,
		AgentID:   agentID.String(),
		Issuer:    cardAttestationIssuer,
		IssuedAt:  normalizeAttestationTime(issuedAt),
		ExpiresAt: normalizeAttestationTime(expiresAt),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode the card attestation payload: %w", err)
	}
	input := make([]byte, 0, len(CardAttestationFormatV2)+1+len(payload))
	input = append(input, CardAttestationFormatV2...)
	input = append(input, '\n')
	return append(input, payload...), nil
}

// cardAttestation is a signed card attestation, the key that signed it, and the
// timestamps it signed.
type cardAttestation struct {
	format    string
	signature string
	keyID     string
	alg       string
	issuedAt  time.Time
	expiresAt time.Time
}

// applyTo records the attestation on card with exactly the timestamps that were signed.
func (a *cardAttestation) applyTo(card *domain.A2AAgentCard) {
	format, keyID, alg := a.format, a.keyID, a.alg
	issuedAt, expiresAt := a.issuedAt, a.expiresAt
	card.AttestationSignature = a.signature
	card.AttestationFormat = &format
	card.AttestationKeyID = &keyID
	card.AttestationAlg = &alg
	card.AttestationIssuedAt = &issuedAt
	card.AttestationExpiresAt = &expiresAt
}

// createCardAttestation signs a v2 attestation that the agent card whose bytes hash to
// cardHash (hex SHA-256) belongs to agent, valid from issuedAt until expiresAt. Both
// timestamps are normalized to UTC whole seconds before signing.
func (s *A2AService) createCardAttestation(agent *domain.Agent, cardHash string, issuedAt, expiresAt time.Time) (*cardAttestation, error) {
	// SECURITY: Use the AIM server's card-attestation key, NOT the agent's own key.
	// Self-attestation provides no trust guarantee — an attacker controlling an agent
	// could sign any card data. The server signs that the card whose bytes hash to
	// cardHash was registered for this agent by a caller entitled to write the agent's
	// card; it says nothing about what the card claims. The key signs card attestations
	// only, so an attestation signature never verifies as a token or a credential.
	if s.cardAttestationKey == nil {
		return nil, fmt.Errorf("card attestation key not configured — cannot issue attestation")
	}

	issuedAt = normalizeAttestationTime(issuedAt)
	expiresAt = normalizeAttestationTime(expiresAt)
	input, err := cardAttestationSigningInput(cardHash, agent.ID, issuedAt, expiresAt)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(input)

	signature := s.cardAttestationKey.Sign(digest[:])
	return &cardAttestation{
		format:    CardAttestationFormatV2,
		signature: base64.StdEncoding.EncodeToString(signature),
		keyID:     s.cardAttestationKey.KeyID,
		alg:       s.cardAttestationKey.Alg,
		issuedAt:  issuedAt,
		expiresAt: expiresAt,
	}, nil
}

// servedCardAttestation is the attestation member of a served agent card, or nil when
// the card has none. Timestamps are served in UTC. A card with the v2 format serves
// every value its signed payload holds apart from the agent ID, which the card carries
// as aim.agentId.
func servedCardAttestation(card *domain.A2AAgentCard) *domain.A2AAttestation {
	if card == nil || card.AttestationSignature == "" {
		return nil
	}
	return &domain.A2AAttestation{
		Format:    stringValue(card.AttestationFormat),
		Issuer:    cardAttestationIssuer,
		CardHash:  card.CardHash,
		IssuedAt:  timeValue(card.AttestationIssuedAt).UTC(),
		ExpiresAt: timeValue(card.AttestationExpiresAt).UTC(),
		Signature: card.AttestationSignature,
		KeyID:     stringValue(card.AttestationKeyID),
		Alg:       stringValue(card.AttestationAlg),
	}
}

func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func timeValue(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func intValue(i *int) int {
	if i == nil {
		return 0
	}
	return *i
}

func calculateSuccessRate(score *domain.A2ATrustScore) float64 {
	total := score.TasksCompleted + score.TasksFailed
	if total == 0 {
		return 0
	}
	return float64(score.TasksCompleted) / float64(total)
}

func policyApplies(policy *domain.A2APolicy, agentID, skillID string) bool {
	// Empty list = applies to all
	if len(policy.AppliesToAgents) > 0 {
		found := false
		for _, a := range policy.AppliesToAgents {
			if a == agentID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}

	if len(policy.AppliesToSkills) > 0 {
		found := false
		for _, s := range policy.AppliesToSkills {
			if s == skillID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}

	return true
}

func parseIPAddress(ip string) []byte {
	// Simple IP parsing - returns nil on failure
	return nil // Would use net.ParseIP in production
}
