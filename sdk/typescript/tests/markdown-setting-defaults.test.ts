import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';

/**
 * The default a Markdown table states for a setting is a default the tree
 * holds for it.
 *
 * tests/outer-markdown-settings.test.ts (and tests/docs-env-vars.test.ts for
 * the README and docs/) hold that a setting the Markdown names is one the code
 * reads. A setting can be read while the default a document states for it is
 * wrong; an operator who leaves it unset on the strength of that document runs
 * with a value they did not expect. This test compares the stated defaults.
 *
 * The files: every tracked Markdown file of the repository (the set both tests
 * above read together: README.md, docs/, each SDK's README and the rest), but
 * folders of installed packages and build output and each CHANGELOG.md, as
 * tests/outer-markdown-settings.test.ts leaves them out.
 *
 * What is read from them, and only this: rows of Markdown tables (outside
 * fenced code blocks) whose header has a column titled `Default`, in any letter
 * case. In such a row, the settings are the names, upper case with at least
 * one underscore as tests/docs-env-vars.test.ts recognises a setting, of the
 * first other cell that holds nothing but such names (each bare or in a code
 * span, separated by commas, slashes, `and` or `or`). Defaults stated in
 * running prose are out of scope.
 *
 * The stated default is the Default cell when it is one value: one code span,
 * one quoted string or one word with no space. A cell that is empty, a dash,
 * `none`, `required` or `unset` (or begins with one of those words) states no
 * value; such a row is left out and counted. A cell of several words is prose,
 * not one value; it is left out and counted too.
 *
 * The defaults the tree holds for a setting, from these sources only:
 *   - the backend's Go code (apps/backend, `_test.go` files left out): a call
 *     `helper("NAME", literal)` of a helper of the same package whose
 *     signature is `(key, fallback)` and whose body reads the environment with
 *     `key` and returns `fallback` as it is. The literal is a Go string, an
 *     integer, `true` or `false`, a duration such as `5*time.Minute`, or a
 *     string constant of the package. A helper whose body is `return
 *     get(key) == word` (getEnvFlag) takes a word to compare against, not a
 *     fallback: unset, it is `false`, and `false` is the default it holds.
 *     Any other way of reading a variable gives no default here.
 *   - the fallback of a `${NAME:-value}` form in docker-compose.yml and
 *     docker-compose.quickstart.yml, a `${OTHER:-v}` inside the value read as
 *     its own fallback. A value that holds `${OTHER}` with no fallback, or `$`
 *     otherwise, gives nothing.
 * The values of .env.example and .env.quickstart do not count: an example file
 * is not what runs when a setting is unset. Neither does any other file.
 *
 * A setting for which these sources hold no fallback is left out and counted,
 * never guessed.
 *
 * The comparison, after removing backticks, quotes and surrounding space:
 * equal text; or both booleans (true/false, yes/no, on/off) of one value; or
 * both numbers of one value; or both Go durations (`90s`, `5m`, `1h30m`) of one
 * length. A stated default equal to none of the fallbacks held for its setting
 * is a gap.
 *
 * KNOWN_GAPS lists today's gaps by file, setting and both values: a gap not
 * listed is a failure, and so is a listed entry that is no longer a gap. The
 * Markdown, code and compose files are not mended here.
 *
 * The other tests export nothing (and importing a test file would run its
 * tests a second time), so the walk is repeated here.
 */

interface Gap {
  /** The Markdown file whose table states the default. */
  file: string;
  setting: string;
  /** The default the document states, as normalised. */
  stated: string;
  /** The fallbacks the tree holds, as normalised, sorted and joined with ` | `. */
  held: string;
}

