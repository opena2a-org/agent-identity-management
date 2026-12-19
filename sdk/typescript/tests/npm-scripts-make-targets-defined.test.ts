import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Every npm script and every make target the tree's own automation calls by
 * name is defined where the call runs.
 *
 * A script renamed in one package.json leaves a Dockerfile, a compose command or
 * a helper script calling a name that no longer exists, and a contributor or an
 * operator meets that as a failed build or a failed quick start.
 *
 * The files read (tracked files; node_modules, build output and .github left
 * out). Nothing is run: no npm, make, turbo or Docker is needed.
 *   - the shell scripts under scripts/, infrastructure/scripts/ and tests/
 *     (`*.sh`, `*.bash`, or a shell shebang);
 *   - every Makefile (its recipe lines);
 *   - every Dockerfile (`RUN`, `CMD`, `ENTRYPOINT`), and the `command`,
 *     `entrypoint` and healthcheck `test` of every compose file's services;
 *   - the `scripts` of every package.json;
 *   - turbo.json (its task names and the tasks their `dependsOn` names).
 *
 * The calls: `npm run <name>` (also `run-script`, and with `--workspace`, `-w`,
 * `--workspaces` or `--prefix`), the `npm test` and `npm start` shorthands,
 * `turbo run <task>`, the tasks turbo.json names, and `make <target>` (also
 * `$(MAKE) <target>` and `make -C <dir> <target>`). A call with `--if-present`
 * cannot fail on a missing script and is not judged; a name built from a
 * variable is not judged.
 *
 * The folder a call runs in, where the file says so: a `cd` (also to a folder
 * built from `$(dirname "$0")`, `git rev-parse --show-toplevel` or a Makefile
 * variable), `make -C`, `npm --prefix`, `npm --workspace`, the folder of the
 * package.json whose script makes the call, the folder of the Makefile whose
 * recipe makes it, or a Dockerfile `WORKDIR`, read back to the tree's folder
 * through the `COPY` lines that filled it (the build context taken from the
 * compose file that builds the Dockerfile, else the nearest folder holding
 * every `COPY` source). npm, like npm itself, takes the nearest package.json at
 * or above that folder; make takes the Makefile in it. A turbo task must be a
 * script of at least one workspace package of the package.json that holds the
 * workspaces (`pkg#task` of that package, `//#task` of the root).
 *
 * The weaker rule: where the folder cannot be read from the file (a script that
 * never says where it runs, a compose service built from no Dockerfile here, a
 * `cd` to a folder held in an unknown variable), a name is accepted when any
 * package.json (for npm and turbo) or any Makefile (for make) in the tree
 * defines it. WEAKER_RULE_CALLS names the calls judged by it; today there are
 * none, and the test fails when one appears or goes, so this list stays true.
 *
 * Calls with no definition are listed in KNOWN_GAPS; the test fails on a gap
 * that is not listed and on a listed one that is no longer a gap. The scripts,
 * Makefiles, Dockerfiles and package.json files are read only here.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

interface Gap {
  /** The file that makes the call, from the repository's root. */
  file: string;
  /** The call, as `npm run <name>`, `npm test`, `make <target>`, `turbo run <task>` or `tasks.<task>`. */
  call: string;
  /** Where the name is missing. */
  missing: string;
}

/** The gaps found today. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'tests/Makefile',
    call: 'npm run coverage',
    missing: 'sdk/typescript/package.json',
  },
  {
    file: 'package.json',
    call: 'turbo run clean',
    missing: 'the workspace packages of package.json (apps/*, packages/*)',
  },
  {
    file: 'turbo.json',
    call: 'tasks.clean',
    missing: 'the workspace packages of package.json (apps/*, packages/*)',
  },
];

/** The calls judged by the weaker rule today (see the comment at the top). */
const WEAKER_RULE_CALLS: readonly { file: string; call: string }[] = [];

// ---------------------------------------------------------------- the tree

interface Repo {
  files: string[];
  read: (path: string) => string | null;
}

const LEFT_OUT_DIRS = new Set(['node_modules', 'dist', 'build', 'out', '.next', '.turbo', 'coverage']);
const leftOut = (path: string) => path.startsWith('.github/') || path.split('/').slice(0, -1).some((d) => LEFT_OUT_DIRS.has(d));

function realRepo(): Repo {
  const files = execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)));
  return {
    files,
    read: (path) => {
      const full = join(REPO_ROOT, path);
      return existsSync(full) ? readFileSync(full, 'utf8') : null;
    },
  };
}

const MAKEFILE_NAMES = ['GNUmakefile', 'makefile', 'Makefile'];

function dirOf(path: string): string {
  const d = posix.dirname(path);
  return d === '.' ? '' : d;
}
const under = (dir: string, name: string) => (dir === '' ? name : `${dir}/${name}`);
const pkgPath = (dir: string) => under(dir, 'package.json');

/** A tree path from a folder and a relative path, or null when it leaves the tree. */
function joinTree(from: string, path: string): string | null {
  const joined = posix.normalize(posix.join(from === '' ? '.' : from, path)).replace(/\/+$/, '');
  if (joined === '..' || joined.startsWith('../')) return null;
  return joined === '.' ? '' : joined;
}

interface Package {
  scripts: Set<string>;
  name: string | null;
  workspaces: string[];
}

interface Tree {
  files: Set<string>;
  dirs: Set<string>;
  packages: Map<string, Package>;
  makefiles: Map<string, Set<string>>;
}

