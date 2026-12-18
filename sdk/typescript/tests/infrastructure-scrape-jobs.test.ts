import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, resolve, sep } from 'path';
import { loadAll } from 'js-yaml';

/**
 * Every job a query under infrastructure/ selects is a job a scrape
 * configuration in the tree defines, or a listed gap.
 *
 * tests/infrastructure-metric-names.test.ts holds the metric names those
 * queries ask for. The job label is not set by the application: Prometheus
 * attaches it from the scrape configuration, so that test cannot judge it. An
 * alert rule, recording rule or dashboard panel that selects a job nothing
 * scrapes never fires and stays empty, and an operator finds that out only
 * during an incident.
 *
 * Selecting side. Queries are read from every file under infrastructure/:
 *
 *   - JSON and YAML (Prometheus alert and recording rules, Grafana dashboards
 *     in either format): every string under an `expr` key. A Grafana target
 *     whose datasource is Loki, or that sits in a panel of type "logs", holds
 *     LogQL and is judged against the log scrape jobs below; every other
 *     target holds PromQL and is judged against the Prometheus jobs.
 *   - Any file: a ```promql fenced block, and the query= parameter of a
 *     Prometheus /api/v1/query or /api/v1/query_range URL (PromQL).
 *
 * In each {...} selector of an expression (strings and Grafana ${var}
 * substitutions outside selectors are stepped over), a matcher on the label
 * job selects: with = the value as it stands; with =~ the alternatives of a
 * pattern that is a plain list (names joined by |, optionally in one pair of
 * parentheses, no other regular-expression character). Anything else — a
 * Grafana variable, an empty value, a pattern with wildcards or classes, a !=
 * or !~ matcher — names no job the test can judge and must be listed in
 * NOT_JUDGED with its reason; an unlisted one fails.
 *
 * Defining side. Scrape configurations are the YAML files under
 * infrastructure/ and every file or folder a compose file in the tree mounts
 * from the tree (short `src:dst` and long `source:` volume syntax), when the
 * parsed document has a top-level scrape_configs list:
 *
 *   - Prometheus (no top-level `clients` or `positions`): each scrape config
 *     sets job to its job_name, unless a static_configs group sets a `job`
 *     label, which then wins for that group, as Prometheus does.
 *   - Promtail (top-level `clients` or `positions`): Promtail does not turn
 *     job_name into a label; the job label Loki stores is the `job` entry of a
 *     static_configs group's labels. Those values are the log jobs.
 *
 *   In either, a relabel_configs entry whose target_label is job and whose
 *   action is replace sets the job to its replacement when that is a literal;
 *   one that uses a capture group cannot be read and fails the test.
 *
 * KNOWN_GAPS lists selected jobs nothing defines. A selected job in neither
 * fails; so does a listed gap that is no longer a gap, and a NOT_JUDGED entry
 * no query carries. Floors just under today's counts keep a parser that finds
 * nothing from passing empty.
 */

const ROOT = join(__dirname, '..', '..', '..');
const INFRA = join(ROOT, 'infrastructure');

type Kind = 'metrics' | 'logs';

interface Gap {
  file: string;
  kind: Kind;
  job: string;
  why: string;
}

/** Jobs the files under infrastructure/ select that no scrape configuration defines. None today. */
const KNOWN_GAPS: readonly Gap[] = [];

interface NotJudged {
  file: string;
  /** The matcher as written, e.g. job=~"api-.*". */
  matcher: string;
  why: string;
}

/** Job matchers under infrastructure/ that name no job the test can resolve. None today. */
const NOT_JUDGED: readonly NotJudged[] = [];

/** Floors just under today's counts: 3 selected (file, kind, job), 7 Prometheus jobs, 4 log jobs. */
const MIN_SELECTED = 2;
const MIN_PROMETHEUS_JOBS = 6;
const MIN_LOG_JOBS = 3;

const SKIP_DIRS = new Set([
  'node_modules', '.venv', 'venv', '.git', 'vendor', 'testdata', 'dist', 'build', 'coverage',
  '.next', 'out', 'target', '__pycache__', '.turbo', '.cache', '.pytest_cache', '.mypy_cache',
  'generated', '.gradle',
]);

