import { describe, it, expect } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { builtinModules } from 'module';
import { basename, dirname, join, relative, resolve, sep } from 'path';

/**
 * Every third-party package an example's code imports is declared by that
 * example's own dependency file, so a visitor who installs what the example
 * declares and runs it meets no missing-module error on the first line.
 *
 * Java examples (examples/a2a-multi-agent-demo/java and its pom.xml) are out
 * of scope for this test: only Python, JavaScript and TypeScript files are
 * read.
 *
 * - Examples: each folder directly under examples/. Its files are walked with
 *   fs (no process is started, no network, nothing installed); a symbolic
 *   link is not followed, and vendored, generated or downloaded folders are
 *   left out by name (LEFT_OUT_DIRS, any folder whose name starts with a dot,
 *   and any folder holding a pyvenv.cfg, which marks a virtual environment).
 * - Python imports: `import a.b [as c], d` and `from a.b import x`, at any
 *   indentation (inside a try or a function too), found after a small
 *   tokenizer has blanked strings and comments and joined bracketed and
 *   continued lines, so text in a docstring is never read as an import. The
 *   top-level name is kept. Relative imports (`from . import x`), modules of
 *   the standard library (PYTHON_STDLIB, held here as data) and the example's
 *   own modules (a .py file or a package folder anywhere in the example) are
 *   dropped.
 * - JavaScript and TypeScript imports: `import ... from 'x'`, `import 'x'`,
 *   `export ... from 'x'`, `import('x')` and `require('x')`, after comments
 *   are removed. The package is `@scope/name` or the first path segment.
 *   Relative and absolute specifiers, `node:` names and Node's built-in
 *   modules are dropped.
 * - Dependency file: for each code file, the nearest folder between the file's
 *   own folder and the example's root that holds one for its language:
 *   requirements*.txt or pyproject.toml for Python (all of them in that
 *   folder are read together), package.json for JavaScript and TypeScript.
 *   A requirements file is read line by line: `-r other.txt` is followed,
 *   `-e path` / `--editable path`, a bare local path and `name @ file:...`
 *   count as declaring the distribution found at that path (its setup.py or
 *   pyproject.toml name), so `-e ../../../sdk/python` declares aim-sdk. A
 *   pyproject.toml's [project] dependencies, optional-dependencies and
 *   [tool.poetry.*dependencies] keys are read. A package.json's
 *   dependencies, devDependencies, peerDependencies and optionalDependencies
 *   are read. Names are compared after PEP 503 normalisation for Python.
 * - A code file with a third-party import and no dependency file for its
 *   language in the example is itself a gap.
 *
 * KNOWN_GAPS lists the gaps found when this test was added. An unlisted gap
 * fails, and so does a listed one that no longer exists, so the list only
 * shrinks. No example is changed here: a gap is listed, to be mended in the
 * example.
 */

interface Gap {
  /** The example folder's name under examples/. */
  example: string;
  /** The code file, relative to the repository's root. */
  file: string;
  /** The top-level module or package imported. */
  imported: string;
  /** The distribution not declared, or NO_DEPENDENCY_FILE. */
  notDeclared: string;
  /** The dependency file(s) read, relative to the repository's root; none when there is none. */
  dependencyFile: string;
}

const NO_DEPENDENCY_FILE = '(no dependency file for this language)';

/**
 * The gaps found when this test was added. The flight-search and LangChain
 * examples import aim_sdk but their requirements.txt (compiled from
 * requirements.in) installs only the other packages; their README and
 * requirements.in comments tell the reader to `pip install -e` the SDK by
 * hand, which the dependency file does not do.
 */
