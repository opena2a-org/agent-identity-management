package application

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/oauth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// This file holds workload enrolment: a program that starts with no person
// present becomes a verified agent when a token its platform signed passes a
// stored rule (domain.WorkloadEnrollmentRule) and the program proves it holds
// the key it asks an identity for. Every fact comes from the rule or from the
// verified token; the audience comes from the configuration only. Every check
// runs before anything is written, and a refusal says which check failed and
// nothing about the token.

// The reason codes of a refused enrolment.
const (
	WorkloadEnrollReasonNotConfigured  = "not_configured"
	WorkloadEnrollReasonTokenInvalid   = "token_invalid"
	WorkloadEnrollReasonNoRule         = "no_rule"
	WorkloadEnrollReasonSignature      = "signature"
	WorkloadEnrollReasonAudience       = "audience"
	WorkloadEnrollReasonExpired        = "expired"
	WorkloadEnrollReasonNotYetValid    = "not_yet_valid"
	WorkloadEnrollReasonTenant         = "tenant"
	WorkloadEnrollReasonClaims         = "claims"
	WorkloadEnrollReasonAmbiguousRule  = "ambiguous_rule"
	WorkloadEnrollReasonProof          = "proof"
	WorkloadEnrollReasonNameTaken      = "name_taken"
	WorkloadEnrollReasonAgentNotActive = "agent_not_active"
	WorkloadEnrollReasonReplayed       = "replayed"
)

const (
	// maxWorkloadTokenBytes is the longest token text an enrolment reads.
	maxWorkloadTokenBytes = 16 * 1024

	// WorkloadTokenSeenAllowance is how long after a token's exp the row that
	// says it enrolled is kept. It is longer than the leeway a token's exp is
	// read with, so a token is refused as expired before its row is deleted.
	WorkloadTokenSeenAllowance = 5 * time.Minute

	// workloadEnrollmentProofContext starts the bytes a workload signs. It
	// names the protocol and its version, so a signature made for another
	// purpose is not a proof of possession.
	workloadEnrollmentProofContext = "aim-workload-enrollment-v1\n"

	// workloadTokenUseContext starts the bytes WorkloadTokenUseKey hashes.
	workloadTokenUseContext = "aim-workload-token-signed-text-v1\n"

	// workloadEnrollmentAuditEvent names the audit entries of this file.
	workloadEnrollmentAuditEvent = "workload_enrollment"

	// maxWorkloadAuditTextBytes bounds the issuer and the subject an audit
	// entry of a refusal holds: they are read from a token nobody verified.
	maxWorkloadAuditTextBytes = 255
)

// ErrWorkloadEnrollmentRefused is wrapped by every refusal of an enrolment.
var ErrWorkloadEnrollmentRefused = errors.New("enrolment refused")

// WorkloadEnrollmentRefusal is the error of a refused enrolment. Its text is
// the reason code and nothing of the token, the key or the proof.
type WorkloadEnrollmentRefusal struct {
	Reason string
}

func (e *WorkloadEnrollmentRefusal) Error() string {
	return ErrWorkloadEnrollmentRefused.Error() + ": " + e.Reason
}

// Unwrap makes errors.Is(err, ErrWorkloadEnrollmentRefused) true.
func (e *WorkloadEnrollmentRefusal) Unwrap() error { return ErrWorkloadEnrollmentRefused }

// WorkloadEnrollmentRequest is one enrolment: the platform's token, the key
// the workload asks an identity for, its proof, and what the agent is called.
type WorkloadEnrollmentRequest struct {
	Token        string
	PublicKey    string
	Proof        string
	Name         string
	DisplayName  string
	Description  string
	AgentType    string
	Capabilities []string
	// IPAddress and UserAgent are written to the audit entry.
	IPAddress string
	UserAgent string
}