/** Every file under dir, folders in sorted order, skipped folders left out. */
function walk(dir: string, out: string[], keep: (f: string) => boolean): void {
  if (!existsSync(dir)) return;
  for (const name of readdirSync(dir).sort()) {
    const full = join(dir, name);
    const st = statSync(full);
    if (st.isDirectory()) {
      if (!SKIP_DIRS.has(name)) walk(full, out, keep);
    } else if (st.isFile() && keep(full)) {
      out.push(full);
    }
  }
}

const rel = (f: string) => f.slice(ROOT.length + 1).split(sep).join('/');
const isYaml = (f: string) => /\.ya?ml$/i.test(f);

function readYaml(file: string): unknown[] {
  try {
    return loadAll(readFileSync(file, 'utf8'));
  } catch {
    return [];
  }
}

const asObject = (v: unknown): Record<string, unknown> | null =>
  v !== null && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
const asArray = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);

// ---------------------------------------------------------------------------
// Selecting side: job matchers of one expression.

interface Matcher {
  op: '=' | '!=' | '=~' | '!~';
  /** The value with string escapes undone. */
  value: string;
  /** The matcher as written. */
  text: string;
}

/** End index (exclusive) of the string literal opening at i. */
function stringEnd(s: string, i: number): number {
  const q = s[i];
  let j = i + 1;
  while (j < s.length && s[j] !== q) j += q !== '`' && s[j] === '\\' ? 2 : 1;
  return Math.min(j + 1, s.length);
}

/** The bodies of the {...} selectors of an expression. */
function selectorBodies(expr: string): string[] {
  const out: string[] = [];
  let i = 0;
  while (i < expr.length) {
    const c = expr[i];
    if (c === '"' || c === "'" || c === '`') {
      i = stringEnd(expr, i);
    } else if (c === '$' && expr[i + 1] === '{') {
      const close = expr.indexOf('}', i);
      i = close < 0 ? expr.length : close + 1;
    } else if (c === '{') {
      let j = i + 1;
      while (j < expr.length && expr[j] !== '}') {
        j = expr[j] === '"' || expr[j] === "'" || expr[j] === '`' ? stringEnd(expr, j) : j + 1;
      }
      out.push(expr.slice(i + 1, j));
      i = j + 1;
    } else {
      i++;
    }
  }
  return out;
}

function unquote(lit: string): string {
  const body = lit.slice(1, -1);
  return lit[0] === '`' ? body : body.replace(/\\(.)/g, '$1');
}

