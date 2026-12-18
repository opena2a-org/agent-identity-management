import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every query parameter the SDKs', the examples', the scripts' and the tests'
 * request code sends to an AIM API route is one the backend reads.
 *
 * tests/web-app-query-parameters.test.ts holds that for the web app. An SDK or
 * example call that sends a filter, limit, page or sort parameter the handler
 * never reads gets an unfiltered or unpaged answer with no error, so the
 * caller believes a filter worked when it did not. This is that test for the
 * rest of the code that calls the API.
 *
 * THE SENDERS. The tracked files of the Python SDK (sdk/python, not its
 * tests/ and not test_*.py), the TypeScript SDK (sdk/typescript/src, not
 * *.test.ts), the Java SDK (sdk/java/src/main), examples/, scripts/ (all of
 * these without files named test_*, test-* or *.test.*) and tests/ (all of it)
 * are read as text, full-line comments and Python docstrings left out. A
 * route is a text holding a path under /api/v1 (or the A2A client's
 * A2A_BASE_PATH, which is /api/v1/a2a); `{x}`, `${x}`, `$x` and a Java
 * `" + x + "` in it stand for one part. A parameter is collected when it is
 *   1. written after ? or & in the route's own text (`/api/v1/x?limit={n}`);
 *   2. a key of `urlencode({...})` or `new URLSearchParams({...})` written in
 *      the route's text;
 *   3. a key put on a query the code builds a line or a few before or after
 *      the route (a `params` list, dict or URLSearchParams, `.set`,
 *      `.append`, `addQueryParameter`, `endpoint += "?limit="`, a
 *      "userId=%s&scope=%s" text), paired with the nearest route line.
 * The method is the one written beside the route (GET, POST ...) where there
 * is one, else ANY. Links to dashboard pages and calls to other servers have no
 * /api/v1 path and are not read.
 *
 * THE BACKEND'S PARAMETERS and THE COMPARISON are read as the web app's test
 * reads them (c.Query, helpers that read names, struct bindings; per route
 * where every handler registered for the route can be resolved, against every
 * name the backend reads where not).
 *
 * KNOWN_GAPS lists the parameters sent today that the backend does not read,
 * each with the sender's file and line, the route, the parameter and what the
 * caller gets instead. The senders and the backend are left as they are; the
 * list is the hand-over. An unlisted gap fails, and so does a listed one that
 * is no longer a gap (the backend reads it now, or the file no longer sends
 * it), so the list cannot go stale. Either collection coming back empty fails.
 */

/** A query parameter a sender sends and the backend does not read. Remove the entry when it is mended. */
interface Gap {
  /** The sender's file, relative to the repository's root. */
  file: string;
  /** The line the parameter is written on when it was listed; the check goes by file, route and parameter. */
  line: number;
  /** Method and path as the sender shows them (ANY where it shows no method); every path parameter is written :param. */
  route: string;
  /** The query parameter's name. */
  param: string;
  /** What the caller gets instead. */
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java',
    line: 849,
    route: 'GET /api/v1/a2a/tasks',
    param: 'targetAgentId',
    reason: 'the task list reads agentId, not targetAgentId, so the Java client gets a task history that is not narrowed to the target agent it names',
  },
];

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
 * base path in front.
 */
const TABLE_DRIVEN = [{ registrar: 'mountSDKAPIRoutes', table: 'sdkAPIRouteTable', base: 'sdkAPIBasePath' }];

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
      for (const e of entries) {
        const line = lineAt(tableFunc.text, tableFunc.bodyAt + e.index!);
        const path = evalString(e[2].trim(), consts);
        if (path === null) {
          unresolved.push({ file: tableFunc.file, line, func: tableFunc.name, call: `Path: ${e[2].trim()}`, why: 'the path is not a constant string' });
          continue;
        }
        for (const prefix of prefixes) routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, handler: null, file: tableFunc.file, line });
      }
    }
  }
  return { routes, unresolved };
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

// --- The query parameters the backend reads ---

interface Reads {
  /** Names read with a literal. */
  names: Set<string>;
  /** Indexes of this function's parameters read as names (`c.Query(name)`). */
  nameParams: Set<number>;
}

