import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join } from 'path';
import { load } from 'js-yaml';

/**
 * The web address a compose file gives the backend (allowed origins, link base)
 * is where the same file publishes the web app.
 *
 * The backend must be told the dashboard's origin twice: as a cross-origin
 * origin it admits, and as the base of the links and redirects it sends a person
 * to. If the compose file publishes the dashboard on one host port and tells the
 * backend another, the first sign-in is refused or a link leads nowhere. The
 * test reads files only: no docker, no network.
 *
 * WHICH FILES: docker-compose.yml and docker-compose.quickstart.yml at the root,
 * and any compose file under infrastructure/ that defines both the web app (a
 * service that is given NEXT_PUBLIC_ variables or builds apps/web) and the
 * backend (a service that is given one of the variables below). The compose
 * files under docs/ and apps/ are demos that publish no port of the web app and
 * are not checked.
 *
 * WHICH VARIABLES, taken from apps/backend/internal/config/config.go:
 *  - ALLOWED_ORIGINS: the field AllowedOrigins, split on commas as written;
 *    defaultAllowedOrigin when unset or empty. Must include the web origin.
 *  - FRONTEND_URL: the field FrontendURL, the dashboard's address used in links,
 *    redirects and the CLI device-login page; getEnv's default when unset.
 *    Must have the web origin's scheme, host and port.
 * Other web-looking variables the backend reads (AIM_PUBLIC_URL, AIM_BASE_URL,
 * AIM_PUBLIC_ORIGIN) name the API's own address, not the dashboard's, and are
 * not compared. The backend env example names one more origins setting that no Go code reads.
 *
 * RESOLUTION: the service's `environment:`, interpolated with the variables of
 * the env file shipped for the compose file (.env.quickstart for the quickstart
 * file, .env.example otherwise; a bare .env is not shipped) and then the compose
 * defaults (${VAR:-default}); when the service does not set the variable, the
 * code's own default. A value that cannot be resolved statically is listed in
 * UNRESOLVED by name with the reason, never guessed.
 *
 * KNOWN_GAPS lists each real mismatch with its file and line. The test fails on
 * an unlisted mismatch and on a listed one that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');
const read = (r: string) => readFileSync(join(ROOT, r), 'utf8');
const SKIP = new Set(['node_modules', '.git', '.next', 'dist', 'build', '.venv']);

interface Gap { file: string; line: number; variable: string; why: string }
/** Real mismatches today. None: every file derives both values from AIM_FRONTEND_PORT. */
const KNOWN_GAPS: Gap[] = [];
/** Values that cannot be resolved statically: `file:variable` -> reason. */
const UNRESOLVED: Record<string, string> = {};

type Obj = Record<string, any>;

function interpolate(s: string, vars: Record<string, string>): string | undefined {
  let unresolved = false;
  let prev: string;
  let out = s;
  do {
    prev = out;
    out = out.replace(/\$\{(\w+)(?:(:?[-?])([^${}]*))?\}|\$(\w+)/g, (_, a, op, arg, b) => {
      const v = vars[a ?? b];
      if (v !== undefined && !(op?.startsWith(':') && v === '')) return v;
      if (op === ':-' || op === '-') return arg;
      unresolved = true;
      return '';
    });
  } while (out !== prev && /\$\{/.test(out));
  return unresolved ? undefined : out;
}

function parseEnvFile(text: string): Record<string, string> {
  const vars: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const m = /^\s*(?:export\s+)?(\w+)=(.*)$/.exec(line);
    if (m) vars[m[1]] = m[2].trim().replace(/^(['"])(.*)\1$/, '$2');
  }
  return vars;
}

// ---- backend source: names and code defaults ------------------------------

const CONFIG_GO = 'apps/backend/internal/config/config.go';
function backendSettings() {
  const src = read(CONFIG_GO);
  const origins = /if origins := getenv\("(\w+)"\); origins != ""/.exec(src);
  const defOrigin = /const defaultAllowedOrigin = "([^"]+)"/.exec(src);
  const front = /FrontendURL:\s+getEnv\("(\w+)",\s*"([^"]*)"\)/.exec(src);
  return {
    originsVar: origins?.[1],
    originsDefault: defOrigin?.[1],
    frontendVar: front?.[1],
    frontendDefault: front?.[2],
  };
}

