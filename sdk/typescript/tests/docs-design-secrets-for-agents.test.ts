import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * docs/design/secrets-for-agents.md keeps two of its own rules.
 *
 * The order of the build rows. The page says the order is the `needs` column:
 * a row is started when every row it needs is done. Its section 5.5 has two
 * rules for a value the server keeps for a connection. The value is sealed
 * before it is stored. No value is released when the record of the release
 * cannot be written. Each row can pass its own test while the order still lets
 * a value in, or out, before the row that seals it and the row where a use is
 * recorded. Nothing else would notice. So the order is held to the rules:
 *
 *   - one row seals such a value, one row puts it in, one row releases it, one
 *     row records a use, and one row says where the value is stored;
 *   - a row that puts a value in seals it in the same row or needs the row
 *     that does, and needs the row where a use is recorded;
 *   - the row that says where the value is stored is the row that seals it;
 *   - a row that releases a value needs the row that seals it and the row
 *     where a use is recorded, and its files cell names a file that row adds,
 *     since a release with no record store cannot refuse for a missing record;
 *   - every row section 5.5 names for "No record, no use" needs the row where
 *     a use is recorded, and the row it names for the seal is the row that
 *     seals;
 *   - no row needs itself, and every row a row needs is in the table.
 *
 * A row is found by what its `what` cell says.
 *
 * The Abuse section. It is a table in the style of section 6.2 of
 * docs/design/trust.md: a rule, how it is turned against a victim or gamed,
 * and what stops it. It is about the design. The page names a weakness of
 * what exists by its class only, so the section holds none of the marks the
 * page uses for a statement about what exists, and names no program, no file
 * and no route: no code span, and none of the words in MARKS. The four risks
 * the page was asked to answer stay in it.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PAGE = 'docs/design/secrets-for-agents.md';

interface Row {
  pageLine: number;
  header: string[];
  cells: string[];
}

function cellsOf(line: string): string[] {
  return line
    .trim()
    .replace(/^\|/, '')
    .replace(/\|$/, '')
    .split('|')
    .map((c) => c.trim());
}

