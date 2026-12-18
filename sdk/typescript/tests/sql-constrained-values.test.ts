import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every string literal the backend's own SQL writes to, or compares with, a
 * column the migrations limit to a set of values is one of those values.
 * PostgreSQL refuses a write the constraint does not allow ("new row ...
 * violates check constraint") only at run time, on the one path that runs it,
 * and a comparison with a value the column can never hold is a branch that
 * never matches. Neither go build nor go vet sees either.
 *
 * Read: the migrations under apps/backend/migrations, applied in name order;
 * within a file, statements in text order. A CHECK whose whole body is
 * `column IN ('a', ...)`, `column = ANY (ARRAY['a', ...])` or `column = 'a'`
 * (column level or table level, in CREATE TABLE or ALTER TABLE ADD) limits that
 * column; a column whose type is made by CREATE TYPE ... AS ENUM is limited to
 * the enum's labels. DROP CONSTRAINT (by name, PostgreSQL's <table>_<column>_check
 * for an unnamed one), DROP / RENAME COLUMN, RENAME TO, DROP TABLE, ALTER
 * COLUMN TYPE, ALTER TYPE ADD VALUE / RENAME VALUE / RENAME TO and DROP TYPE
 * are followed, so the sets are those after the last migration. A column with
 * more than one such limit may hold only the values all of them allow.
 * Other CHECKs (ranges, regular expressions, expressions over two columns) are
 * left out.
 *
 * Then every string literal of the non-test .go files under apps/backend (not
 * tests/, testdata/ or migrations/). In it: the VALUES (or SELECT list) of an
 * INSERT INTO with a column list, the SET of an UPDATE and of ON CONFLICT DO
 * UPDATE (writes), and `column = | <> | != 'x'`, `column [NOT] IN ('x', ...)`,
 * `column = ANY (ARRAY['x', ...])`, `column IS [NOT] DISTINCT FROM 'x'` and
 * `CASE column WHEN 'x'` (comparisons). Each SELECT of the literal (a
 * parenthesised subquery or CTE body, a UNION branch) is a scope holding the
 * tables and aliases it names after FROM, JOIN, UPDATE and INTO. A qualified
 * column is resolved through the alias, looked up from its own scope outward;
 * an unqualified one in the innermost scope where exactly one table has it,
 * and only while every source on the way is a table the migrations create (a
 * correlated subquery sees the scopes around it). A value
 * bound as a parameter ($1 and the like), a value that is an expression, and a
 * statement or column the text does not resolve (a table formatted at run
 * time, a query built in pieces, a CTE or subquery source) are counted and
 * printed, never guessed. The test only reads files: no database, no server.
 *
 * KNOWN_GAPS lists today's mismatches. A mismatch not on the list fails the
 * test, and so does a listed entry that is no longer a mismatch. To list one,
 * copy the file, line, table, column, literal, use and allowed set the failure
 * prints, with the reason it stands; to remove one (the Go code or a migration
 * was mended), delete its entry.
 */

interface Gap {
  /** Relative to the repository root. */
  file: string;
  /** The first line it was found on when listed; information only. */
  line: number;
  table: string;
  column: string;
  literal: string;
  use: 'write' | 'compare';
  /** The column's allowed values after the last migration, sorted. */
  allowed: string[];
  /** Why the mismatch stands. */
  why: string;
}

// Empty when this test landed: every literal it checked was allowed.
const KNOWN_GAPS: Gap[] = [];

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
 * input, so an offset in it is an offset in the source, where the literal's
 * text can be read.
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

const CAST = String.raw`(?:\s*::\s*[A-Za-z_][A-Za-z0-9_ ]*(?:\(\d+\))?(?:\[\])?)*`;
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
// Migrations: the allowed values of each limited column
// ---------------------------------------------------------------------------

interface ValueCheck {
  name: string;
  column: string;
  values: string[];
  migration: string;
}

interface Table {
  /** Column name to its type name (bare, lower case). */
  columns: Map<string, string>;
  checks: ValueCheck[];
}

