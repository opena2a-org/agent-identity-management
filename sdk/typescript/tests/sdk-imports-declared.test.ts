import { describe, it, expect } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { builtinModules } from 'module';
import { join, relative, resolve, sep } from 'path';

/**
 * Every package the shipped code of the Python and TypeScript SDKs imports is
 * one the SDK's own manifest declares, so a person who installs the published
 * package (plain `pip install aim-sdk`, `npm install @opena2a/aim-sdk`) meets
 * no missing-module error. The check itself installs the dev and mcp extras
 * and the devDependencies, which hides such gaps; this test reads the files.
 *
 * Static reading only: no process is started, no network, nothing installed.
 * The Java SDK is left out: an import does not name its artifact.
 *
 * TypeScript SDK (sdk/typescript): for each file under src/ that is not a test
 * (*.test.ts, *.spec.ts, or under a tests/__tests__ folder), the bare package
 * names of its import, export-from, require and dynamic import statements. A
 * relative path, an absolute path and a Node built-in (with or without
 * `node:`) are not packages; a scoped or deep path counts as its package;
 * a statement that is `import type` / `export type` only is erased and left
 * out. Each package must stand in package.json's dependencies,
 * peerDependencies or optionalDependencies. One only in devDependencies, or
 * nowhere, is a gap (rule "ts-undeclared").
 *
 * Python SDK (sdk/python): the declaration is setup.py's install_requires and
 * each extras_require entry. For each module of the package find_packages()
 * ships (aim_sdk, folders with an __init__.py; tests, examples and documents
 * are outside it), the top-level names of its `import x` and `from x import`
 * statements, found after strings and comments are blanked. Relative imports,
 * the package's own name and the standard library are not packages.
 *   - Rule "py-undeclared": the import's distribution is declared neither as
 *     required nor in any extra.
 *   - Rule "py-extra-at-import": starting at aim_sdk/__init__.py and following
 *     the package's own modules through the imports written at column 0 (so
 *     not inside try/except, `if TYPE_CHECKING:`, a function or a class), an
 *     unguarded column-0 import of a distribution declared only in an extra
 *     fails `import aim_sdk` on a plain install.
 *
 * KNOWN_GAPS lists the gaps found when this test was added. An unlisted gap
 * fails, and so does a listed one that no longer exists, so the list only
 * shrinks. No SDK file is changed here.
 */

type Rule = 'ts-undeclared' | 'ts-dev-only' | 'py-undeclared' | 'py-extra-at-import';

interface Gap {
  /** The source file, relative to the repository's root. */
  file: string;
  /** The package or top-level module imported. */
  imported: string;
  rule: Rule;
}

const KNOWN_GAPS: readonly Gap[] = [
  // Not a package to declare: the module of this name Python itself imports at start, if the environment has one.
  { file: 'sdk/python/aim_sdk/_child_start/sitecustomize.py', imported: 'sitecustomize', rule: 'py-undeclared' },
  { file: 'sdk/python/aim_sdk/auto_hooks.py', imported: 'anthropic', rule: 'py-undeclared' },
  { file: 'sdk/python/aim_sdk/auto_hooks.py', imported: 'openai', rule: 'py-undeclared' },
  { file: 'sdk/python/aim_sdk/cli.py', imported: 'urllib3', rule: 'py-undeclared' },
  { file: 'sdk/python/aim_sdk/detection.py', imported: 'importlib_metadata', rule: 'py-undeclared' },
];

const REPO_ROOT = resolve(__dirname, '..', '..', '..');
const TS_ROOT = join(REPO_ROOT, 'sdk', 'typescript');
const PY_ROOT = join(REPO_ROOT, 'sdk', 'python');
const PY_PACKAGE = 'aim_sdk';

/** Where an import name differs from its distribution's name (import name → distribution). */
const PYTHON_IMPORT_TO_DISTRIBUTION: Readonly<Record<string, string>> = {
  nacl: 'pynacl',
  jwt: 'pyjwt',
  yaml: 'pyyaml',
  oqs: 'liboqs-python',
  dotenv: 'python-dotenv',
  dateutil: 'python-dateutil',
};

