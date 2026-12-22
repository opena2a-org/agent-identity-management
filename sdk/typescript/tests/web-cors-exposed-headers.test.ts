import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative } from 'path';

/**
 * Response headers the web app reads are ones the backend's CORS configuration
 * exposes, and credentialed requests are ones the configuration allows.
 *
 * A page on one origin calling the API on another can read only the CORS-safelisted
 * response headers unless the server exposes more, and can read the reply to a
 * credentialed request only when the server allows credentials and names a concrete
 * origin. A mismatch throws nothing: the header reads as null or the reply is dropped.
 * The test reads files only; it starts no server.
 *
 * The CORS configuration is read from the non-test Go file under apps/backend that
 * builds a `cors.Config{...}` (ExposeHeaders, AllowCredentials, AllowOrigins; a named
 * []string variable of the same file is followed). Literal or default origins are
 * also read from `defaultAllowedOrigin` and `AllowOrigins: []string{...}` in Go source.
 *
 * From the web app's non-test code under apps/web it collects `headers.get("X")` reads
 * and requests sent with `credentials: "include"` or `withCredentials: true`.
 *
 * KNOWN_GAPS lists mismatches that exist today. The test fails on an unlisted
 * mismatch and on a listed one that is no longer a mismatch.
 */

const ROOT = join(__dirname, '..', '..', '..');
const SKIP = new Set(['node_modules', '.git', '.next', 'dist', 'build', '.venv', 'tests', 'e2e', 'coverage']);
const SAFELISTED = ['cache-control', 'content-language', 'content-length', 'content-type', 'expires', 'last-modified', 'pragma'];

interface Gap { kind: Finding['kind']; file: string; name: string; why: string }
/**
 * Mismatches today. None: Retry-After and Content-Disposition, the two non-safelisted
 * headers the dashboard reads, are exposed, and every request is sent with
 * credentials "omit" (the session travels in the Authorization header).
 */
const KNOWN_GAPS: Gap[] = [];

interface Config { expose: string[]; credentials: boolean; origins: string[] }
interface Use { file: string; line: number; name: string }
interface Usage { responseHeaders: Use[]; credentials: Use[] }
interface Finding { kind: 'response-header' | 'credentials' | 'wildcard-origin'; file: string; line: number; name: string; why: string }

function walk(dir: string, accept: (p: string) => boolean, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    if (SKIP.has(name)) continue;
    const p = join(dir, name);
    if (statSync(p).isDirectory()) walk(p, accept, out);
    else if (accept(p)) out.push(p);
  }
  return out;
}

const lineOf = (text: string, index: number) => text.slice(0, index).split('\n').length;

function goStrings(src: string, field: string): string[] | undefined {
  const m = new RegExp(`\\b${field}\\s*:\\s*([A-Za-z_]\\w*|\\[\\]string\\{[^}]*\\})`).exec(src);
  if (!m) return undefined;
  let lit = m[1];
  if (!lit.startsWith('[]')) {
    const v = new RegExp(`\\b${lit}\\s*(?::=|=)\\s*(\\[\\]string\\{[^}]*\\})`).exec(src);
    if (!v) return undefined;
    lit = v[1];
  }
  return [...lit.matchAll(/"([^"]*)"/g)].map((x) => x[1]);
}

function parseGoCors(src: string): Omit<Config, 'origins'> | undefined {
  if (!/cors\.Config\s*\{/.test(src)) return undefined;
  const expose = goStrings(src, 'ExposeHeaders');
  const cred = /\bAllowCredentials\s*:\s*(true|false)/.exec(src);
  if (!expose || !cred) return undefined;
  return { expose, credentials: cred[1] === 'true' };
}

/** Origins held as a literal or a default in the backend's Go source. */
function goOrigins(src: string): string[] {
  const out: string[] = [];
  for (const m of src.matchAll(/\bdefaultAllowedOrigin\s*=\s*"([^"]*)"/g)) out.push(m[1]);
  for (const m of src.matchAll(/\bAllowOrigins\s*:\s*\[\]string\{([^}]*)\}/g)) {
    for (const s of m[1].matchAll(/"([^"]*)"/g)) out.push(s[1]);
  }
  return out;
}

function findBackendCors(): { file: string; config: Config } | undefined {
  const files = walk(join(ROOT, 'apps', 'backend'), (p) => p.endsWith('.go') && !p.endsWith('_test.go'));
  let found: { file: string; config: Omit<Config, 'origins'> } | undefined;
  const origins: string[] = [];
  for (const f of files) {
    const src = readFileSync(f, 'utf8');
    origins.push(...goOrigins(src));
    const config = found ? undefined : parseGoCors(src);
    if (config) found = { file: relative(ROOT, f), config };
  }
  return found ? { file: found.file, config: { ...found.config, origins } } : undefined;
}

