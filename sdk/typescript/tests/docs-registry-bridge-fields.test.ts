import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The server's Registry bridge sends data out of a deployment for an
 * organization that said yes. The fields it sends and the fields the server
 * features page names are the same set, so an operator who reads the page
 * before saying yes reads all of it.
 *
 * Read, at test time and without changing them:
 *   - apps/backend/internal/domain/registry_contribution.go: the struct
 *     ContributionBatch, which is the body of the bridge's request, and the
 *     structs its fields hold;
 *   - apps/backend/internal/application/registry_bridge_service.go: only that
 *     ContributionBatch is still what the bridge sends;
 *   - docs/server-features.md: the section under the heading
 *     "## Registry bridge".
 *
 * A field is written as its path in the JSON body, `events[].package.name`.
 * The bridge's fields come from the `json` tags of the structs. The section's
 * fields are the first cells of the table whose first column is "Field".
 *
 * Judged: each field the bridge sends has a row, each row is a field the
 * bridge sends, and each other name the section writes as code in the form of
 * a field is one too, or is listed in OTHER_NAMES. A struct line the reader
 * does not understand fails the test instead of being passed over.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PAYLOAD = 'apps/backend/internal/domain/registry_contribution.go';
const SERVICE = 'apps/backend/internal/application/registry_bridge_service.go';
const PAGE = 'docs/server-features.md';
const HEADING = '## Registry bridge';
const ROOT_STRUCT = 'ContributionBatch';

/** Names the section writes as code that are not fields of the batch: where two of its values come from. */
const OTHER_NAMES: readonly string[] = ['packageEcosystem', 'packageName'];

const read = (file: string) => readFileSync(join(REPO_ROOT, file), 'utf8');

const withoutComments = (go: string) => go.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '');

/** The JSON paths a value of the struct `name` marshals to, read from Go source. */
function jsonPaths(go: string, name: string, prefix = ''): string[] {
  const body = new RegExp(`^type ${name} struct \\{\\n([\\s\\S]*?)^\\}`, 'm').exec(withoutComments(go))?.[1];
  if (body === undefined) throw new Error(`no struct ${name} in ${PAYLOAD}`);
  return body.split('\n').map((line) => line.trim()).filter(Boolean).flatMap((line) => {
    const field = /^[A-Z]\w*\s+(\[\])?\*?(\w+)\s+`json:"(\w+)(?:,omitempty)?"`$/.exec(line);
    if (!field) throw new Error(`cannot read this field of ${name}: ${line}`);
    const [, list = '', type, key] = field;
    const path = `${prefix}${key}`;
    // An exported type is a struct of this file; string, int and float64 hold no fields.
    return /^[A-Z]/.test(type) ? [path, ...jsonPaths(go, type, `${path}${list}.`)] : [path];
  });
}

