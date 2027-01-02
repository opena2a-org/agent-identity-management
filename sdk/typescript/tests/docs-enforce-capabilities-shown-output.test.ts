import { describe, it, expect, beforeAll } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every line of output docs/use-cases/enforce-capabilities.md shows is a line
 * this repository can show.
 *
 * The page's commands run `opena2a`, and its TypeScript example imports
 * `@opena2a/aim-core`. Neither program is in this repository, so nothing here
 * can say what they print: a block of their output on this page is written
 * from memory. The page showed such blocks, a trust score with eight factors
 * among them, and a reader who ran the command saw other text.
 *
 * THE ONE ROUTE. A shown line is held only when the example block right above
 * it, on this page, prints that exact text: a `console.log(...)` call (in a
 * block tagged typescript or ts) or a `print(...)` call (python or py) whose
 * only argument is one string literal in single or double quotes. A template
 * literal, an f-string, a second argument, a joined literal, a literal with a
 * backslash and a call on a commented line print nothing this test can read,
 * so a line that carries a computed value (`Trust: 0.72`) is never held. Which
 * branch of the example runs is said by the page in words and is not held
 * here.
 *
 * THE COLLECTOR reads every fenced block of the page and fails on what it
 * cannot classify:
 *   - a block is shown output when it has no tag, or the tag text, txt,
 *     console or output, or when it is the first block after a line that
 *     opens with `Expected output`, whatever its tag;
 *   - every line of shown output, blank lines aside, goes the one route; when
 *     the block right above under the same heading is not an example (a
 *     command, a policy file, nothing at all), no line of it is held;
 *   - a line that opens with `Expected output` and has no block after it,
 *     before the next heading or the page's end, is a fault;
 *   - a block tagged bash, sh or shell is a command, and is a fault when a
 *     line of it opens with a `$ ` prompt, since the lines under a prompt are
 *     output;
 *   - a block tagged json is a body the reader sends only when its line is in
 *     REQUEST_BODIES; any other json block may be a response, and is a fault;
 *   - a block tagged yaml or yml is a policy file (held by
 *     docs-enforce-capabilities-policy-files.test.ts);
 *   - a block with any other tag, and a block that is never closed, is a
 *     fault.
 *
 * The test reads the page and never changes it.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PAGE = 'docs/use-cases/enforce-capabilities.md';

/** The json blocks of the page that are a body the reader sends, by the line of their opening fence. */
const REQUEST_BODIES: readonly number[] = [
  246, // "Set the execution mode when granting a capability via API:"
];

type Kind = 'policy' | 'command' | 'example' | 'body' | 'output';

const KIND_OF_TAG: ReadonlyMap<string, Kind> = new Map<string, Kind>([
  ['yaml', 'policy'],
  ['yml', 'policy'],
  ['bash', 'command'],
  ['sh', 'command'],
  ['shell', 'command'],
  ['typescript', 'example'],
  ['ts', 'example'],
  ['python', 'example'],
  ['py', 'example'],
  ['json', 'body'],
  ['', 'output'],
  ['text', 'output'],
  ['txt', 'output'],
  ['console', 'output'],
  ['output', 'output'],
]);

interface Line {
  /** 1-based line of the document. */
  line: number;
  text: string;
}

interface Block {
  /** 1-based line of the opening fence. */
  line: number;
  /** The first word of the info string, in lower case. */
  tag: string;
  /** What the tag says the block is; null for a tag the test does not know. */
  kind: Kind | null;
  body: Line[];
  /** The line of the `Expected output` line this block is the first block after, if any. */
  announcedAt: number | null;
  /** The text of the heading the block stands under; empty before the first heading. */
  heading: string;
  /** The block right above under the same heading, if any. */
  above: Block | null;
}

interface Shown extends Line {
  /** The heading the line is shown under. */
  heading: string;
  /** The line of the example's call that prints this text; null when no example above prints it. */
  printedAt: number | null;
}

interface Fault {
  line: number;
  problem: string;
}

const isOutput = (block: Block) => block.kind === 'output' || block.announcedAt !== null;

