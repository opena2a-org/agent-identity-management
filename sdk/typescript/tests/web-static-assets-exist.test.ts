import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, resolve } from 'path';

/**
 * Every static file the web app's own code refers to by a root-absolute path
 * is a file the web app ships.
 *
 * tests/web-app-internal-links.test.ts holds that the pages a user is sent to
 * exist; nothing held that the files those pages load exist. A string path to
 * an image, icon or manifest is not checked by the web app's lint, tests or
 * build, so a missing file shows up only as a broken image in the dashboard.
 * This test reads files under apps/web as text only; it never imports, builds
 * or runs the app.
 *
 * REFERENCES. In every text file under apps/web (node_modules, build output,
 * lockfiles and apps/web/public itself are not read), each string literal,
 * template or url(...) argument that is a root-absolute path ending in a
 * static file extension (STATIC_EXT). That covers src and href attributes,
 * image components, metadata icons, manifest entries and url(...) in style
 * sheets. A query string or fragment is cut off. "//host" addresses and full
 * URLs are not root-absolute and are left out; API and page routes carry no
 * file extension and are left out by the extension rule.
 *
 * PRESENT. A reference is present when it is
 *   - a file at that path under apps/web/public, or
 *   - a file the app router serves by its own file convention (icon*,
 *     apple-icon*, favicon.ico, opengraph-image*, twitter-image*, manifest,
 *     robots, sitemap under apps/web/app), or by a route handler whose folder
 *     name carries the extension, or
 *   - the source of a rewrite in apps/web/next.config.ts (the backend serves
 *     it through the dashboard origin).
 *
 * DYNAMIC. A template whose path holds `${...}`, or a "/..." literal joined
 * with "+" to a literal that ends in a static extension, cannot be resolved
 * statically. Each is counted and must be named in DYNAMIC_REFERENCES, so
 * none passes in silence.
 *
 * KNOWN_GAPS lists the references to files that do not exist today, and
 * NOT_ASSETS the root-absolute strings that are not paths the browser loads.
 * The test fails when a new gap or exception appears, and when a listed entry
 * is stale (the file now exists or the reference is gone).
 */

const repoRoot = resolve(__dirname, '..', '..', '..');
const webRoot = join(repoRoot, 'apps', 'web');
const appRoot = join(webRoot, 'app');
const publicRoot = join(webRoot, 'public');
const nextConfig = join(webRoot, 'next.config.ts');

const SKIP_DIRS = new Set([
  'node_modules',
  '.next',
  'out',
  'build',
  'dist',
  'coverage',
  '.turbo',
  '.vercel',
  'playwright-report',
  'test-results',
  'blob-report',
]);
const TEXT_FILE = /\.(tsx?|jsx?|mjs|cjs|css|scss|sass|less|json|webmanifest|html|md|mdx|ya?ml)$/;
const LOCKFILES = new Set(['package-lock.json', 'pnpm-lock.yaml', 'yarn.lock']);

const STATIC_EXT = [
  'svg', 'png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'ico', 'bmp',
  'webmanifest', 'json', 'txt', 'xml', 'woff', 'woff2', 'ttf', 'otf', 'eot',
  'pdf', 'mp4', 'webm', 'mp3', 'wav', 'csv', 'zip',
];
const EXT = `(?:${STATIC_EXT.join('|')})`;

function walk(dir: string, skip: (full: string, name: string) => boolean): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (skip(full, name)) continue;
    if (statSync(full).isDirectory()) out.push(...walk(full, skip));
    else out.push(full);
  }
  return out;
}

const toPosix = (p: string) => p.split('\\').join('/');

interface Reference {
  file: string; // repository-relative
  path: string; // as compared: query string and fragment cut off
}

interface DynamicReference {
  file: string;
  expression: string; // as written
}

