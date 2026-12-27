package application

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// MachineStore is what MachineService asks of its store
// (repository.MachineRepository).
type MachineStore interface {
	// CreateEnrollmentToken stores a minted token's record.
	CreateEnrollmentToken(ctx context.Context, token *domain.MachineEnrollmentToken) error
	// EnrollMachine spends one use of the token with this hash and stores the
	// machine in the token's organization, in one transaction. A machine with
	// the same key in that organization is the same machine: its name, tools
	// and last-seen time are replaced. It answers
	// domain.ErrMachineEnrollmentTokenUnknown, ...Expired or ...UsedUp for the
	// token and domain.ErrMachineSuspended or ErrMachineRemoved for a known
	// machine that is not active; a refused enrolment spends no use.
	EnrollMachine(ctx context.Context, tokenHash []byte, machine *domain.Machine, now time.Time) (*domain.Machine, error)
	// GetMachine reads a machine by its id, or domain.ErrMachineNotFound.
	GetMachine(ctx context.Context, id uuid.UUID) (*domain.Machine, error)
	// ListMachines reads the machines of one organization, the oldest first.
	ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*domain.Machine, error)
	// SetMachineState sets the state of a machine of the organization, or
	// answers domain.ErrMachineNotFound.
	SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state string) (*domain.Machine, error)
	// TouchMachine sets the last-seen time of a machine of the organization.
	TouchMachine(ctx context.Context, organizationID, id uuid.UUID, at time.Time) error
	// GetScanPolicy reads the organization's policy, or domain.ErrScanPolicyNotFound.
	GetScanPolicy(ctx context.Context, organizationID uuid.UUID) (*domain.ScanPolicy, error)
	// PutScanPolicy replaces the organization's policy and answers it with
	// its new version, one more than the last.
	PutScanPolicy(ctx context.Context, organizationID uuid.UUID, ignores, waivers, thresholds json.RawMessage, at time.Time) (*domain.ScanPolicy, error)
}

// The reason codes of a refusal. A tool can branch on the code and print the
// message beside it.
const (
	MachineReasonInvalidPublicKey  = "invalid_public_key"
	MachineReasonInvalidName       = "invalid_name"
	MachineReasonInvalidTools      = "invalid_tools"
	MachineReasonInvalidToken      = "invalid_token_request"
	MachineReasonInvalidPolicy     = "invalid_policy"
	MachineReasonInvalidState      = "invalid_state_change"
	MachineReasonBadKeyProof       = "bad_key_proof"
	MachineReasonStaleTimestamp    = "stale_timestamp"
	MachineReasonTokenUnknown      = "token_unknown"
	MachineReasonTokenExpired      = "token_expired"
	MachineReasonTokenUsedUp       = "token_used_up"
	MachineReasonMachineUnknown    = "machine_unknown"
	MachineReasonMachineSuspended  = "machine_suspended"
	MachineReasonMachineRemoved    = "machine_removed"
	MachineReasonWrongOrganization = "wrong_organization"
)

// MachineRefusal is a request the service refused. Reason is a code of the
// list above and Message a sentence a tool can print. Neither holds a token,
// a key or the name of another organization.
type MachineRefusal struct {
	Reason  string
	Message string
}

func (r *MachineRefusal) Error() string { return r.Reason + ": " + r.Message }

// Invalid reports whether the refusal is about what the request says (a 400)
// and not about who asks (a 403).
func (r *MachineRefusal) Invalid() bool {
	switch r.Reason {
	case MachineReasonInvalidPublicKey, MachineReasonInvalidName, MachineReasonInvalidTools,
		MachineReasonInvalidToken, MachineReasonInvalidPolicy:
		return true
	}
	return false
}

func refuseMachine(reason, message string) *MachineRefusal {
	return &MachineRefusal{Reason: reason, Message: message}
}

// The bounds of a token and of what a machine may send.
const (
	MachineEnrollmentTokenMaxUses     = 10000
	MachineEnrollmentTokenMinLifetime = time.Minute
	MachineEnrollmentTokenMaxLifetime = 30 * 24 * time.Hour

	machineNameMaxLen      = 128
	machineToolsMax        = 64
	machineToolFieldMaxLen = 64
	// scanPolicyMaxBytes bounds the three parts of a policy together.
	scanPolicyMaxBytes = 256 * 1024

	machineEnrollmentTokenSecretBytes = 32
)

