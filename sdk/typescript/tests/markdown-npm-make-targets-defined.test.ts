import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every `npm run <name>` and `make <target>` the tree's Markdown tells a reader
 * to run is defined in a folder the reader could run it from.
 *
 * A reader copies a command from a document. A script no package.json there
 * defines ends in "Missing script", a target no Makefile there defines in "No
 * rule to make target", and the reader stops at the step the document gave
 * them. npm-scripts-make-targets-defined.test.ts holds the same names for the
 * scripts, Makefiles and Dockerfiles; this test holds them for the Markdown.
 * docs-make-npm-targets.test.ts and root-docs-make-npm.test.ts accept a name
 * any Makefile or package.json of the tree defines when a document does not
 * say where the command runs; this test asks for it in the document's own
 * folder or one above it.
 *
 * The files read: every Markdown file git tracks, node_modules and vendored or
 * generated folders (vendor, third_party, dist, build, out, .next, .turbo,
 * coverage, generated) left out. Nothing is run and nothing is changed.
 *
 * The commands: from every line of a fenced code block (a line ending in `\`
 * goes on to the next, a `$ ` prompt is dropped) and every inline code span
 * outside the blocks, HTML comments left out. A line is cut into commands at
 * `&&`, `||`, `;`, `|`, `(` and `)`, a `#` comment dropped; a command is npm or
 * make when `npm` or `make` stands first, after `VAR=value` words and `sudo`.
 *   - `npm run <name>` and `npm run-script <name>`; `--prefix <dir>`,
 *     `--prefix=<dir>` and `-C <dir>` name the folder.
 *   - `make <target>...`; `-C <dir>`, `-C<dir>` and `--directory=<dir>` name
 *     the folder, `-f <file>` the Makefile. `make` with no target runs the
 *     default goal and is not judged.
 * Words that are flags, `VAR=value` assignments or placeholders (`<target>`,
 * `$NAME`, `[name]`) are not names.
 *
 * The folders a command could run from, the first rule that gives one:
 *   1. the folder the command itself names (`-C`, `--prefix`), read from the
 *      folders rule 2 or 3 would give;
 *   2. a `cd <dir>` earlier in the same code block (or the same inline span),
 *      read both from the repository's root and from the Markdown file's own
 *      folder (and from the folders an earlier `cd` left); a `cd` into the
 *      folder a `git clone` of the same block made is the root;
 *   3. the Markdown file's own folder and each folder above it up to the root.
 * A folder the tree does not hold is no folder. The name is defined when the
 * package.json (its `scripts`) or the Makefile (its rule targets, special
 * targets and pattern rules left out) of any of those folders defines it. A
 * name defined in none of them is a gap.
 *
 * Today's gaps are listed in KNOWN_GAPS, each with its Markdown file, the
 * command as written and why it is a gap. The test fails on a gap that is not
 * listed and on a listed gap that is no longer found, so the list cannot go
 * stale. The documents are not mended here.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

/** A command a Markdown file gives a reader that names an npm script or make target no folder it could run from defines. */
interface Gap {
  /** The Markdown file, from the repository's root. */
  file: string;
  /** The command as written, whitespace collapsed. */
  command: string;
  /** Why it is a gap, in a few words. */
  why: string;
}

/** The gaps found today; remove an entry when its document is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'CHANGELOG.md',
    command: 'npm run type-check',
    why: 'the root package.json has no type-check script; the prose says "in apps/web" but the span has no cd or --prefix',
  },
];

// ---------------------------------------------------------------- the tree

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

/** Folders whose files are vendored or generated, not written for this tree's readers. */
const LEFT_OUT_DIRS = new Set(['node_modules', 'vendor', 'third_party', 'dist', 'build', 'out', '.next', '.turbo', 'coverage', 'generated']);
const leftOut = (path: string) => path.split('/').slice(0, -1).some((d) => LEFT_OUT_DIRS.has(d));

/** The Markdown files this test reads. */
function documents(files: string[]): string[] {
  return files.filter((f) => /\.md$/i.test(f) && !leftOut(f)).sort();
}

const MAKEFILE_NAMES = ['GNUmakefile', 'makefile', 'Makefile'];

function dirOf(path: string): string {
  const d = posix.dirname(path);
  return d === '.' ? '' : d;
}
const under = (dir: string, name: string) => (dir === '' ? name : `${dir}/${name}`);
const shownDir = (dir: string) => (dir === '' ? '.' : dir);

/** A tree path from a folder and a relative path, or null when it leaves the tree. */
function joinTree(from: string, path: string): string | null {
  const joined = posix.normalize(posix.join(from === '' ? '.' : from, path)).replace(/\/+$/, '');
  if (joined === '..' || joined.startsWith('../')) return null;
  return joined === '.' ? '' : joined;
}

/** The make targets and npm scripts the tree defines. */
interface Tree {
  /** Every folder that holds a tracked file ('' for the root). */
  dirs: Set<string>;
  /** Each package.json's scripts, by its folder. */
  packages: Map<string, Set<string>>;
  /** Each Makefile's targets, by its path. */
  makefiles: Map<string, Set<string>>;
}

/** The targets a Makefile's rule lines define, special targets, variables and pattern rules left out. */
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
  const dirs = new Set<string>(['']);
  const packages = new Map<string, Set<string>>();
  const makefiles = new Map<string, Set<string>>();
  for (const file of repo.files) {
    for (let d = dirOf(file); d !== '' && !dirs.has(d); d = dirOf(d)) dirs.add(d);
    if (leftOut(file)) continue;
    const name = posix.basename(file);
    if (name === 'package.json') {
      const text = repo.read(file);
      if (text === null) continue;
      const parsed = JSON.parse(text) as { scripts?: Record<string, unknown> };
      packages.set(dirOf(file), new Set(Object.keys(parsed.scripts ?? {})));
    } else if (MAKEFILE_NAMES.includes(name)) {
      const text = repo.read(file);
      if (text !== null) makefiles.set(file, makeTargets(text));
    }
  }
  return { dirs, packages, makefiles };
}