/** The text under HEADING, up to the next heading of its level or above. */
function sectionOf(page: string): string {
  const lines = page.split('\n');
  const starts = lines.flatMap((line, i) => (line.trim() === HEADING ? [i] : []));
  if (starts.length !== 1) throw new Error(`${PAGE} has ${starts.length} headings "${HEADING}", not one`);
  const rest = lines.slice(starts[0] + 1);
  const end = rest.findIndex((line) => /^##? /.test(line));
  return rest.slice(0, end === -1 ? undefined : end).join('\n');
}

/** The first cell of each row of the section's "Field" table. */
function namedFields(section: string): string[] {
  const lines = section.split('\n');
  const header = lines.findIndex((line) => /^\| Field \|/.test(line));
  if (header === -1) throw new Error(`no table with a "Field" column under "${HEADING}"`);
  const rows = lines.slice(header + 2);
  const end = rows.findIndex((line) => !line.startsWith('|'));
  return rows.slice(0, end === -1 ? undefined : end).map((row) => {
    const cell = /^\| `([^`]+)` \|/.exec(row);
    if (!cell) throw new Error(`the first cell of this row is not a field: ${row}`);
    return cell[1];
  });
}

/** Each code span of the section that has the form of a field: `passed`, `events[].tool`. */
function fieldLikeSpans(section: string): string[] {
  return [...section.matchAll(/`([^`\n]+)`/g)].map((m) => m[1]).filter((s) => /^[a-z]\w*(\[\])?(\.[a-z]\w*(\[\])?)*$/.test(s));
}

/** What the section and the payload disagree on, one line each. */
function disagreements(go: string, page: string): string[] {
  const sent = jsonPaths(go, ROOT_STRUCT);
  const section = sectionOf(page);
  const named = namedFields(section);
  const known = new Set([...sent, ...sent.map((p) => `${p}[]`), ...sent.map((p) => p.split('.').pop()!), ...OTHER_NAMES]);
  return [
    ...sent.filter((p) => !named.includes(p)).map((p) => `sent and not named: ${p}`),
    ...named.filter((p) => !sent.includes(p)).map((p) => `named and not sent: ${p}`),
    ...named.filter((p, i) => named.indexOf(p) !== i).map((p) => `named twice: ${p}`),
    ...fieldLikeSpans(section).filter((s) => !known.has(s) && !named.includes(s)).map((s) => `named and not sent: ${s}`),
  ];
}

describe('the Registry bridge section of the server features page', () => {
  it('names every field the bridge sends and no other', () => {
    expect(disagreements(read(PAYLOAD), read(PAGE))).toEqual([]);
  });

  it('is compared with the struct the bridge marshals and posts', () => {
    const service = withoutComments(read(SERVICE));
    expect(service).toMatch(/batch := domain\.ContributionBatch\{/);
    expect(service).toMatch(/pushBatch\(ctx context\.Context, batch \*domain\.ContributionBatch\)/);
    expect(service.match(/json\.Marshal\([^)]*\)/g)).toEqual(['json.Marshal(batch)']);
  });

  it('gives the call that says yes and the call that withdraws', () => {
    const section = sectionOf(read(PAGE));
    expect(section).toContain('`PUT /api/v1/admin/registry-contribution` with `{"enabled": true}`');
    expect(section).toContain('`{"enabled": false}`');
  });

  it('writes each name of OTHER_NAMES, and none is a field', () => {
    const spans = fieldLikeSpans(sectionOf(read(PAGE)));
    const sent = jsonPaths(read(PAYLOAD), ROOT_STRUCT).map((p) => p.split('.').pop());
    expect(OTHER_NAMES.filter((n) => !spans.includes(n) || sent.includes(n))).toEqual([]);
  });
});

describe('a planted difference', () => {
  const go = read(PAYLOAD);
  const page = read(PAGE);
  const plant = (text: string, from: string, to: string) => {
    expect(text.split(from), from).toHaveLength(2);
    return text.replace(from, () => to);
  };

  it('is found when the bridge sends a field the section does not name', () => {
    const top = plant(go, 'type ContributionBatch struct {\n', 'type ContributionBatch struct {\n\tOrgName string `json:"orgName"`\n');
    expect(disagreements(top, page)).toEqual(['sent and not named: orgName']);
    const nested = plant(go, 'type PackageRef struct {\n', 'type PackageRef struct {\n\tURL string `json:"url,omitempty"`\n');
    expect(disagreements(nested, page)).toEqual(['sent and not named: events[].package.url']);
  });

  it('is found when the section names a field the bridge does not send', () => {
    const row = '| `submittedAt` |';
    expect(disagreements(go, plant(page, row, `| \`agentName\` | A name | The agent |\n${row}`))).toContain(
      'named and not sent: agentName',
    );
    const prose = plant(page, '**What it never sends.**', 'It also sends `agentName`.\n\n**What it never sends.**');
    expect(disagreements(go, prose)).toEqual(['named and not sent: agentName']);
  });

  it('is found when a row of the table is gone', () => {
    const without = page.split('\n').filter((line) => !line.startsWith('| `events[].scanSummary.score` |')).join('\n');
    expect(disagreements(go, without)).toEqual(['sent and not named: events[].scanSummary.score']);
  });

  it('is not passed over when a struct line cannot be read', () => {
    const embedded = plant(go, 'type PackageRef struct {\n', 'type PackageRef struct {\n\tAgent\n');
    expect(() => disagreements(embedded, page)).toThrow('cannot read this field of PackageRef: Agent');
  });
});
