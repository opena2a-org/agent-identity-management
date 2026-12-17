import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, readdirSync, statSync } from 'fs';
import { join } from 'path';
/**
 * Every JSON field the Java SDK's requests send is one the backend's handler
 * for that route reads.
 *
 * tests/sdk-request-body-fields.test.ts holds this for the Python and
 * TypeScript SDKs and leaves the Java SDK out; this test covers the Java SDK
 * the same way and reads the backend the same way (the route table, the
 * handlers' body structs, UnmarshalFlexibleJSON; those helpers are copied
 * here because the tests share no code). A body field the SDK sends that no
 * handler reads is dropped without a word, so the call looks as if it worked.
 * Source is read as text only; no Java, Maven, server or network is needed.
 *
 * THE JAVA SDK'S FIELDS. The tracked .java files under
 * sdk/java/src/main/java. A request is a call to a post/put/patch/postWithSignature
 * helper (path, json) or (client, path, json), or a `.post/.put/.patch(body)` on an
 * OkHttp `new Request.Builder()` chain with `.url(...)`. The address is the
 * string a `+` of literals, `static final String` constants and local String
 * variables gives; any other part (aimUrl, an id) is one path parameter. The
 * body is read through `x.toString()`, `objectMapper.writeValueAsString(x)`,
 * a String variable assigned either, or `RequestBody.create(...)`. The
 * fields of x are the literal keys of its put/set/putArray/putObject calls
 * (every branch counts) when x is an ObjectNode or a Map made in the method,
 * the fields of the ObjectNode a same-file method returns, or the
 * @JsonProperty names of a request class of the SDK (a WRITE_ONLY or
 * @JsonIgnore field is not sent).
 *
 * NOT JUDGED. A request whose route, body or handler cannot be read this way
 * (a body built by the caller, a key that is computed, an address made by a
 * helper, a body of {}) is counted and printed with its file and reason, not
 * guessed at; the test states the count and asserts a floor on the judged
 * requests (JUDGED_FLOOR).
 *
 * KNOWN_GAPS lists the mismatches found today, one per Java file, route and
 * field. An unlisted mismatch fails, and so does a listed one that no longer
 * is one.
 */
const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const SERVER_DIR = join(REPO_ROOT, 'apps', 'backend', 'cmd', 'server');
const SERVER_DIR_REL = 'apps/backend/cmd/server';

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'] as const;

// --- The route table, read from the Go source (as in tests/docs-api-routes.test.ts) ---

interface Registration {
  /** Upper-case method, or ALL for fiber's All(). */
  method: string;
  path: string;
  /** The handler expression last in the call (h.Admin.ListUsers), or null where the route table builds the call. */
  handler: string | null;
  file: string;
  line: number;
}

interface Unresolved {
  file: string;
  line: number;
  func: string;
  call: string;
  why: string;
}

