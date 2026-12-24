import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { ActivityTimeline } from "./activity-timeline";
import { api } from "@/lib/api";

vi.mock("@/lib/api", () => ({ api: { getAgentActivity: vi.fn() } }));

afterEach(cleanup);

it("labels an action that was allowed with a warning, with its mode, and counts it", async () => {
  const activity = { agentId: "agent-1", agentName: "travel-agent", timestamp: "2026-10-01T12:00:00Z" };
  vi.mocked(api.getAgentActivity).mockResolvedValue({
    activities: [
      { ...activity, id: "1", action: "Allowed with a warning", status: "warning", enforcementMode: "monitoring" },
      { ...activity, id: "2", action: "Verification passed", status: "success", enforcementMode: "strict" },
    ],
    summary: { totalActivities: 2, successCount: 1, warningCount: 1, failureCount: 0, successRate: 100 },
  });
  render(<ActivityTimeline />);

  const [warned, clean] = await screen.findAllByRole("link");
  expect(within(warned).getByText("Allowed with a warning")).toBeTruthy();
  expect(within(warned).getByText("Monitoring mode")).toBeTruthy();
  expect(within(warned).getByText("warning").className).toContain("text-warning-text");
  expect(within(clean).queryByText("Allowed with a warning")).toBeNull();
  expect(within(clean).getByText("Strict mode")).toBeTruthy();

  const tile = screen.getByText("Allowed with a warning", { selector: "dt" }).parentElement as HTMLElement;
  expect(within(tile).getByText("1")).toBeTruthy();
});
