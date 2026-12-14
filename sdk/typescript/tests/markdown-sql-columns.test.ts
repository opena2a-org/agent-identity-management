import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every column the Markdown's SQL names is a column the backend migrations
 * create on that table (and no later migration drops or renames away).
 *
 * The SQL read is the one tests/markdown-sql-tables.test.ts reads: code blocks
 * tagged sql, and the quoted statement of a `psql -c` command in shell blocks.
 * A column reference is checked only when it belongs to one table with
 * certainty:
 *   - the column list of INSERT INTO t (...),
 *   - the columns assigned in UPDATE t SET ...,
 *   - table.column, or alias.column where the statement declares the alias,
 *   - a bare column of a statement that names exactly one table, with no join,
 *     subquery, WITH or set operation (CREATE INDEX ... ON t (...) counts).
 * Every other reference (a bare column beside a join or subquery, a star, a
 * placeholder, an output alias, a qualifier the statement does not declare) is
 * left out and counted, never guessed. A table the block defines itself, a
 * catalog table, or a table no migration creates (the tables test lists those)
 * is left out too. The test only reads files: it runs no SQL.
 *
 * KNOWN_GAPS lists the columns a document names that the migrations do not
 * create on that table. A new gap fails the test, and so does an entry that
 * is no longer a gap.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const MIGRATIONS = join(ROOT, 'apps', 'backend', 'migrations');
const SKIP_DIRS = new Set(['node_modules', '.venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__']);
const SHELL_TAGS = new Set(['bash', 'sh', 'shell', 'zsh', 'console']);

interface Gap {
  file: string;
  table: string;
  column: string;
  note?: string;
}

const KNOWN_GAPS: Gap[] = [
  {
    file: 'docs/troubleshooting/README.md',
    table: 'agents',
    column: 'is_active',
    note: 'agents has a status column and no is_active; organizations and users have is_active',
  },
  {
    file: 'docs/troubleshooting/authentication.md',
    table: 'audit_logs',
    column: 'created_at',
    note: 'audit_logs records its time in "timestamp"',
  },
  {
    file: 'docs/troubleshooting/authentication.md',
    table: 'audit_logs',
    column: 'event_type',
    note: 'audit_logs names the event in action',
  },
  {
    file: 'docs/troubleshooting/authentication.md',
    table: 'audit_logs',
    column: 'token_id',
    note: 'audit_logs has no token column; details go in metadata',
  },
  {
    file: 'docs/troubleshooting/authentication.md',
    table: 'sdk_tokens',
    column: 'rotated_from_token_id',
    note: 'the rotation chain of docs/security/token-rotation.md is not in migration 008 or any later one',
  },
];

// ---------------------------------------------------------------------------
// Markdown: files, fenced blocks, SQL (same reading as markdown-sql-tables)
// ---------------------------------------------------------------------------

function toPosix(p: string): string {
  return p.split(sep).join('/');
}

function markdownFiles(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) {
      if (!SKIP_DIRS.has(e.name)) markdownFiles(join(dir, e.name), out);
    } else if (e.isFile() && e.name.toLowerCase().endsWith('.md')) {
      out.push(join(dir, e.name));
    }
  }
  return out;
}

