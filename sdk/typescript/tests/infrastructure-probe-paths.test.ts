import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';
import { load, loadAll } from 'js-yaml';

/**
 * Every HTTP path the files under infrastructure/deployment and
 * infrastructure/monitoring ask of the backend or the web app is a route that
 * service serves.
 *
 * A liveness, readiness or startup probe that asks for a path the service does
 * not serve leaves a deployment that never becomes ready; a load balancer's
 * health check on such a path drains every target; a scrape path the service
 * does not serve leaves monitoring empty. Each is met only after an operator
 * has deployed. tests/container-health-probe-routes.test.ts holds the compose
 * files and Dockerfiles; this test leaves those out and reads every other file
 * of the two folders as text, whatever its format:
 *
 *   - Kubernetes and Azure Container Apps YAML or JSON: livenessProbe,
 *     readinessProbe, startupProbe and probes[] entries with an httpGet.path,
 *     the service told by the container's image and name.
 *   - AWS: `aws elbv2 create-target-group` / `modify-target-group` commands
 *     (in scripts or in Markdown code blocks), the path being
 *     --health-check-path or, when absent on an HTTP target group, the "/"
 *     AWS probes by default; and ECS task-definition "healthCheck" commands
 *     that call curl or wget, the service told by the container's image and
 *     name.
 *   - Google Cloud Run: --startup-probe / --liveness-probe flags with
 *     httpGet.path on `gcloud run deploy NAME`, the service told by NAME and
 *     --image.
 *   - Prometheus scrape_configs: each static target's host and port with
 *     metrics_path (default /metrics), the service told by the compose
 *     service of that host name. A target on the backend's metrics listener
 *     port is judged against that listener's routes, any other against the
 *     API's. Promtail jobs (static configs labelled __path__) tail files and
 *     are not HTTP.
 *   - Any other health-check path key (healthCheckPath, HealthCheckPath,
 *     health_check_path) whose service the file does not name.
 *
 * A path whose service cannot be told with confidence is not guessed at: it is
 * counted, and the count printed. So are paths asked of services that are not
 * this project's (Prometheus, Grafana, Loki, Postgres, Redis).
 *
 * Backend: a route is one registered as app.<Method>("/path" ...) in the
 * non-test .go files of apps/backend/cmd/server (a path may be a string
 * constant of the package); the metrics listener's routes are those of
 * newMetricsApp. Web app: a page.* or route.* file under apps/web/app, route
 * groups (x) left out of the path and [param] segments matching any segment.
 *
 * KNOWN_GAPS lists a path its service does not serve. An unlisted gap fails,
 * and so does a listed one that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['infrastructure/deployment', 'infrastructure/monitoring'];

interface Gap {
  file: string;
  service: string;
  path: string;
  why: string;
}

/** Paths asked of a project service that the service does not serve. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'infrastructure/deployment/README.md',
    service: 'aim-backend-tg',
    path: '/',
    why:
      'The ALB section creates the backend target group (port 8080) without --health-check-path, so ' +
      'AWS health-checks GET /; the backend registers no / route and answers 404, which leaves every ' +
      'target unhealthy. The backend serves /health and /health/ready.',
  },
];

type Kind = 'backend' | 'web' | 'other' | 'unknown';
type Listener = 'api' | 'metrics';

interface Found {
  file: string;
  service: string;
  kind: Kind;
  listener: Listener;
  method: string;
  path: string;
  how: string;
}

interface Hosts {
  /** Compose service name -> kind. */
  kinds: Map<string, Kind>;
  /** The port of the backend's dedicated metrics listener. */
  metricsPort: string;
}

function walk(dir: string, out: string[]): void {
  if (!existsSync(dir)) return;
  for (const name of readdirSync(dir)) {
    if (name === 'node_modules' || name === '.git' || name === '.next') continue;
    const full = join(dir, name);
    if (statSync(full).isDirectory()) walk(full, out);
    else out.push(full);
  }
}

const rel = (f: string) => f.slice(ROOT.length + 1).split('\\').join('/');

/** Backend or web app by image, Dockerfile or name; 'other' when it names neither. */
function classify(...words: string[]): Kind {
  const s = words.join(' ').toLowerCase();
  if (/aim-server|apps\/backend|backend/.test(s)) return 'backend';
  if (/aim-dashboard|apps\/web|frontend/.test(s)) return 'web';
  return 'other';
}

