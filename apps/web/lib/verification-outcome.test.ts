import { describe, expect, it } from "vitest";
import { enforcementModeLabel, isAllowedWithWarning } from "./verification-outcome";

describe("the outcome of a verification", () => {
  it.each([
    ["success", true, true],
    ["approved", true, true],
    ["auto-approved", true, true],
    ["success", false, false],
    ["success", undefined, false],
    // Denied or expired after the action was let through.
    ["failed", true, false],
    ["expired", true, false],
  ])("status %s with the flag %s is a warning: %s", (status, allowedWithWarning, expected) => {
    expect(isAllowedWithWarning({ status, allowedWithWarning })).toBe(expected);
  });

  it("names the enforcement mode only when it was recorded", () => {
    expect(enforcementModeLabel("monitoring")).toBe("Monitoring mode");
    expect(enforcementModeLabel("strict")).toBe("Strict mode");
    expect(enforcementModeLabel("")).toBeNull();
    expect(enforcementModeLabel(undefined)).toBeNull();
  });
});
