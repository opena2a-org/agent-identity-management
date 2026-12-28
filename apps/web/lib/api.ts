"use client";

import { toast } from "sonner";
import { defaultApiHost, derivedBackendHost } from "./backend-host";
import { forgetOnboardingViewed } from "./onboarding-viewed";
import { normalizeViolation, type SecurityViolation } from "./violations";
import { SERVER_ERROR_MESSAGE, isServerErrorStatus } from "./error-messages";
import { withStorageLease } from "./storage-lease";
import { INVALID_PASSWORD_CODE } from "./account-deletion";

/**
 * An Error thrown for a non-2xx response, carrying the status, the backend's code when it
 * sent one, the seconds its Retry-After header asked the client to wait, and the
 * organization the refusal names (a password sign-in refused with the code
 * provider_sign_in_required names the user's organization).
 */
export type ApiRequestError = Error & {
  status?: number;
  code?: string;
  retryAfterSeconds?: number;
  organizationId?: string;
};

/**
 * The seconds a Retry-After header asks for: its delay-seconds form, or the time until its
 * HTTP-date form (0 once that has passed). Undefined when the header is absent or is
 * neither form.
 */
export function retryAfterSeconds(header: string | null, now: number = Date.now()): number | undefined {
  const value = header?.trim();
  if (!value) return undefined;
  if (/^\d+$/.test(value)) return Number(value);
  // Every HTTP-date form begins with the day's name; Date.parse alone reads "-5" as a year.
  if (!/^[A-Za-z]/.test(value)) return undefined;
  const at = Date.parse(value);
  if (Number.isNaN(at)) return undefined;
  return Math.max(0, Math.ceil((at - now) / 1000));
}

/** The error a 5xx answer becomes: SERVER_ERROR_MESSAGE, whatever the body said. */
function serverError(status: number): ApiRequestError {
  const err = new Error(SERVER_ERROR_MESSAGE) as ApiRequestError;
  err.status = status;
  return err;
}

const SESSION_EXPIRED_TOAST_ID = "session-expired";

// The Web Lock every tab of this origin takes before it refreshes the session.
const TOKEN_REFRESH_LOCK = "aim:token-refresh";

// Where the browser has no Web Locks, the localStorage key whose lease is taken instead.
const TOKEN_REFRESH_LEASE = "token_refresh_lease";

type TokenPair = { accessToken: string; refreshToken: string };

// Routes under these prefixes do not check the session, so a 401 from one of them is that
// route's own refusal (a wrong password at sign-in, a refused identity provider sign-in),
// never an expired session.
const SESSIONLESS_ROUTE_PREFIXES = ["/api/v1/public/", "/api/v1/auth/oidc/"];

function isSessionlessRoute(endpoint: string): boolean {
  return SESSIONLESS_ROUTE_PREFIXES.some((prefix) => endpoint.startsWith(prefix));
}

// Runtime API URL configuration
// CRITICAL: This function MUST be called ONLY in browser context (client-side)
// to ensure proper URL detection for environment-agnostic deployments
const getApiUrl = (): string => {
  // Defense: If somehow called during SSR, throw clear error
  if (typeof window === "undefined") {
    throw new Error(
      "getApiUrl() MUST be called in browser context only. Check your component for SSR issues."
    );
  }

  // 1. Check for runtime config (set by server via script injection)
  if ((window as any).__RUNTIME_CONFIG__?.apiUrl) {
    console.log(
      "[API] Using runtime config URL:",
      (window as any).__RUNTIME_CONFIG__.apiUrl
    );
    return (window as any).__RUNTIME_CONFIG__.apiUrl;
  }

  // 2. Auto-detect from window location (PRIMARY method for environment-agnostic deployment)
  // IMPORTANT: Do this BEFORE checking process.env because Next.js bakes env vars at build time
  const { protocol, hostname } = window.location;

  // 'aim-frontend', 'aim-dev-frontend' or any hostname the rule in lib/backend-host.ts
  // covers. The page's connect-src policy lists the backend for the same hostnames.
  const backendHost = derivedBackendHost(hostname);
  if (backendHost) {
    const detectedUrl = `${protocol}//${backendHost}`;
    console.log("[API] Auto-detected URL from hostname:", detectedUrl);
    return detectedUrl;
  }

  // 3. Check for NEXT_PUBLIC_API_URL environment variable
  if (process.env.NEXT_PUBLIC_API_URL) {
    console.log(
      "[API] Using NEXT_PUBLIC_API_URL:",
      process.env.NEXT_PUBLIC_API_URL
    );
    return process.env.NEXT_PUBLIC_API_URL;
  }

  // 4. No URL named anywhere: the API's default port on the dashboard's host, which the
  // page's connect-src lists (lib/backend-host.ts). For a hostname no policy can list,
  // the dashboard's own origin.
  const defaultHost = defaultApiHost(hostname);
  const defaultUrl = defaultHost ? `${protocol}//${defaultHost}` : window.location.origin;
  console.log("[API] No API URL configured, using:", defaultUrl);
  return defaultUrl;
};

// Agent types representing different AI models, frameworks, and architectures
export type AgentType =
  // LLM Provider-based agents
  | "claude"          // Anthropic Claude models
  | "gpt"             // OpenAI GPT models
  | "gemini"          // Google Gemini models
  | "llama"           // Meta Llama models
  | "mistral"         // Mistral AI models
  | "cohere"          // Cohere models
  // Framework-based agents
  | "langchain"       // LangChain agents
  | "llamaindex"      // LlamaIndex agents
  | "autogen"         // Microsoft AutoGen
  | "crewai"          // CrewAI multi-agent
  | "langgraph"       // LangGraph workflows
  | "haystack"        // Haystack pipelines
  | "semantic_kernel" // Microsoft Semantic Kernel
  // Copilot/Assistant types
  | "copilot"         // GitHub Copilot, Microsoft Copilot, etc.
  | "assistant"       // OpenAI Assistants, custom assistants
  | "chatbot"         // Conversational chatbots
  // Autonomous agents
  | "autogpt"         // AutoGPT
  | "babyagi"         // BabyAGI
  // Generic types
  | "custom"          // Custom/other agent types
  | "ai_agent";       // Legacy type (for backwards compatibility)

export interface Agent {
  id: string;
  organizationId: string;
  name: string;
  displayName: string;
  description: string;
  agentType: AgentType;
  status: "pending" | "verified" | "suspended" | "revoked";
  version: string;
  publicKey?: string | null;    // Ed25519 public key
  lastActive?: string | null;   // Time of the agent's latest successful authenticated call; empty until its first one
  trustScore: number;
  talksTo?: string[];
  capabilities?: any[];
  metadata?: Record<string, any>; // Custom agent metadata (model, department, owner, etc.)
  createdAt: string;
  updatedAt: string;
  // Audit trail fields
  createdBy?: string;           // User UUID who created this agent
  createdByName?: string;       // Name of the creator (denormalized)
  createdByEmail?: string;      // Email of the creator (denormalized)
  createdBySdkTokenId?: string; // SDK token used to create this agent (for revocation tracking)
  createdByApiKeyId?: string;   // API key used to create this agent (for revocation tracking)
  updatedBy?: string;           // User UUID who last updated this agent
  updatedByName?: string;       // Name of the updater (denormalized)
  updatedByEmail?: string;      // Email of the updater (denormalized)
  // Auto-generated API key (only present on creation response, never stored)
  apiKey?: {
    key: string;       // Full API key (only shown once!)
    id: string;
    name: string;
    prefix: string;
    expiresAt: string | null;
    createdAt: string;
  };
  apiKeyWarning?: string;  // Warning to store the API key securely
  apiKeyError?: string;    // Error message if API key generation failed
}

