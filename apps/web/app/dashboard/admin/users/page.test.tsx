import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import UsersPage from "./page";
import { api } from "@/lib/api";

const router = { replace: vi.fn(), push: vi.fn() };
vi.mock("next/navigation", () => ({
  useRouter: () => router,
  usePathname: () => "/dashboard/admin/users",
}));
vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/components/auth-guard", () => ({
  AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn(), info: vi.fn() } }));
vi.mock("@/lib/api", () => ({
  api: {
    getToken: vi.fn(),
    getUsers: vi.fn(),
    listAPIKeys: vi.fn(),
  },
}));

const base64Url = (value: object) =>
  btoa(JSON.stringify(value)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const ADMIN_TOKEN = `${base64Url({ alg: "none" })}.${base64Url({ role: "admin", sub: "admin-1" })}.sig`;

const user = (id: string, organizationId?: string, organizationName?: string) => ({
  id,
  email: `${id}@example.test`,
  name: id,
  role: "member" as const,
  status: "active" as const,
  organizationId,
  organizationName,
  provider: "local",
  createdAt: "2026-10-01T12:00:00Z",
});

// Three users in two organizations: two share "org-acme", one is in "org-globex".
const threeUsersInTwoOrganizations = [
  user("ana", "org-acme", "Acme"),
  user("ben", "org-acme", "Acme"),
  user("cho", "org-globex", "Globex"),
];

function tile(title: string): HTMLElement {
  const heading = screen.getByText(title, { selector: "h3" });
  const card = heading.parentElement?.parentElement;
  expect(card, `the "${title}" tile`).toBeTruthy();
  return card as HTMLElement;
}

beforeEach(() => {
  vi.mocked(api.getToken).mockReturnValue(ADMIN_TOKEN);
  vi.mocked(api.listAPIKeys).mockResolvedValue({ apiKeys: [] } as never);
  // The select menu scrolls its chosen option into view when it opens; jsdom has no layout.
  Element.prototype.scrollIntoView = vi.fn();
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("UsersPage organizations", () => {
  it("counts each organization once: three users in two organizations show 2", async () => {
    vi.mocked(api.getUsers).mockResolvedValue(threeUsersInTwoOrganizations);
    render(<UsersPage />);

    await screen.findByText("ana@example.test");
    expect(tile("Total Users").textContent).toBe("Total Users3");
    expect(tile("Organizations").textContent).toBe("Organizations2");
  });

  it("lists each organization once in the organization filter", async () => {
    vi.mocked(api.getUsers).mockResolvedValue(threeUsersInTwoOrganizations);
    render(<UsersPage />);

    await screen.findByText("ana@example.test");
    const filter = screen.getAllByRole("combobox").find((box) => box.textContent?.includes("All Organizations"));
    expect(filter, "the organization filter").toBeTruthy();
    fireEvent.keyDown(filter!, { key: "ArrowDown" });

    const options = within(await screen.findByRole("listbox")).getAllByRole("option");
    expect(options.map((option) => option.textContent)).toEqual(["All Organizations", "Acme", "Globex"]);
  });

  it("leaves a user without an organization out of the count", async () => {
    vi.mocked(api.getUsers).mockResolvedValue([user("ana", "org-acme", "Acme"), user("dee")]);
    render(<UsersPage />);

    await screen.findByText("ana@example.test");
    expect(tile("Total Users").textContent).toBe("Total Users2");
    expect(tile("Organizations").textContent).toBe("Organizations1");
  });
});
