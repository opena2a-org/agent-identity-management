// Checks that each Python, Node.js, Go or Java version the Markdown under examples/, sdk/ and infrastructure/
// asks a reader to have matches the manifest governing that page. To mend a gap, correct the page (or the
// manifest, when the page is right) and remove its entry from KNOWN_GAPS; a new mismatch must be mended or listed.

import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * tests/docs-runtime-versions.test.ts holds the versions of README.md and the
 * pages under docs/ to the manifests. This test carries it to the Markdown a
 * user of an SDK, an example or a deployment opens first, where each page is
 * held to the manifest that governs it rather than to one manifest per runtime.
 *
 * Pages: the Markdown files git tracks under examples/, sdk/ and
 * infrastructure/ (asked of `git ls-files`, so node_modules, build output and
 * virtual environments are never read), the rule of
 * tests/outer-markdown-shell.test.ts, repeated here as it stands (that file
 * exports nothing, and importing a test file would run its tests a second
 * time). A changelog is read but, by the rule of docs-runtime-versions, gives
 * no statement: it records what a past release said, not what to install.
 *
 * The governing manifest, read as text, for a page and a runtime:
 *   sdk/python/...      `requires-python` of pyproject.toml, else
 *                       `python_requires` of setup.py;
 *   sdk/typescript/...  `engines.node` of sdk/typescript/package.json;
 *   sdk/java/...        `<release>`, else `maven.compiler.release`, else
 *                       `maven.compiler.source` of sdk/java/pom.xml;
 *   examples/<name>/... the example's own manifest for the runtime where it
 *                       has one (a pyproject.toml, setup.py or requirements
 *                       file for Python, whose version is `requires-python`,
 *                       `python_requires` or the `--python-version` that uv
 *                       compiled the lock for, the least it supports; a
 *                       package.json for Node.js; a pom.xml for Java; a go.mod
 *                       for Go), otherwise the manifest of the SDK in that
 *                       language. examples/README.md, under no single example,
 *                       is held to the SDKs;
 *   infrastructure/...  the `go` directive of apps/backend/go.mod for Go and
 *                       `engines.node` of apps/web/package.json for Node.js.
 * Where that manifest states no version for the runtime, or no manifest
 * governs it (Python or Java under infrastructure/, Go under an SDK), the
 * statement cannot be checked and is a gap of its own.
 *
 * Statements, by the rule of tests/docs-runtime-versions.test.ts (copied here):
 * a line naming the runtime with a version marked as a floor ("3.11+",
 * "17 or higher", ">= 3.8", "3.8 (minimum)") or on a line opening with a cue
 * ("Prerequisites", "Requires", "Tech Stack"); inline code dropped; in a code
 * block only a comment line counts; an image tag such as
 * `FROM python:3.11-slim` is not a statement. Such a statement differs when its
 * major or minor differs from the manifest's floor, in either direction. Two
 * more forms the docs had none of: a static shields.io badge
 * (`badge/python-3.11%2B-blue`), a floor read the same way; and a version in a
 * setup command, in code or prose (`python-version: 3.11`,
 * `--python-version 3.11`, `pyenv install 3.11`, `nvm use 20`,
 * `brew install openjdk@17`, `openjdk-17-jdk`), which picks one release and
 * differs only when the manifest's range does not admit it.
 */

/** A statement that differs from its manifest, or cannot be checked. Remove the entry when it is mended. */
interface Gap {
  page: string;
  /** The statement and the finding, as the test words it: `Python 3.11 stated, sdk/python/setup.py 3.8`. */
  statement: string;
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    page: 'examples/README.md',
    statement: 'Python 3.11 stated, sdk/python/setup.py 3.8',
    reason:
      "the index's Tech Stack lines ask for Python 3.11+, the floor the examples' own locks are compiled for; the page sits under no single example, so it is held to the Python SDK, which accepts 3.8",
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples', 'sdk', 'infrastructure'];

type Runtime = 'Python' | 'Node.js' | 'Go' | 'Java';
type MajorMinor = [number, number];

// ---------------------------------------------------------------- files

function trackedMarkdown(): string[] {
  const out = execFileSync('git', ['ls-files', '-z', '--', ...FOLDERS], {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
  });
  return out
    .split('\0')
    .filter((f) => /\.(md|markdown)$/i.test(f))
    .sort();
}

/** Every file git tracks under examples/, to find each example's own manifests. */
function trackedExampleFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--', 'examples'], { cwd: REPO_ROOT, encoding: 'utf8' })
    .split('\0')
    .filter((f) => f.length > 0);
}