// WorkloadEnrollmentResult is what an enrolment answers. It holds no token,
// key or secret.
type WorkloadEnrollmentResult struct {
	AgentID             uuid.UUID
	AgentDID            string
	Status              domain.AgentStatus
	OrganizationID      uuid.UUID
	RuleID              uuid.UUID
	GrantedCapabilities []string
	DroppedCapabilities []string
}

// WorkloadEnrollmentRuleSource answers which stored rules name an issuer.
// WorkloadEnrollmentRuleService is the one the server uses.
type WorkloadEnrollmentRuleSource interface {
	RulesForIssuer(ctx context.Context, issuer string) ([]*domain.WorkloadEnrollmentRule, error)
}

// WorkloadEnrollmentTokenStore remembers the tokens that enrolled, by
// WorkloadTokenUseKey: a SHA-256 made from the text the token's signature
// covers.
type WorkloadEnrollmentTokenStore interface {
	// MarkUsed stores the key of a token and reports whether this call was
	// the first to store it. Two calls with one key cannot both be first.
	// textHash is the SHA-256 of the token's whole text: a store that holds
	// rows the released version wrote, which are keyed on that hash, also
	// answers not first when one of those rows has it.
	MarkUsed(ctx context.Context, tokenKey, textHash [sha256.Size]byte, ruleID uuid.UUID, expiresAt, usedAt time.Time) (bool, error)
	// DeleteExpiredBefore deletes the rows whose expires_at is before cutoff
	// and returns how many it deleted.
	DeleteExpiredBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// WorkloadEnrollmentAudit writes the audit entries of an enrolment.
// AuditService is the one the server uses.
type WorkloadEnrollmentAudit interface {
	LogAgentAction(ctx context.Context, orgID uuid.UUID, agentID uuid.UUID, action domain.AuditAction, resourceType string, resourceID uuid.UUID, ipAddress, userAgent string, metadata map[string]interface{}) error
	LogAction(ctx context.Context, orgID, userID uuid.UUID, action domain.AuditAction, resourceType string, resourceID uuid.UUID, ipAddress, userAgent string, metadata map[string]interface{}) error
}

// WorkloadEnrollmentService enrols workloads. It takes no HTTP client and
// sends no request: a rule's key set is the only source of keys.
type WorkloadEnrollmentService struct {
	audience string
	rules    WorkloadEnrollmentRuleSource
	tokens   WorkloadEnrollmentTokenStore
	agents   *AgentService
	audit    WorkloadEnrollmentAudit
	now      func() time.Time
}

// NewWorkloadEnrollmentService creates the service. audience is
// WORKLOAD_ENROLL_AUDIENCE; with none, every enrolment is refused as not
// configured.
func NewWorkloadEnrollmentService(audience string, rules WorkloadEnrollmentRuleSource, tokens WorkloadEnrollmentTokenStore, agents *AgentService, audit WorkloadEnrollmentAudit) *WorkloadEnrollmentService {
	return &WorkloadEnrollmentService{audience: audience, rules: rules, tokens: tokens, agents: agents, audit: audit, now: time.Now}
}

// Configured reports whether an audience is configured. Without one no
// enrolment is read.
func (s *WorkloadEnrollmentService) Configured() bool {
	return s != nil && s.audience != ""
}

// WorkloadEnrollmentProofMessage returns the bytes a workload signs to prove
// that it holds the key it enrols:
//
//	"aim-workload-enrollment-v1\n" + audience + "\n" + tokenHash + "\n" + publicKey
//
// audience is the configured audience of this server, the one the token names.
// tokenHash is the lowercase hex SHA-256 of the token text as it is sent, and
// publicKey is the publicKey text of the enrolment body, as it is sent:
// standard padded base64 of the 32-byte Ed25519 key. The proof is the Ed25519
// signature over these bytes, in standard padded base64.
func WorkloadEnrollmentProofMessage(audience, token, publicKey string) []byte {
	tokenHash := sha256.Sum256([]byte(token))
	return []byte(workloadEnrollmentProofContext +
		audience + "\n" +
		hex.EncodeToString(tokenHash[:]) + "\n" +
		publicKey)
}

// verifyWorkloadEnrollmentProof reports whether proof is the signature, by
// the private key of publicKey, over WorkloadEnrollmentProofMessage.
//
// The key proof is an Ed25519 signature, the algorithm of an agent's key, and
// this is the one place that decides it: the key is decoded and the signature
// checked here. To replace the algorithm, change this function, the key
// decoding it calls, and the context string of the proof message to a new
// version, so a proof made for one algorithm is never read as another's.
func verifyWorkloadEnrollmentProof(audience, token, publicKey, proof string) bool {
	key, err := ed25519key.Decode(publicKey, true)
	if err != nil {
		return false
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(proof)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(key, WorkloadEnrollmentProofMessage(audience, token, publicKey), signature)
}

// WorkloadTokenUseKey is what the single use of a workload token is keyed
// on: the SHA-256 over a fixed prefix and signedTextHash, the SignedTextHash
// of the verified token. The key is the same whatever text the token is sent
// in, and needs no claim of the token. With the prefix, it is never the
// SHA-256 of a whole token text, which is what a row the released version
// wrote holds: no signed token starts with the prefix.
func WorkloadTokenUseKey(signedTextHash [sha256.Size]byte) [sha256.Size]byte {
	return sha256.Sum256(append([]byte(workloadTokenUseContext), signedTextHash[:]...))
}

// workloadRefusalRecord is what the audit entry of a refusal names.
type workloadRefusalRecord struct {
	req     *WorkloadEnrollmentRequest
	issuer  string
	subject string
	// verified is whether issuer and subject come from a token whose
	// signature a rule's key verified.
	verified bool
	// rules are the rules the refusal is about: the one that accepted the
	// token, or every rule that names the issuer.
	rules []*domain.WorkloadEnrollmentRule
	agent *domain.Agent
}

// Enroll verifies a workload from its platform's token and answers the agent
// it is. The checks run in this order, and nothing is written before the
// token's hash is stored:
//
//  1. An audience is configured, and the token is at most 16 KiB and readable.
//     Its parts are base64url without padding, decoded strictly.
//  2. At least one stored rule names the token's issuer.
//  3. The token is signed by a key of the rule, names the configured audience,
//     has not expired and is not from the future.
//  4. The rule's tenant claim has the rule's value and every claim the rule
//     matches is equal. Exactly one rule, over every organisation, passes.
//  5. The proof is the signature of the public key over
//     WorkloadEnrollmentProofMessage.
//  6. The name is free in the rule's organisation, or belongs to an agent this
//     rule and this subject made, which is neither revoked nor suspended. The
//     record of which rule and subject made an agent is written here, when
//     the agent is made, and by nothing else: an agent registered or updated
//     through the agent routes holds none it did not hold before.
//  7. The token has not enrolled before. A token is known by the text its
//     signature covers, its first two parts, and not by the whole text it is
//     sent in: the third part can be spelt in more than one way.
//
// Then the agent is made, or its key replaced, under the rule's organisation
// and owner; the capabilities asked that the rule lists are granted; and the
// agent is verified, in an organisation in strict mode as well: the rule is
// its administrator's standing decision. A refusal is a
// *WorkloadEnrollmentRefusal; any other error is a failure of the server.
func (s *WorkloadEnrollmentService) Enroll(ctx context.Context, req *WorkloadEnrollmentRequest) (*WorkloadEnrollmentResult, error) {
	record := &workloadRefusalRecord{req: req}

	// 1. Configuration and the token's shape.
	if !s.Configured() {
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonNotConfigured)
	}
	if req.Token == "" || len(req.Token) > maxWorkloadTokenBytes {
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonTokenInvalid)
	}
	issuer, err := oauth.WorkloadTokenIssuer(req.Token)
	if err != nil {
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonTokenInvalid)
	}
	record.issuer = issuer
	record.subject = oauth.WorkloadTokenSubject(req.Token)

	// 2. The rules that name the issuer, of every organisation.
	candidates, err := s.rules.RulesForIssuer(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("read the workload enrolment rules: %w", err)
	}
	if len(candidates) == 0 {
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonNoRule)
	}
	record.rules = candidates

	// 3 and 4. Each rule checks the token with its own keys.
	now := s.now()
	passed := make([]*domain.WorkloadEnrollmentRule, 0, len(candidates))
	var claims *oauth.WorkloadTokenClaims
	reason := ""
	for _, rule := range candidates {
		if rule.OwnerUserID == nil || !rule.Enabled {
			continue
		}
		verified, ruleReason := s.checkTokenAgainstRule(req.Token, rule, now)
		if ruleReason != "" {
			if workloadReasonRank(ruleReason) > workloadReasonRank(reason) {
				reason = ruleReason
			}
			continue
		}
		passed = append(passed, rule)
		claims = verified
	}
	switch {
	case len(passed) == 0 && reason == "":
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonNoRule)
	case len(passed) == 0:
		return nil, s.refuse(ctx, record, reason)
	case len(passed) > 1:
		record.rules = passed
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonAmbiguousRule)
	}
	rule := passed[0]
	record.rules = passed
	record.issuer, record.subject, record.verified = claims.Issuer, claims.Subject, true
	if claims.Subject == "" {
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonTokenInvalid)
	}

	// 5. The key proof.
	if !verifyWorkloadEnrollmentProof(s.audience, req.Token, req.PublicKey, req.Proof) {
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonProof)
	}

	// The agent's description, checked before anything is written.
	create := &CreateAgentRequest{
		Name:        req.Name,
		DisplayName: req.DisplayName,
		Description: req.Description,
		AgentType:   domain.AgentType(req.AgentType),
		PublicKey:   req.PublicKey,
	}
	if create.DisplayName == "" {
		create.DisplayName = create.Name
	}
	if create.AgentType == "" {
		create.AgentType = domain.AgentTypeCustom
	}
	if create.Name == "" {
		return nil, &AgentRequestError{Missing: []string{"name"}}
	}
	if !isValidAgentType(create.AgentType) {
		return nil, &AgentRequestError{UnknownAgentType: true}
	}

	// 6. The name.
	existing, err := s.agents.GetAgentByName(ctx, rule.OrganizationID, req.Name)
	switch {
	case errors.Is(err, repository.ErrAgentNotFound):
		existing = nil
	case err != nil:
		return nil, errors.New("read the agent of that name")
	}
	// heldCapabilities are the capabilities the agent of that name holds a
	// grant for. They are read only when the enrolment asks for some.
	heldCapabilities := make([]string, 0)
	if existing != nil {
		if !workloadAgentMadeBy(existing, rule, claims.Subject) {
			return nil, s.refuse(ctx, record, WorkloadEnrollReasonNameTaken)
		}
		record.agent = existing
		// Only an agent whose status permits authentication enrols again:
		// a revoked or suspended one is refused, and so is one whose stored
		// status is none of the known ones.
		if !domain.AgentStatusPermitsAuth(existing.Status) {
			return nil, s.refuse(ctx, record, WorkloadEnrollReasonAgentNotActive)
		}
		if len(req.Capabilities) > 0 {
			if heldCapabilities, err = s.agents.heldCapabilityTypes(existing.ID); err != nil {
				return nil, fmt.Errorf("read the capability grants of the agent of that name: %w", err)
			}
		}
	}

	// 7. Single use. This is the first write.
	// The mark is keyed on the text the signature covers. The hash of the
	// whole text goes with it only so a row the released version wrote still
	// counts.
	first, err := s.tokens.MarkUsed(ctx, WorkloadTokenUseKey(claims.SignedTextHash), sha256.Sum256([]byte(req.Token)), rule.ID, claims.ExpiresAt, now)
	if err != nil {
		return nil, errors.New("record the use of the workload token")
	}
	if !first {
		return nil, s.refuse(ctx, record, WorkloadEnrollReasonReplayed)
	}

	// The agent, and the capabilities the rule lists.
	var agent *domain.Agent
	// A first enrolment is granted, of the capabilities asked, those the rule
	// lists. A later enrolment grants nothing new: the answer names those the
	// rule lists and the agent holds a grant for. The list the agent declared
	// is not read.
	allowed := rule.Capabilities
	if existing != nil {
		allowed = intersectWorkloadCapabilities(rule.Capabilities, heldCapabilities)
	}
	granted, dropped := splitWorkloadCapabilities(req.Capabilities, allowed)
	if existing == nil {
		create.Capabilities = granted
		create.Metadata = map[string]interface{}{
			workloadEnrollmentMetadataKey: map[string]interface{}{
				"ruleId":  rule.ID.String(),
				"issuer":  claims.Issuer,
				"subject": claims.Subject,
			},
		}
		// The same three values, in the agent's typed columns.
		ruleID := rule.ID
		create.ExternalIdentity = &domain.AgentExternalIdentity{
			Issuer:           claims.Issuer,
			Subject:          claims.Subject,
			EnrollmentRuleID: &ruleID,
		}
		// The one creation that keeps the record: for every other caller
		// AgentService.CreateAgent stores none.
		agent, err = s.agents.createEnrolledAgent(ctx, create, rule.OrganizationID, *rule.OwnerUserID)
		if errors.Is(err, ErrAgentNameExists) {
			// Another registration took the name after the check above.
			return nil, s.refuse(ctx, record, WorkloadEnrollReasonNameTaken)
		}
		if err != nil {
			return nil, fmt.Errorf("make the enrolled agent: %w", err)
		}
	} else {
		// A later enrolment replaces the key.
		if existing.PublicKey == nil || *existing.PublicKey != req.PublicKey {
			if err := s.agents.UpdateAgentPublicKey(ctx, existing.ID, req.PublicKey, workloadEnrollmentAuditEvent); err != nil {
				return nil, fmt.Errorf("replace the enrolled agent's key: %w", err)
			}
		}
		agent = existing
	}

	if err := s.agents.VerifyAgent(ctx, agent.ID); err != nil {
		return nil, fmt.Errorf("verify the enrolled agent: %w", err)
	}

	if s.audit != nil {
		if err := s.audit.LogAgentAction(ctx, rule.OrganizationID, agent.ID, domain.AuditActionVerify, "agent", agent.ID,
			req.IPAddress, req.UserAgent, map[string]interface{}{
				"event":               workloadEnrollmentAuditEvent,
				"outcome":             "enrolled",
				"ruleId":              rule.ID.String(),
				"issuer":              claims.Issuer,
				"subject":             claims.Subject,
				"grantedCapabilities": granted,
				"droppedCapabilities": dropped,
			}); err != nil {
			log.Printf("Workload enrolment: the audit entry of agent %s was not written", agent.ID)
		}
	}

	return &WorkloadEnrollmentResult{
		AgentID:             agent.ID,
		AgentDID:            domain.BuildAgentDID(agent.ID),
		Status:              domain.AgentStatusVerified,
		OrganizationID:      rule.OrganizationID,
		RuleID:              rule.ID,
		GrantedCapabilities: granted,
		DroppedCapabilities: dropped,
	}, nil
}

