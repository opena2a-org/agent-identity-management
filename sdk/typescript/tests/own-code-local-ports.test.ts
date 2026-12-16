import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, sep } from 'path';
import { load } from 'js-yaml';

/**
 * Every localhost port the shell scripts, the root env files and the SDK and
 * web app source name is a host port the compose files publish, or is on
 * KNOWN_GAPS with a reason.
 *
 * Surface: shell scripts under scripts/, infrastructure/scripts/ and
 * tests/scripts/; .env.example and .env.quickstart; the non-test source of
 * sdk/python, sdk/typescript, sdk/java and apps/web. Every `localhost:<digits>`
 * and `127.0.0.1:<digits>` counts; a port written `${NAME:-<digits>}` counts as
 * its default; a port that is only a variable with no default is unresolved
 * and not judged.
 *
 * Reference: host ports published by the services of docker-compose.yml and
 * docker-compose.quickstart.yml (short forms and the long form's `published`).
 *
 * A mismatch not on KNOWN_GAPS fails, and so does a listed gap that no longer
 * occurs. The test changes nothing in the tree.
 */

const ROOT = join(__dirname, '..', '..', '..');

export interface PortRef {
  port: number;
  line: number;
}

export interface KnownGap {
  file: string;
  port: number;
  reason: string;
}