/** The Makefile make reads in a folder, by make's order of names, or null when there is none. */
function makefileIn(tree: Tree, dir: string): string | null {
  for (const name of MAKEFILE_NAMES) if (tree.makefiles.has(under(dir, name))) return under(dir, name);
  return null;
}

// ---------------------------------------------------------------- the Markdown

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

/** A piece of code a document shows, with its line; the lines of one fenced block share a block number, each span has its own. */
interface CodeText {
  line: number;
  text: string;
  block: number;
}

/** The code a document shows: each line of a fenced block (continued lines joined) and each inline code span. */
function codeTexts(markdown: string): CodeText[] {
  const out: CodeText[] = [];
  let fence: { char: string; length: number; block: number } | null = null;
  let blocks = 0;
  let continued: CodeText | null = null;
  let inComment = false;
  markdown.split(/\r?\n/).forEach((raw, index) => {
    const line = index + 1;
    if (fence) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(raw);
      if (close && close[1][0] === fence.char && close[1].length >= fence.length) {
        if (continued) out.push(continued);
        continued = null;
        fence = null;
        return;
      }
      const body = raw.replace(/^\s*\$\s+/, '');
      if (continued) continued.text = `${continued.text.slice(0, -1)} ${body}`;
      else continued = { line, text: body, block: fence.block };
      if (!continued.text.endsWith('\\')) {
        out.push(continued);
        continued = null;
      }
      return;
    }
    const open = /^\s{0,3}(`{3,}|~{3,})/.exec(raw);
    if (!inComment && open) {
      blocks += 1;
      fence = { char: open[1][0], length: open[1].length, block: blocks };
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
    for (const span of codeSpans(kept)) {
      blocks += 1;
      out.push({ line, text: span.replace(/^\s*\$\s+/, ''), block: blocks });
    }
  });
  return out;
}

/** The commands of one line of shell: words with quotes removed, cut at `&&`, `||`, `;`, `|`, `(`, `)`, comments dropped. */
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

/** Whether a word is a placeholder or a variable rather than a name. */
const isPlaceholder = (word: string) => !/^[A-Za-z0-9_][A-Za-z0-9_.:/@+-]*$/.test(word);

/** A `VAR=value` word. */
const isAssignment = (word: string) => /^[A-Za-z_][A-Za-z0-9_]*\+?:?=/.test(word);

/**
 * The tree folders `path` names when read from each of `bases`, or null when
 * the path is not one to read (a placeholder, a variable, `~`, an absolute
 * path). An empty list means no base holds such a folder.
 */
function resolveDirs(bases: string[], path: string, tree: Tree): string[] | null {
  const p = path.replace(/\/+$/, '') || '.';
  if (p.startsWith('/') || p.startsWith('~') || p === '-' || !/^[A-Za-z0-9_.@/+-]+$/.test(p)) return null;
  const out: string[] = [];
  for (const base of bases) {
    const dir = joinTree(base, p);
    if (dir !== null && tree.dirs.has(dir) && !out.includes(dir)) out.push(dir);
  }
  return out;
}

/** The Markdown file's own folder and each folder above it up to the root. */
function ownAndAbove(file: string): string[] {
  const out: string[] = [];
  for (let d: string | null = dirOf(file); d !== null; d = d === '' ? null : dirOf(d)) out.push(d);
  return out;
}

/** One npm script or make target a Markdown file tells a reader to run. */
interface Named {
  file: string;
  line: number;
  kind: 'npm' | 'make';
  name: string;
  /** The folders the command could run from; empty when it names a folder the tree does not hold. */
  dirs: string[];
  /** Which rule gave the folders. */
  from: 'command' | 'cd' | 'file';
  /** For make, the Makefile `-f` names (from each folder), when it names one. */
  makefile: string | null;
  /** The command as written, whitespace collapsed. */
  written: string;
}

/** The make targets one make command names, and the folder and Makefile it names. */
function makeArgs(args: string[]): { dir: string | null; file: string | null; targets: string[] } {
  let dir: string | null = null;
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
    } else if (a.startsWith('-') || isAssignment(a)) {
      continue;
    } else {
      if (!isPlaceholder(a)) targets.push(a);
      continue;
    }
    if (value === null) continue;
    if (flag === '-C' || flag === '--directory') dir = dir === null ? value : posix.join(dir, value);
    if (flag === '-f' || flag === '--file' || flag === '--makefile') file = value;
  }
  return { dir, file, targets };
}

/** The npm script one npm command runs (only `run` and `run-script`), and the folder it names. */
function npmArgs(args: string[]): { dir: string | null; script: string | null } {
  let dir: string | null = null;
  const words: string[] = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') break;
    if (a === '--prefix' || a === '-C') {
      dir = args[i + 1] ?? '';
      i += 1;
    } else if (a.startsWith('--prefix=')) {
      dir = a.slice('--prefix='.length);
    } else if (!a.startsWith('-')) {
      words.push(a);
    }
  }
  const [command, script] = words;
  if ((command === 'run' || command === 'run-script') && script !== undefined && !isPlaceholder(script)) return { dir, script };
  return { dir, script: null };
}

/** Every npm script and make target one Markdown file tells a reader to run. */
function namedIn(file: string, markdown: string, tree: Tree): Named[] {
  const found: Named[] = [];
  const own = dirOf(file);
  let block = -1;
  let cd: string[] | null = null;
  let clone: string | null = null;
  for (const code of codeTexts(markdown)) {
    if (code.block !== block) {
      block = code.block;
      cd = null;
      clone = null;
    }
    for (const { written, words } of splitShell(code.text)) {
      let at = 0;
      while (at < words.length && (isAssignment(words[at]) || words[at] === 'sudo')) at += 1;
      const command = words[at];
      const args = words.slice(at + 1);
      const bases = cd ?? [...new Set(['', own])];
      if (command === 'git' && args[0] === 'clone') {
        const rest = args.slice(1).filter((a) => !a.startsWith('-'));
        if (rest.length > 0) clone = rest[1] ?? posix.basename(rest[0]).replace(/\.git$/, '');
      } else if (command === 'cd') {
        const target = (args[0] ?? '').replace(/^\.\//, '');
        const parts = target.split('/');
        let dirs: string[] | null;
        if (clone !== null && parts[0] === clone) dirs = resolveDirs([''], parts.slice(1).join('/') || '.', tree);
        else dirs = resolveDirs([...new Set([...(cd ?? []), '', own])], target, tree);
        cd = dirs !== null && dirs.length > 0 ? dirs : null;
      } else if (command === 'make' || command === 'npm') {
        const parsed = command === 'make' ? makeArgs(args) : npmArgs(args);
        const names = command === 'make' ? (parsed as ReturnType<typeof makeArgs>).targets : [(parsed as ReturnType<typeof npmArgs>).script].filter((s): s is string => s !== null);
        if (names.length === 0) continue;
        let dirs: string[];
        let from: Named['from'];
        if (parsed.dir !== null) {
          dirs = resolveDirs(bases, parsed.dir, tree) ?? [];
          from = 'command';
        } else if (cd !== null) {
          dirs = cd;
          from = 'cd';
        } else {
          dirs = ownAndAbove(file);
          from = 'file';
        }
        const makefile = command === 'make' ? (parsed as ReturnType<typeof makeArgs>).file : null;
        const usable = makefile !== null && !isPlaceholder(makefile) && !makefile.startsWith('/') ? makefile : null;
        for (const name of names) found.push({ file, line: code.line, kind: command, name, dirs, from, makefile: usable, written });
      }
    }
  }
  return found;
}

// ---------------------------------------------------------------- the check

/** Why a named script or target is a gap, or null when one of its folders defines it. */
function gapReason(n: Named, tree: Tree): string | null {
  const where = n.dirs.map(shownDir).join(', ');
  if (n.dirs.length === 0) return `the folder the command names is not in the tree`;
  if (n.kind === 'npm') {
    if (n.dirs.some((d) => tree.packages.get(d)?.has(n.name))) return null;
    const held = n.dirs.filter((d) => tree.packages.has(d));
    return held.length === 0
      ? `no package.json in ${where}`
      : `no script ${n.name} in ${held.map((d) => under(d, 'package.json')).join(', ')}`;
  }
  const paths = n.dirs.map((d) => (n.makefile !== null ? joinTree(d, n.makefile) : makefileIn(tree, d))).filter((p): p is string => p !== null);
  if (paths.some((p) => tree.makefiles.get(p)?.has(n.name))) return null;
  const held = paths.filter((p) => tree.makefiles.has(p));
  return held.length === 0 ? `no Makefile in ${where}` : `no target ${n.name} in ${held.join(', ')}`;
}

type FoundGap = Gap & { line: number };

/** The gaps found, one per file and command as written. */
function gapsOf(found: Named[], tree: Tree): FoundGap[] {
  const out: FoundGap[] = [];
  for (const n of found) {
    const why = gapReason(n, tree);
    if (why === null) continue;
    const same = out.find((g) => g.file === n.file && g.command === n.written);
    if (same) {
      if (!same.why.includes(why)) same.why = `${same.why}; ${why}`;
    } else {
      out.push({ file: n.file, command: n.written, why, line: n.line });
    }
  }
  return out;
}

const gapKey = (g: Gap) => `${g.file} | ${g.command}`;

/** The gaps not listed, and the listed gaps no longer found, each as a line to print. */
function compareWithListed(found: FoundGap[], listed: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listedKeys = new Set(listed.map(gapKey));
  const foundKeys = new Set(found.map(gapKey));
  return {
    unlisted: found.filter((g) => !listedKeys.has(gapKey(g))).map((g) => `${g.file}:${g.line}: \`${g.command}\`: ${g.why}`),
    mended: listed
      .filter((l) => !foundKeys.has(gapKey(l)))
      .map((l) => `${l.file}: \`${l.command}\` is listed in KNOWN_GAPS (${l.why}) but is no longer found; remove it`),
  };
}

