import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Checks that every `aim-sdk` subcommand, flag and install extra the Markdown under examples/, sdk/
 * and infrastructure/ names is one the Python SDK defines. To mend a gap, fix the page or the SDK
 * and remove its KNOWN_GAPS entry; a stale entry fails, so the list only shrinks.
 *
 * tests/docs-cli-commands.test.ts holds README.md and docs/ to this. The Python SDK's README is the
 * page a user reads on PyPI and an example's README is its first run, so this test carries those
 * rules to the Markdown a reader of an example, an SDK or a deployment starts from. That file's
 * reader is repeated here (importing a test file would run its tests a second time).
 *
 * Documents: the Markdown files git tracks under examples/, sdk/ and infrastructure/, the rule of
 * tests/outer-markdown-shell.test.ts (`git ls-files`, so node_modules, build output and virtual
 * environments are never read).
 *
 * What is read from a page: each line of a fenced code block (of any language; a `$ ` prompt is
 * dropped and a line ending in `\` goes on to the next) and each inline code span outside the
 * blocks. HTML comments are not shown, so they are skipped. Each is split as shell is, at `&&`,
 * `||`, `;`, `|`, `(` and `)`, quotes removed and a `#` comment dropped. Of each command:
 *
 *   (a) An `aim-sdk` command line is one where `aim-sdk` stands in the command's place: first,
 *       after `VAR=value` assignments, `sudo`, `uvx` or `pipx run`. `aim-sdk` followed by
 *       nothing, or by something that is neither a flag nor a word (a version number, a
 *       `<placeholder>`), is a program's output or a package name and is skipped. The subcommand
 *       is the first word that is not a flag; long flags (`--name`, `--name=value`) before it are
 *       the program's own, those after it the subcommand's. `--help` is always accepted. Short
 *       flags and positional words are not judged.
 *   (b) A pip install is a command whose program is pip, pip3, `python -m pip`, `uv pip` or pipx
 *       with an `install` word; each of its words `aim-sdk[extra,...]` (a version may follow)
 *       names extras, each of which must be a key of setup.py's extras_require.
 *
 * What the SDK defines is read, as text, from sdk/python, as tests/docs-cli-commands.test.ts
 * reads it: setup.py's `console_scripts` entry for `aim-sdk` names the module, the module's
 * argparse calls give the subcommands and each one's flags, and setup.py's extras_require gives
 * the extras. Nothing is run, no network is used, and no file is written.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples', 'sdk', 'infrastructure'];
const PYTHON_SDK = 'sdk/python';
const TOOL = 'aim-sdk';

type GapKind = 'subcommand' | 'flag' | 'extra';

interface Gap {
  /** The page, relative to the repository's root. */
  file: string;
  /** The line (1-based) the command starts on. */
  line: number;
  kind: GapKind;
  /** `<subcommand>`, `<subcommand> --flag`, `--flag` of aim-sdk itself, or an extra's name. */
  name: string;
}

interface KnownGap extends Gap {
  reason: string;
}

/** What failed these rules when this test was added, each with why. */
const KNOWN_GAPS: readonly KnownGap[] = [];

// ---------------------------------------------------------------- the SDK

/** The subcommands, flags and extras the Python SDK defines. */
interface Sdk {
  /** The CLI's source file, relative to the repository's root. */
  source: string;
  /** Flags of the program itself. */
  options: Set<string>;
  /** Each subcommand, with its flags. */
  subcommands: Map<string, Set<string>>;
  /** The keys of setup.py's extras_require. */
  extras: Set<string>;
}

/** The module setup.py's `console_scripts` entry names for `tool`, as a path under `folder`. */
function entryPointSource(setupPy: string, folder: string, tool: string): string | null {
  const escaped = tool.replace(/[-.]/g, '\\$&');
  const m = new RegExp(`["']\\s*${escaped}\\s*=\\s*([A-Za-z0-9_.]+)\\s*:\\s*[A-Za-z0-9_.]+\\s*["']`).exec(setupPy);
  return m ? posix.join(folder, `${m[1].replace(/\./g, '/')}.py`) : null;
}

/** The subcommands and flags an argparse program defines, read from its source. */
function argparseCommands(text: string): { options: Set<string>; subcommands: Map<string, Set<string>> } {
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
  return { options, subcommands };
}

/**
 * The keys of the dict given to `extras_require=` in setup.py: the string keys at the dict's own
 * depth, comments and the strings inside the lists skipped.
 */
function declaredExtras(setupPy: string): Set<string> {
  const extras = new Set<string>();
  const at = /\bextras_require\s*=\s*\{/.exec(setupPy);
  if (!at) return extras;
  let i = at.index + at[0].length;
  let depth = 1;
  let expectKey = true;
  while (i < setupPy.length && depth > 0) {
    const c = setupPy[i];
    if (c === '#') {
      const end = setupPy.indexOf('\n', i);
      i = end < 0 ? setupPy.length : end;
    } else if (c === '"' || c === "'") {
      const end = setupPy.indexOf(c, i + 1);
      const stop = end < 0 ? setupPy.length : end;
      if (depth === 1 && expectKey && /^\s*:/.test(setupPy.slice(stop + 1))) extras.add(setupPy.slice(i + 1, stop));
      expectKey = false;
      i = stop + 1;
    } else {
      if (c === '{' || c === '[' || c === '(') depth += 1;
      else if (c === '}' || c === ']' || c === ')') depth -= 1;
      else if (c === ',' && depth === 1) expectKey = true;
      i += 1;
    }
  }
  return extras;
}

/** The Python SDK as sdk/python defines it, read from the repository's files. */
function pythonSdk(read: (path: string) => string): Sdk {
  const setupPath = `${PYTHON_SDK}/setup.py`;
  const setupPy = read(setupPath);
  const source = entryPointSource(setupPy, PYTHON_SDK, TOOL);
  if (source === null) throw new Error(`${setupPath} has no console_scripts entry for ${TOOL}`);
  const text = read(source);
  if (!/\bargparse\.ArgumentParser\(/.test(text)) throw new Error(`${source} does not build its commands with argparse, which is all this test reads`);
  return { source, ...argparseCommands(text), extras: declaredExtras(setupPy) };
}

// ---------------------------------------------------------------- the pages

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

/** The code a page shows: each line of a fenced block (continued lines joined) and each inline code span, with its line. */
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
function splitShell(text: string): string[][] {
  const commands: string[][] = [];
  let words: string[] = [];
  let word: string | null = null;
  const endWord = () => {
    if (word !== null) words.push(word);
    word = null;
  };
  const endCommand = () => {
    endWord();
    if (words.length > 0) commands.push(words);
    words = [];
  };
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (c === "'" || c === '"') {
      const end = text.indexOf(c, i + 1);
      const stop = end < 0 ? text.length : end;
      word = (word ?? '') + text.slice(i + 1, stop);
      i = stop + 1;
    } else if (c === '\\' && i + 1 < text.length) {
      word = (word ?? '') + text[i + 1];
      i += 2;
    } else if (/\s/.test(c)) {
      endWord();
      i += 1;
    } else if (c === '#' && word === null) {
      break;
    } else if (c === ';' || c === '|' || c === '(' || c === ')' || (c === '&' && text[i + 1] === '&')) {
      endCommand();
      i += (c === '|' || c === '&') && text[i + 1] === c ? 2 : 1;
    } else {
      word = (word ?? '') + c;
      i += 1;
    }
  }
  endCommand();
  return commands;
}

/** What one page names: aim-sdk command lines (the words after `aim-sdk`) and install extras, each with its line. */
interface Named {
  commands: { line: number; args: string[] }[];
  extras: { line: number; name: string }[];
}

/** The index of a command's program: past `VAR=value` assignments, `sudo`, `uvx` and `pipx run`. */
function programAt(words: string[]): number {
  let at = 0;
  for (;;) {
    if (at < words.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(words[at]) || words[at] === 'sudo' || words[at] === 'uvx')) at += 1;
    else if (words[at] === 'pipx' && words[at + 1] === 'run') at += 2;
    else return at;
  }
}

/** Whether a command (from its program on) is a pip install. */
function isPipInstall(words: string[]): boolean {
  const [a, b, c] = words;
  const pip = /^pip3?$/.test(a) || a === 'pipx' || (/^python[0-9.]*$/.test(a) && b === '-m' && /^pip3?$/.test(c)) || (a === 'uv' && b === 'pip');
  return pip && words.includes('install');
}

/** The aim-sdk command lines and install extras one page shows. */
function namedIn(markdown: string): Named {
  const named: Named = { commands: [], extras: [] };
  for (const { line, text } of codeTexts(markdown)) {
    for (const words of splitShell(text)) {
      const rest = words.slice(programAt(words));
      if (rest[0] === TOOL) {
        const args = rest.slice(1);
        // `aim-sdk 2.0.3` or `aim-sdk <version>+source` is output or a package, not a command.
        if (args.length > 0 && (args[0].startsWith('-') || /^[a-z][a-z0-9-]*$/.test(args[0]))) named.commands.push({ line, args });
      } else if (isPipInstall(rest)) {
        for (const w of rest) {
          const m = /^aim-sdk\[([^\]]*)\]/.exec(w);
          if (!m) continue;
          for (const e of m[1].split(',')) if (e.trim() !== '') named.extras.push({ line, name: e.trim() });
        }
      }
    }
  }
  return named;
}

