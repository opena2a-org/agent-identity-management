import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every code fence in the Markdown at the repository's root (all but
 * README.md) and in the Markdown under tests/ and apps/ is closed and carries a
 * known language tag.
 *
 * tests/docs-code-fences.test.ts holds this for README.md and docs/, and
 * tests/examples-md-code-fences.test.ts for the examples, SDK and
 * infrastructure Markdown. The sibling tests that read this set of pages
 * (root-markdown-http-routes, root-markdown-language-versions,
 * docs-root-tests-apps-shell-syntax, ...) pick their blocks by the fence's tag,
 * so a fence with no tag or a misspelt one is read by none of them, and a fence
 * that is never closed renders the rest of the page as code and swallows every
 * block after it.
 *
 * Pages: the tracked Markdown at the root other than README.md and under
 * tests/ and apps/, node_modules and build output left out, asked of
 * `git ls-files` the same way as tests/root-markdown-language-versions.test.ts
 * and tests/docs-root-tests-apps-shell-syntax.test.ts, repeated here as it
 * stands (those files export nothing, and importing a test file would run its
 * tests a second time).
 *
 * The fence rule and KNOWN_TAGS are copied from
 * tests/examples-md-code-fences.test.ts: a fence is ``` or ~~~, three or more,
 * at any indentation; it is closed by a line of the same character at least as
 * long, with nothing else on it, so a longer fence may hold shorter ones; a
 * backtick line whose info string holds a backtick is inline code, not a fence.
 * The tag is the first word of the info string, in lower case. A fence with no
 * tag at all is a gap, whatever its body.
 *
 * KNOWN_GAPS lists what was wrong when this test was added, by file, kind and
 * the first non-blank line of the block's text (trimmed), a mark that holds
 * when lines above the block move; for an unknown tag the tag is matched too.
 * Blocks that share a mark are listed once each. An unlisted gap fails, and so
 * does a listed gap that is gone, so the list only shrinks. Set
 * ROOT_FENCES_PRINT=1 to print every gap found.
 */

/** Copied from tests/examples-md-code-fences.test.ts; keep the three in step. */
const KNOWN_TAGS: ReadonlySet<string> = new Set([
  // Read by the shell tests.
  'bash',
  'sh',
  'shell',
  'zsh',
  // Read by the JSON tests.
  'json',
  'jsonc',
  // Read by the Python tests.
  'python',
  'py',
  'python3',
  'py3',
  // Read by the TypeScript / JavaScript tests.
  'typescript',
  'ts',
  'tsx',
  'javascript',
  'js',
  'mjs',
  'cjs',
  // Read by the Java tests.
  'java',
  // Used by the pages on purpose, read by no test today.
  'text',
  'yaml',
  'sql',
  'go',
  'http',
  'xml',
  'markdown',
  'conf',
  'kusto',
  'ruby',
  'dockerfile',
]);

type GapKind = 'unclosed' | 'untagged' | 'unknown-tag';

interface Gap {
  file: string;
  kind: GapKind;
  /** First non-blank line of the block's text, trimmed ('' for an empty block). */
  firstLine: string;
  /** What is wrong, for the reader; for unknown-tag it is the tag itself, and is matched. */
  detail: string;
}

/** Found when this test was added; promql and logql are query languages no docs test reads. */
const KNOWN_GAPS: readonly Gap[] = [
  { file: "CONTRIBUTING.md", kind: 'untagged', firstLine: "<type>(<scope>): <subject>", detail: "no language tag" },
  { file: "CONTRIBUTING.md", kind: 'untagged', firstLine: "feat(auth): add OAuth2 support for Microsoft", detail: "no language tag" },
  { file: "CONTRIBUTING.md", kind: 'untagged', firstLine: "Signed-off-by: Your Name <your.email@example.com>", detail: "no language tag" },
  { file: "CONTRIBUTING.md", kind: 'untagged', firstLine: "Developer Certificate of Origin", detail: "no language tag" },
  { file: "CONTRIBUTING.md", kind: 'untagged', firstLine: "agent-identity-management/", detail: "no language tag" },
  { file: "apps/backend/README.md", kind: 'untagged', firstLine: "coverage: <n>% of statements", detail: "no language tag" },
  { file: "apps/backend/README.md", kind: 'untagged', firstLine: "apps/backend/", detail: "no language tag" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'untagged', firstLine: "fga.authorize  (agent.id, agent.capability, fga.policy, fga.outcome, fga.latency_ms, fga.steps_triggered, [fga.denied_by])", detail: "no language tag" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "# Classification rate, agreement rate and skip rate across agents", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'untagged', firstLine: "s1_refusals period_s=64 total=3 signature_invalid_ed25519.typescript=1 skew_past.python=2", detail: "no language tag" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (reason, sdk) (rate(aim_s1_refusals_total[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (reason, sdk) (rate(aim_agent_request_v2_refusals_total[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum(rate(aim_agent_request_v2_refusals_total[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'untagged', firstLine: "{name=\"fga.authorize\" && .agent.id=\"<uuid>\" && .fga.outcome != \"ALLOW\"}", detail: "no language tag" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'untagged', firstLine: "{name=\"fga.authorize\" && .fga.latency_ms > 500}", detail: "no language tag" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'untagged', firstLine: "{name=\"fga.intent_check_async\"}", detail: "no language tag" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (fga_outcome) (rate(fga_decisions_total[1m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "histogram_quantile(0.99, sum by (le) (rate(fga_latency_ms_bucket[5m])))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (agent_id) (rate(fga_intent_checks_total{fga_intent_status=\"classified\"}[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (agent_id) (rate(fga_intent_checks_total{fga_intent_agreement=\"agree\"}[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (fga_risk_tier) (rate(fga_intent_checks_total{fga_intent_status=\"fail_open\"}[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (agent_id) (rate(fga_intent_skipped_total[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (fga_risk_tier) (rate(fga_intent_checks_total{fga_intent_status=\"classified\"}[5m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "agent_drift_score > 0.7", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "topk(10, max_over_time(agent_drift_score[15m]))", detail: "promql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "{service_name=\"aim-backend\"} |= \"fga.decision\" | json | fga_outcome != \"ALLOW\"", detail: "logql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "sum by (fga_denied_by) (count_over_time({service_name=\"aim-backend\"} |= \"fga.decision\" | json | fga_outcome != \"ALLOW\" [5m]))", detail: "logql" },
  { file: "apps/backend/docs/OBSERVABILITY.md", kind: 'unknown-tag', firstLine: "{service_name=\"aim-backend\", agent_id=\"<uuid>\"} |= \"fga.decision\"", detail: "logql" },
  { file: "apps/backend/internal/goalsource/file/README.md", kind: 'untagged', firstLine: "FOLDER/", detail: "no language tag" },
  { file: "tests/README.md", kind: 'untagged', firstLine: "tests/", detail: "no language tag" },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

interface Fence {
  file: string;
  /** Line (1-based) the opening fence stands on; for the report only. */
  line: number;
  tag: string;
  firstLine: string;
  closed: boolean;
}

/** The tracked Markdown files this test reads. */
function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter(
      (p) =>
        /\.(md|markdown|mdx)$/i.test(p) &&
        p !== 'README.md' &&
        (!p.includes('/') || /^(?:tests|apps)\//.test(p)) &&
        !LEFT_OUT_DIR.test(p),
    )
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

/** The fence rule of tests/examples-md-code-fences.test.ts (parseFences there), keeping the block's first line. */
function parseFences(file: string, markdown: string): Fence[] {
  const fences: Fence[] = [];
  const lines = markdown.split(/\r?\n/);
  let i = 0;
  while (i < lines.length) {
    const open = /^\s*(`{3,}|~{3,})(.*)$/.exec(lines[i]);
    // A backtick fence's info string may not hold a backtick (``` x ``` is inline code).
    if (!open || (open[1][0] === '`' && open[2].includes('`'))) {
      i++;
      continue;
    }
    const fence = open[1];
    const tag = (open[2].trim().split(/\s+/)[0] ?? '').toLowerCase();
    const start = i;
    const body: string[] = [];
    let closed = false;
    i++;
    while (i < lines.length) {
      const close = /^\s*(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) {
        closed = true;
        break;
      }
      body.push(lines[i]);
      i++;
    }
    i++;
    const firstLine = (body.find((l) => l.trim() !== '') ?? '').trim();
    fences.push({ file, line: start + 1, tag, firstLine, closed });
  }
  return fences;
}

