import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative } from 'path';

/**
 * Every API route the code outside the apps and SDKs requests is one the
 * backend registers.
 *
 * The examples a user copies, and the scripts and end-to-end tests a
 * contributor runs, call the API directly. A route that was renamed or removed
 * leaves them answering 404. The SDKs' requests are held by
 * sdk-api-routes-registered.test.ts and the web app's by
 * web-app-api-routes-registered.test.ts; this holds the rest.
 *
 * Surface: the code files under examples/, docs/examples/, scripts/, tests/
 * and infrastructure/scripts/: Python, shell (and Makefiles), JavaScript,
 * TypeScript and Java. Markdown, data files (JSON, YAML, text, XML,
 * requirements inputs) and lock files are not code and are not read, nor are
 * node_modules, virtual environments and scripts/testdata. A file of any other
 * kind fails the test, so a new language is not passed over unread.
 *
 * A request is a string literal (a shell word, quoted or not, counts as one)
 * whose text, after a leading host or interpolation, begins with /api/, or
 * equals a non-API route the backend registers, such as /health. An
 * interpolated part (an f-string field, a template expression, a shell
 * variable, a command substitution) is one path segment of any value; a
 * file's constants (Python and JavaScript upper-case constants, shell
 * variables assigned one literal value) are put in place. Comments and
 * Python docstrings are not read. A query string is dropped.
 *
 * The method is the one the call shows: requests.post(...), session.get(...),
 * a call given a quoted verb or `method=`/`method:` ('POST'), or curl's -X,
 * --request, -I, -G and data options (a data option without -X is POST, a
 * bare curl is GET). A request whose call shows none is matched against any
 * method.
 *
 * Backend routes: read as text from the non-test .go files of
 * apps/backend/cmd/server, by the reading sdk-api-routes-registered.test.ts
 * uses (copied here: the tests share no code), a parameter segment matching
 * any one segment.
 *
 * KNOWN_GAPS lists the requests the backend does not register. An unlisted
 * gap fails, and so does a listed one that no longer occurs, so the list stays
 * true. The test mends nothing.
 */

/** A request the backend does not register. Remove the entry when it is mended. */
interface Gap {
  /** The file, relative to the repository root. */
  file: string;
  /** Method (or ANY when the call shows none) and path with `:p` for each interpolated segment: `GET /api/v1/x/:p`. */
  route: string;
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'examples/a2a-multi-agent-demo/python/analysis_agent.py',
    route: 'GET /api/v1/organizations',
    reason: 'the backend registers GET /api/v1/organizations/current only, no list of organizations',
  },
  {
    file: 'examples/flight-search-agent/verify_qa_complete.py',
    route: 'GET /api/v1/agents/:p/verification-events',
    reason: 'the backend serves verification events under /api/v1/verification-events and per MCP server, none per agent',
  },
  {
    file: 'scripts/test_a2a_e2e.py',
    route: 'GET /api/v1/organizations',
    reason: 'the backend registers GET /api/v1/organizations/current only, no list of organizations',
  },
  {
    file: 'scripts/test_a2a_e2e.py',
    route: 'POST /api/v1/organizations',
    reason: 'the backend registers no route that creates an organization under /api/v1/organizations',
  },
  {
    file: 'scripts/test_a2a_e2e.py',
    route: 'POST /api/v1/a2a/nonces',
    reason: 'the backend registers only POST /api/v1/a2a/maintenance/cleanup-nonces, no route that records a nonce',
  },
  {
    file: 'tests/scripts/test-sdk-usage.py',
    route: 'ANY /api/v1/sdk-tokens',
    reason: 'the backend serves SDK tokens under /api/v1/users/me/sdk-tokens',
  },
  {
    file: 'tests/scripts/test-sdk-usage.py',
    route: 'ANY /api/v1/activity/recent',
    reason: 'the backend registers GET /api/v1/analytics/activity and /api/v1/verification-events/recent, no /api/v1/activity',
  },
];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const SERVER_DIR = join(REPO_ROOT, 'apps', 'backend', 'cmd', 'server');
const SERVER_DIR_REL = 'apps/backend/cmd/server';


// --- The route table, read from the Go source ---

interface Registration {
  /** Upper-case method, or ALL for fiber's All(). */
  method: string;
  path: string;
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
        for (const verb of methods) routes.push({ method: verb, path: prefix + path, file: f.file, line });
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
        for (const prefix of prefixes) routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, file: tableFunc.file, line });
      }
    }
  }
  return { routes, unresolved };
}

// --- Matching ---

const DOC_PLACEHOLDER = /^(?:\{.*\}|<[^>]+>|:\w+|\$\{?\w+\}?)$/;

function segments(path: string): string[] {
  return path.replace(/\/+$/, '').split('/');
}

function routeMatches(route: string[], doc: string[]): boolean {
  for (let i = 0; i < route.length; i++) {
    const r = route[i];
    if (r === '*') return doc.length >= i;
    if (r === '+') return doc.length > i && doc[i] !== '';
    if (i >= doc.length) return r.startsWith(':') && r.endsWith('?') && i === route.length - 1;
    const d = doc[i];
    if (r.startsWith(':')) {
      if (d === '') return false;
      continue;
    }
    if (DOC_PLACEHOLDER.test(d) || r !== d) return false;
  }
  return route.length === doc.length;
}