/**
 * As classify, for a deployment's own names, which no compose file vouches for:
 * a name or image that names neither the backend nor the web app is 'unknown'.
 */
function classifyNamed(...words: string[]): Kind {
  const kind = classify(...words);
  return kind === 'other' ? 'unknown' : kind;
}

/** The first http(s) URL of a command on curl or wget, with its method; null when not an HTTP probe. */
function httpProbe(cmd: string): { method: string; path: string; port: string; host: string } | null {
  if (!/\b(curl|wget)\b/.test(cmd)) return null;
  const m = /(https?):\/\/([^\s/:'"]+)(?::(\d+))?(\/[^\s'"?#]*)?/.exec(cmd);
  if (!m) return null;
  let method = 'GET';
  const x = /(?:-X|--request)\s+([A-Za-z]+)/.exec(cmd);
  if (x) method = x[1].toUpperCase();
  else if (/--post-data|--post-file|\s-d\s|--data/.test(cmd)) method = 'POST';
  return { method, path: m[4] ?? '/', port: m[3] ?? '', host: m[2] };
}

const isComposeOrDockerfile = (file: string) =>
  /(^|\/)(docker-)?compose[^/]*\.ya?ml$/.test(file) || /(^|\/)Dockerfile[^/]*$/.test(file);

// --- Readers: each takes a file's name and text, and returns what it asks ---

/** Probes of containers in parsed YAML or JSON: Kubernetes httpGet probes and Azure Container Apps probes[]. */
function readContainerProbes(file: string, doc: unknown, out: Found[]): void {
  const visit = (node: unknown): void => {
    if (Array.isArray(node)) {
      node.forEach(visit);
      return;
    }
    if (!node || typeof node !== 'object') return;
    const o = node as Record<string, unknown>;
    const probes: Array<[string, unknown]> = [];
    for (const key of ['livenessProbe', 'readinessProbe', 'startupProbe']) {
      if (o[key] !== undefined) probes.push([key, o[key]]);
    }
    if (Array.isArray(o.probes)) {
      for (const p of o.probes) probes.push([`${(p as { type?: string })?.type ?? 'probe'} probe`, p]);
    }
    if (probes.length > 0) {
      const kind = classifyNamed(String(o.image ?? ''), String(o.name ?? ''));
      for (const [how, p] of probes) {
        const get = (p as { httpGet?: { path?: unknown } } | null)?.httpGet;
        if (!get) continue; // tcpSocket, exec or grpc: not HTTP
        out.push({
          file,
          service: String(o.name ?? o.image ?? '?'),
          kind,
          listener: 'api',
          method: 'GET',
          path: typeof get.path === 'string' ? get.path : '/',
          how,
        });
      }
    }
    for (const v of Object.values(o)) visit(v);
  };
  visit(doc);
}

/** Prometheus static scrape targets in parsed YAML. */
function readScrapeJobs(file: string, doc: unknown, hosts: Hosts, out: Found[]): void {
  const jobs = (doc as { scrape_configs?: unknown } | null)?.scrape_configs;
  if (!Array.isArray(jobs)) return;
  for (const job of jobs as Array<Record<string, any>>) {
    const statics: Array<Record<string, any>> = job?.static_configs ?? [];
    for (const s of statics) {
      if (s?.labels?.__path__ !== undefined) continue; // Promtail tails files; not HTTP
      for (const t of s?.targets ?? []) {
        const [host, port = ''] = String(t).split(':');
        const kind = hosts.kinds.get(host) ?? 'unknown';
        out.push({
          file,
          service: `${job.job_name} (${t})`,
          kind,
          listener: kind === 'backend' && port === hosts.metricsPort ? 'metrics' : 'api',
          method: 'GET',
          path: job.metrics_path ?? '/metrics',
          how: 'scrape',
        });
      }
    }
  }
}

/** A flag's value in a command line: --name value, --name=value, quoted or not. */
function flag(cmd: string, name: string): string | undefined {
  const m = new RegExp(`--${name}(?:=|\\s+)(?:"([^"]*)"|'([^']*)'|(\\S+))`).exec(cmd);
  return m ? m[1] ?? m[2] ?? m[3] : undefined;
}

/** Commands in shell, Markdown or any other text: load balancer, ECS and Cloud Run health checks. */
function readCommands(file: string, text: string, out: Found[]): void {
  const joined = text.replace(/\\\r?\n/g, ' ');
  for (const line of joined.split('\n')) {
    if (/\belbv2\s+(create|modify)-target-group\b/.test(line)) {
      if (/--health-check-enabled(?:=|\s+)false/i.test(line)) continue;
      const protocol = (flag(line, 'health-check-protocol') ?? flag(line, 'protocol') ?? 'HTTP').toUpperCase();
      if (protocol !== 'HTTP' && protocol !== 'HTTPS') continue;
      const name = flag(line, 'name') ?? '';
      out.push({
        file,
        service: name || '?',
        kind: classifyNamed(name),
        listener: 'api',
        method: 'GET',
        path: flag(line, 'health-check-path') ?? '/',
        how: flag(line, 'health-check-path') ? 'ALB health check' : 'ALB health check (AWS default path)',
      });
    }
    const run = /\bgcloud\s+run\s+(?:deploy|services\s+update)\s+(?:"([^"]+)"|'([^']+)'|([^\s-]\S*))/.exec(line);
    if (run) {
      const name = run[1] ?? run[2] ?? run[3] ?? '';
      for (const which of ['startup-probe', 'liveness-probe']) {
        const v = flag(line, which);
        const path = v ? /httpGet\.path=([^,\s]+)/.exec(v) : null;
        if (!path) continue; // TCP or gRPC probe, or none
        out.push({
          file,
          service: name,
          kind: classifyNamed(name, flag(line, 'image') ?? ''),
          listener: 'api',
          method: 'GET',
          path: path[1],
          how: `Cloud Run ${which}`,
        });
      }
    }
  }
  // ECS task definitions: "healthCheck": {"command": [...]}, the container being the last
  // "name" before the last "image" ahead of it.
  for (const m of text.matchAll(/"healthCheck"\s*:\s*\{\s*"command"\s*:\s*\[([^\]]*)\]/g)) {
    const before = text.slice(0, m.index ?? 0);
    const images = [...before.matchAll(/"image"\s*:\s*"([^"]*)"/g)];
    const image = images.length ? images[images.length - 1] : undefined;
    const names = image ? [...before.slice(0, image.index ?? 0).matchAll(/"name"\s*:\s*"([^"]*)"/g)] : [];
    const name = names.length ? names[names.length - 1][1] : '';
    const cmd = [...m[1].matchAll(/"((?:[^"\\]|\\.)*)"/g)].map((x) => x[1]).join(' ');
    const p = httpProbe(cmd);
    if (!p) continue;
    out.push({
      file,
      service: name || image?.[1] || '?',
      kind: classifyNamed(image?.[1] ?? '', name),
      listener: 'api',
      method: p.method,
      path: p.path,
      how: 'ECS healthCheck',
    });
  }
}