// ---------------------------------------------------------------- tests

function sampleRepo(files: Record<string, string>): Repo {
  return { files: Object.keys(files), read: (p) => files[p] ?? null };
}

describe('npm scripts and make targets the Markdown tells a reader to run: reading and judging', () => {
  const repo = sampleRepo({
    'package.json': JSON.stringify({ scripts: { lint: 'x' } }),
    'Makefile': 'all: build\nbuild:\n\tgo build\n',
    'apps/web/package.json': JSON.stringify({ scripts: { dev: 'x', build: 'x' } }),
    'apps/web/README.md': '',
    'sdk/ts/package.json': JSON.stringify({ scripts: { typecheck: 'x' } }),
    'tests/Makefile': '.PHONY: test\ntest: unit\nunit:\n\tpytest\nVERSION := 1\n%.o: %.c\n',
    'docs/guide/setup.md': '',
    'node_modules/dep/package.json': JSON.stringify({ scripts: { vendored: 'x' } }),
    'vendor/lib/README.md': '',
  });
  const tree = treeOf(repo);
  const show = (n: Named) => `${n.line} ${n.kind} ${n.name} @${n.from}:${n.dirs.map(shownDir).join(',')}`;

  it('reads every tracked Markdown file but vendored and generated ones, and what each package.json and Makefile defines', () => {
    expect(documents(repo.files)).toEqual(['apps/web/README.md', 'docs/guide/setup.md']);
    expect([...tree.packages.keys()].sort()).toEqual(['', 'apps/web', 'sdk/ts']);
    expect([...(tree.makefiles.get('tests/Makefile') ?? [])].sort()).toEqual(['test', 'unit']);
  });

  it('takes npm run and make from fenced blocks and inline spans, and the folders each could run from', () => {
    const md = [
      '# Setup', // 1
      '```bash', // 2
      '$ npm run lint   # from the root', // 3
      'cd apps/web', // 4
      'npm run dev && npm test', // 5
      'cd ../../sdk/ts', // 6
      'npm run typecheck', // 7
      'make -C ../../tests test \\', // 8
      '  unit VERBOSE=1', // 9
      'make VAR=value build <target>', // 10
      '```', // 11
      'Run `npm --prefix apps/web run build`, `npm run <script>`, `make $TARGET` and `make`.', // 12
      'Then `(cd sdk/ts && npm run typecheck)` and `make -Ctests -j 4 unit`.', // 13
      '<!-- `npm run hidden` -->', // 14
      '```sh', // 15
      'git clone https://example.com/acme/project.git', // 16
      'cd project/apps/web && npm run-script build', // 17
      'cd ~/elsewhere && npm run dev', // 18
      '```', // 19
    ].join('\n');
    expect(namedIn('docs/guide/setup.md', md, tree).map(show)).toEqual([
      '3 npm lint @file:docs/guide,docs,.',
      '5 npm dev @cd:apps/web',
      '7 npm typecheck @cd:sdk/ts',
      '8 make test @command:tests',
      '8 make unit @command:tests',
      '10 make build @cd:sdk/ts',
      '12 npm build @command:apps/web',
      '13 npm typecheck @cd:sdk/ts',
      '13 make unit @command:tests',
      '17 npm build @cd:apps/web',
      '18 npm dev @file:docs/guide,docs,.',
    ]);
  });

  it('reads a cd from the Markdown file\'s own folder as well as from the root', () => {
    const md = '```sh\ncd ../.. && npm run lint\ncd apps/web\nnpm run dev\n```\n';
    expect(namedIn('apps/web/README.md', md, tree).map(show)).toEqual(['2 npm lint @cd:.', '4 npm dev @cd:apps/web']);
  });

  it('accepts a name any of the folders defines, and reports one none of them does', () => {
    const md = [
      '```sh', // 1
      'npm run lint', // 2
      'npm run dev', // 3
      'make build', // 4
      'make test', // 5
      'npm run vendored', // 6
      'make -C tests nope', // 7
      'npm --prefix missing/dir run dev', // 8
      'cd sdk/ts && make unit', // 9
      '```', // 10
    ].join('\n');
    const gaps = gapsOf(namedIn('apps/web/README.md', md, tree), tree);
    expect(gaps.map((g) => `${g.line} ${g.command}: ${g.why}`)).toEqual([
      '5 make test: no target test in Makefile',
      '6 npm run vendored: no script vendored in apps/web/package.json, package.json',
      '7 make -C tests nope: no target nope in tests/Makefile',
      '8 npm --prefix missing/dir run dev: the folder the command names is not in the tree',
      '9 make unit: no Makefile in sdk/ts',
    ]);
  });

  it('fails on a gap that is not listed and on a listed gap no longer found', () => {
    const found = gapsOf(namedIn('README.md', '```sh\nmake nope\nnpm run nope\n```\n', tree), tree);
    expect(compareWithListed(found, found)).toEqual({ unlisted: [], mended: [] });
    const { unlisted, mended } = compareWithListed(found, [found[1], { file: 'README.md', command: 'make gone', why: 'was missing' }]);
    expect(unlisted).toEqual(['README.md:2: `make nope`: no target nope in Makefile']);
    expect(mended).toEqual(['README.md: `make gone` is listed in KNOWN_GAPS (was missing) but is no longer found; remove it']);
  });
});

