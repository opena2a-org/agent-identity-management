import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every query parameter a curl command in the Markdown sends to the AIM
 * backend is one the backend reads on that request.
 *
 * tests/markdown-curl-body-fields.test.ts holds this for the fields of a JSON
 * body, and tests/query-params-sdks-examples.test.ts for the parameters the
 * SDKs' and examples' code sends. A filter, page size or sort key that no code
 * reads gets the unfiltered or default answer with no error. The tests this one
 * follows export nothing (and importing a test file would run its tests a
 * second time), so the readers it needs are repeated here.
 *
 * THE COMMANDS. As in tests/markdown-curl-body-fields.test.ts: the tracked
 * Markdown files at the root and under docs/, examples/, sdk/, infrastructure/,
 * apps/ and tests/, without node_modules and build output; each curl command in
 * a shell block or an inline code span. A command is kept when its URL carries
 * a query string (or -G turns its data into one) and its path is under /api/ or
 * is one the backend registers, such as /.well-known/agent.json.
 *
 * THE ROUTE. Method and path are matched to the routes apps/backend/cmd/server
 * registers; a path parameter of the route matches any one segment.
 *
 * THE READS. c.Query("name"), c.Bind().Query(&v) and c.QueryParser(&v) (the
 * struct's `query` names, matched without regard to case), and
 * fiber.Query[T](c, "name"), in the handler, in the functions it hands its
 * fiber.Ctx to (a name passed as an argument is followed), and in the route's
 * middleware: that written on the registration and that of each Use() whose
 * prefix holds the path.
 *
 * KNOWN_GAPS lists what is sent today and not read, or cannot be decided. The
 * Markdown and the backend are left as they are. An unlisted gap fails, and so
 * does a listed one that is no longer found, so the list can only shrink.
 * Nothing is run and nothing is sent.
 */

/** A query parameter a documented command sends and no code reads. */
interface Gap {
  file: string;
  /** Line (1-based) the curl command starts on. */
  line: number;
  /** Method and path; a variable or placeholder segment is written :param. */
  route: string;
  /** The query parameter's name. */
  name: string;
  /** For the reader; not matched. */
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [];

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

// --- The curl commands that carry a query string ---

const DATA_FLAGS = ['--data-urlencode', '--data-binary', '--data-raw', '--data', '--json', '-d'];
/** Other curl options that take a value in the next word. */
const VALUE_FLAGS = new Set([
  '-H', '--header', '-o', '--output', '-u', '--user', '-A', '--user-agent', '-b', '--cookie', '-c', '--cookie-jar',
  '-w', '--write-out', '-m', '--max-time', '--connect-timeout', '--retry', '--retry-delay', '-e', '--referer',
  '-F', '--form', '-x', '--proxy', '--cacert', '--cert', '--key', '-E', '--resolve', '-K', '--config',
]);

interface Command {
  file: string;
  line: number;
  method: string;
  /** The path without host and query; a variable or placeholder segment is written :param. */
  path: string;
  /** The names of the query parameters, each once. */
  names: string[];
}

/** The path of a URL, as in tests/markdown-curl-body-fields.test.ts. */
function pathOf(url: string): string {
  const path = url
    .replace(/[?#].*$/, '')
    .replace(/^[a-z][a-z0-9+.-]*:\/\/[^/]*/i, '')
    .replace(/^[^/]+(?=\/)/, '')
    .split('/')
    .map((s) => (/\$|^\{[^}]*\}$|^<[^>]*>$/.test(s) ? ':param' : s))
    .join('/');
  return path.length > 1 ? path.replace(/\/+$/, '') : path;
}

/** The names of the name=value pairs of a query string. */
function namesOf(query: string): string[] {
  return query
    .split('&')
    .map((pair) => pair.split('=')[0].replace(/\+/g, ' '))
    .filter((name) => name !== '')
    .map((name) => name.replace(/(?:%[0-9A-Fa-f]{2})+/g, (run) => decodeURIComponent(run)));
}

/** Reads the words of one curl command, or null when it sends no query parameter. */
function readCommand(file: string, line: number, words: readonly Word[]): Command | null {
  let method: string | null = null;
  let url: string | null = null;
  let get = false;
  let head = false;
  const data: string[] = [];
  for (let i = 0; i < words.length; i++) {
    const w = words[i];
    const flag = w.quoted === 0 || w.plain.startsWith('-') ? w.text : '';
    const glued = DATA_FLAGS.map((f) => (f === '-d' ? f : `${f}=`)).find((f) => flag !== f && w.plain.startsWith(f) && flag.startsWith(f));
    if (DATA_FLAGS.includes(flag)) {
      if (words[i + 1]) data.push(words[++i].text);
    } else if (glued) {
      data.push(w.text.slice(glued.length));
    } else if (flag === '-X' || flag === '--request') {
      method = words[++i]?.text ?? null;
    } else if (/^(?:-X|--request=)[A-Za-z]+$/.test(flag)) {
      method = flag.replace(/^(?:-X|--request=)/, '');
    } else if (flag === '--url') {
      url = words[++i]?.text ?? null;
    } else if (flag === '--get' || /^-[sSfkLivg]*G[sSfkLivg]*$/.test(flag)) {
      get = true;
    } else if (flag === '--head' || /^-[sSfkLivg]*I[sSfkLivg]*$/.test(flag)) {
      head = true;
    } else if (VALUE_FLAGS.has(flag)) {
      i++;
    } else if (!flag.startsWith('-') && !/^\d*[<>]/.test(w.plain)) {
      url ??= w.text;
    } else if (/^\d*[<>]+$/.test(w.plain)) {
      i++;
    }
  }
  if (url === null) return null;
  const written = /\?([^#]*)/.exec(url)?.[1] ?? '';
  const names = [...new Set([...namesOf(written), ...(get ? data.flatMap(namesOf) : [])])];
  if (names.length === 0) return null;
  const implied = head ? 'HEAD' : get || data.length === 0 ? 'GET' : 'POST';
  return { file, line, method: (method ?? implied).toUpperCase(), path: pathOf(url), names };
}

/** The curl commands of a document that carry a query string. */
function queryCommands(file: string, markdown: string): Command[] {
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
  /** Middleware written on the registration, or added by the router it is registered on. */
  middleware: { expr: string; within: GoFunc }[];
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
function registeredRoutes(
  texts: readonly string[],
  funcs: readonly GoFunc[],
): { routes: Registration[]; uses: Use[] } {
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

  const uses: Use[] = [];
  const routes: Registration[] = [];
  const callRe = new RegExp(`([\\w.]+)\\.(${REGISTER_METHODS.join('|')})\\(`, 'g');
  for (const f of funcs) {
    const env = environment(f);
    for (const m of f.body.matchAll(/\b(\w+)\.Use\(/g)) {
      const args = callArgs(f.body, m.index! + m[0].length - 1);
      const path = evalString(args[0] ?? '', consts);
      for (const prefix of env.get(m[1]) ?? []) {
        for (const expr of path === null ? args : args.slice(1)) uses.push({ prefix: prefix + (path ?? ''), expr, within: f });
      }
    }
    // A router made by a wrapper adds the middleware its type's methods name.
    const added = new Map<string, { expr: string; within: GoFunc }[]>();
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)) {
      const type = wrapperFactories.has(m[2]) ? byName.get(m[2])!.results : null;
      if (!type) continue;
      const methods = funcs.filter((g) => g.receiverType === type);
      added.set(
        m[1],
        methods.flatMap((g) => calls(g.body).filter((c) => c.name.startsWith('middleware.')).map((c) => ({ expr: `${c.name}()`, within: g }))),
      );
    }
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
        const inline = args.slice(add ? 2 : 1, -1).map((expr) => ({ expr, within: f }));
        const middleware = [...inline, ...(added.get(m[1]) ?? [])];
        for (const method of methods) routes.push({ method, path: prefix + path, handler: args[args.length - 1], func: f, middleware });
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
        const middleware = entry.flatMap((p) => calls(p).filter((c) => c.name.startsWith('middleware.')).map((c) => ({ expr: `${c.name}()`, within: tableFunc })));
        routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, handler, func: tableFunc, middleware });
      }
    }
  }
  return { routes, uses };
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

// --- From a route to the query parameters its request is read for ---

/** A Use() call: middleware for every route under the prefix. */
interface Use {
  prefix: string;
  expr: string;
  within: GoFunc;
}

interface GoPackage {
  texts: string[];
  funcs: Map<string, GoFunc>;
}

/** What is read of the query string. */
interface Reads {
  /** Names read as written. */
  names: Set<string>;
  /** Names of bound struct fields, lower-cased: the binder ignores case. */
  bound: Set<string>;
  /** Reads whose names this test cannot tell. */
  unknown: string[];
}

class Backend {
  readonly routes: Registration[];
  private readonly uses: Use[];
  private readonly sources = new Map<string, string[]>();
  private readonly packages = new Map<string, GoPackage>();

  /** The Go files' source by path; the routes are read from package main. */
  constructor(files: ReadonlyMap<string, string>) {
    for (const src of files.values()) {
      const name = /^package\s+(\w+)/m.exec(src)?.[1] ?? '';
      this.sources.set(name, [...(this.sources.get(name) ?? []), src]);
    }
    const main = this.pkg('main');
    const registered = main ? registeredRoutes(main.texts, [...main.funcs.values()]) : { routes: [], uses: [] };
    this.routes = registered.routes;
    this.uses = registered.uses;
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
    // A parameter of the registering function, or a local it fills from a call, as main() does.
    const made = new RegExp(`\\b${parts[0]}\\s*:=\\s*(\\w+)\\(`).exec(within.body)?.[1];
    let type = (within.params.find((p) => p.name === parts[0])?.type ?? main.funcs.get(made ?? '')?.results)?.replace(/^\*/, '');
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

  /** What the handler, its helpers and the route's middleware read; null when the handler cannot be followed. */
  reads(route: Registration): Reads | null {
    const out: Reads = { names: new Set(), bound: new Set(), unknown: [] };
    const handler = this.handler(route.handler, route.func);
    if (!handler) return null;
    const seen = new Set<string>();
    this.collect(handler.pkg, handler, new Map(), out, seen);
    const under = this.uses.filter((u) => u.prefix === '' || route.path === u.prefix || route.path.startsWith(`${u.prefix.replace(/\/$/, '')}/`));
    for (const { expr, within } of [...route.middleware, ...under]) {
      const name = /^([\w.]+?)(?:\(.*\))?$/s.exec(expr)?.[1];
      const found = name ? this.callee(within.pkg, within, name) : null;
      if (found) this.collect(found.pkg, found.func, new Map(), out, seen);
    }
    return out;
  }

  /** Adds the query reads of `f`; `values` holds the string arguments its caller wrote. */
  private collect(pkg: string, f: GoFunc, values: ReadonlyMap<string, string>, out: Reads, seen: Set<string>): void {
    const key = `${pkg}.${f.name} ${JSON.stringify([...values])}`;
    if (seen.has(key)) return;
    seen.add(key);
    // The function's own fiber.Ctx, and those of the closures it returns.
    const ctxs = new Set([
      ...f.params.filter((p) => p.type === 'fiber.Ctx').map((p) => p.name),
      ...[...f.body.matchAll(/\b(\w+)\s+fiber\.Ctx\b/g)].map((m) => m[1]),
    ]);
    const all = calls(f.body);
    const valueOf = (expr: string) => values.get(expr) ?? evalString(expr, goStringConstants(this.pkg(pkg)?.texts ?? []));
    const read = (expr: string) => {
      const name = valueOf(expr);
      if (name === null) out.unknown.push(`${f.name} reads a query parameter named ${expr}`);
      else out.names.add(name);
    };
    for (const ctx of ctxs) {
      for (const m of f.body.matchAll(new RegExp(`(?<![\\w.])${ctx}\\.Query\\(`, 'g'))) {
        read(callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '');
      }
      for (const m of f.body.matchAll(/\bfiber\.Query(?:\[[^\]\n]*\])?\(/g)) {
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        if (args[0] === ctx) read(args[1] ?? '');
      }
      const binds = new RegExp(`(?<![\\w.])${ctx}\\.(?:Bind\\(\\)(?:\\.\\w+\\(\\))*\\.Query|QueryParser)\\(`, 'g');
      for (const m of f.body.matchAll(binds)) {
        this.bindInto(pkg, f, callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '', m.index!, out);
      }
      if (new RegExp(`(?<![\\w.])${ctx}\\.(?:Queries\\(|Request\\(\\)\\.URI\\(\\)\\.(?:QueryArgs|QueryString)\\()`).test(f.body)) {
        out.unknown.push(`${f.name} reads the query string by hand`);
      }
    }
    for (const call of all) {
      const handed = call.args.some((a) => ctxs.has(a));
      const next = this.callee(pkg, f, call.name);
      // A middleware factory may build on another one, which is given no context here.
      if (!next || (!handed && next.func.results !== 'fiber.Handler')) continue;
      const passed = new Map<string, string>();
      next.func.params.forEach((p, i) => {
        const value = valueOf(call.args[i] ?? '');
        if (value !== null) passed.set(p.name, value);
      });
      this.collect(next.pkg, next.func, passed, out, seen);
    }
  }

  /** Adds the names a binding into `target` (an argument such as &req) of `f`, at offset `at`, reads. */
  private bindInto(pkg: string, f: GoFunc, target: string, at: number, out: Reads): void {
    const variable = /^&?(\w+)$/.exec(target)?.[1] ?? '';
    const before = f.body.slice(0, at);
    const declared = [...before.matchAll(new RegExp(`\\bvar\\s+${variable}\\s+|\\b${variable}\\s*:=\\s*(?:&|new\\()?`, 'g'))].pop();
    const type = declared ? f.body.slice(declared.index! + declared[0].length) : '';
    const inline = /^struct\s*\{/.exec(type);
    let body: string | null = null;
    if (inline) {
      body = insideBraces(type, inline[0].length - 1);
    } else {
      const named = /^(?:(\w+)\.)?(\w+)(?![\w.[])/.exec(type);
      if (named) {
        const local = named[1] ? null : new RegExp(`\\btype\\s+${named[2]}\\s+struct\\s*\\{`).exec(before);
        body = local ? insideBraces(before, local.index + local[0].length - 1) : this.structBody(named[1] ?? pkg, named[2]);
      }
    }
    if (body === null) {
      out.unknown.push(`${f.name} binds the query into ${target}, whose fields cannot be read`);
      return;
    }
    for (const declaration of fieldDeclarations(body)) {
      const tagged = /`([^`]*)`$/.exec(declaration);
      const tag = tagged && /(?:^|\s)query:"([^"]*)"/.exec(tagged[1])?.[1].split(',')[0];
      if (tag === '-') continue;
      if (tag) {
        out.bound.add(tag.toLowerCase());
        continue;
      }
      const rest = (tagged ? declaration.slice(0, tagged.index) : declaration).trim();
      const fields = /^(\w+(?:\s*,\s*\w+)*)\s/.exec(rest)?.[1];
      if (!fields) out.unknown.push(`${f.name} binds the query into a struct that embeds ${rest}`);
      for (const field of (fields ?? '').split(/\s*,\s*/)) if (/^[A-Z]/.test(field)) out.bound.add(field.toLowerCase());
    }
  }
}

// --- The check ---

interface Findings {
  /** The commands to the AIM API, those with no route included. */
  commands: Command[];
  /** Commands whose route and handler were found. */
  resolved: Command[];
  /** Parameters compared with what is read. */
  parameters: number;
  gaps: { id: string; text: string }[];
}

const gapId = (g: { file: string; line: number; route: string; name: string }) => `${g.file}:${g.line} ${g.route} ?${g.name}`;

function check(commands: readonly Command[], backend: Backend): Findings {
  const out: Findings = { commands: [], resolved: [], parameters: 0, gaps: [] };
  for (const command of commands) {
    const route = backend.match(command.method, command.path);
    // Another server's endpoint: neither under /api/ nor registered by the backend.
    if (!route && !command.path.startsWith('/api/')) continue;
    out.commands.push(command);
    const reads = route && backend.reads(route);
    if (reads) out.resolved.push(command);
    for (const name of command.names) {
      const id = gapId({ ...command, route: `${command.method} ${command.path}`, name });
      const gap = (why: string) => out.gaps.push({ id, text: `${id} ${why}` });
      if (!route) gap('cannot be decided: the path matches no registered route');
      else if (!reads) gap(`cannot be decided: the handler ${route.handler} cannot be followed to a function`);
      else {
        out.parameters++;
        if (reads.names.has(name) || reads.bound.has(name.toLowerCase())) continue;
        if (/[$`]/.test(name)) gap('cannot be decided: the name is a shell variable');
        else if (reads.unknown.length > 0) gap(`cannot be decided: ${reads.unknown.join('; ')}`);
        else gap('is read by no code on this route');
      }
    }
  }
  return out;
}