interface GoFunc {
  file: string;
  /** The function's name, or Type.method for a method. */
  name: string;
  receiverType: string | null;
  params: { name: string; type: string }[];
  results: string;
  body: string;
  /** Offset of the body in the file's text, for line numbers. */
  bodyAt: number;
  text: string;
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

function lineAt(text: string, at: number): number {
  let n = 1;
  for (let i = 0; i < at && i < text.length; i++) if (text[i] === '\n') n++;
  return n;
}

function goFunctions(file: string, text: string): GoFunc[] {
  const out: GoFunc[] = [];
  const head = /^func\s+(?:\(\s*\w+\s+\*?(\w+)\s*\)\s*)?(\w+)\s*\(/gm;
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
    const receiverType = m[1] ?? null;
    out.push({
      file,
      name: receiverType ? `${receiverType}.${m[2]}` : m[2],
      receiverType,
      params,
      results: text.slice(paramsEnd, bodyOpen).trim(),
      body: text.slice(bodyOpen, bodyEnd),
      bodyAt: bodyOpen,
      text,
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
 * base path in front, and each row's handler is the field of the handlers
 * value the server builds that the row names.
 */
const TABLE_DRIVEN = [{ registrar: 'mountSDKAPIRoutes', table: 'sdkAPIRouteTable', base: 'sdkAPIBasePath', handlers: 'sdkAPIHandlers' }];

interface RouteTable {
  routes: Registration[];
  unresolved: Unresolved[];
}

/** The handler a registration call names: its last argument after the path (and methods for Add). */
function handlerOf(method: string, args: string[]): string | null {
  const first = method === 'Add' ? 2 : 1;
  return args.length > first ? args[args.length - 1].trim() : null;
}

/** The routes the Go package in `dir` registers, read as text. */
function readRouteTable(dir: string = SERVER_DIR, dirRel: string = SERVER_DIR_REL): RouteTable {
  const files = readdirSync(dir)
    .filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))
    .sort();
  return routeTableFrom(new Map(files.map((f) => [`${dirRel}/${f}`, readFileSync(join(dir, f), 'utf8')])));
}

/** The routes a Go package registers, from its files' source keyed by path. */
function routeTableFrom(sources: Map<string, string>): RouteTable {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const consts = goStringConstants([...texts.values()]);
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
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
  const environment = (f: GoFunc, unresolved: Unresolved[] | null) => {
    const env = new Map<string, Set<string>>();
    for (const [name, set] of paramPrefixes.get(f.name) ?? []) env.set(name, new Set(set));
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*fiber\.New\(/g)) env.set(m[1], new Set(['']));
    const assigns = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\.Group\(/g)];
    const wrapped = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)].filter((m) => wrapperFactories.has(m[2]));
    const reported = new Set<number>();
    for (let changed = true; changed; ) {
      changed = false;
      for (const m of assigns) {
        const base = env.get(m[2]);
        if (!base || env.has(m[1])) continue;
        const arg = callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '';
        const path = evalString(arg, consts);
        if (path === null) {
          if (reported.has(m.index!)) continue;
          reported.add(m.index!);
          unresolved?.push({ file: f.file, line: lineAt(f.text, f.bodyAt + m.index!), func: f.name, call: `${m[1]} := ${m[2]}.Group(${arg})`, why: 'the group prefix is not a constant string' });
          continue;
        }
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
      const env = environment(f, null);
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
  const unresolved: Unresolved[] = [];
  const tableRegistrars = new Map(TABLE_DRIVEN.map((t) => [t.registrar, t]));
  const callRe = new RegExp(`([\\w.]+)\\.(${REGISTER_METHODS.join('|')})\\(`, 'g');

  for (const f of funcs) {
    const env = environment(f, unresolved);
    const table = tableRegistrars.get(f.name);
    let tableRead = false;
    for (const m of f.body.matchAll(callRe)) {
      const receiver = m[1];
      const method = m[2];
      const open = m.index! + m[0].length - 1;
      const args = callArgs(f.body, open);
      const line = lineAt(f.text, f.bodyAt + m.index!);
      const call = `${receiver}.${method}(${args.slice(0, method === 'Add' ? 2 : 1).join(', ')}, …)`;
      const pathArg = (method === 'Add' ? args[1] : args[0]) ?? '';
      const path = evalString(pathArg, consts);
      const prefixes = env.get(receiver);

      if (!prefixes) {
        // A forwarding call inside a wrapper type's method: its routes are read where the wrapper is used.
        if (f.receiverType && wrapperTypes.has(f.receiverType)) continue;
        // Not a router we know: a header read, an HTTP client. Report it only if it looks like a route.
        if (path !== null && path.startsWith('/')) {
          unresolved.push({ file: f.file, line, func: f.name, call, why: `${receiver} is not a router the reader could follow` });
        }
        continue;
      }
      if (prefixes.size === 0) {
        unresolved.push({ file: f.file, line, func: f.name, call, why: `no caller passes ${receiver} a router with a known prefix` });
        continue;
      }
      let methods: string[];
      if (method === 'Add') {
        const list = (args[0] ?? '').match(/^\[\]string\{(.*)\}$/s);
        const names = list ? splitTop(list[1]).map((a) => (a.match(/^http\.Method(\w+)$/) ? a.slice(11).toUpperCase() : evalString(a, consts))) : null;
        if (!names || names.some((n) => n === null)) {
          unresolved.push({ file: f.file, line, func: f.name, call, why: 'the methods are not constant' });
          continue;
        }
        methods = names as string[];
      } else {
        methods = [method.toUpperCase()];
      }
      if (path === null) {
        if (table) {
          tableRead = true;
          continue;
        }
        unresolved.push({ file: f.file, line, func: f.name, call, why: 'the path is not a constant string' });
        continue;
      }
      for (const prefix of prefixes) {
        for (const verb of methods) routes.push({ method: verb, path: prefix + path, handler: handlerOf(method, args), file: f.file, line });
      }
    }

    if (table && tableRead) {
      const tableFunc = byName.get(table.table);
      const base = consts.get(table.base);
      const prefixes = [...(paramPrefixes.get(f.name)?.values() ?? [])].flatMap((s) => [...s]);
      if (!tableFunc || base === undefined || prefixes.length === 0) {
        unresolved.push({ file: f.file, line: lineAt(f.text, f.bodyAt), func: f.name, call: `${table.table}()`, why: 'the route table, its base path or its router could not be read' });
        continue;
      }
      const entries = [...tableFunc.body.matchAll(/Method:\s*http\.Method(\w+)\s*,\s*Path:\s*([^,}\n]+)/g)];
      const methodCount = [...tableFunc.body.matchAll(/\bMethod:/g)].length;
      if (entries.length !== methodCount) {
        unresolved.push({ file: tableFunc.file, line: lineAt(tableFunc.text, tableFunc.bodyAt), func: tableFunc.name, call: `${table.table}()`, why: `${methodCount - entries.length} of its ${methodCount} entries are not written as Method: http.MethodX, Path: …` });
      }
      // The handler a row names (Handler: h.X) is the one the handlers value built for the table gives X.
      const fieldHandlers = new Map<string, string>();
      for (const t of texts.values()) {
        for (const m of t.matchAll(new RegExp(String.raw`\b${table.handlers}\{`, 'g'))) {
          const open = m.index! + m[0].length - 1;
          for (const kv of splitTop(t.slice(open + 1, closeOf(t, open) - 1))) {
            const pair = kv.match(/^(\w+)\s*:\s*([\w.]+)$/);
            if (pair) fieldHandlers.set(pair[1], pair[2]);
          }
        }
      }
      entries.forEach((e, k) => {
        const line = lineAt(tableFunc.text, tableFunc.bodyAt + e.index!);
        const path = evalString(e[2].trim(), consts);
        if (path === null) {
          unresolved.push({ file: tableFunc.file, line, func: tableFunc.name, call: `Path: ${e[2].trim()}`, why: 'the path is not a constant string' });
          return;
        }
        const row = tableFunc.body.slice(e.index!, k + 1 < entries.length ? entries[k + 1].index! : undefined);
        const field = row.match(/\bHandler:\s*\w+\.(\w+)/)?.[1];
        const handler = field ? (fieldHandlers.get(field) ?? null) : null;
        for (const prefix of prefixes) routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, handler, file: tableFunc.file, line });
      });
    }
  }
  return { routes, unresolved };
}
/** Stands for one interpolated or concatenated part of a text. */
const HOLE = '\uE000';

