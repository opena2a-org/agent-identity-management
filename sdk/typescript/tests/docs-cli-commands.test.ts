import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix, resolve } from 'path';

/**
 * Every `aim-sdk` subcommand and long flag the documents show a reader is one
 * the Python SDK's command-line program defines.
 *
 * The first lines a visitor copies from the README are `aim-sdk` commands. A
 * documented subcommand or flag the program does not define ends in argparse's
 * "invalid choice" or "unrecognized arguments" and exit code 2: the first
 * failure a new user meets.
 *
 * The test reads, without changing them, the root README.md and every tracked
 * Markdown file under docs/, examples/ and sdk/. llm-instructions.md is left
 * out: llm-instructions-commands.test.ts holds every command that file names.
 * In each file it takes the `aim-sdk` command lines a reader is shown:
 *
 *   - in a fenced code block (of any language), each line where `aim-sdk`
 *     stands in a command's place: first on the line (after a `$ ` prompt,
 *     `VAR=value` assignments and `sudo`), or after `&&`, `||`, `;`, `|` or
 *     `(`; a line ending in `\` goes on to the next;
 *   - in an inline code span outside the blocks, the same, within the span.
 *
 * HTML comments are not shown, so they are skipped. A command line ends at a
 * separator or a `#` comment. `aim-sdk` followed by something that is neither
 * a flag nor a word (a version number, a `<placeholder>`) is the program's
 * output or a package name, not a command, and is skipped.
 *
 * From each command line it takes the subcommand (the first word that is not
 * a flag) and the long flags (`--name` or `--name=value`): those before the
 * subcommand belong to `aim-sdk` itself, those after it to the subcommand.
 * `--help` is always accepted. Short flags and positional words are not
 * checked.
 *
 * What the program defines is read, as text, from its source: setup.py's
 * `console_scripts` entry for `aim-sdk` names the module, and the module's
 * argparse calls (`ArgumentParser`, `add_parser`, `add_argument`) give the
 * subcommands and the flags of each. Nothing is run, no server is needed, and
 * nothing is written.
 *
 * A documented subcommand or flag the program does not define is a gap.
 * Today's gaps are listed in KNOWN_GAPS, each with its file, its line and a
 * one-line reason. The test fails on a gap that is not listed, and on a listed
 * gap that is no longer one, so the list is cleaned as gaps are mended.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PYTHON_SDK = 'sdk/python';
const TOOL = 'aim-sdk';

/** A documented subcommand or flag that the program does not define, kept until it is mended. */
interface Gap {
  /** The document, relative to the repository's root. */
  file: string;
  /** The line (1-based) the command line starts on. */
  line: number;
  /** What is undefined: `<subcommand>`, `<subcommand> --flag`, or `--flag` of aim-sdk itself. */
  item: string;
  /** Why it is not defined, in one line. */
  reason: string;
}

/**
 * Today's gaps. One entry covers every command line of its file and line that
 * names the same item. All of them are on a design page that proposes the
 * commands; they are listed so that the page, or the program, says so when the
 * commands are built.
 */
const DESIGN = 'docs/design/verification-without-the-dashboard.md';
const KNOWN_GAPS: Gap[] = [
  { file: DESIGN, line: 112, item: 'login --verify-agents', reason: 'a flag the design proposes for a verification grant; not built yet' },
  { file: DESIGN, line: 112, item: 'login --up-to', reason: 'a flag the design proposes for a verification grant; not built yet' },
  { file: DESIGN, line: 191, item: 'verify', reason: 'a subcommand the design proposes for an administrator to verify an agent; not built yet' },
  { file: DESIGN, line: 198, item: 'verify', reason: 'the proposed verify subcommand, with its proposed --list-pending; not built yet' },
  { file: DESIGN, line: 266, item: 'verify', reason: 'the proposed verify subcommand, in the page\'s list of SDK changes; not built yet' },
];