// ---------------------------------------------------------------- the check

/** Each subcommand and long flag of one command line that the SDK does not define. */
function undefinedIn(args: string[], sdk: Sdk): { kind: GapKind; name: string }[] {
  const out: { kind: GapKind; name: string }[] = [];
  const longFlag = (a: string) => (/^--[^-]/.test(a) ? a.replace(/=.*$/, '') : null);
  const subAt = args.findIndex((a) => !a.startsWith('-'));
  const before = subAt < 0 ? args : args.slice(0, subAt);
  for (const flag of before.map(longFlag)) {
    if (flag !== null && flag !== '--help' && !sdk.options.has(flag)) out.push({ kind: 'flag', name: flag });
  }
  if (subAt < 0) return out;
  const sub = args[subAt];
  const flags = sdk.subcommands.get(sub);
  if (flags === undefined) {
    out.push({ kind: 'subcommand', name: sub });
    return out;
  }
  for (const flag of args.slice(subAt + 1).map(longFlag)) {
    if (flag !== null && flag !== '--help' && !flags.has(flag)) out.push({ kind: 'flag', name: `${sub} ${flag}` });
  }
  return out;
}

/** Each gap of one page, and how many command lines and extras it examined. */
function gapsOf(file: string, markdown: string, sdk: Sdk): { gaps: Gap[]; examined: number } {
  const { commands, extras } = namedIn(markdown);
  const gaps: Gap[] = [
    ...commands.flatMap(({ line, args }) => undefinedIn(args, sdk).map((g) => ({ file, line, ...g }))),
    ...extras.filter((e) => !sdk.extras.has(e.name)).map(({ line, name }) => ({ file, line, kind: 'extra' as const, name })),
  ];
  return { gaps, examined: commands.length + extras.length };
}

