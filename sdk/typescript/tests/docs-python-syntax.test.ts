import { describe, it, expect } from 'vitest';
import { spawnSync } from 'child_process';
import { createHash } from 'crypto';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every Python code block in README.md and the pages under docs/ is
 * well-formed Python.
 *
 * Blocks: fenced code blocks (``` or ~~~) tagged python or py, in README.md
 * and every Markdown file under docs/. All blocks go, as one JSON array on
 * standard input, to a single `python3 -I` process that calls compile() on
 * each with the flag that allows top-level await. Nothing from a block is
 * imported or executed, and nothing is written inside the repository. If
 * python3 cannot be started, the test fails.
 *
 * Interpreter sessions: a block whose first non-blank line starts with `>>>`
 * is read as a session. Its `>>> ` and `... ` prompts are removed, and every
 * other line (the printed output) is dropped, before it is compiled. A `>>>`
 * line inside ordinary code (a doctest in a docstring) is left as it is.
 *
 * KNOWN_GAPS lists the blocks that did not compile when this test was added,
 * by file and the block's first non-blank line, with Python's message (the
 * message is for the reader; only file and first line are matched). When the
 * first line is not unique within a file, `hash` (the first 12 hex digits of
 * the block's sha256) tells the blocks apart. An unlisted failure fails, and
 * so does a listed block that compiles now or is gone, so the list only
 * shrinks.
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
    file: 'docs/integrations/crewai.md',
    firstLine: '# Researcher uses search tool',
    message: 'IndentationError: unexpected indent (line 3)',
  },
  {
    file: 'docs/integrations/langchain.md',
    firstLine: 'on_tool_start(tool_name, inputs)',
    message: 'IndentationError: unexpected indent (line 2)',
  },
  {
    file: 'docs/integrations/mcp.md',
    firstLine: 'register_mcp_server(',
    message: 'SyntaxError: positional argument follows keyword argument (line 5)',
  },
  {
    file: 'docs/sdk/authentication.md',
    firstLine: '# ❌ NEVER COMMIT .env FILES',
    message: 'SyntaxError: invalid syntax (line 3)',
  },
  {
    // The signature of secure() written as a call: `name: str` is not an argument.
    file: 'docs/sdk/python.md',
    firstLine: 'from aim_sdk import secure',
    hash: '5435b02f9770',
    message: 'SyntaxError: invalid syntax (line 5)',
  },
  {
    file: 'docs/sdk/trust-scoring.md',
    firstLine: 'Trust Score =',
    message: "SyntaxError: invalid character '×' (U+00D7) (line 2)",
  },
  {
    file: 'docs/security/token-rotation.md',
    firstLine: 'client = AIMClient(',
    message: 'IndentationError: unexpected indent (line 1)',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const TAGS = new Set(['python', 'py']);

interface Block {
  file: string;
  line: number;
  text: string;
}

function markdownFiles(dir: string, rel: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir).sort()) {
    if (name === 'node_modules' || name === '.git') continue;
    const full = join(dir, name);
    const r = `${rel}/${name}`;
    if (statSync(full).isDirectory()) out.push(...markdownFiles(full, r));
    else if (name.endsWith('.md')) out.push(r);
  }
  return out;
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
    if (TAGS.has(tag)) blocks.push({ file, line: start + 1, text: body.join('\n') });
  }
  return blocks;
}

function allBlocks(): Block[] {
  const files = ['README.md', ...markdownFiles(join(REPO_ROOT, 'docs'), 'docs')];
  const out: Block[] = [];
  for (const f of files) out.push(...pythonBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  return out;
}

/** The source to compile: a block as written, or an interpreter session with prompts removed and output dropped. */
function source(text: string): string {
  // Only a block that opens with a prompt is a session: `>>>` lines in a docstring of ordinary code stay as they are.
  if (!/^>>>( |$)/.test(firstLine(text))) return text;
  const lines = text.split('\n');
  const code: string[] = [];
  for (const l of lines) {
    const m = /^\s*(>>>|\.\.\.)( |$)(.*)$/.exec(l);
    if (m) code.push(m[3]);
  }
  return code.join('\n');
}

/**
 * Compiles each source in one python3 process, without running any of it.
 * Returns, per source, Python's message when it does not compile, else null.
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
json.dump(out, sys.stdout)
`;

function compileAll(sources: string[]): (string | null)[] {
  const r = spawnSync('python3', ['-I', '-c', COMPILER], {
    input: JSON.stringify(sources),
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
  });
  if (r.error) throw new Error(`python3 could not be started: ${r.error.message}`);
  if (r.status !== 0) throw new Error(`python3 exited ${r.status}: ${r.stderr}`);
  const result = JSON.parse(r.stdout) as (string | null)[];
  if (result.length !== sources.length) throw new Error('python3 returned the wrong number of results');
  return result;
}

function firstLine(text: string): string {
  return (text.split('\n').find((l) => l.trim() !== '') ?? '').trim();
}

function shortHash(text: string): string {
  return createHash('sha256').update(text).digest('hex').slice(0, 12);
}

const key = (file: string, first: string) => `${file} :: ${first}`;

describe('docs Python blocks are well-formed Python (compiled, never run)', () => {
  const blocks = allBlocks();

  it('the walk finds Python blocks', () => {
    expect(blocks.length).toBeGreaterThan(0);
    console.log(`python blocks checked: ${blocks.length}`);
  });

  it('the compiler reports a missing bracket and accepts top-level await and a session', () => {
    const [bad, awaited, session, doctest, indent] = compileAll([
      'print((1, 2)\n',
      'import asyncio\nawait asyncio.sleep(0)\n',
      source('>>> x = [1,\n...      2]\n>>> x\n[1, 2]'),
      source('def f():\n    """\n    >>> f()\n    1\n    """\n    return 1\n'),
      'def f():\nreturn 1\n',
    ]);
    expect(bad).toMatch(/^SyntaxError: /);
    expect(awaited).toBeNull();
    expect(session).toBeNull();
    expect(doctest).toBeNull();
    expect(source('def f():\n    """\n    >>> f()\n    """\n')).toContain('def f():');
    expect(indent).toMatch(/^IndentationError: /);
  });

  it('every block compiles, except the listed gaps', () => {
    const results = compileAll(blocks.map((b) => source(b.text)));
    // A gap is matched by file and first line, plus the hash when the gap gives one.
    const failing: { file: string; first: string; hash: string; line: number; msg: string }[] = [];
    blocks.forEach((b, i) => {
      const msg = results[i];
      if (msg !== null) failing.push({ file: b.file, first: firstLine(b.text), hash: shortHash(b.text), line: b.line, msg });
    });
    const matches = (g: Gap, f: (typeof failing)[number]) =>
      g.file === f.file && g.firstLine === f.first && (g.hash === undefined || g.hash === f.hash);
    const unlisted = failing
      .filter((f) => !KNOWN_GAPS.some((g) => matches(g, f)))
      .map((f) => `${key(f.file, f.first)} [hash ${f.hash}, fence at line ${f.line}]\n    ${f.msg}`);
    const mended = KNOWN_GAPS.filter((g) => !failing.some((f) => matches(g, f))).map(
      (g) => key(g.file, g.firstLine) + (g.hash ? ` [hash ${g.hash}]` : ''),
    );
    if (process.env.DOCS_PYTHON_PRINT) console.log(JSON.stringify(failing, null, 1));
    expect({ unlisted, mended }).toEqual({ unlisted: [], mended: [] });
  });
});
