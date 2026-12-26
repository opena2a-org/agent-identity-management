import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, readdirSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every JSON field the Java SDK reads out of a reply is one the backend's
 * handler for that route writes.
 *
 * tests/java-sdk-body-fields.test.ts holds the request half; this holds the
 * reply half. A field the SDK reads that the server never writes gives a Java
 * user a silent null or default. The parsing helpers are copied from that
 * test because the tests share no code. Source is read as text only; no Java,
 * Maven, server or network is needed.
 *
 * THE SDK'S READS. For each call of a get/post/put/patch/delete helper or
 * `new Request.Builder().url(...)` chain whose address holds /api/v1, the
 * reply String is followed through the method (and same-file methods it is
 * passed to): `readValue(reply, X.class)` reads the fields of class X (its
 * @JsonProperty names, or the field names; @JsonIgnore and READ_ONLY ones
 * are not read), and `readTree(reply)` or a Map the reply is read into reads
 * the literal keys of its get/path/getOrDefault/at calls. A presence test
 * alone (has, containsKey) is not a read. Only top-level keys are compared;
 * nested keys are not.
 *
 * THE BACKEND'S WRITES. The handler the route table names; the keys of every
 * success (no Status, or a 2xx one) `c.JSON(x)`: a fiber.Map or map literal's
 * keys, or the json tags of the struct x is (a literal, a variable, or the
 * first result of the function it is assigned from).
 *
 * Counts. A request whose reply is discarded, handed on whole or read by no
 * named field is 'no field read'. A request whose reply handling or whose
 * handler's reply the reader cannot resolve is 'cannot tell': not a gap and
 * not fine. The rest are compared. KNOWN_GAPS lists the gaps found today, one
 * per Java file, route and field; an unlisted gap fails, and so does a listed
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

// --- The JSON fields the Java SDK reads out of replies ---

/** A field the SDK reads: where, and what it is read from. */
interface FieldRead {
  /** The Java file the read is written in, relative to the repository's root. */
  file: string;
  line: number;
  field: string;
}

/** A request whose reply reads the reader could list. */
interface ReadReply {
  file: string;
  line: number;
  method: string;
  path: string;
  reads: FieldRead[];
}

/** A request the reader found and could not take further, with the reason. */
interface Unread {
  file: string;
  line: number;
  why: string;
}

interface JavaReplies {
  /** Requests whose reply is read by field. */
  replies: ReadReply[];
  /** Requests whose reply the SDK hands on whole, or reads no named field of. */
  noReads: Unread[];
  /** Requests whose reply handling the reader could not follow. */
  unread: Unread[];
  requests: number;
}

const HELPERS: Record<string, string> = { get: 'GET', getVerificationSigned: 'GET', delete: 'DELETE', post: 'POST', postWithSignature: 'POST', put: 'PUT', patch: 'PATCH' };
/** Reads of a field's value; a presence test (has, containsKey) alone is not one. */
const NODE_READS = 'get|path|getOrDefault|at|findValue|findPath';

