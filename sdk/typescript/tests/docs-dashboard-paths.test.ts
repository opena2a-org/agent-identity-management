import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join, sep } from 'path';

/**
 * Every dashboard page path the README and the docs name has a page file in
 * the web app.
 *
 * tests/docs-dashboard-pages.test.ts and tests/examples-md-dashboard-pages.test.ts
 * hold the addresses on the web app's local address, and take a redirect for a
 * page. This test also reads the paths written after any other dashboard
 * address (https://aim.example.com/dashboard/..., <FRONTEND_URL>/auth/login),
 * and asks for the page file itself, so a document that still names a moved
 * page's old path is listed too.
 *
 * Documents: README.md, every Markdown file under docs/ (no folder is left
 * out), and sdk/<name>/README.md of each SDK.
 *
 * A dashboard page path begins with /dashboard or /auth, or is /device. It is
 * read, with its query string and fragment cut off, where it is
 *   - alone in an inline code span, or the target of a Markdown link, outside
 *     fenced blocks;
 *   - the path of a URL, anywhere in the file. The URL's origin is written out
 *     (https://host) or as a placeholder (<FRONTEND_URL>, ${FRONTEND_URL}).
 *     Every origin counts as the dashboard's but those NOT_THE_DASHBOARD names.
 * A path under /api begins with neither, so it is not read.
 *
 * Pages: a page.(tsx|ts|jsx|js) under apps/web/app serves the path of its
 * folders. A folder in square brackets matches any one segment ([...x] one or
 * more, [[...x]] any number), a folder in parentheses or a slot (@x) adds no
 * segment, and a private folder (_x) holds no page. Files are read as text; no
 * server is started.
 *
 * A path with no page file is a gap. KNOWN_GAPS lists today's; the documents
 * are not mended here. The test fails on a gap that is not listed and on an
 * entry that is no longer a gap.
 */

interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The path it names, query string and fragment cut off. */
  path: string;
  /** Why the path has no page file, in one line. */
  reason: string;
}

/** The dashboard paths with no page file today. Remove an entry when its document or the web app is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'docs/design/verification-without-the-dashboard.md',
    path: '/auth/refresh',
    reason: 'the API route /api/v1/auth/refresh written short; the web app has no such page',
  },
  {
    file: 'docs/guides/QUICK_DEPLOYMENT_REFERENCE.md',
    path: '/dashboard/settings',
    reason: 'the web app has no settings page; the document itself marks it 404',
  },
  {
    file: 'docs/releases/platform-v2.0.0.md',
    path: '/dashboard/admin/compliance',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/compliance',
  },
  {
    file: 'docs/releases/platform-v2.0.0.md',
    path: '/dashboard/api-keys',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/credentials',
  },
  {
    file: 'docs/releases/platform-v2.0.0.md',
    path: '/dashboard/sdk-tokens',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/credentials',
  },
  {
    file: 'docs/releases/platform-v2.0.0.md',
    path: '/dashboard/agents/:id/success',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/agents/:id',
  },
  {
    file: 'docs/ux/chart-contrast-2026-10-11.md',
    path: '/dashboard/admin/compliance',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/compliance',
  },
  {
    file: 'docs/ux/contrast-2026-10-05.md',
    path: '/dashboard/admin/compliance',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/compliance',
  },
  {
    file: 'docs/ux/contrast-2026-10-05.md',
    path: '/dashboard/api-keys',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/credentials',
  },
  {
    file: 'docs/ux/contrast-2026-10-05.md',
    path: '/dashboard/sdk-tokens',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/credentials',
  },
  {
    file: 'docs/ux/contrast-2026-10-05.md',
    path: '/dashboard/agents/[id]/success',
    reason: 'the page moved; apps/web/lib/redirects.ts sends this old path to /dashboard/agents/:id',
  },
];

/** Origins that are the API's, not the dashboard's. A path after one of them names no page. */
const NOT_THE_DASHBOARD: readonly RegExp[] = [
  // The API's port in the compose files.
  /^https?:\/\/(?:localhost|127\.0\.0\.1):8080$/,
  // A host named for the API, such as api.aim.opena2a.org.
  /^https?:\/\/api\./,
  // The value of `aim-sdk login --url`, the API's address, in the Python SDK's README.
  /^<url>$/,
];

const REPO_ROOT = join(__dirname, '..', '..', '..');

// --- The documents ---

/** The files under a folder of the repository, at any depth, relative to it, with forward slashes. */
function filesUnder(folder: string): string[] {
  return readdirSync(join(REPO_ROOT, folder), { recursive: true })
    .map((file) => String(file).split(sep).join('/'))
    .sort();
}

