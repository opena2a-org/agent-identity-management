import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative } from 'path';

/**
 * The methods and headers the web app's requests use are ones the backend's CORS
 * configuration allows and exposes.
 *
 * The dashboard calls the API from its own origin, so the browser checks every
 * non-simple call against the backend's CORS answer: the method must be allowed,
 * each request header must be allowed, and a response header the page reads must
 * be exposed (else the page is handed nothing). A miss shows as a dashboard that
 * fails with no server error. The test reads files only: no server, no network.
 *
 * WHERE THE BACKEND SETS IT: the non-test Go file under apps/backend that builds a
 * `cors.Config{...}`; AllowMethods, AllowHeaders, ExposeHeaders and AllowCredentials
 * are read from it (a named []string variable of the same file is followed). When
 * no such file is found the test fails; it never compares nothing.
 *
 * WHAT THE WEB APP USES, from its non-test code under apps/web:
 *  - methods: every `method: "X"` literal (the API client, and the endpoint table
 *    the developer console sends from);
 *  - request headers: the keys of `headers` objects, `headers["X"] =` and
 *    `headers.set("X")`, in files that call fetch;
 *  - response headers: `response.headers.get("X")` in files that call fetch;
 *  - credentials: `credentials: "include"` or `withCredentials: true`.
 * Headers a browser always permits (Accept, Accept-Language, Content-Language) need
 * not be allowed; Content-Type needs to be. Response headers a browser always
 * exposes need not be exposed. A "*" satisfies a comparison only when no request is
 * sent with credentials. If any is, the configuration must allow credentials.
 *
 * KNOWN_GAPS lists each disagreement with its file and line. The test fails on an
 * unlisted disagreement and on a listed one that no longer disagrees.
 */

const ROOT = join(__dirname, '..', '..', '..');
const SKIP = new Set(['node_modules', '.git', '.next', 'dist', 'build', '.venv', 'tests', 'e2e', 'coverage']);

interface Gap { file: string; line: number; kind: Finding['kind']; name: string; why: string }
/** Real disagreements today. None: the web app uses only what the backend allows. */
const KNOWN_GAPS: Gap[] = [];

interface Config { methods: string[]; headers: string[]; expose: string[]; credentials: boolean }
interface Use { file: string; line: number; name: string }
interface Usage { methods: Use[]; headers: Use[]; responseHeaders: Use[]; credentials: Use[] }
interface Finding { kind: 'method' | 'request-header' | 'response-header' | 'credentials'; file: string; line: number; name: string; why: string }

const ALWAYS_REQUEST = ['accept', 'accept-language', 'content-language'];
const ALWAYS_EXPOSED = ['cache-control', 'content-language', 'content-length', 'content-type', 'expires', 'last-modified', 'pragma'];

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

/** The strings of the `[]string{...}` a Go field is set to, following a named variable. */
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