interface Schema {
  tables: Map<string, Table>;
  enums: Map<string, string[]>;
  /** Value CHECKs and enum types read, dropped ones included. */
  limitsRead: number;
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
  let limitsRead = 0;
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

    /** The CHECKs of a column definition or constraint item, at `start` in the file. */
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
        out.push({ name, column: v.column, values: v.values, migration: f.name });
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
          if (ifNotExists && tables.has(table)) return; // a no-op in PostgreSQL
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
          limitsRead += t.checks.length;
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
              const found = t ? checksIn(piece, table, null) : [];
              limitsRead += found.length;
              t?.checks.push(...found);
            } else if ((x = new RegExp(`^ADD\\s+(?:COLUMN\\s+)?(IF\\s+NOT\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[2].startsWith('"') && NOT_A_COLUMN.has(x[2].toLowerCase())) continue;
              const name = identName(x[2]);
              if (!t || (x[1] && t.columns.has(name))) continue; // IF NOT EXISTS on a column that exists: a no-op
              t.columns.set(name, typeOf(a.slice(x[0].length)));
              const found = checksIn(piece, table, name);
              limitsRead += found.length;
              t.checks.push(...found);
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
          if (!values) return;
          enums.set(name, [...values]);
          limitsRead++;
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
  return { tables, enums, limitsRead };
}

/** The values a column may hold after the last migration, or null when it is not limited. */
function allowedValues(schema: Schema, table: string, column: string): string[] | null {
  const t = schema.tables.get(table);
  if (!t || !t.columns.has(column)) return null;
  const sets: string[][] = t.checks.filter((c) => c.column === column).map((c) => c.values);
  const e = schema.enums.get(t.columns.get(column) as string);
  if (e) sets.push(e);
  if (sets.length === 0) return null;
  return [...new Set(sets[0].filter((v) => sets.every((s) => s.includes(v))))].sort();
}

/** Every limited column: `table.column` to its allowed values. */
function limitedColumns(schema: Schema): Map<string, string[]> {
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
// Go source: string literals with their offsets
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

// ---------------------------------------------------------------------------
// SQL in a Go literal: sources, writes and comparisons
// ---------------------------------------------------------------------------

/** Words that end a table reference rather than alias it. */
const KEYWORDS = new Set(
  (
    'where set on join left right inner outer full cross natural lateral group order limit offset returning ' +
    'values using having union except intersect for window default select and or not overriding do as ' +
    'tablesample with into from in is null case when then else end'
  ).split(' '),
);

interface Use {
  /** Offset in the literal. */
  at: number;
  qualifier: string | null;
  column: string;
  use: 'write' | 'compare';
  /** The string literal, or null for a parameter or an expression. */
  literal: string | null;
  /** 'literal', 'parameter' or 'expression'. */
  kind: 'literal' | 'parameter' | 'expression';
  /** A table the statement names for the column (INSERT and UPDATE targets). */
  table?: string;
}

/** One SELECT (a subquery or a UNION branch counts as its own): the sources its FROM, JOIN, UPDATE and INTO name. */
interface Scope {
  /** The scope this one is nested in, or null at the top. */
  parent: string | null;
  /** Alias or table name to the table, null when the source is a CTE. */
  sources: Map<string, string | null>;
  /** A source the text does not give as a plain table name (formatted, a function, a subquery, LATERAL). */
  incomplete: boolean;
}

interface Read {
  uses: Use[];
  scopes: Map<string, Scope>;
  /** The scope a literal offset lies in. */
  scopeAt: (at: number) => string;
  /** INSERT or UPDATE statements whose target, column list or value list the text does not give. */
  unread: string[];
}

function classify(raw: string): { kind: Use['kind']; literal: string | null } {
  const v = literalValue(raw);
  if (v !== null) return { kind: 'literal', literal: v };
  if (ONE_PARAM.test(raw)) return { kind: 'parameter', literal: null };
  return { kind: 'expression', literal: null };
}

/** The end of a top-level clause starting at `from`: the first of `enders` at depth zero, or the end. */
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
  const setColumns = new Set<number>();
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
  const read: Read = { uses: [], scopes, scopeAt, unread: [] };

  // Sources: FROM (and its comma list), JOIN, UPDATE, INTO. EXTRACT(x FROM ...) and IS DISTINCT FROM are not sources.
  const ctes = new Set<string>();
  const cte = new RegExp(`(${IDENT})\\s+AS\\s+(?:NOT\\s+)?(?:MATERIALIZED\\s+)?\\(`, 'gi');
  while ((m = cte.exec(sql))) ctes.add(identName(m[1]));
  const sourceRe = /\b(FROM|JOIN|UPDATE|INTO)\b/gi;
  while ((m = sourceRe.exec(sql))) {
    const word = m[1].toUpperCase();
    const before = sql.slice(Math.max(0, m.index - 40), m.index);
    if (word === 'FROM' && /(?:\bDISTINCT|\bEXTRACT\s*\(\s*\w+|\bSUBSTRING\s*\([^()]*|\bTRIM\s*\([^()]*)\s*$/i.test(before)) continue;
    if (word === 'UPDATE' && /\b(?:DO|FOR(?:\s+NO\s+KEY)?)\s*$/i.test(before)) continue; // DO UPDATE, FOR UPDATE
    const sc = scope(m.index);
    let at = m.index + m[0].length;
    for (;;) {
      const after = sql.slice(at);
      const t = new RegExp(`^\\s+(?:ONLY\\s+)?(${QNAME})(?![%{A-Za-z0-9_$.])`, 'i').exec(after);
      if (!t || /^\s+LATERAL\b/i.test(after)) {
        sc.incomplete = true;
        break;
      }
      const name = bareName(t[1]);
      let next = after.slice(t[0].length);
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

  // INSERT INTO t (cols) VALUES (...), (...) | SELECT ...
  const insert = new RegExp(`\\bINSERT\\s+INTO\\b`, 'gi');
  const inserts: { at: number; table: string }[] = [];
  while ((m = insert.exec(sql))) {
    const rest = sql.slice(m.index + m[0].length);
    const head = new RegExp(`^\\s+(${QNAME})(?![%{A-Za-z0-9_$.])(?:\\s+AS\\s+${IDENT})?\\s*`, 'i').exec(rest);
    if (!head) {
      read.unread.push('INSERT whose table is formatted at run time or in another piece');
      continue;
    }
    const table = bareName(head[1]);
    inserts.push({ at: m.index, table });
    const open = m.index + m[0].length + head[0].length;
    if (sql[open] !== '(') {
      read.unread.push('INSERT with no column list in the text');
      continue;
    }
    const close = closeParen(sql, open);
    if (close < 0) {
      read.unread.push('INSERT whose column list continues in another piece');
      continue;
    }
    const cols: { name: string; at: number }[] = [];
    let plain = true;
    for (const p of topLevelSplit(sql.slice(open + 1, close), open + 1)) {
      const c = new RegExp(`^\\s*(${IDENT})\\s*$`).exec(p.text);
      if (!c) plain = false;
      else cols.push({ name: identName(c[1]), at: p.start + p.text.indexOf(c[1]) });
    }
    if (!plain) {
      read.unread.push('INSERT whose column list is formatted at run time');
      continue;
    }
    let i = close + 1;
    const after = sql.slice(i);
    const values = /^\s*VALUES\s*/i.exec(after);
    const select = /^\s*SELECT\s+(?:DISTINCT\s+)?/i.exec(after);
    const rows: Piece[][] = [];
    if (values) {
      i += values[0].length;
      for (;;) {
        if (sql[i] !== '(') {
          read.unread.push('INSERT whose VALUES are formatted at run time or in another piece');
          break;
        }
        const end = closeParen(sql, i);
        if (end < 0) {
          read.unread.push('INSERT whose VALUES continue in another piece');
          break;
        }
        rows.push(topLevelSplit(sql.slice(i + 1, end), i + 1));
        const more = /^\s*,\s*/.exec(sql.slice(end + 1));
        if (!more) break;
        i = end + 1 + more[0].length;
      }
    } else if (select) {
      const from = i + select[0].length;
      const end = clauseEnd(sql, from, /^(?:FROM|WHERE|ON\s+CONFLICT|RETURNING|UNION|GROUP|ORDER|LIMIT)\b/i);
      rows.push(
        topLevelSplit(sql.slice(from, end), from).map((p) => {
          const as = new RegExp(`\\s+(?:AS\\s+)?${IDENT}\\s*$`, 'i').exec(p.text);
          return as && !/'\s*$/.test(p.text.slice(0, as.index + 1)) && !/^\s*'/.test(p.text) ? { text: p.text.slice(0, as.index), start: p.start } : p;
        }),
      );
    } else {
      read.unread.push('INSERT whose rows come from something other than VALUES or SELECT');
    }
    for (const row of rows) {
      if (row.length !== cols.length) {
        read.unread.push('INSERT whose values do not line up with its column list');
        continue;
      }
      row.forEach((p, k) => {
        const c = classify(text.slice(p.start, p.start + p.text.length));
        read.uses.push({ at: cols[k].at, qualifier: null, column: cols[k].name, use: 'write', table, ...c });
      });
    }
  }

  // UPDATE t SET ..., and ON CONFLICT ... DO UPDATE SET ...
  const sets: { table: string | null; at: number }[] = [];
  const update = new RegExp(`\\bUPDATE\\s+(?:ONLY\\s+)?`, 'gi');
  while ((m = update.exec(sql))) {
    const before = sql.slice(Math.max(0, m.index - 20), m.index);
    if (/\bDO\s*$/i.test(before) || /\bFOR\s*(?:NO\s+KEY\s+)?$/i.test(before)) continue;
    const rest = sql.slice(m.index + m[0].length);
    const head = new RegExp(`^(${QNAME})(?![%{A-Za-z0-9_$.])(?:\\s+(?:AS\\s+)?(${IDENT}))?\\s+SET\\b`, 'i').exec(rest);
    if (!head) {
      if (/^\s*$|%|\{/.test(rest.slice(0, 40)) || new RegExp(`^${QNAME}\\s*$`).test(rest)) {
        read.unread.push('UPDATE whose table or SET is formatted at run time or in another piece');
      }
      continue;
    }
    sets.push({ table: bareName(head[1]), at: m.index + m[0].length + head[0].length });
  }
  const doUpdate = /\bDO\s+UPDATE\s+SET\b/gi;
  while ((m = doUpdate.exec(sql))) {
    const owner = inserts.filter((x) => x.at < (m as RegExpExecArray).index).pop();
    sets.push({ table: owner ? owner.table : null, at: m.index + m[0].length });
  }
  for (const s of sets) {
    const end = clauseEnd(sql, s.at, /^(?:WHERE|FROM|RETURNING)\b/i);
    for (const p of topLevelSplit(sql.slice(s.at, end), s.at)) {
      const a = new RegExp(`^\\s*(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})\\s*=(?!=)`).exec(p.text);
      if (!a) continue; // (a, b) = (...) or a formatted piece: not a plain assignment
      const at = p.start + a[0].indexOf(a[2], a[1] ? a[0].indexOf('.') : 0);
      setColumns.add(at);
      const value = p.start + a[0].length;
      const c = classify(text.slice(value, p.start + p.text.length));
      if (s.table === null) read.unread.push('DO UPDATE SET whose INSERT is in another piece');
      read.uses.push({
        at,
        qualifier: null,
        column: identName(a[2]),
        use: 'write',
        ...(s.table === null ? {} : { table: s.table }),
        ...c,
      });
    }
  }

  // Comparisons.
  const lead = `(?<![A-Za-z0-9_$".:])(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})`;
  const compare = (q: string | undefined, col: string, at: number, raw: string) => {
    if (KEYWORDS.has(col.toLowerCase())) return;
    const c = classify(raw);
    read.uses.push({ at, qualifier: q ? identName(q) : null, column: identName(col), use: 'compare', ...c });
  };
  const literalAt = (i: number): string => {
    const r = new RegExp(String.raw`^(?:[Ee](?='))?'(?:[^']|'')*'${CAST}`).exec(text.slice(i));
    return r ? r[0] : '';
  };
  const columnAt = (x: RegExpExecArray) => x.index + x[0].indexOf(x[2], x[1] ? x[0].indexOf('.') + 1 : 0);
  const eq = new RegExp(`${lead}\\s*(?:=|<>|!=|\\s+IS\\s+(?:NOT\\s+)?DISTINCT\\s+FROM)\\s*(?=[Ee]?')`, 'gi');
  while ((m = eq.exec(sql))) {
    const at = columnAt(m);
    if (setColumns.has(at)) continue;
    compare(m[1], m[2], at, literalAt(m.index + m[0].length));
  }
  const param = new RegExp(`${lead}\\s*(?:=|<>|!=)\\s*(?=\\$\\d)`, 'gi');
  while ((m = param.exec(sql))) {
    const at = columnAt(m);
    if (setColumns.has(at)) continue;
    const p = /^\$\d+/.exec(sql.slice(m.index + m[0].length)) as RegExpExecArray;
    compare(m[1], m[2], at, p[0]);
  }
  const inList = new RegExp(`${lead}\\s+(?:NOT\\s+)?IN\\s*\\(`, 'gi');
  while ((m = inList.exec(sql))) {
    const open = m.index + m[0].length - 1;
    const close = closeParen(sql, open);
    if (close < 0 || /^\s*(?:SELECT|WITH)\b/i.test(sql.slice(open + 1, close))) continue;
    for (const p of topLevelSplit(sql.slice(open + 1, close), open + 1)) {
      compare(m[1], m[2], columnAt(m), text.slice(p.start, p.start + p.text.length));
    }
  }
  const any = new RegExp(`${lead}\\s*(?:=|<>|!=)\\s*ANY\\s*\\(\\s*`, 'gi');
  while ((m = any.exec(sql))) {
    const i = m.index + m[0].length;
    const arr = /^ARRAY\s*\[/i.exec(sql.slice(i));
    if (!arr) {
      const p = /^\$\d+/.exec(sql.slice(i));
      if (p) compare(m[1], m[2], columnAt(m), p[0]);
      continue;
    }
    const open = i + arr[0].length - 1;
    const close = closeParen(sql, open, '[', ']');
    if (close < 0) continue;
    for (const p of topLevelSplit(sql.slice(open + 1, close), open + 1)) {
      compare(m[1], m[2], columnAt(m), text.slice(p.start, p.start + p.text.length));
    }
  }
  const simpleCase = new RegExp(`\\bCASE\\s+(?:(${IDENT})\\s*\\.\\s*)?(${IDENT})\\s+(?=WHEN\\b)`, 'gi');
  while ((m = simpleCase.exec(sql))) {
    if (KEYWORDS.has(m[2].toLowerCase())) continue;
    const end = /\bEND\b/i.exec(sql.slice(m.index + m[0].length));
    const body = m.index + m[0].length;
    const stop = end ? body + end.index : sql.length;
    const when = /\bWHEN\s+/gi;
    let w: RegExpExecArray | null;
    const part = sql.slice(body, stop);
    while ((w = when.exec(part))) {
      const i = body + w.index + w[0].length;
      const lit = literalAt(i);
      if (lit) compare(m[1], m[2], m.index + m[0].lastIndexOf(m[2]), lit);
    }
  }
  return read;
}

/** Whether a Go string literal reads as SQL. */
const SQL_HINT = /\b(?:SELECT|INSERT\s+INTO|UPDATE|DELETE\s+FROM|WHERE|JOIN|AND|OR|SET|CASE|ON\s+CONFLICT)\b/;

// ---------------------------------------------------------------------------
// Scan: resolve each use to a table and check it against the allowed values
// ---------------------------------------------------------------------------

interface Finding {
  file: string;
  line: number;
  table: string;
  column: string;
  literal: string;
  use: 'write' | 'compare';
  allowed: string[];
}

interface Scan {
  limited: Map<string, string[]>;
  checked: number;
  /** Literals checked, by table.column. */
  checkedOn: Map<string, number>;
  findings: Map<string, Finding[]>;
  /** Uses of a limited column whose value is a parameter or an expression, by kind. */
  notLiteral: Map<string, number>;
  /** Uses whose table or column the text does not resolve, by reason. */
  unresolved: Map<string, number>;
  /** Each unresolved use of a limited column name: file:line column, reason. */
  unresolvedAt: string[];
  /** Statements not read, by reason. */
  unread: Map<string, number>;
}

const keyOf = (g: { file: string; table: string; column: string; literal: string; use: string }) =>
  `${g.file} ${g.table}.${g.column} ${g.use} '${g.literal}'`;

function bump(m: Map<string, number>, k: string) {
  m.set(k, (m.get(k) ?? 0) + 1);
}

/**
 * The table a column use refers to, walking from its own scope out to the
 * scopes it is nested in (a correlated subquery sees the outer sources), or
 * why it does not resolve.
 */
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
    why: qualifier !== null ? 'qualifier not defined in the same literal' : 'unqualified, and no table of the literal has the column',
  };
}

function scanSource(schema: Schema, files: { file: string; src: string }[]): Scan {
  const limited = limitedColumns(schema);
  const limitedNames = new Set([...limited.keys()].map((k) => k.split('.')[1]));
  const scan: Scan = {
    limited,
    checked: 0,
    checkedOn: new Map(),
    findings: new Map(),
    notLiteral: new Map(),
    unresolved: new Map(),
    unresolvedAt: [],
    unread: new Map(),
  };
  for (const { file, src } of files) {
    for (const lit of goLiterals(src)) {
      if (!SQL_HINT.test(lit.text)) continue;
      const read = readSql(lit.text);
      read.unread.forEach((r) => bump(scan.unread, r));
      for (const u of read.uses) {
        let table: string | null = null;
        let why = '';
        if (u.table !== undefined) table = u.table;
        else {
          const r = resolveColumn(read, schema, u.qualifier, u.column, u.at);
          table = r.table;
          why = r.why;
        }
        if (table !== null && !schema.tables.has(table)) why = `no migration creates ${table}`;
        if (why) {
          if (!limitedNames.has(u.column)) continue;
          bump(scan.unresolved, why.startsWith('no migration creates') ? 'table no migration creates' : why);
          const line = lit.raw ? lineAt(src, lit.start + u.at) : lineAt(src, lit.start);
          scan.unresolvedAt.push(`${file}:${line} ${u.column} (${u.use}${u.literal === null ? '' : ` '${u.literal}'`}): ${why}`);
          continue;
        }
        table = table as string;
        const allowed = limited.get(`${table}.${u.column}`);
        if (!allowed) continue;
        if (u.kind !== 'literal') {
          bump(scan.notLiteral, `${u.use} of ${u.kind === 'expression' ? 'an' : 'a'} ${u.kind}`);
          continue;
        }
        scan.checked++;
        bump(scan.checkedOn, `${table}.${u.column}`);
        if (allowed.includes(u.literal as string)) continue;
        const line = lit.raw ? lineAt(src, lit.start + u.at) : lineAt(src, lit.start);
        const f: Finding = { file, line, table, column: u.column, literal: u.literal as string, use: u.use, allowed };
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
  [...m].sort((a, b) => b[1] - a[1]).map(([r, n]) => `${r}: ${n}`).join('; ') || 'none';

describe('literal values the backend SQL writes to constrained columns are values the migrations allow', () => {
  const schema = migrationSchema(readMigrations(MIGRATIONS));
  const scan = scanSource(schema, backendSource());

  const describeFinding = (k: string) => {
    const fs = scan.findings.get(k) ?? [];
    return `${k} (line ${fs.map((f) => f.line).join(', ')}; allowed: ${fs[0]?.allowed.join(', ')})`;
  };

  it('reads limited columns from the migrations and checks literals from the Go source', () => {
    expect(scan.limited.size).toBeGreaterThan(0);
    expect(scan.checked).toBeGreaterThan(0);
    console.log(
      `limited columns at the end of the migrations: ${scan.limited.size}; literals checked: ${scan.checked}; ` +
        `mismatches: ${scan.findings.size}`,
    );
    console.log(`limited columns: ${[...scan.limited.keys()].sort().join(', ')}`);
    console.log(`literals checked, by column: ${show(scan.checkedOn)}`);
    console.log(`limited-column values not checked (not literals): ${show(scan.notLiteral)}`);
    console.log(`literals or values of a limited column name not resolved to a table: ${show(scan.unresolved)}`);
    console.log(`INSERT / UPDATE statements not read: ${show(scan.unread)}`);
    console.log(`not resolved, one by one:\n${scan.unresolvedAt.join('\n')}`);
  });

  it('every literal written to or compared with a limited column is allowed, apart from the listed gaps', () => {
    const known = new Set(KNOWN_GAPS.map(keyOf));
    const fresh = [...scan.findings.keys()].filter((k) => !known.has(k)).sort().map(describeFinding);
    expect(fresh, `literal the column's CHECK or enum does not allow:\n${fresh.join('\n')}`).toEqual([]);
  });

  it('every listed gap is still a mismatch, with the allowed set it lists', () => {
    const stale = KNOWN_GAPS.map(keyOf).filter((k) => !scan.findings.has(k));
    expect(stale, `listed but no longer a mismatch:\n${stale.join('\n')}`).toEqual([]);
    for (const g of KNOWN_GAPS) {
      expect([...g.allowed].sort(), keyOf(g)).toEqual(scan.limited.get(`${g.table}.${g.column}`));
    }
  });

  it('every listed gap has a reason and appears once', () => {
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) expect(g.why.trim().length, keyOf(g)).toBeGreaterThan(0);
  });

  it('the migration reader follows value CHECKs and enums to the last migration', () => {
    const small = migrationSchema([
      {
        name: '001.sql',
        sql: `CREATE TYPE mood AS ENUM ('happy', 'sad');
              CREATE TABLE t (
                id UUID PRIMARY KEY,
                status TEXT NOT NULL DEFAULT 'a' CHECK (status IN ('a', 'b')),
                kind VARCHAR(10) CHECK (
                    kind IN ('x', 'y, z')
                ),
                n INT CHECK (n >= 0),
                feeling mood,
                tag TEXT,
                gone TEXT CHECK (gone = 'g'),
                CONSTRAINT t_tag_ok CHECK (tag = ANY (ARRAY['p'::text, 'q'::text]))
              );
              -- CREATE TABLE t (status TEXT CHECK (status IN ('never')));
              CREATE TABLE IF NOT EXISTS t (status TEXT CHECK (status IN ('never')));`,
      },
      {
        name: '002.sql',
        sql: `ALTER TABLE t DROP CONSTRAINT IF EXISTS t_status_check;
              ALTER TABLE t ADD CONSTRAINT t_status_check CHECK (status IN ('a', 'b', 'c'));
              ALTER TABLE t ADD CONSTRAINT t_status_narrow CHECK ((status IN ('a', 'c', 'd')));
              ALTER TYPE mood ADD VALUE IF NOT EXISTS 'calm';
              ALTER TYPE mood RENAME VALUE 'sad' TO 'blue';
              ALTER TABLE t RENAME COLUMN kind TO sort;
              ALTER TABLE t DROP COLUMN gone, ADD COLUMN level TEXT CHECK (level IN ('lo', 'hi'));
              ALTER TABLE t RENAME TO w;`,
      },
    ]);
    expect([...limitedColumns(small)].sort()).toEqual([
      ['w.feeling', ['blue', 'calm', 'happy']],
      ['w.level', ['hi', 'lo']],
      ['w.sort', ['x', 'y, z']],
      ['w.status', ['a', 'c']],
      ['w.tag', ['p', 'q']],
    ]);
  });

  it('the Go reader finds writes and comparisons, and counts what it cannot resolve', () => {
    const small = migrationSchema([
      {
        name: '001.sql',
        sql: `CREATE TABLE w (id INT, status TEXT CHECK (status IN ('a', 'b')), owner INT);
              CREATE TABLE v (id INT, status TEXT CHECK (status IN ('a', 'z')));
              CREATE TABLE u (id INT);`,
      },
    ]);
    const src = [
      'q := `INSERT INTO w (id, status) VALUES ($1, \'a\'), ($2, \'c\')',
      '      ON CONFLICT (id) DO UPDATE SET status = \'d\'`',
      'q = `UPDATE w SET status = \'e\', owner = $1 WHERE status = \'f\' AND status <> $2`',
      'q = `SELECT 1 FROM w x JOIN v y ON y.id = x.id WHERE x.status IN (\'a\', \'g\') AND y.status = \'z\'`',
      'q = `SELECT 1 FROM w JOIN v ON v.id = w.id WHERE status = \'h\'`',
      'q = fmt.Sprintf(`SELECT 1 FROM %s WHERE status = \'i\'`, t)',
      'q = " AND status = \'j\'"',
      'q = `INSERT INTO w (id, status) SELECT id, \'k\' FROM v`',
      'q = `SELECT CASE w.status WHEN \'a\' THEN 1 WHEN \'m\' THEN 2 END FROM w WHERE w.status = ANY (ARRAY[\'b\', \'n\'])`',
      'q = `UPDATE %s SET status = \'o\'`',
      'q = `INSERT INTO v (id, status) VALUES ($1, $2::text), ($3, COALESCE($4, \'a\'))`',
      'q = `SELECT 1 FROM w WHERE status = \'p\' UNION ALL SELECT 1 FROM v WHERE status = \'q\'`',
      'q = `SELECT 1 FROM w WHERE status IN (SELECT status FROM v WHERE status = \'r\')`',
      'q = `SELECT 1 FROM v WHERE EXISTS (SELECT 1 FROM u WHERE u.id = v.id AND status = \'s\')`',
      'q = `WITH c AS (SELECT * FROM w) SELECT 1 FROM c WHERE c.status = \'t\'`',
    ].join('\n');
    const scan = scanSource(small, [{ file: 'x.go', src }]);
    const found = [...scan.findings.values()].flat().map((f) => [f.line, f.table, f.literal, f.use]);
    expect(found.sort((a, b) => (a[0] as number) - (b[0] as number) || String(a[2]).localeCompare(String(b[2])))).toEqual([
      [1, 'w', 'c', 'write'],
      [2, 'w', 'd', 'write'],
      [3, 'w', 'e', 'write'],
      [3, 'w', 'f', 'compare'],
      [4, 'w', 'g', 'compare'],
      [8, 'w', 'k', 'write'],
      [9, 'w', 'm', 'compare'],
      [9, 'w', 'n', 'compare'],
      [12, 'w', 'p', 'compare'],
      [12, 'v', 'q', 'compare'],
      [13, 'v', 'r', 'compare'],
      [14, 'v', 's', 'compare'],
    ]);
    expect(scan.checked).toBe(17);
    expect(Object.fromEntries(scan.notLiteral)).toEqual({
      'write of a parameter': 1,
      'write of an expression': 1,
      'compare of a parameter': 1,
    });
    expect(Object.fromEntries(scan.unresolved)).toEqual({
      'unqualified, and more than one table of the scope has the column': 1,
      'unqualified, and the scope reads from a source that is not a plain table': 2,
      'unqualified, and no table of the literal has the column': 1,
      'qualifier names a CTE': 1,
    });
    expect(Object.fromEntries(scan.unread)).toEqual({
      'UPDATE whose table or SET is formatted at run time or in another piece': 1,
    });
  });
});