/**
 * Today every default the tables state that the tree holds a fallback for is
 * one of those fallbacks, so the list is empty. Of the rows read, those left
 * out are counted in `result`: no value stated (`none`, `unset`), a cell of
 * prose, or a setting with no fallback in the sources above
 * (OTEL_SERVICE_NAME, read by the OpenTelemetry SDK; AIM_URL of the A2A demo).
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');

// The walk.

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv|vendor)\//;

function gitFiles(args: string[]): string[] {
  return execFileSync('git', ['ls-files', '-z', ...args], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
}

/** The tracked Markdown files this test reads. */
function documentsAmong(paths: readonly string[]): string[] {
  return paths
    .filter(
      (p) => /\.(md|markdown|mdx)$/i.test(p) && !LEFT_OUT_DIR.test(p) && posix.basename(p) !== 'CHANGELOG.md',
    )
    .sort();
}

function readText(file: string): string | null {
  const p = join(REPO_ROOT, file);
  try {
    if (statSync(p).size > 2_000_000) return null;
    const text = readFileSync(p, 'utf8');
    return text.includes('\0') ? null : text;
  } catch {
    return null;
  }
}

// The Markdown reader.

const SETTING = /^[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+$/;

/** A table row's cells; a `|` inside a code span or escaped does not split. */
function cellsOf(line: string): string[] {
  let body = line.trim();
  if (body.startsWith('|')) body = body.slice(1);
  if (body.endsWith('|') && !body.endsWith('\\|')) body = body.slice(0, -1);
  const cells: string[] = [];
  let cell = '';
  let tick = 0;
  for (let i = 0; i < body.length; i++) {
    const c = body[i];
    if (c === '\\' && body[i + 1] === '|') {
      cell += '|';
      i++;
    } else if (c === '`') {
      let run = 1;
      while (body[i + run] === '`') run++;
      if (tick === 0) tick = run;
      else if (tick === run) tick = 0;
      cell += '`'.repeat(run);
      i += run - 1;
    } else if (c === '|' && tick === 0) {
      cells.push(cell.trim());
      cell = '';
    } else {
      cell += c;
    }
  }
  cells.push(cell.trim());
  return cells;
}

const isSeparator = (line: string) => /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$/.test(line);
const stripEmphasis = (s: string) => s.replace(/^[*_]+|[*_]+$/g, '').trim();

/** The settings a cell holds when it holds nothing but setting names, else []. */
function settingsOfCell(cell: string): string[] {
  const parts = cell
    .split(/\s*(?:,|\/|\band\b|\bor\b)\s*/)
    .map((p) => p.trim())
    .filter((p) => p.length > 0);
  if (parts.length === 0) return [];
  const names: string[] = [];
  for (const p of parts) {
    const m = /^`([^`]+)`$/.exec(p);
    const n = stripEmphasis(m ? m[1] : p);
    if (!SETTING.test(n)) return [];
    names.push(n);
  }
  return names;
}

interface Row {
  file: string;
  line: number;
  settings: string[];
  /** The Default cell as written. */
  cell: string;
}

/** The rows of tables with a Default column that name a setting. */
function tableRows(file: string, text: string): Row[] {
  const rows: Row[] = [];
  const lines = text.split(/\r?\n/);
  let fence: string | null = null;
  let defaultCol = -1;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const f = /^\s*(```+|~~~+)/.exec(line);
    if (f) {
      if (fence === null) fence = f[1][0];
      else if (f[1][0] === fence) fence = null;
      defaultCol = -1;
      continue;
    }
    if (fence !== null) continue;
    if (!/^\s*\|/.test(line)) {
      defaultCol = -1;
      continue;
    }
    if (i + 1 < lines.length && isSeparator(lines[i + 1]) && !isSeparator(line)) {
      // A header row.
      defaultCol = cellsOf(line).findIndex((c) => stripEmphasis(c).toLowerCase() === 'default');
      i++;
      continue;
    }
    if (defaultCol < 0) continue;
    const cells = cellsOf(line);
    if (defaultCol >= cells.length) continue;
    for (let c = 0; c < cells.length; c++) {
      if (c === defaultCol) continue;
      const settings = settingsOfCell(cells[c]);
      if (settings.length > 0) {
        rows.push({ file, line: i + 1, settings, cell: cells[defaultCol] });
        break;
      }
    }
  }
  return rows;
}