/** The characters a path is written with (a placeholder may be :x, {x} or <x>). */
const PATH_CHARS = /[A-Za-z0-9_.~:{}<>%*\uE000/-]/;
const METHOD_BEFORE = new RegExp(String.raw`\b(${METHODS.join('|')})\b[\s"'\x60]*(?:https?:\/\/[^\s\/"'\x60]+|localhost:\d+|\uE000)?$`);
const HOST_BEFORE = /(?:https?:\/\/[^\s/"'`]+|localhost:\d+)$/;
const PLACEHOLDER_SEGMENT = /^(?::\w+\??|\{[^}]*\}|<[^>]+>)$/;

/** The paths under /api/v1 a text holds, with the method the text shows before each. */
function pathsIn(text: string): { path: string; method: string | null; query: string }[] {
  const out: { path: string; method: string | null; query: string }[] = [];
  for (let at = text.indexOf('/api/v1'); at >= 0; at = text.indexOf('/api/v1', at + 1)) {
    const before = text.slice(0, at);
    const prev = before.slice(-1);
    if (!(before === '' || /[\s"'`(=\uE000]/.test(prev) || HOST_BEFORE.test(before))) continue;
    let end = at;
    while (end < text.length && PATH_CHARS.test(text[end])) end++;
    // The query is what follows a ? straight after the path, up to a fragment, a space or a quote.
    const query = text[end] === '?' ? text.slice(end + 1).split(/[#\s"'`]/)[0] : '';
    let raw = text.slice(at, end).replace(/[.,;:]+$/, '');
    if (raw.includes('*') || raw.endsWith('/') || raw === '/api/v1') continue;
    // A part joined straight onto the last written segment (`/agents${query}`) is a query the code built, not a segment.
    raw = raw.replace(/([^/\uE000])\uE000+$/, '$1');
    raw = raw
      .split('/')
      .map((s) => (s.includes(HOLE) || PLACEHOLDER_SEGMENT.test(s) ? ':param' : s))
      .join('/');
    if (!/^\/api\/v1\//.test(raw)) continue;
    const m = before.match(METHOD_BEFORE);
    out.push({ path: raw, method: m ? m[1] : null, query });
  }
  return out;
}

// --- Matching ---

function segments(path: string): string[] {
  return path.replace(/\/+$/, '').split('/');
}

/** Whether a registered path's segments take the web app's: :param matches one segment, a wildcard the rest. */
function routeMatches(route: string[], web: string[]): boolean {
  for (let i = 0; i < route.length; i++) {
    const r = route[i];
    if (r === '*') return web.length >= i;
    if (r === '+') return web.length > i && web[i] !== '';
    if (i >= web.length) return r.startsWith(':') && r.endsWith('?') && i === route.length - 1;
    const w = web[i];
    if (r.startsWith(':')) {
      if (w === '') return false;
      continue;
    }
    if (w === ':param' || r !== w) return false;
  }
  return route.length === web.length;
}

/** The non-test Go files of apps/backend, tracked, relative to the repository's root. */
function backendFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'apps/backend'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.endsWith('.go') && !p.endsWith('_test.go'))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}
/** A request whose JSON body names its fields in the source. */
interface SentBody {
  file: string;
  line: number;
  /** Upper-case method. */
  method: string;
  /** The path, every parameter written :param. */
  path: string;
  /** The body's field names, as written. */
  fields: string[];
}

/** A request with a JSON body that cannot be judged statically. */
interface Unjudged {
  file: string;
  line: number;
  why: string;
}
// --- The JSON fields the backend's handlers read ---

const CTX_TYPE = /^\*?fiber\.Ctx$/;
const GO_NAME = '[A-Za-z_]\\w*';

/**
 * What a handler reads of the body: the field names, or why that cannot be
 * said. `flexible` marks a body parsed by utils.UnmarshalFlexibleJSON, which
 * turns every snake_case key into camelCase before the struct reads it.
 */
type BodyReads = { fields: Set<string>; flexible: boolean } | { why: string };

/** The key UnmarshalFlexibleJSON hands on for a key (snakeToCamel in apps/backend/internal/infrastructure/utils/json.go). */
function snakeToCamel(key: string): string {
  if (!key.includes('_')) return key;
  return key
    .split('_')
    .map((p, i) => (i > 0 && p.length > 0 ? p[0].toUpperCase() + p.slice(1) : p))
    .join('');
}

interface BackendBodies {
  readsOf(handler: string | null): BodyReads;
  contextFunctions: number;
}

/** The type declarations of the package sources by name: a struct's `{ ... }` text, or the rest of the line. */
function goTypes(texts: Iterable<string>): Map<string, string[]> {
  const out = new Map<string, string[]>();
  const put = (name: string, def: string) => out.set(name, [...(out.get(name) ?? []), def]);
  for (const t of texts) {
    for (const m of t.matchAll(new RegExp(String.raw`^type\s+(${GO_NAME})\s+(?=\S)`, 'gm'))) {
      const rest = t.slice(m.index! + m[0].length);
      if (rest.startsWith('struct')) {
        const open = m.index! + m[0].length + rest.indexOf('{');
        put(m[1], t.slice(open, closeOf(t, open)));
      } else if (!rest.startsWith('(')) put(m[1], rest.split('\n')[0].trim());
    }
    for (const b of t.matchAll(/^type\s*\(/gm)) {
      const end = closeOf(t, b.index! + b[0].length - 1);
      const block = t.slice(b.index! + b[0].length, end - 1);
      for (const m of block.matchAll(new RegExp(String.raw`^\t(${GO_NAME})\s+struct\s*\{`, 'gm'))) {
        const open = m.index! + m[0].length - 1;
        put(m[1], block.slice(open, closeOf(block, open)));
      }
    }
  }
  return out;
}

/** The json names of a struct's text (`{ ... }`), following embedded structs of the package. */
function structJsonNames(struct: string, types: Map<string, string[]>, seen: Set<string> = new Set()): string[] {
  const inner = struct.slice(struct.indexOf('{') + 1, struct.lastIndexOf('}'));
  const logical: string[] = [];
  let current = '';
  let depth = 0;
  for (const line of inner.split('\n')) {
    current += (current ? ' ' : '') + line.trim();
    for (const ch of line.replace(/`[^`]*`|"(?:[^"\\]|\\.)*"/g, '')) {
      if (ch === '{') depth++;
      else if (ch === '}') depth--;
    }
    if (depth <= 0) {
      if (current) logical.push(current);
      current = '';
    }
  }
  const names: string[] = [];
  for (const entry of logical) {
    const tag = entry.match(/`[^`]*\bjson:"([^"]*)"[^`]*`\s*$/)?.[1];
    const tagName = tag === undefined ? undefined : tag.split(',')[0];
    if (tagName === '-' && tag === '-') continue;
    const embedded = entry.match(/^\*?([\w.]+)\s*(?:`[^`]*`)?$/);
    if (embedded && !tagName) {
      const bare = embedded[1].split('.').pop()!;
      if (seen.has(bare)) continue;
      seen.add(bare);
      const defs = types.get(bare) ?? [];
      if (defs.length !== 1 || !defs[0].startsWith('{')) throw new CannotRead(`the embedded type ${bare} is not one struct of the backend`);
      names.push(...structJsonNames(defs[0], types, seen));
      continue;
    }
    const head = entry.match(new RegExp(String.raw`^(${GO_NAME}(?:\s*,\s*${GO_NAME})*)\s+\S`));
    if (!head) continue;
    if (tagName) names.push(tagName);
    else for (const n of head[1].split(',')) names.push(n.trim());
  }
  return names;
}

/** The body-reading parts of the backend's Go source, from its files' source keyed by path. */
function backendBodiesFrom(sources: Map<string, string>): BackendBodies {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const types = goTypes(texts.values());
  const ctxFuncs = funcs.filter((f) => f.params.some((p) => CTX_TYPE.test(p.type)));
  const bare = (f: GoFunc) => f.name.split('.').pop()!;
  const byBare = new Map<string, GoFunc[]>();
  for (const f of ctxFuncs) byBare.set(bare(f), [...(byBare.get(bare(f)) ?? []), f]);

  /** The field names of the value a variable holds in a function body. */
  const namesOfVariable = (body: string, v: string): string[] => {
    const inline = body.match(new RegExp(String.raw`\bvar\s+${v}\s+struct\s*\{`));
    if (inline) return structJsonNames(body.slice(inline.index! + inline[0].length - 1, closeOf(body, inline.index! + inline[0].length - 1)), types);
    const isMap = new RegExp(String.raw`\bvar\s+${v}\s+map\[`).test(body) || new RegExp(String.raw`\b${v}\s*:?=\s*(?:make\()?map\[`).test(body);
    if (isMap) return [...body.matchAll(new RegExp(String.raw`\b${v}\["((?:[^"\\]|\\.)*)"\]`, 'g'))].map((m) => m[1]);
    const named =
      body.match(new RegExp(String.raw`\bvar\s+${v}\s+\*?(?:[a-z]\w*\.)?(${GO_NAME})\b`)) ??
      body.match(new RegExp(String.raw`\b${v}\s*:?=\s*&?(?:[a-z]\w*\.)?(${GO_NAME})\s*\{`)) ??
      body.match(new RegExp(String.raw`\b${v}\s*:?=\s*new\((?:[a-z]\w*\.)?(${GO_NAME})\)`));
    if (!named) throw new CannotRead(`the type of ${v} is not written in the handler`);
    // A type declared inside the handler is the one its own variable has.
    const local = body.match(new RegExp(String.raw`\btype\s+${named[1]}\s+struct\s*\{`));
    if (local) return structJsonNames(body.slice(local.index! + local[0].length - 1, closeOf(body, local.index! + local[0].length - 1)), types);
    const defs = types.get(named[1]) ?? [];
    if (defs.length === 0) throw new CannotRead(`the type ${named[1]} is not declared in the backend`);
    if (new Set(defs).size > 1) throw new CannotRead(`the type name ${named[1]} is declared more than once`);
    if (!defs[0].startsWith('{')) throw new CannotRead(`the type ${named[1]} is not a struct`);
    return structJsonNames(defs[0], types);
  };

  interface Found {
    fields: Set<string>;
    reads: number;
    why: string[];
    flexible: boolean;
    /** Indexes of this function's parameters the body is read into. */
    intoParams: Set<number>;
  }
  const memo = new Map<GoFunc, Found>();
  const reads = (f: GoFunc, stack: Set<GoFunc>): Found => {
    const known = memo.get(f);
    if (known) return known;
    const out: Found = { fields: new Set(), reads: 0, why: [], flexible: false, intoParams: new Set() };
    if (stack.has(f)) return out;
    stack.add(f);
    const ctxNames = f.params.filter((p) => CTX_TYPE.test(p.type)).map((p) => p.name);
    const take = (v: string) => {
      const at = f.params.findIndex((p) => p.name === v);
      if (at >= 0) {
        out.intoParams.add(at);
        return;
      }
      out.reads++;
      try {
        for (const n of namesOfVariable(f.body, v)) out.fields.add(n);
      } catch (e) {
        if (!(e instanceof CannotRead)) throw e;
        out.why.push(e.message);
      }
    };
    for (const c of ctxNames) {
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.(?:Bind\(\)\.(?:JSON|Body)|BodyParser)\(\s*&?(${GO_NAME})`, 'g'))) take(m[1]);
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.Body\(\)`, 'g'))) {
        const from = f.body.lastIndexOf('\n', m.index!) + 1;
        const to = f.body.indexOf('\n', m.index!);
        const stmt = f.body.slice(from, to < 0 ? undefined : to);
        const target = stmt.match(new RegExp(String.raw`&(${GO_NAME})\b`));
        if (target) {
          take(target[1]);
          if (/\bUnmarshalFlexibleJSON\(/.test(stmt)) out.flexible = true;
        } else if (!/\blen\(/.test(stmt)) {
          out.reads++;
          out.why.push(`${c}.Body() is read without a target the reader can follow`);
        }
      }
      // A helper that is handed the context reads the body for this function.
      for (const m of f.body.matchAll(new RegExp(String.raw`(?<![\w])((?:${GO_NAME}\.)*)(${GO_NAME})\(`, 'g'))) {
        if (m[1] === `${c}.` || m[2] === 'func') continue;
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        if (!args.includes(c)) continue;
        for (const g of byBare.get(m[2]) ?? []) {
          if (g === f) continue;
          const r = reads(g, stack);
          out.reads += r.reads;
          if (r.flexible) out.flexible = true;
          for (const n of r.fields) out.fields.add(n);
          out.why.push(...r.why);
          for (const i of r.intoParams) {
            const arg = (args[i] ?? '').replace(/^&/, '');
            if (/^\w+$/.test(arg)) take(arg);
            else out.why.push(`${bare(g)} reads the body into an argument the reader cannot follow`);
          }
        }
      }
    }
    stack.delete(f);
    memo.set(f, out);
    return out;
  };

  return {
    contextFunctions: ctxFuncs.length,
    readsOf(handler) {
      if (!handler || !/^[\w.]+$/.test(handler) || !handler.includes('.')) return { why: 'the route table does not name a handler method' };
      const parts = handler.split('.');
      const method = parts[parts.length - 1];
      const field = parts.length > 2 ? parts[parts.length - 2] : '';
      let candidates = (byBare.get(method) ?? []).filter((f) => f.receiverType);
      if (candidates.length > 1 && field) {
        const named = candidates.filter((f) => f.receiverType!.toLowerCase().startsWith(field.toLowerCase()));
        if (named.length > 0) candidates = named;
      }
      if (candidates.length !== 1) return { why: `${handler} does not name exactly one handler method` };
      const r = reads(candidates[0], new Set());
      if (r.why.length > 0) return { why: `${handler}: ${r.why[0]}` };
      if (r.reads === 0) return { why: `${handler} reads no body the reader recognises` };
      return { fields: r.fields, flexible: r.flexible };
    },
  };
}

// --- Comparing ---

const lower = (s: string) => s.toLowerCase();
const keyOf = (file: string, route: string, field: string) => `${file}\0${route}\0${field}`;
const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;

interface Judgement {
  judged: { sent: SentBody; unread: string[] }[];
  unjudged: Unjudged[];
}

/** Judges each request: the fields it sends that no handler of its route reads. */
function judge(bodies: readonly SentBody[], earlier: readonly Unjudged[], routes: readonly Registration[], backend: BackendBodies): Judgement {
  const judged: Judgement['judged'] = [];
  const unjudged = [...earlier];
  for (const sent of bodies) {
    const matched = routes.filter((r) => (r.method === sent.method || r.method === 'ALL') && routeMatches(segments(r.path), segments(sent.path)));
    if (matched.length === 0) {
      unjudged.push({ file: sent.file, line: sent.line, why: `${routeOf(sent)}: no registered route matches` });
      continue;
    }
    const reads = matched.map((r) => backend.readsOf(r.handler));
    const bad = reads.find((r) => 'why' in r);
    if (bad && 'why' in bad) {
      unjudged.push({ file: sent.file, line: sent.line, why: `${routeOf(sent)}: ${bad.why}` });
      continue;
    }
    const isRead = (f: string) =>
      reads.some((r) => 'fields' in r && [...r.fields].some((n) => lower(n) === lower(f) || (r.flexible && lower(n) === lower(snakeToCamel(f)))));
    judged.push({ sent, unread: sent.fields.filter((f) => !isRead(f)) });
  }
  return { judged, unjudged };
}

interface Gap {
  /** The web app's file, relative to the repository's root. */
  file: string;
  /** The line the body is written on when it was listed; the check goes by file, route and field. */
  line: number;
  /** Method and path as the web app shows them; every path parameter is written :param. */
  route: string;
  /** The field's name as the web app writes it. */
  field: string;
  reason: string;
}

function checkGaps(result: Judgement, gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route, g.field)));
  const sent = new Set(result.judged.flatMap((j) => j.sent.fields.map((f) => keyOf(j.sent.file, routeOf(j.sent), f))));
  const missing = new Map<string, string>();
  for (const j of result.judged) {
    for (const f of j.unread) missing.set(keyOf(j.sent.file, routeOf(j.sent), f), `${j.sent.file}:${j.sent.line} ${routeOf(j.sent)} field ${f}`);
  }
  return {
    unlisted: [...missing].filter(([k]) => !listed.has(k)).map(([, v]) => v),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route, g.field)))
      .map((g) => `${g.file} ${g.route} field ${g.field}` + (sent.has(keyOf(g.file, g.route, g.field)) ? ' (now read by the handler)' : ' (no longer sent, or no longer judged)')),
  };
}