function read(rel: string): string | undefined {
  try {
    return readFileSync(join(REPO_ROOT, rel), 'utf-8');
  } catch {
    return undefined;
  }
}

// ---------------------------------------------------------------- versions and ranges

function majorMinor(text: string): MajorMinor {
  const parts = text.replace(/^v/, '').split('.');
  return [Number(parts[0] ?? 0), Number(parts[1] ?? 0)];
}

function show(v: MajorMinor): string {
  return `${v[0]}.${v[1]}`;
}

function compare(a: MajorMinor, b: MajorMinor): number {
  return a[0] - b[0] || a[1] - b[1];
}

function lowest(versions: MajorMinor[]): MajorMinor | undefined {
  return [...versions].sort(compare)[0];
}

const BOUND = /(>=|<=|>|<|\^|~=|~|==|=)?\s*v?(\d+(?:\.\d+){0,2})/g;

/** The lowest version a pip or npm range admits, from its `>=`, `^`, `~`, `~=`, `==` or bare bounds. */
function rangeFloor(range: string): MajorMinor | undefined {
  const floors: MajorMinor[] = [];
  for (const alternative of range.split('||')) {
    const lower = [...alternative.matchAll(BOUND)].filter((m) => !(m[1] ?? '').startsWith('<'));
    const floor = lowest(lower.map((m) => majorMinor(m[2] ?? '0')));
    if (floor) floors.push(floor);
  }
  return lowest(floors);
}

/** Whether a pip or npm range admits a release, compared at major and minor. */
function admits(range: string, v: MajorMinor): boolean {
  return range.split('||').some((alternative) =>
    [...alternative.matchAll(BOUND)].every((m) => {
      const op = m[1] ?? '=';
      const text = m[2] ?? '0';
      const b = majorMinor(text);
      const c = compare(v, b);
      const majorOnly = !text.includes('.');
      switch (op) {
        case '>=':
          return c >= 0;
        case '>':
          return majorOnly ? v[0] > b[0] : c > 0;
        case '<=':
          return majorOnly ? v[0] <= b[0] : c <= 0;
        case '<':
          return c < 0;
        case '^':
          return c >= 0 && v[0] === b[0];
        case '~':
          return c >= 0 && v[0] === b[0] && (majorOnly || v[1] === b[1]);
        case '~=':
          return c >= 0 && (majorOnly || v[0] === b[0]);
        default:
          return majorOnly ? v[0] === b[0] : c === 0;
      }
    }),
  );
}

// ---------------------------------------------------------------- manifests

/** One manifest's word on one runtime: the range it states, or none. */
interface Manifest {
  file: string;
  /** The range as a pip or npm range (`>=3.8,<3.15`, `^20.19.0 || >=22.12.0`, `>=17`); undefined when it states none. */
  range?: string;
}

