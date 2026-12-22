import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, posix, resolve } from 'path';

/**
 * Modules the Python SDK's shipped code imports from its own package are
 * modules the SDK's manifest puts in the built package.
 *
 * The check runs the Python tests from sdk/python, where every directory is
 * importable: a subpackage directory without an __init__.py imports there as a
 * namespace package, a package the manifest's list or find_packages patterns
 * leave out is still on disk, and an import of a module that does not exist
 * behind try/except falls back quietly. A person who installed the built
 * package meets ImportError instead. manifest-packaged-entry-points.test.ts
 * holds the console scripts and sdk-runtime-data-files-packaged.test.ts the
 * data files; this holds the imports between them. Reads the tree only (no
 * build, no install, no network, no Python process).
 *
 *   1. Packaging (sdk/python/setup.py; pyproject.toml and setup.cfg must not
 *      exist, as this does not read them): `packages=[...]` as written, or
 *      find_packages(include=..., exclude=...) with its discovery rule: from
 *      the setup.py folder down, a directory is a package only when it holds
 *      an __init__.py and has no dot in its name, and the search does not go
 *      below a directory that is not a package. The wheel carries the *.py
 *      files directly inside each package directory (build_py).
 *   2. Shipped source: every *.py file below the folders of the top-level
 *      packages the manifest ships (aim_sdk), __pycache__ aside, including
 *      files in a subfolder that is not itself packaged. Tests and examples
 *      live outside those folders.
 *   3. Imports, found after strings and comments are blanked, at any
 *      indentation, so inside functions, classes, try/except and
 *      `if TYPE_CHECKING:` too: `import aim_sdk.x`, `from aim_sdk.x import y`,
 *      `from . import y`, `from .x import y` and `from ..x import y`. A name
 *      after `import` in a from-import is a module too when the tree holds a
 *      module or package of that name; otherwise it is an attribute and only
 *      its module is checked. importlib.import_module of a literal
 *      `"aim_sdk.x"` or `f"{__name__}.x"` counts, as do the modules of the
 *      lazy-export map aim_sdk/__init__.py loads with
 *      `import_module(f"{__name__}.{module}")` (the keys of _EXPORTS and the
 *      modules of _ALIASES).
 *   4. Each imported module must be a file `a/b/c.py` whose package `a.b` is
 *      shipped, or a directory `a/b/c/` with an __init__.py that is a shipped
 *      package, and every package above it must be shipped too.
 *
 * KNOWN_GAPS lists the gaps present today with the importing file, the module
 * and why. A gap not listed fails, and a listed gap that no longer exists
 * fails too.
 */

const REPO = resolve(__dirname, '..', '..', '..');
const PY_ROOT = 'sdk/python';

interface Gap {
  /** Importing file, relative to the repository root. */
  file: string;
  /** Dotted module name the import resolves to. */
  module: string;
  /** Why the built package lacks it. */
  reason: string;
}

/**
 * Gaps found when this test was added. None: every module the shipped code
 * imports from aim_sdk is a file or package directory that find_packages
 * ships. Do not mend a gap in sdk/python from here; list it.
 */
const KNOWN_GAPS: Gap[] = [];

// ---------------------------------------------------------------------------
// Tree: files on disk, or a planted example in memory.
// ---------------------------------------------------------------------------

interface Tree {
  isFile(path: string): boolean;
  /** Names of the subdirectories and files of `dir`. */
  list(dir: string): { dirs: string[]; files: string[] };
  read(path: string): string;
}

function diskTree(root: string): Tree {
  return {
    isFile: (p) => existsSync(join(root, p)) && statSync(join(root, p)).isFile(),
    list: (dir) => {
      const entries = readdirSync(join(root, dir), { withFileTypes: true });
      return {
        dirs: entries.filter((e) => e.isDirectory()).map((e) => e.name).sort(),
        files: entries.filter((e) => e.isFile()).map((e) => e.name).sort(),
      };
    },
    read: (p) => readFileSync(join(root, p), 'utf8'),
  };
}

