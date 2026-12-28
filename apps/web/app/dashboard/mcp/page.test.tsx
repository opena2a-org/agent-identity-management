import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, screen, cleanup, fireEvent, waitFor, act } from "@testing-library/react";
import type { ReactNode } from "react";
import MCPServersPage from "./page";
import { api } from "@/lib/api";

// /dashboard/mcp?register=<server name> is the address "Register" on a discovered server
// opens. The list opens its register dialog with that name in the name field, for a role
// that may register a server, and treats the name as text.

const nav = vi.hoisted(() => ({ search: new URLSearchParams() }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  usePathname: () => "/dashboard/mcp",
  useSearchParams: () => nav.search,
}));
vi.mock("@/components/auth-guard", () => ({
  AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("@/lib/api", () => ({
  api: {
    getToken: vi.fn(),
    listMCPServers: vi.fn(),
  },
}));

// A JWT-shaped session token; only its payload is read.
const session = (role: string) => `e30.${btoa(JSON.stringify({ role }))}.sig`;

// The first wait of a test covers the page's first render, which is slow on a busy host.
const FIRST_RENDER = { timeout: 15_000 };

const NAME_FIELD = "e.g., filesystem-mcp or github-mcp";

// The list has loaded once its heading shows; the effects that follow that render have run
// once the act returns, so a dialog that is going to open has opened.
async function listLoaded() {
  await screen.findByRole("heading", { level: 1, name: "MCP servers" }, FIRST_RENDER);
  await act(async () => {
    await Promise.resolve();
  });
}

// The register dialog's name field holds this text. The dialog fills the field after it
// opens, so this waits for it.
async function nameFieldHolds(text: string) {
  await waitFor(
    () => expect((screen.getByPlaceholderText(NAME_FIELD) as HTMLInputElement).value).toBe(text),
    FIRST_RENDER,
  );
}

const dialogHeading = () => screen.queryByRole("heading", { level: 2, name: "Register MCP server" });

beforeEach(() => {
  nav.search = new URLSearchParams();
  vi.mocked(api.getToken).mockReturnValue(session("member"));
  vi.mocked(api.listMCPServers).mockResolvedValue({ mcpServers: [] } as unknown as Awaited<
    ReturnType<typeof api.listMCPServers>
  >);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("MCP servers list, opened by Register on a discovered server", () => {
  it("opens the register dialog with the server's name filled in", async () => {
    // The address the discovery page writes for a server named "github mcp/v2".
    nav.search = new URLSearchParams(`register=${encodeURIComponent("github mcp/v2")}`);
    render(<MCPServersPage />);
    await listLoaded();

    await nameFieldHolds("github mcp/v2");
    expect(dialogHeading()).not.toBeNull();
  });

  it.each(["member", "manager", "admin"])("opens it for a %s", async (role) => {
    vi.mocked(api.getToken).mockReturnValue(session(role));
    nav.search = new URLSearchParams("register=github-mcp");
    render(<MCPServersPage />);
    await listLoaded();

    await nameFieldHolds("github-mcp");
  });

  it("stays closed for a viewer, who may not register a server", async () => {
    vi.mocked(api.getToken).mockReturnValue(session("viewer"));
    nav.search = new URLSearchParams("register=github-mcp");
    render(<MCPServersPage />);
    await listLoaded();

    expect(dialogHeading()).toBeNull();
    expect(screen.queryByPlaceholderText(NAME_FIELD)).toBeNull();
  });

  it("stays closed when the address names no server", async () => {
    render(<MCPServersPage />);
    await listLoaded();

    expect(dialogHeading()).toBeNull();
  });

  it("shows a name written as markup as the text of the name field and nothing else", async () => {
    const ran = vi.fn();
    (window as unknown as { __ran?: () => void }).__ran = ran;
    const name = `"><img src=x onerror="window.__ran()"><script>window.__ran()</script>`;
    nav.search = new URLSearchParams({ register: name });
    render(<MCPServersPage />);
    await listLoaded();

    await nameFieldHolds(name);
    expect(document.querySelector("img")).toBeNull();
    expect(document.querySelector("script")).toBeNull();
    expect(ran).not.toHaveBeenCalled();
    delete (window as unknown as { __ran?: () => void }).__ran;
  });

  it("the Register MCP server button opens an empty form after a named one is closed", async () => {
    nav.search = new URLSearchParams("register=github-mcp");
    render(<MCPServersPage />);
    await listLoaded();
    await nameFieldHolds("github-mcp");

    // The header's close button is the dialog's first button.
    const heading = dialogHeading() as HTMLElement;
    fireEvent.click(heading.parentElement?.querySelector("button") as HTMLElement);
    expect(dialogHeading()).toBeNull();

    fireEvent.click(screen.getAllByRole("button", { name: "Register MCP server" })[0]);
    await nameFieldHolds("");
    expect(dialogHeading()).not.toBeNull();
  });
});
