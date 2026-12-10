import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * The Python, Node.js, Go and Java versions the documents tell a reader to
 * have, against the minimum each manifest declares.
 *
 * Minimums, read only (this test writes no file):
 *   Python  `python_requires` of sdk/python/setup.py (the Python SDK has no
 *           pyproject.toml; a `requires-python` there is read the same way if
 *           one is added);
 *   Node    `engines.node` of package.json at the root, in sdk/typescript and
 *           in apps/web, the lowest version any `||` alternative admits. A
 *           document is held to the nearest of these above it that has the
 *           field. apps/web/package.json states no `engines` today, so a
 *           document there would be held to the root's;
 *   Go      the `go` directive of apps/backend/go.mod (not `toolchain`, which
 *           is the release the build downloads, not the least it accepts);
 *   Java    `<release>`, else `maven.compiler.release`, else
 *           `maven.compiler.source` of sdk/java/pom.xml.
 * A runtime whose manifest states no minimum has its statements left out.
 *
 * A statement is a line of README.md, CONTRIBUTING.md or a Markdown file
 * under docs/, sdk/, examples/ or infrastructure/ that names the runtime
 * ("Python", "Node.js", "Node", "Go", "Golang", "Java", "JDK", "OpenJDK")
 * followed by a version marked as a floor: "3.9+", "18 or later",
 * "17 or higher", ">= 3.8", "3.8 (minimum)", or any version on a line that
 * opens with a cue such as "Prerequisites" or "Requires". Inline code spans
 * are dropped. In a fenced code block only a line carrying a comment counts
 * ("# Check Node version (need 18+)"); an image tag such as
 * `FROM python:3.11-slim` or a `go 1.25.0` line is not a statement to the
 * reader. A version measured on ("Measured on Python 3.14.3") is not marked as
 * a floor and is not counted. The sdk/python README's Python badge is served
 * from PyPI's metadata and holds no version in the text.
 *
 * A line that names one runtime more than once ("Node.js 20.19 or a later
 * 20.x release, or Node.js 22.12 or later") is one statement, whose version is
 * the lowest it names. It differs from the manifest when major or minor
 * differs, in either direction.
 *
 * KNOWN_GAPS lists every statement that differs today, one entry per document
 * and statement. A new differing statement fails, and so does an entry that
 * no longer differs or is gone, so the list only shrinks.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

type Runtime = 'Python' | 'Node.js' | 'Go' | 'Java';
type MajorMinor = [number, number];

// The finding: each entry is a statement to correct (the document, or the
// manifest when the document is right), and is then removed from this list.
const KNOWN_GAPS: string[] = [
  // Below the manifest: a reader who follows these installs a runtime the manifest refuses.
  'docs/guides/QUICK_DEPLOYMENT_REFERENCE.md: Node.js 18.0 stated, package.json 20.0',
  'docs/specs/card-attestation-v2.md: Node.js 18.0 stated, package.json 20.0',
  'docs/use-cases/embed-in-my-app.md: Node.js 18.0 stated, package.json 20.0',
  'docs/use-cases/register-my-agent.md: Node.js 18.0 stated, package.json 20.0',
  // Above the manifest. The guides ask for Node.js 20.19 because the dashboard's
  // locked dependencies need it, while the root engines.node still says >=20.0.0.
  'CONTRIBUTING.md: Node.js 20.19 stated, package.json 20.0',
  'docs/DEPLOYMENT.md: Node.js 20.19 stated, package.json 20.0',
  'docs/demo/README.md: Node.js 22.0 stated, package.json 20.0',
  'docs/guides/CONTRIBUTING.md: Node.js 20.19 stated, package.json 20.0',
  'docs/guides/INSTALLATION.md: Node.js 20.19 stated, package.json 20.0',
  'docs/guides/QUICK_START.md: Node.js 20.19 stated, package.json 20.0',
  'docs/guides/SETUP_GUIDE.md: Node.js 20.19 stated, package.json 20.0',
  'docs/DEPLOYMENT.md: Python 3.11 stated, sdk/python 3.8',
  'docs/SDK_TEST_PLAN.md: Python 3.10 stated, sdk/python 3.8',
  'docs/use-cases/embed-in-my-app.md: Python 3.9 stated, sdk/python 3.8',
  'docs/use-cases/register-my-agent.md: Python 3.9 stated, sdk/python 3.8',
  'examples/README.md: Python 3.11 stated, sdk/python 3.8',
  'examples/flight-search-agent/README.md: Python 3.11 stated, sdk/python 3.8',
  'examples/langchain-crud-agent/README.md: Python 3.11 stated, sdk/python 3.8',
  'examples/mcp-server-demo/README.md: Python 3.11 stated, sdk/python 3.8',
];

// ---------------------------------------------------------------- manifests

function read(rel: string): string | undefined {
  const path = join(REPO_ROOT, rel);
  return existsSync(path) ? readFileSync(path, 'utf-8') : undefined;
}

function majorMinor(text: string): MajorMinor {
  const parts = text.replace(/^v/, '').split('.');
  return [Number(parts[0] ?? 0), Number(parts[1] ?? 0)];
}

function show(v: MajorMinor): string {
  return `${v[0]}.${v[1]}`;
}

function lowest(versions: MajorMinor[]): MajorMinor | undefined {
  return [...versions].sort((a, b) => a[0] - b[0] || a[1] - b[1])[0];
}

/** The lowest version a pip or npm range admits, from its `>=`, `^`, `~`, `~=`, `==` or bare bounds. */
function rangeFloor(range: string): MajorMinor | undefined {
  const floors: MajorMinor[] = [];
  for (const alternative of range.split('||')) {
    const bounds = [...alternative.matchAll(/(>=|<=|>|<|\^|~=|~|==|=)?\s*v?(\d+(?:\.\d+){0,2})/g)];
    const lower = bounds.filter((m) => !(m[1] ?? '').startsWith('<'));
    const found = lower.map((m) => majorMinor(m[2] ?? '0'));
    const floor = lowest(found);
    if (floor) floors.push(floor);
  }
  return lowest(floors);
}

function pythonMinimum(): MajorMinor | undefined {
  const pyproject = read('sdk/python/pyproject.toml');
  const fromToml = pyproject?.match(/^\s*requires-python\s*=\s*["']([^"']+)["']/m)?.[1];
  const setup = read('sdk/python/setup.py');
  const fromSetup = setup?.match(/python_requires\s*=\s*["']([^"']+)["']/)?.[1];
  const range = fromToml ?? fromSetup;
  return range === undefined ? undefined : rangeFloor(range);
}

const NODE_MANIFESTS = ['package.json', 'sdk/typescript/package.json', 'apps/web/package.json'];

function nodeMinimums(): Map<string, MajorMinor> {
  const out = new Map<string, MajorMinor>();
  for (const rel of NODE_MANIFESTS) {
    const text = read(rel);
    if (text === undefined) continue;
    const engines = (JSON.parse(text) as { engines?: { node?: unknown } }).engines;
    if (typeof engines?.node !== 'string') continue;
    const floor = rangeFloor(engines.node);
    if (floor) out.set(rel.replace(/\/?package\.json$/, ''), floor);
  }
  return out;
}

function goMinimum(): MajorMinor | undefined {
  const v = read('apps/backend/go.mod')?.match(/^go\s+(\d+\.\d+(?:\.\d+)?)\s*$/m)?.[1];
  return v === undefined ? undefined : majorMinor(v);
}

function javaMinimum(): MajorMinor | undefined {
  const pom = read('sdk/java/pom.xml');
  if (pom === undefined) return undefined;
  const v =
    pom.match(/<release>\s*(\d+(?:\.\d+)?)\s*<\/release>/)?.[1] ??
    pom.match(/<maven\.compiler\.release>\s*(\d+(?:\.\d+)?)\s*</)?.[1] ??
    pom.match(/<maven\.compiler\.source>\s*(\d+(?:\.\d+)?)\s*</)?.[1];
  if (v === undefined) return undefined;
  // "1.8" is Java 8.
  const [major, minor] = majorMinor(v);
  return major === 1 ? [minor, 0] : [major, minor];
}

interface Minimums {
  python?: MajorMinor;
  /** Keyed by the manifest's directory, '' for the root. */
  node: Map<string, MajorMinor>;
  go?: MajorMinor;
  java?: MajorMinor;
}

function readMinimums(): Minimums {
  return { python: pythonMinimum(), node: nodeMinimums(), go: goMinimum(), java: javaMinimum() };
}

/** The minimum a document is held to for one runtime, and the manifest it came from. */
function minimumFor(
  runtime: Runtime,
  doc: string,
  m: Minimums,
): { version: MajorMinor; manifest: string } | undefined {
  switch (runtime) {
    case 'Python':
      return m.python && { version: m.python, manifest: 'sdk/python' };
    case 'Go':
      return m.go && { version: m.go, manifest: 'apps/backend/go.mod' };
    case 'Java':
      return m.java && { version: m.java, manifest: 'sdk/java/pom.xml' };
    case 'Node.js': {
      const dirs = [...m.node.keys()].filter((d) => d === '' || doc.startsWith(`${d}/`));
      const nearest = dirs.sort((a, b) => b.length - a.length)[0];
      if (nearest === undefined) return undefined;
      return { version: m.node.get(nearest)!, manifest: nearest === '' ? 'package.json' : `${nearest}/package.json` };
    }
  }
}

// ---------------------------------------------------------------- documents

const LEFT_OUT = new Set(['node_modules', '.git', 'dist', 'build', '.next', 'vendor', '.venv', 'venv', 'coverage']);

function markdownFiles(): string[] {
  const out = ['README.md', 'CONTRIBUTING.md'].filter((f) => existsSync(join(REPO_ROOT, f)));
  const walk = (rel: string) => {
    for (const e of readdirSync(join(REPO_ROOT, rel), { withFileTypes: true })) {
      if (LEFT_OUT.has(e.name) || e.name.endsWith('.egg-info')) continue;
      const child = `${rel}/${e.name}`;
      if (e.isDirectory()) walk(child);
      // A changelog records what a past release said, not what to install.
      else if (e.isFile() && e.name.endsWith('.md') && !/changelog/i.test(e.name)) out.push(child);
    }
  };
  for (const dir of ['docs', 'sdk', 'examples', 'infrastructure']) {
    if (existsSync(join(REPO_ROOT, dir))) walk(dir);
  }
  return out.sort();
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

interface Statement {
  doc: string;
  line: number;
  runtime: Runtime;
  version: MajorMinor;
}

function stripInlineCode(line: string): string {
  return line.replace(/`[^`]*`/g, ' ');
}

/** Every version statement of the document's text, one per line and runtime. */
function statementsIn(doc: string, text: string): Statement[] {
  const out: Statement[] = [];
  let fence: string | undefined;
  text.split(/\r?\n/).forEach((raw, i) => {
    const opener = raw.match(/^\s*(`{3,}|~{3,})/)?.[1];
    if (opener !== undefined) {
      if (fence === undefined) fence = opener[0];
      else if (opener[0] === fence) fence = undefined;
      return;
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
      if (version) out.push({ doc, line: i + 1, runtime, version });
    }
  });
  return out;
}