type Stated = { kind: 'value'; value: string } | { kind: 'no-value' } | { kind: 'prose' };

/** Backticks, quotes and surrounding space removed. */
function normalise(value: string): string {
  let v = value.trim();
  for (;;) {
    const m = /^(`+|"|')([\s\S]*)\1$/.exec(v);
    if (!m) break;
    v = m[2].trim();
  }
  return v;
}

/** What a Default cell states. */
function statedDefault(cell: string): Stated {
  const plain = stripEmphasis(cell.trim());
  const words = plain.replace(/[`"']/g, '').trim().toLowerCase();
  if (words === '' || /^[-–—]+$/.test(words) || /^(none|required|unset)\b/.test(words)) return { kind: 'no-value' };
  if (/^`[^`]*`$/.test(plain) || /^"[^"]*"$/.test(plain) || /^'[^']*'$/.test(plain) || !/\s/.test(plain)) {
    const value = normalise(plain);
    return value === '' ? { kind: 'no-value' } : { kind: 'value', value };
  }
  return { kind: 'prose' };
}

// The comparison.

const BOOLEAN: Record<string, boolean> = { true: true, yes: true, on: true, false: false, no: false, off: false };
const NUMBER = /^[+-]?(\d+(\.\d*)?|\.\d+)$/;
const DURATION = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;
const UNIT_NS: Record<string, number> = { ns: 1, us: 1e3, 'µs': 1e3, ms: 1e6, s: 1e9, m: 60e9, h: 3600e9 };

/** A Go duration's length in nanoseconds, or null for any other text. */
function durationNs(text: string): number | null {
  if (!DURATION.test(text)) return null;
  let ns = 0;
  for (const m of text.matchAll(/(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g)) ns += Number(m[1]) * UNIT_NS[m[2]];
  return ns;
}

/** True when a stated default and a held fallback are one value. */
function sameValue(stated: string, held: string): boolean {
  const a = normalise(stated);
  const b = normalise(held);
  if (a === b) return true;
  const ba = BOOLEAN[a.toLowerCase()];
  const bb = BOOLEAN[b.toLowerCase()];
  if (ba !== undefined && bb !== undefined) return ba === bb;
  if (NUMBER.test(a) && NUMBER.test(b)) return Number(a) === Number(b);
  const da = durationNs(a);
  const db = durationNs(b);
  if (da !== null && db !== null) return da === db;
  return false;
}

// The Go reader.

/** A Go file's text with comments blanked, strings left as they are. */
function withoutComments(src: string): string {
  let out = '';
  for (let i = 0; i < src.length; ) {
    const c = src[i];
    if (c === '"' || c === '`' || c === "'") {
      let j = i + 1;
      while (j < src.length && src[j] !== c) {
        if (c !== '`' && src[j] === '\\') j++;
        if (c !== '`' && src[j] === '\n') break;
        j++;
      }
      out += src.slice(i, j + 1);
      i = j + 1;
    } else if (c === '/' && src[i + 1] === '/') {
      const end = src.indexOf('\n', i);
      i = end < 0 ? src.length : end;
    } else if (c === '/' && src[i + 1] === '*') {
      const end = src.indexOf('*/', i + 2);
      i = end < 0 ? src.length : end + 2;
    } else {
      out += c;
      i++;
    }
  }
  return out;
}

/** The parameter names of a Go parameter list, with their types (grouped names share the next type). */
function goParams(list: string): { name: string; type: string }[] {
  const parts = list.split(',').map((p) => p.trim()).filter((p) => p.length > 0);
  const out: { name: string; type: string }[] = [];
  let type = '';
  for (let k = parts.length - 1; k >= 0; k--) {
    const m = /^(\w+)(?:\s+(.+))?$/.exec(parts[k]);
    if (!m) return [];
    if (m[2]) type = m[2].trim();
    if (!type) return [];
    out.unshift({ name: m[1], type });
  }
  return out;
}

