import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';
import {
  installGaps,
  mavenCoordinates,
  npmPackages,
  pomProject,
  type Finding,
  type MavenProject,
  type NpmManifest,
} from './docs-install-coordinates.test';

/**
 * Every Maven coordinate and npm package the Markdown under examples/, sdk/
 * and infrastructure/ tells a reader to install is one the manifests of this
 * repository name.
 *
 * tests/docs-install-coordinates.test.ts does this for README.md, docs/,
 * sdk/java/README.md and sdk/typescript/README.md. This test carries it to the
 * rest of the three folders: every Markdown file under them that git tracks,
 * or that is untracked and not ignored, leaving out installed dependencies and
 * build output (node_modules, dist, build, target, virtual environments), and
 * leaving out the two SDK READMEs that test already reads.
 *
 * The rules are that test's, used through its exports: what counts as an
 * install instruction (a Maven `<dependency>` block or a Gradle coordinate in
 * a fenced block; an npm, pnpm or yarn install line in a fenced block or a
 * code span), which packages are this project's own (the Java SDK's groupId or
 * artifactId from sdk/java/pom.xml; the @opena2a scope, held against every
 * tracked package.json or that test's list of packages published elsewhere),
 * how a stated version is compared (equal to the manifest's), and that
 * third-party packages are not judged.
 *
 * KNOWN_GAPS lists what failed when this test was added, each entry with the
 * file, the line and one line saying what differs. An unlisted failure fails
 * the test, and so does a listed entry that matches now, no longer exists, or
 * has moved to another line, so the list only shrinks.
 */

interface KnownGap {
  /** The Markdown file, from the repository root. */
  file: string;
  /** The 1-based line the coordinate or package stands on. */
  line: number;
  /** The coordinate or package as the file shows it. */
  shown: string;
  /** One line saying what differs from the manifest. */
  differs: string;
}

