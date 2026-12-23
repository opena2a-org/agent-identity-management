import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every flag an `aim-sdk` command line in the Markdown uses is used the way the
 * Python SDK defines it: a flag that takes a value is given one, a switch is
 * not, and a value is one of the flag's choices where it has choices.
 *
 * That the commands and flags exist is held by docs-cli-commands.test.ts and
 * outer-markdown-aim-sdk-cli.test.ts. A flag can exist and still be shown the
 * wrong way, and the reader who copies the line gets an argument error.
 *
 * DOCUMENTS. Every Markdown file git tracks in the root and under docs/,
 * examples/, sdk/, infrastructure/, apps/ and tests/, so node_modules and build
 * output are never read.
 *
 * COMMANDS. In fenced code blocks (lines ending in `\` joined to the next) and
 * inline code spans (which may wrap onto the next line), `aim-sdk` followed by
 * a word or a flag is a command line when it stands where a command does: at
 * the start, after a prompt, a `VAR=value`, a separator or a runner such as
 * `sudo`, or where a message gives it (after a colon, a quote or "run"). The
 * npm package's program, `npx @opena2a/aim-sdk`, is another program and is left
 * out. A command line ends at a separator, a comment or the quote around it;
 * redirections are not words of it.
 *
 * VALUES. `--flag=value`, or the words after the flag up to the next flag, as
 * many as the flag takes. A word after a switch is a value given to it when the
 * subcommand takes no positional arguments. A placeholder (`<url>`, `$URL`,
 * `YOUR_URL`, `...`) is a value, and is not held against choices; `...` after a
 * switch stands for the rest of the line and is not a value.
 *
 * THE SDK. Read as text, nothing is run: setup.py names the module of
 * `aim-sdk`, and the module's argparse calls define the flags. `action` and
 * `nargs` say how many values a flag takes; for an action class of the module,
 * the `nargs` its __init__ passes on does. A call whose parser or flag name
 * cannot be read fails the test. A flag whose number of values or choices
 * cannot be read makes each use of it a cannot-tell.
 *
 * KNOWN_WRONG lists today's wrong uses and CANNOT_TELL the uses this test
 * cannot decide. A use that is in neither fails, and so does an entry that no
 * longer applies, so the lists only shrink. An entry is matched by its file,
 * command and flag, one entry to one use; `line` says where the use stood when
 * it was listed. It is not matched, because a changelog grows at its top and
 * each new entry there would move every line below it.
 *
 * The helpers that find command lines are copied from
 * outer-markdown-aim-sdk-cli.test.ts: importing a test file runs its tests.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['docs', 'examples', 'sdk', 'infrastructure', 'apps', 'tests'];

type Wrong = 'value given to a switch' | 'value missing' | 'not one of the choices';

interface Use {
  /** The document, relative to the repository's root. */
  file: string;
  /** The line (1-based) `aim-sdk` stands on. */
  line: number;
  /** The command line as written, whitespace collapsed. */
  command: string;
  flag: string;
}

interface Found extends Use {
  /** What is wrong; absent when the use cannot be decided. */
  wrong?: Wrong;
  /** Why it is wrong, or cannot be decided, in one line. */
  reason: string;
}

const PY_CHANGELOG = 'sdk/python/CHANGELOG.md';
const DESIGN = 'docs/design/verification-without-the-dashboard.md';

/** Today's wrong uses. */
const NAMED = 'a sentence names the flag by its bare spelling, which argparse would refuse if it were run';
const KNOWN_WRONG: Found[] = [
  { file: PY_CHANGELOG, line: 274, command: 'aim-sdk login --url', flag: '--url', wrong: 'value missing', reason: NAMED },
  { file: PY_CHANGELOG, line: 274, command: 'aim-sdk init --url', flag: '--url', wrong: 'value missing', reason: NAMED },
  { file: PY_CHANGELOG, line: 274, command: 'aim-sdk demo --url', flag: '--url', wrong: 'value missing', reason: NAMED },
  { file: PY_CHANGELOG, line: 279, command: 'aim-sdk login --force --url', flag: '--url', wrong: 'value missing', reason: 'the sentence gives the address in words after the code span ("given such an address")' },
  { file: PY_CHANGELOG, line: 742, command: 'aim-sdk login --url', flag: '--url', wrong: 'value missing', reason: 'the command an error prints, shown without the address the error prints after it' },
  { file: PY_CHANGELOG, line: 903, command: 'aim-sdk init --url', flag: '--url', wrong: 'value missing', reason: 'the command an error prints; the sentence gives its address in words after the code span' },
  { file: PY_CHANGELOG, line: 1398, command: 'aim-sdk login --url', flag: '--url', wrong: 'value missing', reason: NAMED },
];

/** Today's uses this test cannot decide. */
const PROPOSED = 'the page proposes the flag; it is not built, so no definition says whether it takes a value';
const CANNOT_TELL: Found[] = [
  { file: DESIGN, line: 112, command: 'aim-sdk login --verify-agents 30m --up-to medium', flag: '--verify-agents', reason: PROPOSED },
  { file: DESIGN, line: 112, command: 'aim-sdk login --verify-agents 30m --up-to medium', flag: '--up-to', reason: PROPOSED },
  { file: DESIGN, line: 198, command: 'aim-sdk verify --list-pending', flag: '--list-pending', reason: PROPOSED },
  { file: DESIGN, line: 266, command: 'aim-sdk verify --list-pending', flag: '--list-pending', reason: PROPOSED },
];

// ---------------------------------------------------------------- the SDK

interface Flag {
  /** How many values the flag takes, or null when the source does not say it readably. */
  takes: { min: number; max: number } | null;
  /** The values it accepts; null for any, 'unread' when it has choices that cannot be read. */
  choices: string[] | null | 'unread';
}

interface Parser {
  /** Each spelling of each flag. */
  flags: Map<string, Flag>;
  /** Whether it takes arguments that are not flags. */
  positionals: boolean;
}

interface Cli {
  program: Parser;
  commands: Map<string, Parser>;
}

/** Python source with its comments blanked (`plain`), and with its strings' contents blanked too (`code`). Offsets are kept. */
function blank(source: string): { plain: string; code: string } {
  const space = (text: string) => text.replace(/[^\n]/g, ' ');
  let plain = '';
  let code = '';
  for (const [token] of source.matchAll(/#[^\n]*|("""|''')(?:\\[\s\S]|(?!\1)[\s\S])*\1|"(?:\\[\s\S]|[^"\\\n])*"|'(?:\\[\s\S]|[^'\\\n])*'|[\s\S]/g)) {
    const comment = token.startsWith('#');
    plain += comment ? space(token) : token;
    code += comment ? space(token) : token.length > 1 ? token[0] + space(token.slice(1, -1)) + token[0] : token;
  }
  return { plain, code };
}

interface Arguments {
  positional: string[];
  keywords: Map<string, string>;
  /** Whether a `*args` or `**kwargs` hides some of them. */
  unpacked: boolean;
}

/** The arguments of the call whose `(` is at `open`. */
function argumentsAt({ plain, code }: { plain: string; code: string }, open: number): Arguments {
  const parts: string[] = [];
  let depth = 0;
  let start = open + 1;
  for (let i = open; i < code.length; i += 1) {
    if ('([{'.includes(code[i])) depth += 1;
    if (')]}'.includes(code[i])) depth -= 1;
    if (depth === 0 || (depth === 1 && code[i] === ',')) {
      parts.push(plain.slice(start, i).trim());
      start = i + 1;
    }
    if (depth === 0) break;
  }
  if (depth !== 0) throw new Error(`a call that does not end: ${plain.slice(open - 30, open + 30)}`);
  const out: Arguments = { positional: [], keywords: new Map(), unpacked: false };
  for (const part of parts.filter(Boolean)) {
    const keyword = /^(\w+)\s*=(?!=)\s*([\s\S]*)$/.exec(part);
    if (part.startsWith('*')) out.unpacked = true;
    else if (keyword) out.keywords.set(keyword[1], keyword[2]);
    else out.positional.push(part);
  }
  return out;
}

/** The text of a plain string literal. */
const literal = (expression: string) => /^(["'])([^"'\\]*)\1$/.exec(expression)?.[2];

const exactly = (count: number) => ({ min: count, max: count });

/** The number of values `nargs` asks for; an absent one is argparse's default, one value. */
function fromNargs(nargs: string | undefined): Flag['takes'] {
  if (nargs === undefined || nargs === 'None') return exactly(1);
  if (/^\d+$/.test(nargs)) return exactly(Number(nargs));
  const named: Record<string, Flag['takes']> = { '?': { min: 0, max: 1 }, '*': { min: 0, max: Infinity }, '+': { min: 1, max: Infinity } };
  return named[literal(nargs) ?? ''] ?? null;
}

/** The number of values a flag with the module's own action class `name` takes. */
function fromActionClass(source: { plain: string; code: string }, name: string, nargs: string | undefined): Flag['takes'] {
  const found = new RegExp(String.raw`^class ${name}\((?:argparse\.)?Action\):.*\n((?:[ \t].*\n|[ \t]*\n)*)`, 'm').exec(source.code);
  if (!found) return null;
  if (!/\bdef __init__\(/.test(found[1])) return fromNargs(nargs);
  const passedOn = /\bsuper\(\)\.__init__\(/.exec(found[1]);
  if (!passedOn) return null;
  const bodyAt = found.index + found[0].length - found[1].length;
  const { keywords, unpacked } = argumentsAt(source, bodyAt + passedOn.index + passedOn[0].length - 1);
  return unpacked || (nargs !== undefined && !keywords.has('nargs')) ? null : fromNargs(keywords.get('nargs'));
}

const VALUE_ACTIONS = ['store', 'append', 'extend'];
const SWITCH_ACTIONS = ['store_true', 'store_false', 'store_const', 'append_const', 'count', 'help', 'version'];

function readTakes(source: { plain: string; code: string }, { keywords, unpacked }: Arguments): Flag['takes'] {
  if (unpacked) return null;
  const action = keywords.get('action');
  const nargs = keywords.get('nargs');
  if (action === undefined) return fromNargs(nargs);
  if (/^(?:argparse\.)?BooleanOptionalAction$/.test(action)) return exactly(0);
  const name = literal(action);
  if (name === undefined) return /^\w+$/.test(action) ? fromActionClass(source, action, nargs) : null;
  if (SWITCH_ACTIONS.includes(name)) return exactly(0);
  return VALUE_ACTIONS.includes(name) ? fromNargs(nargs) : null;
}

function readChoices(source: { plain: string; code: string }, { keywords, unpacked }: Arguments): Flag['choices'] {
  const given = keywords.get('choices');
  if (given === undefined) return unpacked ? 'unread' : null;
  let list = given;
  if (/^\w+$/.test(given)) {
    // A constant of the module, when it is assigned once.
    const assigned = [...source.plain.matchAll(new RegExp(String.raw`^${given}\s*=\s*([[({][^\])}]*[\])}])\s*$`, 'gm'))];
    if (assigned.length !== 1) return 'unread';
    list = assigned[0][1];
  }
  const inside = /^[[({]([^\])}]*)[\])}]$/.exec(list);
  if (!inside) return 'unread';
  const items = inside[1].split(',').map((item) => item.trim()).filter(Boolean);
  const values = items.map((item) => literal(item) ?? (/^-?\d+(?:\.\d+)?$/.test(item) ? item : undefined));
  return values.length > 0 && values.every((v): v is string => v !== undefined) ? values : 'unread';
}

/** The flags an argparse program defines. */
function readCli(python: string): Cli {
  const source = blank(python);
  const newParser = (): Parser => {
    const help: Flag = { takes: exactly(0), choices: null }; // argparse gives every parser these
    return { flags: new Map([['-h', help], ['--help', help]]), positionals: false };
  };
  const program = newParser();
  const commands = new Map<string, Parser>();
  const parserOf = new Map<string, Parser>(); // variable -> the parser it holds
  const calls = (pattern: RegExp) =>
    [...source.code.matchAll(pattern)].map((m) => ({ variable: m[1], on: m[2], args: argumentsAt(source, m.index + m[0].length - 1), text: m[0] }));

  const programs = calls(/(?:(\w+)\s*=\s*)?\b(argparse)\.ArgumentParser\(/g);
  if (programs.length !== 1 || !programs[0].variable) throw new Error(`expected one argparse.ArgumentParser in a variable, found ${programs.length}`);
  parserOf.set(programs[0].variable, program);
  for (const { variable, args, text } of calls(/(?:(\w+)\s*=\s*)?\b(\w+)\.add_parser\(/g)) {
    const name = args.positional.length === 1 ? literal(args.positional[0]) : undefined;
    if (name === undefined || args.unpacked || args.keywords.has('parents') || args.keywords.has('aliases')) {
      throw new Error(`an add_parser call that cannot be read: ${text}${args.positional.join(', ')})`);
    }
    const parser = newParser();
    commands.set(name, parser);
    if (variable) parserOf.set(variable, parser);
  }
  for (const { variable, on } of calls(/(\w+)\s*=\s*(\w+)\.add_(?:argument|mutually_exclusive)_group\(/g)) {
    const parser = parserOf.get(on);
    if (parser) parserOf.set(variable, parser);
  }
  for (const { on, args, text } of calls(/()(\w*)\.add_argument\(/g)) {
    const parser = parserOf.get(on);
    const names = args.positional.map(literal);
    if (!parser || names.length === 0 || !names.every((n): n is string => n !== undefined)) {
      throw new Error(`an add_argument call that cannot be read: ${text}${args.positional.join(', ')})`);
    }
    if (!names[0].startsWith('-')) {
      parser.positionals = true;
      continue;
    }
    const flag: Flag = { takes: readTakes(source, args), choices: readChoices(source, args) };
    for (const name of names) {
      parser.flags.set(name, flag);
      if (/BooleanOptionalAction$/.test(args.keywords.get('action') ?? '')) parser.flags.set(name.replace(/^--/, '--no-'), flag);
    }
  }
  return { program, commands };
}

/** The path of the module setup.py's console script `aim-sdk` runs. */
function cliModule(setupPy: string): string {
  const entry = /["']aim-sdk\s*=\s*([\w.]+):\w+["']/.exec(setupPy);
  if (!entry) throw new Error('sdk/python/setup.py has no console script aim-sdk');
  return `sdk/python/${entry[1].replace(/\./g, '/')}.py`;
}

// ---------------------------------------------------------------- the documents

/** A piece of code a document shows; each line break in `text` is one in the document. */
interface Code {
  line: number;
  text: string;
}

const newlines = (text: string) => text.split('\n').length - 1;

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

const VALUE = String.raw`(?:"[^"]*"|'[^']*'|[^\s"'])*`;
/** What may stand before `aim-sdk` for it to be a command. */
const COMMAND_PLACE = new RegExp(
  String.raw`(?:^|[;&|({"']|:\s|\brun\s)\s*(?:(?:[$>%!]|\w+=${VALUE}|sudo|env|exec|time|if|then|else|do|while|until|uvx|pipx run|uv run)\s+)*$`,
  'i',
);