/** Whether the table registers the method and path a document shows. */
function isRegistered(routes: readonly Registration[], method: string, path: string): boolean {
  const want = segments(path);
  return routes.some((r) => (r.method === method || r.method === 'ALL') && routeMatches(segments(r.path), want));
}

// --- Tokens of Python, JavaScript/TypeScript and Java source (copied from sdk-api-routes-registered.test.ts) ---

type Lang = 'py' | 'ts' | 'java';

interface Token {
  kind: 'str' | 'id' | 'plus' | 'eq' | 'p';
  /** A string's text with each interpolation as INTERP and each bare constant as CONST_MARK name CONST_MARK; else the token's own text. */
  text: string;
  line: number;
  /** A string that is the value of an upper-case constant's definition. */
  definition?: boolean;
}

const INTERP = '\u0001';
const CONST_MARK = '\u0002';

/** Index of the `}` that closes the interpolation whose body starts at `from`, skipping strings and nested templates. */
function interpolationEnd(src: string, from: number, lang: Lang): number {
  let depth = 1;
  for (let i = from; i < src.length; i++) {
    const c = src[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < src.length && src[i] !== c && src[i] !== '\n') i += src[i] === '\\' ? 2 : 1;
    } else if (c === '`' && lang === 'ts') {
      i++;
      while (i < src.length && src[i] !== '`') {
        if (src[i] === '\\') i += 2;
        else if (src[i] === '$' && src[i + 1] === '{') i = interpolationEnd(src, i + 2, lang) + 1;
        else i++;
      }
    } else if (c === '{') depth++;
    else if (c === '}' && --depth === 0) return i;
  }
  return src.length;
}

function interpolationMark(body: string): string {
  const m = body.trim().match(/^([A-Z][A-Z0-9_]+)(?:\.format\([\s\S]*\))?$/);
  return m ? `${CONST_MARK}${m[1]}${CONST_MARK}` : INTERP;
}

/** The tokens of one SDK source file; comments, Python docstrings and Java text blocks are left out. */
function tokenize(src: string, lang: Lang): Token[] {
  const out: Token[] = [];
  let line = 1;
  let i = 0;
  const push = (kind: Token['kind'], text: string, at = line) => out.push({ kind, text, line: at });
  while (i < src.length) {
    const c = src[i];
    if (c === '\n') {
      line++;
      i++;
    } else if (/\s/.test(c)) {
      i++;
    } else if ((lang === 'py' && c === '#') || (lang !== 'py' && c === '/' && src[i + 1] === '/')) {
      while (i < src.length && src[i] !== '\n') i++;
    } else if (lang !== 'py' && c === '/' && src[i + 1] === '*') {
      const end = src.indexOf('*/', i + 2);
      const stop = end < 0 ? src.length : end + 2;
      for (; i < stop; i++) if (src[i] === '\n') line++;
    } else if (/[A-Za-z_$]/.test(c)) {
      let j = i + 1;
      while (j < src.length && /[\w$]/.test(src[j])) j++;
      const word = src.slice(i, j);
      if (lang === 'py' && /^(?:[rbfu]|rb|br|rf|fr)$/i.test(word) && (src[j] === '"' || src[j] === "'")) {
        i = readString(src, j, lang, /f/i.test(word), out, () => line, (n) => (line += n));
      } else {
        push('id', word);
        i = j;
      }
    } else if (c === '"' || c === "'" || (c === '`' && lang === 'ts')) {
      i = readString(src, i, lang, false, out, () => line, (n) => (line += n));
    } else if (lang === 'ts' && c === '/' && regexAllowed(out)) {
      i++;
      let inClass = false;
      while (i < src.length && src[i] !== '\n' && (src[i] !== '/' || inClass)) {
        if (src[i] === '\\') i++;
        else if (src[i] === '[') inClass = true;
        else if (src[i] === ']') inClass = false;
        i++;
      }
      i++;
    } else if (c === '+') {
      push(src[i + 1] === '+' || src[i + 1] === '=' ? 'p' : 'plus', '+');
      i += src[i + 1] === '+' || src[i + 1] === '=' ? 2 : 1;
    } else if (c === '=') {
      const compound = src[i + 1] === '=' || src[i + 1] === '>';
      push(compound ? 'p' : 'eq', '=');
      i += compound ? 2 : 1;
    } else {
      push('p', c);
      i++;
    }
  }
  return dropImports(out);
}

function regexAllowed(tokens: Token[]): boolean {
  const last = tokens[tokens.length - 1];
  return !last || (last.kind === 'p' && '(,:[!&|?{};'.includes(last.text)) || last.kind === 'eq' || (last.kind === 'id' && last.text === 'return');
}