/** The rows of every table of `lines`, outside fenced code blocks. The header and the rule under it are not rows. */
export function tableRows(lines: readonly string[], start = 1): Row[] {
  const rows: Row[] = [];
  let header: string[] | null = null;
  let fenced = false;
  lines.forEach((line, offset) => {
    if (/^ {0,3}(`{3,}|~{3,})/.test(line)) {
      fenced = !fenced;
      header = null;
      return;
    }
    if (fenced) return;
    if (!/^\s*\|/.test(line)) {
      header = null;
      return;
    }
    const cells = cellsOf(line);
    if (header === null) {
      header = cells;
      return;
    }
    if (cells.every((c) => /^:?-{3,}:?$/.test(c))) return;
    rows.push({ pageLine: start + offset, header, cells });
  });
  return rows;
}

/** One row of the build order. */
export interface BuildRow {
  pageLine: number;
  step: number;
  what: string;
  /** The files the row names, without the mark of a new file. */
  files: string[];
  /** The files the row adds: the ones it marks (NEW). */
  adds: string[];
  needs: number[];
}

/** The rows of the build order: the table whose header is step, what, files, its test, needs, waits. */
export function buildRows(markdown: string): BuildRow[] {
  return tableRows(markdown.split(/\r?\n/))
    .filter((r) => r.header.join('|').toLowerCase() === 'step|what|files|its test|needs|waits' && r.cells.length === 6)
    .map((r) => {
      const named = r.cells[2].split(',').map((f) => f.trim()).filter((f) => f !== '');
      return {
        pageLine: r.pageLine,
        step: Number(r.cells[0]),
        what: r.cells[1],
        files: named.map((f) => f.replace(/\s*\(NEW\)$/, '')),
        adds: named.filter((f) => /\(NEW\)$/.test(f)).map((f) => f.replace(/\s*\(NEW\)$/, '')),
        needs: [...r.cells[4].matchAll(/\d+/g)].map((m) => Number(m[0])),
      };
    });
}

/** Every row that `row` needs, directly or through other rows. */
export function neededBy(row: BuildRow, byStep: ReadonlyMap<number, BuildRow>): Set<number> {
  const seen = new Set<number>();
  const walk = (step: number): void => {
    for (const n of byStep.get(step)?.needs ?? []) {
      if (seen.has(n)) continue;
      seen.add(n);
      walk(n);
    }
  };
  walk(row.step);
  return seen;
}

/** The kinds of row the order is held to. A row is of a kind by what its `what` cell says. */
export const KINDS: ReadonlyArray<{ kind: string; says: string; is: (r: BuildRow) => boolean }> = [
  { kind: 'seals', says: 'seals a value the server keeps before it is stored', is: (r) => /\bsealed before it is stored\b/i.test(r.what) },
  { kind: 'stores', says: 'says where a value the server keeps is stored', is: (r) => /\bit is stored in\b/i.test(r.what) },
  { kind: 'takesIn', says: 'puts a value the server keeps in', is: (r) => /\bputs a value in\b/i.test(r.what) },
  { kind: 'releases', says: 'releases a value the server keeps', is: (r) => /^Release of a value the server keeps\b/i.test(r.what) },
  { kind: 'records', says: 'records a use', is: (r) => /^A use is recorded\b/i.test(r.what) },
];

/** The rows section 5.5 names in the `where it is built` cell of the rule that matches `rule`, or null when there is no such rule. */
export function builtIn(markdown: string, rule: RegExp): number[] | null {
  const row = tableRows(markdown.split(/\r?\n/)).find(
    (r) => r.header.join('|').toLowerCase() === 'rule|where it is built' && r.cells.length === 2 && rule.test(r.cells[0]),
  );
  return row ? [...row.cells[1].matchAll(/\d+/g)].map((m) => Number(m[0])) : null;
}

export const NO_RECORD_NO_USE = /^No record, no use\b/;
export const SEALED_RULE = /\bsealed before it is stored\b/;

/**
 * Where the order of the build rows lets a value the server keeps in, or out,
 * before it is sealed and before its use can be recorded: one line of text for
 * each fault.
 */
export function orderFaults(markdown: string): string[] {
  const build = buildRows(markdown);
  if (build.length === 0) return [`${PAGE}: the page has no build-order table`];
  const faults: string[] = [];
  const byStep = new Map(build.map((b) => [b.step, b]));
  const needed = new Map(build.map((b) => [b.step, neededBy(b, byStep)]));
  const at = (b: BuildRow): string => `${PAGE}:${b.pageLine}: row ${b.step}`;
  const needsOne = (b: BuildRow, rows: readonly BuildRow[]): boolean => rows.some((r) => needed.get(b.step)!.has(r.step));
  for (const b of build) {
    for (const n of b.needs) if (!byStep.has(n)) faults.push(`${at(b)} needs row ${n}, which the build order does not hold`);
    if (needed.get(b.step)!.has(b.step)) faults.push(`${at(b)} needs itself, directly or through other rows`);
  }
  const rowsOf = new Map(KINDS.map((k) => [k.kind, build.filter(k.is)]));
  for (const k of KINDS) {
    const found = rowsOf.get(k.kind)!;
    if (found.length === 0) faults.push(`${PAGE}: no row of the build order ${k.says}`);
    if (found.length > 1) faults.push(`${PAGE}: rows ${found.map((r) => r.step).join(', ')} of the build order each ${k.says.replace(/^(\w+)s\b/, '$1')}, and one row does that`);
  }
  const [seals, stores, takesIn, releases, records] = KINDS.map((k) => rowsOf.get(k.kind)!);
  for (const t of takesIn) {
    if (!seals.includes(t) && !needsOne(t, seals)) faults.push(`${at(t)} puts a value in, and neither seals it nor needs the row that seals it`);
    if (!needsOne(t, records)) faults.push(`${at(t)} puts a value in, and needs no row where a use is recorded`);
  }
  for (const s of stores) {
    if (!seals.includes(s)) faults.push(`${at(s)} says where a value is stored, and does not seal it in that row`);
  }
  for (const r of releases) {
    if (!needsOne(r, seals)) faults.push(`${at(r)} releases a value, and needs no row that seals it`);
    if (!needsOne(r, records)) faults.push(`${at(r)} releases a value, and needs no row where a use is recorded`);
    if (!records.some((rec) => rec.adds.some((f) => r.files.includes(f)))) {
      faults.push(`${at(r)} releases a value, and its files name no file that the row where a use is recorded adds`);
    }
  }
  const noRecordNoUse = builtIn(markdown, NO_RECORD_NO_USE);
  if (noRecordNoUse === null || noRecordNoUse.length === 0) {
    faults.push(`${PAGE}: no rule of the page starts "No record, no use" and names the rows where it is built`);
  } else {
    for (const step of noRecordNoUse) {
      const row = byStep.get(step);
      if (!row) faults.push(`${PAGE}: "No record, no use" is built in row ${step}, which the build order does not hold`);
      else if (!needsOne(row, records)) faults.push(`${at(row)} is where "No record, no use" is built, and needs no row where a use is recorded`);
    }
  }
  const sealed = builtIn(markdown, SEALED_RULE);
  const sealing = seals.map((s) => s.step);
  if (JSON.stringify(sealed) !== JSON.stringify(sealing)) {
    faults.push(`${PAGE}: a value is sealed in row ${sealing.join(', ') || 'none'}, and the rule of the seal says it is built in row ${sealed && sealed.length > 0 ? sealed.join(', ') : 'none'}`);
  }
  return faults;
}

/** The section whose heading ends with `title`: its first line on the page (1-based) and its lines, heading included. */
export function sectionOf(markdown: string, title: string): { start: number; lines: string[] } | null {
  const lines = markdown.split(/\r?\n/);
  const at = lines.findIndex((l) => new RegExp(`^(#{1,6})\\s+(?:\\d+(?:\\.\\d+)*\\.?\\s+)?${title}\\s*$`).test(l));
  if (at < 0) return null;
  const level = /^(#+)/.exec(lines[at])![1].length;
  let end = lines.length;
  for (let i = at + 1; i < lines.length; i += 1) {
    const heading = /^(#{1,6})\s/.exec(lines[i]);
    if (heading && heading[1].length <= level) {
      end = i;
      break;
    }
  }
  return { start: at + 1, lines: lines.slice(at, end) };
}

/**
 * The words the Abuse section does not hold. "As read" and "today" are the
 * page's marks for a statement about what exists. The others name a place, or
 * say that something is not there.
 */
export const MARKS: readonly RegExp[] = [
  /\bas read\b/i,
  /\btoday(?:'s)?\b/i,
  /\balready\b/i,
  /\byet\b/i,
  /\bprograms?\b/i,
  /\broutes?\b/i,
  /\bresolve\b/i,
  /\bfiles?\b/i,
  /\bsource (?:file|code)\b/i,
  /\b\w+'s source\b/i,
  /\bholds none\b/i,
  /\bmissing\b/i,
  /\babsent\b/i,
];

/** The risks the section must answer, each by words its middle cell holds. */
export const RISKS: ReadonlyArray<{ risk: string; is: RegExp }> = [
  { risk: 'an agent that asks for a grant it was not given', is: /\basks for a grant it was not given\b/i },
  { risk: 'a hijacked agent that uses a grant it does hold', is: /\bhijacked agent uses a grant it does hold\b/i },
  { risk: 'a broker that cannot reach the server', is: /\bbroker cannot reach the server\b/i },
  { risk: 'a developer who pastes the value into code anyway', is: /\bpastes the value into code anyway\b/i },
];

/** Where the Abuse section says more of a risk than its class, or leaves out a risk it must answer: one line for each fault. */
export function abuseFaults(markdown: string): string[] {
  const section = sectionOf(markdown, 'Abuse');
  if (section === null) return [`${PAGE}: the page has no section "Abuse"`];
  const faults: string[] = [];
  section.lines.forEach((line, offset) => {
    const where = `${PAGE}:${section.start + offset}`;
    if (/`/.test(line)) faults.push(`${where}: a code span stands in the Abuse section`);
    for (const mark of MARKS) {
      const found = mark.exec(line);
      if (found) faults.push(`${where}: "${found[0]}" stands in the Abuse section`);
    }
  });
  const rows = tableRows(section.lines, section.start).filter((r) => r.header.join('|').toLowerCase() === 'rule|turned against a victim, or gamed|what stops it');
  if (rows.length === 0) faults.push(`${PAGE}: the Abuse section has no table of rule, turned against a victim or gamed, and what stops it`);
  for (const r of rows) {
    if (r.cells.length !== 3 || r.cells.some((c) => c === '')) faults.push(`${PAGE}:${r.pageLine}: a row of the Abuse table does not hold a rule, a risk and what stops it`);
  }
  for (const k of RISKS) {
    if (!rows.some((r) => k.is.test(r.cells[1] ?? ''))) faults.push(`${PAGE}: the Abuse table has no row for ${k.risk}`);
  }
  return faults;
}

describe('docs/design/secrets-for-agents.md keeps its own rules', () => {
  const markdown = readFileSync(join(REPO_ROOT, PAGE), 'utf8');

  // The order of the rows. Each sample is a build order of a few rows, and the files are any files.

  const rules = [
    '### 5.5 Rules the design keeps',
    '',
    '| rule | where it is built |',
    '| --- | --- |',
    '| No record, no use. The server releases no value when the record cannot be written. | rows 9 and 18 |',
    '| A value the server keeps for a connection is sealed before it is stored. | row 24 |',
    '',
  ];
  const orderHead = ['## 9. Build order', '', '| step | what | files | its test | needs | waits |', '| --- | --- | --- | --- | --- | --- |'];
  const sealedLast = [
    ...rules,
    ...orderHead,
    '| 4 | The routes a person calls: add a connection. | docs/a.go (NEW) | A test. | | |',
    '| 6 | A broker is known to the server. | docs/b.go (NEW) | A test. | | |',
    '| 9 | Release of a value the server keeps: a route answers a broker. | docs/c.go (NEW) | A test. | 6 | |',
    '| 10 | A use is recorded: a table of its own. | docs/uses.sql (NEW), docs/uses.go (NEW) | A test. | 6 | |',
    '| 18 | Broker: each use is reported. | (the broker) | A test. | 10 | |',
    '| 24 | A value the server keeps for a connection is sealed before it is stored. | docs/d.go (NEW) | A test. | 4, 9 | A question? |',
  ].join('\n');
  const sealedFirst = [
    ...rules,
    ...orderHead,
    '| 4 | The routes a person calls: add a connection. No route of this row takes a value in. | docs/a.go (NEW) | A test. | | |',
    '| 6 | A broker is known to the server. | docs/b.go (NEW) | A test. | | |',
    '| 9 | Release of a value the server keeps: a route answers a broker. | docs/c.go (NEW), docs/uses.go | A test. | 6, 10, 24 | |',
    '| 10 | A use is recorded: a table of its own. | docs/uses.sql (NEW), docs/uses.go (NEW) | A test. | 6 | |',
    '| 18 | Broker: each use is reported. | (the broker) | A test. | 10 | |',
    '| 24 | A value the server keeps for a connection. One route puts a value in. The value is sealed before it is stored. It is stored in a table of its own. | docs/d.go (NEW) | A test. | 4, 10 | A question? |',
  ].join('\n');

  it('reads the rows, the files a row adds and the rows a rule names', () => {
    const rows = buildRows(sealedFirst);
    expect(rows.map((r) => r.step)).toEqual([4, 6, 9, 10, 18, 24]);
    expect(rows[2].files).toEqual(['docs/c.go', 'docs/uses.go']);
    expect(rows[2].adds).toEqual(['docs/c.go']);
    expect(rows[2].needs).toEqual([6, 10, 24]);
    expect(builtIn(sealedFirst, NO_RECORD_NO_USE)).toEqual([9, 18]);
    expect(builtIn(sealedFirst, SEALED_RULE)).toEqual([24]);
    expect(builtIn(sealedFirst, /^No such rule/)).toBeNull();
  });

  it('planted fault: a value released before it is sealed and before a use can be recorded, with no record store and no place it is stored, fails', () => {
    expect(orderFaults(sealedLast)).toEqual([
      `${PAGE}: no row of the build order says where a value the server keeps is stored`,
      `${PAGE}: no row of the build order puts a value the server keeps in`,
      `${PAGE}:14: row 9 releases a value, and needs no row that seals it`,
      `${PAGE}:14: row 9 releases a value, and needs no row where a use is recorded`,
      `${PAGE}:14: row 9 releases a value, and its files name no file that the row where a use is recorded adds`,
      `${PAGE}:14: row 9 is where "No record, no use" is built, and needs no row where a use is recorded`,
    ]);
    expect(orderFaults(sealedFirst)).toEqual([]);
    expect(orderFaults('## 9. Build order\n\nNo table.')).toHaveLength(1);
  });

  it('planted fault: a value taken in by a row that does not seal it, or before a use can be recorded, fails', () => {
    const takenInEarly = sealedFirst
      .replace('No route of this row takes a value in.', 'One route puts a value in.')
      .replace('One route puts a value in. The value is sealed', 'The value is sealed');
    expect(orderFaults(takenInEarly)).toEqual([
      `${PAGE}:12: row 4 puts a value in, and neither seals it nor needs the row that seals it`,
      `${PAGE}:12: row 4 puts a value in, and needs no row where a use is recorded`,
    ]);
    expect(orderFaults(sealedFirst.replace('| 4, 10 | A question? |', '| 4 | A question? |'))).toEqual([
      `${PAGE}:17: row 24 puts a value in, and needs no row where a use is recorded`,
    ]);
  });

  it('planted fault: a row that needs itself, a row that is not there, a seal the rule places elsewhere, a place of storage apart from the seal fail', () => {
    expect(orderFaults(sealedFirst.replace('| 4, 10 | A question? |', '| 4, 9, 10 | A question? |'))).toEqual([
      `${PAGE}:14: row 9 needs itself, directly or through other rows`,
      `${PAGE}:17: row 24 needs itself, directly or through other rows`,
    ]);
    expect(orderFaults(sealedFirst.replace('| 6, 10, 24 | |', '| 6, 10, 24, 30 | |'))).toEqual([
      `${PAGE}:14: row 9 needs row 30, which the build order does not hold`,
    ]);
    expect(orderFaults(sealedFirst.replace('is sealed before it is stored. | row 24 |', 'is sealed before it is stored. | row 4 |'))).toEqual([
      `${PAGE}: a value is sealed in row 24, and the rule of the seal says it is built in row 4`,
    ]);
    const storedApart = sealedFirst
      .replace(' It is stored in a table of its own.', '')
      .replace('No route of this row takes a value in.', 'It is stored in a table of its own.');
    expect(orderFaults(storedApart)).toEqual([
      `${PAGE}:12: row 4 says where a value is stored, and does not seal it in that row`,
    ]);
    expect(orderFaults(sealedFirst.replace('| rows 9 and 18 |', '| rows 9 and 6 |'))).toEqual([
      `${PAGE}:13: row 6 is where "No record, no use" is built, and needs no row where a use is recorded`,
    ]);
  });

  it('the build order takes in and releases no value the server keeps before the rows that seal it and record its use', () => {
    const faults = orderFaults(markdown);
    expect(faults, faults.join('\n')).toEqual([]);
  });

  // The Abuse section.

  const abuseHead = ['## 8. Abuse', '', 'The table is about the design.', '', '| rule | turned against a victim, or gamed | what stops it |', '| --- | --- | --- |'];
  const classOnly = [
    ...abuseHead,
    '| The code names a grant. | An agent asks for a grant it was not given. | The broker denies by default. |',
    '| An agent may use its grant. | A hijacked agent uses a grant it does hold. | The grant ends. |',
    '| The broker asks the server. | A broker cannot reach the server. | No answer is never read as yes. |',
    '| The value is kept in a store. | A developer pastes the value into code anyway. | The grant line is shorter than the paste. |',
    '| The broker serves the agent. | Something that is not the agent calls in its name. | The broker binds each request to its presenter. |',
    '',
    '## 9. Build order',
    '',
    'As read, a row names a file and a route of today.',
  ].join('\n');

  it('planted fault: a statement about what exists, a place, or a control said to be missing beside a risk fails', () => {
    expect(abuseFaults(classOnly)).toEqual([]);
    const said = classOnly.replace(
      'The broker binds each request to its presenter. |',
      "The profile asks for a proof. As read, the broker's source holds none today. |",
    );
    expect(abuseFaults(said)).toEqual([
      `${PAGE}:11: "As read" stands in the Abuse section`,
      `${PAGE}:11: "today" stands in the Abuse section`,
      `${PAGE}:11: "broker's source" stands in the Abuse section`,
      `${PAGE}:11: "holds none" stands in the Abuse section`,
    ]);
    expect(abuseFaults(classOnly.replace('The grant ends. |', 'The reference broker may not have that part yet. |'))).toEqual([
      `${PAGE}:8: "yet" stands in the Abuse section`,
    ]);
    expect(abuseFaults(classOnly.replace('Something that is not the agent', 'Another program on the same machine'))).toEqual([
      `${PAGE}:11: "program" stands in the Abuse section`,
    ]);
    expect(abuseFaults(classOnly.replace('No answer is never read as yes. |', 'The `/grant` route is refused, and so is resolve. |'))).toEqual([
      `${PAGE}:9: a code span stands in the Abuse section`,
      `${PAGE}:9: "route" stands in the Abuse section`,
      `${PAGE}:9: "resolve" stands in the Abuse section`,
    ]);
  });

  it('planted fault: a risk the page was asked to answer that is left out, a row with an empty cell, a page with no such section fail', () => {
    expect(abuseFaults(classOnly.replace('A hijacked agent uses a grant it does hold.', 'An agent is misled.'))).toEqual([
      `${PAGE}: the Abuse table has no row for a hijacked agent that uses a grant it does hold`,
    ]);
    expect(abuseFaults(classOnly.replace('| The grant line is shorter than the paste. |', '| |'))).toEqual([
      `${PAGE}:10: a row of the Abuse table does not hold a rule, a risk and what stops it`,
    ]);
    expect(abuseFaults('## 9. Build order\n\nNo such section.')).toEqual([`${PAGE}: the page has no section "Abuse"`]);
    expect(abuseFaults('## 8. Abuse\n\nNo table.')).toHaveLength(1 + RISKS.length);
  });

  it('the Abuse section names each risk by its class, with no statement about what exists and no place beside it', () => {
    const faults = abuseFaults(markdown);
    expect(faults, faults.join('\n')).toEqual([]);
  });
});
