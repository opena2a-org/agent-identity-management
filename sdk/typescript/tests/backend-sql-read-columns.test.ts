import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every column a SELECT or DELETE statement, or a RETURNING clause, in the
 * backend's own Go source names is a column the migrations create on that
 * table (and none drops or renames away).
 *
 * Read: the non-test .go files under apps/backend; every string literal (raw
 * or interpreted) that starts with SELECT ... FROM or DELETE FROM, and every
 * INSERT, UPDATE or DELETE literal with a RETURNING clause. A statement is read
 * only when it names exactly one table (optionally with an alias) and has no
 * join, subquery, CTE, UNION, formatting verb or concatenation. Then each
 * plainly named column is checked: the select list, the WHERE conditions of the
 * form `column <operator>`, ORDER BY and GROUP BY items, and RETURNING items.
 * Expressions, function calls, stars and aliases are not columns and are not
 * checked. Everything else is counted as not read and the count is printed.
 * The test only reads files.
 *
 * KNOWN_GAPS lists the columns the migrations do not create. A new gap fails
 * the test, and so does an entry that is no longer a gap.
 */

interface Gap {
  file: string;
  table: string;
  column: string;
}

// file (relative to the repository root), table, column - one line each.
const KNOWN_GAPS: Gap[] = [
  { file: 'apps/backend/internal/application/detection_service.go', table: 'sdk_installations', column: 'agent_id' },
  { file: 'apps/backend/internal/application/detection_service.go', table: 'sdk_installations', column: 'auto_detect_enabled' },
  { file: 'apps/backend/internal/application/detection_service.go', table: 'sdk_installations', column: 'last_heartbeat_at' },
  { file: 'apps/backend/internal/application/detection_service.go', table: 'sdk_installations', column: 'sdk_version' },
  { file: 'apps/backend/internal/application/fga_engine.go', table: 'agent_security_contexts', column: 'active_alerts' },
  { file: 'apps/backend/internal/application/fga_engine.go', table: 'agent_security_contexts', column: 'agent_id' },
  { file: 'apps/backend/internal/application/fga_engine.go', table: 'agent_security_contexts', column: 'drift_score' },
  { file: 'apps/backend/internal/application/fga_engine.go', table: 'agent_security_contexts', column: 'overall_risk' },
  { file: 'apps/backend/internal/application/fga_engine.go', table: 'agent_security_contexts', column: 'scan_verdict' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'capability_requests', column: 'organization_id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'affected_resources' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'assigned_to' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'created_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'description' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'incident_type' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'organization_id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'resolution_notes' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'resolved_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'resolved_by' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'severity' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'status' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'title' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'updated_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'anomalies_found' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'completed_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'organization_id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'scan_type' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'security_score' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'started_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'status' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'threats_found' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'vulnerabilities_found' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'created_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'description' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'is_blocked' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'organization_id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'resolved_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'severity' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'source' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'target_id' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'target_type' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'threat_type' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'title' },
];

const ROOT = resolve(__dirname, '..', '..', '..');
const BACKEND = join(ROOT, 'apps', 'backend');
const MIGRATIONS = join(BACKEND, 'migrations');

// ---------------------------------------------------------------------------
// SQL text: comments out, string contents out, dollar-quote delimiters out
// ---------------------------------------------------------------------------

/**
 * Comments become spaces (line breaks kept), a string literal becomes '', and a
 * dollar-quote delimiter is dropped so the statements of a DO block or function
 * body stay readable. Quoted identifiers are kept as written.
 */
function cleanSql(sql: string): string {
  let out = '';
  let i = 0;
  while (i < sql.length) {
    const c = sql[i];
    const n = sql[i + 1];
    if (c === '-' && n === '-') {
      while (i < sql.length && sql[i] !== '\n') i++;
      out += ' ';
    } else if (c === '/' && n === '*') {
      const end = sql.indexOf('*/', i + 2);
      const stop = end < 0 ? sql.length : end + 2;
      out += sql.slice(i, stop).replace(/[^\n]/g, ' ');
      i = stop;
    } else if (c === "'") {
      i++;
      while (i < sql.length) {
        if (sql[i] === "'" && sql[i + 1] === "'") i += 2;
        else if (sql[i] === "'") break;
        else i++;
      }
      i++;
      out += "''";
    } else if (c === '"') {
      const end = sql.indexOf('"', i + 1);
      const stop = end < 0 ? sql.length : end + 1;
      out += sql.slice(i, stop);
      i = stop;
    } else if (c === '$' && /^\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$/.test(sql.slice(i))) {
      const m = /^\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$/.exec(sql.slice(i)) as RegExpExecArray;
      out += ' ';
      i += m[0].length;
    } else {
      out += c;
      i++;
    }
  }
  return out;
}

const IDENT = '(?:"[^"]+"|[A-Za-z_][A-Za-z0-9_$]*)';
const QNAME = `${IDENT}(?:\\s*\\.\\s*${IDENT})?`;

function bareName(q: string): string {
  const parts = q.split('.').map((s) => s.trim());
  return identName(parts[parts.length - 1]);
}

function identName(raw: string): string {
  return raw.startsWith('"') ? raw.slice(1, -1) : raw.toLowerCase();
}

/** Index of the parenthesis that closes the one at `open`, or -1. */
function closeParen(s: string, open: number): number {
  let depth = 0;
  for (let i = open; i < s.length; i++) {
    if (s[i] === '(') depth++;
    else if (s[i] === ')' && --depth === 0) return i;
  }
  return -1;
}

/** Split on commas at parenthesis depth zero. */
function topLevelSplit(s: string, ch = ','): string[] {
  const out: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '(') depth++;
    else if (s[i] === ')') depth--;
    else if (s[i] === ch && depth === 0) {
      out.push(s.slice(start, i));
      start = i + 1;
    }
  }
  out.push(s.slice(start));
  return out;
}

