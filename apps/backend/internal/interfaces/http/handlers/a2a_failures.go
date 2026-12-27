package handlers

import (
	"errors"
	"fmt"
	"log"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/agentauth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// a2aFailure names one way an A2A request fails. An A2A handler answers a
// failure by naming it; a2aAnswers holds the status and reason each one is
// answered with, and writeA2AFailure is the only place an A2A failure
// response is built.
//
// A request RequireOrganizationID or RequireOrgAndUserID refuses is not here:
// the helper's 401 is returned unchanged and the server's error handler
// writes it.
type a2aFailure int

const (
	// A path, query or body value the handler cannot read: 400.
	a2aInvalidAgentID a2aFailure = iota + 1
	a2aInvalidPeerID
	a2aInvalidTaskID
	a2aInvalidConsentID
	a2aInvalidTargetAgentID
	a2aInvalidClientAgentID
	a2aInvalidGrantorAgentID
	a2aInvalidRecipientAgentID
	a2aInvalidAttestedAgentID
	a2aInvalidAttestingAgentID
	a2aInvalidRequestingAgentID
	a2aInvalidOrMissingAgentID
	a2aInvalidBody
	a2aInvalidTaskState
	a2aCardSourceRequired
	a2aCardDocumentRequired
	a2aCardURLRefused
	a2aClientAgentRequired
	a2aClientAgentRequiredInBody
	a2aSearchQueryRequired
	a2aSearchQueryNotText
	a2aIntentQueryRequired
	a2aIntentRequired
	a2aConsentCheckParamsRequired
	a2aConsentScopeNotText
	a2aUserIDRequired
	a2aPublicCardAgentIDRequired
	a2aConsensusSkillIDRequired
	a2aSkillIDNotText
	a2aDeleteSkillIDRequired
	a2aDeleteSkillIDNotText
	a2aInvalidSkillID

	// POST /api/v1/a2a/verify refused the request: 400 for a body or nonce
	// it cannot read, 401 for a request that does not verify.
	a2aVerifyInvalidBody
	a2aVerifyInvalidNonce
	a2aVerifyRefused

	// The caller cannot be told apart: 401.
	a2aAttestingAgentUnknown
	a2aOrganizationUnknown
	a2aOrganizationRequired
	a2aAgentIDRequired

	// 403. The two status answers refuse a request that would make the
	// server sign, attest or vouch for an agent whose status does not permit
	// it: the first names the status of an agent of the caller's
	// organization, the second names none.
	a2aAccessDenied
	a2aPolicyOtherOrganization
	a2aAgentStatusDenied
	a2aOtherAgentStatusDenied

	// 404.
	a2aAgentNotFound
	a2aAgentCardNotFound
	a2aNotFound
	a2aGrantorNotFound
	a2aNoAgentForIntent

	// 405.
	a2aTrustScoreNotWritable

	// 409: the agent to sign as has no private key on the server; a state
	// report for a task that already reached another final state, or whose
	// stored state has no move to the reported one.
	a2aNoServerSigningKey
	a2aTaskStateFinal
	a2aTaskStateMoveNotAllowed

	// The server failed: 500. Each body is a fixed line; the cause goes to
	// the server log.
	a2aServerError
	a2aTaskNotLogged
	a2aCardNotSerialized
	a2aCapableAgentsNotFound
	a2aViolationsNotRead

	a2aFailureEnd // not a failure: one past the last
)

// a2aAnswer is how one failure is answered.
type a2aAnswer struct {
	status int
	reason string
	// verdict marks a refusal of POST /api/v1/a2a/verify: its body also
	// carries valid: false. That route's 500 carries the fixed line only,
	// since it says nothing about the request.
	verdict bool
	// allow and members complete the 405 for a write the route does not take.
	allow   string
	members fiber.Map
}

// invalidSkillIDMessage answers DELETE /api/v1/a2a/skills/:id for an id that
// is not in the form a stored skill's id has. It says which of a skill's two
// identifiers the route takes.
const invalidSkillIDMessage = "Invalid skill ID: the route takes the id of a stored skill (a UUID), not its skillId"

// agentCardURLRefusedMessage answers a card URL the server refuses to fetch.
// It names no host or address: the card service's reason says what the URL
// resolved to, and that stays in the server log.
const agentCardURLRefusedMessage = "cardUrl must be a public http or https URL"

// evaluatePolicyOtherOrganizationMessage answers a policy evaluation whose body
// names an organization other than the caller's. It names neither organization.
const evaluatePolicyOtherOrganizationMessage = "organizationId must be your own organization; leave it out to evaluate your organization's policies"

// A2ATaskStateFinalMessage answers a state report for a task that has already
// reached a final state other than the one reported. The stored state is kept.
const A2ATaskStateFinalMessage = "The task has already reached a final state (COMPLETED, FAILED or CANCELLED) and its state cannot be changed"

// A2ATaskStateMoveNotAllowedMessage answers a state report for a task that is
// not final and whose stored state has no move to the reported one.
const A2ATaskStateMoveNotAllowedMessage = "The task cannot move from its stored state to the reported state: a task that has left SUBMITTED does not return to it"

// A2ANoServerSigningKeyMessage answers a request to sign as an agent whose
// private key the server does not hold. The sign routes make no key.
const A2ANoServerSigningKeyMessage = "The agent has no server-held signing key: an agent that registered its own public key signs with the private key it holds"

// A2AOtherAgentStatusDeniedMessage answers a request refused for the status of
// an agent that is not of the caller's organization. It does not name the
// status.
const A2AOtherAgentStatusDeniedMessage = "The agent named in the request is not in good standing"

// a2aStatusDeniedReasonCode is the reasonCode of both status answers, the one
// the agent authenticators give a verified agent whose status does not permit.
const a2aStatusDeniedReasonCode = agentauth.StatusDeniedReason

var a2aAnswers = map[a2aFailure]a2aAnswer{
	a2aInvalidAgentID:             {status: fiber.StatusBadRequest, reason: "Invalid agent ID"},
	a2aInvalidPeerID:              {status: fiber.StatusBadRequest, reason: "Invalid peer ID"},
	a2aInvalidTaskID:              {status: fiber.StatusBadRequest, reason: "Invalid task ID"},
	a2aInvalidConsentID:           {status: fiber.StatusBadRequest, reason: "Invalid consent ID"},
	a2aInvalidTargetAgentID:       {status: fiber.StatusBadRequest, reason: "Invalid target agent ID"},
	a2aInvalidClientAgentID:       {status: fiber.StatusBadRequest, reason: "Invalid client agent ID"},
	a2aInvalidGrantorAgentID:      {status: fiber.StatusBadRequest, reason: "Invalid grantor agent ID"},
	a2aInvalidRecipientAgentID:    {status: fiber.StatusBadRequest, reason: "Invalid recipient agent ID"},
	a2aInvalidAttestedAgentID:     {status: fiber.StatusBadRequest, reason: "Invalid attested agent ID"},
	a2aInvalidAttestingAgentID:    {status: fiber.StatusBadRequest, reason: "Invalid attesting agent ID"},
	a2aInvalidRequestingAgentID:   {status: fiber.StatusBadRequest, reason: "Invalid requesting agent ID"},
	a2aInvalidOrMissingAgentID:    {status: fiber.StatusBadRequest, reason: "Invalid or missing agent ID"},
	a2aInvalidBody:                {status: fiber.StatusBadRequest, reason: "Invalid request body"},
	a2aInvalidTaskState:           {status: fiber.StatusBadRequest, reason: "Invalid task state"},
	a2aCardSourceRequired:         {status: fiber.StatusBadRequest, reason: "cardUrl or cardData is required"},
	a2aCardDocumentRequired:       {status: fiber.StatusBadRequest, reason: cardDocumentRequiredMessage},
	a2aCardURLRefused:             {status: fiber.StatusBadRequest, reason: agentCardURLRefusedMessage},
	a2aClientAgentRequired:        {status: fiber.StatusBadRequest, reason: "Client agent ID required - provide in request body or context"},
	a2aClientAgentRequiredInBody:  {status: fiber.StatusBadRequest, reason: "Client agent ID required"},
	a2aSearchQueryRequired:        {status: fiber.StatusBadRequest, reason: "Query parameter 'q' is required"},
	a2aSearchQueryNotText:         {status: fiber.StatusBadRequest, reason: queryTextMessage("q")},
	a2aIntentQueryRequired:        {status: fiber.StatusBadRequest, reason: "Query parameter 'intent' is required"},
	a2aIntentRequired:             {status: fiber.StatusBadRequest, reason: "Intent is required"},
	a2aConsentCheckParamsRequired: {status: fiber.StatusBadRequest, reason: "userId, grantorAgentId, recipientAgentId, and scope are required"},
	a2aConsentScopeNotText:        {status: fiber.StatusBadRequest, reason: queryTextMessage("scope")},
	a2aUserIDRequired:             {status: fiber.StatusBadRequest, reason: "User ID is required"},
	a2aPublicCardAgentIDRequired:  {status: fiber.StatusBadRequest, reason: "Agent ID is required (query param 'agentId' or header 'X-Agent-ID')"},
	a2aConsensusSkillIDRequired:   {status: fiber.StatusBadRequest, reason: "Skill ID is required"},
	a2aSkillIDNotText:             {status: fiber.StatusBadRequest, reason: queryTextMessage("skillId")},
	a2aDeleteSkillIDRequired:      {status: fiber.StatusBadRequest, reason: "Skill ID required"},
	a2aDeleteSkillIDNotText:       {status: fiber.StatusBadRequest, reason: queryTextMessage("id")},
	a2aInvalidSkillID:             {status: fiber.StatusBadRequest, reason: invalidSkillIDMessage},

	a2aVerifyInvalidBody:  {status: fiber.StatusBadRequest, reason: "Invalid request body", verdict: true},
	a2aVerifyInvalidNonce: {status: fiber.StatusBadRequest, reason: application.InvalidA2ANonceMessage, verdict: true},
	a2aVerifyRefused:      {status: fiber.StatusUnauthorized, verdict: true},

	a2aAttestingAgentUnknown: {status: fiber.StatusUnauthorized, reason: "Could not determine attesting agent - provide attestingAgentId in request"},
	a2aOrganizationUnknown:   {status: fiber.StatusUnauthorized, reason: "Could not determine organization"},
	a2aOrganizationRequired:  {status: fiber.StatusUnauthorized, reason: "Organization ID required"},
	a2aAgentIDRequired:       {status: fiber.StatusUnauthorized, reason: "Agent ID required"},

	a2aAccessDenied:            {status: fiber.StatusForbidden, reason: "Access denied"},
	a2aPolicyOtherOrganization: {status: fiber.StatusForbidden, reason: evaluatePolicyOtherOrganizationMessage},
	// a2aAgentStatusDenied states domain.AgentStatusDeniedMessage of the
	// agent's status; respondA2AStatusDenied supplies it.
	a2aAgentStatusDenied:      {status: fiber.StatusForbidden, members: fiber.Map{"reasonCode": a2aStatusDeniedReasonCode}},
	a2aOtherAgentStatusDenied: {status: fiber.StatusForbidden, reason: A2AOtherAgentStatusDeniedMessage, members: fiber.Map{"reasonCode": a2aStatusDeniedReasonCode}},

	a2aAgentNotFound:     {status: fiber.StatusNotFound, reason: "Agent not found"},
	a2aAgentCardNotFound: {status: fiber.StatusNotFound, reason: "Agent card not found"},
	a2aNotFound:          {status: fiber.StatusNotFound, reason: "not found"},
	a2aGrantorNotFound:   {status: fiber.StatusNotFound, reason: "Grantor agent not found"},
	a2aNoAgentForIntent:  {status: fiber.StatusNotFound, reason: "No agent found matching intent"},

	a2aTrustScoreNotWritable: {
		status: fiber.StatusMethodNotAllowed,
		reason: A2ATrustScoreNotAsserted,
		allow:  fiber.MethodGet,
		members: fiber.Map{
			"read":   "GET /api/v1/a2a/trust/:id",
			"record": "POST /api/v1/a2a/trust/:id/interaction",
		},
	},

	a2aNoServerSigningKey:      {status: fiber.StatusConflict, reason: A2ANoServerSigningKeyMessage},
	a2aTaskStateFinal:          {status: fiber.StatusConflict, reason: A2ATaskStateFinalMessage},
	a2aTaskStateMoveNotAllowed: {status: fiber.StatusConflict, reason: A2ATaskStateMoveNotAllowedMessage},

	a2aServerError:           {status: fiber.StatusInternalServerError, reason: ServerErrorMessage},
	a2aTaskNotLogged:         {status: fiber.StatusInternalServerError, reason: "Failed to log task"},
	a2aCardNotSerialized:     {status: fiber.StatusInternalServerError, reason: "Failed to serialize agent card"},
	a2aCapableAgentsNotFound: {status: fiber.StatusInternalServerError, reason: "Failed to find capable agents"},
	a2aViolationsNotRead:     {status: fiber.StatusInternalServerError, reason: "Failed to get security violations"},
}

// respondA2AFailure answers kind with its status and {"error": reason}.
func respondA2AFailure(c fiber.Ctx, kind a2aFailure) error {
	return writeA2AFailure(c, kind, "", nil)
}

// respondA2AFailureCause answers a 5xx kind as respondA2AFailure does and
// writes cause to the server log. The cause is never part of the body: a
// repository error names tables, constraints and query fragments.
func respondA2AFailureCause(c fiber.Ctx, kind a2aFailure, cause error) error {
	log.Printf("server error [%d] %s %s: %v", a2aAnswers[kind].status, c.Method(), c.Path(), cause)
	return writeA2AFailure(c, kind, "", nil)
}

// respondA2AVerifyRefused answers a request POST /api/v1/a2a/verify read and
// did not verify: 401, valid: false and the verification's reason, one of the
// fixed lines the service states, with its reasonCode when the service names
// one.
func respondA2AVerifyRefused(c fiber.Ctx, reason, reasonCode string) error {
	var members fiber.Map
	if reasonCode != "" {
		members = fiber.Map{"reasonCode": reasonCode}
	}
	return writeA2AFailure(c, a2aVerifyRefused, reason, members)
}

// respondA2ANoAgentForIntent answers GET /api/v1/a2a/route when no agent
// matches intent: 404, the intent asked for and no alternatives.
func respondA2ANoAgentForIntent(c fiber.Ctx, intent string) error {
	return writeA2AFailure(c, a2aNoAgentForIntent, "", fiber.Map{"intent": intent, "alternatives": 0})
}

// respondA2AStatusDenied answers an error that is
// application.ErrAgentStatusNotPermitted, and reports false for any other.
// The answer is 403 with the words of domain.AgentStatusDeniedMessage when the
// refused agent is of callerOrgID, the organization the handler authenticated:
// a member of the agent's organization is told the status. For an agent of
// another organization the answer is the fixed line that names no status.
func respondA2AStatusDenied(c fiber.Ctx, callerOrgID uuid.UUID, err error) (bool, error) {
	var denied *application.AgentStatusNotPermittedError
	if !errors.As(err, &denied) {
		return false, nil
	}
	if callerOrgID == uuid.Nil || denied.OrganizationID != callerOrgID {
		return true, respondA2AFailure(c, a2aOtherAgentStatusDenied)
	}
	return true, writeA2AFailure(c, a2aAgentStatusDenied, domain.AgentStatusDeniedMessage(denied.Status), nil)
}

// respondAgentCardError answers a card registration error. An agent whose
// status does not permit a card attestation is answered as
// respondA2AStatusDenied answers it. A body that carries
// no card document, and a card URL the server refuses by policy, are problems
// with the caller's input, so each is answered with 400: the first names the
// members the body carried in place of a document, the second states a fixed
// reason. Fetch, parse and storage failures are answered with the fixed 5xx
// line. The card service's reason stays in the server log only.
func respondAgentCardError(c fiber.Ctx, orgID, agentID uuid.UUID, err error) error {
	if answered, out := respondA2AStatusDenied(c, orgID, err); answered {
		return out
	}
	var noDocument *cardDocumentRequiredError
	if errors.As(err, &noDocument) {
		var members fiber.Map
		if len(noDocument.unread) > 0 {
			members = fiber.Map{"unreadMembers": noDocument.unread}
		}
		return writeA2AFailure(c, a2aCardDocumentRequired, noDocument.reason(), members)
	}
	if errors.Is(err, application.ErrAgentCardURLRefused) {
		log.Printf("a2a: agent card URL refused for agent %s: %v", agentID, err)
		return respondA2AFailure(c, a2aCardURLRefused)
	}
	return respondA2AFailureCause(c, a2aServerError, fmt.Errorf("agent %s: %w", agentID, err))
}

// writeA2AFailure writes kind's answer. reason, when set, is the reason the
// body states in place of kind's own: a kind without a fixed reason is always
// answered with one, and a2aCardDocumentRequired adds the members the request
// carried to its fixed reason. members join the body.
func writeA2AFailure(c fiber.Ctx, kind a2aFailure, reason string, members fiber.Map) error {
	answer, ok := a2aAnswers[kind]
	if !ok {
		return respondServerError(c, fiber.StatusInternalServerError, fmt.Errorf("a2a failure %d has no answer", kind))
	}
	if reason == "" {
		reason = answer.reason
	}
	body := fiber.Map{"error": reason}
	if answer.verdict {
		body["valid"] = false
	}
	for name, value := range answer.members {
		body[name] = value
	}
	for name, value := range members {
		body[name] = value
	}
	if answer.allow != "" {
		c.Set(fiber.HeaderAllow, answer.allow)
	}
	return c.Status(answer.status).JSON(body)
}
