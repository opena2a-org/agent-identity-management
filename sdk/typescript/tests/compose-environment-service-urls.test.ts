import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Service addresses the compose files hand a service in its environment or
 * command name a defined service and a port it listens on (gaps listed).
 *
 * A wrong host name or port in a database, cache or backend address gives a
 * stack that starts and then cannot connect. healthcheck-urls-served.test.ts
 * holds the healthcheck URLs; this test holds the other addresses. It reads
 * files only: no network, no docker.
 *
 * WHERE: every docker-compose*.yml / compose*.yml (and .yaml) in the tree. For
 * each service, the values of `environment:` (list and map form) and of
 * `command:`, with ${VAR:-default} resolved to its default.
 *
 * WHICH VALUES: a URL (scheme://host[:port]), a host:port pair, a libpq style
 * `host=H port=P` pair (the DATABASE_URL of the bootstrap service), and a
 * FOO_HOST variable with its FOO_PORT sibling in the same environment (the
 * way the backend is handed its database and cache). A host that is
 * localhost, a loopback or wildcard address is counted, not asserted. A value
 * still holding a variable with no default, and a service whose image the tree
 * does not say, are counted and printed too.
 *
 * ASSERTED: (1) the host is a service name, container_name or network alias
 * the same compose file defines; (2) the port (the scheme's default when none
 * is written) is one that service listens on inside the container: for a
 * service built from, or tagged like, a Dockerfile that copies apps/backend
 * or apps/web, the application's own settings as healthcheck-urls-served.test.ts
 * reads them (config.go defaults, the service's environment over the
 * Dockerfile's ENV); for third-party images, THIRD_PARTY_PORTS below.
 *
 * KNOWN_GAPS lists each disagreement with its file, service, variable and
 * reason. The test fails on an unlisted disagreement and on a listed gap that
 * no longer exists, and on a run that checked no value at all.
 */

const ROOT = join(__dirname, '..', '..', '..');
const ROOT_COMPOSE = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;
const DOCKERFILE_NAME = /^(?:Dockerfile(?:\.[\w.-]+)?|[\w.-]+\.Dockerfile|Containerfile)$/;

const SKIP_DIRS = new Set([
  '.git', 'node_modules', '.next', 'out', 'build', 'dist', 'coverage', '.turbo', '.venv',
  'venv', '.tox', '__pycache__', '.pytest_cache', '.mypy_cache', 'vendor', 'target',
  'playwright-report', 'test-results',
]);

interface Gap {
  file: string; // repository-relative compose file
  service: string; // service whose environment or command holds the value
  variable: string; // environment variable name, or `command`
  why: string;
}

/** Values found today whose host or port the tree does not agree with. */
const KNOWN_GAPS: Gap[] = [];

// ---------------------------------------------------------------------------

type Obj = Record<string, any>;
type Kind = 'backend' | 'web';

const rel = (f: string) => f.slice(ROOT.length + 1).split('\\').join('/');
const read = (r: string) => readFileSync(join(ROOT, r), 'utf8');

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

const tree: string[] = [];
walk(ROOT, tree);
const composeFiles = tree.filter((f) => COMPOSE_NAME.test(basename(f))).map(rel).sort();
const dockerfiles = tree.filter((f) => DOCKERFILE_NAME.test(basename(f))).map(rel).sort();

/** Compose interpolation: ${VAR}, $VAR, ${VAR:-d}, ${VAR-d}, ${VAR:?m}, ${VAR?m}; undefined when unresolved. */
function interpolate(s: string, vars: Record<string, string>): string | undefined {
  let unresolved = false;
  let prev: string;
  let out = s;
  do {
    prev = out;
    out = out.replace(/\$\{(\w+)(?:(:?[-?])([^${}]*))?\}|\$(\w+)/g, (_, a, op, arg, b) => {
      const name = a ?? b;
      const v = vars[name];
      if (v !== undefined && !(op?.startsWith(':') && v === '')) return v;
      if (op === ':-' || op === '-') return arg;
      unresolved = true;
      return '';
    });
  } while (out !== prev && /\$\{/.test(out));
  return unresolved ? undefined : out;
}

/** KEY=value lines of the *.env files (not a bare .env) beside a compose file. */
function envFilesBeside(file: string): Record<string, string> {
  const dir = join(ROOT, dirname(file));
  const vars: Record<string, string> = {};
  for (const n of readdirSync(dir)) {
    if (!/^[^.][\w.-]*\.env$/.test(n)) continue;
    for (const line of readFileSync(join(dir, n), 'utf8').split('\n')) {
      const m = /^\s*(?:export\s+)?(\w+)=(.*)$/.exec(line);
      if (m) vars[m[1]] = m[2].trim().replace(/^(['"])(.*)\1$/, '$2');
    }
  }
  return vars;
}

function environmentOf(svc: Obj, vars: Record<string, string>): Record<string, string> {
  const env: Record<string, string> = {};
  const raw = svc.environment;
  const put = (k: string, v: unknown) => {
    if (v === null || v === undefined) return;
    const val = interpolate(String(v), vars);
    if (val !== undefined) env[k] = val;
  };
  if (Array.isArray(raw)) {
    for (const e of raw) {
      const s = String(e);
      const i = s.indexOf('=');
      if (i > 0) put(s.slice(0, i), s.slice(i + 1));
    }
  } else if (raw && typeof raw === 'object') {
    for (const [k, v] of Object.entries(raw)) put(k, v);
  }
  return env;
}

const imageRepo = (image: string) => image.replace(/@sha256:[0-9a-f]+$/, '').replace(/:[\w.-]+$/, '');

// --- Dockerfiles: what each builds and its final-stage environment ---

interface DockerfileInfo {
  kind: Kind | null;
  env: Record<string, string>;
}

function readDockerfile(file: string): DockerfileInfo {
  const lines = read(file).replace(/\\\r?\n/g, ' ').split('\n');
  let kind: Kind | null = null;
  let env: Record<string, string> = {};
  for (const line of lines) {
    if (/^\s*FROM\s/i.test(line)) env = {};
    const copy = /^\s*(?:COPY|ADD)\s+(.*)$/i.exec(line);
    if (copy && !/--from=/.test(copy[1])) {
      const words = copy[1].split(/\s+/).filter((w) => w && !w.startsWith('--'));
      for (const w of words.slice(0, -1)) {
        if (/^\.?\/?apps\/backend(\/|$)/.test(w)) kind = 'backend';
        else if (/^\.?\/?apps\/web(\/|$)/.test(w)) kind = kind ?? 'web';
      }
    }
    const e = /^\s*ENV\s+(.*)$/i.exec(line);
    if (e) {
      const body = e[1].trim();
      if (/^\w+=/.test(body)) {
        for (const m of body.matchAll(/(\w+)=("([^"]*)"|'([^']*)'|\S*)/g)) env[m[1]] = m[3] ?? m[4] ?? m[2];
      } else {
        const m = /^(\w+)\s+(.*)$/.exec(body);
        if (m) env[m[1]] = m[2].replace(/^(['"])(.*)\1$/, '$2');
      }
    }
  }
  return { kind, env };
}

const dockerfileInfo = new Map(dockerfiles.map((f) => [f, readDockerfile(f)]));

/** Image repository -> Dockerfile, from compose services that both build and tag an image. */
const builtImages = new Map<string, string>();
for (const file of composeFiles) {
  const doc = load(read(file)) as Obj | null;
  for (const svc of Object.values<Obj>(doc?.services ?? {})) {
    if (!svc?.build || typeof svc.image !== 'string') continue;
    const df = dockerfileOfBuild(file, svc.build);
    const image = interpolate(svc.image, envFilesBeside(file));
    if (df && image) builtImages.set(imageRepo(image), df);
  }
}

function dockerfileOfBuild(file: string, build: unknown): string | null {
  const b = typeof build === 'string' ? { context: build } : (build as Obj);
  const context = posix.normalize(posix.join(dirname(file), String(b.context ?? '.')));
  const df = posix.normalize(posix.join(context, String(b.dockerfile ?? 'Dockerfile')));
  return existsSync(join(ROOT, df)) ? df : null;
}

// --- What the backend and web app listen on and serve ---

const SERVER_DIR = 'apps/backend/cmd/server';
const CONFIG_GO = 'apps/backend/internal/config/config.go';

function goConsts(texts: string[]): Map<string, string> {
  const consts = new Map<string, string>();
  for (const t of texts) for (const m of t.matchAll(/\b([A-Za-z_]\w*)\s*:?=\s*"([^"]*)"/g)) consts.set(m[1], m[2]);
  return consts;
}

function funcBody(text: string, name: string): string {
  const start = text.search(new RegExp(`func\\s+${name}\\s*\\(`));
  if (start < 0) return '';
  let i = text.indexOf('{', text.indexOf(')', start));
  const from = i;
  let depth = 0;
  for (; i < text.length; i++) {
    if (text[i] === '{') depth++;
    else if (text[i] === '}' && --depth === 0) break;
  }
  return text.slice(from, i + 1);
}

function routesIn(texts: string[], consts: Map<string, string>): Set<string> {
  const value = (lit: string | undefined, id: string | undefined) => lit ?? (id ? consts.get(id) : undefined);
  const routes = new Set<string>();
  for (const t of texts) {
    const prefixes = new Map<string, string>([['app', '']]);
    for (const m of t.matchAll(/\b(\w+)\s*:?=\s*(\w+)\.Group\(\s*(?:"([^"]*)"|([A-Za-z_]\w*))/g)) {
      const base = prefixes.get(m[2]);
      const p = value(m[3], m[4]);
      if (base !== undefined && p !== undefined) prefixes.set(m[1], base + p);
    }
    for (const m of t.matchAll(/\b(\w+)\.(Get|Head|All)\(\s*(?:"([^"]*)"|([A-Za-z_]\w*))/g)) {
      const base = prefixes.get(m[1]);
      const p = value(m[3], m[4]);
      if (base !== undefined && p !== undefined) routes.add(base + p);
    }
  }
  return routes;
}

const serverTexts = readdirSync(join(ROOT, SERVER_DIR))
  .filter((n) => n.endsWith('.go') && !n.endsWith('_test.go'))
  .map((n) => read(`${SERVER_DIR}/${n}`).replace(/^\s*\/\/.*$/gm, ''));
const configText = read(CONFIG_GO);
const consts = goConsts([...serverTexts, configText]);

const apiRoutes = routesIn(serverTexts, consts);
const metricsRoutes = routesIn(serverTexts.map((t) => funcBody(t, 'newMetricsApp')).filter(Boolean), consts);

const apiPortSetting = /\bPort:\s*getEnv\("(\w+)",\s*"(\d+)"\)/.exec(configText);
const metricsSetting = /\bMetricsListenAddr:\s*getEnv\("(\w+)",\s*(?:"([^"]*)"|(\w+))\)/.exec(configText);

/** Next's standalone server: the port variable and its default. */
function nextPortSetting(): { name: string; fallback: string } {
  for (const base of ['apps/web/node_modules', 'node_modules']) {
    const f = join(ROOT, base, 'next', 'dist', 'build', 'utils.js');
    if (!existsSync(f)) continue;
    const m = /currentPort\s*=\s*parseInt\(process\.env\.(\w+),\s*10\)\s*\|\|\s*(\d+)/.exec(readFileSync(f, 'utf8'));
    if (m) return { name: m[1], fallback: m[2] };
  }
  return { name: 'PORT', fallback: '3000' };
}
const nextPort = nextPortSetting();

interface Listener {
  port: string;
  routes: (path: string) => boolean;
  what: string;
}

function webServes(path: string): boolean {
  const segs = path.split('/').filter(Boolean).map((s) => decodeURIComponent(s));
  const isFile = (d: string) => readdirSync(d).some((n) => /^(page|route)\.(tsx|ts|jsx|js|mdx)$/.test(n));
  const visit = (dir: string, i: number): boolean => {
    if (i === segs.length && isFile(dir)) return true;
    for (const n of readdirSync(dir)) {
      const full = join(dir, n);
      if (!statSync(full).isDirectory()) continue;
      if (/^\(.*\)$/.test(n) && visit(full, i)) return true;
      if (/^\[\[\.\.\.[^\]]+\]\]$/.test(n) && isFile(full)) return true;
      if (i < segs.length && /^\[\.\.\.[^\]]+\]$/.test(n) && isFile(full)) return true;
      if (i < segs.length && (n === segs[i] || /^\[[^\].]+\]$/.test(n)) && visit(full, i + 1)) return true;
    }
    return false;
  };
  return visit(join(ROOT, 'apps', 'web', 'app'), 0);
}

function listeners(kind: Kind, env: Record<string, string>): Listener[] {
  if (kind === 'web') {
    return [{ port: env[nextPort.name] ?? nextPort.fallback, routes: webServes, what: 'the web app' }];
  }
  const out: Listener[] = [];
  if (apiPortSetting) {
    out.push({
      port: env[apiPortSetting[1]] ?? apiPortSetting[2],
      routes: (p) => apiRoutes.has(p),
      what: `the backend API (${apiPortSetting[1]})`,
    });
  }
  if (metricsSetting) {
    const addr = env[metricsSetting[1]] ?? metricsSetting[2] ?? consts.get(metricsSetting[3]) ?? '';
    const port = /:(\d+)$/.exec(addr)?.[1];
    if (port) out.push({ port, routes: (p) => metricsRoutes.has(p), what: `the backend metrics listener (${metricsSetting[1]})` });
  }
  return out;
}


// --- Third-party images: ports they listen on inside the container ---

const THIRD_PARTY_PORTS: Array<[RegExp, string[]]> = [
  [/(^|\/)(timescale\/timescaledb[\w-]*|postgres|postgis\/postgis|pgvector\/pgvector)$/, ['5432']],
  [/(^|\/)(redis|valkey\/valkey)$/, ['6379']],
  [/(^|\/)elasticsearch$/, ['9200', '9300']],
  [/(^|\/)minio$/, ['9000', '9001']],
  [/(^|\/)nats$/, ['4222', '6222', '8222']],
  [/(^|\/)prometheus$/, ['9090']],
  [/(^|\/)grafana$/, ['3000']],
  [/(^|\/)loki$/, ['3100']],
  [/(^|\/)promtail$/, ['9080']],
  [/(^|\/)tempo$/, ['3200', '4317', '4318']],
  [/(^|\/)opentelemetry-collector(-contrib)?$/, ['4317', '4318', '8888', '8889', '13133']],
];

// --- Reading the values ---

const LOCAL_HOST = /^(localhost|127\.\d+\.\d+\.\d+|0\.0\.0\.0|\[?::1\]?|\[?::\]?)$/;
const UNSET = '\u0001';

/** Like interpolate, but a variable with no value and no default becomes UNSET. */
function lenient(s: string, vars: Record<string, string>): string {
  let out = s;
  for (let i = 0; i < 5 && /\$\{|\$\w/.test(out); i++) {
    out = out.replace(/\$\{(\w+)(?:(:?[-?+])([^${}]*))?\}|\$(\w+)/g, (_, a, op, arg, b) => {
      const v = vars[a ?? b];
      if (v !== undefined && !(op?.startsWith(':') && v === '')) return v;
      if (op === ':-' || op === '-') return arg;
      return UNSET;
    });
  }
  return out;
}

interface Value {
  file: string;
  service: string;
  variable: string;
  host: string;
  port: string; // '' when it cannot be told
  text: string;
}

const values: Value[] = [];
const counted: string[] = [];
const unresolved: string[] = [];

const HOST_PART = String.raw`(?:\[[^\]]+\]|[A-Za-z0-9_.${UNSET}-]+)`;
const URL_RE = new RegExp(String.raw`\b([a-z][a-z0-9+.-]*)://(?:[^\s/@'"]*@)?(${HOST_PART})(?::([0-9${UNSET}]+))?`, 'gi');
const PAIR_RE = new RegExp(String.raw`(?<![\w/.:=@-])(${HOST_PART}):([0-9]{2,5})(?![\w.-])`, 'g');
const DEFAULT_PORTS: Record<string, string> = {
  http: '80', https: '443', postgres: '5432', postgresql: '5432', redis: '6379', rediss: '6379',
  nats: '4222', amqp: '5672', mysql: '3306', mongodb: '27017', ws: '80', wss: '443', grpc: '443',
};

function collect(file: string, service: string, variable: string, raw: string, vars: Record<string, string>): void {
  const text = lenient(raw, vars);
  const found: Array<{ host: string; port: string; scheme?: string }> = [];
  let rest = text;
  for (const m of text.matchAll(URL_RE)) {
    found.push({ host: m[2].replace(/^\[|\]$/g, ''), port: m[3] ?? DEFAULT_PORTS[m[1].toLowerCase()] ?? '', scheme: m[1] });
  }
  rest = text.replace(URL_RE, ' ');
  for (const m of rest.matchAll(PAIR_RE)) found.push({ host: m[1].replace(/^\[|\]$/g, ''), port: m[2] });
  const dsn = /\bhost=(\S+)\s+port=(\S+)/.exec(text);
  if (dsn) found.push({ host: dsn[1], port: dsn[2] });
  for (const f of found) {
    const where = `${file} ${service} ${variable}`;
    if (LOCAL_HOST.test(f.host)) counted.push(`${where}: ${f.host}:${f.port} (local host)`);
    else if (f.host.includes(UNSET) || f.port.includes(UNSET) || f.host === '') unresolved.push(`${where}: ${text.replace(/\u0001/g, '?')} (variable with no default)`);
    else if (f.port === '') unresolved.push(`${where}: ${f.host} (no port told)`);
    else values.push({ file, service, variable, host: f.host, port: f.port, text: raw });
  }
}

function commandText(c: unknown): string {
  return Array.isArray(c) ? c.map(String).join(' ') : typeof c === 'string' ? c : '';
}

interface Defined {
  names: Map<string, string>; // name -> service key
  services: Obj;
  vars: Record<string, string>;
}

function definedNames(file: string): Defined {
  const doc = load(read(file)) as Obj | null;
  const services: Obj = doc?.services ?? {};
  const vars = envFilesBeside(file);
  const names = new Map<string, string>();
  for (const [key, svc] of Object.entries<Obj>(services)) {
    names.set(key, key);
    if (typeof svc?.container_name === 'string') {
      const n = interpolate(svc.container_name, vars);
      if (n) names.set(n, key);
    }
    const nets = svc?.networks;
    if (nets && !Array.isArray(nets)) {
      for (const n of Object.values<Obj>(nets)) for (const a of n?.aliases ?? []) names.set(String(a), key);
    }
  }
  return { names, services, vars };
}

function listenPorts(file: string, d: Defined, key: string): { ports: string[]; why: string } {
  const svc = d.services[key] as Obj;
  let df: string | null = null;
  let image = '';
  if (svc.build) df = dockerfileOfBuild(file, svc.build);
  if (typeof svc.image === 'string') {
    image = interpolate(svc.image, d.vars) ?? '';
    if (!df && image) df = builtImages.get(imageRepo(image)) ?? null;
  }
  const info = df ? dockerfileInfo.get(df) : undefined;
  if (info?.kind) {
    const env = { ...info.env, ...environmentOf(svc, d.vars) };
    return { ports: listeners(info.kind, env).map((l) => l.port), why: '' };
  }
  if (image) {
    const repo = imageRepo(image);
    for (const [re, ports] of THIRD_PARTY_PORTS) if (re.test(repo)) return { ports, why: '' };
    return { ports: [], why: `image ${repo} is neither built in this tree nor in THIRD_PARTY_PORTS` };
  }
  return { ports: [], why: svc.image ? `image ${svc.image} is not resolved` : 'no image to tell the ports from' };
}

interface Gap2 { file: string; service: string; variable: string; why: string }
const found: Gap2[] = [];
const portUnknown: string[] = [];

for (const file of composeFiles) {
  const d = definedNames(file);
  for (const [name, svc] of Object.entries<Obj>(d.services)) {
    if (!svc || typeof svc !== 'object') continue;
    const env: Array<[string, string]> = [];
    const raw = svc.environment;
    if (Array.isArray(raw)) {
      for (const e of raw) {
        const s = String(e);
        const i = s.indexOf('=');
        if (i > 0) env.push([s.slice(0, i), s.slice(i + 1)]);
      }
    } else if (raw && typeof raw === 'object') {
      for (const [k, v] of Object.entries(raw)) if (v !== null && v !== undefined) env.push([k, String(v)]);
    }
    for (const [k, v] of env) collect(file, name, k, v, d.vars);
    // FOO_HOST with its FOO_PORT sibling
    for (const [k, v] of env) {
      const m = /^(.*)_HOST$/.exec(k);
      if (!m) continue;
      const p = env.find(([k2]) => k2 === `${m[1]}_PORT`);
      if (p && v !== '' && !/^[\w.-]+:\d+$/.test(v)) collect(file, name, `${k}+${p[0]}`, `${v}:${p[1]}`, d.vars);
    }
    const cmd = commandText(svc.command);
    if (cmd) collect(file, name, 'command', cmd, d.vars);
  }
}

for (const v of values) {
  const d = definedNames(v.file);
  const key = d.names.get(v.host);
  if (!key) {
    found.push({ file: v.file, service: v.service, variable: v.variable, why: `host ${v.host} is not a service, container_name or alias of the file (${[...d.names.keys()].join(', ')})` });
    continue;
  }
  const { ports, why } = listenPorts(v.file, d, key);
  if (ports.length === 0) {
    portUnknown.push(`${v.file} ${v.service} ${v.variable}: ${v.host}:${v.port} (${why})`);
    continue;
  }
  if (!ports.includes(v.port)) {
    found.push({ file: v.file, service: v.service, variable: v.variable, why: `${key} listens on ${ports.join(', ')}, not ${v.port}` });
  }
}

const gapKey = (g: { file: string; service: string; variable: string }) => `${g.file} | ${g.service} | ${g.variable}`;

describe('service addresses in the compose files name a defined service and a port it listens on', () => {
  it('reads the compose files and checks at least one value', () => {
    console.log(`checked: ${values.length}; local host (not asserted): ${counted.length}; unresolved: ${unresolved.length}; port unknown: ${portUnknown.length}`);
    for (const v of values) console.log(`  checked ${v.file} ${v.service} ${v.variable}: ${v.host}:${v.port}`);
    for (const c of counted) console.log(`  local: ${c}`);
    for (const c of unresolved) console.log(`  unresolved: ${c}`);
    for (const c of portUnknown) console.log(`  port unknown: ${c}`);
    for (const f of ROOT_COMPOSE) expect(composeFiles).toContain(f);
    expect(values.length).toBeGreaterThan(0);
  });

  it('reads the listeners where it looks', () => {
    expect(apiPortSetting, `Port: getEnv(...) in ${CONFIG_GO}`).not.toBeNull();
    expect(metricsSetting, `MetricsListenAddr: getEnv(...) in ${CONFIG_GO}`).not.toBeNull();
    expect(builtImages.size).toBeGreaterThan(0);
  });

  it('the gaps are exactly the listed ones', () => {
    const listed = KNOWN_GAPS.map(gapKey);
    const unlisted = found.filter((g) => !listed.includes(gapKey(g))).map((g) => `${gapKey(g)}: ${g.why}`);
    expect(unlisted, 'addresses that disagree with the tree').toEqual([]);
    const gone = KNOWN_GAPS.filter((g) => !found.some((f) => gapKey(f) === gapKey(g))).map(gapKey);
    expect(gone, 'listed gaps that no longer exist').toEqual([]);
  });
});