function makeTargets(text: string): Set<string> {
  const targets = new Set<string>();
  for (const line of text.replace(/\\\r?\n/g, ' ').split(/\r?\n/)) {
    if (line.startsWith('\t')) continue;
    if (/^\s*(ifn?eq|ifn?def|else|endif|include|-include|sinclude|define|endef|export|override|undefine)\b/.test(line)) continue;
    const rule = /^([^\s:#=][^:#=]*?)\s*::?(?!=)/.exec(line);
    if (!rule) continue;
    for (const target of rule[1].trim().split(/\s+/)) {
      if (target.startsWith('.') || target.includes('%') || target.includes('$')) continue;
      targets.add(target);
    }
  }
  return targets;
}

function treeOf(repo: Repo): Tree {
  const files = new Set(repo.files);
  const dirs = new Set<string>(['']);
  const packages = new Map<string, Package>();
  const makefiles = new Map<string, Set<string>>();
  for (const file of repo.files) {
    for (let d = dirOf(file); d !== '' && !dirs.has(d); d = dirOf(d)) dirs.add(d);
    if (leftOut(file)) continue;
    const name = posix.basename(file);
    if (name === 'package.json') {
      const text = repo.read(file);
      if (text === null) continue;
      const parsed = JSON.parse(text) as { scripts?: Record<string, unknown>; name?: unknown; workspaces?: unknown };
      const ws = Array.isArray(parsed.workspaces)
        ? parsed.workspaces
        : (parsed.workspaces as { packages?: unknown } | undefined)?.packages;
      packages.set(dirOf(file), {
        scripts: new Set(Object.keys(parsed.scripts ?? {})),
        name: typeof parsed.name === 'string' ? parsed.name : null,
        workspaces: Array.isArray(ws) ? ws.filter((w): w is string => typeof w === 'string') : [],
      });
    } else if (MAKEFILE_NAMES.includes(name)) {
      const text = repo.read(file);
      if (text !== null) makefiles.set(file, makeTargets(text));
    }
  }
  return { files, dirs, packages, makefiles };
}

function globToRegExp(glob: string): RegExp {
  const body = glob
    .replace(/\/+$/, '')
    .split('/')
    .map((seg) => (seg === '**' ? '.*' : seg.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '[^/]*')))
    .join('/');
  return new RegExp(`^${body}$`);
}

/** The folders of the workspace packages of the package.json in `root`. */
function workspaceDirs(tree: Tree, root: string): string[] {
  const pkg = tree.packages.get(root);
  if (!pkg) return [];
  const res = pkg.workspaces.map((w) => globToRegExp(joinTree(root, w) ?? '\0'));
  return [...tree.packages.keys()].filter((d) => d !== root && res.some((re) => re.test(d))).sort();
}

/** The nearest folder at or above `dir` whose package.json names workspaces. */
function workspaceRoot(tree: Tree, dir: string): string | null {
  for (let d: string | null = dir; d !== null; d = d === '' ? null : dirOf(d)) {
    if ((tree.packages.get(d)?.workspaces.length ?? 0) > 0) return d;
  }
  return null;
}

/** The nearest folder at or above `dir` with a package.json, as npm finds it. */
function nearestPackage(tree: Tree, dir: string): string | null {
  for (let d: string | null = dir; d !== null; d = d === '' ? null : dirOf(d)) {
    if (tree.packages.has(d)) return d;
  }
  return null;
}

function makefileIn(tree: Tree, dir: string): string | null {
  for (const name of MAKEFILE_NAMES) if (tree.makefiles.has(under(dir, name))) return under(dir, name);
  return null;
}

// ---------------------------------------------------------------- shell

/** A folder of the tree ('' for the root), or null when the file does not say. */
type Dir = string | null;

/** A path written as `//tree/<path>` is one this test resolved to the tree. */
const TREE = '//tree';
const treeWord = (dir: string) => (dir === '' ? TREE : `${TREE}/${dir}`);

/** Cut a shell text into simple commands, each with its words (quotes removed). */
function splitShell(text: string): { written: string; words: string[] }[] {
  const commands: { written: string; words: string[] }[] = [];
  let words: string[] = [];
  let word: string | null = null;
  let written = '';
  const endWord = () => {
    if (word !== null) words.push(word);
    word = null;
  };
  const endCommand = () => {
    endWord();
    if (words.length > 0) commands.push({ written: written.trim().replace(/\s+/g, ' '), words: dropRedirections(words) });
    words = [];
    written = '';
  };
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (c === "'" || c === '"') {
      const end = text.indexOf(c, i + 1);
      const stop = end < 0 ? text.length : end;
      word = (word ?? '') + text.slice(i + 1, stop);
      written += text.slice(i, stop + 1);
      i = stop + 1;
    } else if (c === '$' && (text[i + 1] === '(' || text[i + 1] === '{')) {
      const open = text[i + 1];
      const close = open === '(' ? ')' : '}';
      let depth = 0;
      let j = i + 1;
      for (; j < text.length; j += 1) {
        if (text[j] === open) depth += 1;
        else if (text[j] === close && --depth === 0) break;
      }
      word = (word ?? '') + text.slice(i, j + 1);
      written += text.slice(i, j + 1);
      i = j + 1;
    } else if (c === '`') {
      const end = text.indexOf('`', i + 1);
      const stop = end < 0 ? text.length : end;
      word = (word ?? '') + text.slice(i, stop + 1);
      written += text.slice(i, stop + 1);
      i = stop + 1;
    } else if (c === '\\' && i + 1 < text.length) {
      if (text[i + 1] !== '\n') word = (word ?? '') + text[i + 1];
      written += text.slice(i, i + 2);
      i += 2;
    } else if (c === '\n' || c === ';' || c === '|' || c === '&' || c === '(' || c === ')') {
      endCommand();
      i += (c === '|' || c === '&' || c === ';') && text[i + 1] === c ? 2 : 1;
    } else if (/\s/.test(c)) {
      endWord();
      written += c;
      i += 1;
    } else if (c === '#' && word === null) {
      const nl = text.indexOf('\n', i);
      i = nl < 0 ? text.length : nl;
    } else {
      word = (word ?? '') + c;
      written += c;
      i += 1;
    }
  }
  endCommand();
  return commands;
}

