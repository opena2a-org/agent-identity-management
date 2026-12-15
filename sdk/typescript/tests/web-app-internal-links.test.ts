import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, resolve } from 'path';

/**
 * Every internal address the web app's own code sends a user to is a page the
 * web app has.
 *
 * tests/source-dashboard-addresses.test.ts and its siblings hold the addresses
 * the SDKs, the backend and the Markdown name; nothing held where the web
 * app's own menu entries and links lead. A dashboard link that opens a missing
 * page is met on the first click. This test reads files under apps/web as text
 * only; it never imports, builds or runs the app.
 *
 * PAGES. Every page.(tsx|ts|jsx|js) under apps/web/app, as the Next.js app
 * router addresses it: route groups "(name)" drop out, "[id]" matches any one
 * segment, and a folder that has only a route handler (route.ts) is not a
 * page.
 *
 * ADDRESSES. In the app's non-test source (app, components, lib, hooks and
 * any other folder outside node_modules, .next, public, tests, e2e), the
 * string literals or templates that start with "/" and are
 *   - the value of an `href` (property, attribute or `href={...}`),
 *   - a value of a navigation entry's `hrefByRole`,
 *   - the first argument of router.push, router.replace, redirect,
 *     permanentRedirect.
 * A template's `${...}` stands for any text. Query strings and fragments are
 * cut off. External URLs, "//" addresses, /api addresses (the API routes are
 * held elsewhere) and addresses that are files under apps/web/public are left
 * out. *.test.* and *.spec.* files and e2e folders are not read.
 *
 * KNOWN_GAPS lists the addresses that lead nowhere today. The test fails when
 * a new dead address appears and when a listed gap no longer exists.
 */

const repoRoot = resolve(__dirname, '..', '..', '..');
const webRoot = join(repoRoot, 'apps', 'web');
const appRoot = join(webRoot, 'app');
const publicRoot = join(webRoot, 'public');

const SKIP_DIRS = new Set(['node_modules', '.next', 'public', 'tests', 'e2e', 'coverage', '__tests__']);
const SOURCE_FILE = /\.(tsx?|jsx?|mjs)$/;
const TEST_FILE = /\.(test|spec)\.[a-z]+$/;

function walk(dir: string, keep: (name: string) => boolean): string[] {
  const out: string[] = [];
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

interface Address {
  file: string;
  address: string; // as written, with "${}" kept
}

/** Pages as lists of segments; null stands for a dynamic segment. */
function collectPages(): (string | null)[][] {
  const pages: (string | null)[][] = [];
  for (const file of walk(appRoot, (n) => /^page\.(tsx|ts|jsx|js)$/.test(n))) {
    const segments = relative(appRoot, file)
      .split(/[\\/]/)
      .slice(0, -1)
      .filter((s) => !/^\(.*\)$/.test(s))
      .map((s) => (/^\[.*\]$/.test(s) ? null : s));
    pages.push(segments);
  }
  return pages;
}

const LITERAL = String.raw`("[^"\n]*"|'[^'\n]*'|\x60[^\x60]*\x60)`;
const PATTERNS: RegExp[] = [
  new RegExp(String.raw`\bhref\s*[:=]\s*\{?\s*` + LITERAL, 'g'),
  new RegExp(String.raw`\b(?:router|Router)\.(?:push|replace)\(\s*` + LITERAL, 'g'),
  new RegExp(String.raw`\b(?:redirect|permanentRedirect)\(\s*` + LITERAL, 'g'),
];
const HREF_BY_ROLE = /hrefByRole\s*[:=]\s*\{([^}]*)\}/g;
const ANY_LITERAL = new RegExp(LITERAL, 'g');

function unquote(lit: string): string {
  return lit.slice(1, -1);
}

function collectAddresses(): Address[] {
  const found: Address[] = [];
  const files = walk(webRoot, (n) => SOURCE_FILE.test(n) && !TEST_FILE.test(n) && !/\.d\.ts$/.test(n));
  for (const file of files) {
    const text = readFileSync(file, 'utf8');
    const rel = relative(repoRoot, file).split('\\').join('/');
    const add = (lit: string) => found.push({ file: rel, address: unquote(lit) });
    for (const re of PATTERNS) {
      for (const m of text.matchAll(re)) add(m[1]);
    }
    for (const m of text.matchAll(HREF_BY_ROLE)) {
      for (const l of m[1].matchAll(ANY_LITERAL)) add(l[1]);
    }
  }
  return found;
}