// checkTokenAgainstRule verifies the token with the rule's keys and holds its
// claims to the rule. It returns the claims, or the reason the rule refuses.
func (s *WorkloadEnrollmentService) checkTokenAgainstRule(token string, rule *domain.WorkloadEnrollmentRule, now time.Time) (*oauth.WorkloadTokenClaims, string) {
	claims, err := oauth.VerifyWorkloadToken(token, rule.KeySet, rule.Issuer, s.audience, now)
	if err != nil {
		switch oauth.WorkloadTokenReason(err) {
		case oauth.WorkloadTokenReasonSignature:
			return nil, WorkloadEnrollReasonSignature
		case oauth.WorkloadTokenReasonAudience:
			return nil, WorkloadEnrollReasonAudience
		case oauth.WorkloadTokenReasonExpired:
			return nil, WorkloadEnrollReasonExpired
		case oauth.WorkloadTokenReasonNotYetValid:
			return nil, WorkloadEnrollReasonNotYetValid
		case oauth.WorkloadTokenReasonIssuer:
			return nil, WorkloadEnrollReasonNoRule
		default:
			return nil, WorkloadEnrollReasonTokenInvalid
		}
	}
	// The claim names come from the rule; none is written here.
	if value, ok := claims.StringClaim(rule.TenantClaim); !ok || value != rule.TenantValue {
		return nil, WorkloadEnrollReasonTenant
	}
	for name, want := range rule.ClaimMatches {
		if value, ok := claims.StringClaim(name); !ok || value != want {
			return nil, WorkloadEnrollReasonClaims
		}
	}
	return claims, ""
}

