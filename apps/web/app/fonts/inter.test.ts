// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import { createHash } from "node:crypto";
import { cpSync, existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

// inter.css, the font files beside it and SOURCE.md say the same thing: every file a
// face names is there, every font file there is named by one face, and each file is
// byte for byte the one SOURCE.md records, which is the one the package shipped.

// What is wrong in a folder of fonts; empty when the three agree.
function problems(dir: string): string[] {
  const found: string[] = [];
  const css = readFileSync(join(dir, "inter.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  const urls = [...css.matchAll(/url\(\s*(["']?)(.*?)\1\s*\)/g)].map((match) => match[2]);
  const fonts = readdirSync(dir).filter((entry) => entry.endsWith(".woff2"));

  const named = new Map<string, number>();
  for (const url of urls) {
    // A face names a file of this folder: "./name" and nothing above or outside it.
    const name = /^\.\/([^/\\?#]+)$/.exec(url)?.[1];
    if (!name) found.push(`${url}: not a file beside inter.css`);
    else if (!existsSync(join(dir, name))) found.push(`${name}: named by inter.css and absent`);
    else named.set(name, (named.get(name) ?? 0) + 1);
  }
  for (const font of fonts) {
    const count = named.get(font) ?? 0;
    if (count !== 1) found.push(`${font}: named by ${count} url() of inter.css`);
  }

  // SOURCE.md: one table row a file, "| `name` | bytes | `sha256` |".
  const recorded = new Map(
    [...readFileSync(join(dir, "SOURCE.md"), "utf8").matchAll(/^\| `([^`]+\.woff2)` \| (\d+) \| `([0-9a-f]{64})` \|$/gm)].map(
      (row) => [row[1], { bytes: Number(row[2]), sha256: row[3] }] as const,
    ),
  );
  for (const font of fonts) {
    const row = recorded.get(font);
    const bytes = readFileSync(join(dir, font));
    if (!row) found.push(`${font}: not in SOURCE.md`);
    else if (createHash("sha256").update(bytes).digest("hex") !== row.sha256) found.push(`${font}: sha256 differs from SOURCE.md`);
    else if (bytes.length !== row.bytes) found.push(`${font}: size differs from SOURCE.md`);
  }
  for (const name of recorded.keys()) {
    if (!fonts.includes(name)) found.push(`${name}: in SOURCE.md and absent`);
  }
  return found.sort();
}

describe("the Inter files", () => {
  let copy: string | undefined;

  // A copy of this folder under the temporary folder, to plant a fault in.
  function copied(): string {
    copy = mkdtempSync(join(tmpdir(), "inter-fonts-"));
    cpSync(__dirname, copy, { recursive: true });
    return copy;
  }

  afterEach(() => {
    if (copy) rmSync(copy, { recursive: true, force: true });
    copy = undefined;
  });

  it("are the eight the stylesheet names, each with the sha256 SOURCE.md records", () => {
    expect(readdirSync(__dirname).filter((entry) => entry.endsWith(".woff2"))).toHaveLength(8);
    expect(problems(__dirname)).toEqual([]);
  });

  it("travel with their licence", () => {
    expect(readFileSync(join(__dirname, "LICENSE.txt"), "utf8")).toContain("SIL OPEN FONT LICENSE Version 1.1");
  });

  it("are reported when one byte of a file changes", () => {
    const dir = copied();
    expect(problems(dir)).toEqual([]);

    const file = join(dir, "inter-latin-wght-normal.woff2");
    const bytes = readFileSync(file);
    bytes[bytes.length - 1] ^= 0x01;
    writeFileSync(file, bytes);

    expect(problems(dir)).toEqual(["inter-latin-wght-normal.woff2: sha256 differs from SOURCE.md"]);
  });

  it("are reported when a face names an absent file, and when a font file is named by no face", () => {
    const dir = copied();
    rmSync(join(dir, "inter-greek-wght-normal.woff2"));
    writeFileSync(join(dir, "inter-extra-opsz-normal.woff2"), "not a font");

    expect(problems(dir)).toEqual([
      "inter-extra-opsz-normal.woff2: named by 0 url() of inter.css",
      "inter-extra-opsz-normal.woff2: not in SOURCE.md",
      "inter-greek-wght-normal.woff2: in SOURCE.md and absent",
      "inter-greek-wght-normal.woff2: named by inter.css and absent",
    ]);
  });
});
