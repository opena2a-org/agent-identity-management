package application

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto/ed25519key"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Limits of what a machine and an administrator may send.
const (
	// MachineTokenPrefix starts every machine enrolment token.
	MachineTokenPrefix = "aim_enroll_"

	MachineTokenMaxUses        = 10000
	MachineTokenMinLifetime    = time.Minute
	MachineTokenMaxLifetime    = 30 * 24 * time.Hour
	MachineNameMaxLength       = 200
	MachineToolsMax            = 50
	MachineToolFieldMaxLength  = 100
	ScanPolicyDocumentMaxBytes = 256 * 1024
)

// MachineRequestError is a request the machine service refuses for what it
// says. Reason is safe to show the caller.
type MachineRequestError struct{ Reason string }

func (e *MachineRequestError) Error() string { return e.Reason }

func machineRefusal(reason string) error { return &MachineRequestError{Reason: reason} }

// MachineService enrols machines by an organization's enrolment token and
// serves an organization's scan policy to its machines. It names no tool: a
// scanner, a secrets tool and a browser extension enrol and read the same way.
type MachineService struct {
	store domain.MachineStore
	now   func() time.Time
}

// NewMachineService creates the service.
func NewMachineService(store domain.MachineStore) *MachineService {
	return &MachineService{store: store, now: time.Now}
}

// SetClock replaces the service's clock. Tests use it.
func (s *MachineService) SetClock(now func() time.Time) { s.now = now }

// MintEnrollmentToken makes a token that admits at most maxUses machines into
// the organization until lifetime has passed. The token's text is answered
// once and only its SHA-256 is stored.
func (s *MachineService) MintEnrollmentToken(ctx context.Context, organizationID uuid.UUID, maxUses int, lifetime time.Duration) (string, *domain.MachineEnrollmentToken, error) {
	if maxUses < 1 || maxUses > MachineTokenMaxUses {
		return "", nil, machineRefusal("maxUses must be from 1 to 10000")
	}
	if lifetime < MachineTokenMinLifetime || lifetime > MachineTokenMaxLifetime {
		return "", nil, machineRefusal("expiresInSeconds must be from 60 to 2592000 (30 days)")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", nil, err
	}
	text := MachineTokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	now := s.now().UTC()
	token := &domain.MachineEnrollmentToken{
		ID:             uuid.New(),
		OrganizationID: organizationID,
		TokenHash:      sha256.Sum256([]byte(text)),
		MaxUses:        maxUses,
		ExpiresAt:      now.Add(lifetime),
		CreatedAt:      now,
	}
	if err := s.store.CreateEnrollmentToken(ctx, token); err != nil {
		return "", nil, err
	}
	return text, token, nil
}

// MachineEnrollment is what a machine sends to enrol.
type MachineEnrollment struct {
	Token     string
	PublicKey string // standard base64 of the 32 bytes of an Ed25519 public key
	Name      string
	Tools     []domain.MachineTool
	Timestamp int64  // Unix seconds, the time the machine signed
	Signature string // standard base64, over domain.MachineEnrollProofMessage
}

// Enroll admits a machine into the organization of its token. The machine
// shows it holds the key it sends by a signature; a token that is unknown,
// expired or used up admits nobody and the error says which.
func (s *MachineService) Enroll(ctx context.Context, in MachineEnrollment) (*domain.Machine, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > MachineNameMaxLength {
		return nil, machineRefusal("name is required and holds at most 200 characters")
	}
	if len(in.Tools) > MachineToolsMax {
		return nil, machineRefusal("tools holds at most 50 entries")
	}
	tools := make([]domain.MachineTool, 0, len(in.Tools))
	for _, tool := range in.Tools {
		if tool.Name == "" || utf8.RuneCountInString(tool.Name) > MachineToolFieldMaxLength ||
			utf8.RuneCountInString(tool.Version) > MachineToolFieldMaxLength {
			return nil, machineRefusal("each tool needs a name, and a name and a version hold at most 100 characters")
		}
		tools = append(tools, tool)
	}
	key, err := ed25519key.Decode(in.PublicKey, true)
	if err != nil {
		return nil, machineRefusal("publicKey must be the standard base64 of an Ed25519 public key")
	}
	if in.Token == "" {
		return nil, machineRefusal("token is required")
	}
	now := s.now().UTC()
	tokenHash := sha256.Sum256([]byte(in.Token))
	if !machineProofHolds(key, domain.MachineEnrollProofMessage(tokenHash, in.PublicKey, in.Timestamp), in.Timestamp, in.Signature, now) {
		return nil, domain.ErrMachineBadProof
	}
	machine := &domain.Machine{
		ID:          uuid.New(),
		PublicKey:   key,
		Name:        name,
		Tools:       tools,
		FirstSeenAt: now,
		LastSeenAt:  now,
		State:       domain.MachineStateActive,
	}
	if err := s.store.EnrollMachine(ctx, tokenHash, now, machine); err != nil {
		return nil, err
	}
	return machine, nil
}