interface FoundGap extends Gap {
  line: number;
}

function gapsOf(fences: readonly Fence[]): FoundGap[] {
  const gaps: FoundGap[] = [];
  for (const f of fences) {
    const at = { file: f.file, line: f.line, firstLine: f.firstLine };
    if (!f.closed) gaps.push({ ...at, kind: 'unclosed', detail: 'never closed' });
    if (f.tag === '') gaps.push({ ...at, kind: 'untagged', detail: 'no language tag' });
    else if (!KNOWN_TAGS.has(f.tag)) gaps.push({ ...at, kind: 'unknown-tag', detail: f.tag });
  }
  return gaps;
}

/** The detail is matched only for unknown-tag, where it is the tag itself. */
const key = (g: Gap) =>
  `${g.file} ${g.kind}${g.kind === 'unknown-tag' ? ` "${g.detail}"` : ''} :: ${g.firstLine}`;

/** Keys found and not listed, and keys listed and not found, each counted as often as it occurs. */
function compare(found: readonly Gap[], listed: readonly Gap[]): { unlisted: string[]; gone: string[] } {
  const left = (from: readonly Gap[], take: readonly Gap[]): string[] => {
    const rest = new Map<string, number>();
    for (const g of take) rest.set(key(g), (rest.get(key(g)) ?? 0) + 1);
    const out: string[] = [];
    for (const g of from) {
      const n = rest.get(key(g)) ?? 0;
      if (n > 0) rest.set(key(g), n - 1);
      else out.push(key(g));
    }
    return out;
  };
  return { unlisted: left(found, listed), gone: left(listed, found) };
}

