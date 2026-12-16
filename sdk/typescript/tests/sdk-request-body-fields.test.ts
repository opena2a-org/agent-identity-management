import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, readdirSync, statSync } from 'fs';
import { join } from 'path';
import ts from 'typescript';
/**
 * Every JSON field the Python and TypeScript SDKs' requests send is one the
 * backend's handler for that route reads.
 *
 * tests/web-request-body-fields.test.ts holds this for the web app. The SDKs
 * call the same API, and a body field an SDK sends that no handler reads is
 * dropped without a word, so the call looks as if it worked.
 * tests/sdk-api-routes-registered.test.ts checks only the routes the SDKs
 * request; this checks their bodies. Source is read as text only; no server,
 * network or SDK is started. The Java SDK (sdk/java) is left out of this test
 * to keep it to one sitting.
 *
 * THE SDKS' FIELDS. The tracked .py files under sdk/python and .ts files under
 * sdk/typescript/src, leaving out tests, examples, generated and vendored
 * folders, as the routes test does.
 *
 * Python, read as text: a call to _make_request(method, endpoint, data), to
 * request(method, url, json=) on requests/httpx/a session, or to
 * post/put/patch/delete(url, json=) on one; data=json.dumps(x) is read as x. The address is a string, an
 * f-string (each replacement field one path parameter), a `+` of them, a name
 * assigned one in the function, or an upper-case module constant. The fields
 * are the keys of a dict literal (with ** spreads), of dict(k=...), or of a
 * name assigned one in the function, with the keys it is given later by
 * name["k"] = ..., update() and setdefault().
 *
 * TypeScript, read with the TypeScript parser: a call whose first argument is
 * a written method and whose third is the body (request, requestAsAgent,
 * host.request), a post/put/patch/delete(path, body) method call, or a call
 * whose second argument is an options object with `body: JSON.stringify(x)`.
 * The address is a written path, template or `+`, with the file's string
 * constants, the exported ones of other files and the function's variables
 * followed. The fields are read as in the web app's test; a type named for the
 * body may be declared in another file of the SDK.
 *
 * THE BACKEND'S FIELDS. Read as in the web app's test (copied here: the tests
 * share no code), with two additions: the SDK-API routes mounted from
 * sdkAPIRouteTable carry the handler their row names, through the
 * sdkAPIHandlers value main.go builds; and a body parsed by
 * utils.UnmarshalFlexibleJSON reads a snake_case key as its camelCase form,
 * as that function does (the Python SDK writes snake_case keys).
 *
 * NOT JUDGED. A request whose body, route or handler cannot be read this way
 * is counted and printed with its file and the reason, not guessed at; the
 * test asserts a floor on the judged requests of each SDK (JUDGED_FLOOR).
 *
 * KNOWN_GAPS lists the mismatches found today, one per SDK file, route and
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

/** The name of a property, when it is written plainly. */
function propName(name: ts.PropertyName): string | null {
  return ts.isIdentifier(name) || ts.isStringLiteral(name) ? name.text : null;
}

/** The string a `method` property of an object literal holds, upper-cased, or null. */
function methodProperty(obj: ts.ObjectLiteralExpression): string | null {
  for (const p of obj.properties) {
    if (ts.isPropertyAssignment(p) && propName(p.name) === 'method') {
      const v = p.initializer;
      if (ts.isStringLiteral(v) || ts.isNoSubstitutionTemplateLiteral(v)) return v.text.toUpperCase();
    }
  }
  return null;
}

const isPlus = (n: ts.Node): n is ts.BinaryExpression =>
  ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.PlusToken;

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
const isFunctionLike = (n: ts.Node) =>
  ts.isFunctionDeclaration(n) || ts.isMethodDeclaration(n) || ts.isArrowFunction(n) || ts.isFunctionExpression(n) || ts.isConstructorDeclaration(n);

class CannotRead extends Error {}

function fail(why: string): never {
  throw new CannotRead(why);
}

function membersOf(members: ts.NodeArray<ts.TypeElement>): string[] {
  return members.map((m) => {
    const name = ts.isPropertySignature(m) ? propName(m.name) : null;
    return name ?? fail('a member of the body type is not a plain property');
  });
}

/** The SDK's other files, where a type named for a body may be declared; set while the TypeScript SDK is read. */
let typeSources: readonly ts.SourceFile[] = [];

/** The names the members of a type declared in the SDK write; throws CannotRead where it is not plain. */
function typeFields(type: ts.TypeNode, sf: ts.SourceFile, seen: Set<string> = new Set()): string[] {
  if (ts.isParenthesizedTypeNode(type)) return typeFields(type.type, sf, seen);
  if (ts.isTypeLiteralNode(type)) return membersOf(type.members);
  if (ts.isIntersectionTypeNode(type) || ts.isUnionTypeNode(type)) {
    const parts = type.types.filter((t) => t.kind !== ts.SyntaxKind.UndefinedKeyword && !(ts.isLiteralTypeNode(t) && t.literal.kind === ts.SyntaxKind.NullKeyword));
    return parts.flatMap((t) => typeFields(t, sf, seen));
  }
  if (ts.isTypeReferenceNode(type) && ts.isIdentifier(type.typeName) && !type.typeArguments) {
    const name = type.typeName.text;
    if (seen.has(name)) return [];
    seen.add(name);
    const declares = (file: ts.SourceFile, exportedOnly: boolean) =>
      file.statements.filter(
        (st): st is ts.InterfaceDeclaration | ts.TypeAliasDeclaration =>
          (ts.isInterfaceDeclaration(st) || ts.isTypeAliasDeclaration(st)) &&
          st.name.text === name &&
          (!exportedOnly || (ts.getModifiers(st) ?? []).some((m) => m.kind === ts.SyntaxKind.ExportKeyword)),
      );
    // Declared in the file, or exported by exactly one other file of the SDK.
    let found = declares(sf, false).map((st) => ({ st, home: sf }));
    if (found.length === 0) found = typeSources.filter((o) => o !== sf).flatMap((o) => declares(o, true).map((st) => ({ st, home: o })));
    if (found.length > 1) return fail(`the type ${name} is declared more than once`);
    for (const { st, home } of found) {
      if (ts.isInterfaceDeclaration(st)) {
        const inherited = (st.heritageClauses ?? []).flatMap((h) =>
          h.types.flatMap((t) => (ts.isIdentifier(t.expression) && !t.typeArguments ? typeFields(ts.factory.createTypeReferenceNode(t.expression.text), home, seen) : fail(`${name} extends a type that is not plain`))),
        );
        return [...inherited, ...membersOf(st.members)];
      }
      if (!st.typeParameters) return typeFields(st.type, home, seen);
    }
    return fail(`the type ${name} is not declared in the SDK`);
  }
  return fail('the body type is not a plain object type');
}

