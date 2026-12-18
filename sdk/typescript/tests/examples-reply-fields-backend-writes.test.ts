import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, readdirSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every JSON field the code under examples/, scripts/ and tests/ (the
 * top-level folders) reads from the reply of an AIM API route is a field the
 * backend's handler for that route writes.
 *
 * java-sdk-response-fields, sdk-reply-fields-python-typescript and
 * web-app-reply-fields hold this for the SDKs and the web app;
 * examples-scripts-tests-body-fields holds the request side for these three
 * folders. A field read that the server never writes gives None, null or a
 * default, so an example or a check looks as if it works while it reads
 * nothing. The Go-side helpers are copied from the SDK test (the tests share
 * no code). Files are read as text only: nothing is built, run or requested.
 *
 * THE READS. The tracked Python and shell files of the three folders are read.
 * A request is
 *   - Python: requests.<verb>/request(...), <x>.session.<verb>/request(...) or
 *     an SDK client's _make_request(method=, endpoint=);
 *   - shell: a curl command, or the aim_backend_post_json PATH BODY OUT helper
 *     of scripts/lib/aim-backend.sh (a POST);
 * whose address holds one /api/v1 path once the file's constants are put in
 * (Python upper-case module constants and names assigned earlier in the
 * function, shell variables assigned one literal); an interpolated part is
 * one path segment of any value. The fields read from its reply are
 *   - Python: the literal keys of `.get("k")`, `["k"]` and `"k" in` on the
 *     name the reply is kept in (`.json()` of a response, or an SDK call's
 *     result) until that name is assigned again; reads joined by `or` on one
 *     line are alternatives, a gap only if none is written;
 *   - shell: the first key of a jq filter applied to the reply (piped, or to
 *     the variable the reply is kept in: `echo "$R" | jq '.a.b'` reads a;
 *     `.a // .b` are alternatives), the key a `python3 -c` piped the reply
 *     reads off json.load(sys.stdin), and, for a reply written to a file, the
 *     "key" a grep or sed pattern names or aim_backend_json_string NAME KEY
 *     FILE reads.
 * A grep or sed of the raw reply finds the key at any depth, so it is
 * compared with every name the reply writes at any depth; every other read is
 * of a top-level key and is compared with the top-level names only.
 * JavaScript and TypeScript files of the three folders request no AIM API
 * route today; a test below fails when one names /api/v1, so the reader is
 * extended before such a request goes unread.
 *
 * THE WRITES. The route is matched in the table read from
 * apps/backend/cmd/server; its handler under
 * apps/backend/internal/interfaces/http/handlers gives the keys of every
 * success `c.JSON(x)`: a fiber.Map literal, a struct (its json tags, embedded
 * structs followed), a variable built from one and filled by `m["k"] = …`,
 * or what a called function returns; a helper handed the context whose result
 * the handler returns is followed. The names below the top level are those of
 * nested map literals and of the struct types of struct fields.
 *
 * LEFT OUT. A read whose route cannot be told (the address is built at run
 * time), a reply whose route is not registered or whose handler's reply cannot
 * be read, and a read at any depth that is not found where a nested value of
 * the reply cannot be read, are counted and printed with file, line and
 * reason: neither a gap nor fine.
 *
 * KNOWN_GAPS lists the mismatches found today, one per file, line, route and
 * field. An unlisted mismatch fails, and so does a listed one that no longer
 * is one, so the list stays true. The test mends nothing.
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


