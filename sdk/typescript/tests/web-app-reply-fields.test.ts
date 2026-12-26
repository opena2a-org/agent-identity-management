import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every JSON field the web app (apps/web) expects in a reply is one the
 * backend's handler for that route writes.
 *
 * tests/sdk-reply-fields-python-typescript.test.ts and
 * tests/java-sdk-response-fields.test.ts hold this for the SDKs; the
 * dashboard is the remaining client of the same handlers. A page that reads a
 * field the server never writes shows an empty cell and no error. Source is
 * read as text only: no server, no network, no database, no build. The Go-side
 * helpers are copied from those tests because the tests share no code.
 *
 * WHAT IS READ. The tracked .ts and .tsx files under apps/web, leaving out
 * tests (*.test.*, *.spec.*, tests/, e2e/), declaration files, node_modules
 * and generated output (.next, out, coverage, dist). A call is
 * `this.request<T>(path, options)` whose path is a text under /api/v1 (a
 * `${...}` part is a path parameter; a query is dropped) and whose method is
 * the `method:` literal of the options (GET without one). The fields the web
 * app expects are: the members of T where the call names one; else the members
 * of the `Promise<R>` the enclosing method declares, when the call is its
 * `return`; and the property names read off the variable the reply is kept in
 * (or destructured from it) within the same function. Members come from an
 * inline object type or an interface / type of apps/web with one definition;
 * arrays, Record, unions and unknown give none. Only top-level fields count.
 *
 * WHAT THE BACKEND WRITES. The handler the route table (apps/backend/cmd/
 * server) registers for the route, and the JSON names of the types it
 * serialises plus the keys of the map literals it writes as replies.
 *
 * LEFT OUT, COUNTED AND PRINTED, NEVER GUESSED. A call whose route is
 * computed, whose method is not a literal, whose reply is read through no
 * named field, whose route no handler matches, or whose handler's reply cannot
 * be resolved; and raw fetch() calls to /api/v1, whose reply is not typed.
 *
 * KNOWN_GAPS lists the mismatches found today: web file and line, route, field
 * and a one-line note. To add one, copy the `GAP` line the first test prints
 * (or the failure message) into the list; to remove one, delete its line once
 * the web app or the handler is mended. A mismatch not listed fails the test,
 * and so does a listed entry that is no longer a mismatch. The line is for the
 * reader; an entry is matched on file, route and field.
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



const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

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

// --- The web app's reads ---

const WEB_ROOT = 'apps/web/';