// ---------------------------------------------------------------------------
// Migrations: the columns of every table after all files are applied
// ---------------------------------------------------------------------------

const NOT_A_COLUMN = new Set(['constraint', 'primary', 'unique', 'foreign', 'check', 'exclude', 'like']);

/** The column names of a CREATE TABLE body (the text between its parentheses). */
function createTableColumns(body: string): string[] {
  const cols: string[] = [];
  for (const item of topLevelSplit(body)) {
    const m = new RegExp(`^\\s*(${IDENT})`).exec(item);
    if (!m) continue;
    if (!m[1].startsWith('"') && NOT_A_COLUMN.has(m[1].toLowerCase())) continue;
    cols.push(identName(m[1]));
  }
  return cols;
}

interface Schema {
  tables: Map<string, Set<string>>;
  createdTables: number;
  columnEvents: number;
}

/** Apply the migrations in name order; within a file, statements in text order. */
function migrationSchema(files: { name: string; sql: string }[]): Schema {
  const tables = new Map<string, Set<string>>();
  let createdTables = 0;
  let columnEvents = 0;
  const create = new RegExp(`\\bCREATE\\s+(?:UNLOGGED\\s+)?TABLE\\s+(IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})\\s*\\(`, 'gi');
  const drop = new RegExp(`\\bDROP\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(${QNAME}(?:\\s*,\\s*${QNAME})*)`, 'gi');
  const alter = new RegExp(`\\bALTER\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(?:ONLY\\s+)?(${QNAME})\\s+([^;]*)`, 'gi');
  const sorted = [...files].filter((f) => !/\.down\.sql$/.test(f.name)).sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  for (const f of sorted) {
    const sql = cleanSql(f.sql);
    const events: { at: number; run: () => void }[] = [];
    let m: RegExpExecArray | null;
    while ((m = create.exec(sql))) {
      const ifNotExists = Boolean(m[1]);
      const name = bareName(m[2]);
      const open = m.index + m[0].length - 1;
      const close = closeParen(sql, open);
      const cols = createTableColumns(sql.slice(open + 1, close < 0 ? sql.length : close));
      events.push({
        at: m.index,
        run: () => {
          if (ifNotExists && tables.has(name)) return; // a no-op in PostgreSQL
          tables.set(name, new Set(cols));
          createdTables++;
        },
      });
    }
    while ((m = drop.exec(sql))) {
      const names = m[1].split(',').map(bareName);
      events.push({ at: m.index, run: () => names.forEach((n) => tables.delete(n)) });
    }
    while ((m = alter.exec(sql))) {
      const name = bareName(m[1]);
      const actions = topLevelSplit(m[2]);
      events.push({
        at: m.index,
        run: () => {
          let target = name;
          for (const action of actions) {
            const a = action.trim();
            const cols = tables.get(target);
            let x: RegExpExecArray | null;
            if ((x = new RegExp(`^RENAME\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const to = identName(x[1]);
              if (cols) {
                tables.delete(target);
                tables.set(to, cols);
              }
              target = to;
            } else if ((x = new RegExp(`^RENAME\\s+(?:COLUMN\\s+)?(${IDENT})\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              if (x[1].toLowerCase() === 'constraint' && !x[1].startsWith('"')) continue;
              if (cols && cols.delete(identName(x[1]))) cols.add(identName(x[2]));
              columnEvents++;
            } else if ((x = new RegExp(`^ADD\\s+(?:COLUMN\\s+)?(?:IF\\s+NOT\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[1].startsWith('"') && NOT_A_COLUMN.has(x[1].toLowerCase())) continue;
              cols?.add(identName(x[1]));
              columnEvents++;
            } else if ((x = new RegExp(`^DROP\\s+(?:COLUMN\\s+)?(?:IF\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[1].startsWith('"') && NOT_A_COLUMN.has(x[1].toLowerCase())) continue;
              cols?.delete(identName(x[1]));
              columnEvents++;
            }
          }
        },
      });
    }
    events.sort((a, b) => a.at - b.at).forEach((e) => e.run());
  }
  return { tables, createdTables, columnEvents };
}


function readMigrations(dir: string): { name: string; sql: string }[] {
  return readdirSync(dir)
    .filter((f) => f.endsWith('.sql'))
    .map((name) => ({ name, sql: readFileSync(join(dir, name), 'utf8') }));
}

function goFiles(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) {
      if (['vendor', 'node_modules', '.git', 'testdata'].includes(e.name)) continue;
      goFiles(join(dir, e.name), out);
    } else if (e.name.endsWith('.go') && !e.name.endsWith('_test.go')) {
      out.push(join(dir, e.name));
    }
  }
  return out;
}

interface Literal {
  text: string;
  /** The next non-space characters of the source after the literal. */
  after: string;
}

/** String literals of Go source (comments skipped, rune literals skipped). */
function goLiterals(src: string): Literal[] {
  const out: Literal[] = [];
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '/' && src[i + 1] === '/') {
      while (i < src.length && src[i] !== '\n') i++;
    } else if (c === '/' && src[i + 1] === '*') {
      const e = src.indexOf('*/', i + 2);
      i = e < 0 ? src.length : e + 2;
    } else if (c === "'") {
      i++;
      while (i < src.length && src[i] !== "'") i += src[i] === '\\' ? 2 : 1;
      i++;
    } else if (c === '`' || c === '"') {
      let j = i + 1;
      let text = '';
      if (c === '`') {
        const e = src.indexOf('`', j);
        j = e < 0 ? src.length : e;
        text = src.slice(i + 1, j);
      } else {
        while (j < src.length && src[j] !== '"' && src[j] !== '\n') {
          if (src[j] === '\\') {
            const n = src[j + 1];
            text += n === 'n' ? '\n' : n === 't' ? '\t' : n;
            j += 2;
          } else text += src[j++];
        }
      }
      i = j + 1;
      out.push({ text, after: src.slice(i, i + 40).replace(/^\s+/, '') });
    } else i++;
  }
  return out;
}