export interface Organization {
  id: string;
  name: string;
  maxAgents: number;
  isActive: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface User {
  id: string;
  organizationId?: string;
  organizationName?: string;
  email: string;
  name: string;
  avatarUrl?: string;
  role: "admin" | "manager" | "member" | "viewer" | "pending";
  status: "active" | "pending_approval" | "suspended" | "deactivated";
  forcePasswordChange?: boolean;
  createdAt: string;
  provider?: string;
  lastLoginAt?: string;
  requestedAt?: string;
  pictureUrl?: string;
  isRegistrationRequest?: boolean;
}

// An accepted request for the deletion of the signed-in user's account: the account
// is deactivated, and the server deletes it from deletionDueAt, 29 days after
// deletionRequestedAt.
export interface AccountDeletion {
  status: "deactivated";
  deletionRequestedAt: string;
  deletionDueAt: string;
}

/** The answer of POST /api/v1/auth/oidc/{organizationId}/login: where the browser goes, and the flow to send back. */
export interface OidcSignInStart {
  authorizationUrl: string;
  flow: string;
  expiresAt: string;
}

/** The answer of POST /api/v1/auth/oidc/callback: a login pair and the user it signs in. */
export interface OidcSignInAnswer {
  accessToken: string;
  refreshToken: string;
  user: Pick<User, "id" | "email" | "name" | "role" | "organizationId" | "forcePasswordChange">;
}

/** The role an OpenID Connect sign-in gives a user it creates; never admin. */
export type OidcProvisionedRole = "viewer" | "member" | "manager";

/** What an organization's OpenID Connect sign-in does for an email no user of it has. */
export interface OidcProvisioning {
  enabled: boolean;
  role?: OidcProvisionedRole;
  emailDomains?: string[];
}

/**
 * The answer of GET and PUT /api/v1/admin/oidc-sign-in: the organization's provider, or
 * configured false. It never carries the client secret, only whether one is stored.
 */
export interface OidcSignInConfiguration {
  configured: boolean;
  /** The redirect URI to register with the provider. */
  redirectUrl: string;
  issuer?: string;
  clientId?: string;
  clientSecretSet?: boolean;
  provisioning?: OidcProvisioning;
  requireProviderSignIn?: boolean;
  updatedBy?: string;
  updatedAt?: string;
}

/**
 * The body of PUT /api/v1/admin/oidc-sign-in. An empty clientSecret keeps the stored client
 * secret when the stored provider has the same issuer and client id.
 */
export interface OidcSignInConfigurationInput {
  issuer: string;
  clientId: string;
  clientSecret: string;
  provisioning: OidcProvisioning;
  requireProviderSignIn: boolean;
}

export interface APIKey {
  id: string;
  agentId: string;
  name: string;
  prefix: string;
  lastUsedAt?: string;
  expiresAt?: string;
  isActive: boolean;
  createdAt: string;
  agentName?: string; // Optional - may be included by backend in some responses
}

export type TagCategory =
  | "resource_type"
  | "environment"
  | "agent_type"
  | "data_classification"
  | "custom";

export interface Tag {
  id: string;
  organizationId: string;
  key: string;
  value: string;
  category: TagCategory;
  description: string;
  color: string;
  createdAt: string;
  createdBy: string;
}

export interface CreateTagInput {
  key: string;
  value: string;
  category: TagCategory;
  description?: string;
  color?: string;
}

export interface AddTagsInput {
  tagIds: string[];
}

// A2A Protocol Types
export interface A2AAgentCard {
  id: string;
  agentId: string;
  name: string;
  description?: string;
  url: string;
  version?: string;
  provider?: {
    organization: string;
    url?: string;
  };
  capabilities?: {
    streaming: boolean;
    pushNotifications: boolean;
    stateTransitionHistory: boolean;
  };
  skills?: A2ASkill[];
  authentication?: {
    schemes: string[];
    credentials?: string;
  };
  defaultInputModes?: string[];
  defaultOutputModes?: string[];
  supportsAuthenticatedExtendedCard?: boolean;
  aimAttestation?: string;
  aimAttestationExpiresAt?: string;
  publicKey?: string;
  verified: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface A2ASkill {
  id: string;
  name: string;
  description?: string;
  tags?: string[];
  examples?: string[];
  inputModes?: string[];
  outputModes?: string[];
}

export interface A2ATrustScore {
  id: string;
  evaluatorAgentId: string;
  subjectAgentId: string;
  score: number;
  confidence: number;
  interactionCount: number;
  successfulInteractions: number;
  failedInteractions: number;
  lastInteractionAt?: string;
  factors?: Record<string, number>;
  createdAt: string;
  updatedAt: string;
}

export interface A2AConsent {
  id: string;
  userId: string;
  sourceAgentId: string;
  targetAgentId: string;
  purpose: string;
  dataTypes: string[];
  status: "pending" | "granted" | "denied" | "revoked" | "expired";
  grantedAt?: string;
  expiresAt?: string;
  revokedAt?: string;
  revocationReason?: string;
  legalBasis?: string;
  retentionPeriod?: string;
  metadata?: Record<string, any>;
  createdAt: string;
  updatedAt: string;
}

export interface A2ATask {
  id: string;
  externalTaskId: string;
  contextId?: string;
  clientAgentId: string;
  clientAgentName?: string;
  remoteAgentId: string;
  remoteAgentName?: string;
  skillId?: string;
  state: "SUBMITTED" | "WORKING" | "INPUT_NEEDED" | "COMPLETED" | "FAILED" | "CANCELLED";
  policyDecision?: Record<string, any>;
  clientTrustScoreSnapshot?: number;
  remoteTrustScoreSnapshot?: number;
  messageCount: number;
  durationMs?: number;
  errorCode?: string;
  errorMessage?: string;
  createdAt: string;
  startedAt?: string;
  completedAt?: string;
}

export interface A2APeerTrust {
  id: string;
  agentId: string;
  agentName?: string;
  peerAgentId: string;
  peerAgentName?: string;
  tasksInitiated: number;
  tasksInitiatedCompleted: number;
  tasksInitiatedFailed: number;
  tasksReceived: number;
  tasksReceivedCompleted: number;
  tasksReceivedFailed: number;
  successRate: number;
  avgResponseTimeMs?: number;
  p95ResponseTimeMs?: number;
  peerTrustScore: number;
  trustComputedAt?: string;
  trustDataPoints: number;
  firstInteractionAt?: string;
  lastInteractionAt?: string;
  createdAt: string;
  updatedAt: string;
}

export interface AgentCapability {
  id: string;
  agentId: string;
  capabilityType: string;
  capabilityScope?: Record<string, any>;
  grantedBy?: string;
  grantedAt: string;
  revokedAt?: string;
  createdAt: string;
  updatedAt: string;
}

// Capability definition from the capability registry
export interface CapabilityDefinition {
  type: string;
  name: string;
  description: string;
  category: string;
  riskLevel: "low" | "medium" | "high" | "critical";
  capabilityType: "core" | "custom";
}

// Response from GET /api/v1/capabilities
export interface ListCapabilitiesResponse {
  capabilities: CapabilityDefinition[];
  reservedNamespaces: string[];
  validationPattern: string;
}

export interface SDKToken {
  id: string;
  userId: string;
  organizationId: string;
  tokenId: string;
  deviceName?: string;
  deviceFingerprint?: string;
  ipAddress?: string;
  userAgent?: string;
  lastUsedAt?: string;
  lastIpAddress?: string;
  usageCount: number;
  createdAt: string;
  expiresAt: string;
  revokedAt?: string;
  revokeReason?: string;
  metadata?: Record<string, any>;
}

// Alert channels (/api/v1/alert-channels): where an organization's alerts are
// sent, each at or above the channel's severity floor.
export type AlertChannelKind = "slack" | "pagerduty" | "teams" | "email";

export type AlertChannelSeverity = "info" | "warning" | "high" | "critical";

// A channel's destination. slack and teams take webhookUrl, pagerduty takes
// routingKey and email takes recipients. In an answer, webhookUrl and
// routingKey are masked to "****" and their last four characters; recipients
// are answered as stored.
export interface AlertChannelConfig {
  webhookUrl?: string;
  routingKey?: string;
  recipients?: string[];
}

// One channel as the server answers it (domain.AlertChannelView).
// lastDeliveryCode is null when no answer came and always null for email;
// the three lastDelivery fields are null until the first delivery.
export interface AlertChannel {
  id: string;
  name: string;
  kind: AlertChannelKind;
  minSeverity: AlertChannelSeverity;
  isActive: boolean;
  config: AlertChannelConfig;
  lastDeliveryStatus: "delivered" | "failed" | null;
  lastDeliveryCode: number | null;
  lastDeliveryAt: string | null;
  createdAt: string;
  updatedAt: string;
}

// The body of a create or update (application.AlertChannelRequest). A create
// needs name, kind, config and minSeverity. In an update every field is
// optional: an omitted config keeps the stored destination, and a changed
// kind needs a config.
export interface AlertChannelRequest {
  name?: string;
  kind?: AlertChannelKind;
  config?: AlertChannelConfig;
  minSeverity?: AlertChannelSeverity;
  isActive?: boolean;
}

// The outcome of a test message. statusCode is null when no answer came and
// for an email channel. error is the class of a failure, never the
// destination: "status <code>", "timeout", "refused address", "unreachable",
// "email_unavailable" or "email_failed".
export interface AlertChannelTestResult {
  delivered: boolean;
  statusCode: number | null;
  error?: string;
}

// MCP Detection Types
export type DetectionMethod =
  | "manual"
  | "claude_config"
  | "sdk_import"
  | "sdk_runtime"
  | "direct_api"
  | "sdk_integration";

export interface DetectionEvent {
  mcpServer: string;
  detectionMethod: DetectionMethod;
  confidence: number;
  details?: Record<string, any>;
  sdkVersion?: string;
  timestamp: string;
}

export interface DetectionReportRequest {
  detections: DetectionEvent[];
}

export interface DetectionReportResponse {
  success: boolean;
  detectionsProcessed: number;
  newMCPs: string[];
  existingMCPs: string[];
  message: string;
}

export interface DetectedMCPSummary {
  name: string;
  confidenceScore: number;
  detectedBy: DetectionMethod[];
  firstDetected: string;
  lastSeen: string;
}

export interface DetectionStatusResponse {
  agentId: string;
  sdkVersion?: string;
  sdkInstalled: boolean;
  autoDetectEnabled: boolean;
  protocol?: string; // SDK-detected protocol: "mcp", "a2a", "oauth", etc.
  detectedMCPs: DetectedMCPSummary[];
  lastReportedAt?: string;
}

// ✅ Agent Attestation Types (Phase 5: Revolutionary Zero-Effort MCP Verification)
export interface AttestationPayload {
  agentId: string;
  mcpUrl: string;
  mcpName: string;
  capabilitiesFound: string[];
  connectionSuccessful: boolean;
  healthCheckPassed: boolean;
  connectionLatencyMs: number;
  timestamp: string; // ISO 8601 timestamp
  sdkVersion: string;
}

export interface AttestMCPRequest {
  attestation: AttestationPayload;
  signature: string; // Ed25519 signature (base64)
}

export interface AttestMCPResponse {
  success: boolean;
  attestationId: string;
  mcpConfidenceScore: number; // 0-100
  attestationCount: number;
  message: string;
}

export interface AttestationWithAgentDetails {
  id: string;
  agentId: string;
  agentName: string;
  agentTrustScore: number;
  verifiedAt: string; // ISO 8601 timestamp
  expiresAt: string; // ISO 8601 timestamp
  capabilitiesConfirmed: string[];
  connectionLatencyMs: number;
  healthCheckPassed: boolean;
  isValid: boolean;
}

export interface GetMCPAttestationsResponse {
  attestations: AttestationWithAgentDetails[];
  total: number;
  confidenceScore: number; // 0-100
  lastAttestedAt: string; // ISO 8601 timestamp
}

export interface ConnectedAgent {
  id: string;
  name: string;
  displayName: string;
  trustScore: number;
  status: string;
  lastAttestedAt?: string;
  attestationCount: number;
}

export interface GetConnectedAgentsResponse {
  agents: ConnectedAgent[];
  total: number;
}

export interface ConnectedMCPServer {
  id: string;
  organizationId?: string;
  name: string;
  description?: string;
  url: string;
  version?: string;
  publicKey?: string;
  status?: string;
  isVerified?: boolean;
  lastVerifiedAt?: string;
  verificationUrl?: string;
  capabilities?: string[];
  trustScore?: number;
  registeredByAgent?: string | null;
  createdBy?: string;
  createdByName?: string;        // ✅ Audit trail: creator name
  createdByEmail?: string;       // ✅ Audit trail: creator email
  createdBySdkTokenId?: string;  // ✅ SDK token tracking for revocation
  createdByApiKeyId?: string;    // ✅ API key tracking for revocation
  createdAt?: string;
  updatedAt?: string;
  updatedBy?: string;            // ✅ Audit trail: last updater
  updatedByName?: string;        // ✅ Audit trail: updater name
  updatedByEmail?: string;       // ✅ Audit trail: updater email
  tags?: string[] | null;
  verificationMethod: string;
  attestationCount: number;
  confidenceScore: number;
  lastAttestedAt?: string;
}

export interface GetAgentMCPServersResponse {
  mcpServers: ConnectedMCPServer[];
  total: number;
}

/** Onboarding steps the dashboard reports. Token and first-agent events are recorded by the server. */
export type OnboardingClientEvent = "onboarding_viewed" | "tab_selected" | "onboarding_completed" | "onboarding_skipped";
export type OnboardingEventName = OnboardingClientEvent | "token_minted" | "token_exchanged" | "first_agent_registered";
export type OnboardingTab = "python" | "typescript" | "java" | "go" | "cli" | "mcp" | "claude" | "cursor";

/** Time from organization creation to its earliest agent. Seconds are null when nothing was measured. */
export interface TimeToFirstAgentStats {
  organizations: number;
  organizationsWithAgent: number;
  conversionRate: number;
  medianSeconds: number | null;
  p75Seconds: number | null;
  p90Seconds: number | null;
  fastestSeconds: number | null;
  buckets: { label: string; upperSeconds: number | null; count: number }[];
  excludedNegative: number;
}

export interface OnboardingBaseline {
  generatedAt: string;
  windowDays: number;
  allTime: TimeToFirstAgentStats;
  recent: TimeToFirstAgentStats;
  events: { event: OnboardingEventName; organizations: number; total: number }[];
}

class APIClient {
  // The session lives in one place, the localStorage pair auth_token and
  // refresh_token, written and cleared here and read fresh on every use; the
  // client keeps no copy in the tab, so two tabs never disagree on the account.
  private _baseURL: string | null = null;

  constructor() {
    // Constructor does nothing - baseURL is lazily initialized on first use
  }

  // Lazy getter that initializes baseURL only once, on first access (client-side only)
  private get baseURL(): string {
    if (!this._baseURL) {
      this._baseURL = getApiUrl(); // Will throw if called during SSR
    }
    return this._baseURL;
  }

  /**
   * Stores the access token, and starts the absolute session window when this is a
   * new session rather than a token refresh.
   *
   * `sessionKind` is EXPLICIT and must stay explicit. It was previously inferred:
   *
   *     const isFreshLogin = !this.token && !localStorage.getItem("auth_token")
   *
   * which conflated "this is a refresh" with "a login happened while a stale token
   * was still in localStorage" — and the second case is routine, because the 8h cap
   * is only enforced by a timer on a mounted dashboard. Close the tab, come back a
   * day later, and `auth_token` plus a day-old `session_start` are both still there.
   * The login then took the refresh path, left `session_start` untouched, and
   * use-idle-timeout logged the user straight back out with "Your 8-hour session
   * ended." That logout cleared the keys, so the SECOND login worked — the reported
   * symptom was having to sign in twice, every time.
   *
   * A caller knows which operation it is performing; this function cannot know. Do
   * not reintroduce an inference here.
   */
  setToken(
    token: string,
    refreshToken?: string,
    sessionKind: "new-session" | "token-refresh" = "new-session"
  ) {
    if (typeof window !== "undefined") {
      localStorage.setItem("auth_token", token);
      if (refreshToken) {
        localStorage.setItem("refresh_token", refreshToken);
      } else if (sessionKind === "new-session") {
        // A new session never inherits the previous account's refresh token:
        // without one of its own, the stored one is cleared, so the next silent
        // refresh cannot run as whoever was signed in before. A token refresh
        // keeps the current refresh token when the answer carries none.
        localStorage.removeItem("refresh_token");
      }
      // Default is "new-session": a caller that forgets to say gets a usable
      // session rather than a login loop. The cap is a client-side convenience
      // boundary (see use-idle-timeout.ts) — the real boundaries are the access
      // token exp and the refresh-token expiry, which this does not touch.
      if (sessionKind === "new-session") {
        const t = String(Date.now());
        localStorage.setItem("session_start", t);
        localStorage.setItem("last_activity", t);
        forgetOnboardingViewed();
      }
    }
  }

  getToken(): string | null {
    if (typeof window !== "undefined") {
      return localStorage.getItem("auth_token");
    }
    return null;
  }

  getRefreshToken(): string | null {
    if (typeof window !== "undefined") {
      return localStorage.getItem("refresh_token");
    }
    return null;
  }

  clearToken() {
    if (typeof window !== "undefined") {
      localStorage.removeItem("auth_token");
      localStorage.removeItem("refresh_token");
      // Clear idle/absolute session-timeout bookkeeping so the next login
      // starts a fresh session window instead of inheriting a stale start time.
      localStorage.removeItem("session_start");
      localStorage.removeItem("last_activity");
      forgetOnboardingViewed();
    }
  }

  // Refreshes waiting their turn in this tab, used where the browser has no Web
  // Locks (an origin served over plain HTTP that is not localhost).
  private refreshQueue: Promise<unknown> = Promise.resolve();

  /**
   * Runs a refresh under a Web Lock, which holds every other tab of the origin
   * back while it runs, or, where the browser has none, under a lease in the
   * store the tabs share (lib/storage-lease.ts), which narrows the overlap and
   * does not rule it out: two tabs whose claims take longer than the lease's
   * wait to reach each other can both refresh. `replaced` is what the store
   * already answers for the caller, see pairStoredSince.
   */
  private async withRefreshLock(
    work: () => Promise<TokenPair | null>,
    replaced: () => TokenPair | null | undefined
  ): Promise<TokenPair | null> {
    const locks = typeof navigator !== "undefined" ? navigator.locks : undefined;
    if (locks && typeof locks.request === "function") {
      let started = false;
      try {
        return await locks.request(TOKEN_REFRESH_LOCK, () => {
          started = true;
          return work();
        });
      } catch (error) {
        if (started) throw error;
        // The lock manager refused the request itself: take the turn as a
        // browser without Web Locks does.
      }
    }
    // The callers of this tab queue here and ask for the lease one at a time. A
    // caller that queued behind a refresh finds its answer in the store, and
    // takes no lease for it.
    const turn = async (): Promise<TokenPair | null> => {
      const pair = replaced();
      return pair !== undefined ? pair : withStorageLease(TOKEN_REFRESH_LEASE, work);
    };
    const run = this.refreshQueue.then(turn, turn);
    this.refreshQueue = run.catch(() => undefined);
    return run;
  }

  /**
   * Refresh access token using refresh token.
   *
   * A refresh token is single-use: the API rotates it on every refresh, and
   * presenting one that was already rotated ends the whole sign-in. Every tab
   * shares one stored pair, so the refresh is single-flight: a caller waits its
   * turn, then reads the store again, and posts only if the store still holds
   * the pair it was refused with. If another caller rotated the pair meanwhile,
   * this one adopts what is stored and posts nothing.
   *
   * `rejectedAccessToken` is the access token the API just refused, when the
   * caller knows it; without it the stored one at the time of the call is used.
   */
  async refreshAccessToken(
    rejectedAccessToken?: string | null
  ): Promise<TokenPair | null> {
    const seenRefreshToken = this.getRefreshToken();
    if (!seenRefreshToken) {
      return null;
    }
    const seenAccessToken =
      rejectedAccessToken !== undefined ? rejectedAccessToken : this.getToken();

    return this.withRefreshLock(
      () => this.refreshUnlessRotated(seenAccessToken, seenRefreshToken),
      () => this.pairStoredSince(seenAccessToken, seenRefreshToken)
    );
  }

  // The stored pair, when it is complete.
  private storedPair(): TokenPair | null {
    const accessToken = this.getToken();
    const refreshToken = this.getRefreshToken();
    return accessToken && refreshToken ? { accessToken, refreshToken } : null;
  }

