import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { drawnTextColour, insetTileGrounds, shortfalls } from "@/tests/text-colour";
import { SecurityLens } from "./security-lens";
import type { LensData, SecurityMetrics, StatsData } from "./types";

vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

afterEach(cleanup);

const stats: StatsData = {
  totalAgents: 4,
  verifiedAgents: 3,
  pendingAgents: 1,
  verificationRate: 75,
  avgTrustScore: 0.82,
  totalMcpServers: 2,
  activeMcpServers: 2,
  totalUsers: 3,
  activeUsers: 3,
  activeAlerts: 0,
  criticalAlerts: 0,
  securityIncidents: 0,
  organizationId: "org-1",
};

const security: SecurityMetrics = {
  securityScore: 80,
  securityStatus: "good",
  lastIncidentAt: null,
  actionsBlocked: 3,
  actionsBlockedToday: 1,
  agentsMonitored: 4,
  agentsTrusted: 3,
  trustPercentage: 75,
  actionsToday: 12,
  requiresAttention: 1,
  averageTrustScore: 0.82,
  mcpServersTotal: 2,
  mcpServersVerified: 2,
  totalThreats: 3,
  activeThreats: 0,
  blockedThreats: 3,
  highSeverityCount: 1,
  openIncidents: 2,
  riskByCategory: [],
  recentBlockedActions: [],
};

const lens: LensData = { security, violations: { violations: [], total: 0 }, events: [], compliance: null };

describe("the security lens's policy tiles", () => {
  // The unit beside each figure read 4.20:1 in the dark theme in the tertiary ink.
  it("draw the unit beside each figure at 4.5:1 or more on the inset tile in both themes", () => {
    render(<SecurityLens stats={stats} verification={null} lens={lens} role="admin" />);
    const units = ["monitored", "verified", "incidents"].map((unit) => screen.getByText(unit, { exact: true }));
    expect(units.map((u) => u.closest("p")?.textContent)).toEqual(["3 of 4 monitored", "2 of 2 verified", "2 incidents"]);
    for (const unit of units) {
      expect(shortfalls(drawnTextColour(unit), insetTileGrounds), unit.textContent ?? "").toEqual([]);
    }
  });
});

describe("the security lens's verification stream", () => {
  const event = { agentId: "agent-1", verificationType: "capability", trustScore: 0.8, startedAt: "2026-10-01T12:00:00Z", createdAt: "2026-10-01T12:00:00Z" };
  const verification = { totalVerifications: 2, successCount: 2, allowedWithWarningCount: 1, failedCount: 0, pendingCount: 0, uniqueAgentsVerified: 2 };

  it("tells an action allowed with a warning from a clean one, and names the mode of each", () => {
    const events = [
      { ...event, id: "1", agentName: "warned-agent", status: "success", allowedWithWarning: true, enforcementMode: "monitoring" },
      { ...event, id: "2", agentName: "clean-agent", status: "success", allowedWithWarning: false, enforcementMode: "strict" },
    ];
    render(<SecurityLens stats={stats} verification={verification} lens={{ ...lens, events }} role="admin" />);

    const row = (name: string) => screen.getByText(name).closest("li")?.textContent;
    expect(row("warned-agent")).toContain("Allowed with a warning · Monitoring mode");
    expect(row("warned-agent")).toContain("Warning");
    expect(row("warned-agent")).not.toContain("Pass");
    expect(row("clean-agent")).toContain("Strict mode");
    expect(row("clean-agent")).toContain("Pass");
    expect(row("clean-agent")).not.toContain("arning");
    expect(screen.getByText("100% approved, 1 with a warning")).toBeTruthy();
  });
});
