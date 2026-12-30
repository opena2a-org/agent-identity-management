import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every `aim-sdk` command the product's own text tells a user to run is one the
 * command line has: an error message, a hint the SDK prints or a dashboard page
 * that names a subcommand or a flag the program does not define stops the user
 * who follows it at once, with a usage error.
 *
 * THE TEXT. The non-test source under sdk/python, sdk/typescript, sdk/java,
 * apps/backend and apps/web, found by walking those folders: every .py, .ts,
 * .tsx, .js, .jsx, .mjs, .cjs, .go and .java file and every .html, .tmpl, .tpl
 * and .gotmpl template. Installed packages, build output, virtual
 * environments, generated files (.d.ts, *.pb.go, *_gen.go, a file whose head
 * says it is generated) and tests with their fixtures are left out. Comments
 * are blanked first, so what is read is the string literals (Python docstrings
 * among them), the message templates and the text of the web pages. Markdown
 * is held by docs-cli-commands.test.ts and outer-markdown-aim-sdk-cli.test.ts.
 *
 * THE COMMANDS. Every `aim-sdk` followed by a word is taken: the word is the
 * subcommand, and the long flags written after it, up to the end of the
 * command, are its flags. The word may stand after a space, on the next line
 * (a command wrapped in a docstring or a page, or after a `\n` in a literal),
 * in quotes, and after a quote or closing tag that closes the name alone
 * (`'aim-sdk' login`). A value does not end the command, however it is
 * written: in quotes (escaped or not, joined with `=` or not), joined in
 * between two literals (`" + url + "`), an expression in braces (`${...}`,
 * an f-string's or a page's `{...}`), or inside a tag (`<b>address</b>`); the
 * flags after it are read, and so is a flag in quotes, inside a tag, or inside
 * an expression of the command (`${force ? "--force" : ""}`). The lexer that blanks the comments marks where each string
 * literal opens and closes, so a quote the text shows is told from the quote
 * that ends the literal. A command ends at the quote or the end of the literal
 * that closes it, at a backslash, `;`, `&`, `|`, `#` or the closing tag of
 * what holds it, after a word that ends in sentence punctuation, at a bare
 * `--` (what follows is another program's), where the program is named again,
 * and at the end of the line, unless the next line starts with a long flag (a
 * wrapped command, with the shell's `\` or without). A string literal that
 * goes on in the next literal, on that line or the following one,
 * is read through. `aim-sdk --flag` with no subcommand is judged against the
 * flags of the program itself. Not taken: `aim-sdk` followed by a placeholder
 * (`{verb}`, `<verb>`, `[options]`), a version or a short flag, the package
 * an install command installs (the first name after `pip install` and its
 * options, as in `pip install aim-sdk mcp`; a command later on that line is
 * taken), and a name in an address, a folder's path or another npm scope.
 * Every other occurrence is taken, prose as well: where a sentence's next
 * word is no subcommand, the occurrence stands in KNOWN_GAPS with its reason,
 * in sight.
 *
 * THE COMMAND LINE. Read as text, nothing is run. sdk/python/setup.py names the
 * console script `aim-sdk` and the function it calls; the argparse calls in
 * that function give the subcommands and the flags of each. A flag counts
 * when the subcommand accepts it: one a parser defines only to refuse (hidden
 * from the help, or answered with an error by the function the subcommand
 * runs, as `init` answers `--token`) is not a flag of the command. The TypeScript
 * package counts where it defines the program: a bin named `aim-sdk` in
 * sdk/typescript/package.json would answer the bare command as well, and the
 * bin `npx @opena2a/aim-sdk` runs (the one named after the package, else its
 * only bin) answers a command written with the package's name, so
 * `@opena2a/aim-sdk init` is judged against that bin's dispatch: the quoted
 * `case` labels of its switch are the commands, and the flag literals of the
 * module a case returns into are that command's flags, but for those the
 * module names only to refuse them.
 * outer-markdown-aim-sdk-cli.test.ts reads the argparse calls the same way; its
 * reader is unexported inside a test file, so what is needed is copied here.
 *
 * KNOWN_GAPS lists the occurrences that name what the command line lacks, each
 * with the file, the command as written (the program, the subcommand and the
 * long flags, in the order the file gives them; values and other words left
 * out) and one sentence of reason. An unlisted gap fails the test, and so does
 * a listed entry that no longer occurs. The test mends nothing.
 */

interface KnownGap {
  /** The source file, from the repository root. */
  file: string;
  /** The command as written: program, subcommand and long flags, in the file's order. */
  command: string;
  /** One sentence saying why it stands here. */
  reason: string;
}

const KNOWN_GAPS: readonly KnownGap[] = [
  {
    file: 'sdk/python/aim_sdk/cli.py',
    command: 'aim-sdk distribution',
    reason: "Prose in cli_version's docstring, \"the aim-sdk distribution's metadata\": the package's name, not a command to run.",
  },
  {
    file: 'sdk/python/aim_sdk/cli.py',
    command: 'aim-sdk with',
    reason: 'Prose in the usage docstring, "Same as `aim-sdk` with no arguments": the program run bare, not a subcommand.',
  },
  {
    file: 'sdk/python/aim_sdk/demo.py',
    command: 'aim-sdk CLI',
    reason: 'Prose in a docstring, "Entry point used by the aim-sdk CLI": the program\'s name, not a command to run.',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const SOURCE_ROOTS = ['sdk/python', 'sdk/typescript', 'sdk/java', 'apps/backend', 'apps/web'];
const SETUP_PY = 'sdk/python/setup.py';
const NPM_MANIFEST = 'sdk/typescript/package.json';
const PROGRAM = 'aim-sdk';

// ---------------------------------------------------------------------------
// Which files are read
// ---------------------------------------------------------------------------

const SOURCE_FILE = /\.(py|ts|tsx|js|jsx|mjs|cjs|go|java|html|tmpl|tpl|gotmpl)$/;

/** Folders of installed packages, build output and environments, never walked. */
const LEFT_OUT_DIRS = new Set([
  'node_modules',
  'dist',
  'build',
  'out',
  '.next',
  '.turbo',
  'coverage',
  'target',
  '.venv',
  'venv',
  '__pycache__',
  '.pytest_cache',
  '.mypy_cache',
  '.ruff_cache',
  '.git',
]);

/** Folders that hold tests or their fixtures. */
const TEST_DIRS = new Set(['test', 'tests', '__tests__', '__mocks__', 'testdata', 'e2e', 'fixtures']);

/** Whether a path, from the repository root, is a test file or lies in a test folder. */
function isTestPath(path: string): boolean {
  const parts = path.split('/');
  const base = parts[parts.length - 1];
  const dirs = parts.slice(0, -1);
  if (dirs.some((d) => TEST_DIRS.has(d))) return true;
  // Go test-helper packages: httptest-style folders such as smtptest or vaultkvtest.
  if (base.endsWith('.go') && dirs.length > 0 && /test$/.test(dirs[dirs.length - 1])) return true;
  return (
    /_test\.go$/.test(base) ||
    /^test_helpers?\.go$/.test(base) ||
    /\.(test|spec)\.[cm]?[jt]sx?$/.test(base) ||
    /^test_.*\.py$/.test(base) ||
    /_test\.py$/.test(base) ||
    base === 'conftest.py' ||
    /^(vitest|jest|playwright)\.(.*\.)?(config|setup)\.[cm]?[jt]s$/.test(base)
  );
}

/** Whether a file's name says a tool wrote it. */
function isGeneratedPath(path: string): boolean {
  return /\.d\.[cm]?ts$|\.pb\.go$|_gen\.go$|\.gen\.[cm]?[jt]sx?$|\.generated\.\w+$|\.min\.js$/.test(path);
}

/** Whether a file's first lines say a tool wrote it. */
function isGeneratedText(text: string): boolean {
  const head = text.split('\n', 6).join('\n');
  return /Code generated .* DO NOT EDIT|@generated\b/.test(head);
}

/** Whether a path, from the repository root, is one of the source files this test reads. */
function isReadSource(path: string): boolean {
  if (!SOURCE_ROOTS.some((root) => path.startsWith(`${root}/`))) return false;
  if (path.split('/').some((p) => LEFT_OUT_DIRS.has(p) || p.endsWith('.egg-info'))) return false;
  return SOURCE_FILE.test(path) && !isGeneratedPath(path) && !isTestPath(path);
}

/** Every file under a folder of the repository, left-out folders not entered, as sorted root-relative paths. */
function walk(relDir: string): string[] {
  const abs = join(REPO_ROOT, relDir);
  if (!existsSync(abs)) return [];
  const out: string[] = [];
  for (const entry of readdirSync(abs, { withFileTypes: true })) {
    const rel = `${relDir}/${entry.name}`;
    if (entry.isDirectory()) {
      if (LEFT_OUT_DIRS.has(entry.name) || entry.name.endsWith('.egg-info')) continue;
      out.push(...walk(rel));
    } else if (entry.isFile()) {
      out.push(rel);
    }
  }
  return out.sort();
}

function readRepo(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

// ---------------------------------------------------------------------------
// Comments out, strings and displayed text kept
// ---------------------------------------------------------------------------

type Lang = 'py' | 'go' | 'java' | 'js' | 'html';

/**
 * What blankComments puts in place of the quotes that open and close a string
 * literal, when asked to mark them: two code points no text holds (Unicode
 * keeps them out of interchange).
 */
const OPEN = '\uFFFE';
const CLOSE = '\uFFFF';

function langOf(path: string): Lang {
  if (path.endsWith('.py')) return 'py';
  if (path.endsWith('.go')) return 'go';
  if (path.endsWith('.java')) return 'java';
  if (/\.(html|tmpl|tpl|gotmpl)$/.test(path)) return 'html';
  return 'js';
}

/**
 * The text with every comment's characters made spaces (newlines kept, so
 * offsets and lines stay), and string literals, Python docstrings, JSX text and
 * code left as they are. A small lexer: it knows each language's quotes, its
 * escapes and its comment marks, and no more. A template loses its
 * `<!-- -->` comments and nothing else.
 *
 * With `marks`, the quotes that open and close each string literal are made
 * OPEN and CLOSE, one for one, so that a reader of the text can tell the end
 * of a literal from a quote the literal shows: every quote character left is
 * text. A template has no literals and gets no marks.
 */
function blankComments(text: string, lang: Lang, marks = false): string {
  const out = text.split('');
  const blank = (from: number, to: number): void => {
    for (let k = from; k < to; k++) if (out[k] !== '\n') out[k] = ' ';
  };
  const mark = (from: number, to: number, as: string): void => {
    if (marks) for (let k = from; k < to; k++) out[k] = as;
  };
  const n = text.length;
  if (lang === 'html') {
    for (const m of text.matchAll(/<!--[\s\S]*?(?:-->|$)/g)) blank(m.index, m.index + m[0].length);
    return out.join('');
  }
  let i = 0;
  while (i < n) {
    const c = text[i];
    const two = text.slice(i, i + 2);
    const three = text.slice(i, i + 3);
    // Comments.
    if ((lang === 'py' && c === '#') || (lang !== 'py' && two === '//')) {
      const end = text.indexOf('\n', i);
      blank(i, end < 0 ? n : end);
      i = end < 0 ? n : end;
      continue;
    }
    if (lang !== 'py' && two === '/*') {
      const end = text.indexOf('*/', i + 2);
      const stop = end < 0 ? n : end + 2;
      blank(i, stop);
      i = stop;
      continue;
    }
    // Triple-quoted strings: Python's both quotes, Java's text blocks.
    if ((lang === 'py' && (three === '"""' || three === "'''")) || (lang === 'java' && three === '"""')) {
      let j = i + 3;
      while (j < n && text.slice(j, j + 3) !== three) j += text[j] === '\\' ? 2 : 1;
      mark(i, i + 3, OPEN);
      if (j < n) mark(j, j + 3, CLOSE);
      i = Math.min(n, j + 3);
      continue;
    }
    // Multi-line strings: JS template literals (escapes) and Go raw strings (none).
    if (c === '`' && (lang === 'js' || lang === 'go')) {
      let j = i + 1;
      while (j < n && text[j] !== '`') j += lang === 'js' && text[j] === '\\' ? 2 : 1;
      mark(i, i + 1, OPEN);
      if (j < n) mark(j, j + 1, CLOSE);
      i = Math.min(n, j + 1);
      continue;
    }
    // One-line strings and character literals.
    if (c === '"' || c === "'") {
      let j = i + 1;
      while (j < n && text[j] !== c && text[j] !== '\n') j += text[j] === '\\' ? 2 : 1;
      mark(i, i + 1, OPEN);
      if (j < n && text[j] === c) mark(j, j + 1, CLOSE);
      i = Math.min(n, j + 1);
      continue;
    }
    i++;
  }
  return out.join('');
}

// ---------------------------------------------------------------------------
// The command line, read from its source
// ---------------------------------------------------------------------------

/** What one program defines. */
interface CommandLine {
  /** Flags of the program itself, written before any subcommand. */
  flags: Set<string>;
  /** Each subcommand, with the flags it accepts. */
  commands: Map<string, Set<string>>;
}

/** The module file and the function setup.py's console script of this name runs. */
function consoleEntry(setupPy: string, script: string): { file: string; fn: string } {
  const entry = new RegExp(`["']${script}\\s*=\\s*([\\w.]+):(\\w+)["']`).exec(blankComments(setupPy, 'py'));
  if (!entry) throw new Error(`${SETUP_PY} has no console script ${script}`);
  return { file: `sdk/python/${entry[1].replace(/\./g, '/')}.py`, fn: entry[2] };
}

/** A top-level Python function, from its `def` to the next line that starts at the margin. */
function pythonFunction(source: string, name: string): string {
  const start = new RegExp(`^def ${name}\\(`, 'm').exec(source);
  if (!start) throw new Error(`no top-level function ${name}`);
  const rest = source.slice(start.index);
  const next = /\n(?=[^\s)\]}])/.exec(rest);
  return next ? rest.slice(0, next.index) : rest;
}

/** Where the quoted text that opens at `at` ends: the index just past its closing quote. */
function quoteEnd(text: string, at: number): number {
  const quote = text.startsWith(text[at].repeat(3), at) ? text[at].repeat(3) : text[at];
  let j = at + quote.length;
  while (j < text.length && !text.startsWith(quote, j)) j += text[j] === '\\' ? 2 : 1;
  return Math.min(text.length, j + quote.length);
}

/** The index of the bracket that closes the one at `open`, quoted text read through; -1 when none does. */
function closeOf(text: string, open: number): number {
  let depth = 0;
  for (let i = open; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'" || c === '`') i = quoteEnd(text, i) - 1;
    else if (c === '(' || c === '[' || c === '{') depth++;
    else if ((c === ')' || c === ']' || c === '}') && --depth === 0) return i;
  }
  return -1;
}

/** The text with every quoted run made an empty string, so that what a message says is not read as code. */
function unquoted(text: string): string {
  let out = '';
  for (let i = 0; i < text.length; ) {
    const c = text[i];
    if (c === '"' || c === "'" || c === '`') {
      out += '""';
      i = quoteEnd(text, i);
    } else {
      out += c;
      i++;
    }
  }
  return out;
}

/** The arguments of the Python call whose opening parenthesis is at `open`. */
function pythonCall(source: string, open: number): string {
  const close = closeOf(source, open);
  if (close < 0) throw new Error(`a call that does not close: ${source.slice(open - 20, open + 40)}`);
  return source.slice(open + 1, close);
}

/**
 * The attributes of the parsed arguments a Python function refuses whatever
 * else is given: a statement of the function's own body (not one inside
 * another condition) that reads `if args.x:`, `if args.x is not None:` or the
 * same through `getattr(args, 'x', ...)`, the one test of its condition, and
 * whose block ends by returning a non-zero status, raising, exiting non-zero
 * or calling a parser's error(). The arguments are the function's first
 * parameter, or what it assigns from parse_args().
 */
function refusedAttributes(fn: string): Set<string> {
  const refused = new Set<string>();
  const arg = /^def \w+\(\s*(\w+)/.exec(fn)?.[1] ?? /(\w+)\s*=\s*\w+\.parse_args\(/.exec(fn)?.[1];
  if (!arg) return refused;
  const lines = fn.split('\n');
  const own = Math.min(...lines.slice(1).filter((l) => l.trim() !== '').map((l) => (/^[ \t]*/.exec(l) ?? [''])[0].length));
  const test = new RegExp(
    `^([ \\t]*)if\\s+(?:${arg}\\.(\\w+)|getattr\\(\\s*${arg}\\s*,\\s*["'](\\w+)["'][^()]*\\))(?:\\s+is\\s+not\\s+None)?\\s*:(.*)$`,
  );
  const indentOf = (line: string): number => (/^[ \t]*/.exec(line) ?? [''])[0].length;
  lines.forEach((line, k) => {
    const m = test.exec(line);
    if (!m || m[1].length !== own) return;
    const block = m[4].trim() ? [m[4]] : [];
    for (let j = k + 1; j < lines.length && !m[4].trim(); j++) {
      if (lines[j].trim() === '') continue;
      if (indentOf(lines[j]) <= m[1].length) break;
      block.push(lines[j]);
    }
    if (block.length === 0) return;
    // The block's own statements: the lines at its first line's depth, a closing bracket apart.
    const depth = indentOf(block[0]);
    const last = block.filter((b) => indentOf(b) === depth && !/^[)\]},\s]*$/.test(b.trim())).pop() ?? '';
    if (/^(?:return\s+-?[1-9]\d*\s*$|raise\b|(?:sys\.)?exit\(\s*-?[1-9]|\w+\.error\()/.test(last.trim())) {
      refused.add(m[2] ?? m[3]);
    }
  });
  return refused;
}

/**
 * The subcommands the argparse calls of a module's function define, and the
 * flags each accepts. A flag is accepted when the parser defines it, shows it
 * (its help is not argparse.SUPPRESS) and neither the function the
 * subcommand runs (`set_defaults(func=...)`) nor the entry function refuses
 * it: `init` defines `--token` only so that it can answer it with an error.
 */
function readArgparse(module: string, fn: string): CommandLine {
  const blanked = blankComments(module, 'py');
  const source = pythonFunction(blanked, fn);
  const helpOf = (call: string): string[] => (/\badd_help\s*=\s*False\b/.test(unquoted(call)) ? [] : ['-h', '--help']);
  const commands = new Map<string, Set<string>>();
  const flagsOf = new Map<string, Set<string>>(); // parser variable -> its flags
  const top = [...source.matchAll(/(\w+)\s*=\s*argparse\.ArgumentParser\(/g)];
  if (top.length !== 1) throw new Error(`expected one argparse.ArgumentParser in ${fn}, found ${top.length}`);
  const flags = new Set(helpOf(pythonCall(source, top[0].index + top[0][0].length - 1)));
  flagsOf.set(top[0][1], flags);
  for (const m of source.matchAll(/(?:(\w+)\s*=\s*)?\w+\.add_parser\(\s*(?:["']([\w-]+)["'])?/g)) {
    if (!m[2]) throw new Error(`an add_parser call whose name cannot be read: ${m[0]}`);
    const own = new Set(helpOf(pythonCall(source, source.indexOf('(', m.index))));
    commands.set(m[2], own);
    if (m[1]) flagsOf.set(m[1], own);
  }
  // What each parser refuses, by the attribute a flag is stored under.
  const refusedByEntry = refusedAttributes(source);
  const refusedOf = new Map<Set<string>, Set<string>>();
  for (const m of source.matchAll(/(\w+)\.set_defaults\(\s*func\s*=\s*([\w.]+)/g)) {
    const own = flagsOf.get(m[1]);
    if (own) refusedOf.set(own, refusedAttributes(pythonFunction(blanked, m[2])));
  }
  for (const m of source.matchAll(/(\w+)\.add_argument\(\s*((?:["'][^"']*["']\s*,?\s*)*)/g)) {
    const names = [...m[2].matchAll(/["']([^"']*)["']/g)].map((n) => n[1]);
    const own = flagsOf.get(m[1]);
    if (!own || names.length === 0) throw new Error(`an add_argument call that cannot be read: ${m[0]}`);
    const call = pythonCall(source, source.indexOf('(', m.index));
    // The attribute argparse stores it under: `dest`, else the first long name.
    const stored =
      /\bdest\s*=\s*["'](\w+)["']/.exec(call)?.[1] ??
      (names.find((n) => n.startsWith('--')) ?? names[0]).replace(/^-+/, '').replace(/-/g, '_');
    const hidden = /\bhelp\s*=\s*argparse\.SUPPRESS\b/.test(unquoted(call));
    const refused = refusedByEntry.has(stored) || (refusedOf.get(own)?.has(stored) ?? false);
    if (hidden || refused) continue;
    for (const name of names) if (name.startsWith('-')) own.add(name);
  }
  return { flags, commands };
}

interface NpmManifest {
  name?: string;
  bin?: string | Record<string, string>;
}

/** The programs an npm manifest defines, each with its file; a bare string is named after the package. */
function binsOf(manifest: NpmManifest): Map<string, string> {
  const unscoped = (manifest.name ?? '').replace(/^@[^/]+\//, '');
  if (typeof manifest.bin === 'string') return new Map([[unscoped, manifest.bin]]);
  return new Map(Object.entries(manifest.bin ?? {}));
}

/** The file `npx <package>` runs: the bin named after the package, else its only bin, else none. */
function binRunByNpx(manifest: NpmManifest): string | undefined {
  const bins = binsOf(manifest);
  const unscoped = (manifest.name ?? '').replace(/^@[^/]+\//, '');
  return bins.get(unscoped) ?? (bins.size === 1 ? [...bins.values()][0] : undefined);
}

/** The TypeScript source a built bin comes from: ./dist/a/b.js is src/a/b.ts. */
function binSource(packageDir: string, bin: string): string {
  return `${packageDir}/${bin.replace(/^\.\//, '').replace(/^dist\//, 'src/').replace(/\.[cm]?js$/, '.ts')}`;
}

const CASE_LABEL = /\bcase\s+(['"])([^'"\n]+)\1\s*:/g;
const FLAG_LITERAL = /(['"])(--?[A-Za-z][\w-]*)\1/g;

/** The named imports of a module from files beside it, each resolved to a path `read` can answer. */
function relativeImports(
  source: string,
  file: string,
  read: (path: string) => string | undefined,
): { names: string[]; path: string }[] {
  const out: { names: string[]; path: string }[] = [];
  for (const m of source.matchAll(/\bimport\s*\{([^}]*)\}\s*from\s*(['"])(\.[^'"]*)\2/g)) {
    const base = posix.join(posix.dirname(file), m[3]);
    const path = [`${base}.ts`, `${base}/index.ts`].find((p) => read(p) !== undefined);
    const names = m[1].split(',').map((n) => n.trim().split(/\s+as\s+/).pop() ?? '').filter(Boolean);
    if (path) out.push({ names, path });
  }
  return out;
}

/** Whether a run of statements ends by refusing: its last one returns a failure, throws or exits non-zero. */
function endsInRefusal(statements: string): boolean {
  const last = unquoted(statements)
    .split(';')
    .map((piece) => piece.replace(/^[\s{}]+|[\s{}]+$/g, ''))
    .filter(Boolean)
    .pop();
  return /^(?:return\s+-?[1-9]\d*$|return\s*\{\s*ok\s*:\s*false\b|throw\b|process\.exit\(\s*-?[1-9])/.test(last ?? '');
}

/** The quoted `case` labels of a source, labels that fall through together, each group with what it runs. */
function caseGroups(source: string): { labels: string[]; body: string }[] {
  const closes: number[] = []; // where each switch ends
  for (const m of source.matchAll(/\bswitch\s*\(/g)) {
    const paren = closeOf(source, m.index + m[0].length - 1);
    const brace = paren < 0 ? -1 : source.indexOf('{', paren);
    if (brace >= 0) closes.push(closeOf(source, brace));
  }
  const labels = [...source.matchAll(CASE_LABEL)];
  const groups: { labels: string[]; body: string }[] = [];
  let group: string[] = [];
  labels.forEach((label, k) => {
    group.push(label[2]);
    const from = label.index + label[0].length;
    const ends = [k + 1 < labels.length ? labels[k + 1].index : source.length, source.indexOf('default:', from), ...closes];
    const body = source.slice(from, Math.min(...ends.filter((e) => e >= from)));
    if (body.trim() === '') return; // falls through to the next label
    groups.push({ labels: group, body });
    group = [];
  });
  return groups;
}

/**
 * The flags a module names only to refuse them: a flag literal, or a constant
 * that holds one, that an `if` compares its subject with (`===`, `includes`,
 * `startsWith`; several joined by `||`) and answers by returning a failure,
 * throwing or exiting non-zero, and a `case` label answered the same way.
 */
function refusedFlags(source: string): Set<string> {
  const refused = new Set<string>();
  const held = new Map<string, string>(); // constant -> the flag it holds
  for (const m of source.matchAll(/\b(?:const|let|var)\s+(\w+)\s*(?::[^=;]+)?=\s*(['"])(--?[A-Za-z][\w-]*)\2/g)) held.set(m[1], m[3]);
  const flagOf = (word: string): string | undefined => /^(['"])(--?[A-Za-z][\w-]*)\1$/.exec(word)?.[2] ?? held.get(word);
  for (const m of source.matchAll(/\bif\s*\(/g)) {
    const open = m.index + m[0].length - 1;
    const close = closeOf(source, open);
    if (close < 0) continue;
    const flags = source
      .slice(open + 1, close)
      .split('||')
      .map((part) => {
        const test = part.trim().replace(/^\((.*)\)$/s, '$1').trim();
        const sides = /^(\S+)\s*===?\s*(\S+)$/.exec(test);
        const called = /^[\w.[\]]+\.(?:includes|startsWith)\(\s*(\S+?)\s*\)$/.exec(test);
        return sides ? flagOf(sides[2]) ?? flagOf(sides[1]) : called ? flagOf(called[1]) : undefined;
      });
    if (flags.some((f) => f === undefined)) continue;
    const rest = source.slice(close + 1);
    const block = /^\s*\{/.test(rest) ? closeOf(rest, rest.indexOf('{')) : -1;
    const then = block >= 0 ? rest.slice(0, block + 1) : (/^[^;\n]*/.exec(rest) ?? [''])[0];
    if (endsInRefusal(then)) for (const f of flags) refused.add(f as string);
  }
  for (const group of caseGroups(source)) {
    if (endsInRefusal(group.body)) for (const label of group.labels) if (label.startsWith('-')) refused.add(label);
  }
  return refused;
}

/**
 * The command line of a bin that dispatches on its first argument with a
 * switch: each quoted `case` label is a command, or a flag of the program when
 * it starts with a dash, and labels that fall through share what follows. A
 * label whose case only refuses is none. A command's flags are the flag
 * literals of the module whose function the case returns into, but for those
 * the module names only to refuse them (refusedFlags). When the entry file
 * has no such switch (a thin shell), the dispatch is the first module it
 * imports that has one.
 */
function readSwitchDispatch(entry: string, read: (path: string) => string | undefined): CommandLine {
  const load = (path: string): string | undefined => {
    const text = read(path);
    return text === undefined ? undefined : blankComments(text, 'js');
  };
  const hasCases = (text: string | undefined): text is string => text !== undefined && [...text.matchAll(CASE_LABEL)].length > 0;
  let file = entry;
  let source = load(entry);
  if (source === undefined) throw new Error(`the bin's source ${entry} cannot be read`);
  if (!hasCases(source)) {
    const next = relativeImportsAll(source, entry, read).find((p) => hasCases(load(p)));
    if (!next) throw new Error(`no switch on the command in ${entry} or a module it imports`);
    file = next;
    source = load(next) as string;
  }
  const imports = relativeImports(source, file, read);
  const flags = new Set<string>();
  const commands = new Map<string, Set<string>>();
  for (const { labels, body } of caseGroups(source)) {
    if (endsInRefusal(body)) continue; // named only to be refused
    const own = new Set<string>();
    for (const call of body.matchAll(/\breturn\s+(?:await\s+)?(\w+)\s*\(/g)) {
      const module = imports.find((i) => i.names.includes(call[1]));
      const text = module ? load(module.path) ?? '' : '';
      const refused = refusedFlags(text);
      for (const f of text.matchAll(FLAG_LITERAL)) if (!refused.has(f[2])) own.add(f[2]);
    }
    for (const name of labels) {
      if (name.startsWith('-')) flags.add(name);
      else commands.set(name, own);
    }
  }
  return { flags, commands };
}

/** Every module beside it that a file imports from, named imports or not. */
function relativeImportsAll(source: string, file: string, read: (path: string) => string | undefined): string[] {
  const out: string[] = [];
  for (const m of source.matchAll(/\bfrom\s*(['"])(\.[^'"]*)\1/g)) {
    const base = posix.join(posix.dirname(file), m[2]);
    const path = [`${base}.ts`, `${base}/index.ts`].find((p) => read(p) !== undefined);
    if (path) out.push(path);
  }
  return out;
}

/** What answers a command, by how it is written. */
interface Defined {
  /** A bare `aim-sdk`: the Python SDK's console script, and the npm package's bin of that name if it has one. */
  bare: CommandLine[];
  /** The npm package's name; a command written with it (`npx @scope/aim-sdk ...`) runs `npx`. */
  npmName: string;
  /** What `npx <npmName>` runs; empty when the package has no bin npx can pick. */
  npx: CommandLine[];
}

function readDefined(): Defined {
  const entry = consoleEntry(readRepo(SETUP_PY), PROGRAM);
  const python = readArgparse(readRepo(entry.file), entry.fn);
  const manifest = JSON.parse(readRepo(NPM_MANIFEST)) as NpmManifest;
  const packageDir = posix.dirname(NPM_MANIFEST);
  const read = (path: string): string | undefined => (existsSync(join(REPO_ROOT, path)) ? readRepo(path) : undefined);
  const lineOf = (bin: string | undefined): CommandLine[] => (bin ? [readSwitchDispatch(binSource(packageDir, bin), read)] : []);
  return {
    bare: [python, ...lineOf(binsOf(manifest).get(PROGRAM))],
    npmName: manifest.name ?? '',
    npx: lineOf(binRunByNpx(manifest)),
  };
}

// ---------------------------------------------------------------------------
// The commands the text gives
// ---------------------------------------------------------------------------

interface Occurrence {
  line: number;
  /** `aim-sdk`, or the npm package's name when the command is written with it. */
  program: string;
  /** The subcommand, or null when only flags of the program itself follow. */
  subcommand: string | null;
  /** The long flags, in the order written. */
  flags: string[];
  /** Program, subcommand and long flags, in the order written. */
  command: string;
}

/**
 * `aim-sdk` where a program's name can stand: not in a longer name, an extras
 * list, an address or a folder's path. The program run by its path
 * (`./aim-sdk`, `.venv/bin/aim-sdk`) is the program. What may follow the name
 * is all that can stand between it and a subcommand: a space, the end of the
 * line (a command wrapped onto the next one), a line break written `\n`, a
 * quote or a closing tag around the name alone, or the end of the literal.
 */
const NAMED =
  /(?:(?<![\w@/.-])(@[\w.-]+\/)?|(?<=(?<![\w@.-])(?:\.\/|[~\w./-]*\/bin\/)))aim-sdk(?=\s|["'`\uFFFE\uFFFF]|\\["'`nrt]|<\/)/g;
/**
 * An install command that has come to its first package: the tool, the verb
 * and nothing but options since. The name that stands next is the package
 * installed and the words after it are more packages. Any other `aim-sdk` on
 * the line is read as a command, whatever joins it to the install.
 */
const INSTALLS_NEXT = /\b(?:pip3?|pipx|uv|poetry|npm|pnpm|yarn)\s+(?:pip\s+)?(?:install|add|i|uninstall|remove|show|download)(?:[ \t]+-[\w=.:/-]*)*[ \t]+$/;
/** The close of one string literal and the opening of the next, on the same line or the following one. */
const LITERAL_JOIN = /^\uFFFF+[ \t]*\+?[ \t]*(?:\r?\n[ \t]*)?\+?[ \t]*[fFrRbBuU]{0,2}\uFFFE+/;
/** An expression joined in between two literals, on one line or two: `" + url + "`, `" + (force ? "--force" : "") + "`. */
const JOINED_VALUE = /^\uFFFF+[ \t]*\+[ \t]*(?:\r?\n[ \t]*)?([^\n;]*?)\+[ \t]*(?:\r?\n[ \t]*)?[fFrRbBuU]{0,2}\uFFFE+/;
/** What a literal is joined or formatted with when no literal follows: the rest of the line. */
const JOINED_TAIL = /^\uFFFF+[ \t]*(?:[+%]|\.format\()([^\n;]*)/;
/** The space a page writes as an expression: `{" "}`. */
const WRITTEN_SPACE = /^\{[\uFFFE"'][ \t]*[\uFFFF"']\}/;
/** A long flag inside an expression of the command: `${force ? "--force" : ""}`. */
const INNER_FLAG = /(?<![\w-])--[A-Za-z][\w-]*/g;
const innerFlags = (expression: string): string[] => [...expression.matchAll(INNER_FLAG)].map((m) => m[0]);
/** One line break in the shown text, real or written `\n`, with a shell's `\` before it and the next line's indentation. */
const LINE_WRAP = /^[ \t]*(?:\\{1,2}[ \t]*)?(?:\r?\n|(?:\\r)?\\n)[ \t]*/;
/** A quote or a closing tag that stands right after the name and closes it alone: `'aim-sdk' login`. */
const NAME_CLOSE = /^(?:\\?["'`]|<\/[\w.-]*>)/;
/** An opening tag with attributes, before the subcommand: `aim-sdk <b class="cmd">login</b>`. */
const ATTRIBUTED_TAG = /^<([A-Za-z][\w.-]*)(?:[ \t]+[\w:-]+=(?:["\uFFFE][^"\n\uFFFE\uFFFF]*["\uFFFF]|\{[^{}\n]*\}))+[ \t]*>/;
const LONG_FLAG = /^--[A-Za-z][\w-]*/;
/** A word that is the program's name again: another command starts there. */
const NAME_AGAIN = /(?:^|\/)aim-sdk$/;

/**
 * Where the quoted value that opens at `at` ends, just past its closing quote:
 * a quote of the shown text (escaped or not) up to the same quote, or a marked
 * literal up to its close (JSX text and attributes, where the lexer sees a
 * string). -1 when no quote opens there or none closes it on the line.
 */
function quotedValueEnd(text: string, at: number): number {
  const marked = text[at] === OPEN;
  const open = marked ? [OPEN, CLOSE] : /^\\?(["'`])/.exec(text.slice(at, at + 2));
  if (!open) return -1;
  for (let j = at + open[0].length; j < text.length && text[j] !== '\n'; j++) {
    if (text[j] !== open[1]) continue;
    while (marked && text[j + 1] === CLOSE) j++;
    return j + 1;
  }
  return -1;
}

/**
 * The word that starts at `from`, up to a space, a quote, a backslash or the
 * end of the literal. Read as part of the word, and written `{value}` in what
 * is returned: an expression in braces (a template's `${...}`, an f-string's
 * or a page's `{...}`), whatever it holds, and a quoted value joined with `=`.
 * The long flags an expression holds are returned beside the word. An
 * apostrophe between two letters is a letter.
 */
function readWord(text: string, from: number): { raw: string; end: number; flags: string[] } | null {
  let q = from;
  let raw = '';
  const flags: string[] = [];
  for (;;) {
    const ahead = text.slice(q, q + 400);
    const plain = /^[^\s"'`\\${\uFFFE\uFFFF]+|^\$(?!\{)/.exec(ahead);
    if (plain) {
      raw += plain[0];
      q += plain[0].length;
      continue;
    }
    if (WRITTEN_SPACE.test(ahead)) break;
    const brace = ahead.startsWith('${') ? q + 1 : ahead[0] === '{' ? q : -1;
    if (brace >= 0) {
      const close = closeOf(text, brace);
      const closes = close >= 0 && !text.slice(q, close).includes('\n');
      if (closes) flags.push(...innerFlags(text.slice(brace + 1, close)));
      raw += closes ? '{value}' : text.slice(q, brace + 1);
      q = closes ? close + 1 : brace + 1;
      continue;
    }
    if (/\w$/.test(raw) && /^'\w/.test(ahead)) {
      raw += "'";
      q++;
      continue;
    }
    const end = raw.endsWith('=') ? quotedValueEnd(text, q) : -1;
    if (end < 0) break;
    raw += 'value';
    q = end;
  }
  return q > from ? { raw, end: q, flags } : null;
}

/**
 * The subcommand and long flags written from `from`, just after the program's
 * name; null when no command is. Every long flag up to the end of the command
 * is returned: a value is read past, however it is written (quoted, joined in
 * between two literals, an expression in braces, inside a tag), the flags an
 * expression of the command holds are the command's, and a line break that a
 * long flag follows is read past.
 */
function readCommand(text: string, from: number): { subcommand: string | null; flags: string[] } | null {
  let p = from + (NAME_CLOSE.exec(text.slice(from, from + 40))?.[0].length ?? 0);
  let subcommand: string | null | undefined;
  const flags: string[] = [];
  const opened: string[] = []; // the tags opened inside the command
  /** Where a word ends the command: a shell's separator, a comment, or the closing tag of what holds the command. */
  const cutOf = (raw: string): number => {
    for (const m of raw.matchAll(/[\\;|&#]|<\/([\w.-]*)|<([A-Za-z][\w.-]*)/g)) {
      if (m[2] !== undefined) opened.push(m[2]);
      else if (m[1] !== undefined && opened.includes(m[1])) opened.splice(opened.lastIndexOf(m[1]), 1);
      else return m.index;
    }
    return -1;
  };
  for (;;) {
    let spaced = false;
    for (;;) {
      const ahead = text.slice(p, p + 400);
      const space = /^(?:[ \t]|\\t)+/.exec(ahead) ?? WRITTEN_SPACE.exec(ahead);
      const join = space ? null : LITERAL_JOIN.exec(ahead);
      const value = space || join ? null : JOINED_VALUE.exec(ahead);
      const tag = space || join || value || subcommand !== undefined || !spaced ? null : ATTRIBUTED_TAG.exec(ahead);
      let wrap = space || join || value || tag ? null : LINE_WRAP.exec(ahead);
      // A line break is read past when the subcommand, or a long flag of the command, stands on the next line.
      const next = wrap ? text.slice(p + wrap[0].length, p + wrap[0].length + 8) : '';
      if (wrap && !(subcommand === undefined ? /^(?:--)?[A-Za-z]/ : /^[[(]*--[A-Za-z]/).test(next)) wrap = null;
      const gap = space ?? join ?? value ?? tag ?? wrap;
      if (!gap) {
        // A literal joined or formatted with an expression and no literal after it: the flags the expression holds.
        if (subcommand !== undefined) flags.push(...innerFlags(JOINED_TAIL.exec(ahead)?.[1] ?? ''));
        break;
      }
      if (value && subcommand === undefined) return null; // the subcommand is a value: none is written
      if (value) flags.push(...innerFlags(value[1]));
      if (tag) opened.push(tag[1]);
      if (space || wrap) spaced = true;
      p += gap[0].length;
    }
    if (!spaced) break;
    // What stands in quotes is one word: the word itself when it is a subcommand or a flag in quotes
    // (`aim-sdk 'login' "--force"`), else a value. What is written right after it belongs to it.
    const quoted = quotedValueEnd(text, p);
    if (quoted < 0 && /^\\?["'`]/.test(text.slice(p, p + 2))) break; // a quote nothing closes: the command's own
    const inner = quoted >= 0 ? text.slice(p, quoted).replace(/[\\"'`\uFFFE\uFFFF]/g, '') : '';
    const said = /^(?:--)?[A-Za-z][\w-]*(?:=[^\s;|&#<]*)?$/.test(inner) ? inner : 'value';
    if (quoted >= 0 && said === 'value' && subcommand === undefined) return null; // no subcommand is written
    const word = readWord(text, quoted >= 0 ? quoted : p);
    if (quoted < 0 && !word) break;
    const raw = `${quoted >= 0 ? said : ''}${word?.raw ?? ''}`;
    p = word?.end ?? quoted;
    const cut = cutOf(raw);
    const kept = cut >= 0 ? raw.slice(0, cut) : raw;
    // The command ends at a cut, after sentence punctuation, and at the quote that closes it.
    const ends = cut >= 0 || /[.,:;!?][)\]]*$/.test(kept) || /^\\?["'`]/.test(text.slice(p, p + 2));
    // The word without what stands around it: `<b>login</b>`, `<i>--force</i>`, `class="x">--force</span>`, `{{ if .F }}--force`.
    const bare = kept
      .replace(/^[^<>]*>/, '')
      .replace(/^<([A-Za-z][\w.-]*)>([^<>]*)<\/\1>/, '$2')
      .replace(/^(?:<[A-Za-z][^<>]*>|\{value\})+(?=[[(]*--)/, '');
    const trimmed = bare.replace(/[.,:;!?)\]]+$/, '');
    if (quoted < 0 && NAME_AGAIN.test(trimmed)) {
      if (subcommand === undefined) return null;
      break;
    }
    if (subcommand === undefined) {
      // A first word in brackets or braces is a placeholder, not a subcommand; a possessive is its noun.
      const flag = LONG_FLAG.exec(trimmed);
      const noun = trimmed.replace(/(?<=\w)\{value\}$/, '').replace(/'\w*$/, '');
      if (flag) {
        subcommand = null;
        flags.push(flag[0]);
      } else if (/^[A-Za-z][\w-]*$/.test(noun)) {
        subcommand = noun;
      } else {
        return null;
      }
    } else {
      if (kept === '--') break; // what follows is the program `aim-sdk run` starts
      const flag = LONG_FLAG.exec(trimmed.replace(/^[[(]+/, ''));
      if (flag) flags.push(flag[0]);
      else if (subcommand === null) break; // the program's own flags end at the first other word
    }
    flags.push(...(word?.flags ?? []));
    if (ends) break;
  }
  return subcommand === undefined ? null : { subcommand, flags };
}

/** Every `aim-sdk` command in a text whose comments are blanked and whose literals are marked. */
function commandsOf(text: string, npmName: string): Occurrence[] {
  const out: Occurrence[] = [];
  let line = 1;
  let counted = 0;
  for (const m of text.matchAll(NAMED)) {
    const program = m[1] ? `${m[1]}${PROGRAM}` : PROGRAM;
    if (m[1] && program !== npmName) continue; // another scope's package
    const lineStart = text.lastIndexOf('\n', m.index) + 1;
    if (INSTALLS_NEXT.test(text.slice(lineStart, m.index))) continue;
    const read = readCommand(text, m.index + m[0].length);
    if (!read) continue;
    for (; counted < m.index; counted++) if (text.charCodeAt(counted) === 10) line++;
    const words = [program, ...(read.subcommand === null ? [] : [read.subcommand]), ...read.flags];
    out.push({ line, program, subcommand: read.subcommand, flags: read.flags, command: words.join(' ') });
  }
  return out;
}

// ---------------------------------------------------------------------------
// The comparison
// ---------------------------------------------------------------------------

/** What an occurrence names that no command line answering it defines; empty when it names nothing such. */
function lacking(occurrence: Occurrence, defined: Defined): string[] {
  const lines = occurrence.program === PROGRAM ? defined.bare : defined.npx;
  const { subcommand, flags } = occurrence;
  if (subcommand === null) return flags.filter((f) => !lines.some((l) => l.flags.has(f))).map((f) => `flag ${f}`);
  if (!lines.some((l) => l.commands.has(subcommand))) return [`subcommand ${subcommand}`];
  const accepted = new Set(lines.flatMap((l) => [...(l.commands.get(subcommand) ?? [])]));
  return flags.filter((f) => !accepted.has(f)).map((f) => `flag ${f} of ${subcommand}`);
}

interface Gap {
  file: string;
  line: number;
  command: string;
  lacks: string[];
}

interface Examined {
  commands: number;
  gaps: Gap[];
}

/** The commands a file's text gives, and those among them the command line lacks. */
function examine(file: string, text: string, defined: Defined): Examined {
  const commands = commandsOf(blankComments(text, langOf(file), true), defined.npmName);
  const gaps: Gap[] = [];
  for (const occurrence of commands) {
    const lacks = lacking(occurrence, defined);
    if (lacks.length > 0) gaps.push({ file, line: occurrence.line, command: occurrence.command, lacks });
  }
  return { commands: commands.length, gaps };
}

/** The gaps not listed, and the listed entries that no longer occur. */
function compare(found: readonly Gap[], listed: readonly KnownGap[]): { unlisted: string[]; stale: string[] } {
  const key = (g: { file: string; command: string }): string => `${g.file}: ${g.command}`;
  const foundKeys = new Set(found.map(key));
  const listedKeys = new Set(listed.map(key));
  return {
    unlisted: found.filter((g) => !listedKeys.has(key(g))).map((g) => `${g.file}:${g.line}: ${g.command} (no ${g.lacks.join(', no ')})`),
    stale: [...listedKeys].filter((k) => !foundKeys.has(k)),
  };
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('aim-sdk commands in own text: reading the command line', () => {
  const module = [
    'def helper():',
    "    other = argparse.ArgumentParser(prog='other')",
    '',
    'def main():',
    "    parser = argparse.ArgumentParser(prog='aim-sdk')",
    "    parser.add_argument('--version', '-V', action='version')",
    "    sub = parser.add_subparsers(dest='command')",
    "    login_parser = sub.add_parser(\n        'login',\n        help='Log in',\n    )",
    "    login_parser.add_argument(\n        '--url',\n        default='x')",
    "    login_parser.add_argument('--force', '-f', action='store_true')",
    "    # sub.add_parser('gone')",
    "    sub.add_parser('logout')",
    '',
    "if __name__ == '__main__':",
    '    sys.exit(main())',
  ].join('\n');

  it('reads the console entry point from the packaging file', () => {
    const setupPy = 'setup(\n  entry_points={"console_scripts": [\n    # "aim-sdk=old.cli:run",\n    "aim-sdk=aim_sdk.cli:main",\n  ]},\n)';
    expect(consoleEntry(setupPy, 'aim-sdk')).toEqual({ file: 'sdk/python/aim_sdk/cli.py', fn: 'main' });
    expect(() => consoleEntry('setup(name="aim-sdk")', 'aim-sdk')).toThrow('no console script');
  });

  it('reads the subcommands and the flags of each from the entry function alone', () => {
    const line = readArgparse(module, 'main');
    expect([...line.flags]).toEqual(['-h', '--help', '--version', '-V']);
    expect([...line.commands.keys()]).toEqual(['login', 'logout']);
    expect([...(line.commands.get('login') ?? [])]).toEqual(['-h', '--help', '--url', '--force', '-f']);
    expect([...(line.commands.get('logout') ?? [])]).toEqual(['-h', '--help']);
  });

  it('refuses an entry function or an argparse call it cannot read', () => {
    const parser = 'def main():\n    p = argparse.ArgumentParser()\n';
    expect(() => readArgparse(module, 'run')).toThrow('no top-level function run');
    expect(() => readArgparse('def main():\n    pass\n', 'main')).toThrow('expected one argparse.ArgumentParser');
    expect(() => readArgparse(`${parser}    s.add_parser(NAME)`, 'main')).toThrow('add_parser');
    expect(() => readArgparse(`${parser}    p.add_argument(FLAG)`, 'main')).toThrow('add_argument');
    expect(() => readArgparse(`${parser}    group.add_argument('--x')`, 'main')).toThrow('add_argument');
  });

  it('leaves out a flag the parser defines only so that the command refuses it', () => {
    const refusing = [
      'def init(args):',
      "    if getattr(args, 'token', None) is not None:",
      '        # Refused whatever it holds.',
      '        print("Error: the token is read from the environment, not from a flag (see --help).")',
      '        return 1',
      "    if getattr(args, 'json', False):",
      '        print(json.dumps(answer))',
      '        return 0',
      '    if args.dry_run:',
      '        if not ready():',
      '            return 1',
      '        print("would register")',
      '    if not signed_in():',
      "        if getattr(args, 'json', False):",
      '            print(json.dumps({"authenticated": False}))',
      '            return 1',
      '        return 1',
      '    return 0',
      '',
      'def demo(options):',
      '    if options.legacy:',
      '        raise SystemExit(',
      '            "--old is gone"',
      '        )',
      '    if options.cleanup: return cleanup()',
      '    if options.ci and options.interactive:',
      '        return 1',
      '    return 0',
      '',
      'def main():',
      "    parser = argparse.ArgumentParser(prog='aim-sdk')",
      "    parser.add_argument('--trace', help=argparse.SUPPRESS)",
      "    parser.add_argument('--verbose', action='store_true')",
      "    sub = parser.add_subparsers(dest='command')",
      "    init_parser = sub.add_parser('init', help='Register (a first agent)')",
      "    init_parser.add_argument('--token', default=None, help=argparse.SUPPRESS)",
      "    init_parser.add_argument('--url', help='shown: help=argparse.SUPPRESS is only said in this text')",
      "    init_parser.add_argument('--json', action='store_true')",
      "    init_parser.add_argument('--dry-run', action='store_true')",
      "    init_parser.add_argument('--verbose', action='store_true')",
      '    init_parser.set_defaults(func=init)',
      "    demo_parser = sub.add_parser('demo')",
      "    demo_parser.add_argument('--old', dest='legacy', action='store_true')",
      "    demo_parser.add_argument('--cleanup', action='store_true')",
      "    demo_parser.add_argument('--ci', action='store_true')",
      "    demo_parser.add_argument('--interactive', action='store_true')",
      "    demo_parser.add_argument('--token')",
      '    demo_parser.set_defaults(func=demo)',
      "    sub.add_parser('bare', add_help=False)",
      '    args = parser.parse_args()',
      '    if args.verbose:',
      "        parser.error('--verbose is not supported')",
      '    return args.func(args)',
    ].join('\n');
    const line = readArgparse(refusing, 'main');
    // --trace is kept out of the help, --verbose is refused by the entry function itself.
    expect([...line.flags]).toEqual(['-h', '--help']);
    // --token is hidden and refused by init(); a flag tested with another, or under another condition, is not refused.
    expect([...(line.commands.get('init') ?? [])]).toEqual(['-h', '--help', '--url', '--json', '--dry-run']);
    // --old is refused through its dest; demo's own --token is not init's.
    expect([...(line.commands.get('demo') ?? [])]).toEqual(['-h', '--help', '--cleanup', '--ci', '--interactive', '--token']);
    expect([...(line.commands.get('bare') ?? [])]).toEqual([]);
    expect(() => readArgparse(`${refusing.replace('func=init', 'func=gone')}`, 'main')).toThrow('no top-level function gone');
  });

  it('picks the bin npx runs for the package, and the source it is built from', () => {
    expect(binRunByNpx({ name: '@opena2a/aim-sdk', bin: { 'aim-arp': './dist/arp/cli/aim-arp.js' } })).toBe('./dist/arp/cli/aim-arp.js');
    expect(binRunByNpx({ name: '@opena2a/aim-sdk', bin: { 'aim-arp': './a.js', 'aim-sdk': './b.js' } })).toBe('./b.js');
    expect(binRunByNpx({ name: '@opena2a/aim-sdk', bin: { one: './a.js', two: './b.js' } })).toBeUndefined();
    expect(binRunByNpx({ name: '@opena2a/aim-sdk' })).toBeUndefined();
    expect([...binsOf({ name: '@opena2a/aim-sdk', bin: './dist/cli.js' })]).toEqual([['aim-sdk', './dist/cli.js']]);
    expect(binSource('sdk/typescript', './dist/arp/cli/aim-arp.js')).toBe('sdk/typescript/src/arp/cli/aim-arp.ts');
  });

  it('reads the commands and flags of a bin that dispatches with a switch', () => {
    const files: Record<string, string> = {
      'pkg/src/cli/bin.ts': "import { dispatch } from './main';\ndispatch(process.argv.slice(2));\n",
      'pkg/src/cli/main.ts': [
        "import { runInit, scrub } from '../init';",
        "import { loadConfig } from '../config';",
        "import { runTelemetry } from './telemetry';",
        'switch (command) {',
        "  case 'init':",
        '    return runInit(argv.slice(1));',
        "  case 'telemetry': {",
        '    const config = loadConfig();',
        '    return runTelemetry(argv[1], config);',
        '  }',
        "  // case 'register':",
        "  case 'version':",
        "  case '--version':",
        "  case '-V':",
        '    console.log(version());',
        '    return 0;',
        "  case 'enroll':",
        "  case '--enroll':",
        "    console.error('enrollment is held; nothing was sent');",
        '    return 1;',
        '  default:',
        "    console.error(scrub(command) + ': run --help');",
        '}',
      ].join('\n'),
      'pkg/src/init.ts': [
        "const VALUE_FLAGS = new Set(['--url', '--name']);",
        "export const REFUSED_TOKEN_FLAG = '--token';",
        'const OLD: string = "--legacy";',
        "if (raw === '-h' || raw === \"--help\") help(); // '--gone'",
        'if (flag === REFUSED_TOKEN_FLAG) {',
        "  return { ok: false, error: 'the token is read from the environment; not from a flag' };",
        '}',
        "if (OLD === flag || flag === '--older') throw new Error('gone');",
        "if (argv.includes('--password')) return 1;",
        "if (flag === '--json') { if (bad) { return 1; } json = true; }",
        "if (flag === '--dry' && strict) return 1;",
        'switch (flag) {',
        "  case '--secret':",
        "  case '--key':",
        "    console.error('refused');",
        '    return 2;',
        "  case '--quiet':",
        '    quiet = true;',
        '    break;',
        '}',
        'process.exit(1);',
      ].join('\n'),
      'pkg/src/config.ts': "export const flag = '--config';\n",
      'pkg/src/cli/telemetry.ts': "const known = { 'opt-out': ['--no-purge'] };\n",
    };
    const line = readSwitchDispatch('pkg/src/cli/bin.ts', (path) => files[path]);
    expect([...line.flags]).toEqual(['--version', '-V']);
    expect([...line.commands.keys()]).toEqual(['init', 'telemetry', 'version']);
    // Left out of init: the flags its module names only to refuse them, by a constant, a literal, a list or a case.
    expect([...(line.commands.get('init') ?? [])]).toEqual(['--url', '--name', '-h', '--help', '--json', '--dry', '--quiet']);
    expect([...(line.commands.get('telemetry') ?? [])]).toEqual(['--no-purge']);
    expect([...(line.commands.get('version') ?? [])]).toEqual([]);
    expect(() => readSwitchDispatch('pkg/src/cli/missing.ts', (path) => files[path])).toThrow('cannot be read');
    expect(() => readSwitchDispatch('pkg/src/config.ts', (path) => files[path])).toThrow('no switch');
  });
});

describe('aim-sdk commands in own text: taking them from the text', () => {
  const NPM = '@opena2a/aim-sdk';
  const shown = (text: string, lang: Lang = 'py'): string[] =>
    commandsOf(blankComments(text, lang, true), NPM).map((c) => `${c.line} ${c.command}`);

  it('takes the subcommand and the long flags of string literals and docstrings', () => {
    const python = [
      '"""', // 1
      '    aim-sdk login --url http://localhost:8080  # Login to self-hosted --not-this', // 2
      '    AIM_BOOTSTRAP_TOKEN=aim_ob_... aim-sdk init   # Register', // 3
      '"""', // 4
      'print("Run \'aim-sdk login\' to authenticate --not-this")', // 5
      'print(f"sign in first: aim-sdk login --force --url {aim_url}")', // 6
      'USAGE = "Usage: aim-sdk run [--name NAME] [--quiet] -- <program> --theirs, e.g. aim-sdk run -- python agent.py"', // 7
      'print("aim-sdk run: the program did not load --not-this")', // 8
      'print("then run aim-sdk init again with --name <another-name>. Not --this")', // 9
      'print("  1. Remove the stale sign-in:  aim-sdk logout\\n  2. --not-this")', // 10
      'print("aim-sdk login --url=http://x --allow-http -f")', // 11
    ].join('\n');
    expect(shown(python)).toEqual([
      '2 aim-sdk login --url',
      '3 aim-sdk init',
      '5 aim-sdk login',
      '6 aim-sdk login --force --url',
      '7 aim-sdk run --name --quiet',
      '7 aim-sdk run',
      '8 aim-sdk run',
      '9 aim-sdk init --name',
      '10 aim-sdk logout',
      '11 aim-sdk login --url --allow-http',
    ]);
  });

  it('reads a command through a string literal that goes on in the next line', () => {
    const python = [
      'raise ConfigurationError(', // 1
      '    f"start one locally, or run \'aim-sdk login "', // 2
      '    f"--url <URL>\' to point the SDK at your server."', // 3
      ')', // 4
      'hints = ["aim-sdk status",', // 5
      '         "--json is not part of the line above"]', // 6
      'const hint = "run aim-sdk login " +', // 7
      '  "--force first";', // 8
    ].join('\n');
    expect(shown(python)).toEqual(['2 aim-sdk login --url', '5 aim-sdk status', '7 aim-sdk login --force']);
  });

  it('takes commands from templates and the text of web pages', () => {
    const page = [
      'const commands = [origin ? `aim-sdk login --url ${origin}` : "aim-sdk login", detect(name)].join("\\n");', // 1
      'return (', // 2
      '  <p>', // 3
      '    Run <code className="font-mono">aim-sdk status</code> to confirm --not-this.', // 4
      '    {/* aim-sdk frobnicate */}', // 5
      '  </p>', // 6
      ');', // 7
      'const install = `pip install aim-sdk && aim-sdk login --url ${origin}`;', // 8
    ].join('\n');
    expect(shown(page, 'js')).toEqual(['1 aim-sdk login --url', '1 aim-sdk login', '4 aim-sdk status', '8 aim-sdk login --url']);
    expect(shown('<p>Run aim-sdk login.</p>\n<!-- aim-sdk gone -->\n<b>aim-sdk demo --cleanup</b>', 'html')).toEqual([
      '1 aim-sdk login',
      '3 aim-sdk demo --cleanup',
    ]);
    expect(shown('msg := "Run `aim-sdk login --force`" // aim-sdk gone\n/* aim-sdk gone */ s := `aim-sdk status --json`', 'go')).toEqual([
      '1 aim-sdk login --force',
      '2 aim-sdk status --json',
    ]);
    expect(shown('String s = "Run aim-sdk demo"; /** {@code aim-sdk gone} */', 'java')).toEqual(['1 aim-sdk demo']);
  });

  it('takes the flags of the program itself, and a command written with the npm package name', () => {
    expect(shown('print("`aim-sdk --version`, `-V` and `aim-sdk version` print it")')).toEqual(['1 aim-sdk --version', '1 aim-sdk version']);
    expect(shown('print("aim-sdk --version prints --not-this")')).toEqual(['1 aim-sdk --version']);
    const ts = [
      'err(`  ${ENV}=<token> npx @opena2a/aim-sdk init [--url <url>] [--name <name>]`);', // 1
      "err('Run `npx @opena2a/aim-sdk init --help` for usage.');", // 2
      "log('Run any of these as: npx @opena2a/aim-sdk telemetry <subcommand>\\n');", // 3
      "log('npx @other/aim-sdk frobnicate');", // 4
    ].join('\n');
    expect(shown(ts, 'js')).toEqual([
      '1 @opena2a/aim-sdk init --url --name',
      '2 @opena2a/aim-sdk init --help',
      '3 @opena2a/aim-sdk telemetry',
    ]);
  });

  it('leaves out comments, placeholders, versions, install commands and names that are not the program', () => {
    const python = [
      '# run aim-sdk frobnicate', // a comment
      'print(f"aim-sdk {cli_version()}")', // a version
      'print(f"  aim-sdk {verb} --url https://aim.example.com")', // a placeholder
      'print("aim-sdk <verb> and aim-sdk [options] and aim-sdk 2.0.3 and aim-sdk -V")',
      'if "aim_sdk" in package_lower or "aim-sdk" in package_lower:', // code after a literal
      'print("pip install aim-sdk mcp")',
      'print("npm install --save @opena2a/aim-sdk zod")',
      'print("pip install \\"aim-sdk[pqc]\\" or aim-sdk==1.2.3")',
      'print("see https://github.com/opena2a-org/aim-sdk for more, or sdk/aim-sdk here, or my-aim-sdk login")',
      'print("aim-sdk\'s own files and aim-sdk.")',
    ].join('\n');
    expect(shown(python)).toEqual([]);
  });

  it('takes a command written after an install command, however the two are joined', () => {
    const python = [
      'print("pip install aim-sdk, then run aim-sdk frobnicate")', // 1
      'print("pip install aim-sdk\\nthen run aim-sdk frobnicate --now")', // 2
      'print("pip install aim-sdk then run aim-sdk login --url <address>")', // 3
      'print("pip install requests then aim-sdk login")', // 4
      'print("npm install -g @opena2a/aim-sdk and then npx @opena2a/aim-sdk init")', // 5
      'print("after pip install --upgrade aim-sdk run `aim-sdk status --json`")', // 6
      'print("pip install mcp aim-sdk langchain")', // 7: not the first package, so in sight
      'print("pip3 install -U --pre aim-sdk mcp; uv pip install aim-sdk mcp; poetry add aim-sdk mcp")', // 8
    ].join('\n');
    expect(shown(python)).toEqual([
      '1 aim-sdk frobnicate',
      '2 aim-sdk frobnicate --now',
      '3 aim-sdk login --url',
      '4 aim-sdk login',
      '5 @opena2a/aim-sdk init',
      '6 aim-sdk status --json',
      '7 aim-sdk langchain',
    ]);
  });

  it('reads on past a quoted, joined, templated or tagged value to the flags after it', () => {
    const python = [
      'print("aim-sdk login --url \\"https://aim.example.com\\" --frce")', // 1: escaped quotes
      "print('aim-sdk init --name \"my agent\" --token x')", // 2: the other quote
      'print("aim-sdk init --name \'my agent\' --json, then --not-this")', // 3
      'print("aim-sdk login --url=\'http://x y\' --force")', // 4: a value joined with =
      'print("aim-sdk login --url " + aim_url + " --frce")', // 5: a value joined between two literals
      'print("aim-sdk login --url " + str(aim_url) +', // 6
      '      " --frce")', // 7
      'print("aim-sdk login " + "--force " "--frce")', // 8: literals joined on one line
      'print("aim-sdk init --name o\'brien --frce")', // 9: an apostrophe in a word
      'print("Run \'aim-sdk login --force\' or \'aim-sdk status\' --not-this")', // 10: the quote that closes the command
      'print("aim-sdk login --url \'unclosed --not-this")', // 11
      'print("aim-sdk " + verb + " --not-this")', // 12: a subcommand that is not written
      'print("aim-sdk login then aim-sdk status --json")', // 13: the next command's flags are its own
    ].join('\n');
    expect(shown(python)).toEqual([
      '1 aim-sdk login --url --frce',
      '2 aim-sdk init --name --token',
      '3 aim-sdk init --name --json',
      '4 aim-sdk login --url --force',
      '5 aim-sdk login --url --frce',
      '6 aim-sdk login --url --frce',
      '8 aim-sdk login --force --frce',
      '9 aim-sdk init --name --frce',
      '10 aim-sdk login --force',
      '10 aim-sdk status',
      '11 aim-sdk login --url',
      '13 aim-sdk login',
      '13 aim-sdk status --json',
    ]);
    const page = [
      'const a = `aim-sdk login --url "${origin}" --frce`;', // 1
      'const b = `aim-sdk login --url ${origin ? origin : "https://aim.example.com"} --frce`;', // 2
      "const c = 'aim-sdk login --url ' + origin + ' --frce';", // 3
      '<code>aim-sdk login --url <b>address</b> --frce</code> --not-this', // 4
      '<code>aim-sdk login <span className="flag">--frce</span> <em>--force</em></code>', // 5
      '<code>aim-sdk</code> frobnicate and <code className="font-mono">aim-sdk <b>signin</b></code>', // 6
      'Don\'t forget <code>aim-sdk init --name "my agent" --frce</code>', // 7
      '<code>aim-sdk init --name "my agent" --frce</code>', // 8
    ].join('\n');
    expect(shown(page, 'js')).toEqual([
      '1 aim-sdk login --url --frce',
      '2 aim-sdk login --url --frce',
      '3 aim-sdk login --url --frce',
      '4 aim-sdk login --url --frce',
      '5 aim-sdk login --frce --force',
      '6 aim-sdk frobnicate',
      '6 aim-sdk signin',
      '7 aim-sdk init --name --frce',
      '8 aim-sdk init --name --frce',
    ]);
    expect(shown('<p>aim-sdk login --url "{{ .URL }}" --frce</p>\n<p>the <code>aim-sdk</code> login <i>--frce</i></p>', 'html')).toEqual([
      '1 aim-sdk login --url --frce',
      '2 aim-sdk login --frce',
    ]);
    expect(shown('msg := "aim-sdk login --url " + url + " --frce"\ns := `aim-sdk init --name "my agent" --frce`', 'go')).toEqual([
      '1 aim-sdk login --url --frce',
      '2 aim-sdk init --name --frce',
    ]);
    expect(shown('String s = "aim-sdk login --url \\"" + url + "\\" --frce";', 'java')).toEqual(['1 aim-sdk login --url --frce']);
  });

  it('takes the flags an expression of the command holds', () => {
    const python = [
      'print(f"aim-sdk login{\' --frce\' if force else \'\'} --force")', // 1
      'print("aim-sdk login " + ("--frce" if force else "") + " --force")', // 2
      'print("aim-sdk login " + ("--frce" if force else ""))', // 3
      'print("aim-sdk login %s" % ("--frce" if force else ""))', // 4
      'print("aim-sdk login {}".format("--frce"))', // 5
      'print(f"aim-sdk {verb} --url {aim_url}", "--not-this")', // 6: no subcommand is written
      'print("aim-sdk login --url {" + "unclosed")', // 7
    ].join('\n');
    expect(shown(python)).toEqual([
      '1 aim-sdk login --frce --force',
      '2 aim-sdk login --frce --force',
      '3 aim-sdk login --frce',
      '4 aim-sdk login --frce',
      '5 aim-sdk login --frce',
      '7 aim-sdk login --url',
    ]);
    const page = [
      'const d = `aim-sdk login ${force ? "--frce" : ""} --force`;', // 1
      'const e = `aim-sdk login ${origin ? `--url ${origin}` : ""}`;', // 2
      "const f = 'aim-sdk login ' + (force ? '--frce' : '');", // 3
      '<code>aim-sdk login{" "}{force ? "--frce" : ""}{" "}--force</code>', // 4
    ].join('\n');
    expect(shown(page, 'js')).toEqual([
      '1 aim-sdk login --frce --force',
      '2 aim-sdk login --url',
      '3 aim-sdk login --frce',
      '4 aim-sdk login --frce --force',
    ]);
    expect(shown('<p>aim-sdk login {{ if .Force }}--frce{{ end }} --force</p>', 'html')).toEqual(['1 aim-sdk login --frce --force']);
    expect(shown('msg := "aim-sdk login " + forceFlag("--frce") + " --force"', 'go')).toEqual(['1 aim-sdk login --frce --force']);
  });

  it('takes a command wrapped onto the next line', () => {
    const python = [
      '"""', // 1
      'With no sign-in stored, the device grant `aim-sdk', // 2
      'frobnicate` uses, to --not-this. Entry point of aim-sdk', // 3
      '    login --frce and of the aim-sdk', // 4
      '', // 5
      'status after a blank line is another paragraph.', // 6
      '    aim-sdk login --url <address> \\', // 7
      '        --frce --force', // 8
      '    aim-sdk init', // 9
      '        --name NAME   the flags listed under it', // 10
      '    aim-sdk status', // 11
      '    aim-sdk logout', // 12
      '    python agent.py --not-this', // 13
      '"""', // 14
      'print("Signed out of aim-sdk\\nfrobnicate --now")', // 15
      'print("aim-sdk login --url <address>\\n    --frce\\nThen --not-this")', // 16
    ].join('\n');
    expect(shown(python)).toEqual([
      '2 aim-sdk frobnicate',
      '3 aim-sdk login --frce',
      '7 aim-sdk login --url --frce --force',
      '9 aim-sdk init --name',
      '11 aim-sdk status',
      '12 aim-sdk logout',
      '15 aim-sdk frobnicate --now',
      '16 aim-sdk login --url --frce',
    ]);
    const page = '<p>\n  Sign in with <code>aim-sdk\n  signin</code> first, then aim-sdk status\n  --frce.\n</p>';
    expect(shown(page, 'js')).toEqual(['2 aim-sdk signin', '3 aim-sdk status --frce']);
    expect(shown(page, 'html')).toEqual(['2 aim-sdk signin', '3 aim-sdk status --frce']);
  });

  it('takes a name closed by a quote or a tag, a word in quotes, and a possessive as its noun', () => {
    const python = [
      'print("Same as `aim-sdk` frobnicate, or \'aim-sdk\' login --frce, or \\"aim-sdk\\" status")', // 1
      'print("aim-sdk \'frobnicate\' \\"--frce\\" \'--url=x\' --name \'my agent\' --force")', // 2
      'print("the aim-sdk distribution\'s metadata. Not --this")', // 3
      'print("aim-sdk \'two words\' and \'aim-sdk\'s\' and `aim-sdk`.")', // 4: no subcommand is written
      'print("aim-sdk\\tlogin\\r\\n  --frce")', // 5
    ].join('\n');
    expect(shown(python)).toEqual([
      '1 aim-sdk frobnicate',
      '1 aim-sdk login --frce',
      '1 aim-sdk status',
      '2 aim-sdk frobnicate --frce --url --name --force',
      '3 aim-sdk distribution',
      '5 aim-sdk login --frce',
    ]);
  });

  it('takes the program run by its path, and leaves a folder or an address of that name', () => {
    const python = [
      'print("run .venv/bin/aim-sdk frobnicate, or ./aim-sdk login, or ~/.local/bin/aim-sdk status --json")', // 1
      'print("see https://github.com/opena2a-org/aim-sdk for more, or sdk/aim-sdk here, or .aim-sdk there")', // 2
    ].join('\n');
    expect(shown(python)).toEqual(['1 aim-sdk frobnicate', '1 aim-sdk login', '1 aim-sdk status --json']);
  });

  it('leaves tests, fixtures, generated files and installed packages out of what is read', () => {
    const read = [
      'sdk/python/aim_sdk/cli.py',
      'sdk/python/demo_agent.py',
      'sdk/typescript/src/cli/init.ts',
      'sdk/java/src/main/java/org/opena2a/aim/client/AgentType.java',
      'apps/backend/internal/interfaces/http/handlers/sdk_handler.go',
      'apps/backend/internal/infrastructure/email/templates/welcome.html',
      'apps/web/app/device/page.tsx',
      'apps/web/lib/sdk-tabs.ts',
    ];
    const leftOut = [
      'sdk/python/tests/test_cli.py',
      'sdk/python/aim_sdk/test_cli.py',
      'sdk/python/conftest.py',
      'sdk/python/aim_sdk.egg-info/entry_points.py',
      'sdk/python/.venv/lib/site.py',
      'sdk/python/README.md',
      'sdk/typescript/tests/own-text-aim-sdk-commands.test.ts',
      'sdk/typescript/tests/fixtures/sample.ts',
      'sdk/typescript/src/cli/init.test.ts',
      'sdk/typescript/dist/index.js',
      'sdk/typescript/node_modules/commander/index.js',
      'sdk/typescript/vitest.harness.config.ts',
      'sdk/java/src/test/java/org/opena2a/aim/ClientTest.java',
      'sdk/java/target/classes/Generated.java',
      'apps/backend/internal/application/agent_service_test.go',
      'apps/backend/internal/smtptest/server.go',
      'apps/backend/internal/api/api.pb.go',
      'apps/web/next-env.d.ts',
      'apps/web/.next/server/app/page.js',
      'apps/web/components/agent/first-run-panel.test.tsx',
      'docs/index.html',
      'examples/demo/agent.py',
    ];
    expect(read.filter((p) => !isReadSource(p))).toEqual([]);
    expect(leftOut.filter((p) => isReadSource(p))).toEqual([]);
    expect(isGeneratedText('// Code generated by sqlc. DO NOT EDIT.\npackage db\n')).toBe(true);
    expect(isGeneratedText('/* @generated */\nexport {};\n')).toBe(true);
    expect(isGeneratedText('"""Command line of the SDK."""\nprint("generated")\n')).toBe(false);
  });
});

describe('aim-sdk commands in own text: comparing with the command line', () => {
  const python: CommandLine = {
    flags: new Set(['-h', '--help', '--version', '-V']),
    commands: new Map([
      ['login', new Set(['-h', '--help', '--url', '--force', '-f'])],
      ['init', new Set(['-h', '--help', '--url', '--name'])],
      ['status', new Set(['-h', '--help', '--json'])],
    ]),
  };
  const npm: CommandLine = {
    flags: new Set(['--help']),
    commands: new Map([
      ['init', new Set(['--url', '--name', '--help'])],
      ['telemetry', new Set(['--no-purge'])],
    ]),
  };
  const defined: Defined = { bare: [python], npmName: '@opena2a/aim-sdk', npx: [npm] };
  const gapsIn = (text: string, file = 'sdk/python/aim_sdk/hints.py', against: Defined = defined): string[] =>
    examine(file, text, against).gaps.map((g) => `${g.line} ${g.command}: ${g.lacks.join('; ')}`);

  it('reports a planted aim-sdk command the command line lacks', () => {
    expect(gapsIn('print("Not signed in. Run: aim-sdk frobnicate --url <address>")')).toEqual([
      '1 aim-sdk frobnicate --url: subcommand frobnicate',
    ]);
    expect(gapsIn('const hint = <code>aim-sdk signin</code>;', 'apps/web/app/device/page.tsx')).toEqual(['1 aim-sdk signin: subcommand signin']);
    expect(gapsIn('return fmt.Errorf("run `aim-sdk enroll` first")', 'apps/backend/internal/x.go')).toEqual(['1 aim-sdk enroll: subcommand enroll']);
    expect(gapsIn('print("aim-sdk Login")')).toEqual(['1 aim-sdk Login: subcommand Login']);
  });

  it('reports a planted flag the subcommand does not accept', () => {
    expect(gapsIn('print("aim-sdk login --url <address> --frce --json")\nprint("aim-sdk status --json")')).toEqual([
      '1 aim-sdk login --url --frce --json: flag --frce of login; flag --json of login',
    ]);
    expect(gapsIn('print("aim-sdk --verbose")')).toEqual(['1 aim-sdk --verbose: flag --verbose']);
  });

  it('reports a planted flag written after a quoted value, and a planted command wrapped onto the next line', () => {
    expect(gapsIn('const hint = `aim-sdk login --url "${origin}" --frce`;', 'apps/web/app/device/page.tsx')).toEqual([
      '1 aim-sdk login --url --frce: flag --frce of login',
    ]);
    expect(gapsIn('print("aim-sdk init --name \\"my agent\\" --token x")')).toEqual(['1 aim-sdk init --name --token: flag --token of init']);
    expect(gapsIn('print("aim-sdk login --url " + aim_url + " --frce")')).toEqual(['1 aim-sdk login --url --frce: flag --frce of login']);
    expect(gapsIn('const hint = `aim-sdk login ${force ? "--frce" : ""}`;', 'apps/web/lib/sdk-tabs.ts')).toEqual([
      '1 aim-sdk login --frce: flag --frce of login',
    ]);
    expect(gapsIn('"""\nthe device grant `aim-sdk\nfrobnicate` uses, and aim-sdk\nlogin, and aim-sdk status\n    --frce\n"""')).toEqual([
      '2 aim-sdk frobnicate: subcommand frobnicate',
      '4 aim-sdk status --frce: flag --frce of status',
    ]);
    expect(gapsIn('<p>Run <code>aim-sdk\n  signin</code> or <code>aim-sdk</code> enroll</p>', 'apps/web/app/device/page.tsx')).toEqual([
      '1 aim-sdk signin: subcommand signin',
      '2 aim-sdk enroll: subcommand enroll',
    ]);
  });

  it('reports a flag the command defines only to refuse it, and a command that follows an install', () => {
    const module = [
      'def init(args):',
      "    if getattr(args, 'token', None) is not None:",
      '        return 1',
      '    return 0',
      '',
      'def main():',
      "    parser = argparse.ArgumentParser(prog='aim-sdk')",
      "    sub = parser.add_subparsers(dest='command')",
      "    init_parser = sub.add_parser('init')",
      "    init_parser.add_argument('--token', default=None, help=argparse.SUPPRESS)",
      "    init_parser.add_argument('--url')",
      '    init_parser.set_defaults(func=init)',
    ].join('\n');
    const bin = [
      "const REFUSED_TOKEN_FLAG = '--token';",
      "const VALUE_FLAGS = new Set(['--url']);",
      'if (flag === REFUSED_TOKEN_FLAG) return { ok: false, error: REFUSED };',
      "switch (command) { case 'init': return runInit(argv); }",
    ].join('\n');
    const files: Record<string, string> = { 'pkg/src/bin.ts': `import { runInit } from './bin';\n${bin}` };
    const read: Defined = {
      bare: [readArgparse(module, 'main')],
      npmName: '@opena2a/aim-sdk',
      npx: [readSwitchDispatch('pkg/src/bin.ts', (path) => files[path])],
    };
    const text = [
      'print("AIM_BOOTSTRAP_TOKEN is not set. Run: aim-sdk init --token <token> --url <address>")',
      'print("or: npx @opena2a/aim-sdk init --url <address> --token <token>")',
      'print("pip install aim-sdk, then run aim-sdk frobnicate")',
      'print("pip install aim-sdk\\nthen run aim-sdk frobnicate")',
    ].join('\n');
    expect(gapsIn(text, 'x.py', read)).toEqual([
      '1 aim-sdk init --token --url: flag --token of init',
      '2 @opena2a/aim-sdk init --url --token: flag --token of init',
      '3 aim-sdk frobnicate: subcommand frobnicate',
      '4 aim-sdk frobnicate: subcommand frobnicate',
    ]);
  });

  it('accepts what the command line defines', () => {
    const text = [
      'print("aim-sdk login --url <address> --force")',
      'print("aim-sdk init --name <name> --help")',
      'print("aim-sdk status --json, or `aim-sdk --version`")',
      'print("`npx @opena2a/aim-sdk init --url <url>` and `npx @opena2a/aim-sdk telemetry opt-out --no-purge`")',
    ].join('\n');
    expect(examine('sdk/python/aim_sdk/hints.py', text, defined)).toEqual({ commands: 6, gaps: [] });
  });

  it('judges a command written with the npm package name against the bin npx runs, not the console script', () => {
    expect(gapsIn('print("npx @opena2a/aim-sdk login")')).toEqual(['1 @opena2a/aim-sdk login: subcommand login']);
    expect(gapsIn('print("aim-sdk telemetry status")')).toEqual(['1 aim-sdk telemetry: subcommand telemetry']);
    expect(gapsIn('print("npx @opena2a/aim-sdk init --force")')).toEqual(['1 @opena2a/aim-sdk init --force: flag --force of init']);
    // A package with no bin npx can pick answers nothing.
    expect(gapsIn('print("npx @opena2a/aim-sdk init")', 'x.py', { ...defined, npx: [] })).toEqual(['1 @opena2a/aim-sdk init: subcommand init']);
    // A bin named aim-sdk in the npm package answers the bare command too.
    const both: Defined = { ...defined, bare: [python, npm] };
    const bare = 'print("aim-sdk telemetry --no-purge")\nprint("aim-sdk init --force")\nprint("aim-sdk login --no-purge")';
    expect(gapsIn(bare, 'x.py', both)).toEqual(['2 aim-sdk init --force: flag --force of init', '3 aim-sdk login --no-purge: flag --no-purge of login']);
  });

  it('fails on a gap that is not listed and on a listed entry that no longer occurs', () => {
    const found = examine('sdk/python/aim_sdk/hints.py', 'print("Run: aim-sdk frobnicate")\nprint("aim-sdk login --frce")', defined).gaps;
    const listed: KnownGap[] = found.map((g) => ({ file: g.file, command: g.command, reason: 'Planted.' }));
    expect(compare(found, listed)).toEqual({ unlisted: [], stale: [] });
    expect(compare(found, listed.slice(1))).toEqual({
      unlisted: ['sdk/python/aim_sdk/hints.py:1: aim-sdk frobnicate (no subcommand frobnicate)'],
      stale: [],
    });
    expect(compare(found.slice(1), listed)).toEqual({ unlisted: [], stale: ['sdk/python/aim_sdk/hints.py: aim-sdk frobnicate'] });
    // The same command in another file is another entry.
    expect(compare(found, listed.map((g) => ({ ...g, file: 'sdk/python/aim_sdk/other.py' }))).unlisted).toHaveLength(2);
  });
});

describe('aim-sdk commands in the SDKs, the backend and the web app', () => {
  const defined = readDefined();
  const files = SOURCE_ROOTS.flatMap((root) => walk(root)).filter(isReadSource);
  const examined = files.flatMap((file) => {
    const text = readRepo(file);
    return isGeneratedText(text) ? [] : [{ file, ...examine(file, text, defined) }];
  });
  const commandsUnder = (root: string): number =>
    examined.filter((e) => e.file.startsWith(`${root}/`)).reduce((sum, e) => sum + e.commands, 0);

  it('reads a command line with subcommands, login among them', () => {
    const [python] = defined.bare;
    expect(python.commands.size, 'subcommands read from the console script').toBeGreaterThan(0);
    expect([...python.commands.keys()]).toContain('login');
    expect([...(python.commands.get('login') ?? [])], 'flags of login').toContain('--url');
    expect([...python.flags], 'flags of the program').toContain('--version');
    expect([...(python.commands.get('status') ?? [])], 'flags of status').toContain('--json');
    // init defines --token only to refuse it, in both SDKs: it is not a flag init accepts.
    expect([...(python.commands.get('init') ?? [])], 'flags of init').toContain('--url');
    expect([...(python.commands.get('init') ?? [])], 'flags of init').not.toContain('--token');
    for (const line of defined.npx) expect([...(line.commands.get('init') ?? [])], 'flags of npx init').not.toContain('--token');
    const planted = 'print("Run: aim-sdk init --token <token>, or npx @opena2a/aim-sdk init --token <token>")';
    expect(examine('sdk/python/aim_sdk/planted.py', planted, defined).gaps.map((g) => `${g.command}: ${g.lacks.join('; ')}`)).toEqual([
      'aim-sdk init --token: flag --token of init',
      '@opena2a/aim-sdk init --token: flag --token of init',
    ]);
    // The TypeScript package: the bin npx runs for its name has commands of its own.
    expect(defined.npmName).toBe('@opena2a/aim-sdk');
    for (const line of defined.npx) expect(line.commands.size, 'commands of the bin npx runs').toBeGreaterThan(0);
  });

  it('finds commands in the text it reads', () => {
    for (const root of SOURCE_ROOTS) {
      expect(examined.some((e) => e.file.startsWith(`${root}/`)), `source files read under ${root}/`).toBe(true);
    }
    const commands = examined.reduce((sum, e) => sum + e.commands, 0);
    console.log(
      `aim-sdk commands examined: ${commands} in ${examined.length} source files ` +
        `(${SOURCE_ROOTS.map((root) => `${root}: ${commandsUnder(root)}`).join(', ')}); gaps listed: ${KNOWN_GAPS.length}`,
    );
    expect(commands, 'aim-sdk commands found in the text').toBeGreaterThan(0);
    expect(commandsUnder('sdk/python'), 'aim-sdk commands in the Python SDK').toBeGreaterThan(0);
    expect(commandsUnder('sdk/typescript'), 'aim-sdk commands in the TypeScript SDK').toBeGreaterThan(0);
    expect(commandsUnder('apps/web'), 'aim-sdk commands in the web app').toBeGreaterThan(0);
  });

  it('lists each known gap once, with a file that is read and one sentence of reason', () => {
    const keys = KNOWN_GAPS.map((g) => `${g.file}: ${g.command}`);
    expect(keys.filter((k, i) => keys.indexOf(k) !== i), 'listed twice').toEqual([]);
    for (const gap of KNOWN_GAPS) {
      expect(files, `${gap.file} is a source file this test reads`).toContain(gap.file);
      expect(gap.command.split(' ')[0], `${gap.command} starts with the program`).toMatch(/(^|\/)aim-sdk$/);
      expect(gap.reason.trim(), `reason of ${gap.command}`).toMatch(/^\S.*[.]$/);
    }
  });

  it('names only subcommands and flags the command line defines, but for the gaps listed in KNOWN_GAPS', () => {
    const { unlisted, stale } = compare(examined.flatMap((e) => e.gaps), KNOWN_GAPS);
    expect(unlisted, 'shown to a user, not defined by the command line and not listed in KNOWN_GAPS').toEqual([]);
    expect(stale, 'listed in KNOWN_GAPS and no longer occurring: remove the entry').toEqual([]);
  });
});
