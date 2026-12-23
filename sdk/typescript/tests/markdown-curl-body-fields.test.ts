import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every top-level key of the JSON body a curl command in the Markdown sends is
 * a field the backend's handler reads.
 *
 * tests/docs-curl-json-bodies.test.ts and tests/examples-md-curl-json.test.ts
 * hold that these bodies parse. A body that parses can still carry a key the
 * server drops without a word: the reader gets a success answer and the
 * setting was never applied. The tests this one follows export nothing (and
 * importing a test file would run its tests a second time), so the readers it
 * needs are repeated here.
 *
 * THE COMMANDS. The tracked Markdown files at the root and under docs/,
 * examples/, sdk/, infrastructure/, apps/ and tests/, without node_modules and
 * build output. Each curl command in a fenced block tagged as shell (or not
 * tagged) or in an inline code span is read as shell words, as in
 * tests/examples-md-curl-json.test.ts. A command whose data is a form
 * (name=value) sends no JSON body and is left out. A shell variable inside a
 * JSON string leaves the body readable, since the keys are still written out.
 *
 * THE ROUTE. Method and path are matched to the routes apps/backend/cmd/server
 * registers, read from the Go source as in
 * tests/web-app-api-routes-registered.test.ts, and the registered handler is
 * followed to its function.
 *
 * THE STRUCT. In the handler, and in the functions of the backend it hands its
 * fiber.Ctx to, the decodes of the request body are looked for:
 * c.Bind().JSON/Body(&req), json.Unmarshal(c.Body(), &req),
 * utils.UnmarshalFlexibleJSON(c.Body(), &req), which turns snake_case keys
 * into camelCase first, and a helper that is given c.Body() and &req and
 * decodes the one into the other. The keys the handler reads are the JSON
 * names of that struct's fields, embedded structs included. A key must be
 * written as the tag is. A handler that never touches the body reads no key.
 *
 * Only top-level keys are checked. Nothing is run and nothing is sent.
 *
 * UNREAD_KEYS lists the keys sent today that the handler does not read, and
 * CANNOT_TELL the commands this test cannot decide. The Markdown and the
 * backend are left as they are; the lists are the hand-over. In both an
 * unlisted finding fails, and so does an entry that no longer applies, so the
 * lists only shrink. When an edit moves a listed command, correct its line.
 */

/** A key a documented command sends and the handler does not read. */
interface UnreadKey {
  file: string;
  /** Line (1-based) the curl command starts on. */
  line: number;
  /** Method and path; a variable or placeholder segment is written :param. */
  route: string;
  key: string;
  /** For the reader; not matched. */
  reason: string;
}

/** A command with a JSON body that this test cannot decide. */
interface Undecided {
  file: string;
  /** Line (1-based) the curl command starts on. */
  line: number;
  /** Method and path; a variable or placeholder segment is written :param. */
  route: string;
  /** For the reader; not matched. */
  reason: string;
}

const UNREAD_KEYS: readonly UnreadKey[] = [
  {
    file: 'docs/guides/A2A.md',
    line: 107,
    route: 'POST /api/v1/mcp-servers',
    key: 'displayName',
    reason: 'an MCP server is registered with a name only; the request has no display name',
  },
  {
    file: 'docs/guides/A2A.md',
    line: 107,
    route: 'POST /api/v1/mcp-servers',
    key: 'tools',
    reason: 'the request has capabilities, not tools',
  },
  {
    file: 'docs/guides/PQC.md',
    line: 209,
    route: 'POST /api/v1/agents',
    key: 'pqcPublicKey',
    reason: 'a PQC key is registered with POST /api/v1/agents/:id/pqc-key, not on create',
  },
  {
    file: 'docs/guides/PQC.md',
    line: 209,
    route: 'POST /api/v1/agents',
    key: 'pqcKeyAlgorithm',
    reason: 'a PQC key is registered with POST /api/v1/agents/:id/pqc-key, not on create',
  },
  {
    file: 'docs/guides/PQC.md',
    line: 209,
    route: 'POST /api/v1/agents',
    key: 'hybridModeEnabled',
    reason: 'hybrid mode is set with POST /api/v1/agents/:id/hybrid-mode, not on create',
  },
  {
    file: 'docs/guides/PQC.md',
    line: 229,
    route: 'POST /api/v1/agents/:param/verify',
    key: 'challenge',
    reason: 'the handler marks the agent verified for a manager and reads no body',
  },
  {
    file: 'docs/guides/PQC.md',
    line: 229,
    route: 'POST /api/v1/agents/:param/verify',
    key: 'signature',
    reason: 'the handler marks the agent verified for a manager and reads no body',
  },
  {
    file: 'docs/guides/PQC.md',
    line: 229,
    route: 'POST /api/v1/agents/:param/verify',
    key: 'pqcSignature',
    reason: 'the handler marks the agent verified for a manager and reads no body',
  },
  {
    file: 'docs/guides/QUICK_START.md',
    line: 124,
    route: 'POST /api/v1/agents',
    key: 'type',
    reason: 'the field is agentType',
  },
  {
    file: 'docs/tutorials/api-quickstart.md',
    line: 66,
    route: 'POST /api/v1/agents/:param/verify-capability',
    key: 'risk_level',
    reason: 'the field is riskLevel, and this handler does not turn snake_case into camelCase',
  },
  {
    file: 'docs/tutorials/mcp-registration.md',
    line: 129,
    route: 'POST /api/v1/mcp-servers/:param/attest',
    key: 'public_key',
    reason: 'the request is attestation and signature; it carries no public key',
  },
  {
    file: 'docs/tutorials/mcp-registration.md',
    line: 129,
    route: 'POST /api/v1/mcp-servers/:param/attest',
    key: 'attestation_data',
    reason: 'the field is attestation',
  },
];

