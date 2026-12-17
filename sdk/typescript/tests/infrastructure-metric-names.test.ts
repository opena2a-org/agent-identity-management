import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';
import { loadAll } from 'js-yaml';

/**
 * Every metric name a query under infrastructure/ asks Prometheus for is a
 * metric the AIM backend exports, or one listed below as coming from something
 * else, or a listed gap.
 *
 * tests/infrastructure-probe-paths.test.ts holds that Prometheus scrapes a path
 * the backend serves. This test holds the next link: an alert rule, recording
 * rule or dashboard panel that queries a name nothing exports never fires and
 * stays empty, and an operator finds that out only during an incident.
 *
 * Queries are read from every file under infrastructure/:
 *
 *   - JSON and YAML (Prometheus alert and recording rules, Grafana dashboards
 *     in either format): every string under an `expr` key. A Grafana target
 *     whose datasource is Loki, or that sits in a panel of type "logs", holds
 *     LogQL and is left out.
 *   - Any file: a ```promql fenced block, and the query= parameter of a
 *     Prometheus /api/v1/query or /api/v1/query_range URL.
 *
 * Metric names are taken from each expression with label matchers, string
 * literals, range and offset durations, Grafana variables and label lists
 * (by, without, on, ignoring, group_left, group_right) removed; an identifier
 * followed by "(" is a function or aggregation, and PromQL keywords are not
 * metrics. A {__name__="x"} matcher names x.
 *
 * Exported names are read statically from the non-test .go files of
 * apps/backend: every prometheus.{Counter,Gauge,Histogram,Summary,Untyped}Opts
 * literal (Namespace, Subsystem and Name joined as prometheus.BuildFQName
 * joins them, string constants of the same package resolved), and every
 * prometheus.NewDesc name. A histogram exports name_bucket, name_sum and
 * name_count; a summary exports name, name_sum and name_count.
 *
 * EXTERNAL lists names that come from something other than the AIM backend;
 * KNOWN_GAPS lists names queried that nothing in the tree exports. A queried
 * name in neither fails; so does a listed gap that is no longer a gap, and an
 * EXTERNAL entry that no query uses.
 */

const ROOT = join(__dirname, '..', '..', '..');
const INFRA = join(ROOT, 'infrastructure');
const BACKEND = join(ROOT, 'apps', 'backend');

interface External {
  /** A name ending in "_" or ":" matches as a prefix, anything else exactly. */
  match: string;
  why: string;
}

/**
 * Metrics another program exports. Nothing under infrastructure/ deploys an
 * exporter (prometheus.yml scrapes postgres:5432 and redis:6379 directly, "if
 * added"), and the backend registers no Go runtime or process collector, so no
 * queried name is vouched for here; add an entry only for a collector the
 * tree actually runs.
 */
const EXTERNAL: readonly External[] = [];

interface Gap {
  file: string;
  metric: string;
  why: string;
}