function dropRedirections(words: string[]): string[] {
  const out: string[] = [];
  for (let i = 0; i < words.length; i += 1) {
    if (/^\d*([<>]{1,2}|&>|>&)$/.test(words[i])) i += 1;
    else if (!/^\d*[<>]/.test(words[i]) && !/^&>/.test(words[i])) out.push(words[i]);
  }
  return out;
}

/** A word that is a name rather than a variable, a glob or an expression. */
const isName = (word: string) => /^[A-Za-z0-9_@][A-Za-z0-9_.:/@+-]*$/.test(word);

/** The tree folder a `cd` (or `-C`, `--prefix`) to `path` from `from` lands in. */
function resolveDir(from: Dir, path: string, tree: Tree, absolute: (p: string) => Dir): Dir {
  if (path === TREE || path.startsWith(`${TREE}/`)) {
    const dir = joinTree('', path.slice(TREE.length + 1) || '.');
    return dir !== null && tree.dirs.has(dir) ? dir : null;
  }
  if (path.startsWith('/')) return absolute(posix.normalize(path).replace(/(.)\/+$/, '$1'));
  if (path === '' || path === '-' || path.startsWith('~') || from === null) return null;
  if (!/^[A-Za-z0-9_.@/+-]+$/.test(path)) return null;
  const dir = joinTree(from, path);
  return dir !== null && tree.dirs.has(dir) ? dir : null;
}

/** One call by name. */
interface Call {
  file: string;
  line: number;
  kind: 'npm' | 'make' | 'turbo';
  name: string;
  /** How the call reads in a gap: `npm run x`, `npm test`, `make x`, `turbo run x`, `tasks.x`. */
  call: string;
  /** The folder it runs in; null when the file does not say (the weaker rule). */
  dir: Dir;
  /** make: a Makefile named by `-f`. turbo: a package named by `pkg#task` ('//' for the root). */
  pin?: string;
  written: string;
}

const LEADING = new Set(['sudo', 'exec', 'then', 'do', 'else', 'if', 'elif', 'while', 'until', '!', '{', 'time', 'nohup', 'command', 'env', 'npx', 'xargs']);
const NPM_VALUE_FLAGS = new Set(['--prefix', '-C', '--workspace', '-w', '--loglevel', '--registry', '--cache', '--userconfig', '--globalconfig', '--tag', '--script-shell']);
const TURBO_COMMANDS = new Set(['run', 'prune', 'login', 'logout', 'link', 'unlink', 'gen', 'generate', 'ls', 'info', 'daemon', 'telemetry', 'query', 'scan', 'boundaries', 'watch', 'bin', 'completion', 'devtools', 'docs']);

interface Where {
  file: string;
  line: number;
  written: string;
  tree: Tree;
  absolute: (p: string) => Dir;
}

function npmCalls(args: string[], cwd: Dir, at: Where): Call[] {
  let dirs: Dir[] = [cwd];
  const words: string[] = [];
  let ifPresent = false;
  const workspaceDir = (value: string): Dir => {
    if (cwd === null) return null;
    const root = workspaceRoot(at.tree, cwd);
    const members = root === null ? [] : workspaceDirs(at.tree, root);
    const byPath = resolveDir(cwd, value, at.tree, at.absolute);
    if (byPath !== null && members.includes(byPath)) return byPath;
    return members.find((d) => at.tree.packages.get(d)?.name === value) ?? null;
  };
  const workspaces: Dir[] = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') break;
    const eq = /^(--[^=]+)=(.*)$/.exec(a);
    const flag = eq ? eq[1] : a;
    const value = eq ? eq[2] : NPM_VALUE_FLAGS.has(a) ? args[(i += 1)] ?? '' : null;
    if (flag === '--prefix' || flag === '-C') dirs = [resolveDir(cwd, value ?? '', at.tree, at.absolute)];
    else if (flag === '--workspace' || flag === '-w') workspaces.push(workspaceDir(value ?? ''));
    else if (flag === '--workspaces' || flag === '-ws') {
      const root = cwd === null ? null : workspaceRoot(at.tree, cwd);
      workspaces.push(...(root === null ? [null] : workspaceDirs(at.tree, root)));
    } else if (flag === '--if-present') ifPresent = true;
    else if (!a.startsWith('-')) words.push(a);
  }
  if (workspaces.length > 0) dirs = workspaces;
  const [command, script] = words;
  let name: string | null = null;
  let call = '';
  if (command === 'test' || command === 't' || command === 'tst') [name, call] = ['test', 'npm test'];
  else if (command === 'start') [name, call] = ['start', 'npm start'];
  else if ((command === 'run' || command === 'run-script' || command === 'rum' || command === 'urn') && script !== undefined && isName(script)) {
    [name, call] = [script, `npm run ${script}`];
  }
  if (name === null || ifPresent) return [];
  return dirs.map((dir) => ({ file: at.file, line: at.line, kind: 'npm', name: name as string, call, dir, written: at.written }));
}

function makeCalls(args: string[], cwd: Dir, at: Where): Call[] {
  let dir = cwd;
  let file: string | null = null;
  const targets: string[] = [];
  const takesValue = new Set(['-C', '--directory', '-f', '--file', '--makefile', '-o', '--old-file', '-W', '--what-if', '--new-file', '-I', '--include-dir']);
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    let flag: string;
    let value: string;
    if (/^--[^=]+=/.test(a)) [flag, value] = [a.slice(0, a.indexOf('=')), a.slice(a.indexOf('=') + 1)];
    else if (takesValue.has(a)) [flag, value] = [a, args[(i += 1)] ?? ''];
    else if (/^-[CfoWI]./.test(a)) [flag, value] = [a.slice(0, 2), a.slice(2)];
    else {
      if (/^(-j|-l|--jobs|--load-average)$/.test(a) && /^\d+(\.\d+)?$/.test(args[i + 1] ?? '')) i += 1;
      else if (!a.startsWith('-') && !/^[A-Za-z_][A-Za-z0-9_]*\s*[+?:!]?=/.test(a) && isName(a)) targets.push(a);
      continue;
    }
    if (flag === '-C' || flag === '--directory') dir = resolveDir(dir, value, at.tree, at.absolute);
    else if (flag === '-f' || flag === '--file' || flag === '--makefile') file = value;
  }
  let pin: string | undefined;
  if (file !== null) {
    const path = dir === null || !isName(file) || file.startsWith('/') ? null : joinTree(dir, file);
    if (path === null) dir = null;
    else pin = path;
  }
  return targets.map((name) => ({ file: at.file, line: at.line, kind: 'make', name, call: `make ${name}`, dir, pin, written: at.written }));
}

