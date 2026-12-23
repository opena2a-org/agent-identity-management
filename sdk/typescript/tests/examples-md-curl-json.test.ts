import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * The JSON bodies of the curl commands in the Markdown under examples/, sdk/
 * and infrastructure/ parse as JSON.
 *
 * tests/docs-curl-json-bodies.test.ts does this for README.md and the pages
 * under docs/. This test carries it to the other ground a reader copies from.
 * The tests it follows export nothing (and importing a test file would run its
 * tests a second time), so their rules are restated here:
 *
 *   - Documents (from tests/outer-markdown-routes.test.ts): the tracked
 *     Markdown files under the three folders, without node_modules, build
 *     output, virtual environments and each CHANGELOG.md.
 *   - Blocks and commands (from tests/docs-curl-json-bodies.test.ts): fenced
 *     code blocks tagged bash, sh, shell, console or zsh. Lines ending in a
 *     backslash are joined. Each curl command is read as shell words (single
 *     quotes, double quotes, backslash escapes), up to the next unquoted
 *     newline, `;`, `|`, `&` or parenthesis.
 *   - Bodies (from the same test): the value of each data argument (-d, --data,
 *     --data-raw, --data-binary, --json, also written -dVALUE or --data=VALUE)
 *     that is one quoted literal starting with { or [ is given to JSON.parse as
 *     the shell would pass it. A placeholder such as <agent-id> is not excused:
 *     inside a JSON string it parses, bare it does not.
 *   - Unreadable bodies (from the same test): a value built with a variable
 *     expansion or command substitution, read from a file or stdin with @, or
 *     left unterminated cannot be read without a shell. They are counted and
 *     the count is asserted.
 *
 * The test only reads text; no command from a page is ever run.
 *
 * KNOWN_GAPS lists the bodies that do not parse, by file and the line their
 * curl command starts on, with what is wrong in a few words (the words are for
 * the reader; only file and line are matched). An unlisted failure fails,
 * naming its file and line, and so does a listed command whose bodies parse now
 * or that is gone, so the list only shrinks.
 */

interface Gap {
  file: string;
  /** Line (1-based) the curl command starts on. */
  line: number;
  /** What is wrong with the body, in a few words. */
  wrong: string;
}

/** Empty: every readable body parsed when this test was added. */
const KNOWN_GAPS: readonly Gap[] = [];

/** Bodies that cannot be read without a shell. */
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

// --- Blocks, shell words and bodies (as in tests/docs-curl-json-bodies.test.ts, with line numbers) ---

const TAGS = new Set(['bash', 'sh', 'shell', 'console', 'zsh']);
const DATA_FLAGS = new Set(['-d', '--data', '--data-raw', '--data-binary', '--json']);

interface Block {
  /** Line (1-based) of the document the block's first line of text stands on. */
  firstLine: number;
  text: string;
}

function shellBlocks(markdown: string): Block[] {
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
    const body: string[] = [];
    i++;
    const firstLine = i + 1;
    while (i < lines.length) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) break;
      body.push(lines[i]);
      i++;
    }
    i++;
    if (TAGS.has(tag)) blocks.push({ firstLine, text: body.join('\n') });
  }
  return blocks;
}

interface Word {
  text: string;
  /** Line (0-based) within the block the word starts on. */
  line: number;
  /** Number of quoted segments. */
  quoted: number;
  /** The text outside quotes. */
  plain: string;
  /** $ or backtick outside single quotes. */
  expansion: boolean;
  unterminated: boolean;
}

/** A shell word, or null where a command ends. */
type Token = Word | null;

