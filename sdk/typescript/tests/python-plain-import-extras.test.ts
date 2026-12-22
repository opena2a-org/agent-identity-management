import { describe, it, expect } from 'vitest';
import { existsSync, readFileSync } from 'fs';
import { join, resolve } from 'path';

/**
 * Modules a plain import of aim_sdk loads need no distribution the Python
 * SDK's manifest declares only under an extra.
 *
 * The README tells a new user that a plain `pip install aim-sdk` works. The
 * repository's setup installs the SDK with its dev and mcp extras, so the
 * Python tests always run with those distributions present and cannot see an
 * import that a plain install would fail on. This reads the tree only (no
 * build, no install, no network, no Python process).
 *
 *   1. Manifest (sdk/python/setup.py; pyproject.toml and setup.cfg must not
 *      exist, as this does not read them): the distributions of
 *      install_requires, those of every list in extras_require, and the
 *      modules the console_scripts entry points name. A distribution is
 *      extra-only when some extra declares it and install_requires does not
 *      (names compared after PEP 503 normalisation).
 *   2. Start: aim_sdk/__init__.py and the module of every console script.
 *      Loading a submodule runs the __init__.py of each package above it, so
 *      those are reached too.
 *   3. Follow: with strings and comments blanked, a statement that begins at
 *      column 0 with `import` or `from` runs when its module loads. Imports of
 *      the package's own modules written that way (`import aim_sdk.x`,
 *      `from aim_sdk.x import y`, `from . import y`, `from .x import y`) are
 *      followed; a name after `import` in a from-import is followed when the
 *      tree holds a module of that name. An indented import (inside try, a
 *      function, a class or `if TYPE_CHECKING:`) is guarded or lazy and is not
 *      followed, and neither is a one-line `try: import x`.
 *   4. Gap: in a module reached, a column-0 `import X` or `from X import ...`
 *      whose top-level module X is the import name of an extra-only
 *      distribution. IMPORT_NAMES maps a distribution to its import name where
 *      the two differ.
 *
 * KNOWN_GAPS lists the gaps present today by file, line and distribution. A
 * gap not listed fails, and a listed gap that no longer exists fails too.
 */

const REPO = resolve(__dirname, '..', '..', '..');
const PY_ROOT = 'sdk/python';
const PACKAGE = 'aim_sdk';

/** Import name of a distribution whose import name is not its normalised name with `-` read as `_`. Keys are PEP 503 normalised. */
const IMPORT_NAMES: Record<string, string> = {
  pynacl: 'nacl',
  pyjwt: 'jwt',
  'liboqs-python': 'oqs',
  pyyaml: 'yaml',
  'python-dateutil': 'dateutil',
  'beautifulsoup4': 'bs4',
  pillow: 'PIL',
  'scikit-learn': 'sklearn',
};

interface Gap {
  /** Module file, relative to the repository root. */
  file: string;
  line: number;
  /** Distribution, as the manifest writes it. */
  distribution: string;
}

/**
 * Gaps found when this test was added. None: aim_sdk/__init__.py loads its
 * public names lazily (PEP 562 __getattr__, and TYPE_CHECKING for type
 * checkers), and aim_sdk/cli.py, the console script's module, imports only
 * the standard library at column 0. Do not mend a gap in sdk/python from
 * here; list it.
 */
const KNOWN_GAPS: Gap[] = [];

// ---------------------------------------------------------------------------
// Files on disk, or a planted example in memory.
// ---------------------------------------------------------------------------

interface Tree {
  isFile(path: string): boolean;
  read(path: string): string;
}

function diskTree(root: string): Tree {
  return {
    isFile: (p) => existsSync(join(root, p)),
    read: (p) => readFileSync(join(root, p), 'utf8'),
  };
}

function memoryTree(files: Record<string, string>): Tree {
  return {
    isFile: (p) => p in files,
    read: (p) => {
      if (!(p in files)) throw new Error(`no ${p} in the planted tree`);
      return files[p];
    },
  };
}

// ---------------------------------------------------------------------------
// Python source: strings and comments blanked, statements read.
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
  /** Column of the statement's first character on its first line. */
  column: number;
  text: string;
}

