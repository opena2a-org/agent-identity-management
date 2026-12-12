import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';
import { codeSpanPaths } from './docs-repo-paths.test';

/**
 * Every repository path the root Markdown, and the Markdown under tests/ and
 * apps/, names in a code block or a code span exists.
 *
 * docs-repo-paths.test.ts does this for README.md and docs/, and
 * outer-markdown-paths.test.ts for examples/, sdk/ and infrastructure/. This
 * test reads the rest: every Markdown file git tracks at the repository's root
 * and under tests/ and apps/ (so node_modules and build output are never
 * read), save those in LEFT_OUT. The tokens are picked by the exported
 * codeSpanPaths of docs-repo-paths.test.ts, so the rules are the same: a token
 * holding a slash whose first segment is a root folder git tracks, or one
 * starting with ./ (read from the nearest `cd`); URLs, placeholders and
 * patterns are skipped, and a `cd` that leaves the repository leaves the ./
 * tokens after it unjudged.
 *
 * As in outer-markdown-paths.test.ts, a path counts as present when it exists
 * from the repository's root or from the folder of the document that names it,
 * since a page under apps/backend speaks from its own folder.
 *
 * KNOWN_GAPS lists the paths missing when this test was added, each with the
 * document that names it and why. The test fails on a missing path not
 * listed, and on a listed path that exists again or is no longer named, so the
 * list only shrinks.
 */

/** Documents in scope that this test does not read, each with its reason. */
const LEFT_OUT: ReadonlyArray<{ file: string; reason: string }> = [
  { file: 'README.md', reason: 'read by docs-repo-paths.test.ts' },
  { file: 'CHANGELOG.md', reason: 'names paths as they were when each entry was written' },
  { file: 'llm-instructions.md', reason: 'its paths are read by llm-instructions-paths.test.ts' },
];

/** A path that does not exist today: the document naming it, the path from the root, and why. */
const KNOWN_GAPS: ReadonlyArray<{ file: string; path: string; why: string }> = [
  { file: 'CONTRIBUTING.md', path: 'apps/backend/.env', why: 'the file the reader copies from apps/backend/.env.example; git ignores it' },
  { file: 'CONTRIBUTING.md', path: 'apps/web/.env.example', why: 'a real miss: apps/web holds no .env.example to copy' },
  { file: 'CONTRIBUTING.md', path: 'apps/web/.env.local', why: 'the file the reader writes; git ignores it' },
  {
    file: 'CONTRIBUTING.md',
    path: 'tests/repo-doc-lints.test.ts',
    why: 'written from sdk/typescript, not the root; the file is sdk/typescript/tests/repo-doc-lints.test.ts',
  },
  {
    file: 'CONTRIBUTING.md',
    path: 'tests/repo-executable-blobs.test.ts',
    why: 'written from sdk/typescript, not the root; the file is sdk/typescript/tests/repo-executable-blobs.test.ts',
  },
  {
    file: 'CONTRIBUTING.md',
    path: 'tests/platform-version.test.ts',
    why: 'written from sdk/typescript, not the root; the file is sdk/typescript/tests/platform-version.test.ts',
  },
  { file: 'apps/backend/README.md', path: 'aim-backend', why: 'the binary `go build -o aim-backend` makes' },
  {
    file: 'apps/backend/docs/OBSERVABILITY.md',
    path: 'smoke-test.sh',
    why: 'written from apps/backend/deployments/otel-demo in a code span with no cd; the script is apps/backend/deployments/otel-demo/smoke-test.sh',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');

function repository(): { documents: string[]; rootFolders: Set<string>; exists: (p: string) => boolean } {
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)));
  const tracked = new Set(
    execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
      .toString('utf8')
      .split('\0'),
  );
  const files = new Set(listed);
  const folders = new Set<string>();
  for (const file of listed) {
    const parts = file.split('/');
    for (let i = 1; i < parts.length; i += 1) folders.add(parts.slice(0, i).join('/'));
  }
  const leftOut = new Set(LEFT_OUT.map((l) => l.file));
  return {
    documents: listed
      .filter(
        (p) =>
          tracked.has(p) &&
          /\.md$/i.test(p) &&
          !leftOut.has(p) &&
          (!p.includes('/') || /^(tests|apps)\//.test(p)) &&
          !p.split('/').includes('node_modules'),
      )
      .sort(),
    rootFolders: new Set(listed.filter((p) => p.includes('/')).map((p) => p.split('/')[0])),
    exists: (p) => files.has(p) || folders.has(p),
  };
}

describe('repository paths named in code in the root, tests and apps Markdown', () => {
  const repo = repository();
  let examined = 0;
  const missing: Array<{ file: string; line: number; path: string }> = [];
  for (const doc of repo.documents) {
    const dir = posix.dirname(doc);
    const seen = new Set<string>();
    for (const named of codeSpanPaths(readFileSync(join(REPO_ROOT, doc), 'utf8'), repo.rootFolders)) {
      examined += 1;
      const candidates = [
        named.path,
        named.inFolder,
        posix.normalize(posix.join(dir, named.written)),
        posix.normalize(posix.join(dir, named.path)),
      ];
      if (candidates.some((c) => c !== undefined && repo.exists(c.replace(/\/+$/, '')))) continue;
      if (seen.has(named.path)) continue;
      seen.add(named.path);
      missing.push({ file: doc, line: named.line, path: named.path });
    }
  }
  const key = (g: { file: string; path: string }): string => `${g.file}: ${g.path}`;

  it('reads the root, tests and apps Markdown and examines paths', () => {
    expect(repo.documents.length).toBeGreaterThan(0);
    for (const doc of ['CONTRIBUTING.md', 'HARDENING.md', 'STATUS.md', 'ROADMAP.md', 'SECURITY.md', 'tests/README.md']) {
      expect(repo.documents).toContain(doc);
    }
    expect(repo.documents.some((d) => d.startsWith('apps/'))).toBe(true);
    for (const l of LEFT_OUT) expect(repo.documents).not.toContain(l.file);
    expect(examined).toBeGreaterThan(0);
    console.log(
      `root-docs-paths: read ${repo.documents.length} documents, examined ${examined} paths, ${KNOWN_GAPS.length} gaps listed`,
    );
  });

  it('every path named exists or is a listed gap', () => {
    const known = new Set(KNOWN_GAPS.map(key));
    const report = missing
      .filter((m) => !known.has(key(m)))
      .map((m) => `${m.file}:${m.line}: ${m.path} does not exist`);
    expect(report, report.join('\n')).toEqual([]);
  });

  it('no listed gap has been mended or dropped, and each gives its reason', () => {
    const now = new Set(missing.map(key));
    const mended = KNOWN_GAPS.filter((g) => !now.has(key(g))).map(key);
    expect(mended, `now exist or no longer named; remove from KNOWN_GAPS:\n${mended.join('\n')}`).toEqual([]);
    expect(new Set(KNOWN_GAPS.map(key)).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) expect(g.why.length, key(g)).toBeGreaterThan(0);
  });
});
