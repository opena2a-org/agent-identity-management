/**
 * A2A Client - Agent-to-Agent protocol operations
 *
 * Provides secure agent-to-agent communication with:
 * - Agent card registration and discovery
 * - Intent-based agent routing
 * - Ed25519 request signing and verification
 * - Trust score management
 * - GDPR/PSD2 compliant consent management
 * - Security policy enforcement
 *
 * @example
 * ```typescript
 * import { AIMClient, A2AClient } from '@opena2a/aim-sdk';
 *
 * const aimClient = new AIMClient({ baseUrl: 'https://aim.example.com' });
 * const a2a = new A2AClient(aimClient);
 *
 * // Register agent card
 * const card = await a2a.registerAgentCard('https://myagent.example.com/.well-known/agent.json');
 *
 * // Find agents by intent
 * const agents = await a2a.routeByIntent('analyze code quality');
 *
 * // Check security before calling
 * const security = await a2a.checkSecurity(targetAgentId);
 * if (security.allowed) {
 *   // Make the A2A call
 * }
 * ```
 */

import type { AIMClient } from '../client/AIMClient';
import type {
  A2AAgentCard,
  A2AAgentCardUpdate,
  A2AAgentCardRegistration,
  A2ATrustScore,
  A2APeerTrust,
  A2AConsent,
  A2ARequestSignature,
  A2ASecurityCheckResult,
  A2ASecuritySettings,
  A2ASecurityViolation,
  CapableAgent,
  A2ASkill,
  A2ASkillRegistration,
  A2ARegisteredSkill,
  A2ASkillAttestation,
  A2AConsensusResult,
  A2APolicyDecision,
  A2AVerificationResult,
} from './types';

const A2A_BASE_PATH = '/api/v1/a2a';

/** The card members the card update route once edited one by one and no longer reads. */
const CARD_FIELD_MEMBERS = ['name', 'description', 'version', 'endpoint', 'url', 'skills'];

/** A skill example as the skill route reads it: a string, or an object's JSON text. */
function exampleText(example: unknown): string {
  return typeof example === 'string' ? example : JSON.stringify(example);
}

export class A2AClient {
  private readonly aimClient: AIMClient;
  private readonly agentId: string;

  constructor(aimClient: AIMClient, agentId?: string) {
    this.aimClient = aimClient;
    // Use provided agentId or get from AIMClient credentials
    this.agentId = agentId ?? (aimClient as unknown as { credentials?: { agentId?: string } }).credentials?.agentId ?? '';
  }

  // ==================== Agent Card Operations ====================

  /**
   * Register an A2A agent card for the current agent.
   */
  async registerAgentCard(cardUrl: string): Promise<A2AAgentCard> {
    return this.post<A2AAgentCard>(`${A2A_BASE_PATH}/cards`, { cardUrl });
  }

  /**
   * Get an agent card by agent ID.
   */
  async getAgentCard(agentId: string): Promise<A2AAgentCard> {
    return this.get<A2AAgentCard>(`${A2A_BASE_PATH}/cards/${agentId}`);
  }

  /**
   * The server's answer to a card update with neither `cardUrl` nor `cardData`.
   */
  static readonly CARD_DOCUMENT_REQUIRED =
    'cardUrl or cardData is required: this route replaces the agent card document and does not edit fields';

