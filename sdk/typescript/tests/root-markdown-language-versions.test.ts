// Checks that each Python, Node.js, Go or Java version the Markdown at the repository's root (all but README.md)
// and under tests/ and apps/ asks a reader to have matches the manifest governing that page. To mend a gap,
// correct the page (or the manifest, when the page is right) and remove its entry from KNOWN_GAPS; a new
// mismatch must be mended or listed.

import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * tests/outer-markdown-versions.test.ts holds the versions the examples, SDK
 * and infrastructure Markdown ask for to the manifests. This test carries it
 * to the Markdown a contributor opens first: the files at the repository's
 * root other than README.md (CONTRIBUTING.md among them) and the Markdown
 * under tests/ and apps/.
 *
 * Pages: the tracked Markdown at the root other than README.md and under
 * tests/ and apps/, node_modules and build output left out, the set of
 * tests/root-markdown-http-routes.test.ts, repeated here as it stands. The
 * rules below are those of tests/outer-markdown-versions.test.ts, copied here:
 * that file exports nothing, and importing a test file would run its tests a
 * second time. A changelog is read but gives no statement: it records what a
 * past release said, not what to install.
 *
 * The governing manifest, read as text, from the manifests that test reads:
 *   apps/backend/...  the `go` directive of apps/backend/go.mod for Go;
 *   apps/web/...      `engines.node` of apps/web/package.json for Node.js;
 *   the root, tests/  under no single component, as examples/README.md is: the
 *                     SDK in the language for Python (`requires-python` of
 *                     sdk/python/pyproject.toml, else `python_requires` of
 *                     setup.py), Node.js (`engines.node` of
 *                     sdk/typescript/package.json) and Java (`<release>`, else
 *                     `maven.compiler.release`, else `maven.compiler.source`
 *                     of sdk/java/pom.xml); for Go, which has no SDK, the
 *                     `go` directive of apps/backend/go.mod, as infrastructure/
 *                     is held.
 * Where that manifest states no version for the runtime, or no manifest
 * governs it (Python under apps/backend/, say), the statement cannot be
 * checked and is a gap of its own.
 *
 * Statements: a line naming the runtime with a version marked as a floor
 * ("3.11+", "17 or higher", ">= 3.8", "3.8 (minimum)") or on a line opening
 * with a cue ("Prerequisites", "Requires", "Tech Stack"); inline code dropped;
 * in a code block only a comment line counts; an image tag such as
 * `FROM python:3.11-slim` is not a statement. Such a statement differs when
 * its major or minor differs from the manifest's floor, in either direction.
 * A static shields.io badge (`badge/python-3.11%2B-blue`) is a floor read the
 * same way; a version in a setup command, in code or prose
 * (`python-version: 3.11`, `--python-version 3.11`, `pyenv install 3.11`,
 * `nvm use 20`, `brew install openjdk@17`, `openjdk-17-jdk`), picks one
 * release and differs only when the manifest's range does not admit it.
 */

/** A statement that differs from its manifest, or cannot be checked. Remove the entry when it is mended. */
interface Gap {
  page: string;
  /** The line the statement stood on when it was listed; the match is on page and statement, as lines move. */
  line: number;
  /** The statement and the finding, as the test words it: `Python 3.11 stated, sdk/python/setup.py 3.8`. */
  statement: string;
  reason: string;
}

// Empty: every version statement in these pages matched its manifest when this test was written
// (CONTRIBUTING.md's Go 1.25 and Node.js 20.19, apps/backend/README.md's Go 1.25).
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');

type Runtime = 'Python' | 'Node.js' | 'Go' | 'Java';
type MajorMinor = [number, number];

// ---------------------------------------------------------------- files

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

