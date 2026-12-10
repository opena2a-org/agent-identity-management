import { describe, it, expect } from 'vitest';
import { execFileSync, spawnSync } from 'child_process';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every shell code block in the Markdown under examples/, sdk/ and
 * infrastructure/ is well-formed shell.
 *
 * tests/docs-shell-syntax.test.ts checks README.md at the root and the pages
 * under docs/. This test reads the other ground a reader copies from: the
 * package pages published to PyPI, npm and Maven, the examples' READMEs and the
 * deployment pages. The files are the Markdown files git tracks under those
 * three folders (asked of `git ls-files`, so node_modules, build output and
 * virtual environments are never read).
 *
 * Blocks are taken by the same rule as tests/docs-shell-syntax.test.ts, which
 * exports nothing (and importing a test file would run its tests a second
 * time), so the rule is copied here: fenced code blocks (``` or ~~~) tagged
 * bash, sh, shell or zsh. No prompt sign or shown output is stripped; before
 * the check an angle-bracket placeholder such as <agent-id> is replaced with
 * the plain word `placeholder` (the pattern is `<` + a letter + up to 60
 * characters other than `<`, `>`, quotes and newlines + `>`). Each block's text
 * is given on standard input to `bash -n`, the shell's syntax-only check. No
 * block is ever executed, and nothing is written inside the repository.
 *
 * KNOWN_GAPS lists the blocks that failed the check when this test was added,
 * by file and the line their fence opens on, with the shell's message in a few
 * words (the message is for the reader; only file and line are matched). An
 * unlisted failure fails, and so does a listed block that passes now, so the
 * list only shrinks. Set OUTER_SHELL_PRINT=1 to print every failing block.
 */

interface Gap {
  file: string;
  /** Line (1-based) the block's opening fence stands on. */
  line: number;
  /** The shell's message, in a few words (line numbers within the block). */
  message: string;
}

/** When this test was added, bash -n refused none of the blocks it reads. */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples', 'sdk', 'infrastructure'];
const TAGS = new Set(['bash', 'sh', 'shell', 'zsh']);

interface Block {
  file: string;
  line: number;
  text: string;
}

function trackedMarkdown(): string[] {
  const out = execFileSync('git', ['ls-files', '-z', '--', ...FOLDERS], {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
  });
  return out
    .split('\0')
    .filter((f) => /\.(md|markdown)$/i.test(f))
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

function allBlocks(): Block[] {
  const out: Block[] = [];
  for (const f of trackedMarkdown()) {
    out.push(...shellBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  }
  return out;
}

/** Returns the shell's message when the text is not well-formed, else null. */
function syntaxError(text: string): string | null {
  const src = text.replace(/<[A-Za-z][^<>"'\n]{0,60}>/g, 'placeholder');
  const r = spawnSync('bash', ['-n'], { input: src + '\n', encoding: 'utf8' });
  if (r.status === 0) return null;
  return (r.stderr || r.error?.message || 'failed').trim().split('\n')[0].replace(/^bash: /, '');
}

const key = (file: string, line: number) => `${file}:${line}`;

describe('examples, sdk and infrastructure shell blocks are well-formed shell (bash -n)', () => {
  const blocks = allBlocks();

  it('the walk finds shell blocks in the three folders', () => {
    expect(trackedMarkdown().length).toBeGreaterThan(0);
    expect(blocks.length).toBeGreaterThan(0);
    console.log(`shell blocks examined: ${blocks.length}; gaps listed: ${KNOWN_GAPS.length}`);
  });

  it('reports an unclosed quote and a broken continuation, and passes a placeholder', () => {
    expect(syntaxError('echo "hello')).not.toBeNull();
    expect(syntaxError('echo a && \\\n')).not.toBeNull();
    expect(syntaxError('echo <agent-id> "ok"')).toBeNull();
  });

  it('the gap list names each block once', () => {
    const keys = KNOWN_GAPS.map((g) => key(g.file, g.line));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
  });

  it('every block passes, except the listed gaps', () => {
    const failing = new Map<string, string>();
    for (const b of blocks) {
      const msg = syntaxError(b.text);
      if (msg !== null) failing.set(key(b.file, b.line), msg);
    }
    const listed = new Set(KNOWN_GAPS.map((g) => key(g.file, g.line)));
    const unlisted = [...failing].filter(([k]) => !listed.has(k)).map(([k, m]) => `${k}  ${m}`);
    const mended = [...listed].filter((k) => !failing.has(k));
    if (process.env.OUTER_SHELL_PRINT) console.log(JSON.stringify([...failing], null, 1));
    expect({ unlisted, mended }).toEqual({ unlisted: [], mended: [] });
  });
});
