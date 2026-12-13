import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every dashboard page address the Markdown at the repository's root (all but
 * README.md) and under tests/ and apps/ names is a page the web app has.
 *
 * tests/docs-dashboard-pages.test.ts holds README.md and docs/ to this, and
 * tests/examples-md-dashboard-pages.test.ts the examples, SDK and
 * infrastructure Markdown. The pages contributors, operators and testers read
 * (CONTRIBUTING.md, HARDENING.md, CHANGELOG.md, tests/README.md, the backend's
 * README and notes) send their reader to the dashboard too, and a reader sent
 * to a page that is not there meets a dead page. This test carries the latter
 * file's rules to this Markdown; its reader and its page matching are repeated
 * here unchanged (that file exports nothing, and importing a test file would
 * run its tests a second time).
 *
 * Documents: the tracked Markdown files (.md, .markdown, .mdx) at the root
 * other than README.md and under tests/ and apps/, with node_modules and build
 * output (dist, build, out, .next, coverage, target, .venv, venv) left out at
 * any depth: the set of tests/docs-root-tests-apps-compose-names.test.ts and
 * the other root, tests and apps tests of the series. A dashboard address is
 *
 *   1. a path in an inline code span or a Markdown link target (outside fenced
 *      blocks) that starts with /dashboard or /auth/, or that is /device; and
 *   2. the path of any URL, anywhere in the file, fenced blocks included, on
 *      the web app's local address: localhost, or the address the compose
 *      files bind it to, on the host port the compose files give the
 *      `frontend` service.
 *
 * Paths that start with /api/ are the backend's and are left out.
 *
 * An address has a page when apps/web/app holds a page file (page.tsx, .ts,
 * .jsx, .js, .mdx) in the matching folder: a folder in parentheses is a route
 * group and adds no segment, a folder in square brackets matches any one
 * segment ([...x] one or more, [[...x]] any number), and a query string or a
 * fragment is ignored. An address the web app's configuration redirects
 * (apps/web/lib/redirects.ts) or rewrites (next.config.ts) to a page that
 * exists has a page too. Files are read only; no server is started and nothing
 * is built.
 *
 * An address with no page is a gap. The gaps found when this test was added
 * are listed in KNOWN_GAPS, each with its Markdown file, the address and a
 * one-line reason; the documents are not mended here. The test fails on a gap
 * that is not listed, and on a listed gap that is no longer one, so the list
 * can only shrink.
 */

/** A dashboard address a Markdown file names with no page behind it, kept until it is mended. */
interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The address's path, query string and fragment left out. */
  address: string;
  /** Why it has no page, in one line. */
  reason: string;
}