/** The tracked Markdown files this test reads. */
function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter(
      (p) =>
        /\.(md|markdown|mdx)$/i.test(p) &&
        p !== 'README.md' &&
        (!p.includes('/') || /^(?:tests|apps)\//.test(p)) &&
        !LEFT_OUT_DIR.test(p),
    )
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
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

/** The manifests of the root and tests/, one per runtime. */
const PROJECT_MANIFESTS: Record<Runtime, () => Manifest> = {
  Python: () => {
    const toml = pythonManifest('sdk/python/pyproject.toml');
    return toml.range !== undefined ? toml : pythonManifest('sdk/python/setup.py');
  },
  'Node.js': () => nodeManifest('sdk/typescript/package.json'),
  Go: () => goManifest('apps/backend/go.mod'),
  Java: () => javaManifest('sdk/java/pom.xml'),
};

/** What governs a page for a runtime: a manifest (perhaps stating no range), or the reason none does. */
type Governor = { manifest: Manifest } | { none: string };

function governorFor(page: string, runtime: Runtime): Governor {
  if (page.startsWith('apps/backend/')) {
    if (runtime === 'Go') return { manifest: goManifest('apps/backend/go.mod') };
    return { none: `no manifest governs ${runtime} under apps/backend/` };
  }
  if (page.startsWith('apps/web/')) {
    if (runtime === 'Node.js') return { manifest: nodeManifest('apps/web/package.json') };
    return { none: `no manifest governs ${runtime} under apps/web/` };
  }
  const app = page.match(/^apps\/([^/]+)\//)?.[1];
  if (app !== undefined) return { none: `no manifest governs ${runtime} under apps/${app}/` };
  if (!page.includes('/') || page.startsWith('tests/')) return { manifest: PROJECT_MANIFESTS[runtime]() };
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

function scan(pages: Array<[string, string]>): { statements: Statement[]; findings: Finding[] } {
  const statements = pages.flatMap(([page, text]) => statementsIn(page, text));
  const findings: Finding[] = [];
  const seen = new Set<string>();
  for (const s of statements) {
    const statement = judge(s, governorFor(s.page, s.runtime));
    if (statement === undefined) continue;
    const key = `${s.page}: ${statement}`;
    if (seen.has(key)) continue;
    seen.add(key);
    findings.push({ page: s.page, line: s.line, statement });
  }
  return { statements, findings };
}

/** Findings no gap lists, and gaps no finding matches any longer. */
function checkGaps(findings: readonly Finding[], gaps: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const keyOf = (g: { page: string; statement: string }): string => `${g.page}: ${g.statement}`;
  const known = new Set(gaps.map(keyOf));
  const now = new Set(findings.map(keyOf));
  return {
    unlisted: findings.filter((f) => !known.has(keyOf(f))).map((f) => `${f.page}:${f.line}: ${f.statement}`),
    stale: gaps.filter((g) => !now.has(keyOf(g))).map((g) => `${g.page}:${g.line}: ${g.statement}`),
  };
}

// ---------------------------------------------------------------- tests

const files = documents();
const pages: Array<[string, string]> = files.map((f) => [f, read(f) ?? '']);
const found = scan(pages);

describe('language versions the root, tests/ and apps/ Markdown ask for, against the manifests', () => {
  it('reads the root, tests/ and apps/ Markdown, the governing manifests and version statements', () => {
    expect(files.length, 'no Markdown file was read').toBeGreaterThan(0);
    expect(files.some((f) => !f.includes('/')), 'no Markdown file at the root').toBe(true);
    expect(files).not.toContain('README.md');
    expect(files).toContain('CONTRIBUTING.md');
    for (const folder of ['tests', 'apps']) expect(files.some((f) => f.startsWith(`${folder}/`)), folder).toBe(true);
    expect(files.filter((f) => LEFT_OUT_DIR.test(f))).toEqual([]);
    for (const runtime of ['Python', 'Node.js', 'Go', 'Java'] as const) {
      expect(PROJECT_MANIFESTS[runtime]().range, `${PROJECT_MANIFESTS[runtime]().file} states no ${runtime} version`).toBeDefined();
    }
    expect(found.statements.length, 'no version statement was found').toBeGreaterThan(0);
    expect(found.statements.some((s) => s.page === 'CONTRIBUTING.md'), 'no statement in CONTRIBUTING.md').toBe(true);
    console.log(
      `root-markdown-language-versions: ${files.length} pages, ${found.statements.length} statements, ${KNOWN_GAPS.length} gaps listed`,
    );
  });

  it('every statement that differs from its manifest, or cannot be checked, is in KNOWN_GAPS', () => {
    const { unlisted } = checkGaps(found.findings, KNOWN_GAPS);
    expect(unlisted, unlisted.join('\n')).toEqual([]);
  });

  it('every KNOWN_GAPS entry is still a gap, once, with a reason, so the list only shrinks', () => {
    const { stale } = checkGaps(found.findings, KNOWN_GAPS);
    expect(stale, `no longer a gap; remove from KNOWN_GAPS:\n${stale.join('\n')}`).toEqual([]);
    const keys = KNOWN_GAPS.map((g) => `${g.page}: ${g.statement}`);
    expect(new Set(keys).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) {
      expect(files, `${g.page} is not a page this test reads`).toContain(g.page);
      expect(g.reason.trim().length, `${g.page}: ${g.statement}`).toBeGreaterThan(0);
    }
  });

  it('holds each page to the manifest that governs it', () => {
    const govern = (page: string, runtime: Runtime): string => {
      const g = governorFor(page, runtime);
      return 'none' in g ? `none: ${g.none}` : g.manifest.file;
    };
    expect(govern('CONTRIBUTING.md', 'Python')).toBe(PROJECT_MANIFESTS.Python().file);
    expect(govern('CONTRIBUTING.md', 'Node.js')).toBe('sdk/typescript/package.json');
    expect(govern('CONTRIBUTING.md', 'Go')).toBe('apps/backend/go.mod');
    expect(govern('CONTRIBUTING.md', 'Java')).toBe('sdk/java/pom.xml');
    expect(govern('tests/README.md', 'Node.js')).toBe('sdk/typescript/package.json');
    expect(govern('apps/backend/README.md', 'Go')).toBe('apps/backend/go.mod');
    expect(govern('apps/backend/README.md', 'Python')).toBe('none: no manifest governs Python under apps/backend/');
    expect(govern('apps/web/README.md', 'Node.js')).toBe('apps/web/package.json');
    expect(govern('apps/web/README.md', 'Go')).toBe('none: no manifest governs Go under apps/web/');
    expect(govern('apps/other/README.md', 'Go')).toBe('none: no manifest governs Go under apps/other/');
  });

  it('reports a made-up page asking for a version its manifest refuses, and a stale gap', () => {
    const go = PROJECT_MANIFESTS.Go();
    const floor = rangeFloor(go.range!)!;
    const lower: MajorMinor = floor[1] > 0 ? [floor[0], floor[1] - 1] : [floor[0] - 1, 99];
    const run = (page: string, text: string) => scan([[page, text]]).findings.map((f) => f.statement);
    expect(run('CONTRIBUTING.md', `- **Go**: ${show(lower)} or higher\n`)).toEqual([
      `Go ${show(lower)} stated, ${go.file} ${show(floor)}`,
    ]);
    expect(run('CONTRIBUTING.md', `- **Go**: ${show(floor)} or higher\n`)).toEqual([]);
    expect(run('tests/README.md', '```bash\nnvm use 18\n```\n')).toEqual([
      `Node.js 18.0 set up, sdk/typescript/package.json admits ${PROJECT_MANIFESTS['Node.js']().range}`,
    ]);
    expect(run('apps/backend/X.md', 'Prerequisites: Python 3.11+\n')).toEqual([
      'Python 3.11 stated, no manifest governs Python under apps/backend/',
    ]);
    const made = scan([['tests/X.md', '- Java 8+\n']]).findings;
    const gap: Gap = { page: 'tests/X.md', line: 1, statement: made[0]!.statement, reason: 'made up' };
    expect(checkGaps(made, [])).toEqual({ unlisted: [`tests/X.md:1: ${made[0]!.statement}`], stale: [] });
    expect(checkGaps(made, [gap])).toEqual({ unlisted: [], stale: [] });
    expect(checkGaps([], [gap])).toEqual({ unlisted: [], stale: [`tests/X.md:1: ${made[0]!.statement}`] });
  });

  it('reads floors, badges and setup commands, and leaves image tags, code, measurements and changelogs out', () => {
    const stated = (text: string) =>
      statementsIn('tests/x.md', text).map((s) => `${s.runtime} ${show(s.version)} ${s.kind}`);
    expect(stated('- **Go**: 1.25 or higher')).toEqual(['Go 1.25 floor']);
    expect(stated('- **Node.js**: 20.19+ or 22.13+')).toEqual(['Node.js 20.19 floor']);
    expect(stated('[![Python](https://img.shields.io/badge/python-3.11%2B-blue.svg)](x)')).toEqual(['Python 3.11 floor']);
    expect(stated('```bash\nsudo apt-get install -y openjdk-17-jdk\n```')).toEqual(['Java 17.0 setup']);
    expect(stated('```dockerfile\nFROM python:3.11-slim\n```')).toEqual([]);
    expect(stated('Measured on Python 3.14.3 and Java 21.0.12.')).toEqual([]);
    expect(stated('### Changed — the backend builds with Go 1.26.8, the toolchain')).toEqual([]);
    expect(statementsIn('CHANGELOG.md', '- Go 1.21+')).toEqual([]);
  });
});
