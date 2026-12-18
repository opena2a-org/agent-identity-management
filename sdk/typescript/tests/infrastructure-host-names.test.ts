import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, sep } from 'path';

/**
 * Wherever a file under infrastructure/ addresses a service by a host name,
 * that host name is one the tree's own services can be reached by.
 *
 * A scrape target, data source address, proxy upstream or connection string
 * that names a host no compose file or manifest defines resolves to nothing:
 * a person who self-hosts AIM gets empty dashboards or a failed connection
 * with no hint why. Read as text, never run.
 *
 * Addressed hosts, from every non-comment line of every file under
 * infrastructure/ (monitoring, docker, deployment, scripts and their notes):
 *
 *   - the host of a URL (scheme, two slashes, optional user part, host),
 *   - the host of a quoted 'host:port' target or a YAML list item host:port,
 *   - the items of a YAML `targets:` list,
 *   - the host of a key/value connection string (host=NAME),
 *   - the value of a SOMETHING_HOST setting.
 *
 * Defined names, from the compose files at the repository's root and under
 * infrastructure/: service keys, container_name, hostname and network
 * aliases (a ${VAR:-default} reads as its default); and the names of
 * `kind: Service` manifests under infrastructure/, where the tree has them.
 *
 * Hosts that are not names of the tree's services are set apart by the named
 * rules in SET_APART, each with its reason. KNOWN_GAPS lists an addressed host
 * the tree does not define. An unlisted gap fails, and so does a listed one
 * that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');

interface Gap {
  file: string;
  line: number;
  host: string;
  why: string;
}

/**
 * Every host a file under infrastructure/ addresses that the tree does not
 * define. None today: each scrape target and data source host (prometheus,
 * loki, backend, postgres, redis, grafana) is a service of the root
 * docker-compose.yml, and every other address is set apart by a rule below.
 */
const KNOWN_GAPS: readonly Gap[] = [];

interface Rule {
  name: string;
  reason: string;
  test: (host: string) => boolean;
}

const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;

/** Hosts that are not names of the tree's services, each with why. */
const SET_APART: readonly Rule[] = [
  {
    name: 'variable',
    reason: 'a variable reference is filled in when the script or compose file runs; the file fixes no name',
    test: (h) => /[$%{}<>]/.test(h),
  },
  {
    name: 'loopback',
    reason: "localhost and loopback addresses reach the program's own container or machine, never another service",
    test: (h) => /^localhost(\.|$)/i.test(h) || /^127\./.test(h) || /^\[?::1\]?$/.test(h),
  },
  {
    name: 'wildcard',
    reason: 'a listen-on-all address is where a program listens, not a host anything connects to',
    test: (h) => h === '0.0.0.0' || /^\[?::\]?$/.test(h) || h === '*',
  },
  {
    name: 'placeholder',
    reason: 'a documented placeholder the reader replaces with their own host',
    test: (h) => /^(host|hostname|server|\.+|your[-_].*|example(\..*)?|my[-_].*)$/i.test(h),
  },
  {
    name: 'socket',
    reason: 'a Unix socket path is a file, not a host name',
    test: (h) => h.startsWith('/'),
  },
  {
    name: 'public',
    reason: "a dotted name is a DNS name on the internet or in a cloud provider's zone; the tree's services have single-label names",
    test: (h) => h.includes('.') && !IPV4.test(h),
  },
];