/** Reads the string literal whose quote is at `start`; pushes its token and returns the index after it. */
function readString(
  src: string,
  start: number,
  lang: Lang,
  isF: boolean,
  out: Token[],
  getLine: () => number,
  addLines: (n: number) => void,
): number {
  const quote = src[start];
  const first = getLine();
  if (quote !== '`' && src.startsWith(quote.repeat(3), start) && lang !== 'ts') {
    // A Python docstring or triple-quoted string, or a Java text block: not a request.
    const end = src.indexOf(quote.repeat(3), start + 3);
    const stop = end < 0 ? src.length : end + 3;
    addLines((src.slice(start, stop).match(/\n/g) ?? []).length);
    return stop;
  }
  let text = '';
  let i = start + 1;
  while (i < src.length && src[i] !== quote) {
    const c = src[i];
    if (c === '\n' && quote !== '`') {
      // Unterminated on its line: not a string (a stray quote); give up on it.
      return start + 1;
    }
    if (c === '\\') {
      text += src[i + 1] === 'n' ? '\n' : (src[i + 1] ?? '');
      i += 2;
    } else if (quote === '`' && c === '$' && src[i + 1] === '{') {
      const end = interpolationEnd(src, i + 2, lang);
      text += interpolationMark(src.slice(i + 2, end));
      i = end + 1;
    } else if (isF && c === '{' && src[i + 1] === '{') {
      text += '{';
      i += 2;
    } else if (isF && c === '}' && src[i + 1] === '}') {
      text += '}';
      i += 2;
    } else if (isF && c === '{') {
      const end = interpolationEnd(src, i + 1, lang);
      text += interpolationMark(src.slice(i + 1, end));
      i = end + 1;
    } else {
      text += c;
      i++;
    }
  }
  addLines((src.slice(start, i).match(/\n/g) ?? []).length);
  // A `{name}` in a string that is not an f-string or template is a placeholder too.
  if (!isF && quote !== '`') text = text.replace(/\{[^{}\n]*\}/g, INTERP);
  out.push({ kind: 'str', text, line: first });
  return i + 1;
}

/** Drops import statements and export lists: their names are not requests. */
function dropImports(tokens: Token[]): Token[] {
  const out: Token[] = [];
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i];
    const next = tokens[i + 1];
    const isImport = t.kind === 'id' && t.text === 'import';
    const isExport = t.kind === 'id' && t.text === 'export' && next && ((next.kind === 'p' && (next.text === '{' || next.text === '*')) || (next.kind === 'id' && next.text === 'type'));
    if (!isImport && !isExport) {
      out.push(t);
      continue;
    }
    let line = t.line;
    let j = i + 1;
    let depth = 0;
    for (; j < tokens.length; j++) {
      const u = tokens[j];
      if (u.kind === 'p' && '({'.includes(u.text)) depth++;
      else if (u.kind === 'p' && ')}'.includes(u.text)) {
        depth--;
        line = u.line;
      } else if (depth === 0 && u.line > line) break;
      if (depth === 0 && u.kind === 'p' && u.text === ';') {
        j++;
        break;
      }
    }
    i = j - 1;
  }
  return out;
}

/** The upper-case constants whose whole value is a string, by name, marked on their tokens. */
function markConstants(tokens: Token[], into: Map<string, string>): void {
  for (let i = 0; i + 2 < tokens.length; i++) {
    const [a, b, c, d] = [tokens[i], tokens[i + 1], tokens[i + 2], tokens[i + 3]];
    if (a.kind === 'id' && /^[A-Z][A-Z0-9_]+$/.test(a.text) && b.kind === 'eq' && c.kind === 'str' && d?.kind !== 'plus' && d?.kind !== 'str') {
      c.definition = true;
      into.set(a.text, c.text);
    }
  }
}

function resolveConstants(text: string, consts: ReadonlyMap<string, string>, depth = 0): string {
  return text.replace(new RegExp(`${CONST_MARK}([A-Z0-9_]+)${CONST_MARK}`, 'g'), (_, name: string) => {
    const value = consts.get(name);
    return value === undefined || depth > 5 ? INTERP : resolveConstants(value, consts, depth + 1);
  });
}

// --- Requests in Python, JavaScript/TypeScript and Java source ---

const LEADING = new RegExp(`^(?:https?:\\/\\/[^\\/\\s]*|${INTERP})*`);

interface Request {
  /** Relative to the repository root. */
  file: string;
  line: number;
  /** The method the call shows, or null. */
  method: string | null;
  /** The path with `:p` for each interpolated segment, query dropped, no trailing slash. */
  path: string;
}

/** Decides whether a path, as read, is a request this test holds: one under /api/, or a registered non-API route. */
type Keep = (path: string) => boolean;

