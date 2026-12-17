import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { dirname, join, normalize, relative, resolve, sep } from 'path';

/**
 * Every file of the tree that the repository's own shell scripts, Makefiles and
 * package.json scripts run directly has an execute bit and starts with `#!`.
 *
 * A command whose first word is a path (`./scripts/x.sh`, `scripts/x.sh`,
 * `$ROOT/x.sh`) asks the kernel to start the file itself: with no execute bit
 * it ends in "permission denied", with no shebang in an exec format error or the
 * wrong interpreter. The test scripts-called-paths holds that such files exist;
 * this one holds that they can start.
 *
 * Read, never run (tracked files only; node_modules, .venv and test data left
 * out): every `*.sh`, every Makefile, and the `scripts` of every package.json.
 * No script, make, npm, docker or network is used; only `git ls-files`, file
 * contents and file modes.
 *
 * Only a direct run counts. A file handed to an interpreter (`bash x.sh`,
 * `sh`, `node`, `python3`, `go run`) or sourced (`source x`, `. x`) needs
 * neither bit nor shebang and is left out.
 *
 * Left out on purpose: the commands of Dockerfiles and compose files, which run
 * inside an image on copied files whose mode the image build sets, and the
 * workflow files under .github/.
 *
 * Resolution is the caller's, as in scripts-called-paths: a script starts at the
 * repository's root (or its own folder), follows `cd`, subshells and variables
 * built from `$0` / `BASH_SOURCE` / `git rev-parse --show-toplevel`; a Makefile
 * and a package.json start at their own folder. A path the test cannot resolve
 * to a tracked file (built from a variable it cannot follow, or a build output)
 * is counted and printed, not judged. A floor on the number of judged runs makes
 * a reader that silently finds nothing fail.
 *
 * Findings are listed in KNOWN_GAPS; the test fails on one that is not listed
 * and on a listed one that is no longer a finding.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

type Lack = 'execute bit' | 'shebang';

interface Gap {
  /** The script, Makefile or package.json that runs the file. */
  caller: string;
  /** The file run, relative to the repository's root. */
  file: string;
  lacks: Lack;
  /** Why it stands for now. */
  reason: string;
}

/** Direct runs of a file without an execute bit or a shebang, today. */
const KNOWN_GAPS: readonly Gap[] = [];

/**
 * The fewest direct runs the readers must judge. Today the tree has two:
 * apps/backend/deployments/otel-demo/smoke-test.sh runs ./gen-signal.sh and
 * examples/flight-search-agent/prep-stage.sh runs ./reset-demo.sh. Lower it
 * only when a direct run is removed or turned into `bash x.sh`.
 */
const MIN_JUDGED = 2;

// ---------------------------------------------------------------- files

function trackedFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)))
    .filter((p) => !/(^|\/)(node_modules|\.venv|testdata)\//.test(p));
}

function isMakefile(p: string): boolean {
  return /(^|\/)(Makefile[^/]*|[^/]+\.mk)$/.test(p);
}

// ---------------------------------------------------------------- shell reading

interface Cmd {
  words: string[];
  line: number;
  /** `(` or `)` marker commands: subshell boundaries. */
  marker?: '(' | ')';
}