/** Names the files under infrastructure/ query that nothing in the tree exports. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'infrastructure/monitoring/grafana/dashboards/aim-overview.json',
    metric: 'http_requests_total',
    why:
      'The "API Request Rate" and "Error Rate" panels query http_requests_total{job="backend"}; the ' +
      'backend exports it as aim_http_requests_total (internal/infrastructure/metrics/prometheus.go).',
  },
  {
    file: 'infrastructure/monitoring/grafana/dashboards/aim-overview.json',
    metric: 'http_request_duration_seconds_bucket',
    why:
      'The "API Response Time (p95)" panel queries http_request_duration_seconds_bucket; the backend ' +
      'exports the histogram as aim_http_request_duration_seconds.',
  },
  {
    file: 'infrastructure/monitoring/grafana/dashboards/aim-overview.json',
    metric: 'pg_stat_database_numbackends',
    why:
      'The "Database Connections" panel queries a postgres_exporter series, but no file deploys ' +
      'postgres_exporter: prometheus.yml scrapes postgres:5432, the database port, directly.',
  },
  {
    file: 'infrastructure/monitoring/grafana/dashboards/aim-overview.json',
    metric: 'redis_memory_used_bytes',
    why:
      'The "Redis Memory Usage" panel queries a redis_exporter series, but no file deploys ' +
      'redis_exporter: prometheus.yml scrapes redis:6379, the Redis port, directly.',
  },
];

function walk(dir: string, out: string[], keep: (f: string) => boolean): void {
  if (!existsSync(dir)) return;
  for (const name of readdirSync(dir)) {
    if (name === 'node_modules' || name === '.git' || name === 'vendor' || name === 'testdata') continue;
    const full = join(dir, name);
    if (statSync(full).isDirectory()) walk(full, out, keep);
    else if (keep(full)) out.push(full);
  }
}

const rel = (f: string) => f.slice(ROOT.length + 1).split('\\').join('/');

// ---------------------------------------------------------------------------
// PromQL: metric names of one expression.

const PROMQL_KEYWORDS = new Set([
  'by', 'without', 'on', 'ignoring', 'group_left', 'group_right', 'bool', 'offset',
  'and', 'or', 'unless', 'atan2', 'start', 'end', 'inf', 'nan',
]);

/** Metric names an expression selects. */
function promqlMetricNames(expr: string): string[] {
  const names = new Set<string>();
  let s = expr;
  // Comments.
  s = s.replace(/#[^\n]*/g, ' ');
  // Label matchers: keep a __name__ matcher's value, drop the rest.
  s = s.replace(/\{([^{}]*)\}/g, (_m, inner: string) => {
    const n = /__name__\s*=\s*["'`]([a-zA-Z_:][a-zA-Z0-9_:]*)["'`]/.exec(inner);
    if (n) names.add(n[1]);
    return ' ';
  });
  // String literals (count_values("x", ...), label_replace arguments).
  s = s.replace(/"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|`[^`]*`/g, ' ');
  // Range and subquery brackets.
  s = s.replace(/\[[^\]]*\]/g, ' ');
  // Grafana variables: $var, ${var}, ${var:fmt}, [[var]] already gone.
  s = s.replace(/\$\{[^}]*\}|\$[a-zA-Z_][a-zA-Z0-9_]*/g, ' ');
  // Label lists of aggregations and vector matching.
  s = s.replace(/\b(by|without|on|ignoring|group_left|group_right)\s*\([^()]*\)/g, ' ');
  // Offset durations and @ modifiers.
  s = s.replace(/\boffset\s+-?[0-9a-zA-Z.]+/g, ' ');
  s = s.replace(/@\s*(?:start\s*\(\s*\)|end\s*\(\s*\)|[0-9.]+)/g, ' ');
  for (const m of s.matchAll(/(?<![a-zA-Z0-9_:.])([a-zA-Z_:][a-zA-Z0-9_:]*)(\s*\()?/g)) {
    const [, name, call] = m;
    // A name followed by "(" is a function or aggregation.
    if (call || PROMQL_KEYWORDS.has(name.toLowerCase())) continue;
    names.add(name);
  }
  return [...names];
}

// ---------------------------------------------------------------------------
// Query expressions under infrastructure/.

interface Query {
  file: string;
  expr: string;
}

function mentionsLoki(ds: unknown): boolean {
  if (ds == null) return false;
  return /loki/i.test(typeof ds === 'string' ? ds : JSON.stringify(ds));
}

/** Every `expr` string of a parsed document, LogQL targets left out. */
function exprsOf(doc: unknown, out: string[], skipped: string[], inLogs = false, panelDs?: unknown): void {
  if (Array.isArray(doc)) {
    for (const d of doc) exprsOf(d, out, skipped, inLogs, panelDs);
    return;
  }
  if (doc === null || typeof doc !== 'object') return;
  const o = doc as Record<string, unknown>;
  const isPanel = Array.isArray(o.targets);
  const logs = inLogs || (isPanel && o.type === 'logs');
  const ds = isPanel && o.datasource !== undefined ? o.datasource : panelDs;
  if (typeof o.expr === 'string') {
    const own = o.datasource !== undefined ? o.datasource : ds;
    if (logs || mentionsLoki(own)) skipped.push(o.expr);
    else out.push(o.expr);
  }
  for (const [k, v] of Object.entries(o)) {
    if (k === 'expr') continue;
    exprsOf(v, out, skipped, logs, ds);
  }
}

function queriesOf(file: string, text: string, skipped: Query[]): Query[] {
  const r = rel(file);
  const exprs: string[] = [];
  const logql: string[] = [];
  if (/\.json$/i.test(file)) {
    try {
      exprsOf(JSON.parse(text), exprs, logql);
    } catch {
      // Not JSON after all; the text scans below still apply.
    }
  } else if (/\.ya?ml$/i.test(file)) {
    try {
      for (const d of loadAll(text)) exprsOf(d, exprs, logql);
    } catch {
      // A templated YAML file; the text scans below still apply.
    }
  }
  for (const m of text.matchAll(/```promql[^\n]*\n([\s\S]*?)```/gi)) exprs.push(m[1]);
  for (const m of text.matchAll(/\/api\/v1\/query(?:_range)?\?[^\s'"]*?\bquery=([^\s&'"]+)/g)) {
    try {
      exprs.push(decodeURIComponent(m[1].replace(/\+/g, ' ')));
    } catch {
      exprs.push(m[1]);
    }
  }
  for (const e of logql) skipped.push({ file: r, expr: e });
  return exprs.map((expr) => ({ file: r, expr }));
}

// ---------------------------------------------------------------------------
// Go: metric names the backend registers.

/** The text of the balanced {...} starting at open. */
function braced(src: string, open: number): string {
  let depth = 0;
  for (let i = open; i < src.length; i++) {
    const c = src[i];
    if (c === '"' || c === '`') {
      const end = c === '`' ? src.indexOf('`', i + 1) : (() => {
        let j = i + 1;
        while (j < src.length && src[j] !== '"') j += src[j] === '\\' ? 2 : 1;
        return j;
      })();
      i = end;
      continue;
    }
    if (c === '{') depth++;
    else if (c === '}' && --depth === 0) return src.slice(open + 1, i);
  }
  return src.slice(open + 1);
}

/** String constants of a Go package: name -> value. */
function goStringConsts(sources: string[]): Map<string, string> {
  const consts = new Map<string, string>();
  for (const src of sources) {
    for (const m of src.matchAll(/(?:^|\n)\s*(?:const\s+)?([A-Za-z_]\w*)\s*(?:string\s*)?=\s*"((?:[^"\\]|\\.)*)"/g)) {
      consts.set(m[1], m[2]);
    }
  }
  return consts;
}

function goValue(raw: string | undefined, consts: Map<string, string>): string | null {
  if (raw === undefined) return '';
  const v = raw.trim();
  const lit = /^"((?:[^"\\]|\\.)*)"$/.exec(v) ?? /^`([^`]*)`$/.exec(v);
  if (lit) return lit[1];
  return consts.get(v) ?? null;
}