/** The path a text names once its host and leading interpolations are dropped, or null when it names none. */
function pathOf(text: string): string | null {
  const rest = text.replace(LEADING, '');
  if (!rest.startsWith('/') || rest.startsWith('//')) return null;
  return (
    rest
      .split(/[?#]/)[0]
      .split(/\s/)[0]
      .split('/')
      .map((seg) => (seg.includes(INTERP) || seg.includes(CONST_MARK) ? ':p' : seg))
      .join('/')
      .replace(/\/+$/, '') || '/'
  );
}

/** The keep rule over a route table: every /api/ path, and any other path that a non-API route of the table matches. */
function keepFor(routes: readonly Registration[]): Keep {
  const other = routes.filter((r) => !r.path.startsWith('/api/')).map((r) => segments(r.path));
  return (path) => {
    if (path.startsWith('/api/')) return true;
    const want = segments(path);
    // A path of parameters only names no route of its own.
    if (want.slice(1).every((s) => s === ':p')) return false;
    return other.some((r) => routeMatches(r, want));
  };
}

const VERBS = /^(?:GET|POST|PUT|PATCH|DELETE|HEAD)$/;
const METHOD_WORDS = ['get', 'post', 'put', 'patch', 'delete', 'head'];

/** The method the call around token `at` shows, or null. */
function methodOfCall(tokens: readonly Token[], at: number): string | null {
  let depth = 0;
  let open = -1;
  for (let k = at - 1; k >= 0; k--) {
    const t = tokens[k];
    if (t.kind !== 'p') continue;
    if (')]}'.includes(t.text)) depth++;
    else if ('([{'.includes(t.text)) {
      if (depth > 0) {
        depth--;
        continue;
      }
      if (t.text !== '(') return null;
      open = k;
      break;
    }
  }
  if (open < 1) return null;
  const head = tokens[open - 1];
  if (head.kind === 'id' && METHOD_WORDS.includes(head.text)) return head.text.toUpperCase();
  // Otherwise a quoted verb among the call's own arguments: request("POST", url), fetch(url, { method: 'POST' }).
  const found = new Set<string>();
  depth = 0;
  for (let k = open + 1; k < tokens.length; k++) {
    const t = tokens[k];
    if (t.kind === 'p' && '([{'.includes(t.text)) depth++;
    else if (t.kind === 'p' && ')]}'.includes(t.text)) {
      if (depth === 0) break;
      depth--;
    } else if (t.kind === 'str' && VERBS.test(t.text)) {
      const before = tokens[k - 1];
      const named = before && (before.kind === 'eq' || (before.kind === 'p' && before.text === ':')) && tokens[k - 2]?.kind === 'id' && tokens[k - 2].text === 'method';
      if (depth === 0 || named) found.add(t.text);
    }
  }
  return found.size === 1 ? [...found][0] : null;
}

/** The requests one file's tokens hold, given its constants. */
function requestsOfTokens(tokens: readonly Token[], consts: ReadonlyMap<string, string>, lang: Lang, file: string, keep: Keep): Request[] {
  const out: Request[] = [];
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i];
    let text: string;
    if (t.kind === 'str' && !t.definition) {
      text = resolveConstants(t.text, consts);
    } else if (t.kind === 'id' && consts.has(t.text) && !(tokens[i - 1]?.kind === 'p' && tokens[i - 1].text === '.') && tokens[i + 1]?.kind !== 'eq') {
      text = resolveConstants(consts.get(t.text)!, consts);
    } else {
      continue;
    }
    if (pathOf(text) === null) continue;

    // Follow `+` concatenation (and Python's adjacent literals) to the path's end.
    let j = i + 1;
    for (;;) {
      if (text.includes('?')) break;
      const next = tokens[j];
      if (lang === 'py' && next?.kind === 'str') {
        text += resolveConstants(next.text, consts);
        j++;
      } else if (next?.kind === 'plus') {
        const operand = tokens[j + 1];
        if (!operand) break;
        if (operand.kind === 'str') {
          text += resolveConstants(operand.text, consts);
          j += 2;
        } else {
          let k = j + 1;
          let depth = 0;
          for (; k < tokens.length; k++) {
            const u = tokens[k];
            if (u.kind === 'p' && '(['.includes(u.text)) depth++;
            else if (u.kind === 'p' && ')]'.includes(u.text)) {
              if (depth === 0) break;
              depth--;
            } else if (depth === 0 && !(u.kind === 'id' || (u.kind === 'p' && u.text === '.'))) break;
          }
          text += INTERP;
          j = k;
        }
      } else {
        break;
      }
    }
    const path = pathOf(text);
    if (path === null || !keep(path)) continue;
    out.push({ file, line: t.line, method: methodOfCall(tokens, i), path });
  }
  return out;
}

/** The requests in one Python, JavaScript/TypeScript or Java file. */
function requestsOfSource(src: string, lang: Lang, file: string, keep: Keep): Request[] {
  const tokens = tokenize(src, lang);
  const consts = new Map<string, string>();
  markConstants(tokens, consts);
  return requestsOfTokens(tokens, consts, lang, file, keep);
}

// --- Requests in shell scripts ---

interface ShellWord {
  /** The word with quotes removed, each expansion as INTERP and each variable as CONST_MARK name CONST_MARK. */
  text: string;
  line: number;
  /** For an assignment word, NAME=value: the name; the text is then the value. */
  assign?: string;
}

/** Index just past the `)` closing the `(` at `open`, skipping quotes. */
function shellClose(src: string, open: number): number {
  let depth = 0;
  for (let i = open; i < src.length; i++) {
    const c = src[i];
    if (c === '\\') i++;
    else if (c === "'") {
      const end = src.indexOf("'", i + 1);
      i = end < 0 ? src.length : end;
    } else if (c === '"') {
      i++;
      while (i < src.length && src[i] !== '"') i += src[i] === '\\' ? 2 : 1;
    } else if (c === '(') depth++;
    else if (c === ')' && --depth === 0) return i + 1;
  }
  return src.length;
}

const countLines = (s: string) => (s.match(/\n/g) ?? []).length;

