import { describe, it, expect } from 'vitest';
import { execFileSync, spawnSync } from 'child_process';
import { createHash } from 'crypto';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every Python code block in the Markdown under examples/, sdk/ and
 * infrastructure/ is well-formed Python.
 *
 * tests/docs-python-syntax.test.ts does this for the root README and docs/.
 * This test carries it to the other three folders, and judges a block the
 * same way that test does, so the two agree on what well-formed means:
 *
 * - Pages: every Markdown file git tracks (or would track) under the three
 *   folders, as tests/outer-markdown-paths.test.ts reads them, so ignored
 *   node_modules, build output and virtual environments are never read; a
 *   path through node_modules, dist, build, a virtual environment or a
 *   vendored folder is also left out by name.
 * - Blocks: fenced code blocks (``` or ~~~) tagged python or py.
 * - Compiling: all blocks go, as one JSON array on standard input, to a single
 *   Python process (the repository's .venv/bin/python when it exists, else
 *   python3 on the PATH, run with -I and only the standard library) that
 *   calls compile() on each with the flag that allows top-level await. No
 *   block is imported or executed, and nothing is written anywhere. If no
 *   interpreter can be started, the test fails; it never skips.
 * - Interpreter sessions: a block whose first non-blank line starts with
 *   `>>>` is a session. Its `>>> ` and `... ` prompts are removed and every
 *   other line (the printed output) is dropped before it is compiled. A `>>>`
 *   line inside ordinary code (a doctest in a docstring) is left as it is.
 * - Ellipsis placeholders (`...` standing for elided code) are valid Python
 *   where an expression may stand, and are compiled as written; an indented
 *   fragment is compiled as written too, and fails with IndentationError.
 *
 * KNOWN_GAPS lists the blocks that did not compile when this test was added,
 * by file and the block's first non-blank line, with Python's message (the
 * message is for the reader; only file and first line are matched, since
 * Python versions word messages differently). When the first line is not
 * unique within a file, `hash` (the first 12 hex digits of the block's
 * sha256) tells the blocks apart. An unlisted failure fails, and so does a
 * listed block that compiles now or is gone, so the list only shrinks.
 */

interface Gap {
  file: string;
  /** First non-blank line of the block's text (trimmed). */
  firstLine: string;
  /** First 12 hex digits of the sha256 of the block's text, when the first line is not unique in the file. */
  hash?: string;
  /** Python's message, as compile() raised it (line numbers within the block). */
  message: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    // Python block 3: the body of a function shown without its def.
    file: 'examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md',
    firstLine: 'return AIMClient(',
    hash: 'a96375887614',
    message: "SyntaxError: 'return' outside function (line 1)",
  },
  {
    // Python block 4: the body of a function shown without its def.
    file: 'examples/langchain-crud-agent/COMPLETE_CHANGES_DOCUMENTATION.md',
    firstLine: 'return AIMClient(',
    hash: '68f84a375ac3',
    message: "SyntaxError: 'return' outside function (line 1)",
  },
  {
    // Python block 1: an except clause shown without its try.
    file: 'sdk/python/CHANGELOG.md',
    firstLine: '# before',
    message: 'SyntaxError: invalid syntax (line 2)',
  },
  {
    // Python block 9: a decorator line with no def under it.
    file: 'sdk/python/docs/CREWAI_INTEGRATION.md',
    firstLine: '# Option 1: Provide agent explicitly',
    message: 'SyntaxError: invalid syntax (line 5)',
  },
  {
    // Python block 9: a decorator line with no def under it.
    file: 'sdk/python/docs/LANGCHAIN_INTEGRATION.md',
    firstLine: '# Option 1: Provide agent explicitly',
    message: 'SyntaxError: invalid syntax (line 5)',
  },
  {
    // Python block 15: a signature written without its body.
    file: 'sdk/python/docs/MCP_INTEGRATION.md',
    firstLine: 'def register_mcp_server(',
    message: "SyntaxError: expected ':' (line 10)",
  },
  {
    // Python block 16: a return value written as a dict with `...` standing for more keys.
    file: 'sdk/python/docs/MCP_INTEGRATION.md',
    firstLine: '{',
    hash: '325c117bc7e7',
    message: "SyntaxError: ':' expected after dictionary key (line 9)",
  },
  {
    // Python block 17: a signature written without its body.
    file: 'sdk/python/docs/MCP_INTEGRATION.md',
    firstLine: 'def list_mcp_servers(',
    message: "SyntaxError: expected ':' (line 5)",
  },
  {
    // Python block 19: a signature written without its body.
    file: 'sdk/python/docs/MCP_INTEGRATION.md',
    firstLine: 'def verify_mcp_action(',
    message: "SyntaxError: expected ':' (line 9)",
  },
  {
    // Python block 21: method signatures written without their bodies.
    file: 'sdk/python/docs/MCP_INTEGRATION.md',
    firstLine: 'class MCPActionWrapper:',
    message: "SyntaxError: expected ':' (line 8)",
  },
  {
    // Python block 23: a signature written without its body.
    file: 'sdk/python/docs/MCP_INTEGRATION.md',
    firstLine: 'def use_mcp_tool(',
    message: "SyntaxError: expected ':' (line 9)",
  },
  {
    // Python block 27: `...` for elided arguments, after keyword arguments.
    file: 'sdk/python/docs/MCP_INTEGRATION.md',
    firstLine: '# Low-risk server for read operations',
    message: 'SyntaxError: positional argument follows keyword argument (line 7)',
  },
  {
    // Python block 2: a block inside a list item, read with the list's indentation.
    file: 'sdk/python/docs/VERSIONING.md',
    firstLine: 'import warnings',
    message: 'IndentationError: unexpected indent (line 1)',
  },
  {
    // Python block 5: a requirements.txt line, inside a list item.
    file: 'sdk/python/docs/VERSIONING.md',
    firstLine: '# requirements.txt',
    message: 'IndentationError: unexpected indent (line 2)',
  },
  {
    // Python block 6: a block inside a list item, read with the list's indentation.
    file: 'sdk/python/docs/VERSIONING.md',
    firstLine: 'if version.parse(aim_sdk.__version__) >= version.parse("1.1.0"):',
    message: 'IndentationError: unexpected indent (line 1)',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples/', 'sdk/', 'infrastructure/'];
const EXCLUDED_DIRS = new Set([
  'node_modules',
  'dist',
  'build',
  'out',
  'target',
  '.venv',
  'venv',
  'env',
  '.tox',
  'site-packages',
  'vendor',
  'third_party',
  '__pycache__',
]);
const TAGS = new Set(['python', 'py']);

interface Block {
  file: string;
  line: number;
  ordinal: number;
  text: string;
}

function markdownPages(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter(
      (p) =>
        p.length > 0 &&
        FOLDERS.some((f) => p.startsWith(f)) &&
        /\.md$/i.test(p) &&
        !p.split('/').slice(0, -1).some((d) => EXCLUDED_DIRS.has(d)) &&
        existsSync(join(REPO_ROOT, p)),
    )
    .sort();
}

function pythonBlocks(file: string, markdown: string): Block[] {
  const blocks: Block[] = [];
  const lines = markdown.split('\n');
  let i = 0;
  while (i < lines.length) {
    const open = /^\s{0,3}(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(lines[i]);
    if (!open) {
      i++;
      continue;
    }
    const fence = open[1];
    const tag = open[2].toLowerCase();
    const start = i;
    const body: string[] = [];
    i++;
    while (i < lines.length) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) break;
      body.push(lines[i]);
      i++;
    }
    i++;
    if (TAGS.has(tag)) blocks.push({ file, line: start + 1, ordinal: blocks.length + 1, text: body.join('\n') });
  }
  return blocks;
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
json.dump(out, sys.stdout)
`;

function interpreter(): string {
  const venv = join(REPO_ROOT, '.venv', 'bin', 'python');
  return existsSync(venv) ? venv : 'python3';
}

/**
 * Compiles each source in one Python process, without running any of it.
 * Returns, per source, Python's message when it does not compile, else null.
 */
function compileAll(sources: string[]): (string | null)[] {
  const python = interpreter();
  const r = spawnSync(python, ['-I', '-c', COMPILER], {
    input: JSON.stringify(sources),
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
    timeout: 60_000,
  });
  if (r.error) throw new Error(`no Python interpreter could be started (${python}): ${r.error.message}`);
  if (r.status !== 0) throw new Error(`${python} exited ${r.status}: ${r.stderr}`);
  const result = JSON.parse(r.stdout) as (string | null)[];
  if (result.length !== sources.length) throw new Error(`${python} returned the wrong number of results`);
  return result;
}

function firstLine(text: string): string {
  return (text.split('\n').find((l) => l.trim() !== '') ?? '').trim();
}

function shortHash(text: string): string {
  return createHash('sha256').update(text).digest('hex').slice(0, 12);
}

const key = (file: string, first: string) => `${file} :: ${first}`;

describe('Python blocks in the examples, SDK and infrastructure Markdown are well-formed Python (compiled, never run)', () => {
  const pages = markdownPages();
  const blocks = pages.flatMap((p) => pythonBlocks(p, readFileSync(join(REPO_ROOT, p), 'utf8')));

  it('reads Markdown pages and finds Python blocks', () => {
    expect(pages.length).toBeGreaterThan(0);
    expect(blocks.length).toBeGreaterThan(0);
    console.log(`outer-markdown-python: ${pages.length} pages, ${blocks.length} python blocks, ${KNOWN_GAPS.length} gaps listed`);
  });

  it('the compiler reports a bad snippet and accepts a good one, top-level await and a session', () => {
    const [bad, good, awaited, session, doctest, indent] = compileAll([
      'print((1, 2)\n',
      'def f(x):\n    return x + 1\n',
      'import asyncio\nawait asyncio.sleep(0)\n',
      source('>>> x = [1,\n...      2]\n>>> x\n[1, 2]'),
      source('def f():\n    """\n    >>> f()\n    1\n    """\n    return 1\n'),
      'def f():\nreturn 1\n',
    ]);
    expect(bad).toMatch(/^SyntaxError: /);
    expect(good).toBeNull();
    expect(awaited).toBeNull();
    expect(session).toBeNull();
    expect(doctest).toBeNull();
    expect(indent).toMatch(/^IndentationError: /);
  });

  it('every block compiles, except the listed gaps', () => {
    const results = compileAll(blocks.map((b) => source(b.text)));
    const failing: { file: string; first: string; hash: string; line: number; ordinal: number; msg: string }[] = [];
    blocks.forEach((b, i) => {
      const msg = results[i];
      if (msg !== null)
        failing.push({ file: b.file, first: firstLine(b.text), hash: shortHash(b.text), line: b.line, ordinal: b.ordinal, msg });
    });
    // A gap is matched by file and first line, plus the hash when the gap gives one.
    const matches = (g: Gap, f: (typeof failing)[number]) =>
      g.file === f.file && g.firstLine === f.first && (g.hash === undefined || g.hash === f.hash);
    const unlisted = failing
      .filter((f) => !KNOWN_GAPS.some((g) => matches(g, f)))
      .map((f) => `${key(f.file, f.first)} [python block ${f.ordinal}, fence at line ${f.line}, hash ${f.hash}]\n    ${f.msg}`);
    const mended = KNOWN_GAPS.filter((g) => !failing.some((f) => matches(g, f))).map(
      (g) => key(g.file, g.firstLine) + (g.hash ? ` [hash ${g.hash}]` : ''),
    );
    if (process.env.OUTER_MARKDOWN_PYTHON_PRINT) console.log(JSON.stringify(failing, null, 1));
    expect({ unlisted, mended }).toEqual({ unlisted: [], mended: [] });
  });
});