describe('npm scripts and make targets the tree\'s Markdown tells a reader to run', () => {
  const repo = realRepo();
  const tree = treeOf(repo);
  const docs = documents(repo.files);
  const found = docs.flatMap((file) => namedIn(file, repo.read(file) ?? '', tree));

  it('reads the Markdown the reader follows, and finds commands of each kind', () => {
    for (const f of ['README.md', 'CONTRIBUTING.md', 'tests/README.md']) expect(docs).toContain(f);
    for (const top of ['docs/', 'examples/', 'infrastructure/', 'sdk/', 'apps/']) {
      expect(docs.some((d) => d.startsWith(top)), `no Markdown under ${top} was read`).toBe(true);
    }
    expect(docs.some((d) => d.split('/').includes('node_modules'))).toBe(false);
    expect(found.some((n) => n.kind === 'npm'), 'no npm run command was found').toBe(true);
    expect(found.some((n) => n.kind === 'make'), 'no make command was found').toBe(true);
    expect(found.some((n) => n.kind === 'make' && n.from === 'command'), 'no make -C command was found').toBe(true);
    expect(found.some((n) => n.from === 'cd'), 'no command after a cd was found').toBe(true);
  });

  it('names only scripts and targets a folder the command could run from defines, apart from the listed gaps', () => {
    const { unlisted, mended } = compareWithListed(gapsOf(found, tree), KNOWN_GAPS);
    expect(unlisted, `commands naming a script or target no folder they could run from defines:\n${unlisted.join('\n')}`).toEqual([]);
    expect(mended, mended.join('\n')).toEqual([]);
  });

  it('gives every listed gap a Markdown file, a command and a reason, once', () => {
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/\.md$/i);
      expect(g.command).toMatch(/^(npm|make)\b|\b(npm|make) /);
      expect(g.why.trim()).not.toBe('');
    }
    expect(new Set(KNOWN_GAPS.map(gapKey)).size).toBe(KNOWN_GAPS.length);
  });
});