function memoryTree(files: Record<string, string>): Tree {
  const paths = Object.keys(files);
  return {
    isFile: (p) => p in files,
    list: (dir) => {
      const dirs = new Set<string>();
      const names = new Set<string>();
      for (const p of paths) {
        if (!p.startsWith(dir + '/')) continue;
        const rest = p.slice(dir.length + 1).split('/');
        (rest.length === 1 ? names : dirs).add(rest[0]);
      }
      return { dirs: [...dirs].sort(), files: [...names].sort() };
    },
    read: (p) => files[p],
  };
}

// ---------------------------------------------------------------------------
// Packaging: what setup.py ships.
// ---------------------------------------------------------------------------

interface Packaging {
  /** Dotted names of the packages the wheel carries. */
  packages: Set<string>;
  /** Packaging forms in setup.py this checker does not read. */
  unread: string[];
}

/** fnmatch pattern as find_packages applies it to a dotted package name. */
function fnmatch(pattern: string): RegExp {
  const body = pattern.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.');
  return new RegExp(`^${body}$`);
}

function stringList(text: string | undefined): string[] {
  return [...(text ?? '').matchAll(/["']([^"']+)["']/g)].map((m) => m[1]);
}

function packaging(tree: Tree, root: string): Packaging {
  const setup = blankPython(tree.read(`${root}/setup.py`));
  const raw = tree.read(`${root}/setup.py`);
  const unread: string[] = [];
  for (const form of ['package_dir', 'py_modules', 'find_namespace_packages', 'ext_modules', 'where']) {
    if (new RegExp(`\\b${form}\\b`).test(setup)) unread.push(form);
  }
  const packages = new Set<string>();
  // Arguments are read from the raw text at the positions the blanked text
  // finds as code, so a string that merely mentions packages= is not read.
  const explicit = /\bpackages\s*=\s*\[/.exec(setup);
  const found = /\bpackages\s*=\s*find_packages\s*\(/.exec(setup);
  if (explicit) {
    const close = setup.indexOf(']', explicit.index);
    for (const name of stringList(raw.slice(explicit.index, close))) packages.add(name);
  } else if (found) {
    const open = found.index + found[0].length;
    const close = matchingParen(setup, open - 1);
    const args = raw.slice(open, close);
    const argsCode = setup.slice(open, close);
    const listArg = (name: string) => {
      const m = new RegExp(`\\b${name}\\s*=\\s*[\\[(]`).exec(argsCode);
      if (!m) return undefined;
      const end = argsCode.slice(m.index).search(/[\])]/);
      return stringList(args.slice(m.index, m.index + end));
    };
    const include = (listArg('include') ?? ['*']).map(fnmatch);
    const exclude = (listArg('exclude') ?? []).map(fnmatch);
    // setuptools' PackageFinder: walk from `where`, skip a directory with a
    // dot in its name or without __init__.py and everything below it.
    const walk = (dir: string, prefix: string) => {
      for (const name of tree.list(dir).dirs) {
        const sub = `${dir}/${name}`;
        if (name.includes('.') || !tree.isFile(`${sub}/__init__.py`)) continue;
        const pkg = prefix ? `${prefix}.${name}` : name;
        if (include.some((re) => re.test(pkg)) && !exclude.some((re) => re.test(pkg))) packages.add(pkg);
        walk(sub, pkg);
      }
    };
    walk(root, '');
  } else if (/\bpackages\s*=/.test(setup)) {
    unread.push('packages');
  }
  return { packages, unread };
}

function matchingParen(code: string, open: number): number {
  let depth = 0;
  for (let i = open; i < code.length; i++) {
    if ('([{'.includes(code[i])) depth++;
    else if (')]}'.includes(code[i]) && --depth === 0) return i;
  }
  return code.length;
}

// ---------------------------------------------------------------------------
// Python source: strings and comments blanked, imports read.
// ---------------------------------------------------------------------------

