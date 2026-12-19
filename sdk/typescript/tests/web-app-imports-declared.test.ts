import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { builtinModules } from 'module';
import { join } from 'path';
import * as ts from 'typescript';

/**
 * Every package the web app's own code imports is declared in
 * apps/web/package.json.
 *
 * The setup installs the JavaScript dependencies once from the repository's
 * root, so a package that only the root, another package of the tree or a
 * transitive dependency brings resolves for the web app, and its lint, tests
 * and build pass without apps/web/package.json declaring it. Whoever installs
 * or builds apps/web on its own, or builds the frontend image, then meets a
 * module-not-found error. This test reads the tree (no process but git, no
 * network, nothing installed) and names each such import.
 *
 * - Files: the tracked .ts, .tsx, .js, .jsx, .mjs and .cjs files under
 *   apps/web (configuration, scripts and tests too), from `git ls-files`.
 *   A path with a segment in LEFT_OUT_SEGMENTS (node_modules, .next, build
 *   and coverage output, Playwright reports) is left out, as is the
 *   generated next-env.d.ts.
 * - Specifiers, read with the TypeScript compiler so text in strings and
 *   comments is never taken for an import: static `import` (type-only too),
 *   `import x = require('y')`, `export ... from`, `import('x')` and
 *   `require('x')` with a literal string, and `import('x')` in a type. An
 *   ambient `declare module 'x'` is an augmentation, not an import, and is
 *   not counted.
 * - Set aside: relative and absolute specifiers, Node's built-in modules
 *   (with or without `node:`), and the path aliases of apps/web/tsconfig.json
 *   `compilerOptions.paths`, read from that file.
 * - Package: `@scope/name` for a scoped specifier, the first segment
 *   otherwise, so a sub-path import counts as its package.
 * - Declared: a key of dependencies, devDependencies, peerDependencies or
 *   optionalDependencies in apps/web/package.json. An import that only brings
 *   types (`import type`, `export type ... from`, every named binding marked
 *   `type`, or `import('x')` in a type) is also met by the package's @types
 *   package (`@types/name`, `@types/scope__name`).
 *
 * KNOWN_GAPS lists the gaps found when this test was added. An unlisted gap
 * fails, and so does a listed one that no longer exists, so the list only
 * shrinks. Neither apps/web/package.json nor the web app's code is changed
 * here: a gap is listed, to be mended in the web app.
 */

interface Gap {
  /** The importing file, relative to the repository's root. */
  file: string;
  /** The package imported and not declared. */
  package: string;
}

/**
 * The gaps found when this test was added, each as the importing file and the
 * package. The smoke script (`npm run smoke:a2a`) imports `chromium` from the
 * `playwright` package, while apps/web/package.json declares only
 * `@playwright/test`, which brings `playwright` as a transitive dependency.
 */
const KNOWN_GAPS: readonly Gap[] = [{ file: 'apps/web/scripts/smoke-a2a-progressive.mjs', package: 'playwright' }];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const WEB_DIR = 'apps/web';
const WEB_ROOT = join(REPO_ROOT, WEB_DIR);

const SOURCE_FILE = /\.(ts|tsx|js|jsx|mjs|cjs)$/;
/** Path segments that mark dependencies, build output, run output or caches. */
const LEFT_OUT_SEGMENTS = new Set([
  'node_modules',
  '.next',
  'build',
  'out',
  'dist',
  'coverage',
  '.nyc_output',
  'test-results',
  'playwright-report',
  '.turbo',
  '.vercel',
]);
/** Generated files that may be tracked by mistake; never the app's own code. */
const GENERATED_FILES = new Set(['next-env.d.ts']);

const NODE_BUILTINS = new Set(builtinModules.map((m) => m.replace(/^node:/, '')));

/** One module specifier found in a source file. */
export interface Specifier {
  specifier: string;
  /** True when the import brings only types. */
  typeOnly: boolean;
}

function scriptKind(file: string): ts.ScriptKind {
  if (/\.tsx$/.test(file)) return ts.ScriptKind.TSX;
  if (/\.jsx$/.test(file)) return ts.ScriptKind.JSX;
  if (/\.(m|c)?js$/.test(file)) return ts.ScriptKind.JS;
  return ts.ScriptKind.TS;
}

function literalText(node: ts.Node | undefined): string | null {
  if (node && (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node))) return node.text;
  return null;
}

