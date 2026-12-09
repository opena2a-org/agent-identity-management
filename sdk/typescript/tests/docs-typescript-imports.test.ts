import { describe, it, expect, beforeAll } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, relative, resolve } from 'path';
import * as ts from 'typescript';

/**
 * Every name the repository's Markdown code blocks import from the TypeScript
 * SDK is one the SDK exports.
 *
 * tests/readme-local-mode.test.ts runs the README's local mode blocks. The
 * other TypeScript and JavaScript blocks need a server and are never run, so a
 * block could import a name the SDK no longer exports and fail on its first
 * line for whoever copies it. src/docs-snippets.test.ts type-checks the
 * `typescript` blocks under docs/ against a list of entry points it writes out;
 * this test reads every tracked Markdown file under the root README.md, docs/,
 * examples/, sdk/ and infrastructure/ (node_modules, build output and vendored
 * folders aside), in blocks tagged ts, typescript, tsx, js, javascript, mjs or
 * cjs, and takes the package name and the subpaths from package.json.
 *
 * In each block it finds every static import, `export ... from`, dynamic
 * `import()` and `require()` of the package or one of its subpaths, and the
 * names each one binds: named imports, destructured names, a property read off
 * the module, and `default` for a default import. A namespace import binds no
 * name. Then:
 *
 *   I1  the subpath is a key of package.json's "exports";
 *   I2  each name is an export of the source module that key stands for, read
 *       with the TypeScript compiler (the entry's "types" file, mapped from
 *       tsconfig's outDir back to its rootDir), so an interface or type alias
 *       counts as exported, as it does for `import type`.
 *
 * A failure names the Markdown file, the line of the import in it, the
 * specifier and the missing name. KNOWN_BROKEN lists the imports broken when
 * this test was added: a listed import may stay broken, an unlisted one fails,
 * and a listed one that is no longer broken fails, so the list only shrinks.
 */

/**
 * The imports to mend, as `<file>: <name> from <specifier>`, each with the
 * reason it is broken. Remove an entry when its document is mended. When this
 * test was added, every SDK import in the walked Markdown resolved, so the list
 * is empty; the checker's own cases below exercise a listed entry.
 */
const KNOWN_BROKEN: Readonly<Record<string, string>> = {};

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');

/** The roots of the walk: the root README and these folders. */
const WALK_FILES = new Set(['README.md']);
const WALK_DIRS = ['docs/', 'examples/', 'sdk/', 'infrastructure/'];
/** Path segments that mark dependencies, build output or vendored code. */
const LEFT_OUT_SEGMENTS = new Set([
  'node_modules',
  'dist',
  'build',
  'out',
  '.next',
  'coverage',
  'vendor',
  'vendored',
  'third_party',
  'third-party',
  '.venv',
  'venv',
  'site-packages',
]);
const CODE_TAGS = new Set(['ts', 'typescript', 'tsx', 'js', 'javascript', 'mjs', 'cjs']);

/** The SDK as the checker sees it: its name and, per declared subpath, the names it exports. */
interface Surface {
  packageName: string;
  /** Keyed by the exports map's key (`.`, `./arp`); the value is the set of exported names. */
  subpaths: ReadonlyMap<string, ReadonlySet<string>>;
}

/** One name imported from the SDK by a Markdown code block. */
interface SdkImport {
  file: string;
  /** 1-based line in the Markdown file. */
  line: number;
  specifier: string;
  /** `.` or `./name`, as the exports map would key it. */
  subpath: string;
  /** The imported name; `default` for a default import; null for a namespace or bare import. */
  name: string | null;
}

interface Broken extends SdkImport {
  reason: string;
}

interface CodeBlock {
  tag: string;
  /** 1-based line of the block's first code line in the Markdown file. */
  firstLine: number;
  code: string;
}