/** The gaps the list does not name, and the list's entries that are no longer found. */
function compareWithList(found: Findings['gaps'], listed: readonly string[]): { unlisted: string[]; stale: string[] } {
  return {
    unlisted: found.filter((f) => !listed.includes(f.id)).map((f) => f.text),
    stale: listed.filter((id) => !found.some((f) => f.id === id)).map((id) => `${id}: no longer a gap; remove the entry or correct its line`),
  };
}

const NONE = { unlisted: [], stale: [] };

describe('the curl query parameter checker, on a made-up page and backend', () => {
  const page = (...commands: string[]) => `Text.\n\n\`\`\`bash\n${commands.join('\n')}\n\`\`\`\n`;
  const server = new Backend(
    new Map([
      [
        'server/main.go',
        `package main
type Handlers struct {
	Thing *handlers.ThingHandler
}
func mount(app *fiber.App, h *Handlers) {
	v1 := app.Group("/api/v1")
	things := v1.Group("/things")
	things.Use(middleware.Tenant())
	things.Get("/:id/parts", middleware.Trace("trace"), h.Thing.List)
	v1.Get("/others", h.Thing.List)
	v1.Get("/byhand", h.Thing.ByHand)
}
func main() {
	app := fiber.New()
	h := newHandlers()
	mount(app, h)
	app.Get("/.well-known/card", h.Thing.List)
}
func newHandlers() *Handlers { return &Handlers{} }
`,
      ],
      [
        'handlers/thing.go',
        `package handlers
type Filter struct {
	Status string \`query:"status"\`
	Sort   string
}
func page(c fiber.Ctx, name string) string { return c.Query(name) }
func (h *ThingHandler) List(c fiber.Ctx) error {
	var f Filter
	_ = c.Bind().Query(&f)
	_ = c.Query("q", "all") // c.Query("commented")
	_ = page(c, "limit")
	_ = h.db.Query("select")
	return nil
}
func (h *ThingHandler) ByHand(c fiber.Ctx) error {
	_ = c.Queries()
	return nil
}
`,
      ],
      [
        'middleware/m.go',
        `package middleware
func Tenant() fiber.Handler {
	return func(c fiber.Ctx) error { _ = c.Query("tenant"); return c.Next() }
}
func Trace(prefix string) fiber.Handler {
	return func(c fiber.Ctx) error { _ = c.Query("trace"); return c.Next() }
}
`,
      ],
    ]),
  );
  const run = (...commands: string[]) => check(queryCommands('made-up.md', page(...commands)), server);
  const unread = (command: string) => run(command).gaps.map((g) => g.id.slice(g.id.indexOf('?') + 1));

  it('reports a planted parameter by file, line, route and name', () => {
    const found = run('echo first', 'curl -s \\\n  "$URL/api/v1/things/$ID/parts?limit=5&colour=red"');
    expect(found.gaps.map((g) => g.text)).toEqual(['made-up.md:5 GET /api/v1/things/:param/parts ?colour is read by no code on this route']);
    expect(found.resolved).toHaveLength(1);
    expect(found.parameters).toBe(2);
    const id = found.gaps[0].id;
    expect(compareWithList(found.gaps, []).unlisted).toHaveLength(1);
    expect(compareWithList(found.gaps, [id])).toEqual(NONE);
    expect(compareWithList([], [id]).stale).toHaveLength(1);
  });

  it('counts the reads of the handler, its helpers and the middleware of the route', () => {
    expect(unread(`curl "$URL/api/v1/things/1/parts?q=a&limit=1&status=x&SORT=y&tenant=t&trace=1"`)).toEqual([]);
    expect(unread(`curl "$URL/api/v1/others?q=a&tenant=t&trace=1&commented=1&name=n"`)).toEqual(['tenant', 'trace', 'commented', 'name']);
    expect(unread(`curl "$URL/.well-known/card?q=a&tenant=t"`)).toEqual(['tenant']);
    expect(unread(`curl -G $URL/api/v1/others --data-urlencode "q=a b" -d page=2`)).toEqual(['page']);
  });

  it('reports what it cannot decide, and leaves out other servers and commands with no query', () => {
    expect(run('curl "$URL/api/v1/nowhere?a=1"').gaps[0].text).toContain('matches no registered route');
    expect(run('curl "$URL/api/v1/byhand?a=1"').gaps[0].text).toContain('reads the query string by hand');
    expect(run('curl -X DELETE "$URL/api/v1/others?q=1"').resolved).toEqual([]);
    expect(run('curl "http://localhost:9090/metrics?a=1"').commands).toEqual([]);
    expect(run('curl $URL/api/v1/others', `curl $URL/api/v1/others -d 'q=1'`).commands).toEqual([]);
  });
});

