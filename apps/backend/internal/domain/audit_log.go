package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// AuditAction represents the type of action logged
type AuditAction string

const (
	// Auth actions
	AuditActionLogin  AuditAction = "login"
	AuditActionLogout AuditAction = "logout"
	// AuditActionRefreshTokenReuse: a login refresh token that had already been
	// rotated out was presented again; the whole session was revoked.
	AuditActionRefreshTokenReuse AuditAction = "refresh_token_reuse"
	// AuditActionRefreshSessionRevoked: a member of a revoked session was
	// presented and refused.
	AuditActionRefreshSessionRevoked AuditAction = "refresh_session_revoked"
	// AuditActionRefreshFamilyMaxAge: an SDK-download token was presented past
	// its family's maximum age (SDK_TOKEN_FAMILY_MAX_AGE, counted from the
	// download) and refused; its row was revoked.
	AuditActionRefreshFamilyMaxAge AuditAction = "refresh_family_max_age"
	// AuditActionCredentialMintRefused: an access token whose session was
	// revoked was refused at a route that hands out a credential, sets one the
	// caller then holds, or chooses where webhook deliveries go (an SDK
	// download, a device sign-in approval, an SDK credential recovery, an API
	// key's creation, an agent's key read, rotated or replaced, a secret's
	// rotation, a webhook's creation or update), or an access token minted
	// from an SDK-download token, and so recording no sign-in, was refused at
	// an SDK download, a device sign-in approval, an SDK credential recovery
	// or an API key's creation. The row's route names which, and its cause why
	// (sessionRevoked or noSignIn).
	AuditActionCredentialMintRefused AuditAction = "credential_mint_refused"
	// AuditActionVerificationRefused: an agent signed a verification request
	// with its registered key and was refused because its status does not
	// permit it to act (suspended, revoked). Written only after the signature
	// verifies.
	AuditActionVerificationRefused AuditAction = "verification_refused"
	// AuditActionAccountDeletionRequested: the user asked for the deletion of
	// their own account; the account was deactivated, and the account deletion
	// purge deletes it AccountDeletionDelay later.
	AuditActionAccountDeletionRequested AuditAction = "account_deletion_requested"
	// AuditActionAccountDeleted: the account deletion purge deleted an account
	// whose user had asked for its deletion. The row names no user, and its
	// resource id is the deleted user's id.
	AuditActionAccountDeleted AuditAction = "account_deleted"

	// AuditActionCredentialAccepted and AuditActionCredentialRefused: POST
	// /api/v1/credentials/verify checked a credential another party issued
	// and accepted it, or refused it. The entry's metadata holds the verdict:
	// accepted, the reason word, and the credential's issuerDid and agentId.
	AuditActionCredentialAccepted AuditAction = "credential_accepted"
	AuditActionCredentialRefused  AuditAction = "credential_refused"

	// Agent actions
	AuditActionCreate AuditAction = "create"
	AuditActionUpdate AuditAction = "update"
	AuditActionDelete AuditAction = "delete"
	AuditActionVerify AuditAction = "verify"
	AuditActionAttest AuditAction = "attest" // ✅ For agent attestation of MCPs
	AuditActionView   AuditAction = "view"

	// Honeytoken (issue #293): a verification request matched a decoy capability
	AuditActionHoneytokenTriggered AuditAction = "honeytoken_triggered"
	// Honeytoken flag set/cleared on a granted capability by an operator
	AuditActionHoneytokenMarked AuditAction = "honeytoken_marked"

	// API Key actions
	AuditActionRevoke AuditAction = "revoke"

	// Trust score actions
	AuditActionCalculate AuditAction = "calculate"

	// Alert actions
	AuditActionAcknowledge AuditAction = "acknowledge"
	AuditActionResolve     AuditAction = "resolve"

	// Compliance actions
	AuditActionGenerate AuditAction = "generate"
	AuditActionExport   AuditAction = "export"
	AuditActionCheck    AuditAction = "check"

	// Webhook actions
	AuditActionTest AuditAction = "test"

	// Legacy constants for backward compatibility
	ActionLogin          AuditAction = "login"
	ActionLogout         AuditAction = "logout"
	ActionCreateAgent    AuditAction = "create_agent"
	ActionUpdateAgent    AuditAction = "update_agent"
	ActionDeleteAgent    AuditAction = "delete_agent"
	ActionVerifyAgent    AuditAction = "verify_agent"
	ActionCreateAPIKey   AuditAction = "create_api_key"
	ActionRevokeAPIKey   AuditAction = "revoke_api_key"
	ActionUpdateUserRole AuditAction = "update_user_role"
)

