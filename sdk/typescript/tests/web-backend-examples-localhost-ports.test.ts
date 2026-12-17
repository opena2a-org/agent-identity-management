import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join } from 'path';
import { load } from 'js-yaml';

/**
 * Every localhost / 127.0.0.1 port the non-test source of apps/web,
 * apps/backend and examples/ names is a host port that docker-compose.yml or
 * docker-compose.quickstart.yml publishes, or is on KNOWN_GAPS with a reason.
 *
 * Only files tracked in git are read. Test files (_test.go, .test./.spec. in
 * the name, test and e2e folders) are left out. A port written
 * `${NAME:-<digits>}` counts as its default; a port that is only a variable
 * with no default is not judged.
 *
 * A mismatch not on KNOWN_GAPS fails, and so does a listed gap that no longer
 * occurs. The test changes nothing in the tree.
 */

const ROOT = join(__dirname, '..', '..', '..');

interface PortRef {
  port: number;
  line: number;
}

interface KnownGap {
  file: string;
  port: number;
  reason: string;
}

const KNOWN_GAPS: readonly KnownGap[] = [
  { file: 'apps/web/lib/api-documentation.ts', port: 3001, reason: 'sample MCP server URL in the API documentation text; the stack publishes nothing on 3001' },
  { file: 'apps/web/scripts/smoke-a2a-progressive.mjs', port: 3737, reason: 'usage text names a dev-server port the stack does not publish; the stack frontend is on 3000' },
  { file: 'apps/backend/cmd/server/main.go', port: 4317, reason: 'default OTLP collector address; the collector is an external service outside both compose files' },
  { file: 'apps/backend/cmd/server/metrics_wiring.go', port: 9464, reason: 'default port of the backend\'s own Prometheus exporter listener; compose publishes no 9464' },
  { file: 'apps/backend/deployments/otel-demo/gen-signal.sh', port: 4317, reason: 'script of the separate otel-demo stack, which publishes its own collector ports' },
  { file: 'apps/backend/deployments/otel-demo/smoke-backend.sh', port: 13133, reason: 'script of the separate otel-demo stack, whose collector health port is not in the main compose files' },
  { file: 'apps/backend/deployments/otel-demo/smoke-test.sh', port: 13133, reason: 'script of the separate otel-demo stack, whose collector health port is not in the main compose files' },
  { file: 'apps/backend/internal/application/fga_engine.go', port: 47200, reason: 'default address of an authorization daemon on 47200 outside the compose stack' },
  { file: 'apps/backend/internal/application/mcp_capability_service.go', port: 5555, reason: 'example MCP server URL in a comment; the stack publishes nothing on 5555' },
  { file: 'apps/backend/internal/config/config.go', port: 9464, reason: 'default port of the backend\'s own Prometheus exporter listener; compose publishes no 9464' },
  { file: 'apps/backend/internal/infrastructure/email/smtptest/server.go', port: 0, reason: 'port 0 asks the OS for a free port for an in-process test SMTP server' },
  { file: 'apps/backend/internal/infrastructure/secrets/gcpsmtest/gcpsmtest.go', port: 0, reason: 'port 0 asks the OS for a free port for an in-process test secrets server' },
  { file: 'apps/backend/internal/interfaces/http/handlers/agent_handler.go', port: 18080, reason: 'comment naming an example download address on 18080; compose publishes 8080, not 18080' },
  { file: 'apps/backend/internal/telemetry/init.go', port: 4317, reason: 'default OTLP collector address; the collector is an external service outside both compose files' },
  { file: 'apps/backend/internal/telemetry/transport.go', port: 4317, reason: 'default OTLP collector address; the collector is an external service outside both compose files' },
  { file: 'examples/mcp-server-demo/mcp-server.py', port: 5151, reason: 'a port the example\'s own server listens on' },
];

const COMPOSE_FILES = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const GROUNDS = ['apps/web', 'apps/backend', 'examples'] as const;
const SOURCE_EXTS = ['.py', '.ts', '.tsx', '.js', '.jsx', '.mjs', '.cjs', '.go', '.java', '.kt', '.sh'];
const SKIPPED_SEGMENTS = new Set([
  'node_modules', 'e2e', 'tests', 'test', '__tests__', '__mocks__', 'mocks', 'fixtures', 'testdata',
  'dist', 'build', '.next', 'out', 'coverage', 'playwright-report', 'cypress',
]);

function resolvePortText(text: string): number | null {
  const plain = /^(\d+)$/.exec(text);
  if (plain) return Number(plain[1]);
  const withDefault = /^\$\{[A-Za-z_][A-Za-z0-9_]*:?-(\d+)\}$/.exec(text);
  if (withDefault) return Number(withDefault[1]);
  return null;
}

function extractPorts(text: string): PortRef[] {
  const ports: PortRef[] = [];
  const re = /(?:localhost|127\.0\.0\.1):(\d+|\$\{[A-Za-z_][A-Za-z0-9_]*(?::?-\d*)?\})/g;
  text.split('\n').forEach((lineText, i) => {
    for (const m of lineText.matchAll(re)) {
      const port = resolvePortText(m[1]);
      if (port !== null) ports.push({ port, line: i + 1 });
    }
  });
  return ports;
}

