import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * The output the Markdown shows a Python example printing is text the Python
 * SDK or the backend can print.
 *
 * The README's quick start opens with such output: the lines `secure(...)`
 * prints and the refusal `delete_customer(42)` meets. tests/docs-server-
 * messages.test.ts and its siblings hold the server messages the Markdown
 * quotes to the backend, but nothing held what the documents show the Python
 * SDK print. This test reads, and never changes, the Markdown, the SDK and the
 * backend.
 *
 * - Documents: every Markdown file (.md, .markdown, .mdx) of the repository,
 *   with node_modules, virtual environments, .git, caches and build output
 *   left out at any depth (SKIPPED_DIRS).
 * - Shown output: a fenced block with no language tag, or tagged text, txt,
 *   console or output, that is the first fence after a fence tagged python
 *   (py, python3, py3) with no heading (ATX or setext) between the two.
 * - Shown lines: each line of such a block, except blank lines, lines that are
 *   only an elision (`...` or `…`) and lines with fewer than two words, a word
 *   being a run of two or more letters.
 * - Literals: the string literals of the Python source under sdk/python (test
 *   folders, test_*.py, *_test.py and conftest.py left out) and of the Go
 *   source under apps/backend (_test.go left out; the SDK relays the server's
 *   reasons). Both are read with small tokenizers that know comments, so an
 *   apostrophe in a `# we don't ...` comment never opens a string. Adjacent
 *   literals (Python's implicit joining, or `+` in either language) are joined
 *   into one; a literal with line breaks gives one literal per line. A Python
 *   literal is also read as Rich renders it: `[bold]`-style tags (a lowercase
 *   letter, `#`, `/` or `@` first, as Rich's own pattern has it, or a
 *   placeholder) dropped and `\[` read as `[`.
 * - Held: a literal holds a line when, split at its placeholders (f-string and
 *   str.format braces, `%`-verbs of either language), its fixed pieces
 *   (whitespace runs read as one space, ends trimmed) appear in the line in
 *   order and the pieces carry at least MIN_FIXED_LETTERS letters in all. Two
 *   rules tighten this, since a bare "appear in order" let one-word literals
 *   (`"langchain"`, `"exceptions"`) hold whole lines: the first piece must open
 *   the line unless the literal opens with a placeholder, and the last must
 *   close it unless the literal closes with one; and a piece that opens or
 *   closes on a letter or digit may not cut a word of the line in two unless a
 *   placeholder sits right against it. The `module.SomeError: ` a traceback
 *   puts before an exception's message is read off the line first.
 *
 * KNOWN_GAPS lists, by file and line, the shown lines no literal held when this
 * test was added, each with a reason. An unlisted gap fails, and so does a
 * listed entry that is held now or that its file no longer shows, so the list
 * only shrinks.
 */

const REPO_ROOT = resolve(__dirname, '..', '..', '..');
const PYTHON_SDK = join(REPO_ROOT, 'sdk', 'python');
const BACKEND = join(REPO_ROOT, 'apps', 'backend');

/**
 * The fixed pieces of a literal must carry at least this many letters in all.
 * `": "`, `"{name}: {value}"` and `"Error: {e}"` (five letters) hold nothing;
 * `"  Status: {icon} {status}  Trust: {score}"` (eleven) and
 * `"[OK] Agent registered: {name}"` (seventeen) can.
 */
const MIN_FIXED_LETTERS = 8;

const SKIPPED_DIRS = new Set([
  'node_modules',
  '.git',
  '.venv',
  'venv',
  'dist',
  'build',
  'out',
  '.next',
  'coverage',
  'target',
  '__pycache__',
  '.pytest_cache',
  '.mypy_cache',
  '.ruff_cache',
  '.tox',
]);

const PYTHON_TAGS = new Set(['python', 'py', 'python3', 'py3']);
const OUTPUT_TAGS = new Set(['', 'text', 'txt', 'console', 'output']);

/** Stands for a placeholder inside a template. */
const HOLE = '\u0000';

interface ShownLine {
  /** The Markdown file, from the repository's root. */
  file: string;
  /** The line as the file writes it, trimmed. */
  text: string;
}

interface Gap extends ShownLine {
  /** Why no SDK or backend literal holds the line, in one sentence. */
  reason: string;
}

const AUTO_DETECTION = 'docs/sdk/auto-detection.md';
const TRUST_SCORING = 'docs/sdk/trust-scoring.md';
const EMBED = 'docs/use-cases/embed-in-my-app.md';
const ENFORCE = 'docs/use-cases/enforce-capabilities.md';
const FLEET = 'docs/use-cases/fleet-governance.md';
const REGISTER = 'docs/use-cases/register-my-agent.md';

/**
 * The shown lines no literal held when this test was added. Remove an entry
 * when its line is held or its file no longer shows it.
 */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: AUTO_DETECTION,
    text: '✅ Auto-detected agent type: langchain (detected \'langchain\' framework import)',
    reason: 'The SDK prints this detection as `[OK] Agent Type: langchain (detected \'langchain\' framework import)` (console.detection_result), with no ✅ and no "Auto-detected agent type" wording.',
  },
  {
    file: AUTO_DETECTION,
    text: 'Found 3 MCP servers:',
    reason: 'Written by the example\'s own print(f"Found ...") call, not by the SDK or the backend.',
  },
  {
    file: AUTO_DETECTION,
    text: '- filesystem (claude_config)',
    reason: 'Written by the example\'s own print loop over auto_detect_mcps()\'s results, not by an SDK or backend literal.',
  },
  {
    file: AUTO_DETECTION,
    text: '- github (claude_config)',
    reason: 'Written by the example\'s own print loop over auto_detect_mcps()\'s results, not by an SDK or backend literal.',
  },
  {
    file: AUTO_DETECTION,
    text: '- postgres (claude_config)',
    reason: 'Written by the example\'s own print loop over auto_detect_mcps()\'s results, not by an SDK or backend literal.',
  },
  {
    file: TRUST_SCORING,
    text: 'Overall Trust Score: 0.94',
    reason: 'Written by the example\'s own print(f"Overall Trust Score: ...") call from get_trust_score()\'s result, not by the SDK.',
  },
  {
    file: TRUST_SCORING,
    text: 'Factor Breakdown:',
    reason: 'Written by the example\'s own print("\\nFactor Breakdown:") call, not by the SDK or the backend.',
  },
  {
    file: EMBED,
    text: 'Agent aim_3b8f2c1d initialized',
    reason: 'Written by the example\'s own print(f"Agent {agent.agent_id} initialized") call, and a server-issued agent ID is a UUID (domain.Agent.ID), not an aim_ ID.',
  },
  {
    file: EMBED,
    text: 'db:read succeeded',
    reason: 'Written by the example\'s own print call after read_orders() returns, not by the SDK or the backend.',
  },
  {
    file: EMBED,
    text: 'Delete operation blocked by policy',
    reason: 'Written by the example\'s own print call in its except branch, not by the SDK, whose refusal reads `AIM denied ...`.',
  },
  {
    file: ENFORCE,
    text: 'db:read is allowed',
    reason: 'Written by the example\'s own print call after read_users() returns, not by the SDK or the backend.',
  },
  {
    file: ENFORCE,
    text: 'network:fetch is denied by policy',
    reason: 'Written by the example\'s own print call in its except branch, not by the SDK, whose refusal reads `AIM denied ...`.',
  },
  {
    file: FLEET,
    text: 'Data Processor: aim_9c4b2e1f',
    reason: 'Written by the example\'s own print(f"Data Processor: ...") call, and a server-issued agent ID is a UUID (domain.Agent.ID), not an aim_ ID.',
  },
  {
    file: FLEET,
    text: 'Code Reviewer: aim_2d8f5a3c',
    reason: 'Written by the example\'s own print(f"Code Reviewer: ...") call, and a server-issued agent ID is a UUID (domain.Agent.ID), not an aim_ ID.',
  },
  {
    file: REGISTER,
    text: 'Agent ID: aim_7f3a9c2e',
    reason: 'Written by the example\'s own print(f"Agent ID: ...") call, and a server-issued agent ID is a UUID (domain.Agent.ID), not an aim_ ID.',
  },
];

