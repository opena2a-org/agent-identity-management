import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import PendingVerificationsPage from "./page";
import { api } from "@/lib/api";

const router = { replace: vi.fn(), push: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router, usePathname: () => "/dashboard/admin/jit-requests" }));
vi.mock("@/components/auth-guard", () => ({ AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</> }));
vi.mock("@/lib/api", () => ({
  api: { getToken: vi.fn(), getPendingVerifications: vi.fn(), getEnforcementSettings: vi.fn() },
}));

afterEach(cleanup);

it("labels a verification allowed with a warning and shows the mode of each", async () => {
  vi.mocked(api.getToken).mockReturnValue(`header.${btoa(JSON.stringify({ role: "admin", sub: "admin-1" }))}.signature`);
  vi.mocked(api.getEnforcementSettings).mockResolvedValue({ enforcementMode: "strict", description: "", explanation: "", impact: "" });
  const row = {
    agentId: "agent-1", agentName: "travel-agent", resource: "trip", context: {}, riskLevel: "medium", trustScore: 0.8,
    status: "auto-approved", requestedAt: "2026-10-01T12:00:00Z", expiresAt: "2026-10-01T13:00:00Z",
  };
  vi.mocked(api.getPendingVerifications).mockResolvedValue({
    verifications: [
      { ...row, id: "1", capability: "flights:book", allowedWithWarning: true, enforcementMode: "monitoring" },
      { ...row, id: "2", capability: "flights:search", status: "approved", allowedWithWarning: false, enforcementMode: "strict" },
    ],
    pagination: { page: 1, pageSize: 10, total: 2, totalPages: 1 },
    statusCounts: { pending: 0, approved: 2, denied: 0, expired: 0 },
  });
  render(<PendingVerificationsPage />);

  const badges = async (capability: string) => (await screen.findByRole("heading", { name: capability })).parentElement?.textContent;
  expect(await badges("flights:book")).toContain("Allowed with a warning");
  expect(await badges("flights:book")).toContain("Monitoring mode");
  expect(await badges("flights:search")).toContain("Approved");
  expect(await badges("flights:search")).toContain("Strict mode");
});
