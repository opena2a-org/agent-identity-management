import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';
import ts from 'typescript';
/**
 * Every JSON field the web app's own requests send is one the backend's
 * handler for that route reads.
 *
 * tests/web-app-query-parameters.test.ts holds this for the query. A request
 * body has the same fault: a form that sends a field the handler never reads
 * is dropped with no error. Source is read only; nothing is built or run.
 *
 * THE WEB APP'S FIELDS. The tracked source under apps/web (the same files as
 * the routes and query tests) is read with the TypeScript parser. A request is
 * a call whose second argument is an options object with a `body` that holds
 * JSON.stringify(x), and whose first argument is a text holding a path under
 * /api/v1 (or a variable of the function holding one). The field names are
 * the keys of x where x is an object literal (spreads and conditionals
 * followed), a name of a literal in the function, or a parameter or variable
 * whose type is a plain object type or interface of the same file.
 *
 * THE BACKEND'S FIELDS. The handler registered for the route is found as in
 * the query test. The names it reads are the json names of the struct the body
 * is parsed into (c.Bind().JSON, c.Bind().Body, c.BodyParser, or a call that
 * takes c.Body() and &v; the struct is declared in the handler or the
 * backend; embedded structs are followed), or the literal keys read from a
 * parsed map. A helper handed the context is followed. Names match as
 * encoding/json matches them, ignoring case.
 *
 * NOT JUDGED. A request whose body, route or handler cannot be read this way
 * is counted and printed with its file and the reason; the test asserts that
 * the judged requests number at least JUDGED_FLOOR.
 *
 * KNOWN_GAPS lists the mismatches found today, one per file, route and field.
 * An unlisted mismatch fails, and so does a listed one that no longer is one.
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


// --- The routes the web app requests ---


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

/** A string expression as one text, each part that is not written out standing as HOLE; null when it holds no string. */
function flatten(node: ts.Expression, used: Set<ts.Node>): string | null {
  used.add(node);
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  if (ts.isTemplateExpression(node)) return node.head.text + node.templateSpans.map((s) => HOLE + s.literal.text).join('');
  if (ts.isParenthesizedExpression(node)) return flatten(node.expression, used);
  if (isPlus(node)) {
    const left = flatten(node.left, used);
    const right = flatten(node.right, used);
    if (left === null && right === null) return null;
    return (left ?? HOLE) + (right ?? HOLE);
  }
  return null;
}

/** Folders and files of apps/web that are not the web app's own running source. */
const LEFT_OUT = [
  /(^|\/)(node_modules|\.next|out|build|dist|coverage|tests?|__tests__|scripts)\//,
  /\.(test|spec)\.[cm]?[jt]sx?$/,
  /\.d\.ts$/,
  /(^|\/)(vitest|playwright)\.(config|setup)\.[cm]?[jt]s$/,
];

/** The web app's tracked source files this test reads, relative to the repository's root. */
function webFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'apps/web'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => /\.[cm]?[jt]sx?$/.test(p))
    .filter((p) => !LEFT_OUT.some((re) => re.test(p.slice('apps/web/'.length))))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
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


// --- The JSON fields the web app sends ---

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

/** The names the members of a type declared in this file write; throws CannotRead where it is not plain. */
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
    for (const st of sf.statements) {
      if (ts.isInterfaceDeclaration(st) && st.name.text === name) {
        const inherited = (st.heritageClauses ?? []).flatMap((h) =>
          h.types.flatMap((t) => (ts.isIdentifier(t.expression) && !t.typeArguments ? typeFields(ts.factory.createTypeReferenceNode(t.expression.text), sf, seen) : fail(`${name} extends a type that is not plain`))),
        );
        return [...inherited, ...membersOf(st.members)];
      }
      if (ts.isTypeAliasDeclaration(st) && st.name.text === name && !st.typeParameters) return typeFields(st.type, sf, seen);
    }
    return fail(`the type ${name} is not declared in the file`);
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

