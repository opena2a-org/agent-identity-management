import { describe, it, expect } from 'vitest';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';
import { load } from 'js-yaml';

/**
 * Localhost ports the Markdown and the quickstart script name are host ports
 * the compose files publish (gaps listed).
 *
 * compose-published-ports.test.ts holds the container side of each published
 * port: it reaches something that listens. This test holds the host side a
 * reader is handed: the README's first self-hosted command is
 * `aim-sdk login --url http://localhost:8080`, so a port the documents name
 * that no compose file publishes fails a new user at the first step.
 *
 * SURFACE: the files of DOCUMENTS below. Every address of the form
 * `localhost:PORT` or `127.0.0.1:PORT`, with or without a scheme, in code or
 * prose. A port written as
 *   - digits is that port;
 *   - `${VAR:-default}` or `${VAR-default}` is its default, always;
 *   - a bare `$VAR` or `${VAR}` is the value an uncommented `VAR=` line of
 *     .env.example or .env.quickstart sets, and in a shell script also each
 *     value the script assigns to VAR that resolves to a port by these rules;
 *   - `%s` inside a printf format is the argument that fills it, resolved as
 *     above.
 * A port that resolves to nothing (`<backend host port>`, a variable nothing
 * sets) is printed and not judged. The untracked root `.env` is never read:
 * what a developer has set locally must not change the verdict.
 *
 * REFERENCE: the host ports the services of docker-compose.yml and
 * docker-compose.quickstart.yml publish under `ports:`, in short syntax
 * ([ip:]host:container[/proto]) and long syntax (`published`), resolved by the
 * same rules (a default wins; a bare variable comes from the two env files).
 *
 * KNOWN_GAPS lists each port named today that neither compose file publishes,
 * with the file it occurs in and why. The test fails on an unpublished port
 * that is not listed, and on a listed gap that no longer occurs, so the list
 * can only shrink. It reads files only and changes nothing.
 *
 * The neighbouring tests' compose readers are not imported: importing a test
 * file runs its tests again inside this one, and none of them resolves a bare
 * variable from the env files.
 */

const ROOT = join(__dirname, '..', '..', '..');

const DOCUMENTS = [
  'README.md',
  'docs/quick-start.md',
  'docs/DEPLOYMENT.md',
  'sdk/python/README.md',
  'sdk/typescript/README.md',
  'sdk/java/README.md',
  'examples/README.md',
  'scripts/quickstart.sh',
] as const;

const COMPOSE_FILES = ['docker-compose.yml', 'docker-compose.quickstart.yml'] as const;
const ENV_FILES = ['.env.example', '.env.quickstart'] as const;

interface KnownGap {
  file: string;
  port: number;
  why: string;
}

/** Ports the documents name today that neither compose file publishes. */
const KNOWN_GAPS: readonly KnownGap[] = [
  { file: 'docs/DEPLOYMENT.md', port: 3001, why: 'the dashboard of a second quick-start stack the page starts with AIM_FRONTEND_PORT=3001' },
  { file: 'docs/DEPLOYMENT.md', port: 8081, why: 'the API of a second quick-start stack the page starts with AIM_BACKEND_PORT=8081' },
  { file: 'docs/DEPLOYMENT.md', port: 9464, why: 'the backend metrics listener (METRICS_LISTEN_ADDR default), which no compose file publishes; reachable inside the backend container or from a backend run on the host' },
  { file: 'docs/DEPLOYMENT.md', port: 4317, why: 'the default OTLP/gRPC endpoint of an OpenTelemetry collector, a service outside both compose files' },
  { file: 'sdk/typescript/README.md', port: 11434, why: 'the default address of Ollama, a model server the reader runs outside the compose stack' },
];

// ---------------------------------------------------------------------------

type Vars = Readonly<Record<string, string>>;

