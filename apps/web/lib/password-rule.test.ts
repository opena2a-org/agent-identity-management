import { describe, expect, it } from "vitest";
import { MIN_PASSWORD_LENGTH, hasMinimumPasswordLength } from "@/lib/password-rule";

describe("the minimum length of a new password", () => {
  it("is the twelve characters the server asks for", () => {
    expect(MIN_PASSWORD_LENGTH).toBe(12);
  });

  it("refuses eleven characters and accepts twelve", () => {
    expect(hasMinimumPasswordLength("Fixture-1ab")).toBe(false);
    expect(hasMinimumPasswordLength("Fixture-1abc")).toBe(true);
  });

  it("counts a character of two UTF-16 units once", () => {
    const eleven = "Fixture-1a\u{1F600}";
    expect(eleven.length).toBe(12);
    expect(hasMinimumPasswordLength(eleven)).toBe(false);
    expect(hasMinimumPasswordLength(eleven + "b")).toBe(true);
  });
});