/** The function-like or source-file nodes around a node, innermost first. */
function scopesOf(n: ts.Node): ts.Node[] {
  const out: ts.Node[] = [];
  for (let p = n.parent; p; p = p.parent) if (isFunctionLike(p) || ts.isSourceFile(p)) out.push(p);
  return out;
}

/** The names of an object-valued expression the file writes out; throws CannotRead where it cannot say. */
function fieldsOf(expr: ts.Expression, sf: ts.SourceFile, depth = 0): string[] {
  if (depth > 6) return fail('the body is built through too many names');
  if (ts.isParenthesizedExpression(expr) || ts.isAsExpression(expr) || ts.isNonNullExpression(expr) || ts.isSatisfiesExpression(expr)) return fieldsOf(expr.expression, sf, depth + 1);
  if (ts.isConditionalExpression(expr)) return [...fieldsOf(expr.whenTrue, sf, depth + 1), ...fieldsOf(expr.whenFalse, sf, depth + 1)];
  if (ts.isObjectLiteralExpression(expr)) {
    return expr.properties.flatMap((p) => {
      if (ts.isPropertyAssignment(p) || ts.isShorthandPropertyAssignment(p)) return [propName(p.name) ?? fail('a key of the body is computed')];
      if (ts.isSpreadAssignment(p)) return fieldsOf(p.expression, sf, depth + 1);
      return fail('the body holds a member that is not a plain key');
    });
  }
  if (ts.isIdentifier(expr)) {
    const name = expr.text;
    for (const scope of scopesOf(expr)) {
      const params = isFunctionLike(scope) ? (scope as ts.FunctionLikeDeclaration).parameters : [];
      const param = params.find((p) => ts.isIdentifier(p.name) && p.name.text === name);
      if (param) return param.type ? typeFields(param.type, sf) : fail(`${name} is a parameter with no type`);
      let decl: ts.VariableDeclaration | undefined;
      const find = (n: ts.Node) => {
        if (decl) return;
        if (ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) && n.name.text === name) decl = n;
        else if (!isFunctionLike(n)) ts.forEachChild(n, find);
      };
      ts.forEachChild(scope, find);
      if (decl) {
        const d: ts.VariableDeclaration = decl;
        const init = d.initializer;
        if (init && (ts.isObjectLiteralExpression(init) || ts.isConditionalExpression(init) || ts.isParenthesizedExpression(init))) {
          const extra: string[] = [];
          const assigned = (n: ts.Node) => {
            if (ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.EqualsToken && ts.isPropertyAccessExpression(n.left) && ts.isIdentifier(n.left.expression) && n.left.expression.text === name) extra.push(n.left.name.text);
            ts.forEachChild(n, assigned);
          };
          assigned(scope);
          return [...fieldsOf(init, sf, depth + 1), ...extra];
        }
        if (!init && d.type) return typeFields(d.type, sf);
        return fail(`${name} is built at run time`);
      }
    }
    return fail(`${name} is not declared where the reader can see it`);
  }
  return fail('the body is built at run time');
}

/** The JSON.stringify calls inside an expression. */
function stringifyCalls(n: ts.Node, out: ts.CallExpression[] = []): ts.CallExpression[] {
  if (ts.isCallExpression(n) && ts.isPropertyAccessExpression(n.expression) && ts.isIdentifier(n.expression.expression) && n.expression.expression.text === 'JSON' && n.expression.name.text === 'stringify') out.push(n);
  ts.forEachChild(n, (c) => void stringifyCalls(c, out));
  return out;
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

// --- The JSON bodies the TypeScript SDK sends ---

const lit = (e: ts.Expression | undefined): string | null =>
  e && (ts.isStringLiteral(e) || ts.isNoSubstitutionTemplateLiteral(e)) ? e.text : null;

const isNoBody = (e: ts.Expression | undefined) =>
  !e || e.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(e) && e.text === 'undefined');

/** The string constants each file of the TypeScript SDK declares at its top, and the exported ones every file sees. */
function tsConstants(files: ReadonlyMap<string, ts.SourceFile>) {
  const exported = new Map<string, string | null>();
  const local = new Map<string, Map<string, string>>();
  for (const [file, sf] of files) {
    const mine = new Map<string, string>();
    for (const st of sf.statements) {
      if (!ts.isVariableStatement(st) || !(st.declarationList.flags & ts.NodeFlags.Const)) continue;
      const isExport = (ts.getModifiers(st) ?? []).some((m) => m.kind === ts.SyntaxKind.ExportKeyword);
      for (const d of st.declarationList.declarations) {
        const v = ts.isIdentifier(d.name) ? lit(d.initializer) : null;
        if (v === null || !ts.isIdentifier(d.name)) continue;
        mine.set(d.name.text, v);
        // A name two files export with different values is not followed.
        if (isExport) exported.set(d.name.text, exported.has(d.name.text) && exported.get(d.name.text) !== v ? null : v);
      }
    }
    local.set(file, mine);
  }
  return { exported, local };
}