/** The commands of a shell script, each a list of words; a command substitution's commands follow the command holding it. */
function shellCommands(src: string, firstLine = 1): ShellWord[][] {
  const commands: ShellWord[][] = [];
  let current: ShellWord[] = [];
  let deferred: ShellWord[][] = [];
  let word = '';
  let started = false;
  let wordLine = firstLine;
  /** Offset in `word` where the first quoted or expanded part began. */
  let firstQuoted = Infinity;
  let line = firstLine;
  const heredocs: string[] = [];

  const mark = () => {
    if (!started) {
      started = true;
      wordLine = line;
    }
  };
  const quoted = () => {
    mark();
    firstQuoted = Math.min(firstQuoted, word.length);
  };
  const endWord = () => {
    if (!started) return;
    const assign = word.match(/^([A-Za-z_]\w*)\+?=/);
    const commandStart = current.every((w) => w.assign !== undefined || /^(?:export|local|readonly|declare|typeset|-\w+)$/.test(w.text));
    if (assign && commandStart && assign[0].length <= firstQuoted) {
      current.push({ text: word.slice(assign[0].length), line: wordLine, assign: assign[1] });
    } else {
      current.push({ text: word, line: wordLine });
    }
    word = '';
    started = false;
    firstQuoted = Infinity;
  };
  const endCommand = () => {
    endWord();
    if (current.length) commands.push(current);
    commands.push(...deferred);
    current = [];
    deferred = [];
  };
  /** Reads the expansion whose `$` is at `i`; appends its mark and returns the index after it. */
  const expansion = (i: number): number => {
    const next = src[i + 1];
    if (next === '(' && src[i + 2] === '(') {
      const end = shellClose(src, i + 1);
      line += countLines(src.slice(i, end));
      word += INTERP;
      return end;
    }
    if (next === '(') {
      const end = shellClose(src, i + 1);
      deferred.push(...shellCommands(src.slice(i + 2, end - 1), line));
      line += countLines(src.slice(i, end));
      word += INTERP;
      return end;
    }
    if (next === '{') {
      const end = src.indexOf('}', i + 2);
      const stop = end < 0 ? src.length : end + 1;
      const inner = src.slice(i + 2, stop - 1);
      word += /^[A-Za-z_]\w*$/.test(inner) ? `${CONST_MARK}${inner}${CONST_MARK}` : INTERP;
      line += countLines(inner);
      return stop;
    }
    const name = src.slice(i + 1).match(/^[A-Za-z_]\w*/);
    if (name) {
      word += `${CONST_MARK}${name[0]}${CONST_MARK}`;
      return i + 1 + name[0].length;
    }
    if (next && /[0-9@*#?$!-]/.test(next)) {
      word += INTERP;
      return i + 2;
    }
    word += '$';
    return i + 1;
  };

  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '\\' && src[i + 1] === '\n') {
      line++;
      i += 2;
    } else if (c === '\\') {
      mark();
      word += src[i + 1] ?? '';
      i += 2;
    } else if (c === '\n') {
      endCommand();
      line++;
      i++;
      // A here-document's body is data, not commands: skip it.
      while (heredocs.length) {
        const delimiter = heredocs.shift()!;
        for (;;) {
          if (i >= src.length) break;
          const eol = src.indexOf('\n', i);
          const stop = eol < 0 ? src.length : eol;
          const text = src.slice(i, stop);
          i = stop + 1;
          line++;
          if (text.replace(/^\t+/, '') === delimiter) break;
        }
      }
    } else if (c === ' ' || c === '\t' || c === '\r') {
      endWord();
      i++;
    } else if (c === '#' && !started) {
      while (i < src.length && src[i] !== '\n') i++;
    } else if (c === '&' && ((started && /[<>]$/.test(word)) || src[i + 1] === '>')) {
      mark();
      word += c;
      i++;
    } else if (';|&()'.includes(c)) {
      endCommand();
      i++;
    } else if (c === '<' && src[i + 1] === '<' && src[i + 2] !== '<') {
      endWord();
      const m = src.slice(i).match(/^<<-?\s*(?:'([^'\n]*)'|"([^"\n]*)"|\\?([^\s;|&<>()]+))/);
      if (m) {
        heredocs.push(m[1] ?? m[2] ?? m[3]);
        i += m[0].length;
      } else {
        i += 2;
      }
    } else if (c === "'" || (c === '$' && src[i + 1] === "'")) {
      quoted();
      const from = c === '$' ? i + 2 : i + 1;
      let end = from;
      while (end < src.length && src[end] !== "'") end += c === '$' && src[end] === '\\' ? 2 : 1;
      word += src.slice(from, end);
      line += countLines(src.slice(from, end));
      i = end + 1;
    } else if (c === '"') {
      quoted();
      i++;
      while (i < src.length && src[i] !== '"') {
        const d = src[i];
        if (d === '\\' && src[i + 1] === '\n') {
          line++;
          i += 2;
        } else if (d === '\\' && '"$`\\'.includes(src[i + 1])) {
          word += src[i + 1];
          i += 2;
        } else if (d === '$') {
          i = expansion(i);
        } else if (d === '`') {
          const end = src.indexOf('`', i + 1);
          const stop = end < 0 ? src.length : end;
          deferred.push(...shellCommands(src.slice(i + 1, stop), line));
          line += countLines(src.slice(i, stop));
          word += INTERP;
          i = stop + 1;
        } else {
          if (d === '\n') line++;
          word += d;
          i++;
        }
      }
      i++;
    } else if (c === '$') {
      quoted();
      i = expansion(i);
    } else if (c === '`') {
      quoted();
      const end = src.indexOf('`', i + 1);
      const stop = end < 0 ? src.length : end;
      deferred.push(...shellCommands(src.slice(i + 1, stop), line));
      line += countLines(src.slice(i, stop));
      word += INTERP;
      i = stop + 1;
    } else {
      mark();
      word += c;
      i++;
    }
  }
  endCommand();
  return commands;
}

