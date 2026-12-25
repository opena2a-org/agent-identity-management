import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';
import { RELEASE_TAG_PREFIX } from '../src/build-version';
import { SDK_VERSION } from '../src/version';

/**
 * The changelog a release ships files every change under that release.
 *
 * CHANGELOG.md is in the package, and the release workflow publishes the tree
 * the tag `sdk-ts-v<version>` names. Changes merged after the 1.4.0 section was
 * written sat under `## [Unreleased]`, so a tag then would have published them
 * in a package whose own changelog calls them unreleased.
 *
 * The rule: in a run on the release tag of the version package.json and
 * src/version.ts name, the newest release heading is that version and
 * `## [Unreleased]` holds no heading below it and no list item. The release
 * workflow runs this suite on the tag before it publishes, so a tree that
 * breaks the rule is not published.
 *
 * On any other run the rule asks nothing of CHANGELOG.md. No file in the tree
 * records that a version was published, so a constant that says "not yet
 * published" would still say so after the release, and the first entry of the
 * next version would fail. The ref of the run is a fact the run has.
 */

const PACKAGE_ROOT = join(__dirname, '..');
const CHANGELOG = readFileSync(join(PACKAGE_ROOT, 'CHANGELOG.md'), 'utf-8');
const PACKAGE_VERSION = (
  JSON.parse(readFileSync(join(PACKAGE_ROOT, 'package.json'), 'utf-8')) as { version: string }
).version;

/** The lines under `## [Unreleased]` that open an entry: a deeper heading or a list item. */
function unreleasedEntries(changelog: string): string[] {
  const lines = changelog.split('\n');
  const start = lines.findIndex((line) => /^## \[Unreleased\]/.test(line));
  if (start === -1) return [];
  const length = lines.slice(start + 1).findIndex((line) => /^## /.test(line));
  const section = lines.slice(start + 1, length === -1 ? undefined : start + 1 + length);
  return section.filter((line) => /^(?:#{3,} |\s*(?:[-*+]|\d+\.) )/.test(line));
}

/** The version of the first `## [X]` heading that is not `[Unreleased]`. */
function newestRelease(changelog: string): string | undefined {
  return [...changelog.matchAll(/^## \[([^\]]+)\]/gm)].map((m) => m[1]).find((v) => v !== 'Unreleased');
}

/** What is wrong with the changelog of a run on `ref`; empty when `ref` does not release `version`. */
function releaseProblems(ref: string | undefined, version: string, changelog: string): string[] {
  if (ref !== `${RELEASE_TAG_PREFIX}${version}`) return [];
  const problems = unreleasedEntries(changelog).map(
    (line) => `under [Unreleased], move it to [${version}]: ${line.trim()}`,
  );
  const newest = newestRelease(changelog);
  if (newest !== version) problems.unshift(`the newest release heading is [${newest}], not [${version}]`);
  return problems;
}

describe('the changelog of a release files every change under that release', () => {
  const pending =
    '## [Unreleased]\n\n### Fixed: a\n\n- one\n\n## [1.4.0] - 2026-12-24\n\n### Fixed: b\n\n- two\n';
  const ready = '## [Unreleased]\n\n## [1.4.0] - 2026-12-24\n\n### Fixed: b\n\n- two\n';

  it('CHANGELOG.md meets the rule when this run is on the release tag', () => {
    expect(SDK_VERSION).toBe(PACKAGE_VERSION);
    expect(releaseProblems(process.env.GITHUB_REF_NAME, PACKAGE_VERSION, CHANGELOG)).toEqual([]);
  });

  it('CHANGELOG.md has an [Unreleased] heading and a release heading, so the rule reads it', () => {
    expect(CHANGELOG).toMatch(/^## \[Unreleased\]$/m);
    expect(newestRelease(CHANGELOG)).toMatch(/^\d+\.\d+\.\d+/);
  });

  it('refuses a heading or a list item under [Unreleased] on the release tag', () => {
    expect(releaseProblems('sdk-ts-v1.4.0', '1.4.0', pending)).toEqual([
      'under [Unreleased], move it to [1.4.0]: ### Fixed: a',
      'under [Unreleased], move it to [1.4.0]: - one',
    ]);
    expect(releaseProblems('sdk-ts-v1.4.0', '1.4.0', '## [Unreleased]\n* one\n## [1.4.0]\n')).toHaveLength(1);
  });

  it('refuses a release tag whose version has no section, or not the newest one', () => {
    expect(releaseProblems('sdk-ts-v1.5.0', '1.5.0', ready)).toEqual([
      'the newest release heading is [1.4.0], not [1.5.0]',
    ]);
  });

  it('accepts an empty [Unreleased] on the release tag', () => {
    expect(releaseProblems('sdk-ts-v1.4.0', '1.4.0', ready)).toEqual([]);
  });

  it('asks nothing of a run that releases another version, another package or nothing', () => {
    for (const ref of [undefined, '', 'main', '1287/merge', 'sdk-ts-v1.3.1', 'sdk-python-v1.4.0']) {
      expect(releaseProblems(ref, '1.4.0', pending)).toEqual([]);
    }
  });
});
