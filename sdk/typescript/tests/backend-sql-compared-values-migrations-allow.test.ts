import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every string literal the backend's own SQL compares a constrained column
 * with is a value the migrations allow that column to hold. A filter on a
 * value the column can never hold raises no error: it matches no rows, so a
 * list, a count or a background job quietly returns nothing (or, for `<>` and
 * NOT IN, a filter that never excludes anything). Neither go build, go vet nor
 * PostgreSQL itself reports it.
 *
 * Constrained columns are read the way sql-constrained-values.test.ts reads
 * them (the parsing is written again here; this file imports from no other
 * test): the migrations under apps/backend/migrations, applied in name order
 * and within a file in text order. A CHECK whose whole body is
 * `column IN ('a', ...)`, `column = ANY (ARRAY['a', ...])` or `column = 'a'`
 * (column or table level, CREATE TABLE or ALTER TABLE ADD) limits the column;
 * a column whose type is made by CREATE TYPE ... AS ENUM is limited to the
 * enum's labels. DROP CONSTRAINT (by name; <table>_<column>_check for an
 * unnamed one), DROP / RENAME COLUMN, RENAME TO, DROP TABLE, ALTER COLUMN
 * TYPE, ALTER TYPE ADD VALUE / RENAME VALUE / RENAME TO and DROP TYPE are
 * followed, so the allowed set is the one after the last migration. A column
 * with more than one limit may hold only the values all of them allow.
 *
 * Comparisons are read from the string literals of the non-test .go files
 * under apps/backend (not tests/, testdata/ or migrations/); Go literals joined
 * with `+` are read as one text. The forms read: `col = | <> | != 'x'`, the
 * same with the literal first (`'x' = col`), either with a cast on the column
 * (`col::text = 'x'`), `col IS [NOT] DISTINCT FROM 'x'`, `col [NOT] IN ('x',
 * ...)`, `col = | <> ANY | ALL (ARRAY['x', ...])`, `CASE col WHEN 'x'`, and
 * `col [NOT] LIKE | ILIKE 'pattern'` (a pattern no allowed value matches is a
 * gap). They are found wherever they stand: WHERE, JOIN ... ON, searched and
 * simple CASE, FILTER, ON CONFLICT ... WHERE. A SET assignment is a write, not
 * a comparison, and is left to the other test.
 *
 * Each SELECT of the text (a parenthesised subquery or CTE body, a UNION
 * branch) is a scope holding the tables and aliases named after FROM, JOIN,
 * UPDATE and INTO. A qualified column resolves through its alias, looked up
 * from its own scope outward; an unqualified one in the innermost scope where
 * exactly one table has it, and only while every source on the way is a table
 * the migrations create. A column that cannot be tied to one table (a table
 * formatted at run time, a fragment appended to a query built elsewhere, a
 * CTE or subquery source, two tables with the column) is counted and printed,
 * never guessed; so is a compared value that is a parameter or an expression.
 * The test only reads files: no database, no server, no network.
 *
 * KNOWN_GAPS lists today's mismatches. A mismatch not on the list fails the
 * test, and so does a listed entry that is no longer a mismatch.
 */

interface Gap {
  /** Relative to the repository root. */
  file: string;
  table: string;
  column: string;
  /** The compared literal (for LIKE, the pattern). */
  value: string;
  /** Why the comparison can never match a row the column holds. */
  why: string;
}

// Empty when this test landed: every compared literal it could tie to a
// constrained column was a value the migrations allow.
const KNOWN_GAPS: Gap[] = [];

const ROOT = resolve(__dirname, '..', '..', '..');
const BACKEND = join(ROOT, 'apps', 'backend');
const MIGRATIONS = join(BACKEND, 'migrations');

// ---------------------------------------------------------------------------
// SQL text: comments and string contents blanked, offsets kept
// ---------------------------------------------------------------------------

/**
 * Comments and the contents of string literals become spaces (line breaks
 * kept), and a dollar-quote delimiter becomes spaces. The result has the
 * length of the input, so an offset in it is an offset in the source.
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

/** Index of the bracket that closes the one at `open`, or -1. */
function closeParen(s: string, open: number, o = '(', c = ')'): number {
  let depth = 0;
  for (let i = open; i < s.length; i++) {
    if (s[i] === o) depth++;
    else if (s[i] === c && --depth === 0) return i;
  }
  return -1;
}

interface Piece {
  text: string;
  /** Offset of text[0] in the string split. */
  start: number;
}

/** Split on commas at bracket depth zero, keeping each piece's offset. */
function topLevelSplit(s: string, base = 0): Piece[] {
  const out: Piece[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '(' || s[i] === '[') depth++;
    else if (s[i] === ')' || s[i] === ']') depth--;
    else if (s[i] === ',' && depth === 0) {
      out.push({ text: s.slice(start, i), start: base + start });
      start = i + 1;
    }
  }
  out.push({ text: s.slice(start), start: base + start });
  return out;
}

const CAST = String.raw`(?:\s*::\s*[A-Za-z_][A-Za-z0-9_ ]*?(?:\(\d+\))?(?:\[\])?)*`;
const LITERAL_RE = String.raw`(?:[Ee](?='))?'(?:[^']|'')*'`;
const ONE_LITERAL = new RegExp(String.raw`^\s*(?:[Ee](?='))?'((?:[^']|'')*)'${CAST}\s*$`);
const ONE_PARAM = new RegExp(String.raw`^\s*\$\d+${CAST}\s*$`);

/** The value of a lone string literal (with an optional cast), or null. */
function literalValue(raw: string): string | null {
  const m = ONE_LITERAL.exec(raw);
  return m ? m[1].replace(/''/g, "'") : null;
}