  /**
   * What a caller that saw this pair uses instead of refreshing: the pair
   * another caller stored since, or null when the session is gone. Undefined
   * while the store still holds what the caller saw.
   */
  private pairStoredSince(
    seenAccessToken: string | null,
    seenRefreshToken: string
  ): TokenPair | null | undefined {
    if (!this.getRefreshToken()) {
      // Signed out, or refused, while this caller waited.
      return null;
    }
    const stored = this.storedPair();
    if (
      stored &&
      (stored.refreshToken !== seenRefreshToken ||
        stored.accessToken !== seenAccessToken)
    ) {
      // Another caller already replaced the pair: use it.
      return stored;
    }
    return undefined;
  }

  private async refreshUnlessRotated(
    seenAccessToken: string | null,
    seenRefreshToken: string
  ): Promise<TokenPair | null> {
    const replaced = this.pairStoredSince(seenAccessToken, seenRefreshToken);
    const refreshToken = this.getRefreshToken();
    if (replaced !== undefined || !refreshToken) {
      return replaced ?? null;
    }

    // A refusal speaks only for the token that was presented. If the store
    // holds another pair by the time it arrives, that pair is left in place.
    const clearUnlessReplaced = (): TokenPair | null => {
      if (this.getRefreshToken() === refreshToken) {
        this.clearToken();
        return null;
      }
      return this.storedPair();
    };

    try {
      const response = await fetch(`${this.baseURL}/api/v1/auth/refresh`, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
        },
        credentials: "omit", // the session travels only in the Authorization header
        body: JSON.stringify({ refreshToken }),
      });

      if (!response.ok) {
        // Refresh token is invalid or expired
        return clearUnlessReplaced();
      }

      const data = await response.json();
      // Store new tokens (token rotation - old refresh token is now invalid)
      // "token-refresh": must NOT restart the absolute session window, or the 8h
      // cap would never be reached because every refresh would push it out.
      this.setToken(data?.accessToken, data?.refreshToken, "token-refresh");
      return data;
    } catch (error) {
      // Network error or other issue
      return clearUnlessReplaced();
    }
  }

  private async request<T>(
    endpoint: string,
    options: RequestInit = {},
    isRetry: boolean = false
  ): Promise<T> {
    const token = this.getToken();
    const headers: Record<string, string> = {
      "Content-Type": "application/json",
      ...(options.headers as Record<string, string>),
    };

    if (token) {
      headers["Authorization"] = `Bearer ${token}`;
    }

    const response = await fetch(`${this.baseURL}${endpoint}`, {
      ...options,
      headers,
      credentials: "omit", // the session travels only in the Authorization header
    });

    if (response.status === 401 && !isSessionlessRoute(endpoint)) {
      // Try to refresh the token if we haven't already
      if (!isRetry) {
        const refreshResult = await this.refreshAccessToken(token);
        if (refreshResult) {
          // Retry the request with new token
          return this.request<T>(endpoint, options, true);
        }
      }

      // Refresh failed or already retried - redirect to login
      this.clearToken();
      if (typeof window !== "undefined") {
        toast.error("Session expired", {
          id: SESSION_EXPIRED_TOAST_ID,
          description: "Please sign in again to continue.",
        });

        setTimeout(() => {
          window.location.replace("/auth/login");
        }, 1500);
      }
      throw new Error("Unauthorized");
    }

    if (!response.ok) {
      const error = await response
        .json()
        .catch(() => ({ message: "Request failed" }));

      // The refusal's machine-readable reason: reasonCode is the API's member
      // for it; code is the older member the same refusals still carry.
      const reasonCode =
        (typeof error?.reasonCode === "string" && error.reasonCode) ||
        (typeof error?.code === "string" && error.code) ||
        undefined;
      // A 5xx shows SERVER_ERROR_MESSAGE whatever its body says; only a
      // refusal that names its reason (a 503 noAdministrators) keeps its line.
      // Otherwise the backend returns either 'error' or 'message'. Some layers
      // (the panic handler) set `error` to a BOOLEAN with the text in
      // `message`; only ever surface strings, never a stringified true.
      const errorMessage =
        (isServerErrorStatus(response.status) && !reasonCode && SERVER_ERROR_MESSAGE) ||
        (typeof error?.error === "string" && error.error) ||
        (typeof error?.message === "string" && error.message) ||
        `HTTP ${response.status}`;
      const requestError = new Error(errorMessage) as ApiRequestError;
      requestError.status = response.status;
      if (reasonCode) {
        requestError.code = reasonCode;
      }
      if (typeof error?.organizationId === "string" && error.organizationId) {
        requestError.organizationId = error.organizationId;
      }
      const retryAfter = retryAfterSeconds(response.headers.get("Retry-After"));
      if (retryAfter !== undefined) {
        requestError.retryAfterSeconds = retryAfter;
      }
      throw requestError;
    }

    // Handle 204 No Content responses (e.g., DELETE operations)
    if (response.status === 204) {
      return undefined as T;
    }

    // Check if response has content before parsing JSON
    const contentType = response.headers.get("content-type");
    if (contentType && contentType.includes("application/json")) {
      try {
        return await response.json();
      } catch (err) {
        // JSON parsing failed, but response was successful
        console.warn("Failed to parse JSON response:", err);
        return undefined as T;
      }
    }

    // No JSON content, return undefined
    return undefined as T;
  }

  // Auth
  async login(provider: string): Promise<{ redirect_url: string }> {
    return this.request(`/api/v1/oauth/${provider}/login`);
  }

  // One profile request on the wire at a time. The dashboard shell, the sidebar, the
  // header and the deactivation check each ask for the signed-in user when a page
  // loads, and /api/v1/auth/me shares the strict rate limit of the sign-in route, so a
  // caller that asks while a request for the same token is pending shares its answer.
  private currentUserInFlight: { token: string | null; promise: Promise<User> } | null = null;

  getCurrentUser(): Promise<User> {
    const token = this.getToken();
    const inFlight = this.currentUserInFlight;
    if (inFlight && inFlight.token === token) return inFlight.promise;
    const promise: Promise<User> = this.request<User>("/api/v1/auth/me").finally(() => {
      if (this.currentUserInFlight?.promise === promise) this.currentUserInFlight = null;
    });
    this.currentUserInFlight = { token, promise };
    return promise;
  }

  async getCurrentOrganization(): Promise<Organization> {
    return this.request("/api/v1/organizations/current");
  }

  async logout(): Promise<void> {
    // The stored refresh token goes in the body, so the whole sign-in ends
    // even after a refresh has rotated it; the API reads no cookie.
    const refreshToken = this.getRefreshToken();
    await this.request("/api/v1/auth/logout", {
      method: "POST",
      ...(refreshToken ? { body: JSON.stringify({ refreshToken }) } : {}),
    });
    this.clearToken();
  }

  async changePassword(data: {
    email: string;
    currentPassword: string;
    newPassword: string;
  }): Promise<{
    success: boolean;
    user?: User;
    accessToken?: string;
    refreshToken?: string;
    message?: string;
  }> {
    // Use public endpoint for forced password changes (no auth required)
    // Backend expects: email, oldPassword, newPassword
    const payload = {
      email: data.email,
      oldPassword: data.currentPassword,
      newPassword: data.newPassword,
    };

    const response = await fetch(
      `${this.baseURL}/api/v1/public/change-password`,
      {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
        },
        credentials: "omit", // the session travels only in the Authorization header
        body: JSON.stringify(payload),
      }
    );

    if (!response.ok) {
      if (isServerErrorStatus(response.status)) {
        throw serverError(response.status);
      }
      const error = await response.json();
      throw new Error(error.error || "Failed to change password");
    }

    const data_response = await response.json();

    // Store tokens if password change was successful
    if (data_response.success && data_response.accessToken) {
      // "new-session": the credential changed and the old tokens were invalidated.
      this.setToken(data_response.accessToken, data_response.refreshToken, "new-session");
    }