  /**
   * Replace an agent's card document.
   *
   * The server takes `cardData`, or fetches the document from `cardUrl`,
   * recomputes the card's hash, issues a new attestation and stores the card in
   * place of the previous one. It does not edit a card field by field: pass the
   * whole document. It answers the identifiers of the card's skills, as strings.
   *
   * Rejects without sending a request when the update carries neither
   * `cardUrl` nor `cardData`, naming any field-level members it carried.
   *
   * @example
   * ```typescript
   * const registration = await a2a.updateAgentCard({
   *   cardData: {
   *     name: 'Report agent',
   *     url: 'https://agent.example.com',
   *     version: '1.1.0',
   *     skills: [{ id: 'summarize', name: 'Summarize' }],
   *   },
   * });
   * registration.skills; // ['summarize']
   * ```
   */
  async updateAgentCard(update: A2AAgentCardUpdate): Promise<A2AAgentCardRegistration> {
    if (!update.cardUrl && update.cardData == null) {
      const unread = CARD_FIELD_MEMBERS.filter((member) => member in update);
      throw new Error(
        unread.length > 0
          ? `${A2AClient.CARD_DOCUMENT_REQUIRED}; it does not read ${unread.join(', ')}: put them in cardData`
          : A2AClient.CARD_DOCUMENT_REQUIRED
      );
    }
    const agentId = update.agentId ?? this.getAgentId();
    return this.put<A2AAgentCardRegistration>(`${A2A_BASE_PATH}/cards/${agentId}`, {
      cardUrl: update.cardUrl || undefined,
      cardData: update.cardData ?? undefined,
    });
  }

  /**
   * Refresh AIM attestation for an agent card.
   */
  async refreshAttestation(agentId: string): Promise<A2AAgentCard> {
    return this.post<A2AAgentCard>(`${A2A_BASE_PATH}/cards/${agentId}/attestation`, {});
  }

  // ==================== Multi-Agent Skill Attestation ====================

  /**
   * Attest to another agent's skill capability.
   *
   * Creates a signed attestation that contributes to multi-agent consensus
   * verification. Skills become "verified" when they reach the consensus
   * threshold (3+ unique attesters, 2+ unique owners).
   *
   * @param targetAgentId Agent whose skill is being attested
   * @param skillId ID of the skill being attested
   * @param attestationType Type of attestation
   * @param confidence Confidence level (0.0 to 1.0)
   * @param evidence Optional evidence supporting the attestation
   */
  async attestSkill(
    targetAgentId: string,
    skillId: string,
    attestationType: 'SKILL_VERIFICATION' | 'QUALITY' | 'SECURITY' = 'SKILL_VERIFICATION',
    confidence = 1.0,
    evidence?: Record<string, unknown>
  ): Promise<A2ASkillAttestation> {
    return this.post<A2ASkillAttestation>(`${A2A_BASE_PATH}/attestations`, {
      attestedAgentId: targetAgentId,
      skillId,
      attestationType,
      confidence,
      evidence: evidence ?? {},
    });
  }

  /**
   * Get attestations for an agent's skill(s).
   *
   * @param agentId Agent to get attestations for
   * @param skillId Optional specific skill (all skills if not specified)
   */
  async getSkillAttestations(agentId: string, skillId?: string): Promise<A2ASkillAttestation[]> {
    const path = skillId
      ? `${A2A_BASE_PATH}/agents/${agentId}/attestations?skillId=${skillId}`
      : `${A2A_BASE_PATH}/agents/${agentId}/attestations`;
    const response = await this.get<{ attestations: A2ASkillAttestation[] }>(path);
    return response.attestations ?? [];
  }

  /**
   * Get the consensus verification status for a skill.
   *
   * Returns whether a skill has reached the verification threshold
   * through multi-agent consensus.
   *
   * @param agentId Agent that owns the skill
   * @param skillId Skill to check
   */
  async getConsensusStatus(agentId: string, skillId: string): Promise<A2AConsensusResult> {
    return this.get<A2AConsensusResult>(
      `${A2A_BASE_PATH}/agents/${agentId}/skills/${skillId}/consensus`
    );
  }

  /**
   * @deprecated AIM registers no route that revokes an attestation: the server
   * serves only `POST /attestations` and `GET /attestations/:agentId/:skillId`.
   * The method always rejects, without sending a request, and never resolves.
   * Kept so existing code still compiles.
   */
  async revokeAttestation(_attestationId: string, _reason: string): Promise<A2ASkillAttestation> {
    throw new Error(
      'revokeAttestation is not supported: the AIM server registers no route that revokes an attestation'
    );
  }

