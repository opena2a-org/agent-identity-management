import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * The JSON bodies of the curl commands in the Markdown under examples/, sdk/
 * and infrastructure/ parse as JSON.
 *
 * tests/docs-curl-json-bodies.test.ts holds README.md and the pages under
 * docs/ to this. A curl command copied from an example's README, an SDK's page
 * or a deployment page whose body is not JSON gets a 400 from the server, and
 * the reader cannot tell whether the tool or the page is at fault. This test
 * reads that Markdown. It only reads text: no curl and no command from a page
 * is ever run.
 *
 * Documents: the tracked Markdown files under examples/, sdk/ and
 * infrastructure/, left out as in tests/outer-markdown-routes.test.ts (the
 * sibling that reads these pages' curl routes): node_modules, build output and
 * virtual environments at any depth, and each CHANGELOG.md.
 *
 * Commands and bodies: the rules of tests/docs-curl-json-bodies.test.ts, which
 * exports nothing (and importing a test file would run its tests a second
 * time), so they are restated here, with the line of each command kept:
 *
 *   - blocks are fenced code blocks (``` or ~~~) tagged bash, sh, shell,
 *     console or zsh;
 *   - a backslash before a newline is dropped, so a command's continuation
 *     lines are joined;
 *   - each curl command is read as shell words (single quotes, double quotes,
 *     backslash escapes), up to the next unquoted newline, `;`, `|`, `&`, `(`
 *     or `)`; a `#` comment is skipped, and so is a here-document's body;
 *   - a data argument is the word after -d, --data, --data-raw, --data-binary
 *     or --json, or the rest of a word -dVALUE or --data=VALUE (whose flag
 *     part is unquoted; unlike the docs test, that flag part does not by
 *     itself stop the rest from counting as one quoted literal);
 *   - a body is meant as JSON when it is one quoted literal starting with {
 *     or [; it is given to JSON.parse;
 *   - a body built with a variable expansion or a command substitution ($ or
 *     a backtick outside single quotes), read from a file or stdin (@file,
 *     @-), or left with an unterminated quote cannot be read without a shell.
 *     Such bodies are counted, and the count is asserted.
 *
 * KNOWN_GAPS lists the bodies that did not parse when this test was added, by
 * file and the line the curl command starts on, with what is wrong in a few
 * words (only file and line are matched). The Markdown is left as it is here;
 * the list is the hand-over. An unlisted failure fails, and so does a listed
 * entry whose body now parses or is gone, so the list only shrinks. Set
 * EXAMPLES_CURL_JSON_PRINT=1 to print every failing body.
 */

/** A curl body that does not parse. Remove the entry when it is mended. */
interface Gap {
  file: string;
  /** Line (1-based) of the Markdown file the curl command starts on. */
  line: number;
  /** What is wrong with the body, in a few words. */
  problem: string;
}

/** Empty: every readable body parsed when this test was added. */
const KNOWN_GAPS: readonly Gap[] = [];

/** Bodies that cannot be read without a shell; none when this test was added. */
const EXPECTED_UNREADABLE = 0;

const REPO_ROOT = join(__dirname, '..', '..', '..');

// --- The documents (as in tests/outer-markdown-routes.test.ts) ---

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;
const WALKED_ROOTS = /^(?:examples|sdk|infrastructure)\//;

/** The tracked Markdown files this test reads. */
function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter(
      (p) =>
        WALKED_ROOTS.test(p) &&
        /\.(md|markdown|mdx)$/i.test(p) &&
        !LEFT_OUT_DIR.test(p) &&
        posix.basename(p) !== 'CHANGELOG.md',
    )
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

// --- Blocks, words and bodies (as in tests/docs-curl-json-bodies.test.ts) ---

const TAGS = new Set(['bash', 'sh', 'shell', 'console', 'zsh']);
const DATA_FLAGS = new Set(['-d', '--data', '--data-raw', '--data-binary', '--json']);

interface Block {
  file: string;
  /** Line (1-based) of the Markdown file the block's first line stands on. */
  firstLine: number;
  text: string;
}

interface Word {
  text: string;
  /** Number of quoted segments. */
  quoted: number;
  /** Any text outside quotes. */
  plain: boolean;
  /** Number of characters outside quotes at the word's start, before its first quote. */
  leadingPlain: number;
  /** Any text outside quotes after the first quoted segment. */
  plainAfterQuote: boolean;
  /** $ or backtick outside single quotes. */
  expansion: boolean;
  unterminated: boolean;
  /** Line (0-based) within the block the word starts on. */
  line: number;
}

type Token = Word | { op: string };

const isWord = (t: Token): t is Word => 'text' in t;

function shellBlocks(file: string, markdown: string): Block[] {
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
    if (TAGS.has(tag)) blocks.push({ file, firstLine: start + 2, text: body.join('\n') });
  }
  return blocks;
}

/**
 * The block's text with each backslash-newline dropped, and for each index of
 * that text the line (0-based) of the original block it came from.
 */
function joinContinuations(src: string): { s: string; lineOf: number[] } {
  let s = '';
  const lineOf: number[] = [];
  let line = 0;
  for (let i = 0; i < src.length; i++) {
    const c = src[i];
    if (c === '\\') {
      const nl = src[i + 1] === '\r' && src[i + 2] === '\n' ? 2 : src[i + 1] === '\n' ? 1 : 0;
      if (nl > 0) {
        i += nl;
        line++;
        continue;
      }
    }
    s += c;
    lineOf.push(line);
    if (c === '\n') line++;
  }
  lineOf.push(line);
  return { s, lineOf };
}

function tokenize(src: string): Token[] {
  const { s, lineOf } = joinContinuations(src);
  const toks: Token[] = [];
  let i = 0;
  let cur: Word | null = null;
  /** Delimiters of the here-documents whose bodies start after the next newline. */
  const pendingHereDocs: string[] = [];
  const flush = () => {
    if (cur) toks.push(cur);
    cur = null;
  };
  const word = (): Word =>
    (cur ??= { text: '', quoted: 0, plain: false, leadingPlain: 0, plainAfterQuote: false, expansion: false, unterminated: false, line: lineOf[i] });
  while (i < s.length) {
    const c = s[i];
    if (c === '\n' || c === ';' || c === '|' || c === '&' || c === '(' || c === ')') {
      flush();
      toks.push({ op: c });
      i++;
      if (c === '\n') {
        // A here-document's body: skip its lines up to and including the delimiter line.
        while (pendingHereDocs.length > 0) {
          const delim = pendingHereDocs.shift()!;
          const end = new RegExp(`^\\s*${delim}\\s*$`, 'm').exec(s.slice(i));
          if (!end) {
            i = s.length;
            break;
          }
          i += end.index + end[0].length;
          if (s[i] === '\n') i++;
        }
      }
      continue;
    }
    if (c === ' ' || c === '\t' || c === '\r') {
      flush();
      i++;
      continue;
    }
    if (c === '#' && !cur) {
      while (i < s.length && s[i] !== '\n') i++;
      continue;
    }
    if (c === '<' && s.startsWith('<<', i)) {
      flush();
      const m = /^<<-?\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)\1/.exec(s.slice(i));
      if (m) {
        toks.push({ op: '<<' });
        pendingHereDocs.push(m[2]);
        i += m[0].length;
        continue;
      }
      i += 2;
      continue;
    }
    if (c === "'") {
      const w = word();
      const end = s.indexOf("'", i + 1);
      w.quoted++;
      if (end < 0) {
        w.unterminated = true;
        w.text += s.slice(i + 1);
        i = s.length;
      } else {
        w.text += s.slice(i + 1, end);
        i = end + 1;
      }
      continue;
    }
    if (c === '"') {
      const w = word();
      w.quoted++;
      i++;
      let closed = false;
      while (i < s.length) {
        const d = s[i];
        if (d === '"') {
          closed = true;
          i++;
          break;
        }
        if (d === '\\' && i + 1 < s.length) {
          const n = s[i + 1];
          if ('"\\$`'.includes(n)) w.text += n;
          else w.text += d + n;
          i += 2;
          continue;
        }
        if (d === '$' || d === '`') w.expansion = true;
        w.text += d;
        i++;
      }
      if (!closed) w.unterminated = true;
      continue;
    }
    const w = word();
    w.plain = true;
    if (w.quoted > 0) w.plainAfterQuote = true;
    if (c === '\\' && i + 1 < s.length) {
      w.text += s[i + 1];
      if (w.quoted === 0) w.leadingPlain++;
      i += 2;
      continue;
    }
    if (c === '$' || c === '`') w.expansion = true;
    w.text += c;
    if (w.quoted === 0) w.leadingPlain++;
    i++;
  }
  flush();
  return toks;
}

interface Body {
  file: string;
  /** Line (1-based) of the Markdown file the curl command starts on. */
  line: number;
  text: string;
}

/**
 * Reads every data argument of every curl command in a block's text. `firstLine`
 * is the line of the Markdown file the text's first line stands on.
 */
function curlBodies(file: string, text: string, firstLine = 1): { bodies: Body[]; unreadable: Body[] } {
  const toks = tokenize(text);
  const bodies: Body[] = [];
  const unreadable: Body[] = [];
  let i = 0;
  while (i < toks.length) {
    const t = toks[i];
    if (!(isWord(t) && t.text === 'curl' && t.quoted === 0)) {
      i++;
      continue;
    }
    const line = firstLine + t.line;
    i++;
    const args: Word[] = [];
    while (i < toks.length && isWord(toks[i])) args.push(toks[i++] as Word);
    for (let a = 0; a < args.length; a++) {
      const w = args[a];
      let value: Word | null = null;
      // The flag itself is unquoted text at the word's start.
      const attached = (prefix: string): Word | null =>
        w.text.startsWith(prefix) && w.text.length > prefix.length && w.leadingPlain >= prefix.length
          ? { ...w, text: w.text.slice(prefix.length), plain: w.quoted === 0 || w.leadingPlain > prefix.length || w.plainAfterQuote }
          : null;
      if (w.quoted === 0 && DATA_FLAGS.has(w.text)) {
        value = args[a + 1] ?? null;
        a++;
      } else {
        // `--data=VALUE` and `-dVALUE`. The docs test reads these too, but there the flag's
        // own unquoted text marks the value as not one quoted literal, so `-d'{...}'` is never
        // parsed; here only unquoted text after the flag does.
        value = attached('--data=') ?? attached('-d');
      }
      if (!value) continue;
      if (value.expansion || value.unterminated || value.text.startsWith('@')) {
        unreadable.push({ file, line, text: value.text });
        continue;
      }
      if (value.quoted === 1 && !value.plain && /^[{[]/.test(value.text)) {
        bodies.push({ file, line, text: value.text });
      }
    }
  }
  return { bodies, unreadable };
}

/** JSON.parse's message for a body that does not parse, else null. */
function parseError(text: string): string | null {
  try {
    JSON.parse(text);
    return null;
  } catch (e) {
    return e instanceof Error ? e.message : String(e);
  }
}

const keyOf = (file: string, line: number) => `${file}:${line}`;

/** The failing bodies, and how they compare with the list. */
function checkBodies(bodies: readonly Body[], gaps: readonly Gap[]) {
  const failing = new Map<string, string>();
  for (const b of bodies) {
    const err = parseError(b.text);
    if (err !== null) failing.set(keyOf(b.file, b.line), `${err} :: ${b.text}`);
  }
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.line)));
  return {
    failing: [...failing.keys()],
    unlisted: [...failing].filter(([k]) => !listed.has(k)).map(([k, m]) => `${k}  ${m}`),
    mended: gaps.filter((g) => !failing.has(keyOf(g.file, g.line))).map((g) => `${keyOf(g.file, g.line)}  ${g.problem}`),
  };
}

describe('curl JSON bodies in the Markdown under examples/, sdk/ and infrastructure/ parse as JSON', () => {
  const files = documents();
  const bodies: Body[] = [];
  const unreadable: Body[] = [];
  for (const f of files) {
    for (const b of shellBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8'))) {
      const r = curlBodies(b.file, b.text, b.firstLine);
      bodies.push(...r.bodies);
      unreadable.push(...r.unreadable);
    }
  }

  it('finds Markdown files and curl bodies in them', () => {
    console.log(`${files.length} Markdown files walked, ${bodies.length} curl bodies read, ${unreadable.length} unreadable; gaps listed: ${KNOWN_GAPS.length}`);
    expect(files.length).toBeGreaterThan(0);
    expect(files.some((f) => f.startsWith('examples/'))).toBe(true);
    expect(files.some((f) => f.startsWith('sdk/'))).toBe(true);
    expect(files.some((f) => f.startsWith('infrastructure/'))).toBe(true);
    expect(bodies.length).toBeGreaterThan(0);
  });

  it('reports a made-up command with a broken body, at its line, and not one with a good body', () => {
    const page = [
      'curl -X POST http://localhost:8080/api/v1/x \\',
      "  -H 'Content-Type: application/json' \\",
      `  -d '{"name": "good", "tags": ["a"]}'`,
      'echo between',
      'curl http://localhost:8080/api/v1/y \\',
      `  --data-raw "{\\"name\\": \\"broken\\",}"`,
    ].join('\n');
    const read = curlBodies('examples/made-up.md', page, 10);
    expect(read.bodies).toEqual([
      { file: 'examples/made-up.md', line: 10, text: '{"name": "good", "tags": ["a"]}' },
      { file: 'examples/made-up.md', line: 14, text: '{"name": "broken",}' },
    ]);
    const result = checkBodies(read.bodies, []);
    expect(result.failing).toEqual(['examples/made-up.md:14']);
    expect(result.unlisted).toHaveLength(1);
    expect(result.unlisted[0]).toMatch(/^examples\/made-up\.md:14 /);
    // Listed, the broken body passes; a listed entry whose body parses is reported as mended.
    expect(checkBodies(read.bodies, [{ file: 'examples/made-up.md', line: 14, problem: 'trailing comma' }])).toMatchObject({ unlisted: [], mended: [] });
    expect(checkBodies(read.bodies, [{ file: 'examples/made-up.md', line: 10, problem: 'none' }]).mended).toEqual(['examples/made-up.md:10  none']);
  });

  it('reads the flag forms the docs test reads, and counts bodies a shell would have to build', () => {
    const forms = curlBodies('x.md', `curl u --json '[1]' --data-binary '{"b": 2}' --data='{"c": 3}' -d'{"d": 4}' --data "{\\"e\\": 5}"`);
    expect(forms.bodies.map((b) => b.text)).toEqual(['[1]', '{"b": 2}', '{"c": 3}', '{"d": 4}', '{"e": 5}']);
    // Unquoted text beside the literal: not one quoted literal, so not read as JSON.
    expect(curlBodies('x.md', `curl u -d'{"a": 1}'x --data={"b":2} -d x'{"c": 3}'`).bodies).toEqual([]);
    const shell = curlBodies('x.md', `curl u -d "$BODY" -d @f.json -d "{\\"id\\": \\"$ID\\"}" -d '{"open": 1`);
    expect(shell.bodies).toEqual([]);
    expect(shell.unreadable).toHaveLength(4);
    // Not curl's own arguments: a quoted "curl", a comment, a here-document's body, another command.
    const other = curlBodies('x.md', [`echo "curl" -d '{bad'`, `# curl u -d '{bad'`, 'cat <<EOF', `curl u -d '{bad'`, 'EOF', `curl u | jq -d '{bad'`].join('\n'));
    expect(other).toEqual({ bodies: [], unreadable: [] });
  });

  it('the number of bodies that cannot be read without a shell is as expected', () => {
    expect(unreadable.map((b) => `${keyOf(b.file, b.line)}  ${b.text}`)).toHaveLength(EXPECTED_UNREADABLE);
  });

  it('the gap list names each command once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.line));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
  });

  it('every body parses, except the listed gaps, and no listed gap is mended', () => {
    const { failing, unlisted, mended } = checkBodies(bodies, KNOWN_GAPS);
    if (process.env.EXAMPLES_CURL_JSON_PRINT) console.log(JSON.stringify(failing, null, 1));
    expect({ unlisted, mended }).toEqual({ unlisted: [], mended: [] });
  });
});