function pythonManifest(rel: string): Manifest {
  const text = read(rel) ?? '';
  const base = posix.basename(rel);
  let range: string | undefined;
  if (base === 'pyproject.toml') range = text.match(/^\s*requires-python\s*=\s*["']([^"']+)["']/m)?.[1];
  else if (base === 'setup.py') range = text.match(/python_requires\s*=\s*["']([^"']+)["']/)?.[1];
  else {
    // A lock compiled by `uv pip compile --python-version X` supports X and later.
    const v = text.match(/^#.*--python-version[ =](\d+(?:\.\d+)?)/m)?.[1];
    if (v !== undefined) range = `>=${v}`;
  }
  return { file: rel, range };
}

function nodeManifest(rel: string): Manifest {
  const text = read(rel);
  const engines = text === undefined ? undefined : (JSON.parse(text) as { engines?: { node?: unknown } }).engines;
  return { file: rel, range: typeof engines?.node === 'string' ? engines.node : undefined };
}

function javaManifest(rel: string): Manifest {
  const pom = read(rel) ?? '';
  const v =
    pom.match(/<release>\s*(\d+(?:\.\d+)?)\s*<\/release>/)?.[1] ??
    pom.match(/<maven\.compiler\.release>\s*(\d+(?:\.\d+)?)\s*</)?.[1] ??
    pom.match(/<maven\.compiler\.source>\s*(\d+(?:\.\d+)?)\s*</)?.[1];
  if (v === undefined) return { file: rel };
  // "1.8" is Java 8.
  const [major, minor] = majorMinor(v);
  return { file: rel, range: `>=${major === 1 ? minor : `${major}.${minor}`}` };
}

function goManifest(rel: string): Manifest {
  // The `go` directive, not `toolchain`: the least release the module accepts.
  const v = read(rel)?.match(/^go\s+(\d+\.\d+(?:\.\d+)?)\s*$/m)?.[1];
  return { file: rel, range: v === undefined ? undefined : `>=${v}` };
}

const MANIFEST_NAMES: Record<Runtime, RegExp> = {
  Python: /^(?:pyproject\.toml|setup\.py|requirements[\w.-]*\.txt)$/,
  'Node.js': /^package\.json$/,
  Go: /^go\.mod$/,
  Java: /^pom\.xml$/,
};

const MANIFEST_READERS: Record<Runtime, (rel: string) => Manifest> = {
  Python: pythonManifest,
  'Node.js': nodeManifest,
  Go: goManifest,
  Java: javaManifest,
};

const SDK_MANIFESTS: Record<Runtime, () => Manifest | undefined> = {
  Python: () => {
    const toml = pythonManifest('sdk/python/pyproject.toml');
    return toml.range !== undefined ? toml : pythonManifest('sdk/python/setup.py');
  },
  'Node.js': () => nodeManifest('sdk/typescript/package.json'),
  Go: () => undefined,
  Java: () => javaManifest('sdk/java/pom.xml'),
};

const SDK_FOLDERS: Record<string, Runtime> = { 'sdk/python': 'Python', 'sdk/typescript': 'Node.js', 'sdk/java': 'Java' };

/** What governs a page for a runtime: a manifest (perhaps stating no range), or the reason none does. */
type Governor = { manifest: Manifest } | { none: string };

function governorFor(page: string, runtime: Runtime, exampleFiles: readonly string[]): Governor {
  const sdk = Object.keys(SDK_FOLDERS).find((d) => page.startsWith(`${d}/`));
  if (sdk !== undefined) {
    const sdkRuntime = SDK_FOLDERS[sdk];
    if (sdkRuntime !== runtime) return { none: `${sdk} has no ${runtime} manifest` };
    const m = SDK_MANIFESTS[runtime]();
    return m ? { manifest: m } : { none: `${sdk} has no ${runtime} manifest` };
  }
  const example = page.match(/^examples\/([^/]+)\//)?.[1];
  if (example !== undefined) {
    const own = exampleFiles
      .filter((f) => f.startsWith(`examples/${example}/`) && MANIFEST_NAMES[runtime].test(posix.basename(f)))
      .map(MANIFEST_READERS[runtime]);
    if (own.length > 0) {
      const stating = own.filter((m) => m.range !== undefined);
      // Several manifests that state a range: the one with the lowest floor.
      const chosen = stating.sort((a, b) => compare(rangeFloor(a.range!) ?? [0, 0], rangeFloor(b.range!) ?? [0, 0]))[0];
      return { manifest: chosen ?? own[0]! };
    }
  }
  if (page.startsWith('examples/')) {
    const m = SDK_MANIFESTS[runtime]();
    return m ? { manifest: m } : { none: `no example manifest and no ${runtime} SDK` };
  }
  if (page.startsWith('infrastructure/')) {
    if (runtime === 'Go') return { manifest: goManifest('apps/backend/go.mod') };
    if (runtime === 'Node.js') return { manifest: nodeManifest('apps/web/package.json') };
    return { none: `no manifest governs ${runtime} under infrastructure/` };
  }
  return { none: `no manifest governs ${runtime} for this page` };
}

// ---------------------------------------------------------------- statements

const RUNTIME_NAMES: Array<[Runtime, string]> = [
  ['Python', 'Python'],
  ['Node.js', String.raw`Node(?:\.js|JS)?`],
  ['Go', String.raw`Go(?:lang)?`],
  ['Java', String.raw`(?:Java|(?:Open)?JDK)`],
];
const VERSION = String.raw`v?(\d+(?:\.\d+){0,2})(?![\d.]*[xX\w-])`;
// Between the name and the version: emphasis, a colon, "version", "(need", ">=".
const GAP = String.raw`(?:\*\*|__)?:?(?:\*\*|__)?\s*(?:version\s+)?(?:\((?:need|requires?)\s+)?(?:>=\s*)?`;
const FLOOR_AFTER = String.raw`^(?:\+|\.x\+|\s+or\s+(?:later|higher|newer|above|greater)|\s*\(minimum\))`;
const FLOOR_BEFORE = />=\s*v?$/;
const CUE = /^\W*(?:Prerequisites?|Requires?|Required|Requirements?|Tech Stack)\b/i;

// A version in a setup command: one release, not a floor. The version may not run on into `.x` or a word.
const SETUP_VERSION = String.raw`['"]?v?(\d+(?:\.\d+){0,2})(?![\d.]*[xX*])(?![\w.])`;
const SETUP_COMMANDS: Array<[Runtime, RegExp]> = [
  ['Python', new RegExp(String.raw`(?:--python(?:-version)?[ =]|python-version:\s*|\bpyenv\s+(?:install|local|global|shell)\s+|\buv\s+python\s+(?:install|pin)\s+|\bbrew\s+install\s+python@)${SETUP_VERSION}`, 'g')],
  ['Python', /(?<![\w./-])python(\d\.\d+)(?=\s)/g],
  ['Node.js', new RegExp(String.raw`(?:node-version:\s*|\b(?:nvm|fnm)\s+(?:install|use|alias\s+default)\s+|\bvolta\s+install\s+node@|\bbrew\s+install\s+node@)${SETUP_VERSION}`, 'g')],
  ['Go', new RegExp(String.raw`(?:go-version:\s*|\bbrew\s+install\s+go@)${SETUP_VERSION}`, 'g')],
  ['Java', new RegExp(String.raw`(?:java-version:\s*|\bsdk\s+install\s+java\s+|\bbrew\s+install\s+openjdk@)${SETUP_VERSION}`, 'g')],
  ['Java', /\bopenjdk-(\d+)-(?:jdk|jre)\b/g],
];

const BADGE = /img\.shields\.io\/badge\/(python|node(?:\.?js)?|go(?:lang)?|java|jdk)-([^-/)\s]+)-/gi;

interface Statement {
  page: string;
  line: number;
  runtime: Runtime;
  version: MajorMinor;
  /** A floor is held to the manifest's floor; a setup command's single release to the manifest's range. */
  kind: 'floor' | 'setup';
}

function stripInlineCode(line: string): string {
  return line.replace(/`[^`]*`/g, ' ');
}

function badgeRuntime(label: string): Runtime {
  const l = label.toLowerCase();
  if (l === 'python') return 'Python';
  if (l.startsWith('node')) return 'Node.js';
  if (l.startsWith('go')) return 'Go';
  return 'Java';
}

/** Every version statement of a page: per line and runtime the lowest floor, and each setup release. */
function statementsIn(page: string, text: string): Statement[] {
  // A changelog records what a past release said, not what to install.
  if (/changelog/i.test(posix.basename(page))) return [];
  const out: Statement[] = [];
  let fence: string | undefined;
  text.split(/\r?\n/).forEach((raw, i) => {
    const at = { page, line: i + 1 };
    const opener = raw.match(/^\s*(`{3,}|~{3,})/)?.[1];
    if (opener !== undefined) {
      if (fence === undefined) fence = opener[0];
      else if (opener[0] === fence) fence = undefined;
      return;
    }
    // Setup commands are read in code and prose alike.
    for (const [runtime, pattern] of SETUP_COMMANDS) {
      for (const m of raw.matchAll(pattern)) out.push({ ...at, runtime, version: majorMinor(m[1] ?? '0'), kind: 'setup' });
    }
    if (fence === undefined) {
      for (const m of raw.matchAll(BADGE)) {
        const message = decodeURIComponent((m[2] ?? '').replace(/__/g, '_').replace(/_/g, ' '));
        const v = message.match(/^\s*(?:>=\s*)?v?(\d+(?:\.\d+)?)\s*(?:\+|or\s+(?:later|higher|newer))?\s*$/)?.[1];
        if (v !== undefined) out.push({ ...at, runtime: badgeRuntime(m[1] ?? ''), version: majorMinor(v), kind: 'floor' });
      }
    }
    let line = raw;
    if (fence !== undefined) {
      // In a code block, only a comment speaks to the reader.
      if (!/(?:^|\s)(?:#|\/\/)\s/.test(line)) return;
    } else {
      line = stripInlineCode(line);
    }
    const cued = fence === undefined && CUE.test(line.replace(/^\s*(?:[-*>]|\d+\.)\s+/, ''));
    for (const [runtime, name] of RUNTIME_NAMES) {
      const pattern = new RegExp(String.raw`(?<![\w./-])${name}(?![\w-])${GAP}${VERSION}`, 'g');
      const versions: MajorMinor[] = [];
      for (const m of line.matchAll(pattern)) {
        const after = line.slice((m.index ?? 0) + m[0].length);
        const floor = new RegExp(FLOOR_AFTER).test(after) || FLOOR_BEFORE.test(m[0].slice(0, -(m[1] ?? '').length));
        if (floor || cued) versions.push(majorMinor(m[1] ?? '0'));
      }
      const version = lowest(versions);
      if (version) out.push({ ...at, runtime, version, kind: 'floor' });
    }
  });
  return out;
}

