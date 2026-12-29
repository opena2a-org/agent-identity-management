import { describe, it, expect } from 'vitest';
import { existsSync, readFileSync, statSync } from 'fs';
import { join, posix, resolve } from 'path';

/**
 * Every `aim-sdk` command line in the Markdown gives the command the arguments
 * that are not flags as the Python SDK declares them: none where it takes none,
 * each one it requires, no more than it allows; and a value that falls on an
 * argument or a flag with fixed choices is one of them.
 *
 * DECLARED TODAY. Seven commands (login, init, logout, status, version, help and
 * demo). None of the seven declares a positional argument, and none declares
 * choices for a flag, so any word left on their command lines is one too many.
 * The one positional with fixed choices is the program's own: the command,
 * which may be left out and is otherwise one of the seven names.
 *
 * That the flags exist is held by docs-cli-commands.test.ts and
 * outer-markdown-aim-sdk-cli.test.ts, and that a flag is given a value where it
 * takes one by markdown-aim-sdk-flag-values.test.ts; neither looks at the words
 * that are left.
 *
 * THE SDK. Read as text: setup.py names the module and function of the console
 * script `aim-sdk`, and the argparse calls of that function declare the
 * commands. Where it hands a parser to another function, of the module or of a
 * module it imports from the package, that function's calls are read as well.
 * Today it hands none on: demo.py is called with values already parsed, and
 * the parser it has of its own serves `python -m aim_sdk.demo`. A call whose
 * parser, name or function cannot be read fails the test, and so does an
 * argparse call of the module that was not reached.
 *
 * DOCUMENTS. Every Markdown file git tracks. The list is read from git's index
 * file, so no program is started.
 *
 * COMMANDS. Found as markdown-aim-sdk-flag-values.test.ts finds them, with its
 * helpers copied, because importing a test file runs its tests. In fenced code
 * blocks (lines ending in `\` joined to the next) and inline code spans (which
 * may wrap onto the next line), `aim-sdk` followed by a word or a flag is a
 * command line when it stands where a command does: at the start, after a
 * prompt, a `VAR=value`, a separator or a runner such as `sudo`, or where a
 * message gives it (after a colon, a quote or "run"). The npm package's
 * program, `npx @opena2a/aim-sdk`, is another program and is left out, and so is
 * a version (`aim-sdk 2.0.3`, `aim-sdk X.Y.Z`).
 *
 * ARGUMENTS. The words left when the flags and the values they take are gone. A
 * placeholder (`<agent-id>`, `$ID`, `YOUR_ID`) is an argument and is not held
 * against choices; `...` stands for any number of them. A flag that prints and
 * exits (`--help`) needs no other argument.
 *
 * KNOWN_GAPS lists today's mismatches, among them the command lines this test
 * cannot decide. One that is not listed fails, and so does an entry that no
 * longer occurs. An entry is matched by its file, command and mismatch, one
 * entry to one command line; `line` says where it stood when it was listed and
 * is not matched, because a changelog grows at its top and each new entry there
 * would move every line below it.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

type Mismatch = 'too many arguments' | 'argument missing' | 'not one of the choices' | 'cannot tell';

interface Gap {
  /** The document, relative to the repository's root. */
  file: string;
  /** The line (1-based) `aim-sdk` stands on. */
  line: number;
  /** The command line as written, whitespace collapsed. */
  command: string;
  mismatch: Mismatch;
  /** What is wrong, in one line. */
  reason: string;
}

const DESIGN = 'docs/design/verification-without-the-dashboard.md';
const PY_CHANGELOG = 'sdk/python/CHANGELOG.md';
const NO_VERIFY = 'the page proposes the command verify; it is not built, and argparse refuses the word as an invalid choice of command';
const SENTENCE = 'a message quoted in a code span goes on in words after the command, which takes no argument';

/** Today's mismatches. */
const KNOWN_GAPS: Gap[] = [
  { file: DESIGN, line: 112, command: 'aim-sdk login --verify-agents 30m --up-to medium', mismatch: 'cannot tell', reason: 'the page proposes the flags; they are not built, so no declaration says whether 30m and medium are their values' },
  { file: DESIGN, line: 191, command: 'aim-sdk verify <agent-name-or-id>', mismatch: 'not one of the choices', reason: NO_VERIFY },
  { file: DESIGN, line: 198, command: 'aim-sdk verify --list-pending', mismatch: 'not one of the choices', reason: NO_VERIFY },
  { file: DESIGN, line: 266, command: 'aim-sdk verify', mismatch: 'not one of the choices', reason: NO_VERIFY },
  { file: DESIGN, line: 266, command: 'aim-sdk verify --list-pending', mismatch: 'not one of the choices', reason: NO_VERIFY },
  { file: PY_CHANGELOG, line: 673, command: 'aim-sdk init saves an agent and no sign-in.', mismatch: 'too many arguments', reason: SENTENCE },
  { file: PY_CHANGELOG, line: 699, command: 'aim-sdk init again with a new token.', mismatch: 'too many arguments', reason: SENTENCE },
];

