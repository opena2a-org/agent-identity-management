import { describe, it, expect, beforeAll } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { join, posix, relative } from 'path';
import * as ts from 'typescript';

/**
 * Every name the TypeScript and JavaScript code of the repository's Markdown
 * imports from the TypeScript SDK's package is one the package exports.
 *
 * A reader copies a block out of a page and compiles it. A block that imports
 * a name the package does not export stops on its import line.
 * tests/docs-typescript-imports.test.ts asks this of README.md and of the
 * Markdown under docs/, examples/, sdk/ and infrastructure/. This test asks it
 * of every Markdown file git tracks, wherever it lies: the other root pages
 * (CONTRIBUTING.md, SECURITY.md, llm-instructions.md and the rest), scripts/,
 * tests/ and apps/ as well. That test exports nothing, and importing a test
 * file would run its tests a second time, so the method is written out here.
 *
 * - Pages: every tracked file named .md, .markdown or .mdx (`git ls-files`),
 *   so installed packages and build output, which are not tracked, are never
 *   read. A page left out is named in LEFT_OUT with the reason.
 * - Blocks: fenced code blocks (``` or ~~~) whose tag is ts, typescript, tsx,
 *   js, javascript or mjs. A fence inside a list item or a block quote is
 *   read with its indentation or quote marks removed, as the block renders.
 * - Imports: each block is parsed with the TypeScript compiler, never run. An
 *   import is a static `import`, an `export ... from`, an `import x =
 *   require()`, a `require()` call, a dynamic `import()` or an `import()` type
 *   of the package's own name or of the name followed by a subpath. The
 *   package's name and its entries are read from package.json ("name" and
 *   "exports"). Any other package, another OpenA2A package included, is not
 *   read.
 * - Names: a named import, a name destructured from `require()` or `await
 *   import()`, a property read off either, and `default` for a default
 *   import. `import * as x`, `const x = require()` and an import for its side
 *   effects take the whole module and are not judged name by name; their
 *   subpath still is.
 * - Exports: for each entry of "exports", the source file it is built from is
 *   found through tsup.config.ts (the `entry` key whose output the entry's
 *   targets name), and its exports are read with the TypeScript compiler's
 *   checker under tsconfig.json's options. `export *` is followed and an
 *   interface or a type alias counts, which the keys of the loaded module
 *   would not show. The module is never loaded.
 *
 * A gap is a name the entry does not export, a default import of an entry
 * with no default export, or a subpath "exports" does not offer. KNOWN_GAPS
 * lists the gaps found when this test was added. An unlisted gap fails, and
 * so does a listed gap that is no longer found, so the list only shrinks. No
 * Markdown and no SDK source is changed by this test.
 */

interface KnownGap {
  /** Repository-relative path of the Markdown file. */
  file: string;
  /** 1-based line of the imported name in the Markdown file. */
  line: number;
  /** The imported name; `default` for a default import; `*` when the whole module is taken. */
  name: string;
  /** The specifier the block imports from. */
  from: string;
  /** One sentence saying what is wrong. */
  why: string;
}

/**
 * The gaps to mend. When this test was added every import of the package in
 * the tracked Markdown named an export of an entry package.json offers, so the
 * list is empty; the checker's own cases below show a gap being found, listed
 * and mended.
 */
const KNOWN_GAPS: readonly KnownGap[] = [];

/**
 * Markdown files this test does not read, each with the reason. None is left
 * out: sdk/typescript/CHANGELOG.md and the root CHANGELOG.md are read too,
 * since no block of theirs imports a name an earlier version had and this one
 * lacks.
 */
const LEFT_OUT: Readonly<Record<string, string>> = {};

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');

const MARKDOWN_FILE = /\.(md|markdown|mdx)$/i;
const CODE_TAGS: ReadonlySet<string> = new Set(['ts', 'typescript', 'tsx', 'js', 'javascript', 'mjs']);

// --- The package: its name, its entries and what each entry exports ---

interface EntrySurface {
  /** The source file the entry is built from, relative to the SDK folder. */
  source: string;
  /** Every exported name, types and interfaces included; `default` for a default export. */
  names: ReadonlySet<string>;
  /** The exported names that are types only: no value exists under them at run time. */
  typeOnly: ReadonlySet<string>;
}

