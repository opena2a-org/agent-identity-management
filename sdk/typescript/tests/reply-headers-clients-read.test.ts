import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every reply header the repository's own client code reads from an HTTP
 * response is a header the backend's Go code sets. A client that reads a
 * header the server never sets gets nothing and fails silently.
 *
 * Read side: the non-test source of the Python SDK (sdk/python), the
 * TypeScript SDK (sdk/typescript/src), the Java SDK (sdk/java/src/main), the
 * web app (apps/web) and examples/. A name counts as read when it is a
 * quoted literal argument of .headers.get( / headers.get( / .getHeader( /
 * .firstValue( / .getHeaderField( / response.header( / .headers[ .
 * Lines that are comments are skipped.
 *
 * Set side: the non-test Go files under apps/backend. A name counts as set
 * when it is a quoted literal argument of .Set( / .Add( / .Header( / a
 * Header().Set( chain, or a key of a Header[...] assignment. Packages whose
 * directory name ends in "test" (fake servers such as ccptest) are left out.
 *
 * Names are compared without regard to case. The test only reads files.
 *
 * FRAMEWORK lists headers the HTTP framework or a proxy sets by itself.
 * KNOWN_GAPS lists headers a client reads that no backend code sets. A new
 * gap fails the test, and so does an entry that is no longer a gap.
 */

interface Gap {
  header: string;
  /** Path relative to the repository root of a file that reads it. */
  file: string;
  /** Line in that file that reads it. */
  line: number;
  /** What the reader loses. */
  reason: string;
}

interface Framework {
  header: string;
  reason: string;
}

const KNOWN_GAPS: Gap[] = [
  {
    header: 'Location',
    file: 'sdk/python/aim_sdk/cli.py',
    line: 1407,
    reason: 'the backend sends no redirect, so the error for a redirected exchange URL always falls back to "another address" instead of naming the target',
  },
  {
    header: 'Location',
    file: 'sdk/typescript/src/cli/init.ts',
    line: 520,
    reason: 'the backend sends no redirect, so the init error for a redirected exchange URL never names the address the server redirects to',
  },
];

// Headers the HTTP framework, the client library or a proxy sets by itself.
const FRAMEWORK: Framework[] = [
  {
    header: 'Content-Type',
    reason: 'Fiber sets it on every c.JSON / c.SendString reply, and a proxy passes it through',
  },
];

// Floors set just under the counts found today.
const MIN_READ_NAMES = 4;
const MIN_SET_NAMES = 8;

const ROOT = resolve(__dirname, '..', '..', '..');

const SKIP_DIRS = new Set([
  'node_modules', '.venv', 'venv', 'dist', 'build', 'target', '.next', '.git', '__pycache__',
  '.pytest_cache', '.mypy_cache', 'coverage', 'out', '.gradle', 'vendor', '.turbo', '.cache',
  'aim_sdk.egg-info', 'tests', 'test', '__tests__', 'e2e', '__mocks__', 'testdata',
]);

function isTestFile(name: string): boolean {
  return (
    /\.(test|spec)\.[a-z]+$/.test(name) ||
    /_test\.go$/.test(name) ||
    /^test_.*\.py$/.test(name) ||
    /_test\.py$/.test(name) ||
    name === 'conftest.py' ||
    /Tests?\.java$/.test(name)
  );
}

function walk(dir: string, exts: string[], out: string[] = []): string[] {
  const entries = readdirSync(dir, { withFileTypes: true }).sort((a, b) =>
    a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
  );
  for (const e of entries) {
    const p = join(dir, e.name);
    if (e.isDirectory()) {
      if (SKIP_DIRS.has(e.name)) continue;
      walk(p, exts, out);
    } else if (e.isFile() && exts.some((x) => e.name.endsWith(x)) && !isTestFile(e.name)) {
      out.push(p);
    }
  }
  return out;
}

function rel(p: string): string {
  return relative(ROOT, p).split(sep).join('/');
}

function isCommentLine(line: string): boolean {
  return /^\s*(#|\/\/|\*|\/\*)/.test(line);
}

const NAME = '([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)';

// ---------------------------------------------------------------------------
// Read side
// ---------------------------------------------------------------------------

const READ_ROOTS: Array<{ dir: string; exts: string[] }> = [
  { dir: 'sdk/python', exts: ['.py'] },
  { dir: 'sdk/typescript/src', exts: ['.ts'] },
  { dir: 'sdk/java/src/main', exts: ['.java'] },
  { dir: 'apps/web', exts: ['.ts', '.tsx', '.js', '.mjs'] },
  { dir: 'examples', exts: ['.py', '.ts', '.js', '.mjs', '.java', '.go'] },
];

const READ_PATTERNS: RegExp[] = [
  new RegExp(`\\bheaders\\.get\\(\\s*["']${NAME}["']`, 'g'),
  new RegExp(`\\.(?:getHeader|firstValue|getHeaderField|getFirstHeader)\\(\\s*["']${NAME}["']`, 'g'),
  new RegExp(`\\b(?:response|resp|res|r)\\.header\\(\\s*"${NAME}"`, 'g'),
  new RegExp(`\\b(?:response|resp|res|r)\\.headers\\[\\s*["']${NAME}["']\\s*\\]`, 'g'),
  new RegExp(`\\bHeader\\.Get\\(\\s*"${NAME}"`, 'g'),
];

interface ReadHit {
  name: string;
  file: string;
  line: number;
}

function collectRead(): Map<string, ReadHit[]> {
  const found = new Map<string, ReadHit[]>();
  for (const r of READ_ROOTS) {
    for (const file of walk(join(ROOT, r.dir), r.exts)) {
      readFileSync(file, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          if (isCommentLine(line)) return;
          for (const re of READ_PATTERNS) {
            re.lastIndex = 0;
            let m: RegExpExecArray | null;
            while ((m = re.exec(line)) !== null) {
              const key = m[1].toLowerCase();
              const hits = found.get(key) ?? [];
              hits.push({ name: m[1], file: rel(file), line: i + 1 });
              found.set(key, hits);
            }
          }
        });
    }
  }
  return found;
}

// ---------------------------------------------------------------------------
// Set side
// ---------------------------------------------------------------------------

function collectSet(): Set<string> {
  const set = new Set<string>();
  const patterns: RegExp[] = [
    new RegExp(`\\.(?:Set|Add)\\(\\s*"${NAME}"`, 'g'),
    new RegExp(`\\.Header\\(\\s*"${NAME}"`, 'g'),
    new RegExp(`\\bHeader\\[\\s*"${NAME}"\\s*\\]\\s*=`, 'g'),
  ];
  for (const file of walk(join(ROOT, 'apps', 'backend'), ['.go'])) {
    // Fake servers for tests (ccptest, oidctest, ...) are not the backend.
    if (/\/[a-z]*test\//.test(rel(file))) continue;
    readFileSync(file, 'utf8')
      .split('\n')
      .forEach((line) => {
        if (isCommentLine(line)) return;
        for (const re of patterns) {
          re.lastIndex = 0;
          let m: RegExpExecArray | null;
          while ((m = re.exec(line)) !== null) set.add(m[1].toLowerCase());
        }
      });
  }
  return set;
}

// ---------------------------------------------------------------------------

describe('reply headers the clients read are headers the backend sets', () => {
  const read = collectRead();
  const set = collectSet();
  const framework = new Set(FRAMEWORK.map((f) => f.header.toLowerCase()));
  const gapped = new Set(KNOWN_GAPS.map((g) => g.header.toLowerCase()));

  it('finds header names on both sides', () => {
    expect(read.size).toBeGreaterThanOrEqual(MIN_READ_NAMES);
    expect(set.size).toBeGreaterThanOrEqual(MIN_SET_NAMES);
  });

  it('reads no reply header the backend does not set, beyond the framework list and the listed gaps', () => {
    const unlisted: string[] = [];
    for (const [key, hits] of read) {
      if (set.has(key) || framework.has(key)) continue;
      const files = hits
        .filter((h) => !KNOWN_GAPS.some((g) => g.header.toLowerCase() === key && g.file === h.file))
        .map((h) => `${h.file}:${h.line}`);
      if (files.length > 0) unlisted.push(`${hits[0].name} (${files.join(', ')})`);
    }
    expect(unlisted).toEqual([]);
  });

  it('lists only gaps that are still gaps', () => {
    const stale: string[] = [];
    for (const g of KNOWN_GAPS) {
      const key = g.header.toLowerCase();
      const hit = (read.get(key) ?? []).find((h) => h.file === g.file && h.line === g.line);
      if (!hit) stale.push(`${g.header}: ${g.file}:${g.line} does not read it`);
      if (set.has(key)) stale.push(`${g.header}: the backend now sets it`);
      if (framework.has(key)) stale.push(`${g.header}: also on the framework list`);
      if (!g.reason.trim()) stale.push(`${g.header}: no reason`);
    }
    expect(stale).toEqual([]);
  });

  it('lists only framework headers that a client still reads and the backend does not set itself', () => {
    const stale: string[] = [];
    for (const f of FRAMEWORK) {
      const key = f.header.toLowerCase();
      if (!read.has(key)) stale.push(`${f.header}: no client reads it any more`);
      if (!f.reason.trim()) stale.push(`${f.header}: no reason`);
    }
    expect(stale).toEqual([]);
  });
});
