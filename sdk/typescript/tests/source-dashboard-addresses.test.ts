import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every dashboard page address the product's own source hands a user is a page
 * the web app has.
 *
 * tests/docs-root-tests-apps-dashboard-pages.test.ts holds the Markdown to
 * this; the SDKs and the backend print and send addresses too (`aim-sdk demo`
 * links, the backend's reset and sign-in links, the verification address of the
 * device grant, the action links of the compliance report), and a user sent to
 * a page that is not there meets a dead page. This test reads the string
 * literals of the non-test source of the three SDKs (the aim_sdk package under
 * sdk/python, sdk/typescript/src, sdk/java/src/main) and of the backend's
 * non-test Go files outside its migrations (apps/backend, tests/ folders and
 * *_test.go left out). Files are read only; no server is started.
 *
 * THE RULE THAT TELLS A PAGE ADDRESS FROM A ROUTE OF THE BACKEND'S API (it is
 * part of the test, not of the gap list). A page address is a path whose first
 * segment is a top-level folder of apps/web/app (admin, auth, dashboard,
 * device, login) and that is not under /api. It counts when a literal
 *
 *   1. starts with it ("/dashboard/agents?filter=low_trust", "/device"), or
 *   2. continues a base address: the path follows a placeholder
 *      (%s, ${x}, {x}, a closing brace) or a URL's origin
 *      (http://localhost:3000/auth/login) in the same literal, or
 *   3. is a /dashboard or /device path named in a sentence a person reads
 *      ("on the dashboard page /dashboard/admin/security-policies.").
 *
 * and the literal is not an argument of a route registration or of a match
 * on a request path (Get, Post, Put, Patch, Delete, Group, Use, All, Handle,
 * contains, startsWith, endsWith, equals, HasPrefix, HasSuffix, Contains):
 * public.Post("/login", ...), v1.Group("/auth"), admin.Get("/dashboard/stats")
 * and path.contains("/auth/refresh") name the backend's own API routes, which
 * the server mounts under /api/v1. Comments and documentation strings
 * (a Python string that is the first statement of a module, class or
 * function) are not read. A path inside a longer sentence that names an API
 * route ("exchange it at /auth/refresh") is not a page address by 3, as only
 * /dashboard and /device are taken from a sentence.
 *
 * An address has a page when apps/web/app holds a page file in the matching
 * folder (the rule of the Markdown test: route groups add no segment, [x]
 * matches one segment, [...x] one or more, [[...x]] any number, private
 * folders are no route, a query string and a fragment are ignored), directly or
 * by one redirect or rewrite of apps/web/lib/redirects.ts or next.config.ts.
 * That test exports nothing, so the rule is repeated here.
 *
 * An address with no page is a gap. The gaps found when this test was added
 * are in KNOWN_GAPS, with the source file, the address and a reason; the
 * source is not mended here. The test fails on a gap that is not listed, on a
 * listed one that now has a page or is gone from its file, and when no address
 * is found at all.
 */

/** A dashboard address the source hands a user with no page behind it, kept until it is mended. */
interface Gap {
  /** The source file, relative to the repository's root. */
  file: string;
  /** The address's path, query string and fragment left out; a placeholder is written <x>. */
  address: string;
  /** Why it has no page, in one line. */
  reason: string;
}

/** Addresses with no page today; remove an entry when its source is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'apps/backend/internal/application/compliance_service.go',
    address: '/dashboard/monitoring',
    reason: 'the action link of the audit-logging compliance check; apps/web/app/dashboard has no monitoring page',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const APP_DIR = 'apps/web/app';
const REDIRECTS_FILE = 'apps/web/lib/redirects.ts';
const NEXT_CONFIG_FILE = 'apps/web/next.config.ts';

function read(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

// ---------------------------------------------------------------- the source

function trackedFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile());
}

type Lang = 'py' | 'ts' | 'java' | 'go';

const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv|tests?|__tests__|migrations)\//;

/** The language of a source file this test reads, or null when it reads the file not. */
function langOf(path: string): Lang | null {
  if (LEFT_OUT_DIR.test(path)) return null;
  const base = path.slice(path.lastIndexOf('/') + 1);
  if (path.startsWith('sdk/python/aim_sdk/') && base.endsWith('.py') && !/^test_|_test\.py$/.test(base)) return 'py';
  if (path.startsWith('sdk/typescript/src/') && /\.(ts|tsx)$/.test(base) && !/\.(test|spec)\.tsx?$|\.d\.ts$/.test(base)) return 'ts';
  if (path.startsWith('sdk/java/src/main/') && base.endsWith('.java')) return 'java';
  if (path.startsWith('apps/backend/') && base.endsWith('.go') && !base.endsWith('_test.go')) return 'go';
  return null;
}

/** One string literal of a source file. */
interface Literal {
  value: string;
  line: number;
  /** The source text just before the literal's opening quote. */
  before: string;
}

/** The string literals of a source file; comments are skipped, and so are Python documentation strings. */
function literalsOf(src: string, lang: Lang): Literal[] {
  const out: Literal[] = [];
  const n = src.length;
  let i = 0;
  let line = 1;
  let lastCode = ''; // the last significant source text, for the docstring rule
  const advance = (to: number) => {
    for (; i < to; i += 1) if (src[i] === '\n') line += 1;
  };
  while (i < n) {
    const c = src[i];
    if (lang === 'py' ? c === '#' : c === '/' && src[i + 1] === '/') {
      advance(src.indexOf('\n', i) < 0 ? n : src.indexOf('\n', i));
      continue;
    }
    if (lang !== 'py' && c === '/' && src[i + 1] === '*') {
      const end = src.indexOf('*/', i + 2);
      advance(end < 0 ? n : end + 2);
      continue;
    }
    const quote = c === '"' || c === "'" || (c === '`' && lang !== 'java' && lang !== 'py');
    if (!quote) {
      if (!/\s/.test(c)) lastCode = (lastCode + c).slice(-40);
      i += 1;
      if (c === '\n') line += 1;
      continue;
    }
    if (lang === 'java' && c === "'") {
      // a char literal
      const m = /^'(?:\\.|[^'\\])'/.exec(src.slice(i, i + 8));
      advance(i + (m ? m[0].length : 1));
      continue;
    }
    if (lang === 'go' && c === "'") {
      const m = /^'(?:\\.[^']*|[^'\\])'/.exec(src.slice(i, i + 12));
      advance(i + (m ? m[0].length : 1));
      continue;
    }
    if (lang === 'ts' && c === "'" && false) continue;
    const startLine = line;
    const before = src.slice(Math.max(0, i - 60), i);
    const triple = (lang === 'py' || lang === 'java') && src.startsWith(c.repeat(3), i);
    const delim = triple ? c.repeat(3) : c;
    const raw = c === '`' || (lang === 'py' && /(^|[^A-Za-z0-9_])[rR][bBfF]?$|(^|[^A-Za-z0-9_])[bBfF][rR]$/.test(before));
    let j = i + delim.length;
    let value = '';
    for (; j < n; j += 1) {
      if (src.startsWith(delim, j)) break;
      if (src[j] === '\\' && !(raw && c === '`')) {
        value += src.slice(j, j + 2);
        j += 1;
        continue;
      }
      if (!triple && c !== '`' && src[j] === '\n') break; // unterminated: stop at the line's end
      value += src[j];
    }
    // a Python string that is the first statement of a block is a documentation string
    const isDoc = lang === 'py' && (lastCode === '' || /(:|^)$/.test(lastCode.slice(-1) === ':' ? ':' : lastCode)) && /(^|\n)[ \t]*[rRbBuU]*$/.test(src.slice(Math.max(0, i - 40), i).replace(/^[^\n]*?(?=\n[ \t]*$)/, ''));
    advance(Math.min(n, j + delim.length));
    if (!isDoc) out.push({ value, line: startLine, before });
    lastCode = '"';
  }
  return out;
}

