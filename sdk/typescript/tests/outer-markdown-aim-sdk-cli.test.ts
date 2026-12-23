import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every `aim-sdk` subcommand, flag and install extra that the Markdown under
 * examples/, sdk/ and infrastructure/ names is one the Python SDK has.
 *
 * The Python SDK's README is its page on PyPI and the examples' READMEs are a
 * reader's first run; a command there that the program does not define ends in
 * a usage error.
 *
 * DOCUMENTS. Every Markdown file git tracks under the three folders, so
 * node_modules, build output and virtual environments are never read.
 *
 * COMMANDS. In fenced code blocks (lines ending in `\` joined to the next) and
 * inline code spans (which may wrap onto the next line), `aim-sdk` followed by
 * a word or a flag is a command line when it stands where a command does: at
 * the start, after a prompt, a `VAR=value`, a separator or a runner such as
 * `sudo`, or where a quoted message gives it (after a colon, a quote or "run").
 * `aim-sdk 2.0.3`, `aim-sdk <version>` and the npm package `@opena2a/aim-sdk`
 * are not commands of this program. The first word is the subcommand; flags,
 * long and short, before it belong to the program and those after it to the
 * subcommand. The flags of a subcommand that does not exist are not judged.
 *
 * EXTRAS. In the same code, each name in the brackets of `aim-sdk[...]`, of the
 * package's path in a clone (`./sdk/python[...]`), and of `.[...]` in a
 * document under sdk/python.
 *
 * THE SDK. Read as text from sdk/python, nothing is run: setup.py names the
 * module of `aim-sdk` and the extras, and the module's argparse calls give the
 * subcommands and flags. A call that cannot be read fails the test.
 * docs-cli-commands.test.ts reads them the same way for the README and docs;
 * its helpers are inside a test file, and importing that would run its tests
 * here again, so they are not shared.
 *
 * KNOWN_GAPS lists what the documents name and the SDK lacks. An unlisted gap
 * fails, and so does a listed one that is no longer a gap at its file and
 * line, so the list only shrinks.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples', 'sdk', 'infrastructure'];

type Kind = 'command' | 'flag' | 'extra';

interface Gap {
  /** The document, relative to the repository's root. */
  file: string;
  /** The line (1-based) `aim-sdk` or the extra stands on. */
  line: number;
  kind: Kind;
  /** `<subcommand>`, `<subcommand> --flag`, `--flag` of the program itself, or `<extra>`. */
  name: string;
}

/** Today's gaps. None: every name these documents give is one the SDK has. */
const KNOWN_GAPS: Gap[] = [];

// ---------------------------------------------------------------- the SDK

interface Sdk {
  /** Flags of the program itself. */
  flags: Set<string>;
  /** Each subcommand, with its flags. */
  commands: Map<string, Set<string>>;
  extras: Set<string>;
}

const normalExtra = (name: string) => name.toLowerCase().replace(/[-_.]+/g, '-');

/** The path of the module setup.py's console script `aim-sdk` runs. */
function cliModule(setupPy: string): string {
  const entry = /["']aim-sdk\s*=\s*([\w.]+):\w+["']/.exec(setupPy);
  if (!entry) throw new Error('sdk/python/setup.py has no console script aim-sdk');
  return `sdk/python/${entry[1].replace(/\./g, '/')}.py`;
}

/** The extras of setup.py's extras_require. */
function readExtras(setupPy: string): Set<string> {
  const block = /extras_require\s*=\s*\{([^}]*)\}/.exec(setupPy.replace(/#.*$/gm, ''));
  if (!block) throw new Error('sdk/python/setup.py has no extras_require that can be read');
  return new Set([...block[1].matchAll(/["']([\w.-]+)["']\s*:/g)].map((m) => normalExtra(m[1])));
}

/** The subcommands and flags an argparse program defines. */
function readCli(source: string): Omit<Sdk, 'extras'> {
  const help = ['-h', '--help']; // argparse gives every parser these
  const flags = new Set(help);
  const commands = new Map<string, Set<string>>();
  const flagsOf = new Map<string, Set<string>>(); // parser variable -> its flags
  for (const m of source.matchAll(/(\w+)\s*=\s*argparse\.ArgumentParser\(/g)) flagsOf.set(m[1], flags);
  if (flagsOf.size !== 1) throw new Error(`expected one argparse.ArgumentParser, found ${flagsOf.size}`);
  for (const m of source.matchAll(/(?:(\w+)\s*=\s*)?\w+\.add_parser\(\s*(?:["']([\w-]+)["'])?/g)) {
    if (!m[2]) throw new Error(`an add_parser call whose name cannot be read: ${m[0]}`);
    const own = new Set(help);
    commands.set(m[2], own);
    if (m[1]) flagsOf.set(m[1], own);
  }
  for (const m of source.matchAll(/(\w+)\.add_argument\(\s*((?:["'][^"']*["']\s*,?\s*)*)/g)) {
    const names = [...m[2].matchAll(/["']([^"']*)["']/g)].map((n) => n[1]);
    const own = flagsOf.get(m[1]);
    if (!own || names.length === 0) throw new Error(`an add_argument call that cannot be read: ${m[0]}`);
    for (const name of names) if (name.startsWith('-')) own.add(name);
  }
  return { flags, commands };
}

function readSdk(): Sdk {
  const setupPy = readRepo('sdk/python/setup.py');
  return { ...readCli(readRepo(cliModule(setupPy))), extras: readExtras(setupPy) };
}

// ---------------------------------------------------------------- the documents

/** A piece of code a document shows; each line break in `text` is one in the document. */
interface Code {
  line: number;
  text: string;
}

/** The fenced lines (continued ones joined) and the inline code spans of a document. */
function codeOf(markdown: string): Code[] {
  const out: Code[] = [];
  let fence: string | null = null;
  let continued: Code | null = null;
  let paragraph: Code | null = null;
  const endContinued = () => {
    if (continued) out.push(continued);
    continued = null;
  };
  const endParagraph = () => {
    if (paragraph) {
      const { line, text } = paragraph;
      for (const m of text.matchAll(/(?<!`)(`+)(?!`)([\s\S]*?[^`])\1(?!`)/g)) {
        out.push({ line: line + newlines(text.slice(0, m.index)), text: m[2] });
      }
    }
    paragraph = null;
  };
  markdown.split(/\r?\n/).forEach((raw, index) => {
    const line = index + 1;
    const mark = /^[\s>]*(?:(?:[-*+]|\d+[.)])\s+)?(`{3,}|~{3,})([^`]*)$/.exec(raw);
    if (fence !== null) {
      if (mark && mark[1].startsWith(fence) && mark[2].trim() === '') {
        endContinued();
        fence = null;
        return;
      }
      const goesOn = /\\\s*$/.test(raw);
      const body = goesOn ? raw.replace(/\\\s*$/, '') : raw;
      if (continued) continued.text += `\n${body}`;
      else continued = { line, text: body };
      if (!goesOn) endContinued();
      return;
    }
    if (mark) {
      endParagraph();
      fence = mark[1];
      return;
    }
    // A blank line, heading, list item, quote or table row ends the paragraph a span can wrap in.
    if (/^\s*(?:$|#|[-*+]\s|\d+[.)]\s|>|\|)/.test(raw)) endParagraph();
    if (paragraph) paragraph.text += `\n${raw}`;
    else paragraph = { line, text: raw };
  });
  endContinued();
  endParagraph();
  return out;
}