// ---- compose files ----------------------------------------------------------

function findCompose(): string[] {
  const out = ['docker-compose.yml', 'docker-compose.quickstart.yml'].filter((f) =>
    existsSync(join(ROOT, f)),
  );
  const walk = (dir: string) => {
    for (const n of readdirSync(join(ROOT, dir))) {
      if (SKIP.has(n)) continue;
      const rel = `${dir}/${n}`;
      const st = statSync(join(ROOT, rel));
      if (st.isDirectory()) walk(rel);
      else if (/^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/.test(n)) out.push(rel);
    }
  };
  if (existsSync(join(ROOT, 'infrastructure'))) walk('infrastructure');
  return out;
}

function envFor(file: string): { vars: Record<string, string>; name?: string } {
  const dir = dirname(file);
  const name = basename(file).includes('quickstart') ? '.env.quickstart' : '.env.example';
  const p = dir === '.' ? name : `${dir}/${name}`;
  return existsSync(join(ROOT, p)) ? { vars: parseEnvFile(read(p)), name: p } : { vars: {} };
}

function envMap(svc: Obj): Record<string, string> {
  const e = svc.environment;
  const m: Record<string, string> = {};
  if (Array.isArray(e)) {
    for (const item of e) {
      const i = String(item).indexOf('=');
      if (i > 0) m[String(item).slice(0, i)] = String(item).slice(i + 1);
    }
  } else if (e && typeof e === 'object') {
    for (const [k, v] of Object.entries(e)) m[k] = v == null ? '' : String(v);
  }
  return m;
}

function lineOf(text: string, variable: string, svcStart = 0): number {
  const lines = text.split('\n');
  for (let i = svcStart; i < lines.length; i++) {
    if (new RegExp(`^\\s*-?\\s*${variable}\\s*[=:]`).test(lines[i])) return i + 1;
  }
  return 0;
}

const originOf = (u: string) => {
  const x = new URL(u);
  return { scheme: x.protocol, host: x.hostname, port: x.port || (x.protocol === 'https:' ? '443' : '80') };
};
const same = (a: string, b: string) => {
  try {
    const p = originOf(a), q = originOf(b);
    return p.scheme === q.scheme && p.host === q.host && p.port === q.port;
  } catch {
    return false;
  }
};

interface Finding { file: string; line: number; variable: string; problem: string }
interface Result { findings: Finding[]; checked: string[]; unresolved: string[]; web?: string; applicable: boolean }