const KNOWN_GAPS: readonly KnownGap[] = [
  { file: 'scripts/test-quickstart-orphan-volume.sh', port: 18080, reason: 'the script sets AIM_BACKEND_PORT=18080 on a stubbed docker, so it expects an overridden host port the compose default does not publish' },
  { file: 'scripts/test-quickstart-orphan-volume.sh', port: 13000, reason: 'the script overrides AIM_FRONTEND_PORT to 13000 on a stubbed docker' },
  { file: 'scripts/test-quickstart-orphan-volume.sh', port: 18081, reason: 'the script overrides AIM_BACKEND_PORT to 18081 on a stubbed docker' },
  { file: 'scripts/test-quickstart-orphan-volume.sh', port: 13001, reason: 'the script overrides AIM_FRONTEND_PORT to 13001 on a stubbed docker' },
  { file: 'scripts/test-quickstart-orphan-volume.sh', port: 18082, reason: 'the script overrides AIM_BACKEND_PORT to 18082 on a stubbed docker' },
  { file: 'scripts/test-quickstart-orphan-volume.sh', port: 13002, reason: 'the script overrides AIM_FRONTEND_PORT to 13002 on a stubbed docker' },
  { file: 'scripts/test-sdk-python-framework-integration.sh', port: 9, reason: 'port 9 is a discard proxy address that makes outbound calls fail on purpose; nothing is meant to listen there' },
  { file: 'sdk/python/aim_sdk/demo.py', port: 3001, reason: 'the demo prompt default for an MCP server the user runs; the stack publishes nothing on 3001' },
  { file: 'sdk/python/tools/relay_smoke.py', port: 9, reason: 'port 9 is a discard address used so the client has no reachable backend; nothing is meant to listen there' },
  { file: 'sdk/typescript/src/arp/intelligence/adapters.ts', port: 11434, reason: 'the default port of Ollama, a service outside the compose stack' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java', port: 3001, reason: 'the demo prompt default for an MCP server the user runs; the stack publishes nothing on 3001' },
  { file: 'apps/web/lib/api-documentation.ts', port: 3001, reason: 'sample MCP server URL in the API documentation text; the stack publishes nothing on 3001' },
  { file: 'apps/web/scripts/smoke-a2a-progressive.mjs', port: 3737, reason: 'usage comment names a dev-server port the stack does not publish; the stack frontend is on 3000' },
];

const COMPOSE_FILES = ['docker-compose.yml', 'docker-compose.quickstart.yml'];

const SCRIPT_DIRS = ['scripts', 'infrastructure/scripts', 'tests/scripts'];
const ENV_FILES = ['.env.example', '.env.quickstart'];
const SOURCE_DIRS = ['sdk/python', 'sdk/typescript', 'sdk/java', 'apps/web'];
const SOURCE_EXTS = ['.py', '.ts', '.tsx', '.js', '.jsx', '.mjs', '.cjs', '.java', '.kt'];
const SKIPPED_DIRS = new Set([
  'node_modules', 'tests', 'test', '__tests__', '__mocks__', 'mocks', 'fixtures', 'testdata',
  'generated', 'gen', 'dist', 'build', 'target', '.next', '.venv', 'venv', '__pycache__',
  'coverage', '.git', 'e2e', 'cypress', 'playwright-report', 'out', '.gradle', '.mvn',
]);

/** Resolve `${NAME:-digits}` or plain digits to a port; null when unresolved. */
export function resolvePortText(text: string): number | null {
  const plain = /^(\d+)$/.exec(text);
  if (plain) return Number(plain[1]);
  const withDefault = /^\$\{[A-Za-z_][A-Za-z0-9_]*:?-(\d+)\}$/.exec(text);
  if (withDefault) return Number(withDefault[1]);
  return null;
}

/** Every localhost / 127.0.0.1 port in the text; unresolved variables are counted separately. */
export function extractPorts(text: string): { ports: PortRef[]; unresolved: number } {
  const ports: PortRef[] = [];
  let unresolved = 0;
  const re = /(?:localhost|127\.0\.0\.1):(\d+|\$\{[A-Za-z_][A-Za-z0-9_]*(?::?-\d*)?\}|\$[A-Za-z_][A-Za-z0-9_]*)/g;
  const lines = text.split('\n');
  lines.forEach((lineText, i) => {
    for (const m of lineText.matchAll(re)) {
      const port = resolvePortText(m[1]);
      if (port === null) unresolved++;
      else ports.push({ port, line: i + 1 });
    }
  });
  return { ports, unresolved };
}

/** The host ports a parsed compose document publishes. */
export function publishedPorts(doc: unknown): Set<number> {
  const out = new Set<number>();
  const services = (doc as { services?: Record<string, { ports?: unknown[] }> } | null)?.services ?? {};
  for (const svc of Object.values(services)) {
    for (const p of svc?.ports ?? []) {
      if (typeof p === 'number') {
        out.add(p);
      } else if (typeof p === 'string') {
        const body = p.replace(/\/(tcp|udp)$/, '');
        // split on colons outside ${...}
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
        if (parts.length < 2) continue;
        const hostText = parts.length === 2 ? parts[0] : parts[1];
        const port = resolvePortText(hostText);
        if (port !== null) out.add(port);
      } else if (p && typeof p === 'object') {
        const pub = (p as { published?: unknown }).published;
        const port = resolvePortText(String(pub ?? ''));
        if (port !== null) out.add(port);
      }
    }
  }
  return out;
}

export interface Mismatch {
  file: string;
  port: number;
  line: number;
}

/** Occurrences whose port is not published and not on the gap list; plus stale gap entries. */
export function compare(
  found: ReadonlyMap<string, PortRef[]>,
  published: ReadonlySet<number>,
  gaps: readonly KnownGap[],
): { unlisted: Mismatch[]; stale: KnownGap[] } {
  const unlisted: Mismatch[] = [];
  const used = new Set<KnownGap>();
  for (const [file, refs] of found) {
    for (const ref of refs) {
      if (published.has(ref.port)) continue;
      const gap = gaps.find((g) => g.file === file && g.port === ref.port);
      if (gap) used.add(gap);
      else unlisted.push({ file, port: ref.port, line: ref.line });
    }
  }
  const stale = gaps.filter((g) => !used.has(g));
  return { unlisted, stale };
}

function walk(dir: string, accept: (name: string) => boolean, out: string[]): void {
  if (!existsSync(dir)) return;
  for (const name of readdirSync(dir).sort()) {
    const full = join(dir, name);
    const st = statSync(full);
    if (st.isDirectory()) {
      if (!SKIPPED_DIRS.has(name)) walk(full, accept, out);
    } else if (accept(name)) out.push(full);
  }
}

function isTestOrGeneratedName(name: string): boolean {
  return (
    /\.(test|spec|stories)\.[a-z]+$/.test(name) ||
    /^test_.*\.py$/.test(name) ||
    /_test\.py$/.test(name) ||
    /^conftest\.py$/.test(name) ||
    /Tests?\.java$/.test(name) ||
    /\.d\.ts$/.test(name) ||
    /\.generated\./.test(name) ||
    /_pb2/.test(name) ||
    /\.min\./.test(name)
  );
}

function surfaceFiles(): string[] {
  const files: string[] = [];
  for (const d of SCRIPT_DIRS) walk(join(ROOT, d), (n) => n.endsWith('.sh'), files);
  for (const f of ENV_FILES) if (existsSync(join(ROOT, f))) files.push(join(ROOT, f));
  for (const d of SOURCE_DIRS) {
    walk(
      join(ROOT, d),
      (n) => SOURCE_EXTS.some((e) => n.endsWith(e)) && !isTestOrGeneratedName(n),
      files,
    );
  }
  return files.map((f) => relative(ROOT, f).split(sep).join('/'));
}

describe('extractPorts', () => {
  it('reads literal, defaulted and unresolved ports', () => {
    const r = extractPorts(
      'open http://localhost:8080/x\ncurl 127.0.0.1:${P:-3000}\nhttp://localhost:${PORT}\nlocalhost:$PORT',
    );
    expect(r.ports).toEqual([
      { port: 8080, line: 1 },
      { port: 3000, line: 2 },
    ]);
    expect(r.unresolved).toBe(2);
  });
});

describe('publishedPorts', () => {
  it('reads short, defaulted and long forms', () => {
    const doc = load(
      [
        'services:',
        '  a:',
        '    ports:',
        '      - "8080:80"',
        '      - "127.0.0.1:${X:-5432}:5432"',
        '      - "${Y:-3000}:3000"',
        '      - target: 1',
        '        published: 9999',
        '  b:',
        '    image: x',
      ].join('\n'),
    );
    expect([...publishedPorts(doc)].sort((a, b) => a - b)).toEqual([3000, 5432, 8080, 9999]);
  });
});

describe('compare', () => {
  const published = new Set([8080]);
  const found = new Map([['a.sh', [{ port: 8080, line: 1 }, { port: 7777, line: 2 }]]]);

  it('reports a planted port no compose file publishes', () => {
    const r = compare(found, published, []);
    expect(r.unlisted).toEqual([{ file: 'a.sh', port: 7777, line: 2 }]);
  });

  it('accepts a listed gap and reports a stale one', () => {
    const gaps = [
      { file: 'a.sh', port: 7777, reason: 'x' },
      { file: 'a.sh', port: 1234, reason: 'y' },
    ];
    const r = compare(found, published, gaps);
    expect(r.unlisted).toEqual([]);
    expect(r.stale).toEqual([gaps[1]]);
  });
});

describe('own code localhost ports', () => {
  const published = new Set<number>();
  for (const f of COMPOSE_FILES) {
    const set = publishedPorts(load(readFileSync(join(ROOT, f), 'utf8')));
    it(`finds published ports in ${f}`, () => {
      expect(set.size).toBeGreaterThan(0);
    });
    set.forEach((p) => published.add(p));
  }

  const found = new Map<string, PortRef[]>();
  let total = 0;
  for (const file of surfaceFiles()) {
    const { ports } = extractPorts(readFileSync(join(ROOT, file), 'utf8'));
    if (ports.length) found.set(file, ports);
    total += ports.length;
  }

  it('reads a non-zero number of ports from the surface', () => {
    expect(total).toBeGreaterThan(0);
  });

  const { unlisted, stale } = compare(found, published, KNOWN_GAPS);

  it('has no port the compose files do not publish outside the gap list', () => {
    expect(unlisted.map((m) => `${m.file}:${m.line} localhost:${m.port}`)).toEqual([]);
  });

  it('lists no gap that no longer occurs', () => {
    expect(stale.map((g) => `${g.file} ${g.port}`)).toEqual([]);
  });
});
