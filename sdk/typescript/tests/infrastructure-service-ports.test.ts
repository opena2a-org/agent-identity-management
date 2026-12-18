import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, sep } from 'path';

/**
 * Wherever a file under infrastructure/ names a port of the AIM backend or of
 * the web app, that port is one the service listens on.
 *
 * A deployment with a wrong container port, health-check address or scrape
 * target gets a container that never becomes healthy or a monitor that scrapes
 * nothing, with no error that says why. Read as text, never run:
 *
 *   - EXPOSE lines (the service is the Dockerfile's own name),
 *   - the container side of `docker run -p`, `--target-port`, `--port`,
 *     `containerPort`, and PORT / SERVER_PORT / APP_PORT settings,
 *   - scrape targets 'host:port' and URLs http(s)://host:port.
 *
 * The service is told from the file's own text: the Dockerfile's name, the
 * host name, or the command (continued lines joined) or the twelve lines above
 * it naming exactly one of backend / frontend. A port whose service cannot be
 * told, and a port of another program (database, cache, monitoring programs),
 * is left out and counted.
 *
 * Listened ports come from the tree: the backend's APP_PORT default in
 * apps/backend/internal/config and the metrics listener's default and compose
 * METRICS_LISTEN_ADDR; the web app's PORT in Dockerfile.frontend, its `next
 * dev --port` and the compose frontend's PORT; plus any APP_PORT / PORT the
 * compose files set for those services.
 *
 * KNOWN_GAPS lists a named port its service does not listen on. An unlisted
 * gap fails, and so does a listed one that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');

type Service = 'backend' | 'web';

interface Gap {
  file: string;
  line: number;
  service: Service;
  port: number;
  why: string;
}

/** Every port the files name for a service that the service does not listen on. */
const KNOWN_GAPS: readonly Gap[] = [];

/**
 * Files of infrastructure/ name the backend's and the web app's ports on every
 * line; none is wrong today, so KNOWN_GAPS is empty. Both services are named
 * (EXPOSE lines at least), which the tests below assert.
 */

interface Named {
  file: string;
  line: number;
  service: Service;
  port: number;
  text: string;
}

interface Scan {
  named: Named[];
  /** Ports left out: service not told, or another program's. */
  leftOut: number;
}

function walk(dir: string, out: string[] = []): string[] {
  if (!existsSync(dir)) return out;
  for (const name of readdirSync(dir).sort()) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) walk(p, out);
    else out.push(p);
  }
  return out;
}

const OTHER_HOSTS = /^(postgres|redis|prometheus|grafana|loki|promtail|alertmanager|node-exporter|localhost\.localdomain)$/i;
const OTHER_WORDS = /postgres|redis|rds|elasticache|database|cache|prometheus|grafana|loki|promtail/i;

function wordsOf(text: string): Set<Service> {
  const s = new Set<Service>();
  if (/backend/i.test(text)) s.add('backend');
  if (/frontend/i.test(text)) s.add('web');
  return s;
}

function only(s: Set<Service>): Service | null {
  return s.size === 1 ? [...s][0] : null;
}