// ---------------------------------------------------------------- comparison

interface Finding {
  page: string;
  line: number;
  statement: string;
}

/** The finding for one statement, or undefined when the manifest agrees. */
function judge(s: Statement, g: Governor): string | undefined {
  const said = `${s.runtime} ${show(s.version)} ${s.kind === 'floor' ? 'stated' : 'set up'}`;
  if ('none' in g) return `${said}, ${g.none}`;
  const { file, range } = g.manifest;
  if (range === undefined) return `${said}, ${file} states no ${s.runtime} version`;
  if (s.kind === 'setup') return admits(range, s.version) ? undefined : `${said}, ${file} admits ${range}`;
  const floor = rangeFloor(range);
  if (floor === undefined) return `${said}, ${file} states no ${s.runtime} floor in ${range}`;
  return compare(s.version, floor) === 0 ? undefined : `${said}, ${file} ${show(floor)}`;
}

function scan(pages: Array<[string, string]>, exampleFiles: readonly string[]): { statements: Statement[]; findings: Finding[] } {
  const statements = pages.flatMap(([page, text]) => statementsIn(page, text));
  const findings: Finding[] = [];
  const seen = new Set<string>();
  for (const s of statements) {
    const statement = judge(s, governorFor(s.page, s.runtime, exampleFiles));
    if (statement === undefined) continue;
    const key = `${s.page}: ${statement}`;
    if (seen.has(key)) continue;
    seen.add(key);
    findings.push({ page: s.page, line: s.line, statement });
  }
  return { statements, findings };
}

