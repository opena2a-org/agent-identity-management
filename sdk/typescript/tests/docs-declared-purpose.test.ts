import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The deployment guide says how to turn on storing an access request's
 * declared purpose, that it is off by default, and what is then stored where,
 * as the backend has it.
 *
 * The stored text is whatever the agent wrote, so an operator decides from the
 * guide whether to keep it. A renamed setting or column, or a changed limit,
 * would leave that decision resting on a wrong page.
 *
 * Read from source:
 *   - apps/backend/internal/config/config.go: the setting read into
 *     StoreDeclaredPurpose, and the word that turns it on. It is read with
 *     getEnvFlag, which answers false for an unset variable.
 *   - apps/backend/internal/application/fga_engine.go: the table of the
 *     decision row, and the columns recordAttestation fills with the three
 *     values of attestedPurpose (text, reference, source).
 *   - apps/backend/internal/domain/: the limits of the text and the reference.
 * Read from docs/DEPLOYMENT.md: the section under the heading
 * "### Declared Purpose of an Access Request", up to the next heading.
 *
 *   C1  the section names the setting the server reads, and the word that
 *       turns it on;
 *   C2  it says the storing is off by default and that nothing is stored
 *       while it is off;
 *   C3  it names the row's table, and its column table lists the columns the
 *       code fills, in order and no other;
 *   C4  it states the limit of the text and of the reference;
 *   C5  the readers, run on small texts, find what they should and refuse a
 *       source they cannot read.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const read = (path: string): string => readFileSync(join(REPO_ROOT, path), 'utf-8');

const CONFIG_GO = 'apps/backend/internal/config/config.go';
const ENGINE_GO = 'apps/backend/internal/application/fga_engine.go';
const PURPOSE_GO = ['apps/backend/internal/domain/access_purpose.go', 'apps/backend/internal/domain/declared_purpose.go'];
const GUIDE = 'docs/DEPLOYMENT.md';
const HEADING = '### Declared Purpose of an Access Request';

const withoutComments = (go: string): string => go.replace(/^\s*\/\/.*$/gm, '');

/** The variable read into StoreDeclaredPurpose, and the value that turns it on. */
function setting(config: string): { name: string; on: string } {
  const found = /\bStoreDeclaredPurpose:\s*getEnvFlag\("([^"]+)",\s*"([^"]+)"\)/.exec(withoutComments(config));
  if (!found) throw new Error('no setting read into StoreDeclaredPurpose with getEnvFlag found');
  return { name: found[1], on: found[2] };
}

/** `text` split at the commas outside parentheses, without empty parts. */
function topLevelParts(text: string): string[] {
  const parts = [''];
  let depth = 0;
  for (const c of text) {
    if (c === '(') depth++;
    if (c === ')') depth--;
    if (c === ',' && depth === 0) parts.push('');
    else parts[parts.length - 1] += c;
  }
  return parts.map((part) => part.trim()).filter((part) => part !== '');
}