/** The TypeScript SDK's JSON bodies to the AIM API, from its files' source keyed by path. */
function tsSdkBodies(sources: ReadonlyMap<string, string>): { sent: SentBody[]; unjudged: Unjudged[] } {
  const files = new Map([...sources].map(([f, src]) => [f, ts.createSourceFile(f, src, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS)]));
  const consts = tsConstants(files);
  const sent: SentBody[] = [];
  const unjudged: Unjudged[] = [];
  typeSources = [...files.values()];
  try {
    for (const [file, sf] of files) {
      const lineOf = (n: ts.Node) => sf.getLineAndCharacterOfPosition(n.getStart(sf)).line + 1;
      const mine = consts.local.get(file)!;

      /** The text an address expression holds, each part not written out standing as HOLE; null where none is a string. */
      const textOf = (e: ts.Expression, depth = 0): string | null => {
        if (depth > 6) return null;
        const v = lit(e);
        if (v !== null) return v;
        if (ts.isParenthesizedExpression(e) || ts.isAsExpression(e) || ts.isNonNullExpression(e)) return textOf(e.expression, depth + 1);
        if (ts.isTemplateExpression(e)) return e.head.text + e.templateSpans.map((s) => (textOf(s.expression, depth + 1) ?? HOLE) + s.literal.text).join('');
        if (isPlus(e)) {
          const l = textOf(e.left, depth + 1);
          const r = textOf(e.right, depth + 1);
          return l === null && r === null ? null : (l ?? HOLE) + (r ?? HOLE);
        }
        if (ts.isIdentifier(e)) {
          if (mine.has(e.text)) return mine.get(e.text)!;
          for (const scope of scopesOf(e)) {
            if (ts.isSourceFile(scope)) break;
            let init: ts.Expression | null = null;
            const find = (n: ts.Node) => {
              if (init) return;
              if (ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) && n.name.text === e.text && n.initializer) init = n.initializer;
              else if (!isFunctionLike(n)) ts.forEachChild(n, find);
            };
            ts.forEachChild(scope, find);
            if (init) return textOf(init, depth + 1);
          }
          return consts.exported.get(e.text) ?? null;
        }
        return null;
      };

      const take = (at: ts.Node, method: string | null, address: ts.Expression, given: ts.Expression) => {
        const line = lineOf(at);
        // A body handed on already serialised: JSON.stringify(x) is read as x.
        const serialised = stringifyCalls(given);
        const body = serialised.length === 1 && serialised[0] === given && serialised[0].arguments[0] ? serialised[0].arguments[0] : given;
        const text = textOf(address);
        if (text === null || !text.includes('/api/v1')) {
          unjudged.push({ file, line, why: 'the request address is not an AIM API path the reader can see (a request helper is read at its callers)' });
          return;
        }
        const paths = pathsIn(text);
        if (paths.length !== 1) {
          unjudged.push({ file, line, why: `the request address holds ${paths.length} API paths` });
          return;
        }
        const verb = method ?? paths[0].method;
        if (!verb) {
          unjudged.push({ file, line, why: `the method of the request to ${paths[0].path} is not shown` });
          return;
        }
        try {
          sent.push({ file, line: lineOf(body), method: verb, path: paths[0].path, fields: [...new Set(fieldsOf(body, sf))] });
        } catch (e) {
          if (!(e instanceof CannotRead)) throw e;
          unjudged.push({ file, line, why: `${verb} ${paths[0].path}: ${e.message}` });
        }
      };

      const visit = (node: ts.Node) => {
        if (ts.isCallExpression(node)) {
          const a = node.arguments;
          const name = ts.isPropertyAccessExpression(node.expression) ? node.expression.name.text : null;
          const verb = lit(a[0])?.toUpperCase() ?? '';
          if (a.length >= 3 && (METHODS as readonly string[]).includes(verb) && !isNoBody(a[2])) {
            // request(method, path, body, ...)
            take(node, verb, a[1], a[2]);
          } else if (name && ['post', 'put', 'patch', 'delete'].includes(name) && a.length >= 2 && !isNoBody(a[1]) && !ts.isFunctionLike(a[1])) {
            // this.post(path, body)
            const text = textOf(a[0]);
            if (text !== null && text.includes('/api/v1')) take(node, name.toUpperCase(), a[0], a[1]);
          } else if (a.length >= 2 && ts.isObjectLiteralExpression(a[1])) {
            // fetch(url, { method, body: JSON.stringify(x) })
            const options = a[1];
            for (const p of options.properties) {
              if (!ts.isPropertyAssignment(p) || propName(p.name) !== 'body') continue;
              const calls = stringifyCalls(p.initializer);
              if (calls.length === 0) continue;
              if (calls.length !== 1 || !calls[0].arguments[0]) {
                unjudged.push({ file, line: lineOf(p), why: 'the body is not one JSON.stringify of a value' });
                continue;
              }
              take(p, methodProperty(options), a[0], calls[0].arguments[0]);
            }
          }
        }
        ts.forEachChild(node, visit);
      };
      visit(sf);
    }
  } finally {
    typeSources = [];
  }
  return { sent, unjudged };
}

