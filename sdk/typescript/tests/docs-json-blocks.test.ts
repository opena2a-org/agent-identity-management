import { describe, it, expect, beforeAll } from 'vitest';
import { createHash } from 'crypto';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every fenced code block the README and the docs tag `json` parses as JSON.
 *
 * The README and the pages under docs/ show request and response bodies in
 * blocks tagged json, and a reader pastes them into curl or a client. A
 * trailing comma, a comment or an `...` elision in one reaches that reader as
 * a parse error.
 *
 * The test reads, without changing them, the root README.md and every tracked
 * Markdown file under docs/. It takes every fenced block whose info string's
 * first word is exactly `json` and parses its text with JSON.parse. A block
 * with any other tag (jsonc, json5, text, none) is not read: that is how a page
 * says a body is a sketch and not something to paste.
 *
 * KNOWN_GAPS lists the json blocks that did not parse when this test was added,
 * each by its document and a short hash of the block's text (a line number
 * moves when the page is edited). A block that does not parse and is not listed
 * fails, naming the document, the block's first line and the parser's message.
 * A listed entry whose block now parses, or is no longer in the document,
 * fails too, so the list only shrinks.
 */

/** A json block that did not parse when this test was added. Remove the entry when its block is mended or retagged. */
interface Gap {
  file: string;
  /** The first 12 hex digits of the SHA-256 of the block's text, as blockHash computes it. */
  hash: string;
}

/** The json blocks to mend, each with its block's first line as a comment. */
const KNOWN_GAPS: readonly Gap[] = [
  // POST /api/v1/agents/agent_123/verify-capability
  { file: 'docs/guides/API_ENDPOINT_SUMMARY.md', hash: 'bfad2f4958bd' },
  // // ❌ WRONG - no OAuth tokens at root
  { file: 'docs/troubleshooting/authentication.md', hash: '82aacb890614' },
  // {
  { file: 'docs/troubleshooting/README.md', hash: '331ba7995b08' },
];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');

interface JsonBlock {
  file: string;
  /** 1-based line of the block's first code line in the document, for messages only. */
  line: number;
  /** The block's text, with the fence's indent taken off each line. */
  text: string;
}

/** The fenced code blocks of `markdown` whose info string's first word is exactly `json`. */
function jsonBlocks(file: string, markdown: string): JsonBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: JsonBlock[] = [];
  let open: { char: string; length: number; indent: number; tag: string; start: number } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (open) {
      const close = line.match(/^(\s*)(`{3,}|~{3,})\s*$/);
      if (close && close[2][0] === open.char && close[2].length >= open.length) {
        if (open.tag === 'json') {
          const indent = open.indent;
          const text = lines
            .slice(open.start + 1, i)
            .map((l) => (l.slice(0, indent).trim() === '' ? l.slice(indent) : l))
            .join('\n');
          blocks.push({ file, line: open.start + 2, text });
        }
        open = null;
      }
      continue;
    }
    const fence = line.match(/^(\s*)(`{3,}|~{3,})\s*([^\s{]*)/);
    if (fence && !(fence[2][0] === '`' && fence[3].includes('`'))) {
      open = { char: fence[2][0], length: fence[2].length, indent: fence[1].length, tag: fence[3], start: i };
    }
  }
  return blocks;
}

function blockHash(text: string): string {
  return createHash('sha256').update(text, 'utf8').digest('hex').slice(0, 12);
}

