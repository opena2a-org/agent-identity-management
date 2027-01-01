// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, relative } from "node:path";

// The dashboard's fonts are files of this repository (app/fonts/), served by the app.
// next/font/google downloads a font while the build runs, so a build with no outside
// network fails and every other build calls a third party. No file of the dashboard
// names that module or a Google Fonts host. Root-level on purpose: it walks the whole
// app, stylesheets and configuration included.
const FETCHED_FONT = ["next/font/google", "fonts.googleapis.com", "fonts.gstatic.com"];

// Left out: installed packages, dot folders (the build's output is one), and test
// files, which name these strings to mock or to forbid them.
const TEST_FILE = /\.(test|spec)\.[cm]?[jt]sx?$/;

// The files the scan reads under dir, as paths from it.
function scanned(dir: string, folder = dir, out: string[] = []): string[] {
  for (const entry of readdirSync(folder)) {
    if (entry === "node_modules" || entry.startsWith(".")) continue;
    const path = join(folder, entry);
    if (statSync(path).isDirectory()) scanned(dir, path, out);
    else if (!TEST_FILE.test(entry)) out.push(relative(dir, path));
  }
  return out;
}

// The files under dir that name a fetched font, each with what it names.
function fetchedFonts(dir: string): string[] {
  return scanned(dir)
    .flatMap((file) => {
      const text = readFileSync(join(dir, file), "latin1");
      return FETCHED_FONT.filter((name) => text.includes(name)).map((name) => `${file}: ${name}`);
    })
    .sort();
}

describe("the dashboard's fonts", () => {
  let planted: string | undefined;

  afterEach(() => {
    if (planted) rmSync(planted, { recursive: true, force: true });
    planted = undefined;
  });

  it("are found by the scan in a source file, a stylesheet and a configuration file, and not in a test or an installed package", () => {
    planted = mkdtempSync(join(tmpdir(), "font-sources-"));
    mkdirSync(join(planted, "app"));
    mkdirSync(join(planted, "node_modules", "next"), { recursive: true });
    mkdirSync(join(planted, ".next"));
    writeFileSync(
      join(planted, "app", "layout.tsx"),
      'import { Inter } from "next/font/google";\nexport const inter = Inter({ subsets: ["latin"] });\n',
    );
    writeFileSync(join(planted, "app", "globals.css"), '@import url("https://fonts.googleapis.com/css2?family=Inter");\n');
    writeFileSync(join(planted, "next.config.ts"), 'export const fontHost = "https://fonts.gstatic.com";\n');
    writeFileSync(join(planted, "app", "page.tsx"), 'import localFont from "next/font/local";\nexport default localFont;\n');
    writeFileSync(join(planted, "app", "layout.test.tsx"), 'vi.mock("next/font/google", () => ({}));\n');
    writeFileSync(join(planted, "node_modules", "next", "font.js"), 'require("next/font/google");\n');
    writeFileSync(join(planted, ".next", "layout.css"), "/* fonts.gstatic.com */\n");

    expect(fetchedFonts(planted)).toEqual([
      "app/globals.css: fonts.googleapis.com",
      "app/layout.tsx: next/font/google",
      "next.config.ts: fonts.gstatic.com",
    ]);
  });

  it("are not fetched: no file of the dashboard names next/font/google or a Google Fonts host", () => {
    // Control: the walk reaches the root layout, the stylesheets and the configuration.
    expect(scanned(__dirname)).toEqual(
      expect.arrayContaining(["app/layout.tsx", "app/globals.css", "app/fonts/inter.css", "next.config.ts", "package.json"]),
    );

    expect(fetchedFonts(__dirname)).toEqual([]);
  });
});