const KNOWN_GAPS: readonly Gap[] = [
  {
    example: 'flight-search-agent',
    file: 'examples/flight-search-agent/flight_agent.py',
    imported: 'aim_sdk',
    notDeclared: 'aim-sdk',
    dependencyFile: 'examples/flight-search-agent/requirements.txt',
  },
  {
    example: 'flight-search-agent',
    file: 'examples/flight-search-agent/verify_qa_complete.py',
    imported: 'aim_sdk',
    notDeclared: 'aim-sdk',
    dependencyFile: 'examples/flight-search-agent/requirements.txt',
  },
  {
    example: 'langchain-crud-agent',
    file: 'examples/langchain-crud-agent/langchain_crud_agent.py',
    imported: 'aim_sdk',
    notDeclared: 'aim-sdk',
    dependencyFile: 'examples/langchain-crud-agent/requirements.txt',
  },
];

const REPO_ROOT = resolve(__dirname, '..', '..', '..');
const EXAMPLES_ROOT = join(REPO_ROOT, 'examples');

/** Folder names of dependencies, virtual environments, build output or downloaded SDK copies. */
const LEFT_OUT_DIRS = new Set([
  'node_modules',
  'venv',
  'env',
  'ENV',
  '__pycache__',
  'site-packages',
  'dist',
  'build',
  'out',
  'target',
  'coverage',
  // Downloaded SDK copies the flight-search and LangChain READMEs mention;
  // ignored by git, not example code.
  'fresh-sdk',
  'aim-sdk-python',
]);

const PYTHON_FILE = /\.py$/;
const JS_FILE = /\.(js|mjs|cjs|jsx|ts|mts|cts|tsx)$/;
const JS_DECLARATION_FILE = /\.d\.(ts|mts|cts)$/;

/**
 * Where an import name differs from the name of the distribution that
 * provides it, the distribution is held here (import name → PEP 503 name).
 * Any import not listed here is expected under its own name, with `_` and `-`
 * treated alike.
 */
const PYTHON_IMPORT_TO_DISTRIBUTION: Readonly<Record<string, string>> = {
  nacl: 'pynacl',
  dotenv: 'python-dotenv',
  dateutil: 'python-dateutil',
  jwt: 'pyjwt',
  yaml: 'pyyaml',
  bs4: 'beautifulsoup4',
  PIL: 'pillow',
  sklearn: 'scikit-learn',
  cv2: 'opencv-python',
  Crypto: 'pycryptodome',
};

/** Top-level modules of the Python 3.11+ standard library, held as data (no interpreter is asked). */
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

function isLeftOutDir(path: string, name: string): boolean {
  return name.startsWith('.') || LEFT_OUT_DIRS.has(name) || name.endsWith('.egg-info') || existsSync(join(path, 'pyvenv.cfg'));
}

/** Every file under dir, symbolic links not followed, left-out folders skipped. */
function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name);
    const st = lstatSync(path);
    if (st.isSymbolicLink()) continue;
    if (st.isDirectory()) {
      if (!isLeftOutDir(path, name)) walk(path, out);
    } else if (st.isFile()) {
      out.push(path);
    }
  }
  return out;
}

/**
 * Python source with strings and comments blanked (newlines kept) and
 * bracketed or backslash-continued lines joined, split into statements.
 */
export function pythonStatements(source: string): string[] {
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
  const statements: string[] = [];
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
      statements.push(current);
      current = '';
      continue;
    }
    current += c === '\n' ? ' ' : c;
  }
  statements.push(current);
  return statements.map((s) => s.trim()).filter(Boolean);
}

/** Top-level names of the absolute imports in a Python source. */
export function pythonImports(source: string): string[] {
  const found: string[] = [];
  for (const statement of pythonStatements(source)) {
    // A compound statement's body may follow its colon on the same line.
    const body = statement.replace(/^(?:try|else|finally|except\b[^:]*|if\b[^:]*|elif\b[^:]*|with\b[^:]*|def\b[^:]*|for\b[^:]*|while\b[^:]*)\s*:\s*/, '');
    const from = /^from\s+(\.*)([A-Za-z_][\w.]*)?\s+import\b/.exec(body);
    if (from) {
      if (from[1] === '' && from[2]) found.push(from[2].split('.')[0]);
      continue;
    }
    const plain = /^import\s+(.+)$/.exec(body);
    if (plain) {
      for (const part of plain[1].split(',')) {
        const m = /^\s*([A-Za-z_][\w.]*)/.exec(part);
        if (m) found.push(m[1].split('.')[0]);
      }
    }
  }
  return found;
}

