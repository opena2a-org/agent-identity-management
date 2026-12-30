import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, screen, cleanup, within } from "@testing-library/react";
import type { ReactNode } from "react";
import AgentDetailsPage from "./page";
import { api } from "@/lib/api";
import { decodeJwtPayload } from "@/lib/jwt-payload";

const searchParams = new URLSearchParams();
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), back: vi.fn() }),
  useSearchParams: () => searchParams,
}));
vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/components/auth-guard", () => ({ AuthGuard: ({ children }: { children: ReactNode }) => <>{children}</> }));
// Sections that fetch their own data; this test is about the activity timeline.
vi.mock("@/components/agents/mcp-server-selector", () => ({ MCPServerSelector: () => null }));
vi.mock("@/components/agents/mcp-server-list", () => ({ MCPServerList: () => null }));
vi.mock("@/components/agents/agent-capabilities", () => ({ AgentCapabilities: () => null }));
vi.mock("@/components/modals/register-agent-modal", () => ({ RegisterAgentModal: () => null }));
vi.mock("@/components/agent/violations-tab", () => ({ ViolationsTab: () => null }));
vi.mock("@/components/agent/key-vault-tab", () => ({ KeyVaultTab: () => null }));
vi.mock("@/components/agent/api-keys-tab", () => ({ APIKeysTab: () => null }));
vi.mock("@/components/agent/trust-score-breakdown", () => ({ TrustScoreBreakdown: () => null }));
vi.mock("@/components/agent/drift-score-card", () => ({ DriftScoreCard: () => null }));
vi.mock("@/components/agent/tags-tab", () => ({ AgentTagsTab: () => null }));
vi.mock("@/lib/jwt-payload", () => ({ decodeJwtPayload: vi.fn() }));
vi.mock("@/lib/api", () => ({
  api: {
    getToken: vi.fn(() => "token"),
    getAgent: vi.fn(),
    getTrustScoreBreakdown: vi.fn(),
    listAgents: vi.fn(),
    listMCPServers: vi.fn(),
    getRecentVerificationEvents: vi.fn(),
    getSingleAgentActivity: vi.fn(),
    getDetectionStatus: vi.fn(),
    getAgentAlerts: vi.fn(),
    getAgentTrustScoreHistory: vi.fn(),
    getAgentMCPServers: vi.fn(),
  },
}));

const AGENT_ID = "6f1c2a52-9a1e-4c39-9d0c-2b3f5f4c7a10";
// A declared purpose holding markup, format verbs and a template expression.
const PLANTED = '<script>steal("p")</script><img src=x onerror=steal(1)> %s %n {0} ${jndi:x}';

const mocked = api as unknown as Record<string, ReturnType<typeof vi.fn>>;

function activityRow(metadata: Record<string, unknown>, id = "a1") {
  return {
    id,
    action: "db:read",
    resourceType: "agent_action",
    resourceId: AGENT_ID,
    timestamp: "2026-12-27T10:00:00Z",
    details: "",
    metadata,
  };
}

function mockAgentPage(activities: unknown[]) {
  mocked.getAgent.mockResolvedValue({
    id: AGENT_ID,
    organizationId: "org-1",
    name: "orders-agent",
    displayName: "Orders agent",
    description: "",
    agentType: "ai_agent",
    status: "verified",
    version: "1.0.0",
    trustScore: 0.8,
    talksTo: [],
    capabilities: [],
    createdAt: "2026-09-01T00:00:00Z",
    updatedAt: "2026-09-01T00:00:00Z",
  });
  mocked.getTrustScoreBreakdown.mockRejectedValue(new Error("not needed"));
  mocked.listAgents.mockResolvedValue({ agents: [] });
  mocked.listMCPServers.mockResolvedValue({ mcpServers: [] });
  mocked.getRecentVerificationEvents.mockResolvedValue({ events: [] });
  mocked.getSingleAgentActivity.mockResolvedValue({ activities, total: activities.length });
  mocked.getDetectionStatus.mockResolvedValue({ detectedMCPs: [] });
  mocked.getAgentAlerts.mockResolvedValue({ alerts: [] });
  mocked.getAgentTrustScoreHistory.mockResolvedValue({ history: [] });
  mocked.getAgentMCPServers.mockResolvedValue({ mcpServers: [] });
}

async function renderPage() {
  const view = render(<AgentDetailsPage params={Promise.resolve({ id: AGENT_ID })} />);
  await screen.findByText("Activity Timeline");
  return view;
}

describe("agent page activity timeline: declared purpose", () => {
  beforeEach(() => {
    vi.mocked(decodeJwtPayload).mockReturnValue({ role: "admin" });
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("shows a stored declared purpose as text, escaped, and says it is not verified", async () => {
    mockAgentPage([
      activityRow({ actionType: "db:read", resource: "orders", riskLevel: "low", autoApproved: true, declaredPurpose: PLANTED }),
    ]);
    const { container } = await renderPage();

    const line = await screen.findByTestId("declared-purpose");
    // The text is the purpose, character for character.
    expect(within(line).getByText(PLANTED)).toBeTruthy();
    expect(line.textContent).toContain("the agent's own statement, not verified by AIM");
    // None of it became markup: no element was made from it, and the HTML
    // carries it escaped.
    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("img[src='x']")).toBeNull();
    expect(line.innerHTML).toContain("&lt;script&gt;steal(\"p\")&lt;/script&gt;&lt;img src=x onerror=steal(1)&gt; %s %n {0} ${jndi:x}");
    expect(line.innerHTML).not.toContain("<script>");
  });

  it("shows no purpose line for a call that stored none", async () => {
    mockAgentPage([activityRow({ actionType: "db:read", resource: "orders", riskLevel: "low", autoApproved: true })]);
    await renderPage();
    await screen.findByText(/Resource: orders/);
    expect(screen.queryByTestId("declared-purpose")).toBeNull();
  });

  it("ignores a purpose member that is not text", async () => {
    mockAgentPage([
      activityRow({ actionType: "db:read", resource: "orders", riskLevel: "low", autoApproved: true, declaredPurpose: { __html: "<b>x</b>" } }),
    ]);
    await renderPage();
    await screen.findByText(/Resource: orders/);
    expect(screen.queryByTestId("declared-purpose")).toBeNull();
  });
});