// workloadReasonRank orders the reasons a rule refuses a token by how far the
// token got, so that when several rules name the issuer the answer is the
// reason of the rule that came closest to accepting it.
func workloadReasonRank(reason string) int {
	switch reason {
	case "":
		return 0
	case WorkloadEnrollReasonNoRule:
		return 1
	case WorkloadEnrollReasonTokenInvalid:
		return 2
	case WorkloadEnrollReasonSignature:
		return 3
	case WorkloadEnrollReasonAudience:
		return 4
	case WorkloadEnrollReasonExpired:
		return 5
	case WorkloadEnrollReasonNotYetValid:
		return 6
	case WorkloadEnrollReasonTenant:
		return 7
	default:
		return 8
	}
}

// workloadAgentMadeBy reports whether the agent's metadata says this rule and
// this subject made it. It reads the member workloadEnrollmentMetadataKey,
// which Enroll writes when it makes an agent and no agent route writes.
func workloadAgentMadeBy(agent *domain.Agent, rule *domain.WorkloadEnrollmentRule, subject string) bool {
	var ruleID, madeFor string
	switch made := agent.Metadata[workloadEnrollmentMetadataKey].(type) {
	case map[string]interface{}:
		ruleID, _ = made["ruleId"].(string)
		madeFor, _ = made["subject"].(string)
	case map[string]string:
		ruleID, madeFor = made["ruleId"], made["subject"]
	default:
		return false
	}
	return subject != "" && ruleID == rule.ID.String() && madeFor == subject
}