// ---------------------------------------------------------------- the program

/** The subcommands and long flags the command-line program defines. */
interface Cli {
  /** The source file read, relative to the repository's root. */
  source: string;
  /** Flags of the program itself. */
  options: Set<string>;
  /** Each subcommand, with its flags. */
  subcommands: Map<string, Set<string>>;
}

/** The module setup.py's `console_scripts` entry names for `tool`, as a path under `folder`. */
function entryPointSource(setupPy: string, folder: string, tool: string): string | null {
  const escaped = tool.replace(/[-.]/g, '\\$&');
  const m = new RegExp(`["']\\s*${escaped}\\s*=\\s*([A-Za-z0-9_.]+)\\s*:\\s*[A-Za-z0-9_.]+\\s*["']`).exec(setupPy);
  return m ? posix.join(folder, `${m[1].replace(/\./g, '/')}.py`) : null;
}

/** The subcommands and flags an argparse program defines, read from its source. */
function argparseCli(source: string, text: string): Cli {
  // Each parser variable, with the subcommand it parses (null for the program itself).
  const parserOf = new Map<string, string | null>();
  for (const m of text.matchAll(/(\w+)\s*=\s*argparse\.ArgumentParser\(/g)) parserOf.set(m[1], null);
  const subcommands = new Map<string, Set<string>>();
  for (const m of text.matchAll(/(?:(\w+)\s*=\s*)?\w+\.add_parser\(\s*["']([^"']+)["']/g)) {
    subcommands.set(m[2], new Set());
    if (m[1]) parserOf.set(m[1], m[2]);
  }
  const options = new Set<string>();
  for (const m of text.matchAll(/(\w+)\.add_argument\(\s*((?:["'][^"']*["']\s*,\s*)*["'][^"']*["'])/g)) {
    if (!parserOf.has(m[1])) continue;
    const target = parserOf.get(m[1]);
    const set = target === null || target === undefined ? options : subcommands.get(target);
    for (const s of m[2].matchAll(/["']([^"']*)["']/g)) if (s[1].startsWith('-')) set?.add(s[1]);
  }
  return { source, options, subcommands };
}

/** The program `aim-sdk` as the Python SDK defines it, read from the repository's files. */
function pythonCli(read: (path: string) => string | null): Cli {
  const setupPath = `${PYTHON_SDK}/setup.py`;
  const setupPy = read(setupPath);
  if (setupPy === null) throw new Error(`${setupPath} is not there`);
  const source = entryPointSource(setupPy, PYTHON_SDK, TOOL);
  if (source === null) throw new Error(`${setupPath} has no console_scripts entry for ${TOOL}`);
  const text = read(source);
  if (text === null) throw new Error(`${source}, the module ${setupPath} names for ${TOOL}, is not there`);
  if (!/\bargparse\.ArgumentParser\(/.test(text)) throw new Error(`${source} does not build its commands with argparse, which is all this test reads`);
  return argparseCli(source, text);
}

// ---------------------------------------------------------------- the documents

/** One `aim-sdk` command line a document shows. */
interface CommandLine {
  line: number;
  /** The words after `aim-sdk`, quotes removed. */
  args: string[];
  /** The command line as written, whitespace collapsed. */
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

/** The code a document shows: each line of a fenced block (continued lines joined) and each inline code span, with its line. */
function codeTexts(markdown: string): { line: number; text: string }[] {
  const out: { line: number; text: string }[] = [];
  let fence: { char: string; length: number } | null = null;
  let continued: { line: number; text: string } | null = null;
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
      else continued = { line, text: body };
      if (!continued.text.endsWith('\\')) {
        out.push(continued);
        continued = null;
      }
      return;
    }
    const open = /^\s{0,3}(`{3,}|~{3,})/.exec(raw);
    if (!inComment && open) {
      fence = { char: open[1][0], length: open[1].length };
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
    for (const span of codeSpans(kept)) out.push({ line, text: span.replace(/^\s*\$\s+/, '') });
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

/** Every `aim-sdk` command line a document shows. */
function commandLines(markdown: string): CommandLine[] {
  const found: CommandLine[] = [];
  for (const { line, text } of codeTexts(markdown)) {
    for (const { written, words } of splitShell(text)) {
      let at = 0;
      while (at < words.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(words[at]) || words[at] === 'sudo')) at += 1;
      if (words[at] !== TOOL) continue;
      const args = words.slice(at + 1);
      // `aim-sdk 2.0.3` or `aim-sdk <version>+source` is output or a package, not a command.
      if (args.length === 0 || !(args[0].startsWith('-') || /^[a-z][a-z0-9-]*$/.test(args[0]))) continue;
      found.push({ line, args, written });
    }
  }
  return found;
}

// ---------------------------------------------------------------- the check

/** Each subcommand and long flag of one command line that the program does not define, with the reason. */
function undefinedIn(args: string[], cli: Cli): { item: string; reason: string }[] {
  const out: { item: string; reason: string }[] = [];
  const always = new Set(['--help']);
  const longFlag = (a: string) => (/^--[^-]/.test(a) ? a.replace(/=.*$/, '') : null);
  const subAt = args.findIndex((a) => !a.startsWith('-'));
  const before = subAt < 0 ? args : args.slice(0, subAt);
  for (const flag of before.map(longFlag)) {
    if (flag !== null && !cli.options.has(flag) && !always.has(flag)) {
      out.push({ item: flag, reason: `${cli.source} defines no flag ${flag} of ${TOOL}` });
    }
  }
  if (subAt < 0) return out;
  const sub = args[subAt];
  const flags = cli.subcommands.get(sub);
  if (flags === undefined) {
    out.push({ item: sub, reason: `${cli.source} defines no subcommand ${sub} of ${TOOL}` });
    return out;
  }
  for (const flag of args.slice(subAt + 1).map(longFlag)) {
    if (flag !== null && !flags.has(flag) && !always.has(flag)) {
      out.push({ item: `${sub} ${flag}`, reason: `${cli.source} defines no flag ${flag} of ${TOOL} ${sub}` });
    }
  }
  return out;
}

/** Each gap of one document. */
function gapsOf(file: string, markdown: string, cli: Cli): (Gap & { written: string })[] {
  return commandLines(markdown).flatMap(({ line, args, written }) =>
    undefinedIn(args, cli).map(({ item, reason }) => ({ file, line, item, reason, written })),
  );
}

/** The gaps not listed, and the listed gaps that are no longer gaps, each as a line to print. */
function compareWithListed(found: (Gap & { written?: string })[], listed: Gap[]): { unlisted: string[]; mended: string[] } {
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

// ---------------------------------------------------------------- the repository

/** The tracked files of the repository, and the untracked ones git does not ignore, that are on disk. */
function repositoryFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)));
}

/** The documents this test reads. */
function documents(files: string[]): string[] {
  return files
    .filter((f) => f === 'README.md' || (/^(docs|examples|sdk)\//.test(f) && /\.md$/i.test(f)))
    .filter((f) => !f.split('/').includes('node_modules'))
    .filter((f) => posix.basename(f) !== 'llm-instructions.md')
    .sort();
}

function readRepo(path: string): string | null {
  const full = join(REPO_ROOT, path);
  return existsSync(full) ? readFileSync(full, 'utf8') : null;
}

// ---------------------------------------------------------------- tests

describe('aim-sdk command lines: reading and checking', () => {
  const cli = argparseCli(
    'py/acme/cli.py',
    [
      'import argparse',
      'def main():',
      "    parser = argparse.ArgumentParser(prog='aim-sdk')",
      "    parser.add_argument('--version', '-V', action='version')",
      "    sub = parser.add_subparsers(dest='command')",
      "    login_parser = sub.add_parser('login', help='Log in')",
      '    login_parser.add_argument(',
      "        '--url',",
      "        default='x',",
      '    )',
      "    login_parser.add_argument('--force', '-f', action='store_true')",
      "    sub.add_parser('logout')",
    ].join('\n'),
  );

  it('reads the subcommands and the flags of each from argparse source', () => {
    expect([...cli.options]).toEqual(['--version', '-V']);
    expect([...cli.subcommands.keys()]).toEqual(['login', 'logout']);
    expect([...(cli.subcommands.get('login') ?? [])]).toEqual(['--url', '--force', '-f']);
    expect([...(cli.subcommands.get('logout') ?? [])]).toEqual([]);
  });

  it('finds the module setup.py names for aim-sdk', () => {
    const setupPy = 'entry_points={\n    "console_scripts": [\n        "aim-sdk=aim_sdk.cli:main",\n    ],\n},';
    expect(entryPointSource(setupPy, 'sdk/python', 'aim-sdk')).toBe('sdk/python/aim_sdk/cli.py');
    expect(entryPointSource(setupPy, 'sdk/python', 'aim-arp')).toBeNull();
  });

  it('collects aim-sdk command lines from fenced blocks and inline code, and leaves out the rest', () => {
    const sample = [
      '# Sample', // 1
      '```bash', // 2
      'pip install aim-sdk', // 3
      'aim-sdk login                 # OAuth', // 4
      '$ aim-sdk login --url http://localhost:8080 \\', // 5
      '    --force', // 6
      'AIM_BOOTSTRAP_TOKEN=aim_ob_x aim-sdk init --name a && aim-sdk status --json', // 7
      'aim-sdk 2.0.3', // 8
      '```', // 9
      'Run `aim-sdk logout`, see `aim-sdk <version>+source`, `pip install aim-sdk`, `npx @opena2a/aim-sdk init` and `aim-sdk`.', // 10
      '<!-- `aim-sdk hidden` -->', // 11
      '```text', // 12
      'Not authenticated. Run: aim-sdk login', // 13
      '```', // 14
      'Then `(aim-sdk --version)`.', // 15
    ].join('\n');
    expect(commandLines(sample).map((c) => `${c.line} ${c.args.join(' ')}`)).toEqual([
      '4 login',
      '5 login --url http://localhost:8080 --force',
      '7 init --name a',
      '7 status --json',
      '10 logout',
      '15 --version',
    ]);
  });

  it('accepts what the program defines', () => {
    expect(undefinedIn(['login'], cli)).toEqual([]);
    expect(undefinedIn(['login', '--url=http://x', '--force', '-f'], cli)).toEqual([]);
    expect(undefinedIn(['--version'], cli)).toEqual([]);
    expect(undefinedIn(['logout', '--help'], cli)).toEqual([]);
  });

  it('reports a made-up subcommand and a made-up flag as undefined', () => {
    expect(undefinedIn(['frobnicate', '--url', 'x'], cli)).toEqual([
      { item: 'frobnicate', reason: 'py/acme/cli.py defines no subcommand frobnicate of aim-sdk' },
    ]);
    expect(undefinedIn(['login', '--frobnicate', '--url', 'x'], cli)).toEqual([
      { item: 'login --frobnicate', reason: 'py/acme/cli.py defines no flag --frobnicate of aim-sdk login' },
    ]);
    expect(undefinedIn(['--frobnicate'], cli)).toEqual([
      { item: '--frobnicate', reason: 'py/acme/cli.py defines no flag --frobnicate of aim-sdk' },
    ]);
    // A flag of another subcommand is not one of this subcommand.
    expect(undefinedIn(['logout', '--force'], cli).map((g) => g.item)).toEqual(['logout --force']);
  });

  it('fails on a gap that is not listed and on a listed gap that is no longer one', () => {
    const found = gapsOf('doc.md', '```sh\naim-sdk frobnicate\naim-sdk login --frobnicate\n```\n', cli);
    expect(found.map((g) => `${g.line} ${g.item}`)).toEqual(['2 frobnicate', '3 login --frobnicate']);
    expect(compareWithListed(found, found)).toEqual({ unlisted: [], mended: [] });
    const listed: Gap[] = [found[1], { file: 'doc.md', line: 9, item: 'logout', reason: 'was missing' }];
    const { unlisted, mended } = compareWithListed(found, listed);
    expect(unlisted).toEqual(['doc.md:2: `aim-sdk frobnicate`: py/acme/cli.py defines no subcommand frobnicate of aim-sdk']);
    expect(mended).toEqual(['doc.md:9: logout is listed in KNOWN_GAPS (was missing) but is no longer a gap there; remove it']);
  });
});

describe('aim-sdk command lines in README.md and under docs/, examples/ and sdk/', () => {
  it('reads the Python SDK program, which defines login with --url', () => {
    const cli = pythonCli(readRepo);
    expect(cli.source).toBe('sdk/python/aim_sdk/cli.py');
    expect(cli.subcommands.get('login')?.has('--url')).toBe(true);
  });

  it('reads documents that show aim-sdk commands, the README among them', () => {
    const docs = documents(repositoryFiles());
    expect(docs).toContain('README.md');
    expect(docs).not.toContain('llm-instructions.md');
    expect(commandLines(readRepo('README.md') ?? '').length).toBeGreaterThan(0);
  });

  it('shows only subcommands and flags the program defines, but for the gaps listed in KNOWN_GAPS', () => {
    const cli = pythonCli(readRepo);
    const found = documents(repositoryFiles()).flatMap((file) => gapsOf(file, readRepo(file) ?? '', cli));
    const { unlisted, mended } = compareWithListed(found, KNOWN_GAPS);
    expect(unlisted, 'aim-sdk subcommands and flags the documents show that sdk/python does not define').toEqual([]);
    expect(mended, 'listed gaps that are mended').toEqual([]);
  });
});

/**
 * Every `aim-sdk` subcommand, flag and install extra the README and the docs
 * name exists in the Python SDK built from sdk/python.
 *
 * Read, never changed: README.md, docs/quick-start.md and every tracked
 * Markdown file under docs/use-cases, docs/sdk, docs/guides,
 * docs/troubleshooting and docs/tutorials. From fenced blocks and inline code
 * it collects each `aim-sdk <subcommand>` with the `--flags` written after it
 * (up to a pipe, `&&` or `;`, backslash continuations joined), and each extra
 * of an `aim-sdk[...]` install.
 *
 * It compares them with the SDK's source: the subcommands and flags that
 * aim_sdk/cli.py gives argparse, and the extras of extras_require in setup.py.
 * No program is run, nothing is written, no network is used.
 *
 * KNOWN_NAME_GAPS lists what a document names and the SDK lacks today. A listed
 * gap may stay, an unlisted one fails, and a listed one that is no longer a
 * gap (or no longer at that file and line) fails, so the list only shrinks.
 */

const ROOT = resolve(__dirname, '..', '..', '..');

interface NameGap {
  file: string;
  line: number;
  kind: 'subcommand' | 'flag' | 'extra';
  name: string;
}

/** Today's gaps. Remove an entry when its document or the SDK is mended. */
const KNOWN_NAME_GAPS: NameGap[] = []; // none today: every name the documents give is defined

interface Mention {
  file: string;
  line: number;
  kind: 'subcommand' | 'flag' | 'extra';
  /** For a flag, the subcommand it follows ('' for the program itself). */
  sub: string;
  name: string;
}

interface SdkSurface {
  subcommands: Map<string, Set<string>>; // subcommand -> flags
  globalFlags: Set<string>;
  extras: Set<string>;
}

function readSdkSurface(): SdkSurface {
  const cli = readFileSync(join(ROOT, 'sdk/python/aim_sdk/cli.py'), 'utf8');
  const setup = readFileSync(join(ROOT, 'sdk/python/setup.py'), 'utf8');
  const subcommands = new Map<string, Set<string>>();
  const globalFlags = new Set<string>();
  const varToSub = new Map<string, string>();
  for (const m of cli.matchAll(/(\w+)\s*=\s*subparsers\.add_parser\(\s*['"]([\w-]+)['"]/g)) {
    varToSub.set(m[1], m[2]);
    subcommands.set(m[2], new Set());
  }
  for (const m of cli.matchAll(/^\s*subparsers\.add_parser\(\s*['"]([\w-]+)['"]/gm)) {
    subcommands.set(m[1], new Set());
  }
  for (const m of cli.matchAll(/(\w+)\.add_argument\(\s*((?:['"]-[^'"]*['"]\s*,\s*)+)/g)) {
    const flags = [...m[2].matchAll(/['"](-[^'"]*)['"]/g)].map((x) => x[1]);
    const sub = varToSub.get(m[1]);
    const target = sub !== undefined ? subcommands.get(sub)! : m[1] === 'parser' ? globalFlags : undefined;
    for (const f of flags) target?.add(f);
  }
  globalFlags.add('--help');
  globalFlags.add('-h');
  for (const set of subcommands.values()) {
    set.add('--help');
    set.add('-h');
  }
  const extras = new Set<string>();
  const block = setup.slice(setup.indexOf('extras_require'));
  for (const m of block.slice(0, block.indexOf('keywords=')).matchAll(/^\s{8}"([\w-]+)":\s*\[/gm)) {
    extras.add(m[1]);
  }
  return { subcommands, globalFlags, extras };
}

function docFiles(): string[] {
  const out = execFileSync(
    'git',
    ['ls-files', '-z', '--cached', '--', 'README.md', 'docs/quick-start.md', 'docs/use-cases', 'docs/sdk', 'docs/guides', 'docs/troubleshooting', 'docs/tutorials'],
    { cwd: ROOT, encoding: 'utf8' },
  );
  return out.split('\0').filter((f) => f.endsWith('.md'));
}

/** Code segments of a document: [line, text] for fenced lines (continuations joined) and inline spans. */
function codeSegments(text: string): Array<[number, string]> {
  const segs: Array<[number, string]> = [];
  const lines = text.split('\n');
  let fence: string | null = null;
  let pending: [number, string] | null = null;
  lines.forEach((raw, i) => {
    const fm = /^\s*(`{3,}|~{3,})/.exec(raw);
    if (fm) {
      if (pending) segs.push(pending);
      pending = null;
      fence = fence === null ? fm[1][0] : fence === fm[1][0] ? null : fence;
      return;
    }
    if (fence !== null) {
      const cont = raw.replace(/\s+$/, '');
      if (pending) {
        pending[1] += ' ' + cont.replace(/\\$/, '').trim();
      } else {
        pending = [i + 1, cont.replace(/\\$/, '')];
      }
      if (!cont.endsWith('\\')) {
        segs.push(pending);
        pending = null;
      }
      return;
    }
    for (const m of raw.matchAll(/(`+)([^`]|[^`][\s\S]*?[^`])\1(?!`)/g)) segs.push([i + 1, m[2]]);
  });
  if (pending) segs.push(pending);
  return segs;
}

export function collect(file: string, text: string): Mention[] {
  const found: Mention[] = [];
  for (const [line, seg] of codeSegments(text)) {
    for (const m of seg.matchAll(/aim-sdk\[([^\]]*)\]/g)) {
      for (const e of m[1].split(',')) {
        if (e.trim()) found.push({ file, line, kind: 'extra', sub: '', name: e.trim() });
      }
    }
    for (const m of seg.matchAll(/aim-sdk(?![\w\-[/.@])/g)) {
      const before = seg.slice(0, m.index).replace(/\s+$/, '');
      if (!(before === '' || /(?:^|[;&|(]|\$|then|do)$/.test(before) || /^\$|^>/.test(before) || /(?:pipx run|uvx|sudo)$/.test(before))) continue;
      let rest = seg.slice(m.index! + 'aim-sdk'.length).split(/\|\||&&|[|;]|#|\)|`/)[0];
      const words = rest.trim().split(/\s+/).filter(Boolean);
      let sub = '';
      for (const w of words) {
        if (/^--?[A-Za-z][\w-]*/.test(w)) {
          found.push({ file, line, kind: 'flag', sub, name: /^(--?[A-Za-z][\w-]*)/.exec(w)![1] });
        } else if (sub === '' && /^[a-z][a-z-]*$/.test(w)) {
          sub = w;
          found.push({ file, line, kind: 'subcommand', sub: '', name: w });
        }
      }
    }
  }
  return found;
}

export function findGaps(mentions: Mention[], sdk: SdkSurface): NameGap[] {
  const gaps: NameGap[] = [];
  for (const m of mentions) {
    let missing = false;
    if (m.kind === 'extra') missing = !sdk.extras.has(m.name);
    else if (m.kind === 'subcommand') missing = !sdk.subcommands.has(m.name);
    else if (m.sub === '') missing = !sdk.globalFlags.has(m.name);
    else if (!sdk.subcommands.has(m.sub)) continue; // reported as a subcommand
    else missing = !sdk.subcommands.get(m.sub)!.has(m.name);
    if (missing) gaps.push({ file: m.file, line: m.line, kind: m.kind, name: m.kind === 'flag' && m.sub ? `${m.sub} ${m.name}` : m.name });
  }
  return gaps;
}

const key = (g: NameGap) => `${g.file}:${g.line} ${g.kind} ${g.name}`;
const dedupe = (gs: NameGap[]) => [...new Set(gs.map(key))].sort();

const sdk = readSdkSurface();
const mentions = docFiles().flatMap((f) => collect(f, readFileSync(join(ROOT, f), 'utf8')));

describe('docs name only aim-sdk commands, flags and extras the SDK has', () => {
  it('reads the SDK surface', () => {
    expect([...sdk.subcommands.keys()]).toEqual(expect.arrayContaining(['login', 'init', 'status']));
    expect(sdk.subcommands.get('login')).toContain('--url');
    expect(sdk.extras.has('rich')).toBe(true);
  });

  it('collected the README login command and its install extra', () => {
    expect(mentions.some((m) => m.file === 'README.md' && m.kind === 'subcommand' && m.name === 'login')).toBe(true);
    expect(mentions.some((m) => m.file === 'README.md' && m.kind === 'extra' && m.name === 'rich')).toBe(true);
    expect(mentions.some((m) => m.file === 'README.md' && m.kind === 'flag' && m.sub === 'login' && m.name === '--url')).toBe(true);
  });

  it('reports a made-up subcommand, flag and extra', () => {
    const fake = collect('fake.md', '```bash\npip install "aim-sdk[nope]"\naim-sdk frobnicate --now\naim-sdk login --bogus\n```\n');
    const gaps = dedupe(findGaps(fake, sdk));
    expect(gaps).toEqual([
      'fake.md:2 extra nope',
      'fake.md:3 subcommand frobnicate',
      'fake.md:4 flag login --bogus',
    ]);
  });

  it('has no gap that is neither listed nor defined, and no listed gap that is mended', () => {
    const actual = dedupe(findGaps(mentions, sdk));
    const listed = dedupe(KNOWN_NAME_GAPS);
    expect(actual.filter((g) => !listed.includes(g)), 'named by a document, not defined or listed').toEqual([]);
    expect(listed.filter((g) => !actual.includes(g)), 'listed, no longer a gap').toEqual([]);
  });
});