// AuditLog represents a logged action
type AuditLog struct {
	ID             uuid.UUID              `json:"id"`
	OrganizationID uuid.UUID              `json:"organizationId"`
	UserID         *uuid.UUID             `json:"userId,omitempty"`  // Nullable for agent-initiated actions
	AgentID        *uuid.UUID             `json:"agentId,omitempty"` // For agent-initiated actions (attestations, etc.)
	Action         AuditAction            `json:"action"`
	ResourceType   string                 `json:"resourceType"` // agent, api_key, user, etc.
	ResourceID     uuid.UUID              `json:"resourceId"`
	IPAddress      string                 `json:"ipAddress,omitempty"` // Absent when the row recorded none
	UserAgent      string                 `json:"userAgent,omitempty"` // Absent when the row recorded none
	Metadata       map[string]interface{} `json:"metadata"`
	Timestamp      time.Time              `json:"timestamp"`

	// Populated via JOIN queries (not stored in DB)
	AgentName string `json:"agentName,omitempty"` // Name of agent that performed the action
	UserName  string `json:"userName,omitempty"`  // Name of user that performed the action
}

// AuditActorType names the kind of party that performed an audited act. Every
// route that returns an audit record carries it as actorType.
type AuditActorType string

const (
	AuditActorUser   AuditActorType = "user"
	AuditActorAgent  AuditActorType = "agent"
	AuditActorSystem AuditActorType = "system"
	// AuditActorOperatorCommand is the deployment operator's command. No
	// audit_logs row records an operator's act yet, so ActorType never
	// returns it.
	AuditActorOperatorCommand AuditActorType = "operator_command"
)

// ActorType reports who performed the act the row records. An agent id names
// the agent even when the row also carries a user id: the verification of an
// agent's action stores the agent's owner as user_id beside the agent's id. A
// row with only a user id was that user's act, and a row with neither was the
// system's. A nil UUID counts as absent.
func (a AuditLog) ActorType() AuditActorType {
	switch {
	case a.AgentID != nil && *a.AgentID != uuid.Nil:
		return AuditActorAgent
	case a.UserID != nil && *a.UserID != uuid.Nil:
		return AuditActorUser
	default:
		return AuditActorSystem
	}
}

// ActorID returns the id of the party ActorType names: the agent's id for an
// agent's act, the user's id for a user's act, and nil for the system's.
func (a AuditLog) ActorID() *uuid.UUID {
	switch a.ActorType() {
	case AuditActorAgent:
		return a.AgentID
	case AuditActorUser:
		return a.UserID
	default:
		return nil
	}
}

// MarshalJSON writes the row's members and its actorType, so that every
// route returning an AuditLog carries the actor type the same way.
func (a AuditLog) MarshalJSON() ([]byte, error) {
	type row AuditLog
	return json.Marshal(struct {
		row
		ActorType AuditActorType `json:"actorType"`
	}{row(a), a.ActorType()})
}

// AuditLogRepository defines the interface for audit log persistence.
//
// SECURITY: every list-style query that filters by a non-org-rooted
// key (user, resource, agent) takes the caller's orgID as the first
// parameter and filters by it in the SQL WHERE clause. Without this,
// any authenticated admin could probe other tenants by supplying the
// victim's UUID — the SQL primitives ran `WHERE user_id = $1`,
// `WHERE resource_type = $1 AND resource_id = $2`, and
// `WHERE agent_id = $1` with no org filter. See
// todo/2026-05-21-a3d-viii-followup-audit-log-query-idor.md.
type AuditLogRepository interface {
	Create(log *AuditLog) error
	GetByID(id uuid.UUID) (*AuditLog, error)
	GetByOrganization(orgID uuid.UUID, limit, offset int) ([]*AuditLog, error)
	GetByUser(orgID, userID uuid.UUID, limit, offset int) ([]*AuditLog, error)
	GetByResource(orgID uuid.UUID, resourceType string, resourceID uuid.UUID) ([]*AuditLog, error)
	Search(query string, limit, offset int) ([]*AuditLog, error)

	// Agent activity methods - logs actions performed BY an agent
	// within the caller's organization.
	GetByAgent(orgID, agentID uuid.UUID, limit, offset int) ([]*AuditLog, error)

	// Security policy query methods
	CountActionsByAgentInTimeWindow(agentID uuid.UUID, action AuditAction, windowMinutes int) (int, error)
	GetRecentActionsByAgent(agentID uuid.UUID, limit int) ([]*AuditLog, error)
	GetAgentActionsByIPAddress(agentID uuid.UUID, ipAddress string, limit int) ([]*AuditLog, error)
}