function tokenize(src: string): Token[] {
  // Join continued lines, keeping the line each remaining character stood on.
  let s = '';
  const lineOf: number[] = [];
  for (let k = 0, line = 0; k < src.length; k++) {
    const joined = /^\\\r?\n/.exec(src.slice(k, k + 3));
    if (joined) {
      k += joined[0].length - 1;
      line++;
      continue;
    }
    s += src[k];
    lineOf.push(line);
    if (src[k] === '\n') line++;
  }

  const toks: Token[] = [];
  /** End words of the here-documents opened on the current line. */
  let heredocs: string[] = [];
  let i = 0;
  let cur: Word | null = null;
  const flush = () => {
    if (cur) toks.push(cur);
    cur = null;
  };
  const word = (): Word =>
    (cur ??= { text: '', line: lineOf[i], quoted: 0, plain: '', expansion: false, unterminated: false });
  while (i < s.length) {
    const c = s[i];
    if ('\n;|&()'.includes(c)) {
      flush();
      toks.push(null);
      i++;
      if (c === '\n') {
        // The bodies of here-documents are not commands: skip them.
        for (const end of heredocs) {
          while (i < s.length) {
            const nl = s.indexOf('\n', i);
            const text = s.slice(i, nl < 0 ? s.length : nl);
            i = nl < 0 ? s.length : nl + 1;
            if (text.trim() === end) break;
          }
        }
        heredocs = [];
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
    if (s.startsWith('<<', i)) {
      flush();
      const m = /^<<-?[ \t]*(['"]?)([A-Za-z_][A-Za-z0-9_]*)\1/.exec(s.slice(i));
      if (m) heredocs.push(m[2]);
      i += m ? m[0].length : 2;
      continue;
    }
    const w = word();
    if (c === "'") {
      w.quoted++;
      const end = s.indexOf("'", i + 1);
      if (end < 0) w.unterminated = true;
      w.text += s.slice(i + 1, end < 0 ? s.length : end);
      i = end < 0 ? s.length : end + 1;
      continue;
    }
    if (c === '"') {
      w.quoted++;
      i++;
      while (i < s.length && s[i] !== '"') {
        if (s[i] === '\\' && i + 1 < s.length) {
          w.text += '"\\$`'.includes(s[i + 1]) ? s[i + 1] : s[i] + s[i + 1];
          i += 2;
          continue;
        }
        if (s[i] === '$' || s[i] === '`') w.expansion = true;
        w.text += s[i++];
      }
      if (i >= s.length) w.unterminated = true;
      i++;
      continue;
    }
    if (c === '\\' && i + 1 < s.length) {
      w.text += s[i + 1];
      w.plain += s[i + 1];
      i += 2;
      continue;
    }
    if (c === '$' || c === '`') w.expansion = true;
    w.text += c;
    w.plain += c;
    i++;
  }
  flush();
  return toks;
}

interface Body {
  file: string;
  /** Line (1-based) the curl command starts on. */
  line: number;
  text: string;
}

interface Read {
  /** Number of curl commands. */
  commands: number;
  bodies: Body[];
  /** `file:line` of the command of each body that cannot be read without a shell. */
  unreadable: string[];
}

/** The value `w` carries behind a flag written into the same word (-dVALUE, --data=VALUE), or null. */
function gluedValue(w: Word): Word | null {
  const flag = ['--data=', '-d'].find((f) => w.plain.startsWith(f) && w.text.startsWith(f) && w.text !== f);
  if (!flag) return null;
  return { ...w, text: w.text.slice(flag.length), plain: w.plain.slice(flag.length) };
}

/** Reads every data argument of every curl command in the document's shell blocks. */
function curlBodies(file: string, markdown: string): Read {
  const out: Read = { commands: 0, bodies: [], unreadable: [] };
  for (const block of shellBlocks(markdown)) {
    const toks = tokenize(block.text);
    for (let i = 0; i < toks.length; i++) {
      const curl = toks[i];
      if (!curl || curl.text !== 'curl' || curl.quoted > 0) continue;
      out.commands++;
      const line = block.firstLine + curl.line;
      for (let w = toks[i + 1]; w; w = toks[++i + 1]) {
        let value: Word | null;
        if (w.quoted === 0 && DATA_FLAGS.has(w.text)) {
          value = toks[i + 2] ?? null;
          if (value) i++;
        } else {
          value = gluedValue(w);
        }
        if (!value) continue;
        if (value.expansion || value.unterminated || value.text.startsWith('@')) {
          out.unreadable.push(key(file, line));
        } else if (value.quoted === 1 && value.plain === '' && /^[{[]/.test(value.text)) {
          out.bodies.push({ file, line, text: value.text });
        }
      }
    }
  }
  return out;
}

// --- The check ---

const key = (file: string, line: number) => `${file}:${line}`;

/** The parser's message for a body that does not parse, or null when it parses. */
function parseError(text: string): string | null {
  try {
    JSON.parse(text);
    return null;
  } catch (e) {
    return e instanceof Error ? e.message : String(e);
  }
}

/** The failing bodies the list does not name, and the list's entries that are no longer a gap. */
function compareWithList(bodies: readonly Body[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const failing = bodies.flatMap((b) => {
    const error = parseError(b.text);
    return error === null ? [] : [{ at: key(b.file, b.line), error }];
  });
  const listed = list.map((g) => key(g.file, g.line));
  return {
    unlisted: failing
      .filter((f) => !listed.includes(f.at))
      .map((f) => `${f.at} curl body does not parse as JSON: ${f.error}`),
    mended: listed
      .filter((at) => !failing.some((f) => f.at === at))
      .map((at) => `${at}: no curl body that fails to parse starts here; remove the entry`),
  };
}

describe('the curl body checker', () => {
  const page = (...commands: string[]) => commands.map((c) => `Text.\n\n\`\`\`bash\n${c}\n\`\`\`\n`).join('');
  const texts = (command: string) => curlBodies('made-up.md', page(command)).bodies.map((b) => b.text);

  it('reports a made-up command with a broken body by file and line, and not one with a good body', () => {
    const doc = page(
      `curl -X POST http://localhost:8080/x \\\n  -H 'Content-Type: application/json' \\\n  -d '{"a": 1}'`,
      `echo first\ncurl -X POST http://localhost:8080/x \\\n  -d '{\n  "a": 1,\n}'`,
    );
    const { bodies } = curlBodies('made-up.md', doc);
    expect(bodies.map((b) => b.line)).toEqual([4, 12]);
    const { unlisted, mended } = compareWithList(bodies, []);
    expect(unlisted).toHaveLength(1);
    expect(unlisted[0]).toMatch(/^made-up\.md:12 curl body does not parse as JSON: \S/);
    expect(mended).toEqual([]);
  });

  it('tolerates a listed gap, and reports a listed one that parses and a listed one that is gone', () => {
    const { bodies } = curlBodies('made-up.md', page(`curl u -d '{"a": 1,}'`, `curl u -d '{"a": 1}'`));
    const gap = (line: number): Gap => ({ file: 'made-up.md', line, wrong: 'trailing comma' });
    expect(bodies.map((b) => b.line)).toEqual([4, 9]);
    const { unlisted, mended } = compareWithList(bodies, [gap(4), gap(9), gap(40)]);
    expect(unlisted).toEqual([]);
    expect(mended.map((m) => m.split(': ')[0])).toEqual(['made-up.md:9', 'made-up.md:40']);
  });

  it('reads each data flag, both kinds of quotes and a value written into the flag', () => {
    for (const flag of DATA_FLAGS) expect(texts(`curl u ${flag} '{"a": 1}' -s`)).toEqual(['{"a": 1}']);
    expect(texts(`curl u -d'{"a": 1}'`)).toEqual(['{"a": 1}']);
    expect(texts(`curl u --data='[1]'`)).toEqual(['[1]']);
    expect(texts(`curl u --json "{\\"a\\": 1}" | jq .`)).toEqual(['{"a": 1}']);
    expect(texts(`curl u -d '{"a": 1}' && curl v -d '{"b": 2}'`)).toEqual(['{"a": 1}', '{"b": 2}']);
  });

  it('leaves out a form body, another command, a comment and a here-document', () => {
    expect(texts(`curl u -d 'a=1&b=2'`)).toEqual([]);
    expect(texts(`other -d '{"a": 1,}'`)).toEqual([]);
    expect(texts(`# curl u -d '{"a": 1,}'`)).toEqual([]);
    expect(texts(`cat <<'EOF'\ncurl u -d '{"a": 1,}'\nEOF\ncurl u -d '{"b": 2}'`)).toEqual(['{"b": 2}']);
  });

  it('counts a body that needs a shell as unreadable, and does not excuse a bare placeholder', () => {
    const doc = page(`curl u -d "$BODY" -d @f.json -d '{"a": "'"$ID"'"}'\ncurl v -d '{"a": 1`);
    expect(curlBodies('made-up.md', doc)).toMatchObject({
      bodies: [],
      unreadable: ['made-up.md:4', 'made-up.md:4', 'made-up.md:4', 'made-up.md:5'],
    });
    const placeholders = curlBodies('made-up.md', page(`curl u -d '{"a": "<id>"}'`, `curl u -d '{"a": <id>}'`));
    expect(compareWithList(placeholders.bodies, []).unlisted).toHaveLength(1);
  });
});

describe('curl JSON bodies in the examples, sdk and infrastructure Markdown parse as JSON', () => {
  const files = documents();
  const read = files.map((f) => curlBodies(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const commands = read.reduce((n, r) => n + r.commands, 0);
  const bodies = read.flatMap((r) => r.bodies);
  const unreadable = read.flatMap((r) => r.unreadable);

  it('finds Markdown files in the three folders and curl commands in them', () => {
    console.log(
      `${files.length} Markdown files walked, ${commands} curl commands found; ` +
        `JSON bodies read: ${bodies.length}, unreadable: ${unreadable.length}; gaps listed: ${KNOWN_GAPS.length}`,
    );
    for (const root of ['examples/', 'sdk/', 'infrastructure/']) {
      expect(files.filter((f) => f.startsWith(root)).length, `Markdown files under ${root}`).toBeGreaterThan(0);
    }
    expect(commands).toBeGreaterThan(0);
  });

  it('the number of bodies that cannot be read without a shell is as expected', () => {
    expect(unreadable.length, unreadable.join('\n')).toBe(EXPECTED_UNREADABLE);
  });

  it('the gap list names each command once', () => {
    const keys = KNOWN_GAPS.map((g) => key(g.file, g.line));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
  });

  it('every body parses, except the listed gaps, and no listed gap is stale', () => {
    expect(compareWithList(bodies, KNOWN_GAPS)).toEqual({ unlisted: [], mended: [] });
  });
});