// ---------------------------------------------------------------------------
// Files

function walk(dir: string, keep: (name: string) => boolean, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      if (SKIPPED_DIRS.has(entry.name) || entry.name.endsWith('.egg-info')) continue;
      walk(full, keep, out);
    } else if (entry.isFile() && keep(entry.name)) {
      out.push(full);
    }
  }
  return out;
}

function fromRoot(path: string): string {
  return relative(REPO_ROOT, path).split(sep).join('/');
}

function isPythonSdkSource(path: string): boolean {
  const rel = relative(PYTHON_SDK, path).split(sep);
  if (rel.slice(0, -1).some((d) => d === 'tests' || d === 'test')) return false;
  const name = rel[rel.length - 1];
  return !(name.startsWith('test_') || name.endsWith('_test.py') || name === 'conftest.py');
}

// ---------------------------------------------------------------------------
// Markdown

interface Fence {
  tag: string;
  lines: string[];
  /** A heading stands between this fence and the one before it. */
  headingBefore: boolean;
}

function fences(markdown: string): Fence[] {
  const out: Fence[] = [];
  const lines = markdown.split(/\r?\n/);
  let headingSinceLast = false;
  let previousText = false;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const open = /^\s*(`{3,}|~{3,})\s*([^`\s]*)/.exec(line);
    if (open) {
      const marker = open[1];
      const tag = open[2].replace(/^\{\.?|\}$/g, '').split(/[,{]/)[0].toLowerCase();
      const body: string[] = [];
      const close = new RegExp(`^\\s*${marker[0] === '`' ? '`' : '~'}{${marker.length},}\\s*$`);
      i++;
      while (i < lines.length && !close.test(lines[i])) body.push(lines[i++]);
      out.push({ tag, lines: body, headingBefore: headingSinceLast });
      headingSinceLast = false;
      previousText = false;
      continue;
    }
    if (/^ {0,3}#{1,6}(\s|$)/.test(line) || (previousText && /^ {0,3}(=+|-+)\s*$/.test(line))) {
      headingSinceLast = true;
    }
    previousText = line.trim() !== '';
  }
  return out;
}

