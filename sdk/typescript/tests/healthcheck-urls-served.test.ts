import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * URLs the compose and Dockerfile healthchecks request hit a port and route
 * the service serves (gaps listed).
 *
 * A healthcheck that asks for a port the service does not listen on, or a
 * path it does not register, never turns healthy: everything that waits on it
 * never starts and a quick start hangs with no message.
 * compose-depends-on-healthy.test.ts holds that a service waited on has a
 * healthcheck, compose-healthcheck-programs.test.ts that the program it runs
 * is in the image, and container-health-probe-routes.test.ts the path of the
 * root and infrastructure/ compose files. This test adds the port, and reads
 * every compose file in the tree. It reads files only: no network, no docker.
 *
 * WHERE: every docker-compose*.yml / compose*.yml (and .yaml) in the tree, and
 * the HEALTHCHECK instructions of every Dockerfile. Each http(s) URL in a
 * healthcheck's test (CMD, CMD-SHELL or string form) is a probe. A URL on
 * localhost, 127.x, 0.0.0.0 or ::1 probes the service itself; a URL on the
 * name of another service of the same file probes that service.
 *
 * WHICH SERVICE: a service with a build is the Dockerfile it builds; a service
 * on an image is the Dockerfile that a compose build in the tree tags with the
 * same repository (an ${VAR} image is read from the *.env files beside the
 * compose file). A Dockerfile that copies apps/backend is the backend, one
 * that copies apps/web the web app. Probes of any other service (third-party
 * images) are counted and printed, not judged.
 *
 * PORT: the environment is the compose service's environment over the ENV of
 * the Dockerfile's final stage. The backend listens on its API port, the
 * variable and default of `Port: getEnv(...)` in internal/config/config.go,
 * and on its metrics port, the port of `MetricsListenAddr: getEnv(...)` and
 * its default constant. The web app runs Next's standalone server.js, whose
 * port variable and default are read from Next's standalone template under
 * node_modules (PORT, 3000 when the template cannot be found).
 *
 * ROUTE: on the backend's API port, a path registered as
 * <app or group>.<Method>("/path" ...) in the non-test .go files of
 * apps/backend/cmd/server (string constants and app.Group prefixes followed);
 * on its metrics port, the routes of newMetricsApp. On the web app, a page.*
 * or route.* file under apps/web/app, route groups (x) left out of the path,
 * [param] matching one segment and [...param] / [[...param]] the rest.
 *
 * KNOWN_GAPS lists each mismatch found today with its file, line and reason.
 * The test fails on an unlisted mismatch and on a listed one that no longer
 * exists.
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
  file: string; // repository-relative compose file or Dockerfile
  line: number; // line of the URL in that file
  service: string; // compose service probed, or the Dockerfile itself
  url: string;
  why: string;
}

/** Healthcheck URLs found today whose port or path the probed service does not serve. */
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

// --- The probes ---

interface Probe {
  file: string;
  line: number;
  service: string;
  url: string;
  kind: Kind;
  env: Record<string, string>;
}