interface BackendReads {
  /** The names the handler named by a registration's handler expression reads, or null where it cannot be matched to one. */
  readsOf(handler: string | null): Set<string> | null;
  /** Every name any code of the backend reads from a query. */
  all: Set<string>;
  /** How many functions take a fiber.Ctx. */
  contextFunctions: number;
}

const CTX_TYPE = /^\*?fiber\.Ctx$/;
const GO_NAME = '[A-Za-z_]\\w*';

/** The `query:"name"` tags in a struct's text. */
function queryTags(text: string): string[] {
  return [...text.matchAll(/`[^`]*\bquery:"([^",]+)[^"]*"[^`]*`/g)].map((m) => m[1]);
}

/** The text of the struct type a variable is declared as in a function body, or of the package's type of that name; '' when not found. */
function structOf(body: string, variable: string, packageTypes: Map<string, string>): string {
  const inline = body.match(new RegExp(String.raw`\bvar\s+${variable}\s+struct\s*\{`));
  if (inline) return body.slice(inline.index!, closeOf(body, inline.index! + inline[0].length - 1));
  const named =
    body.match(new RegExp(String.raw`\bvar\s+${variable}\s+\*?(${GO_NAME})\b`)) ??
    body.match(new RegExp(String.raw`\b${variable}\s*:=\s*&?(${GO_NAME})\s*\{`)) ??
    body.match(new RegExp(String.raw`\b${variable}\s*:=\s*new\((${GO_NAME})\)`));
  return named ? (packageTypes.get(named[1]) ?? '') : '';
}

/** The query parameters the backend's Go source reads, from its files' source keyed by path. */
function backendReadsFrom(sources: Map<string, string>): BackendReads {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const packageTypes = new Map<string, string>();
  for (const t of texts.values()) {
    for (const m of t.matchAll(new RegExp(String.raw`^type\s+(${GO_NAME})\s+struct\s*\{`, 'gm'))) {
      packageTypes.set(m[1], t.slice(m.index!, closeOf(t, m.index! + m[0].length - 1)));
    }
  }
  const ctxFuncs = funcs.filter((f) => f.params.some((p) => CTX_TYPE.test(p.type)));
  const bare = (f: GoFunc) => f.name.split('.').pop()!;
  const byBare = new Map<string, GoFunc[]>();
  for (const f of ctxFuncs) byBare.set(bare(f), [...(byBare.get(bare(f)) ?? []), f]);

  const memo = new Map<GoFunc, Reads>();
  const reads = (f: GoFunc, stack: Set<GoFunc>): Reads => {
    const known = memo.get(f);
    if (known) return known;
    const out: Reads = { names: new Set(), nameParams: new Set() };
    if (stack.has(f)) return out;
    stack.add(f);
    const ctxNames = f.params.filter((p) => CTX_TYPE.test(p.type)).map((p) => p.name);
    for (const c of ctxNames) {
      // a: c.Query("name"); b: c.Query(parameter)
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.Query\(\s*("(?:[^"\\]|\\.)*"|${GO_NAME})`, 'g'))) {
        if (m[1].startsWith('"')) out.names.add(m[1].slice(1, -1));
        else {
          const at = f.params.findIndex((p) => p.name === m[1]);
          if (at >= 0) out.nameParams.add(at);
        }
      }
      // d: c.Bind().Query(&v), c.QueryParser(&v)
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.(?:Bind\(\)\.Query|QueryParser)\(\s*&?(${GO_NAME})`, 'g'))) {
        for (const tag of queryTags(structOf(f.body, m[1], packageTypes))) out.names.add(tag);
      }
      // c: a helper that reads names itself; b: a helper that reads the name it is given.
      for (const m of f.body.matchAll(new RegExp(String.raw`(?<![\w])((?:${GO_NAME}\.)*)(${GO_NAME})\(`, 'g'))) {
        if (m[1] === `${c}.` || m[2] === 'func') continue;
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        if (!args.includes(c)) continue;
        for (const g of byBare.get(m[2]) ?? []) {
          if (g === f) continue;
          const r = reads(g, stack);
          for (const n of r.names) out.names.add(n);
          for (const i of r.nameParams) {
            const arg = args[i] ?? '';
            const lit = arg.match(/^"((?:[^"\\]|\\.)*)"$/);
            if (lit) out.names.add(lit[1]);
            else {
              const own = f.params.findIndex((p) => p.name === arg);
              if (own >= 0) out.nameParams.add(own);
            }
          }
        }
      }
    }
    stack.delete(f);
    memo.set(f, out);
    return out;
  };

  const all = new Set<string>();
  for (const f of ctxFuncs) for (const n of reads(f, new Set()).names) all.add(n);
  // Reads inside function literals (handlers written in the route file) and calls of the name-taking helpers anywhere.
  const nameHelpers = ctxFuncs.map((f) => ({ f, at: [...reads(f, new Set()).nameParams] })).filter((h) => h.at.length > 0);
  for (const t of texts.values()) {
    for (const m of t.matchAll(new RegExp(String.raw`\b(?:c|ctx)\.Query\(\s*"((?:[^"\\]|\\.)*)"`, 'g'))) all.add(m[1]);
    for (const h of nameHelpers) {
      for (const m of t.matchAll(new RegExp(String.raw`(?<![\w])(?:${GO_NAME}\.)*${bare(h.f)}\(`, 'g'))) {
        const args = callArgs(t, m.index! + m[0].length - 1);
        for (const i of h.at) {
          const lit = (args[i] ?? '').match(/^"((?:[^"\\]|\\.)*)"$/);
          if (lit) all.add(lit[1]);
        }
      }
    }
  }

  return {
    all,
    contextFunctions: ctxFuncs.length,
    readsOf(handler) {
      if (!handler || !/^[\w.]+$/.test(handler) || !handler.includes('.')) return null;
      const parts = handler.split('.');
      const method = parts[parts.length - 1];
      const field = parts.length > 2 ? parts[parts.length - 2] : '';
      let candidates = (byBare.get(method) ?? []).filter((f) => f.receiverType);
      if (candidates.length > 1 && field) {
        const named = candidates.filter((f) => f.receiverType!.toLowerCase().startsWith(field.toLowerCase()));
        if (named.length > 0) candidates = named;
      }
      if (candidates.length !== 1) return null;
      return reads(candidates[0], new Set()).names;
    },
  };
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