function loadJava(sources: ReadonlyMap<string, string>): JavaFile[] {
  return [...sources].map(([file, src]) => {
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
}

/** Where the scope a declaration at `from` lives in ends: the `}` that closes the block it is in. */
function scopeEnd(f: JavaFile, from: number): number {
  let depth = 0;
  for (let i = from; i < f.code.length; i++) {
    if (f.code[i] === '{') depth++;
    else if (f.code[i] === '}' && --depth < 0) return i;
  }
  return f.code.length;
}

/** What a reply is read into at its use, as the reader follows it. */
type Kind = 'string' | 'node';

function javaReplyReader(files: JavaFile[]) {
  const classes = new Map<string, { f: JavaFile; open: number; head: string }[]>();
  for (const f of files) {
    for (const m of f.text.matchAll(/\b(?:class|record|interface|enum)\s+(\w+)[^{;]*\{/g)) {
      const open = m.index! + m[0].length - 1;
      classes.set(m[1], [...(classes.get(m[1]) ?? []), { f, open, head: f.text.slice(Math.max(0, m.index! - 300), m.index! + m[0].length) }]);
    }
  }

  /** The names a class of the SDK reads from a JSON object, each with the line of its field. */
  const classReads = (type: string): FieldRead[] => {
    const simple = type.replace(/<.*$/, '').split('.').pop()!;
    const defs = classes.get(simple) ?? [];
    if (defs.length !== 1) return fail(`the type ${type} is not one class of the SDK`);
    const { f, open, head } = defs[0];
    if (/\brecord\s+\w+/.test(head.slice(-120)) && !/\bclass\b/.test(head.slice(-120))) return fail(`${simple} is a record`);
    const inner = f.text.slice(open + 1, closeOf(f.text, open) - 1);
    const own = inner.split('');
    for (let i = 0; i < inner.length; i++) {
      if (inner[i] === '{') {
        const stop = closeOf(inner, i);
        for (let k = i + 1; k < stop - 1; k++) if (inner[k] !== '\n') own[k] = ' ';
        i = stop - 1;
      }
    }
    const top = own.join('');
    if (/@JsonNaming|@JsonAnySetter|@JsonDeserialize|@JsonUnwrapped|@JsonTypeInfo|@JsonSetter/.test(head + top) || /@JsonCreator(?!\(\s*mode\s*=\s*JsonCreator\.Mode\.DELEGATING)/.test(top)) return fail(`the class ${simple} is read with a custom binding`);
    const reads: FieldRead[] = [];
    const field = /((?:@\w+(?:\([^)]*\))?\s*)*)(?:private|protected|public)\s+(?!static)(?:(?:final|transient|volatile)\s+)*[\w.<>,?[\] ]+?\s+(\w+)\s*(?:=[^;]*)?;/g;
    for (const m of top.matchAll(field)) {
      const notes = inner.slice(m.index!, m.index! + m[1].length);
      if (/@JsonIgnore\b(?!Properties)/.test(notes) || /READ_ONLY/.test(notes)) continue;
      if (/\btransient\b/.test(m[0])) continue;
      const named = notes.match(/@JsonProperty\(\s*(?:value\s*=\s*)?"([^"]+)"/);
      const at = open + 1 + m.index! + m[1].length;
      reads.push({ file: f.file, line: lineAt(f.text, at), field: named ? named[1] : m[2] });
    }
    return reads.length > 0 ? reads : fail(`the class ${simple} has no fields`);
  };

  /** Reads on a JsonNode or Map variable between `from` and the end of its scope. */
  const nodeReads = (f: JavaFile, name: string, from: number, depth: number, why: string[]): FieldRead[] => {
    const out: FieldRead[] = [];
    const end = scopeEnd(f, from);
    let stop = end;
    const redo = new RegExp(String.raw`(?<![\w.])${name}\s*=(?!=)`).exec(f.code.slice(from, end));
    if (redo) stop = from + redo.index;
    const code = f.code.slice(from, stop);
    const seg = f.text.slice(from, stop);
    for (const m of code.matchAll(new RegExp(String.raw`(?<![\w.])${name}\s*\.\s*(?:${NODE_READS})\s*\(`, 'g'))) {
      const key = seg.slice(m.index! + m[0].length).match(/^\s*"((?:[^"\\]|\\.)*)"/);
      if (!key) {
        why.push(`${name} is read with a key that is computed`);
        continue;
      }
      const first = m[0].includes('at') && /\.\s*at\s*\(/.test(m[0]) ? key[1].replace(/^\//, '').split('/')[0] : key[1];
      out.push({ file: f.file, line: lineAt(f.text, from + m.index!), field: first });
    }
    out.push(...handedOn(f, name, from, stop, 'node', depth, why));
    return out;
  };

  /** What a variable's use as an argument gives: reads in a same-file method it is passed to, or a class it is bound to. */
  const handedOn = (f: JavaFile, name: string, from: number, stop: number, kind: Kind, depth: number, why: string[]): FieldRead[] => {
    const out: FieldRead[] = [];
    const code = f.code.slice(from, stop);
    for (const m of code.matchAll(/(?<![\w])((?:\w+\s*\.\s*)*)(\w+)\s*\(/g)) {
      const open = from + m.index! + m[0].length - 1;
      const args = callArgs(f.text, open);
      const at = args.findIndex((a) => a.trim() === name);
      if (at < 0) continue;
      const recv = m[1].replace(/\s+/g, '');
      const callee = m[2];
      if (/^(?:logger|log|LOGGER|System\.out|System\.err)\.$/.test(recv) || (recv === '' && ['String', 'valueOf', 'requireNonNull'].includes(callee))) continue;
      if (/(?:objectMapper|mapper)\.$/.test(recv) || recv === '') {
        if (recv !== '' && /^(readValue|convertValue|treeToValue)$/.test(callee)) {
          const target = (args[1] ?? '').match(/^([\w.]+)\.class$/);
          if (target) {
            try {
              out.push(...classReads(target[1]));
            } catch (e) {
              if (!(e instanceof CannotRead)) throw e;
              why.push(e.message);
            }
          } else if (/^new\s+TypeReference<\s*(?:Map|HashMap|LinkedHashMap|List|JsonNode)/.test(args[1] ?? '')) {
            const assigned = f.code.slice(0, open).match(/(\w+)\s*=\s*[\w.]*\.\s*\w+\s*$/);
            if (assigned && /Map/.test(f.code.slice(0, open).split('\n').pop() ?? '') && !/List/.test(args[1])) out.push(...nodeReads(f, assigned[1], statementEnd(f.text, open), depth + 1, why));
          } else why.push(`${callee}(${name}, ${args[1] ?? ''}) is bound to a type the reader cannot list`);
          continue;
        }
        if (recv !== '' && callee === 'readTree') {
          const assigned = f.code.slice(0, from + m.index!).match(/(\w+)\s*=\s*$/);
          const after = statementEnd(f.text, open);
          if (assigned) out.push(...nodeReads(f, assigned[1], after, depth + 1, why));
          else {
            const chain = f.text.slice(closeOf(f.text, open)).match(new RegExp(String.raw`^\s*\.\s*(?:${NODE_READS})\s*\(\s*"([^"]+)"`));
            if (chain) out.push({ file: f.file, line: lineAt(f.text, open), field: chain[1] });
            else why.push('readTree(...) is not kept in a variable');
          }
          continue;
        }
        if (recv === '' && depth < 4) {
          const targets = f.methods.filter((t) => t.name === callee && t.params.length === args.length);
          if (targets.length === 1) {
            const p = targets[0].params[at];
            const pKind: Kind | null = /^String$/.test(p.type) ? 'string' : /^(?:JsonNode|ObjectNode|Map\b.*)$/.test(p.type) ? 'node' : null;
            if (pKind === 'string') out.push(...stringReads(f, p.name, targets[0].open, targets[0].end, depth + 1, why));
            else if (pKind === 'node') out.push(...nodeReads(f, p.name, targets[0].open, depth + 1, why));
            else why.push(`${callee}() takes the reply as ${p.type}`);
            continue;
          }
        }
      }
      if (kind === 'string' && /^(?:String|Objects|StringUtils)$/.test(recv.replace(/\.$/, ''))) continue;
      why.push(`the reply is passed to ${recv}${callee}()`);
    }
    return out;
  };

  /** Reads of a String variable holding a reply, between `from` and the end of its scope (or `to`). */
  const stringReads = (f: JavaFile, name: string, from: number, to: number, depth: number, why: string[]): FieldRead[] => {
    let stop = Math.min(to, scopeEnd(f, from));
    const redo = new RegExp(String.raw`(?<![\w.])${name}\s*=(?!=)`).exec(f.code.slice(from, stop));
    if (redo) stop = from + redo.index;
    return handedOn(f, name, from, stop, 'string', depth, why);
  };

  /** The request's reply sink: the variable it is held in and the offset to read from, or a reason. */
  const sink = (f: JavaFile, at: number, callEnd: number): { reads: () => FieldRead[]; why: string[] } | string => {
    const method = methodAt(f, at);
    if (!method) return 'the request is not in a method';
    const stmtStart = Math.max(f.code.lastIndexOf(';', at), f.code.lastIndexOf('{', at), f.code.lastIndexOf('}', at)) + 1;
    const prefix = f.code.slice(stmtStart, at).trim();
    const why: string[] = [];
    if (prefix === '') return { why, reads: () => [] };
    const held = prefix.match(/(?:^|\s)(\w+)\s*=$/);
    if (held && !/\breadValue\($|\breadTree\($/.test(prefix)) {
      const from = statementEnd(f.text, callEnd);
      return { why, reads: () => stringReads(f, held[1], from, method.end, 0, why) };
    }
    const inline = prefix.match(/(?:(\w+)\s*=\s*|\breturn\s+)?[\w.]+\.(readValue|readTree)\($/);
    if (inline) {
      return {
        why,
        reads: () => {
          const rest = f.text.slice(callEnd, statementEnd(f.text, callEnd));
          const arg = rest.match(/^\s*,\s*([\s\S]*)\)\s*;?$/)?.[1].trim() ?? '';
          const var_ = inline[1];
          if (inline[2] === 'readTree') {
            if (var_) return nodeReads(f, var_, statementEnd(f.text, callEnd), 0, why);
            const chain = rest.match(new RegExp(String.raw`^\)\s*\.\s*(?:${NODE_READS})\s*\(\s*"([^"]+)"`));
            return chain ? [{ file: f.file, line: lineAt(f.text, at), field: chain[1] }] : [];
          }
          const cls = arg.match(/^([\w.]+)\.class$/);
          if (cls) return classReads(cls[1]);
          if (/^new\s+TypeReference<\s*Map/.test(arg) && var_) return nodeReads(f, var_, statementEnd(f.text, callEnd), 0, why);
          return [];
        },
      };
    }
    return 'the reply is not kept in a variable the reader can follow';
  };

  return { classReads, sink, stringReads };
}

/** The Java SDK's requests to the AIM API and the fields it reads from each reply, from its files' source keyed by path. */
function javaReplyReads(sources: ReadonlyMap<string, string>): JavaReplies {
  const files = loadJava(sources);
  const reader = javaReplyReader(files);
  const out: JavaReplies = { replies: [], noReads: [], unread: [], requests: 0 };

  for (const f of files) {
    const take = (at: number, verb: string, address: string, resolveSink: () => ReturnType<typeof reader.sink>) => {
      const line = lineAt(f.text, at);
      const text = javaText(f, address, at);
      if (!text.includes('/api/v1')) return false;
      out.requests++;
      const paths = pathsIn(text);
      if (paths.length !== 1) {
        out.unread.push({ file: f.file, line, why: `the request address holds ${paths.length} API paths` });
        return true;
      }
      const request = { method: verb, path: paths[0].path };
      const s = resolveSink();
      if (typeof s === 'string') {
        out.unread.push({ file: f.file, line, why: `${routeOf(request)}: ${s}` });
        return true;
      }
      let reads: FieldRead[];
      try {
        reads = s.reads();
      } catch (e) {
        if (!(e instanceof CannotRead)) throw e;
        out.unread.push({ file: f.file, line, why: `${routeOf(request)}: ${e.message}` });
        return true;
      }
      if (s.why.length > 0) {
        out.unread.push({ file: f.file, line, why: `${routeOf(request)}: ${s.why[0]}` });
        return true;
      }
      if (reads.length === 0) out.noReads.push({ file: f.file, line, why: `${routeOf(request)}: the reply is discarded, handed on whole, or read by no named field` });
      else out.replies.push({ file: f.file, line, ...request, reads });
      return true;
    };

    // get(path), post(path, json), post(client, path, json), put, patch, delete: a helper of the SDK, not a call on an object.
    for (const m of f.code.matchAll(/(?<![\w.])(getVerificationSigned|postWithSignature|get|post|put|patch|delete)\s*\(/g)) {
      const open = m.index! + m[0].length - 1;
      const before = f.code.slice(0, m.index!).trimEnd();
      if (/[\w>\]]$/.test(before) && !/\breturn$/.test(before)) continue; // a declaration: String post(...)
      const args = callArgs(f.text, open);
      const address = args.find((a) => javaText(f, a, m.index!).includes('/api/v1'));
      if (address === undefined) continue;
      const callEnd = closeOf(f.text, open);
      take(m.index!, HELPERS[m[1]], address, () => reader.sink(f, m.index!, callEnd));
    }
    // new Request.Builder().url(address)....: the reply is read from response.body().string() after it.
    for (const m of f.code.matchAll(/\bnew\s+Request\.Builder\s*\(/g)) {
      const end = statementEnd(f.text, m.index!);
      const chain = f.text.slice(m.index!, end);
      const codeChain = f.code.slice(m.index!, end);
      const url = codeChain.match(/\.\s*url\s*\(/);
      if (!url) continue;
      const address = callArgs(f.text, m.index! + url.index! + url[0].length - 1)[0] ?? '';
      const verb = codeChain.match(/\.\s*(post|put|patch|delete)\s*\(/)?.[1]?.toUpperCase() ?? 'GET';
      void chain;
      take(m.index!, verb, address, () => {
        const method = methodAt(f, m.index!);
        if (!method) return 'the request is not in a method';
        const why: string[] = [];
        const after = f.code.slice(end, method.end);
        for (const b of after.matchAll(/(\w+)\s*=\s*(?:\w+\.body\(\)\s*!=\s*null\s*\?\s*)?\w+\.body\(\)\.string\(\)/g)) {
          if (/err/i.test(b[1])) continue;
          const from = end + b.index! + b[0].length;
          return { why, reads: () => reader.stringReads(f, b[1], from, method.end, 0, why) };
        }
        const inline = f.text.slice(end, method.end).match(/readTree\(\s*\w+\.body\(\)\.string\(\)\s*\)/);
        if (inline) return 'the reply is read straight from the response body';
        return 'the reply body is not read into a variable the reader can follow';
      });
    }
  }
  return out;
}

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

// --- Comparing ---

const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;
const keyOf = (file: string, route: string, field: string) => `${file}\0${route}\0${field}`;

interface Comparison {
  compared: { reply: ReadReply; missing: FieldRead[]; handlers: string }[];
  /** Requests whose reply keys or reads could not be resolved. */
  cannotTell: Unread[];
}

function compare(java: JavaReplies, routes: readonly Registration[], backend: ReturnType<typeof backendRepliesFrom>): Comparison {
  const compared: Comparison['compared'] = [];
  const cannotTell: Unread[] = [...java.unread];
  for (const reply of java.replies) {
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
    compared.push({ reply, missing: reply.reads.filter((r) => !keys.has(r.field)), handlers: [...new Set(matched.map((r) => r.handler ?? ''))].join(' + ') });
  }
  return { compared, cannotTell };
}

interface Gap {
  /** The Java file the field is read in, relative to the repository's root. */
  file: string;
  /** The line of the read when it was listed; the check goes by file, route and field. */
  line: number;
  /** Method and path as the SDK writes them; every path parameter is :param. */
  route: string;
  field: string;
  reason: string;
}

function checkGaps(result: Comparison, gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route, g.field)));
  const missing = new Map<string, string>();
  const read = new Set<string>();
  for (const c of result.compared) {
    for (const r of c.reply.reads) read.add(keyOf(r.file, routeOf(c.reply), r.field));
    for (const r of c.missing) missing.set(keyOf(r.file, routeOf(c.reply), r.field), `${r.file}:${r.line} ${routeOf(c.reply)} field ${r.field}`);
  }
  return {
    unlisted: [...missing].filter(([k]) => !listed.has(k)).map(([, v]) => v),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route, g.field)))
      .map((g) => `${g.file} ${g.route} field ${g.field}` + (read.has(keyOf(g.file, g.route, g.field)) ? ' (now written by the handler)' : ' (no longer read, or no longer compared)')),
  };
}

/** The fewest requests the reader must compare; set a little under what it finds today. */
const COMPARED_FLOOR = 25;

/** Fields the Java SDK reads today that the handler of the route does not write. */
const KNOWN_GAPS: readonly Gap[] = [
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 25, route: 'GET /api/v1/a2a/cards/:param', field: 'id', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 28, route: 'GET /api/v1/a2a/cards/:param', field: 'agentId', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 43, route: 'GET /api/v1/a2a/cards/:param', field: 'provider', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 46, route: 'GET /api/v1/a2a/cards/:param', field: 'capabilities', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 52, route: 'GET /api/v1/a2a/cards/:param', field: 'authentication', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 61, route: 'GET /api/v1/a2a/cards/:param', field: 'supportsAuthenticatedExtendedCard', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 64, route: 'GET /api/v1/a2a/cards/:param', field: 'aimAttestation', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 68, route: 'GET /api/v1/a2a/cards/:param', field: 'aimAttestationExpiresAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 71, route: 'GET /api/v1/a2a/cards/:param', field: 'publicKey', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 74, route: 'GET /api/v1/a2a/cards/:param', field: 'verified', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 77, route: 'GET /api/v1/a2a/cards/:param', field: 'createdAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 80, route: 'GET /api/v1/a2a/cards/:param', field: 'updatedAt', reason: 'h.A2A.GetAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 25, route: 'PUT /api/v1/a2a/cards/:param', field: 'id', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 31, route: 'PUT /api/v1/a2a/cards/:param', field: 'name', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 34, route: 'PUT /api/v1/a2a/cards/:param', field: 'description', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 37, route: 'PUT /api/v1/a2a/cards/:param', field: 'url', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 40, route: 'PUT /api/v1/a2a/cards/:param', field: 'version', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 43, route: 'PUT /api/v1/a2a/cards/:param', field: 'provider', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 46, route: 'PUT /api/v1/a2a/cards/:param', field: 'capabilities', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 52, route: 'PUT /api/v1/a2a/cards/:param', field: 'authentication', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 55, route: 'PUT /api/v1/a2a/cards/:param', field: 'defaultInputModes', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 58, route: 'PUT /api/v1/a2a/cards/:param', field: 'defaultOutputModes', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 61, route: 'PUT /api/v1/a2a/cards/:param', field: 'supportsAuthenticatedExtendedCard', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 64, route: 'PUT /api/v1/a2a/cards/:param', field: 'aimAttestation', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 68, route: 'PUT /api/v1/a2a/cards/:param', field: 'aimAttestationExpiresAt', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 71, route: 'PUT /api/v1/a2a/cards/:param', field: 'publicKey', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 74, route: 'PUT /api/v1/a2a/cards/:param', field: 'verified', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 77, route: 'PUT /api/v1/a2a/cards/:param', field: 'createdAt', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 80, route: 'PUT /api/v1/a2a/cards/:param', field: 'updatedAt', reason: 'h.A2A.UpdateAgentCard does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 25, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'id', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 31, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'name', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 34, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'description', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 37, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'url', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 40, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'version', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 43, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'provider', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 46, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'capabilities', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 49, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'skills', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 52, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'authentication', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 55, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'defaultInputModes', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 58, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'defaultOutputModes', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 61, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'supportsAuthenticatedExtendedCard', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 64, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'aimAttestation', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 68, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'aimAttestationExpiresAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 71, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'publicKey', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 74, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'verified', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 77, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'createdAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 80, route: 'POST /api/v1/a2a/cards/:param/attestation', field: 'updatedAt', reason: 'h.A2A.RefreshCardAttestation does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ARequestSignature.java', line: 30, route: 'POST /api/v1/a2a/sign', field: 'algorithm', reason: 'h.A2A.SignRequestAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ARequestSignature.java', line: 36, route: 'POST /api/v1/a2a/sign', field: 'publicKey', reason: 'h.A2A.SignRequestAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ARequestSignature.java', line: 39, route: 'POST /api/v1/a2a/sign', field: 'headers', reason: 'h.A2A.SignRequestAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 17, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'id', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 25, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'evaluatorAgentId', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 28, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'subjectAgentId', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 31, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'score', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 68, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'confidence', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 71, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'interactionCount', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 74, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'successfulInteractions', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 77, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'failedInteractions', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 80, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'lastInteractionAt', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 83, route: 'POST /api/v1/a2a/trust/:param/interaction', field: 'factors', reason: 'h.A2A.RecordInteraction does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 54, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'sourceAgentId', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 57, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'targetAgentId', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 60, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'trustLevel', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 63, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'trustScore', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 66, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'verified', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 69, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'verifiedAt', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 72, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'bidirectional', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 75, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'allowedCapabilities', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java', line: 78, route: 'GET /api/v1/a2a/agents/:param/peers/:param/trust', field: 'restrictions', reason: 'h.A2A.GetPeerTrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 17, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'id', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 25, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'evaluatorAgentId', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 28, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'subjectAgentId', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 31, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'score', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 68, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'confidence', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 71, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'interactionCount', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 74, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'successfulInteractions', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 77, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'failedInteractions', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 80, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'lastInteractionAt', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java', line: 83, route: 'POST /api/v1/a2a/agents/:param/trust-score/compute', field: 'factors', reason: 'h.A2A.ComputeA2ATrustScore does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 42, route: 'POST /api/v1/a2a/consent', field: 'status', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 54, route: 'POST /api/v1/a2a/consent', field: 'revocationReason', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 57, route: 'POST /api/v1/a2a/consent', field: 'retentionPeriod', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 60, route: 'POST /api/v1/a2a/consent', field: 'metadata', reason: 'h.A2A.RecordConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 18, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'id', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 21, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'userId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 24, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'grantorAgentId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 27, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'recipientAgentId', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 30, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'scope', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 33, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'purpose', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 36, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'dataTypes', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 39, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'consentMethod', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 42, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'status', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 45, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'grantedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 48, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'expiresAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 51, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'revokedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 54, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'revocationReason', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 57, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'retentionPeriod', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 60, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'metadata', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 63, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'createdAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AConsent.java', line: 66, route: 'POST /api/v1/a2a/consent/:param/revoke', field: 'updatedAt', reason: 'h.A2A.RevokeConsent does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java', line: 1027, route: 'POST /api/v1/a2a/discovery/route', field: 'agents', reason: 'h.A2A.RouteByIntentPost does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java', line: 24, route: 'POST /api/v1/a2a/security/check', field: 'enforcementMode', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java', line: 30, route: 'POST /api/v1/a2a/security/check', field: 'denialReason', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java', line: 33, route: 'POST /api/v1/a2a/security/check', field: 'targetAgentId', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java', line: 36, route: 'POST /api/v1/a2a/security/check', field: 'skillId', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java', line: 39, route: 'POST /api/v1/a2a/security/check', field: 'requesterTrustScore', reason: 'h.A2A.CheckSecurity does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java', line: 582, route: 'GET /api/v1/sdk-api/agents/:param', field: 'apiKey', reason: 'h.Agent.GetAgentByIdentifier does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java', line: 1029, route: 'POST /api/v1/auth/refresh', field: 'access_token', reason: 'h.AuthRefresh.RefreshToken does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 25, route: 'POST /api/v1/a2a/cards', field: 'id', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 31, route: 'POST /api/v1/a2a/cards', field: 'name', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 34, route: 'POST /api/v1/a2a/cards', field: 'description', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 37, route: 'POST /api/v1/a2a/cards', field: 'url', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 40, route: 'POST /api/v1/a2a/cards', field: 'version', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 43, route: 'POST /api/v1/a2a/cards', field: 'provider', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 46, route: 'POST /api/v1/a2a/cards', field: 'capabilities', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 52, route: 'POST /api/v1/a2a/cards', field: 'authentication', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 55, route: 'POST /api/v1/a2a/cards', field: 'defaultInputModes', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 58, route: 'POST /api/v1/a2a/cards', field: 'defaultOutputModes', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 61, route: 'POST /api/v1/a2a/cards', field: 'supportsAuthenticatedExtendedCard', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 64, route: 'POST /api/v1/a2a/cards', field: 'aimAttestation', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 68, route: 'POST /api/v1/a2a/cards', field: 'aimAttestationExpiresAt', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 71, route: 'POST /api/v1/a2a/cards', field: 'publicKey', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 74, route: 'POST /api/v1/a2a/cards', field: 'verified', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 77, route: 'POST /api/v1/a2a/cards', field: 'createdAt', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
  { file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AAgentCard.java', line: 80, route: 'POST /api/v1/a2a/cards', field: 'updatedAt', reason: 'h.A2A.RegisterAgentCardAlt does not write it in a success reply' },
];

describe('JSON reply fields the Java SDK reads are ones the backend writes', () => {
  const table = readRouteTable();
  const backend = backendRepliesFrom(readAll(backendFiles()));
  const files = javaFiles();
  const java = javaReplyReads(readAll(files));
  const result = compare(java, table.routes, backend);
  const gapCount = new Set(result.compared.flatMap((c) => c.missing.map((r) => keyOf(r.file, routeOf(c.reply), r.field)))).size;

  it('compares a number of requests above the floor, and states the counts', () => {
    console.log(`Java SDK: ${files.length} files read; ${java.requests} requests found; ${result.compared.length} compared, ${gapCount} gap(s), ${result.cannotTell.length} cannot tell, ${java.noReads.length} with no field read from the reply`);
    for (const u of result.cannotTell) console.log(`  cannot tell: ${u.file}:${u.line} ${u.why}`);
    for (const u of java.noReads) console.log(`  no field read: ${u.file}:${u.line} ${u.why}`);
    for (const c of result.compared) console.log(`  compared ${c.reply.file.split('/').pop()}:${c.reply.line} ${routeOf(c.reply)} reads [${c.reply.reads.map((r) => r.field).join(',')}]`);
    for (const c of result.compared) for (const r of c.missing) console.log(`  GAP ${r.file}:${r.line} ${routeOf(c.reply)} ${r.field} (${c.handlers})`);
    expect(files).toContain(`${JAVA_ROOT}/org/opena2a/aim/client/AIMClient.java`);
    expect(table.routes.some((r) => r.path.startsWith('/api/v1/sdk-api/') && r.handler)).toBe(true);
    expect(backend.contextFunctions).toBeGreaterThan(0);
    expect(result.compared.length + result.cannotTell.length + java.noReads.length).toBe(java.requests);
    expect(result.compared.length).toBeGreaterThanOrEqual(COMPARED_FLOOR);
  });

  it('every field a Java SDK reply read is written by its handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(result, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) read that the handler does not write:`, ...unlisted.map((u) => `  ${u}`));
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

  it('finds a read the handler does not write in an in-file sample, and counts what it cannot follow', () => {
    const java = javaReplyReads(
      new Map([
        [
          'sdk/java/src/main/java/Sample.java',
          `class Sample {
  private String get(String path) { return ""; }
  public void a() throws Exception {
    String response = get("/api/v1/sample/items/" + id);
    JsonNode n = objectMapper.readTree(response);
    String x = n.get("name").asText();
    String y = n.get("missing").asText();
  }
  public void b() throws Exception {
    String response = get("/api/v1/sample/other");
    helperUnknown(response);
  }
}`,
        ],
      ]),
    );
    const server = routeTableFrom(
      new Map([
        [
          'apps/backend/cmd/server/sample.go',
          `package main
func register() {
  app := fiber.New()
  g := app.Group("/api/v1/sample")
  g.Get("/items/:id", h.Sample.Item)
  g.Get("/other", h.Sample.Other)
}`,
        ],
      ]),
    );
    const handlers = backendRepliesFrom(
      new Map([
        [
          'apps/backend/internal/h.go',
          `package handlers
func (h *SampleHandler) Item(c fiber.Ctx) error {
  return c.JSON(fiber.Map{"name": "x", "id": 1})
}
func (h *SampleHandler) Other(c fiber.Ctx) error {
  return c.JSON(fiber.Map{"ok": true})
}`,
        ],
      ]),
    );
    const r = compare(java, server.routes, handlers);
    expect(r.compared.length).toBe(1);
    expect(r.compared[0].missing.map((m) => m.field)).toEqual(['missing']);
    expect(r.cannotTell.length).toBe(1);
  });
});
