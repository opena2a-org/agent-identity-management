import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, relative, resolve, sep } from 'path';

/**
 * Every repository script a Markdown shell block runs directly (as
 * `./scripts/x.sh`, with no interpreter in front) is an executable file.
 *
 * A reader who copies such a command and finds the owner's execute bit unset
 * meets `permission denied`. The test reads only: it changes no Markdown and no
 * file mode. KNOWN_GAPS lists the direct runs of a file without the bit.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const SKIP_DIRS = new Set(['node_modules', '.venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__']);
const SHELL_TAGS = new Set(['bash', 'sh', 'shell', 'zsh', 'console']);

export interface DirectRun {
  /** The command's first word, as written. */
  word: string;
  /** Folders a `cd` earlier in the block named, relative to where the block starts. */
  cwd: string;
  /** The whole command, trimmed. */
  command: string;
}

/** Fenced blocks tagged with a shell language. */
export function shellBlocks(text: string): string[][] {
  const blocks: string[][] = [];
  const lines = text.split(/\r?\n/);
  let cur: string[] | null = null;
  let fence = '';
  let shell = false;
  for (const line of lines) {
    if (cur === null) {
      const m = /^\s*(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(line);
      if (m) {
        fence = m[1];
        shell = SHELL_TAGS.has(m[2].toLowerCase());
        cur = [];
      }
    } else {
      const t = line.trim();
      if (t.startsWith(fence[0].repeat(fence.length)) && /^(`+|~+)$/.test(t)) {
        if (shell) blocks.push(cur);
        cur = null;
      } else {
        cur.push(line);
      }
    }
  }
  return blocks;
}

function isRelativePath(word: string): boolean {
  if (word.startsWith('./') || word.startsWith('../')) return true;
  if (!word.includes('/')) return false;
  if (/^[/~$]/.test(word)) return false;
  if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(word)) return false;
  if (/[<>*{}()"'`=]/.test(word)) return false;
  return true;
}

/** The direct runs of relative paths in the lines of one shell block. */
export function extractDirectRuns(lines: string[]): DirectRun[] {
  const runs: DirectRun[] = [];
  let cwd = '';
  for (const raw of lines) {
    const line = raw.trim();
    if (!line || line.startsWith('#')) continue;
    for (let part of line.split(/&&|\|\||;|\|/)) {
      part = part.trim().replace(/^\$\s+/, '');
      let words = part.split(/\s+/).filter(Boolean);
      while (words.length && /^[A-Za-z_][A-Za-z0-9_]*=\S*$/.test(words[0])) words.shift();
      if (words[0] === 'sudo') words.shift();
      if (!words.length) continue;
      if (words[0] === 'cd' && words[1] && !/^[/~$]/.test(words[1])) {
        cwd = join(cwd, words[1].replace(/^["']|["']$/g, ''));
        continue;
      }
      if (isRelativePath(words[0])) {
        runs.push({ word: words[0], cwd, command: words.join(' ') });
      }
    }
  }
  return runs;
}

function markdownFiles(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) {
      if (!SKIP_DIRS.has(e.name)) markdownFiles(join(dir, e.name), out);
    } else if (e.isFile() && e.name.toLowerCase().endsWith('.md')) {
      out.push(join(dir, e.name));
    }
  }
  return out;
}

function toPosix(p: string): string {
  return p.split(sep).join('/');
}

/** Resolve a run to a regular file outside node_modules and .venv, or null. */
function resolveRun(mdFile: string, run: DirectRun): string | null {
  const bases = [ROOT, dirname(mdFile)];
  const candidates: string[] = [];
  for (const b of bases) {
    candidates.push(resolve(b, run.word));
    if (run.cwd) candidates.push(resolve(b, run.cwd, run.word));
  }
  for (const c of candidates) {
    const rel = toPosix(relative(ROOT, c));
    if (rel.startsWith('..')) continue;
    if (rel.split('/').some((s) => s === 'node_modules' || s === '.venv')) continue;
    try {
      if (statSync(c).isFile()) return c;
    } catch {
      /* not there */
    }
  }
  return null;
}

/**
 * Direct runs of a file without the execute bit, as `<markdown file>: <command>`,
 * each with the reason it was not mended when this test was added.
 */
const KNOWN_GAPS: Readonly<Record<string, string>> = {
};

function scan(): { total: number; gaps: Map<string, string> } {
  let total = 0;
  const gaps = new Map<string, string>();
  for (const f of markdownFiles(ROOT)) {
    const text = readFileSync(f, 'utf8');
    for (const block of shellBlocks(text)) {
      for (const run of extractDirectRuns(block)) {
        const file = resolveRun(f, run);
        if (!file) continue;
        total++;
        if ((statSync(file).mode & 0o100) === 0) {
          gaps.set(`${toPosix(relative(ROOT, f))}: ${run.command}`, toPosix(relative(ROOT, file)));
        }
      }
    }
  }
  return { total, gaps };
}

describe('extractDirectRuns', () => {
  it('yields a script run directly', () => {
    const runs = extractDirectRuns(['./scripts/quickstart.sh --flag']);
    expect(runs.map((r) => r.word)).toEqual(['./scripts/quickstart.sh']);
    expect(resolve('/r', runs[0].cwd, runs[0].word)).toBe('/r/scripts/quickstart.sh');
  });

  it('leaves out a script passed to an interpreter', () => {
    expect(extractDirectRuns(['bash scripts/x.sh', 'python3 x.py', 'node x.mjs'])).toEqual([]);
  });

  it('resolves a path under the folder a cd names', () => {
    const runs = extractDirectRuns(['cd infrastructure && ./scripts/deploy.sh']);
    expect(runs).toHaveLength(1);
    expect(resolve('/r', runs[0].cwd, runs[0].word)).toBe('/r/infrastructure/scripts/deploy.sh');
  });

  it('drops a leading assignment, prompt and sudo', () => {
    expect(extractDirectRuns(['VAR=1 ./run.sh']).map((r) => r.word)).toEqual(['./run.sh']);
    expect(extractDirectRuns(['$ sudo ./run.sh']).map((r) => r.word)).toEqual(['./run.sh']);
  });

  it('leaves out absolute, home, variable and URL paths', () => {
    expect(extractDirectRuns(['/usr/bin/x', '~/x.sh', '$HOME/x.sh', 'https://a.b/c'])).toEqual([]);
  });
});

describe('Markdown shell blocks run scripts that are executable', () => {
  const { total, gaps } = scan();

  it('finds direct runs in all', () => {
    expect(total).toBeGreaterThan(0);
  });

  it('has no unlisted gap', () => {
    const unlisted = [...gaps.entries()]
      .filter(([k]) => !(k in KNOWN_GAPS))
      .map(([k, v]) => `${k} (${v})`);
    expect(unlisted).toEqual([]);
  });

  it('lists no entry that is no longer a gap', () => {
    const stale = Object.keys(KNOWN_GAPS).filter((k) => !gaps.has(k));
    expect(stale).toEqual([]);
  });
});
