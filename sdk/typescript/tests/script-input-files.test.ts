import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { dirname, join, normalize, relative, resolve, sep } from 'path';

/**
 * Every file or folder the repository's own shell scripts, Makefiles and
 * package.json scripts hand to a command as input is in the tree.
 *
 * The test scripts-called-paths holds the files the scripts run, source or
 * change into, and gives `docker compose` its -f and --env-file; this one holds
 * the files a command reads:
 *   - a file after `-f` / `--file` of docker compose, docker build, psql and
 *     `kubectl apply|create|delete|replace|diff`, and after `-k`;
 *   - the build context folder of `docker build`;
 *   - a file after `--config`, `--baseline` or `--env-file`;
 *   - the sources of `cp` and the files of `cat`;
 *   - a file read with `<`;
 *   - the files or folders of `node --test`, `pytest`, `vitest run` and `go run`.
 *
 * Read, never run: every tracked `*.sh`, every Makefile and the `scripts` of
 * every package.json. A path is resolved against the folder the command runs
 * in: the repository's root (or, for a script, its own folder, since scripts are
 * run both ways), a folder changed into before it, or a variable the same file
 * sets to a literal or to the usual script-folder / repository-root idiom.
 *
 * A path that depends on an argument, the environment or a command's output is
 * counted as unresolved and not judged. A path the same script, or a script it
 * calls, creates earlier (a generated .env, a download, a temporary file) is
 * recorded as made at run time, with the line that makes it. Every other path
 * must exist; those that do not are in KNOWN_GAPS, and the test fails on a
 * missing path that is not listed and on a listed path that is no longer missing.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const REPO_ABS = resolve(REPO_ROOT);

interface Gap {
  file: string;
  line: number;
  /** The missing path, relative to the repository's root. */
  path: string;
}

/** Inputs that are missing today. */
const KNOWN_GAPS: readonly Gap[] = [
  { file: 'infrastructure/deployment/aws/deploy.sh', line: 421, path: 'apps/backend/Dockerfile' },
  { file: 'infrastructure/deployment/aws/deploy.sh', line: 430, path: 'apps/web/Dockerfile' },
  { file: 'infrastructure/deployment/azure/deploy.sh', line: 222, path: 'apps/backend/Dockerfile' },
  { file: 'infrastructure/deployment/azure/deploy.sh', line: 232, path: 'apps/web/Dockerfile' },
  { file: 'tests/Makefile', line: 45, path: 'sdk/python/tests/unit' },
  { file: 'tests/Makefile', line: 61, path: 'sdk/python/tests/integration' },
];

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

