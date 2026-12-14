import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, relative, resolve, sep } from 'path';

/**
 * Flags a Markdown shell block passes to a repository script are flags the
 * script's own text holds (a case arm, a getopts string, an argparse
 * declaration). The test only reads: it runs no script and edits no document.
 * KNOWN_GAPS lists the flags not held today, so the list can only shrink.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const SKIP_DIRS = new Set(['node_modules', '.venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__']);
const SHELL_TAGS = new Set(['bash', 'sh', 'shell', 'zsh', 'console']);
const INTERPRETERS = new Set(['bash', 'sh', 'zsh', 'python', 'python3', 'node']);

interface ScriptRun {
  word: string;
  cwd: string;
  flags: string[];
}

function shellBlocks(text: string): string[][] {
  const blocks: string[][] = [];
  let cur: string[] | null = null;
  let fence = '';
  let shell = false;
  for (const line of text.split(/\r?\n/)) {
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

/** Join lines that end in a backslash into one command line. */
function joinContinuations(lines: string[]): string[] {
  const out: string[] = [];
  let acc = '';
  for (const raw of lines) {
    const t = raw.trim();
    if (/\\$/.test(t)) {
      acc += t.replace(/\\$/, ' ') + ' ';
    } else {
      out.push(acc + t);
      acc = '';
    }
  }
  if (acc) out.push(acc);
  return out;
}

function isRelativePath(word: string): boolean {
  if (word.startsWith('./') || word.startsWith('../')) return true;
  if (!word.includes('/')) return false;
  if (/^[/~$]/.test(word)) return false;
  if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(word)) return false;
  if (/[<>*{}()"'`=]/.test(word)) return false;
  return true;
}

function extractRuns(lines: string[]): ScriptRun[] {
  const runs: ScriptRun[] = [];
  let cwd = '';
  for (const raw of joinContinuations(lines)) {
    const line = raw.trim();
    if (!line || line.startsWith('#')) continue;
    for (let part of line.split(/&&|\|\||;|\|/)) {
      part = part.trim().replace(/^\$\s+/, '');
      const words = part.split(/\s+/).filter(Boolean);
      while (words.length && /^[A-Za-z_][A-Za-z0-9_]*=\S*$/.test(words[0])) words.shift();
      if (words[0] === 'sudo') words.shift();
      if (!words.length) continue;
      if (words[0] === 'cd' && words[1] && !/^[/~$]/.test(words[1])) {
        cwd = join(cwd, words[1].replace(/^["']|["']$/g, ''));
        continue;
      }
      let rest = words;
      if (INTERPRETERS.has(words[0])) rest = words.slice(1);
      if (!rest.length || !isRelativePath(rest[0])) continue;
      const flags: string[] = [];
      for (const w of rest.slice(1)) {
        if (w === '--') break;
        if (/^--?[A-Za-z][A-Za-z0-9_-]*/.test(w)) flags.push(w.split('=')[0]);
      }
      runs.push({ word: rest[0], cwd, flags });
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

const toPosix = (p: string): string => p.split(sep).join('/');

function resolveScript(mdFile: string, run: ScriptRun): string | null {
  const candidates: string[] = [];
  for (const b of [ROOT, dirname(mdFile)]) {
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

function holdsFlag(text: string, flag: string): boolean {
  const esc = flag.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  return new RegExp(`(^|[^\\w-])${esc}($|[^\\w-])`).test(text);
}

/**
 * Each entry: `<markdown file> | <script> | <flag>` with the reason the gap was
 * not mended when this test was added.
 */
const KNOWN_GAPS: Readonly<Record<string, string>> = {
};

function scan(): { withFlags: number; gaps: Set<string> } {
  let withFlags = 0;
  const gaps = new Set<string>();
  for (const f of markdownFiles(ROOT)) {
    const md = toPosix(relative(ROOT, f));
    for (const block of shellBlocks(readFileSync(f, 'utf8'))) {
      for (const run of extractRuns(block)) {
        const file = resolveScript(f, run);
        if (!file) continue;
        if (run.flags.length) withFlags++;
        const text = readFileSync(file, 'utf8');
        for (const flag of run.flags) {
          if (!holdsFlag(text, flag)) gaps.add(`${md} | ${toPosix(relative(ROOT, file))} | ${flag}`);
        }
      }
    }
  }
  return { withFlags, gaps };
}

describe('extractRuns', () => {
  it('collects flags of a direct and an interpreted run, with = cut off', () => {
    const runs = extractRuns(['./scripts/a.sh -v --name=x \\', '  --other | tee log', 'python3 scripts/b.py -- --no']);
    expect(runs.map((r) => r.flags)).toEqual([['-v', '--name', '--other'], []]);
  });

  it('stops at && and ;', () => {
    expect(extractRuns(['bash scripts/a.sh --x && ls --all; ls -l'])[0].flags).toEqual(['--x']);
  });
});

describe('Markdown shell blocks pass flags the scripts handle', () => {
  const { withFlags, gaps } = scan();

  it('finds script commands carrying a flag', () => {
    expect(withFlags).toBeGreaterThan(0);
  });

  it('has no unlisted gap', () => {
    expect([...gaps].filter((k) => !(k in KNOWN_GAPS))).toEqual([]);
  });

  it('lists no entry that is no longer a gap', () => {
    expect(Object.keys(KNOWN_GAPS).filter((k) => !gaps.has(k))).toEqual([]);
  });
});
