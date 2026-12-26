import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, readdirSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every JSON field the Python and TypeScript SDKs read out of a reply is one
 * the backend's handler for that route writes.
 *
 * tests/java-sdk-response-fields.test.ts does this for the Java SDK; this is
 * the same for the other two. A field an SDK reads that the server never
 * writes gives the user None, undefined or a wrong default, not an error. The
 * Go-side helpers are copied from that test because the tests share no code.
 * Source is read as text only: neither SDK is imported or run, and no server
 * or network is used.
 *
 * THE SDKs' READS. Only requests whose method and path can be worked out from
 * the text (literals, f-strings / template strings, constants, a variable
 * assigned once before the call) are taken; the rest are left out.
 *  - Python (sdk/python, not tests or scripts): `_make_request(...)`,
 *    `requests.<verb>(url)`, `session.request(method=, url=)` and
 *    `session.get/post/put/delete(url)`. Fields read from the reply: the
 *    literal keys of `.get("k")` and `["k"]` on the variable the reply (or
 *    `resp.json()`) is kept in, within the same function. A key the code
 *    assigns itself is not a read of the server. Fallbacks written on one
 *    line (`a.get("x") or a.get("y")`) are alternatives: the read is a gap
 *    only if none of them is written.
 *  - TypeScript (sdk/typescript/src, not *.test.ts): `this.request<T>(METHOD,
 *    path)`, `this.host.request<T>(...)` and `this.get/post/put/delete<T>(
 *    path)`. Fields read: the members of the type argument T (an inline
 *    object type, or an interface/type of src; arrays, Record and unknown
 *    give none) and the property names read off the variable the reply is
 *    kept in, within the same function.
 *  Only top-level fields are compared.
 *
 * THE BACKEND'S WRITES. As in the Java test: the handler the route table
 * names; the keys of every success `c.JSON(x)`.
 *
 * Requests whose reply is handed on whole, or read by no named field, are
 * 'no field read'; those whose handler's reply cannot be resolved are 'cannot
 * tell': neither a gap nor fine. KNOWN_GAPS lists the gaps found today, one
 * per SDK, file, route and field; an unlisted gap fails, and so does a listed
 * one that no longer is one.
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

const CTX_TYPE = /^\*?fiber\.Ctx$/;
const GO_NAME = '[A-Za-z_]\\w*';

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


class CannotRead extends Error {}

function fail(why: string): never {
  throw new CannotRead(why);
}