/** Checks one compose text. `shipped` is the env file's variables. */
function checkCompose(file: string, text: string, shipped: Record<string, string>): Result {
  const s = backendSettings();
  const doc = load(text) as Obj;
  const services: Obj = doc?.services ?? {};
  const res: Result = { findings: [], checked: [], unresolved: [], applicable: false };
  const isWeb = ([, v]: [string, any]) =>
    Object.keys(envMap(v)).some((k) => k.startsWith('NEXT_PUBLIC_')) ||
    /apps\/web|Dockerfile\.frontend/.test(JSON.stringify(v.build ?? ''));
  const web = Object.entries(services).find(isWeb);
  const back = Object.entries(services).find(
    ([, v]) => s.originsVar! in envMap(v) || s.frontendVar! in envMap(v),
  );
  if (!web || !back) return res;
  res.applicable = true;

  // 1. the origin a browser on the host loads the web app from
  const ports: any[] = (web[1] as Obj).ports ?? [];
  let hostPort: string | undefined;
  for (const p of ports) {
    const full = interpolate(String(p), shipped);
    if (full === undefined) {
      res.unresolved.push(`${file}:web port ${p}`);
      continue;
    }
    const parts = full.split(':');
    if (parts.length >= 2 && parts[parts.length - 1].replace(/\/\w+$/, '') === '3000') {
      hostPort = parts[parts.length - 2];
    }
  }
  if (!hostPort) {
    res.findings.push({ file, line: 0, variable: 'ports', problem: 'web service publishes no resolvable host port for container port 3000' });
    return res;
  }
  const web_ = `http://localhost:${hostPort}`;
  res.web = web_;

  const env = envMap(back[1] as Obj);
  const resolve = (name: string, dflt: string): string | undefined => {
    if (!(name in env)) return dflt;
    // The env file's own value is applied by interpolation (shipped vars).
    const v = interpolate(env[name], shipped);
    if (v === undefined) res.unresolved.push(`${file}:${name}`);
    return v === '' ? dflt : v;
  };
  const line = (name: string) => lineOf(text, name);

  const origins = resolve(s.originsVar!, s.originsDefault!);
  if (origins !== undefined) {
    res.checked.push(s.originsVar!);
    if (!origins.split(',').some((o) => same(o, web_)))
      res.findings.push({ file, line: line(s.originsVar!), variable: s.originsVar!, problem: `${origins} does not include ${web_}` });
  }
  const fe = resolve(s.frontendVar!, s.frontendDefault!);
  if (fe !== undefined) {
    res.checked.push(s.frontendVar!);
    if (!same(fe, web_))
      res.findings.push({ file, line: line(s.frontendVar!), variable: s.frontendVar!, problem: `${fe} is not ${web_}` });
  }
  return res;
}

describe('compose web address given to the backend', () => {
  it('finds the variables in the backend source', () => {
    const s = backendSettings();
    expect(s).toEqual({
      originsVar: 'ALLOWED_ORIGINS',
      originsDefault: 'http://localhost:3000',
      frontendVar: 'FRONTEND_URL',
      frontendDefault: 'http://localhost:3000',
    });
  });

  const files = findCompose();
  const all: Finding[] = [];
  const checked: string[] = [];
  const unresolved: string[] = [];

  it('matches the published web address for each compose file with both services', () => {
    for (const f of files) {
      const r = checkCompose(f, read(f), envFor(f).vars);
      if (!r.applicable) continue;
      for (const v of r.checked) checked.push(`${f}:${v}`);
      all.push(...r.findings);
      unresolved.push(...r.unresolved);
    }
    expect(checked.length).toBeGreaterThan(0);
    console.log(`checked: ${checked.join(', ')}`);

    // unresolved values are listed by name with a reason
    expect([...unresolved].sort()).toEqual(Object.keys(UNRESOLVED).sort());

    const key = (g: { file: string; line: number; variable: string }) => `${g.file}:${g.line}:${g.variable}`;
    const found = all.map(key).sort();
    expect(found).toEqual(KNOWN_GAPS.map(key).sort());
  });

  it('checks both root compose files', () => {
    for (const f of ['docker-compose.yml', 'docker-compose.quickstart.yml']) {
      const r = checkCompose(f, read(f), envFor(f).vars);
      expect(r.applicable).toBe(true);
      expect(r.checked.sort()).toEqual(['ALLOWED_ORIGINS', 'FRONTEND_URL']);
      expect(r.web).toBe('http://localhost:3000');
    }
  });

  it('reports a wrong origin in a made-up compose text', () => {
    const text = [
      'services:',
      '  backend:',
      '    environment:',
      '      - FRONTEND_URL=http://localhost:3001',
      '      - ALLOWED_ORIGINS=http://localhost:3001',
      '  frontend:',
      '    environment:',
      '      - NEXT_PUBLIC_API_URL=http://localhost:8080',
      '    ports:',
      '      - "3000:3000"',
      '',
    ].join('\n');
    const r = checkCompose('made-up.yml', text, {});
    expect(r.findings.map((f) => `${f.variable}@${f.line}`).sort()).toEqual(['ALLOWED_ORIGINS@5', 'FRONTEND_URL@4']);
  });
});