interface Addressed {
  file: string;
  line: number;
  host: string;
  /** Name of the SET_APART rule that sets it apart, or null when checked. */
  rule: string | null;
  text: string;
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

function rel(p: string): string {
  return relative(ROOT, p).split(sep).join('/');
}

function ruleOf(host: string): string | null {
  for (const r of SET_APART) if (r.test(host)) return r.name;
  return null;
}

function isComment(line: string): boolean {
  return /^\s*(#|\/\/)/.test(line);
}

/** Host names one non-comment line addresses. */
function hostsOnLine(line: string): string[] {
  const out: string[] = [];
  const each = (re: RegExp, f: (m: RegExpExecArray) => void) => {
    const r = new RegExp(re.source, 'g');
    let m: RegExpExecArray | null;
    while ((m = r.exec(line))) f(m);
  };
  // URL: scheme, two slashes, optional user part ending in @, host.
  each(/\b([A-Za-z][A-Za-z0-9+.-]*):\/\/(?:[^\s/@'"`]*@)?(\[[^\]\s]*\]|[^\s/:?#'"`,;)\]\\]*)/, (m) => {
    if (m[1].toLowerCase() === 'file') return; // a local file, no host
    if (m[2]) out.push(m[2]);
  });
  // Quoted host:port target.
  each(/['"]([A-Za-z0-9][\w.-]*):(\d{2,5})['"]/, (m) => out.push(m[1]));
  // YAML list item host:port.
  each(/^\s*-\s+([A-Za-z0-9][\w.-]*):(\d{2,5})\s*$/, (m) => out.push(m[1]));
  // Key/value connection string.
  each(/(?:^|[\s"'?&])host=([^\s"'&;]+)/, (m) => out.push(m[1]));
  // A SOMETHING_HOST setting.
  each(/\b[A-Z][A-Z0-9_]*_HOST\s*[=:]\s*["']?([^\s"',]+)/, (m) => out.push(m[1]));
  return out;
}

export function addressed(files: Record<string, string>): Addressed[] {
  const out: Addressed[] = [];
  for (const [file, text] of Object.entries(files)) {
    const lines = text.split('\n');
    let targetsIndent = -1;
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      if (isComment(line)) continue;
      const hosts = hostsOnLine(line);
      // Items of a YAML `targets:` list given one per line.
      const item = /^(\s*)-\s+([A-Za-z0-9][\w.-]*)\s*$/.exec(line);
      if (targetsIndent >= 0 && item && item[1].length > targetsIndent) hosts.push(item[2]);
      else targetsIndent = -1;
      const t = /^(\s*)(?:-\s+)?targets:\s*$/.exec(line);
      if (t) targetsIndent = t[0].indexOf('targets');
      for (const host of new Set(hosts)) {
        out.push({ file, line: i + 1, host, rule: ruleOf(host), text: line.trim() });
      }
    }
  }
  return out;
}

/** ${VAR:-default} and ${VAR-default} read as the default. */
function expandDefaults(s: string): string {
  return s.replace(/\$\{[A-Za-z_][A-Za-z0-9_]*:?-([^}]*)\}/g, '$1');
}

function unquote(s: string): string {
  return s.trim().replace(/^["']|["']$/g, '');
}

/** Names a compose file lets its services be reached by. */
export function composeNames(text: string): string[] {
  const out: string[] = [];
  const lines = text.split('\n');
  let inServices = false;
  let aliasesIndent = -1;
  for (const line of lines) {
    if (isComment(line) || !line.trim()) continue;
    if (/^\S/.test(line)) {
      inServices = /^services:\s*$/.test(line);
      aliasesIndent = -1;
      continue;
    }
    if (!inServices) continue;
    const key = /^ {2}([A-Za-z0-9][\w.-]*):\s*$/.exec(line);
    if (key) out.push(key[1]);
    const set = /^\s+(container_name|hostname):\s*(\S.*?)\s*$/.exec(line);
    if (set) out.push(expandDefaults(unquote(set[2])));
    const item = /^(\s*)-\s+(\S+)\s*$/.exec(line);
    if (aliasesIndent >= 0 && item && item[1].length > aliasesIndent) {
      out.push(expandDefaults(unquote(item[2])));
      continue;
    }
    aliasesIndent = -1;
    const al = /^(\s*)aliases:\s*(\[.*\])?\s*$/.exec(line);
    if (al) {
      if (al[2]) {
        for (const n of al[2].slice(1, -1).split(',')) if (n.trim()) out.push(expandDefaults(unquote(n)));
      } else {
        aliasesIndent = al[1].length;
      }
    }
  }
  return out;
}

/** Names of `kind: Service` documents in a manifest. */
export function manifestNames(text: string): string[] {
  const out: string[] = [];
  for (const doc of text.split(/^---\s*$/m)) {
    if (!/^kind:\s*Service\s*$/m.test(doc)) continue;
    const meta = /^metadata:\s*\n((?:[ \t]+.*\n?)*)/m.exec(doc);
    const name = meta && /^ {2}name:\s*(\S+)/m.exec(meta[1]);
    if (name) out.push(unquote(name[1]));
  }
  return out;
}

function isCompose(name: string): boolean {
  return /^(docker-)?compose([.-][\w.-]*)?\.ya?ml$/.test(name);
}

/** Every name the tree's compose files and manifests define. */
function definedNames(): Map<string, string[]> {
  const names = new Map<string, string[]>();
  const add = (n: string, where: string) => names.set(n, [...(names.get(n) ?? []), where]);
  const composeFiles = readdirSync(ROOT)
    .filter(isCompose)
    .map((n) => join(ROOT, n));
  const infra = walk(join(ROOT, 'infrastructure'));
  composeFiles.push(...infra.filter((p) => isCompose(p.split(sep).pop() ?? '')));
  for (const p of composeFiles) for (const n of composeNames(readFileSync(p, 'utf8'))) add(n, rel(p));
  for (const p of infra.filter((q) => /\.ya?ml$/.test(q))) {
    for (const n of manifestNames(readFileSync(p, 'utf8'))) add(n, rel(p));
  }
  return names;
}

function infrastructureFiles(): Record<string, string> {
  const files: Record<string, string> = {};
  for (const p of walk(join(ROOT, 'infrastructure'))) files[rel(p)] = readFileSync(p, 'utf8');
  return files;
}

function undefinedHosts(all: Addressed[], names: { has(n: string): boolean }): Addressed[] {
  return all.filter((a) => a.rule === null && !names.has(a.host));
}

const sameGap = (g: Gap, a: Addressed) => g.file === a.file && g.line === a.line && g.host === a.host;

describe('host names the files under infrastructure/ address are services the tree defines', () => {
  const all = addressed(infrastructureFiles());
  const names = definedNames();

  it('collects the names the tree defines', () => {
    console.log(`defined host names: ${[...names.keys()].sort().join(', ')}`);
    expect(names.size).toBeGreaterThan(0);
    for (const n of ['backend', 'frontend', 'postgres', 'prometheus', 'loki', 'aim-backend']) {
      expect(names.has(n), n).toBe(true);
    }
  });

  it('collects the host names infrastructure/ addresses, and counts what each rule sets apart', () => {
    const checked = all.filter((a) => a.rule === null);
    const counts = SET_APART.map((r) => `${r.name} ${all.filter((a) => a.rule === r.name).length}`);
    console.log(`infrastructure hosts: checked ${checked.length}, ${counts.join(', ')}`);
    expect(all.length).toBeGreaterThan(0);
    expect(checked.length).toBeGreaterThan(0);
    for (const h of ['prometheus', 'loki', 'backend']) expect(checked.some((a) => a.host === h), h).toBe(true);
  });

  it('every rule that sets hosts apart is named and gives a reason', () => {
    for (const r of SET_APART) {
      expect(r.name).toMatch(/^[a-z]+$/);
      expect(r.reason.length).toBeGreaterThan(20);
    }
    for (const g of KNOWN_GAPS) expect(g.why.length).toBeGreaterThan(20);
  });

  it('every addressed host name is one the tree defines, unless listed', () => {
    const unlisted = undefinedHosts(all, names).filter((a) => !KNOWN_GAPS.some((g) => sameGap(g, a)));
    expect(unlisted.map((a) => `${a.file}:${a.line} ${a.host}: ${a.text}`)).toEqual([]);
  });

  it('every listed gap still exists', () => {
    const wrong = undefinedHosts(all, names);
    const stale = KNOWN_GAPS.filter((g) => !wrong.some((a) => sameGap(g, a)));
    expect(stale).toEqual([]);
  });

  it('reports an undefined host on an in-memory fixture, and sets apart what the rules name', () => {
    const fixtureNames = new Set([
      ...composeNames(
        [
          'services:',
          '  api:',
          '    container_name: ${PROJECT:-aim}-api',
          '    hostname: api-host',
          '    networks:',
          '      net:',
          '        aliases:',
          '          - api-alias',
          '  db:',
          '    image: x',
          'volumes:',
          '  data:',
        ].join('\n'),
      ),
      ...manifestNames('apiVersion: v1\nkind: Service\nmetadata:\n  name: queue\nspec: {}\n'),
    ]);
    expect([...fixtureNames].sort()).toEqual(['aim-api', 'api', 'api-alias', 'api-host', 'db', 'queue']);

    const found = addressed({
      'infrastructure/monitoring/prometheus.yml': [
        "      - targets: ['api:9464', 'ghost:9100']",
        "      # - targets: ['commented:9093']",
        '      - targets:',
        '          - localhost',
        '          - nowhere',
      ].join('\n'),
      'infrastructure/monitoring/datasources.yml': '    url: http://queue:5672\n    url: http://phantom:3100/x\n',
      'infrastructure/deployment/x.sh': [
        'DATABASE_URL="postgresql://aim@ghost-db:5432/aim"',
        'DATABASE_URL="host=db port=5432"',
        'REDIS_URL="redis://${REDIS_HOST}:6379/0"',
        'curl https://github.com/opena2a-org',
        'REDIS_HOST=lost-cache',
        'LISTEN=http://0.0.0.0:8080',
        'cat file:///dev/stdin',
      ].join('\n'),
    });
    const bad = undefinedHosts(found, fixtureNames).map((a) => `${a.line} ${a.host}`);
    expect(bad).toEqual(['1 ghost', '5 nowhere', '2 phantom', '1 ghost-db', '5 lost-cache']);
    const rules = found.filter((a) => a.rule).map((a) => `${a.host} ${a.rule}`);
    expect(rules).toEqual(['localhost loopback', '${REDIS_HOST} variable', 'github.com public', '0.0.0.0 wildcard']);
    expect(found.some((a) => a.host === 'commented')).toBe(false);
  });
});