// --- The JSON bodies the Python SDK sends ---

interface PyString {
  start: number;
  end: number;
  /** The string's value; an f-string's or format string's replacement fields stand as HOLE. */
  value: string;
}

interface PyFile {
  file: string;
  src: string;
  /** The source with comments blanked and the inside of every string blanked to spaces (newlines kept). */
  code: string;
  strings: Map<number, PyString>;
  lines: { start: number; indent: number; blank: boolean }[];
}

function pyDecode(raw: string, prefix: string): string {
  const p = prefix.toLowerCase();
  let out = raw;
  if (p.includes('f')) out = out.replace(/\{\{|\}\}|\{[^{}]*\}/g, (m) => (m === '{{' ? '{' : m === '}}' ? '}' : HOLE));
  if (!p.includes('r')) out = out.replace(/\\(.)/g, '$1');
  return out;
}

function pyScan(file: string, src: string): PyFile {
  const code = src.split('');
  const strings = new Map<number, PyString>();
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '#') {
      while (i < src.length && src[i] !== '\n') code[i++] = ' ';
      continue;
    }
    let prefix = '';
    let q = i;
    if (/[A-Za-z_]/.test(c) && (i === 0 || !/\w/.test(src[i - 1]))) {
      const word = src.slice(i).match(/^\w+/)![0];
      if (/^[rRbBuUfF]{1,2}$/.test(word) && /["']/.test(src[i + word.length] ?? '')) {
        prefix = word;
        q = i + word.length;
      } else {
        i += word.length;
        continue;
      }
    } else if (c !== '"' && c !== "'") {
      i++;
      continue;
    }
    const quote = src.startsWith(src[q].repeat(3), q) ? src[q].repeat(3) : src[q];
    let j = q + quote.length;
    while (j < src.length && !src.startsWith(quote, j)) {
      if (quote.length === 1 && src[j] === '\n') break;
      j += src[j] === '\\' ? 2 : 1;
    }
    const end = Math.min(src.length, j + quote.length);
    for (let k = q + quote.length; k < j && k < src.length; k++) if (src[k] !== '\n') code[k] = ' ';
    strings.set(i, { start: i, end, value: pyDecode(src.slice(q + quote.length, j), prefix) });
    i = end;
  }
  const text = code.join('');
  const lines: PyFile['lines'] = [];
  let start = 0;
  for (const l of text.split('\n')) {
    lines.push({ start, indent: l.length - l.trimStart().length, blank: l.trim() === '' });
    start += l.length + 1;
  }
  return { file, src, code: text, strings, lines };
}

interface PyFunc {
  name: string;
  params: string[];
  /** The function's text range, from its def to its last line. */
  start: number;
  end: number;
}

function pyLineIndex(f: PyFile, at: number): number {
  let lo = 0;
  let hi = f.lines.length - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (f.lines[mid].start <= at) lo = mid;
    else hi = mid - 1;
  }
  return lo;
}

