import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { basename, join, posix, relative } from 'path';

/**
 * Every environment variable the Markdown beyond the README and the docs tells
 * a reader to set is one that something in the repository reads.
 *
 * tests/docs-env-vars.test.ts holds this for the env example files, README.md
 * and docs/. The Markdown under examples/, sdk/ and infrastructure/ (and the
 * rest of the set tests/markdown-links-beyond-docs.test.ts walks) also tells
 * readers to set variables: to deploy the server, to point an SDK at it, to run
 * an example. A misspelt or retired name there fails silently.
 *
 * The files: every tracked Markdown file but those tests/docs-links.test.ts
 * reads (README.md, docs/, sdk/<name>/README.md), node_modules, build output
 * and each CHANGELOG.md, exactly as tests/markdown-links-beyond-docs.test.ts
 * chooses them.
 *
 * A setting, as tests/docs-env-vars.test.ts recognises one:
 *   - inside a fenced code block, a line `NAME=value` (with or without
 *     `export `) and each `-e NAME=` of a docker command;
 *   - outside code blocks, a code span that is exactly one upper-case name
 *     with at least one underscore;
 * and, for the compose snippets these files carry, an entry of an
 * `environment:` block inside a fenced code block (`- NAME=value` or
 * `NAME: value`).
 *
 * Read, as tests/docs-env-vars.test.ts decides it: the name appears as a whole
 * word in a file that is neither Markdown nor an env file, under apps/, sdk/,
 * infrastructure/ or scripts/, or in a compose file at the repository's root;
 * this file left out, folders of installed or built files not searched. One
 * addition: for a Markdown file under examples/<name>/ the files of that
 * example's folder are searched too (all of examples/ for a file directly in
 * examples/), and for one under sdk/<name>/ the files of that SDK's folder,
 * since an example's own program may be the reader.
 *
 * Both tests export nothing (and importing a test file would run its tests a
 * second time), so the walk and the reading are repeated here.
 *
 * KNOWN_GAPS lists today's gaps: a name nothing reads is a failure unless
 * listed; a listed name that is now read, or no longer named in its file, is a
 * failure, so the list stays true. The Markdown is not mended here.
 */