function gapKey(doc: string, runtime: Runtime, stated: MajorMinor, manifest: string, min: MajorMinor): string {
  return `${doc}: ${runtime} ${show(stated)} stated, ${manifest} ${show(min)}`;
}

interface Scan {
  statements: Statement[];
  gaps: string[];
}

function scan(docs: Array<[string, string]>, m: Minimums): Scan {
  const statements = docs.flatMap(([doc, text]) => statementsIn(doc, text));
  const gaps = new Set<string>();
  const compared = statements.filter((s) => minimumFor(s.runtime, s.doc, m) !== undefined);
  for (const s of compared) {
    const min = minimumFor(s.runtime, s.doc, m)!;
    if (s.version[0] !== min.version[0] || s.version[1] !== min.version[1]) {
      gaps.add(gapKey(s.doc, s.runtime, s.version, min.manifest, min.version));
    }
  }
  return { statements: compared, gaps: [...gaps].sort() };
}

// ---------------------------------------------------------------- tests

const minimums = readMinimums();
const onDisk: Array<[string, string]> = markdownFiles().map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf-8')]);
const found = scan(onDisk, minimums);

describe('runtime versions the documents ask for, against the manifests', () => {
  it('reads a minimum from the manifests and finds version statements', () => {
    const read = [minimums.python, minimums.go, minimums.java, ...minimums.node.values()].filter(Boolean);
    expect(read.length, 'no manifest minimum was read').toBeGreaterThan(0);
    expect(onDisk.length, 'no Markdown file was read').toBeGreaterThan(0);
    expect(found.statements.length, 'no version statement was found').toBeGreaterThan(0);
  });

  it('every statement that differs from its manifest is in KNOWN_GAPS', () => {
    const known = new Set(KNOWN_GAPS);
    expect(found.gaps.filter((g) => !known.has(g))).toEqual([]);
  });

  it('every KNOWN_GAPS entry still differs, so the list only shrinks', () => {
    const now = new Set(found.gaps);
    expect(KNOWN_GAPS.filter((g) => !now.has(g))).toEqual([]);
    expect(new Set(KNOWN_GAPS).size).toBe(KNOWN_GAPS.length);
  });

  it('a made-up line stating a lower Python version than the manifest is reported', () => {
    expect(minimums.python, 'sdk/python states no python_requires').toBeDefined();
    const py = minimums.python!;
    const lower: MajorMinor = py[1] > 0 ? [py[0], py[1] - 1] : [py[0] - 1, 99];
    const doc = 'docs/made-up.md';
    const result = scan([[doc, `# Made up\n\n- Python ${show(lower)}+\n`]], minimums);
    expect(result.gaps).toEqual([gapKey(doc, 'Python', lower, 'sdk/python', py)]);
    // The manifest's own version on the same line passes.
    expect(scan([[doc, `- Python ${show(py)}+\n`]], minimums).gaps).toEqual([]);
  });

  it('reads the statement forms and leaves image tags, code and measurements out', () => {
    const stated = (text: string) =>
      statementsIn('docs/x.md', text).map((s) => `${s.runtime} ${show(s.version)}`);
    expect(stated('- **Go**: 1.25 or higher')).toEqual(['Go 1.25']);
    expect(stated('- **Node.js 20.19+ or 22.13+** - [Install](https://nodejs.org/)')).toEqual(['Node.js 20.19']);
    expect(stated('Requires Node.js 20.19 or a later 20.x release, or Node.js 22.12 or later.')).toEqual([
      'Node.js 20.19',
    ]);
    expect(stated('implements it in Node.js 18 or later with no dependencies.')).toEqual(['Node.js 18.0']);
    expect(stated('Prerequisites: Docker, Go 1.25+, Node.js 20.19+ or 22.13+, Python 3.11+.')).toEqual([
      'Python 3.11',
      'Node.js 20.19',
      'Go 1.25',
    ]);
    expect(stated('Prerequisites: Docker (Desktop), Node 22 on the host')).toEqual(['Node.js 22.0']);
    expect(stated('- Java 17 or higher')).toEqual(['Java 17.0']);
    expect(stated('Install JDK 17+ first.')).toEqual(['Java 17.0']);
    expect(stated('- Python 3.8 (minimum)')).toEqual(['Python 3.8']);
    expect(stated('```bash\n# Check Node version (need 18+)\nnode --version\n```')).toEqual(['Node.js 18.0']);
    expect(stated('```python\nPython >= 3.8  # Minimum supported version\n```')).toEqual(['Python 3.8']);
    expect(stated('```dockerfile\nFROM python:3.11-slim\n```')).toEqual([]);
    expect(stated('```\ngo 1.25.0\n```')).toEqual([]);
    expect(stated('Measured on Python 3.14.3 and Java 21.0.12.')).toEqual([]);
    expect(stated("which Node 20's fetch drops")).toEqual([]);
    expect(stated('| Python SDK v1.14.0 | 19 |')).toEqual([]);
    expect(stated('Run `uv python install 3.9+` first.')).toEqual([]);
    expect(stated('- Go 1.2x')).toEqual([]);
  });

  it('takes the floor of each manifest range form', () => {
    expect(rangeFloor('>=3.8,<3.15')).toEqual([3, 8]);
    expect(rangeFloor('^20.19.0 || >=22.12.0')).toEqual([20, 19]);
    expect(rangeFloor('>=20.0.0')).toEqual([20, 0]);
    expect(rangeFloor('~=3.10')).toEqual([3, 10]);
    expect(rangeFloor('<4')).toBeUndefined();
  });
});
