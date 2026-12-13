import { describe, it, expect } from 'vitest';
import { execFileSync, spawnSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every Python code block in the Markdown at the repository's root (all but
 * README.md) and in the Markdown under tests/ and apps/ is well-formed Python:
 * compiled, never run.
 *
 * tests/docs-python-syntax.test.ts does this for README.md and docs/, and
 * tests/outer-markdown-python.test.ts for the examples, SDK and infrastructure
 * Markdown. This test carries the latter's rules to the pages a contributor or
 * an operator copies from next: CONTRIBUTING.md, SECURITY.md,
 * llm-instructions.md, tests/README.md and the Markdown under apps/. None of
 * those tests exports a helper (and importing a test file would run its tests
 * a second time), so their rules are repeated here as they stand:
 *
 * - Pages (from tests/docs-root-tests-apps-shell-syntax.test.ts and
 *   tests/docs-root-tests-apps-json-blocks.test.ts): the tracked Markdown at
 *   the root other than README.md and under tests/ and apps/, node_modules and
 *   build output left out. If no page is found, the test fails.
 * - Blocks (from tests/outer-markdown-python.test.ts): fenced code blocks
 *   (``` or ~~~) opened with at most three spaces of indent, closed by a fence
 *   of the same character and at least the same length, tagged python or py.
 *   One addition, the CommonMark rule for an indented fence: when the opening
 *   fence stands indented (a block inside a list item), up to that many
 *   leading spaces are removed from each line of the block, so the block is
 *   compiled as it renders and as a reader copies it.
 * - Interpreter sessions (from the same test): a block whose first non-blank
 *   line starts with `>>>` is a session. Its `>>> ` and `... ` prompts are
 *   removed and every other line (the printed output) is dropped before it is
 *   compiled. A `>>>` line inside ordinary code (a doctest) is left as it is.
 * - Compiling (from the same test): all blocks go, as one JSON array on
 *   standard input, to a single `python3 -I -S` process (isolated mode, no
 *   site module, so no .pth file or user site runs) whose fixed program calls
 *   the built-in compile() on each with the flag that allows top-level await.
 *   compile() only parses and builds a code object: no block is imported,
 *   evaluated or executed, no block text is ever placed on a command line,
 *   and nothing is written to disk. If python3 cannot be started, the test
 *   fails; it never skips.
 *
 * KNOWN_GAPS lists the blocks that did not compile when this test was added,
 * by file and the block's position (its number among the Python blocks of
 * that file, and its first non-blank line, both matched), with Python's
 * message as a short reason (for the reader; not matched, since Python
 * versions word messages differently). An unlisted failure fails, and so does
 * a listed block that compiles now or is gone, so the list only shrinks. Set
 * ROOT_PYTHON_PRINT=1 to print every failing block. No page is changed.
 */

interface Gap {
  file: string;
  /** The block's number (1-based) among the Python blocks of the file. */
  block: number;
  /** First non-blank line of the block's text, trimmed. */
  firstLine: string;
  /** Python's message, as compile() raised it (line numbers within the block). */
  reason: string;
}

/**
 * The Python blocks to mend. Remove an entry when its block is mended or
 * retagged. When this test was added, all four Python blocks it reads (in
 * SECURITY.md, llm-instructions.md and tests/README.md) compiled, so none is
 * listed.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const TAGS = new Set(['python', 'py']);
/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

interface Block {
  file: string;
  /** Line (1-based) the block's opening fence stands on; for the report only. */
  line: number;
  /** The block's number (1-based) among the Python blocks of the file. */
  ordinal: number;
  text: string;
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

/** The fenced code blocks of `markdown` tagged python or py, each with its fence's indent removed from its lines. */
function pythonBlocks(file: string, markdown: string): Block[] {
  const blocks: Block[] = [];
  const lines = markdown.split(/\r?\n/);
  let i = 0;
  while (i < lines.length) {
    const open = /^( {0,3})(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(lines[i]);
    if (!open) {
      i++;
      continue;
    }
    const indent = open[1].length;
    const fence = open[2];
    const tag = open[3].toLowerCase();
    const start = i;
    const body: string[] = [];
    i++;
    while (i < lines.length) {
      const close = /^ {0,3}(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) break;
      // CommonMark: up to the opening fence's indent is removed from each content line.
      const lead = /^ */.exec(lines[i])![0].length;
      body.push(lines[i].slice(Math.min(lead, indent)));
      i++;
    }
    i++;
    if (TAGS.has(tag)) blocks.push({ file, line: start + 1, ordinal: blocks.length + 1, text: body.join('\n') });
  }
  return blocks;
}

function firstLine(text: string): string {
  return (text.split('\n').find((l) => l.trim() !== '') ?? '').trim();
}

/** The source to compile: a block as written, or an interpreter session with prompts removed and output dropped. */
function source(text: string): string {
  // Only a block that opens with a prompt is a session: `>>>` lines in a docstring of ordinary code stay as they are.
  if (!/^>>>( |$)/.test(firstLine(text))) return text;
  const code: string[] = [];
  for (const l of text.split('\n')) {
    const m = /^\s*(>>>|\.\.\.)( |$)(.*)$/.exec(l);
    if (m) code.push(m[3]);
  }
  return code.join('\n');
}

/**
 * The fixed program python3 runs. It reads the sources as data from standard
 * input and only compiles them; the code objects are discarded, never run.
 */
const COMPILER = `
import ast, json, sys, warnings
warnings.simplefilter("ignore")
out = []
for src in json.load(sys.stdin):
    try:
        compile(src, "<block>", "exec", flags=ast.PyCF_ALLOW_TOP_LEVEL_AWAIT, dont_inherit=True)
        out.append(None)
    except (SyntaxError, ValueError) as e:
        line = getattr(e, "lineno", None)
        msg = getattr(e, "msg", None) or str(e)
        out.append(f"{type(e).__name__}: {msg}" + (f" (line {line})" if line else ""))
    except (RecursionError, MemoryError) as e:
        out.append(f"{type(e).__name__}: the block is too deeply nested or too large to compile")
json.dump(out, sys.stdout)
`;

/**
 * Compiles each source in one python3 process, without running any of it.
 * Returns, per source, Python's message when it does not compile, else null.
 */
function compileAll(sources: readonly string[]): (string | null)[] {
  const r = spawnSync('python3', ['-I', '-S', '-c', COMPILER], {
    input: JSON.stringify(sources),
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
    timeout: 60_000,
  });
  if (r.error) throw new Error(`python3 could not be started: ${r.error.message}`);
  if (r.status !== 0) throw new Error(`python3 exited ${r.status}: ${r.stderr}`);
  const result = JSON.parse(r.stdout) as (string | null)[];
  if (!Array.isArray(result) || result.length !== sources.length)
    throw new Error(`python3 returned ${Array.isArray(result) ? result.length : 'no'} results for ${sources.length} sources`);
  return result;
}

const key = (file: string, block: number, first: string) => `${file} :: python block ${block} :: ${first}`;

interface Failure {
  line: number;
  message: string;
}

/** The blocks that do not compile, keyed by file, position and first line. */
function failures(blocks: readonly Block[]): Map<string, Failure> {
  const results = compileAll(blocks.map((b) => source(b.text)));
  const failing = new Map<string, Failure>();
  blocks.forEach((b, i) => {
    const message = results[i];
    if (message !== null) failing.set(key(b.file, b.ordinal, firstLine(b.text)), { line: b.line, message });
  });
  return failing;
}

/** Failing blocks not listed, and listed gaps that compile now or are gone. */
function compare(failing: Map<string, Failure>, gaps: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(gaps.map((g) => key(g.file, g.block, g.firstLine)));
  const unlisted = [...failing]
    .filter(([k]) => !listed.has(k))
    .map(([k, f]) => `${k}  (fence on line ${f.line})  ${f.message}`);
  const mended = [...listed].filter((k) => !failing.has(k));
  return { unlisted, mended };
}

describe('the root, tests and apps Python block checker', () => {
  const md = (body: string, tag = 'python') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${body}\n\`\`\`\n`;

  it('reads only blocks tagged python or py, numbered within the file', () => {
    const doc =
      md('a = 1') +
      md('b = 2', 'py') +
      md('c = 3', 'Python') +
      md('echo hi', 'bash') +
      md('no tag', '') +
      '\n````markdown\n```python\nnested = 1\n```\n````\n' +
      '\n~~~python\nd = 4\n~~~\n';
    expect(pythonBlocks('made-up.md', doc).map((b) => `${b.ordinal} ${b.line} ${b.text}`)).toEqual([
      '1 5 a = 1',
      '2 12 b = 2',
      '3 19 c = 3',
      '4 43 d = 4',
    ]);
  });

  it('removes an indented fence\'s indent from its lines, as Markdown renders it', () => {
    const doc = '1. Step:\n\n   ```python\n   def f():\n       return 1\n  x = f()\n   ```\n';
    const [b] = pythonBlocks('made-up.md', doc);
    expect(b.text).toBe('def f():\n    return 1\nx = f()');
    expect(compileAll([b.text])).toEqual([null]);
  });

  it('compiles without running: a bad snippet fails, good code, top-level await and a session pass', () => {
    const [bad, good, awaited, session, doctest, indent, sideEffect] = compileAll([
      'print((1, 2)\n',
      'def f(x):\n    return x + 1\n',
      'import asyncio\nawait asyncio.sleep(0)\n',
      source('>>> x = [1,\n...      2]\n>>> x\n[1, 2]'),
      source('def f():\n    """\n    >>> f()\n    1\n    """\n    return 1\n'),
      'def f():\nreturn 1\n',
      // Were this run, python3 would exit 3 and the call would throw.
      'import sys\nsys.exit(3)\n',
    ]);
    expect(bad).toMatch(/^SyntaxError: /);
    expect(good).toBeNull();
    expect(awaited).toBeNull();
    expect(session).toBeNull();
    expect(doctest).toBeNull();
    expect(indent).toMatch(/^IndentationError: /);
    expect(sideEffect).toBeNull();
  });

  it('reports a broken block by file, position and fence line', () => {
    const { unlisted, mended } = compare(failures(pythonBlocks('made-up.md', md('ok = 1') + md('if True:\nprint(1)'))), []);
    expect(unlisted).toHaveLength(1);
    expect(unlisted[0]).toMatch(/^made-up\.md :: python block 2 :: if True: {2}\(fence on line 12\) {2}IndentationError: /);
    expect(mended).toEqual([]);
  });

  it('tolerates a listed gap, and reports a listed one that compiles and a listed one that is gone', () => {
    const blocks = pythonBlocks('made-up.md', md('def f(:') + md('fine = 1'));
    const gaps: Gap[] = [
      { file: 'made-up.md', block: 1, firstLine: 'def f(:', reason: 'SyntaxError' },
      { file: 'made-up.md', block: 2, firstLine: 'fine = 1', reason: 'SyntaxError' },
      { file: 'made-up.md', block: 3, firstLine: 'gone = 1', reason: 'SyntaxError' },
    ];
    expect(compare(failures(blocks), gaps)).toEqual({
      unlisted: [],
      mended: ['made-up.md :: python block 2 :: fine = 1', 'made-up.md :: python block 3 :: gone = 1'],
    });
  });
});