// ---------------------------------------------------------------------------
// Reading one statement
// ---------------------------------------------------------------------------

interface Ref {
  table: string;
  column: string;
}

interface Analysis {
  read: boolean;
  refs: Ref[];
}

const WORDS = new Set(
  ('true false null not exists any all case when then else end and or in is like ilike between select from where ' +
    'current_timestamp current_date current_time default distinct asc desc').split(' '),
);
const NOT_ALIAS = new Set(
  ('where join left right inner outer full cross natural on using group order limit offset having returning set ' +
    'values for union except intersect window lateral').split(' '),
);

const isWord = (raw: string) => !raw.startsWith('"') && WORDS.has(raw.toLowerCase());

/** The text from `from` up to the first of `enders` (outside nothing: statements with subqueries are not read). */
function section(t: string, start: RegExp, enders: RegExp): string | null {
  const m = start.exec(t);
  if (!m) return null;
  const rest = t.slice(m.index + m[0].length);
  const e = enders.exec(rest);
  return e ? rest.slice(0, e.index) : rest;
}

/** Plain column items of a select or RETURNING list: `[q.]column [[AS] alias]`. */
function listColumns(list: string, ok: (q: string | null) => boolean, bad: { v: boolean }, aliases: Set<string>): string[] {
  const cols: string[] = [];
  const item = new RegExp(`^(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})(?:\\s+(?:AS\\s+)?(${IDENT}))?$`, 'i');
  for (let raw of topLevelSplit(list)) {
    raw = raw.trim().replace(/^DISTINCT\s+/i, '');
    const asAlias = /\bAS\s+([A-Za-z_][A-Za-z0-9_]*)\s*$/i.exec(raw);
    if (asAlias) aliases.add(asAlias[1].toLowerCase());
    const m = item.exec(raw);
    if (!m || isWord(m[2])) continue;
    if (m[3] && isWord(m[3])) continue;
    if (!ok(m[1] ?? null)) {
      bad.v = true;
      continue;
    }
    cols.push(identName(m[2]));
    if (m[3]) aliases.add(identName(m[3]));
  }
  return cols;
}