/** The decision row's table, and the columns that take the values of attestedPurpose, in its order. */
function storedIn(engine: string): { table: string; columns: string[] } {
  const code = withoutComments(engine);
  const values = /^\s*(\w+(?:, \w+)*) := e\.attestedPurpose\(req\)$/m.exec(code);
  if (!values) throw new Error('no values taken from attestedPurpose found');
  const insert = /`INSERT INTO (\w+) \(([^)]*)\)[^`]*`,([\s\S]*?)\n\s*\)\.Scan\(/.exec(code.slice(values.index));
  if (!insert) throw new Error('no INSERT after the values of attestedPurpose found');
  const columns = topLevelParts(insert[2]);
  const args = topLevelParts(insert[3]);
  if (columns.length !== args.length) throw new Error(`${columns.length} columns and ${args.length} values`);
  return {
    table: insert[1],
    columns: values[1].split(', ').map((value) => {
      const at = args.indexOf(value);
      if (at === -1) throw new Error(`${value} is not a value of the INSERT`);
      return columns[at];
    }),
  };
}

/** The number a Go constant holds, through constants that name another. */
function constant(source: string, name: string): number {
  const found = new RegExp(`^const ${name} = (\\w+)$`, 'm').exec(source);
  if (!found) throw new Error(`no constant ${name} found`);
  return /^\d+$/.test(found[1]) ? Number(found[1]) : constant(source, found[1]);
}

/** The text between `heading` and the next heading. */
function sectionOf(markdown: string, heading: string): string {
  const lines = markdown.split(/\r?\n/);
  const start = lines.indexOf(heading);
  if (start === -1) throw new Error(`no "${heading}" heading`);
  const length = lines.slice(start + 1).findIndex((line) => /^#+ /.test(line));
  return lines.slice(start + 1, length === -1 ? lines.length : start + 1 + length).join('\n');
}

/** The body rows, as cells, of the section's one table whose first header cell is `header`. */
function tableRows(section: string, header: string): string[][] {
  const lines = section.split('\n');
  const heads = lines.flatMap((line, index) => (line.startsWith(`| ${header} |`) ? [index] : []));
  if (heads.length !== 1) throw new Error(`expected one table headed "${header}", found ${heads.length}`);
  const body = lines.slice(heads[0] + 2);
  const length = body.findIndex((line) => !line.startsWith('|'));
  return body.slice(0, length === -1 ? body.length : length).map((line) =>
    line
      .replace(/^\||\|\s*$/g, '')
      .split('|')
      .map((cell) => cell.trim()),
  );
}

describe('the deployment guide and the declared purpose of an access request', () => {
  const section = (): string => sectionOf(read(GUIDE), HEADING);

  it('C1: the section names the setting the server reads', () => {
    const { name, on } = setting(read(CONFIG_GO));
    const rows = tableRows(section(), 'Setting');
    expect(rows.map((row) => row[0]), `${GUIDE}: the setting ${CONFIG_GO} reads`).toEqual([`\`${name}\``]);
    expect(rows[0][2], `${GUIDE}: the value that turns it on`).toContain(`Exactly \`${on}\` turns the storing on`);
  });

  it('C2: the section says the storing is off by default, and that nothing is stored while it is off', () => {
    const text = section();
    expect(text).toContain('This is off by default.');
    expect(tableRows(text, 'Setting')[0][1]).toBe('`false`');
    expect(text).toMatch(/\*\*While it is off\.\*\*[^\n]* Nothing of it is stored/);
  });

  it('C3: the section names the table and the columns the purpose is stored in', () => {
    const { table, columns } = storedIn(read(ENGINE_GO));
    const text = section();
    expect(text, `${GUIDE}: the table ${ENGINE_GO} writes`).toContain(`\`${table}\` table`);
    expect(
      tableRows(text, 'Column').map((row) => row[0]),
      `${GUIDE}: the columns ${ENGINE_GO} fills`,
    ).toEqual(columns.map((column) => `\`${column}\``));
  });

  it('C4: the section states the limits the server puts on the text and the reference', () => {
    const go = PURPOSE_GO.map(read).join('\n');
    const limits = tableRows(section(), 'Column').map((row) => row[2]);
    expect(limits.slice(0, 2)).toEqual([
      `${constant(go, 'MaxAccessPurposeLength')} characters`,
      `${constant(go, 'MaxAccessPurposeRefLength')} characters`,
    ]);
  });

  it('C5: the readers find what they should and refuse a source they cannot read', () => {
    const config = '\t// StoreDeclaredPurpose: getEnvFlag("OLD", "true"),\n\tStoreDeclaredPurpose: getEnvFlag("NEW", "yes"),';
    expect(setting(config)).toEqual({ name: 'NEW', on: 'yes' });
    expect(() => setting('StoreDeclaredPurpose: true,')).toThrow(/StoreDeclaredPurpose/);

    const engine = [
      '\ttext, source := e.attestedPurpose(req)',
      '\terr := e.db.QueryRowContext(ctx,',
      '\t\t`INSERT INTO rows (id, names, why,',
      '\t\t                   origin)',
      '\t\t VALUES ($1, $2, $3, $4)`,',
      '\t\treq.ID, pq.Array(list(req.A, req.B)),',
      '\t\ttext, source,',
      '\t).Scan(&id)',
    ].join('\n');
    expect(storedIn(engine)).toEqual({ table: 'rows', columns: ['why', 'origin'] });
    expect(() => storedIn(engine.replace('\t\ttext, source,', '\t\ttext, other,'))).toThrow(/source is not a value/);
    expect(() => storedIn(engine.replace('why,', ''))).toThrow(/3 columns and 4 values/);
    expect(() => storedIn('package application')).toThrow(/attestedPurpose/);

    expect(constant('const A = B\nconst B = 12', 'A')).toBe(12);
    expect(() => constant('const A = B', 'A')).toThrow(/no constant B/);

    const guide = '### One\n| Column | Limit |\n|---|---|\n| `a` | 1 |\n| `b` | 2 |\n\nText.\n### Two\nOutside.';
    const one = sectionOf(guide, '### One');
    expect(one).not.toContain('Outside');
    expect(tableRows(one, 'Column')).toEqual([['`a`', '1'], ['`b`', '2']]);
    expect(() => tableRows(one, 'Setting')).toThrow(/found 0/);
    expect(() => sectionOf(guide, '### Three')).toThrow(/no "### Three" heading/);
  });
});