/** Top-level modules of the Python standard library, held as data (no interpreter is asked). */
const PYTHON_STDLIB = new Set(
  `__future__ _thread abc aifc argparse array ast asynchat asyncio asyncore atexit
  audioop base64 bdb binascii bisect builtins bz2 calendar cgi cgitb chunk cmath cmd
  code codecs codeop collections colorsys compileall concurrent configparser
  contextlib contextvars copy copyreg cProfile crypt csv ctypes curses dataclasses
  datetime dbm decimal difflib dis distutils doctest email encodings ensurepip enum
  errno faulthandler fcntl filecmp fileinput fnmatch fractions ftplib functools gc
  getopt getpass gettext glob graphlib grp gzip hashlib heapq hmac html http idlelib
  imaplib imghdr imp importlib inspect io ipaddress itertools json keyword lib2to3
  linecache locale logging lzma mailbox mailcap marshal math mimetypes mmap
  modulefinder msilib msvcrt multiprocessing netrc nis nntplib ntpath numbers
  operator optparse os ossaudiodev pathlib pdb pickle pickletools pipes pkgutil
  platform plistlib poplib posix posixpath pprint profile pstats pty pwd py_compile
  pyclbr pydoc queue quopri random re readline reprlib resource rlcompleter runpy
  sched secrets select selectors shelve shlex shutil signal site smtpd smtplib
  sndhdr socket socketserver spwd sqlite3 sre_compile sre_constants sre_parse ssl
  stat statistics string stringprep struct subprocess sunau symtable sys sysconfig
  syslog tabnanny tarfile telnetlib tempfile termios textwrap threading time timeit
  tkinter token tokenize tomllib trace traceback tracemalloc tty turtle turtledemo
  types typing unicodedata unittest urllib uu uuid venv warnings wave weakref
  webbrowser winreg winsound wsgiref xdrlib xml xmlrpc zipapp zipfile zipimport zlib
  zoneinfo`
    .split(/\s+/)
    .filter(Boolean),
);

const NODE_BUILTINS = new Set(builtinModules.map((m) => m.replace(/^node:/, '')));

/** PEP 503 normalised name. */
function normalise(name: string): string {
  return name.toLowerCase().replace(/[-_.]+/g, '-');
}

function rel(path: string): string {
  return relative(REPO_ROOT, path).split(sep).join('/');
}

/** Every file under dir, symbolic links not followed, dot folders, node_modules and __pycache__ skipped. */
function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name);
    const st = lstatSync(path);
    if (st.isSymbolicLink()) continue;
    if (st.isDirectory()) {
      if (!name.startsWith('.') && name !== 'node_modules' && name !== '__pycache__') walk(path, out);
    } else if (st.isFile()) {
      out.push(path);
    }
  }
  return out;
}

// ---------------------------------------------------------------- TypeScript