/** Check one SQL text. Returns what it names, or read:false when it cannot be read with confidence. */
function analyze(text: string): Analysis | null {
  const t = cleanSql(text).replace(/\s+/g, ' ').trim();
  const head = /^(SELECT|DELETE\s+FROM|INSERT\s+INTO|UPDATE)\b/i.exec(t);
  if (!head) return null;
  const kind = head[1].split(/\s/)[0].toUpperCase();
  const hasReturning = /\bRETURNING\b/i.test(t);
  if (kind === 'SELECT' && !/\bFROM\b/i.test(t)) return null;
  if ((kind === 'INSERT' || kind === 'UPDATE') && !hasReturning) return null;
  const unread: Analysis = { read: false, refs: [] };
  if (/%[-+# 0-9.]*[A-Za-z]/.test(t) || /\{\{/.test(t)) return unread;
  if (/\b(WITH|UNION|JOIN|USING|LATERAL|INTERSECT|EXCEPT)\b/i.test(t)) return unread;
  const selects = t.match(/\bSELECT\b/gi) ?? [];
  if (selects.length > (kind === 'SELECT' ? 1 : 0)) return unread;
  const tableRe =
    kind === 'SELECT'
      ? /\bFROM\s+(?:ONLY\s+)?(\S+)(?:\s+(?:AS\s+)?(\S+))?/i
      : kind === 'DELETE'
        ? /^DELETE\s+FROM\s+(?:ONLY\s+)?(\S+)(?:\s+(?:AS\s+)?(\S+))?/i
        : kind === 'INSERT'
          ? /^INSERT\s+INTO\s+(\S+)()/i
          : /^UPDATE\s+(?:ONLY\s+)?(\S+)(?:\s+(?:AS\s+)?(\S+))?/i;
  const tm = tableRe.exec(t);
  if (!tm) return unread;
  let q = tm[1];
  const paren = q.indexOf('(');
  if (paren >= 0) q = q.slice(0, paren);
  if (!new RegExp(`^${QNAME}$`).test(q) || tm[1].endsWith(',') || /^[,(]/.test(tm[2] ?? '')) return unread;
  // system catalogs, and the version table the migration tool itself creates
  if (/^(pg_catalog|information_schema)\./i.test(q) || /^(pg_|schema_migrations$)/i.test(bareName(q))) return unread;
  const table = bareName(q);
  let alias: string | null = null;
  if (tm[2] && !tm[1].includes('(')) {
    if (new RegExp(`^${IDENT}$`).test(tm[2]) && !NOT_ALIAS.has(tm[2].toLowerCase())) alias = identName(tm[2]);
    else if (kind !== 'INSERT' && !NOT_ALIAS.has(tm[2].toLowerCase()) && !/^(SET|VALUES)$/i.test(tm[2])) return unread;
  }
  // a comma right after the table or alias means a second table
  const afterTable = t.slice(t.search(tableRe) + (tableRe.exec(t) as RegExpExecArray)[0].length);
  if (kind !== 'INSERT' && /^\s*,/.test(afterTable)) return unread;
  const bad = { v: false };
  const okQual = (qq: string | null) => qq === null || identName(qq) === table || identName(qq) === alias;
  const columns: string[] = [];
  const aliases = new Set<string>();
  if (kind === 'SELECT') {
    const list = section(t, /^SELECT\s+/i, /\bFROM\b/i) as string;
    columns.push(...listColumns(list, okQual, bad, aliases));
  }
  if (kind === 'SELECT' || kind === 'DELETE' || kind === 'UPDATE') {
    const where = section(t, /\bWHERE\b/i, /\b(ORDER\s+BY|GROUP\s+BY|LIMIT|OFFSET|RETURNING|FOR\s+UPDATE|HAVING)\b/i);
    if (where !== null) {
      const cond = new RegExp(
        `(?:^|\\bAND\\b|\\bOR\\b|\\bNOT\\b|\\()\\s*(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})\\s*(?:=(?!>)|<>|!=|<=|>=|<|>|\\bIS\\b|\\bIN\\b|\\bLIKE\\b|\\bILIKE\\b|\\bBETWEEN\\b|\\bNOT\\b)`,
        'gi',
      );
      let m: RegExpExecArray | null;
      while ((m = cond.exec(where))) {
        if (isWord(m[2])) continue;
        if (!okQual(m[1] ?? null)) {
          bad.v = true;
          continue;
        }
        columns.push(identName(m[2]));
      }
    }
  }
  if (kind === 'SELECT') {
    for (const [start, ender] of [
      [/\bGROUP\s+BY\b/i, /\b(ORDER\s+BY|HAVING|LIMIT|OFFSET|FOR\s+UPDATE)\b/i],
      [/\bORDER\s+BY\b/i, /\b(LIMIT|OFFSET|FOR\s+UPDATE)\b/i],
    ] as [RegExp, RegExp][]) {
      const sec = section(t, start, ender);
      if (sec === null) continue;
      const item = new RegExp(`^(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})(?:\\s+(?:ASC|DESC))?(?:\\s+NULLS\\s+(?:FIRST|LAST))?$`, 'i');
      for (const raw of topLevelSplit(sec)) {
        const m = item.exec(raw.trim());
        if (!m || isWord(m[2])) continue;
        if (aliases.has(identName(m[2])) && !m[1]) continue;
        if (!okQual(m[1] ?? null)) {
          bad.v = true;
          continue;
        }
        columns.push(identName(m[2]));
      }
    }
  }
  if (hasReturning) {
    const list = section(t, /\bRETURNING\b/i, /(?!)/) as string;
    columns.push(...listColumns(list, okQual, bad, new Set()));
  }
  if (bad.v) return unread;
  return { read: true, refs: [...new Set(columns)].map((column) => ({ table, column })) };
}

/** Gaps (table or column the schema lacks) of one analysed statement. */
function gapsOf(a: Analysis, schema: Schema): Ref[] {
  const cols = schema.tables.get(a.refs[0]?.table ?? '');
  return a.refs.filter((r) => !cols || !cols.has(r.column));
}

interface Found {
  read: number;
  columns: number;
  unread: { file: string; sql: string }[];
  gaps: Gap[];
}

function scan(schema: Schema): Found {
  const found: Found = { read: 0, columns: 0, unread: [], gaps: [] };
  for (const path of goFiles(BACKEND)) {
    const file = relative(ROOT, path).split(sep).join('/');
    for (const lit of goLiterals(readFileSync(path, 'utf8'))) {
      const a = analyze(lit.text);
      if (!a) continue;
      if (!a.read || /^[+]/.test(lit.after)) {
        found.unread.push({ file, sql: lit.text.trim().slice(0, 60) });
        continue;
      }
      found.read++;
      found.columns += a.refs.length;
      for (const r of gapsOf(a, schema)) found.gaps.push({ file, table: r.table, column: r.column });
    }
  }
  return found;
}

const keyOf = (g: Gap) => `${g.file} ${g.table} ${g.column}`;

describe('backend SELECT, DELETE and RETURNING columns are columns the migrations create', () => {
  const schema = migrationSchema(readMigrations(MIGRATIONS));
  const found = scan(schema);
  const gaps = new Map(found.gaps.map((g) => [keyOf(g), g]));

  it('reads migrations and statements', () => {
    expect(schema.tables.size).toBeGreaterThan(0);
    expect(found.read).toBeGreaterThan(0);
    expect(found.columns).toBeGreaterThan(0);
    console.log(
      `statements checked: ${found.read} (${found.columns} column names); not readable statically: ${found.unread.length}`,
    );
  });

  it('every named column exists on its table, apart from the listed gaps', () => {
    const known = new Set(KNOWN_GAPS.map(keyOf));
    const fresh = [...gaps.keys()].filter((k) => !known.has(k)).sort();
    expect(fresh, `a statement names a column no migration creates:\n${fresh.join('\n')}`).toEqual([]);
  });

  it('every listed gap is still a gap', () => {
    const stale = KNOWN_GAPS.map(keyOf).filter((k) => !gaps.has(k));
    expect(stale, `listed but no longer a gap:\n${stale.join('\n')}`).toEqual([]);
  });

  it('the gap list has no duplicates', () => {
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
  });

  it('catches a wrong column on a small in-memory example', () => {
    const mini = migrationSchema([
      { name: '001.sql', sql: 'CREATE TABLE widgets (id uuid PRIMARY KEY, name text, size int);' },
      { name: '002.sql', sql: 'ALTER TABLE widgets ADD COLUMN color text; ALTER TABLE widgets DROP COLUMN size;' },
    ]);
    const check = (sql: string) => {
      const a = analyze(sql) as Analysis;
      return a.read ? gapsOf(a, mini).map((r) => r.column) : 'unread';
    };
    expect(check('SELECT id, name, color FROM widgets WHERE id = $1 ORDER BY name DESC')).toEqual([]);
    expect(check('SELECT id, colour FROM widgets')).toEqual(['colour']);
    expect(check('SELECT id FROM widgets w WHERE w.size > 3')).toEqual(['size']);
    expect(check('SELECT id FROM widgets ORDER BY weight')).toEqual(['weight']);
    expect(check('DELETE FROM widgets WHERE owner_id = $1')).toEqual(['owner_id']);
    expect(check('INSERT INTO widgets (name) VALUES ($1) RETURNING id, created_at')).toEqual(['created_at']);
    expect(check('SELECT id FROM gadgets WHERE id = $1')).toEqual(['id']);
    expect(check('SELECT COUNT(*) AS n, LOWER(name) FROM widgets')).toEqual([]);
    expect(check('SELECT a.id FROM widgets a JOIN widgets b ON a.id = b.id')).toBe('unread');
    expect(check('SELECT id FROM widgets WHERE id IN (SELECT id FROM widgets)')).toBe('unread');
    expect(check('SELECT id FROM %s')).toBe('unread');
  });
});