function letterWords(text: string): number {
  return (text.match(/\p{L}{2,}/gu) ?? []).length;
}

function isShownLine(text: string): boolean {
  const t = text.trim();
  if (t === '' || /^(\.{3}|…)$/.test(t)) return false;
  return letterWords(t) >= 2;
}

function shownLines(file: string, markdown: string): ShownLine[] {
  const out: ShownLine[] = [];
  const all = fences(markdown);
  for (let i = 1; i < all.length; i++) {
    if (!PYTHON_TAGS.has(all[i - 1].tag)) continue;
    const block = all[i];
    if (!OUTPUT_TAGS.has(block.tag) || block.headingBefore) continue;
    for (const line of block.lines) if (isShownLine(line)) out.push({ file, text: line.trim() });
  }
  return out;
}

// ---------------------------------------------------------------------------
// Literals as templates: fixed text with HOLE where a placeholder stands.

const ESCAPES: Record<string, string> = { n: '\n', t: '\t', r: '\r', '\\': '\\', "'": "'", '"': '"', a: '\x07', b: '\b', f: '\f', v: '\v', '0': '\0' };

function decodeEscapes(body: string): string {
  return body.replace(/\\(u[0-9a-fA-F]{4}|U[0-9a-fA-F]{8}|x[0-9a-fA-F]{2}|N\{[^}]*\}|.)/gs, (whole, e: string) => {
    if (/^[uUx]/.test(e) && e.length > 1) return String.fromCodePoint(parseInt(e.slice(1), 16));
    if (e.startsWith('N{')) return HOLE;
    return e in ESCAPES ? ESCAPES[e] : whole;
  });
}