/** The part of an address that is compared; null when it is left out. */
function normalise(raw: string): string | null {
  if (!raw.startsWith('/') || raw.startsWith('//')) return null;
  const path = raw.split(/[?#]/)[0];
  if (path === '/api' || path.startsWith('/api/')) return null;
  if (!path.includes('${')) {
    const asFile = join(publicRoot, path);
    if (path !== '/' && existsSync(asFile) && statSync(asFile).isFile()) return null;
  }
  return path.length > 1 ? path.replace(/\/+$/, '') : path;
}

function segmentMatches(addrSeg: string, pageSeg: string | null): boolean {
  if (pageSeg === null) return true;
  if (!addrSeg.includes('${')) return addrSeg === pageSeg;
  const re = new RegExp(
    '^' + addrSeg.split(/\$\{[^}]*\}/).map((p) => p.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('.*') + '$',
  );
  return re.test(pageSeg);
}

function resolves(path: string, pages: (string | null)[][]): boolean {
  const segs = path === '/' ? [] : path.slice(1).split('/');
  return pages.some(
    (p) => p.length === segs.length && p.every((ps, i) => (ps === null ? segs[i] !== '' : segmentMatches(segs[i], ps))),
  );
}

interface Gap {
  file: string;
  address: string;
  reason: string;
}

// Addresses that lead nowhere today. Several of the files are held by open
// tasks, so each is listed here, not mended.
const KNOWN_GAPS: Gap[] = [
  {
    file: 'apps/web/hooks/useAuth.ts',
    address: '/login',
    reason: '/login is a route handler (app/login/route.ts) that forwards to /auth/login, not a page; link /auth/login directly.',
  },
];

const pages = collectPages();
const addresses = collectAddresses()
  .map((a) => ({ ...a, path: normalise(a.address) }))
  .filter((a): a is Address & { path: string } => a.path !== null);
const dead = addresses.filter((a) => !resolves(a.path, pages));
const deadKeys = [...new Set(dead.map((d) => `${d.file} ${d.path}`))].sort();
const gapKeys = KNOWN_GAPS.map((g) => `${g.file} ${g.address}`);

describe('web app internal links', () => {
  it('finds the pages and the addresses (an empty scan cannot pass)', () => {
    expect(pages.length).toBeGreaterThanOrEqual(30);
    expect(resolves('/dashboard', pages)).toBe(true);
    expect(resolves('/dashboard/agents/abc', pages)).toBe(true);
    expect(addresses.length).toBeGreaterThanOrEqual(40);
    expect(addresses.filter((a) => a.file === 'apps/web/lib/navigation.ts').length).toBeGreaterThanOrEqual(5);
    expect(addresses.some((a) => a.file === 'apps/web/components/mobile-tab-bar.tsx')).toBe(true);
  });

  it('resolves dynamic segments and route groups the way the router does', () => {
    const sample: (string | null)[][] = [['dashboard', 'agents', null], ['a', 'b']];
    expect(resolves('/dashboard/agents/x', sample)).toBe(true);
    expect(resolves('/dashboard/agents/${id}', sample)).toBe(true);
    expect(resolves('/dashboard/agents', sample)).toBe(false);
    expect(resolves('/a/${x}', sample)).toBe(true);
    expect(resolves('/a/c', sample)).toBe(false);
    expect(resolves('/a/b/c', sample)).toBe(false);
  });

  it('sends every address to a page, apart from the listed gaps', () => {
    const unlisted = deadKeys.filter((k) => !gapKeys.includes(k));
    expect(unlisted, `addresses that lead to no page:\n${unlisted.join('\n')}`).toEqual([]);
  });

  it('lists only gaps that still exist', () => {
    const stale = gapKeys.filter((k) => !deadKeys.includes(k));
    expect(stale, `listed gaps that no longer exist:\n${stale.join('\n')}`).toEqual([]);
  });

  it('gives every listed gap a reason', () => {
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length).toBeGreaterThan(10);
  });
});