  /**
   * List all agent cards.
   */
  async listAgentCards(limit = 100, offset = 0): Promise<A2AAgentCard[]> {
    const response = await this.get<{ cards: A2AAgentCard[] }>(
      `${A2A_BASE_PATH}/cards?limit=${limit}&offset=${offset}`
    );
    return response.cards ?? [];
  }

  // ==================== Intent-Based Discovery ====================

  /**
   * Route a natural language intent to capable agents.
   *
   * Uses full-text search to find agents with skills matching the intent.
   * Returns agents ranked by relevance and trust score.
   *
   * @param intent Natural language description of what you need (e.g., "analyze code quality")
   * @param minTrustScore Minimum trust score required (0.0 to 1.0)
   */
  async routeByIntent(intent: string, minTrustScore = 0): Promise<CapableAgent[]> {
    const response = await this.post<{ agents: CapableAgent[] }>(
      `${A2A_BASE_PATH}/discovery/route`,
      { intent, minTrustScore }
    );
    return response.agents ?? [];
  }

  /**
   * Find agents capable of handling specific skills.
   */
  async getCapableAgents(skillIds: string[], minTrustScore = 0): Promise<CapableAgent[]> {
    const response = await this.post<{ agents: CapableAgent[] }>(
      `${A2A_BASE_PATH}/discovery/capable`,
      { skillIds, minTrustScore }
    );
    return response.agents ?? [];
  }

  // ==================== Security Policy Operations ====================

  /**
   * Check security policy before making an A2A call.
   *
   * Evaluates security settings to determine if an A2A call is allowed.
   * In "monitor" mode, violations are logged but allowed.
   * In "strict" mode, violations block the request.
   */
  async checkSecurity(targetAgentId: string, skillId?: string): Promise<A2ASecurityCheckResult> {
    const body: Record<string, string> = { targetAgentId };
    if (skillId) {
      body.skillId = skillId;
    }
    return this.post<A2ASecurityCheckResult>(`${A2A_BASE_PATH}/security/check`, body);
  }

  /**
   * Get organization's A2A security settings.
   */
  async getSecuritySettings(): Promise<A2ASecuritySettings> {
    return this.get<A2ASecuritySettings>(`${A2A_BASE_PATH}/security/settings`);
  }

  /**
   * Update organization's A2A security settings.
   */
  async updateSecuritySettings(settings: Partial<A2ASecuritySettings>): Promise<A2ASecuritySettings> {
    return this.put<A2ASecuritySettings>(`${A2A_BASE_PATH}/security/settings`, settings);
  }

  /**
   * Get recent security violations.
   */
  async getSecurityViolations(limit = 100): Promise<A2ASecurityViolation[]> {
    const response = await this.get<{ violations: A2ASecurityViolation[] }>(
      `${A2A_BASE_PATH}/security/violations?limit=${limit}`
    );
    return response.violations ?? [];
  }

  // ==================== Request Signing & Verification ====================

  /**
   * Sign an outbound A2A request using Ed25519.
   */
  async signRequest(method: string, path: string, body?: string): Promise<A2ARequestSignature> {
    return this.post<A2ARequestSignature>(`${A2A_BASE_PATH}/sign`, { method, path, body });
  }

  /**
   * Verify an incoming A2A request signature.
   *
   * The server looks up the public key it holds for `agentId` and checks the
   * signature over the bytes of `requestHash`. It accepts a timestamp close to
   * its own clock and a nonce it has not recorded before.
   *
   * The server computes the hash it signs as the SHA-256 of the method, path,
   * timestamp, nonce and the hex SHA-256 of the body, joined by newlines. Compute
   * `requestHash` from the request you received, not from a value its sender gives.
   *
   * Rejects when the server refuses the request, which it answers with 401.
   *
   * @param agentId ID of the agent that signed the request
   * @param timestamp Unix timestamp the request was signed with, in seconds
   * @param nonce Nonce the request was signed with
   * @param signature Ed25519 signature, base64
   * @param requestHash SHA-256 hash of the request, hex
   */
  async verifyRequest(
    agentId: string,
    timestamp: number,
    nonce: string,
    signature: string,
    requestHash: string
  ): Promise<A2AVerificationResult> {
    return this.post<A2AVerificationResult>('/api/v1/a2a/verify', {
      agentId,
      timestamp,
      nonce,
      signature,
      requestHash,
    });
  }