/** Cut a script into commands. Heredoc bodies and comments are dropped. */
function parseShell(text: string, startLine = 1): Cmd[] {
  const cmds: Cmd[] = [];
  let words: string[] = [];
  let cur = '';
  let inWord = false;
  let q: '"' | "'" | null = null;
  let line = startLine;
  let cmdLine = startLine;
  const pendingHeredocs: string[] = [];
  const push = () => {
    if (inWord) words.push(cur);
    cur = '';
    inWord = false;
  };
  const end = () => {
    push();
    if (words.length) cmds.push({ words, line: cmdLine });
    words = [];
  };
  const n = text.length;
  for (let i = 0; i < n; i++) {
    const c = text[i];
    if (!inWord && words.length === 0) cmdLine = line;
    if (c === '\n') {
      if (q) {
        cur += c;
        line++;
        continue;
      }
      end();
      line++;
      if (pendingHeredocs.length) {
        // skip the body
        let pos = i + 1;
        while (pendingHeredocs.length) {
          const tag = pendingHeredocs.shift()!;
          while (pos <= n) {
            let e = text.indexOf('\n', pos);
            if (e < 0) e = n;
            const l = text.slice(pos, e);
            pos = e + 1;
            line++;
            if (l.trim() === tag) break;
            if (pos > n) break;
          }
        }
        i = pos - 2;
        line--;
      }
      continue;
    }
    if (q === "'") {
      cur += c;
      if (c === "'") q = null;
      continue;
    }
    if (c === '\\') {
      if (text[i + 1] === '\n') {
        i++;
        line++;
        continue;
      }
      cur += c + (text[i + 1] ?? '');
      inWord = true;
      i++;
      continue;
    }
    if (c === '$' && text[i + 1] === '(' && text[i + 2] !== '(') {
      // command substitution: keep raw, and read the commands inside too
      let depth = 1;
      let j = i + 2;
      while (j < n && depth > 0) {
        if (text[j] === '(') depth++;
        else if (text[j] === ')') depth--;
        j++;
      }
      const raw = text.slice(i, j);
      cur += raw;
      inWord = true;
      const inner = parseShell(raw.slice(2, -1), line);
      for (const ic of inner) cmds.push({ ...ic, words: ic.words });
      line += (raw.match(/\n/g) ?? []).length;
      i = j - 1;
      continue;
    }
    if (q === '"') {
      cur += c;
      if (c === '"') q = null;
      continue;
    }
    if (c === '"' || c === "'") {
      q = c;
      cur += c;
      inWord = true;
      continue;
    }
    if (c === '#' && !inWord) {
      while (i < n && text[i] !== '\n') i++;
      i--;
      continue;
    }
    if (c === ' ' || c === '\t') {
      push();
      continue;
    }
    if (c === '<' && text[i + 1] === '<' && text[i + 2] !== '<') {
      const m = /^<<-?\s*(?:'([^']+)'|"([^"]+)"|([A-Za-z_][A-Za-z0-9_]*))/.exec(text.slice(i));
      if (m) {
        pendingHeredocs.push(m[1] ?? m[2] ?? m[3]);
        i += m[0].length - 1;
        continue;
      }
    }
    if (c === '(' && cur.endsWith('=') && inWord) {
      // array literal: `NAME=( ... )` is data, not commands
      const j = text.indexOf(')', i);
      const raw = text.slice(i, j < 0 ? n : j + 1);
      cur += raw;
      line += (raw.match(/\n/g) ?? []).length;
      i += raw.length - 1;
      continue;
    }
    if (c === '&' && (/[<>]$/.test(cur) || text[i + 1] === '>')) {
      cur += c;
      inWord = true;
      continue;
    }
    if (c === '&' || c === '|' || c === ';') {
      end();
      if (text[i + 1] === c) i++;
      continue;
    }
    if (c === '(' || c === ')') {
      end();
      cmds.push({ words: [c], line, marker: c });
      continue;
    }
    cur += c;
    inWord = true;
  }
  end();
  return cmds;
}

function unquote(w: string): string {
  let out = '';
  let q: string | null = null;
  for (let i = 0; i < w.length; i++) {
    const c = w[i];
    if (q === "'") {
      if (c === "'") q = null;
      else out += c;
    } else if (c === '"' && q !== "'") q = q ? null : '"';
    else if (c === "'" && !q) q = "'";
    else if (c === '\\' && q !== "'") out += w[++i] ?? '';
    else out += c;
  }
  return out;
}

// ---------------------------------------------------------------- references

interface Ref {
  file: string;
  line: number;
  kind: 'shell' | 'make' | 'npm';
  /** What was written. */
  raw: string;
  /** Candidate absolute paths; null if the test could not resolve it. */
  candidates: string[] | null;
  /** The reason it could not be resolved. */
  why?: string;
}

const SKIP_PREFIX = new Set(['sudo', 'exec', 'then', 'do', 'else', 'elif', 'if', 'while', 'until', '!', 'time', 'command', 'env', '{', 'nohup', 'timeout']);
const INTERPRETERS = new Set(['bash', 'sh', 'node', 'python', 'python3']);

const REPO_ABS = resolve(REPO_ROOT);

interface Ctx {
  file: string;
  kind: Ref['kind'];
  /** Absolute folder of the file. */
  dir: string;
  vars: Map<string, string>;
}

/**
 * Expand variables and the common ways a script finds its own folder. Returns
 * null with the reason when something is left unresolved.
 */