/** Health-check path keys no other reader understands; their service is not told. */
function readOtherHealthPaths(file: string, text: string, out: Found[]): void {
  for (const m of text.matchAll(/\b(healthCheckPath|HealthCheckPath|health_check_path|healthcheck_path)["']?\s*[:=]\s*["']?(\/[^"'\s,}]*)/g)) {
    out.push({ file, service: '?', kind: 'unknown', listener: 'api', method: 'GET', path: m[2], how: m[1] });
  }
}

/** Everything one file asks, by its name and text. */
function readFile(file: string, text: string, hosts: Hosts): Found[] {
  const out: Found[] = [];
  const docs: unknown[] = [];
  if (/\.ya?ml$/.test(file)) {
    try {
      docs.push(...loadAll(text));
    } catch {
      // not YAML after all; the text readers still see it
    }
  } else if (/\.json$/.test(file)) {
    try {
      docs.push(JSON.parse(text));
    } catch {
      // template JSON; the text readers still see it
    }
  }
  for (const d of docs) {
    readContainerProbes(file, d, out);
    readScrapeJobs(file, d, hosts, out);
  }
  readCommands(file, text, out);
  readOtherHealthPaths(file, text, out);
  return out;
}

// --- Which compose service each host name is ---

function composeHosts(): Hosts {
  const kinds = new Map<string, Kind>();
  let metricsPort = '';
  for (const file of ['docker-compose.yml', 'docker-compose.quickstart.yml']) {
    if (!existsSync(join(ROOT, file))) continue;
    const doc = load(readFileSync(join(ROOT, file), 'utf8')) as { services?: Record<string, any> } | null;
    for (const [name, svc] of Object.entries<any>(doc?.services ?? {})) {
      const build = typeof svc.build === 'string' ? { context: svc.build } : svc.build ?? {};
      const kind = classify(String(svc.image ?? ''), String(build.dockerfile ?? ''), name);
      if (!kinds.has(name) || kind !== 'other') kinds.set(name, kind);
      if (kind !== 'backend') continue;
      const env = svc.environment ?? [];
      const entries = Array.isArray(env) ? env.map(String) : Object.entries(env).map(([k, v]) => `${k}=${v}`);
      for (const e of entries) {
        const m = /^METRICS_LISTEN_ADDR=.*:(\d+)$/.exec(e);
        if (m && !metricsPort) metricsPort = m[1];
      }
    }
  }
  if (!metricsPort) {
    const wiring = readFileSync(join(ROOT, 'apps', 'backend', 'cmd', 'server', 'metrics_wiring.go'), 'utf8');
    metricsPort = /default 127\.0\.0\.1:(\d+)/.exec(wiring)?.[1] ?? '';
  }
  return { kinds, metricsPort };
}

