import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The server features page tells a person who is about to delete an agent what
 * the deletion removes and that the agent's audit rows stay. What it says is
 * what the backend's own test of the deletion holds.
 *
 * Read, at test time and without changing them:
 *   - apps/backend/internal/sqlnamecheck/agent_delete_audit_rows_test.go: the
 *     lists agentDeleteForeignKeys, whose ruleCascade entries are the tables
 *     whose rows go with the agent and whose ruleSetNull entries are the tables
 *     whose rows stay, and agentDeleteThrough, the tables whose rows go through
 *     another table. That test holds both lists to the migrations;
 *   - docs/server-features.md: the section under HEADING.
 *
 * Judged: the section says the audit rows stay; each table whose rows go is in
 * one row of the section's table, under the words REMOVED gives it; each row
 * is about tables whose rows go; and outside the table no sentence speaks of a
 * removal but those of REMOVAL_SENTENCES. A line of a list or of the table that
 * the reader does not understand fails the test instead of being passed over,
 * and so does a list with nothing in it.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const SOURCE = 'apps/backend/internal/sqlnamecheck/agent_delete_audit_rows_test.go';
const PAGE = 'docs/server-features.md';
const HEADING = '## What deleting an agent removes and what it keeps';
const TABLE_HEADER = '| Removed with the agent | What it is | Database table |';

/** The sentence that says the audit rows stay. */
const AUDIT_ROWS_STAY = "The agent's audit rows stay after the agent is deleted.";

/** The words the page uses for each kind of record that goes, with its tables. */
const REMOVED: Readonly<Record<string, readonly string[]>> = {
  'API keys': ['api_keys'],
  'Secret namespaces': ['secret_namespaces'],
  'Stored credentials': ['secret_credentials'],
  'Secrets access log': ['secret_audit_log'],
  'Secret backend settings': ['secret_backend_configs'],
  Capabilities: ['agent_capabilities'],
  'Capability requests': ['capability_requests'],
  'Capability violations': ['capability_violations'],
  'Capability reports': ['agent_capability_reports'],
  'Authorization policies': ['fga_policies'],
  'Security context': ['agent_security_contexts'],
  'Tool call history': ['tool_call_history'],
  'Privileged access approvals': ['pending_approvals'],
  'Certification decisions': ['certification_decisions'],
  'Trust score and its history': ['trust_scores', 'trust_score_history'],
  'User feedback': ['user_feedback', 'agent_user_feedback'],
  'Execution isolation reports': ['isolation_attestations'],
  'NanoMind evaluations': ['nanomind_tme_evaluations'],
  'Compliance events': ['agent_compliance_events'],
  'Health checks': ['agent_health_checks'],
  'Recorded actions': ['agent_actions'],
  'Activity metrics': ['agent_activity_metrics'],
  'Behavior baselines': ['agent_behavior_baselines', 'agent_behavioral_baselines'],
  'Behavior anomalies': ['behavioral_anomalies'],
  'Data transfers': ['data_transfers', 'data_transfer_aggregates'],
  'MCP server connections': ['agent_mcp_connections'],
  'MCP server detections': ['detections', 'agent_mcp_detections'],
  'MCP server attestations': ['mcp_attestations'],
  'Tags on the agent': ['agent_tags'],
  'A2A agent card': ['a2a_agent_cards'],
  'A2A skills': ['a2a_skills'],
  'A2A tasks': ['a2a_tasks'],
  'A2A messages': ['a2a_messages'],
  'A2A consent records': ['a2a_consent_records'],
  'A2A delegations': ['a2a_delegation'],
  'A2A dependencies': ['a2a_agent_dependencies'],
  'A2A attestations': ['a2a_agent_attestations'],
  'A2A trust scores': ['a2a_trust_scores', 'a2a_peer_trust'],
  'A2A task reports from other organizations': ['a2a_cross_org_task_reports'],
  'A2A revocation entry': ['a2a_revoked_agents'],
  'One-time values': ['agent_identity_challenges', 'attestation_challenges', 'agent_request_nonces', 'a2a_request_nonces'],
};

/** The words the page uses for the other records it says stay, with the table of each. */
const KEPT: Readonly<Record<string, string>> = {
  'Verification events': 'verification_events',
  'API call records': 'api_calls',
  'A2A security violations': 'a2a_security_violations',
  'A2A call chain entries': 'a2a_call_chain',
  'the MCP servers the agent registered': 'mcp_servers',
};

