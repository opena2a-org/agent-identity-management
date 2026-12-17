import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { dirname, join, normalize, relative, resolve, sep } from 'path';

/**
 * Every file or folder the repository's own shell scripts, Makefiles and
 * package.json scripts run, hand to an interpreter, source, change into or give
 * to docker compose exists in the tree.
 *
 * A script that is moved or renamed leaves a caller that ends in "No such file
 * or directory" for whoever runs it. The tests scripts-npm-make-targets and
 * own-code-script-flags hold the targets and the flags; this one holds the
 * paths.
 *
 * Read, never run (tracked files only; node_modules, .venv and test data left
 * out): every `*.sh`, every Makefile, and the `scripts` of every package.json.
 *
 * A reference is a path that a command
 *   - runs directly (`./x.sh`, `scripts/x.sh`, `$ROOT/x.sh`);
 *   - hands to bash, sh, node, python or python3, or `go run`;
 *   - sources with `source` or `.`;
 *   - changes into with `cd`;
 *   - gives to `docker compose` / `docker-compose` with -f, --file or --env-file.
 *
 * Resolution is the caller's: a script starts at the repository's root (or, if
 * the path is not there, at its own folder, since scripts are run both ways), and
 * follows `cd`, subshells and variables built from `$0` / `BASH_SOURCE` /
 * `git rev-parse --show-toplevel`. A Makefile starts at its own folder, a
 * package.json at its own folder. Simple `VAR=value` / `VAR := value` lines are
 * expanded.
 *
 * A path built from something the test cannot resolve is counted and listed in
 * the output as not checked, with file and line; it is never dropped silently.
 * Paths that only exist after a build or setup step are exempt (EXEMPT below).
 * Missing paths with no exemption are listed in KNOWN_GAPS; the test fails on
 * one that is not listed and on a listed one that is no longer missing.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

interface Gap {
  file: string;
  line: number;
  /** The missing path, relative to the repository's root. */
  path: string;
  reason: string;
}

/** References whose path is missing today. */
const KNOWN_GAPS: readonly Gap[] = [];

/** Paths that exist only after a build or setup step. */
const EXEMPT: readonly { pattern: RegExp; reason: string }[] = [
  { pattern: /(^|\/)node_modules(\/|$)/, reason: 'created by npm install' },
  { pattern: /(^|\/)\.venv(\/|$)/, reason: 'created by the Python setup' },
  { pattern: /(^|\/)(dist|build|\.next|coverage|target|bin)(\/|$)/, reason: 'build output' },
  { pattern: /(^|\/)\.env[^/]*$/, reason: 'local environment file made by the setup step, never tracked' },
];

/** Paths a script itself makes (a temp folder, a generated file). */
const SELF_MADE_PREFIXES: readonly { prefix: string; reason: string }[] = [
  { prefix: '/tmp/', reason: 'temporary files the script makes itself' },
];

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

function refsOfCommands(cmds: Cmd[], ctx: Ctx, startCwd: string | null, startKnown: boolean, resetEachLine = false): Ref[] {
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
      if (m && w.length >= 1) {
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
    const ref = (word: string) => refs.push(makeRef(ctx, cmd.line, word, cwd, known));
    const firstArg = (from: number, skipValueFlags: Set<string> = new Set()): string | null => {
      for (let i = from; i < w.length; i++) {
        const a = unquote(w[i]);
        if (skipValueFlags.has(a)) {
          i++;
          continue;
        }
        if (a.startsWith('-')) continue;
        return w[i];
      }
      return null;
    };
    if (head === 'cd') {
      const a = w[1];
      if (a === undefined) continue;
      if (unquote(a) === '-') {
        cwd = null;
        continue;
      }
      const r = makeRef(ctx, cmd.line, a, cwd, known);
      refs.push(r);
      if (r.candidates) {
        const hit = r.candidates.find((c) => existsSync(c)) ?? r.candidates[0];
        cwd = hit;
        known = true;
      } else {
        cwd = null;
        known = true;
      }
      continue;
    }
    if (head === 'source' || head === '.') {
      if (w[1] !== undefined) ref(w[1]);
      continue;
    }
    if (INTERPRETERS.has(head)) {
      let skip = new Set<string>();
      if (head.startsWith('python')) {
        if (w.slice(1).some((x) => ['-m', '-c', '-'].includes(unquote(x)))) continue;
      } else if (head === 'node') {
        if (w.slice(1).some((x) => ['-e', '-p', '--eval', '--print'].includes(unquote(x)))) continue;
        skip = new Set(['-r', '--require', '--import', '--loader']);
      } else if (w.slice(1).some((x) => unquote(x) === '-c')) continue;
      const a = firstArg(1, skip);
      if (a !== null && unquote(a) !== '') ref(a);
      continue;
    }
    if (head === 'go' && unquote(w[1] ?? '') === 'run') {
      const a = firstArg(2, new Set(['-tags', '-ldflags', '-o']));
      if (a !== null && /^(\.|\$|[A-Za-z0-9_.-]+\/)/.test(unquote(a))) ref(a);
      continue;
    }
    if (head === 'docker-compose' || (head === 'docker' && unquote(w[1] ?? '') === 'compose')) {
      for (let i = 1; i < w.length; i++) {
        const a = unquote(w[i]);
        if (['-f', '--file', '--env-file'].includes(a) && w[i + 1] !== undefined) {
          const v = unquote(w[i + 1]);
          if (v !== '-') ref(w[i + 1]);
          i++;
        } else {
          const m = /^(?:-f|--file|--env-file)=(.+)$/.exec(a);
          if (m) ref(m[1]);
        }
      }
      continue;
    }
    // run directly: a path with a slash
    if (/\//.test(head) && !URL_OR_FLAG.test(head) && !/[)]$/.test(head)) {
      ref(w[0]);
    }
  }
  return refs;
}

