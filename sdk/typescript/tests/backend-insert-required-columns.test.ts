import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every INSERT in the backend's own Go source names, in its column list, each
 * column its table requires: a column that is NOT NULL (or part of the primary
 * key), has no DEFAULT, and is not serial, identity or generated. PostgreSQL
 * refuses an INSERT that leaves such a column out ("null value in column ...
 * violates not-null constraint") on every call, and neither go build nor go
 * vet sees it.
 *
 * Read: the migrations under apps/backend/migrations, applied in name order;
 * within a file, statements in text order. CREATE TABLE gives each column its
 * NOT NULL, DEFAULT and serial / identity / generated state; a table-level or
 * added PRIMARY KEY makes its columns NOT NULL. ALTER TABLE ADD COLUMN, DROP
 * COLUMN, RENAME COLUMN, RENAME TO, ALTER COLUMN SET / DROP NOT NULL, SET /
 * DROP DEFAULT, ADD GENERATED and DROP IDENTITY / EXPRESSION, and DROP TABLE
 * are followed.
 *
 * Then the non-test .go files under apps/backend (not tests/, testdata/ or
 * migrations/): every INSERT INTO inside a Go string literal is a statement.
 * One with a plain table name and a column list that closes inside the
 * literal is judged; every required column of its table that the list leaves
 * out is a finding. A statement the test cannot judge (no column list, a table
 * or column formatted at run time, a list that continues in another literal,
 * a table no migration creates) is counted and printed, never passed; a floor
 * on the judged count keeps a reader that reads nothing from passing. The test
 * only reads files.
 *
 * KNOWN_GAPS lists today's findings, each with the reason it stands. A new
 * finding fails the test, and so does an entry that is no longer a finding.
 */

interface Gap {
  file: string;
  table: string;
  column: string;
  /** Why the finding stands. */
  why: string;
}

// file (relative to the repository root), table, required column left out,
// and why it stands. Empty when this test landed: every judged INSERT named
// each required column of its table.
const KNOWN_GAPS: Gap[] = [];

/**
 * The reader judged 100 INSERTs when this test landed. A change to the reader
 * or the source that drops it below the floor fails the test rather than
 * letting statements through unread; lower it only with a reason.
 */
const JUDGED_FLOOR = 90;

const ROOT = resolve(__dirname, '..', '..', '..');
const BACKEND = join(ROOT, 'apps', 'backend');
const MIGRATIONS = join(BACKEND, 'migrations');

// ---------------------------------------------------------------------------
// SQL text: comments and string contents blanked, offsets kept
// ---------------------------------------------------------------------------

/**
 * Comments and the contents of string literals become spaces (line breaks
 * kept), and a dollar-quote delimiter becomes spaces so the statements of a DO
 * block or function body stay readable. The result has the length of the
 * input, so an offset in it is an offset in the source.
 */
function blankSql(sql: string): string {
  const blank = (s: string) => s.replace(/[^\n]/g, ' ');
  let out = '';
  let i = 0;
  while (i < sql.length) {
    const c = sql[i];
    const n = sql[i + 1];
    if (c === '-' && n === '-') {
      let j = i;
      while (j < sql.length && sql[j] !== '\n') j++;
      out += blank(sql.slice(i, j));
      i = j;
    } else if (c === '/' && n === '*') {
      const end = sql.indexOf('*/', i + 2);
      const stop = end < 0 ? sql.length : end + 2;
      out += blank(sql.slice(i, stop));
      i = stop;
    } else if (c === "'") {
      let j = i + 1;
      while (j < sql.length) {
        if (sql[j] === "'" && sql[j + 1] === "'") j += 2;
        else if (sql[j] === "'") break;
        else j++;
      }
      const stop = Math.min(j + 1, sql.length);
      out += "'" + blank(sql.slice(i + 1, stop - 1)) + (stop - 1 > i ? "'" : '');
      i = stop;
    } else if (c === '"') {
      const end = sql.indexOf('"', i + 1);
      const stop = end < 0 ? sql.length : end + 1;
      out += sql.slice(i, stop);
      i = stop;
    } else if (c === '$' && /^\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$/.test(sql.slice(i, i + 64))) {
      const m = /^\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$/.exec(sql.slice(i, i + 64)) as RegExpExecArray;
      out += blank(m[0]);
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

function identName(raw: string): string {
  const t = raw.trim();
  return t.startsWith('"') ? t.slice(1, -1) : t.toLowerCase();
}

function bareName(q: string): string {
  const parts = q.split('.').map((s) => s.trim());
  return identName(parts[parts.length - 1]);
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
function topLevelSplit(s: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '(') depth++;
    else if (s[i] === ')') depth--;
    else if (s[i] === ',' && depth === 0) {
      out.push(s.slice(start, i));
      start = i + 1;
    }
  }
  out.push(s.slice(start));
  return out;
}

/** Every parenthesised group (a CHECK, a type modifier, an expression) emptied. */
function flatten(s: string): string {
  let out = '';
  let depth = 0;
  for (const c of s) {
    if (c === '(') {
      if (depth === 0) out += '(';
      depth++;
    } else if (c === ')') {
      depth = Math.max(0, depth - 1);
      if (depth === 0) out += ')';
    } else if (depth === 0) out += c;
  }
  return out;
}

const PLAIN_COLUMN = new RegExp(`^\\s*(${IDENT})\\s*$`);

/** The plain columns of a parenthesised list, or null when an item is not one. */
function plainColumns(list: string): string[] | null {
  const cols: string[] = [];
  for (const item of topLevelSplit(list)) {
    const m = PLAIN_COLUMN.exec(item);
    if (!m) return null;
    cols.push(identName(m[1]));
  }
  return cols;
}

// ---------------------------------------------------------------------------
// Migrations: what each column of each table needs at insert
// ---------------------------------------------------------------------------

interface Column {
  notNull: boolean;
  hasDefault: boolean;
  /** serial / bigserial / smallserial, GENERATED ... AS IDENTITY, or GENERATED ALWAYS AS (...) STORED. */
  auto: boolean;
  migration: string;
}

interface Schema {
  tables: Map<string, Map<string, Column>>;
  createdTables: number;
  columnEvents: number;
}

const NOT_A_COLUMN = new Set(['constraint', 'primary', 'unique', 'foreign', 'check', 'exclude', 'like']);

/** A column definition (the text after the column name) read into its insert needs. */
function columnDef(def: string, migration: string): Column {
  // ON DELETE SET DEFAULT / SET NULL of a REFERENCES clause is not a default.
  const s = flatten(def).replace(/\bON\s+(?:DELETE|UPDATE)\s+SET\s+(?:NULL|DEFAULT)\b/gi, ' ');
  return {
    notNull: /\bNOT\s+NULL\b/i.test(s) || /\bPRIMARY\s+KEY\b/i.test(s),
    hasDefault: /\bDEFAULT\b/i.test(s),
    auto: /^\s*(?:small|big)?serial[248]?\b/i.test(s) || /\bGENERATED\b/i.test(s),
    migration,
  };
}

function readMigrations(dir: string): { name: string; sql: string }[] {
  return readdirSync(dir)
    .filter((f) => f.endsWith('.sql') && !f.endsWith('.down.sql'))
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((name) => ({ name, sql: readFileSync(join(dir, name), 'utf8') }));
}

/** Apply the migrations in name order; within a file, statements in text order. */
function migrationSchema(files: { name: string; sql: string }[]): Schema {
  const tables = new Map<string, Map<string, Column>>();
  let createdTables = 0;
  let columnEvents = 0;
  const create = new RegExp(`\\bCREATE\\s+(?:UNLOGGED\\s+)?TABLE\\s+(IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})\\s*\\(`, 'gi');
  const drop = new RegExp(`\\bDROP\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(${QNAME}(?:\\s*,\\s*${QNAME})*)`, 'gi');
  const alter = new RegExp(`\\bALTER\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(?:ONLY\\s+)?(${QNAME})\\s+([^;]*)`, 'gi');
  const primaryKey = /^(?:CONSTRAINT\s+\S+\s+)?PRIMARY\s+KEY\s*\(/i;

  for (const f of files) {
    const sql = blankSql(f.sql);
    const steps: { at: number; run: () => void }[] = [];
    let m: RegExpExecArray | null;
    const markPrimary = (cols: Map<string, Column> | undefined, item: string) => {
      const open = item.indexOf('(');
      const close = closeParen(item, open);
      for (const c of plainColumns(item.slice(open + 1, close < 0 ? item.length : close)) ?? []) {
        const col = cols?.get(c);
        if (col) col.notNull = true;
      }
    };
    while ((m = create.exec(sql))) {
      const ifNotExists = Boolean(m[1]);
      const table = bareName(m[2]);
      const open = m.index + m[0].length - 1;
      const close = closeParen(sql, open);
      const body = sql.slice(open + 1, close < 0 ? sql.length : close);
      steps.push({
        at: m.index,
        run: () => {
          if (ifNotExists && tables.has(table)) return; // a no-op in PostgreSQL
          const cols = new Map<string, Column>();
          const constraints: string[] = [];
          for (const item of topLevelSplit(body)) {
            const c = new RegExp(`^\\s*(${IDENT})`).exec(item);
            if (!c) continue;
            if (!c[1].startsWith('"') && NOT_A_COLUMN.has(c[1].toLowerCase())) {
              constraints.push(item.trim());
              continue;
            }
            cols.set(identName(c[1]), columnDef(item.slice(c[0].length), f.name));
          }
          for (const item of constraints) if (primaryKey.test(item)) markPrimary(cols, item);
          tables.set(table, cols);
          createdTables++;
        },
      });
    }
    while ((m = drop.exec(sql))) {
      const names = m[1].split(',').map(bareName);
      steps.push({ at: m.index, run: () => names.forEach((n) => tables.delete(n)) });
    }
    while ((m = alter.exec(sql))) {
      const first = bareName(m[1]);
      const actions = topLevelSplit(m[2]);
      steps.push({
        at: m.index,
        run: () => {
          let table = first;
          for (const action of actions) {
            const a = action.trim();
            const cols = tables.get(table);
            let x: RegExpExecArray | null;
            if ((x = new RegExp(`^RENAME\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const to = identName(x[1]);
              if (cols) {
                tables.delete(table);
                tables.set(to, cols);
              }
              table = to;
            } else if (/^RENAME\s+CONSTRAINT\b/i.test(a)) {
              continue;
            } else if ((x = new RegExp(`^RENAME\\s+(?:COLUMN\\s+)?(${IDENT})\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const col = cols?.get(identName(x[1]));
              if (cols && col) {
                cols.delete(identName(x[1]));
                cols.set(identName(x[2]), col);
                columnEvents++;
              }
            } else if (primaryKey.test(a.replace(/^ADD\s+/i, '')) && /^ADD\s/i.test(a)) {
              markPrimary(cols, a.replace(/^ADD\s+/i, ''));
              columnEvents++;
            } else if ((x = new RegExp(`^ADD\\s+(?:COLUMN\\s+)?(IF\\s+NOT\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[2].startsWith('"') && NOT_A_COLUMN.has(x[2].toLowerCase())) continue;
              const name = identName(x[2]);
              if (!cols || (x[1] && cols.has(name))) continue; // IF NOT EXISTS on a column that exists: a no-op
              cols.set(name, columnDef(a.slice(x[0].length), f.name));
              columnEvents++;
            } else if ((x = new RegExp(`^DROP\\s+(?:COLUMN\\s+)?(?:IF\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[1].startsWith('"') && NOT_A_COLUMN.has(x[1].toLowerCase())) continue;
              if (cols?.delete(identName(x[1]))) columnEvents++;
            } else if ((x = new RegExp(`^ALTER\\s+(?:COLUMN\\s+)?(${IDENT})\\s+([\\s\\S]*)$`, 'i').exec(a))) {
              if (!x[1].startsWith('"') && NOT_A_COLUMN.has(x[1].toLowerCase())) continue;
              const col = cols?.get(identName(x[1]));
              if (!col) continue;
              const what = x[2].trim();
              if (/^SET\s+NOT\s+NULL\b/i.test(what)) col.notNull = true;
              else if (/^DROP\s+NOT\s+NULL\b/i.test(what)) col.notNull = false;
              else if (/^SET\s+DEFAULT\b/i.test(what)) col.hasDefault = true;
              else if (/^DROP\s+DEFAULT\b/i.test(what)) col.hasDefault = false;
              else if (/^ADD\s+GENERATED\b/i.test(what)) col.auto = true;
              else if (/^DROP\s+(?:IDENTITY|EXPRESSION)\b/i.test(what)) col.auto = false;
              else continue; // TYPE, SET STATISTICS, SET STORAGE: no bearing on insert
              col.migration = f.name;
              columnEvents++;
            }
          }
        },
      });
    }
    steps.sort((a, b) => a.at - b.at).forEach((s) => s.run());
  }
  return { tables, createdTables, columnEvents };
}

const isRequired = (c: Column) => c.notNull && !c.hasDefault && !c.auto;

// ---------------------------------------------------------------------------
// Go source: string literals with their offsets, INSERT INTO statements
// ---------------------------------------------------------------------------

/** Directories under apps/backend that are not the backend's own code. */
const SKIP_DIRS = ['vendor', 'node_modules', '.git', 'testdata', 'tests', 'migrations'];

function goFiles(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) {
      if (SKIP_DIRS.includes(e.name)) continue;
      goFiles(join(dir, e.name), out);
    } else if (e.name.endsWith('.go') && !e.name.endsWith('_test.go')) {
      out.push(join(dir, e.name));
    }
  }
  return out.sort();
}

interface Literal {
  text: string;
  /** Offset in the source of text[0] (a raw string's text is the source). */
  start: number;
  raw: boolean;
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
    } else if (c === '`') {
      const e = src.indexOf('`', i + 1);
      const j = e < 0 ? src.length : e;
      out.push({ text: src.slice(i + 1, j), start: i + 1, raw: true });
      i = j + 1;
    } else if (c === '"') {
      let j = i + 1;
      let text = '';
      while (j < src.length && src[j] !== '"' && src[j] !== '\n') {
        if (src[j] === '\\') {
          const n = src[j + 1];
          text += n === 'n' ? '\n' : n === 't' ? '\t' : n;
          j += 2;
        } else text += src[j++];
      }
      out.push({ text, start: i + 1, raw: false });
      i = j + 1;
    } else i++;
  }
  return out;
}

function lineAt(src: string, offset: number): number {
  let line = 1;
  for (let i = 0; i < offset && i < src.length; i++) if (src[i] === '\n') line++;
  return line;
}

interface Insert {
  file: string;
  line: number;
  table: string;
  columns: string[];
}

interface Unjudged {
  file: string;
  line: number;
  reason: string;
}

interface GoRead {
  inserts: Insert[];
  unjudged: Unjudged[];
}

const INSERT_INTO = /\bINSERT\s+INTO\b/gi;

/** The INSERT INTO statements of one literal: read, or counted with a reason. */
function readLiteral(file: string, src: string, lit: Literal, out: GoRead): void {
  const sql = blankSql(lit.text);
  INSERT_INTO.lastIndex = 0;
  let m: RegExpExecArray | null;
  while ((m = INSERT_INTO.exec(sql))) {
    const at = m.index;
    const line = lit.raw ? lineAt(src, lit.start + at) : lineAt(src, lit.start);
    const fail = (reason: string) => out.unjudged.push({ file, line, reason });
    const rest = sql.slice(at + m[0].length);
    const head = new RegExp(`^\\s+(${QNAME})(?![%{A-Za-z0-9_$.])(?:\\s+AS\\s+${IDENT})?\\s*`, 'i').exec(rest);
    if (!head) {
      fail(rest.trim() === '' ? 'table name in another piece of the statement' : 'table name formatted at run time');
      continue;
    }
    const table = bareName(head[1]);
    const after = rest.slice(head[0].length);
    if (after === '') {
      fail('column list in another piece of the statement');
      continue;
    }
    if (!after.startsWith('(')) {
      fail('no column list');
      continue;
    }
    const open = at + m[0].length + head[0].length;
    const close = closeParen(sql, open);
    if (close < 0) {
      fail('column list continues in another piece of the statement');
      continue;
    }
    const inner = sql.slice(open + 1, close);
    if (/^\s*(?:SELECT|WITH|VALUES)\b/i.test(inner)) {
      fail('no column list');
      continue;
    }
    const cols = plainColumns(inner);
    if (!cols) {
      fail('column list formatted at run time');
      continue;
    }
    out.inserts.push({ file, line, table, columns: cols });
  }
}

function readGo(): GoRead {
  const out: GoRead = { inserts: [], unjudged: [] };
  for (const path of goFiles(BACKEND)) {
    const file = relative(ROOT, path).split(sep).join('/');
    const src = readFileSync(path, 'utf8');
    for (const lit of goLiterals(src)) if (/\bINSERT\s+INTO\b/i.test(lit.text)) readLiteral(file, src, lit, out);
  }
  return out;
}

// ---------------------------------------------------------------------------
// Checking
// ---------------------------------------------------------------------------

interface Finding {
  file: string;
  line: number;
  table: string;
  column: string;
}

/** The required columns of the statement's table its column list leaves out. */
function missing(ins: Insert, schema: Schema): string[] {
  const cols = schema.tables.get(ins.table);
  if (!cols) return [];
  const listed = new Set(ins.columns);
  return [...cols.entries()]
    .filter(([name, c]) => isRequired(c) && !listed.has(name))
    .map(([name]) => name)
    .sort();
}

const keyOf = (g: { file: string; table: string; column: string }) => `${g.file} ${g.table} ${g.column}`;

describe('backend INSERTs set every column the migrations require', () => {
  const schema = migrationSchema(readMigrations(MIGRATIONS));
  const go = readGo();

  const judged: Insert[] = [];
  const unjudged: Unjudged[] = [...go.unjudged];
  for (const ins of go.inserts) {
    if (schema.tables.has(ins.table)) judged.push(ins);
    else unjudged.push({ file: ins.file, line: ins.line, reason: `no migration creates ${ins.table}` });
  }

  const findings = new Map<string, Finding[]>();
  for (const ins of judged) {
    for (const column of missing(ins, schema)) {
      const f = { file: ins.file, line: ins.line, table: ins.table, column };
      findings.set(keyOf(f), [...(findings.get(keyOf(f)) ?? []), f]);
    }
  }
  const describeFinding = (k: string) =>
    `${k} (line ${(findings.get(k) ?? []).map((f) => f.line).join(', ')})`;

  it('reads required columns from the migrations and INSERTs from the Go source', () => {
    const required = [...schema.tables.values()].reduce((n, t) => n + [...t.values()].filter(isRequired).length, 0);
    expect(schema.tables.size).toBeGreaterThan(0);
    expect(required).toBeGreaterThan(0);
    expect(schema.columnEvents).toBeGreaterThan(0);
    console.log(
      `INSERT statements judged: ${judged.length}; not judged: ${unjudged.length}; findings: ${findings.size}; ` +
        `required columns at the end of the migrations: ${required} on ${schema.tables.size} tables`,
    );
    const reasons = new Map<string, number>();
    for (const u of unjudged) {
      const r = u.reason.startsWith('no migration creates') ? 'table no migration creates' : u.reason;
      reasons.set(r, (reasons.get(r) ?? 0) + 1);
    }
    console.log(`not judged, by reason: ${[...reasons].map(([r, n]) => `${r}: ${n}`).join('; ')}`);
  });

  it(`judges at least ${JUDGED_FLOOR} INSERT statements (a reader that reads nothing fails)`, () => {
    expect(judged.length).toBeGreaterThanOrEqual(JUDGED_FLOOR);
  });

  it('every INSERT names each required column of its table, apart from the listed gaps', () => {
    const known = new Set(KNOWN_GAPS.map(keyOf));
    const fresh = [...findings.keys()].filter((k) => !known.has(k)).sort().map(describeFinding);
    expect(fresh, `INSERT leaves out a NOT NULL column with no default:\n${fresh.join('\n')}`).toEqual([]);
  });

  it('every listed gap is still a finding', () => {
    const stale = KNOWN_GAPS.map(keyOf).filter((k) => !findings.has(k));
    expect(stale, `listed but no longer a finding:\n${stale.join('\n')}`).toEqual([]);
  });

  it('every listed gap has a reason and appears once', () => {
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) expect(g.why.trim().length, keyOf(g)).toBeGreaterThan(0);
  });

  it('the reader tells required columns from optional ones on a small schema', () => {
    const small = migrationSchema([
      {
        name: '001.sql',
        sql: `CREATE TABLE t (
                id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
                n BIGSERIAL,
                g INT GENERATED ALWAYS AS IDENTITY,
                s TEXT GENERATED ALWAYS AS (upper(a)) STORED,
                a TEXT NOT NULL,
                b TEXT NOT NULL DEFAULT 'x, NOT NULL',
                c TEXT CHECK (c IS NOT NULL),
                d UUID REFERENCES u(id) ON DELETE SET DEFAULT,
                e TEXT NOT NULL,
                k1 INT, k2 INT,
                PRIMARY KEY (k1, k2)
              );
              CREATE TABLE gone (x TEXT NOT NULL);
              CREATE TABLE IF NOT EXISTS t (z TEXT NOT NULL);`,
      },
      {
        name: '002.sql',
        sql: `ALTER TABLE t ADD COLUMN f TEXT NOT NULL, ADD COLUMN IF NOT EXISTS a TEXT,
                ALTER COLUMN e DROP NOT NULL, ALTER COLUMN c SET NOT NULL;
              ALTER TABLE t ALTER COLUMN a SET DEFAULT '', ALTER COLUMN b DROP DEFAULT;
              ALTER TABLE t RENAME COLUMN f TO h;
              ALTER TABLE t DROP COLUMN IF EXISTS k1;
              DO $$ BEGIN ALTER TABLE t ADD COLUMN m INT NOT NULL DEFAULT 0; END $$;
              DROP TABLE gone;
              ALTER TABLE t RENAME TO w;`,
      },
    ]);
    const req = (t: string) =>
      [...(small.tables.get(t)?.entries() ?? [])].filter(([, c]) => isRequired(c)).map(([n]) => n).sort();
    expect(small.tables.has('t')).toBe(false);
    expect(small.tables.has('gone')).toBe(false);
    expect(req('w')).toEqual(['b', 'c', 'h', 'k2']);

    const src = [
      '`INSERT INTO w (b, c, h, k2) VALUES ($1, $2, $3, $4)`',
      '`INSERT INTO w (b, c) VALUES ($1, $2)`',
      '`INSERT INTO public.w AS x ("b", C, h, k2) SELECT 1, 2, 3, 4`',
      '`INSERT INTO %s (b) VALUES ($1)`',
      '`INSERT INTO w VALUES ($1)`',
      'q := "INSERT INTO w (b, c, " + "h, k2) VALUES ($1, $2, $3, $4)"',
      'q := fmt.Sprintf(`INSERT INTO w (%s) VALUES (%s)`, cols, args)',
      '`INSERT INTO nowhere (a) VALUES ($1)`',
      '"INSERT INTO " + table',
    ].join('\n');
    const out: GoRead = { inserts: [], unjudged: [] };
    for (const lit of goLiterals(src)) readLiteral('x.go', src, lit, out);
    expect(out.inserts.map((i) => [i.line, i.table, missing(i, small)])).toEqual([
      [1, 'w', []],
      [2, 'w', ['h', 'k2']],
      [3, 'w', []],
      [8, 'nowhere', []],
    ]);
    expect(out.unjudged.map((u) => [u.line, u.reason])).toEqual([
      [4, 'table name formatted at run time'],
      [5, 'no column list'],
      [6, 'column list continues in another piece of the statement'],
      [7, 'column list formatted at run time'],
      [9, 'table name in another piece of the statement'],
    ]);
  });
});