const fqName = (...parts: string[]) => parts.filter((p) => p !== '').join('_');

interface Exported {
  names: Set<string>;
  unresolved: string[];
}

/** Metric names registered by the Go sources given, grouped by package directory. */
function goExportedNames(packages: Map<string, { file: string; src: string }[]>): Exported {
  const names = new Set<string>();
  const unresolved: string[] = [];
  for (const files of packages.values()) {
    const consts = goStringConsts(files.map((f) => f.src));
    for (const { file, src } of files) {
      for (const m of src.matchAll(/prometheus\.(Counter|Gauge|Histogram|Summary|Untyped)(?:Vec)?Opts\s*\{/g)) {
        const kind = m[1];
        const body = braced(src, m.index! + m[0].length - 1);
        const field = (f: string) => new RegExp(`(?:^|[\\s,{])${f}\\s*:\\s*("(?:[^"\\\\]|\\\\.)*"|\`[^\`]*\`|[A-Za-z_][\\w.]*)`).exec(body)?.[1];
        const parts = ['Namespace', 'Subsystem', 'Name'].map((f) => goValue(field(f), consts));
        if (parts.some((p) => p === null) || parts[2] === '') {
          unresolved.push(`${file}: ${m[0]} ${body.slice(0, 80).replace(/\s+/g, ' ')}`);
          continue;
        }
        const name = fqName(...(parts as string[]));
        if (kind === 'Histogram') {
          for (const s of ['_bucket', '_sum', '_count']) names.add(name + s);
        } else if (kind === 'Summary') {
          for (const s of ['', '_sum', '_count']) names.add(name + s);
        } else {
          names.add(name);
        }
      }
      for (const m of src.matchAll(/(?:([A-Za-z_]\w*)\s*=\s*)?prometheus\.NewDesc\(\s*((?:prometheus\.BuildFQName\([^)]*\))|[^,]+),/g)) {
        const arg = m[2].trim();
        let name: string | null;
        const fq = /^prometheus\.BuildFQName\(([^,]+),([^,]+),([^)]+)\)$/.exec(arg);
        if (fq) {
          const parts = [fq[1], fq[2], fq[3]].map((p) => goValue(p, consts));
          name = parts.some((p) => p === null) ? null : fqName(...(parts as string[]));
        } else {
          name = goValue(arg, consts);
        }
        if (!name) {
          unresolved.push(`${file}: prometheus.NewDesc(${arg}`);
          continue;
        }
        const descVar = m[1];
        const constOf = (fn: string) =>
          descVar !== undefined && new RegExp(`prometheus\\.${fn}\\(\\s*${descVar}\\b`).test(files.map((f) => f.src).join('\n'));
        if (constOf('MustNewConstHistogram') || constOf('NewConstHistogram')) {
          for (const s of ['_bucket', '_sum', '_count']) names.add(name + s);
        } else if (constOf('MustNewConstSummary') || constOf('NewConstSummary')) {
          for (const s of ['', '_sum', '_count']) names.add(name + s);
        } else {
          names.add(name);
        }
      }
    }
  }
  return { names, unresolved };
}

