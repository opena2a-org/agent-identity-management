import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every custom header the repository's own client code sends to AIM is a
 * header the backend's Go code reads. A header sent under a name the server
 * never reads fails silently, in sign-in or in a signed call.
 *
 * Sent side: the non-test source of the Python SDK package (sdk/python/aim_sdk),
 * sdk/typescript/src, sdk/java/src/main, apps/web, examples/ and scripts/.
 * A name counts as sent when it is a quoted string that begins with X- (any
 * case), or a non-X name a client assigns as a header (headers[...] = ...,
 * .header( / .addHeader( / .setHeader( calls). Lines that are comments are
 * skipped. The standard headers in STANDARD are left out.
 *
 * Read side: the non-test Go files under apps/backend. A name is read when it
 * is a string literal argument of .Get( / .GetHeader( / .Peek( /
 * .Header.Values( / Header[ / headerValues(..., or the value of a constant
 * whose name the code uses elsewhere in a Go file.
 *
 * Names are compared without regard to case. The test only reads files.
 *
 * KNOWN_GAPS lists custom headers sent to AIM that no backend code reads.
 * A new gap fails the test, and so does an entry that is no longer a gap.
 */

interface Gap {
  header: string;
  /** Path relative to the repository root of a file that sends it. */
  file: string;
  reason: string;
}

interface Exclusion {
  header: string;
  file: string;
  reason: string;
}

const KNOWN_GAPS: Gap[] = [
  {
    header: 'X-SDK-Version',
    file: 'sdk/python/aim_sdk/client.py',
    reason: 'sent on the agent lookup; no handler or middleware reads an SDK version header',
  },
  {
    header: 'X-Retry-Auth',
    file: 'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java',
    reason: 'a retry marker the Java client reads back from its own request; the server never reads it',
  },
  {
    header: 'X-A2A-Signature',
    file: 'sdk/python/aim_sdk/a2a.py',
    reason: 'A2A request signature headers; the backend verifies A2A calls by other means and reads no X-A2A-* header',
  },
  {
    header: 'X-A2A-Timestamp',
    file: 'sdk/python/aim_sdk/a2a.py',
    reason: 'part of the A2A signature set; no backend code reads it',
  },
  {
    header: 'X-A2A-Nonce',
    file: 'sdk/python/aim_sdk/a2a.py',
    reason: 'part of the A2A signature set; no backend code reads it',
  },
  {
    header: 'X-A2A-Algorithm',
    file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java',
    reason: 'part of the A2A signature set; no backend code reads it',
  },
  {
    header: 'X-A2A-Agent-ID',
    file: 'sdk/python/aim_sdk/a2a.py',
    reason: 'part of the A2A signature set; no backend code reads it',
  },
  {
    header: 'X-A2A-Public-Key',
    file: 'sdk/python/aim_sdk/a2a.py',
    reason: 'part of the A2A signature set; no backend code reads it',
  },
];

// Headers a file sends to a service other than AIM, or only passes on.
// An exclusion covers the header in that file only. Each file must still contain the header's text, so the list stays true.
const EXCLUSIONS: Exclusion[] = [
  {
    header: 'x-api-key',
    file: 'sdk/typescript/src/arp/intelligence/adapters.ts',
    reason: 'the Anthropic API key header, sent to the model provider (AIM reads X-API-Key from its own clients)',
  },
  {
    header: 'anthropic-version',
    file: 'sdk/typescript/src/arp/intelligence/adapters.ts',
    reason: 'the Anthropic API version header, sent to the model provider',
  },
  {
    header: 'x-opena2a-correlation-id',
    file: 'sdk/typescript/src/telemetry/correlation.ts',
    reason: 'a correlation id the caller attaches to its own downstream calls; not a request to AIM',
  },
  {
    header: 'x-opena2a-correlation-id',
    file: 'sdk/python/aim_sdk/telemetry/correlation.py',
    reason: 'a correlation id the caller attaches to its own downstream calls; not a request to AIM',
  },
];

// Names that are standard HTTP headers (lower case).
const STANDARD = new Set(
  [
    'Authorization', 'Content-Type', 'Accept', 'Accept-Encoding', 'Accept-Language', 'User-Agent',
    'Content-Length', 'Content-Encoding', 'Content-Disposition', 'Cookie', 'Set-Cookie', 'Host',
    'Origin', 'Referer', 'Connection', 'Cache-Control', 'Pragma', 'Location', 'ETag',
    'If-None-Match', 'If-Match', 'If-Modified-Since', 'Range', 'Transfer-Encoding', 'Upgrade',
    'Expect', 'Vary', 'Date', 'Allow', 'Retry-After', 'Content-Security-Policy',
    'Proxy-Authorization', 'WWW-Authenticate', 'Access-Control-Request-Method',
    'Access-Control-Request-Headers',
  ].map((s) => s.toLowerCase()),
);

// Floors set just under the counts found today.
const MIN_SENT_NAMES = 22;
const MIN_READ_NAMES = 36;

const ROOT = resolve(__dirname, '..', '..', '..');

const SKIP_DIRS = new Set([
  'node_modules', '.venv', 'venv', 'dist', 'build', 'target', '.next', '.git', '__pycache__',
  '.pytest_cache', '.mypy_cache', 'coverage', 'out', '.gradle', 'vendor', '.turbo', '.cache',
  'aim_sdk.egg-info', 'tests', 'test', '__tests__', 'e2e', '__mocks__', 'testdata',
]);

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

function isTestFile(name: string): boolean {
  return (
    /\.(test|spec)\.[a-z]+$/.test(name) ||
    /_test\.go$/.test(name) ||
    /^test_.*\.py$/.test(name) ||
    /_test\.py$/.test(name) ||
    name === 'conftest.py' ||
    /^test[-_].*\.(sh|mjs)$/.test(name) ||
    /Tests?\.java$/.test(name)
  );
}

function rel(p: string): string {
  return relative(ROOT, p).split(sep).join('/');
}

function isCommentLine(line: string): boolean {
  return /^\s*(#|\/\/|\*|\/\*)/.test(line);
}

// ---------------------------------------------------------------------------
// Sent side
// ---------------------------------------------------------------------------

const SENT_ROOTS: Array<{ dir: string; exts: string[] }> = [
  { dir: 'sdk/python/aim_sdk', exts: ['.py'] },
  { dir: 'sdk/typescript/src', exts: ['.ts'] },
  { dir: 'sdk/java/src/main', exts: ['.java'] },
  { dir: 'apps/web', exts: ['.ts', '.tsx', '.js', '.mjs'] },
  { dir: 'examples', exts: ['.py', '.ts', '.js', '.mjs', '.sh', '.java', '.go'] },
  { dir: 'scripts', exts: ['.py', '.sh', '.mjs'] },
];

const SENT_PATTERNS: RegExp[] = [
  /["'](X-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)["']/gi,
  /\bheaders?(?:_[a-z]+)?\s*\[\s*f?["']([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)["']\s*\]\s*=[^=]/gi,
  /\.(?:header|addHeader|setHeader)\(\s*"([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)"/g,
  /\bheaders\.put\(\s*"([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)"/g,
];

/** Map lower-case header name -> { name as written, sorted files }. */
function collectSent(): Map<string, { name: string; files: Set<string> }> {
  const found = new Map<string, { name: string; files: Set<string> }>();
  for (const r of SENT_ROOTS) {
    for (const file of walk(join(ROOT, r.dir), r.exts)) {
      const lines = readFileSync(file, 'utf8').split('\n');
      for (const line of lines) {
        if (isCommentLine(line)) continue;
        for (const re of SENT_PATTERNS) {
          re.lastIndex = 0;
          let m: RegExpExecArray | null;
          while ((m = re.exec(line)) !== null) {
            const name = m[1];
            const key = name.toLowerCase();
            if (STANDARD.has(key)) continue;
            const entry = found.get(key) ?? { name, files: new Set<string>() };
            entry.files.add(rel(file));
            found.set(key, entry);
          }
        }
      }
    }
  }
  return found;
}

// ---------------------------------------------------------------------------
// Read side
// ---------------------------------------------------------------------------

function collectRead(): Set<string> {
  const read = new Set<string>();
  const files = walk(join(ROOT, 'apps', 'backend'), ['.go']);
  const sources = files.map((f) => readFileSync(f, 'utf8'));
  const callPatterns: RegExp[] = [
    /\.(?:Get|GetHeader|Peek|Values|Del)\(\s*"([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)"/g,
    /\bHeader\[\s*"([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)"\s*\]/g,
    /\bheaderValues\(\s*[A-Za-z0-9_.]+\s*,\s*"([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)"/g,
  ];
  for (const src of sources) {
    for (const re of callPatterns) {
      re.lastIndex = 0;
      let m: RegExpExecArray | null;
      while ((m = re.exec(src)) !== null) read.add(m[1].toLowerCase());
    }
  }
  // Constants: Name = "X-..." whose Name is used in another place.
  const constRe = /^\s*(?:const\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*"(X-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)"\s*$/gm;
  for (const src of sources) {
    constRe.lastIndex = 0;
    let m: RegExpExecArray | null;
    while ((m = constRe.exec(src)) !== null) {
      const [decl, id, value] = m;
      const word = new RegExp(`\\b${id}\\b`, 'g');
      let uses = 0;
      for (const other of sources) uses += (other.match(word) ?? []).length;
      // the declaration itself counts once
      void decl;
      if (uses > 1) read.add(value.toLowerCase());
    }
  }
  return read;
}

// ---------------------------------------------------------------------------

describe('request headers the clients send are headers the backend reads', () => {
  const sent = collectSent();
  const read = collectRead();
  const excludedPairs = new Set(EXCLUSIONS.map((e) => `${e.header.toLowerCase()}|${e.file}`));
  const gapped = new Set(KNOWN_GAPS.map((g) => g.header.toLowerCase()));

  it('finds header names on both sides', () => {
    expect(sent.size).toBeGreaterThanOrEqual(MIN_SENT_NAMES);
    expect(read.size).toBeGreaterThanOrEqual(MIN_READ_NAMES);
  });

  it('sends no custom header the backend does not read, beyond the listed gaps and exclusions', () => {
    const unlisted: string[] = [];
    for (const [key, v] of sent) {
      if (read.has(key) || gapped.has(key)) continue;
      const files = [...v.files].filter((f) => !excludedPairs.has(`${key}|${f}`)).sort();
      if (files.length > 0) unlisted.push(`${v.name} (${files.join(', ')})`);
    }
    expect(unlisted).toEqual([]);
  });

  it('lists only gaps that are still gaps', () => {
    const stale: string[] = [];
    for (const g of KNOWN_GAPS) {
      const key = g.header.toLowerCase();
      const s = sent.get(key);
      if (!s) stale.push(`${g.header}: no client sends it any more`);
      else if (!s.files.has(g.file)) stale.push(`${g.header}: ${g.file} does not send it`);
      else if (read.has(key)) stale.push(`${g.header}: the backend now reads it`);
      if (!g.reason.trim()) stale.push(`${g.header}: no reason`);
    }
    expect(stale).toEqual([]);
  });

  it('lists only exclusions whose file still names the header', () => {
    const stale: string[] = [];
    for (const e of EXCLUSIONS) {
      const text = readFileSync(join(ROOT, e.file), 'utf8').toLowerCase();
      if (!text.includes(e.header.toLowerCase())) stale.push(`${e.header}: ${e.file} no longer names it`);
      if (!e.reason.trim()) stale.push(`${e.header}: no reason`);
    }
    expect(stale).toEqual([]);
  });
});