// --- What the services serve ---

function backendRoutes(): { api: Set<string>; metrics: Set<string> } {
  const dir = join(ROOT, 'apps', 'backend', 'cmd', 'server');
  const files = readdirSync(dir).filter((n) => n.endsWith('.go') && !n.endsWith('_test.go'));
  const texts = files.map((n) => readFileSync(join(dir, n), 'utf8').replace(/^\s*\/\/.*$/gm, ''));
  const consts = new Map<string, string>();
  for (const t of texts) {
    for (const m of t.matchAll(/\b([A-Za-z_]\w*)\s*=\s*"(\/[^"]*)"/g)) consts.set(m[1], m[2]);
  }
  const collect = (t: string, into: Set<string>) => {
    for (const m of t.matchAll(/\bapp\.(Get|Head|Post|Put|Patch|Delete|All)\(\s*(?:"([^"]*)"|([A-Za-z_]\w*))/g)) {
      const path = m[2] ?? consts.get(m[3]);
      if (path === undefined) continue;
      const method = m[1].toUpperCase();
      into.add(`${method} ${path}`);
      if (method === 'GET') into.add(`HEAD ${path}`);
    }
  };
  const api = new Set<string>();
  const metrics = new Set<string>();
  for (const t of texts) {
    const start = t.indexOf('func newMetricsApp(');
    if (start < 0) {
      collect(t, api);
      continue;
    }
    const end = t.indexOf('\n}\n', start);
    collect(t.slice(start, end), metrics);
    collect(t.slice(0, start) + t.slice(end), api);
  }
  return { api, metrics };
}

function webServes(path: string): boolean {
  const segs = path.split('/').filter(Boolean);
  const isFile = (d: string) => readdirSync(d).some((n) => /^(page|route)\.(tsx|ts|jsx|js|mdx)$/.test(n));
  const visit = (dir: string, i: number): boolean => {
    if (i === segs.length) return isFile(dir);
    for (const n of readdirSync(dir)) {
      const full = join(dir, n);
      if (!statSync(full).isDirectory()) continue;
      if (/^\(.*\)$/.test(n) && visit(full, i)) return true;
      if (n === segs[i] || /^\[[^\]]+\]$/.test(n)) {
        if (visit(full, i + 1)) return true;
      }
    }
    return false;
  };
  return visit(join(ROOT, 'apps', 'web', 'app'), 0);
}

const routes = backendRoutes();

function served(p: Found): boolean {
  const path = p.path.split('?')[0];
  if (p.kind === 'backend') {
    const set = p.listener === 'metrics' ? routes.metrics : routes.api;
    return set.has(`${p.method} ${path}`) || set.has(`ALL ${path}`);
  }
  return webServes(path);
}