function backendPackages(): Map<string, { file: string; src: string }[]> {
  const files: string[] = [];
  walk(BACKEND, files, (f) => f.endsWith('.go') && !f.endsWith('_test.go'));
  const packages = new Map<string, { file: string; src: string }[]>();
  for (const f of files) {
    const dir = f.slice(0, f.lastIndexOf('/'));
    const list = packages.get(dir) ?? [];
    list.push({ file: rel(f), src: readFileSync(f, 'utf8') });
    packages.set(dir, list);
  }
  return packages;
}

// ---------------------------------------------------------------------------

function externalMatch(name: string): External | undefined {
  return EXTERNAL.find((e) => (/[_:]$/.test(e.match) ? name.startsWith(e.match) : name === e.match));
}

describe('infrastructure metric names', () => {
  describe('PromQL name extraction', () => {
    const cases: [string, string[]][] = [
      ['rate(http_requests_total{job="backend",status=~"5.."}[5m])', ['http_requests_total']],
      [
        'histogram_quantile(0.95, sum by (le, path) (rate(req_seconds_bucket{job="x"}[$__rate_interval])))',
        ['req_seconds_bucket'],
      ],
      ['sum(rate(a_total[5m])) without (instance) / on(job) group_left(team) b_info offset 1h', ['a_total', 'b_info']],
      ['up == 0 and ignoring(x) c unless bool d > 3', ['up', 'c', 'd']],
      ['{__name__="by_name_metric", job="y"}', ['by_name_metric']],
      ['{job="backend"}', []],
      ['count_values("version", build_info) by (version)', ['build_info']],
      ['max_over_time(gauge_x[1h:5m] @ end()) - ns:rule:rate5m', ['gauge_x', 'ns:rule:rate5m']],
      ['label_replace(m1, "dst", "$1", "src", "(.*)") * ${factor}', ['m1']],
    ];
    for (const [expr, want] of cases) {
      it(expr, () => {
        expect(promqlMetricNames(expr).sort()).toEqual([...want].sort());
      });
    }
  });

  describe('Go registration reading', () => {
    it('joins Namespace, Subsystem and Name and expands histograms and summaries', () => {
      const src = [
        'package m',
        'const ns = "aim"',
        'var a = promauto.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Subsystem: "http", Name: "requests_total"}, nil)',
        'var b = prometheus.NewHistogram(prometheus.HistogramOpts{',
        '\tName:    "lat_seconds",',
        '\tBuckets: []float64{1, 2},',
        '})',
        'var c = prometheus.NewSummary(prometheus.SummaryOpts{Name: "sz_bytes"})',
        'var d = prometheus.NewDesc(prometheus.BuildFQName(ns, "", "up_flag"), "h", nil, nil)',
        'var e = prometheus.NewDesc("const_hist", "h", nil, nil)',
        'func f() { prometheus.MustNewConstHistogram(e, 1, 2, nil) }',
      ].join('\n');
      const got = goExportedNames(new Map([['m', [{ file: 'm.go', src }]]]));
      expect(got.unresolved).toEqual([]);
      expect([...got.names].sort()).toEqual(
        [
          'aim_http_requests_total',
          'lat_seconds_bucket', 'lat_seconds_sum', 'lat_seconds_count',
          'sz_bytes', 'sz_bytes_sum', 'sz_bytes_count',
          'aim_up_flag',
          'const_hist_bucket', 'const_hist_sum', 'const_hist_count',
        ].sort(),
      );
    });
  });

  const infraFiles: string[] = [];
  walk(INFRA, infraFiles, () => true);
  const skipped: Query[] = [];
  const queries: Query[] = [];
  for (const f of infraFiles) {
    const text = readFileSync(f, 'utf8');
    if (text.includes('\u0000')) continue;
    queries.push(...queriesOf(f, text, skipped));
  }
  const queryFiles = [...new Set(queries.map((q) => q.file))];
  const queried: { file: string; metric: string; expr: string }[] = [];
  for (const q of queries) {
    for (const metric of promqlMetricNames(q.expr)) queried.push({ file: q.file, metric, expr: q.expr });
  }

  const exported = goExportedNames(backendPackages());

  it('reads at least one query file and one registered metric', () => {
    console.log(
      `infrastructure metric names: ${queries.length} PromQL expressions in ${queryFiles.length} file(s) ` +
        `(${queryFiles.join(', ')}), ${skipped.length} LogQL target(s) left out; ` +
        `${exported.names.size} series names registered by apps/backend`,
    );
    expect(queryFiles.length).toBeGreaterThan(0);
    expect(queried.length).toBeGreaterThan(0);
    expect(exported.names.size).toBeGreaterThan(0);
  });

  it('resolves every registration it finds in apps/backend', () => {
    expect(exported.unresolved).toEqual([]);
  });

  it('queries only metrics the backend exports, external ones, or listed gaps', () => {
    const unlisted = queried
      .filter((q) => !exported.names.has(q.metric) && !externalMatch(q.metric))
      .filter((q) => !KNOWN_GAPS.some((g) => g.file === q.file && g.metric === q.metric))
      .map((q) => `${q.file}: ${q.metric}  (in ${q.expr})`);
    expect([...new Set(unlisted)]).toEqual([]);
  });

  it('lists only gaps that are still gaps', () => {
    const stale = KNOWN_GAPS.filter(
      (g) =>
        exported.names.has(g.metric) ||
        externalMatch(g.metric) !== undefined ||
        !queried.some((q) => q.file === g.file && q.metric === g.metric),
    ).map((g) => `${g.file}: ${g.metric}`);
    expect(stale).toEqual([]);
  });

  it('lists only external metrics some query uses', () => {
    const unused = EXTERNAL.filter((e) => !queried.some((q) => externalMatch(q.metric) === e)).map((e) => e.match);
    expect(unused).toEqual([]);
  });
});
