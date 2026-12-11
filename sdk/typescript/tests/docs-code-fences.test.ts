import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every code fence in README.md and the pages under docs/ is closed, carries a
 * known language tag, and a command block is not left without one.
 *
 * The other docs tests pick the blocks they read by the fence's language tag
 * (shell, json, python, typescript, java). A block whose tag is misspelt, a
 * command block with no tag, or a fence that is never closed is read by none
 * of them. This test guards their reach. It holds three things:
 *
 * 1. Every fence (``` or ~~~, three or more) that opens is closed in the same
 *    file by a line of the same fence character at least as long as the
 *    opening one, with nothing else on it. A longer fence may hold shorter
 *    ones.
 * 2. Every language tag (the first word of the opening fence's info string,
 *    compared in lower case) is in KNOWN_TAGS.
 * 3. A fence with no tag whose first non-blank line is plainly a command
 *    (it starts with `$ `, or with one of COMMAND_WORDS as a whole word) is a
 *    gap: the shell tests do not reach it. Untagged blocks that show output
 *    are left alone.
 *
 * KNOWN_GAPS lists the untagged command blocks and unclosed fences found when
 * this test was added, by file and the block's first line (never by line
 * number, so an unrelated edit to a page does not break the test). An
 * unlisted gap fails, and so does a listed gap that is gone, so the list only
 * shrinks.
 */

/** The tags the docs tests read, plus the other tags the pages use on purpose. */
const KNOWN_TAGS: ReadonlySet<string> = new Set([
  // Read by the shell tests.
  'bash',
  'sh',
  'shell',
  'zsh',
  // Read by the JSON tests.
  'json',
  'jsonc',
  // Read by the Python tests.
  'python',
  'py',
  'python3',
  'py3',
  // Read by the TypeScript / JavaScript tests.
  'typescript',
  'ts',
  'tsx',
  'javascript',
  'js',
  'mjs',
  'cjs',
  // Read by the Java tests.
  'java',
  // Used by the pages on purpose, read by no test today.
  'text',
  'yaml',
  'sql',
  'go',
  'http',
  'xml',
  'markdown',
  'conf',
  'kusto',
  'ruby',
  'dockerfile',
]);

/** First words that make an untagged block plainly a command. */
const COMMAND_WORDS = ['curl', 'pip', 'npm', 'npx', 'docker', 'git', 'go', 'make', 'mvn', 'aim-sdk'];

interface Gap {
  file: string;
  /** First non-blank line of the block's text (trimmed). */
  firstLine: string;
  kind: 'untagged-command' | 'unclosed';
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'docs/ux/contrast-2026-10-05.md',
    firstLine: 'npm --prefix apps/web run build',
    kind: 'untagged-command',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');

interface Fence {
  file: string;
  /** 1-based line of the opening fence, for messages only. */
  line: number;
  tag: string;
  firstLine: string;
  closed: boolean;
}

function markdownFiles(dir: string, rel: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir).sort()) {
    if (name === 'node_modules' || name === '.git') continue;
    const full = join(dir, name);
    const r = `${rel}/${name}`;
    if (statSync(full).isDirectory()) out.push(...markdownFiles(full, r));
    else if (name.endsWith('.md')) out.push(r);
  }
  return out;
}

function parseFences(file: string, markdown: string): Fence[] {
  const fences: Fence[] = [];
  const lines = markdown.split(/\r?\n/);
  let i = 0;
  while (i < lines.length) {
    const open = /^\s*(`{3,}|~{3,})(.*)$/.exec(lines[i]);
    // A backtick fence's info string may not hold a backtick (``` x ``` is inline code).
    if (!open || (open[1][0] === '`' && open[2].includes('`'))) {
      i++;
      continue;
    }
    const fence = open[1];
    const tag = (open[2].trim().split(/\s+/)[0] ?? '').toLowerCase();
    const start = i;
    const body: string[] = [];
    let closed = false;
    i++;
    while (i < lines.length) {
      const close = /^\s*(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) {
        closed = true;
        break;
      }
      body.push(lines[i]);
      i++;
    }
    i++;
    const firstLine = (body.find((l) => l.trim() !== '') ?? '').trim();
    fences.push({ file, line: start + 1, tag, firstLine, closed });
  }
  return fences;
}

