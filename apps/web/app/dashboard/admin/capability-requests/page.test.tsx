import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, screen, cleanup, fireEvent, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import CapabilityRequestsPage from "./page";
import { api } from "@/lib/api";

const router = { replace: vi.fn(), push: vi.fn() };
// The address's query, as the page reads it. Empty unless a test names a request.
const nav = vi.hoisted(() => ({ search: new URLSearchParams() }));
vi.mock("next/navigation", () => ({
  useRouter: () => router,
  usePathname: () => "/dashboard/admin/capability-requests",
  useSearchParams: () => nav.search,
}));
vi.mock("@/components/auth-guard", () => ({
  AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("@/lib/api", () => ({
  api: {
    getToken: vi.fn(),
    getCapabilityRequests: vi.fn(),
    getEnforcementSettings: vi.fn(),
    approveCapabilityRequest: vi.fn(),
    rejectCapabilityRequest: vi.fn(),
  },
}));

const base64Url = (value: object) =>
  btoa(JSON.stringify(value)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const ADMIN_TOKEN = `${base64Url({ alg: "none" })}.${base64Url({ role: "admin", sub: "admin-1" })}.sig`;

const pending = {
  id: "request-1",
  agentId: "agent-1",
  agentName: "billing-bot",
  agentDisplayName: "Billing Bot",
  capabilityType: "file:write",
  reason: "Writes the monthly invoice export",
  status: "pending" as const,
  requestedBy: "user-1",
  requestedByEmail: "dana@example.com",
  requestedAt: "2026-10-01T12:00:00Z",
};

function requestError(message: string, status: number, extra: object = {}) {
  return Object.assign(new Error(message), { status }, extra);
}

async function openApproveDialog() {
  render(<CapabilityRequestsPage />);
  fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
  return screen.getByRole("alertdialog");
}

beforeEach(() => {
  nav.search = new URLSearchParams();
  vi.mocked(api.getToken).mockReturnValue(ADMIN_TOKEN);
  vi.mocked(api.getCapabilityRequests).mockResolvedValue([pending]);
  vi.mocked(api.getEnforcementSettings).mockResolvedValue({
    enforcementMode: "strict",
    description: "",
    explanation: "",
    impact: "",
  });
  vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.restoreAllMocks();
});

describe("CapabilityRequestsPage approve dialog", () => {
  it("states an approval the record path refused once, in a neutral alert inside the dialog, with when to try again", async () => {
    vi.mocked(api.approveCapabilityRequest).mockRejectedValueOnce(
      requestError("server line", 503, { code: "recordUnavailable", retryAfterSeconds: 300 })
    );
    const dialog = await openApproveDialog();

    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));

    const refusal = await screen.findByRole("alert");
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.getByRole("alertdialog")).toBe(dialog);
    expect(dialog.contains(refusal)).toBe(true);
    expect(refusal.querySelector("h5")?.textContent).toBe("Nothing was changed");
    expect(refusal.textContent).toContain("AIM did not approve this capability request");
    expect(refusal.textContent).toContain("the record could not be written");
    expect(refusal.textContent).toContain("Try again in 5 minutes.");
    expect(refusal.textContent).not.toContain("server line");
    // The default variant: the person did nothing wrong.
    expect(refusal.className).not.toContain("destructive");
    expect(document.body.textContent).not.toContain("Action Failed");
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(api.getCapabilityRequests).toHaveBeenCalledTimes(1);

    // The alert stays until the next attempt, which clears it.
    vi.mocked(api.approveCapabilityRequest).mockResolvedValueOnce({ message: "approved" });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.queryByText("Nothing was changed")).toBeNull();
    expect(api.approveCapabilityRequest).toHaveBeenCalledTimes(2);
    expect(api.approveCapabilityRequest).toHaveBeenLastCalledWith("request-1");
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Capability request for Billing Bot approved."
    );
  });

  it("clears the refusal when the dialog is closed and opened again", async () => {
    vi.mocked(api.approveCapabilityRequest).mockRejectedValueOnce(
      requestError("server line", 503, { code: "recordUnavailable" })
    );
    await openApproveDialog();
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect((await screen.findByRole("alert")).textContent).toContain("Try again in a few minutes.");

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));

    expect(screen.getByRole("alertdialog")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps any other failure on the page, as before", async () => {
    vi.mocked(api.approveCapabilityRequest).mockRejectedValueOnce(
      requestError("An internal error occurred. Please try again later.", 500)
    );
    await openApproveDialog();

    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));

    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    const failure = await screen.findByRole("alert");
    expect(failure.textContent).toContain("Action Failed");
    expect(screen.queryByText("Nothing was changed")).toBeNull();
  });
});