/** Matchers on the label job in an expression. */
function jobMatchers(expr: string): Matcher[] {
  const out: Matcher[] = [];
  for (const body of selectorBodies(expr)) {
    const re = /(?<![A-Za-z0-9_])job\s*(=~|!~|!=|=)\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|`[^`]*`)/g;
    for (const m of body.matchAll(re)) {
      out.push({ op: m[1] as Matcher['op'], value: unquote(m[2]), text: m[0].replace(/\s+/g, '') });
    }
  }
  return out;
}

const PLAIN_NAME = '[A-Za-z0-9_:-]+';
const PLAIN_LIST = new RegExp(`^\\(?${PLAIN_NAME}(?:\\|${PLAIN_NAME})*\\)?$`);

/** The jobs a matcher selects, or the reason it cannot be judged. */
function resolveMatcher(m: Matcher): { jobs: string[] } | { why: string } {
  if (m.op === '!=' || m.op === '!~') return { why: 'a negative matcher names no job it selects' };
  if (/\$/.test(m.value)) return { why: 'the value holds a Grafana variable' };
  if (m.value === '') return { why: 'an empty value selects series without a job label' };
  if (m.op === '=') return { jobs: [m.value] };
  const balanced = m.value.startsWith('(') === m.value.endsWith(')');
  if (!PLAIN_LIST.test(m.value) || !balanced) return { why: 'the pattern is not a plain list of names' };
  return { jobs: m.value.replace(/^\(|\)$/g, '').split('|') };
}

// ---------------------------------------------------------------------------
// Selecting side: query expressions under infrastructure/.

interface Query {
  file: string;
  kind: Kind;
  expr: string;
}

function mentionsLoki(ds: unknown): boolean {
  if (ds == null) return false;
  return /loki/i.test(typeof ds === 'string' ? ds : JSON.stringify(ds));
}

/** Every `expr` string of a parsed document, with the kind of query it is. */
function exprsOf(doc: unknown, out: { kind: Kind; expr: string }[], inLogs = false, panelDs?: unknown): void {
  if (Array.isArray(doc)) {
    for (const d of doc) exprsOf(d, out, inLogs, panelDs);
    return;
  }
  const o = asObject(doc);
  if (!o) return;
  const isPanel = Array.isArray(o.targets);
  const logs = inLogs || (isPanel && o.type === 'logs');
  const ds = isPanel && o.datasource !== undefined ? o.datasource : panelDs;
  if (typeof o.expr === 'string') {
    const own = o.datasource !== undefined ? o.datasource : ds;
    out.push({ kind: logs || mentionsLoki(own) ? 'logs' : 'metrics', expr: o.expr });
  }
  for (const [k, v] of Object.entries(o)) {
    if (k !== 'expr') exprsOf(v, out, logs, ds);
  }
}

function queriesOf(file: string, text: string): Query[] {
  const found: { kind: Kind; expr: string }[] = [];
  if (/\.json$/i.test(file)) {
    try {
      exprsOf(JSON.parse(text), found);
    } catch {
      // Not JSON after all; the text scans below still apply.
    }
  } else if (isYaml(file)) {
    try {
      for (const d of loadAll(text)) exprsOf(d, found);
    } catch {
      // A templated YAML file; the text scans below still apply.
    }
  }
  for (const m of text.matchAll(/```promql[^\n]*\n([\s\S]*?)```/gi)) found.push({ kind: 'metrics', expr: m[1] });
  for (const m of text.matchAll(/\/api\/v1\/query(?:_range)?\?[^\s'"]*?\bquery=([^\s&'"]+)/g)) {
    let expr = m[1];
    try {
      expr = decodeURIComponent(m[1].replace(/\+/g, ' '));
    } catch {
      // Keep the raw text.
    }
    found.push({ kind: 'metrics', expr });
  }
  return found.map((q) => ({ file: rel(file), ...q }));
}

// ---------------------------------------------------------------------------
// Defining side: scrape configurations.

interface Defined {
  file: string;
  kind: Kind;
  job: string;
}

interface DefinedJobs {
  jobs: Defined[];
  unresolved: string[];
}

/** The job a relabel_configs list forces, null when none does, or undefined when one cannot be read. */
function relabelJob(sc: Record<string, unknown>): string | null | undefined {
  let job: string | null | undefined = null;
  for (const r of asArray(sc.relabel_configs)) {
    const o = asObject(r);
    if (!o || o.target_label !== 'job') continue;
    const action = typeof o.action === 'string' ? o.action.toLowerCase() : 'replace';
    if (action !== 'replace') continue;
    const replacement = o.replacement === undefined ? '$1' : String(o.replacement);
    job = /\$/.test(replacement) ? undefined : replacement;
  }
  return job;
}

/** Jobs one parsed scrape configuration document defines. */
function jobsOfConfig(file: string, doc: unknown): DefinedJobs {
  const out: DefinedJobs = { jobs: [], unresolved: [] };
  const top = asObject(doc);
  if (!top || !Array.isArray(top.scrape_configs)) return out;
  const kind: Kind = 'clients' in top || 'positions' in top ? 'logs' : 'metrics';
  for (const raw of top.scrape_configs) {
    const sc = asObject(raw);
    if (!sc) continue;
    const name = typeof sc.job_name === 'string' ? sc.job_name : String(sc.job_name ?? '');
    const forced = relabelJob(sc);
    if (forced === undefined) {
      out.unresolved.push(`${file}: scrape config ${name} relabels job from a capture group`);
      continue;
    }
    const jobs = new Set<string>();
    if (forced !== null) {
      jobs.add(forced);
    } else {
      const groups = asArray(sc.static_configs).map(asObject);
      for (const g of groups) {
        const labelJob = asObject(g?.labels)?.job;
        if (labelJob !== undefined && labelJob !== null) jobs.add(String(labelJob));
        else if (kind === 'metrics' && name !== '') jobs.add(name);
      }
      // A Prometheus job with service discovery instead of static targets.
      if (kind === 'metrics' && groups.length === 0 && name !== '') jobs.add(name);
    }
    for (const job of jobs) out.jobs.push({ file, kind, job });
  }
  return out;
}

/** Files and folders inside the tree that the services of a compose file mount. */
function composeMounts(composeFile: string): string[] {
  const out: string[] = [];
  const base = dirname(composeFile);
  for (const doc of readYaml(composeFile)) {
    const services = asObject(asObject(doc)?.services);
    if (!services) continue;
    for (const svc of Object.values(services)) {
      for (const v of asArray(asObject(svc)?.volumes)) {
        let src: string | undefined;
        if (typeof v === 'string') src = v.split(':')[0];
        else if (typeof asObject(v)?.source === 'string') src = asObject(v)!.source as string;
        if (!src || src.includes('$') || !/^\.{1,2}(\/|$)|^\//.test(src)) continue;
        const full = resolve(base, src);
        if (!full.startsWith(ROOT + sep) || !existsSync(full)) continue;
        out.push(full);
      }
    }
  }
  return out;
}

function definedJobs(): { defined: DefinedJobs; configFiles: string[]; composeFiles: string[] } {
  const candidates = new Set<string>();
  const infraYaml: string[] = [];
  walk(INFRA, infraYaml, isYaml);
  for (const f of infraYaml) candidates.add(f);

  const composeFiles: string[] = [];
  walk(ROOT, composeFiles, (f) => /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/i.test(f.slice(f.lastIndexOf(sep) + 1)));
  for (const c of composeFiles) {
    for (const m of composeMounts(c)) {
      if (statSync(m).isDirectory()) {
        const inDir: string[] = [];
        walk(m, inDir, isYaml);
        for (const f of inDir) candidates.add(f);
      } else if (isYaml(m)) {
        candidates.add(m);
      }
    }
  }

  const defined: DefinedJobs = { jobs: [], unresolved: [] };
  const configFiles: string[] = [];
  for (const f of [...candidates].sort()) {
    let any = false;
    for (const doc of readYaml(f)) {
      const got = jobsOfConfig(rel(f), doc);
      if (got.jobs.length > 0 || got.unresolved.length > 0) any = true;
      defined.jobs.push(...got.jobs);
      defined.unresolved.push(...got.unresolved);
    }
    if (any) configFiles.push(rel(f));
  }
  return { defined, configFiles, composeFiles: composeFiles.map(rel) };
}

// ---------------------------------------------------------------------------

describe('infrastructure scrape jobs', () => {
  describe('job matcher reading', () => {
    const cases: [string, string[], string[]][] = [
      ['rate(http_requests_total{job="backend",status=~"5.."}[5m])', ['backend'], []],
      ['sum(up{job=~"api|worker"}) by (job)', ['api', 'worker'], []],
      ['up{job=~"(a|b-c)"} or on(job) up{ job = \'d\' }', ['a', 'b-c', 'd'], []],
      ['{job="backend"} |= "{job=\\"x\\"}"', ['backend'], []],
      ['up{job=~"api-.*"}', [], ['job=~"api-.*"']],
      ['up{job="$job"} + ${offset}', [], ['job="$job"']],
      ['up{job!="x"}', [], ['job!="x"']],
      ['up{cronjob="x", instance="job=y"}', [], []],
    ];
    for (const [expr, jobs, unjudged] of cases) {
      it(expr, () => {
        const got: string[] = [];
        const not: string[] = [];
        for (const m of jobMatchers(expr)) {
          const r = resolveMatcher(m);
          if ('jobs' in r) got.push(...r.jobs);
          else not.push(m.text);
        }
        expect(got).toEqual(jobs);
        expect(not).toEqual(unjudged);
      });
    }
  });

  describe('scrape configuration reading', () => {
    it('takes job_name for Prometheus, a job label where set, and Promtail labels only', () => {
      const prom = {
        scrape_configs: [
          { job_name: 'a', static_configs: [{ targets: ['x:1'] }, { targets: ['y:1'], labels: { job: 'b' } }] },
          { job_name: 'c', kubernetes_sd_configs: [{ role: 'pod' }] },
          { job_name: 'd', relabel_configs: [{ target_label: 'job', replacement: 'e' }] },
        ],
      };
      expect(jobsOfConfig('p.yml', prom)).toEqual({
        jobs: [
          { file: 'p.yml', kind: 'metrics', job: 'a' },
          { file: 'p.yml', kind: 'metrics', job: 'b' },
          { file: 'p.yml', kind: 'metrics', job: 'c' },
          { file: 'p.yml', kind: 'metrics', job: 'e' },
        ],
        unresolved: [],
      });
      const promtail = {
        clients: [{ url: 'http://loki:3100' }],
        scrape_configs: [
          { job_name: 'x', static_configs: [{ targets: ['localhost'], labels: { job: 'logs-a' } }] },
          { job_name: 'y', static_configs: [{ targets: ['localhost'], labels: { app: 'z' } }] },
          { job_name: 'z', relabel_configs: [{ source_labels: ['__meta_x'], target_label: 'job' }] },
        ],
      };
      expect(jobsOfConfig('t.yml', promtail)).toEqual({
        jobs: [{ file: 't.yml', kind: 'logs', job: 'logs-a' }],
        unresolved: ['t.yml: scrape config z relabels job from a capture group'],
      });
    });
  });

  const infraFiles: string[] = [];
  walk(INFRA, infraFiles, () => true);
  const queries: Query[] = [];
  for (const f of infraFiles) {
    const text = readFileSync(f, 'utf8');
    if (text.includes('\u0000')) continue;
    queries.push(...queriesOf(f, text));
  }

  const selected: { file: string; kind: Kind; job: string; expr: string }[] = [];
  const unjudged: { file: string; matcher: string; why: string }[] = [];
  for (const q of queries) {
    for (const m of jobMatchers(q.expr)) {
      const r = resolveMatcher(m);
      if ('jobs' in r) for (const job of r.jobs) selected.push({ file: q.file, kind: q.kind, job, expr: q.expr });
      else unjudged.push({ file: q.file, matcher: m.text, why: r.why });
    }
  }
  const selectedKeys = [...new Set(selected.map((s) => `${s.file} ${s.kind} ${s.job}`))];

  const { defined, configFiles, composeFiles } = definedJobs();
  const isDefined = (kind: Kind, job: string) => defined.jobs.some((d) => d.kind === kind && d.job === job);
  const metricJobs = [...new Set(defined.jobs.filter((d) => d.kind === 'metrics').map((d) => d.job))].sort();
  const logJobs = [...new Set(defined.jobs.filter((d) => d.kind === 'logs').map((d) => d.job))].sort();

  it('finds selected jobs and defined jobs above the floors', () => {
    console.log(
      `infrastructure scrape jobs: ${selectedKeys.length} selected (file, kind, job) from ${queries.length} ` +
        `expression(s), ${unjudged.length} matcher(s) not judged; scrape configs ${configFiles.join(', ')} ` +
        `(compose files read: ${composeFiles.join(', ')}) define Prometheus jobs ${metricJobs.join(', ')} ` +
        `and log jobs ${logJobs.join(', ')}`,
    );
    expect(selectedKeys.length).toBeGreaterThanOrEqual(MIN_SELECTED);
    expect(metricJobs.length).toBeGreaterThanOrEqual(MIN_PROMETHEUS_JOBS);
    expect(logJobs.length).toBeGreaterThanOrEqual(MIN_LOG_JOBS);
  });

  it('reads the job of every scrape configuration it finds', () => {
    expect(defined.unresolved).toEqual([]);
  });

  it('selects only jobs a scrape configuration defines, or listed gaps', () => {
    const unlisted = selected
      .filter((s) => !isDefined(s.kind, s.job))
      .filter((s) => !KNOWN_GAPS.some((g) => g.file === s.file && g.kind === s.kind && g.job === s.job))
      .map((s) => `${s.file}: ${s.kind} job ${s.job}  (in ${s.expr})`);
    expect([...new Set(unlisted)]).toEqual([]);
  });

  it('lists only gaps that are still gaps', () => {
    const stale = KNOWN_GAPS.filter(
      (g) => isDefined(g.kind, g.job) || !selected.some((s) => s.file === g.file && s.kind === g.kind && s.job === g.job),
    ).map((g) => `${g.file}: ${g.kind} job ${g.job}`);
    expect(stale).toEqual([]);
  });

  it('lists every job matcher it cannot judge, and only those', () => {
    const unlisted = unjudged
      .filter((u) => !NOT_JUDGED.some((n) => n.file === u.file && n.matcher === u.matcher))
      .map((u) => `${u.file}: ${u.matcher}  (${u.why})`);
    expect([...new Set(unlisted)]).toEqual([]);
    const stale = NOT_JUDGED.filter((n) => !unjudged.some((u) => u.file === n.file && u.matcher === n.matcher)).map(
      (n) => `${n.file}: ${n.matcher}`,
    );
    expect(stale).toEqual([]);
  });
});