/** The quote that is still open at the end of `text`, if any. */
function openQuote(text: string): string | null {
  let open: string | null = null;
  for (const c of text) {
    if (open === c) open = null;
    else if (open === null && (c === '"' || c === "'")) open = c;
  }
  return open;
}

/** One piece of a word: a quoted string, a substitution, a `<placeholder>`, an escape, or a plain character. */
const PIECE = /"(?:\\[\s\S]|[^"\\])*"|'[^']*'|\$\([^()]*\)|\$\{[^{}]*\}|`[^`]*`|<[A-Za-z](?:[^<>]*[^<>\s])?>|\\[\s\S]|[^\s"'`;|&()<>\\]/y;
/** A redirection with its target. */
const REDIRECTION = /(?:\d*|&)(?:>>?|<{1,3})(?:&[\d-]+|\s*[^\s"'`;|&()<>]+)/y;

/** The words of the shell command `text` starts with, quotes removed, and how much of `text` they take. */
function shellWords(text: string, closing: string | null): { words: string[]; length: number } {
  const words: string[] = [];
  let word: string | null = null;
  let i = 0;
  const match = (pattern: RegExp) => {
    pattern.lastIndex = i;
    return pattern.exec(text)?.[0];
  };
  while (i < text.length && text[i] !== closing) {
    const piece = match(PIECE);
    if (word === null) {
      if (text[i] === '#') break;
      const redirection = match(REDIRECTION);
      if (redirection && !(piece && piece.length > 1)) {
        i += redirection.length;
        continue;
      }
    }
    if (/\s/.test(text[i])) {
      if (word !== null) words.push(word);
      word = null;
      i += 1;
    } else if (piece) {
      word = (word ?? '') + (/^["']/.test(piece) ? piece.slice(1, -1) : piece.startsWith('\\') ? piece.slice(1) : piece);
      i += piece.length;
    } else {
      const redirection = match(REDIRECTION);
      if (!redirection) break;
      i += redirection.length;
    }
  }
  if (word !== null) words.push(word);
  return { words, length: i };
}

interface Command {
  line: number;
  written: string;
  words: string[];
}

function commandsOf(markdown: string): Command[] {
  const out: Command[] = [];
  for (const { line, text } of codeOf(markdown)) {
    for (const m of text.matchAll(/(?<![\w@/.-])(?:(?:[\w.~-]*\/)*bin\/)?aim-sdk(?=\s)/g)) {
      const before = text.slice(0, m.index);
      if (/(?:^|\s)#/.test(before) || !COMMAND_PLACE.test(before)) continue;
      const rest = text.slice(m.index + m[0].length);
      const { words, length } = shellWords(rest, openQuote(before));
      // `aim-sdk 2.0.3` and `aim-sdk <version>` are a version or a package, not a command.
      if (words.length === 0 || !/^\[?-{0,2}[A-Za-z]/.test(words[0])) continue;
      out.push({ line: line + newlines(before), written: `aim-sdk ${rest.slice(0, length).trim().replace(/\s+/g, ' ')}`, words });
    }
  }
  return out;
}

// ---------------------------------------------------------------- the check

const isFlag = (word: string) => /^-{1,2}[A-Za-z]/.test(word);
const isEllipsis = (word: string) => /^(?:\.{3}|…)$/.test(word);
const isPlaceholder = (word: string) => /[<>{}$`…]|\.{3}/.test(word) || /^[A-Z][A-Z0-9_]*$/.test(word) || /^your[-_]/i.test(word);

interface Judged {
  /** Flags used, decided or not. */
  uses: number;
  wrong: Found[];
  cannotTell: Found[];
}

/** Judges each flag of one command line. */
function judge(file: string, { line, written, words: given }: Command, cli: Cli): Judged {
  const out: Judged = { uses: 0, wrong: [], cannotTell: [] };
  // `[--flag VALUE]`, as a usage line marks what may be left out.
  const words = given.map((w, i) => {
    const inside = given.slice(0, i + 1).some((o) => /^\[-/.test(o));
    return inside ? w.replace(/^\[(?=-)/, '').replace(/\]$/, '') : w;
  });
  let parser: Parser | undefined = cli.program;
  let command: string | null = null;
  for (let i = 0; i < words.length; ) {
    const word = words[i];
    i += 1;
    if (!isFlag(word)) {
      if (command === null && !isEllipsis(word)) {
        command = word;
        parser = cli.commands.get(word);
      }
      continue;
    }
    const equals = word.indexOf('=');
    // A flag that ends a clause of a message (`--force, then`) ends the command.
    const clauseEnd = equals < 0 && /[.,:!?]+$/.test(word);
    let flag = equals < 0 ? word.replace(/[.,:!?]+$/, '') : word.slice(0, equals);
    let attached = equals < 0 ? undefined : word.slice(equals + 1);
    if (!parser?.flags.has(flag) && parser?.flags.has(word.slice(0, 2)) && !word.startsWith('--')) {
      // `-fvalue`, or `-fg` for `-f -g`.
      flag = word.slice(0, 2);
      attached = word.slice(2);
      if (parser.flags.get(flag)?.takes?.max === 0 && parser.flags.has(`-${attached[0]}`)) {
        words.splice(i, 0, `-${attached}`);
        attached = undefined;
      }
    }
    out.uses += 1;
    const use: Use = { file, line, command: written, flag };
    const wrong = (what: Wrong, reason: string) => out.wrong.push({ ...use, wrong: what, reason });
    const cannotTell = (reason: string) => out.cannotTell.push({ ...use, reason });
    const defined = parser?.flags.get(flag);
    if (!defined) {
      cannotTell(parser ? 'the command line defines no such flag' : `the command line defines no command ${command}`);
    } else if (defined.takes === null) {
      cannotTell('how many values the flag takes cannot be read from its definition');
    } else {
      const { min, max } = defined.takes;
      let end = i;
      while (!clauseEnd && end < words.length && !isFlag(words[end])) end += 1;
      const following = words.slice(i, end);
      if (max === 0) {
        const next = following[0];
        const belongsElsewhere =
          next === undefined || isEllipsis(next) || parser?.positionals || (command === null && cli.commands.has(next));
        if (attached !== undefined || !belongsElsewhere) wrong('value given to a switch', `${attached ?? next} stands after a flag that takes no value`);
      } else {
        const values = attached !== undefined ? [attached] : following.slice(0, max);
        if (attached === undefined) i += values.length;
        const checked = values.filter((v) => !isPlaceholder(v));
        const outside = checked.filter((v) => Array.isArray(defined.choices) && !defined.choices.includes(v));
        if (values.length < min) wrong('value missing', `the flag takes ${min} and is given ${values.length}`);
        else if (defined.choices === 'unread') {
          if (checked.length > 0) cannotTell('the choices of the flag cannot be read from its definition');
        } else if (outside.length > 0) wrong('not one of the choices', `${outside.join(', ')} is not one of ${defined.choices?.join(', ')}`);
      }
    }
    if (clauseEnd) break;
  }
  return out;
}

function examine(file: string, markdown: string, cli: Cli): Judged {
  const judged = commandsOf(markdown).map((command) => judge(file, command, cli));
  return {
    uses: judged.reduce((sum, j) => sum + j.uses, 0),
    wrong: judged.flatMap((j) => j.wrong),
    cannotTell: judged.flatMap((j) => j.cannotTell),
  };
}

/** The uses no entry covers, and the entries no use is left for; one entry covers one use. */
function compare(found: Found[], listed: Found[]): { unlisted: string[]; mended: string[] } {
  const key = (use: Found) => JSON.stringify([use.file, use.command, use.flag, use.wrong ?? null]);
  const show = (use: Found) => `${use.file}:${use.line} \`${use.command}\` ${use.flag}: ${use.wrong ? `${use.wrong}, ` : ''}${use.reason}`;
  const left = [...listed];
  const unlisted: string[] = [];
  for (const use of found) {
    const at = left.findIndex((entry) => key(entry) === key(use));
    if (at < 0) unlisted.push(show(use));
    else left.splice(at, 1);
  }
  return { unlisted, mended: left.map(show) };
}

function readRepo(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z'], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 })
    .split('\0')
    .filter((path) => /\.(?:md|markdown)$/i.test(path))
    .filter((path) => !path.includes('/') || FOLDERS.includes(path.split('/')[0]))
    .filter((path) => !path.split('/').includes('node_modules') && existsSync(join(REPO_ROOT, path)));
}

// ---------------------------------------------------------------- tests

const SAMPLE_CLI = [
  'LEVELS = ["low", "high"]',
  'class _Line(argparse.Action):',
  '    """Prints (a line."""',
  '    def __init__(self, option_strings, dest=None):',
  '        super().__init__(option_strings=option_strings, dest=dest, nargs=0)',
  '',
  'def main():',
  "    parser = argparse.ArgumentParser(prog='aim-sdk')",
  "    parser.add_argument('--version', '-V', action=_Line)",
  "    sub = parser.add_subparsers(dest='command')",
  "    login = sub.add_parser('login', help='Log in (first)')",
  '    login.add_argument(',
  "        '--url',  # the server, not a switch: action='store_true'",
  "        default='x',",
  "        help=f'nargs=0, {X}')",
  "    login.add_argument('--force', '-f', action='store_true')",
  "    login.add_argument('--quiet', '-q', action='store_true')",
  "    login.add_argument('--level', '-l', choices=LEVELS)",
  "    login.add_argument('--port', type=int, choices=[1, 2])",
  "    login.add_argument('--wait', nargs='?')",
  "    login.add_argument('--tags', nargs='+')",
  "    group = login.add_mutually_exclusive_group()",
  "    group.add_argument('--color', action=argparse.BooleanOptionalAction)",
  "    login.add_argument('--odd', action=pick())",
  "    login.add_argument('--kind', choices=kinds())",
  "    show = sub.add_parser('show')",
  "    show.add_argument('agent')",
  "    show.add_argument('--json', action='store_true')",
].join('\n');

describe('aim-sdk flag values: reading and checking', () => {
  const cli = readCli(SAMPLE_CLI);
  const login = cli.commands.get('login');
  const wrongIn = (command: string) => examine('doc.md', `\`\`\`sh\n${command}\n\`\`\``, cli).wrong.map((w) => `${w.flag} ${w.wrong}`);
  const cannotTellIn = (command: string) => examine('doc.md', `\`${command}\``, cli).cannotTell.map((u) => `${u.flag} ${u.reason}`);

  it('reads how many values each flag takes, and its choices', () => {
    const takes = (flag: string) => login?.flags.get(flag)?.takes;
    expect(cli.program.flags.get('-V')?.takes).toEqual(exactly(0));
    expect(['--url', '--level', '--port'].map(takes)).toEqual([exactly(1), exactly(1), exactly(1)]);
    expect(['--force', '-f', '--color', '--no-color', '--help'].map(takes)).toEqual(Array(5).fill(exactly(0)));
    expect(takes('--wait')).toEqual({ min: 0, max: 1 });
    expect(takes('--tags')).toEqual({ min: 1, max: Infinity });
    expect(takes('--odd')).toBeNull();
    expect(login?.flags.get('--level')?.choices).toEqual(['low', 'high']);
    expect(login?.flags.get('--port')?.choices).toEqual(['1', '2']);
    expect(login?.flags.get('--url')?.choices).toBeNull();
    expect(login?.flags.get('--kind')?.choices).toBe('unread');
    expect([login?.positionals, cli.commands.get('show')?.positionals]).toEqual([false, true]);
  });

  it('refuses argparse calls whose parser or name it cannot read', () => {
    const parser = 'p = argparse.ArgumentParser()\n';
    expect(() => readCli('')).toThrow('ArgumentParser');
    expect(() => readCli(`${parser}s.add_parser(NAME)`)).toThrow('add_parser');
    expect(() => readCli(`${parser}s.add_parser('x', parents=[p])`)).toThrow('add_parser');
    expect(() => readCli(`${parser}p.add_argument(FLAG)`)).toThrow('add_argument');
    expect(() => readCli(`${parser}other.add_argument('--x')`)).toThrow('add_argument');
  });

  it('reports the one planted wrong use of a sample, a value given to a switch', () => {
    const sample = [
      '# Sign in', // 1
      '```bash', // 2
      '$ aim-sdk login --url http://aim.example --force', // 3
      'aim-sdk login \\', // 4
      '  --force yes \\', // 5
      '  --url "$URL"  # --level none', // 6
      '```', // 7
      'Then `aim-sdk --version`, or `npx @opena2a/aim-sdk login --force yes`.', // 8
    ].join('\n');
    expect(examine('doc.md', sample, cli)).toEqual({
      uses: 5,
      wrong: [
        {
          file: 'doc.md',
          line: 4,
          command: 'aim-sdk login --force yes --url "$URL"',
          flag: '--force',
          wrong: 'value given to a switch',
          reason: 'yes stands after a flag that takes no value',
        },
      ],
      cannotTell: [],
    });
  });

  it('reports values given to switches, values missing and values outside the choices', () => {
    expect(wrongIn('aim-sdk login --force=yes')).toEqual(['--force value given to a switch']);
    expect(wrongIn('aim-sdk login -fyes')).toEqual(['-f value given to a switch']);
    expect(wrongIn('aim-sdk --version 2')).toEqual(['--version value given to a switch']);
    expect(wrongIn('aim-sdk login --url')).toEqual(['--url value missing']);
    expect(wrongIn('aim-sdk login --url --force')).toEqual(['--url value missing']);
    expect(wrongIn('aim-sdk login --url > out.txt')).toEqual(['--url value missing']);
    expect(wrongIn('aim-sdk login --url # http://aim.example')).toEqual(['--url value missing']);
    expect(wrongIn('echo "Run: aim-sdk login --url" first')).toEqual(['--url value missing']);
    expect(wrongIn('aim-sdk login --tags')).toEqual(['--tags value missing']);
    expect(wrongIn('aim-sdk login --level medium && aim-sdk login --port=3')).toEqual([
      '--level not one of the choices',
      '--port not one of the choices',
    ]);
  });

  it('accepts right uses, and placeholders as values', () => {
    for (const command of [
      'aim-sdk login --url=http://aim.example -fq',
      'aim-sdk login --level high -llow --port 2',
      'aim-sdk login --level <level> --port $PORT --url <server address> --force',
      'aim-sdk login --level "${LEVEL}" --port YOUR_PORT --url ... --force',
      'aim-sdk login --url "$(cat url)" --force > out.txt 2>&1 </dev/null',
      'aim-sdk login [--url URL] [--force]',
      'aim-sdk login --wait --tags a b --no-color ...',
      'aim-sdk show --json my-agent | jq .',
      'Not signed in. Run: aim-sdk login --force, then try again',
      'echo "aim-sdk login --force" twice',
      'aim-sdk -V',
    ]) {
      expect(wrongIn(command), command).toEqual([]);
      expect(cannotTellIn(command), command).toEqual([]);
    }
  });

  it('says it cannot tell where the definition is missing or cannot be read', () => {
    expect(cannotTellIn('aim-sdk login --odd x')).toEqual(['--odd how many values the flag takes cannot be read from its definition']);
    expect(cannotTellIn('aim-sdk login --kind x')).toEqual(['--kind the choices of the flag cannot be read from its definition']);
    expect(cannotTellIn('aim-sdk login --kind <kind>')).toEqual([]);
    expect(cannotTellIn('aim-sdk login --nope')).toEqual(['--nope the command line defines no such flag']);
    expect(cannotTellIn('aim-sdk frob --x')).toEqual(['--x the command line defines no command frob']);
  });

  it('fails on a use that is not listed, a second one of a listed use, and an entry that no longer applies', () => {
    const [found] = examine('doc.md', '`aim-sdk login --url`', cli).wrong;
    const entry = { ...found, line: 9, reason: 'a sample' };
    const shown = (line: number, reason: string) => `doc.md:${line} \`aim-sdk login --url\` --url: value missing, ${reason}`;
    const unlisted = [shown(1, 'the flag takes 1 and is given 0')];
    expect(compare([found], [entry])).toEqual({ unlisted: [], mended: [] });
    expect(compare([found], [])).toEqual({ unlisted, mended: [] });
    expect(compare([found, found], [entry])).toEqual({ unlisted, mended: [] });
    expect(compare([], [entry])).toEqual({ unlisted: [], mended: [shown(9, 'a sample')] });
  });
});

describe('aim-sdk flags in the repository\'s Markdown', () => {
  it('are given a value where the Python SDK takes one and none where it does not, but for the uses listed', () => {
    const cli = readCli(readRepo(cliModule(readRepo('sdk/python/setup.py'))));
    // -h and --help are argparse's own, not read from the source.
    const definitions = [cli.program, ...cli.commands.values()].reduce((sum, p) => sum + p.flags.size - 2, 0);
    const files = documents();
    const judged = files.map((file) => examine(file, readRepo(file), cli));
    const uses = judged.reduce((sum, j) => sum + j.uses, 0);
    const cannotTell = judged.flatMap((j) => j.cannotTell);
    console.log(
      `aim-sdk flag definitions read: ${definitions}; flag uses checked: ${uses - cannotTell.length}, in ${files.length} Markdown files; ` +
        `wrong uses listed: ${KNOWN_WRONG.length}, cannot tell: ${CANNOT_TELL.length}`,
    );
    expect(definitions, 'flag definitions read from the Python SDK').toBeGreaterThan(0);
    expect(uses - cannotTell.length, 'documented flag uses checked').toBeGreaterThan(0);

    const wrong = compare(judged.flatMap((j) => j.wrong), KNOWN_WRONG);
    expect(wrong.unlisted, 'a flag used the wrong way and not listed in KNOWN_WRONG').toEqual([]);
    expect(wrong.mended, 'listed in KNOWN_WRONG and no longer there: remove the entry').toEqual([]);
    const undecided = compare(cannotTell, CANNOT_TELL);
    expect(undecided.unlisted, 'a use this test cannot decide and not listed in CANNOT_TELL').toEqual([]);
    expect(undecided.mended, 'listed in CANNOT_TELL and no longer there: remove the entry').toEqual([]);
  });
});
