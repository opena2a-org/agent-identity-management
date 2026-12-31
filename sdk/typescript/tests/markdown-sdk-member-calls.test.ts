import { describe, it, expect, beforeAll } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { join, posix, relative } from 'path';
import * as ts from 'typescript';

/**
 * Every member the TypeScript and JavaScript code of the repository's Markdown
 * uses on a class it imports from the TypeScript SDK's package is a public
 * member that class has.
 *
 * tests/markdown-typescript-imports.test.ts holds the import line: the name is
 * one the package exports. A block can still import a real class and then call
 * a method the class does not have, and a reader who copies it meets a failure
 * on the first call. This test takes that next step. It reads the same pages,
 * the same code blocks and the same package entries; that test exports
 * nothing, and importing a test file would run its tests a second time, so the
 * reading is written out here.
 *
 * - Pages: every tracked file named .md, .markdown or .mdx (`git ls-files`).
 * - Blocks: fenced code blocks (``` or ~~~) whose tag is ts, typescript, tsx,
 *   js, javascript or mjs. Each is parsed with the TypeScript compiler, never
 *   run, and each is read on its own.
 * - Classes: the classes a block takes from the package's own name or one of
 *   its subpaths, by a named or a default import (renamed or not), by
 *   destructuring `require()` or `await import()`, or by reading the name off
 *   either (`const C = require(...).C`).
 * - Uses: `Class.member`, and `variable.member` where the block binds the
 *   variable with `new Class(...)`, in its declaration or in an assignment.
 *   `?.` and `!.` count as `.`. Names are resolved by the compiler, so a
 *   parameter or an inner variable of the same name is not mistaken for it.
 * - Members: the class is resolved from the entry's source under src/ with the
 *   compiler's checker and tsconfig.json's options. Inherited members count,
 *   those of Error, Object and (for a static use) Function too. A private or
 *   protected member does not count: a reader's code cannot use it.
 *
 * Limits. Only the first level of member access is read: of
 * `client.secrets.get()`, `secrets` is checked and `get` is not. Not followed:
 * - a value a call returns (`const agent = await client.registerAgent(...)`);
 * - destructuring (`const { verifyAction } = client`);
 * - a variable bound any other way: a parameter, a copy of another variable, a
 *   caught error narrowed with `instanceof`, a type annotation alone, or a
 *   variable the block also assigns something other than a `new` of that class;
 * - a variable or an import of an earlier block on the page: a block that
 *   imports nothing from the package is ignored;
 * - a class reached through the whole module (`import * as aim`, then
 *   `new aim.AIMClient()`), `obj['member']`, and names in type positions.
 * A name that the package does not export is the import test's finding, and is
 * passed over here.
 *
 * KNOWN_GAPS lists the uses whose member the class does not have. An unlisted
 * gap fails, and so does a listed gap that is no longer found, so the list only
 * shrinks. No Markdown and no SDK source is changed by this test.
 */

interface Use {
  /** Repository-relative path of the Markdown file. */
  file: string;
  /** 1-based line of the member's name in the Markdown file. */
  line: number;
  /** The class, by the name the package exports it under. */
  className: string;
  member: string;
  /** Whether the member is read off the class itself, not off an instance. */
  isStatic: boolean;
}

interface KnownGap extends Use {
  /** One sentence saying what is wrong. */
  why: string;
}

/**
 * The gaps to mend. When this test was added, every member the Markdown uses
 * on a class it imports in the same block was one the class has, so the list is
 * empty; the checker's own cases below show a gap being found, listed and
 * mended.
 */
const KNOWN_GAPS: readonly KnownGap[] = [];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');

const MARKDOWN_FILE = /\.(md|markdown|mdx)$/i;
const CODE_TAGS: ReadonlySet<string> = new Set(['ts', 'typescript', 'tsx', 'js', 'javascript', 'mjs']);

// --- The package: the classes each entry exports, and their members ---

interface SdkClass {
  /** The source file that declares the class, relative to the SDK folder. */
  source: string;
  /** Whether the class has a public member of that name, inherited ones included. */
  has(member: string, isStatic: boolean): boolean;
}