  // ==================== Trust Score Operations ====================

  /**
   * Get trust score for another agent.
   */
  async getTrustScore(targetAgentId: string): Promise<A2ATrustScore> {
    return this.get<A2ATrustScore>(`${A2A_BASE_PATH}/trust/${targetAgentId}`);
  }

  /**
   * @deprecated The server refuses this write with 405: the A2A trust score is
   * measured from recorded interactions (recordInteraction, the task path) and
   * recomputed by the server, not asserted by a caller. Kept so existing code
   * still compiles; it now surfaces the server's refusal instead of returning a
   * score that ignored its input.
   */
  async updateTrustScore(
    targetAgentId: string,
    score: number,
    confidence: number,
    factors?: Record<string, number>
  ): Promise<A2ATrustScore> {
    return this.put<A2ATrustScore>(`${A2A_BASE_PATH}/trust/${targetAgentId}`, {
      score,
      confidence,
      factors,
    });
  }

  /**
   * Record a successful interaction with another agent.
   */
  async recordSuccessfulInteraction(
    targetAgentId: string,
    taskType: string,
    durationMs: number
  ): Promise<A2ATrustScore> {
    return this.post<A2ATrustScore>(`${A2A_BASE_PATH}/trust/${targetAgentId}/interaction`, {
      success: true,
      taskType,
      durationMs,
    });
  }

  /**
   * Record a failed interaction with another agent.
   */
  async recordFailedInteraction(
    targetAgentId: string,
    taskType: string,
    errorReason: string
  ): Promise<A2ATrustScore> {
    return this.post<A2ATrustScore>(`${A2A_BASE_PATH}/trust/${targetAgentId}/interaction`, {
      success: false,
      taskType,
      errorReason,
    });
  }

  /**
   * List all peer trust relationships.
   */
  async listPeerTrusts(): Promise<A2APeerTrust[]> {
    const response = await this.get<{ peers: A2APeerTrust[] }>(`${A2A_BASE_PATH}/peers`);
    return response.peers ?? [];
  }

  /**
   * Get trust relationship with a specific peer agent.
   */
  async getPeerTrust(peerAgentId: string): Promise<A2APeerTrust> {
    return this.get<A2APeerTrust>(
      `${A2A_BASE_PATH}/agents/${this.getAgentId()}/peers/${peerAgentId}/trust`
    );
  }

  /**
   * Compute and update the A2A trust score for this agent.
   */
  async computeTrustScore(): Promise<A2ATrustScore> {
    return this.post<A2ATrustScore>(
      `${A2A_BASE_PATH}/agents/${this.getAgentId()}/trust-score/compute`,
      {}
    );
  }

  // ==================== Consent Management (GDPR/PSD2) ====================

  /**
   * Record consent for cross-agent data sharing.
   *
   * @param userId - ID of the user granting consent
   * @param recipientAgentId - ID of the agent receiving data
   * @param scope - Consent scopes (e.g., ['pii', 'payment'])
   * @param purpose - Purpose of the consent
   * @param dataTypes - Types of data being shared
   * @param consentMethod - How consent was obtained (explicit_consent, contract, etc.)
   * @param expiresInHours - Hours until consent expires
   */
  async recordConsent(
    userId: string,
    recipientAgentId: string,
    scope: string[],
    purpose: string,
    dataTypes: string[],
    consentMethod = 'explicit_consent',
    expiresInHours = 24
  ): Promise<A2AConsent> {
    return this.post<A2AConsent>(`${A2A_BASE_PATH}/consent`, {
      userId,
      grantorAgentId: this.agentId,
      recipientAgentId,
      scope,
      purpose,
      dataTypes,
      consentMethod,
      expiresInHours,
    });
  }

