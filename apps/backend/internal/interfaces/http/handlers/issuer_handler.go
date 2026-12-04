package handlers

import (
	"crypto/ed25519"
	"encoding/hex"

	"github.com/gofiber/fiber/v3"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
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
)

// issuerDiscoveryKey is one member of the discovery document's publicKeys.
type issuerDiscoveryKey struct {
	KeyID        string `json:"keyId"`
	Algorithm    string `json:"algorithm"`
	PublicKeyHex string `json:"publicKeyHex"`
	Status       string `json:"status"`
}

// issuerDiscoveryDocument is the discovery document. The list client in
// infrastructure/atc/crl_client.go reads endpoints.revocations and, of each
// key, keyId, algorithm and publicKeyHex.
type issuerDiscoveryDocument struct {
	Endpoints struct {
		Revocations string `json:"revocations"`
		JWKS        string `json:"jwks"`
	} `json:"endpoints"`
	PublicKeys []issuerDiscoveryKey `json:"publicKeys"`
}

// IssuerHandler serves the discovery document of this server's issuer and its
// signed revocation list.
type IssuerHandler struct {
	discovery issuerDiscoveryDocument
	list      *application.IssuerRevocationList
}

// NewIssuerHandler returns a handler that serves the ATC-issuer keys of ring
// and the list list holds. The document is built once from the key ring, so
// serving it reads no storage. It lists the issuer's active key and then its
// retired keys, and no key of another purpose: a reader accepts a list signed
// by any key the document lists.
func NewIssuerHandler(ring *crypto.SigningKeyRing, list *application.IssuerRevocationList) *IssuerHandler {
	h := &IssuerHandler{list: list}
	h.discovery.Endpoints.Revocations = IssuerRevocationListPath
	h.discovery.Endpoints.JWKS = issuerJWKSPath
	h.discovery.PublicKeys = []issuerDiscoveryKey{issuerKey(ring.Key(crypto.PurposeATCIssuer).PublicKey(), "active")}
	for _, retired := range ring.RetiredPublicKeys(crypto.PurposeATCIssuer) {
		h.discovery.PublicKeys = append(h.discovery.PublicKeys, issuerKey(retired, "retired"))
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
// revocation list and key set are, and each public key of the issuer with its
// keyId (the kid of the key set) and its algorithm. The document is not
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
