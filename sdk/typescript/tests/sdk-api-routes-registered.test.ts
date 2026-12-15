import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative } from 'path';

/**
 * Every AIM API route the Python, TypeScript and Java SDKs request is one the
 * backend registers.
 *
 * A method of an SDK that calls a route the server does not have is a feature
 * that does not work for a user who installed the package. The documents'
 * routes are held against the backend by docs-api-routes.test.ts; this holds
 * the SDKs' own HTTP calls.
 *
 * SDK source: sdk/python (the .py files), sdk/typescript/src (.ts) and
 * sdk/java/src/main (.java), leaving out tests, examples, generated and
 * vendored files, dependency and build folders. Comments, Python docstrings
 * and import/export lists are not read. A route is a string literal or
 * template whose text, after a leading host or interpolation, starts with
 * /api/v1/, followed through `+` concatenation and through the file's
 * upper-case path constants (`${A2A_BASE_PATH}/cards`, `A2A_BASE_PATH +
 * "/cards"`). Each interpolated or concatenated part is one path parameter;
 * a query string is dropped. A literal that merely mentions a path in a
 * sentence ("POST /api/v1/x is refused") is not a request and is not read.
 *
 * The method is the one the same line shows: a quoted 'POST', or a call
 * named get/post/put/patch/delete. A line that shows none, or several, is
 * matched against any method.
 *
 * Backend routes: read as text from the non-test .go files of
 * apps/backend/cmd/server, where every route is registered, by the same
 * reading docs-api-routes.test.ts uses (copied here: the two tests share no
 * code).
 *
 * KNOWN_GAPS lists the routes an SDK requests that the backend does not
 * register. An unlisted gap fails, and so does a listed one that is no longer
 * a gap, so the list stays true.
 */

