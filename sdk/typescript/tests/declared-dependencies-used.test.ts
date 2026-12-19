import { describe, it, expect } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * The reverse of sdk-imports-declared.test.ts and web-app-imports-declared.test.ts:
 * a runtime dependency a manifest declares is one the package's own shipped
 * code uses. A dependency declared and never used is installed on the machine
 * of everyone who installs the package and widens what they must trust.
 *
 * Static reading only: no package manager is run, no network.
 *
 * Manifests and where each dependency must be imported:
 *   - sdk/python/setup.py: install_requires, and each extra's list under the
 *     extra's name; the code is the aim_sdk package, tests left out. Where a
 *     distribution's name differs from its module, PYTHON_DISTRIBUTION_TO_MODULE
 *     maps it. The `dev` extra holds tools, not runtime dependencies, and is
 *     read like the others.
 *   - sdk/typescript/package.json: dependencies and peerDependencies; the code
 *     is the files under sdk/typescript/src, test files left out.
 *   - apps/web/package.json: dependencies; the code is the source under
 *     apps/web (test files and tests/ left out), its configuration files and
 *     the scripts of its package.json. A package used only from a Next,
 *     Tailwind, PostCSS or ESLint configuration counts as used.
 * A `@types/` package counts as used when the package it types is used.
 *
 * KNOWN_UNUSED lists the declared dependencies found unused when this test was
 * added. An unlisted unused one fails, and so does a listed one that is now
 * used or no longer declared, so the list only shrinks. No manifest is changed.
 */

interface Unused {
  manifest: string;
  dependency: string;
  reason: string;
}

const KNOWN_UNUSED: readonly Unused[] = [
  { manifest: WEB_MANIFEST, dependency: '@alloc/quick-lru', reason: 'really unused: no file under apps/web imports it' },
  { manifest: WEB_MANIFEST, dependency: '@hookform/resolvers', reason: 'really unused: no file under apps/web imports it' },
  { manifest: WEB_MANIFEST, dependency: '@opentelemetry/api', reason: 'really unused: no file under apps/web imports it' },
  { manifest: WEB_MANIFEST, dependency: '@radix-ui/react-avatar', reason: 'really unused: no file under apps/web imports it' },
  { manifest: WEB_MANIFEST, dependency: '@radix-ui/react-slot', reason: 'really unused: no file under apps/web imports it' },
  { manifest: WEB_MANIFEST, dependency: 'react-hook-form', reason: 'really unused: no file under apps/web imports it' },
  { manifest: WEB_MANIFEST, dependency: 'react-dom', reason: 'required at run time by Next and React, never imported by name in the app code' },
  { manifest: `${PY_MANIFEST} (mcp)`, dependency: 'anyio', reason: 'really unused: no aim_sdk module imports it' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'black', reason: 'development tool run as a command, never imported by the package' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'flake8', reason: 'development tool run as a command, never imported by the package' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'mypy', reason: 'development tool run as a command, never imported by the package' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'pytest', reason: 'development tool run as a command, never imported by the package' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'pytest-cov', reason: 'development tool run as a command, never imported by the package' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'pytest-mock', reason: 'development tool run as a command, never imported by the package' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'responses', reason: 'development tool run as a command, never imported by the package' },
  { manifest: `${PY_MANIFEST} (dev)`, dependency: 'ruff', reason: 'development tool run as a command, never imported by the package' },
];

const REPO_ROOT = resolve(__dirname, '..', '..', '..');
const PY_ROOT = join(REPO_ROOT, 'sdk', 'python');
const TS_ROOT = join(REPO_ROOT, 'sdk', 'typescript');
const WEB_ROOT = join(REPO_ROOT, 'apps', 'web');

const PY_MANIFEST = 'sdk/python/setup.py';
const TS_MANIFEST = 'sdk/typescript/package.json';
const WEB_MANIFEST = 'apps/web/package.json';

/** Where a distribution's name differs from the module it provides (normalised distribution → module). */
const PYTHON_DISTRIBUTION_TO_MODULE: Readonly<Record<string, string>> = {
  pynacl: 'nacl',
  pyjwt: 'jwt',
  pyyaml: 'yaml',
  'liboqs-python': 'oqs',
  'python-dotenv': 'dotenv',
  'python-dateutil': 'dateutil',
};

