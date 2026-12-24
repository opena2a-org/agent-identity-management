package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The reject categories of AIP section 5.1.4, in the order its checks run.
const (
	AIPRejectParseError       = "PARSE_ERROR"
	AIPRejectSignatureInvalid = "SIGNATURE_INVALID"
	AIPRejectUntrustedKey     = "UNTRUSTED_KEY"
	AIPRejectChallengeExpired = "CHALLENGE_EXPIRED"
	AIPRejectNonceReplay      = "NONCE_REPLAY"
	AIPRejectUntrustedIssuer  = "UNTRUSTED_ISSUER"
)

// ErrAIPIssuerNotConfigured is returned by Issue when the server has no
// provider DID to name as the issuer.
var ErrAIPIssuerNotConfigured = errors.New("the server has no provider DID to issue challenges under")

// ErrAIPAgentHoldsNoTrustedKey is returned by Issue for an agent no response
// could be accepted from: it is suspended or revoked, or has no Ed25519 key.
var ErrAIPAgentHoldsNoTrustedKey = errors.New("the agent has no Ed25519 public key that is trusted now")

// AIPVerdict is the outcome of checking a transcript. RejectCategory is empty
// exactly when the transcript is accepted.
type AIPVerdict struct {
	RejectCategory string
	Reason         string
}

// Accepted reports whether the transcript passed every check.
func (v AIPVerdict) Accepted() bool { return v.RejectCategory == "" }

func aipReject(category, reason string) (AIPVerdict, error) {
	return AIPVerdict{RejectCategory: category, Reason: reason}, nil
}

// AgentIdentityChallengeService issues the challenge bodies of AIP section
// 5.1.1 and checks an agent's responses to them by section 5.1.4. The only
// issuer it trusts is itself: a challenge it holds no record of issuing is
// refused, whatever issuer the body names, because the signature does not cover
// issuerDid.
type AgentIdentityChallengeService struct {
	repo      domain.AgentIdentityChallengeRepository
	issuerDID string
	agentDID  func(uuid.UUID) string
	now       func() time.Time
}

// NewAgentIdentityChallengeService creates the service. issuerDID is the
// provider DID the discovery document gives; with an empty one no challenge is
// issued and none is accepted.
func NewAgentIdentityChallengeService(repo domain.AgentIdentityChallengeRepository, issuerDID string) *AgentIdentityChallengeService {
	return &AgentIdentityChallengeService{repo: repo, issuerDID: issuerDID, agentDID: domain.BuildAgentDID, now: time.Now}
}

// Issue creates and stores a challenge for the agent, valid for
// domain.AgentIdentityChallengeLifetime.
func (s *AgentIdentityChallengeService) Issue(ctx context.Context, agent *domain.Agent) (*AIPChallengeBody, error) {
	if s.issuerDID == "" {
		return nil, ErrAIPIssuerNotConfigured
	}
	if trustedEd25519Key(agent) == nil {
		return nil, ErrAIPAgentHoldsNoTrustedKey
	}
	random := make([]byte, 32+16)
	if _, err := rand.Read(random); err != nil {
		return nil, fmt.Errorf("generate agent identity challenge: %w", err)
	}
	issuedAt := s.now().UTC().Truncate(time.Second)
	challenge := &domain.AgentIdentityChallenge{
		Nonce:          base64.RawStdEncoding.EncodeToString(random[32:]),
		OrganizationID: agent.OrganizationID,
		AgentID:        agent.ID,
		Challenge:      base64.RawStdEncoding.EncodeToString(random[:32]),
		AgentDID:       s.agentDID(agent.ID),
		IssuerDID:      s.issuerDID,
		IssuedAt:       issuedAt,
		ExpiresAt:      issuedAt.Add(domain.AgentIdentityChallengeLifetime),
	}
	if err := s.repo.Create(ctx, challenge); err != nil {
		return nil, err
	}
	body := aipChallengeBodyOf(challenge)
	return &body, nil
}