/** A route an SDK requests that the backend does not register. Remove the entry when it is mended. */
interface Gap {
  /** The SDK file, relative to the repository root. */
  file: string;
  /** Method (or ANY when the line shows none) and path with `:p` for each parameter: `GET /api/v1/x/:p`. */
  route: string;
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'sdk/python/aim_sdk/auto_hooks.py',
    route: 'ANY /api/v1/agents/:p/policies',
    reason: 'the backend serves organization policies under /api/v1/admin/security-policies, none per agent (the file says so itself)',
  },
  {
    file: 'sdk/python/aim_sdk/telemetry/relay.py',
    route: 'ANY /api/v1/telemetry/runtime',
    reason: "a route of the public registry's telemetry service (api.oa2a.org), which this backend does not serve",
  },
  {
    file: 'sdk/python/scripts/setup_agents_via_api.py',
    route: 'POST /api/v1/security/events',
    reason: 'the backend registers no events route under /api/v1/security',
  },
  {
    file: 'sdk/typescript/src/arp/intelligence/runtime-twin.ts',
    route: 'ANY /api/v1/telemetry/behavioral-gradient',
    reason: "a route of the public registry's telemetry service (api.oa2a.org), which this backend does not serve",
  },
  {
    file: 'sdk/typescript/src/arp/telemetry/gtin.ts',
    route: 'ANY /api/v1/telemetry/runtime',
    reason: "a route of the public registry's telemetry service (api.oa2a.org), which this backend does not serve",
  },
  {
    file: 'sdk/typescript/src/arp/telemetry/signature/emitter.ts',
    route: 'ANY /api/v1/telemetry/signature',
    reason: "a route of the public registry's telemetry service (api.oa2a.org), which this backend does not serve",
  },
  {
    file: 'sdk/typescript/src/arp/telemetry/signature/enroll.ts',
    route: 'ANY /api/v1/telemetry/sensors/enroll',
    reason: "a route of the public registry's telemetry service (api.oa2a.org), which this backend does not serve",
  },
  {
    file: 'sdk/typescript/src/arp/telemetry/signature/purge.ts',
    route: 'ANY /api/v1/telemetry/signature/sensor/:p',
    reason: "a route of the public registry's telemetry service (api.oa2a.org), which this backend does not serve",
  },
  {
    file: 'sdk/typescript/src/telemetry/relay.ts',
    route: 'ANY /api/v1/telemetry/runtime',
    reason: "a route of the public registry's telemetry service (api.oa2a.org), which this backend does not serve",
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java',
    route: 'POST /api/v1/a2a/attestations/:p/revoke',
    reason: 'the backend registers POST /api/v1/a2a/attestations and GET /api/v1/a2a/attestations/:agentId/:skillId, no revoke',
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java',
    route: 'GET /api/v1/a2a/consent',
    reason: 'the backend registers GET /api/v1/a2a/consents, /consent/check and /consent/user/:userId, not GET /consent',
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java',
    route: 'GET /api/v1/a2a/skills',
    reason: 'the backend registers POST /api/v1/a2a/skills only; skills are listed per agent',
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java',
    route: 'ANY /api/v1/agents/:p/.well-known/agent.json',
    reason: 'the backend serves the agent card at /.well-known/agent.json and /api/v1/a2a/agents/:id/card, not under /api/v1/agents',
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


// --- The routes the SDKs request ---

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

const LEADING = new RegExp(`^(?:https?:\\/\\/[^\\/]*|${INTERP})*`);
const API_PREFIX = '/api/v1/';

interface SdkRoute {
  /** Python, TypeScript or Java. */
  sdk: string;
  /** Relative to the repository root. */
  file: string;
  line: number;
  /** The method the line shows, or null. */
  method: string | null;
  /** The path with `:p` for each parameter, query dropped, no trailing slash. */
  path: string;
}

const METHOD_WORDS = ['get', 'post', 'put', 'patch', 'delete'];
const CLIENT_RECEIVERS = /^(?:requests|httpx|session|_session|self|this|client|http|api|aimClient)$/;

/** The one method a line of tokens shows: a quoted verb or a get/post/put/patch/delete call. */
function methodOnLine(tokens: readonly Token[], line: number): string | null {
  const found = new Set<string>();
  tokens.forEach((t, i) => {
    if (t.line !== line) return;
    if (t.kind === 'str' && /^(?:GET|POST|PUT|PATCH|DELETE)$/.test(t.text)) found.add(t.text);
    if (t.kind === 'id' && METHOD_WORDS.includes(t.text)) {
      let k = i + 1;
      if (tokens[k]?.kind === 'p' && tokens[k].text === '<') {
        while (k < tokens.length && !(tokens[k].kind === 'p' && tokens[k].text === '>')) k++;
        k++;
      }
      const call = tokens[k]?.kind === 'p' && tokens[k].text === '(';
      const prev = tokens[i - 1];
      const dotted = prev?.kind === 'p' && prev.text === '.';
      const receiver = dotted ? tokens[i - 2] : null;
      if (call && (!dotted || (receiver?.kind === 'id' && CLIENT_RECEIVERS.test(receiver.text)))) found.add(t.text.toUpperCase());
    }
  });
  return found.size === 1 ? [...found][0] : null;
}

/** The routes one SDK file requests, given the constants of its SDK. */
function routesOfTokens(tokens: readonly Token[], consts: ReadonlyMap<string, string>, lang: Lang, sdk: string, file: string): SdkRoute[] {
  const out: SdkRoute[] = [];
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
    text = text.replace(LEADING, '');
    if (!text.startsWith(API_PREFIX)) continue;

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
    const path = text
      .split('?')[0]
      .split(/\s/)[0]
      .split('/')
      .map((seg) => (seg.includes(INTERP) || seg.includes(CONST_MARK) ? ':p' : seg))
      .join('/')
      .replace(/\/+$/, '');
    out.push({ sdk, file, line: t.line, method: methodOnLine(tokens, t.line), path });
  }
  return out;
}

