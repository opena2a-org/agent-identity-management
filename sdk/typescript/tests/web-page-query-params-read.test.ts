import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, relative, resolve } from 'path';

/**
 * Every query parameter a link or redirect puts on one of the web app's own
 * pages is a parameter that page reads.
 *
 * tests/query-params-sdks-examples.test.ts holds the parameters sent to the
 * backend; tests/web-app-internal-links.test.ts holds that the pages linked
 * to exist. Nothing held whether the page uses what the link carries. A
 * parameter the page drops is silent: the person lands on a page that does not
 * show what the link promised. This test reads files as text only.
 *
 * SENDERS (an address "/path?name=..." whose path is a page of the app):
 *   (a) non-test source under apps/web (href, Link, router.push/replace,
 *       redirect, navigation tables, constants: any string literal that is an
 *       internal address with a query string);
 *   (b) non-test Go files and e-mail templates under apps/backend, comments
 *       left out, plus the device grant's "<verification uri>?user_code=";
 *   (c) sdk/python, sdk/typescript/src and sdk/java/src/main.
 * A query that starts with "${...}" is resolved from the .set()/.append()
 * calls of the URLSearchParams builder in the same file; a name that is a
 * "${...}" itself cannot be resolved and is counted and reported.
 *
 * READERS: the page under apps/web/app the path resolves to, together with
 * every local module it imports (transitively, "@/" and relative), reading
 * through searchParams.get/getAll/has("name"), searchParams.name or
 * searchParams["name"].
 *
 * KNOWN_GAPS lists the parameters sent that the page does not read. The test
 * fails when a new gap appears and when a listed one is stale.
 */

const repoRoot = resolve(__dirname, '..', '..', '..');
const webRoot = join(repoRoot, 'apps', 'web');
const appRoot = join(webRoot, 'app');

const SKIP_DIRS = new Set(['node_modules', '.next', 'public', 'tests', 'e2e', 'coverage', '__tests__', 'target', 'build', 'dist', '.venv', '__pycache__']);

function walk(dir: string, keep: (name: string) => boolean): string[] {
  const out: string[] = [];
  if (!existsSync(dir)) return out;
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) {
      if (!SKIP_DIRS.has(name)) out.push(...walk(full, keep));
    } else if (keep(name)) {
      out.push(full);
    }
  }
  return out;
}

const rel = (f: string) => relative(repoRoot, f).split('\\').join('/');
const TEST_FILE = /(\.(test|spec)\.[a-z]+$)|(_test\.go$)|(^test_.*\.py$)|(Test\.java$)/;

// ---- pages ----
interface Page {
  segments: (string | null)[];
  file: string;
  route: string;
}
const pages: Page[] = walk(appRoot, (n) => /^page\.(tsx|ts|jsx|js)$/.test(n)).map((file) => {
  const parts = relative(appRoot, file).split(/[\\/]/).slice(0, -1).filter((s) => !/^\(.*\)$/.test(s));
  return {
    segments: parts.map((s) => (/^\[.*\]$/.test(s) ? null : s)),
    file,
    route: '/' + parts.join('/'),
  };
});

function pageFor(path: string): Page | undefined {
  const segs = path === '/' ? [] : path.replace(/\/+$/, '').slice(1).split('/');
  // a literal segment wins over a dynamic one, as in the router
  const hits = pages.filter(
    (p) =>
      p.segments.length === segs.length &&
      p.segments.every((ps, i) => {
        if (ps === null) return segs[i] !== '';
        if (!segs[i].includes('${')) return segs[i] === ps;
        const re = new RegExp('^' + segs[i].split(/\$\{[^}]*\}/).map((x) => x.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('.*') + '$');
        return re.test(ps);
      }),
  );
  hits.sort((a, b) => a.segments.filter((x) => x === null).length - b.segments.filter((x) => x === null).length);
  return hits[0];
}