  /**
   * Check if consent exists for a specific scope.
   */
  async checkConsent(
    userId: string,
    recipientAgentId: string,
    scope: string
  ): Promise<{ hasConsent: boolean; consent?: A2AConsent }> {
    const query = `userId=${encodeURIComponent(userId)}&grantorAgentId=${encodeURIComponent(this.agentId)}&recipientAgentId=${encodeURIComponent(recipientAgentId)}&scope=${encodeURIComponent(scope)}`;
    return this.get<{ hasConsent: boolean; consent?: A2AConsent }>(
      `${A2A_BASE_PATH}/consent/check?${query}`
    );
  }

  /**
   * Revoke consent for cross-agent data sharing.
   */
  async revokeConsent(consentId: string, reason: string): Promise<A2AConsent> {
    return this.post<A2AConsent>(`${A2A_BASE_PATH}/consent/${consentId}/revoke`, { reason });
  }

  /**
   * List all consents for a user.
   */
  async listUserConsents(userId: string, includeRevoked = false): Promise<A2AConsent[]> {
    const response = await this.get<{ consents: A2AConsent[] }>(
      `${A2A_BASE_PATH}/consent/user/${encodeURIComponent(userId)}?includeRevoked=${includeRevoked}`
    );
    return response.consents ?? [];
  }

  // ==================== Policy Evaluation ====================

  /**
   * Evaluate the A2A policies of the caller's organization for an event
   * between this agent (the client) and a remote agent.
   *
   * POST /api/v1/a2a/policies/evaluate reads `event`, `clientAgentId`,
   * `remoteAgentId` and `skillId`; the organization is the one the caller's
   * credentials carry.
   *
   * @param event - The event, e.g. `task.create` or `task.received`
   * @param remoteAgentId - ID of the remote agent
   * @param skillId - The skill the event invokes, if any
   * @returns The decision, ALLOW or DENY, and the policies evaluated
   */
  async evaluatePolicy(event: string, remoteAgentId: string, skillId?: string): Promise<A2APolicyDecision> {
    return this.post<A2APolicyDecision>(`${A2A_BASE_PATH}/policies/evaluate`, {
      event,
      clientAgentId: this.agentId || this.getAgentId(),
      remoteAgentId,
      skillId,
    });
  }

  // ==================== Task Logging ====================

  /**
   * Log an A2A task for audit trail.
   *
   * @param targetAgentId - ID of the target agent
   * @param taskId - External task ID
   * @param taskType - Type of task
   * @param status - Task status (SUBMITTED, WORKING, COMPLETED, FAILED)
   */
  async logTask(
    targetAgentId: string,
    taskId: string,
    taskType: string,
    status: string
  ): Promise<{ id: string; createdAt: string }> {
    return this.post<{ id: string; createdAt: string }>(`${A2A_BASE_PATH}/tasks`, {
      targetAgentId,
      taskId,
      taskType,
      status,
    });
  }

  /**
   * Get task history for interactions with a target agent: the tasks your
   * organization can see in which the target agent is the client or the remote
   * agent, newest first.
   *
   * @param targetAgentId - ID of the target agent
   * @param limit - Maximum number of results
   */
  async getTaskHistory(
    targetAgentId: string,
    limit = 50
  ): Promise<Array<{ id: string; taskId: string; taskType: string; status: string; createdAt: string }>> {
    const response = await this.get<{
      tasks: Array<{
        id: string;
        externalTaskId: string;
        contextId?: string;
        clientAgentId: string;
        remoteAgentId: string;
        state: string;
        createdAt: string;
      }> | null;
    }>(`${A2A_BASE_PATH}/tasks?agentId=${encodeURIComponent(targetAgentId)}&limit=${limit}`);
    // The server drops an agentId it cannot parse and lists every task instead,
    // so keep only the tasks the target agent took part in.
    // Agent IDs are UUIDs, which are case-insensitive, so compare them that way.
    const target = targetAgentId.toLowerCase();
    return (response.tasks ?? [])
      .filter((task) => task.clientAgentId?.toLowerCase() === target || task.remoteAgentId?.toLowerCase() === target)
      .map((task) => ({
        id: task.id,
        taskId: task.externalTaskId,
        // logTask stores taskType as the task's contextId.
        taskType: task.contextId ?? '',
        status: task.state,
        createdAt: task.createdAt,
      }));
  }