function turboCalls(args: string[], cwd: Dir, at: Where): Call[] {
  const rest = args[0] === 'run' ? args.slice(1) : TURBO_COMMANDS.has(args[0] ?? '') ? [] : args;
  const found: Call[] = [];
  for (const a of rest) {
    if (a.startsWith('-')) break;
    if (!isName(a)) continue;
    const hash = a.indexOf('#');
    found.push({ file: at.file, line: at.line, kind: 'turbo', name: hash < 0 ? a : a.slice(hash + 1), call: `turbo run ${a}`, dir: cwd, pin: hash < 0 ? undefined : a.slice(0, hash), written: at.written });
  }
  return found;
}

interface ShellState {
  cwd: Dir;
  /** Shell variables that hold a tree folder, as `//tree/<path>`. */
  vars: Map<string, string>;
}

/** Put the folders this test can read into a shell text: `$(dirname "$0")`, the git top level, known variables. */
function substitute(text: string, selfDir: Dir, vars: Map<string, string>): string {
  let out = text.replace(/\$\{BASH_SOURCE(\[0\])?\}|\$BASH_SOURCE\b|\$\{0\}|\$0\b/g, '@SELF@');
  const self = selfDir === null ? '@UNKNOWN@' : treeWord(selfDir);
  out = out
    .replace(/\$\(\s*dirname\s+"?@SELF@"?\s*\)|`\s*dirname\s+"?@SELF@"?\s*`/g, self)
    .replace(/\$\(\s*git\s+rev-parse\s+--show-toplevel\s*\)/g, TREE);
  for (const [name, value] of vars) {
    out = out.replace(new RegExp(`\\$\\{${name}\\}|\\$${name}(?![A-Za-z0-9_])`, 'g'), value);
  }
  for (let pass = 0; pass < 4; pass += 1) {
    out = out
      .replace(/\$\(\s*cd\s+"?(\/\/tree[^"\s;&|)]*)"?\s*&&\s*pwd(\s+-P)?\s*\)/g, '$1')
      .replace(/\$\(\s*(?:realpath|readlink -f)\s+"?(\/\/tree[^"\s;&|)]*)"?\s*\)/g, '$1')
      .replace(/\$\(\s*dirname\s+"?(\/\/tree[^"\s;&|)]*)"?\s*\)/g, (_m, p: string) => posix.dirname(p));
  }
  return out.replace(/"(\/\/tree[^"\s]*)"/g, '$1');
}

/** The calls in one shell text, run from `state.cwd`; `state` carries the `cd`s and variables on. */
function shellCalls(text: string, state: ShellState, at: Omit<Where, 'written'>, selfDir: Dir): Call[] {
  const found: Call[] = [];
  for (const { written, words: all } of splitShell(substitute(text, selfDir, state.vars))) {
    let i = 0;
    let assignedOnly = true;
    while (i < all.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(all[i]) || LEADING.has(all[i]) || (i > 0 && LEADING.has(all[i - 1]) && all[i].startsWith('-')))) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*=/.test(all[i])) assignedOnly = false;
      i += 1;
    }
    if (i === all.length && assignedOnly) {
      for (const w of all) {
        const m = /^([A-Za-z_][A-Za-z0-9_]*)=(.*)$/.exec(w);
        if (!m) continue;
        const dir = resolveDir(null, m[2], at.tree, () => null);
        if (dir !== null) state.vars.set(m[1], treeWord(dir));
        else state.vars.delete(m[1]);
      }
      continue;
    }
    const command = all[i];
    const args = all.slice(i + 1);
    const where: Where = { ...at, written };
    if (command === 'cd' || command === 'pushd') state.cwd = resolveDir(state.cwd, args.find((a) => !a.startsWith('-')) ?? '', at.tree, at.absolute);
    else if (command === 'popd') state.cwd = null;
    else if (command === 'make' || command === 'gmake') found.push(...makeCalls(args, state.cwd, where));
    else if (command === 'npm') found.push(...npmCalls(args, state.cwd, where));
    else if (command === 'turbo') found.push(...turboCalls(args, state.cwd, where));
  }
  return found;
}

// ---------------------------------------------------------------- each kind of file

/** Logical lines: continuations joined, each with the line it starts on. */
function logicalLines(text: string, dropCommentsInside: boolean): { line: number; text: string }[] {
  const raw = text.split(/\r?\n/);
  const out: { line: number; text: string }[] = [];
  for (let n = 0; n < raw.length; n += 1) {
    const line = n + 1;
    let body = raw[n];
    while (/\\\s*$/.test(body) && n + 1 < raw.length) {
      n += 1;
      const next = dropCommentsInside && /^\s*#/.test(raw[n]) ? '\\' : raw[n];
      body = body.replace(/\\\s*$/, ' ') + next;
    }
    out.push({ line, text: body });
  }
  return out;
}

function scriptFileCalls(file: string, text: string, tree: Tree): Call[] {
  const found: Call[] = [];
  const state: ShellState = { cwd: null, vars: new Map() };
  let heredoc: string | null = null;
  for (const { line, text: body } of logicalLines(text, false)) {
    if (heredoc !== null) {
      if (body.trim() === heredoc) heredoc = null;
      continue;
    }
    const doc = /<<-?\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)\1/.exec(body);
    if (doc) heredoc = doc[2];
    found.push(...shellCalls(body, state, { file, line, tree, absolute: () => null }, dirOf(file)));
  }
  return found;
}