/** The source with every comment and the text of every string literal replaced by spaces; newlines and quotes kept. */
export function blankPython(source: string): string {
  const out = source.split('');
  let i = 0;
  const blank = (from: number, to: number) => {
    for (let k = from; k < to; k++) if (out[k] !== '\n') out[k] = ' ';
  };
  while (i < source.length) {
    const c = source[i];
    if (c === '#') {
      const end = source.indexOf('\n', i);
      const stop = end < 0 ? source.length : end;
      blank(i, stop);
      i = stop;
    } else if (c === '"' || c === "'") {
      const triple = source.startsWith(c.repeat(3), i);
      const quote = triple ? c.repeat(3) : c;
      // A raw string keeps its backslashes, but a backslash still stops the quote after it from ending the string.
      let j = i + quote.length;
      while (j < source.length) {
        if (source[j] === '\\') {
          j += 2;
          continue;
        }
        if (!triple && source[j] === '\n') break;
        if (source.startsWith(quote, j)) break;
        j++;
      }
      blank(i + quote.length, Math.min(j, source.length));
      i = Math.min(j + (source.startsWith(quote, j) ? quote.length : 0), source.length);
      if (i === j) i++;
    } else {
      i++;
    }
  }
  return out.join('');
}

interface Statement {
  line: number;
  text: string;
}

/** Logical statements of blanked source: bracketed and backslash-continued lines joined, `;` split, a leading `try:`, `else:` or other block header dropped. */
function statements(code: string): Statement[] {
  const out: Statement[] = [];
  let depth = 0;
  let current = '';
  let start = 1;
  let line = 1;
  const flush = () => {
    for (const part of current.split(';')) {
      const text = part.trim();
      if (text) out.push({ line: start, text });
    }
    current = '';
  };
  for (let i = 0; i < code.length; i++) {
    const c = code[i];
    if (c === '\n') {
      line++;
      if (depth > 0) {
        current += ' ';
        continue;
      }
      if (current.endsWith('\\')) {
        current = current.slice(0, -1) + ' ';
        continue;
      }
      flush();
      start = line;
      continue;
    }
    if (!current.trim()) start = line;
    if ('([{'.includes(c)) depth++;
    else if (')]}'.includes(c)) depth = Math.max(0, depth - 1);
    current += c;
  }
  flush();
  return out;
}

export interface Import {
  file: string;
  line: number;
  /** Dotted module the import names, resolved against the file's package. */
  module: string;
  /** How the import was written, for a reader of a failure. */
  written: string;
}

/** The package of a file below `root`: its folder, dotted. */
function packageOf(file: string, root: string): string[] {
  return posix.dirname(file.slice(root.length + 1)).split('/').filter((p) => p !== '.');
}

function moduleExists(tree: Tree, root: string, module: string): boolean {
  const path = `${root}/${module.replace(/\./g, '/')}`;
  return tree.isFile(`${path}.py`) || tree.isFile(`${path}/__init__.py`) || isDir(tree, path);
}

function isDir(tree: Tree, path: string): boolean {
  const slash = path.lastIndexOf('/');
  try {
    return tree.list(path.slice(0, slash)).dirs.includes(path.slice(slash + 1));
  } catch {
    return false;
  }
}