var machineToolName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@/+-]*$`)

// MachineService holds the enrolled machines of the organizations, mints the
// tokens that admit them, and serves each organization's scan policy to its
// own machines.
type MachineService struct {
	store MachineStore
	now   func() time.Time
}

// NewMachineService creates the service.
func NewMachineService(store MachineStore) *MachineService {
	return &MachineService{store: store, now: time.Now}
}

// MintEnrollmentToken mints a token that admits up to maxUses machines to the
// organization until lifetime has passed. It answers the stored record and
// the token text; the text is not stored and cannot be read again.
func (s *MachineService) MintEnrollmentToken(ctx context.Context, organizationID uuid.UUID, maxUses int, lifetime time.Duration) (*domain.MachineEnrollmentToken, string, error) {
	if maxUses < 1 || maxUses > MachineEnrollmentTokenMaxUses {
		return nil, "", refuseMachine(MachineReasonInvalidToken, fmt.Sprintf("maxUses must be from 1 to %d", MachineEnrollmentTokenMaxUses))
	}
	if lifetime < MachineEnrollmentTokenMinLifetime || lifetime > MachineEnrollmentTokenMaxLifetime {
		return nil, "", refuseMachine(MachineReasonInvalidToken, fmt.Sprintf("expiresInSeconds must be from %d to %d",
			int(MachineEnrollmentTokenMinLifetime/time.Second), int(MachineEnrollmentTokenMaxLifetime/time.Second)))
	}
	secret := make([]byte, machineEnrollmentTokenSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return nil, "", fmt.Errorf("make a machine enrolment token: %w", err)
	}
	text := domain.MachineEnrollmentTokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	now := s.now().UTC()
	token := &domain.MachineEnrollmentToken{
		ID:             uuid.New(),
		OrganizationID: organizationID,
		TokenHash:      domain.HashMachineEnrollmentToken(text),
		MaxUses:        maxUses,
		ExpiresAt:      now.Add(lifetime),
		CreatedAt:      now,
	}
	if err := s.store.CreateEnrollmentToken(ctx, token); err != nil {
		return nil, "", err
	}
	return token, text, nil
}

// MachineEnrollRequest is what a machine sends to enrol.
type MachineEnrollRequest struct {
	Token     string
	PublicKey string
	Proof     string
	Name      string
	Tools     []domain.MachineTool
}

// Enroll admits a machine by an enrolment token. The machine proves the key
// it sends by signing domain.MachineEnrollProofMessage with it. The
// organization is the token's; the request names none.
func (s *MachineService) Enroll(ctx context.Context, req MachineEnrollRequest) (*domain.Machine, error) {
	key, refusal := machinePublicKey(req.PublicKey)
	if refusal != nil {
		return nil, refusal
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > machineNameMaxLen || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, refuseMachine(MachineReasonInvalidName, fmt.Sprintf("name must be 1 to %d characters with no control character", machineNameMaxLen))
	}
	tools, refusal := machineTools(req.Tools)
	if refusal != nil {
		return nil, refusal
	}
	if !strings.HasPrefix(req.Token, domain.MachineEnrollmentTokenPrefix) {
		return nil, refuseMachine(MachineReasonTokenUnknown, "the enrolment token is not known to this server")
	}
	if !machineSignatureHolds(key, domain.MachineEnrollProofMessage(req.Token, req.PublicKey), req.Proof) {
		return nil, refuseMachine(MachineReasonBadKeyProof, "the proof is not a signature of the enrolment message by the public key sent")
	}

	now := s.now().UTC()
	machine, err := s.store.EnrollMachine(ctx, domain.HashMachineEnrollmentToken(req.Token), &domain.Machine{
		ID:          uuid.New(),
		PublicKey:   req.PublicKey,
		Name:        name,
		Tools:       tools,
		FirstSeenAt: now,
		LastSeenAt:  now,
		State:       domain.MachineStateActive,
	}, now)
	if err != nil {
		if refusal := machineStoreRefusal(err); refusal != nil {
			return nil, refusal
		}
		return nil, err
	}
	return machine, nil
}

// machineStoreRefusal turns a store's refusal into its reason and message, or
// answers nil for an error that is the server's.
func machineStoreRefusal(err error) *MachineRefusal {
	switch {
	case errors.Is(err, domain.ErrMachineEnrollmentTokenUnknown):
		return refuseMachine(MachineReasonTokenUnknown, "the enrolment token is not known to this server")
	case errors.Is(err, domain.ErrMachineEnrollmentTokenExpired):
		return refuseMachine(MachineReasonTokenExpired, "the enrolment token has expired; ask an administrator for a new one")
	case errors.Is(err, domain.ErrMachineEnrollmentTokenUsedUp):
		return refuseMachine(MachineReasonTokenUsedUp, "the enrolment token has no use left; ask an administrator for a new one")
	case errors.Is(err, domain.ErrMachineSuspended):
		return refuseMachine(MachineReasonMachineSuspended, "this machine is suspended by an administrator of its organization")
	case errors.Is(err, domain.ErrMachineRemoved):
		return refuseMachine(MachineReasonMachineRemoved, "this machine was removed by an administrator of its organization")
	case errors.Is(err, domain.ErrMachineNotFound):
		return refuseMachine(MachineReasonMachineUnknown, "this machine is not enrolled with this server")
	}
	return nil
}

func machinePublicKey(text string) (ed25519.PublicKey, *MachineRefusal) {
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, refuseMachine(MachineReasonInvalidPublicKey, "publicKey must be the standard base64 of a 32-byte Ed25519 public key")
	}
	return ed25519.PublicKey(raw), nil
}

func machineSignatureHolds(key ed25519.PublicKey, message []byte, proof string) bool {
	signature, err := base64.StdEncoding.DecodeString(proof)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(key, message, signature)
}

// machineTools checks the tools a machine reported and answers them trimmed.
// Any tool name passes that is made of letters, digits and . _ @ / + -; none
// is known to the server.
func machineTools(in []domain.MachineTool) ([]domain.MachineTool, *MachineRefusal) {
	if len(in) > machineToolsMax {
		return nil, refuseMachine(MachineReasonInvalidTools, fmt.Sprintf("tools holds at most %d entries", machineToolsMax))
	}
	out := make([]domain.MachineTool, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, tool := range in {
		name, version := strings.TrimSpace(tool.Name), strings.TrimSpace(tool.Version)
		if len(name) > machineToolFieldMaxLen || !machineToolName.MatchString(name) {
			return nil, refuseMachine(MachineReasonInvalidTools, fmt.Sprintf("a tool name is 1 to %d letters, digits and . _ @ / + -", machineToolFieldMaxLen))
		}
		if len(version) > machineToolFieldMaxLen || strings.IndexFunc(version, unicode.IsControl) >= 0 {
			return nil, refuseMachine(MachineReasonInvalidTools, fmt.Sprintf("a tool version is at most %d characters with no control character", machineToolFieldMaxLen))
		}
		if seen[name] {
			return nil, refuseMachine(MachineReasonInvalidTools, "a tool is named once")
		}
		seen[name] = true
		out = append(out, domain.MachineTool{Name: name, Version: version})
	}
	return out, nil
}

// ScanPolicyDocument is an organization's scan policy as one document. Hash
// is "sha256:" and the hex SHA-256 of the JSON object of ignores, thresholds,
// version and waivers, with the keys of every object sorted and no space
// between tokens. UpdatedAt is nil for the empty policy.
type ScanPolicyDocument struct {
	OrganizationID string          `json:"organizationId"`
	Version        int             `json:"version"`
	Hash           string          `json:"hash"`
	Ignores        json.RawMessage `json:"ignores"`
	Waivers        json.RawMessage `json:"waivers"`
	Thresholds     json.RawMessage `json:"thresholds"`
	UpdatedAt      *time.Time      `json:"updatedAt"`
}

// canonicalJSON re-encodes a JSON value with the keys of every object sorted,
// no space between tokens and every number as it was written.
func canonicalJSON(raw json.RawMessage) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("more than one JSON value")
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

// scanPolicyDocument makes the document of a stored policy.
func scanPolicyDocument(policy *domain.ScanPolicy) (*ScanPolicyDocument, error) {
	doc := &ScanPolicyDocument{OrganizationID: policy.OrganizationID.String(), Version: policy.Version}
	var err error
	if doc.Ignores, err = canonicalJSON(policy.Ignores); err != nil {
		return nil, fmt.Errorf("read the ignores of a scan policy: %w", err)
	}
	if doc.Waivers, err = canonicalJSON(policy.Waivers); err != nil {
		return nil, fmt.Errorf("read the waivers of a scan policy: %w", err)
	}
	if doc.Thresholds, err = canonicalJSON(policy.Thresholds); err != nil {
		return nil, fmt.Errorf("read the thresholds of a scan policy: %w", err)
	}
	hashed := fmt.Sprintf(`{"ignores":%s,"thresholds":%s,"version":%d,"waivers":%s}`, doc.Ignores, doc.Thresholds, doc.Version, doc.Waivers)
	sum := sha256.Sum256([]byte(hashed))
	doc.Hash = "sha256:" + hex.EncodeToString(sum[:])
	if !policy.UpdatedAt.IsZero() {
		at := policy.UpdatedAt.UTC()
		doc.UpdatedAt = &at
	}
	return doc, nil
}

// GetScanPolicy answers the organization's policy, the empty one when it has
// set none.
func (s *MachineService) GetScanPolicy(ctx context.Context, organizationID uuid.UUID) (*ScanPolicyDocument, error) {
	policy, err := s.store.GetScanPolicy(ctx, organizationID)
	if errors.Is(err, domain.ErrScanPolicyNotFound) {
		policy, err = domain.EmptyScanPolicy(organizationID), nil
	}
	if err != nil {
		return nil, err
	}
	return scanPolicyDocument(policy)
}

// ScanPolicyInput is the three parts of a policy an administrator sets. A
// part left out is empty.
type ScanPolicyInput struct {
	Ignores    json.RawMessage
	Waivers    json.RawMessage
	Thresholds json.RawMessage
}

// scanPolicyPart checks one part: absent or null is the empty value, and
// anything else must be a JSON value that opens with the given bracket.
func scanPolicyPart(raw json.RawMessage, name string, open byte, empty string) (json.RawMessage, *MachineRefusal) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return json.RawMessage(empty), nil
	}
	kind := "a JSON array"
	if open == '{' {
		kind = "a JSON object"
	}
	if trimmed[0] != open {
		return nil, refuseMachine(MachineReasonInvalidPolicy, name+" must be "+kind)
	}
	canonical, err := canonicalJSON(trimmed)
	if err != nil {
		return nil, refuseMachine(MachineReasonInvalidPolicy, name+" must be "+kind)
	}
	return canonical, nil
}

// PutScanPolicy replaces the organization's policy and answers the new
// document, whose version is one more than the last.
func (s *MachineService) PutScanPolicy(ctx context.Context, organizationID uuid.UUID, in ScanPolicyInput) (*ScanPolicyDocument, error) {
	ignores, refusal := scanPolicyPart(in.Ignores, "ignores", '[', `[]`)
	if refusal != nil {
		return nil, refusal
	}
	waivers, refusal := scanPolicyPart(in.Waivers, "waivers", '[', `[]`)
	if refusal != nil {
		return nil, refusal
	}
	thresholds, refusal := scanPolicyPart(in.Thresholds, "thresholds", '{', `{}`)
	if refusal != nil {
		return nil, refusal
	}
	if len(ignores)+len(waivers)+len(thresholds) > scanPolicyMaxBytes {
		return nil, refuseMachine(MachineReasonInvalidPolicy, fmt.Sprintf("the policy is larger than %d bytes", scanPolicyMaxBytes))
	}
	policy, err := s.store.PutScanPolicy(ctx, organizationID, ignores, waivers, thresholds, s.now().UTC())
	if err != nil {
		return nil, err
	}
	return scanPolicyDocument(policy)
}

// MachinePolicyRequest is what an enrolled machine sends to read its
// organization's scan policy. Signature is the machine's signature of
// domain.MachinePolicyProofMessage over the three other fields.
type MachinePolicyRequest struct {
	OrganizationID uuid.UUID
	MachineID      uuid.UUID
	Timestamp      string
	Signature      string
}

// ReadScanPolicy answers the scan policy of the machine's own organization.
// The machine proves its key by a signature over the organization, its id and
// a timestamp within domain.MachineProofWindow of now. A machine reads only
// the policy of the organization it enrolled with: a request that names
// another is refused, whatever it signed. A suspended or removed machine is
// refused with its reason.
func (s *MachineService) ReadScanPolicy(ctx context.Context, req MachinePolicyRequest) (*ScanPolicyDocument, error) {
	machine, err := s.store.GetMachine(ctx, req.MachineID)
	if err != nil {
		if refusal := machineStoreRefusal(err); refusal != nil {
			return nil, refusal
		}
		return nil, err
	}
	key, refusal := machinePublicKey(machine.PublicKey)
	if refusal != nil {
		return nil, fmt.Errorf("the stored key of machine %s is not an Ed25519 public key", machine.ID)
	}
	if !machineSignatureHolds(key, domain.MachinePolicyProofMessage(req.OrganizationID, req.MachineID, req.Timestamp), req.Signature) {
		return nil, refuseMachine(MachineReasonBadKeyProof, "the signature is not the machine's signature of the scan policy message")
	}
	now := s.now()
	signedAt, err := time.Parse(time.RFC3339, req.Timestamp)
	if err != nil || signedAt.Before(now.Add(-domain.MachineProofWindow)) || signedAt.After(now.Add(domain.MachineProofWindow)) {
		return nil, refuseMachine(MachineReasonStaleTimestamp, fmt.Sprintf("timestamp must be RFC 3339 and within %d minutes of the server's clock",
			int(domain.MachineProofWindow/time.Minute)))
	}
	// The organization boundary: the policy read is the requested
	// organization's, so the request must name the machine's own.
	if machine.OrganizationID != req.OrganizationID {
		return nil, refuseMachine(MachineReasonWrongOrganization, "this machine is not enrolled with that organization")
	}
	switch machine.State {
	case domain.MachineStateActive:
	case domain.MachineStateSuspended:
		return nil, machineStoreRefusal(domain.ErrMachineSuspended)
	default:
		return nil, machineStoreRefusal(domain.ErrMachineRemoved)
	}
	doc, err := s.GetScanPolicy(ctx, req.OrganizationID)
	if err != nil {
		return nil, err
	}
	if err := s.store.TouchMachine(ctx, machine.OrganizationID, machine.ID, now.UTC()); err != nil {
		return nil, err
	}
	return doc, nil
}

// ListMachines answers the machines of the organization, the oldest first.
func (s *MachineService) ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*domain.Machine, error) {
	return s.store.ListMachines(ctx, organizationID)
}

// GetMachine reads a machine by its id. The caller checks the organization.
func (s *MachineService) GetMachine(ctx context.Context, id uuid.UUID) (*domain.Machine, error) {
	return s.store.GetMachine(ctx, id)
}

// SetMachineState suspends, resumes or removes a machine of the
// organization. Removed is final: a removed machine enrols again with a new
// key.
func (s *MachineService) SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state string) (*domain.Machine, error) {
	if !domain.ValidMachineState(state) {
		return nil, refuseMachine(MachineReasonInvalidState, "state must be active, suspended or removed")
	}
	machine, err := s.store.GetMachine(ctx, id)
	if err != nil {
		return nil, err
	}
	if machine.OrganizationID != organizationID {
		return nil, domain.ErrMachineNotFound
	}
	if machine.State == domain.MachineStateRemoved && state != domain.MachineStateRemoved {
		return nil, refuseMachine(MachineReasonInvalidState, "a removed machine stays removed; it enrols again with a new key")
	}
	return s.store.SetMachineState(ctx, organizationID, id, state)
}
