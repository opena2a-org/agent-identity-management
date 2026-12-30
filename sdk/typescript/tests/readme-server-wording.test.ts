import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';
import ts from 'typescript';

/**
 * What the prose of the README's Quick start says the server and the dashboard
 * do is what their sources have.
 *
 * tests/docs-captured-output.test.ts holds the output in
 * docs/captures/quick-start.txt. The sentences around that output state more:
 * a default mode, an alert's title, a refusal, two policy names, a default
 * interval, a route and a dashboard label. Each is a row of ROWS, with the
 * README's words and the source files that prove them.
 *
 * For each row:
 *   1. the section under "## Quick start" still has the row's words;
 *   2. `read` takes, from the row's files only, the value at the place that
 *      decides it (the branch, the declaration, the registration), and that
 *      value is `wanted`. Comments are removed before anything is read, and no
 *      row names a test file. When the place itself is gone, `read` gives a
 *      text starting with "nothing:", which is no row's value.
 *
 * KNOWN_GAPS lists the rows whose value is another one today, with that value.
 * A gap not listed fails, a listed gap that has closed fails, and so does a
 * listed gap whose value has changed since, so the list is always the true one.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

/** Gives a source file's text, from the repository's root, without its comments. */
type Source = (file: string) => string;

interface Row {
  id: string;
  /** The README's own words, in its Quick start section. */
  quote: string;
  /** The sources that prove them. */
  files: readonly string[];
  /** The value the README's words state. */
  wanted: string;
  /** The value the sources have. */
  read: (source: Source, files: readonly string[]) => string;
}

interface Gap {
  id: string;
  /** What `read` gives for the row today. */
  has: string;
  /** One sentence: what the source has instead of the README's words. */
  reason: string;
}

// ---------------------------------------------------------------- reading

/** Go, or SQL, without its comments; string literals are kept as they are. */
function withoutComments(file: string, text: string): string {
  const pattern = file.endsWith('.sql')
    ? /'(?:[^']|'')*'|--[^\n]*|\/\*[\s\S]*?\*\//g
    : /"(?:\\.|[^"\\\n])*"|`[^`]*`|'(?:\\.|[^'\\\n])+'|\/\/[^\n]*|\/\*[\s\S]*?\*\//g;
  return text.replace(pattern, (m) => (/^(?:\/\/|\/\*|--)/.test(m) ? '' : m));
}

/** A .tsx file is returned whole: the one row that names one reads its syntax tree, which has no comments. */
const realSource: Source = (file) => {
  const text = readFileSync(join(REPO_ROOT, file), 'utf8');
  return file.endsWith('.tsx') ? text : withoutComments(file, text);
};

const nothing = (what: string): string => `nothing: ${what} was not found`;

/**
 * The lines from the one that starts with `opening`, after its indentation, to
 * the line that closes it: gofmt puts that brace at the same indentation.
 */
function block(text: string, opening: string): string {
  const lines = text.split('\n');
  const start = lines.findIndex((l) => l.trimStart().startsWith(opening));
  if (start < 0) return '';
  const indent = /^\s*/.exec(lines[start])![0];
  const end = lines.findIndex((l, i) => i > start && l.startsWith(`${indent}}`));
  return end < 0 ? '' : lines.slice(start, end + 1).join('\n');
}

/** The string a Go expression is: a literal, or a name `text` gives a literal (or a format) to. */
function goString(text: string, expression: string): string | undefined {
  const literal = /^"([^"]*)"$/.exec(expression);
  if (literal) return literal[1];
  if (!/^\w+$/.test(expression)) return undefined;
  return new RegExp(`\\b${expression}\\b[ \\w]*:?= *(?:fmt\\.Sprintf\\()?"([^"]*)"`).exec(text)?.[1];
}

/** A Go duration such as `time.Hour` or `90 * time.Minute`, in minutes. */
function goMinutes(expression: string): string | undefined {
  const m = /^(?:(\d+) *\* *)?time\.(Second|Minute|Hour)$/.exec(expression.trim());
  if (!m) return undefined;
  return `${Number(m[1] ?? 1) * { Second: 1 / 60, Minute: 1, Hour: 60 }[m[2] as 'Second' | 'Minute' | 'Hour']} minutes`;
}

