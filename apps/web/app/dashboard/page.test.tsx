import { describe, it, expect, vi, afterEach, type Mock } from "vitest";
import { render, screen, fireEvent, cleanup, act, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import DashboardPage from "./page";
import { api } from "@/lib/api";

// One stable instance, as Next returns: a fresh object per render would change the
// page's load callback identity and refetch (back to the skeleton) on every click.
let searchParams = new URLSearchParams();
vi.mock("next/navigation", () => ({ useSearchParams: () => searchParams }));
vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/components/auth-guard", () => ({ AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</> }));
vi.mock("@/components/analytics/activity-timeline", () => ({ ActivityTimeline: () => null }));
vi.mock("@/components/overview/security-lens", () => ({ SecurityLens: () => null }));
vi.mock("@/components/overview/executive-lens", () => ({ ExecutiveLens: () => null }));
vi.mock("@/lib/api", () => ({
  api: {
    getToken: () => null,
    setToken: vi.fn(),
    getDashboardStats: vi.fn(),
    getVerificationStatistics: vi.fn(),
    getVerificationActivity: vi.fn(),
    listAgents: vi.fn(),
    getCurrentUser: vi.fn(),
    // Read by the security/executive lens effect; the lens components are mocked out.
    getSecurityMetrics: vi.fn(),
    getSecurityViolations: vi.fn(),
    getRecentVerificationEvents: vi.fn(),
    getComplianceStatus: vi.fn(),
    recordOnboardingEvent: vi.fn(),
  },
}));

const stats = (totalAgents: number) => ({
  totalAgents,
  verifiedAgents: totalAgents,
  pendingAgents: 0,
  verificationRate: 0,
  avgTrustScore: 0.9,
  totalMcpServers: 0,
  activeMcpServers: 0,
  totalUsers: 1,
  activeUsers: 1,
  activeAlerts: 0,
  criticalAlerts: 0,
  securityIncidents: 0,
  organizationId: "org-1",
});

const agent = { id: "a1", name: "billing-bot", displayName: "billing-bot", status: "verified", trustScore: 0.9, updatedAt: new Date().toISOString() };

function arrange(totalAgents: number) {
  (api.getDashboardStats as Mock).mockResolvedValue(stats(totalAgents));
  (api.getVerificationStatistics as Mock).mockResolvedValue({ totalVerifications: 0, successCount: 0, failedCount: 0, pendingCount: 0, uniqueAgentsVerified: 0 });
  (api.getVerificationActivity as Mock).mockResolvedValue({ activity: [] });
  (api.listAgents as Mock).mockResolvedValue({ agents: totalAgents ? [agent] : [] });
  (api.getCurrentUser as Mock).mockResolvedValue({ name: "Seat Three", email: "seat@example.test", role: "admin" });
  (api.getSecurityMetrics as Mock).mockResolvedValue({});
  (api.getSecurityViolations as Mock).mockResolvedValue({ total: 0, violations: [] });
  (api.getRecentVerificationEvents as Mock).mockResolvedValue({ events: [] });
  (api.getComplianceStatus as Mock).mockResolvedValue({});
  (api.recordOnboardingEvent as Mock).mockReset().mockResolvedValue(undefined);
}

const installBlocks = () => document.querySelectorAll('pre[aria-label="Commands"]');

afterEach(() => {
  cleanup();
  window.sessionStorage.clear();
  searchParams = new URLSearchParams();
  window.history.replaceState({}, "", "/");
});

describe("dashboard session", () => {
  it("never takes a bearer from the URL query as the session", async () => {
    // A token in a URL is logged by proxies, kept in history and sent as a
    // referrer; no path in this repository issues /dashboard?token=, so the
    // page must not adopt one.
    arrange(0);
    searchParams = new URLSearchParams("token=header.eyJyb2xlIjoiYWRtaW4ifQ.sig");
    // Feed the token through the browser location too, so a re-introduction that
    // bypasses the Next hook is caught as well.
    window.history.replaceState({}, "", "/dashboard?token=header.eyJyb2xlIjoiYWRtaW4ifQ.sig");
    render(<DashboardPage />);
    await screen.findByText("Secure your first agent");
    expect(api.setToken).not.toHaveBeenCalled();
  });
});

describe("dashboard quickstart", () => {
  it("shows one tabbed quickstart, and no side panel, before the first agent exists", async () => {
    arrange(0);
    render(<DashboardPage />);
    await screen.findByText("Secure your first agent");

    expect(screen.getAllByRole("tablist")).toHaveLength(1);
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["Python", "TypeScript", "Java"]);
    expect(installBlocks()).toHaveLength(1);
    expect(screen.queryByRole("heading", { name: "Quickstart" })).toBeNull();
  });

  it("switches the install line and example with the selected language", async () => {
    arrange(0);
    render(<DashboardPage />);
    await screen.findByText("Secure your first agent");
    expect(installBlocks()[0].textContent).toContain("pip install aim-sdk");

    fireEvent.click(screen.getByRole("tab", { name: "TypeScript" }));
    expect(installBlocks()[0].textContent).toContain("npm install @opena2a/aim-sdk");
    expect(screen.getByRole("tabpanel").textContent).toContain("new AIMClient");

    fireEvent.click(screen.getByRole("tab", { name: "Java" }));
    expect(installBlocks()[0].textContent).toContain("mvn -f agent-identity-management/sdk/java");
  });

  it("moves the quickstart to the side panel once an agent exists", async () => {
    arrange(1);
    render(<DashboardPage />);
    await screen.findByRole("heading", { name: "Quickstart" });

    expect(screen.queryByText("Secure your first agent")).toBeNull();
    expect(screen.getByText("billing-bot")).toBeTruthy();
    expect(screen.getAllByRole("tablist")).toHaveLength(1);
    expect(screen.getAllByRole("tab")).toHaveLength(3);
    expect(installBlocks()).toHaveLength(1);
  });
});