/** Package names of the bare specifiers a JavaScript or TypeScript source imports. */
export function jsImports(source: string): string[] {
  const code = source.replace(/\/\*[\s\S]*?\*\//g, ' ').replace(/(^|[^:'"`\\])\/\/[^\n]*/g, '$1');
  const specifiers: string[] = [];
  const patterns = [
    /\b(?:import|export)\s+(?:type\s+)?[^'"`;]*?\bfrom\s*['"]([^'"]+)['"]/g,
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

/** The distribution name of a local Python project folder, from its pyproject.toml or setup.py. */
function localDistributionName(dir: string): string | null {
  const pyproject = join(dir, 'pyproject.toml');
  if (existsSync(pyproject)) {
    const text = readFileSync(pyproject, 'utf8');
    const section = /^\[(?:project|tool\.poetry)\]\s*$([\s\S]*?)(?=^\[|(?![\s\S]))/m.exec(text);
    const name = section && /^name\s*=\s*["']([^"']+)["']/m.exec(section[1]);
    if (name) return name[1];
  }
  const setup = join(dir, 'setup.py');
  if (existsSync(setup)) {
    const name = /\bname\s*=\s*["']([^"']+)["']/.exec(readFileSync(setup, 'utf8'));
    if (name) return name[1];
  }
  return null;
}

function requirementName(spec: string, baseDir: string): string | null {
  const s = spec.trim();
  if (!s) return null;
  // A local path or file: URL: the distribution found there.
  if (/^(\.{1,2}\/|\/|file:)/.test(s)) {
    const path = s.replace(/^file:(\/\/)?/, '').replace(/\[.*$/, '').replace(/[#;].*$/, '').trim();
    return localDistributionName(resolve(baseDir, path));
  }
  const name = /^([A-Za-z0-9][A-Za-z0-9._-]*)/.exec(s);
  return name ? name[1] : null;
}

/** Distribution names a requirements file declares, `-r` followed. */
export function requirementsDeclared(file: string, seen = new Set<string>()): Set<string> {
  const out = new Set<string>();
  if (seen.has(file) || !existsSync(file)) return out;
  seen.add(file);
  const baseDir = dirname(file);
  for (const raw of readFileSync(file, 'utf8').split('\n')) {
    const line = raw.replace(/(^|\s)#.*$/, '').trim();
    if (!line) continue;
    const include = /^(?:-r|--requirement)\s*=?\s*(\S+)/.exec(line);
    if (include) {
      for (const n of requirementsDeclared(resolve(baseDir, include[1]), seen)) out.add(n);
      continue;
    }
    const editable = /^(?:-e|--editable)\s*=?\s*(\S+)/.exec(line);
    const spec = editable ? editable[1] : line.startsWith('-') ? null : line;
    if (!spec) continue;
    const name = requirementName(spec, baseDir);
    if (name) out.add(normalise(name));
  }
  return out;
}

/** Distribution names a pyproject.toml declares as dependencies. */
export function pyprojectDeclared(file: string): Set<string> {
  const out = new Set<string>();
  const text = readFileSync(file, 'utf8');
  const baseDir = dirname(file);
  const sections = text.split(/^(?=\[)/m);
  for (const section of sections) {
    const header = /^\[([^\]]+)\]/.exec(section)?.[1].trim() ?? '';
    if (header === 'project' || header === 'project.optional-dependencies' || header === 'dependency-groups') {
      const arrays = header === 'project' ? [...section.matchAll(/^dependencies\s*=\s*\[([\s\S]*?)\]/gm)] : [...section.matchAll(/=\s*\[([\s\S]*?)\]/g)];
      for (const a of arrays) {
        for (const s of a[1].matchAll(/["']([^"']+)["']/g)) {
          const at = /^\s*([A-Za-z0-9][A-Za-z0-9._-]*)\s*(\[[^\]]*\])?\s*@/.exec(s[1]);
          const name = at ? at[1] : requirementName(s[1], baseDir);
          if (name) out.add(normalise(name));
        }
      }
    } else if (/^tool\.poetry\.(?:[\w.-]*\.)?dependencies$/.test(header)) {
      for (const k of section.matchAll(/^([A-Za-z0-9][A-Za-z0-9._-]*)\s*=/gm)) {
        if (k[1] !== 'python') out.add(normalise(k[1]));
      }
    }
  }
  return out;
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

interface DependencyFiles {
  files: string[];
  declared: Set<string>;
}

/** The nearest folder from the file's own up to the example's root holding a dependency file for the language. */
function nearestDependencyFiles(file: string, exampleRoot: string, lang: 'python' | 'js'): DependencyFiles | null {
  let dir = dirname(file);
  for (;;) {
    const names = readdirSync(dir).sort();
    if (lang === 'python') {
      const reqs = names.filter((n) => /^requirements.*\.txt$/.test(n));
      const files = [...reqs, ...(names.includes('pyproject.toml') ? ['pyproject.toml'] : [])].map((n) => join(dir, n));
      if (files.length > 0) {
        const declared = new Set<string>();
        for (const f of files) {
          const names = f.endsWith('.toml') ? pyprojectDeclared(f) : requirementsDeclared(f);
          for (const name of names) declared.add(name);
        }
        return { files, declared };
      }
    } else if (names.includes('package.json')) {
      const f = join(dir, 'package.json');
      return { files: [f], declared: packageJsonDeclared(f) };
    }
    if (resolve(dir) === resolve(exampleRoot)) return null;
    dir = dirname(dir);
  }
}

interface ExampleScan {
  example: string;
  thirdPartyImports: number;
  gaps: Gap[];
}

function scanExample(exampleRoot: string): ExampleScan {
  const example = basename(exampleRoot);
  const files = walk(exampleRoot);
  // The example's own Python modules: any .py file or package folder in it.
  const local = new Set<string>();
  for (const f of files) {
    if (PYTHON_FILE.test(f)) {
      local.add(basename(f, '.py'));
      if (basename(f) === '__init__.py') local.add(basename(dirname(f)));
    }
  }
  const gaps: Gap[] = [];
  let thirdPartyImports = 0;
  for (const file of files) {
    let lang: 'python' | 'js';
    let imports: string[];
    if (PYTHON_FILE.test(file)) {
      lang = 'python';
      imports = pythonImports(readFileSync(file, 'utf8')).filter((m) => !PYTHON_STDLIB.has(m) && !local.has(m));
    } else if (JS_FILE.test(file) && !JS_DECLARATION_FILE.test(file)) {
      lang = 'js';
      imports = jsImports(readFileSync(file, 'utf8'));
    } else {
      continue;
    }
    const unique = [...new Set(imports)].sort();
    if (unique.length === 0) continue;
    thirdPartyImports += unique.length;
    const deps = nearestDependencyFiles(file, exampleRoot, lang);
    for (const imported of unique) {
      if (!deps) {
        gaps.push({ example, file: rel(file), imported, notDeclared: NO_DEPENDENCY_FILE, dependencyFile: 'none' });
        continue;
      }
      const wanted = lang === 'python' ? normalise(PYTHON_IMPORT_TO_DISTRIBUTION[imported] ?? imported) : imported;
      if (!deps.declared.has(wanted)) {
        gaps.push({ example, file: rel(file), imported, notDeclared: wanted, dependencyFile: deps.files.map(rel).join(', ') });
      }
    }
  }
  return { example, thirdPartyImports, gaps };
}

function gapKey(g: Gap): string {
  return `${g.example} | ${g.file} | import ${g.imported} | not declared: ${g.notDeclared} | in: ${g.dependencyFile}`;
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

describe('examples import only packages their own dependency file declares', () => {
  const exampleDirs = readdirSync(EXAMPLES_ROOT)
    .sort()
    .map((name) => join(EXAMPLES_ROOT, name))
    .filter((p) => lstatSync(p).isDirectory() && !isLeftOutDir(p, basename(p)));
  const scans = exampleDirs.map(scanExample);
  const found = scans.flatMap((s) => s.gaps);

  it('reads the named examples and finds third-party imports', () => {
    const names = scans.map((s) => s.example);
    for (const expected of ['a2a-multi-agent-demo', 'flight-search-agent', 'langchain-crud-agent', 'mcp-server-demo']) {
      expect(names).toContain(expected);
    }
    expect(scans.filter((s) => s.thirdPartyImports > 0).length).toBeGreaterThan(0);
  });

  it('counts an editable install of the repository SDK as declaring it', () => {
    const a2a = scans.find((s) => s.example === 'a2a-multi-agent-demo');
    expect(a2a?.thirdPartyImports).toBeGreaterThan(0);
    expect(a2a?.gaps.filter((g) => g.imported === 'aim_sdk')).toEqual([]);
    const declared = requirementsDeclared(join(EXAMPLES_ROOT, 'a2a-multi-agent-demo', 'python', 'requirements.txt'));
    expect(declared.has('aim-sdk')).toBe(true);
  });

  it('has no gap beyond the listed ones, and every listed gap still exists', () => {
    const { unlisted, stale } = compareGaps(found, KNOWN_GAPS);
    expect(unlisted, 'imports not declared by the example\'s dependency file; declare them, or list them in KNOWN_GAPS').toEqual([]);
    expect(stale, 'listed gaps that no longer exist; remove them from KNOWN_GAPS').toEqual([]);
  });
});

describe('the import and dependency readers', () => {
  it('reads Python imports, leaving strings, comments and relative imports out', () => {
    const source = [
      '"""',
      'import notreal',
      '"""',
      '# import alsonotreal',
      'import os, requests.adapters as ra',
      'from nacl.signing import SigningKey',
      'from . import sibling',
      'from .pkg import thing',
      'try:',
      '    from langchain_core.prompts import (',
      '        ChatPromptTemplate,',
      '    )',
      'except ImportError: import flask',
      "x = 'import quoted'",
    ].join('\n');
    expect(pythonImports(source)).toEqual(['os', 'requests', 'nacl', 'langchain_core', 'flask']);
  });

  it('reads JavaScript and TypeScript imports, leaving relative and built-in ones out', () => {
    const source = [
      "import fs from 'node:fs';",
      "import path from 'path';",
      "import { a } from '@scope/pkg/sub';",
      "import type { T } from 'typed';",
      "import './local';",
      "export * from 'reexported';",
      "const x = require('cjs-pkg');",
      "const y = await import('lazy/deep');",
      "// import nope from 'commented';",
    ].join('\n');
    expect(jsImports(source).sort()).toEqual(['@scope/pkg', 'cjs-pkg', 'lazy', 'reexported', 'typed']);
  });

  it('fails on an unlisted gap and on a listed gap that no longer exists', () => {
    const gap: Gap = { example: 'e', file: 'examples/e/a.py', imported: 'x', notDeclared: 'x', dependencyFile: 'examples/e/requirements.txt' };
    expect(compareGaps([gap], []).unlisted).toHaveLength(1);
    expect(compareGaps([], [gap]).stale).toHaveLength(1);
    expect(compareGaps([gap], [gap])).toEqual({ unlisted: [], stale: [] });
  });
});
