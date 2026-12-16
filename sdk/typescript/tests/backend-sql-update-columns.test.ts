import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every column an UPDATE statement in the backend's own Go source sets is a
 * column the migrations create on that table (and none drops or renames away).
 *
 * Read: the non-test .go files under apps/backend; every string literal (raw
 * or interpreted) that starts with UPDATE <table> [AS alias] SET is a
 * statement. Its SET clause is split at top level commas; each item must read
 * `column = value`. A statement whose table or column names are not plain
 * identifiers (formatting verbs, a query builder, a literal that continues in
 * a concatenation inside the SET list) is not checked; it is counted and the
 * count is printed. The test only reads files.
 *
 * KNOWN_GAPS lists the UPDATE columns the migrations do not create. A new gap
 * fails the test, and so does an entry that is no longer a gap.
 */

interface Gap {
  file: string;
  table: string;
  column: string;
}

// file (relative to the repository root), table, column - one line each.
const KNOWN_GAPS: Gap[] = [
  { file: 'apps/backend/internal/application/detection_service.go', table: 'sdk_installations', column: 'last_heartbeat_at' },
  { file: 'apps/backend/internal/application/detection_service.go', table: 'sdk_installations', column: 'updated_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'resolution_notes' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'resolved_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'resolved_by' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'status' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_incidents', column: 'updated_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'anomalies_found' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'completed_at' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'security_score' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'status' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'threats_found' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_scans', column: 'vulnerabilities_found' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'is_blocked' },
  { file: 'apps/backend/internal/infrastructure/repository/security_repository.go', table: 'security_threats', column: 'resolved_at' },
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

interface Update {
  file: string;
  table: string;
  columns: string[];
}

interface Read {
  updates: Update[];
  dynamic: { file: string; sql: string }[];
}

const SET_END = /\b(WHERE|FROM|RETURNING)\b/i;

function readUpdates(): Read {
  const updates: Update[] = [];
  const dynamic: Read['dynamic'] = [];
  const head = new RegExp(`^\\s*UPDATE\\s+(?:ONLY\\s+)?(\\S+)\\s+(?:(?:AS\\s+)?(?!SET\\b)${IDENT}\\s+)?SET\\b`, 'i');
  for (const path of goFiles(BACKEND)) {
    const file = relative(ROOT, path).split(sep).join('/');
    for (const lit of goLiterals(readFileSync(path, 'utf8'))) {
      if (!/^\s*UPDATE\s/i.test(lit.text)) continue;
      const m = head.exec(lit.text);
      const q = m ? m[1] : '';
      if (!m || !new RegExp(`^${QNAME}$`).test(q)) {
        // UPDATE of something unreadable (formatting verb, builder); a plain
        // English sentence starting with "update" has no SET and is not SQL.
        if (/\bSET\b/i.test(lit.text) || /%[sv]/.test(lit.text.split(/\s/).slice(0, 3).join(' '))) {
          dynamic.push({ file, sql: lit.text.trim().slice(0, 60) });
        }
        continue;
      }
      let rest = lit.text.slice(m[0].length);
      const end = SET_END.exec(rest);
      const continues = !end && /^[+,]/.test(lit.after);
      if (end) rest = rest.slice(0, end.index);
      const items = topLevelSplit(rest).map((s) => s.trim());
      const cols: string[] = [];
      let readable = !continues;
      for (const item of items) {
        if (item === '' && items.length === 1) {
          readable = false;
          continue;
        }
        const c = new RegExp(`^(${IDENT})\\s*=`).exec(item);
        if (c) cols.push(identName(c[1]));
        else readable = false;
      }
      if (!readable) {
        dynamic.push({ file, sql: lit.text.trim().slice(0, 60) });
        continue;
      }
      updates.push({ file, table: bareName(q), columns: cols });
    }
  }
  return { updates, dynamic };
}

const keyOf = (g: Gap) => `${g.file} ${g.table} ${g.column}`;

describe('backend UPDATE columns are columns the migrations create', () => {
  const schema = migrationSchema(readMigrations(MIGRATIONS));
  const { updates, dynamic } = readUpdates();
  const gaps = new Map<string, Gap>();
  let checked = 0;
  for (const u of updates) {
    const cols = schema.tables.get(u.table);
    for (const column of u.columns) {
      checked++;
      if (!cols || !cols.has(column)) gaps.set(keyOf({ file: u.file, table: u.table, column }), { file: u.file, table: u.table, column });
    }
  }

  it('reads migrations and UPDATE statements', () => {
    expect(schema.tables.size).toBeGreaterThan(0);
    expect(updates.length).toBeGreaterThan(0);
    expect(checked).toBeGreaterThan(0);
    console.log(
      `UPDATE statements checked: ${updates.length} (${checked} SET columns); not readable statically: ${dynamic.length}`,
    );
  });

  it('every SET column exists on its table, apart from the listed gaps', () => {
    const known = new Set(KNOWN_GAPS.map(keyOf));
    const fresh = [...gaps.keys()].filter((k) => !known.has(k)).sort();
    expect(fresh, `UPDATE sets a column no migration creates:\n${fresh.join('\n')}`).toEqual([]);
  });

  it('every listed gap is still a gap', () => {
    const stale = KNOWN_GAPS.map(keyOf).filter((k) => !gaps.has(k));
    expect(stale, `listed but no longer a gap:\n${stale.join('\n')}`).toEqual([]);
  });

  it('the gap list has no duplicates', () => {
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
  });
});