    return data_response;
  }

  // Asks for the deletion of the signed-in user's account, confirmed by the user's
  // password. The server answers a password it refuses with 401 and
  // INVALID_PASSWORD_CODE, which is thrown here with the session kept: request()
  // takes any 401 for a refused session, so it would refresh, send the password a
  // second time and sign out. A 401 without the code refuses the session: the session
  // is refreshed and the request sent once more, and a session still refused is
  // signed out as request() does. An accepted request deactivates the account, whose
  // sessions the server refuses from then on, so the stored session is cleared.
  async requestAccountDeletion(password: string): Promise<AccountDeletion> {
    const path = "/api/v1/auth/delete-account";
    const attempt = async (token: string | null) => {
      const headers: Record<string, string> = { "Content-Type": "application/json" };
      if (token) {
        headers["Authorization"] = `Bearer ${token}`;
      }
      const response = await fetch(`${this.baseURL}${path}`, {
        method: "POST",
        headers,
        credentials: "omit", // the session travels only in the Authorization header
        body: JSON.stringify({ password }),
      });
      return { response, body: await response.json().catch(() => null) };
    };
    const sessionRefused = (answer: { response: Response; body: any }) =>
      answer.response.status === 401 && answer.body?.code !== INVALID_PASSWORD_CODE;

    const token = this.getToken();
    let answer = await attempt(token);
    if (sessionRefused(answer)) {
      const refreshed = await this.refreshAccessToken(token);
      if (refreshed) {
        answer = await attempt(this.getToken());
      }
      if (!refreshed || sessionRefused(answer)) {
        // request() signs the session out and says so when the server refuses it.
        // The password is not sent again.
        return this.request<AccountDeletion>(path, { method: "POST" }, true);
      }
    }

    const { response, body } = answer;
    if (response.ok) {
      // A success without the request's times, such as a proxy's page, does not
      // show that the server took the request, so the session is kept.
      if (typeof body?.deletionRequestedAt !== "string" || typeof body?.deletionDueAt !== "string") {
        throw serverError(response.status);
      }
      this.clearToken();
      return body as AccountDeletion;
    }
    if (isServerErrorStatus(response.status)) {
      throw serverError(response.status);
    }
    const message =
      (typeof body?.error === "string" && body.error) ||
      (typeof body?.message === "string" && body.message) ||
      `HTTP ${response.status}`;
    const requestError = new Error(message) as ApiRequestError;
    requestError.status = response.status;
    const reasonCode =
      (typeof body?.reasonCode === "string" && body.reasonCode) ||
      (typeof body?.code === "string" && body.code) ||
      undefined;
    if (reasonCode) {
      requestError.code = reasonCode;
    }
    const retryAfter = retryAfterSeconds(response.headers.get("Retry-After"));
    if (retryAfter !== undefined) {
      requestError.retryAfterSeconds = retryAfter;
    }
    throw requestError;
  }

  // Public Registration & Login (Email/Password)
  async register(data: {
    email: string;
    firstName: string;
    lastName: string;
    password: string;
    provider: string;
    signupProfile?: {
      role?: string;
      primaryUseCase?: string;
      referralSource?: string;
    };
  }): Promise<{
    success: boolean;
    message: string;
    requestId: string;
    registrationRequest?: { id: string; status: string };
  }> {
    const response = await this.request<{
      success: boolean;
      message: string;
      requestId: string;
    registrationRequest?: { id: string; status: string };
    }>("/api/v1/public/register", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return response;
  }

  async loginWithPassword(data: { email: string; password: string }): Promise<{
    success: boolean;
    message: string;
    user?: User;
    accessToken?: string;
    refreshToken?: string;
    isApproved: boolean;
    requiresPasswordChange?: boolean;
  }> {
    const response = await this.request<{
      success: boolean;
      message: string;
      user?: User;
      accessToken?: string;
      refreshToken?: string;
      isApproved: boolean;
      requiresPasswordChange?: boolean;
    }>("/api/v1/public/login", {
      method: "POST",
      body: JSON.stringify(data),
    });

    // If login successful and user is approved, store tokens
    if (response.success && response.isApproved && response.accessToken) {
      this.setToken(response.accessToken, response.refreshToken, "new-session");
    }

    return response;
  }

  // Sign-in through an organization's OpenID Connect provider. Neither route reads a
  // session: the start answers the provider's authorization URL and the flow the
  // callback sends back with the code and state the provider redirects with.
  async startOidcSignIn(organizationId: string): Promise<OidcSignInStart> {
    return this.request<OidcSignInStart>(
      `/api/v1/auth/oidc/${encodeURIComponent(organizationId)}/login`,
      { method: "POST" }
    );
  }

  async completeOidcSignIn(data: { code: string; state: string; flow: string }): Promise<OidcSignInAnswer> {
    const response = await this.request<OidcSignInAnswer>("/api/v1/auth/oidc/callback", {
      method: "POST",
      body: JSON.stringify(data),
    });
    if (response?.accessToken) {
      this.setToken(response.accessToken, response.refreshToken, "new-session");
    }
    return response;
  }

  // The administration of the caller's organization's OpenID Connect provider (admin role).
  async getOidcSignInConfiguration(): Promise<OidcSignInConfiguration> {
    return this.request<OidcSignInConfiguration>("/api/v1/admin/oidc-sign-in");
  }

  async saveOidcSignInConfiguration(input: OidcSignInConfigurationInput): Promise<OidcSignInConfiguration> {
    return this.request<OidcSignInConfiguration>("/api/v1/admin/oidc-sign-in", {
      method: "PUT",
      body: JSON.stringify(input),
    });
  }

  async removeOidcSignInConfiguration(): Promise<void> {
    await this.request<void>("/api/v1/admin/oidc-sign-in", { method: "DELETE" });
  }

  async checkRegistrationStatus(requestId: string): Promise<{
    status: "pending" | "approved" | "rejected";
    message: string;
  }> {
    return this.request(`/api/v1/public/register/${requestId}/status`);
  }

  async forgotPassword(data: { email: string }): Promise<{
    success: boolean;
    message: string;
  }> {
    return this.request("/api/v1/public/forgot-password", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async resetPassword(data: {
    resetToken: string;
    newPassword: string;
    confirmPassword: string;
  }): Promise<{
    success: boolean;
    message: string;
  }> {
    return this.request("/api/v1/public/reset-password", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  // Agents
  async listAgents(): Promise<{ agents: Agent[] }> {
    return this.request("/api/v1/agents");
  }

  async createAgent(data: Partial<Agent>): Promise<Agent> {
    return this.request("/api/v1/agents", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async getAgent(id: string): Promise<Agent> {
    return this.request(`/api/v1/agents/${id}`);
  }

  async updateAgent(id: string, data: Partial<Agent>): Promise<Agent> {
    return this.request(`/api/v1/agents/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async deleteAgent(id: string): Promise<void> {
    return this.request(`/api/v1/agents/${id}`, { method: "DELETE" });
  }

  async verifyAgent(id: string): Promise<{ verified: boolean }> {
    return this.request(`/api/v1/agents/${id}/verify`, { method: "POST" });
  }

  async suspendAgent(
    id: string
  ): Promise<{ success: boolean; message: string }> {
    return this.request(`/api/v1/agents/${id}/suspend`, { method: "POST" });
  }

  async reactivateAgent(
    id: string
  ): Promise<{ success: boolean; message: string }> {
    return this.request(`/api/v1/agents/${id}/reactivate`, { method: "POST" });
  }

  async rotateAgentCredentials(
    id: string
  ): Promise<{ privateKey: string; publicKey: string; message: string; rotationCount: number }> {
    return this.request(`/api/v1/agents/${id}/rotate-credentials`, {
      method: "POST",
    });
  }

  async adjustAgentTrustScore(
    id: string,
    score: number,
    reason: string
  ): Promise<{ success: boolean; newScore: number }> {
    return this.request(`/api/v1/agents/${id}/trust-score`, {
      method: "PUT",
      body: JSON.stringify({ score, reason }),
    });
  }

  async getAgentTrustScoreHistory(id: string): Promise<{
    agentId: string;
    history: Array<{
      timestamp: string;
      trustScore: number;
      reason: string;
      changedBy: string;
    }>;
  }> {
    return this.request(`/api/v1/agents/${id}/trust-score/history`);
  }

  async getAgentAlerts(id: string, limit = 50, offset = 0): Promise<{
    agentId: string;
    alerts: Array<{
      id: string;
      alertType: string;
      severity: string;
      title: string;
      description: string;
      resourceType: string;
      resourceId: string;
      agentName?: string;
      isAcknowledged: boolean;
      acknowledgedBy?: string;
      acknowledgedAt?: string;
      createdAt: string;
      occurrenceCount?: number;
      lastSeenAt?: string | null;
      metadata?: Record<string, any>;
    }>;
    limit: number;
    offset: number;
  }> {
    return this.request(`/api/v1/agents/${id}/alerts?limit=${limit}&offset=${offset}`);
  }

  // API Keys
  async listAPIKeys(): Promise<{ apiKeys: APIKey[] }> {
    return this.request("/api/v1/api-keys");
  }

  async getAPIKeys(agentId: string): Promise<{ apiKeys: APIKey[] }> {
    return this.request(`/api/v1/api-keys?agent_id=${agentId}`);
  }

  async revokeAPIKey(id: string): Promise<void> {
    return this.request(`/api/v1/api-keys/${id}/disable`, { method: "PATCH" });
  }

  async createAPIKey(
    agentId: string,
    name: string
  ): Promise<{ apiKey: string; id: string }> {
    return this.request("/api/v1/api-keys", {
      method: "POST",
      body: JSON.stringify({ agentId, name }),
    });
  }

  // Disable API key (sets is_active=false)
  async disableAPIKey(id: string): Promise<void> {
    return this.request(`/api/v1/api-keys/${id}/disable`, { method: "PATCH" });
  }

  // Delete API key (only works if already disabled)
  async deleteAPIKey(id: string): Promise<void> {
    return this.request(`/api/v1/api-keys/${id}`, { method: "DELETE" });
  }

  // Trust Score
  async getTrustScore(agentId: string): Promise<{ trustScore: number }> {
    return this.request(`/api/v1/trust-score/agents/${agentId}`);
  }

  async getTrustScoreBreakdown(agentId: string): Promise<{
    agentId: string;
    agentName: string;
    // null while the agent is unscored: scoreStatus is then "unscored".
    overall: number | null;
    scoreStatus?: "measured" | "unscored";
    factors: {
      verificationStatus: number;
      uptime: number;
      successRate: number;
      securityAlerts: number;
      compliance: number;
      age: number;
      driftDetection: number;
      userFeedback: number;
      executionIsolation: number;
    };
    weights: {
      verificationStatus: number;
      uptime: number;
      successRate: number;
      securityAlerts: number;
      compliance: number;
      age: number;
      driftDetection: number;
      userFeedback: number;
      executionIsolation: number;
    };
    contributions: {
      verificationStatus: number;
      uptime: number;
      successRate: number;
      securityAlerts: number;
      compliance: number;
      age: number;
      driftDetection: number;
      userFeedback: number;
      executionIsolation: number;
    };
    confidence: number;
    calculatedAt: string;
  }> {
    return this.request(`/api/v1/trust-score/agents/${agentId}/breakdown`);
  }

  // User management
  async getUsers(limit = 100, offset = 0): Promise<any[]> {
    const response = await this.request<{ users: any[] }>(
      `/api/v1/admin/users?limit=${limit}&offset=${offset}`
    );
    return response.users || [];
  }

  async updateUserRole(userId: string, role: string): Promise<void> {
    return this.request(`/api/v1/admin/users/${userId}/role`, {
      method: "PUT",
      body: JSON.stringify({ role }),
    });
  }

  async deactivateUser(userId: string): Promise<void> {
    return this.request(`/api/v1/admin/users/${userId}/deactivate`, {
      method: "POST",
    });
  }

  async activateUser(userId: string): Promise<void> {
    return this.request(`/api/v1/admin/users/${userId}/activate`, {
      method: "POST",
    });
  }

  async approveRegistrationRequest(requestId: string): Promise<void> {
    return this.request(
      `/api/v1/admin/registration-requests/${requestId}/approve`,
      {
        method: "POST",
      }
    );
  }

  async rejectRegistrationRequest(requestId: string): Promise<void> {
    return this.request(
      `/api/v1/admin/registration-requests/${requestId}/reject`,
      {
        method: "POST",
      }
    );
  }

  async approveUser(userId: string): Promise<void> {
    return this.request(`/api/v1/admin/users/${userId}/approve`, {
      method: "POST",
    });
  }

  async rejectUser(userId: string, reason?: string): Promise<void> {
    return this.request(`/api/v1/admin/users/${userId}/reject`, {
      method: "POST",
      body: JSON.stringify({ reason: reason || "" }),
    });
  }

  // Audit logs
  async getAuditLogs(limit = 100, offset = 0): Promise<any[]> {
    const response: any = await this.request(
      `/api/v1/admin/audit-logs?limit=${limit}&offset=${offset}`
    );
    return response.logs || [];
  }

  async getAuditLogById(id: string): Promise<{
    id: string;
    organizationId: string;
    userId: string;
    action: string;
    resourceType: string;
    resourceId: string;
    ipAddress: string;
    userAgent: string;
    metadata: Record<string, any>;
    timestamp: string;
  } | null> {
    try {
      return await this.request(`/api/v1/admin/audit-logs/${id}`);
    } catch (error) {
      console.error("Failed to fetch audit log:", error);
      return null;
    }
  }

  async getAgentVerificationHistory(agentId: string, limit = 5): Promise<{
    id: string;
    status: string;
    result?: string;
    verificationType: string;
    action?: string;
    resource?: string;
    trustScore: number;
    errorReason?: string;
    durationMs: number;
    initiatorIp?: string;
    createdAt: string;
    allowed?: boolean;
    reason?: string;
    // SDK Execution Status fields
    executed?: boolean;
    strictMode?: boolean;
    executedAt?: string;
    executionError?: string;
  }[]> {
    try {
      const response = await this.request<{ events: any[] }>(
        `/api/v1/verification-events?agent_id=${agentId}&limit=${limit}`
      );
      // Transform events to extract metadata fields
      return (response.events || []).map((event: any) => ({
        id: event.id,
        status: event.status,
        result: event.result,
        verificationType: event.verificationType,
        action: event.metadata?.capability || event.action,
        resource: event.metadata?.resource || event.resourceType,
        trustScore: event.trustScore,
        errorReason: event.errorReason || event.metadata?.reason,
        durationMs: event.durationMs,
        initiatorIp: event.initiatorIp,
        createdAt: event.createdAt,
        allowed: event.metadata?.allowed,
        reason: event.metadata?.reason,
        // SDK Execution Status fields
        executed: event.executed,
        strictMode: event.strictMode,
        executedAt: event.executedAt,
        executionError: event.executionError,
      }));
    } catch (error) {
      console.error("Failed to fetch agent verification history:", error);
      return [];
    }
  }

  // Alerts
  async getAlerts(limit = 100, offset = 0, status?: string): Promise<{
    alerts: any[];
    total: number;
    allCount: number;
    acknowledgedCount: number;
    unacknowledgedCount: number;
    criticalCount: number;
    highCount: number;
    mediumCount: number;
    lowAndInfoCount: number;
  }> {
    let url = `/api/v1/admin/alerts?limit=${limit}&offset=${offset}`;
    if (status && status !== 'all') {
      url += `&status=${status}`;
    }
    const response: any = await this.request(url);
    return {
      alerts: response.alerts || [],
      total: response.total || 0,
      allCount: response.allCount || 0,
      acknowledgedCount: response.acknowledgedCount || 0,
      unacknowledgedCount: response.unacknowledgedCount || 0,
      criticalCount: response.criticalCount || 0,
      highCount: response.highCount || 0,
      mediumCount: response.mediumCount || 0,
      lowAndInfoCount: response.lowAndInfoCount || 0,
    };
  }

  async acknowledgeAlert(alertId: string): Promise<void> {
    return this.request(`/api/v1/admin/alerts/${alertId}/acknowledge`, {
      method: "POST",
    });
  }

  async bulkAcknowledgeAlerts(userId: string): Promise<{
    message: string;
    acknowledgedCount: number;
    bulkAcknowledged: boolean;
  }> {
    return this.request(`/api/v1/admin/alerts/bulk-acknowledge`, {
      method: "POST",
      body: JSON.stringify({ userId: userId }),
    });
  }

  async getUnacknowledgedAlertCount(): Promise<number> {
    const alertsObj = await this.getAlerts(100, 0);
    return alertsObj.alerts.filter((a: any) => !a.isAcknowledged).length;
  }

  async getPendingCapabilityRequestsCount(): Promise<number> {
    try {
      const requests = await this.getCapabilityRequests({ status: "pending" });
      return requests.length;
    } catch (error) {
      console.error("Failed to fetch pending capability requests count:", error);
      return 0;
    }
  }

  async getPendingVerificationCount(): Promise<number> {
    try {
      const response = await this.getPendingVerifications({
        page: 1,
        pageSize: 1,
        status: "pending",
      });
      return response?.statusCounts?.pending ?? 0;
    } catch (error) {
      console.error("Failed to fetch pending verification count:", error);
      return 0;
    }
  }

  // Dashboard stats - Viewer-accessible analytics endpoint
  async getDashboardStats(): Promise<{
    // Agent metrics
    totalAgents: number;
    verifiedAgents: number;
    pendingAgents: number;
    verificationRate: number;
    avgTrustScore: number;

    // MCP Server metrics
    totalMcpServers: number;
    activeMcpServers: number;

    // User metrics
    totalUsers: number;
    activeUsers: number;

    // Security metrics
    activeAlerts: number;
    criticalAlerts: number;
    securityIncidents: number;

    // Verification metrics (last 24 hours)
    totalVerifications?: number;
    successfulVerifications?: number;
    failedVerifications?: number;
    avgResponseTime?: number;

    // Organization
    organizationId: string;
  }> {
    return this.request("/api/v1/analytics/dashboard");
  }

  // Records an onboarding step for the caller's organization. The server stores the
  // organization, the event, the tab for tab_selected and the time; nothing about the user.
  async recordOnboardingEvent(event: OnboardingClientEvent, tab?: OnboardingTab): Promise<void> {
    await this.request("/api/v1/onboarding/events", {
      method: "POST",
      body: JSON.stringify(tab ? { event, tab } : { event }),
    });
  }

  // Time to first agent across every organization (platform admins only).
  async getOnboardingMetrics(): Promise<OnboardingBaseline> {
    return this.request("/api/v1/platform-admin/onboarding-metrics");
  }

  // Admin Dashboard stats - Admin-only endpoint with comprehensive platform metrics
  async getAdminDashboardStats(): Promise<{
    // Agent metrics
    totalAgents: number;
    verifiedAgents: number;
    pendingAgents: number;
    verificationRate: number;
    avgTrustScore: number;

    // MCP Server metrics
    totalMcpServers: number;
    activeMcpServers: number;

    // User metrics
    totalUsers: number;
    activeUsers: number;

    // Security metrics
    activeAlerts: number;
    criticalAlerts: number;
    securityIncidents: number;

    // Organization
    organizationId: string;
  }> {
    return this.request("/api/v1/admin/dashboard/stats");
  }

  // Verification Activity - Get monthly verification activity data (Agents + MCP)
  async getVerificationActivity(months = 6): Promise<{
    period: string;
    activity: Array<{
      month: string;
      verified: number;
      pending: number;
      agentsVerified: number;
      agentsPending: number;
      mcpVerified: number;
      mcpPending: number;
      monthYear: string;
    }>;
    currentStats: {
      totalVerified: number;
      totalPending: number;
      totalAgents: number;
      totalMCP: number;
      agentsVerified: number;
      agentsPending: number;
      mcpVerified: number;
      mcpPending: number;
    };
  }> {
    return this.request(
      `/api/v1/analytics/verification-activity?months=${months}`
    );
  }

  async getUsageStatistics(days = 30): Promise<{
    period: string;
    apiCalls: number;
    activeAgents: number;
    totalAgents: number;
    dataVolume: number;
    uptime: number;
    generatedAt: string;
  }> {
    return this.request(`/api/v1/analytics/usage?days=${days}`);
  }

  async getTrustScoreTrends(days = 30): Promise<{
    period: string;
    trends: Array<{
      date: string;
      avgScore: number;
      agentCount: number;
      scoresByRange: {
        excellent: number; // 90-100
        good: number; // 75-89
        fair: number; // 50-74
        poor: number; // 0-49
      };
    }>;
    summary: {
      overallAvg: number;
      trendDirection: "up" | "down" | "stable";
      changePercentage: number;
    };
  }> {
    return this.request(`/api/v1/analytics/trends?days=${days}`);
  }

  async getAgentActivity(limit = 50): Promise<{
    activities: Array<{
      id: string;
      agentId: string;
      agentName: string;
      action: string;
      status: "success" | "failure" | "pending";
      timestamp: string;
      details?: string;
    }>;
    summary: {
      totalActivities: number;
      successCount: number;
      failureCount: number;
      successRate: number;
    };
  }> {
    return this.request(`/api/v1/analytics/agents/activity?limit=${limit}`);
  }

  async getActivitySummary(days = 30): Promise<{
    period: {
      startDate: string;
      endDate: string;
      days: number;
    };
    summary: {
      totalAgents: number;
      totalMcpServers: number;
      verificationCount: number;
      attestationCount: number;
      totalActivityEvents: number;
    };
    activityByDay: Array<{
      date: string;
      count: number;
    }>;
    recentActivity: Array<{
      id: string;
      agentId: string;
      agentName: string;
      actionType: string;
      status: string;
      createdAt: string;
      durationMs?: number;
    }>;
    generatedAt: string;
  }> {
    return this.request(`/api/v1/analytics/activity?days=${days}`);
  }

  // Webhooks. No answer but createWebhook's and rotateWebhookSecret's carries
  // the webhook's signing secret.
  async listWebhooks(): Promise<
    Array<{
      id: string;
      organizationId: string;
      name: string;
      url: string;
      events: string[];
      isActive: boolean;
      createdAt: string;
      lastTriggered?: string;
      successCount: number;
      failureCount: number;
    }>
  > {
    const response = await this.request<{ webhooks: any[] }>(
      "/api/v1/webhooks"
    );
    return response.webhooks || [];
  }

  // The answer carries the secret deliveries are signed with, this once: the
  // one given in data, or the one the server generated.
  async createWebhook(data: {
    name: string;
    url: string;
    events: string[];
    secret?: string;
  }): Promise<{
    id: string;
    organizationId: string;
    name: string;
    url: string;
    events: string[];
    isActive: boolean;
    secret: string;
    createdAt: string;
  }> {
    return this.request("/api/v1/webhooks", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async getWebhook(id: string): Promise<{
    id: string;
    organizationId: string;
    name: string;
    url: string;
    events: string[];
    isActive: boolean;
    createdAt: string;
    lastTriggered?: string;
    successCount: number;
    failureCount: number;
  }> {
    return this.request(`/api/v1/webhooks/${id}`);
  }

  async deleteWebhook(id: string): Promise<void> {
    return this.request(`/api/v1/webhooks/${id}`, { method: "DELETE" });
  }

  // Replaces the webhook's secret with a new generated one, answered this
  // once. Deliveries queued after it are signed with the new secret only.
  async rotateWebhookSecret(id: string): Promise<{
    id: string;
    secret: string;
  }> {
    return this.request(`/api/v1/webhooks/${id}/rotate-secret`, {
      method: "POST",
    });
  }

  // The server sets the name, URL and events from the body, so each update
  // sends all three.
  async updateWebhook(
    id: string,
    data: {
      name: string;
      url: string;
      events: string[];
      isActive?: boolean;
    }
  ): Promise<{
    id: string;
    organizationId: string;
    name: string;
    url: string;
    events: string[];
    isActive: boolean;
    createdAt: string;
  }> {
    return this.request(`/api/v1/webhooks/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async testWebhook(id: string): Promise<{
    success: boolean;
    responseCode: number;
    message: string;
  }> {
    return this.request(`/api/v1/webhooks/${id}/test`, { method: "POST" });
  }

  // Alert channels. No answer carries a channel's webhook URL or routing key;
  // each is masked to its last four characters.
  async listAlertChannels(): Promise<{ alertChannels: AlertChannel[]; total: number }> {
    const response = await this.request<{ alertChannels?: AlertChannel[]; total?: number }>(
      "/api/v1/alert-channels"
    );
    const alertChannels = response?.alertChannels ?? [];
    return { alertChannels, total: response?.total ?? alertChannels.length };
  }

  async getAlertChannel(id: string): Promise<AlertChannel> {
    return this.request(`/api/v1/alert-channels/${encodeURIComponent(id)}`);
  }

  async createAlertChannel(data: {
    name: string;
    kind: AlertChannelKind;
    config: AlertChannelConfig;
    minSeverity: AlertChannelSeverity;
    isActive?: boolean;
  }): Promise<AlertChannel> {
    return this.request("/api/v1/alert-channels", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  // Sends only the fields in data: leave config out to keep the stored
  // destination.
  async updateAlertChannel(id: string, data: AlertChannelRequest): Promise<AlertChannel> {
    return this.request(`/api/v1/alert-channels/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async deleteAlertChannel(id: string): Promise<void> {
    return this.request(`/api/v1/alert-channels/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  // Sends one test message through the channel. The server answers a message
  // the destination did not accept with 502 and a body naming the failure's
  // class; that body is returned here as the outcome, where request() would
  // replace it with the generic server error line. Any other refusal throws
  // as request() does.
  async testAlertChannel(id: string): Promise<AlertChannelTestResult> {
    const path = `/api/v1/alert-channels/${encodeURIComponent(id)}/test`;
    const attempt = (token: string | null) => {
      const headers: Record<string, string> = { "Content-Type": "application/json" };
      if (token) {
        headers["Authorization"] = `Bearer ${token}`;
      }
      return fetch(`${this.baseURL}${path}`, {
        method: "POST",
        headers,
        credentials: "omit", // the session travels only in the Authorization header
      });
    };

    const token = this.getToken();
    let response = await attempt(token);
    if (response.status === 401) {
      const refreshed = await this.refreshAccessToken(token);
      if (!refreshed) {
        // request() signs the session out and says so when the server refuses it.
        return this.request<AlertChannelTestResult>(path, { method: "POST" }, true);
      }
      response = await attempt(this.getToken());
      if (response.status === 401) {
        return this.request<AlertChannelTestResult>(path, { method: "POST" }, true);
      }
    }

    const body = await response.json().catch(() => null);
    if (response.ok) {
      // A success without the result (a proxy's empty page) is a malformed
      // answer: the page cannot say whether the test was delivered.
      if (typeof body?.delivered !== "boolean") {
        throw serverError(response.status);
      }
      return body as AlertChannelTestResult;
    }
    // A proxy's own 502 page has no such body, and stays a server error.
    if (
      response.status === 502 &&
      body?.delivered === false &&
      typeof body.error === "string" &&
      (body.statusCode === null || typeof body.statusCode === "number")
    ) {
      return { delivered: false, statusCode: body.statusCode, error: body.error };
    }
    if (isServerErrorStatus(response.status)) {
      throw serverError(response.status);
    }
    const message =
      (typeof body?.error === "string" && body.error) ||
      (typeof body?.message === "string" && body.message) ||
      `HTTP ${response.status}`;
    const requestError = new Error(message) as ApiRequestError;
    requestError.status = response.status;
    const retryAfter = retryAfterSeconds(response.headers.get("Retry-After"));
    if (retryAfter !== undefined) {
      requestError.retryAfterSeconds = retryAfter;
    }
    throw requestError;
  }

  // Verifications
  async listVerifications(
    limit = 100,
    offset = 0
  ): Promise<{
    verifications: Array<{
      id: string;
      agentId: string;
      agentName: string;
      action: string;
      status: "approved" | "denied" | "pending";
      durationMs: number;
      timestamp: string;
      metadata: any;
    }>;
    total: number;
  }> {
    return this.request(
      `/api/v1/verifications?limit=${limit}&offset=${offset}`
    );
  }

  async getVerificationDetails(id: string): Promise<any> {
    return this.request(`/api/v1/verifications/${id}`);
  }

  async approveVerification(id: string): Promise<any> {
    return this.request(`/api/v1/verifications/${id}/approve`, {
      method: "POST",
    });
  }

  async denyVerification(id: string): Promise<any> {
    return this.request(`/api/v1/verifications/${id}/deny`, {
      method: "POST",
    });
  }

  async getPendingVerifications(params?: {
    page?: number;
    pageSize?: number;
    status?: string;
    risk?: string;
    search?: string;
    searchField?: string;
  }): Promise<{
    verifications: Array<{
      id: string;
      agentId: string;
      agentName: string;
      capability: string;
      resource: string;
      context: Record<string, any>;
      riskLevel: string;
      trustScore: number;
      status: string;
      requestedAt: string;
      expiresAt: string;
    }>;
    pagination: {
      page: number;
      pageSize: number;
      total: number;
      totalPages: number;
    };
    statusCounts: {
      pending: number;
      approved: number;
      denied: number;
      expired: number;
    };
  }> {
    const query = new URLSearchParams();
    if (params?.page) query.set("page", String(params.page));
    if (params?.pageSize) query.set("page_size", String(params.pageSize));
    if (params?.status) query.set("status", params.status);
    if (params?.risk) query.set("risk", params.risk);
    if (params?.search) query.set("search", params.search);
    if (params?.searchField) query.set("search_field", params.searchField);
    const suffix = query.toString() ? `?${query.toString()}` : "";
    return this.request(`/api/v1/admin/verifications/pending${suffix}`);
  }

  async approvePendingVerification(
    id: string,
    reason?: string
  ): Promise<any> {
    return this.request(`/api/v1/admin/verifications/${id}/approve`, {
      method: "POST",
      body: reason ? JSON.stringify({ reason }) : undefined,
    });
  }

  async denyPendingVerification(id: string, reason: string): Promise<any> {
    return this.request(`/api/v1/admin/verifications/${id}/deny`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    });
  }

  // Security
  async getSecurityThreats(
    limit = 100,
    offset = 0
  ): Promise<{
    threats: Array<{
      id: string;
      targetId: string;
      targetName?: string;
      threatType: string;
      severity: "low" | "medium" | "high" | "critical";
      title?: string;
      description: string;
      source?: string;
      targetType?: string;
      isBlocked: boolean;
      createdAt: string;
      resolvedAt?: string;
    }>;
    total: number;
  }> {
    return this.request(
      `/api/v1/security/threats?limit=${limit}&offset=${offset}`
    );
  }

  async getSecurityAnomalies(
    limit = 100,
    offset = 0
  ): Promise<{
    anomalies: Array<{
      id: string;
      agentId: string;
      anomalyType: string;
      severity: string;
      description: string;
      detectedAt: string;
    }>;
    total: number;
  }> {
    return this.request(
      `/api/v1/security/anomalies?limit=${limit}&offset=${offset}`
    );
  }

  async getSecurityMetrics(): Promise<{
    // Primary metrics (hero section)
    securityScore: number;
    securityGrade: string;
    securityStatus: string;
    lastIncidentAt: string;

    // Stat cards
    actionsBlocked: number;
    actionsBlockedToday: number;
    agentsMonitored: number;
    agentsTrusted: number;
    trustPercentage: number;
    actionsToday: number;
    requiresAttention: number;
    averageTrustScore: number;

    // MCP Server metrics
    mcpServersTotal: number;
    mcpServersVerified: number;
    mcpTrustPercentage: number;

    // Legacy fields (backward compatibility)
    totalThreats: number;
    activeThreats: number;
    blockedThreats: number;
    totalAnomalies: number;
    highSeverityCount: number;
    openIncidents: number;

    // Chart data
    protectionTimeline: Array<{
      date: string;
      actions: number;
      blocked: number;
    }>;
    riskByCategory: Array<{
      category: string;
      blocked: number;
      riskLevel: string;
    }>;
    recentBlockedActions: Array<{
      id: string;
      agentId: string;
      agentName: string;
      attemptedCapability: string;
      details: string;
      trustImpact: number;
      createdAt: string;
    }>;

    // Legacy chart data
    threatTrend: Array<{ date: string; count: number }>;
    severityDistribution: Array<{ severity: string; count: number }>;
  }> {
    return this.request("/api/v1/security/metrics");
  }

  // MCP Servers
  async listMCPServers(
    limit = 100,
    offset = 0
  ): Promise<{
    mcpServers: Array<{
      id: string;
      name: string;
      url: string;
      status:
        | "active"
        | "inactive"
        | "pending"
        | "verified"
        | "suspended"
        | "revoked";
      isVerified?: boolean;
      lastVerifiedAt?: string;
      createdAt: string;
    }>;
    total: number;
  }> {
    return this.request(`/api/v1/mcp-servers?limit=${limit}&offset=${offset}`);
  }

  async createMCPServer(data: {
    name: string;
    url: string;
    description?: string;
  }): Promise<any> {
    return this.request("/api/v1/mcp-servers", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async getMCPServer(id: string): Promise<any> {
    return this.request(`/api/v1/mcp-servers/${id}`);
  }

  async getMCPServerConnectedAgents(id: string): Promise<{
    connectedAgents: Array<{
      id: string;
      name: string;
      displayName: string;
      status: string;
      trustScore: number;
      updatedAt: string;
    }>;
    count: number;
  }> {
    return this.request(`/api/v1/mcp-servers/${id}/agents`);
  }

  async updateMCPServer(id: string, data: any): Promise<any> {
    return this.request(`/api/v1/mcp-servers/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async deleteMCPServer(id: string): Promise<void> {
    return this.request(`/api/v1/mcp-servers/${id}`, { method: "DELETE" });
  }

  async verifyMCPServer(id: string): Promise<{ verified: boolean }> {
    return this.request(`/api/v1/mcp-servers/${id}/verify`, { method: "POST" });
  }

  async getMCPServerCapabilities(id: string): Promise<{
    capabilities: Array<{
      id: string;
      mcpServerId: string;
      name: string;
      type: "tool" | "resource" | "prompt";
      description: string;
      schema: any;
      detectedAt: string;
      lastVerifiedAt?: string;
      isActive: boolean;
      createdAt: string;
      updatedAt: string;
    }>;
    total: number;
  }> {
    return this.request(`/api/v1/mcp-servers/${id}/capabilities`);
  }

  async getMCPServerAgents(id: string): Promise<{
    agents: Array<{
      id: string;
      name: string;
      displayName: string;
      agentType: string;
      status: string;
    }>;
    total: number;
  }> {
    return this.request(`/api/v1/mcp-servers/${id}/agents`);
  }

  // MCP-Agent Connection Graph API
  async getMCPConnectionGraph(): Promise<{
    nodes: Array<{
      id: string;
      type: "mcp" | "agent";
      label: string;
      size: number;
      color: string;
      status: string;
      trustScore: number;
    }>;
    edges: Array<{
      id: string;
      source: string;
      target: string;
      weight: number;
      type: "connection" | "attestation";
    }>;
  }> {
    return this.request("/api/v1/mcp-servers/graph");
  }

  async getMCPServerConnections(id: string): Promise<{
    nodes: Array<{
      id: string;
      type: "mcp" | "agent";
      label: string;
      size: number;
      color: string;
      status: string;
      trustScore: number;
    }>;
    edges: Array<{
      id: string;
      source: string;
      target: string;
      weight: number;
      type: "connection" | "attestation";
    }>;
  }> {
    return this.request(`/api/v1/mcp-servers/${id}/connections`);
  }

  // MCP Discovery API
  async getDiscoveredMCPs(): Promise<{
    discovered: Array<{
      name: string;
      url: string;
      detectedBy: string[];
      detectedByCount: number;
      detectionMethod: string;
      firstDetectedAt: string;
      lastDetectedAt: string;
      isRegistered: boolean;
      matchingServerId?: string;
    }>;
    totalUnmapped: number;
    totalAgents: number;
    registeredServers: number;
  }> {
    return this.request("/api/v1/mcp-servers/discovered");
  }

  // ========================================
  // MCP Agent Attestation (New Approach)
  // ========================================

  /**
   * Submit cryptographically signed attestation from a verified agent
   * @param mcpServerId MCP server ID to attest
   * @param request Attestation data and Ed25519 signature
   */
  async attestMCP(
    mcpServerId: string,
    request: AttestMCPRequest
  ): Promise<AttestMCPResponse> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/attest`, {
      method: "POST",
      body: JSON.stringify(request),
    });
  }

  /**
   * Get all agent attestations for an MCP server
   * @param mcpServerId MCP server ID
   */
  async getMCPAttestations(
    mcpServerId: string
  ): Promise<GetMCPAttestationsResponse> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/attestations`);
  }

  /**
   * Get all agents connected to an MCP server (with attestation details)
   * @param mcpServerId MCP server ID
   */
  async getConnectedAgentsForMCP(
    mcpServerId: string
  ): Promise<GetConnectedAgentsResponse> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/agents`);
  }

  /**
   * Get MCP server attestations (alias for getMCPAttestations)
   * Used by consensus-progress component
   */
  async getMCPServerAttestations(mcpServerId: string): Promise<AttestationWithAgentDetails[]> {
    const response = await this.getMCPAttestations(mcpServerId);
    return response.attestations || [];
  }

  /**
   * Test connection to an MCP server
   * @param mcpServerId MCP server ID
   */
  async testMCPConnection(mcpServerId: string): Promise<{
    success: boolean;
    latencyMs: number;
    error?: string;
  }> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/test-connection`, {
      method: "POST",
    });
  }

  /**
   * Run health check on an MCP server
   * @param mcpServerId MCP server ID
   */
  async healthCheckMCP(mcpServerId: string): Promise<{
    healthy: boolean;
    success: boolean;
    details?: string;
    error?: string;
  }> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/health-check`, {
      method: "POST",
    });
  }

  /**
   * Submit manual attestation for an MCP server
   * @param mcpServerId MCP server ID
   * @param data Attestation data
   */
  async manualAttestMCP(
    mcpServerId: string,
    data: {
      connectionTested: boolean;
      connectionLatencyMs: number;
      healthCheckPassed: boolean;
      confirmedCapabilities: string[];
      notes?: string;
    }
  ): Promise<{
    success: boolean;
    attestationId: string;
    confidenceScore: number;
    message: string;
  }> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/manual-attest`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  // ========================================
  // Agent-MCP Relationship Management
  // ========================================

  /**
   * Get MCP servers an agent is connected to (with attestation details)
   * @param agentId Agent ID
   */
  async getAgentMCPServers(
    agentId: string
  ): Promise<GetAgentMCPServersResponse> {
    return this.request(`/api/v1/agents/${agentId}/mcp-servers`);
  }

  // Add MCP servers to agent's talksTo list
  async addMCPServersToAgent(
    agentId: string,
    data: {
      mcpServerIds: string[];
      detectedMethod?: string;
      confidence?: number;
      metadata?: Record<string, any>;
    }
  ): Promise<{
    message: string;
    talksTo: string[];
    addedServers: string[];
    totalCount: number;
  }> {
    return this.request(`/api/v1/agents/${agentId}/mcp-servers`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  // Remove a single MCP server from agent's talksTo list
  async removeMCPServerFromAgent(
    agentId: string,
    mcpServerId: string
  ): Promise<{
    message: string;
    talksTo: string[];
    totalCount: number;
  }> {
    return this.request(
      `/api/v1/agents/${agentId}/mcp-servers/${mcpServerId}`,
      {
        method: "DELETE",
      }
    );
  }

  // ========================================
  // Single Agent Activity (Audit Trail)
  // ========================================

  /**
   * Get activity for a specific agent (actions the agent has performed)
   * @param agentId Agent ID
   * @param limit Max number of activities to return
   * @param offset Pagination offset
   */
  async getSingleAgentActivity(
    agentId: string,
    limit = 50,
    offset = 0
  ): Promise<{
    activities: Array<{
      id: string;
      action: string;
      resourceType: string;
      resourceId: string;
      timestamp: string;
      details: string;
      metadata: Record<string, any>;
    }>;
    total: number;
  }> {
    return this.request(
      `/api/v1/agents/${agentId}/activity?limit=${limit}&offset=${offset}`
    );
  }

  // Verification Events (Real-time Monitoring)
  async getRecentVerificationEvents(minutes = 15): Promise<{
    events: Array<{
      id: string;
      agentId: string;
      agentName: string;
      protocol: string;
      verificationType: string;
      status: string;
      confidence: number;
      trustScore: number;
      durationMs: number;
      initiatorType: string;
      startedAt: string;
      completedAt: string | null;
      createdAt: string;
    }>;
  }> {
    return this.request(
      `/api/v1/verification-events/recent?minutes=${minutes}`
    );
  }

  async getVerificationStatistics(
    period: "24h" | "7d" | "30d" = "24h"
  ): Promise<{
    totalVerifications: number;
    successCount: number;
    failedCount: number;
    pendingCount: number;
    timeoutCount: number;
    successRate: number;
    avgDurationMs: number;
    avgConfidence: number;
    avgTrustScore: number;
    verificationsPerMinute: number;
    uniqueAgentsVerified: number;
    protocolDistribution: { [key: string]: number };
    typeDistribution: { [key: string]: number };
    initiatorDistribution: { [key: string]: number };
  }> {
    return this.request(
      `/api/v1/verification-events/statistics?period=${period}`
    );
  }

  // OAuth / SSO Registration
  async listPendingRegistrations(
    limit = 50,
    offset = 0
  ): Promise<{
    requests: Array<{
      id: string;
      email: string;
      firstName: string;
      lastName: string;
      oauthProvider: "google" | "microsoft" | "okta";
      oauthUserId: string;
      status: "pending" | "approved" | "rejected";
      requestedAt: string;
      reviewedAt?: string;
      reviewedBy?: string;
      rejectionReason?: string;
      profilePictureUrl?: string;
      oauthEmailVerified: boolean;
    }>;
    total: number;
    limit: number;
    offset: number;
  }> {
    return this.request(
      `/api/v1/admin/registration-requests?limit=${limit}&offset=${offset}`
    );
  }

  async approveRegistration(id: string): Promise<{
    message: string;
    user: {
      id: string;
      email: string;
      role: string;
      status: string;
    };
  }> {
    return this.request(`/api/v1/admin/registration-requests/${id}/approve`, {
      method: "POST",
    });
  }

  async rejectRegistration(
    id: string,
    reason: string
  ): Promise<{
    message: string;
  }> {
    return this.request(`/api/v1/admin/registration-requests/${id}/reject`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    });
  }

  // Tags
  async listTags(category?: TagCategory): Promise<Tag[]> {
    const url = category ? `/api/v1/tags?category=${category}` : "/api/v1/tags";
    return this.request(url);
  }

  async createTag(data: CreateTagInput): Promise<Tag> {
    return this.request("/api/v1/tags", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateTag(id: string, data: Partial<CreateTagInput>): Promise<Tag> {
    return this.request(`/api/v1/tags/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async deleteTag(id: string): Promise<void> {
    return this.request(`/api/v1/tags/${id}`, { method: "DELETE" });
  }

  // Agent Tags
  async getAgentTags(agentId: string): Promise<Tag[]> {
    return this.request(`/api/v1/agents/${agentId}/tags`);
  }

  async addTagsToAgent(agentId: string, tagIds: string[]): Promise<void> {
    return this.request(`/api/v1/agents/${agentId}/tags`, {
      method: "POST",
      body: JSON.stringify({ tagIds: tagIds }),
    });
  }

  async removeTagFromAgent(agentId: string, tagId: string): Promise<void> {
    return this.request(`/api/v1/agents/${agentId}/tags/${tagId}`, {
      method: "DELETE",
    });
  }

  async suggestTagsForAgent(agentId: string): Promise<Tag[]> {
    return this.request(`/api/v1/agents/${agentId}/tags/suggestions`);
  }

  // Agent Capabilities
  async getAgentCapabilities(
    agentId: string,
    activeOnly: boolean = true
  ): Promise<AgentCapability[]> {
    return this.request(
      `/api/v1/agents/${agentId}/capabilities?activeOnly=${activeOnly}`
    );
  }

  // Capability Definitions (registry)
  async getCapabilityDefinitions(): Promise<ListCapabilitiesResponse> {
    return this.request("/api/v1/capabilities");
  }

  async getLatestCapabilityReport(agentId: string): Promise<any> {
    return this.request(
      `/api/v1/detection/agents/${agentId}/capabilities/latest`
    );
  }

  async getAgentViolations(
    agentId: string,
    limit: number = 10,
    offset: number = 0
  ): Promise<{ violations: any[]; total: number }> {
    return this.request(
      `/api/v1/agents/${agentId}/violations?limit=${limit}&offset=${offset}`
    );
  }

  async getSecurityViolations(
    limit: number = 50,
    offset: number = 0
  ): Promise<{
    violations: SecurityViolation[];
    total: number;
    limit: number;
    offset: number;
  }> {
    // The backend serializes violations with snake_case tags; consumers read camelCase.
    const raw = await this.request<{ violations?: Array<Record<string, unknown>>; total?: number; limit?: number; offset?: number }>(
      `/api/v1/security/violations?limit=${limit}&offset=${offset}`
    );
    return {
      violations: (raw?.violations ?? []).map(normalizeViolation),
      total: raw?.total ?? 0,
      limit: raw?.limit ?? limit,
      offset: raw?.offset ?? offset,
    };
  }

  async getAgentKeyVault(agentId: string): Promise<any> {
    return this.request(`/api/v1/agents/${agentId}/key-vault`);
  }

  // Turn-off only: no shipped SDK signs the hybrid form the server verifies,
  // so turning hybrid mode on from the dashboard would lock the agent out.
  async turnOffAgentHybridMode(
    agentId: string
  ): Promise<{ agentId: string; hybridModeEnabled: boolean; message: string }> {
    return this.request(`/api/v1/agents/${agentId}/hybrid-mode`, {
      method: "POST",
      body: JSON.stringify({ enable: false }),
    });
  }

  // MCP Server Tags
  async getMCPServerTags(mcpServerId: string): Promise<Tag[]> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/tags`);
  }

  async addTagsToMCPServer(
    mcpServerId: string,
    tagIds: string[]
  ): Promise<void> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/tags`, {
      method: "POST",
      body: JSON.stringify({ tagIds: tagIds }),
    });
  }

  async removeTagFromMCPServer(
    mcpServerId: string,
    tagId: string
  ): Promise<void> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/tags/${tagId}`, {
      method: "DELETE",
    });
  }

  async suggestTagsForMCPServer(mcpServerId: string): Promise<Tag[]> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/tags/suggestions`);
  }

  // SDK Tokens
  async listSDKTokens(includeRevoked = false): Promise<{ tokens: SDKToken[] }> {
    return this.request(
      `/api/v1/users/me/sdk-tokens?include_revoked=${includeRevoked}`
    );
  }

  async getActiveSDKTokenCount(): Promise<{ count: number }> {
    return this.request("/api/v1/users/me/sdk-tokens/count");
  }

  async revokeSDKToken(tokenId: string, reason: string): Promise<void> {
    return this.request(`/api/v1/users/me/sdk-tokens/${tokenId}/revoke`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    });
  }

  async revokeAllSDKTokens(reason: string): Promise<void> {
    return this.request("/api/v1/users/me/sdk-tokens/revoke-all", {
      method: "POST",
      body: JSON.stringify({ reason }),
    });
  }

  // SDK Download with automatic token refresh on 401
  // Returns both blob and filename (extracted from Content-Disposition header)
  async downloadSDK(
    sdkType: "python" | "java" | "go" | "javascript" = "python"
  ): Promise<{ blob: Blob; filename: string }> {
    const attemptDownload = async (token: string | null): Promise<Response> => {
      return fetch(`${this.baseURL}/api/v1/sdk/download?sdk=${sdkType}`, {
        method: "GET",
        headers: {
          Authorization: `Bearer ${token}`,
        },
        credentials: "omit", // the session travels only in the Authorization header
      });
    };

    // First attempt with current token
    const token = this.getToken();
    let response = await attemptDownload(token);

    // If 401 Unauthorized, try to refresh token and retry
    if (response.status === 401) {
      const refreshed = await this.refreshAccessToken(token);

      if (!refreshed) {
        // Refresh failed - token is expired and can't be refreshed
        throw new Error(
          "Your session has expired. Please sign in again to download the SDK."
        );
      }

      // Retry with new token
      response = await attemptDownload(this.getToken());
    }

    if (!response.ok) {
      if (isServerErrorStatus(response.status)) {
        throw serverError(response.status);
      }
      const error = await response
        .json()
        .catch(() => ({ error: "Failed to download SDK" }));
      throw new Error(error.error || "Failed to download SDK");
    }

    // Extract filename from Content-Disposition header
    const contentDisposition = response.headers.get("Content-Disposition");
    let filename = `aim-sdk-${sdkType}.zip`; // fallback
    if (contentDisposition) {
      const match = contentDisposition.match(/filename=([^;]+)/);
      if (match) {
        filename = match[1].replace(/"/g, "").trim();
      }
    }

    return { blob: await response.blob(), filename };
  }

  // ========================================
  // MCP Detection (Phase 4: SDK + Direct API)
  // ========================================

  // Report MCP detections from SDK or Direct API
  async reportDetection(
    agentId: string,
    data: DetectionReportRequest
  ): Promise<DetectionReportResponse> {
    return this.request(`/api/v1/agents/${agentId}/detection/report`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  // Get current detection status for an agent
  async getDetectionStatus(agentId: string): Promise<DetectionStatusResponse> {
    return this.request(`/api/v1/detection/agents/${agentId}/status`);
  }

  // ========================================
  // Capability Requests (Admin + User)
  // ========================================

  // List capability requests (admin only)
  async getCapabilityRequests(params?: {
    status?: "pending" | "approved" | "rejected";
    agentId?: string;
    limit?: number;
    offset?: number;
  }): Promise<any[]> {
    const queryParams = new URLSearchParams();
    if (params?.status) queryParams.append("status", params.status);
    if (params?.agentId) queryParams.append("agentId", params.agentId);
    if (params?.limit) queryParams.append("limit", params.limit.toString());
    if (params?.offset) queryParams.append("offset", params.offset.toString());

    const query = queryParams.toString() ? `?${queryParams.toString()}` : "";
    return this.request(`/api/v1/admin/capability-requests${query}`);
  }

  // Get a single capability request by ID (admin only)
  async getCapabilityRequest(id: string): Promise<any> {
    return this.request(`/api/v1/admin/capability-requests/${id}`);
  }

  // Approve a capability request (admin only)
  async approveCapabilityRequest(id: string): Promise<{ message: string }> {
    return this.request(`/api/v1/admin/capability-requests/${id}/approve`, {
      method: "POST",
    });
  }

  // Reject a capability request (admin only)
  async rejectCapabilityRequest(id: string): Promise<{ message: string }> {
    return this.request(`/api/v1/admin/capability-requests/${id}/reject`, {
      method: "POST",
    });
  }

  // ========================================
  // Security Policies (Admin Only)
  // ========================================

  // List all security policies for the organization
  async getSecurityPolicies(): Promise<any[]> {
    return this.request("/api/v1/admin/security-policies");
  }

  // Get a specific security policy by ID
  async getSecurityPolicy(policyId: string): Promise<any> {
    return this.request(`/api/v1/admin/security-policies/${policyId}`);
  }

  // Create a new security policy
  async createSecurityPolicy(data: {
    name: string;
    description?: string;
    policyType: string;
    enforcementAction: "alert_only" | "block_and_alert" | "allow";
    severityThreshold: string;
    rules?: Record<string, any>;
    appliesTo: string;
    isEnabled: boolean;
    priority: number;
  }): Promise<any> {
    return this.request("/api/v1/admin/security-policies", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  // Update an existing security policy
  async updateSecurityPolicy(
    policyId: string,
    data: {
      name: string;
      description?: string;
      policyType: string;
      enforcementAction: "alert_only" | "block_and_alert" | "allow";
      severityThreshold: string;
      rules?: Record<string, any>;
      appliesTo: string;
      isEnabled: boolean;
      priority: number;
    }
  ): Promise<any> {
    return this.request(`/api/v1/admin/security-policies/${policyId}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  // Delete a security policy
  async deleteSecurityPolicy(policyId: string): Promise<void> {
    return this.request(`/api/v1/admin/security-policies/${policyId}`, {
      method: "DELETE",
    });
  }

  // Toggle policy enabled/disabled status
  async toggleSecurityPolicy(
    policyId: string,
    isEnabled: boolean
  ): Promise<any> {
    return this.request(`/api/v1/admin/security-policies/${policyId}/toggle`, {
      method: "PATCH",
      body: JSON.stringify({ isEnabled }),
    });
  }

  // ========================================
  // Compliance (Admin Only)
  // ========================================

  // Get compliance status overview
  async getComplianceStatus(): Promise<{
    complianceLevel: string;
    totalAgents: number;
    verifiedAgents: number;
    verificationRate: number; // Already in percentage (0-100)
    averageTrustScore: number; // Already in percentage (0-100)
    recentAuditCount: number;
  }> {
    return this.request("/api/v1/compliance/status");
  }

  // Get compliance metrics
  async getComplianceMetrics(): Promise<{
    startDate: string;
    endDate: string;
    interval: string;
    metrics: {
      period: {
        start: string;
        end: string;
        interval: string;
      };
      agentVerificationTrend: Array<{
        date: string;
        verified: number;
      }>;
      trustScoreTrend: Array<{
        date: string;
        avgScore: number; // 0-1 scale
      }>;
    };
  }> {
    return this.request("/api/v1/compliance/metrics");
  }

  // Get access review (users and their permissions)
  async getAccessReview(): Promise<{
    users: Array<{
      id: string;
      email: string;
      name: string;
      role: string;
      lastLogin: string;
      createdAt: string;
      status: string;
    }>;
    total: number;
    // The UTC date (YYYY-MM-DD) of the newest reviewer's decision in a
    // certification campaign of the organization; null when it has none. The
    // decisions are about agents' capabilities, not the users listed above.
    lastReviewDate: string | null;
    // Always null: no review interval is configured, so no record gives it.
    nextReviewDate: string | null;
  }> {
    return this.request("/api/v1/compliance/access-review");
  }

  // Run compliance check
  async runComplianceCheck(checkType: string = "all"): Promise<{
    checkType: string;
    passed: number;
    failed: number;
    total: number;
    complianceRate: number;
    checks: Array<{
      name: string;
      passed: boolean;
      details?: string;
      count?: number;
      actionUrl?: string;
      affectedItems?: Array<{
        id: string;
        name: string;
        score?: number;
        issue: string;
        severity?: string;
      }>;
    }>;
  }> {
    return this.request("/api/v1/compliance/check", {
      method: "POST",
      body: JSON.stringify({ checkType: checkType }),
    });
  }

  // Export audit logs as CSV
  async exportAuditLogs(): Promise<Blob> {
    const token = this.getToken();
    const headers: Record<string, string> = {};
    if (token) {
      headers["Authorization"] = `Bearer ${token}`;
    }

    const response = await fetch(`${this.baseURL}/api/v1/admin/audit-logs/export?format=csv`, {
      method: "GET",
      headers,
      credentials: "omit", // the session travels only in the Authorization header
    });

    if (!response.ok) {
      if (isServerErrorStatus(response.status)) {
        throw serverError(response.status);
      }
      throw new Error(`Export failed: ${response.status}`);
    }

    return response.blob();
  }

  // Get data retention information
  async getDataRetention(): Promise<{
    policies: Array<{
      id: string;
      dataType: string;
      retentionPeriodDays: number;
      description: string;
      autoDelete: boolean;
      createdAt: string;
    }>;
    storageMetrics: {
      totalRecords: number;
      oldestRecordDate: string;
      deletionCandidates: number;
    };
  }> {
    return this.request("/api/v1/compliance/data-retention");
  }

  // Get compliance violations
  async getComplianceViolations(
    framework?: string,
    severity?: string
  ): Promise<{
    violations: Array<{
      id: string;
      framework: string;
      violationType: string;
      severity: string;
      description: string;
      affectedResource: string;
      detectedAt: string;
      remediated: boolean;
      remediationNotes?: string;
      remediatedBy?: string;
      remediatedAt?: string;
    }>;
    total: number;
    filters: {
      framework: string;
      severity: string;
    };
  }> {
    const params = new URLSearchParams();
    if (framework) params.append("framework", framework);
    if (severity) params.append("severity", severity);

    const queryString = params.toString();
    const url = queryString
      ? `/api/v1/compliance/violations?${queryString}`
      : "/api/v1/compliance/violations";

    return this.request(url);
  }

  // Remediate a compliance violation
  async remediateViolation(
    violationId: string,
    remediationNotes: string,
    remediationDate?: string
  ): Promise<{
    message: string;
    violationId: string;
    remediatedAt: string;
  }> {
    return this.request(`/api/v1/compliance/remediate/${violationId}`, {
      method: "POST",
      body: JSON.stringify({
        remediationNotes: remediationNotes,
        remediationDate: remediationDate,
      }),
    });
  }

  // Get compliance score trending
  async getComplianceTrending(
    framework: string = "soc2",
    startDate?: string,
    endDate?: string
  ): Promise<{
    framework: string;
    startDate: string;
    endDate: string;
    snapshots: Array<{
      id: string;
      score: number;
      passedChecks: number;
      failedChecks: number;
      totalChecks: number;
      snapshotDate: string;
    }>;
    trend: string; // "improving", "stable", "declining"
    averageScore: number;
    changePercent: number;
  }> {
    const params = new URLSearchParams();
    params.append("framework", framework);
    if (startDate) params.append("start_date", startDate);
    if (endDate) params.append("end_date", endDate);
    return this.request(`/api/v1/compliance/trending?${params.toString()}`);
  }

  // Record compliance snapshot
  async recordComplianceSnapshot(framework: string = "soc2"): Promise<{
    id: string;
    organizationId: string;
    framework: string;
    score: number;
    passedChecks: number;
    failedChecks: number;
    totalChecks: number;
    checkResults: Record<string, boolean>;
    snapshotDate: string;
    createdAt: string;
  }> {
    return this.request("/api/v1/compliance/snapshot", {
      method: "POST",
      body: JSON.stringify({ framework }),
    });
  }

  // List compliance evidence
  async listComplianceEvidence(
    framework?: string,
    limit: number = 50,
    offset: number = 0
  ): Promise<{
    evidence: Array<{
      id: string;
      organizationId: string;
      framework: string;
      checkName: string;
      evidenceType: string;
      title: string;
      description: string;
      data: Record<string, unknown>;
      fileUrl?: string;
      collectedAt: string;
      collectedBy: string;
      isAutomatic: boolean;
      validUntil?: string;
      createdAt: string;
    }>;
    count: number;
  }> {
    const params = new URLSearchParams();
    if (framework) params.append("framework", framework);
    params.append("limit", limit.toString());
    params.append("offset", offset.toString());
    return this.request(`/api/v1/compliance/evidence?${params.toString()}`);
  }

  // Collect compliance evidence for a check
  async collectComplianceEvidence(
    framework: string,
    checkName: string
  ): Promise<{
    id: string;
    organizationId: string;
    framework: string;
    checkName: string;
    evidenceType: string;
    title: string;
    description: string;
    data: Record<string, unknown>;
    collectedAt: string;
    collectedBy: string;
    isAutomatic: boolean;
    createdAt: string;
  }> {
    return this.request("/api/v1/compliance/evidence/collect", {
      method: "POST",
      body: JSON.stringify({ framework, checkName }),
    });
  }

  // Get evidence for a specific check
  async getEvidenceForCheck(checkName: string): Promise<{
    checkName: string;
    evidence: Array<{
      id: string;
      framework: string;
      evidenceType: string;
      title: string;
      description: string;
      data: Record<string, unknown>;
      collectedAt: string;
      isAutomatic: boolean;
    }>;
    count: number;
  }> {
    return this.request(`/api/v1/compliance/evidence/check/${encodeURIComponent(checkName)}`);
  }

  // Export compliance report
  async exportComplianceReport(
    format: "csv" | "json" = "json",
    framework: string = "soc2",
    startDate?: string,
    endDate?: string
  ): Promise<Blob | object> {
    const token = this.getToken();
    const headers: Record<string, string> = {};
    if (token) {
      headers["Authorization"] = `Bearer ${token}`;
    }

    const params = new URLSearchParams();
    params.append("format", format);
    params.append("framework", framework);
    if (startDate) params.append("start_date", startDate);
    if (endDate) params.append("end_date", endDate);

    const response = await fetch(`${this.baseURL}/api/v1/compliance/export?${params.toString()}`, {
      method: "GET",
      headers,
      credentials: "omit", // the session travels only in the Authorization header
    });

    if (!response.ok) {
      if (isServerErrorStatus(response.status)) {
        throw serverError(response.status);
      }
      throw new Error(`Export failed: ${response.status}`);
    }

    if (format === "csv") {
      return response.blob();
    }
    return response.json();
  }

  // Resolve alert
  async resolveAlert(
    id: string,
    resolutionNotes: string
  ): Promise<{
    success: boolean;
    message: string;
  }> {
    return this.request(`/api/v1/admin/alerts/${id}/resolve`, {
      method: "POST",
      body: JSON.stringify({ resolutionNotes }),
    });
  }

  // Get agent audit logs
  async getAgentAuditLogs(
    agentId: string,
    limit: number = 50
  ): Promise<{
    logs: Array<{
      id: string;
      action: string;
      performedBy: string;
      performedByEmail: string;
      timestamp: string;
      details: string;
      ipAddress?: string;
    }>;
    total: number;
  }> {
    return this.request(`/api/v1/agents/${agentId}/audit-logs?limit=${limit}`);
  }

  // MCP Server Audit Logs API
  async getMCPServerAuditLogs(
    mcpServerId: string,
    limit: number = 50,
    offset: number = 0
  ): Promise<{
    logs: Array<{
      id: string;
      action: string;
      performedBy: string;
      performedByEmail: string;
      timestamp: string;
      details: string;
      ipAddress?: string;
      entityType?: string;
      entityId?: string;
    }>;
    total: number;
    limit: number;
    offset: number;
  }> {
    return this.request(`/api/v1/mcp-servers/${mcpServerId}/audit-logs?limit=${limit}&offset=${offset}`);
  }

  // ========================================
  // Attestation Revocation
  // ========================================

  /**
   * Revoke a single attestation
   * @param attestationId The attestation ID to revoke
   * @param reason Reason for revocation (compromised, outdated, false_positive, other)
   */
  async revokeAttestation(
    attestationId: string,
    reason: string
  ): Promise<{
    success: boolean;
    message: string;
    revokedAt: string;
  }> {
    return this.request(`/api/v1/attestations/${attestationId}/revoke`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    });
  }

  /**
   * Revoke all attestations from a specific agent
   * @param agentId The agent ID whose attestations should be revoked
   * @param reason Reason for revocation
   */
  async revokeAllAgentAttestations(
    agentId: string,
    reason: string
  ): Promise<{
    success: boolean;
    message: string;
    revokedCount: number;
  }> {
    return this.request(`/api/v1/agents/${agentId}/attestations/revoke-all`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    });
  }

  // Enforcement Settings
  async getEnforcementSettings(): Promise<{
    enforcementMode: "strict" | "monitoring";
    description: string;
    explanation: string;
    impact: string;
  }> {
    return this.request("/api/v1/admin/enforcement-settings");
  }

  async updateEnforcementSettings(mode: "strict" | "monitoring"): Promise<{
    enforcementMode: "strict" | "monitoring";
    description: string;
    explanation: string;
    impact: string;
  }> {
    return this.request("/api/v1/admin/enforcement-settings", {
      method: "PUT",
      body: JSON.stringify({ enforcementMode: mode }),
    });
  }

  // ===== Supply Chain Analytics =====

  async getSupplyChainAnalytics(days: number = 7): Promise<{
    stats: {
      totalConnections: number;
      activeConnections: number;
      totalAttestations: number;
      attestationsLast24h: number;
      uniqueAgents: number;
      uniqueMCPServers: number;
    };
    attestationTrend: Array<{
      date: string;
      attestationCount: number;
      newConnections: number;
    }>;
    connections: Array<{
      id: string;
      agentId: string;
      agentName: string;
      mcpServerId: string;
      mcpServerName: string;
      connectionType: string;
      attestationCount: number;
      firstConnectedAt: string;
      lastAttestedAt: string | null;
      isActive: boolean;
    }>;
  }> {
    return this.request(`/api/v1/supply-chain/analytics?days=${days}`);
  }

  async getCapabilityDriftAlerts(days: number = 7): Promise<{
    stats: {
      totalAlerts: number;
      addedCapabilities: number;
      removedCapabilities: number;
      highSeverity: number;
      mediumSeverity: number;
      lowSeverity: number;
      unacknowledgedCount: number;
    };
    alerts: Array<{
      id: string;
      mcpServerId: string;
      mcpServerName: string;
      driftType: "added" | "removed" | "modified";
      severity: "low" | "medium" | "high";
      capabilityName: string;
      capabilityType: string;
      description: string;
      detectedAt: string;
      previousVerifiedAt?: string;
      isAcknowledged: boolean;
    }>;
  }> {
    return this.request(`/api/v1/supply-chain/drift-alerts?days=${days}`);
  }

  // ==================== A2A Protocol ====================

  /**
   * A2A Agent Card interfaces
   */
  async listA2AAgentCards(): Promise<{
    cards: A2AAgentCard[];
    total: number;
  }> {
    // Use the dedicated cards list endpoint, then enrich with parsed card_data
    const raw = await this.request<{ cards: any[]; limit: number; offset: number }>(`/api/v1/a2a/cards`);
    const cards: A2AAgentCard[] = (raw.cards || []).map((c: any) => {
      const cardData = c.cardData || {};
      return {
        id: c.id,
        agentId: c.agentId,
        name: cardData.name || `Agent ${c.agentId?.slice(0, 8)}`,
        description: cardData.description,
        url: cardData.url || c.cardUrl || "",
        version: cardData.version || c.protocolVersion,
        provider: cardData.provider,
        capabilities: cardData.capabilities,
        skills: cardData.skills || [],
        authentication: cardData.authentication,
        defaultInputModes: cardData.defaultInputModes,
        defaultOutputModes: cardData.defaultOutputModes,
        aimAttestation: c.attestationSignature || undefined,
        aimAttestationExpiresAt: c.attestationExpiresAt || undefined,
        verified: c.isValid === true,
        createdAt: c.createdAt,
        updatedAt: c.updatedAt,
      };
    });
    return { cards, total: cards.length };
  }

  async getA2AAgentCard(agentId: string): Promise<A2AAgentCard> {
    return this.request(`/api/v1/a2a/agents/${agentId}/card`);
  }

  async registerA2AAgentCard(agentId: string, cardUrl: string, cardData?: Record<string, any>): Promise<A2AAgentCard> {
    return this.request(`/api/v1/a2a/agents/${agentId}/card`, {
      method: "POST",
      body: JSON.stringify({ cardUrl, cardData }),
    });
  }

  async refreshA2AAttestation(agentId: string): Promise<A2AAgentCard> {
    return this.request(`/api/v1/a2a/agents/${agentId}/card/refresh`, {
      method: "POST",
    });
  }

  async deleteA2AAgentCard(agentId: string): Promise<void> {
    return this.request(`/api/v1/a2a/agents/${agentId}/card`, {
      method: "DELETE",
    });
  }

  /**
   * A2A Trust Score interfaces
   */
  async getA2ATrustScore(agentId: string): Promise<{
    agentId: string;
    a2aTrustScore: number;
    totalTasksAsClient: number;
    totalTasksAsRemote: number;
    tasksCompleted: number;
    tasksFailed: number;
    avgResponseTimeMs?: number;
    uniquePeersCount: number;
    computedAt?: string;
  }> {
    return this.request(`/api/v1/a2a/agents/${agentId}/trust-score`);
  }

  async computeA2ATrustScore(agentId: string): Promise<{
    agentId: string;
    a2aTrustScore: number;
    message: string;
  }> {
    return this.request(`/api/v1/a2a/agents/${agentId}/trust-score/compute`, {
      method: "POST",
    });
  }

  async getA2APeerTrust(agentId: string, peerAgentId: string): Promise<A2APeerTrust> {
    return this.request(`/api/v1/a2a/agents/${agentId}/peers/${peerAgentId}/trust`);
  }

  /**
   * A2A Skills interfaces
   */
  async getA2AAgentSkills(agentId: string): Promise<{
    skills: A2ASkill[];
    total: number;
  }> {
    return this.request(`/api/v1/a2a/agents/${agentId}/skills`);
  }

  async searchA2ASkills(query: string, tags?: string[]): Promise<{
    skills: Array<A2ASkill & { agentId: string; agentName: string }>;
    total: number;
  }> {
    let url = `/api/v1/a2a/skills/search?q=${encodeURIComponent(query)}`;
    if (tags && tags.length > 0) {
      url += `&tags=${encodeURIComponent(tags.join(","))}`;
    }
    return this.request(url);
  }

  /**
   * A2A Task interfaces
   */
  async listA2ATasks(params?: {
    agentId?: string;
    state?: string;
    limit?: number;
    offset?: number;
  }): Promise<{
    tasks: A2ATask[];
    total: number;
  }> {
    const searchParams = new URLSearchParams();
    if (params?.agentId) searchParams.set("agentId", params.agentId);
    if (params?.state) searchParams.set("state", params.state);
    if (params?.limit) searchParams.set("limit", params.limit.toString());
    if (params?.offset) searchParams.set("offset", params.offset.toString());
    const query = searchParams.toString() ? `?${searchParams.toString()}` : "";
    return this.request(`/api/v1/a2a/tasks${query}`);
  }

  async logA2ATask(task: {
    externalTaskId: string;
    contextId?: string;
    clientAgentId: string;
    remoteAgentId: string;
    skillId?: string;
    state?: string;
  }): Promise<A2ATask> {
    return this.request(`/api/v1/a2a/tasks`, {
      method: "POST",
      body: JSON.stringify(task),
    });
  }

  async updateA2ATaskState(
    taskId: string,
    state: string,
    errorCode?: string,
    errorMessage?: string
  ): Promise<A2ATask> {
    return this.request(`/api/v1/a2a/tasks/${taskId}/state`, {
      method: "PUT",
      body: JSON.stringify({ state, errorCode, errorMessage }),
    });
  }

  /**
   * A2A Consent Management interfaces
   */
  async listA2AConsents(userId?: string): Promise<{
    consents: A2AConsent[];
    total: number;
  }> {
    if (userId) {
      const data = await this.request<{ consents: any[]; count: number }>(`/api/v1/a2a/consent/user/${userId}`);
      return { consents: this.mapConsents(data.consents || []), total: data.count || 0 };
    }
    const data = await this.request<{ consents: any[]; total: number }>(`/api/v1/a2a/consents`);
    return { consents: this.mapConsents(data.consents || []), total: data.total || 0 };
  }

  async listA2ATrustScores(limit = 100): Promise<{
    scores: Array<{
      agentId: string;
      a2aTrustScore: number;
      totalTasksAsClient: number;
      totalTasksAsRemote: number;
      tasksCompleted: number;
      tasksFailed: number;
      uniquePeersCount: number;
      computedAt?: string;
    }>;
    total: number;
  }> {
    return this.request(`/api/v1/a2a/trust-scores?limit=${limit}`);
  }

  private mapConsents(raw: any[]): A2AConsent[] {
    return raw.map((c: any) => ({
      id: c.id,
      userId: c.userId || "",
      sourceAgentId: c.grantorAgentId || c.sourceAgentId || "",
      targetAgentId: c.recipientAgentId || c.targetAgentId || "",
      purpose: c.purpose || "",
      dataTypes: c.dataTypes || c.scope || [],
      status: c.revoked ? "revoked" : (c.expiresAt && new Date(c.expiresAt) < new Date() ? "expired" : "granted"),
      grantedAt: c.grantedAt,
      expiresAt: c.expiresAt,
      revokedAt: c.revokedAt,
      revocationReason: c.revokedReason,
      createdAt: c.createdAt,
      updatedAt: c.updatedAt,
    }));
  }

  async recordA2AConsent(
    userId: string,
    grantorAgentId: string,
    recipientAgentId: string,
    purpose: string,
    dataTypes: string[],
    scope: string[],
    consentMethod: string,
    expiresAt?: string
  ): Promise<A2AConsent> {
    return this.request(`/api/v1/a2a/consent`, {
      method: "POST",
      body: JSON.stringify({
        userId,
        grantorAgentId,
        recipientAgentId,
        purpose,
        dataTypes,
        scope,
        consentMethod,
        expiresAt
      }),
    });
  }

  async revokeA2AConsent(consentId: string, reason: string): Promise<A2AConsent> {
    return this.request(`/api/v1/a2a/consent/${consentId}/revoke`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    });
  }

  async checkA2AConsent(
    userId: string,
    grantorAgentId: string,
    recipientAgentId: string,
    purpose: string,
    dataType: string
  ): Promise<{
    hasConsent: boolean;
    consent?: A2AConsent;
  }> {
    return this.request(
      `/api/v1/a2a/consent/check?userId=${encodeURIComponent(userId)}&grantorAgentId=${grantorAgentId}&recipientAgentId=${recipientAgentId}&purpose=${encodeURIComponent(purpose)}&dataType=${encodeURIComponent(dataType)}`
    );
  }

  /**
   * A2A Dashboard and Analytics
   */
  async getA2ADashboard(): Promise<{
    stats: {
      totalAgentCards: number;
      verifiedCards: number;
      totalTrustRelationships: number;
      avgTrustScore: number;
      activeConsents: number;
      tasksLast24h: number;
      totalTasks: number;
      completedTasks: number;
      failedTasks: number;
      totalSkills: number;
    };
    recentActivity: Array<{
      type: "card_registered" | "trust_updated" | "consent_granted" | "task_completed";
      agentId: string;
      agentName: string;
      timestamp: string;
      details: string;
    }>;
    tasksByState: Array<{
      state: string;
      count: number;
    }>;
    trustDistribution: Array<{
      range: string;
      count: number;
    }>;
  }> {
    // Build dashboard from available data
    try {
      const [agents] = await Promise.all([
        this.listAgents(),
      ]);

      // Count cards by checking each agent
      let totalCards = 0;
      let verifiedCards = 0;
      let totalSkills = 0;

      for (const agent of agents.agents || []) {
        try {
          const card = await this.getA2AAgentCard(agent.id);
          if (card) {
            totalCards++;
            if (card.verified) verifiedCards++;
            if (card.skills) totalSkills += card.skills.length;
          }
        } catch {
          // Skip agents without cards
        }
      }

      return {
        stats: {
          totalAgentCards: totalCards,
          verifiedCards,
          totalTrustRelationships: 0,
          avgTrustScore: 0,
          activeConsents: 0,
          tasksLast24h: 0,
          totalTasks: 0,
          completedTasks: 0,
          failedTasks: 0,
          totalSkills,
        },
        recentActivity: [],
        tasksByState: [],
        trustDistribution: [],
      };
    } catch {
      return {
        stats: {
          totalAgentCards: 0,
          verifiedCards: 0,
          totalTrustRelationships: 0,
          avgTrustScore: 0,
          activeConsents: 0,
          tasksLast24h: 0,
          totalTasks: 0,
          completedTasks: 0,
          failedTasks: 0,
          totalSkills: 0,
        },
        recentActivity: [],
        tasksByState: [],
        trustDistribution: [],
      };
    }
  }
  // ---------------------------------------------------------------------------
  // CLI device login (RFC 8628): the consent page reads the pending request and
  // approves it with the signed-in user's bearer. Both go through request(), so
  // the session model is the dashboard's (bearer in storage, cookies HttpOnly).
  // ---------------------------------------------------------------------------

  async getDeviceVerification(userCode: string): Promise<{
    userCode: string;
    clientId: string;
    scope: string;
    status: string;
    expiresAt: string;
  }> {
    return this.request(`/api/v1/oauth/device/verify?user_code=${encodeURIComponent(userCode)}`);
  }

  async approveDevice(userCode: string): Promise<{ message: string }> {
    return this.request("/api/v1/oauth/device/approve", {
      method: "POST",
      body: JSON.stringify({ userCode }),
    });
  }
}

// Lazy singleton instance - created ONLY on first access in browser
let _apiInstance: APIClient | null = null;

function getAPIClient(): APIClient {
  if (!_apiInstance) {
    console.log("[API] Creating APIClient instance for the first time");
    _apiInstance = new APIClient();
  }
  return _apiInstance;

}

// Export a Proxy that lazily creates the real APIClient on first property access
export const api = new Proxy({} as APIClient, {
  get(target, prop) {
    const instance = getAPIClient();
    const value = (instance as any)[prop];

    // Bind methods to the instance to preserve 'this' context
    if (typeof value === "function") {
      return value.bind(instance);
    }

    return value;
  },
  set(target, prop, value) {
    const instance = getAPIClient();
    (instance as any)[prop] = value;
    return true;
  },
});
