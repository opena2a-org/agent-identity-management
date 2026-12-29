import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The deployment guide lists the attributes of the tool call decision event as
 * the backend's table has them, and names the setting the server reads.
 *
 * The event is off by default, so an operator learns of it, of its setting and
 * of what arrives from the guide alone. A renamed attribute or setting would
 * leave the guide describing an event nobody receives.
 *
 * Read from source:
 *   - apps/backend/internal/telemetry/tool_call_decision_names.go: the
 *     ToolCallDecisionNames table. Its struct type sorts the fields into the
 *     event's name, the attributes (under the comment "Attributes.") and the
 *     values of the decision (under "Values of Decision."); its literal gives
 *     each field's name as emitted.
 *   - apps/backend/internal/config/config.go: the setting names the server's
 *     configuration reader asks for, and the one it puts in
 *     ToolCallDecisionEvents.
 * Read from docs/DEPLOYMENT.md: the section under the heading
 * "### Tool call decision events", up to the next heading of its level or
 * above. Its attributes are the first column of the table headed "Attribute",
 * its setting the first column of the table headed "Setting".
 *
 *   C1  the attribute table lists every attribute the code has, and no other,
 *       each once and with its meaning and source filled in;
 *   C2  the section names the event and every value of the decision, and no
 *       name in the event's namespaces that the code does not have;
 *   C3  the setting is the one the server reads for the event, and every AIM_
 *       name in the section is one the configuration reader asks for;
 *   C4  the readers and comparisons, run on small texts, refuse a missing
 *       name, an extra name and a source they cannot read.
 *
 * tests/markdown-setting-defaults.test.ts holds the default the section states.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const read = (path: string): string => readFileSync(join(REPO_ROOT, path), 'utf-8');

const NAMES_GO = 'apps/backend/internal/telemetry/tool_call_decision_names.go';
const CONFIG_GO = 'apps/backend/internal/config/config.go';
const GUIDE = 'docs/DEPLOYMENT.md';
const HEADING = '### Tool call decision events';

interface EventNames {
  event: string;
  attributes: string[];
  values: string[];
}

/** The names in the Go table. Throws on a line it cannot read, so no row is passed over. */
function eventNames(source: string): EventNames {
  const table = /^var ToolCallDecisionNames = struct \{\n([\s\S]*?)^\}\{\n([\s\S]*?)^\}$/m.exec(source);
  if (!table) throw new Error('no `var ToolCallDecisionNames = struct {...}{...}` found');
  const lines = (text: string): string[] =>
    text
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line !== '');

  const groupOf = new Map<string, keyof EventNames>();
  let group: keyof EventNames = 'event';
  for (const line of lines(table[1])) {
    if (line === '// Attributes.') group = 'attributes';
    else if (line === '// Values of Decision.') group = 'values';
    if (line.startsWith('//')) continue;
    const field = /^(\w+)\s+ToolCallDecisionName\b/.exec(line);
    if (!field) throw new Error(`unreadable field in the struct type: ${line}`);
    groupOf.set(field[1], group);
  }

  const found: Record<keyof EventNames, string[]> = { event: [], attributes: [], values: [] };
  for (const line of lines(table[2])) {
    if (line.startsWith('//')) continue;
    const row = /^(\w+):\s*ToolCallDecisionName\{"([^"\\]+)",/.exec(line);
    const rowGroup = row && groupOf.get(row[1]);
    if (!row || !rowGroup) throw new Error(`unreadable row in the table: ${line}`);
    found[rowGroup].push(row[2]);
    groupOf.delete(row[1]);
  }
  if (groupOf.size > 0) throw new Error(`fields with no row: ${[...groupOf.keys()].join(', ')}`);
  if (found.event.length !== 1) throw new Error(`expected one event name, read ${found.event.length}`);
  return { event: found.event[0], attributes: found.attributes, values: found.values };
}

interface Settings {
  /** Every name the configuration reader asks the environment for. */
  read: string[];
  /** The name whose value turns the event on. */
  event: string;
}

