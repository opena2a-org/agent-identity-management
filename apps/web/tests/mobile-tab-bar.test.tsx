import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { MobileTabBar, tabsForRole } from "@/components/mobile-tab-bar";
import type { UserRole } from "@/lib/permissions";

// The path the bar believes the browser is on. Each test sets it before rendering.
const location = vi.hoisted(() => ({ pathname: "/dashboard" }));

vi.mock("next/navigation", () => ({ usePathname: () => location.pathname }));
vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

afterEach(cleanup);

const ROLES: (UserRole | undefined)[] = ["admin", "manager", "member", "viewer", undefined];

function renderAt(pathname: string, role?: UserRole, onOpenMenu: () => void = () => {}) {
  location.pathname = pathname;
  render(<MobileTabBar role={role} onOpenMenu={onOpenMenu} />);
  return screen.getByRole("navigation", { name: "Primary" });
}

/** The labels of the links the bar marks as the current page, in the order it draws them. */
function currentTabs(bar: HTMLElement): string[] {
  return [...bar.querySelectorAll('a[aria-current="page"]')].map((a) => a.textContent ?? "");
}

/** Every link and button of the bar as "label -> target", in the order it draws them. */
function controls(bar: HTMLElement): string[] {
  return [...bar.querySelectorAll("a, button")].map((c) =>
    c.tagName === "A" ? `${c.textContent} -> ${c.getAttribute("href")}` : `${c.textContent} (button)`,
  );
}

describe("which tab the bottom tab bar marks as the current page", () => {
  // The Security tab matches by prefix: the pages under it have no tab of their own, so a
  // user on one of them still sees Security lit. An exact match there would leave the bar
  // with no current tab at all on those pages.
  it("keeps Security lit on the pages under /dashboard/security", () => {
    for (const path of ["/dashboard/security/policies", "/dashboard/security/violations", "/dashboard/security/policies/42"]) {
      expect(currentTabs(renderAt(path, "admin")), path).toEqual(["Security"]);
      cleanup();
    }
  });

  it("lights Security on /dashboard/security itself", () => {
    expect(currentTabs(renderAt("/dashboard/security", "admin"))).toEqual(["Security"]);
    expect(screen.getByRole("link", { name: "Security" }).getAttribute("aria-current")).toBe("page");
  });

  it("leaves Security unlit everywhere else, a path that only starts with the same letters included", () => {
    for (const path of ["/dashboard", "/dashboard/agents", "/dashboard/developers", "/dashboard/security-log", "/dashboard/securityx/policies", "/security"]) {
      renderAt(path, "admin");
      expect(screen.getByRole("link", { name: "Security" }).hasAttribute("aria-current"), path).toBe(false);
      cleanup();
    }
  });

  // Overview is the one tab that matches exactly: every other page lives under /dashboard,
  // so a prefix match there would light Overview on all of them.
  it("lights Overview on /dashboard only, never on a page under it", () => {
    expect(currentTabs(renderAt("/dashboard", "admin"))).toEqual(["Overview"]);
    cleanup();
    for (const path of ["/dashboard/agents", "/dashboard/agents/7", "/dashboard/security", "/dashboard/security/policies", "/dashboard/developers", "/dashboard/mcp"]) {
      renderAt(path, "admin");
      expect(screen.getByRole("link", { name: "Overview" }).hasAttribute("aria-current"), path).toBe(false);
      cleanup();
    }
  });

  it("keeps Agents lit on the list and on an agent's own page", () => {
    for (const path of ["/dashboard/agents", "/dashboard/agents/7", "/dashboard/agents/7/keys"]) {
      expect(currentTabs(renderAt(path, "admin")), path).toEqual(["Agents"]);
      cleanup();
    }
    renderAt("/dashboard/agentsx", "admin");
    expect(screen.getByRole("link", { name: "Agents" }).hasAttribute("aria-current")).toBe(false);
  });

  it("keeps Guide lit on the developer guide and the pages under it, for a role without Security", () => {
    for (const path of ["/dashboard/developers", "/dashboard/developers/quickstart"]) {
      expect(currentTabs(renderAt(path, "viewer")), path).toEqual(["Guide"]);
      cleanup();
    }
    expect(currentTabs(renderAt("/dashboard/security/policies", "viewer"))).toEqual([]);
  });

  it("marks at most one tab, and never the Secure action or the Menu button", () => {
    const paths = ["/dashboard", "/dashboard/agents", "/dashboard/agents/7", "/dashboard/security", "/dashboard/security/policies", "/dashboard/developers", "/dashboard/mcp", "/"];
    for (const role of ROLES) {
      for (const path of paths) {
        const bar = renderAt(path, role);
        const marked = [...bar.querySelectorAll("[aria-current]")];
        expect(marked.length, `${role} at ${path}`).toBeLessThanOrEqual(1);
        expect(marked.map((m) => m.textContent).filter((name) => name === "Secure" || name === "Menu"), `${role} at ${path}`).toEqual([]);
        cleanup();
      }
    }
  });

  it("lights no tab on a page that has none", () => {
    expect(currentTabs(renderAt("/dashboard/mcp", "admin"))).toEqual([]);
    cleanup();
    expect(currentTabs(renderAt("/", "admin"))).toEqual([]);
  });

  it("shows the current tab in the brand colour and the others in the quiet one", () => {
    renderAt("/dashboard/security/policies", "admin");
    const security = screen.getByRole("link", { name: "Security" }).className.split(/\s+/);
    const overview = screen.getByRole("link", { name: "Overview" }).className.split(/\s+/);
    expect(security).toContain("text-brand-text");
    expect(security).not.toContain("text-ink-tertiary");
    expect(overview).toContain("text-ink-tertiary");
    expect(overview).not.toContain("text-brand-text");
  });
});

