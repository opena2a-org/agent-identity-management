// The web extension point: what an extension is, and the list the application
// renders from. The source of this package is public. The "private" flag of its
// package.json only keeps it from being published to a registry.
//
// Another package imports this file as "@aim/web-core/extension" and the slot
// as "@aim/web-core/slot". There is no build step: the application that imports
// the package compiles it.
import type { ComponentType } from "react";

/** The places the dashboard layout offers. */
export type SlotName = "dashboard.before-content" | "dashboard.after-content";

/** What a slot's component is given. */
export interface SlotProps {
  /** The signed-in user's role as the layout knows it; undefined until it is known. */
  role?: "admin" | "manager" | "member" | "viewer";
}

export interface WebExtension {
  /** Lower-case letters, digits and hyphens. Unique in the list. */
  name: string;
  slots?: Partial<Record<SlotName, ComponentType<SlotProps>>>;
}

/** The list the application renders from. It is empty in this repository. */
export const extensions: readonly WebExtension[] = [];
