import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'fs';
import { tmpdir } from 'os';
import { join } from 'path';
import { spawnSync } from 'child_process';
import { load } from 'js-yaml';

/**
 * The "Verify publish" step of each publish job in release.yml outlasts a slow registry.
 *
 * The run of tag sdk-ts-v1.4.0 (27 Dec 2026) went red on a publish that had
 * succeeded: the step stopped asking after about 120 seconds and the registry
 * recorded the version about half a minute later. These cases run each step's
 * own script with `npm`, `curl`, `mvn` and `sleep` replaced by stubs, so they
 * reach no network and wait for nothing. The window is the sum of the seconds
 * the script asked `sleep` for before it gave up, whatever form its loop has.
 */

const MIN_WINDOW_SECONDS = 600;

const REPO_ROOT = join(__dirname, '..', '..', '..');
const STEP_NAME = 'Verify publish';

interface Step {
  name?: string;
  run?: string;
}
interface Job {
  defaults?: { run?: { 'working-directory'?: string } };
  steps?: Step[];
}

const workflow = load(
  readFileSync(join(REPO_ROOT, '.github', 'workflows', 'release.yml'), 'utf-8'),
) as { jobs: Record<string, Job> };

const PUBLISH_JOBS = ['publish-python', 'publish-npm', 'publish-java'];

// The registry shows the version once `sleep` was asked for VISIBLE_AFTER seconds in all.
const PRELUDE = `#!/bin/sh
slept=$(cat "$CASE_DIR/slept")
visible() { [ "$slept" -ge "$VISIBLE_AFTER" ]; }
`;

const STUBS: Record<string, string> = {
  sleep: `${PRELUDE}echo $((slept + $1)) > "$CASE_DIR/slept"
`,
  mvn: `#!/bin/sh
echo 9.9.9
`,
  // Without an answer curl prints 000 for %{http_code} and exits 7.
  curl: `${PRELUDE}for last; do :; done
echo "$last" >> "$CASE_DIR/reads"
if [ "$slept" -lt "$NO_ANSWER_BEFORE" ]; then printf 000; exit 7; fi
if visible; then printf 200; else printf 404; fi
`,
  // One line per read: the cache directory it names, and how many entries that directory holds.
  // It stores a file there, as npm stores the answer.
  npm: `${PRELUDE}args="$*"
cache=
while [ $# -gt 0 ]; do
  case "$1" in
    --cache) cache="$2" ;;
    --cache=*) cache="\${1#--cache=}" ;;
  esac
  shift
done
held=none
if [ -n "$cache" ]; then held=$(ls -A "$cache" | wc -l | tr -d ' '); touch "$cache/answer"; fi
echo "$slept $held $cache" >> "$CASE_DIR/reads"
if ! visible; then echo "npm error code E404" >&2; exit 1; fi
case "$args" in
  *dist.attestations*)
    if [ "$slept" -lt "$ATTESTATION_READ_FAILS_BEFORE" ]; then echo "npm error code ECONNRESET" >&2; exit 1; fi
    printf '%s' "$ATTESTATIONS" ;;
  *) echo 9.9.9 ;;
esac
`,
};

// A case starts up to a few hundred stub processes; vitest's 5 seconds are too few on a busy machine.
vi.setConfig({ testTimeout: 60_000 });

let scratch = '';
let caseCount = 0;

beforeAll(() => {
  scratch = mkdtempSync(join(tmpdir(), 'release-verify-publish-'));
  mkdirSync(join(scratch, 'bin'));
  for (const [name, text] of Object.entries(STUBS)) {
    writeFileSync(join(scratch, 'bin', name), text, { mode: 0o755 });
  }
});

afterAll(() => {
  if (scratch !== '') rmSync(scratch, { recursive: true, force: true });
});

function verifyScript(jobId: string): string {
  const steps = (workflow.jobs[jobId]?.steps ?? []).filter((s) => s.name === STEP_NAME);
  expect(steps.length, `${jobId} must have exactly one "${STEP_NAME}" step`).toBe(1);
  return steps[0].run ?? '';
}

interface Registry {
  /** Seconds of waiting after which the version is visible; undefined means never. */
  visibleAfter?: number;
  attestations?: string;
  noAnswerBefore?: number;
  attestationReadFailsBefore?: number;
}