function expand(raw: string, ctx: Ctx, cwd: string | null): { value: string } | { why: string } {
  let s = unquote(raw);
  const self = join(ctx.dir, ctx.file.split('/').pop()!);
  // $(cd X && pwd), $(dirname X), $(git rev-parse --show-toplevel), $(pwd)
  for (let guard = 0; guard < 8 && s.includes('$('); guard++) {
    const before = s;
    s = s.replace(/\$\(\s*cd\s+("[^"]*"|'[^']*'|[^\s&;)]+)\s*(?:&&|;)\s*pwd(?:\s+-P)?\s*\)/g, (_m, a) => {
      const r = expand(a, ctx, cwd);
      return 'value' in r ? resolve(cwd ?? ctx.dir, r.value) : '$UNRESOLVED';
    });
    s = s.replace(/\$\(\s*dirname\s+("[^"]*"|'[^']*'|[^\s)]+)\s*\)/g, (_m, a) => {
      const r = expand(a, ctx, cwd);
      return 'value' in r ? dirname(r.value) : '$UNRESOLVED';
    });
    s = s.replace(/\$\(\s*git\s+rev-parse\s+--show-toplevel(?:\s+2>\/dev\/null)?\s*\)/g, REPO_ABS);
    s = s.replace(/\$\(\s*pwd\s*\)/g, cwd ?? '$UNRESOLVED');
    if (s === before) break;
  }
  s = s.replace(/\$\{BASH_SOURCE(\[[0@]\])?\}|\$BASH_SOURCE|\$\{0\}|\$0/g, self);
  for (let guard = 0; guard < 8 && /\$/.test(s); guard++) {
    const before = s;
    s = s.replace(/\$\{([A-Za-z_][A-Za-z0-9_]*)(?::?[-=]([^}]*))?\}|\$([A-Za-z_][A-Za-z0-9_]*)/g, (m, a, dflt, b) => {
      const name = a ?? b;
      if (ctx.vars.has(name)) return ctx.vars.get(name)!;
      if (dflt !== undefined) {
        // a default counts only when it is anchored in the tree, not an install
        // folder the script creates
        const r = expand(dflt, ctx, cwd);
        if ('value' in r && (r.value === REPO_ABS || r.value.startsWith(REPO_ABS + sep))) return r.value;
      }
      return m;
    });
    if (s === before) break;
  }
  if (/\$|`/.test(s)) return { why: `uses ${(/\$\{?[A-Za-z_0-9(]*|`/.exec(s) ?? ['a substitution'])[0]}, which the test cannot resolve` };
  if (/[*?[\]{}]/.test(s)) return { why: 'is a glob or brace pattern' };
  if (s.startsWith('~')) return { why: 'is under the home folder' };
  return { value: s };
}

function makeRef(
  ctx: Ctx,
  line: number,
  rawWord: string,
  cwd: string | null,
  cwdKnown: boolean,
): Ref {
  const r = expand(rawWord, ctx, cwd);
  const base: Ref = { file: ctx.file, line, kind: ctx.kind, raw: rawWord, candidates: null };
  if (!('value' in r)) return { ...base, why: r.why };
  const v = r.value;
  if (v.startsWith('/')) return { ...base, candidates: [normalize(v)] };
  const cands: string[] = [];
  if (cwd) cands.push(resolve(cwd, v));
  if (ctx.kind === 'shell' && !cwdKnown) {
    // scripts are run from the root or from their own folder
    cands.push(resolve(REPO_ABS, v), resolve(ctx.dir, v));
  }
  if (!cands.length) return { ...base, why: 'follows a cd the test cannot resolve' };
  return { ...base, candidates: [...new Set(cands)] };
}

const URL_OR_FLAG = /^(-|[a-z][a-z0-9+.-]*:\/\/)/i;

/** The direct runs among the commands: those whose command word is a path. */
function directRuns(cmds: Cmd[], ctx: Ctx, startCwd: string | null, startKnown: boolean, resetEachLine = false): Ref[] {
  const refs: Ref[] = [];
  let cwd = startCwd;
  let known = startKnown;
  const stack: { cwd: string | null; known: boolean }[] = [];
  let lastLine = -1;
  for (const cmd of cmds) {
    if (resetEachLine && cmd.line !== lastLine) {
      cwd = startCwd;
      known = startKnown;
    }
    lastLine = cmd.line;
    if (cmd.marker === '(') {
      stack.push({ cwd, known });
      continue;
    }
    if (cmd.marker === ')') {
      const s = stack.pop();
      if (s) ({ cwd, known } = s);
      continue;
    }
    // redirections are not commands' arguments
    const w0 = cmd.words.slice();
    const w: string[] = [];
    for (let i = 0; i < w0.length; i++) {
      if (/^\d*(>>?|<|&>)&?/.test(w0[i])) {
        if (/^\d*(>>?|<|&>)&?$/.test(w0[i])) i++;
        continue;
      }
      w.push(w0[i]);
    }
    // assignments and prefixes
    while (w.length) {
      const m = /^([A-Za-z_][A-Za-z0-9_]*)=(.*)$/s.exec(w[0]);
      if (m) {
        const r = expand(m[2], ctx, cwd);
        if ('value' in r && w.length === 1) ctx.vars.set(m[1], r.value);
        else if (w.length === 1) ctx.vars.delete(m[1]);
        w.shift();
        continue;
      }
      if (SKIP_PREFIX.has(w[0])) {
        w.shift();
        continue;
      }
      break;
    }
    if (!w.length) continue;
    const head = unquote(w[0]);
    if (head === 'cd') {
      const a = w[1];
      if (a === undefined) continue;
      if (unquote(a) === '-') {
        cwd = null;
        continue;
      }
      const r = makeRef(ctx, cmd.line, a, cwd, known);
      cwd = r.candidates ? (r.candidates.find((c) => existsSync(c)) ?? r.candidates[0]) : null;
      known = true;
      continue;
    }
    // handed to an interpreter or sourced: needs neither bit nor shebang
    if (head === 'source' || head === '.' || INTERPRETERS.has(head) || head === 'go') continue;
    // run directly: a path with a slash as the command word (a glob is a
    // `case` label such as `/*|*..*)`, never a command)
    if (/\//.test(head) && !URL_OR_FLAG.test(head) && !/[)]$/.test(head) && !/[*?[]/.test(head)) {
      refs.push(makeRef(ctx, cmd.line, w[0], cwd, known));
    }
  }
  return refs;
}

function shellRuns(file: string): Ref[] {
  const ctx: Ctx = { file, kind: 'shell', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const cmds = parseShell(readFileSync(join(REPO_ABS, file), 'utf8'));
  // case labels like `foo/*)` come out as a command followed by a `)` marker: drop them
  const kept = cmds.filter((c, i) => !(c.marker === undefined && cmds[i + 1]?.marker === ')' && cmds[i + 1].line === c.line && !c.words[0].includes('=') && /\*|\|/.test(c.words[0])));
  return directRuns(kept, ctx, REPO_ABS, false);
}

function makeRuns(file: string): Ref[] {
  const ctx: Ctx = { file, kind: 'make', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const raw = readFileSync(join(REPO_ABS, file), 'utf8').split('\n');
  for (const l of raw) {
    const m = /^([A-Za-z_][A-Za-z0-9_]*)\s*[:?]?=\s*(.*?)\s*$/.exec(l);
    if (m) ctx.vars.set(m[1], m[2]);
  }
  ctx.vars.set('CURDIR', ctx.dir);
  const refs: Ref[] = [];
  // make `$(VAR)` into `${VAR}` so the shell expander can see it
  const mk = (s: string) => s.replace(/\$\(([A-Za-z_][A-Za-z0-9_]*)\)/g, '${$1}').replace(/\$\$/g, '$');
  for (let i = 0; i < raw.length; i++) {
    if (!raw[i].startsWith('\t')) continue;
    const start = i;
    let l = raw[i];
    while (/\\\s*$/.test(l) && i + 1 < raw.length) {
      l = l.replace(/\\\s*$/, '\n') + raw[++i].replace(/^\t/, '');
    }
    const text = mk(l.replace(/^\t[@\-+]*/, ''));
    const vars = new Map<string, string>();
    for (const [k, v] of ctx.vars) {
      const r = expand(mk(v), { ...ctx, vars }, ctx.dir);
      vars.set(k, 'value' in r ? r.value : `\${${k}}`);
    }
    refs.push(...directRuns(parseShell(text, start + 1), { ...ctx, vars }, ctx.dir, true, true));
  }
  return refs;
}

function npmRuns(file: string): Ref[] {
  const ctx: Ctx = { file, kind: 'npm', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const pkg = JSON.parse(readFileSync(join(REPO_ABS, file), 'utf8')) as { scripts?: Record<string, string> };
  const refs: Ref[] = [];
  const text = readFileSync(join(REPO_ABS, file), 'utf8').split('\n');
  for (const [name, body] of Object.entries(pkg.scripts ?? {})) {
    const idx = text.findIndex((l) => l.includes(JSON.stringify(name) + ':'));
    const line = idx < 0 ? 1 : idx + 1;
    const cmds = parseShell(body, line).map((c) => ({ ...c, line }));
    refs.push(...directRuns(cmds, ctx, ctx.dir, true, true));
  }
  return refs;
}

// ---------------------------------------------------------------- the test

interface Judged {
  ref: Ref;
  /** The file run, relative to the repository's root. */
  file: string;
  lacks: Lack[];
}

interface Result {
  judged: Judged[];
  notJudged: { ref: Ref; why: string }[];
}

function lacksOf(rel: string): Lack[] {
  const abs = join(REPO_ABS, rel);
  const lacks: Lack[] = [];
  if ((statSync(abs).mode & 0o111) === 0) lacks.push('execute bit');
  const head = readFileSync(abs).subarray(0, 2).toString('latin1');
  if (head !== '#!') lacks.push('shebang');
  return lacks;
}

function collect(): Result {
  const files = trackedFiles();
  const tracked = new Set(files);
  const refs: Ref[] = [];
  for (const f of files) {
    if (f.endsWith('.sh')) refs.push(...shellRuns(f));
    else if (isMakefile(f)) refs.push(...makeRuns(f));
    else if (f.endsWith('/package.json') || f === 'package.json') refs.push(...npmRuns(f));
  }
  const res: Result = { judged: [], notJudged: [] };
  for (const r of refs) {
    if (!r.candidates) {
      res.notJudged.push({ ref: r, why: r.why ?? 'unresolved' });
      continue;
    }
    // a program outside the tree (/usr/bin/x) is not a file of the tree
    const inTree = r.candidates.filter((c) => c.startsWith(REPO_ABS + sep));
    if (!inTree.length) continue;
    const hit = inTree.map((c) => relative(REPO_ABS, c).split(sep).join('/')).find((c) => tracked.has(c));
    if (!hit) {
      res.notJudged.push({ ref: r, why: 'is not a tracked file (made by a build or setup step, or missing)' });
      continue;
    }
    res.judged.push({ ref: r, file: hit, lacks: lacksOf(hit) });
  }
  return res;
}

const key = (caller: string, file: string, lacks: Lack) => `${caller} runs ${file}: no ${lacks}`;

describe('the direct-run reader', () => {
  const runsOf = (text: string) => {
    const ctx: Ctx = { file: 'scripts/x.sh', kind: 'shell', dir: join(REPO_ABS, 'scripts'), vars: new Map() };
    return directRuns(parseShell(text), ctx, REPO_ABS, false).map((r) => unquote(r.raw));
  };

  it('yields a path that is the command word', () => {
    expect(runsOf('./scripts/a.sh --flag\nif scripts/b.sh; then X=1 "$ROOT"/c.sh; fi')).toEqual([
      './scripts/a.sh',
      'scripts/b.sh',
      '$ROOT/c.sh',
    ]);
  });

  it('leaves out a file handed to an interpreter or sourced', () => {
    expect(runsOf('bash ./a.sh\nsh b/c.sh\nnode d/e.mjs\npython3 f/g.py\nsource ./h.sh\n. lib/i.sh\ngo run ./cmd/j')).toEqual([]);
  });

  it('leaves out case labels, URLs and flags', () => {
    expect(runsOf('case "$d" in\n  /*|*..*) exit 1 ;;\nesac\ncurl https://a.b/c')).toEqual([]);
  });
});

describe('files the scripts, Makefiles and npm scripts run directly', () => {
  const res = collect();

  it('judges direct runs from shell scripts, Makefiles and package.json scripts', () => {
    expect(res.judged.length).toBeGreaterThanOrEqual(MIN_JUDGED);
    expect(res.judged.filter((j) => j.ref.kind === 'shell').length).toBeGreaterThan(0);
  });

  it('lists the direct runs it did not judge, with file and line', () => {
    const list = res.notJudged.map((n) => `${n.ref.file}:${n.ref.line} ${n.ref.raw} (${n.why})`);
    // Printed so the count is visible; they are never passed silently.
    console.info(
      `scripts-run-files-executable: ${res.judged.length} judged:\n` +
        res.judged.map((j) => `${j.ref.file}:${j.ref.line} runs ${j.file}`).join('\n') +
        `\n${res.notJudged.length} not judged:\n${list.join('\n')}`,
    );
    expect(list.every((l) => /^\S+:\d+ /.test(l))).toBe(true);
  });

  it('gives a reason for every listed gap', () => {
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length).toBeGreaterThan(0);
  });

  it('runs only files with an execute bit and a shebang, apart from the listed gaps', () => {
    const listed = new Set(KNOWN_GAPS.map((g) => key(g.caller, g.file, g.lacks)));
    const found = new Set(res.judged.flatMap((j) => j.lacks.map((l) => key(j.ref.file, j.file, l))));
    const unlisted = [...found].filter((k) => !listed.has(k)).sort();
    const fixed = [...listed].filter((k) => !found.has(k)).sort();
    expect({ unlisted, fixed }).toEqual({ unlisted: [], fixed: [] });
  });
});