// --- The query parameters the web app sends ---

// --- The query parameters the SDKs, examples, scripts and tests send ---

interface SentParam {
  file: string;
  /** The line (1-based) the parameter is written on. */
  line: number;
  /** Upper-case method, or ANY where the code shows none. */
  method: string;
  /** The path, query dropped, every part written :param. */
  path: string;
  /** The query parameter's name. */
  name: string;
}

const PARAM_NAME = /^[A-Za-z_][\w.\-[\]]*$/;
const H = '\uE000';
const SOURCE_EXT = /\.(py|ts|tsx|js|mjs|cjs|java|sh)$/;
const TEST_BASENAME = /^(test[_-].*|.*\.test\.\w+|.*_test\.\w+|conftest\.py)$/;

/** The tracked files whose requests are read, relative to the repository's root. */
function senderFiles(): string[] {
  const tracked = execFileSync('git', ['ls-files', '-z', '--cached', '--', 'sdk/python', 'sdk/typescript/src', 'sdk/java/src/main', 'examples', 'scripts', 'tests'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0');
  return tracked
    .filter((p) => SOURCE_EXT.test(p))
    .filter((p) => !p.startsWith('sdk/python/tests/') && !p.startsWith('sdk/python/node_modules/'))
    .filter((p) => p.startsWith('tests/') || !TEST_BASENAME.test(p.split('/').pop()!))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

/** The lines with full-line comments and Python docstrings blanked. */
function codeLines(file: string, text: string): string[] {
  const lines = text.split('\n');
  const py = file.endsWith('.py');
  const hash = py || file.endsWith('.sh');
  let inDoc = false;
  let inBlock = false;
  return lines.map((l) => {
    const t = l.trim();
    if (py) {
      const quotes = (l.match(/"""|'''/g) ?? []).length;
      if (inDoc) {
        if (quotes % 2 === 1) inDoc = false;
        return '';
      }
      if (quotes % 2 === 1) {
        // A docstring opens here unless the line is code that carries the opening quotes after an assignment or call.
        if (/^[rRbBfF]*("""|''')/.test(t)) {
          inDoc = true;
          return '';
        }
        inDoc = true;
        return l;
      }
      if (quotes > 0 && /^[rRbBfF]*("""|''').*("""|''')$/.test(t)) return '';
    }
    if (hash) return t.startsWith('#') ? '' : l;
    if (inBlock) {
      if (t.includes('*/')) inBlock = false;
      return '';
    }
    if (t.startsWith('/*')) {
      if (!t.includes('*/')) inBlock = true;
      return '';
    }
    return t.startsWith('//') || t.startsWith('*') ? '' : l;
  });
}

/** A line with the code's own joins and holes read: base path, Java concatenation, {x}, ${x}, $x. */
function normalise(line: string): string {
  let s = line;
  s = s.replace(/\$\{A2A_BASE_PATH\}/g, '/api/v1/a2a').replace(/A2A_BASE_PATH\s*\+\s*"/g, '"/api/v1/a2a').replace(/\bA2A_BASE_PATH\b/g, '"/api/v1/a2a"');
  // Java: "..." + expr + "..." is one text with a hole; a trailing + expr is a hole at the end.
  s = s.replace(/["']\s*\+\s*[\w.]+(?:\([^()"]*\))?\s*\+\s*["']/g, H);
  s = s.replace(/["']\s*\+\s*[\w.]+(?:\([^()"]*\))?(?=\s*[);,]|\s*$)/g, `${H}"`);
  s = s.replace(/\$\{[^}]*\}/g, H).replace(/\{[^{}]*\}/g, H).replace(/\$\{?[A-Za-z_]\w*\}?/g, H);
  return s;
}

/** The keys written in the first object or tuple list of `urlencode(...)` / `new URLSearchParams(...)` calls on a line. */
function builtKeys(raw: string): string[] {
  const out: string[] = [];
  for (const m of raw.matchAll(/\burlencode\(\s*\{([^}]*)\}\s*\)|new URLSearchParams\(\s*\{([^}]*)\}\s*\)/g)) {
    const body = m[1] ?? m[2];
    for (const piece of body.split(',')) {
      const k = piece.trim().match(/^(?:["']([\w.-]+)["']|(\w+))\s*(?::|$)/);
      if (k) out.push(k[1] ?? k[2]);
    }
  }
  return out;
}

/** The paths under /api/v1 a normalised line holds, with the query written straight after each. */
function routesOn(norm: string): { path: string; query: string; at: number }[] {
  const out: { path: string; query: string; at: number }[] = [];
  for (const m of norm.matchAll(/\/api\/v1\/[^\s"'`?)#]*/g)) {
    const end = m.index! + m[0].length;
    const query = norm[end] === '?' ? norm.slice(end + 1).split(/["'`\s)#]/)[0] : '';
    let raw = m[0].replace(/[.,;:]+$/, '').replace(/([^/\uE000])\uE000+$/, '$1');
    raw = raw
      .split('/')
      .map((s) => (s.includes(H) ? ':param' : s))
      .join('/');
    if (raw.endsWith('/') || raw.includes('*')) continue;
    out.push({ path: raw, query, at: m.index! });
  }
  return out;
}

const queryNames = (query: string) => [...query.matchAll(/(?:^|&)([A-Za-z_][\w.-]*)=/g)].map((m) => m[1]);

/** Lines that put a name on a query the code builds, each with the names it writes. */
function builderNames(raw: string): string[] {
  const out: string[] = [];
  const t = raw.trim();
  // Python: params = [("limit", n), ...], params.append(("status", s)), for name, value in (("limit", limit), ...)
  if (/\bparams\s*=\s*\[|\bparams\.append\(|\bfor\s+\w+,\s*\w+\s+in\s+\(\(/.test(t)) {
    for (const m of t.matchAll(/\(\s*["'](\w+)["']\s*,/g)) out.push(m[1]);
  }
  // params["since"] = x ; params.set('since', x) ; params.append('k', v) on a URLSearchParams
  for (const m of t.matchAll(/\b(?:params|query|qs|searchParams)\[\s*["'](\w+)["']\s*\]\s*=/g)) out.push(m[1]);
  for (const m of t.matchAll(/\b(?:params|query|qs|searchParams|sp)\.(?:set|append)\(\s*["'](\w+)["']/g)) out.push(m[1]);
  // a dict kept in a variable: params = {"agentId": agent_id, ...}; urlencode(params) elsewhere
  const dict = t.match(/\bparams\s*=\s*\{([^}]*)\}/);
  if (dict) for (const m of dict[1].matchAll(/["'](\w+)["']\s*:/g)) out.push(m[1]);
  // a URLSearchParams kept in a variable
  const usp = t.match(/\bparams\s*=\s*new URLSearchParams\(\s*\{([^}]*)\}/);
  if (usp) out.push(...builtKeys(`new URLSearchParams({${usp[1]}})`));
  // a requests/httpx call's params={...} or query={...}
  for (const m of t.matchAll(/\b(?:params|query)\s*=\s*\{([^}]*)\}/g)) for (const k of m[1].matchAll(/["'](\w+)["']\s*:/g)) out.push(k[1]);
  // Java: .addQueryParameter("limit", ...)
  for (const m of t.matchAll(/\.addQueryParameter\(\s*"(\w+)"/g)) out.push(m[1]);
  // endpoint += "?limit=" ; path += "?skillId="
  for (const m of t.matchAll(/\+=\s*f?["'`]\?(\w+)=/g)) out.push(m[1]);
  // A text that is only a query: "userId=%s&scope=%s", `userId=${x}&scope=${y}`
  const only = t.match(/(?:["'`])(\w+=(?:%s|\$\{[^}]*\}|\{[^}]*\})(?:&\w+=(?:%s|\$\{[^}]*\}|\{[^}]*\}))+)(?:["'`])/);
  if (only) out.push(...queryNames(only[1]));
  return out;
}

/** The method written before a route: GET, POST ... in the line or the two before it, or a get( / post( call. */
function methodNear(lines: string[], i: number, at: number): string {
  const prefix = lines[i].slice(0, at);
  const call = prefix.match(/(?:^|[^\w])(get|post|put|patch|delete)\(\s*[^()]*$/);
  if (call) return call[1].toUpperCase();
  const near = [lines[i - 2] ?? '', lines[i - 1] ?? '', prefix].join('\n');
  const all = [...near.matchAll(/["']\b(GET|POST|PUT|PATCH|DELETE)\b["']|\bmethod\s*=\s*["'](GET|POST|PUT|PATCH|DELETE)["']|-X\s+(GET|POST|PUT|PATCH|DELETE)\b/g)];
  const last = all[all.length - 1];
  return last ? (last[1] ?? last[2] ?? last[3]) : 'ANY';
}

/** The query parameters one file sends to an AIM API route. */
function sentParams(file: string, text: string): SentParam[] {
  const lines = codeLines(file, text);
  const norms = lines.map(normalise);
  const routeAt = norms.map(routesOn);
  const out: SentParam[] = [];
  const seen = new Set<string>();
  const add = (line: number, route: { path: string; at: number }, i: number, name: string) => {
    if (!PARAM_NAME.test(name)) return;
    const method = methodNear(norms, i, route.at);
    const key = `${line}\0${method} ${route.path}\0${name}`;
    if (seen.has(key)) return;
    seen.add(key);
    out.push({ file, line, method, path: route.path, name });
  };
  for (let i = 0; i < lines.length; i++) {
    const own = routeAt[i];
    // 1 and 2: names in the route's own text, and urlencode / URLSearchParams keys on the same line.
    if (own.length > 0) {
      for (const r of own) {
        for (const n of queryNames(r.query)) add(i + 1, r, i, n);
        for (const n of builtKeys(lines[i])) add(i + 1, r, i, n);
      }
    }
    // 3: a query built near a route.
    const names = [...builderNames(lines[i]), ...(own.length === 0 ? builtKeys(lines[i]) : [])];
    if (names.length === 0) continue;
    let best: { j: number; r: { path: string; query: string; at: number } } | null = null;
    for (let d = 0; d <= 14; d++) {
      for (const j of d === 0 ? [i] : [i - d, i + d]) {
        if (j < 0 || j >= lines.length || j < i - 8 || routeAt[j].length === 0) continue;
        best = { j, r: routeAt[j][0] };
        break;
      }
      if (best) break;
    }
    if (!best) continue;
    for (const n of names) add(i + 1, best.r, best.j, n);
  }
  return out;
}

const keyOf = (file: string, route: string, param: string) => `${file}\0${route}\0${param}`;
const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;

/** Whether the registration is one the sender's method and path address. */
function addresses(r: Registration, method: string, path: string): boolean {
  return (method === 'ANY' || r.method === method || r.method === 'ALL') && routeMatches(segments(r.path), segments(path));
}

interface Verdict {
  param: SentParam;
  /** How the parameter was compared. */
  how: 'per route' | 'against all names';
  read: boolean;
}

/** Whether each parameter sent is read, per route where its route matches handlers and against all names where not. */
function compare(found: readonly SentParam[], routes: readonly Registration[], backend: BackendReads): Verdict[] {
  return found.map((param) => {
    const matched = routes.filter((r) => addresses(r, param.method, param.path));
    const handlers = matched.map((r) => backend.readsOf(r.handler));
    if (matched.length > 0 && handlers.every((h) => h !== null)) {
      return { param, how: 'per route', read: handlers.some((h) => h!.has(param.name)) };
    }
    return { param, how: 'against all names', read: backend.all.has(param.name) };
  });
}

/** The unread parameters among those sent, and how they compare with the list. */
function checkGaps(found: readonly SentParam[], routes: readonly Registration[], backend: BackendReads, gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route, g.param)));
  const sent = new Set(found.map((p) => keyOf(p.file, routeOf(p), p.name)));
  const missing = new Map<string, SentParam>();
  for (const v of compare(found, routes, backend)) {
    if (!v.read) missing.set(keyOf(v.param.file, routeOf(v.param), v.param.name), v.param);
  }
  return {
    gaps: [...missing.values()],
    unlisted: [...missing.entries()].filter(([k]) => !listed.has(k)).map(([, p]) => `${p.file}:${p.line} ${routeOf(p)} ?${p.name}`),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route, g.param)))
      .map((g) => `${g.file} ${g.route} ?${g.param}` + (sent.has(keyOf(g.file, g.route, g.param)) ? ' (now read by the backend)' : ' (no longer sent by the file)')),
  };
}

describe('query parameters the SDKs, examples, scripts and tests send are ones the backend reads', () => {
  const table = readRouteTable();
  const files = senderFiles();
  const found = files.flatMap((f) => sentParams(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const backendSources = new Map(backendFiles().map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')]));
  const backend = backendReadsFrom(backendSources);

  it('reads the senders and the backend, and finds parameters in both', () => {
    const verdicts = compare(found, table.routes, backend);
    const perRoute = verdicts.filter((v) => v.how === 'per route').length;
    console.log(
      `${files.length} sender files read, ${found.length} query parameters found (${perRoute} compared per route, ${verdicts.length - perRoute} against all names); ` +
        `${backendSources.size} backend files read, ${backend.contextFunctions} functions with a context, ${backend.all.size} names read`,
    );
    expect(found.length).toBeGreaterThan(0);
    expect(backend.all.size).toBeGreaterThan(0);
    expect(backend.all.has('limit') && backend.all.has('offset')).toBe(true);
    expect(perRoute).toBeGreaterThan(0);
    for (const prefix of ['sdk/python/aim_sdk/', 'sdk/typescript/src/', 'sdk/java/src/main/', 'examples/']) {
      expect(files.some((f) => f.startsWith(prefix)), `no file read under ${prefix}`).toBe(true);
    }
    expect(files.some((f) => f.startsWith('scripts/'))).toBe(true);
    expect(files.some((f) => f.startsWith('tests/'))).toBe(true);
    expect(files.filter((f) => f.startsWith('sdk/python/tests/') || /\.test\.ts$/.test(f) && f.startsWith('sdk/'))).toEqual([]);
    for (const sdk of ['sdk/python/', 'sdk/typescript/src/', 'sdk/java/src/main/']) {
      expect(found.some((p) => p.file.startsWith(sdk)), `no parameter found under ${sdk}`).toBe(true);
    }
  });

  it('every query parameter sent is read by the backend, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(found, table.routes, backend, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} query parameter(s) the backend does not read:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap a file, a line, a route, a parameter and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route, g.param));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^(sdk|examples|scripts|tests)\//);
      expect(g.line).toBeGreaterThan(0);
      expect(g.route).toMatch(new RegExp(`^(?:ANY|${METHODS.join('|')}) /api/v1/`));
      expect(g.param).toMatch(PARAM_NAME);
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reports a made-up parameter the backend does not read, per route and against all names', () => {
    const made: SentParam[] = [{ file: 'sdk/python/aim_sdk/x.py', line: 7, method: 'GET', path: '/api/v1/agents', name: 'no_such_query_parameter_for_this_test' }];
    expect(compare(made, table.routes, backend)[0]).toMatchObject({ how: 'per route', read: false });
    expect(checkGaps(made, table.routes, backend, []).unlisted).toEqual(['sdk/python/aim_sdk/x.py:7 GET /api/v1/agents ?no_such_query_parameter_for_this_test']);
    const unmatched: SentParam[] = [{ ...made[0], path: '/api/v1/no-such-route-for-this-test' }];
    expect(compare(unmatched, table.routes, backend)[0]).toMatchObject({ how: 'against all names', read: false });
    expect(checkGaps(unmatched, table.routes, backend, []).unlisted).toHaveLength(1);
    const gap = { file: made[0].file, line: 7, route: 'GET /api/v1/agents', param: made[0].name, reason: 'test' };
    expect(checkGaps(made, table.routes, backend, [gap])).toMatchObject({ unlisted: [], stale: [] });
    const read: SentParam[] = [{ ...made[0], name: 'limit' }];
    expect(checkGaps(read, table.routes, backend, [{ ...gap, param: 'limit' }]).stale).toEqual(['sdk/python/aim_sdk/x.py GET /api/v1/agents ?limit (now read by the backend)']);
  });

  it('reads parameters from route text, urlencode, URLSearchParams, builders and Java concatenation', () => {
    const py = sentParams(
      'sdk/python/aim_sdk/x.py',
      [
        'def f():',
        '    """Calls GET /api/v1/docstring?ignored=1"""',
        '    # /api/v1/comment?ignored=1',
        '    a = c._make_request("GET", f"/api/v1/things/{tid}/parts?limit={n}&offset={o}")',
        "    b = c._make_request('GET', f\"/api/v1/other?{urlencode({'agentId': a, 'sort': s})}\")",
      ].join('\n'),
    );
    const built = sentParams(
      'sdk/python/aim_sdk/x.py',
      ['def g():', '    params = [("page", 1)]', '    params.append(("q", q))', '    return c._make_request(method="GET", endpoint=f"/api/v1/agents?{urlencode(params)}")'].join('\n'),
    );
    const named = sentParams('sdk/python/aim_sdk/x.py', ['q = urlencode({"agentId": a})', 'c._make_request("GET", f"/api/v1/secrets/namespaces?{q}")'].join('\n'));
    expect(named.map((p) => `${p.line} ${p.method} ${p.path} ${p.name}`)).toEqual(['1 GET /api/v1/secrets/namespaces agentId']);
    expect(py.map((p) => `${p.line} ${p.method} ${p.path} ${p.name}`)).toEqual([
      '4 GET /api/v1/things/:param/parts limit',
      '4 GET /api/v1/things/:param/parts offset',
      '5 GET /api/v1/other agentId',
      '5 GET /api/v1/other sort',
    ]);
    expect(built.map((p) => `${p.line} ${p.method} ${p.path} ${p.name}`)).toEqual(['2 GET /api/v1/agents page', '3 GET /api/v1/agents q']);
    const java = sentParams(
      'sdk/java/src/main/java/x/C.java',
      [
        'String r = get(A2A_BASE_PATH + "/cards?limit=" + limit + "&offset=" + offset);',
        'String s = get("/api/v1/x/" + id + "/y?agent_id=" + agentId);',
        'HttpUrl.Builder url = HttpUrl.get(aimUrl + "/api/v1/agents").newBuilder()',
        '    .addQueryParameter("status", status);',
      ].join('\n'),
    );
    expect(java.map((p) => `${p.line} ${p.method} ${p.path} ${p.name}`)).toEqual([
      '1 GET /api/v1/a2a/cards limit',
      '1 GET /api/v1/a2a/cards offset',
      '2 GET /api/v1/x/:param/y agent_id',
      '4 GET /api/v1/agents status',
    ]);
    const ts = sentParams(
      'sdk/typescript/src/x.ts',
      ['const params = new URLSearchParams({ agentId, limit: String(limit) });', 'if (since) params.set("since", since);', 'await this.host.request(`/api/v1/secrets/audit?${params}`);'].join('\n'),
    );
    expect(ts.map((p) => p.name)).toEqual(['agentId', 'limit', 'since']);
    expect(sentParams('examples/x.py', 'requests.get(f"{base}/dashboard/a2a?tab=cards")\n').length).toBe(0);
  });
});
