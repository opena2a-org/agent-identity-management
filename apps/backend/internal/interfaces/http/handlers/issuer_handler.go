package handlers

import (
	"crypto/ed25519"
	"encoding/hex"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	atcdomain "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/atc"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

const (
	// IssuerDiscoveryPath is where the issuer's discovery document is served.
	IssuerDiscoveryPath = infraatc.IssuerDiscoveryPath
	// IssuerRevocationListPath is where the issuer's signed revocation list
	// is served, and what the discovery document names as
	// endpoints.revocations. It is written without a host, and a reader
	// resolves it against the address it read the document at.
	IssuerRevocationListPath = "/.well-known/atp/revocations"
	// issuerJWKSPath is the key set the document names as endpoints.jwks.
	issuerJWKSPath = "/.well-known/jwks.json"

	// IssuerRevocationScopeStatement is what the revocation list covers. The
	// discovery document serves it as revocationScope.statement, and the
	// guide's issuer section carries the same words.
	IssuerRevocationScopeStatement = "This list covers only the Agent Trust Credentials (ATCs) of this issuer, which live at most one hour. It must not be used to judge an agent or any other credential."

	// issuerRevocationScopeCredential is revocationScope.credential: the one
	// kind of credential the list covers.
	issuerRevocationScopeCredential = "atc"
)

// issuerDiscoveryKey is one member of the discovery document's publicKeys.
type issuerDiscoveryKey struct {
	KeyID        string `json:"keyId"`
	Algorithm    string `json:"algorithm"`
	PublicKeyHex string `json:"publicKeyHex"`
	Status       string `json:"status"`
}

// issuerRevocationScope is the discovery document's revocationScope: the kind
// of credential the list covers, the longest life the verifier accepts for
// one (atcdomain.MaxTTL), how long an entry stays on the list
// (application.IssuerRevocationEntryLife), both in seconds, and the statement
// IssuerRevocationScopeStatement.
type issuerRevocationScope struct {
	Credential               string `json:"credential"`
	MaxCredentialLifeSeconds int64  `json:"maxCredentialLifeSeconds"`
	EntryLifeSeconds         int64  `json:"entryLifeSeconds"`
	Statement                string `json:"statement"`
}

// issuerDiscoveryDocument is the discovery document. The list client in
// infrastructure/atc/crl_client.go reads endpoints.revocations and, of each
// key, keyId, algorithm and publicKeyHex.
type issuerDiscoveryDocument struct {
	Endpoints struct {
		Revocations string `json:"revocations"`
		JWKS        string `json:"jwks"`
	} `json:"endpoints"`
	PublicKeys      []issuerDiscoveryKey  `json:"publicKeys"`
	RevocationScope issuerRevocationScope `json:"revocationScope"`
}

// IssuerHandler serves the discovery document of this server's issuer and its
// signed revocation list.
type IssuerHandler struct {
	discovery issuerDiscoveryDocument
	list      *application.IssuerRevocationList
}

// NewIssuerHandler returns a handler that serves the active ATC-issuer key of
// ring and the list list holds. The document is built once from the key ring,
// so serving it reads no storage. publicKeys holds one key, the issuer's
// active key, which signs the list: a reader accepts a list signed by any key
// the document lists, so it lists no retired key and no key of another
// purpose. Retired keys stay in the key set at endpoints.jwks.
func NewIssuerHandler(ring *crypto.SigningKeyRing, list *application.IssuerRevocationList) *IssuerHandler {
	h := &IssuerHandler{list: list}
	h.discovery.Endpoints.Revocations = IssuerRevocationListPath
	h.discovery.Endpoints.JWKS = issuerJWKSPath
	h.discovery.PublicKeys = []issuerDiscoveryKey{issuerKey(ring.Key(crypto.PurposeATCIssuer).PublicKey(), "active")}
	h.discovery.RevocationScope = issuerRevocationScope{
		Credential:               issuerRevocationScopeCredential,
		MaxCredentialLifeSeconds: int64(atcdomain.MaxTTL / time.Second),
		EntryLifeSeconds:         int64(application.IssuerRevocationEntryLife / time.Second),
		Statement:                IssuerRevocationScopeStatement,
	}
	return h
}

func issuerKey(public ed25519.PublicKey, status string) issuerDiscoveryKey {
	return issuerDiscoveryKey{
		KeyID:        crypto.SigningKeyID(public),
		Algorithm:    infraatc.CRLAlgorithmEd25519,
		PublicKeyHex: hex.EncodeToString(public),
		Status:       status,
	}
}

// GetDiscovery serves GET /.well-known/atp: where the issuer's signed
// revocation list and key set are, the issuer's active public key with its
// keyId (the kid of the key set) and its algorithm, and what the list covers.
// The document is not
// signed, carries no private key material and needs no authentication.
func (h *IssuerHandler) GetDiscovery(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "public, max-age=300")
	return c.JSON(h.discovery)
}

// GetRevocationList serves GET /.well-known/atp/revocations: the list held,
// signed by the issuer key when it was built. A request builds and signs
// nothing. It needs no authentication. A request whose If-None-Match is the
// ETag of the list held is answered 304, and a request made while no list is
// held 503.
func (h *IssuerHandler) GetRevocationList(c fiber.Ctx) error {
	held := h.list.Held()
	if held == nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"error": "The signed revocation list is not built yet",
		})
	}
	c.Set(fiber.HeaderCacheControl, "no-cache")
	c.Set(fiber.HeaderETag, held.ETag)
	if c.Get(fiber.HeaderIfNoneMatch) == held.ETag {
		return c.SendStatus(fiber.StatusNotModified)
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(held.Body)
}
