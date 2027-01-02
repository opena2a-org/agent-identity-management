// node:test cells for scripts/check-platform-version.mjs. Run from the
// repository root:
//
//   node --test scripts/test-check-platform-version.mjs
//
// The first cell checks this repository. Every other cell writes the five
// files the check reads, package.json, apps/web/package.json, the
// package-lock.json beside each and CHANGELOG.md, into a fresh temporary
// directory and points the check at it.

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

import { check, newestRelease } from './check-platform-version.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const SCRIPT = path.join(HERE, 'check-platform-version.mjs');
const REPO = path.resolve(HERE, '..');

const trees = [];
after(() => {
  for (const dir of trees) fs.rmSync(dir, { recursive: true, force: true });
});

// A CHANGELOG.md with an Unreleased section above one section per release,
// newest first.
function changelog(...releases) {
  const sections = releases.map((r) => `## [${r}] - 2026-06-01\n\n### Added — the ${r} entry\n`);
  return ['# Changelog\n', '## [Unreleased]\n\n### Fixed — an entry for the next release\n', ...sections].join('\n');
}

const manifest = (name, version) => `${JSON.stringify({ name, version, private: true }, null, 2)}\n`;

// The two lock files, with a dependency whose version is not the platform's.
// `versions` holds the versions in the order they stand in the file.
const DEPENDENCY = { 'node_modules/left-pad': { version: '9.9.9' } };
const webLock = (...versions) =>
  `${JSON.stringify(
    {
      name: '@aim/web',
      version: versions[0],
      lockfileVersion: 3,
      packages: { '': { name: '@aim/web', version: versions[1] }, ...DEPENDENCY },
    },
    null,
    2,
  )}\n`;
const rootLock = (...versions) =>
  `${JSON.stringify(
    {
      name: 'agent-identity-management',
      version: versions[0],
      lockfileVersion: 3,
      packages: {
        '': { name: 'agent-identity-management', version: versions[1] },
        'apps/web': { name: '@aim/web', version: versions[2] },
        ...DEPENDENCY,
      },
    },
    null,
    2,
  )}\n`;

// A tree of the five files, the lock files at the root manifest's version.
// `files` replaces a file's text, or removes the
// file when its value is null.
function tree({ root = '1.0.0', web = '1.0.0', releases = ['1.0.0'], files = {} } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'check-platform-version-'));
  trees.push(dir);
  const texts = {
    'package.json': manifest('agent-identity-management', root),
    'apps/web/package.json': manifest('@aim/web', web),
    'package-lock.json': rootLock(root, root, root),
    'apps/web/package-lock.json': webLock(root, root),
    'CHANGELOG.md': changelog(...releases),
    ...files,
  };
  for (const [rel, text] of Object.entries(texts)) {
    if (text === null) continue;
    fs.mkdirSync(path.dirname(path.join(dir, rel)), { recursive: true });
    fs.writeFileSync(path.join(dir, rel), text);
  }
  return dir;
}

function cli(args, env = process.env) {
  const r = spawnSync(process.execPath, [SCRIPT, ...args], { encoding: 'utf8', env });
  return { status: r.status, stdout: r.stdout, stderr: r.stderr };
}

const refusals = (stderr) => stderr.split('\n').filter((line) => line.startsWith('check-platform-version: refused: '));

test('this repository passes, with no tag and with the tag of its newest CHANGELOG.md release section', () => {
  const released = newestRelease(fs.readFileSync(path.join(REPO, 'CHANGELOG.md'), 'utf8'));
  assert.ok(released, 'CHANGELOG.md has no release section');

  const bare = cli([]);
  assert.equal(bare.status, 0, bare.stderr);
  assert.equal(
    bare.stdout,
    `check-platform-version: ok: package.json, apps/web/package.json, their package-lock.json files and CHANGELOG.md's newest release section read ${released}\n`,
  );

  const tagged = cli([`platform-v${released}`]);
  assert.equal(tagged.status, 0, tagged.stderr);
  assert.ok(tagged.stdout.startsWith(`check-platform-version: ok: platform-v${released}: `), tagged.stdout);
});