// ---------------------------------------------------------------- tests

const exampleFiles = trackedExampleFiles();
const pages: Array<[string, string]> = trackedMarkdown().map((f) => [f, read(f) ?? '']);
const found = scan(pages, exampleFiles);
const keyOf = (g: { page: string; statement: string }): string => `${g.page}: ${g.statement}`;

describe('language versions the examples, SDK and infrastructure Markdown ask for, against the manifests', () => {
  it('reads the Markdown of all three folders, the governing manifests and version statements', () => {
    for (const folder of FOLDERS) expect(pages.some(([p]) => p.startsWith(`${folder}/`)), folder).toBe(true);
    for (const runtime of ['Python', 'Node.js', 'Java'] as const) {
      expect(SDK_MANIFESTS[runtime]()?.range, `the ${runtime} SDK's manifest states no version`).toBeDefined();
    }
    expect(goManifest('apps/backend/go.mod').range, 'apps/backend/go.mod states no go directive').toBeDefined();
    expect(found.statements.length, 'no version statement was found').toBeGreaterThan(0);
    for (const folder of ['examples', 'sdk']) {
      expect(found.statements.some((s) => s.page.startsWith(`${folder}/`)), `no statement under ${folder}/`).toBe(true);
    }
    console.log(
      `outer-markdown-versions: ${pages.length} pages, ${found.statements.length} statements, ${KNOWN_GAPS.length} gaps listed`,
    );
  });

  it('every statement that differs from its manifest, or cannot be checked, is in KNOWN_GAPS', () => {
    const known = new Set(KNOWN_GAPS.map(keyOf));
    const report = found.findings.filter((f) => !known.has(keyOf(f))).map((f) => `${f.page}:${f.line}: ${f.statement}`);
    expect(report, report.join('\n')).toEqual([]);
  });

  it('every KNOWN_GAPS entry is still a gap, once, with a reason, so the list only shrinks', () => {
    const now = new Set(found.findings.map(keyOf));
    const mended = KNOWN_GAPS.filter((g) => !now.has(keyOf(g))).map(keyOf);
    expect(mended, `no longer a gap; remove from KNOWN_GAPS:\n${mended.join('\n')}`).toEqual([]);
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length, keyOf(g)).toBeGreaterThan(0);
  });

  it('holds each page to the manifest that governs it', () => {
    const files = ['examples/own/requirements.txt', 'examples/own/README.md', ...exampleFiles];
    const govern = (page: string, runtime: Runtime): string => {
      const g = governorFor(page, runtime, files);
      return 'none' in g ? `none: ${g.none}` : g.manifest.file;
    };
    expect(govern('sdk/python/docs/X.md', 'Python')).toBe('sdk/python/setup.py');
    expect(govern('sdk/python/README.md', 'Node.js')).toBe('none: sdk/python has no Node.js manifest');
    expect(govern('sdk/typescript/README.md', 'Node.js')).toBe('sdk/typescript/package.json');
    expect(govern('sdk/java/README.md', 'Java')).toBe('sdk/java/pom.xml');
    expect(govern('examples/own/README.md', 'Python')).toBe('examples/own/requirements.txt');
    expect(govern('examples/own/README.md', 'Java')).toBe('sdk/java/pom.xml');
    expect(govern('examples/own/README.md', 'Go')).toBe('none: no example manifest and no Go SDK');
    expect(govern('examples/README.md', 'Python')).toBe('sdk/python/setup.py');
    expect(govern('infrastructure/README.md', 'Go')).toBe('apps/backend/go.mod');
    expect(govern('infrastructure/README.md', 'Node.js')).toBe('apps/web/package.json');
    expect(govern('infrastructure/README.md', 'Python')).toBe('none: no manifest governs Python under infrastructure/');
  });

  it('reports a made-up page asking for a version its manifest refuses', () => {
    const python = SDK_MANIFESTS.Python()!;
    const floor = rangeFloor(python.range!)!;
    const lower: MajorMinor = floor[1] > 0 ? [floor[0], floor[1] - 1] : [floor[0] - 1, 99];
    const run = (page: string, text: string) => scan([[page, text]], exampleFiles).findings.map((f) => f.statement);
    expect(run('sdk/python/X.md', `- Python ${show(lower)}+\n`)).toEqual([
      `Python ${show(lower)} stated, ${python.file} ${show(floor)}`,
    ]);
    expect(run('sdk/python/X.md', `- Python ${show(floor)}+\n`)).toEqual([]);
    expect(run('sdk/python/X.md', '```yaml\n    python-version: 2.7\n```\n')).toEqual([
      `Python 2.7 set up, ${python.file} admits ${python.range}`,
    ]);
    expect(run('infrastructure/X.md', 'Prerequisites: Python 3.11+\n')).toEqual([
      'Python 3.11 stated, no manifest governs Python under infrastructure/',
    ]);
  });

  it('reads floors, badges and setup commands, and leaves image tags, code and measurements out', () => {
    const stated = (text: string) =>
      statementsIn('sdk/x.md', text).map((s) => `${s.runtime} ${show(s.version)} ${s.kind}`);
    expect(stated('- Java 17 or higher')).toEqual(['Java 17.0 floor']);
    expect(stated('**Tech Stack**: Python 3.11+, Java 17+, AIM A2A SDK')).toEqual(['Python 3.11 floor', 'Java 17.0 floor']);
    expect(stated('Requires Node.js 20.19 or a later 20.x release, or Node.js 22.12 or later.')).toEqual([
      'Node.js 20.19 floor',
    ]);
    expect(stated('```python\nPython >= 3.8  # Minimum supported version\n```')).toEqual(['Python 3.8 floor']);
    expect(stated('[![Python](https://img.shields.io/badge/python-3.11%2B-blue.svg)](x)')).toEqual(['Python 3.11 floor']);
    expect(stated('[![Node](https://img.shields.io/badge/node-%3E%3D20-green)](x)')).toEqual(['Node.js 20.0 floor']);
    expect(stated('[![Python](https://img.shields.io/pypi/pyversions/aim-sdk.svg)](x)')).toEqual([]);
    expect(stated('```yaml\n        with:\n          python-version: 3.11\n```')).toEqual(['Python 3.11 setup']);
    expect(stated('   `uv pip compile requirements.in --universal --python-version 3.11 -o requirements.txt`.')).toEqual([
      'Python 3.11 setup',
    ]);
    expect(stated('```bash\nnvm use 20\npyenv install 3.12.1\npython3.11 -m venv .venv\n```')).toEqual([
      'Node.js 20.0 setup',
      'Python 3.12 setup',
      'Python 3.11 setup',
    ]);
    expect(stated('```bash\nsudo apt-get install -y openjdk-17-jdk\nbrew install go@1.25\n```')).toEqual([
      'Java 17.0 setup',
      'Go 1.25 setup',
    ]);
    expect(stated("```yaml\nnode-version: '20.x'\n```")).toEqual([]);
    expect(stated('```dockerfile\nFROM python:3.11-slim\n```')).toEqual([]);
    expect(stated('lib/python3.11/site-packages')).toEqual([]);
    expect(stated('Measured on Python 3.14.3 and Java 21.0.12.')).toEqual([]);
    expect(stated('  - Backend (Go/Fiber) - 1 vCPU, 2GB RAM')).toEqual([]);
    expect(statementsIn('sdk/x/CHANGELOG.md', '- Python 3.7+')).toEqual([]);
  });

  it('reads the manifest range forms', () => {
    expect(rangeFloor('>=3.8,<3.15')).toEqual([3, 8]);
    expect(rangeFloor('^20.19.0 || >=22.12.0')).toEqual([20, 19]);
    expect(admits('>=3.8,<3.15', [3, 11])).toBe(true);
    expect(admits('>=3.8,<3.15', [3, 15])).toBe(false);
    expect(admits('>=3.8,<3.15', [3, 7])).toBe(false);
    expect(admits('^20.19.0 || >=22.12.0', [20, 19])).toBe(true);
    expect(admits('^20.19.0 || >=22.12.0', [21, 0])).toBe(false);
    expect(admits('^20.19.0 || >=22.12.0', [22, 12])).toBe(true);
    expect(admits('>=17', [21, 0])).toBe(true);
  });
});