// A root-absolute path in quotes, a template or url(...), ending in a static
// extension, optionally followed by a query string or fragment, then the
// closing delimiter. The character before the "/" is the opening delimiter,
// so "//host", "https://..." and "${base}/x.png" are not matched.
const STATIC_PATH = new RegExp(
  String.raw`(["'\x60(])(\/(?!\/)[^\s"'\x60()?#$]*\.${EXT})(?:[?#][^\s"'\x60()]*)?(?=["'\x60)])`,
  'gi',
);
// A template whose path part holds a placeholder and ends in a static extension.
const DYNAMIC_TEMPLATE = new RegExp(
  String.raw`\x60(\/(?!\/)[^\s\x60]*\$\{[^\x60]*?\.${EXT})(?:[?#][^\s\x60]*)?\x60`,
  'gi',
);
// "/dir/" + name + ".png"
const DYNAMIC_CONCAT = new RegExp(
  String.raw`(["'])(\/(?!\/)[^"'\n]*)\1\s*\+[^;\n]*?(["'\x60])[^"'\x60\n]*\.${EXT}\3`,
  'gi',
);

function scanText(file: string, text: string): { refs: Reference[]; dynamic: DynamicReference[] } {
  const refs: Reference[] = [];
  const dynamic: DynamicReference[] = [];
  for (const m of text.matchAll(STATIC_PATH)) refs.push({ file, path: m[2] });
  for (const m of text.matchAll(DYNAMIC_TEMPLATE)) dynamic.push({ file, expression: m[0] });
  for (const m of text.matchAll(DYNAMIC_CONCAT)) dynamic.push({ file, expression: m[0] });
  return { refs, dynamic };
}

function collectReferences(): { refs: Reference[]; dynamic: DynamicReference[]; filesRead: number } {
  const files = walk(webRoot, (full, name) => {
    if (full === publicRoot) return true;
    if (SKIP_DIRS.has(name)) return true;
    if (LOCKFILES.has(name)) return true;
    return false;
  }).filter((f) => TEXT_FILE.test(f));
  const refs: Reference[] = [];
  const dynamic: DynamicReference[] = [];
  for (const full of files) {
    const scanned = scanText(toPosix(relative(repoRoot, full)), readFileSync(full, 'utf8'));
    refs.push(...scanned.refs);
    dynamic.push(...scanned.dynamic);
  }
  return { refs, dynamic, filesRead: files.length };
}

/** The URL paths of the files under apps/web/public. */
function collectPublicFiles(): Set<string> {
  return new Set(walk(publicRoot, () => false).map((f) => '/' + toPosix(relative(publicRoot, f))));
}

/**
 * The URL path the app router serves for a file under apps/web/app by its
 * file convention, or null. Route groups "(x)" and parallel slots "@x" drop
 * out of the path; private folders "_x" and dynamic segments are not served
 * at a fixed path.
 */
function conventionPath(relToApp: string): string | null {
  const parts = toPosix(relToApp).split('/');
  const name = parts.pop() as string;
  if (parts.some((s) => s.startsWith('_') || /^\[.*\]$/.test(s))) return null;
  const dirs = parts.filter((s) => !/^\(.*\)$/.test(s) && !s.startsWith('@'));
  const at = (file: string) => '/' + [...dirs, file].join('/');
  const atRoot = dirs.length === 0;

  if (/^(?:icon|apple-icon)\d*\.(?:ico|jpe?g|png|svg)$/i.test(name)) return at(name);
  if (/^(?:opengraph-image|twitter-image)\d*\.(?:jpe?g|png|gif)$/i.test(name)) return at(name);
  if (atRoot && name === 'favicon.ico') return at(name);
  if (atRoot && /^manifest\.(?:json|webmanifest)$/.test(name)) return at(name);
  if (atRoot && /^manifest\.(?:ts|js)$/.test(name)) return at('manifest.webmanifest');
  if (atRoot && name === 'robots.txt') return at(name);
  if (atRoot && /^robots\.(?:ts|js)$/.test(name)) return at('robots.txt');
  if (name === 'sitemap.xml') return at(name);
  if (/^sitemap\.(?:ts|js)$/.test(name)) return at('sitemap.xml');
  // A route handler in a folder such as "feed.xml" serves "/feed.xml".
  if (/^route\.(?:tsx?|jsx?)$/.test(name) && dirs.length > 0 && new RegExp(`\\.${EXT}$`, 'i').test(dirs[dirs.length - 1])) {
    return '/' + dirs.join('/');
  }
  return null;
}