/** Every module specifier a source imports or re-exports from. */
export function moduleSpecifiers(file: string, source: string): Specifier[] {
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, scriptKind(file));
  const found: Specifier[] = [];
  const visit = (node: ts.Node): void => {
    if (ts.isImportDeclaration(node)) {
      const spec = literalText(node.moduleSpecifier);
      if (spec !== null) {
        const clause = node.importClause;
        let typeOnly = false;
        if (clause) {
          if (clause.isTypeOnly) typeOnly = true;
          else if (!clause.name && clause.namedBindings && ts.isNamedImports(clause.namedBindings)) {
            const elements = clause.namedBindings.elements;
            typeOnly = elements.length > 0 && elements.every((e) => e.isTypeOnly);
          }
        }
        found.push({ specifier: spec, typeOnly });
      }
    } else if (ts.isImportEqualsDeclaration(node) && ts.isExternalModuleReference(node.moduleReference)) {
      const spec = literalText(node.moduleReference.expression);
      if (spec !== null) found.push({ specifier: spec, typeOnly: node.isTypeOnly });
    } else if (ts.isExportDeclaration(node) && node.moduleSpecifier) {
      const spec = literalText(node.moduleSpecifier);
      if (spec !== null) {
        let typeOnly = node.isTypeOnly;
        if (!typeOnly && node.exportClause && ts.isNamedExports(node.exportClause)) {
          const elements = node.exportClause.elements;
          typeOnly = elements.length > 0 && elements.every((e) => e.isTypeOnly);
        }
        found.push({ specifier: spec, typeOnly });
      }
    } else if (ts.isCallExpression(node) && node.arguments.length >= 1) {
      const isImport = node.expression.kind === ts.SyntaxKind.ImportKeyword;
      const isRequire = ts.isIdentifier(node.expression) && node.expression.text === 'require';
      if (isImport || isRequire) {
        const spec = literalText(node.arguments[0]);
        if (spec !== null) found.push({ specifier: spec, typeOnly: false });
      }
    } else if (ts.isImportTypeNode(node) && ts.isLiteralTypeNode(node.argument)) {
      const spec = literalText(node.argument.literal);
      if (spec !== null) found.push({ specifier: spec, typeOnly: true });
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return found;
}

/** The alias patterns of a tsconfig's compilerOptions.paths, as prefixes (`@/`) or exact names. */
export function tsconfigAliases(tsconfigPath: string): { prefixes: string[]; exact: string[] } {
  const read = ts.readConfigFile(tsconfigPath, ts.sys.readFile);
  if (read.error) throw new Error(`cannot read ${tsconfigPath}: ${ts.flattenDiagnosticMessageText(read.error.messageText, '\n')}`);
  const paths = (read.config?.compilerOptions?.paths ?? {}) as Record<string, unknown>;
  const prefixes: string[] = [];
  const exact: string[] = [];
  for (const key of Object.keys(paths)) {
    const star = key.indexOf('*');
    if (star === -1) exact.push(key);
    else prefixes.push(key.slice(0, star));
  }
  return { prefixes, exact };
}

/** The package a bare specifier names, or null when it is relative, absolute, built in or an alias. */
export function packageOf(specifier: string, aliases: { prefixes: string[]; exact: string[] }): string | null {
  if (specifier.startsWith('.') || specifier.startsWith('/')) return null;
  if (aliases.exact.includes(specifier)) return null;
  if (aliases.prefixes.some((p) => specifier.startsWith(p))) return null;
  if (specifier.startsWith('node:')) return null;
  const parts = specifier.split('/');
  const pkg = specifier.startsWith('@') ? parts.slice(0, 2).join('/') : parts[0];
  if (NODE_BUILTINS.has(pkg) || NODE_BUILTINS.has(specifier)) return null;
  return pkg;
}

/** The @types package that carries a package's types. */
export function typesPackage(pkg: string): string {
  return pkg.startsWith('@') ? `@types/${pkg.slice(1).replace('/', '__')}` : `@types/${pkg}`;
}

function packageJsonDeclared(file: string): Set<string> {
  const json = JSON.parse(readFileSync(file, 'utf8')) as Record<string, unknown>;
  const out = new Set<string>();
  for (const key of ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies']) {
    const deps = json[key];
    if (deps && typeof deps === 'object') for (const name of Object.keys(deps)) out.add(name);
  }
  return out;
}

/** The web app's own tracked source files, relative to the repository's root. */
function webSourceFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', WEB_DIR], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter(Boolean)
    .filter((p) => SOURCE_FILE.test(p))
    .filter((p) => !p.split('/').some((seg) => LEFT_OUT_SEGMENTS.has(seg)))
    .filter((p) => !GENERATED_FILES.has(p.split('/').pop() ?? ''))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

interface Scan {
  files: string[];
  packages: Set<string>;
  gaps: Gap[];
}

function scanWebApp(): Scan {
  const aliases = tsconfigAliases(join(WEB_ROOT, 'tsconfig.json'));
  const declared = packageJsonDeclared(join(WEB_ROOT, 'package.json'));
  const files = webSourceFiles();
  const packages = new Set<string>();
  const gaps: Gap[] = [];
  for (const file of files) {
    // Per package: true while every import of it in this file brings only types.
    const typeOnlyByPackage = new Map<string, boolean>();
    for (const { specifier, typeOnly } of moduleSpecifiers(file, readFileSync(join(REPO_ROOT, file), 'utf8'))) {
      const pkg = packageOf(specifier, aliases);
      if (pkg === null) continue;
      typeOnlyByPackage.set(pkg, (typeOnlyByPackage.get(pkg) ?? true) && typeOnly);
    }
    for (const [pkg, typeOnly] of [...typeOnlyByPackage].sort(([a], [b]) => a.localeCompare(b))) {
      packages.add(pkg);
      if (declared.has(pkg)) continue;
      if (typeOnly && declared.has(typesPackage(pkg))) continue;
      gaps.push({ file, package: pkg });
    }
  }
  return { files, packages, gaps };
}

function gapKey(g: Gap): string {
  return `${g.file} | ${g.package}`;
}

/** Unlisted gaps and listed gaps that no longer exist. */
export function compareGaps(found: readonly Gap[], known: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const foundKeys = new Set(found.map(gapKey));
  const knownKeys = new Set(known.map(gapKey));
  return {
    unlisted: [...foundKeys].filter((k) => !knownKeys.has(k)).sort(),
    stale: [...knownKeys].filter((k) => !foundKeys.has(k)).sort(),
  };
}

describe('the web app imports only packages apps/web/package.json declares', () => {
  const scan = scanWebApp();

  it('reads the web app source files and finds packages they import', () => {
    expect(scan.files.length).toBeGreaterThan(0);
    expect(scan.files).toContain('apps/web/next.config.ts');
    expect(scan.packages.size).toBeGreaterThan(0);
    expect(scan.packages.has('react')).toBe(true);
  });

  it('reads the path aliases from apps/web/tsconfig.json', () => {
    const aliases = tsconfigAliases(join(WEB_ROOT, 'tsconfig.json'));
    expect(aliases.prefixes.length + aliases.exact.length).toBeGreaterThan(0);
    for (const pkg of scan.packages) {
      expect(aliases.prefixes.some((p) => pkg.startsWith(p)) || aliases.exact.includes(pkg)).toBe(false);
    }
  });

  it('has no gap beyond the listed ones, and every listed gap still exists', () => {
    const { unlisted, stale } = compareGaps(scan.gaps, KNOWN_GAPS);
    expect(unlisted, 'packages imported by the web app and not declared in apps/web/package.json; declare them, or list them in KNOWN_GAPS').toEqual([]);
    expect(stale, 'listed gaps that no longer exist; remove them from KNOWN_GAPS').toEqual([]);
  });
});

describe('the web app import readers', () => {
  const aliases = { prefixes: ['@/'], exact: ['~config'] };

  it('reads every kind of import, leaving strings and comments out', () => {
    const source = [
      "import React from 'react';",
      "import type { Metadata } from 'next';",
      "import { type A, type B } from 'typed-only';",
      "import { type C, D } from 'mixed';",
      "import './side-effect.css';",
      "import cfg = require('cjs-eq');",
      "export * from 'reexported';",
      "export type { T } from 'type-reexport';",
      "const x = require('cjs-pkg');",
      "const y = await import('lazy/deep');",
      "type Z = import('type-import').Z;",
      "// import nope from 'commented';",
      "const s = \"import fake from 'in-string'\";",
      "const t = `require('in-template')`;",
      "declare module 'augmented' { export const q: number; }",
    ].join('\n');
    expect(moduleSpecifiers('x.ts', source)).toEqual([
      { specifier: 'react', typeOnly: false },
      { specifier: 'next', typeOnly: true },
      { specifier: 'typed-only', typeOnly: true },
      { specifier: 'mixed', typeOnly: false },
      { specifier: './side-effect.css', typeOnly: false },
      { specifier: 'cjs-eq', typeOnly: false },
      { specifier: 'reexported', typeOnly: false },
      { specifier: 'type-reexport', typeOnly: true },
      { specifier: 'cjs-pkg', typeOnly: false },
      { specifier: 'lazy/deep', typeOnly: false },
      { specifier: 'type-import', typeOnly: true },
    ]);
  });

  it('reduces a specifier to its package, setting aside relative, built-in and aliased ones', () => {
    expect(packageOf('./local', aliases)).toBeNull();
    expect(packageOf('../up', aliases)).toBeNull();
    expect(packageOf('/abs', aliases)).toBeNull();
    expect(packageOf('fs', aliases)).toBeNull();
    expect(packageOf('fs/promises', aliases)).toBeNull();
    expect(packageOf('node:path', aliases)).toBeNull();
    expect(packageOf('node:test', aliases)).toBeNull();
    expect(packageOf('@/components/ui/button', aliases)).toBeNull();
    expect(packageOf('~config', aliases)).toBeNull();
    expect(packageOf('next/navigation', aliases)).toBe('next');
    expect(packageOf('@radix-ui/react-dialog', aliases)).toBe('@radix-ui/react-dialog');
    expect(packageOf('@testing-library/react/pure', aliases)).toBe('@testing-library/react');
  });

  it('names the @types package of a plain and a scoped package', () => {
    expect(typesPackage('react')).toBe('@types/react');
    expect(typesPackage('@scope/name')).toBe('@types/scope__name');
  });

  it('fails on an unlisted gap and on a listed gap that no longer exists', () => {
    const gap: Gap = { file: 'apps/web/a.ts', package: 'x' };
    expect(compareGaps([gap], []).unlisted).toHaveLength(1);
    expect(compareGaps([], [gap]).stale).toHaveLength(1);
    expect(compareGaps([gap], [gap])).toEqual({ unlisted: [], stale: [] });
  });
});
