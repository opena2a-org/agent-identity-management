import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Tables in the repository's Markdown keep the header's cell count in every
 * row. On GitHub a table whose header and delimiter rows differ in cell count
 * is not a table, a longer body row loses its extra cells, a shorter one shows
 * blanks. The test only reads files. KNOWN_GAPS lists the findings the tree
 * holds today (file, kind, row text), so the list can only shrink.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const SKIP_DIRS = new Set(['node_modules', '.venv', 'venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__']);

type Kind = 'delimiter-mismatch' | 'too-many-cells' | 'too-few-cells';

interface Finding {
  kind: Kind;
  row: string;
}

/** Split a table row into cells by the GFM rule. */
export function splitRow(line: string): string[] {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|')) {
    let bs = 0;
    for (let i = s.length - 2; i >= 0 && s[i] === '\\'; i--) bs++;
    if (bs % 2 === 0) s = s.slice(0, -1);
  }
  const cells: string[] = [];
  let cur = '';
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (c === '\\' && i + 1 < s.length) {
      cur += c + s[i + 1];
      i++;
    } else if (c === '|') {
      cells.push(cur);
      cur = '';
    } else {
      cur += c;
    }
  }
  cells.push(cur);
  return cells;
}

function isDelimiterRow(line: string): boolean {
  if (!line.includes('|') || !line.includes('-')) return false;
  return splitRow(line).every((c) => /^\s*:?-+:?\s*$/.test(c));
}

/** Remove block quote markers and list item markers from a line. */
function stripPrefix(line: string): { text: string; list: boolean } {
  let s = line;
  let list = false;
  for (;;) {
    const q = /^ {0,3}> ?/.exec(s);
    if (q) {
      s = s.slice(q[0].length);
      continue;
    }
    const l = /^\s*(?:[-*+]|\d{1,9}[.)])\s+/.exec(s);
    if (l && l[0].length > 0) {
      s = s.slice(l[0].length);
      list = true;
      continue;
    }
    break;
  }
  return { text: s, list };
}

/** Find the tables of a Markdown text outside code and report malformed ones. */
export function findTableFindings(text: string): Finding[] {
  const findings: Finding[] = [];
  const lines: string[] = [];
  let fence: string | null = null;
  let inList = false;
  let prevBlank = true;
  let inIndented = false;
  for (const raw of text.split(/\r?\n/)) {
    const { text: t, list } = stripPrefix(raw);
    let keep: string | null = null;
    if (fence !== null) {
      const m = /^\s*(`{3,}|~{3,})\s*$/.exec(t);
      if (m && m[1][0] === fence[0] && m[1].length >= fence.length) fence = null;
    } else {
      const f = /^\s*(`{3,}|~{3,})/.exec(t);
      if (f) {
        fence = f[1];
      } else if (raw.trim() === '') {
        keep = '';
        prevBlank = true;
        inIndented = false;
        lines.push('');
        continue;
      } else {
        if (list) inList = true;
        else if (!/^\s/.test(raw)) inList = false;
        if (/^( {4}|\t)/.test(raw) && !inList && (prevBlank || inIndented)) {
          inIndented = true;
        } else {
          inIndented = false;
          keep = t;
        }
      }
    }
    prevBlank = false;
    lines.push(keep ?? '\u0000');
  }
  // '' ends a table; '\u0000' (code) ends it too and is never a row
  for (let i = 0; i + 1 < lines.length; i++) {
    const head = lines[i];
    if (head === '' || head === '\u0000' || !head.includes('|')) continue;
    const delim = lines[i + 1];
    if (delim === '' || delim === '\u0000' || !isDelimiterRow(delim)) continue;
    const n = splitRow(head).length;
    if (splitRow(delim).length !== n) {
      findings.push({ kind: 'delimiter-mismatch', row: head.trim() });
      i++;
      continue;
    }
    let j = i + 2;
    for (; j < lines.length; j++) {
      const r = lines[j];
      if (r === '' || r === '\u0000' || /^\s{0,3}#{1,6}(\s|$)/.test(r)) break;
      const c = splitRow(r).length;
      if (c > n) findings.push({ kind: 'too-many-cells', row: r.trim() });
      else if (c < n) findings.push({ kind: 'too-few-cells', row: r.trim() });
    }
    i = j - 1;
  }
  return findings;
}

function markdownFiles(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const p = join(dir, name);
    const st = statSync(p);
    if (st.isDirectory()) markdownFiles(p, out);
    else if (/\.(md|markdown)$/i.test(name)) out.push(p);
  }
  return out;
}