// --- The JSON bodies the Java SDK sends ---

class CannotRead extends Error {}

function fail(why: string): never {
  throw new CannotRead(why);
}

/** The source with the inside of every string and char literal blanked to spaces; the quotes and newlines kept. */
function blankStrings(src: string): string {
  const out = src.split('');
  for (let i = 0; i < src.length; i++) {
    const c = src[i];
    if (c === '"' || c === "'") {
      let j = i + 1;
      while (j < src.length && src[j] !== c && src[j] !== '\n') j += src[j] === '\\' ? 2 : 1;
      for (let k = i + 1; k < j && k < src.length; k++) if (src[k] !== '\n') out[k] = ' ';
      i = j;
    }
  }
  return out.join('');
}

/** Index just past the `;` that ends the statement starting at `from`. */
function statementEnd(text: string, from: number): number {
  for (let i = from; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if (c === '(' || c === '{' || c === '[') {
      i = closeOf(text, i) - 1;
    } else if (c === ';') {
      return i + 1;
    }
  }
  return text.length;
}

/** The top-level pieces of a text split at `sep`, honouring strings and brackets (and < > when `angles`). */
function splitAt(text: string, sep: string, angles = false): string[] {
  const out: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if ('({['.includes(c) || (angles && c === '<')) depth++;
    else if (')}]'.includes(c) || (angles && c === '>')) depth--;
    else if (c === sep && depth === 0) {
      out.push(text.slice(start, i).trim());
      start = i + 1;
    }
  }
  const last = text.slice(start).trim();
  if (last) out.push(last);
  return out;
}

