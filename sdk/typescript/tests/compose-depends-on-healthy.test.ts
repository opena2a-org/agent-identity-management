import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Services the compose files wait on as healthy define a healthcheck (gaps
 * listed).
 *
 * Docker Compose refuses to start a stack where a dependency with
 * `condition: service_healthy` has no healthcheck, so the failure is met on a
 * user's first `docker compose up`. This test reads the compose files as YAML
 * only; it starts no container and runs no docker command.
 *
 * COMPOSE FILES: every docker-compose*.yml / compose*.yml (and .yaml) found by
 * walking the tree, never under node_modules or another dependency or build
 * folder. The root docker-compose.yml and docker-compose.quickstart.yml must
 * be among them.
 *
 * CHECK: for each service, each depends_on entry in the long (map) form whose
 * condition is service_healthy names a service of the same compose project
 * that has a healthcheck with a test, whose test is not NONE (or ["NONE"]),
 * and whose disable is not true. The short list form has no condition and is
 * skipped.
 *
 * UNDECIDED: a service that takes its definition through `extends`, or a file
 * that has a top-level `include`, cannot be judged from the file alone; such a
 * case goes to UNDECIDED with its file, service and reason.
 *
 * KNOWN_GAPS lists each gap found today; UNDECIDED_CASES each case left
 * undecided. The test fails on an unlisted gap or case and on a listed one
 * that no longer exists, so the lists stay true.
 */

const ROOT = join(__dirname, '..', '..', '..');
const ROOT_COMPOSE = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;

const SKIP_DIRS = new Set([
  '.git', 'node_modules', '.next', 'out', 'build', 'dist', 'coverage', '.turbo', '.venv', 'venv',
  '.tox', '__pycache__', '.pytest_cache', '.mypy_cache', 'vendor', 'target', 'playwright-report',
  'test-results',
]);

interface Finding {
  file: string; // repository-relative compose file
  service: string; // the waiting service
  waitedOn: string; // the service waited on as healthy
  reason: string;
}

/** Gaps found today: file | waiting service | service waited on. */
const KNOWN_GAPS: Array<Omit<Finding, 'reason'>> = [];

/** Cases that cannot be decided from the file: file | waiting service | service waited on. */
const UNDECIDED_CASES: Array<Omit<Finding, 'reason'> & { reason: string }> = [];

// ---------------------------------------------------------------------------

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);

function walk(dir: string, out: string[]): void {
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const full = join(dir, name);
    let st;
    try {
      st = statSync(full);
    } catch {
      continue;
    }
    if (st.isDirectory()) walk(full, out);
    else if (st.isFile()) out.push(full);
  }
}

function listTree(root: string): string[] {
  const all: string[] = [];
  walk(root, all);
  return all.map((f) => f.slice(root.length + 1).split('\\').join('/')).sort();
}

/** Why a healthcheck does not work, or null when it does. */
function healthcheckProblem(svc: Obj): string | null {
  const hc = svc.healthcheck;
  if (!isObj(hc)) return 'no healthcheck';
  if (hc.disable === true || hc.disable === 'true') return 'healthcheck is disabled';
  const test = hc.test;
  if (test === undefined || test === null || test === '' || (Array.isArray(test) && test.length === 0)) {
    return 'healthcheck has no test';
  }
  if (Array.isArray(test) ? String(test[0]).toUpperCase() === 'NONE' : String(test).trim().toUpperCase() === 'NONE') {
    return 'healthcheck test is NONE';
  }
  return null;
}

interface Result {
  checked: number;
  gaps: Finding[];
  undecided: Finding[];
}

