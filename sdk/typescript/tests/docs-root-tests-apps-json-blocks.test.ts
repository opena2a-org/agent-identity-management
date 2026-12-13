import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every fenced code block tagged `json` in the Markdown at the repository's
 * root (all but README.md) and in the Markdown under tests/ and apps/ parses
 * as JSON.
 *
 * tests/docs-json-blocks.test.ts does this for README.md and docs/, and
 * tests/examples-md-json-blocks.test.ts for the examples, SDK and
 * infrastructure Markdown. This test carries the latter's rules to the pages a
 * contributor or an operator copies from next: CONTRIBUTING.md, HARDENING.md,
 * tests/README.md and the Markdown under apps/. None of those tests exports a
 * helper (and importing a test file would run its tests a second time), so
 * their rules are repeated here as they stand:
 *
 * - Pages (from tests/root-markdown-http-routes.test.ts,
 *   tests/docs-root-tests-apps-shell-syntax.test.ts and
 *   tests/docs-root-tests-apps-compose-names.test.ts): the tracked Markdown at
 *   the root other than README.md and under tests/ and apps/, node_modules and
 *   build output left out.
 * - Blocks (from tests/examples-md-json-blocks.test.ts): fenced code blocks
 *   (``` or ~~~) opened with at most three spaces of indent, closed by a fence
 *   of the same character and at least the same length.
 * - Which blocks count, and what is allowed inside one (from
 *   tests/examples-md-json-blocks.test.ts): a block whose info string's first
 *   word is exactly `json` is read; any other tag (jsonc, json5, JSON, text,
 *   none) is not, since that is how a page says a body is a sketch. A json
 *   block's text is given to JSON.parse as written: a comment, a trailing
 *   comma, a placeholder or an `...` elision is not excused, and such a block
 *   fails.
 *
 * KNOWN_GAPS lists the json blocks that did not parse when this test was
 * added, by file and the line their opening fence stands on, with the parse
 * error in a few words (the words are for the reader; only file and line are
 * matched). An unlisted failure fails, naming its file and line, and so does a
 * listed block that parses now or is gone, so the list only shrinks. Nothing
 * is written to disk and no page is changed.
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
 * When this test was added, both json blocks it reads (in
 * apps/backend/internal/goalsource/file/README.md) parsed, so none is listed.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

interface Block {
  file: string;
  /** Line (1-based) the block's opening fence stands on. */
  line: number;
  text: string;
}

/** The tracked Markdown files this test reads. */
function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter(
      (p) =>
        /\.(md|markdown|mdx)$/i.test(p) &&
        p !== 'README.md' &&
        (!p.includes('/') || /^(?:tests|apps)\//.test(p)) &&
        !LEFT_OUT_DIR.test(p),
    )
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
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
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) break;
      body.push(lines[i]);
      i++;
    }
    i++;
    if (tag === 'json') blocks.push({ file, line: start + 1, text: body.join('\n') });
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
function compareWithList(blocks: readonly Block[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const failing = new Map<string, string>();
  for (const b of blocks) {
    const err = parseError(b.text);
    if (err !== null) failing.set(key(b.file, b.line), err);
  }
  const present = new Set(blocks.map((b) => key(b.file, b.line)));
  const listed = new Set(list.map((g) => key(g.file, g.line)));
  return {
    unlisted: [...failing].filter(([k]) => !listed.has(k)).map(([k, m]) => `${k} json block does not parse: ${m}`),
    mended: [...listed]
      .filter((k) => !failing.has(k))
      .map((k) => (present.has(k) ? `${k}: the block parses now` : `${k}: no json block opens on this line`)),
  };
}

describe('the root, tests and apps json block checker', () => {
  const md = (body: string, tag = 'json') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${body}\n\`\`\`\n`;

  it('reads only blocks tagged exactly json, by the line their fence opens on', () => {
    const doc =
      md('{"a": 1}') +
      md('{"b": 2,}', 'jsonc') +
      md('{"c": 3}', 'json5') +
      md('not json', 'text') +
      md('no tag', '') +
      md('{"d": 4}', 'JSON') +
      md('{"e": 5}', 'json title="x"') +
      '\n````markdown\n```json\n{ nested, }\n```\n````\n' +
      '\n~~~json\n[1, 2]\n~~~\n';
    expect(jsonBlocks('made-up.md', doc).map((b) => `${b.line} ${b.text}`)).toEqual([
      '5 {"a": 1}',
      '47 {"e": 5}',
      '57 [1, 2]',
    ]);
  });

  it('reports a broken block in a made-up page by file and line, and passes a good one', () => {
    const doc = md('{"ok": true}') + md('{\n  "a": 1, // a comment\n  "b": [1, 2, ...]\n}');
    const { unlisted, mended } = compareWithList(jsonBlocks('made-up.md', doc), []);
    expect(unlisted).toHaveLength(1);
    expect(unlisted[0]).toMatch(/^made-up\.md:12 json block does not parse: \S/);
    expect(mended).toEqual([]);
  });

  it('does not excuse a placeholder in a json block', () => {
    const { unlisted } = compareWithList(jsonBlocks('made-up.md', md('{"agent_id": <agent-id>}')), []);
    expect(unlisted).toHaveLength(1);
    expect(unlisted[0]).toMatch(/^made-up\.md:5 json block does not parse: /);
  });

  it('tolerates a listed gap, and reports a listed one that parses and a listed one that is gone', () => {
    const doc = md('{"listed": 1,}') + md('{"fine": 2}');
    const blocks = jsonBlocks('made-up.md', doc);
    const list: Gap[] = [
      { file: 'made-up.md', line: 5, error: 'trailing comma' },
      { file: 'made-up.md', line: 12, error: 'trailing comma' },
      { file: 'made-up.md', line: 40, error: 'trailing comma' },
    ];
    expect(compareWithList(blocks, list)).toEqual({
      unlisted: [],
      mended: ['made-up.md:12: the block parses now', 'made-up.md:40: no json block opens on this line'],
    });
  });
});

describe('every json block in the root, tests and apps Markdown parses as JSON', () => {
  const files = documents();
  const blocks = files.flatMap((f) => jsonBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8')));

  it('reads the root, tests and apps Markdown', () => {
    expect(files.length).toBeGreaterThan(0);
    for (const doc of ['CONTRIBUTING.md', 'HARDENING.md', 'tests/README.md']) expect(files).toContain(doc);
    expect(files.some((f) => f.startsWith('apps/'))).toBe(true);
    expect(files).not.toContain('README.md');
    expect(files.filter((f) => LEFT_OUT_DIR.test(f) || f.split('/').includes('node_modules'))).toEqual([]);
    console.log(`${files.length} Markdown files read, ${blocks.length} json blocks examined, ${KNOWN_GAPS.length} gaps listed`);
  });

  it('the gap list names each block once, each with its error', () => {
    const keys = KNOWN_GAPS.map((g) => key(g.file, g.line));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.error.length, key(g.file, g.line)).toBeGreaterThan(0);
  });

  it('has no json block that does not parse beyond KNOWN_GAPS', () => {
    expect(compareWithList(blocks, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only blocks that are still there and still do not parse', () => {
    expect(compareWithList(blocks, KNOWN_GAPS).mended, 'remove these entries from KNOWN_GAPS').toEqual([]);
  });
});