interface JavaMethod {
  name: string;
  params: { name: string; type: string }[];
  /** Offset of the body's `{`, and just past its `}`. */
  open: number;
  end: number;
}

function javaMethods(text: string): JavaMethod[] {
  const out: JavaMethod[] = [];
  const head = /^[ \t]*(?:(?:public|private|protected|static|final|synchronized|abstract|default)\s+)+(?:<[^>]*>\s+)?[\w.<>,?[\] ]+?\s+(\w+)\s*\(/gm;
  for (const m of text.matchAll(head)) {
    const open = m.index! + m[0].length - 1;
    const paramsEnd = closeOf(text, open);
    const after = text.slice(paramsEnd).match(/^\s*(?:throws\s+[\w.,\s]+?)?\s*\{/);
    if (!after) continue;
    const bodyOpen = paramsEnd + after[0].length - 1;
    const params: JavaMethod['params'] = [];
    for (const p of splitAt(text.slice(open + 1, paramsEnd - 1), ',', true)) {
      const pm = p.replace(/@\w+(?:\([^)]*\))?\s*/g, '').replace(/\bfinal\s+/, '').match(/^(.+?)\s+(\w+)$/);
      if (pm) params.push({ type: pm[1].trim(), name: pm[2] });
    }
    out.push({ name: m[1], params, open: bodyOpen, end: closeOf(text, bodyOpen) });
  }
  return out;
}

interface JavaFile {
  file: string;
  /** Comments blanked: the text the keys and addresses are read from. */
  text: string;
  /** Comments and the inside of literals blanked: the text names are searched in. */
  code: string;
  methods: JavaMethod[];
  consts: Map<string, string>;
}

const HOLE_TEXT = HOLE;

/** The Java String expression's text, each part not written out standing as HOLE. */
function javaText(f: JavaFile, expr: string, at: number, depth = 0): string {
  if (depth > 6) return HOLE_TEXT;
  return splitAt(expr, '+')
    .map((part) => {
      let p = part.trim();
      while (p.startsWith('(') && closeOf(p, 0) === p.length) p = p.slice(1, -1).trim();
      const lit = p.match(/^"((?:[^"\\]|\\.)*)"$/);
      if (lit) return lit[1];
      if (/^\w+$/.test(p)) {
        if (f.consts.has(p)) return f.consts.get(p)!;
        const decl = lastDeclaration(f, p, at);
        if (decl && /^String$/.test(decl.type) && decl.init !== null) return javaText(f, decl.init, decl.at, depth + 1);
      }
      return HOLE_TEXT;
    })
    .join('');
}