function parseGoCors(src: string): Config | undefined {
  if (!/cors\.Config\s*\{/.test(src)) return undefined;
  const methods = goStrings(src, 'AllowMethods');
  const headers = goStrings(src, 'AllowHeaders');
  const expose = goStrings(src, 'ExposeHeaders');
  const cred = /\bAllowCredentials\s*:\s*(true|false)/.exec(src);
  if (!methods || !headers || !expose || !cred) return undefined;
  return { methods, headers, expose, credentials: cred[1] === 'true' };
}

function findBackendCors(): { file: string; config: Config } | undefined {
  const files = walk(join(ROOT, 'apps', 'backend'), (p) => p.endsWith('.go') && !p.endsWith('_test.go'));
  for (const f of files) {
    const config = parseGoCors(readFileSync(f, 'utf8'));
    if (config) return { file: relative(ROOT, f), config };
  }
  return undefined;
}

/** The text between the brace opening at `open` and its match (exclusive), with its offset. */
function block(text: string, open: number): { body: string; start: number } {
  let depth = 0;
  for (let i = open; i < text.length; i++) {
    if (text[i] === '{') depth++;
    else if (text[i] === '}' && --depth === 0) return { body: text.slice(open + 1, i), start: open + 1 };
  }
  return { body: text.slice(open + 1), start: open + 1 };
}

function scan(file: string, text: string, usage: Usage) {
  const callsFetch = /\bfetch\s*\(/.test(text);
  for (const m of text.matchAll(/\bmethod\s*:\s*["']([A-Za-z]+)["']/g)) {
    usage.methods.push({ file, line: lineOf(text, m.index!), name: m[1].toUpperCase() });
  }
  for (const m of text.matchAll(/\bcredentials\s*:\s*["']include["']|\bwithCredentials\s*:\s*true/g)) {
    usage.credentials.push({ file, line: lineOf(text, m.index!), name: 'credentials' });
  }
  if (!callsFetch) return;
  for (const m of text.matchAll(/\bheaders(?:\s*:\s*Record<[^>]*>)?\s*[:=]\s*\{/g)) {
    const open = m.index! + m[0].length - 1;
    const { body, start } = block(text, open);
    let depth = 0;
    let pos = 0;
    for (const raw of body.split('\n')) {
      const key = depth === 0 ? /^\s*["']?([A-Za-z][\w-]*)["']?\s*:/.exec(raw) : null;
      if (key) usage.headers.push({ file, line: lineOf(text, start + pos), name: key[1] });
      for (const c of raw) depth += c === '{' ? 1 : c === '}' ? -1 : 0;
      pos += raw.length + 1;
    }
  }
  for (const m of text.matchAll(/\bheaders\[\s*["']([^"']+)["']\s*\]\s*=|\bheaders\.(?:set|append)\(\s*["']([^"']+)["']/g)) {
    usage.headers.push({ file, line: lineOf(text, m.index!), name: m[1] ?? m[2] });
  }
  for (const m of text.matchAll(/\b(?:response|res)\.headers\.get\(\s*["']([^"']+)["']/g)) {
    usage.responseHeaders.push({ file, line: lineOf(text, m.index!), name: m[1] });
  }
}

function collectWebUsage(): Usage {
  const usage: Usage = { methods: [], headers: [], responseHeaders: [], credentials: [] };
  const files = walk(
    join(ROOT, 'apps', 'web'),
    (p) => /\.(ts|tsx)$/.test(p) && !/\.(test|spec)\.[jt]sx?$/.test(p) && !p.endsWith('.d.ts'),
  );
  for (const f of files) scan(relative(ROOT, f), readFileSync(f, 'utf8'), usage);
  return usage;
}

/** Every disagreement between what the configuration allows and what the requests use. */
function compare(config: Config, usage: Usage): Finding[] {
  const out: Finding[] = [];
  const credentialsInUse = usage.credentials.length > 0;
  const lc = (xs: string[]) => xs.map((x) => x.trim().toLowerCase());
  const satisfies = (list: string[], name: string) =>
    lc(list).includes(name.toLowerCase()) || (!credentialsInUse && lc(list).includes('*'));
  const seen = new Set<string>();
  const once = (f: Finding) => {
    const k = `${f.kind}|${f.file}|${f.name.toLowerCase()}`;
    if (!seen.has(k)) { seen.add(k); out.push(f); }
  };
  for (const u of usage.methods) {
    if (!satisfies(config.methods, u.name)) {
      once({ kind: 'method', ...u, why: `The web app sends ${u.name}, which the backend's allowed methods lack.` });
    }
  }
  for (const u of usage.headers) {
    if (ALWAYS_REQUEST.includes(u.name.toLowerCase())) continue;
    if (!satisfies(config.headers, u.name)) {
      once({ kind: 'request-header', ...u, why: `The web app sets the request header ${u.name}, which the backend's allowed headers lack.` });
    }
  }
  for (const u of usage.responseHeaders) {
    if (ALWAYS_EXPOSED.includes(u.name.toLowerCase())) continue;
    if (!satisfies(config.expose, u.name)) {
      once({ kind: 'response-header', ...u, why: `The web app reads the response header ${u.name}, which the backend does not expose.` });
    }
  }
  if (credentialsInUse && !config.credentials) {
    const u = usage.credentials[0];
    once({ kind: 'credentials', ...u, why: 'The web app sends credentials, which the backend does not allow.' });
  }
  return out;
}

const key = (f: { kind: string; file: string; name: string }) => `${f.kind}|${f.file}|${f.name.toLowerCase()}`;

describe('CORS methods and headers the web app uses are allowed by the backend', () => {
  const found = findBackendCors();

  it('finds the backend CORS configuration and reads all four settings', () => {
    expect(found, 'no cors.Config with AllowMethods, AllowHeaders, ExposeHeaders and AllowCredentials found in the Go source under apps/backend').toBeDefined();
    expect(found!.config.methods.length).toBeGreaterThan(0);
    expect(found!.config.headers.length).toBeGreaterThan(0);
  });

  it('finds requests in the web app', () => {
    const usage = collectWebUsage();
    expect(usage.methods.length).toBeGreaterThan(0);
    expect(usage.headers.map((h) => h.name.toLowerCase())).toContain('authorization');
    expect(usage.responseHeaders.length).toBeGreaterThan(0);
  });

  it('every disagreement is listed, and every listed gap still disagrees', () => {
    expect(found, 'backend CORS configuration not found').toBeDefined();
    const findings = compare(found!.config, collectWebUsage());
    const listed = new Set(KNOWN_GAPS.map(key));
    const actual = new Set(findings.map(key));
    const unlisted = findings.filter((f) => !listed.has(key(f))).map((f) => `${f.file}:${f.line}: ${f.why}`);
    const stale = KNOWN_GAPS.filter((g) => !actual.has(key(g))).map((g) => `${g.file}:${g.line}: ${g.name} no longer disagrees`);
    expect(unlisted, 'disagreements not in KNOWN_GAPS').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that no longer disagree').toEqual([]);
  });

  it('each gap entry says what disagrees', () => {
    for (const g of KNOWN_GAPS) {
      expect(g.file).toBeTruthy();
      expect(g.line).toBeGreaterThan(0);
      expect(g.why).toMatch(/\.$/);
    }
  });
});

describe('the comparison bites on a made-up configuration', () => {
  const config: Config = { methods: ['GET', 'POST'], headers: ['content-type', 'Authorization'], expose: ['Retry-After'], credentials: false };
  const at = (name: string): Use => ({ file: 'x.ts', line: 1, name });
  const empty: Usage = { methods: [], headers: [], responseHeaders: [], credentials: [] };

  it('accepts a request set the configuration covers, ignoring case and browser-always names', () => {
    const usage: Usage = {
      methods: [at('GET'), at('POST')],
      headers: [at('Content-Type'), at('authorization'), at('Accept')],
      responseHeaders: [at('retry-after'), at('Content-Type')],
      credentials: [],
    };
    expect(compare(config, usage)).toEqual([]);
  });

  it('reports a missing method, a missing request header and an unexposed response header', () => {
    const usage: Usage = {
      methods: [at('GET'), at('PATCH')],
      headers: [at('Authorization'), at('X-Agent-ID')],
      responseHeaders: [at('Content-Disposition')],
      credentials: [],
    };
    const kinds = compare(config, usage).map((f) => `${f.kind}:${f.name}`).sort();
    expect(kinds).toEqual(['method:PATCH', 'request-header:X-Agent-ID', 'response-header:Content-Disposition']);
  });

  it('reads "*" literally when credentials are in use, and as everything otherwise', () => {
    const star: Config = { methods: ['*'], headers: ['*'], expose: ['*'], credentials: true };
    const usage: Usage = { ...empty, methods: [at('DELETE')], headers: [at('X-A')], responseHeaders: [at('X-B')] };
    expect(compare(star, usage)).toEqual([]);
    const withCreds = compare(star, { ...usage, credentials: [at('credentials')] });
    expect(withCreds.map((f) => f.kind).sort()).toEqual(['method', 'request-header', 'response-header']);
  });

  it('reports credentials the configuration does not allow', () => {
    const out = compare(config, { ...empty, credentials: [at('credentials')] });
    expect(out.map((f) => f.kind)).toEqual(['credentials']);
  });

  it('reads the settings out of Go source, following a named variable', () => {
    const go = `var m = []string{"GET", "PUT"}
func f() { cfg := cors.Config{ AllowMethods: m, AllowHeaders: []string{"A", "B"}, ExposeHeaders: []string{"C"}, AllowCredentials: true } }`;
    expect(parseGoCors(go)).toEqual({ methods: ['GET', 'PUT'], headers: ['A', 'B'], expose: ['C'], credentials: true });
    expect(parseGoCors('package x')).toBeUndefined();
  });

  it('finds header keys, response headers and methods in web source', () => {
    const usage: Usage = { methods: [], headers: [], responseHeaders: [], credentials: [] };
    scan('w.ts', `fetch(u, {\n method: "PUT",\n headers: {\n  "X-One": "1",\n  Two: nested({ Inner: 1 }),\n },\n credentials: "include" });\nconst r = response.headers.get("X-Three");\nheaders["X-Four"] = 1;`, usage);
    expect(usage.methods.map((u) => u.name)).toEqual(['PUT']);
    expect(usage.headers.map((u) => u.name).sort()).toEqual(['Two', 'X-Four', 'X-One']);
    expect(usage.responseHeaders.map((u) => u.name)).toEqual(['X-Three']);
    expect(usage.credentials).toHaveLength(1);
  });
});
