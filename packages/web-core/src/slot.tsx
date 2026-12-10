import type * as React from "react";

import type { SlotName, SlotProps, WebExtension } from "./extension";

/**
 * A named place of the dashboard, filled by the extensions of a list.
 *
 * For each extension of the list, in order, that has a component for the name,
 * the slot renders that component with the slot's props and nothing else. With
 * none it returns null, which adds no node to the page.
 *
 * The name's form and its being unique in the list are rules of the type's
 * comment, not checks. Two extensions of one name both render: the key of each
 * is its place in the list.
 */
export function Slot(props: {
  name: SlotName;
  extensions: readonly WebExtension[];
  slotProps?: SlotProps;
}): React.ReactElement | null {
  const filled: React.ReactElement[] = [];
  props.extensions.forEach((extension, place) => {
    const Component = extension.slots?.[props.name];
    if (Component) filled.push(<Component key={place} {...props.slotProps} />);
  });
  if (filled.length === 0) return null;
  return <>{filled}</>;
}