/** The values of a comma list of string literals, or null when an item is not one. */
function literalList(raw: string): string[] | null {
  const blanked = blankSql(raw);
  const out: string[] = [];
  for (const p of topLevelSplit(blanked)) {
    const v = literalValue(raw.slice(p.start, p.start + p.text.length));
    if (v === null) return null;
    out.push(v);
  }
  return out;
}

// ---------------------------------------------------------------------------
// Migrations: the allowed values of each constrained column
// ---------------------------------------------------------------------------

interface ValueCheck {
  name: string;
  column: string;
  values: string[];
}

interface Table {
  /** Column name to its type name (bare, lower case). */
  columns: Map<string, string>;
  checks: ValueCheck[];
}

interface Schema {
  tables: Map<string, Table>;
  enums: Map<string, string[]>;
}

/** The column and values of a CHECK body that limits one column to a list, or null. */
function valueCheck(rawBody: string): { column: string; values: string[] } | null {
  let b = rawBody.trim();
  while (b.startsWith('(') && closeParen(blankSql(b), 0) === b.length - 1) b = b.slice(1, -1).trim();
  const col = String.raw`\(?\s*(${IDENT})\s*\)?${CAST}`;
  let m = new RegExp(String.raw`^${col}\s+IN\s*\(([\s\S]*)\)$`, 'i').exec(b);
  if (m) {
    const values = literalList(m[2]);
    return values ? { column: identName(m[1]), values } : null;
  }
  m = new RegExp(String.raw`^${col}\s*=\s*ANY\s*\(\s*\(?\s*ARRAY\s*\[([\s\S]*)\]${CAST}\s*\)?\s*\)$`, 'i').exec(b);
  if (m) {
    const values = literalList(m[2]);
    return values ? { column: identName(m[1]), values } : null;
  }
  m = new RegExp(String.raw`^${col}\s*=\s*([\s\S]*)$`, 'i').exec(b);
  if (m) {
    const v = literalValue(m[2]);
    return v === null ? null : { column: identName(m[1]), values: [v] };
  }
  return null;
}

function readMigrations(dir: string): { name: string; sql: string }[] {
  return readdirSync(dir)
    .filter((f) => f.endsWith('.sql') && !f.endsWith('.down.sql'))
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((name) => ({ name, sql: readFileSync(join(dir, name), 'utf8') }));
}

const NOT_A_COLUMN = new Set(['constraint', 'primary', 'unique', 'foreign', 'check', 'exclude', 'like']);

