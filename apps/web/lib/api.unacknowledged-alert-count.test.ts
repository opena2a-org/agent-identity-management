import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readFileSync } from "fs";
import path from "path";
import { fileURLToPath } from "url";
import { api } from "@/lib/api";

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn(), info: vi.fn() } }));

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const backend = (file: string) => readFileSync(path.join(repoRoot, "apps/backend", file), "utf8");

const COUNT_PATH = "/api/v1/admin/alerts/unacknowledged/count";

function answer(body: unknown) {
  const fetchMock = vi.fn<typeof fetch>(async () =>
    new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }),
  );
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("api: the count of unacknowledged alerts is the server's", () => {
  beforeEach(() => {
    api.clearToken();
    localStorage.clear();
    localStorage.setItem("auth_token", "a1");
  });
  afterEach(() => vi.unstubAllGlobals());

  it("names a route the server mounts and a field its handler writes", () => {
    expect(backend("cmd/server/main.go")).toContain(
      'admin.Get("/alerts/unacknowledged/count", h.Admin.GetUnacknowledgedAlertCount)',
    );
    const handler = backend("internal/interfaces/http/handlers/admin_handler.go")
      .split("func (h *AdminHandler) GetUnacknowledgedAlertCount(")[1]
      .split("\n}")[0];
    expect(handler).toContain('"unacknowledgedCount": unacknowledgedCount,');
  });

  it("asks the server's count route once and returns its number, above one page of alerts too", async () => {
    const fetchMock = answer({ allCount: 400, acknowledgedCount: 250, unacknowledgedCount: 150 });

    expect(await api.getUnacknowledgedAlertCount()).toBe(150);

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    const asked = new URL(String(url), "http://localhost");
    expect(asked.pathname + asked.search).toBe(COUNT_PATH);
    expect((init as RequestInit).method ?? "GET").toBe("GET");
  });

  it("returns 0 when the server holds no unacknowledged alert", async () => {
    answer({ allCount: 3, acknowledgedCount: 3, unacknowledgedCount: 0 });
    expect(await api.getUnacknowledgedAlertCount()).toBe(0);
  });
});
