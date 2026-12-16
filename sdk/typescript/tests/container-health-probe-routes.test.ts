import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';
import { load } from 'js-yaml';

/**
 * Every HTTP path a container definition probes on one of the project's own
 * services is a route that service serves.
 *
 * A health check that requests a path its service does not serve leaves the
 * container unhealthy for ever. Read: the healthcheck of every service in
 * docker-compose.yml, docker-compose.quickstart.yml and any compose file under
 * infrastructure/; every HEALTHCHECK of a Dockerfile under infrastructure/docker
 * and apps; and the scrape jobs (static targets and metrics_path) of the
 * Prometheus files under infrastructure/monitoring. A probe is HTTP when its
 * command calls curl or wget on an http(s) URL.
 *
 * Which service: a compose service whose image is ghcr.io/opena2a-org/aim-server
 * or whose build uses a Dockerfile under apps/backend or named *backend* is the
 * backend; aim-dashboard or a *frontend* / apps/web Dockerfile is the web app.
 * A Dockerfile is read the same way by its name. A scrape target is the backend
 * or web app when its host is a compose service of that kind.
 *
 * Backend: a route is one registered as app.<Method>("/path" ...) in the
 * non-test .go files of apps/backend/cmd/server (a path may be a string
 * constant of the package). The method is GET unless the command gives -X /
 * --request / --post-data; wget --spider and curl -I send HEAD, which a GET
 * route answers. Web app: a page.* or route.* file under apps/web/app, route
 * groups (x) left out of the path and [param] segments matching any one segment.
 *
 * Probes that are not HTTP, and probes of images that are not this project's,
 * are counted and printed, not judged.
 *
 * KNOWN_GAPS lists a probe whose path its service does not serve. An unlisted
 * gap fails, and so does a listed one that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');

interface Gap {
  file: string;
  service: string;
  path: string;
  why: string;
}

/** Probes of a project service whose path the service does not serve. */
const KNOWN_GAPS: readonly Gap[] = [];

type Kind = 'backend' | 'web' | 'other';

