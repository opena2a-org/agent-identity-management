import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * The make targets and npm scripts the root Markdown (all but README.md,
 * CHANGELOG.md and CONTRIBUTING.md) and the tracked Markdown under tests/ and
 * apps/ name are defined. README.md, CONTRIBUTING.md and tests/README.md are
 * read by docs-make-npm-targets.test.ts and left out here. The rules for
 * finding commands and resolving their directory are those of that test,
 * repeated below. Files are only read; nothing is run.
 *
 * Mismatches of today are listed in KNOWN_GAPS; the test fails on an unlisted
 * gap and on a listed gap that is mended.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

/** A make target or npm script a document names with no definition behind it, kept until it is mended. */
interface Gap {
  /** The document, relative to the repository's root. */
  file: string;
  /** The line (1-based) the command line starts on. */
  line: number;
  /** What is undefined: `make <target>` or `npm run <script>`. */
  item: string;
  /** Why it is not defined, in one line. */
  reason: string;
}

/**
 * Make targets and npm scripts with no definition today: none; no document read
 * here names a make target or npm script. Add an entry (document, line, item,
 * reason) only for a gap that cannot be mended in the change that makes it.
 */
const KNOWN_GAPS: readonly Gap[] = [];

// ---------------------------------------------------------------- the repository

/** The tracked files of a repository, and a way to read one. */
interface Repo {
  files: string[];
  read: (path: string) => string | null;
}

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

const inNodeModules = (path: string) => path.split('/').includes('node_modules');