/** The JSON bodies one source file of the web app sends to the AIM API. */
function webBodies(file: string, source: string): { sent: SentBody[]; unjudged: Unjudged[] } {
  const kind = /\.tsx$/.test(file) ? ts.ScriptKind.TSX : /\.jsx$/.test(file) ? ts.ScriptKind.JSX : /\.(m|c)?js$/.test(file) ? ts.ScriptKind.JS : ts.ScriptKind.TS;
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, kind);
  const sent: SentBody[] = [];
  const unjudged: Unjudged[] = [];
  const lineOf = (n: ts.Node) => sf.getLineAndCharacterOfPosition(n.getStart(sf)).line + 1;

  /** The text a request address expression holds: written out, or a variable of the function that is. */
  const addressText = (e: ts.Expression): string | null => {
    const direct = flatten(e, new Set());
    if (direct !== null) return direct;
    if (!ts.isIdentifier(e)) return null;
    for (const scope of scopesOf(e)) {
      let text: string | null = null;
      const find = (n: ts.Node) => {
        if (text !== null) return;
        if (ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) && n.name.text === e.text && n.initializer) text = flatten(n.initializer, new Set());
        else ts.forEachChild(n, find);
      };
      ts.forEachChild(scope, find);
      if (text !== null) return text;
    }
    return null;
  };

  const visit = (node: ts.Node) => {
    if (ts.isObjectLiteralExpression(node)) {
      for (const prop of node.properties) {
        let value: ts.Expression | null = null;
        if (ts.isPropertyAssignment(prop) && propName(prop.name) === 'body') value = prop.initializer;
        if (ts.isShorthandPropertyAssignment(prop) && prop.name.text === 'body') value = prop.name;
        if (!value) continue;
        let calls = stringifyCalls(value);
        if (calls.length === 0 && ts.isIdentifier(value)) {
          // `const body = JSON.stringify(...)` handed on by name.
          for (const scope of scopesOf(value)) {
            const find = (n: ts.Node) => {
              if (ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) && n.name.text === 'body' && n.initializer) calls = calls.concat(stringifyCalls(n.initializer));
              else ts.forEachChild(n, find);
            };
            ts.forEachChild(scope, find);
            if (calls.length > 0) break;
          }
        }
        if (calls.length === 0) continue;
        const line = lineOf(prop);
        // The request call this options object belongs to: climb through spreads and conditionals to the options literal.
        let call: ts.CallExpression | null = null;
        let at: ts.Node = node;
        for (let p: ts.Node | undefined = node.parent; p && !isFunctionLike(p); p = p.parent) {
          if (ts.isCallExpression(p)) {
            if (p.arguments[1] === at) call = p;
            break;
          }
          at = p;
        }
        if (!call) {
          unjudged.push({ file, line, why: 'the options holding the body are not handed straight to a request call' });
          continue;
        }
        const optionsObject = call.arguments[1];
        const text = addressText(call.arguments[0]);
        if (text === null || !text.includes('/api/v1')) {
          unjudged.push({ file, line, why: 'the request address is not a path the reader can see' });
          continue;
        }
        const paths = pathsIn(text);
        if (paths.length !== 1) {
          unjudged.push({ file, line, why: `the request address holds ${paths.length} API paths` });
          continue;
        }
        const method = (ts.isObjectLiteralExpression(optionsObject) ? methodProperty(optionsObject) : null) ?? paths[0].method;
        if (!method) {
          unjudged.push({ file, line, why: `the method of the request to ${paths[0].path} is not shown` });
          continue;
        }
        if (calls.length !== 1 || !calls[0].arguments[0]) {
          unjudged.push({ file, line, why: `${method} ${paths[0].path}: the body is not one JSON.stringify of a value` });
          continue;
        }
        const arg = calls[0].arguments[0];
        try {
          const fields = [...new Set(fieldsOf(arg, sf))];
          sent.push({ file, line: lineOf(arg), method, path: paths[0].path, fields });
        } catch (e) {
          if (!(e instanceof CannotRead)) throw e;
          unjudged.push({ file, line, why: `${method} ${paths[0].path}: ${e.message}` });
        }
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return { sent, unjudged };
}

// --- The JSON fields the backend's handlers read ---

const CTX_TYPE = /^\*?fiber\.Ctx$/;
const GO_NAME = '[A-Za-z_]\\w*';

/** What a handler reads of the body: the field names, or why that cannot be said. */
type BodyReads = { fields: Set<string> } | { why: string };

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
    /** Indexes of this function's parameters the body is read into. */
    intoParams: Set<number>;
  }
  const memo = new Map<GoFunc, Found>();
  const reads = (f: GoFunc, stack: Set<GoFunc>): Found => {
    const known = memo.get(f);
    if (known) return known;
    const out: Found = { fields: new Set(), reads: 0, why: [], intoParams: new Set() };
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
        if (target) take(target[1]);
        else if (!/\blen\(/.test(stmt)) {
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
      return { fields: r.fields };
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
    const read = new Set(reads.flatMap((r) => ('fields' in r ? [...r.fields].map(lower) : [])));
    judged.push({ sent, unread: sent.fields.filter((f) => !read.has(lower(f))) });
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

/** The fewest requests the reader must judge; set from what it finds today. */
const JUDGED_FLOOR = 48;

/** Fields the web app sends today that the handler of the route does not read. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'apps/web/lib/api.ts',
    line: 1245,
    route: 'POST /api/v1/public/register',
    field: 'provider',
    reason: 'the registration form sends provider, but the public registration handler reads no such field',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 2614,
    route: 'POST /api/v1/mcp-servers/:param/manual-attest',
    field: 'connectionLatencyMs',
    reason: 'ManualAttestMCP reads notes, capabilitiesVerified, connectionTested and healthCheckPassed; the latency is dropped',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 2614,
    route: 'POST /api/v1/mcp-servers/:param/manual-attest',
    field: 'confirmedCapabilities',
    reason: 'ManualAttestMCP reads capabilitiesVerified, not confirmedCapabilities, so the confirmed capabilities are dropped',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 3506,
    route: 'POST /api/v1/admin/alerts/:param/resolve',
    field: 'resolutionNotes',
    reason: 'the alert resolve handler reads resolution, not resolutionNotes, so the notes are dropped',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 3818,
    route: 'POST /api/v1/a2a/tasks',
    field: 'state',
    reason: 'the task create handler reads no state field',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 3895,
    route: 'POST /api/v1/a2a/consent',
    field: 'expiresAt',
    reason: 'the consent grant handler reads no expiresAt field, so the expiry the page sends is dropped',
  },
];

describe('JSON body fields the web app sends are ones the backend reads', () => {
  const table = readRouteTable();
  const files = webFiles();
  const webRead = files.map((f) => webBodies(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const bodies = webRead.flatMap((r) => r.sent);
  const earlier = webRead.flatMap((r) => r.unjudged);
  const backend = backendBodiesFrom(new Map(backendFiles().map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const result = judge(bodies, earlier, table.routes, backend);

  it('judges a number of requests above the floor, and prints those it could not judge', () => {
    console.log(`${files.length} web app files read; ${result.judged.length} requests with a JSON body judged, ${result.unjudged.length} could not be judged statically`);
    for (const u of result.unjudged) console.log(`  not judged: ${u.file}:${u.line} ${u.why}`);
    for (const j of result.judged) for (const f of j.unread) console.log(`  GAP ${j.sent.file}:${j.sent.line} ${routeOf(j.sent)} ${f}`);
    expect(files).toContain('apps/web/lib/api.ts');
    expect(backend.contextFunctions).toBeGreaterThan(0);
    expect(result.judged.length).toBeGreaterThanOrEqual(JUDGED_FLOOR);
  });

  it('every field a request sends is read by its handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(result, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) sent that the handler does not read:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap a file, a line, a route, a field and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route, g.field));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^apps\/web\//);
      expect(g.line).toBeGreaterThan(0);
      expect(g.route).toMatch(new RegExp(`^(?:${METHODS.join('|')}) /api/v1/`));
      expect(g.field.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reports a made-up field the handler does not read', () => {
    const made: SentBody[] = [{ file: 'apps/web/lib/x.ts', line: 3, method: 'POST', path: '/api/v1/public/login', fields: ['email', 'no_such_field_for_this_test'] }];
    const r = judge(made, [], table.routes, backend);
    expect(r.judged).toHaveLength(1);
    expect(r.judged[0].unread).toEqual(['no_such_field_for_this_test']);
  });
});