function check(file: string, text: string): Result {
  const res: Result = { checked: 0, gaps: [], undecided: [] };
  const doc = load(text);
  if (!isObj(doc) || !isObj(doc.services)) return res;
  const hasInclude = doc.include !== undefined;
  const services = doc.services;
  for (const [name, svc] of Object.entries(services)) {
    if (!isObj(svc) || !isObj(svc.depends_on)) continue;
    for (const [dep, entry] of Object.entries(svc.depends_on)) {
      if (!isObj(entry) || entry.condition !== 'service_healthy') continue;
      res.checked++;
      const f = (reason: string): Finding => ({ file, service: name, waitedOn: dep, reason });
      const target = services[dep];
      if (!isObj(target)) {
        if (hasInclude) res.undecided.push(f('service is not in this file and the file includes others'));
        else res.gaps.push(f('service is not defined'));
        continue;
      }
      if (target.extends !== undefined && !isObj(target.healthcheck)) {
        res.undecided.push(f('service takes its definition through extends'));
        continue;
      }
      const problem = healthcheckProblem(target);
      if (problem) res.gaps.push(f(problem));
    }
  }
  return res;
}

const id = (g: Omit<Finding, 'reason'>) => `${g.file} | ${g.service} | ${g.waitedOn}`;

describe('services the compose files wait on as healthy define a healthcheck, gaps listed', () => {
  const composeFiles = listTree(ROOT).filter((f) => COMPOSE_NAME.test(posix.basename(f)));
  const total: Result = { checked: 0, gaps: [], undecided: [] };
  for (const cf of composeFiles) {
    const r = check(cf, readFileSync(join(ROOT, cf), 'utf8'));
    total.checked += r.checked;
    total.gaps.push(...r.gaps);
    total.undecided.push(...r.undecided);
  }

  it('finds the compose files and some service_healthy dependencies', () => {
    for (const f of ROOT_COMPOSE) expect(composeFiles).toContain(f);
    expect(composeFiles.some((f) => f.split('/').includes('node_modules'))).toBe(false);
    expect(total.checked).toBeGreaterThan(0);
  });

  it('every service waited on as healthy has a working healthcheck, apart from the listed gaps', () => {
    const listed = new Set(KNOWN_GAPS.map(id));
    const found = new Set(total.gaps.map(id));
    expect(total.gaps.filter((g) => !listed.has(id(g))).map((g) => `${id(g)} (${g.reason})`).sort()).toEqual([]);
    expect([...listed].filter((k) => !found.has(k)).sort(), 'listed gaps that no longer exist; remove them').toEqual([]);
  });

  it('every undecided case is listed, and each listed case still exists', () => {
    const got = total.undecided.map((u) => `${id(u)} | ${u.reason}`).sort();
    const want = UNDECIDED_CASES.map((u) => `${id(u)} | ${u.reason}`).sort();
    expect(got).toEqual(want);
  });

  it('self-check: flags a missing or disabled healthcheck and passes a working one', () => {
    const compose = (db: string) =>
      ['services:', '  db:', '    image: postgres', ...db.split('\n').filter(Boolean),
       '  app:', '    image: app', '    depends_on:', '      db:', '        condition: service_healthy', ''].join('\n');
    const none = check('x.yml', compose(''));
    expect(none.gaps.map((g) => g.reason)).toEqual(['no healthcheck']);
    const disabled = check('x.yml', compose('    healthcheck:\n      test: ["CMD", "true"]\n      disable: true'));
    expect(disabled.gaps.map((g) => g.reason)).toEqual(['healthcheck is disabled']);
    const noneTest = check('x.yml', compose('    healthcheck:\n      test: ["NONE"]'));
    expect(noneTest.gaps.map((g) => g.reason)).toEqual(['healthcheck test is NONE']);
    const ok = check('x.yml', compose('    healthcheck:\n      test: ["CMD", "pg_isready"]'));
    expect(ok.checked).toBe(1);
    expect(ok.gaps).toEqual([]);
    const shortForm = check('x.yml', 'services:\n  db:\n    image: p\n  app:\n    image: a\n    depends_on: [db]\n');
    expect(shortForm.checked).toBe(0);
    const ext = check('x.yml', compose('    extends:\n      file: o.yml\n      service: db'));
    expect(ext.undecided.length).toBe(1);
  });
});
