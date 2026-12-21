import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Ports the compose files publish reach a port the service in the container
 * listens on (gaps listed).
 *
 * A self-hoster opens the host port a compose file publishes and expects the
 * service to answer. A mapping whose container side is a port nothing listens
 * on, or listens on only on the container's loopback, answers with a reset; two
 * services that publish the same host port on one address stop the second from
 * starting. The neighbouring compose tests hold the programs, healthchecks,
 * build inputs and service names; this one holds the `ports:` mappings. It
 * reads files only: no network, no docker.
 *
 * WHERE: every docker-compose*.yml / compose*.yml (and .yaml) found by walking
 * the tree. Each `ports:` entry of each service, in short syntax
 * ([ip:][host[-range]:]container[-range][/proto]) and long syntax (target,
 * published, host_ip, protocol). Variables resolve to their defaults
 * (`${VAR:-default}`, `${VAR-default}`); a side left unresolved is printed and
 * not judged.
 *
 * LISTENERS of a service built from a Dockerfile of this tree (by `build:`, or
 * by an image that a compose build in the tree tags): the environment is the
 * service's environment over the ENV of the Dockerfile's final stage. A
 * Dockerfile that copies apps/backend is the backend: its API on the variable
 * and default of `Port: getEnv(...)` in internal/config/config.go, bound to the
 * host ListenHost gives inside a container, and its metrics listener on
 * `MetricsListenAddr: getEnv(...)` and its default constant. One that copies
 * apps/web is the web app: Next's standalone server.js, whose port and host
 * variables and defaults are read from Next's template under node_modules.
 *
 * LISTENERS of a third-party image come from THIRD_PARTY below: the image's
 * default ports, changed by the service's command, environment or the config
 * file the command names (read from the volume that mounts it). An image in
 * neither group fails the test until it gets an entry.
 *
 * COLLISIONS: two services of one file start together unless both have
 * `profiles:` and share none. Two of their mappings collide on the same host
 * port and protocol when the host addresses are equal or either is every
 * interface (no address, 0.0.0.0 or ::), since a bind on every interface takes
 * the port on each address.
 *
 * KNOWN_GAPS lists each mismatch found today with its file, service, mapping
 * and reason. The test fails on an unlisted mismatch and on a listed one that
 * no longer exists.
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
  service: string; // the service, or "a + b" for two services that collide
  mapping: string; // the ports entry as written, or host address:port/protocol of a collision
  why: string;
}

/** Published ports found today that reach no listener, or collide. */
const KNOWN_GAPS: Gap[] = [
  {
    file: 'docker-compose.yml',
    service: 'nats',
    mapping: '127.0.0.1:${AIM_NATS_MONITOR_PORT:-8222}:8222',
    why: 'the command "--jetstream --store_dir=/data" replaces the image CMD and with it /etc/nats/nats-server.conf, the only thing that turns the monitoring port on, and it passes no -m / --http_port, so nothing listens on 8222',
  },
];

// ---------------------------------------------------------------------------

type Obj = Record<string, any>;
type Kind = 'backend' | 'web';

interface Listener {
  port: number;
  host: string; // '' or 0.0.0.0 / :: for every interface
  protocol: string;
  what: string;
}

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

/** Defaults only: what a compose file gives with no variable set. */
const byDefault = (s: string) => interpolate(s, {});

/** KEY=value lines of the *.env files (not a bare .env) beside a compose file; used to resolve image names only. */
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