interface Gap {
  file: string;
  kind: Kind;
  row: string;
  reason: string;
}

const KNOWN_GAPS: Gap[] = [];

const key = (file: string, kind: string, row: string) => `${file}\n${kind}\n${row}`;

describe('Markdown table shape: reader', () => {
  it('passes a well-formed table', () => {
    expect(findTableFindings('| a | b |\n|---|:-:|\n| 1 | 2 |\n| 3 | 4 |\n')).toEqual([]);
  });
  it('reports a header and delimiter of different cell counts', () => {
    expect(findTableFindings('| a | b |\n|---|\n| 1 | 2 |\n')).toEqual([{ kind: 'delimiter-mismatch', row: '| a | b |' }]);
  });
  it('reports an unescaped pipe in a code span as too many cells', () => {
    expect(findTableFindings('| a | b |\n|---|---|\n| `x|y` | 2 |\n')).toEqual([{ kind: 'too-many-cells', row: '| `x|y` | 2 |' }]);
  });
  it('reports a short row', () => {
    expect(findTableFindings('| a | b |\n|---|---|\n| 1 |\n')).toEqual([{ kind: 'too-few-cells', row: '| 1 |' }]);
  });
  it('passes a row using an escaped pipe', () => {
    expect(findTableFindings('| a | b |\n|---|---|\n| `x\\|y` | 2 |\n')).toEqual([]);
  });
  it('ignores a table inside a fenced code block', () => {
    expect(findTableFindings('```md\n| a | b |\n|---|\n| 1 |\n```\n')).toEqual([]);
  });
  it('ignores a table inside an indented code block', () => {
    expect(findTableFindings('text\n\n    | a | b |\n    |---|\n')).toEqual([]);
  });
  it('checks tables in block quotes and list items', () => {
    expect(findTableFindings('> | a | b |\n> |---|---|\n> | 1 |\n')).toEqual([{ kind: 'too-few-cells', row: '| 1 |' }]);
    expect(findTableFindings('- | a | b |\n  |---|---|\n  | 1 | 2 | 3 |\n')).toEqual([{ kind: 'too-many-cells', row: '| 1 | 2 | 3 |' }]);
  });
  it('accepts tables without outer pipes', () => {
    expect(findTableFindings('a | b\n--|--\n1 | 2\n')).toEqual([]);
  });
});

describe('Markdown table shape: repository', () => {
  const actual: { file: string; kind: Kind; row: string }[] = [];
  for (const p of markdownFiles(ROOT)) {
    const file = relative(ROOT, p).split(sep).join('/');
    for (const f of findTableFindings(readFileSync(p, 'utf8'))) actual.push({ file, ...f });
  }

  it('has every finding listed with a reason', () => {
    const known = new Set(KNOWN_GAPS.map((g) => key(g.file, g.kind, g.row)));
    const unlisted = actual.filter((a) => !known.has(key(a.file, a.kind, a.row)));
    expect(unlisted).toEqual([]);
  });

  it('lists no entry that has stopped matching', () => {
    const found = new Set(actual.map((a) => key(a.file, a.kind, a.row)));
    const stale = KNOWN_GAPS.filter((g) => !found.has(key(g.file, g.kind, g.row)));
    expect(stale).toEqual([]);
  });

  it('states when the tree has no finding', () => {
    if (actual.length === 0) expect(KNOWN_GAPS).toEqual([]);
    expect(KNOWN_GAPS.every((g) => g.reason.length > 0)).toBe(true);
  });
});