const PY_PERCENT = /%(?:\([^)]*\))?[-+ #0]*(?:\d+|\*)?(?:\.(?:\d+|\*))?[diouxXeEfFgGcrsa]/g;
const GO_PERCENT = /%[-+# 0]*(?:\[\d+\])?(?:\d+|\*)?(?:\.(?:\d+|\*)?)?[vTtbcdoOqxXUeEfFgGspw]/g;

/** Braces and %-verbs of a Python literal become holes. */
function pythonTemplate(text: string): string {
  let out = '';
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if ((c === '{' || c === '}') && text[i + 1] === c) {
      out += c;
      i++;
    } else if (c === '{') {
      let depth = 1;
      let j = i + 1;
      while (j < text.length && depth > 0) {
        if (text[j] === '{') depth++;
        else if (text[j] === '}') depth--;
        j++;
      }
      out += HOLE;
      i = j - 1;
    } else {
      out += c;
    }
  }
  return out.replace(PY_PERCENT, HOLE).replace(/%%/g, '%');
}

function goTemplate(text: string): string {
  return text.replace(GO_PERCENT, HOLE).replace(/%%/g, '%');
}

/** The text Rich prints for a template: style tags dropped, `\[` read as `[`. */
function richRendered(template: string): string {
  return template
    // An odd run of backslashes escapes the bracket: the tag is text, kept.
    .replace(/(\\*)\[(?:[a-z#/@][^[\]]*|\u0000)\]/g, (whole, slashes: string) =>
      slashes.length % 2 === 1 ? whole : slashes,
    )
    .replace(/\\\[/g, '[');
}

interface Literal {
  template: string;
  /** For a Python literal: it may be printed through Rich. */
  rich: boolean;
  where: string;
}

/** The string literals of Python source, adjacent ones joined, as templates. */
function pythonLiterals(source: string, where = ''): Literal[] {
  const out: Literal[] = [];
  let i = 0;
  let current: string | null = null;
  let currentLine = 0;
  let line = 1;
  let depth = 0;
  // Whether only whitespace, comments, `+` or a line break inside brackets
  // stand between the last literal and here.
  let joinable = false;
  const flush = () => {
    if (current !== null) out.push({ template: current, rich: true, where: `${where}:${currentLine}` });
    current = null;
    joinable = false;
  };
  while (i < source.length) {
    const c = source[i];
    if (c === '#') {
      while (i < source.length && source[i] !== '\n') i++;
      continue;
    }
    if (c === '\n') {
      line++;
      if (depth === 0) flush();
      i++;
      continue;
    }
    if (c === '\\' && source[i + 1] === '\n') {
      line++;
      i += 2;
      continue;
    }
    if (c === ' ' || c === '\t' || c === '\r' || c === '\f') {
      i++;
      continue;
    }
    if (c === '+' && current !== null && joinable) {
      i++;
      continue;
    }
    const prefix = /^([rRbBuUfF]{0,2})("""|'''|"|')/.exec(source.slice(i, i + 5));

    if (prefix) {
      const flags = prefix[1].toLowerCase();
      const quote = prefix[2];
      let j = i + prefix[0].length;
      let body = '';
      const startLine = line;
      while (j < source.length && !source.startsWith(quote, j)) {
        if (source[j] === '\\' && j + 1 < source.length) {
          body += source[j] + source[j + 1];
          if (source[j + 1] === '\n') line++;
          j += 2;
          continue;
        }
        if (source[j] === '\n') {
          if (quote.length === 1) break;
          line++;
        }
        body += source[j++];
      }
      i = j + quote.length;
      if (flags.includes('b')) {
        flush();
        continue;
      }
      const text = flags.includes('r') ? body : decodeEscapes(body);
      const template = pythonTemplate(text);
      if (current !== null && joinable) current += template;
      else {
        flush();
        current = template;
        currentLine = startLine;
      }
      joinable = true;
      continue;
    }
    if ('([{'.includes(c)) depth++;
    else if (')]}'.includes(c)) depth = Math.max(0, depth - 1);
    flush();
    i++;
  }
  flush();
  return out;
}

/** The string literals of Go source, ones joined by `+` joined, as templates. */
function goLiterals(source: string, where = ''): Literal[] {
  const out: Literal[] = [];
  let i = 0;
  let line = 1;
  let current: string | null = null;
  let currentLine = 0;
  let afterPlus = false;
  const flush = () => {
    if (current !== null) out.push({ template: current, rich: false, where: `${where}:${currentLine}` });
    current = null;
    afterPlus = false;
  };
  const add = (template: string, at: number) => {
    if (current !== null && afterPlus) current += template;
    else {
      flush();
      current = template;
      currentLine = at;
    }
    afterPlus = false;
  };
  while (i < source.length) {
    const c = source[i];
    if (source.startsWith('//', i)) {
      while (i < source.length && source[i] !== '\n') i++;
      continue;
    }
    if (source.startsWith('/*', i)) {
      const end = source.indexOf('*/', i + 2);
      const stop = end < 0 ? source.length : end + 2;
      line += (source.slice(i, stop).match(/\n/g) ?? []).length;
      i = stop;
      continue;
    }
    if (c === '\n') {
      line++;
      i++;
      continue;
    }
    if (c === ' ' || c === '\t' || c === '\r') {
      i++;
      continue;
    }
    if (c === '+' && current !== null && source[i + 1] !== '+' && source[i + 1] !== '=') {
      afterPlus = true;
      i++;
      continue;
    }
    if (c === '`') {
      const end = source.indexOf('`', i + 1);
      const stop = end < 0 ? source.length : end;
      const body = source.slice(i + 1, stop);
      add(goTemplate(body.replace(/\r/g, '')), line);
      line += (body.match(/\n/g) ?? []).length;
      i = stop + 1;
      continue;
    }
    if (c === '"') {
      let j = i + 1;
      let body = '';
      while (j < source.length && source[j] !== '"' && source[j] !== '\n') {
        if (source[j] === '\\') {
          body += source[j] + (source[j + 1] ?? '');
          j += 2;
          continue;
        }
        body += source[j++];
      }
      add(goTemplate(decodeEscapes(body)), line);
      i = j + 1;
      continue;
    }
    if (c === "'") {
      // A rune: skip it whole, so `'"'` opens no string.
      const m = /^'(?:\\[^']*|[^'\\\n]*)'/.exec(source.slice(i, i + 16));
      flush();
      i += m ? m[0].length : 1;
      continue;
    }
    flush();
    i++;
  }
  flush();
  return out;
}

// ---------------------------------------------------------------------------
// Matching

function squash(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}

interface Piece {
  text: string;
  /** A placeholder sits right against the piece on that side. */
  holeLeft: boolean;
  holeRight: boolean;
  /** No placeholder stands before (after) the piece: it starts (ends) the line. */
  atStart: boolean;
  atEnd: boolean;
}

interface Pattern {
  pieces: Piece[];
  where: string;
}

function pattern(template: string, where: string): Pattern | null {
  const parts = template.split(HOLE);
  const pieces: Piece[] = [];
  parts.forEach((raw, k) => {
    const text = squash(raw);
    if (text === '') return;
    pieces.push({
      text,
      holeLeft: k > 0 && !/^\s/.test(raw),
      holeRight: k < parts.length - 1 && !/\s$/.test(raw),
      atStart: k === 0,
      atEnd: k === parts.length - 1,
    });
  });
  const letters = pieces.reduce((n, p) => n + (p.text.match(/\p{L}/gu) ?? []).length, 0);
  return letters >= MIN_FIXED_LETTERS ? { pieces, where } : null;
}

/** One pattern per line of each literal, and of its Rich rendering. */
function patterns(literals: readonly Literal[]): Pattern[] {
  const out: Pattern[] = [];
  const seen = new Set<string>();
  for (const literal of literals) {
    const forms = literal.rich ? [literal.template, richRendered(literal.template)] : [literal.template];
    for (const form of forms) {
      for (const line of form.split('\n')) {
        if (seen.has(line)) continue;
        seen.add(line);
        const p = pattern(line, literal.where);
        if (p) out.push(p);
      }
    }
  }
  return out;
}

const WORD = /[\p{L}\p{N}_]/u;

/**
 * The `aim_sdk.exceptions.ActionDeniedError: ` Python's traceback puts before
 * an uncaught exception's message: the interpreter prints it, no literal does.
 */
const TRACEBACK_PREFIX = /^(?:[A-Za-z_]\w*\.)*[A-Za-z_]\w*(?:Error|Exception|Warning): /;

function matches(p: Pattern, line: string): boolean {
  const search = (k: number, from: number): boolean => {
    if (k === p.pieces.length) return true;
    const piece = p.pieces[k];
    for (let at = line.indexOf(piece.text, from); at >= 0; at = line.indexOf(piece.text, at + 1)) {
      const end = at + piece.text.length;
      if (piece.atStart && at !== 0) break;
      if (piece.atEnd && end !== line.length) continue;
      const cutsLeft = !piece.holeLeft && WORD.test(piece.text[0]) && at > 0 && WORD.test(line[at - 1]);
      const cutsRight =
        !piece.holeRight && WORD.test(piece.text[piece.text.length - 1]) && end < line.length && WORD.test(line[end]);
      if (!cutsLeft && !cutsRight && search(k + 1, end)) return true;
    }
    return false;
  };
  return search(0, 0);
}

/** The first pattern that holds the line, or undefined. */
function heldBy(line: string, all: readonly Pattern[]): Pattern | undefined {
  const text = squash(line).replace(TRACEBACK_PREFIX, '');
  return all.find((p) => matches(p, text));
}

// ---------------------------------------------------------------------------
// Cases on the matching function, with inline fixtures

describe('matching a shown line to a literal', () => {
  const fixture = patterns(pythonLiterals('console.print(f"[OK] Agent registered: {name}")\n', 'fixture.py'));

  it('holds a line that fills the placeholder', () => {
    expect(heldBy('[OK] Agent registered: my-first-agent', fixture)).toBeDefined();
  });

  it('does not hold a line with another mark', () => {
    expect(heldBy('✓ Agent registered: my-first-agent', fixture)).toBeUndefined();
  });

  it('does not hold a made-up sentence', () => {
    expect(heldBy('The quantum ledger reconciled every agent overnight.', fixture)).toBeUndefined();
  });

  it('does not read an elision as a shown line', () => {
    expect(isShownLine('  ...')).toBe(false);
    expect(isShownLine('…')).toBe(false);
  });

  it('reads Rich markup as the text Rich prints', () => {
    const rich = patterns(pythonLiterals('print(rf"[bold green]\\[OK][/] [bold]Agent registered:[/] [cyan]{name}[/]")\n'));
    expect(heldBy('[OK] Agent registered: my-first-agent', rich)).toBeDefined();
  });

  it('opens no string on an apostrophe in a comment', () => {
    const src = [
      "# we don't want duplicates",
      'if status == "pending":',
      '    console.info(f"Capability \'{capability_type}\' pending admin approval (strict mode)")',
      '',
    ].join('\n');
    const all = patterns(pythonLiterals(src));
    expect(heldBy("Capability 'db:write' pending admin approval (strict mode)", all)).toBeDefined();
  });

  it('holds nothing with a trivial literal', () => {
    expect(patterns(pythonLiterals('x = f"{a}: {b}"\ny = ": "\n'))).toEqual([]);
  });

  it('does not let a piece cut a word in two', () => {
    const all = patterns(pythonLiterals('s = f"{count} registered agents"\n'));
    expect(heldBy('unregistered agents', all)).toBeUndefined();
    expect(heldBy('3 registered agents', all)).toBeDefined();
  });

  it('reads Go strings joined by + and %-verbs', () => {
    const all = patterns(goLiterals('// it\'s a "comment"\nmsg := fmt.Sprintf("agent %s does not " +\n\t"have permission", name)\n'));
    expect(heldBy('agent demo does not have permission', all)).toBeDefined();
  });

  it('takes the first output fence after a python fence, not across a heading', () => {
    const md = [
      '```python',
      'secure("a")',
      '```',
      '```',
      'Agent registered here',
      '...',
      'x',
      '```',
      '```python',
      'b()',
      '```',
      '## Heading',
      '```text',
      'Not taken at all',
      '```',
    ].join('\n');
    expect(shownLines('f.md', md)).toEqual([{ file: 'f.md', text: 'Agent registered here' }]);
  });
});

// ---------------------------------------------------------------------------
// The repository

describe('output the Markdown shows for Python examples', () => {
  const markdownFiles = walk(REPO_ROOT, (name) => /\.(md|markdown|mdx)$/i.test(name)).sort();
  const shown = markdownFiles.flatMap((path) => shownLines(fromRoot(path), readFileSync(path, 'utf8')));

  const pythonFiles = walk(PYTHON_SDK, (name) => name.endsWith('.py')).filter(isPythonSdkSource);
  const goFiles = walk(BACKEND, (name) => name.endsWith('.go') && !name.endsWith('_test.go'));
  const literals = [
    ...pythonFiles.flatMap((path) => pythonLiterals(readFileSync(path, 'utf8'), fromRoot(path))),
    ...goFiles.flatMap((path) => goLiterals(readFileSync(path, 'utf8'), fromRoot(path))),
  ];
  const all = patterns(literals);

  const key = (s: ShownLine) => `${s.file}\n${s.text}`;
  const gapKeys = new Set(KNOWN_GAPS.map(key));

  it('reads the SDK and backend source', () => {
    expect(pythonFiles.length).toBeGreaterThan(10);
    expect(goFiles.length).toBeGreaterThan(10);
    expect(all.length).toBeGreaterThan(1000);
  });

  it('finds shown lines', () => {
    expect(shown.length).toBeGreaterThan(0);
  });

  it("holds the README quick start's output, the strict-mode refusal among it", () => {
    const readme = shown.filter((s) => s.file === 'README.md').map((s) => s.text);
    expect(readme).toContain("Capability 'db:write' pending admin approval (strict mode)");
    expect(readme).toContain('Status: ○ pending  Trust: 59%');
    expect(readme.filter((text) => !heldBy(text, all))).toEqual([]);
  });

  it('every shown line is held or a listed gap', () => {
    const unlisted = shown.filter((s) => !gapKeys.has(key(s)) && !heldBy(s.text, all));
    expect(unlisted.map((s) => `${s.file}: ${s.text}`)).toEqual([]);
  });

  it('every listed gap is still shown and still not held', () => {
    const shownKeys = new Set(shown.map(key));
    const stale = KNOWN_GAPS.filter((g) => !shownKeys.has(key(g)) || heldBy(g.text, all));
    expect(stale.map((g) => `${g.file}: ${g.text}`)).toEqual([]);
  });

  it('lists each gap once, with a reason', () => {
    expect(new Set(KNOWN_GAPS.map(key)).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length).toBeGreaterThan(10);
  });
});