/** The functions around an offset, innermost first. */
function pyFunctionsAround(f: PyFile, at: number): PyFunc[] {
  const out: PyFunc[] = [];
  let line = pyLineIndex(f, at);
  let indent = f.lines[line].indent;
  for (let k = line; k >= 0 && indent > 0; k--) {
    const l = f.lines[k];
    if (l.blank || l.indent >= indent) continue;
    // A line with less indent opens the block the offset is in; continuation lines of a bracket are skipped by their content.
    const rest = f.code.slice(l.start + l.indent);
    const def = rest.match(/^(?:async\s+)?def\s+(\w+)\s*\(/);
    if (!/^[A-Za-z_@]/.test(rest)) continue;
    indent = l.indent;
    if (!def) continue;
    const open = l.start + l.indent + def[0].length - 1;
    const close = closeOf(f.code, open);
    const params = splitTop(f.code.slice(open + 1, close - 1))
      .map((p) => p.replace(/^\*+/, '').split(/[:=]/)[0].trim())
      .filter((p) => /^\w+$/.test(p));
    let endLine = k + 1;
    while (endLine < f.lines.length && (f.lines[endLine].blank || f.lines[endLine].indent > l.indent || f.lines[endLine].start < close)) endLine++;
    const end = endLine < f.lines.length ? f.lines[endLine].start : f.code.length;
    out.push({ name: def[1], params, start: l.start, end });
  }
  return out;
}

/** The end of the logical statement that starts at `from`: the first newline outside brackets. */
function pyStatementEnd(code: string, from: number): number {
  let depth = 0;
  for (let i = from; i < code.length; i++) {
    const c = code[i];
    if ('([{'.includes(c)) depth++;
    else if (')]}'.includes(c)) depth--;
    else if (c === '\n' && depth <= 0 && code[i - 1] !== '\\') return i;
  }
  return code.length;
}

interface PyArg {
  /** The keyword, or null for a positional argument. */
  kw: string | null;
  start: number;
  end: number;
}

/** The arguments of the call whose `(` is at `open`, as ranges of the source. */
function pyArgs(code: string, open: number): PyArg[] {
  const close = closeOf(code, open) - 1;
  const out: PyArg[] = [];
  let depth = 0;
  let s = open + 1;
  const push = (e: number) => {
    const piece = code.slice(s, e);
    if (piece.trim() === '') return;
    const lead = piece.length - piece.trimStart().length;
    const kw = piece.trimStart().match(/^(\w+)\s*=(?!=)\s*/);
    const start = s + lead + (kw ? kw[0].length : 0);
    out.push({ kw: kw ? kw[1] : null, start, end: s + piece.trimEnd().length });
  };
  for (let i = open + 1; i < close; i++) {
    const c = code[i];
    if ('([{'.includes(c)) depth++;
    else if (')]}'.includes(c)) depth--;
    else if (c === ',' && depth === 0) {
      push(i);
      s = i + 1;
    }
  }
  push(close);
  return out;
}

/** Splits a range of code on a top-level separator. */
function pySplitRange(code: string, start: number, end: number, sep: RegExp): [number, number][] {
  const out: [number, number][] = [];
  let depth = 0;
  let s = start;
  for (let i = start; i < end; i++) {
    const c = code[i];
    if ('([{'.includes(c)) depth++;
    else if (')]}'.includes(c)) depth--;
    else if (depth === 0) {
      const m = code.slice(i, end).match(sep);
      if (m && m.index === 0) {
        out.push([s, i]);
        i += m[0].length - 1;
        s = i + 1;
      }
    }
  }
  out.push([s, end]);
  return out.map(([a, b]) => trimRange(code, a, b));
}

function trimRange(code: string, a: number, b: number): [number, number] {
  while (a < b && /\s|\\/.test(code[a])) a++;
  while (b > a && /\s|\\/.test(code[b - 1])) b--;
  return [a, b];
}

/** Whether the range is one bracketed group from its first character to its last. */
function wholeGroup(code: string, a: number, b: number, open: string): boolean {
  return code[a] === open && closeOf(code, a) === b;
}

/** The string constants of a Python module: upper-case names assigned a string at the top level. */
function pyModuleConstants(f: PyFile): Map<string, string> {
  const out = new Map<string, string>();
  for (const m of f.code.matchAll(/^([A-Z][A-Z0-9_]*)\s*(?::[^=\n]+)?=(?!=)[ \t]*/gm)) {
    const at = m.index! + m[0].length;
    const v = pyText(f, at, pyStatementEnd(f.code, at), () => null);
    if (v !== null && !v.includes(HOLE)) out.set(m[1], v);
  }
  return out;
}

/** The value of a Python string expression: literals, f-strings, `+` and names the lookup knows; others stand as HOLE. */
function pyText(f: PyFile, a: number, b: number, lookup: (name: string, at: number) => string | null): string | null {
  [a, b] = trimRange(f.code, a, b);
  if (wholeGroup(f.code, a, b, '(')) return pyText(f, a + 1, b - 1, lookup);
  let any = false;
  let out = '';
  for (const [s, e] of pySplitRange(f.code, a, b, /^\+/)) {
    // Adjacent literals, optionally followed by .format(...) or .rstrip(...).
    let k = s;
    let value = '';
    let strs = 0;
    while (k < e && f.strings.has(k)) {
      const str = f.strings.get(k)!;
      value += str.value;
      strs++;
      k = trimRange(f.code, str.end, e)[0];
    }
    if (strs > 0) {
      const rest = f.code.slice(k, e);
      if (rest === '') out += value;
      else if (/^\.format\(/.test(rest)) out += value.replace(/\{[^{}]*\}/g, HOLE);
      else out += HOLE;
      any = true;
      continue;
    }
    const name = f.code.slice(s, e);
    const v = /^\w+$/.test(name) ? lookup(name, s) : null;
    if (v !== null) any = true;
    out += v ?? HOLE;
  }
  return any ? out : null;
}

/** The ranges of the values assigned to a name in a function, before `before` when given. */
function pyAssignments(f: PyFile, fn: PyFunc, name: string, before?: number): [number, number][] {
  const out: [number, number][] = [];
  const body = f.code.slice(fn.start, fn.end);
  for (const m of body.matchAll(new RegExp(String.raw`(?:^|\n)[ \t]*${name}[ \t]*(?::[^=\n]+)?=(?!=)[ \t]*`, 'g'))) {
    const at = fn.start + m.index! + m[0].length;
    if (before !== undefined && at > before) continue;
    // A keyword argument (name=value inside a call's brackets) is not an assignment.
    let depth = 0;
    for (let i = fn.start; i < at; i++) {
      if ('([{'.includes(f.code[i])) depth++;
      else if (')]}'.includes(f.code[i])) depth--;
    }
    if (depth > 0) continue;
    out.push([at, pyStatementEnd(f.code, at)]);
  }
  return out;
}

/** The top-level key names of a Python body expression; throws CannotRead where they are not written out. */
function pyFields(f: PyFile, a: number, b: number, fns: readonly PyFunc[], depth = 0): string[] {
  if (depth > 6) return fail('the body is built through too many names');
  [a, b] = trimRange(f.code, a, b);
  const code = f.code;
  if (wholeGroup(code, a, b, '(')) return pyFields(f, a + 1, b - 1, fns, depth + 1);
  const cond = pySplitRange(code, a, b, /^\s(?:if|else)\s/);
  if (cond.length === 3) return [...pyFields(f, cond[0][0], cond[0][1], fns, depth + 1), ...pyFields(f, cond[2][0], cond[2][1], fns, depth + 1)];
  if (wholeGroup(code, a, b, '{')) {
    const items = pySplitRange(code, a + 1, b - 1, /^,/).filter(([s, e]) => e > s);
    if (items.some(([s, e]) => /\sfor\s/.test(code.slice(s, e)) && pySplitRange(code, s, e, /^\sfor\s/).length > 1)) return fail('the body is a comprehension');
    return items.flatMap(([s, e]) => {
      if (code.startsWith('**', s)) return pyFields(f, s + 2, e, fns, depth + 1);
      const parts = pySplitRange(code, s, e, /^:/);
      const key = f.strings.get(parts[0][0]);
      if (parts.length < 2 || !key || trimRange(code, key.end, parts[0][1])[0] !== parts[0][1] || key.value.includes(HOLE)) return fail('a key of the body is not a written string');
      return [key.value];
    });
  }
  const dictCall = code.slice(a, b).match(/^dict\s*\(/);
  if (dictCall && closeOf(code, a + dictCall[0].length - 1) === b) {
    return pyArgs(code, a + dictCall[0].length - 1).flatMap((arg) =>
      arg.kw ? [arg.kw] : code.startsWith('**', arg.start) ? pyFields(f, arg.start + 2, arg.end, fns, depth + 1) : fail('dict() is given a positional argument'),
    );
  }
  const name = code.slice(a, b);
  if (/^[A-Za-z_]\w*$/.test(name)) {
    for (const fn of fns) {
      if (fn.params.includes(name)) return fail(`${name} is a parameter of ${fn.name}()`);
      const assigned = pyAssignments(f, fn, name);
      if (assigned.length === 0) continue;
      const fields = assigned.flatMap(([s, e]) => pyFields(f, s, e, fns, depth + 1));
      const body = code.slice(fn.start, fn.end);
      // Keys set one by one, and update() calls.
      for (const m of body.matchAll(new RegExp(String.raw`\b${name}\s*\[`, 'g'))) {
        const at = fn.start + m.index! + m[0].length;
        const [s] = trimRange(code, at, fn.end);
        const key = f.strings.get(s);
        const close = closeOf(code, at - 1);
        if (!/^\s*=(?!=)/.test(code.slice(close))) continue;
        if (!key || key.value.includes(HOLE)) return fail(`a key set on ${name} is not a written string`);
        fields.push(key.value);
      }
      for (const m of body.matchAll(new RegExp(String.raw`\b${name}\.(update|setdefault)\(`, 'g'))) {
        const open = fn.start + m.index! + m[0].length - 1;
        const args = pyArgs(code, open);
        if (m[1] === 'setdefault') {
          const key = args[0] && f.strings.get(args[0].start);
          if (!key) return fail(`a key set on ${name} is not a written string`);
          fields.push(key.value);
        } else {
          for (const arg of args) fields.push(...(arg.kw ? [arg.kw] : pyFields(f, arg.start, arg.end, fns, depth + 1)));
        }
      }
      return fields;
    }
    return fail(`${name} is not assigned in the function`);
  }
  return fail('the body is built at run time');
}

/** The Python SDK's JSON bodies to the AIM API, from its files' source keyed by path. */
function pySdkBodies(sources: ReadonlyMap<string, string>): { sent: SentBody[]; unjudged: Unjudged[] } {
  const files = [...sources].map(([file, src]) => pyScan(file, src));
  const moduleConsts = new Map(files.map((f) => [f.file, pyModuleConstants(f)]));
  // A constant another module declares, where only one does.
  const shared = new Map<string, string | null>();
  for (const m of moduleConsts.values()) for (const [k, v] of m) shared.set(k, shared.has(k) && shared.get(k) !== v ? null : v);
  const sent: SentBody[] = [];
  const unjudged: Unjudged[] = [];
  const call = /(?<![\w.])((?:\w+\.)*)(\w+)\s*\(/g;
  for (const f of files) {
    const lineOf = (at: number) => pyLineIndex(f, at) + 1;
    for (const m of f.code.matchAll(call)) {
      const name = m[2];
      const open = m.index! + m[0].length - 1;
      if (/^\s*(?:async\s+)?def\s*$/.test(f.code.slice(f.code.lastIndexOf('\n', m.index!) + 1, m.index!))) continue;
      const args = pyArgs(f.code, open);
      const kw = (k: string) => args.find((x) => x.kw === k);
      const pos = (i: number) => args.filter((x) => x.kw === null)[i];
      let method: PyArg | string | undefined;
      let address: PyArg | undefined;
      let body: PyArg | undefined;
      /** The value inside data=json.dumps(value): a JSON body serialised at the call. */
      const dumped = (arg: PyArg | undefined): PyArg | undefined => {
        const d = arg ? f.code.slice(arg.start, arg.end).match(/^json\.dumps\s*\(/) : null;
        if (!arg || !d || closeOf(f.code, arg.start + d[0].length - 1) !== arg.end) return undefined;
        return pyArgs(f.code, arg.start + d[0].length - 1).find((x) => x.kw === null);
      };
      if (name === '_make_request') {
        method = kw('method') ?? pos(0);
        address = kw('endpoint') ?? pos(1);
        body = kw('data') ?? pos(2);
      } else if (name === 'request' && /(?:^|\.)(?:requests|httpx|_?session|_?client)\.$/i.test(m[1])) {
        method = kw('method') ?? pos(0);
        address = kw('url') ?? pos(1);
        body = kw('json') ?? dumped(kw('data'));
      } else if (['post', 'put', 'patch', 'delete'].includes(name) && m[1] !== '' && m[1] !== 'self.') {
        method = name.toUpperCase();
        address = kw('url') ?? pos(0);
        body = kw('json') ?? dumped(kw('data'));
      } else continue;
      if (!body || f.code.slice(body.start, body.end) === 'None') continue;
      const line = lineOf(m.index!);
      const fns = pyFunctionsAround(f, m.index!);
      const lookup = (n: string, at: number): string | null => {
        for (const fn of fns) {
          if (fn.params.includes(n)) return null;
          const assigned = pyAssignments(f, fn, n, at);
          if (assigned.length > 0) {
            const [s, e] = assigned[assigned.length - 1];
            return pyText(f, s, e, lookup);
          }
        }
        return moduleConsts.get(f.file)!.get(n) ?? shared.get(n) ?? null;
      };
      const text = address ? pyText(f, address.start, address.end, lookup) : null;
      if (text === null || !text.includes('/api/v1')) {
        unjudged.push({ file: f.file, line, why: 'the request address is not an AIM API path the reader can see (a request helper is read at its callers)' });
        continue;
      }
      const paths = pathsIn(text);
      if (paths.length !== 1) {
        unjudged.push({ file: f.file, line, why: `the request address holds ${paths.length} API paths` });
        continue;
      }
      const verb = typeof method === 'string' ? method : method ? f.strings.get(method.start)?.value.toUpperCase() : undefined;
      if (!verb || !(METHODS as readonly string[]).includes(verb) || (typeof method !== 'string' && f.strings.get(method!.start)!.end !== method!.end)) {
        unjudged.push({ file: f.file, line, why: `the method of the request to ${paths[0].path} is not a written string` });
        continue;
      }
      try {
        sent.push({ file: f.file, line: lineOf(body.start), method: verb, path: paths[0].path, fields: [...new Set(pyFields(f, body.start, body.end, fns))] });
      } catch (e) {
        if (!(e instanceof CannotRead)) throw e;
        unjudged.push({ file: f.file, line, why: `${verb} ${paths[0].path}: ${e.message}` });
      }
    }
  }
  return { sent, unjudged };
}

// --- The SDKs' files ---

const SKIPPED_FOLDERS = /^(?:tests?|__tests__|examples?|generated|gen|vendor|vendored|third_party|node_modules|venv|\.venv|env|dist|build|target|__pycache__|site-packages|.*\.egg-info)$/i;
const SKIPPED_FILES = /(?:\.test\.ts|\.spec\.ts|\.d\.ts|^test_.*\.py|_test\.py|^conftest\.py)$/;

/** The SDK's tracked source files under a folder, relative to the repository's root, tests and examples left out. */
function sdkFiles(dirRel: string, ext: string): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', dirRel], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.endsWith(ext))
    .filter((p) => {
      const parts = p.slice(dirRel.length + 1).split('/');
      return !parts.slice(0, -1).some((d) => SKIPPED_FOLDERS.test(d)) && !SKIPPED_FILES.test(parts[parts.length - 1]);
    })
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

const readAll = (files: string[]) => new Map(files.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')]));

/** The fewest request bodies the reader must judge in each SDK; set a little under what it finds today. */
const JUDGED_FLOOR = { python: 40, typescript: 20 } as const;

/** Fields an SDK sends today that the handler of the route does not read. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'sdk/python/aim_sdk/a2a.py',
    line: 1041,
    route: 'POST /api/v1/a2a/security/check',
    field: 'requestSignature',
    reason: 'check_security sends the request signature, but CheckSecurity reads only requestingAgentId, targetAgentId and skillId',
  },
  {
    file: 'sdk/python/aim_sdk/a2a.py',
    line: 1041,
    route: 'POST /api/v1/a2a/security/check',
    field: 'requestNonce',
    reason: 'check_security sends the request nonce, but CheckSecurity reads only requestingAgentId, targetAgentId and skillId',
  },
  {
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    line: 100,
    route: 'POST /api/v1/sdk-api/agents/:param/mcp-servers',
    field: 'public_key',
    reason: 'CreateMCPServer binds CreateMCPServerRequest with c.Bind().JSON, whose name is publicKey, so the snake_case key is dropped',
  },
  {
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    line: 100,
    route: 'POST /api/v1/sdk-api/agents/:param/mcp-servers',
    field: 'verification_url',
    reason: 'CreateMCPServer binds CreateMCPServerRequest with c.Bind().JSON, whose name is verificationUrl, so the snake_case key is dropped',
  },
  {
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    line: 420,
    route: 'POST /api/v1/sdk-api/agents/:param/mcp-connections',
    field: 'mcp_server_id',
    reason: 'RecordMCPConnection binds its request with c.Bind().JSON, whose name is mcpServerId, so the snake_case key is dropped',
  },
  {
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    line: 420,
    route: 'POST /api/v1/sdk-api/agents/:param/mcp-connections',
    field: 'tool_name',
    reason: 'RecordMCPConnection binds its request with c.Bind().JSON, whose name is toolName, so the snake_case key is dropped',
  },
  {
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    line: 420,
    route: 'POST /api/v1/sdk-api/agents/:param/mcp-connections',
    field: 'mcp_url',
    reason: 'RecordMCPConnection binds its request with c.Bind().JSON, whose name is mcpUrl, so the snake_case key is dropped',
  },
  {
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    line: 420,
    route: 'POST /api/v1/sdk-api/agents/:param/mcp-connections',
    field: 'mcp_name',
    reason: 'RecordMCPConnection binds its request with c.Bind().JSON, whose name is mcpName, so the snake_case key is dropped',
  },
  {
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    line: 420,
    route: 'POST /api/v1/sdk-api/agents/:param/mcp-connections',
    field: 'connection_type',
    reason: 'RecordMCPConnection binds its request with c.Bind().JSON, whose name is connectionType, so the snake_case key is dropped',
  },
];

describe('JSON body fields the Python and TypeScript SDKs send are ones the backend reads', () => {
  const table = readRouteTable();
  const backend = backendBodiesFrom(readAll(backendFiles()));
  const pyFiles = sdkFiles('sdk/python', '.py');
  const tsFiles = sdkFiles('sdk/typescript/src', '.ts');
  const py = pySdkBodies(readAll(pyFiles));
  const tsr = tsSdkBodies(readAll(tsFiles));
  const pyResult = judge(py.sent, py.unjudged, table.routes, backend);
  const tsResult = judge(tsr.sent, tsr.unjudged, table.routes, backend);
  const result: Judgement = { judged: [...pyResult.judged, ...tsResult.judged], unjudged: [...pyResult.unjudged, ...tsResult.unjudged] };

  it('judges a number of request bodies above the floor in each SDK, and prints those it could not judge', () => {
    for (const [name, files, r] of [['Python', pyFiles, pyResult], ['TypeScript', tsFiles, tsResult]] as const) {
      console.log(`${name} SDK: ${files.length} files read; ${r.judged.length} requests with a JSON body judged, ${r.unjudged.length} could not be judged statically`);
      for (const u of r.unjudged) console.log(`  not judged: ${u.file}:${u.line} ${u.why}`);
      for (const j of r.judged) for (const f of j.unread) console.log(`  GAP ${j.sent.file}:${j.sent.line} ${routeOf(j.sent)} ${f}`);
    }
    expect(pyFiles).toContain('sdk/python/aim_sdk/client.py');
    expect(tsFiles).toContain('sdk/typescript/src/client/AIMClient.ts');
    expect(table.routes.some((r) => r.path.startsWith('/api/v1/sdk-api/') && r.handler)).toBe(true);
    expect(backend.contextFunctions).toBeGreaterThan(0);
    expect(pyResult.judged.length).toBeGreaterThanOrEqual(JUDGED_FLOOR.python);
    expect(tsResult.judged.length).toBeGreaterThanOrEqual(JUDGED_FLOOR.typescript);
  });

  it('every field an SDK request sends is read by its handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(result, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) sent that the handler does not read:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap an SDK file, a line, a route, a field and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route, g.field));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^sdk\/(?:python\/.*\.py|typescript\/src\/.*\.ts)$/);
      expect(g.line).toBeGreaterThan(0);
      expect(g.route).toMatch(new RegExp(`^(?:${METHODS.join('|')}) /api/v1/`));
      expect(g.field.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reports a field an in-file sample sends that the sample handler does not read, in both SDKs', () => {
    const server = routeTableFrom(
      new Map([
        [
          'apps/backend/cmd/server/main.go',
          'package main\n\nfunc main() {\n\tapp := fiber.New()\n\tv1 := app.Group("/api/v1")\n\tv1.Post("/widgets/:id/paint", h.Widget.Paint)\n}\n',
        ],
      ]),
    );
    const handlers = backendBodiesFrom(
      new Map([
        [
          'apps/backend/internal/interfaces/http/handlers/widget_handler.go',
          'package handlers\n\ntype PaintRequest struct {\n\tColour string `json:"colour"`\n\tCoats  int    `json:"coats,omitempty"`\n}\n\nfunc (h *WidgetHandler) Paint(c fiber.Ctx) error {\n\tvar req PaintRequest\n\tif err := c.Bind().JSON(&req); err != nil {\n\t\treturn err\n\t}\n\treturn nil\n}\n',
        ],
      ]),
    );
    const pySample = pySdkBodies(
      new Map([
        [
          'sdk/python/aim_sdk/sample.py',
          [
            'class Sample:',
            '    def paint(self, widget_id):',
            '        payload = {"colour": "red", "coats": 2}',
            '        payload["finish"] = "gloss"  # sent, but the handler reads no finish',
            '        return self._make_request(',
            '            method="POST",',
            '            endpoint=f"/api/v1/widgets/{widget_id}/paint",',
            '            data=payload,',
            '        )',
            '',
            '    def built(self, widget_id, extra):',
            '        return self._make_request("POST", f"/api/v1/widgets/{widget_id}/paint", extra)',
            '',
          ].join('\n'),
        ],
      ]),
    );
    const tsSample = tsSdkBodies(
      new Map([
        [
          'sdk/typescript/src/sample.ts',
          [
            "const BASE = '/api/v1/widgets';",
            'export class Sample {',
            '  paint(id: string) {',
            "    return this.request('POST', `${BASE}/${id}/paint`, { colour: 'red', finish: 'gloss' });",
            '  }',
            '  built(id: string, extra: Record<string, unknown>) {',
            "    return this.post(`${BASE}/${id}/paint`, extra);",
            '  }',
            '  private request(m: string, p: string, b: unknown) { return [m, p, b]; }',
            '  private post(p: string, b: unknown) { return [p, b]; }',
            '}',
          ].join('\n'),
        ],
      ]),
    );
    for (const sample of [pySample, tsSample]) {
      const r = judge(sample.sent, sample.unjudged, server.routes, handlers);
      expect(r.judged).toHaveLength(1);
      expect(routeOf(r.judged[0].sent)).toBe('POST /api/v1/widgets/:param/paint');
      expect(r.judged[0].unread).toEqual(['finish']);
      // The body built from a parameter is counted as not judged, not guessed at.
      expect(r.unjudged).toHaveLength(1);
      expect(r.unjudged[0].why).toMatch(/parameter|not a plain object type/);
      const { unlisted } = checkGaps(r, []);
      expect(unlisted).toHaveLength(1);
      expect(unlisted[0]).toMatch(/POST \/api\/v1\/widgets\/:param\/paint field finish$/);
      // Listed, the gap passes; a listing for a field the handler reads is stale.
      const file = r.judged[0].sent.file;
      const listed = checkGaps(r, [
        { file, line: 1, route: 'POST /api/v1/widgets/:param/paint', field: 'finish', reason: 'sample' },
        { file, line: 1, route: 'POST /api/v1/widgets/:param/paint', field: 'colour', reason: 'sample' },
      ]);
      expect(listed.unlisted).toEqual([]);
      expect(listed.stale).toEqual([`${file} POST /api/v1/widgets/:param/paint field colour (now read by the handler)`]);
    }
  });
});