describe('Python blocks in the root, tests and apps Markdown are well-formed Python (compiled, never run)', () => {
  const files = documents();
  const blocks = files.flatMap((f) => pythonBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8')));

  it('reads the root, tests and apps Markdown and finds Python blocks', () => {
    expect(files.length).toBeGreaterThan(0);
    for (const doc of ['CONTRIBUTING.md', 'HARDENING.md', 'tests/README.md']) expect(files).toContain(doc);
    expect(files.some((f) => f.startsWith('apps/'))).toBe(true);
    expect(files).not.toContain('README.md');
    expect(files.filter((f) => LEFT_OUT_DIR.test(f) || f.split('/').includes('node_modules'))).toEqual([]);
    expect(blocks.length).toBeGreaterThan(0);
    console.log(`${files.length} Markdown files read, ${blocks.length} python blocks compiled, ${KNOWN_GAPS.length} gaps listed`);
  });

  it('the gap list names each block once, each with a reason', () => {
    const keys = KNOWN_GAPS.map((g) => key(g.file, g.block, g.firstLine));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.reason.length, key(g.file, g.block, g.firstLine)).toBeGreaterThan(0);
  });

  it('every block compiles, except the listed gaps', () => {
    const failing = failures(blocks);
    if (process.env.ROOT_PYTHON_PRINT) console.log(JSON.stringify([...failing], null, 1));
    const { unlisted, mended } = compare(failing, KNOWN_GAPS);
    const report = [
      ...unlisted.map((u) => `does not compile and is not listed: ${u}`),
      ...mended.map((m) => `listed but compiles now or is gone; remove from KNOWN_GAPS: ${m}`),
    ];
    expect({ unlisted, mended }, report.join('\n')).toEqual({ unlisted: [], mended: [] });
  });
});