/** The service's environment: env_file entries found in the tree, then environment, resolved to defaults. */
function environmentOf(file: string, svc: Obj): Record<string, string> {
  const env: Record<string, string> = {};
  const put = (k: string, v: unknown) => {
    if (v === null || v === undefined) return;
    const val = byDefault(String(v));
    if (val !== undefined) env[k] = val;
  };
  const envFiles = svc.env_file === undefined ? [] : Array.isArray(svc.env_file) ? svc.env_file : [svc.env_file];
  for (const ef of envFiles) {
    const p = posix.normalize(posix.join(dirname(file), String(typeof ef === 'object' ? ef.path : ef)));
    if (!existsSync(join(ROOT, p))) continue;
    for (const line of read(p).split('\n')) {
      const m = /^\s*(?:export\s+)?(\w+)=(.*)$/.exec(line);
      if (m) env[m[1]] = m[2].trim().replace(/^(['"])(.*)\1$/, '$2');
    }
  }
  const raw = svc.environment;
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

// --- Dockerfiles of this tree: what each builds and its final-stage environment ---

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

function dockerfileOfBuild(file: string, build: unknown): string | null {
  const b = typeof build === 'string' ? { context: build } : (build as Obj);
  const context = posix.normalize(posix.join(dirname(file), String(b.context ?? '.')));
  const df = posix.normalize(posix.join(context, String(b.dockerfile ?? 'Dockerfile')));
  return existsSync(join(ROOT, df)) ? df : null;
}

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

// --- What the backend and the web app bind ---

const CONFIG_GO = 'apps/backend/internal/config/config.go';
const configText = read(CONFIG_GO);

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

const apiPortSetting = /\bPort:\s*getEnv\("(\w+)",\s*"(\d+)"\)/.exec(configText);
const metricsSetting = /\bMetricsListenAddr:\s*getEnv\("(\w+)",\s*(?:"([^"]*)"|(\w+))\)/.exec(configText);
const metricsDefault = metricsSetting
  ? metricsSetting[2] ?? new RegExp(`\\b${metricsSetting[3]}\\s*=\\s*"([^"]*)"`).exec(configText)?.[1]
  : undefined;
const listenHostBody = funcBody(configText, 'ListenHost');
const apiHostVar = /getenv\("(\w+)"\)/.exec(listenHostBody)?.[1];
const apiHostInContainer = /inContainer\(\)\s*\{\s*return\s+"([^"]*)"/.exec(listenHostBody)?.[1];

/** Next's standalone server: the port and host variables and their defaults. */
function nextSettings(): { port: [string, string]; host: [string, string]; from: string } {
  for (const base of ['apps/web/node_modules', 'node_modules']) {
    const f = join(ROOT, base, 'next', 'dist', 'build', 'utils.js');
    if (!existsSync(f)) continue;
    const t = readFileSync(f, 'utf8');
    const p = /currentPort\s*=\s*parseInt\(process\.env\.(\w+),\s*10\)\s*\|\|\s*(\d+)/.exec(t);
    const h = /hostname\s*=\s*process\.env\.(\w+)\s*\|\|\s*'([^']*)'/.exec(t);
    if (p && h) return { port: [p[1], p[2]], host: [h[1], h[2]], from: rel(f) };
  }
  return { port: ['PORT', '3000'], host: ['HOSTNAME', '0.0.0.0'], from: 'fallback' };
}
const nextServer = nextSettings();

const splitAddr = (addr: string): { host: string; port: number | null } => {
  const m = /^(?:\[([^\]]*)\]|([^:]*))?:(\d+)$/.exec(addr.trim());
  return m ? { host: m[1] ?? m[2] ?? '', port: Number(m[3]) } : { host: '', port: null };
};

function ownListeners(kind: Kind, env: Record<string, string>): Listener[] {
  if (kind === 'web') {
    const port = Number(env[nextServer.port[0]] || nextServer.port[1]);
    const host = env[nextServer.host[0]] || nextServer.host[1];
    return [{ port, host, protocol: 'tcp', what: `the web app (${nextServer.port[0]})` }];
  }
  const out: Listener[] = [];
  if (apiPortSetting) {
    const host = (apiHostVar && env[apiHostVar]) || apiHostInContainer || '0.0.0.0';
    out.push({ port: Number(env[apiPortSetting[1]] || apiPortSetting[2]), host, protocol: 'tcp', what: `the backend API (${apiPortSetting[1]})` });
  }
  if (metricsSetting) {
    const a = splitAddr(env[metricsSetting[1]] || metricsDefault || '');
    if (a.port !== null) out.push({ port: a.port, host: a.host, protocol: 'tcp', what: `the backend metrics listener (${metricsSetting[1]})` });
  }
  return out;
}

// --- Third-party images ---

interface Ctx {
  command: string[] | null; // null when the service sets no command (the image's CMD runs)
  env: Record<string, string>;
  config: (path: string | undefined) => Obj | null; // a config file the command names, from the volume that mounts it
}

function flag(cmd: string[] | null, names: string[]): string | undefined {
  if (!cmd) return undefined;
  for (let i = 0; i < cmd.length; i++) {
    for (const n of names) {
      if (cmd[i] === n && i + 1 < cmd.length) return cmd[i + 1];
      if (cmd[i].startsWith(`${n}=`)) return cmd[i].slice(n.length + 1);
    }
  }
  return undefined;
}