type Helper = { kind: 'fallback' } | { kind: 'flag' };

const ENV_READ = '(?:os\\.Getenv|os\\.LookupEnv|getenv|lookupEnv|Getenv|LookupEnv)';

/** name -> helper, for the helpers a package's source defines. */
function helpersOf(src: string): Map<string, Helper> {
  const helpers = new Map<string, Helper>();
  for (const m of src.matchAll(/^func (\w+)\(([^)]*)\)\s*([\w.]+)\s*\{\n([\s\S]*?)^\}/gm)) {
    const [, name, list, , body] = m;
    const params = goParams(list);
    if (params.length !== 2 || params[0].type !== 'string') continue;
    const [key, second] = params;
    if (!new RegExp(`${ENV_READ}\\(\\s*${key.name}\\s*\\)`).test(body)) continue;
    if (new RegExp(`^\\s*return\\s+${second.name}\\s*$`, 'm').test(body)) {
      helpers.set(name, { kind: 'fallback' });
    } else if (
      second.type === 'string' &&
      new RegExp(`^\\s*return\\s+${ENV_READ}\\(\\s*${key.name}\\s*\\)\\s*==\\s*${second.name}\\s*$`, 'm').test(body)
    ) {
      helpers.set(name, { kind: 'flag' });
    }
  }
  return helpers;
}

const GO_UNIT: Record<string, number> = {
  Nanosecond: 1, Microsecond: 1e3, Millisecond: 1e6, Second: 1e9, Minute: 60e9, Hour: 3600e9,
};

/** A duration's length written as a Go duration, its largest whole unit. */
function formatNs(ns: number): string {
  for (const [unit, size] of [['h', 3600e9], ['m', 60e9], ['s', 1e9], ['ms', 1e6], ['us', 1e3]] as const) {
    if (ns % size === 0 && ns !== 0) return `${ns / size}${unit}`;
  }
  return `${ns}ns`;
}