interface Surface {
  packageName: string;
  /** Keyed as "exports" keys it (`.`, `./arp`), then by exported name. */
  entries: ReadonlyMap<string, ReadonlyMap<string, SdkClass>>;
}

/** Every file an entry of "exports" points at, under any condition. */
function targetsOf(value: unknown): string[] {
  if (typeof value === 'string') return [value];
  if (value && typeof value === 'object') return Object.values(value).flatMap(targetsOf);
  return [];
}

/** tsup.config.ts's `entry` map: output name to source file. */
function readBuildEntries(): Map<string, string> {
  const path = join(SDK_ROOT, 'tsup.config.ts');
  const sf = ts.createSourceFile(path, readFileSync(path, 'utf8'), ts.ScriptTarget.Latest, true);
  const entries = new Map<string, string>();
  const visit = (node: ts.Node): void => {
    if (ts.isPropertyAssignment(node) && node.name.getText(sf) === 'entry') {
      if (!ts.isObjectLiteralExpression(node.initializer)) {
        throw new Error('tsup.config.ts: `entry` is not an object literal; extend this test to read its new form');
      }
      for (const property of node.initializer.properties) {
        if (
          !ts.isPropertyAssignment(property) ||
          !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) ||
          !ts.isStringLiteralLike(property.initializer)
        ) {
          throw new Error(`tsup.config.ts: cannot read the entry \`${property.getText(sf)}\``);
        }
        entries.set(property.name.text, property.initializer.text);
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  if (entries.size === 0) throw new Error('tsup.config.ts: no `entry` map found');
  return entries;
}

function isPublic(symbol: ts.Symbol): boolean {
  const hidden = ts.ModifierFlags.Private | ts.ModifierFlags.Protected;
  return !(symbol.declarations ?? []).some((d) => (ts.getCombinedModifierFlags(d) & hidden) !== 0);
}

function readSurface(): Surface {
  const pkg = JSON.parse(readFileSync(join(SDK_ROOT, 'package.json'), 'utf8')) as {
    name: string;
    exports: Record<string, unknown>;
  };
  const configPath = join(SDK_ROOT, 'tsconfig.json');
  const config = ts.readConfigFile(configPath, ts.sys.readFile);
  if (config.error) throw new Error(ts.flattenDiagnosticMessageText(config.error.messageText, '\n'));
  const options = ts.parseJsonConfigFileContent(config.config, ts.sys, SDK_ROOT, { noEmit: true }, configPath).options;

  const build = readBuildEntries();
  const sources = new Map<string, string>();
  for (const [key, value] of Object.entries(pkg.exports)) {
    const targets = targetsOf(value).map((t) => posix.normalize(t));
    // package.json is offered as it lies, and holds no class.
    if (targets.every((t) => t.endsWith('.json'))) continue;
    const found = new Set(targets.map((t) => build.get(t.replace(/^dist\//, '').replace(/\.d\.[cm]?ts$|\.[cm]?js$/, ''))));
    const [source] = [...found];
    if (found.size !== 1 || !source) {
      throw new Error(`"exports" ${key}: tsup.config.ts does not build its files (${targets.join(', ')}) from one source`);
    }
    sources.set(key, join(SDK_ROOT, source));
  }

  const program = ts.createProgram([...sources.values()], options);
  const checker = program.getTypeChecker();
  const entries = new Map<string, Map<string, SdkClass>>();
  for (const [key, source] of sources) {
    const sf = program.getSourceFile(source);
    const moduleSymbol = sf && checker.getSymbolAtLocation(sf);
    if (!moduleSymbol) throw new Error(`the compiler read no module from ${source}`);
    const classes = new Map<string, SdkClass>();
    for (const symbol of checker.getExportsOfModule(moduleSymbol)) {
      const target = symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
      const declaration = target.declarations?.find(ts.isClassDeclaration);
      if (!declaration) continue;
      const instanceType = checker.getDeclaredTypeOfSymbol(target);
      const staticType = checker.getTypeOfSymbolAtLocation(target, declaration);
      classes.set(symbol.name, {
        source: relative(SDK_ROOT, declaration.getSourceFile().fileName).split('\\').join('/'),
        has: (member, isStatic) => {
          const property = checker.getPropertyOfType(isStatic ? staticType : instanceType, member);
          return property !== undefined && isPublic(property);
        },
      });
    }
    entries.set(key, classes);
  }
  return { packageName: pkg.name, entries };
}

// --- The Markdown: its code blocks and the members they use ---

interface CodeBlock {
  tag: string;
  /** 1-based line of the block's first code line in the Markdown file. */
  firstLine: number;
  code: string;
}

/**
 * The fenced code blocks of `markdown` whose tag is one of CODE_TAGS. A fence
 * inside a list item or a block quote is read with its indentation or quote
 * marks removed, as the block renders.
 */
function codeBlocks(markdown: string): CodeBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: CodeBlock[] = [];
  const unquote = (line: string) => line.replace(/^\s*(?:>\s?)+/, '');
  for (let i = 0; i < lines.length; i++) {
    const quoted = /^\s*>/.test(lines[i]);
    const read = (line: string) => (quoted ? unquote(line) : line);
    const fence = read(lines[i]).match(/^(\s*)(`{3,}|~{3,})\s*([^\s`{,:]*)(.*)$/);
    // A backtick fence's info string holds no backtick: ```code``` on one line is inline code.
    if (!fence || (fence[2][0] === '`' && fence[4].includes('`'))) continue;
    const [, indent, marks, tag] = fence;
    const start = i + 1;
    // A fence left open runs to the end of the document.
    for (i = start; i < lines.length; i++) {
      const end = read(lines[i]).match(/^\s*(`{3,}|~{3,})\s*$/);
      if (end && end[1][0] === marks[0] && end[1].length >= marks.length) break;
    }
    if (!CODE_TAGS.has(tag.toLowerCase())) continue;
    const code = lines
      .slice(start, i)
      .map(read)
      .map((l) => (l.slice(0, indent.length).trim() === '' ? l.slice(indent.length) : l))
      .join('\n');
    blocks.push({ tag: tag.toLowerCase(), firstLine: start + 1, code });
  }
  return blocks;
}

/** One block as a module of its own: its syntax tree, and a checker that resolves its names. */
function parseBlock(block: CodeBlock): { sf: ts.SourceFile; checker: ts.TypeChecker } {
  const extension = block.tag === 'tsx' ? 'tsx' : block.tag === 'ts' || block.tag === 'typescript' ? 'ts' : 'jsx';
  const name = `/block.${extension}`;
  const sf = ts.createSourceFile(name, block.code, ts.ScriptTarget.Latest, true);
  const options: ts.CompilerOptions = {
    allowJs: true,
    jsx: ts.JsxEmit.Preserve,
    moduleDetection: ts.ModuleDetectionKind.Force,
    noLib: true,
    noResolve: true,
    target: ts.ScriptTarget.ESNext,
    types: [],
  };
  const host: ts.CompilerHost = {
    fileExists: (path) => path === name,
    getCanonicalFileName: (path) => path,
    getCurrentDirectory: () => '/',
    getDefaultLibFileName: () => '/lib.d.ts',
    getNewLine: () => '\n',
    getSourceFile: (path) => (path === name ? sf : undefined),
    readFile: () => undefined,
    useCaseSensitiveFileNames: () => true,
    writeFile: () => undefined,
  };
  return { sf, checker: ts.createProgram([name], options, host).getTypeChecker() };
}

/** `node` without the parentheses, `!`, `as`, `satisfies` and `<T>` around it, which leave its value alone. */
function bare(node: ts.Expression): ts.Expression {
  let inner = node;
  while (
    ts.isParenthesizedExpression(inner) ||
    ts.isNonNullExpression(inner) ||
    ts.isAsExpression(inner) ||
    ts.isSatisfiesExpression(inner) ||
    ts.isTypeAssertionExpression(inner)
  ) {
    inner = inner.expression;
  }
  return inner;
}

/** The specifier of a `require('x')` or `await import('x')`, or null for any other expression. */
function moduleTaken(node: ts.Expression): string | null {
  let call = bare(node);
  const awaited = ts.isAwaitExpression(call);
  if (ts.isAwaitExpression(call)) call = bare(call.expression);
  if (!ts.isCallExpression(call) || call.arguments.length === 0 || !ts.isStringLiteralLike(call.arguments[0])) return null;
  const loads = awaited
    ? call.expression.kind === ts.SyntaxKind.ImportKeyword
    : ts.isIdentifier(call.expression) && call.expression.text === 'require';
  return loads ? call.arguments[0].text : null;
}

/** What a declaration takes from a module: the specifier and the exported name, or null. */
function exportTaken(declaration: ts.Declaration): { specifier: string; name: string } | null {
  const from = (specifier: ts.Expression, name: string) =>
    ts.isStringLiteral(specifier) ? { specifier: specifier.text, name } : null;
  if (ts.isImportSpecifier(declaration)) {
    return from(declaration.parent.parent.parent.moduleSpecifier, (declaration.propertyName ?? declaration.name).text);
  }
  if (ts.isImportClause(declaration)) return from(declaration.parent.moduleSpecifier, 'default');
  if (ts.isBindingElement(declaration)) {
    // const { C, D: renamed } = require('x')
    const holder = declaration.parent.parent;
    const key = declaration.propertyName ?? declaration.name;
    if (declaration.dotDotDotToken || !ts.isVariableDeclaration(holder) || !holder.initializer) return null;
    if (!ts.isIdentifier(key) && !ts.isStringLiteralLike(key)) return null;
    const specifier = moduleTaken(holder.initializer);
    return specifier === null ? null : { specifier, name: key.text };
  }
  if (ts.isVariableDeclaration(declaration) && declaration.initializer) {
    // const C = require('x').C
    const value = bare(declaration.initializer);
    const specifier = ts.isPropertyAccessExpression(value) ? moduleTaken(value.expression) : null;
    return specifier === null ? null : { specifier, name: (value as ts.PropertyAccessExpression).name.text };
  }
  return null;
}

interface ClassUse extends Use {
  sdkClass: SdkClass;
}

/** Every member one Markdown document uses on a class of the package, in the document's order. */
function memberUses(file: string, markdown: string, surface: Surface): ClassUse[] {
  const uses: ClassUse[] = [];
  for (const block of codeBlocks(markdown)) {
    // Spares a compile: a block that takes a class of the package writes the package's name.
    if (!block.code.includes(surface.packageName)) continue;
    const { sf, checker } = parseBlock(block);
    type Named = { className: string; sdkClass: SdkClass };

    /** The class of the package `node` names, or null. */
    const classNamed = (node: ts.Expression): Named | null => {
      const name = bare(node);
      const declaration = ts.isIdentifier(name) ? checker.getSymbolAtLocation(name)?.declarations?.[0] : undefined;
      const taken = declaration ? exportTaken(declaration) : null;
      if (!taken) return null;
      const { packageName, entries } = surface;
      if (taken.specifier !== packageName && !taken.specifier.startsWith(`${packageName}/`)) return null;
      const sdkClass = entries.get(`.${taken.specifier.slice(packageName.length)}`)?.get(taken.name);
      return sdkClass ? { className: taken.name, sdkClass } : null;
    };

    // Each variable the block binds, with the class it is a `new` of; null once it is bound to anything else.
    const instances = new Map<ts.Symbol, Named | null>();
    const bind = (name: ts.Node, value: ts.Expression) => {
      const symbol = checker.getSymbolAtLocation(name);
      if (!symbol) return;
      const created = bare(value);
      const named = ts.isNewExpression(created) ? classNamed(created.expression) : null;
      const earlier = instances.get(symbol);
      const agrees = earlier === undefined || earlier?.sdkClass === named?.sdkClass;
      instances.set(symbol, agrees ? named : null);
    };
    const findBindings = (node: ts.Node): void => {
      if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
        bind(node.name, node.initializer);
      } else if (
        ts.isBinaryExpression(node) &&
        node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
        node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
        ts.isIdentifier(bare(node.left))
      ) {
        bind(bare(node.left), node.right);
      }
      ts.forEachChild(node, findBindings);
    };
    findBindings(sf);

    const findUses = (node: ts.Node): void => {
      ts.forEachChild(node, findUses);
      if (!ts.isPropertyAccessExpression(node)) return;
      const object = bare(node.expression);
      if (!ts.isIdentifier(object)) return;
      const symbol = checker.getSymbolAtLocation(object);
      const instance = symbol && instances.get(symbol);
      const named = instance ?? classNamed(object);
      // `client.` at the end of a cut-off line parses as a use of an empty name.
      if (!named || node.name.text === '') return;
      uses.push({
        file,
        line: block.firstLine + sf.getLineAndCharacterOfPosition(node.name.getStart(sf)).line,
        className: named.className,
        member: node.name.text,
        isStatic: !instance,
        sdkClass: named.sdkClass,
      });
    };
    findUses(sf);
  }
  return uses.sort((a, b) => a.line - b.line);
}

function gapsOf(uses: readonly ClassUse[]): ClassUse[] {
  return uses.filter((use) => !use.sdkClass.has(use.member, use.isStatic));
}

function useKey(use: Use): string {
  return `${use.file}:${use.line} ${use.className}${use.isStatic ? '.' : '#'}${use.member}`;
}

function describeGap(gap: ClassUse): string {
  const kind = gap.isStatic ? 'static' : 'instance';
  return `${useKey(gap)}: ${gap.className} (${gap.sdkClass.source}) has no public ${kind} member ${gap.member}`;
}

/** The gaps a list does not name, and the list's entries that are no longer found. */
function compareWithList(gaps: readonly ClassUse[], list: readonly KnownGap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(useKey));
  const found = new Set(gaps.map(useKey));
  return {
    unlisted: gaps.filter((g) => !listed.has(useKey(g))).map(describeGap),
    mended: list.map(useKey).filter((key) => !found.has(key)),
  };
}

/** Every Markdown file git tracks, repository-relative, sorted. */
function trackedMarkdown(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => MARKDOWN_FILE.test(p))
    .sort();
}

let surface: Surface;

beforeAll(() => {
  surface = readSurface();
}, 120_000);

describe('the classes as this test reads them', () => {
  it('finds the classes of the root and the arp entries, each declared under src/', () => {
    const root = surface.entries.get('.')!;
    expect(root.get('AIMClient')?.source).toBe('src/client/AIMClient.ts');
    expect(surface.entries.get('./arp')!.get('EventEngine')?.source).toBe('src/arp/engine/event-engine.ts');
    for (const classes of surface.entries.values()) {
      for (const [name, sdkClass] of classes) expect(sdkClass.source, name).toMatch(/^src\//);
    }
    // An enum and a function are exported, and are not classes.
    expect(root.has('AgentType')).toBe(false);
    expect(root.has('generateKeyPair')).toBe(false);
  });

  it('counts public and inherited members, and tells static from instance ones', () => {
    const client = surface.entries.get('.')!.get('AIMClient')!;
    expect(client.has('verifyAction', false)).toBe(true);
    expect(client.has('verifyAction', true)).toBe(false);
    expect(client.has('secrets', false), 'a getter').toBe(true);
    expect(client.has('toString', false), 'from Object').toBe(true);
    expect(client.has('name', true), 'from Function').toBe(true);
    expect(client.has('log', false), 'a private method').toBe(false);
    expect(client.has('noSuchMember', false)).toBe(false);

    const denied = surface.entries.get('.')!.get('ActionDeniedError')!;
    expect(denied.has('trustScore', false), 'its own').toBe(true);
    expect(denied.has('statusCode', false), 'from AIMError').toBe(true);
    expect(denied.has('message', false), 'from Error').toBe(true);

    const detector = surface.entries.get('./arp')!.get('AnomalyDetector')!;
    expect(detector.has('load', true)).toBe(true);
    expect(detector.has('load', false)).toBe(false);
  });
});

describe('the member checker', () => {
  const md = (code: string[], tag = 'typescript') =>
    ['# Title', '', 'Some prose.', '', `\`\`\`${tag}`, ...code, '```', ''].join('\n');
  const uses = (doc: string) => memberUses('made-up.md', doc, surface);
  const shown = (list: readonly Use[]) => list.map((u) => useKey(u).replace('made-up.md:', ''));

  it('reports a call of a member the class lacks, with its file, line, class and member', () => {
    const doc = md([
      `import { AIMClient } from '${surface.packageName}';`,
      '',
      'const client = new AIMClient({});',
      "await client.noSuchMethod({ action: 'file:read' });",
    ]);
    expect(gapsOf(uses(doc)).map(describeGap)).toEqual([
      'made-up.md:9 AIMClient#noSuchMethod: AIMClient (src/client/AIMClient.ts) has no public instance member noSuchMethod',
    ]);
  });

  it('checks a call of a member the class has, and does not report it', () => {
    const doc = md([
      `import { AIMClient } from '${surface.packageName}';`,
      'const client = new AIMClient({});',
      "await client.verifyAction({ action: 'file:read' });",
    ]);
    expect(shown(uses(doc))).toEqual(['8 AIMClient#verifyAction']);
    expect(gapsOf(uses(doc))).toEqual([]);
  });

  it('ignores a block that imports nothing from the SDK, even after one that does', () => {
    const own = ['class AIMClient {}', 'const client = new AIMClient();', 'client.noSuchMethod();', 'AIMClient.noSuchStatic;'];
    const other = [`import { AIMClient } from 'some-other-package';`, ...own.slice(1)];
    const lookalike = [`import { AIMClient } from '${surface.packageName}-extra';`, ...own.slice(1)];
    const first = [`import { AIMClient } from '${surface.packageName}';`, 'const client = new AIMClient({});'];
    expect(uses(md(own) + md(other) + md(lookalike))).toEqual([]);
    expect(uses(md(first) + md(['client.noSuchMethod();']))).toEqual([]);
  });

  it('checks static uses against the class itself, and private members as lacking', () => {
    const doc = md([
      `import { AIMClient } from '${surface.packageName}';`,
      `import { AnomalyDetector } from '${surface.packageName}/arp';`,
      "AnomalyDetector.load('.');",
      'AnomalyDetector.noSuchStatic();',
      'AIMClient.verifyAction({});',
      'const client = new AIMClient({});',
      "client.log('x');",
    ]);
    expect(uses(doc)).toHaveLength(4);
    expect(shown(gapsOf(uses(doc)))).toEqual(['9 AnomalyDetector.noSuchStatic', '10 AIMClient.verifyAction', '12 AIMClient#log']);
  });

  it('follows a renamed import, a require, an awaited import and an assignment', () => {
    const doc =
      md([
        `import { AIMClient as Client } from '${surface.packageName}';`,
        'let client: Client;',
        'client = new Client({}) as Client;',
        'client',
        '  .noSuchA();',
        'client?.noSuchB;',
        'client!.noSuchC;',
        'function later() { return client.noSuchD; }',
      ]) +
      md(
        [
          `const { AIMClient, A2AClient: Peer } = require('${surface.packageName}');`,
          `const { EventEngine } = await import('${surface.packageName}/arp');`,
          `const Direct = require('${surface.packageName}').AIMClient;`,
          'new AIMClient({}).notBoundToAVariable();',
          'const a = new AIMClient({}), b = new EventEngine({}), c = new Direct({});',
          'a.noSuchE(); b.noSuchF(); c.noSuchG(); Peer.noSuchH;',
        ],
        'js'
      );
    expect(shown(gapsOf(uses(doc)))).toEqual([
      '10 AIMClient#noSuchA',
      '11 AIMClient#noSuchB',
      '12 AIMClient#noSuchC',
      '13 AIMClient#noSuchD',
      '25 AIMClient#noSuchE',
      '25 EventEngine#noSuchF',
      '25 AIMClient#noSuchG',
      '25 A2AClient.noSuchH',
    ]);
  });

  it('reads only the first level, and no variable bound another way or of the same name elsewhere', () => {
    const doc = md([
      `import { AIMClient, AgentType } from '${surface.packageName}';`,
      'const client = new AIMClient({});',
      'client.secrets.noSuchMember();',
      'const agent = await client.registerAgent({});',
      'agent.noSuchMember; AgentType.NO_SUCH;',
      'const { noSuchMember } = client;',
      'const copy = client; copy.noSuchMember;',
      'function use(client: any) { client.noSuchMember; }',
      'let either = new AIMClient({}); either = other(); either.noSuchMember;',
      '// client.noSuchMember()',
      'const text = "client.noSuchMember()"; other.client.noSuchMember;',
    ]);
    expect(shown(uses(doc))).toEqual(['8 AIMClient#secrets', '9 AIMClient#registerAgent']);
    expect(gapsOf(uses(doc))).toEqual([]);
  });

  it('reads each of the six tags and no other, and fences in a list item, a block quote and left open', () => {
    const code = [`import { AIMClient } from '${surface.packageName}';`, 'AIMClient.noSuch;'];
    for (const tag of ['ts', 'typescript', 'tsx', 'js', 'javascript', 'mjs', 'TypeScript', 'ts title="a.ts"']) {
      expect(shown(gapsOf(uses(md(code, tag)))), tag).toEqual(['7 AIMClient.noSuch']);
    }
    for (const tag of ['', 'text', 'json', 'python', 'diff']) expect(uses(md(code, tag)), tag).toEqual([]);

    const placed = [
      '- an item',
      '  ```ts',
      ...code.map((l) => `  ${l}`),
      '  ```',
      '> ~~~js',
      ...code.map((l) => `> ${l}`),
      '> ~~~',
      '````ts',
      ...code,
    ].join('\n');
    expect(shown(gapsOf(uses(placed)))).toEqual(['4 AIMClient.noSuch', '8 AIMClient.noSuch', '12 AIMClient.noSuch']);
  });

  it('allows a listed gap, and reports an unlisted gap and a listed gap that is no longer found', () => {
    const doc = md([
      `import { AIMClient } from '${surface.packageName}';`,
      'const client = new AIMClient({});',
      'client.noSuchListed();',
      'client.noSuchUnlisted();',
      'client.verifyAction({});',
    ]);
    const entry = { file: 'made-up.md', className: 'AIMClient', isStatic: false };
    const list: KnownGap[] = [
      { ...entry, line: 8, member: 'noSuchListed', why: 'Listed and still a gap.' },
      { ...entry, line: 10, member: 'verifyAction', why: 'Listed, but the class has it.' },
      { ...entry, line: 20, member: 'noSuchUnlisted', why: 'Listed on another line.' },
    ];
    expect(compareWithList(gapsOf(uses(doc)), list)).toEqual({
      unlisted: [
        'made-up.md:9 AIMClient#noSuchUnlisted: AIMClient (src/client/AIMClient.ts) has no public instance member noSuchUnlisted',
      ],
      mended: ['made-up.md:10 AIMClient#verifyAction', 'made-up.md:20 AIMClient#noSuchUnlisted'],
    });
  });
});

describe("the repository's Markdown uses only members the TypeScript SDK's classes have", () => {
  let files = 0;
  const uses: ClassUse[] = [];
  let gaps: ClassUse[] = [];

  beforeAll(() => {
    for (const file of trackedMarkdown()) {
      const path = join(REPO_ROOT, file);
      // A tracked file removed from the working tree, or a link to a folder, has no text to read.
      if (!existsSync(path) || !statSync(path).isFile()) continue;
      files += 1;
      uses.push(...memberUses(file, readFileSync(path, 'utf8'), surface));
    }
    gaps = gapsOf(uses);
  }, 120_000);

  it('checks at least one member use: it does not pass empty', () => {
    console.log(
      `markdown files read: ${files}; member uses checked: ${uses.length} ` +
        `(${uses.map(useKey).join(', ')}); gaps: ${gaps.length}`
    );
    expect(files).toBeGreaterThan(0);
    expect(uses.length).toBeGreaterThan(0);
  });

  it('has no gap beyond KNOWN_GAPS', () => {
    expect(compareWithList(gaps, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only gaps that are still found, each with a sentence saying what is wrong', () => {
    const { mended } = compareWithList(gaps, KNOWN_GAPS);
    expect(mended, 'these gaps are no longer found: remove them from KNOWN_GAPS').toEqual([]);
    for (const gap of KNOWN_GAPS) expect(gap.why.trim().length, useKey(gap)).toBeGreaterThan(0);
  });
});