const tcp = (port: number, host: string, what: string): Listener => ({ port, host, protocol: 'tcp', what });
const addrListener = (addr: string | undefined, fallback: string, what: string): Listener[] => {
  const a = splitAddr(addr ?? fallback);
  return a.port === null ? [] : [tcp(a.port, a.host, what)];
};
const num = (v: unknown, d: number) => (v === undefined || v === null || v === '' ? d : Number(v));

/** Image repository -> the ports its program listens on, by default and as the service changes them. */
const THIRD_PARTY: Record<string, (c: Ctx) => Listener[]> = {
  // PostgreSQL (TimescaleDB) listens on 5432; the server reads PGPORT for its default port, and -p overrides it.
  'timescale/timescaledb': (c) => [tcp(Number(flag(c.command, ['-p']) ?? c.env.PGPORT ?? 5432), '', 'postgres')],
  // redis-server listens on 6379 on every interface of the container unless --port names another.
  redis: (c) => [tcp(Number(flag(c.command, ['--port']) ?? 6379), '', 'redis-server')],
  // Elasticsearch serves HTTP on 9200 and the transport protocol on 9300; http.port / transport.port in the environment change them.
  'docker.elastic.co/elasticsearch/elasticsearch': (c) => [
    tcp(Number(c.env['http.port'] ?? 9200), '', 'elasticsearch HTTP'),
    tcp(Number(c.env['transport.port'] ?? 9300), '', 'elasticsearch transport'),
  ],
  // MinIO serves its API on :9000 (--address); the console listens on a fixed port only when --console-address names one, otherwise on a random one.
  'minio/minio': (c) => [
    ...addrListener(flag(c.command, ['--address']), ':9000', 'minio API'),
    ...(flag(c.command, ['--console-address']) ? addrListener(flag(c.command, ['--console-address']), '', 'minio console') : []),
  ],
  // NATS: the image's CMD loads /etc/nats/nats-server.conf (client port 4222, monitoring 8222). A command
  // replaces that CMD, so the server then listens on 4222 (-p) and serves monitoring only when -m / --http_port is given.
  nats: (c) => {
    if (c.command === null || flag(c.command, ['-c', '--config'])) return [tcp(4222, '', 'nats client'), tcp(8222, '', 'nats monitoring')];
    const m = flag(c.command, ['-m', '--http_port']);
    return [tcp(Number(flag(c.command, ['-p', '--port']) ?? 4222), '', 'nats client'), ...(m ? [tcp(Number(m), '', 'nats monitoring')] : [])];
  },
  // Prometheus serves on 0.0.0.0:9090 unless --web.listen-address names another address.
  'prom/prometheus': (c) => addrListener(flag(c.command, ['--web.listen-address']), '0.0.0.0:9090', 'prometheus'),
  // Grafana serves on 3000; GF_SERVER_HTTP_PORT and GF_SERVER_HTTP_ADDR in the environment change it.
  'grafana/grafana': (c) => [tcp(Number(c.env.GF_SERVER_HTTP_PORT || 3000), c.env.GF_SERVER_HTTP_ADDR ?? '', 'grafana')],
  // Loki serves HTTP on 3100 and gRPC on 9095, or the server.http_listen_port / grpc_listen_port of the -config.file it is given.
  'grafana/loki': (c) => {
    const s = c.config(flag(c.command, ['-config.file', '--config.file']))?.server ?? {};
    return [tcp(num(s.http_listen_port, 3100), s.http_listen_address ?? '', 'loki HTTP'), tcp(num(s.grpc_listen_port, 9095), s.grpc_listen_address ?? '', 'loki gRPC')];
  },
  // Tempo serves HTTP on 3200 and gRPC on 9095, or the server ports of its -config.file, plus the OTLP endpoints its distributor's receivers name.
  'grafana/tempo': (c) => {
    const cfg = c.config(flag(c.command, ['-config.file', '--config.file']));
    const s = cfg?.server ?? {};
    const otlp = cfg?.distributor?.receivers?.otlp?.protocols ?? {};
    return [
      tcp(num(s.http_listen_port, 3200), s.http_listen_address ?? '', 'tempo HTTP'),
      tcp(num(s.grpc_listen_port, 9095), s.grpc_listen_address ?? '', 'tempo gRPC'),
      ...(otlp.grpc ? addrListener(otlp.grpc.endpoint, 'localhost:4317', 'tempo OTLP gRPC') : []),
      ...(otlp.http ? addrListener(otlp.http.endpoint, 'localhost:4318', 'tempo OTLP HTTP') : []),
    ];
  },
  // The collector listens where its --config says: the OTLP receiver's gRPC and HTTP endpoints, the health_check
  // extension when enabled, and its own metrics reader. Each component defaults to localhost (4317, 4318, 13133, 8888).
  'otel/opentelemetry-collector-contrib': (c) => {
    const cfg = c.config(flag(c.command, ['--config'])) ?? {};
    const out: Listener[] = [];
    for (const [name, r] of Object.entries<Obj>(cfg.receivers ?? {})) {
      if (!/^otlp(\/|$)/.test(name)) continue;
      if (r?.protocols && 'grpc' in r.protocols) out.push(...addrListener(r.protocols.grpc?.endpoint, 'localhost:4317', `${name} gRPC`));
      if (r?.protocols && 'http' in r.protocols) out.push(...addrListener(r.protocols.http?.endpoint, 'localhost:4318', `${name} HTTP`));
    }
    const exts: string[] = cfg.service?.extensions ?? [];
    for (const e of exts.filter((x) => /^health_check(\/|$)/.test(x))) out.push(...addrListener(cfg.extensions?.[e]?.endpoint, 'localhost:13133', e));
    const metrics = cfg.service?.telemetry?.metrics ?? {};
    const readers: Obj[] = metrics.readers ?? [];
    const proms = readers.map((r) => r?.pull?.exporter?.prometheus).filter(Boolean);
    if (proms.length) for (const p of proms) out.push(tcp(num(p.port, 8888), p.host ?? 'localhost', 'collector self-metrics'));
    else if (metrics.level !== 'none') out.push(...addrListener(metrics.address, 'localhost:8888', 'collector self-metrics'));
    return out;
  },
};