/** Logical statements of blanked source: bracketed and backslash-continued lines joined, `;` split. */
export function statements(code: string): Statement[] {
  const out: Statement[] = [];
  let depth = 0;
  let current = '';
  let start = 1;
  let column = 0;
  let line = 1;
  let col = 0;
  const flush = () => {
    let first = true;
    for (const part of current.split(';')) {
      const text = part.trim();
      // Only the first part of a `;` line starts where the line does.
      if (text) out.push({ line: start, column: first ? column : -1, text });
      first = false;
    }
    current = '';
  };
  for (let i = 0; i < code.length; i++) {
    const c = code[i];
    if (c === '\n') {
      line++;
      col = 0;
      if (depth > 0) {
        current += ' ';
        continue;
      }
      if (current.endsWith('\\')) {
        current = current.slice(0, -1) + ' ';
        continue;
      }
      flush();
      continue;
    }
    if (!current.trim() && !/\s/.test(c)) {
      start = line;
      column = col;
    }
    if ('([{'.includes(c)) depth++;
    else if (')]}'.includes(c)) depth = Math.max(0, depth - 1);
    current += c;
    col++;
  }
  flush();
  return out;
}

function matchingBracket(code: string, open: number): number {
  let depth = 0;
  for (let i = open; i < code.length; i++) {
    if ('([{'.includes(code[i])) depth++;
    else if (')]}'.includes(code[i]) && --depth === 0) return i;
  }
  return code.length;
}

// ---------------------------------------------------------------------------
// Manifest: what setup.py declares.
// ---------------------------------------------------------------------------

/** PEP 503 normalised distribution name. */
export function normalise(name: string): string {
  return name.toLowerCase().replace(/[-_.]+/g, '-');
}

/** Top-level import name of a distribution. */
export function importName(distribution: string): string {
  const n = normalise(distribution);
  return IMPORT_NAMES[n] ?? n.replace(/-/g, '_');
}

/** The distribution a requirement string names (`name[extra]>=1; marker` reads `name`). */
function requirementName(req: string): string | undefined {
  return /^\s*([A-Za-z0-9][A-Za-z0-9._-]*)/.exec(req)?.[1];
}