function methodAt(f: JavaFile, at: number): JavaMethod | null {
  return f.methods.filter((m) => m.open < at && at < m.end).sort((a, b) => b.open - a.open)[0] ?? null;
}

interface Declaration {
  type: string;
  init: string | null;
  /** Offset of the declaration, and of the text just past it. */
  at: number;
  after: number;
}

/** The last declaration of a local variable in the method around `at`, before `at`. */
function lastDeclaration(f: JavaFile, name: string, at: number): Declaration | null {
  const method = methodAt(f, at);
  if (!method) return null;
  const re = new RegExp(String.raw`(?<![\w.])([A-Za-z_][\w.]*(?:<[^;=()]*>)?(?:\[\])?)\s+${name}\s*(=|;)`, 'g');
  let found: Declaration | null = null;
  for (let m = re.exec(f.code.slice(0, at)); m; m = re.exec(f.code.slice(0, at))) {
    if (m.index < method.open) continue;
    if (['return', 'new', 'else', 'throw'].includes(m[1])) continue;
    const eq = m.index + m[0].length;
    const end = m[2] === '=' ? statementEnd(f.text, eq) : eq;
    found = { type: m[1], init: m[2] === '=' ? f.text.slice(eq, end - 1).trim() : null, at: m.index, after: end };
  }
  return found;
}

const READS = new Set(['get', 'has', 'isEmpty', 'size', 'containsKey', 'path', 'toString', 'toPrettyString', 'isObject', 'isArray', 'fieldNames', 'keySet']);
const PUTS = new Set(['put', 'set', 'putArray', 'putObject', 'putPOJO', 'putNull', 'putIfAbsent']);

interface JavaSdk {
  sent: SentBody[];
  unjudged: Unjudged[];
  /** The requests found, judged or not. */
  requests: number;
}