describe('the query parameters the curl commands in the Markdown send are ones the backend reads', () => {
  const files = documents();
  const commands = files.flatMap((f) => queryCommands(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const goFiles = trackedFiles('apps/backend/cmd/server', 'apps/backend/internal').filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'));
  const backend = new Backend(new Map(goFiles.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const found = check(commands, backend);

  it('finds curl commands with a query string and resolves them to routes', () => {
    console.log(
      `${files.length} Markdown files, ${found.commands.length} curl commands to the AIM API with a query string, ` +
        `${found.resolved.length} resolved to a route, ${found.parameters} query parameters checked, ${found.gaps.length} gaps`,
    );
    expect(found.commands.length).toBeGreaterThan(0);
    expect(found.resolved.length).toBeGreaterThan(0);
    expect(found.parameters).toBeGreaterThan(0);
  });

  it('lists each gap once, with a one-line reason', () => {
    const ids = KNOWN_GAPS.map(gapId);
    expect(ids.filter((id, i) => ids.indexOf(id) !== i)).toEqual([]);
    expect(KNOWN_GAPS.filter((g) => g.reason.trim() === '' || g.reason.includes('\n'))).toEqual([]);
  });

  it('every parameter sent is read, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.gaps, KNOWN_GAPS.map(gapId))).toEqual(NONE);
  });
});