/** The value of a Go literal argument, or null when it is not one this test reads with certainty. */
function goLiteral(arg: string, consts: Map<string, string>): string | null {
  const a = arg.trim();
  if (/^"(?:[^"\\\n]|\\.)*"$/.test(a)) {
    try {
      return JSON.parse(a) as string;
    } catch {
      return null;
    }
  }
  if (/^`[^`]*`$/.test(a)) return a.slice(1, -1);
  if (/^-?\d+$/.test(a)) return a;
  if (a === 'true' || a === 'false') return a;
  const d = /^(?:(\d+)\s*\*\s*)?time\.(\w+)$/.exec(a);
  if (d && GO_UNIT[d[2]] !== undefined) return formatNs(Number(d[1] ?? '1') * GO_UNIT[d[2]]);
  if (/^\w+$/.test(a) && consts.has(a)) return consts.get(a)!;
  return null;
}

/** The string constants a package's source declares. */
function constsOf(src: string): Map<string, string> {
  const consts = new Map<string, string>();
  const decls: string[] = [];
  for (const m of src.matchAll(/^const\s*\(([\s\S]*?)^\)/gm)) decls.push(m[1]);
  for (const m of src.matchAll(/^const\s+([^(\n][^\n]*)$/gm)) decls.push(m[1]);
  for (const d of decls) {
    for (const m of d.matchAll(/^\s*(\w+)(?:\s+string)?\s*=\s*("(?:[^"\\\n]|\\.)*")\s*$/gm)) {
      try {
        consts.set(m[1], JSON.parse(m[2]) as string);
      } catch {
        // not read with certainty
      }
    }
  }
  return consts;
}

/** setting -> fallbacks, from one package's sources. */
function goFallbacks(sources: readonly string[], into: Map<string, Set<string>>): void {
  const src = sources.map(withoutComments).join('\n');
  const helpers = helpersOf(src);
  if (helpers.size === 0) return;
  const consts = constsOf(src);
  const names = [...helpers.keys()].join('|');
  const call = new RegExp(`(?<![\\w.])(${names})\\(\\s*"([A-Z][A-Z0-9_]*)"\\s*,\\s*([^()\\n]*?(?:\\([^()\\n]*\\))?[^()\\n]*?)\\s*\\)`, 'g');
  for (const m of src.matchAll(call)) {
    const helper = helpers.get(m[1])!;
    const value = helper.kind === 'flag' ? 'false' : goLiteral(m[3], consts);
    if (value === null) continue;
    add(into, m[2], value);
  }
}

// The compose reader.

/** The text of a `${...}` form starting at `start` (which holds `$`), and the index after it, or null. */
function braced(text: string, start: number): { inner: string; end: number } | null {
  if (text[start] !== '$' || text[start + 1] !== '{') return null;
  let depth = 0;
  for (let i = start + 1; i < text.length; i++) {
    if (text[i] === '{') depth++;
    else if (text[i] === '}' && --depth === 0) return { inner: text.slice(start + 2, i), end: i + 1 };
    else if (text[i] === '\n') return null;
  }
  return null;
}

/** A compose value with each `${X:-v}` read as its fallback; null when it holds any other `$`. */
function resolveCompose(value: string): string | null {
  let out = '';
  for (let i = 0; i < value.length; ) {
    if (value[i] !== '$') {
      out += value[i++];
      continue;
    }
    const b = braced(value, i);
    const m = b && /^[A-Za-z_][A-Za-z0-9_]*:-([\s\S]*)$/.exec(b.inner);
    if (!b || !m) return null;
    const inner = resolveCompose(m[1]);
    if (inner === null) return null;
    out += inner;
    i = b.end;
  }
  return out;
}

/** setting -> fallbacks, from a compose file's `${NAME:-value}` forms. */
function composeFallbacks(text: string, into: Map<string, Set<string>>): void {
  for (let i = text.indexOf('${'); i >= 0; i = text.indexOf('${', i + 2)) {
    if (text[i - 1] === '$') continue;
    const b = braced(text, i);
    const m = b && /^([A-Z][A-Z0-9_]*):-([\s\S]*)$/.exec(b.inner);
    if (!m) continue;
    const value = resolveCompose(m[2]);
    if (value !== null) add(into, m[1], value);
  }
}

function add(into: Map<string, Set<string>>, name: string, value: string): void {
  if (!into.has(name)) into.set(name, new Set());
  into.get(name)!.add(value);
}

// The checker.

interface Result {
  rows: number;
  compared: number;
  noValue: number;
  prose: number;
  noFallback: number;
  gaps: Gap[];
}

function check(rows: readonly Row[], held: Map<string, Set<string>>): Result {
  const r: Result = { rows: rows.length, compared: 0, noValue: 0, prose: 0, noFallback: 0, gaps: [] };
  for (const row of rows) {
    const stated = statedDefault(row.cell);
    if (stated.kind === 'no-value') {
      r.noValue++;
      continue;
    }
    if (stated.kind === 'prose') {
      r.prose++;
      continue;
    }
    for (const setting of row.settings) {
      const values = held.get(setting);
      if (!values || values.size === 0) {
        r.noFallback++;
        continue;
      }
      r.compared++;
      if ([...values].some((v) => sameValue(stated.value, v))) continue;
      r.gaps.push({
        file: row.file,
        setting,
        stated: stated.value,
        held: [...values].map(normalise).sort().join(' | '),
      });
    }
  }
  return r;
}

/** The gaps of `gaps` that `known` does not list. */
function unlisted(gaps: readonly Gap[], known: readonly Gap[]): string[] {
  const listed = new Set(known.map(key));
  return gaps.map(key).filter((k) => !listed.has(k));
}

/** The entries of `known` that are no longer among `gaps`. */
function stale(gaps: readonly Gap[], known: readonly Gap[]): string[] {
  const current = new Set(gaps.map(key));
  return known.map(key).filter((k) => !current.has(k));
}

const key = (g: Gap) => `${g.file} ${g.setting}: states ${JSON.stringify(g.stated)}, holds ${JSON.stringify(g.held)}`;

// Today's tree.

const tracked = gitFiles(['--cached']).filter((f) => existsSync(join(REPO_ROOT, f)));
const documents = documentsAmong(tracked);
const rows = documents.flatMap((f) => {
  const t = readText(f);
  return t ? tableRows(f, t) : [];
});

const held = new Map<string, Set<string>>();
const goByPackage = new Map<string, string[]>();
for (const f of tracked) {
  if (!f.startsWith('apps/backend/') || !f.endsWith('.go') || f.endsWith('_test.go') || LEFT_OUT_DIR.test(f)) continue;
  const t = readText(f);
  if (!t) continue;
  const dir = posix.dirname(f);
  if (!goByPackage.has(dir)) goByPackage.set(dir, []);
  goByPackage.get(dir)!.push(t);
}
for (const sources of goByPackage.values()) goFallbacks(sources, held);
const COMPOSE_FILES = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
for (const f of COMPOSE_FILES) {
  const t = readText(f);
  if (t) composeFallbacks(t, held);
}

const result = check(rows, held);

describe('defaults the Markdown tables state for settings', () => {
  it('finds table rows and compares defaults', () => {
    expect(documents).toContain('docs/DEPLOYMENT.md');
    expect(result.rows, 'no table row with a Default column names a setting').toBeGreaterThan(0);
    expect(result.compared, 'no stated default was compared').toBeGreaterThan(0);
    expect(result.rows).toBe(
      result.noValue + result.prose + rows.filter((r) => statedDefault(r.cell).kind === 'value').length,
    );
  });

  it('reads the fallbacks of the backend and the compose files', () => {
    expect([...(held.get('SMTP_PORT') ?? [])]).toContain('587');
    expect([...(held.get('AIM_BACKEND_PORT') ?? [])]).toContain('8080');
    // getEnvFlag compares against its word: unset, these are false, never the word.
    for (const flag of ['REDIS_USE_TLS', 'PAM_ENABLED', 'REGISTRY_BRIDGE_ENABLED', 'POSTGRES_SCOPE_CENSUS']) {
      expect([...(held.get(flag) ?? [])], flag).toEqual(['false']);
    }
    expect([...(held.get('POSTGRES_CONN_MAX_LIFETIME') ?? [])]).toEqual(['5m']);
    expect([...(held.get('METRICS_LISTEN_ADDR') ?? [])]).toEqual(['127.0.0.1:9464']);
    expect([...(held.get('FRONTEND_URL') ?? [])]).toContain('http://localhost:3000');
  });

  it('catches a wrong default and passes a right one', () => {
    const doc = [
      '| Variable | Default | Meaning |',
      '| --- | --- | --- |',
      '| `RIGHT_PORT` | `587` | a number |',
      '| `WRONG_PORT` | `25` | a number |',
      '| `RIGHT_FLAG` | `False` | a boolean |',
      '| `WRONG_FLAG` | `true` | a boolean |',
      '| `RIGHT_TTL`, `OTHER_TTL` | `120m` | durations |',
      '| `EMPTY_X` | none, required | no value |',
      '| `DASH_X` | - | no value |',
      '| `PROSE_X` | the seed password | prose |',
      '| `UNHELD_X` | `1` | nothing holds it |',
      '',
      '| Variable | Value |',
      '| --- | --- |',
      '| `NOT_A_DEFAULT_X` | `9` |',
    ].join('\n');
    const found = tableRows('x.md', doc);
    expect(found.map((r) => r.settings.join(','))).toEqual([
      'RIGHT_PORT', 'WRONG_PORT', 'RIGHT_FLAG', 'WRONG_FLAG', 'RIGHT_TTL,OTHER_TTL', 'EMPTY_X', 'DASH_X', 'PROSE_X', 'UNHELD_X',
    ]);
    const fixture = new Map<string, Set<string>>();
    composeFallbacks('    - RIGHT_PORT=${RIGHT_PORT:-587}\n    - WRONG_PORT=${WRONG_PORT:-"587"}\n', fixture);
    goFallbacks(
      [
        [
          'package x',
          'func getEnv(key, fallback string) string {',
          '\tif v := os.Getenv(key); v != "" {',
          '\t\treturn v',
          '\t}',
          '\treturn fallback',
          '}',
          'func getEnvFlag(key, word string) bool {',
          '\treturn getenv(key) == word',
          '}',
          'func getEnvAsDuration(key string, d time.Duration) time.Duration {',
          '\tif os.Getenv(key) == "" {',
          '\t\treturn d',
          '\t}',
          '\treturn 0',
          '}',
          'var a = getEnvFlag("RIGHT_FLAG", "true")',
          'var b = getEnvFlag("WRONG_FLAG", "on")',
          'var c = getEnvAsDuration("RIGHT_TTL", 2*time.Hour)',
          'var d = getEnv("OTHER_TTL", "7200s")',
          'var e = getEnv("EMPTY_X", "")',
        ].join('\n'),
      ],
      fixture,
    );
    expect([...fixture.get('RIGHT_FLAG')!]).toEqual(['false']);
    expect([...fixture.get('RIGHT_TTL')!]).toEqual(['2h']);
    const r = check(found, fixture);
    expect(r.gaps.map((g) => [g.setting, g.stated, g.held])).toEqual([
      ['WRONG_PORT', '25', '587'],
      ['WRONG_FLAG', 'true', 'false'],
    ]);
    expect(r).toMatchObject({ rows: 9, compared: 6, noValue: 2, prose: 1, noFallback: 1 });
  });

  it('normalises quotes, backticks, booleans, numbers and durations', () => {
    expect(sameValue('`"disable"`', 'disable')).toBe(true);
    expect(sameValue('Yes', 'true')).toBe(true);
    expect(sameValue('60', '60.0')).toBe(true);
    expect(sameValue('1h30m', '90m')).toBe(true);
    expect(sameValue('5m', '5')).toBe(false);
    expect(sameValue('Disable', 'disable')).toBe(false);
    expect(statedDefault('`localhost:4317` when unset').kind).toBe('prose');
    expect(statedDefault('**unset**').kind).toBe('no-value');
  });

  it('fails on an unlisted gap and on a listed entry that is no longer a gap', () => {
    const gap: Gap = { file: 'x.md', setting: 'WRONG_PORT', stated: '25', held: '587' };
    const fixed: Gap = { file: 'x.md', setting: 'OLD_PORT', stated: '25', held: '587' };
    expect(unlisted([gap], [])).toEqual([key(gap)]);
    expect(unlisted([gap], [gap])).toEqual([]);
    expect(stale([gap], [gap, fixed])).toEqual([key(fixed)]);
    expect(stale([], [{ ...gap, held: '25' }])).toHaveLength(1);
  });

  it('has no gap beyond KNOWN_GAPS', () => {
    expect(unlisted(result.gaps, KNOWN_GAPS), 'a stated default the tree does not hold: mend the Markdown or list it in KNOWN_GAPS').toEqual([]);
  });

  it('lists in KNOWN_GAPS only entries that are still gaps', () => {
    expect(stale(result.gaps, KNOWN_GAPS), 'no longer a gap: remove it from KNOWN_GAPS').toEqual([]);
  });
});