const SDKS: readonly { name: string; lang: Lang; dir: string; ext: string }[] = [
  { name: 'Python', lang: 'py', dir: 'sdk/python', ext: '.py' },
  { name: 'TypeScript', lang: 'ts', dir: 'sdk/typescript/src', ext: '.ts' },
  { name: 'Java', lang: 'java', dir: 'sdk/java/src/main', ext: '.java' },
];

const SKIPPED_FOLDERS = /^(?:tests?|__tests__|examples?|generated|gen|vendor|vendored|third_party|node_modules|venv|\.venv|env|dist|build|target|__pycache__|site-packages|.*\.egg-info)$/i;
const SKIPPED_FILES = /(?:\.test\.ts|\.spec\.ts|\.d\.ts|^test_.*\.py|_test\.py|^conftest\.py|Tests?\.java|\.generated\..*|\.min\..*)$/;

function sdkFiles(dirRel: string, ext: string): string[] {
  const out: string[] = [];
  const walk = (dir: string) => {
    for (const name of readdirSync(dir).sort()) {
      const full = join(dir, name);
      if (statSync(full).isDirectory()) {
        if (!SKIPPED_FOLDERS.test(name)) walk(full);
      } else if (name.endsWith(ext) && !SKIPPED_FILES.test(name)) {
        out.push(full);
      }
    }
  };
  walk(join(REPO_ROOT, dirRel));
  return out;
}

/** Every route each SDK's source requests. */
function readSdkRoutes(): SdkRoute[] {
  const out: SdkRoute[] = [];
  for (const sdk of SDKS) {
    const files = sdkFiles(sdk.dir, sdk.ext).map((f) => ({ file: relative(REPO_ROOT, f).split('\\').join('/'), tokens: tokenize(readFileSync(f, 'utf8'), sdk.lang) }));
    const consts = new Map<string, string>();
    for (const f of files) markConstants(f.tokens, consts);
    for (const f of files) out.push(...routesOfTokens(f.tokens, consts, sdk.lang, sdk.name, f.file));
  }
  return out;
}

// --- Comparing ---

/** Whether the table registers the path, with the method when the SDK's line shows one. */
function isRequested(routes: readonly Registration[], method: string | null, path: string): boolean {
  const want = segments(path);
  return routes.some((r) => (method === null || r.method === method || r.method === 'ALL') && routeMatches(segments(r.path), want));
}

const routeText = (r: { method: string | null; path: string }) => `${r.method ?? 'ANY'} ${r.path}`;
const gapKey = (file: string, route: string) => `${file}\0${route}`;

/** The SDK routes the table lacks, and how they compare with the list. */
function checkGaps(found: readonly SdkRoute[], routes: readonly Registration[], gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => gapKey(g.file, g.route)));
  const missing = new Map<string, SdkRoute>();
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

