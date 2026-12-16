import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join, relative, resolve, sep } from 'path';

/**
 * Flags the repository's own code passes to the repository's own scripts are
 * flags the called script handles. Callers read: the shell scripts under
 * scripts/, infrastructure/scripts/ and tests/scripts/, every Makefile, the
 * Dockerfiles, the compose files and the "scripts" entries of three
 * package.json files. The test only reads; it runs no script.
 * KNOWN_GAPS lists the flags not handled today, so the list can only shrink.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const SKIP_DIRS = new Set(['node_modules', '.venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__']);
const INTERPRETERS = new Set(['bash', 'sh', 'node', 'python3']);
const SCRIPT_EXT = /\.(sh|py|mjs)$/;
const SHELL_DIRS = ['scripts', 'infrastructure/scripts', 'tests/scripts'];
/** Calls examined when the test was written: 20. */
const FLOOR = 15;
const MANIFESTS = ['package.json', 'sdk/typescript/package.json', 'apps/web/package.json'];

interface Call {
  caller: string;
  line: number;
  word: string;
  flags: string[];
}

const toPosix = (p: string): string => p.split(sep).join('/');

function walk(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) {
      if (!SKIP_DIRS.has(e.name)) walk(join(dir, e.name), out);
    } else if (e.isFile()) {
      out.push(join(dir, e.name));
    }
  }
  return out;
}