/** Every fenced block of `markdown`, and the faults of its fences and its `Expected output` lines. */
function blocksOf(markdown: string): { blocks: Block[]; faults: Fault[] } {
  const blocks: Block[] = [];
  const faults: Fault[] = [];
  let open: { block: Block; char: string; length: number } | null = null;
  let above: Block | null = null;
  let heading = '';
  let announcedAt: number | null = null;
  const endAnnouncement = () => {
    if (announcedAt !== null) faults.push({ line: announcedAt, problem: 'says "Expected output" and no block follows it' });
    announcedAt = null;
  };
  markdown.split(/\r?\n/).forEach((text, index) => {
    const line = index + 1;
    if (open) {
      const close = text.match(/^\s*(`{3,}|~{3,})\s*$/);
      if (close && close[1][0] === open.char && close[1].length >= open.length) {
        blocks.push(open.block);
        above = open.block;
        open = null;
      } else {
        open.block.body.push({ line, text });
      }
      return;
    }
    const fence = text.match(/^\s*(`{3,}|~{3,})\s*([^\s`]*)/);
    if (fence) {
      const tag = fence[2].toLowerCase();
      const block: Block = { line, tag, kind: KIND_OF_TAG.get(tag) ?? null, body: [], announcedAt, heading, above };
      open = { block, char: fence[1][0], length: fence[1].length };
      announcedAt = null;
      return;
    }
    const title = text.match(/^#{1,6}\s+(.*?)\s*$/);
    if (title) {
      endAnnouncement();
      heading = title[1];
      above = null;
      return;
    }
    if (/^Expected output/.test(text)) {
      endAnnouncement();
      announcedAt = line;
    }
  });
  endAnnouncement();
  const unclosed = open as { block: Block } | null;
  if (unclosed) faults.push({ line: unclosed.block.line, problem: 'opens a block that is never closed' });
  return { blocks, faults };
}

/** The fixed text an example block prints, each with the line of the call that prints it. */
function printed(example: Block): Map<string, number> {
  const call = example.tag === 'python' || example.tag === 'py' ? 'print' : 'console\\.log';
  const fixed = new RegExp(`(?<![\\w.])${call}\\(\\s*(['"])((?:(?!\\1)[^\\\\])*)\\1\\s*\\)`, 'g');
  const out = new Map<string, number>();
  for (const { line, text } of example.body) {
    if (/^\s*(\/\/|#)/.test(text)) continue;
    for (const match of text.matchAll(fixed)) {
      if (!out.has(match[2])) out.set(match[2], line);
    }
  }
  return out;
}

/** The lines of output `markdown` shows, and everything that keeps it from the rule above. */
function outputOf(markdown: string, requestBodies: readonly number[]): { shown: Shown[]; faults: Fault[] } {
  const { blocks, faults } = blocksOf(markdown);
  const shown: Shown[] = [];
  for (const block of blocks) {
    if (isOutput(block)) {
      const example = block.above && block.above.kind === 'example' && !isOutput(block.above) ? block.above : null;
      const prints = example ? printed(example) : new Map<string, number>();
      for (const { line, text } of block.body) {
        const output = text.trim();
        if (output === '') continue;
        const printedAt = prints.get(output) ?? null;
        shown.push({ line, text: output, heading: block.heading, printedAt });
        if (printedAt !== null) continue;
        const why = example
          ? `which the ${example.tag} example at line ${example.line} does not print as fixed text`
          : 'and the block right above it is not an example that prints it';
        faults.push({ line, problem: `shows the output ${JSON.stringify(output)}, ${why}` });
      }
    } else if (block.kind === null) {
      faults.push({ line: block.line, problem: `opens a block tagged ${JSON.stringify(block.tag)}, which cannot be told from shown output` });
    } else if (block.kind === 'command') {
      const prompt = block.body.find(({ text }) => /^\s*\$\s/.test(text));
      if (prompt) faults.push({ line: prompt.line, problem: 'shows a command under a `$ ` prompt, so the lines beside it read as its output' });
    } else if (block.kind === 'body' && !requestBodies.includes(block.line)) {
      faults.push({ line: block.line, problem: 'opens a json block that is not listed as a body the reader sends, so it may be a response' });
    }
  }
  return { shown, faults: faults.sort((a, b) => a.line - b.line) };
}

/** The faults of `markdown`, each as one line to print, with the page and the line. */
function pageFaults(page: string, markdown: string, requestBodies: readonly number[] = []): string[] {
  return outputOf(markdown, requestBodies).faults.map(({ line, problem }) => `${page}:${line} ${problem}`);
}

const fenced = (tag: string, ...body: string[]) => ['```' + tag, ...body, '```', ''].join('\n');

describe('the shown output checker', () => {
  const TS_EXAMPLE = fenced(
    'typescript',
    "if (aim.checkCapability('db:read')) {",
    "  console.log('db:read is allowed');",
    '}',
    'console.log(`Trust: ${trust.overall}`);',
    "console.log('Score:', trust.overall);",
    "console.log('half ' + 'a line');",
    "// console.log('a commented call');",
    "logger.console.log('another object');",
  );
  const PY_EXAMPLE = fenced(
    'python',
    'print("db:read is allowed")',
    'print(f"Trust: {score}")',
    'print("Trust: %s" % score)',
    '# print("a commented call")',
    'pprint("another function")',
  );
  const after = (example: string, ...output: string[]) => `### Example\n\n${example}\nExpected output:\n\n${fenced('', ...output)}`;

  it('holds a line the example right above prints as one fixed literal', () => {
    expect(pageFaults('x.md', after(TS_EXAMPLE, 'db:read is allowed'))).toEqual([]);
    expect(pageFaults('x.md', after(PY_EXAMPLE, 'db:read is allowed'))).toEqual([]);
    expect(outputOf(after(TS_EXAMPLE, '', '  db:read is allowed'), []).shown).toEqual([
      { line: 18, text: 'db:read is allowed', heading: 'Example', printedAt: 5 },
    ]);
  });

  it('refuses a line with a computed value, a second argument, a joined literal, a commented call or another callee', () => {
    const refused = (example: string, output: string) => pageFaults('x.md', after(example, output));
    for (const output of ['Trust: 0.72', 'Score: 0.72', 'Score:', 'half a line', 'half', 'a commented call', 'another object']) {
      expect(refused(TS_EXAMPLE, output)).toEqual([
        `x.md:17 shows the output ${JSON.stringify(output)}, which the typescript example at line 3 does not print as fixed text`,
      ]);
    }
    for (const output of ['Trust: 0.72', 'Trust: {score}', 'Trust: %s', 'a commented call', 'another function']) {
      expect(refused(PY_EXAMPLE, output)).toEqual([
        `x.md:14 shows the output ${JSON.stringify(output)}, which the python example at line 3 does not print as fixed text`,
      ]);
    }
  });

  it('does not read a print call in one language as the other', () => {
    expect(pageFaults('x.md', after(fenced('python', "console.log('made up')"), 'made up'))).toHaveLength(1);
    expect(pageFaults('x.md', after(fenced('typescript', "print('made up')"), 'made up'))).toHaveLength(1);
  });

  it('refuses every line of output that follows a command, a policy file or nothing', () => {
    const command = fenced('bash', 'opena2a identity trust');
    expect(pageFaults('x.md', after(command, 'Trust Score: 0.85 (strong)', '', 'Factors:'))).toEqual([
      'x.md:10 shows the output "Trust Score: 0.85 (strong)", and the block right above it is not an example that prints it',
      'x.md:12 shows the output "Factors:", and the block right above it is not an example that prints it',
    ]);
    expect(pageFaults('x.md', after(fenced('yaml', 'version: "1.0"'), 'Policy loaded'))).toHaveLength(1);
    expect(pageFaults('x.md', `Expected output:\n\n${fenced('', 'ALLOWED: file:read')}`)).toHaveLength(1);
  });

  it('takes the example from the same heading only, and from right above', () => {
    const output = `Expected output:\n\n${fenced('', 'db:read is allowed')}`;
    expect(pageFaults('x.md', `${TS_EXAMPLE}\n## Next\n\n${output}`)).toHaveLength(1);
    expect(pageFaults('x.md', `${TS_EXAMPLE}\n${fenced('bash', 'node example.js')}\n${output}`)).toHaveLength(1);
    expect(pageFaults('x.md', `${TS_EXAMPLE}\n${output}\n${output}`)).toHaveLength(1);
  });

  it('reads a block as output by its tag alone, with no Expected output line', () => {
    for (const tag of ['', 'text', 'txt', 'console', 'output', 'TEXT']) {
      expect(pageFaults('x.md', `You should see:\n\n${fenced(tag, 'DENIED: network:fetch')}`)).toEqual([
        'x.md:4 shows the output "DENIED: network:fetch", and the block right above it is not an example that prints it',
      ]);
    }
    expect(pageFaults('x.md', `${TS_EXAMPLE}\n${fenced('text', 'db:read is allowed')}`)).toEqual([]);
  });

  it('reads the first block after an Expected output line as output, whatever its tag', () => {
    for (const tag of ['bash', 'json', 'yaml', 'typescript', 'log']) {
      expect(pageFaults('x.md', `Expected output in strict mode:\n\n${fenced(tag, 'made up')}`, [3])).toEqual([
        'x.md:4 shows the output "made up", and the block right above it is not an example that prints it',
      ]);
    }
  });

  it('refuses an Expected output line with no block before the next heading or the end', () => {
    const fault = 'says "Expected output" and no block follows it';
    expect(pageFaults('x.md', 'Expected output:\n\nTrust Score: 0.85\n')).toEqual([`x.md:1 ${fault}`]);
    expect(pageFaults('x.md', `Expected output:\n\n## Next\n\n${fenced('bash', 'ls')}`)).toEqual([`x.md:1 ${fault}`]);
    expect(pageFaults('x.md', `Expected output:\n\nExpected output:\n\n${fenced('', '')}`)).toEqual([`x.md:1 ${fault}`]);
  });

  it('refuses a tag it does not know, a prompt in a command, a json block not listed and an open block', () => {
    expect(pageFaults('x.md', fenced('log', 'made up'))).toEqual(['x.md:1 opens a block tagged "log", which cannot be told from shown output']);
    expect(pageFaults('x.md', fenced('bash', '$ opena2a identity trust', 'Trust Score: 0.85'))).toEqual([
      'x.md:2 shows a command under a `$ ` prompt, so the lines beside it read as its output',
    ]);
    const body = fenced('json', '{"executionMode": "review"}');
    expect(pageFaults('x.md', `Text.\n\n${body}`)).toEqual([
      'x.md:3 opens a json block that is not listed as a body the reader sends, so it may be a response',
    ]);
    expect(pageFaults('x.md', `Text.\n\n${body}`, [3])).toEqual([]);
    expect(pageFaults('x.md', 'Text.\n\n```bash\nls\n')).toEqual(['x.md:3 opens a block that is never closed']);
  });

  it('finds no fault in commands, policy files and examples that show no output', () => {
    const doc = `# Title\n\n${fenced('yaml', 'version: "1.0"')}\n${fenced('bash', 'opena2a identity check db:read', 'echo "$HOME"')}\n${TS_EXAMPLE}\n${PY_EXAMPLE}`;
    expect(outputOf(doc, [])).toEqual({ shown: [], faults: [] });
  });
});

/**
 * The listing: every line of the fenced blocks that follow a line matching
 * `^Expected output` in the page, run on the page while it still showed the
 * trust score of Step 5 and the `Trust:` line of the TypeScript example. The
 * listing gave three blocks (lines 79 to 89, 144 to 146 and 200 to 201); the
 * blank line 80 shows nothing and has no row.
 *
 *   - `was`: the line of the page the listing read the text on;
 *   - `text`: the line shown, trimmed;
 *   - `under`: the heading it was shown under; the block right above the
 *     output under that heading is the bash command `opena2a identity trust`
 *     for Step 5, and the example for TypeScript and Python;
 *   - `now`: where the page shows the line today and the line of the example's
 *     call that prints it, or null for a line nothing here can show, which the
 *     page no longer shows.
 */
interface Listed {
  was: number;
  text: string;
  under: string;
  now: { line: number; printedAt: number } | null;
}

const STEP_5 = 'Step 5: Verify Trust Score Improvement';
const LISTED: readonly Listed[] = [
  { was: 79, text: 'Trust Score: 0.85 (strong)', under: STEP_5, now: null },
  { was: 81, text: 'Factors:', under: STEP_5, now: null },
  { was: 82, text: 'Identity Strength:      10/15  (Ed25519 key present)', under: STEP_5, now: null },
  { was: 83, text: 'Capability Compliance:  15/15  (policy loaded, enforced)', under: STEP_5, now: null },
  { was: 84, text: 'Audit Completeness:     10/15  (log active, events present)', under: STEP_5, now: null },
  { was: 85, text: 'MCP Attestation:        10/10  (2 tools verified)', under: STEP_5, now: null },
  { was: 86, text: 'Policy Adherence:       10/10  (no violations)', under: STEP_5, now: null },
  { was: 87, text: 'Lifecycle Status:       10/10  (active)', under: STEP_5, now: null },
  { was: 88, text: 'Ownership Verification: 10/15  (key + tool attestation)', under: STEP_5, now: null },
  { was: 89, text: 'Behavioral Analysis:    10/10  (consistent behavior)', under: STEP_5, now: null },
  { was: 144, text: 'db:read is allowed', under: 'TypeScript', now: { line: 130, printedAt: 111 } },
  { was: 145, text: 'network:fetch is denied by policy', under: 'TypeScript', now: { line: 131, printedAt: 119 } },
  { was: 146, text: 'Trust: 0.72', under: 'TypeScript', now: null },
  { was: 200, text: 'db:read is allowed', under: 'Python', now: { line: 187, printedAt: 173 } },
  { was: 201, text: 'network:fetch is denied by policy', under: 'Python', now: { line: 188, printedAt: 181 } },
];

describe('every line of output the capabilities guide shows is one this repository can show', () => {
  let markdown = '';
  let blocks: Block[] = [];
  let shown: Shown[] = [];

  beforeAll(() => {
    markdown = readFileSync(join(REPO_ROOT, PAGE), 'utf8');
    blocks = blocksOf(markdown).blocks;
    shown = outputOf(markdown, REQUEST_BODIES).shown;
  });

  it.each(LISTED)('line $was, "$text": held only when the example above prints it, and shown only when held', (row) => {
    // The route, on the line as the listing read it: the page's own block that stood above the output, then the line.
    const above = blocks.filter((block) => block.heading === row.under && !isOutput(block)).pop();
    expect(above, `a block under "${row.under}"`).toBeDefined();
    const stood = `${fenced(above!.tag, ...above!.body.map((line) => line.text))}\nExpected output:\n\n${fenced('', row.text)}`;
    const verdict = outputOf(stood, []);
    expect(verdict.shown.map((line) => line.text)).toEqual([row.text]);
    expect(verdict.shown[0].printedAt !== null).toBe(row.now !== null);
    expect(verdict.faults).toHaveLength(row.now === null ? 1 : 0);

    // The page today: a held line is shown where the row says, printed by the call the row names; any other is gone.
    const today = shown.filter((line) => line.heading === row.under && line.text === row.text);
    if (row.now) {
      expect(today).toEqual([{ line: row.now.line, text: row.text, heading: row.under, printedAt: row.now.printedAt }]);
    } else {
      expect(today).toEqual([]);
      const inAnyBlock = blocks.flatMap((block) => block.body).filter((line) => line.text.trim() === row.text);
      expect(inAnyBlock).toEqual([]);
    }
  });

  it('shows no line of output beyond the rows held above', () => {
    const held = LISTED.filter((row) => row.now !== null).map((row) => `${row.now!.line} ${row.text}`);
    expect(shown.map((line) => `${line.line} ${line.text}`)).toEqual(held);
  });

  it('has no block the collector cannot classify and no line of output no example prints', () => {
    expect(pageFaults(PAGE, markdown, REQUEST_BODIES)).toEqual([]);
  });
});