function makefileCalls(file: string, text: string, tree: Tree): Call[] {
  const dir = dirOf(file);
  const vars = new Map<string, string>([['CURDIR', treeWord(dir)]]);
  const lines = logicalLines(text, false);
  for (const { text: body } of lines) {
    const m = /^(?:override\s+|export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*(?::{1,3}|\?|\+)?=\s*(.*)$/.exec(body);
    if (m && !body.startsWith('\t')) vars.set(m[1], m[2].trim());
  }
  const expand = (s: string) => {
    let out = s;
    for (let pass = 0; pass < 5; pass += 1) {
      out = out.replace(/\$[({]([A-Za-z_][A-Za-z0-9_]*)[)}]/g, (whole, name: string) => (name === 'MAKE' ? 'make' : vars.get(name) ?? whole));
    }
    return out.replace(/\$\$/g, '$');
  };
  const found: Call[] = [];
  for (const { line, text: body } of lines) {
    if (!body.startsWith('\t')) continue;
    const recipe = expand(body.replace(/^\t[@+\-\s]*/, ''));
    found.push(...shellCalls(recipe, { cwd: dir, vars: new Map() }, { file, line, tree, absolute: () => null }, null));
  }
  return found;
}

function packageCalls(file: string, text: string, tree: Tree): Call[] {
  const parsed = JSON.parse(text) as { scripts?: Record<string, unknown> };
  const lines = text.split(/\r?\n/);
  const found: Call[] = [];
  for (const [name, value] of Object.entries(parsed.scripts ?? {})) {
    if (typeof value !== 'string') continue;
    const i = lines.findIndex((l) => l.includes(`"${name}"`) && /"\s*:\s*"/.test(l));
    found.push(...shellCalls(value, { cwd: dirOf(file), vars: new Map() }, { file, line: i < 0 ? 1 : i + 1, tree, absolute: () => null }, null));
  }
  return found;
}

function turboJsonCalls(file: string, text: string): Call[] {
  const parsed = JSON.parse(text) as { tasks?: Record<string, { dependsOn?: unknown }>; pipeline?: Record<string, { dependsOn?: unknown }> };
  const tasks = parsed.tasks ?? parsed.pipeline ?? {};
  const lines = text.split(/\r?\n/);
  const lineOf = (needle: string, after = 0) => {
    const i = lines.findIndex((l, n) => n >= after && l.includes(`"${needle}"`));
    return i < 0 ? 1 : i + 1;
  };
  const dir = dirOf(file);
  const found: Call[] = [];
  const add = (spec: string, call: string, line: number) => {
    const hash = spec.indexOf('#');
    found.push({ file, line, kind: 'turbo', name: hash < 0 ? spec : spec.slice(hash + 1), call, dir, pin: hash < 0 ? undefined : spec.slice(0, hash), written: call });
  };
  for (const [key, task] of Object.entries(tasks)) {
    const keyLine = lineOf(key);
    add(key, `tasks.${key}`, keyLine);
    const deps = Array.isArray(task?.dependsOn) ? task.dependsOn : [];
    for (const dep of deps) {
      if (typeof dep !== 'string' || dep.startsWith('$')) continue;
      add(dep.replace(/^\^/, ''), `tasks.${key}.dependsOn ${dep}`, lineOf(dep, keyLine - 1));
    }
  }
  return found;
}

/** A Dockerfile stage: its WORKDIR, and which image folders hold which tree folders. */
interface Stage {
  workdir: string | null;
  copied: { image: string; tree: string }[];
}

function imageToTree(stage: Stage, path: string, tree: Tree): Dir {
  for (let i = stage.copied.length - 1; i >= 0; i -= 1) {
    const { image, tree: from } = stage.copied[i];
    const rest = image === '/' ? path.slice(1) : path === image ? '' : path.startsWith(`${image}/`) ? path.slice(image.length + 1) : null;
    if (rest === null) continue;
    const dir = joinTree(from, rest || '.');
    return dir !== null && tree.dirs.has(dir) ? dir : null;
  }
  return null;
}

function dockerArgs(rest: string): string[] {
  const body = rest.trim();
  if (body.startsWith('[')) {
    try {
      return (JSON.parse(body) as unknown[]).map(String);
    } catch {
      // shell form
    }
  }
  return body.split(/\s+/).filter((w) => w.length > 0);
}

/** The build context of a Dockerfile: the nearest folder at or above it that holds every COPY source. */
function guessContext(file: string, lines: { text: string }[], tree: Tree): Dir {
  const sources: string[] = [];
  for (const { text } of lines) {
    const m = /^\s*(COPY|ADD)\s+(.*)$/i.exec(text);
    if (!m) continue;
    const args = dockerArgs(m[2]);
    if (args.some((a) => a.startsWith('--from='))) continue;
    const plain = args.filter((a) => !a.startsWith('--'));
    sources.push(...plain.slice(0, -1).filter((s) => !/[$*?[]/.test(s) && !/^https?:/.test(s) && !s.startsWith('/')));
  }
  if (sources.length === 0) return null;
  for (let d: string | null = dirOf(file); d !== null; d = d === '' ? null : dirOf(d)) {
    const base = d;
    if (sources.every((s) => {
      const p = joinTree(base, s);
      return p !== null && (tree.dirs.has(p) || tree.files.has(p));
    })) return d;
  }
  return null;
}

function dockerfileStages(file: string, text: string, tree: Tree, context: Dir | undefined): { calls: Call[]; stages: Map<string, Stage>; last: Stage } {
  const lines = logicalLines(text, true).filter((l) => !/^\s*#/.test(l.text));
  const ctx = context === undefined ? guessContext(file, lines, tree) : context;
  const stages = new Map<string, Stage>();
  let stage: Stage = { workdir: '/', copied: [] };
  let index = 0;
  const calls: Call[] = [];
  for (const { line, text: body } of lines) {
    const m = /^\s*([A-Za-z]+)\s+(.*)$/.exec(body);
    if (!m) continue;
    const op = m[1].toUpperCase();
    const rest = m[2];
    if (op === 'FROM') {
      const words = rest.trim().split(/\s+/).filter((w) => !w.startsWith('--'));
      const base = stages.get(words[0]);
      stage = base ? { workdir: base.workdir, copied: [...base.copied] } : { workdir: '/', copied: [] };
      stages.set(String(index), stage);
      if (words[1]?.toUpperCase() === 'AS' && words[2]) stages.set(words[2], stage);
      index += 1;
    } else if (op === 'WORKDIR') {
      const p = rest.trim();
      stage.workdir = p.includes('$') || stage.workdir === null ? null : posix.resolve(stage.workdir, p);
    } else if (op === 'COPY' || op === 'ADD') {
      const args = dockerArgs(rest);
      if (args.some((a) => a.startsWith('--from=')) || ctx === null || stage.workdir === null) continue;
      const plain = args.filter((a) => !a.startsWith('--'));
      const dest = plain[plain.length - 1];
      const srcs = plain.slice(0, -1);
      if (dest === undefined || dest.includes('$')) continue;
      const destAbs = posix.resolve(stage.workdir, dest);
      const destIsDir = dest.endsWith('/') || dest === '.' || srcs.length > 1;
      for (const src of srcs) {
        if (/[$*?[]/.test(src)) continue;
        const p = joinTree(ctx, src);
        if (p === null) continue;
        if (tree.dirs.has(p)) stage.copied.push({ image: destAbs, tree: p });
        else if (/^(package\.json|GNUmakefile|makefile|Makefile)$/.test(posix.basename(p))) stage.copied.push({ image: destIsDir ? destAbs : posix.dirname(destAbs), tree: dirOf(p) });
      }
    } else if (op === 'RUN' || op === 'CMD' || op === 'ENTRYPOINT') {
      let script = rest.replace(/^(--\S+\s+)+/, '').trim();
      if (script.startsWith('[')) {
        try {
          const argv = (JSON.parse(script) as unknown[]).map(String);
          script = /^(\/bin\/)?(ba)?sh$/.test(argv[0] ?? '') && argv[1] === '-c' ? argv.slice(2).join(' ') : argv.map((a) => (/\s/.test(a) ? `'${a}'` : a)).join(' ');
        } catch {
          // shell form
        }
      }
      const current = stage;
      const absolute = (p: string) => imageToTree(current, p, tree);
      const cwd = stage.workdir === null ? null : absolute(stage.workdir);
      calls.push(...shellCalls(script, { cwd, vars: new Map() }, { file, line, tree, absolute }, null));
    }
  }
  return { calls, stages, last: stage };
}

interface ComposeService {
  build?: string | { context?: string; dockerfile?: string; target?: string };
  command?: unknown;
  entrypoint?: unknown;
  working_dir?: unknown;
  healthcheck?: { test?: unknown };
}

/** The Dockerfiles compose files build, each with the context they build it in. */
function composeBuilds(repo: Repo, composeFiles: string[]): Map<string, string> {
  const out = new Map<string, string>();
  for (const file of composeFiles) {
    const text = repo.read(file);
    if (text === null) continue;
    for (const svc of Object.values(((load(text) as { services?: Record<string, ComposeService> } | null)?.services ?? {}))) {
      const b = buildOf(file, svc);
      if (b) out.set(b.dockerfile, b.context);
    }
  }
  return out;
}

function buildOf(file: string, svc: ComposeService | null): { context: string; dockerfile: string; target?: string } | null {
  if (!svc?.build) return null;
  const spec = typeof svc.build === 'string' ? { context: svc.build } : svc.build;
  const context = joinTree(dirOf(file), spec.context ?? '.');
  if (context === null) return null;
  const dockerfile = joinTree(context, spec.dockerfile ?? 'Dockerfile');
  return dockerfile === null ? null : { context, dockerfile, target: spec.target };
}

function composeCalls(file: string, text: string, repo: Repo, tree: Tree, contexts: Map<string, string>): Call[] {
  const services = (load(text) as { services?: Record<string, ComposeService> } | null)?.services ?? {};
  const lines = text.split(/\r?\n/);
  const found: Call[] = [];
  for (const [name, svc] of Object.entries(services)) {
    const at = lines.findIndex((l) => new RegExp(`^\\s+${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*:`).test(l));
    let cwd: Dir = null;
    let absolute: (p: string) => Dir = () => null;
    const b = buildOf(file, svc);
    const dockerText = b ? repo.read(b.dockerfile) : null;
    if (b && dockerText !== null) {
      const { stages, last } = dockerfileStages(b.dockerfile, dockerText, tree, contexts.get(b.dockerfile) ?? b.context);
      const stage = (b.target && stages.get(b.target)) || last;
      absolute = (p) => imageToTree(stage, p, tree);
      const wd = typeof svc.working_dir === 'string' ? posix.resolve(stage.workdir ?? '/', svc.working_dir) : stage.workdir;
      cwd = wd === null ? null : absolute(wd);
    }
    for (const value of [svc?.entrypoint, svc?.command, svc?.healthcheck?.test]) {
      let script: string | null = null;
      if (typeof value === 'string') script = value;
      else if (Array.isArray(value)) {
        const argv = value.map(String).filter((w, i) => !(i === 0 && (w === 'CMD' || w === 'CMD-SHELL')));
        script = /^(\/bin\/)?(ba)?sh$/.test(argv[0] ?? '') && argv[1] === '-c' ? argv.slice(2).join(' ') : argv.map((a) => (/\s/.test(a) ? `'${a}'` : a)).join(' ');
      }
      if (script !== null) found.push(...shellCalls(script, { cwd, vars: new Map() }, { file, line: at < 0 ? 1 : at + 1, tree, absolute }, null));
    }
  }
  return found;
}

// ---------------------------------------------------------------- the files read

type Kind = 'script' | 'makefile' | 'dockerfile' | 'compose' | 'package' | 'turbo';

function kindOf(path: string, repo: Repo): Kind | null {
  if (leftOut(path)) return null;
  const base = posix.basename(path);
  if (MAKEFILE_NAMES.includes(base)) return 'makefile';
  if (base === 'package.json') return 'package';
  if (base === 'turbo.json') return 'turbo';
  if (base === 'Dockerfile' || base.startsWith('Dockerfile.') || /\.[Dd]ockerfile$/.test(base)) return 'dockerfile';
  if (/^(docker-)?compose([.-][^/]*)?\.ya?ml$/.test(base)) return 'compose';
  if (/^(scripts|infrastructure\/scripts|tests)\//.test(path)) {
    if (/\.(sh|bash)$/.test(base)) return 'script';
    if (!/\.[A-Za-z0-9]+$/.test(base) && /^#!\s*\S*\b(ba|z|da)?sh\b|^#!\s*\S*env\s+(ba|z)?sh\b/.test(repo.read(path)?.slice(0, 80) ?? '')) return 'script';
  }
  return null;
}

interface Collected {
  calls: Call[];
  read: { path: string; kind: Kind }[];
  packagesWithScripts: string[];
}

function collect(repo: Repo, tree: Tree): Collected {
  const read: { path: string; kind: Kind }[] = [];
  for (const path of [...repo.files].sort()) {
    const kind = kindOf(path, repo);
    if (kind !== null) read.push({ path, kind });
  }
  const contexts = composeBuilds(repo, read.filter((r) => r.kind === 'compose').map((r) => r.path));
  const calls: Call[] = [];
  const packagesWithScripts: string[] = [];
  for (const { path, kind } of read) {
    const text = repo.read(path);
    if (text === null) continue;
    if (kind === 'script') calls.push(...scriptFileCalls(path, text, tree));
    else if (kind === 'makefile') calls.push(...makefileCalls(path, text, tree));
    else if (kind === 'dockerfile') calls.push(...dockerfileStages(path, text, tree, contexts.get(path)).calls);
    else if (kind === 'compose') calls.push(...composeCalls(path, text, repo, tree, contexts));
    else if (kind === 'turbo') calls.push(...turboJsonCalls(path, text));
    else {
      calls.push(...packageCalls(path, text, tree));
      if ((tree.packages.get(dirOf(path))?.scripts.size ?? 0) > 0) packagesWithScripts.push(path);
    }
  }
  return { calls, read, packagesWithScripts };
}

// ---------------------------------------------------------------- the check

/** Where the name is missing, or null when it is defined. */
function missingFor(c: Call, tree: Tree): string | null {
  if (c.kind === 'make') {
    const path = c.pin ?? (c.dir === null ? null : makefileIn(tree, c.dir));
    if (path !== null) return tree.makefiles.get(path)?.has(c.name) ? null : path;
    if (c.dir !== null) return `a Makefile in ${c.dir || 'the root'}`;
    return [...tree.makefiles.values()].some((t) => t.has(c.name)) ? null : 'any Makefile';
  }
  if (c.kind === 'npm') {
    if (c.dir === null) return [...tree.packages.values()].some((p) => p.scripts.has(c.name)) ? null : 'any package.json';
    const dir = nearestPackage(tree, c.dir);
    if (dir === null) return `a package.json at or above ${c.dir || 'the root'}`;
    return tree.packages.get(dir)?.scripts.has(c.name) ? null : pkgPath(dir);
  }
  const root = c.dir === null ? null : workspaceRoot(tree, c.dir);
  if (root === null) return [...tree.packages.values()].some((p) => p.scripts.has(c.name)) ? null : 'any package.json';
  const members = workspaceDirs(tree, root);
  if (c.pin !== undefined) {
    const dir = c.pin === '//' ? root : members.find((d) => tree.packages.get(d)?.name === c.pin);
    if (dir === undefined) return `a workspace package named ${c.pin}`;
    return tree.packages.get(dir)?.scripts.has(c.name) ? null : pkgPath(dir);
  }
  if (members.some((d) => tree.packages.get(d)?.scripts.has(c.name))) return null;
  return `the workspace packages of ${pkgPath(root)} (${tree.packages.get(root)?.workspaces.join(', ')})`;
}

function gapsOf(calls: Call[], tree: Tree): (Gap & { line: number; written: string })[] {
  const out: (Gap & { line: number; written: string })[] = [];
  for (const c of calls) {
    const missing = missingFor(c, tree);
    if (missing !== null) out.push({ file: c.file, call: c.call, missing, line: c.line, written: c.written });
  }
  return out;
}

const gapKey = (g: Gap) => `${g.file} | ${g.call} | ${g.missing}`;

function compareWithListed(found: (Gap & { line: number; written: string })[], listed: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listedKeys = new Set(listed.map(gapKey));
  const foundKeys = new Set(found.map(gapKey));
  return {
    unlisted: found.filter((g) => !listedKeys.has(gapKey(g))).map((g) => `${g.file}:${g.line}: \`${g.written}\` calls ${g.call}, which ${g.missing} does not define`),
    mended: listed.filter((l) => !foundKeys.has(gapKey(l))).map((l) => `${l.file}: ${l.call} (missing in ${l.missing}) is listed in KNOWN_GAPS but is no longer a gap; remove it`),
  };
}

// ---------------------------------------------------------------- tests

function sampleRepo(files: Record<string, string>): Repo {
  return { files: Object.keys(files), read: (p) => files[p] ?? null };
}

describe('npm scripts and make targets the tree\'s automation calls by name', () => {
  it('resolves the folder each call runs in and judges the name there', () => {
    const repo = sampleRepo({
      'package.json': JSON.stringify({ workspaces: ['apps/*'], scripts: { build: 'turbo run build gone', lint: 'npm run nope', top: 'x' } }),
      'turbo.json': JSON.stringify({ tasks: { build: { dependsOn: ['^build'] }, clean: {}, 'web#start': {} } }),
      'apps/web/package.json': JSON.stringify({ name: '@x/web', scripts: { build: 'x', start: 'x', dev: 'x' } }),
      'apps/api/package.json': JSON.stringify({ name: '@x/api', scripts: { build: 'x' } }),
      'apps/api/src/index.js': '',
      'tools/Makefile': 'all:\n\t$(MAKE) other\n\t$(MAKE) missing\nother:\n\techo "make nothing"\n',
      'tests/Makefile': 'SDK := ../apps/web\nrun:\n\tcd $(SDK) && npm run dev && npm run absent\n\tmake -C ../tools all\n',
      'scripts/a.sh': [
        'ROOT="$(cd "$(dirname "$0")/.." && pwd)"',
        'cd "$ROOT/apps/web"',
        'npm run dev',
        'cat <<EOF',
        'npm run inside',
        'EOF',
        'npm --prefix ../api run build',
        'npm run dev -w @x/api',
        'npm run build --workspaces',
        'npm run maybe --if-present',
        'cd "$SOMEWHERE"',
        'npm run top',
        'npm run "$X"',
      ].join('\n'),
      'infra/Dockerfile.web': 'FROM node AS deps\nWORKDIR /app\nCOPY apps/web/package.json ./\nRUN npm ci\nFROM deps AS build\nCOPY apps/web/ ./\nRUN npm run build && npm run lint\nCMD ["npm", "start"]\n',
      'docker-compose.yml': 'services:\n  web:\n    build:\n      context: .\n      dockerfile: infra/Dockerfile.web\n    command: npm run dev\n  other:\n    image: x\n    command: ["sh", "-c", "npm run top && npm run nowhere"]\n',
    });
    const tree = treeOf(repo);
    const { calls, read } = collect(repo, tree);
    expect(read.map((r) => r.kind).sort()).toEqual(['compose', 'dockerfile', 'makefile', 'makefile', 'package', 'package', 'package', 'script', 'turbo']);
    const shown = calls.map((c) => `${c.file}:${c.call}@${c.dir ?? '*'}`);
    expect(shown).toEqual(
      expect.arrayContaining([
        'scripts/a.sh:npm run dev@apps/web',
        'scripts/a.sh:npm run build@apps/api',
        'scripts/a.sh:npm run dev@apps/api',
        'scripts/a.sh:npm run build@apps/web',
        'scripts/a.sh:npm run top@*',
        'tests/Makefile:npm run dev@apps/web',
        'tests/Makefile:make all@tools',
        'tools/Makefile:make other@tools',
        'infra/Dockerfile.web:npm run build@apps/web',
        'infra/Dockerfile.web:npm start@apps/web',
        'docker-compose.yml:npm run dev@apps/web',
        'docker-compose.yml:npm run top@*',
        'package.json:turbo run build@',
        'turbo.json:tasks.build.dependsOn ^build@',
      ]),
    );
    expect(shown.filter((s) => s.includes('inside') || s.includes('maybe') || s.includes('$X'))).toEqual([]);
    expect(gapsOf(calls, tree).map(gapKey).sort()).toEqual(
      [
        'tools/Makefile | make missing | tools/Makefile',
        'tests/Makefile | npm run absent | apps/web/package.json',
        'scripts/a.sh | npm run dev | apps/api/package.json',
        'package.json | npm run nope | package.json',
        'package.json | turbo run gone | the workspace packages of package.json (apps/*)',
        'turbo.json | tasks.clean | the workspace packages of package.json (apps/*)',
        'turbo.json | tasks.web#start | a workspace package named web',
        'infra/Dockerfile.web | npm run lint | apps/web/package.json',
        'docker-compose.yml | npm run nowhere | any package.json',
      ].sort(),
    );
    const listed = gapsOf(calls, tree).slice(1);
    const { unlisted, mended } = compareWithListed(gapsOf(calls, tree), [...listed, { file: 'x', call: 'npm run y', missing: 'z' }]);
    expect(unlisted).toHaveLength(1);
    expect(mended).toHaveLength(1);
  });

  it('calls only names that are defined where the call runs, apart from the listed gaps', () => {
    const repo = realRepo();
    const tree = treeOf(repo);
    const { calls, read, packagesWithScripts } = collect(repo, tree);

    // It must not pass on nothing.
    expect(calls.filter((c) => c.kind === 'npm').length, 'no npm call was collected').toBeGreaterThan(0);
    expect(packagesWithScripts.length, 'no package.json with scripts was read').toBeGreaterThan(0);
    for (const kind of ['script', 'makefile', 'dockerfile', 'compose', 'package', 'turbo'] as const) {
      expect(read.some((r) => r.kind === kind), `no ${kind} file was read`).toBe(true);
    }
    expect(calls.some((c) => c.file.endsWith('Makefile')), 'no call was collected from a Makefile').toBe(true);
    expect(calls.some((c) => /Dockerfile/.test(c.file) && c.dir !== null), 'no Dockerfile call was read back to a folder').toBe(true);
    expect(calls.some((c) => posix.basename(c.file) === 'turbo.json'), 'no task was read from turbo.json').toBe(true);

    const weaker = [...new Set(calls.filter((c) => c.dir === null && c.pin === undefined).map((c) => `${c.file} | ${c.call}`))].sort();
    expect(weaker, 'the calls judged by the weaker rule changed; update WEAKER_RULE_CALLS and the comment at the top').toEqual(
      WEAKER_RULE_CALLS.map((c) => `${c.file} | ${c.call}`).sort(),
    );

    const { unlisted, mended } = compareWithListed(gapsOf(calls, tree), KNOWN_GAPS);
    expect(unlisted, `calls to names not defined where they run:\n${unlisted.join('\n')}`).toEqual([]);
    expect(mended, mended.join('\n')).toEqual([]);
  });
});