// ---------------------------------------------------------------- the SDK

/** How many words an argument takes, or null when the source does not say it readably. */
type Takes = { min: number; max: number } | null;

interface Argument {
  takes: Takes;
  /** The values it accepts; null for any, 'unread' when it has choices that cannot be read. */
  choices: string[] | null | 'unread';
}

interface Flag extends Argument {
  /** Whether it prints something and exits, whatever else the line lacks. */
  exits: boolean;
}

interface Parser {
  /** Each spelling of each flag. */
  flags: Map<string, Flag>;
  positionals: (Argument & { name: string })[];
  /** Its subcommands; null when it takes none. */
  commands: Map<string, Parser> | null;
  commandRequired: boolean;
}

/** Python source with its comments blanked (`plain`), and with its strings' contents blanked too (`code`). Offsets are kept. */
interface Source {
  plain: string;
  code: string;
}

function blank(source: string): Source {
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
  /** The offset after the closing bracket. */
  end: number;
}

/** The arguments of the call whose `(` is at `open`. */
function argumentsAt({ plain, code }: Source, open: number): Arguments {
  const parts: string[] = [];
  let depth = 0;
  let start = open + 1;
  let end = open;
  for (; end < code.length; end += 1) {
    if ('([{'.includes(code[end])) depth += 1;
    if (')]}'.includes(code[end])) depth -= 1;
    if (depth === 0 || (depth === 1 && code[end] === ',')) {
      parts.push(plain.slice(start, end).trim());
      start = end + 1;
    }
    if (depth === 0) break;
  }
  if (depth !== 0) throw new Error(`a call that does not end: ${plain.slice(Math.max(0, open - 30), open + 30)}`);
  const out: Arguments = { positional: [], keywords: new Map(), unpacked: false, end: end + 1 };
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
function fromNargs(nargs: string | undefined): Takes {
  if (nargs === undefined || nargs === 'None') return exactly(1);
  if (/^\d+$/.test(nargs)) return exactly(Number(nargs));
  if (nargs === 'argparse.REMAINDER') return { min: 0, max: Infinity };
  const named: Record<string, Takes> = { '?': { min: 0, max: 1 }, '*': { min: 0, max: Infinity }, '+': { min: 1, max: Infinity } };
  return named[literal(nargs) ?? ''] ?? null;
}

/** The body of the module's own action class `name`, and where it starts. */
function actionClass(source: Source, name: string): { body: string; at: number } | null {
  const found = new RegExp(String.raw`^class ${name}\((?:argparse\.)?Action\):.*\n((?:[ \t].*\n|[ \t]*\n)*)`, 'm').exec(source.code);
  return found && { body: found[1], at: found.index + found[0].length - found[1].length };
}

const VALUE_ACTIONS = ['store', 'append', 'extend'];
const SWITCH_ACTIONS = ['store_true', 'store_false', 'store_const', 'append_const', 'count', 'help', 'version'];

function readTakes(source: Source, { keywords, unpacked }: Arguments): Takes {
  if (unpacked) return null;
  const action = keywords.get('action');
  const nargs = keywords.get('nargs');
  if (action === undefined) return fromNargs(nargs);
  if (/^(?:argparse\.)?BooleanOptionalAction$/.test(action)) return exactly(0);
  const name = literal(action);
  if (name !== undefined) {
    if (SWITCH_ACTIONS.includes(name)) return exactly(0);
    return VALUE_ACTIONS.includes(name) ? fromNargs(nargs) : null;
  }
  // An action class of the module: the nargs its __init__ passes on count.
  const own = /^\w+$/.test(action) ? actionClass(source, action) : null;
  if (!own) return null;
  if (!/\bdef __init__\(/.test(own.body)) return fromNargs(nargs);
  const passedOn = /\bsuper\(\)\.__init__\(/.exec(own.body);
  if (!passedOn) return null;
  const inner = argumentsAt(source, own.at + passedOn.index + passedOn[0].length - 1);
  return inner.unpacked || (nargs !== undefined && !inner.keywords.has('nargs')) ? null : fromNargs(inner.keywords.get('nargs'));
}

function readExits(source: Source, { keywords }: Arguments): boolean {
  const action = keywords.get('action') ?? '';
  if (['help', 'version'].includes(literal(action) ?? '')) return true;
  return /^\w+$/.test(action) && /\bparser\.exit\(/.test(actionClass(source, action)?.body ?? '');
}

function readChoices(source: Source, { keywords, unpacked }: Arguments): Argument['choices'] {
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

function newParser(): Parser {
  const help: Flag = { takes: exactly(0), choices: null, exits: true }; // argparse gives every parser these
  return { flags: new Map([['-h', help], ['--help', help]]), positionals: [], commands: null, commandRequired: false };
}

/** The parameters and the body of the function `name` of a module. */
function functionOf(source: Source, name: string): { parameters: string[]; start: number; end: number } | null {
  const def = new RegExp(String.raw`^([ \t]*)def ${name}\(`, 'm').exec(source.code);
  if (!def) return null;
  const { positional, keywords, end: start } = argumentsAt(source, def.index + def[0].length - 1);
  const parameters = [...positional, ...keywords.keys()].map((p) => p.replace(/\s*:[\s\S]*/, ''));
  const after = source.code.indexOf('\n', start) + 1;
  const next = new RegExp(String.raw`^[ \t]{0,${def[1].length}}[^\s)\]}]`, 'm').exec(source.code.slice(after));
  return { parameters, start, end: next ? after + next.index : source.code.length };
}

/** The module and the name there of what `callee` names in a module of the package, when it is imported from the package. */
function importedFrom(path: string, { code }: Source, callee: string): { path: string; name: string } | null {
  const [first, second] = callee.split('.');
  for (const [, from, list] of code.matchAll(/\bfrom\s+\.([\w.]*)\s+import\s+(\([^)]*\)|[^\n]+)/g)) {
    for (const item of list.replace(/[()]/g, '').split(',')) {
      const [name, alias] = item.trim().split(/\s+as\s+/);
      if ((alias ?? name) !== first || from.startsWith('.')) continue;
      const parts = second === undefined ? [from] : [from, name];
      const module = parts.filter(Boolean).join('.').replace(/\./g, '/');
      return { path: `${posix.join(posix.dirname(path), module)}.py`, name: second ?? name };
    }
  }
  return null;
}

/** The program the function `main` of the module at `path` builds with argparse; `read` gives the text of a module. */
function readCli(path: string, main: string, read: (path: string) => string): Parser {
  /** What a variable holds: a parser (or a group of its arguments), or what add_subparsers returned for it. */
  type Held = { kind: 'parser' | 'commands'; parser: Parser };
  const sources = new Map<string, Source>();
  const reached = new Set<string>(); // `path:offset` of each declaring call read
  const programs: Parser[] = [];
  const DECLARES = /\.(?:add_parser|add_subparsers|add_argument)\(/g;

  const sourceOf = (module: string): Source => {
    const known = sources.get(module) ?? blank(read(module));
    sources.set(module, known);
    return known;
  };

  const readFunction = (module: string, name: string, given: { positional: (Held | undefined)[]; keywords: Map<string, Held> }, depth: number) => {
    const source = sourceOf(module);
    const found = functionOf(source, name);
    if (!found || depth > 5) throw new Error(`a function that cannot be read: ${name} of ${module}`);
    const held = new Map<string, Held>(given.keywords);
    given.positional.forEach((h, i) => h && held.set(found.parameters[i] ?? '', h));

    for (const m of source.code.slice(found.start, found.end).matchAll(/(?:\b(\w+)\s*=\s*)?(?<![\w.])(?<!\bdef\s+)([\w.]+)\(/g)) {
      const [text, variable, callee] = m;
      const open = found.start + m.index + text.length - 1;
      const args = argumentsAt(source, open);
      const method = callee.slice(callee.lastIndexOf('.') + 1);
      const on = held.get(callee.slice(0, Math.max(0, callee.lastIndexOf('.'))));
      const refuse = (): never => {
        throw new Error(`a call that cannot be read: ${callee}(${args.positional.join(', ')}) in ${module}`);
      };
      const hold = (value: Held) => variable && held.set(variable, value);
      if (/\.(?:add_parser|add_subparsers|add_argument)$/.test(callee)) reached.add(`${module}:${open}`);

      if (method === 'ArgumentParser') {
        if (!variable || args.unpacked || args.keywords.has('parents')) refuse();
        const parser = newParser();
        programs.push(parser);
        hold({ kind: 'parser', parser });
      } else if (method === 'add_subparsers') {
        if (on?.kind !== 'parser' || args.unpacked || on.parser.positionals.length > 0) return refuse();
        on.parser.commands = new Map();
        on.parser.commandRequired = args.keywords.get('required') === 'True';
        hold({ kind: 'commands', parser: on.parser });
      } else if (method === 'add_parser') {
        const command = args.positional.length === 1 ? literal(args.positional[0]) : undefined;
        if (on?.kind !== 'commands' || command === undefined || args.unpacked || args.keywords.has('parents') || args.keywords.has('aliases')) return refuse();
        const parser = newParser();
        on.parser.commands?.set(command, parser);
        hold({ kind: 'parser', parser });
      } else if (/^add_(?:argument|mutually_exclusive)_group$/.test(method)) {
        if (on?.kind !== 'parser') return refuse();
        hold(on);
      } else if (method === 'add_argument') {
        const names = args.positional.map(literal);
        if (on?.kind !== 'parser' || names.length === 0 || !names.every((n): n is string => n !== undefined)) return refuse();
        const argument: Argument = { takes: readTakes(source, args), choices: readChoices(source, args) };
        if (!names[0].startsWith('-')) {
          if (on.parser.commands) refuse();
          on.parser.positionals.push({ name: names[0], ...argument });
          continue;
        }
        const flag: Flag = { ...argument, exits: readExits(source, args) };
        for (const name of names) {
          on.parser.flags.set(name, flag);
          if (/BooleanOptionalAction$/.test(args.keywords.get('action') ?? '')) on.parser.flags.set(name.replace(/^--/, '--no-'), flag);
        }
      } else {
        // A function that is handed a parser declares what its own body adds to it.
        const positional = args.positional.map((a) => held.get(a));
        const keywords = new Map([...args.keywords].flatMap(([k, v]): [string, Held][] => (held.has(v) ? [[k, held.get(v) as Held]] : [])));
        if (keywords.size === 0 && !positional.some(Boolean)) continue;
        const target = functionOf(source, callee) ? { path: module, name: callee } : importedFrom(module, source, callee);
        if (!target) return refuse();
        readFunction(target.path, target.name, { positional, keywords }, depth + 1);
      }
    }
  };

  readFunction(path, main, { positional: [], keywords: new Map() }, 0);
  if (programs.length !== 1) throw new Error(`expected one ArgumentParser in ${main} of ${path}, found ${programs.length}`);
  for (const m of sourceOf(path).code.matchAll(DECLARES)) {
    if (!reached.has(`${path}:${m.index + m[0].length - 1}`)) throw new Error(`a call ${m[0]} of ${path} that ${main} was not seen to reach`);
  }
  return programs[0];
}

/** The module and function setup.py's console script `aim-sdk` runs. */
function consoleScript(setupPy: string): { path: string; main: string } {
  const entry = /["']aim-sdk\s*=\s*([\w.]+):(\w+)["']/.exec(blank(setupPy).plain);
  if (!entry) throw new Error('sdk/python/setup.py has no console script aim-sdk');
  return { path: `sdk/python/${entry[1].replace(/\./g, '/')}.py`, main: entry[2] };
}

/** Every command and subcommand below a parser, by its full name. */
function commandsBelow(parser: Parser, prefix = ''): [string, Parser][] {
  return [...(parser.commands ?? [])].flatMap(([name, own]): [string, Parser][] => [[prefix + name, own], ...commandsBelow(own, `${prefix}${name} `)]);
}

/** Whether a command declares a positional argument, or fixed choices for an argument or a flag. */
const declaresArguments = (parser: Parser) => parser.positionals.length > 0 || [...parser.flags.values()].some((f) => f.choices !== null);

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
      // `aim-sdk 2.0.3`, `aim-sdk X.Y.Z` and `aim-sdk <version>` are a version or a package, not a command.
      if (words.length === 0 || !/^\[?-{0,2}[A-Za-z]/.test(words[0]) || /^X\.Y(?:\.Z)?$/.test(words[0])) continue;
      out.push({ line: line + newlines(before), written: `aim-sdk ${rest.slice(0, length).trim().replace(/\s+/g, ' ')}`, words });
    }
  }
  return out;
}

// ---------------------------------------------------------------- the check

const isFlag = (word: string) => /^-{1,2}[A-Za-z]/.test(word);
const isEllipsis = (word: string) => /^(?:\.{3}|…)$/.test(word);
const isPlaceholder = (word: string) => /[<>{}$`…]|\.{3}/.test(word) || /^[A-Z][A-Z0-9_]*$/.test(word) || /^your[-_]/i.test(word);
/** A word that ends a clause of a message (`login, then`) ends the command. */
const CLAUSE_END = /(?<=[\w>])[.,:!?]+$/;

/** The flag of `parser` a word names, the value joined to it, and the short flags joined after it (`-fg`). */
function flagIn(parser: Parser, word: string): { flag?: Flag; name: string; attached?: string; more?: string } {
  const equals = word.indexOf('=');
  const name = equals < 0 ? word : word.slice(0, equals);
  const attached = equals < 0 ? undefined : word.slice(equals + 1);
  const flag = parser.flags.get(name);
  const short = word.startsWith('--') ? undefined : parser.flags.get(word.slice(0, 2));
  if (flag || !short) return { flag, name, attached };
  return short.takes?.max === 0 ? { flag: short, name: word.slice(0, 2), more: `-${word.slice(2)}` } : { flag: short, name: word.slice(0, 2), attached: word.slice(2) };
}

/** What is wrong with the arguments of one command line. */
function judge(file: string, { line, written, words: given }: Command, program: Parser): Gap[] {
  const gaps: Gap[] = [];
  const add = (mismatch: Mismatch, reason: string) => gaps.push({ file, line, command: written, mismatch, reason });
  const checkChoices = (what: string, { choices }: Argument, values: string[]) => {
    const checked = values.filter((v) => !isPlaceholder(v));
    if (choices === null || checked.length === 0) return;
    if (choices === 'unread') add('cannot tell', `the choices of ${what} cannot be read from its declaration`);
    else for (const v of checked.filter((c) => !choices.includes(c))) add('not one of the choices', `${v} is not a choice of ${what}: ${choices.join(', ')}`);
  };
  // `[--flag VALUE]` and `[agent]`, as a usage line marks what may be left out.
  const words = given.map((w, i) => (given.slice(0, i + 1).some((o) => o.startsWith('[')) ? w.replace(/^\[/, '').replace(/\]$/, '') : w));

  let parser = program;
  let name = 'aim-sdk';
  let onlyArguments = false; // after `--`
  let anyNumber = false; // a `...` stands for what is not shown
  const left: string[] = [];
  for (let i = 0; i < words.length; ) {
    const clauseEnd = CLAUSE_END.test(words[i]);
    const word = words[i].replace(CLAUSE_END, '');
    i += 1;
    if (word === '--' && !onlyArguments) {
      onlyArguments = true;
    } else if (isFlag(word) && !onlyArguments) {
      const { flag, name: spelling, attached, more } = flagIn(parser, word);
      if (more) words.splice(i, 0, more);
      let end = i;
      while (!clauseEnd && !more && end < words.length && !isFlag(words[end]) && words[end] !== '--') end += 1;
      const following = words.slice(i, end);
      if (flag?.exits) return gaps;
      if (!flag || flag.takes === null) {
        // Without its declaration the words after it may be its values or arguments.
        if (following.length > 0 && attached === undefined) {
          add('cannot tell', `${name} declares no readable ${spelling}, so whether ${following[0]} is its value cannot be told`);
          return gaps;
        }
      } else {
        const values = attached !== undefined ? [attached] : following.slice(0, flag.takes.max);
        if (attached === undefined) i += values.length;
        checkChoices(spelling, flag, values.map((v) => v.replace(CLAUSE_END, '')));
      }
    } else if (isEllipsis(word)) {
      anyNumber = true;
    } else if (parser.commands) {
      const next = parser.commands.get(word);
      if (!next) {
        checkChoices(`the command of ${name}`, { takes: exactly(1), choices: [...parser.commands.keys()] }, [word]);
        return gaps; // no command, or a placeholder for one: nothing says what the rest is
      }
      parser = next;
      name += ` ${word}`;
    } else {
      left.push(word);
    }
    if (clauseEnd) break;
  }

  if (parser.commands) {
    if (parser.commandRequired && !anyNumber) add('argument missing', `${name} requires a command`);
    return gaps;
  }
  if (parser.positionals.some((p) => p.takes === null)) {
    add('cannot tell', `how many arguments ${name} takes cannot be read from its declaration`);
    return gaps;
  }
  const bounds = parser.positionals.map((p) => p.takes ?? exactly(0));
  const min = bounds.reduce((sum, t) => sum + t.min, 0);
  const max = bounds.reduce((sum, t) => sum + t.max, 0);
  if (left.length > max) add('too many arguments', `${name} takes ${max === 0 ? 'no argument' : `at most ${max}`} and is given ${left.join(' ')}`);
  if (left.length < min && !anyNumber) add('argument missing', `${name} requires ${parser.positionals.filter((p) => p.takes?.min).map((p) => p.name).join(', ')} and is given ${left.length} of ${min}`);
  // As argparse does, each argument in turn takes all it can and leaves the later ones what they require.
  let at = 0;
  let needed = min;
  parser.positionals.forEach((p, i) => {
    needed -= bounds[i].min;
    const count = Math.max(bounds[i].min, Math.min(bounds[i].max, left.length - at - needed));
    checkChoices(p.name, p, left.slice(at, at + count));
    at += count;
  });
  return gaps;
}

/** The mismatches no entry covers, and the entries no mismatch is left for; one entry covers one command line. */
function compare(found: Gap[], listed: Gap[]): { unlisted: string[]; mended: string[] } {
  const key = (gap: Gap) => JSON.stringify([gap.file, gap.command, gap.mismatch]);
  const show = (gap: Gap) => `${gap.file}:${gap.line} \`${gap.command}\`: ${gap.mismatch}, ${gap.reason}`;
  const left = [...listed];
  const unlisted: string[] = [];
  for (const gap of found) {
    const at = left.findIndex((entry) => key(entry) === key(gap));
    if (at < 0) unlisted.push(show(gap));
    else left.splice(at, 1);
  }
  return { unlisted, mended: left.map(show) };
}

// ---------------------------------------------------------------- the repository

function readRepo(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

/** The paths in a git index file (gitformat-index, versions 2 to 4, SHA-1 object names). */
function pathsInIndex(index: Buffer): string[] {
  const HASH = 20;
  const version = index.readUInt32BE(4);
  if (index.toString('latin1', 0, 4) !== 'DIRC' || version < 2 || version > 4) throw new Error('not a git index this test can read');
  const paths = new Set<string>(); // a path in conflict has an entry for each side
  let previous = Buffer.alloc(0);
  let at = 12;
  for (let left = index.readUInt32BE(8); left > 0; left -= 1) {
    const extended = (index.readUInt16BE(at + 40 + HASH) & 0x4000) !== 0;
    let from = at + 42 + HASH + (extended ? 2 : 0);
    let kept = 0;
    if (version === 4) {
      // The path is the previous one less some bytes at its end, a varint, and what follows.
      let byte = index[from++];
      let dropped = byte & 0x7f;
      while (byte & 0x80) {
        byte = index[from++];
        dropped = ((dropped + 1) << 7) | (byte & 0x7f);
      }
      kept = previous.length - dropped;
    }
    const end = index.indexOf(0, from);
    if (end < 0) throw new Error('a git index entry that does not end');
    previous = Buffer.concat([previous.subarray(0, kept), index.subarray(from, end)]);
    paths.add(previous.toString('utf8'));
    at = version === 4 ? end + 1 : at + ((end - at + 8) & ~7);
  }
  // Up to the checksum come extensions; one whose name starts in lower case changes what the entries mean.
  while (at < index.length - HASH) {
    const name = index.toString('latin1', at, at + 4);
    if (!/^[A-Z]/.test(name)) throw new Error(`a git index with the extension ${JSON.stringify(name)}, which this test cannot read`);
    at += 8 + index.readUInt32BE(at + 4);
  }
  if (at !== index.length - HASH) throw new Error('a git index that does not end where its entries say');
  return [...paths];
}

/** The Markdown files git tracks. */
function documents(): string[] {
  const dotGit = join(REPO_ROOT, '.git');
  // In a worktree .git is a file that names the folder.
  const folder = statSync(dotGit).isDirectory() ? dotGit : resolve(REPO_ROOT, readFileSync(dotGit, 'utf8').replace(/^gitdir:\s*/, '').trim());
  return pathsInIndex(readFileSync(join(folder, 'index'))).filter((path) => /\.(?:md|markdown)$/i.test(path) && existsSync(join(REPO_ROOT, path)));
}

// ---------------------------------------------------------------- tests

const SAMPLE: Record<string, string> = {
  'pkg/cli.py': [
    'from .more import add_more as more',
    'LEVELS = ["low", "high"]',
    'class _Line(argparse.Action):',
    '    def __init__(self, option_strings, dest=None):',
    '        super().__init__(option_strings=option_strings, dest=dest, nargs=0)',
    '    def __call__(self, parser, *rest):',
    '        parser.exit()',
    '',
    'def add_key(commands, *, prefix=None):',
    '    """Adds (a command."""',
    "    key = commands.add_parser('key')",
    '    actions = key.add_subparsers(required=True)',
    "    rotate = actions.add_parser('rotate')",
    "    rotate.add_argument('agent')",
    '',
    'def main():',
    "    parser = argparse.ArgumentParser(prog='aim-sdk')",
    "    parser.add_argument('--version', '-V', action=_Line)",
    "    sub = parser.add_subparsers(dest='command')",
    "    login = sub.add_parser('login')",
    "    login.add_argument('--url', default='x')  # the server, not a positional: add_argument('url')",
    "    login.add_argument('--force', '-f', action='store_true')",
    "    login.add_argument('--level', '-l', choices=LEVELS)",
    "    show = sub.add_parser('show', help='Show (one)')",
    "    show.add_argument('agent', help='name, or id')",
    "    show.add_argument('format', nargs='?', choices=('json', 'text'))",
    '    add_key(sub)',
    '    more(sub)',
    '    args = parser.parse_args()',
    '    return args.func(args)',
    '',
  ].join('\n'),
  'pkg/more.py': [
    'def add_more(target):',
    "    tag = target.add_parser('tag')",
    "    tag.add_argument('level', choices=['low', 'high'])",
    "    tag.add_argument('names', nargs='+')",
    "    odd = target.add_parser('odd')",
    "    odd.add_argument('things', nargs=count())",
    "    kind = target.add_parser('kind')",
    "    kind.add_argument('kind', choices=kinds())",
    '',
  ].join('\n'),
};

/** A git index with the paths given, as (path, bytes dropped from the previous path) for version 4. */
function sampleIndex(version: number, entries: [string, number][], extension = 'TREE'): Buffer {
  const header = Buffer.alloc(12);
  header.write('DIRC', 'latin1');
  header.writeUInt32BE(version, 4);
  header.writeUInt32BE(entries.length, 8);
  const body = entries.map(([path, dropped]) => {
    const fixed = Buffer.alloc(62);
    if (version === 4) return Buffer.concat([fixed, Buffer.from([dropped]), Buffer.from(`${path}\0`)]);
    const length = 62 + Buffer.byteLength(path);
    return Buffer.concat([fixed, Buffer.from(path), Buffer.alloc(8 - (length % 8))]);
  });
  return Buffer.concat([header, ...body, Buffer.from(`${extension}\0\0\0\x02ab`, 'latin1'), Buffer.alloc(20)]);
}

describe('aim-sdk positional arguments: reading and checking', () => {
  const program = readCli('pkg/cli.py', 'main', (path) => SAMPLE[path]);
  const gapsIn = (command: string) =>
    commandsOf(`\`\`\`sh\n${command}\n\`\`\``).flatMap((c) => judge('doc.md', c, program)).map((g) => `${g.mismatch}: ${g.reason}`);

  it('reads the positional arguments and the choices of every command and subcommand', () => {
    const commands = new Map(commandsBelow(program));
    const positionals = (name: string) => commands.get(name)?.positionals;
    expect([...commands.keys()]).toEqual(['login', 'show', 'key', 'key rotate', 'tag', 'odd', 'kind']);
    expect(positionals('login')).toEqual([]);
    expect(positionals('show')).toEqual([
      { name: 'agent', takes: exactly(1), choices: null },
      { name: 'format', takes: { min: 0, max: 1 }, choices: ['json', 'text'] },
    ]);
    expect(positionals('key rotate')).toEqual([{ name: 'agent', takes: exactly(1), choices: null }]);
    expect(positionals('tag')).toEqual([
      { name: 'level', takes: exactly(1), choices: ['low', 'high'] },
      { name: 'names', takes: { min: 1, max: Infinity }, choices: null },
    ]);
    expect(positionals('odd')?.[0].takes).toBeNull();
    expect(positionals('kind')?.[0].choices).toBe('unread');
    expect(commands.get('login')?.flags.get('-l')).toEqual({ takes: exactly(1), choices: ['low', 'high'], exits: false });
    expect(program.flags.get('-V')).toEqual({ takes: exactly(0), choices: null, exits: true });
    expect([...commands].filter(([, p]) => declaresArguments(p)).map(([name]) => name)).toEqual(['login', 'show', 'key rotate', 'tag', 'odd', 'kind']);
  });

  it('refuses a program whose declarations it cannot read or does not reach', () => {
    const read = (...lines: string[]) => () => readCli('cli.py', 'main', () => ['def main():', '    p = argparse.ArgumentParser()', ...lines, ''].join('\n'));
    expect(read()).not.toThrow();
    expect(() => readCli('cli.py', 'main', () => 'def other():\n    pass\n')).toThrow('a function that cannot be read: main');
    expect(() => readCli('cli.py', 'main', () => 'def main():\n    pass\n')).toThrow('expected one ArgumentParser');
    expect(read('    p.add_argument(NAME)')).toThrow('add_argument(NAME)');
    expect(read("    other.add_argument('x')")).toThrow("other.add_argument('x')");
    expect(read('    s = p.add_subparsers()', '    s.add_parser(NAME)')).toThrow('add_parser(NAME)');
    expect(read('    s = p.add_subparsers()', "    s.add_parser('x', parents=[p])")).toThrow("add_parser('x')");
    expect(read('    elsewhere(p)')).toThrow('elsewhere(p)');
    expect(read('', 'def unused(q):', "    q.add_argument('x')")).toThrow('was not seen to reach');
  });

  it('reports arguments too many, missing and outside the choices', () => {
    expect(gapsIn('aim-sdk login my-agent')).toEqual(['too many arguments: aim-sdk login takes no argument and is given my-agent']);
    expect(gapsIn('aim-sdk login --force <agent-id> --url http://aim.example')).toEqual(['too many arguments: aim-sdk login takes no argument and is given <agent-id>']);
    expect(gapsIn('aim-sdk login -- --force')).toEqual(['too many arguments: aim-sdk login takes no argument and is given --force']);
    expect(gapsIn('aim-sdk show a json b')).toEqual(['too many arguments: aim-sdk show takes at most 2 and is given a json b']);
    expect(gapsIn('aim-sdk show')).toEqual(['argument missing: aim-sdk show requires agent and is given 0 of 1']);
    expect(gapsIn('aim-sdk key rotate > out.txt')).toEqual(['argument missing: aim-sdk key rotate requires agent and is given 0 of 1']);
    expect(gapsIn('aim-sdk key')).toEqual(['argument missing: aim-sdk key requires a command']);
    expect(gapsIn('aim-sdk tag low')).toEqual(['argument missing: aim-sdk tag requires level, names and is given 1 of 2']);
    expect(gapsIn('aim-sdk tag medium a && aim-sdk show a yaml')).toEqual([
      'not one of the choices: medium is not a choice of level: low, high',
      'not one of the choices: yaml is not a choice of format: json, text',
    ]);
    expect(gapsIn('aim-sdk login --level medium')).toEqual(['not one of the choices: medium is not a choice of --level: low, high']);
    expect(gapsIn('aim-sdk login --level=medium -lnone')).toHaveLength(2);
    expect(gapsIn('aim-sdk frob x y')).toEqual(['not one of the choices: frob is not a choice of the command of aim-sdk: login, show, key, tag, odd, kind']);
  });

  it('accepts what the program accepts, and placeholders as arguments', () => {
    for (const command of [
      'aim-sdk login --url http://aim.example -f --level high',
      'aim-sdk login -fl high --url=x # my-agent',
      'aim-sdk login --level <level> --url "$URL"',
      'aim-sdk show my-agent json',
      'aim-sdk show <agent id> "$FORMAT" | jq .',
      'aim-sdk show [<agent>] [FORMAT]',
      'aim-sdk show ...',
      'aim-sdk show --help',
      'aim-sdk key rotate "$(cat id)" 2>&1',
      'aim-sdk tag low a b c',
      'aim-sdk tag $LEVEL "two words"',
      'aim-sdk kind <kind>',
      'aim-sdk COMMAND one two',
      'aim-sdk -V',
      'Not signed in. Run: aim-sdk login, then try again',
      'npx @opena2a/aim-sdk login one two',
      'aim-sdk 2.0.3',
      'aim-sdk X.Y.Z',
    ]) {
      expect(gapsIn(command), command).toEqual([]);
    }
  });

  it('says it cannot tell where the declaration is missing or cannot be read', () => {
    expect(gapsIn('aim-sdk login --nope x')).toEqual(['cannot tell: aim-sdk login declares no readable --nope, so whether x is its value cannot be told']);
    expect(gapsIn('aim-sdk odd x')).toEqual(['cannot tell: how many arguments aim-sdk odd takes cannot be read from its declaration']);
    expect(gapsIn('aim-sdk kind x')).toEqual(['cannot tell: the choices of kind cannot be read from its declaration']);
  });

  it('gives a mismatch its file, line and command', () => {
    const sample = ['Sign in:', '', '```sh', 'aim-sdk login \\', '  --force \\', '  my-agent', '```', 'Then `aim-sdk', 'show`.'].join('\n');
    expect(commandsOf(sample).flatMap((c) => judge('doc.md', c, program)).map((g) => [g.file, g.line, g.command, g.mismatch])).toEqual([
      ['doc.md', 4, 'aim-sdk login --force my-agent', 'too many arguments'],
      ['doc.md', 8, 'aim-sdk show', 'argument missing'],
    ]);
  });

  it('fails on a mismatch that is not listed, a second one of a listed line, and an entry that no longer occurs', () => {
    const [found] = commandsOf('`aim-sdk show`').flatMap((c) => judge('doc.md', c, program));
    const entry = { ...found, line: 9, reason: 'a sample' };
    const unlisted = ['doc.md:1 `aim-sdk show`: argument missing, aim-sdk show requires agent and is given 0 of 1'];
    expect(compare([found], [entry])).toEqual({ unlisted: [], mended: [] });
    expect(compare([found], [])).toEqual({ unlisted, mended: [] });
    expect(compare([found, found], [entry])).toEqual({ unlisted, mended: [] });
    expect(compare([], [entry])).toEqual({ unlisted: [], mended: ['doc.md:9 `aim-sdk show`: argument missing, a sample'] });
  });

  it('reads the paths of a git index, and refuses one it cannot read', () => {
    expect(pathsInIndex(sampleIndex(2, [['README.md', 0], ['docs/a.md', 0], ['docs/a.md', 0], ['docs/bcd.md', 0]]))).toEqual(['README.md', 'docs/a.md', 'docs/bcd.md']);
    expect(pathsInIndex(sampleIndex(4, [['docs/a.md', 0], ['b.md', 4]]))).toEqual(['docs/a.md', 'docs/b.md']);
    expect(() => pathsInIndex(sampleIndex(2, [['a.md', 0]], 'link'))).toThrow('"link"');
    expect(() => pathsInIndex(sampleIndex(5, []))).toThrow('not a git index');
  });
});

describe('aim-sdk arguments in the repository\'s Markdown', () => {
  it('are as many as the Python SDK declares and among its choices, but for the gaps listed', () => {
    const { path, main } = consoleScript(readRepo('sdk/python/setup.py'));
    const program = readCli(path, main, readRepo);
    const commands = commandsBelow(program);
    const files = documents();
    const lines = files.flatMap((file) => commandsOf(readRepo(file)).map((command) => ({ file, command })));
    console.log(
      `aim-sdk commands read: ${commands.length}, of which ${commands.filter(([, p]) => declaresArguments(p)).length} declare positionals or choices; ` +
        `command lines checked: ${lines.length}, in ${files.length} Markdown files; gaps listed: ${KNOWN_GAPS.length}`,
    );
    expect(commands.length, 'commands read from the Python SDK').toBeGreaterThan(0);
    expect(lines.length, 'aim-sdk command lines found in the Markdown').toBeGreaterThan(0);

    const { unlisted, mended } = compare(lines.flatMap(({ file, command }) => judge(file, command, program)), KNOWN_GAPS);
    expect(unlisted, 'a command line the program would refuse, or this test cannot decide, not listed in KNOWN_GAPS').toEqual([]);
    expect(mended, 'listed in KNOWN_GAPS and no longer there: remove the entry').toEqual([]);
  });
});
