import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The guide on exporting a record chain and verifying the file with no
 * database shows the commands, flags, routes and printed lines the code has.
 *
 * Read, at test time and without changing them:
 *   - apps/backend/cmd/breakglass/main.go: the command, its subcommands, the
 *     flags of `chain status` and the exit codes;
 *   - apps/backend/cmd/breakglass/chainfile.go: the flags of `chain export`
 *     and `chain verify`, the members of a line of the file and the lines the
 *     two print;
 *   - apps/backend/internal/record/verify.go and envelope.go: the kinds of
 *     failure and what each says was found;
 *   - apps/backend/internal/crypto/signing_keys.go: the members of the key set;
 *   - apps/backend/cmd/server/main.go: the GET routes the server registers;
 *   - docs/guides/verify-exported-chain.md and docs/DOCUMENTATION_INDEX.md.
 *
 * A command is each `aim-...` program in a shell block or an inline code span,
 * with the words after it up to a separator, and each inline span that starts
 * with `chain `. The value of `go build -o` is a file name, not a command.
 *
 *   C1  each command, subcommand and flag the page shows is defined, each flag
 *       by the subcommand it is shown with;
 *   C2  each flag `chain export` and `chain verify` define is in a command of
 *       that subcommand on the page;
 *   C3  each route the page shows is a GET route of the server, and the key
 *       set route is among them;
 *   C4  each line of a `text` block is one the code prints, the members the
 *       page names are the code's, and so are the exit codes;
 *   C5  the documentation index links the page;
 *   C6  planted differences are reported, and unreadable sources refused.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const read = (path: string): string => readFileSync(join(REPO_ROOT, path), 'utf-8');

const PAGE = 'docs/guides/verify-exported-chain.md';
const INDEX = 'docs/DOCUMENTATION_INDEX.md';
const COMMAND_GO = 'apps/backend/cmd/breakglass/main.go';
const CHAIN_FILE_GO = 'apps/backend/cmd/breakglass/chainfile.go';
const VERIFY_GO = 'apps/backend/internal/record/verify.go';
const ENVELOPE_GO = 'apps/backend/internal/record/envelope.go';
const KEYS_GO = 'apps/backend/internal/crypto/signing_keys.go';
const SERVER_GO = 'apps/backend/cmd/server/main.go';

const PROGRAM = 'aim-breakglass';
const KEY_SET_ROUTE = '/.well-known/jwks.json';

/** Go source without its whole-line comments. */
const code = (go: string): string => go.replace(/^\s*\/\/.*$/gm, '');

// ---------------------------------------------------------------- the source

/** Each subcommand of `aim-breakglass chain`, with the flags it defines. */
type Cli = Map<string, Set<string>>;