/** The variables a script assigns one literal value only, by name. */
function shellConstants(commands: readonly ShellWord[][]): Map<string, string> {
  const values = new Map<string, Set<string>>();
  for (const w of commands.flat()) {
    if (w.assign === undefined) continue;
    const set = values.get(w.assign) ?? new Set<string>();
    set.add(w.text.includes(INTERP) || w.text.includes(CONST_MARK) ? INTERP : w.text);
    values.set(w.assign, set);
  }
  const out = new Map<string, string>();
  for (const [name, set] of values) if (set.size === 1 && !set.has(INTERP)) out.set(name, [...set][0]);
  return out;
}

function resolveShell(text: string, consts: ReadonlyMap<string, string>): string {
  return text.replace(new RegExp(`${CONST_MARK}(\\w+)${CONST_MARK}`, 'g'), (_, name: string) => consts.get(name) ?? INTERP);
}

const CURL_DATA = /^(?:-d|--data|--data-raw|--data-binary|--data-ascii|--data-urlencode|-F|--form|--form-string|--json|-T|--upload-file)$/;

/** The method a curl command's words show: -X/--request, -I, -G, or a data option (POST); else GET. Null when not plain. */
function curlMethod(words: readonly ShellWord[]): string | null {
  let method: string | null = null;
  let data = false;
  let head = false;
  let get = false;
  for (let k = 0; k < words.length; k++) {
    const w = words[k].text;
    let m: RegExpMatchArray | null;
    if (w === '-X' || w === '--request') method = words[k + 1]?.text ?? null;
    else if ((m = w.match(/^(?:-X|--request=)(.+)$/))) method = m[1];
    else if ((m = w.match(/^-[a-zA-Z]*X$/))) method = words[k + 1]?.text ?? null;
    else if (CURL_DATA.test(w) || /^--(?:data|json|form)/.test(w)) data = true;
    else if (w === '-I' || w === '--head') head = true;
    else if (w === '-G' || w === '--get') get = true;
  }
  if (method !== null) return VERBS.test(method.toUpperCase()) ? method.toUpperCase() : null;
  if (head) return 'HEAD';
  if (get) return 'GET';
  return data ? 'POST' : 'GET';
}

/** The requests one shell script holds. */
function requestsOfShell(src: string, file: string, keep: Keep): Request[] {
  const commands = shellCommands(src);
  const consts = shellConstants(commands);
  const out: Request[] = [];
  for (const words of commands) {
    const curl = words.findIndex((w) => w.assign === undefined && /^(?:\S*\/)?curl$/.test(w.text));
    words.forEach((w, k) => {
      if (w.assign !== undefined && consts.has(w.assign)) return; // a constant's definition is read where it is used
      const path = pathOf(resolveShell(w.text, consts));
      if (path === null || !keep(path)) return;
      out.push({ file, line: w.line, method: curl >= 0 && curl < k ? curlMethod(words.slice(curl + 1)) : null, path });
    });
  }
  return out;
}

// --- The surface ---

const SURFACE = ['examples', 'docs/examples', 'scripts', 'tests', 'infrastructure/scripts'];
const SKIPPED_FOLDERS = /^(?:node_modules|\.venv|venv|env|__pycache__|\.pytest_cache|\.mypy_cache|dist|build|target|.*\.egg-info|\.git)$/;
const SKIPPED_PATHS = ['scripts/testdata'];
/** Not code: documents, data and lock files. */
const NOT_CODE = /(?:\.(?:md|mdx|json|jsonc|ya?ml|txt|in|xml|toml|cfg|ini|csv|lock|png|jpe?g|gif|svg|ico|pem|env\.example)|^\.gitignore|^\.dockerignore|^\.env\.example|^package-lock\.json)$/;

type Kind = Lang | 'sh';

/** The kind of code a file holds by its name or first line, or null when it is not code this test reads. */
function kindOf(name: string, firstLine: string): Kind | null {
  if (/\.py$/.test(name)) return 'py';
  if (/\.(?:sh|bash|zsh)$/.test(name) || /^(?:Makefile|.*\.mk)$/.test(name)) return 'sh';
  if (/\.(?:[cm]?js|jsx|[cm]?ts|tsx)$/.test(name)) return 'ts';
  if (/\.java$/.test(name)) return 'java';
  if (!name.includes('.') && firstLine.startsWith('#!')) {
    if (/python/.test(firstLine)) return 'py';
    if (/\b(?:node|deno|bun|tsx|ts-node)\b/.test(firstLine)) return 'ts';
    if (/\b(?:ba|z|da)?sh\b/.test(firstLine)) return 'sh';
  }
  return null;
}

interface SurfaceFile {
  file: string;
  kind: Kind;
  src: string;
}