// --- Reading the two folders ---

const hosts = composeHosts();
const files: string[] = [];
for (const folder of FOLDERS) walk(join(ROOT, folder), files);
const read = files
  .map(rel)
  .filter((f) => !isComposeOrDockerfile(f))
  .sort()
  .flatMap((f) => readFile(f, readFileSync(join(ROOT, f), 'utf8'), hosts));
const checked = read.filter((p) => p.kind === 'backend' || p.kind === 'web');
const otherServices = read.filter((p) => p.kind === 'other');
const unattributed = read.filter((p) => p.kind === 'unknown');

const key = (g: { file: string; service: string; path: string }) => `${g.file} | ${g.service} | ${g.path}`;
const gapsOf = (found: Found[]) => found.filter((p) => (p.kind === 'backend' || p.kind === 'web') && !served(p));

describe('paths the files under infrastructure/ ask of the services are routes they serve', () => {
  it('reads probe, health-check and scrape paths of both services', () => {
    console.log(
      `paths checked: ${checked.length}; asked of services not this project's: ${otherServices.length}; ` +
        `service not told with confidence, so not judged: ${unattributed.length}`,
    );
    for (const p of read) console.log(`  ${p.file} ${p.service} ${p.how} ${p.method} ${p.path} (${p.kind}, ${p.listener})`);
    expect(checked.length).toBeGreaterThan(0);
    expect(checked.some((p) => p.kind === 'backend')).toBe(true);
  });

  it('the backend registers its routes where the reading looks', () => {
    expect(routes.api.has('GET /health')).toBe(true);
    expect(routes.metrics.has('GET /metrics')).toBe(true);
    expect(routes.metrics.has('GET /health')).toBe(false);
    expect(hosts.kinds.get('backend')).toBe('backend');
    expect(hosts.metricsPort).toMatch(/^\d+$/);
  });

  it('catches a path no service serves, on an in-memory example', () => {
    const example = [
      'aws elbv2 create-target-group --name aim-backend-tg --protocol HTTP --port 8080 \\',
      '  --health-check-path /health/no-such-route',
      'aws elbv2 create-target-group --name aim-backend-tg-ok --protocol HTTP --port 8080 --health-check-path /health',
      'aws elbv2 create-target-group --name aim-backend-nlb --protocol TCP --port 8080',
      'gcloud run deploy "aim-frontend" --image=x/aim-frontend:latest --startup-probe=httpGet.path=/no-such-page',
      'gcloud run deploy mystery --image=x/y --liveness-probe=httpGet.path=/whatever',
    ].join('\n');
    const yaml = [
      'scrape_configs:',
      "  - job_name: 'backend'",
      "    static_configs: [{ targets: ['backend:" + hosts.metricsPort + "'] }]",
      "    metrics_path: '/health'",
      "  - job_name: 'logs'",
      "    static_configs: [{ targets: ['localhost'], labels: { __path__: '/var/log/*.log' } }]",
      '---',
      'spec:',
      '  containers:',
      '    - name: backend',
      '      image: ghcr.io/opena2a-org/aim-server:1',
      '      readinessProbe: { httpGet: { path: /ready-or-not, port: 8080 } }',
      '      livenessProbe: { tcpSocket: { port: 8080 } }',
    ].join('\n');
    const found = [...readFile('example.sh', example, hosts), ...readFile('example.yml', yaml, hosts)];
    expect(gapsOf(found).map(key)).toEqual([
      'example.sh | aim-backend-tg | /health/no-such-route',
      'example.sh | aim-frontend | /no-such-page',
      'example.yml | backend (backend:' + hosts.metricsPort + ') | /health',
      'example.yml | backend | /ready-or-not',
    ]);
    expect(found.filter((p) => p.kind === 'unknown').map((p) => p.service)).toEqual(['mystery']);
    expect(found.length).toBe(6);
  });

  it('the gaps are exactly the listed ones', () => {
    const found = gapsOf(read).map(key);
    const listed = KNOWN_GAPS.map(key);
    expect(found.filter((k) => !listed.includes(k)), 'unlisted gaps').toEqual([]);
    expect(listed.filter((k) => !found.includes(k)), 'listed gaps that no longer exist').toEqual([]);
  });
});
