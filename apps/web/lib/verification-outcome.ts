/** The label of an action that was let through although a check found a violation. */
export const ALLOWED_WITH_WARNING = "Allowed with a warning";

interface VerificationOutcome {
  status: string;
  allowedWithWarning?: boolean;
}

/**
 * Whether a verification is shown as "Allowed with a warning". The flag records the
 * decision; a verification that was denied or expired afterwards shows that instead.
 */
export function isAllowedWithWarning({ status, allowedWithWarning }: VerificationOutcome): boolean {
  return allowedWithWarning === true && ["success", "approved", "auto-approved"].includes(status);
}

/** The enforcement mode a verification was decided under; null when it was not recorded. */
export function enforcementModeLabel(mode?: string): string | null {
  if (mode === "monitoring") return "Monitoring mode";
  if (mode === "strict") return "Strict mode";
  return null;
}