/** The Java SDK's JSON bodies to the AIM API, from its files' source keyed by path. */
function javaSdkBodies(sources: ReadonlyMap<string, string>): JavaSdk {
  const files: JavaFile[] = [...sources].map(([file, src]) => {
    const text = blankComments(src);
    const consts = new Map<string, string>();
    const raw = [...text.matchAll(/\bstatic\s+final\s+String\s+(\w+)\s*=\s*([^;]+);/g)].map((m) => [m[1], m[2]] as const);
    const shell: JavaFile = { file, text, code: blankStrings(text), methods: [], consts };
    for (let changed = true; changed; ) {
      changed = false;
      for (const [name, expr] of raw) {
        if (consts.has(name)) continue;
        const v = javaText(shell, expr, 0);
        if (!v.includes(HOLE_TEXT)) {
          consts.set(name, v);
          changed = true;
        }
      }
    }
    shell.methods = javaMethods(text);
    return shell;
  });

  /** Classes by simple name, with the text of their bodies. */
  const classes = new Map<string, { text: string; head: string; open: number }[]>();
  for (const f of files) {
    for (const m of f.text.matchAll(/\b(?:class|record)\s+(\w+)[^{;]*\{/g)) {
      const open = m.index! + m[0].length - 1;
      classes.set(m[1], [...(classes.get(m[1]) ?? []), { text: f.text, head: f.text.slice(Math.max(0, m.index! - 300), m.index! + m[0].length), open }]);
    }
  }

  /** The names a request class of the SDK is serialised with. */
  const classFields = (type: string): string[] => {
    const simple = type.replace(/<.*$/, '').split('.').pop()!;
    const defs = classes.get(simple) ?? [];
    if (defs.length !== 1) return fail(`the type ${type} is not one class of the SDK`);
    const { text, head, open } = defs[0];
    if (/@JsonNaming|@JsonAutoDetect|@JsonAnyGetter|@JsonValue|@JsonUnwrapped|@JsonSerialize/.test(head + text.slice(open, closeOf(text, open)))) return fail(`the class ${simple} is serialised with a custom naming`);
    const inner = text.slice(open + 1, closeOf(text, open) - 1);
    // Only the class's own members: what sits inside a nested brace is blanked.
    const own = inner.split('');
    for (let i = 0; i < inner.length; i++) {
      if (inner[i] === '{') {
        const stop = closeOf(inner, i);
        for (let k = i + 1; k < stop - 1; k++) if (inner[k] !== '\n') own[k] = ' ';
        i = stop - 1;
      }
    }
    const top = own.join('');
    const names: string[] = [];
    const field = /((?:@\w+(?:\([^)]*\))?\s*)*)(?:private|protected|public)\s+(?!static)(?:(?:final|transient|volatile)\s+)*[\w.<>,?[\] ]+?\s+(\w+)\s*(?:=[^;]*)?;/g;
    for (const m of top.matchAll(field)) {
      const notes = inner.slice(m.index!, m.index! + m[1].length);
      if (/@JsonIgnore\b(?!Properties)/.test(notes)) continue;
      const named = notes.match(/@JsonProperty\(\s*(?:value\s*=\s*)?"([^"]+)"/);
      if (/WRITE_ONLY/.test(notes)) continue;
      if (!named && !/@JsonProperty\b/.test(notes)) return fail(`the field ${m[2]} of ${simple} has no @JsonProperty name`);
      names.push(named ? named[1] : m[2]);
    }
    return names.length > 0 ? names : fail(`the class ${simple} has no @JsonProperty fields`);
  };

  /** The literal keys put on a variable between two offsets of a method. */
  const putKeys = (f: JavaFile, name: string, from: number, to: number): string[] => {
    const keys: string[] = [];
    const code = f.code.slice(from, to);
    for (const m of code.matchAll(new RegExp(String.raw`(?<![\w.])${name}\b(?!\s*\.)`, 'g'))) {
      fail(`${name} is handed on or reassigned (${f.text.slice(from + m.index!, from + m.index! + 30).split('\n')[0]})`);
    }
    for (const m of code.matchAll(new RegExp(String.raw`(?<![\w.])${name}\s*\.\s*(\w+)\s*\(`, 'g'))) {
      if (READS.has(m[1])) continue;
      if (!PUTS.has(m[1])) fail(`${name}.${m[1]}() adds fields the reader cannot list`);
      const key = f.text.slice(from + m.index! + m[0].length).match(/^\s*"((?:[^"\\]|\\.)*)"\s*[,)]/);
      if (!key) fail(`a key of ${name} is computed`);
      keys.push(key![1]);
    }
    return keys;
  };

  /** The fields of the value a variable holds at an offset of a file. */
  const variableFields = (f: JavaFile, name: string, at: number, depth: number): string[] => {
    if (depth > 4) return fail('the body is built through too many names');
    const method = methodAt(f, at);
    if (!method) return fail(`${name} is not in a method`);
    const decl = lastDeclaration(f, name, at);
    if (!decl) {
      const param = method.params.find((p) => p.name === name);
      if (!param) return fail(`${name} is not declared in the method`);
      if (/^(?:ObjectNode|JsonNode|Object|Map\b.*|HashMap\b.*|String)$/.test(param.type)) return fail(`${name} is a ${param.type} parameter, built by the caller`);
      return classFields(param.type);
    }
    const init = decl.init;
    if (init === null) return fail(`${name} is declared with no value`);
    if (/^(?:\w+\.)?createObjectNode\(\)$/.test(init) || /^new\s+(?:Hash|LinkedHash|Tree|ConcurrentHash)Map\b/.test(init)) {
      return [...new Set(putKeys(f, name, decl.after, at))];
    }
    const call = init.match(/^(\w+)\s*\(/);
    if (call) {
      const target = f.methods.filter((m) => m.name === call[1]);
      if (target.length !== 1) return fail(`${call[1]}() is not one method of the file`);
      const t = target[0];
      const ret = [...f.text.slice(t.open, t.end).matchAll(/\breturn\s+(\w+)\s*;/g)];
      if (ret.length !== 1) return fail(`${call[1]}() does not return one variable`);
      const retAt = t.open + ret[0].index!;
      return [...new Set([...variableFields(f, ret[0][1], retAt, depth + 1), ...putKeys(f, name, decl.after, at)])];
    }
    const made = init.match(/^new\s+([\w.]+)/);
    if (made) return classFields(made[1]);
    return fail(`${name} is built at run time`);
  };

  /** The fields of a body expression: x.toString(), writeValueAsString(x), a String variable of those, or RequestBody.create(those, JSON). */
  const bodyFields = (f: JavaFile, expr: string, at: number, depth = 0): string[] => {
    if (depth > 4) return fail('the body is built through too many names');
    const e = expr.trim();
    const create = e.match(/^RequestBody\.create\(/);
    if (create) return bodyFields(f, splitAt(e.slice(e.indexOf('(') + 1, e.lastIndexOf(')')), ',')[0] ?? '', at, depth + 1);
    if (/^"\{\s*\}"$/.test(e)) return fail('the body is the empty object');
    const str = e.match(/^(\w+)\.toString\(\)$/);
    if (str) return variableFields(f, str[1], at, 0);
    const ser = e.match(/^\w+\.writeValueAsString\(\s*(\w+)\s*\)$/);
    if (ser) return variableFields(f, ser[1], at, 0);
    if (/^\w+$/.test(e)) {
      const decl = lastDeclaration(f, e, at);
      if (decl && decl.init !== null) return bodyFields(f, decl.init, decl.at, depth + 1);
      return fail(`the body ${e} is a String the caller hands in`);
    }
    return fail('the body is built at run time');
  };

  const sent: SentBody[] = [];
  const unjudged: Unjudged[] = [];
  let requests = 0;

  for (const f of files) {
    const take = (at: number, verb: string, address: string, body: string, bodyAt: number) => {
      requests++;
      const line = lineAt(f.text, at);
      const text = javaText(f, address, at);
      if (!text.includes('/api/v1')) {
        unjudged.push({ file: f.file, line, why: 'the request address is not an AIM API path the reader can see (a request helper is read at its callers)' });
        return;
      }
      const paths = pathsIn(text);
      if (paths.length !== 1) {
        unjudged.push({ file: f.file, line, why: `the request address holds ${paths.length} API paths` });
        return;
      }
      try {
        sent.push({ file: f.file, line, method: verb, path: paths[0].path, fields: bodyFields(f, body, bodyAt) });
      } catch (e) {
        if (!(e instanceof CannotRead)) throw e;
        unjudged.push({ file: f.file, line, why: `${verb} ${paths[0].path}: ${e.message}` });
      }
    };

    // post(path, json), post(client, path, json), postWithSignature(path, json): a helper of the SDK, not a call on an object.
    for (const m of f.code.matchAll(/(?<![\w.])(post|put|patch|postWithSignature)\s*\(/g)) {
      const open = m.index! + m[0].length - 1;
      const before = f.code.slice(0, m.index!).trimEnd();
      if (/[\w>\]]$/.test(before) && !/\breturn$/.test(before)) continue; // a declaration: String post(...)
      const args = callArgs(f.text, open);
      if (args.length < 2 || args.length > 3) continue;
      take(m.index!, m[1].startsWith('put') ? 'PUT' : m[1].startsWith('patch') ? 'PATCH' : 'POST', args[args.length - 2], args[args.length - 1], m.index!);
    }
    // new Request.Builder().url(address)....post(body)
    for (const m of f.code.matchAll(/\.\s*(post|put|patch)\s*\(/g)) {
      const open = m.index! + m[0].length - 1;
      const args = callArgs(f.text, open);
      if (args.length !== 1) continue;
      const stmtStart = Math.max(f.code.lastIndexOf(';', m.index!), f.code.lastIndexOf('{', m.index!), f.code.lastIndexOf('}', m.index!)) + 1;
      if (!/\bnew\s+Request\.Builder\s*\(/.test(f.code.slice(stmtStart, m.index!))) continue;
      const url = f.code.slice(stmtStart, m.index!).match(/\.\s*url\s*\(/);
      const urlOpen = url ? stmtStart + url.index! + url[0].length - 1 : -1;
      const address = urlOpen >= 0 ? (callArgs(f.text, urlOpen)[0] ?? '') : '';
      take(m.index!, m[1].toUpperCase(), address, args[0], stmtStart);
    }
  }
  return { sent, unjudged, requests };
}

const JAVA_ROOT = 'sdk/java/src/main/java';

/** The Java SDK's tracked source files, relative to the repository's root. */
function javaFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', JAVA_ROOT], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.endsWith('.java'))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

const readAll = (files: string[]) => new Map(files.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')]));

/** The fewest request bodies the reader must judge; set a little under what it finds today. */
const JUDGED_FLOOR = 10;

/** Fields the Java SDK sends today that the handler of the route does not read. */
const KNOWN_GAPS: readonly Gap[] = [
];

describe('JSON body fields the Java SDK sends are ones the backend reads', () => {
  const table = readRouteTable();
  const backend = backendBodiesFrom(readAll(backendFiles()));
  const files = javaFiles();
  const java = javaSdkBodies(readAll(files));
  const result = judge(java.sent, java.unjudged, table.routes, backend);

  it('judges a number of request bodies above the floor, and states how many it could not judge', () => {
    console.log(`Java SDK: ${files.length} files read; ${java.requests} requests found; ${result.judged.length} with a JSON body judged, ${result.unjudged.length} could not be judged statically`);
    for (const u of result.unjudged) console.log(`  not judged: ${u.file}:${u.line} ${u.why}`);
    for (const j of result.judged) console.log(`  judged ${j.sent.file.split("/").pop()}:${j.sent.line} ${routeOf(j.sent)} [${j.sent.fields.join(",")}]`);
    for (const j of result.judged) for (const f of j.unread) console.log(`  GAP ${j.sent.file}:${j.sent.line} ${routeOf(j.sent)} ${f}`);
    expect(files).toContain(`${JAVA_ROOT}/org/opena2a/aim/client/AIMClient.java`);
    expect(table.routes.some((r) => r.path.startsWith('/api/v1/sdk-api/') && r.handler)).toBe(true);
    expect(backend.contextFunctions).toBeGreaterThan(0);
    expect(result.judged.length + result.unjudged.length).toBe(java.requests);
    expect(result.judged.length).toBeGreaterThanOrEqual(JUDGED_FLOOR);
  });

  it('every field a Java SDK request sends is read by its handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(result, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) sent that the handler does not read:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap a Java file, a line, a route, a field and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route, g.field));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^sdk\/java\/src\/main\/java\/.*\.java$/);
      expect(g.line).toBeGreaterThan(0);
      expect(g.route).toMatch(new RegExp(`^(?:${METHODS.join('|')}) /api/v1/`));
      expect(g.field.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reports a field an in-file sample sends that the sample handler does not read, and counts what it cannot read', () => {
    const server = routeTableFrom(
      new Map([
        [
          'apps/backend/cmd/server/main.go',
          'package main\n\nfunc main() {\n\tapp := fiber.New()\n\tv1 := app.Group("/api/v1")\n\tv1.Post("/widgets/:id/paint", h.Widget.Paint)\n\tv1.Put("/widgets/:id/shape", h.Widget.Shape)\n}\n',
        ],
      ]),
    );
    const handlers = backendBodiesFrom(
      new Map([
        [
          'apps/backend/internal/interfaces/http/handlers/widget_handler.go',
          'package handlers\n\ntype PaintRequest struct {\n\tColour string `json:"colour"`\n\tCoats  int    `json:"coats,omitempty"`\n}\n\nfunc (h *WidgetHandler) Paint(c fiber.Ctx) error {\n\tvar req PaintRequest\n\tif err := c.Bind().JSON(&req); err != nil {\n\t\treturn err\n\t}\n\treturn nil\n}\n\nfunc (h *WidgetHandler) Shape(c fiber.Ctx) error {\n\tvar req PaintRequest\n\tif err := c.Bind().JSON(&req); err != nil {\n\t\treturn err\n\t}\n\treturn nil\n}\n',
        ],
      ]),
    );
    const sample = javaSdkBodies(
      new Map([
        [
          'sdk/java/src/main/java/sample/Sample.java',
          [
            'package sample;',
            'public class Sample {',
            '    private static final String BASE = "/api/v1/widgets";',
            '    public String paint(String id) {',
            '        ObjectNode payload = objectMapper.createObjectNode();',
            '        payload.put("colour", "red");',
            '        if (id != null) payload.put("coats", 2);',
            '        payload.put("finish", "gloss");',
            '        return post(BASE + "/" + id + "/paint", payload.toString());',
            '    }',
            '    public String shape(String id) throws Exception {',
            '        Map<String, Object> body = new HashMap<>();',
            '        body.put("colour", "red");',
            '        body.put("sides", 4);',
            '        Request request = new Request.Builder()',
            '                .url(aimUrl + BASE + "/" + id + "/shape")',
            '                .put(RequestBody.create(objectMapper.writeValueAsString(body), JSON))',
            '                .build();',
            '        return send(request);',
            '    }',
            '    public String computed(String id, String key) {',
            '        ObjectNode payload = objectMapper.createObjectNode();',
            '        payload.put(key, "x");',
            '        return post(BASE + "/" + id + "/paint", payload.toString());',
            '    }',
            '    public String handedIn(String id, ObjectNode payload) {',
            '        return post(BASE + "/" + id + "/paint", payload.toString());',
            '    }',
            '    private String post(String path, String json) {',
            '        return send(new Request.Builder().url(aimUrl + path).post(RequestBody.create(json, JSON)).build());',
            '    }',
            '}',
            '',
          ].join('\n'),
        ],
      ]),
    );
    const r = judge(sample.sent, sample.unjudged, server.routes, handlers);
    expect(sample.requests).toBe(5);
    expect(r.judged.map((j) => [routeOf(j.sent), j.unread])).toEqual([
      ['POST /api/v1/widgets/:param/paint', ['finish']],
      ['PUT /api/v1/widgets/:param/shape', ['sides']],
    ]);
    // The key built at run time, the body handed in, and the helper's own request are counted, not guessed at.
    expect(r.unjudged).toHaveLength(3);
    expect(r.unjudged.map((u) => u.why).join('\n')).toMatch(/computed[\s\S]*parameter, built by the caller[\s\S]*request helper/);
    const { unlisted } = checkGaps(r, []);
    expect(unlisted).toHaveLength(2);
    expect(unlisted[0]).toMatch(/POST \/api\/v1\/widgets\/:param\/paint field finish$/);
    // Listed, the gaps pass; a listing for a field the handler reads is stale.
    const file = r.judged[0].sent.file;
    const listed = checkGaps(r, [
      { file, line: 1, route: 'POST /api/v1/widgets/:param/paint', field: 'finish', reason: 'sample' },
      { file, line: 1, route: 'PUT /api/v1/widgets/:param/shape', field: 'sides', reason: 'sample' },
      { file, line: 1, route: 'POST /api/v1/widgets/:param/paint', field: 'colour', reason: 'sample' },
    ]);
    expect(listed.unlisted).toEqual([]);
    expect(listed.stale).toEqual([`${file} POST /api/v1/widgets/:param/paint field colour (now read by the handler)`]);
  });
});