interface Gap {
  /** The Markdown file that names the variable. */
  file: string;
  name: string;
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  { file: 'infrastructure/README.md', name: 'CORS_ORIGINS', reason: 'the backend reads its CORS origins from ALLOWED_ORIGINS; nothing reads CORS_ORIGINS' },
  { file: 'infrastructure/README.md', name: 'NEXT_PUBLIC_ENVIRONMENT', reason: 'documented as a frontend setting, but no code, script or compose file reads it' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const THIS_FILE = relative(REPO_ROOT, __filename).split('\\').join('/');

// The walk of tests/markdown-links-beyond-docs.test.ts.

/** True for a file tests/docs-links.test.ts reads: the root README, everything under docs/, each SDK's README. */
function readByDocsLinksTest(path: string): boolean {
  return (
    path === 'README.md' ||
    (path.startsWith('docs/') && /\.md$/i.test(path)) ||
    /^sdk\/[^/]+\/README\.md$/.test(path)
  );
}

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

/** The tracked Markdown files this test reads, from the paths git lists. */
function documentsAmong(paths: readonly string[]): string[] {
  return paths
    .filter(
      (p) =>
        /\.(md|markdown|mdx)$/i.test(p) &&
        !readByDocsLinksTest(p) &&
        !LEFT_OUT_DIR.test(p) &&
        posix.basename(p) !== 'CHANGELOG.md',
    )
    .sort();
}

function gitFiles(args: string[]): string[] {
  return execFileSync('git', ['ls-files', '-z', ...args], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
}

// The reading of tests/docs-env-vars.test.ts.

const LEFT_OUT = new Set([
  'node_modules', 'dist', 'build', 'out', '.next', 'coverage', 'vendor',
  '.venv', 'venv', 'env', '__pycache__', 'target', '.git', '.turbo', 'site-packages',
]);
const SEARCH_DIRS = ['apps/', 'sdk/', 'infrastructure/', 'scripts/'];
const MAX_BYTES = 2_000_000;

function leftOut(file: string): boolean {
  return file.split('/').some((s) => LEFT_OUT.has(s));
}

function isMarkdown(file: string): boolean {
  return /\.(md|mdx|markdown)$/i.test(file);
}

function isEnvFile(file: string): boolean {
  const b = basename(file);
  return b === '.env' || b.startsWith('.env.') || b.endsWith('.env') || /\.env\.[\w.-]+$/.test(b);
}

function readText(file: string): string | null {
  const p = join(REPO_ROOT, file);
  try {
    if (statSync(p).size > MAX_BYTES) return null;
    const text = readFileSync(p, 'utf8');
    return text.includes('\0') ? null : text;
  } catch {
    return null;
  }
}

const NAME = '[A-Za-z_][A-Za-z0-9_]*';
const UPPER = /^[A-Z][A-Z0-9_]*$/;

/** The names a Markdown file tells a reader to set. */
function markdownNames(text: string): string[] {
  const names: string[] = [];
  let fence: string | null = null;
  // Indent of the `environment:` key of a compose snippet while inside its block.
  let envIndent: number | null = null;
  for (const line of text.split(/\r?\n/)) {
    const f = /^\s*(```+|~~~+)/.exec(line);
    if (f) {
      if (fence === null) fence = f[1][0];
      else if (f[1][0] === fence) fence = null;
      envIndent = null;
      continue;
    }
    if (fence !== null) {
      const m = new RegExp(`^\\s*(?:export\\s+)?(${NAME})=`).exec(line);
      if (m && UPPER.test(m[1])) names.push(m[1]);
      for (const e of line.matchAll(new RegExp(`(?:^|\\s)-e\\s+["']?(${NAME})=`, 'g'))) {
        if (UPPER.test(e[1])) names.push(e[1]);
      }
      if (line.trim() === '') continue;
      const indent = /^\s*/.exec(line)![0].length;
      if (envIndent !== null) {
        if (indent <= envIndent) {
          envIndent = null;
        } else {
          const entry = new RegExp(`^\\s*(?:-\\s+["']?(${NAME})=|["']?(${NAME})["']?\\s*:)`).exec(line);
          const n = entry ? (entry[1] ?? entry[2]) : undefined;
          if (n && UPPER.test(n)) names.push(n);
          continue;
        }
      }
      if (/^\s*environment\s*:\s*$/.test(line)) envIndent = indent;
    } else {
      for (const c of line.matchAll(/`([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)`/g)) names.push(c[1]);
    }
  }
  return names;
}

/** name -> Markdown files that name it. */
function collectNames(documents: readonly string[], read: (file: string) => string | null): Map<string, Set<string>> {
  const found = new Map<string, Set<string>>();
  for (const f of documents) {
    const t = read(f);
    if (!t) continue;
    for (const n of markdownNames(t)) {
      if (!found.has(n)) found.set(n, new Set());
      found.get(n)!.add(f);
    }
  }
  return found;
}

/** True for a file whose words can read a variable at all. */
function canRead(file: string): boolean {
  return file !== THIS_FILE && !leftOut(file) && !isMarkdown(file) && !isEnvFile(file);
}

function addWords(words: Set<string>, file: string): void {
  const t = readText(file);
  if (t) for (const w of t.match(/[A-Za-z0-9_]+/g) ?? []) words.add(w);
}

/** Every whole word of every file the landed test searches. */
function readerWords(files: readonly string[]): Set<string> {
  const words = new Set<string>();
  for (const f of files) {
    if (!canRead(f)) continue;
    const inDirs = SEARCH_DIRS.some((d) => f.startsWith(d));
    const rootCompose = !f.includes('/') && /^(docker-)?compose.*\.ya?ml$/.test(f);
    if (inDirs || rootCompose) addWords(words, f);
  }
  return words;
}

/** The folder of the example or SDK a Markdown file belongs to, or null for one of neither. */
function ownFolder(doc: string): string | null {
  const parts = doc.split('/');
  if (parts[0] === 'examples') return parts.length > 2 ? `examples/${parts[1]}/` : 'examples/';
  if (parts[0] === 'sdk' && parts.length > 2) return `sdk/${parts[1]}/`;
  return null;
}

/** The checker: `file name` for each name, of those `named`, that nothing reads. */
function gapsOf(
  named: Map<string, Set<string>>,
  words: Set<string>,
  folderWords: (folder: string) => Set<string>,
): string[] {
  const gaps: string[] = [];
  for (const [name, where] of named) {
    if (words.has(name)) continue;
    for (const f of where) {
      const folder = ownFolder(f);
      if (folder && folderWords(folder).has(name)) continue;
      gaps.push(key(f, name));
    }
  }
  return gaps.sort();
}

const key = (file: string, name: string) => `${file} ${name}`;

const files = gitFiles(['--cached', '--others', '--exclude-standard']).filter((f) => existsSync(join(REPO_ROOT, f)));
const documents = documentsAmong(gitFiles(['--cached']));
const named = collectNames(documents, readText);
const words = readerWords(files);
const folderCache = new Map<string, Set<string>>();
function folderWords(folder: string): Set<string> {
  let w = folderCache.get(folder);
  if (!w) {
    w = new Set();
    for (const f of files) if (f.startsWith(folder) && canRead(f)) addWords(w, f);
    folderCache.set(folder, w);
  }
  return w;
}
const gaps = gapsOf(named, words, folderWords);

describe('settings the Markdown beyond the README and docs tells a reader to set', () => {
  it('finds settings in the walked Markdown', () => {
    expect(documents).toContain('examples/README.md');
    expect(documents).toContain('infrastructure/DEPLOYMENT.md');
    expect(named.size, 'no setting found in the walked Markdown').toBeGreaterThan(0);
  });

  it('a made-up setting is reported as a gap', () => {
    const made = ['AIM_NO_SUCH_SETTING', 'FOR_THIS_TEST'].join('_');
    const doc = 'examples/goal-check/README.md';
    const text = ['```bash', `export ${made}=1`, 'export PATH_NOT_A_GAP_X=1', '```'].join('\n');
    const found = collectNames([doc], () => text);
    expect([...found.keys()].sort()).toEqual([made, 'PATH_NOT_A_GAP_X']);
    expect(gapsOf(found, new Set(['PATH_NOT_A_GAP_X']), folderWords)).toEqual([key(doc, made)]);
    expect(words.has(made)).toBe(false);
  });

  it('recognises a setting in a shell line, a docker -e flag, a compose environment entry and a code span', () => {
    const text = [
      'Set `PROSE_NAME_X` first.',
      '```bash',
      'export EXPORTED_X=1',
      'PLAIN_X=2 ./run',
      'docker run -e DOCKER_FLAG_X=3 image',
      '```',
      '```yaml',
      'services:',
      '  app:',
      '    environment:',
      '      - LIST_ENTRY_X=4',
      '      MAP_ENTRY_X: "5"',
      '    ports:',
      '      - "8080:8080"',
      '```',
    ].join('\n');
    expect(markdownNames(text).sort()).toEqual(
      ['DOCKER_FLAG_X', 'EXPORTED_X', 'LIST_ENTRY_X', 'MAP_ENTRY_X', 'PLAIN_X', 'PROSE_NAME_X'].sort(),
    );
  });

  it('has no setting that nothing reads beyond KNOWN_GAPS', () => {
    const listed = new Set(KNOWN_GAPS.map((g) => key(g.file, g.name)));
    const missing = gaps.filter((g) => !listed.has(g));
    expect(missing, 'read by nothing: mend the Markdown or list it in KNOWN_GAPS').toEqual([]);
  });

  it('lists in KNOWN_GAPS only settings still named and still read by nothing', () => {
    const current = new Set(gaps);
    const stale = KNOWN_GAPS.map((g) => key(g.file, g.name)).filter((k) => !current.has(k));
    expect(stale, 'these are read now or no longer named there: remove them from KNOWN_GAPS').toEqual([]);
  });

  it('gives every listed gap a one-line reason', () => {
    for (const g of KNOWN_GAPS) {
      expect(g.reason.trim().length, key(g.file, g.name)).toBeGreaterThan(0);
      expect(g.reason.includes('\n'), key(g.file, g.name)).toBe(false);
    }
  });
});