/** Apply the migrations in name order; within a file, statements in text order. */
function migrationSchema(files: { name: string; sql: string }[]): Schema {
  const tables = new Map<string, Table>();
  const enums = new Map<string, string[]>();
  const create = new RegExp(`\\bCREATE\\s+(?:UNLOGGED\\s+)?TABLE\\s+(IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})\\s*\\(`, 'gi');
  const drop = new RegExp(`\\bDROP\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(${QNAME}(?:\\s*,\\s*${QNAME})*)`, 'gi');
  const alter = new RegExp(`\\bALTER\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(?:ONLY\\s+)?(${QNAME})\\s+([^;]*)`, 'gi');
  const createEnum = new RegExp(`\\bCREATE\\s+TYPE\\s+(${QNAME})\\s+AS\\s+ENUM\\s*\\(`, 'gi');
  const alterType = new RegExp(`\\bALTER\\s+TYPE\\s+(${QNAME})\\s+([^;]*)`, 'gi');
  const dropType = new RegExp(`\\bDROP\\s+TYPE\\s+(?:IF\\s+EXISTS\\s+)?(${QNAME}(?:\\s*,\\s*${QNAME})*)`, 'gi');
  const typeOf = (def: string) => {
    const t = new RegExp(`^\\s*(${QNAME})`).exec(def);
    return t ? bareName(t[1]) : '';
  };

  for (const f of files) {
    const raw = f.sql;
    const sql = blankSql(raw);
    const steps: { at: number; run: () => void }[] = [];
    let m: RegExpExecArray | null;

    const checksIn = (piece: Piece, table: string, column: string | null): ValueCheck[] => {
      const out: ValueCheck[] = [];
      const re = new RegExp(`(?:\\bCONSTRAINT\\s+(${IDENT})\\s+)?\\bCHECK\\s*\\(`, 'gi');
      let c: RegExpExecArray | null;
      while ((c = re.exec(piece.text))) {
        const open = c.index + c[0].length - 1;
        const close = closeParen(piece.text, open);
        if (close < 0) continue;
        const body = raw.slice(piece.start + open + 1, piece.start + close);
        const v = valueCheck(body);
        if (!v || (column !== null && v.column !== column)) continue;
        const name = c[1] ? identName(c[1]) : `${table}_${v.column}_check`;
        out.push({ name, column: v.column, values: v.values });
      }
      return out;
    };

    while ((m = create.exec(sql))) {
      const ifNotExists = Boolean(m[1]);
      const table = bareName(m[2]);
      const open = m.index + m[0].length - 1;
      const close = closeParen(sql, open);
      const body = sql.slice(open + 1, close < 0 ? sql.length : close);
      const pieces = topLevelSplit(body, open + 1);
      steps.push({
        at: m.index,
        run: () => {
          if (ifNotExists && tables.has(table)) return;
          const t: Table = { columns: new Map(), checks: [] };
          for (const p of pieces) {
            const c = new RegExp(`^\\s*(${IDENT})`).exec(p.text);
            if (!c) continue;
            if (!c[1].startsWith('"') && NOT_A_COLUMN.has(c[1].toLowerCase())) {
              t.checks.push(...checksIn(p, table, null));
              continue;
            }
            const column = identName(c[1]);
            t.columns.set(column, typeOf(p.text.slice(c[0].length)));
            t.checks.push(...checksIn(p, table, column));
          }
          tables.set(table, t);
        },
      });
    }
    while ((m = drop.exec(sql))) {
      const names = m[1].split(',').map(bareName);
      steps.push({ at: m.index, run: () => names.forEach((n) => tables.delete(n)) });
    }
    while ((m = alter.exec(sql))) {
      const first = bareName(m[1]);
      const pieces = topLevelSplit(m[2], m.index + m[0].length - m[2].length);
      steps.push({
        at: m.index,
        run: () => {
          let table = first;
          for (const p of pieces) {
            const a = p.text.trimStart();
            const piece = { text: a, start: p.start + p.text.length - a.length };
            const t = tables.get(table);
            let x: RegExpExecArray | null;
            if ((x = new RegExp(`^RENAME\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const to = identName(x[1]);
              if (t) {
                tables.delete(table);
                tables.set(to, t);
              }
              table = to;
            } else if ((x = new RegExp(`^RENAME\\s+CONSTRAINT\\s+(${IDENT})\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              for (const c of t?.checks ?? []) if (c.name === identName(x[1])) c.name = identName(x[2]);
            } else if ((x = new RegExp(`^RENAME\\s+(?:COLUMN\\s+)?(${IDENT})\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const from = identName(x[1]);
              const to = identName(x[2]);
              if (t && t.columns.has(from)) {
                t.columns.set(to, t.columns.get(from) as string);
                t.columns.delete(from);
                for (const c of t.checks) if (c.column === from) c.column = to;
              }
            } else if (/^ADD\s+(?:CONSTRAINT\s+\S+\s+)?CHECK\b/i.test(a)) {
              t?.checks.push(...checksIn(piece, table, null));
            } else if ((x = new RegExp(`^ADD\\s+(?:COLUMN\\s+)?(IF\\s+NOT\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[2].startsWith('"') && NOT_A_COLUMN.has(x[2].toLowerCase())) continue;
              const name = identName(x[2]);
              if (!t || (x[1] && t.columns.has(name))) continue;
              t.columns.set(name, typeOf(a.slice(x[0].length)));
              t.checks.push(...checksIn(piece, table, name));
            } else if ((x = new RegExp(`^DROP\\s+CONSTRAINT\\s+(?:IF\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (t) t.checks = t.checks.filter((c) => c.name !== identName(x![1]));
            } else if ((x = new RegExp(`^DROP\\s+(?:COLUMN\\s+)?(?:IF\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[1].startsWith('"') && NOT_A_COLUMN.has(x[1].toLowerCase())) continue;
              const name = identName(x[1]);
              if (t?.columns.delete(name)) t.checks = t.checks.filter((c) => c.column !== name);
            } else if ((x = new RegExp(`^ALTER\\s+(?:COLUMN\\s+)?(${IDENT})\\s+(?:SET\\s+DATA\\s+)?TYPE\\s+`, 'i').exec(a))) {
              const name = identName(x[1]);
              if (t?.columns.has(name)) t.columns.set(name, typeOf(a.slice(x[0].length)));
            }
          }
        },
      });
    }
    while ((m = createEnum.exec(sql))) {
      const name = bareName(m[1]);
      const open = m.index + m[0].length - 1;
      const close = closeParen(sql, open);
      const values = close < 0 ? null : literalList(raw.slice(open + 1, close));
      steps.push({
        at: m.index,
        run: () => {
          if (values) enums.set(name, [...values]);
        },
      });
    }
    while ((m = alterType.exec(sql))) {
      const name = bareName(m[1]);
      const restStart = m.index + m[0].length - m[2].length;
      const rest = raw.slice(restStart, m.index + m[0].length);
      steps.push({
        at: m.index,
        run: () => {
          const labels = enums.get(name);
          if (!labels) return;
          let x: RegExpExecArray | null;
          if ((x = /^ADD\s+VALUE\s+(?:IF\s+NOT\s+EXISTS\s+)?('(?:[^']|'')*')/i.exec(rest))) {
            const v = literalValue(x[1]) as string;
            if (!labels.includes(v)) labels.push(v);
          } else if ((x = /^RENAME\s+VALUE\s+('(?:[^']|'')*')\s+TO\s+('(?:[^']|'')*')/i.exec(rest))) {
            const from = literalValue(x[1]) as string;
            const to = literalValue(x[2]) as string;
            const i = labels.indexOf(from);
            if (i >= 0) labels[i] = to;
          } else if ((x = new RegExp(`^RENAME\\s+TO\\s+(${IDENT})`, 'i').exec(rest))) {
            const to = identName(x[1]);
            enums.delete(name);
            enums.set(to, labels);
            for (const t of tables.values()) for (const [c, ty] of t.columns) if (ty === name) t.columns.set(c, to);
          }
        },
      });
    }
    while ((m = dropType.exec(sql))) {
      const names = m[1].split(',').map(bareName);
      steps.push({ at: m.index, run: () => names.forEach((n) => enums.delete(n)) });
    }
    steps.sort((a, b) => a.at - b.at).forEach((s) => s.run());
  }
  return { tables, enums };
}

/** The values a column may hold after the last migration, or null when it is not constrained. */
function allowedValues(schema: Schema, table: string, column: string): string[] | null {
  const t = schema.tables.get(table);
  if (!t || !t.columns.has(column)) return null;
  const sets: string[][] = t.checks.filter((c) => c.column === column).map((c) => c.values);
  const e = schema.enums.get(t.columns.get(column) as string);
  if (e) sets.push(e);
  if (sets.length === 0) return null;
  return [...new Set(sets[0].filter((v) => sets.every((s) => s.includes(v))))].sort();
}

/** Every constrained column: `table.column` to its allowed values. */
function constrainedColumns(schema: Schema): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const [table, t] of schema.tables) {
    for (const column of t.columns.keys()) {
      const a = allowedValues(schema, table, column);
      if (a) out.set(`${table}.${column}`, a);
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// Go source: string literals, with `"a" + "b"` read as one text
// ---------------------------------------------------------------------------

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

interface Part {
  /** Offset of this part in the joined text. */
  at: number;
  /** Offset in the source of the part's first character. */
  src: number;
  /** A raw string: its text is the source, so offsets map one to one. */
  raw: boolean;
}

interface GoText {
  text: string;
  parts: Part[];
}

/** String literals of Go source (comments and rune literals skipped); literals joined only by `+` become one text. */
function goTexts(src: string): GoText[] {
  const out: GoText[] = [];
  let i = 0;
  let joinNext = false;
  const add = (text: string, start: number, raw: boolean) => {
    const last = out[out.length - 1];
    if (joinNext && last) {
      last.parts.push({ at: last.text.length, src: start, raw });
      last.text += text;
    } else out.push({ text, parts: [{ at: 0, src: start, raw }] });
  };
  const after = (end: number) => {
    // Joined when the next thing after `+` (and white space) is another string literal.
    joinNext = /^\s*\+\s*[`"]/.test(src.slice(end, end + 200));
  };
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
      joinNext = false;
    } else if (c === '`') {
      const e = src.indexOf('`', i + 1);
      const j = e < 0 ? src.length : e;
      add(src.slice(i + 1, j), i + 1, true);
      i = j + 1;
      after(i);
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
      add(text, i + 1, false);
      i = j + 1;
      after(i);
    } else {
      if (!/\s|\+/.test(c)) joinNext = false;
      i++;
    }
  }
  return out;
}

function lineAt(src: string, offset: number): number {
  let line = 1;
  for (let i = 0; i < offset && i < src.length; i++) if (src[i] === '\n') line++;
  return line;
}

function lineOf(src: string, t: GoText, at: number): number {
  let p = t.parts[0];
  for (const q of t.parts) if (q.at <= at) p = q;
  return lineAt(src, p.raw ? p.src + (at - p.at) : p.src);
}

// ---------------------------------------------------------------------------
// SQL in a Go text: sources and comparisons
// ---------------------------------------------------------------------------

/** Words that end a table reference rather than alias it, and are never a column. */
const KEYWORDS = new Set(
  (
    'where set on join left right inner outer full cross natural lateral group order limit offset returning ' +
    'values using having union except intersect for window default select and or not overriding do as ' +
    'tablesample with into from in is null case when then else end true false like ilike any all array ' +
    'distinct exists between interval current_date current_timestamp now'
  ).split(' '),
);

type Form = 'equals' | 'not equals' | 'in' | 'not in' | 'any/all' | 'distinct from' | 'case when' | 'like';

interface Compare {
  /** Offset of the column in the text. */
  at: number;
  qualifier: string | null;
  column: string;
  form: Form;
  kind: 'literal' | 'parameter' | 'expression';
  value: string | null;
  /** For LIKE / ILIKE: match without regard to case. */
  insensitive?: boolean;
}

interface Scope {
  parent: string | null;
  /** Alias or table name to the table, null when the source is a CTE. */
  sources: Map<string, string | null>;
  /** A source the text does not give as a plain table name (formatted, a function, a subquery, LATERAL). */
  incomplete: boolean;
}

interface Read {
  compares: Compare[];
  scopes: Map<string, Scope>;
  scopeAt: (at: number) => string;
}

function classify(raw: string): { kind: Compare['kind']; value: string | null } {
  const v = literalValue(raw);
  if (v !== null) return { kind: 'literal', value: v };
  if (ONE_PARAM.test(raw)) return { kind: 'parameter', value: null };
  return { kind: 'expression', value: null };
}

/** The end of a clause starting at `from`: the first of `enders` at depth zero, or the end. */
function clauseEnd(s: string, from: number, enders: RegExp): number {
  let depth = 0;
  for (let i = from; i < s.length; i++) {
    if (s[i] === '(') depth++;
    else if (s[i] === ')') {
      if (depth === 0) return i;
      depth--;
    } else if (s[i] === ';' && depth === 0) return i;
    else if (depth === 0 && /[A-Za-z]/.test(s[i]) && (i === 0 || !/[A-Za-z0-9_$.]/.test(s[i - 1]))) {
      const m = enders.exec(s.slice(i, i + 32));
      if (m && m.index === 0) return i;
    }
  }
  return s.length;
}

function readSql(text: string): Read {
  const sql = blankSql(text);
  let m: RegExpExecArray | null;

  // Scopes: the top level, each parenthesised SELECT or WITH, and each UNION / INTERSECT / EXCEPT branch.
  const queries: { open: number; close: number }[] = [];
  const stack: number[] = [];
  for (let i = 0; i < sql.length; i++) {
    if (sql[i] === '(') stack.push(i);
    else if (sql[i] === ')' && stack.length) {
      const open = stack.pop() as number;
      if (/^\s*(?:SELECT|WITH)\b/i.test(sql.slice(open + 1, open + 16))) queries.push({ open, close: i });
    }
  }
  const queryAt = (at: number) => {
    let best = -1;
    queries.forEach((q, k) => {
      if (q.open < at && at < q.close && (best < 0 || q.open > queries[best].open)) best = k;
    });
    return best;
  };
  const setOps: { at: number; query: number }[] = [];
  const setOp = /\b(?:UNION|INTERSECT|EXCEPT)\b/gi;
  while ((m = setOp.exec(sql))) setOps.push({ at: m.index, query: queryAt(m.index) });
  const scopeAt = (at: number): string => {
    const q = queryAt(at);
    return `${q}:${setOps.filter((o) => o.query === q && o.at < at).length}`;
  };
  const scopes = new Map<string, Scope>();
  const scope = (at: number): Scope => {
    const key = scopeAt(at);
    let sc = scopes.get(key);
    if (!sc) {
      const q = queryAt(at);
      sc = { parent: q < 0 ? null : scopeAt(queries[q].open), sources: new Map(), incomplete: false };
      scopes.set(key, sc);
      if (sc.parent !== null) scope(queries[q].open);
    }
    return sc;
  };
  const read: Read = { compares: [], scopes, scopeAt };

  // Sources: FROM (and its comma list), JOIN, UPDATE, INTO, DELETE FROM.
  const ctes = new Set<string>();
  const cte = new RegExp(`(${IDENT})\\s+AS\\s+(?:NOT\\s+)?(?:MATERIALIZED\\s+)?\\(`, 'gi');
  while ((m = cte.exec(sql))) ctes.add(identName(m[1]));
  const sourceRe = /\b(FROM|JOIN|UPDATE|INTO)\b/gi;
  while ((m = sourceRe.exec(sql))) {
    const word = m[1].toUpperCase();
    const before = sql.slice(Math.max(0, m.index - 40), m.index);
    if (word === 'FROM' && /(?:\bDISTINCT|\bEXTRACT\s*\(\s*\w+|\bSUBSTRING\s*\([^()]*|\bTRIM\s*\([^()]*)\s*$/i.test(before)) continue;
    if (word === 'UPDATE' && /\b(?:DO|FOR(?:\s+NO\s+KEY)?)\s*$/i.test(before)) continue;
    const sc = scope(m.index);
    let at = m.index + m[0].length;
    for (;;) {
      const rest = sql.slice(at);
      const t = new RegExp(`^\\s+(?:ONLY\\s+)?(${QNAME})(?![%{A-Za-z0-9_$.])`, 'i').exec(rest);
      if (!t || /^\s+LATERAL\b/i.test(rest)) {
        sc.incomplete = true;
        break;
      }
      const name = bareName(t[1]);
      let next = rest.slice(t[0].length);
      if (word !== 'INTO' && /^\s*\(/.test(next)) {
        sc.incomplete = true; // a function call
        break;
      }
      const table = ctes.has(name) ? null : name;
      sc.sources.set(name, table);
      const alias = new RegExp(`^\\s+(?:AS\\s+)?(${IDENT})`, 'i').exec(next);
      let used = t[0].length;
      if (alias && !KEYWORDS.has(alias[1].toLowerCase())) {
        sc.sources.set(identName(alias[1]), table);
        used += alias[0].length;
        next = next.slice(alias[0].length);
      }
      const comma = /^\s*,/.exec(next);
      if (word !== 'FROM' || !comma) break;
      at += used + comma[0].length;
    }
  }

  // SET assignments (UPDATE ... SET, DO UPDATE SET) are writes: their columns are not comparisons.
  const assigned = new Set<number>();
  const setRe = /\bSET\b/gi;
  while ((m = setRe.exec(sql))) {
    const start = m.index + m[0].length;
    const end = clauseEnd(sql, start, /^(?:WHERE|FROM|RETURNING)\b/i);
    for (const p of topLevelSplit(sql.slice(start, end), start)) {
      const a = new RegExp(`^\\s*(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})\\s*=(?!=)`).exec(p.text);
      if (a) assigned.add(p.start + a[0].indexOf(a[2], a[1] ? a[0].indexOf('.') + 1 : 0));
    }
  }

  const lead = `(?<![A-Za-z0-9_$".:'])(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})${CAST}`;
  const columnAt = (x: RegExpExecArray) => x.index + x[0].indexOf(x[2], x[1] ? x[0].indexOf('.') + 1 : 0);
  const push = (q: string | undefined, col: string, at: number, form: Form, raw: string, insensitive?: boolean) => {
    if (KEYWORDS.has(col.toLowerCase()) || assigned.has(at)) return;
    read.compares.push({
      at,
      qualifier: q ? identName(q) : null,
      column: identName(col),
      form,
      ...classify(raw),
      ...(insensitive ? { insensitive } : {}),
    });
  };
  const literalAt = (i: number): string => {
    const r = new RegExp(`^${LITERAL_RE}${CAST}`).exec(text.slice(i));
    return r ? r[0] : '';
  };
  const opForm = (op: string): Form =>
    /DISTINCT/i.test(op) ? 'distinct from' : op.trim() === '=' ? 'equals' : 'not equals';

  // col = 'x', col <> 'x', col != 'x', col IS [NOT] DISTINCT FROM 'x'
  const eq = new RegExp(`${lead}\\s*(=|<>|!=|\\s+IS\\s+(?:NOT\\s+)?DISTINCT\\s+FROM)\\s*(?=[Ee]?')`, 'gi');
  while ((m = eq.exec(sql))) {
    push(m[1], m[2], columnAt(m), opForm(m[3]), literalAt(m.index + m[0].length));
  }
  // col = $1 and the like: counted, not checked.
  const param = new RegExp(`${lead}\\s*(=|<>|!=)\\s*(?=\\$\\d)`, 'gi');
  while ((m = param.exec(sql))) {
    const p = /^\$\d+/.exec(sql.slice(m.index + m[0].length)) as RegExpExecArray;
    push(m[1], m[2], columnAt(m), opForm(m[3]), p[0]);
  }
  // 'x' = col (the literal first)
  // In the blanked text quotes come in pairs, so a sequential scan finds each literal's span.
  const spans = /(?:[Ee](?='))?'[^']*'/g;
  const rev = new RegExp(`^${CAST}\\s*(=|<>|!=)\\s*(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})(?![A-Za-z0-9_$.(])`, 'i');
  while ((m = spans.exec(sql))) {
    const end = m.index + m[0].length;
    const r = rev.exec(sql.slice(end));
    if (!r) continue;
    const before = sql.slice(Math.max(0, m.index - 24), m.index);
    // A literal after an operator or THEN / ELSE is a value, not the left side of a comparison.
    if (/(?:=|<>|!=|<|>|\|\||\bTHEN|\bELSE|\bLIKE|\bFROM|\bIS)\s*$/i.test(before)) continue;
    push(r[2], r[3], end + r[0].length - r[3].length, opForm(r[1]), literalAt(m.index));
  }
  // col [NOT] IN ('x', ...)
  const inList = new RegExp(`${lead}\\s+(NOT\\s+)?IN\\s*\\(`, 'gi');
  while ((m = inList.exec(sql))) {
    const open = m.index + m[0].length - 1;
    const close = closeParen(sql, open);
    if (close < 0 || /^\s*(?:SELECT|WITH)\b/i.test(sql.slice(open + 1, close))) continue;
    for (const p of topLevelSplit(sql.slice(open + 1, close), open + 1)) {
      push(m[1], m[2], columnAt(m), m[3] ? 'not in' : 'in', text.slice(p.start, p.start + p.text.length));
    }
  }
  // col = ANY (ARRAY['x', ...]), col <> ALL (ARRAY[...])
  const any = new RegExp(`${lead}\\s*(?:=|<>|!=)\\s*(?:ANY|ALL)\\s*\\(\\s*`, 'gi');
  while ((m = any.exec(sql))) {
    const i = m.index + m[0].length;
    const arr = /^ARRAY\s*\[/i.exec(sql.slice(i));
    if (!arr) {
      const p = /^\$\d+/.exec(sql.slice(i));
      if (p) push(m[1], m[2], columnAt(m), 'any/all', p[0]);
      continue;
    }
    const open = i + arr[0].length - 1;
    const close = closeParen(sql, open, '[', ']');
    if (close < 0) continue;
    for (const p of topLevelSplit(sql.slice(open + 1, close), open + 1)) {
      push(m[1], m[2], columnAt(m), 'any/all', text.slice(p.start, p.start + p.text.length));
    }
  }
  // CASE col WHEN 'x' ...
  const simpleCase = new RegExp(`\\bCASE\\s+(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})${CAST}\\s+(?=WHEN\\b)`, 'gi');
  while ((m = simpleCase.exec(sql))) {
    if (KEYWORDS.has(m[2].toLowerCase())) continue;
    const body = m.index + m[0].length;
    const end = /\bEND\b/i.exec(sql.slice(body));
    const part = sql.slice(body, end ? body + end.index : sql.length);
    const when = /\bWHEN\s+/gi;
    let w: RegExpExecArray | null;
    while ((w = when.exec(part))) {
      const lit = literalAt(body + w.index + w[0].length);
      if (lit) push(m[1], m[2], columnAt(m), 'case when', lit);
    }
  }
  // col [NOT] LIKE | ILIKE 'pattern'
  const like = new RegExp(`${lead}\\s+(?:NOT\\s+)?(I?LIKE)\\s*(?=[Ee]?')`, 'gi');
  while ((m = like.exec(sql))) {
    push(m[1], m[2], columnAt(m), 'like', literalAt(m.index + m[0].length), m[3].toUpperCase() === 'ILIKE');
  }
  return read;
}

/** A LIKE pattern as a regular expression (% any run, _ one character, \ escapes). */
function likeRegex(pattern: string, insensitive: boolean): RegExp {
  let re = '';
  for (let i = 0; i < pattern.length; i++) {
    const c = pattern[i];
    if (c === '\\' && i + 1 < pattern.length) re += pattern[++i].replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    else if (c === '%') re += '[\\s\\S]*';
    else if (c === '_') re += '[\\s\\S]';
    else re += c.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  }
  return new RegExp(`^${re}$`, insensitive ? 'i' : '');
}

/** Whether a compared literal can match a value the column may hold. */
function matchesAllowed(c: Compare, allowed: string[]): boolean {
  if (c.form === 'like') {
    const re = likeRegex(c.value as string, Boolean(c.insensitive));
    return allowed.some((v) => re.test(v));
  }
  return allowed.includes(c.value as string);
}

/** Whether a Go string reads as SQL, or as a fragment of it (`status = 'x'` appended to a query built elsewhere). */
const SQL_HINT =
  /\b(?:SELECT|INSERT\s+INTO|UPDATE|DELETE\s+FROM|WHERE|JOIN|AND|OR|SET|CASE|ON\s+CONFLICT|WHEN|FILTER)\b|^\s*[A-Za-z_][A-Za-z0-9_.]*\s*(?:=|<>|!=|\s+(?:NOT\s+)?IN\b)\s*[('$]/i;

// ---------------------------------------------------------------------------
// Scan: resolve each comparison to a table and check it
// ---------------------------------------------------------------------------

interface Finding {
  file: string;
  line: number;
  table: string;
  column: string;
  value: string;
  form: Form;
  allowed: string[];
}

interface Scan {
  constrained: Map<string, string[]>;
  /** Literals compared with a constrained column and checked. */
  checked: number;
  checkedOn: Map<string, number>;
  checkedBy: Map<string, number>;
  findings: Map<string, Finding[]>;
  /** Comparisons of a constrained column with a parameter or an expression, by kind. */
  notLiteral: Map<string, number>;
  /** Comparisons of a constrained column name not tied to one table, by reason. */
  unresolved: Map<string, number>;
  unresolvedAt: string[];
}

const keyOf = (g: { file: string; table: string; column: string; value: string }) =>
  `${g.file} ${g.table}.${g.column} '${g.value}'`;

function bump(m: Map<string, number>, k: string) {
  m.set(k, (m.get(k) ?? 0) + 1);
}

function resolveColumn(
  read: Read,
  schema: Schema,
  qualifier: string | null,
  column: string,
  at: number,
): { table: string | null; why: string } {
  let key: string | null = read.scopeAt(at);
  while (key !== null) {
    const sc: Scope = read.scopes.get(key) ?? { parent: null, sources: new Map(), incomplete: false };
    if (qualifier !== null) {
      if (sc.sources.has(qualifier)) {
        const t = sc.sources.get(qualifier) as string | null;
        return t === null ? { table: null, why: 'qualifier names a CTE' } : { table: t, why: '' };
      }
      if (sc.incomplete) return { table: null, why: 'qualifier not resolved: the scope reads from a source that is not a plain table' };
    } else {
      if (sc.incomplete) return { table: null, why: 'unqualified, and the scope reads from a source that is not a plain table' };
      const names = [...new Set([...sc.sources.values()])];
      if (names.includes(null)) return { table: null, why: 'unqualified, and the scope reads from a CTE' };
      if (names.some((t) => !schema.tables.has(t as string))) {
        return { table: null, why: 'unqualified, and the scope reads from a table no migration creates' };
      }
      const has = names.filter((t) => schema.tables.get(t as string)?.columns.has(column)) as string[];
      if (has.length === 1) return { table: has[0], why: '' };
      if (has.length > 1) return { table: null, why: 'unqualified, and more than one table of the scope has the column' };
    }
    key = sc.parent;
  }
  return {
    table: null,
    why:
      qualifier !== null
        ? 'qualifier not defined in the same text (a fragment of a query built elsewhere)'
        : 'unqualified, and no table of the text has the column (a fragment of a query built elsewhere)',
  };
}

function scanSource(schema: Schema, files: { file: string; src: string }[]): Scan {
  const constrained = constrainedColumns(schema);
  const constrainedNames = new Set([...constrained.keys()].map((k) => k.split('.')[1]));
  const scan: Scan = {
    constrained,
    checked: 0,
    checkedOn: new Map(),
    checkedBy: new Map(),
    findings: new Map(),
    notLiteral: new Map(),
    unresolved: new Map(),
    unresolvedAt: [],
  };
  for (const { file, src } of files) {
    for (const t of goTexts(src)) {
      if (!SQL_HINT.test(t.text)) continue;
      const read = readSql(t.text);
      for (const c of read.compares) {
        const r = resolveColumn(read, schema, c.qualifier, c.column, c.at);
        let why = r.why;
        if (r.table !== null && !schema.tables.has(r.table)) why = 'table no migration creates';
        if (why) {
          if (!constrainedNames.has(c.column)) continue;
          bump(scan.unresolved, why);
          scan.unresolvedAt.push(
            `${file}:${lineOf(src, t, c.at)} ${c.column} ${c.form}${c.value === null ? '' : ` '${c.value}'`}: ${why}`,
          );
          continue;
        }
        const table = r.table as string;
        const allowed = constrained.get(`${table}.${c.column}`);
        if (!allowed) continue;
        if (c.kind !== 'literal') {
          bump(scan.notLiteral, `compared with ${c.kind === 'expression' ? 'an' : 'a'} ${c.kind}`);
          continue;
        }
        scan.checked++;
        bump(scan.checkedOn, `${table}.${c.column}`);
        bump(scan.checkedBy, c.form);
        if (matchesAllowed(c, allowed)) continue;
        const f: Finding = {
          file,
          line: lineOf(src, t, c.at),
          table,
          column: c.column,
          value: c.value as string,
          form: c.form,
          allowed,
        };
        scan.findings.set(keyOf(f), [...(scan.findings.get(keyOf(f)) ?? []), f]);
      }
    }
  }
  return scan;
}

function backendSource(): { file: string; src: string }[] {
  return goFiles(BACKEND).map((path) => ({
    file: relative(ROOT, path).split(sep).join('/'),
    src: readFileSync(path, 'utf8'),
  }));
}

const show = (m: Map<string, number>) =>
  [...m].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).map(([r, n]) => `${r}: ${n}`).join('; ') || 'none';

describe('literal values the backend SQL compares constrained columns with are values the migrations allow', () => {
  const schema = migrationSchema(readMigrations(MIGRATIONS));
  const scan = scanSource(schema, backendSource());

  const describeFinding = (k: string) => {
    const fs = scan.findings.get(k) ?? [];
    return `${k} (${fs.map((f) => `line ${f.line} ${f.form}`).join(', ')}; allowed: ${fs[0]?.allowed.join(', ')})`;
  };

  it('finds constrained columns in the migrations and compared literals in the Go source', () => {
    console.log(
      `constrained columns after the last migration: ${scan.constrained.size}; ` +
        `compared literals checked: ${scan.checked}; mismatches: ${scan.findings.size}`,
    );
    console.log(`constrained columns: ${[...scan.constrained.keys()].sort().join(', ')}`);
    console.log(`compared literals checked, by column: ${show(scan.checkedOn)}`);
    console.log(`compared literals checked, by form: ${show(scan.checkedBy)}`);
    console.log(`comparisons of a constrained column not checked (value not a literal): ${show(scan.notLiteral)}`);
    console.log(
      `comparisons of a constrained column name left unread (not tied to one table): ` +
        `${scan.unresolvedAt.length} (${show(scan.unresolved)})`,
    );
    console.log(`left unread, one by one:\n${scan.unresolvedAt.join('\n')}`);
    expect(scan.constrained.size).toBeGreaterThan(0);
    expect(scan.checked).toBeGreaterThan(0);
  });

  it('every compared literal is a value the column may hold, apart from the listed gaps', () => {
    const known = new Set(KNOWN_GAPS.map(keyOf));
    const fresh = [...scan.findings.keys()].filter((k) => !known.has(k)).sort().map(describeFinding);
    expect(fresh, `compared with a value the column's CHECK or enum does not allow:\n${fresh.join('\n')}`).toEqual([]);
  });

  it('every listed gap is still a gap', () => {
    const stale = KNOWN_GAPS.map(keyOf).filter((k) => !scan.findings.has(k));
    expect(stale, `listed but no longer a gap:\n${stale.join('\n')}`).toEqual([]);
  });

  it('every listed gap has a reason and appears once', () => {
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) expect(g.why.trim().length, keyOf(g)).toBeGreaterThan(0);
  });

  it('the reader reports a disallowed value, passes an allowed one, resolves aliases and honours later migrations', () => {
    const small = migrationSchema([
      {
        name: '001_create.sql',
        sql: `CREATE TYPE mood AS ENUM ('happy', 'sad');
              CREATE TABLE jobs (
                id INT PRIMARY KEY,
                status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'done')),
                feeling mood,
                kind TEXT
              );
              CREATE TABLE runs (
                id INT,
                job_id INT,
                state TEXT,
                CONSTRAINT runs_state_ok CHECK (state = ANY (ARRAY['ok'::text, 'failed'::text]))
              );
              -- CREATE TABLE jobs (status TEXT CHECK (status IN ('never')));`,
      },
      {
        name: '002_rename_status.sql',
        sql: `ALTER TABLE jobs DROP CONSTRAINT jobs_status_check;
              ALTER TABLE jobs ADD CONSTRAINT jobs_status_check CHECK (status IN ('pending', 'running', 'done'));
              ALTER TYPE mood RENAME VALUE 'sad' TO 'blue';`,
      },
    ]);
    expect([...constrainedColumns(small)].sort()).toEqual([
      ['jobs.feeling', ['blue', 'happy']],
      ['jobs.status', ['done', 'pending', 'running']],
      ['runs.state', ['failed', 'ok']],
    ]);

    const src = [
      /* 1 */ "q := `SELECT id FROM jobs WHERE status = 'pending'`",
      /* 2 */ "q = `SELECT id FROM jobs j WHERE j.status = 'queued'`",
      /* 3 */ "q = `SELECT 1 FROM jobs AS j JOIN runs r ON r.job_id = j.id AND r.state <> 'crashed' WHERE j.status != 'done'`",
      /* 4 */ "q = `SELECT CASE WHEN j.feeling = 'sad' THEN 1 END, CASE r.state WHEN 'ok' THEN 1 WHEN 'lost' THEN 2 END FROM jobs j, runs r`",
      /* 5 */ "q = `SELECT 1 FROM jobs WHERE status NOT IN ('running', 'stale') AND 'cancelled' = status`",
      /* 6 */ "q = `SELECT 1 FROM runs WHERE state = ANY (ARRAY['ok', 'gone']) AND state::text LIKE 'fail%' AND state LIKE 'zz%'`",
      /* 7 */ 'q = "SELECT 1 FROM jobs x " +',
      /* 8 */ '    "WHERE x.status = \'old\'"',
      /* 9 */ "q = `UPDATE jobs SET status = 'whatever' WHERE status = $1 AND kind = 'free text'`",
      /* 10 */ 'filters = append(filters, "status = \'pending\'")',
      /* 11 */ "q = fmt.Sprintf(`SELECT 1 FROM %s WHERE status = 'nope'`, t)",
      /* 12 */ "q = `WITH c AS (SELECT * FROM jobs) SELECT 1 FROM c WHERE c.status = 'nope'`",
      /* 13 */ "q = `SELECT 1 FROM jobs WHERE id IN (SELECT job_id FROM runs WHERE state IS DISTINCT FROM 'lost')`",
    ].join('\n');
    const s = scanSource(small, [{ file: 'x.go', src }]);
    const found = [...s.findings.values()]
      .flat()
      .map((f) => [f.line, `${f.table}.${f.column}`, f.value, f.form])
      .sort((a, b) => (a[0] as number) - (b[0] as number) || `${a[1]} ${a[2]}`.localeCompare(`${b[1]} ${b[2]}`));
    expect(found).toEqual([
      [2, 'jobs.status', 'queued', 'equals'], // allowed once, renamed away by the later migration
      [3, 'runs.state', 'crashed', 'not equals'], // a JOIN condition, through the alias r
      [4, 'jobs.feeling', 'sad', 'equals'], // an enum label renamed by the later migration
      [4, 'runs.state', 'lost', 'case when'],
      [5, 'jobs.status', 'cancelled', 'equals'], // the literal first
      [5, 'jobs.status', 'stale', 'not in'],
      [6, 'runs.state', 'gone', 'any/all'],
      [6, 'runs.state', 'zz%', 'like'],
      [8, 'jobs.status', 'old', 'equals'], // joined across `+`, alias x
      [13, 'runs.state', 'lost', 'distinct from'],
    ]);
    // Allowed values pass: 'pending' (1), 'done' (3), 'ok' (4, 6), 'running' (5), 'fail%' (6).
    expect(s.checked).toBe(found.length + 6);
    // The SET of line 9 is a write, not a comparison; its WHERE compares with a parameter.
    expect(Object.fromEntries(s.notLiteral)).toEqual({ 'compared with a parameter': 1 });
    expect(Object.fromEntries(s.unresolved)).toEqual({
      'unqualified, and no table of the text has the column (a fragment of a query built elsewhere)': 1,
      'unqualified, and the scope reads from a source that is not a plain table': 1,
      'qualifier names a CTE': 1,
    });
  });
});