// ---- readers ----
const IMPORT = /(?:from\s+|import\s*\(\s*|import\s+)["']([^"']+)["']/g;
function resolveModule(from: string, spec: string): string | null {
  let base: string;
  if (spec.startsWith('@/')) base = join(webRoot, spec.slice(2));
  else if (spec.startsWith('.')) base = resolve(dirname(from), spec);
  else return null;
  for (const c of [base, ...['.ts', '.tsx', '.js', '.jsx'].map((e) => base + e), ...['.ts', '.tsx'].map((e) => join(base, 'index' + e))]) {
    if (existsSync(c) && statSync(c).isFile()) return c;
  }
  return null;
}

const readCache = new Map<string, { names: Set<string>; dynamic: number }>();
function readsOfFile(file: string) {
  let r = readCache.get(file);
  if (r) return r;
  const text = readFileSync(file, 'utf8');
  const names = new Set<string>();
  let dynamic = 0;
  const recv = String.raw`(?:[Ss]earchParams|[Pp]arams|[Qq]uery|useSearchParams\(\))\w*\??`;
  for (const m of text.matchAll(new RegExp(recv + String.raw`\.(?:get|getAll|has)\(\s*(?:["']([\w.-]+)["']|([^)]*))\)`, 'g'))) {
    if (m[1]) names.add(m[1]);
    else dynamic++;
  }
  for (const m of text.matchAll(/\bsearchParams\??\.([A-Za-z_]\w*)\b(?!\()/g)) names.add(m[1]);
  for (const m of text.matchAll(/\bsearchParams\??\[\s*["']([\w.-]+)["']\s*\]/g)) names.add(m[1]);
  r = { names, dynamic };
  readCache.set(file, r);
  return r;
}

function pageReads(page: Page): Set<string> {
  const seen = new Set<string>();
  const names = new Set<string>();
  const todo = [page.file];
  while (todo.length) {
    const f = todo.pop()!;
    if (seen.has(f)) continue;
    seen.add(f);
    for (const n of readsOfFile(f).names) names.add(n);
    const text = readFileSync(f, 'utf8');
    for (const m of text.matchAll(IMPORT)) {
      const next = resolveModule(f, m[1]);
      if (next && !TEST_FILE.test(next)) todo.push(next);
    }
  }
  return names;
}

// ---- senders ----
interface Sender {
  file: string;
  path: string;
  param: string | null; // null: cannot be resolved
  via: string;
}

const ADDRESS = /(\/[A-Za-z0-9_\-${}\[\].][A-Za-z0-9_\-\/${}\[\].]*)\?([^\s"'`\\<>)]*)/g;

function queryNames(file: string, text: string, query: string): (string | null)[] {
  if (query.startsWith('${')) {
    const built = [...text.matchAll(/\b\w+\.(?:set|append)\(\s*["']([\w.-]+)["']/g)].map((m) => m[1]);
    return built.length ? [...new Set(built)] : [null];
  }
  return query.split('&').filter(Boolean).map((kv) => {
    const name = kv.split('=')[0];
    return /^[A-Za-z_][\w.-]*$/.test(name) ? name : null;
  });
}

function scanText(file: string, text: string, out: Sender[], isCode: boolean) {
  const lines = text.split('\n');
  const kept = isCode ? lines.map((l) => (/^\s*(\/\/|\*|\/\*|#)/.test(l) ? '' : l)).join('\n') : text;
  for (const m of kept.matchAll(ADDRESS)) {
    const path = m[1];
    if (path === '/api' || path.startsWith('/api/') || path.startsWith('//')) continue;
    // "http://host/path?x" is not an address of the web app's page by itself,
    // but "%s/path?x" and "{{.DashboardURL}}/path?x" are.
    if (!pageFor(path)) continue;
    for (const param of queryNames(file, text, m[2])) out.push({ file: rel(file), path, param, via: m[0] });
  }
}

function collectSenders() {
  const web: Sender[] = [];
  const backend: Sender[] = [];
  const sdk: Sender[] = [];
  for (const f of walk(webRoot, (n) => /\.(tsx?|jsx?|mjs)$/.test(n) && !TEST_FILE.test(n) && !/\.d\.ts$/.test(n))) {
    const text = readFileSync(f, 'utf8');
    // lines of the app's own request code ("/api/...") are left out by the path check
    scanText(f, text, web, true);
  }
  for (const f of walk(join(repoRoot, 'apps', 'backend'), (n) => (/\.go$/.test(n) || /\.html$/.test(n)) && !TEST_FILE.test(n))) {
    if (/[\\/]tests[\\/]/.test(f)) continue;
    const text = readFileSync(f, 'utf8');
    scanText(f, text, backend, f.endsWith('.go'));
    // the device grant: verificationURI is the dashboard's /device page
    if (f.endsWith('.go')) {
      for (const m of text.matchAll(/verificationURI\s*\+\s*"\?([A-Za-z_]\w*)=/g)) {
        backend.push({ file: rel(f), path: '/device', param: m[1], via: m[0] });
      }
    }
  }
  const sdkDirs: [string, RegExp][] = [
    [join(repoRoot, 'sdk', 'python'), /\.py$/],
    [join(repoRoot, 'sdk', 'typescript', 'src'), /\.ts$/],
    [join(repoRoot, 'sdk', 'java', 'src', 'main'), /\.java$/],
  ];
  for (const [dir, ext] of sdkDirs) {
    for (const f of walk(dir, (n) => ext.test(n) && !TEST_FILE.test(n) && !/\.test\.ts$/.test(n))) {
      scanText(f, readFileSync(f, 'utf8'), sdk, true);
    }
  }
  return { web, backend, sdk };
}

interface Gap {
  file: string;
  page: string;
  param: string;
  reason: string;
}

// Parameters sent that the target page does not read today. The sender files
// and several pages are held by open tasks, so each is listed, not mended.
const KNOWN_GAPS: Gap[] = [
  {
    file: 'apps/web/app/dashboard/mcp/discovery/page.tsx',
    page: '/dashboard/mcp',
    param: 'register',
    reason: 'The MCP servers page never reads register, so the discovered server name is not carried into the register dialog.',
  },
  {
    file: 'apps/web/app/dashboard/security/page.tsx',
    page: '/dashboard/admin/capability-requests',
    param: 'id',
    reason: 'The capability requests page reads no id, so the link does not open the request it names.',
  },
  {
    file: 'apps/web/app/dashboard/security/page.tsx',
    page: '/dashboard/agents',
    param: 'id',
    reason: 'The agents page reads only filter and register, so the link does not open the agent it names.',
  },
  {
    file: 'apps/web/components/modals/threat-detail-modal.tsx',
    page: '/dashboard/agents',
    param: 'search',
    reason: 'The agents page does not read search, so the threat target is not searched for.',
  },
  {
    file: 'apps/web/hooks/use-idle-timeout.ts',
    page: '/auth/login',
    param: 'reason',
    reason: 'The sign-in page reads returnUrl and organization only, so the timeout notice is never shown.',
  },
];

// Senders whose parameter name cannot be resolved statically.
const KNOWN_UNRESOLVED: string[] = [];

const { web, backend, sdk } = collectSenders();
const senders = [...web, ...backend, ...sdk];
const resolved = senders.filter((s) => s.param !== null) as (Sender & { param: string })[];
const unresolved = senders.filter((s) => s.param === null);

const reads = new Map<string, Set<string>>();
for (const p of pages) reads.set(p.route, pageReads(p));
const readingPages = pages.filter((p) => reads.get(p.route)!.size > 0);

const gaps = new Map<string, { file: string; page: string; param: string }>();
for (const s of resolved) {
  const page = pageFor(s.path)!;
  if (!reads.get(page.route)!.has(s.param)) {
    gaps.set(`${s.file} ${page.route} ${s.param}`, { file: s.file, page: page.route, param: s.param });
  }
}
const gapKeys = KNOWN_GAPS.map((g) => `${g.file} ${g.page} ${g.param}`);

describe('query parameters on the web app pages', () => {
  it('finds senders and reading pages (an empty scan cannot pass)', () => {
    expect(pages.length).toBeGreaterThanOrEqual(30);
    expect(readingPages.length).toBeGreaterThanOrEqual(8);
    expect(reads.get('/device')!.has('user_code')).toBe(true);
    expect(reads.get('/auth/login')!.has('returnUrl')).toBe(true);
    expect(web.length).toBeGreaterThanOrEqual(15);
    expect(backend.length).toBeGreaterThanOrEqual(3);
    expect(resolved.length).toBeGreaterThanOrEqual(20);
    expect(backend.some((s) => s.path === '/device' && s.param === 'user_code')).toBe(true);
    expect(backend.some((s) => s.path === '/auth/reset-password' && s.param === 'token')).toBe(true);
  });

  it('counts the parameter names it cannot resolve and lists them', () => {
    const keys = [...new Set(unresolved.map((s) => `${s.file} ${s.via}`))].sort();
    expect(keys, `unresolvable parameter names:\n${keys.join('\n')}`).toEqual([...KNOWN_UNRESOLVED].sort());
  });

  it('sends only parameters the page reads, apart from the listed gaps', () => {
    const unlisted = [...gaps.keys()].filter((k) => !gapKeys.includes(k)).sort();
    expect(unlisted, `parameters sent that the page does not read:\n${unlisted.join('\n')}`).toEqual([]);
  });

  it('lists only gaps that still exist', () => {
    const stale = gapKeys.filter((k) => !gaps.has(k));
    expect(stale, `listed gaps that no longer exist:\n${stale.join('\n')}`).toEqual([]);
  });

  it('gives every listed gap a reason', () => {
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length).toBeGreaterThan(10);
  });
});
