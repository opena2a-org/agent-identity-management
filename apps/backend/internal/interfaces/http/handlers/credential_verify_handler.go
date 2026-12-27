package handlers

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/pqc"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atx"
)

// credentialCheckResourceType is the resource type of the audit entry of a
// credential check.
const credentialCheckResourceType = "credential"

// maxCredentialNameLength is the longest issuerDid or agentId the route
// repeats from a refused credential, in bytes. A longer one is left out of the
// answer and of the audit entry, as is one that holds a NUL character, which
// the audit log's JSON column does not store.
const maxCredentialNameLength = 256

// HeldRevocationList is the revocation list of another authority that the
// server holds, asked about one agent. infraatc.CachedCRLClient is one: it
// answers from the list held and reads no address.
type HeldRevocationList interface {
	// IsRevoked reports whether the list held names agentDID. An error means
	// no list fit to answer from is held.
	IsRevoked(agentDID string) (bool, error)
}

// CredentialCheckAudit writes the audit entry of a credential check.
// application.AuditService is one.
type CredentialCheckAudit interface {
	LogAction(ctx context.Context, orgID, userID uuid.UUID, action domain.AuditAction, resourceType string,
		resourceID uuid.UUID, ipAddress, userAgent string, metadata map[string]interface{}) error
}

// errNoRevocationListHeld is the answer of the revocation view of a server
// that holds no list of another authority.
var errNoRevocationListHeld = errors.New("the server holds no revocation list of another authority")

// heldListRevocations is the revocation view of a credential check. It
// answers from list by the credential's agentDid, the name the list is keyed
// by, and cannot answer when list is nil. It reads no address.
func heldListRevocations(list HeldRevocationList) atx.RevocationView {
	return atx.RevocationFunc(func(_, agentDID string) (bool, error) {
		if list == nil {
			return false, errNoRevocationListHeld
		}
		return list.IsRevoked(agentDID)
	})
}

// CredentialVerifyHandler serves POST /api/v1/credentials/verify: a check of
// one credential another party issued. It registers no agent, issues no key
// and signs the caller in nowhere.
type CredentialVerifyHandler struct {
	anchors     atx.Anchors
	revocations atx.RevocationView
	audit       CredentialCheckAudit
	// verify is atx.Verify, and now the clock. A test replaces them.
	verify func(credential []byte, anchors atx.Anchors, revocations atx.RevocationView, now time.Time) atx.Result
	now    func() time.Time
}

// NewCredentialVerifyHandler creates the handler. anchors are the issuers the
// route trusts; with none, every credential is answered UNTRUSTED_ISSUER or a
// reason checked before the issuer. list is the revocation list of another
// authority the server holds, nil when it holds none: every credential that
// reaches the revocation check is then answered REVOCATION_UNKNOWN.
func NewCredentialVerifyHandler(anchors atx.Anchors, list HeldRevocationList, audit CredentialCheckAudit) *CredentialVerifyHandler {
	return &CredentialVerifyHandler{
		anchors:     anchors,
		revocations: heldListRevocations(list),
		audit:       audit,
		verify:      atx.Verify,
		now:         time.Now,
	}
}

// credentialVerdict is the answer of the route.
type credentialVerdict struct {
	// Accepted is true when every check of atx.Verify passed.
	Accepted bool `json:"accepted"`
	// Reason is the verifier's reason word, "" when Accepted.
	Reason string `json:"reason"`
	// IssuerDID and AgentID are the credential's issuerDid and agentId. For a
	// refused credential no signature vouches for them, and each is "" when
	// the credential could not be read or the name is not a string of at most
	// maxCredentialNameLength bytes without a NUL character.
	IssuerDID string `json:"issuerDid"`
	AgentID   string `json:"agentId"`
}

// Verify checks the credential in the request body with atx.Verify, under the
// handler's anchors and revocation view, and answers 200 with the verdict. It
// writes one audit entry in the caller's organization before it answers:
// credential_accepted or credential_refused, whose metadata is the verdict.
// When the entry cannot be written the answer is 500 and carries no verdict.
func (h *CredentialVerifyHandler) Verify(c fiber.Ctx) error {
	orgID, userID, err := RequireOrgAndUserID(c)
	if err != nil {
		return err
	}
	credential := c.Body()
	result := h.verify(credential, h.anchors, h.revocations, h.now())

	verdict := credentialVerdict{Accepted: result.Accepted, Reason: string(result.Reason)}
	action := domain.AuditActionCredentialAccepted
	if result.Accepted {
		verdict.IssuerDID, verdict.AgentID = result.IssuerDID, result.AgentID
	} else {
		action = domain.AuditActionCredentialRefused
		verdict.IssuerDID, verdict.AgentID = namesOfRefusedCredential(credential, result.Reason)
	}

	metadata := map[string]interface{}{
		"accepted":  verdict.Accepted,
		"reason":    verdict.Reason,
		"issuerDid": verdict.IssuerDID,
		"agentId":   verdict.AgentID,
	}
	if err := h.audit.LogAction(c.Context(), orgID, userID, action, credentialCheckResourceType, uuid.Nil,
		c.IP(), c.Get("User-Agent"), metadata); err != nil {
		log.Printf("ERROR: credential check: the audit entry was not written: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "The check could not be recorded",
		})
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(verdict)
}