function definedCli(commandGo: string, chainFileGo: string): Cli {
  const main = code(commandGo);
  if (!main.includes(`Usage: ${PROGRAM} <command>`) || !/^\tcase "chain":$/m.test(main)) {
    throw new Error(`${COMMAND_GO} does not define ${PROGRAM} with the command chain`);
  }
  const dispatch = /^\tswitch args\[1\] \{\n([\s\S]*?)^\t\}/m.exec(main)?.[1];
  if (dispatch === undefined) throw new Error(`no switch over the subcommand in ${COMMAND_GO}`);
  const cli: Cli = new Map();
  for (const [, name] of dispatch.matchAll(/^\tcase "([a-z-]+)":\n\t\treturn chain/gm)) cli.set(name, new Set());

  for (const body of `${main}\n${code(chainFileGo)}`.split(/^func /m)) {
    const name = /flag\.NewFlagSet\("aim-breakglass chain ([a-z-]+)"/.exec(body)?.[1];
    if (name === undefined) continue;
    const flags = cli.get(name);
    if (!flags) throw new Error(`a flag set for ${name}, which is not a subcommand`);
    for (const [, flag] of body.matchAll(/\bfs\.\w+\((?:&?\w+, )?"([^"]+)"/g)) flags.add(`--${flag}`);
  }
  for (const [name, flags] of cli) if (flags.size === 0) throw new Error(`no flag read for chain ${name}`);
  if (cli.size === 0) throw new Error(`no subcommand read from ${COMMAND_GO}`);
  return cli;
}

/** The GET routes registered on the app, the /api/v1 group and the admin group. */
function getRoutes(serverGo: string): Set<string> {
  const go = code(serverGo);
  const prefixes = new Map([['app', '']]);
  for (const [name, parent] of [['v1', 'app'], ['admin', 'v1']]) {
    const group = new RegExp(`\\b${name} := ${parent}\\.Group\\("([^"]+)"`).exec(go)?.[1];
    if (group === undefined) throw new Error(`no route group ${name} in ${SERVER_GO}`);
    prefixes.set(name, prefixes.get(parent)! + group);
  }
  return new Set([...go.matchAll(/^\s*(app|v1|admin)\.Get\("([^"]+)"/gm)].map((m) => prefixes.get(m[1])! + m[2]));
}

/** A Go format string as a pattern of the whole line it prints. */
function pattern(format: string): RegExp {
  const text = format.replace(/\\n$/, '').replace(/\\"/g, '"');
  const parts = text.split(/%-?\d*[sdqv]/).map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  return new RegExp(`^${parts.join('.+')}$`);
}

const GO_STRING = '"((?:[^"\\\\]|\\\\.)*)"';

/** Whether `line` is one `chain export` or `chain verify` prints. */
function isPrinted(line: string, sources: { chainFile: string; verify: string; envelope: string }): boolean {
  const chainFile = code(sources.chainFile);
  const strings = (go: string, before: string) => [...go.matchAll(new RegExp(before + GO_STRING, 'g'))].map((m) => m[1]);

  const failure = /^failed at position \d+: (\w+): (.+)$/.exec(line);
  if (failure) {
    if (!chainFile.includes('"failed at position %d: %s: %s\\n"')) return false;
    const kinds = strings(code(sources.verify), 'FailureKind = ');
    const found = [
      ...strings(code(sources.verify), '\\bfail\\(Failure\\w+, '),
      ...strings(code(sources.envelope), '\\bdetail: '),
    ].filter((format) => !/^%[sv]$/.test(format));
    if (kinds.includes(failure[1])) return found.some((format) => pattern(format).test(failure[2]));
    return (
      chainFile.includes(`"failed at position %d: ${failure[1]}: %s\\n"`) &&
      strings(chainFile, 'lineFailure\\{position, ').includes(failure[2])
    );
  }

  const column = /^(\w+) {2,}\S.*$/.exec(line);
  if (column) return chainFile.includes(`"%-18s%s\\n", "${column[1]}"`) && line.startsWith(column[1].padEnd(18)) && line[18] !== ' ';

  // A format that ends in an error's own text would let any line through.
  return strings(chainFile, 'Fprintf\\(std(?:out|err), ')
    .filter((format) => !/%v\\n$/.test(format) && !format.startsWith('%') && !format.startsWith('failed at position'))
    .some((format) => pattern(format).test(line));
}

/** The names in the `json` tags of a Go struct. */
function jsonMembers(go: string, struct: string): string[] {
  const body = new RegExp(`^type ${struct} struct \\{\\n([\\s\\S]*?)^\\}`, 'm').exec(go)?.[1];
  const names = [...(body ?? '').matchAll(/`json:"(\w+)/g)].map((m) => m[1]);
  if (names.length === 0) throw new Error(`no members read from struct ${struct}`);
  return names;
}

// ------------------------------------------------------------------ the page

interface Page {
  /** Command lines of the shell blocks, with continued lines joined. */
  shell: string[];
  /** Lines of the `text` blocks. */
  output: string[];
  /** Inline code spans outside the blocks. */
  spans: string[];
}

function parsePage(markdown: string): Page {
  const page: Page = { shell: [], output: [], spans: [] };
  let tag: string | null = null;
  let block: string[] = [];
  for (const raw of markdown.split('\n')) {
    const line = raw.replace(/^> ?/, '');
    const fence = /^```(\w*)$/.exec(line);
    if (fence && tag === null) {
      tag = fence[1];
      block = [];
    } else if (fence) {
      if (tag === 'bash') page.shell.push(...block.join('\n').replace(/\\\n\s*/g, ' ').split('\n').filter(Boolean));
      else if (tag === 'text') page.output.push(...block);
      else throw new Error(`a code block that is neither bash nor text: ${tag}`);
      tag = null;
    } else if (tag !== null) block.push(line);
    else page.spans.push(...[...line.matchAll(/`([^`]+)`/g)].map((m) => m[1]));
  }
  if (tag !== null) throw new Error('a code block is not closed');
  return page;
}

interface Shown {
  program: string;
  /** The words after the program: the command, the subcommand, flags and values. */
  words: string[];
}

function shownCommands(page: Page): Shown[] {
  const shown: Shown[] = [];
  for (const text of [...page.shell, ...page.spans.map((s) => (s.startsWith('chain ') ? `${PROGRAM} ${s}` : s))]) {
    for (const part of text.split(/[|;&]+/)) {
      const words = part.trim().split(/\s+/);
      const at = words.findIndex((word, i) => /^(?:\S*\/)?aim-[a-z-]+$/.test(word) && words[i - 1] !== '-o');
      if (at !== -1) shown.push({ program: words[at].split('/').pop()!, words: words.slice(at + 1) });
    }
  }
  return shown;
}

const flagsOf = (shown: Shown): string[] => shown.words.filter((w) => /^-/.test(w)).map((w) => w.split('=')[0]);

/** What the page shows that the command does not define, and what it defines that the page does not name. */
function commandDifferences(markdown: string, cli: Cli): string[] {
  const page = parsePage(markdown);
  const commands = shownCommands(page);
  const found: string[] = [];
  for (const shown of commands) {
    const { program, words } = shown;
    if (program !== PROGRAM) found.push(`unknown command: ${program}`);
    else if (words.length > 0 && words[0] !== 'chain') found.push(`unknown command: ${program} ${words[0]}`);
    else if (words.length > 1) {
      const flags = cli.get(words[1]);
      if (!flags) found.push(`unknown subcommand: chain ${words[1]}`);
      else found.push(...flagsOf(shown).filter((f) => !flags.has(f)).map((f) => `unknown flag: chain ${words[1]} ${f}`));
    }
  }
  // A long flag written on its own, in prose or in a block, belongs to some subcommand.
  const all = new Set([...cli.values()].flatMap((flags) => [...flags]));
  for (const [flag] of markdown.matchAll(/(?<![\w-])--[a-z][\w-]*/g)) if (!all.has(flag)) found.push(`unknown flag: ${flag}`);
  for (const name of ['export', 'verify']) {
    const named = new Set(commands.filter((c) => c.words[1] === name).flatMap(flagsOf));
    for (const flag of cli.get(name) ?? []) if (!named.has(flag)) found.push(`flag not named: chain ${name} ${flag}`);
  }
  return [...new Set(found)];
}

const shownRoutes = (markdown: string): string[] =>
  [...markdown.matchAll(/\/(?:api\/|\.well-known\/)[\w./:-]*\w/g)].map((m) => m[0]);

const unknownRoutes = (markdown: string, routes: Set<string>): string[] =>
  shownRoutes(markdown).filter((route) => !routes.has(route));

/** The first cells of the table whose header row starts with `header`, without code marks. */
function firstCells(markdown: string, header: string): string[] {
  const lines = markdown.split('\n');
  const head = lines.findIndex((line) => line.startsWith(`| ${header} |`));
  if (head === -1) throw new Error(`no table headed "${header}"`);
  const rows = lines.slice(head + 2);
  const end = rows.findIndex((line) => !line.startsWith('|'));
  return rows.slice(0, end === -1 ? undefined : end).map((row) => row.split('|')[1].trim().replace(/`/g, ''));
}

/** Whether the index links the page, outside HTML comments. */
const linksPage = (index: string): boolean =>
  index.replace(/<!--[\s\S]*?-->/g, '').includes('](./guides/verify-exported-chain.md)');

const cliOfTree = (): Cli => definedCli(read(COMMAND_GO), read(CHAIN_FILE_GO));
const printSources = () => ({ chainFile: read(CHAIN_FILE_GO), verify: read(VERIFY_GO), envelope: read(ENVELOPE_GO) });

describe('the guide on exporting a chain and verifying it with no database', () => {
  it('C1, C2: shows only commands, subcommands and flags the code defines, and names every flag of export and verify', () => {
    const cli = cliOfTree();
    expect([...cli.keys()]).toEqual(expect.arrayContaining(['export', 'verify']));
    expect(commandDifferences(read(PAGE), cli)).toEqual([]);
  });

  it('C3: shows only routes the server serves, the key set route among them', () => {
    expect(unknownRoutes(read(PAGE), getRoutes(read(SERVER_GO)))).toEqual([]);
    expect(shownRoutes(read(PAGE))).toContain(KEY_SET_ROUTE);
  });

  it('C4: quotes lines the code prints, for a pass and for a changed file', () => {
    const { output } = parsePage(read(PAGE));
    const sources = printSources();
    expect(output.filter((line) => !isPrinted(line, sources))).toEqual([]);
    expect(output.some((line) => line.startsWith('verified, '))).toBe(true);
    expect(output.some((line) => line.startsWith('failed at position '))).toBe(true);
  });

  it('C4: names the members of a line of the file, and only members the file and the key set have', () => {
    const line = jsonMembers(read(CHAIN_FILE_GO), 'chainLine');
    expect(firstCells(read(PAGE), 'Member')).toEqual(line);
    const keySet = [...jsonMembers(read(KEYS_GO), 'JWK'), ...jsonMembers(read(KEYS_GO), 'JWKSet')];
    const filters = parsePage(read(PAGE)).shell.flatMap((command) => /\bjq -r (.+)$/.exec(command)?.[1] ?? []);
    const members = filters.flatMap((filter) => [...filter.matchAll(/(?<![\w/])\.([a-zA-Z]+)/g)].map((m) => m[1]));
    expect(members).toEqual(expect.arrayContaining(['keys', 'purpose', 'kid', 'x', 'keyId']));
    expect(members.filter((name) => ![...line, ...keySet].includes(name))).toEqual([]);
    expect(read(KEYS_GO)).toMatch(/PurposeRecord SigningPurpose = "record"/);
  });

  it('C4: lists the exit codes the command has', () => {
    const codes = [...read(COMMAND_GO).matchAll(/^\texit[A-Z]\w+\s+= (\d+)$/gm)].map((m) => m[1]);
    expect(codes.length).toBeGreaterThan(0);
    expect(firstCells(read(PAGE), 'Code')).toEqual(codes);
  });

  it('C5: is linked from the documentation index', () => {
    expect(linksPage(read(INDEX))).toBe(true);
  });
});

describe('C6: a planted difference', () => {
  const page = read(PAGE);
  const plant = (text: string, from: string, to: string): string => {
    expect(text, from).toContain(from);
    return text.replace(from, () => to);
  };

  it('is reported for an unknown flag, in a command and in prose', () => {
    const cli = cliOfTree();
    const inCommand = plant(page, 'chain verify --in chain.jsonl', 'chain verify --strict --in chain.jsonl');
    expect(commandDifferences(inCommand, cli)).toEqual(['unknown flag: chain verify --strict', 'unknown flag: --strict']);
    expect(commandDifferences(`${page}\nAdd \`--strict\`.\n`, cli)).toEqual(['unknown flag: --strict']);
    // A flag of another subcommand is unknown where it is shown.
    const moved = plant(page, 'chain verify --in chain.jsonl', 'chain verify --out x --in chain.jsonl');
    expect(commandDifferences(moved, cli)).toEqual(['unknown flag: chain verify --out']);
  });

  it('is reported for an unknown command and subcommand', () => {
    const cli = cliOfTree();
    expect(commandDifferences(`${page}\n\`aim-breakglass chain repair\`\n`, cli)).toEqual(['unknown subcommand: chain repair']);
    expect(commandDifferences(`${page}\n\`chain repair\`\n`, cli)).toEqual(['unknown subcommand: chain repair']);
    expect(commandDifferences(`${page}\n\`aim-breakglass records\`\n`, cli)).toEqual(['unknown command: aim-breakglass records']);
    expect(commandDifferences(`${page}\n\`\`\`bash\n./aim-verify chain\n\`\`\`\n`, cli)).toEqual(['unknown command: aim-verify']);
  });

  it('is reported for a flag the code defines and the page does not name', () => {
    const flag = '\tpublicKey := fs.String("public-key"';
    const added = plant(read(CHAIN_FILE_GO), flag, `\tuntil := fs.Int64("until", 0, "")\n${flag}`);
    expect(commandDifferences(page, definedCli(read(COMMAND_GO), added))).toEqual(['flag not named: chain verify --until']);
    const without = page.replaceAll('--out', 'the file');
    expect(commandDifferences(without, cliOfTree())).toEqual(['flag not named: chain export --out']);
  });

  it('is reported for a route the server does not serve and for a missing link', () => {
    const routes = getRoutes(read(SERVER_GO));
    expect(unknownRoutes('`GET /.well-known/keys.json`, `/api/v1/admin/audit-logs/chain`.', routes)).toEqual([
      '/.well-known/keys.json',
      '/api/v1/admin/audit-logs/chain',
    ]);
    const index = read(INDEX);
    expect(linksPage(index.replaceAll('./guides/verify-exported-chain.md', './guides/other.md'))).toBe(false);
  });

  it('is reported for a line the code does not print', () => {
    const sources = printSources();
    const lines = [
      'verified, 3 records',
      'verified 3 records',
      'chain             a0aa5473',
      'failed at position 2: changed_record: the stored record hash is not the hash of the stored canonical bytes',
      'failed at position 2: modified_record: the record was changed',
      'failed at position 2: not_an_export_line: the line was changed',
      'aim-breakglass chain export: nothing to export',
    ];
    expect(lines.filter((line) => isPrinted(line, sources))).toEqual(['verified, 3 records']);
  });

  it('is not passed over when a source cannot be read', () => {
    expect(() => definedCli('package main', read(CHAIN_FILE_GO))).toThrow(/does not define aim-breakglass/);
    expect(() => definedCli(read(COMMAND_GO), 'package main')).toThrow(/no flag read for chain export/);
    expect(() => getRoutes('package main')).toThrow(/no route group v1/);
  });
});