test('a tree whose two manifests, lock files and newest release section agree passes, with no tag and with its tag', () => {
  const dir = tree({ root: '1.1.0', web: '1.1.0', releases: ['1.1.0', '1.0.0'] });

  const bare = cli(['--root', dir]);
  assert.equal(bare.status, 0, bare.stderr);
  assert.equal(
    bare.stdout,
    "check-platform-version: ok: package.json, apps/web/package.json, their package-lock.json files and CHANGELOG.md's newest release section read 1.1.0\n",
  );
  assert.equal(bare.stderr, '');

  const tagged = cli(['--root', dir, 'platform-v1.1.0']);
  assert.equal(tagged.status, 0, tagged.stderr);
  assert.equal(
    tagged.stdout,
    "check-platform-version: ok: platform-v1.1.0: package.json, apps/web/package.json, their package-lock.json files and CHANGELOG.md's newest release section read 1.1.0\n",
  );
});

test('a release section opened without setting the manifests is refused: [1.1.0] over two manifests at 1.0.0', () => {
  const dir = tree({ root: '1.0.0', web: '1.0.0', releases: ['1.1.0', '1.0.0'] });

  const r = cli(['--root', dir]);
  assert.equal(r.status, 1);
  assert.equal(r.stdout, '');
  assert.deepEqual(refusals(r.stderr), [
    "check-platform-version: refused: CHANGELOG.md's newest release section is [1.1.0] and package.json reads 1.0.0; " +
      'the commit that opens the [1.1.0] section sets package.json and apps/web/package.json to 1.1.0',
  ]);
});

test('an apps/web/package.json version other than the root package.json version is refused', () => {
  const dir = tree({ root: '1.1.0', web: '1.0.0', releases: ['1.1.0'] });

  const r = cli(['--root', dir]);
  assert.equal(r.status, 1);
  assert.deepEqual(refusals(r.stderr), [
    'check-platform-version: refused: apps/web/package.json reads 1.0.0 and package.json reads 1.1.0; set both to the platform version',
  ]);
});

test('an apps/web/package-lock.json left at the release before is refused, one line for each of its two versions', () => {
  const dir = tree({
    root: '2.0.0',
    web: '2.0.0',
    releases: ['2.0.0', '1.0.0'],
    files: { 'apps/web/package-lock.json': webLock('1.0.0', '1.0.0') },
  });

  const r = cli(['--root', dir]);
  assert.equal(r.status, 1);
  assert.equal(r.stdout, '');
  assert.deepEqual(refusals(r.stderr), [
    'check-platform-version: refused: apps/web/package-lock.json "version" reads 1.0.0 and package.json reads 2.0.0; ' +
      'set it to the platform version',
    'check-platform-version: refused: apps/web/package-lock.json "packages" > "" > "version" reads 1.0.0 and ' +
      'package.json reads 2.0.0; set it to the platform version',
  ]);

  const tagged = cli(['--root', dir, 'platform-v2.0.0']);
  assert.equal(tagged.status, 1);
  assert.deepEqual(refusals(tagged.stderr), refusals(r.stderr));
});

test('each of the five lock file versions is refused on its own, and named', () => {
  const ok = '1.0.0';
  const cases = [
    ['apps/web/package-lock.json', webLock('1.1.0', ok), '"version"'],
    ['apps/web/package-lock.json', webLock(ok, '1.1.0'), '"packages" > "" > "version"'],
    ['package-lock.json', rootLock('1.1.0', ok, ok), '"version"'],
    ['package-lock.json', rootLock(ok, '1.1.0', ok), '"packages" > "" > "version"'],
    ['package-lock.json', rootLock(ok, ok, '1.1.0'), '"packages" > "apps/web" > "version"'],
  ];
  for (const [rel, text, place] of cases) {
    const r = cli(['--root', tree({ files: { [rel]: text } })]);
    assert.equal(r.status, 1, `${rel} ${place}: ${r.stderr}`);
    assert.deepEqual(refusals(r.stderr), [
      `check-platform-version: refused: ${rel} ${place} reads 1.1.0 and package.json reads 1.0.0; set it to the platform version`,
    ]);
  }
});