/** Uncommented KEY=value lines of an env or shell text. */
export function assignments(text: string): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const line of text.split('\n')) {
    const m = /^\s*(?:export\s+|local\s+|readonly\s+)?([A-Za-z_]\w*)=(.*)$/.exec(line);
    if (!m) continue;
    let v = m[2].trim();
    const q = /^(["'])(.*?)\1/.exec(v);
    v = q ? q[2] : v.split(/\s+#|\s/)[0];
    out.set(m[1], [...(out.get(m[1]) ?? []), v]);
  }
  return out;
}

/** The variables the two env files set; the first file that sets one wins. */
function envVars(): Record<string, string> {
  const vars: Record<string, string> = {};
  for (const f of ENV_FILES) {
    const p = join(ROOT, f);
    if (!existsSync(p)) continue;
    for (const [k, vs] of assignments(readFileSync(p, 'utf8'))) if (!(k in vars)) vars[k] = vs[vs.length - 1];
  }
  return vars;
}

const isPort = (s: string) => /^\d{1,5}$/.test(s) && Number(s) > 0 && Number(s) < 65536;

/**
 * The ports a port text resolves to. `${VAR:-d}` / `${VAR-d}` is d whatever
 * VAR holds; `$VAR` / `${VAR}` is what `vars` gives, else each port of
 * `local(VAR)` (a script's own assignments). Empty when unresolved.
 */
export function resolvePort(text: string, vars: Vars, local: (name: string) => string[] = () => [], depth = 0): number[] {
  const t = text.trim();
  if (isPort(t)) return [Number(t)];
  if (depth > 4) return [];
  const withDefault = /^\$\{[A-Za-z_]\w*:?-([^{}]*)\}$/.exec(t);
  if (withDefault) return resolvePort(withDefault[1], vars, local, depth + 1);
  const bare = /^\$(?:\{([A-Za-z_]\w*)\}|([A-Za-z_]\w*))$/.exec(t);
  if (!bare) return [];
  const name = bare[1] ?? bare[2];
  if (vars[name] !== undefined) return resolvePort(vars[name], vars, local, depth + 1);
  const ports = local(name).flatMap((v) => resolvePort(v, vars, local, depth + 1));
  return [...new Set(ports)];
}

/** The host side of one `ports:` entry as written, or null when it publishes no fixed host port. */
export function hostSide(entry: unknown): string | null {
  if (entry && typeof entry === 'object') {
    const p = (entry as Record<string, unknown>).published;
    return p === undefined || p === null || p === '' ? null : String(p);
  }
  if (typeof entry !== 'string') return null; // a bare number publishes on a random host port
  const body = entry.replace(/\/(tcp|udp|sctp)$/, '');
  const parts: string[] = [];
  let depth = 0;
  let cur = '';
  for (const ch of body) {
    if (ch === '{') depth++;
    if (ch === '}') depth--;
    if (ch === ':' && depth === 0) {
      parts.push(cur);
      cur = '';
    } else cur += ch;
  }
  parts.push(cur);
  if (parts.length === 2) return parts[0] || null;
  if (parts.length === 3) return parts[1] || null;
  return null;
}

/** Host ports a compose text publishes, and the host sides that resolve to none. */
export function publishedHostPorts(composeText: string, vars: Vars): { ports: Set<number>; unresolved: string[] } {
  const doc = load(composeText) as { services?: Record<string, { ports?: unknown[] } | null> } | null;
  const ports = new Set<number>();
  const unresolved: string[] = [];
  for (const [name, svc] of Object.entries(doc?.services ?? {})) {
    for (const e of svc?.ports ?? []) {
      const host = hostSide(e);
      if (host === null) continue;
      const got = resolvePort(host, vars);
      if (got.length) got.forEach((p) => ports.add(p));
      else unresolved.push(`${name}: ${JSON.stringify(e)}`);
    }
  }
  return { ports, unresolved };
}

export interface Mention {
  line: number;
  written: string; // the address as the file writes it
  ports: number[]; // empty when unresolved
}

const ADDRESS = /(?<![\w.-])(?:localhost|127\.0\.0\.1):(\d{1,5}(?!\d)|\$\{[A-Za-z_]\w*(?::?-[^{}]*)?\}|\$[A-Za-z_]\w*|%s)/g;

/** The words after a printf format on one line, with quotes taken off. */
function printfArgs(lineText: string): { format: string; args: string[] } | null {
  const m = /\bprintf\s+(?:'([^']*)'|"((?:[^"\\]|\\.)*)")\s*(.*)$/.exec(lineText);
  if (!m) return null;
  const args = [...m[3].matchAll(/"([^"]*)"|'([^']*)'|(\S+)/g)].map((a) => a[1] ?? a[2] ?? a[3]);
  return { format: m[1] ?? m[2], args };
}

/** Every localhost / 127.0.0.1 address of a text with the ports it resolves to. */
export function mentions(text: string, vars: Vars, isScript: boolean): Mention[] {
  const local = isScript ? assignments(text) : new Map<string, string[]>();
  const lookup = (n: string) => local.get(n) ?? [];
  const out: Mention[] = [];
  text.split('\n').forEach((lineText, i) => {
    for (const m of lineText.matchAll(ADDRESS)) {
      let ports: number[];
      if (m[1] === '%s') {
        const pf = printfArgs(lineText);
        const before = lineText.slice(0, m.index! + m[0].length);
        const fmtStart = pf ? lineText.indexOf(pf.format) : -1;
        const nth = fmtStart < 0 ? -1 : (before.slice(fmtStart).match(/%[-+ 0#]*\d*(?:\.\d+)?[sdi]/g) ?? []).length - 1;
        const arg = pf && nth >= 0 ? pf.args[nth] : undefined;
        ports = arg === undefined ? [] : resolvePort(arg, vars, lookup);
      } else {
        ports = resolvePort(m[1], vars, lookup);
      }
      out.push({ line: i + 1, written: m[0], ports });
    }
  });
  return out;
}

/** Mentions of an unpublished port not on the gap list, and listed gaps that no longer occur. */
export function compare(
  found: ReadonlyMap<string, readonly Mention[]>,
  published: ReadonlySet<number>,
  gaps: readonly KnownGap[],
): { unlisted: string[]; stale: string[] } {
  const unlisted: string[] = [];
  const used = new Set<KnownGap>();
  for (const [file, ms] of found) {
    for (const m of ms) {
      for (const port of m.ports) {
        if (published.has(port)) continue;
        const gap = gaps.find((g) => g.file === file && g.port === port);
        if (gap) used.add(gap);
        else unlisted.push(`${file}:${m.line} ${m.written} -> ${port}`);
      }
    }
  }
  const stale = gaps.filter((g) => !used.has(g)).map((g) => `${g.file} ${g.port}`);
  return { unlisted, stale };
}

// ---------------------------------------------------------------------------

describe('resolvePort', () => {
  const vars = { AIM_X: '7000' };
  it('takes the default of ${VAR:-d} even when the env files set VAR', () => {
    expect(resolvePort('${AIM_X:-8080}', vars)).toEqual([8080]);
    expect(resolvePort('${AIM_X-8080}', vars)).toEqual([8080]);
  });
  it('takes a bare variable from the env files, then from the script', () => {
    expect(resolvePort('$AIM_X', vars)).toEqual([7000]);
    expect(resolvePort('${AIM_X}', vars)).toEqual([7000]);
    expect(resolvePort('$p', vars, (n) => (n === 'p' ? ['${AIM_Y:-$(cmd)}', '${p:-3000}'] : []))).toEqual([3000]);
    expect(resolvePort('$NOTHING', vars)).toEqual([]);
  });
});

describe('publishedHostPorts', () => {
  it('reads short, addressed, defaulted, bare-variable and long forms', () => {
    const text = [
      'services:',
      '  a:',
      '    ports:',
      '      - "8080:80"',
      '      - "127.0.0.1:${P:-5432}:5432"',
      '      - "${Q}:3000"',
      '      - "9000"',
      '      - target: 1',
      '        published: 9999',
      '  b:',
      '    ports: ["${R}:1/udp"]',
    ].join('\n');
    const r = publishedHostPorts(text, { P: '1111', Q: '3001' });
    expect([...r.ports].sort((x, y) => x - y)).toEqual([3001, 5432, 8080, 9999]);
    expect(r.unresolved).toEqual(['b: "${R}:1/udp"']);
  });
});

describe('mentions and compare', () => {
  const md = 'Run `aim-sdk login --url http://localhost:8080`.\nOpen 127.0.0.1:7777/x and localhost:<port>.\nhttps://foo.localhost:5555';
  const sh = "port=\"${AIM_P:-$(x)}\"\nport=\"${port:-3000}\"\ncurl http://localhost:$port/health\nprintf '  UI: http://localhost:%s\\n' \"$port\"\n";

  it('reads addresses with and without a scheme, resolves script variables and printf arguments', () => {
    expect(mentions(md, {}, false).map((m) => [m.line, m.ports])).toEqual([
      [1, [8080]],
      [2, [7777]],
    ]);
    expect(mentions(sh, {}, true).map((m) => [m.line, m.ports])).toEqual([
      [3, [3000]],
      [4, [3000]],
    ]);
  });

  it('fails on a planted unpublished port and on a stale gap', () => {
    const found = new Map([['README.md', mentions(md, {}, false)]]);
    const published = new Set([8080]);
    expect(compare(found, published, []).unlisted).toEqual(['README.md:2 127.0.0.1:7777 -> 7777']);
    const gaps = [
      { file: 'README.md', port: 7777, why: 'x' },
      { file: 'README.md', port: 1234, why: 'y' },
    ];
    expect(compare(found, published, gaps)).toEqual({ unlisted: [], stale: ['README.md 1234'] });
  });
});

describe('localhost ports the Markdown and quickstart script name are published host ports', () => {
  const vars = envVars();
  const published = new Set<number>();
  const composeUnresolved: string[] = [];
  for (const f of COMPOSE_FILES) {
    const r = publishedHostPorts(readFileSync(join(ROOT, f), 'utf8'), vars);
    r.ports.forEach((p) => published.add(p));
    composeUnresolved.push(...r.unresolved.map((u) => `${f} ${u}`));
  }

  const found = new Map<string, Mention[]>();
  for (const f of DOCUMENTS) {
    const p = join(ROOT, f);
    if (existsSync(p)) found.set(f, mentions(readFileSync(p, 'utf8'), vars, f.endsWith('.sh')));
  }

  it('reads every document and the published ports of both compose files', () => {
    console.log(`published host ports: ${[...published].sort((a, b) => a - b).join(', ')}`);
    for (const u of composeUnresolved) console.log(`  compose host side not resolved: ${u}`);
    for (const [f, ms] of found) {
      for (const m of ms.filter((x) => !x.ports.length)) console.log(`  not judged: ${f}:${m.line} ${m.written}`);
    }
    expect([...found.keys()]).toEqual([...DOCUMENTS]);
    expect(published.has(8080)).toBe(true);
    expect(published.has(3000)).toBe(true);
    expect(composeUnresolved).toEqual([]);
    for (const f of DOCUMENTS) expect(found.get(f)!.some((m) => m.ports.length > 0), `${f} names a resolved localhost port`).toBe(true);
  });

  it('every port named is published, or a listed gap', () => {
    expect(compare(found, published, KNOWN_GAPS).unlisted, 'localhost ports neither compose file publishes').toEqual([]);
  });

  it('every listed gap still occurs', () => {
    expect(compare(found, published, KNOWN_GAPS).stale, 'listed gaps that no longer occur').toEqual([]);
  });
});