/** The web app's tracked source files, relative to the repository's root; tests and generated output left out. */
function webFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', WEB_ROOT], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => /\.tsx?$/.test(p) && !p.endsWith('.d.ts'))
    .filter((p) => !/\.(test|spec)\.tsx?$/.test(p))
    .filter((p) => !/(^|\/)(tests?|e2e|__tests__|node_modules|\.next|out|coverage|dist|build)\//.test(p))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

interface FieldRead {
  file: string;
  line: number;
  field: string;
}

interface WebCall {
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

interface WebCalls {
  calls: WebCall[];
  noReads: Unread[];
  unresolved: Unread[];
  /** Calls of this.request found with an /api/v1 path or a computed one. */
  requests: number;
  rawFetches: number;
}

const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;

function webCalls(sources: ReadonlyMap<string, string>): WebCalls {
  const out: WebCalls = { calls: [], noReads: [], unresolved: [], requests: 0, rawFetches: 0 };
  const texts = new Map([...sources].map(([f, s]) => [f, blankComments(s)]));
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
  for (const [file, text] of texts) {
    for (const m of text.matchAll(/(?<![\w$.])fetch\s*\(\s*`?[^,)]*\/api\/v1/g)) {
      void m;
      out.rawFetches++;
    }
    for (const m of text.matchAll(/\bthis\s*\.\s*request\s*(<)?/g)) {
      let at = m.index! + m[0].length;
      let typeArg = '';
      if (m[1]) {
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
      // The declaration of request itself passes its own parameters on; only calls with a path of their own count.
      const line = lineAt(text, m.index!);
      const [fs, fe] = tsFunction(text, m.index!);
      const region = text.slice(fs, fe);
      const urlText = args[0] !== undefined ? tsText(args[0], consts, region, m.index! - fs) : null;
      out.requests++;
      if (urlText === null || !urlText.includes('/api/v1')) {
        out.unresolved.push({ file, line, why: `the route is computed (${(args[0] ?? '').slice(0, 50)})` });
        continue;
      }
      const paths = pathsIn(urlText);
      const opts = args[1] ?? '';
      const lit = opts.match(/\bmethod\s*:\s*(["'])(\w+)\1/);
      const method = opts === '' ? 'GET' : lit ? lit[2].toUpperCase() : /\bmethod\b/.test(opts) ? '' : 'GET';
      if (paths.length !== 1 || !(METHODS as readonly string[]).includes(method)) {
        out.unresolved.push({ file, line, why: `the method or route is not fixed by the text (${paths.length} paths, method ${method || 'computed'})` });
        continue;
      }
      const route = { method, path: paths[0].path };
      const reads: FieldRead[] = [];
      const add = (field: string) => reads.push({ file, line, field });
      const stmtStart = Math.max(text.lastIndexOf(';', m.index!), text.lastIndexOf('{', m.index!), text.lastIndexOf('}', m.index!)) + 1;
      const prefix = text.slice(stmtStart, m.index!).replace(/\bawait\s*$/, '').trim();
      let members = typeArg ? membersOfType(typeArg, index) : null;
      if (!typeArg && /^return$/.test(prefix)) {
        // The reply is what the method returns: its declared Promise<R>. The method head is the last one at the class's indent before the call.
        const heads = [...text.slice(0, m.index!).matchAll(/\n {2}(?:(?:async|private|public|static)\s+)*\w+\s*(?:<[^>\n]*>)?\(/g)];
        const head = heads[heads.length - 1];
        if (head) {
          const pOpen = head.index! + head[0].length - 1;
          const rest = text.slice(closeOf(text, pOpen));
          const decl = rest.match(/^\s*:\s*Promise\s*</);
          if (decl) {
            let depth = 1;
            let k = decl[0].length;
            for (; k < rest.length && depth > 0; k++) {
              if (rest[k] === '<') depth++;
              else if (rest[k] === '>' && rest[k - 1] !== '=') depth--;
            }
            members = membersOfType(rest.slice(decl[0].length, k - 1), index);
          }
        }
      }
      for (const f of members ?? []) add(f);
      const held = prefix.match(/(?:const|let)\s+(\w+)\s*(?::[^=]+)?=$/)?.[1];
      const destructured = prefix.match(/(?:const|let)\s+\{([^}]*)\}\s*(?::[^=]+)?=$/)?.[1];
      if (destructured) {
        for (const part of destructured.split(',')) {
          const name = part.trim().split(':')[0].trim().replace(/\s*=.*$/, '');
          if (/^\w+$/.test(name)) add(name);
        }
      }
      if (held) {
        // A method head at the class's indent ends the reply's scope (a multi-line return type hides the head from tsFunction).
        let rest = text.slice(close, fe);
        const nextMethod = /\n {2}(?:(?:async|private|public|static)\s+)*\w+\s*(?:<[^>\n]*>)?\(/.exec(rest);
        if (nextMethod) rest = rest.slice(0, nextMethod.index);
        const redo = new RegExp(String.raw`\b${held}\s*=(?!=)`).exec(rest);
        const seg = redo ? rest.slice(0, redo.index) : rest;
        const fields = new Set<string>();
        for (const p of seg.matchAll(new RegExp(String.raw`(?<![\w.$])${escapeRe(held)}\s*\??\.\s*([A-Za-z_$][\w$]*)(?![\w$]|\s*\()`, 'g'))) {
          if (!TS_NOT_FIELDS.has(p[1])) fields.add(p[1]);
        }
        for (const p of seg.matchAll(new RegExp(String.raw`(?<![\w.$])${escapeRe(held)}\s*\??\.?\s*\[\s*(["'])([^"']+)\1\s*\]`, 'g'))) fields.add(p[2]);
        for (const f of fields) add(f);
      }
      if (reads.length === 0) out.noReads.push({ file, line, why: `${routeOf(route)}: no member named by the reply type and no field read off it` });
      else {
        const seen = new Set<string>();
        out.calls.push({ file, line, ...route, reads: reads.filter((r) => !seen.has(r.field) && !!seen.add(r.field)) });
      }
    }
  }
  return out;
}

// --- Comparing ---

const keyOf = (file: string, route: string, field: string) => `${file}\0${route}\0${field}`;

interface Comparison {
  compared: { call: WebCall; missing: FieldRead[]; handlers: string }[];
  cannotTell: Unread[];
}

function compare(found: WebCalls, routes: readonly Registration[], backend: ReturnType<typeof backendRepliesFrom>): Comparison {
  const compared: Comparison['compared'] = [];
  const cannotTell: Unread[] = [...found.unresolved];
  for (const call of found.calls) {
    const matched = routes.filter((r) => (r.method === call.method || r.method === 'ALL') && routeMatches(segments(r.path), segments(call.path)));
    if (matched.length === 0) {
      cannotTell.push({ file: call.file, line: call.line, why: `${routeOf(call)}: no registered route matches` });
      continue;
    }
    const written = matched.map((r) => backend.repliesOf(r.handler));
    const bad = written.find((w) => 'why' in w);
    if (bad && 'why' in bad) {
      cannotTell.push({ file: call.file, line: call.line, why: `${routeOf(call)}: ${bad.why}` });
      continue;
    }
    const keys = new Set(written.flatMap((w) => ('keys' in w ? [...w.keys] : [])));
    compared.push({ call, missing: call.reads.filter((r) => !keys.has(r.field)), handlers: [...new Set(matched.map((r) => r.handler ?? ''))].join(' + ') });
  }
  return { compared, cannotTell };
}

interface Gap {
  /** The web file, relative to the repository's root. */
  file: string;
  /** Where the web app reads it today (informational). */
  line: number;
  /** Method and path as the web app writes them; every path parameter is :param. */
  route: string;
  field: string;
  reason: string;
}

function checkGaps(result: Comparison, gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route, g.field)));
  const missing = new Map<string, string>();
  const read = new Set<string>();
  for (const c of result.compared) {
    for (const r of c.call.reads) read.add(keyOf(r.file, routeOf(c.call), r.field));
    for (const r of c.missing) missing.set(keyOf(r.file, routeOf(c.call), r.field), `${r.file}:${r.line} ${routeOf(c.call)} field ${r.field}`);
  }
  return {
    unlisted: [...missing].filter(([k]) => !listed.has(k)).map(([, v]) => v),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route, g.field)))
      .map((g) => `${g.file} ${g.route} field ${g.field}` + (read.has(keyOf(g.file, g.route, g.field)) ? ' (now written by the handler)' : ' (no longer read, or no longer compared)')),
  };
}

function gapLines(result: Comparison): string[] {
  const out = new Map<string, string>();
  for (const c of result.compared) {
    for (const r of c.missing) {
      out.set(keyOf(r.file, routeOf(c.call), r.field), `  { file: '${r.file}', line: ${r.line}, route: '${routeOf(c.call)}', field: '${r.field}', reason: '${c.handlers} does not write it in a success reply' },`);
    }
  }
  return [...out.values()];
}

/** Floors set under what the reader finds today, so the test cannot pass empty. */
const COMPARED_FLOOR = 1;
const FIELDS_FLOOR = 1;

/** Fields the web app reads today that the handler of the route does not write. */
const KNOWN_GAPS: readonly Gap[] = [
  { file: 'apps/web/lib/api.ts', line: 1404, route: 'PUT /api/v1/agents/:param/trust-score', field: 'newScore', reason: 'h.Agent.UpdateAgentTrustScore does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 1482, route: 'GET /api/v1/trust-score/agents/:param', field: 'trustScore', reason: 'h.TrustScore.GetTrustScore does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2110, route: 'POST /api/v1/alert-channels/:param/test', field: 'error', reason: 'h.AlertChannel.TestAlertChannel does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2402, route: 'GET /api/v1/mcp-servers/:param/agents', field: 'connectedAgents', reason: 'h.MCP.GetMCPServerAgents does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2402, route: 'GET /api/v1/mcp-servers/:param/agents', field: 'count', reason: 'h.MCP.GetMCPServerAgents does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2612, route: 'POST /api/v1/mcp-servers/:param/manual-attest', field: 'confidenceScore', reason: 'h.MCPAttestation.ManualAttestMCP does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2647, route: 'PUT /api/v1/agents/:param/mcp-servers', field: 'addedServers', reason: 'h.Agent.AddMCPServersToAgent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2647, route: 'PUT /api/v1/agents/:param/mcp-servers', field: 'totalCount', reason: 'h.Agent.AddMCPServersToAgent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2662, route: 'DELETE /api/v1/agents/:param/mcp-servers/:param', field: 'totalCount', reason: 'h.Agent.RemoveMCPServerFromAgent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 2951, route: 'GET /api/v1/users/me/sdk-tokens/count', field: 'count', reason: 'h.SDKToken.GetActiveTokenCount does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3570, route: 'POST /api/v1/attestations/:param/revoke', field: 'revokedAt', reason: 'h.MCPAttestation.RevokeAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'id', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'agentId', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'provider', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'capabilities', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'authentication', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'supportsAuthenticatedExtendedCard', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'aimAttestation', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'aimAttestationExpiresAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'publicKey', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'verified', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'createdAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3713, route: 'GET /api/v1/a2a/agents/:param/card', field: 'updatedAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'id', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'name', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'description', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'url', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'version', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'provider', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'capabilities', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'authentication', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'defaultInputModes', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'defaultOutputModes', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'supportsAuthenticatedExtendedCard', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'aimAttestation', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'aimAttestationExpiresAt', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'publicKey', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'verified', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'createdAt', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3717, route: 'POST /api/v1/a2a/agents/:param/card', field: 'updatedAt', reason: 'h.A2A.RegisterAgentCard does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'id', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'name', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'description', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'url', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'version', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'provider', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'capabilities', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'skills', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'authentication', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'defaultInputModes', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'defaultOutputModes', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'supportsAuthenticatedExtendedCard', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'aimAttestation', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'aimAttestationExpiresAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'publicKey', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'verified', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'createdAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3724, route: 'POST /api/v1/a2a/agents/:param/card/refresh', field: 'updatedAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3757, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'message', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3763, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'agentName', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3763, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'peerAgentName', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3773, route: 'GET /api/v1/a2a/agents/:param/skills', field: 'total', reason: 'h.A2A.GetAgentSkills does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3784, route: 'GET /api/v1/a2a/skills/search', field: 'total', reason: 'h.A2A.SearchSkills does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3816, route: 'POST /api/v1/a2a/tasks', field: 'clientAgentName', reason: 'h.A2A.LogTask does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3816, route: 'POST /api/v1/a2a/tasks', field: 'remoteAgentName', reason: 'h.A2A.LogTask does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'id', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'externalTaskId', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'contextId', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'clientAgentId', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'clientAgentName', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'remoteAgentId', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'remoteAgentName', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'skillId', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'policyDecision', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'clientTrustScoreSnapshot', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'remoteTrustScoreSnapshot', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'messageCount', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'durationMs', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'errorCode', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'errorMessage', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'createdAt', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'startedAt', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3828, route: 'PUT /api/v1/a2a/tasks/:param/state', field: 'completedAt', reason: 'h.A2A.UpdateTaskState does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3893, route: 'POST /api/v1/a2a/consent', field: 'sourceAgentId', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3893, route: 'POST /api/v1/a2a/consent', field: 'targetAgentId', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3893, route: 'POST /api/v1/a2a/consent', field: 'status', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3893, route: 'POST /api/v1/a2a/consent', field: 'revocationReason', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3893, route: 'POST /api/v1/a2a/consent', field: 'legalBasis', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3893, route: 'POST /api/v1/a2a/consent', field: 'retentionPeriod', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3893, route: 'POST /api/v1/a2a/consent', field: 'metadata', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'id', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'userId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'sourceAgentId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'targetAgentId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'purpose', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'dataTypes', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'status', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'grantedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'expiresAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'revokedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'revocationReason', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'legalBasis', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'retentionPeriod', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'metadata', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'createdAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3909, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'updatedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3925, route: 'GET /api/v1/a2a/consent/check', field: 'consent', reason: 'h.A2A.CheckConsent does not write it in a success reply' },
  { file: 'apps/web/lib/api.ts', line: 3209, route: 'GET /api/v1/compliance/access-review', field: 'total', reason: 'h.Compliance.GetAccessReview does not write it in a success reply' },
];

describe('JSON reply fields the web app reads are ones the backend writes', () => {
  const table = readRouteTable();
  const backend = backendRepliesFrom(readAll(backendFiles()));
  const files = webFiles();
  const found = webCalls(readAll(files));
  const result = compare(found, table.routes, backend);
  const fieldsChecked = result.compared.reduce((n, c) => n + c.call.reads.length, 0);

  it('collects the web app\u2019s reads, pairs them with handlers, and states the counts', () => {
    console.log(`web app: ${files.length} files read; ${found.requests} this.request calls, ${found.rawFetches} raw fetch calls to /api/v1 (untyped, not judged); ${result.compared.length} paired with a handler, ${fieldsChecked} fields checked, ${result.cannotTell.length} cannot tell, ${found.noReads.length} with no field read`);
    for (const u of result.cannotTell) console.log(`  cannot tell: ${u.file}:${u.line} ${u.why}`);
    for (const u of found.noReads) console.log(`  no field read: ${u.file}:${u.line} ${u.why}`);
    for (const line of gapLines(result)) console.log(`GAP${line}`);
    expect(files).toContain('apps/web/lib/api.ts');
    expect(table.routes.some((r) => r.handler)).toBe(true);
    expect(backend.contextFunctions).toBeGreaterThan(0);
    expect(found.calls.length + found.noReads.length + found.unresolved.length, 'calls accounted for').toBe(found.requests);
    expect(result.compared.length, 'calls paired with a handler').toBeGreaterThan(0);
    expect(result.compared.length).toBeGreaterThanOrEqual(COMPARED_FLOOR);
    expect(fieldsChecked, 'fields checked').toBeGreaterThan(0);
    expect(fieldsChecked).toBeGreaterThanOrEqual(FIELDS_FLOOR);
  });

  it('every field the web app reads from a reply is written by its handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(result, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) read that the handler does not write:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap a file, a line, a route, a field and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route, g.field));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^apps\/web\/.*\.tsx?$/);
      expect(g.line).toBeGreaterThan(0);
      expect(g.route).toMatch(new RegExp(`^(?:${METHODS.join('|')}) /api/v1/`));
      expect(g.field.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('finds a read the handler does not write in an in-file sample, and counts what it cannot follow', () => {
    const sample = webCalls(
      new Map([
        [
          'apps/web/lib/sample.ts',
          [
            'interface Thing { id: string; nosuchfield: string }',
            'class C {',
            '  async a(): Promise<Thing> {',
            '    return this.request(`/api/v1/agents/${id}`);',
            '  }',
            '  async b() {',
            '    const r = await this.request<{ x: string }>("/api/v1/agents", { method: "POST" });',
            '    return r.y;',
            '  }',
            '  async c(p: string) {',
            '    return this.request(p);',
            '  }',
            '}',
          ].join('\n'),
        ],
      ]),
    );
    expect(sample.requests).toBe(3);
    expect(sample.unresolved).toHaveLength(1);
    expect(sample.calls.map((c) => [routeOf(c), c.reads.map((r) => r.field).join(',')])).toEqual([
      ['GET /api/v1/agents/:param', 'id,nosuchfield'],
      ['POST /api/v1/agents', 'x,y'],
    ]);
  });
});
