import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, screen, cleanup } from "@testing-library/react";
import { existsSync } from "node:fs";
import { join } from "node:path";
import type { ReactNode } from "react";
import SecurityPage from "./page";
import { api } from "@/lib/api";

// A link on the security page that names one thing opens that thing: "Review agent" opens
// the agent's own page, and a capability request's "Review" names the request in the
// address the requests page reads.

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  usePathname: () => "/dashboard/security",
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock("@/components/auth-guard", () => ({
  AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
// The charts draw nothing these tests read.
vi.mock("@/components/charts", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  ScoreRing: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  TrendChart: () => null,
}));
vi.mock("@/lib/api", () => ({
  api: {
    getSecurityMetrics: vi.fn(),
    getSecurityThreats: vi.fn(),
    getAlerts: vi.fn(),
    getCapabilityRequests: vi.fn(),
  },
}));

// The first wait of a test covers the page's first render, which is slow on a busy host.
const FIRST_RENDER = { timeout: 15_000 };

function blockedAction(agentId: string) {
  return {
    id: `blocked-${agentId}`,
    agentId,
    agentName: "billing-bot",
    attemptedCapability: "file:write",
    details: "",
    trustImpact: 0,
    createdAt: "2026-10-01T12:00:00Z",
  };
}

// The fields the page reads; the rest of the server's answer plays no part here.
function metrics(recentBlockedActions: ReturnType<typeof blockedAction>[]) {
  return {
    securityScore: 90,
    securityGrade: "A",
    securityStatus: "Secure",
    lastIncidentAt: "",
    actionsBlocked: recentBlockedActions.length,
    actionsBlockedToday: 0,
    agentsMonitored: 1,
    agentsTrusted: 1,
    trustPercentage: 100,
    actionsToday: 0,
    requiresAttention: 0,
    averageTrustScore: 0.9,
    mcpServersTotal: 0,
    mcpServersVerified: 0,
    mcpTrustPercentage: 0,
    protectionTimeline: [],
    riskByCategory: [],
    recentBlockedActions,
    threatTrend: [],
    severityDistribution: [],
  } as unknown as Awaited<ReturnType<typeof api.getSecurityMetrics>>;
}

// The address a link opens, split the way the browser splits it.
function target(link: HTMLElement) {
  const url = new URL(link.getAttribute("href") ?? "", "http://localhost:3000");
  return { path: url.pathname, query: url.search };
}

beforeEach(() => {
  vi.mocked(api.getSecurityMetrics).mockResolvedValue(metrics([blockedAction("agent-7")]));
  vi.mocked(api.getSecurityThreats).mockResolvedValue({ threats: [], total: 0 });
  vi.mocked(api.getAlerts).mockResolvedValue({
    alerts: [],
    allCount: 0,
    acknowledgedCount: 0,
    unacknowledgedCount: 0,
  } as unknown as Awaited<ReturnType<typeof api.getAlerts>>);
  vi.mocked(api.getCapabilityRequests).mockResolvedValue([
    { id: "request-2", agentName: "billing-bot", requestedCapability: "file:write" },
  ]);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("Security page links", () => {
  it("Review agent opens the page of the agent the denied action names", async () => {
    render(<SecurityPage />);

    const link = await screen.findByRole("link", { name: /Review agent/ }, FIRST_RENDER);

    expect(target(link)).toEqual({ path: "/dashboard/agents/agent-7", query: "" });
    // The agent's own page is the dynamic page under the agents list.
    expect(existsSync(join(__dirname, "..", "agents", "[id]", "page.tsx"))).toBe(true);
  });

  it("keeps an agent id inside its one path segment", async () => {
    vi.mocked(api.getSecurityMetrics).mockResolvedValue(metrics([blockedAction("a/../b?x=1#y")]));
    render(<SecurityPage />);

    const link = await screen.findByRole("link", { name: /Review agent/ }, FIRST_RENDER);

    expect(link.getAttribute("href")).toBe("/dashboard/agents/a%2F..%2Fb%3Fx%3D1%23y");
    expect(target(link).query).toBe("");
  });

  it("a capability request's Review link names that request to the requests page", async () => {
    render(<SecurityPage />);

    const link = await screen.findByRole("link", { name: "Review" }, FIRST_RENDER);

    expect(target(link)).toEqual({ path: "/dashboard/admin/capability-requests", query: "?id=request-2" });
  });
});
