import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

import { extensions } from "./extension";
import type { SlotName, SlotProps, WebExtension } from "./extension";
import { Slot } from "./slot";

// Half of this file is held by the type check (`npm run type-check`), which
// reads it: the sample must satisfy the type, and each `@ts-expect-error`
// comment fails the type check when the line under it stops being an error.
// The other half is held by the test run (`npm test`), which renders a slot to
// markup. No outside service, no database and no browser is used.

const SAMPLE_LINE = "A line from the sample extension.";

function SampleLine() {
  return <p>{SAMPLE_LINE}</p>;
}

/** The sample: an extension that fills one slot with one fixed line. */
const sample = {
  name: "sample",
  slots: { "dashboard.before-content": SampleLine },
} satisfies WebExtension;

/** A component that renders the role it is given. */
function RoleLine(props: SlotProps) {
  return <p>{`role: ${props.role ?? "not known"}`}</p>;
}

/** An extension that fills `slot` with one line of `text`. */
function lineExtension(name: string, slot: SlotName, text: string): WebExtension {
  return { name, slots: { [slot]: () => <p>{text}</p> } };
}

/** The markup of a wrapper around one slot. */
function wrapped(name: SlotName, list: readonly WebExtension[], slotProps?: SlotProps): string {
  return renderToStaticMarkup(
    <div id="wrapper">
      <Slot name={name} extensions={list} slotProps={slotProps} />
    </div>,
  );
}

const EMPTY_WRAPPER = '<div id="wrapper"></div>';

describe("the web extension's type", () => {
  it("is satisfied by the sample", () => {
    const list: readonly WebExtension[] = [sample];
    expect(list[0].name).toBe("sample");
    expect(sample.name).toMatch(/^[a-z0-9-]+$/);
    expect(Object.keys(sample.slots)).toEqual(["dashboard.before-content"]);
  });

  it("refuses a slot name outside the two", () => {
    const refused: WebExtension = {
      name: "refused",
      slots: {
        // @ts-expect-error "dashboard.sidebar" is not a SlotName.
        "dashboard.sidebar": SampleLine,
      },
    };
    // Past the type, no slot the layout names shows the component.
    expect(wrapped("dashboard.before-content", [refused])).toBe(EMPTY_WRAPPER);
    expect(wrapped("dashboard.after-content", [refused])).toBe(EMPTY_WRAPPER);
  });

  it("refuses a component that wants a prop the slot's props do not have", () => {
    function OrganisationLine(props: { organisation: string }) {
      return <p>{props.organisation}</p>;
    }
    const refused: WebExtension = {
      name: "refused",
      slots: {
        // @ts-expect-error SlotProps has no `organisation`.
        "dashboard.before-content": OrganisationLine,
      },
    };
    // Past the type, the slot still hands the component nothing but its own props.
    expect(wrapped("dashboard.before-content", [refused], { role: "admin" })).toBe('<div id="wrapper"><p></p></div>');
  });

  it("refuses a role outside the four", () => {
    const refused: SlotProps = {
      // @ts-expect-error "owner" is not one of the four roles.
      role: "owner",
    };
    // The role is a rule of the type, not a check: the slot hands on what it is given.
    expect(
      wrapped("dashboard.before-content", [{ name: "role", slots: { "dashboard.before-content": RoleLine } }], refused),
    ).toBe('<div id="wrapper"><p>role: owner</p></div>');
  });
});

describe("the list the package exports", () => {
  it("is empty", () => {
    expect(extensions).toEqual([]);
    expect(extensions).toHaveLength(0);
  });
});

describe("a slot", () => {
  it("returns null for an empty list, and the markup of a wrapper around it is the wrapper alone", () => {
    for (const name of ["dashboard.before-content", "dashboard.after-content"] as const) {
      expect(Slot({ name, extensions })).toBeNull();
      expect(Slot({ name, extensions: [], slotProps: { role: "admin" } })).toBeNull();
      expect(wrapped(name, extensions)).toBe(EMPTY_WRAPPER);
    }
  });

  it("renders the sample's fixed line in the slot the sample fills, and nothing in the other", () => {
    expect(wrapped("dashboard.before-content", [sample])).toBe(`<div id="wrapper"><p>${SAMPLE_LINE}</p></div>`);
    expect(Slot({ name: "dashboard.after-content", extensions: [sample] })).toBeNull();
    expect(wrapped("dashboard.after-content", [sample])).toBe(EMPTY_WRAPPER);
  });

  it("hands its props to the component: a role given is the role rendered", () => {
    const list: readonly WebExtension[] = [{ name: "role", slots: { "dashboard.after-content": RoleLine } }];
    for (const role of ["admin", "manager", "member", "viewer"] as const) {
      expect(wrapped("dashboard.after-content", list, { role })).toBe(`<div id="wrapper"><p>role: ${role}</p></div>`);
    }
    expect(wrapped("dashboard.after-content", list, {})).toBe('<div id="wrapper"><p>role: not known</p></div>');
    expect(wrapped("dashboard.after-content", list)).toBe('<div id="wrapper"><p>role: not known</p></div>');
  });

  it("renders two extensions that fill one slot in the order of the list", () => {
    const first = lineExtension("first", "dashboard.before-content", "first");
    const second = lineExtension("second", "dashboard.before-content", "second");
    const elsewhere = lineExtension("elsewhere", "dashboard.after-content", "elsewhere");

    expect(wrapped("dashboard.before-content", [first, elsewhere, second])).toBe(
      '<div id="wrapper"><p>first</p><p>second</p></div>',
    );
    expect(wrapped("dashboard.before-content", [second, first])).toBe(
      '<div id="wrapper"><p>second</p><p>first</p></div>',
    );

    // Unique names are a rule of the type's comment, not a check: two of one name both render.
    const twin = lineExtension("first", "dashboard.before-content", "twin");
    expect(wrapped("dashboard.before-content", [first, twin])).toBe('<div id="wrapper"><p>first</p><p>twin</p></div>');
  });
});