const CANNOT_TELL: readonly Undecided[] = [
  {
    file: 'docs/tutorials/api-quickstart.md',
    line: 190,
    route: 'POST /api/v1/agents',
    reason: 'the body is put together with a command substitution, $(date +%s), outside the quotes',
  },
  {
    file: 'docs/tutorials/api-quickstart.md',
    line: 205,
    route: 'POST /api/v1/agents/:param/verify-capability',
    reason: 'the body holds the shell variable $i as a bare value (its risk_level is the unread key of line 66 again)',
  },
  {
    file: 'examples/mcp-server-demo/README.md',
    line: 32,
    route: 'POST /mcp/tools/calculate',
    reason: "the demo MCP server's own endpoint, not a route of the AIM backend",
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');

// --- The documents ---

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

const WALKED = /^(?:[^/]+|(?:docs|examples|sdk|infrastructure|apps|tests)\/.+)\.(?:md|markdown|mdx)$/i;

function trackedFiles(...pathspecs: string[]): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', ...pathspecs], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p !== '' && existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

function documents(): string[] {
  return trackedFiles('.').filter((p) => WALKED.test(p) && !LEFT_OUT_DIR.test(p));
}

// --- Blocks and shell words (as in tests/examples-md-curl-json.test.ts) ---

const TAGS = new Set(['', 'bash', 'sh', 'shell', 'console', 'zsh']);

interface Block {
  /** Line (1-based) of the document the block's first line of text stands on. */
  firstLine: number;
  text: string;
}

/** The shell blocks of the document, at any indentation, and its inline code spans that hold a curl command. */
function shellBlocks(markdown: string): Block[] {
  const blocks: Block[] = [];
  const lines = markdown.split('\n');
  let i = 0;
  while (i < lines.length) {
    const open = /^\s*(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(lines[i]);
    if (!open) {
      for (const span of lines[i].matchAll(/`([^`]*\bcurl\s[^`]*)`/g)) blocks.push({ firstLine: i + 1, text: span[1] });
      i++;
      continue;
    }
    const fence = open[1];
    const tag = open[2].toLowerCase();
    const body: string[] = [];
    i++;
    const firstLine = i + 1;
    while (i < lines.length) {
      const close = /^\s*(`{3,}|~{3,})\s*$/.exec(lines[i]);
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

// --- The curl commands that send a JSON body ---

const DATA_FLAGS = ['--data-binary', '--data-raw', '--data', '--json', '-d'];
/** Other curl options that take a value in the next word. */
const VALUE_FLAGS = new Set([
  '-H', '--header', '-o', '--output', '-u', '--user', '-A', '--user-agent', '-b', '--cookie', '-c', '--cookie-jar',
  '-w', '--write-out', '-m', '--max-time', '--connect-timeout', '--retry', '--retry-delay', '-e', '--referer',
  '-F', '--form', '--data-urlencode', '-x', '--proxy', '--cacert', '--cert', '--key', '-E', '--resolve', '-K', '--config',
]);

interface Command {
  file: string;
  line: number;
  /** The path without host and query; a variable or placeholder segment is written :param. */
  method: string;
  path: string;
  /** The body as the shell would pass it, its variables left as written; null where it is not written in the command. */
  body: string | null;
}

/**
 * The path of a URL: no scheme and host (or the variable that stands for
 * them), query or trailing slash. A segment holding a shell variable, {x} or
 * <x> becomes :param, so that the lists do not repeat the pages' variable
 * names: tests/docs-env-vars.test.ts takes a name written here for a read one.
 */
function pathOf(url: string): string {
  const path = url
    .replace(/^[a-z][a-z0-9+.-]*:\/\/[^/]*/i, '')
    .replace(/^[^/]+(?=\/)/, '')
    .replace(/[?#].*$/, '')
    .split('/')
    .map((s) => (/\$|^\{[^}]*\}$|^<[^>]*>$/.test(s) ? ':param' : s))
    .join('/');
  return path.length > 1 ? path.replace(/\/+$/, '') : path;
}

/** Reads the words of one curl command, or null when it sends no JSON body. */
function readCommand(file: string, line: number, words: readonly Word[]): Command | null {
  let method: string | null = null;
  let url: string | null = null;
  let json = false;
  let query = false;
  const data: Word[] = [];
  for (let i = 0; i < words.length; i++) {
    const w = words[i];
    const flag = w.quoted === 0 || w.plain.startsWith('-') ? w.text : '';
    const glued = DATA_FLAGS.map((f) => (f === '-d' ? f : `${f}=`)).find((f) => flag !== f && w.plain.startsWith(f) && flag.startsWith(f));
    if (DATA_FLAGS.includes(flag)) {
      if (flag === '--json') json = true;
      if (words[i + 1]) data.push(words[++i]);
    } else if (glued) {
      if (glued === '--json=') json = true;
      data.push({ ...w, text: w.text.slice(glued.length) });
    } else if (flag === '-X' || flag === '--request') {
      method = words[++i]?.text ?? null;
    } else if (/^(?:-X|--request=)[A-Za-z]+$/.test(flag)) {
      method = flag.replace(/^(?:-X|--request=)/, '');
    } else if (flag === '--url') {
      url = words[++i]?.text ?? null;
    } else if (flag === '-G' || flag === '--get') {
      query = true;
    } else if (VALUE_FLAGS.has(flag)) {
      const value = words[++i]?.text ?? '';
      if (/^content-type:\s*application\/(?:[\w.-]+\+)?json/i.test(value)) json = true;
    } else if (!flag.startsWith('-')) {
      url ??= w.text;
    }
  }
  if (data.length === 0 || query) return null;
  // A value from a file, from stdin or from one variable may be JSON; a name=value pair is a form.
  const written = data.every((d) => /^\s*[{[]/.test(d.text));
  const elsewhere = data.some((d) => d.text.startsWith('@') || (d.expansion && /^\$[\w{(]?[^=]*$/.test(d.text)));
  if (!json && !data.some((d) => /^\s*[{[]/.test(d.text)) && !elsewhere) return null;
  return {
    file,
    line,
    method: (method ?? 'POST').toUpperCase(),
    path: url === null ? '(no URL read)' : pathOf(url),
    body: data.length === 1 && written ? data[0].text : null,
  };
}

/** The curl commands of a document that send a JSON body. */
function jsonCommands(file: string, markdown: string): Command[] {
  const out: Command[] = [];
  for (const block of shellBlocks(markdown)) {
    const toks = tokenize(block.text);
    for (let i = 0; i < toks.length; i++) {
      const curl = toks[i];
      if (!curl || curl.text !== 'curl' || curl.quoted > 0) continue;
      const words: Word[] = [];
      for (let w = toks[i + 1]; w; w = toks[++i + 1]) words.push(w);
      const command = readCommand(file, block.firstLine + curl.line, words);
      if (command) out.push(command);
    }
  }
  return out;
}

// --- The Go source (as in tests/web-app-api-routes-registered.test.ts) ---

interface Registration {
  /** Upper-case method, or ALL for fiber's All(). */
  method: string;
  path: string;
  /** The handler's expression, the call's last argument. */
  handler: string;
  /** The function the expression stands in. */
  func: GoFunc;
}

interface GoFunc {
  /** The name of its package. */
  pkg: string;
  /** The function's name, or Type.method for a method. */
  name: string;
  receiverType: string | null;
  receiverName: string | null;
  params: { name: string; type: string }[];
  results: string;
  body: string;
}

/** The source with every comment blanked to spaces; strings, runes and newlines kept. */
function blankComments(src: string): string {
  const out = src.split('');
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < src.length && src[i] !== c && src[i] !== '\n') i += src[i] === '\\' ? 2 : 1;
      i++;
    } else if (c === '`') {
      i = src.indexOf('`', i + 1);
      i = i < 0 ? src.length : i + 1;
    } else if (c === '/' && src[i + 1] === '/') {
      while (i < src.length && src[i] !== '\n') out[i++] = ' ';
    } else if (c === '/' && src[i + 1] === '*') {
      const end = src.indexOf('*/', i + 2);
      const stop = end < 0 ? src.length : end + 2;
      for (; i < stop; i++) if (src[i] !== '\n') out[i] = ' ';
    } else {
      i++;
    }
  }
  return out.join('');
}

/** Index just past the bracket that closes the one at `open`, skipping strings and runes. */
function closeOf(text: string, open: number): number {
  const pairs: Record<string, string> = { '(': ')', '{': '}', '[': ']' };
  const stack: string[] = [];
  for (let i = open; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if (c === '`') {
      i = text.indexOf('`', i + 1);
      if (i < 0) return text.length;
    } else if (pairs[c]) {
      stack.push(pairs[c]);
    } else if (c === ')' || c === '}' || c === ']') {
      stack.pop();
      if (stack.length === 0) return i + 1;
    }
  }
  return text.length;
}

/** The top-level comma-separated pieces of an argument list's inside. */
function splitTop(text: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if (c === '`') {
      i = text.indexOf('`', i + 1);
      if (i < 0) break;
    } else if ('({['.includes(c)) depth++;
    else if (')}]'.includes(c)) depth--;
    else if (c === ',' && depth === 0) {
      out.push(text.slice(start, i).trim());
      start = i + 1;
    }
  }
  const last = text.slice(start).trim();
  if (last) out.push(last);
  return out;
}

/** The arguments of the call whose `(` is at `open`. */
function callArgs(text: string, open: number): string[] {
  return splitTop(text.slice(open + 1, closeOf(text, open) - 1));
}

function goFunctions(pkg: string, text: string): GoFunc[] {
  const out: GoFunc[] = [];
  const head = /^func\s+(?:\(\s*(\w+)\s+\*?(\w+)\s*\)\s*)?(\w+)\s*(?:\[[^\]\n]*\])?\(/gm;
  for (let m = head.exec(text); m; m = head.exec(text)) {
    const open = m.index + m[0].length - 1;
    const paramsEnd = closeOf(text, open);
    let depth = 0;
    let bodyOpen = -1;
    for (let i = paramsEnd; i < text.length; i++) {
      if (text[i] === '(') depth++;
      else if (text[i] === ')') depth--;
      else if (text[i] === '{' && depth === 0) {
        bodyOpen = i;
        break;
      }
    }
    if (bodyOpen < 0) continue;
    const bodyEnd = closeOf(text, bodyOpen);
    const pieces = splitTop(text.slice(open + 1, paramsEnd - 1));
    const params: { name: string; type: string }[] = [];
    let pendingType = '';
    for (let k = pieces.length - 1; k >= 0; k--) {
      const p = pieces[k].match(/^(\w+)\s+(.+)$/);
      if (p) {
        pendingType = p[2].trim();
        params.unshift({ name: p[1], type: pendingType });
      } else {
        params.unshift({ name: pieces[k], type: pendingType });
      }
    }
    const receiverType = m[2] ?? null;
    out.push({
      pkg,
      name: receiverType ? `${receiverType}.${m[3]}` : m[3],
      receiverType,
      receiverName: m[1] ?? null,
      params,
      results: text.slice(paramsEnd, bodyOpen).trim(),
      body: text.slice(bodyOpen, bodyEnd),
    });
  }
  return out;
}

const ROUTER_TYPE = /^(?:\*?fiber\.(?:App|Group)|fiber\.Router)$/;
const REGISTER_METHODS = ['Get', 'Post', 'Put', 'Patch', 'Delete', 'Head', 'Options', 'All', 'Add'];

/** The package's string constants, evaluated (a constant may concatenate others). */
function goStringConstants(texts: string[]): Map<string, string> {
  const raw = new Map<string, string>();
  const take = (body: string) => {
    for (const line of body.split('\n')) {
      const m = line.match(/^\s*(\w+)(?:\s+string)?\s*=\s*(.+?)\s*$/);
      if (m) raw.set(m[1], m[2]);
    }
  };
  for (const text of texts) {
    for (const m of text.matchAll(/^const\s*\(([\s\S]*?)^\)/gm)) take(m[1]);
    for (const m of text.matchAll(/^const\s+(\w+(?:\s+string)?\s*=.*)$/gm)) take(m[1]);
  }
  const out = new Map<string, string>();
  for (let changed = true; changed; ) {
    changed = false;
    for (const [name, expr] of raw) {
      if (out.has(name)) continue;
      const v = evalString(expr, out);
      if (v !== null) {
        out.set(name, v);
        changed = true;
      }
    }
  }
  return out;
}

/** A Go string expression of literals and known constants joined by +, or null. */
function evalString(expr: string, consts: Map<string, string>): string | null {
  let out = '';
  for (const part of expr.split('+').map((p) => p.trim())) {
    let m: RegExpMatchArray | null;
    if ((m = part.match(/^"((?:[^"\\]|\\.)*)"$/))) out += m[1].replace(/\\(.)/g, '$1');
    else if ((m = part.match(/^`([^`]*)`$/))) out += m[1];
    else if (consts.has(part)) out += consts.get(part)!;
    else return null;
  }
  return out;
}

/**
 * Table-driven registrations: a function that mounts routes in a loop over a
 * table; the table function's entries give each method and path, with the
 * base path in front.
 */
const TABLE_DRIVEN = [{ registrar: 'mountSDKAPIRoutes', table: 'sdkAPIRouteTable', base: 'sdkAPIBasePath' }];

/** The routes a Go package registers, from its files' source (comments blanked) and its functions. */
function registeredRoutes(texts: readonly string[], funcs: readonly GoFunc[]): Registration[] {
  const consts = goStringConstants([...texts]);
  const byName = new Map(funcs.filter((f) => !f.receiverType).map((f) => [f.name, f]));

  // A wrapper type: a type of the package with its own Get or Post method.
  const wrapperTypes = new Set(
    funcs.filter((f) => f.receiverType && /\.(Get|Post)$/.test(f.name)).map((f) => f.receiverType!),
  );
  const wrapperFactories = new Set(
    funcs.filter((f) => !f.receiverType && wrapperTypes.has(f.results)).map((f) => f.name),
  );
  const routerParamFuncs = funcs.filter((f) => !f.receiverType && f.params.some((p) => ROUTER_TYPE.test(p.type)));

  /** Prefixes each function's router parameters receive from its callers. */
  const paramPrefixes = new Map<string, Map<string, Set<string>>>();
  for (const f of routerParamFuncs) {
    paramPrefixes.set(f.name, new Map(f.params.filter((p) => ROUTER_TYPE.test(p.type)).map((p) => [p.name, new Set<string>()])));
  }

  const join2 = (prefixes: Set<string>, path: string) => new Set([...prefixes].map((p) => p + path));

  /** The router variables of one function and their prefixes, as far as they resolve now. */
  const environment = (f: GoFunc) => {
    const env = new Map<string, Set<string>>();
    for (const [name, set] of paramPrefixes.get(f.name) ?? []) env.set(name, new Set(set));
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*fiber\.New\(/g)) env.set(m[1], new Set(['']));
    const assigns = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\.Group\(/g)];
    const wrapped = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)].filter((m) => wrapperFactories.has(m[2]));
    for (let changed = true; changed; ) {
      changed = false;
      for (const m of assigns) {
        const base = env.get(m[2]);
        if (!base || env.has(m[1])) continue;
        const arg = callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '';
        const path = evalString(arg, consts);
        if (path === null) continue;
        env.set(m[1], join2(base, path));
        changed = true;
      }
      for (const m of wrapped) {
        if (env.has(m[1])) continue;
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        const router = args.find((a) => env.has(a));
        if (router) {
          env.set(m[1], new Set(env.get(router)!));
          changed = true;
        }
      }
    }
    return env;
  };

  // Propagate the prefixes from callers to router parameters until nothing changes.
  for (let changed = true; changed; ) {
    changed = false;
    for (const f of funcs) {
      const env = environment(f);
      for (const g of routerParamFuncs) {
        if (g === f) continue;
        for (const m of f.body.matchAll(new RegExp(`(?<![.\\w])${g.name}\\(`, 'g'))) {
          const args = callArgs(f.body, m.index! + m[0].length - 1);
          g.params.forEach((p, i) => {
            if (!ROUTER_TYPE.test(p.type)) return;
            const from = env.get((args[i] ?? '').trim());
            const to = paramPrefixes.get(g.name)!.get(p.name)!;
            for (const prefix of from ?? []) {
              if (!to.has(prefix)) {
                to.add(prefix);
                changed = true;
              }
            }
          });
        }
      }
    }
  }

  const routes: Registration[] = [];
  const callRe = new RegExp(`([\\w.]+)\\.(${REGISTER_METHODS.join('|')})\\(`, 'g');
  for (const f of funcs) {
    const env = environment(f);
    for (const m of f.body.matchAll(callRe)) {
      const prefixes = env.get(m[1]);
      if (!prefixes) continue;
      const args = callArgs(f.body, m.index! + m[0].length - 1);
      const add = m[2] === 'Add';
      const path = evalString((add ? args[1] : args[0]) ?? '', consts);
      if (path === null) continue;
      const methods = add
        ? [...(args[0] ?? '').matchAll(/http\.Method(\w+)|"([A-Z]+)"/g)].map((a) => (a[1] ?? a[2]).toUpperCase())
        : [m[2].toUpperCase()];
      for (const prefix of prefixes) {
        for (const method of methods) routes.push({ method, path: prefix + path, handler: args[args.length - 1], func: f });
      }
    }

    const table = TABLE_DRIVEN.find((t) => t.registrar === f.name);
    const tableFunc = table && byName.get(table.table);
    const base = table && consts.get(table.base);
    if (!tableFunc || base === undefined) continue;
    const prefixes = [...(paramPrefixes.get(f.name)?.values() ?? [])].flatMap((s) => [...s]);
    for (const e of tableFunc.body.matchAll(/\{\s*Method:\s*http\.Method(\w+)\s*,\s*Path:\s*([^,}\n]+)/g)) {
      const entry = splitTop(tableFunc.body.slice(e.index! + 1, closeOf(tableFunc.body, e.index!) - 1));
      const handler = entry.flatMap((p) => /^Handler:\s*(.+)$/s.exec(p)?.[1] ?? [])[0];
      const path = evalString(e[2].trim(), consts);
      if (path === null || !handler) continue;
      for (const prefix of prefixes) {
        routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, handler, func: tableFunc });
      }
    }
  }
  return routes;
}

// --- From a route to the struct its handler decodes the body into ---

/** What a function does with the request body. */
type BodyRead =
  | { kind: 'struct'; name: string; fields: Set<string>; camelCased: boolean }
  /** Read, but not into a struct this test can name. */
  | { kind: 'other'; why: string };

interface GoPackage {
  texts: string[];
  funcs: Map<string, GoFunc>;
}

/** Decoders of the backend given (body, target); the value says whether snake_case keys become camelCase first. */
const DECODERS: ReadonlyMap<string, boolean> = new Map([
  ['json.Unmarshal', false],
  ['utils.UnmarshalFlexibleJSON', true],
]);

/** As snakeToCamel in apps/backend/internal/infrastructure/utils/json.go. */
const snakeToCamel = (key: string) =>
  key.split('_').map((p, i) => (i > 0 ? p.slice(0, 1).toUpperCase() + p.slice(1) : p)).join('');

class Backend {
  readonly routes: Registration[];
  private readonly sources = new Map<string, string[]>();
  private readonly packages = new Map<string, GoPackage>();

  /** The Go files' source by path; the routes are read from package main. */
  constructor(files: ReadonlyMap<string, string>) {
    for (const src of files.values()) {
      const name = /^package\s+(\w+)/m.exec(src)?.[1] ?? '';
      this.sources.set(name, [...(this.sources.get(name) ?? []), src]);
    }
    const main = this.pkg('main');
    this.routes = main ? registeredRoutes(main.texts, [...main.funcs.values()]) : [];
  }

  private pkg(name: string): GoPackage | null {
    const known = this.packages.get(name);
    if (known) return known;
    const sources = this.sources.get(name);
    if (!sources) return null;
    const texts = sources.map(blankComments);
    const funcs = texts.flatMap((t) => goFunctions(name, t)).map((f): [string, GoFunc] => [f.name, f]);
    const read = { texts, funcs: new Map(funcs) };
    this.packages.set(name, read);
    return read;
  }

  /** The route a request reaches: the match with the most written segments. */
  match(method: string, path: string): Registration | null {
    const asked = path.split('/');
    const matches = this.routes
      .filter((r) => r.method === method || r.method === 'ALL')
      .map((route) => ({ route, segments: route.path.replace(/(.)\/$/, '$1').split('/') }))
      .filter(
        ({ segments }) =>
          segments.length === asked.length && segments.every((s, i) => (s.startsWith(':') ? asked[i] !== '' : s === asked[i])),
      )
      .map(({ route, segments }) => ({ route, written: segments.filter((s) => !s.startsWith(':')).length }));
    return matches.sort((a, b) => b.written - a.written)[0]?.route ?? null;
  }

  /** The function a handler expression of package main stands for. */
  handler(expr: string, within: GoFunc): GoFunc | null {
    const main = this.pkg('main')!;
    // A middleware that wraps the handler: DeferBearerRequests(h.X.Y).
    const wrapped = /^[\w.]+\(([\w.]+)\)$/.exec(expr);
    if (wrapped) return this.handler(wrapped[1], within);
    const parts = expr.split('.');
    if (parts.length === 1) return main.funcs.get(expr) ?? null;
    let type = within.params.find((p) => p.name === parts[0])?.type.replace(/^\*/, '');
    for (const field of parts.slice(1, -1)) {
      type = type && this.fieldType(type, field)?.replace(/^\*/, '');
    }
    if (!type) return null;
    const last = parts[parts.length - 1];
    const [pkg, name] = type.includes('.') ? type.split('.') : ['main', type];
    const method = this.pkg(pkg)?.funcs.get(`${name}.${last}`);
    if (method || pkg !== 'main') return method ?? null;
    // A field of a struct of handlers: find what the package fills it with.
    for (const f of main.funcs.values()) {
      for (const m of f.body.matchAll(new RegExp(`\\b${name}\\{`, 'g'))) {
        const open = m.index! + m[0].length - 1;
        const value = splitTop(f.body.slice(open + 1, closeOf(f.body, open) - 1))
          .flatMap((p) => /^(\w+):\s*([\w.]+)$/.exec(p) ?? [])
          .join('\n');
        const filled = new RegExp(`^${last}\\n([\\w.]+)$`, 'm').exec(value);
        const found = filled && this.handler(filled[1], f);
        if (found) return found;
      }
    }
    return null;
  }

  /** The type of a field of a struct of package main. */
  private fieldType(struct: string, field: string): string | null {
    const body = this.structBody('main', struct);
    return body === null ? null : (new RegExp(`^\\s*${field}\\s+(\\*?[\\w.]+)`, 'm').exec(body)?.[1] ?? null);
  }

  /** The inside of a struct type's braces: declared once in the package, or null. */
  private structBody(pkg: string, name: string): string | null {
    const found = (this.pkg(pkg)?.texts ?? []).flatMap((t) =>
      [...t.matchAll(new RegExp(`^type\\s+${name}\\s+struct\\s*\\{`, 'gm'))].map((m) => insideBraces(t, m.index! + m[0].length - 1)),
    );
    return found.length === 1 ? found[0] : null;
  }

  /** The JSON names of a struct's fields, or null where an embedded type cannot be read. */
  private jsonNames(pkg: string, body: string): Set<string> | null {
    const names = new Set<string>();
    for (const declaration of fieldDeclarations(body)) {
      const tagged = /`([^`]*)`$/.exec(declaration);
      const rest = (tagged ? declaration.slice(0, tagged.index) : declaration).trim();
      const tag = tagged && /(?:^|\s)json:"([^"]*)"/.exec(tagged[1]);
      const name = tag ? tag[1].split(',')[0] : '';
      if (tag && tag[1] === '-') continue;
      if (name) {
        names.add(name);
        continue;
      }
      const embedded = /^\*?(?:(\w+)\.)?(\w+)$/.exec(rest);
      if (embedded) {
        const from = embedded[1] ?? pkg;
        const inner = this.structBody(from, embedded[2]);
        const promoted = inner === null ? null : this.jsonNames(from, inner);
        if (!promoted) return null;
        for (const n of promoted) names.add(n);
        continue;
      }
      // Without a tag, encoding/json uses the name of an exported field.
      for (const field of (/^(\w+(?:\s*,\s*\w+)*)\s/.exec(rest)?.[1] ?? '').split(/\s*,\s*/)) {
        if (/^[A-Z]/.test(field)) names.add(field);
      }
    }
    return names;
  }

  /** The read of a body decoded into `target` (an argument such as &req) of `f`, at offset `at` of its body. */
  private decodeInto(pkg: string, f: GoFunc, target: string, at: number, camelCased: boolean): BodyRead {
    const other = (why: string): BodyRead => ({ kind: 'other', why });
    const variable = /^&?(\w+)$/.exec(target)?.[1];
    if (!variable) return other(`the body is decoded into ${target}`);
    const before = f.body.slice(0, at);
    const declared = [...before.matchAll(new RegExp(`\\bvar\\s+${variable}\\s+|\\b${variable}\\s*:=\\s*(?:&|new\\()?`, 'g'))].pop();
    const type = declared
      ? f.body.slice(declared.index! + declared[0].length)
      : (f.params.find((p) => p.name === variable)?.type.replace(/^\*/, '') ?? '');
    const inline = /^struct\s*\{/.exec(type);
    let name = 'an inline struct';
    let home = pkg;
    let body: string | null;
    if (inline) {
      body = insideBraces(type, inline[0].length - 1);
    } else {
      const named = /^(?:(\w+)\.)?(\w+)(?![\w.[])/.exec(type);
      if (!named || named[2] === 'map') return other(`the body is decoded into ${/^[^\n]*/.exec(type)?.[0].trim() || variable}, not a struct`);
      name = named[0];
      home = named[1] ?? pkg;
      const local = named[1] ? null : new RegExp(`\\btype\\s+${name}\\s+struct\\s*\\{`).exec(before);
      body = local ? insideBraces(before, local.index + local[0].length - 1) : this.structBody(home, named[2]);
    }
    const fields = body === null ? null : this.jsonNames(home, body);
    if (!fields) return other(`the fields of ${name} cannot be read`);
    return { kind: 'struct', name: inline ? `${name} of ${f.name}` : `${home}.${name.replace(/^.*\./, '')}`, fields, camelCased };
  }

  /** Whether a helper decodes its parameter `body` into its parameter `target`; null when it does something else. */
  private helperDecodes(helper: GoFunc | null, body: number, target: number): { camelCased: boolean } | null {
    const from = helper?.params[body]?.name;
    const to = helper?.params[target]?.name;
    if (!helper || !from || !to) return null;
    for (const call of calls(helper.body)) {
      const camelCased = DECODERS.get(call.name);
      if (camelCased !== undefined && call.args[0] === from && call.args[1] === to) return { camelCased };
    }
    const decoder = new RegExp(`\\b(\\w+)\\s*:=\\s*json\\.NewDecoder\\(bytes\\.NewReader\\(${from}\\)\\)`).exec(helper.body);
    return decoder && helper.body.includes(`${decoder[1]}.Decode(${to})`) ? { camelCased: false } : null;
  }

  /** The function of the backend a call in `f` names, or null. */
  private callee(pkg: string, f: GoFunc, name: string): { pkg: string; func: GoFunc } | null {
    const parts = name.split('.');
    let home = pkg;
    let key = name;
    if (parts.length > 2) return null;
    if (parts.length === 2 && parts[0] === f.receiverName) key = `${f.receiverType}.${parts[1]}`;
    else if (parts.length === 2) [home, key] = parts;
    const func = this.pkg(home)?.funcs.get(key);
    return func ? { pkg: home, func } : null;
  }

  /** Every read of the request body in `f` and in the functions it hands its fiber.Ctx to. */
  bodyReads(pkg: string, f: GoFunc, seen: Set<GoFunc> = new Set()): BodyRead[] {
    if (seen.has(f)) return [];
    seen.add(f);
    const ctx = f.params.find((p) => p.type === 'fiber.Ctx')?.name;
    if (!ctx) return [];
    const reads: BodyRead[] = [];
    const all = calls(f.body);
    // A test of the body's length reads no key.
    const raw = new RegExp(`(?<![\\w.])${ctx}\\.(?:Body|BodyRaw)\\(\\)`, 'g');
    const measured = new RegExp(`\\blen\\((?:bytes\\.TrimSpace\\()?${ctx}\\.Body\\(\\)`, 'g');
    const lengths = [...f.body.matchAll(measured)].map((m) => m.index! + m[0].length);
    for (const m of f.body.matchAll(raw)) {
      if (lengths.includes(m.index! + m[0].length)) continue;
      const call = all.filter((k) => k.at < m.index! && m.index! < k.end && k.args.includes(m[0])).pop();
      const body = call ? call.args.indexOf(m[0]) : -1;
      const target = call ? call.args.findIndex((a) => /^&\w+$/.test(a)) : -1;
      const camelCased = call && body === 0 ? DECODERS.get(call.name) : undefined;
      const decode =
        camelCased !== undefined
          ? { camelCased }
          : call && target >= 0
            ? this.helperDecodes(this.callee(pkg, f, call.name)?.func ?? null, body, target)
            : null;
      if (call && decode && target >= 0) reads.push(this.decodeInto(pkg, f, call.args[target], call.at, decode.camelCased));
      else reads.push({ kind: 'other', why: `${f.name} reads the body by hand` });
    }
    for (const call of all) {
      if (new RegExp(`^${ctx}\\.(?:FormValue|FormFile|MultipartForm|Request|RequestCtx)$`).test(call.name)) {
        reads.push({ kind: 'other', why: `${f.name} reads the body by hand (${call.name})` });
      } else if (call.args.includes(ctx)) {
        const next = this.callee(pkg, f, call.name);
        if (next) reads.push(...this.bodyReads(next.pkg, next.func, seen));
        else reads.push({ kind: 'other', why: `${f.name} hands the request to ${call.name}, which this test cannot follow` });
      }
    }
    const bind = new RegExp(`(?<![\\w.])${ctx}\\.Bind\\(\\)(?:\\.\\w+\\(\\))*\\.(\\w+)\\(`, 'g');
    for (const m of f.body.matchAll(bind)) {
      if (['Query', 'URI', 'Header', 'RespHeader', 'Cookie'].includes(m[1])) continue;
      const target = callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '';
      if (['JSON', 'Body'].includes(m[1])) reads.push(this.decodeInto(pkg, f, target, m.index!, false));
      else reads.push({ kind: 'other', why: `${f.name} binds the body with ${m[1]}` });
    }
    return reads;
  }
}

/** The text between the brace at `open` and the one that closes it. */
function insideBraces(text: string, open: number): string {
  return text.slice(open + 1, closeOf(text, open) - 1);
}

/** The field declarations of a struct's inside, one text each. */
function fieldDeclarations(body: string): string[] {
  const out: string[] = [];
  let start = 0;
  for (let i = 0; i <= body.length; i++) {
    if (i === body.length || body[i] === '\n' || body[i] === ';') {
      const text = body.slice(start, i).trim();
      if (text) out.push(text);
      start = i + 1;
    } else if (body[i] === '`') {
      const end = body.indexOf('`', i + 1);
      i = end < 0 ? body.length - 1 : end;
    } else if ('({['.includes(body[i])) {
      i = closeOf(body, i) - 1;
    }
  }
  return out;
}

/** Every call written in a Go text, with its name, its arguments and its span. */
function calls(text: string): { name: string; args: string[]; at: number; end: number }[] {
  return [...text.matchAll(/(?<![\w.)])([A-Za-z_]\w*(?:\.\w+)*)(?:\[[^\]\n]*\])?\(/g)]
    .filter((m) => m[1] !== 'func')
    .map((m) => {
      const open = m.index! + m[0].length - 1;
      return { name: m[1], args: callArgs(text, open), at: m.index!, end: closeOf(text, open) };
    });
}

// --- The check ---

interface Findings {
  /** Commands whose keys were compared with what the handler reads. */
  checked: Command[];
  /** Names of the structs the keys were compared with. */
  structs: Set<string>;
  unread: { id: string; text: string }[];
  undecided: { id: string; text: string }[];
}

const commandId = (c: { file: string; line: number; route: string }) => `${c.file}:${c.line} ${c.route}`;
const keyId = (k: { file: string; line: number; route: string; key: string }) => `${commandId(k)} "${k.key}"`;

/** The top-level keys of a command's body, or why they cannot be read. */
function topLevelKeys(body: string | null): string[] | string {
  if (body === null) return 'the body is not written out as one JSON text in the command';
  let value: unknown;
  try {
    value = JSON.parse(body);
  } catch {
    return 'the body cannot be read as JSON';
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return 'the body is not a JSON object';
  const keys = Object.keys(value);
  return keys.some((k) => /[$`]/.test(k)) ? 'a key of the body is a shell variable' : keys;
}

function check(commands: readonly Command[], backend: Backend): Findings {
  const out: Findings = { checked: [], structs: new Set(), unread: [], undecided: [] };
  for (const command of commands) {
    const at = { file: command.file, line: command.line, route: `${command.method} ${command.path}` };
    const cannotTell = (why: string) => out.undecided.push({ id: commandId(at), text: `${commandId(at)}: ${why}` });
    const route = backend.match(command.method, command.path);
    if (!route) {
      cannotTell('the path matches no registered route');
      continue;
    }
    const keys = topLevelKeys(command.body);
    if (typeof keys === 'string') {
      cannotTell(keys);
      continue;
    }
    const handler = backend.handler(route.handler, route.func);
    if (!handler) {
      cannotTell(`the handler ${route.handler} cannot be followed to a function`);
      continue;
    }
    const reads = backend.bodyReads(handler.pkg, handler);
    const other = reads.find((r) => r.kind === 'other');
    if (other?.kind === 'other' || reads.length > 1) {
      cannotTell(other?.kind === 'other' ? other.why : `${handler.name} decodes the body more than once`);
      continue;
    }
    out.checked.push(command);
    const read = reads[0];
    if (read?.kind === 'struct') out.structs.add(read.name);
    for (const key of keys) {
      if (read?.kind === 'struct' && read.fields.has(read.camelCased ? snakeToCamel(key) : key)) continue;
      const id = keyId({ ...at, key });
      const why = read?.kind === 'struct' ? `is not a JSON field of ${read.name}` : 'is not read: the handler reads no body';
      out.unread.push({ id, text: `${id} ${why} (${handler.name})` });
    }
  }
  return out;
}

/** The findings a list does not name, and the list's entries that are no longer found. */
function compareWithList(found: readonly { id: string; text: string }[], listed: readonly string[]): { unlisted: string[]; stale: string[] } {
  return {
    unlisted: found.filter((f) => !listed.includes(f.id)).map((f) => f.text),
    stale: listed.filter((id) => !found.some((f) => f.id === id)).map((id) => `${id}: no longer found; remove the entry or correct its line`),
  };
}

const NONE = { unlisted: [], stale: [] };

describe('the curl body field checker, on a made-up page and backend', () => {
  const page = (...commands: string[]) => `Text.\n\n\`\`\`bash\n${commands.join('\n')}\n\`\`\`\n`;
  /** A server with one route per handler body, POST /api/v1/things/:id/<name>. */
  const backend = (handlers: Record<string, string>, more = '') =>
    new Backend(
      new Map([
        [
          'server/main.go',
          `package main
type Handlers struct {
	Thing *handlers.ThingHandler // the things
}
func mount(app *fiber.App, h *Handlers) {
	v1 := app.Group("/api/v1")
	things := v1.Group("/things")
${Object.keys(handlers).map((n) => `	things.Post("/:id/${n}", middleware.Auth(), h.Thing.${n})`).join('\n')}
}
func main() {
	app := fiber.New()
	mount(app, newHandlers())
}
`,
        ],
        [
          'handlers/thing.go',
          `package handlers
${more}
${Object.entries(handlers).map(([n, body]) => `func (h *ThingHandler) ${n}(c fiber.Ctx) error {\n${body}\n}`).join('\n')}
`,
        ],
      ]),
    );
  const run = (server: Backend, ...commands: string[]) => check(jsonCommands('made-up.md', page(...commands)), server);
  const post = (name: string, body: string) => `curl -X POST "$URL/api/v1/things/$ID/${name}" -d '${body}'`;
  const keysOf = (f: Findings) => f.unread.map((u) => /"([^"]*)"/.exec(u.id)?.[1]);

  const REQUEST = 'type CreateRequest struct {\n\tName string `json:"name"`\n\tSize *int `json:"size,omitempty"` // "color"\n}';

  it('reports a planted key the struct does not have, by file, line, route and key', () => {
    const found = run(
      backend({ create: '\tvar req CreateRequest\n\tif err := c.Bind().JSON(&req); err != nil {\n\t\treturn err\n\t}' }, REQUEST),
      `echo first`,
      `curl -X POST http://localhost:8080/api/v1/things/42/create \\\n  -H 'Content-Type: application/json' \\\n  -d '{"name": "a", "size": 1, "color": {"name": "red"}}'`,
    );
    expect(found.unread.map((u) => u.text)).toEqual([
      'made-up.md:5 POST /api/v1/things/42/create "color" is not a JSON field of handlers.CreateRequest (ThingHandler.create)',
    ]);
    expect(found.undecided).toEqual([]);
    expect(found.checked).toHaveLength(1);
    expect([...found.structs]).toEqual(['handlers.CreateRequest']);

    const id = found.unread[0].id;
    expect(compareWithList(found.unread, []).unlisted).toHaveLength(1);
    expect(compareWithList(found.unread, [id])).toEqual(NONE);
    expect(compareWithList([], [id]).stale).toHaveLength(1);
  });

  it('reads an inline, a local and an embedding struct, a flexible decode, a helper and a handler that reads no body', () => {
    const server = backend(
      {
        inline: '\tvar req struct {\n\t\tA struct {\n\t\t\tB int `json:"b"`\n\t\t} `json:"a"`\n\t\tHidden int `json:"-"`\n\t\tPlain int\n\t}\n\t_ = c.Bind().JSON(&req)',
        local: '\ttype T struct {\n\t\tA int `json:"a"`\n\t}\n\treq := T{}\n\t_ = c.Bind().Body(&req)',
        embedding: '\tvar req Outer\n\t_ = json.Unmarshal(c.Body(), &req)',
        flexible: '\tvar req Outer\n\t_ = utils.UnmarshalFlexibleJSON(c.Body(), &req)',
        helped: '\tvar req CreateRequest\n\t_ = decode(c.Body(), &req)',
        passed: '\treturn h.finish(c)',
        none: '\treturn c.JSON(load(c))',
      },
      `${REQUEST}
type Outer struct {
	CreateRequest
	RiskLevel string \`json:"riskLevel"\`
}
func decode(body []byte, dst any) error {
	return json.Unmarshal(body, dst)
}
func (h *ThingHandler) finish(c fiber.Ctx) error {
	var req CreateRequest
	return c.Bind().JSON(&req)
}
func load[T any](c fiber.Ctx) T {
	return c.Params("id")
}`,
    );
    const unread = (name: string, body: string) => {
      const found = run(server, post(name, body));
      expect(found.undecided, name).toEqual([]);
      return keysOf(found);
    };
    expect(unread('inline', '{"a": 1, "b": 1, "Hidden": 1, "Plain": 1}')).toEqual(['b', 'Hidden']);
    expect(unread('local', '{"a": 1, "b": 1}')).toEqual(['b']);
    expect(unread('embedding', '{"name": 1, "riskLevel": 1, "risk_level": 1}')).toEqual(['risk_level']);
    expect(unread('flexible', '{"name": 1, "riskLevel": 1, "risk_level": 1, "risk": 1}')).toEqual(['risk']);
    expect(unread('helped', '{"name": 1, "x": 1}')).toEqual(['x']);
    expect(unread('passed', '{"name": 1, "x": 1}')).toEqual(['x']);
    expect(unread('none', '{"name": 1}')).toEqual(['name']);
  });

  it('puts what it cannot decide in the other list', () => {
    const server = backend(
      {
        create: '\tvar req CreateRequest\n\t_ = c.Bind().JSON(&req)',
        mapped: '\tvar req map[string]interface{}\n\t_ = c.Bind().JSON(&req)',
        byHand: '\tdec := json.NewDecoder(bytes.NewReader(c.Body()))',
        twice: '\tvar a CreateRequest\n\tvar b CreateRequest\n\t_ = c.Bind().JSON(&a)\n\t_ = c.Bind().JSON(&b)',
      },
      REQUEST,
    );
    const why = (command: string) => {
      const found = run(server, command);
      expect(found.checked, command).toEqual([]);
      expect(found.undecided, command).toHaveLength(1);
      return found.undecided[0].text.slice(found.undecided[0].id.length + 2);
    };
    expect(why(post('nowhere', '{"name": 1}'))).toBe('the path matches no registered route');
    expect(why(post('create', '{"name": 1}').replace('POST', 'PUT'))).toBe('the path matches no registered route');
    expect(why(post('mapped', '{"name": 1}'))).toBe('the body is decoded into map[string]interface{}, not a struct');
    expect(why(post('byHand', '{"name": 1}'))).toBe('ThingHandler.byHand reads the body by hand');
    expect(why(post('twice', '{"name": 1}'))).toBe('ThingHandler.twice decodes the body more than once');
    expect(why(post('create', `{"name": '"$N"'}`))).toBe('the body cannot be read as JSON');
    expect(why(post('create', '[{"name": 1}]'))).toBe('the body is not a JSON object');
    expect(why('curl $URL/api/v1/things/1/create -d @body.json')).toMatch(/^the body is not written out/);
    expect(why('curl $URL/api/v1/things/1/create -d "$BODY"')).toMatch(/^the body is not written out/);
    expect(why('curl $URL/api/v1/things/1/create -d "{\\"$KEY\\": 1}"')).toBe('a key of the body is a shell variable');
  });

  it('reads the ways a command is written, and leaves out one that sends no JSON body', () => {
    const read = (command: string) =>
      jsonCommands('made-up.md', page(command)).map((c) => `${c.method} ${c.path} ${c.body}`);
    const expected = ['POST /api/v1/x {"a": 1}'];
    expect(read(`curl -s -d '{"a": 1}' -H "A: b" https://h.example/api/v1/x/?q=1 | jq .`)).toEqual(expected);
    expect(read(`T=$(curl -XPOST \${URL}/api/v1/x --data-raw='{"a": 1}')`)).toEqual(expected);
    expect(read(`curl --request POST --url localhost:8080/api/v1/x --json "{\\"a\\": 1}"`)).toEqual(expected);
    expect(read(`curl -X PATCH $URL/api/v1/x -d "{\\"a\\": \\"$A\\"}"`)).toEqual(['PATCH /api/v1/x {"a": "$A"}']);
    expect(read(`curl $URL/api/v1/x/$ID/{id}/<id>/7 -d '{"a": 1}'`)).toEqual(['POST /api/v1/x/:param/:param/:param/7 {"a": 1}']);
    expect(read(`curl $URL/api/v1/x -d "grant_type=a" -d "client_id=$ID"`)).toEqual([]);
    expect(read(`curl -X POST $URL/api/v1/x`)).toEqual([]);
    expect(jsonCommands('made-up.md', `Run \`curl /api/v1/x -d '{"a": 1}'\`.\n\n   ~~~\n   curl /api/v1/x -d '{"a": 1}'\n   ~~~\n`).map((c) => c.line)).toEqual([1, 4]);
  });
});

describe('the JSON fields the curl commands in the Markdown send are fields the handlers read', () => {
  const files = documents();
  const commands = files.flatMap((f) => jsonCommands(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const goFiles = trackedFiles('apps/backend/cmd/server', 'apps/backend/internal').filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'));
  const backend = new Backend(new Map(goFiles.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const found = check(commands, backend);

  it('checks curl bodies against request structs', () => {
    console.log(
      `${files.length} Markdown files, ${commands.length} curl commands with a JSON body, ${backend.routes.length} routes; ` +
        `${found.checked.length} bodies checked against ${found.structs.size} request structs, ` +
        `${found.unread.length} unread keys, ${found.undecided.length} commands not decided`,
    );
    expect(backend.routes.length).toBeGreaterThan(0);
    expect(found.checked.length).toBeGreaterThan(0);
    expect(found.structs.size).toBeGreaterThan(0);
    expect(found.checked.length + found.undecided.length).toBe(commands.length);
  });

  it('the lists name each finding once and give each a reason', () => {
    const ids = [...UNREAD_KEYS.map(keyId), ...CANNOT_TELL.map(commandId)];
    expect(ids.filter((id, i) => ids.indexOf(id) !== i)).toEqual([]);
    expect([...UNREAD_KEYS, ...CANNOT_TELL].filter((e) => e.reason.trim() === '')).toEqual([]);
  });

  it('every key sent is one the handler reads, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.unread, UNREAD_KEYS.map(keyId))).toEqual(NONE);
  });

  it('every command can be decided, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.undecided, CANNOT_TELL.map(commandId))).toEqual(NONE);
  });
});