function firstLine(text: string): string {
  return text.split('\n').find((l) => l.trim() !== '')?.trim() ?? '(empty block)';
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

interface Broken extends JsonBlock {
  hash: string;
  reason: string;
}

function brokenBlocks(blocks: readonly JsonBlock[]): Broken[] {
  const broken: Broken[] = [];
  for (const b of blocks) {
    const reason = parseError(b.text);
    if (reason !== null) broken.push({ ...b, hash: blockHash(b.text), reason });
  }
  return broken;
}

const gapKey = (g: { file: string; hash: string }) => `${g.file} ${g.hash}`;

function describeBroken(b: Broken): string {
  return `${b.file}:${b.line} json block starting \`${firstLine(b.text)}\` (hash ${b.hash}) does not parse: ${b.reason}`;
}

/** The broken blocks the list does not name, and the list's entries whose block parses now or is gone. */
function compareWithList(
  blocks: readonly JsonBlock[],
  list: readonly Gap[]
): { unlisted: string[]; mended: string[] } {
  const broken = brokenBlocks(blocks);
  const listed = new Set(list.map(gapKey));
  const present = new Set(blocks.map((b) => gapKey({ file: b.file, hash: blockHash(b.text) })));
  const stillBroken = new Set(broken.map(gapKey));
  return {
    unlisted: broken.filter((b) => !listed.has(gapKey(b))).map(describeBroken),
    mended: list
      .filter((g) => !stillBroken.has(gapKey(g)))
      .map((g) =>
        present.has(gapKey(g))
          ? `${g.file} ${g.hash}: the block parses now`
          : `${g.file} ${g.hash}: no json block with this hash is in the document`
      ),
  };
}

function trackedDocuments(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'README.md', 'docs'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p === 'README.md' || (p.startsWith('docs/') && p.endsWith('.md')))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

describe('the json block checker', () => {
  const md = (body: string, tag = 'json') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${body}\n\`\`\`\n`;

  it('reads only blocks tagged exactly json, with their line and their indent taken off', () => {
    const doc =
      md('{"a": 1}') +
      md('{"b": 2,}', 'jsonc') +
      md('{"c": 3}', 'json5') +
      md('not json', 'text') +
      md('no tag', '') +
      md('{"d": 4}', 'JSON') +
      md('{"e": 5}', 'json title="x"') +
      '\n- a list item\n\n  ```json\n  {\n    "f": 6\n  }\n  ```\n' +
      '\n````markdown\n```json\n{ nested, }\n```\n````\n' +
      '\n~~~json\n[1, 2]\n~~~\n';
    expect(jsonBlocks('made-up.md', doc).map((b) => `${b.line} ${b.text}`)).toEqual([
      '6 {"a": 1}',
      '48 {"e": 5}',
      '54 {\n  "f": 6\n}',
      '66 [1, 2]',
    ]);
  });

  it('reports a block that does not parse with its document, first line and the parser message', () => {
    const doc = md('{\n  "a": 1, // a comment\n  "b": [1, 2, ...]\n}') + md('{"ok": true}');
    const broken = brokenBlocks(jsonBlocks('made-up.md', doc));
    expect(broken).toHaveLength(1);
    expect(broken[0].hash).toBe(blockHash('{\n  "a": 1, // a comment\n  "b": [1, 2, ...]\n}'));
    expect(broken[0].hash).toMatch(/^[0-9a-f]{12}$/);
    const message = describeBroken(broken[0]);
    expect(message).toContain('made-up.md:6');
    expect(message).toContain('`{`');
    expect(message).toContain(broken[0].reason);
    expect(broken[0].reason).toBe(parseError('{\n  "a": 1, // a comment\n  "b": [1, 2, ...]\n}'));
  });

  it('tolerates a listed gap, and reports an unlisted one, a listed one that parses and a listed one that is gone', () => {
    const doc = md('{"listed": 1,}') + md('{"unlisted": 2,}') + md('{"fine": 3}');
    const blocks = jsonBlocks('made-up.md', doc);
    const list: Gap[] = [
      { file: 'made-up.md', hash: blockHash('{"listed": 1,}') },
      { file: 'made-up.md', hash: blockHash('{"fine": 3}') },
      { file: 'made-up.md', hash: 'aaaaaaaaaaaa' },
      { file: 'other.md', hash: blockHash('{"listed": 1,}') },
    ];
    const { unlisted, mended } = compareWithList(blocks, list);
    expect(unlisted).toHaveLength(1);
    expect(unlisted[0]).toContain('made-up.md:13 json block starting `{"unlisted": 2,}`');
    expect(mended).toEqual([
      `made-up.md ${blockHash('{"fine": 3}')}: the block parses now`,
      'made-up.md aaaaaaaaaaaa: no json block with this hash is in the document',
      `other.md ${blockHash('{"listed": 1,}')}: no json block with this hash is in the document`,
    ]);
  });
});

describe('every json block in the README and docs parses as JSON', () => {
  const blocks: JsonBlock[] = [];

  beforeAll(() => {
    for (const file of trackedDocuments()) {
      blocks.push(...jsonBlocks(file, readFileSync(join(REPO_ROOT, file), 'utf8')));
    }
  });

  it('finds json blocks to read', () => {
    expect(blocks.length).toBeGreaterThan(0);
  });

  it('has no json block that does not parse beyond KNOWN_GAPS', () => {
    expect(compareWithList(blocks, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only blocks that are still in their document and still do not parse', () => {
    const { mended } = compareWithList(blocks, KNOWN_GAPS);
    expect(mended, 'remove these entries from KNOWN_GAPS').toEqual([]);
  });
});