/** Method names whose literal argument names a route of the backend's API or matches a request path. */
const ROUTE_CALL = /\b(?:Get|Post|Put|Patch|Delete|Group|Use|All|Handle|HandleFunc|contains|startsWith|endsWith|equals|HasPrefix|HasSuffix|Contains)\(\s*$/;

/** The first segments of the web app's top-level folders. */
function topFolders(): string[] {
  return readdirSync(join(REPO_ROOT, APP_DIR)).filter((f) => statSync(join(REPO_ROOT, APP_DIR, f)).isDirectory() && /^[a-z][\w-]*$/.test(f));
}

/** One dashboard address the source holds. */
interface Named {
  file: string;
  line: number;
  address: string;
}

const PLACEHOLDER = String.raw`%[sdv]|\$\{[^}]*\}|\{[^}]*\}|<[^>]*>`;
const SEGMENT = String.raw`(?:[\w\-.~]|${PLACEHOLDER})+`;

/** The page addresses of one literal, by the rule at the top of the file. */
function addressesIn(value: string, tops: string[]): string[] {
  const out: string[] = [];
  const path = new RegExp(`/(?:${tops.join('|')})(?![\\w-])(?:/${SEGMENT})*/?(?:\\?[^\\s"'\`]*)?(?:#[^\\s"'\`]*)?`, 'g');
  for (const m of value.matchAll(path)) {
    const at = m.index as number;
    const head = value.slice(0, at);
    const first = /^\/([\w-]+)/.exec(m[0]) as RegExpExecArray;
    const joined =
      head === '' ||
      (/\}$|%[sdv]$/.test(head) && !/[\w/-](?:%[sdv]|\$?\{[^}]*\})$/.test(head)) ||
      /https?:\/\/[^\s/"'`]+$/.test(head) ||
      (/^(?:dashboard|device)$/.test(first[1]) && /[\s`'"(]$/.test(head));
    if (!joined) continue;
    let p = m[0].split(/[?#]/)[0].replace(/[.,;:!?'")]+$/, '');
    if (p.length > 1) p = p.replace(/\/+$/, '');
    p = p.replace(new RegExp(PLACEHOLDER, 'g'), '<x>').replace(/\/\.+$/, '');
    // a segment that is only a placeholder keeps the match of one segment
    out.push(p);
  }
  return out;
}

/** The dashboard addresses one source file holds. */
function dashboardAddresses(file: string, src: string, lang: Lang, tops: string[]): Named[] {
  const out: Named[] = [];
  for (const lit of literalsOf(src, lang)) {
    if (ROUTE_CALL.test(lit.before)) continue;
    for (const address of addressesIn(lit.value, tops)) out.push({ file, line: lit.line, address });
  }
  return out;
}

// ---------------------------------------------------------------- the web app's pages

type Segment = { kind: 'literal'; name: string } | { kind: 'one' } | { kind: 'some' } | { kind: 'any' };

function routesOf(pageFiles: string[]): Segment[][] {
  const routes: Segment[][] = [];
  for (const file of pageFiles) {
    const parts = file.split('/');
    const name = parts.pop() as string;
    if (!/^page\.(tsx|ts|jsx|js|mdx)$/.test(name)) continue;
    if (parts.some((p) => p.startsWith('_'))) continue;
    const route: Segment[] = [];
    for (const folder of parts) {
      if (/^\(.*\)$/.test(folder) || folder.startsWith('@')) continue;
      if (/^\[\[\.\.\..+\]\]$/.test(folder)) route.push({ kind: 'any' });
      else if (/^\[\.\.\..+\]$/.test(folder)) route.push({ kind: 'some' });
      else if (/^\[.+\]$/.test(folder)) route.push({ kind: 'one' });
      else route.push({ kind: 'literal', name: folder });
    }
    routes.push(route);
  }
  return routes;
}

function filesUnder(dir: string): string[] {
  const out: string[] = [];
  const walk = (rel: string) => {
    for (const entry of readdirSync(join(REPO_ROOT, dir, rel))) {
      const next = rel ? `${rel}/${entry}` : entry;
      if (statSync(join(REPO_ROOT, dir, next)).isDirectory()) walk(next);
      else out.push(next);
    }
  };
  walk('');
  return out;
}

function pathOf(written: string): string {
  let path = written.split(/[?#]/)[0].replace(/[.,;:!?'"]+$/, '');
  if (path.length > 1) path = path.replace(/\/+$/, '');
  return path === '' ? '/' : path;
}

function segmentsOf(path: string): string[] {
  return path.split('/').filter((s) => s.length > 0);
}

function matches(route: Segment[], segments: string[]): boolean {
  if (route.length === 0) return segments.length === 0;
  const [head, ...rest] = route;
  if (head.kind === 'literal') return segments[0] === head.name && matches(rest, segments.slice(1));
  if (head.kind === 'one') return segments.length > 0 && matches(rest, segments.slice(1));
  const from = head.kind === 'some' ? 1 : 0;
  for (let n = from; n <= segments.length; n += 1) if (matches(rest, segments.slice(n))) return true;
  return false;
}

interface Move {
  source: string;
  destination: string;
}

function movesOf(sources: string[]): Move[] {
  const out: Move[] = [];
  const row = /source:\s*(["'`])(\/[^"'`]*)\1\s*,\s*destination:\s*(["'`])(\/[^"'`]*)\3/g;
  for (const text of sources) for (const m of text.matchAll(row)) out.push({ source: m[2], destination: m[4] });
  return out;
}

function moved(move: Move, segments: string[]): string | null {
  const pattern = segmentsOf(move.source);
  const params = new Map<string, string>();
  const walk = (i: number, j: number): boolean => {
    if (i === pattern.length) return j === segments.length;
    const p = pattern[i];
    const param = /^:([A-Za-z_][A-Za-z0-9_]*)([*+?])?$/.exec(p);
    if (!param) return segments[j] === p && walk(i + 1, j + 1);
    if (!param[2]) {
      if (j >= segments.length) return false;
      params.set(param[1], segments[j]);
      return walk(i + 1, j + 1);
    }
    const min = param[2] === '+' ? 1 : 0;
    const max = param[2] === '?' ? Math.min(1, segments.length - j) : segments.length - j;
    for (let k = min; k <= max; k += 1) {
      params.set(param[1], segments.slice(j, j + k).join('/'));
      if (walk(i + 1, j + k)) return true;
    }
    return false;
  };
  if (!walk(0, 0)) return null;
  return move.destination.replace(/:([A-Za-z_][A-Za-z0-9_]*)[*+?]?/g, (_m, name) => params.get(name) ?? '');
}

interface WebApp {
  routes: Segment[][];
  moves: Move[];
}

function realWebApp(): WebApp {
  return {
    routes: routesOf(filesUnder(APP_DIR)),
    moves: movesOf([read(REDIRECTS_FILE), read(NEXT_CONFIG_FILE)]),
  };
}

function hasPage(app: WebApp, address: string): boolean {
  const direct = (path: string) => {
    const segments = segmentsOf(pathOf(path));
    return app.routes.some((r) => matches(r, segments));
  };
  if (direct(address)) return true;
  const segments = segmentsOf(pathOf(address));
  return app.moves.some((m) => {
    const destination = moved(m, segments);
    return destination !== null && direct(destination);
  });
}

// ---------------------------------------------------------------- the check

const describeNamed = (n: Named) => `${n.file}:${n.line} ${n.address}`;
const keyOf = (g: { file: string; address: string }) => `${g.file}\0${g.address}`;

function check(app: WebApp, found: Named[], gaps: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const pageless = found.filter((n) => !hasPage(app, n.address));
  const listed = new Set(gaps.map(keyOf));
  const still = new Set(pageless.map(keyOf));
  return {
    unlisted: pageless.filter((n) => !listed.has(keyOf(n))).map(describeNamed),
    stale: gaps.filter((g) => !still.has(keyOf(g))).map((g) => `${g.file} ${g.address}`),
  };
}

// ---------------------------------------------------------------- tests

describe('dashboard page addresses in the SDKs and the backend source', () => {
  const tops = topFolders();
  const app = realWebApp();
  const files = trackedFiles().filter((p) => langOf(p) !== null);
  const found = files.flatMap((f) => dashboardAddresses(f, read(f), langOf(f) as Lang, tops));

  it('reads the source of the three SDKs and the backend, and the pages of the web app', () => {
    expect(tops).toEqual(expect.arrayContaining(['auth', 'dashboard', 'device']));
    for (const f of [
      'sdk/python/aim_sdk/demo.py',
      'sdk/typescript/src/cli/init.ts',
      'sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java',
      'apps/backend/internal/application/compliance_service.go',
    ]) {
      expect(files).toContain(f);
    }
    expect(files.filter((f) => /_test\.go$|\/migrations\/|\.test\.ts$/.test(f))).toEqual([]);
    expect(app.routes.length).toBeGreaterThan(20);
  });

  it('collects dashboard addresses', () => {
    expect(found.length).toBeGreaterThan(0);
    for (const [file, address] of [
      ['sdk/python/aim_sdk/demo.py', '/dashboard/agents'],
      ['sdk/typescript/src/cli/init.ts', '/dashboard/agents/<x>'],
      ['sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java', '/dashboard/admin/alerts'],
      ['apps/backend/internal/application/device_auth_service.go', '/device'],
      ['apps/backend/internal/application/registration_service.go', '/auth/reset-password'],
      ['apps/backend/cmd/bootstrap/main.go', '/auth/login'],
    ]) {
      expect(found.some((n) => n.file === file && n.address === address), `${file} ${address}`).toBe(true);
    }
  });

  it('leaves out the backend API routes', () => {
    expect(found.filter((n) => n.file === 'apps/backend/cmd/server/main.go')).toEqual([]);
    expect(found.filter((n) => n.address.startsWith('/api'))).toEqual([]);
    expect(found.filter((n) => n.address === '/auth/refresh')).toEqual([]);
  });

  it('has a page for every address, apart from the listed gaps', () => {
    expect(check(app, found, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(check(app, found, KNOWN_GAPS).stale).toEqual([]);
  });

  it('gives every listed gap a file, an address and a one-line reason, once', () => {
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/\.(py|ts|java|go)$/);
      expect(g.address).toMatch(/^\//);
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
  });

  it('reports a made-up address as a gap and a listed one with a page as stale', () => {
    const madeUp: Named = { file: 'x.py', line: 1, address: '/dashboard/no-such-page' };
    expect(check(app, [madeUp], [])).toEqual({ unlisted: ['x.py:1 /dashboard/no-such-page'], stale: [] });
    expect(check(app, [madeUp], [{ ...madeUp, reason: 'listed' }])).toEqual({ unlisted: [], stale: [] });
    const fine: Named = { file: 'x.py', line: 1, address: '/dashboard/sdk' };
    expect(check(app, [fine], [{ ...fine, reason: 'listed' }]).stale).toEqual(['x.py /dashboard/sdk']);
  });

  it('applies the page rule: groups, dynamic segments, queries, redirects', () => {
    const synthetic: WebApp = {
      routes: routesOf(['dashboard/(admin)/users/page.tsx', 'dashboard/agents/[id]/page.tsx', 'docs/[...slug]/page.mdx', 'help/[[...t]]/page.tsx', '_p/page.tsx']),
      moves: movesOf(['{ source: "/dashboard/old/:id", destination: "/dashboard/agents/:id" }']),
    };
    expect(hasPage(synthetic, '/dashboard/users?tab=all#top')).toBe(true);
    expect(hasPage(synthetic, '/dashboard/agents/<x>')).toBe(true);
    expect(hasPage(synthetic, '/docs')).toBe(false);
    expect(hasPage(synthetic, '/help')).toBe(true);
    expect(hasPage(synthetic, '/_p')).toBe(false);
    expect(hasPage(synthetic, '/dashboard/old/42')).toBe(true);
  });

  it('tells page addresses from API routes in source text', () => {
    const tops2 = ['auth', 'dashboard', 'device', 'login'];
    const go = [
      'package x',
      '// "/dashboard/in-a-comment"',
      'func f() {',
      '\tpublic.Post("/login", h)',
      '\tv1.Group("/auth")',
      '\tlink := fmt.Sprintf("%s/auth/reset-password?token=%s", base, t)',
      '\tmsg := "exchange it at /auth/refresh"',
      '\turl := base + "/device"',
      '\tmsg2 := "open /dashboard/agents/%s now."',
      '}',
    ].join('\n');
    expect(dashboardAddresses('x.go', go, 'go', tops2).map((n) => `${n.line} ${n.address}`)).toEqual([
      '6 /auth/reset-password',
      '8 /device',
      '9 /dashboard/agents/<x>',
    ]);
    const py = ['"""Module doc: /dashboard/doc."""', 'def f():', '    """Doc /dashboard/doc2"""', '    print(f"{url}/dashboard/mcp")', '    # "/dashboard/c"'].join('\n');
    expect(dashboardAddresses('x.py', py, 'py', tops2).map((n) => `${n.line} ${n.address}`)).toEqual(['4 /dashboard/mcp']);
    const java = 'if (path.contains("/auth/refresh")) { out(dashboardUrl + "/dashboard/mcp"); }';
    expect(dashboardAddresses('X.java', java, 'java', tops2).map((n) => n.address)).toEqual(['/dashboard/mcp']);
  });
});