// /dashboard/admin/capability-requests?id=<request id> is the address the security page's
// Review link opens: the request it names is listed first and marked.
describe("CapabilityRequestsPage opened for one request", () => {
  // The first wait of a test covers the page's first render, which is slow on a busy host.
  const FIRST_RENDER = { timeout: 15_000 };

  const requests = [
    pending,
    { ...pending, id: "request-2", agentId: "agent-2", agentName: "ledger-bot", agentDisplayName: "Ledger Bot" },
    { ...pending, id: "request-3", agentId: "agent-3", agentName: "mail-bot", agentDisplayName: "Mail Bot" },
  ];

  // The display name of each listed request, top to bottom, and the row of each.
  async function listed() {
    await screen.findByText("Billing Bot", undefined, FIRST_RENDER);
    const names = screen.getAllByText(/^(Billing|Ledger|Mail) Bot$/);
    return { order: names.map((name) => name.textContent), rows: names.map((name) => name.closest("[aria-current]")) };
  }

  beforeEach(() => {
    vi.mocked(api.getCapabilityRequests).mockResolvedValue(requests);
  });

  it("lists the request the address names first and marks it", async () => {
    nav.search = new URLSearchParams("id=request-2");
    render(<CapabilityRequestsPage />);

    const { order, rows } = await listed();

    expect(order).toEqual(["Ledger Bot", "Billing Bot", "Mail Bot"]);
    expect(rows[0]?.getAttribute("aria-current")).toBe("true");
    expect(document.querySelectorAll("[aria-current]")).toHaveLength(1);
    // Its own Approve and Reject act on it, as on any other row.
    fireEvent.click(screen.getAllByRole("button", { name: "Approve" })[0]);
    expect(screen.getByRole("alertdialog").textContent).toContain("Ledger Bot");
  });

  it("keeps the server's order and marks nothing with no query value", async () => {
    render(<CapabilityRequestsPage />);

    const { order } = await listed();

    expect(order).toEqual(["Billing Bot", "Ledger Bot", "Mail Bot"]);
    expect(document.querySelector("[aria-current]")).toBeNull();
  });

  it("keeps the server's order and marks nothing when no request has the id", async () => {
    nav.search = new URLSearchParams("id=request-9");
    render(<CapabilityRequestsPage />);

    const { order } = await listed();

    expect(order).toEqual(["Billing Bot", "Ledger Bot", "Mail Bot"]);
    expect(document.querySelector("[aria-current]")).toBeNull();
  });

  it("never runs an id written as markup or places it into the page", async () => {
    const ran = vi.fn();
    (window as unknown as { __ran?: () => void }).__ran = ran;
    const id = `"><img src=x onerror="window.__ran()"><script>window.__ran()</script>`;
    nav.search = new URLSearchParams({ id });
    render(<CapabilityRequestsPage />);

    const { order } = await listed();

    expect(order).toEqual(["Billing Bot", "Ledger Bot", "Mail Bot"]);
    expect(document.querySelector("[aria-current]")).toBeNull();
    expect(document.querySelector("img")).toBeNull();
    expect(document.querySelector("script")).toBeNull();
    expect(document.body.innerHTML).not.toContain("__ran");
    expect(ran).not.toHaveBeenCalled();
    delete (window as unknown as { __ran?: () => void }).__ran;
  });
});