  /**
   * Update the state of an A2A task.
   *
   * @param taskId - Task ID to update
   * @param state - New state (SUBMITTED, WORKING, INPUT_NEEDED, COMPLETED, FAILED, CANCELLED)
   * @param errorCode - Optional error code if failed
   * @param errorMessage - Optional error message if failed
   */
  async updateTaskState(
    taskId: string,
    state: string,
    errorCode?: string,
    errorMessage?: string
  ): Promise<{ updated: boolean }> {
    const body: Record<string, string> = { state };
    if (errorCode) {
      body.errorCode = errorCode;
    }
    if (errorMessage) {
      body.errorMessage = errorMessage;
    }
    return this.put<{ updated: boolean }>(`${A2A_BASE_PATH}/tasks/${taskId}/state`, body);
  }

  // ==================== Skill Operations ====================

  /**
   * Register a skill for the current agent, or for `skill.agentId`.
   *
   * Sends the members `POST /api/v1/a2a/skills` reads, each example as a
   * string. An example passed as an object (the earlier `A2ASkillExample`
   * shape) is sent as its JSON text; the route refuses a non-string example.
   *
   * @example
   * ```typescript
   * const skill = await a2a.registerSkill({
   *   id: 'summarize',
   *   name: 'Summarize',
   *   examples: ['Summarize this article'],
   * });
   * skill.examples; // ['Summarize this article']
   * ```
   */
  async registerSkill(skill: A2ASkillRegistration): Promise<A2ARegisteredSkill> {
    return this.post<A2ARegisteredSkill>(`${A2A_BASE_PATH}/skills`, {
      agentId: skill.agentId,
      id: skill.id,
      name: skill.name,
      description: skill.description,
      tags: skill.tags,
      inputModes: skill.inputModes,
      outputModes: skill.outputModes,
      examples: skill.examples?.map(exampleText),
    });
  }

  /**
   * List all skills for the current agent.
   */
  async listSkills(): Promise<A2ASkill[]> {
    return this.getSkills(this.getAgentId());
  }

  /**
   * Get skills for a specific agent.
   */
  async getSkills(agentId: string): Promise<A2ASkill[]> {
    const response = await this.get<{ skills: A2ASkill[] }>(
      `${A2A_BASE_PATH}/agents/${agentId}/skills`
    );
    return response.skills ?? [];
  }

  /**
   * Search for skills across all agents.
   */
  async searchSkills(query: string, limit = 20): Promise<Array<Record<string, unknown>>> {
    const response = await this.get<{ skills: Array<Record<string, unknown>> }>(
      `${A2A_BASE_PATH}/skills/search?q=${encodeURIComponent(query)}&limit=${limit}`
    );
    return response.skills ?? [];
  }

  /**
   * Delete one stored skill.
   *
   * `skillId` is the stored skill's `id`, the UUID `listSkills` and
   * `getSkills` list each skill with, not the skill's own `skillId` name;
   * the server answers any other form with 400. An agent deletes its
   * own skills, and a user with the role member or above deletes a skill of
   * an agent of the user's organization. The server answers 404, and this
   * method throws, for a skill that does not exist and for one the caller
   * does not own. Once it resolves, the skill is no longer listed, found by
   * `searchSkills` or routed to by intent. The agent's stored card document
   * is not changed.
   *
   * @example
   * ```typescript
   * const [skill] = await a2a.listSkills();
   * await a2a.deleteSkill(skill.id);
   * ```
   */
  async deleteSkill(skillId: string): Promise<void> {
    await this.delete(`${A2A_BASE_PATH}/skills/${skillId}`);
  }