const unquote = (w: string): string => w.replace(/^["'\[]+/, '').replace(/["',\]]+$/, '');

/** Join lines that end in a backslash; each result keeps its first line number. */
function logicalLines(text: string): { no: number; text: string }[] {
  const out: { no: number; text: string }[] = [];
  let acc = '';
  let start = 0;
  text.split(/\r?\n/).forEach((raw, i) => {
    if (!acc) start = i + 1;
    if (/\\\s*$/.test(raw)) {
      acc += raw.replace(/\\\s*$/, ' ') + ' ';
    } else {
      out.push({ no: start, text: acc + raw });
      acc = '';
    }
  });
  if (acc) out.push({ no: start, text: acc });
  return out;
}

const LEADERS = new Set(['sudo', 'exec', 'time', 'command:', 'entrypoint:', 'run', 'cmd', 'entrypoint', '-', '@', '-@', '@-', 'if', 'then', 'do', 'else', '!']);

/** Calls on one command line: the script word and the long flags written after it. */
function callsOnLine(line: string): { word: string; flags: string[] }[] {
  const calls: { word: string; flags: string[] }[] = [];
  const trimmed = line.trim();
  if (!trimmed || trimmed.startsWith('#')) return calls;
  for (const part of trimmed.split(/&&|\|\||;|\||\(|\)/)) {
    const words = part.split(/\s+/).filter(Boolean);
    let i = 0;
    while (i < words.length) {
      const w = words[i];
      if (/^[A-Za-z_][A-Za-z0-9_]*=\S*$/.test(w) || LEADERS.has(w.toLowerCase()) || w === '-') i++;
      else break;
    }
    if (i >= words.length) continue;
    let head = unquote(words[i].replace(/^[@-]+(?=[./\w])/, ''));
    if (INTERPRETERS.has(head)) {
      i++;
      while (i < words.length && /^--?[A-Za-z]/.test(words[i])) i++;
      if (i >= words.length) continue;
      head = unquote(words[i]);
    }
    if (!SCRIPT_EXT.test(head) || /[$`*{}<>=]/.test(head)) continue;
    const flags: string[] = [];
    for (const f of words.slice(i + 1)) {
      const m = /^["']?(--[A-Za-z][A-Za-z0-9_-]*)/.exec(f);
      if (m) flags.push(m[1]);
    }
    calls.push({ word: head, flags });
  }
  return calls;
}

function manifestLines(text: string): { no: number; text: string }[] {
  const lines = text.split(/\r?\n/);
  const out: { no: number; text: string }[] = [];
  let scripts: Record<string, string> = {};
  try {
    scripts = JSON.parse(text).scripts ?? {};
  } catch {
    return out;
  }
  const at = lines.findIndex((l) => /"scripts"\s*:/.test(l));
  for (const [name, cmd] of Object.entries(scripts)) {
    const idx = lines.findIndex((l, n) => n > at && l.includes(`"${name}"`));
    out.push({ no: idx + 1, text: String(cmd) });
  }
  return out;
}

function callerFiles(): string[] {
  const out: string[] = [];
  for (const d of SHELL_DIRS) {
    for (const f of walk(join(ROOT, d))) if (f.endsWith('.sh')) out.push(f);
  }
  for (const f of walk(ROOT)) {
    const b = basename(f);
    if (b === 'Makefile' || b === 'GNUmakefile' || b.endsWith('.mk')) out.push(f);
    else if (b === 'Dockerfile' || b.startsWith('Dockerfile.')) out.push(f);
    else if (/^(docker-)?compose[\w.-]*\.ya?ml$/.test(b)) out.push(f);
  }
  for (const m of MANIFESTS) out.push(join(ROOT, m));
  return [...new Set(out)].sort();
}

function resolveScript(caller: string, word: string): string | null {
  for (const base of [dirname(caller), ROOT]) {
    const c = resolve(base, word);
    const rel = toPosix(relative(ROOT, c));
    if (rel.startsWith('..') || rel.split('/').some((s) => SKIP_DIRS.has(s))) continue;
    try {
      if (statSync(c).isFile()) return c;
    } catch {
      /* not there */
    }
  }
  return null;
}

function collectCalls(): Call[] {
  const calls: Call[] = [];
  for (const f of callerFiles()) {
    const text = readFileSync(f, 'utf8');
    const caller = toPosix(relative(ROOT, f));
    const lines = basename(f) === 'package.json' ? manifestLines(text) : logicalLines(text);
    for (const l of lines) {
      for (const c of callsOnLine(l.text)) calls.push({ caller, line: l.no, word: c.word, flags: c.flags });
    }
  }
  return calls;
}

/** The called script's source without whole-line comments. */
function optionText(src: string): string {
  return src
    .split(/\r?\n/)
    .filter((l) => !/^\s*(#(?!!)|\/\/)/.test(l))
    .join('\n');
}

function holdsFlag(text: string, flag: string): boolean {
  const esc = flag.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  return new RegExp(`(^|[^\\w-])${esc}($|[^\\w-])`).test(text);
}

interface Gap {
  caller: string;
  line: number;
  script: string;
  flag: string;
  reason: string;
}

/** Each entry: calling file, its line, called script, flag, one sentence of reason. */
const KNOWN_GAPS: readonly Gap[] = [
];

const keyOf = (g: { caller: string; line: number; script: string; flag: string }): string =>
  `${g.caller}:${g.line} | ${g.script} | ${g.flag}`;

function scan(): { examined: number; gaps: Set<string> } {
  let examined = 0;
  const gaps = new Set<string>();
  for (const c of collectCalls()) {
    const file = resolveScript(join(ROOT, c.caller), c.word);
    if (!file) continue;
    examined++;
    const text = optionText(readFileSync(file, 'utf8'));
    const script = toPosix(relative(ROOT, file));
    for (const flag of c.flags) {
      if (!holdsFlag(text, flag)) gaps.add(keyOf({ caller: c.caller, line: c.line, script, flag }));
    }
  }
  return { examined, gaps };
}

describe('reading functions', () => {
  it('reads direct and interpreted calls and leaves interpreter flags and variables out', () => {
    expect(callsOnLine('bash ./a.sh --x --y=1 "$@" $FLAGS')).toEqual([{ word: './a.sh', flags: ['--x', '--y'] }]);
    expect(callsOnLine('FOO=1 node --max-old-space-size=4 scripts/b.mjs --z && ls --all')).toEqual([
      { word: 'scripts/b.mjs', flags: ['--z'] },
    ]);
    expect(callsOnLine('echo ./a.sh --x')).toEqual([]);
    expect(callsOnLine('# ./a.sh --x')).toEqual([]);
  });

  it('joins continuation lines and keeps the first line number', () => {
    const l = logicalLines('a \\\n  --b\nc');
    expect(l.map((x) => x.no)).toEqual([1, 3]);
    expect(l[0].text.split(/\s+/).filter(Boolean)).toEqual(['a', '--b']);
  });

  it('reads package.json script entries', () => {
    const m = manifestLines('{\n  "scripts": {\n    "t": "node s.mjs --q"\n  }\n}');
    expect(m).toEqual([{ no: 3, text: 'node s.mjs --q' }]);
  });

  it('reports a flag the sample script does not handle and none it handles', () => {
    const sample = optionText('#!/bin/sh\n# --commented\ncase "$1" in\n  --known) ;;\nesac\n');
    const missing = callsOnLine('sh ./sample.sh --known --unknown')[0].flags.filter((f) => !holdsFlag(sample, f));
    expect(missing).toEqual(['--unknown']);
    expect(holdsFlag(sample, '--commented')).toBe(false);
  });
});

describe('own code passes flags the called scripts handle', () => {
  const { examined, gaps } = scan();

  it('examines a floor of calls', () => {
    expect(examined).toBeGreaterThanOrEqual(FLOOR);
  });

  it('has no unlisted gap', () => {
    const listed = new Set(KNOWN_GAPS.map(keyOf));
    expect([...gaps].filter((k) => !listed.has(k))).toEqual([]);
  });

  it('lists no entry that is now handled', () => {
    expect(KNOWN_GAPS.map(keyOf).filter((k) => !gaps.has(k))).toEqual([]);
  });

  it('gives each listed gap a reason', () => {
    for (const g of KNOWN_GAPS) expect(g.reason.length).toBeGreaterThan(10);
  });
});