describe('API routes the SDKs request', () => {
  const table = readRouteTable();
  const found = readSdkRoutes();

  it('reads the backend route table', () => {
    for (const u of table.unresolved) console.log(`unresolved registration: ${u.file}:${u.line} in ${u.func}: ${u.call} (${u.why})`);
    expect(table.routes.length).toBeGreaterThan(0);
    expect(isRegistered(table.routes, 'GET', '/api/v1/agents/:id')).toBe(true);
  });

  it.each(SDKS.map((s) => [s.name] as const))('finds routes in the %s SDK', (name) => {
    expect(found.filter((r) => r.sdk === name).length).toBeGreaterThan(0);
  });

  it('every route an SDK requests is registered, apart from the listed gaps', () => {
    console.log(`${found.length} SDK routes read, ${checkGaps(found, table.routes, KNOWN_GAPS).gaps.length} gaps`);
    expect(checkGaps(found, table.routes, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(checkGaps(found, table.routes, KNOWN_GAPS).stale).toEqual([]);
  });

  it('reads Python f-strings, TypeScript templates and Java concatenations', () => {
    const py = tokenize(
      [
        '"""Docstring: GET /api/v1/ignored/in/docstring"""',
        'ROUTE = "/api/v1/things/{thing_id}/part"',
        '# GET /api/v1/ignored/in/comment',
        'a = c._make_request("GET", f"/api/v1/agents/{agent_id}/trust-score?x={y}")',
        'b = requests.delete(f"{aim_url.rstrip(\'/\')}/api/v1/agents/{agent_id}")',
        'm = "POST /api/v1/in/a/message is refused"',
      ].join('\n'),
      'py',
    );
    const pyConsts = new Map<string, string>();
    markConstants(py, pyConsts);
    expect(routesOfTokens(py, pyConsts, 'py', 'Python', 'x.py').map((r) => `${r.line} ${routeText(r)}`)).toEqual([
      '4 GET /api/v1/agents/:p/trust-score',
      '5 DELETE /api/v1/agents/:p',
    ]);
    const ts = tokenize(
      [
        "import { BASE } from './x';",
        "const BASE = '/api/v1/a2a';",
        'await this.post(`${BASE}/cards/${id}/x`, {});',
        "await this.request('PUT', `${this.base}/api/v1/secrets/${encodeURIComponent(id)}?q=${q}`);",
      ].join('\n'),
      'ts',
    );
    const tsConsts = new Map<string, string>();
    markConstants(ts, tsConsts);
    expect(routesOfTokens(ts, tsConsts, 'ts', 'TypeScript', 'x.ts').map((r) => `${r.line} ${routeText(r)}`)).toEqual([
      '3 POST /api/v1/a2a/cards/:p/x',
      '4 PUT /api/v1/secrets/:p',
    ]);
    const java = tokenize(
      [
        'private static final String BASE = "/api/v1/a2a";',
        '// get("/api/v1/commented")',
        'String r = get(BASE + "/agents/" + client.getAgentId() + "/skills/" + id + "/consensus");',
        'String s = post("/api/v1/agents/" + agentId + "/keys?force=" + f, body);',
      ].join('\n'),
      'java',
    );
    const javaConsts = new Map<string, string>();
    markConstants(java, javaConsts);
    expect(routesOfTokens(java, javaConsts, 'java', 'Java', 'X.java').map((r) => `${r.line} ${routeText(r)}`)).toEqual([
      '3 GET /api/v1/a2a/agents/:p/skills/:p/consensus',
      '4 POST /api/v1/agents/:p/keys',
    ]);
  });

  it('a made-up route is reported as a gap, and a method must match', () => {
    const made: SdkRoute[] = [{ sdk: 'Python', file: 'x.py', line: 1, method: 'DELETE', path: '/api/v1/no-such-route/:p' }];
    expect(checkGaps(made, table.routes, []).unlisted).toEqual(['x.py:1 DELETE /api/v1/no-such-route/:p']);
    expect(isRequested(table.routes, 'GET', '/api/v1/agents/:p')).toBe(true);
    expect(isRequested(table.routes, null, '/api/v1/agents/:p')).toBe(true);
    expect(isRequested(table.routes, 'PATCH', '/api/v1/agents/:p')).toBe(false);
    expect(isRequested(table.routes, null, '/api/v1/:p/:p')).toBe(false);
  });

  it('fails an unlisted gap and a stale listing', () => {
    const one: SdkRoute[] = [{ sdk: 'Python', file: 'x.py', line: 3, method: null, path: '/api/v1/nope' }];
    expect(checkGaps(one, table.routes, []).unlisted).toHaveLength(1);
    expect(checkGaps(one, table.routes, [{ file: 'x.py', route: 'ANY /api/v1/nope', reason: 'test' }])).toMatchObject({ unlisted: [], stale: [] });
    const fine: SdkRoute[] = [{ sdk: 'Python', file: 'x.py', line: 3, method: 'GET', path: '/api/v1/agents' }];
    expect(checkGaps(fine, table.routes, [{ file: 'x.py', route: 'GET /api/v1/agents', reason: 'test' }]).stale).toEqual(['x.py GET /api/v1/agents']);
  });
});