/** The code files of the surface, and the files that are neither code it reads nor known non-code. */
function readSurface(): { files: SurfaceFile[]; unknown: string[] } {
  const files: SurfaceFile[] = [];
  const unknown: string[] = [];
  const walk = (dir: string) => {
    for (const name of readdirSync(dir).sort()) {
      const full = join(dir, name);
      const rel = relative(REPO_ROOT, full).split('\\').join('/');
      if (statSync(full).isDirectory()) {
        if (!SKIPPED_FOLDERS.test(name) && !SKIPPED_PATHS.includes(rel)) walk(full);
        continue;
      }
      if (NOT_CODE.test(name)) continue;
      const src = readFileSync(full, 'utf8');
      const kind = kindOf(name, src.slice(0, src.indexOf('\n') >>> 0));
      if (kind) files.push({ file: rel, kind, src });
      else unknown.push(rel);
    }
  };
  for (const dir of SURFACE) walk(join(REPO_ROOT, dir));
  return { files, unknown };
}

function requestsOf(f: SurfaceFile, keep: Keep): Request[] {
  return f.kind === 'sh' ? requestsOfShell(f.src, f.file, keep) : requestsOfSource(f.src, f.kind, f.file, keep);
}

// --- Comparing ---

/** Whether the table registers the path, with the method when the call shows one. */
function isRequested(routes: readonly Registration[], method: string | null, path: string): boolean {
  const want = segments(path);
  return routes.some(
    (r) => (method === null || r.method === method || r.method === 'ALL' || (method === 'HEAD' && r.method === 'GET')) && routeMatches(segments(r.path), want),
  );
}

const routeText = (r: { method: string | null; path: string }) => `${r.method ?? 'ANY'} ${r.path}`;
const gapKey = (file: string, route: string) => `${file}\0${route}`;

/** The requests the table lacks, and how they compare with the list. */
function checkGaps(found: readonly Request[], routes: readonly Registration[], gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => gapKey(g.file, g.route)));
  const missing = new Map<string, Request>();
  for (const r of found) {
    if (!isRequested(routes, r.method, r.path)) {
      const key = gapKey(r.file, routeText(r));
      if (!missing.has(key)) missing.set(key, r);
    }
  }
  return {
    gaps: [...missing.values()],
    unlisted: [...missing.entries()].filter(([k]) => !listed.has(k)).map(([, r]) => `${r.file}:${r.line} ${routeText(r)}`),
    stale: gaps.filter((g) => !missing.has(gapKey(g.file, g.route))).map((g) => `${g.file} ${g.route}`),
  };
}

// --- Cases ---

/** A small backend, for the cases on inline text. */
const SAMPLE_TABLE = routeTableFrom(
  new Map([
    [
      'main.go',
      [
        'package main',
        '',
        'func setup() {',
        '\tapp := fiber.New()',
        '\tapp.Get("/health", h)',
        '\tapp.Get("/health/ready", h)',
        '\tapi := app.Group("/api/v1")',
        '\tapi.Get("/agents", h)',
        '\tapi.Post("/agents", h)',
        '\tapi.Get("/agents/:id", h)',
        '\tapi.Post("/public/login", h)',
        '}',
      ].join('\n'),
    ],
  ]),
).routes;
const sampleKeep = keepFor(SAMPLE_TABLE);
const shown = (rs: readonly Request[]) => rs.map((r) => `${r.line} ${routeText(r)}`);