// machineProofHolds reports whether signature is the key's signature of
// message and the signed time is within domain.MachineProofWindow of now.
func machineProofHolds(key ed25519.PublicKey, message []byte, timestamp int64, signature string, now time.Time) bool {
	signed := time.Unix(timestamp, 0)
	if signed.Before(now.Add(-domain.MachineProofWindow)) || signed.After(now.Add(domain.MachineProofWindow)) {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || len(raw) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(key, message, raw)
}

// ReadPolicy answers the scan policy of the organization a machine is
// enrolled in. The machine names its organization and itself and signs both
// with a time. A machine that is not of the organization it names is answered
// as an unknown machine, whatever it signed: a machine of one organization
// never reads another's policy. The state is told only to a caller that
// proved the key, so nobody else learns that a machine is suspended or
// removed. An organization that wrote no policy has the empty one, version 0.
func (s *MachineService) ReadPolicy(ctx context.Context, organizationID, machineID uuid.UUID, timestamp int64, signature string) (*domain.ScanPolicy, error) {
	machine, err := s.store.GetMachine(ctx, machineID)
	if err != nil {
		if errors.Is(err, domain.ErrMachineNotFound) {
			return nil, domain.ErrMachineBadProof
		}
		return nil, err
	}
	// The organization boundary of the policy read.
	if machine.OrganizationID != organizationID {
		return nil, domain.ErrMachineBadProof
	}
	now := s.now().UTC()
	if !machineProofHolds(machine.PublicKey, domain.MachinePolicyProofMessage(organizationID, machineID, timestamp), timestamp, signature, now) {
		return nil, domain.ErrMachineBadProof
	}
	switch machine.State {
	case domain.MachineStateActive:
	case domain.MachineStateSuspended:
		return nil, domain.ErrMachineSuspended
	default:
		return nil, domain.ErrMachineRemoved
	}
	if err := s.store.TouchMachine(ctx, machine.OrganizationID, machine.ID, now); err != nil {
		return nil, err
	}
	return s.GetPolicy(ctx, machine.OrganizationID)
}

// GetPolicy answers the organization's scan policy, or the empty policy with
// version 0 when it wrote none.
func (s *MachineService) GetPolicy(ctx context.Context, organizationID uuid.UUID) (*domain.ScanPolicy, error) {
	policy, err := s.store.GetScanPolicy(ctx, organizationID)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return &domain.ScanPolicy{OrganizationID: organizationID, Version: 0, Document: json.RawMessage(domain.EmptyScanPolicyDocument)}, nil
	}
	return policy, nil
}

// scanPolicyDocument is the one shape of a policy document. What an ignore, a
// waiver or a threshold says is the tools' to read; the server keeps the three
// parts and names no tool.
type scanPolicyDocument struct {
	Ignores    []map[string]any `json:"ignores"`
	Thresholds map[string]any   `json:"thresholds"`
	Waivers    []map[string]any `json:"waivers"`
}

// PutPolicy stores the organization's policy document and answers it with its
// new version. The document is an object with ignores (a list of objects),
// waivers (a list of objects) and thresholds (an object); a part left out is
// empty, and any other field is refused by name.
func (s *MachineService) PutPolicy(ctx context.Context, organizationID uuid.UUID, document []byte) (*domain.ScanPolicy, error) {
	if len(document) > ScanPolicyDocumentMaxBytes {
		return nil, machineRefusal("the policy document holds at most 262144 bytes")
	}
	if trimmed := bytes.TrimSpace(document); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, machineRefusal("the policy document must be a JSON object with ignores, waivers and thresholds")
	}
	var parsed scanPolicyDocument
	dec := json.NewDecoder(bytes.NewReader(document))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		if name, ok := UnknownJSONField(err); ok {
			return nil, machineRefusal("unknown field: " + name)
		}
		return nil, machineRefusal("the policy document must be a JSON object with ignores (a list of objects), waivers (a list of objects) and thresholds (an object)")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, machineRefusal("the policy document must be one JSON object")
	}
	if parsed.Ignores == nil {
		parsed.Ignores = make([]map[string]any, 0)
	}
	if parsed.Waivers == nil {
		parsed.Waivers = make([]map[string]any, 0)
	}
	if parsed.Thresholds == nil {
		parsed.Thresholds = map[string]any{}
	}
	for _, entry := range append(append(make([]map[string]any, 0), parsed.Ignores...), parsed.Waivers...) {
		if entry == nil {
			return nil, machineRefusal("each ignore and each waiver must be a JSON object")
		}
	}
	// The stored text: compact, the three parts in a fixed order and the keys
	// of every object inside them sorted, so one policy has one hash.
	stored, err := json.Marshal(parsed)
	if err != nil {
		return nil, err
	}
	return s.store.PutScanPolicy(ctx, organizationID, stored, s.now().UTC())
}

// ListMachines answers the machines of the organization, the oldest first.
func (s *MachineService) ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*domain.Machine, error) {
	return s.store.ListMachines(ctx, organizationID)
}

// GetMachine reads a machine by its id. The caller compares its organization.
func (s *MachineService) GetMachine(ctx context.Context, id uuid.UUID) (*domain.Machine, error) {
	return s.store.GetMachine(ctx, id)
}

// SetMachineState makes a machine of the organization active, suspended or
// removed. A removed machine stays removed.
func (s *MachineService) SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state domain.MachineState) (*domain.Machine, error) {
	switch state {
	case domain.MachineStateActive, domain.MachineStateSuspended, domain.MachineStateRemoved:
	default:
		return nil, machineRefusal("state must be active, suspended or removed")
	}
	return s.store.SetMachineState(ctx, organizationID, id, state)
}
