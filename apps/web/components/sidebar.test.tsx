import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { activeNavigationGrounds, drawnTextColour, shortfalls } from "@/tests/text-colour";
import { api } from "@/lib/api";
import { Sidebar } from "./sidebar";

const router = vi.hoisted(() => ({ replace: vi.fn(), push: vi.fn(), prefetch: vi.fn() }));
vi.mock("next/navigation", () => ({
  useRouter: () => router,
  usePathname: () => "/dashboard",
}));
vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/lib/api", () => ({
  api: {
    getCurrentUser: vi.fn(async () => ({ email: "admin@example.test", name: "Admin", role: "admin" })),
    getToken: () => null,
    clearToken: vi.fn(),
    logout: vi.fn(async () => {}),
    getUnacknowledgedAlertCount: vi.fn(async () => 0),
    getAlerts: vi.fn(async () => ({ criticalCount: 0, highCount: 0 })),
    getPendingCapabilityRequestsCount: vi.fn(async () => 0),
    getPendingVerificationCount: vi.fn(async () => 0),
  },
}));

afterEach(() => {
  cleanup();
  serveCounts({});
});

// What the server holds, as the client's reads see it. The alert list read carries the
// server's severity counts, which take in every alert of that severity, acknowledged or
// not; the badge must not add them to the count of unacknowledged alerts.
function serveCounts({
  unacknowledgedAlerts = 0,
  criticalAlerts = 0,
  highAlerts = 0,
  pendingCapabilityRequests = 0,
  pendingVerifications = 0,
}: {
  unacknowledgedAlerts?: number;
  criticalAlerts?: number;
  highAlerts?: number;
  pendingCapabilityRequests?: number;
  pendingVerifications?: number;
}) {
  vi.mocked(api.getUnacknowledgedAlertCount).mockResolvedValue(unacknowledgedAlerts);
  vi.mocked(api.getAlerts).mockResolvedValue({
    criticalCount: criticalAlerts,
    highCount: highAlerts,
    unacknowledgedCount: unacknowledgedAlerts,
  } as never);
  vi.mocked(api.getPendingCapabilityRequestsCount).mockResolvedValue(pendingCapabilityRequests);
  vi.mocked(api.getPendingVerificationCount).mockResolvedValue(pendingVerifications);
}

// The Security entry's badge in the sidebar and in the drawer, once the counts have settled.
async function securityBadges(): Promise<(string | null)[]> {
  render(<Sidebar mobileOpen />);
  await screen.findAllByRole("link", { current: "page", hidden: true });
  await waitFor(() => expect(api.getPendingVerificationCount).toHaveBeenCalled());
  await act(async () => {});
  const entries = screen.getAllByRole("link", { hidden: true }).filter((link) => link.getAttribute("href") === "/dashboard/security");
  expect(entries).toHaveLength(2);
  return entries.map((entry) => entry.querySelector("[aria-label$=' pending']")?.textContent ?? null);
}

describe("the shared navigation", () => {
  // The active link and its icon read 4.38:1 in the dark drawer in the brand ink.
  it("draws the active link and its icon at 4.5:1 or more on every surface it sits on, in the sidebar and the drawer", async () => {
    render(<Sidebar mobileOpen />);
    const active = await screen.findAllByRole("link", { current: "page", hidden: true });
    expect(active.map((link) => link.textContent)).toEqual(["Overview", "Overview"]);
    for (const link of active) {
      const colour = drawnTextColour(link);
      expect(shortfalls(colour, activeNavigationGrounds)).toEqual([]);
      const icon = link.querySelector("svg");
      expect(icon, "the active link's icon").not.toBeNull();
      expect(drawnTextColour(icon!), "the icon is drawn in the link's colour").toBe(colour);
    }
  });

  it("keeps the closed phone drawer inert and out of the accessibility tree", async () => {
    const { container } = render(<Sidebar />);
    await screen.findAllByRole("link", { current: "page", hidden: true });
    expect(screen.queryByRole("dialog")).toBeNull();
    const drawer = container.querySelector('aside[role="dialog"]');
    expect(drawer?.hasAttribute("inert")).toBe(true);
    expect(drawer?.getAttribute("aria-hidden")).toBe("true");
  });
});

describe("the Security entry's badge", () => {
  it("counts one unacknowledged critical alert once", async () => {
    serveCounts({ unacknowledgedAlerts: 1, criticalAlerts: 1 });
    expect(await securityBadges()).toEqual(["1", "1"]);
  });

  it("adds the waiting alerts, capability requests and JIT requests, each once", async () => {
    serveCounts({
      unacknowledgedAlerts: 2,
      criticalAlerts: 1,
      highAlerts: 1,
      pendingCapabilityRequests: 1,
      pendingVerifications: 3,
    });
    expect(await securityBadges()).toEqual(["6", "6"]);
  });

  it("shows no badge for a critical alert that is acknowledged", async () => {
    serveCounts({ unacknowledgedAlerts: 0, criticalAlerts: 1 });
    expect(await securityBadges()).toEqual([null, null]);
  });
});
