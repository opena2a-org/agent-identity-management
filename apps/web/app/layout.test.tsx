import { readFileSync } from "node:fs";
import { join } from "node:path";
import { runInNewContext } from "node:vm";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { afterEach, describe, expect, it, vi } from "vitest";

// The Host header of the request the layout renders.
const request = vi.hoisted(() => ({ host: "localhost:3001" as string | null }));
vi.mock("next/headers", () => ({
  headers: async () => new Headers(request.host ? { host: request.host } : {}),
}));

import RootLayout from "./layout";

// The page the root layout renders, parsed back into a document.
async function renderedPage(): Promise<Document> {
  const html = renderToStaticMarkup(await RootLayout({ children: <main /> }));
  return new DOMParser().parseFromString(html, "text/html");
}

function connectPolicy(page: Document): string | null | undefined {
  return page.querySelector('head > meta[http-equiv="Content-Security-Policy"]')?.getAttribute("content");
}

// What the inline scripts in the page's head leave in window.__RUNTIME_CONFIG__.
function runtimeConfig(page: Document): unknown {
  const window: { __RUNTIME_CONFIG__?: unknown } = {};
  for (const script of page.querySelectorAll("head > script:not([src])")) {
    runInNewContext(script.textContent ?? "", { window });
  }
  return window.__RUNTIME_CONFIG__;
}

// The modules layout.tsx imports, as it writes them.
function layoutImports(): string[] {
  const source = ts.createSourceFile(
    "layout.tsx",
    readFileSync(join(__dirname, "layout.tsx"), "utf8"),
    ts.ScriptTarget.Latest,
    true,
  );
  return source.statements
    .filter(ts.isImportDeclaration)
    .map((statement) => statement.moduleSpecifier)
    .filter(ts.isStringLiteral)
    .map((specifier) => specifier.text);
}

afterEach(() => {
  vi.unstubAllEnvs();
  request.host = "localhost:3001";
});

describe("the root layout", () => {
  it("hands the browser the server's NEXT_PUBLIC_API_URL and lists its origin in the page's connect-src", async () => {
    vi.stubEnv("NEXT_PUBLIC_API_URL", "http://localhost:8081");
    const page = await renderedPage();

    expect(runtimeConfig(page)).toEqual({ apiUrl: "http://localhost:8081" });
    expect(connectPolicy(page)).toBe("connect-src 'self' http://localhost:8081");
  });

  it("hands the browser no URL when the server's environment names none, and lists what the client derives", async () => {
    vi.stubEnv("NEXT_PUBLIC_API_URL", undefined);
    request.host = "aim-frontend.example.com";
    const page = await renderedPage();

    expect(runtimeConfig(page)).toBeUndefined();
    expect(connectPolicy(page)).toBe("connect-src 'self' aim-backend.example.com");

    // With a Host that derives no backend: the API's default port on that host.
    request.host = "localhost:3001";
    expect(connectPolicy(await renderedPage())).toBe("connect-src 'self' localhost:8080");
  });

  it("takes Inter from the stylesheet beside the font files, and draws the body in the sans stack", async () => {
    // fonts/inter.css declares the faces and --font-inter; no module fetches or compiles a font.
    const imports = layoutImports();
    expect(imports).toContain("./fonts/inter.css");
    expect(imports.filter((name) => name.startsWith("next/font"))).toEqual([]);

    // font-sans is font-family: var(--font-sans), which globals.css declares.
    expect((await renderedPage()).body.className).toBe("font-sans");
  });
});