const readAll = (files: string[]) => new Map(files.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')]));

// --- The JSON keys the backend's handlers write ---

type ReplyKeys = { keys: Set<string> } | { why: string };

function backendRepliesFrom(sources: Map<string, string>): { repliesOf(handler: string | null): ReplyKeys; contextFunctions: number } {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const types = goTypes(texts.values());
  const bare = (f: GoFunc) => f.name.split('.').pop()!;
  const byBare = new Map<string, GoFunc[]>();
  for (const f of funcs) byBare.set(bare(f), [...(byBare.get(bare(f)) ?? []), f]);
  const ctxFuncs = funcs.filter((f) => f.params.some((p) => CTX_TYPE.test(p.type)));
  const marshalers = new Set(funcs.filter((f) => f.name.endsWith('.MarshalJSON')).map((f) => f.receiverType!));

  /** The end of the Go statement starting at `from`: a newline or `;` outside any bracket. */
  const goEnd = (text: string, from: number): number => {
    for (let i = from; i < text.length; i++) {
      const c = text[i];
      if (c === '(' || c === '{' || c === '[') i = closeOf(text, i) - 1;
      else if (c === '"' || c === '`') {
        i = c === '`' ? text.indexOf('`', i + 1) : closeOf(`${text.slice(i)}`, 0) && text.indexOf('"', i + 1);
        while (c === '"' && i > 0 && text[i - 1] === '\\') i = text.indexOf('"', i + 1);
        if (i < 0) return text.length;
      } else if (c === '\n' || c === ';') return i;
    }
    return text.length;
  };

  const structKeys = (name: string): Set<string> => {
    const defs = types.get(name) ?? [];
    if (defs.length === 0) return fail(`the type ${name} is not declared in the backend`);
    if (new Set(defs).size > 1) return fail(`the type name ${name} is declared more than once`);
    if (!defs[0].startsWith('{')) return fail(`the type ${name} is not a struct`);
    if (marshalers.has(name)) return fail(`the type ${name} has its own MarshalJSON`);
    return new Set(structJsonNames(defs[0], types));
  };

  const mapKeys = (lit: string, open: number): Set<string> => {
    const keys = new Set<string>();
    for (const piece of splitTop(lit.slice(open + 1, closeOf(lit, open) - 1))) {
      const k = piece.match(/^"((?:[^"\\]|\\.)*)"\s*:/);
      if (!k) return fail(`a key of the reply map is computed (${piece.slice(0, 30)})`);
      keys.add(k[1]);
    }
    return keys;
  };

  const MAP_LIT = /^(?:fiber\.Map|map\[string\](?:interface\s*\{\s*\}|any|string|\w+))\s*\{/;

  const resolveExpr = (body: string, raw: string, depth: number): Set<string> => {
    if (depth > 4) return fail('the reply is built through too many names');
    const e = raw.trim().replace(/^&/, '');
    const map = e.match(MAP_LIT);
    if (map) return mapKeys(e, map[0].length - 1);
    const lit = e.match(/^(?:[a-z]\w*\.)?([A-Z]\w*)\s*\{/);
    if (lit) return structKeys(lit[1]);
    if (/^[A-Za-z_]\w*$/.test(e)) return resolveVar(body, e, depth);
    return fail(`the reply value ${e.slice(0, 40)} is not a literal or a variable`);
  };

  /** The keys of what a callee returns first. */
  const calleeKeys = (call: string, depth: number): Set<string> => {
    const m = call.match(/^((?:[\w]+\s*\.\s*)*)(\w+)\s*\(/);
    if (!m) return fail(`${call.slice(0, 40)} is not a call the reader can follow`);
    // A function that returns only an error (the handler of the same name) returns no reply value.
    let cands = (byBare.get(m[2]) ?? []).filter((f) => f.results !== '' && f.results !== 'error');
    if (cands.length > 1) {
      const owner = m[1].replace(/\s+/g, '').split('.').filter(Boolean).pop()?.toLowerCase();
      const named = owner ? cands.filter((f) => f.receiverType && f.receiverType.toLowerCase().includes(owner.replace(/s$/, '').replace(/^(?:h|svc|s)$/, ''))) : [];
      if (named.length > 0) cands = named;
    }
    if (cands.length !== 1) return fail(`${m[2]}() is not one function of the backend`);
    const callee = cands[0];
    const first = splitTop(callee.results.replace(/^\(/, '').replace(/\)$/, ''))[0]?.replace(/^\w+\s+(?=[*\[\w])/, '') ?? '';
    const type = first.replace(/^\*/, '');
    if (type.startsWith('[]')) return fail(`${m[2]}() returns a list`);
    if (type.startsWith('map[') || type === 'fiber.Map' || type === 'interface{}' || type === 'any') {
      const keys = new Set<string>();
      let found = 0;
      for (const r of callee.body.matchAll(/\breturn\s+([^\n]+)/g)) {
        const piece = splitTop(r[1])[0];
        if (!piece || piece === 'nil') continue;
        found++;
        for (const k of resolveExpr(callee.body, piece, depth + 1)) keys.add(k);
      }
      return found > 0 ? keys : fail(`${m[2]}() returns a map the reader cannot list`);
    }
    const name = type.split('.').pop()!;
    if (!/^[A-Z]\w*$/.test(name)) return fail(`${m[2]}() returns ${type}`);
    return structKeys(name);
  };

  const resolveVar = (body: string, v: string, depth: number): Set<string> => {
    const keys = new Set<string>();
    let found = 0;
    const decl = new RegExp(String.raw`(?<![\w.])${v}((?:\s*,\s*\w+)*)\s*:?=(?!=)\s*`, 'g');
    for (const m of body.matchAll(decl)) {
      if (m[1] && !/^\s*,\s*(?:err|ok|_)\w*$/.test(m[1])) return fail(`${v} is one of several values`);
      const from = m.index! + m[0].length;
      const init = body.slice(from, goEnd(body, from)).trim();
      found++;
      if (/^(?:&?(?:fiber\.Map|map\[|[a-z]\w*\.[A-Z]\w*\s*\{|[A-Z]\w*\s*\{))/.test(init) || /^make\(map\[/.test(init)) {
        const e = init.replace(/^make\(/, '');
        if (/^map\[[^\]]*\][\w{}\s]*\)$/.test(e) || init.startsWith('make(')) continue; // an empty map filled by assignments
        for (const k of resolveExpr(body, init, depth + 1)) keys.add(k);
      } else if (/^new\(/.test(init)) {
        const t = init.match(/^new\((?:[a-z]\w*\.)?([A-Z]\w*)\)/);
        if (!t) return fail(`${v} is made by ${init.slice(0, 30)}`);
        for (const k of structKeys(t[1])) keys.add(k);
      } else {
        for (const k of calleeKeys(init, depth + 1)) keys.add(k);
      }
    }
    for (const m of body.matchAll(new RegExp(String.raw`\bvar\s+${v}\s+\*?(?:[a-z]\w*\.)?([A-Z]\w*)\b`, 'g'))) {
      found++;
      for (const k of structKeys(m[1])) keys.add(k);
    }
    if (found === 0) return fail(`the value ${v} is not declared in the handler`);
    for (const m of body.matchAll(new RegExp(String.raw`\b${v}\["((?:[^"\\]|\\.)*)"\]\s*=(?!=)`, 'g'))) keys.add(m[1]);
    return keys;
  };

  const SUCCESS = /^(?:fiber\.Status(?:OK|Created|Accepted|NonAuthoritativeInfo|PartialContent)|20\d)$/;

  /** The keys of every success reply of a handler. */
  const repliesIn = (f: GoFunc): Set<string> => {
    const ctx = f.params.filter((p) => CTX_TYPE.test(p.type)).map((p) => p.name);
    const keys = new Set<string>();
    let replies = 0;
    for (const m of f.body.matchAll(/\.\s*JSON\(/g)) {
      const open = m.index! + m[0].length - 1;
      const back = f.body.slice(Math.max(0, m.index! - 160), m.index!);
      const recv = back.match(new RegExp(String.raw`\b(${ctx.join('|') || '\\b\\B'})\s*(?:\.\s*Status\(([^()]*(?:\([^()]*\))?)\)\s*)?$`));
      if (!recv) continue;
      const arg = callArgs(f.body, open)[0] ?? '';
      const status = recv[2]?.trim();
      if (status !== undefined && !SUCCESS.test(status)) {
        if (/^(?:fiber\.Status\w+|[1-5]\d\d)$/.test(status)) continue;
        if (/"error"/.test(arg) || /\bErr\w*|\berr\b/.test(arg)) continue;
        return fail(`the status ${status} is not a constant`);
      }
      replies++;
      for (const k of resolveExpr(f.body, arg, 0)) keys.add(k);
    }
    return replies > 0 ? keys : fail('no success reply written with the context\'s JSON the reader can follow');
  };

  return {
    contextFunctions: ctxFuncs.length,
    repliesOf(handler) {
      if (!handler || !/^[\w.]+$/.test(handler) || !handler.includes('.')) return { why: 'the route table does not name a handler method' };
      const parts = handler.split('.');
      const method = parts[parts.length - 1];
      const field = parts.length > 2 ? parts[parts.length - 2] : '';
      let candidates = ctxFuncs.filter((f) => bare(f) === method && f.receiverType);
      if (candidates.length > 1 && field) {
        const named = candidates.filter((f) => f.receiverType!.toLowerCase().startsWith(field.toLowerCase()));
        if (named.length > 0) candidates = named;
      }
      if (candidates.length !== 1) return { why: `${handler} does not name exactly one handler method` };
      try {
        return { keys: repliesIn(candidates[0]) };
      } catch (e) {
        if (!(e instanceof CannotRead)) throw e;
        return { why: `${handler}: ${e.message}` };
      }
    },
  };
}


// --- The SDKs' sources ---

type Sdk = 'Python' | 'TypeScript';

const SDK_ROOTS: Record<Sdk, string> = { Python: 'sdk/python/', TypeScript: 'sdk/typescript/src/' };

/** The SDK's tracked source files, relative to the repository's root; tests and scripts left out. */
function sdkFiles(sdk: Sdk): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', SDK_ROOTS[sdk]], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => (sdk === 'Python' ? p.endsWith('.py') : p.endsWith('.ts') && !p.endsWith('.d.ts')))
    .filter((p) => !/(^|\/)(tests?|scripts|examples)\//.test(p) && !/(^|\/)test_[^/]*\.py$|_test\.py$|\.(test|spec)\.ts$|conftest\.py$/.test(p))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}


/** A field an SDK reads from a reply. */
interface FieldRead {
  file: string;
  line: number;
  field: string;
  /** Reads written as alternatives of one another share a group; only if none is written is it a gap. */
  group: string;
}

interface ReadReply {
  sdk: Sdk;
  file: string;
  line: number;
  method: string;
  path: string;
  reads: FieldRead[];
}

interface Unread {
  file: string;
  line: number;
  why: string;
}

interface SdkReplies {
  replies: ReadReply[];
  noReads: Unread[];
  unread: Unread[];
  requests: number;
}

const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/** Index just past the bracket closing the one at `open`, skipping Python strings. */
function closeOfPy(text: string, open: number): number {
  const pairs: Record<string, string> = { '(': ')', '{': '}', '[': ']' };
  const stack: string[] = [];
  for (let i = open; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      if (text.startsWith(c.repeat(3), i)) {
        const e = text.indexOf(c.repeat(3), i + 3);
        i = e < 0 ? text.length : e + 2;
      } else {
        i++;
        while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
      }
    } else if (pairs[c]) stack.push(pairs[c]);
    else if (c === ')' || c === '}' || c === ']') {
      stack.pop();
      if (stack.length === 0) return i + 1;
    }
  }
  return text.length;
}

/** Python source with every `#` comment blanked; strings (and so docstrings) kept. */
function blankPyComments(src: string): string {
  const out = src.split('');
  for (let i = 0; i < src.length; i++) {
    const c = src[i];
    if (c === '"' || c === "'") {
      if (src.startsWith(c.repeat(3), i)) {
        const e = src.indexOf(c.repeat(3), i + 3);
        i = e < 0 ? src.length : e + 2;
      } else {
        i++;
        while (i < src.length && src[i] !== c && src[i] !== '\n') i += src[i] === '\\' ? 2 : 1;
      }
    } else if (c === '#') {
      while (i < src.length && src[i] !== '\n') out[i++] = ' ';
    }
  }
  return out.join('');
}

/** The pieces of `text` at top-level commas, honouring brackets and Python or JS strings. */
function splitArgs(text: string): string[] {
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

// --- Python ---

/** The text of a Python string expression, each part not written out as HOLE; null if it is not one. */
function pyText(expr: string, region: string, before: number, depth = 0): string | null {
  const e = expr.trim();
  if (e === '' || depth > 4) return null;
  if (/^[A-Za-z_]\w*$/.test(e)) {
    const re = new RegExp(String.raw`^[ \t]*${e}\s*=(?!=)\s*`, 'gm');
    let last: RegExpExecArray | null = null;
    for (let m = re.exec(region); m && m.index < before; m = re.exec(region)) last = m;
    if (!last) return null;
    const from = last.index + last[0].length;
    let end = from;
    for (; end < region.length; end++) {
      const c = region[end];
      if (c === '"' || c === "'") {
        if (region.startsWith(c.repeat(3), end)) return null;
        end++;
        while (end < region.length && region[end] !== c && region[end] !== '\n') end += region[end] === '\\' ? 2 : 1;
      } else if ('({['.includes(c)) end = closeOfPy(region, end) - 1;
      else if (c === '\n') break;
    }
    return pyText(region.slice(from, end), region, last.index, depth + 1);
  }
  // Literals joined by + or by adjacency.
  let out = '';
  let i = 0;
  const s = e.replace(/^\(([\s\S]*)\)$/, '$1');
  while (i < s.length) {
    const rest = s.slice(i);
    const ws = rest.match(/^[\s+]+/);
    if (ws) {
      i += ws[0].length;
      continue;
    }
    const lit = rest.match(/^([fFrRbB]{0,2})("(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*')/);
    if (lit) {
      const body = lit[2].slice(1, -1);
      out += /f/i.test(lit[1]) ? fHoles(body) : body;
      i += lit[0].length;
      continue;
    }
    const id = rest.match(/^[A-Za-z_]\w*/);
    if (id) {
      const sub = pyText(id[0], region, before, depth + 1);
      out += sub ?? HOLE;
      i += id[0].length;
      continue;
    }
    // A call or other expression (`aim_url.rstrip('/')`, `quote(x)`): one hole.
    const call = rest.match(/^[\w.]+\s*\(/);
    if (call) {
      i += closeOfPy(rest, call[0].length - 1);
      out += HOLE;
      continue;
    }
    return null;
  }
  return out;
}

/** An f-string's body with each {...} standing as HOLE. */
function fHoles(body: string): string {
  let out = '';
  for (let i = 0; i < body.length; i++) {
    if (body[i] === '{' && body[i + 1] === '{') {
      out += '{';
      i++;
    } else if (body[i] === '{') {
      i = closeOfPy(body, i) - 1;
      out += HOLE;
    } else out += body[i];
  }
  return out;
}

/** Offsets [start, end) of the Python function (def) around `at`, or the whole text. */
function pyFunction(text: string, at: number): [number, number] {
  const lines = text.split('\n');
  let off = 0;
  const starts: number[] = [];
  for (const l of lines) {
    starts.push(off);
    off += l.length + 1;
  }
  const li = starts.findIndex((s, k) => s <= at && (k + 1 >= starts.length || starts[k + 1] > at));
  let defLine = -1;
  let indent = 0;
  for (let k = li; k >= 0; k--) {
    const m = lines[k].match(/^(\s*)(?:async\s+)?def\s+\w+/);
    if (m && (defLine < 0 ? true : false)) {
      defLine = k;
      indent = m[1].length;
      break;
    }
  }
  if (defLine < 0) return [0, text.length];
  // The function's own header may be inside a nested def of a bigger one: the def found is the innermost one before `at`.
  let k = defLine + 1;
  for (; k < lines.length; k++) {
    if (/^\s*$/.test(lines[k])) continue;
    const ind = lines[k].match(/^(\s*)/)![1].length;
    // Continuation lines of a multi-line signature are indented deeper than the def, so they stay inside.
    if (ind <= indent && !/^\s*[)\]}]/.test(lines[k])) break;
  }
  return [starts[defLine], k < lines.length ? starts[k] : text.length];
}

/** The reads on the names a reply is held in, between `from` and `to` of the text. */
function pyReads(file: string, text: string, bases: string[], from: number, to: number): FieldRead[] {
  const seg = text.slice(from, to);
  const reads: FieldRead[] = [];
  const assigned = new Set<string>();
  for (const b of bases) {
    for (const m of seg.matchAll(new RegExp(String.raw`(?<![\w.])${b}\[\s*(["'])([^"']+)\1\s*\]\s*=(?!=)`, 'g'))) assigned.add(m[2]);
  }
  for (const b of bases) {
    const lead = String.raw`(?<![\w.])${b}`;
    for (const m of seg.matchAll(new RegExp(String.raw`${lead}\s*\.get\(\s*(["'])([^"']+)\1`, 'g'))) {
      reads.push({ file, line: lineAt(text, from + m.index!), field: m[2], group: '' });
    }
    for (const m of seg.matchAll(new RegExp(String.raw`${lead}\[\s*(["'])([^"']+)\1\s*\](?!\s*=(?!=))`, 'g'))) {
      reads.push({ file, line: lineAt(text, from + m.index!), field: m[2], group: '' });
    }
  }
  // Reads of one reply on one line (`a.get("x") or a.get("y")`, `a.get("x", a.get("y"))`) are alternatives: one group.
  for (const r of reads) {
    const sameLine = reads.filter((o) => o.line === r.line).length > 1;
    r.group = sameLine ? `${r.file}:${r.line}` : `${r.file}:${r.line}:${r.field}`;
  }
  return reads.filter((r) => !assigned.has(r.field));
}

function pythonReplies(sources: ReadonlyMap<string, string>): SdkReplies {
  const out: SdkReplies = { replies: [], noReads: [], unread: [], requests: 0 };
  for (const [file, raw] of sources) {
    const text = blankPyComments(raw);
    const find = new RegExp(String.raw`(?<![\w])((?:\w+\.)*)(_make_request|requests\.(?:get|post|put|patch|delete)|(?:\w+\.)?session\.(?:request|get|post|put|patch|delete))\(`, 'g');
    for (const m of text.matchAll(find)) {
      const callee = m[2];
      if (/^\s*def\s+$/.test(text.slice(Math.max(0, m.index! - 8), m.index!)) || /\bdef\s+$/.test(text.slice(0, m.index! + m[1].length))) continue;
      const open = m.index! + m[0].length - 1;
      const close = closeOfPy(text, open);
      const args = splitArgs(text.slice(open + 1, close - 1));
      const kw = (name: string) => args.find((a) => new RegExp(String.raw`^${name}\s*=(?!=)`).test(a))?.replace(/^\w+\s*=\s*/, '');
      const positional = args.filter((a) => !/^\w+\s*=(?!=)/.test(a));
      let verbExpr: string | undefined;
      let urlExpr: string | undefined;
      if (callee === '_make_request') {
        verbExpr = kw('method') ?? positional[0];
        urlExpr = kw('endpoint') ?? positional[1];
      } else if (/session\.request$/.test(callee)) {
        verbExpr = kw('method') ?? positional[0];
        urlExpr = kw('url') ?? positional[1];
      } else {
        verbExpr = `"${callee.split('.').pop()!.toUpperCase()}"`;
        urlExpr = kw('url') ?? positional[0];
      }
      const [fs, fe] = pyFunction(text, m.index!);
      const region = text.slice(fs, fe);
      const rel = m.index! - fs;
      const verb = verbExpr ? pyText(verbExpr, region, rel) : null;
      const url = urlExpr ? pyText(urlExpr, region, rel) : null;
      if (url === null || !url.includes('/api/v1')) continue;
      out.requests++;
      const line = lineAt(text, m.index!);
      const paths = pathsIn(url);
      const method = verb?.toUpperCase() ?? '';
      if (paths.length !== 1 || !(METHODS as readonly string[]).includes(method)) {
        out.unread.push({ file, line, why: `the request's method or address is not fixed by the text (${paths.length} API paths, method ${verb})` });
        continue;
      }
      const route = { method, path: paths[0].path };
      // Where the reply is kept.
      const stmtStart = text.lastIndexOf('\n', m.index!) + 1;
      const prefix = text.slice(stmtStart, m.index!);
      const held = prefix.match(/^\s*(\w+)\s*(?::[^=]+)?=\s*(?:await\s+)?$/)?.[1];
      const after = text.slice(close, fe);
      const bases: string[] = [];
      let stop = fe;
      if (held) {
        const redo = new RegExp(String.raw`^[ \t]*${held}\s*=(?!=)`, 'm').exec(after.slice(after.indexOf('\n') + 1));
        if (redo) stop = close + after.indexOf('\n') + 1 + redo.index;
        if (callee === '_make_request') bases.push(escapeRe(held));
        else {
          bases.push(`${escapeRe(held)}\\.json\\(\\)`);
          for (const j of text.slice(close, stop).matchAll(new RegExp(String.raw`^[ \t]*(\w+)\s*=\s*${escapeRe(held)}\.json\(\)\s*$`, 'gm'))) bases.push(escapeRe(j[1]));
        }
      } else if (callee === '_make_request') {
        const chain = text.slice(close).match(/^\s*(?:\)\s*)?\.get\(\s*(["'])([^"']+)\1/);
        if (chain) {
          out.replies.push({ sdk: 'Python', file, line, ...route, reads: [{ file, line, field: chain[2], group: `${file}:${line}:${chain[2]}` }] });
          continue;
        }
      }
      const reads = bases.length > 0 ? pyReads(file, text, bases, close, stop) : [];
      if (reads.length === 0) out.noReads.push({ file, line, why: `${route.method} ${route.path}: the reply is handed on whole, discarded or read by no named field` });
      else out.replies.push({ sdk: 'Python', file, line, ...route, reads });
    }
  }
  return out;
}

// --- TypeScript ---

/** The text of a TypeScript string expression with each part not written out as HOLE; null if not one. */
function tsText(expr: string, consts: Map<string, string>, region: string, before: number, depth = 0): string | null {
  const e = expr.trim();
  if (e === '' || depth > 4) return null;
  let out = '';
  let i = 0;
  while (i < e.length) {
    const rest = e.slice(i);
    const ws = rest.match(/^[\s+]+/);
    if (ws) {
      i += ws[0].length;
      continue;
    }
    const lit = rest.match(/^("(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*')/);
    if (lit) {
      out += lit[1].slice(1, -1);
      i += lit[0].length;
      continue;
    }
    if (rest[0] === '`') {
      const end = rest.indexOf('`', 1);
      if (end < 0) return null;
      const body = rest.slice(1, end);
      let t = '';
      for (let k = 0; k < body.length; k++) {
        if (body[k] === '$' && body[k + 1] === '{') {
          const stop = closeOf(body, k + 1);
          const inner = body.slice(k + 2, stop - 1).trim();
          t += /^\w+$/.test(inner) && consts.has(inner) ? consts.get(inner)! : HOLE;
          k = stop - 1;
        } else t += body[k];
      }
      out += t;
      i += end + 1;
      continue;
    }
    const id = rest.match(/^[A-Za-z_$][\w$]*/);
    if (id && !/^\s*[.(\[]/.test(rest.slice(id[0].length))) {
      if (consts.has(id[0])) out += consts.get(id[0])!;
      else {
        const re = new RegExp(String.raw`\b(?:const|let)\s+${escapeRe(id[0])}\s*(?::[^=]+)?=\s*`, 'g');
        let last: RegExpExecArray | null = null;
        for (let m = re.exec(region); m && m.index < before; m = re.exec(region)) last = m;
        if (!last) return null;
        const from = last.index + last[0].length;
        let end = from;
        for (; end < region.length; end++) {
          const c = region[end];
          if (c === '"' || c === "'") {
            end++;
            while (end < region.length && region[end] !== c) end += region[end] === '\\' ? 2 : 1;
          } else if (c === '`') end = region.indexOf('`', end + 1);
          else if ('({['.includes(c)) end = closeOf(region, end) - 1;
          else if (c === ';' || c === '\n') break;
        }
        const sub = tsText(region.slice(from, end), consts, region, last.index, depth + 1);
        if (sub === null) return null;
        out += sub;
      }
      i += id[0].length;
      continue;
    }
    // Any other expression (a call, a member): one hole, if it is a single operand.
    const op = rest.match(/^[\w$.]+(?:\??\.[\w$]+)*\s*(?:\(|\[)?/);
    if (op && /[(\[]$/.test(op[0])) {
      i += closeOf(rest, op[0].length - 1);
      out += HOLE;
      continue;
    }
    if (op) {
      i += op[0].length;
      out += HOLE;
      continue;
    }
    return null;
  }
  return out;
}

/** The text with TypeScript comments blanked (strings, template literals and newlines kept). */
function blankTsComments(src: string): string {
  return blankComments(src);
}

/** Offsets of the member names at the top level of an object type's body `{ ... }`. */
function typeMembers(body: string): string[] {
  const names: string[] = [];
  const inner = body.slice(1, body.lastIndexOf('}'));
  let depth = 0;
  let atStart = true;
  for (let i = 0; i < inner.length; i++) {
    const c = inner[i];
    if (depth === 0 && atStart) {
      const m = inner.slice(i).match(/^\s*(?:readonly\s+)?(?:(['"])([^'"]+)\1|([A-Za-z_$][\w$]*))\s*\??\s*:/);
      if (m) names.push(m[2] ?? m[3]);
      atStart = false;
    }
    if (c === '"' || c === "'") {
      i++;
      while (i < inner.length && inner[i] !== c && inner[i] !== '\n') i += inner[i] === '\\' ? 2 : 1;
    } else if (c === '`') i = inner.indexOf('`', i + 1);
    else if ('({[<'.includes(c)) depth++;
    else if (')}]>'.includes(c) && !(c === '>' && inner[i - 1] === '=')) depth--;
    else if ((c === ';' || c === ',' || c === '\n') && depth === 0) atStart = true;
  }
  return names;
}

function tsTypeIndex(texts: Iterable<string>): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const t of texts) {
    for (const m of t.matchAll(/^(?:export\s+)?(?:declare\s+)?interface\s+(\w+)(?:<[^>{]*>)?(?:\s+extends\s+([\w.,\s<>]+?))?\s*\{/gm)) {
      const open = m.index! + m[0].length - 1;
      const members = typeMembers(t.slice(open, closeOf(t, open)));
      const ext = (m[2] ?? '').split(',').map((s) => s.trim().replace(/<.*$/, '')).filter(Boolean);
      out.set(m[1], [...(out.get(m[1]) ?? []), JSON.stringify({ members, ext })]);
    }
    for (const m of t.matchAll(/^(?:export\s+)?type\s+(\w+)(?:<[^>=]*>)?\s*=\s*\{/gm)) {
      const open = m.index! + m[0].length - 1;
      out.set(m[1], [...(out.get(m[1]) ?? []), JSON.stringify({ members: typeMembers(t.slice(open, closeOf(t, open))), ext: [] })]);
    }
  }
  return out;
}

/** The members of a type argument's text, or null where the type names no fixed members. */
function membersOfType(type: string, index: Map<string, string[]>, depth = 0): string[] | null {
  const t = type.trim();
  if (depth > 4 || t === '') return null;
  if (t.startsWith('{')) return closeOf(t, 0) === t.length ? typeMembers(t) : null;
  const m = t.match(/^(\w+)$/);
  if (!m) return null;
  const defs = index.get(m[1]) ?? [];
  if (defs.length !== 1) return null;
  const def = JSON.parse(defs[0]) as { members: string[]; ext: string[] };
  const all = [...def.members];
  for (const e of def.ext) {
    const sub = membersOfType(e, index, depth + 1);
    if (sub === null) return null;
    all.push(...sub);
  }
  return all;
}

const TS_NOT_FIELDS = new Set(['length', 'map', 'filter', 'forEach', 'find', 'some', 'every', 'reduce', 'push', 'slice', 'join', 'includes', 'toString', 'then', 'catch', 'keys', 'values', 'entries', 'concat', 'sort', 'indexOf', 'flatMap', 'trim', 'toISOString']);

function typescriptReplies(sources: ReadonlyMap<string, string>): SdkReplies {
  const out: SdkReplies = { replies: [], noReads: [], unread: [], requests: 0 };
  const texts = new Map([...sources].map(([f, s]) => [f, blankTsComments(s)]));
  const index = tsTypeIndex(texts.values());
  const consts = new Map<string, string>();
  const rawConsts: [string, string][] = [];
  for (const t of texts.values()) for (const m of t.matchAll(/^(?:export\s+)?const\s+([A-Za-z_]\w*)\s*(?::\s*string\s*)?=\s*([^;\n]+);/gm)) rawConsts.push([m[1], m[2]]);
  for (let changed = true; changed; ) {
    changed = false;
    for (const [name, expr] of rawConsts) {
      if (consts.has(name)) continue;
      const v = tsText(expr, consts, '', 0);
      if (v !== null && !v.includes(HOLE)) {
        consts.set(name, v);
        changed = true;
      }
    }
  }
  const find = /\bthis\s*\.\s*(?:host\s*\.\s*)?(request|get|post|put|patch|delete)\s*(<)?/g;
  for (const [file, text] of texts) {
    for (const m of text.matchAll(find)) {
      let at = m.index! + m[0].length;
      let typeArg = '';
      if (m[2]) {
        // The type argument: up to the matching >.
        let depth = 1;
        let k = at;
        for (; k < text.length && depth > 0; k++) {
          if (text[k] === '<') depth++;
          else if (text[k] === '>' && text[k - 1] !== '=') depth--;
        }
        typeArg = text.slice(at, k - 1);
        at = k;
      }
      if (!/^\s*\(/.test(text.slice(at))) continue;
      const open = at + text.slice(at).indexOf('(');
      const close = closeOf(text, open);
      const args = splitArgs(text.slice(open + 1, close - 1));
      const [fs, fe] = tsFunction(text, m.index!);
      const region = text.slice(fs, fe);
      const rel = m.index! - fs;
      const verbText = m[1] === 'request' ? (args[0] !== undefined ? tsText(args[0], consts, region, rel) : null) : m[1].toUpperCase();
      const urlText = (m[1] === 'request' ? args[1] : args[0]) !== undefined ? tsText(m[1] === 'request' ? args[1] : args[0], consts, region, rel) : null;
      if (urlText === null || !urlText.includes('/api/v1')) continue;
      out.requests++;
      const line = lineAt(text, m.index!);
      const paths = pathsIn(urlText);
      const method = (verbText ?? '').toUpperCase();
      if (paths.length !== 1 || !(METHODS as readonly string[]).includes(method)) {
        out.unread.push({ file, line, why: `the request's method or address is not fixed by the text (${paths.length} API paths, method ${verbText})` });
        continue;
      }
      const route = { method, path: paths[0].path };
      const reads: FieldRead[] = [];
      const members = typeArg ? membersOfType(typeArg, index) : null;
      for (const f of members ?? []) reads.push({ file, line, field: f, group: `${file}:${line}:${f}` });
      // Property reads off the variable the reply is kept in.
      const stmtStart = Math.max(text.lastIndexOf(';', m.index!), text.lastIndexOf('{', m.index!), text.lastIndexOf('}', m.index!)) + 1;
      const prefix = text.slice(stmtStart, m.index!).replace(/\bawait\s*$/, '').trim();
      const held = prefix.match(/(?:const|let)\s+(\w+)\s*(?::[^=]+)?=$/)?.[1];
      const destructured = prefix.match(/(?:const|let)\s+\{([^}]*)\}\s*(?::[^=]+)?=$/)?.[1];
      if (destructured) {
        for (const part of destructured.split(',')) {
          const name = part.trim().split(':')[0].trim().replace(/\s*=.*$/, '');
          if (/^\w+$/.test(name)) reads.push({ file, line, field: name, group: `${file}:${line}:${name}` });
        }
      }
      if (held) {
        const rest = text.slice(close, fe);
        const redo = new RegExp(String.raw`\b${held}\s*=(?!=)`).exec(rest);
        const seg = redo ? rest.slice(0, redo.index) : rest;
        const fields = new Set<string>();
        for (const p of seg.matchAll(new RegExp(String.raw`(?<![\w.$])${escapeRe(held)}\s*\??\.\s*([A-Za-z_$][\w$]*)(?!\s*\()`, 'g'))) {
          if (!TS_NOT_FIELDS.has(p[1])) fields.add(p[1]);
        }
        for (const p of seg.matchAll(new RegExp(String.raw`(?<![\w.$])${escapeRe(held)}\s*\??\.?\s*\[\s*(["'])([^"']+)\1\s*\]`, 'g'))) fields.add(p[2]);
        for (const f of fields) reads.push({ file, line, field: f, group: `${file}:${line}:${f}` });
      }
      if (reads.length === 0) out.noReads.push({ file, line, why: `${route.method} ${route.path}: the reply type names no members and no field is read off it` });
      else {
        // One entry per field.
        const seen = new Set<string>();
        out.replies.push({ sdk: 'TypeScript', file, line, ...route, reads: reads.filter((r) => !seen.has(r.field) && !!seen.add(r.field)) });
      }
    }
  }
  return out;
}

/** Offsets [start, end) of the function or method around `at` in TypeScript text: the nearest enclosing `{` block whose head looks like a function. */
function tsFunction(text: string, at: number): [number, number] {
  let depth = 0;
  for (let i = at - 1; i >= 0; i--) {
    const c = text[i];
    if (c === '}') depth++;
    else if (c === '{') {
      if (depth > 0) {
        depth--;
        continue;
      }
      const head = text.slice(Math.max(0, i - 400), i);
      if (/(?:\)\s*(?::\s*[^{;()]*)?|=>)\s*$/.test(head) && !/\b(?:if|for|while|switch|catch)\s*\([^{]*\)\s*$/.test(head) && !/\bwhile\s*\([^{]*\)\s*$/.test(head)) return [i, closeOf(text, i)];
    }
  }
  return [0, text.length];
}

// --- Comparing ---

const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;
const keyOf = (sdk: string, file: string, route: string, field: string) => `${sdk}\0${file}\0${route}\0${field}`;

interface Comparison {
  compared: { reply: ReadReply; missing: FieldRead[]; handlers: string }[];
  cannotTell: Unread[];
}

function compare(replies: SdkReplies, routes: readonly Registration[], backend: ReturnType<typeof backendRepliesFrom>): Comparison {
  const compared: Comparison['compared'] = [];
  const cannotTell: Unread[] = [...replies.unread];
  for (const reply of replies.replies) {
    const matched = routes.filter((r) => (r.method === reply.method || r.method === 'ALL') && routeMatches(segments(r.path), segments(reply.path)));
    if (matched.length === 0) {
      cannotTell.push({ file: reply.file, line: reply.line, why: `${routeOf(reply)}: no registered route matches` });
      continue;
    }
    const written = matched.map((r) => backend.repliesOf(r.handler));
    const bad = written.find((w) => 'why' in w);
    if (bad && 'why' in bad) {
      cannotTell.push({ file: reply.file, line: reply.line, why: `${routeOf(reply)}: ${bad.why}` });
      continue;
    }
    const keys = new Set(written.flatMap((w) => ('keys' in w ? [...w.keys] : [])));
    // A group of alternatives is satisfied when any one is written.
    const satisfied = new Set(reply.reads.filter((r) => keys.has(r.field)).map((r) => r.group));
    compared.push({ reply, missing: reply.reads.filter((r) => !satisfied.has(r.group)), handlers: [...new Set(matched.map((r) => r.handler ?? ''))].join(' + ') });
  }
  return { compared, cannotTell };
}

interface Gap {
  sdk: Sdk;
  /** The SDK source file, relative to the repository's root. */
  file: string;
  /** Method and path as the SDK writes them; every path parameter is :param. */
  route: string;
  field: string;
  reason: string;
}

function checkGaps(results: Comparison[], gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.sdk, g.file, g.route, g.field)));
  const missing = new Map<string, string>();
  const read = new Set<string>();
  for (const result of results) {
    for (const c of result.compared) {
      for (const r of c.reply.reads) read.add(keyOf(c.reply.sdk, r.file, routeOf(c.reply), r.field));
      for (const r of c.missing) missing.set(keyOf(c.reply.sdk, r.file, routeOf(c.reply), r.field), `${c.reply.sdk} ${r.file}:${r.line} ${routeOf(c.reply)} field ${r.field}`);
    }
  }
  return {
    unlisted: [...missing].filter(([k]) => !listed.has(k)).map(([, v]) => v),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.sdk, g.file, g.route, g.field)))
      .map((g) => `${g.sdk} ${g.file} ${g.route} field ${g.field}` + (read.has(keyOf(g.sdk, g.file, g.route, g.field)) ? ' (now written by the handler)' : ' (no longer read, or no longer compared)')),
  };
}

/** The gap list as source lines, for pasting below. */
function gapLines(results: Comparison[]): string[] {
  const out = new Map<string, string>();
  for (const result of results) {
    for (const c of result.compared) {
      for (const r of c.missing) {
        out.set(keyOf(c.reply.sdk, r.file, routeOf(c.reply), r.field), `  { sdk: '${c.reply.sdk}', file: '${r.file}', route: '${routeOf(c.reply)}', field: '${r.field}', reason: '${c.handlers} does not write it in a success reply' },`);
      }
    }
  }
  return [...out.values()];
}

/** The fewest reads and compared requests per SDK; set under what the reader finds today. */
const COMPARED_FLOOR: Record<Sdk, number> = { Python: 15, TypeScript: 8 };

/** Fields an SDK reads today that the handler of the route does not write. */
const KNOWN_GAPS: readonly Gap[] = [
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'id', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'agentId', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'displayName', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'cardUrl', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'capabilities', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'publicKey', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'aimAttestation', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'createdAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/cards/:param', field: 'updatedAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'id', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'name', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'displayName', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'description', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'url', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'cardUrl', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'version', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'capabilities', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'skills', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'publicKey', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'aimAttestation', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'createdAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'updatedAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/discovery/route', field: 'agents', reason: 'h.A2A.RouteByIntentPost does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/security/check', field: 'enforcementMode', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/security/check', field: 'denialReason', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/security/check', field: 'targetAgentId', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/security/check', field: 'skillId', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/security/check', field: 'requesterTrustScore', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/sign', field: 'algorithm', reason: 'h.A2A.SignRequestAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/sign', field: 'publicKey', reason: 'h.A2A.SignRequestAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/sign', field: 'headers', reason: 'h.A2A.SignRequestAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'id', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'evaluatorAgentId', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'subjectAgentId', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'score', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'confidence', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'interactionCount', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'successfulInteractions', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'failedInteractions', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'lastInteractionAt', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'factors', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'peerId', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'peerName', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'trustScore', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'interactionCount', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'lastInteraction', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'id', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'evaluatorAgentId', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'subjectAgentId', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'score', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'confidence', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'interactionCount', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'successfulInteractions', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'failedInteractions', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'lastInteractionAt', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'factors', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent', field: 'status', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'GET /api/v1/a2a/consent/check', field: 'consent', reason: 'h.A2A.CheckConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'id', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'userId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'grantorAgentId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'recipientAgentId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'scope', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'purpose', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'dataTypes', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'consentMethod', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'status', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'grantedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'expiresAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'revokedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'updated', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'id', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'name', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'displayName', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'description', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'url', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'version', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'capabilities', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'publicKey', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'aimAttestation', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'createdAt', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/cards', field: 'updatedAt', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/attestations', field: 'attestingAgentName', reason: 'h.A2A.AttestSkill does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/attestations', field: 'attestationType', reason: 'h.A2A.AttestSkill does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/attestations', field: 'confidence', reason: 'h.A2A.AttestSkill does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/attestations', field: 'evidence', reason: 'h.A2A.AttestSkill does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/attestations', field: 'signature', reason: 'h.A2A.AttestSkill does not write it in a success reply' },
  { sdk: 'TypeScript', file: 'sdk/typescript/src/a2a/A2AClient.ts', route: 'POST /api/v1/a2a/attestations', field: 'isRevoked', reason: 'h.A2A.AttestSkill does not write it in a success reply' },
];

describe('JSON reply fields the Python and TypeScript SDKs read are ones the backend writes', () => {
  const table = readRouteTable();
  const backend = backendRepliesFrom(readAll(backendFiles()));
  const sdks: Sdk[] = ['Python', 'TypeScript'];
  const files = { Python: sdkFiles('Python'), TypeScript: sdkFiles('TypeScript') };
  const found = { Python: pythonReplies(readAll(files.Python)), TypeScript: typescriptReplies(readAll(files.TypeScript)) };
  const results = sdks.map((s) => compare(found[s], table.routes, backend));
  const resultOf = { Python: results[0], TypeScript: results[1] };

  it('collects reads for both SDKs and resolves handler replies, and states the counts', () => {
    for (const s of sdks) {
      const r = found[s];
      const c = resultOf[s];
      console.log(`${s} SDK: ${files[s].length} files read; ${r.requests} requests found; ${c.compared.length} compared, ${r.replies.reduce((n, x) => n + x.reads.length, 0)} field reads, ${c.cannotTell.length} cannot tell, ${r.noReads.length} with no field read`);
      for (const u of c.cannotTell) console.log(`  cannot tell: ${u.file}:${u.line} ${u.why}`);
      for (const u of r.noReads) console.log(`  no field read: ${u.file}:${u.line} ${u.why}`);
      for (const x of c.compared) console.log(`  compared ${x.reply.file.split('/').pop()}:${x.reply.line} ${routeOf(x.reply)} reads [${x.reply.reads.map((f) => f.field).join(',')}]`);
    }
    for (const line of gapLines(results)) console.log(`GAP${line}`);
    expect(files.Python).toContain('sdk/python/aim_sdk/client.py');
    expect(files.TypeScript).toContain('sdk/typescript/src/client/AIMClient.ts');
    expect(table.routes.some((r) => r.path.startsWith('/api/v1/sdk-api/') && r.handler)).toBe(true);
    expect(backend.contextFunctions).toBeGreaterThan(0);
    for (const s of sdks) {
      expect(found[s].replies.reduce((n, x) => n + x.reads.length, 0), `${s} field reads collected`).toBeGreaterThan(0);
      expect(found[s].replies.length + found[s].noReads.length + found[s].unread.length, `${s} requests accounted for`).toBe(found[s].requests);
      expect(resultOf[s].compared.length, `${s} requests compared`).toBeGreaterThanOrEqual(COMPARED_FLOOR[s]);
    }
    const resolved = results.flatMap((r) => r.compared).length;
    expect(resolved, 'handler replies resolved').toBeGreaterThan(0);
  });

  it('every field an SDK reads from a reply is written by its handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(results, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) read that the handler does not write:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap an SDK, a file, a route, a field and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.sdk, g.file, g.route, g.field));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(['Python', 'TypeScript']).toContain(g.sdk);
      expect(g.file).toMatch(g.sdk === 'Python' ? /^sdk\/python\/.*\.py$/ : /^sdk\/typescript\/src\/.*\.ts$/);
      expect(g.route).toMatch(new RegExp(`^(?:${METHODS.join('|')}) /api/v1/`));
      expect(g.field.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('finds a read the handler does not write in in-file samples of both SDKs, and counts what it cannot follow', () => {
    const py = pythonReplies(
      new Map([
        [
          'sdk/python/aim_sdk/sample.py',
          `class C:
    def a(self, agent_id):
        result = self._make_request(
            method="GET",
            endpoint=f"/api/v1/agents/{agent_id}/trust-score",
        )
        x = result.get("score") or result.get("trustScore")
        return result["overall"]

    def b(self):
        return self._make_request("GET", "/api/v1/agents")

    def c(self, m):
        return self._make_request(m, "/api/v1/agents")
`,
        ],
      ]),
    );
    expect(py.requests).toBe(3);
    expect(py.replies).toHaveLength(1);
    expect(py.replies[0].path).toBe('/api/v1/agents/:param/trust-score');
    expect(py.replies[0].reads.map((r) => r.field).sort()).toEqual(['overall', 'score', 'trustScore']);
    expect(py.noReads).toHaveLength(1);
    expect(py.unread).toHaveLength(1);
    const ts = typescriptReplies(
      new Map([
        [
          'sdk/typescript/src/sample.ts',
          `const BASE = '/api/v1/things';
export interface Thing { id: string; name?: string }
class K {
  async one(id: string): Promise<Thing> {
    return this.get<Thing>(\`\${BASE}/\${id}\`);
  }
  async two() {
    const r = await this.request<Record<string, unknown>>('POST', '/api/v1/things', {});
    return r.token ?? r['other'];
  }
  async three(p: string) {
    return this.get<Thing>(p);
  }
}
`,
        ],
      ]),
    );
    expect(ts.requests).toBe(2);
    expect(ts.replies).toHaveLength(2);
    expect(ts.replies[0].path).toBe('/api/v1/things/:param');
    expect(ts.replies[0].reads.map((r) => r.field)).toEqual(['id', 'name']);
    expect(ts.replies[1].reads.map((r) => r.field).sort()).toEqual(['other', 'token']);
  });
});