/** The fenced code blocks of `markdown` tagged with one of CODE_TAGS. */
function codeBlocks(markdown: string): CodeBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: CodeBlock[] = [];
  let open: { char: string; length: number; indent: number; tag: string; start: number } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (open) {
      const close = line.match(/^(\s*)(`{3,}|~{3,})\s*$/);
      if (close && close[2][0] === open.char && close[2].length >= open.length) {
        if (CODE_TAGS.has(open.tag)) {
          const indent = open.indent;
          const code = lines
            .slice(open.start + 1, i)
            .map((l) => (l.slice(0, indent).trim() === '' ? l.slice(indent) : l))
            .join('\n');
          blocks.push({ tag: open.tag, firstLine: open.start + 2, code });
        }
        open = null;
      }
      continue;
    }
    const fence = line.match(/^(\s*)(`{3,}|~{3,})\s*([^\s`{]*)/);
    if (fence) {
      open = {
        char: fence[2][0],
        length: fence[2].length,
        indent: fence[1].length,
        tag: fence[3].toLowerCase(),
        start: i,
      };
    }
  }
  return blocks;
}

/** The subpath a specifier names within the package, or null when it names another package. */
function subpathOf(specifier: string, packageName: string): string | null {
  if (specifier === packageName) return '.';
  if (specifier.startsWith(`${packageName}/`)) return `.${specifier.slice(packageName.length)}`;
  return null;
}

/** The names a binding pattern takes from the object it destructures. */
function destructuredNames(pattern: ts.BindingName): string[] | null {
  if (!ts.isObjectBindingPattern(pattern)) return null;
  const names: string[] = [];
  for (const el of pattern.elements) {
    if (el.dotDotDotToken) continue;
    const key = el.propertyName ?? el.name;
    if (ts.isIdentifier(key) || ts.isStringLiteral(key)) names.push(key.text);
  }
  return names;
}

/** The names a call that yields the module (`require(x)`, `await import(x)`) takes from it, null for none. */
function namesTakenFrom(call: ts.Expression): string[] | null {
  let node: ts.Node = call;
  while (
    node.parent &&
    (ts.isAwaitExpression(node.parent) || ts.isParenthesizedExpression(node.parent))
  ) {
    node = node.parent;
  }
  const parent = node.parent;
  if (!parent) return null;
  if (ts.isVariableDeclaration(parent) && parent.initializer === node) return destructuredNames(parent.name);
  if (ts.isPropertyAccessExpression(parent) && parent.expression === node) return [parent.name.text];
  if (ts.isElementAccessExpression(parent) && parent.expression === node) {
    const arg = parent.argumentExpression;
    return ts.isStringLiteralLike(arg) ? [arg.text] : null;
  }
  // import(x).then(({ a, b }) => ...)
  if (
    ts.isPropertyAccessExpression(parent) &&
    parent.name.text === 'then' &&
    parent.parent &&
    ts.isCallExpression(parent.parent)
  ) {
    const callback = parent.parent.arguments[0];
    if (callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback))) {
      const param = callback.parameters[0];
      return param ? destructuredNames(param.name) : null;
    }
  }
  return null;
}

/** Every SDK import in a Markdown document's code blocks, one entry per imported name. */
function sdkImports(file: string, markdown: string, packageName: string): SdkImport[] {
  const found: SdkImport[] = [];
  for (const block of codeBlocks(markdown)) {
    const kind = block.tag === 'tsx' ? ts.ScriptKind.TSX : ts.ScriptKind.TS;
    const sf = ts.createSourceFile(`block.${block.tag === 'tsx' ? 'tsx' : 'ts'}`, block.code, ts.ScriptTarget.Latest, true, kind);
    const add = (node: ts.Node, specifier: string, names: (string | null)[]) => {
      const subpath = subpathOf(specifier, packageName);
      if (subpath === null) return;
      const line = block.firstLine + sf.getLineAndCharacterOfPosition(node.getStart(sf)).line;
      for (const name of names.length > 0 ? names : [null]) found.push({ file, line, specifier, subpath, name });
    };
    const visit = (node: ts.Node): void => {
      if (ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier)) {
        const names: string[] = [];
        const clause = node.importClause;
        if (clause?.name) names.push('default');
        const bindings = clause?.namedBindings;
        if (bindings && ts.isNamedImports(bindings)) {
          for (const el of bindings.elements) names.push((el.propertyName ?? el.name).text);
        }
        add(node, node.moduleSpecifier.text, names);
      } else if (ts.isImportEqualsDeclaration(node) && ts.isExternalModuleReference(node.moduleReference)) {
        const expr = node.moduleReference.expression;
        if (ts.isStringLiteral(expr)) add(node, expr.text, []);
      } else if (ts.isExportDeclaration(node) && node.moduleSpecifier && ts.isStringLiteral(node.moduleSpecifier)) {
        const names: string[] = [];
        if (node.exportClause && ts.isNamedExports(node.exportClause)) {
          for (const el of node.exportClause.elements) names.push((el.propertyName ?? el.name).text);
        }
        add(node, node.moduleSpecifier.text, names);
      } else if (ts.isCallExpression(node) && node.arguments.length >= 1 && ts.isStringLiteralLike(node.arguments[0])) {
        const isDynamicImport = node.expression.kind === ts.SyntaxKind.ImportKeyword;
        const isRequire = ts.isIdentifier(node.expression) && node.expression.text === 'require';
        if (isDynamicImport || isRequire) add(node, node.arguments[0].text, namesTakenFrom(node) ?? []);
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
  }
  return found;
}

/** The SDK imports in `markdown` that the surface does not satisfy, each with why. */
function checkMarkdown(file: string, markdown: string, surface: Surface): Broken[] {
  const broken: Broken[] = [];
  for (const imp of sdkImports(file, markdown, surface.packageName)) {
    const exported = surface.subpaths.get(imp.subpath);
    if (!exported) {
      broken.push({ ...imp, reason: `subpath ${imp.subpath} is not declared in package.json "exports"` });
    } else if (imp.name !== null && !exported.has(imp.name)) {
      broken.push({ ...imp, reason: `${imp.subpath} does not export ${imp.name}` });
    }
  }
  return broken;
}

function brokenKey(b: SdkImport): string {
  return `${b.file}: ${b.name ?? '*'} from ${b.specifier}`;
}

/** The broken imports a list does not name, and the list's entries that are no longer broken. */
function compareWithList(
  broken: readonly Broken[],
  list: Readonly<Record<string, string>>
): { unlisted: string[]; mended: string[] } {
  const stillBroken = new Set(broken.map(brokenKey));
  return {
    unlisted: broken.filter((b) => !(brokenKey(b) in list)).map(describeBroken),
    mended: Object.keys(list).filter((key) => !stillBroken.has(key)),
  };
}

function describeBroken(b: Broken): string {
  return `${b.file}:${b.line} imports ${b.name ?? '(module)'} from '${b.specifier}': ${b.reason}`;
}

// --- The SDK's surface, read from package.json and the source with the compiler ---

interface PackageJson {
  name: string;
  exports: unknown;
}

/** The exports map as `{ subpath: target }`, for the string, conditions and subpath forms. */
function exportsMap(exportsField: unknown): Record<string, unknown> {
  if (typeof exportsField === 'string' || Array.isArray(exportsField)) return { '.': exportsField };
  if (exportsField && typeof exportsField === 'object') {
    const keys = Object.keys(exportsField);
    if (keys.length > 0 && keys.every((k) => k.startsWith('.'))) return exportsField as Record<string, unknown>;
    return { '.': exportsField };
  }
  return {};
}

/** The first target path in a conditions value, preferring the `types` condition. */
function targetOf(value: unknown): string | null {
  if (typeof value === 'string') return value;
  if (Array.isArray(value)) {
    for (const v of value) {
      const t = targetOf(v);
      if (t) return t;
    }
    return null;
  }
  if (value && typeof value === 'object') {
    const record = value as Record<string, unknown>;
    if ('types' in record) {
      const t = targetOf(record.types);
      if (t) return t;
    }
    for (const v of Object.values(record)) {
      const t = targetOf(v);
      if (t) return t;
    }
  }
  return null;
}

/** The source file a built target stands for: outDir/x.d.ts (or .js, .mjs, .cjs) to rootDir/x.ts. */
function sourceOf(target: string, options: ts.CompilerOptions): string | null {
  const abs = resolve(SDK_ROOT, target);
  if (/\.json$/.test(abs)) return abs;
  if (!options.outDir || !options.rootDir) return null;
  const rel = relative(options.outDir, abs);
  if (rel.startsWith('..')) return existsSync(abs) && /\.tsx?$/.test(abs) ? abs : null;
  const stem = rel.replace(/\.d\.[cm]?ts$|\.[cm]?js$/, '');
  for (const ext of ['.ts', '.tsx', '.mts', '.cts']) {
    const candidate = join(options.rootDir, stem + ext);
    if (existsSync(candidate)) return candidate;
  }
  return null;
}

let surface: Surface;
/** The program the surface was read from, kept for the interface lookup in the self-tests. */
let program: ts.Program;
let rootEntry: ts.SourceFile;

function readSurface(): Surface {
  const pkg = JSON.parse(readFileSync(join(SDK_ROOT, 'package.json'), 'utf8')) as PackageJson;
  const configPath = join(SDK_ROOT, 'tsconfig.json');
  const config = ts.readConfigFile(configPath, ts.sys.readFile);
  if (config.error) throw new Error(ts.flattenDiagnosticMessageText(config.error.messageText, '\n'));
  const options = ts.parseJsonConfigFileContent(config.config, ts.sys, SDK_ROOT, { noEmit: true }, configPath).options;

  const sources = new Map<string, string>();
  for (const [key, value] of Object.entries(exportsMap(pkg.exports))) {
    if (key.includes('*')) throw new Error(`exports pattern ${key} is not supported by this test; extend it`);
    const target = targetOf(value);
    const source = target ? sourceOf(target, options) : null;
    if (!source) throw new Error(`exports ${key} -> ${String(target)} maps to no source file`);
    sources.set(key, source);
  }

  const tsSources = [...sources.values()].filter((s) => !s.endsWith('.json'));
  program = ts.createProgram(tsSources, options);
  const checker = program.getTypeChecker();
  const subpaths = new Map<string, ReadonlySet<string>>();
  for (const [key, source] of sources) {
    if (source.endsWith('.json')) {
      const json = JSON.parse(readFileSync(source, 'utf8')) as Record<string, unknown>;
      subpaths.set(key, new Set(['default', ...Object.keys(json)]));
      continue;
    }
    const sf = program.getSourceFile(source);
    const moduleSymbol = sf && checker.getSymbolAtLocation(sf);
    if (!sf || !moduleSymbol) throw new Error(`the compiler read no module from ${source}`);
    if (key === '.') rootEntry = sf;
    subpaths.set(key, new Set(checker.getExportsOfModule(moduleSymbol).map((s) => s.name)));
  }
  return { packageName: pkg.name, subpaths };
}

// --- The repository's Markdown ---

function trackedMarkdown(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', '*.md'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0)
    .filter((p) => WALK_FILES.has(p) || WALK_DIRS.some((d) => p.startsWith(d)))
    .filter((p) => !p.split('/').some((segment) => LEFT_OUT_SEGMENTS.has(segment)))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

beforeAll(() => {
  surface = readSurface();
}, 120_000);

describe('the import checker', () => {
  const md = (code: string, tag = 'typescript') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${code}\n\`\`\`\n`;

  it('reports a name the entry point does not export, with its file, line, specifier and name', () => {
    const doc = md(`import { AIMClient } from '${surface.packageName}';\nimport { NoSuchExportAnywhere } from '${surface.packageName}';`);
    const broken = checkMarkdown('made-up.md', doc, surface);
    expect(broken.map(describeBroken)).toEqual([
      `made-up.md:7 imports NoSuchExportAnywhere from '${surface.packageName}': . does not export NoSuchExportAnywhere`,
    ]);
  });

  it('reports a subpath the exports map does not declare', () => {
    const doc = md(`const { thing } = require('${surface.packageName}/no-such-subpath');`, 'js');
    const broken = checkMarkdown('made-up.md', doc, surface);
    expect(broken).toHaveLength(1);
    expect(broken[0]).toMatchObject({ line: 6, subpath: './no-such-subpath', name: 'thing' });
    expect(broken[0].reason).toContain('not declared');
  });

  it('reports a default import from an entry point with no default export', () => {
    expect(surface.subpaths.get('.')!.has('default')).toBe(false);
    const broken = checkMarkdown('made-up.md', md(`import AIM from '${surface.packageName}';`), surface);
    expect(broken.map((b) => b.name)).toEqual(['default']);
  });

  it('passes a type-only import of an interface and of a type alias the entry point exports', () => {
    const checker = program.getTypeChecker();
    const pick = (flag: ts.SymbolFlags) =>
      checker
        .getExportsOfModule(checker.getSymbolAtLocation(rootEntry)!)
        .map((s) => ({ name: s.name, target: s.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(s) : s }))
        .find((s) => (s.target.flags & flag) !== 0 && (s.target.flags & ts.SymbolFlags.Value) === 0);
    const iface = pick(ts.SymbolFlags.Interface);
    const alias = pick(ts.SymbolFlags.TypeAlias);
    // Both exist only as types: neither has a value a runtime import could find.
    expect(iface, 'the root entry exports no interface').toBeDefined();
    expect(alias, 'the root entry exports no type alias').toBeDefined();
    const doc = md(
      [
        `import type { ${iface!.name} } from '${surface.packageName}';`,
        `import { type ${alias!.name} } from '${surface.packageName}';`,
        `import { ${iface!.name} as Renamed } from '${surface.packageName}';`,
      ].join('\n')
    );
    const found = sdkImports('made-up.md', doc, surface.packageName);
    expect(found.map((f) => f.name)).toEqual([iface!.name, alias!.name, iface!.name]);
    expect(checkMarkdown('made-up.md', doc, surface)).toEqual([]);
  });

  it('ignores imports from other packages, and blocks in other languages', () => {
    const doc =
      md(`import { NoSuchExportAnywhere } from 'some-other-package';\nconst x = require('${surface.packageName}-extra');`) +
      `\n\`\`\`python\nfrom aim_sdk import NoSuchExportAnywhere\n\`\`\`\n` +
      `\n\`\`\`bash\nnode -e "require('${surface.packageName}').NoSuchExportAnywhere"\n\`\`\`\n`;
    expect(sdkImports('made-up.md', doc, surface.packageName)).toEqual([]);
    expect(checkMarkdown('made-up.md', doc, surface)).toEqual([]);
  });

  it('tolerates a listed broken import, and reports an unlisted one and a listed one that is mended', () => {
    const doc = md(
      `import { NoSuchListed } from '${surface.packageName}';\nimport { NoSuchUnlisted } from '${surface.packageName}';`
    );
    const broken = checkMarkdown('made-up.md', doc, surface);
    const list = {
      [`made-up.md: NoSuchListed from ${surface.packageName}`]: 'listed, still broken',
      [`made-up.md: AIMClient from ${surface.packageName}`]: 'listed, but the import works',
    };
    expect(compareWithList(broken, list)).toEqual({
      unlisted: [`made-up.md:7 imports NoSuchUnlisted from '${surface.packageName}': . does not export NoSuchUnlisted`],
      mended: [`made-up.md: AIMClient from ${surface.packageName}`],
    });
  });

  it('reads dynamic imports, requires, re-exports and indented fences', () => {
    const doc = [
      '- a list item',
      '',
      '  ```javascript',
      `  const { NoSuchA } = await import('${surface.packageName}');`,
      `  const b = require('${surface.packageName}').NoSuchB;`,
      `  export { NoSuchC } from '${surface.packageName}';`,
      '  ```',
    ].join('\n');
    const broken = checkMarkdown('made-up.md', doc, surface);
    expect(broken.map((b) => `${b.line} ${b.name}`)).toEqual(['4 NoSuchA', '5 NoSuchB', '6 NoSuchC']);
  });
});

describe("the repository's Markdown imports only names the TypeScript SDK exports", () => {
  const imports: SdkImport[] = [];
  const broken: Broken[] = [];

  beforeAll(() => {
    for (const file of trackedMarkdown()) {
      const text = readFileSync(join(REPO_ROOT, file), 'utf8');
      imports.push(...sdkImports(file, text, surface.packageName));
      broken.push(...checkMarkdown(file, text, surface));
    }
  });

  it('reads the package name and its subpaths from package.json', () => {
    expect(surface.packageName.length).toBeGreaterThan(0);
    expect(surface.subpaths.has('.')).toBe(true);
    expect(surface.subpaths.get('.')!.size).toBeGreaterThan(0);
  });

  it('finds at least one SDK import in the Markdown it walks', () => {
    expect(imports.length).toBeGreaterThan(0);
  });

  it('has no broken import beyond KNOWN_BROKEN', () => {
    expect(compareWithList(broken, KNOWN_BROKEN).unlisted).toEqual([]);
  });

  it('lists in KNOWN_BROKEN only imports that are still broken', () => {
    const { mended } = compareWithList(broken, KNOWN_BROKEN);
    expect(mended, 'these imports are no longer broken: remove them from KNOWN_BROKEN').toEqual([]);
  });
});