/** The path of the router `name` at `at` in `text`, from the last declaration above it; `app` is the root. */
function routerPath(text: string, name: string, at: number): string | undefined {
  if (name === 'app') return '';
  const declared = [...text.slice(0, at).matchAll(new RegExp(`\\b${name} := (?:(\\w+)\\.Group\\("([^"]*)"|\\w+AgentRoutes\\((\\w+)\\))`, 'g'))].pop();
  if (!declared) return undefined;
  const parent = routerPath(text, declared[1] ?? declared[3], declared.index!);
  return parent === undefined ? undefined : parent + (declared[2] ?? '');
}

/**
 * The words the control under the heading `heading` shows: those of the
 * smallest element that has both the heading and a <Switch>.
 */
function controlWords(tsx: string, heading: string): Set<string> | undefined {
  const file = ts.createSourceFile('page.tsx', tsx, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const isSwitch = (n: ts.Node): boolean =>
    (ts.isJsxSelfClosingElement(n) || ts.isJsxOpeningElement(n)) && n.tagName.getText(file) === 'Switch';
  const some = (n: ts.Node, test: (n: ts.Node) => boolean): boolean =>
    test(n) || (ts.forEachChild(n, (c) => some(c, test) || undefined) ?? false);

  let label: ts.Node | undefined;
  some(file, (n) => {
    if (!ts.isJsxText(n) || n.text.trim() !== heading) return false;
    label = n;
    return true;
  });
  let control = label;
  while (control && !some(control, isSwitch)) control = control.parent;
  if (!control || ts.isSourceFile(control)) return undefined;

  const words = new Set<string>();
  some(control, (n) => {
    // The text between tags, and each side of `{on ? 'A' : 'B'}` between tags.
    if (ts.isJsxText(n)) words.add(n.text.trim());
    if (ts.isJsxExpression(n) && !ts.isJsxAttribute(n.parent) && n.expression && ts.isConditionalExpression(n.expression)) {
      for (const side of [n.expression.whenTrue, n.expression.whenFalse]) {
        if (ts.isStringLiteral(side)) words.add(side.text);
      }
    }
    return false;
  });
  return words;
}

// ---------------------------------------------------------------- the rows

const ROWS: readonly Row[] = [
  {
    // Also held, with the documents that repeat it, by "a new organization starts in monitoring mode" in
    // apps/backend/internal/application/enforcement_mode_docs_test.go.
    // The column's default serves the inserts that name no mode (cmd/bootstrap, migration 013).
    id: 'new-organization-mode',
    quote: 'On a new organization, which starts in monitoring mode',
    files: [
      'apps/backend/migrations/054_add_enforcement_mode_to_organizations.sql',
      'apps/backend/internal/infrastructure/repository/organization_repository.go',
      'apps/backend/internal/domain/organization.go',
    ],
    wanted: 'column: monitoring, Create: monitoring',
    read: (source, [migration, repository, domain]) => {
      const column = /ALTER TABLE organizations ADD COLUMN IF NOT EXISTS enforcement_mode [^;]*DEFAULT '(\w+)'/.exec(source(migration))?.[1];
      const create = block(source(repository), 'func (r *OrganizationRepository) Create(');
      const mode = /org\.EnforcementMode = domain\.(\w+)/.exec(block(create, 'if org.EnforcementMode == ""'))?.[1];
      const value = mode && goString(source(domain), mode);
      return column && value ? `column: ${column}, Create: ${value}` : nothing('the default mode of a new organization');
    },
  },
  {
    // tests/docs-server-messages.test.ts holds that the backend has this text somewhere, and
    // agent_service_pending_enforcement_test.go (apps/backend/internal/application) that the title
    // starts with it. This row reads the whole title.
    id: 'unverified-agent-alert-title',
    quote: 'raises an `Unverified Agent Action (Monitoring Mode)` alert',
    files: ['apps/backend/internal/application/agent_service.go'],
    wanted: 'Unverified Agent Action (Monitoring Mode)',
    read: (source, [service]) => {
      const verify = block(source(service), 'func (s *AgentService) VerifyCapability(');
      const unverified = block(verify, 'if agent.Status != domain.AgentStatusVerified');
      const title = /\bTitle: +([^\n]+),\n/.exec(block(unverified, 'alert := &domain.Alert{'))?.[1];
      const created = /\balertRepo\.Create\(alert\)/.test(unverified);
      return (created && title && goString(unverified, title)) || nothing("the unverified agent's alert in VerifyCapability");
    },
  },
  {
    // tests/docs-server-messages.test.ts holds that the backend has this text, and
    // agent_service_pending_enforcement_test.go that VerifyCapability answers with it.
    id: 'unverified-agent-refusal',
    quote: 'every call is refused with `Agent not verified - all actions denied`',
    files: ['apps/backend/internal/application/agent_decision_status.go'],
    wanted: 'Agent not verified - all actions denied',
    read: (source, [status]) => {
      const text = source(status);
      const decide = block(text, 'func (s *AgentService) decisionPermittedFor(');
      const reason = /return false, ([^,\n]+), nil/.exec(block(decide, 'if mode != domain.EnforcementModeMonitoring'))?.[1];
      return (reason && goString(text, reason)) || nothing('the refusal of a pending agent outside monitoring mode');
    },
  },
  {
    // tests/docs-server-messages.test.ts holds that the backend has both names. This row reads
    // the name given when an organization has no policy, and the one the seeded policy has.
    id: 'policy-names',
    quote: "the reason names the built-in `default_policy` instead of 'Capability Violation Detection'",
    files: [
      'apps/backend/internal/application/security_policy_service.go',
      'apps/backend/internal/infrastructure/seed/default_policies.go',
    ],
    wanted: 'built-in: default_policy, seeded: Capability Violation Detection',
    read: (source, [service, seed]) => {
      const evaluate = block(source(service), 'func (s *SecurityPolicyService) EvaluateCapabilityViolation(');
      const builtIn = /return true, true, "([^"]*)", nil/.exec(block(evaluate, 'if len(policies) == 0'))?.[1];
      const seeded = /\bName: +"([^"]*)",\s+Description: +"[^"]*",\s+PolicyType: +"capability_violation"/.exec(source(seed))?.[1];
      return builtIn && seeded ? `built-in: ${builtIn}, seeded: ${seeded}` : nothing('a capability violation policy name');
    },
  },
  {
    // apps/backend/cmd/server/trust_reevaluation_test.go runs trustReevaluationInterval with the
    // variable unset; this row reads the default that function hands on.
    id: 'trust-reevaluation-interval',
    quote: 'every hour by default by the trust re-evaluation job (`TRUST_REEVALUATION_INTERVAL`)',
    files: ['apps/backend/cmd/server/trust_reevaluation.go'],
    wanted: 'TRUST_REEVALUATION_INTERVAL: 60 minutes',
    read: (source, [job]) => {
      const text = source(job);
      const call = /backgroundJobInterval\(getenv, (\w+),\s*(\w+),/.exec(block(text, 'func trustReevaluationInterval('));
      const variable = call && goString(text, call[1]);
      const value = call && new RegExp(`\\b${call[2]} += ([^\\n]+)`).exec(text)?.[1];
      const minutes = value && goMinutes(value);
      return variable && minutes ? `${variable}: ${minutes}` : nothing('the default interval of the trust re-evaluation job');
    },
  },
  {
    // tests/docs-api-routes.test.ts holds every route the README names to the whole route table;
    // this row follows the one registration in setupRoutes.
    id: 'recalculate-route',
    quote: '`POST /api/v1/agents/:id/trust-score/recalculate`',
    files: ['apps/backend/cmd/server/main.go'],
    wanted: 'POST /api/v1/agents/:id/trust-score/recalculate',
    read: (source, [main]) => {
      const text = source(main);
      const call = /\b(\w+)\.(Get|Post|Put|Patch|Delete)\("([^"]*)",[^\n]*\bh\.Agent\.RecalculateAgentTrustScore\)/.exec(text);
      const prefix = call && routerPath(text, call[1], call.index);
      return call && typeof prefix === 'string'
        ? `${call[2].toUpperCase()} ${prefix}${call[3]}`
        : nothing('the registration of RecalculateAgentTrustScore');
    },
  },
  {
    // tests/docs-navigation-labels.test.ts holds that the web app has the names of this path;
    // this row reads the control itself.
    id: 'enforcement-mode-control',
    quote: 'Security, then Policies, Global Enforcement Mode: Strict',
    files: ['apps/web/app/dashboard/admin/security-policies/page.tsx'],
    wanted: 'Global Enforcement Mode: Strict',
    read: (source, [page]) => {
      const words = controlWords(source(page), 'Global Enforcement Mode');
      return words?.has('Strict') ? 'Global Enforcement Mode: Strict' : nothing('a Global Enforcement Mode switch that shows Strict');
    },
  },
];