function settings(source: string): Settings {
  const code = source.replace(/^\s*\/\/.*$/gm, '');
  const event = /\bToolCallDecisionEvents:\s*getEnvFlag\("([^"]+)"/.exec(code);
  if (!event) throw new Error('no setting read into ToolCallDecisionEvents found');
  const names = [...code.matchAll(/\b(?:getEnv\w*|getenv|lookupEnv)\("([^"]+)"/g)].map((match) => match[1]);
  return { read: [...new Set(names)], event: event[1] };
}

/** The section under `heading`, to the next heading of its level or above outside a code block. */
function sectionOf(markdown: string, heading: string): string {
  const lines = markdown.split(/\r?\n/);
  const start = lines.indexOf(heading);
  if (start === -1) throw new Error(`no "${heading}" heading`);
  const level = heading.indexOf(' ');
  let fenced = false;
  const end = lines.findIndex((line, index) => {
    if (index <= start) return false;
    if (/^\s*```/.test(line)) fenced = !fenced;
    const hashes = /^(#+) /.exec(line);
    return !fenced && hashes !== null && hashes[1].length <= level;
  });
  return lines.slice(start, end === -1 ? lines.length : end).join('\n');
}

/** The body rows, as cells, of the section's one table whose first header cell is `header`. */
function tableRows(section: string, header: string): string[][] {
  const cells = (line: string): string[] =>
    line
      .trim()
      .replace(/^\||\|$/g, '')
      .split('|')
      .map((cell) => cell.trim());
  const lines = section.split('\n');
  const heads = lines.flatMap((line, index) => (line.startsWith('|') && cells(line)[0] === header ? [index] : []));
  if (heads.length !== 1) throw new Error(`expected one table headed "${header}", found ${heads.length}`);
  const rows: string[][] = [];
  for (let i = heads[0] + 2; i < lines.length && lines[i].startsWith('|'); i++) rows.push(cells(lines[i]));
  return rows;
}

/** The name a first cell holds. Throws when it is not one code span. */
function nameIn(row: string[]): string {
  const span = /^`([^`]+)`$/.exec(row[0]);
  if (!span) throw new Error(`the first cell is not one name in code marks: ${row[0]}`);
  return span[1];
}

const codeSpans = (text: string): string[] => [...text.matchAll(/`([^`\n]+)`/g)].map((match) => match[1]);

/** Names in `listed` and `held` that the other does not have, and names listed twice. */
function differences(listed: string[], held: string[]): { missing: string[]; unknown: string[]; twice: string[] } {
  return {
    missing: held.filter((name) => !listed.includes(name)),
    unknown: listed.filter((name) => !held.includes(name)),
    twice: listed.filter((name, index) => listed.indexOf(name) !== index),
  };
}
const NO_DIFFERENCE = { missing: [], unknown: [], twice: [] };

/** Dotted names anywhere in the section, in a namespace of the event's names, that the code does not have. */
function strayNames(section: string, names: EventNames): string[] {
  const held = [names.event, ...names.attributes];
  const namespaces = new Set(held.map((name) => name.split('.')[0]));
  const dotted = section.match(/(?<![\w./-])[a-z][a-z0-9_]*(?:\.[a-z0-9_]+)+/g) ?? [];
  return dotted.filter((name) => namespaces.has(name.split('.')[0]) && !held.includes(name));
}

/** AIM_ names anywhere in the section that the configuration reader does not ask for. */
function unreadSettings(section: string, read: string[]): string[] {
  return (section.match(/\bAIM_[A-Z0-9_]+/g) ?? []).filter((name) => !read.includes(name));
}

describe('the deployment guide and the tool call decision event', () => {
  it('C1: the attribute table lists every attribute of the code and no other', () => {
    const { attributes } = eventNames(read(NAMES_GO));
    expect(attributes.length, `${NAMES_GO}: no attribute read`).toBeGreaterThan(0);
    const rows = tableRows(sectionOf(read(GUIDE), HEADING), 'Attribute');
    expect(
      differences(rows.map(nameIn), attributes),
      `${GUIDE}, "${HEADING}": the attribute table must list the attributes of ${NAMES_GO}`,
    ).toEqual(NO_DIFFERENCE);
    for (const row of rows) {
      expect(row.length, `${row[0]}: a name, its meaning and where its value comes from`).toBe(3);
      expect(row.every((cell) => cell !== ''), `${row[0]}: an empty cell`).toBe(true);
    }
  });

  it('C2: the section names the event and each value of the decision, and no name the code does not have', () => {
    const names = eventNames(read(NAMES_GO));
    const section = sectionOf(read(GUIDE), HEADING);
    expect(names.values.length, `${NAMES_GO}: no value of the decision read`).toBeGreaterThan(0);
    expect(differences([...new Set(codeSpans(section))], [names.event, ...names.values]).missing).toEqual([]);
    expect(strayNames(section, names)).toEqual([]);
  });

  it('C3: the setting is the one the server reads for the event', () => {
    const { read: readNames, event } = settings(read(CONFIG_GO));
    const section = sectionOf(read(GUIDE), HEADING);
    expect(tableRows(section, 'Setting').map(nameIn), `${GUIDE}: the setting ${CONFIG_GO} reads`).toEqual([event]);
    expect(unreadSettings(section, readNames), `names ${CONFIG_GO} does not read`).toEqual([]);
  });

  it('C4: a missing name, an extra name and an unreadable source are refused', () => {
    const go = [
      'var ToolCallDecisionNames = struct {',
      '\t// Event is the name.',
      '\tEvent ToolCallDecisionName',
      '',
      '\t// Attributes.',
      '\tRule ToolCallDecisionName // the rule',
      '\tTool ToolCallDecisionName',
      '',
      '\t// Values of Decision.',
      '\tAllow ToolCallDecisionName',
      '}{',
      '\tEvent: ToolCallDecisionName{"x.event", src, "2026-12-27", false},',
      '\tRule:  ToolCallDecisionName{"x.rule", src, "2026-12-27", false},',
      '\tTool:  ToolCallDecisionName{"y.tool", src, "2026-12-27", true},',
      '\tAllow: ToolCallDecisionName{"allow", src, "2026-12-27", false},',
      '}',
    ].join('\n');
    const names = eventNames(go);
    expect(names).toEqual({ event: 'x.event', attributes: ['x.rule', 'y.tool'], values: ['allow'] });
    expect(() => eventNames(go.replace('{"y.tool"', '{toolName'))).toThrow(/unreadable row/);
    expect(() => eventNames(go.replace(/^\tTool: .*\n/m, ''))).toThrow(/fields with no row: Tool/);
    expect(() => eventNames('package telemetry')).toThrow(/no `var/);

    const guide = [
      '### Event',
      '| Attribute | Meaning | Source |',
      '|---|---|---|',
      '| `x.rule` | a | b |',
      '| `x.old` | a | b |',
      '',
      '```bash',
      '# not a heading',
      'AIM_EVENT=true',
      '```',
      'Also `x.older`, `z.other` and x.event.',
      '## Next',
      '`x.outside`',
    ].join('\n');
    const section = sectionOf(guide, '### Event');
    expect(section).toContain('AIM_EVENT');
    expect(section).not.toContain('x.outside');
    expect(differences(tableRows(section, 'Attribute').map(nameIn), names.attributes)).toEqual({
      missing: ['y.tool'],
      unknown: ['x.old'],
      twice: [],
    });
    expect(strayNames(section, names)).toEqual(['x.old', 'x.older']);
    expect(() => sectionOf(guide, '### Gone')).toThrow(/no "### Gone" heading/);
    expect(() => tableRows(section, 'Setting')).toThrow(/found 0/);
    expect(() => nameIn(['`a` or `b`'])).toThrow(/not one name/);

    const config = [
      '\t\t// getEnv("AIM_COMMENTED", "")',
      '\t\t\tToolCallDecisionEvents: getEnvFlag("AIM_EVENTS", "true"),',
      '\t\t\tOther: getEnv("AIM_OTHER", ""),',
    ].join('\n');
    expect(settings(config)).toEqual({ read: ['AIM_EVENTS', 'AIM_OTHER'], event: 'AIM_EVENTS' });
    expect(unreadSettings(section, settings(config).read)).toEqual(['AIM_EVENT']);
    expect(() => settings('getEnv("AIM_OTHER", "")')).toThrow(/ToolCallDecisionEvents/);
  });
});