// --- The mappings ---

interface Pair {
  hostIp: string; // '' for every interface
  hostPorts: number[]; // empty: an ephemeral host port
  container: number;
  protocol: string;
}

function range(s: string): number[] | null {
  const m = /^(\d+)(?:-(\d+))?$/.exec(s);
  if (!m) return null;
  const lo = Number(m[1]);
  const hi = Number(m[2] ?? m[1]);
  return Array.from({ length: hi - lo + 1 }, (_, i) => lo + i);
}

function pairsOf(hostIp: string, host: string | null, container: string, protocol: string): Pair[] | string {
  const cs = range(container);
  if (!cs) return `container side "${container}" is not a port or range`;
  const hs = host === null || host === '' ? [] : range(host);
  if (!hs) return `host side "${host}" is not a port or range`;
  const ip = hostIp.replace(/^\[|\]$/g, '');
  if (hs.length === cs.length) return cs.map((c, i) => ({ hostIp: ip, hostPorts: [hs[i]], container: c, protocol }));
  if (hs.length === 0) return cs.map((c) => ({ hostIp: ip, hostPorts: [], container: c, protocol }));
  if (cs.length === 1) return [{ hostIp: ip, hostPorts: hs, container: cs[0], protocol }];
  return `host range ${host} and container range ${container} differ in length`;
}

function parseEntry(entry: unknown): { text: string; pairs: Pair[] | string } {
  if (entry && typeof entry === 'object') {
    const e = entry as Obj;
    const text = `target=${e.target} published=${e.published ?? ''} host_ip=${e.host_ip ?? ''} protocol=${e.protocol ?? 'tcp'}`;
    const target = byDefault(String(e.target ?? ''));
    const published = e.published === undefined ? '' : byDefault(String(e.published));
    const ip = e.host_ip === undefined ? '' : byDefault(String(e.host_ip));
    if (target === undefined || published === undefined || ip === undefined) return { text, pairs: 'a variable has no default' };
    return { text, pairs: pairsOf(ip, published, target, String(e.protocol ?? 'tcp')) };
  }
  const text = String(entry);
  const s = byDefault(text);
  if (s === undefined) return { text, pairs: 'a variable has no default' };
  const [body, protocol = 'tcp'] = s.split('/');
  let ip = '';
  let rest = body;
  const v6 = /^\[([^\]]+)\]:(.*)$/.exec(body);
  if (v6) {
    ip = v6[1];
    rest = v6[2];
  }
  const parts = rest.split(':');
  if (parts.length === 3 && !v6) return { text, pairs: pairsOf(parts[0], parts[1], parts[2], protocol) };
  if (parts.length === 2) return { text, pairs: pairsOf(ip, parts[0], parts[1], protocol) };
  if (parts.length === 1) return { text, pairs: pairsOf(ip, null, parts[0], protocol) };
  return { text, pairs: `"${s}" is not a ports entry` };
}