describe("dashboard live check-in panel", () => {
  it("listens for every persona while no agent exists", async () => {
    const { usePersona } = await import("@/lib/persona");
    for (const persona of ["developer", "security", "executive"] as const) {
      arrange(0);
      act(() => usePersona.setState({ persona }));
      render(<DashboardPage />);
      await screen.findByText("Secure your first agent");
      expect(screen.getByText("Listening for the first check-in")).toBeTruthy();
      cleanup();
    }
    act(() => usePersona.setState({ persona: "developer" }));
  });

  it("listens before the first agent exists and not after", async () => {
    arrange(1);
    render(<DashboardPage />);
    await screen.findByRole("heading", { name: "Quickstart" });
    expect(screen.queryByText("Listening for the first check-in")).toBeNull();
    cleanup();

    arrange(0);
    render(<DashboardPage />);
    await screen.findByText("Secure your first agent");
    expect(screen.getByText("Listening for the first check-in")).toBeTruthy();
  });

  it("fills the overview in on its own when the first agent checks in", async () => {
    // Only the interval is faked; promises still settle on the real microtask queue.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    try {
      arrange(0);
      render(<DashboardPage />);
      await screen.findByText("Secure your first agent");
      const arrival = { ...agent, createdAt: new Date().toISOString() };

      // The next poll finds the agent; the refetch it triggers sees the new totals.
      arrange(1);
      (api.listAgents as Mock).mockResolvedValue({ agents: [arrival] });
      await act(async () => {
        vi.advanceTimersByTime(3000);
      });

      await screen.findByText("Your agent checked in and is verified.");
      expect(screen.getByRole("link", { name: /Open the agent/ }).getAttribute("href")).toBe("/dashboard/agents/a1");
      await screen.findByRole("heading", { name: "Quickstart" });
      expect(screen.queryByText("Secure your first agent")).toBeNull();
      // The panel must survive the refetch it triggered (the overview is non-zero now).
      expect(screen.getByText("Your agent checked in and is verified.")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("onboarding telemetry", () => {
  it("reports the first-run view once and each switch to another tab", async () => {
    arrange(0);
    const { unmount } = render(<DashboardPage />);
    await screen.findByText("Secure your first agent");
    // The view is reported from an effect after the screen shows; wait for it before switching tabs.
    await waitFor(() => expect(api.recordOnboardingEvent).toHaveBeenCalledWith("onboarding_viewed", undefined));

    fireEvent.click(screen.getByRole("tab", { name: "Python" })); // already selected: not a switch
    fireEvent.click(screen.getByRole("tab", { name: "TypeScript" }));
    fireEvent.click(screen.getByRole("tab", { name: "Java" }));
    expect((api.recordOnboardingEvent as Mock).mock.calls).toEqual([
      ["onboarding_viewed", undefined],
      ["tab_selected", "typescript"],
      ["tab_selected", "java"],
    ]);

    // A second visit in the same browser session does not count a second view.
    unmount();
    render(<DashboardPage />);
    await screen.findByText("Secure your first agent");
    expect((api.recordOnboardingEvent as Mock).mock.calls.filter(([event]) => event === "onboarding_viewed")).toHaveLength(1);
  });

  it("reports nothing once the organization has an agent", async () => {
    arrange(1);
    render(<DashboardPage />);
    await screen.findByRole("heading", { name: "Quickstart" });
    fireEvent.click(screen.getByRole("tab", { name: "TypeScript" }));
    expect(api.recordOnboardingEvent).not.toHaveBeenCalled();
  });

  it("keeps the first-run screen working when reporting fails", async () => {
    arrange(0);
    (api.recordOnboardingEvent as Mock).mockRejectedValue(new Error("HTTP 404"));
    render(<DashboardPage />);
    await screen.findByText("Secure your first agent");
    fireEvent.click(screen.getByRole("tab", { name: "TypeScript" }));
    expect(installBlocks()[0].textContent).toContain("npm install @opena2a/aim-sdk");
  });
});