const probes: Probe[] = [];
const notJudged: string[] = [];
const LOCAL_HOST = /^(localhost|127\.\d+\.\d+\.\d+|0\.0\.0\.0|\[?::1\]?|\[?::\]?)$/;
const URL_RE = /https?:\/\/(?:\[[^\]]+\]|[^\s/:'"\\]+)(?::\d+)?(?:\/[^\s'"\\|;&)]*)?/g;

function commandOf(test: unknown): string {
  if (typeof test === 'string') return test;
  if (Array.isArray(test)) {
    const a = test.map(String);
    if (a[0] === 'NONE') return '';
    return a[0] === 'CMD-SHELL' || a[0] === 'CMD' ? a.slice(1).join(' ') : a.join(' ');
  }
  return '';
}

function lineOf(lines: string[], from: number, needle: string): number {
  for (let i = from; i < lines.length; i++) if (lines[i].includes(needle)) return i + 1;
  return lines.findIndex((l) => l.includes(needle)) + 1;
}

for (const file of composeFiles) {
  const text = read(file);
  const lines = text.split('\n');
  const doc = load(text) as Obj | null;
  const services: Obj = doc?.services ?? {};
  const vars = envFilesBeside(file);

  const kindAndEnv = (name: string): { kind: Kind | null; env: Record<string, string>; why: string } => {
    const svc = services[name] as Obj;
    let df: string | null = null;
    let why = '';
    if (svc.build) df = dockerfileOfBuild(file, svc.build);
    else if (typeof svc.image === 'string') {
      const image = interpolate(svc.image, vars);
      if (image === undefined) why = `image ${svc.image} is not resolved`;
      else df = builtImages.get(imageRepo(image)) ?? null;
      if (!df && !why) why = `image ${image} is not built in this tree`;
    }
    const info = df ? dockerfileInfo.get(df) : undefined;
    if (!info?.kind) return { kind: null, env: {}, why: why || `${df ?? 'no Dockerfile'} builds neither app` };
    return { kind: info.kind, env: { ...info.env, ...environmentOf(svc, vars) }, why };
  };

  for (const [name, svc] of Object.entries<Obj>(services)) {
    const test = svc?.healthcheck?.test;
    if (test === undefined || svc.healthcheck?.disable === true) continue;
    const header = lines.findIndex((l) => new RegExp(`^\\s{2}${name.replace(/[.-]/g, '\\$&')}:\\s*$`).test(l));
    for (const url of commandOf(test).match(URL_RE) ?? []) {
      const host = new URL(url).hostname;
      const target = LOCAL_HOST.test(host) ? name : services[host] ? host : null;
      const line = lineOf(lines, Math.max(header, 0), url);
      if (target === null) {
        notJudged.push(`${file}:${line} ${name} ${url} (host is not this service nor another of the file)`);
        continue;
      }
      const { kind, env, why } = kindAndEnv(target);
      if (kind === null) {
        notJudged.push(`${file}:${line} ${target} ${url} (${why})`);
        continue;
      }
      probes.push({ file, line, service: target, url, kind, env });
    }
  }
}

for (const file of dockerfiles) {
  const info = dockerfileInfo.get(file)!;
  const lines = read(file).split('\n');
  for (let i = 0; i < lines.length; i++) {
    if (!/^\s*HEALTHCHECK\b/i.test(lines[i]) || /^\s*HEALTHCHECK\s+NONE\b/i.test(lines[i])) continue;
    let instr = lines[i];
    for (let j = i; /\\\s*$/.test(lines[j]) && j + 1 < lines.length; j++) instr = instr.replace(/\\\s*$/, ' ') + lines[j + 1];
    for (const url of instr.match(URL_RE) ?? []) {
      const line = lineOf(lines, i, url);
      if (!info.kind || !LOCAL_HOST.test(new URL(url).hostname)) {
        notJudged.push(`${file}:${line} ${url} (${info.kind ? 'not a local host' : 'builds neither app'})`);
        continue;
      }
      probes.push({ file, line, service: file, url, kind: info.kind, env: info.env });
    }
  }
}

function judge(p: Probe): string | null {
  const u = new URL(p.url);
  const port = u.port || (u.protocol === 'https:' ? '443' : '80');
  const path = u.pathname || '/';
  const ls = listeners(p.kind, p.env);
  const on = ls.filter((l) => l.port === port);
  if (on.length === 0) {
    return `port ${port} is not one ${p.kind === 'web' ? 'the web app' : 'the backend'} listens on (${ls.map((l) => `${l.what}: ${l.port}`).join(', ')})`;
  }
  if (!on.some((l) => l.routes(path))) return `${path} is not a route ${on.map((l) => l.what).join(' or ')} serves`;
  return null;
}

const found = probes.flatMap((p) => {
  const why = judge(p);
  return why ? [{ file: p.file, line: p.line, service: p.service, url: p.url, why }] : [];
});
const key = (g: { file: string; service: string; url: string }) => `${g.file} | ${g.service} | ${g.url}`;

describe('healthcheck URLs hit a port and route the service serves', () => {
  it('reads the compose files, and finds probes of the backend and the web app', () => {
    console.log(`healthcheck URLs judged: ${probes.length}; not judged: ${notJudged.length}`);
    for (const p of probes) console.log(`  ${p.file}:${p.line} ${p.service} (${p.kind}) ${p.url}`);
    for (const n of notJudged) console.log(`  not judged: ${n}`);
    for (const f of ROOT_COMPOSE) expect(composeFiles).toContain(f);
    expect(probes.some((p) => p.kind === 'backend')).toBe(true);
    expect(probes.some((p) => p.kind === 'web')).toBe(true);
  });

  it('reads the listeners and routes where it looks', () => {
    expect(apiPortSetting, `Port: getEnv(...) in ${CONFIG_GO}`).not.toBeNull();
    expect(metricsSetting, `MetricsListenAddr: getEnv(...) in ${CONFIG_GO}`).not.toBeNull();
    expect(apiRoutes.has('/health')).toBe(true);
    expect(metricsRoutes.size).toBeGreaterThan(0);
    expect(webServes('/')).toBe(true);
    expect(builtImages.size).toBeGreaterThan(0);
  });

  it('the gaps are exactly the listed ones', () => {
    const listed = KNOWN_GAPS.map(key);
    const unlisted = found.filter((g) => !listed.includes(key(g))).map((g) => `${g.file}:${g.line} ${g.service} ${g.url}: ${g.why}`);
    expect(unlisted, 'healthcheck URLs the service does not serve').toEqual([]);
    const gone = KNOWN_GAPS.filter((g) => !found.some((f) => key(f) === key(g))).map(key);
    expect(gone, 'listed gaps that no longer exist').toEqual([]);
  });
});