describe('root, tests and apps code fences are closed and carry a known tag', () => {
  const files = documents();
  const fences = files.flatMap((f) => parseFences(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const found = gapsOf(fences);

  it('the walk finds Markdown files and code fences at the root and under tests/ and apps/', () => {
    expect(files.length).toBeGreaterThan(0);
    expect(files).toContain('CONTRIBUTING.md');
    expect(files).not.toContain('README.md');
    expect(files.some((f) => f.startsWith('apps/'))).toBe(true);
    expect(files.filter((f) => LEFT_OUT_DIR.test(f))).toEqual([]);
    expect(fences.length).toBeGreaterThan(0);
    console.log(`markdown files: ${files.length}; fences: ${fences.length}; gaps listed: ${KNOWN_GAPS.length}`);
  });

  it('every listed gap names a page this test reads', () => {
    expect(KNOWN_GAPS.filter((g) => !files.includes(g.file)).map(key)).toEqual([]);
  });

  it('every fence is closed and carries a known tag, except the listed gaps', () => {
    if (process.env.ROOT_FENCES_PRINT) {
      for (const g of found) {
        console.log(`  { file: ${JSON.stringify(g.file)}, kind: '${g.kind}', firstLine: ${JSON.stringify(g.firstLine)}, detail: ${JSON.stringify(g.detail)} }, // line ${g.line}`);
      }
    }
    const { unlisted, gone } = compare(found, KNOWN_GAPS);
    const where = (k: string) => {
      const g = found.find((f) => key(f) === k);
      return g ? `${k}  (fence on line ${g.line})` : k;
    };
    expect(
      { unlisted: unlisted.map(where), gone },
      'close or tag the fence (add a tag to KNOWN_TAGS only if it is meant); remove gone gaps from KNOWN_GAPS',
    ).toEqual({ unlisted: [], gone: [] });
  });
});

describe('the fence checker itself', () => {
  const check = (s: string) => gapsOf(parseFences('x.md', s));

  it('reports a fence that is never closed', () => {
    expect(check('# T\n\n```bash\nls\n')).toEqual([
      { file: 'x.md', line: 3, firstLine: 'ls', kind: 'unclosed', detail: 'never closed' },
    ]);
    // A shorter fence or one of the other character does not close it.
    expect(check('````text\nx\n```\n').map((g) => g.kind)).toEqual(['unclosed']);
    expect(check('~~~text\nx\n```\n').map((g) => g.kind)).toEqual(['unclosed']);
  });

  it('reports an unknown tag and a missing tag', () => {
    expect(check('```bsh\nls\n```\n')).toEqual([
      { file: 'x.md', line: 1, firstLine: 'ls', kind: 'unknown-tag', detail: 'bsh' },
    ]);
    expect(check('text\n```\n\nls -la\n```\n')).toEqual([
      { file: 'x.md', line: 2, firstLine: 'ls -la', kind: 'untagged', detail: 'no language tag' },
    ]);
  });

  it('passes closed, tagged fences: nested, indented, tilde, with an info string', () => {
    expect(check('````markdown\n```bash\nls\n```\n````\n')).toEqual([]);
    expect(check('1. Step\n\n   ```Bash title="x"\n   ls\n   ```\n')).toEqual([]);
    expect(check('~~~yaml\na: 1\n~~~\n')).toEqual([]);
    expect(check('Use ```code``` here.\n')).toEqual([]);
  });

  it('matches gaps by mark, not by line, and counts repeated marks', () => {
    const a = gapsOf(parseFences('x.md', '```\nls\n```\n```\nls\n```\n'));
    const moved = gapsOf(parseFences('x.md', 'new line\n\n```\nls\n```\n```\nls\n```\n'));
    expect(compare(moved, a)).toEqual({ unlisted: [], gone: [] });
    expect(compare(a, a.slice(1))).toEqual({ unlisted: ['x.md untagged :: ls'], gone: [] });
    expect(compare(a.slice(1), a)).toEqual({ unlisted: [], gone: ['x.md untagged :: ls'] });
  });
});
