/**
 * Capability violations as the dashboard reads them.
 *
 * The backend serializes domain.CapabilityViolation with snake_case JSON tags
 * (apps/backend/internal/domain/capability.go: agent_id, attempted_capability,
 * registered_capabilities, trust_score_impact, is_blocked, source_ip, request_metadata,
 * cause, applied_penalty, created_at) while every consumer in this app reads camelCase.
 * The API client maps the wire shape here, once, so consumers see the declared shape
 * whichever casing arrives.
 *
 * cause is where the attempt came from, as the request stated it: a kind, a reference and
 * a standing ("unproven" unless the service verified the named identity in that request).
 * A record without one reads kind "not_stated". applied_penalty is the change the
 * violation made to the stored trust score on the score's 0 to 1 scale: negative when the
 * score fell, 0 when nothing landed, null on a record written before it was recorded.
 */
export type ViolationCauseKind =
  | "not_stated"
  | "agent_plan"
  | "read_content"
  | "tool_result"
  | "tool_server"
  | "other_agent"
  | "human_session";

export interface ViolationCause {
  kind: ViolationCauseKind | string;
  ref: string;
  /** "unproven", "verified", or "" when no cause was stated. */
  standing: string;
}

export const CAUSE_NOT_STATED: ViolationCause = { kind: "not_stated", ref: "", standing: "" };

const CAUSE_KIND_LABELS: Record<string, string> = {
  not_stated: "Not stated",
  agent_plan: "The agent's own plan",
  read_content: "Content the agent read",
  tool_result: "A tool result",
  tool_server: "A tool server",
  other_agent: "Another agent",
  human_session: "A person's session",
};

/** The cause as the API returned it, or "not stated" when it returned none. */
export function normalizeCause(value: unknown): ViolationCause {
  if (!value || typeof value !== "object") return { ...CAUSE_NOT_STATED };
  const raw = value as Record<string, unknown>;
  const kind = typeof raw.kind === "string" && raw.kind !== "" ? raw.kind : "not_stated";
  if (kind === "not_stated") return { ...CAUSE_NOT_STATED };
  return {
    kind,
    ref: typeof raw.ref === "string" ? raw.ref : "",
    standing: typeof raw.standing === "string" && raw.standing !== "" ? raw.standing : "unproven",
  };
}

/** The applied penalty as the API returned it; null when it was not recorded. */
export function normalizeAppliedPenalty(value: unknown): number | null {
  if (value === null || value === undefined || value === "") return null;
  const n = Number(value);
  return Number.isFinite(n) ? n : null;
}

/** "A tool result" for a stated kind, "Not stated" for none; an unknown kind reads as sent. */
export function causeKindLabel(cause: ViolationCause): string {
  return CAUSE_KIND_LABELS[cause.kind] ?? cause.kind;
}

/** One line for a cause: "A tool result: tool call 3 (unproven)", or "Not stated". */
export function describeCause(cause: ViolationCause): string {
  if (cause.kind === "not_stated") return causeKindLabel(cause);
  const ref = cause.ref ? `: ${cause.ref}` : "";
  return `${causeKindLabel(cause)}${ref} (${cause.standing || "unproven"})`;
}

/**
 * The applied penalty in points of the 0 to 100 score: "-10 points", "None applied" when
 * nothing landed, "Not recorded" when the record does not say.
 */
export function describeAppliedPenalty(appliedPenalty: number | null): string {
  if (appliedPenalty === null) return "Not recorded";
  const points = Math.round(appliedPenalty * 100);
  if (points === 0) return "None applied";
  return `${points > 0 ? "+" : ""}${points} ${Math.abs(points) === 1 ? "point" : "points"}`;
}

export interface SecurityViolation {
  id: string;
  agentId: string;
  agentName?: string;
  attemptedCapability: string;
  registeredCapabilities: string[];
  severity: string;
  trustScoreImpact: number;
  isBlocked: boolean;
  sourceIp: string;
  requestMetadata: Record<string, unknown>;
  cause: ViolationCause;
  appliedPenalty: number | null;
  createdAt: string;
}

type Raw = Record<string, unknown>;

function pick<T>(raw: Raw, camel: string, snake: string): T | undefined {
  return (raw[camel] !== undefined ? raw[camel] : raw[snake]) as T | undefined;
}

/** Registered capabilities arrive as an object keyed by capability name, or as a list. */
function capabilityNames(value: unknown): string[] {
  if (Array.isArray(value)) return value.map(String);
  if (value && typeof value === "object") return Object.keys(value as Record<string, unknown>);
  return [];
}

export function normalizeViolation(raw: Raw): SecurityViolation {
  return {
    id: String(pick<string>(raw, "id", "id") ?? ""),
    agentId: String(pick<string>(raw, "agentId", "agent_id") ?? ""),
    agentName: pick<string>(raw, "agentName", "agent_name") ?? undefined,
    attemptedCapability: String(pick<string>(raw, "attemptedCapability", "attempted_capability") ?? ""),
    registeredCapabilities: capabilityNames(pick(raw, "registeredCapabilities", "registered_capabilities")),
    severity: String(pick<string>(raw, "severity", "severity") ?? ""),
    trustScoreImpact: Number(pick<number>(raw, "trustScoreImpact", "trust_score_impact") ?? 0),
    isBlocked: Boolean(pick<boolean>(raw, "isBlocked", "is_blocked") ?? false),
    sourceIp: String(pick<string>(raw, "sourceIp", "source_ip") ?? ""),
    requestMetadata: (pick<Record<string, unknown>>(raw, "requestMetadata", "request_metadata") ?? {}) as Record<string, unknown>,
    cause: normalizeCause(raw.cause),
    appliedPenalty: normalizeAppliedPenalty(pick<number | null>(raw, "appliedPenalty", "applied_penalty")),
    createdAt: String(pick<string>(raw, "createdAt", "created_at") ?? ""),
  };
}