function fencedBlocks(text: string): { tag: string; body: string }[] {
  const blocks: { tag: string; body: string }[] = [];
  let cur: string[] | null = null;
  let fence = '';
  let tag = '';
  for (const line of text.split(/\r?\n/)) {
    if (cur === null) {
      const m = /^\s*(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(line);
      if (m) {
        fence = m[1];
        tag = m[2].toLowerCase();
        cur = [];
      }
    } else {
      const t = line.trim();
      if (t.startsWith(fence[0].repeat(fence.length)) && /^(`+|~+)$/.test(t)) {
        blocks.push({ tag, body: cur.join('\n') });
        cur = null;
      } else {
        cur.push(line);
      }
    }
  }
  return blocks;
}

function sqlBlocks(text: string): string[] {
  const out: string[] = [];
  for (const b of fencedBlocks(text)) {
    if (b.tag === 'sql' || b.tag === 'postgresql' || b.tag === 'psql') {
      out.push(b.body);
    } else if (SHELL_TAGS.has(b.tag)) {
      const joined = b.body.replace(/\\\r?\n/g, ' ');
      const re = /\bpsql\b[^\n]*?\s(?:-c|--command(?:=|\s))\s*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')/g;
      let m: RegExpExecArray | null;
      while ((m = re.exec(joined))) out.push(m[1] ?? m[2]);
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// SQL text: comments out, string contents out, dollar-quote delimiters out
// ---------------------------------------------------------------------------

/**
 * Comments become spaces (line breaks kept), a string literal becomes '', and a
 * dollar-quote delimiter is dropped so the statements of a DO block or function
 * body stay readable. Quoted identifiers are kept as written.
 */
export function cleanSql(sql: string): string {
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
export function createTableColumns(body: string): string[] {
  const cols: string[] = [];
  for (const item of topLevelSplit(body)) {
    const m = new RegExp(`^\\s*(${IDENT})`).exec(item);
    if (!m) continue;
    if (!m[1].startsWith('"') && NOT_A_COLUMN.has(m[1].toLowerCase())) continue;
    cols.push(identName(m[1]));
  }
  return cols;
}

export interface Schema {
  tables: Map<string, Set<string>>;
  createdTables: number;
  columnEvents: number;
}

/** Apply the migrations in name order; within a file, statements in text order. */
export function migrationSchema(files: { name: string; sql: string }[]): Schema {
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

// ---------------------------------------------------------------------------
// Markdown SQL: statements, tokens, column references attributed with certainty
// ---------------------------------------------------------------------------

/** Table names a block defines itself: CREATE TABLE targets and WITH names. */
export function definedNames(cleaned: string): Set<string> {
  const defined = new Set<string>();
  const create = new RegExp(`\\bCREATE\\s+(?:(?:GLOBAL\\s+|LOCAL\\s+)?(?:TEMP|TEMPORARY)\\s+|UNLOGGED\\s+)?TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})`, 'gi');
  let m: RegExpExecArray | null;
  while ((m = create.exec(cleaned))) defined.add(bareName(m[1]));
  const cte = new RegExp(`(?:\\bWITH\\s+(?:RECURSIVE\\s+)?|\\)\\s*,\\s*)(${IDENT})\\s*(?:\\([^)]*\\)\\s*)?AS\\s*(?:NOT\\s+MATERIALIZED\\s*|MATERIALIZED\\s*)?\\(`, 'gi');
  while ((m = cte.exec(cleaned))) defined.add(bareName(m[1]));
  return defined;
}

const SQL_START = /^\s*(SELECT|INSERT|UPDATE|DELETE|WITH|CREATE|ALTER|DROP|TRUNCATE|VACUUM|EXPLAIN|ANALYZE|BEGIN|COMMIT|ROLLBACK|GRANT|REVOKE|SHOW|SET|COPY|VALUES|TABLE|COMMENT)\b/i;

/**
 * The statements of a cleaned block. Lines before a statement's first SQL
 * keyword (a `psql -U ...` line, a psql meta-command such as \dt) are dropped.
 */
export function statements(cleaned: string): string[] {
  const out: string[] = [];
  for (const part of cleaned.split(';')) {
    const lines = part.split('\n');
    while (lines.length && !SQL_START.test(lines[0])) lines.shift();
    const s = lines.join('\n').trim();
    if (s) out.push(s);
  }
  return out;
}

interface Tok {
  t: 'id' | 'q' | 'num' | 'str' | 'param' | 'p';
  v: string;
  quoted?: boolean;
  parts?: string[];
}

export function tokenize(stmt: string): Tok[] {
  const raw: Tok[] = [];
  const re = /\s+|("[^"]*")|([A-Za-z_][A-Za-z0-9_$]*)|(\d+(?:\.\d+)?(?:[eE][-+]?\d+)?)|('')|(\$\d+|\?|:[A-Za-z_][A-Za-z0-9_]*)|(::|<=|>=|<>|!=|\|\||->>|->|.)/gy;
  let m: RegExpExecArray | null;
  while ((m = re.exec(stmt))) {
    if (m[1]) raw.push({ t: 'id', v: m[1].slice(1, -1), quoted: true });
    else if (m[2]) raw.push({ t: 'id', v: m[2].toLowerCase() });
    else if (m[3]) raw.push({ t: 'num', v: m[3] });
    else if (m[4]) raw.push({ t: 'str', v: "''" });
    else if (m[5]) raw.push({ t: 'param', v: m[5] });
    else if (m[6]) raw.push({ t: 'p', v: m[6] });
    if (re.lastIndex >= stmt.length) break;
  }
  // Join a.b and a.b.c (and a.*) into one qualified token.
  const toks: Tok[] = [];
  for (let i = 0; i < raw.length; i++) {
    const tk = raw[i];
    if (tk.t === 'id' && raw[i + 1]?.v === '.' && raw[i + 1].t === 'p' && (raw[i + 2]?.t === 'id' || raw[i + 2]?.v === '*')) {
      const parts = [tk.v];
      let quoted = Boolean(tk.quoted);
      while (raw[i + 1]?.v === '.' && raw[i + 1].t === 'p' && (raw[i + 2]?.t === 'id' || raw[i + 2]?.v === '*')) {
        parts.push(raw[i + 2].v);
        quoted = quoted || Boolean(raw[i + 2].quoted);
        i += 2;
      }
      toks.push({ t: 'q', v: parts.join('.'), parts, quoted });
    } else {
      toks.push(tk);
    }
  }
  return toks;
}

/** Words that are never a column name in the statements this test reads. */
const KEYWORDS = new Set(
  (
    'select from where and or not is null as order by asc desc limit offset group having distinct all any some ' +
    'filter true false interval on in like ilike similar between exists case when then else end values insert into ' +
    'update set delete returning default join inner left right full outer cross natural using with recursive union ' +
    'intersect except lateral only nulls first last fetch next rows row for share nowait skip locked conflict do ' +
    'nothing excluded current_timestamp current_date current_time localtime localtimestamp current_user session_user ' +
    'collate escape to cast array window over partition within at without both leading trailing create index ' +
    'unique concurrently if materialized table of no cascade restrict isnull notnull unknown symmetric asymmetric'
  ).split(' '),
);

/**
 * Words that may be a keyword or a column (audit_logs has a column named
 * timestamp, system_config one named key). A bare one is left out and counted.
 */
const KEYWORD_OR_COLUMN = new Set(
  'user timestamp timestamptz date time zone epoch year month day hour minute second key'.split(' '),
);

function isKeyword(tk: Tok | undefined): boolean {
  return Boolean(tk && tk.t === 'id' && !tk.quoted && KEYWORDS.has(tk.v));
}

export interface ColumnRef {
  table: string;
  column: string;
  how: 'insert' | 'set' | 'qualified' | 'bare' | 'index';
}

export interface Analysis {
  refs: ColumnRef[];
  leftOut: Record<string, number>;
  read: boolean;
}

/** The column references of one statement that belong to one table with certainty. */
export function analyzeStatement(stmt: string): Analysis {
  const toks = tokenize(stmt);
  const refs: ColumnRef[] = [];
  const leftOut: Record<string, number> = {};
  const leave = (why: string) => {
    leftOut[why] = (leftOut[why] ?? 0) + 1;
  };
  const verb = toks[0]?.v;
  const isIndex = verb === 'create' && toks.slice(1, 4).some((t) => t.v === 'index');
  if (!['select', 'insert', 'update', 'delete', 'with'].includes(verb ?? '') && !isIndex) {
    return { refs, leftOut, read: false };
  }

  const role: (undefined | 'table' | 'alias' | 'done' | 'skip')[] = new Array(toks.length);
  const tables: { name: string; alias?: string }[] = [];
  const aliasOf = new Map<string, string>();
  let hasJoin = false;
  let hasSub = verb === 'with';
  let hasSetOp = false;
  let target: string | undefined; // the INSERT or UPDATE table

  // Parenthesis context: is the paren at depth d a subquery?
  const parenStack: boolean[] = [];

  const tableName = (tk: Tok): string => (tk.t === 'q' ? (tk.parts as string[])[(tk.parts as string[]).length - 1] : tk.v);
  const isName = (tk: Tok | undefined): boolean => Boolean(tk && (tk.t === 'id' || tk.t === 'q') && !isKeyword(tk));

  /** Read a table reference at j; returns the index after it (and its alias). */
  const readRef = (j: number, allowParen: boolean): number => {
    if (toks[j]?.v === 'only') {
      role[j] = 'skip';
      j++;
    }
    const tk = toks[j];
    if (!isName(tk)) {
      if (tk?.v === '(') hasSub = true;
      return j;
    }
    if (toks[j + 1]?.v === '(' && !allowParen) {
      hasSub = true; // a set-returning function as a source
      return j;
    }
    role[j] = 'table';
    const name = tableName(tk);
    const ref: { name: string; alias?: string } = { name };
    if (tk.t === 'q') ref.name = (tk.parts as string[]).some((p) => p === 'information_schema' || p.startsWith('pg_')) ? `pg_${name}` : name;
    let k = j + 1;
    if (toks[k]?.v === 'as' && isName(toks[k + 1])) {
      role[k] = 'skip';
      ref.alias = toks[k + 1].v;
      role[k + 1] = 'alias';
      k += 2;
    } else if (isName(toks[k]) && toks[k].t === 'id') {
      ref.alias = toks[k].v;
      role[k] = 'alias';
      k++;
    }
    tables.push(ref);
    aliasOf.set(ref.name, ref.name);
    if (ref.alias) aliasOf.set(ref.alias, ref.name);
    return k;
  };

  for (let i = 0; i < toks.length; i++) {
    const tk = toks[i];
    const prev = toks[i - 1];
    if (tk.v === '(' && tk.t === 'p') {
      const sub = ['select', 'with', 'values'].includes(toks[i + 1]?.v ?? '') && toks[i + 1].t === 'id';
      if (sub) hasSub = true;
      parenStack.push(sub);
      continue;
    }
    if (tk.v === ')' && tk.t === 'p') {
      parenStack.pop();
      continue;
    }
    if (tk.t !== 'id' || tk.quoted) continue;
    if (toks[i + 1]?.v === 'as' && toks[i + 2]?.v === '(' && (prev?.v === 'with' || prev?.v === 'recursive' || prev?.v === ',')) {
      role[i] = 'skip'; // a WITH name being declared
      continue;
    }
    const inFunctionParen = parenStack.length > 0 && !parenStack[parenStack.length - 1];
    switch (tk.v) {
      case 'union':
      case 'intersect':
      case 'except':
        hasSetOp = true;
        break;
      case 'join':
        hasJoin = true;
        readRef(i + 1, false);
        break;
      case 'from': {
        if (prev?.v === 'distinct' || inFunctionParen) break; // IS DISTINCT FROM, extract(x FROM y)
        let k = readRef(i + 1, false);
        while (toks[k]?.v === ',') {
          k = readRef(k + 1, false);
        }
        break;
      }
      case 'using':
        if (verb === 'delete' && parenStack.length === 0 && toks[i + 1]?.v !== '(') {
          let k = readRef(i + 1, false);
          while (toks[k]?.v === ',') k = readRef(k + 1, false);
        } else if (isIndex) {
          role[i + 1] = 'skip'; // the index method
        }
        break;
      case 'into':
        if (verb === 'insert' && prev?.v === 'insert') {
          const k = readRef(i + 1, true);
          target = tables[tables.length - 1]?.name;
          if (toks[k]?.v === '(' && toks[k + 1]?.v !== 'select') {
            let d = 0;
            for (let x = k; x < toks.length; x++) {
              if (toks[x].v === '(') d++;
              else if (toks[x].v === ')' && --d === 0) break;
              else if (d === 1 && toks[x].t === 'id' && (toks[x - 1].v === '(' || toks[x - 1].v === ',') && (toks[x + 1]?.v === ',' || toks[x + 1]?.v === ')')) {
                if (target) refs.push({ table: target, column: toks[x].v, how: 'insert' });
                role[x] = 'done';
              }
            }
          }
        }
        break;
      case 'update':
        if (i === 0) {
          readRef(i + 1, false);
          target = tables[tables.length - 1]?.name;
        }
        break;
      case 'on':
        if (isIndex && parenStack.length === 0 && tables.length === 0) {
          for (let x = 1; x < i; x++) role[x] = 'skip'; // INDEX, its name, IF NOT EXISTS
          readRef(i + 1, true);
        }
        break;
      case 'set':
        if (target && parenStack.length === 0) {
          let d = 0;
          for (let x = i + 1; x < toks.length; x++) {
            const v = toks[x].v;
            if (v === '(') d++;
            else if (v === ')') d--;
            else if (d === 0 && toks[x].t === 'id' && ['where', 'from', 'returning'].includes(v)) break;
            else if (d === 0 && toks[x].t === 'id' && toks[x + 1]?.v === '=' && (toks[x - 1].v === 'set' || toks[x - 1].v === ',')) {
              refs.push({ table: target, column: toks[x].v, how: 'set' });
              role[x] = 'done';
            }
          }
        }
        break;
      default:
        break;
    }
  }

  const distinctTables = new Set(tables.map((t) => t.name));
  const single = distinctTables.size === 1 && !hasJoin && !hasSub && !hasSetOp ? [...distinctTables][0] : undefined;
  const outputAliases = new Set<string>();
  for (let i = 1; i < toks.length; i++) {
    if (toks[i - 1].v === 'as' && toks[i].t === 'id' && role[i] === undefined) outputAliases.add(toks[i].v);
  }

  for (let i = 0; i < toks.length; i++) {
    const tk = toks[i];
    const prev = toks[i - 1];
    if (role[i]) continue;
    if (tk.t === 'param') {
      leave('placeholder');
      continue;
    }
    if (tk.t === 'p' && tk.v === '*' && (prev?.v === 'select' || prev?.v === ',' || prev?.v === 'distinct')) {
      leave('star');
      continue;
    }
    if (tk.t === 'q') {
      const parts = tk.parts as string[];
      if (toks[i + 1]?.v === '(') continue; // schema.function(...)
      const column = parts[parts.length - 1];
      if (column === '*') {
        leave('star');
        continue;
      }
      const table = aliasOf.get(parts[parts.length - 2]);
      if (!table) {
        leave('qualifier the statement does not declare');
        continue;
      }
      refs.push({ table, column, how: 'qualified' });
      continue;
    }
    if (tk.t !== 'id' || isKeyword(tk)) continue;
    if (toks[i + 1]?.v === '(' && !tk.quoted) continue; // a function name
    if (prev?.v === '::') continue; // a type name
    if (!tk.quoted && KEYWORD_OR_COLUMN.has(tk.v)) {
      leave('a word that may be a keyword or a column');
      continue;
    }
    if (prev?.v === 'as') continue; // an alias being declared
    if (prev && (prev.t === 'num' || prev.t === 'str' || prev.v === ')' || ((prev.t === 'id' || prev.t === 'q') && !isKeyword(prev)))) {
      continue; // an alias declared without AS, or an operator class
    }
    if (outputAliases.has(tk.v)) {
      leave('output alias');
      continue;
    }
    if (!single) {
      leave(distinctTables.size === 0 ? 'bare column with no table' : 'bare column beside a join, subquery or second table');
      continue;
    }
    refs.push({ table: single, column: tk.v, how: isIndex ? 'index' : 'bare' });
  }
  return { refs, leftOut, read: true };
}

// ---------------------------------------------------------------------------
// Checking against the migrations
// ---------------------------------------------------------------------------

export interface Finding {
  file: string;
  table: string;
  column: string;
}

export interface Result {
  statements: number;
  checked: number;
  gaps: Finding[];
  leftOut: Record<string, number>;
}

/** Check the SQL of Markdown files (path and text) against a schema. */
export function checkMarkdown(docs: { file: string; text: string }[], schema: Map<string, Set<string>>): Result {
  const gaps = new Map<string, Finding>();
  const leftOut: Record<string, number> = {};
  const leave = (why: string, n = 1) => {
    leftOut[why] = (leftOut[why] ?? 0) + n;
  };
  let count = 0;
  let checked = 0;
  for (const { file, text } of docs) {
    for (const block of sqlBlocks(text)) {
      const cleaned = cleanSql(block);
      const defined = definedNames(cleaned);
      for (const stmt of statements(cleaned)) {
        const a = analyzeStatement(stmt);
        if (!a.read) continue;
        count++;
        for (const [why, n] of Object.entries(a.leftOut)) leave(why, n);
        for (const ref of a.refs) {
          if (defined.has(ref.table)) {
            leave('a table the block defines itself');
            continue;
          }
          if (ref.table.startsWith('pg_')) {
            leave('a catalog table');
            continue;
          }
          const cols = schema.get(ref.table);
          if (!cols) {
            leave('a table no migration creates');
            continue;
          }
          checked++;
          if (!cols.has(ref.column)) {
            const g = { file, table: ref.table, column: ref.column };
            gaps.set(`${file}\t${ref.table}\t${ref.column}`, g);
          }
        }
      }
    }
  }
  return { statements: count, checked, gaps: [...gaps.values()], leftOut };
}

function readDocs(): { file: string; text: string }[] {
  return markdownFiles(ROOT)
    .sort()
    .map((f) => ({ file: toPosix(relative(ROOT, f)), text: readFileSync(f, 'utf8') }));
}

const key = (g: { file: string; table: string; column: string }) => `${g.file}\t${g.table}\t${g.column}`;

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('the reader, on small fixed strings', () => {
  const schema = migrationSchema([
    { name: '001_a.sql', sql: "CREATE TABLE IF NOT EXISTS widgets (\n  id UUID PRIMARY KEY,\n  name TEXT NOT NULL, -- a comment; with a semicolon\n  old_flag BOOLEAN,\n  note TEXT DEFAULT 'a; b',\n  CONSTRAINT widgets_name_key UNIQUE (name)\n);" },
    { name: '002_b.sql', sql: 'ALTER TABLE widgets\n  ADD COLUMN IF NOT EXISTS size INTEGER,\n  DROP COLUMN IF EXISTS old_flag,\n  ADD CONSTRAINT size_positive CHECK (size > 0);\nALTER TABLE widgets RENAME COLUMN note TO remark;' },
    { name: '003_c.sql', sql: 'CREATE TABLE gadgets (id UUID, widget_id UUID);\nALTER TABLE gadgets RENAME TO gizmos;\nDO $$ BEGIN ALTER TABLE gizmos ADD COLUMN colour TEXT; END $$;' },
    { name: '004_d.sql', sql: 'CREATE TABLE IF NOT EXISTS widgets (id UUID, never_added TEXT);' },
  ]).tables;
  const doc = (sql: string) => [{ file: 'x.md', text: '```sql\n' + sql + '\n```\n' }];
  const gapsOf = (sql: string) => checkMarkdown(doc(sql), schema).gaps.map((g) => `${g.table}.${g.column}`);

  it('builds the columns each table has after every migration', () => {
    expect([...(schema.get('widgets') ?? [])].sort()).toEqual(['id', 'name', 'remark', 'size']);
    expect([...(schema.get('gizmos') ?? [])].sort()).toEqual(['colour', 'id', 'widget_id']);
    expect(schema.has('gadgets')).toBe(false);
  });

  it('catches a missing column and passes an existing one', () => {
    expect(gapsOf("SELECT id, name, colour FROM widgets WHERE size > 1 ORDER BY name")).toEqual(['widgets.colour']);
    expect(gapsOf('SELECT id, name FROM widgets')).toEqual([]);
    expect(gapsOf("INSERT INTO widgets (id, name, old_flag) VALUES ('a', 'b', true)")).toEqual(['widgets.old_flag']);
    expect(gapsOf("UPDATE widgets SET remark = 'x', note = 'y' WHERE id = 'a'")).toEqual(['widgets.note']);
    expect(gapsOf('SELECT w.name, g.colour, g.shade FROM widgets w JOIN gizmos AS g ON g.widget_id = w.id')).toEqual(['gizmos.shade']);
    expect(gapsOf('CREATE INDEX idx_w ON widgets (size) WHERE never_added IS NULL')).toEqual(['widgets.never_added']);
  });

  it('leaves out and counts what it cannot attribute with certainty', () => {
    const r = checkMarkdown(
      doc(
        'SELECT name, colour FROM widgets w JOIN gizmos g ON g.widget_id = w.id;\n' +
          'SELECT * FROM widgets WHERE id = $1;\n' +
          'SELECT id FROM widgets WHERE id IN (SELECT widget_id FROM gizmos);\n' +
          'SELECT COUNT(*) AS total FROM widgets ORDER BY total;\n' +
          'SELECT x.anything FROM widgets;\n' +
          'WITH t AS (SELECT id FROM widgets) SELECT t.id FROM t;\n' +
          'SELECT nope FROM missing_table;\n' +
          'SELECT id FROM widgets WHERE timestamp > NOW();\n' +
          'psql -U someone\n\\dt',
      ),
      schema,
    );
    expect(r.gaps).toEqual([]);
    expect(r.leftOut).toMatchObject({
      // name, colour; id, id, widget_id; id inside WITH
      'bare column beside a join, subquery or second table': 6,
      star: 1,
      placeholder: 1,
      'output alias': 1,
      'qualifier the statement does not declare': 1,
      'a table the block defines itself': 1,
      'a table no migration creates': 1,
      'a word that may be a keyword or a column': 1,
    });
  });
});

describe('Markdown SQL names columns the migrations create', () => {
  const schema = migrationSchema(readMigrations(MIGRATIONS));
  const result = checkMarkdown(readDocs(), schema.tables);

  it('reads tables and column changes from the migrations', () => {
    expect(schema.createdTables).toBeGreaterThan(0);
    expect(schema.tables.size).toBeGreaterThan(0);
    expect(schema.columnEvents).toBeGreaterThan(0);
  });

  it('finds SQL statements and checks column references in the Markdown', () => {
    expect(result.statements).toBeGreaterThan(0);
    expect(result.checked).toBeGreaterThan(0);
  });

  it('every column is created by a migration on that table, or listed in KNOWN_GAPS', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = result.gaps.filter((g) => !listed.has(key(g))).map(key);
    expect(unlisted, 'columns the migrations do not create, not in KNOWN_GAPS').toEqual([]);
  });

  it('every KNOWN_GAPS entry still names a missing column', () => {
    const present = new Set(result.gaps.map(key));
    const stale = KNOWN_GAPS.filter((g) => !present.has(key(g))).map(key);
    expect(stale, 'listed gaps that no longer exist').toEqual([]);
  });
});