  // ==================== URL-Based Discovery ====================

  /**
   * Discover agent by URL (fetch and register their agent card).
   */
  async discoverAgent(agentUrl: string): Promise<A2AAgentCard> {
    const cardUrl = agentUrl.endsWith('/')
      ? `${agentUrl}.well-known/agent.json`
      : `${agentUrl}/.well-known/agent.json`;
    return this.registerAgentCard(cardUrl);
  }

  // ==================== Helper Methods ====================

  private getAgentId(): string {
    const credentials = this.aimClient.getCredentials();
    if (!credentials) {
      throw new Error('No credentials available. Register an agent first.');
    }
    return credentials.agentId;
  }

  /**
   * The bearer is the agent's OAuth access token. The agent ID is not a
   * credential: the server rejects it as a bearer, so it is never sent as one.
   */
  private async getHeaders(): Promise<Record<string, string>> {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
    };

    const token = await this.aimClient.getAccessToken();
    if (token) {
      headers['Authorization'] = `Bearer ${token}`;
    }

    return headers;
  }

  private async get<T>(path: string): Promise<T> {
    const baseUrl = (this.aimClient as unknown as { config: { baseUrl: string } }).config.baseUrl;
    const response = await fetch(`${baseUrl}${path}`, {
      method: 'GET',
      headers: await this.getHeaders(),
    });

    if (!response.ok) {
      throw new Error(`A2A request failed: ${response.status} ${response.statusText}`);
    }

    return (await response.json()) as T;
  }

  private async post<T>(path: string, body: unknown): Promise<T> {
    const baseUrl = (this.aimClient as unknown as { config: { baseUrl: string } }).config.baseUrl;
    const response = await fetch(`${baseUrl}${path}`, {
      method: 'POST',
      headers: await this.getHeaders(),
      body: JSON.stringify(body),
    });

    if (!response.ok) {
      throw new Error(`A2A request failed: ${response.status} ${response.statusText}`);
    }

    return (await response.json()) as T;
  }

  private async put<T>(path: string, body: unknown): Promise<T> {
    const baseUrl = (this.aimClient as unknown as { config: { baseUrl: string } }).config.baseUrl;
    const response = await fetch(`${baseUrl}${path}`, {
      method: 'PUT',
      headers: await this.getHeaders(),
      body: JSON.stringify(body),
    });

    if (!response.ok) {
      throw new Error(`A2A request failed: ${response.status} ${response.statusText}`);
    }

    return (await response.json()) as T;
  }

  private async delete(path: string): Promise<void> {
    const baseUrl = (this.aimClient as unknown as { config: { baseUrl: string } }).config.baseUrl;
    const response = await fetch(`${baseUrl}${path}`, {
      method: 'DELETE',
      headers: await this.getHeaders(),
    });

    if (!response.ok) {
      throw new Error(`A2A request failed: ${response.status} ${response.statusText}`);
    }
  }
}

/**
 * Create an A2A client from an AIM client.
 */
export function createA2AClient(aimClient: AIMClient): A2AClient {
  return new A2AClient(aimClient);
}

/**
 * Simple intent-based agent discovery.
 *
 * @example
 * ```typescript
 * import { findAgentForIntent, AIMClient } from '@opena2a/aim-sdk';
 *
 * const client = new AIMClient();
 * const agent = await findAgentForIntent(client, 'analyze code quality');
 * console.log('Found agent:', agent?.name);
 * ```
 */
export async function findAgentForIntent(
  aimClient: AIMClient,
  intent: string,
  minTrustScore = 0
): Promise<CapableAgent | null> {
  const a2a = new A2AClient(aimClient);
  const agents = await a2a.routeByIntent(intent, minTrustScore);
  return agents.length > 0 ? agents[0] : null;
}
