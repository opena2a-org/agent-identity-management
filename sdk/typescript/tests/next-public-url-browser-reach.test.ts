import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * URLs the NEXT_PUBLIC_ variables carry are ones a browser on the host can
 * reach (gaps listed).
 *
 * next build writes a NEXT_PUBLIC_ value into code that runs in the visitor's
 * browser, on the host, outside the compose network. A URL whose host is a
 * compose service name does not resolve there, and a localhost port no service
 * publishes answers with a reset: the dashboard loads and then cannot reach the
 * API. The neighbouring tests hold the service URLs of the compose environment,
 * the localhost ports of the Markdown and the build-time path of the variables;
 * this one holds the seam. It reads files only: no network, no docker.
 *
 * WHERE: assignments to NEXT_PUBLIC_* in the `environment` and `build.args` of
 * every compose file of the tree, the ARG and ENV lines of every Dockerfile, and
 * the env files shipped beside a compose file (.env.example, .env.quickstart)
 * or named by its `env_file`. A Dockerfile is judged against the compose files
 * that build from it; an env file against the compose files that name it or sit
 * beside it.
 *
 * VALUES: `${NAME:-default}` resolves to its default and also to the value a
 * shipped env file beside the compose file gives NAME. Only absolute http,
 * https, ws and wss URLs are judged.
 *
 * A GAP is a URL whose host is a service name, container_name or network alias
 * a compose file of the tree defines, or host.docker.internal; or whose host is
 * localhost or 127.0.0.1 and whose port (the scheme's default when none) is not
 * a host port the compose file publishes.
 *
 * KNOWN_GAPS lists each gap found today. The test fails on an unlisted gap and
 * on a listed one that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');
const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;
const DOCKERFILE_NAME = /^(?:Dockerfile(?:\.[\w.-]+)?|[\w.-]+\.Dockerfile|Containerfile)$/;
const ENV_NAME = /^(?:\.env(?:\.[\w.-]+)?|[\w.-]+\.env)$/;
const PREFIX = 'NEXT_PUBLIC_';

const SKIP_DIRS = new Set([
  '.git', 'node_modules', '.next', 'out', 'build', 'dist', 'coverage', '.turbo', '.venv',
  'venv', '.tox', '__pycache__', '.pytest_cache', '.mypy_cache', 'vendor', 'target',
  'playwright-report', 'test-results',
]);

interface Gap {
  file: string;
  variable: string;
  value: string;
  why: string;
}

const KNOWN_GAPS: Gap[] = [
  {
    file: 'docs/demo/stack/compose.yml',
    variable: 'NEXT_PUBLIC_API_URL',
    value: 'http://localhost:8080',
    why: 'the file publishes no port by design: the recorder containers share gw\'s network namespace, so localhost:8080 is the API only inside them',
  },
];

// ---------------------------------------------------------------------------

type Obj = Record<string, any>;

const rel = (f: string) => f.slice(ROOT.length + 1).split('\\').join('/');
const read = (r: string) => readFileSync(join(ROOT, r), 'utf8');
const isFile = (r: string) => existsSync(join(ROOT, r)) && statSync(join(ROOT, r)).isFile();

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

function parseEnvFile(text: string): Record<string, string> {
  const vars: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const m = /^\s*(?:export\s+)?(\w+)=(.*)$/.exec(line);
    if (m) vars[m[1]] = m[2].trim().replace(/^(['"])(.*)\1$/, '$2');
  }
  return vars;
}

/**
 * Every value a string can take: `${NAME:-d}` and `${NAME-d}` give the default
 * and, where a variable set says so, that variable's value. `${NAME}` gives only
 * the variable set's values. A string with an unresolved reference gives none.
 */
export function candidates(s: string, sets: Array<Record<string, string>>): string[] {
  const inner = /\$\{(\w+)(?::?-([^${}]*))?\}/.exec(s);
  if (!inner) return /\$\{|\$\w/.test(s) ? [] : [s];
  const [whole, name, dflt] = inner;
  const values = new Set<string>();
  if (dflt !== undefined) values.add(dflt);
  for (const v of sets) if (v[name] !== undefined && v[name] !== '') values.add(v[name]);
  const out = new Set<string>();
  for (const v of values) for (const r of candidates(s.replace(whole, () => v), sets)) out.add(r);
  return [...out];
}

/** Host ports a service's `ports:` publishes, with defaults and env-file values resolved. */
export function publishedPorts(doc: Obj, sets: Array<Record<string, string>>): Set<number> {
  const out = new Set<number>();
  const addRange = (text: string) => {
    const m = /^(\d+)(?:-(\d+))?$/.exec(text.trim());
    if (!m) return;
    const lo = Number(m[1]);
    const hi = m[2] ? Number(m[2]) : lo;
    for (let p = lo; p <= hi && p - lo < 1000; p++) out.add(p);
  };
  for (const svc of Object.values((doc.services ?? {}) as Obj)) {
    for (const p of ((svc as Obj)?.ports ?? []) as unknown[]) {
      if (p && typeof p === 'object') {
        const pub = (p as Obj).published;
        if (pub !== undefined) for (const c of candidates(String(pub), sets)) addRange(c);
        continue;
      }
      for (const c of candidates(String(p), sets)) {
        const parts = c.replace(/\/\w+$/, '').split(':');
        // [ip:]host:container or container alone (an ephemeral host port)
        if (parts.length >= 2) addRange(parts[parts.length - 2]);
      }
    }
  }
  return out;
}

/** Service names, container names and network aliases a compose document defines. */
export function definedNames(doc: Obj, sets: Array<Record<string, string>>): Set<string> {
  const out = new Set<string>();
  for (const [name, raw] of Object.entries((doc.services ?? {}) as Obj)) {
    const svc = (raw ?? {}) as Obj;
    out.add(name);
    if (svc.container_name) for (const c of candidates(String(svc.container_name), sets)) out.add(c);
    const nets = svc.networks;
    if (nets && typeof nets === 'object' && !Array.isArray(nets)) {
      for (const n of Object.values(nets as Obj)) for (const a of ((n as Obj)?.aliases ?? []) as string[]) out.add(String(a));
    }
  }
  return out;
}

const DEFAULT_PORT: Record<string, number> = { 'http:': 80, 'https:': 443, 'ws:': 80, 'wss:': 443 };

/** Why a browser on the host cannot reach the value, or undefined when it can or is not judged. */
export function browserGap(value: string, names: Set<string>, ports: Set<number>): string | undefined {
  if (!/^(?:https?|wss?):\/\//i.test(value)) return undefined;
  let u: URL;
  try {
    u = new URL(value);
  } catch {
    return undefined;
  }
  const host = u.hostname.toLowerCase();
  if (host === 'host.docker.internal') return 'host.docker.internal does not resolve in a browser on the host';
  if (host === 'localhost' || host === '127.0.0.1') {
    const port = u.port ? Number(u.port) : DEFAULT_PORT[u.protocol];
    return ports.has(port) ? undefined : `no service publishes host port ${port}`;
  }
  if (names.has(host)) return `${host} is a compose service name, container name or alias; a browser on the host cannot resolve it`;
  return undefined;
}

// ---------------------------------------------------------------------------
// The tree

const tree: string[] = [];
walk(ROOT, tree);
const files = tree.map(rel).sort();
const composeFiles = files.filter((f) => COMPOSE_NAME.test(basename(f)));
const dockerfiles = files.filter((f) => DOCKERFILE_NAME.test(basename(f)));
const envFiles = files.filter((f) => ENV_NAME.test(basename(f)) && !/\.(?:ts|js|md|yml|yaml)$/.test(f));

interface Compose {
  file: string;
  doc: Obj;
  sets: Array<Record<string, string>>;
  ports: Set<number>;
  builds: Set<string>; // Dockerfiles it builds from
  envFiles: Set<string>; // env files it names or has beside it
}

const shippedBeside = (file: string) => envFiles.filter((e) => dirname(e) === dirname(file));

const composes: Compose[] = composeFiles.map((file) => {
  const doc = (load(read(file)) ?? {}) as Obj;
  const beside = shippedBeside(file);
  const sets = beside.map((e) => parseEnvFile(read(e)));
  const builds = new Set<string>();
  const named = new Set<string>(beside);
  for (const svc of Object.values((doc.services ?? {}) as Obj)) {
    const s = (svc ?? {}) as Obj;
    const b = s.build;
    if (b) {
      const ctx = typeof b === 'string' ? b : b.context ?? '.';
      const df = typeof b === 'object' && b.dockerfile ? String(b.dockerfile) : 'Dockerfile';
      const ctxPath = posix.normalize(posix.join(dirname(file), String(ctx)));
      builds.add(posix.normalize(posix.join(ctxPath, df)));
    }
    const ef = s.env_file === undefined ? [] : Array.isArray(s.env_file) ? s.env_file : [s.env_file];
    for (const e of ef) {
      const p = posix.normalize(posix.join(dirname(file), typeof e === 'object' && e ? String(e.path) : String(e)));
      if (isFile(p)) named.add(p);
    }
  }
  return { file, doc, sets, ports: publishedPorts(doc, sets), builds, envFiles: named };
});

const allNames = new Set<string>();
for (const c of composes) for (const n of definedNames(c.doc, c.sets)) allNames.add(n);

interface Assignment {
  file: string; // where the assignment is
  variable: string;
  raw: string;
  judgedBy: Compose[];
}

const assignments: Assignment[] = [];

for (const c of composes) {
  const add = (variable: string, raw: string) => assignments.push({ file: c.file, variable, raw, judgedBy: [c] });
  for (const svc of Object.values((c.doc.services ?? {}) as Obj)) {
    const s = (svc ?? {}) as Obj;
    const pairs = (v: unknown) => {
      if (Array.isArray(v)) {
        for (const e of v) {
          const i = String(e).indexOf('=');
          if (i > 0) add(String(e).slice(0, i).trim(), String(e).slice(i + 1));
        }
      } else if (v && typeof v === 'object') {
        for (const [k, val] of Object.entries(v as Obj)) if (val !== null && val !== undefined) add(k, String(val));
      }
    };
    pairs(s.environment);
    if (s.build && typeof s.build === 'object') pairs(s.build.args);
  }
}

for (const d of dockerfiles) {
  const judgedBy = composes.filter((c) => c.builds.has(d));
  for (const line of read(d).replace(/\\\r?\n/g, ' ').split('\n')) {
    const m = /^\s*(?:ARG|ENV)\s+(.*)$/i.exec(line);
    if (!m) continue;
    // ENV NAME=value [NAME2=value2 ...] or ENV NAME value; ARG NAME[=value]
    for (const w of m[1].match(/(\w+)=("[^"]*"|'[^']*'|\S*)/g) ?? []) {
      const i = w.indexOf('=');
      assignments.push({ file: d, variable: w.slice(0, i), raw: w.slice(i + 1).replace(/^(['"])(.*)\1$/, '$2'), judgedBy });
    }
    const legacy = /^(\w+)\s+([^=\s].*)$/.exec(m[1]);
    if (legacy && /^\s*ENV\s/i.test(line)) assignments.push({ file: d, variable: legacy[1], raw: legacy[2].trim(), judgedBy });
  }
}

for (const e of envFiles) {
  const judgedBy = composes.filter((c) => c.envFiles.has(e));
  for (const [variable, raw] of Object.entries(parseEnvFile(read(e)))) assignments.push({ file: e, variable, raw, judgedBy });
}

const relevant = assignments.filter((a) => a.variable.startsWith(PREFIX));

interface Judged {
  file: string;
  variable: string;
  value: string;
  why?: string;
}

const judged: Judged[] = [];
for (const a of relevant) {
  const seen = new Set<string>();
  for (const c of a.judgedBy) {
    const sets = [...c.sets, ...(a.file !== c.file && envFiles.includes(a.file) ? [parseEnvFile(read(a.file))] : [])];
    for (const value of candidates(a.raw, sets)) {
      if (!/^(?:https?|wss?):\/\//i.test(value)) continue;
      const why = browserGap(value, allNames, c.ports);
      const key = `${a.variable}|${value}|${why ?? ''}`;
      if (seen.has(key)) continue;
      seen.add(key);
      judged.push({ file: a.file, variable: a.variable, value, why });
    }
  }
}

const gapKey = (g: { file: string; variable: string; value: string }) => `${g.file} | ${g.variable} | ${g.value}`;
const found = judged.filter((j) => j.why !== undefined);

describe('URLs the NEXT_PUBLIC_ variables carry are ones a browser on the host can reach', () => {
  it('finds NEXT_PUBLIC_ assignments in the compose files and checks at least one absolute URL', () => {
    for (const j of judged) console.log(`  ${j.file} ${j.variable}=${j.value}: ${j.why ?? 'reachable'}`);
    expect(composeFiles).toEqual(expect.arrayContaining(['docker-compose.yml', 'docker-compose.quickstart.yml']));
    expect(relevant.length).toBeGreaterThan(0);
    expect(judged.length).toBeGreaterThan(0);
    expect(judged.some((j) => j.file === 'docker-compose.yml' && j.why === undefined)).toBe(true);
  });

  it('the gaps are exactly the listed ones', () => {
    const listed = KNOWN_GAPS.map(gapKey);
    const unlisted = found.filter((g) => !listed.includes(gapKey(g))).map((g) => `${gapKey(g)}: ${g.why}`);
    expect(unlisted, 'NEXT_PUBLIC_ URLs a browser on the host cannot reach').toEqual([]);
    const gone = KNOWN_GAPS.filter((g) => !found.some((f) => gapKey(f) === gapKey(g))).map(gapKey);
    expect(gone, 'listed gaps that no longer exist').toEqual([]);
  });

  describe('comparison on in-memory fixtures', () => {
    const doc = load(
      [
        'services:',
        '  backend:',
        '    container_name: ${PROJ:-aim}-api',
        '    ports: ["${BP:-8080}:8080"]',
        '  web:',
        '    ports: ["127.0.0.1:3000:3000"]',
      ].join('\n'),
    ) as Obj;
    const names = definedNames(doc, []);
    const ports = publishedPorts(doc, []);

    it('reports a service-name URL', () => {
      expect(browserGap('http://backend:8080', names, ports)).toMatch(/service name/);
      expect(browserGap('ws://aim-api:8080/ws', names, ports)).toMatch(/service name/);
      expect(browserGap('http://host.docker.internal:8080', names, ports)).toBeDefined();
    });

    it('reports an unpublished localhost port', () => {
      expect(browserGap('http://localhost:9999', names, ports)).toMatch(/9999/);
      expect(browserGap('http://127.0.0.1', names, ports)).toMatch(/port 80/);
    });

    it('accepts a published port, a public name and non-URLs', () => {
      expect(browserGap('http://localhost:8080', names, ports)).toBeUndefined();
      expect(browserGap('http://127.0.0.1:3000/x', names, ports)).toBeUndefined();
      expect(browserGap('https://api.example.com', names, ports)).toBeUndefined();
      expect(browserGap('/api', names, ports)).toBeUndefined();
    });

    it('resolves defaults and env-file values, nested', () => {
      expect(candidates('http://localhost:${P:-8080}', [{ P: '9000' }]).sort()).toEqual(['http://localhost:8080', 'http://localhost:9000']);
      expect(candidates('${X}', [])).toEqual([]);
      expect(publishedPorts(doc, [{ BP: '18080' }])).toEqual(new Set([8080, 18080, 3000]));
    });
  });
});