function collectConventionFiles(): Set<string> {
  const served = new Set<string>();
  for (const f of walk(appRoot, (_full, name) => SKIP_DIRS.has(name))) {
    const p = conventionPath(relative(appRoot, f));
    if (p) served.add(p);
  }
  return served;
}

/** The fixed sources of the rewrites in next.config.ts. */
function collectRewriteSources(): Set<string> {
  const text = readFileSync(nextConfig, 'utf8');
  const sources = new Set<string>();
  for (const m of text.matchAll(/\bsource\s*:\s*(["'\x60])(\/[^"'\x60]*)\1/g)) {
    if (!/[:*()]/.test(m[2])) sources.add(m[2]);
  }
  return sources;
}

interface Gap {
  file: string;
  path: string;
  reason: string;
}

// References to files that do not exist today. Several of the files are held
// by open tasks, so each gap is listed here, not mended.
const KNOWN_GAPS: Gap[] = [
  {
    file: 'apps/web/app/layout.tsx',
    path: '/icon.svg',
    reason:
      'metadata.icons (icon, shortcut, apple) names /icon.svg, but there is no apps/web/public/icon.svg or apps/web/app/icon.svg; the app router serves apps/web/app/icon.png at /icon.png.',
  },
];

// Root-absolute strings with a static extension that are not paths the
// browser loads from the web app.
const NOT_ASSETS: Gap[] = [
  {
    file: 'apps/web/components/agents/detect-mcp-servers-dialog.test.tsx',
    path: '/etc/mcp/servers.json',
    reason: 'a file path on the user machine in a test fixture of the MCP server detection dialog, not a URL.',
  },
];

// Paths built at run time, which cannot be resolved statically. None today.
const DYNAMIC_REFERENCES: DynamicReference[] = [];

const { refs, dynamic, filesRead } = collectReferences();
const publicFiles = collectPublicFiles();
const conventionFiles = collectConventionFiles();
const rewriteSources = collectRewriteSources();

function present(path: string): boolean {
  return publicFiles.has(path) || conventionFiles.has(path) || rewriteSources.has(path);
}

const key = (r: { file: string; path: string }) => `${r.file} ${r.path}`;
const notAssetKeys = NOT_ASSETS.map(key);
const assetRefs = refs.filter((r) => !notAssetKeys.includes(key(r)));
const missingKeys = [...new Set(assetRefs.filter((r) => !present(r.path)).map(key))].sort();
const gapKeys = KNOWN_GAPS.map(key);
const refKeys = new Set(refs.map(key));
const dynamicKeys = [...new Set(dynamic.map((d) => `${d.file} ${d.expression}`))].sort();
const listedDynamicKeys = DYNAMIC_REFERENCES.map((d) => `${d.file} ${d.expression}`);

describe('web app static assets exist', () => {
  it('finds the references and the public files (an empty scan cannot pass)', () => {
    expect(filesRead).toBeGreaterThanOrEqual(100);
    expect(publicFiles.size).toBeGreaterThan(0);
    expect(publicFiles.has('/aim-mark.png')).toBe(true);
    expect(conventionFiles.has('/icon.png')).toBe(true);
    expect(rewriteSources.size).toBeGreaterThan(0);
    expect(refs.length).toBeGreaterThan(0);
    expect(refs).toContainEqual({ file: 'apps/web/components/sidebar.tsx', path: '/aim-mark.png' });

    const byPublicFile = [...publicFiles]
      .sort()
      .map((p) => {
        const users = [...new Set(assetRefs.filter((r) => r.path === p).map((r) => r.file))];
        return `  ${p}: ${users.length ? users.join(', ') : '(no reference in apps/web)'}`;
      });
    console.info(
      [
        `web static assets: ${assetRefs.length} references in ${filesRead} files, ` +
          `${publicFiles.size} public files, ${conventionFiles.size} app router files, ` +
          `${dynamic.length} references built at run time, ${missingKeys.length} missing`,
        'apps/web/public files and the code that refers to them:',
        ...byPublicFile,
      ].join('\n'),
    );
  });

  it('reads static paths, url(...), query strings and run-time paths the way the browser sees them', () => {
    const sample = [
      `<img src="/a/logo.svg" />`,
      `icons: { icon: '/icon.png?v=2' }`,
      `.bg { background: url(/grid.svg) } .x { background: url("/font.woff2#x") }`,
      `const t = \`/static/b.png\`;`,
      `fetch('/api/v1/agents'); href="/dashboard"; src="//cdn.example.com/c.png"; src="https://x.io/d.png"`,
      `const e = \`\${base}/e.png\`;`,
      `const f = \`/logos/\${name}.svg\`; const g = "/img/" + name + ".png";`,
    ].join('\n');
    const { refs: r, dynamic: d } = scanText('sample', sample);
    expect(r.map((x) => x.path)).toEqual(['/a/logo.svg', '/icon.png', '/grid.svg', '/font.woff2', '/static/b.png']);
    expect(d.map((x) => x.expression)).toEqual(['`/logos/${name}.svg`', '"/img/" + name + ".png"']);
  });

  it('maps the app router file conventions to the paths it serves', () => {
    expect(conventionPath('icon.png')).toBe('/icon.png');
    expect(conventionPath('favicon.ico')).toBe('/favicon.ico');
    expect(conventionPath('(marketing)/apple-icon1.png')).toBe('/apple-icon1.png');
    expect(conventionPath('dashboard/opengraph-image.jpg')).toBe('/dashboard/opengraph-image.jpg');
    expect(conventionPath('manifest.ts')).toBe('/manifest.webmanifest');
    expect(conventionPath('robots.ts')).toBe('/robots.txt');
    expect(conventionPath('feed.xml/route.ts')).toBe('/feed.xml');
    expect(conventionPath('login/route.ts')).toBeNull();
    expect(conventionPath('dashboard/favicon.ico')).toBeNull();
    expect(conventionPath('_parts/icon.png')).toBeNull();
    expect(conventionPath('globals.css')).toBeNull();
  });

  it('refers only to files the web app ships, apart from the listed gaps', () => {
    const unlisted = missingKeys.filter((k) => !gapKeys.includes(k));
    expect(unlisted, `referenced static files that do not exist:\n${unlisted.join('\n')}`).toEqual([]);
  });

  it('lists only gaps that still exist', () => {
    const stale = gapKeys.filter((k) => !missingKeys.includes(k));
    expect(stale, `listed gaps whose file now exists or whose reference is gone:\n${stale.join('\n')}`).toEqual([]);
  });

  it('lists only exceptions that are still referenced', () => {
    const stale = notAssetKeys.filter((k) => !refKeys.has(k));
    expect(stale, `listed exceptions whose reference is gone:\n${stale.join('\n')}`).toEqual([]);
  });

  it('names every path built at run time, and only those', () => {
    const unlisted = dynamicKeys.filter((k) => !listedDynamicKeys.includes(k));
    const stale = listedDynamicKeys.filter((k) => !dynamicKeys.includes(k));
    expect(unlisted, `static paths built at run time, not resolved:\n${unlisted.join('\n')}`).toEqual([]);
    expect(stale, `listed run-time paths that are gone:\n${stale.join('\n')}`).toEqual([]);
  });

  it('gives every listed entry a reason', () => {
    for (const g of [...KNOWN_GAPS, ...NOT_ASSETS]) expect(g.reason.trim().length).toBeGreaterThan(10);
  });
});
