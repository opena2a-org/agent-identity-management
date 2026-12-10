import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * The JSON bodies of the curl commands in README.md and the pages under docs/
 * parse as JSON.
 *
 * Blocks: fenced code blocks tagged bash, sh, shell, console or zsh. Lines
 * ending in a backslash are joined. Each curl command is read as shell words
 * (single quotes, double quotes, backslash escapes), up to the next unquoted
 * newline, `;`, `|` or `&`. The value of each data argument (-d, --data,
 * --data-raw, --data-binary, --json, also written -dVALUE or --data=VALUE)
 * that is one quoted literal starting with { or [ is given to JSON.parse.
 * Nothing is executed.
 *
 * Unreadable bodies: a value built with a variable expansion or command
 * substitution, read from a file or stdin with @, or left unterminated cannot
 * be read without a shell. They are counted and the count is asserted.
 *
 * KNOWN_GAPS lists bodies that do not parse, by file and a short piece of the
 * body's own text (not a line number). An unlisted failure fails, and so does
 * a listed body that now parses or is gone.
 */

interface Gap {
  file: string;
  /** A piece of the body's own text, unique to it within the file. */
  snippet: string;
}

// Empty: every readable body parsed when this test was added.
const KNOWN_GAPS: readonly Gap[] = [

];

/** Bodies that cannot be read without a shell. */
const EXPECTED_UNREADABLE = 8;

const REPO_ROOT = join(__dirname, '..', '..', '..');
const TAGS = new Set(['bash', 'sh', 'shell', 'console', 'zsh']);
const DATA_FLAGS = new Set(['-d', '--data', '--data-raw', '--data-binary', '--json']);

interface Block {
  file: string;
  text: string;
}

interface Word {
  text: string;
  /** Number of quoted segments. */
  quoted: number;
  /** Any text outside quotes. */
  plain: boolean;
  /** $ or backtick outside single quotes. */
  expansion: boolean;
  unterminated: boolean;
}

type Token = Word | { op: string };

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
    const body: string[] = [];
    i++;
    while (i < lines.length) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) break;
      body.push(lines[i]);
      i++;
    }
    i++;
    if (TAGS.has(tag)) blocks.push({ file, text: body.join('\n') });
  }
  return blocks;
}

function allBlocks(): Block[] {
  const files = ['README.md', ...markdownFiles(join(REPO_ROOT, 'docs'), 'docs')];
  const out: Block[] = [];
  for (const f of files) out.push(...shellBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  return out;
}

function tokenize(src: string): Token[] {
  const s = src.replace(/\\\r?\n/g, '');
  const toks: Token[] = [];
  let i = 0;
  let cur: Word | null = null;
  const flush = () => {
    if (cur) toks.push(cur);
    cur = null;
  };
  const word = (): Word => (cur ??= { text: '', quoted: 0, plain: false, expansion: false, unterminated: false });
  while (i < s.length) {
    const c = s[i];
    if (c === '\n' || c === ';' || c === '|' || c === '&' || c === '(' || c === ')') {
      flush();
      toks.push({ op: c });
      i++;
      // here-document: skip its body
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
        const nl = s.indexOf('\n', i);
        const after = nl < 0 ? s.length : nl + 1;
        const re = new RegExp(`^\\s*${m[2]}\\s*$`, 'm');
        const rest = s.slice(after);
        const end = re.exec(rest);
        // keep the rest of the command line, drop the body
        const restOfLine = nl < 0 ? s.slice(i + m[0].length) : s.slice(i + m[0].length, nl);
        const body = end ? after + end.index + end[0].length : s.length;
        s.slice(0, 0);
        return [...toks, ...tokenize(restOfLine), { op: '\n' }, ...tokenize(s.slice(body))];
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
    if (c === '\\' && i + 1 < s.length) {
      w.text += s[i + 1];
      i += 2;
      continue;
    }
    if (c === '$' || c === '`') w.expansion = true;
    w.text += c;
    i++;
  }
  flush();
  return toks;
}

interface Body {
  file: string;
  text: string;
}

/** Reads every data argument of every curl command in the block. */
function curlBodies(file: string, text: string): { bodies: Body[]; unreadable: number } {
  const toks = tokenize(text);
  const bodies: Body[] = [];
  let unreadable = 0;
  let i = 0;
  const isWord = (t: Token): t is Word => 'text' in t;
  while (i < toks.length) {
    const t = toks[i];
    if (!(isWord(t) && t.text === 'curl' && t.quoted === 0)) {
      i++;
      continue;
    }
    i++;
    const args: Word[] = [];
    while (i < toks.length && isWord(toks[i])) args.push(toks[i++] as Word);
    for (let a = 0; a < args.length; a++) {
      const w = args[a];
      let value: Word | null = null;
      if (w.quoted === 0 || !w.plain) {
        if (DATA_FLAGS.has(w.text) && w.quoted === 0) value = args[a + 1] ?? null;
        else if (w.quoted === 0 && w.text.startsWith('--data=')) {
          value = { ...w, text: w.text.slice(7) };
        }
      }
      if (!value && w.quoted === 0 && /^-d./.test(w.text) && !w.text.startsWith('--')) {
        value = { ...w, text: w.text.slice(2) };
      }
      if (!value) continue;
      if (DATA_FLAGS.has(w.text)) a++;
      if (value.expansion || value.unterminated || value.text.startsWith('@')) {
        unreadable++;
        continue;
      }
      if (value.quoted === 1 && !value.plain && /^[{[]/.test(value.text)) {
        bodies.push({ file, text: value.text });
      }
    }
  }
  return { bodies, unreadable };
}

function parses(text: string): boolean {
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

const blocks = allBlocks();
const found: Body[] = [];
let unreadable = 0;
for (const b of blocks) {
  const r = curlBodies(b.file, b.text);
  found.push(...r.bodies);
  unreadable += r.unreadable;
}

describe('curl JSON bodies in the docs parse as JSON', () => {
  it('finds curl bodies', () => {
    expect(found.length).toBeGreaterThan(0);
    console.log(`curl bodies read: ${found.length}, unreadable: ${unreadable}`);
  });

  it('reads a body and refuses a bad one', () => {
    const ok = curlBodies('x', `curl -X POST u \\\n  -H 'A: b' \\\n  -d '{"a": 1}'`);
    expect(ok.bodies.map((b) => b.text)).toEqual(['{"a": 1}']);
    const bad = curlBodies('x', `curl u --data-raw "{\\"a\\": 1,}"`);
    expect(bad.bodies.length).toBe(1);
    expect(parses(bad.bodies[0].text)).toBe(false);
    expect(curlBodies('x', `curl u -d "$BODY" -d @f.json`).unreadable).toBe(2);
  });

  it('the number of bodies read without a shell is as expected', () => {
    expect(unreadable).toBe(EXPECTED_UNREADABLE);
  });

  it('every body parses, except the listed gaps', () => {
    const failing = found.filter((b) => !parses(b.text));
    const unlisted = failing
      .filter((b) => !KNOWN_GAPS.some((g) => g.file === b.file && b.text.includes(g.snippet)))
      .map((b) => `${b.file} :: ${b.text}`);
    const mended = KNOWN_GAPS.filter(
      (g) => !failing.some((b) => b.file === g.file && b.text.includes(g.snippet)),
    ).map((g) => `${g.file} :: ${g.snippet}`);
    if (process.env.DOCS_CURL_PRINT) console.log(JSON.stringify(failing, null, 1));
    expect({ unlisted, mended }).toEqual({ unlisted: [], mended: [] });
  });
});