function stringLiterals(raw: string, code: string): { value: string; at: number }[] {
  // Positions come from the blanked text, so a quote inside a comment is not read.
  return [...code.matchAll(/(["'])(\s*)\1/g)].map((m) => ({ value: raw.slice(m.index! + 1, m.index! + m[0].length - 1), at: m.index! }));
}

export interface Manifest {
  base: string[];
  /** Extra name to the distributions it declares. */
  extras: Record<string, string[]>;
  /** Dotted modules the console scripts point to. */
  consoleModules: string[];
}

/** Read install_requires, extras_require and console_scripts from setup.py source. */
export function readManifest(raw: string): Manifest {
  const code = blankPython(raw);
  const listAt = (re: RegExp): { raw: string; code: string } | undefined => {
    const m = re.exec(code);
    if (!m) return undefined;
    const open = m.index + m[0].length - 1;
    const close = matchingBracket(code, open);
    return { raw: raw.slice(open, close + 1), code: code.slice(open, close + 1) };
  };
  const names = (part: { raw: string; code: string } | undefined) =>
    part ? stringLiterals(part.raw, part.code).map((s) => requirementName(s.value)).filter((n): n is string => !!n) : [];

  const base = names(listAt(/\binstall_requires\s*=\s*\[/));
  const extras: Record<string, string[]> = {};
  const extrasBlock = listAt(/\bextras_require\s*=\s*\{/);
  if (extrasBlock) {
    for (const m of extrasBlock.code.matchAll(/(["'])(\s*)\1\s*:\s*\[/g)) {
      const key = extrasBlock.raw.slice(m.index! + 1, m.index! + 1 + m[2].length);
      const open = m.index! + m[0].length - 1;
      const close = matchingBracket(extrasBlock.code, open);
      extras[key] = names({ raw: extrasBlock.raw.slice(open, close + 1), code: extrasBlock.code.slice(open, close + 1) });
    }
  }
  const consoleModules: string[] = [];
  const consoleKey = /(["'])console_scripts\1/.exec(raw);
  if (consoleKey && code.slice(consoleKey.index + 1, consoleKey.index + consoleKey[0].length - 1).trim() === '') {
    // The key is a string literal (blank in the code view); read the list after it.
    const open = code.indexOf('[', consoleKey.index);
    const close = matchingBracket(code, open);
    for (const s of stringLiterals(raw.slice(open, close + 1), code.slice(open, close + 1))) {
      const target = /=\s*([\w.]+)\s*(?::|$)/.exec(s.value);
      if (target) consoleModules.push(target[1]);
    }
  }
  return { base, extras, consoleModules };
}

export interface ExtraOnly {
  distribution: string;
  extras: string[];
  importName: string;
}

export function extraOnly(m: Manifest): ExtraOnly[] {
  const base = new Set(m.base.map(normalise));
  const found = new Map<string, ExtraOnly>();
  for (const [extra, dists] of Object.entries(m.extras)) {
    for (const d of dists) {
      const n = normalise(d);
      if (base.has(n)) continue;
      const entry = found.get(n) ?? { distribution: d, extras: [], importName: importName(d) };
      if (!entry.extras.includes(extra)) entry.extras.push(extra);
      found.set(n, entry);
    }
  }
  return [...found.values()].sort((a, b) => normalise(a.distribution).localeCompare(normalise(b.distribution)));
}

// ---------------------------------------------------------------------------
// Reach: modules loaded by column-0 imports from the starting modules.
// ---------------------------------------------------------------------------

export interface TopImport {
  line: number;
  /** Top-level modules or dotted modules the statement names, before resolution. */
  modules: { module: string; names: string[] }[];
  written: string;
}

/** Column-0 import statements of a module's source. */
export function topLevelImports(raw: string): TopImport[] {
  const out: TopImport[] = [];
  for (const { line, column, text } of statements(blankPython(raw))) {
    if (column !== 0) continue;
    const written = text.replace(/\s+/g, ' ');
    const plain = /^import\s+(.+)$/.exec(text);
    if (plain) {
      const modules = plain[1].split(',').map((p) => ({ module: p.trim().split(/\s+as\s+/)[0].trim(), names: [] as string[] }));
      out.push({ line, modules: modules.filter((m) => m.module), written });
      continue;
    }
    const from = /^from\s+(\.*\s*[\w.]*)\s+import\s+(.+)$/.exec(text);
    if (!from) continue;
    const names = from[2]
      .replace(/[()]/g, '')
      .split(',')
      .map((p) => p.trim().split(/\s+as\s+/)[0].trim())
      .filter(Boolean);
    out.push({ line, modules: [{ module: from[1].replace(/\s+/g, ''), names }], written });
  }
  return out;
}

/** The file of a dotted module of the package, or undefined when the tree holds none. */
function moduleFile(tree: Tree, root: string, module: string): string | undefined {
  const path = `${root}/${module.replace(/\./g, '/')}`;
  if (tree.isFile(`${path}/__init__.py`)) return `${path}/__init__.py`;
  if (tree.isFile(`${path}.py`)) return `${path}.py`;
  return undefined;
}

/** Dotted name of a module file below `root`. */
function moduleName(file: string, root: string): string {
  const rel = file.slice(root.length + 1).replace(/\.py$/, '').replace(/\/__init__$/, '');
  return rel.replace(/\//g, '.');
}

/** The package a relative import in `file` is relative to. */
function packageOf(file: string, root: string): string[] {
  const name = moduleName(file, root).split('.');
  return file.endsWith('/__init__.py') ? name : name.slice(0, -1);
}

export interface Found {
  file: string;
  line: number;
  distribution: string;
  extras: string[];
  written: string;
}

export interface Result {
  manifest: Manifest;
  extraOnly: ExtraOnly[];
  reached: string[];
  /** Own modules an import named that the tree does not hold. */
  unresolved: string[];
  gaps: Found[];
}

export function analyse(tree: Tree, root: string, pkg: string): Result {
  const manifest = readManifest(tree.read(`${root}/setup.py`));
  const extra = extraOnly(manifest);
  const byImport = new Map(extra.map((e) => [e.importName, e]));
  const reached = new Set<string>();
  const unresolved = new Set<string>();
  const queue: string[] = [];

  /** Loading a dotted module runs every package __init__.py above it first. */
  const load = (module: string) => {
    const parts = module.split('.');
    for (let i = 1; i <= parts.length; i++) {
      const name = parts.slice(0, i).join('.');
      const file = moduleFile(tree, root, name);
      if (!file) {
        if (i === parts.length) unresolved.add(name);
        continue;
      }
      if (!reached.has(file)) {
        reached.add(file);
        queue.push(file);
      }
    }
  };

  load(pkg);
  for (const m of manifest.consoleModules) if (m.split('.')[0] === pkg) load(m);

  const gaps: Found[] = [];
  while (queue.length) {
    const file = queue.shift()!;
    const here = packageOf(file, root);
    for (const imp of topLevelImports(tree.read(file))) {
      for (const { module, names } of imp.modules) {
        const dots = /^\.*/.exec(module)![0].length;
        let target: string;
        if (dots) {
          const base = here.slice(0, here.length - (dots - 1));
          const rest = module.slice(dots);
          target = [...base, ...(rest ? [rest] : [])].join('.');
          if (dots - 1 >= here.length) continue;
        } else {
          target = module;
        }
        const top = target.split('.')[0];
        if (!dots && top !== pkg) {
          const dist = byImport.get(top);
          if (dist) gaps.push({ file, line: imp.line, distribution: dist.distribution, extras: dist.extras, written: imp.written });
          continue;
        }
        load(target);
        for (const name of names) {
          if (/^\w+$/.test(name) && moduleFile(tree, root, `${target}.${name}`)) load(`${target}.${name}`);
        }
      }
    }
  }
  return { manifest, extraOnly: extra, reached: [...reached].sort(), unresolved: [...unresolved].sort(), gaps };
}

const gapKey = (g: { file: string; line: number; distribution: string }) => `${g.file}:${g.line} ${g.distribution}`;
const describeGap = (g: Found) => `${gapKey(g)} (extra ${g.extras.join(', ')}): ${g.written}`;

describe('a plain import of aim_sdk needs no distribution declared only under an extra', () => {
  const tree = diskTree(REPO);

  it('reads the manifest from setup.py alone', () => {
    expect([`${PY_ROOT}/pyproject.toml`, `${PY_ROOT}/setup.cfg`].filter((f) => tree.isFile(f))).toEqual([]);
    expect(tree.isFile(`${PY_ROOT}/setup.py`)).toBe(true);
  });

  const result = analyse(tree, PY_ROOT, PACKAGE);

  it('finds base distributions, extra-only distributions, a console script and modules reached', () => {
    console.log(
      `${result.manifest.base.length} base distribution(s); extra-only: ${result.extraOnly
        .map((e) => `${e.distribution} [${e.extras.join(', ')}] as ${e.importName}`)
        .join('; ')}; reached: ${result.reached.join(', ')}`,
    );
    expect(result.manifest.base.length).toBeGreaterThan(0);
    expect(result.extraOnly.length).toBeGreaterThan(0);
    expect(result.manifest.consoleModules.length).toBeGreaterThan(0);
    expect(result.reached).toContain(`${PY_ROOT}/${PACKAGE}/__init__.py`);
    for (const m of result.manifest.consoleModules) {
      expect(result.reached).toContain(`${PY_ROOT}/${m.replace(/\./g, '/')}.py`);
    }
  });

  it('every own module a column-0 import names is in the tree', () => {
    expect(result.unresolved).toEqual([]);
  });

  it('every gap found is a known gap, and every known gap is still found', () => {
    expect(result.gaps.map(gapKey).sort()).toEqual(KNOWN_GAPS.map(gapKey).sort());
  });

  describe('the finder on planted examples in memory', () => {
    const setup = [
      'from setuptools import setup, find_packages',
      'setup(',
      '    name="pkg",',
      '    install_requires=[',
      '        "requests>=2.0",',
      '        "PyNaCl>=1.5",  # "fakedist>=1" in a comment is not read',
      '    ],',
      '    extras_require={',
      '        "fancy": ["rich>=13"],',
      '        "both": ["requests>=2.0", "Liboqs_Python>=0.9"],',
      '        "web": ["pydantic==2.0", "plotting-lib[full]>=1; python_version>\'3.8\'"],',
      '    },',
      '    entry_points={"console_scripts": ["pkg-cli=pkg.cli:main"]},',
      ')',
      '',
    ].join('\n');

    const planted = (files: Record<string, string>) => memoryTree({ 'sdk/python/setup.py': setup, ...files });

    it('reads base and extra-only distributions with their import names', () => {
      const m = readManifest(setup);
      expect(m.base).toEqual(['requests', 'PyNaCl']);
      expect(m.consoleModules).toEqual(['pkg.cli']);
      expect(extraOnly(m).map((e) => `${e.distribution}:${e.importName}:${e.extras.join('+')}`)).toEqual([
        'Liboqs_Python:oqs:both',
        'plotting-lib:plotting_lib:web',
        'pydantic:pydantic:web',
        'rich:rich:fancy',
      ]);
    });

    it('reports an extra-only package imported at column 0 in a module reached', () => {
      const r = analyse(
        planted({
          'sdk/python/pkg/__init__.py': '"""Docs.\nimport rich\n"""\nimport os\nfrom .core import run\n',
          'sdk/python/pkg/core.py': 'import requests\nimport nacl.signing\nfrom rich.console import Console\n\ndef run():\n    return Console\n',
          'sdk/python/pkg/cli.py': 'import sys\nfrom pkg.sub import tool\n',
          'sdk/python/pkg/sub/__init__.py': 'import oqs  # loaded by the cli through pkg.sub.tool\n',
          'sdk/python/pkg/sub/tool.py': 'from pydantic import (\n    BaseModel,\n)\n',
        }),
        PY_ROOT,
        'pkg',
      );
      expect(r.reached).toEqual([
        'sdk/python/pkg/__init__.py',
        'sdk/python/pkg/cli.py',
        'sdk/python/pkg/core.py',
        'sdk/python/pkg/sub/__init__.py',
        'sdk/python/pkg/sub/tool.py',
      ]);
      expect(r.gaps.map(describeGap)).toEqual([
        'sdk/python/pkg/core.py:3 rich (extra fancy): from rich.console import Console',
        'sdk/python/pkg/sub/__init__.py:1 Liboqs_Python (extra both): import oqs',
        'sdk/python/pkg/sub/tool.py:1 pydantic (extra web): from pydantic import ( BaseModel, )',
      ]);
      expect(r.unresolved).toEqual([]);
    });

    it('does not report an import inside try, a function, TYPE_CHECKING or a one-line try', () => {
      const r = analyse(
        planted({
          'sdk/python/pkg/__init__.py': [
            'from typing import TYPE_CHECKING',
            'try:',
            '    from rich.console import Console',
            'except ImportError:',
            '    Console = None',
            'if TYPE_CHECKING:',
            '    import pydantic',
            '    from .lazy import Thing',
            'try: import oqs',
            'except ImportError: oqs = None',
            'def build():',
            '    import rich',
            '    from . import lazy',
            '    return rich, lazy',
            '',
          ].join('\n'),
          'sdk/python/pkg/cli.py': 'import argparse\n',
          'sdk/python/pkg/lazy.py': 'import rich\n',
        }),
        PY_ROOT,
        'pkg',
      );
      expect(r.reached).toEqual(['sdk/python/pkg/__init__.py', 'sdk/python/pkg/cli.py']);
      expect(r.gaps).toEqual([]);
    });

    it('fails the known-gap comparison on a planted fault', () => {
      const r = analyse(
        planted({
          'sdk/python/pkg/__init__.py': 'from . import cli\n',
          'sdk/python/pkg/cli.py': 'import rich.box\n',
        }),
        PY_ROOT,
        'pkg',
      );
      expect(r.gaps.map(gapKey)).not.toEqual([]);
      expect(r.gaps.map(gapKey)).toEqual(['sdk/python/pkg/cli.py:1 rich']);
    });
  });
});