const gapKey = (g: Gap) => `${g.file}:${g.line} ${g.kind} ${g.name}`;

/** The gaps not listed, and the listed gaps that are no longer gaps. */
function compareWithListed(found: readonly Gap[], listed: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const foundKeys = new Set(found.map(gapKey));
  const listedKeys = new Set(listed.map(gapKey));
  return {
    unlisted: [...foundKeys].filter((k) => !listedKeys.has(k)).sort(),
    stale: [...listedKeys].filter((k) => !foundKeys.has(k)).sort(),
  };
}

// ---------------------------------------------------------------- the repository

/** The Markdown files git tracks under the three folders. */
function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--', ...FOLDERS], { cwd: REPO_ROOT, maxBuffer: 64 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((f) => /\.md$/i.test(f))
    .sort();
}

const readRepo = (path: string) => readFileSync(join(REPO_ROOT, path), 'utf8');

// ---------------------------------------------------------------- tests

describe('aim-sdk names in Markdown: reading and checking', () => {
  const sdk: Sdk = {
    source: 'py/acme/cli.py',
    ...argparseCommands(
      [
        "parser = argparse.ArgumentParser(prog='aim-sdk')",
        "parser.add_argument('--version', '-V', action='version')",
        "sub = parser.add_subparsers(dest='command')",
        "login_parser = sub.add_parser('login', help='Log in')",
        'login_parser.add_argument(',
        "    '--url',",
        "    default='x',",
        ')',
        "login_parser.add_argument('--force', '-f', action='store_true')",
        "sub.add_parser('logout')",
      ].join('\n'),
    ),
    extras: declaredExtras(
      ['setup(', '    extras_require={', '        "dev": ["pytest>=7", "x"],  # "nope": [', "        'mcp': [", '            "mcp>=1.0",', '        ],', '    },', '    keywords=["a"],', ')'].join('\n'),
    ),
  };

  it('reads subcommands and flags from argparse source and extras from extras_require', () => {
    expect([...sdk.options]).toEqual(['--version', '-V']);
    expect([...sdk.subcommands.keys()]).toEqual(['login', 'logout']);
    expect([...(sdk.subcommands.get('login') ?? [])]).toEqual(['--url', '--force', '-f']);
    expect([...sdk.extras]).toEqual(['dev', 'mcp']);
    expect(entryPointSource('"console_scripts": ["aim-sdk=aim_sdk.cli:main"]', 'sdk/python', 'aim-sdk')).toBe('sdk/python/aim_sdk/cli.py');
  });

  it('collects command lines and install extras from blocks and spans, and leaves out the rest', () => {
    const sample = [
      '```bash', // 1
      'pip install "aim-sdk[mcp,rich]>=2.0"', // 2
      '$ aim-sdk login --url http://localhost:8080 \\', // 3
      '    --force', // 4
      'AIM_BOOTSTRAP_TOKEN=x aim-sdk init --name a && aim-sdk status --json # aim-sdk nope', // 5
      'aim-sdk 2.0.3', // 6
      'echo aim-sdk logout', // 7
      '```', // 8
      'Run `aim-sdk logout`, `python -m pip install aim-sdk[pqc]`, `aim-sdk[nope]` and `aim-sdk`.', // 9
      '<!-- `aim-sdk hidden` -->', // 10
      'Then `(pipx run aim-sdk --version)`.', // 11
    ].join('\n');
    const { commands, extras } = namedIn(sample);
    expect(commands.map((c) => `${c.line} ${c.args.join(' ')}`)).toEqual([
      '3 login --url http://localhost:8080 --force',
      '5 init --name a',
      '5 status --json',
      '9 logout',
      '11 --version',
    ]);
    expect(extras.map((e) => `${e.line} ${e.name}`)).toEqual(['2 mcp', '2 rich', '9 pqc']);
  });

  it('reports a made-up subcommand, flag and extra, and fails on unlisted and stale entries', () => {
    const page = '```sh\naim-sdk frobnicate\naim-sdk login --bogus --url=x -f\naim-sdk --nope\npip install aim-sdk[dev,nope]\naim-sdk logout --help\n```\n';
    const { gaps, examined } = gapsOf('doc.md', page, sdk);
    expect(examined).toBe(6);
    expect(gaps.map(gapKey)).toEqual(['doc.md:2 subcommand frobnicate', 'doc.md:3 flag login --bogus', 'doc.md:4 flag --nope', 'doc.md:5 extra nope']);
    expect(compareWithListed(gaps, gaps)).toEqual({ unlisted: [], stale: [] });
    const listed: Gap[] = [...gaps.slice(1), { file: 'doc.md', line: 9, kind: 'subcommand', name: 'logout' }];
    expect(compareWithListed(gaps, listed)).toEqual({ unlisted: ['doc.md:2 subcommand frobnicate'], stale: ['doc.md:9 subcommand logout'] });
  });
});