interface Surface {
  packageName: string;
  /** Keyed as "exports" keys it: `.`, `./arp`. */
  entries: ReadonlyMap<string, EntrySurface>;
}

/** "exports" as `{ subpath: target }`, for the string, the conditions and the subpath forms. */
function exportsMap(exportsField: unknown): Record<string, unknown> {
  if (typeof exportsField === 'string' || Array.isArray(exportsField)) return { '.': exportsField };
  if (exportsField && typeof exportsField === 'object') {
    const keys = Object.keys(exportsField);
    if (keys.length > 0 && keys.every((k) => k.startsWith('.'))) return exportsField as Record<string, unknown>;
    return { '.': exportsField };
  }
  return {};
}

/** Every file an entry's value points at, under any condition. */
function targetsOf(value: unknown): string[] {
  if (typeof value === 'string') return [value];
  if (Array.isArray(value)) return value.flatMap(targetsOf);
  if (value && typeof value === 'object') return Object.values(value).flatMap(targetsOf);
  return [];
}

function propertyKey(name: ts.PropertyName): string | null {
  return ts.isIdentifier(name) || ts.isStringLiteralLike(name) ? name.text : null;
}

/** tsup.config.ts's `entry` map (output name to source file) and its output folder. */
function readBuildEntries(): { outDir: string; entries: Map<string, string> } {
  const path = join(SDK_ROOT, 'tsup.config.ts');
  const sf = ts.createSourceFile(path, readFileSync(path, 'utf8'), ts.ScriptTarget.Latest, true);
  let outDir = 'dist';
  const entries = new Map<string, string>();
  const visit = (node: ts.Node): void => {
    if (ts.isPropertyAssignment(node)) {
      const key = propertyKey(node.name);
      if (key === 'entry') {
        if (!ts.isObjectLiteralExpression(node.initializer)) {
          throw new Error('tsup.config.ts: `entry` is not an object literal; extend this test to read its new form');
        }
        for (const property of node.initializer.properties) {
          const name = ts.isPropertyAssignment(property) ? propertyKey(property.name) : null;
          if (!ts.isPropertyAssignment(property) || name === null || !ts.isStringLiteralLike(property.initializer)) {
            throw new Error(`tsup.config.ts: cannot read the entry \`${property.getText(sf)}\``);
          }
          entries.set(name, property.initializer.text);
        }
      } else if (key === 'outDir' && ts.isStringLiteralLike(node.initializer)) {
        outDir = node.initializer.text;
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  if (entries.size === 0) throw new Error('tsup.config.ts: no `entry` map found');
  return { outDir: posix.normalize(outDir), entries };
}

/** The file one entry of "exports" is built from: absolute path, a .json file for a JSON entry. */
function sourceOfEntry(
  key: string,
  value: unknown,
  build: { outDir: string; entries: Map<string, string> }
): string {
  const targets = targetsOf(value).map((t) => posix.normalize(t));
  if (targets.length === 0) throw new Error(`"exports" ${key} names no file`);
  const sources = new Set<string>();
  for (const target of targets) {
    if (target.startsWith(`${build.outDir}/`)) {
      const output = target.slice(build.outDir.length + 1).replace(/\.d\.[cm]?ts$|\.[cm]?js$/, '');
      const source = build.entries.get(output);
      if (!source) throw new Error(`"exports" ${key} -> ${target}: tsup.config.ts builds no entry named ${output}`);
      sources.add(join(SDK_ROOT, source));
    } else {
      // Not built: the file itself is what the entry serves (package.json).
      sources.add(join(SDK_ROOT, target));
    }
  }
  if (sources.size !== 1) {
    throw new Error(`"exports" ${key}: its conditions are built from different sources (${[...sources].join(', ')})`);
  }
  const [source] = [...sources];
  if (!existsSync(source)) throw new Error(`"exports" ${key}: its source ${source} does not exist`);
  return source;
}

function readSurface(): Surface {
  const pkg = JSON.parse(readFileSync(join(SDK_ROOT, 'package.json'), 'utf8')) as { name: string; exports: unknown };
  const configPath = join(SDK_ROOT, 'tsconfig.json');
  const config = ts.readConfigFile(configPath, ts.sys.readFile);
  if (config.error) throw new Error(ts.flattenDiagnosticMessageText(config.error.messageText, '\n'));
  const options = ts.parseJsonConfigFileContent(config.config, ts.sys, SDK_ROOT, { noEmit: true }, configPath).options;

  const build = readBuildEntries();
  const sources = new Map<string, string>();
  for (const [key, value] of Object.entries(exportsMap(pkg.exports))) {
    if (key.includes('*')) throw new Error(`"exports" pattern ${key} is not read by this test; extend it`);
    sources.set(key, sourceOfEntry(key, value, build));
  }

  const program = ts.createProgram(
    [...sources.values()].filter((s) => !s.endsWith('.json')),
    options
  );
  const checker = program.getTypeChecker();
  const entries = new Map<string, EntrySurface>();
  for (const [key, source] of sources) {
    const shown = relative(SDK_ROOT, source).split('\\').join('/');
    if (source.endsWith('.json')) {
      // A JSON entry: the object is the default export, and `require()` hands out its keys.
      const json = JSON.parse(readFileSync(source, 'utf8')) as Record<string, unknown>;
      entries.set(key, { source: shown, names: new Set(['default', ...Object.keys(json)]), typeOnly: new Set() });
      continue;
    }
    const sf = program.getSourceFile(source);
    const moduleSymbol = sf && checker.getSymbolAtLocation(sf);
    if (!moduleSymbol) throw new Error(`the compiler read no module from ${source}`);
    const names = new Set<string>();
    const typeOnly = new Set<string>();
    for (const symbol of checker.getExportsOfModule(moduleSymbol)) {
      names.add(symbol.name);
      const target = symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
      if ((target.flags & ts.SymbolFlags.Type) !== 0 && (target.flags & ts.SymbolFlags.Value) === 0) {
        typeOnly.add(symbol.name);
      }
    }
    entries.set(key, { source: shown, names, typeOnly });
  }
  return { packageName: pkg.name, entries };
}

// --- The Markdown: its code blocks and their imports of the package ---

interface CodeBlock {
  tag: string;
  /** 1-based line of the block's first code line in the Markdown file. */
  firstLine: number;
  code: string;
}

/** The fenced code blocks of `markdown` whose tag is one of CODE_TAGS. */
function codeBlocks(markdown: string): CodeBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: CodeBlock[] = [];
  let open: { char: string; length: number; quoted: boolean; indent: number; tag: string; start: number } | null = null;
  /** A line without the block quote marks it stands behind. */
  const unquote = (line: string) => line.replace(/^\s*(?:>\s?)+/, '');
  const close = (end: number) => {
    if (open && CODE_TAGS.has(open.tag)) {
      const { quoted, indent } = open;
      const code = lines
        .slice(open.start + 1, end)
        .map((l) => (quoted ? unquote(l) : l))
        .map((l) => (l.slice(0, indent).trim() === '' ? l.slice(indent) : l))
        .join('\n');
      blocks.push({ tag: open.tag, firstLine: open.start + 2, code });
    }
    open = null;
  };
  for (let i = 0; i < lines.length; i++) {
    const current: { char: string; length: number; quoted: boolean } | null = open;
    if (current) {
      const line = current.quoted ? unquote(lines[i]) : lines[i];
      const end = line.match(/^\s*(`{3,}|~{3,})\s*$/);
      if (end && end[1][0] === current.char && end[1].length >= current.length) close(i);
      continue;
    }
    const quoted = /^\s*>/.test(lines[i]);
    const line = quoted ? unquote(lines[i]) : lines[i];
    const fence = line.match(/^(\s*)(`{3,}|~{3,})\s*([^\s`{,:]*)(.*)$/);
    // A backtick fence's info string holds no backtick: ```code``` on one line is inline code.
    if (!fence || (fence[2][0] === '`' && fence[4].includes('`'))) continue;
    open = {
      char: fence[2][0],
      length: fence[2].length,
      quoted,
      indent: fence[1].length,
      tag: fence[3].toLowerCase(),
      start: i,
    };
  }
  // A fence left open runs to the end of the document.
  if (open) close(lines.length);
  return blocks;
}

/** The entry a specifier names within the package (`.`, `./arp`), or null when it names another package. */
function entryOf(specifier: string, packageName: string): string | null {
  if (specifier === packageName) return '.';
  if (specifier.startsWith(`${packageName}/`)) return `.${specifier.slice(packageName.length)}`;
  return null;
}

interface TakenName {
  /** The exported name asked for; `default` for a default import. */
  name: string;
  /** 1-based line in the Markdown file. */
  line: number;
}

/** One import of the package by a code block. */
interface SdkImport {
  file: string;
  /** 1-based line in the Markdown file where the import begins. */
  line: number;
  specifier: string;
  entry: string;
  /** The names it takes; empty when it takes the whole module (a namespace import, a bare require). */
  names: TakenName[];
}

interface Gap {
  file: string;
  line: number;
  name: string;
  from: string;
  problem: string;
}

/** Every import of the package in one Markdown document, and how many blocks were read for it. */
function sdkImports(file: string, markdown: string, packageName: string): { blocks: number; imports: SdkImport[] } {
  const imports: SdkImport[] = [];
  const blocks = codeBlocks(markdown);
  for (const block of blocks) {
    const typed = block.tag === 'ts' || block.tag === 'typescript' || block.tag === 'tsx';
    const kind = block.tag === 'tsx' ? ts.ScriptKind.TSX : typed ? ts.ScriptKind.TS : ts.ScriptKind.JSX;
    const sf = ts.createSourceFile(`block.${block.tag}`, block.code, ts.ScriptTarget.Latest, true, kind);
    const lineOf = (node: ts.Node) => block.firstLine + sf.getLineAndCharacterOfPosition(node.getStart(sf)).line;
    const add = (node: ts.Node, specifier: string, taken: { name: string; at: ts.Node }[]) => {
      const entry = entryOf(specifier, packageName);
      if (entry === null) return;
      imports.push({
        file,
        line: lineOf(node),
        specifier,
        entry,
        names: taken.map((t) => ({ name: t.name, line: lineOf(t.at) })),
      });
    };
    /** The names a binding pattern takes from the object it destructures. */
    const destructured = (pattern: ts.BindingName): { name: string; at: ts.Node }[] => {
      if (!ts.isObjectBindingPattern(pattern)) return [];
      const taken: { name: string; at: ts.Node }[] = [];
      for (const element of pattern.elements) {
        if (element.dotDotDotToken) continue;
        const key = element.propertyName ?? element.name;
        if (ts.isIdentifier(key) || ts.isStringLiteralLike(key)) taken.push({ name: key.text, at: key });
      }
      return taken;
    };
    /** The names taken from a call that yields the module: `require(x)`, `await import(x)`. */
    const takenFromCall = (call: ts.Expression): { name: string; at: ts.Node }[] => {
      let node: ts.Node = call;
      while (node.parent && (ts.isAwaitExpression(node.parent) || ts.isParenthesizedExpression(node.parent))) {
        node = node.parent;
      }
      const parent = node.parent;
      if (!parent) return [];
      if (ts.isVariableDeclaration(parent) && parent.initializer === node) return destructured(parent.name);
      if (ts.isPropertyAccessExpression(parent) && parent.expression === node) {
        // import(x).then(({ a, b }) => ...)
        if (parent.name.text === 'then' && parent.parent && ts.isCallExpression(parent.parent)) {
          const callback = parent.parent.arguments[0];
          if (callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback))) {
            const parameter = callback.parameters[0];
            return parameter ? destructured(parameter.name) : [];
          }
          return [];
        }
        return [{ name: parent.name.text, at: parent.name }];
      }
      if (ts.isElementAccessExpression(parent) && parent.expression === node) {
        const argument = parent.argumentExpression;
        return ts.isStringLiteralLike(argument) ? [{ name: argument.text, at: argument }] : [];
      }
      return [];
    };
    const visit = (node: ts.Node): void => {
      if (ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier)) {
        const taken: { name: string; at: ts.Node }[] = [];
        const clause = node.importClause;
        if (clause?.name) taken.push({ name: 'default', at: clause.name });
        const bindings = clause?.namedBindings;
        if (bindings && ts.isNamedImports(bindings)) {
          for (const element of bindings.elements) {
            taken.push({ name: (element.propertyName ?? element.name).text, at: element });
          }
        }
        add(node, node.moduleSpecifier.text, taken);
      } else if (ts.isImportEqualsDeclaration(node) && ts.isExternalModuleReference(node.moduleReference)) {
        const expression = node.moduleReference.expression;
        if (ts.isStringLiteral(expression)) add(node, expression.text, []);
      } else if (ts.isExportDeclaration(node) && node.moduleSpecifier && ts.isStringLiteral(node.moduleSpecifier)) {
        const taken: { name: string; at: ts.Node }[] = [];
        if (node.exportClause && ts.isNamedExports(node.exportClause)) {
          for (const element of node.exportClause.elements) {
            taken.push({ name: (element.propertyName ?? element.name).text, at: element });
          }
        }
        add(node, node.moduleSpecifier.text, taken);
      } else if (ts.isCallExpression(node) && node.arguments.length >= 1 && ts.isStringLiteralLike(node.arguments[0])) {
        const isDynamicImport = node.expression.kind === ts.SyntaxKind.ImportKeyword;
        const isRequire = ts.isIdentifier(node.expression) && node.expression.text === 'require';
        if (isDynamicImport || isRequire) add(node, node.arguments[0].text, takenFromCall(node));
      } else if (
        ts.isImportTypeNode(node) &&
        ts.isLiteralTypeNode(node.argument) &&
        ts.isStringLiteral(node.argument.literal)
      ) {
        // type X = import('pkg').Name: the first name of the qualifier is the export.
        let qualifier = node.qualifier;
        while (qualifier && ts.isQualifiedName(qualifier)) qualifier = qualifier.left;
        add(node, node.argument.literal.text, qualifier ? [{ name: qualifier.text, at: qualifier }] : []);
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
  }
  return { blocks: blocks.length, imports };
}

/** The gaps of a list of imports against the package's surface. */
function gapsOf(imports: readonly SdkImport[], surface: Surface): Gap[] {
  const gaps: Gap[] = [];
  for (const imp of imports) {
    const entry = surface.entries.get(imp.entry);
    if (!entry) {
      const offered = [...surface.entries.keys()].join(', ');
      const problem = `package.json "exports" offers no ${imp.entry} entry (it offers ${offered})`;
      const taken = imp.names.length > 0 ? imp.names : [{ name: '*', line: imp.line }];
      for (const t of taken) gaps.push({ file: imp.file, line: t.line, name: t.name, from: imp.specifier, problem });
      continue;
    }
    for (const t of imp.names) {
      if (entry.names.has(t.name)) continue;
      const problem =
        t.name === 'default'
          ? `the ${imp.entry} entry (${entry.source}) has no default export`
          : `the ${imp.entry} entry (${entry.source}) does not export ${t.name}`;
      gaps.push({ file: imp.file, line: t.line, name: t.name, from: imp.specifier, problem });
    }
  }
  return gaps;
}

/** The gaps of one Markdown document. */
function checkMarkdown(file: string, markdown: string, surface: Surface): Gap[] {
  return gapsOf(sdkImports(file, markdown, surface.packageName).imports, surface);
}

function gapKey(gap: { file: string; line: number; name: string; from: string }): string {
  return `${gap.file}:${gap.line} ${gap.name} from '${gap.from}'`;
}

function describeGap(gap: Gap): string {
  return `${gapKey(gap)}: ${gap.problem}`;
}

/** The gaps a list does not name, and the list's entries that are no longer found. */
function compareWithList(gaps: readonly Gap[], list: readonly KnownGap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(gapKey));
  const found = new Set(gaps.map(gapKey));
  return {
    unlisted: gaps.filter((g) => !listed.has(gapKey(g))).map(describeGap),
    mended: list.map(gapKey).filter((key) => !found.has(key)),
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

describe('the package as this test reads it', () => {
  it('takes the name and the entries from package.json, and each entry has a source with exports', () => {
    const pkg = JSON.parse(readFileSync(join(SDK_ROOT, 'package.json'), 'utf8')) as {
      name: string;
      exports: Record<string, unknown>;
    };
    expect(surface.packageName).toBe(pkg.name);
    expect(surface.packageName.length).toBeGreaterThan(0);
    expect([...surface.entries.keys()].sort()).toEqual(Object.keys(pkg.exports).sort());
    expect(surface.entries.has('.')).toBe(true);
    for (const [key, entry] of surface.entries) {
      expect(existsSync(join(SDK_ROOT, entry.source)), `${key} -> ${entry.source}`).toBe(true);
      expect(entry.names.size, `${key} exports nothing`).toBeGreaterThan(0);
    }
  });

  it('reads types and interfaces among the exports, which the loaded module would not show', () => {
    const root = surface.entries.get('.')!;
    expect(root.typeOnly.size).toBeGreaterThan(0);
    for (const name of root.typeOnly) expect(root.names.has(name)).toBe(true);
    // A class is a value as well as a type: it is exported and is not among the type-only names.
    expect(root.names.has('AIMClient')).toBe(true);
    expect(root.typeOnly.has('AIMClient')).toBe(false);
  });
});

describe('the import checker', () => {
  const md = (code: string, tag = 'typescript') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${code}\n\`\`\`\n`;

  it('reports a name the package does not export, with its file, line, name and specifier', () => {
    const doc = md(
      `import { AIMClient } from '${surface.packageName}';\nimport { NoSuchExportAnywhere } from '${surface.packageName}';`
    );
    const root = surface.entries.get('.')!;
    expect(checkMarkdown('made-up.md', doc, surface).map(describeGap)).toEqual([
      `made-up.md:7 NoSuchExportAnywhere from '${surface.packageName}': the . entry (${root.source}) does not export NoSuchExportAnywhere`,
    ]);
  });

  it('reports a subpath package.json does not offer, for a named and for a namespace import', () => {
    const doc = md(
      [
        `const { thing } = require('${surface.packageName}/no-such-subpath');`,
        `import * as all from '${surface.packageName}/no-such-subpath';`,
      ].join('\n'),
      'js'
    );
    const gaps = checkMarkdown('made-up.md', doc, surface);
    expect(gaps.map((g) => `${g.line} ${g.name} ${g.from}`)).toEqual([
      `6 thing ${surface.packageName}/no-such-subpath`,
      `7 * ${surface.packageName}/no-such-subpath`,
    ]);
    for (const gap of gaps) expect(gap.problem).toContain('offers no ./no-such-subpath entry');
  });

  it('reports a default import of an entry with no default export', () => {
    expect(surface.entries.get('.')!.names.has('default')).toBe(false);
    const gaps = checkMarkdown('made-up.md', md(`import AIM, { AIMClient } from '${surface.packageName}';`), surface);
    expect(gaps.map((g) => g.name)).toEqual(['default']);
    expect(gaps[0].problem).toContain('has no default export');
  });

  it('does not judge a namespace import or a whole-module require name by name', () => {
    const doc = md(
      [
        `import * as aim from '${surface.packageName}';`,
        `const sdk = require('${surface.packageName}');`,
        `import '${surface.packageName}';`,
        `aim.NoSuchExportAnywhere; sdk.NoSuchExportAnywhere;`,
      ].join('\n')
    );
    const { imports } = sdkImports('made-up.md', doc, surface.packageName);
    expect(imports.map((i) => i.names)).toEqual([[], [], []]);
    expect(gapsOf(imports, surface)).toEqual([]);
  });

  it('passes an import of an interface or a type alias the entry exports', () => {
    const [typeName] = [...surface.entries.get('.')!.typeOnly];
    const doc = md(
      [
        `import type { ${typeName} } from '${surface.packageName}';`,
        `import { type ${typeName} as Renamed, AIMClient } from '${surface.packageName}';`,
        `type Client = import('${surface.packageName}').AIMClient;`,
        `type Missing = import('${surface.packageName}').NoSuchType.Inner;`,
      ].join('\n')
    );
    const { imports } = sdkImports('made-up.md', doc, surface.packageName);
    expect(imports.map((i) => i.names.map((n) => n.name))).toEqual([
      [typeName],
      [typeName, 'AIMClient'],
      ['AIMClient'],
      ['NoSuchType'],
    ]);
    expect(gapsOf(imports, surface).map((g) => `${g.line} ${g.name}`)).toEqual(['9 NoSuchType']);
  });

  it('reads every subpath package.json offers, each against its own source', () => {
    for (const [key, entry] of surface.entries) {
      const specifier = key === '.' ? surface.packageName : `${surface.packageName}${key.slice(1)}`;
      const [exported] = [...entry.names].filter((n) => n !== 'default');
      const doc = md(`import { ${exported}, NoSuchExportAnywhere } from '${specifier}';`);
      expect(checkMarkdown('made-up.md', doc, surface).map(describeGap), key).toEqual([
        `made-up.md:6 NoSuchExportAnywhere from '${specifier}': the ${key} entry (${entry.source}) does not export NoSuchExportAnywhere`,
      ]);
    }
  });

  it('ignores other packages, other OpenA2A packages and blocks in other languages', () => {
    const scope = surface.packageName.split('/')[0];
    const doc =
      md(
        [
          `import { NoSuchExportAnywhere } from 'some-other-package';`,
          `import { NoSuchExportAnywhere as B } from '${scope}/some-other-package';`,
          `const x = require('${surface.packageName}-extra');`,
        ].join('\n')
      ) +
      `\n\`\`\`python\nfrom aim_sdk import NoSuchExportAnywhere\n\`\`\`\n` +
      `\n\`\`\`bash\nnode -e "require('${surface.packageName}').NoSuchExportAnywhere"\n\`\`\`\n` +
      `\n\`\`\`\nimport { NoSuchExportAnywhere } from '${surface.packageName}';\n\`\`\`\n` +
      `\nInline \`\`\`import { NoSuchExportAnywhere } from '${surface.packageName}'\`\`\` is not a block.\n`;
    const read = sdkImports('made-up.md', doc, surface.packageName);
    expect(read.blocks).toBe(1);
    expect(read.imports).toEqual([]);
    expect(checkMarkdown('made-up.md', doc, surface)).toEqual([]);
  });

  it('reads each of the six tags, and no other', () => {
    for (const tag of ['ts', 'typescript', 'tsx', 'js', 'javascript', 'mjs', 'TypeScript', 'ts title="a.ts"']) {
      const gaps = checkMarkdown('made-up.md', md(`import { NoSuchExportAnywhere } from '${surface.packageName}';`, tag), surface);
      expect(gaps.map((g) => g.name), tag).toEqual(['NoSuchExportAnywhere']);
    }
    for (const tag of ['', 'text', 'json', 'python', 'typescriptish', 'diff']) {
      const doc = md(`import { NoSuchExportAnywhere } from '${surface.packageName}';`, tag);
      expect(sdkImports('made-up.md', doc, surface.packageName).blocks, tag).toBe(0);
    }
  });

  it('reads dynamic imports, requires, re-exports, and fences in a list item, a block quote and a longer fence', () => {
    const doc = [
      '- a list item',
      '',
      '  ```javascript',
      `  const { NoSuchA, NoSuchB: renamed } = await import('${surface.packageName}');`,
      `  const c = require('${surface.packageName}').NoSuchC;`,
      `  export { NoSuchD } from '${surface.packageName}';`,
      `  import('${surface.packageName}').then(({ NoSuchE }) => NoSuchE);`,
      '  ```',
      '',
      '> ~~~ts',
      `> import { NoSuchF } from '${surface.packageName}';`,
      '> ~~~',
      '',
      '````tsx',
      `import {`,
      `  AIMClient,`,
      `  NoSuchG,`,
      `} from '${surface.packageName}';`,
      '/*',
      '```',
      '*/',
      `const { NoSuchI } = require('${surface.packageName}');`,
      '````',
      '',
      '```mjs',
      `import { NoSuchH } from '${surface.packageName}';`,
    ].join('\n');
    const read = sdkImports('made-up.md', doc, surface.packageName);
    expect(read.blocks).toBe(4);
    expect(gapsOf(read.imports, surface).map((g) => `${g.line} ${g.name}`)).toEqual([
      '4 NoSuchA',
      '4 NoSuchB',
      '5 NoSuchC',
      '6 NoSuchD',
      '7 NoSuchE',
      '11 NoSuchF',
      '17 NoSuchG',
      '22 NoSuchI',
      '26 NoSuchH',
    ]);
  });

  it('allows a listed gap, and reports an unlisted gap and a listed gap that is no longer found', () => {
    const doc = md(
      `import { NoSuchListed } from '${surface.packageName}';\nimport { NoSuchUnlisted } from '${surface.packageName}';`
    );
    const gaps = checkMarkdown('made-up.md', doc, surface);
    const root = surface.entries.get('.')!;
    const list: KnownGap[] = [
      { file: 'made-up.md', line: 6, name: 'NoSuchListed', from: surface.packageName, why: 'Listed and still a gap.' },
      { file: 'made-up.md', line: 6, name: 'AIMClient', from: surface.packageName, why: 'Listed, but the name is exported.' },
      { file: 'made-up.md', line: 9, name: 'NoSuchUnlisted', from: surface.packageName, why: 'Listed on another line.' },
    ];
    expect(compareWithList(gaps, list)).toEqual({
      unlisted: [
        `made-up.md:7 NoSuchUnlisted from '${surface.packageName}': the . entry (${root.source}) does not export NoSuchUnlisted`,
      ],
      mended: [
        `made-up.md:6 AIMClient from '${surface.packageName}'`,
        `made-up.md:9 NoSuchUnlisted from '${surface.packageName}'`,
      ],
    });
  });
});

describe("the repository's Markdown imports only names the TypeScript SDK's package exports", () => {
  let tracked: string[] = [];
  let files = 0;
  let blocks = 0;
  const imports: SdkImport[] = [];
  let gaps: Gap[] = [];

  beforeAll(() => {
    tracked = trackedMarkdown();
    for (const file of tracked) {
      if (file in LEFT_OUT) continue;
      const path = join(REPO_ROOT, file);
      // A tracked file removed from the working tree, or a link to a folder, has no text to read.
      if (!existsSync(path) || !statSync(path).isFile()) continue;
      const read = sdkImports(file, readFileSync(path, 'utf8'), surface.packageName);
      files += 1;
      blocks += read.blocks;
      imports.push(...read.imports);
    }
    gaps = gapsOf(imports, surface);
  }, 120_000);

  it('finds Markdown files, code blocks and imports of the package: it does not pass empty', () => {
    const names = imports.reduce((sum, i) => sum + i.names.length, 0);
    const perEntry = [...surface.entries.keys()]
      .map((key) => `${key} ${imports.filter((i) => i.entry === key).length}`)
      .join(', ');
    console.log(
      `markdown files read: ${files} (left out: ${Object.keys(LEFT_OUT).length}); ` +
        `ts/js code blocks: ${blocks}; imports of ${surface.packageName}: ${imports.length} ` +
        `(${perEntry}) in ${new Set(imports.map((i) => i.file)).size} files; ` +
        `names judged: ${names}; gaps: ${gaps.length}`
    );
    expect(files).toBeGreaterThan(0);
    expect(blocks).toBeGreaterThan(0);
    expect(imports.length).toBeGreaterThan(0);
    expect(names).toBeGreaterThan(0);
    // The walk is the whole repository: the root README and the SDK's own README are in it.
    expect(tracked).toContain('README.md');
    expect(tracked).toContain('sdk/typescript/README.md');
    expect(new Set(imports.map((i) => i.file)).has('sdk/typescript/README.md')).toBe(true);
  });

  it('leaves out only tracked Markdown files, each with a reason', () => {
    for (const [file, reason] of Object.entries(LEFT_OUT)) {
      expect(tracked, `${file} is listed in LEFT_OUT but is not a tracked Markdown file`).toContain(file);
      expect(reason.trim().length, `${file} is left out without a reason`).toBeGreaterThan(0);
    }
  });

  it('has no gap beyond KNOWN_GAPS', () => {
    expect(compareWithList(gaps, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only gaps that are still found, each with a sentence saying what is wrong', () => {
    const { mended } = compareWithList(gaps, KNOWN_GAPS);
    expect(mended, 'these gaps are no longer found: remove them from KNOWN_GAPS').toEqual([]);
    for (const gap of KNOWN_GAPS) expect(gap.why.trim().length, gapKey(gap)).toBeGreaterThan(0);
  });
});
