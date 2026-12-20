import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { basename, extname, join, relative, resolve } from 'path';

/**
 * A variable a compose file needs with no default, which the env file shipped
 * for that compose file leaves out, is written or exported by a setup script
 * of the tree; and every variable those scripts write into an env file is one
 * a compose file or the code of a service reads.
 *
 * tests/compose-variables-provided.test.ts holds that the variables a compose
 * file needs are set by the env file the tree pairs with it, and
 * scripts/test-quickstart.sh is held by it too. This file holds the other
 * half: where the shipped env file is silent, a script supplies the value.
 * Files are read as text only; no script, docker command or network is run.
 *
 * NEEDED. Per compose file (docker-compose*.yml / compose*.yml, found by a
 * scan outside dependency and build folders; EXPECTED_COMPOSE pins the set),
 * every `${VAR}`, `$VAR`, `${VAR:?msg}` and `${VAR?msg}` on an uncommented
 * line. Defaults (`${VAR:-x}`, `${VAR-x}`) and alternatives (`${VAR:+x}`) are
 * exempt; `$$` is an escaped dollar.
 *
 * SHIPPED. The env file shipped for each compose file (SHIPPED_ENV). The
 * variables it assigns on uncommented lines are not held again here.
 *
 * SETUP_SCRIPTS. The scripts that write or export variables for the stack:
 * every .sh under scripts/ and the two demo scripts that write the demo
 * stack's env file. WRITTEN is what they put into an env file (`echo "VAR=`,
 * a printf format with `VAR=`, a heredoc line `VAR=` or `${prefix}VAR=`);
 * EXPORTED is what they `export VAR=`.
 *
 * (1) Each needed variable the shipped env file does not set is in WRITTEN or
 * EXPORTED. (2) Each name in WRITTEN is read: it is in a compose file
 * (interpolated, or an environment key) or in the non-test source of a
 * service under apps/ (SERVICE_SOURCE). Gaps of either kind are listed in
 * KNOWN_GAPS; the test fails on a gap not listed and on a listed gap no
 * longer there, and on counts under the floors.
 */

const repoRoot = resolve(__dirname, '..', '..', '..');

const SKIP_DIRS = new Set([
  '.git', 'node_modules', '.next', 'out', 'build', 'dist', 'coverage', '.turbo', '.venv', 'venv',
  '.tox', '__pycache__', '.pytest_cache', '.mypy_cache', 'vendor', 'target', 'playwright-report', 'test-results',
]);

const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;

const EXPECTED_COMPOSE = [
  'apps/backend/deployments/otel-demo/docker-compose.yml',
  'docker-compose.quickstart.yml',
  'docker-compose.yml',
  'docs/demo/stack/compose.yml',
];

// The env file(s) shipped for each compose file (see compose-variables-provided.test.ts).
const SHIPPED_ENV: Record<string, string[]> = {
  'docker-compose.yml': ['.env.example'],
  'docker-compose.quickstart.yml': ['.env.quickstart'],
  'apps/backend/deployments/otel-demo/docker-compose.yml': ['apps/backend/deployments/otel-demo/env.example'],
  'docs/demo/stack/compose.yml': ['docs/demo/stack/images.env'],
};

// Scripts outside scripts/ that write the env file of a compose file with no
// setup script under scripts/.
const EXTRA_SETUP_SCRIPTS = ['docs/demo/render.sh', 'docs/demo/record-quickstart.sh'];

const SERVICE_SOURCE_DIR = 'apps';
const SERVICE_SOURCE_EXT = new Set(['.go', '.ts', '.tsx', '.js', '.mjs', '.py']);

// Floors, set from what the scan finds today: 24 required across the compose
// files, 12 of them not set by a shipped env file, 26 written names.
const FLOOR_REQUIRED = 24;
const FLOOR_NOT_SHIPPED = 12;
const FLOOR_WRITTEN = 26;

interface Gap {
  half: '1 not written' | '2 not read';
  file: string; // compose file (half 1) or script (half 2)
  variable: string;
  why: string;
}

// Gaps found today. Remove an entry when its gap is mended.
const KNOWN_GAPS: Gap[] = [
  { half: '2 not read', file: 'scripts/quickstart.sh', variable: 'COMPOSE_PROJECT_NAME', why: 'Written into .env only when set, for docker compose to read; no compose file or service source names it.' },
  { half: '2 not read', file: 'scripts/test-quickstart.sh', variable: 'COMPOSE_PROJECT_NAME', why: 'Written into .env so teardown addresses the run; only docker compose itself reads it, no file in the tree names it.' },
];

// ---------------------------------------------------------------------------

