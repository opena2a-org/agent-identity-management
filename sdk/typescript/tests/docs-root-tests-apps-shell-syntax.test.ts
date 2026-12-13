import { describe, it, expect } from 'vitest';
import { execFileSync, spawnSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every shell code block in the Markdown at the repository's root (all but
 * README.md) and in the Markdown under tests/ and apps/ is well-formed shell.
 *
 * tests/docs-shell-syntax.test.ts checks README.md and docs/, and
 * tests/outer-markdown-shell.test.ts the examples, SDK and infrastructure
 * Markdown. This test reads the pages a contributor or an operator copies
 * commands from next: CONTRIBUTING.md, HARDENING.md, tests/README.md and the
 * Markdown under apps/.
 *
 * Pages: the tracked Markdown at the root other than README.md and under
 * tests/ and apps/, node_modules and build output left out, the set of
 * tests/root-markdown-http-routes.test.ts and
 * tests/root-markdown-language-versions.test.ts, repeated here as it stands.
 *
 * Blocks are taken by the rule of tests/outer-markdown-shell.test.ts, which
 * exports nothing (and importing a test file would run its tests a second
 * time), so the rule is copied here: fenced code blocks (``` or ~~~) tagged
 * bash, sh, shell or zsh. No prompt sign or shown output is stripped, and a
 * line continuation is left as written; before the check an angle-bracket
 * placeholder such as <agent-id> is replaced with the plain word `placeholder`
 * (the pattern is `<` + a letter + up to 60 characters other than `<`, `>`,
 * quotes and newlines + `>`). Each block's text is given on standard input to
 * `bash -n`, the shell's syntax-only check. No block is ever executed, and
 * nothing is written to disk.
 *
 * KNOWN_GAPS lists the blocks that failed the check when this test was added,
 * by file and the block's first non-blank line (trimmed), a mark that holds
 * when lines above the block move, with the shell's message in a few words
 * (the message is for the reader; only file and first line are matched). An
 * unlisted failure fails, and so does a listed block that passes now or is no
 * longer there, so the list only shrinks. Set ROOT_SHELL_PRINT=1 to print every
 * failing block.
 */

interface Gap {
  file: string;
  /** First non-blank line of the block's text, trimmed. */
  firstLine: string;
  /** The shell's message, in a few words (line numbers within the block). */
  message: string;
}

const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const TAGS = new Set(['bash', 'sh', 'shell', 'zsh']);

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

interface Block {
  file: string;
  /** Line (1-based) the block's opening fence stands on; for the report only. */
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

function shellBlocks(file: string, markdown: string): Block[] {
  const blocks: Block[] = [];
  const lines = markdown.split('\n');
  let i = 0;
  while (i < lines.length) {
    const open = /^\s{0,3}(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(lines[i]);
    if (!open) {
      i++;
      continue;
    }
    const fence = open[1];
    const tag = open[2].toLowerCase();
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
    if (TAGS.has(tag)) blocks.push({ file, line: start + 1, text: body.join('\n') });
  }
  return blocks;
}

function allBlocks(files: readonly string[]): Block[] {
  const out: Block[] = [];
  for (const f of files) out.push(...shellBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  return out;
}

/** Returns the shell's message when the text is not well-formed, else null. */
function syntaxError(text: string): string | null {
  const src = text.replace(/<[A-Za-z][^<>"'\n]{0,60}>/g, 'placeholder');
  const r = spawnSync('bash', ['-n'], { input: src + '\n', encoding: 'utf8' });
  if (r.status === 0) return null;
  return (r.stderr || r.error?.message || 'failed').trim().split('\n')[0].replace(/^bash: /, '');
}

function firstLine(text: string): string {
  return (text.split('\n').find((l) => l.trim() !== '') ?? '').trim();
}

const key = (file: string, first: string) => `${file} :: ${first}`;

/** The failing blocks, keyed by file and first line, each with where it stands and the shell's message. */
function failures(blocks: readonly Block[]): Map<string, { line: number; message: string }> {
  const failing = new Map<string, { line: number; message: string }>();
  for (const b of blocks) {
    const message = syntaxError(b.text);
    if (message !== null) failing.set(key(b.file, firstLine(b.text)), { line: b.line, message });
  }
  return failing;
}

/** Failing blocks not listed, and listed gaps that no longer fail. */
function compare(
  failing: Map<string, { line: number; message: string }>,
  gaps: readonly Gap[],
): { unlisted: string[]; mended: string[] } {
  const listed = new Set(gaps.map((g) => key(g.file, g.firstLine)));
  const unlisted = [...failing]
    .filter(([k]) => !listed.has(k))
    .map(([k, f]) => `${k}  (fence on line ${f.line})  ${f.message}`);
  const mended = [...listed].filter((k) => !failing.has(k));
  return { unlisted, mended };
}

describe('root, tests and apps shell blocks are well-formed shell (bash -n)', () => {
  const files = documents();
  const blocks = allBlocks(files);

  it('reads the root, tests and apps Markdown and finds shell blocks', () => {
    expect(files.length).toBeGreaterThan(0);
    for (const doc of ['CONTRIBUTING.md', 'HARDENING.md', 'tests/README.md']) expect(files).toContain(doc);
    expect(files.some((f) => f.startsWith('apps/'))).toBe(true);
    expect(files).not.toContain('README.md');
    expect(files.filter((f) => LEFT_OUT_DIR.test(f) || f.split('/').includes('node_modules'))).toEqual([]);
    expect(blocks.length).toBeGreaterThan(0);
    console.log(`${files.length} Markdown files read, ${blocks.length} shell blocks examined, ${KNOWN_GAPS.length} gaps listed`);
  });

  it('reports a block with a syntax error', () => {
    expect(syntaxError('echo "hello')).not.toBeNull();
    expect(syntaxError('echo a && \\\n')).not.toBeNull();
    const bad = shellBlocks('x.md', '# x\n\n```bash\nif true; then\n  echo hi\n```\n');
    const result = compare(failures(bad), []);
    expect(result.unlisted).toHaveLength(1);
    expect(result.unlisted[0]).toMatch(/^x\.md :: if true; then {2}\(fence on line 3\) {2}/);
  });

  it('reports nothing for a good block, placeholders and continuations included', () => {
    expect(syntaxError('echo <agent-id> "ok"')).toBeNull();
    const good = shellBlocks('x.md', '```sh\ncurl -s \\\n  -H "Authorization: Bearer <token>" \\\n  http://localhost:8080/health\n```\n');
    expect(good).toHaveLength(1);
    expect(compare(failures(good), [])).toEqual({ unlisted: [], mended: [] });
  });

  it('a listed gap that parses again or is gone is reported', () => {
    const gap = { file: 'x.md', firstLine: 'echo ok', message: 'test' };
    expect(compare(failures(shellBlocks('x.md', '```bash\necho ok\n```\n')), [gap]).mended).toEqual(['x.md :: echo ok']);
    expect(compare(new Map(), [gap]).mended).toEqual(['x.md :: echo ok']);
  });

  it('the gap list names each block once, each with its message', () => {
    const keys = KNOWN_GAPS.map((g) => key(g.file, g.firstLine));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.message.length, key(g.file, g.firstLine)).toBeGreaterThan(0);
  });

  it('every block passes, except the listed gaps', () => {
    const failing = failures(blocks);
    if (process.env.ROOT_SHELL_PRINT) console.log(JSON.stringify([...failing], null, 1));
    const { unlisted, mended } = compare(failing, KNOWN_GAPS);
    const report = [
      ...unlisted.map((u) => `does not parse and is not listed: ${u}`),
      ...mended.map((m) => `listed but parses now or is gone; remove from KNOWN_GAPS: ${m}`),
    ];
    expect({ unlisted, mended }, report.join('\n')).toEqual({ unlisted: [], mended: [] });
  });
});