const newlines = (text: string) => text.split('\n').length - 1;

const VALUE = String.raw`(?:"[^"]*"|'[^']*'|[^\s"'])*`;
/** What may stand before `aim-sdk` for it to be a command. */
const COMMAND_PLACE = new RegExp(
  String.raw`(?:^|[;&|({"']|:\s|\brun\s)\s*(?:(?:[$>%!]|\w+=${VALUE}|sudo|env|exec|time|if|then|else|do|while|until|uvx|pipx run|uv run)\s+)*$`,
  'i',
);
/** The words after `aim-sdk`, up to a separator or a quote that closes around the command. */
const ARGUMENTS = /^(?:\s+(?:"[^"]*"|'[^']*'|\\.|>&|[^\s"'\\;|&()])+)*/;

interface Command {
  line: number;
  /** The subcommand, or null when the line gives only flags of the program itself. */
  command: string | null;
  /** Flags before the subcommand. */
  programFlags: string[];
  /** Flags after it. */
  commandFlags: string[];
}

function commandsOf(code: Code[]): Command[] {
  const out: Command[] = [];
  for (const { line, text: written } of code) {
    const text = written.replace(/(^|\s)#.*/g, '$1');
    for (const m of text.matchAll(/(?<![\w@/.-])aim-sdk(?=\s)/g)) {
      const before = text.slice(0, m.index);
      if (!COMMAND_PLACE.test(before)) continue;
      const words = (ARGUMENTS.exec(text.slice(m.index + m[0].length))?.[0] ?? '').split(/\s+/).filter(Boolean);
      const flagIn = (word: string) => /^--?[A-Za-z][\w-]*/.exec(word)?.[0];
      const at = words.findIndex((w) => !w.startsWith('-'));
      const first = at < 0 ? undefined : words[at].replace(/[.,:!?]+$/, '');
      const command = first !== undefined && /^[A-Za-z][\w-]*$/.test(first) ? first : null;
      const flags = (from: string[]) => from.map(flagIn).filter((f): f is string => f !== undefined);
      const programFlags = flags(at < 0 ? words : words.slice(0, at));
      if (command === null && programFlags.length === 0) continue; // a version or a placeholder
      out.push({
        line: line + newlines(before),
        command,
        programFlags,
        commandFlags: command === null ? [] : flags(words.slice(at + 1)),
      });
    }
  }
  return out;
}

function extrasOf(file: string, code: Code[]): { line: number; name: string }[] {
  const out: { line: number; name: string }[] = [];
  for (const { line, text } of code) {
    for (const m of text.matchAll(/(?<![\w@/.-])(aim[-_.]sdk|[\w.~/-]*sdk\/python\/?|\.\/?)\s?\[([^\]]*)\]/gi)) {
      const ownFolder = /^\.\/?$/.test(m[1]);
      if (ownFolder && !(file.startsWith('sdk/python/') && /\binstall\b/.test(text))) continue;
      for (const name of m[2].split(',').map((n) => n.trim())) {
        if (/^\w[\w.-]*$/.test(name)) out.push({ line: line + newlines(text.slice(0, m.index)), name });
      }
    }
  }
  return out;
}

// ---------------------------------------------------------------- the check

interface Examined {
  commands: number;
  extras: number;
  gaps: Gap[];
}

function examine(file: string, markdown: string, sdk: Sdk): Examined {
  const code = codeOf(markdown);
  const commands = commandsOf(code);
  const extras = extrasOf(file, code);
  const gaps: Gap[] = [];
  for (const { line, command, programFlags, commandFlags } of commands) {
    for (const flag of programFlags) if (!sdk.flags.has(flag)) gaps.push({ file, line, kind: 'flag', name: flag });
    if (command === null) continue;
    const own = sdk.commands.get(command);
    if (!own) gaps.push({ file, line, kind: 'command', name: command });
    else for (const flag of commandFlags) if (!own.has(flag)) gaps.push({ file, line, kind: 'flag', name: `${command} ${flag}` });
  }
  for (const { line, name } of extras) {
    if (!sdk.extras.has(normalExtra(name))) gaps.push({ file, line, kind: 'extra', name });
  }
  return { commands: commands.length, extras: extras.length, gaps };
}

/** The gaps not listed, and the listed ones that are no longer gaps. */
function compare(found: Gap[], listed: Gap[]): { unlisted: string[]; mended: string[] } {
  const show = (g: Gap) => `${g.file}:${g.line} ${g.kind} ${g.name}`;
  const foundKeys = new Set(found.map(show));
  const listedKeys = new Set(listed.map(show));
  return {
    unlisted: [...foundKeys].filter((k) => !listedKeys.has(k)),
    mended: [...listedKeys].filter((k) => !foundKeys.has(k)),
  };
}

function readRepo(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--', ...FOLDERS], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 })
    .split('\0')
    .filter((path) => /\.(?:md|markdown)$/i.test(path));
}

// ---------------------------------------------------------------- tests

describe('aim-sdk commands, flags and extras: reading and checking', () => {
  const sdk: Sdk = {
    ...readCli(
      [
        "parser = argparse.ArgumentParser(prog='aim-sdk')",
        "parser.add_argument('--version', '-V', action='version')",
        "sub = parser.add_subparsers(dest='command')",
        "login_parser = sub.add_parser(\n    'login',\n    help='Log in')",
        "login_parser.add_argument(\n    '--url',\n    default='x')",
        "login_parser.add_argument('--force', '-f', action='store_true')",
        "sub.add_parser('logout')",
      ].join('\n'),
    ),
    extras: readExtras('extras_require={\n    "rich": [\n        "rich>=13",  # {output}\n    ],\n    "dev": ["pytest"],\n},'),
  };
  const gapsIn = (markdown: string, file = 'doc.md') =>
    examine(file, markdown, sdk).gaps.map((g) => `${g.line} ${g.kind} ${g.name}`);

  it('reads subcommands, flags and extras from the source', () => {
    expect([...sdk.flags]).toEqual(['-h', '--help', '--version', '-V']);
    expect([...sdk.commands.keys()]).toEqual(['login', 'logout']);
    expect([...(sdk.commands.get('login') ?? [])]).toEqual(['-h', '--help', '--url', '--force', '-f']);
    expect([...sdk.extras]).toEqual(['rich', 'dev']);
  });

  it('refuses argparse calls it cannot read', () => {
    const parser = "p = argparse.ArgumentParser()\n";
    expect(() => readCli(`${parser}s.add_parser(NAME)`)).toThrow('add_parser');
    expect(() => readCli(`${parser}p.add_argument(FLAG)`)).toThrow('add_argument');
    expect(() => readCli(`${parser}group.add_argument('--x')`)).toThrow('add_argument');
  });

  it('finds the command lines of blocks and spans, and leaves out the rest', () => {
    const sample = [
      '```bash', // 1
      'pip install aim-sdk', // 2
      '$ aim-sdk login \\', // 3
      '    --force  # not --this', // 4
      'TOKEN="a b" aim-sdk logout && aim-sdk --version', // 5
      'aim-sdk 2.0.3', // 6
      'Not signed in. Run: aim-sdk login', // 7
      '```', // 8
      'Run `aim-sdk', // 9
      'login --url <URL>` or `npx @opena2a/aim-sdk init`, not `aim-sdk <version>` or `aim-sdk`.', // 10
      'Prose: aim-sdk frobnicate.', // 11
    ].join('\n');
    expect(
      commandsOf(codeOf(sample)).map((c) => [c.line, ...c.programFlags, c.command, ...c.commandFlags].join(' ')),
    ).toEqual(['3 login --force', '5 logout', '5 --version ', '7 login', '9 login --url']);
  });

  it('reports a made-up subcommand, flag and extra, and accepts what the SDK has', () => {
    expect(gapsIn('```sh\naim-sdk frobnicate --x\naim-sdk login --url=x -f --bogus -z\naim-sdk --nope\n```\n')).toEqual([
      '2 command frobnicate',
      '3 flag login --bogus',
      '3 flag login -z',
      '4 flag --nope',
    ]);
    expect(gapsIn('`aim-sdk logout --force`')).toEqual(['1 flag logout --force']);
    expect(gapsIn('`pip install "aim-sdk[rich,nope]"` and `pip install "./sdk/python[no]"`')).toEqual(['1 extra nope', '1 extra no']);
    expect(gapsIn('`pip install -e ".[dev,nope]"`', 'sdk/python/README.md')).toEqual(['1 extra nope']);
    expect(gapsIn('`pip install -e ".[nope]"`', 'examples/README.md')).toEqual([]);
    expect(gapsIn('`aim-sdk login --help`, `aim-sdk -V`, `aim-sdk[rich]`')).toEqual([]);
  });

  it('fails on a gap that is not listed and on a listed one that is no longer a gap', () => {
    const found = examine('doc.md', '`aim-sdk frobnicate`', sdk).gaps;
    expect(compare(found, found)).toEqual({ unlisted: [], mended: [] });
    expect(compare(found, [])).toEqual({ unlisted: ['doc.md:1 command frobnicate'], mended: [] });
    expect(compare([], found)).toEqual({ unlisted: [], mended: ['doc.md:1 command frobnicate'] });
  });
});

describe('aim-sdk in the Markdown under examples/, sdk/ and infrastructure/', () => {
  it('names only commands, flags and extras the Python SDK has, but for the gaps listed in KNOWN_GAPS', () => {
    const sdk = readSdk();
    const files = documents();
    const examined = files.map((file) => examine(file, readRepo(file), sdk));
    const commands = examined.reduce((sum, e) => sum + e.commands, 0);
    const extras = examined.reduce((sum, e) => sum + e.extras, 0);
    console.log(
      `aim-sdk commands examined: ${commands}, install extras examined: ${extras}, in ${files.length} Markdown files; gaps listed: ${KNOWN_GAPS.length}`,
    );
    for (const folder of FOLDERS) expect(files.some((f) => f.startsWith(`${folder}/`)), `Markdown under ${folder}/`).toBe(true);
    expect(commands, 'aim-sdk commands examined').toBeGreaterThan(0);
    const { unlisted, mended } = compare(examined.flatMap((e) => e.gaps), KNOWN_GAPS);
    expect(unlisted, 'named by a document, not in sdk/python and not listed in KNOWN_GAPS').toEqual([]);
    expect(mended, 'listed in KNOWN_GAPS and no longer a gap: remove the entry').toEqual([]);
  });
});
