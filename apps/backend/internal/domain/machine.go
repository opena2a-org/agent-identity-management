package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// MachineState is the state of an enrolled machine.
type MachineState string

const (
	// MachineStateActive is a machine that may read its organization's policy.
	MachineStateActive MachineState = "active"
	// MachineStateSuspended is a machine an administrator stopped for now.
	MachineStateSuspended MachineState = "suspended"
	// MachineStateRemoved is a machine an administrator removed. It is final.
	MachineStateRemoved MachineState = "removed"
)

// MachineTool is one tool a machine reported when it enrolled. No tool name
// has a meaning to the server: a scanner, a secrets tool and a browser
// extension are reported the same way.
type MachineTool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Machine is the record of one enrolled installation (the machines table,
// migration 153). It is a record of an installation and not of a person: it
// holds no user, and no host name unless the machine sent one as its name.
type Machine struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	PublicKey      []byte // Ed25519, 32 bytes, made by the machine
	Name           string // what the machine called itself
	Tools          []MachineTool
	FirstSeenAt    time.Time
	LastSeenAt     time.Time
	State          MachineState
}

// MachineEnrollmentToken is what admits machines into one organization (the
// machine_enrollment_tokens table). The token itself is not stored: TokenHash
// is its SHA-256. It admits at most MaxUses machines and none after ExpiresAt.
type MachineEnrollmentToken struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	TokenHash      [sha256.Size]byte
	MaxUses        int
	Uses           int
	ExpiresAt      time.Time
	CreatedAt      time.Time
}

// ScanPolicy is the one scan policy of an organization as it is served: the
// document, its version and the hash of the document.
type ScanPolicy struct {
	OrganizationID uuid.UUID
	Version        int64
	Document       json.RawMessage // {"ignores":[...],"thresholds":{...},"waivers":[...]}
	UpdatedAt      *time.Time      // nil for the empty policy of an organization that wrote none
}

// EmptyScanPolicyDocument is the document of an organization that has written
// no policy. It is served with version 0.
const EmptyScanPolicyDocument = `{"ignores":[],"thresholds":{},"waivers":[]}`

// ScanPolicyHash is "sha256:" and the hex SHA-256 of the document's bytes as
// stored. Two reads of an unchanged policy answer the same hash.
func ScanPolicyHash(document json.RawMessage) string {
	sum := sha256.Sum256(document)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// MachineProofWindow is how far the time a machine signed may be from the
// server's clock, either way.
const MachineProofWindow = 5 * time.Minute

// MachineEnrollProofMessage is the text a machine signs to enrol: it binds the
// signature to the token (by the hex SHA-256 of its text), the key and a time.
func MachineEnrollProofMessage(tokenHash [sha256.Size]byte, publicKey string, timestamp int64) []byte {
	return []byte("aim-machine-enroll-v1\n" + hex.EncodeToString(tokenHash[:]) + "\n" + publicKey + "\n" + strconv.FormatInt(timestamp, 10))
}

// MachinePolicyProofMessage is the text a machine signs to read its
// organization's policy: the organization, the machine and a time.
func MachinePolicyProofMessage(organizationID, machineID uuid.UUID, timestamp int64) []byte {
	return []byte("aim-machine-policy-v1\n" + organizationID.String() + "\n" + machineID.String() + "\n" + strconv.FormatInt(timestamp, 10))
}

// What the machine store and service refuse.
var (
	ErrMachineTokenUnknown = errors.New("enrolment token is not known")
	ErrMachineTokenExpired = errors.New("enrolment token has expired")
	ErrMachineTokenUsedUp  = errors.New("enrolment token has admitted as many machines as it allows")
	ErrMachineKeyEnrolled  = errors.New("this key is already enrolled")
	ErrMachineNotFound     = errors.New("machine not found")
	ErrMachineBadProof     = errors.New("the proof of the machine's key did not verify")
	ErrMachineSuspended    = errors.New("this machine is suspended")
	ErrMachineRemoved      = errors.New("this machine was removed")
)

// MachineStore is what the machine service asks of its store. Every method
// that reads or writes for an administrator takes the organization and keeps
// to it.
type MachineStore interface {
	// CreateEnrollmentToken stores a minted token's hash and limits.
	CreateEnrollmentToken(ctx context.Context, token *MachineEnrollmentToken) error
	// EnrollMachine counts one use of the token with this hash and stores the
	// machine in the token's organization, both or neither. It sets the
	// machine's OrganizationID. It answers ErrMachineTokenUnknown,
	// ErrMachineTokenExpired or ErrMachineTokenUsedUp for a token that admits
	// nobody at now, and ErrMachineKeyEnrolled for a key a machine holds.
	EnrollMachine(ctx context.Context, tokenHash [sha256.Size]byte, now time.Time, machine *Machine) error
	// GetMachine reads a machine by its id, or answers ErrMachineNotFound.
	GetMachine(ctx context.Context, id uuid.UUID) (*Machine, error)
	// ListMachines reads the machines of one organization, the oldest first.
	ListMachines(ctx context.Context, organizationID uuid.UUID) ([]*Machine, error)
	// SetMachineState changes the state of a machine of the organization that
	// is not removed, or answers ErrMachineNotFound.
	SetMachineState(ctx context.Context, organizationID, id uuid.UUID, state MachineState) (*Machine, error)
	// TouchMachine sets when a machine of the organization was last seen.
	TouchMachine(ctx context.Context, organizationID, id uuid.UUID, seenAt time.Time) error
	// GetScanPolicy reads the organization's policy; nil when it wrote none.
	GetScanPolicy(ctx context.Context, organizationID uuid.UUID) (*ScanPolicy, error)
	// PutScanPolicy stores the organization's policy document with the next
	// version and answers what it stored.
	PutScanPolicy(ctx context.Context, organizationID uuid.UUID, document json.RawMessage, now time.Time) (*ScanPolicy, error)
}