interface Ctx {
  file: string;
  kind: 'shell' | 'make' | 'npm';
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


// ---------------------------------------------------------------- references

interface Ref {
  file: string;
  line: number;
  kind: 'shell' | 'make' | 'npm';
  /** The form that names it, such as `docker compose -f`. */
  form: string;
  raw: string;
  /** Candidate absolute paths; null when the path is not resolved. */
  candidates: string[] | null;
  /** For a path after a `cd` the test cannot resolve: that folder's text plus the path. */
  symKey?: string;
  why?: string;
  /** Match any tracked file whose path contains the text (vitest filters). */
  filter?: boolean;
}

interface Made {
  line: number;
  candidates: string[] | null;
  symKey?: string;
  /** For a path built from a variable: the literal ending, such as `/capture.txt`. */
  tail?: string;
}

interface Cwd {
  abs: string | null;
  /** Text of the folder when abs is not known. */
  token: string;
}

interface Analysis {
  refs: Ref[];
  made: Made[];
  /** Files the text runs, sources or hands to an interpreter, as candidates. */
  calls: string[][];
}

const SKIP_PREFIX = new Set(['sudo', 'exec', 'then', 'do', 'else', 'elif', 'if', 'while', 'until', '!', 'time', 'command', 'env', '{', 'nohup', 'timeout']);
const URL_OR_FLAG = /^(-|[a-z][a-z0-9+.-]*:\/\/)/i;

function locate(raw: string, ctx: Ctx, cwd: Cwd, known: boolean): Pick<Ref, 'candidates' | 'symKey' | 'why'> {
  const r = expand(raw, ctx, cwd.abs);
  if (!('value' in r)) return { candidates: null, why: r.why };
  const v = r.value;
  if (v === '') return { candidates: null, why: 'is empty' };
  if (v.startsWith('/')) return { candidates: [normalize(v)] };
  const cands: string[] = [];
  if (cwd.abs) cands.push(resolve(cwd.abs, v));
  else if (ctx.kind === 'shell' && !known) cands.push(resolve(REPO_ABS, v), resolve(ctx.dir, v));
  if (!cands.length) return { candidates: null, symKey: `${cwd.token}|${normalize(v)}`, why: 'follows a cd the test cannot resolve' };
  return { candidates: [...new Set(cands)] };
}

const COMPOSE_VALUE_FLAGS = new Set(['-p', '--project-name', '--profile', '--project-directory', '--ansi', '--parallel', '--progress']);
const BUILD_VALUE_FLAGS = new Set([
  '-t', '--tag', '-f', '--file', '--build-arg', '--target', '--platform', '--label', '--cache-from', '--cache-to', '--secret', '--ssh',
  '--output', '-o', '--network', '--progress', '--provenance', '--sbom', '--builder', '--iidfile', '--add-host', '--ulimit', '--memory', '-m',
  '--metadata-file', '--shm-size', '--cpu-shares', '--build-context', '--attest', '--load-flag',
]);
const PYTEST_VALUE_FLAGS = new Set(['-m', '-k', '-p', '-c', '-o', '--rootdir', '--junitxml', '--cov', '--cov-report', '--durations', '--maxfail', '--tb', '-n', '--deselect', '--ignore', '--ignore-glob', '--timeout', '--cov-config', '--log-level', '-W', '--import-mode', '--basetemp']);
const KUBECTL_FILE_VERBS = new Set(['apply', 'create', 'delete', 'replace', 'diff', 'kustomize']);

/** Words of a command that are the file of an input redirection `< file`. */
function redirectInputs(words: string[]): string[] {
  const out: string[] = [];
  for (let i = 0; i < words.length; i++) {
    const w = words[i];
    if (w === '<' && words[i + 1] !== undefined && !words[i + 1].startsWith('<')) out.push(words[i + 1]);
    else if (/^<[^<(&]/.test(w)) out.push(w.slice(1));
  }
  return out;
}

/** Words of a command that are the file an output redirection `> file` writes. */
function redirectOutputs(words: string[]): string[] {
  const out: string[] = [];
  for (let i = 0; i < words.length; i++) {
    const w = words[i];
    const m = /^\d*(?:>>?|&>>?)(?!&)(.*)$/.exec(w);
    if (!m) continue;
    if (m[1] === '' && words[i + 1] !== undefined) out.push(words[i + 1]);
    else if (m[1] !== '') out.push(m[1]);
  }
  return out;
}

function analyze(cmds: Cmd[], ctx: Ctx, startCwd: string | null, startKnown: boolean, resetEachLine = false): Analysis {
  const refs: Ref[] = [];
  const made: Made[] = [];
  const calls: string[][] = [];
  /** Files an earlier `[ -f X ]` tests for, with the line: a read under that test is guarded. */
  const tested: { raw: string; line: number }[] = [];
  const start: Cwd = { abs: startCwd, token: startCwd ?? '?' };
  let cwd = start;
  let known = startKnown;
  const stack: { cwd: Cwd; known: boolean }[] = [];
  let lastLine = -1;
  for (const cmd of cmds) {
    if (resetEachLine && cmd.line !== lastLine) {
      cwd = start;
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
    const line = cmd.line;
    const addMade = (word: string) => {
      const l = locate(word, ctx, cwd, known);
      if (l.candidates || l.symKey) made.push({ line, candidates: l.candidates, symKey: l.symKey });
      else {
        const t = /\$(?:\{[^}]*\}|[A-Za-z_0-9]+)(\/[^$]+)$/.exec(unquote(word));
        if (t) made.push({ line, candidates: null, tail: t[1] });
      }
    };
    // redirections: input files are references, output files are made
    const arith = /^(\(\(|\[|\[\[|for|test)$/.test(cmd.words[0]) || cmd.words[0].startsWith('((');
    for (const f of arith ? [] : redirectInputs(cmd.words)) {
      if (!URL_OR_FLAG.test(unquote(f)) && !/^\/dev\//.test(unquote(f))) refs.push({ file: ctx.file, line, kind: ctx.kind, form: '<', raw: f, ...locate(f, ctx, cwd, known) });
    }
    for (const f of redirectOutputs(cmd.words)) if (!/^\/dev\//.test(unquote(f))) addMade(f);
    const w: string[] = [];
    for (let i = 0; i < cmd.words.length; i++) {
      const x = cmd.words[i];
      if (/^\d*(>>?|<|&>>?)&?/.test(x)) {
        if (/^\d*(>>?|<|&>>?)&?$/.test(x)) i++;
        continue;
      }
      w.push(x);
    }
    while (w.length) {
      const m = /^([A-Za-z_][A-Za-z0-9_]*)=(.*)$/s.exec(w[0]);
      if (m) {
        const r = expand(m[2], ctx, cwd.abs);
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
    if (head === '[' || head === '[[' || head === 'test') {
      w.forEach((x, i) => {
        if (/^-[fedrsL]$/.test(unquote(x)) && w[i + 1] !== undefined) tested.push({ raw: unquote(w[i + 1]), line: cmd.line });
      });
    }
    const args = w.slice(1);
    const ua = args.map(unquote);
    const ref = (form: string, word: string, filter = false) => {
      const u = unquote(word);
      if (u === '-' || URL_OR_FLAG.test(u)) return;
      const loc = locate(word, ctx, cwd, known);
      if (tested.some((t) => t.raw === u && t.line <= line)) {
        refs.push({ file: ctx.file, line, kind: ctx.kind, form, raw: word, filter, candidates: null, why: 'is read only after a test that the file exists' });
        return;
      }
      refs.push({ file: ctx.file, line, kind: ctx.kind, form, raw: word, filter, ...loc });
    };
    /** Positional (non-flag) words after index `from`, skipping flags that take a value. */
    const positional = (from: number, valueFlags: Set<string>): string[] => {
      const out: string[] = [];
      for (let i = from; i < args.length; i++) {
        const a = ua[i];
        if (a === '--') continue;
        if (valueFlags.has(a)) {
          i++;
          continue;
        }
        if (a.startsWith('-')) continue;
        out.push(args[i]);
      }
      return out;
    };
    /** Values of the given flags in `--flag value` and `--flag=value` forms. */
    const flagValues = (flags: string[], upTo = args.length): string[] => {
      const out: string[] = [];
      for (let i = 0; i < upTo; i++) {
        if (flags.includes(ua[i]) && args[i + 1] !== undefined) {
          out.push(args[i + 1]);
          i++;
          continue;
        }
        const m = /^(--[a-z-]+|-f)=(.+)$/s.exec(ua[i]);
        if (m && flags.includes(m[1])) out.push(args[i].slice(args[i].indexOf('=') + 1));
      }
      return out;
    };

    if (head === 'cd') {
      if (args[0] === undefined || ua[0] === '-') {
        if (args[0] !== undefined) cwd = { abs: null, token: '?-' };
        continue;
      }
      const l = locate(args[0], ctx, cwd, known);
      if (l.candidates) {
        const hit = l.candidates.find((c) => existsSync(c)) ?? l.candidates[0];
        cwd = { abs: hit, token: hit };
      } else {
        cwd = { abs: null, token: `${cwd.token}/${unquote(args[0])}` };
      }
      known = true;
      continue;
    }

    // calls to scripts, for the files they make
    if (head === 'source' || head === '.') {
      if (args[0] !== undefined) {
        const l = locate(args[0], ctx, cwd, known);
        if (l.candidates) calls.push(l.candidates);
      }
    } else if (['bash', 'sh'].includes(head) && args[0] !== undefined && !ua[0].startsWith('-')) {
      const l = locate(args[0], ctx, cwd, known);
      if (l.candidates) calls.push(l.candidates);
    } else if (/\.sh$/.test(head)) {
      const l = locate(w[0], ctx, cwd, known);
      if (l.candidates) calls.push(l.candidates);
    }

    // files a command makes
    if (head === 'mkdir' || head === 'touch') for (const p of positional(0, new Set(['-m']))) addMade(p);
    else if (head === 'tee') for (const p of positional(0, new Set())) addMade(p);
    else if (head === 'curl') for (const p of flagValues(['-o', '--output'])) addMade(p);
    else if (head === 'wget') for (const p of flagValues(['-O', '--output-document'])) addMade(p);
    else if (head === 'mv' || head === 'ln' || head === 'cp' || head === 'install') {
      const p = positional(0, new Set(['-t']));
      if (p.length >= 2) addMade(p[p.length - 1]);
    } else if (head === 'sed' && ua.some((a) => /^-[a-zA-Z]*i/.test(a))) {
      /* edits in place: the file must exist already */
    }

    // --- references
    const isCompose = head === 'docker-compose' || (head === 'docker' && ua[0] === 'compose');
    const isBuild = head === 'docker' && (ua[0] === 'build' || (ua[0] === 'buildx' && ua[1] === 'build') || (ua[0] === 'image' && ua[1] === 'build'));
    const isKubectl = head === 'kubectl' || (head === 'oc');
    if (isCompose) {
      // flags before the subcommand only: after it `-f` means follow
      const from = head === 'docker' ? 1 : 0;
      let end = args.length;
      for (let i = from; i < args.length; i++) {
        if (COMPOSE_VALUE_FLAGS.has(ua[i])) {
          i++;
          continue;
        }
        if (ua[i] === '-f' || ua[i] === '--file' || ua[i] === '--env-file') {
          i++;
          continue;
        }
        if (!ua[i].startsWith('-')) {
          end = i;
          break;
        }
      }
      for (const v of flagValues(['-f', '--file'], end)) ref('docker compose -f', v);
      for (const v of flagValues(['--env-file'], end)) ref('--env-file', v);
    } else if (isBuild) {
      for (const v of flagValues(['-f', '--file'])) ref('docker build -f', v);
      const sub = ua[0] === 'build' ? 1 : 2;
      const ctxWords = positional(sub, BUILD_VALUE_FLAGS);
      if (ctxWords.length) ref('docker build context', ctxWords[ctxWords.length - 1]);
    } else if (isKubectl) {
      const verb = ua.find((a) => !a.startsWith('-'));
      if (verb && KUBECTL_FILE_VERBS.has(verb)) {
        for (const v of flagValues(['-f', '--filename'])) ref('kubectl -f', v);
        for (const v of flagValues(['-k', '--kustomize'])) ref('kubectl -k', v);
      }
    } else if (head === 'psql') {
      for (const v of flagValues(['-f', '--file'])) ref('psql -f', v);
    } else if (head === 'cat') {
      for (const p of positional(0, new Set())) ref('cat', p);
    } else if (head === 'cp') {
      const p = positional(0, new Set(['-t', '--target-directory']));
      if (!ua.includes('-t') && p.length >= 2) for (const s of p.slice(0, -1)) ref('cp', s);
    } else if (head === 'node' && ua.includes('--test')) {
      const at = ua.indexOf('--test');
      for (const p of positional(at + 1, new Set(['--test-name-pattern', '--test-reporter', '--import', '-r', '--require']))) ref('node --test', p);
    } else if (head === 'pytest' || ((head === 'python' || head === 'python3') && ua[0] === '-m' && ua[1] === 'pytest')) {
      const sub = head === 'pytest' ? 0 : 2;
      for (const p of positional(sub, PYTEST_VALUE_FLAGS)) {
        const path = unquote(p).split('::')[0];
        if (path) ref('pytest', path);
      }
    } else if (head === 'vitest' || head === 'npx' || head === 'pnpm' || head === 'yarn') {
      const at = ua.indexOf('vitest');
      const sub = head === 'vitest' ? 0 : at + 1;
      if ((head === 'vitest' || at >= 0) && ua[sub] === 'run') {
        for (const p of positional(sub + 1, new Set(['--reporter', '--outputFile', '--exclude', '-t', '--testNamePattern', '--root', '-r', '--project', '--shard']))) {
          if (/[/.]/.test(unquote(p))) ref('vitest run', p, true);
        }
      }
    } else if (head === 'go' && ua[0] === 'run') {
      for (const p of positional(1, new Set(['-tags', '-ldflags', '-o', '-C', '-mod', '-gcflags']))) {
        const u = unquote(p);
        if (/^(\.|\$)/.test(u) && !u.endsWith('...')) ref('go run', p);
        break; // the rest are the program's arguments
      }
    }
    // --config, --baseline and --env-file of any command
    if (!isCompose) {
      for (const v of flagValues(['--config', '--baseline', '--env-file'])) {
        const flag = ua.find((a) => ['--config', '--baseline', '--env-file'].includes(a) || /^--(config|baseline|env-file)=/.test(a)) ?? '--config';
        ref(flag.split('=')[0], v);
      }
    }
  }
  return { refs, made, calls };
}

function shellAnalysis(file: string, text: string): Analysis {
  const ctx: Ctx = { file, kind: 'shell', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const cmds = parseShell(text);
  // case labels like `foo/*)` come out as a command followed by a `)` marker: drop them
  const kept = cmds.filter((c, i) => !(c.marker === undefined && cmds[i + 1]?.marker === ')' && cmds[i + 1].line === c.line && !c.words[0].includes('=') && /\*|\|/.test(c.words[0])));
  return analyze(kept, ctx, REPO_ABS, false);
}

function makeAnalysis(file: string, text: string): Analysis {
  const ctx: Ctx = { file, kind: 'make', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const raw = text.split('\n');
  for (const l of raw) {
    const m = /^([A-Za-z_][A-Za-z0-9_]*)\s*[:?]?=\s*(.*?)\s*$/.exec(l);
    if (m) ctx.vars.set(m[1], m[2]);
  }
  ctx.vars.set('CURDIR', ctx.dir);
  const out: Analysis = { refs: [], made: [], calls: [] };
  const mk = (s: string) => s.replace(/\$\(([A-Za-z_][A-Za-z0-9_]*)\)/g, '${$1}').replace(/\$\$/g, '$');
  for (let i = 0; i < raw.length; i++) {
    if (!raw[i].startsWith('\t')) continue;
    const start = i;
    let l = raw[i];
    while (/\\\s*$/.test(l) && i + 1 < raw.length) l = l.replace(/\\\s*$/, '\n') + raw[++i].replace(/^\t/, '');
    const body = mk(l.replace(/^\t[@\-+]*/, ''));
    const vars = new Map<string, string>();
    for (const [k, v] of ctx.vars) {
      const r = expand(mk(v), { ...ctx, vars }, ctx.dir);
      vars.set(k, 'value' in r ? r.value : `\${${k}}`);
    }
    const a = analyze(parseShell(body, start + 1), { ...ctx, vars }, ctx.dir, true, true);
    out.refs.push(...a.refs);
    out.made.push(...a.made);
    out.calls.push(...a.calls);
  }
  return out;
}

function npmAnalysis(file: string, text: string): Analysis {
  const ctx: Ctx = { file, kind: 'npm', dir: join(REPO_ABS, dirname(file)), vars: new Map() };
  const pkg = JSON.parse(text) as { scripts?: Record<string, string> };
  const lines = text.split('\n');
  const out: Analysis = { refs: [], made: [], calls: [] };
  for (const [name, body] of Object.entries(pkg.scripts ?? {})) {
    const idx = lines.findIndex((l) => l.includes(JSON.stringify(name) + ':'));
    const line = idx < 0 ? 1 : idx + 1;
    const cmds = parseShell(body, line).map((c) => ({ ...c, line }));
    const a = analyze(cmds, ctx, ctx.dir, true, true);
    out.refs.push(...a.refs);
    out.made.push(...a.made);
    out.calls.push(...a.calls);
  }
  return out;
}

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

function analyzeFile(file: string): Analysis | null {
  const text = readFileSync(join(REPO_ABS, file), 'utf8');
  if (file.endsWith('.sh')) return shellAnalysis(file, text);
  if (isMakefile(file)) return makeAnalysis(file, text);
  if (file === 'package.json' || file.endsWith('/package.json')) return npmAnalysis(file, text);
  return null;
}

// ---------------------------------------------------------------- judging

type Verdict =
  | { kind: 'judged'; ref: Ref; path: string; exists: boolean }
  | { kind: 'unresolved'; ref: Ref }
  | { kind: 'made'; ref: Ref; madeLine: number; madeIn: string }
  | { kind: 'outside'; ref: Ref };

const isAncestorOrSame = (made: string, p: string) => p === made || p.startsWith(made + sep);

function judge(ref: Ref, own: Analysis, callees: { file: string; a: Analysis }[], tracked: string[]): Verdict {
  if (!ref.candidates && !ref.symKey) return { kind: 'unresolved', ref };
  for (const m of own.made) {
    if (m.line > ref.line) continue;
    if (ref.symKey && m.symKey) {
      const [mt, mp] = [m.symKey.slice(0, m.symKey.indexOf('|')), m.symKey.slice(m.symKey.indexOf('|') + 1)];
      const [rt, rp] = [ref.symKey.slice(0, ref.symKey.indexOf('|')), ref.symKey.slice(ref.symKey.indexOf('|') + 1)];
      if (mt === rt && isAncestorOrSame(mp, rp)) return { kind: 'made', ref, madeLine: m.line, madeIn: ref.file };
    }
    if (ref.candidates && m.candidates && ref.candidates.some((c) => m.candidates!.some((mc) => isAncestorOrSame(mc, c)))) {
      return { kind: 'made', ref, madeLine: m.line, madeIn: ref.file };
    }
  }
  if (ref.candidates) {
    for (const m of own.made) {
      if (m.line <= ref.line && m.tail && ref.candidates.some((c) => c.endsWith(m.tail!))) {
        return { kind: 'made', ref, madeLine: m.line, madeIn: ref.file };
      }
    }
    for (const c of callees) {
      for (const m of c.a.made) {
        if (m.candidates && ref.candidates.some((rc) => m.candidates!.some((mc) => isAncestorOrSame(mc, rc)))) {
          return { kind: 'made', ref, madeLine: m.line, madeIn: c.file };
        }
      }
    }
  }
  if (!ref.candidates) return { kind: 'unresolved', ref: { ...ref, why: ref.why ?? 'follows a cd the test cannot resolve' } };
  const inTree = ref.candidates.filter((c) => c === REPO_ABS || c.startsWith(REPO_ABS + sep));
  if (!inTree.length) return { kind: 'outside', ref };
  const rel = relative(REPO_ABS, inTree[0]) || '.';
  let exists = inTree.some((c) => existsSync(c));
  if (!exists && ref.filter) {
    const needle = relative(REPO_ABS, inTree[inTree.length - 1]);
    exists = tracked.some((t) => t.includes(needle));
  }
  return { kind: 'judged', ref, path: rel, exists };
}

interface Report {
  verdicts: Verdict[];
}

function collect(): Report {
  const tracked = trackedFiles();
  const analyses = new Map<string, Analysis>();
  for (const f of tracked) {
    const a = analyzeFile(f);
    if (a) analyses.set(f, a);
  }
  const verdicts: Verdict[] = [];
  for (const [file, a] of analyses) {
    const callees: { file: string; a: Analysis }[] = [];
    for (const cands of a.calls) {
      for (const c of cands) {
        const rel = relative(REPO_ABS, c);
        const ca = analyses.get(rel);
        if (ca && rel !== file) {
          callees.push({ file: rel, a: ca });
          break;
        }
      }
    }
    for (const r of a.refs) verdicts.push(judge(r, a, callees, tracked));
  }
  return { verdicts };
}

const gapKey = (file: string, line: number, path: string) => `${file}:${line} ${path}`;

describe('files the scripts, Makefiles and npm scripts pass to commands as input', () => {
  const { verdicts } = collect();
  const judged = verdicts.filter((v): v is Extract<Verdict, { kind: 'judged' }> => v.kind === 'judged');
  const unresolved = verdicts.filter((v): v is Extract<Verdict, { kind: 'unresolved' }> => v.kind === 'unresolved');
  const made = verdicts.filter((v): v is Extract<Verdict, { kind: 'made' }> => v.kind === 'made');

  it('judges paths and reports what it did not judge', () => {
    console.info(
      `script-input-files: ${judged.length} judged, ${unresolved.length} unresolved, ${made.length} made at run time, ` +
        `${judged.filter((j) => !j.exists).length} missing\n` +
        `unresolved:\n${unresolved.map((u) => `  ${u.ref.file}:${u.ref.line} ${u.ref.form} ${u.ref.raw} (${u.ref.why})`).join('\n')}\n` +
        `made at run time:\n${made.map((m) => `  ${m.ref.file}:${m.ref.line} ${m.ref.form} ${m.ref.raw} (made by ${m.madeIn}:${m.madeLine})`).join('\n')}`,
    );
    expect(judged.length).toBeGreaterThan(0);
    for (const m of made) expect(m.madeLine).toBeGreaterThan(0);
  });

  it('reads every form it is meant to read', () => {
    const forms = new Set(verdicts.map((v) => v.ref.form));
    for (const f of ['docker compose -f', 'cat', 'cp', '<']) expect([...forms]).toContain(f);
  });

  it('finds the compose file scripts/quickstart.sh passes, and its env file if it passes one', () => {
    const q = verdicts.filter((v) => v.ref.file === 'scripts/quickstart.sh');
    const text = readFileSync(join(REPO_ABS, 'scripts/quickstart.sh'), 'utf8');
    if (/docker compose[^\n]* -f /.test(text)) {
      expect(q.some((v) => v.ref.form === 'docker compose -f' && /docker-compose\.quickstart\.yml$/.test(unquote(v.ref.raw)))).toBe(true);
    }
    if (/--env-file/.test(text)) expect(q.some((v) => v.ref.form === '--env-file')).toBe(true);
  });

  it('reports a file that does not exist in a script text it is given', () => {
    const text = [
      '#!/bin/bash',
      'docker compose -f no-such-compose-file.yml up -d',
      'cat no-such-input.txt',
      'psql -f no-such-dir/query.sql',
      'touch made-here.txt',
      'cat made-here.txt',
    ].join('\n');
    const a = shellAnalysis('scripts/fixture-for-the-test.sh', text);
    const vs = a.refs.map((r) => judge(r, a, [], []));
    const missing = vs.filter((v) => v.kind === 'judged' && !v.exists).map((v) => (v as { path: string }).path);
    expect(missing.sort()).toEqual(['no-such-compose-file.yml', 'no-such-dir/query.sql', 'no-such-input.txt']);
    expect(vs.filter((v) => v.kind === 'made').length).toBe(1);
  });

  it('finds every judged path in the tree, apart from the listed gaps', () => {
    const listed = new Set(KNOWN_GAPS.map((g) => gapKey(g.file, g.line, g.path)));
    const found = new Set(judged.filter((j) => !j.exists).map((j) => gapKey(j.ref.file, j.ref.line, j.path)));
    const unlisted = [...found].filter((k) => !listed.has(k));
    const fixed = [...listed].filter((k) => !found.has(k));
    expect({ unlisted, fixed }).toEqual({ unlisted: [], fixed: [] });
  });
});