function documents(): string[] {
  const docs = filesUnder('docs').filter((f) => /\.(?:md|markdown|mdx)$/i.test(f));
  const sdks = readdirSync(join(REPO_ROOT, 'sdk')).sort().map((name) => `sdk/${name}/README.md`);
  return ['README.md', ...docs.map((f) => `docs/${f}`), ...sdks.filter((f) => existsSync(join(REPO_ROOT, f)))];
}

// --- The paths they name ---

interface Named {
  file: string;
  line: number;
  path: string;
}

/** The text with every line of a fenced block emptied, so that offsets still give the line. */
function withoutFences(markdown: string): string {
  let fence = '';
  return markdown
    .split('\n')
    .map((line) => {
      const marker = /^[\s>]*(`{3,}|~{3,})(.*)$/.exec(line);
      if (fence === '') {
        if (!marker || (marker[1][0] === '`' && marker[2].includes('`'))) return line;
        fence = marker[1];
      } else if (marker && marker[1].startsWith(fence) && marker[2].trim() === '') {
        fence = '';
      }
      return '';
    })
    .join('\n');
}

/** The dashboard page path of what is written, or null when it is not one. */
function pagePathOf(written: string): string | null {
  const path = written.replace(/[?#].*$/, '').replace(/[.,;:!]+$/, '').replace(/(?<=.)\/+$/, '');
  return /^\/(?:(?:dashboard|auth)(?:\/\S*)?|device)$/.test(path) ? path : null;
}

/** An inline code span: a run of backticks, no blank line, and a run of the same length. */
const CODE_SPAN = /(?<!`)(`+)(?!`)((?:(?!\n[ \t]*\n)[\s\S])*?)(?<!`)\1(?!`)/g;
const LINK_TARGET = /\]\(\s*<?(\/[^)\s>]*)/g;
const LINK_DEFINITION = /^ {0,3}\[[^\]\n]+\]:\s*<?(\/[^\s>]*)/gm;
/** An origin, written out or as a placeholder, and the path after it, whose segments can be <id> or [id]. */
const URL_PATH =
  /(https?:\/\/[^\s/`"'()|\\]+|<[A-Za-z][\w -]*>|\$\{\w+\}|\$\w+)((?:\/(?:<[\w -]+>|\[[\w.]+\]|[^\s/`"'()[\]<>|\\,*])*)+)/g;

function pathsIn(file: string, markdown: string): Named[] {
  const found: Named[] = [];
  const add = (text: string, offset: number, written: string) => {
    const path = pagePathOf(written.trim());
    if (path !== null) found.push({ file, line: text.slice(0, offset).split('\n').length, path });
  };
  const prose = withoutFences(markdown);
  for (const m of prose.matchAll(CODE_SPAN)) add(prose, m.index ?? 0, m[2]);
  for (const m of prose.matchAll(LINK_TARGET)) add(prose, m.index ?? 0, m[1]);
  for (const m of prose.matchAll(LINK_DEFINITION)) add(prose, m.index ?? 0, m[1]);
  for (const m of markdown.matchAll(URL_PATH)) {
    if (!NOT_THE_DASHBOARD.some((origin) => origin.test(m[1]))) add(markdown, m.index ?? 0, m[2]);
  }
  return found;
}

// --- The pages ---

/** What each page file serves, as a pattern for a whole path; files are relative to the app folder. */
function pagePatterns(files: string[]): RegExp[] {
  return files
    .filter((f) => /(?:^|\/)page\.(?:tsx|ts|jsx|js)$/.test(f))
    .map((f) => f.split('/').slice(0, -1))
    .filter((folders) => !folders.some((name) => name.startsWith('_')))
    .map((folders) => {
      const segments = folders
        .filter((name) => !/^\(.*\)$/.test(name) && !name.startsWith('@'))
        .map((name) => {
          if (/^\[\[\.\.\..+\]\]$/.test(name)) return '(?:/.+)?';
          if (/^\[\.\.\..+\]$/.test(name)) return '/.+';
          if (/^\[.+\]$/.test(name)) return '/[^/]+';
          return `/${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`;
        });
      return new RegExp(`^${segments.join('') || '/'}$`);
    });
}

const hasPage = (pages: RegExp[], path: string) => pages.some((page) => page.test(path));

// --- The comparison ---

const keyOf = (x: { file: string; path: string }) => `${x.file} ${x.path}`;

function compare(pages: RegExp[], named: Named[], gaps: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const missing = named.filter((n) => !hasPage(pages, n.path));
  const listed = new Set(gaps.map(keyOf));
  const open = new Set(missing.map(keyOf));
  return {
    unlisted: missing.filter((n) => !listed.has(keyOf(n))).map((n) => `${n.file}:${n.line} ${n.path}`),
    stale: gaps.map(keyOf).filter((key) => !open.has(key)),
  };
}

describe('dashboard page paths in the README, the docs and the SDK READMEs', () => {
  const files = documents();
  const named = files.flatMap((f) => pathsIn(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const pages = pagePatterns(filesUnder('apps/web/app'));

  it('reads the documents and the pages it is meant to', () => {
    expect(files).toEqual(
      expect.arrayContaining([
        'README.md',
        'docs/quick-start.md',
        'sdk/java/README.md',
        'sdk/python/README.md',
        'sdk/typescript/README.md',
      ]),
    );
    const keys = named.map(keyOf);
    expect(keys).toContain('README.md /device');
    expect(keys).toContain('docs/quick-start.md /dashboard/sdk');
    expect(keys).toContain('docs/API.md /dashboard/admin/alerts');
    expect(keys).toContain('sdk/typescript/README.md /dashboard/agents/550e8400-e29b-41d4-a716-446655440000');
    for (const path of ['/device', '/auth/login', '/dashboard', '/dashboard/credentials', '/dashboard/agents/any-id']) {
      expect(hasPage(pages, path), path).toBe(true);
    }
  });

  it('has a page file for every path, apart from the listed gaps', () => {
    expect(compare(pages, named, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one, and none twice', () => {
    expect(compare(pages, named, KNOWN_GAPS).stale).toEqual([]);
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
  });

  it('reports an unlisted gap with its line, and a listed one that has a page', () => {
    const made: Named[] = [
      { file: 'x.md', line: 3, path: '/dashboard/no-such-page' },
      { file: 'x.md', line: 4, path: '/dashboard/sdk' },
    ];
    expect(compare(pages, made, [{ file: 'x.md', path: '/dashboard/sdk', reason: 'listed' }])).toEqual({
      unlisted: ['x.md:3 /dashboard/no-such-page'],
      stale: ['x.md /dashboard/sdk'],
    });
  });

  it('reads paths alone in backticks, link targets and dashboard URLs, and nothing else', () => {
    const markdown = [
      'Open `/device?user_code=X`, [SDK](/dashboard/sdk#top) or `/auth/login`; a span `over two',
      'lines` and `/dashboard/after`.',
      'See <https://aim.example.com/dashboard/a>, https://aim.example.com/dashboard/b. "u\\nhttps://aim.example.com/dashboard/c"',
      '`<FRONTEND_URL>/auth/d?organization=<id>` and `<dashboardUrl>/dashboard/agents/<agentId>` and ${WEB}/dashboard/e/',
      'Not `POST /auth/no`, `/devices`, `/device/no`, `/authx`, `/dashboards`, /dashboard/no, `/api/v1/auth/no`,',
      'https://aim.example.com/api/v1/auth/no, http://localhost:8080/auth/no, `<url>/auth/no`, `~/.opena2a/auth.json`.',
      '```bash',
      'echo `/dashboard/no`',
      'curl http://localhost:3000/dashboard/fenced',
      '```',
      '[def]: /dashboard/def',
    ].join('\n');
    expect(
      pathsIn('x.md', markdown)
        .sort((a, b) => a.line - b.line || (a.path < b.path ? -1 : 1))
        .map((n) => `${n.line} ${n.path}`),
    ).toEqual([
      '1 /auth/login',
      '1 /dashboard/sdk',
      '1 /device',
      '2 /dashboard/after',
      '3 /dashboard/a',
      '3 /dashboard/b',
      '3 /dashboard/c',
      '4 /auth/d',
      '4 /dashboard/agents/<agentId>',
      '4 /dashboard/e',
      '9 /dashboard/fenced',
      '11 /dashboard/def',
    ]);
  });

  it('matches bracketed folders to segments and leaves parenthesised ones out', () => {
    const made = pagePatterns([
      'page.tsx',
      'dashboard/(admin)/users/page.tsx',
      'dashboard/agents/[id]/page.tsx',
      'dashboard/files/[...path]/page.tsx',
      'dashboard/help/[[...topic]]/page.tsx',
      'dashboard/_parts/page.tsx',
      'dashboard/sdk/page.test.tsx',
      'auth/callback/route.ts',
    ]);
    const served = ['/', '/dashboard/users', '/dashboard/agents/7', '/dashboard/files/a/b', '/dashboard/help', '/dashboard/help/a'];
    const missing = ['/dashboard', '/dashboard/(admin)/users', '/dashboard/admin/users', '/dashboard/agents', '/dashboard/agents/7/x'];
    missing.push('/dashboard/files', '/dashboard/_parts', '/dashboard/sdk', '/auth/callback');
    expect(served.filter((path) => !hasPage(made, path))).toEqual([]);
    expect(missing.filter((path) => hasPage(made, path))).toEqual([]);
  });
});
