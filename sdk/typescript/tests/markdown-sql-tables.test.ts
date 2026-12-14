import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Every database table the Markdown's SQL names is a table the backend
 * migrations create (and no later migration drops or renames away).
 *
 * The SQL read is the code blocks tagged sql and the quoted statement of a
 * `psql -c` command in shell blocks. Table names only, never columns. The test
 * only reads files. KNOWN_GAPS lists the tables the migrations do not create.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const MIGRATIONS = join(ROOT, 'apps', 'backend', 'migrations');
const SKIP_DIRS = new Set(['node_modules', '.venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__']);
const SHELL_TAGS = new Set(['bash', 'sh', 'shell', 'zsh', 'console']);

interface Gap {
  file: string;
  table: string;
  reason: string;
}

const KNOWN_GAPS: Gap[] = [
  {
    file: 'docs/troubleshooting/authentication.md',
    table: 'security_alerts',
    reason: 'no migration creates it; security_alerts is only a column of trust_scores',
  },
  {
    file: 'docs/troubleshooting/authentication.md',
    table: 'token_usage_logs',
    reason: 'no migration creates this table',
  },
];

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

/** Fenced blocks with their lowercase language tag. */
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

/** SQL statements a reader is shown in one Markdown file, as whole blocks. */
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

function stripComments(sql: string): string {
  return sql.replace(/\/\*[\s\S]*?\*\//g, ' ').replace(/--[^\n]*/g, ' ');
}

const IDENT = '(?:"[^"]+"|[A-Za-z_][A-Za-z0-9_$]*)';
const QNAME = `${IDENT}(?:\\s*\\.\\s*${IDENT})?`;

function bareName(q: string): string {
  const parts = q.split('.').map((s) => s.trim().replace(/^"|"$/g, ''));
  return parts[parts.length - 1].toLowerCase();
}

/** Table names a block defines itself: WITH names and CREATE TABLE targets. */
function definedNames(sql: string): Set<string> {
  const defined = new Set<string>();
  const create = new RegExp(`\\bCREATE\\s+(?:(?:GLOBAL\\s+|LOCAL\\s+)?(?:TEMP|TEMPORARY)\\s+|UNLOGGED\\s+)?TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})`, 'gi');
  let m: RegExpExecArray | null;
  while ((m = create.exec(sql))) defined.add(bareName(m[1]));
  const cte = new RegExp(`(?:\\bWITH\\s+(?:RECURSIVE\\s+)?|\\)\\s*,\\s*)(${IDENT})\\s*(?:\\([^)]*\\)\\s*)?AS\\s*(?:NOT\\s+MATERIALIZED\\s*|MATERIALIZED\\s*)?\\(`, 'gi');
  while ((m = cte.exec(sql))) defined.add(bareName(m[1]));
  return defined;
}

const KEYWORD_AFTER = new Set(['select', 'lateral', 'only', 'unnest', 'generate_series', 'values', 'set', 'where']);

/** Table names a statement reads or writes, catalogs and self-defined names left out. */
export function tablesIn(rawSql: string): string[] {
  const sql = stripComments(rawSql).replace(/'(?:[^']|'')*'/g, "''");
  const defined = definedNames(sql);
  const found = new Set<string>();
  const re = new RegExp(
    `(?<![A-Za-z0-9_])(?:(FOR|ON|DO)\\s+)?(FROM|JOIN|INTO|UPDATE|ALTER\\s+TABLE|TRUNCATE(?:\\s+TABLE)?)\\s+(?:ONLY\\s+)?(?:IF\\s+EXISTS\\s+)?(${QNAME})(\\s*\\()?`,
    'gi',
  );
  let m: RegExpExecArray | null;
  while ((m = re.exec(sql))) {
    const kw = m[2].toUpperCase();
    if (m[1] && kw === 'UPDATE') continue; // FOR UPDATE, ON UPDATE, DO UPDATE
    if (m[1] && m[1].toUpperCase() === 'FOR') continue;
    if (m[4] && kw !== 'INTO') continue; // function call such as unnest(...)
    const raw = m[3];
    const name = bareName(raw);
    if (KEYWORD_AFTER.has(name) && !raw.startsWith('"')) continue;
    if (/^pg_/.test(name) || /^information_schema\b/i.test(raw.replace(/"/g, ''))) continue;
    if (defined.has(name)) continue;
    found.add(name);
  }
  return [...found];
}

/** Tables the migrations leave in place, applying the files in name order. */
export function migrationTables(dir: string): { live: Set<string>; created: number } {
  const live = new Set<string>();
  let created = 0;
  const files = readdirSync(dir).filter((f) => f.endsWith('.sql') && !/\.down\.sql$/.test(f)).sort();
  const create = new RegExp(`\\bCREATE\\s+(?:UNLOGGED\\s+)?TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?(${QNAME})`, 'gi');
  const drop = new RegExp(`\\bDROP\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(${QNAME}(?:\\s*,\\s*${QNAME})*)`, 'gi');
  const rename = new RegExp(`\\bALTER\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(?:ONLY\\s+)?(${QNAME})\\s+RENAME\\s+TO\\s+(${IDENT})`, 'gi');
  for (const f of files) {
    const sql = stripComments(readFileSync(join(dir, f), 'utf8'));
    const events: { at: number; run: () => void }[] = [];
    let m: RegExpExecArray | null;
    while ((m = create.exec(sql))) {
      const n = bareName(m[1]);
      events.push({ at: m.index, run: () => { live.add(n); created++; } });
    }
    while ((m = drop.exec(sql))) {
      const names = m[1].split(',').map(bareName);
      events.push({ at: m.index, run: () => names.forEach((n) => live.delete(n)) });
    }
    while ((m = rename.exec(sql))) {
      const from = bareName(m[1]);
      const to = bareName(m[2]);
      events.push({ at: m.index, run: () => { live.delete(from); live.add(to); } });
    }
    events.sort((a, b) => a.at - b.at).forEach((e) => e.run());
  }
  return { live, created };
}

function collect(): { file: string; table: string }[] {
  const out: { file: string; table: string }[] = [];
  for (const f of markdownFiles(ROOT).sort()) {
    const rel = toPosix(relative(ROOT, f));
    const tables = new Set<string>();
    for (const block of sqlBlocks(readFileSync(f, 'utf8'))) {
      for (const t of tablesIn(block)) tables.add(t);
    }
    for (const t of tables) out.push({ file: rel, table: t });
  }
  return out;
}

describe('Markdown SQL names tables the migrations create', () => {
  const { live, created } = migrationTables(MIGRATIONS);
  const named = collect();
  const key = (g: { file: string; table: string }) => `${g.file}\t${g.table}`;

  it('reads CREATE TABLE statements from the migrations', () => {
    expect(created).toBeGreaterThan(0);
    expect(live.size).toBeGreaterThan(0);
  });

  it('finds table names in the Markdown SQL', () => {
    expect(named.length).toBeGreaterThan(0);
  });

  it('every table is created by a migration, or listed in KNOWN_GAPS', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = named.filter((n) => !live.has(n.table) && !listed.has(key(n))).map(key);
    expect(unlisted, 'tables the migrations do not create, not in KNOWN_GAPS').toEqual([]);
  });

  it('every KNOWN_GAPS entry still names a missing table', () => {
    const present = new Set(named.filter((n) => !live.has(n.table)).map(key));
    const stale = KNOWN_GAPS.filter((g) => !present.has(key(g))).map(key);
    expect(stale, 'listed gaps that no longer exist').toEqual([]);
  });
});