/** Coordinates and packages that fail today; remove an entry when its file is mended. */
const KNOWN_GAPS: readonly KnownGap[] = [
  // When this test was added the Markdown of the three folders, outside the two
  // SDK READMEs the docs test reads, held no install instruction for a package
  // of this project that differs from a manifest, so the list is empty.
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples/', 'sdk/', 'infrastructure/'];
/** Path segments of installed dependencies and build output. */
const LEFT_OUT_SEGMENTS = new Set(['node_modules', 'dist', 'build', 'target', '.venv', 'venv', '__pycache__']);
/** The files under the three folders that tests/docs-install-coordinates.test.ts already reads. */
const READ_BY_DOCS_TEST = new Set(['sdk/java/README.md', 'sdk/typescript/README.md']);
const POM = 'sdk/java/pom.xml';

function git(args: string[]): string[] {
  return execFileSync('git', args, { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
}

/** The Markdown files of the three folders this test reads. */
export function outerPages(paths: readonly string[]): string[] {
  return [...new Set(paths)]
    .filter((p) => FOLDERS.some((f) => p.startsWith(f)) && /\.md$/i.test(p))
    .filter((p) => !p.split('/').some((s) => LEFT_OUT_SEGMENTS.has(s)))
    .filter((p) => !READ_BY_DOCS_TEST.has(p))
    .sort();
}

function trackedNpmManifests(): NpmManifest[] {
  return git(['ls-files', '-z', '--cached', '--', 'package.json', '*/package.json'])
    .filter((p) => !p.split('/').includes('node_modules'))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort()
    .flatMap((file) => {
      const json = JSON.parse(readFileSync(join(REPO_ROOT, file), 'utf8')) as {
        name?: unknown;
        version?: unknown;
      };
      if (typeof json.name !== 'string') return [];
      return [{ file, name: json.name, version: typeof json.version === 'string' ? json.version : undefined }];
    });
}

/** How many install instructions of this project's own packages a page holds, and their findings. */
export function judgePages(
  pages: ReadonlyArray<{ file: string; markdown: string }>,
  pom: MavenProject,
  manifests: readonly NpmManifest[],
): { instructions: number; ownInstructions: number; findings: Finding[] } {
  let instructions = 0;
  let ownInstructions = 0;
  const findings: Finding[] = [];
  for (const { file, markdown } of pages) {
    const maven = mavenCoordinates(markdown);
    const npm = npmPackages(markdown);
    instructions += maven.length + npm.length;
    ownInstructions += maven.filter((c) => c.groupId === pom.groupId || c.artifactId === pom.artifactId).length;
    ownInstructions += npm.filter((p) => p.name.startsWith('@opena2a/')).length;
    findings.push(...installGaps(file, markdown, pom, manifests));
  }
  return { instructions, ownInstructions, findings };
}

const key = (g: { file: string; shown: string }): string => `${g.file} ${g.shown}`;

/** The findings no entry lists, and the entries no finding matches at their line. */
export function compareWithList(
  findings: readonly Finding[],
  known: readonly KnownGap[],
): { unlisted: string[]; stale: string[] } {
  const listed = new Set(known.map((g) => `${key(g)} @${g.line}`));
  const found = new Set(findings.map((f) => `${key({ file: f.page, shown: f.shown })} @${f.line}`));
  return {
    unlisted: findings
      .filter((f) => !listed.has(`${key({ file: f.page, shown: f.shown })} @${f.line}`))
      .map((f) => `${f.page}:${f.line}: ${f.shown} (${f.manifest})`),
    stale: known
      .filter((g) => !found.has(`${key(g)} @${g.line}`))
      .map((g) => `${g.file}:${g.line}: ${g.shown} (listed as: ${g.differs})`),
  };
}

describe('install coordinates in the examples, SDK and infrastructure Markdown', () => {
  const pom = pomProject(readFileSync(join(REPO_ROOT, POM), 'utf8'));
  const manifests = trackedNpmManifests();
  const files = outerPages(
    git(['ls-files', '-z', '--cached', '--others', '--exclude-standard']).filter((p) => existsSync(join(REPO_ROOT, p))),
  );
  const pages = files.map((file) => ({ file, markdown: readFileSync(join(REPO_ROOT, file), 'utf8') }));
  const judged = judgePages(pages, pom, manifests);

  it('reads the Markdown of all three folders, leaving out what the docs test reads and build output', () => {
    for (const folder of FOLDERS) expect(files.some((f) => f.startsWith(folder)), folder).toBe(true);
    for (const file of READ_BY_DOCS_TEST) {
      expect(existsSync(join(REPO_ROOT, file)), file).toBe(true);
      expect(files).not.toContain(file);
    }
    expect(files).toContain('sdk/python/README.md');
    expect(files).toContain('examples/README.md');
    expect(
      outerPages([
        'examples/x/node_modules/pkg/README.md',
        'sdk/typescript/dist/README.md',
        'sdk/python/.venv/lib/README.md',
        'docs/README.md',
        'README.md',
        'sdk/java/README.md',
        'infrastructure/notes.md',
      ]),
    ).toEqual(['infrastructure/notes.md']);
    expect(pom.artifactId).toBe('aim-sdk');
    expect(manifests.map((m) => m.name)).toContain('@opena2a/aim-sdk');
    console.log(
      `outer-markdown-packages: ${files.length} files, ${judged.instructions} install instructions ` +
        `(${judged.ownInstructions} of this project's packages) checked, ${KNOWN_GAPS.length} listed`,
    );
  });

  it('reports a wrong coordinate, package or version written in one of these files', () => {
    const sdk = manifests.find((m) => m.name === '@opena2a/aim-sdk')!;
    const markdown = [
      '# Made-up example',
      '',
      '```xml',
      '<dependency>',
      `    <groupId>${pom.groupId}</groupId>`,
      `    <artifactId>${pom.artifactId}</artifactId>`,
      '    <version>0.0.0-wrong</version>',
      '</dependency>',
      '```',
      '',
      '```bash',
      `npm install @opena2a/aim-sdk@${sdk.version} express`,
      'yarn add @opena2a/not-a-package',
      '```',
    ].join('\n');
    const made = judgePages([{ file: 'examples/made-up/README.md', markdown }], pom, manifests);
    expect(made.instructions).toBe(4);
    expect(made.ownInstructions).toBe(3);
    expect(made.findings.map((f) => [f.page, f.line, f.shown])).toEqual([
      ['examples/made-up/README.md', 4, `${pom.groupId}:${pom.artifactId}:0.0.0-wrong`],
      ['examples/made-up/README.md', 13, '@opena2a/not-a-package'],
    ]);
  });

  it('fails on an unlisted mismatch and on a listed entry that matches now, is gone or moved', () => {
    const finding: Finding = {
      page: 'examples/made-up/README.md',
      line: 13,
      shown: '@opena2a/not-a-package',
      manifest: 'no tracked package.json is named @opena2a/not-a-package',
    };
    const entry: KnownGap = { file: finding.page, line: 13, shown: finding.shown, differs: 'no such package' };
    expect(compareWithList([finding], [entry])).toEqual({ unlisted: [], stale: [] });
    expect(compareWithList([finding], []).unlisted).toHaveLength(1);
    expect(compareWithList([], [entry]).stale).toHaveLength(1);
    const moved = compareWithList([{ ...finding, line: 14 }], [entry]);
    expect(moved.unlisted).toHaveLength(1);
    expect(moved.stale).toHaveLength(1);
  });

  it('every listed gap names a file of these folders, a line and what differs, once', () => {
    for (const g of KNOWN_GAPS) {
      expect(files, key(g)).toContain(g.file);
      expect(Number.isInteger(g.line) && g.line > 0, key(g)).toBe(true);
      expect(g.differs.trim().length, key(g)).toBeGreaterThan(0);
      expect(g.differs.includes('\n'), key(g)).toBe(false);
    }
    expect(new Set(KNOWN_GAPS.map((g) => `${key(g)} @${g.line}`)).size).toBe(KNOWN_GAPS.length);
  });

  it('every install coordinate these files show matches a manifest or is a listed gap', () => {
    const { unlisted } = compareWithList(judged.findings, KNOWN_GAPS);
    expect(unlisted, 'install steps that no manifest names; mend the file or list it in KNOWN_GAPS').toEqual([]);
  });

  it('no listed gap matches now, has gone or has moved', () => {
    const { stale } = compareWithList(judged.findings, KNOWN_GAPS);
    expect(stale, 'listed gaps not found at their line; remove or update them in KNOWN_GAPS').toEqual([]);
  });
});