const toPosix = (p: string) => p.split('\\').join('/');
const rel = (full: string) => toPosix(relative(repoRoot, full));
const read = (relPath: string) => readFileSync(join(repoRoot, relPath), 'utf8');

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const full = join(dir, name);
    let st;
    try {
      st = statSync(full);
    } catch {
      continue;
    }
    if (st.isDirectory()) out.push(...walk(full));
    else if (st.isFile()) out.push(full);
  }
  return out;
}

const allFiles = walk(repoRoot).map(rel);

function stripYamlComment(line: string): string {
  let depth = 0;
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (c === '$' && line[i + 1] === '$') { i++; continue; }
    if (c === '$' && line[i + 1] === '{') { depth++; i++; continue; }
    if (c === '}' && depth > 0) { depth--; continue; }
    if (c === '#' && depth === 0 && (i === 0 || /\s/.test(line[i - 1]))) return line.slice(0, i);
  }
  return line;
}

// Variables a compose text needs with no default, mapped to 'refuses to start' or 'blank'.
function neededVariables(text: string): Map<string, string> {
  const needed = new Map<string, string>();
  const note = (v: string, kind: string) => {
    if (needed.get(v) !== 'refuses to start') needed.set(v, kind);
  };
  const scan = (s: string) => {
    let i = 0;
    while (i < s.length) {
      if (s[i] !== '$') { i++; continue; }
      const next = s[i + 1];
      if (next === '$') { i += 2; continue; }
      if (next === '{') {
        let depth = 1;
        let j = i + 2;
        while (j < s.length && depth > 0) {
          if (s[j] === '$' && s[j + 1] === '$') { j += 2; continue; }
          if (s[j] === '$' && s[j + 1] === '{') { depth++; j += 2; continue; }
          if (s[j] === '}') depth--;
          j++;
        }
        const body = s.slice(i + 2, j - 1);
        const m = /^([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?+])([\s\S]*))?$/.exec(body);
        if (m) {
          if (m[2] === undefined) note(m[1], 'blank');
          else if (m[2].endsWith('?')) note(m[1], 'refuses to start');
          if (m[3]) scan(m[3]);
        }
        i = j;
        continue;
      }
      const m = /^[A-Za-z_][A-Za-z0-9_]*/.exec(s.slice(i + 1));
      if (m) { note(m[0], 'blank'); i += 1 + m[0].length; continue; }
      i++;
    }
  };
  for (const raw of text.split('\n')) scan(stripYamlComment(raw));
  return needed;
}

function envFileAssigns(text: string): Set<string> {
  const out = new Set<string>();
  for (const raw of text.split('\n')) {
    const m = /^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=/.exec(raw);
    if (m) out.add(m[1]);
  }
  return out;
}

const VAR = /^[A-Z][A-Z0-9_]*$/;

