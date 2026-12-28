import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { spawnSync } from 'child_process';
import { createHash } from 'crypto';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'fs';
import { tmpdir } from 'os';
import { dirname, join } from 'path';

/**
 * docs/claims.json gives each statement README.md and docs/server-features.md
 * make about what the product does an id and the test that proves it, and
 * scripts/check-claims.mjs holds the three together. The first block runs that
 * check on this repository, and holds the commands the index gives for its
 * suites to the CI workflow. The rest plant one fault at a time in a small
 * repository made for the test and expect the check to name the claim.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const CHECKER = join(REPO_ROOT, 'scripts', 'check-claims.mjs');

function check(root: string) {
  const { status, stdout, stderr } = spawnSync(process.execPath, [CHECKER, '--root', root], { encoding: 'utf8' });
  return { status, stdout, stderr };
}

describe('the claims index of this repository', () => {
  it('holds, and the check prints the count of claims', () => {
    const { status, stdout, stderr } = check(REPO_ROOT);
    expect(stderr).toBe('');
    expect(status).toBe(0);
    expect(stdout).toMatch(
      /^claims: \d+ \(\d+ proven, \d+ unproven\)(; (does|blocks|records|integrates): \d+ \(\d+ proven, \d+ unproven\)){4}\n$/,
    );
  });

  // A suite's command is what the check reads to tell whether a proof is run, so it has to be the
  // command a test job runs, in that folder.
  it('names, for each suite of its proofs, a command one job of the CI workflow runs in that folder', () => {
    const jobs = readFileSync(join(REPO_ROOT, '.github', 'workflows', 'ci.yml'), 'utf8').split(/^ {2}(?=[\w-]+:\s*$)/m);
    const { suites, claims } = JSON.parse(readFileSync(join(REPO_ROOT, 'docs', 'claims.json'), 'utf8')) as {
      suites: { path: string; command: string }[];
      claims: { proof: { path: string } | null }[];
    };
    for (const { proof } of claims) {
      if (proof) expect(suites.filter(({ path }) => proof.path.startsWith(`${path}/`)), proof.path).toHaveLength(1);
    }
    for (const { path, command } of suites) {
      const runs = jobs.filter((job) => job.includes(`working-directory: ${path}\n`) && job.includes(command));
      expect(runs, `${path}: ${command}`).toHaveLength(1);
    }
  });

  it('is held by a check that names no product', () => {
    expect(readFileSync(CHECKER, 'utf8')).not.toMatch(/\bAIM\b|agent.identity|server-features/i);
  });
});

const hash = (text: string) => `sha256:${createHash('sha256').update(text).digest('hex')}`;

interface Claim {
  id: string;
  page: string;
  kind: string;
  textHash: string;
  proof: { path: string; name: string } | null;
  reason?: string;
}

describe('a planted fault', () => {
  let root: string;
  let files: Record<string, string>;
  let index: {
    schemaVersion: number; pages: unknown[]; retiredIds: string[]; suites: { path: string; command: string }[]; claims: Claim[];
  };
  const JAVA = 'java/src/test/java/tool/ATest.java';

  const claim = (n: number, text: string, path: string, name: string, page = 'README.md'): Claim => ({
    id: `TOOL-DOC-00${n}`, page, kind: 'does', textHash: hash(text), proof: { path, name },
  });

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'claims-index-'));
    files = {
      'README.md': [
        '# Tool', '', 'A sentence outside the section.', '', '## What it does', '',
        '- Reads a file.<!--claim:TOOL-DOC-001--> Writes `a. B` to',
        '  a file.<!--claim:TOOL-DOC-002-->', '',
        '| Mode | Does |', '|---|---|', '| Local | Runs. Stops. |<!--claim:TOOL-DOC-003-->', '',
        'It says "One. Two." and ends.<!--claim:TOOL-DOC-004-->', '',
        '```', '- not a statement', '```', '', '## Other', '', '- Not read.', '',
      ].join('\n'),
      'docs/features.md': [
        '| Step | Check |', '|---|---|', '| 1 | Scope<!--claim:TOOL-DOC-005--> |', '| Name | not numbered |', '',
        'Prose here is not a claim.', '',
      ].join('\n'),
      'go/a_test.go': [
        'package a', '', 'import "testing"', '', '// func TestInAComment(t *testing.T) {}',
        'func TestReads(t *testing.T) {', '\topenIt(t)', '\tt.Log("t.Skip( } in a string")', '}', '',
      ].join('\n'),
      'go/helper_test.go': 'package a\n\nimport "testing"\n\nfunc openIt(t *testing.T) {\n\tt.Helper()\n}\n',
      'go/go.mod': 'module a\n',
      'py/pytest.ini': [
        '[pytest]', 'python_files = test_*.py', 'addopts =', '    -v', '    --strict-markers', '    -m "not integration"', '',
        'markers =', '    integration: needs a live server', '    slow: takes long', '',
      ].join('\n'),
      'py/conftest.py': 'import pytest\n\ncollect_ignore = ["test_old.py"]\n',
      'java/pom.xml': [
        '<project>', '  <build><plugins><plugin>', '    <artifactId>maven-surefire-plugin</artifactId>',
        '    <configuration>', '      <argLine>-Xshare:off</argLine>', '    </configuration>', '  </plugin></plugins></build>',
        '  <profiles><profile><id>release</id><properties><skipTests>true</skipTests></properties></profile></profiles>',
        '</project>', '',
      ].join('\n'),
      'ts/vitest.config.ts': [
        "export default {", "  test: {", "    include: ['**/*.test.ts'],", "    coverage: { include: ['src/**'] },", '  },', '};', '',
      ].join('\n'),
      'py/test_a.py': [
        'import pytest', '', '', '@pytest.fixture', 'def disk():', '    return 1', '', '',
        'class TestDisk:', '    def test_writes(self, disk):', '        """pytest.skip( in a docstring"""', '        assert disk', '',
      ].join('\n'),
      'java/src/test/java/tool/ATest.java': [
        'class ATest {', '    @BeforeEach', '    void setUp() {', '    }', '',
        '    @Test', '    @DisplayName("runs")', '    void runs() throws Exception {', '    }', '}', '',
      ].join('\n'),
      'ts/a.test.ts': [
        "describe('quotes', () => {", "  it('keeps a quotation whole', () => {", '    expect(/[\'"]/.test("it")).toBe(false);', '  });',
        "  it.each([1, 2])('scopes %i', () => {});", '});', '',
      ].join('\n'),
    };
    index = {
      schemaVersion: 1,
      pages: [
        { path: 'README.md', section: 'What it does', statements: ['list', 'table', 'prose'] },
        { path: 'docs/features.md', statements: ['list', 'numbered-rows'] },
      ],
      retiredIds: [],
      suites: [
        { path: 'go', command: 'go test -race ./...' },
        { path: 'py', command: 'python -m pytest -q' },
        { path: 'java', command: 'mvn -B test' },
        { path: 'ts', command: 'npx vitest run --reporter=default' },
      ],
      claims: [
        claim(1, 'Reads a file.', 'go/a_test.go', 'TestReads'),
        claim(2, 'Writes `a. B` to a file.', 'py/test_a.py', 'TestDisk::test_writes'),
        claim(3, '| Local | Runs. Stops. |', JAVA, 'runs'),
        claim(4, 'It says "One. Two." and ends.', 'ts/a.test.ts', 'keeps a quotation whole'),
        claim(5, '| 1 | Scope |', 'ts/a.test.ts', 'scopes %i', 'docs/features.md'),
      ],
    };
  });

  afterEach(() => rmSync(root, { recursive: true, force: true }));

  function run() {
    for (const [name, text] of Object.entries({ ...files, 'docs/claims.json': JSON.stringify(index) })) {
      mkdirSync(dirname(join(root, name)), { recursive: true });
      writeFileSync(join(root, name), text);
    }
    return check(root);
  }

  const edit = (file: string, from: string, to: string) => {
    expect(files[file]).toContain(from);
    files[file] = files[file].replace(from, to);
  };

  /** Moves a proof's file, and the claims that name it, to another path. */
  const move = (from: string, to: string) => {
    expect(files[from]).toBeDefined();
    files[to] = files[from];
    delete files[from];
    for (const entry of index.claims) if (entry.proof?.path === from) entry.proof.path = to;
  };

  const command = (suite: string, text: string) => {
    const found = index.suites.find(({ path }) => path === suite);
    expect(found).toBeDefined();
    found!.command = text;
  };

  it('is absent: the small repository passes, in Go, Python, Java and TypeScript', () => {
    expect(run()).toEqual({
      status: 0,
      stderr: '',
      stdout: 'claims: 5 (5 proven, 0 unproven); does: 5 (5 proven, 0 unproven); blocks: 0 (0 proven, 0 unproven); '
        + 'records: 0 (0 proven, 0 unproven); integrates: 0 (0 proven, 0 unproven)\n',
    });
  });

  it('is absent: a claim with proof null and a reason passes and counts as unproven', () => {
    index.claims[0] = { ...index.claims[0], kind: 'blocks', proof: null, reason: 'no test yet' };
    const { status, stdout } = run();
    expect(status).toBe(0);
    expect(stdout).toContain('claims: 5 (4 proven, 1 unproven)');
    expect(stdout).toContain('blocks: 1 (0 proven, 1 unproven)');
  });

  const SOUND: [string, () => void][] = [
    ['a Python test with a mark the configuration does not leave out', () => edit('py/test_a.py', '    def test_writes', '    @pytest.mark.slow\n    def test_writes')],
    ['a Python suite run with a mark expression the test meets', () => {
      edit('py/test_a.py', 'class TestDisk', '@pytest.mark.slow\nclass TestDisk');
      command('py', 'python -m pytest -q -m "slow and not integration" -k "writes or reads"');
    }],
    ['a Go file with a build tag its suite passes', () => {
      edit('go/a_test.go', 'package a', '//go:build integration && !windows\n\npackage a');
      command('go', 'go test -tags=integration -run "^Test(Reads|Writes)$" ./...');
    }],
    ['a Java suite run with a class pattern the test meets', () => command('java', "mvn -B test -Dtest='tool.*Test,other.*Test,!LiveTest'")],
    ['a Java test with a tag the suite runs', () => {
      edit(JAVA, '    @Test', '    @Tag("unit")\n    @Test');
      command('java', 'mvn -B test -Dgroups=unit -DexcludedGroups=live');
    }],
    ['a TypeScript suite run through a package script', () => {
      files['ts/package.json'] = JSON.stringify({ scripts: { test: 'vitest run --exclude other.test.ts' } });
      command('ts', 'npm test -- --reporter=json');
    }],
  ];

  it.each(SOUND)('is absent: %s passes', (_name, arrange) => {
    arrange();
    expect(run()).toMatchObject({ status: 0, stderr: '' });
  });

  const FAULTS: [string, () => void, RegExp][] = [
    ['a statement with no id', () => edit('README.md', '<!--claim:TOOL-DOC-004-->', ''), /README\.md:14: the statement has no id: "It says/],
    ['a sentence added to a claimed item', () => edit('README.md', 'Reads a file.<', 'Deletes a file. Reads a file.<'), /README\.md:7: the statement has no id: "Deletes a file\."/],
    ['a new numbered row with no id', () => edit('docs/features.md', '| Name |', '| 2 |'), /docs\/features\.md:4: the statement has no id/],
    ['an id the index does not hold', () => { index.claims.pop(); }, /TOOL-DOC-005: the id is missing from docs\/claims\.json/],
    ['an id on no page', () => { index.claims.push({ ...index.claims[0], id: 'TOOL-DOC-006' }); }, /TOOL-DOC-006: the id is on no page/],
    ['an id beside text that is not read', () => edit('docs/features.md', 'not a claim.', 'not a claim.<!--claim:TOOL-DOC-006-->'), /TOOL-DOC-006: the id is not beside a statement/],
    ['wording changed without its hash', () => edit('README.md', 'Reads a file.', 'Reads any file.'), /README\.md:7: TOOL-DOC-001: the text hash differs/],
    ['an id reused on a page', () => edit('README.md', 'TOOL-DOC-002', 'TOOL-DOC-001'), /TOOL-DOC-001: the id is reused: README\.md:7 has it/],
    ['an id reused in the index', () => { index.claims.push(index.claims[0]); }, /TOOL-DOC-001: the id is reused: the index lists it twice/],
    ['a retired id', () => { index.retiredIds.push('TOOL-DOC-001'); }, /TOOL-DOC-001: the id is reused: it is listed under retiredIds/],
    ['a kind that is not one of the four', () => { index.claims[0].kind = 'claims'; }, /TOOL-DOC-001: kind must be one of/],
    ['proof null with no reason', () => { index.claims[0].proof = null; }, /TOOL-DOC-001: a claim with proof null needs a reason/],
    ['a proof file that is gone', () => { delete files['py/test_a.py']; }, /TOOL-DOC-002: .*does not exist: there is no such file/],
    ['a Go test that is gone', () => edit('go/a_test.go', 'func TestReads', 'func TestOther'), /TOOL-DOC-001: .*"TestReads" in go\/a_test\.go does not exist/],
    ['a Go test only a comment names', () => { index.claims[0].proof!.name = 'TestInAComment'; }, /TOOL-DOC-001: .*does not exist/],
    ['a Go test that skips', () => edit('go/a_test.go', '\topenIt(t)', '\tt.Skip("later")'), /TOOL-DOC-001: .*is skipped: it calls skip/],
    ['a Go helper in another file that skips', () => edit('go/helper_test.go', 't.Helper()', 't.SkipNow()'), /TOOL-DOC-001: .*is skipped: its helper openIt calls skip/],
    ['a Go file behind a build tag', () => edit('go/a_test.go', 'package a', '//go:build integration\n\npackage a'), /TOOL-DOC-001: .*build tag/],
    ['a Python test that is gone', () => edit('py/test_a.py', 'def test_writes', 'def test_other'), /TOOL-DOC-002: .*does not exist/],
    ['a Python test with a skip marker', () => edit('py/test_a.py', '    def test_writes', '    @pytest.mark.skipif(\n        True, reason="x")\n    def test_writes'), /TOOL-DOC-002: .*skip marker/],
    ['a Python class with a skip marker', () => edit('py/test_a.py', 'class TestDisk', '@pytest.mark.skip\nclass TestDisk'), /TOOL-DOC-002: .*skip marker/],
    ['a Python fixture that skips', () => edit('py/test_a.py', '    return 1', '    pytest.skip("no disk")'), /TOOL-DOC-002: .*its helper disk calls skip/],
    ['a Python file that skips on import', () => edit('py/test_a.py', 'import pytest\n', 'import pytest\n\ndisk_lib = pytest.importorskip("disk")\n'), /TOOL-DOC-002: .*when it is imported/],
    ['a Java test that is disabled', () => edit(JAVA, '    @Test', '    @Disabled("later")\n    @Test'), /TOOL-DOC-003: .*skip marker/],
    ['a Java class that is disabled', () => edit(JAVA, 'class ATest', '@Disabled\nclass ATest'), /TOOL-DOC-003: .*skip marker covers its class/],
    ['a Java set-up that assumes', () => edit(JAVA, 'void setUp() {', 'void setUp() {\n        assumeTrue(ready);'), /TOOL-DOC-003: .*its helper setUp calls skip/],
    ['a Java method that is not a test', () => edit(JAVA, '    @Test\n', ''), /TOOL-DOC-003: .*does not exist/],
    ['a TypeScript test that is gone', () => edit('ts/a.test.ts', 'keeps a quotation whole', 'keeps it'), /TOOL-DOC-004: .*does not exist/],
    ['a TypeScript test that is skipped', () => edit('ts/a.test.ts', "it('keeps", "it.skip('keeps"), /TOOL-DOC-004: .*skip marker/],
    ['a TypeScript suite that is skipped', () => edit('ts/a.test.ts', 'describe(', 'describe.skip('), /TOOL-DOC-005: .*skip marker/],
    ['a TypeScript test beside one marked only', () => edit('ts/a.test.ts', 'it.each', 'it.only.each'), /TOOL-DOC-004: .*marked only/],
    // What a runner's configuration, or the command a suite is run with, leaves out.
    ['a proof under no suite', () => { index.suites.shift(); }, /TOOL-DOC-001: .*is not run: its file is under no suite/],
    ['a suite whose command does not run its tests', () => command('go', 'go vet ./...'), /TOOL-DOC-001: .*is not run: the command of its suite/],
    ['a suite folder that is gone', () => { index.suites.push({ path: 'rust', command: 'cargo test' }); }, /docs\/claims\.json: the suite rust: there is no such folder/],
    ['a Python test with a mark the configuration leaves out', () => edit('py/test_a.py', '    def test_writes', '    @pytest.mark.integration\n    def test_writes'), /TOOL-DOC-002: .*is not run: -m "not integration" in py\/pytest\.ini leaves it out/],
    ['a Python class with a mark the configuration leaves out', () => edit('py/test_a.py', 'class TestDisk', '@pytest.mark.integration\nclass TestDisk'), /TOOL-DOC-002: .*is not run: -m "not integration" in py\/pytest\.ini/],
    ['a Python class whose pytestmark the configuration leaves out', () => edit('py/test_a.py', 'class TestDisk:', 'class TestDisk:\n    pytestmark = pytest.mark.integration\n'), /TOOL-DOC-002: .*is not run: -m "not integration" in py\/pytest\.ini/],
    ['a Python file whose pytestmark the configuration leaves out', () => edit('py/test_a.py', 'import pytest\n', 'import pytest\n\npytestmark = [\n    pytest.mark.slow,\n    pytest.mark.integration,\n]\n'), /TOOL-DOC-002: .*is not run: -m "not integration" in py\/pytest\.ini/],
    ['a Python test a configured name expression leaves out', () => edit('py/pytest.ini', '-m "not integration"', '-k "not writes"'), /TOOL-DOC-002: .*is not run: -k "not writes" in py\/pytest\.ini/],
    ['a Python file the configuration ignores', () => edit('py/pytest.ini', '-m "not integration"', '--ignore=test_a.py'), /TOOL-DOC-002: .*is not run: --ignore test_a\.py in py\/pytest\.ini/],
    ['a Python test the configuration deselects', () => edit('py/pytest.ini', '-m "not integration"', '--deselect test_a.py::TestDisk'), /TOOL-DOC-002: .*is not run: --deselect test_a\.py::TestDisk in py\/pytest\.ini/],
    ['a Python file outside the configured test paths', () => edit('py/pytest.ini', '[pytest]', '[pytest]\ntestpaths = unit other'), /TOOL-DOC-002: .*is not run: its file is outside the testpaths of py\/pytest\.ini/],
    ['a Python file the configured file names leave out', () => edit('py/pytest.ini', 'python_files = test_*.py', 'python_files = check_*.py'), /TOOL-DOC-002: .*is not run: python_files in py\/pytest\.ini/],
    ['a Python class the configured class names leave out', () => edit('py/pytest.ini', '[pytest]', '[pytest]\npython_classes = Check*'), /TOOL-DOC-002: .*is not run: python_classes in py\/pytest\.ini/],
    ['a Python mark left out in pyproject.toml', () => {
      delete files['py/pytest.ini'];
      files['py/pyproject.toml'] = '[project]\nname = "a"\n\n[tool.pytest.ini_options]\naddopts = [\n    "-q",\n    "-m", "not integration",\n]\n';
      edit('py/test_a.py', '    def test_writes', '    @pytest.mark.integration\n    def test_writes');
    }, /TOOL-DOC-002: .*is not run: -m "not integration" in py\/pyproject\.toml/],
    ['a Python mark left out in setup.cfg', () => {
      delete files['py/pytest.ini'];
      files['py/setup.cfg'] = '[metadata]\nname = a\n\n[tool:pytest]\naddopts = -m "not integration"\n';
      edit('py/test_a.py', '    def test_writes', '    @pytest.mark.integration\n    def test_writes');
    }, /TOOL-DOC-002: .*is not run: -m "not integration" in py\/setup\.cfg/],
    ['a Python mark the suite command leaves out', () => {
      edit('py/pytest.ini', '-m "not integration"', '');
      edit('py/test_a.py', '    def test_writes', '    @pytest.mark.integration\n    def test_writes');
      command('py', "python -m pytest -q -m 'not integration'");
    }, /TOOL-DOC-002: .*is not run: -m "not integration" in the command of its suite/],
    ['a Python suite run on other files', () => command('py', 'python -m pytest -q test_b.py'), /TOOL-DOC-002: .*is not run: the command of its suite names other files/],
    ['a Python file conftest ignores', () => edit('py/conftest.py', '"test_old.py"', '"test_old.py", "test_a.py"'), /TOOL-DOC-002: .*is not run: collect_ignore in py\/conftest\.py/],
    ['a Python file a conftest pattern ignores', () => edit('py/conftest.py', 'collect_ignore = ["test_old.py"]', 'collect_ignore_glob = ["test_[a-c].py"]'), /TOOL-DOC-002: .*is not run: collect_ignore_glob in py\/conftest\.py/],
    ['a Python conftest hook that can skip', () => edit('py/conftest.py', 'collect_ignore', 'def pytest_collection_modifyitems(config, items):\n    for item in items:\n        item.add_marker(pytest.mark.skip(reason="no server"))\n\n\ncollect_ignore'), /TOOL-DOC-002: .*is skipped: the hook pytest_collection_modifyitems in py\/conftest\.py/],
    ['a Go file behind an old build tag', () => edit('go/a_test.go', 'package a', '// +build integration\n\npackage a'), /TOOL-DOC-001: .*build tag/],
    ['a Go file behind a build tag its suite does not pass', () => {
      edit('go/a_test.go', 'package a', '//go:build integration && e2e\n\npackage a');
      command('go', 'go test -tags integration ./...');
    }, /TOOL-DOC-001: .*build tag/],
    ['a Go file its name limits to one platform', () => move('go/a_test.go', 'go/a_windows_test.go'), /TOOL-DOC-001: .*is not run: its file name limits it to windows/],
    ['a Go file in a folder go leaves out', () => {
      move('go/a_test.go', 'go/testdata/a_test.go');
      move('go/helper_test.go', 'go/testdata/helper_test.go');
    }, /TOOL-DOC-001: .*is not run: go leaves out the folder testdata/],
    ['a Go file in no module', () => { delete files['go/go.mod']; }, /TOOL-DOC-001: .*is not run: its file is in no Go module/],
    ['a Go package whose TestMain runs no test', () => edit('go/helper_test.go', 'func openIt', 'func TestMain(m *testing.M) {\n\tos.Exit(0)\n}\n\nfunc openIt'), /TOOL-DOC-001: .*is not run: TestMain in its package does not call Run/],
    ['a Go suite run on other test names', () => command('go', 'go test -run "^TestWrites" ./...'), /TOOL-DOC-001: .*is not run: -run "\^TestWrites" in the command of its suite/],
    ['a Go suite that skips the test by name', () => command('go', 'go test -skip=Reads ./...'), /TOOL-DOC-001: .*is not run: -skip "Reads" in the command of its suite/],
    ['a Go suite run on other packages', () => command('go', 'go test ./other/...'), /TOOL-DOC-001: .*is not run: the command of its suite names other packages/],
    ['a Java build that skips its tests', () => edit('java/pom.xml', '<argLine>', '<skipTests>true</skipTests><argLine>'), /TOOL-DOC-003: .*is not run: java\/pom\.xml sets skipTests/],
    ['a Java build that lets a failing test pass', () => edit('java/pom.xml', '<argLine>', '<testFailureIgnore>true</testFailureIgnore><argLine>'), /TOOL-DOC-003: .*java\/pom\.xml sets testFailureIgnore/],
    ['a Java class the build excludes', () => edit('java/pom.xml', '<argLine>', '<excludes><exclude>**/ATest.java</exclude></excludes><argLine>'), /TOOL-DOC-003: .*is not run: excludes in java\/pom\.xml/],
    ['a Java class the build does not include', () => edit('java/pom.xml', '<argLine>', '<includes><include>**/*IT.java</include></includes><argLine>'), /TOOL-DOC-003: .*is not run: includes in java\/pom\.xml/],
    ['a Java tag the build excludes', () => {
      edit('java/pom.xml', '<argLine>', '<excludedGroups>live</excludedGroups><argLine>');
      edit(JAVA, '    @Test', '    @Tag("live")\n    @Test');
    }, /TOOL-DOC-003: .*is not run: excludedGroups in java\/pom\.xml/],
    ['a Java class tag the suite does not run', () => {
      edit(JAVA, 'class ATest', '@Tag("slow")\nclass ATest');
      command('java', 'mvn -B test -Dgroups=unit');
    }, /TOOL-DOC-003: .*is not run: groups in the command of its suite/],
    ['a Java class whose name the build does not run', () => move(JAVA, 'java/src/test/java/tool/ACheck.java'), /TOOL-DOC-003: .*is not run: its file name is none the build runs/],
    ['a Java file outside the test sources', () => move(JAVA, 'java/checks/ATest.java'), /TOOL-DOC-003: .*is not run: its file is outside java\/src\/test\/java/],
    ['a Java suite run on other classes', () => command('java', "mvn -B test -Dtest='other.*Test,tool.B*Test'"), /TOOL-DOC-003: .*is not run: -Dtest in the command of its suite/],
    ['a Java suite that leaves the class out', () => command('java', "mvn -B test -Dtest='tool.*Test,!ATest'"), /TOOL-DOC-003: .*is not run: -Dtest in the command of its suite/],
    ['a Java suite run with tests skipped', () => command('java', 'mvn -B package -DskipTests'), /TOOL-DOC-003: .*is not run: -DskipTests in the command of its suite/],
    ['a TypeScript file the configuration does not include', () => edit('ts/vitest.config.ts', "include: ['**/*.test.ts'],", "include: ['src/**/*.test.ts'],"), /TOOL-DOC-004: .*is not run: include in ts\/vitest\.config\.ts/],
    ['a TypeScript file the configuration excludes', () => edit('ts/vitest.config.ts', "include: ['**/*.test.ts'],", "include: ['**/*.test.ts'],\n    exclude: ['**/node_modules/**', '**/a.test.ts'],"), /TOOL-DOC-004: .*is not run: exclude in ts\/vitest\.config\.ts/],
    ['a TypeScript file the suite command excludes', () => command('ts', 'npx vitest run --exclude a.test.ts'), /TOOL-DOC-004: .*is not run: --exclude a\.test\.ts in the command of its suite/],
    ['a TypeScript suite run on other files', () => command('ts', 'npx vitest run --reporter=default b.test'), /TOOL-DOC-004: .*is not run: the command of its suite names other files/],
    ['a TypeScript suite run on other test names', () => command('ts', 'npx vitest run -t scopes'), /TOOL-DOC-004: .*is not run: -t "scopes" in the command of its suite/],
    ['a TypeScript file a package script excludes', () => {
      files['ts/package.json'] = JSON.stringify({ scripts: { test: 'vitest run --exclude=a.test.ts' } });
      command('ts', 'npm run test');
    }, /TOOL-DOC-004: .*is not run: --exclude a\.test\.ts in the command of its suite/],
  ];

  it.each(FAULTS)('%s fails the check, which prints no count', (_name, plant, finding) => {
    plant();
    const { status, stdout, stderr } = run();
    expect(stderr).toMatch(finding);
    expect(status).toBe(1);
    expect(stdout).toBe('');
  });

  it('that leaves the index unreadable exits 2', () => {
    files['README.md'] = '';
    index.schemaVersion = 2;
    expect(run().status).toBe(2);
  });
});
