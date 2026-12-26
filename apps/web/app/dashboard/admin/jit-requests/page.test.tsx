import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, screen, cleanup, fireEvent, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import PendingVerificationsPage from "./page";
import { api } from "@/lib/api";
import { toast } from "sonner";

// The page offers Approve and Deny only on a row the list reports as pending.
// A decided row and an expired row show their state and who decided them, and
// no button. A decision the server refuses with 409 is reported with the
// reason the server gave.

const router = { replace: vi.fn(), push: vi.fn() };
vi.mock("next/navigation", () => ({
  useRouter: () => router,
  usePathname: () => "/dashboard/admin/jit-requests",
}));
vi.mock("@/components/auth-guard", () => ({
  AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("@/lib/api", () => ({
  api: {
    getToken: vi.fn(),
    getPendingVerifications: vi.fn(),
    getEnforcementSettings: vi.fn(),
    approvePendingVerification: vi.fn(),
    denyPendingVerification: vi.fn(),
  },
}));
vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

const base64Url = (value: object) =>
  btoa(JSON.stringify(value)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const ADMIN_TOKEN = `${base64Url({ alg: "none" })}.${base64Url({ role: "admin", sub: "admin-1" })}.sig`;

function row(id: string, status: string, context: Record<string, unknown> = {}) {
  return {
    id,
    agentId: "agent-1",
    agentName: "billing-bot",
    capability: `capability-of-${id}`,
    resource: "customers",
    context: { displayStatus: status, ...context },
    riskLevel: "high",
    trustScore: 0.8,
    status,
    requestedAt: "2026-10-01T12:00:00Z",
    expiresAt: "2026-10-01T13:00:00Z",
  };
}

function listOf(...verifications: ReturnType<typeof row>[]) {
  return {
    verifications,
    statusCounts: { pending: 0, approved: 0, denied: 0, expired: 0 },
    pagination: { page: 1, pageSize: 10, total: verifications.length, totalPages: 1 },
  };
}

function requestError(message: string, status: number, extra: object = {}) {
  return Object.assign(new Error(message), { status }, extra);
}

// rowOf returns the card of one request, found by its capability heading.
async function rowOf(id: string): Promise<HTMLElement> {
  const heading = await screen.findByRole("heading", { name: `capability-of-${id}` });
  const card = heading.closest("div.border.rounded-lg");
  expect(card).not.toBeNull();
  return card as HTMLElement;
}

beforeEach(() => {
  vi.mocked(api.getToken).mockReturnValue(ADMIN_TOKEN);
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

describe("JIT requests page: Approve and Deny", () => {
  it("renders both buttons on a pending row", async () => {
    vi.mocked(api.getPendingVerifications).mockResolvedValue(listOf(row("pending-1", "pending")));
    render(<PendingVerificationsPage />);

    const card = await rowOf("pending-1");
    expect(within(card).getByRole("button", { name: "Approve" })).toBeTruthy();
    expect(within(card).getByRole("button", { name: "Deny" })).toBeTruthy();
    expect(within(card).queryByTestId("decision-state-pending-1")).toBeNull();
  });

  it.each([
    [
      "approved",
      row("approved-1", "approved", { approvedBy: "Dana Admin" }),
      "Approved by Dana Admin",
    ],
    [
      "denied",
      row("denied-1", "denied", { deniedBy: "Sam Admin" }),
      "Denied by Sam Admin",
    ],
    ["auto-approved", row("auto-1", "auto-approved"), "Approved automatically"],
    [
      "expired before a decision",
      row("expired-1", "expired", { displayStatus: "pending" }),
      "Expired before it was decided. The agent must ask again.",
    ],
    [
      "expired after an approval",
      row("expired-2", "expired", { originalResult: "verified", approvedBy: "Dana Admin" }),
      "Approved by Dana Admin; the approval has expired",
    ],
  ])("renders no button on a row that is %s, and says who decided it", async (_name, verification, state) => {
    vi.mocked(api.getPendingVerifications).mockResolvedValue(listOf(verification));
    render(<PendingVerificationsPage />);

    const card = await rowOf(verification.id);
    expect(within(card).queryByRole("button", { name: "Approve" })).toBeNull();
    expect(within(card).queryByRole("button", { name: "Deny" })).toBeNull();
    expect(within(card).getByTestId(`decision-state-${verification.id}`).textContent).toContain(state);
  });

  it("offers the buttons per row in a list of several states", async () => {
    vi.mocked(api.getPendingVerifications).mockResolvedValue(
      listOf(
        row("pending-1", "pending"),
        row("approved-1", "approved", { approvedBy: "Dana Admin" }),
        row("expired-1", "expired"),
      ),
    );
    render(<PendingVerificationsPage />);

    await rowOf("pending-1");
    expect(screen.getAllByRole("button", { name: "Approve" })).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: "Deny" })).toHaveLength(1);
  });

  it.each([
    [
      "verification_expired",
      "Verification request expired before it was decided; the agent must ask again",
      "Request expired",
    ],
    [
      "verification_already_decided",
      "Verification was already decided; a decided, expired or completed verification cannot be approved or denied",
      "Request already decided",
    ],
  ])("names the reason of a 409 %s in the toast, and loads the list again", async (code, message, title) => {
    vi.mocked(api.getPendingVerifications)
      .mockResolvedValueOnce(listOf(row("pending-1", "pending")))
      .mockResolvedValue(listOf(row("pending-1", "expired")));
    vi.mocked(api.approvePendingVerification).mockRejectedValueOnce(requestError(message, 409, { code }));
    render(<PendingVerificationsPage />);

    const card = await rowOf("pending-1");
    fireEvent.click(within(card).getByRole("button", { name: "Approve" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.change(within(dialog).getByRole("textbox"), { target: { value: "reviewed" } });
    const confirm = within(dialog)
      .getAllByRole("button")
      .find((button) => /approve/i.test(button.textContent || ""));
    expect(confirm).toBeTruthy();
    fireEvent.click(confirm as HTMLElement);

    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(title, { description: message }));
    expect(toast.success).not.toHaveBeenCalled();

    // The list was read again, and the row now shows its state and no button.
    await waitFor(() => expect(screen.queryByRole("button", { name: "Approve" })).toBeNull());
    expect(screen.queryByRole("button", { name: "Deny" })).toBeNull();
    expect(screen.getByTestId("decision-state-pending-1").textContent).toContain("Expired");
  });
});