interface Probe {
  file: string;
  service: string;
  kind: Kind;
  method: string;
  path: string;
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

function classify(image: string, dockerfile: string, name: string): Kind {
  const s = `${image} ${dockerfile} ${name}`.toLowerCase();
  if (/aim-server|apps\/backend|backend/.test(s)) return 'backend';
  if (/aim-dashboard|apps\/web|frontend/.test(s)) return 'web';
  return 'other';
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

function commandOf(test: unknown): string {
  if (typeof test === 'string') return test;
  if (Array.isArray(test)) {
    const a = test.map(String);
    if (a[0] === 'NONE') return '';
    return a[0] === 'CMD-SHELL' || a[0] === 'CMD' ? a.slice(1).join(' ') : a.join(' ');
  }
  return '';
}

// --- Reading the container definitions ---

const probes: Probe[] = [];
let outOfScope = 0;
const serviceKinds = new Map<string, Kind>(); // compose service name -> kind

const composeFiles = ['docker-compose.yml', 'docker-compose.quickstart.yml']
  .filter((f) => existsSync(join(ROOT, f)));
{
  const all: string[] = [];
  walk(join(ROOT, 'infrastructure'), all);
  for (const f of all) if (/(^|\/)(docker-)?compose[^/]*\.ya?ml$/.test(rel(f))) composeFiles.push(rel(f));
}

for (const file of composeFiles) {
  const doc = load(readFileSync(join(ROOT, file), 'utf8')) as any;
  for (const [name, svc] of Object.entries<any>(doc?.services ?? {})) {
    const build = typeof svc.build === 'string' ? { context: svc.build } : svc.build ?? {};
    const kind = classify(String(svc.image ?? ''), String(build.dockerfile ?? ''), name);
    if (!serviceKinds.has(name) || kind !== 'other') serviceKinds.set(name, kind);
    const test = svc.healthcheck?.test;
    if (test === undefined) continue;
    const p = httpProbe(commandOf(test));
    if (!p || kind === 'other') {
      outOfScope++;
      continue;
    }
    probes.push({ file, service: name, kind, method: p.method, path: p.path });
  }
}

{
  const all: string[] = [];
  walk(join(ROOT, 'infrastructure', 'docker'), all);
  walk(join(ROOT, 'apps'), all);
  for (const f of all) {
    if (!/(^|\/)Dockerfile[^/]*$/.test(f)) continue;
    const text = readFileSync(f, 'utf8').replace(/\\\n/g, ' ');
    for (const line of text.split('\n')) {
      if (!/^\s*HEALTHCHECK\b/i.test(line) || /HEALTHCHECK\s+NONE/i.test(line)) continue;
      const p = httpProbe(line);
      const kind = classify('', rel(f), '');
      if (!p || kind === 'other') {
        outOfScope++;
        continue;
      }
      probes.push({ file: rel(f), service: rel(f), kind, method: p.method, path: p.path });
    }
  }
}

{
  const all: string[] = [];
  walk(join(ROOT, 'infrastructure', 'monitoring'), all);
  for (const f of all) {
    if (!/\.ya?ml$/.test(f)) continue;
    let doc: any;
    try {
      doc = load(readFileSync(f, 'utf8'));
    } catch {
      continue;
    }
    for (const job of doc?.scrape_configs ?? []) {
      const targets: string[] = (job.static_configs ?? []).flatMap((s: any) => s.targets ?? []);
      for (const t of targets) {
        const host = String(t).split(':')[0];
        const kind = serviceKinds.get(host) ?? 'other';
        if (kind === 'other') {
          outOfScope++;
          continue;
        }
        probes.push({
          file: rel(f),
          service: `${job.job_name} (${host})`,
          kind,
          method: 'GET',
          path: job.metrics_path ?? '/metrics',
        });
      }
    }
  }
}

// --- What the services serve ---

function backendRoutes(): Set<string> {
  const dir = join(ROOT, 'apps', 'backend', 'cmd', 'server');
  const files = readdirSync(dir).filter((n) => n.endsWith('.go') && !n.endsWith('_test.go'));
  const texts = files.map((n) => readFileSync(join(dir, n), 'utf8').replace(/^\s*\/\/.*$/gm, ''));
  const consts = new Map<string, string>();
  for (const t of texts) {
    for (const m of t.matchAll(/\b([A-Za-z_]\w*)\s*=\s*"(\/[^"]*)"/g)) consts.set(m[1], m[2]);
  }
  const routes = new Set<string>();
  for (const t of texts) {
    for (const m of t.matchAll(/\bapp\.(Get|Head|Post|Put|Patch|Delete|All)\(\s*(?:"([^"]*)"|([A-Za-z_]\w*))/g)) {
      const path = m[2] ?? consts.get(m[3]);
      if (path === undefined) continue;
      const method = m[1].toUpperCase();
      routes.add(`${method} ${path}`);
      if (method === 'GET') routes.add(`HEAD ${path}`);
    }
  }
  return routes;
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

function served(p: Probe): boolean {
  if (p.kind === 'backend') return routes.has(`${p.method} ${p.path}`) || routes.has(`ALL ${p.path}`);
  return p.method === 'GET' || p.method === 'HEAD' ? webServes(p.path) : webServes(p.path);
}

const key = (g: { file: string; service: string; path: string }) => `${g.file} | ${g.service} | ${g.path}`;

describe('container health probes request routes the services serve', () => {
  it('finds at least one HTTP probe of a project service', () => {
    console.log(
      `probes checked: ${probes.length}; out of scope (not HTTP or not this project's service): ${outOfScope}`,
    );
    for (const p of probes) console.log(`  ${p.file} ${p.service} ${p.method} ${p.path} (${p.kind})`);
    expect(probes.length).toBeGreaterThan(0);
    expect(probes.some((p) => p.kind === 'backend')).toBe(true);
    expect(probes.some((p) => p.kind === 'web')).toBe(true);
  });

  it('the backend registers its routes where the reading looks', () => {
    expect(routes.has('GET /health')).toBe(true);
  });

  it('the gaps are exactly the listed ones', () => {
    const found = probes.filter((p) => !served(p)).map(key);
    const listed = KNOWN_GAPS.map(key);
    expect(found.filter((k) => !listed.includes(k)), 'unlisted gaps').toEqual([]);
    expect(listed.filter((k) => !found.includes(k)), 'listed gaps that no longer exist').toEqual([]);
  });
});
