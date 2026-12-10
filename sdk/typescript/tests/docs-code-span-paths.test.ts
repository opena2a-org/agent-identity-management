import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every repository path the README and the docs name in a command or a code span exists.
 *
 * docs-links.test.ts and markdown-links-beyond-docs.test.ts hold the Markdown
 * links of the README, the docs, the examples and the SDK pages. Neither looks
 * at the paths a page names inside code: a script the reader is told to run
 * (`./scripts/quickstart.sh`), a source file the reader is told to open
 * (`apps/backend/cmd/server/main.go`). A reader who follows such a path to a
 * file that was moved or removed is stuck with no hint.
 *
 * Read: README.md at the repository's root and every .md file under docs/,
 * save the folders in EXCLUDED_FOLDERS. Inside fenced code blocks and inline
 * code spans, each token is judged when
 *
 *   1. it holds a slash and its first segment is a folder git tracks at the
 *      repository's root (read from git at test time), or
 *   2. it starts with ./ .
 *
 * A ./ token is resolved against the folder of the nearest earlier
 * `cd <folder>` in the same block (or the same code span), otherwise against
 * the root. A `cd` folder that starts with a root folder (`cd apps/backend`)
 * is read from the root, any other from the folder before it (`cd ..`). A
 * `cd` into the clone itself (`cd agent-identity-management`) leads back to
 * the root; a `cd` that leaves the repository (`cd ~`, `cd /tmp`, a
 * placeholder) leaves the ./ tokens after it unjudged, since they no longer
 * name a repository path. A token of kind 1 written after a `cd` passes when
 * it exists from the root or from that folder. Before judging, trailing
 * punctuation, a :line suffix and a #anchor are stripped. URLs are skipped,
 * and so is every token that is a pattern or a placeholder (it holds <, >, *,
 * {, $ or ...), and the value of a Kubernetes `apiVersion:` (apps/v1), which
 * is an API group.
 *
 * A judged token passes when a file or folder of that name exists in the
 * repository: git tracks it, or it is an untracked file git does not ignore,
 * or a folder holding one. Its letter case is compared as git and GitHub
 * compare it.
 *
 * KNOWN_GAPS lists the paths that were missing when this test was added, each
 * with the page that names it. The test fails on a missing path not on that
 * list, and on an entry that is no longer missing, so the list only shrinks.
 * NOT_TRACKED lists the paths that are right to name though git does not track
 * them (made at run time or by a build); they are never gaps.
 */

/** Folders under docs/ this test does not read, each with its reason. */
const EXCLUDED_FOLDERS: ReadonlyArray<{ folder: string; reason: string }> = [
  {
    folder: 'docs/releases/',
    reason: 'release notes record a release as it shipped; the paths they name are history, not instructions',
  },
];

/**
 * The paths that do not exist today, written `<page>: <path>`, with the path
 * resolved from the repository's root. Remove an entry when its page or the
 * repository is mended.
 */
const KNOWN_GAPS: readonly string[] = [
  // No file of that name is anywhere in the repository.
  'docs/DEMO_SCRIPT_ECHOLEAK.md: sdk/python/capability_demo_agent.py',
  // The design page names the files its build-order steps are to add; each entry goes when its step lands.
  'docs/design/extension-points.md: apps/backend/cmd/server/extensions.go',
  'docs/design/extension-points.md: apps/backend/ext',
  'docs/design/extension-points.md: apps/backend/ext/attach',
  'docs/design/extension-points.md: apps/backend/ext/config',
  'docs/design/extension-points.md: apps/backend/ext/core',
  'docs/design/extension-points.md: apps/backend/ext/events',
  'docs/design/extension-points.md: apps/backend/ext/health',
  'docs/design/extension-points.md: apps/backend/ext/jobs',
  'docs/design/extension-points.md: apps/backend/ext/limits',
  'docs/design/extension-points.md: apps/backend/ext/sample/attach_test.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/config.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/events.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/health.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/jobs.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/limits.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/policy.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/routes.go',
  'docs/design/extension-points.md: apps/backend/ext/sample/signin.go',
  'docs/design/extension-points.md: apps/backend/ext/server',
  'docs/design/extension-points.md: apps/backend/ext/server/run.go',
  'docs/design/extension-points.md: apps/backend/ext/signin',
  'docs/design/extension-points.md: apps/backend/internal/infrastructure/repository/attachment_repository.go',
  'docs/design/extension-points.md: apps/backend/migrations/146_extension_attachments.sql',
  // The handlers are api_key_handler.go and trust_score_handler.go.
  'docs/guides/API_ENDPOINT_SUMMARY.md: apps/backend/internal/interfaces/http/handlers/apikey_handler.go',
  'docs/guides/API_ENDPOINT_SUMMARY.md: apps/backend/internal/interfaces/http/handlers/trustscore_handler.go',
  // A branch name written as a path; written `docs/<description>` it would be read as a placeholder.
  'docs/guides/CONTRIBUTING.md: docs/description',
  // A sample component test imports './AgentCard', which names no file here.
  'docs/guides/CONTRIBUTING.md: AgentCard',
  // The page copies apps/web/.env.local from an example file the repository does not hold.
  'docs/guides/DEPLOYMENT_CHECKLIST.md: apps/web/.env.local.example',
  // `go test ./internal/crypto/pqc/` with no `cd apps/backend` before it.
  'docs/testing/release-smoke.md: internal/crypto/pqc',
  // Run from sdk/typescript, as the prose says, but the block holds no `cd sdk/typescript`.
  'docs/testing/sdk-publish-gate.md: scripts/hosted-route-preflight.mjs',
  // No script of that name is anywhere in the repository.
  'docs/troubleshooting/authentication.md: dev/get-fresh-tokens.sh',
  // Both live under apps/web/tests/; the page writes them from apps/web.
  'docs/ux/chart-contrast-2026-10-11.md: tests/chart-contrast.test.ts',
  'docs/ux/chart-contrast-2026-10-11.md: tests/target-size.ts',
];

/**
 * Paths a page is right to name though git does not track them: written
 * `<page>: <path>`, each with the reason it is made at run time or by a build.
 */
const NOT_TRACKED: ReadonlyArray<{ entry: string; reason: string }> = [
  { entry: 'README.md: aim', reason: 'the folder scripts/quickstart.sh creates where it runs' },
  {
    entry: 'docs/DEPLOYMENT.md: aim-issuer-check',
    reason: 'a binary the backend image builds; the command runs it inside the container',
  },
  { entry: 'docs/guides/DEPLOYMENT_CHECKLIST.md: apps/backend/.env', reason: 'the reader copies it from apps/backend/.env.example' },
  { entry: 'docs/guides/DEPLOYMENT_CHECKLIST.md: apps/web/.env.local', reason: 'the reader writes it; git ignores it' },
  { entry: 'docs/guides/INSTALLATION.md: apps/backend/bin/server', reason: 'the binary `go build -o bin/server` makes' },
  { entry: 'docs/guides/INSTALLATION.md: cert.pem', reason: 'the certificate the `openssl req` line above it makes' },
  { entry: 'docs/guides/INSTALLATION.md: key.pem', reason: 'the key the `openssl req` line above it makes' },
  {
    entry: 'docs/guides/QUICK_DEPLOYMENT_REFERENCE.md: apps/backend/.env',
    reason: 'the reader copies it from apps/backend/.env.example',
  },
  { entry: 'docs/guides/QUICK_DEPLOYMENT_REFERENCE.md: apps/backend/server', reason: 'the binary `go build -o server` makes' },
  { entry: 'docs/guides/QUICK_START.md: apps/backend/aim-server', reason: 'the binary `go build -o aim-server` makes' },
  { entry: 'docs/guides/SETUP_GUIDE.md: apps/backend/.env', reason: 'the reader copies it from apps/backend/.env.example' },
  { entry: 'docs/guides/SETUP_GUIDE.md: apps/web/.env.local', reason: 'the reader writes it; git ignores it' },
  { entry: 'docs/troubleshooting/README.md: apps/backend/.env', reason: 'the reader copies it from apps/backend/.env.example' },
  { entry: 'docs/tutorials/api-quickstart.md: aim-demo.sh', reason: 'the script the tutorial has the reader write' },
  { entry: 'docs/use-cases/fleet-governance.md: .env', reason: 'the file Step 1 of the page has the reader write' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');

/** A repository path a page names in code, with the line (1-based) that holds it. */
export interface CodePath {
  line: number;
  /** The token as written, after trailing punctuation, :line and #anchor are stripped. */
  written: string;
  /** The path it names, relative to the root, `/`-separated, no trailing slash. */
  path: string;
  /**
   * For a token that starts with a root folder written after a `cd`: the same
   * token read from that folder, which a reader there may mean instead.
   */
  inFolder?: string;
}

/** A chunk of code: a fenced block or one inline code span, with the line it starts on. */
interface CodeChunk {
  line: number;
  lines: string[];
}

/** The fenced code blocks and inline code spans of `text`, outside HTML comments. */
function codeChunks(text: string): CodeChunk[] {
  const chunks: CodeChunk[] = [];
  const lines = text.split(/\r?\n/);
  let fence: { char: string; length: number; chunk: CodeChunk } | null = null;
  let inComment = false;
  lines.forEach((raw, index) => {
    if (fence) {
      const close = /^ {0,3}(`{3,}|~{3,})\s*$/.exec(raw);
      if (close && close[1][0] === fence.char && close[1].length >= fence.length) {
        chunks.push(fence.chunk);
        fence = null;
      } else {
        fence.chunk.lines.push(raw);
      }
      return;
    }
    if (!inComment) {
      const open = /^ {0,3}(`{3,}|~{3,})/.exec(raw);
      if (open) {
        fence = { char: open[1][0], length: open[1].length, chunk: { line: index + 2, lines: [] } };
        return;
      }
    }
    let kept = '';
    let rest = raw;
    while (rest.length > 0) {
      if (inComment) {
        const end = rest.indexOf('-->');
        if (end < 0) {
          rest = '';
        } else {
          inComment = false;
          rest = rest.slice(end + 3);
        }
      } else {
        const start = rest.indexOf('<!--');
        if (start < 0) {
          kept += rest;
          rest = '';
        } else {
          kept += rest.slice(0, start);
          inComment = true;
          rest = rest.slice(start + 4);
        }
      }
    }
    for (const span of inlineSpans(kept)) chunks.push({ line: index + 1, lines: [span] });
  });
  const open = fence as { chunk: CodeChunk } | null;
  if (open) chunks.push(open.chunk);
  return chunks;
}

/** The inline code spans of one line. */
function inlineSpans(line: string): string[] {
  const spans: string[] = [];
  let i = 0;
  while (i < line.length) {
    if (line[i] !== '`') {
      i += 1;
      continue;
    }
    let run = 1;
    while (line[i + run] === '`') run += 1;
    const ticks = '`'.repeat(run);
    let close = line.indexOf(ticks, i + run);
    while (close >= 0 && line[close + run] === '`') {
      let next = close;
      while (line[next] === '`') next += 1;
      close = line.indexOf(ticks, next);
    }
    if (close < 0) {
      i += run;
      continue;
    }
    spans.push(line.slice(i + run, close));
    i = close + run;
  }
  return spans;
}

/** The tokens of one line of code: split at whitespace, quotes, brackets and shell separators. */
function tokensOf(line: string): string[] {
  return line.split(/[\s"'`()[\]=,;|&]+/).filter((t) => t.length > 0);
}

const PLACEHOLDER = /[<>*{$]|\.\.\./;
const URL_LIKE = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\/|^[a-zA-Z][a-zA-Z0-9+.-]*:[^0-9]|^\/\/|^[^/]+@[^/]+:/;
const CLONE_NAME = 'agent-identity-management';

/** The token with trailing punctuation, a #anchor and a :line suffix stripped. */
function cleanToken(token: string): string {
  let t = token;
  if (/^[./]+$/.test(t)) return t; // `.`, `..`, `../..`: a folder, not a sentence's full stop
  for (;;) {
    const before = t;
    t = t.replace(/#.*$/, '');
    t = t.replace(/:L?\d+(?:[-:]L?\d+)?$/, '');
    t = t.replace(/[.,;:!?)\]}'"`]+$/, '');
    if (t === before) return t;
  }
}

/**
 * The folder a `cd` target leads to from `current` (relative to the root, '' for
 * the root), or null when it leaves the repository or cannot be read.
 */
function cdTarget(current: string | null, target: string, rootFolders: ReadonlySet<string>): string | null {
  const t = cleanToken(target);
  if (t === CLONE_NAME || t.endsWith(`/${CLONE_NAME}`)) return '';
  if (t === '' || t === '-' || PLACEHOLDER.test(t) || t.startsWith('~') || t.startsWith('/')) return null;
  const slash = t.indexOf('/');
  const fromRoot = slash > 0 && rootFolders.has(t.slice(0, slash));
  if (current === null && !fromRoot) return null;
  const base = fromRoot || current === null || current === '' ? '.' : current;
  const joined = posix.normalize(posix.join(base, t)).replace(/\/+$/, '');
  if (joined === '..' || joined.startsWith('../')) return null;
  return joined === '.' ? '' : joined;
}

/**
 * Every repository path `markdown` names in its fenced code blocks and inline
 * code spans, as the header of this file describes. `rootFolders` are the
 * folders git tracks at the repository's root.
 */
export function codeSpanPaths(markdown: string, rootFolders: ReadonlySet<string>): CodePath[] {
  const found: CodePath[] = [];
  for (const chunk of codeChunks(markdown)) {
    let cwd: string | null = '';
    chunk.lines.forEach((line, offset) => {
      const tokens = tokensOf(line);
      for (let i = 0; i < tokens.length; i += 1) {
        const raw = tokens[i];
        if (raw === 'cd' && i + 1 < tokens.length) {
          cwd = cdTarget(cwd, tokens[i + 1], rootFolders);
          continue;
        }
        if (PLACEHOLDER.test(raw) || URL_LIKE.test(raw)) continue;
        // The value of a Kubernetes `apiVersion:` (apps/v1) is an API group, not a path.
        if (i > 0 && tokens[i - 1] === 'apiVersion:') continue;
        const written = cleanToken(raw);
        if (written === '' || PLACEHOLDER.test(written)) continue;
        let path: string | null = null;
        let inFolder: string | undefined;
        if (written.startsWith('./')) {
          if (cwd === null) continue;
          const joined = posix.normalize(posix.join(cwd === '' ? '.' : cwd, written));
          if (joined === '..' || joined.startsWith('../')) continue;
          path = joined;
        } else {
          const slash = written.indexOf('/');
          if (slash <= 0 || !rootFolders.has(written.slice(0, slash))) continue;
          path = posix.normalize(written);
          if (cwd !== null && cwd !== '') inFolder = posix.normalize(posix.join(cwd, written)).replace(/\/+$/, '');
        }
        path = path.replace(/\/+$/, '');
        if (path === '' || path === '.') continue;
        found.push(inFolder === undefined ? { line: chunk.line + offset, written, path } : { line: chunk.line + offset, written, path, inFolder });
      }
    });
  }
  return found;
}

/** The paths `markdown` names in code that do not exist, each once, in order. */
export function missingCodeSpanPaths(
  markdown: string,
  rootFolders: ReadonlySet<string>,
  exists: (path: string) => boolean,
): CodePath[] {
  const seen = new Set<string>();
  return codeSpanPaths(markdown, rootFolders).filter((named) => {
    if (exists(named.path) || (named.inFolder !== undefined && exists(named.inFolder))) return false;
    if (seen.has(named.path)) return false;
    seen.add(named.path);
    return true;
  });
}

/** The repository's files, as git lists them (tracked, and untracked but not ignored), that are on disk. */
function repositoryFiles(root: string): {
  files: string[];
  rootFolders: Set<string>;
  exists: (path: string) => boolean;
} {
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: root,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(root, p)));
  const files = new Set(listed);
  const folders = new Set<string>();
  for (const file of listed) {
    const parts = file.split('/');
    for (let i = 1; i < parts.length; i += 1) folders.add(parts.slice(0, i).join('/'));
  }
  const rootFolders = new Set(listed.filter((p) => p.includes('/')).map((p) => p.split('/')[0]));
  return { files: listed, rootFolders, exists: (path) => files.has(path) || folders.has(path) };
}

/** The pages this test reads: README.md and every .md file under docs/, save the excluded folders. */
function pagesOf(files: readonly string[]): string[] {
  return files
    .filter(
      (p) =>
        p === 'README.md' ||
        (p.startsWith('docs/') && /\.md$/i.test(p) && !EXCLUDED_FOLDERS.some((e) => p.startsWith(e.folder))),
    )
    .sort();
}

describe('repository paths named in code in the README and docs', () => {
  it('reports a path that does not exist', () => {
    const rootFolders = new Set(['docs', 'scripts']);
    const files = new Set(['README.md', 'docs/quick-start.md', 'scripts/quickstart.sh']);
    const exists = (path: string): boolean =>
      files.has(path) || [...files].some((f) => f.startsWith(`${path}/`));
    const markdown = [
      '# Sample',
      '',
      'Run `scripts/quickstart.sh`, then:',
      '',
      '```bash',
      './scripts/invented-step.sh --help',
      '```',
      '',
      'See https://example.com/docs/elsewhere.md, `docs/<page>.md` and `docs/*.md`.',
    ].join('\n');
    expect(missingCodeSpanPaths(markdown, rootFolders, exists)).toEqual([
      { line: 6, written: './scripts/invented-step.sh', path: 'scripts/invented-step.sh' },
    ]);
  });

  it('judges ./ tokens from the nearest cd and strips punctuation, :line and #anchor', () => {
    const rootFolders = new Set(['apps', 'docs', 'scripts']);
    const markdown = [
      'Open `apps/backend/main.go:42`, `docs/guide.md#setup`, and (`scripts/run.sh`).',
      '',
      '```',
      'cd apps/web',
      './build.sh',
      'cd ..',
      './api/start.sh',
      'cd ~/elsewhere',
      './ignored.sh',
      'cd agent-identity-management',
      './scripts/run.sh',
      'git clone https://github.com/opena2a-org/agent-identity-management/docs/x.md',
      'echo ${HOME}/docs/y ... docs/... apps/{web,backend}',
      '```',
      '`./top.sh`',
    ].join('\n');
    expect(codeSpanPaths(markdown, rootFolders).map((p) => `${p.line} ${p.written} -> ${p.path}`)).toEqual([
      '1 apps/backend/main.go -> apps/backend/main.go',
      '1 docs/guide.md -> docs/guide.md',
      '1 scripts/run.sh -> scripts/run.sh',
      '4 apps/web -> apps/web',
      '5 ./build.sh -> apps/web/build.sh',
      '7 ./api/start.sh -> apps/api/start.sh',
      '11 ./scripts/run.sh -> scripts/run.sh',
      '15 ./top.sh -> top.sh',
    ]);
  });

  const repo = repositoryFiles(REPO_ROOT);
  const pages = pagesOf(repo.files);
  const notTracked = new Set(NOT_TRACKED.map((n) => n.entry));
  const missing = pages.flatMap((page) =>
    missingCodeSpanPaths(readFileSync(join(REPO_ROOT, page), 'utf8'), repo.rootFolders, repo.exists).map(
      (named) => ({ page, ...named, entry: `${page}: ${named.path}` }),
    ),
  );
  const missingEntries = new Set(missing.map((m) => m.entry));

  it('every repository path the README and docs name exists or is a listed gap', () => {
    expect(pages).toContain('README.md');
    expect(pages).toContain('docs/quick-start.md');
    expect(repo.rootFolders.has('docs')).toBe(true);

    const known = new Set(KNOWN_GAPS);
    const unexpected = missing.filter((m) => !known.has(m.entry) && !notTracked.has(m.entry));
    const report = unexpected.map((m) => `${m.page}:${m.line}: ${m.written} (${m.path}) does not exist`);
    if (report.length > 0) console.error(`${report.length} missing path(s):\n${report.join('\n')}`);
    expect(report, report.join('\n')).toEqual([]);
  });

  it('no listed gap has been mended', () => {
    const mended = KNOWN_GAPS.filter((entry) => !missingEntries.has(entry));
    expect(mended, `now exist or are no longer named; remove them from KNOWN_GAPS:\n${mended.join('\n')}`).toEqual([]);
  });

  it('every path listed as not tracked is named and is not tracked', () => {
    const stale = NOT_TRACKED.filter((n) => !missingEntries.has(n.entry)).map((n) => n.entry);
    expect(stale, `no longer named, or now tracked; remove them from NOT_TRACKED:\n${stale.join('\n')}`).toEqual([]);
    const overlap = KNOWN_GAPS.filter((entry) => notTracked.has(entry));
    expect(overlap, 'an entry is both a gap and a path made at run time').toEqual([]);
    for (const n of NOT_TRACKED) expect(n.reason.length, n.entry).toBeGreaterThan(0);
  });
});
