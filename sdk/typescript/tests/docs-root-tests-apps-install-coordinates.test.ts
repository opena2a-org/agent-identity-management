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
 * Every Maven coordinate and npm package the Markdown at the repository's root
 * (all but README.md) and the Markdown under tests/ and apps/ tell a reader to
 * install is one the manifests of this repository name.
 *
 * tests/docs-install-coordinates.test.ts does this for README.md, docs/ and
 * the Java and TypeScript SDK READMEs, and tests/outer-markdown-packages.test.ts
 * for the rest of examples/, sdk/ and infrastructure/. This test reads the
 * third set: CONTRIBUTING.md, HARDENING.md, llm-instructions.md and the other
 * root pages, tests/README.md and the Markdown under apps/.
 *
 * Pages: the tracked Markdown at the root other than README.md and under
 * tests/ and apps/, installed packages and build output left out, the set of
 * tests/docs-root-tests-apps-shell-syntax.test.ts, which exports nothing, so
 * its rule is repeated here as it stands.
 *
 * The rules are those of tests/outer-markdown-packages.test.ts, taken through
 * the exports of tests/docs-install-coordinates.test.ts as that test takes
 * them: what counts as an install instruction (a Maven `<dependency>` block or
 * a Gradle coordinate in a fenced block; an npm, pnpm or yarn install line in a
 * fenced block or a code span), which packages are this project's own (the
 * Java SDK's groupId or artifactId from sdk/java/pom.xml; the @opena2a scope,
 * held against every tracked package.json or that test's list of packages
 * published elsewhere), how a stated version is compared (equal to the
 * manifest's), and what is left out: third-party packages, and `pip install`
 * lines, which those rules leave alone. The manifests are only read.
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
  // When this test was added the root, tests and apps Markdown held no install
  // instruction for a package of this project that differs from a manifest, so
  // the list is empty.
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const POM = 'sdk/java/pom.xml';

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

function git(args: string[]): string[] {
  return execFileSync('git', args, { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
}

/** The Markdown files this test reads, out of a list of repository paths. */
export function rootTestsAppsPages(paths: readonly string[]): string[] {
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

/** How many install instructions the pages hold, how many name this project's own packages, and their findings. */
function judgePages(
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

const key = (g: { file: string; shown: string; line: number }): string => `${g.file}:${g.line}: ${g.shown}`;
const findingKey = (f: Finding): string => key({ file: f.page, shown: f.shown, line: f.line });

/** The findings no entry lists, and the entries no finding matches at their line. */
function compareWithList(
  findings: readonly Finding[],
  known: readonly KnownGap[],
): { unlisted: string[]; stale: string[] } {
  const listed = new Set(known.map(key));
  const found = new Set(findings.map(findingKey));
  return {
    unlisted: findings.filter((f) => !listed.has(findingKey(f))).map((f) => `${findingKey(f)} (${f.manifest})`),
    stale: known.filter((g) => !found.has(key(g))).map((g) => `${key(g)} (listed as: ${g.differs})`),
  };
}

describe('install coordinates in the root, tests and apps Markdown', () => {
  const pom = pomProject(readFileSync(join(REPO_ROOT, POM), 'utf8'));
  const manifests = trackedNpmManifests();
  const files = rootTestsAppsPages(git(['ls-files', '-z', '--cached'])).filter((p) => existsSync(join(REPO_ROOT, p)));
  const pages = files.map((file) => ({ file, markdown: readFileSync(join(REPO_ROOT, file), 'utf8') }));
  const judged = judgePages(pages, pom, manifests);

  it('reads the root, tests and apps Markdown and the Java and npm manifests', () => {
    expect(files.length).toBeGreaterThan(0);
    for (const doc of ['CONTRIBUTING.md', 'HARDENING.md', 'tests/README.md']) expect(files).toContain(doc);
    expect(files.some((f) => f.startsWith('apps/'))).toBe(true);
    expect(files).not.toContain('README.md');
    expect(files.filter((f) => LEFT_OUT_DIR.test(f) || f.split('/').includes('node_modules'))).toEqual([]);
    expect(
      rootTestsAppsPages([
        'README.md',
        'CONTRIBUTING.md',
        'docs/README.md',
        'examples/README.md',
        'sdk/python/README.md',
        'apps/web/node_modules/pkg/README.md',
        'apps/web/.next/notes.md',
        'apps/backend/docs/OBSERVABILITY.md',
        'tests/README.md',
      ]),
    ).toEqual(['CONTRIBUTING.md', 'apps/backend/docs/OBSERVABILITY.md', 'tests/README.md']);
    expect(pom.artifactId).toBe('aim-sdk');
    expect(pom.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(manifests.map((m) => m.name)).toContain('@opena2a/aim-sdk');
    expect(manifests.some((m) => m.file.split('/').includes('node_modules'))).toBe(false);
    console.log(
      `docs-root-tests-apps-install-coordinates: ${files.length} files, ${judged.instructions} install instructions ` +
        `(${judged.ownInstructions} of this project's packages) checked, ${KNOWN_GAPS.length} listed`,
    );
  });

  it('reports a wrong coordinate, package or version written in one of these files', () => {
    const sdk = manifests.find((m) => m.name === '@opena2a/aim-sdk')!;
    const markdown = [
      '# Made-up page',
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
    const made = judgePages([{ file: 'apps/made-up/README.md', markdown }], pom, manifests);
    expect(made.instructions).toBe(4);
    expect(made.ownInstructions).toBe(3);
    expect(compareWithList(made.findings, []).unlisted.map((u) => u.replace(/ \(.*$/, ''))).toEqual([
      `apps/made-up/README.md:4: ${pom.groupId}:${pom.artifactId}:0.0.0-wrong`,
      'apps/made-up/README.md:13: @opena2a/not-a-package',
    ]);
  });

  it('reports nothing for coordinates that match the manifests', () => {
    const sdk = manifests.find((m) => m.name === '@opena2a/aim-sdk')!;
    const markdown = [
      '```kotlin',
      `implementation("${pom.groupId}:${pom.artifactId}:${pom.version}")`,
      '```',
      '',
      `Run \`npm i @opena2a/aim-sdk@${sdk.version}\` or \`pip install "aim-sdk[rich]"\`.`,
    ].join('\n');
    const made = judgePages([{ file: 'CONTRIBUTING.md', markdown }], pom, manifests);
    expect(made.ownInstructions).toBe(2);
    expect(made.findings).toEqual([]);
  });

  it('fails on an unlisted mismatch and on a listed entry that matches now, is gone or moved', () => {
    const finding: Finding = {
      page: 'apps/made-up/README.md',
      line: 13,
      shown: '@opena2a/not-a-package',
      manifest: 'no tracked package.json is named @opena2a/not-a-package',
    };
    const entry: KnownGap = { file: finding.page, line: 13, shown: finding.shown, differs: 'no such package' };
    expect(compareWithList([finding], [entry])).toEqual({ unlisted: [], stale: [] });
    expect(compareWithList([finding], []).unlisted).toEqual([
      'apps/made-up/README.md:13: @opena2a/not-a-package (no tracked package.json is named @opena2a/not-a-package)',
    ]);
    expect(compareWithList([], [entry]).stale).toHaveLength(1);
    const moved = compareWithList([{ ...finding, line: 14 }], [entry]);
    expect(moved.unlisted).toHaveLength(1);
    expect(moved.stale).toHaveLength(1);
  });

  it('every listed gap names a file of this set, a line and what differs, once', () => {
    for (const g of KNOWN_GAPS) {
      expect(files, key(g)).toContain(g.file);
      expect(Number.isInteger(g.line) && g.line > 0, key(g)).toBe(true);
      expect(g.differs.trim().length, key(g)).toBeGreaterThan(0);
      expect(g.differs.includes('\n'), key(g)).toBe(false);
    }
    expect(new Set(KNOWN_GAPS.map(key)).size).toBe(KNOWN_GAPS.length);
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
