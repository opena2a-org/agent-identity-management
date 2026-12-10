import { describe, it, expect } from 'vitest';
import { spawnSync } from 'child_process';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every shell code block in README.md and the pages under docs/ is
 * well-formed shell.
 *
 * Blocks: fenced code blocks (``` or ~~~) tagged bash, sh, shell or zsh, in
 * README.md and every Markdown file under docs/. Each block's text is given on
 * standard input to `bash -n`, the shell's syntax-only check. No block is
 * ever executed, and nothing is written inside the repository.
 *
 * Placeholder rule: before the check, an angle-bracket placeholder such as
 * <agent-id> or <your key> is replaced with the plain word `placeholder`, so
 * that a value the reader is meant to replace is not counted as an error.
 * The pattern is `<` + a letter + up to 60 characters other than `<`, `>`,
 * quotes and newlines + `>`.
 *
 * KNOWN_GAPS lists the blocks that failed the check when this test was added,
 * by file and first line, with the shell's message (the message is for the reader; only file and first line are matched). An unlisted failure
 * fails, and so does a listed block that passes now, so the list only
 * shrinks.
 */

interface Gap {
  file: string;
  /** First line of the block's text (trimmed). */
  firstLine: string;
  /** The shell's message, as `bash -n` printed it (line numbers within the block). */
  message: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'docs/guides/BOOTSTRAP_GUIDE.md',
    firstLine: '# Using curl',
    message: "line 20: syntax error near unexpected token `}'",
  },
  {
    file: 'docs/guides/BOOTSTRAP_GUIDE.md',
    firstLine: '# Bootstrap will prompt for confirmation if already run',
    message: "line 9: syntax error near unexpected token `('",
  },
  {
    file: 'docs/guides/CONTRIBUTING.md',
    firstLine: 'feat(agents): add agent verification workflow',
    message: "line 1: syntax error near unexpected token `agents'",
  },
  {
    file: 'docs/guides/DEPLOYMENT_CHECKLIST.md',
    firstLine: 'APP_PORT=8080',
    message: "line 13: syntax error near unexpected token `newline'",
  },
  {
    file: 'docs/guides/DEPLOYMENT_CHECKLIST.md',
    firstLine: '# Create database secret',
    message: "line 9: syntax error near unexpected token `newline'",
  },
  {
    file: 'docs/guides/SECURITY.md',
    firstLine: '# Via dashboard UI',
    message: "line 2: syntax error near unexpected token `('",
  },
  {
    file: 'docs/sdk/authentication.md',
    firstLine: '# .env file (NOT committed to git)',
    message: "line 10: syntax error near unexpected token `private_key'",
  },
  {
    file: 'docs/troubleshooting/authentication.md',
    firstLine: '# Step 1: Log in to portal',
    message: "line 27: syntax error near unexpected token `}'",
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const TAGS = new Set(['bash', 'sh', 'shell', 'zsh']);

interface Block {
  file: string;
  line: number;
  text: string;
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
  const files = ['README.md', ...markdownFiles(join(REPO_ROOT, 'docs'), 'docs')];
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

describe('docs shell blocks are well-formed shell (bash -n)', () => {
  const blocks = allBlocks();

  it('the walk finds shell blocks', () => {
    expect(blocks.length).toBeGreaterThan(0);
    console.log(`shell blocks checked: ${blocks.length}`);
  });

  it('reports an unclosed quote', () => {
    expect(syntaxError('echo "hello')).not.toBeNull();
    expect(syntaxError('echo <agent-id> "ok"')).toBeNull();
  });

  it('every block passes, except the listed gaps', () => {
    const failing = new Map<string, string>();
    for (const b of blocks) {
      const msg = syntaxError(b.text);
      if (msg !== null) failing.set(key(b.file, firstLine(b.text)), msg);
    }
    const listed = new Set(KNOWN_GAPS.map((g) => key(g.file, g.firstLine)));
    const unlisted = [...failing].filter(([k]) => !listed.has(k)).map(([k, m]) => `${k}\n    ${m}`);
    const mended = [...listed].filter((k) => !failing.has(k));
    if (process.env.DOCS_SHELL_PRINT) console.log(JSON.stringify([...failing], null, 1));
    expect({ unlisted, mended }).toEqual({ unlisted: [], mended: [] });
  });
});