/** The sentences outside the table that speak of a removal. The last is about secret_audit_log, a table of the list. */
const REMOVAL_SENTENCES: readonly string[] = [
  'The agent itself is removed, and every kind of record in this table is removed with it.',
  'A record of the table that links two agents, such as an A2A task, is removed when either of them is deleted.',
  'The secrets access log is a record of its own, apart from the audit log, and is removed.',
];

const read = (file: string) => readFileSync(join(REPO_ROOT, file), 'utf8');

/** The entries of the Go list declared as `var <name> = <type>{`, one a line, without comments. */
function goList(go: string, name: string): string[] {
  const body = new RegExp(`^var ${name} = [^\\n]*\\{\\n([\\s\\S]*?)^\\}`, 'm').exec(go)?.[1];
  if (body === undefined) throw new Error(`no list ${name} in ${SOURCE}`);
  const entries = body.split('\n').map((line) => line.replace(/\/\/.*$/, '').trim()).filter(Boolean);
  if (entries.length === 0) throw new Error(`the list ${name} in ${SOURCE} reads as empty`);
  return entries;
}

/** The tables whose rows go with an agent and the tables whose rows stay with their column emptied. */
function deletionLists(go: string): { gone: string[]; kept: string[] } {
  const keys = goList(go, 'agentDeleteForeignKeys').map((entry) => {
    const key = /^\{"(\w+)", "\w+", (ruleCascade|ruleSetNull)\},$/.exec(entry);
    if (!key) throw new Error(`cannot read this entry of agentDeleteForeignKeys: ${entry}`);
    return { table: key[1], rule: key[2] };
  });
  const through = goList(go, 'agentDeleteThrough').map((entry) => {
    const table = /^"(\w+)":\s+"\w+",$/.exec(entry);
    if (!table) throw new Error(`cannot read this entry of agentDeleteThrough: ${entry}`);
    return table[1];
  });
  const of = (rule: string) => keys.filter((k) => k.rule === rule).map((k) => k.table);
  const gone = [...new Set([...of('ruleCascade'), ...through])];
  if (gone.length === 0) throw new Error(`${SOURCE} lists no table whose rows go with an agent`);
  return { gone, kept: [...new Set(of('ruleSetNull'))].filter((table) => !gone.includes(table)) };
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

/** The rows of the section's table: the words of the first cell and the tables of the last. */
function rowsOf(section: string): { words: string; tables: string[] }[] {
  const lines = section.split('\n').filter((line) => line.trimStart().startsWith('|'));
  if (lines[0] !== TABLE_HEADER) throw new Error(`the section's table does not begin with ${TABLE_HEADER}`);
  return lines.slice(2).map((line) => {
    const row = /^\| ([^|]+) \| [^|]+ \| (`\w+`(?:, `\w+`)*) \|$/.exec(line);
    if (!row) throw new Error(`cannot read this row of the section's table: ${line}`);
    return { words: row[1], tables: row[2].split(', ').map((t) => t.slice(1, -1)) };
  });
}

/** The sentences of the section outside its table, without the bold words that open a paragraph. */
function sentencesOf(section: string): string[] {
  return section
    .split('\n')
    .filter((line) => line.trim() && !line.trimStart().startsWith('|'))
    .flatMap((line) => line.replace(/^\*\*[^*]+\*\*\s*/, '').split(/(?<=[.!?])\s+/));
}

const speaksOfRemoval = (sentence: string) =>
  /\b(remov\w*|eras\w*|purg\w*|destroy\w*|lost|loses?|gone|goes|go|delet\w* (with|too|as well|along)|(also|are|is) delet\w*)\b/i.test(sentence);

/** What the section and the backend test's lists disagree on, one line each. */
function disagreements(go: string, page: string): string[] {
  const { gone, kept } = deletionLists(go);
  const section = sectionOf(page);
  const rows = rowsOf(section);
  const sentences = sentencesOf(section);
  const named = rows.flatMap((row) => row.tables);
  return [
    ...(sentences.includes(AUDIT_ROWS_STAY) ? [] : ['does not say that the audit rows stay']),
    ...(kept.includes('audit_logs') ? [] : ['the backend test no longer lists audit_logs as staying']),
    ...gone.filter((t) => !named.includes(t)).map((t) => `removed and not named: ${t}`),
    ...named.filter((t) => !gone.includes(t)).map((t) => `named and not removed: ${t}`),
    ...named.filter((t, i) => named.indexOf(t) !== i).map((t) => `named twice: ${t}`),
    ...rows
      .filter(({ words, tables }) => !Object.hasOwn(REMOVED, words) || REMOVED[words].join() !== tables.join())
      .map(({ words, tables }) => `not the words of REMOVED for ${tables.join(', ')}: ${words}`),
    ...Object.entries(KEPT).flatMap(([words, table]) => [
      ...(kept.includes(table) ? [] : [`said to stay and not listed as staying: ${table}`]),
      ...(section.includes(words) ? [] : [`stays and not named: ${words}`]),
    ]),
    ...sentences
      // "is deleted" of the agent, a user or an organization says when, not what goes.
      .filter((s) => speaksOfRemoval(s.replace(/\b(agent|organization|either of them) is deleted\b/g, '')))
      .filter((s) => !REMOVAL_SENTENCES.includes(s))
      .map((s) => `speaks of a removal outside the table: ${s}`),
  ];
}

describe('the section on deleting an agent of the server features page', () => {
  it('says the audit rows stay, and names each kind of record that is removed and no other', () => {
    expect(disagreements(read(SOURCE), read(PAGE))).toEqual([]);
  });

  it('is compared with lists that the backend test holds to the migrations', () => {
    const go = read(SOURCE);
    expect(go).toContain('func TestAgentDeleteKeepsAuditRows(t *testing.T) {');
    expect(go).toContain('holdList(t, "agentDeleteForeignKeys", ');
    expect(go).toContain('holdList(t, "agentDeleteThrough", ');
    expect(deletionLists(go).gone).toEqual(expect.arrayContaining(['api_keys', 'secret_credentials']));
  });
});

describe('a planted difference', () => {
  const go = read(SOURCE);
  const page = read(PAGE);
  const plant = (text: string, from: string, to: string) => {
    expect(text.split(from), from).toHaveLength(2);
    return text.replace(from, () => to);
  };
  const API_KEYS_ROW = '| API keys | The API keys issued for the agent | `api_keys` |\n';
  const API_KEYS_ENTRY = '\t{"api_keys", "agent_id", ruleCascade},\n';

  it('is found when the section is missing', () => {
    expect(() => disagreements(go, plant(page, HEADING, '## Deleting an agent'))).toThrow('has 0 headings');
  });

  it('is found when the section does not say the audit rows stay, or says they go', () => {
    expect(disagreements(go, plant(page, `${AUDIT_ROWS_STAY} `, ''))).toEqual(['does not say that the audit rows stay']);
    for (const claim of ['Its audit rows are removed too.', 'Its audit rows are deleted.', 'Its audit rows go with it.']) {
      expect(disagreements(go, plant(page, AUDIT_ROWS_STAY, `${AUDIT_ROWS_STAY} ${claim}`))).toEqual([
        `speaks of a removal outside the table: ${claim}`,
      ]);
    }
  });

  it('is found when an item of either list has no line in the section', () => {
    expect(disagreements(go, plant(page, API_KEYS_ROW, ''))).toEqual(['removed and not named: api_keys']);
    const key = plant(go, API_KEYS_ENTRY, `${API_KEYS_ENTRY}\t{"agent_notes", "agent_id", ruleCascade},\n`);
    expect(disagreements(key, page)).toEqual(['removed and not named: agent_notes']);
    const head = 'var agentDeleteThrough = map[string]string{\n';
    const through = plant(go, head, `${head}\t"agent_note_lines": "agent_note_lines_note_id_fkey",\n`);
    expect(disagreements(through, page)).toEqual(['removed and not named: agent_note_lines']);
  });

  it('is found when the section names as removed something the lists do not hold', () => {
    const table = plant(page, API_KEYS_ROW, `${API_KEYS_ROW}| Alerts | The alerts about the agent | \`alerts\` |\n`);
    expect(disagreements(go, table)).toEqual(['named and not removed: alerts', 'not the words of REMOVED for alerts: Alerts']);
    const words = plant(page, '| API keys |', '| API keys and alerts |');
    expect(disagreements(go, words)).toEqual(['not the words of REMOVED for api_keys: API keys and alerts']);
    expect(disagreements(plant(go, API_KEYS_ENTRY, ''), page)).toEqual(['named and not removed: api_keys']);
  });

  it('is not passed over when a list reads as empty or an entry cannot be read', () => {
    const emptied = (name: string) => go.replace(new RegExp(`^(var ${name} = [^\\n]*\\{\\n)[\\s\\S]*?^\\}`, 'm'), '$1}');
    expect(() => disagreements(emptied('agentDeleteForeignKeys'), page)).toThrow('agentDeleteForeignKeys in');
    expect(() => disagreements(emptied('agentDeleteThrough'), page)).toThrow('agentDeleteThrough in');
    const other = plant(go, API_KEYS_ENTRY, '\tkeyOf("api_keys"),\n');
    expect(() => disagreements(other, page)).toThrow('cannot read this entry of agentDeleteForeignKeys: keyOf("api_keys"),');
  });
});