/** The type text of each named field of a struct's text (`{ ... }`); embedded fields give their type as name and type. */
function structFieldTypes(struct: string): string[] {
  const inner = struct.slice(struct.indexOf('{') + 1, struct.lastIndexOf('}'));
  const out: string[] = [];
  let current = '';
  let depth = 0;
  for (const line of inner.split('\n')) {
    current += (current ? ' ' : '') + line.trim();
    for (const ch of line.replace(/`[^`]*`|"(?:[^"\\]|\\.)*"/g, '')) {
      if (ch === '{') depth++;
      else if (ch === '}') depth--;
    }
    if (depth > 0) continue;
    const entry = current.replace(/\s*`[^`]*`\s*$/, '').trim();
    current = '';
    if (!entry) continue;
    const embedded = entry.match(/^\*?([\w.]+)$/);
    if (embedded) out.push(embedded[1]);
    else {
      const head = entry.match(new RegExp(String.raw`^${GO_NAME}(?:\s*,\s*${GO_NAME})*\s+(.+)$`));
      if (head) out.push(head[1].trim());
    }
  }
  return out;
}

class CannotRead extends Error {}

function fail(why: string): never {
  throw new CannotRead(why);
}


const readAll = (files: string[]) => new Map(files.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')]));

// --- The JSON keys the backend's handlers write ---

type ReplyKeys = { keys: Set<string> } | { why: string };

/** The names a handler's success replies write at any depth; `incomplete` where a nested value's names cannot all be read. */
type DeepKeys = { keys: Set<string>; incomplete: boolean } | { why: string };

function backendRepliesFrom(sources: Map<string, string>): { repliesOf(handler: string | null): ReplyKeys; deepRepliesOf(handler: string | null): DeepKeys; contextFunctions: number } {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const types = goTypes(texts.values());
  const dirOf = (file: string) => file.slice(0, file.lastIndexOf('/'));
  /** Each type name's declarations with the package directory that declares them. */
  const typeHomes = new Map<string, { dir: string; def: string }[]>();
  for (const [f, t] of texts) for (const [name, defs] of goTypes([t])) for (const def of defs) typeHomes.set(name, [...(typeHomes.get(name) ?? []), { dir: dirOf(f), def }]);
  /** The package directory the reader is in: the handler's, or the callee's it follows. */
  let here = '';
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

  /** Set while the names at any depth are collected (deepRepliesOf); null otherwise. */
  let deep: { keys: Set<string>; incomplete: boolean } | null = null;

  /** Adds the names a field of type `type` writes below it to `deep`. */
  const deepOfType = (type: string, seen: Set<string>) => {
    if (!deep) return;
    const t = type.replace(/^(?:\*|\[\d*\])+/, '').trim();
    if (/^map\[/.test(t) || /^(?:interface\s*\{\s*\}|any|json\.RawMessage|fiber\.Map)$/.test(t)) {
      deep.incomplete = true;
      return;
    }
    const bare = t.match(/^(?:[a-z]\w*\.)?([A-Z]\w*)$/)?.[1];
    if (!bare || seen.has(bare)) return;
    const defs = types.get(bare) ?? [];
    if (defs.length !== 1 || !defs[0].startsWith('{')) return; // a type of another module (uuid.UUID, time.Time) or a named scalar
    if (marshalers.has(bare)) {
      deep.incomplete = true;
      return;
    }
    seen.add(bare);
    for (const n of structJsonNames(defs[0], types)) deep.keys.add(n);
    for (const ft of structFieldTypes(defs[0])) deepOfType(ft, seen);
  };

  /** Adds the names a map value's expression writes to `deep`. */
  const deepOfValue = (value: string) => {
    if (!deep) return;
    const v = value.trim().replace(/^&/, '');
    const map = v.match(MAP_LIT);
    if (map) {
      for (const piece of splitTop(v.slice(map[0].length, closeOf(v, map[0].length - 1) - 1))) {
        const k = piece.match(/^"((?:[^"\\]|\\.)*)"\s*:\s*([\s\S]*)$/);
        if (!k) {
          deep.incomplete = true;
          continue;
        }
        deep.keys.add(k[1]);
        deepOfValue(k[2]);
      }
      return;
    }
    const lit = v.match(/^(?:\[\])?(?:[a-z]\w*\.)?([A-Z]\w*)\s*\{/);
    if (lit) return deepOfType(lit[1], new Set());
    if (/^(?:"(?:[^"\\]|\\.)*"|`[^`]*`|-?\d[\d.]*|true|false|nil)$/.test(v)) return;
    deep.incomplete = true;
  };

  const structKeys = (name: string, qual?: string): Set<string> => {
    let defs = types.get(name) ?? [];
    if (defs.length === 0) return fail(`the type ${name} is not declared in the backend`);
    if (new Set(defs).size > 1) {
      // The same name in several packages: the one the qualifier names, or else the reader's own package's.
      const homes = (typeHomes.get(name) ?? []).filter((h) => (qual ? h.dir.endsWith(`/${qual}`) : h.dir === here));
      defs = homes.map((h) => h.def);
    }
    if (new Set(defs).size !== 1) return fail(`the type name ${name} is declared more than once`);
    if (!defs[0].startsWith('{')) return fail(`the type ${name} is not a struct`);
    if (marshalers.has(name)) return fail(`the type ${name} has its own MarshalJSON`);
    const names = new Set(structJsonNames(defs[0], types));
    if (deep) for (const ft of structFieldTypes(defs[0])) deepOfType(ft, new Set([name]));
    return names;
  };

  const mapKeys = (lit: string, open: number): Set<string> => {
    const keys = new Set<string>();
    for (const piece of splitTop(lit.slice(open + 1, closeOf(lit, open) - 1))) {
      const k = piece.match(/^"((?:[^"\\]|\\.)*)"\s*:/);
      if (!k) return fail(`a key of the reply map is computed (${piece.slice(0, 30)})`);
      keys.add(k[1]);
      deepOfValue(piece.slice(k[0].length));
    }
    return keys;
  };

  const MAP_LIT = /^(?:fiber\.Map|map\[string\](?:interface\s*\{\s*\}|any|string|\w+))\s*\{/;

  const resolveExpr = (body: string, raw: string, depth: number): Set<string> => {
    if (depth > 8) return fail('the reply is built through too many names');
    const e = raw.trim().replace(/^&/, '');
    const map = e.match(MAP_LIT);
    if (map) return mapKeys(e, map[0].length - 1);
    const lit = e.match(/^(?:([a-z]\w*)\.)?([A-Z]\w*)\s*\{/);
    if (lit) return structKeys(lit[2], lit[1]);
    if (/^[A-Za-z_]\w*$/.test(e)) return resolveVar(body, e, depth);
    const call = e.match(/^[\w.]+\s*\(/);
    if (call && closeOf(e, call[0].length - 1) === e.length) return calleeKeys(e, depth + 1);
    return fail(`the reply value ${e.slice(0, 40)} is not a literal or a variable`);
  };

  /** The keys of what a callee returns first. */
  const calleeKeys = (call: string, depth: number): Set<string> => {
    const m = call.match(/^((?:[\w]+\s*\.\s*)*)(\w+)\s*\(/);
    if (!m) return fail(`${call.slice(0, 40)} is not a call the reader can follow`);
    let cands = (byBare.get(m[2]) ?? []).filter((f) => f.results !== '');
    if (cands.length > 1) {
      const owner = m[1].replace(/\s+/g, '').split('.').filter(Boolean).pop()?.toLowerCase();
      const named = owner ? cands.filter((f) => f.receiverType && f.receiverType.toLowerCase().includes(owner.replace(/s$/, '').replace(/^(?:h|svc|s)$/, ''))) : [];
      if (named.length > 0) cands = named;
    }
    if (cands.length !== 1) return fail(`${m[2]}() is not one function of the backend`);
    const callee = cands[0];
    const outer = here;
    here = dirOf(callee.file);
    try {
      return calleeResult(callee, m[2], depth);
    } finally {
      here = outer;
    }
  };

  const calleeResult = (callee: GoFunc, calleeName: string, depth: number): Set<string> => {
    const m = [callee.name, calleeName];
    const first = splitTop(callee.results.replace(/^\(/, '').replace(/\)$/, ''))[0]?.replace(/^\w+\s+(?=[*\[\w])/, '') ?? '';
    const type = first.replace(/^\*/, '');
    if (type.startsWith('[]')) return fail(`${m[1]}() returns a list`);
    if (type.startsWith('map[') || type === 'fiber.Map' || type === 'interface{}' || type === 'any') {
      const keys = new Set<string>();
      let found = 0;
      for (const r of callee.body.matchAll(/\breturn\s+([^\n]+)/g)) {
        const piece = splitTop(r[1])[0];
        if (!piece || piece === 'nil') continue;
        found++;
        for (const k of resolveExpr(callee.body, piece, depth + 1)) keys.add(k);
      }
      return found > 0 ? keys : fail(`${m[1]}() returns a map the reader cannot list`);
    }
    const name = type.split('.').pop()!;
    if (!/^[A-Z]\w*$/.test(name)) return fail(`${m[1]}() returns ${type}`);
    return structKeys(name, type.includes('.') ? type.split('.')[0] : undefined);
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
    for (const m of body.matchAll(new RegExp(String.raw`\b${v}\["((?:[^"\\]|\\.)*)"\]\s*=(?!=)`, 'g'))) {
      keys.add(m[1]);
      if (deep) deep.incomplete = true;
    }
    return keys;
  };

  const SUCCESS = /^(?:fiber\.Status(?:OK|Created|Accepted|NonAuthoritativeInfo|PartialContent)|20\d)$/;

  /** The keys of every success reply of a handler. */
  const repliesIn = (f: GoFunc, depth = 0): { keys: Set<string>; replies: number } => {
    const ctx = f.params.filter((p) => CTX_TYPE.test(p.type)).map((p) => p.name);
    const keys = new Set<string>();
    let replies = 0;
    const outer = here;
    here = dirOf(f.file);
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
        // A status a function of errors gives (`status, message := registrationErrorResponse(err)`).
        if (/^\w+$/.test(status) && new RegExp(String.raw`\b${status}\b[\w\s,]*:?=\s*\w*[Ee]rror\w*\(`).test(f.body)) continue;
        return fail(`the status ${status} is not a constant`);
      }
      replies++;
      for (const k of resolveExpr(f.body, arg, 0)) keys.add(k);
    }
    // A helper handed the context whose result the handler returns writes the reply itself.
    for (const m of f.body.matchAll(/\breturn\s+(?:\w+\.)?(\w+)\(\s*(\w+)\s*[,)]/g)) {
      // A helper named for a failure writes an error reply, which is not compared.
      if (!ctx.includes(m[2]) || /Fail|Error|Refus|Forbid|Unauthori|Denied|Reject|NotFound|BadRequest|Conflict|TooMany/.test(m[1])) continue;
      const cands = ctxFuncs.filter((g) => bare(g) === m[1]);
      if (cands.length !== 1) return fail(`the reply is written by ${m[1]}(), which is not one function of the backend`);
      if (depth >= 3) return fail(`the reply is written through too many helpers (${m[1]}())`);
      const sub = repliesIn(cands[0], depth + 1);
      replies += sub.replies;
      for (const k of sub.keys) keys.add(k);
    }
    here = outer;
    return { keys, replies };
  };

  return {
    contextFunctions: ctxFuncs.length,
    deepRepliesOf(handler) {
      deep = { keys: new Set(), incomplete: false };
      try {
        const top = this.repliesOf(handler);
        if ('why' in top) return top;
        for (const k of top.keys) deep.keys.add(k);
        return deep;
      } finally {
        deep = null;
      }
    },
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
        const { keys, replies } = repliesIn(candidates[0]);
        if (replies === 0) fail('no success reply written with the context\'s JSON the reader can follow');
        return { keys };
      } catch (e) {
        if (!(e instanceof CannotRead)) throw e;
        return { why: `${handler}: ${e.message}` };
      }
    },
  };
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
function pyText(expr: string, region: string, before: number, depth = 0, consts: ReadonlyMap<string, string> = new Map()): string | null {
  const e = expr.trim();
  if (e === '' || depth > 4) return null;
  if (/^[A-Za-z_]\w*$/.test(e)) {
    const re = new RegExp(String.raw`^[ \t]*${e}\s*=(?!=)\s*`, 'gm');
    let last: RegExpExecArray | null = null;
    for (let m = re.exec(region); m && m.index < before; m = re.exec(region)) last = m;
    if (!last) return consts.get(e) ?? null;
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
    return pyText(region.slice(from, end), region, last.index, depth + 1, consts);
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
      out += /f/i.test(lit[1]) ? fHoles(body, consts) : body;
      i += lit[0].length;
      continue;
    }
    const id = rest.match(/^[A-Za-z_]\w*/);
    if (id) {
      const sub = pyText(id[0], region, before, depth + 1, consts);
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

/** An f-string's body with each {...} standing as HOLE, or as the module constant it names. */
function fHoles(body: string, consts: ReadonlyMap<string, string> = new Map()): string {
  let out = '';
  for (let i = 0; i < body.length; i++) {
    if (body[i] === '{' && body[i + 1] === '{') {
      out += '{';
      i++;
    } else if (body[i] === '{') {
      const stop = closeOfPy(body, i);
      const inner = body.slice(i + 1, stop - 1).trim();
      out += consts.get(inner) ?? HOLE;
      i = stop - 1;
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

// --- The files under examples/, scripts/ and tests/ ---

const SCANNED_ROOTS = ['examples', 'scripts', 'tests'];
const PY = /\.py$/;
const SH = /\.(?:sh|bash)$/;
const JS = /\.(?:js|mjs|cjs|jsx|ts|tsx|mts|cts)$/;

/** The tracked Python, shell, JavaScript and TypeScript files of the three top-level folders. */
function scannedFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', ...SCANNED_ROOTS], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => PY.test(p) || SH.test(p) || JS.test(p))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

/** A field read from a reply. */
interface FieldRead {
  file: string;
  line: number;
  field: string;
  /** Reads written as alternatives of one another (`a or b`, `.a // .b`) share a group: a gap only if none is written. */
  group: string;
  /** True where the read finds the name at any depth (grep or sed on the raw reply), false for a top-level key. */
  anyDepth: boolean;
}

interface ReadReply {
  file: string;
  line: number;
  method: string;
  path: string;
  reads: FieldRead[];
}

interface LeftOut {
  file: string;
  line: number;
  why: string;
  /** The field reads of the reply left out. */
  reads: number;
}

interface Found {
  /** Requests to an AIM API route whose method and path the text fixes. */
  requests: number;
  replies: ReadReply[];
  /** Requests whose reply is read by no named field. */
  noReads: LeftOut[];
  /** Requests whose reply is read but whose route cannot be told. */
  leftOut: LeftOut[];
}

const emptyFound = (): Found => ({ requests: 0, replies: [], noReads: [], leftOut: [] });

/** Groups reads on one line that are joined by `or` (Python) as alternatives; others stand alone. */
function grouped(reads: FieldRead[], lineText: (line: number) => string): FieldRead[] {
  for (const r of reads) {
    const alternatives = reads.filter((o) => o.line === r.line).length > 1 && /\bor\b|\.get\([^)]*\.get\(/.test(lineText(r.line));
    r.group = alternatives ? `${r.file}:${r.line}` : `${r.file}:${r.line}:${r.field}`;
  }
  return reads;
}

/** A reply's route once its address text is known; null where the address is not one AIM API path. */
function routeFrom(url: string | null, verb: string | null): { method: string; path: string } | { why: string } | null {
  if (url === null) return { why: 'the address is not a text the reader can put together' };
  if (!url.includes('/api/v1')) return url.includes(HOLE) ? { why: `the address ${url.replace(new RegExp(HOLE, 'g'), '{…}')} is put together at run time` } : null;
  const paths = pathsIn(url);
  const method = (verb ?? '').toUpperCase();
  if (paths.length !== 1) return { why: `the address holds ${paths.length} API paths` };
  if (!(METHODS as readonly string[]).includes(method)) return { why: `the method ${verb} is not fixed by the text` };
  return { method, path: paths[0].path };
}

// --- Python ---

/** The module's upper-case constants assigned once at the top level, as text. */
function pyConstants(text: string): Map<string, string> {
  const raw = new Map<string, string[]>();
  for (const m of text.matchAll(/^([A-Z][A-Z0-9_]*)\s*=(?!=)\s*([^\n]+)$/gm)) raw.set(m[1], [...(raw.get(m[1]) ?? []), m[2]]);
  const out = new Map<string, string>();
  for (let changed = true; changed; ) {
    changed = false;
    for (const [name, exprs] of raw) {
      if (out.has(name) || exprs.length !== 1) continue;
      const v = pyText(exprs[0], '', 0, 0, out);
      if (v !== null && !v.includes(HOLE)) {
        out.set(name, v);
        changed = true;
      }
    }
  }
  return out;
}

/** The top-level keys read off the names in `bases` between `from` and `to`; a key the code assigns itself is not a read. */
function pyKeyReads(file: string, text: string, bases: string[], from: number, to: number): FieldRead[] {
  const seg = text.slice(from, to);
  const reads: FieldRead[] = [];
  const assigned = new Set<string>();
  for (const b of bases) {
    for (const m of seg.matchAll(new RegExp(String.raw`(?<![\w.])${b}\[\s*(["'])([^"']+)\1\s*\]\s*=(?!=)`, 'g'))) assigned.add(m[2]);
  }
  const at = (i: number, field: string) => reads.push({ file, line: lineAt(text, from + i), field, group: '', anyDepth: false });
  for (const b of bases) {
    const lead = String.raw`(?<![\w.])${b}`;
    for (const m of seg.matchAll(new RegExp(String.raw`${lead}\s*\.get\(\s*(["'])([^"']+)\1`, 'g'))) at(m.index!, m[2]);
    for (const m of seg.matchAll(new RegExp(String.raw`${lead}\[\s*(["'])([^"']+)\1\s*\](?!\s*=(?!=))`, 'g'))) at(m.index!, m[2]);
    for (const m of seg.matchAll(new RegExp(String.raw`(["'])([^"'\n]+)\1\s+in\s+${b}(?![\w.(\[])`, 'g'))) at(m.index!, m[2]);
  }
  const lines = text.split('\n');
  return grouped(reads, (l) => lines[l - 1] ?? '').filter((r) => !assigned.has(r.field));
}

const PY_CALL = /(?<![\w.])((?:\w+\.)*)(_make_request|requests\.(?:get|post|put|patch|delete|request)|session\.(?:request|get|post|put|patch|delete))\(/g;

function pythonReads(sources: ReadonlyMap<string, string>): Found {
  const out = emptyFound();
  for (const [file, raw] of sources) {
    const text = blankPyComments(raw);
    const consts = pyConstants(text);
    for (const m of text.matchAll(PY_CALL)) {
      const callee = m[2];
      if (/\bdef\s+$/.test(text.slice(Math.max(0, m.index! - 12), m.index!))) continue;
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
      } else if (/\.request$/.test(callee)) {
        verbExpr = kw('method') ?? positional[0];
        urlExpr = kw('url') ?? positional[1];
      } else {
        verbExpr = `"${callee.split('.').pop()!.toUpperCase()}"`;
        urlExpr = kw('url') ?? positional[0];
      }
      const [fs, fe] = pyFunction(text, m.index!);
      const region = text.slice(fs, fe);
      const rel = m.index! - fs;
      const verb = verbExpr ? pyText(verbExpr, region, rel, 0, consts) : null;
      const url = urlExpr ? pyText(urlExpr, region, rel, 0, consts) : null;
      const line = lineAt(text, m.index!);

      // Where the reply is kept, and the reads off it.
      const stmtStart = text.lastIndexOf('\n', m.index!) + 1;
      const held = text.slice(stmtStart, m.index!).match(/^\s*(\w+)\s*(?::[^=]+)?=\s*(?:await\s+)?$/)?.[1];
      const after = text.slice(close, fe);
      const bases: string[] = [];
      let stop = fe;
      let reads: FieldRead[] = [];
      const chained = text.slice(close).match(callee === '_make_request' ? /^\s*(?:\.get\(\s*(["'])([^"']+)\1|\[\s*(["'])([^"']+)\3\s*\])/ : /^\s*\.json\(\)\s*(?:\.get\(\s*(["'])([^"']+)\1|\[\s*(["'])([^"']+)\3\s*\])/);
      const chainedField = chained?.[2] ?? chained?.[4];
      if (chainedField) {
        // A key read straight off the call: what is kept is that key's value, not the reply.
        reads = [{ file, line, field: chainedField, group: `${file}:${line}:${chainedField}`, anyDepth: false }];
      } else if (held) {
        const nextLine = after.indexOf('\n') + 1;
        const redo = nextLine > 0 ? new RegExp(String.raw`^[ \t]*${held}\s*=(?!=)`, 'm').exec(after.slice(nextLine)) : null;
        if (redo) stop = close + nextLine + redo.index;
        if (callee === '_make_request') bases.push(escapeRe(held));
        else {
          bases.push(`${escapeRe(held)}\\.json\\(\\)`);
          for (const j of text.slice(close, stop).matchAll(new RegExp(String.raw`^[ \t]*(\w+)\s*=\s*${escapeRe(held)}\.json\(\)(?:\s+if\b[^\n]*)?[ \t]*$`, 'gm'))) bases.push(escapeRe(j[1]));
        }
        reads = pyKeyReads(file, text, bases, close, stop);
      }

      const route = routeFrom(url, verb);
      if (route === null) continue; // not an AIM API address
      if ('why' in route) {
        if (reads.length > 0) out.leftOut.push({ file, line, why: route.why, reads: reads.length });
        continue;
      }
      out.requests++;
      if (reads.length === 0) out.noReads.push({ file, line, why: `${route.method} ${route.path}: the reply is discarded, handed on whole or read by no named top-level key`, reads: 0 });
      else out.replies.push({ file, line, ...route, reads });
    }
  }
  return out;
}

// --- Shell ---

/** Shell text with every whole-line comment blanked (the shebang too). */
function blankShComments(src: string): string {
  return src
    .split('\n')
    .map((l) => (/^\s*#/.test(l) ? ' '.repeat(l.length) : l))
    .join('\n');
}

/** The end of the logical shell line holding `from`: the first newline whose line does not end in a backslash. */
function shLineEnd(text: string, from: number): number {
  for (let i = text.indexOf('\n', from); i >= 0; i = text.indexOf('\n', i + 1)) {
    if (!/\\[ \t]*$/.test(text.slice(text.lastIndexOf('\n', i - 1) + 1, i))) return i;
  }
  return text.length;
}

/** The file's variables assigned exactly once, to a text with no expansion in it. */
function shConstants(text: string): Map<string, string> {
  const all = new Map<string, string[]>();
  for (const m of text.matchAll(/^[ \t]*(?:export\s+|readonly\s+|local\s+)?([A-Za-z_]\w*)=("[^"\n]*"|'[^'\n]*'|[^\s;'"]*)/gm)) {
    all.set(m[1], [...(all.get(m[1]) ?? []), m[2]]);
  }
  const out = new Map<string, string>();
  for (const [name, values] of all) {
    if (values.length !== 1) continue;
    const v = values[0].replace(/^(["'])([\s\S]*)\1$/, '$2');
    if (!/[$`]/.test(v)) out.set(name, v);
  }
  return out;
}

/** A shell word with its quotes taken off and each expansion put in, or HOLE where it is not a known constant. */
function shText(word: string, consts: ReadonlyMap<string, string>): string {
  let out = '';
  let i = 0;
  while (i < word.length) {
    const c = word[i];
    if (c === "'") {
      const e = word.indexOf("'", i + 1);
      out += word.slice(i + 1, e < 0 ? word.length : e);
      i = e < 0 ? word.length : e + 1;
    } else if (c === '"') i++;
    else if (c === '$') {
      const braced = word.slice(i).match(/^\$\{(\w+)[^}]*\}/);
      const bare = word.slice(i).match(/^\$(\w+)/);
      const sub = word.slice(i).match(/^\$\(/);
      if (braced) {
        out += consts.get(braced[1]) ?? HOLE;
        i += braced[0].length;
      } else if (bare) {
        out += consts.get(bare[1]) ?? HOLE;
        i += bare[0].length;
      } else if (sub) {
        out += HOLE;
        i = closeOf(word, i + 1);
      } else {
        out += c;
        i++;
      }
    } else if (c === '\\') {
      out += word[i + 1] === '\n' ? '' : (word[i + 1] ?? '');
      i += 2;
    } else {
      out += c;
      i++;
    }
  }
  return out;
}

/** The words of a shell command text (quotes kept), up to its first pipe, `;`, `&&`, `||` or closing `)`. */
function shWords(cmd: string): { words: string[]; rest: string } {
  const words: string[] = [];
  let i = 0;
  while (i < cmd.length) {
    const ws = cmd.slice(i).match(/^(?:\s|\\\n)+/);
    if (ws) {
      i += ws[0].length;
      continue;
    }
    if (/^(?:\||;|&&|\)|>)/.test(cmd.slice(i)) && !/^\|\|/.test(cmd.slice(i))) return { words, rest: cmd.slice(i) };
    if (/^\|\|/.test(cmd.slice(i))) return { words, rest: cmd.slice(i) };
    let j = i;
    while (j < cmd.length && !/\s/.test(cmd[j]) && !(cmd[j] === '|' || cmd[j] === ';' || (cmd[j] === ')' && !cmd.slice(i, j).includes('$(')))) {
      const c = cmd[j];
      if (c === "'") {
        const e = cmd.indexOf("'", j + 1);
        j = e < 0 ? cmd.length : e + 1;
      } else if (c === '"') {
        j++;
        while (j < cmd.length && cmd[j] !== '"') j += cmd[j] === '\\' ? 2 : 1;
        j++;
      } else if (c === '$' && cmd[j + 1] === '(') j = closeOf(cmd, j + 1);
      else if (c === '\\') j += 2;
      else j++;
    }
    words.push(cmd.slice(i, j));
    i = j;
  }
  return { words, rest: '' };
}

/** The top-level keys a jq filter reads; alternatives joined by // share a group. */
function jqFields(filter: string): string[][] {
  const out: string[][] = [];
  for (const piece of filter.split(/\|(?!\|)/).slice(0, 1)) {
    const alts: string[] = [];
    for (const alt of piece.split('//')) {
      const m = alt.trim().match(/^\.(?:([A-Za-z_]\w*)|\[\s*"([^"]+)"\s*\])/);
      if (m) alts.push(m[1] ?? m[2]);
    }
    if (alts.length > 0) out.push(alts);
  }
  return out;
}

/** The reads a pipe after the request makes of the reply: a jq filter or a python -c that loads stdin. */
function pipeReads(file: string, text: string, rest: string, restAt: number): FieldRead[] {
  const reads: FieldRead[] = [];
  const line = (i: number) => lineAt(text, restAt + i);
  const jq = rest.match(/^\s*\|\s*jq\s+(?:-[A-Za-z]+\s+)*('([^']*)'|"([^"]*)")/);
  if (jq) {
    for (const alts of jqFields(jq[2] ?? jq[3])) {
      const l = line(jq.index! + jq[0].length);
      for (const f of alts) reads.push({ file, line: l, field: f, group: `${file}:${l}:${alts.join('|')}`, anyDepth: false });
    }
  }
  const py = rest.match(/^\s*\|\s*python3?\s+-c\s+("(?:[^"\\]|\\.)*"|'[^']*')/);
  if (py) {
    const code = py[1];
    for (const k of code.matchAll(/json\.loads?\([^)]*\)\s*(?:\[\s*\\?(["'])([^"'\\]+)\\?\1\s*\]|\.get\(\s*\\?(["'])([^"'\\]+)\\?\3)/g)) {
      const f = k[2] ?? k[4];
      const l = line(py.index! + py[0].indexOf(k[0]));
      reads.push({ file, line: l, field: f, group: `${file}:${l}:${f}`, anyDepth: false });
    }
  }
  return reads;
}

/** Reads of the variable `held` a request's reply was kept in: `echo "$held" | jq '…'` or `jq '…' <<< "$held"`, until it is assigned again. */
function heldReads(file: string, text: string, held: string, from: number): FieldRead[] {
  const redo = new RegExp(String.raw`^[ \t]*(?:local\s+)?${held}=`, 'm').exec(text.slice(from));
  const to = redo ? from + redo.index : text.length;
  const seg = text.slice(from, to);
  const ref = String.raw`"?\$\{?${held}\}?"?`;
  const reads: FieldRead[] = [];
  const re = new RegExp(String.raw`(?:(?:echo|printf\s+(?:'%s\\n'|'%s'|"%s\\n"|"%s"))\s+${ref}\s*\|\s*jq\s+(?:-[A-Za-z]+\s+)*('([^']*)'|"([^"]*)")|jq\s+(?:-[A-Za-z]+\s+)*('([^']*)'|"([^"]*)")\s*<<<\s*${ref})`, 'g');
  for (const m of seg.matchAll(re)) {
    const filter = m[2] ?? m[3] ?? m[5] ?? m[6] ?? '';
    const l = lineAt(text, from + m.index!);
    for (const alts of jqFields(filter)) for (const f of alts) reads.push({ file, line: l, field: f, group: `${file}:${l}:${alts.join('|')}`, anyDepth: false });
  }
  return reads;
}

/** Reads of the file a reply was written to, at any depth: grep or sed patterns naming a "key", and aim_backend_json_string NAME KEY FILE. */
function fileReads(file: string, text: string, out: string, from: number, to: number): FieldRead[] {
  const reads: FieldRead[] = [];
  const seg = text.slice(from, to);
  let at = 0;
  for (const l of seg.split('\n')) {
    const lineNo = lineAt(text, from + at);
    at += l.length + 1;
    if (!l.includes(out)) continue;
    const helper = l.match(/\baim_backend_json_string\s+\w+\s+([A-Za-z_]\w*)\s/);
    if (helper) reads.push({ file, line: lineNo, field: helper[1], group: `${file}:${lineNo}:${helper[1]}`, anyDepth: true });
    if (/\b(?:grep|sed)\b/.test(l)) {
      for (const q of l.matchAll(/'([^']*)'/g)) {
        for (const k of q[1].matchAll(/"([A-Za-z_]\w*)"/g)) reads.push({ file, line: lineNo, field: k[1], group: `${file}:${lineNo}:${k[1]}`, anyDepth: true });
      }
    }
  }
  return reads;
}

function shellReads(sources: ReadonlyMap<string, string>): Found {
  const out = emptyFound();
  for (const [file, raw] of sources) {
    const text = blankShComments(raw);
    const consts = shConstants(text);
    for (const m of text.matchAll(/(?<![\w-])(curl|aim_backend_post_json)(?=\s)/g)) {
      const start = m.index!;
      const end = shLineEnd(text, start);
      const cmd = text.slice(start, end);
      if (/^\w+\s*\(\)/.test(cmd)) continue; // the helper's own definition
      const { words, rest } = shWords(cmd.slice(m[0].length));
      const restAt = start + m[0].length + (cmd.length - m[0].length - rest.length);
      const line = lineAt(text, start);
      let url: string | null = null;
      let verb: string | null = null;
      let outFile: string | null = null;
      if (m[1] === 'aim_backend_post_json') {
        verb = 'POST';
        url = words[0] !== undefined ? shText(words[0], consts) : null;
        outFile = words[2] ?? null;
      } else {
        const takesValue = /^(?:-X|--request|-H|--header|-d|--data(?:-raw|-binary|-urlencode)?|--json|-o|--output|-w|--write-out|-u|--user|-F|--form|-m|--max-time|--connect-timeout|-A|--user-agent|-e|--referer|-b|--cookie|-c|--cookie-jar|--retry|--retry-delay|--cacert|--cert|--key)$/;
        let sendsData = false;
        for (let k = 0; k < words.length; k++) {
          const w = words[k];
          if (takesValue.test(w)) {
            const v = words[k + 1] ?? '';
            if (w === '-X' || w === '--request') verb = shText(v, consts);
            if (/^(?:-d|--data|--json)/.test(w)) sendsData = true;
            if (w === '-o' || w === '--output') outFile = v;
            k++;
            continue;
          }
          if (w.startsWith('-')) continue;
          const t = shText(w, consts);
          if (url === null && (t.includes('/api/v1') || t.includes('://') || t.startsWith(HOLE))) url = t;
        }
        verb = verb ?? (sendsData ? 'POST' : 'GET');
      }

      // Where the reply goes, and the reads of it.
      let reads: FieldRead[] = [];
      const before = text.slice(text.lastIndexOf('\n', start) + 1, start);
      const held = before.match(/(?:^|[\s;])(?:local\s+)?([A-Za-z_]\w*)=\$\(\s*$/)?.[1];
      if (outFile && outFile !== '/dev/null') {
        // Until the next request that writes the same file, or the end of the function.
        const next = text.slice(end).search(new RegExp(String.raw`(?:aim_backend_post_json\s+\S+\s+\S+\s+|-o\s+)${escapeRe(outFile)}|^\}`, 'm'));
        reads = fileReads(file, text, outFile, end, next < 0 ? text.length : end + next);
      } else {
        reads = pipeReads(file, text, rest, restAt);
        if (held) reads.push(...heldReads(file, text, held, end));
      }

      const route = routeFrom(url, verb);
      if (route === null) continue;
      if ('why' in route) {
        if (reads.length > 0) out.leftOut.push({ file, line, why: route.why, reads: reads.length });
        continue;
      }
      out.requests++;
      if (reads.length === 0) out.noReads.push({ file, line, why: `${route.method} ${route.path}: the reply is discarded, saved whole or read by no named field`, reads: 0 });
      else out.replies.push({ file, line, ...route, reads });
    }
  }
  return out;
}

// --- Comparing ---

const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;
const keyOf = (file: string, line: number, route: string, field: string) => `${file}\0${line}\0${route}\0${field}`;

interface Missing extends FieldRead {
  route: string;
  handlers: string;
}

interface Comparison {
  compared: { reply: ReadReply; missing: Missing[]; handlers: string }[];
  /** Replies (or reads at any depth) whose handler's reply cannot be read. */
  cannotTell: LeftOut[];
  /** Field reads compared with the names written. */
  readsCompared: number;
  /** Names the matched handlers write, all told. */
  written: number;
}

function compare(found: Found, routes: readonly Registration[], backend: ReturnType<typeof backendRepliesFrom>): Comparison {
  const result: Comparison = { compared: [], cannotTell: [], readsCompared: 0, written: 0 };
  for (const reply of found.replies) {
    const matched = routes.filter((r) => (r.method === reply.method || r.method === 'ALL') && routeMatches(segments(r.path), segments(reply.path)));
    if (matched.length === 0) {
      result.cannotTell.push({ file: reply.file, line: reply.line, why: `${routeOf(reply)}: no registered route matches`, reads: reply.reads.length });
      continue;
    }
    const top = matched.map((r) => backend.repliesOf(r.handler));
    const bad = top.find((w) => 'why' in w);
    if (bad && 'why' in bad) {
      result.cannotTell.push({ file: reply.file, line: reply.line, why: `${routeOf(reply)}: ${bad.why}`, reads: reply.reads.length });
      continue;
    }
    const handlers = [...new Set(matched.map((r) => r.handler ?? ''))].join(' + ');
    const keys = new Set(top.flatMap((w) => ('keys' in w ? [...w.keys] : [])));
    result.written += keys.size;
    let deepKeys: Set<string> | null = null;
    let deepIncomplete = false;
    if (reply.reads.some((r) => r.anyDepth)) {
      const deep = matched.map((r) => backend.deepRepliesOf(r.handler));
      deepKeys = new Set(deep.flatMap((w) => ('keys' in w ? [...w.keys] : [])));
      deepIncomplete = deep.some((w) => 'why' in w || w.incomplete);
    }
    const writes = (r: FieldRead) => keys.has(r.field) || (r.anyDepth && !!deepKeys?.has(r.field));
    const satisfied = new Set(reply.reads.filter(writes).map((r) => r.group));
    const compared: FieldRead[] = [];
    for (const r of reply.reads) {
      if (!satisfied.has(r.group) && r.anyDepth && deepIncomplete) {
        result.cannotTell.push({ file: r.file, line: r.line, why: `${routeOf(reply)}: ${r.field} is read at any depth and a nested value of ${handlers}'s reply cannot be read`, reads: 1 });
        continue;
      }
      compared.push(r);
    }
    result.readsCompared += compared.length;
    const missing = compared.filter((r) => !satisfied.has(r.group)).map((r) => ({ ...r, route: routeOf(reply), handlers }));
    result.compared.push({ reply, missing, handlers });
  }
  return result;
}

interface Gap {
  /** The file that reads the field, relative to the repository's root. */
  file: string;
  /** The line of the read. */
  line: number;
  /** Method and path as the file writes them; every path parameter is :param. */
  route: string;
  field: string;
  reason: string;
}

function checkGaps(result: Comparison, gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.line, g.route, g.field)));
  const missing = new Map<string, string>();
  const read = new Set<string>();
  for (const c of result.compared) {
    for (const r of c.reply.reads) read.add(keyOf(r.file, r.line, routeOf(c.reply), r.field));
    for (const r of c.missing) missing.set(keyOf(r.file, r.line, r.route, r.field), `${r.file}:${r.line} ${r.route} field ${r.field}${r.anyDepth ? ' (at any depth)' : ''} (${r.handlers})`);
  }
  return {
    unlisted: [...missing].filter(([k]) => !listed.has(k)).map(([, v]) => v),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.line, g.route, g.field)))
      .map((g) => `${g.file}:${g.line} ${g.route} field ${g.field}` + (read.has(keyOf(g.file, g.line, g.route, g.field)) ? ' (now written by the handler)' : ' (no longer read there, or no longer compared)')),
  };
}

/** The gap list as source lines, for pasting below. */
function gapLines(result: Comparison): string[] {
  return result.compared.flatMap((c) =>
    c.missing.map((r) => `  { file: '${r.file}', line: ${r.line}, route: '${r.route}', field: '${r.field}', reason: '${r.handlers} writes no ${r.field}${r.anyDepth ? ' at any depth of' : ' at the top level of'} a success reply' },`),
  );
}

/** The fewest field reads compared; set under what the reader finds today, so a reader that stops finding them fails. */
const COMPARED_FLOOR = 30;

/** Fields read from a reply today that the route's handler does not write. */
const KNOWN_GAPS: readonly Gap[] = [
  { file: 'scripts/test_a2a_e2e.py', line: 245, route: 'POST /api/v1/public/register', field: 'token', reason: 'h.PublicRegistration.RegisterUser answers a registration request awaiting approval (success, message, registrationRequest, requestId) and writes no token' },
  { file: 'scripts/test_a2a_e2e.py', line: 247, route: 'POST /api/v1/public/register', field: 'organizationId', reason: 'h.PublicRegistration.RegisterUser writes no organizationId at the top level of its reply (success, message, registrationRequest, requestId)' },
  { file: 'scripts/test_a2a_e2e.py', line: 259, route: 'POST /api/v1/public/login', field: 'token', reason: 'h.PublicRegistration.Login writes the token as accessToken; it writes no token' },
  { file: 'tests/e2e/test_drift_e2e.py', line: 53, route: 'POST /api/v1/agents', field: 'talks_to', reason: 'h.Agent.CreateAgent writes the list as talksTo (agentResponse); it writes no talks_to' },
  { file: 'tests/scripts/test_python_sdk_complete.py', line: 147, route: 'GET /api/v1/sdk-api/agents/:param', field: 'status', reason: 'h.Agent.GetAgentByIdentifier writes status only inside its agent object, not at the top level the script reads' },
  { file: 'tests/scripts/test_python_sdk_complete.py', line: 148, route: 'GET /api/v1/sdk-api/agents/:param', field: 'trustScore', reason: 'h.Agent.GetAgentByIdentifier writes trustScore only inside its agent object, not at the top level the script reads' },
  { file: 'tests/scripts/test_python_sdk_complete.py', line: 149, route: 'GET /api/v1/sdk-api/agents/:param', field: 'capabilities', reason: 'h.Agent.GetAgentByIdentifier writes capabilities only inside its agent object, not at the top level the script reads' },
  { file: 'tests/scripts/test_auto_verification.sh', line: 40, route: 'POST /api/v1/agents', field: 'agent', reason: 'h.Agent.CreateAgent writes the agent flat at the top level (agentResponse); there is no agent object for jq .agent.id' },
  { file: 'tests/scripts/test_auto_verification.sh', line: 41, route: 'POST /api/v1/agents', field: 'agent', reason: 'h.Agent.CreateAgent writes the agent flat at the top level (agentResponse); there is no agent object for jq .agent.status' },
  { file: 'tests/scripts/test_auto_verification.sh', line: 42, route: 'POST /api/v1/agents', field: 'agent', reason: 'h.Agent.CreateAgent writes the agent flat at the top level (agentResponse); there is no agent object for jq .agent.verified_at' },
  { file: 'tests/scripts/test_auto_verification.sh', line: 43, route: 'POST /api/v1/agents', field: 'agent', reason: 'h.Agent.CreateAgent writes the agent flat at the top level (agentResponse); there is no agent object for jq .agent.trust_score' },
  { file: 'tests/scripts/test_auto_verification.sh', line: 93, route: 'GET /api/v1/agents/:param', field: 'verified_at', reason: 'h.Agent.GetAgent writes verifiedAt (agentResponse); it writes no verified_at' },
];

describe('JSON reply fields the code under examples/, scripts/ and tests/ reads are fields the backend writes', () => {
  const table = readRouteTable();
  const backend = backendRepliesFrom(readAll(backendFiles()));
  const files = scannedFiles();
  const sources = readAll(files);
  const pick = (re: RegExp) => new Map([...sources].filter(([f]) => re.test(f)));
  const py = pythonReads(pick(PY));
  const sh = shellReads(pick(SH));
  const found: Found = {
    requests: py.requests + sh.requests,
    replies: [...py.replies, ...sh.replies],
    noReads: [...py.noReads, ...sh.noReads],
    leftOut: [...py.leftOut, ...sh.leftOut],
  };
  const result = compare(found, table.routes, backend);

  it('reads the three folders, ties reads to routes and resolves what the handlers write, and states the counts', () => {
    const readCount = found.replies.reduce((n, r) => n + r.reads.length, 0);
    const leftOutReads = found.leftOut.reduce((n, r) => n + r.reads, 0) + result.cannotTell.reduce((n, r) => n + r.reads, 0);
    console.log(`${files.length} files read; ${found.requests} AIM API requests found; ${found.replies.length} with field reads (${readCount} reads), ${found.noReads.length} with none; ${result.readsCompared} reads compared with ${result.written} names written; ${leftOutReads} reads left out`);
    for (const u of found.leftOut) console.log(`  left out (route cannot be told): ${u.file}:${u.line} ${u.why} (${u.reads} reads)`);
    for (const u of result.cannotTell) console.log(`  left out (cannot tell): ${u.file}:${u.line} ${u.why} (${u.reads} reads)`);
    for (const u of found.noReads) console.log(`  no field read: ${u.file}:${u.line} ${u.why}`);
    for (const c of result.compared) console.log(`  compared ${c.reply.file}:${c.reply.line} ${routeOf(c.reply)} reads [${c.reply.reads.map((r) => r.field + (r.anyDepth ? '*' : '')).join(',')}] of ${c.handlers}`);
    for (const l of gapLines(result)) console.log(`GAP${l}`);
    expect(files.some((f) => f.startsWith('examples/'))).toBe(true);
    expect(files.some((f) => f.startsWith('scripts/'))).toBe(true);
    expect(files.some((f) => f.startsWith('tests/'))).toBe(true);
    expect(backend.contextFunctions).toBeGreaterThan(0);
    expect(readCount, 'field reads found').toBeGreaterThan(0);
    expect(result.readsCompared, 'field reads compared').toBeGreaterThan(0);
    expect(result.written, 'names the handlers write').toBeGreaterThan(0);
    expect(result.readsCompared, 'field reads compared').toBeGreaterThanOrEqual(COMPARED_FLOOR);
    expect(found.replies.length + found.noReads.length, 'requests accounted for').toBe(found.requests);
  });

  it('finds no JavaScript or TypeScript file of the three folders that names an AIM API route, which this reader does not follow', () => {
    const named = [...pick(JS)].filter(([, src]) => src.includes('/api/v1')).map(([f]) => f);
    expect(named, `these files name /api/v1; extend the reader to their requests' replies: ${named.join(', ')}`).toEqual([]);
  });

  it('gives every listed gap a file, a line, a route, a field and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.line, g.route, g.field));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^(?:examples|scripts|tests)\//);
      expect(existsSync(join(REPO_ROOT, g.file)), g.file).toBe(true);
      expect(Number.isInteger(g.line) && g.line > 0).toBe(true);
      expect(g.route).toMatch(new RegExp(`^(?:${METHODS.join('|')}) /api/v1/`));
      expect(g.field.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('every field read from a reply is written by the route\'s handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(result, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) read that the handler does not write:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    expect(report, report.join('\n')).toEqual([]);
  });
});

describe('the reader on in-memory files', () => {
  const server = new Map([
    [
      'apps/backend/cmd/server/main.go',
      `package main

func main() {
	app := fiber.New()
	api := app.Group("/api/v1")
	auth := api.Group("/auth")
	auth.Post("/login", h.Auth.Login)
}
`,
    ],
  ]);
  const handlers = new Map([
    [
      'apps/backend/internal/interfaces/http/handlers/auth_handler.go',
      `package handlers

type AuthHandler struct{}

func (h *AuthHandler) Login(c fiber.Ctx) error {
	if bad {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "no"})
	}
	return c.JSON(fiber.Map{
		"accessToken": "t",
		"user": fiber.Map{
			"id":                  1,
			"forcePasswordChange": false,
		},
	})
}
`,
    ],
  ]);
  const table = routeTableFrom(server);
  const backend = backendRepliesFrom(handlers);

  it('reports a top-level read of a name the handler writes only below the top level, and one it never writes', () => {
    const py = pythonReads(
      new Map([
        [
          'examples/sample.py',
          `BASE = "http://localhost:8080/api/v1"

def go(s):
    resp = s.session.post(f"{BASE}/auth/login", json={})
    data = resp.json()
    tok = data.get("accessToken") or data.get("token")
    print(data["forcePasswordChange"])
    other = requests.get(f"{s.url}/{s.path}").json()["x"]
`,
        ],
      ]),
    );
    expect(py.requests).toBe(1);
    expect(py.replies[0].path).toBe('/api/v1/auth/login');
    expect(py.replies[0].reads.map((r) => r.field).sort()).toEqual(['accessToken', 'forcePasswordChange', 'token']);
    expect(py.leftOut).toHaveLength(1);
    const result = compare(py, table.routes, backend);
    expect(result.compared[0].handlers).toBe('h.Auth.Login');
    expect(result.compared[0].missing.map((r) => `${r.line} ${r.field}`)).toEqual(['7 forcePasswordChange']);
    expect(checkGaps(result, []).unlisted).toEqual(['examples/sample.py:7 POST /api/v1/auth/login field forcePasswordChange (h.Auth.Login)']);
    expect(checkGaps(result, [{ file: 'examples/sample.py', line: 7, route: 'POST /api/v1/auth/login', field: 'forcePasswordChange', reason: 'r' }]).unlisted).toEqual([]);
    expect(checkGaps(result, [{ file: 'examples/sample.py', line: 9, route: 'POST /api/v1/auth/login', field: 'gone', reason: 'r' }]).stale).toHaveLength(1);
  });

  it('compares a jq key with the top level and a grep of the raw reply with every depth', () => {
    const sh = shellReads(
      new Map([
        [
          'scripts/sample.sh',
          `#!/usr/bin/env bash
API="http://localhost:8080/api/v1"
OUT=$(curl -s -X POST "$API/auth/login" -d '{}')
echo "$OUT" | jq -r '.user.id'
echo "$OUT" | jq -r '.refreshToken'
status="$(aim_backend_post_json /api/v1/auth/login "$dir/in.json" "$dir/out.json")" \\
  || fail "no answer"
grep -q '"forcePasswordChange"' "$dir/out.json"
aim_backend_json_string t missingName "$dir/out.json"
`,
        ],
      ]),
    );
    expect(sh.requests).toBe(2);
    expect(sh.replies.map((r) => r.reads.map((x) => `${x.field}${x.anyDepth ? '*' : ''}`))).toEqual([['user', 'refreshToken'], ['forcePasswordChange*', 'missingName*']]);
    const result = compare(sh, table.routes, backend);
    expect(result.cannotTell).toEqual([]);
    expect(result.compared.flatMap((c) => c.missing.map((r) => `${r.line} ${r.field}`))).toEqual(['5 refreshToken', '9 missingName']);
  });
});
