import { describe, it, expect } from "vitest";
import { execFileSync } from "child_process";
import { existsSync, readFileSync } from "fs";
import { join } from "path";

/**
 * Every fenced code block tagged `json` in the Markdown under examples/, sdk/
 * and infrastructure/ parses as JSON.
 *
 * tests/docs-json-blocks.test.ts does this for the root README and docs/. This
 * test carries it to the other ground a reader copies from: the examples'
 * READMEs, the SDK pages and the deployment pages. None of the tests it
 * follows exports a helper (and importing a test file would run its tests a
 * second time), so their rules are restated here:
 *
 * - Pages (from tests/outer-markdown-python.test.ts): every Markdown file git
 *   tracks, or would track, under the three folders, so ignored node_modules,
 *   build output and virtual environments are never read; a path through
 *   node_modules, dist, build, a virtual environment or a vendored folder is
 *   also left out by name.
 * - Blocks (from tests/outer-markdown-shell.test.ts and
 *   tests/outer-markdown-python.test.ts): fenced code blocks (``` or ~~~)
 *   opened with at most three spaces of indent, closed by a fence of the same
 *   character and at least the same length.
 * - Which blocks count, and what is allowed inside one (from
 *   tests/docs-json-blocks.test.ts): a block whose info string's first word is
 *   exactly `json` is read; any other tag (jsonc, json5, JSON, text, none) is
 *   not, since that is how a page says a body is a sketch. A json block's text
 *   is given to JSON.parse as written: a comment, a trailing comma, a
 *   placeholder or an `...` elision is not excused, and such a block fails.
 *
 * KNOWN_GAPS lists the json blocks that did not parse when this test was
 * added, by file and the line their opening fence stands on, with the parse
 * error in a few words (the words are for the reader; only file and line are
 * matched). An unlisted failure fails, naming its file and line, and so does a
 * listed block that parses now or is gone, so the list only shrinks.
 */

interface Gap {
  file: string;
  /** Line (1-based) the block's opening fence stands on. */
  line: number;
  /** The parse error, in a few words. */
  error: string;
}

/**
 * The json blocks to mend. Remove an entry when its block is mended or retagged.
 * When this test was added, all six json blocks it reads parsed, so none is listed.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, "..", "..", "..");
const FOLDERS = ["examples/", "sdk/", "infrastructure/"];
/** As tests/outer-markdown-python.test.ts leaves them out. */
const EXCLUDED_DIRS = new Set([
  "node_modules",
  "dist",
  "build",
  "out",
  "target",
  ".venv",
  "venv",
  "env",
  ".tox",
  "site-packages",
  "vendor",
  "third_party",
  "__pycache__",
]);

interface Block {
  file: string;
  /** Line (1-based) the block's opening fence stands on. */
  line: number;
  text: string;
}

function markdownPages(): string[] {
  return execFileSync(
    "git",
    ["ls-files", "-z", "--cached", "--others", "--exclude-standard"],
    {
      cwd: REPO_ROOT,
      maxBuffer: 256 * 1024 * 1024,
    },
  )
    .toString("utf8")
    .split("\0")
    .filter(
      (p) =>
        p.length > 0 &&
        FOLDERS.some((f) => p.startsWith(f)) &&
        /\.md$/i.test(p) &&
        !p
          .split("/")
          .slice(0, -1)
          .some((d) => EXCLUDED_DIRS.has(d)) &&
        existsSync(join(REPO_ROOT, p)),
    )
    .sort();
}

/** The fenced code blocks of `markdown` whose info string's first word is exactly `json`. */
function jsonBlocks(file: string, markdown: string): Block[] {
  const blocks: Block[] = [];
  const lines = markdown.split(/\r?\n/);
  let i = 0;
  while (i < lines.length) {
    const open = /^\s{0,3}(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(lines[i]);
    if (!open) {
      i++;
      continue;
    }
    const fence = open[1];
    const tag = open[2];
    const start = i;
    const body: string[] = [];
    i++;
    while (i < lines.length) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length)
        break;
      body.push(lines[i]);
      i++;
    }
    i++;
    if (tag === "json")
      blocks.push({ file, line: start + 1, text: body.join("\n") });
  }
  return blocks;
}