/** Every import of the SDK's own packages in `file`. */
export function ownImports(tree: Tree, root: string, file: string, own: Set<string>): Import[] {
  const raw = tree.read(file);
  const code = blankPython(raw);
  const pkg = packageOf(file, root);
  const out: Import[] = [];
  const add = (line: number, module: string, written: string) => out.push({ file, line, module, written });
  const relative = (dots: number, rest: string): string => {
    const base = dots - 1 <= pkg.length ? pkg.slice(0, pkg.length - (dots - 1)) : [];
    if (dots - 1 > pkg.length || base.length === 0) return `${'.'.repeat(dots)}${rest}`;
    return [...base, ...(rest ? [rest] : [])].join('.');
  };

  for (const { line, text } of statements(code)) {
    // Drop a block header written on the same line (`try: import x`, `if a: from . import b`).
    const stmt = text.replace(/^(?:(?:try|else|finally|except\b[^:]*|if\b[^:]*|elif\b[^:]*|with\b[^:]*|for\b[^:]*|while\b[^:]*)\s*:\s*)+/, '');
    const plain = /^import\s+(.+)$/.exec(stmt);
    if (plain) {
      for (const part of plain[1].split(',')) {
        const name = part.trim().split(/\s+as\s+/)[0].trim();
        if (own.has(name.split('.')[0])) add(line, name, `import ${name}`);
      }
      continue;
    }
    const from = /^from\s+(\.*)\s*([\w.]*)\s+import\s+(.+)$/.exec(stmt);
    if (!from) continue;
    const [, dots, rest, names] = from;
    let module: string;
    if (dots) module = relative(dots.length, rest);
    else if (own.has(rest.split('.')[0])) module = rest;
    else continue;
    const written = `from ${dots}${rest} import ${names.replace(/[()]/g, '').replace(/\s+/g, ' ').trim()}`;
    add(line, module, written);
    if (module.startsWith('.')) continue;
    for (const part of names.replace(/[()]/g, '').split(',')) {
      const name = part.trim().split(/\s+as\s+/)[0].trim();
      if (/^\w+$/.test(name) && moduleExists(tree, root, `${module}.${name}`)) add(line, `${module}.${name}`, written);
    }
  }

  // importlib.import_module with a literal own module, or f"{__name__}.x".
  const lineAt = (index: number) => raw.slice(0, index).split('\n').length;
  for (const m of raw.matchAll(/\bimport_module\s*\(\s*(f?)["']([^"']*)["']/g)) {
    if (code.slice(m.index!, m.index! + 'import_module'.length) !== 'import_module') continue;
    const [, isF, target] = m;
    const self = posix.basename(file) === '__init__.py' ? pkg.join('.') : [...pkg, posix.basename(file, '.py')].join('.');
    const name = isF ? target.replace(/^\{__name__\}/, self) : target;
    if (/[{}]/.test(name)) {
      // f"{__name__}.{module}" over the lazy-export map.
      if (/^\{__name__\}\.\{\w+\}$/.test(target)) {
        for (const lazy of lazyExportModules(raw)) add(lineAt(m.index!), `${self}.${lazy}`, `import_module(f"{__name__}.{${lazy}}")`);
      }
      continue;
    }
    if (own.has(name.split('.')[0])) add(lineAt(m.index!), name, `import_module("${name}")`);
  }
  return out;
}

/** Module names in the `_EXPORTS` keys and `_ALIASES` values of a lazy-export __init__.py. */
export function lazyExportModules(raw: string): string[] {
  const modules = new Set<string>();
  const exportsAt = raw.search(/^_EXPORTS\s*=\s*\{/m);
  if (exportsAt >= 0) {
    const open = raw.indexOf('{', exportsAt);
    const body = raw.slice(open + 1, matchingParen(blankPython(raw), open));
    for (const m of body.matchAll(/^ {4}["']([\w.]+)["']\s*:/gm)) modules.add(m[1]);
  }
  const aliases = /^_ALIASES\s*=\s*\{([^}]*)\}/m.exec(raw);
  if (aliases) for (const m of aliases[1].matchAll(/:\s*\(\s*["']([\w.]+)["']/g)) modules.add(m[1]);
  return [...modules];
}

// ---------------------------------------------------------------------------
// The rule.
// ---------------------------------------------------------------------------

/** Every *.py below `dir`, __pycache__ and dotted folders aside. */
function pythonFiles(tree: Tree, dir: string): string[] {
  const { dirs, files } = tree.list(dir);
  return [
    ...files.filter((f) => f.endsWith('.py')).map((f) => `${dir}/${f}`),
    ...dirs.filter((d) => d !== '__pycache__' && !d.includes('.')).flatMap((d) => pythonFiles(tree, `${dir}/${d}`)),
  ];
}

/** Why `module` is not in the built package, or undefined when it is. */
function whyNotPackaged(tree: Tree, root: string, module: string, shipped: Set<string>): string | undefined {
  if (module.startsWith('.')) return 'the relative import climbs above the top-level package';
  const parts = module.split('.');
  const path = `${root}/${parts.join('/')}`;
  for (let i = 1; i < parts.length; i++) {
    const pkg = parts.slice(0, i).join('.');
    if (shipped.has(pkg)) continue;
    const dir = `${root}/${parts.slice(0, i).join('/')}`;
    if (isDir(tree, dir) && !tree.isFile(`${dir}/__init__.py`)) {
      return `${pkg} has no __init__.py: it imports from the source tree as a namespace package, and find_packages does not ship it`;
    }
    if (!isDir(tree, dir)) return `no package ${pkg} in the tree`;
    return `package ${pkg} is not among the packages setup.py ships`;
  }
  const parent = parts.slice(0, -1).join('.');
  if (tree.isFile(`${path}/__init__.py`)) {
    return shipped.has(module) ? undefined : `package ${module} is not among the packages setup.py ships`;
  }
  if (tree.isFile(`${path}.py`)) {
    return parts.length === 1 || shipped.has(parent) ? undefined : `package ${parent} is not among the packages setup.py ships`;
  }
  if (isDir(tree, path)) {
    return `${module} has no __init__.py: it imports from the source tree as a namespace package, and find_packages does not ship it`;
  }
  return `no ${path.slice(root.length + 1)}.py or ${path.slice(root.length + 1)}/__init__.py in the tree`;
}

export interface Result {
  packaging: Packaging;
  files: string[];
  imports: Import[];
  gaps: Gap[];
}

export function analyse(tree: Tree, root: string): Result {
  const pk = packaging(tree, root);
  const top = new Set([...pk.packages].map((p) => p.split('.')[0]));
  const files = [...top].sort().flatMap((t) => pythonFiles(tree, `${root}/${t}`));
  const imports = files.flatMap((f) => ownImports(tree, root, f, top));
  const gaps: Gap[] = [];
  const seen = new Set<string>();
  for (const imp of imports) {
    const reason = whyNotPackaged(tree, root, imp.module, pk.packages);
    const key = `${imp.file} ${imp.module}`;
    if (reason && !seen.has(key)) {
      seen.add(key);
      gaps.push({ file: imp.file, module: imp.module, reason });
    }
  }
  return { packaging: pk, files, imports, gaps };
}

const gapKey = (g: Gap) => `${g.file} -> ${g.module}`;
const describeGap = (g: Gap) => `${gapKey(g)}: ${g.reason}`;

describe('modules the Python SDK imports from its own package are packaged', () => {
  const tree = diskTree(REPO);
  const result = analyse(tree, PY_ROOT);

  it('reads the packaging from setup.py alone, in forms this checker reads', () => {
    expect([`${PY_ROOT}/pyproject.toml`, `${PY_ROOT}/setup.cfg`].filter((f) => tree.isFile(f))).toEqual([]);
    expect(tree.isFile(`${PY_ROOT}/setup.py`)).toBe(true);
    expect(result.packaging.unread).toEqual([]);
    expect(result.packaging.packages.has('aim_sdk')).toBe(true);
    expect([...result.packaging.packages].filter((p) => p === 'tests' || p.startsWith('tests.'))).toEqual([]);
  });

  it('finds imports of the SDK\'s own package to measure, absolute, relative and lazy', () => {
    console.log(
      `${result.files.length} shipped file(s), ${result.packaging.packages.size} package(s), ${result.imports.length} own-package import(s), ${new Set(result.imports.map((i) => i.module)).size} module(s)`,
    );
    expect(result.files).toContain(`${PY_ROOT}/aim_sdk/__init__.py`);
    expect(result.imports.some((i) => i.written.startsWith('from .'))).toBe(true);
    expect(result.imports.some((i) => /^(from|import) aim_sdk\b/.test(i.written))).toBe(true);
    expect(result.imports.some((i) => i.written.startsWith('import_module('))).toBe(true);
  });

  it('every own module imported is in the tree and packaged, known gaps aside', () => {
    const known = new Set(KNOWN_GAPS.map(gapKey));
    expect(result.gaps.filter((g) => !known.has(gapKey(g))).map(describeGap)).toEqual([]);
  });

  it('every known gap still exists', () => {
    const found = new Set(result.gaps.map(gapKey));
    expect(KNOWN_GAPS.filter((g) => !found.has(gapKey(g))).map(describeGap)).toEqual([]);
  });

  describe('the rule on a planted example in memory', () => {
    const setup = 'from setuptools import setup, find_packages\nsetup(name="p", packages=find_packages(exclude=["tests", "tests.*", "pkg.internal"]))\n';
    const planted = (extra: Record<string, string> = {}) =>
      memoryTree({
        'sdk/python/setup.py': setup,
        'sdk/python/pkg/__init__.py': [
          '"""import pkg.in_a_docstring is not code."""',
          'from .core import run  # from .in_a_comment import nothing',
          'try:',
          '    from .optional import extra',
          'except ImportError:',
          '    extra = None',
          '',
        ].join('\n'),
        'sdk/python/pkg/core.py': [
          'def run():',
          '    import pkg.helpers.text',
          '    from . import internal',
          '    from pkg import (',
          '        sub,',
          '        core,',
          '    )',
          '    return internal, sub, core',
          '',
        ].join('\n'),
        'sdk/python/pkg/helpers/text.py': '',
        'sdk/python/pkg/internal/__init__.py': '',
        'sdk/python/pkg/sub/__init__.py': 'from ..core import run\n',
        'sdk/python/tests/__init__.py': 'from pkg.ghost import x\n',
        ...extra,
      });

    it('reports a missing module behind try/except, a folder without __init__.py and an excluded package', () => {
      const r = analyse(planted(), PY_ROOT);
      expect([...r.packaging.packages].sort()).toEqual(['pkg', 'pkg.sub']);
      expect(r.imports.map((i) => i.module).sort()).toEqual([
        'pkg',
        'pkg',
        'pkg.core',
        'pkg.core',
        'pkg.core',
        'pkg.helpers.text',
        'pkg.internal',
        'pkg.optional',
        'pkg.sub',
      ]);
      expect(r.gaps.map(describeGap)).toEqual([
        'sdk/python/pkg/__init__.py -> pkg.optional: no pkg/optional.py or pkg/optional/__init__.py in the tree',
        'sdk/python/pkg/core.py -> pkg.helpers.text: pkg.helpers has no __init__.py: it imports from the source tree as a namespace package, and find_packages does not ship it',
        'sdk/python/pkg/core.py -> pkg.internal: package pkg.internal is not among the packages setup.py ships',
      ]);
    });

    it('reports a from-import of a package setup.py excludes', () => {
      const r = analyse(planted({ 'sdk/python/pkg/core.py': 'from .internal import secret\n' }), PY_ROOT);
      expect(r.gaps).toEqual([
        { file: 'sdk/python/pkg/__init__.py', module: 'pkg.optional', reason: 'no pkg/optional.py or pkg/optional/__init__.py in the tree' },
        { file: 'sdk/python/pkg/core.py', module: 'pkg.internal', reason: 'package pkg.internal is not among the packages setup.py ships' },
      ]);
    });

    it('passes once the modules exist and are packaged', () => {
      const r = analyse(
        planted({
          'sdk/python/pkg/optional.py': '',
          'sdk/python/pkg/helpers/__init__.py': '',
          'sdk/python/pkg/core.py': 'def run():\n    import pkg.helpers.text\n    from pkg import sub, core\n',
        }),
        PY_ROOT,
      );
      expect(r.gaps).toEqual([]);
    });

    it('reads a lazy-export map and an explicit packages list', () => {
      const r = analyse(
        memoryTree({
          'sdk/python/setup.py': 'from setuptools import setup\nsetup(name="p", packages=["pkg"])\n',
          'sdk/python/pkg/__init__.py': [
            'import importlib as _importlib',
            '_EXPORTS = {',
            '    "core": ("run",),',
            '    "gone": ("Missing",),',
            '}',
            '_ALIASES = {"start": ("core", "run")}',
            'def __getattr__(name):',
            '    module = _EXPORTS[name]',
            '    return _importlib.import_module(f"{__name__}.{module}")',
            '',
          ].join('\n'),
          'sdk/python/pkg/core.py': 'import pkg.sub.deep\n',
          'sdk/python/pkg/sub/__init__.py': '',
          'sdk/python/pkg/sub/deep.py': '',
        }),
        PY_ROOT,
      );
      expect(r.gaps.map(describeGap)).toEqual([
        'sdk/python/pkg/__init__.py -> pkg.gone: no pkg/gone.py or pkg/gone/__init__.py in the tree',
        'sdk/python/pkg/core.py -> pkg.sub.deep: package pkg.sub is not among the packages setup.py ships',
      ]);
    });
  });
});