// splitWorkloadCapabilities splits the capabilities asked into those allowed
// names and the others, each once and in the order asked. Neither is nil.
func splitWorkloadCapabilities(asked, allowed []string) (granted, dropped []string) {
	listed := make(map[string]bool, len(allowed))
	for _, capability := range allowed {
		listed[capability] = true
	}
	granted, dropped = make([]string, 0, len(asked)), make([]string, 0, len(asked))
	seen := make(map[string]bool, len(asked))
	for _, capability := range asked {
		if seen[capability] {
			continue
		}
		seen[capability] = true
		if listed[capability] {
			granted = append(granted, capability)
		} else {
			dropped = append(dropped, capability)
		}
	}
	return granted, dropped
}

// intersectWorkloadCapabilities returns the members of a that b holds.
func intersectWorkloadCapabilities(a, b []string) []string {
	held := make(map[string]bool, len(b))
	for _, capability := range b {
		held[capability] = true
	}
	both := make([]string, 0, len(a))
	for _, capability := range a {
		if held[capability] {
			both = append(both, capability)
		}
	}
	return both
}

// createEnrolledAgent makes the agent of a workload enrolment: CreateAgent
// with the member workloadEnrollmentMetadataKey of the request's metadata
// kept. Enroll is its one caller; no handler and no other service reaches it.
func (s *AgentService) createEnrolledAgent(ctx context.Context, req *CreateAgentRequest, orgID, ownerID uuid.UUID) (*domain.Agent, error) {
	enrolled := *req
	enrolled.keepWorkloadEnrollmentRecord = true
	return s.CreateAgent(ctx, &enrolled, orgID, ownerID, nil, nil, "")
}

