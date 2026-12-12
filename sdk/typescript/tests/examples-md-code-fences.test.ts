import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every code fence in the Markdown under examples/, sdk/ and infrastructure/ is
 * closed and carries a known language tag.
 *
 * tests/docs-code-fences.test.ts holds this for README.md and the pages under
 * docs/. The sibling tests that read the Markdown under these three folders
 * (outer-markdown-shell, -python, -typescript, ...) pick their blocks by the
 * fence's tag, so a fence with no tag or a misspelt one is read by none of them,
 * and a fence that is never closed renders the rest of the page as code and
 * swallows every block after it.
 *
 * The files are the Markdown files git tracks under those three folders, asked
 * of `git ls-files` the same way as tests/outer-markdown-shell.test.ts, so
 * node_modules, build output and virtual environments are never read.
 *
 * The fence rule and KNOWN_TAGS are copied from tests/docs-code-fences.test.ts,
 * which exports nothing (importing a test file would run its tests a second
 * time): a fence is ``` or ~~~, three or more, at any indentation; it is closed
 * by a line of the same character at least as long, with nothing else on it, so
 * a longer fence may hold shorter ones; a backtick line whose info string holds
 * a backtick is inline code, not a fence. The tag is the first word of the info
 * string, in lower case. Unlike that test, a fence with no tag at all is a gap
 * here too, whatever its body.
 *
 * KNOWN_GAPS lists what was wrong when this test was added, by file and the
 * line the fence opens on. An unlisted gap fails, and so does a listed gap that
 * is gone, so the list only shrinks.
 */

/** Copied from tests/docs-code-fences.test.ts; keep the two in step. */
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
  /** Line (1-based) the opening fence stands on. */
  line: number;
  kind: GapKind;
  /** What is wrong, for the reader; the tag for unknown-tag (matched too). */
  detail: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  { file: "examples/README.md", line: 167, kind: "untagged", detail: "no language tag" },
  { file: "examples/a2a-multi-agent-demo/README.md", line: 61, kind: "untagged", detail: "no language tag" },
  { file: "examples/a2a-multi-agent-demo/README.md", line: 87, kind: "untagged", detail: "no language tag" },
  { file: "examples/flight-search-agent/README.md", line: 125, kind: "untagged", detail: "no language tag" },
  { file: "examples/flight-search-agent/README.md", line: 218, kind: "untagged", detail: "no language tag" },
  { file: "examples/goal-check/README.md", line: 13, kind: "untagged", detail: "no language tag" },
  { file: "examples/goal-check/README.md", line: 29, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 710, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 770, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 816, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 844, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 872, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 900, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 925, kind: "untagged", detail: "no language tag" },
  { file: "examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md", line: 950, kind: "untagged", detail: "no language tag" },
  { file: "examples/mcp-server-demo/README.md", line: 36, kind: "untagged", detail: "no language tag" },
  { file: "infrastructure/README.md", line: 7, kind: "untagged", detail: "no language tag" },
  { file: "infrastructure/README.md", line: 171, kind: "unknown-tag", detail: "env" },
  { file: "infrastructure/README.md", line: 182, kind: "unknown-tag", detail: "env" },
  { file: "sdk/python/docs/CREWAI_INTEGRATION.md", line: 299, kind: "untagged", detail: "no language tag" },
  { file: "sdk/python/docs/LANGCHAIN_INTEGRATION.md", line: 277, kind: "untagged", detail: "no language tag" },
  { file: "sdk/python/docs/MCP_INTEGRATION.md", line: 32, kind: "untagged", detail: "no language tag" },
  { file: "sdk/python/docs/VERSIONING.md", line: 11, kind: "untagged", detail: "no language tag" },
  { file: "sdk/python/docs/VERSIONING.md", line: 31, kind: "untagged", detail: "no language tag" },
  { file: "sdk/python/docs/VERSIONING.md", line: 45, kind: "untagged", detail: "no language tag" },
  { file: "sdk/python/tests/README.md", line: 32, kind: "untagged", detail: "no language tag" },
  { file: "sdk/typescript/CHANGELOG.md", line: 1343, kind: "untagged", detail: "no language tag" },
  { file: "sdk/typescript/README.md", line: 60, kind: "untagged", detail: "no language tag" },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples', 'sdk', 'infrastructure'];

interface Fence {
  file: string;
  line: number;
  tag: string;
  closed: boolean;
}

function trackedMarkdown(): string[] {
  const out = execFileSync('git', ['ls-files', '-z', '--', ...FOLDERS], {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
  });
  return out
    .split('\0')
    .filter((f) => /\.(md|markdown)$/i.test(f))
    .sort();
}

/** The fence rule of tests/docs-code-fences.test.ts (parseFences there). */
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
    let closed = false;
    i++;
    while (i < lines.length) {
      const close = /^\s*(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) {
        closed = true;
        break;
      }
      i++;
    }
    i++;
    fences.push({ file, line: start + 1, tag, closed });
  }
  return fences;
}

function gapsOf(fences: Fence[]): Gap[] {
  const gaps: Gap[] = [];
  for (const f of fences) {
    if (!f.closed) gaps.push({ file: f.file, line: f.line, kind: 'unclosed', detail: 'never closed' });
    if (f.tag === '') gaps.push({ file: f.file, line: f.line, kind: 'untagged', detail: 'no language tag' });
    else if (!KNOWN_TAGS.has(f.tag)) gaps.push({ file: f.file, line: f.line, kind: 'unknown-tag', detail: f.tag });
  }
  return gaps;
}

/** The detail is matched only for unknown-tag, where it is the tag itself. */
const key = (g: Gap) => `${g.file}:${g.line} ${g.kind}${g.kind === 'unknown-tag' ? ` "${g.detail}"` : ''}`;

describe('examples, sdk and infrastructure code fences are closed and carry a known tag', () => {
  const files = trackedMarkdown();
  const fences = files.flatMap((f) => parseFences(f, readFileSync(join(REPO_ROOT, f), 'utf8')));

  it('the walk finds Markdown files and code fences in the three folders', () => {
    expect(files.length).toBeGreaterThan(0);
    expect(fences.length).toBeGreaterThan(0);
    console.log(`markdown files: ${files.length}; fences: ${fences.length}; gaps listed: ${KNOWN_GAPS.length}`);
  });

  it('the gap list names each gap once', () => {
    const keys = KNOWN_GAPS.map(key);
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
  });

  it('every fence is closed and carries a known tag, except the listed gaps', () => {
    const found = gapsOf(fences).map(key);
    const listed = KNOWN_GAPS.map(key);
    const unlisted = found.filter((k) => !listed.includes(k));
    const gone = listed.filter((k) => !found.includes(k));
    if (process.env.EXAMPLES_FENCES_PRINT) console.log(JSON.stringify(gapsOf(fences), null, 1));
    expect(
      { unlisted, gone },
      'close or tag the fence (add a tag to KNOWN_TAGS only if it is meant); remove gone gaps from KNOWN_GAPS',
    ).toEqual({ unlisted: [], gone: [] });
  });
});

describe('the fence checker itself', () => {
  const check = (s: string) => gapsOf(parseFences('x.md', s));

  it('reports a fence that is never closed', () => {
    expect(check('# T\n\n```bash\nls\n')).toEqual([{ file: 'x.md', line: 3, kind: 'unclosed', detail: 'never closed' }]);
    // A shorter fence or one of the other character does not close it.
    expect(check('````text\nx\n```\n').map((g) => g.kind)).toEqual(['unclosed']);
    expect(check('~~~text\nx\n```\n').map((g) => g.kind)).toEqual(['unclosed']);
  });

  it('reports an unknown tag and a missing tag', () => {
    expect(check('```bsh\nls\n```\n')).toEqual([{ file: 'x.md', line: 1, kind: 'unknown-tag', detail: 'bsh' }]);
    expect(check('text\n```\nls\n```\n')).toEqual([{ file: 'x.md', line: 2, kind: 'untagged', detail: 'no language tag' }]);
  });

  it('passes closed, tagged fences: nested, indented, tilde, with an info string', () => {
    expect(check('````markdown\n```bash\nls\n```\n````\n')).toEqual([]);
    expect(check('1. Step\n\n   ```Bash title="x"\n   ls\n   ```\n')).toEqual([]);
    expect(check('~~~yaml\na: 1\n~~~\n')).toEqual([]);
    expect(check('Use ```code``` here.\n')).toEqual([]);
  });
});