const KNOWN_GAPS: readonly Gap[] = [
  {
    id: 'unverified-agent-alert-title',
    has: 'Unverified Agent Action (Monitoring Mode): %s',
    reason: "The title the backend gives the alert goes on after the README's words with a colon and the agent's display name.",
  },
];

// ---------------------------------------------------------------- judging

function quickStart(readme: string): string {
  const lines = readme.split('\n');
  const start = lines.indexOf('## Quick start');
  if (start < 0) return '';
  const end = lines.findIndex((l, i) => i > start && l.startsWith('## '));
  return lines.slice(start, end < 0 ? undefined : end).join('\n');
}

/** What is wrong with a row, or null. */
function problem(row: Row, section: string, source: Source, gaps: readonly Gap[]): string | null {
  if (!section.includes(row.quote)) {
    return `row ${row.id}: README.md's Quick start no longer says "${row.quote}"; reword the row or remove it`;
  }
  const has = row.read(source, row.files);
  const gap = gaps.find((g) => g.id === row.id);
  const where = row.files.join(', ');
  if (has === row.wanted) {
    return gap ? `row ${row.id}: the gap has closed (${where} has "${has}"); remove it from KNOWN_GAPS` : null;
  }
  if (!gap) return `row ${row.id}: the README states "${row.wanted}", but ${where} has "${has}"`;
  if (gap.has !== has) return `row ${row.id}: KNOWN_GAPS says ${where} has "${gap.has}", but it has "${has}"`;
  return null;
}