test('a tag naming another version than package.json is refused: platform-v1.1.0 on a tree at 1.0.0', () => {
  const dir = tree();

  const r = cli(['--root', dir, 'platform-v1.1.0']);
  assert.equal(r.status, 1);
  assert.deepEqual(refusals(r.stderr), [
    'check-platform-version: refused: platform-v1.1.0: package.json reads 1.0.0; tag a platform release from the commit ' +
      'whose package.json, apps/web/package.json and newest CHANGELOG.md release section read 1.1.0',
  ]);
});

test('a tag is compared as written: platform-v01.0.0 does not match 1.0.0', () => {
  const r = cli(['--root', tree(), 'platform-v01.0.0']);
  assert.equal(r.status, 1);
  assert.equal(refusals(r.stderr).length, 1);
  assert.match(r.stderr, /refused: platform-v01\.0\.0: package\.json reads 1\.0\.0;/);
});

test('a tag that is not platform-vX.Y.Z is refused', () => {
  const dir = tree();
  for (const tag of [
    'v1.0.0',
    '1.0.0',
    'platform-v1.0',
    'platform-v1.0.0.1',
    'platform-v1.0.0-rc.1',
    'platform-v1.0.0+build.7',
    'sdk-ts-v1.0.0',
    'refs/tags/platform-v1.0.0',
    'platform-v1.0.0 ',
  ]) {
    const r = cli(['--root', dir, tag]);
    assert.equal(r.status, 1, `${JSON.stringify(tag)}: ${r.stderr}`);
    assert.deepEqual(refusals(r.stderr), [
      `check-platform-version: refused: ${tag}: a platform release tag is exactly platform-vX.Y.Z, three numbers and no suffix`,
    ]);
  }
});

test('each disagreement is reported on its own refused line', () => {
  const dir = tree({ root: '1.1.0', web: '1.0.0', releases: ['1.0.0'] });

  const r = cli(['--root', dir, 'platform-v1.2.0']);
  assert.equal(r.status, 1);
  const lines = refusals(r.stderr);
  assert.equal(lines.length, 3, r.stderr);
  assert.match(lines[0], /apps\/web\/package\.json reads 1\.0\.0 and package\.json reads 1\.1\.0/);
  assert.match(lines[1], /newest release section is \[1\.0\.0\] and package\.json reads 1\.1\.0/);
  assert.match(lines[2], /platform-v1\.2\.0: package\.json reads 1\.1\.0/);
});

test('the newest release section is the first heading after [Unreleased], outside fenced code blocks', () => {
  assert.equal(newestRelease(changelog('1.1.0', '1.0.0')), '1.1.0');
  assert.equal(newestRelease('# Changelog\n\n## [unreleased]\n\n## [1.0.0] - 2026-06-01\n'), '1.0.0');
  assert.equal(newestRelease('## [1.0.0] - 2026-06-01\r\n'), '1.0.0');
  assert.equal(
    newestRelease(
      [
        '## [Unreleased]',
        '',
        '```markdown',
        '## [9.9.9] - 2026-01-01',
        '```',
        '',
        '~~~~',
        '## [8.8.8] - 2026-01-01',
        '```',
        '~~~~',
        '',
        '## [1.0.0] - 2026-06-01',
      ].join('\n'),
    ),
    '1.0.0',
  );
  assert.equal(newestRelease('## [Unreleased]\n\n### Added — a change\n'), null);
  assert.equal(newestRelease('## [Unreleased]\n\n### [1.0.0]\n'), null);
});

