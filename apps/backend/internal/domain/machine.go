package domain

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// A machine is one installation of the tools that enrolled with an
// organization. It is a record of an installation and not of a person: it
// holds no user, no host name and no address. Nothing in it names one tool as
// special, so any tool that enrols later is held by the same record.
const (
	MachineStateActive    = "active"
	MachineStateSuspended = "suspended"
	MachineStateRemoved   = "removed"

	// MachineEnrollmentTokenPrefix marks a string as a machine enrolment
	// token, so a scanner or a log redactor can recognise one.
	MachineEnrollmentTokenPrefix = "aim_me_"

	// MachineProofWindow is how far the timestamp a machine signs may stand
	// from the server's clock, either way.
	MachineProofWindow = 5 * time.Minute

	machineEnrollProofLabel = "aim-machine-enroll-v1"
	machinePolicyProofLabel = "aim-machine-scan-policy-v1"
)

var (
	ErrMachineNotFound = errors.New("machine not found")
	// ErrMachineSuspended and ErrMachineRemoved refuse a machine by its state.
	ErrMachineSuspended = errors.New("machine is suspended")
	ErrMachineRemoved   = errors.New("machine is removed")

	ErrMachineEnrollmentTokenUnknown = errors.New("machine enrolment token is not known")
	ErrMachineEnrollmentTokenExpired = errors.New("machine enrolment token has expired")
	ErrMachineEnrollmentTokenUsedUp  = errors.New("machine enrolment token has no use left")

	// ErrScanPolicyNotFound is what a store answers for an organization that
	// has set no scan policy. The service turns it into the empty policy.
	ErrScanPolicyNotFound = errors.New("organization has no scan policy")
)

// MachineTool is one tool a machine reported, with its version.
type MachineTool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Machine is the stored record of an enrolled installation. These are all of
// its fields.
type Machine struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	// PublicKey is the base64 of the Ed25519 public key the machine made.
	PublicKey string
	// Name is the name the machine gave. The server never fills it in.
	Name        string
	Tools       []MachineTool
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	State       string
}

// MachineEnrollmentToken is the stored record of a minted token. It never
// holds the token text, only its SHA-256.
type MachineEnrollmentToken struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	TokenHash      []byte
	MaxUses        int
	Uses           int
	ExpiresAt      time.Time
	CreatedAt      time.Time
}

// ScanPolicy is the one scan policy of an organization. Ignores and Waivers
// are JSON arrays and Thresholds is a JSON object; the server keeps what is in
// them and does not interpret it.
type ScanPolicy struct {
	OrganizationID uuid.UUID
	Version        int
	Ignores        json.RawMessage
	Waivers        json.RawMessage
	Thresholds     json.RawMessage
	UpdatedAt      time.Time
}

// ValidMachineState reports whether state is one of the three states.
func ValidMachineState(state string) bool {
	return state == MachineStateActive || state == MachineStateSuspended || state == MachineStateRemoved
}

// HashMachineEnrollmentToken returns the SHA-256 of a token's text, which is
// what the store holds.
func HashMachineEnrollmentToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// MachineEnrollProofMessage is what a machine signs with its new key to
// enrol: the label, the enrolment token and the base64 public key, each on a
// line. The token in it ties the signature to this enrolment.
func MachineEnrollProofMessage(token, publicKey string) []byte {
	return []byte(machineEnrollProofLabel + "\n" + token + "\n" + publicKey)
}

// MachinePolicyProofMessage is what an enrolled machine signs to read its
// organization's scan policy: the label, the organization id, the machine id
// and the timestamp exactly as it sends it, each on a line.
func MachinePolicyProofMessage(organizationID, machineID uuid.UUID, timestamp string) []byte {
	return []byte(machinePolicyProofLabel + "\n" + organizationID.String() + "\n" + machineID.String() + "\n" + timestamp)
}

// EmptyScanPolicy is the policy of an organization that has set none:
// version 0, no ignores, no waivers and no thresholds.
func EmptyScanPolicy(organizationID uuid.UUID) *ScanPolicy {
	return &ScanPolicy{
		OrganizationID: organizationID,
		Version:        0,
		Ignores:        json.RawMessage(`[]`),
		Waivers:        json.RawMessage(`[]`),
		Thresholds:     json.RawMessage(`{}`),
	}
}