describe('what the README quick start says the server and dashboard do', () => {
  const section = quickStart(readFileSync(join(REPO_ROOT, 'README.md'), 'utf8'));

  it.each(ROWS.map((row) => [row.id, row] as const))('%s is what the source has, or a listed gap', (_id, row) => {
    const found = problem(row, section, realSource, KNOWN_GAPS);
    expect(found, found ?? '').toBeNull();
  });

  it('names each row once, with sources that are not tests, and each gap by a row', () => {
    const ids = ROWS.map((r) => r.id);
    expect(ids).toHaveLength(7);
    expect(new Set(ids).size).toBe(ids.length);
    for (const file of ROWS.flatMap((r) => r.files)) {
      expect(file).toMatch(/^apps\/(?:backend|web)\//);
      expect(file).not.toMatch(/_test\.go$|\.(?:test|spec)\.tsx?$|\/(?:tests?|__tests__|testdata)\//);
    }
    expect(new Set(KNOWN_GAPS.map((g) => g.id)).size).toBe(KNOWN_GAPS.length);
    for (const gap of KNOWN_GAPS) {
      expect(ids, 'a gap names a row').toContain(gap.id);
      expect(gap.reason, `${gap.id}: one sentence`).toMatch(/^[A-Z][^\n]*\.$/);
    }
  });

  it('fails a row whose words left the README, a gap not listed, a closed gap and a gap that changed', () => {
    const row: Row = { id: 'r', quote: 'says A', files: ['f.go'], wanted: 'A', read: (source, [f]) => source(f) };
    const gap = (has: string): Gap[] => [{ id: 'r', has, reason: 'It has another.' }];
    expect(problem(row, 'it says A', () => 'A', [])).toBeNull();
    expect(problem(row, 'it says B', () => 'A', [])).toMatch(/^row r: .*reword the row or remove it$/);
    expect(problem(row, 'it says A', () => 'B', [])).toMatch(/^row r: the README states "A"/);
    expect(problem(row, 'it says A', () => 'B', gap('B'))).toBeNull();
    expect(problem(row, 'it says A', () => 'A', gap('B'))).toMatch(/the gap has closed/);
    expect(problem(row, 'it says A', () => 'C', gap('B'))).toMatch(/KNOWN_GAPS says/);
  });

  it('reads no proof out of a comment', () => {
    expect(withoutComments('x.go', 'a := "http://x" // "b"\n/* "c" */d')).toBe('a := "http://x" \nd');
    expect(withoutComments('x.sql', "DEFAULT '--a' -- DEFAULT 'b'")).toBe("DEFAULT '--a' ");
    const page = (shown: string) => `const p = <div><h3>Mode</h3>${shown}<Switch checked={on} /></div>;`;
    expect(controlWords(page("{on ? 'Strict' : 'Monitoring'}"), 'Mode')?.has('Strict')).toBe(true);
    expect(controlWords(page("{/* on ? 'Strict' : 'Monitoring' */}"), 'Mode')?.has('Strict')).toBe(false);
    expect(controlWords('const p = <div>{/* <h3>Mode</h3> */}<Switch /></div>;', 'Mode')).toBeUndefined();
  });
});