test('a file that cannot be read or parsed, a manifest or lock file entry with no version, or a changelog with no release section exits 2', () => {
  const cases = [
    [{ 'apps/web/package.json': null }, /cannot read apps\/web\/package\.json: ENOENT/],
    [{ 'package.json': null }, /cannot read package\.json: ENOENT/],
    [{ 'CHANGELOG.md': null }, /cannot read CHANGELOG\.md: ENOENT/],
    [{ 'package.json': '{"version": "1.0.0",' }, /package\.json is not JSON/],
    [{ 'package.json': '{"name": "agent-identity-management"}' }, /package\.json carries no "version" string/],
    [{ 'apps/web/package.json': '{"version": 1}' }, /apps\/web\/package\.json carries no "version" string/],
    [{ 'apps/web/package.json': '{"version": ""}' }, /apps\/web\/package\.json carries no "version" string/],
    [{ 'package.json': 'null' }, /package\.json carries no "version" string/],
    [{ 'package-lock.json': null }, /cannot read package-lock\.json: ENOENT/],
    [{ 'apps/web/package-lock.json': null }, /cannot read apps\/web\/package-lock\.json: ENOENT/],
    [{ 'apps/web/package-lock.json': '{' }, /apps\/web\/package-lock\.json is not JSON/],
    [{ 'apps/web/package-lock.json': 'null' }, /apps\/web\/package-lock\.json "version" is not a version string/],
    [
      { 'apps/web/package-lock.json': '{"version": "1.0.0"}' },
      /apps\/web\/package-lock\.json "packages" > "" > "version" is not a version string/,
    ],
    [
      { 'package-lock.json': '{"version": "1.0.0", "packages": {"": {"version": "1.0.0"}}}' },
      /: package-lock\.json "packages" > "apps\/web" > "version" is not a version string/,
    ],
    [{ 'CHANGELOG.md': '# Changelog\n\n## [Unreleased]\n' }, /CHANGELOG\.md has no release section/],
  ];
  for (const [files, message] of cases) {
    const dir = tree({ files });
    const r = cli(['--root', dir, 'platform-v1.0.0']);
    assert.equal(r.status, 2, `${JSON.stringify(files)}: ${r.stderr}`);
    assert.match(r.stderr, message);
    assert.equal(r.stdout, '');
    assert.deepEqual(refusals(r.stderr), []);
  }
});

test('arguments the check cannot use exit 2 with the usage line', () => {
  const dir = tree();
  for (const args of [
    ['--root', dir, 'platform-v1.0.0', 'platform-v1.0.0'],
    ['--root', dir, '--tag', 'platform-v1.0.0'],
    ['--root', dir, ''],
    ['--root'],
  ]) {
    const r = cli(args);
    assert.equal(r.status, 2, `${JSON.stringify(args)}: ${r.stderr}`);
    assert.equal(r.stderr, 'usage: node scripts/check-platform-version.mjs [--root <dir>] [platform-vX.Y.Z]\n');
  }
});

test('the tag comes from the argument alone: GITHUB_REF_NAME naming another ref changes nothing', () => {
  const dir = tree();
  for (const ref of ['sdk-ts-v9.9.9', 'platform-v9.9.9', 'main']) {
    const r = cli(['--root', dir], { ...process.env, GITHUB_REF_NAME: ref });
    assert.equal(r.status, 0, `${ref}: ${r.stderr}`);
  }
});

test('check() returns the status and the lines the command prints', () => {
  const dir = tree({ releases: ['1.1.0', '1.0.0'] });
  const result = check({ root: dir, tag: 'platform-v1.0.0' });
  assert.equal(result.status, 1);
  assert.deepEqual(result.stdout, []);
  assert.equal(result.stderr.length, 1);
  assert.equal(check({ root: tree() }).status, 0);
});