describe('aim-sdk names in the Markdown under examples/, sdk/ and infrastructure/', () => {
  const sdk = pythonSdk(readRepo);

  it('reads the Python SDK, which defines login with --url and the rich extra', () => {
    expect(sdk.source).toBe('sdk/python/aim_sdk/cli.py');
    expect(sdk.subcommands.get('login')?.has('--url')).toBe(true);
    expect(sdk.extras.has('rich')).toBe(true);
  });

  it('names only subcommands, flags and extras the SDK has, but for the gaps listed in KNOWN_GAPS', () => {
    const docs = documents();
    expect(docs.some((f) => f.startsWith('examples/')), 'no tracked Markdown under examples/').toBe(true);
    expect(docs).toContain('sdk/python/README.md');
    let examined = 0;
    const found: Gap[] = [];
    for (const file of docs) {
      const page = gapsOf(file, readRepo(file), sdk);
      examined += page.examined;
      found.push(...page.gaps);
    }
    console.log(`outer-markdown-aim-sdk-cli: examined ${examined} aim-sdk command lines and install extras in ${docs.length} pages; ${KNOWN_GAPS.length} gaps listed`);
    expect(examined, 'no aim-sdk command or install extra was examined').toBeGreaterThan(0);
    const { unlisted, stale } = compareWithListed(found, KNOWN_GAPS);
    expect(unlisted, 'aim-sdk subcommands, flags and extras the pages name that sdk/python does not define').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that are no longer gaps; remove them').toEqual([]);
  });
});