/** The parser's message for a block that does not parse, or null when it parses. */
function parseError(text: string): string | null {
  try {
    JSON.parse(text);
    return null;
  } catch (e) {
    return e instanceof Error ? e.message : String(e);
  }
}

const key = (file: string, line: number) => `${file}:${line}`;

/** The failing blocks the list does not name, and the list's entries whose block parses now or is gone. */
function compareWithList(
  blocks: readonly Block[],
  list: readonly Gap[],
): { unlisted: string[]; mended: string[] } {
  const failing = new Map<string, string>();
  for (const b of blocks) {
    const err = parseError(b.text);
    if (err !== null) failing.set(key(b.file, b.line), err);
  }
  const present = new Set(blocks.map((b) => key(b.file, b.line)));
  const listed = new Set(list.map((g) => key(g.file, g.line)));
  return {
    unlisted: [...failing]
      .filter(([k]) => !listed.has(k))
      .map(([k, m]) => `${k} json block does not parse: ${m}`),
    mended: [...listed]
      .filter((k) => !failing.has(k))
      .map((k) =>
        present.has(k)
          ? `${k}: the block parses now`
          : `${k}: no json block opens on this line`,
      ),
  };
}

describe("the json block checker", () => {
  const md = (body: string, tag = "json") =>
    `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${body}\n\`\`\`\n`;

  it("reads only blocks tagged exactly json, by the line their fence opens on", () => {
    const doc =
      md('{"a": 1}') +
      md('{"b": 2,}', "jsonc") +
      md('{"c": 3}', "json5") +
      md("not json", "text") +
      md("no tag", "") +
      md('{"d": 4}', "JSON") +
      md('{"e": 5}', 'json title="x"') +
      "\n````markdown\n```json\n{ nested, }\n```\n````\n" +
      "\n~~~json\n[1, 2]\n~~~\n";
    expect(
      jsonBlocks("made-up.md", doc).map((b) => `${b.line} ${b.text}`),
    ).toEqual(['5 {"a": 1}', '47 {"e": 5}', "57 [1, 2]"]);
  });

  it("reports a broken block in a made-up page by file and line, and passes a good one", () => {
    const doc =
      md('{"ok": true}') +
      md('{\n  "a": 1, // a comment\n  "b": [1, 2, ...]\n}');
    const { unlisted, mended } = compareWithList(
      jsonBlocks("made-up.md", doc),
      [],
    );
    expect(unlisted).toHaveLength(1);
    expect(unlisted[0]).toMatch(
      /^made-up\.md:12 json block does not parse: \S/,
    );
    expect(mended).toEqual([]);
  });

  it("tolerates a listed gap, and reports a listed one that parses and a listed one that is gone", () => {
    const doc = md('{"listed": 1,}') + md('{"fine": 2}');
    const blocks = jsonBlocks("made-up.md", doc);
    const list: Gap[] = [
      { file: "made-up.md", line: 5, error: "trailing comma" },
      { file: "made-up.md", line: 12, error: "trailing comma" },
      { file: "made-up.md", line: 40, error: "trailing comma" },
    ];
    expect(compareWithList(blocks, list)).toEqual({
      unlisted: [],
      mended: [
        "made-up.md:12: the block parses now",
        "made-up.md:40: no json block opens on this line",
      ],
    });
  });
});

describe("every json block in the examples, sdk and infrastructure Markdown parses as JSON", () => {
  const pages = markdownPages();
  const blocks = pages.flatMap((f) =>
    jsonBlocks(f, readFileSync(join(REPO_ROOT, f), "utf8")),
  );

  it("finds Markdown files and json blocks to read", () => {
    expect(pages.length).toBeGreaterThan(0);
    expect(blocks.length).toBeGreaterThan(0);
    console.log(
      `json blocks examined: ${blocks.length} in ${pages.length} pages; gaps listed: ${KNOWN_GAPS.length}`,
    );
  });

  it("the gap list names each block once", () => {
    const keys = KNOWN_GAPS.map((g) => key(g.file, g.line));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
  });

  it("has no json block that does not parse beyond KNOWN_GAPS", () => {
    expect(compareWithList(blocks, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it("lists in KNOWN_GAPS only blocks that are still there and still do not parse", () => {
    expect(
      compareWithList(blocks, KNOWN_GAPS).mended,
      "remove these entries from KNOWN_GAPS",
    ).toEqual([]);
  });
});