/** Package names of the bare specifiers a TypeScript source imports; type-only statements left out. */
export function jsImports(source: string): string[] {
  const code = source.replace(/\/\*[\s\S]*?\*\//g, ' ').replace(/(^|[^:'"`\\])\/\/[^\n]*/g, '$1');
  const specifiers: string[] = [];
  const fromPattern = /\b(?:import|export)\s+(type\s+)?[^'"`;]*?\bfrom\s*['"]([^'"]+)['"]/g;
  for (const m of code.matchAll(fromPattern)) {
    if (!m[1]) specifiers.push(m[2]);
  }
  const patterns = [
    /\bimport\s*['"]([^'"]+)['"]/g,
    /\bimport\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
    /\brequire\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
  ];
  for (const pattern of patterns) {
    for (const m of code.matchAll(pattern)) specifiers.push(m[1]);
  }
  const found: string[] = [];
  for (const spec of specifiers) {
    if (spec.startsWith('.') || spec.startsWith('/') || spec.startsWith('node:')) continue;
    const parts = spec.split('/');
    const pkg = spec.startsWith('@') ? parts.slice(0, 2).join('/') : parts[0];
    if (NODE_BUILTINS.has(pkg)) continue;
    found.push(pkg);
  }
  return found;
}

function isTsSourceFile(path: string): boolean {
  const relPath = relative(join(TS_ROOT, 'src'), path).split(sep);
  if (!/\.(ts|mts|cts|tsx|js|mjs|cjs|jsx)$/.test(path) || /\.d\.(ts|mts|cts)$/.test(path)) return false;
  if (/\.(test|spec)\.[a-z]+$/.test(path)) return false;
  return !relPath.slice(0, -1).some((seg) => seg === 'tests' || seg === 'test' || seg === '__tests__');
}

interface TsDeclared {
  shipped: Set<string>;
  dev: Set<string>;
}

function readPackageJson(): TsDeclared {
  const json = JSON.parse(readFileSync(join(TS_ROOT, 'package.json'), 'utf8')) as Record<string, unknown>;
  const names = (key: string): string[] => {
    const deps = json[key];
    return deps && typeof deps === 'object' ? Object.keys(deps) : [];
  };
  return {
    shipped: new Set(['dependencies', 'peerDependencies', 'optionalDependencies'].flatMap(names)),
    dev: new Set(names('devDependencies')),
  };
}

function scanTypeScript(): { files: number; imports: number; gaps: Gap[]; declared: TsDeclared } {
  const declared = readPackageJson();
  const files = walk(join(TS_ROOT, 'src')).filter(isTsSourceFile);
  const gaps: Gap[] = [];
  let imports = 0;
  for (const file of files) {
    const unique = [...new Set(jsImports(readFileSync(file, 'utf8')))].sort();
    imports += unique.length;
    for (const imported of unique) {
      if (declared.shipped.has(imported)) continue;
      gaps.push({ file: rel(file), imported, rule: declared.dev.has(imported) ? 'ts-dev-only' : 'ts-undeclared' });
    }
  }
  return { files: files.length, imports, gaps, declared };
}

// -------------------------------------------------------------------- Python

interface Statement {
  text: string;
  /** Column of the statement's first character. */
  column: number;
}

/** Python source with strings and comments blanked, bracketed and continued lines joined, split into statements. */
export function pythonStatements(source: string): Statement[] {
  let code = '';
  let i = 0;
  const n = source.length;
  while (i < n) {
    const c = source[i];
    if (c === '#') {
      while (i < n && source[i] !== '\n') i++;
      continue;
    }
    if (c === '"' || c === "'") {
      const triple = source.startsWith(c.repeat(3), i);
      const quote = triple ? c.repeat(3) : c;
      i += quote.length;
      code += ' ';
      while (i < n) {
        if (source[i] === '\\') {
          i += 2;
          continue;
        }
        if (source.startsWith(quote, i)) {
          i += quote.length;
          break;
        }
        if (!triple && source[i] === '\n') break;
        if (source[i] === '\n') code += '\n';
        i++;
      }
      code += ' ';
      continue;
    }
    code += c;
    i++;
  }
  const raw: string[] = [];
  let depth = 0;
  let current = '';
  for (let j = 0; j < code.length; j++) {
    const c = code[j];
    if (c === '(' || c === '[' || c === '{') depth++;
    else if (c === ')' || c === ']' || c === '}') depth = Math.max(0, depth - 1);
    if (c === '\\' && code[j + 1] === '\n') {
      current += ' ';
      j++;
      continue;
    }
    if ((c === '\n' && depth === 0) || c === ';') {
      raw.push(c === ';' ? ';' + current : current);
      current = '';
      continue;
    }
    current += c === '\n' ? ' ' : c;
  }
  raw.push(current);
  const out: Statement[] = [];
  let afterSemicolon = false;
  for (const r of raw) {
    // A statement after `;` shares its line; treat it as indented unless the line began at column 0.
    const text = r.replace(/^;/, '');
    const column = /^\s*/.exec(text)![0].length;
    if (text.trim()) out.push({ text: text.trim(), column: afterSemicolon || r.startsWith(';') ? 1 : column });
    afterSemicolon = false;
  }
  return out;
}

interface PyImport {
  /** Dotted module, relative imports resolved against the importing module; null when it climbs out of the package. */
  module: string | null;
  /** Names after `from module import` (empty for a plain import). */
  names: string[];
  relative: boolean;
  column: number;
}

/** The imports of a Python source; `modulePackage` is the dotted package the file sits in. */
export function pythonImportRefs(source: string, modulePackage: string): PyImport[] {
  const found: PyImport[] = [];
  for (const { text, column } of pythonStatements(source)) {
    const body = text.replace(/^(?:try|else|finally|except\b[^:]*|if\b[^:]*|elif\b[^:]*|with\b[^:]*|def\b[^:]*|for\b[^:]*|while\b[^:]*)\s*:\s*/, '');
    const compound = body !== text;
    const col = compound ? Math.max(column, 1) : column;
    const from = /^from\s+(\.*)([A-Za-z_][\w.]*)?\s+import\s+(.+)$/.exec(body);
    if (from) {
      const names = from[3].replace(/[()]/g, ' ').split(',').map((s) => /^\s*([A-Za-z_]\w*|\*)/.exec(s)?.[1]).filter((s): s is string => !!s);
      const level = from[1].length;
      let module: string | null;
      if (level === 0) module = from[2] ?? null;
      else {
        const base = modulePackage.split('.');
        const up = base.slice(0, Math.max(0, base.length - (level - 1)));
        module = level - 1 > base.length - 1 ? null : [...up, ...(from[2] ? [from[2]] : [])].join('.');
      }
      found.push({ module, names, relative: level > 0, column: col });
      continue;
    }
    const plain = /^import\s+(.+)$/.exec(body);
    if (plain) {
      for (const part of plain[1].split(',')) {
        const m = /^\s*([A-Za-z_][\w.]*)/.exec(part);
        if (m) found.push({ module: m[1], names: [], relative: false, column: col });
      }
    }
  }
  return found;
}

/** Top-level names of the absolute imports in a Python source. */
export function pythonImports(source: string): string[] {
  return pythonImportRefs(source, PY_PACKAGE)
    .filter((r) => !r.relative && r.module)
    .map((r) => r.module!.split('.')[0]);
}

/** The text with comments removed, strings kept. */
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

/** The bracketed text after `keyword=` in setup.py, brackets matched. */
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

function requirementDistributions(listText: string): string[] {
  return [...listText.matchAll(/["']([^"']+)["']/g)]
    .map((m) => /^\s*([A-Za-z0-9][A-Za-z0-9._-]*)/.exec(m[1])?.[1])
    .filter((n): n is string => !!n)
    .map(normalise);
}

interface PyDeclared {
  required: Set<string>;
  extras: Map<string, Set<string>>;
  /** Distributions declared in an extra and not as required. */
  extraOnly: Set<string>;
  all: Set<string>;
}

function readPythonDeclaration(): PyDeclared {
  const setupPy = join(PY_ROOT, 'setup.py');
  const pyproject = join(PY_ROOT, 'pyproject.toml');
  if (!existsSync(setupPy)) {
    throw new Error(`sdk/python has no setup.py (${existsSync(pyproject) ? 'pyproject.toml is not read by this test' : 'no pyproject.toml either'})`);
  }
  const text = stripPythonComments(readFileSync(setupPy, 'utf8'));
  const required = new Set(requirementDistributions(bracketAfter(text, 'install_requires', '[')));
  const extrasText = bracketAfter(text, 'extras_require', '{');
  const extras = new Map<string, Set<string>>();
  for (const m of extrasText.matchAll(/["']([^"']+)["']\s*:\s*\[/g)) {
    const listStart = m.index! + m[0].length - 1;
    let depth = 0;
    let end = listStart;
    for (let i = listStart; i < extrasText.length; i++) {
      if (extrasText[i] === '[') depth++;
      else if (extrasText[i] === ']' && --depth === 0) {
        end = i;
        break;
      }
    }
    extras.set(m[1], new Set(requirementDistributions(extrasText.slice(listStart + 1, end))));
  }
  const all = new Set(required);
  const extraOnly = new Set<string>();
  for (const set of extras.values()) {
    for (const d of set) {
      all.add(d);
      if (!required.has(d)) extraOnly.add(d);
    }
  }
  return { required, extras, extraOnly, all };
}

interface PyModule {
  /** Dotted module name. */
  name: string;
  file: string;
  /** Dotted package the file sits in. */
  pkg: string;
}

/** The modules of the package find_packages() ships: .py files in folders that hold an __init__.py, from the package root down. */
function shippedPythonModules(): PyModule[] {
  const root = join(PY_ROOT, PY_PACKAGE);
  const modules: PyModule[] = [];
  const visit = (dir: string, dotted: string): void => {
    if (!existsSync(join(dir, '__init__.py'))) return;
    for (const name of readdirSync(dir).sort()) {
      const path = join(dir, name);
      const st = lstatSync(path);
      if (st.isSymbolicLink()) continue;
      if (st.isDirectory()) {
        if (name !== '__pycache__' && !name.startsWith('.') && name !== 'tests') visit(path, `${dotted}.${name}`);
      } else if (st.isFile() && name.endsWith('.py')) {
        modules.push({ name: name === '__init__.py' ? dotted : `${dotted}.${name.slice(0, -3)}`, file: path, pkg: dotted });
      }
    }
  };
  visit(root, PY_PACKAGE);
  return modules;
}

function distributionOf(imported: string): string {
  return normalise(PYTHON_IMPORT_TO_DISTRIBUTION[imported] ?? imported);
}

function scanPython(): { modules: number; imports: number; gaps: Gap[]; declared: PyDeclared; loaded: Set<string> } {
  const declared = readPythonDeclaration();
  const modules = shippedPythonModules();
  const byName = new Map(modules.map((m) => [m.name, m]));
  const refs = new Map(modules.map((m) => [m.name, pythonImportRefs(readFileSync(m.file, 'utf8'), m.pkg)]));
  const gaps: Gap[] = [];
  let imports = 0;
  const isThirdParty = (top: string): boolean => top !== PY_PACKAGE && !PYTHON_STDLIB.has(top);

  // Rule one.
  for (const m of modules) {
    const tops = new Set<string>();
    for (const r of refs.get(m.name)!) {
      if (!r.relative && r.module) tops.add(r.module.split('.')[0]);
    }
    for (const top of [...tops].filter(isThirdParty).sort()) {
      imports++;
      if (!declared.all.has(distributionOf(top))) gaps.push({ file: rel(m.file), imported: top, rule: 'py-undeclared' });
    }
  }

  // Rule two: the modules `import aim_sdk` loads, through unguarded column-0 imports.
  const loaded = new Set<string>();
  const queue: string[] = [PY_PACKAGE];
  const load = (name: string): void => {
    // Importing a.b.c loads a and a.b first.
    const parts = name.split('.');
    for (let k = 1; k <= parts.length; k++) {
      const part = parts.slice(0, k).join('.');
      if (byName.has(part) && !loaded.has(part)) {
        loaded.add(part);
        queue.push(part);
      }
    }
  };
  load(PY_PACKAGE);
  while (queue.length > 0) {
    const name = queue.pop()!;
    for (const r of refs.get(name)!) {
      if (r.column !== 0 || !r.module) continue;
      if (r.module.split('.')[0] !== PY_PACKAGE) continue;
      load(r.module);
      for (const n of r.names) load(`${r.module}.${n}`);
    }
  }
  const seen = new Set<string>();
  for (const name of [...loaded].sort()) {
    const m = byName.get(name)!;
    for (const r of refs.get(name)!) {
      if (r.column !== 0 || r.relative || !r.module) continue;
      const top = r.module.split('.')[0];
      if (!isThirdParty(top)) continue;
      const dist = distributionOf(top);
      const key = `${m.file}|${top}`;
      if (declared.extraOnly.has(dist) && !seen.has(key)) {
        seen.add(key);
        gaps.push({ file: rel(m.file), imported: top, rule: 'py-extra-at-import' });
      }
    }
  }
  return { modules: modules.length, imports, gaps, declared, loaded };
}

// --------------------------------------------------------------------- tests

function gapKey(g: Gap): string {
  return `${g.file} | import ${g.imported} | ${g.rule}`;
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

describe('the SDKs import only packages their manifests declare', () => {
  const ts = scanTypeScript();
  const py = scanPython();
  const found = [...ts.gaps, ...py.gaps];

  it('reads a non-empty set of TypeScript imports and declared dependencies', () => {
    expect(ts.files).toBeGreaterThan(10);
    expect(ts.imports).toBeGreaterThan(0);
    expect(ts.declared.shipped.size).toBeGreaterThan(0);
    expect(ts.declared.shipped.has('js-yaml')).toBe(true);
    expect(ts.declared.dev.has('vitest')).toBe(true);
  });

  it('reads a non-empty set of Python imports and declared dependencies', () => {
    expect(py.modules).toBeGreaterThan(10);
    expect(py.imports).toBeGreaterThan(0);
    expect(py.declared.required.has('requests')).toBe(true);
    expect(py.declared.extras.has('mcp')).toBe(true);
    expect(py.declared.extras.size).toBeGreaterThan(0);
    expect(py.loaded.has(PY_PACKAGE)).toBe(true);
    // aim_sdk/__init__.py loads its other modules lazily, so a plain import loads that file alone today.
  });

  it('tells type-only, relative and built-in imports from packages', () => {
    const src = `import type { A } from 'x-type';\nimport { b } from '@scope/pkg/deep';\nimport fs from 'node:fs';\nimport p from 'path';\nimport { c } from './c';\nconst d = require('d-pkg/sub');\nawait import('e-pkg');\nexport * from 'f-pkg';\n`;
    expect(jsImports(src).sort()).toEqual(['@scope/pkg', 'd-pkg', 'e-pkg', 'f-pkg']);
    const refs = pythonImportRefs('import os\nfrom yaml import x\ntry:\n    import rich\nexcept ImportError:\n    pass\nfrom .a import b\n', 'aim_sdk');
    expect(refs.map((r) => [r.module, r.column])).toEqual([['os', 0], ['yaml', 0], ['rich', 4], ['aim_sdk.a', 0]]);
  });

  it('has no gap beyond the listed ones, and every listed gap still exists', () => {
    const { unlisted, stale } = compareGaps(found, KNOWN_GAPS);
    expect(unlisted, 'imports the SDK manifest does not declare; declare them, or list them in KNOWN_GAPS').toEqual([]);
    expect(stale, 'listed gaps that no longer exist; remove them from KNOWN_GAPS').toEqual([]);
  });
});