describe('API routes the examples, scripts and tests request', () => {
  const table = readRouteTable();
  const surface = readSurface();
  const keep = keepFor(table.routes);
  const found = surface.files.flatMap((f) => requestsOf(f, keep));

  it('reads the backend route table', () => {
    for (const u of table.unresolved) console.log(`unresolved registration: ${u.file}:${u.line} in ${u.func}: ${u.call} (${u.why})`);
    expect(table.routes.length).toBeGreaterThan(0);
    expect(isRegistered(table.routes, 'GET', '/api/v1/agents/:id')).toBe(true);
  });

  it('reads every file of the surface, or knows it is not code', () => {
    expect(surface.unknown).toEqual([]);
    expect(surface.files.length).toBeGreaterThan(0);
  });

  it('finds requests on the surface', () => {
    expect(found.length).toBeGreaterThan(0);
    expect(found.some((r) => r.file.endsWith('.py'))).toBe(true);
    expect(found.some((r) => r.file.endsWith('.sh'))).toBe(true);
  });

  it('every request is registered, apart from the listed gaps', () => {
    console.log(`${found.length} requests read from ${surface.files.length} files, ${checkGaps(found, table.routes, KNOWN_GAPS).gaps.length} gaps`);
    expect(checkGaps(found, table.routes, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that no longer occurs', () => {
    expect(checkGaps(found, table.routes, KNOWN_GAPS).stale).toEqual([]);
  });

  it('reads Python requests, their methods and constants, not docstrings, comments or messages', () => {
    const src = [
      '"""Docstring: GET /api/v1/ignored/in/docstring"""',
      'BASE_URL = "http://localhost:8080/api/v1"',
      '# requests.get("/api/v1/ignored/in/comment")',
      'r = requests.post(f"{BASE_URL}/agents", json={"a": 1})',
      'r = self.session.get(',
      '    f"{self.base_url}/api/v1/agents/{agent_id}?x={y}"',
      ')',
      'r = client._make_request("DELETE", f"/api/v1/agents/{agent_id}")',
      'print(f"Check `curl -sf {url}/health` and try again")',
      'endpoints = ["/api/v1/agents", "/mcp/health"]',
      'r = requests.get(f"{url}/health")',
    ].join('\n');
    expect(shown(requestsOfSource(src, 'py', 'x.py', sampleKeep))).toEqual([
      '4 POST /api/v1/agents',
      '6 GET /api/v1/agents/:p',
      '8 DELETE /api/v1/agents/:p',
      '10 ANY /api/v1/agents',
      '11 GET /health',
    ]);
  });

  it('reads JavaScript requests and the method fetch is given', () => {
    const src = [
      "const API = 'http://localhost:8080';",
      '// fetch(`${API}/api/v1/commented`)',
      "await fetch(`${API}/api/v1/agents/${id}`, { method: 'DELETE', headers: {} });",
      "await fetch(API + '/api/v1/agents');",
    ].join('\n');
    expect(shown(requestsOfSource(src, 'ts', 'x.mjs', sampleKeep))).toEqual(['3 DELETE /api/v1/agents/:p', '4 ANY /api/v1/agents']);
  });

  it('reads shell requests, curl methods, variables and command substitutions', () => {
    const src = [
      '#!/usr/bin/env bash',
      'API_URL="http://localhost:8080/api/v1"',
      '# curl -X DELETE "$API_URL/commented"',
      'TOKEN=$(curl -s -X POST "$AIM_URL/api/v1/public/login" \\',
      '  -H "Content-Type: application/json" -d \'{"a":1}\' | jq -r .token)',
      'curl -sf "$API_URL/agents/$AGENT_ID" > /dev/null 2>&1',
      'curl -s ${BASE}/health || echo "no answer from curl -sf $BASE/health"',
      'status="$(post_json /api/v1/agents "$dir/body.json")"',
      'curl -d @body.json "http://localhost:8080/api/v1/agents?x=1"',
      'cat <<EOF',
      'curl -X DELETE /api/v1/in/a/heredoc',
      'EOF',
      'expect_ran "curl -sf http://localhost:8080/health"',
    ].join('\n');
    expect(shown(requestsOfShell(src, 'x.sh', sampleKeep))).toEqual([
      '4 POST /api/v1/public/login',
      '6 GET /api/v1/agents/:p',
      '7 GET /health',
      '8 ANY /api/v1/agents',
      '9 POST /api/v1/agents',
    ]);
  });

  it('takes a non-API path only when it equals a registered route', () => {
    expect(sampleKeep('/api/v1/anything')).toBe(true);
    expect(sampleKeep('/health/ready')).toBe(true);
    expect(sampleKeep('/mcp/health')).toBe(false);
    expect(sampleKeep('/:p')).toBe(false);
  });

  it('matches a parameter segment against any one segment, and the method when shown', () => {
    expect(isRequested(SAMPLE_TABLE, 'GET', '/api/v1/agents/:p')).toBe(true);
    expect(isRequested(SAMPLE_TABLE, null, '/api/v1/agents/abc')).toBe(true);
    expect(isRequested(SAMPLE_TABLE, 'DELETE', '/api/v1/agents/:p')).toBe(false);
    expect(isRequested(SAMPLE_TABLE, null, '/api/v1/agents/:p/keys')).toBe(false);
    expect(isRequested(SAMPLE_TABLE, 'HEAD', '/health')).toBe(true);
  });

  it('reports a planted route the backend does not register', () => {
    const src = [
      'curl -s -X POST "$AIM_URL/api/v1/public/login" -d "{}"',
      'curl -s -X POST "$AIM_URL/api/v1/no-such-route/$ID" -d "{}"',
    ].join('\n');
    const planted = requestsOfShell(src, 'planted.sh', sampleKeep);
    expect(checkGaps(planted, SAMPLE_TABLE, []).unlisted).toEqual(['planted.sh:2 POST /api/v1/no-such-route/:p']);
    const py = 'requests.get(f"{base}/api/v1/agents/{a}/no-such-part")';
    expect(checkGaps(requestsOfSource(py, 'py', 'planted.py', sampleKeep), SAMPLE_TABLE, []).unlisted).toEqual([
      'planted.py:1 GET /api/v1/agents/:p/no-such-part',
    ]);
  });

  it('fails an unlisted gap and a stale listing', () => {
    const one: Request[] = [{ file: 'x.py', line: 3, method: null, path: '/api/v1/nope' }];
    expect(checkGaps(one, SAMPLE_TABLE, []).unlisted).toHaveLength(1);
    expect(checkGaps(one, SAMPLE_TABLE, [{ file: 'x.py', route: 'ANY /api/v1/nope', reason: 'test' }])).toMatchObject({ unlisted: [], stale: [] });
    const fine: Request[] = [{ file: 'x.py', line: 3, method: 'GET', path: '/api/v1/agents' }];
    expect(checkGaps(fine, SAMPLE_TABLE, [{ file: 'x.py', route: 'GET /api/v1/agents', reason: 'test' }]).stale).toEqual(['x.py GET /api/v1/agents']);
  });
});