function commandWords(command: unknown): string[] | null {
  if (command === undefined || command === null) return null;
  if (Array.isArray(command)) return command.map((w) => byDefault(String(w)) ?? String(w));
  const s = byDefault(String(command)) ?? String(command);
  return [...s.matchAll(/"([^"]*)"|'([^']*)'|(\S+)/g)].map((m) => m[1] ?? m[2] ?? m[3]);
}

/** The tree file a volume of the service mounts at a container path, parsed as YAML. */
function configFromVolumes(file: string, svc: Obj, path: string | undefined): Obj | null {
  if (!path) return null;
  for (const v of svc.volumes ?? []) {
    let source: string | undefined;
    let target: string | undefined;
    if (typeof v === 'string') [source, target] = v.split(':');
    else if (v && typeof v === 'object') [source, target] = [v.source, v.target];
    if (!source || !target || !/^\.{0,2}\//.test(source) || source.startsWith('/')) continue;
    let hostPath: string | null = null;
    if (target === path) hostPath = posix.join(dirname(file), source);
    else if (path.startsWith(`${target.replace(/\/$/, '')}/`)) hostPath = posix.join(dirname(file), source, path.slice(target.replace(/\/$/, '').length + 1));
    if (hostPath && existsSync(join(ROOT, hostPath)) && statSync(join(ROOT, hostPath)).isFile()) {
      return (load(read(posix.normalize(hostPath))) as Obj | null) ?? {};
    }
  }
  return null;
}

interface Judged {
  file: string;
  service: string;
  entry: string;
  what: string; // what listens, or 'built: backend' etc.
  listeners: Listener[];
  pairs: Pair[];
}

const judged: Judged[] = [];
const notJudged: string[] = [];
const unidentified: string[] = [];
const filesWithPorts = new Set<string>();
const startTogether: { file: string; services: Map<string, string[] | null> }[] = [];

for (const file of composeFiles) {
  const doc = load(read(file)) as Obj | null;
  const services: Obj = doc?.services ?? {};
  const vars = envFilesBeside(file);
  const profiles = new Map<string, string[] | null>();
  for (const [name, svc] of Object.entries<Obj>(services)) {
    profiles.set(name, Array.isArray(svc?.profiles) && svc.profiles.length ? svc.profiles.map(String) : null);
    const ports: unknown[] = svc?.ports ?? [];
    if (!ports.length) continue;
    filesWithPorts.add(file);

    let listeners: Listener[] | null = null;
    let what = '';
    const df = svc.build ? dockerfileOfBuild(file, svc.build) : typeof svc.image === 'string' ? builtImages.get(imageRepo(interpolate(svc.image, vars) ?? '')) : undefined;
    const info = df ? dockerfileInfo.get(df) : undefined;
    if (info?.kind) {
      listeners = ownListeners(info.kind, { ...info.env, ...environmentOf(file, svc) });
      what = `${info.kind} built from ${df}`;
    } else if (!df && typeof svc.image === 'string') {
      const image = interpolate(svc.image, vars);
      const entry = image === undefined ? undefined : THIRD_PARTY[imageRepo(image)];
      if (entry) {
        listeners = entry({
          command: commandWords(svc.command),
          env: environmentOf(file, svc),
          config: (p) => configFromVolumes(file, svc, p),
        });
        what = `third-party ${imageRepo(image!)}`;
      }
    }
    if (listeners === null) {
      unidentified.push(`${file} ${name} (image ${svc.image ?? '-'}, build ${df ?? (svc.build ? 'not found' : '-')})`);
      continue;
    }
    for (const p of ports) {
      const { text, pairs } = parseEntry(p);
      if (typeof pairs === 'string') {
        notJudged.push(`${file} ${name} "${text}": ${pairs}`);
        continue;
      }
      judged.push({ file, service: name, entry: text, what, listeners, pairs });
    }
  }
  startTogether.push({ file, services: profiles });
}

// --- Judging ---

const ALL = new Set(['', '0.0.0.0', '::']);
const loopback = (h: string) => /^(localhost|127\.\d+\.\d+\.\d+|::1|\[::1\])$/.test(h);

function reaches(p: Pair, ls: Listener[]): boolean {
  return ls.some((l) => l.port === p.container && l.protocol === p.protocol && !loopback(l.host));
}

const found: Gap[] = [];
for (const j of judged) {
  const missed = j.pairs.filter((p) => !reaches(p, j.listeners));
  if (!missed.length) continue;
  const on = j.listeners.map((l) => `${l.what} on ${l.host || '*'}:${l.port}/${l.protocol}`).join(', ');
  found.push({
    file: j.file,
    service: j.service,
    mapping: j.entry,
    why: `container ${missed.length > 1 ? 'ports' : 'port'} ${missed.map((p) => `${p.container}/${p.protocol}`).join(', ')} ${missed.length > 1 ? 'reach' : 'reaches'} no listener of ${j.what} (${on || 'none'})`,
  });
}

const apart = (a: string[] | null, b: string[] | null) => a !== null && b !== null && !a.some((x) => b.includes(x));
const sameAddress = (a: string, b: string) => a === b || ALL.has(a) || ALL.has(b);
for (const { file, services } of startTogether) {
  const ms = judged.filter((j) => j.file === file);
  for (let i = 0; i < ms.length; i++) {
    for (let k = i + 1; k < ms.length; k++) {
      const [a, b] = [ms[i], ms[k]];
      if (a.service === b.service || apart(services.get(a.service) ?? null, services.get(b.service) ?? null)) continue;
      for (const pa of a.pairs) {
        for (const pb of b.pairs) {
          if (pa.protocol !== pb.protocol || !sameAddress(pa.hostIp, pb.hostIp)) continue;
          for (const port of pa.hostPorts.filter((x) => pb.hostPorts.includes(x))) {
            const [s1, s2] = [a.service, b.service].sort();
            found.push({
              file,
              service: `${s1} + ${s2}`,
              mapping: `${pa.hostIp || '*'}:${port}/${pa.protocol}`,
              why: `${a.service} ("${a.entry}") and ${b.service} ("${b.entry}") start together and both publish host port ${port}`,
            });
          }
        }
      }
    }
  }
}

const key = (g: Gap) => `${g.file} | ${g.service} | ${g.mapping}`;
const uniqueFound = [...new Map(found.map((g) => [key(g), g])).values()];

describe('ports the compose files publish reach a port the service listens on', () => {
  it('finds the compose files by walking the tree, and their published ports', () => {
    console.log(`compose files: ${composeFiles.join(', ')}`);
    console.log(`ports entries judged: ${judged.length}; not judged: ${notJudged.length}`);
    for (const j of judged) console.log(`  ${j.file} ${j.service} "${j.entry}" (${j.what})`);
    for (const n of notJudged) console.log(`  not judged: ${n}`);
    for (const f of ROOT_COMPOSE) expect(composeFiles).toContain(f);
    for (const f of ROOT_COMPOSE) expect(filesWithPorts.has(f), f).toBe(true);
    expect(judged.some((j) => j.what.startsWith('backend'))).toBe(true);
    expect(judged.some((j) => j.what.startsWith('web'))).toBe(true);
    expect(judged.some((j) => j.what.startsWith('third-party'))).toBe(true);
  });

  it('reads the listeners of the backend and the web app where it looks', () => {
    expect(apiPortSetting, `Port: getEnv(...) in ${CONFIG_GO}`).not.toBeNull();
    expect(metricsSetting, `MetricsListenAddr: getEnv(...) in ${CONFIG_GO}`).not.toBeNull();
    expect(metricsDefault, 'the metrics listener default').toMatch(/:\d+$/);
    expect(apiHostVar, `the host variable ListenHost reads in ${CONFIG_GO}`).toBeDefined();
    expect(apiHostInContainer, `the host ListenHost gives inside a container in ${CONFIG_GO}`).toBeDefined();
    expect(builtImages.size).toBeGreaterThan(0);
  });

  it('knows what listens in every service that publishes a port', () => {
    expect(unidentified, 'services built from no backend / web app Dockerfile and on an image THIRD_PARTY lacks').toEqual([]);
  });

  it('the gaps are exactly the listed ones', () => {
    const listed = KNOWN_GAPS.map(key);
    const unlisted = uniqueFound.filter((g) => !listed.includes(key(g))).map((g) => `${key(g)}: ${g.why}`);
    expect(unlisted, 'published ports that reach no listener, or collide').toEqual([]);
    const gone = KNOWN_GAPS.filter((g) => !uniqueFound.some((f) => key(f) === key(g))).map(key);
    expect(gone, 'listed gaps that no longer exist').toEqual([]);
  });
});
