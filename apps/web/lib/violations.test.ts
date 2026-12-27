import { describe, expect, it } from "vitest";
import {
  describeAppliedPenalty,
  describeCause,
  normalizeAppliedPenalty,
  normalizeCause,
  normalizeViolation,
} from "@/lib/violations";

// The exact wire shape of domain.CapabilityViolation (apps/backend/internal/domain/capability.go).
const wire = {
  id: "9c1f0c2e-1b7a-4c8e-9d1e-0a1b2c3d4e5f",
  agent_id: "0a1b2c3d-4e5f-4a6b-8c7d-9e8f7a6b5c4d",
  agent_name: "deploy-runner",
  attempted_capability: "fs:write",
  registered_capabilities: { "fs:read": true, "net:http": true },
  severity: "high",
  trust_score_impact: -5,
  is_blocked: true,
  source_ip: "10.0.0.7",
  request_metadata: { path: "/etc/passwd" },
  cause: { kind: "tool_result", ref: "tool call 3: search_documents", standing: "unproven" },
  applied_penalty: -0.05,
  created_at: "2026-08-24T20:00:00Z",
};

describe("normalizeViolation", () => {
  it("maps the backend's snake_case wire shape to the camelCase shape consumers read", () => {
    const v = normalizeViolation(wire);
    expect(v).toEqual({
      id: wire.id,
      agentId: wire.agent_id,
      agentName: "deploy-runner",
      attemptedCapability: "fs:write",
      registeredCapabilities: ["fs:read", "net:http"],
      severity: "high",
      trustScoreImpact: -5,
      isBlocked: true,
      sourceIp: "10.0.0.7",
      requestMetadata: { path: "/etc/passwd" },
      cause: { kind: "tool_result", ref: "tool call 3: search_documents", standing: "unproven" },
      appliedPenalty: -0.05,
      createdAt: "2026-08-24T20:00:00Z",
    });
  });

  it("keeps a blocked violation blocked (the field the hero card decides on)", () => {
    expect(normalizeViolation({ ...wire, is_blocked: false }).isBlocked).toBe(false);
    expect(normalizeViolation(wire).isBlocked).toBe(true);
  });

  it("passes an already camelCase payload through unchanged", () => {
    const camel = normalizeViolation(wire);
    expect(normalizeViolation(camel as unknown as Record<string, unknown>)).toEqual(camel);
  });

  it("accepts a capability list as well as a keyed object", () => {
    expect(normalizeViolation({ ...wire, registered_capabilities: ["a", "b"] }).registeredCapabilities).toEqual(["a", "b"]);
    expect(normalizeViolation({ ...wire, registered_capabilities: undefined }).registeredCapabilities).toEqual([]);
  });
});

describe("a violation's cause", () => {
  it("reads not stated when the record carries none", () => {
    expect(normalizeViolation({ ...wire, cause: undefined }).cause).toEqual({ kind: "not_stated", ref: "", standing: "" });
    expect(normalizeCause({ kind: "not_stated" })).toEqual({ kind: "not_stated", ref: "", standing: "" });
    expect(describeCause(normalizeCause(null))).toBe("Not stated");
  });

  it("names the kind, the reference and the standing", () => {
    expect(describeCause(normalizeCause(wire.cause))).toBe("A tool result: tool call 3: search_documents (unproven)");
    expect(describeCause(normalizeCause({ kind: "human_session", ref: "user 7", standing: "verified" }))).toBe(
      "A person's session: user 7 (verified)",
    );
    expect(describeCause(normalizeCause({ kind: "agent_plan" }))).toBe("The agent's own plan (unproven)");
  });
});

describe("a violation's applied penalty", () => {
  it("is the change that landed, in points", () => {
    expect(describeAppliedPenalty(-0.1)).toBe("-10 points");
    expect(describeAppliedPenalty(-0.01)).toBe("-1 point");
    expect(describeAppliedPenalty(-0.04)).toBe("-4 points");
  });

  it("says none was applied when nothing landed, and not recorded when the record does not say", () => {
    expect(describeAppliedPenalty(0)).toBe("None applied");
    expect(describeAppliedPenalty(normalizeAppliedPenalty(null))).toBe("Not recorded");
    expect(normalizeViolation({ ...wire, applied_penalty: undefined }).appliedPenalty).toBeNull();
    expect(normalizeViolation({ ...wire, applied_penalty: 0 }).appliedPenalty).toBe(0);
  });
});