function normalise(name: string): string {
  return name.toLowerCase().replace(/[-_.]+/g, '-');
}

function rel(path: string): string {
  return relative(REPO_ROOT, path).split(sep).join('/');
}

function walk(dir: string, skip: (name: string) => boolean, out: string[] = []): string[] {
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name);
    const st = lstatSync(path);
    if (st.isSymbolicLink()) continue;
    if (st.isDirectory()) {
      if (!name.startsWith('.') && name !== 'node_modules' && name !== '__pycache__' && !skip(name)) walk(path, skip, out);
    } else if (st.isFile()) {
      out.push(path);
    }
  }
  return out;
}

// ---------------------------------------------------------------- JavaScript

const NODE_SOURCE = /\.(ts|tsx|mts|cts|js|jsx|mjs|cjs)$/;
const TEST_FILE = /\.(test|spec)\.[a-z]+$/;

/** Package names of every module specifier a JS/TS/CSS source names (import, export-from, require, dynamic import, CSS @import/@plugin). */
export function packagesNamed(source: string): Set<string> {
  const code = source.replace(/\/\*[\s\S]*?\*\//g, ' ').replace(/(^|[^:'"`\\])\/\/[^\n]*/g, '$1');
  const specs: string[] = [];
  const patterns = [
    /\b(?:import|export)\s+[^'"`;]*?\bfrom\s*['"]([^'"]+)['"]/g,
    /\bimport\s*['"]([^'"]+)['"]/g,
    /\bimport\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
    /\brequire(?:\.resolve)?\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
    /@(?:import|plugin|config)\s+(?:url\()?['"]([^'"]+)['"]/g,
  ];
  for (const p of patterns) for (const m of code.matchAll(p)) specs.push(m[1]);
  const out = new Set<string>();
  for (const spec of specs) {
    if (spec.startsWith('.') || spec.startsWith('/') || spec.startsWith('node:')) continue;
    const parts = spec.split('/');
    out.add(spec.startsWith('@') ? parts.slice(0, 2).join('/') : parts[0]);
  }
  return out;
}

function readJson(path: string): Record<string, unknown> {
  return JSON.parse(readFileSync(path, 'utf8')) as Record<string, unknown>;
}

function depNames(json: Record<string, unknown>, keys: string[]): string[] {
  return keys.flatMap((k) => {
    const v = json[k];
    return v && typeof v === 'object' ? Object.keys(v) : [];
  });
}

/** A dependency is used when it, or the package a @types/ one types, is named. */
function isUsedJs(dep: string, named: Set<string>): boolean {
  if (named.has(dep)) return true;
  if (dep.startsWith('@types/')) {
    const typed = dep.slice('@types/'.length);
    const pkg = typed.includes('__') ? `@${typed.replace('__', '/')}` : typed;
    return named.has(pkg);
  }
  return false;
}

function namedIn(files: string[]): Set<string> {
  const named = new Set<string>();
  for (const f of files) for (const p of packagesNamed(readFileSync(f, 'utf8'))) named.add(p);
  return named;
}

function scanTypeScript(): { files: number; declared: string[]; unused: Unused[] } {
  const srcRoot = join(TS_ROOT, 'src');
  const files = walk(srcRoot, (n) => n === 'tests' || n === 'test' || n === '__tests__').filter(
    (f) => NODE_SOURCE.test(f) && !/\.d\.(ts|mts|cts)$/.test(f) && !TEST_FILE.test(f),
  );
  const declared = [...new Set(depNames(readJson(join(TS_ROOT, 'package.json')), ['dependencies', 'peerDependencies']))].sort();
  const named = namedIn(files);
  const unused = declared
    .filter((d) => !isUsedJs(d, named))
    .map((dependency) => ({ manifest: TS_MANIFEST, dependency, reason: '' }));
  return { files: files.length, declared, unused };
}

function scanWeb(): { files: number; declared: string[]; unused: Unused[] } {
  const pkg = readJson(join(WEB_ROOT, 'package.json'));
  const declared = [...new Set(depNames(pkg, ['dependencies']))].sort();
  const files = walk(WEB_ROOT, (n) => n === 'tests' || n === '__tests__' || n === 'e2e').filter(
    (f) => /\.(ts|tsx|mts|cts|js|jsx|mjs|cjs|css)$/.test(f) && !/\.d\.(ts|mts|cts)$/.test(f) && !TEST_FILE.test(f),
  );
  const named = namedIn(files);
  // Scripts of package.json: a package named as a command word is used there.
  const scripts = Object.values((pkg.scripts ?? {}) as Record<string, string>).join('\n');
  const words = new Set(scripts.split(/[\s&|;=]+/).filter(Boolean));
  const unused = declared
    .filter((d) => !isUsedJs(d, named) && !words.has(d))
    .map((dependency) => ({ manifest: WEB_MANIFEST, dependency, reason: '' }));
  return { files: files.length, declared, unused };
}

// -------------------------------------------------------------------- Python

function stripPythonComments(source: string): string {
  let out = '';
  let i = 0;
  while (i < source.length) {
    const c = source[i];
    if (c === '#') {
      while (i < source.length && source[i] !== '\n') i++;
    } else if (c === '"' || c === "'") {
      const start = i++;
      while (i < source.length && source[i] !== c && source[i] !== '\n') i += source[i] === '\\' ? 2 : 1;
      i++;
      out += source.slice(start, i);
    } else {
      out += c;
      i++;
    }
  }
  return out;
}

function bracketAfter(text: string, keyword: string, open: '[' | '{'): string {
  const close = open === '[' ? ']' : '}';
  const at = new RegExp(`\\b${keyword}\\s*=\\s*\\${open}`).exec(text);
  if (!at) return '';
  let depth = 0;
  const start = at.index + at[0].length - 1;
  for (let i = start; i < text.length; i++) {
    if (text[i] === open) depth++;
    else if (text[i] === close && --depth === 0) return text.slice(start + 1, i);
  }
  return '';
}

function requirementNames(listText: string): string[] {
  return [...listText.matchAll(/["']([^"']+)["']/g)]
    .map((m) => /^\s*([A-Za-z0-9][A-Za-z0-9._-]*)/.exec(m[1])?.[1])
    .filter((n): n is string => !!n)
    .map(normalise);
}

/** Declared Python dependencies: [label, distribution] where label is "required" or the extra's name. */
export function readPythonDependencies(setupPy: string): Array<{ group: string; dist: string }> {
  const text = stripPythonComments(setupPy);
  const out = requirementNames(bracketAfter(text, 'install_requires', '[')).map((dist) => ({ group: 'required', dist }));
  const extrasText = bracketAfter(text, 'extras_require', '{');
  for (const m of extrasText.matchAll(/["']([^"']+)["']\s*:\s*\[/g)) {
    const start = m.index! + m[0].length - 1;
    let depth = 0;
    let end = start;
    for (let i = start; i < extrasText.length; i++) {
      if (extrasText[i] === '[') depth++;
      else if (extrasText[i] === ']' && --depth === 0) {
        end = i;
        break;
      }
    }
    for (const dist of requirementNames(extrasText.slice(start + 1, end))) out.push({ group: m[1], dist });
  }
  return out;
}

/** Top-level module names a Python source imports (import, from-import, import_module("x")). */
export function pythonModulesNamed(source: string): Set<string> {
  const code = stripPythonComments(source);
  const out = new Set<string>();
  for (const m of code.matchAll(/^[ \t]*from[ \t]+([A-Za-z_]\w*)/gm)) out.add(m[1]);
  for (const m of code.matchAll(/^[ \t]*import[ \t]+([^\n]+)/gm)) {
    for (const part of m[1].split(',')) {
      const n = /^\s*([A-Za-z_]\w*)/.exec(part);
      if (n) out.add(n[1]);
    }
  }
  for (const m of code.matchAll(/\bimport_module\(\s*["']([A-Za-z_]\w*)/g)) out.add(m[1]);
  return out;
}

function moduleOf(dist: string): string {
  return PYTHON_DISTRIBUTION_TO_MODULE[dist] ?? dist.replace(/-/g, '_');
}

function scanPython(): { files: number; declared: string[]; unused: Unused[] } {
  const pkgRoot = join(PY_ROOT, 'aim_sdk');
  const files = walk(pkgRoot, (n) => n === 'tests' || n === 'test').filter(
    (f) => f.endsWith('.py') && !/(^|\/)(test_[^/]*|[^/]*_test|conftest)\.py$/.test(f),
  );
  const named = new Set<string>();
  for (const f of files) for (const n of pythonModulesNamed(readFileSync(f, 'utf8'))) named.add(n);
  const deps = readPythonDependencies(readFileSync(join(PY_ROOT, 'setup.py'), 'utf8'));
  const unused = deps
    .filter((d) => !named.has(moduleOf(d.dist)))
    .map((d) => ({ manifest: `${PY_MANIFEST} (${d.group})`, dependency: d.dist, reason: '' }));
  return { files: files.length, declared: deps.map((d) => `${d.group}:${d.dist}`), unused };
}

// --------------------------------------------------------------------- tests

function key(u: { manifest: string; dependency: string }): string {
  return `${u.manifest} | ${u.dependency}`;
}

export function compareUnused(found: readonly Unused[], known: readonly Unused[]): { unlisted: string[]; stale: string[] } {
  const f = new Set(found.map(key));
  const k = new Set(known.map(key));
  return { unlisted: [...f].filter((x) => !k.has(x)).sort(), stale: [...k].filter((x) => !f.has(x)).sort() };
}

describe('declared runtime dependencies are used by the code', () => {
  const py = scanPython();
  const ts = scanTypeScript();
  const web = scanWeb();
  const found = [...py.unused, ...ts.unused, ...web.unused];

  it('reads at least one dependency and one source file from each manifest', () => {
    expect(existsSync(join(PY_ROOT, 'setup.py'))).toBe(true);
    expect(py.files).toBeGreaterThan(10);
    expect(py.declared).toContain('required:requests');
    expect(py.declared.some((d) => !d.startsWith('required:'))).toBe(true);
    expect(ts.files).toBeGreaterThan(10);
    expect(ts.declared).toContain('js-yaml');
    expect(ts.declared).toContain('express');
    expect(web.files).toBeGreaterThan(10);
    expect(web.declared).toContain('next');
  });

  it('tells used from unused in the sources it reads', () => {
    expect([...packagesNamed(`import a from 'x-pkg/deep';\nconst b = require('@s/y');\nimport('z');\nimport './c';\n/* import q from 'no' */`)].sort()).toEqual(['@s/y', 'x-pkg', 'z']);
    expect([...packagesNamed('@plugin "tw-plug";')]).toEqual(['tw-plug']);
    expect(isUsedJs('@types/express', new Set(['express']))).toBe(true);
    expect(isUsedJs('@types/express', new Set())).toBe(false);
    expect(isUsedJs('@types/babel__core', new Set(['@babel/core']))).toBe(true);
    const deps = readPythonDependencies('setup(install_requires=["PyNaCl>=1", "a_b"], extras_require={"x": ["Rich>=2"]})');
    expect(deps).toEqual([
      { group: 'required', dist: 'pynacl' },
      { group: 'required', dist: 'a-b' },
      { group: 'x', dist: 'rich' },
    ]);
    expect([...pythonModulesNamed('import os, nacl.signing\nfrom rich import x\n# import no\n')].sort()).toEqual(['nacl', 'os', 'rich']);
  });

  it('has no unused dependency beyond the listed ones, and every listed one is still unused and declared', () => {
    const { unlisted, stale } = compareUnused(found, KNOWN_UNUSED);
    expect(unlisted, 'declared but never used; use or remove them, or list them in KNOWN_UNUSED').toEqual([]);
    expect(stale, 'listed but now used or no longer declared; remove them from KNOWN_UNUSED').toEqual([]);
  });

  it('gives every listed dependency a reason', () => {
    for (const u of KNOWN_UNUSED) expect(u.reason.trim().length, key(u)).toBeGreaterThan(10);
  });
});