// heldCapabilityTypes returns the capability types the agent holds a grant
// for that is not revoked: the rows of agent_capabilities, not the list the
// agent declared when it registered.
func (s *AgentService) heldCapabilityTypes(agentID uuid.UUID) ([]string, error) {
	if s.capabilityRepo == nil {
		return nil, errCapabilityReaderNotConfigured
	}
	grants, err := s.capabilityRepo.GetActiveCapabilitiesByAgentID(agentID)
	if err != nil {
		return nil, err
	}
	held := make([]string, 0, len(grants))
	for _, grant := range grants {
		if grant != nil && grant.RevokedAt == nil && !grant.Honeytoken {
			held = append(held, grant.CapabilityType)
		}
	}
	return held, nil
}

// refuse returns the refusal with this reason, logs one line with the reason
// alone, and writes one audit entry when the refusal is about one
// organisation: the organisation of the rule that accepted the token, or the
// one organisation whose rules name the issuer. A refusal that no stored rule
// is about, or that is about rules of more than one organisation, has no
// organisation to be written under. The entry names the reason, the issuer
// and the subject, and nothing else of the token.
func (s *WorkloadEnrollmentService) refuse(ctx context.Context, record *workloadRefusalRecord, reason string) error {
	log.Printf("Workload enrolment refused: %s", reason)
	if s.audit != nil && len(record.rules) > 0 {
		organizationID := record.rules[0].OrganizationID
		oneOrganization := true
		for _, rule := range record.rules {
			if rule.OrganizationID != organizationID {
				oneOrganization = false
			}
		}
		if oneOrganization {
			metadata := map[string]interface{}{
				"event":         workloadEnrollmentAuditEvent,
				"outcome":       "refused",
				"reason":        reason,
				"issuer":        boundWorkloadAuditText(record.issuer),
				"subject":       boundWorkloadAuditText(record.subject),
				"tokenVerified": record.verified,
			}
			resourceType, resourceID := "workload_enrollment_rule", uuid.Nil
			if len(record.rules) == 1 {
				resourceID = record.rules[0].ID
				metadata["ruleId"] = resourceID.String()
			}
			var err error
			if record.agent != nil {
				err = s.audit.LogAgentAction(ctx, organizationID, record.agent.ID, domain.AuditActionVerify, resourceType, resourceID,
					record.req.IPAddress, record.req.UserAgent, metadata)
			} else {
				err = s.audit.LogAction(ctx, organizationID, uuid.Nil, domain.AuditActionVerify, resourceType, resourceID,
					record.req.IPAddress, record.req.UserAgent, metadata)
			}
			if err != nil {
				log.Printf("Workload enrolment: the audit entry of a refusal (%s) was not written", reason)
			}
		}
	}
	return &WorkloadEnrollmentRefusal{Reason: reason}
}

// boundWorkloadAuditText cuts a text read from a token to the length an
// audit entry holds.
func boundWorkloadAuditText(text string) string {
	if len(text) > maxWorkloadAuditTextBytes {
		return text[:maxWorkloadAuditTextBytes]
	}
	return text
}

// SweepWorkloadEnrollmentTokens deletes the rows of tokens that enrolled and
// whose exp passed more than WorkloadTokenSeenAllowance before now. Until
// then a row stays, so the same token is refused as replayed for as long as
// its exp, read with the leeway, could let it pass.
func SweepWorkloadEnrollmentTokens(ctx context.Context, tokens WorkloadEnrollmentTokenStore, now time.Time) (int64, error) {
	return tokens.DeleteExpiredBefore(ctx, now.Add(-WorkloadTokenSeenAllowance))
}
