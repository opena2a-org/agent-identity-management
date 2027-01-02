import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';
import { codeSpanPaths } from './docs-repo-paths.test';

/**
 * Every repository path the Markdown under examples/, sdk/ and infrastructure/
 * names in a code block or a code span exists.
 *
 * tests/docs-repo-paths.test.ts does this for the root README and docs/. This
 * test carries it to the other three folders, reading every Markdown file git
 * tracks under them (so node_modules, build output and virtual environments are
 * never read), with that test's exported codeSpanPaths for the rule that picks
 * the tokens.
 *
 * A path counts as present when it exists from the repository's root or from
 * the folder of the Markdown file that names it, since an example's README
 * speaks from its own folder.
 *
 * KNOWN_GAPS lists the paths missing when this test was added, each with the
 * file and line that names it and why. The test fails on a missing path not
 * listed, and on a listed path that exists after all, so the list only shrinks.
 */

/** A path that does not exist today: the file and line naming it, the path as the root-relative token, and why. */
const KNOWN_GAPS: ReadonlyArray<{ file: string; line: number; path: string; why: string }> = [
  { file: 'examples/flight-search-agent/README.md', line: 61, path: 'aim-sdk-python', why: 'a folder the reader makes by extracting the SDK bundle' },
  { file: 'examples/flight-search-agent/README.md', line: 244, path: 'fresh-sdk/aim-sdk-python/.aim', why: 'a folder the reader makes by extracting the SDK bundle; the SDK writes .aim at run time' },
  { file: 'examples/goal-check/README.md', line: 1, path: 'cmd/aim-goal', why: 'the folder is apps/backend/cmd/aim-goal, reached by the command through go -C apps/backend, so a path read from another folder' },
  { file: 'examples/langchain-crud-agent/README.md', line: 48, path: 'aim-sdk-python', why: 'a folder the reader makes by extracting the SDK bundle' },
  { file: 'infrastructure/DEPLOYMENT.md', line: 294, path: 'aws/install', why: 'a build output: the installer inside the AWS CLI archive the reader unzips' },
  { file: 'infrastructure/deployment/README.md', line: 275, path: 'aws/install', why: 'a build output: the installer inside the AWS CLI archive the reader unzips' },
  { file: 'sdk/java/README.md', line: 276, path: '.aim/credentials.json', why: 'a file the SDK writes at run time' },
  { file: 'sdk/java/README.md', line: 277, path: 'sdk_credentials.json', why: 'a file the reader downloads from the dashboard' },
  { file: 'sdk/python/CHANGELOG.md', line: 1790, path: '.cursor/mcp.json', why: 'a file in the reader own project, not this repository' },
  { file: 'sdk/python/CHANGELOG.md', line: 1790, path: 'mcp.json', why: 'a file in the reader own project, not this repository' },
  { file: 'sdk/python/docs/ENV_CONFIG.md', line: 228, path: '.github/workflows/deploy.yml', why: 'a workflow in the reader own repository, an example to create' },
  { file: 'sdk/python/examples/README.md', line: 21, path: 'examples/example.py', why: 'written from sdk/python, not from the page folder; the script is at sdk/python/examples/example.py' },
  { file: 'sdk/python/examples/README.md', line: 40, path: 'examples/example_auto_detection.py', why: 'written from sdk/python, not from the page folder; the script is at sdk/python/examples/example_auto_detection.py' },
  { file: 'sdk/python/examples/README.md', line: 59, path: 'examples/example_stripe_moment.py', why: 'a real miss: no such script anywhere in sdk/python' },
  { file: 'sdk/python/tests/README.md', line: 28, path: 'tests/test_phase2_flow.py', why: 'a real miss: no such test file under sdk/python/tests/' },
  { file: 'sdk/typescript/README.md', line: 107, path: 'agent-credentials.json', why: 'a file the reader is told to create or download' },
  { file: 'sdk/typescript/README.md', line: 1007, path: 'packages/aim-core', why: 'a path in the opena2a repository, not this one' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples/', 'sdk/', 'infrastructure/'];

function repository(): { pages: string[]; rootFolders: Set<string>; exists: (p: string) => boolean } {
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)));
  const files = new Set(listed);
  const folders = new Set<string>();
  for (const file of listed) {
    const parts = file.split('/');
    for (let i = 1; i < parts.length; i += 1) folders.add(parts.slice(0, i).join('/'));
  }
  return {
    pages: listed.filter((p) => FOLDERS.some((f) => p.startsWith(f)) && /\.md$/i.test(p)).sort(),
    rootFolders: new Set(listed.filter((p) => p.includes('/')).map((p) => p.split('/')[0])),
    exists: (p) => files.has(p) || folders.has(p),
  };
}

describe('repository paths named in code in the examples, SDK and infrastructure Markdown', () => {
  const repo = repository();
  let examined = 0;
  const missing: Array<{ file: string; line: number; path: string }> = [];
  for (const page of repo.pages) {
    const dir = posix.dirname(page);
    const seen = new Set<string>();
    for (const named of codeSpanPaths(readFileSync(join(REPO_ROOT, page), 'utf8'), repo.rootFolders)) {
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
      missing.push({ file: page, line: named.line, path: named.path });
    }
  }
  const key = (g: { file: string; path: string }): string => `${g.file}: ${g.path}`;

  it('reads the Markdown of all three folders and examines paths', () => {
    expect(repo.pages.some((p) => p.startsWith('examples/'))).toBe(true);
    expect(repo.pages.some((p) => p.startsWith('sdk/'))).toBe(true);
    expect(repo.pages.some((p) => p.startsWith('infrastructure/'))).toBe(true);
    expect(examined).toBeGreaterThan(0);
    console.log(`outer-markdown-paths: examined ${examined} paths, ${KNOWN_GAPS.length} gaps listed`);
  });

  it('every path named exists or is a listed gap', () => {
    const known = new Set(KNOWN_GAPS.map(key));
    const report = missing
      .filter((m) => !known.has(key(m)))
      .map((m) => `${m.file}:${m.line}: ${m.path} does not exist`);
    expect(report, report.join('\n')).toEqual([]);
  });

  it('no listed gap has been mended, and each is named at its line', () => {
    const now = new Map(missing.map((m) => [key(m), m.line]));
    const mended = KNOWN_GAPS.filter((g) => !now.has(key(g))).map(key);
    expect(mended, `now exist or no longer named; remove from KNOWN_GAPS:\n${mended.join('\n')}`).toEqual([]);
    const moved = KNOWN_GAPS.filter((g) => now.get(key(g)) !== g.line).map(key);
    expect(moved, `line changed; update KNOWN_GAPS:\n${moved.join('\n')}`).toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.why.length, key(g)).toBeGreaterThan(0);
  });
});