function shellRefs(file: string): Ref[] {
  const ctx: Ctx = { file, kind: 'shell', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const cmds = parseShell(readFileSync(join(REPO_ABS, file), 'utf8'));
  // case labels like `foo/*)` come out as a command followed by a `)` marker: drop them
  const kept = cmds.filter((c, i) => !(c.marker === undefined && cmds[i + 1]?.marker === ')' && cmds[i + 1].line === c.line && !c.words[0].includes('=') && /\*|\|/.test(c.words[0])));
  return refsOfCommands(kept, ctx, REPO_ABS, false);
}

function makeRefs(file: string): Ref[] {
  const ctx: Ctx = { file, kind: 'make', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const raw = readFileSync(join(REPO_ABS, file), 'utf8').split('\n');
  // variables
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
    // make variables stay resolved: copy them into shell vars after expanding
    const vars = new Map<string, string>();
    for (const [k, v] of ctx.vars) {
      const r = expand(mk(v), { ...ctx, vars }, ctx.dir);
      vars.set(k, 'value' in r ? r.value : `\${${k}}`);
    }
    const c2: Ctx = { ...ctx, vars };
    refs.push(...refsOfCommands(parseShell(text, start + 1), c2, ctx.dir, true, true));
  }
  return refs;
}

function npmRefs(file: string): Ref[] {
  const ctx: Ctx = { file, kind: 'npm', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const pkg = JSON.parse(readFileSync(join(REPO_ABS, file), 'utf8')) as { scripts?: Record<string, string> };
  const refs: Ref[] = [];
  const text = readFileSync(join(REPO_ABS, file), 'utf8').split('\n');
  for (const [name, body] of Object.entries(pkg.scripts ?? {})) {
    const idx = text.findIndex((l) => l.includes(JSON.stringify(name) + ':'));
    const line = idx < 0 ? 1 : idx + 1;
    const cmds = parseShell(body, line).map((c) => ({ ...c, line }));
    refs.push(...refsOfCommands(cmds, ctx, ctx.dir, true, true));
  }
  return refs;
}

function exemptReason(abs: string): string | null {
  for (const e of EXEMPT) if (e.pattern.test(abs)) return e.reason;
  for (const p of SELF_MADE_PREFIXES) if (abs.startsWith(p.prefix)) return p.reason;
  return null;
}

// ---------------------------------------------------------------- the test

interface Result {
  examined: Ref[];
  notChecked: Ref[];
  exempt: Ref[];
  missing: { ref: Ref; path: string }[];
}

function collect(): Result {
  const files = trackedFiles();
  const refs: Ref[] = [];
  for (const f of files) {
    if (f.endsWith('.sh')) refs.push(...shellRefs(f));
    else if (isMakefile(f)) refs.push(...makeRefs(f));
    else if (f.endsWith('/package.json') || f === 'package.json') refs.push(...npmRefs(f));
  }
  const res: Result = { examined: [], notChecked: [], exempt: [], missing: [] };
  for (const r of refs) {
    if (!r.candidates) {
      res.notChecked.push(r);
      continue;
    }
    // a path outside the tree is not a reference inside it
    const inTree = r.candidates.filter((c) => c === REPO_ABS || c.startsWith(REPO_ABS + sep));
    if (!inTree.length) continue;
    if (inTree.some((c) => exemptReason(relative(REPO_ABS, c)))) {
      res.exempt.push(r);
      continue;
    }
    res.examined.push(r);
    if (!inTree.some((c) => existsSync(c))) res.missing.push({ ref: r, path: relative(REPO_ABS, inTree[0]) || '.' });
  }
  return res;
}

const key = (file: string, line: number, path: string) => `${file}:${line} ${path}`;

describe('paths the scripts, Makefiles and npm scripts call', () => {
  const res = collect();

  it('examines references from shell scripts, Makefiles and package.json scripts', () => {
    expect(res.examined.filter((r) => r.kind === 'shell').length).toBeGreaterThan(0);
    expect(res.examined.filter((r) => r.kind === 'make').length).toBeGreaterThan(0);
    expect(res.examined.filter((r) => r.kind === 'npm').length).toBeGreaterThan(0);
  });

  it('lists the paths it did not check, with file and line', () => {
    const list = res.notChecked.map((r) => `${r.file}:${r.line} ${r.raw} (${r.why})`);
    // Printed so the count is visible; they are never passed silently.
    console.info(
      `scripts-called-paths: ${res.examined.length} examined, ${res.exempt.length} exempt, ` +
        `${res.notChecked.length} not checked:\n${list.join('\n')}`,
    );
    expect(list.every((l) => /^\S+:\d+ /.test(l))).toBe(true);
  });

  it('has an exemption reason for every exempt entry', () => {
    for (const e of EXEMPT) expect(e.reason.length).toBeGreaterThan(0);
    for (const e of SELF_MADE_PREFIXES) expect(e.reason.length).toBeGreaterThan(0);
  });

  it('finds every referenced path in the tree, apart from the listed gaps', () => {
    const listed = new Set(KNOWN_GAPS.map((g) => key(g.file, g.line, g.path)));
    const found = new Set(res.missing.map((m) => key(m.ref.file, m.ref.line, m.path)));
    const unlisted = [...found].filter((k) => !listed.has(k));
    const fixed = [...listed].filter((k) => !found.has(k));
    expect({ unlisted, fixed }).toEqual({ unlisted: [], fixed: [] });
  });
});