// namesOfRefusedCredential reads issuerDid and agentId from a credential the
// verifier refused with reason. A credential refused as PARSE_ERROR or
// NOT_A_CREDENTIAL has no one reading, and gives neither name.
func namesOfRefusedCredential(credential []byte, reason atx.Reason) (issuerDID, agentID string) {
	if reason == atx.ReasonParseError || reason == atx.ReasonNotCredential {
		return "", ""
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(credential, &members); err != nil {
		return "", ""
	}
	name := func(member string) string {
		var value string
		if err := json.Unmarshal(members[member], &value); err != nil ||
			len(value) > maxCredentialNameLength || strings.ContainsRune(value, 0) {
			return ""
		}
		return value
	}
	return name("issuerDid"), name("agentId")
}

// credentialTrustAnchor is one issuer of CREDENTIAL_TRUST_ANCHORS. Its keys
// have the form an issuer's discovery document lists them in.
type credentialTrustAnchor struct {
	IssuerDID  string `json:"issuerDid"`
	PublicKeys []struct {
		KeyID        string `json:"keyId"`
		Algorithm    string `json:"algorithm"`
		PublicKeyHex string `json:"publicKeyHex"`
	} `json:"publicKeys"`
}

// ParseCredentialTrustAnchors reads the value of CREDENTIAL_TRUST_ANCHORS: a
// JSON array of issuers, each an object with a string issuerDid and an array
// publicKeys of objects with algorithm ("Ed25519" or "ML-DSA-65"),
// publicKeyHex (the raw key in hex: 32 bytes for Ed25519, 1952 for ML-DSA-65)
// and, when present, keyId. The empty value gives no anchor. An issuer
// without a name or without a key, a key of another algorithm or length, and
// an issuer named twice are errors; an error names the issuer's place in the
// array and never quotes a key.
func ParseCredentialTrustAnchors(raw string) (atx.Anchors, error) {
	if raw == "" {
		return atx.Anchors{}, nil
	}
	listed := make([]credentialTrustAnchor, 0)
	if err := json.Unmarshal([]byte(raw), &listed); err != nil {
		return atx.Anchors{}, errors.New("CREDENTIAL_TRUST_ANCHORS is not a JSON array of issuers")
	}
	var anchors atx.Anchors
	named := map[string]bool{}
	for i, entry := range listed {
		if entry.IssuerDID == "" {
			return atx.Anchors{}, fmt.Errorf("CREDENTIAL_TRUST_ANCHORS: issuer %d has no issuerDid", i)
		}
		if named[entry.IssuerDID] {
			return atx.Anchors{}, fmt.Errorf("CREDENTIAL_TRUST_ANCHORS: issuer %d is named twice", i)
		}
		named[entry.IssuerDID] = true
		if len(entry.PublicKeys) == 0 {
			return atx.Anchors{}, fmt.Errorf("CREDENTIAL_TRUST_ANCHORS: issuer %d has no publicKeys", i)
		}
		issuer := atx.Issuer{DID: entry.IssuerDID}
		for j, key := range entry.PublicKeys {
			public, err := hex.DecodeString(key.PublicKeyHex)
			if err != nil {
				return atx.Anchors{}, fmt.Errorf("CREDENTIAL_TRUST_ANCHORS: issuer %d, key %d: publicKeyHex is not hex", i, j)
			}
			switch {
			case key.Algorithm == atx.AlgorithmEd25519 && len(public) == 32:
			case key.Algorithm == atx.AlgorithmMLDSA65 && len(public) == pqc.MLDSA65PublicKeySize:
			case key.Algorithm == atx.AlgorithmEd25519 || key.Algorithm == atx.AlgorithmMLDSA65:
				return atx.Anchors{}, fmt.Errorf("CREDENTIAL_TRUST_ANCHORS: issuer %d, key %d: a key of %d bytes is not an %s key",
					i, j, len(public), key.Algorithm)
			default:
				return atx.Anchors{}, fmt.Errorf("CREDENTIAL_TRUST_ANCHORS: issuer %d, key %d: algorithm is not %s or %s",
					i, j, atx.AlgorithmEd25519, atx.AlgorithmMLDSA65)
			}
			issuer.Keys = append(issuer.Keys, atx.Key{KeyID: key.KeyID, Algorithm: key.Algorithm, Public: public})
		}
		anchors.Issuers = append(anchors.Issuers, issuer)
	}
	return anchors, nil
}