// What a shell script writes into an env file, and what it exports.
function scriptVariables(text: string): { written: Set<string>; exported: Set<string> } {
  const written = new Set<string>();
  const exported = new Set<string>();
  let heredocEnd: string | null = null;
  for (const l of text.split('\n')) {
    if (heredocEnd !== null) {
      if (l.trim() === heredocEnd) { heredocEnd = null; continue; }
      const m = /^\s*(?:\$\{\w+\}|\$\w+|export\s+)?([A-Za-z_][A-Za-z0-9_]*)=/.exec(l);
      if (m && VAR.test(m[1])) written.add(m[1]);
      continue;
    }
    const hd = /<<-?\s*['"]?(\w+)['"]?/.exec(l);
    if (hd) heredocEnd = hd[1];
    for (const m of l.matchAll(/\becho\s+(?:-[ne]+\s+)?["']?([A-Za-z_][A-Za-z0-9_]*)=/g)) if (VAR.test(m[1])) written.add(m[1]);
    for (const m of l.matchAll(/\bexport\s+([A-Za-z_][A-Za-z0-9_]*)=/g)) if (VAR.test(m[1])) exported.add(m[1]);
    for (const m of l.matchAll(/\bprintf\s+(['"])(.*?)\1/g)) {
      for (const piece of m[2].split('\\n')) {
        const a = /^([A-Za-z_][A-Za-z0-9_]*)=/.exec(piece);
        if (a && VAR.test(a[1])) written.add(a[1]);
      }
    }
  }
  return { written, exported };
}

const composeFiles = allFiles.filter((f) => COMPOSE_NAME.test(basename(f))).sort();
const setupScripts = [
  ...allFiles.filter((f) => /^scripts\/[^/]+\.sh$/.test(f)),
  ...EXTRA_SETUP_SCRIPTS,
].sort();

const writtenBy = new Map<string, Set<string>>(); // variable -> scripts writing it into an env file
const exportedBy = new Map<string, Set<string>>();
for (const s of setupScripts) {
  const { written, exported } = scriptVariables(read(s));
  for (const v of written) (writtenBy.get(v) ?? writtenBy.set(v, new Set()).get(v)!).add(s);
  for (const v of exported) (exportedBy.get(v) ?? exportedBy.set(v, new Set()).get(v)!).add(s);
}

function foundGaps(): { gaps: Gap[]; required: number; notShipped: number } {
  const gaps: Gap[] = [];
  let required = 0;
  let notShipped = 0;
  for (const c of composeFiles) {
    const shipped = new Set<string>();
    for (const f of SHIPPED_ENV[c] ?? []) for (const n of envFileAssigns(read(f))) shipped.add(n);
    for (const [v] of neededVariables(read(c))) {
      required++;
      if (shipped.has(v)) continue;
      notShipped++;
      if (!writtenBy.has(v) && !exportedBy.has(v)) {
        gaps.push({ half: '1 not written', file: c, variable: v, why: '' });
      }
    }
  }
  // Half 2: is each written name read by a compose file or service code?
  const composeText = composeFiles.map((c) => read(c).split('\n').map(stripYamlComment).join('\n')).join('\n');
  const sources = allFiles.filter(
    (f) => f.startsWith(`${SERVICE_SOURCE_DIR}/`) && SERVICE_SOURCE_EXT.has(extname(f)) &&
      !/(_test\.go|\.test\.[jt]sx?|\.spec\.[jt]sx?)$/.test(f) && !/(^|\/)(tests?|__tests__|e2e)\//.test(f),
  );
  const sourceText = sources.map(read).join('\n');
  for (const [v, scripts] of writtenBy) {
    const word = new RegExp(`(?<![A-Za-z0-9_])${v}(?![A-Za-z0-9_])`);
    if (word.test(composeText) || word.test(sourceText)) continue;
    for (const s of scripts) gaps.push({ half: '2 not read', file: s, variable: v, why: '' });
  }
  return { gaps, required, notShipped };
}

const key = (g: Gap) => `${g.half} | ${g.file} | ${g.variable}`;

describe('compose variables the shipped env files leave out are written by the setup scripts', () => {
  it('finds the compose files and setup scripts it expects', () => {
    expect(composeFiles).toEqual([...EXPECTED_COMPOSE].sort());
    for (const s of ['scripts/gen-dev-secrets.sh', 'scripts/quickstart.sh', 'scripts/test-quickstart.sh']) {
      expect(setupScripts).toContain(s);
    }
    for (const c of composeFiles) {
      for (const f of SHIPPED_ENV[c] ?? []) expect(envFileAssigns(read(f)).size).toBeGreaterThan(0);
      expect(SHIPPED_ENV[c], `${c} has no shipped env file row`).toBeDefined();
    }
  });

  it('collects at least as many required and written variables as today', () => {
    const { required, notShipped } = foundGaps();
    expect(required).toBeGreaterThanOrEqual(FLOOR_REQUIRED);
    expect(notShipped).toBeGreaterThanOrEqual(FLOOR_NOT_SHIPPED);
    expect(writtenBy.size).toBeGreaterThanOrEqual(FLOOR_WRITTEN);
    // gen-dev-secrets.sh writes its eight names, with and without `export `.
    for (const v of ['JWT_SECRET', 'KEYVAULT_MASTER_KEY', 'POSTGRES_PASSWORD', 'REDIS_PASSWORD', 'MINIO_ROOT_PASSWORD', 'GRAFANA_ADMIN_PASSWORD', 'METRICS_AUTH_TOKEN', 'DEFAULT_ADMIN_PASSWORD']) {
      expect(writtenBy.get(v)?.has('scripts/gen-dev-secrets.sh'), v).toBe(true);
    }
  });

  it('the script scanner reads echo, printf, heredoc and export forms', () => {
    const sample = [
      'export EXPORTED_ONE=1',
      'echo "ECHOED=$(x)" > f',
      "printf 'PRINTED=%s\\nSECOND=%s\\n' a b >> f",
      'cat <<EOF',
      '${prefix}HERE_DOC=1',
      'EOF',
      'lower=1',
    ].join('\n');
    const { written, exported } = scriptVariables(sample);
    expect([...written].sort()).toEqual(['ECHOED', 'HERE_DOC', 'PRINTED', 'SECOND']);
    expect([...exported]).toEqual(['EXPORTED_ONE']);
  });

  it('every gap is listed, and every listed gap is still a gap', () => {
    const found = new Set(foundGaps().gaps.map(key));
    const listed = new Set(KNOWN_GAPS.map(key));
    expect([...found].filter((k) => !listed.has(k)).sort(), 'new gaps').toEqual([]);
    expect([...listed].filter((k) => !found.has(k)).sort(), 'listed gaps no longer there; remove them').toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.why.length, key(g)).toBeGreaterThan(10);
  });
});