/** Dashboard addresses with no page today; remove an entry when its document is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'CHANGELOG.md',
    address: '/login',
    reason: 'the wrong sign-in address an entry records aim-bootstrap once printed; apps/web/app/login is a route handler, not a page',
  },
  {
    file: 'CHANGELOG.md',
    address: '/dashboard/no-such-page',
    reason: 'an entry names it as a path no page serves, to show the not-found answer',
  },
  {
    file: 'CHANGELOG.md',
    address: '/dashboard/admin/verifications',
    reason: 'an entry records it as a dashboard link the Python SDK names that the web app does not serve',
  },
  {
    file: 'CHANGELOG.md',
    address: '/dashboard/settings/sdk-tokens',
    reason: 'the old address an entry records a guide once named; the SDK tokens list is at /dashboard/credentials#sdk-tokens',
  },
  {
    file: 'CHANGELOG.md',
    address: '/auth/google',
    reason: 'entries record it as an address the docs once listed that the server and web app do not serve',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const APP_DIR = 'apps/web/app';
const REDIRECTS_FILE = 'apps/web/lib/redirects.ts';
const NEXT_CONFIG_FILE = 'apps/web/next.config.ts';
const WEB_SERVICE = 'frontend';

// ---------------------------------------------------------------- the repository

function git(args: string[]): string[] {
  return execFileSync('git', args, { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
}

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

/** Which of the given repository paths this test reads: Markdown at the root (README.md left out) and under tests/ and apps/, dependency and build folders left out. */
function inScope(paths: string[]): string[] {
  return paths
    .filter(
      (p) =>
        /\.(md|markdown|mdx)$/i.test(p) &&
        p !== 'README.md' &&
        (!p.includes('/') || /^(?:tests|apps)\//.test(p)) &&
        !LEFT_OUT_DIR.test(p),
    )
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

/** The tracked Markdown files at the root and under tests/ and apps/. */
function markdownFiles(): string[] {
  return inScope(git(['ls-files', '-z', '--cached'])).filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile());
}

/** The tracked compose files of the repository. */
function composeFiles(): string[] {
  return git(['ls-files', '-z', '--cached', '--', '*compose*.yml', '*compose*.yaml'])
    .filter((p) => /(^|\/)(docker-)?compose[^/]*\.ya?ml$/.test(p))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

function read(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

// ---------------------------------------------------------------- the web app's local address

/** The hosts and host ports the compose files give the web app. */
interface LocalAddress {
  hosts: string[];
  ports: string[];
}

/** `${NAME:-default}` and `${NAME-default}` as their default, `${NAME}` as nothing. */
function withDefaults(value: string): string {
  let out = value;
  for (let i = 0; i < 5; i += 1) {
    const next = out.replace(/\$\{[A-Za-z_][A-Za-z0-9_]*(?::?-([^{}]*))?\}/g, (_m, d) => d ?? '');
    if (next === out) break;
    out = next;
  }
  return out;
}

/** The `ports:` entries of one service of a compose file, as written. */
function servicePorts(compose: string, service: string): string[] {
  const lines = compose.split(/\r?\n/);
  const start = lines.findIndex((l) => new RegExp(`^  ${service}:\\s*(#.*)?$`).test(l));
  if (start < 0) return [];
  const out: string[] = [];
  let inPorts = false;
  let portsIndent = 0;
  for (const line of lines.slice(start + 1)) {
    if (/^\S/.test(line) || /^ {2}[^\s#]/.test(line)) break;
    if (line.trim() === '' || line.trim().startsWith('#')) continue;
    const indent = line.length - line.trimStart().length;
    if (/^\s+ports:\s*$/.test(line)) {
      inPorts = true;
      portsIndent = indent;
      continue;
    }
    if (inPorts) {
      const item = /^\s+-\s+(.+?)\s*(#.*)?$/.exec(line);
      if (item && indent >= portsIndent) {
        out.push(item[1].replace(/^["']|["']$/g, ''));
        continue;
      }
      if (indent <= portsIndent) inPorts = false;
    }
  }
  return out;
}

function webAppAddress(): LocalAddress {
  const hosts = new Set(['localhost']);
  const ports = new Set<string>();
  for (const file of composeFiles()) {
    for (const entry of servicePorts(read(file), WEB_SERVICE)) {
      const parts = withDefaults(entry).split(':');
      if (parts.length < 2) continue;
      const hostPort = parts[parts.length - 2];
      const ip = parts.length >= 3 ? parts[parts.length - 3] : '';
      if (/^\d+$/.test(hostPort)) ports.add(hostPort);
      if (ip && ip !== '0.0.0.0') hosts.add(ip);
    }
  }
  return { hosts: [...hosts].sort(), ports: [...ports].sort() };
}

// ---------------------------------------------------------------- Markdown

/** One dashboard address a Markdown file names. */
interface Named {
  file: string;
  line: number;
  /** The path as written, query string and fragment left out. */
  address: string;
}

/** The inline code spans of one line. */
function codeSpans(line: string): string[] {
  const spans: string[] = [];
  let i = 0;
  while (i < line.length) {
    if (line[i] !== '`') {
      i += 1;
      continue;
    }
    let run = 1;
    while (line[i + run] === '`') run += 1;
    const fence = '`'.repeat(run);
    let close = line.indexOf(fence, i + run);
    while (close >= 0 && line[close + run] === '`') {
      let next = close;
      while (line[next] === '`') next += 1;
      close = line.indexOf(fence, next);
    }
    if (close < 0) {
      i += run;
      continue;
    }
    spans.push(line.slice(i + run, close).trim());
    i = close + run;
  }
  return spans;
}

/** The link targets of one line: inline links and reference definitions. */
function linkTargets(line: string): string[] {
  const out: string[] = [];
  for (const m of line.matchAll(/\]\(\s*<?([^)\s>]+)/g)) out.push(m[1]);
  const def = /^\s{0,3}\[[^\]]+\]:\s*<?(\S+?)>?(\s|$)/.exec(line);
  if (def) out.push(def[1]);
  return out;
}

/** The path of an address, query string, fragment and trailing sentence punctuation left out. */
function pathOf(written: string): string {
  let path = written.split(/[?#]/)[0].replace(/[.,;:!?'"]+$/, '');
  if (path.length > 1) path = path.replace(/\/+$/, '');
  return path === '' ? '/' : path;
}

/** Whether a path in a code span or link target is a dashboard address. */
function isDashboardPath(written: string): boolean {
  return /^\/dashboard(?=$|[/?#])/.test(written) || /^\/auth\//.test(written) || /^\/device(?=$|[?#])/.test(written);
}

const escapeRegExp = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/** The dashboard addresses one Markdown file names. */
function dashboardAddresses(file: string, markdown: string, local: LocalAddress): Named[] {
  const out: Named[] = [];
  const url = new RegExp(
    `(?<![\\w.-])(?:https?://)?(?:${local.hosts.map(escapeRegExp).join('|')}):(?:${local.ports.join('|')})(?!\\d)(?:(/[^\\s)\\]\`'"<>,|*]*)|(?![:\\w/]))`,
    'g',
  );
  const add = (line: number, written: string) => {
    const address = pathOf(written);
    if (address.startsWith('/api/') || address === '/api') return;
    out.push({ file, line, address });
  };
  let fence: { char: string; length: number } | null = null;
  markdown.split(/\r?\n/).forEach((text, index) => {
    const line = index + 1;
    if (local.ports.length > 0) for (const m of text.matchAll(url)) add(line, m[1] ?? '/');
    const marker = /^\s{0,3}(`{3,}|~{3,})/.exec(text);
    if (fence) {
      if (marker && marker[1][0] === fence.char && marker[1].length >= fence.length && /^\s*(`+|~+)\s*$/.test(text)) {
        fence = null;
      }
      return;
    }
    if (marker) {
      fence = { char: marker[1][0], length: marker[1].length };
      return;
    }
    for (const candidate of [...codeSpans(text), ...linkTargets(text)]) {
      const written = candidate.split(/\s/)[0];
      if (isDashboardPath(written)) add(line, written);
    }
  });
  return out;
}

// ---------------------------------------------------------------- the web app's pages

/** One segment of a page's route: a literal name, or a dynamic one. */
type Segment = { kind: 'literal'; name: string } | { kind: 'one' } | { kind: 'some' } | { kind: 'any' };

/** The routes of the page files under an app folder, given as paths relative to it. */
function routesOf(pageFiles: string[]): Segment[][] {
  const routes: Segment[][] = [];
  for (const file of pageFiles) {
    const parts = file.split('/');
    const name = parts.pop() as string;
    if (!/^page\.(tsx|ts|jsx|js|mdx)$/.test(name)) continue;
    if (parts.some((p) => p.startsWith('_'))) continue; // a private folder is no route
    const route: Segment[] = [];
    for (const folder of parts) {
      if (/^\(.*\)$/.test(folder) || folder.startsWith('@')) continue; // route group, parallel slot
      if (/^\[\[\.\.\..+\]\]$/.test(folder)) route.push({ kind: 'any' });
      else if (/^\[\.\.\..+\]$/.test(folder)) route.push({ kind: 'some' });
      else if (/^\[.+\]$/.test(folder)) route.push({ kind: 'one' });
      else route.push({ kind: 'literal', name: folder });
    }
    routes.push(route);
  }
  return routes;
}

/** Every file under a folder of the repository, relative to it. */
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

/** A redirect or rewrite of the web app's configuration to a path of its own. */
interface Move {
  source: string;
  destination: string;
}

/** The redirects and rewrites of the web app whose source and destination are written as literal paths. */
function movesOf(sources: string[]): Move[] {
  const out: Move[] = [];
  const row = /source:\s*(["'`])(\/[^"'`]*)\1\s*,\s*destination:\s*(["'`])(\/[^"'`]*)\3/g;
  for (const text of sources) for (const m of text.matchAll(row)) out.push({ source: m[2], destination: m[4] });
  return out;
}

/** The destination a move sends a path to, or null when its source does not match the path. */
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
    for (let n = min; n <= max; n += 1) {
      params.set(param[1], segments.slice(j, j + n).join('/'));
      if (walk(i + 1, j + n)) return true;
    }
    return false;
  };
  if (!walk(0, 0)) return null;
  return move.destination.replace(/:([A-Za-z_][A-Za-z0-9_]*)[*+?]?/g, (_m, name) => params.get(name) ?? '');
}

/** What the web app serves: its page routes and its moves. */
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

/** Whether the web app has a page for an address, directly or by one redirect or rewrite. */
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

/** The pageless addresses the list does not hold, and the listed gaps that are no longer gaps. */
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

describe('dashboard page addresses in the root, tests and apps Markdown', () => {
  const local = webAppAddress();
  const app = realWebApp();
  const found = markdownFiles().flatMap((f) => dashboardAddresses(f, read(f), local));

  it('reads the web app local address from the compose files', () => {
    expect(local.ports).toContain('3000');
    expect(local.hosts).toContain('localhost');
    expect(local.hosts).toContain('127.0.0.1');
  });

  it('finds dashboard addresses in the documents and pages in the web app', () => {
    expect(found.length).toBeGreaterThan(0);
    expect(found.some((n) => n.file === 'CHANGELOG.md' && n.address === '/dashboard/sdk')).toBe(true);
    expect(found.some((n) => n.file === 'llm-instructions.md' && n.address === '/auth/login')).toBe(true);
    expect(app.routes.length).toBeGreaterThan(20);
    expect(app.moves.length).toBeGreaterThan(0);
  });

  it('has a page for every address, apart from the listed gaps', () => {
    expect(check(app, found, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(check(app, found, KNOWN_GAPS).stale).toEqual([]);
  });

  it('gives every listed gap a file, an address and a one-line reason, once', () => {
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/\.md$/);
      expect(g.address).toMatch(/^\//);
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
  });

  it('reads only tracked Markdown at the root (README.md left out) and under tests/ and apps/, dependency and build folders left out', () => {
    const files = markdownFiles();
    expect(files.length).toBeGreaterThan(0);
    for (const doc of ['CHANGELOG.md', 'CONTRIBUTING.md', 'HARDENING.md', 'tests/README.md', 'apps/backend/README.md']) {
      expect(files).toContain(doc);
    }
    expect(files).not.toContain('README.md');
    expect(files.filter((p) => LEFT_OUT_DIR.test(p))).toEqual([]);
    expect(
      inScope([
        'README.md',
        'CONTRIBUTING.md',
        'docs/a.md',
        'examples/a/README.md',
        'sdk/java/README.md',
        'tests/README.md',
        'tests/notes.txt',
        'apps/web/node_modules/x/README.md',
        'apps/web/.next/README.md',
        'apps/backend/target/README.md',
        'apps/backend/docs/OBSERVABILITY.markdown',
        'apps/web/x/page.mdx',
      ]),
    ).toEqual(['CONTRIBUTING.md', 'apps/backend/docs/OBSERVABILITY.markdown', 'apps/web/x/page.mdx', 'tests/README.md']);
  });

  it('a made-up dashboard page is reported as a gap', () => {
    const madeUp: Named = { file: 'x.md', line: 1, address: '/dashboard/no-such-page' };
    expect(hasPage(app, madeUp.address)).toBe(false);
    expect(check(app, [madeUp], KNOWN_GAPS).unlisted).toEqual(['x.md:1 /dashboard/no-such-page']);
    expect(check(app, [madeUp], [{ ...madeUp, reason: 'listed' }])).toEqual({ unlisted: [], stale: [] });
  });

  it('reports a listed gap that now has a page as stale', () => {
    const fine: Named = { file: 'x.md', line: 1, address: '/dashboard/sdk' };
    expect(check(app, [fine], [{ ...fine, reason: 'listed' }]).stale).toEqual(['x.md /dashboard/sdk']);
  });

  it('matches route groups, dynamic segments, queries, fragments and redirects as described', () => {
    const synthetic: WebApp = {
      routes: routesOf([
        '(marketing)/about/page.tsx',
        'dashboard/(admin)/users/page.tsx',
        'dashboard/agents/[id]/page.tsx',
        'docs/[...slug]/page.mdx',
        'help/[[...topic]]/page.tsx',
        '_private/page.tsx',
        'dashboard/agents/[id]/page.test.tsx',
      ]),
      moves: movesOf(['{ source: "/dashboard/old/:id", destination: "/dashboard/agents/:id" }']),
    };
    expect(hasPage(synthetic, '/about')).toBe(true);
    expect(hasPage(synthetic, '/dashboard/users?tab=all#top')).toBe(true);
    expect(hasPage(synthetic, '/dashboard/admin/users')).toBe(false);
    expect(hasPage(synthetic, '/dashboard/agents/<id>')).toBe(true);
    expect(hasPage(synthetic, '/dashboard/agents/a/b')).toBe(false);
    expect(hasPage(synthetic, '/docs')).toBe(false);
    expect(hasPage(synthetic, '/docs/a/b')).toBe(true);
    expect(hasPage(synthetic, '/help')).toBe(true);
    expect(hasPage(synthetic, '/_private')).toBe(false);
    expect(hasPage(synthetic, '/dashboard/old/42')).toBe(true);
    expect(hasPage(synthetic, '/dashboard/agents')).toBe(false);
  });

  it('counts a configured redirect of the real web app to an existing page', () => {
    expect(hasPage(app, '/dashboard/api-keys')).toBe(true);
    expect(hasPage(app, '/dashboard/agents/[id]/success')).toBe(true);
  });

  it('takes addresses from code spans, link targets and local URLs, and leaves out /api/ and fenced paths', () => {
    const md = [
      'Open `/device?user_code=X`, then [the SDK page](/dashboard/sdk) or `/auth/login`.',
      'See http://localhost:3000/dashboard/agents. and 127.0.0.1:3000/agents/x, not localhost:30001/z or -p 127.0.0.1:3000:3000.',
      'Not `/devices`, not `/dashboards`, not `/authx`, not http://localhost:3000/api/v1/agents.',
      '```bash',
      'echo /dashboard/in-a-fence `/dashboard/in-a-fence`',
      'curl http://localhost:3000/dashboard/fenced-url',
      '```',
    ].join('\n');
    const got = dashboardAddresses('x.md', md, { hosts: ['127.0.0.1', 'localhost'], ports: ['3000'] });
    expect(got.map((n) => `${n.line} ${n.address}`).sort()).toEqual(
      [
        '1 /auth/login',
        '1 /dashboard/sdk',
        '1 /device',
        '2 /agents/x',
        '2 /dashboard/agents',
        '6 /dashboard/fenced-url',
      ].sort(),
    );
  });
});