describe("which items the bottom tab bar draws for a role", () => {
  it("draws Overview, Agents, Secure, Security and Menu for the roles that may open Security", () => {
    for (const role of ["admin", "manager"] as const) {
      expect(controls(renderAt("/dashboard", role)), role).toEqual([
        "Overview -> /dashboard",
        "Agents -> /dashboard/agents",
        "Secure -> /dashboard/agents?register=1",
        "Security -> /dashboard/security",
        "Menu (button)",
      ]);
      cleanup();
    }
  });

  it("draws the developer guide in place of Security for a member", () => {
    expect(controls(renderAt("/dashboard", "member"))).toEqual([
      "Overview -> /dashboard",
      "Agents -> /dashboard/agents",
      "Secure -> /dashboard/agents?register=1",
      "Guide -> /dashboard/developers",
      "Menu (button)",
    ]);
  });

  it("draws neither Secure nor Security for a viewer or a user whose role is not known", () => {
    for (const role of ["viewer", undefined] as const) {
      expect(controls(renderAt("/dashboard", role)), String(role)).toEqual([
        "Overview -> /dashboard",
        "Agents -> /dashboard/agents",
        "Guide -> /dashboard/developers",
        "Menu (button)",
      ]);
      cleanup();
    }
  });

  it("draws the tabs tabsForRole lists, in its order, each one once", () => {
    for (const role of ROLES) {
      const bar = renderAt("/dashboard", role);
      const links = [...bar.querySelectorAll("a")].map((a) => `${a.textContent} -> ${a.getAttribute("href")}`);
      expect(links, String(role)).toEqual(tabsForRole(role).map((t) => `${t.name} -> ${t.href}`));
      expect(new Set(links).size, String(role)).toBe(links.length);
      cleanup();
    }
  });

  it("opens the menu once per press of Menu, and not on render", () => {
    const onOpenMenu = vi.fn();
    renderAt("/dashboard", "admin", onOpenMenu);
    expect(onOpenMenu).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Open menu" }));
    expect(onOpenMenu).toHaveBeenCalledTimes(1);
  });
});