// Verify checks a transcript, the JSON object {"challenge": <the challenge
// body>, "response": <the agent's response body>}, against the agent. The
// checks run in the order of AIP section 5.1.4 and the first that fails gives
// the reject category. The nonce is used up only by a transcript that passes
// them all, so a caller without the agent's key cannot use up a challenge. The
// error is a store that failed, never a verdict.
func (s *AgentIdentityChallengeService) Verify(ctx context.Context, agent *domain.Agent, transcript []byte) (AIPVerdict, error) {
	parsed, problem := parseAIPTranscript(transcript)
	if problem != "" {
		return aipReject(AIPRejectParseError, problem)
	}
	challenge, response := parsed.challenge, parsed.response

	// 1. Signature: the response echoes the challenge and verifies under the key
	// it presents.
	for _, echo := range []struct{ name, sent, echoed string }{
		{"challenge", challenge.Challenge, response.Challenge},
		{"agentDid", challenge.AgentDID, response.AgentDID},
		{"nonce", challenge.Nonce, response.Nonce},
		{"issuedAt", challenge.IssuedAt, response.IssuedAt},
		{"expiresAt", challenge.ExpiresAt, response.ExpiresAt},
	} {
		if echo.sent != echo.echoed {
			return aipReject(AIPRejectSignatureInvalid, "response."+echo.name+" does not match challenge."+echo.name)
		}
	}
	presented, err := base64.RawStdEncoding.Strict().DecodeString(response.PublicKey)
	if err != nil || len(presented) != ed25519.PublicKeySize {
		return aipReject(AIPRejectSignatureInvalid, "response.publicKey is not a 32-byte Ed25519 public key in unpadded base64")
	}
	signature, err := base64.RawStdEncoding.Strict().DecodeString(response.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return aipReject(AIPRejectSignatureInvalid, "response.signature is not a 64-byte Ed25519 signature in unpadded base64")
	}
	if !ed25519.Verify(presented, parsed.signedBytes(), signature) {
		return aipReject(AIPRejectSignatureInvalid, "response.signature does not verify over the five signed fields")
	}

	// 2. Bound key: the presented key is the one this agent is registered with.
	if challenge.AgentDID != s.agentDID(agent.ID) {
		return aipReject(AIPRejectUntrustedKey, "challenge.agentDid is not the DID of the agent the request names")
	}
	bound := trustedEd25519Key(agent)
	if bound == nil {
		return aipReject(AIPRejectUntrustedKey, ErrAIPAgentHoldsNoTrustedKey.Error())
	}
	if !bound.Equal(ed25519.PublicKey(presented)) {
		return aipReject(AIPRejectUntrustedKey, "response.publicKey does not match the key the agent is registered with")
	}

	// 3. Freshness.
	now := s.now()
	if !now.Before(parsed.expiresAt) {
		return aipReject(AIPRejectChallengeExpired, "the time is not before challenge.expiresAt")
	}

	// 4. Nonce single-use.
	const replayed = "a response to this challenge's nonce was already accepted"
	issued, err := s.repo.Get(ctx, agent.OrganizationID, agent.ID, challenge.Nonce)
	if err != nil && !errors.Is(err, domain.ErrAgentIdentityChallengeNotFound) {
		return AIPVerdict{}, err
	}
	if issued != nil && issued.UsedAt != nil {
		return aipReject(AIPRejectNonceReplay, replayed)
	}

	// 5. Trusted issuer: this server, for a body it issued as it stands.
	if s.issuerDID == "" || challenge.IssuerDID != s.issuerDID {
		return aipReject(AIPRejectUntrustedIssuer, "challenge.issuerDid is not this server's provider DID")
	}
	if issued == nil || aipChallengeBodyOf(issued) != challenge {
		return aipReject(AIPRejectUntrustedIssuer, "challenge.issuerDid names this server, which did not issue this challenge")
	}

	first, err := s.repo.Consume(ctx, agent.OrganizationID, agent.ID, challenge.Nonce, now)
	if err != nil {
		return AIPVerdict{}, err
	}
	if !first {
		return aipReject(AIPRejectNonceReplay, replayed)
	}
	return AIPVerdict{}, nil
}

// trustedEd25519Key returns the Ed25519 public key the agent is registered with,
// or nil when it has none, when the key is not an acceptable one, or when the
// agent's status does not let it authenticate.
func trustedEd25519Key(agent *domain.Agent) ed25519.PublicKey {
	if agent.PublicKey == nil || !domain.AgentStatusPermitsAuth(agent.Status) {
		return nil
	}
	key, err := ed25519key.Decode(*agent.PublicKey, false)
	if err != nil {
		return nil
	}
	return key
}

// aipChallengeBodyOf writes a stored challenge as the body that was issued.
func aipChallengeBodyOf(c *domain.AgentIdentityChallenge) AIPChallengeBody {
	return AIPChallengeBody{
		Challenge: c.Challenge,
		AgentDID:  c.AgentDID,
		Nonce:     c.Nonce,
		IssuedAt:  c.IssuedAt.UTC().Format(time.RFC3339),
		ExpiresAt: c.ExpiresAt.UTC().Format(time.RFC3339),
		IssuerDID: c.IssuerDID,
	}
}