function runVerify(jobId: string, registry: Registry) {
  const caseDir = join(scratch, `case-${++caseCount}`);
  mkdirSync(join(caseDir, 'tmp'), { recursive: true });
  writeFileSync(join(caseDir, 'slept'), '0\n');
  const script = join(caseDir, 'verify.sh');
  writeFileSync(script, verifyScript(jobId));
  // `bash -e` is how a runner starts a run step that names no shell.
  const result = spawnSync('bash', ['-e', script], {
    cwd: join(REPO_ROOT, workflow.jobs[jobId].defaults?.run?.['working-directory'] ?? '.'),
    encoding: 'utf-8',
    env: {
      PATH: `${join(scratch, 'bin')}:${process.env.PATH ?? ''}`,
      TMPDIR: join(caseDir, 'tmp'),
      CASE_DIR: caseDir,
      VISIBLE_AFTER: String(registry.visibleAfter ?? 999999999),
      ATTESTATIONS: registry.attestations ?? '',
      NO_ANSWER_BEFORE: String(registry.noAnswerBefore ?? 0),
      ATTESTATION_READ_FAILS_BEFORE: String(registry.attestationReadFailsBefore ?? 0),
    },
  });
  if (result.error) throw result.error;
  const readsFile = join(caseDir, 'reads');
  return {
    status: result.status,
    output: `${result.stdout}${result.stderr}`,
    waited: Number(readFileSync(join(caseDir, 'slept'), 'utf-8')),
    reads: existsSync(readsFile) ? readFileSync(readsFile, 'utf-8').trim().split('\n') : [],
  };
}

/** The run in which the version never appears, once per job: several cases read it. */
const neverAppears = new Map<string, ReturnType<typeof runVerify>>();
function runNeverAppears(jobId: string) {
  const run = neverAppears.get(jobId) ?? runVerify(jobId, {});
  neverAppears.set(jobId, run);
  return run;
}

const ATTESTED = '{"provenance":{"predicateType":"https://slsa.dev/provenance/v1"}}';

describe('release.yml: "Verify publish" outlasts a slow registry', () => {
  it('the jobs held here are every job that has a "Verify publish" step', () => {
    const found = Object.entries(workflow.jobs)
      .filter(([, job]) => (job.steps ?? []).some((s) => s.name === STEP_NAME))
      .map(([id]) => id);
    expect(found.sort()).toEqual([...PUBLISH_JOBS].sort());
  });

  for (const jobId of PUBLISH_JOBS) {
    it(`${jobId} fails on a version that never appears, after ${MIN_WINDOW_SECONDS} seconds or more`, () => {
      const r = runNeverAppears(jobId);
      expect(r.status, r.output).toBe(1);
      expect(r.output).toContain('not visible on');
      expect(r.reads.length, 'the step must have asked the registry').toBeGreaterThan(1);
      expect(r.waited, 'seconds the step waits before it gives up').toBeGreaterThanOrEqual(MIN_WINDOW_SECONDS);
    });

    it(`${jobId} passes when the version appears after 500 seconds`, () => {
      const r = runVerify(jobId, { visibleAfter: 500, attestations: ATTESTED });
      expect(r.status, r.output).toBe(0);
    });
  }

  it('publish-npm fails when the version appears without attestations', () => {
    for (const attestations of ['', 'null']) {
      const r = runVerify('publish-npm', { visibleAfter: 40, attestations });
      expect(r.status, r.output).toBe(1);
      expect(r.output).toContain('dist.attestations is empty');
      expect(r.output).not.toContain('provenance attached');
    }
  });

  it('publish-npm asks again when the attestation read itself fails', () => {
    const r = runVerify('publish-npm', { visibleAfter: 40, attestationReadFailsBefore: 80, attestations: ATTESTED });
    expect(r.status, r.output).toBe(0);
    expect(r.waited).toBeGreaterThanOrEqual(80);
  });

  it('publish-npm starts every read of the registry from an empty npm cache', () => {
    const r = runNeverAppears('publish-npm');
    for (const line of r.reads) expect(line, 'seconds waited, entries held, cache directory').toMatch(/^\d+ 0 \/.+/);
    const caches = r.reads.map((line) => line.split(' ').slice(2).join(' '));
    expect(new Set(caches).size, 'no two reads share a cache').toBe(caches.length);
  });

  it('publish-python asks again when a read gets no answer', () => {
    const r = runVerify('publish-python', { visibleAfter: 40, noAnswerBefore: 40 });
    expect(r.status, r.output).toBe(0);
  });

  it('publish-npm and publish-python say what was read, for how long, and the last answer', () => {
    const npm = runNeverAppears('publish-npm').output;
    expect(npm).toMatch(/Read: npm view @opena2a\/aim-sdk@\d/);
    expect(npm).toMatch(/gave up after \d+s/);
    expect(npm).toContain('npm error code E404');

    const python = runNeverAppears('publish-python').output;
    expect(python).toMatch(/Read: https:\/\/pypi\.org\/pypi\/aim-sdk\/\d[^/]*\/json/);
    expect(python).toMatch(/gave up after \d+s/);
    expect(python).toContain('Last HTTP status: 404');
  });
});