function publishedPorts(doc: unknown): Set<number> {
  const out = new Set<number>();
  const services = (doc as { services?: Record<string, { ports?: unknown[] }> } | null)?.services ?? {};
  for (const svc of Object.values(services)) {
    for (const p of svc?.ports ?? []) {
      if (typeof p === 'number') {
        out.add(p);
      } else if (typeof p === 'string') {
        const body = p.replace(/\/(tcp|udp)$/, '');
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
        const port = resolvePortText(parts.length === 2 ? parts[0] : parts[1]);
        if (port !== null) out.add(port);
      } else if (p && typeof p === 'object') {
        const port = resolvePortText(String((p as { published?: unknown }).published ?? ''));
        if (port !== null) out.add(port);
      }
    }
  }
  return out;
}

function isSourceFile(path: string): boolean {
  const segments = path.split('/');
  const name = segments[segments.length - 1];
  if (segments.slice(0, -1).some((s) => SKIPPED_SEGMENTS.has(s))) return false;
  if (!SOURCE_EXTS.some((e) => name.endsWith(e))) return false;
  if (name.endsWith('_test.go')) return false;
  if (/\.(test|spec)\./.test(name)) return false;
  if (/^test_.*\.py$/.test(name) || /_test\.py$/.test(name) || /^conftest\.py$/.test(name)) return false;
  if (/\.d\.ts$/.test(name) || /\.min\./.test(name)) return false;
  return true;
}

function trackedFiles(ground: string): string[] {
  const out = execFileSync('git', ['ls-files', '-z', '--', ground], {
    cwd: ROOT,
    encoding: 'utf8',
    maxBuffer: 256 * 1024 * 1024,
  });
  return out.split('\0').filter((f) => f && isSourceFile(f));
}

function compare(
  found: ReadonlyMap<string, PortRef[]>,
  published: ReadonlySet<number>,
  gaps: readonly KnownGap[],
): { unlisted: string[]; stale: KnownGap[] } {
  const unlisted: string[] = [];
  const used = new Set<KnownGap>();
  for (const [file, refs] of found) {
    for (const ref of refs) {
      if (published.has(ref.port)) continue;
      const gap = gaps.find((g) => g.file === file && g.port === ref.port);
      if (gap) used.add(gap);
      else unlisted.push(`${file}:${ref.line} localhost:${ref.port}`);
    }
  }
  return { unlisted, stale: gaps.filter((g) => !used.has(g)) };
}

describe('extractPorts and publishedPorts', () => {
  it('reads literal, defaulted and unresolved ports', () => {
    expect(extractPorts('a http://localhost:8080/x\n127.0.0.1:${P:-3000}\nlocalhost:${PORT}')).toEqual([
      { port: 8080, line: 1 },
      { port: 3000, line: 2 },
    ]);
  });

  it('reads short, defaulted and long compose forms', () => {
    const doc = load(
      [
        'services:',
        '  a:',
        '    ports:',
        '      - "8080:80"',
        '      - "127.0.0.1:${X:-5432}:5432"',
        '      - target: 1',
        '        published: 9999',
      ].join('\n'),
    );
    expect([...publishedPorts(doc)].sort((a, b) => a - b)).toEqual([5432, 8080, 9999]);
  });

  it('skips test files', () => {
    expect(isSourceFile('apps/backend/x/y_test.go')).toBe(false);
    expect(isSourceFile('apps/web/a.test.tsx')).toBe(false);
    expect(isSourceFile('apps/web/e2e/a.ts')).toBe(false);
    expect(isSourceFile('apps/web/lib/a.ts')).toBe(true);
  });

  it('reports a planted unpublished port and a stale gap', () => {
    const found = new Map([['a.ts', [{ port: 8080, line: 1 }, { port: 7777, line: 2 }]]]);
    const r = compare(found, new Set([8080]), [{ file: 'a.ts', port: 1234, reason: 'x' }]);
    expect(r.unlisted).toEqual(['a.ts:2 localhost:7777']);
    expect(r.stale).toHaveLength(1);
  });
});

describe('web, backend and examples localhost ports', () => {
  const published = new Set<number>();
  for (const f of COMPOSE_FILES) {
    const set = publishedPorts(load(readFileSync(join(ROOT, f), 'utf8')));
    it(`reads published ports from ${f}`, () => {
      expect(set.size).toBeGreaterThan(0);
    });
    set.forEach((p) => published.add(p));
  }

  const found = new Map<string, PortRef[]>();
  const perGround = new Map<string, number>();
  for (const ground of GROUNDS) {
    let n = 0;
    for (const file of trackedFiles(ground)) {
      const ports = extractPorts(readFileSync(join(ROOT, file), 'utf8'));
      if (ports.length) found.set(file, ports);
      n += ports.length;
    }
    perGround.set(ground, n);
  }

  for (const ground of GROUNDS) {
    it(`finds at least one port named in ${ground}`, () => {
      expect(perGround.get(ground)).toBeGreaterThan(0);
    });
  }

  const { unlisted, stale } = compare(found, published, KNOWN_GAPS);

  it('has no port the compose files do not publish outside the gap list', () => {
    expect(unlisted).toEqual([]);
  });

  it('lists no gap that no longer occurs', () => {
    expect(stale.map((g) => `${g.file} ${g.port}`)).toEqual([]);
  });
});