function allFences(): Fence[] {
  const files = ['README.md', ...markdownFiles(join(REPO_ROOT, 'docs'), 'docs')];
  const out: Fence[] = [];
  for (const f of files) out.push(...parseFences(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  return out;
}

const COMMAND_RE = new RegExp(`^(\\$ |(${COMMAND_WORDS.map((w) => w.replace(/-/g, '\\-')).join('|')})(\\s|$))`);

function isCommand(firstLine: string): boolean {
  return COMMAND_RE.test(firstLine);
}

function gapsOf(fences: Fence[]): Gap[] {
  const gaps: Gap[] = [];
  for (const f of fences) {
    if (!f.closed) gaps.push({ file: f.file, firstLine: f.firstLine, kind: 'unclosed' });
    if (f.tag === '' && isCommand(f.firstLine)) {
      gaps.push({ file: f.file, firstLine: f.firstLine, kind: 'untagged-command' });
    }
  }
  return gaps;
}

const key = (g: Gap) => `${g.kind} :: ${g.file} :: ${g.firstLine}`;

describe('docs code fences are closed and carry a known language tag', () => {
  const fences = allFences();

  it('the walk finds code fences', () => {
    expect(fences.length).toBeGreaterThan(0);
  });

  it('every language tag is in the known list', () => {
    const unknown = fences
      .filter((f) => f.tag !== '' && !KNOWN_TAGS.has(f.tag))
      .map((f) => `${f.file}:${f.line}: unknown language tag "${f.tag}"`);
    expect(unknown, 'add the tag to KNOWN_TAGS if it is meant, or mend its spelling').toEqual([]);
  });

  it('every fence is closed and no command block is untagged, beyond the listed gaps', () => {
    const found = gapsOf(fences);
    const listed = new Set(KNOWN_GAPS.map(key));
    const foundKeys = new Set(found.map(key));
    const unlisted = found
      .filter((g) => !listed.has(key(g)))
      .map((g) => {
        const at = fences.find((f) => f.file === g.file && f.firstLine === g.firstLine);
        return `${g.file}:${at?.line ?? '?'}: ${g.kind}: ${g.firstLine}`;
      });
    expect(unlisted, 'close the fence, or tag the command block (bash, sh, ...)').toEqual([]);
    const gone = KNOWN_GAPS.filter((g) => !foundKeys.has(key(g))).map(key);
    expect(gone, 'these listed gaps are gone; remove them from KNOWN_GAPS').toEqual([]);
  });
});

describe('the fence reader itself', () => {
  const md = (s: string) => parseFences('x.md', s);

  it('reads the tag and the first line, closes on a matching fence', () => {
    const f = md('# T\n\n```Bash title="x"\n\n$ make up\n```\n');
    expect(f).toEqual([{ file: 'x.md', line: 3, tag: 'bash', firstLine: '$ make up', closed: true }]);
  });

  it('a longer fence holds shorter ones', () => {
    const f = md('````markdown\n```bash\nls\n```\n````\n');
    expect(f).toHaveLength(1);
    expect(f[0]).toMatchObject({ tag: 'markdown', closed: true, firstLine: '```bash' });
  });

  it('a fence of the other character or a shorter one does not close', () => {
    expect(md('~~~\ncurl x\n```\n')[0].closed).toBe(false);
    expect(md('````\ncurl x\n```\n')[0].closed).toBe(false);
    expect(md('```\ncurl x\n```` \n')[0].closed).toBe(true);
  });

  it('inline triple backticks are not a fence', () => {
    expect(md('Use ```code``` here.\n')).toEqual([]);
  });

  it('marks untagged command blocks as gaps, and leaves output alone', () => {
    const gaps = gapsOf(md('```\n$ ls\n```\n```\ngo build ./...\n```\n```\ngoing on\n```\n```\nAgent created:\n```\n```bash\ncurl x\n```\n'));
    expect(gaps.map((g) => g.firstLine)).toEqual(['$ ls', 'go build ./...']);
  });

  it('marks an unclosed fence as a gap', () => {
    expect(gapsOf(md('```text\nhello\n'))).toEqual([{ file: 'x.md', firstLine: 'hello', kind: 'unclosed' }]);
  });
});
