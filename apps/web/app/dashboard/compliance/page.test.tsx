import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, screen, cleanup } from "@testing-library/react";
import CompliancePage from "./page";

// The Access Review section shows the report's two dates as the server sent them, and
// "No review recorded" where one is null. The page works out no date of its own.

const nav = vi.hoisted(() => ({
  router: { replace: vi.fn(), push: vi.fn(), prefetch: vi.fn() },
  search: new URLSearchParams(),
}));
vi.mock("next/navigation", () => ({
  useRouter: () => nav.router,
  usePathname: () => "/dashboard/compliance",
  useSearchParams: () => nav.search,
}));

const api = vi.hoisted(() => ({
  getToken: vi.fn(),
  getComplianceStatus: vi.fn(),
  getComplianceMetrics: vi.fn(),
  getAccessReview: vi.fn(),
  listAgents: vi.fn(),
  listMCPServers: vi.fn(),
  getAlerts: vi.fn(),
  getActivitySummary: vi.fn(),
  getAuditLogs: vi.fn(),
  getRecentVerificationEvents: vi.fn(),
  runComplianceCheck: vi.fn(),
}));
vi.mock("@/lib/api", async (importOriginal) => ({ ...(await importOriginal<object>()), api }));

// ResponsiveContainer observes its size; jsdom has no ResizeObserver.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
};

// A JWT-shaped session token; only its payload is read.
const SESSION = `e30.${btoa(JSON.stringify({ role: "admin" }))}.sig`;

const USER = {
  id: "user-1",
  email: "admin@example.com",
  name: "Admin",
  role: "admin",
  status: "active",
  lastLogin: "2026-01-02T00:00:00Z",
  createdAt: "2026-01-01T00:00:00Z",
};

beforeEach(() => {
  api.getToken.mockReturnValue(SESSION);
  api.getComplianceStatus.mockResolvedValue({});
  api.getComplianceMetrics.mockResolvedValue({
    metrics: { period: { start: "", end: "", interval: "day" }, agentVerificationTrend: [], trustScoreTrend: [] },
  });
  api.listAgents.mockResolvedValue({ agents: [] });
  api.listMCPServers.mockResolvedValue({ mcpServers: [] });
  api.getAlerts.mockResolvedValue({ alerts: [] });
  api.getActivitySummary.mockResolvedValue({ summary: null });
  api.getAuditLogs.mockResolvedValue([]);
  api.getRecentVerificationEvents.mockResolvedValue({ events: [] });
  api.runComplianceCheck.mockResolvedValue({ checks: [] });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.useRealTimers();
});

async function reviewDates() {
  const last = await screen.findByTestId("access-review-last-date");
  const next = screen.getByTestId("access-review-next-date");
  return { last: last.textContent, next: next.textContent };
}

describe("Compliance page, access review dates", () => {
  it('shows "No review recorded" for both dates when the server sends null', async () => {
    api.getAccessReview.mockResolvedValue({ users: [USER], lastReviewDate: null, nextReviewDate: null });
    render(<CompliancePage />);

    expect(await reviewDates()).toEqual({ last: "No review recorded", next: "No review recorded" });
  });

  it('shows "No review recorded" when the answer has neither field', async () => {
    api.getAccessReview.mockResolvedValue({ users: [USER] });
    render(<CompliancePage />);

    expect(await reviewDates()).toEqual({ last: "No review recorded", next: "No review recorded" });
  });

  it("shows the recorded date as sent, and no date where the other is null", async () => {
    api.getAccessReview.mockResolvedValue({ users: [USER], lastReviewDate: "2021-03-04", nextReviewDate: null });
    render(<CompliancePage />);

    expect(await reviewDates()).toEqual({ last: "2021-03-04", next: "No review recorded" });
  });

  // The date is that of a reviewer's decision on an agent's capability, and the
  // label says so: the section lists users, and no review of them is recorded.
  it('labels the recorded date "Last capability review"', async () => {
    api.getAccessReview.mockResolvedValue({ users: [USER], lastReviewDate: "2021-03-04", nextReviewDate: null });
    render(<CompliancePage />);

    const last = await screen.findByTestId("access-review-last-date");
    expect(last.parentElement?.textContent).toBe("Last capability review2021-03-04");
    expect(screen.queryByText("Last review")).toBeNull();
  });

  it("shows the same thing whatever today's date is", async () => {
    api.getAccessReview.mockResolvedValue({ users: [USER], lastReviewDate: null, nextReviewDate: null });
    const shown: Array<{ last: string | null; next: string | null }> = [];
    for (const today of ["2026-12-26T12:00:00Z", "2026-12-27T12:00:00Z", "2031-06-01T12:00:00Z"]) {
      vi.useFakeTimers({ now: new Date(today), toFake: ["Date"] });
      render(<CompliancePage />);
      shown.push(await reviewDates());
      cleanup();
      vi.useRealTimers();
    }

    for (const dates of shown) {
      expect(dates).toEqual({ last: "No review recorded", next: "No review recorded" });
    }
  });
});