function scan(file: string, text: string, usage: Usage) {
  for (const m of text.matchAll(/\bheaders\.get\(\s*["']([^"']+)["']/g)) {
    usage.responseHeaders.push({ file, line: lineOf(text, m.index!), name: m[1] });
  }
  for (const m of text.matchAll(/\bcredentials\s*:\s*["']include["']|\bwithCredentials\s*:\s*true/g)) {
    usage.credentials.push({ file, line: lineOf(text, m.index!), name: 'credentials' });
  }
}

function collectWebUsage(): Usage {
  const usage: Usage = { responseHeaders: [], credentials: [] };
  const files = walk(
    join(ROOT, 'apps', 'web'),
    (p) => /\.(ts|tsx)$/.test(p) && !/\.(test|spec)\.[jt]sx?$/.test(p) && !p.endsWith('.d.ts'),
  );
  for (const f of files) scan(relative(ROOT, f), readFileSync(f, 'utf8'), usage);
  return usage;
}

function compare(config: Config, usage: Usage, cfgFile = 'backend'): Finding[] {
  const out: Finding[] = [];
  const exposed = config.expose.map((x) => x.trim().toLowerCase());
  const seen = new Set<string>();
  for (const u of usage.responseHeaders) {
    const n = u.name.toLowerCase();
    if (SAFELISTED.includes(n) || seen.has(n)) continue;
    // "*" exposes nothing on a credentialed request, so it counts only when none is sent.
    if (exposed.includes(n) || (usage.credentials.length === 0 && exposed.includes('*'))) continue;
    seen.add(n);
    out.push({ kind: 'response-header', ...u, why: `The dashboard reads the response header ${u.name}, which the backend does not expose, so it gets null.` });
  }
  if (usage.credentials.length > 0) {
    const u = usage.credentials[0];
    if (!config.credentials) {
      out.push({ kind: 'credentials', ...u, why: 'The dashboard sends credentials, which the backend does not allow, so replies are dropped.' });
    }
    if (config.origins.some((o) => o.trim() === '*')) {
      out.push({ kind: 'wildcard-origin', file: cfgFile, line: 0, name: '*', why: 'The backend holds "*" as an allowed origin, so credentialed replies are dropped.' });
    }
  }
  return out;
}

const key = (f: { kind: string; file: string; name: string }) => `${f.kind}|${f.file}|${f.name.toLowerCase()}`;

describe('response headers and credentials the web app relies on are permitted by the backend CORS configuration', () => {
  const found = findBackendCors();

  it('finds the backend CORS configuration', () => {
    expect(found, 'no cors.Config with ExposeHeaders and AllowCredentials found under apps/backend').toBeDefined();
    expect(found!.config.expose.length).toBeGreaterThan(0);
  });

  it('finds a response-header read or a credentialed request in the web app', () => {
    const usage = collectWebUsage();
    expect(usage.responseHeaders.length + usage.credentials.length).toBeGreaterThan(0);
  });

  it('every mismatch is listed, and every listed gap is still a mismatch', () => {
    expect(found, 'backend CORS configuration not found').toBeDefined();
    const findings = compare(found!.config, collectWebUsage(), found!.file);
    const listed = new Set(KNOWN_GAPS.map(key));
    const actual = new Set(findings.map(key));
    const unlisted = findings.filter((f) => !listed.has(key(f))).map((f) => `${f.file}:${f.line}: ${f.why}`);
    const stale = KNOWN_GAPS.filter((g) => !actual.has(key(g))).map((g) => `${g.file}: ${g.name} is no longer a mismatch`);
    expect(unlisted, 'mismatches not in KNOWN_GAPS').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that are no longer mismatches').toEqual([]);
  });

  it('each gap entry says what a user would meet', () => {
    for (const g of KNOWN_GAPS) {
      expect(g.file).toBeTruthy();
      expect(g.why).toMatch(/\.$/);
    }
  });
});

describe('the comparison bites on a made-up configuration', () => {
  const at = (name: string): Use => ({ file: 'x.ts', line: 1, name });
  const config: Config = { expose: ['Retry-After'], credentials: true, origins: ['http://a.test'] };

  it('accepts exposed and safelisted headers, ignoring case', () => {
    expect(compare(config, { responseHeaders: [at('retry-after'), at('Content-Type')], credentials: [] })).toEqual([]);
  });

  it('reports an unexposed header', () => {
    const out = compare(config, { responseHeaders: [at('Content-Disposition')], credentials: [] });
    expect(out.map((f) => f.name)).toEqual(['Content-Disposition']);
  });

  it('reports disallowed credentials and a wildcard origin', () => {
    const bad: Config = { expose: [], credentials: false, origins: ['*'] };
    const out = compare(bad, { responseHeaders: [], credentials: [at('credentials')] });
    expect(out.map((f) => f.kind).sort()).toEqual(['credentials', 'wildcard-origin']);
    expect(compare(bad, { responseHeaders: [], credentials: [] })).toEqual([]);
  });

  it('reads the settings and origins out of Go source', () => {
    const go = `const defaultAllowedOrigin = "*"\nvar e = []string{"C"}\nfunc f() { cors.Config{ AllowOrigins: []string{"http://x"}, ExposeHeaders: e, AllowCredentials: true } }`;
    expect(parseGoCors(go)).toEqual({ expose: ['C'], credentials: true });
    expect(goOrigins(go)).toEqual(['*', 'http://x']);
  });

  it('finds header reads and credentialed requests in web source', () => {
    const usage: Usage = { responseHeaders: [], credentials: [] };
    scan('w.ts', `fetch(u, { credentials: "include" });\nr.headers.get("X-Three");\nfetch(u, { credentials: "omit" });`, usage);
    expect(usage.responseHeaders.map((u) => u.name)).toEqual(['X-Three']);
    expect(usage.credentials).toHaveLength(1);
  });
});