/** Ports one non-comment line names, with the host when it is a target/URL. */
function portsOnLine(line: string): { port: number; host?: string }[] {
  const out: { port: number; host?: string }[] = [];
  let m: RegExpExecArray | null;
  const add = (re: RegExp, g = 1, hg?: number) => {
    const r = new RegExp(re.source, 'g');
    while ((m = r.exec(line))) out.push({ port: Number(m[g]), host: hg ? m[hg] : undefined });
  };
  if (/^\s*EXPOSE\s/.test(line)) add(/\b(\d{2,5})\b/);
  add(/docker run[^\n]*?-p\s+(?:[\d.]+:)?\d+:(\d+)/);
  add(/^\s*-p\s+(?:[\d.]+:)?\d+:(\d+)/);
  add(/--(?:target-)?port[=\s]+(\d+)/);
  add(/containerPort"?\s*[:=]\s*(\d+)/);
  add(/(?:^|[\s"'])(?:SERVER_PORT|APP_PORT|PORT)=(\d+)/);
  add(/"name"\s*:\s*"(?:SERVER_PORT|APP_PORT|PORT)"\s*,\s*"value"\s*:\s*"(\d+)"/);
  add(/^\s*ENV\s+PORT[= ](\d+)/);
  add(/['"]([A-Za-z][\w.-]*):(\d{2,5})['"]/, 2, 1);
  add(/https?:\/\/([A-Za-z][\w.${}-]*):(\d{2,5})/, 2, 1);
  return out;
}

export function scan(files: Record<string, string>): Scan {
  const named: Named[] = [];
  let leftOut = 0;
  for (const [file, text] of Object.entries(files)) {
    const lines = text.split('\n');
    const base = file.split('/').pop() ?? '';
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      if (/^\s*#/.test(line)) continue;
      for (const { port, host } of portsOnLine(line)) {
        // Command block: continued lines joined.
        let a = i;
        while (a > 0 && /\\\s*$/.test(lines[a - 1])) a--;
        let b = i;
        while (b < lines.length - 1 && /\\\s*$/.test(lines[b])) b++;
        const block = lines.slice(a, b + 1).join(' ');
        let service: Service | null = null;
        let other = false;
        if (/^Dockerfile\.backend$/.test(base)) service = 'backend';
        else if (/^Dockerfile\.frontend$/.test(base)) service = 'web';
        else if (host && /^(backend|aim-backend)$/i.test(host)) service = 'backend';
        else if (host && /^(frontend|aim-frontend)$/i.test(host)) service = 'web';
        else if (host && OTHER_HOSTS.test(host)) other = true;
        else {
          const own = block.replace(/(?:^|\s)#.*$/gm, '');
          if (OTHER_WORDS.test(own) && wordsOf(own).size === 0) other = true;
          else if (host && /NEXT_PUBLIC_API_URL/.test(own)) service = 'backend';
          else {
            service = only(wordsOf(own));
            if (!service && !host && wordsOf(own).size === 0 && !OTHER_WORDS.test(own)) {
              for (let k = a - 1; k >= Math.max(0, a - 12) && !service; k--) {
                const w = wordsOf(lines[k]);
                if (w.size === 1) service = only(w);
                else if (w.size > 1) break;
              }
            }
          }
        }
        if (other || !service) {
          leftOut++;
          continue;
        }
        named.push({ file, line: i + 1, service, port, text: line.trim() });
      }
    }
  }
  return { named, leftOut };
}

/** Ports in `text` after `re`'s first group, for settings that are numbers. */
function numbers(text: string, re: RegExp): number[] {
  const out: number[] = [];
  const r = new RegExp(re.source, re.flags.includes('g') ? re.flags : re.flags + 'g');
  let m: RegExpExecArray | null;
  while ((m = r.exec(text))) out.push(Number(m[1]));
  return out;
}

function read(rel: string): string {
  return readFileSync(join(ROOT, rel), 'utf8');
}

/** Ports each service listens on, from the tree. */
function listened(): Record<Service, Set<number>> {
  const backend = new Set<number>();
  const web = new Set<number>();
  backend.add(Number(/getEnv\("APP_PORT",\s*"(\d+)"\)/.exec(read('apps/backend/internal/config/config.go'))![1]));
  backend.add(Number(/DefaultMetricsListenAddr\s*=\s*"[^"]*:(\d+)"/.exec(read('apps/backend/internal/config/config.go'))![1]));
  web.add(Number(/^ENV\s+PORT[= ](\d+)/m.exec(read('infrastructure/docker/Dockerfile.frontend'))![1]));
  for (const p of numbers(read('apps/web/package.json'), /"dev":\s*"next dev --port (\d+)"/)) web.add(p);
  for (const f of ['docker-compose.yml', 'docker-compose.quickstart.yml']) {
    const text = read(f);
    for (const p of numbers(text, /METRICS_LISTEN_ADDR=[^\s:]*:(\d+)/)) backend.add(p);
    for (const p of numbers(text, /APP_PORT=(\d+)/)) backend.add(p);
    const front = /\n {2}frontend:\n([\s\S]*?)(?=\n {2}\S|\n\S|$)/.exec(text);
    if (front) for (const p of numbers(front[1], /- PORT=(\d+)/)) web.add(p);
  }
  return { backend, web };
}

function infrastructureFiles(): Record<string, string> {
  const files: Record<string, string> = {};
  for (const p of walk(join(ROOT, 'infrastructure'))) {
    if (/\.(json)$/.test(p)) continue; // dashboards name no service ports
    files[relative(ROOT, p).split(sep).join('/')] = readFileSync(p, 'utf8');
  }
  return files;
}

function wrong(s: Scan, ok: Record<Service, Set<number>>): Named[] {
  return s.named.filter((n) => !ok[n.service].has(n.port));
}

describe('ports the files under infrastructure/ name for the backend and the web app', () => {
  const result = scan(infrastructureFiles());
  const ok = listened();

  it('the listened ports are read from the tree', () => {
    expect(ok.backend.has(8080)).toBe(true);
    expect(ok.web.has(3000)).toBe(true);
  });

  it('examines ports of both services, and counts what it leaves out', () => {
    const backend = result.named.filter((n) => n.service === 'backend').length;
    const web = result.named.filter((n) => n.service === 'web').length;
    console.log(`infrastructure ports: backend ${backend}, web ${web}, left out ${result.leftOut}`);
    expect(backend).toBeGreaterThan(0);
    expect(web).toBeGreaterThan(0);
  });

  it('every named port is one its service listens on, unless listed', () => {
    const unlisted = wrong(result, ok).filter(
      (n) => !KNOWN_GAPS.some((g) => g.file === n.file && g.line === n.line && g.service === n.service && g.port === n.port),
    );
    expect(unlisted.map((n) => `${n.file}:${n.line} ${n.service} ${n.port}: ${n.text}`)).toEqual([]);
  });

  it('every listed gap still exists', () => {
    const stale = KNOWN_GAPS.filter(
      (g) => !wrong(result, ok).some((n) => g.file === n.file && g.line === n.line && g.service === n.service && g.port === n.port),
    );
    expect(stale).toEqual([]);
  });

  it('reports a wrong port on an in-memory fixture', () => {
    const fixture = scan({
      'infrastructure/docker/Dockerfile.backend': 'FROM x\nEXPOSE 9999\n',
      'infrastructure/monitoring/prometheus.yml': "      - targets: ['frontend:3001']\n      - targets: ['redis:6379']\n",
      'infrastructure/deployment/x.sh': 'az containerapp create \\\n  --name app-backend \\\n  --target-port 8080 \\\n',
    });
    const bad = wrong(fixture, ok).map((n) => `${n.service}:${n.port}`);
    expect(bad).toEqual(['backend:9999', 'web:3001']);
    expect(fixture.named.length).toBe(3);
    expect(fixture.leftOut).toBe(1);
  });
});
