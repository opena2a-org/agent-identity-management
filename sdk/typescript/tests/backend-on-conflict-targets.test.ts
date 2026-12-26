import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every ON CONFLICT target of an INSERT in the backend's own Go source is a
 * unique key the migrations create on that table. PostgreSQL refuses an
 * INSERT whose conflict target matches no primary key, unique constraint or
 * unique index ("there is no unique or exclusion constraint matching the ON
 * CONFLICT specification") on every call, and neither go build nor go vet
 * sees it.
 *
 * Read: the non-test .go files under apps/backend. Every ON CONFLICT inside a
 * Go string literal is a statement; the table is the one the last
 * INSERT INTO before it in the same literal writes, and the target is either
 * a column list or ON CONSTRAINT <name>. Literals joined with + are read as
 * one, and a name joined between them stands as text the test does not know.
 * The parts a has(query, "...", "...") call looks for in a statement, as the
 * in-memory stores under internal/testutil match theirs, are read as one
 * statement too: a store that answers a target PostgreSQL would refuse hides it.
 *
 * The migrations under apps/backend/migrations are applied in name order to
 * build the unique keys that stand at the end: primary keys, inline and
 * table-level UNIQUE, ALTER TABLE ... ADD [CONSTRAINT] UNIQUE / PRIMARY KEY,
 * CREATE UNIQUE INDEX (partial or not), less those a later DROP CONSTRAINT,
 * DROP INDEX, DROP COLUMN or DROP TABLE removes; renames are followed.
 *
 * A column-list target must equal the column set of one unique key of the
 * table, in any order. A partial unique index counts only when the
 * statement's ON CONFLICT has a WHERE of its own. A named constraint must
 * exist on the table. A target the test cannot resolve (an expression, a
 * statement assembled from pieces, a table name formatted at run time, a table
 * no migration creates) is listed in NOT_CHECKED with its reason, never passed.
 * The statements examined plus those not checked must equal a plain count of
 * ON CONFLICT in the same files. The test only reads files.
 *
 * KNOWN_GAPS lists the targets no unique key matches. A new gap fails the
 * test, and so does an entry that is no longer a gap.
 */

interface Gap {
  file: string;
  line: number;
  table: string;
  /** The conflict columns as written, or `constraint <name>`. */
  columns: string;
}

interface Unchecked {
  file: string;
  line: number;
  reason: string;
}

// file (relative to the repository root), line of the ON CONFLICT, table, target.
const KNOWN_GAPS: Gap[] = [
  // No migration creates sdk_installations, so it has no unique key on
  // agent_id (tests/backend-sql-update-columns.test.ts lists its columns).
  { file: 'apps/backend/internal/application/detection_service.go', line: 326, table: 'sdk_installations', columns: 'agent_id' },
];

// Targets the test cannot resolve from the files alone.
const NOT_CHECKED: Unchecked[] = [
  {
    file: 'apps/backend/internal/application/agent_private_key_migration.go',
    line: 113,
    reason: 'table schema_migrations is created by Go code, not by a migration',
  },
];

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

const PLAIN_COLUMN = new RegExp(`^\\s*(${IDENT})\\s*$`);

/**
 * The columns of a parenthesised key list, or null when an item is not a
 * plain column. An index element may carry an operator class, a collation and
 * an ordering; those are dropped.
 */
function keyColumns(list: string, index = false): string[] | null {
  const cols: string[] = [];
  for (const item of topLevelSplit(list)) {
    let s = item.trim();
    if (index) {
      s = s
        .replace(new RegExp(`\\s+COLLATE\\s+${QNAME}`, 'i'), '')
        .replace(/\s+NULLS\s+(?:FIRST|LAST)\s*$/i, '')
        .replace(/\s+(?:ASC|DESC)\s*$/i, '');
      const m = new RegExp(`^(${IDENT})(?:\\s+${QNAME})?$`).exec(s);
      if (!m) return null;
      s = m[1];
    }
    const m = PLAIN_COLUMN.exec(s);
    if (!m) return null;
    cols.push(identName(m[1]));
  }
  return cols;
}

// ---------------------------------------------------------------------------
// Migrations: the unique keys of every table after all files are applied
// ---------------------------------------------------------------------------

interface Key {
  /** Constraint or index name (PostgreSQL's default name when none is given). */
  name: string;
  table: string;
  /** Plain columns, or null for an index on an expression. */
  columns: string[] | null;
  partial: boolean;
  kind: 'primary key' | 'unique' | 'unique index';
  migration: string;
}

interface Keys {
  tables: Set<string>;
  /** By name: index and constraint names share one namespace in a schema. */
  keys: Map<string, Key>;
  events: number;
}

const NOT_A_COLUMN = new Set(['constraint', 'primary', 'unique', 'foreign', 'check', 'exclude', 'like']);

function defaultName(table: string, cols: string[] | null, kind: Key['kind']): string {
  if (kind === 'primary key') return `${table}_pkey`;
  return `${table}_${(cols ?? ['expr']).join('_')}_${kind === 'unique' ? 'key' : 'idx'}`;
}

/**
 * A table constraint or column definition item: the unique key it declares,
 * or null. `column` is the column a column definition defines.
 */
function itemKey(item: string, table: string, migration: string, column?: string): Key | null {
  const s = item.trim();
  let name: string | undefined;
  let rest = s;
  const named = new RegExp(`^CONSTRAINT\\s+(${IDENT})\\s+`, 'i').exec(rest);
  if (named) {
    name = identName(named[1]);
    rest = rest.slice(named[0].length);
  }
  if (column === undefined) {
    const m = /^(PRIMARY\s+KEY|UNIQUE)(?:\s+NULLS\s+(?:NOT\s+)?DISTINCT)?\s*\(/i.exec(rest);
    if (!m) return null;
    const open = m[0].length - 1;
    const close = closeParen(rest, open);
    const cols = keyColumns(rest.slice(open + 1, close < 0 ? rest.length : close));
    const kind: Key['kind'] = /^PRIMARY/i.test(m[1]) ? 'primary key' : 'unique';
    return { name: name ?? defaultName(table, cols, kind), table, columns: cols, partial: false, kind, migration };
  }
  // A column definition: PRIMARY KEY or UNIQUE among its constraints, possibly
  // named with CONSTRAINT <name> just before.
  const c = new RegExp(`(?:\\bCONSTRAINT\\s+(${IDENT})\\s+)?\\b(PRIMARY\\s+KEY|UNIQUE)\\b`, 'i').exec(s);
  if (!c) return null;
  const kind: Key['kind'] = /^PRIMARY/i.test(c[2]) ? 'primary key' : 'unique';
  return {
    name: c[1] ? identName(c[1]) : defaultName(table, [column], kind),
    table,
    columns: [column],
    partial: false,
    kind,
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
function migrationKeys(files: { name: string; sql: string }[]): Keys {
  const tables = new Set<string>();
  const keys = new Map<string, Key>();
  let events = 0;
  const add = (k: Key | null) => {
    if (k && !keys.has(k.name)) keys.set(k.name, k);
  };
  const dropTable = (t: string) => {
    tables.delete(t);
    for (const [n, k] of keys) if (k.table === t) keys.delete(n);
  };
  const create = new RegExp(`\\bCREATE\\s+(?:UNLOGGED\\s+)?TABLE\\s+(IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})\\s*\\(`, 'gi');
  const drop = new RegExp(`\\bDROP\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(${QNAME}(?:\\s*,\\s*${QNAME})*)`, 'gi');
  const alter = new RegExp(`\\bALTER\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(?:ONLY\\s+)?(${QNAME})\\s+([^;]*)`, 'gi');
  const uniqueIndex = new RegExp(
    `\\bCREATE\\s+UNIQUE\\s+INDEX\\s+(?:CONCURRENTLY\\s+)?(IF\\s+NOT\\s+EXISTS\\s+)?(?:(${QNAME})\\s+)?ON\\s+(?:ONLY\\s+)?(${QNAME})\\s*(?:USING\\s+${IDENT}\\s*)?\\(`,
    'gi',
  );
  const dropIndex = new RegExp(`\\bDROP\\s+INDEX\\s+(?:CONCURRENTLY\\s+)?(?:IF\\s+EXISTS\\s+)?(${QNAME}(?:\\s*,\\s*${QNAME})*)`, 'gi');
  const alterIndex = new RegExp(`\\bALTER\\s+INDEX\\s+(?:IF\\s+EXISTS\\s+)?(${QNAME})\\s+RENAME\\s+TO\\s+(${IDENT})`, 'gi');

  for (const f of files) {
    const sql = blankSql(f.sql);
    const steps: { at: number; run: () => void }[] = [];
    let m: RegExpExecArray | null;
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
          dropTable(table);
          tables.add(table);
          events++;
          for (const item of topLevelSplit(body)) {
            const c = new RegExp(`^\\s*(${IDENT})`).exec(item);
            if (!c) continue;
            const isConstraint = !c[1].startsWith('"') && NOT_A_COLUMN.has(c[1].toLowerCase());
            add(itemKey(item, table, f.name, isConstraint ? undefined : identName(c[1])));
          }
        },
      });
    }
    while ((m = drop.exec(sql))) {
      const names = m[1].split(',').map(bareName);
      steps.push({ at: m.index, run: () => names.forEach(dropTable) });
    }
    while ((m = uniqueIndex.exec(sql))) {
      const ifNotExists = Boolean(m[1]);
      const table = bareName(m[3]);
      const open = m.index + m[0].length - 1;
      const close = closeParen(sql, open);
      const cols = keyColumns(sql.slice(open + 1, close < 0 ? sql.length : close), true);
      const semi = sql.indexOf(';', close);
      const tail = sql.slice(close + 1, semi < 0 ? sql.length : semi);
      const partial = /\bWHERE\b/i.test(tail);
      const name = m[2] ? bareName(m[2]) : defaultName(table, cols, 'unique index');
      steps.push({
        at: m.index,
        run: () => {
          if (ifNotExists && keys.has(name)) return;
          events++;
          keys.set(name, { name, table, columns: cols, partial, kind: 'unique index', migration: f.name });
        },
      });
    }
    while ((m = dropIndex.exec(sql))) {
      const names = m[1].split(',').map(bareName);
      steps.push({
        at: m.index,
        run: () =>
          names.forEach((n) => {
            if (keys.delete(n)) events++;
          }),
      });
    }
    while ((m = alterIndex.exec(sql))) {
      const from = bareName(m[1]);
      const to = identName(m[2]);
      steps.push({
        at: m.index,
        run: () => {
          const k = keys.get(from);
          if (!k) return;
          keys.delete(from);
          keys.set(to, { ...k, name: to });
          events++;
        },
      });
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
            let x: RegExpExecArray | null;
            if ((x = new RegExp(`^RENAME\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const to = identName(x[1]);
              if (tables.delete(table)) tables.add(to);
              for (const k of keys.values()) if (k.table === table) k.table = to;
              table = to;
            } else if ((x = new RegExp(`^RENAME\\s+CONSTRAINT\\s+(${IDENT})\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const from = identName(x[1]);
              const to = identName(x[2]);
              const k = keys.get(from);
              if (k && k.table === table) {
                keys.delete(from);
                keys.set(to, { ...k, name: to });
                events++;
              }
            } else if ((x = new RegExp(`^RENAME\\s+(?:COLUMN\\s+)?(${IDENT})\\s+TO\\s+(${IDENT})`, 'i').exec(a))) {
              const from = identName(x[1]);
              const to = identName(x[2]);
              for (const k of keys.values()) {
                if (k.table === table && k.columns) k.columns = k.columns.map((c) => (c === from ? to : c));
              }
            } else if ((x = new RegExp(`^DROP\\s+CONSTRAINT\\s+(?:IF\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              const n = identName(x[1]);
              const k = keys.get(n);
              if (k && k.table === table && k.kind !== 'unique index') {
                keys.delete(n);
                events++;
              }
            } else if ((x = new RegExp(`^DROP\\s+(?:COLUMN\\s+)?(?:IF\\s+EXISTS\\s+)?(${IDENT})`, 'i').exec(a))) {
              if (!x[1].startsWith('"') && NOT_A_COLUMN.has(x[1].toLowerCase())) continue;
              const col = identName(x[1]);
              for (const [n, k] of keys) {
                if (k.table === table && k.columns?.includes(col)) {
                  keys.delete(n);
                  events++;
                }
              }
            } else if ((x = /^ADD\s+((?:CONSTRAINT\s+\S+\s+)?(?:PRIMARY\s+KEY|UNIQUE)\b[\s\S]*)$/i.exec(a))) {
              const body = x[1];
              const using = new RegExp(`^(?:CONSTRAINT\\s+(${IDENT})\\s+)?(PRIMARY\\s+KEY|UNIQUE)\\s+USING\\s+INDEX\\s+(${IDENT})`, 'i').exec(body);
              if (using) {
                // The index becomes the constraint and takes its name.
                const idx = identName(using[3]);
                const k = keys.get(idx);
                if (k) {
                  keys.delete(idx);
                  const name = using[1] ? identName(using[1]) : idx;
                  const kind: Key['kind'] = /^PRIMARY/i.test(using[2]) ? 'primary key' : 'unique';
                  keys.set(name, { ...k, name, kind });
                  events++;
                }
                continue;
              }
              const k = itemKey(body, table, f.name);
              if (k) {
                add(k);
                events++;
              }
            } else if ((x = new RegExp(`^ADD\\s+(?:COLUMN\\s+)?(?:IF\\s+NOT\\s+EXISTS\\s+)?(${IDENT})\\s`, 'i').exec(a))) {
              if (!x[1].startsWith('"') && NOT_A_COLUMN.has(x[1].toLowerCase())) continue;
              const k = itemKey(a.replace(/^ADD\s+(?:COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?/i, ''), table, f.name, identName(x[1]));
              if (k) {
                add(k);
                events++;
              }
            }
          }
        },
      });
    }
    steps.sort((a, b) => a.at - b.at).forEach((s) => s.run());
  }
  return { tables, keys, events };
}

// ---------------------------------------------------------------------------
// Go source: string literals with their offsets, ON CONFLICT statements
// ---------------------------------------------------------------------------

function goFiles(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) {
      if (['vendor', 'node_modules', '.git', 'testdata'].includes(e.name)) continue;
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
  /** Offset in the source just after the closing quote. */
  end: number;
  raw: boolean;
  /** Set on a statement joined from several literals: where each one stands in text. */
  pieces?: { at: number; literal: Literal }[];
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
      out.push({ text: src.slice(i + 1, j), start: i + 1, end: j + 1, raw: true });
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
      out.push({ text, start: i + 1, end: j + 1, raw: false });
      i = j + 1;
    } else i++;
  }
  return out;
}

/** Stands in a joined statement for a Go name whose text the test does not read. */
const NAMED_TEXT = '%v';

/**
 * The literals of a file with those that make one statement joined: literals
 * concatenated with +, alone or with names between them, and the parts of a
 * has(query, "...", "...") call. Any other literal is returned as it is.
 */
function joinLiterals(src: string, lits: Literal[]): Literal[] {
  const out: Literal[] = [];
  for (let i = 0; i < lits.length; i++) {
    const matcher = /\bhas\(\s*\w+\s*,\s*$/.test(src.slice(Math.max(0, lits[i].start - 81), lits[i].start - 1));
    let text = lits[i].text;
    const pieces = [{ at: 0, literal: lits[i] }];
    while (i + 1 < lits.length) {
      const between = src.slice(lits[i].end, lits[i + 1].start - 1);
      if (/^\s*\+\s*(?:[\w.]+\s*\+\s*)*$/.test(between)) {
        text += NAMED_TEXT.repeat((between.match(/[\w.]+/g) ?? []).length);
      } else if (matcher && /^\s*,\s*$/.test(between)) {
        text += '\n';
      } else break;
      i++;
      pieces.push({ at: text.length, literal: lits[i] });
      text += lits[i].text;
    }
    const first = pieces[0].literal;
    out.push(pieces.length === 1 ? first : { ...first, text, end: lits[i].end, pieces });
  }
  return out;
}

/** The source line of an offset in a literal's text. */
function lineIn(src: string, lit: Literal, at: number): number {
  const piece = (lit.pieces ?? [{ at: 0, literal: lit }]).filter((p) => p.at <= at).pop()!;
  return lineAt(src, piece.literal.start + (piece.literal.raw ? at - piece.at : 0));
}

function lineAt(src: string, offset: number): number {
  let line = 1;
  for (let i = 0; i < offset && i < src.length; i++) if (src[i] === '\n') line++;
  return line;
}

const ON_CONFLICT = /\bON\s+CONFLICT\b/gi;

interface Statement {
  file: string;
  line: number;
  table: string;
  target: { columns: string[] } | { constraint: string } | 'none';
  /** The ON CONFLICT has a WHERE of its own (index_predicate). */
  where: boolean;
}

interface GoRead {
  statements: Statement[];
  unchecked: Unchecked[];
  /** ON CONFLICT occurrences counted line by line, comment lines left out. */
  plainCount: number;
  /** Tables a CREATE TABLE in a Go string literal creates. */
  goTables: Set<string>;
}

/**
 * The resolved ON CONFLICT targets of one literal, and the occurrences it
 * cannot resolve with a reason.
 */
function readLiteral(file: string, src: string, lit: Literal, out: GoRead): void {
  const sql = blankSql(lit.text);
  const insert = new RegExp(`\\bINSERT\\s+INTO\\s+(\\S+)`, 'gi');
  let m: RegExpExecArray | null;
  ON_CONFLICT.lastIndex = 0;
  while ((m = ON_CONFLICT.exec(sql))) {
    const at = m.index;
    const line = lineIn(src, lit, at);
    const fail = (reason: string) => out.unchecked.push({ file, line, reason });

    let table: string | null = null;
    let rawTable = '';
    let from = 0;
    insert.lastIndex = 0;
    let im: RegExpExecArray | null;
    while ((im = insert.exec(sql)) && im.index < at) {
      rawTable = im[1];
      from = im.index + im[0].length;
    }
    if (!rawTable) {
      fail('statement assembled from pieces: no INSERT INTO in the literal that holds ON CONFLICT');
      continue;
    }
    const tm = new RegExp(`^(${QNAME})(?:\\(|$)`).exec(rawTable);
    if (!tm) {
      fail(`table name is not a plain identifier: ${rawTable}`);
      continue;
    }
    table = bareName(tm[1]);
    if (sql.slice(from, at).includes(NAMED_TEXT)) {
      fail('statement assembled from pieces: a name stands between INSERT INTO and ON CONFLICT');
      continue;
    }

    const rest = sql.slice(at + m[0].length);
    const lead = rest.length - rest.trimStart().length;
    const body = rest.trimStart();
    const named = new RegExp(`^ON\\s+CONSTRAINT\\s+(${IDENT})`, 'i').exec(body);
    if (named) {
      out.statements.push({ file, line, table, target: { constraint: identName(named[1]) }, where: false });
      continue;
    }
    if (/^DO\b/i.test(body)) {
      out.statements.push({ file, line, table, target: 'none', where: false });
      continue;
    }
    if (!body.startsWith('(')) {
      fail(body === '' ? 'statement assembled from pieces: the literal ends at ON CONFLICT' : 'conflict target is not a column list or ON CONSTRAINT');
      continue;
    }
    const open = at + m[0].length + lead;
    const close = closeParen(sql, open);
    if (close < 0) {
      fail('statement assembled from pieces: the conflict target does not close in the literal');
      continue;
    }
    const cols = keyColumns(sql.slice(open + 1, close), true);
    if (!cols) {
      fail(`conflict target holds an expression: ${lit.text.slice(open, close + 1).replace(/\s+/g, ' ')}`);
      continue;
    }
    const after = sql.slice(close + 1);
    const where = /^\s*WHERE\b/i.test(after);
    if (!/\bDO\b/i.test(after)) {
      fail('statement assembled from pieces: no DO after the conflict target in the literal');
      continue;
    }
    if (after.slice(0, after.search(/\bDO\b/i)).includes(NAMED_TEXT)) {
      fail('statement assembled from pieces: a name stands between the conflict target and DO');
      continue;
    }
    out.statements.push({ file, line, table, target: { columns: cols }, where });
  }
}

function readGo(): GoRead {
  const out: GoRead = { statements: [], unchecked: [], plainCount: 0, goTables: new Set() };
  const createTable = new RegExp(`\\bCREATE\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})\\s*\\(`, 'gi');
  for (const path of goFiles(BACKEND)) {
    const file = relative(ROOT, path).split(sep).join('/');
    const src = readFileSync(path, 'utf8');
    // The plain count: every ON CONFLICT in the file that is not on a line
    // after a // comment marker. It does not use the literal reader above.
    let lineStart = 0;
    let c: RegExpExecArray | null;
    const plain = /ON\s+CONFLICT/gi;
    while ((c = plain.exec(src))) {
      lineStart = src.lastIndexOf('\n', c.index) + 1;
      if (!src.slice(lineStart, c.index).includes('//')) out.plainCount++;
    }
    const lits = goLiterals(src);
    for (const lit of joinLiterals(src, lits)) if (/ON\s+CONFLICT/i.test(lit.text)) readLiteral(file, src, lit, out);
    for (const lit of lits) {
      let t: RegExpExecArray | null;
      createTable.lastIndex = 0;
      while ((t = createTable.exec(lit.text))) out.goTables.add(bareName(t[1]));
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// Checking
// ---------------------------------------------------------------------------

function sameSet(a: string[], b: string[]): boolean {
  const x = new Set(a);
  const y = new Set(b);
  return x.size === y.size && [...x].every((c) => y.has(c));
}

/** The reason a statement's target matches no key, or null when it matches. */
function gapReason(s: Statement, k: Keys): string | null {
  if (!k.tables.has(s.table)) return `no migration creates ${s.table}`;
  if (s.target === 'none') return null; // any unique key arbitrates
  const keys = [...k.keys.values()].filter((x) => x.table === s.table);
  if ('constraint' in s.target) {
    const name = s.target.constraint;
    return keys.some((x) => x.name === name && x.kind !== 'unique index') ? null : `no constraint ${name} on ${s.table}`;
  }
  const cols = s.target.columns;
  const same = keys.filter((x) => x.columns && sameSet(x.columns, cols));
  if (same.some((x) => !x.partial)) return null;
  if (same.length && s.where) return null;
  if (same.length) return `only a partial unique index (${same.map((x) => x.name).join(', ')}) and no WHERE in ON CONFLICT`;
  return `no unique key on ${s.table} (${cols.join(', ')})`;
}

const targetText = (s: Statement) =>
  s.target === 'none' ? '' : 'constraint' in s.target ? `constraint ${s.target.constraint}` : s.target.columns.join(', ');

const gapKey = (g: Gap) => `${g.file}:${g.line} ${g.table} (${g.columns})`;
const uncheckedKey = (u: Unchecked) => `${u.file}:${u.line} ${u.reason}`;

describe('backend ON CONFLICT targets are unique keys the migrations create', () => {
  const keys = migrationKeys(readMigrations(MIGRATIONS));
  const go = readGo();

  // A table the Go source creates itself (the migration runner's own table)
  // cannot be checked against the migrations. A table neither creates has no
  // unique key at all, so its target is a gap.
  const examined: Statement[] = [];
  const unchecked: Unchecked[] = [...go.unchecked];
  for (const s of go.statements) {
    if (keys.tables.has(s.table) || !go.goTables.has(s.table)) examined.push(s);
    else unchecked.push({ file: s.file, line: s.line, reason: `table ${s.table} is created by Go code, not by a migration` });
  }

  const gaps = new Map<string, { gap: Gap; reason: string }>();
  for (const s of examined) {
    const reason = gapReason(s, keys);
    if (reason) {
      const gap = { file: s.file, line: s.line, table: s.table, columns: targetText(s) };
      gaps.set(gapKey(gap), { gap, reason });
    }
  }

  it('reads unique keys from the migrations and ON CONFLICT statements from the Go source', () => {
    expect(keys.tables.size).toBeGreaterThan(0);
    expect(keys.keys.size).toBeGreaterThan(0);
    expect(examined.length).toBeGreaterThan(0);
    console.log(
      `ON CONFLICT statements examined: ${examined.length}; not checked: ${unchecked.length}; gaps: ${gaps.size}; ` +
        `unique keys at the end of the migrations: ${keys.keys.size} on ${new Set([...keys.keys.values()].map((k) => k.table)).size} tables`,
    );
  });

  it('every ON CONFLICT is either examined or listed as not checked (no empty pass)', () => {
    expect(go.plainCount).toBeGreaterThan(0);
    expect(examined.length + unchecked.length).toBe(go.plainCount);
  });

  it('the targets not checked are the listed ones, each with a reason', () => {
    const found = unchecked.map(uncheckedKey).sort();
    const listed = NOT_CHECKED.map(uncheckedKey).sort();
    expect(found, 'ON CONFLICT targets the test cannot resolve; list them in NOT_CHECKED').toEqual(listed);
    for (const u of NOT_CHECKED) expect(u.reason.length).toBeGreaterThan(0);
  });

  it('every conflict target is a unique key of its table, apart from the listed gaps', () => {
    const known = new Set(KNOWN_GAPS.map(gapKey));
    const fresh = [...gaps.entries()]
      .filter(([k]) => !known.has(k))
      .map(([k, v]) => `${k}: ${v.reason}`)
      .sort();
    expect(fresh, `ON CONFLICT target with no matching unique key:\n${fresh.join('\n')}`).toEqual([]);
  });

  it('every listed gap is still a gap', () => {
    const stale = KNOWN_GAPS.map(gapKey).filter((k) => !gaps.has(k));
    expect(stale, `listed but no longer a gap:\n${stale.join('\n')}`).toEqual([]);
  });

  it('the gap list has no duplicates', () => {
    expect(new Set(KNOWN_GAPS.map(gapKey)).size).toBe(KNOWN_GAPS.length);
  });

  it('the checker tells matches from gaps on a small schema', () => {
    const small = migrationKeys([
      {
        name: '001.sql',
        sql: `CREATE TABLE t (id UUID PRIMARY KEY, a TEXT UNIQUE, b TEXT, c TEXT, d TEXT, UNIQUE (b, c));
              CREATE UNIQUE INDEX t_d_live ON t (d) WHERE c IS NULL;
              CREATE UNIQUE INDEX t_lower_a ON t (lower(a));
              ALTER TABLE t ADD CONSTRAINT t_cd UNIQUE (c, d);`,
      },
      { name: '002.sql', sql: `ALTER TABLE t DROP CONSTRAINT t_cd; ALTER TABLE t RENAME COLUMN a TO e; DROP INDEX IF EXISTS t_none;` },
    ]);
    const src = [
      '`INSERT INTO t (id) VALUES ($1) ON CONFLICT (id) DO NOTHING`',
      '`INSERT INTO t (b, c) VALUES ($1, $2) ON CONFLICT (c, b) DO NOTHING`',
      '`INSERT INTO t (d) VALUES ($1) ON CONFLICT (d) WHERE c IS NULL DO NOTHING`',
      '`INSERT INTO t (d) VALUES ($1) ON CONFLICT (d) DO NOTHING`',
      '`INSERT INTO t (c, d) VALUES ($1, $2) ON CONFLICT (c, d) DO NOTHING`',
      '`INSERT INTO t (e) VALUES ($1) ON CONFLICT (e) DO NOTHING`',
      '`INSERT INTO t (a) VALUES ($1) ON CONFLICT (a) DO NOTHING`',
      '`INSERT INTO t (id) VALUES ($1) ON CONFLICT ON CONSTRAINT t_pkey DO NOTHING`',
      '`INSERT INTO t (id) VALUES ($1) ON CONFLICT ON CONSTRAINT t_cd DO NOTHING`',
      '`INSERT INTO t (e) VALUES ($1) ON CONFLICT (lower(e)) DO NOTHING`',
      '`INSERT INTO %s (id) VALUES ($1) ON CONFLICT (id) DO NOTHING`',
      'q := `INSERT INTO t (id) VALUES ($1) ` + `ON CONFLICT (id) DO NOTHING`',
      "q := `INSERT INTO t (b, c) VALUES ($1, '` + pkg.Fixed + `') ON CONFLICT (b) DO NOTHING`",
      'q := `INSERT INTO ` + table + ` (id) VALUES ($1) ON CONFLICT (id) DO NOTHING`',
      'q := `INSERT INTO t (id) ` + values + ` ON CONFLICT (id) DO NOTHING`',
      'q := `INSERT INTO t (id) VALUES ($1) ON CONFLICT (` + key + `) DO NOTHING`',
      'q := `INSERT INTO t (d) VALUES ($1) ON CONFLICT (d) ` + live + ` DO NOTHING`',
      'case has(query, "INSERT INTO t", "VALUES ($1, $2)", "ON CONFLICT (b, c) DO UPDATE"):',
      'case has(query, "INSERT INTO t", "ON CONFLICT (c) DO UPDATE"):',
      'run("INSERT INTO t", "ON CONFLICT (id) DO NOTHING")',
    ].join('\n');
    const out: GoRead = { statements: [], unchecked: [], plainCount: 0, goTables: new Set() };
    for (const lit of joinLiterals(src, goLiterals(src))) if (/ON\s+CONFLICT/i.test(lit.text)) readLiteral('x.go', src, lit, out);
    expect(out.statements.map((s) => [s.line, gapReason(s, small) === null])).toEqual([
      [1, true],
      [2, true],
      [3, true],
      [4, false], // partial index, no WHERE of its own
      [5, false], // dropped by 002
      [6, true], // followed the rename
      [7, false], // renamed away
      [8, true],
      [9, false],
      [12, true], // two literals joined
      [13, false], // joined around a name inside a quoted value
      [18, true], // the parts of a matcher call
      [19, false],
    ]);
    // An expression, a table formatted at run time, a name where the table, the
    // values, the target or the WHERE would be, and parts of some other call.
    expect(out.unchecked.map((u) => u.line)).toEqual([10, 11, 14, 15, 16, 17, 20]);
  });

  it('the reader finds keys of each kind the migrations use', () => {
    const k = (n: string) => keys.keys.get(n);
    // A composite PRIMARY KEY, a table-level UNIQUE, a named constraint added
    // by ALTER TABLE, and a partial unique index.
    expect(k('agent_tags_pkey')?.columns).toEqual(['agent_id', 'tag_id']);
    expect(k('users_organization_id_email_key')?.columns).toEqual(['organization_id', 'email']);
    expect(k('unique_attestation_per_verification')?.columns).toEqual(['mcp_server_id', 'agent_id', 'verified_at']);
    expect(k('idx_onboarding_events_one_first_agent')).toMatchObject({ partial: true, columns: ['organization_id'] });
    // 113 drops the constraint and makes the name a partial unique index.
    expect(k('webhooks_name_unique_per_org')).toMatchObject({ partial: true, kind: 'unique index' });
  });
});