/** The documents this test reads. */
function documents(files: string[]): string[] {
  const covered = new Set(['README.md', 'CHANGELOG.md', 'CONTRIBUTING.md', 'tests/README.md']);
  return files
    .filter((f) => /\.md$/i.test(f) && !covered.has(f) && (!f.includes('/') || /^(tests|apps)\//.test(f)))
    .filter((f) => !inNodeModules(f))
    .sort();
}

// ---------------------------------------------------------------- what the repository defines

const MAKEFILE_NAMES = ['GNUmakefile', 'makefile', 'Makefile'];

/** The targets a Makefile's rule lines define, special targets and pattern rules left out. */
function makeTargets(text: string): Set<string> {
  const targets = new Set<string>();
  const lines = text.replace(/\\\r?\n/g, ' ').split(/\r?\n/);
  for (const line of lines) {
    if (line.startsWith('\t')) continue; // a recipe line
    const rule = /^([^\s:#=][^:#=]*?)\s*::?(?!=)/.exec(line);
    if (!rule) continue;
    if (/^\s*(ifn?eq|ifn?def|else|endif|include|-include|define|endef|export|override)\b/.test(line)) continue;
    for (const target of rule[1].trim().split(/\s+/)) {
      if (target.startsWith('.') || target.includes('%') || target.includes('$')) continue;
      targets.add(target);
    }
  }
  return targets;
}

/** The scripts a package.json defines. */
function npmScripts(text: string): Set<string> {
  const parsed = JSON.parse(text) as { scripts?: Record<string, unknown> };
  return new Set(Object.keys(parsed.scripts ?? {}));
}

/** The make targets and npm scripts the tracked files of a repository define. */
interface Definitions {
  /** Each tracked Makefile, by its path, with its targets. */
  makefiles: Map<string, Set<string>>;
  /** Each tracked package.json, by its directory ('' for the root), with its scripts. */
  packages: Map<string, Set<string>>;
  /** Every directory that holds a tracked file ('' for the root). */
  dirs: Set<string>;
}

function definitionsOf(repo: Repo): Definitions {
  const makefiles = new Map<string, Set<string>>();
  const packages = new Map<string, Set<string>>();
  const dirs = new Set<string>(['']);
  for (const file of repo.files) {
    for (let d = posix.dirname(file); d !== '.' && !dirs.has(d); d = posix.dirname(d)) dirs.add(d);
    if (inNodeModules(file)) continue;
    const name = posix.basename(file);
    if (MAKEFILE_NAMES.includes(name)) {
      const text = repo.read(file);
      if (text !== null) makefiles.set(file, makeTargets(text));
    } else if (name === 'package.json') {
      const text = repo.read(file);
      if (text !== null) packages.set(dirOf(file), npmScripts(text));
    }
  }
  return { makefiles, packages, dirs };
}

/** The directory of a repository path, '' for the root. */
function dirOf(path: string): string {
  const d = posix.dirname(path);
  return d === '.' ? '' : d;
}

const under = (dir: string, name: string) => (dir === '' ? name : `${dir}/${name}`);

/** The Makefile make reads in a directory, by make's order of names, or null when there is none. */
function makefileIn(defs: Definitions, dir: string): string | null {
  for (const name of MAKEFILE_NAMES) if (defs.makefiles.has(under(dir, name))) return under(dir, name);
  return null;
}

// ---------------------------------------------------------------- the documents

/** A directory a command runs in: a repository directory ('' for the root), or null when it is not known. */
type Dir = string | null;

/** One make target or npm script a document names. */
interface Named {
  file: string;
  line: number;
  kind: 'make' | 'npm';
  /** The target or the script. */
  name: string;
  /** The directory the command runs in, when the document names it. */
  dir: Dir;
  /** For make, the Makefile `-f` names, relative to the repository's root, when it names one. */
  makefile: string | null;
  /** The command as written, whitespace collapsed. */
  written: string;
}

/** The inline code spans of one line of text. */
function codeSpans(text: string): string[] {
  const spans: string[] = [];
  let i = 0;
  while (i < text.length) {
    if (text[i] !== '`') {
      i += 1;
      continue;
    }
    let run = 1;
    while (text[i + run] === '`') run += 1;
    const fence = '`'.repeat(run);
    let close = text.indexOf(fence, i + run);
    while (close >= 0 && text[close + run] === '`') {
      let next = close;
      while (text[next] === '`') next += 1;
      close = text.indexOf(fence, next);
    }
    if (close < 0) {
      i += run;
      continue;
    }
    let content = text.slice(i + run, close);
    if (/^ .*[^ ].* $/.test(content)) content = content.slice(1, -1);
    spans.push(content);
    i = close + run;
  }
  return spans;
}

/** A piece of code a document shows, with its line; the lines of one fenced block share a block number. */
interface CodeText {
  line: number;
  text: string;
  /** The fenced block's number in the file, or null for an inline code span. */
  block: number | null;
  /** The code spans of the line just above the block's opening fence. */
  label: string[];
}

/** The code a document shows: each line of a fenced block (continued lines joined) and each inline code span. */
function codeTexts(markdown: string): CodeText[] {
  const out: CodeText[] = [];
  let fence: { char: string; length: number; block: number; label: string[] } | null = null;
  let blocks = 0;
  let continued: CodeText | null = null;
  let inComment = false;
  let previous = '';
  markdown.split(/\r?\n/).forEach((raw, index) => {
    const line = index + 1;
    if (fence) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(raw);
      if (close && close[1][0] === fence.char && close[1].length >= fence.length) {
        if (continued) out.push(continued);
        continued = null;
        fence = null;
        previous = '';
        return;
      }
      const body = raw.replace(/^\s*\$\s+/, '');
      if (continued) continued.text = `${continued.text.slice(0, -1)} ${body}`;
      else continued = { line, text: body, block: fence.block, label: fence.label };
      if (!continued.text.endsWith('\\')) {
        out.push(continued);
        continued = null;
      }
      return;
    }
    const open = /^\s{0,3}(`{3,}|~{3,})/.exec(raw);
    if (!inComment && open) {
      blocks += 1;
      fence = { char: open[1][0], length: open[1].length, block: blocks, label: codeSpans(previous) };
      return;
    }
    let kept = '';
    let rest = raw;
    while (rest.length > 0) {
      const mark = inComment ? rest.indexOf('-->') : rest.indexOf('<!--');
      if (mark < 0) {
        if (!inComment) kept += rest;
        rest = '';
      } else {
        if (!inComment) kept += rest.slice(0, mark);
        rest = rest.slice(mark + (inComment ? 3 : 4));
        inComment = !inComment;
      }
    }
    for (const span of codeSpans(kept)) out.push({ line, text: span.replace(/^\s*\$\s+/, ''), block: null, label: [] });
    if (kept.trim() !== '') previous = kept;
  });
  return out;
}

/** The commands of one line of shell: words with quotes removed, split at `&&`, `||`, `;`, `|`, `(`, `)`, comments dropped. */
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
    if (words.length > 0) commands.push({ written: written.trim().replace(/\s+/g, ' '), words });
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
    } else if (c === '\\' && i + 1 < text.length) {
      word = (word ?? '') + text[i + 1];
      written += text.slice(i, i + 2);
      i += 2;
    } else if (/\s/.test(c)) {
      endWord();
      written += c;
      i += 1;
    } else if (c === '#' && word === null) {
      break;
    } else if (c === ';' || c === '|' || c === '(' || c === ')' || (c === '&' && text[i + 1] === '&')) {
      endCommand();
      i += (c === '|' || c === '&') && text[i + 1] === c ? 2 : 1;
    } else {
      word = (word ?? '') + c;
      written += c;
      i += 1;
    }
  }
  endCommand();
  return commands;
}

/** Whether a word is a placeholder or a variable rather than a name to check. */
const isPlaceholder = (word: string) => !/^[A-Za-z0-9_][A-Za-z0-9_.:/@+-]*$/.test(word);

/**
 * The repository directory `path` names when read from `from`, or null when
 * the repository holds none there. A path read from a directory the
 * repository does not hold, or with no directory found there, is read from
 * the root.
 */
function resolveDir(from: Dir, path: string, dirs: Set<string>): Dir {
  if (path === '' || isPlaceholder(path.replace(/\/+$/, '') || '.') || path.startsWith('/') || path.startsWith('~')) {
    return null;
  }
  const bases = from === null || from === '' ? [''] : [from, ''];
  for (const base of bases) {
    const joined = posix.normalize(posix.join(base, path)).replace(/\/+$/, '');
    const dir = joined === '.' ? '' : joined;
    if (dir === '..' || dir.startsWith('../')) continue;
    if (dirs.has(dir)) return dir;
  }
  return null;
}

/** The make targets one make command names. */
function makeCommand(args: string[], cwd: Dir, dirs: Set<string>): { dir: Dir; makefile: string | null; targets: string[] } {
  let dir = cwd;
  let file: string | null = null;
  const targets: string[] = [];
  const takesValue = new Set(['-C', '--directory', '-f', '--file', '--makefile', '-o', '--old-file', '-W', '--what-if', '-I', '--include-dir']);
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    let flag: string | null = null;
    let value: string | null = null;
    if (/^--[^=]+=/.test(a)) {
      flag = a.slice(0, a.indexOf('='));
      value = a.slice(a.indexOf('=') + 1);
    } else if (takesValue.has(a)) {
      flag = a;
      value = args[i + 1] ?? null;
      i += 1;
    } else if (/^-[CfoWI]./.test(a)) {
      flag = a.slice(0, 2);
      value = a.slice(2);
    } else if (a === '-j' || a === '-l' || a === '--jobs' || a === '--load-average') {
      if (/^\d+(\.\d+)?$/.test(args[i + 1] ?? '')) i += 1;
      continue;
    } else if (a.startsWith('-')) {
      continue;
    } else if (/^[A-Za-z_][A-Za-z0-9_]*\+?:?=/.test(a)) {
      continue; // a variable for make
    } else {
      if (!isPlaceholder(a)) targets.push(a);
      continue;
    }
    if (value === null) continue;
    if (flag === '-C' || flag === '--directory') dir = resolveDir(dir, value, dirs);
    if (flag === '-f' || flag === '--file' || flag === '--makefile') file = value;
  }
  let makefile: string | null = null;
  if (file !== null && !isPlaceholder(file) && !file.startsWith('/')) {
    const joined = posix.normalize(posix.join(dir ?? '', file));
    if (!joined.startsWith('../')) makefile = joined;
  }
  return { dir, makefile, targets };
}

/** The npm script one npm command runs, or null when it runs none. */
function npmCommand(args: string[], cwd: Dir, dirs: Set<string>): { dir: Dir; script: string | null } {
  let dir = cwd;
  const words: string[] = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') {
      words.push(...args.slice(i));
      break;
    }
    if (a === '--prefix' || a === '-C') {
      dir = args[i + 1] === undefined ? null : resolveDir(dir, args[i + 1], dirs);
      i += 1;
    } else if (a.startsWith('--prefix=')) {
      dir = resolveDir(dir, a.slice('--prefix='.length), dirs);
    } else if (!a.startsWith('-')) {
      words.push(a);
    }
  }
  const [command, script] = words;
  if (command === 'test' || command === 't' || command === 'tst') return { dir, script: 'test' };
  if (command === 'start') return { dir, script: 'start' };
  if ((command === 'run' || command === 'run-script') && script !== undefined && script !== '--' && !isPlaceholder(script)) {
    return { dir, script };
  }
  return { dir, script: null };
}

/** The repository directory a fenced block starts in, when the line above it names one that holds a Makefile or package.json. */
function labelDir(label: string[], defs: Definitions): Dir {
  for (const span of label) {
    const dir = span.trim().replace(/^\.\//, '').replace(/\/+$/, '');
    if (dir === '' || !defs.dirs.has(dir)) continue;
    if (defs.packages.has(dir) || makefileIn(defs, dir) !== null) return dir;
  }
  return null;
}

/** Every make target and npm script one document names. */
function namedIn(file: string, markdown: string, defs: Definitions): Named[] {
  const found: Named[] = [];
  let block: number | null = null;
  let cwd: Dir = null;
  let clone: string | null = null;
  for (const code of codeTexts(markdown)) {
    if (code.block === null || code.block !== block) {
      block = code.block;
      cwd = code.block === null ? null : labelDir(code.label, defs);
      clone = null;
    }
    for (const { written, words } of splitShell(code.text)) {
      let at = 0;
      while (at < words.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(words[at]) || words[at] === 'sudo')) at += 1;
      const command = words[at];
      const args = words.slice(at + 1);
      if (command === 'git' && args[0] === 'clone') {
        const rest = args.slice(1).filter((a) => !a.startsWith('-'));
        if (rest.length > 0) clone = rest[1] ?? posix.basename(rest[0]).replace(/\.git$/, '');
      } else if (command === 'cd') {
        const target = args[0] ?? '';
        const parts = target.split('/');
        if (clone !== null && parts[0] === clone) cwd = resolveDir('', parts.slice(1).join('/') || '.', defs.dirs);
        else cwd = resolveDir(cwd, target, defs.dirs);
      } else if (command === 'make') {
        const { dir, makefile, targets } = makeCommand(args, cwd, defs.dirs);
        for (const name of targets) found.push({ file, line: code.line, kind: 'make', name, dir, makefile, written });
      } else if (command === 'npm') {
        const { dir, script } = npmCommand(args, cwd, defs.dirs);
        if (script !== null) found.push({ file, line: code.line, kind: 'npm', name: script, dir, makefile: null, written });
      }
    }
  }
  return found;
}

// ---------------------------------------------------------------- the check

const itemOf = (n: Named) => (n.kind === 'make' ? `make ${n.name}` : `npm run ${n.name}`);

/** Why a named target or script has no definition, or null when it has one. */
function undefinedReason(n: Named, defs: Definitions): string | null {
  if (n.kind === 'make') {
    const path = n.makefile ?? (n.dir === null ? null : makefileIn(defs, n.dir));
    if (path !== null) {
      const targets = defs.makefiles.get(path);
      if (targets === undefined) return `the repository tracks no Makefile ${path}`;
      return targets.has(n.name) ? null : `${path} defines no target ${n.name}`;
    }
    if (n.dir !== null) return `the repository tracks no Makefile in ${n.dir || 'its root'}`;
    return [...defs.makefiles.values()].some((t) => t.has(n.name)) ? null : `no tracked Makefile defines a target ${n.name}`;
  }
  if (n.dir !== null) {
    const scripts = defs.packages.get(n.dir);
    const where = n.dir === '' ? 'package.json' : `${n.dir}/package.json`;
    if (scripts === undefined) return `the repository tracks no ${where}`;
    return scripts.has(n.name) ? null : `${where} defines no script ${n.name}`;
  }
  return [...defs.packages.values()].some((s) => s.has(n.name)) ? null : `no tracked package.json defines a script ${n.name}`;
}

/** Each gap one document holds. */
function gapsOf(found: Named[], defs: Definitions): (Gap & { written: string })[] {
  const out: (Gap & { written: string })[] = [];
  for (const n of found) {
    const reason = undefinedReason(n, defs);
    if (reason !== null) out.push({ file: n.file, line: n.line, item: itemOf(n), reason, written: n.written });
  }
  return out;
}

/** The gaps not listed, and the listed gaps that are no longer gaps, each as a line to print. */
function compareWithListed(found: (Gap & { written?: string })[], listed: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const same = (a: Gap, b: Gap) => a.file === b.file && a.line === b.line && a.item === b.item;
  return {
    unlisted: found
      .filter((g) => !listed.some((l) => same(l, g)))
      .map((g) => `${g.file}:${g.line}: \`${g.written ?? g.item}\`: ${g.reason}`),
    mended: listed
      .filter((l) => !found.some((g) => same(l, g)))
      .map((l) => `${l.file}:${l.line}: ${l.item} is listed in KNOWN_GAPS (${l.reason}) but is no longer a gap there; remove it`),
  };
}


describe('make targets and npm scripts in the root, tests and apps Markdown', () => {
  const repo = realRepo();
  const defs = definitionsOf(repo);
  const docs = documents(repo.files);
  const found = docs.flatMap((file) => namedIn(file, repo.read(file) ?? '', defs));

  it('reads at least one document, none already read by the README and docs test', () => {
    expect(docs.length).toBeGreaterThan(0);
    expect(docs).toContain('HARDENING.md');
    for (const d of ['README.md', 'CONTRIBUTING.md', 'tests/README.md', 'CHANGELOG.md']) expect(docs).not.toContain(d);
  });

  it('names only targets and scripts a tracked Makefile or package.json defines, but for the gaps listed in KNOWN_GAPS', () => {
    const { unlisted, mended } = compareWithListed(gapsOf(found, defs), KNOWN_GAPS);
    expect(unlisted, 'make targets and npm scripts that no tracked file defines').toEqual([]);
    expect(mended, 'listed gaps that are mended').toEqual([]);
  });

  it('finds make and npm commands in a document it reads, and reports an undefined one', () => {
    const md = '```sh\ncd tests && make frobnicate\nnpm run frobnicate\n```\n';
    const gaps = gapsOf(namedIn('X.md', md, defs), defs);
    expect(gaps.map((g) => g.item)).toEqual(['make frobnicate', 'npm run frobnicate']);
  });
});
